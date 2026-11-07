package ncommander

import (
	"bufio"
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
	"time"

	"gdrive_mirror_wails/pkg/config"
	"github.com/jlaffaye/ftp"
)

var ftpIOBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 1024*1024)
		return &b
	},
}

// FTPFileSource implements FileSource for standard FTP and FTPS protocols with concurrent connection pooling
type FTPFileSource struct {
	profile  config.RemoteServerProfile
	mu       sync.Mutex
	pool     chan *ftp.ServerConn
	maxConns int
	curConns int
	closed   bool
}

func NewFTPFileSource(profile config.RemoteServerProfile) *FTPFileSource {
	if profile.Port == 0 {
		profile.Port = 21
	}
	if profile.RootPath == "" {
		profile.RootPath = "/"
	}
	maxConns := 10
	return &FTPFileSource{
		profile:  profile,
		pool:     make(chan *ftp.ServerConn, maxConns),
		maxConns: maxConns,
	}
}

func (s *FTPFileSource) Kind() FileSourceKind {
	return SourceFTP
}

func (s *FTPFileSource) GetProfile() config.RemoteServerProfile {
	return s.profile
}

func (s *FTPFileSource) dialNewConn() (*ftp.ServerConn, error) {
	addr := fmt.Sprintf("%s:%d", s.profile.Host, s.profile.Port)
	opts := []ftp.DialOption{
		ftp.DialWithTimeout(15 * time.Second),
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

	return c, nil
}

func (s *FTPFileSource) acquireConn(ctx context.Context) (*ftp.ServerConn, error) {
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return nil, fmt.Errorf("FTP bağlantı havuzu kapatıldı")
		}
		s.mu.Unlock()

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case c := <-s.pool:
			if err := c.NoOp(); err == nil {
				return c, nil
			}
			_ = c.Quit()
			s.mu.Lock()
			s.curConns--
			s.mu.Unlock()
			continue
		default:
		}

		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return nil, fmt.Errorf("FTP bağlantı havuzu kapatıldı")
		}

		if s.curConns < s.maxConns {
			s.curConns++
			s.mu.Unlock()

			c, err := s.dialNewConn()
			if err != nil {
				s.mu.Lock()
				s.curConns--
				s.mu.Unlock()
				return nil, err
			}
			return c, nil
		}
		s.mu.Unlock()

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case c := <-s.pool:
			if err := c.NoOp(); err == nil {
				return c, nil
			}
			_ = c.Quit()
			s.mu.Lock()
			s.curConns--
			s.mu.Unlock()
		}
	}
}

