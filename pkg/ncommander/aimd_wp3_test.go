package ncommander

// WP3 (plan §4): adaptive concurrency (AIMD) of NCommander jobs. The mock
// Drive models Google's write rate limit as a server-side concurrency cap
// (simulation.SetConcurrencyLimit): above it uploads get 429.

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/test/simulation"
	"gdrive_mirror_wails/test/simulation/testutil"
)

// wp3Tuning shortens the production constants (K=20, 30 s hold) to fit a
// sub-second job; the algorithm is unchanged.
var wp3Tuning = gdrive.AIMDTuning{IncreaseAfter: 4, IncreaseHold: 100 * time.Millisecond}

// limitedDriveTarget is a Drive source on a mock whose uploads are capped at
// serverCap concurrent requests, with the production BackoffTransport (account
// throttle bound) and no request pacing.
func limitedDriveTarget(t testing.TB, serverCap int, latency time.Duration) (*GDriveFileSource, *simulation.MockDriveServer) {
	t.Helper()
	m := simulation.NewMockDriveServer(nil)
	t.Cleanup(m.Close)
	m.SetLatency(simulation.EndpointUploadCreate, latency)
	m.SetConcurrencyLimit(simulation.ConcurrencyLimit{MaxConcurrent: serverCap, Endpoints: []simulation.Endpoint{simulation.EndpointUploadCreate}})
	tr := m.BackoffTransport(nil)
	tr.MinInterval = 0
	srv, err := m.DriveServiceWithTransport(context.Background(), tr)
	if err != nil {
		t.Fatal(err)
	}
	return NewGDriveFileSource(srv), m
}

// progressRecorder wraps the engine's emitter and keeps the WP3 fields of
// nc:progress and nc:start (JSON view, as the UI sees them).
type progressRecorder struct {
	mu       sync.Mutex
	progress []map[string]interface{}
	start    []map[string]interface{}
}

func (r *progressRecorder) install(t testing.TB, e *TransferEngine) {
	inner := e.EventEmitter
	e.EventEmitter = func(event string, data interface{}) {
		switch event {
		case "nc:progress":
			v := jsonView(t, data)
			r.mu.Lock()
			r.progress = append(r.progress, v)
			r.mu.Unlock()
		case "nc:start":
			v := jsonView(t, data)
			r.mu.Lock()
			r.start = append(r.start, v)
			r.mu.Unlock()
		}
		if inner != nil {
			inner(event, data)
		}
	}
}

func (r *progressRecorder) limits() (limits []int, maxes []int, withKeys int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range r.progress {
		has := false
		for k := range p {
			if strings.HasPrefix(k, "concurrency_") {
				has = true
			}
		}
		if has {
			withKeys++
		}
		if p["concurrency_mode"] == "auto" {
			l, _ := p["concurrency_limit"].(float64)
			m, _ := p["concurrency_max"].(float64)
			limits = append(limits, int(l))
			maxes = append(maxes, int(m))
		}
	}
	return
}

