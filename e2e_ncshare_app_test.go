//go:build e2e_ncshare

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/ncommander"
)

func appBoolPtr(v bool) *bool { return &v }

func withAppIsolatedDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "appdir")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	restore := appdir.Override(dir)
	t.Cleanup(restore)
	return dir
}

type appMockTransport struct {
	base http.RoundTripper
	fn   func(*http.Request) (*http.Response, error)
}

func (a *appMockTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	h := strings.ToLower(strings.TrimSpace(req.URL.Hostname()))
	if h == "127.0.0.1" || h == "localhost" || h == "::1" {
		return a.base.RoundTrip(req)
	}
	if a.fn != nil {
		return a.fn(req)
	}
	return nil, fmt.Errorf("offline app e2e guard: blocked %s", req.URL.String())
}

func withAppMockHTTP(t *testing.T, fn func(*http.Request) (*http.Response, error)) {
	t.Helper()
	orig := http.DefaultTransport
	http.DefaultTransport = &appMockTransport{base: orig, fn: fn}
	t.Cleanup(func() {
		http.DefaultTransport = orig
	})
}

func writeAppFakeCloudflared(t *testing.T, dir, version string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := "cloudflared"
	if runtime.GOOS == "windows" {
		name = "cloudflared.exe"
	}
	sleepBin := "/bin/sleep"
	if p, err := exec.LookPath("sleep"); err == nil && p != "" {
		sleepBin = p
	}
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then\n  printf '%%s\\n' %q\n  exit 0\nfi\nexec %s 60\n", version, sleepBin)
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func appReserveFreeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	p := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return p
}

