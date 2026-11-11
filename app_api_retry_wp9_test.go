package main

// WP9: "api_max_retries" / "api_max_backoff_seconds" (config.json only)
// reach the Google API transport on save and survive a UI payload without
// them.

import (
	"os"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/gdrive"
)

func TestWP9_SaveConfig_APIRetryLimits(t *testing.T) {
	cfgPath := appdir.Path(config.ConfigFileName)
	if _, err := os.Stat(cfgPath); err == nil {
		t.Skipf("refusing to overwrite an existing %s", cfgPath)
	}
	t.Cleanup(func() {
		_ = os.Remove(cfgPath)
		gdrive.SetAPIRetryLimits(gdrive.DefaultAPIMaxRetries, gdrive.DefaultAPIMaxBackoff)
	})

	a := &App{}
	r, b := 3, 90
	if err := a.SaveConfig(config.AppConfig{APIMaxRetries: &r, APIMaxBackoffSeconds: &b}); err != nil {
		t.Fatal(err)
	}
	if gr, gb := gdrive.APIRetryLimits(); gr != 3 || gb != 90*time.Second {
		t.Fatalf("applied %d/%v, want 3/90s", gr, gb)
	}

	// The UI never sends these keys: stored values stay and stay applied.
	if err := a.SaveConfig(config.AppConfig{ConcurrentWorkers: 8}); err != nil {
		t.Fatal(err)
	}
	disk, err := config.LoadConfig()
	if err != nil || disk.APIMaxRetriesValue() != 3 || disk.APIMaxBackoffSecondsValue() != 90 {
		t.Fatalf("stored %v/%v (err %v)", disk.APIMaxRetries, disk.APIMaxBackoffSeconds, err)
	}
	if gr, gb := gdrive.APIRetryLimits(); gr != 3 || gb != 90*time.Second {
		t.Fatalf("after UI save applied %d/%v, want 3/90s", gr, gb)
	}

	// Out-of-range values are clamped when applied.
	r, b = 50, 5000
	if err := a.SaveConfig(config.AppConfig{APIMaxRetries: &r, APIMaxBackoffSeconds: &b}); err != nil {
		t.Fatal(err)
	}
	if gr, gb := gdrive.APIRetryLimits(); gr != 10 || gb != 300*time.Second {
		t.Fatalf("clamped %d/%v, want 10/300s", gr, gb)
	}
}
