package ncommander

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/config"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

// -----------------------------------------------------------------------------
// In-memory FileSource used by the hardening tests (no network, no disk).
// -----------------------------------------------------------------------------

type memSource struct {
	kind FileSourceKind

	mu       sync.Mutex
	files    map[string][]byte
	modTimes map[string]time.Time
	deleted  []string

	downloadCalls atomic.Int32
	uploadCalls   atomic.Int32

	// Fault injection
	shortDownloadBytes int               // >0: Download writes only this many bytes and returns nil
	corruptDownload    bool              // Download returns content with the first byte flipped
	onDownload         func(path string) // called at the start of Download
}

func newMemSource(kind FileSourceKind) *memSource {
	return &memSource{kind: kind, files: map[string][]byte{}, modTimes: map[string]time.Time{}}
}

func (m *memSource) put(p string, data []byte, mt time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files[p] = append([]byte(nil), data...)
	m.modTimes[p] = mt
}

func (m *memSource) get(p string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.files[p]
	return d, ok
}

func (m *memSource) Kind() FileSourceKind { return m.kind }
func (m *memSource) List(ctx context.Context, p string) ([]FileEntry, error) {
	return nil, nil
}
func (m *memSource) Download(ctx context.Context, p string, w io.Writer, progress func(int64, int64)) error {
	m.downloadCalls.Add(1)
	if m.onDownload != nil {
		m.onDownload(p)
	}
	data, ok := m.get(p)
	if !ok {
		return fmt.Errorf("mem: %s: %w", p, os.ErrNotExist)
	}
	data = append([]byte(nil), data...)
	if m.shortDownloadBytes > 0 && m.shortDownloadBytes < len(data) {
		data = data[:m.shortDownloadBytes]
	}
	if m.corruptDownload && len(data) > 0 {
		data[0] ^= 0xFF
	}
	_, err := w.Write(data)
	return err
}
func (m *memSource) Upload(ctx context.Context, r io.Reader, p string, total int64, mt *time.Time, progress func(int64, int64)) error {
	m.uploadCalls.Add(1)
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	t := time.Now()
	if mt != nil {
		t = *mt
	}
	m.put(p, data, t)
	return nil
}
func (m *memSource) Delete(ctx context.Context, p string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.files[p]; !ok {
		return os.ErrNotExist
	}
	delete(m.files, p)
	delete(m.modTimes, p)
	m.deleted = append(m.deleted, p)
	return nil
}
func (m *memSource) CreateDirectory(ctx context.Context, p string) error      { return nil }
func (m *memSource) RemoveEmptyDirectory(ctx context.Context, p string) error { return nil }
func (m *memSource) Exists(ctx context.Context, p string) (bool, error) {
	_, ok := m.get(p)
	return ok, nil
}
func (m *memSource) Stat(ctx context.Context, p string) (*FileEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.files[p]
	if !ok {
		return nil, os.ErrNotExist
	}
	mt := m.modTimes[p]
	return &FileEntry{Name: path.Base(p), FullPath: p, Size: int64(len(d)), ModifiedUtc: &mt}, nil
}
func (m *memSource) Rename(ctx context.Context, oldPath, newName string) error { return nil }
func (m *memSource) GetContent(ctx context.Context, p string) (string, error) {
	d, _ := m.get(p)
	return string(d), nil
}
func (m *memSource) SaveContent(ctx context.Context, p, c string) error {
	m.put(p, []byte(c), time.Now())
	return nil
}
func (m *memSource) OpenDefault(ctx context.Context, p string) error { return nil }

// corruptingLocalTarget writes a corrupted copy of the uploaded stream to disk but reports success.
type corruptingLocalTarget struct {
	*LocalFileSource
}

func (c *corruptingLocalTarget) Upload(ctx context.Context, r io.Reader, p string, total int64, mt *time.Time, progress func(int64, int64)) error {
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	if len(data) > 0 {
		data[0] ^= 0xFF
	}
	return c.LocalFileSource.Upload(ctx, bytes.NewReader(data), p, int64(len(data)), mt, progress)
}

// -----------------------------------------------------------------------------
// Task 2: Remote -> Local download must verify the written byte count
// -----------------------------------------------------------------------------

func TestHardening_RemoteToLocal_ShortDownloadIsRejected(t *testing.T) {
	src := newMemSource(SourceSFTP)
	payload := bytes.Repeat([]byte("x"), 100)
	src.put("/remote/data.bin", payload, time.Now())
	src.shortDownloadBytes = 60 // claims success but delivers only 60 of 100 bytes

	tgtDir := t.TempDir()
	engine := NewTransferEngine(nil, nil)
	task := TransferTask{
		SourceFs:   src,
		SourcePath: "/remote/data.bin",
		SourceName: "data.bin",
		TargetFs:   NewLocalFileSource(),
		TargetDir:  tgtDir,
		Size:       100,
		Op:         OpMove,
	}

	err := engine.executeTask(context.Background(), 1, task, ConflictOverwrite)
	if err == nil {
		t.Fatalf("expected an error for a short download, got nil")
	}
	if _, statErr := os.Stat(filepath.Join(tgtDir, "data.bin")); !os.IsNotExist(statErr) {
		t.Errorf("target file must not be created after a short download (stat err: %v)", statErr)
	}
	if _, ok := src.get("/remote/data.bin"); !ok {
		t.Errorf("source must NOT be deleted after a short download in a move")
	}
	entries, _ := os.ReadDir(tgtDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".gdrivetools-tmp-") {
			t.Errorf("temp file left behind: %s", e.Name())
		}
	}
}

// -----------------------------------------------------------------------------
// Task 3: spoolCopyRemoteToRemote must not report success when stopped
// -----------------------------------------------------------------------------

func TestHardening_SpoolCopy_StopRequestedReturnsError(t *testing.T) {
	engine := NewTransferEngine(nil, nil)
	src := newMemSource(SourceFTP)
	src.put("/a/file.bin", []byte("payload"), time.Now())
	src.onDownload = func(string) { engine.stopRequested.Store(true) }
	tgt := newMemSource(SourceSFTP)

	err := engine.spoolCopyRemoteToRemote(context.Background(), src, "/a/file.bin", tgt, "/b/file.bin", 7, nil, nil, nil)
	if err == nil {
		t.Fatalf("expected an error when stop was requested during spool copy, got nil")
	}
	if tgt.uploadCalls.Load() != 0 {
		t.Errorf("upload must not run after stop request")
	}
}

// -----------------------------------------------------------------------------
// Task 4: Moves must prove content equality with MD5 before deleting the source
// -----------------------------------------------------------------------------

