package ncommander

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/fsutil"
	"github.com/jlaffaye/ftp"
)

var pasvRegex = regexp.MustCompile(`\(([0-9]+),([0-9]+),([0-9]+),([0-9]+),([0-9]+),([0-9]+)\)`)

// Variables so that tests can shorten them.
var (
	fxpReplyTimeout = 20 * time.Second
	// fxpStartTimeout: both servers must have answered STOR / RETR.
	fxpStartTimeout = 10 * time.Second
	// fxpStallTimeout: the target stopped growing, or one server finished and
	// the other stays silent.
	fxpStallTimeout = 60 * time.Second
	fxpPollInterval = 2 * time.Second
	// Servers limit connections per user: the size of a small file is only
	// polled once its transfer has taken unusually long.
	fxpProgressMinSize int64 = 8 << 20
	fxpSmallPollDelay        = 10 * time.Second
	fxpQuitTimeout           = 2 * time.Second
	// Kept short: a user stop waits for it.
	fxpCleanupTimeout = 1500 * time.Millisecond
)

// FXPControlConn represents an active RFC 959 control connection for FXP transactions
type FXPControlConn struct {
	rawConn net.Conn
	tp      *textproto.Conn
	tcpConn net.Conn
	ctx     context.Context
	// stopWatch detaches the close-on-cancel of the connection's context.
	stopWatch func() bool
	detached  bool
	broken    bool
}

// fxpDialAddr: PASV/PORT carry IPv4 addresses only.
func fxpDialAddr(ctx context.Context, host string, port int) string {
	if !ftpIsIPLiteral(host) {
		if ip, err := ftpLookupIPv4(ctx, host); err == nil {
			return net.JoinHostPort(ip.String(), strconv.Itoa(port))
		}
	}
	return ftpHostAddr(host, port)
}

func fxpCredentials(profile config.RemoteServerProfile) (string, string) {
	user := profile.Username
	if user == "" {
		user = "anonymous"
	}
	pass := profile.Password
	if pass == "" {
		pass = "anonymous"
	}
	return user, pass
}

// dialFXPControl connects and logs in. Cancelling ctx closes the connection
// at any point of its life.
func dialFXPControl(ctx context.Context, profile config.RemoteServerProfile) (conn *FXPControlConn, err error) {
	port := profile.Port
	if port == 0 {
		port = 21
	}
	addr := ftpHostAddr(profile.Host, port)

	var d net.Dialer
	d.Timeout = 15 * time.Second

	rawConn, err := d.DialContext(ctx, "tcp", fxpDialAddr(ctx, profile.Host, port))
	if err != nil {
		return nil, fmt.Errorf("FTP bağlantı hatası (%s): %w", addr, err)
	}
	c := &FXPControlConn{rawConn: rawConn, tcpConn: rawConn, ctx: ctx}
	tcp := rawConn
	c.stopWatch = context.AfterFunc(ctx, func() { _ = tcp.Close() })
	defer func() {
		if err != nil {
			c.abort()
			if ctx.Err() != nil {
				err = ctx.Err()
			}
		}
	}()
	_ = rawConn.SetDeadline(time.Now().Add(fxpReplyTimeout))

	if profile.TLS || strings.EqualFold(profile.Protocol, "ftps") {
		// Same policy as FTPFileSource: system-root x509 verification first,
		// TOFU certificate pinning (known_hosts.json) as fallback.
		pin := newFTPSPinVerifier(profile.Host, port)
		tlsConfig := &tls.Config{
			InsecureSkipVerify:    true,
			ServerName:            profile.Host,
			VerifyPeerCertificate: pin.verify,
		}
		tlsConn := tls.Client(rawConn, tlsConfig)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			if pinErr := pin.lastErr(); pinErr != nil {
				return nil, fmt.Errorf("FTPS sunucu sertifikası doğrulanamadı (%s): %w", addr, pinErr)
			}
			return nil, fmt.Errorf("FTPS TLS el sıkışma hatası (%s): %w", addr, err)
		}
		c.rawConn = tlsConn
	}

	c.tp = textproto.NewConn(c.rawConn)

	// Read initial greeting (e.g. 220 Service Ready)
	code, msg, err := c.tp.ReadResponse(220)
	if err != nil {
		return nil, fmt.Errorf("FTP karşılama hatası (%d %s): %w", code, msg, err)
	}

	user, pass := fxpCredentials(profile)
	code, msg, err = c.cmd(331, "USER %s", user)
	if err != nil && code != 230 { // 230 means no password required
		return nil, fmt.Errorf("FTP USER hatası (%d %s): %w", code, msg, err)
	}

	// PASS command if needed
	if code == 331 {
		if code, msg, err = c.cmd(230, "PASS %s", pass); err != nil {
			return nil, fmt.Errorf("FTP PASS hatası (%d %s): %w", code, msg, err)
		}
	}

	// Binary mode (TYPE I)
	if _, _, err = c.cmd(200, "TYPE I"); c.broken {
		return nil, fmt.Errorf("FTP TYPE hatası: %w", err)
	}

	return c, nil
}

