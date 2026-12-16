package ncommander

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"
)

// scanFakeSource is an in-memory FileSource for scanner tests. Only Kind and
// List are implemented; the embedded nil interface panics on anything else.
type scanFakeSource struct {
	FileSource
	kind  FileSourceKind
	tree  map[string][]FileEntry // dir path -> children
	fail  map[string]error       // dir path -> List error
	block map[string]bool        // dir path -> List blocks until ctx is done
}

func (s *scanFakeSource) Kind() FileSourceKind { return s.kind }

func (s *scanFakeSource) List(ctx context.Context, p string) ([]FileEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.block[p] {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err := s.fail[p]; err != nil {
		return nil, err
	}
	children, ok := s.tree[p]
	if !ok {
		return nil, errors.New("no such dir: " + p)
	}
	return children, nil
}

// Stat answers like a remote source: a listed (or blocked/failing) folder
// is a directory; anything else does not exist.
func (s *scanFakeSource) Stat(ctx context.Context, p string) (*FileEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.fail[p]; err != nil {
		return nil, err
	}
	if _, ok := s.tree[p]; ok || s.block[p] {
		return &FileEntry{Name: filepath.Base(p), FullPath: p, IsDir: true}, nil
	}
	return nil, os.ErrNotExist
}

func fakeDir(parent, name string) FileEntry {
	return FileEntry{Name: name, FullPath: parent + "/" + name, IsDir: true}
}

func fakeFile(parent, name string, size int64) FileEntry {
	t := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	return FileEntry{Name: name, FullPath: parent + "/" + name, Size: size, ModifiedUtc: &t}
}

func sortedKeys(m map[string][]ScanEntry) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestGenericScannerLocalTree(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "e"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a", "b", "c.txt"), []byte("ccc"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a", "d.txt"), []byte("d"), 0o644); err != nil {
		t.Fatal(err)
	}

	var lastDirs, lastFiles int64
	res, err := NewTreeScanner(NewLocalFileSource()).Scan(context.Background(), root, func(dirs, files int64) {
		lastDirs, lastFiles = dirs, files
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	want := []string{"a", "a/b", "a/b/c.txt", "a/d.txt", "e"}
	if got := sortedKeys(res.Entries); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("keys = %v, want %v", got, want)
	}
	if res.Files != 2 || res.Dirs != 3 {
		t.Fatalf("Files=%d Dirs=%d, want 2 and 3", res.Files, res.Dirs)
	}
	if len(res.Unreadable) != 0 || res.Skipped != 0 {
		t.Fatalf("Unreadable=%v Skipped=%d, want none", res.Unreadable, res.Skipped)
	}
	c := res.Entries["a/b/c.txt"]
	if len(c) != 1 || c[0].Size != 3 || c[0].IsDir || c[0].Mtime == nil || c[0].Name != "c.txt" ||
		c[0].RelPath != "a/b/c.txt" || c[0].FullPath != filepath.Join(root, "a", "b", "c.txt") {
		t.Fatalf("c.txt entry = %+v", c)
	}
	if e := res.Entries["e"]; len(e) != 1 || !e[0].IsDir {
		t.Fatalf("e entry = %+v", e)
	}
	if lastDirs != 3 || lastFiles != 2 {
		t.Fatalf("last progress = (%d, %d), want (3, 2)", lastDirs, lastFiles)
	}
}

func TestGenericScannerSkipsSymlink(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("symlink test runs on Linux only")
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a", "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "a"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	res, err := NewTreeScanner(NewLocalFileSource()).Scan(context.Background(), root, nil)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if res.Skipped != 1 {
		t.Fatalf("Skipped = %d, want 1", res.Skipped)
	}
	if got := res.SkippedPaths; len(got) != 1 || got["link"] != "symlink" {
		t.Fatalf("SkippedPaths = %v, want {link: symlink}", got)
	}
	for k := range res.Entries {
		if k == "link" || strings.HasPrefix(k, "link/") {
			t.Fatalf("symlink entry %q must not be scanned", k)
		}
	}
	if _, ok := res.Entries["a/f.txt"]; !ok {
		t.Fatalf("a/f.txt missing: %v", sortedKeys(res.Entries))
	}
}

