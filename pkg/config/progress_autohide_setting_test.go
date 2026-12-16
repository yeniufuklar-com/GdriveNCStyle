package config

// "progress_auto_hide_sec" is managed by the UI (settings.js sends it on
// every save) and normalised there: a stored 0 means "not set yet" and the
// frontend shows the default (8 s); -1 means off.

import (
	"path/filepath"
	"testing"
)

func TestProgressAutoHide_OldConfigWithoutKeyIsZero(t *testing.T) {
	cfg, err := LoadConfigFromPath(writeConfigJSON(t, `{"selected_language":"en"}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ProgressAutoHideSec != 0 {
		t.Fatalf("ProgressAutoHideSec = %d, want 0 (frontend default)", cfg.ProgressAutoHideSec)
	}
}

func TestProgressAutoHide_SaveLoadRoundTrip(t *testing.T) {
	for _, want := range []int{-1, 30} {
		p := filepath.Join(t.TempDir(), "config.json")
		cfg, _ := LoadConfigFromPath(p)
		cfg.ProgressAutoHideSec = want
		if err := SaveConfigToPath(cfg, p); err != nil {
			t.Fatal(err)
		}
		back, err := LoadConfigFromPath(p)
		if err != nil || back.ProgressAutoHideSec != want {
			t.Fatalf("round trip %d: got %d err=%v", want, back.ProgressAutoHideSec, err)
		}
	}
}
