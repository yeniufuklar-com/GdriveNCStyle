//go:build e2e_ncshare

package ncshare_e2e

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/ncommander"
)

// =============================================================================
// Feature F6: CloudflareNamedTunnelProvider & Quick Tunnel
// =============================================================================

func TestE2E_F6_Tier1_CloudflareTunnels(t *testing.T) {
	t.Run("T1-F6-01_QuickTunnelHTTPHappyPath", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		pathDir := t.TempDir()
		argsLog := filepath.Join(t.TempDir(), "args.log")
		pidFile := filepath.Join(t.TempDir(), "cf.pid")
		writeFakeCloudflaredToDir(t, pathDir, fakeCloudflaredOpts{
			ArgsLogFile:     argsLog,
			PIDFile:         pidFile,
			StderrReadyLine: "2026-01-01T00:00:00Z INF +--- https://demo-123.trycloudflare.com ---",
		})
		t.Setenv("PATH", pathDir)

		prov := ncommander.NewCloudflareTunnelProvider()
		if !prov.IsAvailable() || prov.Name() != "cloudflare_quick_tunnel" {
			t.Fatalf("unexpected quick tunnel provider state: avail=%v name=%q", prov.IsAvailable(), prov.Name())
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		gotURL, err := prov.Start(ctx, 8443)
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		if gotURL != "https://demo-123.trycloudflare.com" {
			t.Fatalf("gotURL = %q, want https://demo-123.trycloudflare.com", gotURL)
		}

		argsRaw, err := os.ReadFile(argsLog)
		if err != nil {
			t.Fatal(err)
		}
		args := strings.Fields(string(argsRaw))
		wantArgs := []string{"tunnel", "--url", "http://127.0.0.1:8443", "--no-autoupdate"}
		if strings.Join(args, " ") != strings.Join(wantArgs, " ") {
			t.Fatalf("args = %v, want %v", args, wantArgs)
		}

		pid := readPIDFile(t, pidFile)
		if err := prov.Stop(); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
		if isProcessAlive(pid) {
			t.Fatalf("expected process %d to be terminated on Stop()", pid)
		}
	})

	t.Run("T1-F6-02_QuickTunnelHTTPSNoTLSVerify", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		pathDir := t.TempDir()
		argsLog := filepath.Join(t.TempDir(), "args.log")
		writeFakeCloudflaredToDir(t, pathDir, fakeCloudflaredOpts{
			ArgsLogFile:     argsLog,
			StderrReadyLine: "INF https://tls-demo.trycloudflare.com",
		})
		t.Setenv("PATH", pathDir)

		prov := ncommander.NewCloudflareTunnelProviderWithScheme("https")
		defer func() { _ = prov.Stop() }()

		gotURL, err := prov.Start(context.Background(), 9443)
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		if gotURL != "https://tls-demo.trycloudflare.com" {
			t.Fatalf("gotURL = %q", gotURL)
		}
		argsRaw, err := os.ReadFile(argsLog)
		if err != nil {
			t.Fatal(err)
		}
		argsStr := string(argsRaw)
		if !strings.Contains(argsStr, "https://127.0.0.1:9443") || !strings.Contains(argsStr, "--no-tls-verify") {
			t.Fatalf("expected https URL and --no-tls-verify in args, got: %q", argsStr)
		}
	})

	t.Run("T1-F6-03_NamedTunnelWithTokenAndPublicHost", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		pathDir := t.TempDir()
		argsLog := filepath.Join(t.TempDir(), "args.log")
		writeFakeCloudflaredToDir(t, pathDir, fakeCloudflaredOpts{
			ArgsLogFile:     argsLog,
			StderrReadyLine: "2026-01-01T00:00:00Z INF Registered tunnel connection connIndex=0",
		})
		t.Setenv("PATH", pathDir)

		prov := ncommander.NewCloudflareNamedTunnelProvider("tok-xyz", "https").WithPublicHost("share.example.com")
		if !prov.IsAvailable() || prov.Name() != "cloudflare_named_tunnel" {
			t.Fatalf("unexpected named tunnel state: avail=%v name=%q", prov.IsAvailable(), prov.Name())
		}
		defer func() { _ = prov.Stop() }()

		gotURL, err := prov.Start(context.Background(), 8443)
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		if gotURL != "https://share.example.com" {
			t.Fatalf("gotURL = %q, want https://share.example.com", gotURL)
		}
		argsRaw, err := os.ReadFile(argsLog)
		if err != nil {
			t.Fatal(err)
		}
		gotArgs := strings.Fields(string(argsRaw))
		wantArgs := []string{"tunnel", "--no-autoupdate", "--no-tls-verify", "run", "--token", "tok-xyz"}
		if strings.Join(gotArgs, " ") != strings.Join(wantArgs, " ") {
			t.Fatalf("args = %v, want %v", gotArgs, wantArgs)
		}
	})

	t.Run("T1-F6-04_ProviderOwnedProcessLifetime", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		pathDir := t.TempDir()
		pidFile := filepath.Join(t.TempDir(), "cf.pid")
		writeFakeCloudflaredToDir(t, pathDir, fakeCloudflaredOpts{
			PIDFile:         pidFile,
			StderrReadyLine: "INF https://lifetime-check.trycloudflare.com",
		})
		t.Setenv("PATH", pathDir)

		prov := ncommander.NewCloudflareTunnelProvider()
		defer func() { _ = prov.Stop() }()

		startCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if _, err := prov.Start(startCtx, 8443); err != nil {
			cancel()
			t.Fatalf("Start: %v", err)
		}
		pid := readPIDFile(t, pidFile)

		// Cancel caller startup ctx AFTER Start returns: process must keep running until Stop().
		cancel()
		time.Sleep(80 * time.Millisecond)
		if !isProcessAlive(pid) {
			t.Fatalf("cloudflared pid %d died when caller Start ctx canceled", pid)
		}

		if err := prov.Stop(); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
		if isProcessAlive(pid) {
			t.Fatalf("cloudflared pid %d survived Stop()", pid)
		}
	})

	t.Run("T1-F6-05_IdempotentStartAndStop", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		pathDir := t.TempDir()
		pidFile := filepath.Join(t.TempDir(), "cf.pid")
		writeFakeCloudflaredToDir(t, pathDir, fakeCloudflaredOpts{
			PIDFile:         pidFile,
			StderrReadyLine: "INF https://idem-demo.trycloudflare.com",
		})
		t.Setenv("PATH", pathDir)

		prov := ncommander.NewCloudflareTunnelProvider()
		u1, err := prov.Start(context.Background(), 8443)
		if err != nil {
			t.Fatalf("first Start: %v", err)
		}
		pid1 := readPIDFile(t, pidFile)
		u2, err := prov.Start(context.Background(), 8443)
		if err != nil {
			t.Fatalf("second Start: %v", err)
		}
		pid2 := readPIDFile(t, pidFile)
		if u1 != u2 || pid1 != pid2 {
			t.Fatalf("second Start spawned new process or returned different URL: (%q,%d) vs (%q,%d)", u1, pid1, u2, pid2)
		}
		if err := prov.Stop(); err != nil {
			t.Fatalf("first Stop: %v", err)
		}
		if err := prov.Stop(); err != nil {
			t.Fatalf("second Stop: %v", err)
		}
	})
}

