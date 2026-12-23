// Package fsutil provides small filesystem helpers with no project dependencies.
package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

// Test seams of replaceFile.
var (
	renameFile       = os.Rename
	retryBusyReplace = runtime.GOOS == "windows"
)

// replaceBusyLimit bounds how long replaceFile waits for a busy target.
const replaceBusyLimit = 2 * time.Second

// replaceFile renames tmpName over path. Windows refuses to replace a file
// that somebody has open, even only for a short read (another part of the
// program, a virus scanner, a backup tool), so there the rename is tried again
// for a bounded time. If the target stays busy the error is returned and the
// old file is untouched; it is never written in place.
func replaceFile(tmpName, path string) error {
	deadline := time.Now().Add(replaceBusyLimit)
	wait := time.Millisecond
	for {
		err := renameFile(tmpName, path)
		if err == nil || !retryBusyReplace || !targetBusy(err) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(wait)
		wait = min(2*wait, 50*time.Millisecond)
	}
}

// targetBusy reports the Windows errors of a file that is open elsewhere:
// ERROR_ACCESS_DENIED (5), ERROR_SHARING_VIOLATION (32), ERROR_LOCK_VIOLATION (33).
func targetBusy(err error) bool {
	var errno syscall.Errno
	return errors.As(err, &errno) && (errno == 5 || errno == 32 || errno == 33)
}

// WriteFileAtomic writes data to path atomically: it writes to a temp file in
// the same directory, syncs, then renames over the target. On any failure the
// temp file is removed and an existing target is left untouched.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) (err error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	closed := false
	defer func() {
		if err != nil {
			if !closed {
				_ = tmp.Close()
			}
			_ = os.Remove(tmpName)
		}
	}()

	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Chmod(perm); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	closed = true
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = replaceFile(tmpName, path); err != nil {
		return err
	}

	if runtime.GOOS != "windows" {
		if d, dErr := os.Open(dir); dErr == nil {
			_ = d.Sync()
			_ = d.Close()
		}
	}
	return nil
}
