package gdrive

import (
	"context"
	"io"
	"sync"
	"time"
)

// RateLimiter manages global throughput across multiple concurrent threads using a token-bucket algorithm.
type RateLimiter struct {
	mu          sync.Mutex
	bytesPerSec int64
	tokens      float64
	maxBurst    float64
	lastRefill  time.Time
}

// NewRateLimiter creates a new RateLimiter with the specified bytes-per-second limit.
// If bytesPerSec <= 0, the limiter operates in unlimited mode (no delays).
func NewRateLimiter(bytesPerSec int64) *RateLimiter {
	if bytesPerSec <= 0 {
		return &RateLimiter{bytesPerSec: 0}
	}
	burst := float64(bytesPerSec)
	return &RateLimiter{
		bytesPerSec: bytesPerSec,
		tokens:      burst,
		maxBurst:    burst,
		lastRefill:  time.Now(),
	}
}

// GetBytesPerSec returns current rate limit in bytes per second.
func (rl *RateLimiter) GetBytesPerSec() int64 {
	if rl == nil {
		return 0
	}
	rl.mu.Lock()
	defer rl.mu.Unlock()
	return rl.bytesPerSec
}

// SetBytesPerSec dynamically updates the rate limit.
func (rl *RateLimiter) SetBytesPerSec(bytesPerSec int64) {
	if rl == nil {
		return
	}
	rl.mu.Lock()
	defer rl.mu.Unlock()
	rl.bytesPerSec = bytesPerSec
	if bytesPerSec > 0 {
		burst := float64(bytesPerSec)
		rl.maxBurst = burst
		if rl.tokens > burst {
			rl.tokens = burst
		}
	}
}

// Take blocks until 'count' bytes are allowed to be transferred, or until context is canceled.
func (rl *RateLimiter) Take(ctx context.Context, count int64) error {
	if rl == nil || count <= 0 {
		return nil
	}

	for {
		if ctx != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}
		}

		rl.mu.Lock()
		if rl.bytesPerSec <= 0 {
			rl.mu.Unlock()
			return nil
		}

		now := time.Now()
		elapsed := now.Sub(rl.lastRefill).Seconds()
		rl.lastRefill = now

		rl.tokens += elapsed * float64(rl.bytesPerSec)
		if rl.tokens > rl.maxBurst {
			rl.tokens = rl.maxBurst
		}

		needed := float64(count)
		if rl.tokens >= needed {
			rl.tokens -= needed
			rl.mu.Unlock()
			return nil
		}

		// Calculate sleep time needed to accrue missing tokens
		missing := needed - rl.tokens
		sleepSec := missing / float64(rl.bytesPerSec)
		rl.mu.Unlock()

		sleepDuration := time.Duration(sleepSec * float64(time.Second))
		if sleepDuration > 200*time.Millisecond {
			sleepDuration = 200 * time.Millisecond // Cap sleep duration per cycle to stay responsive to ctx cancellation
		}

		if ctx != nil {
			select {
			case <-time.After(sleepDuration):
			case <-ctx.Done():
				return ctx.Err()
			}
		} else {
			time.Sleep(sleepDuration)
		}
	}
}

// RateLimitedReader wraps an io.Reader and enforces speed limits via RateLimiter.
type RateLimitedReader struct {
	ctx     context.Context
	r       io.Reader
	limiter *RateLimiter
}

// NewRateLimitedReader creates a new RateLimitedReader.
func NewRateLimitedReader(ctx context.Context, r io.Reader, limiter *RateLimiter) io.Reader {
	if limiter == nil || limiter.GetBytesPerSec() <= 0 {
		return r
	}
	return &RateLimitedReader{
		ctx:     ctx,
		r:       r,
		limiter: limiter,
	}
}

func (lr *RateLimitedReader) Read(p []byte) (int, error) {
	if lr.limiter == nil || lr.limiter.GetBytesPerSec() <= 0 {
		return lr.r.Read(p)
	}

	// Chunk reading to 64KB blocks for smooth bandwidth throttling
	maxChunk := 64 * 1024
	targetSlice := p
	if len(targetSlice) > maxChunk {
		targetSlice = targetSlice[:maxChunk]
	}

	n, err := lr.r.Read(targetSlice)
	if n > 0 {
		if takeErr := lr.limiter.Take(lr.ctx, int64(n)); takeErr != nil {
			return n, takeErr
		}
	}
	return n, err
}