func TestHardening_Move_SmartSkipSameSizeAndDate_DifferentContent_KeepsSource(t *testing.T) {
	srcDir := t.TempDir()
	tgtDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "same.txt")
	tgtFile := filepath.Join(tgtDir, "same.txt")
	_ = os.WriteFile(srcFile, []byte("AAAAAAAAAAAA"), 0644)
	_ = os.WriteFile(tgtFile, []byte("BBBBBBBBBBBB"), 0644)
	mt := time.Now().Add(-time.Hour).Truncate(time.Second)
	_ = os.Chtimes(srcFile, mt, mt)
	_ = os.Chtimes(tgtFile, mt, mt)

	engine := NewTransferEngine(nil, nil)
	task := TransferTask{
		SourceFs:   NewLocalFileSource(),
		SourcePath: srcFile,
		SourceName: "same.txt",
		TargetFs:   NewLocalFileSource(),
		TargetDir:  tgtDir,
		Size:       12,
		ModTime:    &mt,
		Op:         OpMove,
	}
	_ = engine.executeTask(context.Background(), 1, task, ConflictSmartSkip)

	if _, err := os.Stat(srcFile); err != nil {
		t.Fatalf("source must NOT be deleted when contents differ (size+date equal): %v", err)
	}
	if data, _ := os.ReadFile(tgtFile); string(data) != "BBBBBBBBBBBB" {
		t.Errorf("target must stay untouched, got %q", data)
	}
	if !engine.isTainted(SourceLocal, srcDir) {
		t.Errorf("source dir must be tainted so it is not removed")
	}
}

func TestHardening_Copy_SmartSkipSameSizeAndDate_FastPathUnchanged(t *testing.T) {
	srcDir := t.TempDir()
	tgtDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "same.txt")
	tgtFile := filepath.Join(tgtDir, "same.txt")
	_ = os.WriteFile(srcFile, []byte("AAAAAAAAAAAA"), 0644)
	_ = os.WriteFile(tgtFile, []byte("BBBBBBBBBBBB"), 0644)
	mt := time.Now().Add(-time.Hour).Truncate(time.Second)
	_ = os.Chtimes(srcFile, mt, mt)
	_ = os.Chtimes(tgtFile, mt, mt)

	engine := NewTransferEngine(nil, nil)
	task := TransferTask{
		SourceFs:   NewLocalFileSource(),
		SourcePath: srcFile,
		SourceName: "same.txt",
		TargetFs:   NewLocalFileSource(),
		TargetDir:  tgtDir,
		Size:       12,
		ModTime:    &mt,
		Op:         OpCopy,
	}
	if err := engine.executeTask(context.Background(), 1, task, ConflictSmartSkip); err != nil {
		t.Fatalf("copy smart skip failed: %v", err)
	}
	// Copy keeps the cheap size+date fast path: target untouched, no numbered copy.
	if data, _ := os.ReadFile(tgtFile); string(data) != "BBBBBBBBBBBB" {
		t.Errorf("target must stay untouched in copy fast path, got %q", data)
	}
	if _, err := os.Stat(filepath.Join(tgtDir, "same (1).txt")); !os.IsNotExist(err) {
		t.Errorf("copy fast path must not create a numbered copy")
	}
}

func TestHardening_Move_CorruptedLocalTarget_KeepsSource(t *testing.T) {
	srcDir := t.TempDir()
	tgtDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "doc.txt")
	_ = os.WriteFile(srcFile, []byte("important content"), 0644)

	engine := NewTransferEngine(nil, nil)
	task := TransferTask{
		SourceFs:   NewLocalFileSource(),
		SourcePath: srcFile,
		SourceName: "doc.txt",
		TargetFs:   &corruptingLocalTarget{LocalFileSource: NewLocalFileSource()},
		TargetDir:  tgtDir,
		Size:       int64(len("important content")),
		Op:         OpMove,
	}
	err := engine.executeTask(context.Background(), 1, task, ConflictOverwrite)

	if _, statErr := os.Stat(srcFile); statErr != nil {
		t.Fatalf("source must NOT be deleted when target content does not match: %v", statErr)
	}
	if err == nil {
		t.Errorf("expected an MD5 verification error")
	}
	if !engine.isTainted(SourceLocal, srcDir) {
		t.Errorf("source dir must be tainted")
	}
}

func TestHardening_Move_CorruptedRemoteTarget_KeepsSource(t *testing.T) {
	srcDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "doc.txt")
	_ = os.WriteFile(srcFile, []byte("important content"), 0644)

	tgt := newMemSource(SourceSFTP)
	tgt.corruptDownload = true // stored data reads back different from what was sent

	engine := NewTransferEngine(nil, nil)
	task := TransferTask{
		SourceFs:   NewLocalFileSource(),
		SourcePath: srcFile,
		SourceName: "doc.txt",
		TargetFs:   tgt,
		TargetDir:  "/remote",
		Size:       int64(len("important content")),
		Op:         OpMove,
	}
	_ = engine.executeTask(context.Background(), 1, task, ConflictOverwrite)

	if _, statErr := os.Stat(srcFile); statErr != nil {
		t.Fatalf("source must NOT be deleted when remote target content does not match: %v", statErr)
	}
}

