package ncommander

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const ComputerRootPath = ""

// LocalFileSource implements FileSource for the local Windows filesystem
type LocalFileSource struct{}

func NewLocalFileSource() *LocalFileSource {
	return &LocalFileSource{}
}

func (s *LocalFileSource) Kind() FileSourceKind {
	return SourceLocal
}

// GetDrives lists available Windows drive letters
func GetDrives() []FileEntry {
	var drives []FileEntry
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	procGetLogicalDrives := kernel32.NewProc("GetLogicalDrives")

	ret, _, _ := procGetLogicalDrives.Call()
	bitmask := uint32(ret)

	for i := 0; i < 26; i++ {
		if (bitmask & (1 << i)) != 0 {
			driveLetter := string(rune('A'+i)) + ":\\"
			// Check if accessible
			label := driveLetter
			if _, err := os.Stat(driveLetter); err == nil {
				label = fmt.Sprintf("%s (Sürücü)", driveLetter)
			}
			drives = append(drives, FileEntry{
				Name:        label,
				FullPath:    driveLetter,
				IsDir:       true,
				Size:        0,
				SizeDisplay: "",
				TypeLabel:   "Yerel Disk",
				ModTimeStr:  "",
				Extension:   "",
			})
		}
	}
	return drives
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
		fi, err := de.Info()
		var size int64
		var modTime *time.Time
		var modTimeStr string
		var isDir = de.IsDir()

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
	f, err := os.Open(remotePath)
	if err != nil {
		return err
	}
	defer f.Close()

	info, err := f.Stat()
	var total int64
	if err == nil {
		total = info.Size()
	}

	buf := make([]byte, 128*1024)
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
	dir := filepath.Dir(remotePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	f, err := os.Create(remotePath)
	if err != nil {
		return err
	}
	defer f.Close()

	buf := make([]byte, 128*1024)
	var transferred int64

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		n, rErr := source.Read(buf)
		if n > 0 {
			wN, wErr := f.Write(buf[:n])
			if wErr != nil {
				return wErr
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

	if modTime != nil {
		_ = os.Chtimes(remotePath, *modTime, *modTime)
	}

	return nil
}

func (s *LocalFileSource) Delete(ctx context.Context, path string) error {
	return os.RemoveAll(path)
}

func (s *LocalFileSource) CreateDirectory(ctx context.Context, path string) error {
	return os.MkdirAll(path, 0755)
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
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	t := info.ModTime()
	entry := &FileEntry{
		Name:        info.Name(),
		FullPath:    path,
		Size:        info.Size(),
		IsDir:       info.IsDir(),
		ModifiedUtc: &t,
		Extension:   strings.TrimPrefix(filepath.Ext(info.Name()), "."),
	}
	return entry, nil
}

func (s *LocalFileSource) Rename(ctx context.Context, oldPath string, newName string) error {
	cleanOld := filepath.Clean(oldPath)
	newPath := filepath.Join(filepath.Dir(cleanOld), newName)
	return os.Rename(cleanOld, newPath)
}

func (s *LocalFileSource) GetContent(ctx context.Context, path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	// Limit preview to 10MB to avoid freezing
	if info.Size() > 10*1024*1024 {
		return "", fmt.Errorf("dosya çok büyük (maksimum 10 MB önizlenebilir)")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (s *LocalFileSource) SaveContent(ctx context.Context, path string, content string) error {
	return os.WriteFile(path, []byte(content), 0644)
}

func (s *LocalFileSource) OpenDefault(ctx context.Context, path string) error {
	cmd := exec.Command("cmd", "/c", "start", "", path)
	return cmd.Start()
}
