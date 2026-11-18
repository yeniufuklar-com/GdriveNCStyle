//go:build e2e_ncshare

package ncshare_e2e

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/ncommander"
)

// =============================================================================
// Feature F3: DiscoverPublicIP (2.5s Parallel)
// =============================================================================

func TestE2E_F3_Tier1_DiscoverPublicIP(t *testing.T) {
	t.Run("T1-F3-01_ParallelFastWinner", func(t *testing.T) {
		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			if req.URL.Hostname() == "api.ipify.org" {
				return newHTTPResponse(http.StatusOK, "203.0.113.42"), nil
			}
			select {
			case <-time.After(1500 * time.Millisecond):
				return newHTTPResponse(http.StatusOK, "198.51.100.1"), nil
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		})

		start := time.Now()
		ip, err := ncommander.DiscoverPublicIP(context.Background())
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("DiscoverPublicIP: %v", err)
		}
		if ip != "203.0.113.42" {
			t.Fatalf("got %q, want 203.0.113.42", ip)
		}
		if elapsed > 700*time.Millisecond {
			t.Fatalf("expected fast winner < 700ms, took %v", elapsed)
		}
	})

	t.Run("T1-F3-02_WhitespaceNormalization", func(t *testing.T) {
		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			return newHTTPResponse(http.StatusOK, "  198.51.100.7 \r\n"), nil
		})
		ip, err := ncommander.DiscoverPublicIP(context.Background())
		if err != nil {
			t.Fatalf("DiscoverPublicIP: %v", err)
		}
		if ip != "198.51.100.7" {
			t.Fatalf("got %q, want 198.51.100.7", ip)
		}
	})

	t.Run("T1-F3-03_HeterogeneousFallbackAndCGNATBoundary", func(t *testing.T) {
		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			switch req.URL.Hostname() {
			case "api.ipify.org":
				return newHTTPResponse(http.StatusBadGateway, "bad gateway"), nil
			case "ipv4.icanhazip.com":
				return newHTTPResponse(http.StatusOK, "192.168.1.10"), nil
			case "v4.ident.me":
				return newHTTPResponse(http.StatusOK, "100.64.0.5"), nil
			default:
				return newHTTPResponse(http.StatusOK, "203.0.113.99"), nil
			}
		})
		ip, err := ncommander.DiscoverPublicIP(context.Background())
		if err != nil {
			t.Fatalf("DiscoverPublicIP: %v", err)
		}
		if ip != "203.0.113.99" {
			t.Fatalf("got %q, want 203.0.113.99", ip)
		}

		// 100.128.0.1 is outside RFC6598 100.64.0.0/10 and must be accepted.
		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			return newHTTPResponse(http.StatusOK, "100.128.0.1"), nil
		})
		ip2, err := ncommander.DiscoverPublicIP(context.Background())
		if err != nil || ip2 != "100.128.0.1" {
			t.Fatalf("expected 100.128.0.1 accepted, got (%q, %v)", ip2, err)
		}
	})

	t.Run("T1-F3-04_PublicIPv6Support", func(t *testing.T) {
		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			return newHTTPResponse(http.StatusOK, "2606:4700:4700::1111\n"), nil
		})
		ip, err := ncommander.DiscoverPublicIP(context.Background())
		if err != nil {
			t.Fatalf("DiscoverPublicIP IPv6: %v", err)
		}
		if ip != "2606:4700:4700::1111" {
			t.Fatalf("got %q, want 2606:4700:4700::1111", ip)
		}
	})

	t.Run("T1-F3-05_ConcurrentRaceSafety", func(t *testing.T) {
		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			return newHTTPResponse(http.StatusOK, "203.0.113.42"), nil
		})
		var wg sync.WaitGroup
		errs := make(chan error, 8)
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ip, err := ncommander.DiscoverPublicIP(context.Background())
				if err != nil {
					errs <- err
					return
				}
				if ip != "203.0.113.42" {
					errs <- errors.New("unexpected ip: " + ip)
				}
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("concurrent DiscoverPublicIP failed: %v", err)
		}
	})
}

