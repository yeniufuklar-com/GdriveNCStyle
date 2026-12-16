package ncommander

// Görev 7: kuyrukta silme iş türü (§12.2). Yerel öğeler işletim sistemi
// çöpüne, Drive öğeleri Drive çöpüne gider; diğer kaynaklarda kalıcıdır.
// Her öğe silinmeden hemen önce anlık görüntüsüyle yeniden doğrulanır
// (§12.3); korunan yollar hiçbir kaynağa çağrı yapılmadan reddedilir.

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
)

// deleteFixture: yalıtılmış ev klasörü (HOME, XDG_DATA_HOME), gio'suz PATH
// (yerel çöp yalnızca XDG_DATA_HOME altına yazar), kuyruk veritabanlı bir
// Manager; nc:finished olayları ve nc:start iş kimlikleri toplanır.
type deleteFixture struct {
	Base, Src string
	DBPath    string
	Manager   *Manager
	Finished  chan TransferFinishEvent
	Starts    chan string
}

func isolateTrash(t *testing.T) {
	t.Helper()
	isolateHome(t)
	// `gio trash` başka bir bağlama noktasının .Trash-UID klasörüne
	// yazabilir: bulunmasın, çöp XDG_DATA_HOME altında kalsın.
	t.Setenv("PATH", t.TempDir())
}

func newDeleteManager(t *testing.T, dbPath string) (*Manager, chan TransferFinishEvent, chan string) {
	t.Helper()
	finished := make(chan TransferFinishEvent, 8)
	starts := make(chan string, 8)
	m := NewManager(nil, nil, func(event string, data interface{}) {
		switch event {
		case "nc:finished":
			if fe, ok := data.(TransferFinishEvent); ok {
				select {
				case finished <- fe:
				default:
				}
			}
		case "nc:start":
			if ev, ok := data.(map[string]interface{}); ok {
				if id, ok := ev["job_id"].(string); ok {
					select {
					case starts <- id:
					default:
					}
				}
			}
		}
	})
	if err := m.InitQueueDB(dbPath); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.GetQueueDB().Close() })
	return m, finished, starts
}

func newDeleteFixture(t *testing.T) deleteFixture {
	t.Helper()
	isolateTrash(t)
	base := t.TempDir()
	src := filepath.Join(base, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(base, "queue.db")
	m, finished, starts := newDeleteManager(t, dbPath)
	return deleteFixture{Base: base, Src: src, DBPath: dbPath, Manager: m, Finished: finished, Starts: starts}
}

// trashedPath: freedesktop çöpünde (XDG_DATA_HOME/Trash/files) bir öğe.
func trashedPath(name string) string {
	return filepath.Join(os.Getenv("XDG_DATA_HOME"), "Trash", "files", name)
}

func setDeleteHook(t *testing.T, fn func(QueueItemDetail) error) {
	t.Helper()
	testHookBeforeDeleteItem.Store(&fn)
	t.Cleanup(func() { testHookBeforeDeleteItem.Store(nil) })
}

func TestDeleteJobTrashesLocal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("yerel çöp testi Geri Dönüşüm Kutusu'na yazardı")
	}
	f := newDeleteFixture(t)
	a := filepath.Join(f.Src, "a.txt")
	d := filepath.Join(f.Src, "D")
	writeTestFile(t, a, "a-content")
	writeTestFile(t, filepath.Join(d, "x.txt"), "x")
	writeTestFile(t, filepath.Join(d, "sub", "y.txt"), "yy")
	keep := filepath.Join(f.Src, "same.txt")
	writeTestFile(t, keep, "same on both sides")
	details := []QueueItemDetail{
		{Path: a, Name: "a.txt", Snapshot: fileSnap(t, a)},
		{Path: d, Name: "D", IsDir: true, Snapshot: dirSnap(t, d)},
	}

	jobID, err := f.Manager.StartDeleteJob(context.Background(), "local", details, "diff_1")
	if err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 || fe.Skipped != 0 || fe.Stopped {
		t.Fatalf("errors=%v skipped=%d stopped=%v", fe.Errors, fe.Skipped, fe.Stopped)
	}
	if fe.OpType != string(OpDelete) || fe.Processed != 2 || fe.Total != 2 {
		t.Fatalf("finish event = %+v, want delete 2/2", fe)
	}

	assertMissing(t, a)
	assertMissing(t, d)
	assertFile(t, keep, "same on both sides")
	if runtime.GOOS == "linux" {
		assertFile(t, trashedPath("a.txt"), "a-content")
		assertFile(t, filepath.Join(trashedPath("D"), "sub", "y.txt"), "yy")
	}

	done, err := f.Manager.GetQueueDB().GetCompletedItemPaths(jobID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := done[a]; !ok {
		t.Fatalf("a.txt not COMPLETED: %v", done)
	}
	if _, ok := done[d]; !ok {
		t.Fatalf("D not COMPLETED: %v", done)
	}
	assertJobStatus(t, f.Manager, jobID, JobStatusCompleted)
}