func TestHardening_Move_Normal_DeletesSource(t *testing.T) {
	payload := []byte("normal move payload")

	t.Run("LocalToRemote", func(t *testing.T) {
		srcFile := filepath.Join(t.TempDir(), "a.txt")
		_ = os.WriteFile(srcFile, payload, 0644)
		tgt := newMemSource(SourceSFTP)
		engine := NewTransferEngine(nil, nil)
		task := TransferTask{SourceFs: NewLocalFileSource(), SourcePath: srcFile, SourceName: "a.txt",
			TargetFs: tgt, TargetDir: "/remote", Size: int64(len(payload)), Op: OpMove}
		if err := engine.executeTask(context.Background(), 1, task, ConflictOverwrite); err != nil {
			t.Fatalf("move failed: %v", err)
		}
		if _, err := os.Stat(srcFile); !os.IsNotExist(err) {
			t.Errorf("source should be deleted after verified move: %v", err)
		}
		if d, _ := tgt.get("/remote/a.txt"); !bytes.Equal(d, payload) {
			t.Errorf("target content mismatch: %q", d)
		}
	})

	t.Run("RemoteToLocal", func(t *testing.T) {
		src := newMemSource(SourceFTP)
		src.put("/r/a.txt", payload, time.Now())
		tgtDir := t.TempDir()
		engine := NewTransferEngine(nil, nil)
		task := TransferTask{SourceFs: src, SourcePath: "/r/a.txt", SourceName: "a.txt",
			TargetFs: NewLocalFileSource(), TargetDir: tgtDir, Size: int64(len(payload)), Op: OpMove}
		if err := engine.executeTask(context.Background(), 1, task, ConflictOverwrite); err != nil {
			t.Fatalf("move failed: %v", err)
		}
		if _, ok := src.get("/r/a.txt"); ok {
			t.Errorf("source should be deleted after verified move")
		}
		if d, _ := os.ReadFile(filepath.Join(tgtDir, "a.txt")); !bytes.Equal(d, payload) {
			t.Errorf("target content mismatch: %q", d)
		}
	})

	t.Run("RemoteToRemote", func(t *testing.T) {
		src := newMemSource(SourceFTP)
		src.put("/r/a.txt", payload, time.Now())
		tgt := newMemSource(SourceSFTP)
		engine := NewTransferEngine(nil, nil)
		task := TransferTask{SourceFs: src, SourcePath: "/r/a.txt", SourceName: "a.txt",
			TargetFs: tgt, TargetDir: "/t", Size: int64(len(payload)), Op: OpMove}
		if err := engine.executeTask(context.Background(), 1, task, ConflictOverwrite); err != nil {
			t.Fatalf("move failed: %v", err)
		}
		if _, ok := src.get("/r/a.txt"); ok {
			t.Errorf("source should be deleted after verified move")
		}
		if d, _ := tgt.get("/t/a.txt"); !bytes.Equal(d, payload) {
			t.Errorf("target content mismatch: %q", d)
		}
	})

	t.Run("SmartSkipSameSizeDateSameContent", func(t *testing.T) {
		srcDir, tgtDir := t.TempDir(), t.TempDir()
		srcFile := filepath.Join(srcDir, "s.txt")
		tgtFile := filepath.Join(tgtDir, "s.txt")
		_ = os.WriteFile(srcFile, payload, 0644)
		_ = os.WriteFile(tgtFile, payload, 0644)
		mt := time.Now().Add(-time.Hour).Truncate(time.Second)
		_ = os.Chtimes(srcFile, mt, mt)
		_ = os.Chtimes(tgtFile, mt, mt)
		engine := NewTransferEngine(nil, nil)
		task := TransferTask{SourceFs: NewLocalFileSource(), SourcePath: srcFile, SourceName: "s.txt",
			TargetFs: NewLocalFileSource(), TargetDir: tgtDir, Size: int64(len(payload)), ModTime: &mt, Op: OpMove}
		if err := engine.executeTask(context.Background(), 1, task, ConflictSmartSkip); err != nil {
			t.Fatalf("move failed: %v", err)
		}
		if _, err := os.Stat(srcFile); !os.IsNotExist(err) {
			t.Errorf("source should be deleted when MD5 proves equality: %v", err)
		}
	})
}

func TestHardening_Copy_DoesNotReadBackTarget(t *testing.T) {
	srcFile := filepath.Join(t.TempDir(), "c.txt")
	_ = os.WriteFile(srcFile, []byte("copy payload"), 0644)
	tgt := newMemSource(SourceSFTP)
	engine := NewTransferEngine(nil, nil)
	task := TransferTask{SourceFs: NewLocalFileSource(), SourcePath: srcFile, SourceName: "c.txt",
		TargetFs: tgt, TargetDir: "/remote", Size: 12, Op: OpCopy}
	if err := engine.executeTask(context.Background(), 1, task, ConflictOverwrite); err != nil {
		t.Fatalf("copy failed: %v", err)
	}
	if n := tgt.downloadCalls.Load(); n != 0 {
		t.Errorf("copy must not download target for verification, got %d downloads", n)
	}
	if _, err := os.Stat(srcFile); err != nil {
		t.Errorf("copy must keep source: %v", err)
	}
}

// -----------------------------------------------------------------------------
// Task 5: Rename name validation and no silent overwrite
// -----------------------------------------------------------------------------

func TestHardening_LocalRename_InvalidNames(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "orig.txt")
	_ = os.WriteFile(f, []byte("x"), 0644)
	ls := NewLocalFileSource()

	invalid := []string{"", ".", "..", "a/b", "../escape.txt"}
	if runtime.GOOS == "windows" {
		invalid = append(invalid, `a\b`, `..\escape.txt`)
	}
	for _, name := range invalid {
		if err := ls.Rename(context.Background(), f, name); err == nil {
			t.Errorf("Rename(%q) should fail", name)
		}
		if _, err := os.Stat(f); err != nil {
			t.Fatalf("original file must still exist after Rename(%q): %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "escape.txt")); !os.IsNotExist(err) {
		t.Errorf("rename escaped the directory")
	}
}

func TestHardening_LocalRename_ExistingTargetNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, "b.txt")
	_ = os.WriteFile(a, []byte("AAA"), 0644)
	_ = os.WriteFile(b, []byte("BBB"), 0644)

	err := NewLocalFileSource().Rename(context.Background(), a, "b.txt")
	if err == nil {
		t.Fatalf("rename onto an existing file must fail")
	}
	if !errors.Is(err, os.ErrExist) {
		t.Errorf("expected os.ErrExist, got %v", err)
	}
	if d, _ := os.ReadFile(b); string(d) != "BBB" {
		t.Errorf("existing target overwritten: %q", d)
	}
	if d, _ := os.ReadFile(a); string(d) != "AAA" {
		t.Errorf("source changed: %q", d)
	}
}

func TestHardening_LocalRename_CaseOnlyChangeAllowed(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "Report.txt")
	_ = os.WriteFile(a, []byte("R"), 0644)
	if err := NewLocalFileSource().Rename(context.Background(), a, "report.txt"); err != nil {
		t.Fatalf("case-only rename must be allowed: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "report.txt" {
		t.Errorf("unexpected dir content after case rename: %v", entries)
	}
	// Renaming to the very same name is a no-op, not an error.
	if err := NewLocalFileSource().Rename(context.Background(), filepath.Join(dir, "report.txt"), "report.txt"); err != nil {
		t.Errorf("same-name rename should succeed: %v", err)
	}
}

// -----------------------------------------------------------------------------
// Task 6: SaveContent is atomic and keeps permissions
// -----------------------------------------------------------------------------

func TestHardening_LocalSaveContent_AtomicReplace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("open-handle semantics differ on Windows")
	}
	f := filepath.Join(t.TempDir(), "notes.txt")
	_ = os.WriteFile(f, []byte("old content"), 0644)

	// A concurrent reader that opened the file before the save must still see a
	// complete old version (an in-place truncate+write would show a torn file).
	reader, err := os.Open(f)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()

	if err := NewLocalFileSource().SaveContent(context.Background(), f, "new"); err != nil {
		t.Fatalf("SaveContent: %v", err)
	}
	old, _ := io.ReadAll(reader)
	if string(old) != "old content" {
		t.Errorf("save was not atomic: concurrent reader saw %q", old)
	}
	if d, _ := os.ReadFile(f); string(d) != "new" {
		t.Errorf("new content not written: %q", d)
	}
	entries, _ := os.ReadDir(filepath.Dir(f))
	if len(entries) != 1 {
		t.Errorf("temp files left behind: %v", entries)
	}
}

