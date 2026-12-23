package ncommander

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation"
)

// A job-wide retry of a diff job retries only its FAILED items: a SKIPPED
// item (changed since the compare) is never re-run without re-verification.
func TestDiffRetryExcludesSkipped(t *testing.T) {
	f := newDeleteFixture(t)
	if runtime.GOOS == "windows" {
		orig := systemTrashFunc
		systemTrashFunc = func(ctx context.Context, p string) error { return os.RemoveAll(p) }
		t.Cleanup(func() { systemTrashFunc = orig })
	}
	changed := filepath.Join(f.Src, "Changed")
	writeTestFile(t, filepath.Join(changed, "c.txt"), "c")
	b := filepath.Join(f.Src, "b.txt")
	writeTestFile(t, b, "b")
	details := []QueueItemDetail{
		{Path: changed, Name: "Changed", IsDir: true, Snapshot: dirSnap(t, changed)},
		{Path: b, Name: "b.txt", Snapshot: fileSnap(t, b)},
	}
	// Changed after the compare: SKIPPED.
	writeTestFile(t, filepath.Join(changed, "new.txt"), "added after the compare")
	var failB atomic.Bool
	failB.Store(true)
	setDeleteHook(t, func(d QueueItemDetail) error {
		if d.Path == b && failB.Load() {
			return errors.New("injected delete failure")
		}
		return nil
	})

	jobID, err := f.Manager.StartDeleteJob(context.Background(), "local", details, "diff_1")
	if err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); fe.Skipped != 1 || len(fe.Errors) == 0 {
		t.Fatalf("first run skipped=%d errors=%v, want 1 skipped + b failed", fe.Skipped, fe.Errors)
	}
	<-f.Starts
	items := itemsByPath(t, f.Manager, jobID)
	assertSkipped(t, items, changed, VerifyReasonChanged)
	if items[b].Status != "FAILED" {
		t.Fatalf("b record = %+v, want FAILED", items[b])
	}

	failB.Store(false)
	if err := f.Manager.RetryFailedItems(jobID); err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 || fe.Skipped != 0 {
		t.Fatalf("retry errors=%v skipped=%d", fe.Errors, fe.Skipped)
	}
	assertMissing(t, b)
	assertFile(t, filepath.Join(changed, "c.txt"), "c")
	assertFile(t, filepath.Join(changed, "new.txt"), "added after the compare")

	retryID := <-f.Starts
	rec, err := f.Manager.GetQueueDB().GetJob(retryID)
	if err != nil || rec == nil {
		t.Fatalf("retry job: %v", err)
	}
	stored, _ := ParseQueueItemsJSON(rec.ItemsJSON)
	if len(stored) != 1 || stored[0].Path != b || stored[0].Snapshot == nil || !stored[0].ExactName {
		t.Fatalf("retry items = %+v, want only b.txt with its snapshot", stored)
	}
}

// A diff job left with SKIPPED items only has nothing to retry: the user
// compares again (F9).
func TestDiffRetryOfOnlySkippedJobRefused(t *testing.T) {
	f := newDiffJobFixture(t)
	a := filepath.Join(f.Src, "a.txt")
	writeTestFile(t, a, "a")
	details := []QueueItemDetail{{Path: a, Name: "a.txt", Snapshot: fileSnap(t, a)}}
	writeTestFile(t, a, "a changed")
	jobID, err := f.Manager.StartTransferDetailed(context.Background(), OpMove, "local", details, "local", f.Tgt, ConflictSmartSkip, 1, 0, "diff_1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); fe.Skipped != 1 {
		t.Fatalf("first run skipped = %d", fe.Skipped)
	}
	if err := f.Manager.RetryFailedItems(jobID); err == nil {
		t.Fatal("retry of a diff job with only SKIPPED items must be refused")
	}
	assertFile(t, a, "a changed")
	assertMissing(t, filepath.Join(f.Tgt, "a.txt"))
}