func appExpectedAsset() string {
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

func appBuildAssetPayload(t *testing.T, raw []byte) []byte {
	t.Helper()
	if runtime.GOOS != "darwin" {
		return raw
	}
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	_ = tw.WriteHeader(&tar.Header{Name: "cloudflared", Mode: 0o755, Size: int64(len(raw))})
	_, _ = tw.Write(raw)
	_ = tw.Close()
	_ = gzw.Close()
	return buf.Bytes()
}

// =============================================================================
// Feature F10: app.go Startup & SaveConfig Network Config Propagation
// =============================================================================

func TestE2E_NCShare_F10_Tier1_StartupAndSaveConfigPropagation(t *testing.T) {
	t.Run("T1-F10-01_StartupPropagatesConfigToHostManager", func(t *testing.T) {
		_ = withAppIsolatedDir(t)
		withAppMockHTTP(t, nil)

		if err := config.SaveConfig(&config.AppConfig{
			NCSharePublicHost:      "boot.example.com",
			NCShareFixedPort:       9443,
			NCShareIncludePublicIP: appBoolPtr(false),
			NCShareEnableUPnP:      true,
			NCShareCloudflareToken: "cf-boot-tok",
		}); err != nil {
			t.Fatal(err)
		}

		a := isolateApp(t, NewApp())
		t.Cleanup(func() { a.shutdown(nil) })
		a.startup(nil)

		got := a.ncManager.HostManager().GetNetworkConfig()
		if got.PublicHost != "boot.example.com" ||
			got.FixedPort != 9443 ||
			got.IncludePublicIP != false ||
			got.EnableUPnP != true ||
			got.CloudflareToken != "cf-boot-tok" {
			t.Fatalf("HostManager network config mismatch after startup: %+v", got)
		}
	})

	t.Run("T1-F10-02_StartupAppliesConfigBeforeLoadPersistentShares", func(t *testing.T) {
		dir := withAppIsolatedDir(t)
		withAppMockHTTP(t, nil)

		port := appReserveFreeTCPPort(t)
		shareFolder := t.TempDir()

		if err := config.SaveConfig(&config.AppConfig{
			NCSharePublicHost:      "boot.ddns.test",
			NCShareFixedPort:       port,
			NCShareIncludePublicIP: appBoolPtr(false),
		}); err != nil {
			t.Fatal(err)
		}

		storageFile := ncommander.NCShareStorageFile{
			Version: 1,
			Shares: []ncommander.NCShareState{
				{
					ID:         "nc-boot-1",
					LocalPath:  shareFolder,
					Name:       "BootShare",
					Token:      "tok-boot-123",
					Permission: ncommander.NCSharePermRO,
					Persistent: true,
				},
			},
		}
		raw, _ := json.Marshal(storageFile)
		if err := os.WriteFile(filepath.Join(dir, "nc_shares.json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}

		a := isolateApp(t, NewApp())
		t.Cleanup(func() { a.shutdown(nil) })
		a.startup(nil)

		shares, err := a.NCGetLocalShares()
		if err != nil || len(shares) != 1 {
			t.Fatalf("expected 1 loaded persistent share, got len=%d err=%v", len(shares), err)
		}
		wantDirect := fmt.Sprintf("https://boot.ddns.test:%d", port)
		if a.ncManager.HostManager().Port() != port || !strings.Contains(shares[0].DirectURL, wantDirect) {
			t.Fatalf("expected persistent share on fixed port %d with DDNS %s, got port=%d direct=%q",
				port, wantDirect, a.ncManager.HostManager().Port(), shares[0].DirectURL)
		}
	})

	t.Run("T1-F10-03_SaveConfigLivePropagation", func(t *testing.T) {
		_ = withAppIsolatedDir(t)
		withAppMockHTTP(t, nil)

		a := isolateApp(t, NewApp())
		t.Cleanup(func() { a.shutdown(nil) })
		a.startup(nil)

		err := a.SaveConfig(config.AppConfig{
			NCSharePublicHost:      "live.ddns.test",
			NCShareFixedPort:       8443,
			NCShareIncludePublicIP: appBoolPtr(false),
			NCShareEnableUPnP:      true,
			NCShareCloudflareToken: "live-tok",
		})
		if err != nil {
			t.Fatalf("SaveConfig: %v", err)
		}
		got := a.ncManager.HostManager().GetNetworkConfig()
		if got.PublicHost != "live.ddns.test" || got.FixedPort != 8443 || got.IncludePublicIP || !got.EnableUPnP || got.CloudflareToken != "live-tok" {
			t.Fatalf("live HostManager config mismatch: %+v", got)
		}
		diskCfg, err := config.LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if diskCfg.NCSharePublicHost != "live.ddns.test" || diskCfg.NCShareFixedPort != 8443 {
			t.Fatalf("disk config mismatch: %+v", diskCfg)
		}
	})

	t.Run("T1-F10-04_SaveConfigPreservesOmittedIncludePublicIP", func(t *testing.T) {
		_ = withAppIsolatedDir(t)
		withAppMockHTTP(t, nil)

		if err := config.SaveConfig(&config.AppConfig{
			NCShareIncludePublicIP: appBoolPtr(false),
		}); err != nil {
			t.Fatal(err)
		}

		a := isolateApp(t, NewApp())
		t.Cleanup(func() { a.shutdown(nil) })
		a.startup(nil)

		if err := a.SaveConfig(config.AppConfig{
			NCSharePublicHost:      "keep-false.test",
			NCShareIncludePublicIP: nil,
		}); err != nil {
			t.Fatal(err)
		}

		diskCfg, _ := config.LoadConfig()
		if diskCfg.NCShareIncludePublicIPEnabled() {
			t.Fatal("expected on-disk NCShareIncludePublicIP=false preserved when nil in SaveConfig")
		}
		if a.ncManager.HostManager().GetNetworkConfig().IncludePublicIP {
			t.Fatal("expected HostManager IncludePublicIP=false preserved")
		}
	})

	t.Run("T1-F10-05_SaveConfigClearsOtherFourFields", func(t *testing.T) {
		_ = withAppIsolatedDir(t)
		withAppMockHTTP(t, nil)

		_ = config.SaveConfig(&config.AppConfig{
			NCSharePublicHost:      "old.host",
			NCShareFixedPort:       9443,
			NCShareIncludePublicIP: appBoolPtr(true),
			NCShareEnableUPnP:      true,
			NCShareCloudflareToken: "old-tok",
		})

		a := isolateApp(t, NewApp())
		t.Cleanup(func() { a.shutdown(nil) })
		a.startup(nil)

		if err := a.SaveConfig(config.AppConfig{
			NCSharePublicHost:      "",
			NCShareFixedPort:       0,
			NCShareIncludePublicIP: appBoolPtr(true),
			NCShareEnableUPnP:      false,
			NCShareCloudflareToken: "",
		}); err != nil {
			t.Fatal(err)
		}

		got := a.ncManager.HostManager().GetNetworkConfig()
		if got.PublicHost != "" || got.FixedPort != 0 || got.EnableUPnP || got.CloudflareToken != "" {
			t.Fatalf("expected 4 fields cleared in HostManager, got %+v", got)
		}
	})
}

func TestE2E_NCShare_F10_Tier2_AppConfigPropagationBoundaries(t *testing.T) {
	t.Run("T2-F10-01_StartupMissingConfigDefaults", func(t *testing.T) {
		_ = withAppIsolatedDir(t)
		withAppMockHTTP(t, nil)

		a := isolateApp(t, NewApp())
		t.Cleanup(func() { a.shutdown(nil) })
		a.startup(nil)

		got := a.ncManager.HostManager().GetNetworkConfig()
		if !got.IncludePublicIP || got.FixedPort != 0 || got.EnableUPnP || got.PublicHost != "" || got.CloudflareToken != "" {
			t.Fatalf("unexpected default HostManager network config: %+v", got)
		}
	})

	t.Run("T2-F10-02_StartupBlockedByDataMigration", func(t *testing.T) {
		_ = withAppIsolatedDir(t)
		withAppMockHTTP(t, nil)

		a := isolateApp(t, &App{
			dataMigration: dataDirStartup{OtherInstance: true},
		})
		a.startup(nil)
		if a.trayManager != nil || a.ncManager != nil {
			t.Fatal("blocked startup must return early without initializing tray or ncManager")
		}
	})

	t.Run("T2-F10-03_SaveConfigInvalidPortClamping", func(t *testing.T) {
		_ = withAppIsolatedDir(t)
		withAppMockHTTP(t, nil)

		a := isolateApp(t, NewApp())
		t.Cleanup(func() { a.shutdown(nil) })
		a.startup(nil)

		for _, badPort := range []int{-5, 99999} {
			if err := a.SaveConfig(config.AppConfig{
				NCShareFixedPort:       badPort,
				NCShareIncludePublicIP: appBoolPtr(false),
			}); err != nil {
				t.Fatal(err)
			}
			diskCfg, _ := config.LoadConfig()
			if diskCfg.NCShareFixedPort != 0 || a.ncManager.HostManager().GetNetworkConfig().FixedPort != 0 {
				t.Fatalf("expected port %d clamped to 0, got disk=%d mgr=%d",
					badPort, diskCfg.NCShareFixedPort, a.ncManager.HostManager().GetNetworkConfig().FixedPort)
			}
		}
	})

	t.Run("T2-F10-04_SaveConfigWithNilNCManager", func(t *testing.T) {
		_ = withAppIsolatedDir(t)
		withAppMockHTTP(t, nil)

		a := isolateApp(t, &App{ncManager: nil})
		if err := a.SaveConfig(config.AppConfig{NCSharePublicHost: "x.com"}); err != nil {
			t.Fatalf("SaveConfig with nil ncManager failed: %v", err)
		}
	})

	t.Run("T2-F10-05_SaveConfigPortUpdateAppliedToNextShare", func(t *testing.T) {
		_ = withAppIsolatedDir(t)
		withAppMockHTTP(t, nil)

		a := isolateApp(t, NewApp())
		t.Cleanup(func() { a.shutdown(nil) })
		a.startup(nil)

		port := appReserveFreeTCPPort(t)
		if err := a.SaveConfig(config.AppConfig{
			NCShareFixedPort:       port,
			NCShareIncludePublicIP: appBoolPtr(false),
		}); err != nil {
			t.Fatal(err)
		}

		shareDir := t.TempDir()
		info, err := a.NCCreateLocalShare(ncommander.NCShareCreateRequest{
			LocalPath:  shareDir,
			Permission: ncommander.NCSharePermRO,
		})
		if err != nil {
			t.Fatalf("NCCreateLocalShare: %v", err)
		}
		if a.ncManager.HostManager().Port() != port || !strings.Contains(info.DirectURL, fmt.Sprintf(":%d", port)) {
			t.Fatalf("expected share on updated fixed port %d, got port=%d direct=%q",
				port, a.ncManager.HostManager().Port(), info.DirectURL)
		}
	})
}

// =============================================================================
// Feature F11: App Wails Bindings (NCGetTunnelCapabilities, NCInstallCloudflared)
// =============================================================================

func TestE2E_NCShare_F11_Tier1_WailsTunnelBindings(t *testing.T) {
	t.Run("T1-F11-01_NCGetTunnelCapabilitiesWithBinary", func(t *testing.T) {
		_ = withAppIsolatedDir(t)
		withAppMockHTTP(t, nil)

		pathDir := t.TempDir()
		binPath := writeAppFakeCloudflared(t, pathDir, "cloudflared version 2026.1.0")
		t.Setenv("PATH", pathDir)

		a := isolateApp(t, NewApp())
		t.Cleanup(func() { a.shutdown(nil) })

		caps := a.NCGetTunnelCapabilities()
		if !caps.CloudflaredAvailable || caps.CloudflaredPath != binPath || caps.CloudflaredVersion != "cloudflared version 2026.1.0" || !caps.SSHAvailable || !caps.UPnPSupported {
			t.Fatalf("unexpected capabilities: %+v", caps)
		}
	})

	t.Run("T1-F11-02_NCInstallCloudflaredHappyPath", func(t *testing.T) {
		asset := appExpectedAsset()
		if asset == "" {
			t.Skip("unsupported platform")
		}
		dir := withAppIsolatedDir(t)
		t.Setenv("PATH", "")

		sleepBin := "/bin/sleep"
		if p, err := exec.LookPath("sleep"); err == nil && p != "" {
			sleepBin = p
		}
		rawScript := []byte(fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'cloudflared version 2026.3.0'; exit 0; fi\nexec %s 60\n", sleepBin))
		payload := appBuildAssetPayload(t, rawScript)

		withAppMockHTTP(t, func(req *http.Request) (*http.Response, error) {
			if req.URL.Hostname() == "github.com" && strings.HasSuffix(req.URL.Path, "/"+asset) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Status:     "200 OK",
					Header:     make(http.Header),
					Body:       io.NopCloser(bytes.NewReader(payload)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Status:     "404 Not Found",
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("not found")),
			}, nil
		})

		a := isolateApp(t, NewApp())
		t.Cleanup(func() { a.shutdown(nil) })

		p, err := a.NCInstallCloudflared()
		if err != nil {
			t.Fatalf("NCInstallCloudflared: %v", err)
		}
		if !strings.HasPrefix(p, filepath.Join(dir, "bin")) {
			t.Fatalf("expected binary installed under %s/bin, got %q", dir, p)
		}
		caps := a.NCGetTunnelCapabilities()
		if !caps.CloudflaredAvailable || caps.CloudflaredPath != p {
			t.Fatalf("expected available after install, got %+v", caps)
		}
	})

	t.Run("T1-F11-05_GetConfigJSONKeyParity", func(t *testing.T) {
		_ = withAppIsolatedDir(t)
		withAppMockHTTP(t, nil)

		a := isolateApp(t, NewApp())
		t.Cleanup(func() { a.shutdown(nil) })

		if err := a.SaveConfig(config.AppConfig{
			NCSharePublicHost:      "parity.test",
			NCShareFixedPort:       8443,
			NCShareIncludePublicIP: appBoolPtr(false),
			NCShareEnableUPnP:      true,
			NCShareCloudflareToken: "tok-parity",
		}); err != nil {
			t.Fatal(err)
		}
		got, err := a.GetConfig()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		_ = json.Unmarshal(raw, &doc)
		for _, key := range []string{
			"ncshare_public_host",
			"ncshare_fixed_port",
			"ncshare_include_public_ip",
			"ncshare_enable_upnp",
			"ncshare_cloudflare_token",
		} {
			if _, ok := doc[key]; !ok {
				t.Fatalf("GetConfig JSON missing key %q", key)
			}
		}
	})
}

func TestE2E_NCShare_F11_Tier2_WailsTunnelBindingErrors(t *testing.T) {
	t.Run("T2-F11-01_NCGetTunnelCapabilitiesWithoutBinary", func(t *testing.T) {
		_ = withAppIsolatedDir(t)
		t.Setenv("PATH", "")

		a := isolateApp(t, NewApp())
		t.Cleanup(func() { a.shutdown(nil) })

		caps := a.NCGetTunnelCapabilities()
		if caps.CloudflaredAvailable || caps.CloudflaredPath != "" || caps.CloudflaredVersion != "" {
			t.Fatalf("expected unavailable capabilities without binary, got %+v", caps)
		}
	})

	t.Run("T2-F11-02_NCInstallCloudflaredHTTPErrorAndCanceledCtx", func(t *testing.T) {
		dir := withAppIsolatedDir(t)
		t.Setenv("PATH", "")

		withAppMockHTTP(t, func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusInternalServerError,
				Status:     "500 Internal Server Error",
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("server err")),
			}, nil
		})

		a := isolateApp(t, NewApp())
		t.Cleanup(func() { a.shutdown(nil) })

		if _, err := a.NCInstallCloudflared(); err == nil {
			t.Fatal("expected HTTP 500 error from NCInstallCloudflared")
		}
		if entries, _ := os.ReadDir(filepath.Join(dir, "bin")); len(entries) > 0 {
			t.Fatalf("expected no binary installed on error, found %v", entries)
		}

		// Canceled context case
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		a.setContext(ctx)
		if _, err := a.NCInstallCloudflared(); err == nil {
			t.Fatal("expected canceled context error")
		}
	})

	t.Run("T2-F11-04_ExplicitFalseIncludePublicIPAcrossGetConfig", func(t *testing.T) {
		_ = withAppIsolatedDir(t)
		withAppMockHTTP(t, nil)

		a := isolateApp(t, NewApp())
		t.Cleanup(func() { a.shutdown(nil) })

		if err := a.SaveConfig(config.AppConfig{
			NCShareIncludePublicIP: appBoolPtr(false),
		}); err != nil {
			t.Fatal(err)
		}
		got, err := a.GetConfig()
		if err != nil {
			t.Fatal(err)
		}
		if got.NCShareIncludePublicIP == nil || *got.NCShareIncludePublicIP != false {
			t.Fatalf("expected explicit false preserved across SaveConfig->GetConfig, got %v", got.NCShareIncludePublicIP)
		}
	})
}

