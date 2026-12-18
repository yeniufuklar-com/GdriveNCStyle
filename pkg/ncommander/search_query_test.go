package ncommander

import (
	"fmt"
	"math"
	"path"
	"reflect"
	"testing"
	"time"
)

func mk(id int64, rel string, size int64, mtime *time.Time, hash string, group int) SearchItem {
	name := path.Base(rel)
	return SearchItem{
		ID:        id,
		Name:      name,
		FullPath:  "/" + rel,
		RelPath:   rel,
		Size:      size,
		Mtime:     mtime,
		Ext:       searchExt(name, false),
		HashState: hash,
		GroupID:   group,
	}
}

func sqTime(y int, m time.Month, d int) *time.Time {
	t := time.Date(y, m, d, 12, 0, 0, 0, time.UTC)
	return &t
}

func TestParseSizeFilter(t *testing.T) {
	valid := []struct {
		in       string
		min, max int64
	}{
		{">10MB", 10485761, math.MaxInt64},
		{">=10MB", 10485760, math.MaxInt64},
		{"<1KB", 0, 1023},
		{"<=1KB", 0, 1024},
		{"1MB-5MB", 1048576, 5242880},
		{"5MB", 5242880, 5242880},
		{"1,5MB", 1572864, 1572864},
		{"2048", 2048, 2048},
		{" 1 kb ", 1024, 1024},
	}
	for _, tc := range valid {
		mn, mx, err := parseSizeFilter(tc.in)
		if err != nil {
			t.Errorf("parseSizeFilter(%q) beklenmedik hata: %v", tc.in, err)
			continue
		}
		if mn != tc.min || mx != tc.max {
			t.Errorf("parseSizeFilter(%q) = (%d, %d), beklenen (%d, %d)", tc.in, mn, mx, tc.min, tc.max)
		}
	}

	invalid := []string{">abc", "", "MB", "5MB-1MB"}
	for _, in := range invalid {
		if _, _, err := parseSizeFilter(in); err == nil {
			t.Errorf("parseSizeFilter(%q) hata bekleniyordu, nil döndü", in)
		}
	}
}

func TestParseDateFilter(t *testing.T) {
	loc := time.UTC
	valid := []struct {
		in      string
		from    time.Time
		to      time.Time
		farTo   bool
		zeroFrm bool
	}{
		{
			in:   "2023",
			from: time.Date(2023, 1, 1, 0, 0, 0, 0, loc),
			to:   time.Date(2024, 1, 1, 0, 0, 0, 0, loc),
		},
		{
			in:   "2023-05",
			from: time.Date(2023, 5, 1, 0, 0, 0, 0, loc),
			to:   time.Date(2023, 6, 1, 0, 0, 0, 0, loc),
		},
		{
			in:   "2023-05-01",
			from: time.Date(2023, 5, 1, 0, 0, 0, 0, loc),
			to:   time.Date(2023, 5, 2, 0, 0, 0, 0, loc),
		},
		{
			in:    ">2023-05-01",
			from:  time.Date(2023, 5, 2, 0, 0, 0, 0, loc),
			farTo: true,
		},
		{
			in:    ">=2023-05",
			from:  time.Date(2023, 5, 1, 0, 0, 0, 0, loc),
			farTo: true,
		},
		{
			in:      "<2023",
			zeroFrm: true,
			to:      time.Date(2023, 1, 1, 0, 0, 0, 0, loc),
		},
		{
			in:      "<=2023-02",
			zeroFrm: true,
			to:      time.Date(2023, 3, 1, 0, 0, 0, 0, loc),
		},
		{
			in:   "2023-01..2023-06",
			from: time.Date(2023, 1, 1, 0, 0, 0, 0, loc),
			to:   time.Date(2023, 7, 1, 0, 0, 0, 0, loc),
		},
	}
	for _, tc := range valid {
		from, to, err := parseDateFilter(tc.in, loc)
		if err != nil {
			t.Errorf("parseDateFilter(%q) beklenmedik hata: %v", tc.in, err)
			continue
		}
		if tc.zeroFrm {
			if !from.IsZero() {
				t.Errorf("parseDateFilter(%q) from sıfır bekleniyordu, %v geldi", tc.in, from)
			}
		} else if !from.Equal(tc.from) {
			t.Errorf("parseDateFilter(%q) from = %v, beklenen %v", tc.in, from, tc.from)
		}
		if tc.farTo {
			if to.Year() != 9999 {
				t.Errorf("parseDateFilter(%q) to yılı 9999 bekleniyordu, %v geldi", tc.in, to)
			}
		} else if !to.Equal(tc.to) {
			t.Errorf("parseDateFilter(%q) to = %v, beklenen %v", tc.in, to, tc.to)
		}
	}

	invalid := []string{"2023/05", "abc", "2023-13", "2023-06..2023-01"}
	for _, in := range invalid {
		if _, _, err := parseDateFilter(in, loc); err == nil {
			t.Errorf("parseDateFilter(%q) hata bekleniyordu, nil döndü", in)
		}
	}
}

