package ncommander

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

// batchFakeDrive answers files.list both per folder ("'<id>' in parents and
// trashed = false") and in batches ("('<a>' in parents or '<b>' in parents)
// and trashed = false"). Every returned item carries its parents, worked out
// from children (an item listed under two folders has both as parents).
type batchFakeDrive struct {
	t         *testing.T
	children  map[string][]map[string]any
	fail      map[string]int // folder ID → HTTP status for its per-folder listing
	failBatch bool           // every batched listing fails
	pageSize  int

	mu      sync.Mutex
	single  []string   // folder IDs listed one by one
	batches [][]string // folder IDs of each batched listing (first page)
}

var batchQ = regexp.MustCompile(`^\(('[^']+' in parents(?: or '[^']+' in parents)*)\) and trashed = false$`)
var batchID = regexp.MustCompile(`'([^']+)' in parents`)

func (d *batchFakeDrive) service() *drive.Service {
	client := &http.Client{Transport: mockRoundTripper(d.roundTrip)}
	srv, err := drive.NewService(context.Background(), option.WithHTTPClient(client), option.WithoutAuthentication())
	if err != nil {
		d.t.Fatalf("drive.NewService: %v", err)
	}
	return srv
}

func (d *batchFakeDrive) parentsOf(id string) []string {
	var ps []string
	for p, items := range d.children {
		for _, it := range items {
			if it["id"] == id {
				ps = append(ps, p)
			}
		}
	}
	sort.Strings(ps)
	return ps
}

func (d *batchFakeDrive) items(ids []string) []map[string]any {
	seen := map[string]bool{}
	var out []map[string]any
	for _, id := range ids {
		for _, it := range d.children[id] {
			iid := it["id"].(string)
			if seen[iid] {
				continue
			}
			seen[iid] = true
			c := map[string]any{}
			for k, v := range it {
				c[k] = v
			}
			c["parents"] = d.parentsOf(iid)
			out = append(out, c)
		}
	}
	return out
}

func (d *batchFakeDrive) roundTrip(req *http.Request) (*http.Response, error) {
	qs := req.URL.Query()
	q := qs.Get("q")
	var ids []string
	batched := false
	if m := scanParentQ.FindStringSubmatch(q); m != nil {
		ids = []string{m[1]}
	} else if m := batchQ.FindStringSubmatch(q); m != nil {
		batched = true
		for _, mm := range batchID.FindAllStringSubmatch(m[1], -1) {
			ids = append(ids, mm[1])
		}
		if !strings.Contains(qs.Get("fields"), "parents") {
			d.t.Errorf("batched listing without parents in fields: %q", qs.Get("fields"))
		}
	} else {
		d.t.Errorf("unexpected q %q", q)
		return scanJSONResponse(req, http.StatusBadRequest, map[string]any{}), nil
	}
	if qs.Get("supportsAllDrives") != "true" || qs.Get("includeItemsFromAllDrives") != "true" {
		d.t.Errorf("supportsAllDrives/includeItemsFromAllDrives not set: %v", qs)
	}
	tok := qs.Get("pageToken")
	d.mu.Lock()
	if tok == "" {
		if batched {
			d.batches = append(d.batches, ids)
		} else {
			d.single = append(d.single, ids[0])
		}
	}
	d.mu.Unlock()

	fail := 0
	if batched && d.failBatch {
		fail = http.StatusBadRequest
	}
	if !batched {
		fail = d.fail[ids[0]]
	}
	if fail != 0 {
		return scanJSONResponse(req, fail, map[string]any{"error": map[string]any{
			"code": fail, "message": "listing refused",
			"errors": []map[string]any{{"reason": "invalid", "message": "listing refused"}},
		}}), nil
	}

	all := d.items(ids)
	start := 0
	if tok != "" {
		start, _ = strconv.Atoi(tok)
	}
	end, next := len(all), ""
	if d.pageSize > 0 && start+d.pageSize < len(all) {
		end = start + d.pageSize
		next = strconv.Itoa(end)
	}
	if start > len(all) {
		start = len(all)
	}
	return scanJSONResponse(req, http.StatusOK, map[string]any{"files": all[start:end], "nextPageToken": next}), nil
}

