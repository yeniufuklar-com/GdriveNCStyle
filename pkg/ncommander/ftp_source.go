package ncommander

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/fsutil"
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
	// gen is bumped by ResetConnections; connections dialed under an older
	// generation are closed instead of being returned to the pool.
	gen     uint64
	connGen map[*ftp.ServerConn]uint64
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

	var pin *ftpsPinVerifier
	if s.profile.TLS || strings.EqualFold(s.profile.Protocol, "ftps") {
		pin = newFTPSPinVerifier(s.profile.Host, s.profile.Port)
		opts = append(opts, ftp.DialWithTLS(&tls.Config{
			// Go's built-in check is replaced (not dropped) by
			// VerifyPeerCertificate: system-root x509 verification first,
			// TOFU certificate pinning (known_hosts.json) as fallback.
			// No ClientSessionCache: every handshake (control and data
			// connections) runs the verification.
			InsecureSkipVerify:    true,
			ServerName:            s.profile.Host,
			VerifyPeerCertificate: pin.verify,
		}))
	}

	c, err := ftp.Dial(addr, opts...)
	if err != nil {
		if pin != nil {
			if pinErr := pin.lastErr(); pinErr != nil {
				return nil, fmt.Errorf("FTPS sunucu sertifikası doğrulanamadı (%s): %w", addr, pinErr)
			}
		}
		return nil, fmt.Errorf("FTP bağlantı hatası (%s): %w", addr, err)
	}

	user := strings.TrimSpace(s.profile.Username)
	pass := s.profile.Password
	if user == "" {
		user = "anonymous"
		pass = "anonymous"
	} else if pass == "" && (strings.EqualFold(user, "anonymous") || strings.EqualFold(user, "ftp")) {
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
			delete(s.connGen, c)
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
			gen := s.gen
			s.mu.Unlock()

			c, err := s.dialNewConn()
			if err != nil {
				s.mu.Lock()
				s.curConns--
				s.mu.Unlock()
				return nil, err
			}
			s.mu.Lock()
			if s.connGen == nil {
				s.connGen = make(map[*ftp.ServerConn]uint64)
			}
			s.connGen[c] = gen
			s.mu.Unlock()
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
			delete(s.connGen, c)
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

	if s.closed || opErr != nil || s.connGen[c] != s.gen {
		_ = c.Quit()
		s.curConns--
		delete(s.connGen, c)
		return
	}

	select {
	case s.pool <- c:
	default:
		_ = c.Quit()
		s.curConns--
		delete(s.connGen, c)
	}
}

func (s *FTPFileSource) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.drainPool()
}

// ResetConnections closes the pooled connections and retires the ones in use
// (they are closed when released), so the next operation dials again and
// re-verifies the server certificate. Unlike Close the source stays usable.
func (s *FTPFileSource) ResetConnections() {
	s.mu.Lock()
	s.gen++
	s.mu.Unlock()
	s.drainPool()
}

