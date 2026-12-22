package ncommander

// WP1 (docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md §4): a permanent
// error class (Drive full, daily limit, revoked auth, repeated permission
// denial) stops the job at once: no new task starts, tasks that never ran stay
// unrecorded/PENDING (the job record itself stays PENDING so it can be
// resumed), only tasks that were really attempted are FAILED, and the UI gets
// an "nc:job_halted" event with a reason code and a message key.

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation"
	"gdrive_mirror_wails/test/simulation/testutil"
)

type haltRun struct {
	JobID    string
	Halted   []map[string]interface{} // nc:job_halted payloads (JSON view)
	Finish   map[string]interface{}   // nc:finished payload (JSON view)
	Duration time.Duration
	Engine   *TransferEngine
	QDB      *QueueDB
}

func jsonView(t testing.TB, v interface{}) map[string]interface{} {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal %T: %v", v, err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal %T: %v", v, err)
	}
	return m
}

// runHaltJob copies items to tgt:targetDir with a queue DB attached and
// waits for nc:finished (fails the test after timeout).
func runHaltJob(t *testing.T, src FileSource, items []string, tgt FileSource, targetDir string, workers int, timeout time.Duration) haltRun {
	t.Helper()
	qdb, err := NewQueueDB(filepath.Join(t.TempDir(), "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = qdb.Close() })

	var mu sync.Mutex
	run := haltRun{QDB: qdb}
	done := make(chan map[string]interface{}, 1)
	engine := NewTransferEngine(nil, func(event string, data interface{}) {
		switch event {
		case "nc:start":
			if m, ok := data.(map[string]interface{}); ok {
				mu.Lock()
				if id, _ := m["job_id"].(string); id != "" && run.JobID == "" {
					run.JobID = id
				}
				mu.Unlock()
			}
		case "nc:job_halted":
			v := jsonView(t, data)
			mu.Lock()
			run.Halted = append(run.Halted, v)
			mu.Unlock()
		case "nc:finished":
			select {
			case done <- jsonView(t, data):
			default:
			}
		}
	})
	engine.SetQueueDB(qdb)
	run.Engine = engine
	t.Cleanup(func() {
		if cb := engine.GetCircuitBreaker(); cb != nil {
			cb.Close()
		}
	})

	start := time.Now()
	engine.StartTransfer(context.Background(), OpCopy, src, items, tgt, targetDir, ConflictOverwrite, workers, 0)
	select {
	case fin := <-done:
		run.Duration = time.Since(start)
		run.Finish = fin
	case <-time.After(timeout):
		state := engine.GetCircuitBreaker().State()
		engine.CancelAllJobs()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
		t.Fatalf("job did not finish within %v (breaker %s): permanent error must halt the job, not park it",
			timeout, state)
	}
	mu.Lock()
	defer mu.Unlock()
	out := run
	out.Halted = append([]map[string]interface{}(nil), run.Halted...)
	return out
}

func itemCounts(t *testing.T, qdb *QueueDB, jobID string) (failed, completed int) {
	t.Helper()
	rows, err := qdb.db.Query(`SELECT status, COUNT(*) FROM queue_items WHERE job_id = ? GROUP BY status`, jobID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			t.Fatal(err)
		}
		switch st {
		case "FAILED":
			failed = n
		case "COMPLETED":
			completed = n
		case queueItemStatusClaimed, queueItemStatusLineage: // a written target's record, not an item
		default:
			t.Errorf("unexpected item status %q x%d", st, n)
		}
	}
	return failed, completed
}

func uploadAttempts(m *simulation.MockDriveServer) int64 {
	return m.Calls(simulation.EndpointUploadCreate, simulation.EndpointResumableInit)
}

func assertHalt(t *testing.T, run haltRun, code, key string) map[string]interface{} {
	t.Helper()
	if len(run.Halted) != 1 {
		t.Fatalf("nc:job_halted events = %d, want exactly 1", len(run.Halted))
	}
	h := run.Halted[0]
	if h["code"] != code || h["message_key"] != key {
		t.Fatalf("nc:job_halted code=%v key=%v, want %s / %s (payload %v)", h["code"], h["message_key"], code, key, h)
	}
	if h["job_id"] != run.JobID {
		t.Fatalf("nc:job_halted job_id=%v, want %s", h["job_id"], run.JobID)
	}
	if run.Finish["stopped"] == true {
		t.Fatalf("halted job must not be reported as user-stopped: %v", run.Finish)
	}
	if run.Finish["halt_code"] != code {
		t.Fatalf("nc:finished halt_code=%v, want %s", run.Finish["halt_code"], code)
	}
	rec, err := run.QDB.GetJob(run.JobID)
	if err != nil || rec == nil {
		t.Fatalf("job record: %v", err)
	}
	// WP4 (§8-D2): Drive full / daily limit pause the job (PAUSED_QUOTA);
	// the other permanent classes keep it PENDING (WP1). Both are resumable.
	want := "PENDING"
	if code == "storage_full" || code == "daily_limit" {
		want = JobStatusPausedQuota
	}
	if rec.Status != want {
		t.Fatalf("halted job status = %s, want %s (remainder resumable)", rec.Status, want)
	}
	return h
}

func TestEngine_StorageFull_HaltsJobWithPendingRemainder(t *testing.T) {
	const (
		nFiles  = 50
		workers = 4
	)
	tree := buildLocalTree(t, t.TempDir(), "job", nFiles, 5, 1)
	g, m := newMockDriveSource(t, true) // production BackoffTransport in between
	// Every upload -> 403 storageQuotaExceeded. Injected as a fault (WP4):
	// with SetStorageQuota the about.get space guard would stop the job
	// before any upload, and this test covers the Drive's own 403.
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: testutil.ReasonStorageQuotaExceeded})

	run := runHaltJob(t, NewLocalFileSource(), []string{tree.Root}, g, "/", workers, 10*time.Second)
	attempts := uploadAttempts(m)
	failed, completed := itemCounts(t, run.QDB, run.JobID)
	t.Logf("Drive full: halted in %v, upload attempts=%d, FAILED items=%d, COMPLETED=%d, processed=%v/%v, breaker=%s",
		run.Duration, attempts, failed, completed, run.Finish["processed"], nFiles, run.Engine.GetCircuitBreaker().State())

	h := assertHalt(t, run, "storage_full", "nc_halt_storage_full")
	if attempts < 1 || attempts > workers {
		t.Fatalf("upload attempts = %d, want 1..%d (only tasks already in flight)", attempts, workers)
	}
	if int64(failed) != attempts || completed != 0 {
		t.Fatalf("FAILED=%d COMPLETED=%d, want FAILED == attempts (%d), COMPLETED 0", failed, completed, attempts)
	}
	if n, _ := h["failed"].(float64); n < 1 {
		t.Fatalf("halt event must report the first failed file(s): %v", h)
	}
	if run.Engine.GetCircuitBreaker().State() != CircuitClosed {
		t.Fatalf("breaker %s, want CLOSED (Drive full is not a rate limit)", run.Engine.GetCircuitBreaker().State())
	}
	if run.Duration > 5*time.Second {
		t.Fatalf("halt took %v; must stop well before one breaker cycle (15 s)", run.Duration)
	}
	// Retry-failed flow still sees exactly the attempted files.
	items, err := run.QDB.GetFailedItems(run.JobID)
	if err != nil || int64(len(items)) != attempts {
		t.Fatalf("GetFailedItems = %d (%v), want %d", len(items), err, attempts)
	}
	unfinished, _ := run.QDB.GetUnfinishedJobs()
	if len(unfinished) != 1 || unfinished[0].ID != run.JobID {
		t.Fatalf("unfinished jobs = %v, want the halted job (resumable)", unfinished)
	}
}

