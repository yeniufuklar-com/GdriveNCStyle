package gdrive

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation/testutil"
)

// WP2 (plan §4): per-account coordination and shared Retry-After.

// arrivalLog records server-side arrival times of requests.
type arrivalLog struct {
	mu    sync.Mutex
	times []time.Time
}

func (l *arrivalLog) add(t time.Time) {
	l.mu.Lock()
	l.times = append(l.times, t)
	l.mu.Unlock()
}

func (l *arrivalLog) countBetween(from, to time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, t := range l.times {
		if t.After(from) && t.Before(to) {
			n++
		}
	}
	return n
}

func (l *arrivalLog) len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.times)
}

// rateLimitOnceServer answers request number `on` (1-based) with 429
// rateLimitExceeded + Retry-After, every other request with 200. It records
// every arrival and the instant the 429 was written.
type rateLimitOnceServer struct {
	srv        *httptest.Server
	arrivals   arrivalLog
	seq        atomic.Int64
	on         int64
	retryAfter string
	rlMu       sync.Mutex
	rlAt       time.Time
}

func newRateLimitOnceServer(t *testing.T, on int64, retryAfter string) *rateLimitOnceServer {
	s := &rateLimitOnceServer{on: on, retryAfter: retryAfter}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := time.Now()
		s.arrivals.add(now)
		if s.seq.Add(1) == s.on {
			s.rlMu.Lock()
			s.rlAt = now
			s.rlMu.Unlock()
			testutil.MustError(testutil.ReasonRateLimitExceeded).WriteError(w, s.retryAfter)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *rateLimitOnceServer) rateLimitedAt() time.Time {
	s.rlMu.Lock()
	defer s.rlMu.Unlock()
	return s.rlAt
}

func newThrottledTransport(base http.RoundTripper, th *AccountThrottle) *BackoffTransport {
	tr := NewBackoffTransport(base, nil)
	tr.InitialInterval = 20 * time.Millisecond
	tr.MaxInterval = 100 * time.Millisecond
	tr.MinInterval = time.Millisecond
	tr.Throttle = th
	return tr
}

// runWorkers starts `workers` goroutines; worker i uses transports[i %
// len(transports)] and sends `perWorker` sequential GETs to url. It returns
// the number of failed requests.
func runWorkers(t *testing.T, transports []*BackoffTransport, url string, workers, perWorker int) int64 {
	t.Helper()
	var failed atomic.Int64
	var wg sync.WaitGroup
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			client := &http.Client{Transport: transports[w%len(transports)]}
			for i := 0; i < perWorker; i++ {
				req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url+"/drive/v3/files", nil)
				resp, err := client.Do(req)
				if err != nil {
					failed.Add(1)
					continue
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					failed.Add(1)
				}
			}
		}(w)
	}
	wg.Wait()
	return failed.Load()
}

// One worker gets 429 + Retry-After: 1. For that second, NO request of the
// same account reaches the server — from any worker, through any of the
// account's transports (default service + account list service share it).
func TestThrottle_SharedPause_RetryAfterStopsAllWorkersOfAccount(t *testing.T) {
	s := newRateLimitOnceServer(t, 10, "1")
	th := NewAccountThrottle("token:/x/token_acc_A.json", ThrottleOptions{MaxResumeJitter: 50 * time.Millisecond})
	base := s.srv.Client().Transport
	transports := []*BackoffTransport{newThrottledTransport(base, th), newThrottledTransport(base, th)}
	for _, tr := range transports {
		tr.MinInterval = 10 * time.Millisecond // ~200 req/s in total: traffic spans the window
	}

	const workers, perWorker = 8, 40
	failed := runWorkers(t, transports, s.srv.URL, workers, perWorker)

	rl := s.rateLimitedAt()
	if rl.IsZero() {
		t.Fatal("server never sent the 429")
	}
	// 100 ms tolerance for requests already past the gate when the 429 arrived.
	inWindow := s.arrivals.countBetween(rl.Add(100*time.Millisecond), rl.Add(950*time.Millisecond))
	t.Logf("8 workers / 2 transports, Retry-After 1s: requests in pause window = %d (total %d, failed %d)",
		inWindow, s.arrivals.len(), failed)
	if inWindow != 0 {
		t.Fatalf("%d requests reached the server inside the shared Retry-After window, want 0", inWindow)
	}
	if failed != 0 {
		t.Fatalf("%d requests failed; the rate-limited one must be retried after the pause", failed)
	}
	if got := s.arrivals.len(); got != workers*perWorker+1 {
		t.Fatalf("server saw %d requests, want %d (+1 retry)", got, workers*perWorker+1)
	}
}