func TestDeleteJobSkipsChanged(t *testing.T) {
	f := newDeleteFixture(t)
	a := filepath.Join(f.Src, "a.txt")
	b := filepath.Join(f.Src, "b.txt")
	c := filepath.Join(f.Src, "c.txt")
	d := filepath.Join(f.Src, "D")
	writeTestFile(t, a, "a")
	writeTestFile(t, b, "b")
	writeTestFile(t, c, "c")
	writeTestFile(t, filepath.Join(d, "x.txt"), "x")
	details := []QueueItemDetail{
		{Path: a, Name: "a.txt", Snapshot: fileSnap(t, a)},
		{Path: b, Name: "b.txt", Snapshot: fileSnap(t, b)},
		{Path: c, Name: "c.txt", Snapshot: fileSnap(t, c)},
		{Path: d, Name: "D", IsDir: true, Snapshot: dirSnap(t, d)},
	}
	// Karşılaştırmadan sonra: a değişti, c silindi, D'ye dosya eklendi.
	writeTestFile(t, a, "a changed after the compare")
	if err := os.Remove(c); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(d, "new.txt"), "new")

	if runtime.GOOS == "windows" {
		// b gerçekten silinir: Geri Dönüşüm Kutusu yerine kayıt tutan sahte çöp.
		orig := systemTrashFunc
		systemTrashFunc = func(ctx context.Context, p string) error { return os.Remove(p) }
		t.Cleanup(func() { systemTrashFunc = orig })
	}

	jobID, err := f.Manager.StartDeleteJob(context.Background(), "local", details, "diff_1")
	if err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 {
		t.Fatalf("a skip is not an error: %v", fe.Errors)
	}
	if fe.Skipped != 3 {
		t.Fatalf("skipped = %d, want 3", fe.Skipped)
	}

	assertFile(t, a, "a changed after the compare")
	assertMissing(t, b)
	assertFile(t, filepath.Join(d, "x.txt"), "x")
	assertFile(t, filepath.Join(d, "new.txt"), "new")

	items := itemsByPath(t, f.Manager, jobID)
	assertSkipped(t, items, a, VerifyReasonChanged)
	assertSkipped(t, items, c, VerifyReasonNotFound)
	assertSkipped(t, items, d, VerifyReasonChanged)
	if _, ok := items[b]; ok {
		t.Fatalf("b.txt must not be failed/skipped: %+v", items[b])
	}
	assertJobStatus(t, f.Manager, jobID, JobStatusCompleted)
}

// deleteRecordingSource: hiçbir şeyi gerçekten silmeyen, her çağrıyı
// kaydeden sahte kaynak. Korunan yol testinde koruma atlanmış olsa bile
// gerçek sistem yollarına dokunulamaz.
type deleteRecordingSource struct {
	kind    FileSourceKind
	mu      sync.Mutex
	calls   []string
	entries map[string][]FileEntry // üst klasör → içerik
	stats   map[string]*FileEntry  // Stat yanıtı (varsa entries yerine)
	// statSeq: art arda Stat yanıtları (ilk çağrı ilk öğe; tükenince stats).
	statSeq map[string][]*FileEntry
}

func (s *deleteRecordingSource) record(c string) {
	s.mu.Lock()
	s.calls = append(s.calls, c)
	s.mu.Unlock()
}

func (s *deleteRecordingSource) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

