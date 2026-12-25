package ncommander

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tsnet"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/i18n"
)

// ---------------------------------------------------------
// Embedded Tailscale (tsnet) & Funnel Status DTO
// ---------------------------------------------------------

// NCShareTailscaleStatus describes the embedded tsnet Tailscale node runtime state.
type NCShareTailscaleStatus struct {
	Installed       bool     `json:"installed"`
	Managed         bool     `json:"managed"`
	BinaryPath      string   `json:"binary_path,omitempty"`
	Hostname        string   `json:"hostname,omitempty"`
	Version         string   `json:"version,omitempty"`
	BackendState    string   `json:"backend_state,omitempty"`
	LoggedIn        bool     `json:"logged_in"`
	TailscaleIPs    []string `json:"tailscale_ips,omitempty"`
	SelfDNSName     string   `json:"self_dns_name,omitempty"`
	FunnelURL       string   `json:"funnel_url,omitempty"`
	FunnelAvailable bool     `json:"funnel_available"`
	FunnelReason    string   `json:"funnel_reason,omitempty"`
	AuthURL         string   `json:"auth_url,omitempty"`
}

var (
	reTailscaleAuthURL = regexp.MustCompile(`https://login\.tailscale\.com/[^\s"'<>]+`)

	tsnetMu         sync.Mutex
	tsnetServer     *tsnet.Server
	tsnetState      string // tracked stateDir so dir changes (tests/migration) reset cleanly
	tsnetForwarders = make(map[int]net.Listener)
	tsnetHeld       *tsnetLock    // held while tsnetServer lives
	tsnetClosing    chan struct{} // set while a node closes; closed once its lock is free

	tsnetLogMu sync.RWMutex
	tsnetLogFn func(level, msg string)

	tsnetCertWarmedMu sync.Mutex
	tsnetCertWarmed   = make(map[string]bool)

	lastCapturedAuthMu  sync.Mutex
	lastCapturedAuthURL string

	canDialEmbeddedTailscaleFunc = hasSavedTsnetState
	embeddedTailscaleDialFunc    = dialEmbeddedTailscaleReal

	// Seams: tests run the node's life cycle without a real tsnet server.
	tsnetStartFunc  = func(s *tsnet.Server) error { return s.Start() }
	tsnetCloseFunc  = func(s *tsnet.Server) error { return s.Close() }
	tsnetLogoutFunc = logoutTsnetServer
	tsnetCloseWait  = 10 * time.Second
)

// SetTailscaleLogFunc registers an optional UI logger callback for embedded tsnet events.
func SetTailscaleLogFunc(fn func(level, msg string)) {
	tsnetLogMu.Lock()
	tsnetLogFn = fn
	tsnetLogMu.Unlock()
}

func tailscaleLog(level, msg string) {
	tsnetLogMu.RLock()
	fn := tsnetLogFn
	tsnetLogMu.RUnlock()
	if fn != nil && strings.TrimSpace(msg) != "" {
		fn(level, msg)
	}
}

func clearCertWarmCache() {
	tsnetCertWarmedMu.Lock()
	tsnetCertWarmed = make(map[string]bool)
	tsnetCertWarmedMu.Unlock()
}

func prewarmTailscaleCert(srv *tsnet.Server, domain string) {
	domain = strings.TrimSuffix(strings.TrimSpace(domain), ".")
	if srv == nil || domain == "" {
		return
	}

	tsnetCertWarmedMu.Lock()
	if tsnetCertWarmed[domain] {
		tsnetCertWarmedMu.Unlock()
		return
	}
	tsnetCertWarmed[domain] = true
	tsnetCertWarmedMu.Unlock()

	go func(s *tsnet.Server, d string) {
		lc, err := s.LocalClient()
		if err != nil {
			tsnetCertWarmedMu.Lock()
			delete(tsnetCertWarmed, d)
			tsnetCertWarmedMu.Unlock()
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 65*time.Second)
		defer cancel()
		if _, _, err := lc.CertPair(ctx, d); err != nil {
			tsnetCertWarmedMu.Lock()
			delete(tsnetCertWarmed, d)
			tsnetCertWarmedMu.Unlock()
			tailscaleLog("WARN", i18n.Tf("log_ncshare_tailscale_001", "NCShare: Tailscale HTTPS sertifikası (%s) hazırlanamadı: %v", d, err))
			return
		}
		tailscaleLog("INFO", i18n.Tf("log_ncshare_tailscale_002", "NCShare: Tailscale HTTPS sertifikası (%s) hazır ve önbelleğe alındı", d))
	}(srv, domain)
}

func tsnetStateDir() string {
	return appdir.Path("tsnet-state")
}

func tsnetStateFilePath() string {
	return filepath.Join(tsnetStateDir(), "tailscaled.state")
}

func hasSavedTsnetState() bool {
	tsnetMu.Lock()
	running := tsnetServer != nil && tsnetState == tsnetStateDir()
	tsnetMu.Unlock()
	if running {
		return true
	}

	data, err := os.ReadFile(tsnetStateFilePath())
	if err != nil || len(data) <= 2 {
		return false
	}
	return bytes.Contains(data, []byte(`"_current-profile"`)) || bytes.Contains(data, []byte(`"_machinekey"`))
}

func closeAllTailnetForwardersLocked() {
	for port, ln := range tsnetForwarders {
		if ln != nil {
			_ = ln.Close()
		}
		delete(tsnetForwarders, port)
	}
}

func sanitizeTsnetHostname(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if isAlnum {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= 32 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "ncommander"
	}
	if !strings.HasPrefix(out, "ncommander") {
		out = "ncommander-" + out
		if len(out) > 40 {
			out = strings.TrimRight(out[:40], "-")
		}
	}
	return out
}

func tsnetHostname() string {
	h, _ := os.Hostname()
	return sanitizeTsnetHostname(h)
}

func getOrStartTsnetServer(authKey string) (*tsnet.Server, error) {
	srv, _, err := getOrStartTsnetServerEx(authKey)
	return srv, err
}

