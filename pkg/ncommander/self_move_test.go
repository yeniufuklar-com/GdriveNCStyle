package ncommander

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation"
)

var selfMoveConflicts = []ConflictAction{
	ConflictSmartSkip, ConflictOverwrite, ConflictAlwaysOverwrite, ConflictSkip,
	ConflictNewerOnly, ConflictMD5Verify, ConflictKeepBoth, ConflictRename, "",
}

// runToFinish runs one job through StartTransfer and returns its finish event.
func runToFinish(t *testing.T, op OperationType, src FileSource, items []string, tgt FileSource, dir string, conflict ConflictAction) TransferFinishEvent {
	t.Helper()
	done := make(chan TransferFinishEvent, 1)
	e := NewTransferEngine(func(string, string) {}, func(_ string, data interface{}) {
		if fe, ok := data.(TransferFinishEvent); ok {
			done <- fe
		}
	})
	e.StartTransfer(context.Background(), op, src, items, tgt, dir, conflict, 2, 0)
	select {
	case fe := <-done:
		return fe
	case <-time.After(20 * time.Second):
		t.Fatal("job did not finish")
		return TransferFinishEvent{}
	}
}

// assertOnlyFile: dir holds exactly name with content.
func assertOnlyFile(t *testing.T, dir, name, content string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("folder gone: %v", err)
	}
	var names []string
	for _, en := range entries {
		names = append(names, en.Name())
	}
	if len(names) != 1 || names[0] != name {
		t.Fatalf("folder holds %v, want only %q", names, name)
	}
	got, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || string(got) != content {
		t.Fatalf("content = %q, %v; want %q", got, err, content)
	}
}

func assertSkippedFinish(t *testing.T, fe TransferFinishEvent) {
	t.Helper()
	if fe.Stopped || len(fe.Errors) != 0 || fe.Skipped != 1 {
		t.Fatalf("finish: stopped=%v errors=%v skipped=%d; want no error, 1 skipped", fe.Stopped, fe.Errors, fe.Skipped)
	}
}

func TestSelfMove_LocalOwnFolderKeepsFile(t *testing.T) {
	for _, conflict := range selfMoveConflicts {
		t.Run("conflict="+string(conflict), func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "d")
			f := filepath.Join(dir, "a.txt")
			writeTestFile(t, f, "only copy")
			fe := runToFinish(t, OpMove, NewLocalFileSource(), []string{f}, NewLocalFileSource(), dir+string(filepath.Separator), conflict)
			assertOnlyFile(t, dir, "a.txt", "only copy")
			assertSkippedFinish(t, fe)
		})
	}
}

func TestSelfMove_LocalSymlinkedTargetFolder(t *testing.T) {
	for _, conflict := range selfMoveConflicts {
		t.Run("conflict="+string(conflict), func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "d")
			f := filepath.Join(dir, "a.txt")
			writeTestFile(t, f, "only copy")
			link := filepath.Join(root, "link")
			if err := os.Symlink(dir, link); err != nil {
				t.Skipf("symlink not available: %v", err)
			}
			fe := runToFinish(t, OpMove, NewLocalFileSource(), []string{f}, NewLocalFileSource(), link, conflict)
			assertOnlyFile(t, dir, "a.txt", "only copy")
			assertSkippedFinish(t, fe)
		})
	}
}

// selfMoveTask runs one move task and asserts it is reported as a same-file skip.
func selfMoveTask(t *testing.T, e *TransferEngine, src FileSource, srcPath string, tgt FileSource, dir string, conflict ConflictAction) {
	t.Helper()
	task := TransferTask{
		Op: OpMove, SourceFs: src, SourcePath: srcPath, SourceName: filepath.Base(srcPath),
		TargetFs: tgt, TargetDir: dir, Size: 5,
	}
	err := e.executeTask(context.Background(), 1, task, conflict)
	if s := asDiffSkip(err); s == nil || s.reason != "same_file" {
		t.Fatalf("conflict=%q %s -> %s: err = %v, want same_file skip", conflict, srcPath, dir, err)
	}
	if got := e.processedBytes.Swap(0); got != 5 {
		t.Fatalf("processed bytes = %d, want 5", got)
	}
}

