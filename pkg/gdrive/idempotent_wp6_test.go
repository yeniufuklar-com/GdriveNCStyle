package gdrive_test

// WP6 (docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md, K2/F3, spike
// S6.1/S6.1b): pre-generated IDs, transport retry rule for non-idempotent
// POSTs, 409/400 handling, verification path, shared folder resolver.

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/test/simulation"
	"gdrive_mirror_wails/test/simulation/testutil"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
)

func folderSpec(parent, name string) gdrive.CreateSpec {
	return gdrive.CreateSpec{Kind: gdrive.CreateFolder, ParentID: parent, Name: name, Size: -1}
}

func createFolderDo(srv *drive.Service, parent, name string) gdrive.CreateDoFunc {
	return func(ctx context.Context, id string) (*drive.File, error) {
		return srv.Files.Create(&drive.File{Id: id, Name: name, MimeType: simulation.FolderMimeType, Parents: []string{parent}}).
			Context(ctx).Fields("id, name").Do()
	}
}

// recordBodies captures the JSON "id" of every request to ep (the hook reads
// the body and puts it back for the handler).
func recordBodyIDs(m *simulation.MockDriveServer, ep simulation.Endpoint) func() []string {
	var mu sync.Mutex
	var ids []string
	m.SetOnRequest(func(got simulation.Endpoint, r *http.Request) {
		if got != ep || r.Body == nil {
			return
		}
		b, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(b))
		var probe struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(b, &probe)
		mu.Lock()
		ids = append(ids, probe.ID)
		mu.Unlock()
	})
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), ids...)
	}
}

// --------------------------------------------------------------------------
// Transport rule
// --------------------------------------------------------------------------

func TestWP6_Transport_POSTWithoutID_500_OneRequestOutcomeUnknown(t *testing.T) {
	for _, mode := range []simulation.FaultMode{simulation.FaultRespond, simulation.FaultAfterCommit, simulation.FaultDropAfterCommit} {
		t.Run(mode.String(), func(t *testing.T) {
			m, srv := newBackoffMock(t)
			m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesCreate, Status: 500, Mode: mode, Times: 1})
			_, err := srv.Files.Create(&drive.File{Name: "Dup", MimeType: simulation.FolderMimeType, Parents: []string{"root"}}).
				Context(context.Background()).Do()
			if !errors.Is(err, gdrive.ErrOutcomeUnknown) {
				t.Fatalf("want ErrOutcomeUnknown, got %v", err)
			}
			if n := m.Calls(simulation.EndpointFilesCreate); n != 1 {
				t.Fatalf("POST /files requests = %d, want exactly 1 (not re-sent)", n)
			}
			if got := len(m.FindChildren("root", "Dup")); got > 1 {
				t.Fatalf("folders named Dup = %d", got)
			}
		})
	}
}

func TestWP6_Transport_POSTWithoutID_429_Retried(t *testing.T) {
	m, srv := newBackoffMock(t)
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesCreate, Reason: testutil.ReasonRateLimitExceeded429, Times: 1})
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesCreate, Reason: testutil.ReasonUserRateLimitExceeded, Times: 1})
	_, err := srv.Files.Create(&drive.File{Name: "RL", MimeType: simulation.FolderMimeType, Parents: []string{"root"}}).
		Context(context.Background()).Do()
	if err != nil {
		t.Fatalf("a rate-limited POST must be retried: %v", err)
	}
	if n := m.Calls(simulation.EndpointFilesCreate); n != 3 {
		t.Fatalf("POST /files requests = %d, want 3 (429, 403 rate limit, success)", n)
	}
	if got := len(m.FindChildren("root", "RL")); got != 1 {
		t.Fatalf("folders = %d, want 1", got)
	}
}

