package relayserver

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/cloudrelay"
)

// twoIntoOne is a move of two different files into one target name.
func twoIntoOne() *mockBackend {
	mb := newMockBackend()
	now := time.Now().UTC()
	mb.putFile("src", "a/x.txt", 10, "", now)
	mb.putFile("src", "b/x.txt", 20, "", now)
	return mb
}

func (r *safetyRig) submitTwoIntoOne() *RelayJob {
	return r.submit(OpTypeMove, ConflictOverwrite, "src", "dst", item("a/x.txt", "x.txt"), item("b/x.txt", "x.txt"))
}

func TestEngine_StopDuringSourceDeleteKeepsWrittenPath(t *testing.T) {
	mb := twoIntoOne()
	deleting := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	mb.deleteErrHook = func(label, rel string) error {
		var cancelled bool
		once.Do(func() {
			close(deleting)
			<-release
			// The server ran the delete, the reply was cancelled: worst case.
			mb.mu.Lock()
			delete(mb.remotes[label], rel)
			mb.mu.Unlock()
			cancelled = true
		})
		if cancelled {
			return context.Canceled
		}
		return nil
	}
	r := newSafetyRig(t, mb, 1)
	j := r.submitTwoIntoOne()
	<-deleting
	stopped := make(chan struct{})
	go func() { r.eng.Stop(); close(stopped) }()
	waitUntil(t, "engine context cancelled", func() bool { return r.eng.ctx.Err() != nil })
	close(release)
	<-stopped
	if got := r.items(j.ID)[0].Status; got == ItemStatusFailed {
		t.Errorf("an interrupted delete must be requeued, got %s", got)
	}
	r.start()
	_, items := r.done(j.ID)
	requireKept(t, mb, "dst", []string{"src"}, 10, 20)
	if items[0].Status != ItemStatusCompleted || items[0].DstRelPath != "x.txt" {
		t.Errorf("first item: %+v", items[0])
	}
}

