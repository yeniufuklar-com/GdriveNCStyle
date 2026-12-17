package ncommander

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"
)

// searchTestManager returns a manager with an SFTP-like fake source "sftpfake".
func searchTestManager(t *testing.T, tree map[string][]FileEntry) (*Manager, *scanFakeSource) {
	t.Helper()
	src := &scanFakeSource{kind: SourceSFTP, tree: tree}
	m := NewManager(nil, nil, nil)
	m.remoteSources["sftpfake"] = src
	return m, src
}

func searchTree() map[string][]FileEntry {
	return map[string][]FileEntry{
		"/r":            {fakeDir("/r", "Tatil"), fakeFile("/r", "kapak.JPG", 10), fakeFile("/r", "not.txt", 1)},
		"/r/Tatil":      {fakeDir("/r/Tatil", "2023"), fakeFile("/r/Tatil", "a.jpg", 20)},
		"/r/Tatil/2023": {fakeFile("/r/Tatil/2023", "a.jpg", 20), fakeFile("/r/Tatil/2023", "b.png", 5)},
	}
}

// waitSearch blocks until the running search (if any) has ended.
func waitSearch(t *testing.T, m *Manager) *SearchSetView {
	t.Helper()
	select {
	case <-m.searchDoneForTest():
	case <-time.After(5 * time.Second):
		t.Fatal("search did not finish")
	}
	v := m.CurrentSearch()
	if v == nil {
		t.Fatal("no current search")
	}
	return v
}

