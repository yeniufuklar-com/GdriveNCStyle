package main

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/i18n"
	"gdrive_mirror_wails/pkg/ncommander"
)

// The embedded Tailscale node has one owner. While the share service is
// attached that is the service, so the app gives its own node up.

const tailscaleYieldInterval = 5 * time.Second

type tailscaleYield struct {
	warned atomic.Bool

	mu     sync.Mutex // watcher lifecycle
	cancel context.CancelFunc
	done   chan struct{}

	// Test seams; nil means the real thing.
	running func() bool
	close   func() error
	hosting func() bool
	attach  func() bool
}

func (a *App) tailscaleNodeRunning() bool {
	if a.tsYield.running != nil {
		return a.tsYield.running()
	}
	return ncommander.EmbeddedTailscaleRunning()
}

func (a *App) hostsShares() bool {
	if a.tsYield.hosting != nil {
		return a.tsYield.hosting()
	}
	if a.ncManager == nil {
		return false
	}
	hm := a.ncManager.HostManager()
	return hm != nil && len(hm.GetShares()) > 0
}

func (a *App) shareServiceAttached() bool {
	a.shareSvcMu.RLock()
	defer a.shareSvcMu.RUnlock()
	return a.shareSvcClient != nil
}

// giveWayTailscaleNode closes the app's node for the attached service. It runs
// in its own goroutine: closing can take a while.
func (a *App) giveWayTailscaleNode() {
	if !a.shareServiceAttached() {
		return
	}
	if a.hostsShares() {
		if a.tailscaleNodeRunning() && a.tsYield.warned.CompareAndSwap(false, true) {
			a.LogToUI("WARNING", i18n.T("log_app_shareservice_013", "Paylaşım servisine bağlanıldı ancak bu pencere hâlâ paylaşım barındırdığı için gömülü Tailscale burada açık kalıyor."))
		}
		return
	}
	closeNode := a.tsYield.close
	if closeNode == nil {
		closeNode = ncommander.CloseEmbeddedTailscale
	}
	_ = closeNode()
}

// checkTailscaleYield looks for a service started behind the app's back (by the
// system) while the app holds the node.
func (a *App) checkTailscaleYield() {
	if a.shareServiceAttached() || !a.tailscaleNodeRunning() || a.hostsShares() {
		return
	}
	attach := a.tsYield.attach
	if attach == nil {
		attach = a.tryAttachShareService
	}
	if attach() {
		a.LogToUI("INFO", i18n.T("log_app_006", "Paylaşım servisi arka planda çalışıyor — yerel IPC üzerinden bağlanıldı."))
		a.emit("nc:shares-changed", map[string]string{"action": "service_attached"})
	}
}

// startTailscaleYieldWatcher starts the watcher (at most one) until shutdown.
func (a *App) startTailscaleYieldWatcher(interval time.Duration) {
	a.tsYield.mu.Lock()
	defer a.tsYield.mu.Unlock()
	if a.tsYield.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	a.tsYield.cancel, a.tsYield.done = cancel, done
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				a.checkTailscaleYield()
			}
		}
	}()
}

// stopTailscaleYieldWatcher also waits, so no late attach follows a detach.
func (a *App) stopTailscaleYieldWatcher() {
	a.tsYield.mu.Lock()
	cancel, done := a.tsYield.cancel, a.tsYield.done
	a.tsYield.cancel, a.tsYield.done = nil, nil
	a.tsYield.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}
