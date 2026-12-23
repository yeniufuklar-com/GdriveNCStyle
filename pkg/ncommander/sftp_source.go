package ncommander

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/fsutil"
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

	// Host key pinning (TOFU, known_hosts.json): the first key seen for
	// host:port is recorded, a different key later is rejected. When a key is
	// recorded, only its algorithm is offered (OpenSSH behaviour), so a server
	// adding another key type does not look like a changed key.
	var (
		hostKeyMu  sync.Mutex
		hostKeyErr error
	)
	pin := sftpHostKeyCallback(s.profile.Host, s.profile.Port)
	newConfig := func(hostKeyAlgos []string) *ssh.ClientConfig {
		return &ssh.ClientConfig{
			User: s.profile.Username,
			Auth: authMethods,
			HostKeyCallback: func(hostname string, remote net.Addr, key ssh.PublicKey) error {
				err := pin(hostname, remote, key)
				if err != nil {
					hostKeyMu.Lock()
					hostKeyErr = err
					hostKeyMu.Unlock()
				}
				return err
			},
			HostKeyAlgorithms: hostKeyAlgos,
			Timeout:           10 * time.Second,
		}
	}

	addr := net.JoinHostPort(s.profile.Host, fmt.Sprintf("%d", s.profile.Port))
	dialFailed := false
	handshake := func(cfg *ssh.ClientConfig) (ssh.Conn, <-chan ssh.NewChannel, <-chan *ssh.Request, error) {
		conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
		if err != nil {
			dialFailed = true
			return nil, nil, nil, fmt.Errorf("SFTP sunucusuna ulaşılamadı (%s): %w", addr, err)
		}
		dialFailed = false
		c, ch, rq, err := ssh.NewClientConn(conn, addr, cfg)
		if err != nil {
			_ = conn.Close()
		}
		return c, ch, rq, err
	}

	recordedAlgos := recordedSFTPHostKeyAlgorithms(s.profile.Host, s.profile.Port)
	sshConn, chans, reqs, err := handshake(newConfig(recordedAlgos))
	if err != nil && recordedAlgos != nil && strings.Contains(err.Error(), "no common algorithm for host key") {
		// The server no longer offers the recorded key type: connect without
		// the restriction so the pin check reports a [HOSTKEY_MISMATCH] the
		// user can act on, instead of an opaque negotiation error.
		sshConn, chans, reqs, err = handshake(newConfig(nil))
	}
	if err != nil {
		hostKeyMu.Lock()
		hkErr := hostKeyErr
		hostKeyMu.Unlock()
		if hkErr != nil {
			// Surface the pinning error itself (errors.Is / [HOSTKEY_MISMATCH]),
			// not a misleading "authentication failed".
			return nil, fmt.Errorf("SFTP sunucu kimliği doğrulanamadı (%s): %w", addr, hkErr)
		}
		if dialFailed {
			return nil, err
		}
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

// ResetConnections drops the cached SSH/SFTP connection so the next operation
// dials again and re-verifies the host key. The source stays usable.
func (s *SFTPFileSource) ResetConnections() {
	s.Close()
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

	// WP5: no per-file MkdirAll (one Stat round trip per file); the engine
	// ensures every target folder once per job. Nothing has been read from
	// source yet, so a missing parent is created and the create retried once.
	partPath := fmt.Sprintf("%s.part.%d", cleanPath, fsutil.UniqueNano())
	dstFile, err := c.Create(partPath)
	if err != nil && parentDir != "/" && parentDir != "." {
		if mkErr := c.MkdirAll(parentDir); mkErr != nil {
			err = errors.Join(err, fmt.Errorf("SFTP klasörü oluşturulamadı (%s): %w", parentDir, mkErr))
		} else {
			dstFile, err = c.Create(partPath)
		}
	}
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

	// Rename part file to cleanPath (posix-rename@openssh.com first: atomic replace)
	keepPart, commitErr := commitPartUpload(partPath, cleanPath,
		[]func(from, to string) error{c.PosixRename, c.Rename}, c.Remove)
	if commitErr != nil {
		if keepPart {
			success = true // the .part is now the only copy of the data: never delete it
		}
		return fmt.Errorf("SFTP: %w", commitErr)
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

// CreateDirectoryTracked implements DirCreationTracker (WP7): the missing
// levels are found with Stat and created one by one with Mkdir (success =
// created by this call). When Stat cannot tell (e.g. permission denied on an
// ancestor) it falls back to MkdirAll and reports nothing.
func (s *SFTPFileSource) CreateDirectoryTracked(ctx context.Context, dirPath string) ([]CreatedDir, error) {
	c, err := s.connect()
	if err != nil {
		return nil, err
	}
	cleanPath := s.normalizeSFTPPath(dirPath)
	if cleanPath == "/" {
		return nil, nil
	}
	return ensureDirTracked(cleanPath,
		func(p string) string {
			parent := path.Dir(p)
			if parent == "/" || parent == "." {
				return "" // the server root always exists
			}
			return parent
		},
		func(p string) (bool, error) {
			fi, err := c.Stat(p)
			if err != nil {
				return false, err
			}
			return fi.IsDir(), nil
		},
		c.Mkdir,
		c.MkdirAll,
	)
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
	if err := validateRenameName(SourceSFTP, newName); err != nil {
		return err
	}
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
	return fetchRemoteContentLimited(ctx,
		func(ctx context.Context) (*FileEntry, error) { return s.Stat(ctx, itemPath) },
		func(ctx context.Context, w io.Writer) error { return s.Download(ctx, itemPath, w, nil) },
	)
}

func (s *SFTPFileSource) SaveContent(ctx context.Context, itemPath string, content string) error {
	reader := strings.NewReader(content)
	return s.Upload(ctx, reader, itemPath, int64(len(content)), nil, nil)
}

func (s *SFTPFileSource) OpenDefault(ctx context.Context, itemPath string) error {
	return downloadToPrivateTempAndOpen(ctx, s.normalizeSFTPPath(itemPath),
		func(ctx context.Context, w io.Writer) error { return s.Download(ctx, itemPath, w, nil) },
	)
}
