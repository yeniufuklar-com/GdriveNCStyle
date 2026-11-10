package simulation

// Self-tests for the WP0 mock Drive extensions. Untagged: they run in the
// plain `go test ./...` so the shared infrastructure cannot silently rot.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation/testutil"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
)

func newTestService(t *testing.T, m *MockDriveServer) *drive.Service {
	t.Helper()
	srv, err := m.DriveService(context.Background())
	if err != nil {
		t.Fatalf("DriveService: %v", err)
	}
	return srv
}

func TestMock_EndpointCountersAndClassification(t *testing.T) {
	m := NewMockDriveServer(nil)
	defer m.Close()
	srv := newTestService(t, m)
	ctx := context.Background()

	folder, err := srv.Files.Create(&drive.File{Name: "A", MimeType: FolderMimeType, Parents: []string{"root"}}).Context(ctx).Do()
	if err != nil {
		t.Fatalf("create folder: %v", err)
	}
	up, err := srv.Files.Create(&drive.File{Name: "f.txt", Parents: []string{folder.Id}}).Media(strings.NewReader("hello")).Context(ctx).Do()
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if _, err := srv.Files.List().Q(fmt.Sprintf("'%s' in parents and trashed = false", folder.Id)).Context(ctx).Do(); err != nil {
		t.Fatalf("list: %v", err)
	}
	if _, err := srv.Files.Get(up.Id).Context(ctx).Do(); err != nil {
		t.Fatalf("get: %v", err)
	}
	if _, err := srv.Files.Copy(up.Id, &drive.File{Name: "g.txt"}).Context(ctx).Do(); err != nil {
		t.Fatalf("copy: %v", err)
	}
	if _, err := srv.Files.Update(up.Id, &drive.File{Name: "h.txt"}).Context(ctx).Do(); err != nil {
		t.Fatalf("update: %v", err)
	}
	if _, err := srv.About.Get().Fields("storageQuota").Context(ctx).Do(); err != nil {
		t.Fatalf("about: %v", err)
	}
	if err := srv.Files.Delete(up.Id).Context(ctx).Do(); err != nil {
		t.Fatalf("delete: %v", err)
	}

	want := map[Endpoint]int64{
		EndpointFilesCreate: 1, EndpointUploadCreate: 1, EndpointFilesList: 1, EndpointFilesGet: 1,
		EndpointFilesCopy: 1, EndpointFilesUpdate: 1, EndpointAbout: 1, EndpointFilesDelete: 1,
	}
	got := m.CallCounts()
	for ep, n := range want {
		if got[ep] != n {
			t.Errorf("%s: got %d calls, want %d (all: %v)", ep, got[ep], n, got)
		}
	}
	if m.Calls() != 8 || m.Calls(CreatingEndpoints...) != 3 {
		t.Errorf("total=%d creating=%d, want 8 and 3", m.Calls(), m.Calls(CreatingEndpoints...))
	}
	if len(m.Requests()) != 8 {
		t.Errorf("request log has %d entries, want 8", len(m.Requests()))
	}
	m.ResetCounters()
	if m.Calls() != 0 {
		t.Errorf("ResetCounters left %d calls", m.Calls())
	}
}

func TestMock_GoogleReasonFaultsParseAsGoogleAPIError(t *testing.T) {
	for _, reason := range []string{
		testutil.ReasonRateLimitExceeded, testutil.ReasonUserRateLimitExceeded,
		testutil.ReasonDailyLimitExceeded, testutil.ReasonStorageQuotaExceeded,
		testutil.ReasonForbidden, testutil.ReasonRateLimitExceeded429,
	} {
		t.Run(reason, func(t *testing.T) {
			m := NewMockDriveServer(nil)
			defer m.Close()
			srv := newTestService(t, m)
			spec := testutil.MustError(reason)
			h := m.InjectFault(Fault{Endpoint: EndpointFilesList, Reason: reason, Times: 1})

			_, err := srv.Files.List().Context(context.Background()).Do()
			var gErr *googleapi.Error
			if !errors.As(err, &gErr) {
				t.Fatalf("want *googleapi.Error, got %T %v", err, err)
			}
			if gErr.Code != spec.Code || len(gErr.Errors) != 1 || gErr.Errors[0].Reason != spec.Reason {
				t.Fatalf("parsed error = code %d errors %+v, want code %d reason %s", gErr.Code, gErr.Errors, spec.Code, spec.Reason)
			}
			if h.Fired() != 1 {
				t.Fatalf("fault fired %d times, want 1", h.Fired())
			}
			// Times:1 -> the next call passes.
			if _, err := srv.Files.List().Context(context.Background()).Do(); err != nil {
				t.Fatalf("second call should pass: %v", err)
			}
		})
	}
}

