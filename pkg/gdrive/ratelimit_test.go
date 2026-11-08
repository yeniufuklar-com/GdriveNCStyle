package gdrive

import (
	"bytes"
	"context"
	"io"
	"sync"
	"sync/atomic"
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

func TestRateLimiter_DynamicSetBytesPerSec(t *testing.T) {
	rl := NewRateLimiter(0)
	if rl.GetBytesPerSec() != 0 {
		t.Fatalf("expected 0, got %d", rl.GetBytesPerSec())
	}

	// Negative should clamp to 0
	rl.SetBytesPerSec(-1000)
	if rl.GetBytesPerSec() != 0 {
		t.Fatalf("expected 0, got %d", rl.GetBytesPerSec())
	}

	// Transition from 0 to positive: tokens should be initialized to 0 (no initial burst spike)
	rl.SetBytesPerSec(100 * 1024)
	if rl.GetBytesPerSec() != 100*1024 {
		t.Fatalf("expected 102400, got %d", rl.GetBytesPerSec())
	}
	if rl.tokens != 0 {
		t.Errorf("expected tokens to be 0 after transitioning from 0, got %f", rl.tokens)
	}

	// Dynamic lower limit: burst should clamp tokens
	rl.tokens = 80 * 1024
	rl.SetBytesPerSec(40 * 1024)
	if rl.GetBytesPerSec() != 40*1024 {
		t.Fatalf("expected 40960, got %d", rl.GetBytesPerSec())
	}
	if rl.tokens > 40*1024 {
		t.Errorf("expected tokens to be clamped to 40960, got %f", rl.tokens)
	}
}

func TestRateLimiter_DeadlockProtection_CountExceedsBurst(t *testing.T) {
	// Burst is 50 KB, but count is 100 KB (2x maxBurst)
	// In the old algorithm, this caused an unrecoverable infinite loop / deadlock!
	limit := int64(100 * 1024)
	rl := NewRateLimiter(limit)

	// Drain initial burst
	_ = rl.Take(context.Background(), limit)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	start := time.Now()
	// Asking for 150 KB with a 100 KB maxBurst
	err := rl.Take(ctx, 150*1024)
	if err != nil {
		t.Fatalf("Take unexpectedly failed or timed out (deadlock check): %v", err)
	}
	elapsed := time.Since(start)
	// At 100 KB/s, 150 KB should take ~1.3s - 1.8s
	if elapsed < 1200*time.Millisecond {
		t.Errorf("expected elapsed >= 1.2s, got %v", elapsed)
	}
}

func TestRateLimitedWriter_PassThrough(t *testing.T) {
	var buf bytes.Buffer
	data := []byte("Hello rate limited writer!")

	// 1. Nil limiter
	w := NewRateLimitedWriter(context.Background(), &buf, nil)
	n, err := w.Write(data)
	if err != nil || n != len(data) {
		t.Fatalf("expected successful write without limiter, n=%d, err=%v", n, err)
	}
	if buf.String() != string(data) {
		t.Errorf("mismatch: got %s", buf.String())
	}

	// 2. Unlimited mode limiter (0 bps)
	buf.Reset()
	unlimited := NewRateLimiter(0)
	w2 := NewRateLimitedWriter(context.Background(), &buf, unlimited)
	n2, err := w2.Write(data)
	if err != nil || n2 != len(data) {
		t.Fatalf("expected successful write in unlimited mode, n=%d, err=%v", n2, err)
	}
	if buf.String() != string(data) {
		t.Errorf("mismatch: got %s", buf.String())
	}
}

func TestRateLimitedWriter_Throttling(t *testing.T) {
	var buf bytes.Buffer
	// 50 KB/s limiter
	limit := int64(50 * 1024)
	rl := NewRateLimiter(limit)

	w := NewRateLimitedWriter(context.Background(), &buf, rl)

	// Write 50 KB (consumes burst)
	chunk1 := bytes.Repeat([]byte("B"), 50*1024)
	_, err := w.Write(chunk1)
	if err != nil {
		t.Fatalf("first write failed: %v", err)
	}

	// Write 25 KB -> should be throttled by ~400-600ms
	chunk2 := bytes.Repeat([]byte("C"), 25*1024)
	start := time.Now()
	_, err = w.Write(chunk2)
	if err != nil {
		t.Fatalf("second write failed: %v", err)
	}
	elapsed := time.Since(start)
	if elapsed < 350*time.Millisecond {
		t.Errorf("expected throttle delay >= 350ms, got %v", elapsed)
	}

	if buf.Len() != 75*1024 {
		t.Errorf("expected 75KB total written, got %d", buf.Len())
	}
}

func TestRateLimitedReader_DynamicLimitActivation(t *testing.T) {
	data := bytes.Repeat([]byte("Z"), 64*1024)
	r := bytes.NewReader(data)
	rl := NewRateLimiter(0) // Start unlimited

	// Must return a RateLimitedReader even if rl.GetBytesPerSec() == 0
	lr := NewRateLimitedReader(context.Background(), r, rl)
	if _, ok := lr.(*RateLimitedReader); !ok {
		t.Fatalf("expected *RateLimitedReader returned even with 0 bps")
	}

	// Dynamically activate rate limit to 100 KB/s
	rl.SetBytesPerSec(100 * 1024)

	buf, err := io.ReadAll(lr)
	if err != nil {
		t.Fatalf("ReadAll failed: %v", err)
	}
	if len(buf) != len(data) {
		t.Errorf("expected %d bytes, got %d", len(data), len(buf))
	}
}

type shortWriter struct {
	maxWrite int
	written  int
}

func (s *shortWriter) Write(p []byte) (int, error) {
	toWrite := len(p)
	if toWrite > s.maxWrite {
		toWrite = s.maxWrite
	}
	s.written += toWrite
	return toWrite, nil
}

func TestRateLimitedWriter_ShortWriteReturnsError(t *testing.T) {
	rl := NewRateLimiter(100 * 1024)
	sw := &shortWriter{maxWrite: 10} // Writes at most 10 bytes without returning error
	w := NewRateLimitedWriter(context.Background(), sw, rl)

	data := bytes.Repeat([]byte("X"), 32*1024)
	n, err := w.Write(data)
	if err != io.ErrShortWrite {
		t.Fatalf("expected io.ErrShortWrite on short write, got: %v (n=%d)", err, n)
	}
}

func TestRateLimitedWriter_DynamicLimitDeactivation(t *testing.T) {
	var buf bytes.Buffer
	rl := NewRateLimiter(50 * 1024) // 50 KB/s
	w := NewRateLimitedWriter(context.Background(), &buf, rl)

	// Turn off limit dynamically
	rl.SetBytesPerSec(0)

	start := time.Now()
	data := bytes.Repeat([]byte("M"), 100*1024)
	n, err := w.Write(data)
	if err != nil {
		t.Fatalf("write failed: %v", err)
	}
	if n != len(data) {
		t.Errorf("expected %d bytes written, got %d", len(data), n)
	}
	if time.Since(start) > 50*time.Millisecond {
		t.Errorf("writing in deactivated limit mode took too long: %v", time.Since(start))
	}
}

func TestRateLimiter_Take_ZeroMaxBurstRecovery(t *testing.T) {
	// Limiter with maxBurst = 0 but bps > 0 (simulates manual/unrefilled state)
	rl := &RateLimiter{}
	rl.bytesPerSec.Store(100 * 1024)

	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	err := rl.Take(ctx, 1024)
	if err != nil {
		t.Fatalf("Take should recover from zero maxBurst and succeed, got: %v", err)
	}
	if rl.maxBurst <= 0 {
		t.Errorf("expected maxBurst to be initialized, got %f", rl.maxBurst)
	}
}

func TestRateLimiter_Take_ClockSkewBackward(t *testing.T) {
	rl := NewRateLimiter(50 * 1024)
	// Artificially simulate lastRefill in the future (backward clock jump)
	rl.mu.Lock()
	rl.lastRefill = time.Now().Add(10 * time.Minute)
	rl.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	err := rl.Take(ctx, 1024)
	if err != nil {
		t.Fatalf("Take should safely handle future lastRefill, got: %v", err)
	}
}

func TestRateLimiter_LargeCountExceedingMaxBurst_NoDeadlock(t *testing.T) {
	// bytesPerSec = 2 * 1024 * 1024 (2 MB/s, maxBurst = 2 MB)
	limit := int64(2 * 1024 * 1024)
	rl := NewRateLimiter(limit)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	// 1. Direct Take call requesting 3 MB (> 2 MB maxBurst)
	// Initial burst = 2 MB. Remaining 1 MB will be refilled over ~0.5s.
	start := time.Now()
	err := rl.Take(ctx, 3*1024*1024)
	if err != nil {
		t.Fatalf("Take unexpectedly failed or timed out: %v", err)
	}
	elapsed := time.Since(start)
	if elapsed < 350*time.Millisecond || elapsed > 2500*time.Millisecond {
		t.Errorf("expected completion in ~0.5s-1.5s, got %v", elapsed)
	}

	// 2. RateLimitedWriter writing 3 MB with maxBurst = 2 MB
	var buf bytes.Buffer
	w := NewRateLimitedWriter(ctx, &buf, rl)
	// Drain any leftover tokens
	_ = rl.Take(ctx, limit)

	startW := time.Now()
	testPayload := bytes.Repeat([]byte("X"), 3*1024*1024)
	n, err := w.Write(testPayload)
	if err != nil {
		t.Fatalf("RateLimitedWriter Write failed: %v", err)
	}
	if n != len(testPayload) {
		t.Errorf("expected %d bytes written, got %d", len(testPayload), n)
	}
	elapsedW := time.Since(startW)
	// At 2 MB/s with drained burst, 3 MB should take ~1.2s-2.0s
	if elapsedW < 1200*time.Millisecond {
		t.Errorf("expected RateLimitedWriter write delay >= 1.2s, got %v", elapsedW)
	}
	if buf.Len() != len(testPayload) {
		t.Errorf("expected buffer length %d, got %d", len(testPayload), buf.Len())
	}

	// 3. RateLimitedReader reading 3 MB with maxBurst = 2 MB
	rl3 := NewRateLimiter(limit)
	rPayload := bytes.Repeat([]byte("Y"), 3*1024*1024)
	r := bytes.NewReader(rPayload)
	lr := NewRateLimitedReader(ctx, r, rl3)

	startR := time.Now()
	readDst, err := io.ReadAll(lr)
	if err != nil {
		t.Fatalf("RateLimitedReader ReadAll failed: %v", err)
	}
	elapsedR := time.Since(startR)
	if len(readDst) != len(rPayload) {
		t.Fatalf("expected %d bytes read, got %d", len(rPayload), len(readDst))
	}
	// With initial burst of 2 MB, the remaining 1 MB refilled at 2 MB/s takes ~0.5s
	if elapsedR < 350*time.Millisecond || elapsedR > 2500*time.Millisecond {
		t.Errorf("expected RateLimitedReader completion in ~0.5s-1.5s, got %v", elapsedR)
	}
}

type chunkRecordingWriter struct {
	chunkSizes []int
}

func (cw *chunkRecordingWriter) Write(p []byte) (int, error) {
	cw.chunkSizes = append(cw.chunkSizes, len(p))
	return len(p), nil
}

func TestRateLimiter_HighSpeed_1000MBps_And_10000MBps(t *testing.T) {
	speeds := []struct {
		name string
		bps  int64
	}{
		{"1000MBps", 1000 * 1024 * 1024},
		{"10000MBps", 10000 * 1024 * 1024},
	}

	for _, sc := range speeds {
		t.Run(sc.name, func(t *testing.T) {
			rl := NewRateLimiter(sc.bps)

			// Verify maxChunk = 4 MB scaling on Reader:
			// If buffer size is 8 MB, Read should only read maxChunk (4 MB) in a single call.
			largePayload := bytes.Repeat([]byte("A"), 8*1024*1024)
			r := bytes.NewReader(largePayload)
			lr := NewRateLimitedReader(context.Background(), r, rl)

			readBuf := make([]byte, 8*1024*1024)
			n, err := lr.Read(readBuf)
			if err != nil && err != io.EOF {
				t.Fatalf("first Read failed: %v", err)
			}
			if n != 4*1024*1024 {
				t.Fatalf("expected Read to clamp to maxChunk 4MB (4194304), got %d", n)
			}

			// Verify maxChunk = 4 MB scaling on Writer:
			// If buffer size is 8 MB, Write should break it into 4 MB chunks.
			recWriter := &chunkRecordingWriter{}
			lw := NewRateLimitedWriter(context.Background(), recWriter, rl)
			wn, wErr := lw.Write(largePayload)
			if wErr != nil {
				t.Fatalf("RateLimitedWriter Write failed: %v", wErr)
			}
			if wn != len(largePayload) {
				t.Fatalf("expected %d written, got %d", len(largePayload), wn)
			}
			if len(recWriter.chunkSizes) != 2 || recWriter.chunkSizes[0] != 4*1024*1024 || recWriter.chunkSizes[1] != 4*1024*1024 {
				t.Fatalf("expected RateLimitedWriter chunks [4MB, 4MB], got %v", recWriter.chunkSizes)
			}

			// 8 concurrent goroutines transferring 4 MB each (total 32 MB) through Reader and Writer
			const numWorkers = 8
			const perWorkerSize = 4 * 1024 * 1024
			var wg sync.WaitGroup

			for i := 0; i < numWorkers; i++ {
				wg.Add(1)
				workerID := byte(i + 1)
				go func() {
					defer wg.Done()
					srcData := bytes.Repeat([]byte{workerID}, perWorkerSize)
					srcReader := bytes.NewReader(srcData)
					limReader := NewRateLimitedReader(context.Background(), srcReader, rl)

					var dstBuf bytes.Buffer
					limWriter := NewRateLimitedWriter(context.Background(), &dstBuf, rl)

					buf := make([]byte, 1024*1024) // 1MB buffer
					written, copyErr := io.CopyBuffer(limWriter, limReader, buf)
					if copyErr != nil {
						t.Errorf("worker %d copy failed: %v", workerID, copyErr)
						return
					}
					if written != perWorkerSize {
						t.Errorf("worker %d expected %d bytes, got %d", workerID, perWorkerSize, written)
					}
					if !bytes.Equal(dstBuf.Bytes(), srcData) {
						t.Errorf("worker %d data corruption detected", workerID)
					}
				}()
			}
			wg.Wait()
		})
	}
}

func TestRateLimitedReaderAndWriter_LiveTransitionFromZeroToLimitedAndBack(t *testing.T) {
	// Start with NewRateLimiter(0) (Unlimited)
	rl := NewRateLimiter(0)

	const totalSize = 16 * 1024 * 1024 // 16 MB
	srcData := bytes.Repeat([]byte("L"), totalSize)

	r := bytes.NewReader(srcData)
	lr := NewRateLimitedReader(context.Background(), r, rl)

	var dstBuf bytes.Buffer
	lw := NewRateLimitedWriter(context.Background(), &dstBuf, rl)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	transitions := []struct {
		rate int64
		name string
	}{
		{500 * 1024 * 1024, "500MBps"},
		{1000 * 1024 * 1024, "1000MBps"},
		{0, "0 (Unlimited)"},
		{2000 * 1024 * 1024, "2000MBps"},
	}

	// Track bytes transferred during each transition state
	// State 0 = initial (0 bps)
	// State 1 = 500 MB/s
	// State 2 = 1000 MB/s
	// State 3 = 0 (Unlimited)
	// State 4 = 2000 MB/s
	var bytesInState [5]atomic.Int64
	var currentState atomic.Int32
	currentState.Store(0)

	var wg sync.WaitGroup
	wg.Add(2)

	// Goroutine 1: active streaming transfer through reader and writer
	go func() {
		defer wg.Done()
		buf := make([]byte, 256*1024) // 256KB chunks
		for {
			if ctx.Err() != nil {
				return
			}
			nr, rErr := lr.Read(buf)
			if nr > 0 {
				st := currentState.Load()
				if st >= 0 && int(st) < len(bytesInState) {
					bytesInState[st].Add(int64(nr))
				}
				nw, wErr := lw.Write(buf[:nr])
				if wErr != nil {
					t.Errorf("live transition writer error: %v", wErr)
					return
				}
				if nw != nr {
					t.Errorf("short write in live transition: %d != %d", nw, nr)
					return
				}
				// Small yield to allow transitions to interleave nicely across stream
				time.Sleep(500 * time.Microsecond)
			}
			if rErr == io.EOF {
				break
			}
			if rErr != nil {
				t.Errorf("live transition reader error: %v", rErr)
				return
			}
		}
	}()

	// Goroutine 2: parallel live rate limit transitions
	// 500 MB/s -> 1000 MB/s -> 0 (Unlimited) -> 2000 MB/s
	go func() {
		defer wg.Done()
		// Let initial 0 bps stream some chunks
		time.Sleep(10 * time.Millisecond)

		for i, tr := range transitions {
			currentState.Store(int32(i + 1))
			rl.SetBytesPerSec(tr.rate)
			// Wait until at least one chunk is transferred in this state or short deadline
			deadline := time.Now().Add(100 * time.Millisecond)
			for time.Now().Before(deadline) && bytesInState[i+1].Load() == 0 {
				time.Sleep(500 * time.Microsecond)
			}
		}
	}()

	wg.Wait()

	if dstBuf.Len() != totalSize {
		t.Fatalf("expected dstBuf length %d, got %d", totalSize, dstBuf.Len())
	}
	if !bytes.Equal(dstBuf.Bytes(), srcData) {
		t.Fatal("data mismatch after live rate transitions")
	}

	// Verify that every state actually transferred data through the rate limited wrappers
	for i := 0; i < len(bytesInState); i++ {
		transferred := bytesInState[i].Load()
		if transferred == 0 {
			t.Errorf("state %d transferred 0 bytes; transfer was not active during this transition", i)
		}
	}

	// Additional concurrent race verification:
	// Multiple goroutines reading and writing simultaneously while SetBytesPerSec is dynamically updated
	var raceWg sync.WaitGroup
	var stopRace atomic.Bool
	for g := 0; g < 4; g++ {
		raceWg.Add(1)
		go func(workerID byte) {
			defer raceWg.Done()
			smallData := bytes.Repeat([]byte{workerID}, 128*1024)
			for !stopRace.Load() {
				rdr := NewRateLimitedReader(ctx, bytes.NewReader(smallData), rl)
				var wBuf bytes.Buffer
				wtr := NewRateLimitedWriter(ctx, &wBuf, rl)
				_, _ = io.Copy(wtr, rdr)
			}
		}(byte(g + 1))
	}

	for _, rate := range []int64{100 * 1024 * 1024, 0, 5000 * 1024 * 1024, 250 * 1024 * 1024, 0, 10000 * 1024 * 1024, 0} {
		time.Sleep(2 * time.Millisecond)
		rl.SetBytesPerSec(rate)
	}
	stopRace.Store(true)
	raceWg.Wait()
}



