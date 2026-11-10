package ncommander

// WP5 (docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md §4, F1/F2):
//
//   - the engine ensures each target folder once per job (job-scoped index,
//     single flight, ancestors marked, failures not cached), whatever the
//     target FileSource is;
//   - FTP folder creation tells "already exists" apart from "permission
//     denied / transient" and no longer swallows the latter;
//   - the Drive folder index does not expire while a job is active (no
//     periodic re-listing in long jobs); idle browsing keeps the 10 min TTL.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/textproto"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/test/simulation"
	"gdrive_mirror_wails/test/simulation/testutil"
	"google.golang.org/api/googleapi"
)

// --------------------------------------------------------------------------
// Engine: ensureTargetDir
// --------------------------------------------------------------------------

func TestEngine_EnsureTargetDir_CountsPerDir(t *testing.T) {
	t.Run("5000_files_500_folders", func(t *testing.T) {
		const (
			nFiles   = 5000
			nFolders = 500
			depth    = 5
		)
		base := t.TempDir()
		tree := buildLocalTree(t, filepath.Join(base, "src"), "job", nFiles, nFolders, depth)
		tgtDir := filepath.Join(base, "tgt")
		if err := os.MkdirAll(tgtDir, 0o755); err != nil {
			t.Fatal(err)
		}
		tgt := NewCountingSource(NewLocalFileSource())

		res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, tgt.AsFileSource(), tgtDir,
			ConflictOverwrite, 8, 2*time.Minute, nil)
		if len(res.Finish.Errors) > 0 {
			t.Fatalf("job errors (%d): %v", len(res.Finish.Errors), res.Finish.Errors[:min(5, len(res.Finish.Errors))])
		}
		got := tgt.Count(CallCreateDirectory)
		distinct := len(tgt.DistinctPaths(CallCreateDirectory))
		t.Logf("files=%d folders=%d depth=%d -> CreateDirectory=%d (distinct %d), Stat=%d, Upload=%d, target calls=%d",
			nFiles, nFolders, depth, got, distinct, tgt.Count(CallStat), tgt.Count(CallUpload), tgt.Total())

		if tgt.SuccessfulUploads() != nFiles {
			t.Fatalf("uploads = %d, want %d", tgt.SuccessfulUploads(), nFiles)
		}
		// Every file folder is a leaf, so exactly one call per folder; the
		// lvlK parents and the job root are created implicitly (recursive
		// CreateDirectory) and never asked for separately.
		if got != nFolders {
			t.Fatalf("CreateDirectory = %d, want %d (one per folder, not one per file)", got, nFolders)
		}
		if distinct != int(got) {
			t.Fatalf("a folder was ensured twice: %d calls for %d distinct paths", got, distinct)
		}
	})

	t.Run("deep_path_marks_ancestors", func(t *testing.T) {
		// job/a/b/c/deep.txt is scanned (and, with one worker, ensured) before
		// job/a/z.txt and job/a/b/y.txt: ensuring job/a/b/c must also mark
		// job/a/b and job/a as guaranteed.
		base := t.TempDir()
		root := filepath.Join(base, "src", "job")
		for _, f := range []string{"a/b/c/deep.txt", "a/b/y.txt", "a/z.txt"} {
			p := filepath.Join(root, filepath.FromSlash(f))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(f), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		tgtDir := filepath.Join(base, "tgt")
		if err := os.MkdirAll(tgtDir, 0o755); err != nil {
			t.Fatal(err)
		}
		tgt := NewCountingSource(NewLocalFileSource())
		res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{root}, tgt.AsFileSource(), tgtDir,
			ConflictOverwrite, 1, 30*time.Second, nil)
		if len(res.Finish.Errors) > 0 {
			t.Fatalf("job errors: %v", res.Finish.Errors)
		}
		paths := tgt.Paths(CallCreateDirectory)
		t.Logf("CreateDirectory paths: %v", paths)
		want := filepath.Join(tgtDir, "job", "a", "b", "c")
		if len(paths) != 1 || paths[0] != want {
			t.Fatalf("CreateDirectory paths = %v, want only [%s]", paths, want)
		}
		for _, f := range []string{"a/b/c/deep.txt", "a/b/y.txt", "a/z.txt"} {
			if _, err := os.Stat(filepath.Join(tgtDir, "job", filepath.FromSlash(f))); err != nil {
				t.Fatalf("missing %s: %v", f, err)
			}
		}
	})
}