func TestE2E_F3_Tier2_DiscoverPublicIPBoundariesAndErrors(t *testing.T) {
	t.Run("T2-F3-01_NonPublicIPRejectionMatrix", func(t *testing.T) {
		badIPs := []string{
			"127.0.0.1",
			"::1",
			"10.0.0.1",
			"172.16.5.4",
			"192.168.1.1",
			"169.254.1.1",
			"fe80::1",
			"0.0.0.0",
			"224.0.0.1",
			"100.64.0.1",
			"100.127.255.254",
		}
		for _, candidate := range badIPs {
			withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
				return newHTTPResponse(http.StatusOK, candidate), nil
			})
			if ip, err := ncommander.DiscoverPublicIP(context.Background()); err == nil {
				t.Fatalf("expected non-public IP %q to be rejected, but got %q", candidate, ip)
			}
		}
	})

	t.Run("T2-F3-02_MalformedHTMLAndOversizedBody", func(t *testing.T) {
		badBodies := []string{
			"",
			"not-an-ip",
			"<script>1.2.3.4</script>",
			strings.Repeat("1", 1024),
		}
		for _, body := range badBodies {
			withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
				return newHTTPResponse(http.StatusOK, body), nil
			})
			if ip, err := ncommander.DiscoverPublicIP(context.Background()); err == nil {
				t.Fatalf("expected malformed body to fail, got ip=%q", ip)
			}
		}
	})

	t.Run("T2-F3-03_AllEndpointsHTTPError", func(t *testing.T) {
		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			if req.URL.Hostname() == "api.ipify.org" {
				return newHTTPResponse(http.StatusTooManyRequests, "rate limited"), nil
			}
			return newHTTPResponse(http.StatusInternalServerError, "err"), nil
		})
		if _, err := ncommander.DiscoverPublicIP(context.Background()); err == nil {
			t.Fatal("expected error when all endpoints return 429/500")
		}
	})

	t.Run("T2-F3-04_TimeoutBoundary", func(t *testing.T) {
		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			<-req.Context().Done()
			return nil, req.Context().Err()
		})
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()

		start := time.Now()
		_, err := ncommander.DiscoverPublicIP(ctx)
		elapsed := time.Since(start)
		if err == nil {
			t.Fatal("expected deadline error")
		}
		if elapsed > 450*time.Millisecond {
			t.Fatalf("expected prompt timeout <= 450ms, took %v", elapsed)
		}
	})

	t.Run("T2-F3-05_PreCanceledContext", func(t *testing.T) {
		var hits atomic.Int32
		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			hits.Add(1)
			return nil, req.Context().Err()
		})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		start := time.Now()
		_, err := ncommander.DiscoverPublicIP(ctx)
		if err == nil {
			t.Fatal("expected canceled error")
		}
		if time.Since(start) > 100*time.Millisecond {
			t.Fatalf("pre-canceled ctx took too long: %v", time.Since(start))
		}
	})
}

// =============================================================================
// Feature F4: Pure-Go UPnP Exported Contracts (Offline/Validation/Timeout)
// =============================================================================

