package ncommander

// Claims belong to a job lineage: the original job, its retries, retries of
// retries and resumes.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/cloudrelay"
	"gdrive_mirror_wails/test/simulation"
)

type linEngine struct {
	*TransferEngine
	mu   sync.Mutex
	logs []string
}

func newLinEngine(t *testing.T, qdb *QueueDB, resolve func(string) (FileSource, error)) *linEngine {
	t.Helper()
	l := &linEngine{}
	l.TransferEngine = NewTransferEngine(func(level, msg string) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.logs = append(l.logs, level+" "+msg)
	}, nil)
	l.SetQueueDB(qdb)
	if resolve == nil {
		resolve = func(string) (FileSource, error) { return NewLocalFileSource(), nil }
	}
	l.SourceResolver = resolve
	return l
}

func (l *linEngine) logged(parts ...string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
next:
	for _, line := range l.logs {
		for _, p := range parts {
			if !strings.Contains(line, p) {
				continue next
			}
		}
		return true
	}
	return false
}

func waitIdle(t *testing.T, e *TransferEngine) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
		if !e.IsRunning() && e.GetQueuedJobCount() == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	e.CancelAllJobs()
	t.Fatal("engine did not become idle")
}

func jobIDs(t *testing.T, qdb *QueueDB) []string {
	t.Helper()
	rows, err := qdb.db.Query(`SELECT id FROM queue_jobs ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, id)
	}
	return out
}

// useHook installs a task hook for the duration of the test.
func useHook(t *testing.T, hook func(TransferTask) error) {
	testHookBeforeTask.Store(&hook)
	t.Cleanup(func() { testHookBeforeTask.Store(nil) })
}

func failNames(names ...string) func(TransferTask) error {
	return func(task TransferTask) error {
		for _, n := range names {
			if n == "*" || task.SourceName == n {
				return errors.New("target offline")
			}
		}
		return nil
	}
}

const contentA, contentB = "content of A", "content of B, longer"

// windowsPair: two files that get one name under Windows name rules.
func windowsPair(t *testing.T) (f retryFixture, dir string) {
	t.Helper()
	old := targetNameOS
	targetNameOS = "windows"
	t.Cleanup(func() { targetNameOS = old })
	f = newRetryFixture(t)
	dir = filepath.Join(f.src, "F")
	writeTestFile(t, filepath.Join(dir, "r:1.txt"), contentA)
	writeTestFile(t, filepath.Join(dir, "r?1.txt"), contentB)
	return f, dir
}

func assertBothSurvive(t *testing.T, dst string) {
	t.Helper()
	got := contents(t, dst)
	if countOf(got, contentA) != 1 || countOf(got, contentB) != 1 {
		t.Fatalf("target = %q, want both sources once", got)
	}
}

var overwritingPolicies = []ConflictAction{ConflictOverwrite, ConflictAlwaysOverwrite, ConflictMD5Verify}

func startMove(t *testing.T, e *linEngine, op OperationType, dir, dst string, policy ConflictAction) {
	t.Helper()
	e.StartTransfer(context.Background(), op, NewLocalFileSource(), []string{dir}, NewLocalFileSource(), dst, policy, 1, 0)
	waitIdle(t, e.TransferEngine)
}

func retry(t *testing.T, e *linEngine, jobID string) {
	t.Helper()
	if err := e.RetryFailedItems(jobID); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, e.TransferEngine)
}

func TestLineageLaterRetrySeesWhatAnEarlierRetryWrote(t *testing.T) {
	for _, policy := range overwritingPolicies {
		t.Run(string(policy), func(t *testing.T) {
			f, dir := windowsPair(t)
			e := newLinEngine(t, f.qdb, nil)
			useHook(t, failNames("*"))
			startMove(t, e, OpMove, dir, f.dst, policy)
			first := jobIDs(t, f.qdb)[0]
			useHook(t, failNames("r?1.txt"))
			retry(t, e, first)
			useHook(t, failNames())
			retry(t, e, first)
			assertBothSurvive(t, f.dst)
		})
	}
}

func TestLineageRetryClickedWhileTheOriginalRuns(t *testing.T) {
	for _, policy := range overwritingPolicies {
		t.Run(string(policy), func(t *testing.T) {
			f, dir := windowsPair(t)
			e := newLinEngine(t, f.qdb, nil)
			blocked, release := make(chan struct{}), make(chan struct{})
			var failedA, heldB atomic.Bool
			useHook(t, func(task TransferTask) error {
				if task.SourceName == "r:1.txt" && failedA.CompareAndSwap(false, true) {
					return errors.New("target offline")
				}
				if task.SourceName == "r?1.txt" && heldB.CompareAndSwap(false, true) {
					close(blocked)
					<-release
				}
				return nil
			})
			e.StartTransfer(context.Background(), OpMove, NewLocalFileSource(), []string{dir}, NewLocalFileSource(), f.dst, policy, 1, 0)
			select {
			case <-blocked:
			case <-time.After(10 * time.Second):
				t.Fatal("B did not start")
			}
			if err := e.RetryFailedItems(jobIDs(t, f.qdb)[0]); err != nil {
				t.Fatal(err)
			}
			close(release)
			waitIdle(t, e.TransferEngine)
			assertBothSurvive(t, f.dst)
		})
	}
}

func TestLineageRetryOfARetry(t *testing.T) {
	for _, policy := range overwritingPolicies {
		t.Run(string(policy), func(t *testing.T) {
			f, dir := windowsPair(t)
			e := newLinEngine(t, f.qdb, nil)
			useHook(t, failNames("*"))
			startMove(t, e, OpMove, dir, f.dst, policy)
			useHook(t, failNames("r?1.txt"))
			retry(t, e, jobIDs(t, f.qdb)[0])
			useHook(t, failNames())
			retry(t, e, jobIDs(t, f.qdb)[1])
			assertBothSurvive(t, f.dst)
		})
	}
}

// Clearing the history while a retry waits must not make it forget what the
// lineage wrote.
func TestLineageSurvivesClearingTheHistory(t *testing.T) {
	f, dir := windowsPair(t)
	m := NewManager(nil, func(string, string) {}, nil)
	m.transferEngine.SetQueueDB(f.qdb)
	e := m.transferEngine
	useHook(t, failNames("*"))
	e.StartTransfer(context.Background(), OpMove, NewLocalFileSource(), []string{dir}, NewLocalFileSource(), f.dst, ConflictOverwrite, 1, 0)
	waitIdle(t, e)
	first := jobIDs(t, f.qdb)[0]
	useHook(t, failNames("r?1.txt"))
	if err := m.RetryFailedItems(first); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, e)

	blocked, release := make(chan struct{}), make(chan struct{})
	var held atomic.Bool
	useHook(t, func(task TransferTask) error {
		if task.SourceName == "other.txt" && held.CompareAndSwap(false, true) {
			close(blocked)
			<-release
		}
		return nil
	})
	other := filepath.Join(f.root, "other.txt")
	writeTestFile(t, other, "other")
	e.StartTransfer(context.Background(), OpCopy, NewLocalFileSource(), []string{other}, NewLocalFileSource(), filepath.Join(f.root, "o"), ConflictOverwrite, 1, 0)
	<-blocked
	if err := m.RetryFailedItems(first); err != nil {
		t.Fatal(err)
	}
	if err := m.ClearUnfinishedJobs(); err != nil {
		t.Fatal(err)
	}
	close(release)
	waitIdle(t, e)
	assertBothSurvive(t, f.dst)
}

// An item an earlier retry completed is not transferred again by Retry on the
// original job.
func TestLineageRetryDoesNotRerunCompletedItems(t *testing.T) {
	f, dir := windowsPair(t)
	e := newLinEngine(t, f.qdb, nil)
	useHook(t, failNames("*"))
	startMove(t, e, OpCopy, dir, f.dst, ConflictKeepBoth)
	first := jobIDs(t, f.qdb)[0]
	useHook(t, failNames())
	retry(t, e, first)
	retry(t, e, first)
	got := contents(t, f.dst)
	if len(got) != 2 {
		t.Fatalf("target = %q, want no second copy", got)
	}
	if !e.logged("INFO", "r:1.txt", "daha önce") {
		t.Fatalf("the skip is not reported: %q", e.logs)
	}
}

func TestRetryJobAndItsLineageAreStoredTogether(t *testing.T) {
	for _, kind := range []string{"folder", "files"} {
		t.Run(kind, func(t *testing.T) {
			f, dir := windowsPair(t)
			e := newLinEngine(t, f.qdb, nil)
			items := []string{dir}
			if kind == "files" {
				items = []string{filepath.Join(dir, "r:1.txt")}
			}
			useHook(t, failNames("*"))
			e.StartTransfer(context.Background(), OpMove, NewLocalFileSource(), items, NewLocalFileSource(), f.dst, ConflictOverwrite, 1, 0)
			waitIdle(t, e.TransferEngine)
			first := jobIDs(t, f.qdb)[0]
			useHook(t, failNames())
			if _, err := f.qdb.db.Exec(`CREATE TRIGGER boom BEFORE INSERT ON queue_items WHEN NEW.status = 'LINEAGE' BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
				t.Fatal(err)
			}
			if err := e.RetryFailedItems(first); err == nil {
				t.Fatal("the retry started without its lineage")
			}
			waitIdle(t, e.TransferEngine)
			if got := jobIDs(t, f.qdb); len(got) != 1 {
				t.Fatalf("jobs = %v, want no row left behind", got)
			}
			if got := contents(t, f.dst); len(got) != 0 {
				t.Fatalf("target = %q", got)
			}
		})
	}
}

