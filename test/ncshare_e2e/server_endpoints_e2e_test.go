//go:build e2e_ncshare

package ncshare_e2e

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/ncommander"
)

func tlsLeafFingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

func insecureTLSClient() *http.Client {
	return &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}
}

func startServerFixedPortWithRetry(t *testing.T, mgr *ncommander.NCShareHostManager, buildCfg func(port int) ncommander.NCShareNetworkConfig) int {
	t.Helper()
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		port := reserveFreeTCPPort(t)
		mgr.SetNetworkConfig(buildCfg(port))
		if err := mgr.StartServer(""); err == nil {
			return port
		} else {
			lastErr = err
		}
	}
	t.Fatalf("StartServer with fixed port failed after 3 attempts: %v", lastErr)
	return 0
}

// =============================================================================
// Feature F8: NCShareNetworkConfig, Fixed Port & Persistent TLS Identity
// =============================================================================

func TestE2E_F8_Tier1_NetworkConfigFixedPortAndTLS(t *testing.T) {
	t.Run("T1-F8-01_SetAndGetNetworkConfig", func(t *testing.T) {
		mgr := newTestHostManager(t, true)
		mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{
			PublicHost:      "  ddns.test \t",
			FixedPort:       9443,
			IncludePublicIP: true,
			EnableUPnP:      true,
			CloudflareToken: "  tok \n",
		})
		got := mgr.GetNetworkConfig()
		if got.PublicHost != "ddns.test" || got.FixedPort != 9443 || !got.IncludePublicIP || !got.EnableUPnP || got.CloudflareToken != "tok" {
			t.Fatalf("unexpected GetNetworkConfig: %+v", got)
		}
	})

	t.Run("T1-F8-02_FixedPortVsEphemeralBind", func(t *testing.T) {
		mgrFixed := newTestHostManager(t, false)
		fixedPort := startServerFixedPortWithRetry(t, mgrFixed, func(p int) ncommander.NCShareNetworkConfig {
			return ncommander.NCShareNetworkConfig{FixedPort: p}
		})
		if mgrFixed.Port() != fixedPort {
			t.Fatalf("fixed Port() = %d, want %d", mgrFixed.Port(), fixedPort)
		}

		mgrEph := newTestHostManager(t, false)
		mgrEph.SetNetworkConfig(ncommander.NCShareNetworkConfig{FixedPort: 0})
		if err := mgrEph.StartServer(""); err != nil {
			t.Fatalf("ephemeral StartServer: %v", err)
		}
		if mgrEph.Port() <= 0 {
			t.Fatalf("expected ephemeral port > 0, got %d", mgrEph.Port())
		}
	})

	t.Run("T1-F8-03_IdleRebindOnFixedPortChange", func(t *testing.T) {
		mgr := newTestHostManager(t, false)
		p1 := startServerFixedPortWithRetry(t, mgr, func(p int) ncommander.NCShareNetworkConfig {
			return ncommander.NCShareNetworkConfig{FixedPort: p}
		})
		if mgr.Port() != p1 {
			t.Fatalf("Port() = %d, want %d", mgr.Port(), p1)
		}

		p2 := startServerFixedPortWithRetry(t, mgr, func(p int) ncommander.NCShareNetworkConfig {
			return ncommander.NCShareNetworkConfig{FixedPort: p}
		})
		if mgr.Port() != p2 || mgr.Port() == 0 {
			t.Fatalf("expected idle rebind to %d, got %d", p2, mgr.Port())
		}
	})

	t.Run("T1-F8-04_PersistentTLSCertAndFingerprintAcrossRestarts", func(t *testing.T) {
		certDir := t.TempDir()
		shareDir := createTempShareDir(t, map[string][]byte{"hello.txt": []byte("world")})

		mgr1 := newTestHostManager(t, true)
		mgr1.SetCertDir(certDir)
		mgr1.SetNetworkConfig(ncommander.NCShareNetworkConfig{IncludePublicIP: false})
		info1, err := mgr1.CreateShare(ncommander.NCShareCreateRequest{
			LocalPath:  shareDir,
			Permission: ncommander.NCSharePermRO,
		})
		if err != nil {
			t.Fatalf("mgr1.CreateShare: %v", err)
		}
		p1, _, err := ncommander.ParseMagnetURI(info1.MagnetURI)
		if err != nil {
			t.Fatalf("ParseMagnetURI 1: %v", err)
		}
		if p1.Fingerprint == "" {
			t.Fatal("expected non-empty TLS fingerprint")
		}
		_ = mgr1.Close()

		certPath := filepath.Join(certDir, "ncshare_cert.pem")
		keyPath := filepath.Join(certDir, "ncshare_key.pem")
		ci, err := os.Stat(certPath)
		if err != nil {
			t.Fatalf("stat cert: %v", err)
		}
		ki, err := os.Stat(keyPath)
		if err != nil {
			t.Fatalf("stat key: %v", err)
		}
		if runtime.GOOS != "windows" {
			if ci.Mode().Perm() != 0o644 {
				t.Fatalf("cert perm = %o, want 0644", ci.Mode().Perm())
			}
			if ki.Mode().Perm() != 0o600 {
				t.Fatalf("key perm = %o, want 0600", ki.Mode().Perm())
			}
		}

		mgr2 := newTestHostManager(t, true)
		mgr2.SetCertDir(certDir)
		mgr2.SetNetworkConfig(ncommander.NCShareNetworkConfig{IncludePublicIP: false})
		info2, err := mgr2.CreateShare(ncommander.NCShareCreateRequest{
			LocalPath:  shareDir,
			Permission: ncommander.NCSharePermRO,
		})
		if err != nil {
			t.Fatalf("mgr2.CreateShare: %v", err)
		}
		p2, _, err := ncommander.ParseMagnetURI(info2.MagnetURI)
		if err != nil {
			t.Fatalf("ParseMagnetURI 2: %v", err)
		}
		if p1.Fingerprint != p2.Fingerprint {
			t.Fatalf("fingerprint drifted across restarts: %s != %s", p1.Fingerprint, p2.Fingerprint)
		}
	})

	t.Run("T1-F8-05_LiveTLSHandshakeMatchesMagnetFingerprint", func(t *testing.T) {
		mgr := newTestHostManager(t, true)
		mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{IncludePublicIP: false})
		shareDir := createTempShareDir(t, map[string][]byte{"a.txt": []byte("ok")})
		info, err := mgr.CreateShare(ncommander.NCShareCreateRequest{
			LocalPath:  shareDir,
			Permission: ncommander.NCSharePermRO,
		})
		if err != nil {
			t.Fatal(err)
		}
		payload, _, err := ncommander.ParseMagnetURI(info.MagnetURI)
		if err != nil {
			t.Fatal(err)
		}

		conn, err := tls.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", mgr.Port()), &tls.Config{InsecureSkipVerify: true})
		if err != nil {
			t.Fatalf("tls.Dial: %v", err)
		}
		defer conn.Close()
		certs := conn.ConnectionState().PeerCertificates
		if len(certs) == 0 {
			t.Fatal("expected peer certificate")
		}
		gotFP := tlsLeafFingerprint(certs[0].Raw)
		if gotFP != payload.Fingerprint {
			t.Fatalf("live TLS fp %s != magnet fp %s", gotFP, payload.Fingerprint)
		}
	})
}

