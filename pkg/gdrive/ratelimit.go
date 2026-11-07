package gdrive

import (
	"context"
	"io"
	"sync"
	"sync/atomic"
	"time"
)

// RateLimiter manages global throughput across multiple concurrent threads using a token-bucket algorithm.
type RateLimiter struct {
	mu          sync.Mutex
	bytesPerSec atomic.Int64
	tokens      float64
	maxBurst    float64
	lastRefill  time.Time
}

// NewRateLimiter creates a new RateLimiter with the specified bytes-per-second limit.
// If bytesPerSec <= 0, the limiter operates in unlimited mode (no delays).
func NewRateLimiter(bytesPerSec int64) *RateLimiter {
	if bytesPerSec <= 0 {
		rl := &RateLimiter{
			lastRefill: time.Now(),
		}
		rl.bytesPerSec.Store(0)
		return rl
	}
	burst := float64(bytesPerSec)
	rl := &RateLimiter{
		tokens:     burst,
		maxBurst:   burst,
		lastRefill: time.Now(),
	}
	rl.bytesPerSec.Store(bytesPerSec)
	return rl
}

// GetBytesPerSec returns current rate limit in bytes per second without acquiring any mutex lock.
func (rl *RateLimiter) GetBytesPerSec() int64 {
	if rl == nil {
		return 0
	}
	return rl.bytesPerSec.Load()
}

// SetBytesPerSec dynamically updates the rate limit.
func (rl *RateLimiter) SetBytesPerSec(bytesPerSec int64) {
	if rl == nil {
		return
	}
	if bytesPerSec < 0 {
		bytesPerSec = 0
	}

	rl.mu.Lock()
	defer rl.mu.Unlock()

	old := rl.bytesPerSec.Swap(bytesPerSec)
	rl.lastRefill = time.Now()

	if bytesPerSec > 0 {
		burst := float64(bytesPerSec)
		rl.maxBurst = burst
		if old <= 0 {
			rl.tokens = 0
		} else if rl.tokens > burst {
			rl.tokens = burst
		}
	}
}

// Take blocks until 'count' bytes are allowed to be transferred, or until context is canceled.
// It avoids deadlocks by slicing token consumption when count > maxBurst.
func (rl *RateLimiter) Take(ctx context.Context, count int64) error {
	if rl == nil || count <= 0 || rl.bytesPerSec.Load() <= 0 {
		return nil
	}

	remaining := float64(count)

	for {
		if ctx != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}
		}

		rl.mu.Lock()
		bps := rl.bytesPerSec.Load()
		if bps <= 0 {
			rl.mu.Unlock()
			return nil
		}

		now := time.Now()
		if rl.lastRefill.IsZero() {
			rl.lastRefill = now
		}
		elapsed := now.Sub(rl.lastRefill).Seconds()
		if elapsed < 0 {
			elapsed = 0
		}
		rl.lastRefill = now

		if rl.maxBurst <= 0 {
			rl.maxBurst = float64(bps)
		}

		rl.tokens += elapsed * float64(bps)
		if rl.tokens > rl.maxBurst {
			rl.tokens = rl.maxBurst
		}

		if rl.tokens > 0 {
			grant := remaining
			if grant > rl.tokens {
				grant = rl.tokens
			}
			rl.tokens -= grant
			remaining -= grant
			if remaining <= 0 {
				rl.mu.Unlock()
				return nil
			}
		}

		stepNeed := remaining
		if stepNeed > rl.maxBurst {
			stepNeed = rl.maxBurst
		}
		missing := stepNeed - rl.tokens
		if missing < 0 {
			missing = 0
		}
		sleepSec := missing / float64(bps)
		rl.mu.Unlock()

		sleepDuration := time.Duration(sleepSec * float64(time.Second))
		if sleepDuration > 100*time.Millisecond {
			sleepDuration = 100 * time.Millisecond
		}
		if sleepDuration < time.Millisecond {
			sleepDuration = time.Millisecond
		}

		if ctx != nil {
			timer := time.NewTimer(sleepDuration)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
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
// Returns RateLimitedReader even if limiter is in unlimited mode (bps <= 0) to support dynamic runtime rate limit updates.
func NewRateLimitedReader(ctx context.Context, r io.Reader, limiter *RateLimiter) io.Reader {
	if limiter == nil {
		return r
	}
	return &RateLimitedReader{
		ctx:     ctx,
		r:       r,
		limiter: limiter,
	}
}

func (lr *RateLimitedReader) Read(p []byte) (int, error) {
	if lr.limiter == nil {
		return lr.r.Read(p)
	}

	bps := lr.limiter.GetBytesPerSec()
	if bps <= 0 {
		return lr.r.Read(p)
	}

	// Dynamic chunk sizing based on bps (bps/16, bounded between 32KB and 4MB)
	maxChunk := int(bps / 16)
	if maxChunk < 32*1024 {
		maxChunk = 32 * 1024
	}
	if maxChunk > 4*1024*1024 {
		maxChunk = 4 * 1024 * 1024
	}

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

// RateLimitedWriter wraps an io.Writer and enforces speed limits via RateLimiter.
type RateLimitedWriter struct {
	ctx     context.Context
	w       io.Writer
	limiter *RateLimiter
}

// NewRateLimitedWriter creates a new RateLimitedWriter.
func NewRateLimitedWriter(ctx context.Context, w io.Writer, limiter *RateLimiter) io.Writer {
	if limiter == nil {
		return w
	}
	return &RateLimitedWriter{
		ctx:     ctx,
		w:       w,
		limiter: limiter,
	}
}

func (lw *RateLimitedWriter) Write(p []byte) (int, error) {
	if lw.limiter == nil {
		return lw.w.Write(p)
	}

	totalWritten := 0
	for len(p) > 0 {
		bps := lw.limiter.GetBytesPerSec()
		if bps <= 0 {
			n, err := lw.w.Write(p)
			totalWritten += n
			if err != nil {
				return totalWritten, err
			}
			if n < len(p) {
				return totalWritten, io.ErrShortWrite
			}
			return totalWritten, nil
		}

		maxChunk := int(bps / 16)
		if maxChunk < 32*1024 {
			maxChunk = 32 * 1024
		}
		if maxChunk > 4*1024*1024 {
			maxChunk = 4 * 1024 * 1024
		}

		chunk := p
		if len(chunk) > maxChunk {
			chunk = chunk[:maxChunk]
		}
		if err := lw.limiter.Take(lw.ctx, int64(len(chunk))); err != nil {
			return totalWritten, err
		}
		n, err := lw.w.Write(chunk)
		totalWritten += n
		if err != nil {
			return totalWritten, err
		}
		if n < len(chunk) {
			return totalWritten, io.ErrShortWrite
		}
		p = p[n:]
	}
	return totalWritten, nil
}

