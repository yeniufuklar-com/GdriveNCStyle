package ncommander

// Görev 6: fark listesinden üretilen işlerde, yıkıcı adımdan (taşımada
// kaynağın silinmesi, hedefin üzerine yazılması) hemen önce öğe yeniden
// okunur ve anlık görüntüyle karşılaştırılır (§12.3). Taşıma sonrası klasör
// temizliği yalnızca gerçekten boşalan, korunmayan klasörleri kaldırır ve
// karşılaştırma kökünü asla kaldırmaz (§12.4, anti-hedef 3 ve 5).

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// isolateHome: hiçbir test gerçek ev klasörüne (ör. işletim sistemi çöpü)
// dokunmasın.
func isolateHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
}

func writeTestFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fileSnap yerel bir dosyanın şu anki anlık görüntüsü.
func fileSnap(t *testing.T, p string) *ItemSnapshot {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return &ItemSnapshot{Size: fi.Size(), MtimeUnixNano: fi.ModTime().UnixNano()}
}

// dirSnap yerel bir klasörün alt ağaç sayıları (sembolik bağlar hariç,
// tarayıcı gibi).
func dirSnap(t *testing.T, root string) *ItemSnapshot {
	t.Helper()
	s := &ItemSnapshot{IsDir: true}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			s.SubtreeDirs++
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		s.SubtreeFiles++
		s.SubtreeBytes += fi.Size()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// itemsByPath: işin SKIPPED/FAILED öğeleri, kaynak yoluna göre.
func itemsByPath(t *testing.T, m *Manager, jobID string) map[string]QueueItemRecord {
	t.Helper()
	items, err := m.GetFailedItems(jobID)
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]QueueItemRecord, len(items))
	for _, it := range items {
		out[it.SrcPath] = it
	}
	return out
}

func assertSkipped(t *testing.T, items map[string]QueueItemRecord, p, reason string) {
	t.Helper()
	it, ok := items[p]
	if !ok {
		t.Fatalf("no SKIPPED item for %s (items: %+v)", p, items)
	}
	if it.Status != QueueItemStatusSkipped || it.ErrorMsg != reason {
		t.Fatalf("item %s = %s/%q, want %s/%q", p, it.Status, it.ErrorMsg, QueueItemStatusSkipped, reason)
	}
}

func assertJobStatus(t *testing.T, m *Manager, jobID, want string) {
	t.Helper()
	rec, err := m.GetQueueDB().GetJob(jobID)
	if err != nil || rec == nil {
		t.Fatalf("job %s: %v", jobID, err)
	}
	if rec.Status != want {
		t.Fatalf("job status = %s, want %s", rec.Status, want)
	}
}

func assertExists(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); err != nil {
		t.Fatalf("%s must exist: %v", p, err)
	}
}

func TestVerifySnapshotFileChanged(t *testing.T) {
	ctx := context.Background()
	src := NewLocalFileSource()
	p := filepath.Join(t.TempDir(), "a.txt")
	writeTestFile(t, p, "first")
	snap := fileSnap(t, p)
	tol := snapshotTolerance(SourceLocal)

	if ok, reason, err := verifySnapshot(ctx, src, p, nil, tol); !ok || reason != "" || err != nil {
		t.Fatalf("nil snapshot = %v/%q/%v, want ok", ok, reason, err)
	}
	if ok, reason, err := verifySnapshot(ctx, src, p, snap, tol); !ok || err != nil {
		t.Fatalf("unchanged = %v/%q/%v, want ok", ok, reason, err)
	}

	writeTestFile(t, p, "second, longer")
	ok, reason, err := verifySnapshot(ctx, src, p, snap, tol)
	if ok || reason != VerifyReasonChanged || err != nil {
		t.Fatalf("size changed = %v/%q/%v, want false/%s", ok, reason, err, VerifyReasonChanged)
	}

	// Aynı boyut, tarih toleransın dışında.
	snap = fileSnap(t, p)
	later := time.Unix(0, snap.MtimeUnixNano).Add(10 * time.Second)
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatal(err)
	}
	if ok, reason, _ := verifySnapshot(ctx, src, p, snap, tol); ok || reason != VerifyReasonChanged {
		t.Fatalf("mtime changed = %v/%q, want changed", ok, reason)
	}
	// Tolerans içinde: aynı.
	near := time.Unix(0, snap.MtimeUnixNano).Add(time.Second)
	if err := os.Chtimes(p, near, near); err != nil {
		t.Fatal(err)
	}
	if ok, reason, _ := verifySnapshot(ctx, src, p, snap, tol); !ok {
		t.Fatalf("mtime within tolerance = changed (%q)", reason)
	}

	// Dosya yerine klasör: değişmiş.
	if ok, reason, _ := verifySnapshot(ctx, src, filepath.Dir(p), snap, tol); ok || reason != VerifyReasonChanged {
		t.Fatalf("type changed = %v/%q, want changed", ok, reason)
	}

	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if ok, reason, err := verifySnapshot(ctx, src, p, snap, tol); ok || reason != VerifyReasonNotFound || err != nil {
		t.Fatalf("missing = %v/%q/%v, want false/%s", ok, reason, err, VerifyReasonNotFound)
	}
}