func TestE2E_F8_Tier2_FixedPortAndTLSErrorCases(t *testing.T) {
	t.Run("T2-F8-01_OutOfRangeFixedPortNormalized", func(t *testing.T) {
		mgr := newTestHostManager(t, false)
		for _, badPort := range []int{-10, -1, 65536, 999999} {
			mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{FixedPort: badPort})
			if got := mgr.GetNetworkConfig().FixedPort; got != 0 {
				t.Fatalf("FixedPort %d normalized to %d, want 0", badPort, got)
			}
		}
	})

	t.Run("T2-F8-02_OccupiedPortBindError", func(t *testing.T) {
		ln, err := net.Listen("tcp", "0.0.0.0:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		occupiedPort := ln.Addr().(*net.TCPAddr).Port

		mgr := newTestHostManager(t, false)
		mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{FixedPort: occupiedPort})
		if err := mgr.StartServer(""); err == nil {
			t.Fatalf("expected bind conflict error on occupied port %d", occupiedPort)
		}
		if mgr.Port() != 0 {
			t.Fatalf("expected Port() == 0 after failed bind, got %d", mgr.Port())
		}
	})

	t.Run("T2-F8-03_CorruptAndExpiredPEMRecovery", func(t *testing.T) {
		certDir := t.TempDir()
		certPath := filepath.Join(certDir, "ncshare_cert.pem")
		keyPath := filepath.Join(certDir, "ncshare_key.pem")

		// Case A: corrupt PEM
		if err := os.WriteFile(certPath, []byte("not-a-cert"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(keyPath, []byte("not-a-key"), 0o600); err != nil {
			t.Fatal(err)
		}

		mgr1 := newTestHostManager(t, true)
		mgr1.SetCertDir(certDir)
		if err := mgr1.StartServer(""); err != nil {
			t.Fatalf("StartServer after corrupt PEM: %v", err)
		}
		conn1, err := tls.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", mgr1.Port()), &tls.Config{InsecureSkipVerify: true})
		if err != nil {
			t.Fatalf("tls.Dial after corrupt PEM recovery: %v", err)
		}
		_ = conn1.Close()
		_ = mgr1.Close()

		// Case B: expired X.509 cert
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		tmpl := x509.Certificate{
			SerialNumber: big.NewInt(1),
			Subject:      pkix.Name{CommonName: "expired"},
			NotBefore:    time.Now().Add(-48 * time.Hour),
			NotAfter:     time.Now().Add(-24 * time.Hour),
		}
		der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
		if err != nil {
			t.Fatal(err)
		}
		keyDER, err := x509.MarshalECPrivateKey(priv)
		if err != nil {
			t.Fatal(err)
		}
		expiredFP := tlsLeafFingerprint(der)
		_ = os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
		_ = os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600)

		mgr2 := newTestHostManager(t, true)
		mgr2.SetCertDir(certDir)
		if err := mgr2.StartServer(""); err != nil {
			t.Fatalf("StartServer after expired PEM: %v", err)
		}
		conn2, err := tls.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", mgr2.Port()), &tls.Config{InsecureSkipVerify: true})
		if err != nil {
			t.Fatalf("tls.Dial after expired PEM recovery: %v", err)
		}
		freshFP := tlsLeafFingerprint(conn2.ConnectionState().PeerCertificates[0].Raw)
		_ = conn2.Close()
		if freshFP == expiredFP {
			t.Fatal("expected expired cert to be replaced by a fresh certificate")
		}
	})

	t.Run("T2-F8-04_FixedPortChangeWhileShareActiveDoesNotDisrupt", func(t *testing.T) {
		mgr := newTestHostManager(t, false)
		p1 := startServerFixedPortWithRetry(t, mgr, func(p int) ncommander.NCShareNetworkConfig {
			return ncommander.NCShareNetworkConfig{FixedPort: p, IncludePublicIP: false}
		})
		shareDir := createTempShareDir(t, map[string][]byte{"file.txt": []byte("data")})
		if _, err := mgr.CreateShare(ncommander.NCShareCreateRequest{LocalPath: shareDir, Permission: ncommander.NCSharePermRO}); err != nil {
			t.Fatal(err)
		}

		p2 := reserveFreeTCPPort(t)
		mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{FixedPort: p2, IncludePublicIP: false})
		if mgr.Port() != p1 {
			t.Fatalf("active share port changed prematurely from %d to %d", p1, mgr.Port())
		}

		if err := mgr.StopAllShares(); err != nil {
			t.Fatal(err)
		}
		if err := mgr.StartServer(""); err != nil {
			t.Fatalf("StartServer after StopAllShares: %v", err)
		}
		if mgr.Port() != p2 {
			t.Fatalf("expected new port %d after shares stopped, got %d", p2, mgr.Port())
		}
	})

	t.Run("T2-F8-05_OperationsAfterCloseReturnCanceled", func(t *testing.T) {
		mgr := newTestHostManager(t, false)
		if err := mgr.Close(); err != nil {
			t.Fatal(err)
		}
		if err := mgr.StartServer(""); !errors.Is(err, context.Canceled) {
			t.Fatalf("StartServer after Close: got %v, want context.Canceled", err)
		}
		shareDir := createTempShareDir(t, map[string][]byte{"a.txt": []byte("1")})
		if _, err := mgr.CreateShare(ncommander.NCShareCreateRequest{LocalPath: shareDir, Permission: ncommander.NCSharePermRO}); !errors.Is(err, context.Canceled) {
			t.Fatalf("CreateShare after Close: got %v, want context.Canceled", err)
		}
	})
}

// =============================================================================
// Feature F9: Smart Endpoints Ordering, Lock-Free Network I/O & UPnP Cleanup
// =============================================================================

func TestE2E_F9_Tier1_SmartEndpointsAndLifecycle(t *testing.T) {
	t.Run("T1-F9-01_FiveTierEndpointPrecedence", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		pathDir := t.TempDir()
		writeFakeCloudflaredToDir(t, pathDir, fakeCloudflaredOpts{
			StderrReadyLine: "INF Registered tunnel connection connIndex=0",
		})
		t.Setenv("PATH", pathDir)

		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			return newHTTPResponse(http.StatusOK, "203.0.113.50"), nil
		})

		mgr := newTestHostManager(t, true)
		p := startServerFixedPortWithRetry(t, mgr, func(port int) ncommander.NCShareNetworkConfig {
			return ncommander.NCShareNetworkConfig{
				PublicHost:      "ddns.example.com",
				FixedPort:       port,
				IncludePublicIP: true,
				CloudflareToken: "cf-tok-order",
			}
		})

		shareDir := createTempShareDir(t, map[string][]byte{"doc.txt": []byte("hello")})
		info, err := mgr.CreateShare(ncommander.NCShareCreateRequest{
			LocalPath:    shareDir,
			Permission:   ncommander.NCSharePermRO,
			EnableTunnel: true,
		})
		if err != nil {
			t.Fatalf("CreateShare: %v", err)
		}

		preview, err := ncommander.PreviewMagnetURI(info.MagnetURI)
		if err != nil {
			t.Fatalf("PreviewMagnetURI: %v", err)
		}
		wantTunnel := "https://ddns.example.com"
		wantDDNS := fmt.Sprintf("https://ddns.example.com:%d", p)
		wantWAN := fmt.Sprintf("https://203.0.113.50:%d", p)
		wantLoopback := fmt.Sprintf("https://127.0.0.1:%d", p)

		iTunnel := indexOfString(preview.Endpoints, wantTunnel)
		iDDNS := indexOfString(preview.Endpoints, wantDDNS)
		iWAN := indexOfString(preview.Endpoints, wantWAN)
		iLoop := indexOfString(preview.Endpoints, wantLoopback)
		if iTunnel != 0 || iDDNS <= iTunnel || iWAN <= iDDNS || iLoop <= iWAN {
			t.Fatalf("unexpected 5-tier order: endpoints=%v (indices: tunnel=%d ddns=%d wan=%d loop=%d)",
				preview.Endpoints, iTunnel, iDDNS, iWAN, iLoop)
		}
		if info.TunnelURL != wantTunnel || info.DirectURL != wantDDNS || !info.TunnelActive {
			t.Fatalf("unexpected share URLs: tunnel=%q direct=%q active=%v", info.TunnelURL, info.DirectURL, info.TunnelActive)
		}
	})

	t.Run("T1-F9-02_IncludePublicIPFalseExcludesWANAndSkipsHTTP", func(t *testing.T) {
		var wanHits atomic.Int32
		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			wanHits.Add(1)
			return newHTTPResponse(http.StatusOK, "203.0.113.50"), nil
		})

		mgr := newTestHostManager(t, true)
		mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{
			PublicHost:      "ddns.example.com",
			IncludePublicIP: false,
		})
		shareDir := createTempShareDir(t, map[string][]byte{"x.txt": []byte("1")})
		info, err := mgr.CreateShare(ncommander.NCShareCreateRequest{
			LocalPath:  shareDir,
			Permission: ncommander.NCSharePermRO,
		})
		if err != nil {
			t.Fatal(err)
		}
		if wanHits.Load() != 0 {
			t.Fatalf("expected 0 WAN discovery HTTP hits when IncludePublicIP=false, got %d", wanHits.Load())
		}
		preview, err := ncommander.PreviewMagnetURI(info.MagnetURI)
		if err != nil {
			t.Fatal(err)
		}
		for _, ep := range preview.Endpoints {
			if strings.Contains(ep, "203.0.113.50") {
				t.Fatalf("WAN IP leaked into endpoints: %v", preview.Endpoints)
			}
		}
	})

	t.Run("T1-F9-03_LockFreeNetworkIODoesNotBlockManagerReads", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once

		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			once.Do(func() { close(started) })
			select {
			case <-release:
				return newHTTPResponse(http.StatusOK, "203.0.113.80"), nil
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		})

		mgr := newTestHostManager(t, false)
		mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{IncludePublicIP: true})
		shareDir := createTempShareDir(t, map[string][]byte{"a.txt": []byte("a")})

		doneCreate := make(chan error, 1)
		go func() {
			_, err := mgr.CreateShare(ncommander.NCShareCreateRequest{
				LocalPath:  shareDir,
				Permission: ncommander.NCSharePermRO,
			})
			doneCreate <- err
		}()

		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("CreateShare did not invoke WAN discovery")
		}

		readStart := time.Now()
		_ = mgr.GetShares()
		_ = mgr.GetNetworkConfig()
		_ = mgr.Port()
		readElapsed := time.Since(readStart)
		close(release)

		if err := <-doneCreate; err != nil {
			t.Fatalf("CreateShare failed: %v", err)
		}
		if readElapsed > 80*time.Millisecond {
			t.Fatalf("manager read calls blocked during network I/O (%v > 80ms)", readElapsed)
		}
	})

	t.Run("T1-F9-04_MultiShareStopShareLifecycleWithTunnel", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		pathDir := t.TempDir()
		pidFile := filepath.Join(t.TempDir(), "named.pid")
		writeFakeCloudflaredToDir(t, pathDir, fakeCloudflaredOpts{
			PIDFile:         pidFile,
			StderrReadyLine: "INF Registered tunnel connection",
		})
		t.Setenv("PATH", pathDir)

		mgr := newTestHostManager(t, false)
		mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{
			PublicHost:      "multi.example.com",
			IncludePublicIP: false,
			CloudflareToken: "tok-multi",
		})

		dirA := createTempShareDir(t, map[string][]byte{"a.txt": []byte("A")})
		dirB := createTempShareDir(t, map[string][]byte{"b.txt": []byte("B")})
		infoA, err := mgr.CreateShare(ncommander.NCShareCreateRequest{LocalPath: dirA, Permission: ncommander.NCSharePermRO, EnableTunnel: true})
		if err != nil {
			t.Fatal(err)
		}
		pidA := readPIDFile(t, pidFile)

		infoB, err := mgr.CreateShare(ncommander.NCShareCreateRequest{LocalPath: dirB, Permission: ncommander.NCSharePermRO, EnableTunnel: false})
		if err != nil {
			t.Fatal(err)
		}

		if err := mgr.StopShare(infoA.ShareID); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
		if isProcessAlive(pidA) {
			t.Fatalf("expected share A tunnel pid %d terminated after StopShare", pidA)
		}
		if shares := mgr.GetShares(); len(shares) != 1 || shares[0].ShareID != infoB.ShareID {
			t.Fatalf("expected share B to remain active, got %+v", shares)
		}
	})

	t.Run("T1-F9-05_StopAllSharesAndCloseTerminateAllTunnels", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		pathDir := t.TempDir()
		pidFile := filepath.Join(t.TempDir(), "all.pid")
		writeFakeCloudflaredToDir(t, pathDir, fakeCloudflaredOpts{
			PIDFile:         pidFile,
			StderrReadyLine: "INF Registered tunnel connection",
		})
		t.Setenv("PATH", pathDir)

		mgr := newTestHostManager(t, false)
		mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{
			PublicHost:      "stopall.example.com",
			IncludePublicIP: false,
			CloudflareToken: "tok-stopall",
		})
		dirA := createTempShareDir(t, map[string][]byte{"a.txt": []byte("A")})
		if _, err := mgr.CreateShare(ncommander.NCShareCreateRequest{LocalPath: dirA, Permission: ncommander.NCSharePermRO, EnableTunnel: true}); err != nil {
			t.Fatal(err)
		}
		pid := readPIDFile(t, pidFile)

		if err := mgr.StopAllShares(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
		if isProcessAlive(pid) {
			t.Fatalf("tunnel pid %d survived StopAllShares", pid)
		}
		if len(mgr.GetShares()) != 0 {
			t.Fatalf("expected 0 shares after StopAllShares")
		}
	})
}

