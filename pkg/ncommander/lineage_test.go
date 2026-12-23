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
	mu       sync.Mutex
	logs     []string
	finished finishLog
}

func newLinEngine(t *testing.T, qdb *QueueDB, resolve func(string) (FileSource, error)) *linEngine {
	t.Helper()
	l := &linEngine{}
	l.TransferEngine = NewTransferEngine(func(level, msg string) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.logs = append(l.logs, level+" "+msg)
	}, l.finished.add)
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
func windowsPair(t *testing.T, on func(string) oddNames) (f retryFixture, src oddNames, dir string) {
	t.Helper()
	old := targetNameOS
	targetNameOS = "windows"
	t.Cleanup(func() { targetNameOS = old })
	f = newRetryFixture(t)
	src = on(f.src)
	src.write(t, contentA, "F", "r:1.txt")
	src.write(t, contentB, "F", "r?1.txt")
	return f, src, src.join("F")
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
	startMoveFrom(t, e, op, NewLocalFileSource(), dir, dst, policy)
}

func startMoveFrom(t *testing.T, e *linEngine, op OperationType, src FileSource, dir, dst string, policy ConflictAction) {
	t.Helper()
	e.StartTransfer(context.Background(), op, src, []string{dir}, NewLocalFileSource(), dst, policy, 1, 0)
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
	eachOddSource(t, func(t *testing.T, on func(string) oddNames) {
		for _, policy := range overwritingPolicies {
			t.Run(string(policy), func(t *testing.T) {
				f, src, dir := windowsPair(t, on)
				e := newLinEngine(t, f.qdb, src.resolve)
				useHook(t, failNames("*"))
				startMoveFrom(t, e, OpMove, src.fs, dir, f.dst, policy)
				first := jobIDs(t, f.qdb)[0]
				useHook(t, failNames("r?1.txt"))
				retry(t, e, first)
				useHook(t, failNames())
				retry(t, e, first)
				assertBothSurvive(t, f.dst)
			})
		}
	})
}