func TestSnapshotToleranceAndFTPHourShift(t *testing.T) {
	if got := snapshotTolerance(SourceFTP); got != DiffFTPMtimeTolerance {
		t.Fatalf("ftp tolerance = %v", got)
	}
	for _, k := range []FileSourceKind{SourceLocal, SourceGDrive, SourceSFTP, SourceNCShare} {
		if got := snapshotTolerance(k); got != DiffMtimeTolerance {
			t.Fatalf("%s tolerance = %v", k, got)
		}
	}

	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	snap := &ItemSnapshot{Size: 5, MtimeUnixNano: base.UnixNano(), Md5: "ABC"}
	at := func(d time.Duration) *FileEntry {
		m := base.Add(d)
		return &FileEntry{Size: 5, ModifiedUtc: &m}
	}
	cases := []struct {
		name string
		kind FileSourceKind
		e    *FileEntry
		want bool
	}{
		{"ftp within 60s", SourceFTP, at(50 * time.Second), true},
		{"ftp hour shift", SourceFTP, at(3*time.Hour + 30*time.Second), true},
		{"ftp off by 2 min", SourceFTP, at(2 * time.Minute), false},
		{"local hour shift is a change", SourceLocal, at(time.Hour), false},
		{"local 1s", SourceLocal, at(time.Second), true},
		{"no mtime now, had one", SourceLocal, &FileEntry{Size: 5}, false},
		{"md5 differs", SourceGDrive, &FileEntry{Size: 5, ModifiedUtc: &base, Md5Checksum: "def"}, false},
		{"md5 same (case)", SourceGDrive, &FileEntry{Size: 5, ModifiedUtc: &base, Md5Checksum: "abc"}, true},
		{"size differs", SourceGDrive, &FileEntry{Size: 6, ModifiedUtc: &base}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := fileMatchesSnapshot(c.kind, c.e, snap, snapshotTolerance(c.kind)); got != c.want {
				t.Fatalf("fileMatchesSnapshot = %v, want %v", got, c.want)
			}
		})
	}
}

func TestVerifySnapshotDirChanged(t *testing.T) {
	ctx := context.Background()
	src := NewLocalFileSource()
	dir := filepath.Join(t.TempDir(), "D")
	writeTestFile(t, filepath.Join(dir, "a.txt"), "aaa")
	writeTestFile(t, filepath.Join(dir, "sub", "b.txt"), "bb")
	snap := dirSnap(t, dir)
	if snap.SubtreeFiles != 2 || snap.SubtreeDirs != 1 || snap.SubtreeBytes != 5 {
		t.Fatalf("fixture snapshot = %+v", snap)
	}
	tol := snapshotTolerance(SourceLocal)

	if ok, reason, err := verifySnapshot(ctx, src, dir, snap, tol); !ok || err != nil {
		t.Fatalf("unchanged dir = %v/%q/%v", ok, reason, err)
	}

	writeTestFile(t, filepath.Join(dir, "sub", "new.txt"), "")
	ok, reason, err := verifySnapshot(ctx, src, dir, snap, tol)
	if ok || reason != VerifyReasonChanged || err != nil {
		t.Fatalf("file added = %v/%q/%v, want false/%s", ok, reason, err, VerifyReasonChanged)
	}

	// Sınır aşılırsa doğrulanamaz: atlanır.
	snap = dirSnap(t, dir)
	old := diffVerifyMaxEntries
	diffVerifyMaxEntries = 2
	t.Cleanup(func() { diffVerifyMaxEntries = old })
	if ok, reason, _ := verifySnapshot(ctx, src, dir, snap, tol); ok || reason != VerifyReasonTooLarge {
		t.Fatalf("over limit = %v/%q, want false/%s", ok, reason, VerifyReasonTooLarge)
	}
	diffVerifyMaxEntries = old

	// Dosya beklenirken klasör / yok.
	if ok, reason, _ := verifySnapshot(ctx, src, filepath.Join(dir, "a.txt"), snap, tol); ok || reason != VerifyReasonChanged {
		t.Fatalf("dir became file = %v/%q", ok, reason)
	}
	if ok, reason, _ := verifySnapshot(ctx, src, filepath.Join(dir, "nope"), snap, tol); ok || reason != VerifyReasonNotFound {
		t.Fatalf("missing dir = %v/%q", ok, reason)
	}
}

// diffJobFixture: src ve t klasörleri ile kuyruk veritabanlı bir Manager.
func newDiffJobFixture(t *testing.T) detailedFixture {
	t.Helper()
	isolateHome(t)
	base := t.TempDir()
	src := filepath.Join(base, "src")
	tgt := filepath.Join(base, "t")
	for _, d := range []string{src, tgt} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m, finished := newDetailedManager(t, filepath.Join(base, "queue.db"))
	t.Cleanup(func() { _ = m.GetQueueDB().Close() })
	return detailedFixture{Base: base, Src: src, Tgt: tgt, Manager: m, Finished: finished}
}

func TestDiffMoveSkipsChangedSource(t *testing.T) {
	f := newDiffJobFixture(t)
	a := filepath.Join(f.Src, "a.txt")
	b := filepath.Join(f.Src, "b.txt")
	writeTestFile(t, a, "a-content")
	writeTestFile(t, b, "b-content")
	details := []QueueItemDetail{
		{Path: a, Name: "a.txt", Snapshot: fileSnap(t, a)},
		{Path: b, Name: "b.txt", Snapshot: fileSnap(t, b)},
	}
	// Karşılaştırmadan sonra a.txt değişti.
	writeTestFile(t, a, "a-content changed after compare")

	jobID, err := f.Manager.StartTransferDetailed(context.Background(), OpMove, "local", details, "local", f.Tgt, ConflictSmartSkip, 2, 0, "diff_1", nil)
	if err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 {
		t.Fatalf("a skip is not an error: %v", fe.Errors)
	}
	if fe.Skipped != 1 {
		t.Fatalf("finish event skipped = %d, want 1", fe.Skipped)
	}

	assertFile(t, a, "a-content changed after compare")
	assertMissing(t, filepath.Join(f.Tgt, "a.txt"))
	assertFile(t, filepath.Join(f.Tgt, "b.txt"), "b-content")
	assertMissing(t, b)

	items := itemsByPath(t, f.Manager, jobID)
	assertSkipped(t, items, a, VerifyReasonChanged)
	if _, ok := items[b]; ok {
		t.Fatalf("b.txt must not be listed as failed/skipped: %+v", items[b])
	}
	// Yalnızca atlanan öğeler: iş başarısız değil, tamamlandı.
	assertJobStatus(t, f.Manager, jobID, JobStatusCompleted)
}