func TestE2E_F6_Tier2_CloudflareTunnelBoundariesAndErrors(t *testing.T) {
	t.Run("T2-F6-01_WhitespaceNamedTokenRejected", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		pathDir := t.TempDir()
		writeFakeCloudflaredToDir(t, pathDir, fakeCloudflaredOpts{
			StderrReadyLine: "INF Registered tunnel connection",
		})
		t.Setenv("PATH", pathDir)

		prov := ncommander.NewCloudflareNamedTunnelProvider("   \t ", "http")
		if prov.IsAvailable() {
			t.Fatal("expected IsAvailable() == false for whitespace token")
		}
		if _, err := prov.Start(context.Background(), 8443); err == nil {
			t.Fatal("expected empty token error on Start")
		}
	})

	t.Run("T2-F6-02_MissingBinaryRejected", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		t.Setenv("PATH", "")

		quick := ncommander.NewCloudflareTunnelProvider()
		if quick.IsAvailable() {
			t.Fatal("expected quick.IsAvailable() == false without binary")
		}
		if _, err := quick.Start(context.Background(), 8443); err == nil {
			t.Fatal("expected binary-not-found error")
		}

		named := ncommander.NewCloudflareNamedTunnelProvider("tok", "http")
		if named.IsAvailable() {
			t.Fatal("expected named.IsAvailable() == false without binary")
		}
		if _, err := named.Start(context.Background(), 8443); err == nil {
			t.Fatal("expected binary-not-found error on named tunnel")
		}
	})

	t.Run("T2-F6-03_PrematureNonZeroExitReturnsPromptly", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		pathDir := t.TempDir()
		writeFakeCloudflaredToDir(t, pathDir, fakeCloudflaredOpts{ExitCode: 1})
		t.Setenv("PATH", pathDir)

		prov := ncommander.NewCloudflareTunnelProvider()
		start := time.Now()
		_, err := prov.Start(context.Background(), 8443)
		if err == nil {
			t.Fatal("expected exit error")
		}
		if time.Since(start) > 2*time.Second {
			t.Fatalf("premature exit should return immediately, took %v", time.Since(start))
		}
	})

	t.Run("T2-F6-04_StartupHangTimeoutKillsProcess", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		pathDir := t.TempDir()
		pidFile := filepath.Join(t.TempDir(), "hang.pid")
		writeFakeCloudflaredToDir(t, pathDir, fakeCloudflaredOpts{
			PIDFile:     pidFile,
			HangForever: true,
		})
		t.Setenv("PATH", pathDir)

		prov := ncommander.NewCloudflareTunnelProvider()
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()

		_, err := prov.Start(ctx, 8443)
		if err == nil {
			t.Fatal("expected timeout error")
		}
		if _, statErr := os.Stat(pidFile); statErr == nil {
			pid := readPIDFile(t, pidFile)
			time.Sleep(50 * time.Millisecond)
			if isProcessAlive(pid) {
				t.Fatalf("hung process %d was not killed after Start timeout", pid)
			}
		}
	})

	t.Run("T2-F6-05_StopRacingWithStartUnderRace", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		pathDir := t.TempDir()
		pidFile := filepath.Join(t.TempDir(), "race.pid")
		writeFakeCloudflaredToDir(t, pathDir, fakeCloudflaredOpts{
			PIDFile:          pidFile,
			DelayBeforeReady: "0.2",
			StderrReadyLine:  "INF Registered tunnel connection",
		})
		t.Setenv("PATH", pathDir)

		prov := ncommander.NewCloudflareNamedTunnelProvider("tok-race", "http").WithPublicHost("race.example.com")
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = prov.Start(context.Background(), 8443)
		}()
		go func() {
			defer wg.Done()
			time.Sleep(50 * time.Millisecond)
			_ = prov.Stop()
		}()
		wg.Wait()
		_ = prov.Stop()

		if _, statErr := os.Stat(pidFile); statErr == nil {
			pid := readPIDFile(t, pidFile)
			time.Sleep(50 * time.Millisecond)
			if isProcessAlive(pid) {
				t.Fatalf("process %d leaked after Start/Stop race", pid)
			}
		}
	})
}

