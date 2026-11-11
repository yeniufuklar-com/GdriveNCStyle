package main

import (
	"math"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
)

// WP10: rate-limit visibility. Every AccountThrottle event is forwarded to
// the UI as "drive:throttle":
//
//	{account, state: "paused"|"resumed", paused_until (RFC3339, "" on resume),
//	 wait_seconds, reason}
//
// The bridge runs inside the throttle's event delivery (outside the throttle
// lock, on the observing goroutine): it takes no App lock (a.emit reads an
// atomic context pointer) and does no network call. Only its own leaf mutex
// guards the per-account limiter.

// throttleEmitMinGap is the minimum gap between two "paused" events of one
// account. "resumed" is never dropped: it clears the banner.
const throttleEmitMinGap = time.Second

type throttleEventBridge struct {
	emit func(event string, data any)
	now  func() time.Time

	mu   sync.Mutex
	last map[string]time.Time // account key -> last "paused" emit
}

func newThrottleEventBridge(emit func(string, any), now func() time.Time) *throttleEventBridge {
	if now == nil {
		now = time.Now
	}
	return &throttleEventBridge{emit: emit, now: now, last: make(map[string]time.Time)}
}

func (b *throttleEventBridge) handle(ev gdrive.ThrottleEvent) {
	if b == nil || b.emit == nil {
		return
	}
	switch ev.Kind {
	case gdrive.ThrottleEventRateLimited:
		now := b.now()
		b.mu.Lock()
		if t, ok := b.last[ev.Key]; ok && now.Sub(t) < throttleEmitMinGap {
			b.mu.Unlock()
			return
		}
		b.last[ev.Key] = now
		b.mu.Unlock()
		wait := ev.Pause
		if !ev.PausedUntil.IsZero() {
			wait = ev.PausedUntil.Sub(now)
		}
		if wait < 0 {
			wait = 0
		}
		until := ""
		if !ev.PausedUntil.IsZero() {
			until = ev.PausedUntil.UTC().Format(time.RFC3339)
		}
		b.emit("drive:throttle", map[string]interface{}{
			"account":      ev.AccountID,
			"state":        "paused",
			"paused_until": until,
			"wait_seconds": int(math.Ceil(wait.Seconds())),
			"reason":       ev.Reason,
		})
	case gdrive.ThrottleEventResumed:
		b.mu.Lock()
		delete(b.last, ev.Key)
		b.mu.Unlock()
		b.emit("drive:throttle", map[string]interface{}{
			"account":      ev.AccountID,
			"state":        "resumed",
			"paused_until": "",
			"wait_seconds": 0,
			"reason":       "",
		})
	}
}

// attachThrottleEvents subscribes the bridge to every throttle of reg,
// including the ones created lazily later (reg.OnCreate).
func (a *App) attachThrottleEvents(reg *gdrive.ThrottleRegistry) {
	if reg == nil {
		return
	}
	b := newThrottleEventBridge(a.emit, nil)
	reg.OnCreate(func(th *gdrive.AccountThrottle) { th.Subscribe(b.handle) })
}
