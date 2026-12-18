package ncommander

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
)

// sinkRecorder collects what a ScanSink receives.
type sinkRecorder struct {
	mu         sync.Mutex
	visits     map[string]int // parentRel -> times visited
	entries    []string       // RelPath of every visited entry
	unreadable map[string]string
}

func newSinkRecorder() *sinkRecorder {
	return &sinkRecorder{visits: map[string]int{}, unreadable: map[string]string{}}
}

func (r *sinkRecorder) sink(discard bool) *ScanSink {
	return &ScanSink{
		Discard: discard,
		Visit: func(parentRel string, entries []ScanEntry) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.visits[parentRel]++
			for _, e := range entries {
				r.entries = append(r.entries, e.RelPath)
			}
		},
		Unreadable: func(rel, reason string) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.unreadable[rel] = reason
		},
	}
}

func (r *sinkRecorder) sortedEntries() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := append([]string(nil), r.entries...)
	sort.Strings(out)
	return strings.Join(out, ",")
}

func sinkTree() *scanFakeSource {
	return &scanFakeSource{
		kind: SourceSFTP,
		tree: map[string][]FileEntry{
			"/r":     {fakeDir("/r", "a"), fakeFile("/r", "top.jpg", 1)},
			"/r/a":   {fakeDir("/r/a", "b"), fakeFile("/r/a", "mid.png", 2)},
			"/r/a/b": {fakeFile("/r/a/b", "deep.jpg", 3), fakeFile("/r/a/b", "deep.txt", 4)},
		},
	}
}

func TestScanSink_VisitsEveryDirOnce(t *testing.T) {
	for _, discard := range []bool{false, true} {
		rec := newSinkRecorder()
		ctx := WithScanSink(context.Background(), rec.sink(discard))
		res, err := NewTreeScanner(sinkTree()).Scan(ctx, "/r", nil)
		if err != nil {
			t.Fatalf("discard=%v Scan: %v", discard, err)
		}
		if got, want := rec.sortedEntries(), "a,a/b,a/b/deep.jpg,a/b/deep.txt,a/mid.png,top.jpg"; got != want {
			t.Fatalf("discard=%v visited entries = %s, want %s", discard, got, want)
		}
		for _, dir := range []string{"", "a", "a/b"} {
			if rec.visits[dir] != 1 {
				t.Fatalf("discard=%v dir %q visited %d times, want 1", discard, dir, rec.visits[dir])
			}
		}
		if res.Files != 4 || res.Dirs != 2 {
			t.Fatalf("discard=%v Files=%d Dirs=%d, want 4 and 2", discard, res.Files, res.Dirs)
		}
		if discard && len(res.Entries) != 0 {
			t.Fatalf("Discard must keep Entries empty, got %v", sortedKeys(res.Entries))
		}
		if !discard && len(res.Entries) != 6 {
			t.Fatalf("without Discard Entries = %v, want 6 keys", sortedKeys(res.Entries))
		}
	}
}

func TestScanSink_UnreadableReported(t *testing.T) {
	src := sinkTree()
	src.fail = map[string]error{"/r/a/b": errors.New("permission denied")}
	rec := newSinkRecorder()
	res, err := NewTreeScanner(src).Scan(WithScanSink(context.Background(), rec.sink(true)), "/r", nil)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if !strings.Contains(rec.unreadable["a/b"], "permission denied") {
		t.Fatalf("sink unreadable = %v, want a/b", rec.unreadable)
	}
	if _, ok := res.Unreadable["a/b"]; !ok {
		t.Fatalf("result Unreadable = %v, want a/b too", res.Unreadable)
	}
}

func TestScanSink_NoSinkUnchanged(t *testing.T) {
	res, err := NewTreeScanner(sinkTree()).Scan(context.Background(), "/r", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 6 {
		t.Fatalf("Entries = %v", sortedKeys(res.Entries))
	}
}

func TestScanSink_GDriveScannerVisits(t *testing.T) {
	fd := &scanFakeDrive{
		t: t,
		children: map[string][]map[string]any{
			"root": {driveFolder("idA", "A")},
			"idA":  {driveFile("idX", "x.jpg", 3, "abc"), driveFolder("idB", "B")},
			"idB":  {driveFile("idY", "y.jpg", 1, "def")},
		},
		fail: map[string]int{},
	}
	rec := newSinkRecorder()
	res, err := NewTreeScanner(NewGDriveFileSource(fd.service())).Scan(WithScanSink(context.Background(), rec.sink(true)), "/", nil)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if got, want := rec.sortedEntries(), "A,A/B,A/B/y.jpg,A/x.jpg"; got != want {
		t.Fatalf("visited = %s, want %s", got, want)
	}
	if len(res.Entries) != 0 || res.Files != 2 {
		t.Fatalf("Entries=%d Files=%d, want 0 and 2", len(res.Entries), res.Files)
	}
}

// Search must look inside same-named Drive folders too (the diff list skips
// them because their paths are ambiguous).
func TestScanSink_GDriveEntersDuplicateFolders(t *testing.T) {
	fd := &scanFakeDrive{
		t: t,
		children: map[string][]map[string]any{
			"root": {driveFolder("id1", "Foto"), driveFolder("id2", "Foto")},
			"id1":  {driveFile("f1", "a.jpg", 1, "m1")},
			"id2":  {driveFile("f2", "b.jpg", 1, "m2")},
		},
		fail: map[string]int{"never": http.StatusForbidden},
	}
	rec := newSinkRecorder()
	sink := rec.sink(true)
	sink.EnterDuplicateDirs = true
	if _, err := NewTreeScanner(NewGDriveFileSource(fd.service())).Scan(WithScanSink(context.Background(), sink), "/", nil); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if got, want := rec.sortedEntries(), "Foto,Foto,Foto/a.jpg,Foto/b.jpg"; got != want {
		t.Fatalf("visited = %s, want %s", got, want)
	}
}
