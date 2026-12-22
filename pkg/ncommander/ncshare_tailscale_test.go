package ncommander

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"

	"gdrive_mirror_wails/pkg/appdir"
)

func TestExtractTailscaleStatusFromIPN(t *testing.T) {
	st := &ipnstate.Status{
		BackendState: "Running",
		CertDomains:  []string{"ncommander-pc.tail9988.ts.net"},
		TailscaleIPs: []netip.Addr{
			netip.MustParseAddr("fd7a:115c:a1e0::1"),
			netip.MustParseAddr("100.101.102.105"),
		},
		Self: &ipnstate.PeerStatus{
			DNSName: "ncommander-pc.tail9988.ts.net.",
			CapMap: tailcfg.NodeCapMap{
				tailcfg.CapabilityHTTPS:                        nil,
				tailcfg.NodeAttrFunnel:                         nil,
				tailcfg.CapabilityFunnelPorts + "?ports=443": nil,
			},
		},
	}

	got := extractTailscaleStatusFromIPN(st)
	if !got.Installed || !got.Managed || !got.LoggedIn {
		t.Fatalf("unexpected flags: %+v", got)
	}
	if got.SelfDNSName != "ncommander-pc.tail9988.ts.net" {
		t.Fatalf("SelfDNSName=%q, want trailing dot stripped", got.SelfDNSName)
	}
	if got.FunnelURL != "https://ncommander-pc.tail9988.ts.net" {
		t.Fatalf("FunnelURL=%q", got.FunnelURL)
	}
	if !got.FunnelAvailable || got.FunnelReason != "" {
		t.Fatalf("expected FunnelAvailable=true with empty reason, got avail=%v reason=%q", got.FunnelAvailable, got.FunnelReason)
	}
	if len(got.TailscaleIPs) != 2 || got.TailscaleIPs[0] != "100.101.102.105" {
		t.Fatalf("expected IPv4 prioritized first, got %v", got.TailscaleIPs)
	}

	// Missing HTTPS capability / Funnel node attribute / CertDomains must accurately report FunnelAvailable=false
	noHTTPS := extractTailscaleStatusFromIPN(&ipnstate.Status{
		BackendState: "Running",
		Self: &ipnstate.PeerStatus{
			DNSName: "ncommander-pc.tail9988.ts.net.",
			CapMap:  tailcfg.NodeCapMap{},
		},
	})
	if noHTTPS.FunnelAvailable || noHTTPS.FunnelReason == "" {
		t.Fatalf("expected FunnelAvailable=false and non-empty FunnelReason when HTTPS/Funnel disabled, got: %+v", noHTTPS)
	}

	noCertDomain := extractTailscaleStatusFromIPN(&ipnstate.Status{
		BackendState: "Running",
		Self: &ipnstate.PeerStatus{
			DNSName: "ncommander-pc.tail9988.ts.net.",
			CapMap: tailcfg.NodeCapMap{
				tailcfg.CapabilityHTTPS:                        nil,
				tailcfg.NodeAttrFunnel:                         nil,
				tailcfg.CapabilityFunnelPorts + "?ports=443": nil,
			},
		},
	})
	if noCertDomain.FunnelAvailable || noCertDomain.FunnelReason == "" {
		t.Fatalf("expected FunnelAvailable=false when CertDomains is empty, got: %+v", noCertDomain)
	}

	needsLogin := extractTailscaleStatusFromIPN(&ipnstate.Status{
		BackendState: "NeedsLogin",
		AuthURL:      "https://login.tailscale.com/a/abc123",
	})
	if needsLogin.LoggedIn || needsLogin.AuthURL != "https://login.tailscale.com/a/abc123" || needsLogin.FunnelAvailable {
		t.Fatalf("unexpected NeedsLogin status: %+v", needsLogin)
	}
}

func TestEmbeddedTailscale_LazyStatusAndLogoutCleanup(t *testing.T) {
	tmpAppDir := t.TempDir()
	restoreAppdir := appdir.Override(tmpAppDir)
	defer restoreAppdir()

	// Without saved tsnet state, GetTailscaleStatus must NOT spawn tsnet and must return Stopped immediately.
	st := GetTailscaleStatus(context.Background())
	if !st.Installed || !st.Managed || st.LoggedIn || st.BackendState != "Stopped" {
		t.Fatalf("expected lazy Stopped status when uninitialized, got: %+v", st)
	}
	if hasSavedTsnetState() {
		t.Fatal("expected hasSavedTsnetState() == false cleanly")
	}

	pNoAuth := NewTailscaleFunnelProvider("https", "")
	if pNoAuth.IsAvailable() {
		t.Fatal("expected provider IsAvailable() == false without saved state or authKey")
	}
	pWithAuth := NewTailscaleFunnelProvider("https", "tskey-auth-test")
	if !pWithAuth.IsAvailable() {
		t.Fatal("expected provider IsAvailable() == true with authKey")
	}

	// Simulate saved tsnet state file and verify hasSavedTsnetState + LogoutTailscale cleanup
	if err := os.MkdirAll(tsnetStateDir(), 0o700); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	if err := os.WriteFile(tsnetStateFilePath(), []byte(`{"_current-profile":"dummy"}`), 0o600); err != nil {
		t.Fatalf("WriteFile state failed: %v", err)
	}
	if !hasSavedTsnetState() {
		t.Fatal("expected hasSavedTsnetState() == true when tailscaled.state exists")
	}
	if !pNoAuth.IsAvailable() {
		t.Fatal("expected provider IsAvailable() == true when saved state exists")
	}

	if err := LogoutTailscale(context.Background()); err != nil {
		t.Fatalf("LogoutTailscale failed: %v", err)
	}
	if _, err := os.Stat(tsnetStateDir()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected tsnetStateDir to be removed on logout, err=%v", err)
	}
	if hasSavedTsnetState() {
		t.Fatal("expected hasSavedTsnetState() == false after logout")
	}
}

