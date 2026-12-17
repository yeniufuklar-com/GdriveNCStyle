package ncommander

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// hashFakeSource serves file contents and counts downloads.
type hashFakeSource struct {
	FileSource
	kind      FileSourceKind
	content   map[string]string
	downloads atomic.Int64
}

func (s *hashFakeSource) Kind() FileSourceKind { return s.kind }

func (s *hashFakeSource) Stat(ctx context.Context, p string) (*FileEntry, error) {
	c, ok := s.content[p]
	if !ok {
		return nil, os.ErrNotExist
	}
	return &FileEntry{Name: filepath.Base(p), FullPath: p, Size: int64(len(c))}, nil
}

func (s *hashFakeSource) Download(ctx context.Context, p string, w io.Writer, _ func(int64, int64)) error {
	s.downloads.Add(1)
	c, ok := s.content[p]
	if !ok {
		return os.ErrNotExist
	}
	_, err := io.WriteString(w, c)
	return err
}

func md5hex(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

// installHashSet puts a finished search set with items over src.
func installHashSet(m *Manager, src FileSource, items []SearchItem) {
	for i := range items {
		items[i].ID = int64(i + 1)
		if items[i].HashState == "" {
			items[i].HashState = SearchHashNone
		}
		if items[i].RelPath == "" {
			items[i].RelPath = strings.TrimPrefix(items[i].FullPath, "/")
		}
	}
	m.search.mu.Lock()
	m.search.set = &searchSet{id: "h1", state: SearchDone, items: items, root: DiffRoot{SourceKind: string(src.Kind()), RootPath: "/"}}
	m.search.src = src
	m.search.kind = src.Kind()
	m.search.mu.Unlock()
}

func runDuplicates(t *testing.T, m *Manager, ids []int64) {
	t.Helper()
	if err := m.StartFindDuplicates(context.Background(), "h1", ids, nil); err != nil {
		t.Fatalf("StartFindDuplicates: %v", err)
	}
	select {
	case <-m.hashDoneForTest():
	case <-time.After(5 * time.Second):
		t.Fatal("duplicate check did not finish")
	}
}

func hashStates(m *Manager) map[int64]string {
	m.search.mu.Lock()
	defer m.search.mu.Unlock()
	out := map[int64]string{}
	for _, it := range m.search.itemsLocked() {
		out[it.ID] = it.HashState
	}
	return out
}

func groupOf(m *Manager, id int64) int {
	m.search.mu.Lock()
	defer m.search.mu.Unlock()
	return m.search.itemLocked(id).GroupID
}

func useTempMD5Cache(t *testing.T) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "md5.db")
	old := searchMD5CachePath
	searchMD5CachePath = func() string { return p }
	t.Cleanup(func() { searchMD5CachePath = old })
}

func TestFindDuplicates_GroupsSameContent(t *testing.T) {
	useTempMD5Cache(t)
	src := &hashFakeSource{kind: SourceSFTP, content: map[string]string{
		"/a/x.jpg": "same", "/b/x.jpg": "same", "/c/X.JPG": "same", "/d/x.jpg": "diff",
	}}
	m := NewManager(nil, nil, nil)
	installHashSet(m, src, []SearchItem{
		{Name: "x.jpg", FullPath: "/a/x.jpg", Size: 4},
		{Name: "x.jpg", FullPath: "/b/x.jpg", Size: 4},
		{Name: "X.JPG", FullPath: "/c/X.JPG", Size: 4},
		{Name: "x.jpg", FullPath: "/d/x.jpg", Size: 4},
	})
	runDuplicates(t, m, nil)
	st := hashStates(m)
	if st[1] != SearchHashSame || st[2] != SearchHashSame || st[3] != SearchHashSame || st[4] != SearchHashDifferent {
		t.Fatalf("states = %v", st)
	}
	g := groupOf(m, 1)
	if g == 0 || groupOf(m, 2) != g || groupOf(m, 3) != g || groupOf(m, 4) != 0 {
		t.Fatalf("groups = %d %d %d %d", groupOf(m, 1), groupOf(m, 2), groupOf(m, 3), groupOf(m, 4))
	}
	// Re-running reads nothing again.
	before := src.downloads.Load()
	runDuplicates(t, m, nil)
	if src.downloads.Load() != before {
		t.Fatalf("re-run downloaded again: %d → %d", before, src.downloads.Load())
	}
}

func TestFindDuplicates_SingletonsNoIO(t *testing.T) {
	useTempMD5Cache(t)
	src := &hashFakeSource{kind: SourceSFTP, content: map[string]string{"/a.jpg": "1", "/b.jpg": "22", "/c.jpg": "1"}}
	m := NewManager(nil, nil, nil)
	installHashSet(m, src, []SearchItem{
		{Name: "a.jpg", FullPath: "/a.jpg", Size: 1},
		{Name: "b.jpg", FullPath: "/b.jpg", Size: 2},
		{Name: "c.jpg", FullPath: "/c.jpg", Size: 1}, // same size, other name: not a candidate
	})
	runDuplicates(t, m, nil)
	if n := src.downloads.Load(); n != 0 {
		t.Fatalf("downloads = %d, want 0", n)
	}
	for id, s := range hashStates(m) {
		if s != SearchHashDifferent {
			t.Fatalf("item %d = %s, want different", id, s)
		}
	}
}