func TestDiffMoveSourceMissingIsSkippedNotFound(t *testing.T) {
	f := newDiffJobFixture(t)
	a := filepath.Join(f.Src, "a.txt")
	writeTestFile(t, a, "a")
	details := []QueueItemDetail{{Path: a, Name: "a.txt", Snapshot: fileSnap(t, a)}}
	if err := os.Remove(a); err != nil {
		t.Fatal(err)
	}
	jobID, err := f.Manager.StartTransferDetailed(context.Background(), OpMove, "local", details, "local", f.Tgt, ConflictSmartSkip, 1, 0, "diff_1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) > 0 {
		t.Fatalf("errors: %v", fe.Errors)
	}
	assertSkipped(t, itemsByPath(t, f.Manager, jobID), a, VerifyReasonNotFound)
}

func TestDiffSnapshotVerifiedWithoutDiffID(t *testing.T) {
	// Bir öğe anlık görüntü taşıyorsa (yeniden deneme, sürdürülen iş, DiffID
	// boş olsa da) her zaman yeniden doğrulanır.
	f := newDiffJobFixture(t)
	a := filepath.Join(f.Src, "a.txt")
	writeTestFile(t, a, "a")
	details := []QueueItemDetail{{Path: a, Name: "a.txt", Snapshot: &ItemSnapshot{Size: 999, MtimeUnixNano: 1}}}
	if _, err := f.Manager.StartTransferDetailed(context.Background(), OpMove, "local", details, "local", f.Tgt, ConflictSmartSkip, 1, 0, "", nil); err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) > 0 || fe.Skipped != 1 {
		t.Fatalf("errors=%v skipped=%d", fe.Errors, fe.Skipped)
	}
	assertFile(t, a, "a")
	assertMissing(t, filepath.Join(f.Tgt, "a.txt"))
}

func TestDiffMoveSkipsChangedFolder(t *testing.T) {
	f := newDiffJobFixture(t)
	changed := filepath.Join(f.Src, "F")
	same := filepath.Join(f.Src, "G")
	writeTestFile(t, filepath.Join(changed, "x.txt"), "x")
	writeTestFile(t, filepath.Join(changed, "sub", "y.txt"), "y")
	writeTestFile(t, filepath.Join(same, "z.txt"), "z")
	details := []QueueItemDetail{
		{Path: changed, Name: "F", IsDir: true, Snapshot: dirSnap(t, changed)},
		{Path: same, Name: "G", IsDir: true, Snapshot: dirSnap(t, same)},
	}
	writeTestFile(t, filepath.Join(changed, "sub", "late.txt"), "late")

	jobID, err := f.Manager.StartTransferDetailed(context.Background(), OpMove, "local", details, "local", f.Tgt, ConflictSmartSkip, 2, 0, "diff_1", nil)
	if err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 || fe.Skipped != 1 {
		t.Fatalf("errors=%v skipped=%d", fe.Errors, fe.Skipped)
	}
	// Değişen klasörün hiçbir çocuğu işlenmedi.
	assertFile(t, filepath.Join(changed, "x.txt"), "x")
	assertFile(t, filepath.Join(changed, "sub", "y.txt"), "y")
	assertFile(t, filepath.Join(changed, "sub", "late.txt"), "late")
	assertMissing(t, filepath.Join(f.Tgt, "F"))
	// Değişmeyen klasör taşındı ve boşalan kaynak kaldırıldı.
	assertFile(t, filepath.Join(f.Tgt, "G", "z.txt"), "z")
	assertMissing(t, same)

	items := itemsByPath(t, f.Manager, jobID)
	if len(items) != 1 {
		t.Fatalf("want exactly one SKIPPED item (the folder), got %+v", items)
	}
	assertSkipped(t, items, changed, VerifyReasonChanged)
	assertJobStatus(t, f.Manager, jobID, JobStatusCompleted)
}

func TestDiffMoveCleanupKeepsNonEmpty(t *testing.T) {
	f := newDiffJobFixture(t)
	dDir := filepath.Join(f.Src, "D")
	eDir := filepath.Join(f.Src, "E")
	da := filepath.Join(dDir, "a")
	ex := filepath.Join(eDir, "x")
	writeTestFile(t, da, "moved-a")
	writeTestFile(t, filepath.Join(dDir, "same"), "same on both sides")
	writeTestFile(t, ex, "moved-x")
	details := []QueueItemDetail{
		{Path: da, Name: "a", RelTarget: "D", Snapshot: fileSnap(t, da)},
		{Path: ex, Name: "x", RelTarget: "E", Snapshot: fileSnap(t, ex)},
	}
	cleanup := []string{dDir, eDir}

	if _, err := f.Manager.StartTransferDetailed(context.Background(), OpMove, "local", details, "local", f.Tgt, ConflictSmartSkip, 2, 0, "diff_1", cleanup); err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) > 0 {
		t.Fatalf("errors: %v", fe.Errors)
	}
	assertFile(t, filepath.Join(f.Tgt, "D", "a"), "moved-a")
	assertFile(t, filepath.Join(f.Tgt, "E", "x"), "moved-x")
	// D'de listede olmayan "same" kaldı: D kaynakta kalır (anti-hedef 5).
	assertFile(t, filepath.Join(dDir, "same"), "same on both sides")
	assertMissing(t, da)
	// E'nin tek çocuğu taşındı: E kaldırıldı.
	assertMissing(t, eDir)
	assertExists(t, f.Src)
}