func getOrStartTsnetServerEx(authKey string) (*tsnet.Server, bool, error) {
	dir := tsnetStateDir()
	trimmedKey := strings.TrimSpace(authKey)
	waitUntil := time.Now().Add(tsnetCloseWait)

	tsnetMu.Lock()
	defer tsnetMu.Unlock()

	for {
		if tsnetServer != nil && tsnetState == dir {
			if trimmedKey != "" && tsnetServer.AuthKey == "" {
				tsnetServer.AuthKey = trimmedKey
			}
			return tsnetServer, false, nil
		}
		if tsnetClosing != nil {
			if err := waitTsnetCloseLocked(waitUntil); err != nil {
				return nil, false, err
			}
			continue
		}
		if tsnetServer == nil {
			break
		}
		// The state directory changed: end the old node first.
		old := detachTsnetLocked()
		tsnetMu.Unlock()
		resetSharedTsnetFunnel()
		_ = old.close()
		tsnetMu.Lock()
	}

	if tsnetBlocked.Load() {
		return nil, false, ErrTailscaleNodeBusy
	}
	lock, err := acquireTsnetLock(tsnetLockPath())
	if err != nil {
		return nil, false, err
	}
	srv, err := startTsnetNode(dir, trimmedKey)
	if err != nil {
		lock.release()
		return nil, false, err
	}

	tsnetServer = srv
	tsnetState = dir
	tsnetHeld = lock
	return srv, true, nil
}

func startTsnetNode(dir, authKey string) (*tsnet.Server, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("tailscale durum dizini oluşturulamadı: %w", err)
	}

	lastCapturedAuthMu.Lock()
	lastCapturedAuthURL = ""
	lastCapturedAuthMu.Unlock()

	srv := &tsnet.Server{
		Dir:      dir,
		Hostname: tsnetHostname(),
		AuthKey:  authKey,
		Logf:     func(string, ...any) {},
		UserLogf: func(format string, args ...any) {
			msg := fmt.Sprintf(format, args...)
			if m := reTailscaleAuthURL.FindString(msg); m != "" {
				lastCapturedAuthMu.Lock()
				lastCapturedAuthURL = m
				lastCapturedAuthMu.Unlock()
			}
		},
	}

	if err := tsnetStartFunc(srv); err != nil {
		_ = tsnetCloseFunc(srv)
		return nil, fmt.Errorf("gömülü tailscale başlatılamadı: %w", err)
	}
	return srv, nil
}

// tsnetNode is a node taken out of service. Until finish, its lock stays held
// and new starts in this process wait.
type tsnetNode struct {
	srv  *tsnet.Server
	lock *tsnetLock
	done chan struct{}
}

// detachTsnetLocked takes the running node out of service. tsnetMu is held; the
// node must be closed without it.
func detachTsnetLocked() tsnetNode {
	closeAllTailnetForwardersLocked()
	clearCertWarmCache()
	n := tsnetNode{srv: tsnetServer, lock: tsnetHeld, done: make(chan struct{})}
	tsnetServer, tsnetState, tsnetHeld = nil, "", nil
	tsnetClosing = n.done
	return n
}

func (n tsnetNode) finish() {
	n.lock.release()
	tsnetMu.Lock()
	tsnetClosing = nil
	close(n.done)
	tsnetMu.Unlock()
}

func (n tsnetNode) close() error {
	defer n.finish()
	return tsnetCloseFunc(n.srv)
}

// waitTsnetCloseLocked waits for the running close. tsnetMu is held on entry
// and on return.
func waitTsnetCloseLocked(until time.Time) error {
	done := tsnetClosing
	tsnetMu.Unlock()
	defer tsnetMu.Lock()
	timer := time.NewTimer(time.Until(until))
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
		return errors.New(i18n.T("log_ncshare_tailscale_010", "Gömülü Tailscale hâlâ kapanıyor; biraz sonra yeniden deneyin"))
	}
}

func extractTailscaleStatusFromIPN(st *ipnstate.Status) NCShareTailscaleStatus {
	res := NCShareTailscaleStatus{
		Installed:  true,
		Managed:    true,
		BinaryPath: "embedded:tsnet",
		Hostname:   tsnetHostname(),
	}
	if st == nil {
		res.BackendState = "Stopped"
		return res
	}

	res.BackendState = strings.TrimSpace(st.BackendState)
	res.AuthURL = strings.TrimSpace(st.AuthURL)
	if res.AuthURL == "" {
		lastCapturedAuthMu.Lock()
		res.AuthURL = lastCapturedAuthURL
		lastCapturedAuthMu.Unlock()
	}

	seen := make(map[string]bool)
	var v4, v6 []string
	addAddr := func(addr netip.Addr) {
		if !addr.IsValid() {
			return
		}
		s := addr.String()
		if seen[s] {
			return
		}
		seen[s] = true
		if addr.Is4() {
			v4 = append(v4, s)
		} else {
			v6 = append(v6, s)
		}
	}

	for _, addr := range st.TailscaleIPs {
		addAddr(addr)
	}

	if st.Self != nil {
		for _, addr := range st.Self.TailscaleIPs {
			addAddr(addr)
		}
		res.SelfDNSName = strings.TrimSuffix(strings.TrimSpace(st.Self.DNSName), ".")
	}

	res.TailscaleIPs = append(v4, v6...)
	res.LoggedIn = strings.EqualFold(res.BackendState, "Running")
	if res.SelfDNSName != "" {
		res.FunnelURL = "https://" + res.SelfDNSName
	}
	if res.LoggedIn {
		if st.Self == nil {
			res.FunnelReason = "Tailscale düğüm bilgisi henüz hazır değil"
		} else if ferr := ipn.CheckFunnelAccess(443, st.Self); ferr != nil {
			res.FunnelReason = ferr.Error()
		} else if len(st.CertDomains) == 0 {
			res.FunnelReason = "HTTPS sertifikaları Tailscale DNS panelinde etkinleştirilmeli (https://login.tailscale.com/admin/dns)"
		} else if res.SelfDNSName == "" {
			res.FunnelReason = "MagicDNS devre dışı veya düğüm alan adı atanmamış"
		} else {
			res.FunnelAvailable = true
		}
	}
	return res
}

