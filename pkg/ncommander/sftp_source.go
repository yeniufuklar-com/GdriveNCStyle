package ncommander

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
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

	"gdrive_mirror_wails/pkg/config"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

var sftpIOBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 1024*1024)
		return &b
	},
}

// SFTPFileSource implements FileSource for SFTP (SSH File Transfer Protocol)
type SFTPFileSource struct {
	profile config.RemoteServerProfile
	mu      sync.Mutex
	sshConn *ssh.Client
	client  *sftp.Client
}

func NewSFTPFileSource(profile config.RemoteServerProfile) *SFTPFileSource {
	if profile.Port == 0 {
		profile.Port = 22
	}
	if profile.RootPath == "" {
		profile.RootPath = "/"
	}
	return &SFTPFileSource{
		profile: profile,
	}
}

func (s *SFTPFileSource) Kind() FileSourceKind {
	return SourceSFTP
}

func (s *SFTPFileSource) GetProfile() config.RemoteServerProfile {
	return s.profile
}

func (s *SFTPFileSource) connect() (*sftp.Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.client != nil {
		if _, err := s.client.Getwd(); err == nil {
			return s.client, nil
		}
		_ = s.client.Close()
		if s.sshConn != nil {
			_ = s.sshConn.Close()
		}
		s.client = nil
		s.sshConn = nil
	}

	authMethods := make([]ssh.AuthMethod, 0)

	// Private key authentication
	if s.profile.KeyPath != "" {
		keyBytes, err := os.ReadFile(s.profile.KeyPath)
		if err == nil {
			var signer ssh.Signer
			if s.profile.Password != "" {
				signer, err = ssh.ParsePrivateKeyWithPassphrase(keyBytes, []byte(s.profile.Password))
			} else {
				signer, err = ssh.ParsePrivateKey(keyBytes)
			}
			if err == nil {
				authMethods = append(authMethods, ssh.PublicKeys(signer))
			}
		}
	}

	// Password authentication fallback
	if s.profile.Password != "" {
		authMethods = append(authMethods, ssh.Password(s.profile.Password))
	}

	sshConfig := &ssh.ClientConfig{
		User:            s.profile.Username,
		Auth:            authMethods,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // Allow connecting to remote SSH servers
		Timeout:         10 * time.Second,
	}

	addr := net.JoinHostPort(s.profile.Host, fmt.Sprintf("%d", s.profile.Port))
	conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		return nil, fmt.Errorf("SFTP sunucusuna ulaşılamadı (%s): %w", addr, err)
	}

	sshConn, chans, reqs, err := ssh.NewClientConn(conn, addr, sshConfig)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("SFTP/SSH kimlik doğrulama başarısız (%s): %w", s.profile.Username, err)
	}

	client := ssh.NewClient(sshConn, chans, reqs)
	sftpClient, err := sftp.NewClient(
		client,
		sftp.UseConcurrentWrites(true),
		sftp.UseConcurrentReads(true),
		sftp.MaxConcurrentRequestsPerFile(64),
	)
	if err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("SFTP alt sistemi başlatılamadı: %w", err)
	}

	s.sshConn = client
	s.client = sftpClient
	return s.client, nil
}

func (s *SFTPFileSource) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client != nil {
		_ = s.client.Close()
		s.client = nil
	}
	if s.sshConn != nil {
		_ = s.sshConn.Close()
		s.sshConn = nil
	}
}