// Account A's Retry-After pauses only A; B keeps sending inside A's window.
func TestThrottle_AccountsAreIndependent(t *testing.T) {
	sA := newRateLimitOnceServer(t, 5, "1")
	sB := newRateLimitOnceServer(t, -1, "")
	reg := NewThrottleRegistry(ThrottleOptions{MaxResumeJitter: 50 * time.Millisecond})
	thA, thB := reg.For("token:/x/token_acc_A.json"), reg.For("token:/x/token_acc_B.json")
	if thA == thB {
		t.Fatal("registry returned the same throttle for two accounts")
	}
	if reg.For("token:/x/token_acc_A.json") != thA {
		t.Fatal("registry must return the same throttle for the same key")
	}

	var wg sync.WaitGroup
	var failedA, failedB int64
	wg.Add(2)
	go func() {
		defer wg.Done()
		failedA = runWorkers(t, []*BackoffTransport{newThrottledTransport(sA.srv.Client().Transport, thA)}, sA.srv.URL, 4, 20)
	}()
	go func() {
		defer wg.Done()
		// B runs a steady stream for ~1.5 s, overlapping A's pause.
		tr := newThrottledTransport(sB.srv.Client().Transport, thB)
		tr.MinInterval = 10 * time.Millisecond
		failedB = runWorkers(t, []*BackoffTransport{tr}, sB.srv.URL, 2, 75)
	}()
	wg.Wait()

	rl := sA.rateLimitedAt()
	if rl.IsZero() {
		t.Fatal("A never got the 429")
	}
	inA := sA.arrivals.countBetween(rl.Add(100*time.Millisecond), rl.Add(950*time.Millisecond))
	inB := sB.arrivals.countBetween(rl.Add(100*time.Millisecond), rl.Add(950*time.Millisecond))
	t.Logf("A window: A=%d requests, B=%d requests (failed A=%d B=%d)", inA, inB, failedA, failedB)
	if inA != 0 {
		t.Fatalf("A sent %d requests inside its own Retry-After window, want 0", inA)
	}
	if inB < 10 {
		t.Fatalf("B sent only %d requests inside A's window: A's rate limit must not pause B", inB)
	}
	if failedA != 0 || failedB != 0 {
		t.Fatalf("failed A=%d B=%d, want 0", failedA, failedB)
	}
	if !thB.PausedUntil().IsZero() {
		t.Fatalf("B paused until %v, want never", thB.PausedUntil())
	}
}

// After a pause, exactly one request (the probe) goes first; the rest wait
// for its outcome and are then released spread over the jitter window, never
// all at once (no thundering herd).
func TestThrottle_NoHerdOnResume(t *testing.T) {
	const n = 8
	var seq atomic.Int64
	th := NewAccountThrottle("k", ThrottleOptions{
		MaxResumeJitter: 400 * time.Millisecond,
		ProbeTimeout:    5 * time.Second,
		// Deterministic, evenly spread jitter: 0, 1/8, 2/8 ...
		Rand: func() float64 { return float64(seq.Add(1)%n) / n },
	})
	pauseStart := time.Now()
	// Jitter bound = min(MaxResumeJitter, pause/2) = 300 ms.
	th.Pause(600*time.Millisecond, http.StatusTooManyRequests, "rateLimitExceeded", 0)
	pausedUntil := th.PausedUntil()
	if pausedUntil.Before(pauseStart.Add(590 * time.Millisecond)) {
		t.Fatalf("PausedUntil=%v, want ≈ start+600ms", pausedUntil.Sub(pauseStart))
	}

	type got struct {
		at    time.Time
		probe bool
	}
	results := make(chan got, n)
	var probeReleased atomic.Int64 // unix nanos
	for i := 0; i < n; i++ {
		go func() {
			tk, err := th.Acquire(context.Background())
			if err != nil {
				t.Error(err)
				results <- got{}
				return
			}
			at := time.Now()
			if tk.IsProbe() {
				time.Sleep(150 * time.Millisecond) // the probe request is in flight
				probeReleased.Store(time.Now().UnixNano())
			}
			th.Release(tk)
			results <- got{at: at, probe: tk.IsProbe()}
		}()
	}
	var all []got
	for i := 0; i < n; i++ {
		all = append(all, <-results)
	}
	probes := 0
	var others []time.Time
	for _, g := range all {
		if g.at.Before(pausedUntil) {
			t.Fatalf("a request was released %v before the pause ended", pausedUntil.Sub(g.at))
		}
		if g.probe {
			probes++
		} else {
			others = append(others, g.at)
		}
	}
	if probes != 1 {
		t.Fatalf("probes = %d, want exactly 1", probes)
	}
	rel := time.Unix(0, probeReleased.Load())
	sort.Slice(others, func(i, j int) bool { return others[i].Before(others[j]) })
	for _, at := range others {
		if at.Before(rel) {
			t.Fatalf("a request went %v before the probe finished", rel.Sub(at))
		}
		if at.After(rel.Add(300*time.Millisecond + 250*time.Millisecond)) {
			t.Fatalf("a request waited %v after the probe, beyond the jitter bound", at.Sub(rel))
		}
	}
	spread := others[len(others)-1].Sub(others[0])
	t.Logf("resume: probe released at +%v, %d others spread over %v", rel.Sub(pausedUntil), len(others), spread)
	if spread < 150*time.Millisecond {
		t.Fatalf("others released within %v of each other: herd", spread)
	}
}

