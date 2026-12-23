package appdir

import (
	"errors"
	"path/filepath"
	"testing"
)

// winEnv builds an injected Windows environment: exePath is the full
// executable path, vars the environment, flags the files that exist.
func winEnv(exePath string, vars map[string]string, flags map[string]bool, ensureErr error, ensured *[]string) Env {
	return Env{
		GOOS:       "windows",
		Executable: func() (string, error) { return exePath, nil },
		UserConfigDir: func() (string, error) {
			return "", errors.New("UserConfigDir must not be used on Windows")
		},
		Writable:         func(string) bool { return false },
		EnsurePrivateDir: func(string) error { return errors.New("EnsurePrivateDir must not be used on Windows") },
		HasAppData:       func(string) bool { return true }, // M1 must not apply on Windows
		Getenv:           func(k string) string { return vars[k] },
		FileExists:       func(p string) bool { return flags[p] },
		EnsureUserDir: func(dir string) error {
			if ensured != nil {
				*ensured = append(*ensured, dir)
			}
			return ensureErr
		},
	}
}

// winDir mimics filepath.Dir for a Windows path on any host OS.
func winDir(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '\\' || p[i] == '/' {
			return p[:i]
		}
	}
	return "."
}

func TestResolve_WindowsInstalledDecisionTable(t *testing.T) {
	std := map[string]string{
		"ProgramFiles":      `C:\Program Files`,
		"ProgramFiles(x86)": `C:\Program Files (x86)`,
		"ProgramW6432":      `C:\Program Files`,
		"LOCALAPPDATA":      `C:\Users\u\AppData\Local`,
	}
	with := func(over map[string]string) map[string]string {
		m := map[string]string{}
		for k, v := range std {
			m[k] = v
		}
		for k, v := range over {
			m[k] = v
		}
		return m
	}
	const local = `C:\Users\u\AppData\Local\GDriveTools`
	cases := []struct {
		name     string
		exe      string
		vars     map[string]string
		flags    map[string]bool
		ensure   error
		dir      string
		source   Source
		ensureOK bool // EnsureUserDir must have been called with local
	}{
		{"program files", `C:\Program Files\GDriveTools\GDriveTools.exe`, std, nil, nil, local, SourceWindowsInstalled, true},
		{"program files x86", `C:\Program Files (x86)\GDriveTools\GDriveTools.exe`, std, nil, nil, local, SourceWindowsInstalled, true},
		{"ProgramW6432 from a 32-bit process", `D:\Apps64\GDriveTools\GDriveTools.exe`,
			with(map[string]string{"ProgramFiles": `D:\Apps32`, "ProgramFiles(x86)": `D:\Apps32`, "ProgramW6432": `D:\Apps64`}), nil, nil, local, SourceWindowsInstalled, true},
		{"nested folder", `C:\Program Files\Vendor\GDriveTools\bin\GDriveTools.exe`, std, nil, nil, local, SourceWindowsInstalled, true},
		{"case differs", `c:\PROGRAM FILES\gdrivetools\GDriveTools.exe`, std, nil, nil, local, SourceWindowsInstalled, true},
		{"forward slashes", `C:/Program Files/GDriveTools/GDriveTools.exe`, std, nil, nil, local, SourceWindowsInstalled, true},
		{"env with trailing separator", `C:\Program Files\GDriveTools\GDriveTools.exe`, with(map[string]string{"ProgramFiles": `C:\Program Files\`, "ProgramW6432": `C:\Program Files\`}), nil, nil, local, SourceWindowsInstalled, true},
		{"env with forward slashes", `C:\Program Files\GDriveTools\GDriveTools.exe`, with(map[string]string{"ProgramFiles": `C:/Program Files`, "ProgramW6432": ""}), nil, nil, local, SourceWindowsInstalled, true},
		{"dot-dot staying inside", `C:\Program Files\Other\..\GDriveTools\GDriveTools.exe`, std, nil, nil, local, SourceWindowsInstalled, true},
		{"extended-length prefix", `\\?\C:\Program Files\GDriveTools\GDriveTools.exe`, std, nil, nil, local, SourceWindowsInstalled, true},
		{"LOCALAPPDATA trailing separator", `C:\Program Files\GDriveTools\GDriveTools.exe`, with(map[string]string{"LOCALAPPDATA": `C:\Users\u\AppData\Local\`}), nil, nil, local, SourceWindowsInstalled, true},

		// K1: every other place keeps the executable's directory.
		{"portable.flag under program files", `C:\Program Files\GDriveTools\GDriveTools.exe`, std,
			map[string]bool{`C:\Program Files\GDriveTools\portable.flag`: true}, nil, `C:\Program Files\GDriveTools`, SourceExeDir, false},
		{"D drive tools folder", `D:\Araçlar\GDriveTools\GDriveTools.exe`, std, nil, nil, `D:\Araçlar\GDriveTools`, SourceExeDir, false},
		{"user folder (portable zip)", `C:\Users\u\Downloads\GDriveTools-portable\GDriveTools.exe`, std, nil, nil, `C:\Users\u\Downloads\GDriveTools-portable`, SourceExeDir, false},
		{"build/bin", `C:\src\GdriveNCStyle\build\bin\GDriveTools.exe`, std, nil, nil, `C:\src\GdriveNCStyle\build\bin`, SourceExeDir, false},
		{"sibling Program Files2", `C:\Program Files2\GDriveTools\GDriveTools.exe`, std, nil, nil, `C:\Program Files2\GDriveTools`, SourceExeDir, false},
		{"sibling Program Files (x86)2", `C:\Program Files (x86)2\GDriveTools\GDriveTools.exe`, std, nil, nil, `C:\Program Files (x86)2\GDriveTools`, SourceExeDir, false},
		{"other drive same folder name", `D:\Program Files\GDriveTools\GDriveTools.exe`, std, nil, nil, `D:\Program Files\GDriveTools`, SourceExeDir, false},
		{"dot-dot escaping program files", `C:\Program Files\..\Tools\GDriveTools\GDriveTools.exe`, std, nil, nil, `C:\Program Files\..\Tools\GDriveTools`, SourceExeDir, false},
		{"exe directly in a drive root", `C:\GDriveTools.exe`, std, nil, nil, `C:`, SourceExeDir, false},
		{"program files env unset", `C:\Program Files\GDriveTools\GDriveTools.exe`,
			with(map[string]string{"ProgramFiles": "", "ProgramFiles(x86)": "", "ProgramW6432": ""}), nil, nil, `C:\Program Files\GDriveTools`, SourceExeDir, false},
		{"program files env is a drive root", `C:\Program Files\GDriveTools\GDriveTools.exe`,
			with(map[string]string{"ProgramFiles": `C:\`, "ProgramFiles(x86)": "", "ProgramW6432": ""}), nil, nil, `C:\Program Files\GDriveTools`, SourceExeDir, false},

		// No per-user dir at all (winEnv has no APPDATA / UserConfigDir):
		// a hard error, never the read-only exe dir silently.
		{"LOCALAPPDATA empty", `C:\Program Files\GDriveTools\GDriveTools.exe`, with(map[string]string{"LOCALAPPDATA": ""}), nil, nil, "", SourceWindowsNoUserDir, false},
		{"LOCALAPPDATA relative", `C:\Program Files\GDriveTools\GDriveTools.exe`, with(map[string]string{"LOCALAPPDATA": `AppData\Local`}), nil, nil, "", SourceWindowsNoUserDir, false},
		{"LOCALAPPDATA not creatable", `C:\Program Files\GDriveTools\GDriveTools.exe`, std, nil, errors.New("access denied"), "", SourceWindowsNoUserDir, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var ensured []string
			env := winEnv(c.exe, c.vars, c.flags, c.ensure, &ensured)
			exeDir := winDir(c.exe)
			dir, layout := WindowsInstalledDataDir(env, exeDir)
			switch c.source {
			case SourceWindowsInstalled:
				if layout != WindowsInstalledLocal || dir != c.dir {
					t.Fatalf("got (%q, %v), want installed layout %s", dir, layout, c.dir)
				}
			case SourceWindowsNoUserDir:
				if layout != WindowsInstalledNoUserDir || dir != "" {
					t.Fatalf("got (%q, %v), want no-user-dir", dir, layout)
				}
			default:
				if layout != WindowsPortable || dir != "" {
					t.Fatalf("got (%q, %v), want exe dir layout", dir, layout)
				}
				if exeDir != c.dir {
					t.Fatalf("test table: exe dir of %s is %s, not %s", c.exe, exeDir, c.dir)
				}
			}
			if c.ensureOK && (len(ensured) != 1 || ensured[0] != local) {
				t.Fatalf("EnsureUserDir calls %v, want [%s]", ensured, local)
			}
		})
	}
}

// Resolve wires the decision in for GOOS=windows only. Forward slashes keep
// the host's filepath.Dir meaningful on Linux; on Windows it returns the exe
// dir with backslashes, so expectations go through filepath.FromSlash.
func TestResolve_WindowsInstalledLayout(t *testing.T) {
	vars := map[string]string{
		"ProgramFiles": `C:\Program Files`,
		"LOCALAPPDATA": `C:\Users\u\AppData\Local`,
	}
	installed := winEnv("C:/Program Files/GDriveTools/GDriveTools.exe", vars, nil, nil, nil)
	r := Resolve(installed)
	if r.Dir != `C:\Users\u\AppData\Local\GDriveTools` || r.Source != SourceWindowsInstalled || r.ExeDir != filepath.FromSlash("C:/Program Files/GDriveTools") {
		t.Fatalf("installed: got %+v", r)
	}
	// M1 ("existing data in the exe dir wins") does not apply: winEnv's
	// HasAppData always reports data, yet the installed layout is chosen.

	portable := winEnv("C:/Users/u/Desktop/GDriveTools/GDriveTools.exe", vars, nil, nil, nil)
	if r := Resolve(portable); r.Dir != filepath.FromSlash("C:/Users/u/Desktop/GDriveTools") || r.Source != SourceExeDir {
		t.Fatalf("portable: got %+v", r)
	}
	flagged := winEnv("C:/Program Files/GDriveTools/GDriveTools.exe", vars,
		map[string]bool{filepath.FromSlash("C:/Program Files/GDriveTools") + `\portable.flag`: true}, nil, nil)
	if r := Resolve(flagged); r.Dir != filepath.FromSlash("C:/Program Files/GDriveTools") || r.Source != SourceExeDir {
		t.Fatalf("portable.flag: got %+v", r)
	}
	// The same environment on Linux/macOS never takes the Windows branch.
	for _, goos := range []string{"linux", "darwin"} {
		env := winEnv("/opt/Program Files/GDriveTools/GDriveTools", map[string]string{
			"ProgramFiles": "/opt/Program Files", "LOCALAPPDATA": "/home/u/local",
		}, nil, nil, nil)
		env.GOOS = goos
		env.HasAppData = func(string) bool { return false }
		env.Writable = func(string) bool { return true }
		if r := Resolve(env); r.Source != SourceExeDir || r.Dir != filepath.FromSlash("/opt/Program Files/GDriveTools") {
			t.Fatalf("%s: got %+v", goos, r)
		}
	}
}

// The exe-dir detection also consults the link-resolved path (a junction
// from a user folder into Program Files is still an installed copy).
func TestWindowsInstalledDataDir_SymlinkResolved(t *testing.T) {
	vars := map[string]string{"ProgramFiles": `C:\Program Files`, "LOCALAPPDATA": `C:\Users\u\AppData\Local`}
	env := winEnv(`C:\Users\u\link\GDriveTools.exe`, vars, nil, nil, nil)
	env.EvalSymlinks = func(p string) (string, error) {
		if p == `C:\Users\u\link` {
			return `C:\Program Files\GDriveTools`, nil
		}
		return p, nil
	}
	dir, layout := WindowsInstalledDataDir(env, `C:\Users\u\link`)
	if layout != WindowsInstalledLocal || dir != `C:\Users\u\AppData\Local\GDriveTools` {
		t.Fatalf("got %q, %v", dir, layout)
	}
	env.EvalSymlinks = func(string) (string, error) { return "", errors.New("broken link") }
	if _, layout := WindowsInstalledDataDir(env, `C:\Users\u\link`); layout != WindowsPortable {
		t.Fatal("unresolvable link outside Program Files detected as installed")
	}
}

func TestWindowsPathWithin(t *testing.T) {
	cases := []struct {
		child, parent string
		want          bool
	}{
		{`C:\Program Files\X`, `C:\Program Files`, true},
		{`C:\Program Files`, `C:\Program Files`, true},
		{`C:\Program Files\`, `c:\program files`, true},
		{`C:/Program Files/X/`, `C:\Program Files`, true},
		{`C:\Program Files2\X`, `C:\Program Files`, false},
		{`C:\Program`, `C:\Program Files`, false},
		{`D:\Program Files\X`, `C:\Program Files`, false},
		{`\\srv\share\Program Files\X`, `\\SRV\Share\Program Files`, true},
		{`\\srv\other\Program Files\X`, `\\srv\share\Program Files`, false},
		{`\\?\UNC\srv\share\Program Files\X`, `\\srv\share\Program Files`, true},
		{`Program Files\X`, `C:\Program Files`, false},   // relative
		{`C:Program Files\X`, `C:\Program Files`, false}, // drive-relative
		{`C:\X`, `C:\`, false},                           // bare root never matches
		{`C:\Program Files\..\..\..\X`, `C:\Program Files`, false},
		{``, `C:\Program Files`, false},
	}
	for _, c := range cases {
		if got := WindowsPathWithin(c.child, c.parent); got != c.want {
			t.Errorf("WindowsPathWithin(%q, %q) = %v, want %v", c.child, c.parent, got, c.want)
		}
	}
}

// In the installed layout the exe-dir conveniences are off: no legacy
// working-directory lookups, IsExeDir false.
func TestLegacyLookups_WindowsInstalled(t *testing.T) {
	restore := OverrideResult(Result{Dir: `C:\Users\u\AppData\Local\GDriveTools`, Source: SourceWindowsInstalled, ExeDir: `C:\Program Files\GDriveTools`})
	defer restore()
	if LegacyLookups() {
		t.Fatal("LegacyLookups must be false in the Windows installed layout")
	}
	if IsExeDir() {
		t.Fatal("IsExeDir must be false in the Windows installed layout")
	}
	if SourceWindowsInstalled.String() != "windows-installed" {
		t.Fatalf("String() = %q", SourceWindowsInstalled.String())
	}
}

func TestVirtualStoreDir(t *testing.T) {
	got := VirtualStoreDir("/home/u/local", "/opt/Program Files/GDriveTools")
	if want := filepath.FromSlash("/home/u/local/VirtualStore/opt/Program Files/GDriveTools"); got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

// Known folders come first, environment variables are the fallback; the
// per-user dir falls back from local to roaming, and to a hard error.
func TestWindowsInstalledDataDir_KnownFolderAndFallbackChain(t *testing.T) {
	const exeDir = `C:\Program Files\GDriveTools`
	kf := func(m map[KnownFolderID]string) func(KnownFolderID) (string, error) {
		return func(id KnownFolderID) (string, error) {
			if v, ok := m[id]; ok {
				return v, nil
			}
			return "", errors.New("not available")
		}
	}
	allOK := func(string) error { return nil }
	failFor := func(bad ...string) func(string) error {
		return func(dir string) error {
			for _, b := range bad {
				if dir == b {
					return errors.New("access denied")
				}
			}
			return nil
		}
	}
	type tc struct {
		name   string
		known  map[KnownFolderID]string
		vars   map[string]string
		ucd    string
		ensure func(string) error
		dir    string
		layout WindowsLayout
	}
	cases := []tc{
		{"known folders only (env empty)", map[KnownFolderID]string{KnownFolderProgramFiles: `C:\Program Files`, KnownFolderLocalAppData: `C:\KF\Local`},
			nil, "", allOK, `C:\KF\Local\GDriveTools`, WindowsInstalledLocal},
		{"tampered env, real known folder", map[KnownFolderID]string{KnownFolderProgramFilesX64: `C:\Program Files`},
			map[string]string{"ProgramFiles": `D:\Fake`, "LOCALAPPDATA": `C:\Users\u\AppData\Local`}, "", allOK, `C:\Users\u\AppData\Local\GDriveTools`, WindowsInstalledLocal},
		{"known folders fail, env works", nil,
			map[string]string{"ProgramFiles": `C:\Program Files`, "LOCALAPPDATA": `C:\Users\u\AppData\Local`}, "", allOK, `C:\Users\u\AppData\Local\GDriveTools`, WindowsInstalledLocal},
		{"known LocalAppData wins over env", map[KnownFolderID]string{KnownFolderLocalAppData: `C:\KF\Local`},
			map[string]string{"ProgramFiles": `C:\Program Files`, "LOCALAPPDATA": `C:\Env\Local`}, "", allOK, `C:\KF\Local\GDriveTools`, WindowsInstalledLocal},
		{"known LocalAppData unusable, env LOCALAPPDATA usable", map[KnownFolderID]string{KnownFolderLocalAppData: `C:\KF\Local`},
			map[string]string{"ProgramFiles": `C:\Program Files`, "LOCALAPPDATA": `C:\Env\Local`}, "", failFor(`C:\KF\Local\GDriveTools`), `C:\Env\Local\GDriveTools`, WindowsInstalledLocal},
		{"local unusable, known roaming", map[KnownFolderID]string{KnownFolderLocalAppData: `C:\KF\Local`, KnownFolderRoamingAppData: `C:\KF\Roaming`},
			map[string]string{"ProgramFiles": `C:\Program Files`}, "", failFor(`C:\KF\Local\GDriveTools`), `C:\KF\Roaming\GDriveTools`, WindowsInstalledRoaming},
		{"local unusable, roaming via UserConfigDir", nil,
			map[string]string{"ProgramFiles": `C:\Program Files`, "LOCALAPPDATA": `C:\Env\Local`}, `C:\Users\u\AppData\Roaming`, failFor(`C:\Env\Local\GDriveTools`), `C:\Users\u\AppData\Roaming\GDriveTools`, WindowsInstalledRoaming},
		{"local unusable, roaming via APPDATA", nil,
			map[string]string{"ProgramFiles": `C:\Program Files`, "LOCALAPPDATA": `C:\Env\Local`, "APPDATA": `C:\Env\Roaming`}, "", failFor(`C:\Env\Local\GDriveTools`), `C:\Env\Roaming\GDriveTools`, WindowsInstalledRoaming},
		{"nothing usable", map[KnownFolderID]string{KnownFolderLocalAppData: `C:\KF\Local`, KnownFolderRoamingAppData: `C:\KF\Roaming`},
			map[string]string{"ProgramFiles": `C:\Program Files`}, "", func(string) error { return errors.New("denied") }, "", WindowsInstalledNoUserDir},
		{"not installed: no Program Files known anywhere", map[KnownFolderID]string{KnownFolderLocalAppData: `C:\KF\Local`},
			nil, "", allOK, "", WindowsPortable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := winEnv(exeDir+`\GDriveTools.exe`, c.vars, nil, nil, nil)
			if c.vars == nil {
				env.Getenv = func(string) string { return "" }
			}
			env.KnownFolder = kf(c.known)
			env.EnsureUserDir = c.ensure
			env.UserConfigDir = func() (string, error) {
				if c.ucd == "" {
					return "", errors.New("none")
				}
				return c.ucd, nil
			}
			dir, layout := WindowsInstalledDataDir(env, exeDir)
			if dir != c.dir || layout != c.layout {
				t.Fatalf("got (%q, %v), want (%q, %v)", dir, layout, c.dir, c.layout)
			}
		})
	}

	// Resolve: roaming sets UserDirFallback, no user dir keeps the exe dir
	// but flags it.
	env := winEnv("C:/Program Files/GDriveTools/GDriveTools.exe", map[string]string{"ProgramFiles": `C:\Program Files`, "LOCALAPPDATA": `C:\L`, "APPDATA": `C:\R`}, nil, nil, nil)
	env.EnsureUserDir = failFor(`C:\L\GDriveTools`)
	if r := Resolve(env); r.Source != SourceWindowsInstalled || !r.UserDirFallback || r.Dir != `C:\R\GDriveTools` {
		t.Fatalf("roaming: %+v", r)
	}
	env.EnsureUserDir = func(string) error { return errors.New("denied") }
	r := Resolve(env)
	if r.Source != SourceWindowsNoUserDir || r.Dir != filepath.FromSlash("C:/Program Files/GDriveTools") {
		t.Fatalf("no user dir: %+v", r)
	}
	restore := OverrideResult(r)
	defer restore()
	if IsExeDir() || LegacyLookups() {
		t.Fatal("no-user-dir layout must not enable exe-dir conveniences")
	}
	if SourceWindowsNoUserDir.String() != "windows-no-user-dir" {
		t.Fatal(SourceWindowsNoUserDir.String())
	}
}

// The per-user dir choice is sticky: a dir that holds data (or a migration
// state) is used again, and when it is unusable this is a hard error instead
// of silently starting in the other folder.
func TestWindowsInstalledDataDir_StickyUserDir(t *testing.T) {
	const exeDir = `C:\Program Files\GDriveTools`
	vars := map[string]string{"ProgramFiles": `C:\Program Files`, "LOCALAPPDATA": `C:\L`, "APPDATA": `C:\R`}
	const localDir, roamDir = `C:\L\GDriveTools`, `C:\R\GDriveTools`
	cases := []struct {
		name    string
		files   map[string]bool
		badDirs []string
		dir     string
		layout  WindowsLayout
	}{
		{"fresh, local usable", nil, nil, localDir, WindowsInstalledLocal},
		{"fresh, local unusable -> roaming", nil, []string{localDir}, roamDir, WindowsInstalledRoaming},
		{"roaming holds data, local usable again -> stay roaming", map[string]bool{roamDir + `\config.json`: true}, nil, roamDir, WindowsInstalledRoaming},
		{"roaming holds the marker -> stay roaming", map[string]bool{roamDir + `\.migrated-from-programfiles`: true}, nil, roamDir, WindowsInstalledRoaming},
		{"local holds data, transiently unusable -> hard error, never roaming", map[string]bool{localDir + `\accounts.json`: true}, []string{localDir}, "", WindowsInstalledNoUserDir},
		{"local holds a journal, unusable -> hard error", map[string]bool{localDir + `\.migration-journal`: true}, []string{localDir}, "", WindowsInstalledNoUserDir},
		{"local holds pending, unusable -> hard error", map[string]bool{localDir + `\.migration-pending`: true}, []string{localDir}, "", WindowsInstalledNoUserDir},
		{"both hold data -> local wins", map[string]bool{localDir + `\config.json`: true, roamDir + `\config.json`: true}, nil, localDir, WindowsInstalledLocal},
		{"roaming holds data but unusable -> hard error", map[string]bool{roamDir + `\config.json`: true}, []string{roamDir}, "", WindowsInstalledNoUserDir},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := winEnv(exeDir+`\GDriveTools.exe`, vars, c.files, nil, nil)
			env.EnsureUserDir = func(d string) error {
				for _, b := range c.badDirs {
					if d == b {
						return errors.New("denied")
					}
				}
				return nil
			}
			dir, layout := WindowsInstalledDataDir(env, exeDir)
			if dir != c.dir || layout != c.layout {
				t.Fatalf("got (%q, %v), want (%q, %v)", dir, layout, c.dir, c.layout)
			}
		})
	}
}