func TestSearchPage_SortAndFilter(t *testing.T) {
	dir := mk(10, "folder.jpg", 0, nil, SearchHashNone, 0)
	dir.IsDir = true
	dir.Ext = ""

	m := NewManager(nil, nil, nil)
	m.search.set = &searchSet{
		id: "s1",
		items: []SearchItem{
			mk(1, "b/pic1.jpg", 300, sqTime(2023, 1, 1), SearchHashNone, 0),
			mk(2, "a/pic2.jpg", 300, sqTime(2023, 1, 2), SearchHashNone, 0),
			mk(3, "c/pic3.JPG", 500, sqTime(2023, 1, 3), SearchHashNone, 0),
			mk(4, "d/pic4.jpg", 100, sqTime(2023, 1, 4), SearchHashNone, 0),
			mk(5, "e/img.png", 900, sqTime(2023, 1, 5), SearchHashNone, 0),
			mk(6, "f/doc.txt", 400, sqTime(2023, 1, 6), SearchHashNone, 0),
			mk(7, "g/pic5.jpg", 200, sqTime(2023, 1, 7), SearchHashNone, 0),
			mk(8, "h/note.txt", 50, sqTime(2023, 1, 8), SearchHashNone, 0),
			mk(9, "i/logo.png", 600, sqTime(2023, 1, 9), SearchHashNone, 0),
			dir,
		},
	}

	view := SearchView{
		SortCol:    "size",
		SortDesc:   true,
		ColFilters: map[string]string{"ext": "jpg"},
	}
	page := m.SearchPage(view, 0, 50)
	if page.TotalAll != 10 {
		t.Fatalf("TotalAll = %d, beklenen 10", page.TotalAll)
	}
	if page.TotalVisible != 5 {
		t.Fatalf("TotalVisible = %d, beklenen 5", page.TotalVisible)
	}
	if page.VisibleBytes != 1400 {
		t.Fatalf("VisibleBytes = %d, beklenen 1400", page.VisibleBytes)
	}
	gotIDs := make([]int64, len(page.Rows))
	for i, r := range page.Rows {
		gotIDs[i] = r.ID
	}
	wantIDs := []int64{3, 2, 1, 7, 4}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("kimlik sırası = %v, beklenen %v", gotIDs, wantIDs)
	}
}

