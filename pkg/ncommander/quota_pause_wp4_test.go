package ncommander

// WP4 (docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md §4, decision §8-D2):
//   - a job halted by Google's daily limit or by the daily soft limit is
//     PAUSED_QUOTA with a resume_after time; Drive full is PAUSED_QUOTA
//     without a time (manual resume after freeing space);
//   - the in-job free space guard stops a Drive job BEFORE the Drive is full
//     (no failed file);
//   - the per-account daily counter is fed by bytes really written to Drive;
//   - resuming a job keeps its worker count, speed limit and conflict policy;
//   - a paused job is only resumed with the user's consent: not-yet-due jobs
//     are left alone at startup, due jobs are reported once.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/test/simulation"
	"gdrive_mirror_wails/test/simulation/testutil"
)

const wp4FileSize = int64(len("content-00000")) // buildLocalTree payload size

func TestEngine_DailyLimit_PausesJobWithResumeAfter(t *testing.T) {
	tree := buildLocalTree(t, t.TempDir(), "job", 20, 2, 1)
	g, m := newMockDriveSource(t, true)
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: testutil.ReasonDailyLimitExceeded})

	before := time.Now()
	run := runHaltJob(t, NewLocalFileSource(), []string{tree.Root}, g, "/", 2, 10*time.Second)
	h := assertHalt(t, run, "daily_limit", "nc_halt_daily_limit")

	rec, _ := run.QDB.GetJob(run.JobID)
	if rec.PauseReason != "daily_limit" || rec.ResumeAfter == nil {
		t.Fatalf("paused job must carry reason and resume time: %+v", rec)
	}
	lo, hi := before.Add(gdrive.DailyLimitRetryDelay-time.Minute), time.Now().Add(gdrive.DailyLimitRetryDelay+time.Minute)
	if rec.ResumeAfter.Before(lo) || rec.ResumeAfter.After(hi) {
		t.Fatalf("resume_after = %v, want ~now+%v", rec.ResumeAfter, gdrive.DailyLimitRetryDelay)
	}
	if h["paused"] != true || h["resume_after"] == nil || h["resume_after"] == "" {
		t.Fatalf("nc:job_halted must say paused + resume_after: %v", h)
	}
	if run.Finish["halt_resume_after"] != h["resume_after"] {
		t.Fatalf("nc:finished halt_resume_after = %v, want %v", run.Finish["halt_resume_after"], h["resume_after"])
	}
}

func TestEngine_SpaceGuard_StopsBeforeDriveFull(t *testing.T) {
	const (
		nFiles  = 30
		fitting = 10
		workers = 3
	)
	tree := buildLocalTree(t, t.TempDir(), "job", nFiles, 3, 1)
	g, m := newMockDriveSource(t, true)
	// Room for exactly 10 files; the mock enforces it with a real 403.
	m.SetStorageQuota(1000+fitting*wp4FileSize, 1000, true)

	run := runHaltJob(t, NewLocalFileSource(), []string{tree.Root}, g, "/", workers, 15*time.Second)
	h := assertHalt(t, run, "storage_full", "nc_halt_storage_full")
	failed, completed := itemCounts(t, run.QDB, run.JobID)
	t.Logf("space guard: completed=%d failed=%d about.get=%d usage=%d", completed, failed, m.Calls(simulation.EndpointAbout), m.StorageUsage())
	if failed != 0 {
		t.Fatalf("FAILED items = %d: the guard must stop BEFORE the Drive rejects an upload", failed)
	}
	if completed != fitting {
		t.Fatalf("COMPLETED = %d, want %d (every file that fits)", completed, fitting)
	}
	if n, _ := h["failed"].(float64); n != 0 {
		t.Fatalf("halt event failed = %v, want 0", h["failed"])
	}
	if m.Calls(simulation.EndpointAbout) < 1 {
		t.Fatal("the guard must read about.storageQuota")
	}
	rec, _ := run.QDB.GetJob(run.JobID)
	if rec.Status != JobStatusPausedQuota || rec.PauseReason != "storage_full" || rec.ResumeAfter != nil {
		t.Fatalf("Drive full: PAUSED_QUOTA without an automatic resume time, got %+v", rec)
	}
	if h["paused"] != true || h["resume_after"] != nil {
		t.Fatalf("Drive full event: paused without resume_after, got %v", h)
	}
}

func TestEngine_UnlimitedStorage_NoGuardBlock(t *testing.T) {
	tree := buildLocalTree(t, t.TempDir(), "job", 12, 2, 1)
	g, m := newMockDriveSource(t, false)
	m.SetStorageQuota(0, 1<<50, false) // no limit reported (unlimited plan)
	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, g, "/", ConflictOverwrite, 3, 15*time.Second, nil)
	if len(res.Finish.Errors) != 0 || res.Finish.HaltCode != "" {
		t.Fatalf("unlimited storage must not halt: %+v", res.Finish)
	}
}

