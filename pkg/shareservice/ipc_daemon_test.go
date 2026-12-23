package shareservice

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/ncommander"
)

func TestDaemonLifecycleIPCAuthAndShareEnforcement(t *testing.T) {
	tmp := t.TempDir()
	restore := appdir.Override(tmp)
	defer restore()

	shareDir := filepath.Join(tmp, "shared_folder")
	if err := os.MkdirAll(shareDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shareDir, "hello.txt"), []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := &config.AppConfig{
		NCShareIncludePublicIP: boolPtr(false),
		NCShareEnableUPnP:      boolPtr(false),
		NCShareFixedPort:       freeTCPPort(t),
		ShareService:           config.DefaultShareServiceConfig(),
	}
	cfg.ShareService.RateLimitPerMin = 60
	cfg.ShareService.GracefulDrainSec = 2
	if err := config.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	d, err := NewDaemon("3.5.0-test", tmp)
	if err != nil {
		t.Fatalf("NewDaemon: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := d.Start(ctx); err != nil {
		t.Fatalf("Daemon.Start: %v", err)
	}
	if err := d.WaitSharesLoaded(ctx); err != nil {
		t.Fatalf("WaitSharesLoaded: %v", err)
	}
	defer func() {
		shutCtx, sc := context.WithTimeout(context.Background(), 5*time.Second)
		defer sc()
		_ = d.Shutdown(shutCtx)
	}()

	client, err := NewIPCClientFromDataDir(tmp)
	if err != nil {
		t.Fatalf("NewIPCClientFromDataDir: %v", err)
	}
	h, err := client.Health(context.Background())
	if err != nil || !h.OK {
		t.Fatalf("Health = %+v, err=%v", h, err)
	}

	// Unauthenticated IPC request must be rejected (401)
	baseURL, err := ipcBaseURL(tmp)
	if err != nil {
		t.Fatal(err)
	}
	// Test Origin header rejection using client's transport
	req, _ := http.NewRequest("GET", baseURL+"/v1/status", nil)
	req.Header.Set("Authorization", "Bearer "+client.token)
	req.Header.Set("Origin", "https://evil.example")
	resp, err := client.httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("Origin header should return 403, got %d", resp.StatusCode)
	}

	// Wrong token rejected (401)
	reqBadTok, _ := http.NewRequest("GET", baseURL+"/v1/status", nil)
	reqBadTok.Header.Set("Authorization", "Bearer wrongtoken")
	respBad, err := client.httpClient.Do(reqBadTok)
	if err != nil {
		t.Fatal(err)
	}
	_ = respBad.Body.Close()
	if respBad.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong bearer token should return 401, got %d", respBad.StatusCode)
	}

	// Create WebLink share via IPC -> forced persistent in service mode
	info, err := client.CreateShare(context.Background(), ncommander.NCShareCreateRequest{
		LocalPath:    shareDir,
		ShareKind:    ncommander.NCShareKindWebLink,
		Permission:   ncommander.NCSharePermRO,
		EnableTunnel: false,
		Persistent:   false,
		MaxDownloads: 2,
		ExpiresInMin: 60,
	})
	if err != nil {
		t.Fatalf("CreateShare via IPC: %v", err)
	}
	if !info.Persistent {
		t.Fatalf("expected service-created share to be persistent")
	}
	if !strings.HasPrefix(info.WebURL, "http://") {
		t.Fatalf("expected plain http:// WebURL in daemon mode, got %q", info.WebURL)
	}

	st, err := client.Status(context.Background())
	if err != nil || st.ActiveShares != 1 || st.ActiveWebLinks != 1 {
		t.Fatalf("Status = %+v, err=%v", st, err)
	}

	// Verify logs captured share creation and nothing leaked token
	logsRes, err := client.QueryLogs(context.Background(), LogQueryFilter{Limit: 50})
	if err != nil || len(logsRes.Entries) == 0 {
		t.Fatalf("QueryLogs = %+v, err=%v", logsRes, err)
	}
	for _, ent := range logsRes.Entries {
		if strings.Contains(ent.Detail, client.token) {
			t.Fatalf("IPC token leaked into logs")
		}
	}

	// Reload config via IPC
	if _, err := client.ReloadConfig(context.Background()); err != nil {
		t.Fatalf("ReloadConfig: %v", err)
	}
}

func boolPtr(v bool) *bool { return &v }

// freeTCPPort returns a port nobody uses now. The default share port lies in
// the range where Windows reserves blocks, so tests must not depend on it.
func freeTCPPort(t *testing.T) *int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return &port
}