func queryTsnetStatus(ctx context.Context, srv *tsnet.Server) NCShareTailscaleStatus {
	if srv == nil {
		return NCShareTailscaleStatus{
			Installed:    true,
			Managed:      true,
			BinaryPath:   "embedded:tsnet",
			Hostname:     tsnetHostname(),
			BackendState: "Stopped",
		}
	}
	lc, err := srv.LocalClient()
	if err != nil {
		return NCShareTailscaleStatus{
			Installed:    true,
			Managed:      true,
			BinaryPath:   "embedded:tsnet",
			Hostname:     tsnetHostname(),
			BackendState: "Stopped",
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	qCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	st, err := lc.StatusWithoutPeers(qCtx)
	if err != nil {
		return NCShareTailscaleStatus{
			Installed:    true,
			Managed:      true,
			BinaryPath:   "embedded:tsnet",
			Hostname:     tsnetHostname(),
			BackendState: "Starting",
		}
	}
	return extractTailscaleStatusFromIPN(st)
}

func pickPrimaryTailscaleIP(ips []string) string {
	for _, s := range ips {
		if ip := net.ParseIP(strings.TrimSpace(s)); ip != nil && ip.To4() != nil {
			return s
		}
	}
	if len(ips) > 0 {
		return ips[0]
	}
	return ""
}

// GetTailscaleStatus returns embedded tsnet runtime status lazily without starting an unauthenticated node.
func GetTailscaleStatus(ctx context.Context) NCShareTailscaleStatus {
	if ctx == nil {
		ctx = context.Background()
	}

	tsnetMu.Lock()
	srv := tsnetServer
	matchesDir := srv != nil && tsnetState == tsnetStateDir()
	tsnetMu.Unlock()

	if !matchesDir {
		if !hasSavedTsnetState() {
			return NCShareTailscaleStatus{
				Installed:    true,
				Managed:      true,
				BinaryPath:   "embedded:tsnet",
				Hostname:     tsnetHostname(),
				BackendState: "Stopped",
				LoggedIn:     false,
			}
		}
		var err error
		srv, err = getOrStartTsnetServer("")
		if err != nil {
			state := "Stopped"
			if errors.Is(err, ErrTailscaleNodeBusy) {
				state = "Busy"
			}
			return NCShareTailscaleStatus{
				Installed:    true,
				Managed:      true,
				BinaryPath:   "embedded:tsnet",
				Hostname:     tsnetHostname(),
				BackendState: state,
				LoggedIn:     false,
			}
		}
	}

	st := queryTsnetStatus(ctx, srv)
	if !matchesDir {
		waitDeadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(waitDeadline) && ctx.Err() == nil {
			isTransitional := strings.EqualFold(st.BackendState, "Starting") ||
				strings.EqualFold(st.BackendState, "NoState") ||
				(strings.EqualFold(st.BackendState, "NeedsLogin") && st.AuthURL == "")
			if !isTransitional {
				break
			}
			select {
			case <-ctx.Done():
				return st
			case <-time.After(200 * time.Millisecond):
			}
			st = queryTsnetStatus(ctx, srv)
		}
	}
	if srv != nil && st.LoggedIn && st.FunnelAvailable && st.SelfDNSName != "" {
		prewarmTailscaleCert(srv, st.SelfDNSName)
	}
	return st
}

// OpenInDefaultBrowser opens url on this computer's desktop.
func OpenInDefaultBrowser(url string) error { return launchDefaultApp(url) }

// EnableTailscaleFunnel opens Tailscale's interactive Funnel/HTTPS activation URL in the default browser.
func EnableTailscaleFunnel(ctx context.Context) (string, error) {
	return EnableTailscaleFunnelWith(ctx, launchDefaultApp)
}

// EnableTailscaleFunnelWith hands the activation URL to open; the share service
// has no desktop and only passes the address on.
func EnableTailscaleFunnelWith(ctx context.Context, open func(string) error) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	tsnetMu.Lock()
	srv := tsnetServer
	matchesDir := srv != nil && tsnetState == tsnetStateDir()
	tsnetMu.Unlock()

	if !matchesDir {
		if !hasSavedTsnetState() {
			return "", errors.New("önce Tailscale hesabına bağlanın")
		}
		var err error
		srv, err = getOrStartTsnetServer("")
		if err != nil {
			return "", err
		}
	}

	lc, err := srv.LocalClient()
	if err != nil {
		return "", fmt.Errorf("tailscale yerel istemci başlatılamadı: %w", err)
	}

	qCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if info, qerr := lc.QueryFeature(qCtx, "funnel"); qerr == nil && info != nil {
		if info.Complete {
			return "enabled", nil
		}
		if u := strings.TrimSpace(info.URL); u != "" {
			_ = open(u)
			return u, nil
		}
	}

	fallbackURL := "https://login.tailscale.com/admin/dns"
	_ = open(fallbackURL)
	return fallbackURL, nil
}

// LoginTailscale starts the embedded tsnet node and authenticates via AuthKey or interactive browser login URL.
func LoginTailscale(ctx context.Context, authKey string) (string, error) {
	return LoginTailscaleWith(ctx, authKey, launchDefaultApp)
}

// LoginTailscaleWith is LoginTailscale with the login URL handed to open.
func LoginTailscaleWith(ctx context.Context, authKey string, open func(string) error) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	trimmedKey := strings.TrimSpace(authKey)

	srv, justStarted, err := getOrStartTsnetServerEx(trimmedKey)
	if err != nil {
		return "", err
	}

	lc, err := srv.LocalClient()
	if err != nil {
		return "", fmt.Errorf("tailscale yerel istemci başlatılamadı: %w", err)
	}

	if trimmedKey != "" {
		// Force auth-key registration if not yet Running
		upCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()

		st, serr := lc.StatusWithoutPeers(upCtx)
		if serr == nil && strings.EqualFold(st.BackendState, "Running") {
			cur := extractTailscaleStatusFromIPN(st)
			if cur.FunnelAvailable && cur.SelfDNSName != "" {
				prewarmTailscaleCert(srv, cur.SelfDNSName)
			}
			if cur.FunnelURL != "" {
				return cur.FunnelURL, nil
			}
			if ip := pickPrimaryTailscaleIP(cur.TailscaleIPs); ip != "" {
				return ip, nil
			}
			return "connected", nil
		}

		_ = lc.Start(upCtx, ipn.Options{AuthKey: trimmedKey})
		upSt, uerr := srv.Up(upCtx)
		if uerr != nil {
			return "", fmt.Errorf("tailscale Auth Key ile oturum açılamadı: %w", uerr)
		}
		res := extractTailscaleStatusFromIPN(upSt)
		if res.FunnelAvailable && res.SelfDNSName != "" {
			prewarmTailscaleCert(srv, res.SelfDNSName)
		}
		if res.FunnelURL != "" {
			return res.FunnelURL, nil
		}
		if ip := pickPrimaryTailscaleIP(res.TailscaleIPs); ip != "" {
			return ip, nil
		}
		return "connected", nil
	}

	// Check if already logged in and running
	st := queryTsnetStatus(ctx, srv)
	if st.LoggedIn {
		if st.FunnelAvailable && st.SelfDNSName != "" {
			prewarmTailscaleCert(srv, st.SelfDNSName)
		}
		if st.FunnelURL != "" {
			return st.FunnelURL, nil
		}
		if ip := pickPrimaryTailscaleIP(st.TailscaleIPs); ip != "" {
			return ip, nil
		}
		return "connected", nil
	}
	if st.AuthURL != "" {
		_ = open(st.AuthURL)
		return st.AuthURL, nil
	}

	// Interactive login via browser
	go func() {
		bgCtx, bgCancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer bgCancel()
		_, _ = srv.Up(bgCtx)
	}()

	interactiveTriggered := justStarted
	if !justStarted {
		lastCapturedAuthMu.Lock()
		lastCapturedAuthURL = ""
		lastCapturedAuthMu.Unlock()
		_ = lc.StartLoginInteractive(ctx)
		interactiveTriggered = true
	}

	startWait := time.Now()
	deadline := startWait.Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		cur := queryTsnetStatus(ctx, srv)
		if cur.LoggedIn {
			if cur.FunnelAvailable && cur.SelfDNSName != "" {
				prewarmTailscaleCert(srv, cur.SelfDNSName)
			}
			if cur.FunnelURL != "" {
				return cur.FunnelURL, nil
			}
			return "connected", nil
		}
		if cur.AuthURL != "" {
			_ = open(cur.AuthURL)
			return cur.AuthURL, nil
		}
		// Fallback only if freshly started tsnet didn't yield an AuthURL within 3 seconds
		if justStarted && !interactiveTriggered || (justStarted && interactiveTriggered && time.Since(startWait) >= 3*time.Second) {
			justStarted = false
			lastCapturedAuthMu.Lock()
			lastCapturedAuthURL = ""
			lastCapturedAuthMu.Unlock()
			_ = lc.StartLoginInteractive(ctx)
		}
		time.Sleep(250 * time.Millisecond)
	}

	return "", errors.New("tailscale tarayıcı giriş bağlantısı alınamadı; lütfen internet bağlantınızı kontrol edin")
}