func TestGenericScannerUnreadableSubdir(t *testing.T) {
	src := &scanFakeSource{
		kind: SourceSFTP,
		tree: map[string][]FileEntry{
			"/root":      {fakeDir("/root", "bad"), fakeDir("/root", "good"), fakeFile("/root", "top.txt", 1)},
			"/root/good": {fakeFile("/root/good", "g.txt", 2)},
			"/root/bad":  {fakeFile("/root/bad", "hidden.txt", 3)},
		},
		fail: map[string]error{"/root/bad": errors.New("permission denied")},
	}
	res, err := NewTreeScanner(src).Scan(context.Background(), "/root", nil)
	if err != nil {
		t.Fatalf("Scan must not fail on a subfolder error: %v", err)
	}
	if msg := res.Unreadable["bad"]; !strings.Contains(msg, "permission denied") {
		t.Fatalf("Unreadable[bad] = %q, want the List error", msg)
	}
	for k := range res.Entries {
		if strings.HasPrefix(k, "bad/") {
			t.Fatalf("entry %q under unreadable folder must not exist", k)
		}
	}
	if _, ok := res.Entries["bad"]; !ok {
		t.Fatalf("the unreadable folder itself should still be listed: %v", sortedKeys(res.Entries))
	}
	if _, ok := res.Entries["good/g.txt"]; !ok {
		t.Fatalf("scan must continue past the bad folder: %v", sortedKeys(res.Entries))
	}
}

func TestGenericScannerTimeout(t *testing.T) {
	old := diffDirTimeoutOverride
	diffDirTimeoutOverride = 100 * time.Millisecond
	t.Cleanup(func() { diffDirTimeoutOverride = old })

	src := &scanFakeSource{
		kind: SourceFTP,
		tree: map[string][]FileEntry{
			"/root": {fakeDir("/root", "slow"), fakeFile("/root", "f.txt", 1)},
		},
		block: map[string]bool{"/root/slow": true},
	}
	start := time.Now()
	res, err := NewTreeScanner(src).Scan(context.Background(), "/root", nil)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("scan took %v, timeout not applied", time.Since(start))
	}
	if _, ok := res.Unreadable["slow"]; !ok {
		t.Fatalf("Unreadable = %v, want slow", res.Unreadable)
	}
	if _, ok := res.Entries["f.txt"]; !ok {
		t.Fatalf("f.txt missing: %v", sortedKeys(res.Entries))
	}
}

func TestGenericScannerRootError(t *testing.T) {
	src := &scanFakeSource{
		kind: SourceNCShare,
		tree: map[string][]FileEntry{},
		fail: map[string]error{"/root": errors.New("connection refused")},
	}
	res, err := NewTreeScanner(src).Scan(context.Background(), "/root", nil)
	if err == nil {
		t.Fatalf("want error for unreadable root, got result %+v", res)
	}
	if !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("error = %v, want the List error", err)
	}

	// A missing local root must be an error too (LocalFileSource.List would
	// otherwise fall back to the drive list).
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	if _, err := NewTreeScanner(NewLocalFileSource()).Scan(context.Background(), missing, nil); err == nil {
		t.Fatal("want error for missing local root")
	}
}

