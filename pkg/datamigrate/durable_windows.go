//go:build windows

package datamigrate

import (
	"golang.org/x/sys/windows"
)

// renameDurable renames with MOVEFILE_WRITE_THROUGH: MoveFileEx returns only
// after the rename is flushed to disk. The target never exists here (the
// commit moves conflicting entries aside first), so no REPLACE_EXISTING.
func renameDurable(from, to string) error {
	f, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	t, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(f, t, windows.MOVEFILE_WRITE_THROUGH)
}

// syncDir is a no-op on Windows: directories cannot be flushed through a
// normal handle; renames are written through instead.
func syncDir(string) {}

// replaceDurable renames over an existing file, written through.
func replaceDurable(from, to string) error {
	f, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	t, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(f, t, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
