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
	t.Setenv("APPIMAGE", "")
	t.Setenv("APPDIR", "")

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

const testCredentialsJSON = `{"installed":{"client_id":"test-client","client_secret":"test-secret","redirect_uris":["http://127.0.0.1"],"auth_uri":"http://127.0.0.1:1/auth","token_uri":"http://127.0.0.1:1/token"}}`

// cwdDecoys plants app-data look-alikes in a fresh working directory (as if
// the installed app were started from $HOME) and returns a checker that
// fails the test if any of them was moved or changed.
func cwdDecoys(t *testing.T) (cwd string, assertUntouched func()) {
	t.Helper()
	cwd = t.TempDir()
	t.Chdir(cwd)
	files := map[string]string{
		"credentials.json":            `{"decoy":"credentials"}`,
		"accounts.json":               `[{"id":"acc_decoy","email":"decoy@example.com","is_default":true,"token_path":"tokens/token_acc_decoy.json"}]`,
		"token.json":                  `{"access_token":"decoy-root"}`,
		"tokens/token_acc_decoy.json": `{"access_token":"decoy"}`,
		"lang/lang_de.json":           `{"decoy":"cwd"}`,
		"build/bin/credentials.json":  `{"decoy":"build-bin"}`,
	}
	for rel, content := range files {
		p := filepath.Join(cwd, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return cwd, func() {
		t.Helper()
		for rel, content := range files {
			got, err := os.ReadFile(filepath.Join(cwd, filepath.FromSlash(rel)))
			if err != nil || string(got) != content {
				t.Errorf("working-directory file %s was moved or changed: %q (%v)", rel, got, err)
			}
		}
	}
}

func TestDataDir_ConsumersUseFallbackWhenExeDirReadOnly(t *testing.T) {
	exeDir, dataDir := useReadOnlyExeDirLayout(t)
	cwd, assertCwdUntouched := cwdDecoys(t)
	inData := func(p string) bool {
		abs, err := filepath.Abs(p)
		return err == nil && (abs == dataDir || strings.HasPrefix(abs, dataDir+string(filepath.Separator)))
	}

	// config.json round trip.
	if err := config.SaveConfig(&config.AppConfig{SelectedLanguage: "en", ConcurrentWorkers: 7, EnableFileLogging: true}); err != nil {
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
	// The startup log line is written into <data dir>/logs and names it.
	logs, _ := filepath.Glob(filepath.Join(dataDir, "logs", "*.log"))
	if len(logs) == 0 {
		t.Fatalf("no log file under %s", filepath.Join(dataDir, "logs"))
	}
	if b, err := os.ReadFile(logs[0]); err != nil || !strings.Contains(string(b), "Veri dizini: '"+dataDir+"' (kullanıcı yapılandırma klasörü") {
		t.Fatalf("startup data dir line missing from %s: %q (%v)", logs[0], b, err)
	}

	// The cwd accounts.json / token.json were neither adopted nor migrated.
	if accs := app.currentAccountManager().GetAccounts(); len(accs) != 0 {
		t.Fatalf("accounts adopted from the working directory: %+v", accs)
	}
	if gdrive.CheckCredentialsExist() {
		t.Fatal("credentials found outside the data dir")
	}
	if got := gdrive.ResolveTokenPath("tokens/token_acc_decoy.json"); !inData(got) {
		t.Fatalf("relative token path resolved against the working directory: %s", got)
	}
	// Importing credentials writes into the data dir, never over ./credentials.json.
	saved, err := gdrive.ValidateAndSaveCredentials([]byte(testCredentialsJSON))
	if err != nil || saved != filepath.Join(dataDir, "credentials.json") {
		t.Fatalf("ValidateAndSaveCredentials wrote %s (%v)", saved, err)
	}
	if !gdrive.CheckCredentialsExist() || gdrive.GetCredentialsFilePath() != saved {
		t.Fatal("imported credentials not picked up from the data dir")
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

	// Language files: a user override in <data dir>/lang wins; otherwise the
	// embedded dictionary is served.
	if err := os.MkdirAll(filepath.Join(dataDir, "lang"), 0o755); err != nil {
		t.Fatal(err)
	}
	// ./lang/lang_de.json (decoy) must not be served in this layout.
	if s, err := app.GetLanguageFile("de"); err != nil || strings.Contains(s, "decoy") || !strings.Contains(s, "{") {
		t.Fatalf("working-directory lang file served: %q (%v)", s, err)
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

	// Nothing was written next to the executable, nothing in cwd changed.
	if entries, _ := os.ReadDir(exeDir); len(entries) != 0 {
		t.Fatalf("files created in the read-only exe dir: %v", entries)
	}
	assertCwdUntouched()
	if inData(cwd) {
		t.Fatal("test setup: cwd inside data dir")
	}
}

// In the exe-dir layout (build/bin, Windows) the developer fallbacks keep
// working exactly as before: files in the working directory are honoured and
// ./lang wins over the data dir.
func TestDataDir_ExeDirLayoutKeepsWorkingDirFallbacks(t *testing.T) {
	dataDir := t.TempDir()
	t.Cleanup(appdir.OverrideResult(appdir.Result{Dir: dataDir, Source: appdir.SourceExeDir, ExeDir: dataDir}))
	cwd, assertCwdUntouched := cwdDecoys(t)

	if got := gdrive.GetCredentialsFilePath(); got != "credentials.json" {
		t.Errorf("credentials: %s, want ./credentials.json", got)
	}
	if got := gdrive.GetAccountsFilePath(); got != gdrive.AccountsFileName {
		t.Errorf("accounts: %s, want ./accounts.json", got)
	}
	if got := filepath.FromSlash(gdrive.ResolveTokenPath("tokens/token_acc_decoy.json")); got != filepath.Join("tokens", "token_acc_decoy.json") {
		t.Errorf("token path: %s", got)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "lang"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "lang", "lang_de.json"), []byte(`{"data":"1"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	app := &App{}
	if s, err := app.GetLanguageFile("de"); err != nil || s != `{"decoy":"cwd"}` {
		t.Errorf("exe-dir layout must keep ./lang first: %q (%v)", s, err)
	}
	assertCwdUntouched()
	_ = cwd
}

// M1 end to end: a read-only build/bin-like folder that already holds
// accounts keeps being the data dir instead of switching to ~/.config.
func TestDataDir_ExistingExeDirDataWinsOverFailedProbe(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("POSIX permissions only")
	}
	if os.Geteuid() == 0 {
		t.Skip("root can write to read-only directories")
	}
	exeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(exeDir, "accounts.json"), []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(exeDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(exeDir, 0o755) })
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("APPIMAGE", "")
	t.Setenv("APPDIR", "")
	env := appdir.DefaultEnv()
	env.Executable = func() (string, error) { return filepath.Join(exeDir, "GDriveTools"), nil }
	r := appdir.Resolve(env)
	if r.Dir != exeDir || r.Source != appdir.SourceExeDir {
		t.Fatalf("got %+v, want %s", r, exeDir)
	}
	t.Cleanup(appdir.OverrideResult(r))
	if got := gdrive.GetAccountsFilePath(); got != filepath.Join(exeDir, gdrive.AccountsFileName) {
		t.Fatalf("accounts.json: %s", got)
	}
	if _, err := os.Stat(filepath.Join(home, ".config")); !os.IsNotExist(err) {
		t.Fatalf("~/.config must not be created (err %v)", err)
	}
}

// H2 end to end: an AppImage extracted into a writable temp dir stores its
// data in the user config dir, not in the throw-away extraction.
func TestDataDir_AppImageExtractAndRunUsesConfigDir(t *testing.T) {
	if goruntime.GOOS == "windows" || goruntime.GOOS == "darwin" {
		t.Skip("XDG fallback only")
	}
	exeDir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("APPDIR", exeDir)
	t.Setenv("APPIMAGE", "")
	env := appdir.DefaultEnv()
	env.Executable = func() (string, error) { return filepath.Join(exeDir, "usr", "bin", "GDriveTools"), nil }
	r := appdir.Resolve(env)
	if want := filepath.Join(xdg, appdir.AppDirName); r.Dir != want || r.Source != appdir.SourceUserConfig {
		t.Fatalf("got %+v, want %s", r, want)
	}
	t.Cleanup(appdir.OverrideResult(r))
	if got := queueDBPath(); got != filepath.Join(r.Dir, "queue.db") {
		t.Fatalf("queue.db: %s", got)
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