func searchRels(m *Manager) string {
	m.search.mu.Lock()
	defer m.search.mu.Unlock()
	var out []string
	for _, it := range m.search.itemsLocked() {
		out = append(out, it.RelPath)
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

func TestSearch_FindsNestedMatches(t *testing.T) {
	m, _ := searchTestManager(t, searchTree())
	if _, err := m.StartSearch(context.Background(), SearchRequest{SourceKind: "sftpfake", RootPath: "r", Query: "*.jpg"}); err != nil {
		t.Fatalf("StartSearch: %v", err)
	}
	v := waitSearch(t, m)
	if v.State != SearchDone {
		t.Fatalf("state = %s (%s), want done", v.State, v.Error)
	}
	if got, want := searchRels(m), "Tatil/2023/a.jpg,Tatil/a.jpg,kapak.JPG"; got != want {
		t.Fatalf("matches = %s, want %s", got, want)
	}
	if v.Matched != 3 || v.Files != 5 || v.Dirs != 2 || v.TotalBytes != 50 {
		t.Fatalf("view counters = %+v", v)
	}
	if v.Root.RootPath != "/r" || v.Root.SourceKind != "sftpfake" {
		t.Fatalf("root = %+v, want normalised /r", v.Root)
	}
	m.search.mu.Lock()
	it := m.search.itemsLocked()[0]
	m.search.mu.Unlock()
	if it.ID == 0 || it.FullPath == "" || it.Name == "" || (it.Ext != "jpg" && it.Ext != "JPG" && it.Ext != "png") {
		t.Fatalf("item fields = %+v", it)
	}
}

func TestSearch_ItemFields(t *testing.T) {
	m, _ := searchTestManager(t, searchTree())
	if _, err := m.StartSearch(context.Background(), SearchRequest{SourceKind: "sftpfake", RootPath: "/r", Query: "kapak*"}); err != nil {
		t.Fatal(err)
	}
	waitSearch(t, m)
	m.search.mu.Lock()
	items := m.search.itemsLocked()
	m.search.mu.Unlock()
	if len(items) != 1 {
		t.Fatalf("items = %+v", items)
	}
	it := items[0]
	if it.ID != 1 || it.Name != "kapak.JPG" || it.FullPath != "/r/kapak.JPG" || it.RelPath != "kapak.JPG" ||
		it.Size != 10 || it.Ext != "jpg" || it.Mtime == nil || it.IsDir || it.HashState != SearchHashNone {
		t.Fatalf("item = %+v", it)
	}
}

func TestSearch_IncludeDirs(t *testing.T) {
	m, _ := searchTestManager(t, searchTree())
	if _, err := m.StartSearch(context.Background(), SearchRequest{SourceKind: "sftpfake", RootPath: "/r", Query: "2023, tatil", IncludeDirs: true}); err != nil {
		t.Fatal(err)
	}
	waitSearch(t, m)
	if got := searchRels(m); got != "Tatil,Tatil/2023" {
		t.Fatalf("matches = %s", got)
	}
	m2, _ := searchTestManager(t, searchTree())
	if _, err := m2.StartSearch(context.Background(), SearchRequest{SourceKind: "sftpfake", RootPath: "/r", Query: "2023, tatil"}); err != nil {
		t.Fatal(err)
	}
	waitSearch(t, m2)
	if got := searchRels(m2); got != "" {
		t.Fatalf("folders listed without IncludeDirs: %s", got)
	}
}

func TestSearch_AliasesApplied(t *testing.T) {
	m, _ := searchTestManager(t, searchTree())
	_, err := m.StartSearch(context.Background(), SearchRequest{SourceKind: "sftpfake", RootPath: "/r", Query: "medya, !kapak*",
		Aliases: []SearchAlias{{Name: "medya", Patterns: []string{"*.jpg", "*.png"}}}})
	if err != nil {
		t.Fatal(err)
	}
	waitSearch(t, m)
	if got := searchRels(m); got != "Tatil/2023/a.jpg,Tatil/2023/b.png,Tatil/a.jpg" {
		t.Fatalf("matches = %s", got)
	}
}

func TestSearch_BadQueryRejected(t *testing.T) {
	m, _ := searchTestManager(t, searchTree())
	_, err := m.StartSearch(context.Background(), SearchRequest{SourceKind: "sftpfake", RootPath: "/r", Query: `"abc`})
	if SearchErrCode(err) != "unclosed_quote" {
		t.Fatalf("err = %v, want unclosed_quote", err)
	}
	if m.CurrentSearch() != nil {
		t.Fatal("a rejected query must not replace the current search")
	}
}

func TestSearch_UnreadableDirKeepsGoing(t *testing.T) {
	m, src := searchTestManager(t, searchTree())
	src.fail = map[string]error{"/r/Tatil/2023": errors.New("permission denied")}
	if _, err := m.StartSearch(context.Background(), SearchRequest{SourceKind: "sftpfake", RootPath: "/r", Query: "*.jpg"}); err != nil {
		t.Fatal(err)
	}
	v := waitSearch(t, m)
	if v.State != SearchDone {
		t.Fatalf("state = %s", v.State)
	}
	if len(v.FailedDirs) != 1 || v.FailedDirs[0].RelPath != "Tatil/2023" || !strings.Contains(v.FailedDirs[0].Message, "permission denied") {
		t.Fatalf("FailedDirs = %+v", v.FailedDirs)
	}
	if got := searchRels(m); got != "Tatil/a.jpg,kapak.JPG" {
		t.Fatalf("matches = %s", got)
	}
}

func TestSearch_CancelKeepsFound(t *testing.T) {
	m, src := searchTestManager(t, searchTree())
	src.block = map[string]bool{"/r/Tatil/2023": true}
	if _, err := m.StartSearch(context.Background(), SearchRequest{SourceKind: "sftpfake", RootPath: "/r", Query: "*.jpg"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if v := m.CurrentSearch(); v != nil && v.Matched >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("matches before the blocked folder never arrived")
		}
		time.Sleep(5 * time.Millisecond)
	}
	m.CancelSearch()
	v := waitSearch(t, m)
	if v.State != SearchCancelled || v.Matched != 2 {
		t.Fatalf("state = %s matched = %d, want cancelled with 2", v.State, v.Matched)
	}
}

func TestSearch_NewSearchReplacesOld(t *testing.T) {
	m, _ := searchTestManager(t, searchTree())
	// The first search blocks on its own source until the second one cancels it.
	m.remoteSources["sftpblock"] = &scanFakeSource{kind: SourceSFTP, tree: searchTree(), block: map[string]bool{"/r/Tatil/2023": true}}
	first, err := m.StartSearch(context.Background(), SearchRequest{SourceKind: "sftpblock", RootPath: "/r", Query: "*.jpg"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := m.StartSearch(context.Background(), SearchRequest{SourceKind: "sftpfake", RootPath: "/r", Query: "*.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID {
		t.Fatal("a new search needs a new id")
	}
	v := waitSearch(t, m)
	if v.ID != second.ID || v.State != SearchDone {
		t.Fatalf("current = %s/%s, want %s/done", v.ID, v.State, second.ID)
	}
	if got := searchRels(m); got != "not.txt" {
		t.Fatalf("matches = %s", got)
	}
}

func TestSearch_VirtualRootRejected(t *testing.T) {
	m := NewManager(nil, nil, nil)
	_, err := m.StartSearch(context.Background(), SearchRequest{SourceKind: "gdrive", RootPath: SharedWithMeVirtualPath, Query: "*.jpg"})
	if !errors.Is(err, ErrSearchVirtualRoot) {
		t.Fatalf("err = %v, want ErrSearchVirtualRoot", err)
	}
}

func TestSearch_LimitStops(t *testing.T) {
	old := searchMaxItems
	searchMaxItems = 2
	defer func() { searchMaxItems = old }()
	m, _ := searchTestManager(t, searchTree())
	if _, err := m.StartSearch(context.Background(), SearchRequest{SourceKind: "sftpfake", RootPath: "/r", Query: "*"}); err != nil {
		t.Fatal(err)
	}
	v := waitSearch(t, m)
	if v.State != SearchLimit || v.Matched != 2 {
		t.Fatalf("state = %s matched = %d, want limit with 2", v.State, v.Matched)
	}
}

func TestSearch_EventsEmitted(t *testing.T) {
	var mu = make(chan string, 64)
	m := NewManager(nil, nil, func(name string, _ interface{}) {
		select {
		case mu <- name:
		default:
		}
	})
	m.remoteSources["sftpfake"] = &scanFakeSource{kind: SourceSFTP, tree: searchTree()}
	if _, err := m.StartSearch(context.Background(), SearchRequest{SourceKind: "sftpfake", RootPath: "/r", Query: "*.jpg"}); err != nil {
		t.Fatal(err)
	}
	waitSearch(t, m)
	seen := map[string]bool{}
	for len(mu) > 0 {
		seen[<-mu] = true
	}
	if !seen["nc:search_changed"] || !seen["nc:search_progress"] {
		t.Fatalf("events = %v, want nc:search_changed and nc:search_progress", seen)
	}
}

func TestSearch_ClearRemovesSet(t *testing.T) {
	m, _ := searchTestManager(t, searchTree())
	if _, err := m.StartSearch(context.Background(), SearchRequest{SourceKind: "sftpfake", RootPath: "/r", Query: "*.jpg"}); err != nil {
		t.Fatal(err)
	}
	waitSearch(t, m)
	m.ClearSearch()
	if m.CurrentSearch() != nil {
		t.Fatal("ClearSearch must drop the set")
	}
}