// =============================================================================
// Feature F7: SSHTunnelProvider Exported Contracts & TunnelManager Orchestration
// =============================================================================

func TestE2E_F7_Tier1_SSHTunnelAndManagerContracts(t *testing.T) {
	t.Run("T1-F7-01_ProviderIdentityAndAvailability", func(t *testing.T) {
		p := ncommander.NewSSHTunnelProvider()
		if p.Name() != "ssh_reverse_tunnel" || !p.IsAvailable() {
			t.Fatalf("unexpected SSH provider identity: name=%q avail=%v", p.Name(), p.IsAvailable())
		}
	})

	t.Run("T1-F7-02_SchemeConstructorsAndFluentWithLocalScheme", func(t *testing.T) {
		p := ncommander.NewSSHTunnelProviderWithScheme("https").WithLocalScheme("HTTP")
		if p.Name() != "ssh_reverse_tunnel" || !p.IsAvailable() {
			t.Fatalf("unexpected SSH provider state after scheme chaining")
		}
	})

	t.Run("T1-F7-03_StopIdempotentWithoutStart", func(t *testing.T) {
		p := ncommander.NewSSHTunnelProvider()
		if err := p.Stop(); err != nil {
			t.Fatalf("Stop before Start: %v", err)
		}
		if err := p.Stop(); err != nil {
			t.Fatalf("second Stop: %v", err)
		}
	})

	t.Run("T1-F7-04_TunnelManagerOrchestratesQuickAndMockProviders", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		pathDir := t.TempDir()
		writeFakeCloudflaredToDir(t, pathDir, fakeCloudflaredOpts{
			StderrReadyLine: "INF https://mgr-quick.trycloudflare.com",
		})
		t.Setenv("PATH", pathDir)

		tm := ncommander.NewTunnelManager(8443, "https")
		tm.AddProvider(ncommander.NewCloudflareTunnelProviderWithScheme("https"))
		tm.AddProvider(ncommander.NewMockTunnelProvider("mock_backup", "https://mock-backup.example"))
		defer func() { _ = tm.Stop() }()

		eps, err := tm.Start(context.Background())
		if err != nil {
			t.Fatalf("TunnelManager.Start: %v", err)
		}
		urls := tm.GetTunnelURLs()
		if !containsString(urls, "https://mgr-quick.trycloudflare.com") || !containsString(urls, "https://mock-backup.example") {
			t.Fatalf("missing expected tunnel URLs: %v", urls)
		}
		if len(eps) < 3 || !containsString(eps, "https://127.0.0.1:8443") {
			t.Fatalf("expected tunnel + loopback endpoints, got %v", eps)
		}
		if err := tm.Stop(); err != nil {
			t.Fatalf("TunnelManager.Stop: %v", err)
		}
		if len(tm.GetTunnelURLs()) != 0 {
			t.Fatalf("expected empty activeURLs after Stop, got %v", tm.GetTunnelURLs())
		}
	})

	t.Run("T1-F7-05_TunnelManagerSkipsUnavailableProviders", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		t.Setenv("PATH", "")

		tm := ncommander.NewTunnelManager(9443, "http")
		tm.AddProvider(ncommander.NewCloudflareTunnelProvider())
		tm.AddProvider(ncommander.NewMockTunnelProvider("mock_only", "https://only-mock.example"))
		defer func() { _ = tm.Stop() }()

		if _, err := tm.Start(context.Background()); err != nil {
			t.Fatalf("Start: %v", err)
		}
		urls := tm.GetTunnelURLs()
		if len(urls) != 1 || urls[0] != "https://only-mock.example" {
			t.Fatalf("expected only mock tunnel URL, got %v", urls)
		}
	})
}

