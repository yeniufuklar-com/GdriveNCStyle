package appdir

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// xdgOS reports whether os.UserConfigDir follows XDG_CONFIG_HOME / HOME on
// this platform (not Windows, macOS or Plan 9).
func xdgOS() bool {
	switch runtime.GOOS {
	case "windows", "darwin", "ios", "plan9":
		return false
	}
	return true
}

// readOnlyDir returns a temp directory the current user cannot write to.
func readOnlyDir(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions only")
	}
	if os.Geteuid() == 0 {
		t.Skip("root can write to read-only directories")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if ProbeWritable(dir) {
		t.Skip("cannot make a non-writable directory on this filesystem")
	}
	return dir
}

// isolateUserDirs points HOME and XDG_CONFIG_HOME at temp directories so the
// real ~/.config is never touched.
func isolateUserDirs(t *testing.T) (home string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("APPIMAGE", "")
	t.Setenv("APPDIR", "")
	return home
}

func realEnv(exeDir string) Env {
	env := DefaultEnv()
	env.Executable = func() (string, error) { return filepath.Join(exeDir, "GDriveTools"), nil }
	return env
}

func assertPerm(t *testing.T, dir string, want os.FileMode) {
	t.Helper()
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.IsDir() || fi.Mode().Perm() != want {
		t.Fatalf("%s: mode %v, want dir %v", dir, fi.Mode().Perm(), want)
	}
}

func TestResolve_WritableExeDir(t *testing.T) {
	isolateUserDirs(t)
	exeDir := t.TempDir()
	r := Resolve(realEnv(exeDir))
	if r.Dir != exeDir || r.Source != SourceExeDir || r.ExeDir != exeDir {
		t.Fatalf("got %+v, want exe dir %s", r, exeDir)
	}
	// The write probe must not leave anything behind.
	if entries, _ := os.ReadDir(exeDir); len(entries) != 0 {
		t.Fatalf("probe left files: %v", entries)
	}
}

func TestResolve_ReadOnlyExeDir_XDGConfigHome(t *testing.T) {
	if !xdgOS() {
		t.Skip("XDG config dir only")
	}
	exeDir := readOnlyDir(t)
	isolateUserDirs(t)
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)

	r := Resolve(realEnv(exeDir))
	want := filepath.Join(xdg, AppDirName)
	if r.Dir != want || r.Source != SourceUserConfig || r.ExeDir != exeDir {
		t.Fatalf("got %+v, want %s", r, want)
	}
	assertPerm(t, want, 0o700)
}

func TestResolve_ReadOnlyExeDir_HomeOnly(t *testing.T) {
	if !xdgOS() {
		t.Skip("XDG config dir only")
	}
	exeDir := readOnlyDir(t)
	home := isolateUserDirs(t)

	r := Resolve(realEnv(exeDir))
	want := filepath.Join(home, ".config", AppDirName)
	if r.Dir != want || r.Source != SourceUserConfig {
		t.Fatalf("got %+v, want %s", r, want)
	}
	assertPerm(t, want, 0o700)
}

