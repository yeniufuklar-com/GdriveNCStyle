package ncommander

// Görev 8: fark listesinden iş üretimi uçtan uca (yerel↔yerel, gerçek
// tarayıcı, BuildDiff ve kuyruk motoru). Silmeler yalıtılmış çöpe gider.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

var diffTestTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// writeAt bir dosya yazar ve tarihini sabitler (iki tarafta aynı dosya).
func writeAt(t *testing.T, p, content string, mt time.Time) {
	t.Helper()
	writeTestFile(t, p, content)
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}
}

func mustMkdir(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

func diffRels(m *Manager) []string {
	var out []string
	for _, it := range m.DiffItems("all", 0, 10000).Items {
		out = append(out, it.RelPath+"="+string(it.Status))
	}
	sort.Strings(out)
	return out
}

func compareLocal(t *testing.T, m *Manager, L, R string) *DiffSetView {
	t.Helper()
	v, err := m.StartDiffCompare(context.Background(), DiffCompareRequest{LeftKind: "local", LeftPath: L, RightKind: "local", RightPath: R})
	if err != nil {
		t.Fatal(err)
	}
	if v.State != DiffStateReady {
		t.Fatalf("compare state = %s", v.State)
	}
	return v
}

func TestStartDiffJobCopyPreservesStructure(t *testing.T) {
	f := newDeleteFixture(t)
	L, R := filepath.Join(f.Base, "L"), filepath.Join(f.Base, "R")
	old := diffTestTime
	newer := diffTestTime.Add(time.Hour)
	writeAt(t, filepath.Join(L, "a", "same.txt"), "same", old)
	writeAt(t, filepath.Join(R, "a", "same.txt"), "same", old)
	writeAt(t, filepath.Join(L, "a", "b", "c.txt"), "c-content", old)
	writeAt(t, filepath.Join(L, "d.txt"), "d-content", old)
	writeAt(t, filepath.Join(L, "N", "x.txt"), "x", old)
	writeAt(t, filepath.Join(L, "N", "y", "z.txt"), "zz", old)
	writeAt(t, filepath.Join(L, "m.txt"), "new longer content", newer)
	writeAt(t, filepath.Join(R, "m.txt"), "old", old)
	writeAt(t, filepath.Join(R, "r.txt"), "right only", old)

	v := compareLocal(t, f.Manager, L, R)
	want := []string{"N=left_only", "a/b=left_only", "d.txt=left_only", "m.txt=modified", "r.txt=right_only"}
	if got := diffRels(f.Manager); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("diff items = %v, want %v", got, want)
	}

	ids, err := f.Manager.StartDiffJob(context.Background(), DiffJobRequest{
		DiffID: v.ID, Op: "copy", Side: DiffSideLeft,
		Categories: []string{"only_here", "modified_newer_here"}, WorkerCount: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 {
		t.Fatalf("job ids = %v, want a new-items job and an overwrite job", ids)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 || fe.Stopped {
		t.Fatalf("finish = %+v", fe)
	}
	assertFile(t, filepath.Join(R, "a", "b", "c.txt"), "c-content")
	assertFile(t, filepath.Join(R, "d.txt"), "d-content")
	assertFile(t, filepath.Join(R, "N", "x.txt"), "x")
	assertFile(t, filepath.Join(R, "N", "y", "z.txt"), "zz")
	assertFile(t, filepath.Join(R, "m.txt"), "new longer content")
	assertFile(t, filepath.Join(R, "a", "same.txt"), "same")
	assertMissing(t, filepath.Join(R, "c.txt"))
	assertMissing(t, filepath.Join(R, "b"))
	assertMissing(t, filepath.Join(R, "x.txt"))
	// Copy: sources stay.
	assertFile(t, filepath.Join(L, "a", "b", "c.txt"), "c-content")

	// Completed items dropped out of the list; the untouched right-only stays.
	if got := diffRels(f.Manager); fmt.Sprint(got) != "[r.txt=right_only]" {
		t.Fatalf("diff items after job = %v", got)
	}
	if cv := f.Manager.CurrentDiff(); cv.State != DiffStateReady || cv.Summary.Counts[DiffLeftOnly] != 0 || cv.Summary.Counts[DiffRightOnly] != 1 {
		t.Fatalf("view after job = %+v", cv)
	}
	// Copied items are identical on both sides now: a/same.txt (compare) +
	// a/b/c.txt, d.txt, N/x.txt, N/y/z.txt, m.txt; folders a (compare) + a/b,
	// N, N/y.
	if v.Summary.SameFiles != 1 || v.Summary.SameDirs != 1 {
		t.Fatalf("same before job = %d files, %d dirs", v.Summary.SameFiles, v.Summary.SameDirs)
	}
	if v.Summary.ModifiedNewerLeft != 1 || v.Summary.ModifiedNewerRight != 0 {
		t.Fatalf("modified newer before job = left %d, right %d", v.Summary.ModifiedNewerLeft, v.Summary.ModifiedNewerRight)
	}
	if cv := f.Manager.CurrentDiff(); cv.Summary.ModifiedNewerLeft != 0 {
		t.Fatalf("modified newer left after job = %d", cv.Summary.ModifiedNewerLeft)
	}
	if cv := f.Manager.CurrentDiff(); cv.Summary.SameFiles != 6 || cv.Summary.SameDirs != 4 {
		t.Fatalf("same after copy = %d files, %d dirs, want 6 files, 4 dirs", cv.Summary.SameFiles, cv.Summary.SameDirs)
	}
	// The confirm dialog's "N identical files untouched" follows too.
	if p, err := f.Manager.PreviewDiffJob(DiffJobRequest{DiffID: v.ID, Op: "delete", Side: DiffSideRight, Categories: []string{"only_here"}}); err != nil || p.SameFilesUntouched != 6 {
		t.Fatalf("preview after copy: untouched = %v, err = %v, want 6", p, err)
	}
	for _, id := range ids {
		rec, err := f.Manager.GetQueueDB().GetJob(id)
		if err != nil || rec == nil {
			t.Fatalf("job %s record: %v", id, err)
		}
		details, _ := ParseQueueItemsJSON(rec.ItemsJSON)
		for _, d := range details {
			if d.Snapshot == nil || !d.ExactName {
				t.Fatalf("job item %+v lacks snapshot/exact name", d)
			}
			if rec.ConflictPolicy == string(ConflictOverwrite) && d.TargetSnapshot == nil {
				t.Fatalf("overwrite item %+v lacks target snapshot", d)
			}
		}
	}
}

// blockEngine keeps the engine busy with an unrelated delete job until the
// returned release function runs.
func blockEngine(t *testing.T, f deleteFixture) func() {
	t.Helper()
	blocker := filepath.Join(f.Base, "blocker", "b.txt")
	writeTestFile(t, blocker, "b")
	entered := make(chan struct{})
	release := make(chan struct{})
	var once bool
	setDeleteHook(t, func(d QueueItemDetail) error {
		if d.Path == blocker && !once {
			once = true
			close(entered)
			<-release
		}
		return nil
	})
	if _, err := f.Manager.StartDeleteJob(context.Background(), "local", []QueueItemDetail{{Path: blocker}}, ""); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("blocker job did not start")
	}
	released := false
	return func() {
		if !released {
			released = true
			close(release)
		}
	}
}

func TestStartDiffJobLocksPreventOverlap(t *testing.T) {
	f := newDeleteFixture(t)
	L, R := filepath.Join(f.Base, "L"), filepath.Join(f.Base, "R")
	writeAt(t, filepath.Join(L, "x.txt"), "x", diffTestTime)
	writeAt(t, filepath.Join(L, "y.txt"), "y", diffTestTime)
	writeAt(t, filepath.Join(L, "z.txt"), "z", diffTestTime)
	mustMkdir(t, R)
	v := compareLocal(t, f.Manager, L, R)

	release := blockEngine(t, f)
	defer release()

	ids, err := f.Manager.StartDiffJob(context.Background(), DiffJobRequest{
		DiffID: v.ID, Op: "copy", Side: DiffSideLeft, Categories: []string{"only_here"}, ScopePaths: []string{"x.txt", "y.txt"},
	})
	if err != nil || len(ids) != 1 {
		t.Fatalf("copy job: %v %v", ids, err)
	}
	delReq := DiffJobRequest{DiffID: v.ID, Op: "delete", Side: DiffSideLeft, Categories: []string{"only_here"}}
	p, err := f.Manager.PreviewDiffJob(delReq)
	if err != nil {
		t.Fatal(err)
	}
	if p.ExcludedLocked != 2 || p.TotalItems != 1 || p.Items[0].RelPath != "z.txt" {
		t.Fatalf("delete preview while copy queued = %+v", p)
	}
	// A second copy of the same items has nothing left to do.
	if _, err := f.Manager.StartDiffJob(context.Background(), DiffJobRequest{
		DiffID: v.ID, Op: "copy", Side: DiffSideLeft, Categories: []string{"only_here"}, ScopePaths: []string{"x.txt"},
	}); err == nil {
		t.Fatal("overlapping job must be refused")
	}

	release()
	waitFinished(t, f.Manager, f.Finished)
	assertFile(t, filepath.Join(R, "x.txt"), "x")
	assertFile(t, filepath.Join(R, "y.txt"), "y")

	// Copied items left the list: a delete can no longer pick them.
	p, err = f.Manager.PreviewDiffJob(delReq)
	if err != nil {
		t.Fatal(err)
	}
	if p.ExcludedLocked != 0 || p.TotalItems != 1 || p.Items[0].RelPath != "z.txt" {
		t.Fatalf("delete preview after copy = %+v", p)
	}
	assertFile(t, filepath.Join(L, "x.txt"), "x")
}

// TestDiffDeleteNeverTouchesIdentical — anti-hedef 1: fark listesiyle silme,
// iki tarafta aynı olan hiçbir dosyaya dokunmaz.
func TestDiffDeleteNeverTouchesIdentical(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("yerel çöp testi Geri Dönüşüm Kutusu'na yazardı")
	}
	f := newDeleteFixture(t)
	L, R := filepath.Join(f.Base, "L"), filepath.Join(f.Base, "R")
	var same []string
	for i := 0; i < 50; i++ {
		var rel string
		switch i % 3 {
		case 0:
			rel = fmt.Sprintf("s%02d.txt", i)
		case 1:
			rel = fmt.Sprintf("dir/s%02d.txt", i)
		default:
			rel = fmt.Sprintf("dir/deep/er/s%02d.txt", i)
		}
		same = append(same, rel)
		content := fmt.Sprintf("identical %d", i)
		writeAt(t, filepath.Join(L, filepath.FromSlash(rel)), content, diffTestTime)
		writeAt(t, filepath.Join(R, filepath.FromSlash(rel)), content, diffTestTime)
	}
	only := []string{"only1.txt", "dir/only2.txt", "dir/deep/only3.txt", "dir/deep/er/only4.txt", "newdir/only5.txt"}
	for _, rel := range only {
		writeAt(t, filepath.Join(L, filepath.FromSlash(rel)), "left only "+rel, diffTestTime)
	}
	// A modified file: only_here must leave it alone too.
	writeAt(t, filepath.Join(L, "dir", "mod.txt"), "left version", diffTestTime.Add(time.Hour))
	writeAt(t, filepath.Join(R, "dir", "mod.txt"), "right", diffTestTime)

	v := compareLocal(t, f.Manager, L, R)
	if v.Summary.SameFiles != 50 {
		t.Fatalf("same files = %d, want 50", v.Summary.SameFiles)
	}
	p, err := f.Manager.PreviewDiffJob(DiffJobRequest{DiffID: v.ID, Op: "delete", Side: DiffSideLeft, Categories: []string{"only_here"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.TotalItems != 5 || p.Files != 5 || p.Dirs != 1 || p.SameFilesUntouched != 50 || p.PermanentDelete {
		t.Fatalf("delete preview = %+v", p)
	}

	ids, err := f.Manager.StartDiffJob(context.Background(), DiffJobRequest{DiffID: v.ID, Op: "delete", Side: DiffSideLeft, Categories: []string{"only_here"}})
	if err != nil || len(ids) != 1 {
		t.Fatalf("delete job: %v %v", ids, err)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 || fe.Skipped != 0 {
		t.Fatalf("delete finish = %+v", fe)
	}
	for i, rel := range same {
		content := fmt.Sprintf("identical %d", i)
		assertFile(t, filepath.Join(L, filepath.FromSlash(rel)), content)
		assertFile(t, filepath.Join(R, filepath.FromSlash(rel)), content)
	}
	for _, rel := range only {
		assertMissing(t, filepath.Join(L, filepath.FromSlash(rel)))
	}
	assertFile(t, filepath.Join(L, "dir", "mod.txt"), "left version")
	assertFile(t, filepath.Join(R, "dir", "mod.txt"), "right")
	assertExists(t, trashedPath("only1.txt"))
	if got := diffRels(f.Manager); fmt.Sprint(got) != "[dir/mod.txt=modified]" {
		t.Fatalf("diff items after delete = %v", got)
	}
}

func TestStartDiffJobMoveCleanupDirs(t *testing.T) {
	f := newDeleteFixture(t)
	L, R := filepath.Join(f.Base, "L"), filepath.Join(f.Base, "R")
	// P exists on both sides; on the left all of its content is new → moved
	// away, so P is removed. K keeps an identical file → stays. Deep: E/F
	// both sides, only E/F/n.txt on the left → E/F and E removed.
	writeAt(t, filepath.Join(L, "P", "q.txt"), "q", diffTestTime)
	mustMkdir(t, filepath.Join(R, "P"))
	writeAt(t, filepath.Join(L, "K", "new.txt"), "n", diffTestTime)
	writeAt(t, filepath.Join(L, "K", "same.txt"), "s", diffTestTime)
	writeAt(t, filepath.Join(R, "K", "same.txt"), "s", diffTestTime)
	writeAt(t, filepath.Join(L, "E", "F", "n.txt"), "nn", diffTestTime)
	mustMkdir(t, filepath.Join(R, "E", "F"))

	v := compareLocal(t, f.Manager, L, R)
	if _, err := f.Manager.StartDiffJob(context.Background(), DiffJobRequest{DiffID: v.ID, Op: "move", Side: DiffSideLeft, Categories: []string{"only_here"}}); err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 || fe.Skipped != 0 {
		t.Fatalf("move finish = %+v", fe)
	}
	assertFile(t, filepath.Join(R, "P", "q.txt"), "q")
	assertFile(t, filepath.Join(R, "K", "new.txt"), "n")
	assertFile(t, filepath.Join(R, "E", "F", "n.txt"), "nn")
	assertMissing(t, filepath.Join(L, "P"))
	assertMissing(t, filepath.Join(L, "E"))
	assertFile(t, filepath.Join(L, "K", "same.txt"), "s")
	assertMissing(t, filepath.Join(L, "K", "new.txt"))
	assertExists(t, L)
	if got := diffRels(f.Manager); len(got) != 0 {
		t.Fatalf("diff items after move = %v", got)
	}
}

func TestStartDiffJobSyncBothWays(t *testing.T) {
	f := newDeleteFixture(t)
	L, R := filepath.Join(f.Base, "L"), filepath.Join(f.Base, "R")
	writeAt(t, filepath.Join(L, "l.txt"), "l", diffTestTime)
	writeAt(t, filepath.Join(R, "sub", "r.txt"), "r", diffTestTime)
	mustMkdir(t, filepath.Join(L, "sub"))
	writeAt(t, filepath.Join(L, "ml.txt"), "left is newer", diffTestTime.Add(time.Hour))
	writeAt(t, filepath.Join(R, "ml.txt"), "old", diffTestTime)
	writeAt(t, filepath.Join(L, "mr.txt"), "old", diffTestTime)
	writeAt(t, filepath.Join(R, "mr.txt"), "right is newer", diffTestTime.Add(time.Hour))

	v := compareLocal(t, f.Manager, L, R)
	if _, err := f.Manager.PreviewDiffJob(DiffJobRequest{DiffID: v.ID, Op: "sync", Categories: []string{"conflict"}}); err == nil {
		t.Fatal("sync with conflict category must be refused")
	}
	ids, err := f.Manager.StartDiffJob(context.Background(), DiffJobRequest{DiffID: v.ID, Op: "sync"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 4 {
		t.Fatalf("sync job ids = %v", ids)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 {
		t.Fatalf("sync finish = %+v", fe)
	}
	assertFile(t, filepath.Join(R, "l.txt"), "l")
	assertFile(t, filepath.Join(L, "sub", "r.txt"), "r")
	assertFile(t, filepath.Join(R, "ml.txt"), "left is newer")
	assertFile(t, filepath.Join(L, "mr.txt"), "right is newer")
	if got := diffRels(f.Manager); len(got) != 0 {
		t.Fatalf("diff items after sync = %v", got)
	}
}

// A folder item that was only partly processed (job cancelled) stays in the
// list, and the list becomes stale: its counts no longer describe the disk.
func TestDiffJobFinishedPartialFolderMakesStale(t *testing.T) {
	f := newDeleteFixture(t)
	L, R := filepath.Join(f.Base, "L"), filepath.Join(f.Base, "R")
	m := f.Manager
	ds := testDiffSet("d1", localRoot(L), localRoot(R), []DiffItem{
		{RelPath: "a.txt", Name: "a.txt", Status: DiffLeftOnly, Left: fileMeta(filepath.Join(L, "a.txt"), 1)},
		{RelPath: "b.txt", Name: "b.txt", Status: DiffLeftOnly, Left: fileMeta(filepath.Join(L, "b.txt"), 1)},
		{RelPath: "D", Name: "D", IsDir: true, Status: DiffLeftOnly, Left: &DiffMeta{FullPath: filepath.Join(L, "D"), IsDir: true}, SubtreeFiles: 2},
	})
	m.installDiffSetForTest(ds)
	m.registerDiffJobForTest("job_x", "d1", OpCopy, DiffSideLeft, []string{"a.txt", "b.txt", "D"})
	q := m.GetQueueDB()
	if err := q.EnqueueJob(TransferJobRecord{ID: "job_x", OpType: "copy", SrcKind: "local", TgtKind: "local", ItemsJSON: "[]", TargetDir: R, Status: "PENDING"}); err != nil {
		t.Fatal(err)
	}
	_ = q.RecordItem("job_x", filepath.Join(L, "a.txt"), R, 1, "COMPLETED", "")
	_ = q.RecordItem("job_x", filepath.Join(L, "b.txt"), R, 1, "FAILED", "boom")
	_ = q.RecordItem("job_x", filepath.Join(L, "D", "one.txt"), filepath.Join(R, "D"), 1, "COMPLETED", "")

	m.diffJobFinished("job_x", "CANCELLED")
	if got := diffRels(m); fmt.Sprint(got) != "[D=left_only b.txt=left_only]" {
		t.Fatalf("items = %v", got)
	}
	if st := m.CurrentDiff().State; st != DiffStateStale {
		t.Fatalf("state = %s, want stale", st)
	}
	for _, it := range m.DiffItems("all", 0, 10).Items {
		if it.LockedBy != "" {
			t.Fatalf("lock kept on %s", it.RelPath)
		}
	}
}

// A new comparison while a diff job (or any other queue job touching the
// roots) is still queued keeps those paths locked, and the job's end makes
// the new list stale (its result is not in it).
func TestDiffLocksSurviveRecompare(t *testing.T) {
	f := newDeleteFixture(t)
	L, R := filepath.Join(f.Base, "L"), filepath.Join(f.Base, "R")
	writeAt(t, filepath.Join(L, "x.txt"), "x", diffTestTime)
	writeAt(t, filepath.Join(L, "y.txt"), "y", diffTestTime)
	writeAt(t, filepath.Join(L, "w.txt"), "w", diffTestTime)
	mustMkdir(t, R)
	v := compareLocal(t, f.Manager, L, R)

	release := blockEngine(t, f)
	defer release()
	if _, err := f.Manager.StartDiffJob(context.Background(), DiffJobRequest{
		DiffID: v.ID, Op: "copy", Side: DiffSideLeft, Categories: []string{"only_here"}, ScopePaths: []string{"x.txt"},
	}); err != nil {
		t.Fatal(err)
	}
	// An ordinary NC copy of y.txt into R, queued behind it.
	if err := f.Manager.StartTransfer(context.Background(), OpCopy, "local", []string{filepath.Join(L, "y.txt")}, "local", R, ConflictSmartSkip, 1, 0); err != nil {
		t.Fatal(err)
	}
	if st := f.Manager.CurrentDiff().State; st != DiffStateStale {
		t.Fatalf("a queue job writing into a root must make the list stale, got %s", st)
	}

	v2 := compareLocal(t, f.Manager, L, R)
	if v2.ID == v.ID {
		t.Fatal("recompare kept the old id")
	}
	p, err := f.Manager.PreviewDiffJob(DiffJobRequest{DiffID: v2.ID, Op: "delete", Side: DiffSideLeft, Categories: []string{"only_here"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.ExcludedLocked != 2 || p.TotalItems != 1 || p.Items[0].RelPath != "w.txt" {
		t.Fatalf("preview after recompare = %+v", p)
	}

	release()
	waitFinished(t, f.Manager, f.Finished)
	assertFile(t, filepath.Join(R, "x.txt"), "x")
	assertFile(t, filepath.Join(R, "y.txt"), "y")
	if st := f.Manager.CurrentDiff().State; st != DiffStateStale {
		t.Fatalf("list after older jobs finished = %s, want stale", st)
	}
	if _, err := f.Manager.StartDiffJob(context.Background(), DiffJobRequest{DiffID: v2.ID, Op: "delete", Side: DiffSideLeft, Categories: []string{"only_here"}}); err == nil {
		t.Fatal("delete on the stale list must be refused")
	}
	assertFile(t, filepath.Join(L, "x.txt"), "x")
	assertFile(t, filepath.Join(L, "y.txt"), "y")
}

// A resumed job record carries the locks of the record it replaces.
func TestDiffJobQueuedHookMovesLocksOnResume(t *testing.T) {
	base := t.TempDir()
	L, R := filepath.Join(base, "L"), filepath.Join(base, "R")
	m := NewManager(nil, nil, nil)
	m.installDiffSetForTest(testDiffSet("d1", localRoot(L), localRoot(R), []DiffItem{
		{RelPath: "a.txt", Name: "a.txt", Status: DiffLeftOnly, Left: fileMeta(filepath.Join(L, "a.txt"), 1)},
	}))
	m.registerDiffJobForTest("job_old", "d1", OpCopy, DiffSideLeft, []string{"a.txt"})
	m.diffJobQueued(TransferJob{ID: "job_new", Op: OpCopy, SrcFs: m.localSource, TgtFs: m.localSource, TargetDir: R,
		ItemsDetail: []QueueItemDetail{{Path: filepath.Join(L, "a.txt")}}}, "job_old")
	if st := m.CurrentDiff().State; st != DiffStateReady {
		t.Fatalf("resume of an own job made the list %s", st)
	}
	if got := m.DiffItems("all", 0, 10).Items[0].LockedBy; got != "job_new" {
		t.Fatalf("LockedBy = %q, want job_new", got)
	}
	m.diffJobFinished("job_old", "CANCELLED") // unknown now: no effect
	if got := m.DiffItems("all", 0, 10).Items[0].LockedBy; got != "job_new" {
		t.Fatalf("LockedBy after old id finished = %q", got)
	}
}

// Cancelling a queued diff job before it ran releases its locks; the list
// stays ready and keeps the items.
func TestDiffJobCancelledInQueueReleasesLocks(t *testing.T) {
	f := newDeleteFixture(t)
	L, R := filepath.Join(f.Base, "L"), filepath.Join(f.Base, "R")
	writeAt(t, filepath.Join(L, "x.txt"), "x", diffTestTime)
	mustMkdir(t, R)
	v := compareLocal(t, f.Manager, L, R)
	release := blockEngine(t, f)
	defer release()
	ids, err := f.Manager.StartDiffJob(context.Background(), DiffJobRequest{DiffID: v.ID, Op: "copy", Side: DiffSideLeft, Categories: []string{"only_here"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Manager.CancelQueueJob(ids[0]); err != nil {
		t.Fatal(err)
	}
	p, err := f.Manager.PreviewDiffJob(DiffJobRequest{DiffID: v.ID, Op: "delete", Side: DiffSideLeft, Categories: []string{"only_here"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.ExcludedLocked != 0 || p.TotalItems != 1 {
		t.Fatalf("preview after cancel = %+v", p)
	}
	release()
	waitFinished(t, f.Manager, f.Finished)
	assertMissing(t, filepath.Join(R, "x.txt"))
	if st := f.Manager.CurrentDiff().State; st != DiffStateReady {
		t.Fatalf("state = %s", st)
	}
}

// One confirm can queue two jobs (new items + overwrite). A skip in the
// first job must still reach the final nc:finished, so the progress card
// does not say plain success.
func TestDiffJobFinishReportsSkippedFromEarlierJob(t *testing.T) {
	f := newDeleteFixture(t)
	L, R := filepath.Join(f.Base, "L"), filepath.Join(f.Base, "R")
	old := diffTestTime
	newer := diffTestTime.Add(time.Hour)
	writeAt(t, filepath.Join(L, "N", "x.txt"), "x", old)
	writeAt(t, filepath.Join(L, "m.txt"), "new longer content", newer)
	writeAt(t, filepath.Join(R, "m.txt"), "old", old)

	v := compareLocal(t, f.Manager, L, R)
	// Changed after the compare: the left-only folder N is skipped (first job).
	writeAt(t, filepath.Join(L, "N", "added.txt"), "added", old)

	ids, err := f.Manager.StartDiffJob(context.Background(), DiffJobRequest{
		DiffID: v.ID, Op: "move", Side: DiffSideLeft,
		Categories: []string{"only_here", "modified_newer_here"}, WorkerCount: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 {
		t.Fatalf("job ids = %v, want a new-items job and an overwrite job", ids)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if fe.Skipped != 1 {
		t.Fatalf("final finish skipped = %d, want 1 (from the first job)", fe.Skipped)
	}
	assertFile(t, filepath.Join(L, "N", "x.txt"), "x")
	assertMissing(t, filepath.Join(R, "N"))
	assertFile(t, filepath.Join(R, "m.txt"), "new longer content")
}

// §12.3 for copies: the source is re-read before it is copied; a file or a
// folder that changed after the compare is skipped, never copied over the
// other side (e.g. a source emptied by mistake right before the confirm).
func TestDiffCopySkipsSourceChangedSinceCompare(t *testing.T) {
	f := newDeleteFixture(t)
	L, R := filepath.Join(f.Base, "L"), filepath.Join(f.Base, "R")
	old := diffTestTime
	newer := diffTestTime.Add(time.Hour)
	writeAt(t, filepath.Join(L, "d.txt"), "d-content", old)
	writeAt(t, filepath.Join(L, "N", "x.txt"), "x", old)
	writeAt(t, filepath.Join(L, "keep.txt"), "keep", old)
	writeAt(t, filepath.Join(L, "m.txt"), "new longer content", newer)
	writeAt(t, filepath.Join(R, "m.txt"), "old", old)

	v := compareLocal(t, f.Manager, L, R)
	logs := captureLogs(f.Manager)
	writeAt(t, filepath.Join(L, "d.txt"), "", old)               // emptied
	writeAt(t, filepath.Join(L, "N", "added.txt"), "added", old) // folder grew
	writeAt(t, filepath.Join(L, "m.txt"), "truncated", newer)    // overwrite source changed

	if _, err := f.Manager.StartDiffJob(context.Background(), DiffJobRequest{
		DiffID: v.ID, Op: "copy", Side: DiffSideLeft,
		Categories: []string{"only_here", "modified_newer_here"}, WorkerCount: 2,
	}); err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 || fe.Skipped != 3 {
		t.Fatalf("finish errors=%v skipped=%d, want 3 skipped", fe.Errors, fe.Skipped)
	}
	assertMissing(t, filepath.Join(R, "d.txt"))
	assertMissing(t, filepath.Join(R, "N"))
	assertFile(t, filepath.Join(R, "m.txt"), "old")
	assertFile(t, filepath.Join(R, "keep.txt"), "keep") // unchanged items still copy
	// Copy never touches the source.
	assertFile(t, filepath.Join(L, "N", "added.txt"), "added")
	// The run's last log line names the skipped items instead of claiming
	// success.
	skippedLine := false
	for _, l := range logs() {
		if strings.Contains(l, "başarıyla tamamlandı") {
			t.Fatalf("a run with skipped items logged success: %s", l)
		}
		if strings.HasPrefix(l, "WARNING") && strings.Contains(l, "öğe atlandı") {
			skippedLine = true
		}
	}
	if !skippedLine {
		t.Fatalf("expected a WARNING line naming the skipped items; logs: %v", logs())
	}
}

// A copy whose target changed after the compare (the source did not) is
// skipped and its log line names the changed target, not the source.
func TestDiffCopySkipLogNamesChangedTarget(t *testing.T) {
	f := newDeleteFixture(t)
	L, R := filepath.Join(f.Base, "L"), filepath.Join(f.Base, "R")
	newer := diffTestTime.Add(time.Hour)
	writeAt(t, filepath.Join(L, "m.txt"), "new longer content", newer)
	writeAt(t, filepath.Join(R, "m.txt"), "old", diffTestTime)

	v := compareLocal(t, f.Manager, L, R)
	logs := captureLogs(f.Manager)
	writeAt(t, filepath.Join(R, "m.txt"), "edited by hand", time.Now())

	if _, err := f.Manager.StartDiffJob(context.Background(), DiffJobRequest{
		DiffID: v.ID, Op: "copy", Side: DiffSideLeft,
		Categories: []string{"modified_newer_here"}, WorkerCount: 1,
	}); err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 || fe.Skipped != 1 {
		t.Fatalf("finish errors=%v skipped=%d, want 1 skipped", fe.Errors, fe.Skipped)
	}
	assertFile(t, filepath.Join(R, "m.txt"), "edited by hand")
	src, tgt := "'"+filepath.Join(L, "m.txt")+"'", "'"+filepath.Join(R, "m.txt")+"'"
	found := false
	for _, l := range logs() {
		if strings.Contains(l, "NCommander: "+src) {
			t.Fatalf("a target-side skip names the source: %s", l)
		}
		if strings.HasPrefix(l, "WARNING") && strings.Contains(l, tgt) && strings.Contains(l, "Hedef") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected a WARNING naming the changed target %s; logs: %v", tgt, logs())
	}
}
