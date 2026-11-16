//go:build windows

package appdir

import (
	"errors"

	"golang.org/x/sys/windows"
)

// knownFolder resolves a Windows known folder with SHGetKnownFolderPath
// (immune to a tampered %ProgramFiles% / %LOCALAPPDATA% in the environment).
func knownFolder(id KnownFolderID) (string, error) {
	var kf *windows.KNOWNFOLDERID
	switch id {
	case KnownFolderProgramFiles:
		kf = windows.FOLDERID_ProgramFiles
	case KnownFolderProgramFilesX86:
		kf = windows.FOLDERID_ProgramFilesX86
	case KnownFolderProgramFilesX64:
		kf = windows.FOLDERID_ProgramFilesX64 // not supported for 32-bit processes; error is fine
	case KnownFolderLocalAppData:
		kf = windows.FOLDERID_LocalAppData
	case KnownFolderRoamingAppData:
		kf = windows.FOLDERID_RoamingAppData
	default:
		return "", errors.New("unknown known folder")
	}
	return windows.KnownFolderPath(kf, windows.KF_FLAG_DONT_VERIFY)
}
