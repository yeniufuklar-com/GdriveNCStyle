package ncommander

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/dropbox"
)

func newDropboxTestSource(t *testing.T, handler http.HandlerFunc) *DropboxFileSource {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client := dropbox.NewClient(dropbox.ClientOptions{
		HTTPClient:     srv.Client(),
		APIBaseURL:     srv.URL,
		ContentBaseURL: srv.URL,
	})
	return NewDropboxFileSource("acc-1", "user@example.com", dropbox.AccessModeFull, client)
}

func writeDropboxError(w http.ResponseWriter, status int, summary string) {
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"error_summary":"` + summary + `","error":{".tag":"path"}}`))
}

func TestDropboxSourceListMapping(t *testing.T) {
	src := newDropboxTestSource(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/2/files/list_folder" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{
			"entries":[
				{".tag":"file","name":"report.txt","path_display":"/report.txt","size":1234,"server_modified":"2026-01-02T15:04:05Z"},
				{".tag":"folder","name":"sub","path_display":"/sub"},
				{".tag":"deleted","name":"gone","path_display":"/gone"}
			],
			"cursor":"c",
			"has_more":false
		}`))
	})
	entries, err := src.List(context.Background(), "/")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(entries))
	}
	file := entries[0]
	if file.Name != "report.txt" || file.FullPath != "/report.txt" || file.IsDir || file.Size != 1234 {
		t.Fatalf("unexpected file entry: %+v", file)
	}
	if file.TypeLabel != "Metin Belgesi (.txt)" || file.Extension != ".txt" || file.SizeDisplay == "" {
		t.Fatalf("unexpected file type/size: %+v", file)
	}
	if file.ModifiedUtc == nil || file.ModifiedUtc.Year() != 2026 || file.ModTimeStr == "" {
		t.Fatalf("unexpected file modification: %+v", file)
	}
	folder := entries[1]
	if folder.Name != "sub" || folder.FullPath != "/sub" || !folder.IsDir || folder.SizeDisplay != "" {
		t.Fatalf("unexpected folder entry: %+v", folder)
	}
}

func TestDropboxSourceNotFoundMapping(t *testing.T) {
	src := newDropboxTestSource(t, func(w http.ResponseWriter, r *http.Request) {
		writeDropboxError(w, http.StatusConflict, "path/not_found/")
	})
	if _, err := src.List(context.Background(), "/missing"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("List missing = %v, want os.ErrNotExist", err)
	}
	if exists, err := src.Exists(context.Background(), "/missing"); err != nil || exists {
		t.Fatalf("Exists missing = %v, %v; want false, nil", exists, err)
	}
	if _, err := src.Stat(context.Background(), "/missing"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat missing = %v, want os.ErrNotExist", err)
	}
}

func TestDropboxSourceStatRootAndDownload(t *testing.T) {
	src := newDropboxTestSource(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2/files/get_metadata":
			_, _ = w.Write([]byte(`{"name":"hello.txt","path_display":"/hello.txt","size":5,"server_modified":"2026-01-02T15:04:05Z",".tag":"file"}`))
		case "/2/files/download":
			w.Header().Set("Content-Length", "5")
			_, _ = w.Write([]byte("hello"))
		default:
			http.NotFound(w, r)
		}
	})
	root, err := src.Stat(context.Background(), "/")
	if err != nil || root == nil || !root.IsDir || root.FullPath != "/" {
		t.Fatalf("root Stat = %+v, %v", root, err)
	}
	content, err := src.GetContent(context.Background(), "/hello.txt")
	if err != nil {
		t.Fatalf("GetContent: %v", err)
	}
	if content != "hello" {
		t.Fatalf("GetContent = %q, want hello", content)
	}
	var out bytes.Buffer
	var progress [][2]int64
	if err := src.Download(context.Background(), "/hello.txt", &out, func(done, total int64) {
		progress = append(progress, [2]int64{done, total})
	}); err != nil {
		t.Fatalf("Download: %v", err)
	}
	if out.String() != "hello" {
		t.Fatalf("Download = %q", out.String())
	}
	if len(progress) == 0 || progress[len(progress)-1] != [2]int64{5, 5} {
		t.Fatalf("progress = %v", progress)
	}
}

func TestDropboxSourceUploadMissingTarget(t *testing.T) {
	src := newDropboxTestSource(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/2/files/upload" {
			_, _ = io.Copy(io.Discard, r.Body)
			writeDropboxError(w, http.StatusConflict, "path/not_found/")
			return
		}
		http.NotFound(w, r)
	})
	err := src.Upload(context.Background(), strings.NewReader("x"), "/missing/x.txt", 1, nil, nil)
	if !errors.Is(err, ErrTargetFolderMissing) {
		t.Fatalf("Upload error = %v, want ErrTargetFolderMissing", err)
	}
}

