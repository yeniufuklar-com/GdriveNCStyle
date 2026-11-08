package ncommander

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/api/googleapi"
)

// Test 1: Devre kesicinin CLOSED ➔ OPEN (HTTP 429) ➔ HALF-OPEN ➔ CLOSED döngüsü testi
func TestCircuitBreaker_HTTP429_Cycle(t *testing.T) {
	var events []CircuitBreakerEvent
	var eventsMu sync.Mutex

	cb := NewCircuitBreakerWithConfig(CircuitBreakerConfig{
		MaxConsecutiveErrors: 5,
		BackoffLadder:        []int{1, 2, 3}, // 1 second backoff for quick test execution
		TickInterval:         25 * time.Millisecond,
		OnEvent: func(evt CircuitBreakerEvent) {
			eventsMu.Lock()
			events = append(events, evt)
			eventsMu.Unlock()
		},
	})
	defer cb.Close()

	if cb.State() != CircuitClosed {
		t.Fatalf("Başlangıç durumu CLOSED olmalı, mevcut: %v", cb.State())
	}

	// 1. HTTP 429 trigger: rateLimitExceeded
	err429 := &googleapi.Error{
		Code:    429,
		Message: "rateLimitExceeded: User rate limit exceeded",
	}
	cb.OnTransferError(err429)

	if cb.State() != CircuitOpen {
		t.Fatalf("HTTP 429 sonrası durum OPEN olmalı, mevcut: %v", cb.State())
	}

	status := cb.GetStatus()
	if status.State != "OPEN" {
		t.Errorf("GetStatus().State bekleniyor 'OPEN', alınan: %s", status.State)
	}

	// 2. Wait for ticker to transition to HALF_OPEN
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cb.State() == CircuitHalfOpen {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	if cb.State() != CircuitHalfOpen {
		t.Fatalf("Bekleme süresi sonunda durum HALF_OPEN olmalı, mevcut: %v", cb.State())
	}

	// 3. Canary worker takes the probe
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	err := cb.BeforeTransfer(ctx)
	if err != nil {
		t.Fatalf("Canary BeforeTransfer hatasız geçmeli: %v", err)
	}

	// 4. Second worker attempting to enter should wait (canary in-flight)
	secondDone := make(chan error, 1)
	go func() {
		ctx2, cancel2 := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel2()
		secondDone <- cb.BeforeTransfer(ctx2)
	}()

	select {
	case errSecond := <-secondDone:
		if errSecond == nil {
			t.Fatalf("Canary yürütülürken ikinci worker BeforeTransfer geçmemeliydi")
		}
	case <-time.After(50 * time.Millisecond):
		// Expected: second worker is blocked waiting
	}

	// 5. Canary succeeds -> Circuit transitions to CLOSED
	cb.OnTransferSuccess()

	if cb.State() != CircuitClosed {
		t.Fatalf("Canary başarılı aktarım sonrası CLOSED olmalı, mevcut: %v", cb.State())
	}
	if cb.ConsecutiveNetErrors() != 0 {
		t.Errorf("ConsecutiveNetErrors sıfırlanmalı, mevcut: %d", cb.ConsecutiveNetErrors())
	}
}

// Test 2: 5 ardışık ağ hatası tetiklemesi testi
func TestCircuitBreaker_ConsecutiveNetworkErrors(t *testing.T) {
	cb := NewCircuitBreakerWithConfig(CircuitBreakerConfig{
		MaxConsecutiveErrors: 5,
		BackoffLadder:        []int{15, 30, 60},
		TickInterval:         100 * time.Millisecond,
		OnEvent:              nil,
	})
	defer cb.Close()

	netErrors := []error{
		errors.New("read: connection reset by peer"),
		errors.New("write: broken pipe"),
		errors.New("dial tcp: i/o timeout"),
		errors.New("connect: network is unreachable"),
	}

	// 1. 4 consecutive errors -> should NOT trip
	for i, netErr := range netErrors {
		cb.OnTransferError(netErr)
		if cb.State() != CircuitClosed {
			t.Fatalf("Hata #%d sonrası devre kesici açılmamalı, durum: %v", i+1, cb.State())
		}
	}

	if cb.ConsecutiveNetErrors() != 4 {
		t.Fatalf("Beklenen ardışık hata sayısı 4, mevcut: %d", cb.ConsecutiveNetErrors())
	}

	// 2. Normal successful transfer resets consecutive counter
	cb.OnTransferSuccess()
	if cb.ConsecutiveNetErrors() != 0 {
		t.Fatalf("Başarılı aktarım sonrası hata sayacı 0 olmalı, mevcut: %d", cb.ConsecutiveNetErrors())
	}

	// 3. Send 5 consecutive network errors -> trips OPEN on 5th
	for i := 1; i <= 5; i++ {
		cb.OnTransferError(fmt.Errorf("connection reset #%d", i))
		if i < 5 && cb.State() != CircuitClosed {
			t.Fatalf("Hata #%d'de devre kesici henüz açılmamalıydı", i)
		}
	}

	if cb.State() != CircuitOpen {
		t.Fatalf("5 ardışık ağ hatası sonrası durum OPEN olmalı, mevcut: %v", cb.State())
	}
}

// Test 3: Manuel ResumeCircuitBreaker testi
func TestCircuitBreaker_ManualResume(t *testing.T) {
	cb := NewCircuitBreakerWithConfig(CircuitBreakerConfig{
		MaxConsecutiveErrors: 5,
		BackoffLadder:        []int{60, 60, 60}, // Long 60s cooldown
		TickInterval:         1 * time.Second,
		OnEvent:              nil,
	})
	defer cb.Close()

	// Trip open
	cb.TripOpen("Test manual trip")
	if cb.State() != CircuitOpen {
		t.Fatalf("Trip sonrası durum OPEN olmalı, mevcut: %v", cb.State())
	}

	// User clicks [⚡ Şimdi Dene]
	cb.ResumeCircuitBreaker()

	if cb.State() != CircuitHalfOpen {
		t.Fatalf("ResumeCircuitBreaker sonrası durum derhal HALF_OPEN olmalı, mevcut: %v", cb.State())
	}

	// Canary worker should be permitted immediately
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	if err := cb.BeforeTransfer(ctx); err != nil {
		t.Fatalf("Resume sonrası Canary BeforeTransfer derhal geçmeli: %v", err)
	}

	// Canary succeeds -> CLOSED
	cb.OnTransferSuccess()
	if cb.State() != CircuitClosed {
		t.Fatalf("Canary başarı sonrası CLOSED olmalı, mevcut: %v", cb.State())
	}
}

// Test 4: Canary Failure & Gradual Backoff Escalation (15s -> 30s -> 60s)
func TestCircuitBreaker_CanaryFailure_Escalation(t *testing.T) {
	cb := NewCircuitBreakerWithConfig(CircuitBreakerConfig{
		MaxConsecutiveErrors: 5,
		BackoffLadder:        []int{15, 30, 60},
		TickInterval:         1 * time.Second,
		OnEvent:              nil,
	})
	defer cb.Close()

	// 1st trip: backoff = 15s
	cb.OnTransferError(errors.New("userRateLimitExceeded: quota exceeded"))
	if cb.BackoffSeconds() != 15 {
		t.Fatalf("İlk açılışta backoff 15 olmalı, alınan: %d", cb.BackoffSeconds())
	}

	// Fast-forward to HALF_OPEN via manual resume
	cb.ResumeCircuitBreaker()
	if cb.State() != CircuitHalfOpen {
		t.Fatalf("Durum HALF_OPEN olmalı")
	}

	// Canary fails!
	cb.OnTransferError(errors.New("canary connection reset"))
	if cb.State() != CircuitOpen {
		t.Fatalf("Canary hata alınca durum tekrar OPEN olmalı, alınan: %v", cb.State())
	}
	if cb.BackoffSeconds() != 30 {
		t.Fatalf("Canary hatası sonrası backoff 30 olmalı, alınan: %d", cb.BackoffSeconds())
	}

	// Fast-forward to HALF_OPEN again
	cb.ResumeCircuitBreaker()
	// Canary fails again!
	cb.OnTransferError(errors.New("canary connection reset 2"))
	if cb.BackoffSeconds() != 60 {
		t.Fatalf("İkinci canary hatası sonrası backoff 60 olmalı, alınan: %d", cb.BackoffSeconds())
	}

	// Fast-forward and succeed -> resets to initial tier
	cb.ResumeCircuitBreaker()
	cb.OnTransferSuccess()
	if cb.State() != CircuitClosed {
		t.Fatalf("Başarı sonrası CLOSED olmalı")
	}

	// Next fresh trip starts at 15s again
	cb.OnTransferError(errors.New("Too Many Requests"))
	if cb.BackoffSeconds() != 15 {
		t.Fatalf("Sıfırlanma sonrası yeni açılışta backoff 15 olmalı, alınan: %d", cb.BackoffSeconds())
	}
}

// Test 5: Concurrency & Race-free execution under -race
func TestCircuitBreaker_ConcurrentWorkers(t *testing.T) {
	cb := NewCircuitBreakerWithConfig(CircuitBreakerConfig{
		MaxConsecutiveErrors: 3,
		BackoffLadder:        []int{1, 1, 1},
		TickInterval:         10 * time.Millisecond,
		OnEvent:              nil,
	})
	defer cb.Close()

	var wg sync.WaitGroup
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()

	var successCount atomic.Int64
	var errCount atomic.Int64

	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for {
				if ctx.Err() != nil {
					return
				}
				err := cb.BeforeTransfer(ctx)
				if err != nil {
					return
				}
				// Simulate quick task
				if id%3 == 0 {
					cb.OnTransferError(errors.New("i/o timeout"))
					errCount.Add(1)
				} else {
					cb.OnTransferSuccess()
					successCount.Add(1)
				}
				time.Sleep(5 * time.Millisecond)
			}
		}(i)
	}

	// Background resumer
	go func() {
		for {
			if ctx.Err() != nil {
				return
			}
			if cb.State() == CircuitOpen {
				cb.ResumeCircuitBreaker()
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()

	wg.Wait()

	if successCount.Load() == 0 && errCount.Load() == 0 {
		t.Errorf("Eşzamanlı test sırasında hiçbir aktarım gerçekleştirilemedi")
	}
}

// Test 6: RetryFailedItems integration test
func TestTransferEngine_RetryFailedItems(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_retry_queue.db")

	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		t.Fatalf("NewQueueDB başarısız: %v", err)
	}
	defer qdb.Close()

	jobID := "job_test_failed_1"
	origJob := TransferJobRecord{
		ID:             jobID,
		OpType:         "copy",
		SrcKind:        "local",
		TgtKind:        "local",
		ItemsJSON:      `["/tmp/src/file1.txt", "/tmp/src/file2.txt"]`,
		TargetDir:      "/tmp/dest",
		ConflictPolicy: "smart_skip",
		Status:         "FAILED",
	}

	if err := qdb.EnqueueJob(origJob); err != nil {
		t.Fatalf("EnqueueJob başarısız: %v", err)
	}

	// Record 1 success and 2 failures
	_ = qdb.RecordItem(jobID, "/tmp/src/success.txt", "/tmp/dest", 100, "COMPLETED", "")
	_ = qdb.RecordItem(jobID, "/tmp/src/fail1.txt", "/tmp/dest", 200, "FAILED", "429 Too Many Requests")
	_ = qdb.RecordItem(jobID, "/tmp/src/fail2.txt", "/tmp/dest", 300, "FAILED", "connection reset by peer")

	engine := NewTransferEngine(nil, nil)
	engine.SetQueueDB(qdb)
	// Simulate an active job running so newly retried job remains in PENDING queue
	engine.isRunning.Store(true)

	localSrc := NewLocalFileSource()
	engine.SourceResolver = func(kind string) (FileSource, error) {
		return localSrc, nil
	}

	// RetryFailedItems
	err = engine.RetryFailedItems(jobID)
	if err != nil {
		t.Fatalf("RetryFailedItems başarısız: %v", err)
	}

	// Verify pending jobs contains the newly enqueued job
	pending, err := qdb.GetPendingJobs()
	if err != nil {
		t.Fatalf("GetPendingJobs başarısız: %v", err)
	}

	if len(pending) == 0 {
		t.Fatalf("Retry sonrası yeni PENDING iş bulunmalıydı")
	}

	newJob := pending[0]
	if newJob.Status != "PENDING" {
		t.Errorf("Beklenen durum PENDING, alınan: %s", newJob.Status)
	}
	if newJob.TargetDir != "/tmp/dest" {
		t.Errorf("Beklenen TargetDir '/tmp/dest', alınan: %s", newJob.TargetDir)
	}
}
