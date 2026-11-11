package gdrive

// WP9: the retry count and the exponential backoff cap of BackoffTransport
// come from config.json ("api_max_retries", "api_max_backoff_seconds") via
// SetAPIRetryLimits. At the defaults (5, 32 s) the behaviour is unchanged; a
// value set explicitly on the transport field still wins; the WP2
// rate-limit wait budget is independent of the retry count.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation/testutil"
)

func resetAPIRetryLimits(t *testing.T) {
	t.Helper()
	t.Cleanup(func() { SetAPIRetryLimits(DefaultAPIMaxRetries, DefaultAPIMaxBackoff) })
}

// failingServer answers the first failTimes requests (-1 = all) with 503.
func failingServer(t *testing.T, failTimes int32) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c := n.Add(1); failTimes < 0 || c <= failTimes {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(ts.Close)
	return ts, &n
}

func getStatus(t *testing.T, tr http.RoundTripper, url string) int {
	t.Helper()
	resp, err := (&http.Client{Transport: tr}).Get(url + "/drive/v3/files")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode
}

func TestWP9_SetAPIRetryLimits_DefaultsAndClamp(t *testing.T) {
	resetAPIRetryLimits(t)
	cases := []struct {
		retries     int
		backoff     time.Duration
		wantRetries int
		wantBackoff time.Duration
	}{
		{5, 32 * time.Second, 5, 32 * time.Second},
		{-1, 0, DefaultAPIMaxRetries, DefaultAPIMaxBackoff},
		{0, -time.Second, 0, DefaultAPIMaxBackoff},
		{99, 500 * time.Second, MaxAPIMaxRetries, MaxAPIMaxBackoff},
		{3, 500 * time.Millisecond, 3, MinAPIMaxBackoff},
		{10, 300 * time.Second, 10, 300 * time.Second},
	}
	for _, c := range cases {
		SetAPIRetryLimits(c.retries, c.backoff)
		r, b := APIRetryLimits()
		if r != c.wantRetries || b != c.wantBackoff {
			t.Errorf("Set(%d, %v) -> (%d, %v), want (%d, %v)", c.retries, c.backoff, r, b, c.wantRetries, c.wantBackoff)
		}
	}
}

// At the defaults NewBackoffTransport behaves exactly as before WP9.
func TestWP9_DefaultLimitsUnchanged(t *testing.T) {
	resetAPIRetryLimits(t)
	SetAPIRetryLimits(DefaultAPIMaxRetries, DefaultAPIMaxBackoff)
	tr := NewBackoffTransport(nil, nil)
	if tr.MaxRetries != 5 || tr.MaxInterval != 32*time.Second {
		t.Fatalf("constructor fields %d/%v, want 5/32s", tr.MaxRetries, tr.MaxInterval)
	}
	if r, b := tr.retryLimits(); r != 5 || b != 32*time.Second {
		t.Fatalf("effective limits %d/%v, want 5/32s", r, b)
	}

	ts, n := failingServer(t, -1)
	tr = NewBackoffTransport(http.DefaultTransport, nil)
	tr.InitialInterval = time.Millisecond
	tr.MinInterval = 0
	tr.MaxInterval = 5 * time.Millisecond // explicit: keeps the test fast
	if got := getStatus(t, tr, ts.URL); got != http.StatusServiceUnavailable {
		t.Fatalf("status %d", got)
	}
	if got := n.Load(); got != 6 {
		t.Fatalf("%d requests, want 6 (1 + 5 retries)", got)
	}
}