func TestEngine_EnsureTargetDir_ConcurrentWorkersSingleCall(t *testing.T) {
	const (
		nFiles  = 64
		workers = 16
	)
	base := t.TempDir()
	tree := buildLocalTree(t, filepath.Join(base, "src"), "job", nFiles, 1, 1)
	tgtDir := filepath.Join(base, "tgt")
	if err := os.MkdirAll(tgtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tgt := NewCountingSource(NewLocalFileSource())
	// A slow CreateDirectory keeps the first ensure in flight while the other
	// 15 workers pick up files of the same folder.
	tgt.SetLatency(CallCreateDirectory, 50*time.Millisecond)

	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, tgt.AsFileSource(), tgtDir,
		ConflictOverwrite, workers, 30*time.Second, nil)
	if len(res.Finish.Errors) > 0 {
		t.Fatalf("job errors: %v", res.Finish.Errors)
	}
	if got := tgt.Count(CallCreateDirectory); got != 1 {
		t.Fatalf("CreateDirectory = %d with %d workers on one folder, want 1", got, workers)
	}
	if tgt.SuccessfulUploads() != nFiles {
		t.Fatalf("uploads = %d, want %d", tgt.SuccessfulUploads(), nFiles)
	}
}

func TestEngine_EnsureTargetDir_FailureNotCached(t *testing.T) {
	t.Run("transient_failure_then_retry", func(t *testing.T) {
		base := t.TempDir()
		tree := buildLocalTree(t, filepath.Join(base, "src"), "job", 3, 1, 1)
		tgtDir := filepath.Join(base, "tgt")
		if err := os.MkdirAll(tgtDir, 0o755); err != nil {
			t.Fatal(err)
		}
		tgt := NewCountingSource(NewLocalFileSource())
		var mu sync.Mutex
		failed := 0
		tgt.SetFailFunc(func(m CountingMethod, p string) error {
			if m != CallCreateDirectory {
				return nil
			}
			mu.Lock()
			defer mu.Unlock()
			if failed == 0 {
				failed++
				return errors.New("injected transient mkdir failure")
			}
			return nil
		})

		res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, tgt.AsFileSource(), tgtDir,
			ConflictOverwrite, 1, 30*time.Second, nil)
		t.Logf("errors=%v CreateDirectory=%d uploads=%d", res.Finish.Errors, tgt.Count(CallCreateDirectory), tgt.SuccessfulUploads())

		// First file fails on the folder; the failure is not remembered, so
		// the second file ensures again (and succeeds), the third reuses it.
		if len(res.Finish.Errors) != 1 || !strings.Contains(res.Finish.Errors[0], "hedef klasör oluşturulamadı") {
			t.Fatalf("errors = %v, want exactly one folder error", res.Finish.Errors)
		}
		if got := tgt.Count(CallCreateDirectory); got != 2 {
			t.Fatalf("CreateDirectory = %d, want 2 (failed + retried once)", got)
		}
		if tgt.SuccessfulUploads() != 2 {
			t.Fatalf("uploads = %d, want 2", tgt.SuccessfulUploads())
		}
		if res.Events["nc:job_halted"] != 0 {
			t.Fatal("a transient folder error must not halt the job")
		}
	})

	t.Run("permanent_class_halts_job", func(t *testing.T) {
		// The folder error goes through the WP1 classification like any other
		// task error: Drive full while creating the folder halts the job.
		base := t.TempDir()
		tree := buildLocalTree(t, filepath.Join(base, "src"), "job", 20, 2, 1)
		tgtDir := filepath.Join(base, "tgt")
		if err := os.MkdirAll(tgtDir, 0o755); err != nil {
			t.Fatal(err)
		}
		tgt := NewCountingSource(NewLocalFileSource())
		tgt.SetFailFunc(func(m CountingMethod, p string) error {
			if m == CallCreateDirectory {
				return &googleapi.Error{Code: 403, Message: "The user's Drive storage quota has been exceeded.",
					Errors: []googleapi.ErrorItem{{Reason: testutil.ReasonStorageQuotaExceeded}}}
			}
			return nil
		})
		res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, tgt.AsFileSource(), tgtDir,
			ConflictOverwrite, 2, 30*time.Second, nil)
		if res.Finish.HaltCode != "storage_full" || res.Events["nc:job_halted"] != 1 {
			t.Fatalf("halt=%q events=%v errors=%v", res.Finish.HaltCode, res.Events, res.Finish.Errors)
		}
		if tgt.SuccessfulUploads() != 0 {
			t.Fatalf("uploads = %d, want 0", tgt.SuccessfulUploads())
		}
	})
}

