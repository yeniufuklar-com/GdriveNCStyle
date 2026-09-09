package ncommander

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jlaffaye/ftp"
	"gdrive_mirror_wails/pkg/config"
)

// FTPFileSource implements FileSource for standard FTP and FTPS protocols
type FTPFileSource struct {
	profile config.RemoteServerProfile
	mu      sync.Mutex
	client  *ftp.ServerConn
}

func NewFTPFileSource(profile config.RemoteServerProfile) *FTPFileSource {
	if profile.Port == 0 {
		profile.Port = 21
	}
	if profile.RootPath == "" {
		profile.RootPath = "/"
	}
	return &FTPFileSource{
		profile: profile,
	}
}

func (s *FTPFileSource) Kind() FileSourceKind {
	return SourceFTP
}

func (s *FTPFileSource) GetProfile() config.RemoteServerProfile {
	return s.profile
}

func (s *FTPFileSource) connect() (*ftp.ServerConn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.client != nil {
		if err := s.client.NoOp(); err == nil {
			return s.client, nil
		}
		_ = s.client.Quit()
		s.client = nil
	}

	addr := fmt.Sprintf("%s:%d", s.profile.Host, s.profile.Port)
	opts := []ftp.DialOption{
		ftp.DialWithTimeout(10 * time.Second),
		ftp.DialWithDisabledEPSV(!s.profile.Passive),
	}

	if s.profile.TLS || strings.EqualFold(s.profile.Protocol, "ftps") {
		opts = append(opts, ftp.DialWithTLS(&tls.Config{
			InsecureSkipVerify: true,
		}))
	}

	c, err := ftp.Dial(addr, opts...)
	if err != nil {
		return nil, fmt.Errorf("FTP bağlantı hatası (%s): %w", addr, err)
	}

	user := s.profile.Username
	pass := s.profile.Password
	if user == "" {
		user = "anonymous"
		pass = "anonymous"
	}

	if err := c.Login(user, pass); err != nil {
		_ = c.Quit()
		return nil, fmt.Errorf("FTP kimlik doğrulama başarısız (%s): %w", user, err)
	}

	s.client = c
	return s.client, nil
}

func (s *FTPFileSource) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil {
		_ = s.client.Quit()
		s.client = nil
	}
}