// The configured count applies to an existing transport (cached service)
// and takes effect on the next request.
func TestWP9_TransportHonoursConfiguredRetries(t *testing.T) {
	resetAPIRetryLimits(t)
	tr := NewBackoffTransport(http.DefaultTransport, nil)
	tr.InitialInterval = time.Millisecond
	tr.MinInterval = 0

	for _, want := range []int{2, 0, 7} {
		SetAPIRetryLimits(want, time.Second)
		ts, n := failingServer(t, -1)
		if got := getStatus(t, tr, ts.URL); got != http.StatusServiceUnavailable {
			t.Fatalf("retries=%d: status %d", want, got)
		}
		if got := n.Load(); got != int32(want+1) {
			t.Fatalf("retries=%d: %d requests, want %d", want, got, want+1)
		}
	}

	// A retry count set on the field explicitly wins over the setting.
	SetAPIRetryLimits(7, time.Second)
	tr.MaxRetries = 1
	ts, n := failingServer(t, -1)
	getStatus(t, tr, ts.URL)
	if got := n.Load(); got != 2 {
		t.Fatalf("explicit MaxRetries=1: %d requests, want 2", got)
	}

	// A struct literal does not follow the setting.
	lit := &BackoffTransport{Base: http.DefaultTransport, MaxRetries: DefaultAPIMaxRetries, MaxInterval: DefaultAPIMaxBackoff}
	if r, b := lit.retryLimits(); r != DefaultAPIMaxRetries || b != DefaultAPIMaxBackoff {
		t.Fatalf("struct literal followed the setting: %d/%v", r, b)
	}
}

// The configured cap bounds the exponential backoff (jitter ±20 %).
func TestWP9_TransportHonoursConfiguredBackoffCap(t *testing.T) {
	resetAPIRetryLimits(t)
	SetAPIRetryLimits(2, time.Second)
	tr := NewBackoffTransport(http.DefaultTransport, nil)
	tr.InitialInterval = 10 * time.Second // uncapped: 10 s, 20 s, ...
	tr.MinInterval = 0

	_, maxInterval := tr.retryLimits()
	if maxInterval != time.Second {
		t.Fatalf("effective cap %v, want 1s", maxInterval)
	}
	for retries := 0; retries < 6; retries++ {
		for i := 0; i < 50; i++ {
			d := tr.backoffDelay(retries, maxInterval)
			if d < 800*time.Millisecond || d > 1200*time.Millisecond {
				t.Fatalf("retry %d: delay %v outside 1s±20%%", retries, d)
			}
		}
	}

	// End to end: one 503, then 200 — waits ~1 s, not 10 s.
	ts, n := failingServer(t, 1)
	start := time.Now()
	if got := getStatus(t, tr, ts.URL); got != http.StatusOK {
		t.Fatalf("status %d", got)
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("took %v: backoff cap not applied", el)
	}
	if n.Load() != 2 {
		t.Fatalf("%d requests, want 2", n.Load())
	}

	// At the default cap the same delay would be 10 s or more.
	SetAPIRetryLimits(DefaultAPIMaxRetries, DefaultAPIMaxBackoff)
	_, maxInterval = tr.retryLimits()
	if d := tr.backoffDelay(0, maxInterval); d < 8*time.Second {
		t.Fatalf("default cap: first delay %v, want ~10s", d)
	}
}

// WP2 is independent of api_max_retries: with an account throttle a
// rate-limited request keeps waiting within MaxRateLimitWait even when no
// retries are configured.
func TestWP9_ZeroRetries_RateLimitBudgetStillApplies(t *testing.T) {
	resetAPIRetryLimits(t)
	SetAPIRetryLimits(0, time.Second)
	ts, n := reasonServer(t, testutil.ReasonRateLimitExceeded429, "", 2)
	th := NewAccountThrottle("token:/x/token_wp9.json", ThrottleOptions{MaxResumeJitter: 10 * time.Millisecond})
	tr := NewBackoffTransport(http.DefaultTransport, nil)
	tr.InitialInterval = 20 * time.Millisecond
	tr.MinInterval = 0
	tr.Throttle = th
	if got := getStatus(t, tr, ts.URL); got != http.StatusOK {
		t.Fatalf("status %d, want 200 after the rate-limit episode", got)
	}
	if got := n.Load(); got != 3 {
		t.Fatalf("%d requests, want 3", got)
	}

	// Without a throttle the same zero budget returns the first 429.
	ts2, n2 := reasonServer(t, testutil.ReasonRateLimitExceeded429, "", 2)
	tr2 := NewBackoffTransport(http.DefaultTransport, nil)
	tr2.MinInterval = 0
	if got := getStatus(t, tr2, ts2.URL); got != http.StatusTooManyRequests {
		t.Fatalf("status %d, want 429", got)
	}
	if n2.Load() != 1 {
		t.Fatalf("%d requests, want 1", n2.Load())
	}
}