// A connection that fails before the request is written cannot have been
// processed: the ID-less POST is retried.
func TestWP6_Transport_POSTWithoutID_ConnectErrorRetried(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close() // nothing listens: connection refused before anything is written

	var attempts atomic.Int32
	base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		attempts.Add(1)
		return http.DefaultTransport.RoundTrip(r)
	})
	tr := gdrive.NewBackoffTransport(base, nil)
	tr.MaxRetries = 2
	tr.InitialInterval = 10 * time.Millisecond
	tr.MaxInterval = 20 * time.Millisecond
	req, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/drive/v3/files", strings.NewReader(`{"name":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	_, err = (&http.Client{Transport: tr}).Do(req)
	if err == nil || errors.Is(err, gdrive.ErrOutcomeUnknown) {
		t.Fatalf("want the connection error (not ErrOutcomeUnknown), got %v", err)
	}
	if n := attempts.Load(); n != 3 {
		t.Fatalf("attempts = %d, want 3 (MaxRetries 2: retried, nothing was sent)", n)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A POST carrying a pre-generated ID is retried on 5xx, with the same ID; the
// committed first attempt makes the retry answer 409 and CreateIdempotent
// adopts the object: exactly one folder.
func TestWP6_Transport_POSTWithID_500_RetriedWithSameID(t *testing.T) {
	m, srv := newBackoffMock(t)
	ids := recordBodyIDs(m, simulation.EndpointFilesCreate)
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesCreate, Status: 500, Mode: simulation.FaultAfterCommit, Times: 1})
	res, err := gdrive.CreateIdempotent(context.Background(), srv, folderSpec("root", "WithID"), createFolderDo(srv, "root", "WithID"))
	if err != nil {
		t.Fatal(err)
	}
	got := ids()
	if len(got) != 2 || got[0] == "" || got[0] != got[1] {
		t.Fatalf("create request IDs = %q, want two requests with the same non-empty ID", got)
	}
	if !res.Created || !res.Adopted || res.File.Id != got[0] {
		t.Fatalf("result %+v, want created+adopted with id %s", res, got[0])
	}
	if n := len(m.FindChildren("root", "WithID")); n != 1 {
		t.Fatalf("folders = %d, want 1", n)
	}
}

// --------------------------------------------------------------------------
// Create, then the response is lost: exactly one object (folder/file/copy)
// --------------------------------------------------------------------------

func TestDrive_CreateThenDropConnection_NoDuplicates_Helper(t *testing.T) {
	modes := []simulation.FaultMode{simulation.FaultAfterCommit, simulation.FaultDropAfterCommit}
	content := []byte("hello idempotent world")
	sum := md5.Sum(content)
	md5hex := hex.EncodeToString(sum[:])

	for _, mode := range modes {
		t.Run("folder_"+mode.String(), func(t *testing.T) {
			m, srv := newBackoffMock(t)
			m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesCreate, Status: 500, Mode: mode, Times: 1})
			if _, err := gdrive.CreateIdempotent(context.Background(), srv, folderSpec("root", "F"), createFolderDo(srv, "root", "F")); err != nil {
				t.Fatal(err)
			}
			if n := len(m.FindChildren("root", "F")); n != 1 {
				t.Fatalf("folders = %d, want 1", n)
			}
		})
		t.Run("file_multipart_"+mode.String(), func(t *testing.T) {
			m, srv := newBackoffMock(t)
			m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Status: 500, Mode: mode, Times: 1})
			_, err := gdrive.CreateIdempotent(context.Background(), srv,
				gdrive.CreateSpec{Kind: gdrive.CreateFile, ParentID: "root", Name: "f.txt", Size: int64(len(content)), MD5: func() string { return md5hex }},
				func(ctx context.Context, id string) (*drive.File, error) {
					return srv.Files.Create(&drive.File{Id: id, Name: "f.txt", Parents: []string{"root"}}).
						Media(bytes.NewReader(content)).Context(ctx).Fields("id, name, size, md5Checksum").Do()
				})
			if err != nil {
				t.Fatal(err)
			}
			files := m.FindChildren("root", "f.txt")
			if len(files) != 1 || files[0].Md5Checksum != md5hex {
				t.Fatalf("files = %d, want 1 with the content", len(files))
			}
		})
		t.Run("file_resumable_init_"+mode.String(), func(t *testing.T) {
			m, srv := newBackoffMock(t)
			big := bytes.Repeat([]byte("0123456789abcdef"), 40*1024) // 640 KiB, 3 chunks
			m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointResumableInit, Status: 500, Mode: mode, Times: 1})
			_, err := gdrive.CreateIdempotent(context.Background(), srv,
				gdrive.CreateSpec{Kind: gdrive.CreateFile, ParentID: "root", Name: "big.bin", Size: int64(len(big))},
				func(ctx context.Context, id string) (*drive.File, error) {
					return srv.Files.Create(&drive.File{Id: id, Name: "big.bin", Parents: []string{"root"}}).
						Media(bytes.NewReader(big), googleapi.ChunkSize(256*1024)).Context(ctx).Fields("id, size").Do()
				})
			if err != nil {
				t.Fatal(err)
			}
			if n := m.Calls(simulation.EndpointResumableInit); n != 2 {
				t.Fatalf("resumable sessions = %d, want 2 (retry opened a new session with the same ID)", n)
			}
			if files := m.FindChildren("root", "big.bin"); len(files) != 1 || files[0].Size != int64(len(big)) {
				t.Fatalf("files = %d, want 1 complete file", len(files))
			}
		})
		t.Run("copy_"+mode.String(), func(t *testing.T) {
			m, srv := newBackoffMock(t)
			m.AddFile(&simulation.MockFile{ID: "src1", Name: "src.txt", Parents: []string{"root"}, Content: content, MimeType: "text/plain"})
			dst := m.AddFolder("root", "dst")
			m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesCopy, Status: 500, Mode: mode, Times: 1})
			_, err := gdrive.CreateIdempotent(context.Background(), srv,
				gdrive.CreateSpec{Kind: gdrive.CreateCopy, ParentID: dst, Name: "src.txt", MimeType: "text/plain", Size: int64(len(content)), MD5: func() string { return md5hex }},
				func(ctx context.Context, id string) (*drive.File, error) {
					return srv.Files.Copy("src1", &drive.File{Id: id, Name: "src.txt", Parents: []string{dst}}).Context(ctx).Do()
				})
			if err != nil {
				t.Fatal(err)
			}
			if n := len(m.FindChildren(dst, "src.txt")); n != 1 {
				t.Fatalf("copies = %d, want 1", n)
			}
		})
	}
}

