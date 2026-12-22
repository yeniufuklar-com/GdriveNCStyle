package ncommander

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation"
)

// slowTarget delays every Upload, so tasks running at once all Stat their
// target before any of them has written it.
type slowTarget struct {
	FileSource
	delay   time.Duration
	current atomic.Int32
	peak    atomic.Int32
	fail    atomic.Int32 // uploads still to fail
}

func (s *slowTarget) Upload(ctx context.Context, r io.Reader, p string, n int64, mt *time.Time, progress func(int64, int64)) error {
	c := s.current.Add(1)
	defer s.current.Add(-1)
	for {
		old := s.peak.Load()
		if c <= old || s.peak.CompareAndSwap(old, c) {
			break
		}
	}
	select {
	case <-time.After(s.delay):
	case <-ctx.Done():
		return ctx.Err()
	}
	if s.fail.Add(-1) >= 0 {
		return errors.New("upload refused by the test")
	}
	return s.FileSource.Upload(ctx, r, p, n, mt, progress)
}

func slowLocal() *slowTarget {
	return &slowTarget{FileSource: NewLocalFileSource(), delay: 40 * time.Millisecond}
}

// runEngine runs one job to its end and returns the finish event.
func runEngine(t *testing.T, qdb *QueueDB, start func(e *TransferEngine)) TransferFinishEvent {
	t.Helper()
	done := make(chan TransferFinishEvent, 16)
	e := NewTransferEngine(func(string, string) {}, func(_ string, d interface{}) {
		if fe, ok := d.(TransferFinishEvent); ok {
			done <- fe
		}
	})
	if qdb != nil {
		e.SetQueueDB(qdb)
	}
	e.SourceResolver = func(string) (FileSource, error) { return NewLocalFileSource(), nil }
	start(e)
	var fe TransferFinishEvent
	select {
	case fe = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("job did not finish")
	}
	for deadline := time.Now().Add(10 * time.Second); e.IsRunning() && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	return fe
}

// contents returns the sorted contents of every file under the dirs.
func contents(t *testing.T, dirs ...string) []string {
	t.Helper()
	var out []string
	for _, d := range dirs {
		_ = filepath.Walk(d, func(p string, fi os.FileInfo, err error) error {
			if err == nil && !fi.IsDir() {
				b, rerr := os.ReadFile(p)
				if rerr != nil {
					t.Fatal(rerr)
				}
				out = append(out, string(b))
			}
			return nil
		})
	}
	sort.Strings(out)
	return out
}

func countOf(list []string, s string) (n int) {
	for _, v := range list {
		if v == s {
			n++
		}
	}
	return n
}

func TestNaturalAndGeneratedNameNeverShareATarget(t *testing.T) {
	for _, op := range []OperationType{OpMove, OpCopy} {
		for _, workers := range []int{2, 4, 8} {
			t.Run(fmt.Sprintf("%s_%d", op, workers), func(t *testing.T) {
				for round := 0; round < 3; round++ {
					root := t.TempDir()
					src, dst := filepath.Join(root, "s"), filepath.Join(root, "d")
					var items []string
					want := []string{"old target"}
					writeTestFile(t, filepath.Join(dst, "x.txt"), "old target")
					for i := 0; i < workers; i++ {
						name := "x.txt"
						if i > 0 {
							name = fmt.Sprintf("x (%d).txt", i)
						}
						p := filepath.Join(src, name)
						c := fmt.Sprintf("source %d%s", i, strings.Repeat(".", i))
						writeTestFile(t, p, c)
						items = append(items, p)
						want = append(want, c)
					}
					fe := runEngine(t, nil, func(e *TransferEngine) {
						e.StartTransfer(context.Background(), op, NewLocalFileSource(), items, slowLocal(), dst, ConflictSmartSkip, workers, 0)
					})
					got := contents(t, dst)
					for _, c := range want {
						if countOf(got, c) != 1 {
							t.Fatalf("round %d: target lost or doubled %q: %q (errors %v)", round, c, got, fe.Errors)
						}
					}
				}
			})
		}
	}
}

