package ncommander

// WP2 (plan §4): the circuit breaker is per account / source. A rate limit on
// Google account A must not pause account B or Google-free transfers; the
// shared Retry-After stops every engine and worker of the SAME account.

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/test/simulation"
	"gdrive_mirror_wails/test/simulation/testutil"
)

type cbRecorder struct {
	mu       sync.Mutex
	events   []map[string]interface{}
	finished chan map[string]interface{}
}

func newCBRecorder() *cbRecorder {
	return &cbRecorder{finished: make(chan map[string]interface{}, 4)}
}

func (r *cbRecorder) emitter(t *testing.T) func(string, interface{}) {
	return func(event string, data interface{}) {
		switch event {
		case "nc:circuit_breaker":
			v := jsonView(t, data)
			r.mu.Lock()
			r.events = append(r.events, v)
			r.mu.Unlock()
		case "nc:finished":
			select {
			case r.finished <- jsonView(t, data):
			default:
			}
		}
	}
}

func (r *cbRecorder) openedFor() map[string]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]int{}
	for _, ev := range r.events {
		if ev["state"] == CircuitOpen.String() {
			acc, _ := ev["account"].(string)
			out[acc]++
		}
	}
	return out
}

// rateLimitedDrive returns a Drive source (account accID, no transport
// retries) whose every request is answered 429 rateLimitExceeded.
func rateLimitedDrive(t *testing.T, accID string) (*GDriveFileSource, *simulation.MockDriveServer) {
	g, m := newMockDriveSource(t, false)
	g.SetAccountInfo(accID, accID+"@example.com")
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointAny, Reason: testutil.ReasonRateLimitExceeded429})
	return g, m
}

// Job 1 (local -> A) trips A's breaker (15 s cooldown). Job 2 (queued right
// behind it) does not touch A and must run at once.
func runAfterRateLimitedJob(t *testing.T, second func(e *TransferEngine)) (map[string]interface{}, time.Duration, *cbRecorder, *TransferEngine) {
	t.Helper()
	gA, _ := rateLimitedDrive(t, "acc_A")
	rec := newCBRecorder()
	engine := NewTransferEngine(nil, rec.emitter(t))
	t.Cleanup(engine.CancelAllJobs)

	tree1 := buildLocalTree(t, t.TempDir(), "jobA", 1, 1, 1)
	start := time.Now()
	engine.StartTransfer(context.Background(), OpCopy, NewLocalFileSource(), []string{tree1.Root}, gA, "/", ConflictOverwrite, 2, 0)
	second(engine)

	select {
	case fin := <-rec.finished:
		return fin, time.Since(start), rec, engine
	case <-time.After(8 * time.Second):
		t.Fatalf("second job did not finish within 8 s: A's rate limit (breaker opened for %v) paused a job that does not touch A",
			rec.openedFor())
	}
	return nil, 0, nil, nil
}

func TestEngine_RateLimitOnAccountA_DoesNotPauseAccountB(t *testing.T) {
	gB, mB := newMockDriveSource(t, false)
	gB.SetAccountInfo("acc_B", "acc_B@example.com")
	tree2 := buildLocalTree(t, t.TempDir(), "jobB", 3, 1, 1)

	fin, took, rec, _ := runAfterRateLimitedJob(t, func(e *TransferEngine) {
		e.StartTransfer(context.Background(), OpCopy, NewLocalFileSource(), []string{tree2.Root}, gB, "/", ConflictOverwrite, 2, 0)
	})
	uploaded := mB.Count() - mB.FolderCount()
	opened := rec.openedFor()
	t.Logf("A rate limited -> B job finished in %v, B files %d/3, breaker OPEN events by account %v, finish %v", took, uploaded, opened, fin)
	if uploaded != 3 {
		t.Fatalf("B uploaded %d/3 files", uploaded)
	}
	if opened["acc_A"] == 0 {
		t.Fatalf("A's breaker never opened (events by account %v)", opened)
	}
	if opened["acc_B"] != 0 {
		t.Fatalf("B's breaker opened %d times", opened["acc_B"])
	}
}