func TestTailscaleFunnelProvider_LifecycleAndPreserveOnClose(t *testing.T) {
	ctx := context.Background()

	startCount := 0
	stopCount := 0

	p := NewTailscaleFunnelProvider("https", "")
	p.statusFunc = func(context.Context) NCShareTailscaleStatus {
		return NCShareTailscaleStatus{
			Installed:   true,
			Managed:     true,
			LoggedIn:    true,
			SelfDNSName: "ncommander.tail1234.ts.net",
		}
	}
	p.startFunnelFunc = func(_ context.Context, localPort int) (string, error) {
		if localPort != 49821 {
			t.Fatalf("unexpected localPort=%d", localPort)
		}
		startCount++
		return "https://ncommander.tail1234.ts.net", nil
	}
	p.stopFunnelFunc = func() error {
		stopCount++
		return nil
	}

	urlStr, err := p.Start(ctx, 49821)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if urlStr != "https://ncommander.tail1234.ts.net" {
		t.Fatalf("urlStr=%q, want https://ncommander.tail1234.ts.net", urlStr)
	}
	if startCount != 1 {
		t.Fatalf("startCount=%d, want 1", startCount)
	}

	// PreserveOnClose=true skips stopFunnelFunc
	p.SetPreserveOnClose(true)
	if err := p.Stop(); err != nil {
		t.Fatalf("Stop(preserve) failed: %v", err)
	}
	if stopCount != 0 {
		t.Fatalf("expected preserveOnClose to skip stopFunnelFunc, got stopCount=%d", stopCount)
	}

	// Subsequent Start resets preserveOnClose=false so Stop() calls stopFunnelFunc
	if _, err := p.Start(ctx, 49821); err != nil {
		t.Fatalf("second Start failed: %v", err)
	}
	if err := p.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if stopCount != 1 {
		t.Fatalf("expected stopCount=1 after normal Stop, got %d", stopCount)
	}
}

func TestSetupShareNetworking_TunnelProviderModes(t *testing.T) {
	origTSFactory := tailscaleProviderFactory
	origTSStatus := tailscaleStatusQueryFunc
	origCFFactory := cloudflareTunnelFactory
	defer func() {
		tailscaleProviderFactory = origTSFactory
		tailscaleStatusQueryFunc = origTSStatus
		cloudflareTunnelFactory = origCFFactory
	}()

	tailscaleStatusQueryFunc = func(context.Context) NCShareTailscaleStatus {
		return NCShareTailscaleStatus{
			Installed:    true,
			Managed:      true,
			LoggedIn:     true,
			TailscaleIPs: []string{"100.77.88.99"},
			SelfDNSName:  "mybox.tail99.ts.net",
			FunnelURL:    "https://mybox.tail99.ts.net",
		}
	}

	t.Run("auto_prefers_tailscale_and_skips_cloudflare", func(t *testing.T) {
		tailscaleProviderFactory = func(string, string) TunnelProvider {
			return NewMockTunnelProvider("tailscale_funnel", "https://mybox.tail99.ts.net")
		}
		cloudflareTunnelFactory = func(string) TunnelProvider {
			return NewMockTunnelProvider("cloudflare_quick", "https://cf-should-not-win.trycloudflare.com")
		}
		res := setupShareNetworking(
			context.Background(),
			49821,
			"https",
			true,
			NCShareNetworkConfig{TunnelProvider: "auto"},
			nil,
			nil,
			3*time.Second,
		)
		defer res.tunnelMgr.Stop()

		if res.tunnelURL != "https://mybox.tail99.ts.net" {
			t.Fatalf("tunnelURL=%q, want Tailscale Funnel URL", res.tunnelURL)
		}
		hasUserspaceIP := false
		for _, ep := range res.endpoints {
			if ep == "https://100.77.88.99:49821" {
				hasUserspaceIP = true
			}
			if ep == "https://cf-should-not-win.trycloudflare.com" {
				t.Fatalf("expected Cloudflare to be skipped when Tailscale succeeded, endpoints=%v", res.endpoints)
			}
		}
		if !hasUserspaceIP {
			t.Fatalf("expected embedded tsnet IP https://100.77.88.99:49821 in endpoints: %v", res.endpoints)
		}
	})

	t.Run("cloudflare_mode_ignores_tailscale", func(t *testing.T) {
		tailscaleProviderFactory = func(string, string) TunnelProvider {
			return NewMockTunnelProvider("tailscale_funnel", "https://ts-should-not-run.ts.net")
		}
		cloudflareTunnelFactory = func(string) TunnelProvider {
			return NewMockTunnelProvider("cloudflare_quick", "https://cf-only.trycloudflare.com")
		}
		res := setupShareNetworking(
			context.Background(),
			49821,
			"https",
			true,
			NCShareNetworkConfig{TunnelProvider: "cloudflare"},
			nil,
			nil,
			3*time.Second,
		)
		defer res.tunnelMgr.Stop()

		if res.tunnelURL != "https://cf-only.trycloudflare.com" {
			t.Fatalf("tunnelURL=%q, want Cloudflare URL", res.tunnelURL)
		}
		for _, ep := range res.endpoints {
			if ep == "https://ts-should-not-run.ts.net" {
				t.Fatalf("expected Tailscale to be ignored in cloudflare mode, endpoints=%v", res.endpoints)
			}
		}
	})

	t.Run("both_embeds_tailscale_and_cloudflare", func(t *testing.T) {
		tailscaleProviderFactory = func(string, string) TunnelProvider {
			return NewMockTunnelProvider("tailscale_funnel", "https://mybox.tail99.ts.net")
		}
		cloudflareTunnelFactory = func(string) TunnelProvider {
			return NewMockTunnelProvider("cloudflare_quick", "https://cf-backup.trycloudflare.com")
		}

		res := setupShareNetworking(
			context.Background(),
			49821,
			"https",
			true,
			NCShareNetworkConfig{TunnelProvider: "both"},
			nil,
			nil,
			3*time.Second,
		)
		defer res.tunnelMgr.Stop()

		var sawTS, sawCF bool
		for _, ep := range res.endpoints {
			if ep == "https://mybox.tail99.ts.net" {
				sawTS = true
			}
			if ep == "https://cf-backup.trycloudflare.com" {
				sawCF = true
			}
		}
		if !sawTS || !sawCF {
			t.Fatalf("expected both Tailscale and Cloudflare URLs in endpoints, got: %v", res.endpoints)
		}
	})

	t.Run("auto_falls_back_when_tailscale_fails", func(t *testing.T) {
		failTS := NewMockTunnelProvider("tailscale_funnel", "")
		failTS.startErr = errors.New("funnel disabled")
		tailscaleProviderFactory = func(string, string) TunnelProvider {
			return failTS
		}
		cloudflareTunnelFactory = func(string) TunnelProvider {
			return NewMockTunnelProvider("cloudflare_quick", "https://cf-fallback.trycloudflare.com")
		}

		res := setupShareNetworking(
			context.Background(),
			49821,
			"https",
			true,
			NCShareNetworkConfig{TunnelProvider: "auto"},
			nil,
			nil,
			3*time.Second,
		)
		defer res.tunnelMgr.Stop()

		if res.tunnelURL != "https://cf-fallback.trycloudflare.com" {
			t.Fatalf("expected fallback to Cloudflare URL, got %q (endpoints=%v)", res.tunnelURL, res.endpoints)
		}
	})
}

