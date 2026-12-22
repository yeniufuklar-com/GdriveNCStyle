package ncommander

// WP4 review follow-ups (Faz B):
//  1. the completed-file set of a resumed job is carried to the new job id
//     atomically (a job that pauses again before its workers reach the
//     skipped files, or a crash right after the resume, must not lose it);
//  2. resuming the same job concurrently starts it exactly once;
//  3. ResumeUnfinishedJobs never restarts a job this session already runs
//     or queues;
//  4. the free space guard is off for a Shared Drive target (its files do
//     not count towards the user's My Drive quota) and when the
//     storage_space_guard setting is off;
//  6. a panicking task gives back its breaker canary and its quota
//     reservation.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/test/simulation"
)

// setTaskHook installs testHookBeforeTask for one test.
func setTaskHook(t *testing.T, fn func(task TransferTask) error) {
	t.Helper()
	if fn == nil {
		testHookBeforeTask.Store(nil)
	} else {
		testHookBeforeTask.Store(&fn)
	}
	t.Cleanup(func() { testHookBeforeTask.Store(nil) })
}

type resumeCarryFixture struct {
	Base, Src, Tgt string
	DBPath         string
	Manager        *Manager
	Target         *CountingSource
	Starts         chan string
	Finished       chan TransferFinishEvent
}

// newResumeCarryFixture: src/f0..f9; the files in done were transferred by
// an earlier run of job "paused_1" (COMPLETED items, already on the target
// with the same content); the job is PAUSED_QUOTA (Drive full), keep_both,
// one worker.
func newResumeCarryFixture(t *testing.T, done []int) *resumeCarryFixture {
	t.Helper()
	base := t.TempDir()
	f := &resumeCarryFixture{Base: base, Src: filepath.Join(base, "src"), Tgt: filepath.Join(base, "tgt"),
		DBPath: filepath.Join(base, "queue.db"), Starts: make(chan string, 16), Finished: make(chan TransferFinishEvent, 16)}
	for _, d := range []string{f.Src, filepath.Join(f.Tgt, "src"), filepath.Join(base, "blocker")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 10; i++ {
		_ = os.WriteFile(filepath.Join(f.Src, fmt.Sprintf("f%d.txt", i)), []byte(fmt.Sprintf("content-%d", i)), 0o644)
	}
	_ = os.WriteFile(filepath.Join(base, "blocker", "b.txt"), []byte("b"), 0o644)
	f.Manager = f.newManager(t)
	q := f.Manager.GetQueueDB()
	items, _ := json.Marshal([]QueueItemDetail{{Path: f.Src, Name: "src", IsDir: true}})
	if err := q.EnqueueJob(TransferJobRecord{ID: "paused_1", OpType: "copy", SrcKind: "local", TgtKind: "counting",
		ItemsJSON: string(items), TargetDir: f.Tgt, ConflictPolicy: string(ConflictKeepBoth), WorkerCount: 1}); err != nil {
		t.Fatal(err)
	}
	for _, i := range done {
		_ = os.WriteFile(filepath.Join(f.Tgt, "src", fmt.Sprintf("f%d.txt", i)), []byte(fmt.Sprintf("content-%d", i)), 0o644)
		_ = q.RecordItem("paused_1", filepath.Join(f.Src, fmt.Sprintf("f%d.txt", i)), filepath.Join(f.Tgt, "src"), 9, "COMPLETED", "")
	}
	if err := q.UpdateJobPause("paused_1", "storage_full", time.Time{}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *resumeCarryFixture) newManager(t *testing.T) *Manager {
	t.Helper()
	m := NewManager(nil, nil, func(event string, data interface{}) {
		switch event {
		case "nc:start":
			id, _ := data.(map[string]interface{})["job_id"].(string)
			f.Starts <- id
		case "nc:finished":
			f.Finished <- data.(TransferFinishEvent)
		}
	})
	if err := m.InitQueueDB(f.DBPath); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		m.CancelAllJobs()
		if q := m.GetQueueDB(); q != nil {
			_ = q.Close()
		}
	})
	if f.Target == nil {
		f.Target = NewCountingSource(NewLocalFileSource())
	}
	m.remoteSources["counting"] = f.Target.AsFileSource()
	return m
}

