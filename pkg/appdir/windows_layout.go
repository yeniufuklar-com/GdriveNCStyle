package appdir

import (
	"path/filepath"
	"strings"
)

// PortableFlagFile, placed next to GDriveTools.exe, forces the portable
// (executable's directory) layout on Windows even under Program Files.
const PortableFlagFile = "portable.flag"

// programFilesEnvVars are the environment variables naming the protected
// program folders on Windows (64-bit, 32-bit, and the 64-bit folder as seen
// from a 32-bit process). They are the fallback for the known folders.
var programFilesEnvVars = []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432"}

// KnownFolderID names the Windows known folders the layout decision needs.
type KnownFolderID int

const (
	KnownFolderProgramFiles KnownFolderID = iota
	KnownFolderProgramFilesX86
	KnownFolderProgramFilesX64
	KnownFolderLocalAppData
	KnownFolderRoamingAppData
)

// WindowsLayout is the outcome of the Windows layout decision.
type WindowsLayout int

const (
	// WindowsPortable: not an installed copy; the executable's directory.
	WindowsPortable WindowsLayout = iota
	// WindowsInstalledLocal: %LOCALAPPDATA%\GDriveTools.
	WindowsInstalledLocal
	// WindowsInstalledRoaming: %APPDATA%\GDriveTools (local unusable).
	WindowsInstalledRoaming
	// WindowsInstalledNoUserDir: installed, but no per-user dir is usable.
	WindowsInstalledNoUserDir
)

// WindowsInstalledDataDir is the pure Windows layout decision:
//
//	portable.flag next to the exe                    -> WindowsPortable (exe dir)
//	exe dir not under a Program Files folder         -> WindowsPortable (exe dir)
//	installed, a per-user dir already holds data or a
//	migration state (local first, then roaming)      -> that dir (sticky),
//	                                                    WindowsInstalledNoUserDir if unusable now
//	installed, %LOCALAPPDATA%\GDriveTools usable     -> WindowsInstalledLocal
//	installed, else %APPDATA%\GDriveTools usable     -> WindowsInstalledRoaming
//	installed, neither usable                        -> WindowsInstalledNoUserDir
//
// Program Files folders come from the known-folder API (env.KnownFolder) and
// the %ProgramFiles%, %ProgramFiles(x86)%, %ProgramW6432% variables (either
// match is enough). The per-user folders come from the known-folder API
// first and %LOCALAPPDATA% / os.UserConfigDir / %APPDATA% as fallback.
// Paths are compared with Windows semantics regardless of the host OS
// (case-insensitive, '/' and '\' equivalent, "." and ".." resolved, trailing
// separators ignored, whole path segments only so "Program Files2" is not
// under "Program Files"), which keeps the decision testable on Linux.
func WindowsInstalledDataDir(env Env, exeDir string) (string, WindowsLayout) {
	if exeDir == "" {
		return "", WindowsPortable
	}
	if env.FileExists != nil && env.FileExists(winJoin(exeDir, PortableFlagFile)) {
		return "", WindowsPortable
	}
	candidates := []string{exeDir}
	if env.EvalSymlinks != nil {
		if resolved, err := env.EvalSymlinks(exeDir); err == nil && resolved != "" && resolved != exeDir {
			candidates = append(candidates, resolved)
		}
	}
	if !underProgramFiles(programFilesRoots(env), candidates) {
		return "", WindowsPortable
	}
	ensure := env.EnsureUserDir
	if ensure == nil {
		ensure = ensureUserDir
	}
	getenv := env.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	dirs := func(bases []string) []string {
		var out []string
		seen := map[string]bool{}
		for _, base := range bases {
			base = strings.TrimSpace(base)
			if _, _, ok := winSegments(base); !ok {
				continue
			}
			d := winJoin(base, AppDirName)
			if !seen[strings.ToLower(d)] {
				seen[strings.ToLower(d)] = true
				out = append(out, d)
			}
		}
		return out
	}
	local := dirs([]string{knownFolderPath(env, KnownFolderLocalAppData), getenv("LOCALAPPDATA")})
	roamingBases := []string{knownFolderPath(env, KnownFolderRoamingAppData)}
	if env.UserConfigDir != nil {
		if d, err := env.UserConfigDir(); err == nil {
			roamingBases = append(roamingBases, d)
		}
	}
	roaming := dirs(append(roamingBases, getenv("APPDATA")))

	// Sticky choice: a per-user dir that already holds data (or a migration
	// state) is used again, and if it is unusable now this is a hard error
	// rather than silently starting (and migrating) somewhere else, which
	// would split the data between two folders.
	for _, set := range []struct {
		dirs   []string
		layout WindowsLayout
	}{{local, WindowsInstalledLocal}, {roaming, WindowsInstalledRoaming}} {
		for _, d := range set.dirs {
			if hasUserDirState(env, d) {
				if ensure(d) == nil {
					return d, set.layout
				}
				return "", WindowsInstalledNoUserDir
			}
		}
	}
	for _, d := range local {
		if ensure(d) == nil {
			return d, WindowsInstalledLocal
		}
	}
	for _, d := range roaming {
		if ensure(d) == nil {
			return d, WindowsInstalledRoaming
		}
	}
	return "", WindowsInstalledNoUserDir
}