// --------------------------------------------------------------------------
// Drive: job-scoped index (no TTL expiry while a job is active)
// --------------------------------------------------------------------------

func TestGDrive_JobScopePinsIndexAgainstTTL(t *testing.T) {
	ctx := context.Background()
	g, m := newMockDriveSource(t, false)
	m.AddFolder("root", "Target")
	fc := testutil.NewFakeClock(time.Time{})
	g.now = fc.Now

	end := g.BeginJobScope()
	if err := g.CreateDirectory(ctx, "/Target/a/b"); err != nil {
		t.Fatal(err)
	}
	if err := g.CreateDirectory(ctx, "/Target/a/c"); err != nil {
		t.Fatal(err)
	}
	if err := g.Upload(ctx, strings.NewReader("one"), "/Target/a/b/f1.txt", 3, nil, nil); err != nil {
		t.Fatal(err)
	}

	work := func(round int) {
		t.Helper()
		for _, d := range []string{"/Target", "/Target/a", "/Target/a/b", "/Target/a/c"} {
			if err := g.CreateDirectory(ctx, d); err != nil {
				t.Fatalf("round %d: CreateDirectory(%s): %v", round, d, err)
			}
		}
		if _, err := g.Stat(ctx, "/Target/a/b/f1.txt"); err != nil {
			t.Fatalf("round %d: Stat f1: %v", round, err)
		}
		if _, err := g.Stat(ctx, "/Target/a/c/absent.txt"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("round %d: Stat absent: %v", round, err)
		}
		name := fmt.Sprintf("/Target/a/c/r%d.txt", round)
		if err := g.Upload(ctx, strings.NewReader("x"), name, 1, nil, nil); err != nil {
			t.Fatalf("round %d: Upload: %v", round, err)
		}
	}

	// Long job: the clock passes the 10 min TTL several times.
	m.ResetCounters()
	for round := 1; round <= 4; round++ {
		fc.Advance(11 * time.Minute)
		work(round)
	}
	lists, creates := m.Calls(simulation.EndpointFilesList), m.Calls(simulation.EndpointFilesCreate)
	t.Logf("active job, 44 min of fake time: HTTP %v", m.CallCounts())
	if lists != 0 || creates != 0 {
		t.Fatalf("active job: files.list=%d files.create=%d after TTL expiries, want 0 and 0", lists, creates)
	}

	// Job over: the TTL applies again.
	end()
	end() // idempotent
	m.ResetCounters()
	fc.Advance(11 * time.Minute)
	if _, err := g.Stat(ctx, "/Target/a/b/f1.txt"); err != nil {
		t.Fatal(err)
	}
	if m.Calls(simulation.EndpointFilesList) == 0 {
		t.Fatalf("idle after the job: stale index must be re-listed, HTTP %v", m.CallCounts())
	}

	// A later job does not inherit the previous job's pins.
	fc.Advance(11 * time.Minute)
	end2 := g.BeginJobScope()
	defer end2()
	m.ResetCounters()
	if _, err := g.Stat(ctx, "/Target/a/b/f1.txt"); err != nil {
		t.Fatal(err)
	}
	if m.Calls(simulation.EndpointFilesList) == 0 {
		t.Fatalf("new job: entries stale before it began must be refreshed, HTTP %v", m.CallCounts())
	}
}