// cmd sends one command and reads its reply within fxpReplyTimeout.
func (c *FXPControlConn) cmd(expect int, format string, args ...any) (int, string, error) {
	_ = c.rawConn.SetDeadline(time.Now().Add(fxpReplyTimeout))
	defer func() { _ = c.rawConn.SetDeadline(time.Time{}) }()
	id, err := c.tp.Cmd(format, args...)
	if err != nil {
		c.broken = true
		return 0, "", err
	}
	c.tp.StartResponse(id)
	defer c.tp.EndResponse(id)
	code, msg, err := c.tp.ReadResponse(expect)
	var reply *textproto.Error
	if err != nil && !errors.As(err, &reply) {
		c.broken = true
	}
	return code, msg, err
}

// detach stops the close-on-cancel; false means the context already closed the
// connection.
func (c *FXPControlConn) detach() bool {
	if !c.detached {
		c.detached = c.stopWatch == nil || c.stopWatch()
	}
	return c.detached
}

// abort closes the socket without talking to the server.
func (c *FXPControlConn) abort() {
	c.broken = true
	if c.stopWatch != nil {
		c.stopWatch()
	}
	_ = c.tcpConn.Close()
}

func (c *FXPControlConn) Close() {
	if (c.detached || c.ctx.Err() == nil) && c.detach() && !c.broken && c.tp != nil {
		// A QUIT behind an unanswered command would block: bounded.
		_ = c.tcpConn.SetDeadline(time.Now().Add(fxpQuitTimeout))
		if err := c.tp.PrintfLine("QUIT"); err == nil {
			_, _, _ = c.tp.ReadResponse(221)
		}
	}
	_ = c.tcpConn.Close()
}

func (c *FXPControlConn) size(p string) (int64, error) {
	_, msg, err := c.cmd(213, "SIZE %s", p)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(strings.TrimSpace(msg), 10, 64)
}

// fxpPairError marks a failure that would repeat for every file of this pair
// of servers.
type fxpPairError struct{ err error }

func (e *fxpPairError) Error() string { return e.err.Error() }
func (e *fxpPairError) Unwrap() error { return e.err }

// fxpPairFailure wraps err when the reply or timeout behind it concerns FXP
// between the two servers rather than one file.
func fxpPairFailure(err error) error {
	var reply *textproto.Error
	if errors.As(err, &reply) {
		switch reply.Code {
		case 425, 426, 500, 501, 502, 503, 504, 530:
			return &fxpPairError{err}
		}
		return err
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return &fxpPairError{err}
	}
	return err
}

// Remembered until the program exits.
var (
	fxpPairsMu sync.Mutex
	// fxpPairs holds the failed pairs; the value says the skip was logged.
	fxpPairs = map[string]bool{}
	fxpHosts = map[string]*fxpHost{}
)

// fxpHost is the single lookup of one host name.
type fxpHost struct {
	done     chan struct{}
	addr     string
	canceled bool
}