func TestLineageRetryClickedWhileTheOriginalRuns(t *testing.T) {
	eachOddSource(t, func(t *testing.T, on func(string) oddNames) {
		for _, policy := range overwritingPolicies {
			t.Run(string(policy), func(t *testing.T) {
				f, src, dir := windowsPair(t, on)
				e := newLinEngine(t, f.qdb, src.resolve)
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
				e.StartTransfer(context.Background(), OpMove, src.fs, []string{dir}, NewLocalFileSource(), f.dst, policy, 1, 0)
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
	})
}

func TestLineageRetryOfARetry(t *testing.T) {
	eachOddSource(t, func(t *testing.T, on func(string) oddNames) {
		for _, policy := range overwritingPolicies {
			t.Run(string(policy), func(t *testing.T) {
				f, src, dir := windowsPair(t, on)
				e := newLinEngine(t, f.qdb, src.resolve)
				useHook(t, failNames("*"))
				startMoveFrom(t, e, OpMove, src.fs, dir, f.dst, policy)
				useHook(t, failNames("r?1.txt"))
				retry(t, e, jobIDs(t, f.qdb)[0])
				useHook(t, failNames())
				retry(t, e, jobIDs(t, f.qdb)[1])
				assertBothSurvive(t, f.dst)
			})
		}
	})
}

// Clearing the history while a retry waits must not make it forget what the
// lineage wrote.
func TestLineageSurvivesClearingTheHistory(t *testing.T) {
	eachOddSource(t, func(t *testing.T, on func(string) oddNames) {
		f, src, dir := windowsPair(t, on)
		m := NewManager(nil, func(string, string) {}, nil)
		m.transferEngine.SetQueueDB(f.qdb)
		e := m.transferEngine
		e.SourceResolver = src.resolve
		useHook(t, failNames("*"))
		e.StartTransfer(context.Background(), OpMove, src.fs, []string{dir}, NewLocalFileSource(), f.dst, ConflictOverwrite, 1, 0)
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
	})
}

// An item an earlier retry completed is not transferred again by Retry on the
// original job.
func TestLineageRetryDoesNotRerunCompletedItems(t *testing.T) {
	eachOddSource(t, func(t *testing.T, on func(string) oddNames) {
		f, src, dir := windowsPair(t, on)
		e := newLinEngine(t, f.qdb, src.resolve)
		useHook(t, failNames("*"))
		startMoveFrom(t, e, OpCopy, src.fs, dir, f.dst, ConflictKeepBoth)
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
	})
}

func TestRetryJobAndItsLineageAreStoredTogether(t *testing.T) {
	eachOddSource(t, func(t *testing.T, on func(string) oddNames) {
		for _, kind := range []string{"folder", "files"} {
			t.Run(kind, func(t *testing.T) {
				f, src, dir := windowsPair(t, on)
				e := newLinEngine(t, f.qdb, src.resolve)
				items := []string{dir}
				if kind == "files" {
					items = []string{src.join("F", "r:1.txt")}
				}
				useHook(t, failNames("*"))
				e.StartTransfer(context.Background(), OpMove, src.fs, items, NewLocalFileSource(), f.dst, ConflictOverwrite, 1, 0)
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
	})
}

func TestUnrecordedJobDoesNotStart(t *testing.T) {
	eachOddSource(t, func(t *testing.T, on func(string) oddNames) {
		f, src, dir := windowsPair(t, on)
		e := newLinEngine(t, f.qdb, src.resolve)
		if _, err := f.qdb.db.Exec(`CREATE TRIGGER boom BEFORE INSERT ON queue_jobs BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
			t.Fatal(err)
		}
		startMoveFrom(t, e, OpMove, src.fs, dir, f.dst, ConflictOverwrite)
		if got := contents(t, f.dst); len(got) != 0 {
			t.Fatalf("target = %q", got)
		}
		if !e.logged("ERROR", "boom") {
			t.Fatalf("no clear message: %q", e.logs)
		}
	})
}

func TestClosedQueueDatabaseStopsBeforeWriting(t *testing.T) {
	eachOddSource(t, func(t *testing.T, on func(string) oddNames) {
		f, src, dir := windowsPair(t, on)
		e := newLinEngine(t, f.qdb, src.resolve)
		_ = f.qdb.Close()
		startMoveFrom(t, e, OpMove, src.fs, dir, f.dst, ConflictOverwrite)
		if got := contents(t, f.dst); len(got) != 0 {
			t.Fatalf("target = %q", got)
		}
		if got := contents(t, src.host(dir)); len(got) != 2 {
			t.Fatalf("sources = %q", got)
		}
	})
}

func TestClearingKeepsRunningAndQueuedJobs(t *testing.T) {
	eachOddSource(t, func(t *testing.T, on func(string) oddNames) {
		f, src, dir := windowsPair(t, on)
		finished := make(chan TransferFinishEvent, 8)
		m := NewManager(nil, func(string, string) {}, func(_ string, d interface{}) {
			if fe, ok := d.(TransferFinishEvent); ok {
				finished <- fe
			}
		})
		m.transferEngine.SetQueueDB(f.qdb)
		e := m.transferEngine
		e.SourceResolver = src.resolve
		blocked, release := make(chan struct{}), make(chan struct{})
		var held atomic.Bool
		useHook(t, func(task TransferTask) error {
			if task.SourceName == "r?1.txt" && held.CompareAndSwap(false, true) {
				close(blocked)
				<-release
			}
			return nil
		})
		e.StartTransfer(context.Background(), OpMove, src.fs, []string{dir}, NewLocalFileSource(), f.dst, ConflictOverwrite, 1, 0)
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
	})
}

func TestRetryAllQueuesAFileOnce(t *testing.T) {
	eachOddSource(t, func(t *testing.T, on func(string) oddNames) {
		f, src, dir := windowsPair(t, on)
		e := newLinEngine(t, f.qdb, src.resolve)
		useHook(t, failNames("*"))
		startMoveFrom(t, e, OpCopy, src.fs, dir, f.dst, ConflictKeepBoth)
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
	})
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
	if _, err := f.qdb.insertClaim("j1", "/s/a", f.dst, 1, "a"); err != nil {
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

// ---------------------------------------------------------------------------
// Running an item again: the normal path decides, never the path alone
// ---------------------------------------------------------------------------

type finishLog struct {
	mu     sync.Mutex
	events []TransferFinishEvent
}

func (l *linEngine) captureFinish() *finishLog {
	f := &l.finished
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = nil // only events from now on
	return f
}

func (f *finishLog) add(_ string, d interface{}) {
	if fe, ok := d.(TransferFinishEvent); ok {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.events = append(f.events, fe)
	}
}

func (f *finishLog) last(t *testing.T) TransferFinishEvent {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		f.mu.Lock()
		n := len(f.events)
		var ev TransferFinishEvent
		if n > 0 {
			ev, f.events = f.events[n-1], nil
		}
		f.mu.Unlock()
		if n > 0 {
			return ev
		}
	}
	t.Fatal("no finish event")
	return TransferFinishEvent{}
}

// completedOnce: a.txt failed in the first job and was transferred by a retry
// of it; the returned ID is the first job's.
func completedOnce(t *testing.T, op OperationType, policy ConflictAction) (retryFixture, *linEngine, string, string) {
	t.Helper()
	f := newRetryFixture(t)
	dir := filepath.Join(f.src, "F")
	a := filepath.Join(dir, "a.txt")
	writeTestFile(t, a, "old version")
	e := newLinEngine(t, f.qdb, nil)
	useHook(t, failNames("*"))
	startMove(t, e, op, dir, f.dst, policy)
	first := jobIDs(t, f.qdb)[0]
	useHook(t, failNames())
	retry(t, e, first)
	assertFile(t, filepath.Join(f.dst, "F", "a.txt"), "old version")
	return f, e, a, first
}

func TestRetryOfACompletedItemSeesAnEditedSource(t *testing.T) {
	want := map[ConflictAction][]string{
		ConflictOverwrite:       {"the new version"},
		ConflictAlwaysOverwrite: {"the new version"},
		ConflictMD5Verify:       {"the new version"},
		ConflictSmartSkip:       {"old version", "the new version"},
	}
	for policy, expected := range want {
		t.Run(string(policy), func(t *testing.T) {
			f, e, a, first := completedOnce(t, OpCopy, policy)
			writeTestFile(t, a, "the new version")
			retry(t, e, first)
			if got := contents(t, f.dst); fmt.Sprint(got) != fmt.Sprint(expected) {
				t.Fatalf("target = %q, want %q", got, expected)
			}
		})
	}
}

func TestRetryOfACompletedItemRestoresADeletedTarget(t *testing.T) {
	f, e, _, first := completedOnce(t, OpCopy, ConflictOverwrite)
	if err := os.Remove(filepath.Join(f.dst, "F", "a.txt")); err != nil {
		t.Fatal(err)
	}
	retry(t, e, first)
	assertFile(t, filepath.Join(f.dst, "F", "a.txt"), "old version")
}

func TestRetryOfAnUnchangedCompletedItemIsSkippedAsIdentical(t *testing.T) {
	for _, policy := range []ConflictAction{ConflictOverwrite, ConflictSmartSkip, ConflictKeepBoth} {
		t.Run(string(policy), func(t *testing.T) {
			f, e, _, first := completedOnce(t, OpCopy, policy)
			retry(t, e, first)
			if got := contents(t, f.dst); len(got) != 1 {
				t.Fatalf("target = %q", got)
			}
		})
	}
}

func TestRetryOfAMovedItemIsQuiet(t *testing.T) {
	f, e, a, first := completedOnce(t, OpMove, ConflictOverwrite)
	assertMissing(t, a)
	fin := e.captureFinish()
	e.mu.Lock()
	e.logs = nil
	e.mu.Unlock()
	retry(t, e, first)
	ev := fin.last(t)
	if ev.Total != 0 || ev.Processed != 0 || len(ev.Errors) != 0 {
		t.Fatalf("finish = %+v, want nothing transferred and no error", ev)
	}
	if e.logged("ERROR") || e.logged("WARNING", a) {
		t.Fatalf("noise: %q", e.logs)
	}
	if !e.logged("INFO", a, "daha önce") {
		t.Fatalf("not reported: %q", e.logs)
	}
	assertFile(t, filepath.Join(f.dst, "F", "a.txt"), "old version")
}

// A new file at the path of one a move already took away is another file.
func TestRetryNeverOverwritesAMovedFileWithItsSuccessor(t *testing.T) {
	for _, policy := range overwritingPolicies {
		t.Run(string(policy), func(t *testing.T) {
			f, e, a, first := completedOnce(t, OpMove, policy)
			writeTestFile(t, a, "a different file")
			retry(t, e, first)
			got := contents(t, f.dst)
			if countOf(got, "old version") != 1 || countOf(got, "a different file") != 1 {
				t.Fatalf("target = %q", got)
			}
		})
	}
}

// Two Drive files with one path: none is ever reported done while untransferred.
func TestRetryTransfersTheSecondDriveTwin(t *testing.T) {
	for _, policy := range []ConflictAction{ConflictOverwrite, ConflictSmartSkip} {
		t.Run(string(policy), func(t *testing.T) {
			src, m := newMockDriveSource(t, false)
			folder := m.AddFolder("root", "F")
			m.AddFile(&simulation.MockFile{ID: "one", Name: "dup.txt", Parents: []string{folder}, Content: []byte("content of one")})
			m.AddFile(&simulation.MockFile{ID: "two", Name: "dup.txt", Parents: []string{folder}, Content: []byte("content of two, longer")})
			f := newRetryFixture(t)
			e := newLinEngine(t, f.qdb, func(kind string) (FileSource, error) {
				if kind == string(SourceLocal) {
					return NewLocalFileSource(), nil
				}
				return src, nil
			})
			useHook(t, failNames("*"))
			e.StartTransfer(context.Background(), OpMove, src, []string{"/F"}, NewLocalFileSource(), f.dst, policy, 1, 0)
			waitIdle(t, e.TransferEngine)
			first := jobIDs(t, f.qdb)[0]
			useHook(t, failNames())
			retry(t, e, first)
			fin := e.captureFinish()
			retry(t, e, first)
			ev := fin.last(t)
			got := contents(t, f.dst)
			if countOf(got, "content of one") != 1 || countOf(got, "content of two, longer") != 1 {
				t.Fatalf("target = %q (finish %+v)", got, ev)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Relay: the unsettled marker is stored before the copy starts
// ---------------------------------------------------------------------------

func relayFixture(t *testing.T, copyFn func(call int, task TransferTask, path string) error) (retryFixture, string, *[]string, anyPairRelay) {
	t.Helper()
	f := newRetryFixture(t)
	a := filepath.Join(f.src, "f.txt")
	writeTestFile(t, a, contentA)
	var names []string
	b := &fakeCloudRelayBridge{enabled: true}
	b.copyFn = func(_ context.Context, _ string, task TransferTask, dir, name string, _ func(int64, int64)) error {
		names = append(names, name)
		return copyFn(len(names), task, filepath.Join(dir, name))
	}
	return f, a, &names, anyPairRelay{b}
}

func TestKillDuringARelayCopyLeavesTheTargetToRclone(t *testing.T) {
	var f retryFixture
	f, a, names, relay := relayFixture(t, func(call int, task TransferTask, path string) error {
		if call == 1 {
			_ = f.qdb.Close() // nothing after this is recorded
			return context.Canceled
		}
		return os.WriteFile(path, []byte(contentA), 0o644)
	})
	e := newLinEngine(t, f.qdb, nil)
	e.SetCloudRelay(relay)
	startMove(t, e, OpMove, a, f.dst, ConflictOverwrite)

	qdb, err := NewQueueDB(filepath.Join(f.root, "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = qdb.Close() })
	e = newLinEngine(t, qdb, nil)
	e.SetCloudRelay(relay)
	if _, err := e.startTransferDetails(context.Background(), OpMove, NewLocalFileSource(), detailsForPaths([]string{a}), NewLocalFileSource(), f.dst,
		ConflictOverwrite, 1, 0, map[string]struct{}{}, jobIDs(t, qdb)[0], "", nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, e.TransferEngine)
	if len(*names) != 2 || (*names)[1] == "f.txt" {
		t.Fatalf("relay targets = %v, want the resumed job elsewhere", *names)
	}
}

func TestFailedRelayCopyReplacesItsOwnTarget(t *testing.T) {
	f, a, names, relay := relayFixture(t, func(call int, task TransferTask, path string) error {
		if call == 1 {
			_ = os.WriteFile(path, []byte("partial"), 0o644)
			return errors.New("quota")
		}
		return os.WriteFile(path, []byte(contentA), 0o644)
	})
	e := newLinEngine(t, f.qdb, nil)
	e.SetCloudRelay(relay)
	startMove(t, e, OpCopy, a, f.dst, ConflictOverwrite)
	retry(t, e, jobIDs(t, f.qdb)[0])
	if fmt.Sprint(*names) != "[f.txt f.txt]" {
		t.Fatalf("relay targets = %v", *names)
	}
	var left int
	if err := f.qdb.db.QueryRow(`SELECT COUNT(*) FROM queue_items WHERE status = 'CLAIMED' AND src_path = ''`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d unsettled markers left (%v)", left, err)
	}
}

func TestUnconfirmedRelayMessageNamesTheNextStep(t *testing.T) {
	f, a, _, relay := relayFixture(t, func(int, TransferTask, string) error {
		return &cloudrelay.UnconfirmedJobError{Cause: errors.New("status lost")}
	})
	e := newLinEngine(t, f.qdb, nil)
	e.SetCloudRelay(relay)
	startMove(t, e, OpCopy, a, f.dst, ConflictOverwrite)
	if !e.logged("ERROR", "Hedef klasörü kontrol edin", "numaralı") {
		t.Fatalf("no next step: %q", e.logs)
	}
}

// A file name may contain the claim separator.
func TestClaimOfANameWithTheSeparator(t *testing.T) {
	eachOddSource(t, func(t *testing.T, on func(string) oddNames) {
		f := newRetryFixture(t)
		src := on(f.src)
		a, b := src.write(t, contentA, "a", "n\x1f1.txt"), src.write(t, contentB, "b", "n\x1f1.txt")
		e := newLinEngine(t, f.qdb, src.resolve)
		only := func(p string) func(TransferTask) error {
			return func(task TransferTask) error {
				if task.SourcePath != p {
					return errors.New("offline")
				}
				return nil
			}
		}
		useHook(t, failNames("*"))
		e.StartTransfer(context.Background(), OpMove, src.fs, []string{a, b}, NewLocalFileSource(), f.dst, ConflictOverwrite, 1, 0)
		waitIdle(t, e.TransferEngine)
		first := jobIDs(t, f.qdb)[0]
		useHook(t, only(a))
		retry(t, e, first)
		useHook(t, only(b))
		retry(t, e, first)
		assertBothSurvive(t, f.dst)
	})
}

func TestClaimEncoding(t *testing.T) {
	for _, c := range [][2]string{{"a.txt", ""}, {"a.txt", "id1"}, {"n\x1f1", ""}, {"n\x1f1", "id1"}} {
		if name, id := decodeClaim(encodeClaim(c[0], c[1])); name != c[0] || id != c[1] {
			t.Fatalf("%q decoded as %q, %q", c, name, id)
		}
	}
	// Rows of the previous format.
	for value, want := range map[string][2]string{"a.txt": {"a.txt", ""}, "a.txt\x1fid1": {"a.txt", "id1"}} {
		if name, id := decodeClaim(value); name != want[0] || id != want[1] {
			t.Fatalf("%q decoded as %q, %q", value, name, id)
		}
	}
}
