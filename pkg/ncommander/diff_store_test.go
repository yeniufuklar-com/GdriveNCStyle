package ncommander

// Görev 8: tek etkin fark listesi deposu (§7.1), panel işaretleri (§10.1),
// önizleme seçimi (§10.2), kilitler (§12.5) ve eskime (§10.3).

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/config"
)

func ptrTime(t time.Time) *time.Time { return &t }

// testDiffSet elle kurulmuş, hazır (ready) bir fark listesi.
func testDiffSet(id string, left, right DiffRoot, items []DiffItem) *DiffSet {
	return &DiffSet{
		ID:              id,
		CreatedAt:       time.Now(),
		Left:            left,
		Right:           right,
		Profile:         CompareProfile{Name: "strict"},
		Items:           items,
		State:           DiffStateReady,
		Summary:         DiffSummary{Counts: map[DiffStatus]int64{}, Bytes: map[DiffStatus]int64{}},
		ScanErrors:      []ScanError{},
		SameFilesPerDir: map[DiffSide]map[string]int64{DiffSideLeft: {}, DiffSideRight: {}},
		ChildCount:      map[DiffSide]map[string]int64{DiffSideLeft: {}, DiffSideRight: {}},
	}
}

func localRoot(p string) DiffRoot { return DiffRoot{SourceKind: "local", RootPath: p, Display: p} }

func fileMeta(full string, size int64) *DiffMeta {
	return &DiffMeta{FullPath: full, Size: size, Mtime: ptrTime(time.Unix(1700000000, 0))}
}

func TestDiffDirMarks(t *testing.T) {
	base := t.TempDir()
	L, R := filepath.Join(base, "L"), filepath.Join(base, "R")
	m := NewManager(nil, nil, nil)
	m.installDiffSetForTest(testDiffSet("d1", localRoot(L), localRoot(R), []DiffItem{
		{RelPath: "D/new.txt", Name: "new.txt", Status: DiffLeftOnly, NewerSide: "unknown",
			Left: fileMeta(filepath.Join(L, "D", "new.txt"), 3)},
		{RelPath: "only", Name: "only", IsDir: true, Status: DiffRightOnly, NewerSide: "unknown",
			Right: &DiffMeta{FullPath: filepath.Join(R, "only"), IsDir: true}},
		{RelPath: "U", Name: "U", IsDir: true, Status: DiffUnknown, NewerSide: "unknown",
			Left: &DiffMeta{FullPath: filepath.Join(L, "U"), IsDir: true}},
	}))

	got := m.DiffDirMarks(DiffSideLeft, L)
	if len(got) != 2 || got["D"] != "contains" || got["U"] != string(DiffUnknown) {
		t.Fatalf("left root marks = %v, want D:contains U:unknown", got)
	}
	got = m.DiffDirMarks(DiffSideLeft, filepath.Join(L, "D"))
	if len(got) != 1 || got["new.txt"] != string(DiffLeftOnly) {
		t.Fatalf("left D marks = %v, want new.txt:left_only", got)
	}
	got = m.DiffDirMarks(DiffSideRight, R)
	if len(got) != 2 || got["D"] != "contains" || got["only"] != string(DiffRightOnly) {
		t.Fatalf("right root marks = %v", got)
	}
	// The left-only file does not exist on the right: no mark inside D.
	if got = m.DiffDirMarks(DiffSideRight, filepath.Join(R, "D")); len(got) != 0 {
		t.Fatalf("right D marks = %v, want none", got)
	}
	if got = m.DiffDirMarks(DiffSideLeft, filepath.Join(base, "elsewhere")); got == nil || len(got) != 0 {
		t.Fatalf("outside root marks = %v, want empty map", got)
	}
	if got = m.DiffDirMarks(DiffSideLeft, base); len(got) != 0 {
		t.Fatalf("parent of root marks = %v, want empty", got)
	}
	m.ClearDiff()
	if got = m.DiffDirMarks(DiffSideLeft, L); got == nil || len(got) != 0 {
		t.Fatalf("marks after clear = %v", got)
	}
}