func (s *deleteRecordingSource) Kind() FileSourceKind { return s.kind }
func (s *deleteRecordingSource) List(ctx context.Context, p string) ([]FileEntry, error) {
	s.record("list:" + p)
	if es, ok := s.entries[p]; ok {
		return es, nil
	}
	return nil, os.ErrNotExist
}
func (s *deleteRecordingSource) Download(context.Context, string, io.Writer, func(int64, int64)) error {
	return errors.New("not supported")
}
func (s *deleteRecordingSource) Upload(context.Context, io.Reader, string, int64, *time.Time, func(int64, int64)) error {
	return errors.New("not supported")
}
func (s *deleteRecordingSource) Delete(ctx context.Context, p string) error {
	s.record("delete:" + p)
	return nil
}
func (s *deleteRecordingSource) Trash(ctx context.Context, p string) error {
	s.record("trash:" + p)
	return nil
}
func (s *deleteRecordingSource) CreateDirectory(context.Context, string) error {
	return errors.New("not supported")
}
func (s *deleteRecordingSource) RemoveEmptyDirectory(context.Context, string) error {
	return errors.New("not supported")
}
func (s *deleteRecordingSource) Exists(ctx context.Context, p string) (bool, error) {
	s.record("exists:" + p)
	return false, nil
}
func (s *deleteRecordingSource) Stat(ctx context.Context, p string) (*FileEntry, error) {
	s.record("stat:" + p)
	s.mu.Lock()
	if seq := s.statSeq[p]; len(seq) > 0 {
		e := *seq[0]
		s.statSeq[p] = seq[1:]
		s.mu.Unlock()
		return &e, nil
	}
	s.mu.Unlock()
	if e, ok := s.stats[p]; ok {
		c := *e
		return &c, nil
	}
	for _, es := range s.entries {
		for i := range es {
			if es[i].FullPath == p {
				e := es[i]
				return &e, nil
			}
		}
	}
	return nil, os.ErrNotExist
}
func (s *deleteRecordingSource) Rename(context.Context, string, string) error {
	return errors.New("not supported")
}
func (s *deleteRecordingSource) GetContent(context.Context, string) (string, error) {
	return "", errors.New("not supported")
}
func (s *deleteRecordingSource) SaveContent(context.Context, string, string) error {
	return errors.New("not supported")
}
func (s *deleteRecordingSource) OpenDefault(context.Context, string) error {
	return errors.New("not supported")
}

