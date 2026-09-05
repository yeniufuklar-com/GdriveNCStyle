package gdrive

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"
)

func TestRateLimiter_Unlimited(t *testing.T) {
	limiter := NewRateLimiter(0)
	if limiter.GetBytesPerSec() != 0 {
		t.Errorf("expected 0 bytesPerSec, got %d", limiter.GetBytesPerSec())
	}

	start := time.Now()
	err := limiter.Take(context.Background(), 10*1024*1024)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if time.Since(start) > 50*time.Millisecond {
		t.Errorf("unlimited limiter took too long: %v", time.Since(start))
	}
}

func TestRateLimiter_Throttling(t *testing.T) {
	// 50 KB/s limit
	limit := int64(50 * 1024)
	limiter := NewRateLimiter(limit)

	// Consume initial burst (50KB)
	_ = limiter.Take(context.Background(), limit)

	start := time.Now()
	// Request another 25 KB -> at 50 KB/s should take around ~400-600ms
	err := limiter.Take(context.Background(), 25*1024)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	elapsed := time.Since(start)
	if elapsed < 350*time.Millisecond {
		t.Errorf("expected throttling delay of >=350ms, got %v", elapsed)
	}
}

func TestRateLimiter_ContextCancellation(t *testing.T) {
	limit := int64(10 * 1024) // 10 KB/s
	limiter := NewRateLimiter(limit)
	_ = limiter.Take(context.Background(), limit) // drain burst

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	err := limiter.Take(ctx, 100*1024) // Need 10 seconds of tokens, context expires in 50ms
	if err != context.DeadlineExceeded {
		t.Errorf("expected DeadlineExceeded, got %v", err)
	}
}

func TestRateLimitedReader_PassThrough(t *testing.T) {
	data := []byte("Hello, Google Drive rate limited reader test!")
	r := bytes.NewReader(data)
	lr := NewRateLimitedReader(context.Background(), r, nil)

	buf := make([]byte, len(data))
	n, err := io.ReadFull(lr, buf)
	if err != nil {
		t.Fatalf("read failed: %v", err)
	}
	if n != len(data) {
		t.Errorf("expected %d bytes, got %d", len(data), n)
	}
	if string(buf) != string(data) {
		t.Errorf("data mismatch: got %s", string(buf))
	}
}

func TestRateLimitedReader_WithLimiter(t *testing.T) {
	data := bytes.Repeat([]byte("A"), 10*1024)
	r := bytes.NewReader(data)
	limiter := NewRateLimiter(1024 * 1024) // 1MB/s
	lr := NewRateLimitedReader(context.Background(), r, limiter)

	buf, err := io.ReadAll(lr)
	if err != nil {
		t.Fatalf("ReadAll failed: %v", err)
	}
	if len(buf) != len(data) {
		t.Errorf("expected %d bytes, got %d", len(data), len(buf))
	}
}
