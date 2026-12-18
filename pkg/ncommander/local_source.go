package ncommander

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/fsutil"
)

var localIOBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 1024*1024)
		return &b
	},
}

const ComputerRootPath = ""

// LocalFileSource implements FileSource for the local filesystem (cross-platform)
type LocalFileSource struct{}

func NewLocalFileSource() *LocalFileSource {
	return &LocalFileSource{}
}

func (s *LocalFileSource) Kind() FileSourceKind {
	return SourceLocal
}

func (s *LocalFileSource) List(ctx context.Context, path string) ([]FileEntry, error) {
	if path == ComputerRootPath {
		return GetDrives(), nil
	}

	cleanPath := filepath.Clean(path)
	info, err := os.Stat(cleanPath)
	if err != nil {
		if os.IsNotExist(err) {
			return GetDrives(), nil
		}
		return nil, err
	}

	if !info.IsDir() {
		return nil, fmt.Errorf("seçilen yol bir klasör değil: %s", path)
	}

	dirEntries, err := os.ReadDir(cleanPath)
	if err != nil {
		return nil, err
	}

	var entries []FileEntry
	for _, de := range dirEntries {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}

		fullPath := filepath.Join(cleanPath, de.Name())
		isSymlink := de.Type()&os.ModeSymlink != 0
		fi, err := de.Info()
		var size int64
		var modTime *time.Time
		var modTimeStr string
		var isDir = de.IsDir()
		if isSymlink && !isDir {
			if targetFi, sErr := os.Stat(fullPath); sErr == nil && targetFi.IsDir() {
				isDir = true
			}
		}

		if err == nil {
			size = fi.Size()
			t := fi.ModTime().UTC()
			modTime = &t
			modTimeStr = fi.ModTime().Format("02.01.2006 15:04")
		}

		ext := filepath.Ext(de.Name())
		entries = append(entries, FileEntry{
			Name:        de.Name(),
			FullPath:    fullPath,
			IsDir:       isDir,
			IsSymlink:   isSymlink,
			Size:        size,
			SizeDisplay: FormatSizeDisplay(size, isDir),
			TypeLabel:   ComputeTypeLabel(de.Name(), isDir),
			ModifiedUtc: modTime,
			ModTimeStr:  modTimeStr,
			Extension:   ext,
		})
	}

	return entries, nil
}

func (s *LocalFileSource) Download(ctx context.Context, remotePath string, target io.Writer, progress func(transferred int64, total int64)) error {
	lstatInfo, lErr := os.Lstat(remotePath)
	if lErr != nil {
		return lErr
	}
	if lstatInfo.Mode()&(os.ModeNamedPipe|os.ModeSocket|os.ModeDevice|os.ModeCharDevice) != 0 {
		return fmt.Errorf("özel dosya türleri (FIFO, Socket, Cihaz) aktarılamaz: %s", remotePath)
	}

	statInfo, sErr := os.Stat(remotePath)
	if sErr != nil {
		return sErr
	}
	if statInfo.IsDir() {
		return fmt.Errorf("seçilen yol bir klasördür, dosya olarak indirilemez: %s", remotePath)
	}
	if statInfo.Mode()&(os.ModeNamedPipe|os.ModeSocket|os.ModeDevice|os.ModeCharDevice) != 0 {
		return fmt.Errorf("özel dosya türleri (FIFO, Socket, Cihaz) aktarılamaz: %s", remotePath)
	}

	f, err := os.Open(remotePath)
	if err != nil {
		return err
	}
	defer f.Close()

	total := statInfo.Size()

	bufPtr := localIOBufPool.Get().(*[]byte)
	defer localIOBufPool.Put(bufPtr)
	buf := *bufPtr
	var transferred int64

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		n, rErr := f.Read(buf)
		if n > 0 {
			wN, wErr := target.Write(buf[:n])
			if wErr != nil {
				return wErr
			}
			if wN < n {
				return io.ErrShortWrite
			}
			transferred += int64(wN)
			if progress != nil {
				progress(transferred, total)
			}
		}
		if rErr != nil {
			if rErr == io.EOF {
				break
			}
			return rErr
		}
	}

	return nil
}

