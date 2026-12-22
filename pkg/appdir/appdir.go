// Package appdir is the single source of truth for the application's data
// directory: the folder that holds config.json, accounts.json,
// dropbox_accounts.json, credentials.json, tokens/, queue.db, logs/, favorites.json,
// remote_profiles.json, known_hosts.json, .master_key and lang/.
//
// Rule:
//   - Windows, installed layout: when the executable's directory lies under
//     a Program Files folder (known-folder API first, %ProgramFiles%,
//     %ProgramFiles(x86)% and %ProgramW6432% as fallback) and there is no
//     portable.flag next to the executable, the per-user
//     %LOCALAPPDATA%\GDriveTools (created on demand); if that is unusable
//     %APPDATA%\GDriveTools (UserDirFallback); if neither is usable the
//     executable's directory is kept but flagged SourceWindowsNoUserDir so
//     the app can show a hard error instead of silently failing writes. Program Files is not
//     writable for normal users and must not be made writable for them (the
//     installer used to grant Users modify rights there, which exposed the
//     program files and every user's tokens). Existing data in the
//     executable's directory is moved by the caller (pkg/datamigrate), so the
//     "existing data wins" rule below is deliberately NOT applied here.
//   - Windows otherwise (portable ZIP, build/bin, any other folder, or
//     %LOCALAPPDATA% unusable): the executable's directory, exactly as
//     before (VirtualStore handling stays in the caller).
//   - Other OSes, inside an AppImage ($APPIMAGE or $APPDIR set): always
//     <os.UserConfigDir()>/GDriveTools. The executable's directory is either
//     a read-only mount or, with --appimage-extract-and-run, a temporary
//     extraction that is deleted on exit.
//   - Other OSes otherwise: the executable's directory when it already holds
//     app data (config.json, accounts.json, credentials.json, tokens/,
//     queue.db; so a read-only remount or full disk never hides existing
//     accounts) or is really writable (probed by creating and removing a
//     temporary file); otherwise <os.UserConfigDir()>/GDriveTools
//     (~/.config/GDriveTools, honouring XDG_CONFIG_HOME), created 0700.
//   - If neither is usable, the pre-existing behaviour is kept: the
//     executable's directory, or "." when the executable is unknown.
//
// The result is resolved once per process and cached; tests can replace it
// with Override.
//
// This package must only import the standard library (plus, in its
// Windows-only known-folder file, golang.org/x/sys/windows) so every other
// package (config, logger, gdrive, ncommander, main) can use it without
// cycles.
package appdir

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
)

// AppDirName is the folder created under the user config dir.
const AppDirName = "GDriveTools"

// Source tells why a directory was chosen.
type Source int

const (
	// SourceExeDir: the executable's directory (Windows, or writable on other OSes).
	SourceExeDir Source = iota
	// SourceUserConfig: <UserConfigDir>/GDriveTools because the executable's
	// directory is not writable (or unknown).
	SourceUserConfig
	// SourceFallback: nothing usable was found; today's behaviour is kept
	// (executable's directory, or the working directory).
	SourceFallback
	// SourceOverride: set by Override (tests).
	SourceOverride
	// SourceWindowsInstalled: %LOCALAPPDATA%\GDriveTools (or, with
	// Result.UserDirFallback, %APPDATA%\GDriveTools) because the executable
	// is installed under Program Files (Windows only).
	SourceWindowsInstalled
	// SourceWindowsNoUserDir: installed under Program Files but no per-user
	// directory is usable; Dir is the (normally read-only) executable's
	// directory and the app reports a hard error (Windows only).
	SourceWindowsNoUserDir
)

func (s Source) String() string {
	switch s {
	case SourceExeDir:
		return "exe-dir"
	case SourceUserConfig:
		return "user-config"
	case SourceFallback:
		return "fallback"
	case SourceOverride:
		return "override"
	case SourceWindowsInstalled:
		return "windows-installed"
	case SourceWindowsNoUserDir:
		return "windows-no-user-dir"
	}
	return "unknown"
}

// Result is a resolved data directory.
type Result struct {
	Dir    string // data directory
	Source Source
	ExeDir string // directory of the executable ("" when unknown)
	// UserDirFallback: Windows installed layout using the roaming
	// %APPDATA%\GDriveTools because %LOCALAPPDATA% was unusable.
	UserDirFallback bool
}