// --------------------------------------------------------------------------
// 409 fileIdInUse: adopt only what was intended
// --------------------------------------------------------------------------

func generateID(t *testing.T, srv *drive.Service) string {
	t.Helper()
	res, err := srv.Files.GenerateIds().Count(1).Do()
	if err != nil || len(res.Ids) != 1 {
		t.Fatalf("generateIds: %v", err)
	}
	return res.Ids[0]
}

func TestWP6_409_AdoptIfMatch(t *testing.T) {
	m, srv := newBackoffMock(t)
	id := generateID(t, srv)
	if _, err := createFolderDo(srv, "root", "A")(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	gdrive.SeedIDPoolForTest(gdrive.IDPoolFor(srv), id) // as if our earlier attempt had committed
	res, err := gdrive.CreateIdempotent(context.Background(), srv, folderSpec("root", "A"), createFolderDo(srv, "root", "A"))
	if err != nil {
		t.Fatal(err)
	}
	if !res.Adopted || !res.Created || res.File.Id != id {
		t.Fatalf("result %+v, want adopted (own ID) %s", res, id)
	}
	if n := len(m.FindChildren("root", "A")); n != 1 {
		t.Fatalf("folders = %d, want 1", n)
	}
}

func TestWP6_409_ErrorIfMismatch(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(t *testing.T, srv *drive.Service, id string)
		spec    gdrive.CreateSpec
	}{
		{"other_name", func(t *testing.T, srv *drive.Service, id string) {
			_, _ = createFolderDo(srv, "root", "Other")(context.Background(), id)
		}, folderSpec("root", "A")},
		{"other_parent", func(t *testing.T, srv *drive.Service, id string) {
			p, _ := srv.Files.Create(&drive.File{Name: "P", MimeType: simulation.FolderMimeType, Parents: []string{"root"}}).Do()
			_, _ = createFolderDo(srv, p.Id, "A")(context.Background(), id)
		}, folderSpec("root", "A")},
		{"file_not_folder", func(t *testing.T, srv *drive.Service, id string) {
			_, _ = srv.Files.Create(&drive.File{Id: id, Name: "A", Parents: []string{"root"}}).Media(strings.NewReader("x")).Do()
		}, folderSpec("root", "A")},
		{"file_other_md5", func(t *testing.T, srv *drive.Service, id string) {
			_, _ = srv.Files.Create(&drive.File{Id: id, Name: "f", Parents: []string{"root"}}).Media(strings.NewReader("aaa")).Do()
		}, gdrive.CreateSpec{Kind: gdrive.CreateFile, ParentID: "root", Name: "f", Size: 3, MD5: func() string {
			s := md5.Sum([]byte("bbb"))
			return hex.EncodeToString(s[:])
		}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, srv := newBackoffMock(t)
			id := generateID(t, srv)
			tc.prepare(t, srv, id)
			before := m.Count()
			gdrive.SeedIDPoolForTest(gdrive.IDPoolFor(srv), id)
			creates := 0
			_, err := gdrive.CreateIdempotent(context.Background(), srv, tc.spec, func(ctx context.Context, gotID string) (*drive.File, error) {
				creates++
				f := &drive.File{Id: gotID, Name: tc.spec.Name, Parents: []string{"root"}}
				if tc.spec.Kind == gdrive.CreateFolder {
					f.MimeType = simulation.FolderMimeType
					return srv.Files.Create(f).Context(ctx).Do()
				}
				return srv.Files.Create(f).Media(strings.NewReader("bbb")).Context(ctx).Do()
			})
			if !errors.Is(err, gdrive.ErrPresetIDConflict) {
				t.Fatalf("want ErrPresetIDConflict, got %v", err)
			}
			if creates != 1 {
				t.Fatalf("creates = %d, want 1 (never retried with the same ID, no silent fallback)", creates)
			}
			if after := m.Count(); after != before {
				t.Fatalf("items %d -> %d: nothing may be created on a conflict", before, after)
			}
		})
	}
}