func TestGDrive_IdleBrowsingKeepsTTL(t *testing.T) {
	ctx := context.Background()
	g, m := newMockDriveSource(t, false)
	m.AddFolder("root", "Browse")
	fc := testutil.NewFakeClock(time.Time{})
	g.now = fc.Now

	if _, err := g.List(ctx, "/Browse"); err != nil {
		t.Fatal(err)
	}
	m.ResetCounters()
	fc.Advance(9 * time.Minute)
	if _, err := g.Stat(ctx, "/Browse/x.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat: %v", err)
	}
	if n := m.Calls(simulation.EndpointFilesList); n != 0 {
		t.Fatalf("within TTL: files.list = %d, want 0", n)
	}
	fc.Advance(2 * time.Minute)
	if _, err := g.Stat(ctx, "/Browse/x.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat: %v", err)
	}
	if n := m.Calls(simulation.EndpointFilesList); n == 0 {
		t.Fatal("after TTL: the index must be refreshed")
	}
}

// The engine opens the job scope on its Drive target: a job during which the
// clock passes the TTL many times issues no extra folder lookups/listings.
func TestEngine_DriveTarget_NoRelistingDuringLongJob(t *testing.T) {
	const (
		nFiles   = 40
		nFolders = 4
	)
	base := t.TempDir()
	tree := buildLocalTree(t, base, "job", nFiles, nFolders, 1)
	g, m := newMockDriveSource(t, false)
	m.AddFolder("root", "Target")
	fc := testutil.NewFakeClock(time.Time{})
	g.now = fc.Now
	// Every upload "takes" 11 minutes of fake time.
	m.SetOnRequest(func(ep simulation.Endpoint, r *http.Request) {
		if ep == simulation.EndpointUploadCreate {
			fc.Advance(11 * time.Minute)
		}
	})

	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, g, "/Target",
		ConflictOverwrite, 4, 30*time.Second, nil)
	if len(res.Finish.Errors) > 0 {
		t.Fatalf("job errors: %v", res.Finish.Errors)
	}
	counts := m.CallCounts()
	t.Logf("files=%d folders=%d, %d x 11 min fake time: HTTP %v", nFiles, nFolders, nFiles, counts)
	// Same as a short job (TestEngine_CallsCreateDirectoryPerFolder):
	// lookups of /Target and /Target/job only.
	if got := counts[simulation.EndpointFilesList]; got != 2 {
		t.Fatalf("files.list = %d, want 2 (no periodic re-listing)", got)
	}
	if got := counts[simulation.EndpointFilesCreate]; got != int64(nFolders+1) {
		t.Fatalf("folder creates = %d, want %d", got, nFolders+1)
	}
	if d := m.DuplicateNames(); len(d) != 0 {
		t.Fatalf("duplicates: %v", d)
	}
}

// --------------------------------------------------------------------------
// FTP: createDirRecursive error handling
// --------------------------------------------------------------------------

// fakeFTPDirClient models an FTP server's directory namespace.
type fakeFTPDirClient struct {
	dirs      map[string]bool // existing directories ("/" implied)
	denied    map[string]bool // MKD here -> 550 Permission denied
	transient map[string]int  // MKD here -> this 4xx code
	existCode int             // reply code for MKD on an existing dir (default 550)
	failCWD   map[string]bool // CWD here fails even if the dir exists
	// mkdExistOK: MKD on an existing dir replies success (some cloud/S3
	// gateway FTP servers do this).
	mkdExistOK bool
	mkd, cwd   []string // calls, in order
	errs       map[string]*textproto.Error
}

func newFakeFTP(existing ...string) *fakeFTPDirClient {
	f := &fakeFTPDirClient{dirs: map[string]bool{"/": true}, denied: map[string]bool{}, transient: map[string]int{}, failCWD: map[string]bool{}}
	for _, d := range existing {
		for p := d; p != "/"; p = path.Dir(p) {
			f.dirs[p] = true
		}
	}
	return f
}

func (f *fakeFTPDirClient) MakeDir(p string) error {
	f.mkd = append(f.mkd, p)
	if code, ok := f.transient[p]; ok {
		return &textproto.Error{Code: code, Msg: "Requested file action not taken"}
	}
	if f.denied[p] {
		return &textproto.Error{Code: 550, Msg: p + ": Permission denied"}
	}
	if f.dirs[p] && f.mkdExistOK {
		return nil
	}
	if f.dirs[p] {
		code := f.existCode
		if code == 0 {
			code = 550
		}
		return &textproto.Error{Code: code, Msg: p + ": File exists"}
	}
	if !f.dirs[path.Dir(p)] {
		return &textproto.Error{Code: 550, Msg: p + ": No such file or directory"}
	}
	f.dirs[p] = true
	return nil
}