var allConflictActions = []ConflictAction{ConflictSkip, ConflictSmartSkip, ConflictOverwrite, ConflictAlwaysOverwrite,
	ConflictNewerOnly, ConflictMD5Verify, ConflictKeepBoth, ConflictRename}

// Two sources with one target name, under every conflict policy, with and
// without a file already at the target: no source content may disappear.
func TestTwoSourcesOneNameEveryConflictAction(t *testing.T) {
	for _, conflict := range allConflictActions {
		for _, op := range []OperationType{OpMove, OpCopy} {
			for _, existing := range []bool{false, true} {
				for _, workers := range []int{1, 2} {
					name := fmt.Sprintf("%s_%s_existing=%v_w%d", conflict, op, existing, workers)
					t.Run(name, func(t *testing.T) {
						root := t.TempDir()
						a, b := filepath.Join(root, "s", "a", "f.txt"), filepath.Join(root, "s", "b", "f.txt")
						dst := filepath.Join(root, "d")
						writeTestFile(t, a, "content of A")
						writeTestFile(t, b, "content of B, longer")
						// Both newer than the target (newer_only overwrites).
						future := time.Now().Add(time.Hour)
						_ = os.Chtimes(a, future, future)
						_ = os.Chtimes(b, future.Add(time.Hour), future.Add(time.Hour))
						if err := os.MkdirAll(dst, 0o755); err != nil {
							t.Fatal(err)
						}
						if existing {
							writeTestFile(t, filepath.Join(dst, "f.txt"), "old")
						}
						fe := runEngine(t, nil, func(e *TransferEngine) {
							e.StartTransfer(context.Background(), op, NewLocalFileSource(), []string{a, b}, slowLocal(), dst, conflict, workers, 0)
						})
						all := contents(t, filepath.Join(root, "s"), dst)
						target := contents(t, dst)
						for _, c := range []string{"content of A", "content of B, longer"} {
							if countOf(all, c) == 0 {
								t.Fatalf("%q is gone: %q (errors %v)", c, all, fe.Errors)
							}
							if conflict != ConflictSkip && countOf(target, c) != 1 {
								t.Fatalf("%q not in the target once: %q (errors %v)", c, target, fe.Errors)
							}
						}
					})
				}
			}
		}
	}
}

// Identical content is still skipped, and under an overwriting policy the
// kept copy is not overwritten by another source afterwards.
func TestSkippedIdenticalTargetIsNotOverwrittenByTheNextSource(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "s", "a", "f.txt"), filepath.Join(root, "s", "b", "f.txt")
	dst := filepath.Join(root, "d")
	writeTestFile(t, a, "content of A")
	writeTestFile(t, b, "content of B, longer")
	writeTestFile(t, filepath.Join(dst, "f.txt"), "content of A")
	runEngine(t, nil, func(e *TransferEngine) {
		e.StartTransfer(context.Background(), OpMove, NewLocalFileSource(), []string{a, b}, NewLocalFileSource(), dst, ConflictMD5Verify, 1, 0)
	})
	got := contents(t, dst)
	if countOf(got, "content of A") != 1 || countOf(got, "content of B, longer") != 1 {
		t.Fatalf("target = %q", got)
	}
}

func TestCaseVariantNamesStayTwoFilesOnLocal(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs a case-sensitive file system")
	}
	root := t.TempDir()
	a, b := filepath.Join(root, "s", "F.txt"), filepath.Join(root, "s", "f.txt")
	dst := filepath.Join(root, "d")
	writeTestFile(t, a, "upper")
	writeTestFile(t, b, "lower")
	writeTestFile(t, filepath.Join(dst, "F.txt"), "old upper")
	writeTestFile(t, filepath.Join(dst, "f.txt"), "old lower")
	runEngine(t, nil, func(e *TransferEngine) {
		e.StartTransfer(context.Background(), OpMove, NewLocalFileSource(), []string{a, b}, NewLocalFileSource(), dst, ConflictOverwrite, 2, 0)
	})
	got := contents(t, dst)
	if fmt.Sprint(got) != fmt.Sprint([]string{"lower", "upper"}) {
		t.Fatalf("target = %q, want both overwritten in place", got)
	}
}