func TestDropboxSourceCreateDirectoryTracked(t *testing.T) {
	var mu sync.Mutex
	folders := map[string]bool{}
	src := newDropboxTestSource(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2/files/get_metadata":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			exists := folders[body["path"]]
			mu.Unlock()
			if !exists {
				writeDropboxError(w, http.StatusConflict, "path/not_found/")
				return
			}
			_, _ = w.Write([]byte(`{"name":"folder","path_display":"` + body["path"] + `",".tag":"folder"}`))
		case "/2/files/create_folder_v2":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			folders[body["path"]] = true
			mu.Unlock()
			_, _ = w.Write([]byte(`{"metadata":{"name":"folder","path_display":"` + body["path"] + `",".tag":"folder"}}`))
		default:
			http.NotFound(w, r)
		}
	})
	ctx := context.Background()
	created, err := src.CreateDirectoryTracked(ctx, "/a/b")
	if err != nil {
		t.Fatalf("CreateDirectoryTracked: %v", err)
	}
	if len(created) != 2 || created[0].Path != "/a" || created[1].Path != "/a/b" {
		t.Fatalf("created = %+v", created)
	}
	again, err := src.CreateDirectoryTracked(ctx, "/a/b")
	if err != nil || len(again) != 0 {
		t.Fatalf("second CreateDirectoryTracked = %+v, %v", again, err)
	}
}

func TestDropboxSourceRemoveEmptyDirectory(t *testing.T) {
	var empty atomic.Bool
	empty.Store(false)
	var deleteCalls atomic.Int32
	src := newDropboxTestSource(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2/files/list_folder":
			if empty.Load() {
				_, _ = w.Write([]byte(`{"entries":[],"cursor":"c","has_more":false}`))
			} else {
				_, _ = w.Write([]byte(`{"entries":[{".tag":"file","name":"x","path_display":"/d/x"}],"cursor":"c","has_more":false}`))
			}
		case "/2/files/delete_v2":
			deleteCalls.Add(1)
			_, _ = w.Write([]byte(`{"metadata":{"name":"d","path_display":"/d",".tag":"folder"}}`))
		default:
			http.NotFound(w, r)
		}
	})
	ctx := context.Background()
	if err := src.RemoveEmptyDirectory(ctx, "/d"); !errors.Is(err, ErrDirNotEmpty) {
		t.Fatalf("non-empty RemoveEmptyDirectory error = %v, want ErrDirNotEmpty", err)
	}
	if deleteCalls.Load() != 0 {
		t.Fatalf("delete called for non-empty folder")
	}
	empty.Store(true)
	if err := src.RemoveEmptyDirectory(ctx, "/d"); err != nil {
		t.Fatalf("empty RemoveEmptyDirectory: %v", err)
	}
	if deleteCalls.Load() != 1 {
		t.Fatalf("delete calls = %d, want 1", deleteCalls.Load())
	}
}