func TestHardening_LocalSaveContent_Permissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits")
	}
	dir := t.TempDir()
	existing := filepath.Join(dir, "secret.txt")
	_ = os.WriteFile(existing, []byte("x"), 0600)
	_ = os.Chmod(existing, 0600)
	if err := NewLocalFileSource().SaveContent(context.Background(), existing, "y"); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(existing); fi.Mode().Perm() != 0600 {
		t.Errorf("permissions not preserved: %v", fi.Mode().Perm())
	}

	fresh := filepath.Join(dir, "fresh.txt")
	if err := NewLocalFileSource().SaveContent(context.Background(), fresh, "z"); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(fresh); fi.Mode().Perm() != 0644 {
		t.Errorf("new file should be 0644, got %v", fi.Mode().Perm())
	}
}

func TestHardening_LocalSaveContent_SymlinkKept(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dir := t.TempDir()
	real := filepath.Join(dir, "real.txt")
	link := filepath.Join(dir, "link.txt")
	_ = os.WriteFile(real, []byte("old"), 0640)
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	if err := NewLocalFileSource().SaveContent(context.Background(), link, "new"); err != nil {
		t.Fatal(err)
	}
	if li, _ := os.Lstat(link); li.Mode()&os.ModeSymlink == 0 {
		t.Errorf("symlink was replaced by a regular file")
	}
	if d, _ := os.ReadFile(real); string(d) != "new" {
		t.Errorf("symlink target not updated: %q", d)
	}
}

// -----------------------------------------------------------------------------
// Task 8: Zip entry reads in doc metadata are bounded
// -----------------------------------------------------------------------------

func writeTestZip(t *testing.T, p string, entries map[string][]byte) {
	t.Helper()
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, data := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
}

func TestHardening_DocMetadata_ZipBombEntrySkipped(t *testing.T) {
	// ~12 MB of spaces compresses to a few KB: high-ratio entry.
	bomb := func(prefix string) []byte {
		return append([]byte(prefix), bytes.Repeat([]byte(" "), 12<<20)...)
	}
	dir := t.TempDir()

	docx := filepath.Join(dir, "bomb.docx")
	writeTestZip(t, docx, map[string][]byte{
		"docProps/core.xml": bomb(`<dc:title>Bomb</dc:title>`),
		"docProps/app.xml":  []byte(`<Pages>3</Pages><Words>10</Words>`),
	})
	if fi, _ := os.Stat(docx); fi.Size() > 1<<20 {
		t.Fatalf("test zip unexpectedly large: %d", fi.Size())
	}
	m := ExtractDocMetadata(docx)
	if m == nil {
		t.Fatalf("metadata should still be returned")
	}
	if m.Title != "" {
		t.Errorf("oversized core.xml must be skipped, got title %q", m.Title)
	}
	if m.PageCount != 3 {
		t.Errorf("small app.xml must still be parsed, got pages %d", m.PageCount)
	}

	xlsx := filepath.Join(dir, "bomb.xlsx")
	writeTestZip(t, xlsx, map[string][]byte{
		"xl/workbook.xml": bomb(`<sheet name="S1"/>`),
	})
	if m := ExtractDocMetadata(xlsx); m == nil || m.SheetCount != 0 {
		t.Errorf("oversized workbook.xml must be skipped, got %+v", m)
	}

	pptx := filepath.Join(dir, "bomb.pptx")
	writeTestZip(t, pptx, map[string][]byte{
		"docProps/app.xml": bomb(`<Slides>7</Slides>`),
	})
	if m := ExtractDocMetadata(pptx); m == nil || m.SlideCount != 0 {
		t.Errorf("oversized app.xml must be skipped, got %+v", m)
	}

	// Normal-sized entries are still parsed.
	okDocx := filepath.Join(dir, "ok.docx")
	writeTestZip(t, okDocx, map[string][]byte{
		"docProps/core.xml": []byte(`<dc:title>Fine</dc:title>`),
	})
	if m := ExtractDocMetadata(okDocx); m == nil || m.Title != "Fine" {
		t.Errorf("normal entry must be parsed, got %+v", m)
	}
}

// -----------------------------------------------------------------------------
// In-process SFTP server on 127.0.0.1 (no internet, no real credentials).
// -----------------------------------------------------------------------------

func startTestSFTPServer(t *testing.T) *SFTPFileSource {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "tester" && string(pass) == "pw" {
				return nil, nil
			}
			return nil, fmt.Errorf("denied")
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	go func() {
		for {
			nConn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(nConn net.Conn) {
				defer wg.Done()
				defer nConn.Close()
				_, chans, reqs, err := ssh.NewServerConn(nConn, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for newCh := range chans {
					if newCh.ChannelType() != "session" {
						_ = newCh.Reject(ssh.UnknownChannelType, "unsupported")
						continue
					}
					ch, requests, err := newCh.Accept()
					if err != nil {
						continue
					}
					go func(in <-chan *ssh.Request) {
						for req := range in {
							ok := req.Type == "subsystem" && len(req.Payload) > 4 && string(req.Payload[4:]) == "sftp"
							_ = req.Reply(ok, nil)
						}
					}(requests)
					go func(ch ssh.Channel) {
						srv, err := sftp.NewServer(ch)
						if err != nil {
							return
						}
						_ = srv.Serve()
						_ = srv.Close()
					}(ch)
				}
			}(nConn)
		}
	}()

	port := ln.Addr().(*net.TCPAddr).Port
	src := NewSFTPFileSource(config.RemoteServerProfile{
		ID: "test", Protocol: "sftp", Host: "127.0.0.1", Port: port, Username: "tester", Password: "pw",
	})
	t.Cleanup(func() {
		src.Close()
		_ = ln.Close()
	})
	return src
}

// -----------------------------------------------------------------------------
// Task 7: FTP/SFTP GetContent is limited to 10 MB
// -----------------------------------------------------------------------------

// -----------------------------------------------------------------------------
// Task 9: FTP/SFTP OpenDefault uses a private temp dir, a sanitized name and
// launches the app only after the downloaded file is closed.
// -----------------------------------------------------------------------------

func fileOpenByThisProcess(t *testing.T, p string) bool {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return false
	}
	want, _ := filepath.EvalSymlinks(p)
	for _, e := range entries {
		target, err := os.Readlink(filepath.Join("/proc/self/fd", e.Name()))
		if err == nil && (target == p || target == want) {
			return true
		}
	}
	return false
}

type openCapture struct {
	mu       sync.Mutex
	paths    []string
	contents []string
	openAtFn []bool
}

func installOpenHook(t *testing.T) *openCapture {
	t.Helper()
	c := &openCapture{}
	prev := launchDefaultApp
	launchDefaultApp = func(p string) error {
		data, _ := os.ReadFile(p)
		stillOpen := runtime.GOOS == "linux" && fileOpenByThisProcess(t, p)
		c.mu.Lock()
		c.paths = append(c.paths, p)
		c.contents = append(c.contents, string(data))
		c.openAtFn = append(c.openAtFn, stillOpen)
		c.mu.Unlock()
		return nil
	}
	t.Cleanup(func() { launchDefaultApp = prev })
	return c
}