func (s *SFTPFileSource) normalizeSFTPPath(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	p = path.Clean(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}

func (s *SFTPFileSource) List(ctx context.Context, targetPath string) ([]FileEntry, error) {
	c, err := s.connect()
	if err != nil {
		return nil, err
	}

	cleanPath := s.normalizeSFTPPath(targetPath)
	if cleanPath == "" {
		cleanPath = "/"
	}

	entries, err := c.ReadDir(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("SFTP dizin okuma hatası (%s): %w", cleanPath, err)
	}

	var results []FileEntry
	for _, entry := range entries {
		name := entry.Name()
		if name == "." || name == ".." {
			continue
		}

		isDir := entry.IsDir()
		full := path.Join(cleanPath, name)
		modTime := entry.ModTime()
		modStr := modTime.Format("02.01.2006 15:04")
		ext := strings.TrimPrefix(path.Ext(name), ".")

		results = append(results, FileEntry{
			Name:        name,
			FullPath:    full,
			IsDir:       isDir,
			Size:        entry.Size(),
			SizeDisplay: FormatSizeDisplay(entry.Size(), isDir),
			TypeLabel:   ComputeTypeLabel(name, isDir),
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

func (s *SFTPFileSource) Download(ctx context.Context, remotePath string, target io.Writer, progress func(transferred int64, total int64)) error {
	c, err := s.connect()
	if err != nil {
		return err
	}

	cleanPath := s.normalizeSFTPPath(remotePath)
	srcFile, err := c.Open(cleanPath)
	if err != nil {
		return fmt.Errorf("SFTP kaynak dosya açılamadı (%s): %w", cleanPath, err)
	}
	defer srcFile.Close()

	var totalBytes int64 = -1
	if st, sErr := srcFile.Stat(); sErr == nil && st.Size() >= 0 {
		totalBytes = st.Size()
	}

	bufPtr := sftpIOBufPool.Get().(*[]byte)
	defer sftpIOBufPool.Put(bufPtr)
	buf := *bufPtr
	var transferred int64

	for {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}

		n, rErr := srcFile.Read(buf)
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

	return nil
}

func (s *SFTPFileSource) Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(transferred int64, total int64)) error {
	c, err := s.connect()
	if err != nil {
		return err
	}

	cleanPath := s.normalizeSFTPPath(remotePath)
	parentDir := path.Dir(cleanPath)
	if parentDir != "/" && parentDir != "." {
		_ = c.MkdirAll(parentDir)
	}

	partPath := fmt.Sprintf("%s.part.%d", cleanPath, time.Now().UnixNano())
	dstFile, err := c.Create(partPath)
	if err != nil {
		return fmt.Errorf("SFTP hedef dosya oluşturulamadı (%s): %w", partPath, err)
	}

	success := false
	defer func() {
		_ = dstFile.Close()
		if !success {
			_ = c.Remove(partPath)
		}
	}()

	bufPtr := sftpIOBufPool.Get().(*[]byte)
	defer sftpIOBufPool.Put(bufPtr)
	buf := *bufPtr
	var transferred atomic.Int64

	for {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}

		n, rErr := source.Read(buf)
		if n > 0 {
			wN, wErr := dstFile.Write(buf[:n])
			if wErr != nil {
				return wErr
			}
			if wN < n {
				return io.ErrShortWrite
			}
			cur := transferred.Add(int64(wN))
			if progress != nil {
				progress(cur, totalBytes)
			}
		}
		if rErr != nil {
			if rErr == io.EOF {
				break
			}
			return rErr
		}
	}

	if totalBytes >= 0 && transferred.Load() != totalBytes {
		return fmt.Errorf("eksik SFTP yazımı: beklenen %d, yazılan %d bayt", totalBytes, transferred.Load())
	}

	if err := dstFile.Close(); err != nil {
		return err
	}

	// Rename part file to cleanPath
	if rErr := c.PosixRename(partPath, cleanPath); rErr != nil {
		if rErr2 := c.Rename(partPath, cleanPath); rErr2 != nil {
			_ = c.Remove(cleanPath)
			if rErr3 := c.Rename(partPath, cleanPath); rErr3 != nil {
				return fmt.Errorf("SFTP geçici dosya adlandırılamadı (%s -> %s): %w", partPath, cleanPath, rErr3)
			}
		}
	}
	success = true

	if modTime != nil {
		_ = c.Chtimes(cleanPath, *modTime, *modTime)
	}

	return nil
}

func (s *SFTPFileSource) Delete(ctx context.Context, itemPath string) error {
	c, err := s.connect()
	if err != nil {
		return err
	}

	cleanPath := s.normalizeSFTPPath(itemPath)

	stat, err := c.Stat(cleanPath)
	if err != nil {
		return nil
	}

	if stat.IsDir() {
		return s.removeDirRecursive(c, cleanPath)
	}
	return c.Remove(cleanPath)
}

func (s *SFTPFileSource) RemoveEmptyDirectory(ctx context.Context, dirPath string) error {
	c, err := s.connect()
	if err != nil {
		return err
	}
	cleanPath := s.normalizeSFTPPath(dirPath)
	if cleanPath == "/" || cleanPath == "." || cleanPath == "" {
		return fmt.Errorf("kök dizin silinemez")
	}
	return c.RemoveDirectory(cleanPath)
}

func (s *SFTPFileSource) RemoveEmptyDir(ctx context.Context, dirPath string) error {
	return s.RemoveEmptyDirectory(ctx, dirPath)
}

func (s *SFTPFileSource) removeDirRecursive(c *sftp.Client, dirPath string) error {
	entries, err := c.ReadDir(dirPath)
	if err != nil {
		return c.RemoveDirectory(dirPath)
	}

	for _, e := range entries {
		sub := path.Join(dirPath, e.Name())
		if e.IsDir() {
			_ = s.removeDirRecursive(c, sub)
		} else {
			_ = c.Remove(sub)
		}
	}
	return c.RemoveDirectory(dirPath)
}

func (s *SFTPFileSource) CreateDirectory(ctx context.Context, dirPath string) error {
	c, err := s.connect()
	if err != nil {
		return err
	}
	cleanPath := s.normalizeSFTPPath(dirPath)
	return c.MkdirAll(cleanPath)
}

func (s *SFTPFileSource) Exists(ctx context.Context, itemPath string) (bool, error) {
	c, err := s.connect()
	if err != nil {
		return false, err
	}
	cleanPath := s.normalizeSFTPPath(itemPath)
	if cleanPath == "/" || cleanPath == "." || cleanPath == "" {
		return true, nil
	}
	_, err = c.Stat(cleanPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (s *SFTPFileSource) Stat(ctx context.Context, itemPath string) (*FileEntry, error) {
	c, err := s.connect()
	if err != nil {
		return nil, err
	}
	cleanPath := s.normalizeSFTPPath(itemPath)
	if cleanPath == "/" || cleanPath == "." || cleanPath == "" {
		return &FileEntry{
			Name:        "/",
			FullPath:    "/",
			IsDir:       true,
			TypeLabel:   "SFTP Klasörü",
			SizeDisplay: "-",
		}, nil
	}
	info, err := c.Stat(cleanPath)
	if err != nil {
		if os.IsNotExist(err) && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %v", os.ErrNotExist, err)
		}
		return nil, err
	}
	t := info.ModTime()
	return &FileEntry{
		Name:        info.Name(),
		FullPath:    itemPath,
		Size:        info.Size(),
		IsDir:       info.IsDir(),
		ModifiedUtc: &t,
		Extension:   strings.TrimPrefix(path.Ext(info.Name()), "."),
	}, nil
}

func (s *SFTPFileSource) Rename(ctx context.Context, oldPath string, newName string) error {
	c, err := s.connect()
	if err != nil {
		return err
	}
	cleanOld := s.normalizeSFTPPath(oldPath)
	parent := path.Dir(cleanOld)
	newPath := path.Join(parent, newName)
	return c.Rename(cleanOld, newPath)
}

func (s *SFTPFileSource) GetContent(ctx context.Context, itemPath string) (string, error) {
	var buf bytes.Buffer
	err := s.Download(ctx, itemPath, &buf, nil)
	if err != nil {
		return "", err
	}
	return buf.String(), nil
}

func (s *SFTPFileSource) SaveContent(ctx context.Context, itemPath string, content string) error {
	reader := strings.NewReader(content)
	return s.Upload(ctx, reader, itemPath, int64(len(content)), nil, nil)
}

func (s *SFTPFileSource) OpenDefault(ctx context.Context, itemPath string) error {
	tempFile := filepath.Join(os.TempDir(), path.Base(itemPath))
	f, err := os.Create(tempFile)
	if err != nil {
		return err
	}
	defer f.Close()

	if err := s.Download(ctx, itemPath, f, nil); err != nil {
		return err
	}

	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", tempFile).Start()
	case "darwin":
		return exec.Command("open", tempFile).Start()
	default:
		return exec.Command("xdg-open", tempFile).Start()
	}
}