func TestDropboxSourceRename(t *testing.T) {
	var mu sync.Mutex
	var from, to string
	var moveCalls atomic.Int32
	src := newDropboxTestSource(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/2/files/move_v2" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			FromPath string `json:"from_path"`
			ToPath   string `json:"to_path"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		moveCalls.Add(1)
		mu.Lock()
		from, to = body.FromPath, body.ToPath
		mu.Unlock()
		_, _ = w.Write([]byte(`{"metadata":{"name":"new.txt","path_display":"/new.txt",".tag":"file"}}`))
	})
	ctx := context.Background()
	if err := src.Rename(ctx, "/old.txt", "new.txt"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	mu.Lock()
	gotFrom, gotTo := from, to
	mu.Unlock()
	if gotFrom != "/old.txt" || gotTo != "/new.txt" {
		t.Fatalf("move paths = %q -> %q", gotFrom, gotTo)
	}
	if moveCalls.Load() != 1 {
		t.Fatalf("move calls = %d", moveCalls.Load())
	}
	if err := src.Rename(ctx, "/old.txt", "bad/name"); err == nil {
		t.Fatal("Rename with slash must fail")
	}
	if moveCalls.Load() != 1 {
		t.Fatal("invalid rename must not call Dropbox")
	}
}

func TestDropboxSourceIdentityAndManagerResolution(t *testing.T) {
	src := NewDropboxFileSource("acc-1", "user@example.com", dropbox.AccessModeAppFolder, nil)
	if got := getSourceKindLabel(src); got != "dropbox:acc-1" {
		t.Fatalf("getSourceKindLabel = %q, want dropbox:acc-1", got)
	}
	if got := diffGuessKind("dropbox:acc-1"); got != SourceDropbox {
		t.Fatalf("diffGuessKind = %q, want dropbox", got)
	}
	m := &Manager{dropboxSources: map[string]*DropboxFileSource{"acc-1": src}}
	if got, err := m.GetSource("dropbox:acc-1"); err != nil || got != src {
		t.Fatalf("GetSource dropbox:acc-1 = %v, %v", got, err)
	}
	if got, err := m.GetSource("DROPBOX:ACC-1"); err != nil || got != src {
		t.Fatalf("GetSource uppercase = %v, %v", got, err)
	}
	if _, err := m.GetSource("dropbox"); err == nil {
		t.Fatal("bare dropbox must not resolve without an account")
	}
	if _, err := m.GetSource("dropbox:missing"); err == nil {
		t.Fatal("unknown Dropbox account must not resolve")
	}
}

func TestDropboxSameFileSystemByAccount(t *testing.T) {
	a1 := NewDropboxFileSource("acc-1", "a@example.com", dropbox.AccessModeFull, nil)
	a2 := NewDropboxFileSource("acc-2", "b@example.com", dropbox.AccessModeFull, nil)
	same := NewDropboxFileSource("acc-1", "a@example.com", dropbox.AccessModeFull, nil)
	if !isSameFileSystem(a1, same) {
		t.Fatal("same Dropbox account should be the same filesystem")
	}
	if isSameFileSystem(a1, a2) {
		t.Fatal("different Dropbox accounts must not be the same filesystem")
	}
}

func TestDropboxSourceDeleteRoot(t *testing.T) {
	src := newDropboxTestSource(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request to %s", r.URL.Path)
		http.NotFound(w, r)
	})
	if err := src.Delete(context.Background(), "/"); err == nil {
		t.Fatal("deleting the Dropbox root must fail")
	}
}

func TestDropboxSourceCalculateFileHash(t *testing.T) {
	src := newDropboxTestSource(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/2/files/get_metadata":
			_, _ = w.Write([]byte(`{"name":"hello.txt","path_display":"/hello.txt","size":5,"server_modified":"2026-01-02T15:04:05Z",".tag":"file"}`))
		case "/2/files/download":
			_, _ = w.Write([]byte("hello"))
		default:
			http.NotFound(w, r)
		}
	})
	m := &Manager{dropboxSources: map[string]*DropboxFileSource{"acc-1": src}}
	sha, err := m.CalculateFileHash(context.Background(), "dropbox:acc-1", "/hello.txt", "sha256")
	if err != nil {
		t.Fatalf("CalculateFileHash sha256: %v", err)
	}
	if sha != "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824" {
		t.Fatalf("SHA-256 = %q", sha)
	}
	md5sum, err := m.CalculateFileHash(context.Background(), "dropbox:acc-1", "/hello.txt", "md5")
	if err != nil {
		t.Fatalf("CalculateFileHash md5: %v", err)
	}
	if md5sum != "5d41402abc4b2a76b9719d911017c592" {
		t.Fatalf("MD5 = %q", md5sum)
	}

}

func TestAuditDropboxMtime(t *testing.T) {
	src := newDropboxTestSource(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{".tag":"file","name":"a.txt","path_display":"/a.txt","size":5,"client_modified":"2020-01-01T00:00:00Z","server_modified":"2026-12-22T10:00:00Z"}`)
	})
	e, err := src.Stat(context.Background(), "/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	m := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	st, newer, _ := ClassifyFile(FileFacts{Size: 5, Mtime: &m}, FileFacts{Size: 5, Mtime: e.ModifiedUtc}, ProfileFor(SourceLocal, SourceDropbox, DiffOptions{}))
	if st != "" {
		t.Fatalf("identical just-uploaded file classified %q newer=%s", st, newer)
	}
}

func TestDropboxEntryDateFallbackAndContentHash(t *testing.T) {
	e := dropboxEntryToFileEntry(dropbox.Metadata{
		Tag: "file", Name: "a.txt", PathDisplay: "/a.txt",
		ServerModified: "2026-12-22T10:00:00Z", ContentHash: "abc",
	}, "/")
	want := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	if e.ModifiedUtc == nil || !e.ModifiedUtc.Equal(want) {
		t.Fatalf("ModifiedUtc = %v, want server_modified %v", e.ModifiedUtc, want)
	}
	if e.ContentHash != "abc" {
		t.Fatalf("ContentHash = %q, want abc", e.ContentHash)
	}
}

