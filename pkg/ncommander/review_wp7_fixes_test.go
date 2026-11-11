package ncommander

// Independent review fixes for WP7 (orphan folder cleanup) and WP5 (folder
// ensuring):
//  1. FTP servers that answer MKD on an existing folder with success must not
//     make a pre-existing folder look "created by this job".
//  2. Folders that received a file in this job (and their ancestors) are never
//     cleanup candidates (Drive listing may lag behind an upload).
//  3. FTP STOR is retried after creating the parent only when the source was
//     never read and the STOR failed with an FTP 5xx reply.
//  4. Trashing orphan Drive folders invalidates every Drive source of the
//     Manager (two instances may serve the same account).
//  5. A Drive upload whose parent folder vanished (404) drops that folder from
//     the caches and the job index, so the next task recreates it once.

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation"
	"gdrive_mirror_wails/test/simulation/testutil"
)

// ---------------------------------------------------------------- 1. FTP

func TestReviewWP7_FTP_MkdSuccessOnExisting_NotReported(t *testing.T) {
	f := newFakeFTP("/srv/a/b")
	f.mkdExistOK = true
	var got []string
	if err := ftpEnsureDirTracked(f, "/srv/a/b", func(p string) { got = append(got, p) }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("pre-existing folder reported as created: %v", got)
	}
	got = nil
	if err := ftpEnsureDirTracked(f, "/srv/a/b/new/deeper", func(p string) { got = append(got, p) }); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "/srv/a/b/new,/srv/a/b/new/deeper" {
		t.Fatalf("created = %v", got)
	}
	// Untracked path: no extra round trip (one MKD, no CWD) for a new leaf.
	f2 := newFakeFTP("/srv/x")
	if err := ftpEnsureDir(f2, "/srv/x/new"); err != nil {
		t.Fatal(err)
	}
	if len(f2.mkd) != 1 || len(f2.cwd) != 0 {
		t.Fatalf("untracked: MKD=%v CWD=%v, want one MKD and no CWD", f2.mkd, f2.cwd)
	}
}

// With the cleanup off the job does not ask for creation tracking at all
// (no extra CWD per FTP folder).
func TestReviewWP7_TrackingOnlyWhenCleanupOn(t *testing.T) {
	ctx := context.Background()
	tr := fakeTracker{NewCountingSource(newMemSource(SourceSFTP)), []CreatedDir{{Path: "/t/a"}}, nil}
	d := newJobTargetDirs(SourceSFTP)
	d.track = false
	if err := d.ensure(ctx, tr, "/t/a"); err != nil {
		t.Fatal(err)
	}
	if n := len(d.cleanupCandidates()); n != 0 {
		t.Fatalf("untracked index recorded %d created dirs", n)
	}
	if n := tr.Count(CallCreateDirectory); n != 1 {
		t.Fatalf("CreateDirectory calls = %d, want 1 (plain path)", n)
	}
	// The engine follows the setting at job start.
	e := NewTransferEngine(nil, nil)
	e.SetCleanupEmptyCreatedDirs(false)
	if e.newJobTargetDirsFor(SourceFTP).track {
		t.Fatal("cleanup off: tracking must be off")
	}
	e.SetCleanupEmptyCreatedDirs(true)
	if !e.newJobTargetDirsFor(SourceFTP).track {
		t.Fatal("cleanup on: tracking must be on")
	}
}

// ---------------------------------------------------------------- 2. filled

func TestReviewWP7_JobTargetDirs_FilledExcludedWithAncestors(t *testing.T) {
	ctx := context.Background()
	d := newJobTargetDirs(SourceSFTP)
	tr := fakeTracker{NewCountingSource(newMemSource(SourceSFTP)),
		[]CreatedDir{{Path: "/t/a"}, {Path: "/t/a/b"}, {Path: "/t/a/b/c"}}, nil}
	if err := d.ensure(ctx, tr, "/t/a/b/c"); err != nil {
		t.Fatal(err)
	}
	tr2 := fakeTracker{tr.CountingSource, []CreatedDir{{Path: "/t/z"}}, nil}
	if err := d.ensure(ctx, tr2, "/t/z"); err != nil {
		t.Fatal(err)
	}
	d.markFilled("/t/a/b")
	var got []string
	for _, c := range d.cleanupCandidates() {
		got = append(got, c.Path)
	}
	// /t/a/b and its ancestor /t/a are filled; /t/a/b/c (deeper) and /t/z stay.
	if strings.Join(got, ",") != "/t/a/b/c,/t/z" {
		t.Fatalf("candidates = %v", got)
	}
	var nilD *jobTargetDirs
	nilD.markFilled("/x") // must not panic
}

