package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/ncommander"
	"gdrive_mirror_wails/pkg/shareservice"
)

func TestAppShareServiceConfigSanitizationAndIPCDirectDelegation(t *testing.T) {
	tmp := t.TempDir()
	restore := appdir.Override(tmp)
	defer restore()

	shareDir := filepath.Join(tmp, "shared")
	if err := os.MkdirAll(shareDir, 0o755); err != nil {
		t.Fatal(err)
	}

	app := NewApp()
	defer app.detachShareService()

	// SaveConfig encrypts SMTP password; GetConfig never leaks it
	cfg := &config.AppConfig{
		NCShareIncludePublicIP: boolPtr(false),
		NCShareEnableUPnP:      boolPtr(false),
		NCShareFixedPort:       freeTCPPort(t),
		ShareService:           config.DefaultShareServiceConfig(),
	}
	cfg.ShareService.MailEnabled = true
	cfg.ShareService.SMTPHost = "smtp.example.com"
	cfg.ShareService.SMTPPassword = "top-secret-smtp-password"

	if err := app.SaveConfig(*cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	uiCfg, err := app.GetConfig()
	if err != nil {
		t.Fatalf("GetConfig: %v", err)
	}
	if uiCfg.ShareService == nil || uiCfg.ShareService.SMTPPassword != "" || !uiCfg.ShareService.SMTPPasswordSet {
		t.Fatalf("GetConfig leaked or lost SMTP password state: %+v", uiCfg.ShareService)
	}

	// Re-saving UI-sanitized config must preserve encrypted password on disk
	if err := app.SaveConfig(*uiCfg); err != nil {
		t.Fatalf("second SaveConfig: %v", err)
	}
	rawCfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(rawCfg.ShareService.SMTPPassword, config.EncryptedPrefix) {
		t.Fatalf("expected encrypted password preserved on disk, got %q", rawCfg.ShareService.SMTPPassword)
	}

	// Start real daemon and attach app via IPC
	d, err := shareservice.NewDaemon("3.5.0-test", tmp)
	if err != nil {
		t.Fatalf("NewDaemon: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := d.Start(ctx); err != nil {
		t.Fatalf("Daemon.Start: %v", err)
	}
	defer func() {
		scCtx, sc := context.WithTimeout(context.Background(), 5*time.Second)
		defer sc()
		_ = d.Shutdown(scCtx)
	}()

	if !app.tryAttachShareService() {
		t.Fatalf("tryAttachShareService failed")
	}

	created, err := app.NCCreateLocalShare(ncommander.NCShareCreateRequest{
		LocalPath:    shareDir,
		ShareKind:    ncommander.NCShareKindWebLink,
		Permission:   ncommander.NCSharePermRO,
		EnableTunnel: false,
	})
	if err != nil {
		t.Fatalf("NCCreateLocalShare via service: %v", err)
	}
	if !created.Persistent {
		t.Fatalf("expected service-created share to be persistent")
	}

	shares, err := app.NCGetLocalShares()
	if err != nil || len(shares) != 1 || shares[0].ShareID != created.ShareID {
		t.Fatalf("NCGetLocalShares = %+v, err=%v", shares, err)
	}

	logsRes, err := app.GetShareServiceLogs(shareservice.LogQueryFilter{Limit: 20})
	if err != nil || len(logsRes.Entries) == 0 {
		t.Fatalf("GetShareServiceLogs = %+v, err=%v", logsRes, err)
	}

	if err := app.NCStopLocalShare(created.ShareID); err != nil {
		t.Fatalf("NCStopLocalShare: %v", err)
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
