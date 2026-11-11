package config

// WP6: "strict_idempotent_create" defaults to ON (absent, null, old
// config.json), an explicit false is kept, and the frontend's auto-save
// (which never sends this backend-only key) does not drop a stored value.

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestWP6_StrictIdempotentSetting_Defaults(t *testing.T) {
	cfg, err := LoadConfigFromPath(filepath.Join(t.TempDir(), "none.json"))
	if err != nil || !cfg.StrictIdempotentCreateEnabled() {
		t.Fatalf("missing file: enabled=%v err=%v", cfg.StrictIdempotentCreateEnabled(), err)
	}
	for body, want := range map[string]bool{
		`{"selected_language":"en"}`:         true,
		`{"strict_idempotent_create":null}`:  true,
		`{"strict_idempotent_create":true}`:  true,
		`{"strict_idempotent_create":false}`: false,
	} {
		cfg, err := LoadConfigFromPath(writeConfigJSON(t, body))
		if err != nil || cfg.StrictIdempotentCreateEnabled() != want {
			t.Fatalf("%s: enabled=%v err=%v, want %v", body, cfg.StrictIdempotentCreateEnabled(), err, want)
		}
	}
	var nilCfg *AppConfig
	if !nilCfg.StrictIdempotentCreateEnabled() {
		t.Fatal("nil config must mean ON")
	}
}

func TestWP6_StrictIdempotentSetting_FrontendSaveKeepsStoredValue(t *testing.T) {
	for _, tc := range []struct {
		name   string
		onDisk *AppConfig
		want   bool
	}{
		{"stored_false", &AppConfig{StrictIdempotentCreate: boolPtr(false)}, false},
		{"stored_true", &AppConfig{StrictIdempotentCreate: boolPtr(true)}, true},
		{"stored_absent", &AppConfig{}, true},
		{"no_config_on_disk", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var incoming AppConfig
			if err := json.Unmarshal([]byte(`{"selected_language":"tr"}`), &incoming); err != nil {
				t.Fatal(err)
			}
			KeepBackendOnlySettings(&incoming, tc.onDisk)
			if incoming.StrictIdempotentCreateEnabled() != tc.want {
				t.Fatalf("after merge = %v, want %v", incoming.StrictIdempotentCreate, tc.want)
			}
		})
	}
	incoming := AppConfig{StrictIdempotentCreate: boolPtr(true)}
	KeepBackendOnlySettings(&incoming, &AppConfig{StrictIdempotentCreate: boolPtr(false)})
	if !incoming.StrictIdempotentCreateEnabled() {
		t.Fatal("an explicitly sent value must not be overwritten")
	}
}
