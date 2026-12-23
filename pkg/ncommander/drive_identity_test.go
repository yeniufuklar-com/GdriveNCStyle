package ncommander

// A Drive source file is read, proven and deleted by one ID: the listed or the
// picked one.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation"
)

// picked is an item as the panel sends it.
func picked(p, id string) string {
	return fmt.Sprintf(`{"path":%q,"name":%q,"is_dir":false,"drive_id":%q}`, p, p[strings.LastIndex(p, "/")+1:], id)
}

func (f *twinFixture) folderID(t *testing.T, p string) string {
	t.Helper()
	id, err := f.src.ResolveFolderID(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// run transfers items to the local target.
func (f *twinFixture) run(t *testing.T, op OperationType, policy ConflictAction, items ...string) TransferFinishEvent {
	t.Helper()
	f.fin = f.e.captureFinish()
	f.e.StartTransfer(context.Background(), op, f.src, items, NewLocalFileSource(), f.dst, policy, 4, 0)
	waitIdle(t, f.e.TransferEngine)
	return f.fin.last(t)
}

func (f *twinFixture) assertTrashed(t *testing.T, want map[string]bool) {
	t.Helper()
	for id, w := range want {
		if f.trashed(id) != w {
			t.Fatalf("%s trashed = %v, want %v; log %q", id, !w, w, f.e.logs)
		}
	}
}

// A same-name upload appears after the file was read, before it is deleted.
func TestDriveMoveDeletesTheFileItRead(t *testing.T) {
	for _, newID := range []string{"a-new", "z-new"} {
		for _, twins := range []int{0, 20} {
			t.Run(fmt.Sprintf("%s_%d", newID, twins), func(t *testing.T) {
				f := newTwins(t, "F", twinA, twinB)
				dir := f.folderID(t, "/F")
				f.m.AddFile(&simulation.MockFile{ID: "solo", Name: "solo.txt", Parents: []string{dir}, Content: []byte("solo content")})
				want := map[string]bool{"solo": true, newID: false}
				for i := 0; i < twins; i++ {
					id := fmt.Sprintf("twin%02d", i)
					f.m.AddFile(&simulation.MockFile{ID: id, Name: "many.txt", Parents: []string{dir}, Content: []byte("twin content " + id)})
					f.want[id], want[id] = "twin content "+id, true
				}
				f.want["solo"] = "solo content"
				var once sync.Once
				f.m.SetBeforeRespond(func(ep simulation.Endpoint, r *http.Request) {
					if ep == simulation.EndpointFilesDownload && strings.Contains(r.URL.Path, "/solo") {
						once.Do(func() {
							f.m.AddFile(&simulation.MockFile{ID: newID, Name: "solo.txt", Parents: []string{dir}, Content: []byte("never copied")})
							f.src.InvalidateFolderIndex("/F")
						})
					}
				})
				ev := f.start(t, OpMove, ConflictOverwrite)
				if len(ev.Errors) != 0 {
					t.Fatalf("finish = %+v", ev)
				}
				f.assertEachAtTarget(t)
				f.assertTrashed(t, want)
			})
		}
	}
}

func TestDrivePickedFileOnly(t *testing.T) {
	const p = "/F/dup.txt"
	other := map[string]string{"one": "two", "two": "one"}
	for _, op := range []OperationType{OpCopy, OpMove} {
		for id, left := range other {
			t.Run(string(op)+"_"+id, func(t *testing.T) {
				f := newTwins(t, "F", twinA, twinB)
				ev := f.run(t, op, ConflictOverwrite, picked(p, id))
				got := contents(t, f.dst)
				if len(got) != 1 || countOf(got, f.want[id]) != 1 || ev.Total != 1 || ev.Processed != 1 || len(ev.Errors) != 0 {
					t.Fatalf("target = %q, finish %+v", got, ev)
				}
				f.assertTrashed(t, map[string]bool{id: op == OpMove, left: false})
			})
		}
		t.Run(string(op)+"_both", func(t *testing.T) {
			f := newTwins(t, "F", twinA, twinB)
			ev := f.run(t, op, ConflictOverwrite, picked(p, "one"), picked(p, "two"), picked(p, "one"))
			f.assertEachAtTarget(t)
			if got := contents(t, f.dst); len(got) != 2 || ev.Processed != 2 {
				t.Fatalf("target = %q, finish %+v", got, ev)
			}
			f.assertTrashed(t, map[string]bool{"one": op == OpMove, "two": op == OpMove})
		})
	}
	t.Run("gone", func(t *testing.T) {
		f := newTwins(t, "F", twinA, twinB)
		ev := f.run(t, OpMove, ConflictOverwrite, picked(p, "gone"))
		if got := contents(t, f.dst); len(got) != 0 || ev.Skipped != 1 {
			t.Fatalf("target = %q, finish %+v", got, ev)
		}
		f.assertTrashed(t, map[string]bool{"one": false, "two": false})
	})
}

// Without an ID a move does not guess; a copy takes both and says so.
func TestDriveAmbiguousPathWithoutID(t *testing.T) {
	f := newTwins(t, "F", twinA, twinB)
	f.m.AddFile(&simulation.MockFile{ID: "ok", Name: "ok.txt", Parents: []string{f.folderID(t, "/F")}, Content: []byte("fine")})
	ev := f.run(t, OpMove, ConflictOverwrite, "/F/dup.txt", "/F/ok.txt")
	if len(ev.Errors) != 1 || !strings.Contains(ev.Errors[0], "/F/dup.txt") || len(contents(t, f.dst)) != 1 || f.rows(t, "FAILED") != 1 {
		t.Fatalf("target = %q, finish %+v", contents(t, f.dst), ev)
	}
	f.assertTrashed(t, map[string]bool{"one": false, "two": false, "ok": true})

	ev = f.run(t, OpCopy, ConflictOverwrite, "/F/dup.txt")
	f.assertEachAtTarget(t)
	if ev.Processed != 2 || !f.e.logged("WARNING", "/F/dup.txt", "2") {
		t.Fatalf("finish %+v, log %q", ev, f.e.logs)
	}
}

// Folders are walked by path: one of two same-named folders is not guessed.
func TestDriveTwinFolderIsNotGuessed(t *testing.T) {
	f := newTwins(t, "F", twinA, twinB)
	second := f.m.AddFolder("root", "F")
	f.m.AddFile(&simulation.MockFile{ID: "inner", Name: "x.txt", Parents: []string{second}, Content: []byte("x")})
	for _, op := range []OperationType{OpCopy, OpMove} {
		ev := f.run(t, op, ConflictOverwrite, fmt.Sprintf(`{"path":"/F","name":"F","is_dir":true,"drive_id":%q}`, second))
		if len(ev.Errors) != 1 || len(contents(t, f.dst)) != 0 {
			t.Fatalf("%s: target = %q, finish %+v", op, contents(t, f.dst), ev)
		}
	}
	f.assertTrashed(t, map[string]bool{"one": false, "two": false, "inner": false})
}

func TestDrivePickedFileRetry(t *testing.T) {
	const p = "/F/dup.txt"
	for _, op := range []OperationType{OpCopy, OpMove} {
		for _, items := range [][]string{{picked(p, "two")}, {picked(p, "one"), picked(p, "two")}} {
			t.Run(fmt.Sprintf("%s_%d", op, len(items)), func(t *testing.T) {
				f := newTwins(t, "F", twinA, twinB)
				fault := f.breakDownload("two")
				f.run(t, op, ConflictOverwrite, items...)
				fault.Disable()
				fin := f.e.captureFinish()
				retry(t, f.e, jobIDs(t, f.qdb)[0])
				ev := fin.last(t)
				got := contents(t, f.dst)
				if len(got) != len(items) || countOf(got, twinB) != 1 || len(ev.Errors) != 0 {
					t.Fatalf("target = %q, finish %+v", got, ev)
				}
				f.assertTrashed(t, map[string]bool{"one": op == OpMove && len(items) == 2, "two": op == OpMove})
			})
		}
	}
	// A failed child of a moved folder: both files belonged to the job.
	t.Run("folder", func(t *testing.T) {
		f := newTwins(t, "F", twinA, twinB)
		one, two := f.breakDownload("one"), f.breakDownload("two")
		f.start(t, OpMove, ConflictOverwrite)
		one.Disable()
		two.Disable()
		retry(t, f.e, jobIDs(t, f.qdb)[0])
		f.assertEachAtTarget(t)
		f.assertTrashed(t, map[string]bool{"one": true, "two": true})
	})
}

func driveManager(f *twinFixture) *Manager {
	mgr := NewManager(nil, nil, nil)
	mgr.gdriveSource = f.src
	return mgr
}

func TestDriveDeletePickedFile(t *testing.T) {
	const p = "/F/dup.txt"
	ctx := context.Background()
	for _, id := range []string{"one", "two"} {
		f := newTwins(t, "F", twinA, twinB)
		mgr := driveManager(f)
		sum, err := mgr.DeleteSummary(ctx, "gdrive", []string{picked(p, id)}, 0)
		if err != nil || sum.TotalBytes != int64(len(f.want[id])) || sum.Items[0].Name != "dup.txt" || sum.Items[0].Path != p {
			t.Fatalf("summary %+v, %v", sum, err)
		}
		if err := mgr.Delete(ctx, "gdrive", []string{picked(p, id)}); err != nil {
			t.Fatal(err)
		}
		f.assertTrashed(t, map[string]bool{"one": id == "one", "two": id == "two"})
		if err := mgr.Delete(ctx, "gdrive", []string{picked(p, id)}); err == nil {
			t.Fatal("deleting a file that is gone reported success")
		}
		f.assertTrashed(t, map[string]bool{"one": id == "one", "two": id == "two"})
		// The path names one file now.
		if err := mgr.Delete(ctx, "gdrive", []string{p}); err != nil {
			t.Fatal(err)
		}
		f.assertTrashed(t, map[string]bool{"one": true, "two": true})
	}
	f := newTwins(t, "F", twinA, twinB)
	if err := driveManager(f).Delete(ctx, "gdrive", []string{p}); err == nil || !strings.Contains(err.Error(), p) {
		t.Fatalf("ambiguous delete: %v", err)
	}
	f.assertTrashed(t, map[string]bool{"one": false, "two": false})
	if err := driveManager(f).Delete(ctx, "gdrive", []string{picked(p, "two"), picked(p, "one")}); err != nil {
		t.Fatal(err)
	}
	f.assertTrashed(t, map[string]bool{"one": true, "two": true})
}

func TestDriveDeleteSummaryOfAPickedFolder(t *testing.T) {
	f := newTwins(t, "F/sub", twinA, twinB)
	id := f.folderID(t, "/F")
	sum, err := driveManager(f).DeleteSummary(context.Background(), "gdrive",
		[]string{fmt.Sprintf(`{"path":"/F","name":"F","is_dir":true,"drive_id":%q}`, id)}, 0)
	if err != nil || sum.TotalFiles != 2 || sum.TotalDirs != 1 || !sum.HasNonEmpty {
		t.Fatalf("summary %+v, %v", sum, err)
	}
}

// Skip on a move keeps the source, also when the user's file is identical.
func TestDriveTwinSkipOnMoveKeepsTheSource(t *testing.T) {
	f := newTwins(t, "F", twinA, twinB)
	writeTestFile(t, filepath.Join(f.dst, "F", "dup.txt"), twinA)
	ev := f.start(t, OpMove, ConflictSkip)
	f.assertTrashed(t, map[string]bool{"one": false, "two": false})
	if ev.Skipped != 2 || f.rows(t, "SKIPPED") != 2 {
		t.Fatalf("finish = %+v", ev)
	}
}

func TestDriveListingScales(t *testing.T) {
	const n = 20000
	entries := make([]FileEntry, n)
	for i := range entries {
		entries[i] = FileEntry{Name: fmt.Sprintf("%05d.txt", i/2), DriveID: fmt.Sprint(i)}
	}
	start := time.Now()
	l := newDriveListing(SourceGDrive, entries)
	for i := range entries {
		if !l.shared(entries[i].Name) || l.withID(entries[i].DriveID) != &entries[i] {
			t.Fatalf("entry %d", i)
		}
	}
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Fatalf("%d entries took %v", n, d)
	}
}

// Twins cost the metadata calls of files with their own names.
func TestDriveTwinsCostNoExtraCalls(t *testing.T) {
	const n = 20
	for _, target := range []string{"local", "drive"} {
		for _, op := range []OperationType{OpCopy, OpMove} {
			t.Run(target+"_"+string(op), func(t *testing.T) {
				calls := func(twins bool) (get, list int64) {
					f := newTwins(t, "seed", twinA, twinB)
					dir := f.m.AddFolder("root", "F")
					f.m.AddFolder("root", "out")
					for i := 0; i < n; i++ {
						name := "dup.txt"
						if !twins {
							name = fmt.Sprintf("%02d.txt", i)
						}
						f.m.AddFile(&simulation.MockFile{ID: fmt.Sprintf("f%02d", i), Name: name, Parents: []string{dir}, Content: []byte(fmt.Sprintf("content %02d", i))})
					}
					f.m.ResetCounters()
					fin := f.e.captureFinish()
					var tgt FileSource = NewLocalFileSource()
					dst := f.dst
					if target == "drive" {
						tgt, dst = f.src, "/out"
					}
					f.e.StartTransfer(context.Background(), op, f.src, []string{"/F"}, tgt, dst, ConflictRename, 1, 0)
					waitIdle(t, f.e.TransferEngine)
					if ev := fin.last(t); ev.Processed != n || len(ev.Errors) != 0 {
						t.Fatalf("finish = %+v", ev)
					}
					return f.m.Calls(simulation.EndpointFilesGet), f.m.Calls(simulation.EndpointFilesList)
				}
				sGet, sList := calls(false)
				tGet, tList := calls(true)
				t.Logf("%d files: single get %d list %d, twins get %d list %d", n, sGet, sList, tGet, tList)
				if tGet > sGet || tList > sList || sGet > 1 {
					t.Fatalf("single get %d list %d, twins get %d list %d", sGet, sList, tGet, tList)
				}
			})
		}
	}
}

// The relay reads by path: a move whose copy is proven by size alone keeps the
// source when the path came to name another file too.
func TestRelayMoveKeepsASourceThatBecameAmbiguous(t *testing.T) {
	for _, upload := range []bool{false, true} {
		t.Run(fmt.Sprint(upload), func(t *testing.T) {
			f := newTwins(t, "seed", twinA, twinB)
			dir := f.m.AddFolder("root", "F")
			f.m.AddFile(&simulation.MockFile{ID: "solo", Name: "solo.txt", Parents: []string{dir}, Content: []byte("aaaa")})
			b := &fakeCloudRelayBridge{enabled: true}
			b.copyFn = func(_ context.Context, _ string, _ TransferTask, targetDir string, name string, _ func(int64, int64)) error {
				target := filepath.Join(targetDir, name)
				content := "aaaa"
				if upload {
					content = "bbbb"
					f.m.AddFile(&simulation.MockFile{ID: "new", Name: "solo.txt", Parents: []string{dir}, Content: []byte(content)})
				}
				if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
					return err
				}
				return os.WriteFile(target, []byte(content), 0o644)
			}
			f.e.SetCloudRelay(anyPairRelay{b})
			ev := f.start(t, OpMove, ConflictOverwrite)
			if f.trashed("solo") == upload || (len(ev.Errors) == 1) != upload {
				t.Fatalf("trashed %v, finish %+v, log %q", f.trashed("solo"), ev, f.e.logs)
			}
		})
	}
}