// fxpHostAddr is the IPv4 address of host, or host in lower case when it has
// none.
func fxpHostAddr(ctx context.Context, host string) string {
	host = strings.ToLower(host)
	if ftpIsIPLiteral(host) {
		return host
	}
	for {
		fxpPairsMu.Lock()
		h := fxpHosts[host]
		if h == nil {
			h = &fxpHost{done: make(chan struct{}), addr: host}
			fxpHosts[host] = h
			fxpPairsMu.Unlock()
			ip, err := ftpLookupIPv4(ctx, host)
			fxpPairsMu.Lock()
			defer fxpPairsMu.Unlock()
			defer close(h.done)
			if err == nil {
				h.addr = ip.String()
			} else if ctx.Err() != nil {
				// A stopped job says nothing about the name.
				h.canceled = true
				delete(fxpHosts, host)
			}
			return h.addr
		}
		fxpPairsMu.Unlock()
		select {
		case <-h.done:
			if !h.canceled {
				return h.addr
			}
		case <-ctx.Done():
			return host
		}
	}
}

// fxpPairName names a pair by the hosts of its profiles.
func fxpPairName(src, tgt config.RemoteServerProfile) string {
	addr := func(p config.RemoteServerProfile) string {
		if p.Port == 0 {
			p.Port = 21
		}
		return net.JoinHostPort(strings.ToLower(p.Host), strconv.Itoa(p.Port))
	}
	return addr(src) + " -> " + addr(tgt)
}

// fxpPairKey is the pair by address, so that a host name and its IP are one.
func fxpPairKey(ctx context.Context, src, tgt config.RemoteServerProfile) string {
	src.Host, tgt.Host = fxpHostAddr(ctx, src.Host), fxpHostAddr(ctx, tgt.Host)
	return fxpPairName(src, tgt)
}

func fxpRememberFailure(key string) {
	fxpPairsMu.Lock()
	defer fxpPairsMu.Unlock()
	if _, ok := fxpPairs[key]; !ok {
		fxpPairs[key] = false
	}
}

// fxpPairSkipped reports whether the pair failed before; first is true once per
// pair, for the log line.
func fxpPairSkipped(key string) (skip, first bool) {
	fxpPairsMu.Lock()
	defer fxpPairsMu.Unlock()
	logged, ok := fxpPairs[key]
	if !ok {
		return false, false
	}
	fxpPairs[key] = true
	return true, !logged
}

// fxpUsesTLS: FXP does not encrypt the data channel between the servers.
func fxpUsesTLS(p config.RemoteServerProfile) bool {
	return p.TLS || strings.EqualFold(p.Protocol, "ftps")
}

// fxpObserver follows a running transfer. Progress, Unreadable and Tick are
// called on the goroutine of TryFXPTransfer; all are optional.
type fxpObserver struct {
	Progress func(targetSize int64)
	// Unreadable: the transfer runs and the target's size cannot be read.
	Unreadable    func(bool)
	Tick          func()
	CleanupFailed func(part string, err error)
}

