package ncommander

// Görev 5: kuyruk işleri öğe başına göreli hedef (RelTarget) ve anlık
// görüntü (Snapshot / TargetSnapshot) taşır. RelTarget boş olan eski işler
// birebir eskisi gibi davranır.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestItemTargetDir(t *testing.T) {
	cases := []struct {
		name string
		kind FileSourceKind
		base string
		rel  string
		want string
	}{
		{"local nested", SourceLocal, "/t", "a/b", filepath.Join("/t", "a", "b")},
		{"local empty rel", SourceLocal, "/t", "", "/t"},
		{"gdrive root", SourceGDrive, "/", "a", "/a"},
		{"gdrive empty rel", SourceGDrive, "/Yedek", "", "/Yedek"},
		{"ftp nested", SourceFTP, "/pub", "x/y", "/pub/x/y"},
		// Savunma: ".." hiçbir zaman hedef kökün dışına çıkmaz.
		{"local dotdot stays inside", SourceLocal, "/t", "../x", filepath.Join("/t", "x")},
		{"gdrive dotdot stays inside", SourceGDrive, "/t", "a/../../b", "/t/a/b"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := itemTargetDir(c.kind, c.base, c.rel); got != c.want {
				t.Fatalf("itemTargetDir(%s, %q, %q) = %q, want %q", c.kind, c.base, c.rel, got, c.want)
			}
		})
	}
}