func (s *FTPFileSource) drainPool() {
	for {
		select {
		case c := <-s.pool:
			_ = c.Quit()
			s.mu.Lock()
			s.curConns--
			delete(s.connGen, c)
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

// ftpListEntry bir LIST satırını FileEntry'ye çevirir. Sunucu tarih
// vermediyse (sıfır zaman) ModifiedUtc nil'dir: tarih bilinmiyor (fark
// listesi bunu "bilinmiyor" sayar, 0001 yılı gibi eski bir tarih değil).
func ftpListEntry(cleanPath string, entry *ftp.Entry) FileEntry {
	isDir := (entry.Type == ftp.EntryTypeFolder)
	fe := FileEntry{
		Name:        entry.Name,
		FullPath:    path.Join(cleanPath, entry.Name),
		IsDir:       isDir,
		Size:        int64(entry.Size),
		SizeDisplay: FormatSizeDisplay(int64(entry.Size), isDir),
		TypeLabel:   ComputeTypeLabel(entry.Name, isDir),
		Extension:   strings.TrimPrefix(path.Ext(entry.Name), "."),
	}
	if !entry.Time.IsZero() {
		modTime := entry.Time
		fe.ModifiedUtc = &modTime
		fe.ModTimeStr = modTime.Format("02.01.2006 15:04")
	}
	return fe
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

		results = append(results, ftpListEntry(cleanPath, entry))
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

	partPath := fmt.Sprintf("%s.part.%d", cleanPath, fsutil.UniqueNano())

	upReader, cr, readCalled := newFTPUploadReader(ctx, source, totalBytes, progress)

	bufferedCr := bufio.NewReaderSize(upReader, 1024*1024)
	var ensureParent func() error
	if parentDir != "/" && parentDir != "." {
		ensureParent = func() error { return s.createDirRecursive(c, parentDir) }
	}
	storErr := storWithParentFallback(
		func() error { return c.Stor(partPath, bufferedCr) },
		readCalled,
		ensureParent,
	)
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
	keepPart, commitErr := commitPartUpload(partPath, cleanPath,
		[]func(from, to string) error{c.Rename}, c.Delete)
	if commitErr != nil {
		if !keepPart {
			_ = c.Delete(partPath)
		}
		err = fmt.Errorf("FTP: %w", commitErr)
		return err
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

// ftpDirClient is the part of *ftp.ServerConn that directory creation needs
// (WP5): a seam so "already exists" vs "permission denied / transient" can be
// tested without an FTP server.
type ftpDirClient interface {
	MakeDir(path string) error
	ChangeDir(path string) error
}

var _ ftpDirClient = (*ftp.ServerConn)(nil)

// storWithParentFallback stores a file without creating its parent folder
// first (WP5: no per-file MKD round trips; the TransferEngine already ensures
// every target folder once per job). Only when the store fails before a single
// byte of the source was consumed is the parent folder ensured and the store
// retried once; then the reader is still intact. If the folder cannot be
// ensured, the store error is returned together with the folder error.
//
// The retry happens only when (a) the source was never read (consumed
// reports whether Read was called at all, even one returning 0 bytes and an
// error) and (b) the STOR failed with an FTP 5xx reply (e.g. 550/553 for a
// missing folder); any other failure is returned as is.
func storWithParentFallback(stor func() error, consumed func() bool, ensureParent func() error) error {
	err := stor()
	if err == nil || ensureParent == nil || consumed() {
		return err
	}
	var tp *textproto.Error
	if !errors.As(err, &tp) || tp.Code < 500 || tp.Code > 599 {
		return err
	}
	if ensErr := ensureParent(); ensErr != nil {
		return errors.Join(err, ensErr)
	}
	return stor()
}

// createDirRecursive ensures dirPath exists (WP5, plan F1). It works leaf
// first: when the parent already exists (the common case inside a job) one
// MKD is enough. A failed MKD is "already exists" only if CWD confirms the
// directory; a 4xx reply (transient) or a non-FTP error (connection) is
// returned as is; a 5xx reply is retried once after ensuring the parent
// (missing parent) and otherwise returned (e.g. permission denied). Errors are
// never swallowed.
func (s *FTPFileSource) createDirRecursive(c ftpDirClient, dirPath string) error {
	return ftpEnsureDir(c, s.normalizeFTPPath(dirPath))
}

func ftpEnsureDir(c ftpDirClient, dir string) error {
	return ftpEnsureDirTracked(c, dir, nil)
}

// ftpEnsureDirTracked is ftpEnsureDir that also reports (WP7) every level a
// successful MKD of this call created. A level confirmed by CWD after a
// failed MKD existed already and is not reported.
func ftpEnsureDirTracked(c ftpDirClient, dir string, onCreated func(string)) error {
	if dir == "/" || dir == "." || dir == "" {
		return nil
	}
	created := func() {
		if onCreated != nil {
			onCreated(dir)
		}
	}
	if onCreated != nil && c.ChangeDir(dir) == nil {
		// Tracked path only (one extra round trip): some servers (cloud/S3
		// gateways) answer MKD on an existing folder with success, which
		// would make a pre-existing folder look created by this job.
		return nil
	}
	mkErr := c.MakeDir(dir)
	if mkErr == nil {
		created()
		return nil
	}
	if c.ChangeDir(dir) == nil {
		return nil // already exists
	}
	var tp *textproto.Error
	if !errors.As(mkErr, &tp) {
		return fmt.Errorf("FTP klasörü oluşturulamadı (%s): %w", dir, mkErr)
	}
	if tp.Code < 500 {
		return fmt.Errorf("FTP klasörü oluşturulamadı, geçici sunucu hatası (%s): %w", dir, mkErr)
	}
	parent := path.Dir(dir)
	if parent != dir && parent != "/" && parent != "." {
		if pErr := ftpEnsureDirTracked(c, parent, onCreated); pErr != nil {
			return pErr
		}
		if mkErr = c.MakeDir(dir); mkErr == nil {
			created()
			return nil
		}
		if c.ChangeDir(dir) == nil {
			return nil
		}
	}
	return fmt.Errorf("FTP klasörü oluşturulamadı (%s): %w", dir, mkErr)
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

// CreateDirectoryTracked implements DirCreationTracker (WP7): a level is
// reported only when this call's MKD for it succeeded. A failed MKD whose
// outcome is unclear (connection lost, 4xx) returns an error and the level is
// not reported, so it is never cleaned up.
func (s *FTPFileSource) CreateDirectoryTracked(ctx context.Context, dirPath string) (created []CreatedDir, err error) {
	c, acqErr := s.acquireConn(ctx)
	if acqErr != nil {
		return nil, acqErr
	}
	defer func() {
		s.releaseConn(c, err)
	}()
	err = ftpEnsureDirTracked(c, s.normalizeFTPPath(dirPath), func(p string) {
		created = append(created, CreatedDir{Path: p})
	})
	return created, err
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
	if vErr := validateRenameName(SourceFTP, newName); vErr != nil {
		return vErr
	}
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
	return fetchRemoteContentLimited(ctx,
		func(ctx context.Context) (*FileEntry, error) { return s.Stat(ctx, itemPath) },
		func(ctx context.Context, w io.Writer) error { return s.Download(ctx, itemPath, w, nil) },
	)
}

func (s *FTPFileSource) SaveContent(ctx context.Context, itemPath string, content string) error {
	reader := strings.NewReader(content)
	return s.Upload(ctx, reader, itemPath, int64(len(content)), nil, nil)
}

func (s *FTPFileSource) OpenDefault(ctx context.Context, itemPath string) error {
	return downloadToPrivateTempAndOpen(ctx, s.normalizeFTPPath(itemPath),
		func(ctx context.Context, w io.Writer) error { return s.Download(ctx, itemPath, w, nil) },
	)
}

// readProbe records whether Read was ever called on the wrapped reader.
type readProbe struct {
	r      io.Reader
	called atomic.Bool
}

func (p *readProbe) Read(b []byte) (int, error) {
	p.called.Store(true)
	return p.r.Read(b)
}

// newFTPUploadReader builds the reader chain of an FTP upload and returns it,
// its byte counter and a function reporting whether the source has been read
// at all (WP5 review: "nothing consumed" must mean "Read never called", not
// "0 bytes counted", or a retried STOR could commit an empty file).
func newFTPUploadReader(ctx context.Context, source io.Reader, total int64, progress func(int64, int64)) (io.Reader, *countingReader, func() bool) {
	probe := &readProbe{r: &contextReader{ctx: ctx, r: source}}
	cr := &countingReader{
		reader:     probe,
		total:      total,
		onProgress: progress,
	}
	return cr, cr, probe.called.Load
}