func (f *resumeCarryFixture) waitFinish(t *testing.T) TransferFinishEvent {
	t.Helper()
	select {
	case fe := <-f.Finished:
		return fe
	case <-time.After(15 * time.Second):
		t.Fatal("job did not finish")
	}
	return TransferFinishEvent{}
}

func (f *resumeCarryFixture) targetNames(t *testing.T) []string {
	t.Helper()
	entries, _ := os.ReadDir(filepath.Join(f.Tgt, "src"))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// Review 1: pause -> resume -> the new job pauses again before its worker
// reached any already-completed file -> resume again: nothing completed is
// transferred twice.
func TestReview1_ResumeRepauseResume_KeepsCompletedSet(t *testing.T) {
	f := newResumeCarryFixture(t, []int{5, 6, 7, 8, 9})
	var halts atomic.Int32
	setTaskHook(t, func(task TransferTask) error {
		if !task.IsDir && halts.Add(1) == 1 { // the first file (f0) hits "Drive full"
			return fmt.Errorf("upload: %w", gdrive.ErrStorageWouldFill)
		}
		return nil
	})
	if err := f.Manager.ResumeQueueJob(context.Background(), "paused_1"); err != nil {
		t.Fatal(err)
	}
	second := <-f.Starts
	fe := f.waitFinish(t)
	if fe.HaltCode != "storage_full" {
		t.Fatalf("resumed job must pause again: %+v", fe)
	}
	rec, _ := f.Manager.GetQueueDB().GetJob(second)
	if rec == nil || rec.Status != JobStatusPausedQuota {
		t.Fatalf("second run record = %+v, want PAUSED_QUOTA", rec)
	}
	setTaskHook(t, nil)
	// The resumed record's target kind is "local" (the counting wrapper
	// reports Kind()==local), so the 2nd resume writes through the plain
	// local source: prove "not transferred again" by the files' mtimes.
	old := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 5; i < 10; i++ {
		_ = os.Chtimes(filepath.Join(f.Tgt, "src", fmt.Sprintf("f%d.txt", i)), old, old)
	}

	if err := f.Manager.ResumeQueueJob(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	<-f.Starts
	f.waitFinish(t)
	names := f.targetNames(t)
	t.Logf("target after 2nd resume: %v", names)
	for _, n := range names {
		if strings.Contains(n, "(") {
			t.Fatalf("already-completed file transferred again: %v", names)
		}
	}
	for i := 5; i < 10; i++ {
		fi, err := os.Stat(filepath.Join(f.Tgt, "src", fmt.Sprintf("f%d.txt", i)))
		if err != nil || !fi.ModTime().Equal(old) {
			t.Fatalf("f%d was rewritten on the 2nd resume (mtime %v)", i, fi.ModTime())
		}
	}
	if len(names) != 10 {
		t.Fatalf("target has %d files, want 10", len(names))
	}
}

// Review 1: resumed, but the process "closed" before any worker ran: the
// completed set is already under the new job id in queue.db.
func TestReview1_ResumeThenCrash_CompletedSetPersisted(t *testing.T) {
	f := newResumeCarryFixture(t, []int{0, 1, 2, 3, 4})
	block := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(block) }) })
	blocker := filepath.Join(f.Base, "blocker")
	setTaskHook(t, func(task TransferTask) error {
		if strings.HasPrefix(task.SourcePath, blocker) {
			<-block
		}
		return nil
	})
	// Keep the engine busy so the resumed job waits in the queue.
	if err := f.Manager.StartTransfer(context.Background(), OpCopy, "local", []string{blocker}, "local", filepath.Join(f.Base, "out"), ConflictOverwrite, 1, 0); err != nil {
		t.Fatal(err)
	}
	<-f.Starts
	if err := f.Manager.ResumeQueueJob(context.Background(), "paused_1"); err != nil {
		t.Fatal(err)
	}
	unfinished, _ := f.Manager.GetQueueDB().GetUnfinishedJobs()
	var newID string
	for _, j := range unfinished {
		if j.ID != "paused_1" && strings.Contains(j.ItemsJSON, `"name":"src"`) {
			newID = j.ID
		}
	}
	if newID == "" {
		t.Fatalf("resumed job record missing: %v", ids(unfinished))
	}
	// "Crash": read the file with a fresh QueueDB instance.
	q2, err := NewQueueDB(f.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer q2.Close()
	completed, _ := q2.GetCompletedItemPaths(newID)
	if len(completed) != 5 {
		t.Fatalf("completed set of the resumed job after a crash = %d paths, want 5", len(completed))
	}
	if old, _ := q2.GetJob("paused_1"); old != nil {
		t.Fatalf("old record must be gone once the set was carried: %+v", old)
	}
	once.Do(func() { close(block) })
	// Let the queue drain (one finish event) before TempDir cleanup removes
	// the target folders.
	f.waitFinish(t)
}

