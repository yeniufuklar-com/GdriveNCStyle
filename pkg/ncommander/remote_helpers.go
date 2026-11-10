package ncommander

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

// maxContentEditBytes is the largest file GetContent loads for preview/editing
// (shared by the local, FTP and SFTP sources).
const maxContentEditBytes = 10 * 1024 * 1024

// errContentTooLarge is returned when a file exceeds maxContentEditBytes.
var errContentTooLarge = errors.New("dosya çok büyük (maksimum 10 MB önizlenebilir)")

// launchDefaultApp opens localPath with the OS default application.
// It is a package variable so tests can intercept process launches.
var launchDefaultApp = func(localPath string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", localPath).Start()
	case "darwin":
		return exec.Command("open", localPath).Start()
	default:
		return exec.Command("xdg-open", localPath).Start()
	}
}

// limitedBuffer is an io.Writer that refuses to grow beyond limit bytes.
type limitedBuffer struct {
	buf   bytes.Buffer
	limit int64
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if int64(l.buf.Len())+int64(len(p)) > l.limit {
		return 0, errContentTooLarge
	}
	return l.buf.Write(p)
}

// fetchRemoteContentLimited reads a remote file into memory with a hard cap of
// maxContentEditBytes. The Stat size is checked first to avoid a pointless
// download, and the download itself is cut off by a limiting writer because the
// reported size may be wrong or missing.
func fetchRemoteContentLimited(
	ctx context.Context,
	stat func(ctx context.Context) (*FileEntry, error),
	download func(ctx context.Context, w io.Writer) error,
) (string, error) {
	if stat != nil {
		if entry, err := stat(ctx); err == nil && entry != nil && entry.Size > maxContentEditBytes {
			return "", errContentTooLarge
		}
	}
	lb := &limitedBuffer{limit: maxContentEditBytes}
	if err := download(ctx, lb); err != nil {
		if errors.Is(err, errContentTooLarge) {
			return "", errContentTooLarge
		}
		return "", err
	}
	return lb.buf.String(), nil
}

var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

const fallbackOpenFileName = "gdrivetools-dosya"

// sanitizeOpenFileName turns an untrusted remote base name into a single safe
// local path component (no separators, no "."/"..", no Windows-reserved
// characters/device names, bounded length).
func sanitizeOpenFileName(name string) string {
	name = strings.Map(func(r rune) rune {
		switch {
		case r == '/' || r == '\\' || r == filepath.Separator:
			return '_'
		case r < 0x20 || r == 0x7f:
			return '_'
		case strings.ContainsRune(`<>:"|?*`, r):
			return '_'
		case r == utf8.RuneError:
			return '_'
		}
		return r
	}, name)
	// Windows silently strips trailing dots and spaces.
	name = strings.TrimRight(name, " .")
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return fallbackOpenFileName
	}

	stem := name
	if i := strings.IndexByte(stem, '.'); i >= 0 {
		stem = stem[:i]
	}
	if windowsReservedNames[strings.ToUpper(strings.TrimSpace(stem))] {
		name = "_" + name
	}

	const maxLen = 200
	if len(name) > maxLen {
		ext := path.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		stemPart := strings.TrimSuffix(name, ext)
		cut := maxLen - len(ext)
		for cut > 0 && !utf8.RuneStart(stemPart[cut]) {
			cut--
		}
		name = stemPart[:cut] + ext
	}
	return name
}

const openTempDirPrefix = "gdrivetools-open-"

// staleOpenDirAge is how long a downloaded "open with default app" copy is kept.
var staleOpenDirAge = 24 * time.Hour

// cleanupStaleOpenDirs removes (best effort) gdrivetools-open-* directories in
// tmpRoot older than maxAge. Only real directories matching the prefix are
// touched; symlinks and files are left alone (Lstat, no link following).
func cleanupStaleOpenDirs(tmpRoot string, maxAge time.Duration) {
	entries, err := os.ReadDir(tmpRoot)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), openTempDirPrefix) {
			continue
		}
		p := filepath.Join(tmpRoot, e.Name())
		fi, err := os.Lstat(p)
		if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if fi.ModTime().Before(cutoff) {
			_ = os.RemoveAll(p) // RemoveAll does not follow symlinks inside the dir
		}
	}
}

// downloadToPrivateTempAndOpen downloads a remote file into a freshly created
// private temp directory (0700) under a sanitized name, closes it (checking the
// close error) and only then hands it to the default application.
func downloadToPrivateTempAndOpen(
	ctx context.Context,
	itemPath string,
	download func(ctx context.Context, w io.Writer) error,
) (err error) {
	cleanupStaleOpenDirs(os.TempDir(), staleOpenDirAge)

	dir, err := os.MkdirTemp("", openTempDirPrefix+"*")
	if err != nil {
		return fmt.Errorf("geçici klasör oluşturulamadı: %w", err)
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()

	localPath := filepath.Join(dir, sanitizeOpenFileName(path.Base(itemPath)))
	f, err := os.OpenFile(localPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	dlErr := download(ctx, f)
	closeErr := f.Close()
	if dlErr != nil {
		return dlErr
	}
	if closeErr != nil {
		return fmt.Errorf("geçici dosya kapatılamadı: %w", closeErr)
	}
	return launchDefaultApp(localPath)
}

// validateRenameName rejects names that are empty, "."/"..", or that contain a
// path separator (which would move the item to another directory). '/' is a
// separator everywhere; '\\' only for local paths on Windows; on FTP/SFTP
// servers and POSIX filesystems it is an ordinary file name character.
func validateRenameName(kind FileSourceKind, newName string) error {
	if newName == "" || newName == "." || newName == ".." {
		return fmt.Errorf("geçersiz yeni ad: %q", newName)
	}
	if strings.ContainsRune(newName, '/') {
		return fmt.Errorf("yeni ad yol ayracı içeremez: %q", newName)
	}
	if kind == SourceLocal && (strings.ContainsRune(newName, filepath.Separator) ||
		(runtime.GOOS == "windows" && strings.ContainsRune(newName, '\\'))) {
		return fmt.Errorf("yeni ad yol ayracı içeremez: %q", newName)
	}
	if strings.ContainsRune(newName, 0) {
		return fmt.Errorf("yeni ad geçersiz karakter içeriyor: %q", newName)
	}
	return nil
}

// commitPartUpload moves an uploaded temporary ".part" file onto target.
// renames are tried in order; if all fail, the target is removed and the last
// rename is retried once. keepPart reports whether the caller must keep the
// .part file because it is the only remaining copy of the data.
func commitPartUpload(
	partPath, target string,
	renames []func(from, to string) error,
	removeTarget func(p string) error,
) (keepPart bool, err error) {
	var lastErr error
	for _, rename := range renames {
		if lastErr = rename(partPath, target); lastErr == nil {
			return false, nil
		}
	}
	rmErr := removeTarget(target)
	rErr := renames[len(renames)-1](partPath, target)
	if rErr == nil {
		return false, nil
	}
	if rmErr == nil {
		// The old target is gone: the .part file is the only copy of the data.
		return true, fmt.Errorf("hedef silindi ancak geçici dosya adlandırılamadı (%s -> %s): %w; yeni veriler korunuyor: %s",
			partPath, target, rErr, partPath)
	}
	return false, fmt.Errorf("geçici dosya adlandırılamadı (%s -> %s): %w (hedef silinemedi: %v)", partPath, target, rErr, rmErr)
}