func TestE2E_NCShare_T3_02_And_T3_12_AppBoundaryPairwise(t *testing.T) {
	_ = withAppIsolatedDir(t)
	withAppMockHTTP(t, nil)

	limit := 250
	if err := config.SaveConfig(&config.AppConfig{
		DailyUploadSoftLimitGB: &limit,
		NCShareIncludePublicIP: appBoolPtr(false),
		NCSharePublicHost:      "old.ddns.test",
		NCShareFixedPort:       9000,
		NCShareEnableUPnP:      true,
		NCShareCloudflareToken: "secret-tok",
	}); err != nil {
		t.Fatal(err)
	}

	a := isolateApp(t, NewApp())
	t.Cleanup(func() { a.shutdown(nil) })
	a.startup(nil)

	// Partial SaveConfig (nil pointer fields) preserves false + backend limit
	if err := a.SaveConfig(config.AppConfig{
		NCSharePublicHost:      "old.ddns.test",
		NCShareFixedPort:       9000,
		NCShareEnableUPnP:      true,
		NCShareCloudflareToken: "secret-tok",
	}); err != nil {
		t.Fatal(err)
	}
	cfg1, _ := a.GetConfig()
	if cfg1.NCShareIncludePublicIPEnabled() || cfg1.DailyUploadSoftLimitGB == nil || *cfg1.DailyUploadSoftLimitGB != 250 {
		t.Fatalf("partial SaveConfig dropped preserved settings: %+v", cfg1)
	}

	// Explicit clear of 4 UI fields updates both disk and HostManager
	if err := a.SaveConfig(config.AppConfig{
		NCSharePublicHost:      "",
		NCShareFixedPort:       0,
		NCShareIncludePublicIP: appBoolPtr(true),
		NCShareEnableUPnP:      false,
		NCShareCloudflareToken: "",
	}); err != nil {
		t.Fatal(err)
	}
	netCfg := a.ncManager.HostManager().GetNetworkConfig()
	if netCfg.PublicHost != "" || netCfg.FixedPort != 0 || !netCfg.IncludePublicIP || netCfg.EnableUPnP || netCfg.CloudflareToken != "" {
		t.Fatalf("HostManager not updated on clear: %+v", netCfg)
	}
	cfg2, _ := a.GetConfig()
	if cfg2.DailyUploadSoftLimitGB == nil || *cfg2.DailyUploadSoftLimitGB != 250 {
		t.Fatalf("backend-only DailyUploadSoftLimitGB lost on clear: %+v", cfg2)
	}
}