// TryFXPTransfer attempts a direct server-to-server FXP transfer between two FTP servers.
// Returns an error if either server prohibits FXP (Anti-Bounce protection), prompting fallback.
// The data goes to a ".part" file that replaces tgtPath only once its size is verified.
func TryFXPTransfer(
	ctx context.Context,
	srcProfile config.RemoteServerProfile,
	srcPath string,
	tgtProfile config.RemoteServerProfile,
	tgtPath string,
	size int64,
	obs fxpObserver,
) (retErr error) {
	defer func() {
		if retErr != nil && ctx.Err() != nil {
			retErr = ctx.Err()
		}
	}()
	cleanSrcPath := path.Clean(strings.ReplaceAll(srcPath, "\\", "/"))
	cleanTgtPath := path.Clean(strings.ReplaceAll(tgtPath, "\\", "/"))
	if strings.ContainsAny(cleanSrcPath+cleanTgtPath, "\r\n") {
		return fmt.Errorf("FXP: geçersiz dosya yolu")
	}

	// 1. Establish control connection to Target Server
	tgtConn, err := dialFXPControl(ctx, tgtProfile)
	if err != nil {
		return fmt.Errorf("hedef FTP sunucusuna FXP bağlantısı kurulamadı: %w", err)
	}
	defer tgtConn.Close()

	// 2. Establish control connection to Source Server
	srcConn, err := dialFXPControl(ctx, srcProfile)
	if err != nil {
		return fmt.Errorf("kaynak FTP sunucusuna FXP bağlantısı kurulamadı: %w", err)
	}
	defer srcConn.Close()

	// 3. Send PASV to Target Server
	code, pasvMsg, err := tgtConn.cmd(227, "PASV")
	if err != nil {
		return fxpPairFailure(fmt.Errorf("hedef sunucu PASV yanıtı vermedi (%d %s): %w", code, pasvMsg, err))
	}
	portArg, err := fxpPortArg(ctx, pasvMsg, tgtProfile.Host)
	if err != nil {
		return &fxpPairError{err}
	}

	// 4. Send PORT <TargetIP:Port> to Source Server
	code, portMsg, err := srcConn.cmd(200, "PORT %s", portArg)
	if err != nil {
		// Server Anti-Bounce / FXP protection triggered (500/501/550)
		err = fmt.Errorf("kaynak sunucu FXP (PORT) komutunu reddetti (%d %s): %w", code, portMsg, err)
		if code >= 500 {
			return &fxpPairError{err}
		}
		return fxpPairFailure(err)
	}

	// 5. STOR on the target, then RETR on the source without waiting for the
	// 150: some servers send it only once the source has connected.
	partPath := fmt.Sprintf("%s.part.%d", cleanTgtPath, fsutil.UniqueNano())
	var stored, created, committed, keepPart bool
	defer func() {
		if !stored || committed || keepPart {
			return
		}
		// First the sessions, so that the server gives the file up.
		tgtConn.abort()
		srcConn.abort()
		if err := fxpDeletePart(ctx, tgtProfile, partPath); err != nil {
			var reply *textproto.Error
			// 550 for a file that was never accepted: there is nothing.
			if (created || !errors.As(err, &reply) || reply.Code != 550) && obs.CleanupFailed != nil {
				obs.CleanupFailed(partPath, err)
			}
		}
	}()
	for _, send := range []struct {
		conn      *FXPControlConn
		verb, arg string
	}{{tgtConn, "STOR", partPath}, {srcConn, "RETR", cleanSrcPath}} {
		_ = send.conn.rawConn.SetWriteDeadline(time.Now().Add(fxpReplyTimeout))
		if err := send.conn.tp.PrintfLine("%s %s", send.verb, send.arg); err != nil {
			return fmt.Errorf("FXP: %s gönderilemedi: %w", send.verb, err)
		}
		_ = send.conn.rawConn.SetDeadline(time.Time{})
		stored = true
	}

	// 7. Wait for transfer completion on both servers (226 Transfer complete)
	if err := fxpWait(ctx, tgtConn, srcConn, tgtProfile, partPath, size, &created, obs); err != nil {
		return err
	}

	got, err := tgtConn.size(partPath)
	if err != nil {
		if got, err = fxpListedSize(ctx, tgtProfile, partPath); err != nil {
			return &fxpPairError{fmt.Errorf("hedef dosyanın boyutu doğrulanamadı: %w", err)}
		}
	}
	if got != size {
		return fmt.Errorf("eksik FXP yazımı: beklenen %d, hedefte %d bayt", size, got)
	}

	// A cancel from here on must not interrupt the rename halfway: the server
	// gets a short while to finish it.
	if ctx.Err() != nil || !tgtConn.detach() {
		return context.Canceled
	}
	defer context.AfterFunc(ctx, func() {
		time.AfterFunc(fxpCleanupTimeout, func() { _ = tgtConn.tcpConn.Close() })
	})()
	rename := func(from, to string) error {
		if _, _, err := tgtConn.cmd(3, "RNFR %s", from); err != nil {
			return err
		}
		_, _, err := tgtConn.cmd(2, "RNTO %s", to)
		return err
	}
	remove := func(p string) error {
		_, _, err := tgtConn.cmd(2, "DELE %s", p)
		return err
	}
	keepPart, err = commitPartUpload(partPath, cleanTgtPath, []func(string, string) error{rename}, remove)
	if err != nil {
		return fmt.Errorf("FXP: %w", err)
	}
	committed = true
	return nil
}