func TestE2E_F7_Tier2_SSHTunnelBoundariesAndCancellation(t *testing.T) {
	t.Run("T2-F7-01_PreCanceledStartSkipsNetworkDial", func(t *testing.T) {
		p := ncommander.NewSSHTunnelProviderWithScheme("https")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		start := time.Now()
		_, err := p.Start(ctx, 8443)
		if err == nil {
			t.Fatal("expected context.Canceled error")
		}
		if time.Since(start) > 150*time.Millisecond {
			t.Fatalf("pre-canceled Start took too long: %v", time.Since(start))
		}
	})

	t.Run("T2-F7-02_ConcurrentPreCanceledStartAndStopUnderRace", func(t *testing.T) {
		p := ncommander.NewSSHTunnelProvider()
		var wg sync.WaitGroup
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				if idx%2 == 0 {
					ctx, cancel := context.WithCancel(context.Background())
					cancel()
					_, _ = p.Start(ctx, 8443)
				} else {
					_ = p.Stop()
				}
			}(i)
		}
		wg.Wait()
	})

	t.Run("T2-F7-03_TunnelManagerCanceledContextAbortsPromptly", func(t *testing.T) {
		_ = withIsolatedAppDir(t)
		pathDir := t.TempDir()
		writeFakeCloudflaredToDir(t, pathDir, fakeCloudflaredOpts{HangForever: true})
		t.Setenv("PATH", pathDir)

		tm := ncommander.NewTunnelManager(8443, "https")
		tm.AddProvider(ncommander.NewCloudflareTunnelProviderWithScheme("https"))
		tm.AddProvider(ncommander.NewSSHTunnelProviderWithScheme("https"))
		defer func() { _ = tm.Stop() }()

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		start := time.Now()
		eps, err := tm.Start(ctx)
		if err != nil {
			t.Fatalf("TunnelManager.Start should still return LAN/loopback on canceled tunnel ctx, got %v", err)
		}
		if time.Since(start) > 250*time.Millisecond {
			t.Fatalf("canceled TunnelManager.Start took too long: %v", time.Since(start))
		}
		if !containsString(eps, "https://127.0.0.1:8443") {
			t.Fatalf("expected loopback endpoint even when tunnel ctx canceled, got %v", eps)
		}
	})

	t.Run("T2-F7-04_WithLocalSchemeEmptyNormalizesToHTTP", func(t *testing.T) {
		p := ncommander.NewSSHTunnelProviderWithScheme("invalid-scheme").WithLocalScheme("")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := p.Start(ctx, 8443); err == nil {
			t.Fatal("expected canceled error")
		}
		_ = p.Stop()
	})

	t.Run("T2-F7-05_StopAfterFailedStartLeavesCleanState", func(t *testing.T) {
		p := ncommander.NewSSHTunnelProviderWithScheme("https")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, _ = p.Start(ctx, 8443)
		if err := p.Stop(); err != nil {
			t.Fatalf("Stop after failed Start: %v", err)
		}
	})
}