func (s *FTPFileSource) releaseConn(c *ftp.ServerConn, opErr error) {
	if c == nil {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed || opErr != nil {
		_ = c.Quit()
		s.curConns--
		return
	}

	select {
	case s.pool <- c:
	default:
		_ = c.Quit()
		s.curConns--
	}
}

func (s *FTPFileSource) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()

	for {
		select {
		case c := <-s.pool:
			_ = c.Quit()
			s.mu.Lock()
			s.curConns--
			s.mu.Unlock()
		default:
			return
		}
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

func (s *FTPFileSource) List(ctx context.Context, targetPath string) (results []FileEntry, err error) {
	c, acqErr := s.acquireConn(ctx)
	if acqErr != nil {
		return nil, acqErr
	}
	defer func() {
		s.releaseConn(c, err)
	}()

	cleanPath := s.normalizeFTPPath(targetPath)
	if cleanPath == "" {
		cleanPath = "/"
	}

	entries, listErr := c.List(cleanPath)
	if listErr != nil {
		err = fmt.Errorf("FTP listeleme hatası (%s): %w", cleanPath, listErr)
		return nil, err
	}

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

func (s *FTPFileSource) Download(ctx context.Context, remotePath string, target io.Writer, progress func(transferred int64, total int64)) (err error) {
	c, acqErr := s.acquireConn(ctx)
	if acqErr != nil {
		return acqErr
	}
	defer func() {
		s.releaseConn(c, err)
	}()

	cleanPath := s.normalizeFTPPath(remotePath)
	resp, retrErr := c.Retr(cleanPath)
	if retrErr != nil {
		err = fmt.Errorf("FTP indirme hatası (%s): %w", cleanPath, retrErr)
		return err
	}
	defer resp.Close()

	bufPtr := ftpIOBufPool.Get().(*[]byte)
	defer ftpIOBufPool.Put(bufPtr)
	buf := *bufPtr
	var transferred int64

	for {
		if ctx != nil && ctx.Err() != nil {
			err = ctx.Err()
			return err
		}

		n, rErr := resp.Read(buf)
		if n > 0 {
			wN, wErr := target.Write(buf[:n])
			if wErr != nil {
				err = wErr
				return err
			}
			if wN < n {
				err = io.ErrShortWrite
				return err
			}
			transferred += int64(wN)
			if progress != nil {
				progress(transferred, -1)
			}
		}
		if rErr != nil {
			if rErr == io.EOF {
				break
			}
			err = rErr
			return err
		}
	}

	return nil
}

func (s *FTPFileSource) Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(transferred int64, total int64)) (err error) {
	c, acqErr := s.acquireConn(ctx)
	if acqErr != nil {
		return acqErr
	}
	defer func() {
		s.releaseConn(c, err)
	}()

	cleanPath := s.normalizeFTPPath(remotePath)
	parentDir := path.Dir(cleanPath)
	if parentDir != "/" && parentDir != "." {
		_ = s.createDirRecursive(c, parentDir)
	}

	partPath := fmt.Sprintf("%s.part.%d", cleanPath, time.Now().UnixNano())

	cr := &countingReader{
		reader:     &contextReader{ctx: ctx, r: source},
		total:      totalBytes,
		onProgress: progress,
	}

	bufferedCr := bufio.NewReaderSize(cr, 1024*1024)
	storErr := c.Stor(partPath, bufferedCr)
	if storErr != nil {
		_ = c.Delete(partPath)
		err = fmt.Errorf("FTP yükleme hatası (%s): %w", cleanPath, storErr)
		return err
	}

	if totalBytes >= 0 && cr.transferred != totalBytes {
		_ = c.Delete(partPath)
		err = fmt.Errorf("eksik FTP yazımı: beklenen %d, yazılan %d bayt", totalBytes, cr.transferred)
		return err
	}

	// Rename .part to destination
	if rErr := c.Rename(partPath, cleanPath); rErr != nil {
		_ = c.Delete(cleanPath)
		if rErr2 := c.Rename(partPath, cleanPath); rErr2 != nil {
			_ = c.Delete(partPath)
			err = fmt.Errorf("FTP geçici dosya adlandırılamadı (%s -> %s): %w", partPath, cleanPath, rErr2)
			return err
		}
	}

	return nil
}

func (s *FTPFileSource) Delete(ctx context.Context, itemPath string) (err error) {
	c, acqErr := s.acquireConn(ctx)
	if acqErr != nil {
		return acqErr
	}
	defer func() {
		s.releaseConn(c, err)
	}()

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

	err = c.RemoveDir(cleanPath)
	return err
}

func (s *FTPFileSource) RemoveEmptyDirectory(ctx context.Context, dirPath string) (err error) {
	c, acqErr := s.acquireConn(ctx)
	if acqErr != nil {
		return acqErr
	}
	defer func() {
		s.releaseConn(c, err)
	}()

	cleanPath := s.normalizeFTPPath(dirPath)
	if cleanPath == "/" || cleanPath == "." || cleanPath == "" {
		return fmt.Errorf("kök dizin silinemez")
	}
	return c.RemoveDir(cleanPath)
}

func (s *FTPFileSource) RemoveEmptyDir(ctx context.Context, dirPath string) error {
	return s.RemoveEmptyDirectory(ctx, dirPath)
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

func (s *FTPFileSource) CreateDirectory(ctx context.Context, dirPath string) (err error) {
	c, acqErr := s.acquireConn(ctx)
	if acqErr != nil {
		return acqErr
	}
	defer func() {
		s.releaseConn(c, err)
	}()

	return s.createDirRecursive(c, dirPath)
}

func (s *FTPFileSource) Exists(ctx context.Context, itemPath string) (exists bool, err error) {
	c, acqErr := s.acquireConn(ctx)
	if acqErr != nil {
		return false, acqErr
	}
	defer func() {
		s.releaseConn(c, err)
	}()

	cleanPath := s.normalizeFTPPath(itemPath)
	if cleanPath == "/" || cleanPath == "." || cleanPath == "" {
		return true, nil
	}

	parent := path.Dir(cleanPath)
	base := path.Base(cleanPath)

	entries, listErr := c.List(parent)
	if listErr != nil {
		return false, listErr
	}

	for _, e := range entries {
		if strings.EqualFold(e.Name, base) {
			return true, nil
		}
	}
	return false, nil
}

func (s *FTPFileSource) Stat(ctx context.Context, itemPath string) (entry *FileEntry, err error) {
	c, acqErr := s.acquireConn(ctx)
	if acqErr != nil {
		return nil, acqErr
	}
	defer func() {
		s.releaseConn(c, err)
	}()

	cleanPath := s.normalizeFTPPath(itemPath)
	if cleanPath == "/" || cleanPath == "." || cleanPath == "" {
		return &FileEntry{
			Name:        "/",
			FullPath:    "/",
			IsDir:       true,
			TypeLabel:   "FTP Klasörü",
			SizeDisplay: "-",
		}, nil
	}

	parent := path.Dir(cleanPath)
	base := path.Base(cleanPath)

	entries, listErr := c.List(parent)
	if listErr != nil {
		err = listErr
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
	err = fmt.Errorf("FTP öğesi bulunamadı (%s): %w", itemPath, os.ErrNotExist)
	return nil, err
}

func (s *FTPFileSource) Rename(ctx context.Context, oldPath string, newName string) (err error) {
	c, acqErr := s.acquireConn(ctx)
	if acqErr != nil {
		return acqErr
	}
	defer func() {
		s.releaseConn(c, err)
	}()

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

	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", tempFile).Start()
	case "darwin":
		return exec.Command("open", tempFile).Start()
	default:
		return exec.Command("xdg-open", tempFile).Start()
	}
}
