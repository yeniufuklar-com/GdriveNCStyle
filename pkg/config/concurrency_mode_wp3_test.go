package config

// WP3 / plan §8-D1: "concurrency_mode" ("fixed" | "auto") defaults to
// "fixed", also for an old config.json without the key; unknown values fall
// back to "fixed"; the UI manages and saves it (a payload without the key —
// an older frontend — keeps the stored value).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWP3_ConcurrencyMode_Defaults(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"old_config_without_key", `{"selected_language":"en","concurrent_workers":4}`, ConcurrencyModeFixed},
		{"explicit_auto", `{"concurrency_mode":"auto"}`, ConcurrencyModeAuto},
		{"explicit_fixed", `{"concurrency_mode":"fixed"}`, ConcurrencyModeFixed},
		{"case_and_space", `{"concurrency_mode":" AUTO "}`, ConcurrencyModeAuto},
		{"unknown_value", `{"concurrency_mode":"turbo"}`, ConcurrencyModeFixed},
		{"empty_value", `{"concurrency_mode":""}`, ConcurrencyModeFixed},
		{"null_value", `{"concurrency_mode":null}`, ConcurrencyModeFixed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := LoadConfigFromPath(writeConfigJSON(t, tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.ConcurrencyMode != tc.want {
				t.Fatalf("concurrency_mode = %q, want %q", cfg.ConcurrencyMode, tc.want)
			}
		})
	}
	cfg, err := LoadConfigFromPath(filepath.Join(t.TempDir(), "none.json"))
	if err != nil || cfg.ConcurrencyMode != ConcurrencyModeFixed {
		t.Fatalf("missing file: %q (err %v), want fixed", cfg.ConcurrencyMode, err)
	}
	if NormalizeConcurrencyMode("Auto") != ConcurrencyModeAuto || NormalizeConcurrencyMode("x") != ConcurrencyModeFixed {
		t.Fatal("NormalizeConcurrencyMode")
	}
}

func TestWP3_ConcurrencyMode_SaveLoadRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	cfg, _ := LoadConfigFromPath(p)
	cfg.ConcurrencyMode = ConcurrencyModeAuto
	if err := SaveConfigToPath(cfg, p); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	var m map[string]interface{}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m["concurrency_mode"] != "auto" {
		t.Fatalf("saved concurrency_mode = %v", m["concurrency_mode"])
	}
	back, err := LoadConfigFromPath(p)
	if err != nil || back.ConcurrencyMode != ConcurrencyModeAuto {
		t.Fatalf("auto not preserved (got %q, err %v)", back.ConcurrencyMode, err)
	}
	// The worker count (cap in auto mode) is unaffected.
	if back.ConcurrentWorkers != cfg.ConcurrentWorkers {
		t.Fatalf("concurrent_workers changed: %d -> %d", cfg.ConcurrentWorkers, back.ConcurrentWorkers)
	}
}

// The current frontend sends concurrency_mode; an older one (or any caller)
// that omits it must not reset a stored "auto" to "fixed".
func TestWP3_ConcurrencyMode_PayloadMerge(t *testing.T) {
	var sent AppConfig
	_ = json.Unmarshal([]byte(`{"concurrent_workers":12,"concurrency_mode":"auto"}`), &sent)
	KeepBackendOnlySettings(&sent, &AppConfig{ConcurrencyMode: ConcurrencyModeFixed})
	if sent.ConcurrencyMode != ConcurrencyModeAuto {
		t.Fatalf("sent value overwritten: %q", sent.ConcurrencyMode)
	}
	var old AppConfig
	_ = json.Unmarshal([]byte(`{"concurrent_workers":12}`), &old)
	KeepBackendOnlySettings(&old, &AppConfig{ConcurrencyMode: ConcurrencyModeAuto})
	if old.ConcurrencyMode != ConcurrencyModeAuto {
		t.Fatalf("absent key must keep the stored auto, got %q", old.ConcurrencyMode)
	}
	var none AppConfig
	KeepBackendOnlySettings(&none, nil)
	if none.ConcurrencyMode != ConcurrencyModeFixed {
		t.Fatalf("absent everywhere must be fixed, got %q", none.ConcurrencyMode)
	}
}
