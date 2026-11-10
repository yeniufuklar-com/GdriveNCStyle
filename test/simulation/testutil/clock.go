package testutil

import (
	"sync"
	"time"
)

// Clock is the minimal time source the plan's TTL / daily-counter work
// (WP4, WP5) is expected to inject into production code. WP5 added the first
// hook: ncommander.GDriveFileSource has an unexported `now func() time.Time`
// (Drive folder index TTL) that same-package tests set to FakeClock.Now.
type Clock interface {
	Now() time.Time
}

// FakeClock is a manually advanced, goroutine-safe Clock.
type FakeClock struct {
	mu  sync.Mutex
	now time.Time
}

// NewFakeClock returns a clock frozen at start (a fixed UTC instant when start
// is zero, so tests are reproducible).
func NewFakeClock(start time.Time) *FakeClock {
	if start.IsZero() {
		start = time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	}
	return &FakeClock{now: start}
}

// Now returns the current fake time.
func (c *FakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Since mirrors time.Since against the fake time.
func (c *FakeClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

// Advance moves the clock forward by d and returns the new time.
func (c *FakeClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	return c.now
}

// Set jumps the clock to t.
func (c *FakeClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}
