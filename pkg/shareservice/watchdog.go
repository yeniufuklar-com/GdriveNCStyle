package shareservice

import (
	"context"
	"fmt"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/ncommander"
)

type tunnelBackoffState struct {
	failures  int
	nextRetry time.Time
	wasDown   bool
}

// TunnelWatchdog periodically checks active share tunnels, reconnects dropped providers
// with exponential backoff, and tracks Quick Tunnel persistence warnings.
type TunnelWatchdog struct {
	mu           sync.Mutex
	hostMgr      *ncommander.NCShareHostManager
	logger       *ServiceLogger
	alerts       *AlertDispatcher
	interval     time.Duration
	backoff      map[string]*tunnelBackoffState
	quickWarning bool
	cancel       context.CancelFunc
	wg           sync.WaitGroup
}

// NewTunnelWatchdog creates a tunnel health watchdog.
func NewTunnelWatchdog(
	hostMgr *ncommander.NCShareHostManager,
	logger *ServiceLogger,
	alerts *AlertDispatcher,
	intervalSec int,
) *TunnelWatchdog {
	if intervalSec < 10 {
		intervalSec = 30
	}
	return &TunnelWatchdog{
		hostMgr:  hostMgr,
		logger:   logger,
		alerts:   alerts,
		interval: time.Duration(intervalSec) * time.Second,
		backoff:  make(map[string]*tunnelBackoffState),
	}
}

// SetInterval updates the watchdog polling interval.
func (w *TunnelWatchdog) SetInterval(intervalSec int) {
	if intervalSec < 10 {
		intervalSec = 30
	}
	w.mu.Lock()
	w.interval = time.Duration(intervalSec) * time.Second
	w.mu.Unlock()
}

// QuickTunnelWarning reports whether any active share relies on an ephemeral Quick Tunnel URL.
func (w *TunnelWatchdog) QuickTunnelWarning() bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.quickWarning
}

// Start launches the watchdog loop.
func (w *TunnelWatchdog) Start(parent context.Context) {
	w.mu.Lock()
	if w.cancel != nil {
		w.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	w.cancel = cancel
	w.wg.Add(1)
	w.mu.Unlock()

	go func() {
		defer w.wg.Done()
		w.CheckOnce(ctx)
		for {
			w.mu.Lock()
			iv := w.interval
			w.mu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-time.After(iv):
				w.CheckOnce(ctx)
			}
		}
	}()
}

// Stop halts the watchdog loop.
func (w *TunnelWatchdog) Stop() {
	w.mu.Lock()
	cancel := w.cancel
	w.cancel = nil
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	w.wg.Wait()
}

// CheckOnce inspects all active shares' tunnels and attempts reconnects if needed.
func (w *TunnelWatchdog) CheckOnce(ctx context.Context) {
	if w.hostMgr == nil {
		return
	}
	snap := w.hostMgr.TunnelHealthSnapshot()
	now := time.Now()
	hasQuick := false
	seen := make(map[string]bool, len(snap))

	for _, item := range snap {
		seen[item.ShareID] = true
		if item.IsQuickTunnel {
			hasQuick = true
		}
		if !item.UseTunnel {
			continue
		}
		if item.ProviderActive && item.TunnelURL != "" {
			w.mu.Lock()
			st := w.backoff[item.ShareID]
			recovered := st != nil && st.wasDown
			delete(w.backoff, item.ShareID)
			w.mu.Unlock()
			if recovered && w.logger != nil {
				w.logger.Audit(AuditEntry{
					Level:     "INFO",
					Category:  "tunnel",
					Event:     "tunnel_recovered",
					ShareID:   item.ShareID,
					ShareName: item.Name,
					ShareKind: item.ShareKind,
					Status:    "ok",
					Detail:    item.TunnelURL,
				})
			}
			continue
		}

		// Tunnel is down or missing URL
		w.mu.Lock()
		st := w.backoff[item.ShareID]
		if st == nil {
			st = &tunnelBackoffState{}
			w.backoff[item.ShareID] = st
		}
		shouldRetry := !now.Before(st.nextRetry)
		firstDrop := !st.wasDown
		st.wasDown = true
		if shouldRetry {
			st.failures++
			delay := 10 * time.Second * (1 << minInt(st.failures-1, 5))
			if delay > 5*time.Minute {
				delay = 5 * time.Minute
			}
			st.nextRetry = now.Add(delay)
		}
		w.mu.Unlock()

		if firstDrop {
			if w.logger != nil {
				w.logger.Audit(AuditEntry{
					Level:     "WARN",
					Category:  "tunnel",
					Event:     "tunnel_dropped",
					ShareID:   item.ShareID,
					ShareName: item.Name,
					ShareKind: item.ShareKind,
					Status:    "reconnecting",
					Detail:    "Bulut tüneli bağlantısı koptu; otomatik yeniden bağlanılıyor",
				})
			}
			if w.alerts != nil {
				w.alerts.Notify(
					"tunnel",
					item.ShareID,
					fmt.Sprintf("[GDriveTools Uyarı] Tünel Bağlantısı Koptu: %s", item.Name),
					fmt.Sprintf("Paylaşım: %s (%s)\nBulut tüneli bağlantısı kesildi. Servis otomatik olarak yeniden bağlanmayı deniyor.", item.Name, item.ShareID),
				)
			}
		}

		if shouldRetry {
			if err := w.hostMgr.ReconnectShareTunnel(ctx, item.ShareID); err != nil {
				if w.logger != nil {
					w.logger.Log("WARN", "tunnel", fmt.Sprintf("Tünel yeniden bağlanamadı (%s): %v", item.ShareID, err))
				}
			} else if w.logger != nil {
				w.logger.Audit(AuditEntry{
					Level:     "INFO",
					Category:  "tunnel",
					Event:     "tunnel_reconnected",
					ShareID:   item.ShareID,
					ShareName: item.Name,
					ShareKind: item.ShareKind,
					Status:    "ok",
				})
			}
		}
	}

	w.mu.Lock()
	w.quickWarning = hasQuick
	for id := range w.backoff {
		if !seen[id] {
			delete(w.backoff, id)
		}
	}
	w.mu.Unlock()
}