func TestLoadPersistentShares_RestoresSavedPortAndPreservesFunnelOnClose(t *testing.T) {
	origTSFactory := tailscaleProviderFactory
	origTSStatus := tailscaleStatusQueryFunc
	defer func() {
		tailscaleProviderFactory = origTSFactory
		tailscaleStatusQueryFunc = origTSStatus
	}()

	stopCalls := 0
	mockStatusFn := func(context.Context) NCShareTailscaleStatus {
		return NCShareTailscaleStatus{
			Installed:   true,
			Managed:     true,
			LoggedIn:    true,
			SelfDNSName: "persist.tail1234.ts.net",
		}
	}

	tailscaleProviderFactory = func(scheme, authKey string) TunnelProvider {
		p := NewTailscaleFunnelProvider(scheme, authKey)
		p.statusFunc = mockStatusFn
		p.startFunnelFunc = func(context.Context, int) (string, error) {
			return "https://persist.tail1234.ts.net", nil
		}
		p.stopFunnelFunc = func() error {
			stopCalls++
			return nil
		}
		return p
	}
	tailscaleStatusQueryFunc = mockStatusFn

	storageFile := filepath.Join(t.TempDir(), "nc_shares.json")
	shareDir := t.TempDir()

	mgr1 := NewNCShareHostManager()
	mgr1.SetStoragePath(storageFile)
	mgr1.SetNetworkConfig(NCShareNetworkConfig{FixedPort: 0, TunnelProvider: "tailscale"})
	if err := mgr1.StartServer("127.0.0.1:0"); err != nil {
		t.Fatalf("mgr1.StartServer failed: %v", err)
	}
	port1 := mgr1.Port()

	info, err := mgr1.CreateShare(NCShareCreateRequest{
		LocalPath:    shareDir,
		Name:         "PersistTS",
		Permission:   NCSharePermRO,
		EnableTunnel: true,
		Persistent:   true,
	})
	if err != nil {
		t.Fatalf("mgr1.CreateShare failed: %v", err)
	}
	if info.TunnelURL != "https://persist.tail1234.ts.net" {
		t.Fatalf("expected Funnel URL, got %q (magnet=%s)", info.TunnelURL, info.MagnetURI)
	}
	if parsed, _, perr := ParseMagnetURI(info.MagnetURI); perr != nil || parsed == nil || len(parsed.Endpoints) == 0 || parsed.Endpoints[0] != "https://persist.tail1234.ts.net" {
		t.Fatalf("expected Funnel URL as primary magnet endpoint, got parsed=%+v err=%v", parsed, perr)
	}

	// Closing host manager with persistent share preserves Funnel listener state
	if err := mgr1.Close(); err != nil {
		t.Fatalf("mgr1.Close failed: %v", err)
	}
	if stopCalls != 0 {
		t.Fatalf("expected Close() to preserve persistent Funnel (stopCalls=%d)", stopCalls)
	}

	// Reload on a new host manager with FixedPort: 0 -> restores saved port1!
	mgr2 := NewNCShareHostManager()
	mgr2.SetStoragePath(storageFile)
	mgr2.SetNetworkConfig(NCShareNetworkConfig{FixedPort: 0, TunnelProvider: "tailscale"})
	loaded, err := mgr2.LoadPersistentShares()
	if err != nil {
		t.Fatalf("mgr2.LoadPersistentShares failed: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("expected 1 loaded share, got %d", len(loaded))
	}
	if mgr2.Port() != port1 {
		t.Fatalf("mgr2 restored port = %d, want saved port %d", mgr2.Port(), port1)
	}

	// Explicit StopShare MUST stop the Funnel listener!
	if err := mgr2.StopShare(loaded[0].ShareID); err != nil {
		t.Fatalf("mgr2.StopShare failed: %v", err)
	}
	_ = mgr2.Close()

	if stopCalls == 0 {
		t.Fatalf("expected StopShare() to stop Funnel listener (stopCalls=0)")
	}
}

func TestHasSavedTsnetState_IgnoresEmptyJSON(t *testing.T) {
	tmpAppDir := t.TempDir()
	restoreAppdir := appdir.Override(tmpAppDir)
	defer restoreAppdir()
	_ = CloseEmbeddedTailscale()

	if err := os.MkdirAll(tsnetStateDir(), 0o700); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}

	cases := []struct {
		name    string
		content string
		want    bool
	}{
		{name: "empty_json_object", content: `{}`, want: false},
		{name: "whitespace_only", content: "  \n", want: false},
		{name: "unrelated_json", content: `{"state":"dummy"}`, want: false},
		{name: "with_current_profile", content: `{"_current-profile":"prof1"}`, want: true},
		{name: "with_machinekey", content: `{"_machinekey":"mkey1"}`, want: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(tsnetStateFilePath(), []byte(tc.content), 0o600); err != nil {
				t.Fatalf("WriteFile failed: %v", err)
			}
			if got := hasSavedTsnetState(); got != tc.want {
				t.Fatalf("hasSavedTsnetState(%q) = %v, want %v", tc.content, got, tc.want)
			}
		})
	}
}