// fakeDropbox is an in-memory Dropbox holding files by path.
type fakeDropbox struct {
	mu        sync.Mutex
	files     map[string]string
	modified  time.Time
	noHash    bool
	downloads int
	uploads   []string
}

func (f *fakeDropbox) meta(p string) map[string]any {
	m := map[string]any{
		".tag": "file", "name": path.Base(p), "path_display": p, "size": len(f.files[p]),
		"client_modified": f.modified.Format(time.RFC3339),
		"server_modified": "2030-01-01T00:00:00Z",
	}
	if !f.noHash {
		h, _ := dropbox.ContentHashHex(strings.NewReader(f.files[p]))
		m["content_hash"] = h
	}
	return m
}

func (f *fakeDropbox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var arg struct {
		Path string `json:"path"`
	}
	if h := r.Header.Get("Dropbox-API-Arg"); h != "" {
		_ = json.Unmarshal([]byte(h), &arg)
	} else {
		_ = json.NewDecoder(r.Body).Decode(&arg)
	}
	_, found := f.files[arg.Path]
	if r.URL.Path == "/2/files/upload" {
		data, _ := io.ReadAll(r.Body)
		f.files[arg.Path] = string(data)
		f.uploads = append(f.uploads, arg.Path)
		h, _ := dropbox.ContentHashHex(bytes.NewReader(data))
		m := f.meta(arg.Path)
		m["content_hash"] = h
		_ = json.NewEncoder(w).Encode(m)
		return
	}
	if !found {
		writeDropboxError(w, http.StatusConflict, "path/not_found/")
		return
	}
	switch r.URL.Path {
	case "/2/files/get_metadata":
		_ = json.NewEncoder(w).Encode(f.meta(arg.Path))
	case "/2/files/download":
		f.downloads++
		_, _ = io.WriteString(w, f.files[arg.Path])
	case "/2/files/delete_v2":
		delete(f.files, arg.Path)
		_, _ = io.WriteString(w, `{}`)
	default:
		http.NotFound(w, r)
	}
}

var dropboxTestMtime = time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC)