func TestFindDuplicates_DriveUsesServerMD5(t *testing.T) {
	src := &hashFakeSource{kind: SourceGDrive, content: map[string]string{}}
	m := NewManager(nil, nil, nil)
	installHashSet(m, src, []SearchItem{
		{Name: "x.jpg", FullPath: "/a/x.jpg", Size: 4, Md5: "m1", DriveID: "1"},
		{Name: "x.jpg", FullPath: "/b/x.jpg", Size: 4, Md5: "m1", DriveID: "2"},
		{Name: "x.jpg", FullPath: "/c/x.jpg", Size: 4, Md5: "m2", DriveID: "3"},
	})
	runDuplicates(t, m, nil)
	if n := src.downloads.Load(); n != 0 {
		t.Fatalf("downloads = %d, want 0 for Drive", n)
	}
	st := hashStates(m)
	if st[1] != SearchHashSame || st[2] != SearchHashSame || st[3] != SearchHashDifferent {
		t.Fatalf("states = %v", st)
	}
}

func TestFindDuplicates_GoogleDocUnhashable(t *testing.T) {
	src := &hashFakeSource{kind: SourceGDrive, content: map[string]string{}}
	m := NewManager(nil, nil, nil)
	installHashSet(m, src, []SearchItem{
		{Name: "Rapor", FullPath: "/a/Rapor", MimeType: "application/vnd.google-apps.document", DriveID: "1"},
		{Name: "Rapor", FullPath: "/b/Rapor", MimeType: "application/vnd.google-apps.document", DriveID: "2"},
		{Name: "D", FullPath: "/D", IsDir: true},
	})
	runDuplicates(t, m, nil)
	st := hashStates(m)
	if st[1] != SearchHashUnhashable || st[2] != SearchHashUnhashable || st[3] != SearchHashUnhashable {
		t.Fatalf("states = %v, want all unhashable (docs and folders)", st)
	}
}

func TestFindDuplicates_NFDNamesGroupTogether(t *testing.T) {
	useTempMD5Cache(t)
	nfd := "şeker.jpg"
	src := &hashFakeSource{kind: SourceNCShare, content: map[string]string{"/a/" + nfd: "zz", "/b/şeker.jpg": "zz"}}
	m := NewManager(nil, nil, nil)
	installHashSet(m, src, []SearchItem{
		{Name: nfd, FullPath: "/a/" + nfd, Size: 2},
		{Name: "şeker.jpg", FullPath: "/b/şeker.jpg", Size: 2},
	})
	runDuplicates(t, m, nil)
	st := hashStates(m)
	if st[1] != SearchHashSame || st[2] != SearchHashSame {
		t.Fatalf("states = %v, want NFD and NFC names grouped as same", st)
	}
}

func TestFindDuplicates_SizeChangedSinceSearch(t *testing.T) {
	useTempMD5Cache(t)
	src := &hashFakeSource{kind: SourceSFTP, content: map[string]string{"/a/x.jpg": "same", "/b/x.jpg": "same, longer now"}}
	m := NewManager(nil, nil, nil)
	installHashSet(m, src, []SearchItem{
		{Name: "x.jpg", FullPath: "/a/x.jpg", Size: 4},
		{Name: "x.jpg", FullPath: "/b/x.jpg", Size: 4}, // the file grew after the search
	})
	runDuplicates(t, m, nil)
	st := hashStates(m)
	if st[2] != SearchHashError {
		t.Fatalf("changed file state = %s, want error", st[2])
	}
	if st[1] == SearchHashSame {
		t.Fatal("a file must not be called same as a changed one")
	}
}