func TestDialNCShareEndpoint_RoutesTailscaleIPViaEmbeddedTsnet(t *testing.T) {
	origCanDial := canDialEmbeddedTailscaleFunc
	origTSDial := embeddedTailscaleDialFunc
	origOSDial := osDialContextFunc
	defer func() {
		canDialEmbeddedTailscaleFunc = origCanDial
		embeddedTailscaleDialFunc = origTSDial
		osDialContextFunc = origOSDial
	}()

	var lastRoute string
	var tsErr, osErr error
	tsDialCount := 0
	osDialCount := 0

	embeddedTailscaleDialFunc = func(_ context.Context, _ string, addr string) (net.Conn, error) {
		tsDialCount++
		lastRoute = "tsnet:" + addr
		if tsErr != nil {
			return nil, tsErr
		}
		c1, c2 := net.Pipe()
		_ = c2.Close()
		return c1, nil
	}
	osDialContextFunc = func(_ context.Context, _ string, addr string) (net.Conn, error) {
		osDialCount++
		lastRoute = "os:" + addr
		if osErr != nil {
			return nil, osErr
		}
		c1, c2 := net.Pipe()
		_ = c2.Close()
		return c1, nil
	}

	canDialEmbeddedTailscaleFunc = func() bool { return true }

	conn, err := dialNCShareEndpoint(context.Background(), "tcp", "100.101.102.103:48921")
	if err != nil {
		t.Fatalf("dial 100.x failed: %v", err)
	}
	_ = conn.Close()
	if lastRoute != "tsnet:100.101.102.103:48921" || tsDialCount != 1 || osDialCount != 0 {
		t.Fatalf("expected Tailscale IP to route via tsnet, got route=%s ts=%d os=%d", lastRoute, tsDialCount, osDialCount)
	}

	conn, err = dialNCShareEndpoint(context.Background(), "tcp", "ncommander-desktop.tailnet-demo.ts.net:443")
	if err != nil {
		t.Fatalf("dial .ts.net failed: %v", err)
	}
	_ = conn.Close()
	if lastRoute != "tsnet:ncommander-desktop.tailnet-demo.ts.net:443" || tsDialCount != 2 || osDialCount != 0 {
		t.Fatalf("expected .ts.net host to route via tsnet, got route=%s ts=%d os=%d", lastRoute, tsDialCount, osDialCount)
	}

	conn, err = dialNCShareEndpoint(context.Background(), "tcp", "192.168.2.6:48921")
	if err != nil {
		t.Fatalf("dial LAN IP failed: %v", err)
	}
	_ = conn.Close()
	if lastRoute != "os:192.168.2.6:48921" || osDialCount != 1 {
		t.Fatalf("expected LAN IP to route via OS dialer, got route=%s ts=%d os=%d", lastRoute, tsDialCount, osDialCount)
	}

	// Fallback to OS dialer when tsnet dial returns error (e.g. system Tailscale or public Funnel)
	tsErr = errors.New("tsnet dial failed")
	conn, err = dialNCShareEndpoint(context.Background(), "tcp", "100.101.102.103:48921")
	if err != nil {
		t.Fatalf("fallback dial failed: %v", err)
	}
	_ = conn.Close()
	if lastRoute != "os:100.101.102.103:48921" || osDialCount != 2 {
		t.Fatalf("expected fallback to OS dialer on tsnet error, got route=%s os=%d", lastRoute, osDialCount)
	}

	// When both tsnet and OS dial fail, error preserves the tsnet failure cause transparently
	osErr = errors.New("os dial timeout")
	_, err = dialNCShareEndpoint(context.Background(), "tcp", "100.101.102.103:48921")
	if err == nil || !strings.Contains(err.Error(), "tsnet dial failed") || !strings.Contains(err.Error(), "os dial timeout") {
		t.Fatalf("expected combined transparent error containing both tsnet and os failures, got: %v", err)
	}
	osErr = nil

	// When embedded tsnet has no saved session, go directly to OS dialer
	tsErr = nil
	canDialEmbeddedTailscaleFunc = func() bool { return false }
	conn, err = dialNCShareEndpoint(context.Background(), "tcp", "100.101.102.103:48921")
	if err != nil {
		t.Fatalf("non-tsnet dial failed: %v", err)
	}
	_ = conn.Close()
	if lastRoute != "os:100.101.102.103:48921" || tsDialCount != 4 || osDialCount != 4 {
		t.Fatalf("expected direct OS dialer when tsnet disabled, got route=%s ts=%d os=%d", lastRoute, tsDialCount, osDialCount)
	}
}

func TestVerifyNCSharePeerCertificates_WithIntermediateCA(t *testing.T) {
	now := time.Now()
	newKey := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("GenerateKey failed: %v", err)
		}
		return k
	}

	rootKey := newKey()
	rootTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test Root CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatalf("create root cert failed: %v", err)
	}
	rootCert, _ := x509.ParseCertificate(rootDER)

	interKey := newKey()
	interTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: "Test Intermediate CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	interDER, err := x509.CreateCertificate(rand.Reader, interTmpl, rootCert, &interKey.PublicKey, rootKey)
	if err != nil {
		t.Fatalf("create intermediate cert failed: %v", err)
	}
	interCert, _ := x509.ParseCertificate(interDER)

	leafKey := newKey()
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(3),
		Subject:      pkix.Name{CommonName: "node.tailnet-demo.ts.net"},
		DNSNames:     []string{"node.tailnet-demo.ts.net"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, interCert, &leafKey.PublicKey, interKey)
	if err != nil {
		t.Fatalf("create leaf cert failed: %v", err)
	}

	roots := x509.NewCertPool()
	roots.AddCert(rootCert)

	// Full chain [leaf, intermediate] succeeds against trusted root even when pinnedFingerprint differs
	if err := verifyNCSharePeerCertificatesWithRoots([][]byte{leafDER, interDER}, "SHA256:other-host-pin", roots); err != nil {
		t.Fatalf("expected intermediate chain verification to pass, got: %v", err)
	}

	// Missing intermediate [leaf] fails verification
	if err := verifyNCSharePeerCertificatesWithRoots([][]byte{leafDER}, "SHA256:other-host-pin", roots); err == nil {
		t.Fatal("expected verification without intermediate CA to fail")
	}

	// Empty pin also verifies clean error behavior
	if err := verifyNCSharePeerCertificatesWithRoots([][]byte{leafDER}, "", roots); err == nil {
		t.Fatal("expected verification without intermediate CA to fail when pinnedFingerprint empty")
	}
}

