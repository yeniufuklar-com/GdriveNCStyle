package simulation

import (
	"net/http"
	"sync/atomic"

	"gdrive_mirror_wails/test/simulation/testutil"
)

// WP3 (plan §4): a server-side rate limit model for adaptive concurrency
// (AIMD) tests and measurements.
//
// Google's per-user write limits behave, seen from one client, like a
// capacity: up to some request rate everything passes, above it requests get
// 429/403 rateLimitExceeded. With a fixed per-request latency a rate is a
// concurrency cap (rate = concurrency / latency), which is easy to reason
// about in tests: the mock admits at most MaxConcurrent requests of the
// limited endpoints at once (latency included) and answers every request
// above that with HTTP 429 rateLimitExceeded. A client with fewer workers than
// the cap never sees a 429 but wastes capacity; one with more keeps hitting
// the limit.

// ConcurrencyLimit configures SetConcurrencyLimit.
type ConcurrencyLimit struct {
	// MaxConcurrent is the number of requests served at once (<= 0: off).
	MaxConcurrent int
	// Endpoints limited (empty = every endpoint). Requests of other endpoints
	// are neither counted nor limited.
	Endpoints []Endpoint
	// RetryAfter, if set, is sent verbatim as the Retry-After header of the
	// 429 responses.
	RetryAfter string
}

type concurrencyLimiter struct {
	cfg      ConcurrencyLimit
	eps      map[Endpoint]bool
	inFlight atomic.Int64
	peak     atomic.Int64
	rejected atomic.Int64
	admitted atomic.Int64
}

// SetConcurrencyLimit installs (MaxConcurrent <= 0: removes) the server-side
// rate limit model and resets its counters.
func (m *MockDriveServer) SetConcurrencyLimit(cfg ConcurrencyLimit) {
	if cfg.MaxConcurrent <= 0 {
		m.limiter.Store(nil)
		return
	}
	l := &concurrencyLimiter{cfg: cfg}
	if len(cfg.Endpoints) > 0 {
		l.eps = make(map[Endpoint]bool, len(cfg.Endpoints))
		for _, ep := range cfg.Endpoints {
			l.eps[ep] = true
		}
	}
	m.limiter.Store(l)
}

// ConcurrencyLimitStats reports the counters of the rate limit model.
type ConcurrencyLimitStats struct {
	Admitted    int64 // limited-endpoint requests served
	RateLimited int64 // limited-endpoint requests answered 429
	Peak        int64 // highest number of limited-endpoint requests served at once
}

// ConcurrencyLimitStats returns the counters of the installed model (zero
// without one).
func (m *MockDriveServer) ConcurrencyLimitStats() ConcurrencyLimitStats {
	l := m.limiter.Load()
	if l == nil {
		return ConcurrencyLimitStats{}
	}
	return ConcurrencyLimitStats{Admitted: l.admitted.Load(), RateLimited: l.rejected.Load(), Peak: l.peak.Load()}
}

// admitConcurrency is called by serveHTTP before the request is handled. It
// returns (release, true) when the request may proceed (release must be
// called when it is done) and false after answering it with a 429.
func (m *MockDriveServer) admitConcurrency(ep Endpoint, w http.ResponseWriter) (func(), bool) {
	l := m.limiter.Load()
	if l == nil || (l.eps != nil && !l.eps[ep]) {
		return func() {}, true
	}
	for {
		cur := l.inFlight.Load()
		if cur >= int64(l.cfg.MaxConcurrent) {
			l.rejected.Add(1)
			testutil.MustError(testutil.ReasonRateLimitExceeded429).WriteError(w, l.cfg.RetryAfter)
			return nil, false
		}
		if l.inFlight.CompareAndSwap(cur, cur+1) {
			for {
				p := l.peak.Load()
				if cur+1 <= p || l.peak.CompareAndSwap(p, cur+1) {
					break
				}
			}
			l.admitted.Add(1)
			return func() { l.inFlight.Add(-1) }, true
		}
	}
}