func TestSearchPage_MtimeNilLast(t *testing.T) {
	m := NewManager(nil, nil, nil)
	m.search.set = &searchSet{
		id: "s1",
		items: []SearchItem{
			mk(1, "a.txt", 10, nil, SearchHashNone, 0),
			mk(2, "b.txt", 10, sqTime(2023, 5, 1), SearchHashNone, 0),
			mk(3, "c.txt", 10, sqTime(2023, 6, 1), SearchHashNone, 0),
			mk(4, "d.txt", 10, nil, SearchHashNone, 0),
		},
	}

	asc := m.SearchResolveIDs(SearchView{SortCol: "mtime", SortDesc: false})
	if !reflect.DeepEqual(asc, []int64{2, 3, 1, 4}) {
		t.Fatalf("mtime artan = %v, beklenen [2 3 1 4]", asc)
	}

	desc := m.SearchResolveIDs(SearchView{SortCol: "mtime", SortDesc: true})
	if !reflect.DeepEqual(desc, []int64{3, 2, 1, 4}) {
		t.Fatalf("mtime azalan = %v, beklenen [3 2 1 4]", desc)
	}
}

func TestSearchPage_SameFilter(t *testing.T) {
	m := NewManager(nil, nil, nil)
	m.search.set = &searchSet{
		id: "s1",
		items: []SearchItem{
			mk(1, "a.bin", 10, nil, SearchHashSame, 1),
			mk(2, "b.bin", 10, nil, SearchHashSame, 2),
			mk(3, "c.bin", 10, nil, SearchHashDifferent, 2),
			mk(4, "d.bin", 10, nil, SearchHashUnhashable, 0),
			mk(5, "e.bin", 10, nil, SearchHashError, 0),
			mk(6, "f.bin", 10, nil, SearchHashNone, 0),
		},
	}

	sameIDs := m.SearchResolveIDs(SearchView{
		ColFilters: map[string]string{"same": "same"},
	})
	if !reflect.DeepEqual(sameIDs, []int64{1, 2}) {
		t.Fatalf("same filtresi = %v, beklenen [1 2]", sameIDs)
	}

	unhashIDs := m.SearchResolveIDs(SearchView{
		ColFilters: map[string]string{"same": "unhashable"},
	})
	if !reflect.DeepEqual(unhashIDs, []int64{4, 5}) {
		t.Fatalf("unhashable filtresi = %v, beklenen [4 5]", unhashIDs)
	}

	grpIDs := m.SearchResolveIDs(SearchView{
		GroupID: 2,
	})
	if !reflect.DeepEqual(grpIDs, []int64{2, 3}) {
		t.Fatalf("GroupID=2 = %v, beklenen [2 3]", grpIDs)
	}
}

func TestSearchPage_Paging(t *testing.T) {
	items := make([]SearchItem, 0, 1100)
	for i := 1; i <= 1100; i++ {
		it := mk(int64(i), fmt.Sprintf("f%04d.txt", i), 100, nil, SearchHashNone, 0)
		if i == 1100 {
			it.IsDir = true
			it.Size = 999999
			it.Ext = ""
		}
		items = append(items, it)
	}

	m := NewManager(nil, nil, nil)
	m.search.set = &searchSet{id: "s1", items: items}

	pDefault := m.SearchPage(SearchView{}, -5, 0)
	if len(pDefault.Rows) != 200 {
		t.Fatalf("limit<=0 varsayılan satır = %d, beklenen 200", len(pDefault.Rows))
	}
	if pDefault.Rows[0].ID != 1 {
		t.Fatalf("offset<0 ilk ID = %d, beklenen 1", pDefault.Rows[0].ID)
	}
	if pDefault.TotalVisible != 1100 || pDefault.TotalAll != 1100 {
		t.Fatalf("TotalVisible/TotalAll = %d/%d, beklenen 1100/1100", pDefault.TotalVisible, pDefault.TotalAll)
	}
	if pDefault.VisibleBytes != 1099*100 {
		t.Fatalf("VisibleBytes = %d, beklenen %d", pDefault.VisibleBytes, 1099*100)
	}

	pMax := m.SearchPage(SearchView{}, 0, 5000)
	if len(pMax.Rows) != 1000 {
		t.Fatalf("limit>1000 üst sınırı = %d, beklenen 1000", len(pMax.Rows))
	}

	pMid := m.SearchPage(SearchView{}, 50, 25)
	if len(pMid.Rows) != 25 || pMid.Rows[0].ID != 51 || pMid.Rows[24].ID != 75 {
		t.Fatalf("sayfa aralığı hatalı: len=%d ilk=%d son=%d", len(pMid.Rows), pMid.Rows[0].ID, pMid.Rows[len(pMid.Rows)-1].ID)
	}
}