func TestResolve_ExistingOpenConfigDirIsTightened(t *testing.T) {
	if !xdgOS() {
		t.Skip("XDG config dir only")
	}
	exeDir := readOnlyDir(t)
	isolateUserDirs(t)
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	dir := filepath.Join(xdg, AppDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if r := Resolve(realEnv(exeDir)); r.Dir != dir {
		t.Fatalf("got %+v, want %s", r, dir)
	}
	assertPerm(t, dir, 0o700)
}

// The decision rule with an injected GOOS: Windows always uses the
// executable's directory, even when the probe says it is not writable.
func TestResolve_WindowsAlwaysExeDir(t *testing.T) {
	cfgCalls := 0
	env := Env{
		GOOS: "windows",
		Executable: func() (string, error) {
			return filepath.Join("C:", "Program Files", "GDriveTools", "GDriveTools.exe"), nil
		},
		UserConfigDir: func() (string, error) {
			cfgCalls++
			return "/should/not/be/used", nil
		},
		Writable:         func(string) bool { return false },
		EnsurePrivateDir: func(string) error { t.Fatal("must not create a config dir on Windows"); return nil },
	}
	r := Resolve(env)
	want := filepath.Join("C:", "Program Files", "GDriveTools")
	if r.Dir != want || r.Source != SourceExeDir {
		t.Fatalf("got %+v, want %s", r, want)
	}
	if cfgCalls != 0 {
		t.Fatalf("UserConfigDir consulted on Windows")
	}

	env.Executable = func() (string, error) { return "", errors.New("boom") }
	if r := Resolve(env); r.Dir != "." || r.Source != SourceFallback {
		t.Fatalf("unknown exe on Windows: got %+v, want \".\" fallback", r)
	}
}

func TestResolve_DecisionTable(t *testing.T) {
	exe := func() (string, error) { return "/opt/app/GDriveTools", nil }
	noExe := func() (string, error) { return "", errors.New("no exe") }
	cfg := func() (string, error) { return "/home/u/.config", nil }
	noCfg := func() (string, error) { return "", errors.New("no HOME") }
	okDir := func(string) error { return nil }
	badDir := func(string) error { return os.ErrPermission }
	yes := func(string) bool { return true }
	no := func(string) bool { return false }
	noEnv := func(string) string { return "" }
	appImage := func(k string) string {
		if k == "APPIMAGE" {
			return "/home/u/GDriveTools.AppImage"
		}
		return ""
	}
	appDir := func(k string) string {
		if k == "APPDIR" {
			return "/tmp/appimage_extracted_x"
		}
		return ""
	}

	cases := []struct {
		name   string
		env    Env
		dir    string
		source Source
	}{
		{"linux writable", Env{GOOS: "linux", Executable: exe, UserConfigDir: cfg, Writable: yes, EnsurePrivateDir: okDir}, "/opt/app", SourceExeDir},
		{"linux read-only", Env{GOOS: "linux", Executable: exe, UserConfigDir: cfg, Writable: no, EnsurePrivateDir: okDir}, "/home/u/.config/GDriveTools", SourceUserConfig},
		{"darwin read-only", Env{GOOS: "darwin", Executable: exe, UserConfigDir: cfg, Writable: no, EnsurePrivateDir: okDir}, "/home/u/.config/GDriveTools", SourceUserConfig},
		{"linux no exe", Env{GOOS: "linux", Executable: noExe, UserConfigDir: cfg, Writable: yes, EnsurePrivateDir: okDir}, "/home/u/.config/GDriveTools", SourceUserConfig},
		{"read-only, no config dir", Env{GOOS: "linux", Executable: exe, UserConfigDir: noCfg, Writable: no, EnsurePrivateDir: okDir}, "/opt/app", SourceFallback},
		{"read-only, config dir not creatable", Env{GOOS: "linux", Executable: exe, UserConfigDir: cfg, Writable: no, EnsurePrivateDir: badDir}, "/opt/app", SourceFallback},
		{"nothing at all", Env{GOOS: "linux", Executable: noExe, UserConfigDir: noCfg, Writable: no, EnsurePrivateDir: badDir}, ".", SourceFallback},
		// M1: existing app data in the exe dir wins over a failed probe.
		{"existing data, probe fails", Env{GOOS: "linux", Executable: exe, UserConfigDir: cfg, Writable: no, EnsurePrivateDir: okDir, HasAppData: yes, Getenv: noEnv}, "/opt/app", SourceExeDir},
		{"no data, probe fails", Env{GOOS: "linux", Executable: exe, UserConfigDir: cfg, Writable: no, EnsurePrivateDir: okDir, HasAppData: no, Getenv: noEnv}, "/home/u/.config/GDriveTools", SourceUserConfig},
		// H2: inside an AppImage the exe dir is never used, even when it is
		// writable (extract-and-run) or seems to hold data.
		{"AppImage writable exe dir", Env{GOOS: "linux", Executable: exe, UserConfigDir: cfg, Writable: yes, EnsurePrivateDir: okDir, HasAppData: no, Getenv: appImage}, "/home/u/.config/GDriveTools", SourceUserConfig},
		{"AppImage APPDIR with data", Env{GOOS: "linux", Executable: exe, UserConfigDir: cfg, Writable: yes, EnsurePrivateDir: okDir, HasAppData: yes, Getenv: appDir}, "/home/u/.config/GDriveTools", SourceUserConfig},
		{"AppImage, no config dir", Env{GOOS: "linux", Executable: exe, UserConfigDir: noCfg, Writable: yes, EnsurePrivateDir: okDir, HasAppData: yes, Getenv: appImage}, "/opt/app", SourceFallback},
		{"windows ignores AppImage env", Env{GOOS: "windows", Executable: exe, UserConfigDir: cfg, Writable: no, EnsurePrivateDir: okDir, HasAppData: no, Getenv: appImage}, "/opt/app", SourceExeDir},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Resolve(c.env)
			if r.Dir != filepath.FromSlash(c.dir) || r.Source != c.source {
				t.Fatalf("got %+v, want %s (%v)", r, c.dir, c.source)
			}
		})
	}
}

func TestProbeWritable(t *testing.T) {
	dir := t.TempDir()
	if !ProbeWritable(dir) {
		t.Fatal("temp dir reported not writable")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("probe left files: %v", entries)
	}
	if ProbeWritable(filepath.Join(dir, "missing")) {
		t.Fatal("missing dir reported writable")
	}
}

