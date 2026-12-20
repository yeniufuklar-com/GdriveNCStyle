package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCloudRelayConfigRoundTripAndEncryption(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")

	cfg := &AppConfig{
		SelectedLanguage: "tr",
		CloudRelay: &CloudRelayConfig{
			Enabled:                true,
			Provider:               "RCLONE_DAEMON",
			EndpointURL:            "  https://35.196.74.16:5572/  ",
			Username:               "  rcadmin  ",
			Password:               "super-secret-pass",
			CACertPEM:              "  LS0tLS1CRUdJTiBDRVJUSUZJQ0FURS0tLS0t  ",
			MaxConcurrentTransfers: 99,
			FTPSAllowSelfSigned:    true,
		},
	}

	if err := SaveConfigToPath(cfg, cfgPath); err != nil {
		t.Fatalf("SaveConfigToPath failed: %v", err)
	}

	loaded, err := LoadConfigFromPath(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfigFromPath failed: %v", err)
	}
	if loaded.CloudRelay == nil {
		t.Fatal("expected CloudRelay to be present")
	}
	r := loaded.CloudRelay
	if !r.Enabled {
		t.Error("expected Enabled to be true")
	}
	if r.Provider != CloudRelayProviderRcloneDaemon {
		t.Errorf("Provider = %q, want %q", r.Provider, CloudRelayProviderRcloneDaemon)
	}
	if r.EndpointURL != "https://35.196.74.16:5572" {
		t.Errorf("EndpointURL = %q, want trailing slash trimmed", r.EndpointURL)
	}
	if r.Username != "rcadmin" {
		t.Errorf("Username = %q, want rcadmin", r.Username)
	}
	if !strings.HasPrefix(r.Password, EncryptedPrefix) {
		t.Errorf("Password was not encrypted on disk: %q", r.Password)
	}
	plain, err := r.DecryptPassword()
	if err != nil {
		t.Fatalf("DecryptPassword failed: %v", err)
	}
	if plain != "super-secret-pass" {
		t.Errorf("DecryptPassword = %q, want super-secret-pass", plain)
	}
	if r.MaxConcurrentTransfers != MaxCloudRelayMaxConcurrent {
		t.Errorf("MaxConcurrentTransfers = %d, want clamped %d", r.MaxConcurrentTransfers, MaxCloudRelayMaxConcurrent)
	}
	if !r.FTPSAllowSelfSigned {
		t.Error("expected FTPSAllowSelfSigned to be true")
	}

	// SanitizeForUI removes secret while flagging PasswordSet
	uiCopy := r.Clone()
	uiCopy.SanitizeForUI()
	if uiCopy.Password != "" {
		t.Errorf("SanitizeForUI left Password non-empty: %q", uiCopy.Password)
	}
	if !uiCopy.PasswordSet {
		t.Error("expected PasswordSet to be true after SanitizeForUI")
	}
}

func TestCloudRelayKeepBackendOnlySettings(t *testing.T) {
	onDisk := &AppConfig{
		CloudRelay: &CloudRelayConfig{
			Enabled:                true,
			Provider:               CloudRelayProviderRcloneDaemon,
			EndpointURL:            "https://example.com:5572",
			Username:               "rcadmin",
			Password:               EncryptedPrefix + "opaque-cipher",
			MaxConcurrentTransfers: 3,
		},
	}

	// 1. UI sends nil CloudRelay -> preserved from disk
	cfgNil := &AppConfig{}
	KeepBackendOnlySettings(cfgNil, onDisk)
	if cfgNil.CloudRelay == nil || cfgNil.CloudRelay.Password != onDisk.CloudRelay.Password {
		t.Fatalf("expected nil CloudRelay to be preserved from onDisk, got %+v", cfgNil.CloudRelay)
	}

	// 2. UI sends blank password -> preserved from disk
	cfgBlank := &AppConfig{
		CloudRelay: &CloudRelayConfig{
			Enabled:  true,
			Password: "",
		},
	}
	KeepBackendOnlySettings(cfgBlank, onDisk)
	if cfgBlank.CloudRelay.Password != onDisk.CloudRelay.Password {
		t.Errorf("expected blank password update to preserve stored password")
	}

	// 3. UI sends masked password -> preserved from disk
	cfgMasked := &AppConfig{
		CloudRelay: &CloudRelayConfig{
			Enabled:  true,
			Password: "********",
		},
	}
	KeepBackendOnlySettings(cfgMasked, onDisk)
	if cfgMasked.CloudRelay.Password != onDisk.CloudRelay.Password {
		t.Errorf("expected masked password update to preserve stored password")
	}

	// 4. UI requests clear password -> cleared
	cfgClear := &AppConfig{
		CloudRelay: &CloudRelayConfig{
			Enabled:       true,
			Password:      "",
			ClearPassword: true,
		},
	}
	KeepBackendOnlySettings(cfgClear, onDisk)
	if cfgClear.CloudRelay.Password != "" {
		t.Errorf("expected ClearPassword to wipe password, got %q", cfgClear.CloudRelay.Password)
	}
	if cfgClear.CloudRelay.ClearPassword {
		t.Error("expected ClearPassword flag to be reset after applying")
	}
}

func TestCloudRelayDefaultsAndClamping(t *testing.T) {
	c := &CloudRelayConfig{
		Provider:               "unknown",
		MaxConcurrentTransfers: 0,
	}
	NormalizeCloudRelayConfig(c)
	if c.Provider != CloudRelayProviderRcloneDaemon {
		t.Errorf("Provider = %q, want %q", c.Provider, CloudRelayProviderRcloneDaemon)
	}
	if c.MaxConcurrentTransfers != DefaultCloudRelayMaxConcurrent {
		t.Errorf("MaxConcurrentTransfers = %d, want %d", c.MaxConcurrentTransfers, DefaultCloudRelayMaxConcurrent)
	}

	c2 := &CloudRelayConfig{
		Provider:               CloudRelayProviderCloudRunJobs,
		MaxConcurrentTransfers: -5,
	}
	NormalizeCloudRelayConfig(c2)
	if c2.Provider != CloudRelayProviderCloudRunJobs {
		t.Errorf("Provider = %q, want %q", c2.Provider, CloudRelayProviderCloudRunJobs)
	}
	if c2.MaxConcurrentTransfers != MinCloudRelayMaxConcurrent {
		t.Errorf("MaxConcurrentTransfers = %d, want %d", c2.MaxConcurrentTransfers, MinCloudRelayMaxConcurrent)
	}
}

func TestCloudRelayConfig_RelayServerAndSupervisorToken(t *testing.T) {
	c := &CloudRelayConfig{
		Enabled:         true,
		Provider:        "relay_server",
		ClientID:        "  pc-123  ",
		ClientName:      "  Office PC  ",
		SupervisorToken: "v1.secret.sig",
	}
	NormalizeCloudRelayConfig(c)
	if c.Provider != CloudRelayProviderRelayServer {
		t.Fatalf("Provider = %q, want %q", c.Provider, CloudRelayProviderRelayServer)
	}
	if c.ClientID != "pc-123" || c.ClientName != "Office PC" {
		t.Fatalf("unexpected trimmed client identity: %+v", c)
	}

	c.SanitizeForUI()
	if !c.SupervisorActive || c.SupervisorToken != "" {
		t.Fatalf("expected SupervisorActive=true and cleared token after SanitizeForUI, got %+v", c)
	}
}
