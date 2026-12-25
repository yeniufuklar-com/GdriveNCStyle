//go:build !windows

package ncommander

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func lockTsnetFile(f *os.File) error {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return ErrTailscaleNodeBusy
	}
	return err
}

func unlockTsnetFile(f *os.File) {
	_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
}