func TestGenericScannerCancel(t *testing.T) {
	src := &scanFakeSource{
		kind: SourceSFTP,
		tree: map[string][]FileEntry{"/root": {fakeFile("/root", "f.txt", 1)}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewTreeScanner(src).Scan(ctx, "/root", nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestGenericScannerCancelDuringScan(t *testing.T) {
	src := &scanFakeSource{
		kind:  SourceSFTP,
		tree:  map[string][]FileEntry{"/root": {fakeDir("/root", "slow")}},
		block: map[string]bool{"/root/slow": true},
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	_, err := NewTreeScanner(src).Scan(ctx, "/root", nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestGenericScannerSkipsVirtualPaths(t *testing.T) {
	// (A foreign path fails the whole scan: TestScannerFailsClosedOnForeignRootEntries.)
	src := &scanFakeSource{
		kind: SourceNCShare,
		tree: map[string][]FileEntry{
			"/root": {
				{Name: "__shared__", FullPath: "/root/__shared__", IsDir: true, IsVirtual: true},
				fakeFile("/root", "ok.txt", 1),
			},
		},
	}
	res, err := NewTreeScanner(src).Scan(context.Background(), "/root", nil)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if res.Skipped != 1 || res.Files != 1 || res.Dirs != 0 {
		t.Fatalf("Skipped=%d Files=%d Dirs=%d, want 1/1/0", res.Skipped, res.Files, res.Dirs)
	}
	if got := res.SkippedPaths; len(got) != 1 || got["__shared__"] != "virtual" {
		t.Fatalf("SkippedPaths = %v, want {__shared__: virtual}", got)
	}
	if got := sortedKeys(res.Entries); strings.Join(got, ",") != "ok.txt" {
		t.Fatalf("keys = %v", got)
	}
}

func TestGenericScannerNFCKeysAndDuplicates(t *testing.T) {
	nfd := "cafe\u0301"
	nfc := "caf\u00e9"
	src := &scanFakeSource{
		kind: SourceNCShare,
		tree: map[string][]FileEntry{
			"/root": {fakeFile("/root", nfd, 1), fakeFile("/root", nfc, 2)},
		},
	}
	res, err := NewTreeScanner(src).Scan(context.Background(), "/root", nil)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	got := res.Entries[nfc]
	if len(got) != 2 {
		t.Fatalf("Entries[NFC] = %+v, want 2 (duplicate)", got)
	}
	paths := map[string]bool{}
	for _, e := range got {
		if e.Name != nfc || e.RelPath != nfc {
			t.Fatalf("Name/RelPath must be NFC: %+v", e)
		}
		paths[e.FullPath] = true
	}
	if !paths["/root/"+nfd] || !paths["/root/"+nfc] {
		t.Fatalf("FullPath must keep the original form: %v", paths)
	}
}

func TestRelPathFor(t *testing.T) {
	cases := []struct {
		kind       FileSourceKind
		root, full string
		want       string
		ok         bool
	}{
		{SourceLocal, `C:\Veri`, `C:\Veri\a\b.txt`, "a/b.txt", true},
		{SourceLocal, `C:\Veri\`, `C:\Veri\a`, "a", true},
		{SourceLocal, `C:\`, `C:\a\b`, "a/b", true},
		{SourceLocal, `C:\Veri`, `C:\Veri`, "", true},
		{SourceLocal, `C:\Veri`, `C:\Veriler\x`, "", false},
		{SourceLocal, `C:\Veri`, `D:\Veri\x`, "", false},
		{SourceLocal, "/home/u/data", "/home/u/data/a/b.txt", "a/b.txt", true},
		{SourceLocal, "/home/u/data", `/home/u/data/we\ird`, `we\ird`, true},
		{SourceLocal, "/", "/etc/x", "etc/x", true},
		{SourceFTP, "/pub", "/pub/x/y", "x/y", true},
		{SourceFTP, "/pub/", "/pub/x/", "x", true},
		{SourceFTP, "/pub", "/public/x", "", false},
		{SourceFTP, "/pub", "/other/x", "", false},
		{SourceSFTP, "/", "/x", "x", true},
		{SourceNCShare, "", "/x/y", "x/y", true},
	}
	for _, c := range cases {
		got, ok := relPathFor(c.kind, c.root, c.full)
		if got != c.want || ok != c.ok {
			t.Errorf("relPathFor(%s, %q, %q) = (%q, %v), want (%q, %v)", c.kind, c.root, c.full, got, ok, c.want, c.ok)
		}
	}
}

func TestNormNameNFC(t *testing.T) {
	if got := normName("cafe\u0301"); got != "caf\u00e9" {
		t.Fatalf("normName(NFD) = %q, want NFC café", got)
	}
	if got := normName("İstanbul/ılık"); got != "İstanbul/ılık" {
		t.Fatalf("normName must not change Turkish letters: %q", got)
	}
}

func TestGenericScannerSkipsSpecialFiles(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("FIFO test runs on Linux only")
	}
	root := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(root, "pipe"), 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := NewTreeScanner(NewLocalFileSource()).Scan(context.Background(), root, nil)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if res.Skipped != 1 || res.Files != 1 {
		t.Fatalf("Skipped=%d Files=%d, want 1/1", res.Skipped, res.Files)
	}
	if got := res.SkippedPaths; len(got) != 1 || got["pipe"] != "special" {
		t.Fatalf("SkippedPaths = %v, want {pipe: special}", got)
	}
	if _, ok := res.Entries["pipe"]; ok {
		t.Fatal("FIFO must be skipped")
	}
}

// ctxDeafSource is a FileSource whose List ignores ctx entirely, like a driver
// stuck in a syscall. Paths in hang block until release is closed; paths in
// spin busy-wait until the caller's deadline has passed and then report
// success (a List that swallows the deadline and returns a nil error).
type ctxDeafSource struct {
	FileSource
	kind    FileSourceKind
	tree    map[string][]FileEntry
	hang    map[string]bool
	spin    map[string]bool
	release chan struct{}
}

func (s *ctxDeafSource) Kind() FileSourceKind { return s.kind }

func (s *ctxDeafSource) Stat(ctx context.Context, p string) (*FileEntry, error) {
	if _, ok := s.tree[p]; ok {
		return &FileEntry{Name: filepath.Base(p), FullPath: p, IsDir: true}, nil
	}
	return nil, os.ErrNotExist
}

func (s *ctxDeafSource) List(ctx context.Context, p string) ([]FileEntry, error) {
	if s.hang[p] {
		<-s.release
	}
	if s.spin[p] {
		if dl, ok := ctx.Deadline(); ok {
			for time.Now().Before(dl) {
			}
		}
	}
	children, ok := s.tree[p]
	if !ok {
		return nil, errors.New("no such dir: " + p)
	}
	return children, nil
}

func TestGenericScannerTimeoutListIgnoresCtx(t *testing.T) {
	old := diffDirTimeoutOverride
	diffDirTimeoutOverride = 100 * time.Millisecond
	t.Cleanup(func() { diffDirTimeoutOverride = old })

	src := &ctxDeafSource{
		kind: SourceSFTP,
		tree: map[string][]FileEntry{
			"/root":       {fakeDir("/root", "stuck"), fakeFile("/root", "f.txt", 1)},
			"/root/stuck": {fakeFile("/root/stuck", "late.txt", 1)},
		},
		hang:    map[string]bool{"/root/stuck": true},
		release: make(chan struct{}),
	}
	t.Cleanup(func() { close(src.release) })

	done := make(chan struct{})
	var res *ScanResult
	var err error
	go func() {
		defer close(done)
		res, err = NewTreeScanner(src).Scan(context.Background(), "/root", nil)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("scan did not finish while List ignored ctx")
	}
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if msg, ok := res.Unreadable["stuck"]; !ok || !strings.Contains(msg, errDiffDirTimeout.Error()) {
		t.Fatalf("Unreadable = %v, want stuck marked as timed out", res.Unreadable)
	}
	if _, ok := res.Entries["stuck"]; !ok {
		t.Fatalf("the timed-out folder itself should still be listed: %v", sortedKeys(res.Entries))
	}
	if _, ok := res.Entries["stuck/late.txt"]; ok {
		t.Fatal("nothing under the timed-out folder may be recorded")
	}
	if _, ok := res.Entries["f.txt"]; !ok {
		t.Fatalf("f.txt missing: %v", sortedKeys(res.Entries))
	}
}

func TestGenericScannerExpiredListWithNilErrorIsUnreadable(t *testing.T) {
	old := diffDirTimeoutOverride
	diffDirTimeoutOverride = 30 * time.Millisecond
	t.Cleanup(func() { diffDirTimeoutOverride = old })

	tree := map[string][]FileEntry{"/root": nil}
	spin := map[string]bool{}
	for i := 0; i < 12; i++ {
		name := "s" + string(rune('a'+i))
		dir := "/root/" + name
		tree["/root"] = append(tree["/root"], fakeDir("/root", name))
		tree[dir] = []FileEntry{fakeFile(dir, "x.txt", 1)}
		spin[dir] = true
	}
	src := &ctxDeafSource{kind: SourceSFTP, tree: tree, spin: spin}

	res, err := NewTreeScanner(src).Scan(context.Background(), "/root", nil)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	for i := 0; i < 12; i++ {
		name := "s" + string(rune('a'+i))
		if _, ok := res.Unreadable[name]; !ok {
			t.Errorf("%s: a List that returned after its deadline must be Unreadable, got Unreadable=%v", name, res.Unreadable)
		}
		if _, ok := res.Entries[name+"/x.txt"]; ok {
			t.Errorf("%s/x.txt must not be recorded from an expired listing", name)
		}
	}
}