func (s *LocalFileSource) Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(transferred int64, total int64)) error {
	cleanPath := filepath.Clean(remotePath)
	if st, err := os.Stat(cleanPath); err == nil && st.IsDir() {
		return fmt.Errorf("hedef yol bir klasördür, dosya yazılamaz: %s", cleanPath)
	}

	dir := filepath.Dir(cleanPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	tmpFile, err := os.CreateTemp(dir, ".gdrivetools-tmp-*")
	if err != nil {
		return err
	}
	partPath := tmpFile.Name()

	success := false
	defer func() {
		_ = tmpFile.Close()
		if !success {
			_ = os.Remove(partPath)
		}
	}()

	bufPtr := localIOBufPool.Get().(*[]byte)
	defer localIOBufPool.Put(bufPtr)
	buf := *bufPtr
	var transferred int64

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		n, rErr := source.Read(buf)
		if n > 0 {
			wN, wErr := tmpFile.Write(buf[:n])
			if wErr != nil {
				return wErr
			}
			if wN < n {
				return io.ErrShortWrite
			}
			transferred += int64(wN)
			if progress != nil {
				progress(transferred, totalBytes)
			}
		}
		if rErr != nil {
			if rErr == io.EOF {
				break
			}
			return rErr
		}
	}

	if totalBytes >= 0 && transferred != totalBytes {
		return fmt.Errorf("eksik yerel yazım: beklenen %d, yazılan %d bayt", totalBytes, transferred)
	}

	// Flush and close before rename
	if err := tmpFile.Sync(); err != nil {
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}

	// os.Rename replaces an existing destination on every platform (MoveFileEx
	// with MOVEFILE_REPLACE_EXISTING on Windows). Do NOT remove the destination
	// first: if the rename then failed, the existing file would be lost.
	if err := os.Rename(partPath, cleanPath); err != nil {
		return fmt.Errorf("geçici dosya adlandırılamadı (%s -> %s): %w", partPath, cleanPath, err)
	}
	success = true

	if modTime != nil {
		_ = os.Chtimes(cleanPath, *modTime, *modTime)
	}

	return nil
}

func isRootOrVolume(clean string) bool {
	if clean == "" || clean == "." || clean == "/" || clean == "\\" || clean == string(filepath.Separator) {
		return true
	}
	vol := filepath.VolumeName(clean)
	if vol != "" {
		rest := strings.TrimPrefix(clean, vol)
		// "C:." is what filepath.Clean makes of "C:": the drive's current
		// directory, not a folder the user picked.
		if rest == "" || rest == "." || rest == "\\" || rest == "/" {
			return true
		}
	}
	return false
}

func isProtectedSystemPath(clean string) bool {
	homeDir, _ := os.UserHomeDir()
	sysRoot := os.Getenv("SystemRoot")
	if sysRoot == "" {
		sysRoot = os.Getenv("WINDIR")
	}
	return isProtectedSystemPathWithEnv(clean, runtime.GOOS, homeDir, sysRoot)
}