func TestQueueItemDetailJSONBackCompat(t *testing.T) {
	// Eski kayıt: yeni alanlar boş okunur.
	details, paths := ParseQueueItemsJSON(`[{"path":"/x","name":"x","is_dir":false}]`)
	if len(details) != 1 || len(paths) != 1 || paths[0] != "/x" {
		t.Fatalf("legacy parse = %+v / %v", details, paths)
	}
	if d := details[0]; d.RelTarget != "" || d.Snapshot != nil || d.TargetSnapshot != nil {
		t.Fatalf("legacy record got new fields: %+v", d)
	}

	// Yeni alanlar boşken eski biçim birebir korunur (omitempty).
	b, err := json.Marshal([]QueueItemDetail{{Path: "/x", Name: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `[{"path":"/x","name":"x","is_dir":false}]` {
		t.Fatalf("legacy-shaped detail marshals to %s", b)
	}

	// Yeni alanlarla gidiş-dönüş eşit.
	in := []QueueItemDetail{
		{
			Path: "/src/a/b/c.txt", Name: "c.txt", RelTarget: "a/b",
			Snapshot:       &ItemSnapshot{Size: 12, MtimeUnixNano: 1734220800123456789, Md5: "abc"},
			TargetSnapshot: &ItemSnapshot{Size: 10, MtimeUnixNano: 1734220000000000000, Md5: "def"},
		},
		{
			Path: "/src/d", Name: "d", IsDir: true,
			Snapshot: &ItemSnapshot{IsDir: true, SubtreeFiles: 3, SubtreeDirs: 1, SubtreeBytes: 99},
		},
	}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"rel_target"`, `"snapshot"`, `"target_snapshot"`, `"mtime_unix_nano"`, `"subtree_files"`, `"subtree_dirs"`, `"subtree_bytes"`, `"md5"`, `"is_dir"`, `"size"`} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("json %s lacks snake_case key %s", raw, key)
		}
	}
	out, _ := ParseQueueItemsJSON(string(raw))
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("round trip mismatch:\n in=%+v\nout=%+v", in, out)
	}
}

// detailedFixture: src ağacı ve boş hedef, kuyruk veritabanlı bir Manager.
type detailedFixture struct {
	Base, Src, Tgt string
	Manager        *Manager
	Finished       chan TransferFinishEvent
}

func newDetailedManager(t *testing.T, dbPath string) (*Manager, chan TransferFinishEvent) {
	t.Helper()
	finished := make(chan TransferFinishEvent, 4)
	m := NewManager(nil, nil, func(event string, data interface{}) {
		if event == "nc:finished" {
			if fe, ok := data.(TransferFinishEvent); ok {
				select {
				case finished <- fe:
				default:
				}
			}
		}
	})
	if err := m.InitQueueDB(dbPath); err != nil {
		t.Fatal(err)
	}
	return m, finished
}

func newDetailedFixture(t *testing.T) detailedFixture {
	t.Helper()
	base := t.TempDir()
	src := filepath.Join(base, "src")
	tgt := filepath.Join(base, "t")
	files := map[string]string{
		"a/b/c.txt":     "c-content",
		"d.txt":         "d-content",
		"a/dir/e.txt":   "e-content",
		"a/dir/f/g.txt": "g-content",
	}
	for rel, content := range files {
		p := filepath.Join(src, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(tgt, 0o755); err != nil {
		t.Fatal(err)
	}
	m, finished := newDetailedManager(t, filepath.Join(base, "queue.db"))
	t.Cleanup(func() { _ = m.GetQueueDB().Close() })
	return detailedFixture{Base: base, Src: src, Tgt: tgt, Manager: m, Finished: finished}
}

func (f detailedFixture) details() []QueueItemDetail {
	return []QueueItemDetail{
		{Path: filepath.Join(f.Src, "a", "b", "c.txt"), Name: "c.txt", RelTarget: "a/b"},
		{Path: filepath.Join(f.Src, "d.txt"), Name: "d.txt"},
		{Path: filepath.Join(f.Src, "a", "dir"), Name: "dir", IsDir: true, RelTarget: "a"},
	}
}

func waitFinished(t *testing.T, m *Manager, ch chan TransferFinishEvent) TransferFinishEvent {
	t.Helper()
	select {
	case fe := <-ch:
		return fe
	case <-time.After(15 * time.Second):
		m.transferEngine.CancelAllJobs()
		t.Fatal("job did not finish")
	}
	return TransferFinishEvent{}
}

func assertFile(t *testing.T, p, want string) {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("expected %s: %v", p, err)
	}
	if string(b) != want {
		t.Fatalf("%s = %q, want %q", p, b, want)
	}
}

func assertMissing(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); !os.IsNotExist(err) {
		t.Fatalf("%s must not exist (err=%v)", p, err)
	}
}

func TestDetailedCopyPreservesStructure(t *testing.T) {
	f := newDetailedFixture(t)
	jobID, err := f.Manager.StartTransferDetailed(context.Background(), OpCopy, "local", f.details(), "local", f.Tgt, ConflictSmartSkip, 0, 0, "diff_1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if jobID == "" {
		t.Fatal("empty job id")
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 {
		t.Fatalf("errors: %v", fe.Errors)
	}

	assertFile(t, filepath.Join(f.Tgt, "a", "b", "c.txt"), "c-content")
	assertFile(t, filepath.Join(f.Tgt, "d.txt"), "d-content")
	assertFile(t, filepath.Join(f.Tgt, "a", "dir", "e.txt"), "e-content")
	assertFile(t, filepath.Join(f.Tgt, "a", "dir", "f", "g.txt"), "g-content")
	assertMissing(t, filepath.Join(f.Tgt, "c.txt"))
	assertMissing(t, filepath.Join(f.Tgt, "dir"))
	// Kopyalama kaynağa dokunmaz.
	assertFile(t, filepath.Join(f.Src, "a", "b", "c.txt"), "c-content")

	// İş kaydı, aynı kimlikle ve RelTarget'ı ItemsJSON içinde saklar.
	rec, err := f.Manager.GetQueueDB().GetJob(jobID)
	if err != nil || rec == nil {
		t.Fatalf("job record %s: %v", jobID, err)
	}
	stored, _ := ParseQueueItemsJSON(rec.ItemsJSON)
	if len(stored) != 3 || stored[0].RelTarget != "a/b" || stored[1].RelTarget != "" || stored[2].RelTarget != "a" {
		t.Fatalf("stored details = %+v", stored)
	}
}

func TestDetailedMovePreservesStructure(t *testing.T) {
	f := newDetailedFixture(t)
	details := []QueueItemDetail{
		{Path: filepath.Join(f.Src, "a", "b", "c.txt"), Name: "c.txt", RelTarget: "a/b"},
	}
	if _, err := f.Manager.StartTransferDetailed(context.Background(), OpMove, "local", details, "local", f.Tgt, ConflictSmartSkip, 0, 0, "", nil); err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 {
		t.Fatalf("errors: %v", fe.Errors)
	}
	assertFile(t, filepath.Join(f.Tgt, "a", "b", "c.txt"), "c-content")
	assertMissing(t, filepath.Join(f.Src, "a", "b", "c.txt"))
	assertMissing(t, filepath.Join(f.Tgt, "c.txt"))
	// Taşınmayan kardeşler yerinde.
	assertFile(t, filepath.Join(f.Src, "d.txt"), "d-content")
}

func TestDetailedRejectsEscapingRelTarget(t *testing.T) {
	f := newDetailedFixture(t)
	for _, rel := range []string{"../x", "a/../../x", "/abs", "a//b", "a/"} {
		details := []QueueItemDetail{{Path: filepath.Join(f.Src, "d.txt"), Name: "d.txt", RelTarget: rel}}
		if _, err := f.Manager.StartTransferDetailed(context.Background(), OpCopy, "local", details, "local", f.Tgt, ConflictSmartSkip, 0, 0, "", nil); err == nil {
			t.Fatalf("RelTarget %q accepted", rel)
		}
	}
	if _, err := f.Manager.StartTransferDetailed(context.Background(), OpCopy, "local", nil, "local", f.Tgt, ConflictSmartSkip, 0, 0, "", nil); err == nil {
		t.Fatal("empty detail list accepted")
	}
}

// Her iki tarama yolu da öğe başına hedefi kullanır (önceden hazırlanan yol).
func TestDetailedScanAndPrepareTasks(t *testing.T) {
	f := newDetailedFixture(t)
	eng := f.Manager.transferEngine
	local := NewLocalFileSource()
	tasks, folders, _, err := eng.scanAndPrepareTasksDetailed(context.Background(), OpCopy, local, f.details(), local, f.Tgt)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, tk := range tasks {
		got[tk.SourcePath] = tk.TargetDir
	}
	want := map[string]string{
		filepath.Join(f.Src, "a", "b", "c.txt"):        filepath.Join(f.Tgt, "a", "b"),
		filepath.Join(f.Src, "d.txt"):                  f.Tgt,
		filepath.Join(f.Src, "a", "dir", "e.txt"):      filepath.Join(f.Tgt, "a", "dir"),
		filepath.Join(f.Src, "a", "dir", "f", "g.txt"): filepath.Join(f.Tgt, "a", "dir", "f"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("task targets:\n got=%v\nwant=%v", got, want)
	}
	if len(folders) == 0 || folders[0] != filepath.Join(f.Src, "a", "dir") {
		t.Fatalf("source folders = %v", folders)
	}

	// Akışlı yol da aynı hedefleri üretir.
	ch := make(chan TransferTask, 16)
	var srcFolders []string
	var mu sync.Mutex
	if err := eng.streamScanAndEnqueue(context.Background(), "j", OpCopy, local, f.details(), local, f.Tgt, ch, &srcFolders, &mu); err != nil {
		t.Fatal(err)
	}
	close(ch)
	streamed := map[string]string{}
	for tk := range ch {
		streamed[tk.SourcePath] = tk.TargetDir
	}
	if !reflect.DeepEqual(streamed, want) {
		t.Fatalf("streamed targets:\n got=%v\nwant=%v", streamed, want)
	}
}

// Aynı dosya sistemi iç içe koruması öğe başına hedef klasörü kullanır:
// src/a/dir → <base>/src/a/dir/dir kendi içine kopyalama olur.
func TestDetailedNestingGuardUsesItemTargetDir(t *testing.T) {
	f := newDetailedFixture(t)
	eng := f.Manager.transferEngine
	local := NewLocalFileSource()
	details := []QueueItemDetail{{Path: filepath.Join(f.Src, "a", "dir"), Name: "dir", IsDir: true, RelTarget: "src/a/dir"}}
	if _, _, _, err := eng.scanAndPrepareTasksDetailed(context.Background(), OpCopy, local, details, local, f.Base); err == nil {
		t.Fatal("scanAndPrepareTasksDetailed: nested target accepted")
	}
	ch := make(chan TransferTask, 16)
	var srcFolders []string
	var mu sync.Mutex
	if err := eng.streamScanAndEnqueue(context.Background(), "j", OpCopy, local, details, local, f.Base, ch, &srcFolders, &mu); err == nil {
		t.Fatal("streamScanAndEnqueue: nested target accepted")
	}
}

// İş yarıda kalıp (uygulama kapandı) ResumeUnfinishedJobs ile sürdürülünce
// kalan dosya yine t/a/b/ altına iner.
func TestDetailedJobResumeKeepsRelTarget(t *testing.T) {
	f := newDetailedFixture(t)
	dbPath := filepath.Join(f.Base, "resume.db")

	// 1. Oturum: başka bir iş çalışırken eklenen iş yalnızca kuyruğa
	// (ve kalıcı kayda) girer; uygulama kapanır.
	m1, _ := newDetailedManager(t, dbPath)
	m1.transferEngine.isRunning.Store(true)
	jobID, err := m1.StartTransferDetailed(context.Background(), OpCopy, "local", f.details()[:2], "local", f.Tgt, ConflictSmartSkip, 0, 0, "diff_1", []string{filepath.Join(f.Src, "a")})
	if err != nil {
		t.Fatal(err)
	}
	// d.txt ilk oturumda aktarılmıştı.
	if err := os.WriteFile(filepath.Join(f.Tgt, "d.txt"), []byte("d-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m1.GetQueueDB().RecordItem(jobID, filepath.Join(f.Src, "d.txt"), f.Tgt, 9, "COMPLETED", ""); err != nil {
		t.Fatal(err)
	}
	if err := m1.GetQueueDB().Close(); err != nil {
		t.Fatal(err)
	}

	// 2. Oturum: yarım iş sürdürülür.
	m2, finished := newDetailedManager(t, dbPath)
	t.Cleanup(func() { _ = m2.GetQueueDB().Close() })
	if err := m2.ResumeUnfinishedJobs(context.Background()); err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, m2, finished)
	if len(fe.Errors) > 0 {
		t.Fatalf("errors: %v", fe.Errors)
	}
	assertFile(t, filepath.Join(f.Tgt, "a", "b", "c.txt"), "c-content")
	assertMissing(t, filepath.Join(f.Tgt, "c.txt"))
	assertFile(t, filepath.Join(f.Tgt, "d.txt"), "d-content")
}

// Göreli hedefli bir işte bir kez başarısız olan dosyalar RetryFailedItems ile
// yine kendi klasörlerine iner: doğrudan öğe (c.txt, RelTarget "a/b") ve
// klasör öğesinin içindeki dosya (a/dir/f/g.txt).
func TestDetailedRetryKeepsRelTarget(t *testing.T) {
	f := newDetailedFixture(t)
	cs := NewCountingSource(NewLocalFileSource())
	f.Manager.remoteSources["counting"] = cs.AsFileSource()
	var failing atomic.Bool
	failing.Store(true)
	cs.SetFailFunc(func(m CountingMethod, p string) error {
		if m != CallUpload || !failing.Load() {
			return nil
		}
		if b := filepath.Base(p); b == "c.txt" || b == "g.txt" {
			return errors.New("injected upload failure")
		}
		return nil
	})

	details := f.details()
	// The real compare-time snapshot: a copy re-verifies its source (§12.3).
	fi, err := os.Stat(details[0].Path)
	if err != nil || filepath.Base(details[0].Path) != "c.txt" {
		t.Fatalf("details[0] = %+v, stat err %v", details[0], err)
	}
	details[0].Snapshot = &ItemSnapshot{Size: fi.Size(), MtimeUnixNano: fi.ModTime().UnixNano()}
	jobID, err := f.Manager.StartTransferDetailed(context.Background(), OpCopy, "local", details, "counting", f.Tgt, ConflictSmartSkip, 2, 0, "diff_1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) == 0 {
		t.Fatal("first run must fail for c.txt and g.txt")
	}
	assertMissing(t, filepath.Join(f.Tgt, "a", "b", "c.txt"))
	assertMissing(t, filepath.Join(f.Tgt, "a", "dir", "f", "g.txt"))
	assertFile(t, filepath.Join(f.Tgt, "d.txt"), "d-content")

	failing.Store(false)
	if err := f.Manager.RetryFailedItems(jobID); err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) > 0 {
		t.Fatalf("retry errors: %v", fe.Errors)
	}
	assertFile(t, filepath.Join(f.Tgt, "a", "b", "c.txt"), "c-content")
	assertFile(t, filepath.Join(f.Tgt, "a", "dir", "f", "g.txt"), "g-content")
	assertMissing(t, filepath.Join(f.Tgt, "c.txt"))
	assertMissing(t, filepath.Join(f.Tgt, "g.txt"))

	// Yeniden deneme işi RelTarget'ı taşır; doğrudan öğe kayıtlı anlık
	// görüntüsünü korur (yeniden doğrulanır), klasör öğesinin çocuğu anlık
	// görüntüsüzdür; fark öğesi tam adla eşleşir (ExactName).
	var itemsJSON string
	if err := f.Manager.GetQueueDB().db.QueryRow(`SELECT items_json FROM queue_jobs WHERE id != ?`, jobID).Scan(&itemsJSON); err != nil {
		t.Fatal(err)
	}
	retry, _ := ParseQueueItemsJSON(itemsJSON)
	byName := map[string]QueueItemDetail{}
	for _, d := range retry {
		byName[d.Name] = d
	}
	if c := byName["c.txt"]; c.RelTarget != "a/b" || c.Snapshot == nil || *c.Snapshot != *details[0].Snapshot || c.TargetSnapshot != nil || !c.ExactName {
		t.Fatalf("retry detail c.txt = %+v", c)
	}
	if g := byName["g.txt"]; g.RelTarget != "a/dir/f" || g.Snapshot != nil || !g.ExactName {
		t.Fatalf("retry detail g.txt = %+v", g)
	}
}

func TestRetryItemDetailsFallbackToTgtDir(t *testing.T) {
	// Kayıtlı ayrıntılarda bulunmayan öğe: hedef, kayıtlı tgt_dir'den çıkarılır.
	tgt := filepath.Join("/t")
	got := retryItemDetails(SourceLocal, SourceLocal, tgt, []QueueItemDetail{{Path: "/src/other.txt", RelTarget: "x"}},
		[]QueueItemRecord{
			{SrcPath: "/elsewhere/z.txt", TgtDir: filepath.Join(tgt, "p", "q")},
			{SrcPath: "/elsewhere/z.txt", TgtDir: filepath.Join(tgt, "p", "q")},
			{SrcPath: "/outside/y.txt", TgtDir: "/not-under-target"},
		})
	if len(got) != 2 || got[0].RelTarget != "p/q" || got[0].Name != "z.txt" || got[1].RelTarget != "" {
		t.Fatalf("fallback details = %+v", got)
	}
}