// A probe that never reports back (e.g. a long upload) must not block the
// account forever: the others go after ProbeTimeout.
func TestThrottle_ProbeTimeoutReleasesOthers(t *testing.T) {
	th := NewAccountThrottle("k", ThrottleOptions{MaxResumeJitter: time.Millisecond, ProbeTimeout: 200 * time.Millisecond})
	th.Pause(50*time.Millisecond, http.StatusTooManyRequests, "rateLimitExceeded", 0)
	probe, err := th.Acquire(context.Background())
	if err != nil || !probe.IsProbe() {
		t.Fatalf("first acquire: probe=%v err=%v", probe.IsProbe(), err)
	}
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tk, err := th.Acquire(ctx)
	if err != nil {
		t.Fatalf("second acquire blocked past the probe timeout: %v", err)
	}
	th.Release(tk)
	th.Release(probe)
	if d := time.Since(start); d < 100*time.Millisecond {
		t.Fatalf("second request went after %v, want it to wait for the probe", d)
	}
}

// Retry-After is capped (default 5 min) so a bogus header cannot park the
// account for hours; with and without a throttle.
func TestThrottle_RetryAfterIsCapped(t *testing.T) {
	th := NewAccountThrottle("k", ThrottleOptions{MaxPause: 150 * time.Millisecond, MaxResumeJitter: time.Millisecond})
	before := time.Now()
	applied := th.Pause(time.Hour, http.StatusTooManyRequests, "rateLimitExceeded", time.Hour)
	if applied != 150*time.Millisecond || th.PausedUntil().After(before.Add(time.Second)) {
		t.Fatalf("applied pause %v until +%v, want capped at 150ms", applied, th.PausedUntil().Sub(before))
	}
	if DefaultMaxRetryAfter != 5*time.Minute {
		t.Fatalf("DefaultMaxRetryAfter = %v, want 5m", DefaultMaxRetryAfter)
	}
	if NewBackoffTransport(nil, nil).MaxRetryAfter != DefaultMaxRetryAfter {
		t.Fatal("NewBackoffTransport must default MaxRetryAfter to DefaultMaxRetryAfter")
	}

	for _, withThrottle := range []bool{false, true} {
		s := newRateLimitOnceServer(t, 1, "3600")
		tr := newThrottledTransport(s.srv.Client().Transport, nil)
		tr.MaxRetryAfter = 150 * time.Millisecond
		if withThrottle {
			tr.Throttle = NewAccountThrottle("k2", ThrottleOptions{MaxResumeJitter: time.Millisecond})
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, s.srv.URL+"/drive/v3/files", nil)
		start := time.Now()
		resp, err := (&http.Client{Transport: tr}).Do(req)
		cancel()
		if err != nil {
			t.Fatalf("throttle=%v: Retry-After 3600 not capped: %v", withThrottle, err)
		}
		resp.Body.Close()
		if d := time.Since(start); resp.StatusCode != http.StatusOK || d > 2*time.Second {
			t.Fatalf("throttle=%v: status %d after %v", withThrottle, resp.StatusCode, d)
		}
	}
}