func TestE2E_F4_Tier1_UPnPExportedContracts(t *testing.T) {
	t.Run("T1-F4-01_AddPortMappingTCPAndDefaults", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
		defer cancel()
		// Empty protocol defaults to TCP; empty description defaults to NCommander NCShare;
		// negative leaseDuration clamps to 0; in offline sandbox SSDP times out cleanly.
		_, err := ncommander.UPnPAddPortMapping(ctx, 8443, 8443, "", "", -10)
		if err == nil {
			// If a local LAN router happened to respond, externalIP/err is still valid.
			return
		}
		if strings.Contains(err.Error(), "invalid internalPort") || strings.Contains(err.Error(), "invalid externalPort") || strings.Contains(err.Error(), "invalid UPnP protocol") {
			t.Fatalf("valid params should pass validation: %v", err)
		}
	})

	t.Run("T1-F4-02_AddPortMappingUDPNormalized", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
		defer cancel()
		_, err := ncommander.UPnPAddPortMapping(ctx, 1, 65535, " udp ", "NCShare <Test>", 3600)
		if err != nil && (strings.Contains(err.Error(), "invalid UPnP protocol") || strings.Contains(err.Error(), "invalid")) {
			t.Fatalf("valid UDP/port boundaries rejected by validation: %v", err)
		}
	})

	t.Run("T1-F4-03_DeletePortMappingValidParams", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
		defer cancel()
		err := ncommander.UPnPDeletePortMapping(ctx, 8443, " tcp ")
		if err != nil && (strings.Contains(err.Error(), "invalid UPnP protocol") || strings.Contains(err.Error(), "invalid externalPort")) {
			t.Fatalf("valid DeletePortMapping params rejected: %v", err)
		}
	})

	t.Run("T1-F4-04_CapabilitiesAndManagerConfigFlag", func(t *testing.T) {
		caps := ncommander.GetTunnelCapabilities()
		if !caps.UPnPSupported {
			t.Fatal("expected UPnPSupported == true")
		}
		mgr := newTestHostManager(t, false)
		mgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{EnableUPnP: true, FixedPort: 8443})
		if !mgr.GetNetworkConfig().EnableUPnP || mgr.GetNetworkConfig().FixedPort != 8443 {
			t.Fatalf("network config did not retain EnableUPnP: %+v", mgr.GetNetworkConfig())
		}
	})

	t.Run("T1-F4-05_ConcurrentUPnPCallsWithShortDeadline", func(t *testing.T) {
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
				defer cancel()
				if idx%2 == 0 {
					_, _ = ncommander.UPnPAddPortMapping(ctx, 8443, 8443, "TCP", "Race", 0)
				} else {
					_ = ncommander.UPnPDeletePortMapping(ctx, 8443, "TCP")
				}
			}(i)
		}
		wg.Wait()
	})
}

func TestE2E_F4_Tier2_UPnPValidationAndTimeouts(t *testing.T) {
	t.Run("T2-F4-01_AddInvalidInternalPortsFailFast", func(t *testing.T) {
		for _, port := range []int{0, -1, 65536} {
			start := time.Now()
			_, err := ncommander.UPnPAddPortMapping(context.Background(), port, 8443, "TCP", "S", 0)
			if err == nil {
				t.Fatalf("expected error for internalPort=%d", port)
			}
			if time.Since(start) > 50*time.Millisecond {
				t.Fatalf("validation should fail immediately without I/O for internalPort=%d", port)
			}
		}
	})

	t.Run("T2-F4-02_InvalidExternalPortsFailFast", func(t *testing.T) {
		for _, port := range []int{0, -5, 65536} {
			start := time.Now()
			if _, err := ncommander.UPnPAddPortMapping(context.Background(), 8443, port, "TCP", "S", 0); err == nil {
				t.Fatalf("AddPortMapping: expected error for externalPort=%d", port)
			}
			if err := ncommander.UPnPDeletePortMapping(context.Background(), port, "TCP"); err == nil {
				t.Fatalf("DeletePortMapping: expected error for externalPort=%d", port)
			}
			if time.Since(start) > 50*time.Millisecond {
				t.Fatalf("validation took too long for externalPort=%d", port)
			}
		}
	})

	t.Run("T2-F4-03_UnsupportedProtocolFailFast", func(t *testing.T) {
		for _, proto := range []string{"ICMP", "ALL", "SCTP"} {
			if _, err := ncommander.UPnPAddPortMapping(context.Background(), 8443, 8443, proto, "S", 0); err == nil {
				t.Fatalf("AddPortMapping: expected protocol error for %q", proto)
			}
			if err := ncommander.UPnPDeletePortMapping(context.Background(), 8443, proto); err == nil {
				t.Fatalf("DeletePortMapping: expected protocol error for %q", proto)
			}
		}
	})

	t.Run("T2-F4-04_PreCanceledContext", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		start := time.Now()
		_, addErr := ncommander.UPnPAddPortMapping(ctx, 8443, 8443, "TCP", "S", 0)
		delErr := ncommander.UPnPDeletePortMapping(ctx, 8443, "TCP")
		if addErr == nil || delErr == nil {
			t.Fatalf("expected context error, got add=%v del=%v", addErr, delErr)
		}
		if time.Since(start) > 200*time.Millisecond {
			t.Fatalf("pre-canceled UPnP calls took too long: %v", time.Since(start))
		}
	})

	t.Run("T2-F4-05_ShortDeadlineAbortsPromptly", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
		defer cancel()

		start := time.Now()
		_, err := ncommander.UPnPAddPortMapping(ctx, 8443, 8443, "TCP", `Share < & > "x"`, 0)
		elapsed := time.Since(start)
		if err == nil {
			return
		}
		if elapsed > 350*time.Millisecond {
			t.Fatalf("expected UPnP timeout abort <= 350ms, took %v", elapsed)
		}
	})
}