// runLocalToDropbox transfers a local a.txt ("hello") onto an existing
// /a.txt holding remote. sameDate picks matching or differing dates.
func runLocalToDropbox(t *testing.T, op OperationType, conflict ConflictAction, remote string, sameDate, noHash bool) (*fakeDropbox, string) {
	t.Helper()
	fake := &fakeDropbox{files: map[string]string{"/a.txt": remote}, modified: dropboxTestMtime, noHash: noHash}
	if !sameDate {
		fake.modified = dropboxTestMtime.Add(-48 * time.Hour)
	}
	tgt := newDropboxTestSource(t, fake.ServeHTTP)
	src := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(src, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(src, dropboxTestMtime, dropboxTestMtime); err != nil {
		t.Fatal(err)
	}
	mtime := dropboxTestMtime
	engine := NewTransferEngine(func(string, string) {}, nil)
	task := TransferTask{
		Op: op, SourceFs: NewLocalFileSource(), SourcePath: src, SourceName: "a.txt",
		TargetFs: tgt, TargetDir: "/", Size: 5, ModTime: &mtime,
	}
	if err := engine.executeTask(context.Background(), 1, task, conflict); err != nil {
		t.Fatalf("executeTask: %v", err)
	}
	return fake, src
}

func sourceExists(t *testing.T, p string) bool {
	t.Helper()
	_, err := os.Stat(p)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

func TestSmartSkip_LocalToDropbox(t *testing.T) {
	t.Run("same hash is skipped", func(t *testing.T) {
		fake, _ := runLocalToDropbox(t, OpCopy, ConflictSmartSkip, "hello", false, false)
		if len(fake.uploads) != 0 || fake.downloads != 0 {
			t.Fatalf("uploads=%v downloads=%d, want none", fake.uploads, fake.downloads)
		}
	})
	t.Run("different hash is uploaded under a numbered name", func(t *testing.T) {
		fake, _ := runLocalToDropbox(t, OpCopy, ConflictSmartSkip, "HELLO", false, false)
		if fake.files["/a.txt"] != "HELLO" || fake.files["/a (1).txt"] != "hello" {
			t.Fatalf("files = %v", fake.files)
		}
	})
}

func TestDropboxMove_SmartSkip(t *testing.T) {
	for _, sameDate := range []bool{true, false} {
		name := map[bool]string{true: "matching dates", false: "differing dates"}[sameDate]
		t.Run(name+"/equal hash deletes source", func(t *testing.T) {
			fake, src := runLocalToDropbox(t, OpMove, ConflictSmartSkip, "hello", sameDate, false)
			if sourceExists(t, src) {
				t.Fatal("source kept, want deleted")
			}
			if len(fake.uploads) != 0 || fake.downloads != 0 {
				t.Fatalf("uploads=%v downloads=%d, want none", fake.uploads, fake.downloads)
			}
		})
		t.Run(name+"/missing hash keeps source", func(t *testing.T) {
			// Same content: without a hash nothing is proven, so the source stays.
			fake, src := runLocalToDropbox(t, OpMove, ConflictSmartSkip, "hello", sameDate, true)
			if !sourceExists(t, src) {
				t.Fatal("source deleted without a content hash")
			}
			if len(fake.uploads) != 0 || fake.files["/a.txt"] != "hello" {
				t.Fatalf("uploads=%v files=%v, want target untouched", fake.uploads, fake.files)
			}
		})
	}
	t.Run("matching dates/different hash keeps source", func(t *testing.T) {
		fake, src := runLocalToDropbox(t, OpMove, ConflictSmartSkip, "HELLO", true, false)
		if !sourceExists(t, src) {
			t.Fatal("source deleted although content differs")
		}
		if len(fake.uploads) != 0 || fake.downloads != 0 || fake.files["/a.txt"] != "HELLO" {
			t.Fatalf("uploads=%v downloads=%d files=%v", fake.uploads, fake.downloads, fake.files)
		}
	})
	t.Run("differing dates/different hash keeps target", func(t *testing.T) {
		// The source is moved, but to a numbered name.
		fake, _ := runLocalToDropbox(t, OpMove, ConflictSmartSkip, "HELLO", false, false)
		if fake.files["/a.txt"] != "HELLO" || fake.files["/a (1).txt"] != "hello" {
			t.Fatalf("files = %v", fake.files)
		}
	})
}

func TestDropboxConflictMD5Verify_LocalToDropbox(t *testing.T) {
	fake, src := runLocalToDropbox(t, OpMove, ConflictMD5Verify, "hello", false, false)
	if sourceExists(t, src) {
		t.Fatal("source kept, want deleted")
	}
	if len(fake.uploads) != 0 || fake.downloads != 0 {
		t.Fatalf("uploads=%v downloads=%d, want none", fake.uploads, fake.downloads)
	}
}

func TestDropboxSameContentPairs(t *testing.T) {
	fake := &fakeDropbox{files: map[string]string{"/a.txt": "hello", "/b.txt": "hello", "/c.txt": "HELLO"}, modified: dropboxTestMtime}
	dbx := newDropboxTestSource(t, fake.ServeHTTP)
	local := NewLocalFileSource()
	lp := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(lp, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	engine := NewTransferEngine(func(string, string) {}, nil)
	ctx := context.Background()
	cases := []struct {
		name         string
		src          FileSource
		srcPath      string
		tgt          FileSource
		tgtPath      string
		equal, known bool
	}{
		{"dropbox to local", dbx, "/a.txt", local, lp, true, true},
		{"dropbox to dropbox equal", dbx, "/a.txt", dbx, "/b.txt", true, true},
		{"dropbox to dropbox differing", dbx, "/a.txt", dbx, "/c.txt", false, true},
		{"local to local", local, lp, local, lp, false, false},
	}
	for _, c := range cases {
		equal, known, err := engine.sameContent(ctx, c.src, c.srcPath, c.tgt, c.tgtPath, nil)
		if err != nil || equal != c.equal || known != c.known {
			t.Errorf("%s: equal=%v known=%v err=%v", c.name, equal, known, err)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, known, err := engine.sameContent(cancelled, local, lp, dbx, "/a.txt", nil); known || !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: known=%v err=%v", known, err)
	}
}

// A diff snapshot taken from a listing must still verify against Stat.
func TestDropboxSnapshotUsesSameDate(t *testing.T) {
	fake := &fakeDropbox{files: map[string]string{"/a.txt": "hello"}, modified: dropboxTestMtime}
	src := newDropboxTestSource(t, fake.ServeHTTP)
	listed := dropboxEntryToFileEntry(dropbox.Metadata{
		Tag: "file", Name: "a.txt", PathDisplay: "/a.txt", Size: 5,
		ClientModified: dropboxTestMtime.Format(time.RFC3339), ServerModified: "2030-01-01T00:00:00Z",
	}, "/")
	snap := &ItemSnapshot{Size: 5, MtimeUnixNano: listed.ModifiedUtc.UnixNano()}
	ok, why, err := verifySnapshot(context.Background(), src, "/a.txt", snap, snapshotTolerance(SourceDropbox))
	if err != nil || !ok {
		t.Fatalf("verifySnapshot = %v %q %v", ok, why, err)
	}
}