func TestSearchResolveIDs_MatchesView(t *testing.T) {
	m := NewManager(nil, nil, nil)
	items := make([]SearchItem, 0, 15)
	for i := 1; i <= 15; i++ {
		items = append(items, mk(int64(i), fmt.Sprintf("dir/file_%02d.jpg", 16-i), int64(i*10), nil, SearchHashNone, 0))
	}
	m.search.set = &searchSet{id: "s1", items: items}

	view := SearchView{SortCol: "path"}
	allIDs := m.SearchResolveIDs(view)

	var pagedIDs []int64
	for offset := 0; offset < len(allIDs); offset += 4 {
		p := m.SearchPage(view, offset, 4)
		for _, r := range p.Rows {
			pagedIDs = append(pagedIDs, r.ID)
		}
	}
	if !reflect.DeepEqual(allIDs, pagedIDs) {
		t.Fatalf("SearchResolveIDs=%v != sayfalı=%v", allIDs, pagedIDs)
	}
}

func TestSearchPage_CacheInvalidatedByVersion(t *testing.T) {
	m := NewManager(nil, nil, nil)
	m.search.set = &searchSet{
		id:      "s1",
		version: 1,
		items: []SearchItem{
			mk(1, "a.txt", 10, nil, SearchHashNone, 0),
			mk(2, "b.txt", 20, nil, SearchHashNone, 0),
		},
	}

	view := SearchView{SortCol: "name"}
	p1 := m.SearchPage(view, 0, 10)
	p2 := m.SearchPage(view, 0, 10)
	if p1.TotalVisible != 2 || p2.TotalVisible != 2 {
		t.Fatalf("ilk çağrılarda TotalVisible=2 bekleniyordu: %d, %d", p1.TotalVisible, p2.TotalVisible)
	}

	m.search.set.items = append(m.search.set.items, mk(3, "c.txt", 30, nil, SearchHashNone, 0))
	m.search.set.version++

	p3 := m.SearchPage(view, 0, 10)
	if p3.TotalVisible != 3 || p3.TotalAll != 3 {
		t.Fatalf("version artınca TotalVisible/TotalAll=3 bekleniyordu, %d/%d geldi", p3.TotalVisible, p3.TotalAll)
	}
	ids := m.SearchResolveIDs(view)
	if !reflect.DeepEqual(ids, []int64{1, 2, 3}) {
		t.Fatalf("yeni öğe görünür olmalı: %v", ids)
	}
}

func TestSearchPage_NoSet(t *testing.T) {
	m := NewManager(nil, nil, nil)
	page := m.SearchPage(SearchView{}, 0, 10)
	if page.TotalAll != 0 || page.TotalVisible != 0 || page.VisibleBytes != 0 {
		t.Fatalf("set yokken sayım sıfır olmalı: %+v", page)
	}
	if page.Rows == nil || len(page.Rows) != 0 {
		t.Fatalf("set yokken Rows boş ama nil olmamalı: %#v", page.Rows)
	}
	ids := m.SearchResolveIDs(SearchView{})
	if ids == nil || len(ids) != 0 {
		t.Fatalf("set yokken SearchResolveIDs boş dilim olmalı: %#v", ids)
	}
}