func TestEngine_DailyLimit_HaltsJob(t *testing.T) {
	const workers = 3
	tree := buildLocalTree(t, t.TempDir(), "job", 30, 3, 1)
	g, m := newMockDriveSource(t, true)
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: testutil.ReasonDailyLimitExceeded})

	run := runHaltJob(t, NewLocalFileSource(), []string{tree.Root}, g, "/", workers, 10*time.Second)
	attempts := uploadAttempts(m)
	t.Logf("daily limit: halted in %v, upload requests=%d", run.Duration, attempts)
	assertHalt(t, run, "daily_limit", "nc_halt_daily_limit")
	// One request per in-flight task: the transport must not retry it either.
	if attempts < 1 || attempts > workers {
		t.Fatalf("upload requests = %d, want 1..%d", attempts, workers)
	}
}

func TestEngine_AuthInvalid_HaltsJob(t *testing.T) {
	const workers = 2
	tree := buildLocalTree(t, t.TempDir(), "job", 20, 2, 1)
	g, m := newMockDriveSource(t, true)
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: testutil.ReasonAuthError})

	run := runHaltJob(t, NewLocalFileSource(), []string{tree.Root}, g, "/", workers, 10*time.Second)
	assertHalt(t, run, "auth_invalid", "nc_halt_auth")
	// A plain 401 halts on the 2nd consecutive observation (review follow-up),
	// plus at most workers-1 attempts already in flight.
	if a := uploadAttempts(m); a < 2 || a > 2+workers-1 {
		t.Fatalf("upload requests = %d, want within [2, %d]", a, 2+workers-1)
	}
}