func TestDropboxCaseVariantSourcesDoNotShareATarget(t *testing.T) {
	for i, conflict := range []ConflictAction{ConflictOverwrite, ConflictSmartSkip, ConflictOverwrite, ConflictSmartSkip} {
		workers := 1 + i/2
		t.Run(fmt.Sprintf("%s_w%d", conflict, workers), func(t *testing.T) {
			fake := &fakeDropbox{files: map[string]string{}, modified: dropboxTestMtime}
			// Dropbox ignores letter case: the fake sees lowercase paths only.
			tgt := newDropboxTestSource(t, func(w http.ResponseWriter, r *http.Request) {
				if h := r.Header.Get("Dropbox-API-Arg"); h != "" {
					r.Header.Set("Dropbox-API-Arg", strings.ToLower(h))
				} else {
					b, _ := io.ReadAll(r.Body)
					r.Body = io.NopCloser(strings.NewReader(strings.ToLower(string(b))))
				}
				time.Sleep(20 * time.Millisecond)
				fake.ServeHTTP(w, r)
			})
			root := t.TempDir()
			a, b := filepath.Join(root, "a", "F.txt"), filepath.Join(root, "b", "f.txt")
			writeTestFile(t, a, "content of A")
			writeTestFile(t, b, "content of B, longer")
			runEngine(t, nil, func(e *TransferEngine) {
				e.StartTransfer(context.Background(), OpMove, NewLocalFileSource(), []string{a, b}, tgt, "/", conflict, workers, 0)
			})
			fake.mu.Lock()
			defer fake.mu.Unlock()
			var got []string
			for _, c := range fake.files {
				got = append(got, c)
			}
			all := append(got, contents(t, root)...)
			for _, c := range []string{"content of A", "content of B, longer"} {
				if countOf(all, c) == 0 {
					t.Fatalf("%q is gone: target %v", c, fake.files)
				}
			}
		})
	}
}

func TestWaiterForAReservedTargetIsCancellableAndPausable(t *testing.T) {
	e := NewTransferEngine(func(string, string) {}, nil)
	release, err := e.reserveTargets(context.Background(), "k")
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan error, 1)
	go func() {
		rel, err := e.reserveTargets(ctx, "other", "k")
		if err == nil {
			rel()
		}
		got <- err
	}()
	time.Sleep(50 * time.Millisecond)
	// A waiter holds nothing: its other key is free for anyone.
	other, err := e.reserveTargets(context.Background(), "other")
	if err != nil {
		t.Fatal(err)
	}
	other()
	cancel()
	select {
	case err := <-got:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled waiter returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled waiter still waits")
	}

	e.isPaused.Store(true)
	var acquired atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		if rel, err := e.reserveTargets(context.Background(), "k"); err == nil {
			acquired.Store(true)
			rel()
		}
	}()
	time.Sleep(50 * time.Millisecond)
	release()
	time.Sleep(300 * time.Millisecond)
	if acquired.Load() {
		t.Fatal("a paused waiter took the reservation")
	}
	e.isPaused.Store(false)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("resumed waiter still waits")
	}
	if !acquired.Load() {
		t.Fatal("resumed waiter did not get the reservation")
	}

	// Stop wakes a waiter too.
	release, _ = e.reserveTargets(context.Background(), "k")
	defer release()
	sctx, scancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() { _, err := e.reserveTargets(sctx, "k"); stopped <- err }()
	e.stopRequested.Store(true)
	scancel()
	select {
	case err := <-stopped:
		if err == nil {
			t.Fatal("stopped waiter got the reservation")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stopped waiter still waits")
	}
}

