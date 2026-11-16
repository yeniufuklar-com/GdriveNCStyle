package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/datamigrate"
	"gdrive_mirror_wails/pkg/ncommander"
)

// windowsInstalledLayout simulates a v2.7.0 install upgraded in place: the
// old data lives next to the program (exeDir, "C:\Program Files\GDriveTools")
// and the resolver now picks the per-user dir (dataDir,
// "%LOCALAPPDATA%\GDriveTools"). populate writes the old data while the
// process still runs in the old (exe-dir) layout. LOCALAPPDATA points at a
// temp dir so the VirtualStore source never touches the real profile.
func windowsInstalledLayout(t *testing.T, populate func(exeDir string)) (exeDir, dataDir string) {
	t.Helper()
	exeDir = filepath.Join(t.TempDir(), "Program Files", "GDriveTools")
	local := t.TempDir()
	dataDir = filepath.Join(local, appdir.AppDirName)
	for _, d := range []string{exeDir, dataDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("LOCALAPPDATA", local)
	t.Chdir(t.TempDir()) // the working directory holds nothing
	if populate != nil {
		restore := appdir.OverrideResult(appdir.Result{Dir: exeDir, Source: appdir.SourceExeDir, ExeDir: exeDir})
		populate(exeDir)
		restore()
	}
	t.Cleanup(appdir.OverrideResult(appdir.Result{Dir: dataDir, Source: appdir.SourceWindowsInstalled, ExeDir: exeDir}))
	return exeDir, dataDir
}

const testAccountsJSON = `[{"id":"acc_a","email":"a@example.com","display_name":"A","is_default":true,"token_path":"tokens/token_acc_a.json"}]`

// populateV270 writes a v2.7.0-like data set into the exe dir through the
// real writers (config.json, .master_key) plus accounts, a token, a queue
// with one job and the installer's lang/ folder.
func populateV270(t *testing.T, encrypted *string) func(string) {
	return func(exeDir string) {
		t.Helper()
		if err := config.SaveConfig(&config.AppConfig{SelectedLanguage: "de", ConcurrentWorkers: 5, EnableFileLogging: true}); err != nil {
			t.Fatal(err)
		}
		enc, err := config.EncryptPassword("s3cret")
		if err != nil {
			t.Fatal(err)
		}
		if encrypted != nil {
			*encrypted = enc
		}
		files := map[string]string{
			"accounts.json":           testAccountsJSON,
			"tokens/token_acc_a.json": `{"refresh_token":"ra"}`,
			"remote_profiles.json":    `[]`,
			"lang/lang_tr.json":       `{"from":"installer"}`,
		}
		for rel, content := range files {
			p := filepath.Join(exeDir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		q, err := ncommander.NewQueueDB(filepath.Join(exeDir, "queue.db"))
		if err != nil {
			t.Fatal(err)
		}
		if err := q.EnqueueJob(ncommander.TransferJobRecord{ID: "job-old", OpType: "copy", SrcKind: "local", TgtKind: "local",
			ItemsJSON: "[]", TargetDir: "/x", Status: ncommander.JobStatusPending, CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		_ = q.Close()
	}
}

func TestWindowsInstalled_StartupMigratesBeforeFirstRead(t *testing.T) {
	var enc string
	exeDir, dataDir := windowsInstalledLayout(t, populateV270(t, &enc))
	if appdir.LegacyLookups() || appdir.IsExeDir() {
		t.Fatal("installed layout must disable the exe-dir conveniences")
	}

	app := isolateApp(t, NewApp())

	if app.dataMigration.Migration.Status != datamigrate.StatusMigrated || app.dataMigration.Migration.Source != exeDir {
		t.Fatalf("migration: %+v", app.dataMigration)
	}
	// NewApp's own first reads already saw the migrated data: the account
	// manager loaded the account, the config is the old one.
	accs := app.currentAccountManager().GetAccounts()
	if len(accs) != 1 || accs[0].ID != "acc_a" {
		t.Fatalf("accounts after startup: %+v", accs)
	}
	st := app.GetSetupStatus()
	if st.BaseDir != dataDir || st.DefaultLang != "de" || !st.HasAccounts || st.MigrationStatus != "" {
		t.Fatalf("setup status: %+v", st)
	}
	// .master_key moved with the data: old encrypted passwords decrypt.
	if plain, err := config.DecryptPassword(enc); err != nil || plain != "s3cret" {
		t.Fatalf("DecryptPassword after migration: %q (%v)", plain, err)
	}
	// Old copies are gone from the program folder (installer files stay).
	for _, rel := range []string{"config.json", "accounts.json", "tokens", ".master_key", "remote_profiles.json", "queue.db"} {
		if _, err := os.Lstat(filepath.Join(exeDir, rel)); err == nil {
			t.Errorf("%s still in the program folder", rel)
		}
	}
	if _, err := os.Stat(filepath.Join(exeDir, "lang", "lang_tr.json")); err != nil {
		t.Errorf("installer lang/ removed: %v", err)
	}

	// queue.db: path in the per-user dir, migrated jobs are offered.
	if queueDBPath() != filepath.Join(dataDir, "queue.db") {
		t.Fatalf("queueDBPath = %s", queueDBPath())
	}
	if err := app.ncManager.InitQueueDB(queueDBPath()); err != nil {
		t.Fatalf("InitQueueDB: %v", err)
	}
	t.Cleanup(func() { _ = app.ncManager.GetQueueDB().Close() })
	jobs, err := app.ncManager.GetPendingJobs()
	if err != nil || len(jobs) != 1 || jobs[0].ID != "job-old" {
		t.Fatalf("migrated queue jobs: %+v (%v)", jobs, err)
	}

	// Bootstrap: logs/ and tokens/ in the per-user dir, no lang/ extracted,
	// the startup log names the installed layout and the migration.
	if _, err := os.Stat(filepath.Join(dataDir, "lang")); err == nil {
		t.Error("lang/ extracted in the installed layout")
	}
	logs, _ := filepath.Glob(filepath.Join(dataDir, "logs", "*.log"))
	if len(logs) == 0 {
		t.Fatal("no log in the per-user dir")
	}
	b, _ := os.ReadFile(logs[0])
	for _, want := range []string{"(kurulu düzen: kullanıcıya özel klasör", "veriler eski konumdan kullanıcıya özel veri klasörüne taşındı"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("log lacks %q:\n%s", want, b)
		}
	}

	// Language serving: an installer-shipped file next to the exe, else the
	// embedded dictionary.
	if s, err := app.GetLanguageFile("tr"); err != nil || s != `{"from":"installer"}` {
		t.Fatalf("GetLanguageFile(tr) = %q (%v)", s, err)
	}
	emb, _ := langFS.ReadFile("lang/lang_en.json")
	if s, err := app.GetLanguageFile("en"); err != nil || s != string(emb) {
		t.Fatalf("GetLanguageFile(en) not the embedded dictionary (%v)", err)
	}

	// Second start: nothing to do, data stays.
	app2 := isolateApp(t, NewApp())
	if app2.dataMigration.Migration.Status != datamigrate.StatusAlreadyDone {
		t.Fatalf("second start: %+v", app2.dataMigration)
	}
	if accs := app2.currentAccountManager().GetAccounts(); len(accs) != 1 {
		t.Fatalf("second start accounts: %+v", accs)
	}
}

// A failed migration is reported to the UI, the old data stays, and the
// next start retries.
func TestWindowsInstalled_FailedMigrationIsSurfacedAndRetried(t *testing.T) {
	if goruntime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions enforced")
	}
	exeDir, dataDir := windowsInstalledLayout(t, populateV270(t, nil))
	unreadable := filepath.Join(exeDir, "tokens", "token_acc_a.json")
	if err := os.Chmod(unreadable, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o600) })

	app := isolateApp(t, NewApp())
	st := app.GetSetupStatus()
	if st.MigrationStatus != "failed" || st.MigrationSource != exeDir || st.MigrationError == "" {
		t.Fatalf("setup status: %+v", st)
	}
	b, _ := json.Marshal(st)
	if !strings.Contains(string(b), `"migration_status":"failed"`) {
		t.Fatalf("JSON field names: %s", b)
	}
	for _, rel := range []string{"config.json", "accounts.json", ".master_key", "queue.db"} {
		if _, err := os.Stat(filepath.Join(exeDir, rel)); err != nil {
			t.Errorf("source %s touched after a failed migration: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dataDir, "accounts.json")); err == nil {
		t.Error("partial data committed to the target")
	}
	logs, _ := filepath.Glob(filepath.Join(dataDir, "logs", "*.log"))
	if len(logs) == 0 {
		t.Fatal("no log")
	}
	if lb, _ := os.ReadFile(logs[0]); !strings.Contains(string(lb), "Veri taşıma başarısız") {
		t.Errorf("failure not logged:\n%s", lb)
	}
	// The failed session saves a config (e.g. the UI auto-saves); the retry
	// must still happen.
	if err := config.SaveConfig(&config.AppConfig{SelectedLanguage: "tr"}); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(unreadable, 0o600); err != nil {
		t.Fatal(err)
	}
	app2 := isolateApp(t, NewApp())
	if app2.dataMigration.Migration.Status != datamigrate.StatusMigrated {
		t.Fatalf("retry: %+v", app2.dataMigration)
	}
	if st := app2.GetSetupStatus(); st.MigrationStatus != "shelved" || st.DefaultLang != "de" || !st.HasAccounts {
		t.Fatalf("after retry: %+v", st)
	}
}

// Old copies that cannot be deleted are reported as a warning, never as a
// failure.
func TestWindowsInstalled_CleanupFailureIsAWarning(t *testing.T) {
	if goruntime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions enforced")
	}
	exeDir, dataDir := windowsInstalledLayout(t, populateV270(t, nil))
	if err := os.Chmod(exeDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(exeDir, 0o755) })

	app := isolateApp(t, NewApp())
	st := app.GetSetupStatus()
	if st.MigrationStatus != "cleanup_failed" || st.MigrationSource != exeDir || !st.HasAccounts || st.BaseDir != dataDir {
		t.Fatalf("setup status: %+v", st)
	}
	logs, _ := filepath.Glob(filepath.Join(dataDir, "logs", "*.log"))
	if len(logs) == 0 {
		t.Fatal("no log")
	}
	if lb, _ := os.ReadFile(logs[0]); !strings.Contains(string(lb), "WARNING") || !strings.Contains(string(lb), "Taşıma sonrası temizlik") {
		t.Errorf("cleanup failure not logged as a warning:\n%s", lb)
	}
}

// Outside the Windows installed layout the startup migration is a no-op.
func TestMigrateInstalledDataDir_NoOpElsewhere(t *testing.T) {
	exeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(exeDir, "config.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, src := range []appdir.Source{appdir.SourceExeDir, appdir.SourceUserConfig, appdir.SourceFallback, appdir.SourceOverride} {
		dir := t.TempDir()
		restore := appdir.OverrideResult(appdir.Result{Dir: dir, Source: src, ExeDir: exeDir})
		r := migrateInstalledDataDir()
		restore()
		if r.Migration.Status != datamigrate.StatusNotApplicable || r.Elevated || r.NoUserDir {
			t.Fatalf("%v: %+v", src, r)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Fatalf("%v: data dir touched: %v", src, entries)
		}
	}
	if _, err := os.Stat(filepath.Join(exeDir, "config.json")); err != nil {
		t.Fatal("exe dir touched")
	}
}

func TestDataDirLogLine_WindowsInstalled(t *testing.T) {
	got := dataDirLogLine(appdir.Result{Dir: `C:\Users\u\AppData\Local\GDriveTools`, Source: appdir.SourceWindowsInstalled, ExeDir: `C:\Program Files\GDriveTools`})
	if !strings.Contains(got, `'C:\Users\u\AppData\Local\GDriveTools' (kurulu düzen`) || !strings.Contains(got, `C:\Program Files\GDriveTools`) {
		t.Fatalf("log line: %s", got)
	}
}

// OpenWorkingFolder shows the VirtualStore copy only in the exe-dir layout.
func TestWorkingFolderTarget_VirtualStoreOnlyInExeDirLayout(t *testing.T) {
	local := t.TempDir()

	exeDir := t.TempDir()
	restore := appdir.OverrideResult(appdir.Result{Dir: exeDir, Source: appdir.SourceExeDir, ExeDir: exeDir})
	vs := appdir.VirtualStoreDir(local, filepath.Join(exeDir, "logs"))
	if err := os.MkdirAll(vs, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := workingFolderTarget("windows", "logs", local); got != vs {
		t.Errorf("exe-dir layout: %s, want VirtualStore %s", got, vs)
	}
	if got := workingFolderTarget("linux", "logs", local); got != filepath.Join(exeDir, "logs") {
		t.Errorf("linux: %s", got)
	}
	restore()

	_, dataDir := windowsInstalledLayout(t, nil)
	vs2 := appdir.VirtualStoreDir(local, dataDir)
	if err := os.MkdirAll(vs2, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := workingFolderTarget("windows", "", local); got != dataDir {
		t.Errorf("installed layout: %s, want %s", got, dataDir)
	}
	if got := workingFolderTarget("windows", "tokens", local); got != filepath.Join(dataDir, "tokens") {
		t.Errorf("installed layout tokens: %s", got)
	}
}

// An elevated process (installer finish page, UAC disabled) neither migrates
// nor deletes; it marks the migration pending and the UI says why. The next
// normal start migrates over whatever the elevated session wrote.
func TestWindowsInstalled_ElevatedProcessDoesNotMigrate(t *testing.T) {
	exeDir, dataDir := windowsInstalledLayout(t, populateV270(t, nil))
	orig := processElevation
	processElevation = func() elevationType { return elevationFull }
	t.Cleanup(func() { processElevation = orig })

	app := isolateApp(t, NewApp())
	st := app.GetSetupStatus()
	if st.MigrationStatus != "elevated" || st.MigrationSource != exeDir || st.HasAccounts {
		t.Fatalf("setup status: %+v", st)
	}
	for _, rel := range []string{"config.json", "accounts.json", "tokens/token_acc_a.json", ".master_key", "queue.db"} {
		if _, err := os.Stat(filepath.Join(exeDir, filepath.FromSlash(rel))); err != nil {
			t.Errorf("source %s touched by an elevated run: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dataDir, datamigrate.PendingFile)); err != nil {
		t.Fatal("elevated run did not mark the migration pending")
	}
	logs, _ := filepath.Glob(filepath.Join(dataDir, "logs", "*.log"))
	if len(logs) == 0 {
		t.Fatal("no log")
	}
	if lb, _ := os.ReadFile(logs[0]); !strings.Contains(string(lb), "yönetici olarak") {
		t.Errorf("elevated skip not logged:\n%s", lb)
	}
	// The elevated session saves defaults.
	if err := config.SaveConfig(&config.AppConfig{SelectedLanguage: "tr"}); err != nil {
		t.Fatal(err)
	}

	processElevation = func() elevationType { return elevationLimited }
	app2 := isolateApp(t, NewApp())
	if app2.dataMigration.Migration.Status != datamigrate.StatusMigrated {
		t.Fatalf("normal start: %+v", app2.dataMigration)
	}
	if st := app2.GetSetupStatus(); st.DefaultLang != "de" || !st.HasAccounts || st.MigrationStatus != "shelved" {
		t.Fatalf("after normal start: %+v", st)
	}
}

// No usable per-user directory: hard, visible error; nothing is migrated or
// written next to the program.
func TestWindowsInstalled_NoUserDirIsAHardError(t *testing.T) {
	exeDir := filepath.Join(t.TempDir(), "Program Files", "GDriveTools")
	if err := os.MkdirAll(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(exeDir, "config.json"), []byte(`{"selected_language":"de"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	t.Cleanup(appdir.OverrideResult(appdir.Result{Dir: exeDir, Source: appdir.SourceWindowsNoUserDir, ExeDir: exeDir}))
	if appdir.IsExeDir() || appdir.LegacyLookups() {
		t.Fatal("no-user-dir layout must not enable exe-dir conveniences")
	}
	app := isolateApp(t, NewApp())
	st := app.GetSetupStatus()
	if st.MigrationStatus != "datadir_unusable" || st.MigrationSource != exeDir {
		t.Fatalf("setup status: %+v", st)
	}
	if b, _ := os.ReadFile(filepath.Join(exeDir, "config.json")); string(b) != `{"selected_language":"de"}` {
		t.Fatalf("config.json changed: %s", b)
	}
	if _, err := os.Stat(filepath.Join(exeDir, "lang")); err == nil {
		t.Error("lang/ extracted next to the program")
	}
	assertBlockedInstance(t, app, exeDir)
}

// assertBlockedInstance: a blocked instance did nothing in dir (no tokens/,
// logs/, lang/, queue.db), loaded no accounts, started no subsystems, and
// main shows the Turkish message and exits without starting the UI.
func assertBlockedInstance(t *testing.T, app *App, dir string) {
	t.Helper()
	for _, n := range []string{"tokens", "logs", "lang", "queue.db", "queue.db-wal"} {
		if _, err := os.Lstat(filepath.Join(dir, n)); err == nil {
			t.Errorf("blocked instance created %s in %s", n, dir)
		}
	}
	if app.currentAccountManager() != nil || app.ncManager != nil || app.fileLogger != nil || app.quotaTracker != nil {
		t.Fatal("blocked instance started subsystems")
	}
	var title, text string
	released, releasedFirst := false, false
	orig, origRel := showBlockingMessage, releaseGuard
	releaseGuard = func() { released = true }
	showBlockingMessage = func(a, b string) { title, text, releasedFirst = a, b, released }
	defer func() { showBlockingMessage, releaseGuard = orig, origRel }()
	if !exitIfBlocked(app) {
		t.Fatal("main would start the UI of a blocked instance")
	}
	if title == "" || text == "" {
		t.Fatalf("no message: %q %q", title, text)
	}
	if !releasedFirst {
		t.Fatal("session mutex must be closed before the message box")
	}
	if blockedExitCode == 0 {
		t.Fatal("a blocked instance must exit with a non-zero code")
	}
	if app.dataMigration.OtherInstance && !(strings.Contains(text, "simge") && strings.Contains(text, "Görev Yöneticisi")) {
		t.Fatalf("other-instance message must mention the tray icon and Task Manager: %s", text)
	}
	// startup is a no-op for a blocked app (nil context: nothing to quit).
	app.startup(nil)
	if app.trayManager != nil {
		t.Fatal("tray started")
	}
}

// The roaming fallback is logged as a warning.
func TestWindowsInstalled_RoamingFallbackLogged(t *testing.T) {
	_, dataDir := windowsInstalledLayout(t, nil)
	r := appdir.Info()
	r.UserDirFallback = true
	t.Cleanup(appdir.OverrideResult(r))
	app := isolateApp(t, NewApp())
	_ = app
	logs, _ := filepath.Glob(filepath.Join(dataDir, "logs", "*.log"))
	if len(logs) == 0 {
		t.Fatal("no log")
	}
	if lb, _ := os.ReadFile(logs[0]); !strings.Contains(string(lb), "dolaşan profil klasörü") {
		t.Errorf("roaming fallback not logged:\n%s", lb)
	}
}

func withElevation(t *testing.T, e elevationType) {
	t.Helper()
	orig := processElevation
	processElevation = func() elevationType { return e }
	t.Cleanup(func() { processElevation = orig })
}

func withOtherInstance(t *testing.T, alive bool) {
	t.Helper()
	orig := sessionGuardIsShared
	sessionGuardIsShared = func(string) sessionGuardState {
		if alive {
			return guardShared
		}
		return guardAlone
	}
	t.Cleanup(func() { sessionGuardIsShared = orig })
}

// Only a full (split-token) elevation skips the migration; UAC off /
// built-in Administrator (Default) and the normal token (Limited) migrate.
func TestWindowsInstalled_ElevationTypes(t *testing.T) {
	for _, c := range []struct {
		name    string
		e       elevationType
		migrate bool
	}{
		{"default (UAC off, built-in Administrator)", elevationDefault, true},
		{"limited (normal user token)", elevationLimited, true},
		{"full (run as administrator)", elevationFull, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			exeDir, dataDir := windowsInstalledLayout(t, populateV270(t, nil))
			withElevation(t, c.e)
			app := isolateApp(t, NewApp())
			st := app.GetSetupStatus()
			if c.migrate {
				if app.dataMigration.Migration.Status != datamigrate.StatusMigrated || st.MigrationStatus != "" || !st.HasAccounts {
					t.Fatalf("%+v / %+v", app.dataMigration, st)
				}
				return
			}
			if st.MigrationStatus != "elevated" || st.MigrationSource != exeDir || st.HasAccounts {
				t.Fatalf("%+v", st)
			}
			if _, err := os.Stat(filepath.Join(exeDir, "accounts.json")); err != nil {
				t.Fatal("source touched by a full-elevated run")
			}
			if _, err := os.Stat(filepath.Join(dataDir, datamigrate.PendingFile)); err != nil {
				t.Fatal("pending not marked")
			}
		})
	}
}

// A full-elevated run of a fresh install (nothing to migrate) shows no
// notice, so the setup guide is not suppressed.
func TestWindowsInstalled_ElevatedFreshInstallHasNoNotice(t *testing.T) {
	windowsInstalledLayout(t, nil)
	withElevation(t, elevationFull)
	app := isolateApp(t, NewApp())
	if st := app.GetSetupStatus(); st.MigrationStatus != "" {
		t.Fatalf("fresh install shows %q", st.MigrationStatus)
	}
}

// Another live instance while a migration is needed: no migration, no
// normal start (status other_instance), pending marked so whatever this
// instance or the other one writes is migrated over later. Without a needed
// migration several instances work as before.
func TestWindowsInstalled_OtherInstanceBlocksMigration(t *testing.T) {
	t.Run("migration needed", func(t *testing.T) {
		exeDir, dataDir := windowsInstalledLayout(t, populateV270(t, nil))
		withOtherInstance(t, true)
		app := isolateApp(t, NewApp())
		st := app.GetSetupStatus()
		if st.MigrationStatus != "other_instance" || st.MigrationSource != exeDir || !app.dataMigration.OtherInstance {
			t.Fatalf("%+v", st)
		}
		for _, rel := range []string{"config.json", "accounts.json", "tokens/token_acc_a.json", ".master_key", "queue.db"} {
			if _, err := os.Stat(filepath.Join(exeDir, filepath.FromSlash(rel))); err != nil {
				t.Errorf("source %s touched: %v", rel, err)
			}
		}
		if _, err := os.Stat(filepath.Join(dataDir, datamigrate.PendingFile)); err != nil {
			t.Fatal("pending not marked")
		}
		assertBlockedInstance(t, app, dataDir)
		// Even if something writes into the target meanwhile (the other
		// instance), the next single start still migrates.
		if err := config.SaveConfig(&config.AppConfig{SelectedLanguage: "tr"}); err != nil {
			t.Fatal(err)
		}
		withOtherInstance(t, false)
		app2 := isolateApp(t, NewApp())
		if app2.dataMigration.Migration.Status != datamigrate.StatusMigrated {
			t.Fatalf("single start: %+v", app2.dataMigration)
		}
		if st := app2.GetSetupStatus(); st.DefaultLang != "de" || !st.HasAccounts {
			t.Fatalf("after single start: %+v", st)
		}
	})
	t.Run("nothing to migrate", func(t *testing.T) {
		windowsInstalledLayout(t, populateV270(t, nil))
		isolateApp(t, NewApp()) // first instance migrates
		withOtherInstance(t, true)
		app := isolateApp(t, NewApp())
		if st := app.GetSetupStatus(); st.MigrationStatus != "" || !st.HasAccounts || app.dataMigration.OtherInstance {
			t.Fatalf("second instance without a needed migration: %+v", st)
		}
	})
}

// The roaming fallback is shown in the UI as a warning.
func TestWindowsInstalled_RoamingStatus(t *testing.T) {
	windowsInstalledLayout(t, nil)
	r := appdir.Info()
	r.UserDirFallback = true
	t.Cleanup(appdir.OverrideResult(r))
	app := isolateApp(t, NewApp())
	if st := app.GetSetupStatus(); st.MigrationStatus != "datadir_roaming" {
		t.Fatalf("%+v", st)
	}
}

// A normal instance is never treated as blocked by main.
func TestExitIfBlocked_NormalInstance(t *testing.T) {
	app := isolateApp(t, NewApp())
	called := false
	orig := showBlockingMessage
	showBlockingMessage = func(string, string) { called = true }
	defer func() { showBlockingMessage = orig }()
	if exitIfBlocked(app) || called {
		t.Fatal("normal instance blocked")
	}
}

// An unknown session-guard state is never read as "alone" silently: the
// migration runs under its own lock protocol and a warning is logged.
func TestWindowsInstalled_SessionGuardUnknown(t *testing.T) {
	_, dataDir := windowsInstalledLayout(t, populateV270(t, nil))
	orig := sessionGuardIsShared
	sessionGuardIsShared = func(string) sessionGuardState { return guardUnknown }
	t.Cleanup(func() { sessionGuardIsShared = orig })
	app := isolateApp(t, NewApp())
	if app.dataMigration.Migration.Status != datamigrate.StatusMigrated || !app.dataMigration.GuardUnknown {
		t.Fatalf("%+v", app.dataMigration)
	}
	logs, _ := filepath.Glob(filepath.Join(dataDir, "logs", "*.log"))
	if len(logs) == 0 {
		t.Fatal("no log")
	}
	if b, _ := os.ReadFile(logs[0]); !strings.Contains(string(b), "oturum kilidi oluşturulamadı") {
		t.Errorf("unknown guard not logged:\n%s", b)
	}
}
