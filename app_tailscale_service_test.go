package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/logger"
	"gdrive_mirror_wails/pkg/ncommander"
	"gdrive_mirror_wails/pkg/shareservice"
)

const (
	appTestTSKey = "tskey-auth-kTESTONLY-111111111111"
	appTestTSURL = "https://login.tailscale.com/a/apponly123"
)

// serviceApp attaches an app to a real IPC server with fake Tailscale functions.
func serviceApp(t *testing.T, ops shareservice.TailscaleOps) (*App, *[]string, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "ts") // short: the unix socket path is limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	tok, err := shareservice.LoadOrCreateIPCToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := shareservice.NewIPCServer(nil, dir, tok)
	srv.SetTailscaleOps(ops)
	if err := srv.Start(0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Stop(context.Background()) })
	client, err := shareservice.NewIPCClientFromDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	a, _, _ := yieldApp(t)
	restore := appdir.Override(dir)
	a.fileLogger = logger.NewFileLogger(true)
	logDir := appdir.Path("logs")
	restore()
	var opened []string
	a.tsOpenURL = func(u string) error { opened = append(opened, u); return nil }
	a.attachShareServiceClient(client)
	return a, &opened, logDir
}

func readAppLogs(t *testing.T, dir string) string {
	t.Helper()
	var all strings.Builder
	files, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		all.Write(raw)
	}
	return all.String()
}

func opsReturning(result, open string) shareservice.TailscaleOps {
	act := func(o func(string) error) (string, error) {
		if open != "" {
			_ = o(open)
		}
		return result, nil
	}
	return shareservice.TailscaleOps{
		Status: func(context.Context) ncommander.NCShareTailscaleStatus {
			return ncommander.NCShareTailscaleStatus{
				Installed: true, Managed: true, BackendState: "Running", LoggedIn: true,
				TailscaleIPs: []string{"100.64.0.7"}, FunnelAvailable: true,
			}
		},
		Login:  func(_ context.Context, _ string, o func(string) error) (string, error) { return act(o) },
		Funnel: func(_ context.Context, o func(string) error) (string, error) { return act(o) },
		Logout: func(context.Context) error { return nil },
	}
}

func TestAppTailscaleUsesShareService(t *testing.T) {
	a, opened, logDir := serviceApp(t, opsReturning(appTestTSURL, appTestTSURL))
	caps := a.NCGetTunnelCapabilities()
	if !caps.TailscaleViaService || caps.TailscaleServiceState != "" || !caps.TailscaleLoggedIn || caps.TailscaleIP != "100.64.0.7" {
		t.Fatalf("caps = %+v", caps)
	}
	for _, call := range []func() (string, error){
		func() (string, error) { return a.NCLoginTailscale(appTestTSKey) },
		a.NCEnableTailscaleFunnel,
	} {
		if res, err := call(); err != nil || res != appTestTSURL {
			t.Fatalf("res = %q, %v", res, err)
		}
	}
	if len(*opened) != 2 || (*opened)[0] != appTestTSURL {
		t.Fatalf("opened = %v", *opened)
	}
	if err := a.NCLogoutTailscale(); err != nil {
		t.Fatal(err)
	}
	log := readAppLogs(t, logDir)
	if log == "" {
		t.Fatal("no app log")
	}
	if strings.Contains(log, appTestTSKey) || strings.Contains(log, "login.tailscale.com") {
		t.Fatalf("secret in app log: %s", log)
	}
}

func TestAppTailscaleOpensOnlyLoginAddress(t *testing.T) {
	for _, bad := range []string{
		"https://evil.example/a/1",
		"http://login.tailscale.com/a/1",
		"https://login.tailscale.com.evil.example/a/1",
		"https://login.tailscale.com@evil.example/a/1",
		"https://user@login.tailscale.com/a/1",
		"https://login.tailscale.com:8443/a/1",
		"file:///etc/passwd",
		"login.tailscale.com/a/1",
		"https:login.tailscale.com",
		"%zz",
	} {
		a, opened, logDir := serviceApp(t, opsReturning(bad, bad))
		_, e1 := a.NCLoginTailscale("")
		_, e2 := a.NCEnableTailscaleFunnel()
		if e1 == nil || e2 == nil || len(*opened) != 0 {
			t.Errorf("%q: %v %v opened=%v", bad, e1, e2, *opened)
		}
		if log := readAppLogs(t, logDir); strings.Contains(log, bad) {
			t.Errorf("%q written to the app log", bad)
		}
		a.detachShareService()
	}
}

func TestAppTailscaleOlderService(t *testing.T) {
	a, opened, _ := serviceApp(t, shareservice.TailscaleOps{})
	caps := a.NCGetTunnelCapabilities()
	if caps.TailscaleServiceState != "outdated" || !caps.TailscaleViaService || caps.TailscaleLoggedIn {
		t.Fatalf("caps = %+v", caps)
	}
	_, e1 := a.NCLoginTailscale(appTestTSKey)
	_, e2 := a.NCEnableTailscaleFunnel()
	e3 := a.NCLogoutTailscale()
	for i, err := range []error{e1, e2, e3} {
		if !errors.Is(err, shareservice.ErrTailscaleUnsupported) {
			t.Errorf("call %d = %v", i, err)
		}
	}
	if len(*opened) != 0 {
		t.Fatal("opened something")
	}
}

func TestAppTailscaleFailedStatusIsNotLoggedOut(t *testing.T) {
	a, _, _ := serviceApp(t, shareservice.TailscaleOps{})
	// A service that is attached but no longer answers.
	dir := t.TempDir()
	if _, err := shareservice.LoadOrCreateIPCToken(dir); err != nil {
		t.Fatal(err)
	}
	dead, err := shareservice.NewIPCClientFromDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	a.attachShareServiceClient(dead)
	caps := a.NCGetTunnelCapabilities()
	if caps.TailscaleServiceState != "unavailable" || !caps.TailscaleViaService {
		t.Fatalf("caps = %+v", caps)
	}

	busy := opsReturning("", "")
	busy.Status = func(context.Context) ncommander.NCShareTailscaleStatus {
		return ncommander.NCShareTailscaleStatus{BackendState: "Busy"}
	}
	b, _, _ := serviceApp(t, busy)
	if caps := b.NCGetTunnelCapabilities(); caps.TailscaleServiceState != "busy" {
		t.Fatalf("caps = %+v", caps)
	}
}