func TestEngine_DailySoftLimit_PausesBeforeExceeding(t *testing.T) {
	const (
		nFiles  = 30
		allowed = 10
		workers = 3
	)
	clk := testutil.NewFakeClock(time.Time{})
	tr := gdrive.NewDailyUploadTracker(nil, clk.Now)
	tr.SetSoftLimitBytes(allowed * wp4FileSize)
	tree := buildLocalTree(t, t.TempDir(), "job", nFiles, 3, 1)
	g, m := newMockDriveSource(t, true)
	g.SetAccountInfo("acc_mock", "mock@example.com")

	qdb, err := NewQueueDB(filepath.Join(t.TempDir(), "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer qdb.Close()
	var mu sync.Mutex
	var halted []map[string]interface{}
	var jobID string
	done := make(chan TransferFinishEvent, 1)
	engine := NewTransferEngine(nil, func(event string, data interface{}) {
		switch event {
		case "nc:start":
			mu.Lock()
			jobID, _ = data.(map[string]interface{})["job_id"].(string)
			mu.Unlock()
		case "nc:job_halted":
			mu.Lock()
			halted = append(halted, jsonView(t, data))
			mu.Unlock()
		case "nc:finished":
			done <- data.(TransferFinishEvent)
		}
	})
	engine.SetQueueDB(qdb)
	engine.SetDailyUploadTracker(tr)
	engine.now = clk.Now
	engine.StartTransfer(context.Background(), OpCopy, NewLocalFileSource(), []string{tree.Root}, g, "/", ConflictOverwrite, workers, 0)
	var fin TransferFinishEvent
	select {
	case fin = <-done:
	case <-time.After(15 * time.Second):
		engine.CancelAllJobs()
		t.Fatal("job did not finish")
	}
	mu.Lock()
	defer mu.Unlock()
	uploads := uploadAttempts(m)
	t.Logf("soft limit: uploads=%d used=%d halted=%v", uploads, tr.Used("acc_mock"), halted)
	if len(halted) != 1 || halted[0]["code"] != "daily_limit" || halted[0]["reason"] != gdrive.ReasonDailySoftLimit {
		t.Fatalf("want one daily_limit halt by the soft limit, got %v", halted)
	}
	if uploads != allowed {
		t.Fatalf("uploads = %d, want exactly %d (never past the soft limit)", uploads, allowed)
	}
	if got := tr.Used("acc_mock"); got != allowed*wp4FileSize {
		t.Fatalf("counter = %d, want %d", got, allowed*wp4FileSize)
	}
	failed, completed := itemCounts(t, qdb, jobID)
	if failed != 0 || completed != allowed {
		t.Fatalf("FAILED=%d COMPLETED=%d, want 0 / %d", failed, completed, allowed)
	}
	rec, _ := qdb.GetJob(jobID)
	want := clk.Now().Truncate(gdrive.UsageBucketSize).Add(gdrive.UsageBucketSize + gdrive.UsageWindow)
	if rec.Status != JobStatusPausedQuota || rec.ResumeAfter == nil || !rec.ResumeAfter.Equal(want) {
		t.Fatalf("paused record = %+v, want resume_after %v", rec, want)
	}
	if fin.HaltCode != "daily_limit" || fin.Stopped {
		t.Fatalf("finish = %+v", fin)
	}
}

func TestEngine_DailyCounter_CountsOnlyWrittenBytes(t *testing.T) {
	clk := testutil.NewFakeClock(time.Time{})
	tr := gdrive.NewDailyUploadTracker(nil, clk.Now)
	tree := buildLocalTree(t, t.TempDir(), "job", 8, 2, 1)
	g, _ := newMockDriveSource(t, false)
	g.SetAccountInfo("acc_c", "c@example.com")
	configure := func(e *TransferEngine) { e.SetDailyUploadTracker(tr); e.now = clk.Now }

	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, g, "/", ConflictSmartSkip, 2, 15*time.Second, configure)
	if len(res.Finish.Errors) != 0 {
		t.Fatal(res.Finish.Errors)
	}
	if got := tr.Used("acc_c"); got != int64(tree.Files)*wp4FileSize {
		t.Fatalf("counter after upload = %d, want %d", got, int64(tree.Files)*wp4FileSize)
	}
	// Second run: every file is skipped (smart skip): nothing is written.
	res = runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, g, "/", ConflictSmartSkip, 2, 15*time.Second, configure)
	if got := tr.Used("acc_c"); got != int64(tree.Files)*wp4FileSize {
		t.Fatalf("skipped files were counted: %d", got)
	}
	// Download (Drive -> local) never counts.
	local := t.TempDir()
	runEngineCopy(t, OpCopy, g, []string{"/job"}, NewLocalFileSource(), local, ConflictOverwrite, 2, 15*time.Second, configure)
	if got := tr.Used("acc_c"); got != int64(tree.Files)*wp4FileSize {
		t.Fatalf("download was counted: %d", got)
	}
}