// Review 2: the resume prompt and the drawer button at the same time.
func TestReview2_ConcurrentResumeStartsOnce(t *testing.T) {
	f := newResumeCarryFixture(t, []int{0, 1})
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- f.Manager.ResumeQueueJob(context.Background(), "paused_1")
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("a losing concurrent resume must be silent, got %v", err)
		}
	}
	f.waitFinish(t)
	time.Sleep(200 * time.Millisecond)
	if n := len(f.Starts); n != 1 {
		t.Fatalf("job started %d times, want exactly 1", n)
	}
	if got := f.Target.Count(CallUpload); got != 8 {
		t.Fatalf("uploads = %d, want 8", got)
	}
}

// Review 2: a crash while a job is being claimed (RESUMING) does not lose it.
func TestReview2_ResumingClaimRecoveredOnReopen(t *testing.T) {
	f := newResumeCarryFixture(t, nil)
	q := f.Manager.GetQueueDB()
	ok, err := q.ClaimJobForResume("paused_1", []string{JobStatusPausedQuota})
	if err != nil || !ok {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if ok2, _ := q.ClaimJobForResume("paused_1", []string{JobStatusPausedQuota}); ok2 {
		t.Fatal("a job can be claimed only once")
	}
	if jobs, _ := q.GetUnfinishedJobs(); len(jobs) != 1 {
		t.Fatalf("a RESUMING job is still unfinished: %v", ids(jobs))
	}
	_ = q.Close()
	q2, err := NewQueueDB(f.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer q2.Close()
	rec, _ := q2.GetJob("paused_1")
	if rec == nil || rec.Status != JobStatusPausedQuota || rec.PauseReason != "storage_full" {
		t.Fatalf("after reopen = %+v, want back to PAUSED_QUOTA", rec)
	}
}

// Review 3: ResumeUnfinishedJobs while a job of this session runs.
func TestReview3_ResumeUnfinishedSkipsRunningJob(t *testing.T) {
	f := newResumeCarryFixture(t, nil)
	_ = f.Manager.GetQueueDB().DeleteJob("paused_1")
	block := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(block) }) })
	blocker := filepath.Join(f.Base, "blocker")
	setTaskHook(t, func(task TransferTask) error {
		if strings.HasPrefix(task.SourcePath, blocker) {
			<-block
		}
		return nil
	})
	if err := f.Manager.StartTransfer(context.Background(), OpCopy, "local", []string{blocker}, "local", filepath.Join(f.Base, "out"), ConflictOverwrite, 1, 0); err != nil {
		t.Fatal(err)
	}
	running := <-f.Starts
	if err := f.Manager.ResumeUnfinishedJobs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rec, _ := f.Manager.GetQueueDB().GetJob(running); rec == nil || rec.Status != JobStatusRunning {
		t.Fatalf("running job record touched: %+v", rec)
	}
	once.Do(func() { close(block) })
	f.waitFinish(t)
	select {
	case id := <-f.Starts:
		t.Fatalf("the running job was started again as %s", id)
	case <-time.After(300 * time.Millisecond):
	}
}