// CloseEmbeddedTailscale stops the in-process tsnet server without erasing persisted credentials.
func CloseEmbeddedTailscale() error {
	resetSharedTsnetFunnel()
	waitUntil := time.Now().Add(tsnetCloseWait)

	tsnetMu.Lock()
	for tsnetClosing != nil {
		if err := waitTsnetCloseLocked(waitUntil); err != nil {
			tsnetMu.Unlock()
			return err
		}
	}
	if tsnetServer == nil {
		closeAllTailnetForwardersLocked()
		clearCertWarmCache()
		tsnetMu.Unlock()
		return nil
	}
	node := detachTsnetLocked()
	tsnetMu.Unlock()
	return node.close()
}

// takeTsnetForLogout returns the running node, or just the lock when none runs
// here, so that nobody can use the state directory until finish.
func takeTsnetForLogout() (tsnetNode, error) {
	waitUntil := time.Now().Add(tsnetCloseWait)
	tsnetMu.Lock()
	defer tsnetMu.Unlock()
	for {
		if tsnetClosing != nil {
			if err := waitTsnetCloseLocked(waitUntil); err != nil {
				return tsnetNode{}, err
			}
			continue
		}
		if tsnetServer == nil {
			break
		}
		if tsnetState == tsnetStateDir() {
			return detachTsnetLocked(), nil
		}
		old := detachTsnetLocked()
		tsnetMu.Unlock()
		resetSharedTsnetFunnel()
		_ = old.close()
		tsnetMu.Lock()
	}
	if tsnetBlocked.Load() {
		return tsnetNode{}, ErrTailscaleNodeBusy
	}
	lock, err := acquireTsnetLock(tsnetLockPath())
	if err != nil {
		return tsnetNode{}, err
	}
	closeAllTailnetForwardersLocked()
	clearCertWarmCache()
	node := tsnetNode{lock: lock, done: make(chan struct{})}
	tsnetClosing = node.done
	return node, nil
}

func logoutTsnetServer(ctx context.Context, srv *tsnet.Server) {
	if lc, err := srv.LocalClient(); err == nil && lc != nil {
		lCtx, lCancel := context.WithTimeout(ctx, 2*time.Second)
		defer lCancel()
		_ = lc.Logout(lCtx)
	}
}

// LogoutTailscale logs out the embedded Tailscale node, shuts down tsnet, and wipes persisted credentials.
// It changes nothing while another process owns the node.
func LogoutTailscale(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	node, err := takeTsnetForLogout()
	if err != nil {
		return err
	}
	defer node.finish()

	resetSharedTsnetFunnel()

	lastCapturedAuthMu.Lock()
	lastCapturedAuthURL = ""
	lastCapturedAuthMu.Unlock()

	if node.srv != nil {
		tsnetLogoutFunc(ctx, node.srv)
		_ = tsnetCloseFunc(node.srv)
	}

	stateDir := tsnetStateDir()
	if err := os.RemoveAll(stateDir); err != nil {
		return fmt.Errorf("tailscale oturum verileri temizlenemedi: %w", err)
	}
	return nil
}

// RemoveTailscale disables embedded Tailscale and wipes its state directory.
func RemoveTailscale() error {
	return LogoutTailscale(context.Background())
}