// previewSet: sol FTP (kalıcı silme), sağ yerel.
func previewSet(t *testing.T, m *Manager) (*DiffSet, string, string) {
	t.Helper()
	m.RegisterRemoteProfile(config.RemoteServerProfile{ID: "ftp1", Name: "ftp1", Protocol: "ftp", Host: "127.0.0.1", Port: 21})
	L := "/srv/data"
	R := filepath.Join(t.TempDir(), "R")
	ds := testDiffSet("d1", DiffRoot{SourceKind: "profile:ftp1", RootPath: L, Display: L}, localRoot(R), []DiffItem{
		{RelPath: "D", Name: "D", IsDir: true, Status: DiffLeftOnly, NewerSide: "unknown",
			Left: &DiffMeta{FullPath: L + "/D", IsDir: true}, SubtreeFiles: 2, SubtreeDirs: 1, SubtreeBytes: 20},
		{RelPath: "S/a.txt", Name: "a.txt", Status: DiffLeftOnly, NewerSide: "unknown", Left: fileMeta(L+"/S/a.txt", 10)},
		{RelPath: "S/m.txt", Name: "m.txt", Status: DiffModified, NewerSide: "left",
			Left: fileMeta(L+"/S/m.txt", 7), Right: fileMeta(filepath.Join(R, "S", "m.txt"), 5)},
		{RelPath: "r.txt", Name: "r.txt", Status: DiffRightOnly, NewerSide: "unknown", Right: fileMeta(filepath.Join(R, "r.txt"), 4)},
	})
	ds.SameFilesPerDir[DiffSideLeft][""] = 3
	ds.SameFilesPerDir[DiffSideLeft]["S"] = 4
	ds.SameFilesPerDir[DiffSideRight][""] = 3
	ds.SameFilesPerDir[DiffSideRight]["S"] = 4
	m.installDiffSetForTest(ds)
	return ds, L, R
}