// =============================================================================
// Feature F5: ResolveCloudflaredBinary, GetTunnelCapabilities & InstallCloudflared
// =============================================================================

func expectedCloudflaredDownloadAsset() string {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "linux/amd64":
		return "cloudflared-linux-amd64"
	case "linux/arm64":
		return "cloudflared-linux-arm64"
	case "linux/arm":
		return "cloudflared-linux-arm"
	case "linux/386":
		return "cloudflared-linux-386"
	case "windows/amd64":
		return "cloudflared-windows-amd64.exe"
	case "windows/386":
		return "cloudflared-windows-386.exe"
	case "darwin/amd64":
		return "cloudflared-darwin-amd64.tgz"
	case "darwin/arm64":
		return "cloudflared-darwin-arm64.tgz"
	default:
		return ""
	}
}

func makeCloudflaredDownloadPayload(t *testing.T, rawScript []byte) []byte {
	t.Helper()
	if runtime.GOOS != "darwin" {
		return rawScript
	}
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	hdr := &tar.Header{
		Name: "cloudflared",
		Mode: 0o755,
		Size: int64(len(rawScript)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(rawScript); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	_ = gzw.Close()
	return buf.Bytes()
}

func TestE2E_F5_Tier1_CloudflaredResolveAndInstall(t *testing.T) {
	t.Run("T1-F5-01_ResolveFromPATHAndReportCapabilities", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		pathDir := t.TempDir()
		binPath := writeFakeCloudflaredToDir(t, pathDir, fakeCloudflaredOpts{
			Version: "cloudflared version 2026.1.0",
		})
		t.Setenv("PATH", pathDir)

		got := ncommander.ResolveCloudflaredBinary()
		if got != binPath {
			t.Fatalf("ResolveCloudflaredBinary() = %q, want %q", got, binPath)
		}
		caps := ncommander.GetTunnelCapabilities()
		if !caps.CloudflaredAvailable || caps.CloudflaredPath != binPath || caps.CloudflaredVersion != "cloudflared version 2026.1.0" {
			t.Fatalf("unexpected capabilities: %+v", caps)
		}
	})

	t.Run("T1-F5-02_FallbackToAppdirBin", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		t.Setenv("PATH", "")
		binPath := writeFakeCloudflaredToDir(t, appdir.Path("bin"), fakeCloudflaredOpts{})

		got := ncommander.ResolveCloudflaredBinary()
		if got != binPath {
			t.Fatalf("ResolveCloudflaredBinary() = %q, want %q", got, binPath)
		}
	})

	t.Run("T1-F5-03_AtomicDownloadAndInstall", func(t *testing.T) {
		asset := expectedCloudflaredDownloadAsset()
		if asset == "" {
			t.Skip("unsupported platform for cloudflared download")
		}
		_ = withIsolatedAppDir(t)
		t.Setenv("PATH", "")

		rawScript := []byte(buildFakeCloudflaredScript(fakeCloudflaredOpts{Version: "cloudflared version 2026.2.1"}))
		payload := makeCloudflaredDownloadPayload(t, rawScript)

		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			if req.URL.Hostname() == "github.com" && strings.HasSuffix(req.URL.Path, "/"+asset) {
				return newBytesHTTPResponse(http.StatusOK, payload), nil
			}
			return newHTTPResponse(http.StatusNotFound, "not found"), nil
		})

		installed, err := ncommander.InstallCloudflared(context.Background())
		if err != nil {
			t.Fatalf("InstallCloudflared: %v", err)
		}
		expectedDest := appdir.Path("bin", cloudflaredBinFileName())
		if installed != expectedDest {
			t.Fatalf("installed path = %q, want %q", installed, expectedDest)
		}
		fi, err := os.Stat(installed)
		if err != nil {
			t.Fatalf("Stat installed binary: %v", err)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm()&0o111 == 0 {
			t.Fatalf("expected executable bit on %s, mode=%o", installed, fi.Mode().Perm())
		}
		if got := ncommander.ResolveCloudflaredBinary(); got != installed {
			t.Fatalf("ResolveCloudflaredBinary() after install = %q, want %q", got, installed)
		}
	})

	t.Run("T1-F5-04_CapabilitiesBaselineFields", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		t.Setenv("PATH", "")
		caps := ncommander.GetTunnelCapabilities()
		if !caps.SSHAvailable || !caps.UPnPSupported {
			t.Fatalf("expected SSHAvailable and UPnPSupported true: %+v", caps)
		}
		wantPlatform := runtime.GOOS + "/" + runtime.GOARCH
		if caps.Platform != wantPlatform {
			t.Fatalf("Platform = %q, want %q", caps.Platform, wantPlatform)
		}
		if expectedCloudflaredDownloadAsset() != "" && !caps.CloudflaredInstallable {
			t.Fatalf("expected CloudflaredInstallable=true on %s", wantPlatform)
		}
	})

	t.Run("T1-F5-05_ReinstallOverwriteAtomicNoTempLeftovers", func(t *testing.T) {
		asset := expectedCloudflaredDownloadAsset()
		if asset == "" {
			t.Skip("unsupported platform for cloudflared download")
		}
		_ = withIsolatedAppDir(t)
		t.Setenv("PATH", "")

		dest := writeFakeCloudflaredToDir(t, appdir.Path("bin"), fakeCloudflaredOpts{Version: "cloudflared version old"})
		newScript := []byte(buildFakeCloudflaredScript(fakeCloudflaredOpts{Version: "cloudflared version 2026.9.9"}))
		payload := makeCloudflaredDownloadPayload(t, newScript)

		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			return newBytesHTTPResponse(http.StatusOK, payload), nil
		})

		if _, err := ncommander.InstallCloudflared(context.Background()); err != nil {
			t.Fatalf("re-install: %v", err)
		}
		gotBytes, err := os.ReadFile(dest)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotBytes) != string(newScript) {
			t.Fatalf("re-installed bytes mismatch")
		}
		entries, err := os.ReadDir(appdir.Path("bin"))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".cloudflared-install-") {
				t.Fatalf("leftover temp file found: %s", e.Name())
			}
		}
	})
}