// searchScanCollect runs scanner as the search does (streaming sink, same-name
// sibling folders entered) and returns every streamed entry and unreadable
// folder as sorted lines, plus the final progress.
func searchScanCollect(t *testing.T, sc TreeScanner, root string) (entries, unreadable []string, dirs, files int64) {
	t.Helper()
	var mu sync.Mutex
	sink := &ScanSink{
		Discard:            true,
		EnterDuplicateDirs: true,
		Visit: func(_ string, es []ScanEntry) {
			mu.Lock()
			defer mu.Unlock()
			for _, e := range es {
				entries = append(entries, fmt.Sprintf("%s|%s|%s|%v|%d|%s", e.RelPath, e.FullPath, e.DriveID, e.IsDir, e.Size, e.Md5))
			}
		},
		Unreadable: func(rel, _ string) {
			mu.Lock()
			defer mu.Unlock()
			unreadable = append(unreadable, rel)
		},
	}
	_, err := sc.Scan(WithScanSink(context.Background(), sink), root, func(d, f int64) { dirs, files = d, f })
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	sort.Strings(entries)
	sort.Strings(unreadable)
	return entries, unreadable, dirs, files
}

func withDriveBatchParents(t *testing.T, n int) {
	t.Helper()
	old := driveBatchParents
	driveBatchParents = n
	t.Cleanup(func() { driveBatchParents = old })
}

// searchTestTree: same-name sibling folders (dup ×2), a folder (S) and a file
// (F) with two parents, a Google Doc, a shortcut and three levels.
func searchTestTree() map[string][]map[string]any {
	return map[string][]map[string]any{
		"root": {
			driveFolder("idA", "A"), driveFolder("idB", "B"),
			driveFolder("idD1", "dup"), driveFolder("idD2", "dup"),
			driveFile("idF0", "f0.txt", 1, "m0"),
			{"id": "idSc", "name": "sc", "mimeType": driveShortcutMimeType,
				"shortcutDetails": map[string]any{"targetId": "idA", "targetMimeType": FolderMimeType}},
		},
		"idA":    {driveFile("idA1", "a1.jpg", 2, "ma1"), driveFolder("idS", "S"), driveFile("idF", "F.jpg", 3, "mf")},
		"idB":    {driveFolder("idS", "S"), driveFile("idF", "F.jpg", 3, "mf"), driveFile("idB1", "b1.jpg", 4, "mb1"), {"id": "idG", "name": "Notes", "mimeType": "application/vnd.google-apps.document"}},
		"idD1":   {driveFile("idX1", "x.jpg", 5, "mx")},
		"idD2":   {driveFile("idX2", "x.jpg", 5, "mx")},
		"idS":    {driveFile("idS1", "s1.jpg", 6, "ms1"), driveFolder("idDeep", "deep")},
		"idDeep": {driveFile("idDp", "d.jpg", 7, "md")},
	}
}

func TestDriveFastSearch_EqualsTreeScan(t *testing.T) {
	withDriveBatchParents(t, 2) // level 1 needs two batches
	tree := &batchFakeDrive{t: t, children: searchTestTree(), pageSize: 2}
	wantE, wantU, wantD, wantF := searchScanCollect(t, NewTreeScanner(NewGDriveFileSource(tree.service())), "/")

	fast := &batchFakeDrive{t: t, children: searchTestTree(), pageSize: 2}
	sc := newSearchTreeScanner(NewGDriveFileSource(fast.service()), nil)
	if g, ok := sc.(*gdriveScanner); !ok || !g.batched {
		t.Fatalf("newSearchTreeScanner(Drive) = %T, want batched *gdriveScanner", sc)
	}
	gotE, gotU, gotD, gotF := searchScanCollect(t, sc, "/")

	if strings.Join(gotE, "\n") != strings.Join(wantE, "\n") {
		t.Fatalf("entries differ\nfast:\n%s\ntree:\n%s", strings.Join(gotE, "\n"), strings.Join(wantE, "\n"))
	}
	if len(gotU) != 0 || len(wantU) != 0 {
		t.Fatalf("unreadable fast=%v tree=%v", gotU, wantU)
	}
	if gotD != wantD || gotF != wantF {
		t.Fatalf("progress fast=%d/%d tree=%d/%d", gotD, gotF, wantD, wantF)
	}
	// Both copies of S/deep under A and B, both dup folders.
	for _, want := range []string{"A/S/deep/d.jpg|/A/S/deep/d.jpg", "B/S/deep/d.jpg|/B/S/deep/d.jpg", "dup/x.jpg|/dup/x.jpg|idX1", "dup/x.jpg|/dup/x.jpg|idX2", "A/F.jpg|", "B/F.jpg|"} {
		found := false
		for _, e := range gotE {
			if strings.HasPrefix(e, want) {
				found = true
			}
		}
		if !found {
			t.Errorf("missing %s", want)
		}
	}

	fast.mu.Lock()
	defer fast.mu.Unlock()
	if len(fast.single) != 1 || fast.single[0] != "root" {
		t.Fatalf("per-folder listings = %v, want only root", fast.single)
	}
	for _, b := range fast.batches {
		if len(b) > 2 {
			t.Fatalf("batch %v larger than driveBatchParents", b)
		}
		seen := map[string]bool{}
		for _, id := range b {
			if seen[id] {
				t.Fatalf("batch %v lists a folder twice", b)
			}
			seen[id] = true
		}
	}
	tree.mu.Lock()
	defer tree.mu.Unlock()
	if len(fast.batches)+len(fast.single) >= len(tree.single) {
		t.Fatalf("fast path made %d listings, tree scan %d", len(fast.batches)+len(fast.single), len(tree.single))
	}
}

