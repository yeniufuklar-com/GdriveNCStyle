package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestShareServiceConfigDefaultsAndClamping(t *testing.T) {
	cfg := &ShareServiceConfig{
		RestartDelaySec:     999,
		GracefulDrainSec:    1,
		IPCPort:             70000,
		RateLimitPerMin:     -5,
		BruteForceThreshold: 1,
		BruteForceBanMin:    9999,
		TunnelWatchdogSec:   2,
		LogLevel:            "DEBUG",
		LogRetentionDays:    999,
		LogMaxSizeMB:        500,
		SMTPPort:            99999,
		SMTPSecurity:        "TLS",
		ReportSchedule:      "invalid",
		ReportTimeHHMM:      "bad",
		ReportWeekday:       9,
		ReportIntervalHours: 500,
		AttachLogMaxKB:      10,
		AlertCooldownMin:    5000,
		IPAllowlist:         []string{" 192.168.1.0/24 ", "", "192.168.1.0/24"},
	}

	NormalizeShareServiceConfig(cfg)

	if cfg.RestartDelaySec != 300 {
		t.Fatalf("RestartDelaySec = %d, want 300", cfg.RestartDelaySec)
	}
	if cfg.GracefulDrainSec != 2 {
		t.Fatalf("GracefulDrainSec = %d, want 2", cfg.GracefulDrainSec)
	}
	if cfg.IPCPort != 0 {
		t.Fatalf("IPCPort = %d, want 0", cfg.IPCPort)
	}
	if cfg.RateLimitPerMin != 0 {
		t.Fatalf("RateLimitPerMin = %d, want 0", cfg.RateLimitPerMin)
	}
	if cfg.BruteForceThreshold != 3 {
		t.Fatalf("BruteForceThreshold = %d, want 3", cfg.BruteForceThreshold)
	}
	if cfg.BruteForceBanMin != 1440 {
		t.Fatalf("BruteForceBanMin = %d, want 1440", cfg.BruteForceBanMin)
	}
	if cfg.TunnelWatchdogSec != 10 {
		t.Fatalf("TunnelWatchdogSec = %d, want 10", cfg.TunnelWatchdogSec)
	}
	if cfg.LogLevel != "debug" {
		t.Fatalf("LogLevel = %q, want debug", cfg.LogLevel)
	}
	if cfg.LogRetentionDays != 365 || cfg.LogMaxSizeMB != 200 {
		t.Fatalf("Log retention/size = %d/%d, want 365/200", cfg.LogRetentionDays, cfg.LogMaxSizeMB)
	}
	if cfg.SMTPPort != 65535 || cfg.SMTPSecurity != "tls" {
		t.Fatalf("SMTP = %d/%s, want 65535/tls", cfg.SMTPPort, cfg.SMTPSecurity)
	}
	if cfg.ReportSchedule != "daily" || cfg.ReportTimeHHMM != "09:00" || cfg.ReportWeekday != 1 || cfg.ReportIntervalHours != 168 {
		t.Fatalf("Report settings mismatch: %+v", cfg)
	}
	if cfg.AttachLogMaxKB != 64 || cfg.AlertCooldownMin != 1440 {
		t.Fatalf("Attach/Cooldown mismatch: %d/%d", cfg.AttachLogMaxKB, cfg.AlertCooldownMin)
	}
	if len(cfg.IPAllowlist) != 1 || cfg.IPAllowlist[0] != "192.168.1.0/24" {
		t.Fatalf("IPAllowlist = %v, want [192.168.1.0/24]", cfg.IPAllowlist)
	}
}

func TestShareServiceSMTPPasswordEncryptionAndPreservation(t *testing.T) {
	tmp := t.TempDir()
	origKeyFn := masterKeyPathFn
	masterKeyPathFn = func() string { return filepath.Join(tmp, ".master_key") }
	defer func() { masterKeyPathFn = origKeyFn }()

	cfgPath := filepath.Join(tmp, "config.json")
	cfg := &AppConfig{
		ShareService: DefaultShareServiceConfig(),
	}
	cfg.ShareService.MailEnabled = true
	cfg.ShareService.SMTPHost = "smtp.example.com"
	cfg.ShareService.SMTPPassword = "super-secret-app-password"

	if err := SaveConfigToPath(cfg, cfgPath); err != nil {
		t.Fatalf("SaveConfigToPath: %v", err)
	}

	onDisk, err := LoadConfigFromPath(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfigFromPath: %v", err)
	}
	if !strings.HasPrefix(onDisk.ShareService.SMTPPassword, EncryptedPrefix) {
		t.Fatalf("expected encrypted SMTP password on disk, got %q", onDisk.ShareService.SMTPPassword)
	}
	plain, err := onDisk.ShareService.DecryptSMTPPassword()
	if err != nil || plain != "super-secret-app-password" {
		t.Fatalf("DecryptSMTPPassword = %q, %v", plain, err)
	}

	// SanitizeForUI must never expose encrypted or plaintext password
	uiCopy := onDisk.ShareService.Clone()
	uiCopy.SanitizeForUI()
	if uiCopy.SMTPPassword != "" || !uiCopy.SMTPPasswordSet {
		t.Fatalf("SanitizeForUI leaked password or missed flag: %+v", uiCopy)
	}

	// Saving again with empty/masked password preserves disk secret
	incoming := &AppConfig{
		ShareService: uiCopy,
	}
	KeepBackendOnlySettings(incoming, onDisk)
	if incoming.ShareService.SMTPPassword != onDisk.ShareService.SMTPPassword {
		t.Fatalf("expected preserved encrypted password")
	}

	// ClearSMTPPassword wipes secret
	incoming.ShareService.ClearSMTPPassword = true
	KeepBackendOnlySettings(incoming, onDisk)
	if incoming.ShareService.SMTPPassword != "" {
		t.Fatalf("expected cleared password, got %q", incoming.ShareService.SMTPPassword)
	}
}