func TestDiffMoveCleanupNeverRemovesRoot(t *testing.T) {
	f := newDiffJobFixture(t)
	eDir := filepath.Join(f.Src, "E")
	ex := filepath.Join(eDir, "x")
	writeTestFile(t, ex, "x")
	outside := filepath.Join(f.Base, "elsewhere", "empty")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	details := []QueueItemDetail{{Path: ex, Name: "x", RelTarget: "E", Snapshot: fileSnap(t, ex)}}
	// Hatalı bir liste: kök ve işle ilgisiz bir klasör de verilmiş.
	cleanup := []string{eDir, f.Src, outside}

	if _, err := f.Manager.StartTransferDetailed(context.Background(), OpMove, "local", details, "local", f.Tgt, ConflictSmartSkip, 1, 0, "diff_1", cleanup); err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) > 0 {
		t.Fatalf("errors: %v", fe.Errors)
	}
	assertFile(t, filepath.Join(f.Tgt, "E", "x"), "x")
	assertMissing(t, eDir)
	// Kök boşaldı ama karşılaştırma köküdür: kalır. İlgisiz klasör kalır.
	assertExists(t, f.Src)
	assertExists(t, outside)
}

func TestDiffMoveCleanupKeepsFolderOfSkippedItem(t *testing.T) {
	f := newDiffJobFixture(t)
	eDir := filepath.Join(f.Src, "E")
	ex := filepath.Join(eDir, "x")
	writeTestFile(t, ex, "x")
	details := []QueueItemDetail{{Path: ex, Name: "x", RelTarget: "E", Snapshot: fileSnap(t, ex)}}
	writeTestFile(t, ex, "x changed")

	jobID, err := f.Manager.StartTransferDetailed(context.Background(), OpMove, "local", details, "local", f.Tgt, ConflictSmartSkip, 1, 0, "diff_1", []string{eDir})
	if err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) > 0 {
		t.Fatalf("errors: %v", fe.Errors)
	}
	assertFile(t, ex, "x changed")
	assertSkipped(t, itemsByPath(t, f.Manager, jobID), ex, VerifyReasonChanged)
}

func TestDiffOverwriteVerifiesTarget(t *testing.T) {
	f := newDiffJobFixture(t)
	names := []string{"changed.txt", "touched.txt", "intact.txt", "vanished.txt", "unknown.txt"}
	details := make([]QueueItemDetail, 0, len(names))
	for _, n := range names {
		writeTestFile(t, filepath.Join(f.Src, n), "new source "+n)
		writeTestFile(t, filepath.Join(f.Tgt, n), "old target "+n)
		d := QueueItemDetail{Path: filepath.Join(f.Src, n), Name: n, Snapshot: fileSnap(t, filepath.Join(f.Src, n))}
		if n != "unknown.txt" {
			d.TargetSnapshot = fileSnap(t, filepath.Join(f.Tgt, n))
		}
		details = append(details, d)
	}
	// Karşılaştırmadan sonra hedefte değişiklikler:
	writeTestFile(t, filepath.Join(f.Tgt, "changed.txt"), "target edited after compare")
	touched := filepath.Join(f.Tgt, "touched.txt")
	later := time.Unix(0, details[1].TargetSnapshot.MtimeUnixNano).Add(time.Minute)
	if err := os.Chtimes(touched, later, later); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.Tgt, "vanished.txt")); err != nil {
		t.Fatal(err)
	}
	// unknown.txt: TargetSnapshot yok ama hedefte var → işin çakışma
	// politikası (Atla) uygulanır, sessizce üzerine yazılmaz.

	jobID, err := f.Manager.StartTransferDetailed(context.Background(), OpCopy, "local", details, "local", f.Tgt, ConflictSkip, 2, 0, "diff_1", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Atla politikası, anlık görüntüsü tutan intact.txt'nin üzerine de yazmaz;
	// burada yalnızca doğrulamanın Atla'dan ÖNCE işlediği denetlenir.
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 || fe.Skipped != 3 {
		t.Fatalf("errors=%v skipped=%d, want 3 skipped", fe.Errors, fe.Skipped)
	}
	assertFile(t, filepath.Join(f.Tgt, "changed.txt"), "target edited after compare")
	assertFile(t, touched, "old target touched.txt")
	assertMissing(t, filepath.Join(f.Tgt, "vanished.txt"))
	assertFile(t, filepath.Join(f.Tgt, "unknown.txt"), "old target unknown.txt")

	items := itemsByPath(t, f.Manager, jobID)
	assertSkipped(t, items, filepath.Join(f.Src, "changed.txt"), VerifyReasonChanged)
	assertSkipped(t, items, filepath.Join(f.Src, "touched.txt"), VerifyReasonChanged)
	assertSkipped(t, items, filepath.Join(f.Src, "vanished.txt"), VerifyReasonNotFound)
	assertJobStatus(t, f.Manager, jobID, JobStatusCompleted)

	// Üzerine yazma politikasıyla: değişmemiş hedef yazılır, değişmiş olan
	// yine korunur.
	g := newDiffJobFixture(t)
	for _, n := range []string{"keep.txt", "write.txt"} {
		writeTestFile(t, filepath.Join(g.Src, n), "new "+n)
		writeTestFile(t, filepath.Join(g.Tgt, n), "old "+n)
	}
	od := []QueueItemDetail{
		{Path: filepath.Join(g.Src, "keep.txt"), Name: "keep.txt", TargetSnapshot: fileSnap(t, filepath.Join(g.Tgt, "keep.txt"))},
		{Path: filepath.Join(g.Src, "write.txt"), Name: "write.txt", TargetSnapshot: fileSnap(t, filepath.Join(g.Tgt, "write.txt"))},
	}
	writeTestFile(t, filepath.Join(g.Tgt, "keep.txt"), "edited target keep.txt")
	if _, err := g.Manager.StartTransferDetailed(context.Background(), OpMove, "local", od, "local", g.Tgt, ConflictOverwrite, 1, 0, "diff_2", nil); err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, g.Manager, g.Finished); len(fe.Errors) > 0 || fe.Skipped != 1 {
		t.Fatalf("overwrite run: errors=%v skipped=%d", fe.Errors, fe.Skipped)
	}
	assertFile(t, filepath.Join(g.Tgt, "keep.txt"), "edited target keep.txt")
	assertFile(t, filepath.Join(g.Src, "keep.txt"), "new keep.txt") // taşınmadı, kaynak duruyor
	assertFile(t, filepath.Join(g.Tgt, "write.txt"), "new write.txt")
	assertMissing(t, filepath.Join(g.Src, "write.txt"))
}

func TestDiffMoveKeepsFolderWithSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	f := newDiffJobFixture(t)
	d := filepath.Join(f.Src, "D")
	writeTestFile(t, filepath.Join(d, "a.txt"), "a")
	link := filepath.Join(d, "link")
	if err := os.Symlink(filepath.Join(f.Base, "somewhere"), link); err != nil {
		t.Fatal(err)
	}
	details := []QueueItemDetail{{Path: d, Name: "D", IsDir: true, Snapshot: dirSnap(t, d)}}

	if _, err := f.Manager.StartTransferDetailed(context.Background(), OpMove, "local", details, "local", f.Tgt, ConflictSmartSkip, 1, 0, "diff_1", []string{d}); err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) > 0 || fe.Skipped != 0 {
		t.Fatalf("errors=%v skipped=%d", fe.Errors, fe.Skipped)
	}
	assertFile(t, filepath.Join(f.Tgt, "D", "a.txt"), "a")
	assertMissing(t, filepath.Join(d, "a.txt"))
	assertExists(t, d)
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink must stay in place: %v", err)
	}
	assertMissing(t, filepath.Join(f.Tgt, "D", "link"))
}

func TestCleanupDirAllowed(t *testing.T) {
	src := filepath.Join("/r", "src")
	items := []QueueItemDetail{
		{Path: filepath.Join(src, "E", "x"), RelTarget: "E"},
		{Path: filepath.Join(src, "a", "b", "c.txt"), RelTarget: "a/b"},
		{Path: filepath.Join(src, "top.txt")},
		{Path: filepath.Join(src, "F"), IsDir: true},
	}
	cases := []struct {
		dir  string
		want bool
	}{
		{filepath.Join(src, "E"), true},
		{filepath.Join(src, "a", "b"), true},
		{filepath.Join(src, "a"), true},
		{src, false},                             // karşılaştırma kökü
		{filepath.Join("/r"), false},             // kökün üstü
		{filepath.Join(src, "other"), false},     // işin hiçbir öğesini içermiyor
		{filepath.Join(src, "E", "deep"), false}, // öğenin üstü değil
		{filepath.Join("/elsewhere"), false},
		{filepath.Join(src, "F"), true},        // klasör öğesinin kendisi
		{filepath.Join(src, "F", "sub"), true}, // klasör öğesinin alt ağacı
		{filepath.Join(src, "top.txt"), false}, // dosya öğesi asla
	}
	for _, c := range cases {
		if got := cleanupDirAllowed(SourceLocal, items, c.dir); got != c.want {
			t.Errorf("cleanupDirAllowed(%s) = %v, want %v", c.dir, got, c.want)
		}
	}
	gd := []QueueItemDetail{{Path: "/Yedek/E/x", RelTarget: "E"}}
	if !cleanupDirAllowed(SourceGDrive, gd, "/Yedek/E") || cleanupDirAllowed(SourceGDrive, gd, "/Yedek") || cleanupDirAllowed(SourceGDrive, gd, "/") {
		t.Fatal("drive cleanup rules")
	}
}

func TestDeleteSourceIfMoveVerifiesSnapshot(t *testing.T) {
	// Kopyalama sürerken kaynak değişti: silmeden hemen önceki doğrulama
	// kaynağı korur (hedefte doğrulanmış kopya var: targetHolds).
	e := NewTransferEngine(nil, nil)
	src := NewLocalFileSource()
	p := filepath.Join(t.TempDir(), "a.txt")
	writeTestFile(t, p, "before")
	snap := fileSnap(t, p)
	writeTestFile(t, p, "after the copy started")
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	mt := fi.ModTime()
	task := TransferTask{SourceFs: src, SourcePath: p, SourceName: "a.txt", Size: fi.Size(), ModTime: &mt, Op: OpMove, Snapshot: snap}

	err = e.deleteSourceIfMove(context.Background(), task, "test")
	skip := asDiffSkip(err)
	if skip == nil || skip.reason != VerifyReasonChanged || !skip.targetHolds {
		t.Fatalf("deleteSourceIfMove = %v, want changed skip with targetHolds", err)
	}
	assertFile(t, p, "after the copy started")
	if !e.isTainted(SourceLocal, filepath.Dir(p)) {
		t.Fatal("source folder must be tainted")
	}

	// Anlık görüntü eşleşiyorsa silinir.
	task.Snapshot = fileSnap(t, p)
	if err := e.deleteSourceIfMove(context.Background(), task, "test"); err != nil {
		t.Fatal(err)
	}
	assertMissing(t, p)
}