func TestRelayServerJobRefusesTwins(t *testing.T) {
	f := newTwins(t, "F", twinA, twinB)
	f.m.AddFile(&simulation.MockFile{ID: "ok", Name: "ok.txt", Parents: []string{f.folderID(t, "/F")}, Content: []byte("fine")})
	for item, refused := range map[string]bool{picked("/F/dup.txt", "one"): true, "/F/dup.txt": true, picked("/F/ok.txt", "ok"): false, "/F": false} {
		if err := refuseRelayTwins(context.Background(), f.src, []string{item}); (err != nil) != refused {
			t.Fatalf("%s: %v", item, err)
		}
	}
}

func TestDeduplicateSelectedTwins(t *testing.T) {
	const p = "/F/dup.txt"
	f := newTwins(t, "F", twinA, twinA)
	mgr := driveManager(f)
	// One file twice is not its own duplicate; it is the only copy picked.
	if _, err := mgr.transferEngine.DeduplicateFilesInDirectory(context.Background(), f.src, "/F", []string{picked(p, "one"), picked(p, "two")}); err != nil {
		t.Fatal(err)
	}
	if f.trashed("one") == f.trashed("two") {
		t.Fatalf("trashed: one %v, two %v", f.trashed("one"), f.trashed("two"))
	}
}