func TestMock_FaultModes(t *testing.T) {
	ctx := context.Background()
	create := func(srv *drive.Service) error {
		_, err := srv.Files.Create(&drive.File{Name: "X", MimeType: FolderMimeType, Parents: []string{"root"}}).Context(ctx).Do()
		return err
	}

	cases := []struct {
		mode        FaultMode
		wantFolders int
		wantHTTPErr bool
	}{
		{FaultRespond, 0, true},
		{FaultAfterCommit, 1, true},
		{FaultDropAfterCommit, 1, false},
		{FaultDropBeforeCommit, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.mode.String(), func(t *testing.T) {
			m := NewMockDriveServer(nil)
			defer m.Close()
			srv := newTestService(t, m)
			m.InjectFault(Fault{Endpoint: EndpointFilesCreate, Status: 500, Mode: tc.mode, Times: 1})

			err := create(srv)
			if err == nil {
				t.Fatalf("expected an error")
			}
			var gErr *googleapi.Error
			if isHTTP := errors.As(err, &gErr); isHTTP != tc.wantHTTPErr {
				t.Fatalf("HTTP error=%v (err=%v), want %v", isHTTP, err, tc.wantHTTPErr)
			}
			if got := len(m.FindChildren("root", "X")); got != tc.wantFolders {
				t.Fatalf("folders after fault: %d, want %d", got, tc.wantFolders)
			}
		})
	}
}

func TestMock_SkipAndMatch(t *testing.T) {
	m := NewMockDriveServer(nil)
	defer m.Close()
	srv := newTestService(t, m)
	ctx := context.Background()
	m.InjectFault(Fault{
		Endpoint: EndpointFilesList, Reason: testutil.ReasonForbidden, Skip: 1, Times: 1,
		Match: func(r *http.Request) bool { return strings.Contains(r.URL.Query().Get("q"), "secret") },
	})
	q := srv.Files.List().Q("name = 'secret'")
	if _, err := q.Context(ctx).Do(); err != nil {
		t.Fatalf("first matching call is skipped: %v", err)
	}
	if _, err := srv.Files.List().Q("name = 'other'").Context(ctx).Do(); err != nil {
		t.Fatalf("non-matching call: %v", err)
	}
	if _, err := srv.Files.List().Q("name = 'secret'").Context(ctx).Do(); err == nil {
		t.Fatalf("second matching call should fail")
	}
	if _, err := srv.Files.List().Q("name = 'secret'").Context(ctx).Do(); err != nil {
		t.Fatalf("Times exhausted: %v", err)
	}
}