func TestUnrecordedJobDoesNotStart(t *testing.T) {
	f, dir := windowsPair(t)
	e := newLinEngine(t, f.qdb, nil)
	if _, err := f.qdb.db.Exec(`CREATE TRIGGER boom BEFORE INSERT ON queue_jobs BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatal(err)
	}
	startMove(t, e, OpMove, dir, f.dst, ConflictOverwrite)
	if got := contents(t, f.dst); len(got) != 0 {
		t.Fatalf("target = %q", got)
	}
	if !e.logged("ERROR", "boom") {
		t.Fatalf("no clear message: %q", e.logs)
	}
}

func TestClosedQueueDatabaseStopsBeforeWriting(t *testing.T) {
	f, dir := windowsPair(t)
	e := newLinEngine(t, f.qdb, nil)
	_ = f.qdb.Close()
	startMove(t, e, OpMove, dir, f.dst, ConflictOverwrite)
	if got := contents(t, f.dst); len(got) != 0 {
		t.Fatalf("target = %q", got)
	}
	if got := contents(t, dir); len(got) != 2 {
		t.Fatalf("sources = %q", got)
	}
}

func TestClearingKeepsRunningAndQueuedJobs(t *testing.T) {
	f, dir := windowsPair(t)
	finished := make(chan TransferFinishEvent, 8)
	m := NewManager(nil, func(string, string) {}, func(_ string, d interface{}) {
		if fe, ok := d.(TransferFinishEvent); ok {
			finished <- fe
		}
	})
	m.transferEngine.SetQueueDB(f.qdb)
	e := m.transferEngine
	blocked, release := make(chan struct{}), make(chan struct{})
	var held atomic.Bool
	useHook(t, func(task TransferTask) error {
		if task.SourceName == "r?1.txt" && held.CompareAndSwap(false, true) {
			close(blocked)
			<-release
		}
		return nil
	})
	e.StartTransfer(context.Background(), OpMove, NewLocalFileSource(), []string{dir}, NewLocalFileSource(), f.dst, ConflictOverwrite, 1, 0)
	<-blocked
	other := filepath.Join(f.root, "other.txt")
	writeTestFile(t, other, "other")
	e.StartTransfer(context.Background(), OpCopy, NewLocalFileSource(), []string{other}, NewLocalFileSource(), f.dst, ConflictOverwrite, 1, 0)
	if err := m.ClearUnfinishedJobs(); err != nil {
		t.Fatal(err)
	}
	if err := e.clearKeepingLiveJobs(func(live []string) error { return f.qdb.ClearAllJobs(live...) }); err != nil {
		t.Fatal(err)
	}
	if got := jobIDs(t, f.qdb); len(got) != 2 {
		t.Fatalf("jobs after clearing = %v, want the running and the queued one", got)
	}
	close(release)
	fe := waitFinished(t, m, finished)
	waitIdle(t, e)
	if len(fe.Errors) != 0 {
		t.Fatalf("errors = %v", fe.Errors)
	}
	assertBothSurvive(t, f.dst)
}

func TestRetryAllQueuesAFileOnce(t *testing.T) {
	f, dir := windowsPair(t)
	e := newLinEngine(t, f.qdb, nil)
	useHook(t, failNames("*"))
	startMove(t, e, OpCopy, dir, f.dst, ConflictKeepBoth)
	retry(t, e, jobIDs(t, f.qdb)[0])
	before := len(jobIDs(t, f.qdb))
	useHook(t, failNames())
	retry(t, e, "")
	if got := len(jobIDs(t, f.qdb)) - before; got != 1 {
		t.Fatalf("retry all started %d jobs for one lineage", got)
	}
	if got := contents(t, f.dst); len(got) != 2 {
		t.Fatalf("target = %q", got)
	}
}

// ---------------------------------------------------------------------------
// Drive sources
// ---------------------------------------------------------------------------

func driveReport(t *testing.T) (src *GDriveFileSource, m *simulation.MockDriveServer, f retryFixture, resolve func(string) (FileSource, error)) {
	t.Helper()
	src, m = newMockDriveSource(t, false)
	folder := m.AddFolder("root", "F")
	m.AddFile(&simulation.MockFile{ID: "rep", Name: "report.txt", Parents: []string{folder}, Content: []byte("new report")})
	f = newRetryFixture(t)
	writeTestFile(t, filepath.Join(f.dst, "report.txt"), "stale")
	resolve = func(kind string) (FileSource, error) {
		if kind == string(SourceLocal) {
			return NewLocalFileSource(), nil
		}
		return src, nil
	}
	return src, m, f, resolve
}

func assertReportReplaced(t *testing.T, dst string) {
	t.Helper()
	if got := contents(t, dst); fmt.Sprint(got) != fmt.Sprint([]string{"new report"}) {
		t.Fatalf("target = %q, want the stale report replaced", got)
	}
}

func TestDriveSourceReplacesItsOwnFailedAttempt(t *testing.T) {
	for _, how := range []string{"retry", "resume"} {
		t.Run(how, func(t *testing.T) {
			src, m, f, resolve := driveReport(t)
			fault := m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesDownload, Status: 404})
			e := newLinEngine(t, f.qdb, resolve)
			e.StartTransfer(context.Background(), OpCopy, src, []string{"/F/report.txt"}, NewLocalFileSource(), f.dst, ConflictOverwrite, 1, 0)
			waitIdle(t, e.TransferEngine)
			first := jobIDs(t, f.qdb)[0]
			if how == "retry" {
				retry(t, e, first) // breaks again
				fault.Disable()
				retry(t, e, first)
			} else {
				// A kill leaves the claim and no outcome row.
				if _, err := f.qdb.db.Exec(`DELETE FROM queue_items WHERE status = 'FAILED'`); err != nil {
					t.Fatal(err)
				}
				fault.Disable()
				if _, err := e.startTransferDetails(context.Background(), OpCopy, src, detailsForPaths([]string{"/F/report.txt"}), NewLocalFileSource(), f.dst,
					ConflictOverwrite, 1, 0, map[string]struct{}{}, first, "", nil); err != nil {
					t.Fatal(err)
				}
				waitIdle(t, e.TransferEngine)
			}
			assertReportReplaced(t, f.dst)
		})
	}
}

// The claim of one of two Drive files with one path does not let the other
// replace it.
func TestDriveTwinDoesNotReplaceTheOthersFile(t *testing.T) {
	src, m, f, resolve := driveReport(t)
	e := newLinEngine(t, f.qdb, resolve)
	e.StartTransfer(context.Background(), OpMove, src, []string{"/F/report.txt"}, NewLocalFileSource(), f.dst, ConflictOverwrite, 1, 0)
	waitIdle(t, e.TransferEngine)
	first := jobIDs(t, f.qdb)[0]
	// The twin appears under the same path; the first file was not recorded
	// COMPLETED (a kill).
	if _, err := f.qdb.db.Exec(`DELETE FROM queue_items WHERE status = 'COMPLETED'`); err != nil {
		t.Fatal(err)
	}
	rep, ok := m.GetFile("rep")
	if !ok || len(rep.Parents) == 0 {
		t.Fatal("the moved file is gone from the fake")
	}
	parent := rep.Parents[0]
	m.AddFile(&simulation.MockFile{ID: "twin", Name: "report.txt", Parents: []string{parent}, Content: []byte("twin report, longer")})
	src.InvalidateFolderIndex("/F")
	if _, err := e.startTransferDetails(context.Background(), OpMove, src, detailsForPaths([]string{"/F/report.txt"}), NewLocalFileSource(), f.dst,
		ConflictOverwrite, 1, 0, nil, first, "", nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, e.TransferEngine)
	got := contents(t, f.dst)
	if countOf(got, "new report") != 1 || countOf(got, "twin report, longer") != 1 {
		t.Fatalf("target = %q", got)
	}
}

func TestDuplicateFailedDriveRowsAreReported(t *testing.T) {
	_, _, f, resolve := driveReport(t)
	f.qdbJob(t, "job_1", "gdrive", "local", f.dst, "/F/report.txt")
	f.failed(t, "job_1", "/F/report.txt", f.dst)
	f.failed(t, "job_1", "/F/report.txt", f.dst)
	e := newLinEngine(t, f.qdb, resolve)
	retry(t, e, "job_1")
	if !e.logged("WARNING", "/F/report.txt") {
		t.Fatalf("the collapsed item is not reported: %q", e.logs)
	}
}

func (f retryFixture) qdbJob(t *testing.T, id, srcKind, tgtKind, dst string, items ...string) {
	t.Helper()
	b, _ := json.Marshal(items)
	if err := f.qdb.EnqueueJob(TransferJobRecord{ID: id, OpType: string(OpCopy), SrcKind: srcKind, TgtKind: tgtKind,
		ItemsJSON: string(b), TargetDir: dst, ConflictPolicy: "overwrite", Status: "FAILED"}); err != nil {
		t.Fatal(err)
	}
}

// An empty target folder of a remote target means its root.
func TestRetryWithAnEmptyTargetFolder(t *testing.T) {
	src, m := newMockDriveSource(t, false)
	m.AddFolder("root", "out")
	f := newRetryFixture(t)
	dir := filepath.Join(f.src, "F")
	a := filepath.Join(dir, "sub", "a.txt")
	writeTestFile(t, a, contentA)
	f.qdbJob(t, "job_1", "local", "gdrive", "", dir)
	f.failed(t, "job_1", a, "F/sub")
	e := newLinEngine(t, f.qdb, func(kind string) (FileSource, error) {
		if kind == string(SourceLocal) {
			return NewLocalFileSource(), nil
		}
		return src, nil
	})
	retry(t, e, "job_1")
	if _, err := src.Stat(context.Background(), "/F/sub/a.txt"); err != nil {
		t.Fatalf("not at F/sub: %v (%q)", err, e.logs)
	}
}

// ---------------------------------------------------------------------------
// Cloud relay: rclone may still be writing the target
// ---------------------------------------------------------------------------

type anyPairRelay struct{ *fakeCloudRelayBridge }

func (anyPairRelay) SupportsPair(_, _ FileSource) bool { return true }

// unconfirmedRelay fails its first copy with a job that may still run; later
// copies write the file.
func unconfirmedRelay(t *testing.T) (anyPairRelay, *[]string) {
	var names []string
	b := &fakeCloudRelayBridge{enabled: true}
	b.copyFn = func(_ context.Context, _ string, task TransferTask, dir, name string, _ func(int64, int64)) error {
		names = append(names, name)
		if len(names) == 1 {
			return &cloudrelay.UnconfirmedJobError{Cause: errors.New("status lost")}
		}
		data, err := os.ReadFile(task.SourcePath)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, name), data, 0o644)
	}
	return anyPairRelay{b}, &names
}

func TestUnconfirmedRelayJobKeepsItsTargetToItself(t *testing.T) {
	for _, policy := range []ConflictAction{ConflictOverwrite, ConflictSmartSkip, ConflictMD5Verify, ConflictKeepBoth, ConflictSkip} {
		t.Run(string(policy), func(t *testing.T) {
			f := newRetryFixture(t)
			a, b := filepath.Join(f.src, "a", "f.txt"), filepath.Join(f.src, "b", "f.txt")
			writeTestFile(t, a, contentA)
			writeTestFile(t, b, contentB)
			relay, names := unconfirmedRelay(t)
			e := newLinEngine(t, f.qdb, nil)
			e.SetCloudRelay(relay)
			e.StartTransfer(context.Background(), OpMove, NewLocalFileSource(), []string{a, b}, NewLocalFileSource(), f.dst, policy, 1, 0)
			waitIdle(t, e.TransferEngine)
			assertFile(t, a, contentA) // no source delete
			if len(*names) != 2 || (*names)[1] == "f.txt" {
				t.Fatalf("relay targets = %v, want the second source elsewhere", *names)
			}
			if !e.logged("ERROR", "f.txt", "hâlâ yazıyor olabilir") {
				t.Fatalf("no message: %q", e.logs)
			}
			// The same item again, while the old remote job may still write.
			retry(t, e, jobIDs(t, f.qdb)[0])
			if len(*names) != 3 || (*names)[2] == "f.txt" {
				t.Fatalf("relay targets = %v, want the retry elsewhere", *names)
			}
		})
	}
}

// A resumed record takes the place of the job it replaces in the lineage.
func TestLineageSurvivesResume(t *testing.T) {
	f := newRetryFixture(t)
	f.qdbJob(t, "j1", "local", "local", f.dst)
	rec := TransferJobRecord{ID: "r1", OpType: string(OpCopy), Status: "PENDING"}
	if err := f.qdb.EnqueueLineageJob(rec, "j1"); err != nil {
		t.Fatal(err)
	}
	if err := f.qdb.insertClaim("j1", "/s/a", f.dst, 1, "a"); err != nil {
		t.Fatal(err)
	}
	for _, step := range [][2]string{{"j1", "j2"}, {"j2", "j3"}} {
		if err := f.qdb.ReplaceJobForResume(step[0], TransferJobRecord{ID: step[1], OpType: string(OpCopy), Status: "PENDING"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"j3", "r1"} {
		items, err := f.qdb.lineageItems(id)
		if err != nil || len(items) != 1 || items[0].JobID != "j3" {
			t.Fatalf("%s sees %+v (%v), want the claim now held by j3", id, items, err)
		}
	}
}
