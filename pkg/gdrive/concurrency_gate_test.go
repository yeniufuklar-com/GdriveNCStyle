package gdrive

// WP3 (plan §4): ConcurrencyGate, the dynamically bounded semaphore with AIMD
// control behind the "auto" concurrency mode.

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation/testutil"
)

// fastTuning is the AIMD tuning of these tests on a fake clock.
func fastTuning(clk *testutil.FakeClock) AIMDTuning {
	return AIMDTuning{IncreaseAfter: 3, IncreaseHold: 10 * time.Second, DecreaseCoalesce: 500 * time.Millisecond, Now: clk.Now}
}

func TestNormalizeConcurrencyMode(t *testing.T) {
	for in, want := range map[string]string{
		"": ConcurrencyModeFixed, "fixed": ConcurrencyModeFixed, "auto": ConcurrencyModeAuto,
		" AUTO ": ConcurrencyModeAuto, "Auto": ConcurrencyModeAuto, "turbo": ConcurrencyModeFixed,
	} {
		if got := NormalizeConcurrencyMode(in); got != want {
			t.Errorf("NormalizeConcurrencyMode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestConcurrencyGate_Bounds(t *testing.T) {
	for _, tc := range []struct{ max, wantMax int }{{0, 1}, {-3, 1}, {1, 1}, {12, 12}, {32, 32}, {33, MaxConcurrencyLimit}, {500, MaxConcurrencyLimit}} {
		g := NewConcurrencyGate(tc.max, AIMDTuning{}, nil)
		if g.Max() != tc.wantMax || g.Limit() != tc.wantMax {
			t.Errorf("max %d: Max()=%d Limit()=%d, want %d (starts at the user cap)", tc.max, g.Max(), g.Limit(), tc.wantMax)
		}
	}
	g := NewConcurrencyGate(10, AIMDTuning{Initial: 4}, nil)
	if g.Limit() != 4 {
		t.Fatalf("Initial=4: Limit()=%d", g.Limit())
	}
	if g := NewConcurrencyGate(10, AIMDTuning{Initial: 99}, nil); g.Limit() != 10 {
		t.Fatalf("Initial above max must be clamped: Limit()=%d", g.Limit())
	}
}

// A nil gate (fixed mode) is a no-op: engines call it unconditionally.
func TestConcurrencyGate_NilIsNoOp(t *testing.T) {
	var g *ConcurrencyGate
	if err := g.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	g.Release()
	g.OnSuccess()
	g.OnFailure()
	if g.OnRateLimited("k", time.Now(), time.Time{}) {
		t.Fatal("nil gate decreased")
	}
	g.Watch(NewAccountThrottle("x", ThrottleOptions{}))()
	if g.Limit() != 0 || g.Max() != 0 || g.InUse() != 0 {
		t.Fatal("nil gate reports a limit")
	}
}

func TestConcurrencyGate_LimitsConcurrency(t *testing.T) {
	const limit, workers, rounds = 5, 40, 200
	g := NewConcurrencyGate(limit, AIMDTuning{}, nil)
	var cur, peak atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				if err := g.Acquire(context.Background()); err != nil {
					t.Error(err)
					return
				}
				n := cur.Add(1)
				for {
					p := peak.Load()
					if n <= p || peak.CompareAndSwap(p, n) {
						break
					}
				}
				if i%7 == 0 {
					time.Sleep(10 * time.Microsecond)
				}
				cur.Add(-1)
				g.Release()
			}
		}()
	}
	wg.Wait()
	if peak.Load() > limit {
		t.Fatalf("peak concurrency %d > limit %d", peak.Load(), limit)
	}
	if peak.Load() < 2 {
		t.Fatalf("peak concurrency %d: the gate serialised everything", peak.Load())
	}
	if g.InUse() != 0 {
		t.Fatalf("InUse()=%d after all releases", g.InUse())
	}
}

// Shrinking while every slot is held: nothing in flight is interrupted, no new
// task starts until in-flight < new limit, no deadlock.
func TestConcurrencyGate_ShrinkWhileFull_NoDeadlockNoInterrupt(t *testing.T) {
	clk := testutil.NewFakeClock(time.Time{})
	g := NewConcurrencyGate(8, fastTuning(clk), nil)
	for i := 0; i < 8; i++ {
		if err := g.Acquire(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if !g.OnRateLimited("acc", clk.Now(), time.Time{}) || g.Limit() != 4 {
		t.Fatalf("rate limit: Limit()=%d, want 4", g.Limit())
	}
	if g.InUse() != 8 {
		t.Fatalf("in-flight slots must not be revoked: InUse()=%d", g.InUse())
	}

	admitted := make(chan struct{}, 8)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if g.Acquire(ctx) == nil {
				admitted <- struct{}{}
			}
		}()
	}
	// 8 -> 5 in flight: still >= 4, nobody may start.
	for i := 0; i < 3; i++ {
		g.Release()
	}
	time.Sleep(30 * time.Millisecond)
	if n := len(admitted); n != 0 {
		t.Fatalf("%d waiters admitted while in-flight (5) >= limit (4)", n)
	}
	// 5 -> 3 in flight: exactly one may start (3+1 = 4).
	g.Release()
	g.Release()
	waitFor(t, func() bool { return len(admitted) == 1 })
	time.Sleep(30 * time.Millisecond)
	if n := len(admitted); n != 1 {
		t.Fatalf("admitted %d, want exactly 1 (limit 4, in flight 3)", n)
	}
	if g.InUse() != 4 {
		t.Fatalf("InUse()=%d, want 4", g.InUse())
	}
	cancel() // the 5 remaining waiters give up
	wg.Wait()
	if g.InUse() != 4 {
		t.Fatalf("cancelled waiters leaked slots: InUse()=%d", g.InUse())
	}
}

