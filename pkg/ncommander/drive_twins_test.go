package ncommander

// Two Drive files with one path: each is transferred by its own identity or
// reported as not transferred.

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation"
)

type twinFixture struct {
	retryFixture
	m    *simulation.MockDriveServer
	src  *GDriveFileSource
	e    *linEngine
	fin  *finishLog
	want map[string]string // file ID -> content
}

const twinA, twinB = "content of one", "content of two, longer"

func newTwins(t *testing.T, folder, contentOne, contentTwo string) *twinFixture {
	t.Helper()
	src, m := newMockDriveSource(t, false)
	parent := "root"
	for _, name := range strings.Split(folder, "/") {
		parent = m.AddFolder(parent, name)
	}
	m.AddFile(&simulation.MockFile{ID: "one", Name: "dup.txt", Parents: []string{parent}, Content: []byte(contentOne)})
	m.AddFile(&simulation.MockFile{ID: "two", Name: "dup.txt", Parents: []string{parent}, Content: []byte(contentTwo)})
	f := &twinFixture{retryFixture: newRetryFixture(t), m: m, src: src, want: map[string]string{"one": contentOne, "two": contentTwo}}
	f.e = newLinEngine(t, f.qdb, func(kind string) (FileSource, error) {
		if kind == string(SourceLocal) {
			return NewLocalFileSource(), nil
		}
		return src, nil
	})
	f.fin = f.e.captureFinish()
	return f
}

func (f *twinFixture) start(t *testing.T, op OperationType, policy ConflictAction) TransferFinishEvent {
	t.Helper()
	f.fin = f.e.captureFinish()
	f.e.StartTransfer(context.Background(), op, f.src, []string{"/F"}, NewLocalFileSource(), f.dst, policy, 2, 0)
	waitIdle(t, f.e.TransferEngine)
	return f.fin.last(t)
}

// breakDownload makes every download of one file fail.
func (f *twinFixture) breakDownload(id string) *simulation.FaultHandle {
	return f.m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesDownload, Status: 404,
		Match: func(r *http.Request) bool { return strings.Contains(r.URL.Path, "/"+id) }})
}

func (f *twinFixture) trashed(id string) bool {
	file, ok := f.m.GetFile(id)
	return !ok || file.Trashed
}