// --------------------------------------------------------------------------
// 400 fileIdNotUsable: discard the pool, fall back once to path (b)
// --------------------------------------------------------------------------

func TestWP6_400_FallbackWithoutID(t *testing.T) {
	defer gdrive.SetVerifyRequeryDelay(10 * time.Millisecond)()
	t.Run("plain", func(t *testing.T) {
		m, srv := newBackoffMock(t)
		m.SetPresetIDsUnusable(true)
		ids := recordBodyIDs(m, simulation.EndpointFilesCreate)
		res, err := gdrive.CreateIdempotent(context.Background(), srv, folderSpec("root", "B"), createFolderDo(srv, "root", "B"))
		if err != nil || !res.Created || res.UsedPresetID {
			t.Fatalf("res=%+v err=%v, want created without ID", res, err)
		}
		if got := ids(); len(got) != 2 || got[0] == "" || got[1] != "" {
			t.Fatalf("create IDs = %q, want [ID, \"\"]", got)
		}
		if p := gdrive.IDPoolFor(srv); p.Available() != 0 {
			t.Fatalf("pool must be discarded, %d IDs left", p.Available())
		}
		// The pool stays off for the account: the next create goes ID-less
		// directly, without a new generateIds call.
		gen := m.Calls(simulation.EndpointGenerateIDs)
		if _, err := gdrive.CreateIdempotent(context.Background(), srv, folderSpec("root", "C"), createFolderDo(srv, "root", "C")); err != nil {
			t.Fatal(err)
		}
		if m.Calls(simulation.EndpointGenerateIDs) != gen {
			t.Fatal("pool refilled although it was discarded")
		}
		if got := ids(); len(got) != 3 || got[2] != "" {
			t.Fatalf("create IDs = %q, want third without ID", got)
		}
	})
	t.Run("outcome_unknown_then_verified", func(t *testing.T) {
		m, srv := newBackoffMock(t)
		m.SetPresetIDsUnusable(true)
		// 1st create (with ID) -> 400; 2nd (ID-less) committed, response lost.
		m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesCreate, Status: 500, Mode: simulation.FaultDropAfterCommit, Skip: 1, Times: 1})
		res, err := gdrive.CreateIdempotent(context.Background(), srv, folderSpec("root", "V"), createFolderDo(srv, "root", "V"))
		if err != nil {
			t.Fatal(err)
		}
		if !res.Adopted || res.Created {
			t.Fatalf("res=%+v: found by name must be adopted, not reported as created", res)
		}
		if n := len(m.FindChildren("root", "V")); n != 1 {
			t.Fatalf("folders = %d, want 1", n)
		}
		if n := m.Calls(simulation.EndpointFilesCreate); n != 2 {
			t.Fatalf("creates = %d, want 2 (ID refused, ID-less once)", n)
		}
	})
	t.Run("outcome_unknown_not_found_created_once", func(t *testing.T) {
		m, srv := newBackoffMock(t)
		m.SetPresetIDsUnusable(true)
		m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesCreate, Status: 500, Mode: simulation.FaultRespond, Skip: 1, Times: 1})
		res, err := gdrive.CreateIdempotent(context.Background(), srv, folderSpec("root", "N"), createFolderDo(srv, "root", "N"))
		if err != nil || !res.Created {
			t.Fatalf("res=%+v err=%v", res, err)
		}
		if n := len(m.FindChildren("root", "N")); n != 1 {
			t.Fatalf("folders = %d, want 1", n)
		}
	})
}