// -----------------------------------------------------------------------------
// Task 10: archive CLI arguments end switch parsing before the file path
// -----------------------------------------------------------------------------

func TestHardening_ArchiveCliArgs_DashFileNameIsNotASwitch(t *testing.T) {
	file := "-sdel.7z" // would be parsed as the 7z "-sdel" (delete after) switch
	for _, bin := range []string{"/usr/bin/7z", "/usr/bin/7za", `C:\Program Files\7-Zip\7z.exe`, "/usr/bin/rar"} {
		args := archiveCliArgs(bin, file)
		n := len(args)
		if n < 2 || args[n-1] != file || args[n-2] != "--" {
			t.Errorf("%s: file must follow a \"--\" end-of-switches marker, got %q", bin, args)
		}
		for _, a := range args[:n-1] {
			if a == file {
				t.Errorf("%s: file name appears before \"--\": %q", bin, args)
			}
		}
	}
	for _, bin := range []string{"/usr/bin/unrar", `C:\Program Files\WinRAR\UnRAR.exe`} {
		args := archiveCliArgs(bin, file)
		if strings.Join(args, "|") != "lt|--|"+file {
			t.Errorf("%s: expected [lt -- %s], got %q", bin, file, args)
		}
	}
}

// -----------------------------------------------------------------------------
// Task 4 (cross-account): CrossAccountServerSideMove deletes the source only
// when Drive's md5Checksum of the copy equals the source md5Checksum.
// -----------------------------------------------------------------------------

func newCrossAccountMoveFixture(t *testing.T, srcMD5, copyMD5 string) (*GDriveFileSource, *GDriveFileSource, *atomic.Int32) {
	t.Helper()
	var sourceRemovals atomic.Int32
	jsonResp := func(req *http.Request, body string) *http.Response {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(body)), Request: req}
	}
	client := &http.Client{Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
		u := req.URL.String()
		switch {
		case strings.Contains(u, "/about"):
			return jsonResp(req, `{"user":{"emailAddress":"target@example.com"}}`), nil
		case req.Method == http.MethodPost && strings.Contains(u, "/permissions"):
			return jsonResp(req, `{"id":"perm_id"}`), nil
		case req.Method == http.MethodDelete && strings.Contains(u, "/permissions/"):
			return &http.Response{StatusCode: http.StatusNoContent, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
		case strings.Contains(u, "/copy"):
			body := `{"id":"copied_id","name":"file.bin","size":"4","mimeType":"application/octet-stream"`
			if copyMD5 != "" {
				body += `,"md5Checksum":"` + copyMD5 + `"`
			}
			return jsonResp(req, body+`}`), nil
		case (req.Method == http.MethodDelete || req.Method == http.MethodPatch) && strings.Contains(u, "/files/src_file_id"):
			sourceRemovals.Add(1)
			if req.Method == http.MethodDelete {
				return &http.Response{StatusCode: http.StatusNoContent, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
			}
			return jsonResp(req, `{"id":"src_file_id","trashed":true}`), nil
		case req.Method == http.MethodGet && strings.Contains(u, "target_folder_id"):
			return jsonResp(req, `{"files":[],"nextPageToken":""}`), nil
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, u)
	})}
	srv, err := drive.NewService(context.Background(), option.WithHTTPClient(client), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	src := NewGDriveFileSource(srv)
	src.SetAccountInfo("src_acc", "src@example.com")
	src.SetFolderCache("/S", "source_folder_id", 10*time.Minute)
	src.initAuthoritativeFolder("/S", "source_folder_id")
	src.commitFileInIndex("/S", &drive.File{Id: "src_file_id", Name: "file.bin", Size: 4, MimeType: "application/octet-stream", Md5Checksum: srcMD5})

	tgt := NewGDriveFileSource(srv)
	tgt.SetAccountInfo("tgt_acc", "target@example.com")
	tgt.SetFolderCache("/T", "target_folder_id", 10*time.Minute)
	tgt.initAuthoritativeFolder("/T", "target_folder_id")
	return src, tgt, &sourceRemovals
}