func TestSelfMove_Dropbox(t *testing.T) {
	var calls []string
	fake := &fakeDropbox{files: map[string]string{"/Ölçü/a.txt": "hello"}, modified: dropboxTestMtime}
	src := newDropboxTestSource(t, func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		fake.ServeHTTP(w, r)
	})
	e := NewTransferEngine(func(string, string) {}, nil)
	for _, dir := range []string{"/Ölçü", "/Ölçü/", "/ölçü", "/ÖLÇÜ"} {
		for _, conflict := range selfMoveConflicts {
			selfMoveTask(t, e, src, "/Ölçü/a.txt", src, dir, conflict)
		}
	}
	if len(calls) != 0 {
		t.Fatalf("Dropbox was called: %v", calls)
	}
	if fake.files["/Ölçü/a.txt"] != "hello" {
		t.Fatalf("file lost: %v", fake.files)
	}
}

func assertDriveUntouched(t *testing.T, m *simulation.MockDriveServer, fileID, parentID string) {
	t.Helper()
	f, ok := m.GetFile(fileID)
	if !ok || f.Trashed || len(f.Parents) != 1 || f.Parents[0] != parentID {
		t.Fatalf("source changed: %+v (found=%v)", f, ok)
	}
	for _, r := range m.Requests() {
		if r.Method != http.MethodGet {
			t.Fatalf("Drive was written: %s %s", r.Method, r.Path)
		}
	}
}

func TestSelfMove_Drive(t *testing.T) {
	for name, srcPath := range map[string]string{"same path": "/Docs/a.txt", "source by id": "id:file_a"} {
		t.Run(name, func(t *testing.T) {
			for _, conflict := range selfMoveConflicts {
				src, m := newMockDriveSource(t, false)
				dirID := m.AddFolder("root", "Docs")
				m.AddFile(&simulation.MockFile{ID: "file_a", Name: "a.txt", Parents: []string{dirID}, Content: []byte("hello")})
				e := NewTransferEngine(func(string, string) {}, nil)
				task := TransferTask{
					Op: OpMove, SourceFs: src, SourcePath: srcPath, SourceName: "a.txt",
					TargetFs: src, TargetDir: "/Docs", Size: 5,
				}
				err := e.executeTask(context.Background(), 1, task, conflict)
				if s := asDiffSkip(err); s == nil || s.reason != "same_file" {
					t.Fatalf("conflict=%q: err = %v, want same_file skip", conflict, err)
				}
				assertDriveUntouched(t, m, "file_a", dirID)
			}
		})
	}
}

// Two Drive folders with one name share one virtual path: merging them must
// not trash the files that are "moved" onto themselves.
func TestSelfMove_MergeSameNamedDriveFoldersKeepsFiles(t *testing.T) {
	src, m := newMockDriveSource(t, false)
	a := m.AddFolder("root", "X")
	b := m.AddFolder("root", "X")
	m.AddFile(&simulation.MockFile{ID: "fa", Name: "a.txt", Parents: []string{a}, Content: []byte("aaa")})
	m.AddFile(&simulation.MockFile{ID: "fb", Name: "b.txt", Parents: []string{b}, Content: []byte("bbb")})
	e := NewTransferEngine(func(string, string) {}, nil)
	res, err := e.MergeDuplicateFolders(context.Background(), src, "/", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"fa", "fb"} {
		if f, ok := m.GetFile(id); !ok || f.Trashed {
			t.Errorf("file %s trashed by the merge", id)
		}
	}
	if res.MovedFilesCount != 0 || len(res.Errors) != 0 {
		t.Errorf("moved=%d errors=%v, want nothing moved and no error", res.MovedFilesCount, res.Errors)
	}
}