// A retried exact item keeps its snapshots: when it changed after the
// compare (here between the failed attempt and the retry) it is SKIPPED
// again, never moved unverified.
func TestDiffRetryKeepsSnapshots(t *testing.T) {
	f := newDiffJobFixture(t)
	cs := NewCountingSource(NewLocalFileSource())
	f.Manager.remoteSources["counting"] = cs.AsFileSource()
	var failing atomic.Bool
	failing.Store(true)
	cs.SetFailFunc(func(m CountingMethod, p string) error {
		if m == CallUpload && failing.Load() && filepath.Base(p) == "a.txt" {
			return errors.New("injected upload failure")
		}
		return nil
	})
	a := filepath.Join(f.Src, "a.txt")
	writeTestFile(t, a, "a")
	details := []QueueItemDetail{{Path: a, Name: "a.txt", Snapshot: fileSnap(t, a)}}

	jobID, err := f.Manager.StartTransferDetailed(context.Background(), OpMove, "local", details, "counting", f.Tgt, ConflictSmartSkip, 1, 0, "diff_1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) == 0 {
		t.Fatal("first run must fail for a.txt")
	}
	assertMissing(t, filepath.Join(f.Tgt, "a.txt"))

	failing.Store(false)
	writeTestFile(t, a, "a changed after the compare")
	if err := f.Manager.RetryFailedItems(jobID); err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) > 0 || fe.Skipped != 1 {
		t.Fatalf("retry errors=%v skipped=%d, want the changed item SKIPPED", fe.Errors, fe.Skipped)
	}
	assertMissing(t, filepath.Join(f.Tgt, "a.txt"))
	assertFile(t, a, "a changed after the compare")
}

// The global retry (no job id) never folds SKIPPED rows or diff job items
// into an unverified copy: they are retried per job only.
func TestGlobalRetryExcludesDiffItems(t *testing.T) {
	f := newDiffJobFixture(t)
	a := filepath.Join(f.Src, "a.txt")
	writeTestFile(t, a, "a")
	details := []QueueItemDetail{{Path: a, Name: "a.txt", Snapshot: fileSnap(t, a)}}
	writeTestFile(t, a, "a changed")
	if _, err := f.Manager.StartTransferDetailed(context.Background(), OpMove, "local", details, "local", f.Tgt, ConflictSmartSkip, 1, 0, "diff_1", nil); err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); fe.Skipped != 1 {
		t.Fatalf("first run skipped = %d", fe.Skipped)
	}
	if err := f.Manager.RetryFailedItems(""); err == nil {
		t.Fatal("global retry must not pick up SKIPPED diff items")
	}
	assertFile(t, a, "a changed")
	assertMissing(t, filepath.Join(f.Tgt, "a.txt"))
}

// A diff item whose name now matches more than one listed entry (a Drive
// duplicate appeared after the compare) is not the compared item any more:
// SKIPPED, never a guess between the two.
func TestDiffItemDuplicateNameSkipped(t *testing.T) {
	f := newDiffJobFixture(t)
	src := &deleteRecordingSource{kind: SourceGDrive, entries: map[string][]FileEntry{
		"/F": {
			{Name: "dup.txt", FullPath: "/F/dup.txt", DriveID: "ID1", Size: 3},
			{Name: "dup.txt", FullPath: "/F/dup.txt", DriveID: "ID2", Size: 3},
			{Name: "one.txt", FullPath: "/F/one.txt", DriveID: "ID3", Size: 3},
		},
	}}
	f.Manager.remoteSources["dupsrc"] = src
	details := []QueueItemDetail{{Path: "/F/dup.txt", Name: "dup.txt", Snapshot: &ItemSnapshot{Size: 3}}}
	jobID, err := f.Manager.StartTransferDetailed(context.Background(), OpCopy, "dupsrc", details, "local", f.Tgt, ConflictSmartSkip, 1, 0, "diff_1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) > 0 || fe.Skipped != 1 {
		t.Fatalf("errors=%v skipped=%d, want the duplicate SKIPPED", fe.Errors, fe.Skipped)
	}
	assertSkipped(t, itemsByPath(t, f.Manager, jobID), "/F/dup.txt", VerifyReasonChanged)
	assertMissing(t, filepath.Join(f.Tgt, "dup.txt"))
}

// ---------------------------------------------------------------------------
// Retry into the original folders
// ---------------------------------------------------------------------------

type retryFixture struct {
	qdb            *QueueDB
	root, src, dst string
}