func TestEngine_AutoConcurrency_AdaptsToServerLimit(t *testing.T) {
	const files, workers, serverCap = 160, 12, 3
	tree := buildLocalTree(t, t.TempDir(), "src", files, 4, 1)
	tgt, m := limitedDriveTarget(t, serverCap, 20*time.Millisecond)

	rec := &progressRecorder{}
	var engine *TransferEngine
	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, tgt, "/", ConflictOverwrite, workers, 60*time.Second, func(e *TransferEngine) {
		engine = e
		e.SetConcurrencyMode("auto")
		e.SetAIMDTuning(wp3Tuning)
		rec.install(t, e)
	})
	st := engine.ConcurrencyStats()
	lim := m.ConcurrencyLimitStats()
	limits, maxes, _ := rec.limits()
	t.Logf("NC auto (cap %d, server %d): %v, processed %d/%d, 429=%d, server peak %d, gate %+v, %d progress samples",
		workers, serverCap, res.Duration, res.Finish.Processed, res.Finish.Total, lim.RateLimited, lim.Peak, st, len(limits))

	if len(res.Finish.Errors) != 0 || res.Finish.Stopped {
		t.Fatalf("job failed: %+v", res.Finish)
	}
	if n := m.Count() - m.FolderCount(); n != files {
		t.Fatalf("uploaded %d/%d", n, files)
	}
	if st.Max != workers || st.Decreases < 1 || st.MinLimit > workers/2 {
		t.Fatalf("the rate limit did not halve the job's concurrency: %+v", st)
	}
	if st.Increases < 1 {
		t.Fatalf("no additive increase after the hold: %+v", st)
	}
	if st.MinLimit < 1 || st.MaxLimit > workers || lim.Peak > workers {
		t.Fatalf("limit left [1,%d]: gate %+v, server peak %d", workers, st, lim.Peak)
	}
	if len(limits) == 0 {
		t.Fatal("nc:progress carries no concurrency fields in auto mode")
	}
	reduced := false
	for i, l := range limits {
		if l < 1 || l > workers || maxes[i] != workers {
			t.Fatalf("progress %d: limit %d / max %d", i, l, maxes[i])
		}
		if l < workers {
			reduced = true
		}
	}
	if !reduced {
		t.Fatalf("progress never showed a reduced limit: %v", limits)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.start) == 0 || rec.start[0]["concurrency_mode"] != "auto" || rec.start[0]["worker_count"] != float64(workers) {
		t.Fatalf("nc:start = %v", rec.start)
	}
}

// fixed (default) mode: no gate; the nc:progress payload has no new keys.
func TestEngine_FixedConcurrency_ProgressUnchanged(t *testing.T) {
	const files, workers = 24, 4
	tree := buildLocalTree(t, t.TempDir(), "src", files, 2, 1)
	tgt, _ := limitedDriveTarget(t, 1000, 0)
	rec := &progressRecorder{}
	var engine *TransferEngine
	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, tgt, "/", ConflictOverwrite, workers, 30*time.Second, func(e *TransferEngine) {
		engine = e
		if e.ConcurrencyMode() != gdrive.ConcurrencyModeFixed {
			t.Errorf("default mode %q, want fixed (§8-D1)", e.ConcurrencyMode())
		}
		rec.install(t, e)
	})
	if len(res.Finish.Errors) != 0 || res.Finish.Processed != int64(files) {
		t.Fatalf("job: %+v", res.Finish)
	}
	if _, _, withKeys := rec.limits(); withKeys != 0 {
		t.Fatalf("%d fixed-mode nc:progress payloads carry concurrency_* keys", withKeys)
	}
	if st := engine.ConcurrencyStats(); st != (gdrive.ConcurrencyGateStats{}) {
		t.Fatalf("fixed mode created a gate: %+v", st)
	}
	b, _ := json.Marshal(TransferProgress{})
	if strings.Contains(string(b), "concurrency") {
		t.Fatalf("zero TransferProgress JSON must not change: %s", b)
	}
}

// Workers waiting at the gate (limit 1 of 8) must leave when the job halts on
// a permanent error: no hang, and at most `limit` doomed attempts.
func TestEngine_AutoConcurrency_HaltReleasesGateWaiters(t *testing.T) {
	const files, workers = 30, 8
	tree := buildLocalTree(t, t.TempDir(), "src", files, 1, 1)
	tgt, m := newMockDriveSource(t, false)
	m.SetLatency(simulation.EndpointUploadCreate, 30*time.Millisecond)
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: testutil.ReasonStorageQuotaExceeded})
	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, tgt, "/", ConflictOverwrite, workers, 15*time.Second, func(e *TransferEngine) {
		e.SetConcurrencyMode("auto")
		e.SetAIMDTuning(gdrive.AIMDTuning{Initial: 1})
	})
	t.Logf("halt with limit 1/%d: %v, uploads attempted %d, finish %+v", workers, res.Duration, m.Calls(simulation.EndpointUploadCreate), res.Finish)
	if res.Finish.HaltCode != gdrive.ClassStorageFull.String() {
		t.Fatalf("halt code %q, want storage_full", res.Finish.HaltCode)
	}
	if n := m.Calls(simulation.EndpointUploadCreate); n != 1 {
		t.Fatalf("%d upload attempts with an auto limit of 1, want exactly 1", n)
	}
}