func TestDiffSnapshotsVerifiedOnResume(t *testing.T) {
	// Yeniden başlatma sonrası sürdürülen fark işi DiffID'sini kaybeder ama
	// öğelerinin anlık görüntüleriyle doğrulamaya devam eder (§12.5).
	f := newDiffJobFixture(t)
	dbPath := filepath.Join(f.Base, "resume.db")
	a := filepath.Join(f.Src, "a.txt")
	b := filepath.Join(f.Src, "b.txt")
	writeTestFile(t, a, "a")
	writeTestFile(t, b, "b")
	details := []QueueItemDetail{
		{Path: a, Name: "a.txt", Snapshot: fileSnap(t, a)},
		{Path: b, Name: "b.txt", Snapshot: fileSnap(t, b)},
	}

	m1, _ := newDetailedManager(t, dbPath)
	m1.transferEngine.isRunning.Store(true) // yalnızca kuyruğa girer
	if _, err := m1.StartTransferDetailed(context.Background(), OpMove, "local", details, "local", f.Tgt, ConflictSmartSkip, 1, 0, "diff_1", nil); err != nil {
		t.Fatal(err)
	}
	if err := m1.GetQueueDB().Close(); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, a, "a changed while the app was closed")

	m2, finished := newDetailedManager(t, dbPath)
	t.Cleanup(func() { _ = m2.GetQueueDB().Close() })
	if err := m2.ResumeUnfinishedJobs(context.Background()); err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, m2, finished)
	if len(fe.Errors) > 0 || fe.Skipped != 1 {
		t.Fatalf("errors=%v skipped=%d", fe.Errors, fe.Skipped)
	}
	assertFile(t, a, "a changed while the app was closed")
	assertMissing(t, filepath.Join(f.Tgt, "a.txt"))
	assertFile(t, filepath.Join(f.Tgt, "b.txt"), "b")
}

// --- Görev 6 düzeltme turu 1 ---

// captureLogs motorun log satırlarını toplar (iş başlamadan önce kurulur).
func captureLogs(m *Manager) func() []string {
	var mu sync.Mutex
	var lines []string
	m.transferEngine.Logger = func(level, msg string) {
		mu.Lock()
		lines = append(lines, level+" "+msg)
		mu.Unlock()
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), lines...)
	}
}

func TestDiffFolderMoveResumesAfterPartial(t *testing.T) {
	// 1. çalıştırma F'nin bir dosyasını taşıdıktan sonra durdu (kota vb.).
	// Sürdürülen iş, taşınanları kayıtlı boyutlarıyla geri sayarak klasörü
	// anlık görüntüyle karşılaştırır.
	t.Run("unchanged", func(t *testing.T) { resumePartialFolderMove(t, false) })
	// Sürdürmeden önce F'ye dosya eklendi: değişmiş, hiçbir şey silinmez.
	t.Run("file added before resume", func(t *testing.T) { resumePartialFolderMove(t, true) })
}

func resumePartialFolderMove(t *testing.T, addFile bool) {
	f := newDiffJobFixture(t)
	dbPath := filepath.Join(f.Base, "resume.db")
	F := filepath.Join(f.Src, "F")
	writeTestFile(t, filepath.Join(F, "x.txt"), "x")
	writeTestFile(t, filepath.Join(F, "sub", "y.txt"), "y")
	writeTestFile(t, filepath.Join(F, "z.txt"), "z")
	details := []QueueItemDetail{{Path: F, Name: "F", IsDir: true, Snapshot: dirSnap(t, F)}}

	m1, _ := newDetailedManager(t, dbPath)
	m1.transferEngine.isRunning.Store(true) // yalnızca kuyruğa girer
	jobID, err := m1.StartTransferDetailed(context.Background(), OpMove, "local", details, "local", f.Tgt, ConflictSmartSkip, 1, 0, "diff_1", nil)
	if err != nil {
		t.Fatal(err)
	}
	// İlk çalıştırmanın yaptığı: x.txt taşındı ve COMPLETED kaydedildi.
	writeTestFile(t, filepath.Join(f.Tgt, "F", "x.txt"), "x")
	if err := os.Remove(filepath.Join(F, "x.txt")); err != nil {
		t.Fatal(err)
	}
	if err := m1.GetQueueDB().RecordItem(jobID, filepath.Join(F, "x.txt"), filepath.Join(f.Tgt, "F"), 1, "COMPLETED", ""); err != nil {
		t.Fatal(err)
	}
	if err := m1.GetQueueDB().Close(); err != nil {
		t.Fatal(err)
	}
	added := filepath.Join(F, "sub", "added.txt")
	if addFile {
		writeTestFile(t, added, "added while paused")
	}

	m2, finished := newDetailedManager(t, dbPath)
	t.Cleanup(func() { _ = m2.GetQueueDB().Close() })
	if err := m2.ResumeUnfinishedJobs(context.Background()); err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, m2, finished)
	if len(fe.Errors) > 0 {
		t.Fatalf("errors=%v", fe.Errors)
	}
	assertFile(t, filepath.Join(f.Tgt, "F", "x.txt"), "x")
	items, _ := m2.GetFailedItems("")

	if addFile {
		if fe.Skipped != 1 || len(items) != 1 || items[0].SrcPath != F || items[0].Status != QueueItemStatusSkipped || items[0].ErrorMsg != VerifyReasonChanged {
			t.Fatalf("skipped=%d items=%+v, want F SKIPPED changed", fe.Skipped, items)
		}
		assertFile(t, filepath.Join(F, "sub", "y.txt"), "y")
		assertFile(t, filepath.Join(F, "z.txt"), "z")
		assertFile(t, added, "added while paused")
		assertMissing(t, filepath.Join(f.Tgt, "F", "z.txt"))
		return
	}
	if fe.Skipped != 0 || len(items) != 0 {
		t.Fatalf("skipped=%d items=%+v, want none", fe.Skipped, items)
	}
	assertFile(t, filepath.Join(f.Tgt, "F", "sub", "y.txt"), "y")
	assertFile(t, filepath.Join(f.Tgt, "F", "z.txt"), "z")
	assertMissing(t, F)
}