func TestDeleteJobRefusesProtected(t *testing.T) {
	f := newDeleteFixture(t)
	home, _ := os.UserHomeDir()

	// Yerel: kök, sistem klasörleri, ev klasörü, göreli yol, kimlikli yol.
	okDir := filepath.Join(f.Base, "elsewhere")
	ok := filepath.Join(okDir, "ok.txt")
	local := &deleteRecordingSource{kind: SourceLocal, entries: map[string][]FileEntry{
		okDir: {{Name: "ok.txt", FullPath: ok, Size: 1}},
	}}
	protected := []string{"/", string(filepath.Separator), "/etc", "/usr/", home, "relative/x.txt", "id:abc"}
	if runtime.GOOS == "windows" {
		protected = append(protected, `C:\`, `C:\Windows`, `C:\Users`)
	}
	details := make([]QueueItemDetail, 0, len(protected)+1)
	for _, p := range protected {
		details = append(details, QueueItemDetail{Path: p, IsDir: true})
	}
	details = append(details, QueueItemDetail{Path: ok, Name: "ok.txt"})

	jobID, err := f.Manager.transferEngine.startDeleteJob(context.Background(), local, details, "")
	if err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) != len(protected) {
		t.Fatalf("errors = %v, want %d refusals", fe.Errors, len(protected))
	}
	wantCalls := []string{"list:" + okDir, "trash:" + ok}
	if got := local.Calls(); strings.Join(got, "|") != strings.Join(wantCalls, "|") {
		t.Fatalf("source calls = %v, want only %v (protected paths must never reach the source)", got, wantCalls)
	}
	items := itemsByPath(t, f.Manager, jobID)
	for _, p := range protected {
		if it, ok := items[p]; !ok || it.Status != "FAILED" {
			t.Fatalf("%q = %+v, want FAILED", p, it)
		}
	}
	assertJobStatus(t, f.Manager, jobID, "FAILED")

	// Drive: kök ve sanal klasörler.
	drive := &deleteRecordingSource{kind: SourceGDrive}
	driveProtected := []string{"/", "root", "id:root", "", " ", SharedWithMeVirtualPath, "id:" + SharedWithMeVirtualID, "/a/.."}
	details = details[:0]
	for _, p := range driveProtected {
		details = append(details, QueueItemDetail{Path: p, IsDir: true})
	}
	jobID, err = f.Manager.transferEngine.startDeleteJob(context.Background(), drive, details, "")
	if err != nil {
		t.Fatal(err)
	}
	fe = waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) != len(driveProtected) {
		t.Fatalf("drive errors = %v, want %d refusals", fe.Errors, len(driveProtected))
	}
	if got := drive.Calls(); len(got) != 0 {
		t.Fatalf("drive source calls = %v, want none", got)
	}

	// Diğer kaynaklar (FTP/SFTP/NCShare): kök ve sürücü kökü.
	ftp := &deleteRecordingSource{kind: SourceFTP}
	jobID, err = f.Manager.transferEngine.startDeleteJob(context.Background(), ftp, []QueueItemDetail{{Path: "/"}, {Path: "C:/"}, {Path: `D:\`}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if fe = waitFinished(t, f.Manager, f.Finished); len(fe.Errors) != 3 {
		t.Fatalf("ftp errors = %v", fe.Errors)
	}
	if got := ftp.Calls(); len(got) != 0 {
		t.Fatalf("ftp source calls = %v, want none", got)
	}
	_ = jobID
}

func TestDeleteJobResume(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("yerel çöp testi Geri Dönüşüm Kutusu'na yazardı")
	}
	f := newDeleteFixture(t)
	a := filepath.Join(f.Src, "a.txt")
	b := filepath.Join(f.Src, "b.txt")
	c := filepath.Join(f.Src, "c.txt")
	for _, p := range []string{a, b, c} {
		writeTestFile(t, p, filepath.Base(p))
	}
	details := []QueueItemDetail{
		{Path: a, Name: "a.txt", Snapshot: fileSnap(t, a)},
		{Path: b, Name: "b.txt", Snapshot: fileSnap(t, b)},
		{Path: c, Name: "c.txt", Snapshot: fileSnap(t, c)},
	}
	// İlk çalıştırma b'de duraklar (sürdürülebilir duraklama).
	var halted atomic.Bool
	setDeleteHook(t, func(it QueueItemDetail) error {
		if it.Path == b && halted.CompareAndSwap(false, true) {
			return gdrive.ErrStorageWouldFill
		}
		return nil
	})

	jobID, err := f.Manager.StartDeleteJob(context.Background(), "local", details, "diff_1")
	if err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if fe.HaltCode == "" || !fe.HaltPaused {
		t.Fatalf("first run not paused: %+v", fe)
	}
	assertMissing(t, a)
	assertFile(t, b, "b.txt")
	assertFile(t, c, "c.txt")
	assertJobStatus(t, f.Manager, jobID, JobStatusPausedQuota)

	// Tamamlanan öğenin yerinde yeni bir dosya: sürdürmede ona dokunulmamalı.
	writeTestFile(t, a, "a recreated after the first run")

	if err := f.Manager.ResumeQueueJob(context.Background(), jobID); err != nil {
		t.Fatal(err)
	}
	fe = waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 || fe.Skipped != 0 || fe.HaltCode != "" {
		t.Fatalf("resume errors=%v skipped=%d halt=%q", fe.Errors, fe.Skipped, fe.HaltCode)
	}
	assertFile(t, a, "a recreated after the first run")
	assertMissing(t, b)
	assertMissing(t, c)

	// Sürdürülen iş de bir silme işidir ve öğeleri yeniden doğrular.
	var resumedID string
	for len(f.Starts) > 0 {
		resumedID = <-f.Starts
	}
	rec, err := f.Manager.GetQueueDB().GetJob(resumedID)
	if err != nil || rec == nil {
		t.Fatalf("resumed job %q: %v", resumedID, err)
	}
	if rec.OpType != string(OpDelete) || rec.TgtKind != "" || rec.Status != JobStatusCompleted {
		t.Fatalf("resumed record = %s/%q/%s", rec.OpType, rec.TgtKind, rec.Status)
	}
}

func TestDeleteJobResumeReverifies(t *testing.T) {
	// Yeniden başlatma: DiffID bellekte kalmaz, anlık görüntüler doğrulanmaya
	// devam eder; değişen öğe silinmez.
	isolateTrash(t)
	base := t.TempDir()
	dbPath := filepath.Join(base, "queue.db")
	a := filepath.Join(base, "src", "a.txt")
	b := filepath.Join(base, "src", "b.txt")
	writeTestFile(t, a, "a")
	writeTestFile(t, b, "b")
	details := []QueueItemDetail{
		{Path: a, Name: "a.txt", Snapshot: fileSnap(t, a)},
		{Path: b, Name: "b.txt", Snapshot: fileSnap(t, b)},
	}
	if runtime.GOOS == "windows" {
		orig := systemTrashFunc
		systemTrashFunc = func(ctx context.Context, p string) error { return os.Remove(p) }
		t.Cleanup(func() { systemTrashFunc = orig })
	}

	m1, _, _ := newDeleteManager(t, dbPath)
	m1.transferEngine.isRunning.Store(true) // yalnızca kuyruğa girer
	if _, err := m1.StartDeleteJob(context.Background(), "local", details, "diff_1"); err != nil {
		t.Fatal(err)
	}
	if err := m1.GetQueueDB().Close(); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, a, "a changed while the app was closed")

	m2, finished, _ := newDeleteManager(t, dbPath)
	if err := m2.ResumeUnfinishedJobs(context.Background()); err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, m2, finished)
	if len(fe.Errors) > 0 || fe.Skipped != 1 || fe.OpType != string(OpDelete) {
		t.Fatalf("errors=%v skipped=%d op=%s", fe.Errors, fe.Skipped, fe.OpType)
	}
	assertFile(t, a, "a changed while the app was closed")
	assertMissing(t, b)
}

func TestDeleteJobPersistedOpType(t *testing.T) {
	f := newDeleteFixture(t)
	a := filepath.Join(f.Src, "a.txt")
	writeTestFile(t, a, "a")
	snap := fileSnap(t, a)
	f.Manager.transferEngine.isRunning.Store(true) // yalnızca kuyruğa girer
	jobID, err := f.Manager.StartDeleteJob(context.Background(), "local", []QueueItemDetail{{Path: a, Snapshot: snap, RelTarget: "x/y"}}, "diff_1")
	if err != nil {
		t.Fatal(err)
	}
	rec, err := f.Manager.GetQueueDB().GetJob(jobID)
	if err != nil || rec == nil {
		t.Fatalf("job record: %v", err)
	}
	if rec.OpType != "delete" {
		t.Fatalf("op_type = %q, want delete", rec.OpType)
	}
	if rec.TgtKind != "" || rec.TargetDir != "" || rec.SrcKind != "local" {
		t.Fatalf("record = src %q tgt %q dir %q", rec.SrcKind, rec.TgtKind, rec.TargetDir)
	}
	stored, _ := ParseQueueItemsJSON(rec.ItemsJSON)
	if len(stored) != 1 || stored[0].Path != a || stored[0].Name != "a.txt" || stored[0].Snapshot == nil || *stored[0].Snapshot != *snap {
		t.Fatalf("stored items = %+v", stored)
	}
	if stored[0].RelTarget != "" || stored[0].TargetSnapshot != nil {
		t.Fatalf("a delete item has no target: %+v", stored[0])
	}
	assertExists(t, a)

	// Geçersiz istekler.
	if _, err := f.Manager.StartDeleteJob(context.Background(), "local", nil, ""); err == nil {
		t.Fatal("empty delete job accepted")
	}
	if _, err := f.Manager.StartDeleteJob(context.Background(), "local", []QueueItemDetail{{Path: " "}}, ""); err == nil {
		t.Fatal("blank path accepted")
	}
	if _, err := f.Manager.StartDeleteJob(context.Background(), "nope:x", []QueueItemDetail{{Path: a}}, ""); err == nil {
		t.Fatal("unknown source accepted")
	}
}

func TestDeleteJobRetryStaysDelete(t *testing.T) {
	// Başarısız silme öğesinin yeniden denenmesi yine bir silme işidir
	// (kopyalama/taşıma değil), kayıtlı anlık görüntüyü korur (yeniden
	// doğrulanır), tam ad eşleşir.
	f := newDeleteFixture(t)
	a := filepath.Join(f.Src, "a.txt")
	writeTestFile(t, a, "a")
	snap := fileSnap(t, a)
	details := []QueueItemDetail{{Path: a, Name: "a.txt", Snapshot: snap}}
	if runtime.GOOS == "windows" {
		orig := systemTrashFunc
		systemTrashFunc = func(ctx context.Context, p string) error { return os.Remove(p) }
		t.Cleanup(func() { systemTrashFunc = orig })
	}
	var fail atomic.Bool
	fail.Store(true)
	setDeleteHook(t, func(QueueItemDetail) error {
		if fail.Load() {
			return errors.New("injected delete failure")
		}
		return nil
	})

	jobID, err := f.Manager.StartDeleteJob(context.Background(), "local", details, "diff_1")
	if err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) == 0 {
		t.Fatal("first run must fail")
	}
	assertExists(t, a)
	<-f.Starts

	fail.Store(false)
	if err := f.Manager.RetryFailedItems(jobID); err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 || fe.Skipped != 0 || fe.OpType != string(OpDelete) {
		t.Fatalf("retry errors=%v skipped=%d op=%s", fe.Errors, fe.Skipped, fe.OpType)
	}
	assertMissing(t, a)

	retryID := <-f.Starts
	rec, err := f.Manager.GetQueueDB().GetJob(retryID)
	if err != nil || rec == nil {
		t.Fatalf("retry job: %v", err)
	}
	if rec.OpType != string(OpDelete) || rec.SrcKind != "local" || rec.TgtKind != "" {
		t.Fatalf("retry record = %s %q %q", rec.OpType, rec.SrcKind, rec.TgtKind)
	}
	stored, _ := ParseQueueItemsJSON(rec.ItemsJSON)
	if len(stored) != 1 || stored[0].Path != a || stored[0].Snapshot == nil || *stored[0].Snapshot != *snap || !stored[0].ExactName {
		t.Fatalf("retry items = %+v", stored)
	}
}

func TestDeleteJobExactNameOnly(t *testing.T) {
	// Silme hiçbir zaman büyük/küçük harf farklı bir öğeyi yerine koymaz.
	f := newDeleteFixture(t)
	lower := filepath.Join(f.Src, "a.txt")
	writeTestFile(t, lower, "a")
	upper := filepath.Join(f.Src, "A.txt")
	if _, err := os.Lstat(upper); err == nil {
		// Büyük/küçük harf duyarsız dosya sistemi: A.txt yine yok sayılmaz,
		// listedeki ad a.txt'dir ve tam eşleşmez.
		t.Log("case-insensitive file system")
	}
	jobID, err := f.Manager.StartDeleteJob(context.Background(), "local", []QueueItemDetail{{Path: upper, Name: "A.txt"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 || fe.Skipped != 1 {
		t.Fatalf("errors=%v skipped=%d", fe.Errors, fe.Skipped)
	}
	assertFile(t, lower, "a")
	assertSkipped(t, itemsByPath(t, f.Manager, jobID), upper, VerifyReasonNotFound)
}

func TestDeleteJobDriveUsesExactItem(t *testing.T) {
	// Drive: tam adla bulunan öğe kimliğiyle (çöpe) silinir; aynı adlı iki
	// öğe varsa hiçbiri silinmez.
	f := newDeleteFixture(t)
	drive := &deleteRecordingSource{kind: SourceGDrive, entries: map[string][]FileEntry{
		"/F": {
			{Name: "one.txt", FullPath: "/F/one.txt", DriveID: "ID1", Size: 3},
			{Name: "One.txt", FullPath: "/F/One.txt", DriveID: "ID2", Size: 3},
			{Name: "dup.txt", FullPath: "/F/dup.txt", DriveID: "ID3", Size: 3},
			{Name: "dup.txt", FullPath: "/F/dup.txt", DriveID: "ID4", Size: 3},
			{Name: "two.txt", FullPath: "/F/two.txt", DriveID: "ID5", Size: 3},
			{Name: "noid.txt", FullPath: "/F/noid.txt", Size: 3},
			{Name: "flip.txt", FullPath: "/F/flip.txt", DriveID: "ID7", Size: 3},
		},
	}, stats: map[string]*FileEntry{
		// The path resolves to another item than the listed one.
		"/F/two.txt":  {Name: "two.txt", FullPath: "/F/two.txt", DriveID: "ID6", Size: 3},
		"/F/flip.txt": {Name: "flip.txt", FullPath: "/F/flip.txt", DriveID: "ID8", Size: 3},
	}, statSeq: map[string][]*FileEntry{
		// The listed item at first, another one right before the delete.
		"/F/flip.txt": {{Name: "flip.txt", FullPath: "/F/flip.txt", DriveID: "ID7", Size: 3}},
	}}
	details := []QueueItemDetail{{Path: "/F/one.txt"}, {Path: "/F/dup.txt"}, {Path: "/F/two.txt"}, {Path: "/F/noid.txt"}, {Path: "/F/flip.txt"}}
	jobID, err := f.Manager.transferEngine.startDeleteJob(context.Background(), drive, details, "")
	if err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 || fe.Skipped != 4 {
		t.Fatalf("errors=%v skipped=%d", fe.Errors, fe.Skipped)
	}
	var deletes []string
	for _, c := range drive.Calls() {
		if strings.HasPrefix(c, "delete:") || strings.HasPrefix(c, "trash:") {
			deletes = append(deletes, c)
		}
	}
	if strings.Join(deletes, "|") != "delete:/F/one.txt" {
		t.Fatalf("deletes = %v, want only delete:/F/one.txt", deletes)
	}
	items := itemsByPath(t, f.Manager, jobID)
	assertSkipped(t, items, "/F/dup.txt", VerifyReasonChanged)
	assertSkipped(t, items, "/F/two.txt", VerifyReasonChanged)
	assertSkipped(t, items, "/F/noid.txt", VerifyReasonChanged)
	assertSkipped(t, items, "/F/flip.txt", VerifyReasonChanged)
}

func TestDeleteJobIgnoresForeignListing(t *testing.T) {
	// Yerel kaynak, olmayan bir klasör için sürücü listesini döner: aynı
	// adlı bir bağlama noktası asla silinecek öğe yerine konmaz.
	f := newDeleteFixture(t)
	gone := filepath.Join(f.Base, "gone")
	mount := filepath.Join(f.Base, "media", "DATA")
	local := &deleteRecordingSource{kind: SourceLocal, entries: map[string][]FileEntry{
		gone: {{Name: "DATA", FullPath: mount, IsDir: true}},
	}}
	item := filepath.Join(gone, "DATA")
	jobID, err := f.Manager.transferEngine.startDeleteJob(context.Background(), local, []QueueItemDetail{{Path: item, IsDir: true}}, "")
	if err != nil {
		t.Fatal(err)
	}
	fe := waitFinished(t, f.Manager, f.Finished)
	if len(fe.Errors) > 0 || fe.Skipped != 1 {
		t.Fatalf("errors=%v skipped=%d", fe.Errors, fe.Skipped)
	}
	for _, c := range local.Calls() {
		if strings.HasPrefix(c, "trash:") || strings.HasPrefix(c, "delete:") {
			t.Fatalf("foreign entry deleted: %v", local.Calls())
		}
	}
	assertSkipped(t, itemsByPath(t, f.Manager, jobID), item, VerifyReasonNotFound)
}

func TestDeleteJobRefusesNonCanonicalPath(t *testing.T) {
	// "/a/b/" path.Dir/Base ile "/a/b" + "b" olurdu: "/a/b/b" silinirdi.
	// Kurallı olmayan yol kaynağa hiç çağrı yapılmadan reddedilir.
	f := newDeleteFixture(t)
	nonCanonical := []string{"/a/b/", "/a/./b", "/a/../b", " /a/b", "/a/b ", "/a//b"}
	for _, kind := range []FileSourceKind{SourceFTP, SourceSFTP, SourceNCShare, SourceGDrive} {
		src := &deleteRecordingSource{kind: kind, entries: map[string][]FileEntry{
			"/a":   {{Name: "b", FullPath: "/a/b", IsDir: true, DriveID: "IDB"}},
			"/a/b": {{Name: "b", FullPath: "/a/b/b", DriveID: "IDBB"}},
		}}
		details := make([]QueueItemDetail, 0, len(nonCanonical))
		for _, p := range nonCanonical {
			details = append(details, QueueItemDetail{Path: p})
		}
		jobID, err := f.Manager.transferEngine.startDeleteJob(context.Background(), src, details, "")
		if err != nil {
			t.Fatal(err)
		}
		fe := waitFinished(t, f.Manager, f.Finished)
		if len(fe.Errors) != len(nonCanonical) {
			t.Fatalf("%s: errors = %v, want %d refusals", kind, fe.Errors, len(nonCanonical))
		}
		if got := src.Calls(); len(got) != 0 {
			t.Fatalf("%s: source calls = %v, want none", kind, got)
		}
		items := itemsByPath(t, f.Manager, jobID)
		for _, p := range nonCanonical {
			if it, ok := items[p]; !ok || it.Status != "FAILED" {
				t.Fatalf("%s %q = %+v, want FAILED", kind, p, it)
			}
		}
	}

	// Yerel: aynı kural (filepath.Clean).
	okDir := filepath.Join(f.Base, "x")
	local := &deleteRecordingSource{kind: SourceLocal, entries: map[string][]FileEntry{
		okDir: {{Name: "y", FullPath: filepath.Join(okDir, "y"), IsDir: true}},
	}}
	sep := string(filepath.Separator)
	localBad := []string{okDir + sep + "y" + sep, okDir + sep + "." + sep + "y", okDir + sep + "z" + sep + ".." + sep + "y", " " + filepath.Join(okDir, "y")}
	details := make([]QueueItemDetail, 0, len(localBad))
	for _, p := range localBad {
		details = append(details, QueueItemDetail{Path: p})
	}
	if _, err := f.Manager.transferEngine.startDeleteJob(context.Background(), local, details, ""); err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) != len(localBad) {
		t.Fatalf("local errors = %v", fe.Errors)
	}
	if got := local.Calls(); len(got) != 0 {
		t.Fatalf("local source calls = %v, want none", got)
	}
}

func TestStartDeleteJobRequiresSnapshotsForDiff(t *testing.T) {
	f := newDeleteFixture(t)
	a := filepath.Join(f.Src, "a.txt")
	d := filepath.Join(f.Src, "D")
	writeTestFile(t, a, "a")
	writeTestFile(t, filepath.Join(d, "x.txt"), "x")
	details := []QueueItemDetail{
		{Path: a, Name: "a.txt", Snapshot: fileSnap(t, a)},
		{Path: d, Name: "D", IsDir: true}, // anlık görüntüsü unutulmuş
	}
	if _, err := f.Manager.StartDeleteJob(context.Background(), "local", details, "diff_1"); err == nil {
		t.Fatal("diff delete job without a snapshot accepted")
	}
	jobs, err := f.Manager.GetQueueDB().GetQueueJobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 0 {
		t.Fatalf("a refused job must not be queued: %+v", jobs)
	}
	assertExists(t, a)
	assertFile(t, filepath.Join(d, "x.txt"), "x")
}

func TestDeleteJobVerifiesSnapshotWithoutDiffID(t *testing.T) {
	// Verilen anlık görüntü her zaman doğrulanır (DiffID olmasa da; ilk
	// çalıştırma ile sürdürme aynı davranır).
	f := newDeleteFixture(t)
	a := filepath.Join(f.Src, "a.txt")
	writeTestFile(t, a, "a")
	snap := fileSnap(t, a)
	writeTestFile(t, a, "a changed")
	jobID, err := f.Manager.StartDeleteJob(context.Background(), "local", []QueueItemDetail{{Path: a, Snapshot: snap}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if fe := waitFinished(t, f.Manager, f.Finished); len(fe.Errors) > 0 || fe.Skipped != 1 {
		t.Fatalf("errors=%v skipped=%d", fe.Errors, fe.Skipped)
	}
	assertFile(t, a, "a changed")
	assertSkipped(t, itemsByPath(t, f.Manager, jobID), a, VerifyReasonChanged)
}