func TestE2E_F9_Tier2_EndpointsDeduplicationAndDegradation(t *testing.T) {
	t.Run("T2-F9-01_DDNSPublicHostFormatVariations", func(t *testing.T) {
		cases := []struct {
			rawHost string
			wantSub string
		}{
			{"https://a.ddns.net/", "https://a.ddns.net:"},
			{"b.ddns.net:9443", "https://b.ddns.net:9443"},
			{"c.ddns.net", "https://c.ddns.net:"},
			{"2001:db8::5", "https://[2001:db8::5]:"},
		}
		for _, tc := range cases {
			mgr := newTestHostManager(t, true)
			mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{
				PublicHost:      tc.rawHost,
				IncludePublicIP: false,
			})
			dir := createTempShareDir(t, map[string][]byte{"f.txt": []byte("1")})
			info, err := mgr.CreateShare(ncommander.NCShareCreateRequest{LocalPath: dir, Permission: ncommander.NCSharePermRO})
			if err != nil {
				t.Fatalf("%s: CreateShare: %v", tc.rawHost, err)
			}
			prev, err := ncommander.PreviewMagnetURI(info.MagnetURI)
			if err != nil {
				t.Fatal(err)
			}
			if len(prev.Endpoints) == 0 || !strings.HasPrefix(prev.Endpoints[0], tc.wantSub) {
				t.Fatalf("%s: expected endpoint starting with %q, got %v", tc.rawHost, tc.wantSub, prev.Endpoints)
			}
			if _, perr := url.Parse(prev.Endpoints[0]); perr != nil {
				t.Fatalf("malformed URL %q: %v", prev.Endpoints[0], perr)
			}
		}
	})

	t.Run("T2-F9-02_EndpointDeduplication", func(t *testing.T) {
		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			return newHTTPResponse(http.StatusOK, "203.0.113.50"), nil
		})
		mgr := newTestHostManager(t, true)
		p := startServerFixedPortWithRetry(t, mgr, func(port int) ncommander.NCShareNetworkConfig {
			return ncommander.NCShareNetworkConfig{
				PublicHost:      fmt.Sprintf("203.0.113.50:%d", port),
				FixedPort:       port,
				IncludePublicIP: true,
			}
		})
		dir := createTempShareDir(t, map[string][]byte{"f.txt": []byte("1")})
		info, err := mgr.CreateShare(ncommander.NCShareCreateRequest{LocalPath: dir, Permission: ncommander.NCSharePermRO})
		if err != nil {
			t.Fatal(err)
		}
		prev, err := ncommander.PreviewMagnetURI(info.MagnetURI)
		if err != nil {
			t.Fatal(err)
		}
		target := fmt.Sprintf("https://203.0.113.50:%d", p)
		count := 0
		for _, ep := range prev.Endpoints {
			if ep == target {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("expected deduplicated %q count=1, got %d in %v", target, count, prev.Endpoints)
		}
	})

	t.Run("T2-F9-03_TotalWANAndTunnelFailureDegradesToLoopback", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		pathDir := t.TempDir()
		writeFakeCloudflaredToDir(t, pathDir, fakeCloudflaredOpts{ExitCode: 1})
		t.Setenv("PATH", pathDir)

		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			return newHTTPResponse(http.StatusInternalServerError, "fail"), nil
		})

		mgr := newTestHostManager(t, false)
		mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{
			IncludePublicIP: true,
			CloudflareToken: "failing-tok",
		})
		dir := createTempShareDir(t, map[string][]byte{"f.txt": []byte("1")})
		info, err := mgr.CreateShare(ncommander.NCShareCreateRequest{
			LocalPath:    dir,
			Permission:   ncommander.NCSharePermRO,
			EnableTunnel: true,
		})
		if err != nil {
			t.Fatalf("expected share creation to succeed despite WAN/tunnel failure, got %v", err)
		}
		if info.TunnelURL != "" || info.TunnelActive {
			t.Fatalf("expected empty TunnelURL on failure, got %+v", info)
		}
		prev, err := ncommander.PreviewMagnetURI(info.MagnetURI)
		if err != nil {
			t.Fatal(err)
		}
		wantLoop := fmt.Sprintf("http://127.0.0.1:%d", mgr.Port())
		if !containsString(prev.Endpoints, wantLoop) {
			t.Fatalf("expected loopback fallback %q in %v", wantLoop, prev.Endpoints)
		}
	})

	t.Run("T2-F9-04_NamedTunnelSkipsQuickAndSSHFallback", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		pathDir := t.TempDir()
		writeFakeCloudflaredToDir(t, pathDir, fakeCloudflaredOpts{
			StderrReadyLine: "INF Registered tunnel connection",
		})
		t.Setenv("PATH", pathDir)

		mgr := newTestHostManager(t, true)
		mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{
			PublicHost:      "share.example.com",
			IncludePublicIP: false,
			CloudflareToken: "named-only-tok",
		})
		dir := createTempShareDir(t, map[string][]byte{"f.txt": []byte("1")})
		info, err := mgr.CreateShare(ncommander.NCShareCreateRequest{
			LocalPath:    dir,
			Permission:   ncommander.NCSharePermRO,
			EnableTunnel: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		prev, _ := ncommander.PreviewMagnetURI(info.MagnetURI)
		for _, ep := range prev.Endpoints {
			if strings.Contains(ep, "trycloudflare.com") || strings.Contains(ep, "localhost.run") {
				t.Fatalf("named tunnel mode must not emit quick/SSH URLs: %v", prev.Endpoints)
			}
		}
	})

	t.Run("T2-F9-05_CloseRacingWithInFlightCreateShare", func(t *testing.T) {
		inWAN := make(chan struct{})
		releaseWAN := make(chan struct{})
		var once sync.Once
		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			once.Do(func() { close(inWAN) })
			select {
			case <-releaseWAN:
				return newHTTPResponse(http.StatusOK, "203.0.113.44"), nil
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		})

		mgr := ncommander.NewNCShareHostManager()
		mgr.SetCertDir(t.TempDir())
		mgr.SetStoragePath(filepath.Join(t.TempDir(), "nc_shares.json"))
		mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{IncludePublicIP: true})
		dir := createTempShareDir(t, map[string][]byte{"f.txt": []byte("1")})

		createDone := make(chan error, 1)
		go func() {
			_, err := mgr.CreateShare(ncommander.NCShareCreateRequest{LocalPath: dir, Permission: ncommander.NCSharePermRO})
			createDone <- err
		}()

		<-inWAN
		closeDone := make(chan error, 1)
		go func() {
			closeDone <- mgr.Close()
		}()
		time.Sleep(40 * time.Millisecond)
		close(releaseWAN)

		if err := <-closeDone; err != nil {
			t.Fatalf("Close failed: %v", err)
		}
		if err := <-createDone; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected CreateShare aborted with context.Canceled, got %v", err)
		}
		if len(mgr.GetShares()) != 0 {
			t.Fatalf("expected 0 shares after Close race")
		}
	})
}