func TestEngine_PauseDuringSourceDeleteRequeues(t *testing.T) {
	mb := newMockBackend()
	mb.putFile("src", "a.txt", 10, "", time.Now().UTC())
	deleting := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	mb.deleteErrHook = func(string, string) error {
		var cancelled bool
		once.Do(func() { close(deleting); <-release; cancelled = true })
		if cancelled {
			return context.Canceled
		}
		return nil
	}
	r := newSafetyRig(t, mb, 1)
	j := r.submit(OpTypeMove, ConflictOverwrite, "src", "dst", item("a.txt", ""))
	<-deleting
	if err := r.eng.PauseJob(j.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	waitUntil(t, "item left the worker", func() bool { return r.eng.ActiveTransfers() == 0 })
	if got := r.items(j.ID)[0]; got.Status != ItemStatusPending {
		t.Fatalf("expected PENDING, got %s %q", got.Status, got.Error)
	}
}

// killImage is the database and the remotes as a kill would leave them.
type killImage struct {
	db string
	mb *mockBackend
}

func (m *mockBackend) cloneFiles() *mockBackend {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := newMockBackend()
	for label, files := range m.remotes {
		out.remotes[label] = make(map[string]mockFile)
		for k, v := range files {
			out.remotes[label][k] = v
		}
	}
	return out
}

func (r *safetyRig) snapshot(into *killImage) {
	p := filepath.Join(r.t.TempDir(), DatabaseFileName)
	if _, err := r.st.db.Exec(`VACUUM INTO ?`, p); err != nil {
		r.t.Error(err)
	}
	into.db, into.mb = p, r.mb.cloneFiles()
}

// restart runs a new engine on a kill image until the job ends.
func restart(t *testing.T, img killImage, jobID string, master *safetyRig) (*mockBackend, []RelayItem) {
	t.Helper()
	if img.db == "" {
		t.Fatal("kill point never reached")
	}
	st, err := OpenStore(img.db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	r := &safetyRig{t: t, st: st, cipher: master.cipher, mb: img.mb, cfg: master.cfg}
	r.start()
	t.Cleanup(r.eng.Stop)
	_, items := r.done(jobID)
	return img.mb, items
}

func TestEngine_KillAtEveryStep(t *testing.T) {
	var copying, copied, written, deleted killImage
	mb := twoIntoOne()
	var r *safetyRig
	var onceCopy, onceCopied, onceWritten, onceDelete sync.Once
	ready := make(chan struct{})
	mb.copyErrHook = func(srcRel, dstRel string) error {
		<-ready
		onceCopy.Do(func() {
			r.snapshot(&copying)
			copying.mb.putFile("dst", dstRel, 3, "", time.Now().UTC()) // half written
		})
		return nil
	}
	mb.afterCopy = func(string, string) {
		onceCopied.Do(func() { r.snapshot(&copied) })
	}
	mb.deleteErrHook = func(label, rel string) error {
		onceWritten.Do(func() { r.snapshot(&written) })
		onceDelete.Do(func() {
			r.snapshot(&deleted)
			delete(deleted.mb.remotes[label], rel)
		})
		return nil
	}
	r = newSafetyRig(t, mb, 1)
	j := r.submitTwoIntoOne()
	close(ready)
	r.done(j.ID)

	sourceDB, err := OpenStore(deleted.db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sourceDB.Close() })
	pristine := filepath.Join(t.TempDir(), DatabaseFileName)
	if _, err := sourceDB.db.Exec(`VACUUM INTO ?`, pristine); err != nil {
		t.Fatal(err)
	}
	pristineDB, err := OpenStore(pristine)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pristineDB.Close() })
	afterDelete := deleted.mb.cloneFiles()

	for name, img := range map[string]killImage{"copying": copying, "copied, not verified": copied, "written": written, "source deleted": {db: deleted.db, mb: deleted.mb.cloneFiles()}} {
		t.Run(name, func(t *testing.T) {
			got, items := restart(t, img, j.ID, r)
			requireKept(t, got, "dst", []string{"src"}, 10, 20)
			for _, it := range items {
				if it.Status != ItemStatusCompleted {
					t.Errorf("%s: %s %q", it.SrcRelPath, it.Status, it.Error)
				}
			}
		})
	}

	t.Run("source deleted, target changed", func(t *testing.T) {
		mb2 := afterDelete
		mb2.putFile("dst", "x.txt", 11, "", time.Now().UTC())
		p := filepath.Join(t.TempDir(), DatabaseFileName)
		if _, err := pristineDB.db.Exec(`VACUUM INTO ?`, p); err != nil {
			t.Fatal(err)
		}
		_, items := restart(t, killImage{db: p, mb: mb2}, j.ID, r)
		if items[0].Status != ItemStatusFailed || items[0].Error != noteSourceGoneUnverified {
			t.Errorf("expected a clear failure, got %s %q", items[0].Status, items[0].Error)
		}
		if got := mb2.sizes("dst"); len(got) != 2 || got[0] != 11 {
			t.Errorf("the changed target must stay: %v", got)
		}
	})
}

// A new file at the source after the verified copy must not replace the only
// copy of the old one.
func TestEngine_RewrittenSourceDoesNotReplaceVerifiedCopy(t *testing.T) {
	mb := newMockBackend()
	mb.putFile("src", "a.txt", 10, "", time.Now().UTC())
	var killed killImage
	var r *safetyRig
	var once sync.Once
	ready := make(chan struct{})
	mb.deleteErrHook = func(string, string) error {
		<-ready
		once.Do(func() { r.snapshot(&killed) })
		return nil
	}
	r = newSafetyRig(t, mb, 1)
	j := r.submit(OpTypeMove, ConflictOverwrite, "src", "dst", item("a.txt", ""))
	close(ready)
	r.done(j.ID)
	killed.mb.putFile("src", "a.txt", 30, "", time.Now().UTC())
	got, _ := restart(t, killed, j.ID, r)
	if sizes := got.sizes("dst"); len(sizes) != 2 || sizes[0] != 10 || sizes[1] != 30 {
		t.Fatalf("DATA LOSS: target sizes %v", sizes)
	}
}

