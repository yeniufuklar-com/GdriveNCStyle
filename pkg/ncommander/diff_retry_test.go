package ncommander

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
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