// =============================================================================
// Tier 3 Pairwise: T3-01, T3-03, T3-04, T3-05, T3-08, T3-09, T3-10, T3-11
// =============================================================================

func TestE2E_T3_01_ConfigClampingToHostManagerRebind(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	if err := config.SaveConfigToPath(&config.AppConfig{
		NCSharePublicHost:      "  ddns.example  ",
		NCShareFixedPort:       intPtr(70000),
		NCShareCloudflareToken: " tok ",
	}, cfgPath); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.LoadConfigFromPath(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.NCShareFixedPort == nil || *loaded.NCShareFixedPort != 0 || loaded.NCSharePublicHost != "ddns.example" || loaded.NCShareCloudflareToken != "tok" {
		t.Fatalf("unexpected clamped/trimmed config: %+v", loaded)
	}

	mgr := newTestHostManager(t, false)
	p1 := startServerFixedPortWithRetry(t, mgr, func(port int) ncommander.NCShareNetworkConfig {
		return ncommander.NCShareNetworkConfig{
			PublicHost:      loaded.NCSharePublicHost,
			FixedPort:       port,
			IncludePublicIP: loaded.NCShareIncludePublicIPEnabled(),
			CloudflareToken: loaded.NCShareCloudflareToken,
		}
	})
	if mgr.Port() != p1 {
		t.Fatalf("Port() = %d, want %d", mgr.Port(), p1)
	}

	// Idle rebind to P2
	p2 := reserveFreeTCPPort(t)
	mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{FixedPort: p2, IncludePublicIP: false})
	dir := createTempShareDir(t, map[string][]byte{"a.txt": []byte("x")})
	if _, err := mgr.CreateShare(ncommander.NCShareCreateRequest{LocalPath: dir, Permission: ncommander.NCSharePermRO}); err != nil {
		t.Fatal(err)
	}
	if mgr.Port() != p2 {
		t.Fatalf("expected idle rebind on CreateShare to %d, got %d", p2, mgr.Port())
	}

	// Active share protects port
	mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{FixedPort: p1, IncludePublicIP: false})
	if mgr.Port() != p2 {
		t.Fatalf("active share port disrupted: got %d, want %d", mgr.Port(), p2)
	}
}

func TestE2E_T3_03_IncludePublicIPSuppressionVsInclusion(t *testing.T) {
	var hits atomic.Int32
	withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
		hits.Add(1)
		return newHTTPResponse(http.StatusOK, "203.0.113.55"), nil
	})

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	_ = config.SaveConfigToPath(&config.AppConfig{NCShareIncludePublicIP: boolPtr(false)}, cfgPath)
	cfg, _ := config.LoadConfigFromPath(cfgPath)

	mgr := newTestHostManager(t, true)
	mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{IncludePublicIP: cfg.NCShareIncludePublicIPEnabled()})

	dir1 := createTempShareDir(t, map[string][]byte{"1.txt": []byte("1")})
	info1, err := mgr.CreateShare(ncommander.NCShareCreateRequest{LocalPath: dir1, Permission: ncommander.NCSharePermRO})
	if err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 WAN hits when false, got %d", hits.Load())
	}
	p1, _ := ncommander.PreviewMagnetURI(info1.MagnetURI)
	for _, ep := range p1.Endpoints {
		if strings.Contains(ep, "203.0.113.55") {
			t.Fatalf("unexpected WAN IP in %v", p1.Endpoints)
		}
	}

	mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{IncludePublicIP: true})
	dir2 := createTempShareDir(t, map[string][]byte{"2.txt": []byte("2")})
	info2, err := mgr.CreateShare(ncommander.NCShareCreateRequest{LocalPath: dir2, Permission: ncommander.NCSharePermRO})
	if err != nil {
		t.Fatal(err)
	}
	p2, _ := ncommander.PreviewMagnetURI(info2.MagnetURI)
	wantWAN := fmt.Sprintf("https://203.0.113.55:%d", mgr.Port())
	if !containsString(p2.Endpoints, wantWAN) {
		t.Fatalf("expected WAN %q in %v", wantWAN, p2.Endpoints)
	}
}

func TestE2E_T3_04_ParallelPublicIPFilteringIntoHostManager(t *testing.T) {
	withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.Hostname() {
		case "api.ipify.org":
			return newHTTPResponse(http.StatusOK, "192.168.1.10"), nil
		case "ipv4.icanhazip.com":
			return newHTTPResponse(http.StatusOK, "100.64.20.5"), nil
		case "v4.ident.me":
			select {
			case <-time.After(1800 * time.Millisecond):
				return newHTTPResponse(http.StatusOK, "198.51.100.99"), nil
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		case "checkip.amazonaws.com":
			return newHTTPResponse(http.StatusOK, "198.51.100.77\n"), nil
		default:
			return newHTTPResponse(http.StatusNotFound, "no"), nil
		}
	})

	mgr := newTestHostManager(t, true)
	mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{
		PublicHost:      "my.ddns.net",
		IncludePublicIP: true,
	})
	dir := createTempShareDir(t, map[string][]byte{"a.txt": []byte("a")})

	start := time.Now()
	info, err := mgr.CreateShare(ncommander.NCShareCreateRequest{LocalPath: dir, Permission: ncommander.NCSharePermRO})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if elapsed > 1000*time.Millisecond {
		t.Fatalf("expected parallel fast-winner < 1s, took %v", elapsed)
	}

	prev, _ := ncommander.PreviewMagnetURI(info.MagnetURI)
	wantDDNS := fmt.Sprintf("https://my.ddns.net:%d", mgr.Port())
	wantWAN := fmt.Sprintf("https://198.51.100.77:%d", mgr.Port())
	iDDNS := indexOfString(prev.Endpoints, wantDDNS)
	iWAN := indexOfString(prev.Endpoints, wantWAN)
	if iDDNS < 0 || iWAN <= iDDNS {
		t.Fatalf("expected DDNS before WAN in %v", prev.Endpoints)
	}
	for _, ep := range prev.Endpoints {
		if strings.Contains(ep, "192.168.1.10") || strings.Contains(ep, "100.64.20.5") {
			t.Fatalf("rejected private/CGNAT IP appeared in endpoints: %v", prev.Endpoints)
		}
	}
}

func TestE2E_T3_05_NamedTunnelPlusDDNSFiveTierOrdering(t *testing.T) {
	_ = withIsolatedAppDir(t)
	pathDir := t.TempDir()
	argsLog := filepath.Join(t.TempDir(), "named_args.log")
	writeFakeCloudflaredToDir(t, pathDir, fakeCloudflaredOpts{
		ArgsLogFile:     argsLog,
		StderrReadyLine: "INF Registered tunnel connection connIndex=0",
	})
	t.Setenv("PATH", pathDir)

	withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
		return newHTTPResponse(http.StatusOK, "203.0.113.10"), nil
	})

	mgr := newTestHostManager(t, true)
	p1 := startServerFixedPortWithRetry(t, mgr, func(port int) ncommander.NCShareNetworkConfig {
		return ncommander.NCShareNetworkConfig{
			PublicHost:      "files.corp.example",
			FixedPort:       port,
			IncludePublicIP: true,
			CloudflareToken: "cf-tok-xyz",
		}
	})
	dir := createTempShareDir(t, map[string][]byte{"report.pdf": []byte("pdf")})
	info, err := mgr.CreateShare(ncommander.NCShareCreateRequest{
		LocalPath:    dir,
		Permission:   ncommander.NCSharePermRO,
		EnableTunnel: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	argsRaw, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatal(err)
	}
	wantArgs := "tunnel --no-autoupdate --no-tls-verify run --token cf-tok-xyz"
	if strings.Join(strings.Fields(string(argsRaw)), " ") != wantArgs {
		t.Fatalf("named tunnel args = %q, want %q", string(argsRaw), wantArgs)
	}

	prev, _ := ncommander.PreviewMagnetURI(info.MagnetURI)
	if prev.Endpoints[0] != "https://files.corp.example" ||
		prev.Endpoints[1] != fmt.Sprintf("https://files.corp.example:%d", p1) ||
		prev.Endpoints[2] != fmt.Sprintf("https://203.0.113.10:%d", p1) ||
		prev.Endpoints[len(prev.Endpoints)-1] != fmt.Sprintf("https://127.0.0.1:%d", p1) {
		t.Fatalf("unexpected 5-tier endpoint sequence: %v", prev.Endpoints)
	}
}