// EnsureEmbeddedTailnetForwarder ensures the embedded tsnet server listens on Tailnet TCP port
// localPort and pipes incoming Tailnet traffic to 127.0.0.1:<localPort>.
func EnsureEmbeddedTailnetForwarder(localPort int) error {
	if localPort <= 0 || localPort > 65535 {
		return fmt.Errorf("geçersiz yerel port: %d", localPort)
	}

	tsnetMu.Lock()
	srv := tsnetServer
	matchesDir := srv != nil && tsnetState == tsnetStateDir()
	if matchesDir {
		if _, exists := tsnetForwarders[localPort]; exists {
			tsnetMu.Unlock()
			return nil
		}
	}
	tsnetMu.Unlock()

	if !matchesDir {
		if !hasSavedTsnetState() {
			return errors.New("gömülü tailscale oturumu açık değil")
		}
		var err error
		srv, err = getOrStartTsnetServer("")
		if err != nil {
			return err
		}
	}

	tsnetMu.Lock()
	defer tsnetMu.Unlock()
	if tsnetServer != srv || tsnetState != tsnetStateDir() {
		return errors.New("gömülü tailscale sunucusu yeniden başlatıldı")
	}
	if _, exists := tsnetForwarders[localPort]; exists {
		return nil
	}

	ln, err := srv.Listen("tcp", fmt.Sprintf(":%d", localPort))
	if err != nil {
		return fmt.Errorf("tailnet port dinleyicisi açılamadı (:%d): %w", localPort, err)
	}
	tsnetForwarders[localPort] = ln

	go func(listener net.Listener, port int) {
		defer func() {
			tsnetMu.Lock()
			if cur, ok := tsnetForwarders[port]; ok && cur == listener {
				delete(tsnetForwarders, port)
			}
			tsnetMu.Unlock()
		}()
		acceptAndPipeTailnet(listener, port)
	}(ln, localPort)

	return nil
}

func acceptAndPipeTailnet(ln net.Listener, localPort int) {
	localAddr := fmt.Sprintf("127.0.0.1:%d", localPort)
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go pipeLocalConn(conn, localAddr)
	}
}

// CanDialEmbeddedTailscale reports whether an authenticated/saved embedded tsnet state is available for outbound dials.
func CanDialEmbeddedTailscale() bool {
	if canDialEmbeddedTailscaleFunc == nil {
		return false
	}
	if tsnetBlocked.Load() && !EmbeddedTailscaleRunning() {
		return false
	}
	return canDialEmbeddedTailscaleFunc()
}

// DialEmbeddedTailscale dials an address through the embedded tsnet userspace Tailnet stack.
func DialEmbeddedTailscale(ctx context.Context, network, addr string) (net.Conn, error) {
	if embeddedTailscaleDialFunc == nil {
		return nil, errors.New("gömülü tailscale çıkış yönlendiricisi hazır değil")
	}
	return embeddedTailscaleDialFunc(ctx, network, addr)
}

func hasPeerWithTailscaleIP(st *ipnstate.Status, targetIP netip.Addr) bool {
	if st == nil || !targetIP.IsValid() {
		return false
	}
	if st.Self != nil {
		for _, addr := range st.Self.TailscaleIPs {
			if addr == targetIP {
				return true
			}
		}
	}
	for _, peer := range st.Peer {
		if peer == nil {
			continue
		}
		for _, addr := range peer.TailscaleIPs {
			if addr == targetIP {
				return true
			}
		}
	}
	return false
}

func dialEmbeddedTailscaleReal(ctx context.Context, network, addr string) (net.Conn, error) {
	if !hasSavedTsnetState() {
		return nil, errors.New("gömülü tailscale oturumu açık değil")
	}
	srv, err := getOrStartTsnetServer("")
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	st := queryTsnetStatus(ctx, srv)
	if !st.LoggedIn {
		if strings.EqualFold(st.BackendState, "NeedsLogin") && st.AuthURL != "" {
			return nil, errors.New("gömülü tailscale oturumu giriş bekliyor")
		}
		upCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		_, _ = srv.Up(upCtx)
		cancel()
	}

	lc, err := srv.LocalClient()
	if err != nil {
		return nil, fmt.Errorf("gömülü tailscale yerel istemcisi hazır değil: %w", err)
	}

	host, _, splitErr := net.SplitHostPort(addr)
	if splitErr != nil {
		host = addr
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	parsedIP := net.ParseIP(host)
	isCGNAT := parsedIP != nil && isTailscaleCGNAT(parsedIP)
	var targetAddr netip.Addr
	if isCGNAT {
		targetAddr, _ = netip.ParseAddr(parsedIP.String())
	}

	statusCtx, statusCancel := context.WithTimeout(ctx, 3500*time.Millisecond)
	defer statusCancel()

	var lastBackendState string
	for {
		fullSt, serr := lc.Status(statusCtx)
		if serr == nil && fullSt != nil {
			lastBackendState = strings.TrimSpace(fullSt.BackendState)
			if !strings.EqualFold(lastBackendState, "Running") {
				if strings.EqualFold(lastBackendState, "NeedsLogin") {
					return nil, errors.New("gömülü tailscale oturumu açık değil (NeedsLogin)")
				}
			} else if !isCGNAT || !targetAddr.IsValid() || hasPeerWithTailscaleIP(fullSt, targetAddr) {
				break
			}
		}
		if statusCtx.Err() != nil {
			if lastBackendState != "" && !strings.EqualFold(lastBackendState, "Running") {
				return nil, fmt.Errorf("gömülü Tailscale bağlantısı hazır değil (%s)", lastBackendState)
			}
			if isCGNAT {
				return nil, fmt.Errorf("gömülü Tailscale ağında hedef cihaz (%s) bulunamadı (farklı hesap veya Funnel kapalı)", host)
			}
			break
		}
		select {
		case <-statusCtx.Done():
			if lastBackendState != "" && !strings.EqualFold(lastBackendState, "Running") {
				return nil, fmt.Errorf("gömülü Tailscale bağlantısı hazır değil (%s)", lastBackendState)
			}
			if isCGNAT {
				return nil, fmt.Errorf("gömülü Tailscale ağında hedef cihaz (%s) bulunamadı (farklı hesap veya Funnel kapalı)", host)
			}
		case <-time.After(300 * time.Millisecond):
		}
	}

	dialCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		dialCtx, cancel = context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
	}
	return srv.Dial(dialCtx, network, addr)
}

// ---------------------------------------------------------
// Shared Ref-Counted :443 Tailscale Funnel/TLS Reverse Proxy
// ---------------------------------------------------------

type sharedTsnetFunnel struct {
	ln        net.Listener
	proxySrv  *http.Server
	publicURL string
	isPublic  bool
	targetKey string
	refs      int
	wg        sync.WaitGroup
}

var (
	tsnetFunnelMu        sync.Mutex
	activeSharedFunnel   *sharedTsnetFunnel
	tsnetFunnelStarting  bool
	tsnetFunnelStartDone chan struct{}
)

type funnelSourceKey struct{}