func TestFailedHolderReleasesItsTarget(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "s", "a", "f.txt"), filepath.Join(root, "s", "b", "f.txt")
	dst := filepath.Join(root, "d")
	writeTestFile(t, a, "content of A")
	writeTestFile(t, b, "content of B, longer")
	tgt := slowLocal()
	tgt.fail.Store(1)
	fe := runEngine(t, nil, func(e *TransferEngine) {
		e.StartTransfer(context.Background(), OpMove, NewLocalFileSource(), []string{a, b}, tgt, dst, ConflictOverwrite, 2, 0)
	})
	all := contents(t, filepath.Join(root, "s"), dst)
	if len(fe.Errors) != 1 || len(contents(t, dst)) != 1 || countOf(all, "content of A") != 1 || countOf(all, "content of B, longer") != 1 {
		t.Fatalf("errors=%v all=%q", fe.Errors, all)
	}
}

func TestIndependentTargetsStillRunInParallel(t *testing.T) {
	root := t.TempDir()
	dst := filepath.Join(root, "d")
	var items []string
	for i := 0; i < 8; i++ {
		p := filepath.Join(root, "s", fmt.Sprintf("f%d.txt", i))
		writeTestFile(t, p, "data")
		items = append(items, p)
	}
	tgt := &slowTarget{FileSource: NewLocalFileSource(), delay: 300 * time.Millisecond}
	start := time.Now()
	runEngine(t, nil, func(e *TransferEngine) {
		e.StartTransfer(context.Background(), OpMove, NewLocalFileSource(), items, tgt, dst, ConflictOverwrite, 8, 0)
	})
	elapsed := time.Since(start)
	t.Logf("8 files of 300ms with 8 workers: %v, peak %d uploads at once", elapsed, tgt.peak.Load())
	if tgt.peak.Load() != 8 || elapsed > 1500*time.Millisecond {
		t.Fatalf("peak=%d elapsed=%v", tgt.peak.Load(), elapsed)
	}
}