func TestWP6_ErrAmbiguous_PreexistingDuplicates(t *testing.T) {
	defer gdrive.SetVerifyRequeryDelay(10 * time.Millisecond)()
	m, srv := newBackoffMock(t)
	m.AddFolder("root", "Dup")
	m.AddFolder("root", "Dup")
	m.SetPresetIDsUnusable(true)
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesCreate, Status: 500, Mode: simulation.FaultAfterCommit, Skip: 1, Times: 1})
	var logs []string
	spec := folderSpec("root", "Dup")
	spec.Logger = func(level, msg string) { logs = append(logs, level+": "+msg) }
	_, err := gdrive.CreateIdempotent(context.Background(), srv, spec, createFolderDo(srv, "root", "Dup"))
	if !errors.Is(err, gdrive.ErrAmbiguousTarget) {
		t.Fatalf("want ErrAmbiguousTarget, got %v", err)
	}
	merged := strings.Join(logs, "\n")
	if !strings.Contains(merged, "birleştir") {
		t.Fatalf("no Turkish merge suggestion logged: %q", merged)
	}
	if n := m.Calls(simulation.EndpointFilesCreate); n != 2 {
		t.Fatalf("creates = %d, want 2 (no further create after ambiguity)", n)
	}
}

// A 403 that is not a quota/rate reason on an ID-carrying create (e.g. a
// Shared Drive not accepting preset IDs; not verified on real Drive) falls
// back once to the ID-less path; the pool is kept.
func TestWP6_403_PresetIDRefused_FallsBackOnce(t *testing.T) {
	m, srv := newBackoffMock(t)
	ids := recordBodyIDs(m, simulation.EndpointFilesCreate)
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesCreate, Reason: testutil.ReasonForbidden, Times: 1})
	res, err := gdrive.CreateIdempotent(context.Background(), srv, folderSpec("root", "S"), createFolderDo(srv, "root", "S"))
	if err != nil || !res.Created {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if got := ids(); len(got) != 2 || got[0] == "" || got[1] != "" {
		t.Fatalf("create IDs = %q", got)
	}
	if gdrive.IDPoolFor(srv).Available() == 0 {
		t.Fatal("a 403 must not discard the pool")
	}
	// Storage full is not a preset-ID problem: no fallback, one request.
	m2, srv2 := newBackoffMock(t)
	m2.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesCreate, Reason: testutil.ReasonStorageQuotaExceeded})
	if _, err := gdrive.CreateIdempotent(context.Background(), srv2, folderSpec("root", "S"), createFolderDo(srv2, "root", "S")); err == nil {
		t.Fatal("storage full must fail")
	}
	if n := m2.Calls(simulation.EndpointFilesCreate); n != 1 {
		t.Fatalf("creates = %d, want 1", n)
	}
}

// --------------------------------------------------------------------------
// Setting off = pre-WP6 behaviour
// --------------------------------------------------------------------------

func TestWP6_SettingOff_OldBehaviour(t *testing.T) {
	gdrive.SetStrictIdempotentCreate(false)
	t.Cleanup(func() { gdrive.SetStrictIdempotentCreate(true) })
	m, srv := newBackoffMock(t)
	ids := recordBodyIDs(m, simulation.EndpointFilesCreate)
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesCreate, Status: 500, Mode: simulation.FaultAfterCommit, Times: 1})
	if _, err := gdrive.CreateIdempotent(context.Background(), srv, folderSpec("root", "Old"), createFolderDo(srv, "root", "Old")); err != nil {
		t.Fatal(err)
	}
	if m.Calls(simulation.EndpointGenerateIDs) != 0 {
		t.Fatal("no IDs may be generated with the setting off")
	}
	if got := ids(); len(got) != 2 || got[0] != "" || got[1] != "" {
		t.Fatalf("create IDs = %q, want two ID-less requests (retried as before)", got)
	}
	if n := len(m.FindChildren("root", "Old")); n != 2 {
		t.Fatalf("folders = %d, want 2 (the pre-WP6 duplicate)", n)
	}
	// The upload tab uses its own lookup + create again (no shared resolver).
	ue := gdrive.NewUploadEngine(srv, nil, nil)
	if id := ue.EnsureDriveFolder("root", "UE"); id == "" {
		t.Fatal("upload engine failed")
	}
	if r := gdrive.FolderResolverFor(srv); r != nil {
		if _, ok := r.Lookup("root", "UE", 0); ok {
			t.Fatal("setting off: the shared resolver must not be used")
		}
	}
}