// funnelSourceIP returns the guest behind a proxy connection. On a Funnel
// connection RemoteAddr is Tailscale's relay; the guest is FunnelConn.Src.
func funnelSourceIP(c net.Conn) string {
	for inner := c; ; {
		if fc, ok := inner.(*ipn.FunnelConn); ok && fc.Src.IsValid() {
			return fc.Src.Addr().WithZone("").Unmap().String()
		}
		u, ok := inner.(interface{ NetConn() net.Conn })
		if !ok {
			return guestAddrIP(c.RemoteAddr())
		}
		inner = u.NetConn()
	}
}

func shutdownSharedTsnetFunnel(sf *sharedTsnetFunnel) {
	if sf == nil {
		return
	}
	if sf.proxySrv != nil {
		sCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = sf.proxySrv.Shutdown(sCtx)
		cancel()
	}
	if sf.ln != nil {
		_ = sf.ln.Close()
	}
	sf.wg.Wait()
}

func resetSharedTsnetFunnel() {
	tsnetFunnelMu.Lock()
	sf := activeSharedFunnel
	activeSharedFunnel = nil
	tsnetFunnelMu.Unlock()

	shutdownSharedTsnetFunnel(sf)
}

func releaseSharedTsnetFunnel(sf *sharedTsnetFunnel) {
	if sf == nil {
		return
	}
	tsnetFunnelMu.Lock()
	if sf.refs > 0 {
		sf.refs--
	}
	var toShutdown *sharedTsnetFunnel
	if sf.refs <= 0 && activeSharedFunnel == sf {
		activeSharedFunnel = nil
		toShutdown = sf
	}
	tsnetFunnelMu.Unlock()

	shutdownSharedTsnetFunnel(toShutdown)
}

func acquireSharedTsnetFunnel(
	targetKey string,
	scheme string,
	localPort int,
	dnsName string,
	requirePublic bool,
	listenFunnel func() (net.Listener, error),
	listenTLS func() (net.Listener, error),
) (*sharedTsnetFunnel, error) {
	return acquireSharedTsnetFunnelCtx(context.Background(), targetKey, scheme, localPort, dnsName, requirePublic, listenFunnel, listenTLS)
}

func acquireSharedTsnetFunnelCtx(
	ctx context.Context,
	targetKey string,
	scheme string,
	localPort int,
	dnsName string,
	requirePublic bool,
	listenFunnel func() (net.Listener, error),
	listenTLS func() (net.Listener, error),
) (*sharedTsnetFunnel, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		tsnetFunnelMu.Lock()

		if activeSharedFunnel != nil && activeSharedFunnel.targetKey == targetKey {
			if requirePublic && !activeSharedFunnel.isPublic {
				tsnetFunnelMu.Unlock()
				return nil, errors.New("tailscale genel funnel etkin değil; yalnızca özel tailnet TLS aktif")
			}
			activeSharedFunnel.refs++
			sf := activeSharedFunnel
			tsnetFunnelMu.Unlock()
			return sf, nil
		}

		if tsnetFunnelStarting {
			waitCh := tsnetFunnelStartDone
			tsnetFunnelMu.Unlock()
			select {
			case <-waitCh:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}

		var stale *sharedTsnetFunnel
		if activeSharedFunnel != nil && activeSharedFunnel.refs <= 0 {
			stale = activeSharedFunnel
			activeSharedFunnel = nil
		}
		if stale != nil {
			tsnetFunnelMu.Unlock()
			shutdownSharedTsnetFunnel(stale)
			continue
		}

		// Single-flight funnel setup outside tsnetFunnelMu so slow network calls never block peers or timeout waits.
		tsnetFunnelStarting = true
		startDone := make(chan struct{})
		tsnetFunnelStartDone = startDone
		tsnetFunnelMu.Unlock()

		type startRes struct {
			sf  *sharedTsnetFunnel
			err error
		}
		resCh := make(chan startRes, 1)
		var abandoned atomic.Bool

		go func() {
			defer func() {
				tsnetFunnelMu.Lock()
				tsnetFunnelStarting = false
				if tsnetFunnelStartDone == startDone {
					close(startDone)
					tsnetFunnelStartDone = nil
				}
				tsnetFunnelMu.Unlock()
			}()

			var ln net.Listener
			var funnelErr error
			isPublic := false

			if listenFunnel != nil {
				ln, funnelErr = listenFunnel()
				if ln != nil {
					isPublic = true
				} else if funnelErr != nil {
					tailscaleLog("WARN", i18n.Tf("log_ncshare_tailscale_003", "NCShare: Tailscale Funnel başlatılamadı (%v), Tailnet TLS deneniyor", funnelErr))
				}
			}
			if ln == nil && !requirePublic && listenTLS != nil {
				ln, funnelErr = listenTLS()
				if ln == nil && funnelErr != nil {
					tailscaleLog("WARN", i18n.Tf("log_ncshare_tailscale_004", "NCShare: Tailscale TLS başlatılamadı (%v), Tailnet P2P IP'ye düşülüyor", funnelErr))
				}
			}
			if ln == nil {
				if funnelErr == nil {
					funnelErr = errors.New("tailscale funnel dinleyicisi açılamadı")
				}
				resCh <- startRes{err: funnelErr}
				return
			}

			targetURL, _ := url.Parse(fmt.Sprintf("%s://127.0.0.1:%d", scheme, localPort))
			// Rewrite runs after hop-by-hop headers are removed, so the guest cannot
			// strip ours by naming it in Connection. It also drops Forwarded and X-Forwarded-*.
			proxy := &httputil.ReverseProxy{Rewrite: func(pr *httputil.ProxyRequest) {
				pr.Out.URL.RawQuery = pr.In.URL.RawQuery
				pr.SetURL(targetURL)
				pr.Out.Host = pr.In.Host
				pr.Out.Header.Set("X-Forwarded-Proto", "https")
				pr.Out.Header.Del("CF-Connecting-IP")
				pr.Out.Header.Del("X-Real-IP")
				if ip, _ := pr.In.Context().Value(funnelSourceKey{}).(string); ip != "" {
					pr.Out.Header.Set("X-Real-IP", ip)
				}
			}}
			proxy.FlushInterval = -1
			if scheme == "https" {
				proxy.Transport = &http.Transport{
					TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
				}
			}

			proxySrv := &http.Server{
				Handler:           proxy,
				ReadHeaderTimeout: 60 * time.Second,
				ConnContext: func(ctx context.Context, c net.Conn) context.Context {
					return context.WithValue(ctx, funnelSourceKey{}, funnelSourceIP(c))
				},
			}

			sf := &sharedTsnetFunnel{
				ln:        ln,
				proxySrv:  proxySrv,
				publicURL: "https://" + dnsName,
				isPublic:  isPublic,
				targetKey: targetKey,
				refs:      1,
			}

			tsnetFunnelMu.Lock()
			if abandoned.Load() {
				tsnetFunnelMu.Unlock()
				_ = ln.Close()
				resCh <- startRes{err: context.Canceled}
				return
			}
			sf.wg.Add(1)
			go func(s *sharedTsnetFunnel) {
				defer s.wg.Done()
				_ = s.proxySrv.Serve(s.ln)
			}(sf)
			activeSharedFunnel = sf
			tailscaleLog("INFO", i18n.Tf("log_ncshare_tailscale_005", "NCShare: Tailscale HTTPS/Funnel yayını etkin: %s", sf.publicURL))
			resCh <- startRes{sf: sf}
			tsnetFunnelMu.Unlock()
		}()

		select {
		case res := <-resCh:
			return res.sf, res.err
		case <-ctx.Done():
			tsnetFunnelMu.Lock()
			abandoned.Store(true)
			tsnetFunnelMu.Unlock()
			select {
			case res := <-resCh:
				if res.sf != nil {
					releaseSharedTsnetFunnel(res.sf)
				}
			default:
			}
			return nil, ctx.Err()
		}
	}
}