// hideFilesFromList makes the mock list omit every non-folder item, like a
// Drive listing that has not caught up with fresh uploads yet.
func hideFilesFromList(m *simulation.MockDriveServer) {
	m.SetListFilter(func(f *simulation.MockFile, q string) bool { return f.IsFolder() })
}

func driveFilesUnder(m *simulation.MockDriveServer, p string) (int, bool) {
	matches, _ := m.FindPath(p)
	if len(matches) == 0 {
		return 0, false
	}
	n := 0
	var walk func(id string)
	walk = func(id string) {
		for _, c := range m.Children(id) {
			if c.IsFolder() {
				walk(c.ID)
			} else {
				n++
			}
		}
	}
	walk(matches[0].ID)
	return n, true
}

func TestReviewWP7_Drive_ListLag_FilledFolderNotTrashed(t *testing.T) {
	tree := buildLocalTree(t, t.TempDir(), "job", 4, 2, 1) // job/d000, job/d001 (2 files each)
	g, m := newMockDriveSource(t, false)
	// One worker, d000 is scanned first: its 2 uploads succeed, d001's fail.
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: testutil.ReasonBadRequest, Skip: 2})
	hideFilesFromList(m)
	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, g, "/", ConflictOverwrite, 1, 20*time.Second, nil)
	if len(res.Finish.Errors) != 2 {
		t.Fatalf("want 2 failed uploads, finish=%+v", res.Finish)
	}
	m.SetListFilter(nil)
	if n, ok := driveFilesUnder(m, "/job/d000"); !ok || n != 2 {
		t.Fatalf("/job/d000 live=%v files=%d: a folder that received files was trashed (listing lag)", ok, n)
	}
	if found, _ := m.FindPath("/job/d001"); len(found) != 0 {
		t.Fatal("/job/d001 (created, nothing uploaded) must be trashed")
	}
}

func TestReviewWP7_Drive_MoveSourceDeleteFails_TargetFolderKept(t *testing.T) {
	tree := buildLocalTree(t, t.TempDir(), "job", 2, 1, 1) // job/d000 (2 files)
	g, m := newMockDriveSource(t, false)
	src := NewCountingSource(NewLocalFileSource())
	src.SetFailFunc(func(meth CountingMethod, p string) error {
		if meth == CallDelete {
			return errors.New("injected source delete failure (test)")
		}
		return nil
	})
	hideFilesFromList(m)
	res := runEngineCopy(t, OpMove, src, []string{tree.Root}, g, "/", ConflictOverwrite, 1, 20*time.Second, nil)
	if len(res.Finish.Errors) == 0 {
		t.Fatalf("want errors (source delete), finish=%+v", res.Finish)
	}
	m.SetListFilter(nil)
	if n, ok := driveFilesUnder(m, "/job/d000"); !ok || n != 2 {
		t.Fatalf("copied files' folder trashed: live=%v files=%d", ok, n)
	}
}

func TestReviewWP7_AlreadyCompleted_MarksFolderFilled(t *testing.T) {
	base := t.TempDir()
	tree := buildLocalTree(t, filepath.Join(base, "src"), "job", 2, 1, 1) // job/d000/f00000.txt, f00001.txt
	tgtDir := filepath.Join(base, "tgt")
	if err := os.MkdirAll(tgtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	done := filepath.Join(tree.Root, "d000", "f00000.txt")
	tgt := NewCountingSource(NewLocalFileSource())
	tgt.SetFailFunc(failUploadsUnder()) // the not-yet-completed file fails
	finished := make(chan TransferFinishEvent, 1)
	e := NewTransferEngine(nil, func(ev string, data interface{}) {
		if ev == "nc:finished" {
			if fe, ok := data.(TransferFinishEvent); ok {
				finished <- fe
			}
		}
	})
	e.StartTransferSkipping(context.Background(), OpCopy, NewLocalFileSource(), []string{tree.Root}, tgt.AsFileSource(), tgtDir,
		ConflictOverwrite, 1, 0, map[string]struct{}{done: {}})
	select {
	case fe := <-finished:
		if len(fe.Errors) == 0 {
			t.Fatalf("want an error for the remaining file, finish=%+v", fe)
		}
	case <-time.After(20 * time.Second):
		e.CancelAllJobs()
		t.Fatal("timeout")
	}
	// The folder holds (per the job record) a completed file: never a candidate.
	mustDir(t, filepath.Join(tgtDir, "job", "d000"))
	if n := tgt.Count(CallRemoveEmptyDirectory); n != 0 {
		t.Fatalf("RemoveEmptyDirectory calls = %d, want 0", n)
	}
}

// ---------------------------------------------------------------- 3. FTP STOR

func TestReviewWP5_StorWithParentFallback_RetryOnlyOn5xxBeforeAnyRead(t *testing.T) {
	ensureAndCount := func(n *int) func() error { return func() error { *n++; return nil } }
	for _, tc := range []struct {
		name      string
		storErr   error
		readCalls bool
		wantRetry bool
	}{
		{"5xx_not_read_retried", &textproto.Error{Code: 553, Msg: "No such directory"}, false, true},
		{"5xx_read_attempted_not_retried", &textproto.Error{Code: 553, Msg: "x"}, true, false},
		{"4xx_not_retried", &textproto.Error{Code: 451, Msg: "Local error"}, false, false},
		{"non_ftp_error_not_retried", errors.New("connection reset"), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, ensured := 0, 0
			_ = storWithParentFallback(func() error {
				calls++
				if calls == 1 {
					return tc.storErr
				}
				return nil
			}, func() bool { return tc.readCalls }, ensureAndCount(&ensured))
			retried := calls == 2 && ensured == 1
			if retried != tc.wantRetry {
				t.Fatalf("STOR calls=%d ensured=%d, want retry=%v", calls, ensured, tc.wantRetry)
			}
		})
	}
}