func TestHardening_CrossAccountMove_MD5Mismatch_KeepsSource(t *testing.T) {
	src, tgt, removals := newCrossAccountMoveFixture(t, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	_, err := src.CrossAccountServerSideMove(context.Background(), tgt, "/S/file.bin", "/T", "file.bin", true)
	if err == nil || !errors.Is(err, ErrSourceCleanupFailed) {
		t.Errorf("expected ErrSourceCleanupFailed on MD5 mismatch, got %v", err)
	}
	if removals.Load() != 0 {
		t.Errorf("source must not be deleted/trashed on MD5 mismatch (calls: %d)", removals.Load())
	}
}

func TestHardening_CrossAccountMove_MissingMD5_KeepsSource(t *testing.T) {
	src, tgt, removals := newCrossAccountMoveFixture(t, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "")
	_, err := src.CrossAccountServerSideMove(context.Background(), tgt, "/S/file.bin", "/T", "file.bin", true)
	if !errors.Is(err, errMoveUnverified) || !errors.Is(err, ErrSourceCleanupFailed) {
		t.Errorf("expected errMoveUnverified (wrapping ErrSourceCleanupFailed), got %v", err)
	}
	if removals.Load() != 0 {
		t.Fatalf("source must not be deleted when MD5 is unavailable (calls: %d)", removals.Load())
	}

	// Through the engine: the copy counts as done, source is kept and tainted.
	src2, tgt2, removals2 := newCrossAccountMoveFixture(t, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "")
	engine := NewTransferEngine(nil, nil)
	task := TransferTask{SourceFs: src2, SourcePath: "/S/file.bin", SourceName: "file.bin",
		TargetFs: tgt2, TargetDir: "/T", Size: 4, Op: OpMove}
	if err := engine.executeTask(context.Background(), 1, task, ConflictOverwrite); err != nil {
		t.Errorf("unverified cross-account move should not fail the task: %v", err)
	}
	if removals2.Load() != 0 {
		t.Errorf("engine must not delete the source when MD5 is unavailable")
	}
	if !engine.isTainted(SourceGDrive, "/S") {
		t.Errorf("source dir must be tainted")
	}
}

func TestHardening_CrossAccountMove_MD5Match_DeletesSource(t *testing.T) {
	src, tgt, removals := newCrossAccountMoveFixture(t, "ABCDEFabcdef0123456789abcdef0123", "abcdefabcdef0123456789abcdef0123")
	if _, err := src.CrossAccountServerSideMove(context.Background(), tgt, "/S/file.bin", "/T", "file.bin", true); err != nil {
		t.Fatalf("verified move failed: %v", err)
	}
	if removals.Load() != 1 {
		t.Errorf("source should be trashed exactly once, got %d", removals.Load())
	}
}

// -----------------------------------------------------------------------------
// Shared helper coverage (FTP uses the same helpers as SFTP; no in-process FTP
// server is available, so the helpers are exercised directly).
// -----------------------------------------------------------------------------

func TestHardening_FetchRemoteContentLimited(t *testing.T) {
	ctx := context.Background()
	payload := func(n int) func(ctx context.Context, w io.Writer) error {
		return func(ctx context.Context, w io.Writer) error {
			chunk := bytes.Repeat([]byte("z"), 64*1024)
			for written := 0; written < n; {
				c := chunk
				if n-written < len(c) {
					c = c[:n-written]
				}
				m, err := w.Write(c)
				if err != nil {
					return err
				}
				written += m
			}
			return nil
		}
	}
	var downloads atomic.Int32
	counting := func(n int) func(ctx context.Context, w io.Writer) error {
		return func(ctx context.Context, w io.Writer) error { downloads.Add(1); return payload(n)(ctx, w) }
	}

	// Stat reports too large: no download at all.
	_, err := fetchRemoteContentLimited(ctx,
		func(context.Context) (*FileEntry, error) { return &FileEntry{Size: maxContentEditBytes + 1}, nil },
		counting(10))
	if !errors.Is(err, errContentTooLarge) || downloads.Load() != 0 {
		t.Errorf("stat-too-large: err=%v downloads=%d", err, downloads.Load())
	}

	// Stat lies (small) but the stream is huge: cut off by the limiting writer.
	_, err = fetchRemoteContentLimited(ctx,
		func(context.Context) (*FileEntry, error) { return &FileEntry{Size: 10}, nil },
		payload(maxContentEditBytes+1))
	if !errors.Is(err, errContentTooLarge) {
		t.Errorf("lying stat: expected errContentTooLarge, got %v", err)
	}

	// Stat fails: still bounded, small content is returned.
	got, err := fetchRemoteContentLimited(ctx,
		func(context.Context) (*FileEntry, error) { return nil, errors.New("LIST failed") },
		payload(5))
	if err != nil || got != "zzzzz" {
		t.Errorf("stat failure fallback: %q %v", got, err)
	}

	// Exactly at the limit is allowed (same rule as the local source: > limit fails).
	got, err = fetchRemoteContentLimited(ctx, nil, payload(maxContentEditBytes))
	if err != nil || len(got) != maxContentEditBytes {
		t.Errorf("at-limit: len=%d err=%v", len(got), err)
	}
}

func TestHardening_SanitizeOpenFileName(t *testing.T) {
	cases := map[string]string{
		"":                    fallbackOpenFileName,
		".":                   fallbackOpenFileName,
		"..":                  fallbackOpenFileName,
		"/":                   "_",
		`..\..\evil.exe`:      `.._.._evil.exe`,
		"a/b.txt":             "a_b.txt",
		"report:stream.txt":   "report_stream.txt",
		`x<>"|?*.txt`:         "x______.txt",
		"name. ":              "name",
		"CON":                 "_CON",
		"nul.txt":             "_nul.txt",
		"normal name (1).pdf": "normal name (1).pdf",
		"Türkçe dosya.docx":   "Türkçe dosya.docx",
	}
	for in, want := range cases {
		if got := sanitizeOpenFileName(in); got != want {
			t.Errorf("sanitizeOpenFileName(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("ş", 300) + ".txt"
	got := sanitizeOpenFileName(long)
	if len(got) > 200 || !strings.HasSuffix(got, ".txt") || !utf8ValidString(got) {
		t.Errorf("long name not truncated safely: len=%d %q", len(got), got[len(got)-10:])
	}
}

func utf8ValidString(s string) bool { return strings.ToValidUTF8(s, "�") == s }

func TestHardening_DownloadToPrivateTempAndOpen_FailureCleansUp(t *testing.T) {
	tmpRoot := t.TempDir()
	t.Setenv("TMPDIR", tmpRoot)
	t.Setenv("TMP", tmpRoot)
	t.Setenv("TEMP", tmpRoot)
	capture := installOpenHook(t)

	err := downloadToPrivateTempAndOpen(context.Background(), "/srv/file.txt", func(ctx context.Context, w io.Writer) error {
		_, _ = w.Write([]byte("partial"))
		return errors.New("connection reset")
	})
	if err == nil {
		t.Fatalf("expected download error")
	}
	if len(capture.paths) != 0 {
		t.Errorf("app must not be launched after a failed download")
	}
	entries, _ := os.ReadDir(tmpRoot)
	if len(entries) != 0 {
		t.Errorf("private temp dir not cleaned up: %v", entries)
	}

	// FTP-style success path through the same helper.
	if err := downloadToPrivateTempAndOpen(context.Background(), "/srv/a:b.txt", func(ctx context.Context, w io.Writer) error {
		_, err := w.Write([]byte("ok"))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(capture.paths) != 1 || capture.contents[0] != "ok" || filepath.Base(capture.paths[0]) != "a_b.txt" {
		t.Errorf("unexpected launch: %v %v", capture.paths, capture.contents)
	}
	if capture.openAtFn[0] {
		t.Errorf("file still open at launch")
	}
}

// =============================================================================
// Round 2
// =============================================================================

// R2-1: Dedup must not delete the older same-name/same-size file unless MD5 proves equality.
func TestHardening2_Dedup_DifferentTimeDifferentMD5_KeepsOlder(t *testing.T) {
	now := time.Now()
	older := now.Add(-2 * time.Hour)
	m := &mockFileSource{kind: SourceGDrive, entries: map[string][]FileEntry{}, files: map[string][]byte{}, stats: map[string]FileEntry{}}
	newer := FileEntry{Name: "report.pdf", FullPath: "/report_new.pdf", Size: 5000, DriveID: "id_new", Md5Checksum: "hash_NEW", ModifiedUtc: &now}
	old := FileEntry{Name: "report.pdf", FullPath: "/report_old.pdf", Size: 5000, DriveID: "id_old", Md5Checksum: "hash_OLD", ModifiedUtc: &older}
	m.entries["/"] = []FileEntry{newer, old}
	m.stats[newer.FullPath] = newer
	m.stats[old.FullPath] = old

	res, err := NewTransferEngine(nil, nil).DeduplicateFilesInDirectory(context.Background(), m, "/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.DeletedFilesCount != 0 {
		t.Errorf("older file with different content must not be deleted, deleted=%v", res.DeletedFiles)
	}
	found := false
	for _, st := range m.stats {
		if st.DriveID == "id_old" {
			found = true
		}
	}
	if !found {
		t.Errorf("older file was removed")
	}
	if res.RenamedFilesCount != 1 {
		t.Errorf("different-content duplicate should be numbered like the same-time case, renamed=%d", res.RenamedFilesCount)
	}
}

func TestHardening2_Dedup_DifferentTimeSameMD5_DeletesOlder(t *testing.T) {
	now := time.Now()
	older := now.Add(-2 * time.Hour)
	m := &mockFileSource{kind: SourceGDrive, entries: map[string][]FileEntry{}, files: map[string][]byte{}, stats: map[string]FileEntry{}}
	newer := FileEntry{Name: "r.pdf", FullPath: "/r_new.pdf", Size: 50, DriveID: "id_new", Md5Checksum: "same", ModifiedUtc: &now}
	old := FileEntry{Name: "r.pdf", FullPath: "/r_old.pdf", Size: 50, DriveID: "id_old", Md5Checksum: "SAME", ModifiedUtc: &older}
	m.entries["/"] = []FileEntry{newer, old}
	m.stats[newer.FullPath] = newer
	m.stats[old.FullPath] = old
	res, err := NewTransferEngine(nil, nil).DeduplicateFilesInDirectory(context.Background(), m, "/", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.DeletedFilesCount != 1 || len(res.DeletedFiles) != 1 || res.DeletedFiles[0] != "/r_old.pdf" {
		t.Errorf("MD5-equal older duplicate should be deleted, got %+v", res.DeletedFiles)
	}
}

// R2-2: A listed size that differs from the real size (symlink, growing file) is
// accepted when a fresh Stat matches the downloaded byte count.
func TestHardening2_RemoteToLocal_ListedSizeStale_RestatAccepts(t *testing.T) {
	payload := bytes.Repeat([]byte("L"), 100)
	for _, op := range []OperationType{OpCopy, OpMove} {
		t.Run(string(op), func(t *testing.T) {
			src := newMemSource(SourceSFTP)
			src.put("/r/link.txt", payload, time.Now()) // Stat & Download: 100 bytes
			tgtDir := t.TempDir()
			task := TransferTask{SourceFs: src, SourcePath: "/r/link.txt", SourceName: "link.txt",
				TargetFs: NewLocalFileSource(), TargetDir: tgtDir, Size: 23 /* listed (link) size */, Op: op}
			if err := NewTransferEngine(nil, nil).executeTask(context.Background(), 1, task, ConflictOverwrite); err != nil {
				t.Fatalf("%s should succeed when a fresh Stat confirms the bytes: %v", op, err)
			}
			if d, _ := os.ReadFile(filepath.Join(tgtDir, "link.txt")); !bytes.Equal(d, payload) {
				t.Errorf("target content mismatch (%d bytes)", len(d))
			}
			_, stillThere := src.get("/r/link.txt")
			if op == OpMove && stillThere {
				t.Errorf("verified move should delete the source")
			}
			if op == OpCopy && !stillThere {
				t.Errorf("copy must keep the source")
			}
		})
	}
}

func TestHardening2_RemoteToLocal_StatAgreesWithListing_ShortStillRejected(t *testing.T) {
	src := newMemSource(SourceSFTP)
	src.put("/r/f.txt", bytes.Repeat([]byte("s"), 23), time.Now()) // Stat says 23
	src.shortDownloadBytes = 10                                    // only 10 delivered
	tgtDir := t.TempDir()
	task := TransferTask{SourceFs: src, SourcePath: "/r/f.txt", SourceName: "f.txt",
		TargetFs: NewLocalFileSource(), TargetDir: tgtDir, Size: 23, Op: OpCopy}
	if err := NewTransferEngine(nil, nil).executeTask(context.Background(), 1, task, ConflictOverwrite); err == nil {
		t.Fatalf("short download must still be rejected")
	}
	if _, err := os.Stat(filepath.Join(tgtDir, "f.txt")); !os.IsNotExist(err) {
		t.Errorf("target must not be created")
	}
}

// R2-3: GDrive GetContent uses the shared 10 MB limit.
func TestHardening2_GDriveGetContent_Limit(t *testing.T) {
	var downloads atomic.Int32
	bodies := map[string]int{"id_big": 64, "id_liar": maxContentEditBytes + 1, "id_small": 5}
	client := &http.Client{Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
		for id, n := range bodies {
			if strings.Contains(req.URL.Path, "/files/"+id) && req.URL.Query().Get("alt") == "media" {
				downloads.Add(1)
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/octet-stream"}},
					Body: io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("h"), n))), Request: req}, nil
			}
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL)
	})}
	srv, err := drive.NewService(context.Background(), option.WithHTTPClient(client), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	g := NewGDriveFileSource(srv)
	g.SetFolderCache("/D", "folder_id", 10*time.Minute)
	g.initAuthoritativeFolder("/D", "folder_id")
	g.commitFileInIndex("/D", &drive.File{Id: "id_big", Name: "big.txt", Size: maxContentEditBytes + 1, MimeType: "text/plain"})
	g.commitFileInIndex("/D", &drive.File{Id: "id_liar", Name: "liar.txt", Size: 10, MimeType: "text/plain"})
	g.commitFileInIndex("/D", &drive.File{Id: "id_small", Name: "small.txt", Size: 5, MimeType: "text/plain"})

	if _, err := g.GetContent(context.Background(), "/D/big.txt"); !errors.Is(err, errContentTooLarge) {
		t.Errorf("big: expected errContentTooLarge, got %v", err)
	}
	if downloads.Load() != 0 {
		t.Errorf("big: must be rejected before downloading (downloads=%d)", downloads.Load())
	}
	if _, err := g.GetContent(context.Background(), "/D/liar.txt"); !errors.Is(err, errContentTooLarge) {
		t.Errorf("liar: expected errContentTooLarge, got %v", err)
	}
	if got, err := g.GetContent(context.Background(), "/D/small.txt"); err != nil || got != "hhhhh" {
		t.Errorf("small: %q %v", got, err)
	}
}

// R2-4: '\' is a valid name character for FTP/SFTP and for local files outside Windows.
func TestHardening2_Rename_BackslashAllowedOutsideWindowsLocal(t *testing.T) {
	src := startTestSFTPServer(t)
	dir := t.TempDir()
	f := filepath.Join(dir, "orig.txt")
	_ = os.WriteFile(f, []byte("x"), 0644)
	if runtime.GOOS == "windows" {
		t.Log("skipping the renames to a name with a backslash: the test's SFTP server stores on this machine, where it separates folders")
	} else {
		if err := src.Rename(context.Background(), f, `back\slash.txt`); err != nil {
			t.Fatalf("SFTP rename with backslash should succeed: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, `back\slash.txt`)); err != nil {
			t.Errorf("renamed file missing: %v", err)
		}
		f = filepath.Join(dir, `back\slash.txt`)

		lf := filepath.Join(dir, "local.txt")
		_ = os.WriteFile(lf, []byte("y"), 0644)
		if err := NewLocalFileSource().Rename(context.Background(), lf, `a\b.txt`); err != nil {
			t.Fatalf("local rename with backslash should succeed on %s: %v", runtime.GOOS, err)
		}
		if _, err := os.Stat(filepath.Join(dir, `a\b.txt`)); err != nil {
			t.Errorf("renamed local file missing: %v", err)
		}
	}
	// '/' stays forbidden everywhere.
	if err := src.Rename(context.Background(), f, "x/y"); err == nil {
		t.Errorf("'/' must be rejected for SFTP")
	}
}

// R2-5: Stale gdrivetools-open-* directories (>24h, real dirs only) are removed on the next open.
func TestHardening2_OpenDefault_CleansStaleDirs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink setup")
	}
	tmpRoot := t.TempDir()
	t.Setenv("TMPDIR", tmpRoot)
	installOpenHook(t)
	old := time.Now().Add(-48 * time.Hour)

	mk := func(name string) string {
		p := filepath.Join(tmpRoot, name)
		_ = os.MkdirAll(p, 0700)
		_ = os.WriteFile(filepath.Join(p, "f.txt"), []byte("x"), 0600)
		return p
	}
	staleDir := mk("gdrivetools-open-stale")
	freshDir := mk("gdrivetools-open-fresh")
	otherOld := mk("other-app-dir")
	elsewhere := mk("keep-target")
	staleLink := filepath.Join(tmpRoot, "gdrivetools-open-link")
	_ = os.Symlink(elsewhere, staleLink)
	staleFile := filepath.Join(tmpRoot, "gdrivetools-open-file")
	_ = os.WriteFile(staleFile, []byte("x"), 0600)
	for _, p := range []string{staleDir, otherOld, elsewhere, staleFile} {
		_ = os.Chtimes(p, old, old)
	}
	_ = exec.Command("touch", "-h", "-d", "@"+fmt.Sprint(old.Unix()), staleLink).Run()

	if err := downloadToPrivateTempAndOpen(context.Background(), "/srv/new.txt", func(ctx context.Context, w io.Writer) error {
		_, err := w.Write([]byte("n"))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Lstat(staleDir); !os.IsNotExist(err) {
		t.Errorf("stale gdrivetools-open dir should be removed")
	}
	for _, p := range []string{freshDir, otherOld, staleLink, staleFile, filepath.Join(elsewhere, "f.txt")} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s must be kept: %v", p, err)
		}
	}
}

// R2-6: if the target was removed and the final rename fails, the .part file is
// the only copy of the data and must be kept (and named in the error).
type fakeRemoteFS struct {
	files      map[string]string
	failRename map[int]bool // fail the n-th rename call (1-based)
	renames    int
	failRemove bool
}

func (f *fakeRemoteFS) rename(from, to string) error {
	f.renames++
	if f.failRename[f.renames] {
		return fmt.Errorf("rename #%d refused", f.renames)
	}
	f.files[to] = f.files[from]
	delete(f.files, from)
	return nil
}

func (f *fakeRemoteFS) remove(p string) error {
	if f.failRemove {
		return errors.New("remove refused")
	}
	delete(f.files, p)
	return nil
}

func TestHardening2_CommitPartUpload_KeepsPartAfterTargetRemoved(t *testing.T) {
	// Every rename fails, removal of the old target succeeds -> old data gone,
	// the .part holds the only copy.
	fs := &fakeRemoteFS{files: map[string]string{"/t.bin": "old", "/t.bin.part": "new"},
		failRename: map[int]bool{1: true, 2: true, 3: true}}
	keep, err := commitPartUpload("/t.bin.part", "/t.bin", []func(string, string) error{fs.rename, fs.rename}, fs.remove)
	if err == nil {
		t.Fatalf("expected an error")
	}
	if !keep {
		t.Errorf("keepPart must be true once the target was removed")
	}
	if !strings.Contains(err.Error(), "/t.bin.part") {
		t.Errorf("error must name the .part path: %v", err)
	}

	// Target could not be removed: old target intact, .part may be discarded.
	fs2 := &fakeRemoteFS{files: map[string]string{"/t.bin": "old", "/t.bin.part": "new"},
		failRename: map[int]bool{1: true, 2: true}, failRemove: true}
	keep, err = commitPartUpload("/t.bin.part", "/t.bin", []func(string, string) error{fs2.rename}, fs2.remove)
	if err == nil || keep {
		t.Errorf("remove failed: expected error and keepPart=false, got keep=%v err=%v", keep, err)
	}
	if fs2.files["/t.bin"] != "old" {
		t.Errorf("old target must be intact")
	}

	// First rename fails, retry after removal succeeds.
	fs3 := &fakeRemoteFS{files: map[string]string{"/t.bin": "old", "/t.bin.part": "new"}, failRename: map[int]bool{1: true}}
	keep, err = commitPartUpload("/t.bin.part", "/t.bin", []func(string, string) error{fs3.rename}, fs3.remove)
	if err != nil || keep || fs3.files["/t.bin"] != "new" {
		t.Errorf("retry path: keep=%v err=%v files=%v", keep, err, fs3.files)
	}
}

func TestHardening2_SFTPUpload_OverwriteAndFailureKeepsData(t *testing.T) {
	src := startTestSFTPServer(t)
	dir := t.TempDir()
	target := filepath.Join(dir, "data.bin")
	_ = os.WriteFile(target, []byte("old"), 0644)

	// Normal overwrite (posix-rename) works and leaves no .part behind.
	if err := src.Upload(context.Background(), strings.NewReader("new content"), target, 11, nil, nil); err != nil {
		t.Fatalf("overwrite upload failed: %v", err)
	}
	if d, _ := os.ReadFile(target); string(d) != "new content" {
		t.Errorf("target not replaced: %q", d)
	}

	// Target is a non-empty directory: every rename and the removal fail.
	// The old target stays intact and no stray .part is left.
	blocker := filepath.Join(dir, "blocked")
	_ = os.MkdirAll(filepath.Join(blocker, "inner"), 0755)
	if err := src.Upload(context.Background(), strings.NewReader("abc"), blocker, 3, nil, nil); err == nil {
		t.Fatalf("upload onto a non-empty directory must fail")
	}
	if _, err := os.Stat(filepath.Join(blocker, "inner")); err != nil {
		t.Errorf("existing target must be intact: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".part.") {
			t.Errorf("stray .part left after failed upload with intact target: %s", e.Name())
		}
	}
}

func TestHardening2_ValidateRenameName_PerKind(t *testing.T) {
	for _, k := range []FileSourceKind{SourceFTP, SourceSFTP, SourceGDrive} {
		if err := validateRenameName(k, `a\b`); err != nil {
			t.Errorf("%s: backslash must be allowed: %v", k, err)
		}
		if err := validateRenameName(k, "a/b"); err == nil {
			t.Errorf("%s: '/' must be rejected", k)
		}
	}
	err := validateRenameName(SourceLocal, `a\b`)
	if runtime.GOOS == "windows" && err == nil {
		t.Errorf("local on Windows: backslash must be rejected")
	}
	if runtime.GOOS != "windows" && err != nil {
		t.Errorf("local on %s: backslash must be allowed: %v", runtime.GOOS, err)
	}
}
