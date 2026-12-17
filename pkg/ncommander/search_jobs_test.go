package ncommander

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

// searchLocal runs a local search under root and waits for it.
func searchLocal(t *testing.T, m *Manager, root, query string, includeDirs bool) *SearchSetView {
	t.Helper()
	if _, err := m.StartSearch(context.Background(), SearchRequest{SourceKind: "local", RootPath: root, Query: query, IncludeDirs: includeDirs}); err != nil {
		t.Fatalf("StartSearch: %v", err)
	}
	v := waitSearch(t, m)
	if v.State != SearchDone {
		t.Fatalf("search state = %s (%s)", v.State, v.Error)
	}
	return v
}

// searchIDsByRel maps RelPath -> item ID of the current search.
func searchIDsByRel(m *Manager) map[string]int64 {
	m.search.mu.Lock()
	defer m.search.mu.Unlock()
	out := map[string]int64{}
	for _, it := range m.search.itemsLocked() {
		out[it.RelPath] = it.ID
	}
	return out
}

func searchOpState(m *Manager, id int64) string {
	m.search.mu.Lock()
	defer m.search.mu.Unlock()
	if it := m.search.itemLocked(id); it != nil {
		return it.OpState
	}
	return "<missing>"
}

// waitOpState polls until item id reaches want (the finish hook runs on the
// engine goroutine, right around the finish event).
func waitOpState(t *testing.T, m *Manager, id int64, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for searchOpState(m, id) != want {
		if time.Now().After(deadline) {
			t.Fatalf("item %d op state = %q, want %q", id, searchOpState(m, id), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSearchJob_KeepTreeTargets(t *testing.T) {
	f := newDeleteFixture(t)
	writeAt(t, filepath.Join(f.Src, "Tatil", "2023", "a.jpg"), "A", diffTestTime)
	writeAt(t, filepath.Join(f.Src, "Is", "b.jpg"), "B", diffTestTime)
	writeAt(t, filepath.Join(f.Src, "Is", "c.txt"), "C", diffTestTime)
	T := filepath.Join(f.Base, "T")
	mustMkdir(t, T)
	v := searchLocal(t, f.Manager, f.Src, "*.jpg", false)
	ids := searchIDsByRel(f.Manager)

	req := SearchJobRequest{SearchID: v.ID, Op: "copy", IDs: []int64{ids["Tatil/2023/a.jpg"], ids["Is/b.jpg"]},
		Layout: "keep_tree", TargetKind: "local", TargetPath: T}
	p, err := f.Manager.PreviewSearchJob(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if p.Files != 2 || p.Dirs != 0 || p.Bytes != 2 || p.Renamed != 0 || p.SkippedSelf != 0 || len(p.Items) != 2 {
		t.Fatalf("preview = %+v", p)
	}
	jobIDs, err := f.Manager.StartSearchJob(context.Background(), req)
	if err != nil || len(jobIDs) != 1 {
		t.Fatalf("StartSearchJob = %v, %v", jobIDs, err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) > 0 {
		t.Fatalf("finish = %+v", fe)
	}
	assertFile(t, filepath.Join(T, "Tatil", "2023", "a.jpg"), "A")
	assertFile(t, filepath.Join(T, "Is", "b.jpg"), "B")
	assertMissing(t, filepath.Join(T, "Is", "c.txt"))
	assertMissing(t, filepath.Join(T, "a.jpg"))
	assertFile(t, filepath.Join(f.Src, "Is", "b.jpg"), "B") // copy keeps sources
	waitOpState(t, f.Manager, ids["Is/b.jpg"], SearchOpCopied)
	waitOpState(t, f.Manager, ids["Tatil/2023/a.jpg"], SearchOpCopied)
}

func TestSearchJob_FlattenRenamesWithinJob(t *testing.T) {
	f := newDeleteFixture(t)
	writeAt(t, filepath.Join(f.Src, "x", "a.jpg"), "X", diffTestTime)
	writeAt(t, filepath.Join(f.Src, "y", "a.jpg"), "Y", diffTestTime)
	T := filepath.Join(f.Base, "T")
	writeAt(t, filepath.Join(T, "a.jpg"), "existing", diffTestTime)
	v := searchLocal(t, f.Manager, f.Src, "*.jpg", false)
	ids := searchIDsByRel(f.Manager)

	req := SearchJobRequest{SearchID: v.ID, Op: "copy", IDs: []int64{ids["x/a.jpg"], ids["y/a.jpg"]},
		Layout: "flatten", TargetKind: "local", TargetPath: T}
	p, err := f.Manager.PreviewSearchJob(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if p.Renamed != 2 || p.Files != 2 {
		t.Fatalf("preview = %+v, want 2 renamed files", p)
	}
	if _, err := f.Manager.StartSearchJob(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) > 0 {
		t.Fatalf("finish = %+v", fe)
	}
	assertFile(t, filepath.Join(T, "a.jpg"), "existing")
	got := map[string]bool{}
	for _, n := range []string{"a (2).jpg", "a (3).jpg"} {
		b, err := os.ReadFile(filepath.Join(T, n))
		if err != nil {
			t.Fatalf("%s missing: %v", n, err)
		}
		got[string(b)] = true
	}
	if !got["X"] || !got["Y"] {
		t.Fatalf("renamed copies = %v, want X and Y", got)
	}
	assertMissing(t, filepath.Join(T, "x"))
}

func TestSearchJob_FolderWithChildDeduped(t *testing.T) {
	f := newDeleteFixture(t)
	writeAt(t, filepath.Join(f.Src, "x", "a.jpg"), "X", diffTestTime)
	writeAt(t, filepath.Join(f.Src, "b.jpg"), "B", diffTestTime)
	T := filepath.Join(f.Base, "T")
	mustMkdir(t, T)
	v := searchLocal(t, f.Manager, f.Src, "x, *.jpg", true)
	ids := searchIDsByRel(f.Manager)
	req := SearchJobRequest{SearchID: v.ID, Op: "copy", IDs: []int64{ids["x"], ids["x/a.jpg"], ids["b.jpg"]},
		Layout: "keep_tree", TargetKind: "local", TargetPath: T}
	p, err := f.Manager.PreviewSearchJob(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if p.Dirs != 1 || p.Files != 1 || len(p.Items) != 2 {
		t.Fatalf("preview = %+v, want folder x and b.jpg only", p)
	}
	for _, it := range p.Items {
		if it.RelPath == "x/a.jpg" {
			t.Fatal("a child of a selected folder must not be queued twice")
		}
	}
}

func TestSearchJob_FolderInFlattenStaysFolder(t *testing.T) {
	f := newDeleteFixture(t)
	writeAt(t, filepath.Join(f.Src, "deep", "x", "a.jpg"), "X", diffTestTime)
	writeAt(t, filepath.Join(f.Src, "deep", "x", "sub", "b.txt"), "S", diffTestTime)
	T := filepath.Join(f.Base, "T")
	mustMkdir(t, T)
	v := searchLocal(t, f.Manager, f.Src, "x", true)
	ids := searchIDsByRel(f.Manager)
	req := SearchJobRequest{SearchID: v.ID, Op: "copy", IDs: []int64{ids["deep/x"]}, Layout: "flatten", TargetKind: "local", TargetPath: T}
	if _, err := f.Manager.StartSearchJob(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) > 0 {
		t.Fatalf("finish = %+v", fe)
	}
	assertFile(t, filepath.Join(T, "x", "a.jpg"), "X")
	assertFile(t, filepath.Join(T, "x", "sub", "b.txt"), "S")
	assertMissing(t, filepath.Join(T, "deep"))
}

func TestSearchJob_MoveOntoSelfSkipped(t *testing.T) {
	f := newDeleteFixture(t)
	writeAt(t, filepath.Join(f.Src, "a.jpg"), "A", diffTestTime)
	writeAt(t, filepath.Join(f.Src, "s", "b.jpg"), "B", diffTestTime)
	v := searchLocal(t, f.Manager, f.Src, "*.jpg", false)
	ids := searchIDsByRel(f.Manager)
	all := []int64{ids["a.jpg"], ids["s/b.jpg"]}

	// keep_tree into the search root itself: every item is already in place.
	req := SearchJobRequest{SearchID: v.ID, Op: "move", IDs: all, Layout: "keep_tree", TargetKind: "local", TargetPath: f.Src}
	p, err := f.Manager.PreviewSearchJob(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if p.SkippedSelf != 2 || p.Files != 0 {
		t.Fatalf("preview = %+v, want both skipped as self", p)
	}
	if _, err := f.Manager.StartSearchJob(context.Background(), req); err == nil {
		t.Fatal("a job with nothing left to do must be refused")
	}
	// flatten into the root: a.jpg is already there, s/b.jpg moves up.
	req.Layout = "flatten"
	p, err = f.Manager.PreviewSearchJob(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if p.SkippedSelf != 1 || p.Files != 1 || p.Renamed != 0 {
		t.Fatalf("flatten preview = %+v, want a.jpg skipped and b.jpg moved without rename", p)
	}
	assertFile(t, filepath.Join(f.Src, "a.jpg"), "A")
}

func TestSearchJob_DeleteMarksDeleted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("yerel çöp testi Geri Dönüşüm Kutusu'na yazardı")
	}
	f := newDeleteFixture(t)
	writeAt(t, filepath.Join(f.Src, "k", "del.jpg"), "D", diffTestTime)
	writeAt(t, filepath.Join(f.Src, "keep.jpg"), "K", diffTestTime)
	v := searchLocal(t, f.Manager, f.Src, "*.jpg", false)
	ids := searchIDsByRel(f.Manager)
	req := SearchJobRequest{SearchID: v.ID, Op: "delete", IDs: []int64{ids["k/del.jpg"]}}
	p, err := f.Manager.PreviewSearchJob(context.Background(), req)
	if err != nil || p.Files != 1 || p.PermanentDelete {
		t.Fatalf("preview = %+v, %v", p, err)
	}
	if _, err := f.Manager.StartSearchJob(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) > 0 {
		t.Fatalf("finish = %+v", fe)
	}
	assertMissing(t, filepath.Join(f.Src, "k", "del.jpg"))
	assertFile(t, filepath.Join(f.Src, "keep.jpg"), "K")
	waitOpState(t, f.Manager, ids["k/del.jpg"], SearchOpDeleted)
	if s := searchOpState(f.Manager, ids["keep.jpg"]); s != SearchOpNone {
		t.Fatalf("untouched item op state = %q", s)
	}
}

func TestSearchJob_FinishAfterNewSearchIgnored(t *testing.T) {
	m := NewManager(nil, nil, nil)
	m.search.mu.Lock()
	m.search.set = &searchSet{id: "new", items: []SearchItem{{ID: 1, RelPath: "a.jpg", FullPath: "/x/a.jpg"}}}
	m.search.jobs = map[string]*searchJob{"job1": {setID: "old", op: OpCopy, ids: []int64{1}, paths: []string{"/x/a.jpg"}}}
	m.search.mu.Unlock()
	m.searchJobFinished("job1", "COMPLETED")
	if s := searchOpState(m, 1); s != SearchOpNone {
		t.Fatalf("op state = %q: a job of an earlier search must not touch the new one", s)
	}
}

func TestSearchJob_DuplicateRelPathsExcluded(t *testing.T) {
	f := newDeleteFixture(t)
	writeAt(t, filepath.Join(f.Src, "a.jpg"), "A", diffTestTime)
	T := filepath.Join(f.Base, "T")
	mustMkdir(t, T)
	v := searchLocal(t, f.Manager, f.Src, "*.jpg", false)
	// Drive allows two same-named files in one folder: the search lists both
	// under one path; the queue cannot tell them apart, so neither is queued.
	f.Manager.search.mu.Lock()
	dup := f.Manager.search.set.items[0]
	dup.ID = 2
	dup.DriveID = "other"
	f.Manager.search.set.items = append(f.Manager.search.set.items, dup)
	f.Manager.search.mu.Unlock()
	req := SearchJobRequest{SearchID: v.ID, Op: "copy", IDs: []int64{1, 2}, Layout: "keep_tree", TargetKind: "local", TargetPath: T}
	p, err := f.Manager.PreviewSearchJob(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if p.ExcludedAmbiguous != 2 || p.Files != 0 {
		t.Fatalf("preview = %+v, want both excluded as ambiguous", p)
	}
}

func TestSearchJob_ViewSelectionAndStaleSearch(t *testing.T) {
	f := newDeleteFixture(t)
	writeAt(t, filepath.Join(f.Src, "a.jpg"), "A", diffTestTime)
	writeAt(t, filepath.Join(f.Src, "b.png"), "B", diffTestTime)
	T := filepath.Join(f.Base, "T")
	mustMkdir(t, T)
	v := searchLocal(t, f.Manager, f.Src, "*", false)
	req := SearchJobRequest{SearchID: v.ID, Op: "copy", View: &SearchView{ColFilters: map[string]string{"ext": "png"}},
		Layout: "keep_tree", TargetKind: "local", TargetPath: T}
	p, err := f.Manager.PreviewSearchJob(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if p.Files != 1 || len(p.Items) != 1 || p.Items[0].Name != "b.png" {
		t.Fatalf("view preview = %+v", p)
	}
	req.SearchID = "gone"
	if _, err := f.Manager.PreviewSearchJob(context.Background(), req); err == nil || !strings.Contains(err.Error(), "arama") {
		t.Fatalf("stale search id err = %v", err)
	}
}

func TestSearchJob_RunningSearchFlagged(t *testing.T) {
	f := newDeleteFixture(t)
	writeAt(t, filepath.Join(f.Src, "a.jpg"), "A", diffTestTime)
	T := filepath.Join(f.Base, "T")
	mustMkdir(t, T)
	v := searchLocal(t, f.Manager, f.Src, "*.jpg", false)
	f.Manager.search.mu.Lock()
	f.Manager.search.set.state = SearchRunning
	f.Manager.search.mu.Unlock()
	p, err := f.Manager.PreviewSearchJob(context.Background(), SearchJobRequest{SearchID: v.ID, Op: "copy", IDs: []int64{1}, Layout: "keep_tree", TargetKind: "local", TargetPath: T})
	if err != nil || !p.RunningSearch {
		t.Fatalf("preview = %+v, %v; want RunningSearch", p, err)
	}
}

func TestSearchJob_MoveMarksMoved(t *testing.T) {
	f := newDeleteFixture(t)
	writeAt(t, filepath.Join(f.Src, "Tatil", "a.jpg"), "A", diffTestTime)
	T := filepath.Join(f.Base, "T")
	mustMkdir(t, T)
	v := searchLocal(t, f.Manager, f.Src, "*.jpg", false)
	ids := searchIDsByRel(f.Manager)
	req := SearchJobRequest{SearchID: v.ID, Op: "move", IDs: []int64{ids["Tatil/a.jpg"]}, Layout: "keep_tree", TargetKind: "local", TargetPath: T}
	if _, err := f.Manager.StartSearchJob(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) > 0 {
		t.Fatalf("finish = %+v", fe)
	}
	assertFile(t, filepath.Join(T, "Tatil", "a.jpg"), "A")
	assertMissing(t, filepath.Join(f.Src, "Tatil", "a.jpg"))
	waitOpState(t, f.Manager, ids["Tatil/a.jpg"], SearchOpMoved)
	// A moved item is not offered again.
	p, err := f.Manager.PreviewSearchJob(context.Background(), req)
	if err != nil || p.Files != 0 || p.ExcludedDone != 1 {
		t.Fatalf("preview after move = %+v, %v", p, err)
	}
}

// blockStatFS: a source whose Stat hangs until release is closed (a remote
// connection that stopped answering).
type blockStatFS struct {
	FileSource
	release chan struct{}
}

func (b *blockStatFS) Stat(ctx context.Context, p string) (*FileEntry, error) {
	select {
	case <-b.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return nil, os.ErrNotExist
}

func TestSearchJob_FinishHookDoesNotBlockOnStat(t *testing.T) {
	m := NewManager(nil, nil, nil)
	fs := &blockStatFS{release: make(chan struct{})}
	m.search.mu.Lock()
	m.search.set = &searchSet{id: "s", items: []SearchItem{{ID: 1, RelPath: "a.jpg", FullPath: "/x/a.jpg"}}}
	m.search.jobs = map[string]*searchJob{"job1": {setID: "s", op: OpDelete, ids: []int64{1}, paths: []string{"/x/a.jpg"}, srcFs: fs}}
	m.search.mu.Unlock()

	done := make(chan struct{})
	go func() { m.searchJobFinished("job1", "COMPLETED"); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		close(fs.release)
		t.Fatal("job-finished hook blocked on a hanging Stat (it runs on the queue engine's goroutine)")
	}
	close(fs.release)
	waitOpState(t, m, 1, SearchOpDeleted)
}

// The confirm dialog shows a preview of a view-scoped job; the job must start
// with exactly the items that preview resolved, not with what the view holds
// by the time the user confirms (a running search keeps adding results).
func TestSearchJob_PreviewReturnsResolvedIDs(t *testing.T) {
	f := newDeleteFixture(t)
	writeAt(t, filepath.Join(f.Src, "a.jpg"), "A", diffTestTime)
	writeAt(t, filepath.Join(f.Src, "b.jpg"), "B", diffTestTime)
	v := searchLocal(t, f.Manager, f.Src, "*.jpg", false)
	ids := searchIDsByRel(f.Manager)
	req := SearchJobRequest{SearchID: v.ID, Op: "delete", View: &SearchView{SortCol: "name"}}
	p, err := f.Manager.PreviewSearchJob(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	got := append([]int64(nil), p.IDs...)
	sort.Slice(got, func(i, j int) bool { return got[i] < got[j] })
	want := []int64{ids["a.jpg"], ids["b.jpg"]}
	sort.Slice(want, func(i, j int) bool { return want[i] < want[j] })
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("preview ids = %v, want %v", got, want)
	}

	// A result found after the preview is not part of the confirmed job.
	f.Manager.search.mu.Lock()
	f.Manager.search.set.items = append(f.Manager.search.set.items, SearchItem{ID: 99, Name: "late.jpg", RelPath: "late.jpg", FullPath: filepath.Join(f.Src, "late.jpg")})
	f.Manager.search.mu.Unlock()
	req.IDs, req.View = p.IDs, nil
	p2, err := f.Manager.PreviewSearchJob(context.Background(), req)
	if err != nil || p2.Files != 2 {
		t.Fatalf("preview with the confirmed ids = %+v, %v", p2, err)
	}
}