// Counters and RateLimited events are readable/subscribable (WP3/WP10 hooks).
func TestThrottle_StatsAndEvents(t *testing.T) {
	s := newRateLimitOnceServer(t, 2, "1")
	th := NewAccountThrottle("token:/x/token_acc_Z.json", ThrottleOptions{MaxResumeJitter: time.Millisecond})
	th.SetAccountID("acc_Z")
	var evMu sync.Mutex
	var events []ThrottleEvent
	unsub := th.Subscribe(func(ev ThrottleEvent) {
		evMu.Lock()
		events = append(events, ev)
		evMu.Unlock()
	})
	defer unsub()

	failed := runWorkers(t, []*BackoffTransport{newThrottledTransport(s.srv.Client().Transport, th)}, s.srv.URL, 1, 3)
	if failed != 0 {
		t.Fatalf("failed = %d", failed)
	}
	st := th.Stats()
	t.Logf("stats: %+v", st)
	if st.Requests != 4 || st.RateLimited != 1 || st.Retries != 1 || st.Pauses != 1 {
		t.Fatalf("stats %+v, want requests=4 rateLimited=1 retries=1 pauses=1", st)
	}
	if st.WaitTime < 900*time.Millisecond {
		t.Fatalf("WaitTime %v, want ≈ the 1 s Retry-After", st.WaitTime)
	}
	if !th.RateLimitedSince(time.Now().Add(-time.Minute)) || th.RateLimitedSince(time.Now().Add(time.Second)) {
		t.Fatal("RateLimitedSince must report the 429")
	}
	evMu.Lock()
	defer evMu.Unlock()
	var rl []ThrottleEvent
	for _, ev := range events {
		if ev.Kind == ThrottleEventRateLimited {
			rl = append(rl, ev)
		}
	}
	if len(rl) != 1 {
		t.Fatalf("rate-limited events = %d (%+v), want 1", len(rl), events)
	}
	ev := rl[0]
	if ev.AccountID != "acc_Z" || ev.Key != th.Key() || ev.Status != http.StatusForbidden ||
		ev.RetryAfter != time.Second || ev.Pause != time.Second || ev.Reason != "rateLimitExceeded" {
		t.Fatalf("event %+v", ev)
	}

	// Unsubscribe really stops delivery.
	unsub()
	th.Pause(time.Millisecond, http.StatusTooManyRequests, "x", 0)
	if len(events) != len(rl)+countKind(events, ThrottleEventResumed) {
		t.Fatalf("event delivered after unsubscribe: %+v", events)
	}
}

func countKind(evs []ThrottleEvent, k ThrottleEventKind) int {
	n := 0
	for _, e := range evs {
		if e.Kind == k {
			n++
		}
	}
	return n
}

// Wait (engine pre-check) blocks while the account is paused and honours
// context cancellation.
func TestThrottle_WaitBlocksWhilePausedAndHonoursContext(t *testing.T) {
	th := NewAccountThrottle("k", ThrottleOptions{MaxResumeJitter: time.Millisecond})
	if err := th.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	th.Pause(200*time.Millisecond, http.StatusTooManyRequests, "rateLimitExceeded", 0)
	start := time.Now()
	if err := th.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 150*time.Millisecond {
		t.Fatalf("Wait returned after %v while paused 200ms", d)
	}
	th.Pause(time.Minute, http.StatusTooManyRequests, "rateLimitExceeded", 0)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := th.Wait(ctx); err == nil {
		t.Fatal("Wait must return the context error")
	}
}

// Same token file, different spellings -> same key/throttle; a service built
// for it can be mapped back to its throttle.
func TestThrottle_TokenKeyAndServiceBinding(t *testing.T) {
	dir := t.TempDir()
	a := TokenThrottleKey(dir + "/tokens/token_acc_1.json")
	b := TokenThrottleKey(dir + "/tokens/../tokens/./token_acc_1.json")
	if a != b || a == "" {
		t.Fatalf("keys differ: %q vs %q", a, b)
	}
	if TokenThrottleKey(dir+"/tokens/token_acc_2.json") == a {
		t.Fatal("different token files must have different keys")
	}
	reg := NewThrottleRegistry(ThrottleOptions{})
	th := reg.For(a)
	if th.AccountID() != "acc_1" {
		t.Fatalf("label from token file name = %q, want acc_1", th.AccountID())
	}
	th.SetAccountID("acc_profile")
	if reg.For(b).AccountID() != "acc_profile" {
		t.Fatal("SetAccountID must stick on the shared throttle")
	}
}