// Env holds the inputs of Resolve so the decision can be tested with an
// injected GOOS and fake filesystem probes.
type Env struct {
	GOOS          string
	Executable    func() (string, error)
	UserConfigDir func() (string, error)
	// Writable reports whether files can be created in dir.
	Writable func(dir string) bool
	// EnsurePrivateDir creates dir (and parents) for the user-config
	// fallback with 0700 permissions on the leaf.
	EnsurePrivateDir func(dir string) error
	// HasAppData reports whether dir already contains app data.
	HasAppData func(dir string) bool
	// Getenv reads an environment variable (AppImage detection; on Windows
	// %ProgramFiles%, %ProgramFiles(x86)%, %ProgramW6432% and %LOCALAPPDATA%).
	// nil means "no environment": the Windows installed layout is then never
	// detected.
	Getenv func(key string) string
	// FileExists reports whether a regular file exists (Windows:
	// portable.flag next to the executable). nil means "no file".
	FileExists func(path string) bool
	// EnsureUserDir creates the Windows per-user data directory
	// (%LOCALAPPDATA%\GDriveTools) and checks that it is writable. nil means
	// the real implementation.
	EnsureUserDir func(dir string) error
	// EvalSymlinks resolves links in the executable's directory (Windows
	// installed-layout detection also looks at the resolved path). Optional.
	EvalSymlinks func(path string) (string, error)
	// KnownFolder resolves a Windows known folder (SHGetKnownFolderPath).
	// nil, or an error, falls back to the environment variables.
	KnownFolder func(id KnownFolderID) (string, error)
}

// appDataMarkers are the entries whose presence marks a directory as an
// existing data directory.
var appDataMarkers = []string{"config.json", "accounts.json", "dropbox_accounts.json", "credentials.json", "tokens", "queue.db"}

// HasAppData reports whether dir contains any of the app data markers.
func HasAppData(dir string) bool {
	for _, name := range appDataMarkers {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

// inAppImage reports whether the process runs from an AppImage.
func inAppImage(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	return getenv("APPIMAGE") != "" || getenv("APPDIR") != ""
}

// DefaultEnv returns the real environment of the running process.
func DefaultEnv() Env {
	return Env{
		GOOS:             runtime.GOOS,
		Executable:       os.Executable,
		UserConfigDir:    os.UserConfigDir,
		Writable:         ProbeWritable,
		EnsurePrivateDir: ensurePrivateDir,
		HasAppData:       HasAppData,
		Getenv:           os.Getenv,
		FileExists:       regularFileExists,
		EnsureUserDir:    ensureUserDir,
		EvalSymlinks:     filepath.EvalSymlinks,
		KnownFolder:      knownFolder,
	}
}

// Resolve applies the data directory rule. It never fails: when nothing is
// usable it returns the pre-existing behaviour with SourceFallback.
func Resolve(env Env) Result {
	exeDir := ""
	if env.Executable != nil {
		if exe, err := env.Executable(); err == nil && exe != "" {
			exeDir = filepath.Dir(exe)
		}
	}

	if env.GOOS == "windows" {
		if exeDir == "" {
			return Result{Dir: ".", Source: SourceFallback}
		}
		switch dir, layout := WindowsInstalledDataDir(env, exeDir); layout {
		case WindowsInstalledLocal:
			return Result{Dir: dir, Source: SourceWindowsInstalled, ExeDir: exeDir}
		case WindowsInstalledRoaming:
			return Result{Dir: dir, Source: SourceWindowsInstalled, ExeDir: exeDir, UserDirFallback: true}
		case WindowsInstalledNoUserDir:
			return Result{Dir: exeDir, Source: SourceWindowsNoUserDir, ExeDir: exeDir}
		}
		return Result{Dir: exeDir, Source: SourceExeDir, ExeDir: exeDir}
	}

	if exeDir != "" && !inAppImage(env.Getenv) {
		if env.HasAppData != nil && env.HasAppData(exeDir) {
			return Result{Dir: exeDir, Source: SourceExeDir, ExeDir: exeDir}
		}
		if env.Writable != nil && env.Writable(exeDir) {
			return Result{Dir: exeDir, Source: SourceExeDir, ExeDir: exeDir}
		}
	}

	if env.UserConfigDir != nil {
		if base, err := env.UserConfigDir(); err == nil && base != "" {
			dir := filepath.Join(base, AppDirName)
			ensure := env.EnsurePrivateDir
			if ensure == nil {
				ensure = ensurePrivateDir
			}
			if err := ensure(dir); err == nil {
				return Result{Dir: dir, Source: SourceUserConfig, ExeDir: exeDir}
			}
		}
	}

	if exeDir != "" {
		return Result{Dir: exeDir, Source: SourceFallback, ExeDir: exeDir}
	}
	return Result{Dir: ".", Source: SourceFallback}
}

// ProbeWritable reports whether a file can really be created (and removed)
// in dir. Mode bits are not trusted: read-only mounts (AppImage squashfs),
// ACLs and root-owned directories are all caught by the real attempt.
func ProbeWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".gdt-write-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	return os.Remove(name) == nil
}

// regularFileExists reports whether path names an existing non-directory.
func regularFileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}