// Cancelling a job whose workers wait at the gate ends it promptly.
func TestEngine_AutoConcurrency_CancelWhileWaiting(t *testing.T) {
	const files, workers = 20, 8
	tree := buildLocalTree(t, t.TempDir(), "src", files, 1, 1)
	cs := NewCountingSource(NewLocalFileSource())
	cs.SetLatency(CallUpload, 300*time.Millisecond)
	tgtDir := t.TempDir()

	done := make(chan TransferFinishEvent, 1)
	e := NewTransferEngine(nil, func(event string, data interface{}) {
		if event == "nc:finished" {
			if fe, ok := data.(TransferFinishEvent); ok {
				select {
				case done <- fe:
				default:
				}
			}
		}
	})
	e.SetConcurrencyMode("auto")
	e.SetAIMDTuning(gdrive.AIMDTuning{Initial: 1})
	e.StartTransfer(context.Background(), OpCopy, NewLocalFileSource(), []string{tree.Root}, cs.AsFileSource(), tgtDir, ConflictOverwrite, workers, 0)
	deadline := time.Now().Add(5 * time.Second)
	for cs.Count(CallUpload) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if st := e.ConcurrencyStats(); st.Limit != 1 || st.InUse > 1 {
		t.Fatalf("gate %+v, want limit 1 with at most 1 in flight", st)
	}
	start := time.Now()
	e.CancelAllJobs()
	select {
	case fe := <-done:
		if !fe.Stopped {
			t.Fatalf("finish %+v, want stopped", fe)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("job did not end after cancel: workers stuck at the gate")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("cancel took %v", took)
	}
	if n := cs.Count(CallUpload); n > 2 {
		t.Fatalf("%d uploads started with an auto limit of 1", n)
	}
}

// Without an account throttle (plain Drive client), a rate-limited task error
// is the decrease signal.
func TestEngine_AutoConcurrency_NoThrottle_UsesErrorSignal(t *testing.T) {
	const files, workers = 40, 8
	tree := buildLocalTree(t, t.TempDir(), "src", files, 1, 1)
	tgt, m := newMockDriveSource(t, false)
	if throttleFor(tgt) != nil {
		t.Fatal("test setup: plain mock source must not have a throttle")
	}
	m.SetLatency(simulation.EndpointUploadCreate, 15*time.Millisecond)
	m.SetConcurrencyLimit(simulation.ConcurrencyLimit{MaxConcurrent: 2, Endpoints: []simulation.Endpoint{simulation.EndpointUploadCreate}})
	var engine *TransferEngine
	runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, tgt, "/", ConflictOverwrite, workers, 20*time.Second, func(e *TransferEngine) {
		engine = e
		// Shrink the circuit breaker cooldown (one 5 ms tick): this test is
		// about the gate's signal, not the breaker.
		e.SetCircuitBreaker(NewCircuitBreakerWithConfig(CircuitBreakerConfig{BackoffLadder: []int{1}, TickInterval: 5 * time.Millisecond}))
		e.SetConcurrencyMode("auto")
		e.SetAIMDTuning(gdrive.AIMDTuning{IncreaseAfter: 1000, IncreaseHold: time.Hour})
	})
	st := engine.ConcurrencyStats()
	t.Logf("no throttle: 429=%d, gate %+v", m.ConcurrencyLimitStats().RateLimited, st)
	if st.Decreases < 1 || st.Limit >= workers {
		t.Fatalf("rate-limited task errors did not lower the limit: %+v", st)
	}
}