// --------------------------------------------------------------------------
// ID pool and folder resolver
// --------------------------------------------------------------------------

func TestWP6_IDPool_ConcurrentUniqueBatched(t *testing.T) {
	m, srv := newBackoffMock(t)
	pool := gdrive.NewIDPool(25)
	const n = 200
	var mu sync.Mutex
	seen := map[string]bool{}
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, err := pool.Next(context.Background(), srv)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			if seen[id] {
				t.Errorf("ID %s handed out twice", id)
			}
			seen[id] = true
			mu.Unlock()
		}()
	}
	wg.Wait()
	if len(seen) != n {
		t.Fatalf("unique IDs = %d, want %d", len(seen), n)
	}
	if got := m.Calls(simulation.EndpointGenerateIDs); got != n/25 {
		t.Fatalf("generateIds calls = %d, want %d (batches of 25)", got, n/25)
	}
}

func TestWP6_FolderResolver_ConcurrentEnsureOneFolder(t *testing.T) {
	m, srv := newBackoffMock(t)
	m.SetLatency(simulation.EndpointFilesList, 20*time.Millisecond)
	r := gdrive.FolderResolverFor(srv)
	var created atomic.Int32
	ids := make([]string, 16)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id, c, err := r.Ensure(context.Background(), srv, "root", "Shared", gdrive.EnsureFolderOptions{})
			if err != nil {
				t.Error(err)
			}
			if c {
				created.Add(1)
			}
			ids[i] = id
		}(i)
	}
	wg.Wait()
	if n := len(m.FindChildren("root", "Shared")); n != 1 {
		t.Fatalf("folders = %d, want 1", n)
	}
	if created.Load() != 1 {
		t.Fatalf("created reported %d times, want exactly once (the leader)", created.Load())
	}
	for _, id := range ids {
		if id != ids[0] {
			t.Fatalf("different IDs returned: %v", ids)
		}
	}
	// A later Ensure is served from the cache (no request).
	before := m.Calls()
	if _, c, _ := r.Ensure(context.Background(), srv, "root", "Shared", gdrive.EnsureFolderOptions{}); c || m.Calls() != before {
		t.Fatal("second Ensure must hit the cache")
	}
	// KnownAbsentAsOf after the entry: the entry is older than the caller's
	// complete listing (which did not contain it), so it is not trusted.
	r.ForgetID(ids[0])
	if _, ok := r.Lookup("root", "Shared", 0); ok {
		t.Fatal("ForgetID must drop the entry")
	}
}

// Upload tab: a file upload whose response is lost leaves exactly one file.
func TestWP6_UploadEngine_FileDropAfterCommit_OneFile(t *testing.T) {
	m := simulation.NewMockDriveServer(nil)
	t.Cleanup(m.Close)
	srv, err := m.DriveServiceWithBackoff(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(p, []byte("upload-tab-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Status: 500, Mode: simulation.FaultDropAfterCommit, Times: 1})
	done := make(chan struct{}, 1)
	ue := gdrive.NewUploadEngine(srv, nil, func(event string, _ interface{}) {
		if event == "upload:finished" {
			select {
			case done <- struct{}{}:
			default:
			}
		}
	})
	ue.StartUploadExplicitTasks(context.Background(), []gdrive.UploadTask{{LocalPath: p, FileName: "a.txt", LocalSize: 18, LocalMtime: time.Now()}}, "root", "always_overwrite", 1, 0)
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("upload did not finish")
	}
	files := m.FindChildren("root", "a.txt")
	if len(files) != 1 || string(files[0].Content) != "upload-tab-content" {
		t.Fatalf("files = %d, want exactly 1 with the content", len(files))
	}
}