// ensureUserDir creates the Windows per-user data directory and checks that
// it is a writable directory. Windows ACLs of %LOCALAPPDATA% already make it
// private to the user, so no mode bits are checked (they are meaningless
// there).
func ensureUserDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return &os.PathError{Op: "stat", Path: dir, Err: os.ErrInvalid}
	}
	if !ProbeWritable(dir) {
		return &os.PathError{Op: "probe", Path: dir, Err: os.ErrPermission}
	}
	return nil
}

// ensurePrivateDir creates dir with 0700 and tightens an existing directory
// that is open to group/others. It fails when the directory stays
// group/other-accessible (e.g. owned by another user) or is not writable.
func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return &os.PathError{Op: "stat", Path: dir, Err: os.ErrInvalid}
	}
	if fi.Mode().Perm()&0o077 != 0 {
		_ = chmod(dir, 0o700)
		if fi, err = os.Stat(dir); err != nil {
			return err
		}
		if fi.Mode().Perm()&0o077 != 0 {
			return &os.PathError{Op: "chmod", Path: dir, Err: os.ErrPermission}
		}
	}
	if !ProbeWritable(dir) {
		return &os.PathError{Op: "probe", Path: dir, Err: os.ErrPermission}
	}
	return nil
}

// chmod is os.Chmod; a test hook to simulate a directory the user cannot
// tighten (owned by someone else).
var chmod = os.Chmod

var (
	mu     sync.Mutex
	cached *Result
)

// Info returns the cached resolution, resolving it on first use.
func Info() Result {
	mu.Lock()
	defer mu.Unlock()
	if cached == nil {
		r := Resolve(DefaultEnv())
		cached = &r
	}
	return *cached
}

// Dir returns the application data directory.
func Dir() string { return Info().Dir }

// Path joins elem onto the data directory.
func Path(elem ...string) string {
	return filepath.Join(append([]string{Dir()}, elem...)...)
}

// ExeDir returns the executable's directory ("" when unknown).
func ExeDir() string { return Info().ExeDir }

// LegacyLookups reports whether the developer/portable fallbacks (files in
// the working directory and in ./build/bin) may be consulted. They are only
// honoured when the data directory is the executable's directory (or the
// pre-existing behaviour is in effect, or a test override); in the
// user-config layout the working directory is typically $HOME and must
// never be read, moved or written.
func LegacyLookups() bool {
	switch Info().Source {
	case SourceExeDir, SourceFallback, SourceOverride:
		return true
	}
	return false
}

// IsExeDir reports whether the data directory is the executable's directory
// (portable / developer layout; on Windows everything except the installed
// Program Files layout).
func IsExeDir() bool {
	r := Info()
	return r.ExeDir != "" && r.Dir == r.ExeDir && r.Source != SourceWindowsNoUserDir
}

// Override replaces the cached data directory (tests). The returned function
// restores the previous state.
func Override(dir string) (restore func()) {
	return OverrideResult(Result{Dir: dir, Source: SourceOverride, ExeDir: dir})
}

// OverrideResult replaces the cached resolution with r (tests that need a
// data directory different from the executable's directory).
func OverrideResult(r Result) (restore func()) {
	mu.Lock()
	prev := cached
	cached = &r
	mu.Unlock()
	return func() {
		mu.Lock()
		cached = prev
		mu.Unlock()
	}
}