func TestConcurrencyGate_AcquireHonoursContext(t *testing.T) {
	g := NewConcurrencyGate(1, AIMDTuning{}, nil)
	if err := g.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := g.Acquire(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Acquire on a full gate = %v, want DeadlineExceeded", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("Acquire ignored the context")
	}
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	g.Release()
	if err := g.Acquire(cctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Acquire with a cancelled context = %v, want Canceled (even with a free slot)", err)
	}
	if g.InUse() != 0 {
		t.Fatalf("InUse()=%d", g.InUse())
	}
}

// A grown limit wakes the waiters at once.
func TestConcurrencyGate_IncreaseWakesWaiters(t *testing.T) {
	clk := testutil.NewFakeClock(time.Time{})
	g := NewConcurrencyGate(4, fastTuning(clk), nil)
	g.OnRateLimited("acc", clk.Now(), time.Time{}) // 4 -> 2
	for i := 0; i < 2; i++ {
		if err := g.Acquire(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	got := make(chan error, 1)
	go func() { got <- g.Acquire(context.Background()) }()
	time.Sleep(20 * time.Millisecond)
	select {
	case <-got:
		t.Fatal("admitted above the limit")
	default:
	}
	clk.Advance(11 * time.Second) // past the hold
	for i := 0; i < 3; i++ {      // K = 3 successes
		g.OnSuccess()
	}
	if g.Limit() != 3 {
		t.Fatalf("Limit()=%d after K successes, want 3", g.Limit())
	}
	select {
	case err := <-got:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the waiter was not woken by the increase")
	}
}

func TestConcurrencyGate_AIMD_HalvesToOneThenGrowsSlowly(t *testing.T) {
	clk := testutil.NewFakeClock(time.Time{})
	var changes []ConcurrencyChange
	var mu sync.Mutex
	g := NewConcurrencyGate(16, fastTuning(clk), func(c ConcurrencyChange) {
		mu.Lock()
		changes = append(changes, c)
		mu.Unlock()
	})
	want := []int{8, 4, 2, 1, 1, 1}
	for i, w := range want {
		g.OnRateLimited("acc", clk.Now(), time.Time{})
		if g.Limit() != w {
			t.Fatalf("decrease %d: Limit()=%d, want %d", i+1, g.Limit(), w)
		}
		clk.Advance(time.Second) // a new rate-limit episode each time
	}
	// Hold: no increase within IncreaseHold of the last decrease.
	for i := 0; i < 30; i++ {
		g.OnSuccess()
	}
	if g.Limit() != 1 {
		t.Fatalf("increased during the hold: Limit()=%d", g.Limit())
	}
	clk.Advance(10 * time.Second)
	// +1 per K=3 consecutive successes; a failure resets the streak.
	g.OnSuccess()
	g.OnSuccess()
	g.OnFailure()
	g.OnSuccess()
	g.OnSuccess()
	if g.Limit() != 1 {
		t.Fatalf("a failure must reset the success streak: Limit()=%d", g.Limit())
	}
	g.OnSuccess()
	if g.Limit() != 2 {
		t.Fatalf("Limit()=%d after 3 consecutive successes, want 2", g.Limit())
	}
	for i := 0; i < 3*40; i++ {
		g.OnSuccess()
		if l := g.Limit(); l < 1 || l > 16 {
			t.Fatalf("limit %d outside [1,16]", l)
		}
	}
	if g.Limit() != 16 {
		t.Fatalf("Limit()=%d, want the cap 16 (never above)", g.Limit())
	}
	st := g.Stats()
	if st.MinLimit != 1 || st.MaxLimit != 16 || st.Decreases != 4 || st.Increases != 15 {
		t.Fatalf("stats %+v: want min 1, max 16, 4 effective decreases, 15 increases", st)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(changes) != 4+15 || changes[0] != (ConcurrencyChange{Old: 16, New: 8, Max: 16, Reason: ConcurrencyReasonRateLimited}) {
		t.Fatalf("change callbacks: %d, first %+v", len(changes), changes)
	}
	if last := changes[len(changes)-1]; last.Reason != ConcurrencyReasonIncrease || last.New != 16 {
		t.Fatalf("last change %+v", last)
	}
}

// All workers in flight get the 429 of the same episode: one halving, not one
// per response (16 workers must not drop the limit to 1 at once).
func TestConcurrencyGate_OneDecreasePerEpisode(t *testing.T) {
	clk := testutil.NewFakeClock(time.Time{})
	g := NewConcurrencyGate(16, fastTuning(clk), nil)
	t0 := clk.Now()
	pausedUntil := t0.Add(2 * time.Second)
	if !g.OnRateLimited("acc", t0, pausedUntil) {
		t.Fatal("first event must decrease")
	}
	for i := 0; i < 15; i++ {
		at := t0.Add(time.Duration(i) * 100 * time.Millisecond) // within the pause
		if g.OnRateLimited("acc", at, pausedUntil) {
			t.Fatalf("event %d inside the same pause decreased again", i)
		}
	}
	if g.Limit() != 8 {
		t.Fatalf("Limit()=%d, want 8", g.Limit())
	}
	// Another account's episode is its own signal.
	if !g.OnRateLimited("other", t0.Add(time.Second), time.Time{}) || g.Limit() != 4 {
		t.Fatalf("other account: Limit()=%d, want 4", g.Limit())
	}
	// After the pause ended: a new episode.
	if !g.OnRateLimited("acc", pausedUntil.Add(time.Millisecond), time.Time{}) || g.Limit() != 2 {
		t.Fatalf("after the pause: Limit()=%d, want 2", g.Limit())
	}
	// Without a pause end the episode is DecreaseCoalesce long.
	at := pausedUntil.Add(time.Millisecond)
	if g.OnRateLimited("acc", at.Add(400*time.Millisecond), time.Time{}) {
		t.Fatal("within DecreaseCoalesce: same episode")
	}
	if !g.OnRateLimited("acc", at.Add(600*time.Millisecond), time.Time{}) || g.Limit() != 1 {
		t.Fatalf("after DecreaseCoalesce: Limit()=%d, want 1", g.Limit())
	}
}

// Watch turns the account throttle's rate_limited events into decreases.
func TestConcurrencyGate_WatchThrottle(t *testing.T) {
	clk := testutil.NewFakeClock(time.Time{})
	th := NewAccountThrottle("token:/acc", ThrottleOptions{})
	th.now = clk.Now
	other := NewAccountThrottle("token:/other", ThrottleOptions{})
	other.now = clk.Now
	g := NewConcurrencyGate(12, fastTuning(clk), nil)
	stop := g.Watch(th, nil, th) // nil and duplicates are ignored
	th.Pause(time.Second, 429, "rateLimitExceeded", 0)
	if g.Limit() != 6 {
		t.Fatalf("Limit()=%d after the account's rate limit, want 6", g.Limit())
	}
	other.Pause(time.Second, 429, "rateLimitExceeded", 0)
	if g.Limit() != 6 {
		t.Fatalf("an unwatched account changed the limit: %d", g.Limit())
	}
	clk.Advance(2 * time.Second)
	th.Release(ThrottleTicket{probe: 0})
	stop()
	stop() // idempotent
	clk.Advance(2 * time.Second)
	th.Pause(time.Second, 429, "rateLimitExceeded", 0)
	if g.Limit() != 6 {
		t.Fatalf("event after stop() changed the limit: %d", g.Limit())
	}
}

// -race: decreases, increases, acquires and releases from many goroutines.
func TestConcurrencyGate_ConcurrentAIMD_Race(t *testing.T) {
	g := NewConcurrencyGate(16, AIMDTuning{IncreaseAfter: 2, IncreaseHold: time.Millisecond, DecreaseCoalesce: time.Microsecond}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var cur, over atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < 24; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 300; i++ {
				if g.Acquire(ctx) != nil {
					t.Error("acquire timed out: deadlock")
					return
				}
				if n := cur.Add(1); n > 16 {
					over.Add(1)
				}
				switch {
				case (w+i)%17 == 0:
					g.OnRateLimited("acc", time.Now(), time.Time{})
				case (w+i)%5 == 0:
					g.OnFailure()
				default:
					g.OnSuccess()
				}
				if l := g.Limit(); l < 1 || l > 16 {
					t.Errorf("limit %d outside [1,16]", l)
				}
				cur.Add(-1)
				g.Release()
			}
		}(w)
	}
	wg.Wait()
	if over.Load() > 0 {
		t.Fatalf("%d acquisitions above the cap", over.Load())
	}
	if g.InUse() != 0 {
		t.Fatalf("InUse()=%d", g.InUse())
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached within 3 s")
		}
		time.Sleep(time.Millisecond)
	}
}