func newRetryFixture(t *testing.T) retryFixture {
	t.Helper()
	root := t.TempDir()
	qdb, err := NewQueueDB(filepath.Join(root, "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = qdb.Close() })
	f := retryFixture{qdb: qdb, root: root, src: filepath.Join(root, "src"), dst: filepath.Join(root, "target")}
	if err := os.MkdirAll(f.dst, 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f retryFixture) job(t *testing.T, id string, op OperationType, dst, policy string, items ...string) {
	t.Helper()
	b, _ := json.Marshal(items)
	if err := f.qdb.EnqueueJob(TransferJobRecord{ID: id, OpType: string(op), SrcKind: "local", TgtKind: "local",
		ItemsJSON: string(b), TargetDir: dst, ConflictPolicy: policy, Status: "FAILED"}); err != nil {
		t.Fatal(err)
	}
}

func (f retryFixture) failed(t *testing.T, id, src, tgtDir string) {
	t.Helper()
	if err := f.qdb.RecordItem(id, src, tgtDir, 1, "FAILED", "net"); err != nil {
		t.Fatal(err)
	}
}

func TestRetryPutsFolderChildrenBackInTheirFolders(t *testing.T) {
	for _, policy := range []string{"overwrite", "smart_skip"} {
		t.Run(policy, func(t *testing.T) {
			f := newRetryFixture(t)
			dir := filepath.Join(f.src, "F")
			a, b := filepath.Join(dir, "a", "i.html"), filepath.Join(dir, "b", "deep", "i.html")
			writeTestFile(t, a, "content A")
			writeTestFile(t, b, "content B, longer")
			empty := filepath.Join(dir, "a", "empty")
			if err := os.MkdirAll(empty, 0o755); err != nil {
				t.Fatal(err)
			}
			f.job(t, "job_1", OpMove, f.dst, policy, dir)
			f.failed(t, "job_1", a, filepath.Join(f.dst, "F", "a"))
			f.failed(t, "job_1", b, filepath.Join(f.dst, "F", "b", "deep"))
			f.failed(t, "job_1", empty, filepath.Join(f.dst, "F", "a", "empty")) // a folder task
			fe := runEngine(t, f.qdb, func(e *TransferEngine) {
				if err := e.RetryFailedItems("job_1"); err != nil {
					t.Fatal(err)
				}
			})
			assertFile(t, filepath.Join(f.dst, "F", "a", "i.html"), "content A")
			assertFile(t, filepath.Join(f.dst, "F", "b", "deep", "i.html"), "content B, longer")
			if st, err := os.Stat(filepath.Join(f.dst, "F", "a", "empty")); err != nil || !st.IsDir() {
				t.Fatalf("empty folder: %v (errors %v)", err, fe.Errors)
			}
			assertMissing(t, filepath.Join(f.dst, "i.html"))
			assertMissing(t, filepath.Join(f.dst, "empty"))
		})
	}
}

// A Windows target sanitises folder names; the retry uses the folder of the
// first attempt.
func TestRetryKeepsSanitisedWindowsFolderNames(t *testing.T) {
	old := targetNameOS
	targetNameOS = "windows"
	defer func() { targetNameOS = old }()
	eachOddSource(t, func(t *testing.T, on func(string) oddNames) {
		f := newRetryFixture(t)
		src := on(f.src)
		a := src.write(t, "content A", "F:1", "sub?", "i.txt")
		f.qdbJob(t, "job_1", string(src.fs.Kind()), "local", f.dst, src.join("F:1"))
		f.failed(t, "job_1", a, filepath.Join(f.dst, "F_1", "sub_"))
		runEngine(t, f.qdb, func(e *TransferEngine) {
			e.SourceResolver = src.resolve
			if err := e.RetryFailedItems("job_1"); err != nil {
				t.Fatal(err)
			}
		})
		assertFile(t, filepath.Join(f.dst, "F_1", "sub_", "i.txt"), "content A")
	})
}

func TestRetryRefusesWhenTheFolderCannotBeRebuilt(t *testing.T) {
	f := newRetryFixture(t)
	a := filepath.Join(f.src, "F", "a.txt")
	writeTestFile(t, a, "content A")
	f.job(t, "job_1", OpMove, f.dst, "overwrite", filepath.Join(f.src, "F"))
	f.failed(t, "job_1", a, filepath.Join(f.root, "elsewhere"))
	e := NewTransferEngine(func(string, string) {}, nil)
	e.SetQueueDB(f.qdb)
	e.SourceResolver = func(string) (FileSource, error) { return NewLocalFileSource(), nil }
	if err := e.RetryFailedItems("job_1"); err == nil {
		t.Fatal("a recorded folder outside the job's target must be refused")
	}
	// No job row: the rows are removed with it, or nothing is known about
	// the job; either way nothing may be copied anywhere.
	if _, err := f.qdb.db.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	f.failed(t, "job_gone", a, filepath.Join(f.dst, "F"))
	err := e.RetryFailedItems("job_gone")
	if err == nil || e.IsRunning() {
		t.Fatalf("retry without a job record: err=%v running=%v", err, e.IsRunning())
	}
	assertFile(t, a, "content A")
	if got := contents(t, f.dst); len(got) != 0 {
		t.Fatalf("target = %q", got)
	}
}

func TestRetryAllKeepsJobsApart(t *testing.T) {
	f := newRetryFixture(t)
	a, b := filepath.Join(f.src, "a", "i.html"), filepath.Join(f.src, "b", "i.html")
	writeTestFile(t, a, "content A")
	writeTestFile(t, b, "content B, longer")
	dstA, dstB := filepath.Join(f.dst, "A"), filepath.Join(f.dst, "B")
	f.job(t, "job_a", OpMove, dstA, "overwrite", a)
	f.job(t, "job_b", OpCopy, dstB, "overwrite", b)
	f.failed(t, "job_a", a, dstA)
	f.failed(t, "job_b", b, dstB)
	finished := make(chan struct{}, 8)
	e := NewTransferEngine(func(string, string) {}, func(_ string, d interface{}) {
		if _, ok := d.(TransferFinishEvent); ok {
			finished <- struct{}{}
		}
	})
	e.SetQueueDB(f.qdb)
	e.SourceResolver = func(string) (FileSource, error) { return NewLocalFileSource(), nil }
	if err := e.RetryFailedItems(""); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	case <-time.After(20 * time.Second):
		t.Fatal("timeout")
	}
	for deadline := time.Now().Add(10 * time.Second); e.IsRunning() && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	assertFile(t, filepath.Join(dstA, "i.html"), "content A")
	assertFile(t, filepath.Join(dstB, "i.html"), "content B, longer")
	assertMissing(t, a)                   // job_a moves
	assertFile(t, b, "content B, longer") // job_b copies
}

// A Drive folder name with a slash becomes two folders at a local target (one
// folder "a_b" on Windows, whose name rules replace the slash); the retry uses the folders of the first attempt.
func TestRetryKeepsDriveFolderNamesWithSlash(t *testing.T) {
	src, m := newMockDriveSource(t, false)
	sub := m.AddFolder(m.AddFolder("root", "F"), "a/b")
	m.AddFile(&simulation.MockFile{ID: "one", Name: "i.txt", Parents: []string{sub}, Content: []byte("content")})
	f := newRetryFixture(t)
	refuse := func(TransferTask) error { return errors.New("first attempt fails") }
	testHookBeforeTask.Store(&refuse)
	defer testHookBeforeTask.Store(nil)
	runEngine(t, f.qdb, func(e *TransferEngine) {
		e.StartTransfer(context.Background(), OpCopy, src, []string{"/F"}, NewLocalFileSource(), f.dst, ConflictOverwrite, 1, 0)
	})
	testHookBeforeTask.Store(nil)
	var jobID string
	if err := f.qdb.db.QueryRow(`SELECT job_id FROM queue_items WHERE status = 'FAILED'`).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	runEngine(t, f.qdb, func(e *TransferEngine) {
		e.SourceResolver = func(kind string) (FileSource, error) {
			if kind == string(SourceLocal) {
				return NewLocalFileSource(), nil
			}
			return src, nil
		}
		if err := e.RetryFailedItems(jobID); err != nil {
			t.Fatal(err)
		}
	})
	assertFile(t, filepath.Join(f.dst, "F", targetChildName(SourceLocal, "a/b"), "i.txt"), "content")
	assertMissing(t, filepath.Join(f.dst, "i.txt"))
}