// A source whose first Read returns 0 bytes and an error has been read:
// retrying the STOR could commit an empty file (totalBytes < 0).
func TestReviewWP5_FTPUploadReader_ReadAttemptTracked(t *testing.T) {
	r, _, readCalled := newFTPUploadReader(context.Background(), iotestErrReader{}, -1, nil)
	if readCalled() {
		t.Fatal("no Read yet")
	}
	buf := make([]byte, 8)
	if n, err := r.Read(buf); n != 0 || err == nil {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if !readCalled() {
		t.Fatal("a Read returning (0, err) must count as consumed")
	}
}

type iotestErrReader struct{}

func (iotestErrReader) Read([]byte) (int, error) { return 0, errors.New("source broken (test)") }

var _ io.Reader = iotestErrReader{}

// ---------------------------------------------------------------- 4. Manager

func TestReviewWP7_TrashInvalidatesAllManagerDriveSources(t *testing.T) {
	ctx := context.Background()
	m := simulation.NewMockDriveServer(nil)
	t.Cleanup(m.Close)
	srv, err := m.DriveService(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(srv, nil, nil)
	a := mgr.gdriveSource
	b := mgr.RegisterGDriveAccount("acc2", "x@example.invalid", srv)

	dirs := newJobTargetDirs(SourceGDrive)
	if err := dirs.ensure(ctx, a, "/job/sub"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.ResolveFolderID(ctx, "/job/sub"); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.GetFolderCache("/job/sub"); !ok {
		t.Fatal("precondition: second instance caches the folder")
	}
	mgr.transferEngine.cleanupOrphanTargetDirs(ctx, a, "/", dirs)
	if found, _ := m.FindPath("/job"); len(found) != 0 {
		t.Fatal("precondition: /job trashed")
	}
	if id, ok := b.GetFolderCache("/job/sub"); ok {
		t.Fatalf("second Drive instance still caches trashed folder id %s", id)
	}
}

// ---------------------------------------------------------------- 5. Drive 404

func TestReviewWP5_Drive_ParentDeletedDuringJob_RecreatedOnce(t *testing.T) {
	const nFiles = 6
	tree := buildLocalTree(t, t.TempDir(), "job", nFiles, 1, 1) // job/d000 (6 files)
	g, m := newMockDriveSource(t, false)
	m.SetValidateParents(true)
	srv, err := m.DriveService(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	uploads := 0
	m.SetOnRequest(func(ep simulation.Endpoint, r *http.Request) {
		if ep != simulation.EndpointUploadCreate {
			return
		}
		uploads++         // one worker: requests are sequential
		if uploads == 3 { // someone deletes the target folder mid-job
			found, _ := m.FindPath("/job/d000")
			if len(found) != 1 {
				t.Errorf("precondition: /job/d000 exists (%d)", len(found))
				return
			}
			if err := srv.Files.Delete(found[0].ID).Do(); err != nil {
				t.Errorf("external delete: %v", err)
			}
		}
	})
	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, g, "/", ConflictOverwrite, 1, 20*time.Second,
		func(e *TransferEngine) { e.SetCleanupEmptyCreatedDirs(false) })
	t.Logf("errors=%v", res.Finish.Errors)
	found, _ := m.FindPath("/job/d000")
	if len(found) != 1 {
		t.Fatalf("/job/d000 live folders = %d, want exactly 1 (recreated once, no duplicate)", len(found))
	}
	n, _ := driveFilesUnder(m, "/job/d000")
	// files 1-2 went into the deleted folder, file 3 hit the 404; 4..6 must
	// land in the recreated folder.
	if n != nFiles-3 {
		t.Fatalf("files in recreated folder = %d, want %d", n, nFiles-3)
	}
	if len(res.Finish.Errors) != 1 {
		t.Fatalf("errors = %d (%v), want 1", len(res.Finish.Errors), res.Finish.Errors)
	}
}