func TestTailscaleFunnelProvider_FallsBackToTailnetP2PWhenFunnelFails(t *testing.T) {
	p := NewTailscaleFunnelProvider("http", "")
	st := NCShareTailscaleStatus{
		Installed:    true,
		Managed:      true,
		LoggedIn:     true,
		TailscaleIPs: []string{"100.101.102.103"},
		SelfDNSName:  "ncommander-node.tailnet-demo.ts.net",
	}

	u, err := p.serveTailscaleListenerOrFallback(
		48921,
		"http",
		st,
		nil,
		func() (net.Listener, error) { return nil, errors.New("funnel ACL disabled") },
		func() (net.Listener, error) { return nil, errors.New("HTTPS certs disabled") },
	)
	if err != nil {
		t.Fatalf("expected fallback to Tailnet P2P IP, got err=%v", err)
	}
	if u != "http://100.101.102.103:48921" {
		t.Fatalf("got %q, want http://100.101.102.103:48921", u)
	}
}

func TestDialNCShareEndpoint_TsNetPublicDNSFallback(t *testing.T) {
	origCanDial := canDialEmbeddedTailscaleFunc
	origOSDial := osDialContextFunc
	origPublicDNS := publicDNSLookupFunc
	defer func() {
		canDialEmbeddedTailscaleFunc = origCanDial
		osDialContextFunc = origOSDial
		publicDNSLookupFunc = origPublicDNS
	}()

	canDialEmbeddedTailscaleFunc = func() bool { return false }

	var dialed []string
	var lookupHosts []string
	osDialContextFunc = func(_ context.Context, _ string, addr string) (net.Conn, error) {
		dialed = append(dialed, addr)
		if addr == "node.tailnet-demo.ts.net:443" || addr == "example.com:443" {
			return nil, &net.DNSError{
				Err:        "no such host",
				Name:       strings.Split(addr, ":")[0],
				IsNotFound: true,
			}
		}
		c1, c2 := net.Pipe()
		_ = c2.Close()
		return c1, nil
	}
	publicDNSLookupFunc = func(_ context.Context, host string) ([]string, error) {
		lookupHosts = append(lookupHosts, host)
		return []string{"198.51.100.42"}, nil
	}

	conn, err := dialNCShareEndpoint(context.Background(), "tcp", "node.tailnet-demo.ts.net:443")
	if err != nil {
		t.Fatalf("expected public DNS fallback to succeed for .ts.net host, got err=%v", err)
	}
	_ = conn.Close()
	if len(lookupHosts) != 1 || lookupHosts[0] != "node.tailnet-demo.ts.net" {
		t.Fatalf("expected publicDNSLookupFunc called for node.tailnet-demo.ts.net, got %v", lookupHosts)
	}
	if len(dialed) != 2 || dialed[0] != "node.tailnet-demo.ts.net:443" || dialed[1] != "198.51.100.42:443" {
		t.Fatalf("unexpected dial sequence: %v", dialed)
	}

	// Non-.ts.net domains must NOT trigger public DNS fallback on DNS failure
	_, err = dialNCShareEndpoint(context.Background(), "tcp", "example.com:443")
	if err == nil {
		t.Fatal("expected example.com DNS failure not to trigger public DNS fallback")
	}
	if len(lookupHosts) != 1 {
		t.Fatalf("expected publicDNSLookupFunc NOT called for example.com, lookupHosts=%v", lookupHosts)
	}
}

func TestCreateAndReloadShare_PreservesHostNameInMagnet(t *testing.T) {
	storageFile := filepath.Join(t.TempDir(), "nc_shares.json")
	customDir := t.TempDir()
	defaultDir := t.TempDir()

	mgr := NewNCShareHostManager()
	mgr.SetStoragePath(storageFile)
	mgr.SetNetworkConfig(NCShareNetworkConfig{FixedPort: 0})
	if err := mgr.StartServer("127.0.0.1:0"); err != nil {
		t.Fatalf("StartServer failed: %v", err)
	}

	// 1. Custom HostName is embedded into magnet payload and preserved across LoadPersistentShares
	infoCustom, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    customDir,
		Name:         "Belgeler",
		HostName:     "Ofis-Sunucu",
		Permission:   NCSharePermRO,
		EnableTunnel: false,
		Persistent:   true,
	})
	if err != nil {
		t.Fatalf("CreateShare custom failed: %v", err)
	}
	if infoCustom.HostName != "Ofis-Sunucu" {
		t.Fatalf("infoCustom.HostName = %q, want Ofis-Sunucu", infoCustom.HostName)
	}
	parsedCustom, _, err := ParseMagnetURI(infoCustom.MagnetURI)
	if err != nil {
		t.Fatalf("ParseMagnetURI custom failed: %v", err)
	}
	if parsedCustom.HostName != "Ofis-Sunucu" {
		t.Fatalf("parsedCustom.HostName = %q, want Ofis-Sunucu", parsedCustom.HostName)
	}

	// 2. Omitting HostName defaults to os.Hostname()
	expectedHost, _ := os.Hostname()
	infoDef, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    defaultDir,
		Name:         "Genel",
		Permission:   NCSharePermRO,
		EnableTunnel: false,
		Persistent:   false,
	})
	if err != nil {
		t.Fatalf("CreateShare default failed: %v", err)
	}
	if infoDef.HostName != strings.TrimSpace(expectedHost) {
		t.Fatalf("infoDef.HostName = %q, want %q", infoDef.HostName, strings.TrimSpace(expectedHost))
	}

	_ = mgr.Close()

	// 3. Reload persistent share into new manager and confirm custom HostName persists
	mgr2 := NewNCShareHostManager()
	mgr2.SetStoragePath(storageFile)
	mgr2.SetNetworkConfig(NCShareNetworkConfig{FixedPort: 0})
	loaded, err := mgr2.LoadPersistentShares()
	if err != nil {
		t.Fatalf("LoadPersistentShares failed: %v", err)
	}
	defer mgr2.Close()
	if len(loaded) != 1 {
		t.Fatalf("expected 1 loaded persistent share, got %d", len(loaded))
	}
	if loaded[0].HostName != "Ofis-Sunucu" {
		t.Fatalf("reloaded HostName = %q, want Ofis-Sunucu", loaded[0].HostName)
	}
	parsedReloaded, _, err := ParseMagnetURI(loaded[0].MagnetURI)
	if err != nil || parsedReloaded.HostName != "Ofis-Sunucu" {
		t.Fatalf("reloaded MagnetURI HostName = %v (err=%v), want Ofis-Sunucu", parsedReloaded, err)
	}
}