// Sorting a large result set must not allocate per comparison: folded sort
// keys are computed once per item (a 200k-item sort runs under the store
// lock while the scanner waits on it).
func TestSearchView_SortFoldsKeysOncePerItem(t *testing.T) {
	const n = 2000
	items := make([]SearchItem, n)
	for i := range items {
		name := fmt.Sprintf("Dosya_%05d.JPG", (i*7919)%n)
		items[i] = SearchItem{ID: int64(i + 1), Name: name, RelPath: fmt.Sprintf("Klasör/%d/%s", i%37, name), Ext: "jpg", Size: int64(i)}
	}
	for _, col := range []string{"path", "name", "size"} {
		allocs := testing.AllocsPerRun(3, func() { computeSearchViewIDs(items, SearchView{SortCol: col}) })
		if allocs > 3*n {
			t.Errorf("sort by %s: %.0f allocations for %d items, want at most %d", col, allocs, n, 3*n)
		}
	}
	// Order is unchanged: case-insensitive path, ties by exact path then ID.
	ids := computeSearchViewIDs([]SearchItem{
		{ID: 1, RelPath: "b/x"}, {ID: 2, RelPath: "A/x"}, {ID: 3, RelPath: "a/x"}, {ID: 4, RelPath: "a/x"},
	}, SearchView{})
	if fmt.Sprint(ids) != "[2 3 4 1]" {
		t.Fatalf("path order = %v, want [2 3 4 1]", ids)
	}
}

// A column filter that does not parse must not silently drop out: the view
// would then show (and F5/F6/F8 would act on) the unfiltered results.
func TestSearchView_InvalidColumnFilterMatchesNothing(t *testing.T) {
	items := []SearchItem{{ID: 1, Name: "a.jpg", RelPath: "a.jpg", Ext: "jpg", Size: 50 << 20}}
	for col, bad := range map[string]string{"size": ">10Q", "mtime": "2023/05", "same": "xyz"} {
		v := SearchView{ColFilters: map[string]string{col: bad}}
		if ids := computeSearchViewIDs(items, v); len(ids) != 0 {
			t.Errorf("%s=%q: ids = %v, want none", col, bad, ids)
		}
		if got := searchViewBadFilters(v); fmt.Sprint(got) != "["+col+"]" {
			t.Errorf("%s=%q: bad filters = %v", col, bad, got)
		}
	}
	ok := SearchView{ColFilters: map[string]string{"size": ">10MB", "name": "*.jpg"}}
	if ids := computeSearchViewIDs(items, ok); len(ids) != 1 || len(searchViewBadFilters(ok)) != 0 {
		t.Fatalf("valid filters: ids=%v bad=%v", ids, searchViewBadFilters(ok))
	}
}

// The path filter applies to the full path the "Tam yol" column shows
// (drive letter included), with "\" and "/" treated alike.
func TestSearchView_PathFilterUsesFullPath(t *testing.T) {
	items := []SearchItem{
		{ID: 1, Name: "a.xlsx", RelPath: "Users/Master/a.xlsx", FullPath: `D:\Users\Master\a.xlsx`, Ext: "xlsx"},
		{ID: 2, Name: "b.xlsx", RelPath: "Temp/b.xlsx", FullPath: `D:\Temp\b.xlsx`, Ext: "xlsx"},
		{ID: 3, Name: "c.txt", RelPath: "foto/c.txt", FullPath: "/home/u/foto/c.txt", Ext: "txt"},
	}
	cases := map[string]string{
		"d:":           "[1 2]",
		`d:\users`:     "[1]",
		"d:/users":     "[1]",
		`\master\`:     "[1]",
		"/home/u":      "[3]",
		`\home\u\foto`: "[3]",
		"!d:":          "[3]",
		`d:\*\a.xlsx`:  "[1]",
		"master":       "[1]",
	}
	for f, want := range cases {
		ids := computeSearchViewIDs(items, SearchView{SortCol: "name", ColFilters: map[string]string{"path": f}})
		if got := fmt.Sprint(ids); got != want {
			t.Errorf("path filter %q = %s, want %s", f, got, want)
		}
	}
}