// --------------------------------------------------------------------------
// Resume: original settings, consent, due time
// --------------------------------------------------------------------------

type resumeFixture struct {
	Manager  *Manager
	Starts   chan map[string]interface{}
	Finished chan TransferFinishEvent
	Src, Tgt string
	clk      *testutil.FakeClock
}

func newResumeFixture(t *testing.T) *resumeFixture {
	t.Helper()
	base := t.TempDir()
	f := &resumeFixture{
		Starts:   make(chan map[string]interface{}, 8),
		Finished: make(chan TransferFinishEvent, 8),
		Src:      filepath.Join(base, "src"),
		Tgt:      filepath.Join(base, "tgt"),
		clk:      testutil.NewFakeClock(time.Time{}),
	}
	for _, d := range []string{f.Src, f.Tgt} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		_ = os.WriteFile(filepath.Join(f.Src, fmt.Sprintf("f%d.txt", i)), []byte("x"), 0o644)
	}
	f.Manager = NewManager(nil, nil, func(event string, data interface{}) {
		switch event {
		case "nc:start":
			f.Starts <- data.(map[string]interface{})
		case "nc:finished":
			f.Finished <- data.(TransferFinishEvent)
		}
	})
	f.Manager.now = f.clk.Now
	if err := f.Manager.InitQueueDB(filepath.Join(base, "queue.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Manager.GetQueueDB().Close() })
	return f
}

func (f *resumeFixture) addPaused(t *testing.T, id string, resumeAfter time.Time, reason string) {
	t.Helper()
	items, _ := json.Marshal([]QueueItemDetail{{Path: f.Src, Name: "src", IsDir: true}})
	q := f.Manager.GetQueueDB()
	if err := q.EnqueueJob(TransferJobRecord{
		ID: id, OpType: string(OpCopy), SrcKind: "local", TgtKind: "local", ItemsJSON: string(items),
		TargetDir: f.Tgt, ConflictPolicy: string(ConflictKeepBoth), WorkerCount: 7, MaxSpeedMBps: 3,
	}); err != nil {
		t.Fatal(err)
	}
	if err := q.UpdateJobPause(id, reason, resumeAfter); err != nil {
		t.Fatal(err)
	}
}

func (f *resumeFixture) waitRun(t *testing.T) (map[string]interface{}, TransferFinishEvent) {
	t.Helper()
	var start map[string]interface{}
	select {
	case start = <-f.Starts:
	case <-time.After(10 * time.Second):
		t.Fatal("resumed job did not start")
	}
	select {
	case fin := <-f.Finished:
		return start, fin
	case <-time.After(15 * time.Second):
		f.Manager.CancelAllJobs()
		t.Fatal("resumed job did not finish")
	}
	return nil, TransferFinishEvent{}
}

func TestResume_PreservesWorkerCountSpeedAndConflict(t *testing.T) {
	f := newResumeFixture(t)
	f.addPaused(t, "paused_due", f.clk.Now().Add(-time.Minute), "daily_limit")

	if err := f.Manager.ResumeUnfinishedJobs(context.Background()); err != nil {
		t.Fatal(err)
	}
	start, fin := f.waitRun(t)
	if wc, _ := start["worker_count"].(int); wc != 7 {
		t.Fatalf("resumed job ran with %v workers, want the original 7", start["worker_count"])
	}
	if bps := f.Manager.transferEngine.RateLimiter.GetBytesPerSec(); bps != 3*1024*1024 {
		t.Fatalf("resumed job speed limit = %d B/s, want the original 3 MB/s", bps)
	}
	if len(fin.Errors) != 0 {
		t.Fatalf("errors: %v", fin.Errors)
	}
	newID, _ := start["job_id"].(string)
	rec, _ := f.Manager.GetQueueDB().GetJob(newID)
	if rec == nil || rec.WorkerCount != 7 || rec.MaxSpeedMBps != 3 || rec.ConflictPolicy != string(ConflictKeepBoth) {
		t.Fatalf("new record must keep the settings for a further resume: %+v", rec)
	}
	if old, _ := f.Manager.GetQueueDB().GetJob("paused_due"); old != nil {
		t.Fatalf("the old paused record must be replaced: %+v", old)
	}
}

func TestResume_LegacyRecordFallsBackToDefaults(t *testing.T) {
	f := newResumeFixture(t)
	items, _ := json.Marshal([]QueueItemDetail{{Path: f.Src, Name: "src", IsDir: true}})
	_ = f.Manager.GetQueueDB().EnqueueJob(TransferJobRecord{ID: "legacy", OpType: "copy", SrcKind: "local", TgtKind: "local",
		ItemsJSON: string(items), TargetDir: f.Tgt, ConflictPolicy: "overwrite"})
	if err := f.Manager.ResumeUnfinishedJobs(context.Background()); err != nil {
		t.Fatal(err)
	}
	start, _ := f.waitRun(t)
	if wc, _ := start["worker_count"].(int); wc != 4 {
		t.Fatalf("legacy record (no worker count) must use the default 4, got %v", start["worker_count"])
	}
}

func TestResume_NotYetDuePausedJobIsKept(t *testing.T) {
	f := newResumeFixture(t)
	f.addPaused(t, "later", f.clk.Now().Add(2*time.Hour), "daily_limit")
	f.addPaused(t, "full", time.Time{}, "storage_full")

	rec, err := f.Manager.GetRecoverableJobs()
	if err != nil || ids(rec) != "full" {
		t.Fatalf("startup prompt must list only actionable jobs, got %s (%v)", ids(rec), err)
	}
	if err := f.Manager.ResumeUnfinishedJobs(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.waitRun(t) // "full" (manual resume approved by the user) runs
	later, _ := f.Manager.GetQueueDB().GetJob("later")
	if later == nil || later.Status != JobStatusPausedQuota {
		t.Fatalf("not-yet-due paused job must stay paused: %+v", later)
	}
	select {
	case s := <-f.Starts:
		t.Fatalf("a second job started: %v", s)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestManager_ResumeQueueJob(t *testing.T) {
	f := newResumeFixture(t)
	f.addPaused(t, "p1", f.clk.Now().Add(5*time.Hour), "daily_limit")
	_ = f.Manager.GetQueueDB().EnqueueJob(TransferJobRecord{ID: "done", OpType: "copy", SrcKind: "local", TgtKind: "local",
		ItemsJSON: `["/x"]`, TargetDir: "/", ConflictPolicy: "skip", Status: JobStatusCompleted})

	if err := f.Manager.ResumeQueueJob(context.Background(), "nope"); err == nil {
		t.Fatal("unknown job must be refused")
	}
	if err := f.Manager.ResumeQueueJob(context.Background(), "done"); err == nil {
		t.Fatal("a completed job must not be resumed")
	}
	// The user may resume a paused job before its time ("resume now").
	if err := f.Manager.ResumeQueueJob(context.Background(), "p1"); err != nil {
		t.Fatal(err)
	}
	start, _ := f.waitRun(t)
	if wc, _ := start["worker_count"].(int); wc != 7 {
		t.Fatalf("worker count %v, want 7", start["worker_count"])
	}
}

func TestQuotaResumeWatcher_ReportsDueJobsOnce(t *testing.T) {
	f := newResumeFixture(t)
	now := f.clk.Now()
	f.addPaused(t, "a", now.Add(time.Hour), "daily_limit")
	f.addPaused(t, "b", now.Add(3*time.Hour), "daily_limit")
	f.addPaused(t, "full", time.Time{}, "storage_full")
	w := NewQuotaResumeWatcher(f.Manager)

	if due := w.Due(now); len(due) != 0 {
		t.Fatalf("nothing due yet: %s", ids(due))
	}
	if due := w.Due(now.Add(time.Hour)); ids(due) != "a" {
		t.Fatalf("due at +1h = %s, want a", ids(due))
	}
	if due := w.Due(now.Add(90 * time.Minute)); len(due) != 0 {
		t.Fatalf("a must be reported once, got %s", ids(due))
	}
	if due := w.Due(now.Add(4 * time.Hour)); ids(due) != "b" {
		t.Fatalf("due at +4h = %s, want b (Drive full never auto-prompts)", ids(due))
	}
	// Jobs already offered at startup are not offered again.
	f.addPaused(t, "c", now.Add(5*time.Hour), "daily_limit")
	w.MarkNotified([]TransferJobRecord{{ID: "c"}})
	if due := w.Due(now.Add(6 * time.Hour)); len(due) != 0 {
		t.Fatalf("startup-offered job reported again: %s", ids(due))
	}
}