func TestTailscaleFunnelProvider_SharesSingle443ListenerAcrossMultipleShares(t *testing.T) {
	resetSharedTsnetFunnel()
	t.Cleanup(resetSharedTsnetFunnel)

	st := NCShareTailscaleStatus{
		Installed:       true,
		Managed:         true,
		LoggedIn:        true,
		TailscaleIPs:    []string{"100.101.102.104"},
		SelfDNSName:     "ncommander-laptop.tailnet-demo.ts.net",
		FunnelAvailable: true,
	}

	var listenCount atomic.Int32
	var activeLn net.Listener
	listenFunnel := func() (net.Listener, error) {
		if listenCount.Add(1) > 1 {
			return nil, errors.New("address already in use (:443)")
		}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		activeLn = ln
		return ln, nil
	}
	listenTLS := func() (net.Listener, error) {
		return nil, errors.New("should not fall back to private TLS")
	}

	// Share 1 (e.g., existing Magnet share) binds :443 Funnel
	p1 := NewTailscaleFunnelProvider("http", "")
	u1, err := p1.serveTailscaleListenerOrFallback(49821, "http", st, nil, listenFunnel, listenTLS)
	if err != nil {
		t.Fatalf("provider #1 failed: %v", err)
	}
	if u1 != "https://ncommander-laptop.tailnet-demo.ts.net" {
		t.Fatalf("provider #1 url = %q, want https://ncommander-laptop.tailnet-demo.ts.net", u1)
	}

	// Share 2 (e.g., Web Link on the same host/port) reuses the shared :443 Funnel instead of failing to 100.x.x.x
	p2 := NewTailscaleFunnelProvider("http", "").WithRequirePublic(true)
	u2, err := p2.serveTailscaleListenerOrFallback(49821, "http", st, nil, listenFunnel, listenTLS)
	if err != nil {
		t.Fatalf("provider #2 failed: %v", err)
	}
	if u2 != "https://ncommander-laptop.tailnet-demo.ts.net" {
		t.Fatalf("provider #2 url = %q, want https://ncommander-laptop.tailnet-demo.ts.net", u2)
	}
	if got := listenCount.Load(); got != 1 {
		t.Fatalf("expected :443 listenFunnel to be called exactly once, got %d", got)
	}

	// Stopping provider #1 keeps the shared listener open while provider #2 still holds a ref
	if err := p1.Stop(); err != nil {
		t.Fatalf("p1.Stop failed: %v", err)
	}
	// Idempotent second Stop on p1 must NOT double-decrement refs
	if err := p1.Stop(); err != nil {
		t.Fatalf("p1.Stop second call failed: %v", err)
	}
	tsnetFunnelMu.Lock()
	stillActive := activeSharedFunnel != nil && activeSharedFunnel.refs == 1
	tsnetFunnelMu.Unlock()
	if !stillActive {
		t.Fatalf("expected shared funnel to remain active with refs=1 after stopping p1")
	}

	// Stopping provider #2 drops refs to 0 and closes the underlying listener
	if err := p2.Stop(); err != nil {
		t.Fatalf("p2.Stop failed: %v", err)
	}
	tsnetFunnelMu.Lock()
	cleared := activeSharedFunnel == nil
	tsnetFunnelMu.Unlock()
	if !cleared {
		t.Fatalf("expected activeSharedFunnel to be nil after stopping all providers")
	}
	if activeLn != nil {
		if _, err := activeLn.Accept(); err == nil {
			t.Fatalf("expected underlying listener to be closed after last ref released")
		}
	}
}

func TestTailscaleFunnelProvider_RequirePublicRejectsPrivateIPFallback(t *testing.T) {
	resetSharedTsnetFunnel()
	t.Cleanup(resetSharedTsnetFunnel)

	p := NewTailscaleFunnelProvider("http", "").WithRequirePublic(true)
	st := NCShareTailscaleStatus{
		Installed:    true,
		Managed:      true,
		LoggedIn:     true,
		TailscaleIPs: []string{"100.101.102.104"},
		SelfDNSName:  "ncommander-laptop.tailnet-demo.ts.net",
	}

	u, err := p.serveTailscaleListenerOrFallback(
		49821,
		"http",
		st,
		nil,
		func() (net.Listener, error) { return nil, errors.New("funnel ACL disabled") },
		func() (net.Listener, error) { return nil, errors.New("private TLS only") },
	)
	if err == nil {
		t.Fatalf("expected error when requirePublic=true and Funnel fails, got url=%q", u)
	}
	if strings.Contains(u, "100.101.102.104") {
		t.Fatalf("requirePublic=true must never return private Tailnet IP, got %q", u)
	}
}

type hangProv struct{ *MockTunnelProvider }

func (h hangProv) Start(ctx context.Context, _ int) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}