func (f *fakeFTPDirClient) ChangeDir(p string) error {
	f.cwd = append(f.cwd, p)
	if f.dirs[p] && !f.failCWD[p] {
		return nil
	}
	return &textproto.Error{Code: 550, Msg: p + ": No such file or directory"}
}

func TestFTP_CreateDirRecursive_ErrorClasses(t *testing.T) {
	src := NewFTPFileSource(config.RemoteServerProfile{Host: "127.0.0.1"})

	t.Run("new_leaf_under_existing_parent_one_mkd", func(t *testing.T) {
		f := newFakeFTP("/srv/data/job")
		if err := src.createDirRecursive(f, "/srv/data/job/new"); err != nil {
			t.Fatal(err)
		}
		if !f.dirs["/srv/data/job/new"] {
			t.Fatal("not created")
		}
		if len(f.mkd) != 1 || len(f.cwd) != 0 {
			t.Fatalf("MKD=%v CWD=%v, want a single MKD", f.mkd, f.cwd)
		}
	})

	t.Run("missing_parents_created", func(t *testing.T) {
		f := newFakeFTP("/srv")
		if err := src.createDirRecursive(f, "/srv/a/b/c"); err != nil {
			t.Fatal(err)
		}
		for _, d := range []string{"/srv/a", "/srv/a/b", "/srv/a/b/c"} {
			if !f.dirs[d] {
				t.Fatalf("%s not created (MKD=%v)", d, f.mkd)
			}
		}
	})

	for _, code := range []int{550, 521} {
		t.Run(fmt.Sprintf("already_exists_%d_is_success", code), func(t *testing.T) {
			f := newFakeFTP("/srv/a/b")
			f.existCode = code
			if err := src.createDirRecursive(f, "/srv/a/b"); err != nil {
				t.Fatalf("existing dir: %v", err)
			}
			if len(f.cwd) != 1 {
				t.Fatalf("existence must be confirmed (CWD), got CWD=%v", f.cwd)
			}
		})
	}

	t.Run("permission_denied_is_returned", func(t *testing.T) {
		f := newFakeFTP("/srv/ro")
		f.denied["/srv/ro/new"] = true
		err := src.createDirRecursive(f, "/srv/ro/new/deeper")
		if err == nil {
			t.Fatalf("permission denied was swallowed (MKD=%v)", f.mkd)
		}
		var tp *textproto.Error
		if !errors.As(err, &tp) || tp.Code != 550 || !strings.Contains(err.Error(), "Permission denied") {
			t.Fatalf("want the 550 reply wrapped, got %v", err)
		}
		if f.dirs["/srv/ro/new/deeper"] {
			t.Fatal("must not continue below a failed level")
		}
	})

	t.Run("transient_error_is_returned", func(t *testing.T) {
		for _, code := range []int{421, 450, 451} {
			f := newFakeFTP("/srv")
			f.transient["/srv/x"] = code
			err := src.createDirRecursive(f, "/srv/x")
			var tp *textproto.Error
			if err == nil || !errors.As(err, &tp) || tp.Code != code {
				t.Fatalf("code %d: want the reply returned, got %v", code, err)
			}
		}
	})

	t.Run("exists_reply_but_not_a_dir_is_error", func(t *testing.T) {
		// 550 on MKD and CWD also fails (e.g. a file with that name):
		// not "already exists", so it must not pass silently.
		f := newFakeFTP("/srv/a")
		f.failCWD["/srv/a"] = true
		if err := src.createDirRecursive(f, "/srv/a"); err == nil {
			t.Fatal("unconfirmed existence was treated as success")
		}
	})
}

