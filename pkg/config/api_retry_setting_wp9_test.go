package config

// WP9: "api_max_retries" (default 5, 0..10) and "api_max_backoff_seconds"
// (default 32, 1..300) are backend-only settings: absent/null/invalid means
// the default, out-of-range values are clamped, and the frontend's auto-save
// (which never sends these keys) does not drop a stored value.

import (
	"os"
	"path/filepath"
	"testing"
)

func intPtr(v int) *int { return &v }

func TestWP9_APIRetrySettings_DefaultsAndClamp(t *testing.T) {
	cfg, err := LoadConfigFromPath(filepath.Join(t.TempDir(), "none.json"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.APIMaxRetriesValue() != 5 || cfg.APIMaxBackoffSecondsValue() != 32 {
		t.Fatalf("missing file: retries=%d backoff=%d, want 5/32", cfg.APIMaxRetriesValue(), cfg.APIMaxBackoffSecondsValue())
	}
	var nilCfg *AppConfig
	if nilCfg.APIMaxRetriesValue() != 5 || nilCfg.APIMaxBackoffSecondsValue() != 32 {
		t.Fatal("nil config must return the defaults")
	}

	retries := map[string]int{
		`{}`:                       5,
		`{"api_max_retries":null}`: 5,
		`{"api_max_retries":-1}`:   5,
		`{"api_max_retries":0}`:    0,
		`{"api_max_retries":3}`:    3,
		`{"api_max_retries":10}`:   10,
		`{"api_max_retries":99}`:   10,
	}
	backoff := map[string]int{
		`{}`:                               32,
		`{"api_max_backoff_seconds":null}`: 32,
		`{"api_max_backoff_seconds":0}`:    32,
		`{"api_max_backoff_seconds":-5}`:   32,
		`{"api_max_backoff_seconds":1}`:    1,
		`{"api_max_backoff_seconds":60}`:   60,
		`{"api_max_backoff_seconds":300}`:  300,
		`{"api_max_backoff_seconds":9999}`: 300,
	}
	load := func(body string) *AppConfig {
		p := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfigFromPath(p)
		if err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		return cfg
	}
	for body, want := range retries {
		if got := load(body).APIMaxRetriesValue(); got != want {
			t.Errorf("%s: retries=%d, want %d", body, got, want)
		}
	}
	for body, want := range backoff {
		if got := load(body).APIMaxBackoffSecondsValue(); got != want {
			t.Errorf("%s: backoff=%d, want %d", body, got, want)
		}
	}
}

func TestWP9_APIRetrySettings_KeptAcrossSave(t *testing.T) {
	onDisk := &AppConfig{APIMaxRetries: intPtr(2), APIMaxBackoffSeconds: intPtr(90)}

	// The UI payload never carries the keys: the stored values stay.
	incoming := AppConfig{}
	KeepBackendOnlySettings(&incoming, onDisk)
	if incoming.APIMaxRetriesValue() != 2 || incoming.APIMaxBackoffSecondsValue() != 90 {
		t.Fatalf("after merge retries=%v backoff=%v, want 2/90", incoming.APIMaxRetries, incoming.APIMaxBackoffSeconds)
	}

	// An explicit payload value wins over the stored one.
	incoming = AppConfig{APIMaxRetries: intPtr(7), APIMaxBackoffSeconds: intPtr(10)}
	KeepBackendOnlySettings(&incoming, onDisk)
	if incoming.APIMaxRetriesValue() != 7 || incoming.APIMaxBackoffSecondsValue() != 10 {
		t.Fatalf("explicit payload overwritten: %v/%v", *incoming.APIMaxRetries, *incoming.APIMaxBackoffSeconds)
	}

	// Nothing stored: still absent (defaults), not materialized.
	incoming = AppConfig{}
	KeepBackendOnlySettings(&incoming, &AppConfig{})
	if incoming.APIMaxRetries != nil || incoming.APIMaxBackoffSeconds != nil {
		t.Fatal("absent settings must stay absent")
	}
	KeepBackendOnlySettings(&incoming, nil)
	if incoming.APIMaxRetriesValue() != 5 || incoming.APIMaxBackoffSecondsValue() != 32 {
		t.Fatal("nil onDisk must leave the defaults")
	}

	// Round trip through the file.
	p := filepath.Join(t.TempDir(), "config.json")
	if err := SaveConfigToPath(&AppConfig{APIMaxRetries: intPtr(0), APIMaxBackoffSeconds: intPtr(120)}, p); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigFromPath(p)
	if err != nil || cfg.APIMaxRetriesValue() != 0 || cfg.APIMaxBackoffSecondsValue() != 120 {
		t.Fatalf("round trip: retries=%d backoff=%d err=%v", cfg.APIMaxRetriesValue(), cfg.APIMaxBackoffSecondsValue(), err)
	}
}
