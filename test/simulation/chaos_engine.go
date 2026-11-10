package simulation

import (
	"fmt"
	"math/rand"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/test/simulation/testutil"
)

// ChaosConfig defines the failure and latency injection behaviors.
type ChaosConfig struct {
	// ErrorRate between 0.0 and 1.0 (e.g. 0.20 for 20% random failures)
	ErrorRate float64

	// InjectRateLimits turns on HTTP 429 responses with Retry-After headers
	InjectRateLimits bool
	RateLimitCount   int32 // Max consecutive 429s before success

	// InjectServerErrors turns on HTTP 500/502/503/504 responses
	InjectServerErrors bool

	// InjectTokenExpiration turns on HTTP 401 invalid_grant
	InjectTokenExpiration bool

	// DropConnections truncates the response body prematurely
	DropConnections bool

	// LatencyMin and LatencyMax specify artificial network latency
	LatencyMin time.Duration
	LatencyMax time.Duration

	// ForbiddenReason, when set to a testutil.Reason* key (e.g.
	// testutil.ReasonStorageQuotaExceeded), answers every WRITE request
	// (POST/PUT/PATCH/DELETE) with that reason's realistic Google error body
	// and status. Reads (GET/HEAD) pass through, so listings keep working the
	// way they do on a full Drive or an exhausted daily upload limit.
	ForbiddenReason string
}

// ChaosEngine manages runtime fault injection for the Mock Google Drive server.
type ChaosEngine struct {
	mu           sync.RWMutex
	config       ChaosConfig
	rateLimitHit atomic.Int32
	totalFaults  atomic.Int64
	totalHits    atomic.Int64
	rnd          *rand.Rand
}

// NewChaosEngine creates a new ChaosEngine with the given configuration.
func NewChaosEngine(cfg ChaosConfig) *ChaosEngine {
	return &ChaosEngine{
		config: cfg,
		rnd:    rand.New(rand.NewSource(time.Now().UnixNano())),
	}
}

// UpdateConfig dynamically updates the chaos behavior at runtime.
func (c *ChaosEngine) UpdateConfig(cfg ChaosConfig) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.config = cfg
	c.rateLimitHit.Store(0)
}

// Intercept inspects an HTTP request and injects latency or failures if configured.
// Returns true if the request was intercepted and handled with an error.
func (c *ChaosEngine) Intercept(w http.ResponseWriter, r *http.Request) bool {
	c.totalHits.Add(1)

	c.mu.RLock()
	cfg := c.config
	c.mu.RUnlock()

	// 1. Artificial Latency
	if cfg.LatencyMax > 0 {
		var d time.Duration
		if cfg.LatencyMax > cfg.LatencyMin {
			diff := cfg.LatencyMax - cfg.LatencyMin
			c.mu.Lock() // *rand.Rand is not goroutine-safe
			d = cfg.LatencyMin + time.Duration(c.rnd.Int63n(int64(diff)))
			c.mu.Unlock()
		} else {
			d = cfg.LatencyMin
		}
		if d > 0 {
			select {
			case <-time.After(d):
			case <-r.Context().Done():
				return true
			}
		}
	}

	// 2. Permanent Google error on writes (plan WP1: "Drive full" etc.)
	if cfg.ForbiddenReason != "" && r.Method != http.MethodGet && r.Method != http.MethodHead {
		c.totalFaults.Add(1)
		testutil.MustError(cfg.ForbiddenReason).WriteError(w, "")
		return true
	}

	// 3. Token Expiration (HTTP 401)
	if cfg.InjectTokenExpiration {
		c.totalFaults.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"code":401,"message":"Invalid Credentials","status":"UNAUTHENTICATED"}}`)
		return true
	}

	// 4. Rate Limiting (HTTP 429)
	if cfg.InjectRateLimits {
		cur := c.rateLimitHit.Add(1)
		if cfg.RateLimitCount <= 0 || cur <= cfg.RateLimitCount {
			c.totalFaults.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"code":429,"message":"User Rate Limit Exceeded","status":"RESOURCE_EXHAUSTED"}}`)
			return true
		}
	}

	// 5. Server Errors (HTTP 503 / 500)
	if cfg.InjectServerErrors {
		c.totalFaults.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprint(w, `{"error":{"code":503,"message":"Backend Error","status":"UNAVAILABLE"}}`)
		return true
	}

	// 6. Random Error Rate
	if cfg.ErrorRate > 0 {
		c.mu.Lock()
		roll := c.rnd.Float64()
		c.mu.Unlock()

		if roll < cfg.ErrorRate {
			c.totalFaults.Add(1)
			codes := []int{http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusInternalServerError}
			c.mu.Lock()
			code := codes[c.rnd.Intn(len(codes))]
			c.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			fmt.Fprintf(w, `{"error":{"code":%d,"message":"Chaos fault injected","status":"INTERNAL"}}`, code)
			return true
		}
	}

	// 7. Premature Connection Drop (Chunked response truncation)
	if cfg.DropConnections {
		c.totalFaults.Add(1)
		hj, ok := w.(http.Hijacker)
		if ok {
			conn, _, err := hj.Hijack()
			if err == nil {
				conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 1048576\r\n\r\npartial_data_dropped"))
				conn.Close()
				return true
			}
		}
	}

	return false
}

// Stats returns fault injection statistics.
func (c *ChaosEngine) Stats() (hits int64, faults int64) {
	return c.totalHits.Load(), c.totalFaults.Load()
}