// reservationFixture: two sources whose names collide after the first one is
// renamed: x.txt (renamed to "x (1).txt") and x (1).txt.
func reservationFixture(t *testing.T) (qdb *QueueDB, a, b, dst string) {
	t.Helper()
	root := t.TempDir()
	a, b = filepath.Join(root, "s", "x.txt"), filepath.Join(root, "s", "x (1).txt")
	dst = filepath.Join(root, "d")
	writeTestFile(t, a, "content of A")
	writeTestFile(t, b, "content of B, longer")
	writeTestFile(t, filepath.Join(dst, "x.txt"), "old target")
	qdb, err := NewQueueDB(filepath.Join(root, "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = qdb.Close() })
	return qdb, a, b, dst
}

// firstRun leaves a job in which A was written under a generated name and B
// failed before it was written.
func firstRun(t *testing.T, qdb *QueueDB, a, b, dst string) (jobID string) {
	t.Helper()
	hook := func(task TransferTask) error {
		if task.SourcePath == b {
			return errors.New("refused by the test")
		}
		return nil
	}
	testHookBeforeTask.Store(&hook)
	defer testHookBeforeTask.Store(nil)
	runEngine(t, qdb, func(e *TransferEngine) {
		e.StartTransfer(context.Background(), OpMove, NewLocalFileSource(), []string{a, b}, NewLocalFileSource(), dst, ConflictSmartSkip, 1, 0)
	})
	if err := qdb.db.QueryRow(`SELECT id FROM queue_jobs`).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	return jobID
}

func assertBothInTarget(t *testing.T, dst string) {
	t.Helper()
	got := contents(t, dst)
	if countOf(got, "content of A") != 1 || countOf(got, "content of B, longer") != 1 {
		t.Fatalf("target = %q", got)
	}
}

func setOverwrite(t *testing.T, qdb *QueueDB, jobID string) {
	t.Helper()
	if _, err := qdb.db.Exec(`UPDATE queue_jobs SET conflict_policy = ? WHERE id = ?`, string(ConflictOverwrite), jobID); err != nil {
		t.Fatal(err)
	}
}

func TestResumedJobKeepsTheFilesItWroteEarlier(t *testing.T) {
	qdb, a, b, dst := reservationFixture(t)
	oldID := firstRun(t, qdb, a, b, dst)
	completed, err := qdb.GetCompletedItemPaths(oldID)
	if err != nil || len(completed) != 1 {
		t.Fatalf("completed=%v err=%v", completed, err)
	}
	// A new engine on the same database: what a restart and resume does.
	runEngine(t, qdb, func(e *TransferEngine) {
		details := detailsForPaths([]string{a, b})
		if _, err := e.startTransferDetails(context.Background(), OpMove, NewLocalFileSource(), details, NewLocalFileSource(), dst,
			ConflictOverwrite, 1, 0, completed, oldID, "", nil); err != nil {
			t.Fatal(err)
		}
	})
	assertBothInTarget(t, dst)
}

// A crash between the source deletion and the COMPLETED record leaves only the
// claim: it must protect the file all the same.
func TestClaimAloneProtectsAfterCrash(t *testing.T) {
	qdb, a, b, dst := reservationFixture(t)
	oldID := firstRun(t, qdb, a, b, dst)
	if _, err := qdb.db.Exec(`DELETE FROM queue_items WHERE job_id = ? AND status = 'COMPLETED'`, oldID); err != nil {
		t.Fatal(err)
	}
	runEngine(t, qdb, func(e *TransferEngine) {
		if _, err := e.startTransferDetails(context.Background(), OpMove, NewLocalFileSource(), detailsForPaths([]string{b}), NewLocalFileSource(), dst,
			ConflictOverwrite, 1, 0, nil, oldID, "", nil); err != nil {
			t.Fatal(err)
		}
	})
	assertBothInTarget(t, dst)
}

func TestRetryKeepsTheFilesTheJobWroteEarlier(t *testing.T) {
	qdb, a, b, dst := reservationFixture(t)
	jobID := firstRun(t, qdb, a, b, dst)
	setOverwrite(t, qdb, jobID)
	runEngine(t, qdb, func(e *TransferEngine) {
		if err := e.RetryFailedItems(jobID); err != nil {
			t.Fatal(err)
		}
	})
	assertBothInTarget(t, dst)
}

// Google Drive allows two files of one name in a folder: both tasks carry the
// same source path. Nothing may be lost.
func TestSamePathDriveSources(t *testing.T) {
	for _, op := range []OperationType{OpMove, OpCopy} {
		for _, conflict := range []ConflictAction{ConflictOverwrite, ConflictSmartSkip} {
			t.Run(fmt.Sprintf("%s_%s", op, conflict), func(t *testing.T) {
				src, m := newMockDriveSource(t, false)
				folder := m.AddFolder("root", "F")
				m.AddFile(&simulation.MockFile{ID: "one", Name: "dup.txt", Parents: []string{folder}, Content: []byte("content of one")})
				m.AddFile(&simulation.MockFile{ID: "two", Name: "dup.txt", Parents: []string{folder}, Content: []byte("content of two, longer")})
				m.SetLatency(simulation.EndpointAny, 20*time.Millisecond)
				dst := t.TempDir()
				fe := runEngine(t, nil, func(e *TransferEngine) {
					e.StartTransfer(context.Background(), op, src, []string{"/F"}, NewLocalFileSource(), dst, conflict, 2, 0)
				})
				all := contents(t, dst)
				for _, id := range []string{"one", "two"} {
					if f, ok := m.GetFile(id); ok && !f.Trashed {
						all = append(all, string(f.Content))
					}
				}
				t.Logf("target=%q kept+target=%q errors=%v", contents(t, dst), all, fe.Errors)
				for _, c := range []string{"content of one", "content of two, longer"} {
					if countOf(all, c) == 0 {
						t.Fatalf("%q is gone", c)
					}
				}
			})
		}
	}
}