func TestE2E_T3_08_SSHTunnelProviderWithTLSHostManagerContract(t *testing.T) {
	mgr := newTestHostManager(t, true)
	mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{IncludePublicIP: false})
	payload := bytes.Repeat([]byte("T3-08-DATA-"), 1024)
	dir := createTempShareDir(t, map[string][]byte{"blob.bin": payload})
	info, err := mgr.CreateShare(ncommander.NCShareCreateRequest{
		LocalPath:  dir,
		Permission: ncommander.NCSharePermRO,
	})
	if err != nil {
		t.Fatal(err)
	}

	sshProv := ncommander.NewSSHTunnelProviderWithScheme("https")
	if sshProv.Name() != "ssh_reverse_tunnel" || !sshProv.IsAvailable() {
		t.Fatalf("unexpected SSH provider metadata")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := sshProv.Start(ctx, mgr.Port()); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected immediate context.Canceled on pre-canceled SSH Start, got %v", err)
	}
	if err := sshProv.Stop(); err != nil {
		t.Fatalf("SSH Stop: %v", err)
	}

	// Verify TLS host remains reachable for NCShareFileSource over loopback.
	src, err := ncommander.NewNCShareFileSourceFromMagnet(info.MagnetURI, "", "guest-t308")
	if err != nil {
		t.Fatal(err)
	}
	var dl bytes.Buffer
	if err := src.Download(context.Background(), "blob.bin", &dl, nil); err != nil {
		t.Fatalf("Download: %v", err)
	}
	if sha256Hex(dl.Bytes()) != sha256Hex(payload) {
		t.Fatal("downloaded payload SHA-256 mismatch")
	}
}

func TestE2E_T3_09_PersistentShareReloadWithCertFingerprintPinning(t *testing.T) {
	certDir := t.TempDir()
	storagePath := filepath.Join(t.TempDir(), "nc_shares.json")
	shareDir := createTempShareDir(t, map[string][]byte{"init.txt": []byte("v1")})

	mgr1 := newTestHostManager(t, true)
	mgr1.SetCertDir(certDir)
	mgr1.SetStoragePath(storagePath)
	p1 := startServerFixedPortWithRetry(t, mgr1, func(port int) ncommander.NCShareNetworkConfig {
		return ncommander.NCShareNetworkConfig{FixedPort: port, IncludePublicIP: false}
	})

	info1, err := mgr1.CreateShare(ncommander.NCShareCreateRequest{
		LocalPath:  shareDir,
		Permission: ncommander.NCSharePermRW,
		Persistent: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	src1, err := ncommander.NewNCShareFileSourceFromMagnet(info1.MagnetURI, "", "guest1")
	if err != nil {
		t.Fatal(err)
	}
	if err := src1.SaveContent(context.Background(), "persisted.txt", "survive-restart"); err != nil {
		t.Fatalf("SaveContent: %v", err)
	}
	if err := mgr1.Close(); err != nil {
		t.Fatal(err)
	}

	mgr2 := newTestHostManager(t, true)
	mgr2.SetCertDir(certDir)
	mgr2.SetStoragePath(storagePath)
	mgr2.SetNetworkConfig(ncommander.NCShareNetworkConfig{FixedPort: p1, IncludePublicIP: false})
	loaded, err := mgr2.LoadPersistentShares()
	if err != nil {
		t.Fatalf("LoadPersistentShares: %v", err)
	}
	if len(loaded) != 1 || mgr2.Port() != p1 {
		t.Fatalf("expected 1 persistent share on port %d, got len=%d port=%d", p1, len(loaded), mgr2.Port())
	}

	// Reconnect using pre-restart MagnetURI!
	src2, err := ncommander.NewNCShareFileSourceFromMagnet(info1.MagnetURI, "", "guest2")
	if err != nil {
		t.Fatal(err)
	}
	gotContent, err := src2.GetContent(context.Background(), "persisted.txt")
	if err != nil {
		t.Fatalf("GetContent after restart with original magnet: %v", err)
	}
	if gotContent != "survive-restart" {
		t.Fatalf("got %q, want survive-restart", gotContent)
	}
	_ = mgr2.Close()

	// Negative check: removing cert files causes new cert -> original magnet fails fingerprint pinning.
	_ = os.Remove(filepath.Join(certDir, "ncshare_cert.pem"))
	_ = os.Remove(filepath.Join(certDir, "ncshare_key.pem"))
	mgr3 := newTestHostManager(t, true)
	mgr3.SetCertDir(certDir)
	mgr3.SetStoragePath(storagePath)
	mgr3.SetNetworkConfig(ncommander.NCShareNetworkConfig{FixedPort: p1, IncludePublicIP: false})
	if _, err := mgr3.LoadPersistentShares(); err != nil {
		t.Fatalf("mgr3.LoadPersistentShares: %v", err)
	}
	src3, err := ncommander.NewNCShareFileSourceFromMagnet(info1.MagnetURI, "", "guest3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src3.GetContent(context.Background(), "persisted.txt"); err == nil || !strings.Contains(err.Error(), ncommander.HostKeyMismatchMarker) {
		t.Fatalf("expected TLS fingerprint mismatch (%s), got %v", ncommander.HostKeyMismatchMarker, err)
	}
}

func TestE2E_T3_10_UPnPEnabledMultiShareLifecycleGracefulFallback(t *testing.T) {
	mgr := newTestHostManager(t, false)
	p1 := startServerFixedPortWithRetry(t, mgr, func(port int) ncommander.NCShareNetworkConfig {
		return ncommander.NCShareNetworkConfig{
			FixedPort:       port,
			IncludePublicIP: false,
			EnableUPnP:      true,
		}
	})
	dir1 := createTempShareDir(t, map[string][]byte{"1.txt": []byte("1")})
	dir2 := createTempShareDir(t, map[string][]byte{"2.txt": []byte("2")})

	info1, err := mgr.CreateShare(ncommander.NCShareCreateRequest{LocalPath: dir1, Permission: ncommander.NCSharePermRO})
	if err != nil {
		t.Fatalf("CreateShare 1: %v", err)
	}
	info2, err := mgr.CreateShare(ncommander.NCShareCreateRequest{LocalPath: dir2, Permission: ncommander.NCSharePermRO})
	if err != nil {
		t.Fatalf("CreateShare 2: %v", err)
	}
	if mgr.Port() != p1 {
		t.Fatalf("Port() = %d, want %d", mgr.Port(), p1)
	}

	if err := mgr.StopShare(info1.ShareID); err != nil {
		t.Fatal(err)
	}
	if err := mgr.StopShare(info2.ShareID); err != nil {
		t.Fatal(err)
	}
	if len(mgr.GetShares()) != 0 {
		t.Fatalf("expected 0 shares remaining")
	}
}

func TestE2E_T3_11_LockFreeConcurrencyAndCloseDrain(t *testing.T) {
	inWAN := make(chan struct{})
	releaseWAN := make(chan struct{})
	var once sync.Once

	withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
		once.Do(func() { close(inWAN) })
		select {
		case <-releaseWAN:
			return newHTTPResponse(http.StatusOK, "203.0.113.77"), nil
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	})

	mgr := newTestHostManager(t, false)
	mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{IncludePublicIP: true})
	dir := createTempShareDir(t, map[string][]byte{"a.txt": []byte("a")})

	createDone := make(chan error, 1)
	go func() {
		_, err := mgr.CreateShare(ncommander.NCShareCreateRequest{LocalPath: dir, Permission: ncommander.NCSharePermRO})
		createDone <- err
	}()

	<-inWAN
	readStart := time.Now()
	_ = mgr.GetShares()
	_ = mgr.AnnotateEntries([]ncommander.FileEntry{{Name: "a", FullPath: dir, IsDir: true}})
	if elapsed := time.Since(readStart); elapsed > 60*time.Millisecond {
		close(releaseWAN)
		t.Fatalf("read operations blocked on network I/O (%v)", elapsed)
	}

	closeDone := make(chan error, 1)
	go func() {
		closeDone <- mgr.Close()
	}()
	time.Sleep(40 * time.Millisecond)
	close(releaseWAN)

	if err := <-closeDone; err != nil {
		t.Fatalf("Close error: %v", err)
	}
	if err := <-createDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected CreateShare canceled on Close, got %v", err)
	}
	if _, err := mgr.CreateShare(ncommander.NCShareCreateRequest{LocalPath: dir, Permission: ncommander.NCSharePermRO}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected post-Close CreateShare error, got %v", err)
	}
}

