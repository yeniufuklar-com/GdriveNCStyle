package config

// WP7 / plan §8-D3: "cleanup_empty_created_dirs" defaults to ON, also for an
// old config.json without the key, and survives the frontend's auto-save
// (which builds its config object from scratch and never sends this key).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeConfigJSON(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestWP7_CleanupSetting_Defaults(t *testing.T) {
	t.Run("missing_file", func(t *testing.T) {
		cfg, err := LoadConfigFromPath(filepath.Join(t.TempDir(), "none.json"))
		if err != nil || !cfg.CleanupEmptyCreatedDirsEnabled() {
			t.Fatalf("enabled=%v err=%v, want true", cfg.CleanupEmptyCreatedDirsEnabled(), err)
		}
	})
	t.Run("old_config_without_key", func(t *testing.T) {
		cfg, err := LoadConfigFromPath(writeConfigJSON(t, `{"selected_language":"en","concurrent_workers":4}`))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.CleanupEmptyCreatedDirs == nil || !*cfg.CleanupEmptyCreatedDirs || !cfg.CleanupEmptyCreatedDirsEnabled() {
			t.Fatalf("old config.json must default to ON, got %v", cfg.CleanupEmptyCreatedDirs)
		}
	})
	t.Run("explicit_false", func(t *testing.T) {
		cfg, err := LoadConfigFromPath(writeConfigJSON(t, `{"cleanup_empty_created_dirs":false}`))
		if err != nil || cfg.CleanupEmptyCreatedDirsEnabled() {
			t.Fatalf("explicit false lost (err=%v)", err)
		}
	})
	t.Run("explicit_true", func(t *testing.T) {
		cfg, err := LoadConfigFromPath(writeConfigJSON(t, `{"cleanup_empty_created_dirs":true}`))
		if err != nil || !cfg.CleanupEmptyCreatedDirsEnabled() {
			t.Fatalf("explicit true lost (err=%v)", err)
		}
	})
	t.Run("explicit_null", func(t *testing.T) {
		cfg, err := LoadConfigFromPath(writeConfigJSON(t, `{"cleanup_empty_created_dirs":null}`))
		if err != nil || cfg.CleanupEmptyCreatedDirs == nil || !cfg.CleanupEmptyCreatedDirsEnabled() {
			t.Fatalf("null must mean the default ON (err=%v)", err)
		}
	})
	t.Run("nil_config", func(t *testing.T) {
		var c *AppConfig
		if !c.CleanupEmptyCreatedDirsEnabled() {
			t.Fatal("nil config must mean the default ON")
		}
	})
}

func TestWP7_CleanupSetting_SaveLoadRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	cfg, _ := LoadConfigFromPath(p)
	off := false
	cfg.CleanupEmptyCreatedDirs = &off
	if err := SaveConfigToPath(cfg, p); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	var m map[string]interface{}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if v, ok := m["cleanup_empty_created_dirs"]; !ok || v != false {
		t.Fatalf("saved value = %v (present %v), want false", v, ok)
	}
	back, err := LoadConfigFromPath(p)
	if err != nil || back.CleanupEmptyCreatedDirsEnabled() {
		t.Fatalf("false not preserved across save/load (err=%v)", err)
	}
}

// The frontend (settings.js executeSaveConfig) sends a fresh object without
// this key; Wails unmarshals it into AppConfig. The stored value must win.
func TestWP7_CleanupSetting_FrontendSaveKeepsStoredValue(t *testing.T) {
	frontendPayload := `{"selected_language":"tr","concurrent_workers":6,"max_speed_mbps":0}`
	for _, tc := range []struct {
		name   string
		onDisk *AppConfig
		want   bool
	}{
		{"stored_false", &AppConfig{CleanupEmptyCreatedDirs: boolPtr(false)}, false},
		{"stored_true", &AppConfig{CleanupEmptyCreatedDirs: boolPtr(true)}, true},
		{"stored_absent", &AppConfig{}, true},
		{"no_config_on_disk", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var incoming AppConfig
			if err := json.Unmarshal([]byte(frontendPayload), &incoming); err != nil {
				t.Fatal(err)
			}
			if incoming.CleanupEmptyCreatedDirs != nil {
				t.Fatal("absent key must decode as nil (told apart from false)")
			}
			KeepBackendOnlySettings(&incoming, tc.onDisk)
			if incoming.CleanupEmptyCreatedDirs == nil || *incoming.CleanupEmptyCreatedDirs != tc.want {
				t.Fatalf("after merge = %v, want %v", incoming.CleanupEmptyCreatedDirs, tc.want)
			}
		})
	}
	// A value that is present in the incoming config is kept as sent.
	incoming := AppConfig{CleanupEmptyCreatedDirs: boolPtr(false)}
	KeepBackendOnlySettings(&incoming, &AppConfig{CleanupEmptyCreatedDirs: boolPtr(true)})
	if *incoming.CleanupEmptyCreatedDirs {
		t.Fatal("an explicitly sent value must not be overwritten")
	}
	KeepBackendOnlySettings(nil, nil) // must not panic
}