func isProtectedSystemPathWithEnv(clean, goos, homeDir, sysRoot string) bool {
	if clean == "" {
		return false
	}

	if goos == "windows" {
		if sysRoot == "" {
			sysRoot = `C:\Windows`
		}
		targets := []string{
			sysRoot,
			`C:\Program Files`,
			`C:\Program Files (x86)`,
			`C:\ProgramData`,
			`C:\Users`,
		}
		if homeDir != "" {
			targets = append(targets, homeDir)
		}

		cleanNorm := normalizeWindowsPathForCompare(clean)
		for _, target := range targets {
			if strings.EqualFold(cleanNorm, normalizeWindowsPathForCompare(target)) {
				return true
			}
		}
		return false
	}

	// Linux, Darwin, and other Unix-like systems
	targets := []string{
		"/bin",
		"/boot",
		"/dev",
		"/etc",
		"/lib",
		"/lib64",
		"/proc",
		"/root",
		"/sbin",
		"/sys",
		"/usr",
		"/var",
		"/home",
		"/opt",
	}

	if goos == "darwin" {
		targets = append(targets,
			"/System",
			"/Applications",
			"/Library",
			"/Users",
			"/private",
			"/private/etc",
			"/private/var",
		)
	}

	if homeDir != "" {
		targets = append(targets, filepath.Clean(homeDir))
	}

	cleanNorm := filepath.Clean(clean)
	for _, target := range targets {
		if cleanNorm == filepath.Clean(target) {
			return true
		}
	}
	return false
}

func normalizeWindowsPathForCompare(p string) string {
	p = strings.ReplaceAll(p, "/", "\\")
	for strings.Contains(p, "\\\\") {
		p = strings.ReplaceAll(p, "\\\\", "\\")
	}
	p = strings.TrimRight(p, "\\")
	return p
}

func validateLocalDeleteTarget(path string) (string, os.FileInfo, error) {
	clean := filepath.Clean(path)
	if isRootOrVolume(clean) {
		return "", nil, fmt.Errorf("kök dizin silinemez: %s", path)
	}
	// "C:x" is relative to drive C's current directory, whatever that is at
	// the moment; never delete through such a path.
	if vol := filepath.VolumeName(clean); vol != "" && len(vol) == 2 {
		if rest := clean[len(vol):]; rest == "" || (rest[0] != '\\' && rest[0] != '/') {
			return "", nil, fmt.Errorf("sürücüye göreli yol silinemez: %s", path)
		}
	}
	if isProtectedSystemPath(clean) {
		return "", nil, fmt.Errorf("korunan sistem klasörü silinemez: %s", path)
	}
	fi, err := os.Lstat(clean)
	if err != nil {
		return "", nil, err
	}
	if fi.IsDir() && fi.Mode()&os.ModeSymlink == 0 {
		if realPath, err := filepath.EvalSymlinks(clean); err == nil {
			realClean := filepath.Clean(realPath)
			if isRootOrVolume(realClean) || isProtectedSystemPath(realClean) {
				return "", nil, fmt.Errorf("korunan sistem klasörü silinemez: %s", path)
			}
		}
	}
	return clean, fi, nil
}

// Trash moves a local file, symlink, or directory into the OS Trash / Recycle Bin.
func (s *LocalFileSource) Trash(ctx context.Context, path string) error {
	clean, _, err := validateLocalDeleteTarget(path)
	if err != nil {
		return err
	}
	return moveToSystemTrash(ctx, clean)
}

func (s *LocalFileSource) Delete(ctx context.Context, path string) error {
	return s.DeleteWithProgress(ctx, path, nil)
}

// DeleteWithProgress permanently deletes a local file, symlink, or directory tree,
// parallelizing large leaf-file sets and reporting deleted item counts via onProgress.
func (s *LocalFileSource) DeleteWithProgress(ctx context.Context, path string, onProgress func(itemName string, deletedCount int64)) error {
	clean, fi, err := validateLocalDeleteTarget(path)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		if err := os.Remove(clean); err != nil {
			return err
		}
		if onProgress != nil {
			onProgress(filepath.Base(clean), 1)
		}
		return nil
	}
	var counter atomic.Int64
	return removeAllWithProgress(ctx, clean, &counter, onProgress)
}

func removeAllWithContext(ctx context.Context, dir string) error {
	var counter atomic.Int64
	return removeAllWithProgress(ctx, dir, &counter, nil)
}