// Merging a folder that holds twins loses none of them.
func TestMergeFoldersWithTwins(t *testing.T) {
	f := newTwins(t, "A/x", twinA, twinB)
	f.m.AddFolder("root", "B")
	mgr := driveManager(f)
	tasks, _, _, err := mgr.transferEngine.scanAndPrepareTasksDetailed(context.Background(), OpMove, f.src,
		[]QueueItemDetail{{Path: "/A/x/dup.txt", DriveID: "one"}, {Path: "/A/x/dup.txt", DriveID: "two"}}, f.src, "/B")
	if err != nil || len(tasks) != 2 {
		t.Fatalf("%d tasks, %v", len(tasks), err)
	}
	for _, task := range tasks {
		_ = mgr.transferEngine.executeTask(context.Background(), 1, task, ConflictSmartSkip)
	}
	f.assertTrashed(t, map[string]bool{"one": false, "two": false})
	for id, c := range f.want {
		if file, _ := f.m.GetFile(id); string(file.Content) != c {
			t.Fatalf("%s holds %q", id, file.Content)
		}
	}
}

// Two folders of one name inside a selected folder: neither is walked, one
// FAILED item says so, everything else is transferred.
func TestDriveNestedTwinFoldersFail(t *testing.T) {
	for _, nested := range []string{"F", "F/x/y"} {
		for _, target := range []string{"local", "drive"} {
			for _, op := range []OperationType{OpCopy, OpMove} {
				t.Run(strings.ReplaceAll(nested, "/", "_")+"_"+target+"_"+string(op), func(t *testing.T) {
					f := newTwins(t, "seed", twinA, twinB)
					var parents []string
					dir := "root"
					for _, name := range strings.Split(nested, "/") {
						dir = f.m.AddFolder(dir, name)
						parents = append(parents, dir)
					}
					subA, subB, other := f.m.AddFolder(dir, "sub"), f.m.AddFolder(dir, "sub"), f.m.AddFolder(dir, "other")
					for id, parent := range map[string]string{"a": subA, "b": subB, "ok": dir, "c": other} {
						f.m.AddFile(&simulation.MockFile{ID: id, Name: id + ".txt", Parents: []string{parent}, Content: []byte("content " + id)})
					}
					var tgt FileSource = NewLocalFileSource()
					dst := f.dst
					if target == "drive" {
						f.m.AddFolder("root", "out")
						tgt, dst = f.src, "/out"
					}
					at := func(rel string) bool {
						if target == "drive" {
							found, _ := f.m.FindPath("out/" + nested + "/" + rel)
							return len(found) > 0
						}
						_, err := os.Stat(filepath.Join(dst, filepath.FromSlash(nested), filepath.FromSlash(rel)))
						return err == nil
					}
					sub := "/" + nested + "/sub"
					check := func(step string, ev TransferFinishEvent, total int64) {
						t.Helper()
						if len(ev.Errors) != 1 || !strings.Contains(ev.Errors[0], sub) || ev.Total != total || ev.Processed != total || f.rows(t, "FAILED") != 1 {
							t.Fatalf("%s: finish %+v, FAILED %d", step, ev, f.rows(t, "FAILED"))
						}
						if !f.e.logged("ERROR", sub) {
							t.Fatalf("%s: log %q", step, f.e.logs)
						}
						if !at("ok.txt") || !at("other/c.txt") || at("sub") {
							t.Fatalf("%s: ok %v, c %v, sub %v", step, at("ok.txt"), at("other/c.txt"), at("sub"))
						}
						for _, id := range append([]string{"a", "b", subA, subB}, parents...) {
							file, ok := f.m.GetFile(id)
							if !ok || file.Trashed || (id == "a" && file.Parents[0] != subA) || (id == "b" && file.Parents[0] != subB) {
								t.Fatalf("%s: %s did not stay: %+v", step, id, file)
							}
						}
					}
					fin := f.e.captureFinish()
					f.e.StartTransfer(context.Background(), op, f.src, []string{"/F"}, tgt, dst, ConflictOverwrite, 2, 0)
					waitIdle(t, f.e.TransferEngine)
					check("first", fin.last(t), 3)
					first := jobIDs(t, f.qdb)[0]

					for i := 0; i < 2; i++ {
						fin = f.e.captureFinish()
						retry(t, f.e, first)
						check("retry", fin.last(t), 1)
					}

					// Resume, even with the path among the completed ones.
					total := int64(3)
					if op == OpMove {
						total = 1
					}
					fin = f.e.captureFinish()
					if _, err := f.e.startTransferDetails(context.Background(), op, f.src, detailsForPaths([]string{"/F"}), tgt, dst, ConflictOverwrite, 2, 0,
						map[string]struct{}{sub: {}, "/" + nested + "/ok.txt": {}, "/" + nested + "/other/c.txt": {}}, first, "", nil); err != nil {
						t.Fatal(err)
					}
					waitIdle(t, f.e.TransferEngine)
					check("resume", fin.last(t), total)
				})
			}
		}
	}
}

