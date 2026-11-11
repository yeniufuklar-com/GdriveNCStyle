package config

// WP4: "daily_upload_soft_limit_gb" (GiB per rolling 24 h, default 700,
// 0 = off) is a config.json-only setting: absent means the default, an
// explicit 0 is kept, and the frontend's auto-save never drops it.

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestWP4_DailySoftLimit_Defaults(t *testing.T) {
	gib := int64(1) << 30
	for _, tc := range []struct {
		name string
		body string
		want int64
	}{
		{"old_config_without_key", `{"selected_language":"en"}`, 700 * gib},
		{"explicit_zero_is_off", `{"daily_upload_soft_limit_gb":0}`, 0},
		{"explicit_value", `{"daily_upload_soft_limit_gb":350}`, 350 * gib},
		{"negative_means_default", `{"daily_upload_soft_limit_gb":-5}`, 700 * gib},
		{"null_means_default", `{"daily_upload_soft_limit_gb":null}`, 700 * gib},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := LoadConfigFromPath(writeConfigJSON(t, tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.DailyUploadSoftLimitBytes(); got != tc.want {
				t.Fatalf("limit = %d, want %d", got, tc.want)
			}
		})
	}
	cfg, _ := LoadConfigFromPath(filepath.Join(t.TempDir(), "none.json"))
	if cfg.DailyUploadSoftLimitBytes() != 700*gib {
		t.Fatal("missing config.json must use the default 700 GiB")
	}
	var nilCfg *AppConfig
	if nilCfg.DailyUploadSoftLimitBytes() != 700*gib {
		t.Fatal("nil config must use the default")
	}
}

func TestWP4_DailySoftLimit_FrontendSaveKeepsStoredValue(t *testing.T) {
	var incoming AppConfig
	if err := json.Unmarshal([]byte(`{"selected_language":"tr","concurrency_mode":"fixed"}`), &incoming); err != nil {
		t.Fatal(err)
	}
	zero := 0
	KeepBackendOnlySettings(&incoming, &AppConfig{DailyUploadSoftLimitGB: &zero})
	if incoming.DailyUploadSoftLimitGB == nil || *incoming.DailyUploadSoftLimitGB != 0 {
		t.Fatalf("stored 0 (off) must survive the UI save, got %v", incoming.DailyUploadSoftLimitGB)
	}
	var fresh AppConfig
	KeepBackendOnlySettings(&fresh, nil)
	if fresh.DailyUploadSoftLimitBytes() != 700<<30 {
		t.Fatal("no stored value: default")
	}
}

// WP4 review: "storage_space_guard" (default on) turns the free space guard
// and the pre-flight storage check off; config.json only, kept on UI saves.
func TestWP4_StorageSpaceGuardSetting(t *testing.T) {
	for _, tc := range []struct {
		body string
		want bool
	}{
		{`{}`, true},
		{`{"storage_space_guard":false}`, false},
		{`{"storage_space_guard":true}`, true},
		{`{"storage_space_guard":null}`, true},
	} {
		cfg, err := LoadConfigFromPath(writeConfigJSON(t, tc.body))
		if err != nil || cfg.StorageSpaceGuardEnabled() != tc.want {
			t.Fatalf("%s: enabled=%v err=%v, want %v", tc.body, cfg.StorageSpaceGuardEnabled(), err, tc.want)
		}
	}
	var nilCfg *AppConfig
	if !nilCfg.StorageSpaceGuardEnabled() {
		t.Fatal("nil config: default on")
	}
	var incoming AppConfig
	_ = json.Unmarshal([]byte(`{"selected_language":"tr"}`), &incoming)
	off := false
	KeepBackendOnlySettings(&incoming, &AppConfig{StorageSpaceGuard: &off})
	if incoming.StorageSpaceGuardEnabled() {
		t.Fatal("stored false must survive the UI save")
	}
}