// fxpPortArg turns the target's PASV reply into the argument of PORT.
func fxpPortArg(ctx context.Context, pasvMsg, tgtHost string) (string, error) {
	matches := pasvRegex.FindStringSubmatch(pasvMsg)
	if len(matches) != 7 {
		return "", fmt.Errorf("hedef sunucudan geçersiz PASV yanıtı: %s", pasvMsg)
	}

	h1, h2, h3, h4 := matches[1], matches[2], matches[3], matches[4]
	p1, _ := strconv.Atoi(matches[5])
	p2, _ := strconv.Atoi(matches[6])
	targetIP := fmt.Sprintf("%s.%s.%s.%s", h1, h2, h3, h4)

	// If target returned private or loopback IP (behind NAT), resolve target host public IP
	ipObj := net.ParseIP(targetIP)
	if ipObj == nil || ipObj.IsPrivate() || ipObj.IsLoopback() || ipObj.IsUnspecified() {
		resolvedIPs, rErr := net.DefaultResolver.LookupIP(ctx, "ip", tgtHost)
		if rErr == nil && len(resolvedIPs) > 0 {
			var publicIP net.IP
			for _, r := range resolvedIPs {
				if r.To4() != nil && !r.IsPrivate() && !r.IsLoopback() {
					publicIP = r.To4()
					break
				}
			}
			if publicIP == nil {
				publicIP = resolvedIPs[0].To4()
			}
			if publicIP != nil {
				ipParts := strings.Split(publicIP.String(), ".")
				if len(ipParts) == 4 {
					h1, h2, h3, h4 = ipParts[0], ipParts[1], ipParts[2], ipParts[3]
				}
			}
		}
	}

	return fmt.Sprintf("%s,%s,%s,%s,%d,%d", h1, h2, h3, h4, p1, p2), nil
}

type fxpReply struct {
	side int // 0 target, 1 source
	code int
	msg  string
	err  error
}

type fxpSizeSample struct {
	n   int64
	err error
}

// fxpWait reads both servers' replies at once until each sent its final one.
// On any failure both connections are closed, since the other server may
// otherwise wait for a long time. created is set once the target accepted
// STOR.
func fxpWait(ctx context.Context, tgt, src *FXPControlConn, tgtProfile config.RemoteServerProfile,
	partPath string, size int64, created *bool, obs fxpObserver) (retErr error) {
	replies := make(chan fxpReply)
	samples := make(chan fxpSizeSample)
	done := make(chan struct{})
	pollCtx, stopPoll := context.WithCancel(ctx)
	var wg sync.WaitGroup
	unreadable := false
	setUnreadable := func(v bool) {
		if v != unreadable && obs.Unreadable != nil {
			unreadable = v
			obs.Unreadable(v)
		}
	}
	defer func() {
		close(done)
		stopPoll()
		if retErr != nil {
			tgt.abort()
			src.abort()
		}
		wg.Wait()
		setUnreadable(false)
	}()

	for side, c := range []*FXPControlConn{tgt, src} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				code, msg, err := c.tp.ReadResponse(0)
				select {
				case replies <- fxpReply{side, code, msg, err}:
				case <-done:
					return
				}
				if err != nil || code >= 200 {
					return
				}
			}
		}()
	}

	delay := fxpSmallPollDelay
	if size >= fxpProgressMinSize {
		delay = 0
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		fxpPollSize(pollCtx, delay, tgtProfile, partPath, samples)
	}()

	startTimer := time.NewTimer(fxpStartTimeout)
	defer startTimer.Stop()
	ticker := time.NewTicker(fxpPollInterval)
	defer ticker.Stop()
	var tail <-chan time.Time
	var began, finished [2]bool
	var lastSize int64 = -1
	var lastGrowth, startedAt time.Time
	readable := false
	names := [2]string{"hedef", "kaynak"}

	for !finished[0] || !finished[1] {
		select {
		case <-ctx.Done():
			return ctx.Err()

		case r := <-replies:
			if r.err != nil {
				return fmt.Errorf("%s sunucu aktarım yanıtı alınamadı: %w", names[r.side], r.err)
			}
			if r.code >= 300 {
				return fxpPairFailure(fmt.Errorf("%s sunucu aktarım hatası: %w",
					names[r.side], &textproto.Error{Code: r.code, Msg: r.msg}))
			}
			began[r.side] = true
			if r.side == 0 {
				*created = true
			}
			if r.code >= 200 {
				finished[r.side] = true
				tail = time.After(fxpStallTimeout)
			}
			if began[0] && began[1] && startedAt.IsZero() {
				startTimer.Stop()
				startedAt = time.Now()
				lastGrowth = startedAt
			}

		case <-startTimer.C:
			if startedAt.IsZero() {
				return &fxpPairError{fmt.Errorf("FXP aktarımı %v içinde başlamadı", fxpStartTimeout)}
			}

		case <-tail:
			// With a readable size the growth check below decides.
			if !readable {
				return &fxpPairError{fmt.Errorf("sunuculardan biri aktarımı tamamlamadı")}
			}

		case s := <-samples:
			readable = s.err == nil
			if !readable {
				lastGrowth = time.Now()
				continue
			}
			setUnreadable(false)
			if s.n > lastSize {
				lastSize, lastGrowth = s.n, time.Now()
				if obs.Progress != nil {
					obs.Progress(s.n)
				}
			} else if !startedAt.IsZero() && time.Since(lastGrowth) >= fxpStallTimeout {
				return &fxpPairError{fmt.Errorf("hedef dosya %v boyunca büyümedi", fxpStallTimeout)}
			}

		case <-ticker.C:
			if !readable && !startedAt.IsZero() && time.Since(startedAt) >= fxpPollInterval {
				setUnreadable(true)
			}
			if obs.Tick != nil {
				obs.Tick()
			}
		}
	}
	return nil
}