// ---------------------------------------------------------
// Embedded Tailscale Funnel TunnelProvider
// ---------------------------------------------------------

// TailscaleFunnelProvider exposes a local NCommander server via embedded tsnet.ListenFunnel.
type TailscaleFunnelProvider struct {
	mu              sync.Mutex
	localScheme     string
	authKey         string
	requirePublic   bool
	publicURL       string
	running         bool
	preserveOnClose bool

	sharedFunnel *sharedTsnetFunnel
	funnelLn     net.Listener
	tailnetLn    net.Listener
	proxySrv     *http.Server
	wg           sync.WaitGroup

	// Test hooks for offline unit verification
	statusFunc      func(ctx context.Context) NCShareTailscaleStatus
	startFunnelFunc func(ctx context.Context, localPort int) (string, error)
	stopFunnelFunc  func() error
}

// NewTailscaleFunnelProvider creates an embedded tsnet Funnel tunnel provider.
func NewTailscaleFunnelProvider(localScheme, authKey string) *TailscaleFunnelProvider {
	return &TailscaleFunnelProvider{
		localScheme: normalizeTunnelScheme(localScheme),
		authKey:     strings.TrimSpace(authKey),
	}
}

// WithRequirePublic configures whether this provider requires a publicly reachable Funnel endpoint
// (and must NOT fall back to private Tailnet TLS / 100.x.x.x P2P IP).
func (p *TailscaleFunnelProvider) WithRequirePublic(req bool) *TailscaleFunnelProvider {
	p.mu.Lock()
	p.requirePublic = req
	p.mu.Unlock()
	return p
}

func (p *TailscaleFunnelProvider) Name() string {
	return "tailscale_funnel"
}

func (p *TailscaleFunnelProvider) IsAvailable() bool {
	if p.statusFunc != nil {
		return p.statusFunc(context.Background()).Installed
	}
	p.mu.Lock()
	authKey := p.authKey
	p.mu.Unlock()
	return hasSavedTsnetState() || strings.TrimSpace(authKey) != ""
}

// SetPreserveOnClose configures whether Stop() should keep the listeners untouched on app shutdown.
func (p *TailscaleFunnelProvider) SetPreserveOnClose(preserve bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.preserveOnClose = preserve
}

