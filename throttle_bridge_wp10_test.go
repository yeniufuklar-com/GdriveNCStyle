package main

// WP10: AccountThrottle events are bridged to the UI as "drive:throttle".

import (
	"context"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func TestThrottleBridge_PausedPayload(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
	var got []map[string]interface{}
	b := newThrottleEventBridge(func(name string, data any) {
		if name != "drive:throttle" {
			t.Errorf("event name %q", name)
		}
		got = append(got, data.(map[string]interface{}))
	}, clk.Now)
	b.handle(gdrive.ThrottleEvent{Key: "k1", AccountID: "acc_1", Kind: gdrive.ThrottleEventRateLimited,
		Reason: "rateLimitExceeded", Pause: 12 * time.Second, PausedUntil: clk.Now().Add(12 * time.Second), At: clk.Now()})
	if len(got) != 1 {
		t.Fatalf("events = %v", got)
	}
	p := got[0]
	if p["account"] != "acc_1" || p["state"] != "paused" || p["reason"] != "rateLimitExceeded" {
		t.Fatalf("payload = %v", p)
	}
	if p["wait_seconds"] != 12 {
		t.Fatalf("wait_seconds = %v", p["wait_seconds"])
	}
	if p["paused_until"] != "2026-03-01T12:00:12Z" {
		t.Fatalf("paused_until = %v", p["paused_until"])
	}
}

func TestThrottleBridge_RateLimitedOncePerSecondPerAccount(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
	var got []map[string]interface{}
	b := newThrottleEventBridge(func(_ string, data any) { got = append(got, data.(map[string]interface{})) }, clk.Now)
	rl := func(key string) gdrive.ThrottleEvent {
		return gdrive.ThrottleEvent{Key: key, AccountID: key, Kind: gdrive.ThrottleEventRateLimited,
			Pause: 5 * time.Second, PausedUntil: clk.Now().Add(5 * time.Second), At: clk.Now()}
	}
	for i := 0; i < 20; i++ { // a burst of 429s within one second
		b.handle(rl("a"))
		clk.Add(10 * time.Millisecond)
	}
	if len(got) != 1 {
		t.Fatalf("burst must emit once, got %d", len(got))
	}
	b.handle(rl("b")) // another account is independent
	if len(got) != 2 {
		t.Fatalf("other account must not be throttled by a: %d", len(got))
	}
	clk.Add(time.Second)
	b.handle(rl("a"))
	if len(got) != 3 {
		t.Fatalf("after 1 s the account may emit again: %d", len(got))
	}
}

func TestThrottleBridge_ResumedAlwaysDelivered(t *testing.T) {
	clk := &fakeClock{t: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
	var got []map[string]interface{}
	b := newThrottleEventBridge(func(_ string, data any) { got = append(got, data.(map[string]interface{})) }, clk.Now)
	b.handle(gdrive.ThrottleEvent{Key: "a", AccountID: "a", Kind: gdrive.ThrottleEventRateLimited, Pause: time.Second, PausedUntil: clk.Now().Add(time.Second), At: clk.Now()})
	// resumed right after: must not be swallowed by the 1/s limiter (the UI
	// banner would stay up).
	b.handle(gdrive.ThrottleEvent{Key: "a", AccountID: "a", Kind: gdrive.ThrottleEventResumed, At: clk.Now()})
	if len(got) != 2 || got[1]["state"] != "resumed" {
		t.Fatalf("events = %v", got)
	}
	if got[1]["paused_until"] != "" || got[1]["wait_seconds"] != 0 {
		t.Fatalf("resumed payload = %v", got[1])
	}
}

// End to end: a throttle created AFTER the bridge was attached to the
// registry is observed; events reach the Wails emitter.
func TestThrottleBridge_AttachObservesLazilyCreatedThrottles(t *testing.T) {
	events := captureEvents(t)
	app := &App{}
	app.setContext(context.Background())
	reg := gdrive.NewThrottleRegistry(gdrive.ThrottleOptions{})
	pre := reg.For("token:/x/token_pre.json")
	app.attachThrottleEvents(reg)
	late := reg.For("token:/x/token_late.json")

	late.Pause(60*time.Millisecond, 429, "rateLimitExceeded", 0)
	pre.Pause(60*time.Millisecond, 429, "userRateLimitExceeded", 0)
	tk, err := late.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	late.Release(tk)

	var paused, resumed int
	accounts := map[string]bool{}
	for _, e := range events() {
		if e.name != "drive:throttle" {
			continue
		}
		m := e.data.(map[string]interface{})
		accounts[m["account"].(string)] = true
		switch m["state"] {
		case "paused":
			paused++
		case "resumed":
			resumed++
		}
	}
	if paused != 2 || resumed != 1 || !accounts["pre"] || !accounts["late"] {
		t.Fatalf("paused=%d resumed=%d accounts=%v", paused, resumed, accounts)
	}
}
