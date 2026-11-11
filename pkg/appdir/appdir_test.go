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
		GOOS:       "windows",
		Executable: func() (string, error) { return filepath.Join("C:", "Program Files", "GDriveTools", "GDriveTools.exe"), nil },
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
