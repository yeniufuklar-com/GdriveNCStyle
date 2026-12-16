package ncommander

// Görev 8 düzeltme turu 1: yeniden karşılaştırma sırasında biten iş, hedefte
// NFD adlar, Drive hesap kimliği, klasör öğesi içindeki seçim, süzgeç.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"
)

func setAfterScanHook(t *testing.T, fn func()) {
	t.Helper()
	testHookAfterDiffScan.Store(&fn)
	t.Cleanup(func() { testHookAfterDiffScan.Store(nil) })
}

// Critical 1: a job that was queued before a re-compare and finishes while
// the scan runs (the scanner saw the old state) must leave the new list
// stale, never ready with the copied file still "left only" (anti-goal 1).
func TestDiffJobFinishDuringRecompareMarksStale(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start func(t *testing.T, f deleteFixture, v *DiffSetView, L, R string)
	}{
		{"diff_job", func(t *testing.T, f deleteFixture, v *DiffSetView, L, R string) {
			if _, err := f.Manager.StartDiffJob(context.Background(), DiffJobRequest{
				DiffID: v.ID, Op: "copy", Side: DiffSideLeft, Categories: []string{"only_here"}, ScopePaths: []string{"a.txt"},
			}); err != nil {
				t.Fatal(err)
			}
		}},
		{"nc_copy", func(t *testing.T, f deleteFixture, v *DiffSetView, L, R string) {
			if err := f.Manager.StartTransfer(context.Background(), OpCopy, "local", []string{filepath.Join(L, "a.txt")}, "local", R, ConflictSmartSkip, 1, 0); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDeleteFixture(t)
			L, R := filepath.Join(f.Base, "L"), filepath.Join(f.Base, "R")
			writeAt(t, filepath.Join(L, "a.txt"), "a", diffTestTime)
			writeAt(t, filepath.Join(L, "b.txt"), "b", diffTestTime)
			mustMkdir(t, R)
			v := compareLocal(t, f.Manager, L, R)

			release := blockEngine(t, f)
			defer release()
			tc.start(t, f, v, L, R)

			// The copy lands after both sides were scanned, before the result
			// is installed.
			setAfterScanHook(t, func() {
				release()
				waitFinished(t, f.Manager, f.Finished)
			})
			v2, err := f.Manager.StartDiffCompare(context.Background(), DiffCompareRequest{LeftKind: "local", LeftPath: L, RightKind: "local", RightPath: R})
			if err != nil {
				t.Fatal(err)
			}
			assertFile(t, filepath.Join(R, "a.txt"), "a")
			if v2.State != DiffStateStale {
				t.Fatalf("list after a job finished during the scan = %s, want stale", v2.State)
			}
			if _, err := f.Manager.StartDiffJob(context.Background(), DiffJobRequest{DiffID: v2.ID, Op: "delete", Side: DiffSideLeft, Categories: []string{"only_here"}}); err == nil {
				t.Fatal("delete on the stale list must be refused")
			}
			assertFile(t, filepath.Join(L, "a.txt"), "a")
		})
	}
}

// A job that is still running when the scan ends stays locked in the new
// list (no false stale for unrelated finishes is required, only safety).
func TestDiffCompareJobsOnlyCountTouchingJobs(t *testing.T) {
	f := newDeleteFixture(t)
	L, R := filepath.Join(f.Base, "L"), filepath.Join(f.Base, "R")
	writeAt(t, filepath.Join(L, "a.txt"), "a", diffTestTime)
	mustMkdir(t, R)
	release := blockEngine(t, f) // the blocker deletes outside both roots
	setAfterScanHook(t, func() {
		release()
		waitFinished(t, f.Manager, f.Finished)
	})
	v := compareLocal(t, f.Manager, L, R)
	if v.State != DiffStateReady {
		t.Fatalf("an unrelated job finishing during the scan made the list %s", v.State)
	}
}

