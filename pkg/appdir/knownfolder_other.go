//go:build !windows

package appdir

import "errors"

// knownFolder is only available on Windows.
func knownFolder(KnownFolderID) (string, error) {
	return "", errors.New("known folders are a Windows feature")
}