func TestPreviewDeleteDefaultsOnlyHere(t *testing.T) {
	m := NewManager(nil, nil, nil)
	_, _, _ = previewSet(t, m)

	p, err := m.PreviewDiffJob(DiffJobRequest{DiffID: "d1", Op: "delete", Side: DiffSideLeft, Categories: []string{"only_here"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.TotalItems != 2 || p.Files != 3 || p.Dirs != 2 || p.Bytes != 30 {
		t.Fatalf("preview counts = items %d files %d dirs %d bytes %d, want 2/3/2/30", p.TotalItems, p.Files, p.Dirs, p.Bytes)
	}
	for _, it := range p.Items {
		if it.Status != DiffLeftOnly {
			t.Fatalf("only_here delete preview contains %s (%s)", it.RelPath, it.Status)
		}
	}
	if p.SameFilesUntouched != 7 {
		t.Fatalf("SameFilesUntouched = %d, want 7", p.SameFilesUntouched)
	}
	if !p.PermanentDelete {
		t.Fatal("FTP delete must be flagged permanent")
	}
	if p.Source.RootPath != "/srv/data" || p.Target.RootPath != "" {
		t.Fatalf("delete preview roots = %+v / %+v", p.Source, p.Target)
	}

	// Scope: only the S folder.
	p, err = m.PreviewDiffJob(DiffJobRequest{DiffID: "d1", Op: "delete", Side: DiffSideLeft, Categories: []string{"only_here"}, ScopePaths: []string{"S"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.TotalItems != 1 || p.Items[0].RelPath != "S/a.txt" || p.SameFilesUntouched != 4 {
		t.Fatalf("scoped preview = %d items %+v same %d", p.TotalItems, p.Items, p.SameFilesUntouched)
	}
	// A scope that only shares a name prefix ("S" vs "Sx") matches nothing.
	p, err = m.PreviewDiffJob(DiffJobRequest{DiffID: "d1", Op: "delete", Side: DiffSideLeft, Categories: []string{"only_here"}, ScopePaths: []string{"Sx"}})
	if err != nil || p.TotalItems != 0 || p.SameFilesUntouched != 0 {
		t.Fatalf("prefix scope preview = %+v, %v", p, err)
	}

	// modified explicitly ticked: this side's copy is deleted.
	p, err = m.PreviewDiffJob(DiffJobRequest{DiffID: "d1", Op: "delete", Side: DiffSideLeft, Categories: []string{"only_here", "modified"}})
	if err != nil || p.TotalItems != 3 {
		t.Fatalf("delete with modified = %+v, %v", p, err)
	}

	// Local side: trash, not permanent.
	p, err = m.PreviewDiffJob(DiffJobRequest{DiffID: "d1", Op: "delete", Side: DiffSideRight, Categories: []string{"only_here"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.PermanentDelete || p.TotalItems != 1 || p.Items[0].RelPath != "r.txt" {
		t.Fatalf("right delete preview = %+v", p)
	}

	// Copy left → right: target is the opposite root.
	p, err = m.PreviewDiffJob(DiffJobRequest{DiffID: "d1", Op: "copy", Side: DiffSideLeft, Categories: []string{"only_here", "modified_newer_here"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.TotalItems != 3 || p.Target.SourceKind != "local" || p.PermanentDelete {
		t.Fatalf("copy preview = %+v", p)
	}
	p, err = m.PreviewDiffJob(DiffJobRequest{DiffID: "d1", Op: "copy", Side: DiffSideLeft, Categories: []string{"modified_newer_there"}})
	if err != nil || p.TotalItems != 0 {
		t.Fatalf("newer_there preview = %+v, %v", p, err)
	}

	// Bad requests.
	for _, req := range []DiffJobRequest{
		{DiffID: "d1", Op: "explode", Side: DiffSideLeft, Categories: []string{"only_here"}},
		{DiffID: "d1", Op: "copy", Side: "up", Categories: []string{"only_here"}},
		{DiffID: "d1", Op: "copy", Side: DiffSideLeft, Categories: []string{"everything"}},
		{DiffID: "d1", Op: "copy", Side: DiffSideLeft},
		{DiffID: "other", Op: "copy", Side: DiffSideLeft, Categories: []string{"only_here"}},
	} {
		if _, err := m.PreviewDiffJob(req); err == nil {
			t.Errorf("preview %+v: want error", req)
		}
	}
}

func TestPreviewExcludesBlockedAndLocked(t *testing.T) {
	base := t.TempDir()
	L, R := filepath.Join(base, "L"), filepath.Join(base, "R")
	m := NewManager(nil, nil, nil)
	m.installDiffSetForTest(testDiffSet("d1", localRoot(L), localRoot(R), []DiffItem{
		{RelPath: "a.txt", Name: "a.txt", Status: DiffLeftOnly, Left: fileMeta(filepath.Join(L, "a.txt"), 1)},
		{RelPath: "b.txt", Name: "b.txt", Status: DiffLeftOnly, Left: fileMeta(filepath.Join(L, "b.txt"), 2)},
		{RelPath: "dup.txt", Name: "dup.txt", Status: DiffDuplicate, Left: fileMeta(filepath.Join(L, "dup.txt"), 3)},
		{RelPath: "U", Name: "U", IsDir: true, Status: DiffUnknown, Left: &DiffMeta{FullPath: filepath.Join(L, "U"), IsDir: true}},
		{RelPath: "nc", Name: "nc", Status: DiffNameConflict, Left: fileMeta(filepath.Join(L, "nc"), 3)},
		{RelPath: "P/x.txt", Name: "x.txt", Status: DiffLeftOnly, Left: fileMeta(filepath.Join(L, "P", "x.txt"), 4)},
		{RelPath: "Q", Name: "Q", IsDir: true, Status: DiffLeftOnly, Left: &DiffMeta{FullPath: filepath.Join(L, "Q"), IsDir: true}, SubtreeFiles: 1},
	}))
	m.lockDiffRels("job_a", []string{"b.txt"})
	m.lockDiffRels("job_b", []string{"P"})       // a folder: blocks the items under it
	m.lockDiffRels("job_c", []string{"Q/z.txt"}) // a descendant: blocks the folder item

	p, err := m.PreviewDiffJob(DiffJobRequest{DiffID: "d1", Op: "delete", Side: DiffSideLeft, Categories: []string{"only_here", "modified", "conflict"}})
	if err != nil {
		t.Fatal(err)
	}
	if p.TotalItems != 1 || p.Items[0].RelPath != "a.txt" {
		t.Fatalf("preview items = %+v", p.Items)
	}
	if p.ExcludedBlocked != 3 || p.ExcludedLocked != 3 {
		t.Fatalf("excluded blocked %d locked %d, want 3/3", p.ExcludedBlocked, p.ExcludedLocked)
	}

	page := m.DiffItems("all", 0, 100)
	owners := map[string]string{}
	for _, it := range page.Items {
		owners[it.RelPath] = it.LockedBy
	}
	if owners["b.txt"] != "job_a" || owners["P/x.txt"] != "job_b" || owners["Q"] != "job_c" || owners["a.txt"] != "" {
		t.Fatalf("LockedBy = %v", owners)
	}
	if page.Total != 7 {
		t.Fatalf("all items total = %d", page.Total)
	}
	if bl := m.DiffItems("blocked", 0, 100); bl.Total != 3 {
		t.Fatalf("blocked filter total = %d", bl.Total)
	}

	// The finish hook releases the job's locks.
	m.diffJobFinished("job_a", "CANCELLED")
	p, _ = m.PreviewDiffJob(DiffJobRequest{DiffID: "d1", Op: "delete", Side: DiffSideLeft, Categories: []string{"only_here"}})
	if p.TotalItems != 2 || p.ExcludedLocked != 2 {
		t.Fatalf("after release: items %d locked %d", p.TotalItems, p.ExcludedLocked)
	}
}

func TestDiffItemsPaging(t *testing.T) {
	base := t.TempDir()
	L, R := filepath.Join(base, "L"), filepath.Join(base, "R")
	var items []DiffItem
	for _, n := range []string{"e", "c", "a", "d", "b"} {
		items = append(items, DiffItem{RelPath: n, Name: n, Status: DiffLeftOnly, Left: fileMeta(filepath.Join(L, n), 1)})
	}
	items = append(items, DiffItem{RelPath: "m", Name: "m", Status: DiffModified, Left: fileMeta(filepath.Join(L, "m"), 1), Right: fileMeta(filepath.Join(R, "m"), 2)})
	m := NewManager(nil, nil, nil)
	if pg := m.DiffItems("all", 0, 10); pg.Total != 0 || pg.Items == nil {
		t.Fatalf("no set page = %+v", pg)
	}
	m.installDiffSetForTest(testDiffSet("d1", localRoot(L), localRoot(R), items))
	pg := m.DiffItems("left_only", 1, 2)
	if pg.Total != 5 || pg.Offset != 1 || len(pg.Items) != 2 || pg.Items[0].RelPath != "b" || pg.Items[1].RelPath != "c" {
		t.Fatalf("page = %+v", pg)
	}
	if pg := m.DiffItems("modified", 0, 10); pg.Total != 1 {
		t.Fatalf("modified page = %+v", pg)
	}
	if pg := m.DiffItems("all", 100, 10); pg.Total != 6 || len(pg.Items) != 0 {
		t.Fatalf("past end page = %+v", pg)
	}
	v := m.CurrentDiff()
	if v == nil || v.ID != "d1" || v.State != DiffStateReady || v.ProfileName != "strict" {
		t.Fatalf("view = %+v", v)
	}
}

func TestStartDiffJobRejectsStale(t *testing.T) {
	base := t.TempDir()
	L, R := filepath.Join(base, "L"), filepath.Join(base, "R")
	var events []string
	m := NewManager(nil, nil, func(ev string, data interface{}) {
		if ev == "nc:diff_changed" {
			events = append(events, data.(map[string]interface{})["state"].(string))
		}
	})
	m.installDiffSetForTest(testDiffSet("d1", localRoot(L), localRoot(R), []DiffItem{
		{RelPath: "a.txt", Name: "a.txt", Status: DiffLeftOnly, Left: fileMeta(filepath.Join(L, "a.txt"), 1)},
	}))
	req := DiffJobRequest{DiffID: "d1", Op: "copy", Side: DiffSideLeft, Categories: []string{"only_here"}}

	// Mutations elsewhere keep the list ready.
	m.NoteMutation("local", filepath.Join(base, "Lx", "f.txt")) // name prefix only
	m.NoteMutation("local", filepath.Join(base, "other.txt"))
	m.NoteMutation("gdrive", filepath.Join(L, "a.txt")) // another source
	m.NoteMutation("local", "")
	if st := m.CurrentDiff().State; st != DiffStateReady {
		t.Fatalf("state after unrelated mutations = %s", st)
	}
	if _, err := m.StartDiffJob(t.Context(), DiffJobRequest{DiffID: "old", Op: "copy", Side: DiffSideLeft, Categories: []string{"only_here"}}); err == nil || !strings.Contains(err.Error(), "eski") {
		t.Fatalf("mismatched DiffID: err = %v", err)
	}

	m.NoteMutation("LOCAL", filepath.Join(R, "sub", "new.txt"))
	if st := m.CurrentDiff().State; st != DiffStateStale {
		t.Fatalf("state after mutation under right root = %s", st)
	}
	if len(events) == 0 || events[len(events)-1] != string(DiffStateStale) {
		t.Fatalf("nc:diff_changed events = %v", events)
	}
	if _, err := m.StartDiffJob(t.Context(), req); err == nil || !strings.Contains(err.Error(), "eski") {
		t.Fatalf("stale StartDiffJob: err = %v", err)
	}
	if _, err := m.PreviewDiffJob(req); err == nil {
		t.Fatal("stale preview must fail")
	}

	// An ancestor of a root (e.g. its parent renamed) also makes it stale.
	m.installDiffSetForTest(testDiffSet("d2", localRoot(L), localRoot(R), nil))
	m.NoteMutation("local", base)
	if st := m.CurrentDiff().State; st != DiffStateStale {
		t.Fatalf("state after ancestor mutation = %s", st)
	}
}

func TestNoteMutationWindowsPathsCaseInsensitive(t *testing.T) {
	m := NewManager(nil, nil, nil)
	m.installDiffSetForTest(testDiffSet("d1", localRoot(`C:\Veri`), localRoot(`D:\Yedek`), nil))
	m.NoteMutation("local", `C:\VeriX\a.txt`)
	if st := m.CurrentDiff().State; st != DiffStateReady {
		t.Fatalf("prefix-only path made it %s", st)
	}
	m.NoteMutation("local", `c:\veri\Alt\b.txt`)
	if st := m.CurrentDiff().State; st != DiffStateStale {
		t.Fatalf("case-different Windows path: state %s", st)
	}
}

// installDiffSetForTest ds'yi etkin set yapar (karşılaştırma yapmadan).
func (m *Manager) installDiffSetForTest(ds *DiffSet) {
	m.diff.mu.Lock()
	m.installDiffSetLocked(ds)
	m.diff.mu.Unlock()
}

// lockDiffRels jobID'yi rels yollarını kilitleyen bir iş olarak kaydeder.
func (m *Manager) lockDiffRels(jobID string, rels []string) {
	s := &m.diff
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.jobs == nil {
		s.jobs = map[string]*diffJob{}
	}
	s.jobs[jobID] = &diffJob{id: jobID, setID: s.set.ID}
	for _, r := range rels {
		s.locks[r] = jobID
	}
	s.rebuildLockAncLocked()
}

// registerDiffJobForTest setin rels öğelerinden (from tarafı) bir fark
// listesi işi kaydeder.
func (m *Manager) registerDiffJobForTest(jobID, setID string, op OperationType, from DiffSide, rels []string) {
	s := &m.diff
	s.mu.Lock()
	defer s.mu.Unlock()
	sp := diffJobSpec{op: op, from: from}
	for _, r := range rels {
		it := &s.set.Items[s.index[r]]
		sp.details = append(sp.details, QueueItemDetail{Path: diffMetaFor(it, from).FullPath, IsDir: it.IsDir, RelTarget: diffParent(r)})
		sp.rels = append(sp.rels, r)
	}
	m.registerDiffJobLocked(jobID, sp, diffRootOf(s.set, from), diffRootOf(s.set, from.Other()))
	s.jobs[jobID].setID = setID
	s.rebuildLockAncLocked()
}

// A narrowed scope reports each category's count inside the scope, whatever
// the ticked categories, so the dialog's checkboxes match its summary.
func TestPreviewScopeCountsFollowScope(t *testing.T) {
	m := NewManager(nil, nil, nil)
	_, _, _ = previewSet(t, m)

	p, err := m.PreviewDiffJob(DiffJobRequest{DiffID: "d1", Op: "copy", Side: DiffSideLeft, Categories: []string{"only_here"}, ScopePaths: []string{"S"}})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"only_here": 1, "modified": 1, "modified_newer_here": 1, "modified_newer_there": 0, "conflict": 0}
	for k, v := range want {
		if got, ok := p.ScopeCounts[k]; !ok || got != v {
			t.Fatalf("ScopeCounts[%s] = %d (present %v), want %d; all %v", k, got, ok, v, p.ScopeCounts)
		}
	}

	// A scope with no diffs (an identical file): every count is 0.
	p, err = m.PreviewDiffJob(DiffJobRequest{DiffID: "d1", Op: "copy", Side: DiffSideLeft, Categories: []string{"only_here"}, ScopePaths: []string{"same.txt"}})
	if err != nil || p.TotalItems != 0 || p.ScopeCounts == nil || p.ScopeCounts["only_here"] != 0 {
		t.Fatalf("empty scope preview = %+v, %v", p, err)
	}

	// Whole list: no scope counts (the dialog uses the diff summary).
	p, err = m.PreviewDiffJob(DiffJobRequest{DiffID: "d1", Op: "copy", Side: DiffSideLeft, Categories: []string{"only_here"}})
	if err != nil || p.ScopeCounts != nil {
		t.Fatalf("whole-list ScopeCounts = %v, %v", p.ScopeCounts, err)
	}
}