// Important 2: the target side keeps its own (NFD) folder and file names.
func TestDiffJobKeepsNFDTargetParent(t *testing.T) {
	f := newDeleteFixture(t)
	L, R := filepath.Join(f.Base, "L"), filepath.Join(f.Base, "R")
	dirNFC, dirNFD := norm.NFC.String("Çalışma"), norm.NFD.String("Çalışma")
	fileNFC, fileNFD := norm.NFC.String("müzik.txt"), norm.NFD.String("müzik.txt")
	if dirNFC == dirNFD || fileNFC == fileNFD {
		t.Fatal("test names must differ between NFC and NFD")
	}
	writeAt(t, filepath.Join(L, dirNFC, "yeni.txt"), "new", diffTestTime)
	writeAt(t, filepath.Join(L, dirNFC, fileNFC), "left is newer", diffTestTime.Add(time.Hour))
	writeAt(t, filepath.Join(L, dirNFC, "alt", "derin.txt"), "deep", diffTestTime)
	writeAt(t, filepath.Join(R, dirNFD, fileNFD), "old", diffTestTime)
	// Does this file system keep NFC and NFD names apart? (macOS may not.)
	if _, err := os.Stat(filepath.Join(R, dirNFC)); err == nil {
		t.Skip("file system normalizes names; NFC/NFD siblings cannot occur")
	}

	v := compareLocal(t, f.Manager, L, R)
	if got := diffRels(f.Manager); len(got) != 3 {
		t.Fatalf("diff items = %v", got)
	}
	ids, err := f.Manager.StartDiffJob(context.Background(), DiffJobRequest{
		DiffID: v.ID, Op: "copy", Side: DiffSideLeft, Categories: []string{"only_here", "modified_newer_here"},
	})
	if err != nil || len(ids) != 2 {
		t.Fatalf("jobs %v, %v", ids, err)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 || fe.Skipped != 0 {
		t.Fatalf("finish = %+v", fe)
	}
	names := func(dir string) []string {
		es, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range es {
			out = append(out, e.Name())
		}
		return out
	}
	if got := names(R); len(got) != 1 || got[0] != dirNFD {
		t.Fatalf("R holds %q, want only the NFD folder (no NFC sibling)", got)
	}
	got := names(filepath.Join(R, dirNFD))
	want := map[string]bool{fileNFD: true, "yeni.txt": true, "alt": true}
	if len(got) != len(want) {
		t.Fatalf("R/%s holds %q", dirNFD, got)
	}
	for _, n := range got {
		if !want[n] {
			t.Fatalf("R/%s holds unexpected %q (all: %q)", dirNFD, n, got)
		}
	}
	assertFile(t, filepath.Join(R, dirNFD, fileNFD), "left is newer")
	assertFile(t, filepath.Join(R, dirNFD, "alt", "derin.txt"), "deep")
	if got := diffRels(f.Manager); len(got) != 0 {
		t.Fatalf("diff items after copy = %v", got)
	}
}

func TestDiffNewItemRelTargetUsesSourceNamesBelowTarget(t *testing.T) {
	set := testDiffSet("d1", localRoot("/L"), localRoot("/R"), nil)
	set.DirPaths = map[DiffSide]map[string]string{
		DiffSideLeft:  {"A": "/L/A", "A/B": "/L/A/B"},
		DiffSideRight: {"A": "/R/" + norm.NFD.String("A")},
	}
	got, err := diffNewItemRelTarget(set, DiffSideLeft, diffTargetSide{side: DiffSideRight, kind: SourceLocal, root: "/R"}, "A/B/x.txt")
	if err != nil || got != "A/B" {
		t.Fatalf("rel target = %q, %v", got, err)
	}
	set.DirPaths[DiffSideRight]["A"] = "/R/" + norm.NFD.String("Ä")
	set.DirPaths[DiffSideLeft]["A"] = "/L/Ä"
	got, _ = diffNewItemRelTarget(set, DiffSideLeft, diffTargetSide{side: DiffSideRight, kind: SourceLocal, root: "/R"}, "A/x.txt")
	if got != norm.NFD.String("Ä") {
		t.Fatalf("rel target = %q, want the target's NFD name", got)
	}
	// No dir map (hand-built set): the NFC relative path.
	set.DirPaths = nil
	if got, _ = diffNewItemRelTarget(set, DiffSideLeft, diffTargetSide{side: DiffSideRight, kind: SourceLocal, root: "/R"}, "A/B/x.txt"); got != "A/B" {
		t.Fatalf("fallback rel target = %q", got)
	}
}

// M4: "gdrive" (default account) and "gdrive:<id>" are the same Drive.
func TestDiffSameDriveAccountIdentity(t *testing.T) {
	for _, tc := range []struct {
		def  string
		want DiffState
	}{{"ACC1", DiffStateStale}, {"other", DiffStateReady}, {"", DiffStateReady}} {
		m := NewManager(nil, nil, nil)
		acc := m.RegisterGDriveAccount("acc1", "a@example.test", nil)
		m.SetDefaultGDriveAccountResolver(func() string { return tc.def })
		if got := m.sameSource(m.gdriveSource, acc); got != (tc.want == DiffStateStale) {
			t.Fatalf("default %q: sameSource = %v", tc.def, got)
		}
		m.installDiffSetForTest(testDiffSet("d1", DiffRoot{SourceKind: "gdrive", RootPath: "/A"}, localRoot(t.TempDir()), nil))
		m.NoteMutation("gdrive:acc1", "/A/x.txt")
		if st := m.CurrentDiff().State; st != tc.want {
			t.Fatalf("default account %q: state %s, want %s", tc.def, st, tc.want)
		}
	}
}

// M5: a selection inside a one-sided folder item is not widened silently.
func TestPreviewScopeInsideFolderItem(t *testing.T) {
	base := t.TempDir()
	L, R := filepath.Join(base, "L"), filepath.Join(base, "R")
	m := NewManager(nil, nil, nil)
	m.installDiffSetForTest(testDiffSet("d1", localRoot(L), localRoot(R), []DiffItem{
		{RelPath: "N", Name: "N", IsDir: true, Status: DiffLeftOnly, Left: &DiffMeta{FullPath: filepath.Join(L, "N"), IsDir: true}, SubtreeFiles: 2},
		{RelPath: "U", Name: "U", IsDir: true, Status: DiffUnknown, Left: &DiffMeta{FullPath: filepath.Join(L, "U"), IsDir: true}},
	}))
	_, err := m.PreviewDiffJob(DiffJobRequest{DiffID: "d1", Op: "delete", Side: DiffSideLeft, Categories: []string{"only_here"}, ScopePaths: []string{"N/sub/x.txt"}})
	if !errors.Is(err, ErrDiffScopeInsideItem) || !strings.Contains(err.Error(), "'N'") {
		t.Fatalf("err = %v", err)
	}
	if _, err := m.StartDiffJob(context.Background(), DiffJobRequest{DiffID: "d1", Op: "delete", Side: DiffSideLeft, Categories: []string{"only_here"}, ScopePaths: []string{"N/x.txt"}}); !errors.Is(err, ErrDiffScopeInsideItem) {
		t.Fatalf("start err = %v", err)
	}
	p, err := m.PreviewDiffJob(DiffJobRequest{DiffID: "d1", Op: "delete", Side: DiffSideLeft, Categories: []string{"only_here"}, ScopePaths: []string{"U/y.txt"}})
	if err != nil || p.TotalItems != 0 || p.ExcludedBlocked != 1 {
		t.Fatalf("scope inside a blocked folder = %+v, %v", p, err)
	}
}

// M7: an unknown filter answers an empty page and is logged once.
func TestDiffItemsUnknownFilterLogsOnce(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	m := NewManager(nil, func(level, msg string) {
		mu.Lock()
		lines = append(lines, level+" "+msg)
		mu.Unlock()
	}, nil)
	m.installDiffSetForTest(testDiffSet("d1", localRoot("/L"), localRoot("/R"), []DiffItem{
		{RelPath: "a", Name: "a", Status: DiffLeftOnly, Left: fileMeta("/L/a", 1)},
	}))
	for i := 0; i < 2; i++ {
		if pg := m.DiffItems("weird", 0, 10); pg.Total != 0 || pg.Items == nil {
			t.Fatalf("page = %+v", pg)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	n := 0
	for _, l := range lines {
		if strings.HasPrefix(l, "WARNING") && strings.Contains(l, "weird") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("warnings = %d (%v)", n, lines)
	}
}

// M7: sync counts the untouched identical files of the scope once.
func TestPreviewSyncSameFilesUntouched(t *testing.T) {
	m := NewManager(nil, nil, nil)
	ds := testDiffSet("d1", localRoot("/L"), localRoot("/R"), []DiffItem{
		{RelPath: "S/a", Name: "a", Status: DiffLeftOnly, Left: fileMeta("/L/S/a", 1)},
	})
	ds.SameFilesPerDir[DiffSideLeft]["S"] = 3
	ds.SameFilesPerDir[DiffSideRight]["S"] = 3
	ds.SameFilesPerDir[DiffSideLeft]["T"] = 2
	ds.SameFilesPerDir[DiffSideRight]["T"] = 2
	m.installDiffSetForTest(ds)
	p, err := m.PreviewDiffJob(DiffJobRequest{DiffID: "d1", Op: "sync"})
	if err != nil || p.SameFilesUntouched != 5 || p.TotalItems != 1 {
		t.Fatalf("sync preview = %+v, %v", p, err)
	}
	p, err = m.PreviewDiffJob(DiffJobRequest{DiffID: "d1", Op: "sync", ScopePaths: []string{"T"}})
	if err != nil || p.SameFilesUntouched != 2 || p.TotalItems != 0 {
		t.Fatalf("scoped sync preview = %+v, %v", p, err)
	}
}

// M6/M7: the cleared event uses the DiffStateCleared constant.
func TestClearDiffEmitsCleared(t *testing.T) {
	var states []string
	m := NewManager(nil, nil, func(ev string, data interface{}) {
		if ev == "nc:diff_changed" {
			states = append(states, data.(map[string]interface{})["state"].(string))
		}
	})
	m.installDiffSetForTest(testDiffSet("d1", localRoot("/L"), localRoot("/R"), nil))
	m.ClearDiff()
	if len(states) != 1 || states[0] != string(DiffStateCleared) || m.CurrentDiff() != nil {
		t.Fatalf("states = %v", states)
	}
}

// Fix round 2: TargetName is a single name segment; a job with a path-like
// one is rejected before it is queued.
func TestStartTransferDetailedRejectsBadTargetName(t *testing.T) {
	f := newDetailedFixture(t)
	for _, bad := range []string{"../x", "a/b", `a\b`, "..", ".", " x", "x ", "a\x00b"} {
		d := []QueueItemDetail{{Path: filepath.Join(f.Src, "d.txt"), Name: "d.txt", TargetName: bad}}
		if id, err := f.Manager.StartTransferDetailed(context.Background(), OpCopy, "local", d, "local", f.Tgt, ConflictOverwrite, 1, 0, "diff_1", nil); err == nil {
			t.Fatalf("TargetName %q accepted (job %s)", bad, id)
		}
	}
	for _, good := range []string{"", "x.txt", norm.NFD.String("müzik.txt")} {
		if !validTargetName(good) {
			t.Fatalf("validTargetName(%q) = false", good)
		}
	}
	if jobs, _ := f.Manager.GetQueueDB().GetQueueJobs(); len(jobs) != 0 {
		t.Fatalf("rejected jobs were queued: %d", len(jobs))
	}
}

// Fix round 2: a tampered stored detail (engine entry, no Manager check)
// never joins a path-like TargetName: the source name is used and the bad
// name is logged once.
func TestEngineIgnoresTamperedTargetName(t *testing.T) {
	f := newDetailedFixture(t)
	logs := captureLogs(f.Manager)
	details := []QueueItemDetail{
		{Path: filepath.Join(f.Src, "d.txt"), Name: "d.txt", TargetName: "../evil.txt"},
		{Path: filepath.Join(f.Src, "a", "b", "c.txt"), Name: "c.txt", RelTarget: "a/b", TargetName: "../evil.txt"},
	}
	if _, err := f.Manager.transferEngine.startTransferDetails(context.Background(), OpCopy, f.Manager.localSource, details,
		f.Manager.localSource, f.Tgt, ConflictSmartSkip, 1, 0, nil, "", "", nil); err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 {
		t.Fatalf("finish = %+v", fe)
	}
	assertFile(t, filepath.Join(f.Tgt, "d.txt"), "d-content")
	assertFile(t, filepath.Join(f.Tgt, "a", "b", "c.txt"), "c-content")
	assertMissing(t, filepath.Join(f.Base, "evil.txt"))
	assertMissing(t, filepath.Join(f.Tgt, "evil.txt"))
	assertMissing(t, filepath.Join(f.Tgt, "a", "evil.txt"))
	n := 0
	for _, l := range logs() {
		if strings.HasPrefix(l, "WARNING") && strings.Contains(l, "evil.txt") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("bad target name warnings = %d, want 1 (%v)", n, logs())
	}
}