func removeAllWithProgress(ctx context.Context, dir string, counter *atomic.Int64, onProgress func(itemName string, deletedCount int64)) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	leafPaths := make([]string, 0, len(entries))
	subDirs := make([]string, 0)
	for _, de := range entries {
		childPath := filepath.Join(dir, de.Name())
		// İçerideki symlink'leri asla takip etme, os.Remove ile yalnızca bağı sil.
		if de.Type()&os.ModeSymlink != 0 || !de.IsDir() {
			leafPaths = append(leafPaths, childPath)
		} else {
			subDirs = append(subDirs, childPath)
		}
	}

	if len(leafPaths) > 16 {
		if err := removeLeafBatchConcurrent(ctx, leafPaths, counter, onProgress); err != nil {
			return err
		}
	} else {
		for _, childPath := range leafPaths {
			if ctx != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			if err := removeFileOrSymlink(childPath); err != nil && !os.IsNotExist(err) {
				return err
			}
			n := counter.Add(1)
			if onProgress != nil {
				onProgress(filepath.Base(childPath), n)
			}
		}
	}

	for _, childDir := range subDirs {
		if err := removeAllWithProgress(ctx, childDir, counter, onProgress); err != nil {
			return err
		}
	}

	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if err := removeFileOrSymlink(dir); err != nil && !os.IsNotExist(err) {
		return err
	}
	n := counter.Add(1)
	if onProgress != nil {
		onProgress(filepath.Base(dir), n)
	}
	return nil
}

func removeLeafBatchConcurrent(ctx context.Context, paths []string, counter *atomic.Int64, onProgress func(itemName string, deletedCount int64)) error {
	baseCtx := ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	wCtx, wCancel := context.WithCancel(baseCtx)
	defer wCancel()

	const maxWorkers = 6
	workers := maxWorkers
	if len(paths) < workers {
		workers = len(paths)
	}

	var idx atomic.Int64
	var firstErr error
	var errOnce sync.Once
	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if wCtx.Err() != nil {
					errOnce.Do(func() { firstErr = wCtx.Err() })
					return
				}
				i := int(idx.Add(1) - 1)
				if i >= len(paths) {
					return
				}
				p := paths[i]
				if err := removeFileOrSymlink(p); err != nil && !os.IsNotExist(err) {
					errOnce.Do(func() {
						firstErr = err
						wCancel()
					})
					return
				}
				n := counter.Add(1)
				if onProgress != nil {
					onProgress(filepath.Base(p), n)
				}
			}
		}()
	}

	wg.Wait()
	return firstErr
}

func removeFileOrSymlink(path string) error {
	err := os.Remove(path)
	if err == nil || os.IsNotExist(err) {
		return nil
	}
	if runtime.GOOS == "windows" {
		if chErr := os.Chmod(path, 0666); chErr == nil {
			if retryErr := os.Remove(path); retryErr == nil || os.IsNotExist(retryErr) {
				return nil
			}
		}
	}
	return err
}

func (s *LocalFileSource) RemoveEmptyDirectory(ctx context.Context, path string) error {
	clean := filepath.Clean(path)
	if isRootOrVolume(clean) {
		return fmt.Errorf("kök dizin silinemez: %s", path)
	}
	if isProtectedSystemPath(clean) {
		return fmt.Errorf("korunan sistem klasörü silinemez: %s", path)
	}
	return os.Remove(clean)
}

func (s *LocalFileSource) RemoveEmptyDir(ctx context.Context, path string) error {
	return s.RemoveEmptyDirectory(ctx, path)
}

func (s *LocalFileSource) CreateDirectory(ctx context.Context, path string) error {
	return os.MkdirAll(path, 0755)
}