func TestE2E_F5_Tier2_CloudflaredBoundariesAndErrors(t *testing.T) {
	t.Run("T2-F5-01_NonExecutableZeroByteAndDirIgnored", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		t.Setenv("PATH", "")
		binDir := appdir.Path("bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(binDir, cloudflaredBinFileName())

		// Case A: directory at target path
		if err := os.MkdirAll(target, 0o755); err != nil {
			t.Fatal(err)
		}
		if got := ncommander.ResolveCloudflaredBinary(); got != "" {
			t.Fatalf("directory should be ignored, got %q", got)
		}
		_ = os.RemoveAll(target)

		// Case B: 0-byte executable file
		if err := os.WriteFile(target, nil, 0o755); err != nil {
			t.Fatal(err)
		}
		if got := ncommander.ResolveCloudflaredBinary(); got != "" {
			t.Fatalf("0-byte file should be ignored, got %q", got)
		}

		// Case C: non-executable file (0644) on POSIX
		if runtime.GOOS != "windows" {
			if err := os.WriteFile(target, []byte("#!/bin/sh\necho hi\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			_ = os.Chmod(target, 0o644)
			if got := ncommander.ResolveCloudflaredBinary(); got != "" {
				t.Fatalf("non-executable 0644 file should be ignored, got %q", got)
			}
		}
		caps := ncommander.GetTunnelCapabilities()
		if caps.CloudflaredAvailable {
			t.Fatalf("expected CloudflaredAvailable == false, got %+v", caps)
		}
	})

	t.Run("T2-F5-02_HTTP503AndEmptyBodyLeaveNoPartialFiles", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		t.Setenv("PATH", "")

		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			return newHTTPResponse(http.StatusServiceUnavailable, "unavailable"), nil
		})
		if _, err := ncommander.InstallCloudflared(context.Background()); err == nil {
			t.Fatal("expected HTTP 503 install error")
		}

		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			return newHTTPResponse(http.StatusOK, ""), nil
		})
		if _, err := ncommander.InstallCloudflared(context.Background()); err == nil {
			t.Fatal("expected empty-body install error")
		}

		dest := appdir.Path("bin", cloudflaredBinFileName())
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Fatalf("destination %s must not exist after failed install", dest)
		}
	})

	t.Run("T2-F5-03_CanceledContextDuringDownload", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			<-req.Context().Done()
			return nil, req.Context().Err()
		})
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()

		if _, err := ncommander.InstallCloudflared(ctx); err == nil {
			t.Fatal("expected canceled download error")
		}
		if _, err := os.Stat(appdir.Path("bin", cloudflaredBinFileName())); !os.IsNotExist(err) {
			t.Fatal("destination binary must not exist after canceled download")
		}
	})

	t.Run("T2-F5-04_TruncatedStreamError", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			pr, pw := io.Pipe()
			go func() {
				_, _ = pw.Write([]byte("partial"))
				_ = pw.CloseWithError(errors.New("simulated TCP reset"))
			}()
			return &http.Response{
				StatusCode: http.StatusOK,
				Status:     "200 OK",
				Header:     make(http.Header),
				Body:       pr,
			}, nil
		})

		if _, err := ncommander.InstallCloudflared(context.Background()); err == nil {
			t.Fatal("expected stream read error")
		}
		if _, err := os.Stat(appdir.Path("bin", cloudflaredBinFileName())); !os.IsNotExist(err) {
			t.Fatal("destination binary must not exist after truncated stream")
		}
	})

	t.Run("T2-F5-05_ConcurrentInstallSerializedUnderRace", func(t *testing.T) {
		asset := expectedCloudflaredDownloadAsset()
		if asset == "" {
			t.Skip("unsupported platform for cloudflared download")
		}
		_ = withIsolatedAppDir(t)
		t.Setenv("PATH", "")

		rawScript := []byte(buildFakeCloudflaredScript(fakeCloudflaredOpts{Version: "cloudflared version concurrent"}))
		payload := makeCloudflaredDownloadPayload(t, rawScript)

		withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
			return newBytesHTTPResponse(http.StatusOK, payload), nil
		})

		var wg sync.WaitGroup
		errs := make(chan error, 4)
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := ncommander.InstallCloudflared(context.Background())
				errs <- err
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("concurrent InstallCloudflared failed: %v", err)
			}
		}
	})
}