func TestSelfMove_OtherFolderSameNameStillMoves(t *testing.T) {
	root := t.TempDir()
	f := filepath.Join(root, "d", "a.txt")
	writeTestFile(t, f, "payload")
	dst := filepath.Join(root, "e")
	writeTestFile(t, filepath.Join(dst, "keep"), "k")
	fe := runToFinish(t, OpMove, NewLocalFileSource(), []string{f}, NewLocalFileSource(), dst, ConflictSmartSkip)
	if fe.Skipped != 0 || len(fe.Errors) != 0 {
		t.Fatalf("finish: %+v", fe)
	}
	if sourceExists(t, f) {
		t.Fatal("source still there after a real move")
	}
	if got, err := os.ReadFile(filepath.Join(dst, "a.txt")); err != nil || string(got) != "payload" {
		t.Fatalf("target: %q %v", got, err)
	}
}

func TestSelfMove_CopyKeepBothSameFolderStillNumbers(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a.txt")
	writeTestFile(t, f, "payload")
	fe := runToFinish(t, OpCopy, NewLocalFileSource(), []string{f}, NewLocalFileSource(), dir, ConflictKeepBoth)
	if fe.Skipped != 0 || len(fe.Errors) != 0 {
		t.Fatalf("finish: %+v", fe)
	}
	for _, n := range []string{"a.txt", "a (1).txt"} {
		if got, err := os.ReadFile(filepath.Join(dir, n)); err != nil || string(got) != "payload" {
			t.Fatalf("%s: %q %v", n, got, err)
		}
	}
}

func TestSelfMove_FolderIntoItselfStillErrors(t *testing.T) {
	dir := t.TempDir()
	folder := filepath.Join(dir, "f")
	writeTestFile(t, filepath.Join(folder, "a.txt"), "payload")
	const want = "aynı ya da iç içe olamaz"
	for _, target := range []string{dir, folder} {
		fe := runToFinish(t, OpMove, NewLocalFileSource(), []string{folder}, NewLocalFileSource(), target, ConflictSmartSkip)
		if len(fe.Errors) != 1 || !strings.Contains(fe.Errors[0], want) {
			t.Fatalf("target %s: errors = %v", target, fe.Errors)
		}
		assertOnlyFile(t, folder, "a.txt", "payload")
	}
}

func TestSelfMove_DropboxFolderIntoItselfOtherCase(t *testing.T) {
	var writes []string
	src := newDropboxTestSource(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/2/files/list_folder" && r.URL.Path != "/2/files/get_metadata" { // reads
			writes = append(writes, r.URL.Path)
		}
		var arg struct {
			Path string `json:"path"`
		}
		_ = json.NewDecoder(r.Body).Decode(&arg)
		// Only /Top has a child, so an unguarded scan ends too.
		entries := ""
		if strings.EqualFold(arg.Path, "/Top") {
			entries = `{".tag":"folder","name":"Sub","path_display":"/Top/Sub"}`
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"entries":[` + entries + `],"has_more":false}`))
	})
	e := NewTransferEngine(func(string, string) {}, nil)
	for _, target := range []string{"/top", "/TOP/sub", "/top/SUB/deeper"} {
		_, _, _, err := e.ScanAndPrepareTasks(context.Background(), OpMove, src, []string{"/Top/Sub"}, src, target)
		if err == nil || !strings.Contains(err.Error(), "aynı ya da iç içe olamaz") {
			t.Fatalf("scan, target %s: err = %v", target, err)
		}
		fe := runToFinish(t, OpMove, src, []string{"/Top/Sub"}, src, target, ConflictSmartSkip)
		if len(fe.Errors) != 1 || !strings.Contains(fe.Errors[0], "aynı ya da iç içe olamaz") {
			t.Fatalf("job, target %s: errors = %v", target, fe.Errors)
		}
	}
	if len(writes) != 0 {
		t.Fatalf("unexpected Dropbox calls: %v", writes)
	}
}
