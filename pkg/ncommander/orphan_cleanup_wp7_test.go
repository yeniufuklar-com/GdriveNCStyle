package ncommander

// WP7 (docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md §4, F4, §8-D3):
// when a job ends cancelled, halted or with errors, the target folders THIS
// job created and that are still empty are removed again (deepest first;
// Drive: moved to the trash, never deleted permanently). Folders that existed
// before the job, folders that received a file, folders an empty-folder task
// (IsDir) created on purpose and the job's target root are never touched.

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation"
	"gdrive_mirror_wails/test/simulation/testutil"
)

var errInjectedUpload = errors.New("injected upload failure (test)")

// emptyDirsUnder returns every empty directory strictly below root (relative,
// slash separated, sorted).
func emptyDirsUnder(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() || p == root {
			return nil
		}
		ents, rErr := os.ReadDir(p)
		if rErr != nil {
			return rErr
		}
		if len(ents) == 0 {
			rel, _ := filepath.Rel(root, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	sort.Strings(out)
	return out
}

func filesUnder(t *testing.T, root string) int {
	t.Helper()
	n := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}

func mustDir(t *testing.T, p string) {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil || !fi.IsDir() {
		t.Fatalf("directory %s must exist: %v", p, err)
	}
}

func mustNotExist(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("%s must not exist (err=%v)", p, err)
	}
}

// failUploadsUnder fails every Upload whose target path contains one of the
// given path fragments (all uploads when none is given).
func failUploadsUnder(frags ...string) func(m CountingMethod, p string) error {
	return func(m CountingMethod, p string) error {
		if m != CallUpload {
			return nil
		}
		if len(frags) == 0 {
			return errInjectedUpload
		}
		sp := filepath.ToSlash(p)
		for _, f := range frags {
			if strings.Contains(sp, f) {
				return errInjectedUpload
			}
		}
		return nil
	}
}

// --------------------------------------------------------------------------
// Cancel half-way (local target)
// --------------------------------------------------------------------------

func TestWP7_CancelMidway_LocalTarget_NoCreatedEmptyDirLeft(t *testing.T) {
	base := t.TempDir()
	// 40 folders (nested up to 3 levels), 2 files each; slow uploads so the
	// cancel lands while many folders are already created but not filled.
	tree := buildLocalTree(t, filepath.Join(base, "src"), "job", 80, 40, 3)
	tgtDir := filepath.Join(base, "tgt")
	if err := os.MkdirAll(tgtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	preEmpty := filepath.Join(tgtDir, "pre_existing_empty")
	if err := os.MkdirAll(preEmpty, 0o755); err != nil {
		t.Fatal(err)
	}
	tgt := NewCountingSource(NewLocalFileSource())
	tgt.SetLatency(CallUpload, 15*time.Millisecond)

	var engine *TransferEngine
	var cancelOnce sync.Once
	var created atomic.Int64
	tgt.SetFailFunc(func(m CountingMethod, p string) error {
		if m == CallCreateDirectory && created.Add(1) == 12 {
			// Cancel while the job is running (from another goroutine, like the UI).
			cancelOnce.Do(func() { go engine.CancelAllJobs() })
		}
		return nil
	})
	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, tgt.AsFileSource(), tgtDir,
		ConflictOverwrite, 4, time.Minute, func(e *TransferEngine) { engine = e })

	if !res.Finish.Stopped {
		t.Fatalf("job must end stopped (cancelled), finish=%+v", res.Finish)
	}
	copied := filesUnder(t, tgtDir)
	t.Logf("cancelled: CreateDirectory=%d, files copied=%d/%d, RemoveEmptyDirectory=%d",
		tgt.Count(CallCreateDirectory), copied, tree.Files, tgt.Count(CallRemoveEmptyDirectory))
	if copied >= tree.Files {
		t.Fatalf("cancel landed too late (all %d files copied); test is vacuous", copied)
	}
	empty := emptyDirsUnder(t, tgtDir)
	if len(empty) != 1 || empty[0] != "pre_existing_empty" {
		t.Fatalf("empty dirs under target after cancel = %v, want only [pre_existing_empty]", empty)
	}
	mustDir(t, tgtDir)
}

// --------------------------------------------------------------------------
// All / some uploads fail (FAILED job, not halted)
// --------------------------------------------------------------------------

func TestWP7_AllUploadsFail_CreatedDirsRemoved_TargetRootKept(t *testing.T) {
	base := t.TempDir()
	tree := buildLocalTree(t, filepath.Join(base, "src"), "job", 12, 6, 3)
	tgtDir := filepath.Join(base, "tgt", "new_root") // does not exist yet: the job creates it
	tgt := NewCountingSource(NewLocalFileSource())
	tgt.SetFailFunc(failUploadsUnder())

	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, tgt.AsFileSource(), tgtDir,
		ConflictOverwrite, 3, time.Minute, nil)
	if len(res.Finish.Errors) == 0 || res.Finish.Stopped || res.Finish.HaltCode != "" {
		t.Fatalf("want a FAILED (not stopped, not halted) job, finish=%+v", res.Finish)
	}
	// The target root (the user's chosen folder) stays even though the job
	// created it and it is empty now.
	mustDir(t, tgtDir)
	mustNotExist(t, filepath.Join(tgtDir, "job"))
	if got := emptyDirsUnder(t, tgtDir); len(got) != 0 {
		t.Fatalf("empty dirs left below target root: %v", got)
	}
}