// =============================================================================
// Tier 4 Real-World Scenarios: T4-S1 through T4-S7
// =============================================================================

func TestE2E_T4_S1_HomeNASDDNSFixedPortPersistentRestartAndGuestRoundTrip(t *testing.T) {
	withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
		return newHTTPResponse(http.StatusOK, "203.0.113.61"), nil
	})

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	certDir := t.TempDir()
	storagePath := filepath.Join(t.TempDir(), "nc_shares.json")
	shareDir := createTempShareDir(t, map[string][]byte{"docs/readme.txt": []byte("v1")})

	port := reserveFreeTCPPort(t)
	if err := config.SaveConfigToPath(&config.AppConfig{
		NCSharePublicHost:      "nas.example.net",
		NCShareFixedPort:       intPtr(port),
		NCShareIncludePublicIP: boolPtr(true),
	}, cfgPath); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadConfigFromPath(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	mgr1 := newTestHostManager(t, true)
	mgr1.SetCertDir(certDir)
	mgr1.SetStoragePath(storagePath)
	var boundPort int
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			cfg.NCShareFixedPort = intPtr(reserveFreeTCPPort(t))
		}
		mgr1.SetNetworkConfig(ncommander.NCShareNetworkConfig{
			PublicHost:      cfg.NCSharePublicHost,
			FixedPort:       cfg.NCShareFixedPortValue(),
			IncludePublicIP: cfg.NCShareIncludePublicIPEnabled(),
		})
		if err := mgr1.StartServer(""); err == nil {
			boundPort = mgr1.Port()
			break
		}
	}
	if boundPort == 0 {
		t.Fatal("failed to bind fixed port")
	}

	info, err := mgr1.CreateShare(ncommander.NCShareCreateRequest{
		LocalPath:  shareDir,
		Permission: ncommander.NCSharePermRW,
		Persistent: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	prev, _ := ncommander.PreviewMagnetURI(info.MagnetURI)
	wantDDNS := fmt.Sprintf("https://nas.example.net:%d", boundPort)
	wantWAN := fmt.Sprintf("https://203.0.113.61:%d", boundPort)
	if prev.Endpoints[0] != wantDDNS || prev.Endpoints[1] != wantWAN {
		t.Fatalf("expected [DDNS, WAN, ...], got %v", prev.Endpoints)
	}

	ctx := context.Background()
	src1, err := ncommander.NewNCShareFileSourceFromMagnet(info.MagnetURI, "", "nas-guest")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := src1.List(ctx, "/")
	if err != nil || len(entries) == 0 {
		t.Fatalf("List(/): entries=%v err=%v", entries, err)
	}
	readme, err := src1.GetContent(ctx, "docs/readme.txt")
	if err != nil || readme != "v1" {
		t.Fatalf("GetContent(docs/readme.txt): %q err=%v", readme, err)
	}

	blob := bytes.Repeat([]byte("NAS-PAYLOAD-"), 20*1024)
	if err := src1.Upload(ctx, bytes.NewReader(blob), "notes.bin", int64(len(blob)), nil, nil); err != nil {
		t.Fatalf("Upload(notes.bin): %v", err)
	}
	if ok, err := src1.Exists(ctx, "notes.bin"); err != nil || !ok {
		t.Fatalf("Exists(notes.bin): ok=%v err=%v", ok, err)
	}
	st, err := src1.Stat(ctx, "notes.bin")
	if err != nil || st.Size != int64(len(blob)) {
		t.Fatalf("Stat(notes.bin): st=%+v err=%v", st, err)
	}
	_ = mgr1.Close()

	// Host restart
	mgr2 := newTestHostManager(t, true)
	mgr2.SetCertDir(certDir)
	mgr2.SetStoragePath(storagePath)
	mgr2.SetNetworkConfig(ncommander.NCShareNetworkConfig{
		PublicHost:      cfg.NCSharePublicHost,
		FixedPort:       boundPort,
		IncludePublicIP: cfg.NCShareIncludePublicIPEnabled(),
	})
	if _, err := mgr2.LoadPersistentShares(); err != nil {
		t.Fatalf("LoadPersistentShares: %v", err)
	}

	src2, err := ncommander.NewNCShareFileSourceFromMagnet(info.MagnetURI, "", "nas-guest-2")
	if err != nil {
		t.Fatal(err)
	}
	var dlBuf bytes.Buffer
	if err := src2.Download(ctx, "notes.bin", &dlBuf, nil); err != nil {
		t.Fatalf("Download after restart: %v", err)
	}
	if sha256Hex(dlBuf.Bytes()) != sha256Hex(blob) {
		t.Fatal("SHA-256 mismatch after host restart")
	}
	if err := src2.Rename(ctx, "notes.bin", "notes-renamed.bin"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if err := src2.Delete(ctx, "notes-renamed.bin"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
}

func TestE2E_T4_S2_PrivacyFirstNamedTunnelDropShareNoWANLeak(t *testing.T) {
	appDir := withIsolatedAppDir(t)
	t.Setenv("PATH", "")
	argsLog := filepath.Join(t.TempDir(), "s2_args.log")
	writeFakeCloudflaredToDir(t, filepath.Join(appDir, "bin"), fakeCloudflaredOpts{
		ArgsLogFile:     argsLog,
		StderrReadyLine: "INF Registered tunnel connection",
	})

	var wanHits atomic.Int32
	withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
		wanHits.Add(1)
		return newHTTPResponse(http.StatusOK, "203.0.113.200"), nil
	})

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	_ = config.SaveConfigToPath(&config.AppConfig{
		NCSharePublicHost:      "drop.myteam.example",
		NCShareIncludePublicIP: boolPtr(false),
		NCShareEnableUPnP:      boolPtr(false),
		NCShareCloudflareToken: "cf-prod-tok",
	}, cfgPath)
	cfg, _ := config.LoadConfigFromPath(cfgPath)

	mgr := newTestHostManager(t, true)
	mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{
		PublicHost:      cfg.NCSharePublicHost,
		FixedPort:       cfg.NCShareFixedPortValue(),
		IncludePublicIP: cfg.NCShareIncludePublicIPEnabled(),
		EnableUPnP:      cfg.NCShareEnableUPnPEnabled(),
		CloudflareToken: cfg.NCShareCloudflareToken,
	})

	shareDir := createTempShareDir(t, map[string][]byte{"welcome.txt": []byte("hello")})
	info, err := mgr.CreateShare(ncommander.NCShareCreateRequest{
		LocalPath:    shareDir,
		Permission:   ncommander.NCSharePermDrop,
		EnableTunnel: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if wanHits.Load() != 0 {
		t.Fatalf("WAN discovery ran despite IncludePublicIP=false (%d hits)", wanHits.Load())
	}
	prev, _ := ncommander.PreviewMagnetURI(info.MagnetURI)
	if !info.TunnelActive || prev.Endpoints[0] != "https://drop.myteam.example" {
		t.Fatalf("expected named tunnel endpoint at index 0, got %+v %v", info, prev.Endpoints)
	}
	for _, ep := range prev.Endpoints {
		if strings.Contains(ep, "203.0.113.200") {
			t.Fatalf("WAN IP leaked into drop share endpoints: %v", prev.Endpoints)
		}
	}

	ctx := context.Background()
	src, err := ncommander.NewNCShareFileSourceFromMagnet(info.MagnetURI, "", "drop-guest")
	if err != nil {
		t.Fatal(err)
	}
	if txt, err := src.GetContent(ctx, "welcome.txt"); err != nil || txt != "hello" {
		t.Fatalf("drop GetContent: %q err=%v", txt, err)
	}
	if err := src.Upload(ctx, strings.NewReader("new upload"), "incoming.txt", 10, nil, nil); err != nil {
		t.Fatalf("drop Upload new: %v", err)
	}
	if err := src.Delete(ctx, "welcome.txt"); !errors.Is(err, ncommander.ErrPermissionDenied) {
		t.Fatalf("drop Delete must be denied, got %v", err)
	}
	if err := src.SaveContent(ctx, "welcome.txt", "overwrite"); !errors.Is(err, ncommander.ErrPermissionDenied) {
		t.Fatalf("drop SaveContent overwrite must be denied, got %v", err)
	}
}

func TestE2E_T4_S3_FirstTimeInstallToQuickTunnelAndStop(t *testing.T) {
	asset := expectedCloudflaredDownloadAsset()
	if asset == "" {
		t.Skip("unsupported platform")
	}
	_ = withIsolatedAppDir(t)
	t.Setenv("PATH", "")

	if caps := ncommander.GetTunnelCapabilities(); caps.CloudflaredAvailable {
		t.Fatal("expected CloudflaredAvailable=false initially")
	}

	pidFile := filepath.Join(t.TempDir(), "s3_quick.pid")
	rawScript := []byte(buildFakeCloudflaredScript(fakeCloudflaredOpts{
		Version:         "cloudflared version 2026.1.0",
		PIDFile:         pidFile,
		StderrReadyLine: "INF +--- https://quick-e2e.trycloudflare.com ---",
	}))
	payload := makeCloudflaredDownloadPayload(t, rawScript)
	withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.Hostname() == "github.com" && strings.HasSuffix(req.URL.Path, "/"+asset) {
			return newBytesHTTPResponse(http.StatusOK, payload), nil
		}
		return newHTTPResponse(http.StatusNotFound, "no"), nil
	})

	installed, err := ncommander.InstallCloudflared(context.Background())
	if err != nil {
		t.Fatalf("InstallCloudflared: %v", err)
	}
	caps := ncommander.GetTunnelCapabilities()
	if !caps.CloudflaredAvailable || caps.CloudflaredPath != installed || caps.CloudflaredVersion != "cloudflared version 2026.1.0" {
		t.Fatalf("unexpected capabilities after install: %+v", caps)
	}

	mgr := newTestHostManager(t, true)
	if err := mgr.StartServer(""); err != nil {
		t.Fatal(err)
	}
	tm := ncommander.NewTunnelManager(mgr.Port(), "https")
	tm.AddProvider(ncommander.NewCloudflareTunnelProviderWithScheme("https"))
	eps, err := tm.Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) == 0 || eps[0] != "https://quick-e2e.trycloudflare.com" {
		t.Fatalf("expected quick tunnel at index 0, got %v", eps)
	}
	pid := readPIDFile(t, pidFile)
	if err := tm.Stop(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if isProcessAlive(pid) {
		t.Fatalf("quick tunnel pid %d leaked after Stop()", pid)
	}
}