func TestMock_StorageQuotaAboutAndEnforcement(t *testing.T) {
	m := NewMockDriveServer(nil)
	defer m.Close()
	srv := newTestService(t, m)
	ctx := context.Background()
	m.SetStorageQuota(100, 90, true)

	about, err := srv.About.Get().Fields("storageQuota").Context(ctx).Do()
	if err != nil {
		t.Fatalf("about: %v", err)
	}
	if about.StorageQuota.Limit != 100 || about.StorageQuota.Usage != 90 {
		t.Fatalf("quota = %+v", about.StorageQuota)
	}
	if _, err := srv.Files.Create(&drive.File{Name: "small"}).Media(bytes.NewReader(make([]byte, 10))).Context(ctx).Do(); err != nil {
		t.Fatalf("10 bytes fit: %v", err)
	}
	_, err = srv.Files.Create(&drive.File{Name: "big"}).Media(bytes.NewReader(make([]byte, 1))).Context(ctx).Do()
	var gErr *googleapi.Error
	if !errors.As(err, &gErr) || gErr.Code != 403 || gErr.Errors[0].Reason != "storageQuotaExceeded" {
		t.Fatalf("want 403 storageQuotaExceeded, got %v", err)
	}
	if m.StorageUsage() != 100 {
		t.Fatalf("usage=%d, want 100", m.StorageUsage())
	}
}

func TestMock_ResumableUploadInChunks(t *testing.T) {
	m := NewMockDriveServer(nil)
	defer m.Close()
	srv := newTestService(t, m)
	data := bytes.Repeat([]byte("0123456789abcdef"), 40000) // 640 000 bytes
	f, err := srv.Files.Create(&drive.File{Name: "big.bin", Parents: []string{"root"}}).
		Media(bytes.NewReader(data), googleapi.ChunkSize(256*1024)).Context(context.Background()).Do()
	if err != nil {
		t.Fatalf("resumable upload: %v", err)
	}
	got, _ := m.GetFile(f.Id)
	if got.Size != int64(len(data)) || got.Name != "big.bin" {
		t.Fatalf("stored %d bytes name %q", got.Size, got.Name)
	}
	if m.Calls(EndpointResumableInit) != 1 || m.Calls(EndpointResumableChunk) != 3 {
		t.Fatalf("resumable calls: %v", m.CallCounts())
	}
}

func TestMock_LatencyAndHook(t *testing.T) {
	m := NewMockDriveServer(nil)
	defer m.Close()
	srv := newTestService(t, m)
	m.SetLatency(EndpointFilesList, 60*time.Millisecond)
	var hooked atomic.Int32
	m.SetOnRequest(func(ep Endpoint, r *http.Request) {
		if ep == EndpointFilesList {
			hooked.Add(1)
		}
	})
	start := time.Now()
	if _, err := srv.Files.List().Context(context.Background()).Do(); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 60*time.Millisecond {
		t.Fatalf("latency not applied: %v", d)
	}
	if hooked.Load() != 1 {
		t.Fatalf("hook calls = %d", hooked.Load())
	}
}

func TestMock_ListPaginationIsStable(t *testing.T) {
	m := NewMockDriveServer(nil)
	defer m.Close()
	srv := newTestService(t, m)
	for i := 0; i < 25; i++ {
		m.AddFile(&MockFile{ID: fmt.Sprintf("id%02d", i), Name: fmt.Sprintf("n%02d", i), Parents: []string{"root"}, Content: []byte("x")})
	}
	seen := map[string]bool{}
	err := srv.Files.List().Q("'root' in parents and trashed = false").PageSize(7).Pages(context.Background(), func(fl *drive.FileList) error {
		for _, f := range fl.Files {
			if seen[f.Id] {
				return fmt.Errorf("duplicate %s across pages", f.Id)
			}
			seen[f.Id] = true
		}
		return nil
	})
	if err != nil || len(seen) != 25 {
		t.Fatalf("pages: err=%v seen=%d", err, len(seen))
	}
}

func TestTestutil_ErrorCatalog(t *testing.T) {
	for _, r := range testutil.ErrorReasons() {
		s := testutil.MustError(r)
		if s.Code == 0 || s.Reason == "" || !strings.Contains(string(s.Body()), `"reason":"`+s.Reason+`"`) {
			t.Errorf("%s: bad spec %+v body %s", r, s, s.Body())
		}
	}
	c := testutil.NewFakeClock(time.Time{})
	t0 := c.Now()
	c.Advance(11 * time.Minute)
	if c.Since(t0) != 11*time.Minute {
		t.Fatalf("fake clock: %v", c.Since(t0))
	}
}