func TestEngine_RateLimitOnDrive_DoesNotPauseLocalToLocal(t *testing.T) {
	tree2 := buildLocalTree(t, t.TempDir(), "jobL", 3, 1, 1)
	dst := t.TempDir()
	fin, took, rec, _ := runAfterRateLimitedJob(t, func(e *TransferEngine) {
		e.StartTransfer(context.Background(), OpCopy, NewLocalFileSource(), []string{tree2.Root}, NewLocalFileSource(), dst, ConflictOverwrite, 2, 0)
	})
	copied := 0
	_ = filepath.Walk(dst, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			copied++
		}
		return nil
	})
	t.Logf("Drive rate limited -> local->local job finished in %v, copied %d/3, OPEN by account %v, finish %v", took, copied, rec.openedFor(), fin)
	if copied != 3 {
		t.Fatalf("local->local copied %d/3 files", copied)
	}
}

// One 429 + Retry-After: 1 on account X. NCommander (8 workers) and the
// upload tab (4 workers) both write to X at the same time: inside the pause
// window X receives NO request from either engine, and nothing fails.
func TestEngine_SharedRetryAfter_AcrossEnginesAndWorkers(t *testing.T) {
	g, m := newMockDriveSource(t, true) // production BackoffTransport + account throttle
	m.SetLatency(simulation.EndpointUploadCreate, 25*time.Millisecond)
	const skip = 10
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: testutil.ReasonRateLimitExceeded429,
		RetryAfter: "1", Skip: skip, Times: 1})

	treeNC := buildLocalTree(t, t.TempDir(), "nc", 240, 4, 1)
	upTree := buildLocalTree(t, t.TempDir(), "up", 80, 1, 1)

	rec := newCBRecorder()
	engine := NewTransferEngine(nil, rec.emitter(t))
	t.Cleanup(engine.CancelAllJobs)
	upDone := make(chan map[string]interface{}, 1)
	ue := gdrive.NewUploadEngine(g.Service(), nil, func(ev string, data interface{}) {
		if ev == "upload:finished" {
			upDone <- jsonView(t, data)
		}
	})

	start := time.Now()
	engine.StartTransfer(context.Background(), OpCopy, NewLocalFileSource(), []string{treeNC.Root}, g, "/", ConflictOverwrite, 8, 0)
	ue.StartUpload(context.Background(), []string{upTree.Root}, "root", nil, "always_overwrite", 4, 0)

	var ncFin, upFin map[string]interface{}
	deadline := time.After(40 * time.Second)
	for ncFin == nil || upFin == nil {
		select {
		case ncFin = <-rec.finished:
		case upFin = <-upDone:
		case <-deadline:
			ue.Stop()
			t.Fatal("engines did not finish")
		}
	}
	took := time.Since(start)

	var uploads []time.Time
	reqs := m.Requests()
	for _, r := range reqs {
		if r.Endpoint == simulation.EndpointUploadCreate {
			uploads = append(uploads, r.At)
		}
	}
	sort.Slice(uploads, func(i, j int) bool { return uploads[i].Before(uploads[j]) })
	if len(uploads) <= skip {
		t.Fatalf("only %d uploads", len(uploads))
	}
	rl := uploads[skip] // the request answered 429 + Retry-After: 1
	inWindow := 0
	for _, r := range reqs {
		if r.At.After(rl.Add(100*time.Millisecond)) && r.At.Before(rl.Add(950*time.Millisecond)) {
			inWindow++
		}
	}
	files := m.Count() - m.FolderCount()
	t.Logf("NC 8 workers + upload tab 4 workers, one 429 Retry-After 1s: requests in window=%d, total requests=%d, files=%d/%d, took %v, NC errors=%v, upload=%v",
		inWindow, len(reqs), files, 240+80, took, ncFin["errors"], upFin)
	if inWindow != 0 {
		t.Fatalf("%d requests reached account X inside its Retry-After window, want 0", inWindow)
	}
	if files != 320 {
		t.Fatalf("files on Drive %d, want 320 (nothing may fail)", files)
	}
	if errs, _ := ncFin["errors"].([]interface{}); len(errs) != 0 {
		t.Fatalf("NCommander errors: %v", errs)
	}
	if opened := rec.openedFor(); len(opened) != 0 {
		t.Fatalf("breaker opened %v: a retried Retry-After must not trip the breaker", opened)
	}
}