// Upload stores first and creates the parent only when the store fails
// before the source was read (WP5: no per-file MKD).
func TestStorWithParentFallback(t *testing.T) {
	storeErr := &textproto.Error{Code: 553, Msg: "Could not create file."}
	t.Run("store_ok_no_mkdir", func(t *testing.T) {
		ensured := 0
		err := storWithParentFallback(func() error { return nil }, func() bool { return false }, func() error { ensured++; return nil })
		if err != nil || ensured != 0 {
			t.Fatalf("err=%v ensured=%d", err, ensured)
		}
	})
	t.Run("missing_parent_created_and_retried", func(t *testing.T) {
		calls, ensured := 0, 0
		err := storWithParentFallback(func() error {
			calls++
			if ensured == 0 {
				return storeErr
			}
			return nil
		}, func() bool { return false }, func() error { ensured++; return nil })
		if err != nil || calls != 2 || ensured != 1 {
			t.Fatalf("err=%v calls=%d ensured=%d", err, calls, ensured)
		}
	})
	t.Run("consumed_source_not_retried", func(t *testing.T) {
		calls, ensured := 0, 0
		err := storWithParentFallback(func() error { calls++; return storeErr }, func() bool { return true }, func() error { ensured++; return nil })
		if !errors.Is(err, storeErr) || calls != 1 || ensured != 0 {
			t.Fatalf("err=%v calls=%d ensured=%d", err, calls, ensured)
		}
	})
	t.Run("ensure_fails_original_error_kept", func(t *testing.T) {
		ensErr := errors.New("mkdir denied")
		err := storWithParentFallback(func() error { return storeErr }, func() bool { return false }, func() error { return ensErr })
		if !errors.Is(err, storeErr) || !errors.Is(err, ensErr) {
			t.Fatalf("err=%v, want both errors", err)
		}
	})
}

// --------------------------------------------------------------------------
// SFTP: Upload into a missing folder still works without a per-file MkdirAll.
// --------------------------------------------------------------------------

func TestSFTP_UploadCreatesMissingParentLazily(t *testing.T) {
	src := startTestSFTPServer(t)
	dir := t.TempDir()
	ctx := context.Background()
	target := path.Join(filepath.ToSlash(dir), "new", "deeper", "f.txt")
	if err := src.Upload(ctx, strings.NewReader("hello"), target, 5, nil, nil); err != nil {
		t.Fatalf("upload into missing folder: %v", err)
	}
	b, err := os.ReadFile(filepath.FromSlash(target))
	if err != nil || string(b) != "hello" {
		t.Fatalf("content=%q err=%v", b, err)
	}
	// Existing folder: plain upload.
	if err := src.Upload(ctx, strings.NewReader("again"), path.Join(filepath.ToSlash(dir), "new", "g.txt"), 5, nil, nil); err != nil {
		t.Fatal(err)
	}
	// Folder creation errors are not swallowed: a file in the way.
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := src.Upload(ctx, strings.NewReader("x"), path.Join(filepath.ToSlash(blocker), "f.txt"), 1, nil, nil); err == nil {
		t.Fatal("upload below a regular file must fail")
	}
	if err := src.CreateDirectory(ctx, path.Join(filepath.ToSlash(blocker), "sub")); err == nil {
		t.Fatal("CreateDirectory below a regular file must fail")
	}
}

// --------------------------------------------------------------------------
// jobTargetDirs unit tests
// --------------------------------------------------------------------------

