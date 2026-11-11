package ncommander

// WP1 review follow-ups:
//   - resuming a halted (PENDING) job must not redo the files it already
//     completed (keep_both would create "(1)" copies, overwrite rewrites them);
//   - a single HTTP 401 does not halt a job (two consecutive do);
//   - a source-side delete denial in a move halts with its own message;
//   - PermissionDenied / NotFound during a canary are neutral for the breaker.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation"
	"gdrive_mirror_wails/test/simulation/testutil"
)

// haltedJobFixture builds src/f0..f9 and a target where f0..f4 were already
// transferred by a halted job (queue record PENDING, 5 COMPLETED items).
type haltedJobFixture struct {
	SrcDir, TgtDir string
	Manager        *Manager
	Target         *CountingSource
	Finished       chan TransferFinishEvent
}

func newHaltedJobFixture(t *testing.T, conflict ConflictAction, preContent func(i int) string) haltedJobFixture {
	t.Helper()
	base := t.TempDir()
	src := filepath.Join(base, "src")
	tgt := filepath.Join(base, "tgt")
	for _, d := range []string{src, filepath.Join(tgt, "src")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 10; i++ {
		if err := os.WriteFile(filepath.Join(src, fmt.Sprintf("f%d.txt", i)), []byte(fmt.Sprintf("content-%d", i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 5; i++ {
		if err := os.WriteFile(filepath.Join(tgt, "src", fmt.Sprintf("f%d.txt", i)), []byte(preContent(i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	finished := make(chan TransferFinishEvent, 1)
	m := NewManager(nil, nil, func(event string, data interface{}) {
		if event == "nc:finished" {
			if fe, ok := data.(TransferFinishEvent); ok {
				select {
				case finished <- fe:
				default:
				}
			}
		}
	})
	if err := m.InitQueueDB(filepath.Join(base, "queue.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.GetQueueDB().Close() })
	cs := NewCountingSource(NewLocalFileSource())
	m.remoteSources["counting"] = cs.AsFileSource()

	items, _ := json.Marshal([]QueueItemDetail{{Path: src, Name: "src", IsDir: true}})
	q := m.GetQueueDB()
	if err := q.EnqueueJob(TransferJobRecord{
		ID: "job_halted_1", OpType: string(OpCopy), SrcKind: "local", TgtKind: "counting",
		ItemsJSON: string(items), TargetDir: tgt, ConflictPolicy: string(conflict), Status: "PENDING",
	}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		st, msg := "COMPLETED", ""
		if i >= 5 {
			continue // never attempted before the halt
		}
		_ = q.RecordItem("job_halted_1", filepath.Join(src, fmt.Sprintf("f%d.txt", i)), filepath.Join(tgt, "src"), 9, st, msg)
	}
	return haltedJobFixture{SrcDir: src, TgtDir: tgt, Manager: m, Target: cs, Finished: finished}
}

func (f haltedJobFixture) resume(t *testing.T) TransferFinishEvent {
	t.Helper()
	if err := f.Manager.ResumeUnfinishedJobs(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case fe := <-f.Finished:
		return fe
	case <-time.After(15 * time.Second):
		f.Manager.transferEngine.CancelAllJobs()
		t.Fatal("resumed job did not finish")
	}
	return TransferFinishEvent{}
}

func TestResume_KeepBoth_DoesNotDuplicateCompletedFiles(t *testing.T) {
	f := newHaltedJobFixture(t, ConflictKeepBoth, func(i int) string { return fmt.Sprintf("content-%d", i) })
	fe := f.resume(t)
	entries, err := os.ReadDir(filepath.Join(f.TgtDir, "src"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	t.Logf("target after resume: %v (uploads=%d, errors=%v)", names, f.Target.Count(CallUpload), fe.Errors)
	for _, n := range names {
		if strings.Contains(n, "(") {
			t.Fatalf("duplicate copy %q created for an already-completed file: %v", n, names)
		}
	}
	if len(names) != 10 {
		t.Fatalf("target has %d files, want 10", len(names))
	}
	if got := f.Target.Count(CallUpload); got != 5 {
		t.Fatalf("uploads on resume = %d, want 5 (only the remainder)", got)
	}
}

func TestResume_Overwrite_DoesNotRewriteCompletedFiles(t *testing.T) {
	f := newHaltedJobFixture(t, ConflictOverwrite, func(i int) string { return fmt.Sprintf("OLD-%d", i) })
	f.resume(t)
	if got := f.Target.Count(CallUpload); got != 5 {
		t.Fatalf("uploads on resume = %d, want 5 (completed files must not be rewritten)", got)
	}
	for i := 0; i < 5; i++ {
		b, _ := os.ReadFile(filepath.Join(f.TgtDir, "src", fmt.Sprintf("f%d.txt", i)))
		if string(b) != fmt.Sprintf("OLD-%d", i) {
			t.Fatalf("f%d rewritten: %q", i, b)
		}
	}
	for i := 5; i < 10; i++ {
		b, _ := os.ReadFile(filepath.Join(f.TgtDir, "src", fmt.Sprintf("f%d.txt", i)))
		if string(b) != fmt.Sprintf("content-%d", i) {
			t.Fatalf("f%d not transferred: %q", i, b)
		}
	}
	// A second halt/resume cycle must still know the first five are done:
	// the resumed job records them as COMPLETED under its own id.
	jobs, _ := f.Manager.GetQueueDB().GetUnfinishedJobs()
	if len(jobs) != 0 {
		t.Fatalf("unfinished after successful resume: %v", jobs)
	}
	var n int
	_ = f.Manager.GetQueueDB().db.QueryRow(`SELECT COUNT(*) FROM queue_items WHERE status='COMPLETED' AND job_id <> 'job_halted_1'`).Scan(&n)
	if n != 10 {
		t.Fatalf("resumed job recorded %d COMPLETED items, want 10 (5 carried over + 5 new)", n)
	}
}

func TestEngine_SingleAuth401_DoesNotHalt(t *testing.T) {
	tree := buildLocalTree(t, t.TempDir(), "job", 10, 2, 1)
	g, m := newMockDriveSource(t, true)
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: testutil.ReasonAuthError, Times: 1})

	run := runHaltJob(t, NewLocalFileSource(), []string{tree.Root}, g, "/", 1, 10*time.Second)
	if len(run.Halted) != 0 {
		t.Fatalf("one 401 must not halt the job: %v", run.Halted)
	}
	failed, completed := itemCounts(t, run.QDB, run.JobID)
	if failed != 1 || completed != 9 {
		t.Fatalf("FAILED=%d COMPLETED=%d, want 1/9", failed, completed)
	}
}

func TestEngine_MoveSourceDeleteDenied_HaltsWithSourceMessage(t *testing.T) {
	g, m := newMockDriveSource(t, true)
	folder := m.AddFolder("root", "srcdir")
	for i := 0; i < 8; i++ {
		m.AddFile(&simulation.MockFile{ID: fmt.Sprintf("mv%d", i), Name: fmt.Sprintf("m%d.txt", i), MimeType: "text/plain",
			Parents: []string{folder}, Content: []byte(fmt.Sprintf("move-%d", i))})
	}
	for _, ep := range []simulation.Endpoint{simulation.EndpointFilesDelete, simulation.EndpointFilesUpdate} {
		m.InjectFault(simulation.Fault{Endpoint: ep, Reason: testutil.ReasonInsufficientFilePermissions})
	}
	tgt := t.TempDir()

	qdb, err := NewQueueDB(filepath.Join(t.TempDir(), "q.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer qdb.Close()
	halted := make(chan JobHaltedEvent, 1)
	done := make(chan TransferFinishEvent, 1)
	engine := NewTransferEngine(nil, func(ev string, data interface{}) {
		switch ev {
		case "nc:job_halted":
			halted <- data.(JobHaltedEvent)
		case "nc:finished":
			done <- data.(TransferFinishEvent)
		}
	})
	engine.SetQueueDB(qdb)
	engine.StartTransfer(context.Background(), OpMove, g, []string{"/srcdir"}, NewLocalFileSource(), tgt, ConflictOverwrite, 1, 0)
	var fe TransferFinishEvent
	select {
	case fe = <-done:
	case <-time.After(15 * time.Second):
		engine.CancelAllJobs()
		t.Fatal("move did not finish")
	}
	var he JobHaltedEvent
	select {
	case he = <-halted:
	default:
		t.Fatalf("no halt event; finish=%+v", fe)
	}
	t.Logf("halt: %+v", he)
	if he.Code != "permission_denied_source" || he.MessageKey != "nc_halt_permission_source" || fe.HaltCode != "permission_denied_source" {
		t.Fatalf("source delete denial: code=%s key=%s finish=%s, want permission_denied_source / nc_halt_permission_source", he.Code, he.MessageKey, fe.HaltCode)
	}
	// The files that were tried were copied to the target and kept in the source.
	entries, _ := os.ReadDir(filepath.Join(tgt, "srcdir"))
	if len(entries) < 5 {
		t.Fatalf("target has %d files, want the attempted copies (>=5)", len(entries))
	}
	if len(m.Children(folder)) != 8 {
		t.Fatalf("source must keep all files, has %d", len(m.Children(folder)))
	}
}

func TestCircuitBreaker_CanaryPermissionOrNotFoundIsNeutral(t *testing.T) {
	for _, reason := range []string{testutil.ReasonInsufficientFilePermissions, testutil.ReasonNotFound} {
		cb := newTestBreaker(t)
		cb.OnTransferError(googleErr(testutil.ReasonUserRateLimitExceeded))
		cb.ResumeCircuitBreaker() // HALF_OPEN
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		if err := cb.BeforeTransfer(ctx); err != nil { // claim the canary
			t.Fatal(err)
		}
		cancel()
		stepBefore := cb.backoffStep
		cb.OnTransferError(googleErr(reason))
		if cb.State() != CircuitHalfOpen {
			t.Fatalf("%s during canary: state %s, want HALF_OPEN (neutral)", reason, cb.State())
		}
		if cb.backoffStep != stepBefore {
			t.Fatalf("%s during canary changed backoff step %d -> %d", reason, stepBefore, cb.backoffStep)
		}
		// The canary slot passes to the next task.
		ctx2, cancel2 := context.WithTimeout(context.Background(), 300*time.Millisecond)
		err := cb.BeforeTransfer(ctx2)
		cancel2()
		if err != nil {
			t.Fatalf("%s: next task could not take the canary slot: %v", reason, err)
		}
	}
	// StorageFull still closes the breaker (existing behaviour).
	cb := newTestBreaker(t)
	cb.OnTransferError(googleErr(testutil.ReasonUserRateLimitExceeded))
	cb.ResumeCircuitBreaker()
	cb.OnTransferError(googleErr(testutil.ReasonStorageQuotaExceeded))
	if cb.State() != CircuitClosed {
		t.Fatalf("StorageFull during canary: %s, want CLOSED", cb.State())
	}
}
