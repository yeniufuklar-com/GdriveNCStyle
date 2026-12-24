package ncommander

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/textproto"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/i18n"
	"github.com/jlaffaye/ftp"
)

// FTP data connections go to the address of the control connection, so a host
// whose IPv6 data path is broken never reaches Go's own IPv4 fallback. The
// code here repeats such an operation over IPv4 and remembers that per server.

// ftpIPv4TTL is how long a server is dialed over IPv4 before the host name is
// tried again.
const ftpIPv4TTL = time.Hour

// Seams for tests.
var (
	ftpNow      = time.Now
	ftpHostAddr = func(host string, port int) string { return fmt.Sprintf("%s:%d", host, port) }

	ftpLookupIPv4 = func(ctx context.Context, host string) (netip.Addr, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
		if err != nil {
			return netip.Addr{}, err
		}
		for _, ip := range ips {
			if ip = ip.Unmap(); ip.Is4() {
				return ip, nil
			}
		}
		return netip.Addr{}, fmt.Errorf("no IPv4 address for %s", host)
	}
)

type ftpIPv4Pref struct {
	ip    netip.Addr
	until time.Time
}

// Shared by all sources: the connection test builds a fresh one.
var ftpIPv4Prefs = struct {
	sync.Mutex
	m map[string]ftpIPv4Pref
}{m: map[string]ftpIPv4Pref{}}

func ftpPrefKey(host string, port int) string {
	return strings.ToLower(host) + ":" + strconv.Itoa(port)
}

func ftpPreferredIPv4(host string, port int) (netip.Addr, bool) {
	ftpIPv4Prefs.Lock()
	defer ftpIPv4Prefs.Unlock()
	p, ok := ftpIPv4Prefs.m[ftpPrefKey(host, port)]
	if !ok || !ftpNow().Before(p.until) {
		return netip.Addr{}, false
	}
	return p.ip, true
}

// ftpRememberIPv4 reports whether this call switched the server to IPv4; a
// live preference is left as it is, so it still expires on time.
func ftpRememberIPv4(host string, port int, ip netip.Addr) bool {
	ftpIPv4Prefs.Lock()
	defer ftpIPv4Prefs.Unlock()
	key := ftpPrefKey(host, port)
	if p, ok := ftpIPv4Prefs.m[key]; ok && ftpNow().Before(p.until) {
		return false
	}
	ftpIPv4Prefs.m[key] = ftpIPv4Pref{ip: ip, until: ftpNow().Add(ftpIPv4TTL)}
	return true
}

func ftpForgetIPv4(host string, port int) {
	ftpIPv4Prefs.Lock()
	defer ftpIPv4Prefs.Unlock()
	delete(ftpIPv4Prefs.m, ftpPrefKey(host, port))
}

func resetFTPIPv4Prefs() {
	ftpIPv4Prefs.Lock()
	defer ftpIPv4Prefs.Unlock()
	ftpIPv4Prefs.m = map[string]ftpIPv4Pref{}
}

func ftpIsIPLiteral(host string) bool {
	// ':' also covers bracketed and zoned IPv6 literals.
	return strings.Contains(host, ":") || net.ParseIP(host) != nil
}

// ftpDataHost returns the address the library opens data connections to (the
// remote IP of this control connection). It has no accessor; reading it is the
// only answer that is right for this very connection, unlike a dialer hook,
// which also sees the addresses that lost the dual-stack race.
func ftpDataHost(c *ftp.ServerConn) string {
	f := reflect.ValueOf(c).Elem().FieldByName("host")
	if f.Kind() != reflect.String {
		return ""
	}
	return f.String()
}

func ftpIsIPv6Conn(c *ftp.ServerConn) bool {
	ip := net.ParseIP(ftpDataHost(c))
	return ip != nil && ip.To4() == nil
}