func TestFindDuplicates_LocalUsesCache(t *testing.T) {
	useTempMD5Cache(t)
	root := t.TempDir()
	for _, d := range []string{"a", "b"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, d, "x.jpg"), []byte("local same"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := NewManager(nil, nil, nil)
	if _, err := m.StartSearch(context.Background(), SearchRequest{SourceKind: "local", RootPath: root, Query: "*.jpg"}); err != nil {
		t.Fatal(err)
	}
	waitSearch(t, m)
	m.search.mu.Lock()
	m.search.set.id = "h1"
	m.search.mu.Unlock()
	runDuplicates(t, m, nil)
	if st := hashStates(m); st[1] != SearchHashSame || st[2] != SearchHashSame {
		t.Fatalf("states = %v", st)
	}
	c, err := openMD5Cache(searchMD5CachePath())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fi, _ := os.Stat(filepath.Join(root, "a", "x.jpg"))
	if got, ok := c.Get(filepath.Join(root, "a", "x.jpg"), fi.Size(), fi.ModTime().UnixNano()); !ok || got != md5hex("local same") {
		t.Fatalf("cache entry = %q, %v", got, ok)
	}
}

func TestFindDuplicates_RejectedWhileSearching(t *testing.T) {
	m := NewManager(nil, nil, nil)
	installHashSet(m, &hashFakeSource{kind: SourceSFTP}, []SearchItem{{Name: "a", FullPath: "/a"}})
	m.search.mu.Lock()
	m.search.set.state = SearchRunning
	m.search.mu.Unlock()
	if err := m.StartFindDuplicates(context.Background(), "h1", nil, nil); !errors.Is(err, ErrSearchRunning) {
		t.Fatalf("err = %v, want ErrSearchRunning", err)
	}
}

func TestPreviewFindDuplicates_DownloadBytesOnlyRemote(t *testing.T) {
	m := NewManager(nil, nil, nil)
	installHashSet(m, &hashFakeSource{kind: SourceFTP}, []SearchItem{
		{Name: "x.jpg", FullPath: "/a/x.jpg", Size: 100},
		{Name: "x.jpg", FullPath: "/b/x.jpg", Size: 100},
		{Name: "y.jpg", FullPath: "/y.jpg", Size: 7}, // singleton: nothing to read
	})
	p, err := m.PreviewFindDuplicates("h1", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Candidates != 2 || p.Groups != 1 || p.DownloadBytes != 200 || p.LocalBytes != 0 || p.DownloadByKind["ftp"] != 200 {
		t.Fatalf("preview = %+v", p)
	}
	installHashSet(m, &hashFakeSource{kind: SourceLocal}, []SearchItem{
		{Name: "x.jpg", FullPath: "/a/x.jpg", Size: 100},
		{Name: "x.jpg", FullPath: "/b/x.jpg", Size: 100},
	})
	p, err = m.PreviewFindDuplicates("h1", []int64{1, 2}, nil)
	if err != nil || p.DownloadBytes != 0 || p.LocalBytes != 200 {
		t.Fatalf("local preview = %+v, %v", p, err)
	}
}

func TestSelectAllButOne_ShortestPath(t *testing.T) {
	m := NewManager(nil, nil, nil)
	t1 := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	installHashSet(m, &hashFakeSource{kind: SourceSFTP}, []SearchItem{
		{Name: "x.jpg", FullPath: "/deep/er/x.jpg", RelPath: "deep/er/x.jpg", HashState: SearchHashSame, GroupID: 1, Mtime: &t1},
		{Name: "x.jpg", FullPath: "/x.jpg", RelPath: "x.jpg", HashState: SearchHashSame, GroupID: 1, Mtime: &t2},
		{Name: "x.jpg", FullPath: "/a/x.jpg", RelPath: "a/x.jpg", HashState: SearchHashSame, GroupID: 1, Mtime: &t2},
		{Name: "y.jpg", FullPath: "/y1.jpg", RelPath: "y1.jpg", HashState: SearchHashSame, GroupID: 2, Mtime: &t1},
		{Name: "y.jpg", FullPath: "/y2.jpg", RelPath: "y2.jpg", HashState: SearchHashSame, GroupID: 2, Mtime: &t2},
		{Name: "z.jpg", FullPath: "/z.jpg", RelPath: "z.jpg", HashState: SearchHashDifferent},
	})
	ids := func(v []int64) string {
		sort.Slice(v, func(i, j int) bool { return v[i] < v[j] })
		var s []string
		for _, x := range v {
			s = append(s, string(rune('0'+x)))
		}
		return strings.Join(s, ",")
	}
	if got := ids(m.SelectAllButOne("h1", nil, "shortest_path")); got != "1,3,5" {
		t.Fatalf("shortest_path = %s, want 1,3,5", got)
	}
	if got := ids(m.SelectAllButOne("h1", []int{1}, "oldest")); got != "2,3" {
		t.Fatalf("oldest in group 1 = %s, want 2,3", got)
	}
	if got := ids(m.SelectAllButOne("h1", []int{2}, "newest")); got != "4" {
		t.Fatalf("newest in group 2 = %s, want 4", got)
	}
}

// A Drive file with two parents is listed twice with one DriveID: keeping one
// "copy" while trashing the other would trash the file from both places.
func TestSelectAllButOne_SameDriveIDNeverSelected(t *testing.T) {
	m := NewManager(nil, nil, nil)
	same := func(id int64, driveID, full string) SearchItem {
		return SearchItem{ID: id, DriveID: driveID, FullPath: full, Name: "f.jpg", Size: 3, GroupID: 1, HashState: SearchHashSame}
	}
	m.search.mu.Lock()
	m.search.set = &searchSet{id: "s", items: []SearchItem{
		same(1, "d1", "/A/f.jpg"),
		same(2, "d1", "/B/longer/f.jpg"), // the same file as 1
		same(3, "d2", "/C/f.jpg"),
		same(4, "d2", "/C/again/f.jpg"), // the same file as 3
	}}
	m.search.mu.Unlock()
	got := m.SelectAllButOne("s", nil, "shortest_path")
	if fmt.Sprint(got) != "[3]" {
		t.Fatalf("selected %v, want [3]: never an entry of the kept file, one entry per other file", got)
	}
}