func TestE2E_T4_S4_AdversarialGuestSecurityAndLiveKick(t *testing.T) {
	mgr := newTestHostManager(t, true)
	mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{IncludePublicIP: false})

	outsideFile := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("TOP_SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	shareDir := createTempShareDir(t, map[string][]byte{"public.txt": []byte("hello")})
	if runtime.GOOS != "windows" {
		_ = os.Symlink(outsideFile, filepath.Join(shareDir, "escape-link.txt"))
	}

	info, err := mgr.CreateShare(ncommander.NCShareCreateRequest{
		LocalPath:   shareDir,
		Permission:  ncommander.NCSharePermRW,
		PIN:         "7391",
		MaxUploadMB: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	payload, _, err := ncommander.ParseMagnetURI(info.MagnetURI)
	if err != nil {
		t.Fatal(err)
	}
	baseEP := fmt.Sprintf("https://127.0.0.1:%d/api/v1/share/%s", mgr.Port(), payload.ShareID)
	httpCli := insecureTLSClient()

	// 1. Bad bearer token -> 401 UNAUTHORIZED
	reqUnauth, _ := http.NewRequest(http.MethodGet, baseEP+"/files", nil)
	reqUnauth.Header.Set(ncommander.HeaderNCShareAuthorization, "Bearer wrong-token")
	respUnauth, err := httpCli.Do(reqUnauth)
	if err != nil {
		t.Fatal(err)
	}
	_ = respUnauth.Body.Close()
	if respUnauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad token, got %d", respUnauth.StatusCode)
	}

	// 2. 5 bad PINs -> 429 PIN_LOCKED on 5th & 6th even with right PIN (using distinct client header)
	for i := 0; i < 6; i++ {
		reqPin, _ := http.NewRequest(http.MethodGet, baseEP+"/files", nil)
		reqPin.Header.Set(ncommander.HeaderNCShareAuthorization, "Bearer "+payload.Token)
		if i < 5 {
			reqPin.Header.Set(ncommander.HeaderNCSharePIN, "0000")
		} else {
			reqPin.Header.Set(ncommander.HeaderNCSharePIN, "7391")
		}
		resp, err := httpCli.Do(reqPin)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if i < 4 && resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d", i+1, resp.StatusCode)
		}
		if i >= 4 && resp.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("attempt %d: expected 429 PIN_LOCKED, got %d", i+1, resp.StatusCode)
		}
	}

	// Reset rate limiter for a fresh loopback test? Note: PINRateLimiter keys by RemoteAddr IP (127.0.0.1),
	// so verify traversal/upload/kick against a second PIN-free share or distinct share manager!
	// Use a second share with no PIN on a separate HostManager (each HostManager has its own PINRateLimiter).
	mgr2 := newTestHostManager(t, true)
	mgr2.SetNetworkConfig(ncommander.NCShareNetworkConfig{IncludePublicIP: false})
	info2, err := mgr2.CreateShare(ncommander.NCShareCreateRequest{
		LocalPath:   shareDir,
		Permission:  ncommander.NCSharePermRW,
		PIN:         "7391",
		MaxUploadMB: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	p2, _, _ := ncommander.ParseMagnetURI(info2.MagnetURI)
	baseEP2 := fmt.Sprintf("https://127.0.0.1:%d/api/v1/share/%s", mgr2.Port(), p2.ShareID)

	// 3. Valid guest authenticates & checks traversal escapes
	for _, attack := range []string{
		"../../etc/passwd",
		"..%252f..%252fetc%252fpasswd",
		`C:\Windows\win.ini`,
		"file%00.txt",
		"escape-link.txt",
	} {
		if attack == "escape-link.txt" && runtime.GOOS == "windows" {
			continue
		}
		req, _ := http.NewRequest(http.MethodGet, baseEP2+"/download?path="+url.QueryEscape(attack), nil)
		req.Header.Set(ncommander.HeaderNCShareAuthorization, "Bearer "+p2.Token)
		req.Header.Set(ncommander.HeaderNCSharePIN, "7391")
		req.Header.Set(ncommander.HeaderNCShareClientID, "guest-adv")
		resp, err := httpCli.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var errBody ncommander.NCShareErrorResponse
		_ = json.NewDecoder(resp.Body).Decode(&errBody)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden || errBody.Error.Code != ncommander.NCShareErrPathTraversalDetected {
			t.Fatalf("attack %q: expected 403 PATH_TRAVERSAL_DETECTED, got %d (%s)", attack, resp.StatusCode, errBody.Error.Code)
		}
	}

	// 4. MaxUploadMB = 1 -> 1.5 MiB upload rejected with 413 PAYLOAD_TOO_LARGE
	oversize := bytes.Repeat([]byte("Z"), (3*1024*1024)/2)
	reqBig, _ := http.NewRequest(http.MethodPut, baseEP2+"/upload?path=big.bin", bytes.NewReader(oversize))
	reqBig.ContentLength = int64(len(oversize))
	reqBig.Header.Set(ncommander.HeaderNCShareAuthorization, "Bearer "+p2.Token)
	reqBig.Header.Set(ncommander.HeaderNCSharePIN, "7391")
	reqBig.Header.Set(ncommander.HeaderNCShareClientID, "guest-adv")
	respBig, err := httpCli.Do(reqBig)
	if err != nil {
		t.Fatal(err)
	}
	_ = respBig.Body.Close()
	if respBig.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 PAYLOAD_TOO_LARGE, got %d", respBig.StatusCode)
	}

	// 5. Kick active session -> 410 SESSION_REVOKED (ErrSessionRevoked via NCShareFileSource)
	src, err := ncommander.NewNCShareFileSourceFromMagnet(info2.MagnetURI, "7391", "guest-kick")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.List(context.Background(), "/"); err != nil {
		t.Fatalf("initial List: %v", err)
	}
	status, err := mgr2.GetShareStatus(p2.ShareID)
	if err != nil || len(status.Sessions) == 0 {
		t.Fatalf("GetShareStatus: status=%+v err=%v", status, err)
	}
	var targetSessID string
	for _, s := range status.Sessions {
		if s.ClientName == "guest-kick" {
			targetSessID = s.SessionID
			break
		}
	}
	if targetSessID == "" {
		t.Fatalf("guest-kick session not found in %+v", status.Sessions)
	}
	if err := mgr2.KickSession(p2.ShareID, targetSessID); err != nil {
		t.Fatalf("KickSession: %v", err)
	}
	if _, err := src.List(context.Background(), "/"); !errors.Is(err, ncommander.ErrSessionRevoked) {
		t.Fatalf("expected ErrSessionRevoked after kick, got %v", err)
	}
}

