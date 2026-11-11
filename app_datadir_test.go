package main

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/pkg/logger"
)

// useReadOnlyExeDirLayout simulates an installed Linux copy (.deb /usr/bin,
// AppImage mount): the executable's directory is not writable, so the real
// resolver must pick <XDG_CONFIG_HOME>/GDriveTools. HOME/XDG_CONFIG_HOME
// point at temp dirs; the resolution is installed as the process-wide data
// directory for the duration of the test.
func useReadOnlyExeDirLayout(t *testing.T) (exeDir, dataDir string) {
	t.Helper()
	if goruntime.GOOS == "windows" || goruntime.GOOS == "darwin" {
		t.Skip("XDG fallback only")
	}
	if os.Geteuid() == 0 {
		t.Skip("root can write to read-only directories")
	}
	exeDir = t.TempDir()
	if err := os.Chmod(exeDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(exeDir, 0o755) })
	if appdir.ProbeWritable(exeDir) {
		t.Skip("cannot make a non-writable directory on this filesystem")
	}
	t.Setenv("HOME", t.TempDir())
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	env := appdir.DefaultEnv()
	env.Executable = func() (string, error) { return filepath.Join(exeDir, "GDriveTools"), nil }
	r := appdir.Resolve(env)
	dataDir = filepath.Join(xdg, appdir.AppDirName)
	if r.Dir != dataDir || r.Source != appdir.SourceUserConfig {
		t.Fatalf("resolver picked %+v, want %s", r, dataDir)
	}
	t.Cleanup(appdir.OverrideResult(r))
	return exeDir, dataDir
}

func TestDataDir_ConsumersUseFallbackWhenExeDirReadOnly(t *testing.T) {
	exeDir, dataDir := useReadOnlyExeDirLayout(t)
	inData := func(p string) bool {
		abs, err := filepath.Abs(p)
		return err == nil && (abs == dataDir || strings.HasPrefix(abs, dataDir+string(filepath.Separator)))
	}

	// config.json round trip.
	if err := config.SaveConfig(&config.AppConfig{SelectedLanguage: "en", ConcurrentWorkers: 7}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, config.ConfigFileName)); err != nil {
		t.Fatalf("config.json not in data dir: %v", err)
	}
	cfg, err := config.LoadConfig()
	if err != nil || cfg.SelectedLanguage != "en" || cfg.ConcurrentWorkers != 7 {
		t.Fatalf("LoadConfig: %+v (%v)", cfg, err)
	}

	// Encrypted secrets: .master_key is created in the data dir.
	if _, err := config.EncryptPassword("s3cret"); err != nil {
		t.Fatalf("EncryptPassword: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, config.MasterKeyFile)); err != nil {
		t.Fatalf(".master_key not in data dir: %v", err)
	}

	// Bootstrap: tokens/ (0700) and logs/ in the data dir, no lang/ extracted.
	app := isolateApp(t, NewApp())
	app.BootstrapEnvironment()
	if fi, err := os.Stat(filepath.Join(dataDir, "tokens")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("tokens dir: mode %v (err %v), want 0700", modeOf(fi), err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "logs")); err != nil {
		t.Fatalf("logs dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "lang")); !os.IsNotExist(err) {
		t.Fatalf("lang/ must not be extracted in the installed layout (err %v)", err)
	}

	// Paths of every other data file.
	for name, p := range map[string]string{
		"queue.db":             queueDBPath(),
		"accounts.json":        gdrive.GetAccountsFilePath(),
		"credentials.json":     gdrive.GetCredentialsFilePath(),
		"tokens dir":           gdrive.GetTokensDirPath(),
		"new token":            gdrive.GetTokenFilePath(),
		"favorites.json":       config.GetFavoritesFilePath(),
		"remote_profiles.json": config.GetRemoteProfilesFilePath(),
		"setup base dir":       app.GetSetupStatus().BaseDir,
	} {
		if !inData(p) {
			t.Errorf("%s resolved to %s, want inside %s", name, p, dataDir)
		}
	}
	if got := logger.NewFileLogger(false); got == nil {
		t.Fatal("NewFileLogger returned nil")
	}

	// Language files: a user override in <data dir>/lang wins; otherwise the
	// embedded dictionary is served.
	if err := os.MkdirAll(filepath.Join(dataDir, "lang"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "lang", "lang_de.json"), []byte(`{"custom":"1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if s, err := app.GetLanguageFile("de"); err != nil || s != `{"custom":"1"}` {
		t.Fatalf("data dir override not served: %q (%v)", s, err)
	}
	if s, err := app.GetLanguageFile("en"); err != nil || !strings.Contains(s, "{") {
		t.Fatalf("embedded fallback: %q (%v)", s, err)
	}

	// Nothing was written next to the executable.
	if entries, _ := os.ReadDir(exeDir); len(entries) != 0 {
		t.Fatalf("files created in the read-only exe dir: %v", entries)
	}
}

func TestDataDirLogLine(t *testing.T) {
	for _, c := range []struct {
		r    appdir.Result
		want string
	}{
		{appdir.Result{Dir: "/x", Source: appdir.SourceExeDir, ExeDir: "/x"}, "program klasörü"},
		{appdir.Result{Dir: "/h/.config/GDriveTools", Source: appdir.SourceUserConfig, ExeDir: "/usr/bin"}, "'/usr/bin' yazılabilir değil"},
		{appdir.Result{Dir: "/usr/bin", Source: appdir.SourceFallback, ExeDir: "/usr/bin"}, "yedek konum"},
	} {
		got := dataDirLogLine(c.r)
		if !strings.Contains(got, c.r.Dir) || !strings.Contains(got, c.want) {
			t.Errorf("dataDirLogLine(%+v) = %q", c.r, got)
		}
	}
}
