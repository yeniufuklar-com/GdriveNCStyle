//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/windows"
)

var (
	sessionGuardOnce   sync.Once
	sessionGuardHandle windows.Handle
	sessionGuardResult sessionGuardState
)

// otherInstanceAlive opens (creating if needed) the named mutex
// Global\GDriveTools-<hash of the data dir> and keeps the handle for the
// whole process lifetime; Windows closes it when the process ends, also on a
// crash. The data dir is per user, so the hash keeps users apart while the
// Global\ namespace also catches an instance in another session of the same
// user (e.g. a RunAs / remote session). The mutex is never locked: only its
// existence is used, so goroutine/thread affinity does not matter.
func otherInstanceAlive(dataDir string) sessionGuardState {
	sessionGuardOnce.Do(func() {
		sessionGuardResult = guardUnknown
		sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(dataDir))))
		name, err := windows.UTF16PtrFromString(`Global\GDriveTools-` + hex.EncodeToString(sum[:8]))
		if err != nil {
			return
		}
		h, err := windows.CreateMutex(nil, false, name)
		if h != 0 {
			sessionGuardHandle = h // kept open on purpose
		}
		switch {
		case h != 0 && err == nil:
			sessionGuardResult = guardAlone
		case errors.Is(err, windows.ERROR_ALREADY_EXISTS):
			sessionGuardResult = guardShared
		case errors.Is(err, windows.ERROR_ACCESS_DENIED):
			// Created by a process with another integrity level: it exists.
			sessionGuardResult = guardShared
		}
	})
	return sessionGuardResult
}

// releaseSessionGuard closes this process's handle on the session mutex. A
// blocked instance calls it before showing its message, so that while the
// message box is open it does not itself count as a live instance.
func releaseSessionGuard() {
	if sessionGuardHandle != 0 {
		_ = windows.CloseHandle(sessionGuardHandle)
		sessionGuardHandle = 0
	}
}