func TestEngine_NoCopyAndNoDeleteWithoutRecord(t *testing.T) {
	for name, when := range map[string]string{"intent": "1", "before delete": "NEW.verified = 1"} {
		t.Run(name, func(t *testing.T) {
			mb := newMockBackend()
			mb.putFile("src", "a.txt", 10, "", time.Now().UTC())
			r := newSafetyRig(t, mb, 1)
			for _, op := range []string{"INSERT", "UPDATE"} {
				if _, err := r.st.db.Exec(`CREATE TRIGGER fail_` + op + ` BEFORE ` + op + ` ON relay_writes WHEN ` + when +
					` BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
					t.Fatal(err)
				}
			}
			j := r.submit(OpTypeMove, ConflictOverwrite, "src", "dst", item("a.txt", ""))
			_, items := r.done(j.ID)
			if !mb.hasFile("src", "a.txt") {
				t.Fatal("source deleted without a durable record")
			}
			if items[0].Status != ItemStatusFailed || !strings.Contains(items[0].Error, "disk full") {
				t.Errorf("got %s %q", items[0].Status, items[0].Error)
			}
			if name == "intent" && mb.hasFile("dst", "a.txt") {
				t.Error("copied without a record")
			}
		})
	}
}

func TestEngine_RetryAfterFailedFinalizeReloadsRecords(t *testing.T) {
	mb := twoIntoOne()
	var mu sync.Mutex
	fail := true
	mb.copyErrHook = func(srcRel, _ string) error {
		mu.Lock()
		defer mu.Unlock()
		if srcRel == "b/x.txt" && fail {
			return errors.New("boom")
		}
		return nil
	}
	r := newSafetyRig(t, mb, 1)
	j := r.submitTwoIntoOne()
	r.done(j.ID)
	r.eng.locks.mu.Lock()
	kept := len(r.eng.locks.written[j.ID])
	r.eng.locks.mu.Unlock()
	if kept != 0 {
		t.Errorf("written map kept after FAILED: %d", kept)
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	if _, err := r.eng.RetryFailedItems(j.ID); err != nil {
		t.Fatal(err)
	}
	r.done(j.ID)
	requireKept(t, mb, "dst", []string{"src"}, 10, 20)
}

func TestStore_OldDatabaseMigratesAndStaysReadable(t *testing.T) {
	p := filepath.Join(t.TempDir(), DatabaseFileName)
	// The schema of the released relay: no relay_writes table.
	st, err := OpenStore(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`DROP TABLE relay_writes`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`INSERT INTO relay_jobs (id, client_id, op_type, conflict_policy, status, scan_mode, created_at, updated_at)
		VALUES ('old', 'pc', 'move', 'overwrite', 'PENDING', 'manifest', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	st, err = OpenStore(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RecordWrite("old", 1, "x.txt", &RemoteEntry{Size: 1}, false); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()

	// The statements an older binary runs, on a plain connection.
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA foreign_keys=ON`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO relay_items (job_id, src_rel_path, dst_rel_path, name, is_dir, size, status, updated_at)
		VALUES ('old', 'a', 'a', 'a', 0, 1, 'PENDING', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	var rel string
	if err := db.QueryRow(`SELECT dst_rel_path FROM relay_items WHERE job_id = 'old'`).Scan(&rel); err != nil || rel != "a" {
		t.Fatal(rel, err)
	}
	if _, err := db.Exec(`DELETE FROM relay_jobs WHERE id = 'old'`); err != nil {
		t.Fatalf("an older binary cannot delete a job: %v", err)
	}
}

func TestEngine_WaitingItemHoldsNoSlot(t *testing.T) {
	r, _, second, release := blockedPair(t, 2)
	r.mb.putFile("src3", "y.txt", 30, "", time.Now().UTC())
	third := r.submit(OpTypeCopy, ConflictRename, "src3", "dst", item("y.txt", ""))
	r.done(third.ID) // runs although the second item is still waiting
	release()
	r.done(second.ID)
}

// renameMoveWithFailedDelete moves a.txt onto a taken name and lets the source
// delete fail once, then retries.
func renameMoveWithFailedDelete(t *testing.T, md5 string, between func(*mockBackend), setup func(*mockBackend)) (*mockBackend, []RelayItem, int) {
	t.Helper()
	mb := newMockBackend()
	now := time.Now().UTC()
	mb.putFile("src", "a.txt", 10, md5, now)
	mb.putFile("dst", "a.txt", 99, "other", now)
	var mu sync.Mutex
	copies, fail := 0, true
	mb.onCopyStart = func(string, string) {
		mu.Lock()
		copies++
		mu.Unlock()
	}
	mb.deleteErrHook = func(string, string) error {
		mu.Lock()
		defer mu.Unlock()
		if fail {
			fail = false
			return errors.New("permission denied")
		}
		return nil
	}
	if setup != nil {
		setup(mb)
	}
	r := newSafetyRig(t, mb, 1)
	j := r.submit(OpTypeMove, ConflictRename, "src", "dst", item("a.txt", ""))
	r.done(j.ID)
	if between != nil {
		between(mb)
	}
	if _, err := r.eng.RetryFailedItems(j.ID); err != nil {
		t.Fatal(err)
	}
	_, items := r.done(j.ID)
	if items[0].Status != ItemStatusCompleted || mb.hasFile("src", "a.txt") {
		t.Fatalf("retry did not finish the move: %+v", items[0])
	}
	mu.Lock()
	defer mu.Unlock()
	return mb, items, copies
}

func TestEngine_RetryReusesVerifiedCopy(t *testing.T) {
	mb, items, copies := renameMoveWithFailedDelete(t, "abc", nil, nil)
	if copies != 1 || len(mb.sizes("dst")) != 2 || items[0].DstRelPath != "a (1).txt" {
		t.Fatalf("copies=%d dst=%v item=%+v", copies, mb.sizes("dst"), items[0])
	}
}

func TestEngine_RetryCopiesAgainWithoutProof(t *testing.T) {
	now := time.Now().UTC()
	for name, c := range map[string]struct {
		md5     string
		between func(*mockBackend)
		setup   func(*mockBackend)
	}{
		"no hash":        {md5: ""},
		"source changed": {md5: "abc", between: func(m *mockBackend) { m.putFile("src", "a.txt", 10, "new", now) }},
		"target changed": {md5: "abc", between: func(m *mockBackend) { m.putFile("dst", "a (1).txt", 10, "zzz", now) }},
		"only started": {md5: "abc", setup: func(m *mockBackend) {
			// The first copy lands on the target but is reported as failed,
			// so the source delete is never reached.
			var once sync.Once
			m.deleteErrHook = nil
			m.afterCopyErr = func() (err error) {
				once.Do(func() { err = errors.New("connection reset") })
				return err
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			mb, items, copies := renameMoveWithFailedDelete(t, c.md5, c.between, c.setup)
			if copies != 2 || len(mb.sizes("dst")) != 3 || items[0].DstRelPath != "a (2).txt" {
				t.Fatalf("copies=%d dst=%v item=%+v", copies, mb.sizes("dst"), items[0])
			}
		})
	}
}

// A load that a forgetJob overtook must not leave the job marked as loaded.
func TestEngine_StaleLoadIsRepeated(t *testing.T) {
	st := openTestStore(t)
	cipher, _ := NewEnvelopeCipher(testMasterKey(t))
	eng := NewEngine(st, cipher, newMockBackend(), DefaultConfig())
	j, _, err := st.CreateJob("pc", "PC", CreateJobRequest{OpType: OpTypeMove, ConflictPolicy: ConflictOverwrite, ScanMode: ScanModeManifest, ManifestComplete: true, ManifestItems: []SubmitRootItem{item("a", "")}}, []byte("x"), time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	record := func(id int64, rel string) {
		if err := st.RecordWrite(j.ID, id, rel, &RemoteEntry{Size: 1}, true); err != nil {
			t.Fatal(err)
		}
	}
	record(1, "x")
	dst := cloudrelay.RemoteSpec{Type: "drive"}
	var once sync.Once
	eng.afterPathsRead = func() {
		once.Do(func() {
			record(2, "y")
			eng.locks.forgetJob(j.ID)
		})
	}
	for _, rel := range []string{"x", "y"} {
		if got, err := eng.writtenByOther(j.ID, dst, targetKey(dst, rel), 3); err != nil || !got {
			t.Errorf("%s not protected: %v %v", rel, got, err)
		}
	}
	// Forgotten after the load, before the question.
	if err := eng.loadWritten(j.ID, dst); err != nil {
		t.Fatal(err)
	}
	eng.locks.forgetJob(j.ID)
	if got, _ := eng.writtenByOther(j.ID, dst, targetKey(dst, "x"), 3); !got {
		t.Error("x not protected after forgetJob")
	}
}