func TestEngine_PermissionDenied_SingleFileDoesNotHalt(t *testing.T) {
	tree := buildLocalTree(t, t.TempDir(), "job", 12, 2, 1)
	g, m := newMockDriveSource(t, true)
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: testutil.ReasonInsufficientFilePermissions, Times: 1})

	run := runHaltJob(t, NewLocalFileSource(), []string{tree.Root}, g, "/", 2, 10*time.Second)
	if len(run.Halted) != 0 {
		t.Fatalf("one forbidden file must not halt the job: %v", run.Halted)
	}
	failed, completed := itemCounts(t, run.QDB, run.JobID)
	if failed != 1 || completed != 11 {
		t.Fatalf("FAILED=%d COMPLETED=%d, want 1 / 11", failed, completed)
	}
	if rec, _ := run.QDB.GetJob(run.JobID); rec == nil || rec.Status != "FAILED" {
		t.Fatalf("job status = %v, want FAILED (normal per-file failure)", rec)
	}
}

func TestEngine_PermissionDenied_RepeatedHalts(t *testing.T) {
	const workers = 2
	tree := buildLocalTree(t, t.TempDir(), "job", 40, 2, 1)
	g, m := newMockDriveSource(t, true)
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: testutil.ReasonInsufficientFilePermissions})

	run := runHaltJob(t, NewLocalFileSource(), []string{tree.Root}, g, "/", workers, 10*time.Second)
	assertHalt(t, run, "permission_denied", "nc_halt_permission")
	attempts := uploadAttempts(m)
	t.Logf("permission denied on every file: halted after %d attempts", attempts)
	// Threshold of consecutive denials plus at most workers-1 already in flight.
	if attempts < 2 || attempts > 5+workers-1 {
		t.Fatalf("upload attempts = %d, want within [2, %d]", attempts, 5+workers-1)
	}
}

// WP9 hand-over: the engine passes the job's worker count to Drive sources so
// the upload chunk memory budget is split across the real concurrency.
func TestEngine_SetsUploadConcurrencyHintOnDriveSources(t *testing.T) {
	tree := buildLocalTree(t, t.TempDir(), "job", 3, 1, 1)
	g, _ := newMockDriveSource(t, false)
	if got := g.uploadConcurrency(); got != defaultUploadConcurrency {
		t.Fatalf("precondition: hint %d", got)
	}
	run := runHaltJob(t, NewLocalFileSource(), []string{tree.Root}, g, "/", 12, 10*time.Second)
	if errs, _ := run.Finish["errors"].([]interface{}); len(errs) > 0 {
		t.Fatalf("job errors: %v", errs)
	}
	if got := g.uploadConcurrency(); got != 12 {
		t.Fatalf("Drive target upload concurrency hint = %d, want 12 (job worker count)", got)
	}

	// Drive -> Drive: both sides get the hint.
	src, sm := newMockDriveSource(t, false)
	sm.AddFile(&simulation.MockFile{ID: "f1", Name: "a.txt", MimeType: "text/plain", Parents: []string{"root"}, Content: []byte("abc")})
	dst, _ := newMockDriveSource(t, false)
	_ = runHaltJob(t, src, []string{"/a.txt"}, dst, "/", 7, 10*time.Second)
	if src.uploadConcurrency() != 7 || dst.uploadConcurrency() != 7 {
		t.Fatalf("hints src=%d dst=%d, want 7/7", src.uploadConcurrency(), dst.uploadConcurrency())
	}
}