func TestWP7_SomeUploadsFail_FilledDirsKept(t *testing.T) {
	base := t.TempDir()
	tree := buildLocalTree(t, filepath.Join(base, "src"), "job", 12, 6, 1) // job/d000..d005, 2 files each
	tgtDir := filepath.Join(base, "tgt")
	if err := os.MkdirAll(tgtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tgt := NewCountingSource(NewLocalFileSource())
	// Everything fails except the uploads into d001.
	tgt.SetFailFunc(func(m CountingMethod, p string) error {
		if m == CallUpload && !strings.Contains(filepath.ToSlash(p), "/job/d001/") {
			return errInjectedUpload
		}
		return nil
	})
	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, tgt.AsFileSource(), tgtDir,
		ConflictOverwrite, 3, time.Minute, nil)
	if len(res.Finish.Errors) == 0 {
		t.Fatalf("want errors, finish=%+v", res.Finish)
	}
	mustDir(t, filepath.Join(tgtDir, "job", "d001"))
	if n := filesUnder(t, filepath.Join(tgtDir, "job", "d001")); n != 2 {
		t.Fatalf("d001 files = %d, want 2", n)
	}
	for _, d := range []string{"d000", "d002", "d003", "d004", "d005"} {
		mustNotExist(t, filepath.Join(tgtDir, "job", d))
	}
	if got := emptyDirsUnder(t, tgtDir); len(got) != 0 {
		t.Fatalf("empty dirs left: %v", got)
	}
}

// --------------------------------------------------------------------------
// Folders that existed before the job are never removed
// --------------------------------------------------------------------------

func TestWP7_PreExistingEmptyDirsKept(t *testing.T) {
	base := t.TempDir()
	tree := buildLocalTree(t, filepath.Join(base, "src"), "job", 8, 4, 1) // job/d000..d003
	tgtDir := filepath.Join(base, "tgt")
	// job/ and job/d000 exist (empty) before the job; d001..d003 do not.
	if err := os.MkdirAll(filepath.Join(tgtDir, "job", "d000"), 0o755); err != nil {
		t.Fatal(err)
	}
	tgt := NewCountingSource(NewLocalFileSource())
	tgt.SetFailFunc(failUploadsUnder())

	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, tgt.AsFileSource(), tgtDir,
		ConflictOverwrite, 3, time.Minute, nil)
	if len(res.Finish.Errors) == 0 {
		t.Fatalf("want errors, finish=%+v", res.Finish)
	}
	mustDir(t, filepath.Join(tgtDir, "job"))
	mustDir(t, filepath.Join(tgtDir, "job", "d000"))
	for _, d := range []string{"d001", "d002", "d003"} {
		mustNotExist(t, filepath.Join(tgtDir, "job", d))
	}
}

// --------------------------------------------------------------------------
// A folder that is no longer empty when cleanup reaches it is kept
// --------------------------------------------------------------------------

