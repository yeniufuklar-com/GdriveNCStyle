package ncommander

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

// scanFakeDrive answers files.list for the Drive scanner tests. children maps
// a folder ID to its items; fail maps a folder ID to an HTTP status returned
// for its listing; pageSize > 0 splits listings into pages of that size.
type scanFakeDrive struct {
	t        *testing.T
	children map[string][]map[string]any
	fail     map[string]int
	pageSize int
	// lenient turns the scanner parameter checks off (for List calls made
	// by GDriveFileSource itself).
	lenient bool

	mu       sync.Mutex
	listed   []string // folder IDs listed with "'<id>' in parents and trashed = false"
	problems []string
}

var (
	scanParentQ = regexp.MustCompile(`^'([^']+)' in parents and trashed = false$`)
	scanNameQ   = regexp.MustCompile(`^'([^']+)' in parents and name = '([^']+)' and mimeType = '([^']+)' and trashed = false$`)
)

const wantScanFields = "nextPageToken, files(id, name, mimeType, modifiedTime, size, md5Checksum, shortcutDetails, trashed)"

func (d *scanFakeDrive) problem(format string, args ...any) {
	d.mu.Lock()
	d.problems = append(d.problems, fmt.Sprintf(format, args...))
	d.mu.Unlock()
}

func (d *scanFakeDrive) service() *drive.Service {
	client := &http.Client{Transport: mockRoundTripper(d.roundTrip)}
	srv, err := drive.NewService(context.Background(), option.WithHTTPClient(client), option.WithoutAuthentication())
	if err != nil {
		d.t.Fatalf("drive.NewService: %v", err)
	}
	return srv
}

func scanJSONResponse(req *http.Request, status int, body any) *http.Response {
	b, _ := json.Marshal(body)
	resp := &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(string(b))),
		Request:    req,
	}
	resp.Header.Set("Content-Type", "application/json")
	return resp
}

func (d *scanFakeDrive) roundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet || !strings.HasSuffix(req.URL.Path, "/files") {
		d.problem("unexpected request %s %s", req.Method, req.URL.Path)
		return scanJSONResponse(req, http.StatusNotFound, map[string]any{}), nil
	}
	qs := req.URL.Query()
	q := qs.Get("q")

	// ResolveFolderID: one folder by name under a parent.
	if m := scanNameQ.FindStringSubmatch(q); m != nil {
		var out []map[string]any
		for _, f := range d.children[m[1]] {
			if f["name"] == m[2] && f["mimeType"] == m[3] {
				out = append(out, f)
			}
		}
		return scanJSONResponse(req, http.StatusOK, map[string]any{"files": out}), nil
	}

	m := scanParentQ.FindStringSubmatch(q)
	if m == nil {
		d.problem("unexpected q %q", q)
		return scanJSONResponse(req, http.StatusBadRequest, map[string]any{}), nil
	}
	id := m[1]
	d.mu.Lock()
	lenient := d.lenient
	if !lenient {
		d.listed = append(d.listed, id)
	}
	d.mu.Unlock()
	if !lenient {
		if got := qs.Get("fields"); got != wantScanFields {
			d.problem("fields = %q, want %q", got, wantScanFields)
		}
		if got := qs.Get("pageSize"); got != "1000" {
			d.problem("pageSize = %q, want 1000", got)
		}
		if qs.Get("supportsAllDrives") != "true" || qs.Get("includeItemsFromAllDrives") != "true" {
			d.problem("supportsAllDrives/includeItemsFromAllDrives not set: %v", qs)
		}
	}

	if status := d.fail[id]; status != 0 {
		return scanJSONResponse(req, status, map[string]any{"error": map[string]any{
			"code":    status,
			"message": "The user does not have sufficient permissions for this file.",
			"errors":  []map[string]any{{"reason": "insufficientFilePermissions", "message": "insufficient permissions"}},
		}}), nil
	}

	items := d.children[id]
	start := 0
	if tok := qs.Get("pageToken"); tok != "" {
		start, _ = strconv.Atoi(tok)
	}
	end := len(items)
	next := ""
	if d.pageSize > 0 && start+d.pageSize < len(items) {
		end = start + d.pageSize
		next = strconv.Itoa(end)
	}
	if start > len(items) {
		start = len(items)
	}
	return scanJSONResponse(req, http.StatusOK, map[string]any{
		"files":         items[start:end],
		"nextPageToken": next,
	}), nil
}