func TestCompletedFolderCompare(t *testing.T) {
	F := filepath.Join("/s", "F")
	done := map[string]struct{}{
		filepath.Join(F, "x.txt"):        {},
		filepath.Join(F, "sub", "y.txt"): {},
		filepath.Join("/s", "other.txt"): {},
	}
	sizes := map[string]int64{filepath.Join(F, "x.txt"): 3, filepath.Join(F, "sub", "y.txt"): 4}
	cmp, any := completedFolderCompare(SourceLocal, F, done, sizes)
	if !any || cmp.relaxed || len(cmp.moved) != 2 || cmp.moved["x.txt"] != 3 || cmp.moved["sub/y.txt"] != 4 {
		t.Fatalf("cmp=%+v any=%v", cmp, any)
	}
	// Bir boyut bilinmiyor: gevşek karşılaştırma.
	delete(sizes, filepath.Join(F, "x.txt"))
	if cmp, _ := completedFolderCompare(SourceLocal, F, done, sizes); !cmp.relaxed {
		t.Fatalf("unknown size must relax: %+v", cmp)
	}
	if cmp, any := completedFolderCompare(SourceLocal, filepath.Join("/s", "G"), done, nil); any || cmp.relaxed || cmp.moved != nil {
		t.Fatalf("nothing completed inside G: %+v %v", cmp, any)
	}
}

func TestDiffFolderMoveIgnoresFilesAddedAfterVerify(t *testing.T) {
	// Doğrulamadan sonra, çocuklar kuyruğa girmeden önce eklenen dosya hiç
	// karşılaştırılmadı: taşınmaz, klasörü korur (anti-hedef 3, 5).
	f := newDiffJobFixture(t)
	F := filepath.Join(f.Src, "F")
	writeTestFile(t, filepath.Join(F, "x.txt"), "x")
	writeTestFile(t, filepath.Join(F, "sub", "y.txt"), "y")
	details := []QueueItemDetail{{Path: F, Name: "F", IsDir: true, Snapshot: dirSnap(t, F)}}
	late := filepath.Join(F, "sub", "late.txt")
	hook := func(folder string) {
		if folder == F {
			writeTestFile(t, late, "late")
		}
	}
	testHookAfterFolderVerify.Store(&hook)
	t.Cleanup(func() { testHookAfterFolderVerify.Store(nil) })

	jobID, err := f.Manager.StartTransferDetailed(context.Background(), OpMove, "local", details, "local", f.Tgt, ConflictSmartSkip, 2, 0, "diff_1", nil)
	if err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 || fe.Skipped != 0 {
		t.Fatalf("errors=%v skipped=%d", fe.Errors, fe.Skipped)
	}
	assertFile(t, filepath.Join(f.Tgt, "F", "x.txt"), "x")
	assertFile(t, filepath.Join(f.Tgt, "F", "sub", "y.txt"), "y")
	assertFile(t, late, "late")
	assertMissing(t, filepath.Join(f.Tgt, "F", "sub", "late.txt"))
	assertExists(t, filepath.Join(F, "sub"))
	assertMissing(t, filepath.Join(F, "x.txt"))
	if items := itemsByPath(t, f.Manager, jobID); len(items) != 0 {
		t.Fatalf("no failed/skipped items expected: %+v", items)
	}
}

func TestDiffFolderMoveFromScanKeepsEmptyFoldersAndNames(t *testing.T) {
	// Taramadan kurulan işler yeni listelemeyle aynı sonucu verir: boş alt
	// klasör hedefte oluşturulur, özgün adlar korunur.
	f := newDiffJobFixture(t)
	F := filepath.Join(f.Src, "F")
	writeTestFile(t, filepath.Join(F, "Büyük Ad.txt"), "b")
	if err := os.MkdirAll(filepath.Join(F, "empty", "deeper"), 0o755); err != nil {
		t.Fatal(err)
	}
	details := []QueueItemDetail{{Path: F, Name: "F", IsDir: true, RelTarget: "r", Snapshot: dirSnap(t, F)}}
	if _, err := f.Manager.StartTransferDetailed(context.Background(), OpMove, "local", details, "local", f.Tgt, ConflictSmartSkip, 2, 0, "diff_1", nil); err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) > 0 || fe.Skipped != 0 {
		t.Fatalf("errors=%v skipped=%d", fe.Errors, fe.Skipped)
	}
	assertFile(t, filepath.Join(f.Tgt, "r", "F", "Büyük Ad.txt"), "b")
	if fi, err := os.Stat(filepath.Join(f.Tgt, "r", "F", "empty", "deeper")); err != nil || !fi.IsDir() {
		t.Fatalf("empty folder must be mirrored: %v", err)
	}
	assertMissing(t, F)
}