// CreateDirectoryTracked implements DirCreationTracker (WP7): like
// CreateDirectory, but one level at a time with os.Mkdir, so every level this
// call created is known exactly (Mkdir success = created here; an existing
// level is never reported).
func (s *LocalFileSource) CreateDirectoryTracked(ctx context.Context, path string) ([]CreatedDir, error) {
	clean := filepath.Clean(path)
	return ensureDirTracked(clean,
		filepath.Dir,
		func(p string) (bool, error) {
			fi, err := os.Stat(p)
			if err != nil {
				return false, err
			}
			return fi.IsDir(), nil
		},
		func(p string) error { return os.Mkdir(p, 0755) },
		func(p string) error { return os.MkdirAll(p, 0755) },
	)
}

func (s *LocalFileSource) Exists(ctx context.Context, path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}

func (s *LocalFileSource) Stat(ctx context.Context, path string) (*FileEntry, error) {
	lfi, lerr := os.Lstat(path)
	if lerr != nil {
		return nil, lerr
	}
	isSymlink := lfi.Mode()&os.ModeSymlink != 0

	info, err := os.Stat(path)
	if err != nil {
		if isSymlink {
			t := lfi.ModTime()
			return &FileEntry{
				Name:        lfi.Name(),
				FullPath:    path,
				Size:        lfi.Size(),
				IsDir:       false,
				IsSymlink:   true,
				ModifiedUtc: &t,
				Extension:   strings.TrimPrefix(filepath.Ext(lfi.Name()), "."),
			}, nil
		}
		return nil, err
	}

	t := info.ModTime()
	entry := &FileEntry{
		Name:        info.Name(),
		FullPath:    path,
		Size:        info.Size(),
		IsDir:       info.IsDir(),
		IsSymlink:   isSymlink,
		ModifiedUtc: &t,
		Extension:   strings.TrimPrefix(filepath.Ext(info.Name()), "."),
	}
	return entry, nil
}

func (s *LocalFileSource) Rename(ctx context.Context, oldPath string, newName string) error {
	if err := validateRenameName(SourceLocal, newName); err != nil {
		return err
	}
	cleanOld := filepath.Clean(oldPath)
	newPath := filepath.Join(filepath.Dir(cleanOld), newName)

	oldInfo, err := os.Lstat(cleanOld)
	if err != nil {
		return err
	}
	// Never silently overwrite an existing item. The only exception is when the
	// "existing" target is the very same file (e.g. a case-only rename on a
	// case-insensitive filesystem such as NTFS/APFS).
	if newInfo, statErr := os.Lstat(newPath); statErr == nil {
		if !os.SameFile(oldInfo, newInfo) {
			return fmt.Errorf("hedefte aynı adlı bir öğe zaten mevcut (%s): %w", newName, os.ErrExist)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	return os.Rename(cleanOld, newPath)
}

func (s *LocalFileSource) GetContent(ctx context.Context, path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	// Limit preview to 10MB to avoid freezing
	if info.Size() > maxContentEditBytes {
		return "", errContentTooLarge
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (s *LocalFileSource) SaveContent(ctx context.Context, path string, content string) error {
	target := path
	perm := os.FileMode(0644)

	if li, err := os.Lstat(path); err == nil {
		// Keep symlinks intact: write to the file they point to.
		if li.Mode()&os.ModeSymlink != 0 {
			resolved, rErr := filepath.EvalSymlinks(path)
			if rErr != nil {
				return rErr
			}
			target = resolved
		}
		fi, sErr := os.Stat(target)
		if sErr != nil {
			return sErr
		}
		if fi.IsDir() {
			return fmt.Errorf("hedef yol bir klasördür, dosya yazılamaz: %s", path)
		}
		perm = fi.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	// Atomic replace: a crash or full disk never leaves a truncated file behind.
	return fsutil.WriteFileAtomic(target, []byte(content), perm)
}

func (s *LocalFileSource) OpenDefault(ctx context.Context, path string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("cmd", "/c", "start", "", path).Start()
	case "darwin":
		return exec.Command("open", path).Start()
	default:
		return exec.Command("xdg-open", path).Start()
	}
}