func (d *scanFakeDrive) check() {
	d.t.Helper()
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, p := range d.problems {
		d.t.Error(p)
	}
}

func driveFolder(id, name string) map[string]any {
	return map[string]any{"id": id, "name": name, "mimeType": FolderMimeType, "modifiedTime": "2026-12-01T10:00:00.000Z"}
}

func driveFile(id, name string, size int64, md5 string) map[string]any {
	return map[string]any{
		"id": id, "name": name, "mimeType": "application/octet-stream",
		"size": strconv.FormatInt(size, 10), "md5Checksum": md5,
		"modifiedTime": "2026-12-01T10:00:00.000Z",
	}
}

func TestGDriveScannerTree(t *testing.T) {
	fd := &scanFakeDrive{
		t: t,
		children: map[string][]map[string]any{
			"root": {driveFolder("idA", "A")},
			"idA":  {driveFile("idX", "x.bin", 3, "abc"), driveFolder("idB", "B"), driveFile("idY", "y.txt", 1, "def")},
			"idB":  {},
		},
		pageSize: 2, // A's listing spans two pages
	}
	src := NewGDriveFileSource(fd.service())

	scanner := NewTreeScanner(src)
	if _, ok := scanner.(*gdriveScanner); !ok {
		t.Fatalf("NewTreeScanner(GDriveFileSource) = %T, want *gdriveScanner", scanner)
	}
	var lastDirs, lastFiles int64
	res, err := scanner.Scan(context.Background(), "/", func(dirs, files int64) {
		lastDirs, lastFiles = dirs, files
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	fd.check()

	if got := strings.Join(sortedKeys(res.Entries), ","); got != "A,A/B,A/x.bin,A/y.txt" {
		t.Fatalf("keys = %s", got)
	}
	x := res.Entries["A/x.bin"]
	if len(x) != 1 {
		t.Fatalf("A/x.bin = %+v", x)
	}
	e := x[0]
	if e.Md5 != "abc" || e.DriveID != "idX" || e.MimeType != "application/octet-stream" || e.Size != 3 || e.IsDir {
		t.Fatalf("A/x.bin entry = %+v", e)
	}
	if e.FullPath != "/A/x.bin" || e.RelPath != "A/x.bin" || e.Name != "x.bin" {
		t.Fatalf("A/x.bin paths = %+v", e)
	}
	if e.Mtime == nil || e.Mtime.UTC().Format("2006-01-02T15:04:05") != "2026-12-01T10:00:00" || e.Mtime.Location().String() != "UTC" {
		t.Fatalf("A/x.bin Mtime = %v", e.Mtime)
	}
	if e.Uncomparable {
		t.Fatal("a regular file must be comparable")
	}
	b := res.Entries["A/B"][0]
	if !b.IsDir || b.DriveID != "idB" || b.FullPath != "/A/B" {
		t.Fatalf("A/B entry = %+v", b)
	}
	if res.Files != 2 || res.Dirs != 2 || res.Skipped != 0 || len(res.Unreadable) != 0 {
		t.Fatalf("Files=%d Dirs=%d Skipped=%d Unreadable=%v", res.Files, res.Dirs, res.Skipped, res.Unreadable)
	}
	if lastDirs != 2 || lastFiles != 2 {
		t.Fatalf("last progress = %d dirs, %d files", lastDirs, lastFiles)
	}

	// A non-root scan: keys are relative to /A and FullPath matches the path
	// GDriveFileSource.List gives for the same item.
	sub, err := NewTreeScanner(src).Scan(context.Background(), "/A", nil)
	if err != nil {
		t.Fatalf("Scan /A: %v", err)
	}
	if got := strings.Join(sortedKeys(sub.Entries), ","); got != "B,x.bin,y.txt" {
		t.Fatalf("/A keys = %s", got)
	}
	fd.check()
	fd.mu.Lock()
	fd.lenient = true
	fd.mu.Unlock()
	listed, err := src.List(context.Background(), "/A")
	if err != nil {
		t.Fatalf("List /A: %v", err)
	}
	for _, le := range listed {
		got := sub.Entries[le.Name]
		if len(got) != 1 || got[0].FullPath != le.FullPath {
			t.Fatalf("%s: scan FullPath %+v, List FullPath %q", le.Name, got, le.FullPath)
		}
	}
}

func TestGDriveScannerDuplicates(t *testing.T) {
	fd := &scanFakeDrive{
		t: t,
		children: map[string][]map[string]any{
			"root": {
				driveFile("r1", "rapor.pdf", 10, "m1"),
				driveFile("r2", "rapor.pdf", 20, "m2"),
				driveFolder("d1", "Dup"),
				driveFolder("d2", "Dup"),
			},
			"d1": {driveFile("c1", "c.txt", 1, "x")},
			"d2": {driveFile("c2", "c.txt", 2, "y")},
		},
	}
	res, err := NewTreeScanner(NewGDriveFileSource(fd.service())).Scan(context.Background(), "/", nil)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	fd.check()
	if got := res.Entries["rapor.pdf"]; len(got) != 2 {
		t.Fatalf("Entries[rapor.pdf] = %+v, want 2", got)
	}
	ids := map[string]bool{}
	for _, e := range res.Entries["rapor.pdf"] {
		ids[e.DriveID] = true
	}
	if !ids["r1"] || !ids["r2"] {
		t.Fatalf("both duplicates must be kept with their IDs: %v", ids)
	}
	// Same-named folders are not merged: both are listed, neither is entered.
	if got := res.Entries["Dup"]; len(got) != 2 {
		t.Fatalf("Entries[Dup] = %+v, want 2", got)
	}
	for k := range res.Entries {
		if strings.HasPrefix(k, "Dup/") {
			t.Fatalf("%q: duplicate-named folders must not be descended into", k)
		}
	}
}

func TestGDriveScannerGoogleDocAndShortcut(t *testing.T) {
	fd := &scanFakeDrive{
		t: t,
		children: map[string][]map[string]any{
			"root": {
				{"id": "doc1", "name": "Notlar", "mimeType": "application/vnd.google-apps.document", "modifiedTime": "2026-12-01T10:00:00Z"},
				{"id": "sc1", "name": "Kısayol", "mimeType": "application/vnd.google-apps.shortcut",
					"shortcutDetails": map[string]any{"targetId": "idA", "targetMimeType": FolderMimeType}},
				driveFile("f1", "a.bin", 1, "m"),
			},
		},
	}
	res, err := NewTreeScanner(NewGDriveFileSource(fd.service())).Scan(context.Background(), "/", nil)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	fd.check()
	doc := res.Entries["Notlar.docx"]
	if len(doc) != 1 {
		t.Fatalf("keys = %v, want the doc under its exported name Notlar.docx", sortedKeys(res.Entries))
	}
	if !doc[0].Uncomparable || doc[0].IsDir || doc[0].FullPath != "/Notlar.docx" || doc[0].MimeType != "application/vnd.google-apps.document" {
		t.Fatalf("doc entry = %+v", doc[0])
	}
	if res.Skipped != 1 {
		t.Fatalf("Skipped = %d, want 1 (the shortcut)", res.Skipped)
	}
	if got := res.SkippedPaths; len(got) != 1 || got["Kısayol"] != "shortcut" {
		t.Fatalf("SkippedPaths = %v, want {Kısayol: shortcut}", got)
	}
	if _, ok := res.Entries["Kısayol"]; ok {
		t.Fatal("a shortcut must not be recorded")
	}
	if res.Files != 2 || res.Dirs != 0 {
		t.Fatalf("Files=%d Dirs=%d, want 2/0", res.Files, res.Dirs)
	}
	fd.mu.Lock()
	defer fd.mu.Unlock()
	for _, id := range fd.listed {
		if id == "idA" {
			t.Fatal("a shortcut must not be followed")
		}
	}
}

func TestGDriveScannerUnreadableFolder(t *testing.T) {
	fd := &scanFakeDrive{
		t: t,
		children: map[string][]map[string]any{
			"root": {driveFolder("idA", "A")},
			"idA":  {driveFolder("idB", "B"), driveFolder("idC", "C")},
			"idB":  {driveFile("h", "hidden.txt", 1, "h")},
			"idC":  {driveFile("g", "g.txt", 1, "g")},
		},
		fail: map[string]int{"idB": http.StatusForbidden},
	}
	res, err := NewTreeScanner(NewGDriveFileSource(fd.service())).Scan(context.Background(), "/", nil)
	if err != nil {
		t.Fatalf("Scan must not fail on a subfolder error: %v", err)
	}
	fd.check()
	msg, ok := res.Unreadable["A/B"]
	if !ok || !strings.Contains(msg, "403") {
		t.Fatalf("Unreadable = %v, want A/B with the 403 error", res.Unreadable)
	}
	if _, ok := res.Entries["A/B"]; !ok {
		t.Fatal("the unreadable folder itself should still be listed")
	}
	if _, ok := res.Entries["A/B/hidden.txt"]; ok {
		t.Fatal("nothing under the unreadable folder may be recorded")
	}
	if _, ok := res.Entries["A/C/g.txt"]; !ok {
		t.Fatalf("scan must continue past the bad folder: %v", sortedKeys(res.Entries))
	}
}

func TestGDriveScannerRejectsVirtualRootAndSingleFile(t *testing.T) {
	fd := &scanFakeDrive{t: t, children: map[string][]map[string]any{"root": {}}}
	src := NewGDriveFileSource(fd.service())
	for _, root := range []string{SharedWithMeVirtualPath, "id:" + SharedWithMeVirtualID} {
		if _, err := NewTreeScanner(src).Scan(context.Background(), root, nil); err == nil {
			t.Fatalf("Scan(%q) must fail for the Shared-with-me virtual root", root)
		}
	}

	single := NewScopedGDriveFileSource(fd.service(), ScopedGDriveOptions{SingleFileID: "file1"})
	if _, err := NewTreeScanner(single).Scan(context.Background(), "/", nil); err == nil {
		t.Fatal("Scan must fail for a gdrive_link that points at a single file")
	}

	var nilSrc *GDriveFileSource
	if _, err := NewTreeScanner(nilSrc).Scan(context.Background(), "/", nil); err == nil {
		t.Fatal("Scan must fail for a nil Drive source")
	}

	fd.check()
	fd.mu.Lock()
	defer fd.mu.Unlock()
	if len(fd.listed) != 0 {
		t.Fatalf("no listing expected, got %v", fd.listed)
	}
}

func TestGDriveScannerRootErrorAndCancel(t *testing.T) {
	fd := &scanFakeDrive{
		t:        t,
		children: map[string][]map[string]any{"root": {driveFolder("idA", "A")}, "idA": {}},
		fail:     map[string]int{"root": http.StatusForbidden},
	}
	src := NewGDriveFileSource(fd.service())
	if _, err := NewTreeScanner(src).Scan(context.Background(), "/", nil); err == nil {
		t.Fatal("want error for an unreadable root")
	}
	if _, err := NewTreeScanner(src).Scan(context.Background(), "/missing", nil); err == nil {
		t.Fatal("want error for a root folder that does not exist")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewTreeScanner(src).Scan(ctx, "/", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	fd.check()
}

func TestGDriveScannerSkippedPaths(t *testing.T) {
	fd := &scanFakeDrive{
		t: t,
		children: map[string][]map[string]any{
			"root": {driveFolder("idA", "A")},
			"idA": {
				{"id": "sc1", "name": "S", "mimeType": driveShortcutMimeType,
					"shortcutDetails": map[string]any{"targetId": "idT", "targetMimeType": FolderMimeType}},
				driveFile("f1", `a\b`, 1, "m1"),
				driveFile("f2", "x/y", 1, "m2"),
				driveFile("f3", "..", 1, "m3"),
				driveFile("f4", "ok.txt", 1, "m4"),
			},
		},
	}
	res, err := NewTreeScanner(NewGDriveFileSource(fd.service())).Scan(context.Background(), "/", nil)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	fd.check()
	if res.Skipped != 4 {
		t.Fatalf("Skipped = %d, want 4", res.Skipped)
	}
	// A name containing "/" or a "." / ".." name has no rel path that could
	// match an item on the other side: counter only.
	want := map[string]string{"A/S": "shortcut", `A/a\b`: "unaddressable_name"}
	if len(res.SkippedPaths) != len(want) {
		t.Fatalf("SkippedPaths = %v, want %v", res.SkippedPaths, want)
	}
	for k, v := range want {
		if res.SkippedPaths[k] != v {
			t.Fatalf("SkippedPaths = %v, want %v", res.SkippedPaths, want)
		}
	}
	if got := strings.Join(sortedKeys(res.Entries), ","); got != "A,A/ok.txt" {
		t.Fatalf("keys = %s", got)
	}
}