func TestWP7_DirFilledByOthersDuringCleanupKept(t *testing.T) {
	base := t.TempDir()
	tree := buildLocalTree(t, filepath.Join(base, "src"), "job", 6, 3, 1) // job/d000..d002
	tgtDir := filepath.Join(base, "tgt")
	if err := os.MkdirAll(tgtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tgt := NewCountingSource(NewLocalFileSource())
	var mu sync.Mutex
	failing := true
	tgt.SetFailFunc(func(m CountingMethod, p string) error {
		mu.Lock()
		defer mu.Unlock()
		if m == CallUpload && failing {
			return errInjectedUpload
		}
		sp := filepath.ToSlash(p)
		// Another process drops a file into d000 right before the emptiness
		// check, and into d001 between the check and the removal.
		if m == CallList && strings.HasSuffix(sp, "/job/d000") {
			_ = os.WriteFile(filepath.Join(p, "foreign_a.txt"), []byte("a"), 0o644)
		}
		if m == CallRemoveEmptyDirectory && strings.HasSuffix(sp, "/job/d001") {
			_ = os.WriteFile(filepath.Join(p, "foreign_b.txt"), []byte("b"), 0o644)
		}
		return nil
	})
	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, tgt.AsFileSource(), tgtDir,
		ConflictOverwrite, 2, time.Minute, nil)
	if len(res.Finish.Errors) == 0 {
		t.Fatalf("want errors, finish=%+v", res.Finish)
	}
	mustDir(t, filepath.Join(tgtDir, "job", "d000"))
	mustDir(t, filepath.Join(tgtDir, "job", "d001"))
	mustNotExist(t, filepath.Join(tgtDir, "job", "d002"))
	if _, err := os.Stat(filepath.Join(tgtDir, "job", "d000", "foreign_a.txt")); err != nil {
		t.Fatalf("foreign file a lost: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tgtDir, "job", "d001", "foreign_b.txt")); err != nil {
		t.Fatalf("foreign file b lost: %v", err)
	}
}

// --------------------------------------------------------------------------
// Empty-folder tasks (IsDir) create folders on purpose: never cleaned
// --------------------------------------------------------------------------

func TestWP7_EmptyFolderTaskDirKeptOnFailedJob(t *testing.T) {
	base := t.TempDir()
	srcRoot := filepath.Join(base, "src", "job")
	if err := os.MkdirAll(filepath.Join(srcRoot, "empty_src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(srcRoot, "full"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcRoot, "full", "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	tgtDir := filepath.Join(base, "tgt")
	if err := os.MkdirAll(tgtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tgt := NewCountingSource(NewLocalFileSource())
	tgt.SetFailFunc(failUploadsUnder())
	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{srcRoot}, tgt.AsFileSource(), tgtDir,
		ConflictOverwrite, 2, time.Minute, nil)
	if len(res.Finish.Errors) == 0 {
		t.Fatalf("want errors, finish=%+v", res.Finish)
	}
	mustDir(t, filepath.Join(tgtDir, "job", "empty_src")) // mirrors an empty source folder
	mustNotExist(t, filepath.Join(tgtDir, "job", "full")) // created for a file that failed
}

// --------------------------------------------------------------------------
// Move: a failed move removes only target-side orphans; the source is intact
// --------------------------------------------------------------------------

func TestWP7_FailedMove_SourceUntouched_TargetOrphansRemoved(t *testing.T) {
	base := t.TempDir()
	tree := buildLocalTree(t, filepath.Join(base, "src"), "job", 6, 3, 2)
	tgtDir := filepath.Join(base, "tgt")
	if err := os.MkdirAll(tgtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tgt := NewCountingSource(NewLocalFileSource())
	tgt.SetFailFunc(failUploadsUnder())
	res := runEngineCopy(t, OpMove, NewLocalFileSource(), []string{tree.Root}, tgt.AsFileSource(), tgtDir,
		ConflictOverwrite, 2, time.Minute, nil)
	if len(res.Finish.Errors) == 0 {
		t.Fatalf("want errors, finish=%+v", res.Finish)
	}
	if n := filesUnder(t, tree.Root); n != tree.Files {
		t.Fatalf("source files = %d, want all %d (failed move must not touch the source)", n, tree.Files)
	}
	mustNotExist(t, filepath.Join(tgtDir, "job"))
}

// --------------------------------------------------------------------------
// Drive: halted job (Drive full) -> created folders go to the trash
// --------------------------------------------------------------------------

func TestWP7_Drive_StorageFullHalt_CreatedFoldersTrashedNotDeleted(t *testing.T) {
	tree := buildLocalTree(t, t.TempDir(), "job", 20, 4, 2)
	g, m := newMockDriveSource(t, false)
	keepID := m.AddFolder("root", "keep_empty") // existed before the job
	// Every upload -> 403 storageQuotaExceeded (fault, not SetStorageQuota:
	// the WP4 space guard would stop the job before it creates any folder).
	full := m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: testutil.ReasonStorageQuotaExceeded})

	run := runHaltJob(t, NewLocalFileSource(), []string{tree.Root}, g, "/", 3, 20*time.Second)
	assertHalt(t, run, "storage_full", "nc_halt_storage_full")

	if n := m.Calls(simulation.EndpointFilesDelete); n != 0 {
		t.Fatalf("files.delete calls = %d: orphan cleanup must use the trash, never delete permanently", n)
	}
	if found, _ := m.FindPath("/job"); len(found) != 0 {
		t.Fatalf("/job (created by the halted job, empty) must be in the trash")
	}
	if f, ok := m.GetFile(keepID); !ok || f.Trashed {
		t.Fatalf("pre-existing empty folder must not be touched (ok=%v)", ok)
	}
	trashed := 0
	for _, r := range m.Requests() {
		if r.Endpoint == simulation.EndpointFilesUpdate {
			trashed++
		}
	}
	if trashed == 0 {
		t.Fatal("no files.update (trash) request seen")
	}

	// Resume after space was freed: the job recreates its folders (the
	// source's folder cache must not point at the trashed ones).
	full.Disable()
	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, g, "/", ConflictOverwrite, 3, 20*time.Second, nil)
	if len(res.Finish.Errors) > 0 {
		t.Fatalf("resume errors: %v", res.Finish.Errors)
	}
	matches, ok := m.FindPath("/job")
	if !ok || len(matches) != 1 {
		t.Fatalf("/job after resume: ok=%v matches=%d", ok, len(matches))
	}
	uploaded := 0
	var walk func(id string)
	walk = func(id string) {
		for _, c := range m.Children(id) {
			if c.IsFolder() {
				walk(c.ID)
			} else {
				uploaded++
			}
		}
	}
	walk(matches[0].ID)
	if uploaded != tree.Files {
		t.Fatalf("files under live /job after resume = %d, want %d (uploaded into a trashed folder?)", uploaded, tree.Files)
	}
}

// --------------------------------------------------------------------------
// Setting off / completed job / untracked target: nothing is removed
// --------------------------------------------------------------------------

func TestWP7_SettingOff_NothingRemoved(t *testing.T) {
	base := t.TempDir()
	tree := buildLocalTree(t, filepath.Join(base, "src"), "job", 6, 3, 1)
	tgtDir := filepath.Join(base, "tgt")
	if err := os.MkdirAll(tgtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tgt := NewCountingSource(NewLocalFileSource())
	tgt.SetFailFunc(failUploadsUnder())
	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, tgt.AsFileSource(), tgtDir,
		ConflictOverwrite, 2, time.Minute, func(e *TransferEngine) {
			if !e.CleanupEmptyCreatedDirs() {
				t.Fatal("cleanup must default to ON (§8-D3)")
			}
			e.SetCleanupEmptyCreatedDirs(false)
		})
	if len(res.Finish.Errors) == 0 {
		t.Fatalf("want errors, finish=%+v", res.Finish)
	}
	for _, d := range []string{"d000", "d001", "d002"} {
		mustDir(t, filepath.Join(tgtDir, "job", d))
	}
	if n := tgt.Count(CallRemoveEmptyDirectory); n != 0 {
		t.Fatalf("RemoveEmptyDirectory calls = %d with the setting off, want 0", n)
	}
}

func TestWP7_Manager_SetCleanupEmptyCreatedDirs(t *testing.T) {
	m := NewManager(nil, nil, nil)
	if !m.transferEngine.CleanupEmptyCreatedDirs() {
		t.Fatal("default must be on")
	}
	m.SetCleanupEmptyCreatedDirs(false)
	if m.transferEngine.CleanupEmptyCreatedDirs() {
		t.Fatal("setter not applied")
	}
	m.SetCleanupEmptyCreatedDirs(true)
	if !m.transferEngine.CleanupEmptyCreatedDirs() {
		t.Fatal("setter not applied")
	}
	var nilM *Manager
	nilM.SetCleanupEmptyCreatedDirs(false) // must not panic
}

func TestWP7_CompletedJob_NoCleanup(t *testing.T) {
	base := t.TempDir()
	srcRoot := filepath.Join(base, "src", "job")
	for _, d := range []string{"empty_a", "empty_b/inner", "full"} {
		if err := os.MkdirAll(filepath.Join(srcRoot, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(srcRoot, "full", "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	tgtDir := filepath.Join(base, "tgt")
	if err := os.MkdirAll(tgtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tgt := NewCountingSource(NewLocalFileSource())
	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{srcRoot}, tgt.AsFileSource(), tgtDir,
		ConflictOverwrite, 2, time.Minute, nil)
	if len(res.Finish.Errors) > 0 || res.Finish.Stopped {
		t.Fatalf("want a completed job, finish=%+v", res.Finish)
	}
	mustDir(t, filepath.Join(tgtDir, "job", "empty_a"))
	mustDir(t, filepath.Join(tgtDir, "job", "empty_b", "inner"))
	if n := tgt.Count(CallRemoveEmptyDirectory) + tgt.Count(CallList); n != 0 {
		t.Fatalf("a completed job must not run the cleanup (RemoveEmptyDirectory+List = %d)", n)
	}
}

// untrackedSource hides every optional interface of the wrapped source.
type untrackedSource struct{ FileSource }

func TestWP7_UntrackedTarget_NothingRemoved(t *testing.T) {
	base := t.TempDir()
	tree := buildLocalTree(t, filepath.Join(base, "src"), "job", 4, 2, 1)
	tgtDir := filepath.Join(base, "tgt")
	if err := os.MkdirAll(tgtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	inner := NewCountingSource(NewLocalFileSource())
	inner.SetFailFunc(failUploadsUnder())
	res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, untrackedSource{inner}, tgtDir,
		ConflictOverwrite, 2, time.Minute, nil)
	if len(res.Finish.Errors) == 0 {
		t.Fatalf("want errors, finish=%+v", res.Finish)
	}
	// The source cannot say who created the folders: in doubt, keep them.
	mustDir(t, filepath.Join(tgtDir, "job", "d000"))
	mustDir(t, filepath.Join(tgtDir, "job", "d001"))
	if n := inner.Count(CallRemoveEmptyDirectory); n != 0 {
		t.Fatalf("RemoveEmptyDirectory calls = %d, want 0", n)
	}
}

// kindOverride reports another Kind (to model a Drive target without a
// trash-based cleaner).
type kindOverride struct {
	*CountingSource
	kind FileSourceKind
}

func (k kindOverride) Kind() FileSourceKind { return k.kind }

func TestWP7_DriveKindWithoutCleaner_NeverRemoves(t *testing.T) {
	tgt := kindOverride{NewCountingSource(newMemSource(SourceGDrive)), SourceGDrive}
	dirs := newJobTargetDirs(SourceGDrive)
	dirs.created[targetDirKey(SourceGDrive, "/root/a")] = CreatedDir{Path: "/root/a", ID: "x"}
	e := NewTransferEngine(nil, nil)
	e.cleanupOrphanTargetDirs(context.Background(), tgt, "/root", dirs)
	if n := tgt.Count(CallRemoveEmptyDirectory) + tgt.Count(CallDelete) + tgt.Count(CallList); n != 0 {
		t.Fatalf("Drive target without CreatedDirCleaner touched (%d calls); permanent delete risk", n)
	}
}

func TestWP7_Cleanup_StopsAfterRepeatedBackendErrors(t *testing.T) {
	base := t.TempDir()
	tgt := NewCountingSource(NewLocalFileSource())
	dirs := newJobTargetDirs(SourceLocal)
	for i := 0; i < 10; i++ {
		p := filepath.Join(base, "job", string(rune('a'+i)))
		if err := dirs.ensure(context.Background(), tgt, p); err != nil {
			t.Fatal(err)
		}
	}
	tgt.SetFailFunc(func(m CountingMethod, p string) error {
		if m == CallList {
			return errors.New("connection lost (test)")
		}
		return nil
	})
	NewTransferEngine(nil, nil).cleanupOrphanTargetDirs(context.Background(), tgt, base, dirs)
	if n := tgt.Count(CallList); n != maxOrphanCleanupFailuresInRow {
		t.Fatalf("emptiness checks = %d, want %d (stop after repeated failures)", n, maxOrphanCleanupFailuresInRow)
	}
	if n := tgt.Count(CallRemoveEmptyDirectory); n != 0 {
		t.Fatalf("removed %d folders whose emptiness check failed", n)
	}
	for i := 0; i < 10; i++ {
		mustDir(t, filepath.Join(base, "job", string(rune('a'+i))))
	}
}

// --------------------------------------------------------------------------
// Unit: candidates, target root, ordering
// --------------------------------------------------------------------------

func TestWP7_IsStrictlyBelowKey(t *testing.T) {
	cases := []struct {
		kind       FileSourceKind
		root, path string
		want       bool
	}{
		{SourceGDrive, "/", "/job", true},
		{SourceGDrive, "/", "/", false},
		{SourceGDrive, "/a", "/a", false},
		{SourceGDrive, "/a", "/a/b/c", true},
		{SourceGDrive, "/a", "/ab", false},
		{SourceGDrive, "/a/b", "/a", false},
		{SourceGDrive, "id:XYZ", "id:XYZ/sub", false}, // id targets: never cleaned
		{SourceFTP, "/", "/x", true},
		{SourceSFTP, "/srv", "/srv/x/y", true},
		{SourceSFTP, "/srv", "/srvx", false},
		{SourceLocal, filepath.Join(string(filepath.Separator), "t"), filepath.Join(string(filepath.Separator), "t", "x"), true},
		{SourceLocal, filepath.Join(string(filepath.Separator), "t"), filepath.Join(string(filepath.Separator), "t"), false},
		{SourceLocal, "", "/x", false},
	}
	for _, c := range cases {
		got := isStrictlyBelowKey(c.kind, targetDirKey(c.kind, c.root), targetDirKey(c.kind, c.path))
		if c.root == "" {
			got = isStrictlyBelowKey(c.kind, "", targetDirKey(c.kind, c.path))
		}
		if got != c.want {
			t.Errorf("%s: %q below %q = %v, want %v", c.kind, c.path, c.root, got, c.want)
		}
	}
}

// fakeTracker reports a fixed creation result.
type fakeTracker struct {
	*CountingSource
	created []CreatedDir
	err     error
}

func (f fakeTracker) CreateDirectoryTracked(ctx context.Context, p string) ([]CreatedDir, error) {
	return f.created, f.err
}

func TestWP7_JobTargetDirs_RecordsPartialCreationAndProtection(t *testing.T) {
	ctx := context.Background()
	failing := fakeTracker{NewCountingSource(newMemSource(SourceSFTP)),
		[]CreatedDir{{Path: "/t/a"}}, errors.New("mkdir /t/a/b: permission denied")}
	d := newJobTargetDirs(SourceSFTP)
	if err := d.ensure(ctx, failing, "/t/a/b"); err == nil {
		t.Fatal("want the error")
	}
	ok := fakeTracker{failing.CountingSource, []CreatedDir{{Path: "/t/x"}, {Path: "/t/x/y"}, {Path: "/t/x/y/z"}}, nil}
	if err := d.ensure(ctx, ok, "/t/x/y/z"); err != nil {
		t.Fatal(err)
	}
	d.protect("/t/x/y/z")
	var got []string
	for _, c := range d.cleanupCandidates() {
		got = append(got, c.Path)
	}
	want := []string{"/t/x/y", "/t/a", "/t/x"} // deepest first; protected one excluded
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("candidates = %v, want %v", got, want)
	}
}

// --------------------------------------------------------------------------
// Unit: "who created it" per source kind
// --------------------------------------------------------------------------

func createdPaths(cs []CreatedDir) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Path)
	}
	return out
}

func TestWP7_Local_CreateDirectoryTracked(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	src := NewLocalFileSource()
	if err := os.MkdirAll(filepath.Join(base, "pre"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := src.CreateDirectoryTracked(ctx, filepath.Join(base, "pre", "a", "b"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(base, "pre", "a"), filepath.Join(base, "pre", "a", "b")}
	if strings.Join(createdPaths(got), "|") != strings.Join(want, "|") {
		t.Fatalf("created = %v, want %v", createdPaths(got), want)
	}
	mustDir(t, filepath.Join(base, "pre", "a", "b"))
	// Existing: nothing reported.
	if got, err := src.CreateDirectoryTracked(ctx, filepath.Join(base, "pre", "a", "b")); err != nil || len(got) != 0 {
		t.Fatalf("existing dir: created=%v err=%v", got, err)
	}
	if got, err := src.CreateDirectoryTracked(ctx, filepath.Join(base, "pre")); err != nil || len(got) != 0 {
		t.Fatalf("existing dir: created=%v err=%v", got, err)
	}
	// A file in the way: error, nothing reported.
	blocker := filepath.Join(base, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := src.CreateDirectoryTracked(ctx, filepath.Join(blocker, "sub")); err == nil || len(got) != 0 {
		t.Fatalf("below a file: created=%v err=%v, want error and nothing", got, err)
	}
	// Concurrent creators of the same chain: each level reported exactly once.
	var mu sync.Mutex
	counts := map[string]int{}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			got, err := src.CreateDirectoryTracked(ctx, filepath.Join(base, "c", "d", "e", string(rune('p'+i))))
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			for _, c := range got {
				counts[c.Path]++
			}
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	for _, p := range []string{filepath.Join(base, "c"), filepath.Join(base, "c", "d"), filepath.Join(base, "c", "d", "e")} {
		if counts[p] != 1 {
			t.Fatalf("%s reported %d times by concurrent creators, want exactly 1 (%v)", p, counts[p], counts)
		}
	}
}

func TestWP7_FTP_EnsureDirTracked(t *testing.T) {
	collect := func(f *fakeFTPDirClient, dir string) ([]string, error) {
		var got []string
		err := ftpEnsureDirTracked(f, dir, func(p string) { got = append(got, p) })
		return got, err
	}
	t.Run("missing_parents_reported", func(t *testing.T) {
		f := newFakeFTP("/srv")
		got, err := collect(f, "/srv/a/b/c")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(got, ",") != "/srv/a,/srv/a/b,/srv/a/b/c" {
			t.Fatalf("created = %v", got)
		}
	})
	t.Run("existing_not_reported", func(t *testing.T) {
		f := newFakeFTP("/srv/a/b")
		got, err := collect(f, "/srv/a/b")
		if err != nil || len(got) != 0 {
			t.Fatalf("created = %v err=%v", got, err)
		}
		got, err = collect(f, "/srv/a/b/new")
		if err != nil || strings.Join(got, ",") != "/srv/a/b/new" {
			t.Fatalf("created = %v err=%v", got, err)
		}
	})
	t.Run("partial_creation_reported_with_error", func(t *testing.T) {
		f := newFakeFTP("/srv")
		f.denied["/srv/a/b"] = true
		got, err := collect(f, "/srv/a/b/c")
		if err == nil {
			t.Fatal("want permission error")
		}
		if strings.Join(got, ",") != "/srv/a" {
			t.Fatalf("created = %v, want [/srv/a]", got)
		}
	})
	t.Run("transient_error_nothing_reported", func(t *testing.T) {
		f := newFakeFTP("/srv")
		f.transient["/srv/x"] = 421
		got, err := collect(f, "/srv/x")
		if err == nil || len(got) != 0 {
			t.Fatalf("created = %v err=%v", got, err)
		}
	})
}

func TestWP7_SFTP_CreateDirectoryTracked(t *testing.T) {
	src := startTestSFTPServer(t)
	ctx := context.Background()
	dir := filepath.ToSlash(t.TempDir())
	got, err := src.CreateDirectoryTracked(ctx, dir+"/a/b")
	if err != nil {
		t.Fatal(err)
	}
	want := normalizeVirtualPath(dir) // SFTP form of a Windows path: "/C:/..."
	if strings.Join(createdPaths(got), ",") != want+"/a,"+want+"/a/b" {
		t.Fatalf("created = %v", createdPaths(got))
	}
	if got, err := src.CreateDirectoryTracked(ctx, dir+"/a/b"); err != nil || len(got) != 0 {
		t.Fatalf("existing: created=%v err=%v", got, err)
	}
	if got, err := src.CreateDirectoryTracked(ctx, dir); err != nil || len(got) != 0 {
		t.Fatalf("existing root: created=%v err=%v", got, err)
	}
	if err := os.WriteFile(filepath.Join(filepath.FromSlash(dir), "blocker"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := src.CreateDirectoryTracked(ctx, dir+"/blocker/sub"); err == nil || len(got) != 0 {
		t.Fatalf("below a file: created=%v err=%v", got, err)
	}

	// Engine-level cleanup on SFTP: RemoveEmptyDirectory after a live List.
	e := NewTransferEngine(nil, nil)
	dirs := newJobTargetDirs(SourceSFTP)
	if err := dirs.ensure(ctx, src, dir+"/job/x/y"); err != nil {
		t.Fatal(err)
	}
	if err := dirs.ensure(ctx, src, dir+"/job/full"); err != nil {
		t.Fatal(err)
	}
	if err := src.Upload(ctx, strings.NewReader("hi"), dir+"/job/full/f.txt", 2, nil, nil); err != nil {
		t.Fatal(err)
	}
	e.cleanupOrphanTargetDirs(ctx, src, dir, dirs)
	mustNotExist(t, filepath.FromSlash(dir+"/job/x"))
	mustDir(t, filepath.FromSlash(dir+"/job/full"))
	mustDir(t, filepath.FromSlash(dir))
}

func TestWP7_Drive_CreateDirectoryTrackedAndTrash(t *testing.T) {
	ctx := context.Background()
	g, m := newMockDriveSource(t, false)
	preID := m.AddFolder("root", "pre")

	got, err := g.CreateDirectoryTracked(ctx, "/pre/a/b")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(createdPaths(got), ",") != "/pre/a,/pre/a/b" {
		t.Fatalf("created = %v", createdPaths(got))
	}
	for _, c := range got {
		if f, ok := m.GetFile(c.ID); !ok || !f.IsFolder() {
			t.Fatalf("reported ID %s for %s is not a folder in Drive", c.ID, c.Path)
		}
	}
	if again, err := g.CreateDirectoryTracked(ctx, "/pre/a/b"); err != nil || len(again) != 0 {
		t.Fatalf("existing: created=%v err=%v", again, err)
	}
	if again, err := g.CreateDirectoryTracked(ctx, "/pre"); err != nil || len(again) != 0 {
		t.Fatalf("pre-existing: created=%v err=%v", again, err)
	}

	// Not empty -> ErrDirNotEmpty, nothing trashed.
	if err := g.Upload(ctx, strings.NewReader("x"), "/pre/a/b/f.txt", 1, nil, nil); err != nil {
		t.Fatal(err)
	}
	m.ResetCounters()
	if err := g.RemoveCreatedEmptyDirectory(ctx, got[0]); !errors.Is(err, ErrDirNotEmpty) {
		t.Fatalf("non-empty /pre/a: err=%v, want ErrDirNotEmpty", err)
	}
	if n := m.Calls(simulation.EndpointFilesUpdate, simulation.EndpointFilesDelete); n != 0 {
		t.Fatalf("non-empty folder modified (%d calls)", n)
	}
	// Empty -> trashed (files.update), never files.delete; cache dropped.
	b := got[1]
	for _, c := range m.Children(b.ID) {
		if err := g.Delete(ctx, "/pre/a/b/"+c.Name); err != nil {
			t.Fatal(err)
		}
	}
	m.ResetCounters()
	if err := g.RemoveCreatedEmptyDirectory(ctx, b); err != nil {
		t.Fatalf("trash /pre/a/b: %v", err)
	}
	if f, ok := m.GetFile(b.ID); !ok || !f.Trashed {
		t.Fatalf("/pre/a/b must be in the trash (still stored, Trashed=true); ok=%v", ok)
	}
	if n := m.Calls(simulation.EndpointFilesDelete); n != 0 {
		t.Fatalf("files.delete = %d, want 0", n)
	}
	if err := g.RemoveCreatedEmptyDirectory(ctx, b); !errors.Is(err, errDirGone) {
		t.Fatalf("already trashed: err=%v, want errDirGone", err)
	}
	// Recreated on the next ensure (the cache does not point at the trash).
	again, err := g.CreateDirectoryTracked(ctx, "/pre/a/b")
	if err != nil || len(again) != 1 || again[0].ID == b.ID {
		t.Fatalf("recreate after trash: created=%v err=%v (old id %s)", again, err, b.ID)
	}
	// Root and missing IDs are refused.
	if err := g.RemoveCreatedEmptyDirectory(ctx, CreatedDir{Path: "/", ID: "root"}); err == nil {
		t.Fatal("root must be refused")
	}
	if err := g.RemoveCreatedEmptyDirectory(ctx, CreatedDir{Path: "/pre"}); err == nil {
		t.Fatal("missing ID must be refused")
	}
	if f, ok := m.GetFile(preID); !ok || f.Trashed {
		t.Fatal("pre-existing folder touched")
	}
}