func TestInfo_CachedAndOverride(t *testing.T) {
	// The test binary lives in a writable go-build temp dir, so the real
	// resolution is its directory (no fallback dir is ever created; HOME is
	// isolated anyway).
	isolateUserDirs(t)
	first := Info()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && ProbeWritable(filepath.Dir(exe)) {
		if first.Dir != filepath.Dir(exe) || first.Source != SourceExeDir || !IsExeDir() {
			t.Fatalf("real resolution %+v, want exe dir %s", first, filepath.Dir(exe))
		}
	}
	if again := Info(); again != first {
		t.Fatalf("not cached: %+v vs %+v", again, first)
	}

	tmp := t.TempDir()
	restore := Override(tmp)
	if Dir() != tmp || Path("a", "b.json") != filepath.Join(tmp, "a", "b.json") || Info().Source != SourceOverride {
		t.Fatalf("override not applied: %+v", Info())
	}
	r2 := OverrideResult(Result{Dir: filepath.Join(tmp, "cfg"), Source: SourceUserConfig, ExeDir: tmp})
	if IsExeDir() || ExeDir() != tmp {
		t.Fatalf("OverrideResult: %+v", Info())
	}
	r2()
	if Dir() != tmp {
		t.Fatalf("nested restore: %+v", Info())
	}
	restore()
	if got := Info(); got != first {
		t.Fatalf("restore: got %+v, want %+v", got, first)
	}
}

func TestHasAppData(t *testing.T) {
	dir := t.TempDir()
	if HasAppData(dir) {
		t.Fatal("empty dir reported as data dir")
	}
	if err := os.WriteFile(filepath.Join(dir, "unrelated.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if HasAppData(dir) {
		t.Fatal("unrelated file counted as app data")
	}
	for _, name := range []string{"config.json", "accounts.json", "dropbox_accounts.json", "credentials.json", "queue.db"} {
		d := t.TempDir()
		if err := os.WriteFile(filepath.Join(d, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if !HasAppData(d) {
			t.Errorf("%s not recognised", name)
		}
	}
	d := t.TempDir()
	if err := os.Mkdir(filepath.Join(d, "tokens"), 0o700); err != nil {
		t.Fatal(err)
	}
	if !HasAppData(d) {
		t.Error("tokens/ not recognised")
	}
}

// M1 with the real filesystem: a read-only exe dir that already holds
// accounts keeps being used; no config dir is created.
func TestResolve_ReadOnlyExeDirWithExistingData(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions only")
	}
	if os.Geteuid() == 0 {
		t.Skip("root can write to read-only directories")
	}
	home := isolateUserDirs(t)
	exeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(exeDir, "accounts.json"), []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(exeDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(exeDir, 0o755) })
	r := Resolve(realEnv(exeDir))
	if r.Dir != exeDir || r.Source != SourceExeDir {
		t.Fatalf("got %+v, want existing exe dir %s", r, exeDir)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", AppDirName)); !os.IsNotExist(err) {
		t.Fatalf("config dir must not be created (err %v)", err)
	}
}

// H2 with the real filesystem: --appimage-extract-and-run gives a writable
// temp exe dir; $APPIMAGE must send the data to the config dir instead.
func TestResolve_AppImageExtractAndRun(t *testing.T) {
	if !xdgOS() {
		t.Skip("XDG config dir only")
	}
	isolateUserDirs(t)
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	exeDir := t.TempDir() // writable, like a /tmp extraction
	t.Setenv("APPIMAGE", filepath.Join(t.TempDir(), "GDriveTools.AppImage"))
	r := Resolve(realEnv(exeDir))
	if want := filepath.Join(xdg, AppDirName); r.Dir != want || r.Source != SourceUserConfig {
		t.Fatalf("got %+v, want %s", r, want)
	}
	t.Setenv("APPIMAGE", "")
	t.Setenv("APPDIR", exeDir)
	if r := Resolve(realEnv(exeDir)); r.Source != SourceUserConfig {
		t.Fatalf("APPDIR only: got %+v", r)
	}
}

// L5: a config dir that stays group/other-accessible is rejected.
func TestEnsurePrivateDir_FailsWhenStillOpen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions only")
	}
	dir := filepath.Join(t.TempDir(), AppDirName)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	orig := chmod
	chmod = func(string, os.FileMode) error { return os.ErrPermission } // not the owner
	t.Cleanup(func() { chmod = orig })
	if err := ensurePrivateDir(dir); err == nil {
		t.Fatal("ensurePrivateDir accepted a 0755 dir it could not tighten")
	}
	chmod = orig
	if err := ensurePrivateDir(dir); err != nil {
		t.Fatalf("tightenable dir rejected: %v", err)
	}
	assertPerm(t, dir, 0o700)

	// The resolver then falls back instead of using the open dir.
	env := Env{
		GOOS:             "linux",
		Executable:       func() (string, error) { return "/opt/app/GDriveTools", nil },
		UserConfigDir:    func() (string, error) { return filepath.Dir(dir), nil },
		Writable:         func(string) bool { return false },
		EnsurePrivateDir: func(string) error { return os.ErrPermission },
	}
	if r := Resolve(env); r.Source != SourceFallback {
		t.Fatalf("got %+v, want fallback", r)
	}
}

func TestLegacyLookups(t *testing.T) {
	for _, c := range []struct {
		src  Source
		want bool
	}{{SourceExeDir, true}, {SourceFallback, true}, {SourceOverride, true}, {SourceUserConfig, false}} {
		restore := OverrideResult(Result{Dir: t.TempDir(), Source: c.src})
		if got := LegacyLookups(); got != c.want {
			t.Errorf("%v: LegacyLookups() = %v, want %v", c.src, got, c.want)
		}
		restore()
	}
}