// fxpPollSize reads the size of the growing target file over its own control
// connection. Without one (connection limit, no SIZE) it just stops.
func fxpPollSize(ctx context.Context, delay time.Duration, profile config.RemoteServerProfile, p string, out chan<- fxpSizeSample) {
	select {
	case <-time.After(delay):
	case <-ctx.Done():
		return
	}
	c, err := dialFXPControl(ctx, profile)
	if err != nil {
		return
	}
	defer c.Close()
	ticker := time.NewTicker(fxpPollInterval)
	defer ticker.Stop()
	for {
		n, err := c.size(p)
		select {
		case out <- fxpSizeSample{n, err}:
		case <-ctx.Done():
			return
		}
		var reply *textproto.Error
		if c.broken || (errors.As(err, &reply) && (reply.Code == 500 || reply.Code == 502)) {
			return
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}

// fxpDeletePart removes a partial target file over a fresh connection, also
// after ctx was cancelled.
func fxpDeletePart(ctx context.Context, profile config.RemoteServerProfile, p string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fxpCleanupTimeout)
	defer cancel()
	c, err := dialFXPControl(ctx, profile)
	if err != nil {
		return err
	}
	defer c.Close()
	_, _, err = c.cmd(2, "DELE %s", p)
	return err
}

// fxpListedSize reads a file's size from a listing, for servers without SIZE.
func fxpListedSize(ctx context.Context, profile config.RemoteServerProfile, p string) (int64, error) {
	port := profile.Port
	if port == 0 {
		port = 21
	}
	ctx, cancel := context.WithTimeout(ctx, fxpReplyTimeout)
	defer cancel() // closes every connection dialed below
	dial := func(network, address string) (net.Conn, error) {
		var d net.Dialer
		conn, err := d.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		context.AfterFunc(ctx, func() { _ = conn.Close() })
		return conn, nil
	}
	c, err := ftp.Dial(fxpDialAddr(ctx, profile.Host, port),
		ftp.DialWithDialFunc(dial), ftp.DialWithDisabledEPSV(true), ftp.DialWithShutTimeout(fxpQuitTimeout))
	if err != nil {
		return 0, err
	}
	user, pass := fxpCredentials(profile)
	if err := c.Login(user, pass); err != nil {
		return 0, err
	}
	entries, err := c.List(path.Dir(p))
	if err != nil {
		return 0, err
	}
	for _, e := range entries {
		if e.Name == path.Base(p) && e.Type == ftp.EntryTypeFile {
			return int64(e.Size), nil
		}
	}
	return 0, fmt.Errorf("listede yok: %s", p)
}