func (s *FTPFileSource) normalizeFTPPath(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	p = path.Clean(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}

func (s *FTPFileSource) List(ctx context.Context, targetPath string) ([]FileEntry, error) {
	c, err := s.connect()
	if err != nil {
		return nil, err
	}

	cleanPath := s.normalizeFTPPath(targetPath)
	if cleanPath == "" {
		cleanPath = "/"
	}

	entries, err := c.List(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("FTP listeleme hatası (%s): %w", cleanPath, err)
	}

	var results []FileEntry
	for _, entry := range entries {
		if entry.Name == "." || entry.Name == ".." {
			continue
		}

		isDir := (entry.Type == ftp.EntryTypeFolder)
		full := path.Join(cleanPath, entry.Name)
		modTime := entry.Time
		modStr := modTime.Format("02.01.2006 15:04")
		ext := strings.TrimPrefix(path.Ext(entry.Name), ".")

		results = append(results, FileEntry{
			Name:        entry.Name,
			FullPath:    full,
			IsDir:       isDir,
			Size:        int64(entry.Size),
			SizeDisplay: FormatSizeDisplay(int64(entry.Size), isDir),
			TypeLabel:   ComputeTypeLabel(entry.Name, isDir),
			ModifiedUtc: &modTime,
			ModTimeStr:  modStr,
			Extension:   ext,
		})
	}

	sort.Slice(results, func(i, j int) bool {
		if results[i].IsDir != results[j].IsDir {
			return results[i].IsDir
		}
		return strings.ToLower(results[i].Name) < strings.ToLower(results[j].Name)
	})

	return results, nil
}

func (s *FTPFileSource) Download(ctx context.Context, remotePath string, target io.Writer, progress func(transferred int64, total int64)) error {
	c, err := s.connect()
	if err != nil {
		return err
	}

	cleanPath := s.normalizeFTPPath(remotePath)
	resp, err := c.Retr(cleanPath)
	if err != nil {
		return fmt.Errorf("FTP indirme hatası (%s): %w", cleanPath, err)
	}
	defer resp.Close()

	buf := make([]byte, 64*1024)
	var transferred int64

	for {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}

		n, rErr := resp.Read(buf)
		if n > 0 {
			if _, wErr := target.Write(buf[:n]); wErr != nil {
				return wErr
			}
			transferred += int64(n)
			if progress != nil {
				progress(transferred, -1)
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

func (s *FTPFileSource) Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(transferred int64, total int64)) error {
	c, err := s.connect()
	if err != nil {
		return err
	}

	cleanPath := s.normalizeFTPPath(remotePath)
	parentDir := path.Dir(cleanPath)
	if parentDir != "/" && parentDir != "." {
		_ = s.createDirRecursive(c, parentDir)
	}

	pr, pw := io.Pipe()
	var transferred atomic.Int64
	errChan := make(chan error, 1)

	go func() {
		defer pw.Close()
		buf := make([]byte, 64*1024)
		for {
			if ctx != nil && ctx.Err() != nil {
				_ = pw.CloseWithError(ctx.Err())
				return
			}
			n, rErr := source.Read(buf)
			if n > 0 {
				if _, wErr := pw.Write(buf[:n]); wErr != nil {
					_ = pw.CloseWithError(wErr)
					return
				}
				cur := transferred.Add(int64(n))
				if progress != nil {
					progress(cur, totalBytes)
				}
			}
			if rErr != nil {
				if rErr != io.EOF {
					_ = pw.CloseWithError(rErr)
				}
				return
			}
		}
	}()

	go func() {
		errChan <- c.Stor(cleanPath, pr)
	}()

	storErr := <-errChan
	if storErr != nil {
		return fmt.Errorf("FTP yükleme hatası (%s): %w", cleanPath, storErr)
	}

	return nil
}

func (s *FTPFileSource) Delete(ctx context.Context, itemPath string) error {
	c, err := s.connect()
	if err != nil {
		return err
	}

	cleanPath := s.normalizeFTPPath(itemPath)

	// Try file delete first
	err = c.Delete(cleanPath)
	if err == nil {
		return nil
	}

	// If file delete failed, try directory recursive delete
	err = c.RemoveDirRecur(cleanPath)
	if err == nil {
		return nil
	}

	return c.RemoveDir(cleanPath)
}

func (s *FTPFileSource) createDirRecursive(c *ftp.ServerConn, dirPath string) error {
	clean := s.normalizeFTPPath(dirPath)
	parts := strings.Split(strings.Trim(clean, "/"), "/")
	current := ""

	for _, p := range parts {
		if p == "" {
			continue
		}
		current += "/" + p
		_ = c.MakeDir(current)
	}
	return nil
}

func (s *FTPFileSource) CreateDirectory(ctx context.Context, dirPath string) error {
	c, err := s.connect()
	if err != nil {
		return err
	}
	return s.createDirRecursive(c, dirPath)
}

func (s *FTPFileSource) Exists(ctx context.Context, itemPath string) (bool, error) {
	c, err := s.connect()
	if err != nil {
		return false, err
	}

	cleanPath := s.normalizeFTPPath(itemPath)
	parent := path.Dir(cleanPath)
	base := path.Base(cleanPath)

	entries, err := c.List(parent)
	if err != nil {
		return false, nil
	}

	for _, e := range entries {
		if strings.EqualFold(e.Name, base) {
			return true, nil
		}
	}
	return false, nil
}

func (s *FTPFileSource) Stat(ctx context.Context, itemPath string) (*FileEntry, error) {
	c, err := s.connect()
	if err != nil {
		return nil, err
	}

	cleanPath := s.normalizeFTPPath(itemPath)
	parent := path.Dir(cleanPath)
	base := path.Base(cleanPath)

	entries, err := c.List(parent)
	if err != nil {
		return nil, err
	}

	for _, e := range entries {
		if strings.EqualFold(e.Name, base) {
			t := e.Time
			return &FileEntry{
				Name:        e.Name,
				FullPath:    itemPath,
				Size:        int64(e.Size),
				IsDir:       e.Type == ftp.EntryTypeFolder,
				ModifiedUtc: &t,
				Extension:   strings.TrimPrefix(path.Ext(e.Name), "."),
			}, nil
		}
	}
	return nil, fmt.Errorf("FTP öğesi bulunamadı: %s", itemPath)
}

func (s *FTPFileSource) Rename(ctx context.Context, oldPath string, newName string) error {
	c, err := s.connect()
	if err != nil {
		return err
	}
	cleanOld := s.normalizeFTPPath(oldPath)
	parent := path.Dir(cleanOld)
	newPath := path.Join(parent, newName)
	return c.Rename(cleanOld, newPath)
}

func (s *FTPFileSource) GetContent(ctx context.Context, itemPath string) (string, error) {
	var buf bytes.Buffer
	err := s.Download(ctx, itemPath, &buf, nil)
	if err != nil {
		return "", err
	}
	return buf.String(), nil
}

func (s *FTPFileSource) SaveContent(ctx context.Context, itemPath string, content string) error {
	reader := strings.NewReader(content)
	return s.Upload(ctx, reader, itemPath, int64(len(content)), nil, nil)
}

func (s *FTPFileSource) OpenDefault(ctx context.Context, itemPath string) error {
	tempFile := filepath.Join(os.TempDir(), path.Base(itemPath))
	f, err := os.Create(tempFile)
	if err != nil {
		return err
	}
	defer f.Close()

	if err := s.Download(ctx, itemPath, f, nil); err != nil {
		return err
	}

	if runtime.GOOS == "windows" {
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", tempFile).Start()
	}
	return exec.Command("open", tempFile).Start()
}