func TestDriveFastSearch_FallbackOnError(t *testing.T) {
	withDriveBatchParents(t, 2)
	children := searchTestTree()
	fail := map[string]int{"idD2": http.StatusForbidden}
	tree := &batchFakeDrive{t: t, children: children, fail: fail}
	wantE, wantU, wantD, wantF := searchScanCollect(t, NewTreeScanner(NewGDriveFileSource(tree.service())), "/")

	var logged []string
	fast := &batchFakeDrive{t: t, children: children, fail: fail, failBatch: true}
	sc := newSearchTreeScanner(NewGDriveFileSource(fast.service()), func(msg string) { logged = append(logged, msg) })
	gotE, gotU, gotD, gotF := searchScanCollect(t, sc, "/")

	if strings.Join(gotE, "\n") != strings.Join(wantE, "\n") {
		t.Fatalf("entries differ\nfast:\n%s\ntree:\n%s", strings.Join(gotE, "\n"), strings.Join(wantE, "\n"))
	}
	if strings.Join(gotU, ",") != "dup" || strings.Join(wantU, ",") != "dup" {
		t.Fatalf("unreadable fast=%v tree=%v, want [dup]", gotU, wantU)
	}
	if gotD != wantD || gotF != wantF {
		t.Fatalf("progress fast=%d/%d tree=%d/%d", gotD, gotF, wantD, wantF)
	}
	if len(logged) != 1 {
		t.Fatalf("fallback logged %d times: %v", len(logged), logged)
	}
	fast.mu.Lock()
	defer fast.mu.Unlock()
	// Batches of the failing level may already be in flight; no deeper
	// level is listed in batches once one failed.
	for _, b := range fast.batches {
		for _, id := range b {
			if id == "idS" || id == "idDeep" {
				t.Fatalf("batched listing after the first failure: %v", fast.batches)
			}
		}
	}
}

func TestDriveFastSearch_ShortcutsNotFollowed(t *testing.T) {
	fast := &batchFakeDrive{t: t, children: map[string][]map[string]any{
		"root": {
			{"id": "idSc", "name": "to-target", "mimeType": driveShortcutMimeType,
				"shortcutDetails": map[string]any{"targetId": "idT", "targetMimeType": FolderMimeType}},
			driveFolder("idA", "A"),
		},
		"idA": {{"id": "idSc2", "name": "pic.jpg", "mimeType": driveShortcutMimeType,
			"shortcutDetails": map[string]any{"targetId": "idP", "targetMimeType": "image/jpeg"}}},
		"idT": {driveFile("idTF", "t.jpg", 1, "mt")},
	}}
	got, _, _, _ := searchScanCollect(t, newSearchTreeScanner(NewGDriveFileSource(fast.service()), nil), "/")
	if strings.Join(got, ",") != "A|/A|idA|true|0|" {
		t.Fatalf("entries = %v, want only folder A", got)
	}
	fast.mu.Lock()
	defer fast.mu.Unlock()
	for _, b := range fast.batches {
		for _, id := range b {
			if id == "idT" {
				t.Fatal("shortcut target was listed")
			}
		}
	}
}