func (p *TailscaleFunnelProvider) Start(ctx context.Context, localPort int) (string, error) {
	if localPort <= 0 || localPort > 65535 {
		return "", fmt.Errorf("geçersiz yerel port: %d", localPort)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	p.mu.Lock()
	authKey := p.authKey
	scheme := p.localScheme
	startHook := p.startFunnelFunc
	p.mu.Unlock()

	if startHook != nil {
		u, err := startHook(ctx, localPort)
		if err != nil {
			return "", err
		}
		p.mu.Lock()
		p.publicURL = u
		p.running = true
		p.preserveOnClose = false
		p.mu.Unlock()
		return u, nil
	}

	srv, err := getOrStartTsnetServer(authKey)
	if err != nil {
		return "", err
	}

	st := queryTsnetStatus(ctx, srv)
	if !st.LoggedIn && authKey != "" {
		if _, lerr := LoginTailscale(ctx, authKey); lerr == nil {
			st = queryTsnetStatus(ctx, srv)
		}
	}
	if !st.LoggedIn {
		upCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, _ = srv.Up(upCtx)
		cancel()
		st = queryTsnetStatus(ctx, srv)
	}

	if !st.LoggedIn {
		return "", errors.New("gömülü tailscale oturumu açık değil; lütfen Ayarlar'dan Tailscale hesabına bağlanın")
	}

	// Ensure Tailnet P2P port forwarding (:localPort -> 127.0.0.1:localPort) is ALWAYS active
	// even if public Funnel ACL or HTTPS certificates are not enabled in the user's tailnet.
	fwdErr := EnsureEmbeddedTailnetForwarder(localPort)

	if st.FunnelAvailable && st.SelfDNSName != "" {
		prewarmTailscaleCert(srv, st.SelfDNSName)
	} else if st.FunnelReason != "" {
		tailscaleLog("WARN", i18n.Tf("log_ncshare_tailscale_006", "NCShare: Tailscale Funnel henüz hazır değil (%s); yerel Tailnet P2P dinleyici yedek olarak etkin", st.FunnelReason))
	}

	return p.serveTailscaleListenerOrFallbackCtx(
		ctx,
		localPort,
		scheme,
		st,
		fwdErr,
		func() (net.Listener, error) { return srv.ListenFunnel("tcp", ":443") },
		func() (net.Listener, error) { return srv.ListenTLS("tcp", ":443") },
	)
}

func (p *TailscaleFunnelProvider) serveTailscaleListenerOrFallback(
	localPort int,
	scheme string,
	st NCShareTailscaleStatus,
	fwdErr error,
	listenFunnel func() (net.Listener, error),
	listenTLS func() (net.Listener, error),
) (string, error) {
	return p.serveTailscaleListenerOrFallbackCtx(context.Background(), localPort, scheme, st, fwdErr, listenFunnel, listenTLS)
}

func (p *TailscaleFunnelProvider) serveTailscaleListenerOrFallbackCtx(
	ctx context.Context,
	localPort int,
	scheme string,
	st NCShareTailscaleStatus,
	fwdErr error,
	listenFunnel func() (net.Listener, error),
	listenTLS func() (net.Listener, error),
) (string, error) {
	p.mu.Lock()
	requirePublic := p.requirePublic
	p.mu.Unlock()

	var funnelErr error
	dnsName := strings.TrimSuffix(strings.TrimSpace(st.SelfDNSName), ".")
	if dnsName != "" {
		targetKey := fmt.Sprintf("%s|%s://127.0.0.1:%d", dnsName, scheme, localPort)
		var sf *sharedTsnetFunnel
		sf, funnelErr = acquireSharedTsnetFunnelCtx(ctx, targetKey, scheme, localPort, dnsName, requirePublic, listenFunnel, listenTLS)
		if funnelErr == nil && sf != nil {
			p.mu.Lock()
			p.sharedFunnel = sf
			p.funnelLn = nil
			p.tailnetLn = nil
			p.proxySrv = nil
			p.publicURL = sf.publicURL
			p.running = true
			p.preserveOnClose = false
			pubURL := p.publicURL
			p.mu.Unlock()
			return pubURL, nil
		}
	}

	if requirePublic {
		if funnelErr != nil {
			return "", fmt.Errorf("tailscale genel funnel kullanılamıyor (Web Link için genel HTTPS tüneli gerekli): %w", funnelErr)
		}
		return "", errors.New("tailscale genel funnel kullanılamıyor (Web Link için MagicDNS/Funnel gerekli)")
	}

	if fwdErr == nil {
		if primaryIP := pickPrimaryTailscaleIP(st.TailscaleIPs); primaryIP != "" {
			p.mu.Lock()
			p.sharedFunnel = nil
			p.funnelLn = nil
			p.tailnetLn = nil
			p.proxySrv = nil
			p.publicURL = fmt.Sprintf("%s://%s:%d", scheme, primaryIP, localPort)
			p.running = true
			p.preserveOnClose = false
			pubURL := p.publicURL
			p.mu.Unlock()
			tailscaleLog("WARN", i18n.Tf("log_ncshare_tailscale_007", "NCShare: Tailscale genel Funnel kapalı; özel Tailnet P2P adresi kullanılıyor: %s", pubURL))
			return pubURL, nil
		}
	}

	if funnelErr != nil {
		return "", fmt.Errorf("tailscale funnel ve P2P bağlantısı başlatılamadı: %w", funnelErr)
	}
	if fwdErr != nil {
		return "", fmt.Errorf("tailscale P2P port yönlendirmesi başlatılamadı: %w", fwdErr)
	}
	return "", errors.New("gömülü tailscale adresi (IP veya MagicDNS) alınamadı")
}

// tailnetSources maps the local address of a forwarder's loopback connection,
// which the share server sees as RemoteAddr, to the tailnet guest's address.
var tailnetSources sync.Map

// guestAddrIP returns the bare IP of a guest's address, or "" if it has none.
func guestAddrIP(addr net.Addr) string {
	if addr == nil {
		return ""
	}
	ap, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return ""
	}
	return ap.Addr().WithZone("").Unmap().String()
}

type ncSharePeerKey struct{}

// ncSharePeer keeps a forwarded guest's address for the life of a server
// connection: the forwarder can drop its record (guest gone) while the server
// still works through buffered requests.
type ncSharePeer struct{ ip atomic.Pointer[string] }

func (p *ncSharePeer) resolve(remoteAddr string) string {
	if ip := p.ip.Load(); ip != nil {
		return *ip
	}
	v, ok := tailnetSources.Load(remoteAddr)
	if !ok {
		return ""
	}
	ip := v.(string)
	p.ip.Store(&ip)
	return ip
}

// forwardedGuestIP returns the tailnet address behind r, if the forwarder carried it.
func forwardedGuestIP(r *http.Request) string {
	if p, ok := r.Context().Value(ncSharePeerKey{}).(*ncSharePeer); ok {
		return p.resolve(r.RemoteAddr)
	}
	v, _ := tailnetSources.Load(r.RemoteAddr)
	ip, _ := v.(string)
	return ip
}

func pipeLocalConn(src net.Conn, targetAddr string) {
	defer src.Close()
	dst, err := net.DialTimeout("tcp", targetAddr, 5*time.Second)
	if err != nil {
		return
	}
	defer dst.Close()

	// Recorded before the first byte is copied, removed before dst frees its port.
	if ip := guestAddrIP(src.RemoteAddr()); ip != "" {
		key := dst.LocalAddr().String()
		tailnetSources.Store(key, ip)
		defer tailnetSources.CompareAndDelete(key, ip)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(dst, src)
		if tc, ok := dst.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(src, dst)
	}()
	wg.Wait()
}

func (p *TailscaleFunnelProvider) Stop() error {
	p.mu.Lock()
	preserve := p.preserveOnClose
	stopHook := p.stopFunnelFunc
	shared := p.sharedFunnel
	funnelLn := p.funnelLn
	tailnetLn := p.tailnetLn
	proxySrv := p.proxySrv
	p.sharedFunnel = nil
	p.funnelLn = nil
	p.tailnetLn = nil
	p.proxySrv = nil
	p.running = false
	p.publicURL = ""
	p.mu.Unlock()

	if preserve {
		return nil
	}
	if shared != nil {
		releaseSharedTsnetFunnel(shared)
	}
	if stopHook != nil {
		return stopHook()
	}

	if proxySrv != nil {
		sCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = proxySrv.Shutdown(sCtx)
		cancel()
	}
	if funnelLn != nil {
		_ = funnelLn.Close()
	}
	if tailnetLn != nil {
		_ = tailnetLn.Close()
	}
	p.wg.Wait()
	return nil
}

// IsRunning reports whether this Funnel provider currently considers its endpoint active.
func (p *TailscaleFunnelProvider) IsRunning() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.running
}
