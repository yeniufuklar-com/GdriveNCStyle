package gdrive

// WP4 review follow-ups (Faz B): the free space read is not done under the
// guard lock (one refresh at a time, the others go on with the last answer),
// and a panicking base transport hands back its probe ticket.

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation/testutil"
)

func TestReview5_SpaceGuardRefreshOutsideLock(t *testing.T) {
	clk := testutil.NewFakeClock(time.Time{})
	release := make(chan struct{})
	entered := make(chan struct{}, 4)
	calls := 0
	q := func(ctx context.Context) (int64, int64, error) {
		calls++
		if calls > 1 { // the refresh after the cache expired hangs (rate-limited account)
			entered <- struct{}{}
			<-release
		}
		return 100 * gib, 0, nil
	}
	g := NewStorageSpaceGuard(q, clk.Now)
	if err := g.Reserve(context.Background(), gib); err != nil {
		t.Fatal(err)
	}
	g.Release(gib, true)
	clk.Advance(SpaceCheckMaxAge + time.Second)

	go func() { _ = g.Reserve(context.Background(), gib) }() // starts the slow refresh
	<-entered
	done := make(chan error, 1)
	go func() { done <- g.Reserve(context.Background(), gib) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("second worker: %v", err)
		}
	case <-time.After(time.Second):
		close(release)
		t.Fatal("a second worker waited for the other worker's quota read (network call under the guard lock)")
	}
	close(release)
	if calls != 2 {
		t.Fatalf("quota reads = %d, want 2 (one refresh at a time)", calls)
	}
}

func TestReview5_SpaceGuardFirstReadIsShared(t *testing.T) {
	// Before the first answer nobody may pass unchecked: concurrent callers
	// wait for the single in-flight read.
	release := make(chan struct{})
	reads := 0
	q := func(ctx context.Context) (int64, int64, error) {
		reads++
		<-release
		return 10 * gib, 10 * gib, nil // full
	}
	g := NewStorageSpaceGuard(q, nil)
	errs := make(chan error, 3)
	for i := 0; i < 3; i++ {
		go func() { errs <- g.Reserve(context.Background(), gib) }()
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	for i := 0; i < 3; i++ {
		if err := <-errs; !errors.Is(err, ErrStorageWouldFill) {
			t.Fatalf("caller %d passed a full Drive: %v", i, err)
		}
	}
}

type panicTransport struct{}

func (panicTransport) RoundTrip(*http.Request) (*http.Response, error) { panic("boom") }

func TestReview6_BackoffPanicReleasesProbeTicket(t *testing.T) {
	th := NewAccountThrottle("k", ThrottleOptions{MaxResumeJitter: time.Millisecond, ProbeTimeout: 10 * time.Second})
	th.Pause(20*time.Millisecond, http.StatusTooManyRequests, "rateLimitExceeded", 0)
	time.Sleep(40 * time.Millisecond)
	bt := &BackoffTransport{Base: panicTransport{}, MaxRetries: 1, Throttle: th}
	req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1/drive/v3/about", nil)
	func() {
		defer func() { _ = recover() }()
		_, _ = bt.RoundTrip(req) // the first request after the pause is the probe
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	tk, err := th.Acquire(ctx)
	if err != nil {
		t.Fatalf("the panicked probe kept the account blocked: %v", err)
	}
	th.Release(tk)
}