// The merge scan refuses them too, nested or directly in the merged folder.
func TestMergeScanRefusesTwinFolders(t *testing.T) {
	f := newTwins(t, "F/sub", twinA, twinB)
	dir := f.folderID(t, "/F")
	second := f.m.AddFolder(dir, "sub")
	f.src.InvalidateFolderIndex("/F")
	for _, item := range []QueueItemDetail{{Path: "/F"}, {Path: "/F/sub", Name: "sub", IsDir: true, DriveID: second}} {
		tasks, _, _, err := f.e.scanAndPrepareTasksDetailed(context.Background(), OpMove, f.src, []QueueItemDetail{item}, f.src, "/out")
		if err != nil || len(tasks) != 1 {
			t.Fatalf("%s: %d tasks, %v", item.Path, len(tasks), err)
		}
		if err := f.e.executeTask(context.Background(), 1, tasks[0], ConflictSmartSkip); err == nil || !strings.Contains(err.Error(), "/F/sub") {
			t.Fatalf("%s: %v", item.Path, err)
		}
	}
	f.assertTrashed(t, map[string]bool{"one": false, "two": false})
}

func TestDriveDeleteOfOneFileDoesNotListItsFolder(t *testing.T) {
	ctx := context.Background()
	f := newTwins(t, "F", twinA, twinB)
	dir := f.folderID(t, "/F")
	for i := 0; i < 2500; i++ {
		f.m.AddFile(&simulation.MockFile{ID: fmt.Sprintf("n%04d", i), Name: fmt.Sprintf("%04d.txt", i), Parents: []string{dir}, Content: []byte("x")})
	}
	f.m.AddFile(&simulation.MockFile{ID: "top", Name: "top.txt", Parents: []string{"root"}, Content: []byte("x")})
	mgr := driveManager(f)
	for item, id := range map[string]string{picked("/F/dup.txt", "two"): "two", picked("/top.txt", "top"): "top"} {
		if _, err := f.src.List(ctx, "/F"); err != nil { // the panel
			t.Fatal(err)
		}
		f.m.ResetCounters()
		sum, err := mgr.DeleteSummary(ctx, "gdrive", []string{item}, 0)
		if err != nil || sum.TotalFiles != 1 {
			t.Fatalf("summary %+v, %v", sum, err)
		}
		if err := mgr.Delete(ctx, "gdrive", []string{item}); err != nil {
			t.Fatal(err)
		}
		if get, list := f.m.Calls(simulation.EndpointFilesGet), f.m.Calls(simulation.EndpointFilesList); get != 2 || list != 0 {
			t.Fatalf("%s: files.get %d, files.list %d", id, get, list)
		}
		f.assertTrashed(t, map[string]bool{id: true, "one": false})
	}
}

// The picked file was renamed, moved away or trashed since: nothing is deleted.
func TestDriveDeleteChecksThePickedFile(t *testing.T) {
	f := newTwins(t, "F", twinA, twinB)
	elsewhere := f.m.AddFolder("root", "G")
	dir := f.folderID(t, "/F")
	f.m.AddFile(&simulation.MockFile{ID: "renamed", Name: "new.txt", Parents: []string{dir}, Content: []byte("x")})
	f.m.AddFile(&simulation.MockFile{ID: "moved", Name: "dup.txt", Parents: []string{elsewhere}, Content: []byte("x")})
	f.m.AddFile(&simulation.MockFile{ID: "trashed", Name: "dup.txt", Parents: []string{dir}, Content: []byte("x"), Trashed: true})
	for _, id := range []string{"renamed", "moved", "trashed", "unknown"} {
		if err := driveManager(f).Delete(context.Background(), "gdrive", []string{picked("/F/dup.txt", id)}); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: %v", id, err)
		}
	}
	f.assertTrashed(t, map[string]bool{"renamed": false, "moved": false, "one": false, "two": false})
}