// ftpDataPathFailed reports whether err says the data connection could not be
// used. A read timeout counts only for listings, which are safe to repeat.
func ftpDataPathFailed(err error, listing bool) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	var reply *textproto.Error
	if errors.As(err, &reply) && (reply.Code == 425 || reply.Code == 522) {
		return true
	}
	var op *net.OpError
	if errors.As(err, &op) {
		return op.Op == "dial" || (listing && op.Op == "read" && op.Timeout())
	}
	return false
}

type ftpRetry struct {
	listing bool
	// repeatable reports that the failed attempt moved no data and changed
	// nothing; nil means always.
	repeatable func() bool
}

// withConn runs op on a pooled connection. When the data connection failed over
// IPv6, op is repeated exactly once over IPv4.
func (s *FTPFileSource) withConn(ctx context.Context, retry ftpRetry, op func(c *ftp.ServerConn) error) error {
	repeatable := func() bool { return retry.repeatable == nil || retry.repeatable() }
	host, port := s.profile.Host, s.profile.Port

	c, err := s.acquireConn(ctx)
	if err != nil {
		return err
	}
	err = op(c)
	v6 := ftpIsIPv6Conn(c)
	// Released before the retry asks for a connection (maxConns).
	s.releaseConn(c, err)
	if err == nil || !v6 || ctx.Err() != nil || ftpIsIPLiteral(host) ||
		!ftpDataPathFailed(err, retry.listing) || !repeatable() {
		return err
	}
	ip, lookupErr := ftpLookupIPv4(ctx, host)
	if lookupErr != nil {
		return err
	}

	c4, err4 := s.acquire(ctx, ip)
	if err4 != nil {
		return errors.Join(err, err4)
	}
	err4 = op(c4)
	// Any other reply to the command, or moved data, shows IPv4 works.
	var reply *textproto.Error
	works := err4 == nil || !ftpDataPathFailed(err4, retry.listing) &&
		(errors.Is(err4, os.ErrNotExist) || !repeatable() || errors.As(err4, &reply) && reply.Code != 421)
	if works && ftpRememberIPv4(host, port, ip) {
		s.log("INFO", i18n.Tf("log_ftp_001", "FTP: %s IPv6 üzerinden yanıt vermedi, IPv4 ile devam ediliyor.", host))
		s.dropIdleIPv6()
	}
	s.releaseConn(c4, err4)
	if !works {
		return errors.Join(err, err4)
	}
	return err4
}

// dropIdleIPv6 closes the pooled IPv6 connections. Busy ones keep running and
// are closed when released.
func (s *FTPFileSource) dropIdleIPv6() {
	for n := len(s.pool); n > 0; n-- {
		select {
		case c := <-s.pool:
			s.mu.Lock()
			if s.connInfo[c].v6 {
				s.closeConnLocked(c)
			} else {
				s.pool <- c
			}
			s.mu.Unlock()
		default:
			return
		}
	}
}

// SetLogger sets the Operation Log sink (may be nil).
func (s *FTPFileSource) SetLogger(logger func(level, msg string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logger = logger
}

func (s *FTPFileSource) log(level, msg string) {
	s.mu.Lock()
	logger := s.logger
	s.mu.Unlock()
	if logger != nil {
		logger(level, msg)
	}
}

// ftpRemoveDirRecur is ftp.ServerConn.RemoveDirRecur that also records whether
// anything was removed, which decides if the delete may be repeated.
func ftpRemoveDirRecur(c *ftp.ServerConn, dir string, removed *bool) error {
	if err := c.ChangeDir(dir); err != nil {
		return err
	}
	current, err := c.CurrentDir()
	if err != nil {
		return err
	}
	entries, err := c.List(current)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name == "." || e.Name == ".." {
			continue
		}
		if e.Type == ftp.EntryTypeFolder {
			err = ftpRemoveDirRecur(c, current+"/"+e.Name, removed)
		} else if err = c.Delete(e.Name); err == nil {
			*removed = true
		}
		if err != nil {
			return err
		}
	}
	if err := c.ChangeDirToParent(); err != nil {
		return err
	}
	if err := c.RemoveDir(current); err != nil {
		return err
	}
	*removed = true
	return nil
}
