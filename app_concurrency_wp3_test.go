package main

// WP3 (plan §8-D1): the UI-managed "concurrency_mode" setting reaches the
// NCommander engine on save, survives a payload without it (older frontend)
// and defaults to "fixed".

import (
	"os"
	"path/filepath"
	"testing"

	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/ncommander"
)

func TestWP3_SaveConfig_ConcurrencyMode(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(filepath.Dir(exe), config.ConfigFileName)
	if _, err := os.Stat(cfgPath); err == nil {
		t.Skipf("refusing to overwrite an existing %s", cfgPath)
	}
	t.Cleanup(func() { _ = os.Remove(cfgPath) })

	a := &App{ncManager: ncommander.NewManager(nil, nil, nil)}
	if got := a.ncManager.ConcurrencyMode(); got != config.ConcurrencyModeFixed {
		t.Fatalf("default engine mode %q, want fixed", got)
	}

	if err := a.SaveConfig(config.AppConfig{ConcurrentWorkers: 12, ConcurrencyMode: "auto"}); err != nil {
		t.Fatal(err)
	}
	if got := a.ncManager.ConcurrencyMode(); got != config.ConcurrencyModeAuto {
		t.Fatalf("engine mode after saving auto = %q", got)
	}
	disk, err := config.LoadConfig()
	if err != nil || disk.ConcurrencyMode != config.ConcurrencyModeAuto || disk.ConcurrentWorkers != 12 {
		t.Fatalf("stored mode %q workers %d (err %v)", disk.ConcurrencyMode, disk.ConcurrentWorkers, err)
	}

	// An older frontend omits the key: the stored "auto" stays.
	if err := a.SaveConfig(config.AppConfig{ConcurrentWorkers: 8}); err != nil {
		t.Fatal(err)
	}
	if disk, _ := config.LoadConfig(); disk.ConcurrencyMode != config.ConcurrencyModeAuto {
		t.Fatalf("payload without concurrency_mode reset it to %q", disk.ConcurrencyMode)
	}
	if got := a.ncManager.ConcurrencyMode(); got != config.ConcurrencyModeAuto {
		t.Fatalf("engine mode %q", got)
	}

	// Unknown values are stored and applied as "fixed".
	if err := a.SaveConfig(config.AppConfig{ConcurrencyMode: "turbo"}); err != nil {
		t.Fatal(err)
	}
	if disk, _ := config.LoadConfig(); disk.ConcurrencyMode != config.ConcurrencyModeFixed {
		t.Fatalf("unknown mode stored as %q", disk.ConcurrencyMode)
	}
	if got := a.ncManager.ConcurrencyMode(); got != config.ConcurrencyModeFixed {
		t.Fatalf("engine mode %q, want fixed", got)
	}
	if concurrencyModeOf(nil, nil) != config.ConcurrencyModeFixed || concurrencyModeOf(&config.AppConfig{ConcurrencyMode: "auto"}, os.ErrNotExist) != config.ConcurrencyModeFixed {
		t.Fatal("concurrencyModeOf must fall back to fixed without a usable config")
	}
}