func TestJobTargetDirs_Unit(t *testing.T) {
	ctx := context.Background()
	newTarget := func() *CountingSource {
		return NewCountingSource(&mockFileSource{kind: SourceSFTP})
	}

	t.Run("ancestors_marked_and_snapshot_for_wp7", func(t *testing.T) {
		tgt := newTarget()
		d := newJobTargetDirs(SourceSFTP)
		for _, p := range []string{"/srv/job/a/b/c", "/srv/job/a/b", "/srv/job/a", "/srv/job/a/b/c/", "/srv//job/a/b/c"} {
			if err := d.ensure(ctx, tgt, p); err != nil {
				t.Fatal(err)
			}
		}
		if got := tgt.Count(CallCreateDirectory); got != 1 {
			t.Fatalf("CreateDirectory = %d (%v), want 1", got, tgt.Paths(CallCreateDirectory))
		}
		snap := d.snapshot()
		want := []EnsuredTargetDir{
			{"/srv/job/a/b/c", dirOriginEnsured},
			{"/srv/job/a/b", dirOriginImplied},
			{"/srv/job/a", dirOriginImplied},
			{"/srv/job", dirOriginImplied},
			{"/srv", dirOriginImplied},
			{"/", dirOriginImplied}, // root included: CreateDirectory("/") is never needed
		}
		if fmt.Sprint(snap) != fmt.Sprint(want) {
			t.Fatalf("snapshot = %v, want %v (deepest first)", snap, want)
		}
		// A sibling still needs its own call; its known ancestors do not.
		if err := d.ensure(ctx, tgt, "/srv/job/a/x"); err != nil {
			t.Fatal(err)
		}
		if got := tgt.Count(CallCreateDirectory); got != 2 {
			t.Fatalf("CreateDirectory = %d, want 2", got)
		}
	})

	t.Run("16_goroutines_one_call", func(t *testing.T) {
		tgt := newTarget()
		tgt.SetLatency(CallCreateDirectory, 30*time.Millisecond)
		d := newJobTargetDirs(SourceSFTP)
		var wg sync.WaitGroup
		errs := make(chan error, 16)
		start := make(chan struct{})
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				errs <- d.ensure(ctx, tgt, "/srv/same")
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		if got := tgt.Count(CallCreateDirectory); got != 1 {
			t.Fatalf("CreateDirectory = %d, want 1", got)
		}
	})

	t.Run("failure_shared_by_waiters_not_cached", func(t *testing.T) {
		tgt := newTarget()
		tgt.SetLatency(CallCreateDirectory, 30*time.Millisecond)
		boom := errors.New("boom")
		var mu sync.Mutex
		fail := true
		tgt.SetFailFunc(func(m CountingMethod, p string) error {
			mu.Lock()
			defer mu.Unlock()
			if fail {
				return boom
			}
			return nil
		})
		d := newJobTargetDirs(SourceSFTP)
		var wg sync.WaitGroup
		errs := make(chan error, 8)
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() { defer wg.Done(); errs <- d.ensure(ctx, tgt, "/srv/x/y") }()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if !errors.Is(err, boom) {
				t.Fatalf("waiter got %v, want the leader's error", err)
			}
		}
		if got := tgt.Count(CallCreateDirectory); got != 1 {
			t.Fatalf("CreateDirectory = %d, want 1 for 8 concurrent callers", got)
		}
		if len(d.snapshot()) != 0 {
			t.Fatalf("failed ensure left entries: %v", d.snapshot())
		}
		mu.Lock()
		fail = false
		mu.Unlock()
		if err := d.ensure(ctx, tgt, "/srv/x/y"); err != nil {
			t.Fatalf("retry: %v", err)
		}
		if got := tgt.Count(CallCreateDirectory); got != 2 {
			t.Fatalf("CreateDirectory = %d, want 2 (retried)", got)
		}
	})

	t.Run("cancelled_leader_waiter_retries", func(t *testing.T) {
		tgt := newTarget()
		tgt.SetLatency(CallCreateDirectory, 200*time.Millisecond)
		d := newJobTargetDirs(SourceSFTP)
		leaderCtx, cancel := context.WithCancel(ctx)
		leaderErr := make(chan error, 1)
		go func() { leaderErr <- d.ensure(leaderCtx, tgt, "/srv/c") }()
		for tgt.Count(CallCreateDirectory) == 0 {
			time.Sleep(time.Millisecond)
		}
		waiterErr := make(chan error, 1)
		go func() { waiterErr <- d.ensure(ctx, tgt, "/srv/c") }()
		time.Sleep(20 * time.Millisecond)
		cancel()
		if err := <-leaderErr; !errors.Is(err, context.Canceled) {
			t.Fatalf("leader: %v", err)
		}
		if err := <-waiterErr; err != nil {
			t.Fatalf("waiter with a live context must retry, got %v", err)
		}
	})

	t.Run("keys_per_kind", func(t *testing.T) {
		cases := []struct {
			kind FileSourceKind
			in   string
			want string
		}{
			{SourceGDrive, "Target/a/", "/Target/a"},
			{SourceGDrive, "\\Target\\a", "/Target/a"},
			{SourceFTP, "srv//a/./b", "/srv/a/b"},
			{SourceSFTP, "/srv/a/../b", "/srv/b"},
		}
		for _, c := range cases {
			if got := targetDirKey(c.kind, c.in); got != c.want {
				t.Errorf("targetDirKey(%s, %q) = %q, want %q", c.kind, c.in, got, c.want)
			}
		}
		if parentDirKey(SourceGDrive, "/") != "" || parentDirKey(SourceFTP, "/a") != "/" || parentDirKey(SourceGDrive, "id:xyz") != "" {
			t.Error("parentDirKey root handling")
		}
	})
}