func TestAuditTunnelLost(t *testing.T) {
	lost := 0
	for i := 0; i < 20; i++ {
		fail := NewMockTunnelProvider("ts", "")
		fail.startErr = io.EOF
		m := NewTunnelManager(4000, "https")
		m.AddProvider(NewPriorityFallbackProvider("https", fail, NewMockTunnelProvider("cf", "https://ok.example"), hangProv{NewMockTunnelProvider("ssh", "")}))
		ctx, c := context.WithTimeout(context.Background(), 200*time.Millisecond)
		_, _ = m.Start(ctx)
		if len(m.GetTunnelURLs()) == 0 {
			lost++
		}
		c()
		m.Stop()
	}
	if lost > 0 {
		t.Fatalf("working fallback URL lost in %d/20 runs because another fallback hung", lost)
	}
}

// scriptedTunnelProvider is a mock whose Start behaviour is supplied by the test.
type scriptedTunnelProvider struct {
	name    string
	start   func(ctx context.Context) (string, error)
	running atomic.Bool
	entered chan struct{} // receives once per Start call
	exited  chan struct{} // receives once per Start return
}

func newScriptedTunnelProvider(name string, start func(ctx context.Context) (string, error)) *scriptedTunnelProvider {
	return &scriptedTunnelProvider{name: name, start: start, entered: make(chan struct{}, 8), exited: make(chan struct{}, 8)}
}

func (s *scriptedTunnelProvider) Name() string      { return s.name }
func (s *scriptedTunnelProvider) IsAvailable() bool { return true }
func (s *scriptedTunnelProvider) IsRunning() bool   { return s.running.Load() }
func (s *scriptedTunnelProvider) Stop() error       { s.running.Store(false); return nil }
func (s *scriptedTunnelProvider) Start(ctx context.Context, _ int) (string, error) {
	s.entered <- struct{}{}
	defer func() { s.exited <- struct{}{} }()
	u, err := s.start(ctx)
	if err == nil {
		s.running.Store(true)
	}
	return u, err
}

func hangUntilCancelled(ctx context.Context) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}

func awaitSignal(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func failingPrimary() *scriptedTunnelProvider {
	return newScriptedTunnelProvider("ts", func(context.Context) (string, error) {
		return "", errors.New("funnel disabled")
	})
}

// answerAfter returns a winner that replies only once loser is inside its Start.
func answerAfter(loser *scriptedTunnelProvider) *scriptedTunnelProvider {
	return newScriptedTunnelProvider("cf", func(context.Context) (string, error) {
		<-loser.entered
		return "https://ok.example", nil
	})
}

func TestTunnelFallbackReturnsFirstURLWhileOtherHangs(t *testing.T) {
	ssh := newScriptedTunnelProvider("ssh", hangUntilCancelled)
	cf := answerAfter(ssh)
	p := NewPriorityFallbackProvider("https", failingPrimary(), cf, ssh)
	defer p.Stop()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	started := time.Now()
	u, err := p.Start(ctx, 4000)
	if err != nil || u != "https://ok.example" {
		t.Fatalf("Start = %q, %v", u, err)
	}
	if d := time.Since(started); d > time.Second {
		t.Fatalf("ready URL returned after %v", d)
	}
	awaitSignal(t, ssh.exited, "hung loser to be cancelled")
	if !cf.IsRunning() || !p.IsRunning() {
		t.Fatalf("winner must keep running: cf=%v p=%v", cf.IsRunning(), p.IsRunning())
	}
}

func TestTunnelFallbackStopsLateSuccessfulLoser(t *testing.T) {
	release := make(chan struct{})
	late := newScriptedTunnelProvider("late", func(context.Context) (string, error) {
		<-release // ignores ctx
		return "https://late.example", nil
	})
	cf := answerAfter(late)
	p := NewPriorityFallbackProvider("https", failingPrimary(), cf, late)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if u, err := p.Start(ctx, 4000); err != nil || u != "https://ok.example" {
		t.Fatalf("Start = %q, %v", u, err)
	}
	close(release)
	awaitSignal(t, late.exited, "late loser to return")
	deadline := time.Now().Add(2 * time.Second)
	for late.IsRunning() {
		if time.Now().After(deadline) {
			t.Fatal("late successful loser was not stopped")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !cf.IsRunning() {
		t.Fatal("winner was stopped")
	}
	_ = p.Stop()
	if cf.IsRunning() {
		t.Fatal("Stop left the winner running")
	}
}

func TestTunnelFallbackDeadlineWhenNobodyAnswers(t *testing.T) {
	p := NewPriorityFallbackProvider("https", failingPrimary(),
		newScriptedTunnelProvider("cf", hangUntilCancelled),
		newScriptedTunnelProvider("ssh", hangUntilCancelled))
	defer p.Stop()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	u, err := p.Start(ctx, 4000)
	if u != "" || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Start = %q, %v; want deadline error", u, err)
	}
}

func TestTunnelFallbackAllFailNamesCauses(t *testing.T) {
	cfErr, sshErr := errors.New("cf boom"), errors.New("ssh boom")
	tsErr := errors.New("ts boom")
	p := NewPriorityFallbackProvider("https",
		newScriptedTunnelProvider("primary-ts", func(context.Context) (string, error) { return "", tsErr }),
		newScriptedTunnelProvider("cf", func(context.Context) (string, error) { return "", cfErr }),
		newScriptedTunnelProvider("ssh", func(context.Context) (string, error) { return "", sshErr }),
		newScriptedTunnelProvider("blank", func(context.Context) (string, error) { return "  ", nil }))
	defer p.Stop()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	started := time.Now()
	u, err := p.Start(ctx, 4000)
	if u != "" || !errors.Is(err, cfErr) || !errors.Is(err, sshErr) || !strings.Contains(err.Error(), "blank") {
		t.Fatalf("Start = %q, %v; want all causes", u, err)
	}
	if !errors.Is(err, tsErr) || !strings.Contains(err.Error(), "primary-ts") {
		t.Fatalf("error %v does not name the primary and its cause", err)
	}
	if d := time.Since(started); d > time.Second {
		t.Fatalf("all-failed returned after %v", d)
	}
}

func TestTunnelFallbackPrimaryCauseWithoutFallback(t *testing.T) {
	tsErr := errors.New("ts boom")
	p := NewPriorityFallbackProvider("https",
		newScriptedTunnelProvider("primary-ts", func(context.Context) (string, error) { return "", tsErr }))
	defer p.Stop()

	u, err := p.Start(context.Background(), 4000)
	if u != "" || !errors.Is(err, tsErr) || !strings.Contains(err.Error(), "primary-ts") {
		t.Fatalf("Start = %q, %v; want the primary's name and cause", u, err)
	}
}

// hookError runs hook when its text is first read, which Start does after receiving
// the failure and before it looks at the context again.
type hookError struct {
	once sync.Once
	hook func()
}

func (e *hookError) Error() string {
	e.once.Do(e.hook)
	return "ts boom"
}

func TestTunnelFallbackPrimaryCauseKeptWhenContextEnds(t *testing.T) {
	for _, want := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(want.Error(), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			if want == context.DeadlineExceeded {
				ctx, cancel = context.WithTimeout(context.Background(), 200*time.Millisecond)
			}
			defer cancel()
			tsErr := &hookError{hook: func() {
				if want == context.Canceled {
					cancel()
				}
				<-ctx.Done()
			}}
			p := NewPriorityFallbackProvider("https",
				newScriptedTunnelProvider("primary-ts", func(context.Context) (string, error) { return "", tsErr }),
				newScriptedTunnelProvider("cf", hangUntilCancelled))
			defer p.Stop()

			u, err := p.Start(ctx, 4000)
			if u != "" || !errors.Is(err, want) || !errors.Is(err, tsErr) || !strings.Contains(err.Error(), "primary-ts") {
				t.Fatalf("Start = %q, %v; want %v and the primary's cause", u, err, want)
			}
		})
	}
}