// Review 4: a Shared Drive target ignores the (full) My Drive quota.
func TestReview4_SharedDriveTarget_GuardOff(t *testing.T) {
	tree := buildLocalTree(t, t.TempDir(), "job", 10, 2, 1)
	g, m := newMockDriveSource(t, false)
	sd := m.AddFolder("root", "TeamFolder")
	sdFile, _ := m.GetFile(sd)
	sdFile.DriveID = "shared_drive_1"
	m.AddFile(sdFile)
	m.SetStorageQuota(1, 1, false) // My Drive "full"; the Shared Drive is not
	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, g, "/TeamFolder", ConflictOverwrite, 2, 15*time.Second, nil)
	if res.Finish.HaltCode != "" || len(res.Finish.Errors) != 0 {
		t.Fatalf("Shared Drive job must not be stopped by the My Drive quota: %+v", res.Finish)
	}
	if m.Calls(simulation.EndpointAbout) != 0 {
		t.Fatalf("about.get must not be used for a Shared Drive target (%d calls)", m.Calls(simulation.EndpointAbout))
	}
	// Same Drive, My Drive folder: the guard still stops the job.
	res = runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, g, "/", ConflictOverwrite, 2, 15*time.Second, nil)
	if res.Finish.HaltCode != "storage_full" {
		t.Fatalf("My Drive target with a full quota must pause: %+v", res.Finish)
	}
}

func TestReview4_GuardSettingOff(t *testing.T) {
	tree := buildLocalTree(t, t.TempDir(), "job", 6, 1, 1)
	g, m := newMockDriveSource(t, false)
	m.SetStorageQuota(1, 1, false)
	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, g, "/", ConflictOverwrite, 2, 15*time.Second,
		func(e *TransferEngine) { e.SetStorageSpaceGuard(false) })
	if res.Finish.HaltCode != "" || m.Calls(simulation.EndpointAbout) != 0 {
		t.Fatalf("storage_space_guard=false: no guard, got %+v (about=%d)", res.Finish, m.Calls(simulation.EndpointAbout))
	}
}

// Review 6: a task that panics releases its canary and its reservation.
func TestReview6_TaskPanicReleasesCanaryAndQuota(t *testing.T) {
	const files = 8
	tree := buildLocalTree(t, t.TempDir(), "job", files, 1, 1)
	g, m := newMockDriveSource(t, false)
	// Room for exactly the files that are uploaded (one task panics).
	m.SetStorageQuota(1000+(files-1)*wp4FileSize, 1000, true)
	var panicked atomic.Bool
	setTaskHook(t, func(task TransferTask) error {
		if !task.IsDir && panicked.CompareAndSwap(false, true) {
			panic("injected task panic")
		}
		return nil
	})
	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, g, "/", ConflictOverwrite, 2, 10*time.Second,
		func(e *TransferEngine) {
			for _, jb := range e.jobBreakers(g) {
				jb.cb.TripOpen("test")
				jb.cb.ResumeCircuitBreaker() // HALF_OPEN: the first task is the canary
			}
		})
	t.Logf("finish: %+v uploads=%d", res.Finish, m.Calls(simulation.EndpointUploadCreate, simulation.EndpointResumableInit))
	if res.Finish.HaltCode != "" {
		t.Fatalf("the panicked task's quota reservation leaked (halt %s)", res.Finish.HaltCode)
	}
	if got := m.Calls(simulation.EndpointUploadCreate, simulation.EndpointResumableInit); got != files-1 {
		t.Fatalf("uploads = %d, want %d", got, files-1)
	}
}
