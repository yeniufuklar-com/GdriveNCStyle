package ncommander

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/i18n"
)

// ---------------------------------------------------------
// One process owns the embedded Tailscale node
// ---------------------------------------------------------

type tailscaleBusyError struct{}

func (tailscaleBusyError) Error() string {
	return i18n.T("log_ncshare_tailscale_008", "Gömülü Tailscale şu anda başka bir süreçte çalışıyor (paylaşım servisi veya açık uygulama)")
}

// ErrTailscaleNodeBusy reports that another process owns the embedded node.
var ErrTailscaleNodeBusy error = tailscaleBusyError{}

var (
	tsnetBlocked       atomic.Bool
	tsnetProbeInterval = 250 * time.Millisecond
)

// SetEmbeddedTailscaleBlocked stops this process from creating a node; one that
// already runs keeps working.
func SetEmbeddedTailscaleBlocked(blocked bool) { tsnetBlocked.Store(blocked) }

// EmbeddedTailscaleRunning reports whether this process runs the embedded node.
func EmbeddedTailscaleRunning() bool {
	tsnetMu.Lock()
	defer tsnetMu.Unlock()
	return tsnetServer != nil
}

// HasSavedTailscaleLogin reports whether an embedded Tailscale login is stored.
func HasSavedTailscaleLogin() bool { return hasSavedTsnetState() }

// WaitEmbeddedTailscaleFree waits until no other process holds the node lock.
// It does not keep the lock. It returns ErrTailscaleNodeBusy when ctx ends
// first and the real cause at once when the lock cannot be used.
func WaitEmbeddedTailscaleFree(ctx context.Context) error {
	for {
		err := probeTsnetLock()
		if !errors.Is(err, ErrTailscaleNodeBusy) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(tsnetProbeInterval):
		}
	}
}

func probeTsnetLock() error {
	// Under tsnetMu, so the probe never makes a start in this process look busy.
	tsnetMu.Lock()
	defer tsnetMu.Unlock()
	if tsnetServer != nil {
		return nil
	}
	if tsnetClosing != nil {
		return ErrTailscaleNodeBusy
	}
	l, err := acquireTsnetLock(tsnetLockPath())
	if err != nil {
		return err
	}
	l.release()
	return nil
}

// tsnetLockPath is beside the state directory, which logout deletes. The file
// itself is never deleted: a deleted file could be locked twice.
func tsnetLockPath() string {
	return appdir.Path("tsnet-state.lock")
}

// tsnetLock is an operating system file lock; a crash releases it too.
type tsnetLock struct{ f *os.File }

func acquireTsnetLock(path string) (*tsnetLock, error) {
	f, err := openTsnetLockFile(path)
	if err == nil {
		if err = lockTsnetFile(f); err == nil {
			return &tsnetLock{f: f}, nil
		}
		_ = f.Close()
		if errors.Is(err, ErrTailscaleNodeBusy) {
			return nil, ErrTailscaleNodeBusy
		}
	}
	return nil, fmt.Errorf("%s: %w", i18n.T("log_ncshare_tailscale_009", "Gömülü Tailscale kilit dosyası kullanılamıyor"), err)
}

// openTsnetLockFile falls back to read-only: a file made by another account
// (the service as LocalSystem) may only be readable, which is enough to lock it.
func openTsnetLockFile(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if errors.Is(err, os.ErrPermission) {
		if ro, roErr := os.Open(path); roErr == nil {
			return ro, nil
		}
	}
	return f, err
}

func (l *tsnetLock) release() {
	if l == nil || l.f == nil {
		return
	}
	unlockTsnetFile(l.f)
	_ = l.f.Close()
}