func TestE2E_T4_S5_UpgradeMixedSettingsLifecycleAndLivePropagation(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	softLimit := 350
	guard := false
	retries := 4

	initial := &config.AppConfig{
		DailyUploadSoftLimitGB: &softLimit,
		StorageSpaceGuard:      &guard,
		APIMaxRetries:          &retries,
		NCShareIncludePublicIP: boolPtr(false),
		NCSharePublicHost:      "old.host",
	}
	if err := config.SaveConfigToPath(initial, cfgPath); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.LoadConfigFromPath(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.NCShareIncludePublicIPEnabled() {
		t.Fatal("expected IncludePublicIP == false")
	}

	// Partial save omitting pointer fields
	partial := config.AppConfig{NCSharePublicHost: "old.host"}
	config.KeepBackendOnlySettings(&partial, loaded)
	_ = config.SaveConfigToPath(&partial, cfgPath)
	afterPartial, _ := config.LoadConfigFromPath(cfgPath)
	if afterPartial.NCShareIncludePublicIPEnabled() || afterPartial.DailyUploadSoftLimitGB == nil || *afterPartial.DailyUploadSoftLimitGB != 350 {
		t.Fatalf("partial save lost preserved values: %+v", afterPartial)
	}

	// Full UI save clearing 4 fields & enabling IncludePublicIP
	fullClear := config.AppConfig{
		NCSharePublicHost:      "",
		NCShareFixedPort:       intPtr(0),
		NCShareIncludePublicIP: boolPtr(true),
		NCShareEnableUPnP:      boolPtr(false),
		NCShareCloudflareToken: "",
	}
	config.KeepBackendOnlySettings(&fullClear, afterPartial)
	_ = config.SaveConfigToPath(&fullClear, cfgPath)
	finalCfg, _ := config.LoadConfigFromPath(cfgPath)

	mgr := newTestHostManager(t, false)
	mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{
		PublicHost:      finalCfg.NCSharePublicHost,
		FixedPort:       finalCfg.NCShareFixedPortValue(),
		IncludePublicIP: finalCfg.NCShareIncludePublicIPEnabled(),
		EnableUPnP:      finalCfg.NCShareEnableUPnPEnabled(),
		CloudflareToken: finalCfg.NCShareCloudflareToken,
	})
	netCfg := mgr.GetNetworkConfig()
	if netCfg.PublicHost != "" || netCfg.FixedPort != 0 || !netCfg.IncludePublicIP || netCfg.EnableUPnP || netCfg.CloudflareToken != "" {
		t.Fatalf("unexpected HostManager network config: %+v", netCfg)
	}
	if finalCfg.DailyUploadSoftLimitGB == nil || *finalCfg.DailyUploadSoftLimitGB != 350 || finalCfg.StorageSpaceGuard == nil || *finalCfg.StorageSpaceGuard != false {
		t.Fatalf("backend-only settings lost: %+v", finalCfg)
	}
}

func TestE2E_T4_S6_MultiShareConcurrentGuestsRangeResumeAndHotUpdate(t *testing.T) {
	mgr := newTestHostManager(t, true)
	mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{IncludePublicIP: false})

	bigPayload := make([]byte, 2*1024*1024)
	for i := range bigPayload {
		bigPayload[i] = byte(i % 251)
	}
	dirA := createTempShareDir(t, map[string][]byte{"a.txt": []byte("share-a")})
	dirB := createTempShareDir(t, map[string][]byte{"large.bin": bigPayload})

	infoA, err := mgr.CreateShare(ncommander.NCShareCreateRequest{LocalPath: dirA, Permission: ncommander.NCSharePermRO})
	if err != nil {
		t.Fatal(err)
	}
	infoB, err := mgr.CreateShare(ncommander.NCShareCreateRequest{LocalPath: dirB, Permission: ncommander.NCSharePermRW})
	if err != nil {
		t.Fatal(err)
	}
	pB, _, _ := ncommander.ParseMagnetURI(infoB.MagnetURI)

	// Guest 1: HTTP Range resume on Share B; Guest 2: ro check on Share A concurrently
	var wg sync.WaitGroup
	errs := make(chan error, 4)

	wg.Add(1)
	go func() {
		defer wg.Done()
		cli := insecureTLSClient()
		req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("https://127.0.0.1:%d/api/v1/share/%s/download?path=large.bin", mgr.Port(), pB.ShareID), nil)
		req.Header.Set(ncommander.HeaderNCShareAuthorization, "Bearer "+pB.Token)
		req.Header.Set("Range", "bytes=1048576-")
		resp, err := cli.Do(req)
		if err != nil {
			errs <- err
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusPartialContent {
			errs <- fmt.Errorf("expected 206 Partial Content, got %d", resp.StatusCode)
			return
		}
		part, err := io.ReadAll(resp.Body)
		if err != nil {
			errs <- err
			return
		}
		if !bytes.Equal(part, bigPayload[1048576:]) {
			errs <- errors.New("range resume payload mismatch")
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		srcA, err := ncommander.NewNCShareFileSourceFromMagnet(infoA.MagnetURI, "", "guest-a")
		if err != nil {
			errs <- err
			return
		}
		if err := srcA.SaveContent(context.Background(), "blocked.txt", "nope"); !errors.Is(err, ncommander.ErrPermissionDenied) {
			errs <- fmt.Errorf("expected ErrPermissionDenied on ro share, got %v", err)
		}
	}()

	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	// Hot upgrade Share A -> rw + PIN "2468"
	newPIN := "2468"
	if _, err := mgr.UpdateShare(infoA.ShareID, ncommander.NCShareUpdateRequest{
		Permission: ncommander.NCSharePermRW,
		PIN:        &newPIN,
	}); err != nil {
		t.Fatalf("UpdateShare: %v", err)
	}

	srcNoPIN, _ := ncommander.NewNCShareFileSourceFromMagnet(infoA.MagnetURI, "", "guest-no-pin")
	if _, err := srcNoPIN.List(context.Background(), "/"); !errors.Is(err, ncommander.ErrInvalidPIN) {
		t.Fatalf("expected ErrInvalidPIN after hot PIN enable, got %v", err)
	}

	srcWithPIN, _ := ncommander.NewNCShareFileSourceFromMagnet(infoA.MagnetURI, "2468", "guest-with-pin")
	if err := srcWithPIN.SaveContent(context.Background(), "upgraded.txt", "now-rw"); err != nil {
		t.Fatalf("SaveContent after hot upgrade to rw: %v", err)
	}

	if err := mgr.StopShare(infoA.ShareID); err != nil {
		t.Fatal(err)
	}
	if len(mgr.GetShares()) != 1 {
		t.Fatalf("expected Share B still active")
	}
	if err := mgr.StopShare(infoB.ShareID); err != nil {
		t.Fatal(err)
	}
	if len(mgr.GetShares()) != 0 {
		t.Fatalf("expected 0 shares remaining")
	}
}

func TestE2E_T4_S7_ZeroDependencyTunnelOrchestrationFallbackAndStop(t *testing.T) {
	_ = withIsolatedAppDir(t)
	t.Setenv("PATH", "")

	// No cloudflared binary -> CloudflareTunnelProvider unavailable; SSH provider available.
	cfQuick := ncommander.NewCloudflareTunnelProviderWithScheme("https")
	sshProv := ncommander.NewSSHTunnelProviderWithScheme("https")
	if cfQuick.IsAvailable() {
		t.Fatal("expected CloudflareTunnelProvider unavailable when no binary exists")
	}
	if !sshProv.IsAvailable() || sshProv.Name() != "ssh_reverse_tunnel" {
		t.Fatal("expected SSHTunnelProvider available as zero-dependency fallback")
	}

	mgr := newTestHostManager(t, true)
	mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{IncludePublicIP: false})
	payload := bytes.Repeat([]byte("S7-STREAM-"), 51200)
	dir := createTempShareDir(t, map[string][]byte{"stream.bin": payload})
	info, err := mgr.CreateShare(ncommander.NCShareCreateRequest{LocalPath: dir, Permission: ncommander.NCSharePermRO})
	if err != nil {
		t.Fatal(err)
	}

	// Exercise TunnelManager fallback orchestration offline using MockTunnelProvider + unavailable CloudflareTunnelProvider.
	tm := ncommander.NewTunnelManager(mgr.Port(), "https")
	tm.AddProvider(cfQuick)
	tm.AddProvider(ncommander.NewMockTunnelProvider("ssh_reverse_tunnel", "https://e2e-ssh.localhost.run"))

	eps, err := tm.Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(tm.GetTunnelURLs()) != 1 || tm.GetTunnelURLs()[0] != "https://e2e-ssh.localhost.run" {
		t.Fatalf("expected fallback tunnel URL, got %v", tm.GetTunnelURLs())
	}
	if !containsString(eps, fmt.Sprintf("https://127.0.0.1:%d", mgr.Port())) {
		t.Fatalf("expected loopback endpoint in %v", eps)
	}

	// Verify 512 KB TLS transfer against host
	src, err := ncommander.NewNCShareFileSourceFromMagnet(info.MagnetURI, "", "s7-guest")
	if err != nil {
		t.Fatal(err)
	}
	var dl bytes.Buffer
	if err := src.Download(context.Background(), "stream.bin", &dl, nil); err != nil {
		t.Fatal(err)
	}
	if sha256Hex(dl.Bytes()) != sha256Hex(payload) {
		t.Fatal("512KB payload SHA-256 mismatch")
	}

	if err := tm.Stop(); err != nil {
		t.Fatal(err)
	}
	if len(tm.GetTunnelURLs()) != 0 {
		t.Fatal("expected tunnel URLs cleared after Stop")
	}
}