func TestDiffRetryKeepsExactName(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		t.Skip("needs a case-sensitive file system")
	}
	if os.Geteuid() == 0 {
		t.Skip("needs a non-root user (read-only target folder)")
	}
	// Yeniden denenen "A.txt" bulunamazsa "a.txt" onun yerine geçmez;
	// yeniden denemenin yeniden denemesi de tam adı ve anlık görüntüyü korur.
	// (Kopyalama: aynı dosya sisteminde taşıma yeniden adlandırmaya döner.
	// Hedef klasör salt okunur olduğu sürece her deneme başarısız olur.)
	f := newDiffJobFixture(t)
	A := filepath.Join(f.Src, "A.txt")
	writeTestFile(t, A, "A")
	details := []QueueItemDetail{{Path: A, Name: "A.txt", Snapshot: fileSnap(t, A)}}
	if err := os.Chmod(f.Tgt, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(f.Tgt, 0o755) })

	jobID, err := f.Manager.StartTransferDetailed(context.Background(), OpCopy, "local", details, "local", f.Tgt, ConflictSmartSkip, 1, 0, "diff_1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) == 0 {
		t.Fatal("first run must fail")
	}
	if err := f.Manager.RetryFailedItems(jobID); err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) == 0 {
		t.Fatalf("first retry must fail too: %+v", fe)
	}
	var retryID, itemsJSON string
	if err := f.Manager.GetQueueDB().db.QueryRow(`SELECT id, items_json FROM queue_jobs WHERE id != ? ORDER BY created_at DESC LIMIT 1`, jobID).Scan(&retryID, &itemsJSON); err != nil {
		t.Fatal(err)
	}
	if stored, _ := ParseQueueItemsJSON(itemsJSON); len(stored) != 1 || !stored[0].ExactName || stored[0].Snapshot == nil {
		t.Fatalf("retry items = %+v, want exact name and the stored snapshot", stored)
	}

	if err := os.Chmod(f.Tgt, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(A); err != nil {
		t.Fatal(err)
	}
	lower := filepath.Join(f.Src, "a.txt")
	writeTestFile(t, lower, "a different file")
	if err := f.Manager.RetryFailedItems(retryID); err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) > 0 || fe.Skipped != 1 {
		t.Fatalf("second retry errors=%v skipped=%d", fe.Errors, fe.Skipped)
	}
	assertFile(t, lower, "a different file")
	assertMissing(t, filepath.Join(f.Tgt, "a.txt"))
	assertMissing(t, filepath.Join(f.Tgt, "A.txt"))
}

func TestDiffSkippedFolderRecordsFolderTarget(t *testing.T) {
	// Atlanan klasör kaydının tgt_dir'i her nedende klasörün kendi hedefidir.
	f := newDiffJobFixture(t)
	gone := filepath.Join(f.Src, "Gone")
	changed := filepath.Join(f.Src, "Changed")
	writeTestFile(t, filepath.Join(gone, "g.txt"), "g")
	writeTestFile(t, filepath.Join(changed, "c.txt"), "c")
	details := []QueueItemDetail{
		{Path: gone, Name: "Gone", IsDir: true, RelTarget: "r", Snapshot: dirSnap(t, gone)},
		{Path: changed, Name: "Changed", IsDir: true, RelTarget: "r", Snapshot: dirSnap(t, changed)},
	}
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(changed, "new.txt"), "n")

	jobID, err := f.Manager.StartTransferDetailed(context.Background(), OpMove, "local", details, "local", f.Tgt, ConflictSmartSkip, 1, 0, "diff_1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); fe.Skipped != 2 {
		t.Fatalf("skipped = %d", fe.Skipped)
	}
	items := itemsByPath(t, f.Manager, jobID)
	assertSkipped(t, items, gone, VerifyReasonNotFound)
	assertSkipped(t, items, changed, VerifyReasonChanged)
	if got, want := items[gone].TgtDir, filepath.Join(f.Tgt, "r", "Gone"); got != want {
		t.Fatalf("not_found tgt_dir = %s, want %s", got, want)
	}
	if got, want := items[changed].TgtDir, filepath.Join(f.Tgt, "r", "Changed"); got != want {
		t.Fatalf("changed tgt_dir = %s, want %s", got, want)
	}
}

func TestDiffCleanupKeptFolderLogsInfo(t *testing.T) {
	f := newDiffJobFixture(t)
	logs := captureLogs(f.Manager)
	dDir := filepath.Join(f.Src, "D")
	da := filepath.Join(dDir, "a")
	writeTestFile(t, da, "a")
	writeTestFile(t, filepath.Join(dDir, "same"), "same")
	details := []QueueItemDetail{{Path: da, Name: "a", RelTarget: "D", Snapshot: fileSnap(t, da)}}
	if _, err := f.Manager.StartTransferDetailed(context.Background(), OpMove, "local", details, "local", f.Tgt, ConflictSmartSkip, 1, 0, "diff_1", []string{dDir}); err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) > 0 {
		t.Fatalf("errors: %v", fe.Errors)
	}
	assertExists(t, dDir)
	quoted := "'" + dDir + "'"
	info := false
	for _, l := range logs() {
		if strings.Contains(l, quoted) {
			if strings.HasPrefix(l, "WARNING") || strings.HasPrefix(l, "ERROR") {
				t.Fatalf("a kept non-empty cleanup folder is not a warning: %s", l)
			}
			if strings.HasPrefix(l, "INFO") {
				info = true
			}
		}
	}
	if !info {
		t.Fatalf("expected an INFO line for %s; logs: %v", dDir, logs())
	}
}

// The writer and the readers of the tainted set must build the same key for
// every source kind; Dropbox folders used to be read back in local path form
// (`\docs\a` on Windows), so their protection was never seen.
func TestTaintedFolderIsFoundInEveryPathForm(t *testing.T) {
	for _, tc := range []struct {
		kind         FileSourceKind
		mark, parent string
		read, other  string
	}{
		{SourceDropbox, "/Docs/A", "/Docs", "Docs/A/", "/Docs/B"},
		{SourceGDrive, "/Docs/A", "/Docs", "Docs/A/", "/Docs/B"},
		{SourceSFTP, "/docs/a", "/docs", "/docs/a/", "/docs/b"},
		{SourceLocal, filepath.Join(t.TempDir(), "a"), "", "", ""},
	} {
		e := NewTransferEngine(nil, nil)
		e.taintDirAndAncestors(tc.kind, tc.mark)
		if tc.kind == SourceLocal {
			tc.parent, tc.read, tc.other = filepath.Dir(tc.mark), tc.mark+string(filepath.Separator), tc.mark+"b"
		}
		for _, p := range []string{tc.mark, tc.parent, tc.read} {
			if !e.isTainted(tc.kind, p) {
				t.Errorf("%s: %q must be protected after marking %q", tc.kind, p, tc.mark)
			}
		}
		if e.isTainted(tc.kind, tc.other) {
			t.Errorf("%s: %q was never marked", tc.kind, tc.other)
		}
	}
}
