package ncommander

import (
	"runtime"
	"strings"
)

// targetNameOS is the platform whose file name rules apply to local targets
// (a variable so tests can exercise the Windows rules on any OS).
var targetNameOS = runtime.GOOS

// targetChildName returns the name an item gets inside a target folder.
// Remote sources (Google Drive, FTP, SFTP) allow names that a Windows file
// system rejects, e.g. "[2026-12-11 00:28] ...png" with ':'. Writing such a
// name locally fails at the final rename ("The filename, directory name, or
// volume label syntax is incorrect"), so for a local target on Windows the
// name is made valid. Every other target keeps the name unchanged.
func targetChildName(kind FileSourceKind, name string) string {
	if kind != SourceLocal || targetNameOS != "windows" {
		return name
	}
	return sanitizeWindowsName(name)
}

// sanitizeWindowsName replaces characters Windows forbids in a path component
// with '_', drops trailing dots/spaces (Windows strips them silently) and
// prefixes reserved device names (CON, NUL, COM1...). The length is kept, so
// distinct long names do not collide.
func sanitizeWindowsName(name string) string {
	if name == "" || name == "." || name == ".." {
		return name
	}
	clean := strings.Map(func(r rune) rune {
		switch {
		case r < 0x20 || r == 0x7f:
			return '_'
		case strings.ContainsRune(`<>:"/\|?*`, r):
			return '_'
		}
		return r
	}, name)
	clean = strings.TrimRight(clean, " .")
	if clean == "" {
		return fallbackOpenFileName
	}
	stem := clean
	if i := strings.IndexByte(stem, '.'); i >= 0 {
		stem = stem[:i]
	}
	if windowsReservedNames[strings.ToUpper(strings.TrimSpace(stem))] {
		clean = "_" + clean
	}
	return clean
}