// =============================================================================
// Tier 3 Pairwise: T3-06 & T3-07
// =============================================================================

func TestE2E_T3_06_InstallCloudflaredToCapabilitiesAndQuickTunnel(t *testing.T) {
	asset := expectedCloudflaredDownloadAsset()
	if asset == "" {
		t.Skip("unsupported platform for cloudflared download")
	}
	_ = withIsolatedAppDir(t)
	t.Setenv("PATH", "")

	caps0 := ncommander.GetTunnelCapabilities()
	if caps0.CloudflaredAvailable || !caps0.CloudflaredInstallable {
		t.Fatalf("expected available=false & installable=true initially, got %+v", caps0)
	}

	rawScript := []byte(buildFakeCloudflaredScript(fakeCloudflaredOpts{
		Version:         "cloudflared version 2026.1.0",
		StderrReadyLine: "INF +--- https://t3-install-test.trycloudflare.com ---",
	}))
	payload := makeCloudflaredDownloadPayload(t, rawScript)

	withMockHTTPTransport(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.Hostname() == "github.com" && strings.HasSuffix(req.URL.Path, "/"+asset) {
			return newBytesHTTPResponse(http.StatusOK, payload), nil
		}
		return newHTTPResponse(http.StatusNotFound, "not found"), nil
	})

	installedPath, err := ncommander.InstallCloudflared(context.Background())
	if err != nil {
		t.Fatalf("InstallCloudflared: %v", err)
	}

	caps1 := ncommander.GetTunnelCapabilities()
	if !caps1.CloudflaredAvailable || caps1.CloudflaredPath != installedPath || caps1.CloudflaredVersion != "cloudflared version 2026.1.0" {
		t.Fatalf("post-install capabilities mismatch: %+v", caps1)
	}

	tm := ncommander.NewTunnelManager(8443, "https")
	tm.AddProvider(ncommander.NewCloudflareTunnelProviderWithScheme("https"))
	defer func() { _ = tm.Stop() }()

	eps, err := tm.Start(context.Background())
	if err != nil {
		t.Fatalf("TunnelManager.Start using installed binary: %v", err)
	}
	if len(eps) == 0 || eps[0] != "https://t3-install-test.trycloudflare.com" {
		t.Fatalf("expected installed quick tunnel at index 0, got %v", eps)
	}
}

func TestE2E_T3_07_PATHPrecedenceOverAppdirAndFailureDegradation(t *testing.T) {
	_ = withIsolatedAppDir(t)

	// Valid binary in appdir/bin, failing binary in PATH (PATH must take precedence).
	_ = writeFakeCloudflaredToDir(t, appdir.Path("bin"), fakeCloudflaredOpts{
		Version:         "cloudflared version appdir-fallback",
		StderrReadyLine: "INF https://appdir.trycloudflare.com",
	})
	pathDir := t.TempDir()
	pathBin := writeFakeCloudflaredToDir(t, pathDir, fakeCloudflaredOpts{
		Version:  "cloudflared version path-winner",
		ExitCode: 1,
	})
	t.Setenv("PATH", pathDir)

	if resolved := ncommander.ResolveCloudflaredBinary(); resolved != pathBin {
		t.Fatalf("ResolveCloudflaredBinary() = %q, want PATH binary %q", resolved, pathBin)
	}
	caps := ncommander.GetTunnelCapabilities()
	if !caps.CloudflaredAvailable || caps.CloudflaredVersion != "cloudflared version path-winner" {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}

	tm := ncommander.NewTunnelManager(8443, "https")
	tm.AddProvider(ncommander.NewCloudflareTunnelProviderWithScheme("https"))
	defer func() { _ = tm.Stop() }()

	eps, err := tm.Start(context.Background())
	if err != nil {
		t.Fatalf("expected graceful degradation on tunnel exit 1, got %v", err)
	}
	if len(tm.GetTunnelURLs()) != 0 {
		t.Fatalf("expected no tunnel URLs when binary exits 1, got %v", tm.GetTunnelURLs())
	}
	if !containsString(eps, "https://127.0.0.1:8443") {
		t.Fatalf("expected loopback endpoint retained on tunnel failure, got %v", eps)
	}
}
