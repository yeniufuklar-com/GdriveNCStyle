//go:build !windows

package datamigrate

import "os"

// renameDurable renames and then flushes the parent directories so the
// rename survives a power loss.
func renameDurable(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return err
	}
	syncDir(parentDir(from))
	if pf, pt := parentDir(from), parentDir(to); pf != pt {
		syncDir(pt)
	}
	return nil
}

// syncDir fsyncs a directory (best effort).
func syncDir(dir string) {
	if !syncEnabled {
		return
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// replaceDurable renames over an existing file and flushes the directory.
func replaceDurable(from, to string) error { return renameDurable(from, to) }