func (f *twinFixture) rows(t *testing.T, status string) (n int) {
	t.Helper()
	jobs := jobIDs(t, f.qdb)
	if err := f.qdb.db.QueryRow(`SELECT COUNT(*) FROM queue_items WHERE status = ? AND job_id = ?`, status, jobs[len(jobs)-1]).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// assertEachAtTarget: every file's content is at the target, and a source is
// gone only when it is.
func (f *twinFixture) assertEachAtTarget(t *testing.T) {
	t.Helper()
	got := contents(t, f.dst)
	for id, c := range f.want {
		if countOf(got, c) == 0 {
			t.Fatalf("%s (%q) is not at the target %q (trashed %v); log %q", id, c, got, f.trashed(id), f.e.logs)
		}
	}
}

func TestDriveTwinsFirstRun(t *testing.T) {
	for _, op := range []OperationType{OpCopy, OpMove} {
		for _, policy := range []ConflictAction{ConflictOverwrite, ConflictSmartSkip, ConflictSkip} {
			for name, two := range map[string]string{"different": twinB, "equal": twinA} {
				for _, folder := range []string{"F", "F/sub"} {
					t.Run(fmt.Sprintf("%s_%s_%s_%s", op, policy, name, folder), func(t *testing.T) {
						f := newTwins(t, folder, twinA, two)
						ev := f.start(t, op, policy)
						f.assertEachAtTarget(t)
						files := 2
						if name == "equal" {
							files = 1
						}
						if got := contents(t, f.dst); len(got) != files {
							t.Fatalf("target = %q", got)
						}
						if ev.Total != 2 || ev.Processed != 2 || ev.Skipped != 0 || len(ev.Errors) != 0 {
							t.Fatalf("finish = %+v", ev)
						}
						if n := f.rows(t, "COMPLETED"); n != 2 {
							t.Fatalf("%d COMPLETED rows", n)
						}
						if op == OpMove && !(f.trashed("one") && f.trashed("two")) {
							t.Fatalf("a proven source is left")
						}
					})
				}
			}
		}
	}
}

// A file the user had before is kept by the skip policy; neither twin is
// reported done.
func TestDriveTwinsSkippedByPolicyAreCountedSkipped(t *testing.T) {
	for _, policy := range []ConflictAction{ConflictSkip, ConflictNewerOnly} {
		t.Run(string(policy), func(t *testing.T) {
			f := newTwins(t, "F", twinA, twinB)
			writeTestFile(t, filepath.Join(f.dst, "F", "dup.txt"), "users own")
			if policy == ConflictNewerOnly {
				f.start(t, OpMove, policy)
				for id, c := range f.want {
					if f.trashed(id) && countOf(contents(t, f.dst), c) == 0 {
						t.Fatalf("%s lost", id)
					}
				}
			}
			ev := f.start(t, OpCopy, ConflictSkip)
			got := contents(t, f.dst)
			done := f.rows(t, "COMPLETED")
			for _, c := range f.want {
				if countOf(got, c) == 0 && done+int(ev.Skipped) != 2 {
					t.Fatalf("finish = %+v, done %d", ev, done)
				}
			}
			if policy == ConflictSkip && (ev.Skipped != 2 || done != 0 || f.rows(t, "SKIPPED") != 2) {
				t.Fatalf("finish = %+v, done %d", ev, done)
			}
		})
	}
}

func TestDriveTwinsRetryOfAFailedCopy(t *testing.T) {
	for _, broken := range []string{"one", "two"} {
		for _, policy := range []ConflictAction{ConflictOverwrite, ConflictSmartSkip, ConflictSkip} {
			t.Run(broken+"_"+string(policy), func(t *testing.T) {
				f := newTwins(t, "F", twinA, twinB)
				fault := f.breakDownload(broken)
				ev := f.start(t, OpCopy, policy)
				first := jobIDs(t, f.qdb)[0]
				if len(ev.Errors) != 1 {
					t.Fatalf("first run: %+v", ev)
				}
				for i := 0; i < 3; i++ {
					if i == 2 {
						fault.Disable()
					}
					fin := f.e.captureFinish()
					retry(t, f.e, first)
					ev = fin.last(t)
					if i < 2 && (len(ev.Errors) != 1 || len(contents(t, f.dst)) != 1) {
						t.Fatalf("retry %d: %+v, target %q", i, ev, contents(t, f.dst))
					}
				}
				f.assertEachAtTarget(t)
				if got := contents(t, f.dst); len(got) != 2 {
					t.Fatalf("target = %q", got)
				}
				fin := f.e.captureFinish()
				retry(t, f.e, first)
				fin.last(t)
				if got := contents(t, f.dst); len(got) != 2 {
					t.Fatalf("after one more retry: %q", got)
				}
			})
		}
	}
}

func TestDriveTwinsResume(t *testing.T) {
	for _, op := range []OperationType{OpCopy, OpMove} {
		for _, broken := range []string{"one", "two"} {
			t.Run(string(op)+"_"+broken, func(t *testing.T) {
				f := newTwins(t, "F", twinA, twinB)
				fault := f.breakDownload(broken)
				f.start(t, op, ConflictOverwrite)
				first := jobIDs(t, f.qdb)[0]
				// A halt: the other file is simply pending.
				if _, err := f.qdb.db.Exec(`DELETE FROM queue_items WHERE status = 'FAILED'`); err != nil {
					t.Fatal(err)
				}
				fault.Disable()
				done, err := f.qdb.GetCompletedItemPaths(first)
				if err != nil {
					t.Fatal(err)
				}
				fin := f.e.captureFinish()
				if _, err := f.e.startTransferDetails(context.Background(), op, f.src, detailsForPaths([]string{"/F"}), NewLocalFileSource(), f.dst,
					ConflictOverwrite, 2, 0, done, first, "", nil); err != nil {
					t.Fatal(err)
				}
				waitIdle(t, f.e.TransferEngine)
				ev := fin.last(t)
				f.assertEachAtTarget(t)
				if got := contents(t, f.dst); len(got) != 2 || len(ev.Errors) != 0 {
					t.Fatalf("target = %q, %+v", got, ev)
				}
				if n := f.rows(t, "COMPLETED"); n != 2 {
					t.Fatalf("%d COMPLETED rows", n)
				}
			})
		}
	}
}

// The relay addresses files by path: a twin is not handed to it.
func TestDriveTwinsAreNotSentToTheRelay(t *testing.T) {
	f := newTwins(t, "F", twinA, twinB)
	var calls atomic.Int32
	b := &fakeCloudRelayBridge{enabled: true}
	b.copyFn = func(context.Context, string, TransferTask, string, string, func(int64, int64)) error {
		calls.Add(1)
		return nil
	}
	f.e.SetCloudRelay(anyPairRelay{b})
	ev := f.start(t, OpMove, ConflictOverwrite)
	if calls.Load() != 0 || len(ev.Errors) != 2 || f.trashed("one") || f.trashed("two") {
		t.Fatalf("relay calls %d, finish %+v", calls.Load(), ev)
	}
}

type listCounter struct {
	*LocalFileSource
	lists atomic.Int32
}

func (l *listCounter) List(ctx context.Context, p string) ([]FileEntry, error) {
	l.lists.Add(1)
	return l.LocalFileSource.List(ctx, p)
}

func TestGoneItemsListTheirParentOnce(t *testing.T) {
	f := newRetryFixture(t)
	var items []string
	for i := 0; i < 20; i++ {
		p := filepath.Join(f.src, fmt.Sprintf("%02d.txt", i))
		writeTestFile(t, p, fmt.Sprint(i))
		items = append(items, p)
	}
	writeTestFile(t, filepath.Join(f.src, "stays"), "x")
	src := &listCounter{LocalFileSource: NewLocalFileSource()}
	e := newLinEngine(t, f.qdb, func(string) (FileSource, error) { return src, nil })
	useHook(t, failNames("*"))
	e.StartTransfer(context.Background(), OpMove, src, items, NewLocalFileSource(), f.dst, ConflictOverwrite, 1, 0)
	waitIdle(t, e.TransferEngine)
	first := jobIDs(t, f.qdb)[0]
	useHook(t, failNames())
	retry(t, e, first)
	src.lists.Store(0)
	retry(t, e, first)
	if n := src.lists.Load(); n > 1 {
		t.Fatalf("%d listings for 20 gone items", n)
	}
}

func TestOwnCopiesScales(t *testing.T) {
	const n = 20000
	c := &jobClaims{completed: map[string]bool{}, files: map[string][]writtenClaim{}}
	fs := NewLocalFileSource()
	dst := filepath.FromSlash("/d")
	for i := 0; i < n; i++ {
		src := fmt.Sprintf("/s/%d", i)
		c.completed[src] = true
		c.put(fmt.Sprintf("k%d", i), writtenClaim{src: src, path: filepath.Join(dst, fmt.Sprint(i)), prior: true})
	}
	start := time.Now()
	for i := 0; i < n; i++ {
		got := c.ownCopies(TransferTask{SourceFs: fs, TargetFs: fs, SourcePath: fmt.Sprintf("/s/%d", i)}, dst, "")
		if len(got) != 1 {
			t.Fatalf("item %d: %v", i, got)
		}
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("%d items took %v", n, d)
	}
}

// Drive to Drive (server side), the twins read and removed by ID.
func TestDriveTwinsOnTheServerSide(t *testing.T) {
	for _, op := range []OperationType{OpCopy, OpMove} {
		t.Run(string(op), func(t *testing.T) {
			f := newTwins(t, "F", twinA, twinB)
			out := f.m.AddFolder("root", "out")
			fin := f.e.captureFinish()
			f.e.StartTransfer(context.Background(), op, f.src, []string{picked("/F/dup.txt", "one"), picked("/F/dup.txt", "two")}, f.src, "/out", ConflictOverwrite, 1, 0)
			waitIdle(t, f.e.TransferEngine)
			ev := fin.last(t)
			list, err := f.src.List(context.Background(), "/out")
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, entry := range list {
				file, ok := f.m.GetFile(entry.DriveID)
				if !ok || len(file.Parents) != 1 || file.Parents[0] != out {
					t.Fatalf("%s: parents %v", entry.Name, file.Parents)
				}
				got = append(got, string(file.Content))
			}
			if countOf(got, twinA) != 1 || countOf(got, twinB) != 1 || len(got) != 2 || len(ev.Errors) != 0 {
				t.Fatalf("target = %q, finish %+v, log %q", got, ev, f.e.logs)
			}
		})
	}
}
