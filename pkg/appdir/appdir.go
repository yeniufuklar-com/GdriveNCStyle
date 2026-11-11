// Package appdir is the single source of truth for the application's data
// directory: the folder that holds config.json, accounts.json,
// credentials.json, tokens/, queue.db, logs/, favorites.json,
// remote_profiles.json, known_hosts.json, .master_key and lang/.
//
// Rule:
//   - Windows: always the executable's directory (the installer grants Users
//     modify rights on it; VirtualStore handling stays in the caller).
//   - Other OSes: the executable's directory when it is really writable
//     (probed by creating and removing a temporary file), otherwise
//     <os.UserConfigDir()>/GDriveTools (~/.config/GDriveTools, honouring
//     XDG_CONFIG_HOME), created 0700.
//   - If neither is usable, the pre-existing behaviour is kept: the
//     executable's directory, or "." when the executable is unknown.
//
// The result is resolved once per process and cached; tests can replace it
// with Override.
//
// This package must only import the standard library so every other package
// (config, logger, gdrive, ncommander, main) can use it without cycles.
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
	}
	return "unknown"
}

// Result is a resolved data directory.
type Result struct {
	Dir    string // data directory
	Source Source
	ExeDir string // directory of the executable ("" when unknown)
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
}

// DefaultEnv returns the real environment of the running process.
func DefaultEnv() Env {
	return Env{
		GOOS:             runtime.GOOS,
		Executable:       os.Executable,
		UserConfigDir:    os.UserConfigDir,
		Writable:         ProbeWritable,
		EnsurePrivateDir: ensurePrivateDir,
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
		return Result{Dir: exeDir, Source: SourceExeDir, ExeDir: exeDir}
	}

	if exeDir != "" && env.Writable != nil && env.Writable(exeDir) {
		return Result{Dir: exeDir, Source: SourceExeDir, ExeDir: exeDir}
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

// ensurePrivateDir creates dir with 0700 and tightens an existing directory
// that is open to group/others (best effort; fails silently when the user
// does not own it).
func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		_ = os.Chmod(dir, 0o700)
	}
	if !ProbeWritable(dir) {
		return &os.PathError{Op: "probe", Path: dir, Err: os.ErrPermission}
	}
	return nil
}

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

// IsExeDir reports whether the data directory is the executable's directory
// (portable / developer layout, and always on Windows).
func IsExeDir() bool {
	r := Info()
	return r.ExeDir != "" && r.Dir == r.ExeDir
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