// userDirStateFiles mark a per-user data directory as in use: app data or a
// migration state (names as in pkg/datamigrate).
var userDirStateFiles = []string{"config.json", "accounts.json", "dropbox_accounts.json", ".migrated-from-programfiles", ".migration-journal", ".migration-pending"}

func hasUserDirState(env Env, dir string) bool {
	if env.FileExists == nil {
		return false
	}
	for _, n := range userDirStateFiles {
		if env.FileExists(winJoin(dir, n)) {
			return true
		}
	}
	return false
}

// knownFolderPath returns the known folder or "" when unavailable.
func knownFolderPath(env Env, id KnownFolderID) string {
	if env.KnownFolder == nil {
		return ""
	}
	p, err := env.KnownFolder(id)
	if err != nil {
		return ""
	}
	return p
}

// programFilesRoots lists the Program Files folders: known folders first,
// then the environment variables.
func programFilesRoots(env Env) []string {
	var roots []string
	for _, id := range []KnownFolderID{KnownFolderProgramFiles, KnownFolderProgramFilesX86, KnownFolderProgramFilesX64} {
		if p := knownFolderPath(env, id); p != "" {
			roots = append(roots, p)
		}
	}
	if env.Getenv != nil {
		for _, key := range programFilesEnvVars {
			if v := env.Getenv(key); v != "" {
				roots = append(roots, v)
			}
		}
	}
	return roots
}

// underProgramFiles reports whether any candidate lies inside one of roots.
func underProgramFiles(roots, candidates []string) bool {
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		for _, c := range candidates {
			if WindowsPathWithin(c, root) {
				return true
			}
		}
	}
	return false
}

// WindowsPathWithin reports whether child is parent or lies below it, using
// Windows path semantics on any host OS. Both paths must be absolute
// (drive-letter or UNC); parent must not be a bare volume root.
func WindowsPathWithin(child, parent string) bool {
	cv, cs, ok := winSegments(child)
	if !ok {
		return false
	}
	pv, ps, ok := winSegments(parent)
	if !ok || len(ps) == 0 || len(cs) < len(ps) || !strings.EqualFold(cv, pv) {
		return false
	}
	for i := range ps {
		if !strings.EqualFold(cs[i], ps[i]) {
			return false
		}
	}
	return true
}

// winSegments splits an absolute Windows path into its volume ("C:" or
// "\\server\share") and its cleaned segments. ok is false for relative or
// empty paths.
func winSegments(p string) (vol string, segs []string, ok bool) {
	p = strings.ReplaceAll(strings.TrimSpace(p), "/", `\`)
	// Extended-length prefixes: \\?\C:\..., \\?\UNC\server\share\...
	switch {
	case strings.HasPrefix(p, `\\?\UNC\`):
		p = `\\` + p[len(`\\?\UNC\`):]
	case strings.HasPrefix(p, `\\?\`), strings.HasPrefix(p, `\??\`):
		p = p[len(`\\?\`):]
	}
	var rest string
	switch {
	case len(p) >= 2 && p[1] == ':' && isASCIILetter(p[0]):
		vol, rest = p[:2], p[2:]
		if !strings.HasPrefix(rest, `\`) {
			return "", nil, false // "C:foo" is drive-relative
		}
	case strings.HasPrefix(p, `\\`):
		parts := strings.SplitN(strings.TrimLeft(p, `\`), `\`, 3)
		if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
			return "", nil, false
		}
		vol = `\\` + parts[0] + `\` + parts[1]
		if len(parts) == 3 {
			rest = `\` + parts[2]
		}
	default:
		return "", nil, false
	}
	for _, s := range strings.Split(rest, `\`) {
		switch s {
		case "", ".":
		case "..":
			if len(segs) > 0 {
				segs = segs[:len(segs)-1]
			}
		default:
			segs = append(segs, s)
		}
	}
	return vol, segs, true
}

func isASCIILetter(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') }

// winJoin appends name to a Windows directory with exactly one backslash.
func winJoin(dir, name string) string {
	return strings.TrimRight(dir, `\/`) + `\` + name
}

// VirtualStoreDir is where UAC file virtualization redirected writes of a
// legacy (manifest-less 32-bit) process into dir:
// <localAppData>\VirtualStore\<dir without its volume>. It uses the host's
// path semantics (it is only meaningful on Windows; on other OSes it is a
// plain join, which keeps the migration testable).
func VirtualStoreDir(localAppData, dir string) string {
	return filepath.Join(localAppData, "VirtualStore", strings.TrimPrefix(dir, filepath.VolumeName(dir)))
}
