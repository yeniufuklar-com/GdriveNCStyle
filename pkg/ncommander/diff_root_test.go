package ncommander

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jlaffaye/ftp"
)

// remoteLikeSource behaves like the FTP/SFTP/NCShare sources: List and Stat
// normalise their path argument ("pub" → "/pub") and List returns FullPaths
// under the normalised path. A missing folder lists as empty (like an FTP
// LIST of a missing directory); only Stat tells it is missing.
type remoteLikeSource struct {
	FileSource
	kind FileSourceKind
	tree map[string][]FileEntry // normalised dir path -> children
}

func (s *remoteLikeSource) Kind() FileSourceKind { return s.kind }

func remoteNorm(p string) string {
	return path.Clean("/" + strings.ReplaceAll(p, `\`, "/"))
}

func (s *remoteLikeSource) List(ctx context.Context, p string) ([]FileEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.tree[remoteNorm(p)], nil
}

func (s *remoteLikeSource) Stat(ctx context.Context, p string) (*FileEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n := remoteNorm(p)
	if _, ok := s.tree[n]; ok {
		return &FileEntry{Name: path.Base(n), FullPath: n, IsDir: true}, nil
	}
	for _, children := range s.tree {
		for _, c := range children {
			if c.FullPath == n {
				e := c
				return &e, nil
			}
		}
	}
	return nil, os.ErrNotExist
}

func TestRunDiffCompareNormalisesRemoteRoot(t *testing.T) {
	src := &remoteLikeSource{kind: SourceFTP, tree: map[string][]FileEntry{
		"/":    {fakeDir("", "pub")},
		"/pub": {fakeFile("/pub", "x.txt", 3)},
	}}
	m := NewManager(nil, nil, nil)
	m.remoteSources["ftpfake"] = src

	for _, root := range []string{"pub", "pub/", `\pub`, "/pub/."} {
		ds, err := m.RunDiffCompare(context.Background(), DiffCompareRequest{
			LeftKind: "ftpfake", LeftPath: root, RightKind: "local", RightPath: t.TempDir(),
		})
		if err != nil {
			t.Fatalf("%q: RunDiffCompare: %v", root, err)
		}
		if got := bdDescribe(ds.Items); got != "x.txt:left_only" {
			t.Fatalf("%q: items = %q, want x.txt:left_only (a mis-addressed root must not scan as empty)", root, got)
		}
		if ds.Left.RootPath != "/pub" || ds.Left.Display != "/pub" {
			t.Fatalf("%q: stored root = %+v, want the normalised /pub", root, ds.Left)
		}
	}
}

func TestStartDiffCompareStoresNormalisedRoot(t *testing.T) {
	src := &remoteLikeSource{kind: SourceSFTP, tree: map[string][]FileEntry{
		"/":    {fakeDir("", "pub")},
		"/pub": {fakeFile("/pub", "x.txt", 3)},
	}}
	m := NewManager(nil, nil, nil)
	m.remoteSources["sftpfake"] = src
	view, err := m.StartDiffCompare(context.Background(), DiffCompareRequest{
		LeftKind: "sftpfake", LeftPath: "pub", RightKind: "local", RightPath: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("StartDiffCompare: %v", err)
	}
	if view.Left.RootPath != "/pub" {
		t.Fatalf("view root = %+v, want /pub", view.Left)
	}
	if cur := m.CurrentDiff(); cur == nil || cur.Left.RootPath != "/pub" {
		t.Fatalf("current set root = %+v", cur)
	}
}

func TestScannerFailsClosedOnForeignRootEntries(t *testing.T) {
	cases := map[string]map[string][]FileEntry{
		// The listing names paths outside the scanned root.
		"foreign root entry": {"/root": {fakeFile("/other", "x.txt", 1), fakeFile("/root", "y.txt", 1)}},
		// A symlink entry outside the root is not silently dropped either.
		"foreign symlink": {"/root": {{Name: "l", FullPath: "/elsewhere/l", IsSymlink: true}}},
		// The root itself listed as its own child.
		"root as child": {"/root": {{Name: "root", FullPath: "/root", IsDir: true}}},
		// A sub folder listing that names paths of another folder.
		"foreign sub entry": {
			"/root":   {fakeDir("/root", "a")},
			"/root/a": {fakeFile("/root/b", "z.txt", 1)},
		},
	}
	for name, tree := range cases {
		t.Run(name, func(t *testing.T) {
			src := &scanFakeSource{kind: SourceSFTP, tree: tree}
			res, err := NewTreeScanner(src).Scan(context.Background(), "/root", nil)
			if err == nil {
				t.Fatalf("Scan must fail on entries outside the listed folder; got entries %v, skipped %d", sortedKeys(res.Entries), res.Skipped)
			}
		})
	}
}

func TestRunDiffCompareRejectsMissingRemoteRoot(t *testing.T) {
	src := &remoteLikeSource{kind: SourceFTP, tree: map[string][]FileEntry{
		"/": {fakeDir("", "pub")},
	}}
	m := NewManager(nil, nil, nil)
	m.remoteSources["ftpfake"] = src
	_, err := m.RunDiffCompare(context.Background(), DiffCompareRequest{
		LeftKind: "ftpfake", LeftPath: "/missing", RightKind: "local", RightPath: t.TempDir(),
	})
	if err == nil {
		t.Fatal("a missing remote root (empty LIST) must fail the comparison, not scan as empty")
	}

	// A file is not a folder root either.
	src.tree["/pub"] = []FileEntry{fakeFile("/pub", "f.txt", 1)}
	_, err = m.RunDiffCompare(context.Background(), DiffCompareRequest{
		LeftKind: "ftpfake", LeftPath: "/pub/f.txt", RightKind: "local", RightPath: t.TempDir(),
	})
	if err == nil {
		t.Fatal("a file root must fail the comparison")
	}
}

func TestRunDiffCompareRejectsBareDriveLetter(t *testing.T) {
	m := NewManager(nil, nil, nil)
	for _, root := range []string{"C:", "c:", "D:relative", ""} {
		_, err := m.RunDiffCompare(context.Background(), DiffCompareRequest{
			LeftKind: "local", LeftPath: root, RightKind: "local", RightPath: t.TempDir(),
		})
		if !errors.Is(err, errDiffBadLocalRoot) {
			t.Fatalf("%q: err = %v, want errDiffBadLocalRoot", root, err)
		}
	}
	// A drive root is a valid root (normalised as such on any OS).
	if got, err := normalizeDiffRoot(SourceLocal, `C:\`); err != nil || !strings.EqualFold(strings.TrimRight(got, `\/`), "C:") {
		t.Fatalf(`normalizeDiffRoot(C:\) = %q, %v`, got, err)
	}
	if _, err := normalizeDiffRoot(SourceLocal, "relative/dir"); !errors.Is(err, errDiffBadLocalRoot) {
		t.Fatalf("relative local root: err = %v", err)
	}
	if got, err := normalizeDiffRoot(SourceLocal, filepath.Join(t.TempDir(), "a", "..", "b")+string(filepath.Separator)); err != nil || strings.Contains(got, "..") || strings.HasSuffix(got, string(filepath.Separator)) {
		t.Fatalf("local root not cleaned: %q, %v", got, err)
	}
}

func TestNormalizeDiffRootRemote(t *testing.T) {
	cases := []struct {
		kind FileSourceKind
		in   string
		want string
	}{
		{SourceFTP, "pub", "/pub"},
		{SourceSFTP, `pub\a\`, "/pub/a"},
		{SourceNCShare, "", "/"},
		{SourceNCShare, "a/../b", "/b"},
		{SourceGDrive, "root", "/"},
		{SourceGDrive, "Yedek/2024/", "/Yedek/2024"},
		{SourceGDriveLink, "/", "/"},
	}
	for _, c := range cases {
		got, err := normalizeDiffRoot(c.kind, c.in)
		if err != nil || got != c.want {
			t.Errorf("normalizeDiffRoot(%s, %q) = %q, %v; want %q", c.kind, c.in, got, err, c.want)
		}
	}
	// A Drive root given by ID has no virtual path the jobs could use.
	if _, err := normalizeDiffRoot(SourceGDrive, "id:abc"); err == nil {
		t.Error("id: Drive root must be rejected")
	}
}

func TestDiffRootsNestedCaseInsensitiveOS(t *testing.T) {
	if !diffRootsNestedOS("darwin", SourceLocal, "/Users/a/Veri", "/users/A/veri/alt") {
		t.Fatal("macOS: case-different nested roots must be rejected")
	}
	if !diffRootsNestedOS("windows", SourceLocal, `C:\Veri`, `c:\veri`) {
		t.Fatal("Windows: case-different equal roots must be rejected")
	}
	// relPathFor folds case whenever the host itself is Windows, so the Linux
	// rule can only be checked on a non-Windows host (the app never asks
	// for another OS's rule).
	if runtime.GOOS != "windows" && diffRootsNestedOS("linux", SourceLocal, "/a/Veri", "/a/veri/alt") {
		t.Fatal("Linux: case-different roots are different folders")
	}
	if diffRootsNestedOS("darwin", SourceLocal, "/a/Veri", "/a/Veri2") {
		t.Fatal("siblings are not nested")
	}
}

func TestFTPEntryZeroTimeIsUnknown(t *testing.T) {
	e := ftpListEntry("/pub", &ftp.Entry{Name: "x.txt", Type: ftp.EntryTypeFile, Size: 3})
	if e.ModifiedUtc != nil || e.ModTimeStr != "" {
		t.Fatalf("zero FTP time must be unknown: %+v", e)
	}
	if e.FullPath != "/pub/x.txt" || e.Size != 3 || e.IsDir {
		t.Fatalf("entry = %+v", e)
	}
	mt := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	e = ftpListEntry("/pub", &ftp.Entry{Name: "d", Type: ftp.EntryTypeFolder, Time: mt})
	if e.ModifiedUtc == nil || !e.ModifiedUtc.Equal(mt) || !e.IsDir {
		t.Fatalf("entry = %+v", e)
	}
}

// A mutation reported at the Drive root ("/": a tab job that writes to a
// Drive folder known only by ID) makes a list with a root of that Drive stale.
func TestNoteMutationDriveRootMakesDriveListStale(t *testing.T) {
	drv := &remoteLikeSource{kind: SourceGDrive, tree: map[string][]FileEntry{
		"/":      {fakeDir("", "Yedek")},
		"/Yedek": {fakeFile("/Yedek", "x.txt", 1)},
	}}
	m := NewManager(nil, nil, nil)
	m.remoteSources["drv"] = drv
	if _, err := m.StartDiffCompare(context.Background(), DiffCompareRequest{LeftKind: "local", LeftPath: t.TempDir(), RightKind: "drv", RightPath: "Yedek"}); err != nil {
		t.Fatal(err)
	}
	m.NoteMutation("drv", "/")
	if cur := m.CurrentDiff(); cur == nil || cur.State != DiffStateStale {
		t.Fatalf("state = %+v, want stale", cur)
	}
}