func TestTunnelFallbackBlankAddressIsExplained(t *testing.T) {
	blank := newScriptedTunnelProvider("named", func(context.Context) (string, error) { return "", nil })
	p := NewPriorityFallbackProvider("https", failingPrimary(), blank)
	defer p.Stop()

	u, err := p.Start(context.Background(), 4000)
	want := "named: tünel başlatıldı ancak genel adres yapılandırılmamış veya döndürülmedi"
	if u != "" || err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("Start = %q, %v; want %q", u, err, want)
	}
	_ = p.Stop() // waits for the attempt, including its background Stop
	if blank.IsRunning() {
		t.Fatal("provider with a blank address was left running")
	}
}

func TestTunnelFallbackQueuedURLWinsOverEndedContext(t *testing.T) {
	providers := []TunnelProvider{NewMockTunnelProvider("cf", ""), NewMockTunnelProvider("ssh", "")}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ready := tunnelResult{index: 0, url: "https://ok.example"}
	for name, queued := range map[string][]tunnelResult{
		"url_only":            {ready},
		"failure_ahead_of_it": {{index: 1, err: errors.New("ssh boom")}, ready},
	} {
		t.Run(name, func(t *testing.T) {
			// select picks at random between ready cases, hence the repetition.
			for i := 0; i < 200; i++ {
				results := make(chan tunnelResult, len(queued))
				for _, r := range queued {
					results <- r
				}
				winner, u, _ := awaitTunnelURL(ctx, results, 2, providers)
				if winner != 0 || u != "https://ok.example" {
					t.Fatalf("iteration %d: winner=%d url=%q", i, winner, u)
				}
			}
		})
	}
}

func TestTunnelFallbackStopDuringStart(t *testing.T) {
	for _, phase := range []string{"primary", "fallback"} {
		t.Run(phase, func(t *testing.T) {
			release := make(chan struct{})
			// stuck ignores ctx and succeeds after Stop has been requested.
			stuck := newScriptedTunnelProvider("stuck", func(context.Context) (string, error) {
				<-release
				return "https://late.example", nil
			})
			hang := newScriptedTunnelProvider("ssh", hangUntilCancelled)
			var p *PriorityFallbackProvider
			if phase == "primary" {
				p = NewPriorityFallbackProvider("https", stuck, hang)
			} else {
				p = NewPriorityFallbackProvider("https", failingPrimary(), stuck, hang)
			}

			type result struct {
				u   string
				err error
			}
			res := make(chan result, 1)
			go func() {
				u, err := p.Start(context.Background(), 4000)
				res <- result{u, err}
			}()
			awaitSignal(t, stuck.entered, "stuck Start")

			stopped := make(chan struct{})
			go func() {
				_ = p.Stop()
				close(stopped)
			}()
			select {
			case r := <-res:
				if r.u != "" || r.err == nil {
					t.Fatalf("Start = %q, %v; want no URL", r.u, r.err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("Start did not return after Stop")
			}
			close(release)
			awaitSignal(t, stopped, "Stop")
			if len(stuck.exited) != 1 {
				t.Fatal("Stop returned before the stuck provider's Start did")
			}
			if stuck.IsRunning() || hang.IsRunning() || p.IsRunning() {
				t.Fatalf("still running: stuck=%v hang=%v p=%v", stuck.IsRunning(), hang.IsRunning(), p.IsRunning())
			}
		})
	}
}

func TestTunnelFallbackStartAgainAfterStop(t *testing.T) {
	cf := newScriptedTunnelProvider("cf", func(context.Context) (string, error) { return "https://ok.example", nil })
	p := NewPriorityFallbackProvider("https", failingPrimary(), cf, newScriptedTunnelProvider("ssh", hangUntilCancelled))
	defer p.Stop()

	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		u, err := p.Start(ctx, 4000)
		cancel()
		if err != nil || u != "https://ok.example" || !p.IsRunning() {
			t.Fatalf("round %d: Start = %q, %v, running=%v", i, u, err, p.IsRunning())
		}
		if err := p.Stop(); err != nil || cf.IsRunning() || p.IsRunning() {
			t.Fatalf("round %d: Stop err=%v cf=%v p=%v", i, err, cf.IsRunning(), p.IsRunning())
		}
	}
}
