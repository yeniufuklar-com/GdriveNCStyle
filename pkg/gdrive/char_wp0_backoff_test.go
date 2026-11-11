package gdrive_test

// WP0 characterization of BackoffTransport against the shared mock Drive
// (docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md K1, K2). External test
// package because test/simulation imports pkg/gdrive.
//
// These tests PIN THE BEHAVIOUR of v2.5.3. WP1 (403 reason handling) has
// updated TestBackoff_RetriesByGoogleReason on purpose (see its comment);
// WP6 (non-idempotent POST) is expected to change
// TestChar_BackoffRetriesPOSTOnServerError and must update it with the reason.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/test/simulation"
	"gdrive_mirror_wails/test/simulation/testutil"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
)

func newBackoffMock(t *testing.T) (*simulation.MockDriveServer, *drive.Service) {
	t.Helper()
	m := simulation.NewMockDriveServer(nil)
	t.Cleanup(m.Close)
	srv, err := m.DriveServiceWithBackoff(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return m, srv
}

// K2: a folder-create POST whose outcome is ambiguous (server committed, then
// 5xx or connection loss) is re-sent unconditionally -> duplicate folders.
//
// WP6 changed this on purpose: with strict_idempotent_create on (default) an
// ID-less POST is no longer re-sent after an uncertain failure
// (ErrOutcomeUnknown; see idempotent_wp6_test.go for the new behaviour). The
// test now pins that the setting OFF restores the v2.5.3 behaviour exactly.
func TestChar_BackoffRetriesPOSTOnServerError(t *testing.T) {
	gdrive.SetStrictIdempotentCreate(false)
	t.Cleanup(func() { gdrive.SetStrictIdempotentCreate(true) })
	cases := []struct {
		name         string
		mode         simulation.FaultMode
		wantRequests int64 // POST /files requests seen by the server
		wantFolders  int   // folders named "Dup" afterwards
	}{
		// Server rejected the first attempt without side effects: retry is harmless.
		{"500_not_committed", simulation.FaultRespond, 2, 1},
		// Server created the folder, then answered 500: retry creates a second one.
		{"500_after_commit", simulation.FaultAfterCommit, 2, 2},
		// Server created the folder, then the connection dropped: same duplicate.
		{"drop_after_commit", simulation.FaultDropAfterCommit, 2, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, srv := newBackoffMock(t)
			m.InjectFault(simulation.Fault{
				Endpoint: simulation.EndpointFilesCreate, Status: 500, Mode: tc.mode, Times: 1,
			})
			f, err := srv.Files.Create(&drive.File{Name: "Dup", MimeType: simulation.FolderMimeType, Parents: []string{"root"}}).
				Context(context.Background()).Do()
			if err != nil {
				t.Fatalf("create should succeed after retry, got %v", err)
			}
			got := len(m.FindChildren("root", "Dup"))
			t.Logf("%s: POST /files requests=%d, folders named Dup=%d, returned id=%s", tc.name, m.Calls(simulation.EndpointFilesCreate), got, f.Id)
			if n := m.Calls(simulation.EndpointFilesCreate); n != tc.wantRequests {
				t.Fatalf("POST /files requests = %d, want %d", n, tc.wantRequests)
			}
			if got != tc.wantFolders {
				t.Fatalf("folders named Dup = %d, want %d", got, tc.wantFolders)
			}
		})
	}

	// Media upload (multipart POST): the body is not buffered for replay, so the
	// retry re-sends a request whose body has already been consumed.
	t.Run("multipart_upload_500_after_commit", func(t *testing.T) {
		m, srv := newBackoffMock(t)
		m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Status: 500, Mode: simulation.FaultAfterCommit, Times: 1})
		_, err := srv.Files.Create(&drive.File{Name: "f.txt", Parents: []string{"root"}}).
			Media(strings.NewReader("hello world")).Context(context.Background()).Do()
		files := m.FindChildren("root", "f.txt")
		var sizes []int64
		for _, f := range files {
			sizes = append(sizes, f.Size)
		}
		t.Logf("upload POSTs=%d err=%v files named f.txt=%d sizes=%v",
			m.Calls(simulation.EndpointUploadCreate), err, len(files), sizes)
		if len(files) < 1 {
			t.Fatalf("the committed first attempt must exist")
		}
		if n := m.Calls(simulation.EndpointUploadCreate); n != 2 {
			t.Fatalf("upload POSTs = %d, want 2 (retried)", n)
		}
		if len(files) != 2 {
			t.Fatalf("files named f.txt = %d, want 2 (duplicate reproduced today)", len(files))
		}
	})
}

// K1: which 403/429 reasons BackoffTransport retries (MaxRetries = 5, i.e.
// up to 6 requests).
//
// Was TestChar_BackoffRetriesByGoogleReason (WP0). Updated on purpose by WP1:
// the retry decision now comes from gdrive.ClassifyResponse instead of a
// case-sensitive body substring check. dailyLimitExceeded (permanent for the
// day) went from 6 requests to 1; storageQuotaExceeded stays at 1, but now
// because it is classified StorageFull, not because "QuotaExceeded" happened
// not to match "quotaExceeded".
//
// WP2: the mock's transport now shares the account throttle, and a
// coordinated rate limit no longer burns MaxRetries while the request is
// within MaxRateLimitWait. This test pins the per-request retry DECISION per
// reason, so it disables that budget (MaxRateLimitWait < 0: pre-WP2
// counting); TestBackoff_RateLimitBudgetWithThrottle pins the WP2 path.
func TestBackoff_RetriesByGoogleReason(t *testing.T) {
	want := map[string]int64{
		testutil.ReasonRateLimitExceeded:     6,
		testutil.ReasonRateLimitExceeded429:  6,
		testutil.ReasonUserRateLimitExceeded: 6,
		testutil.ReasonDailyLimitExceeded:    1, // WP1: DailyLimit, not retried (was 6)
		testutil.ReasonStorageQuotaExceeded:  1, // WP1: StorageFull, not retried by class
		testutil.ReasonForbidden:             1, // PermissionDenied
	}
	for reason, wantReq := range want {
		reason, wantReq := reason, wantReq
		t.Run(reason, func(t *testing.T) {
			t.Parallel()
			m := simulation.NewMockDriveServer(nil)
			t.Cleanup(m.Close)
			tr := m.BackoffTransport(nil)
			tr.MaxRateLimitWait = -1 // per-request retry count (see above)
			srv, err := m.DriveServiceWithTransport(context.Background(), tr)
			if err != nil {
				t.Fatal(err)
			}
			m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesList, Reason: reason})
			_, err = srv.Files.List().Context(context.Background()).Do()
			var gErr *googleapi.Error
			if !errors.As(err, &gErr) || gErr.Errors[0].Reason != testutil.MustError(reason).Reason {
				t.Fatalf("want googleapi error with reason %s, got %v", reason, err)
			}
			if n := m.Calls(simulation.EndpointFilesList); n != wantReq {
				t.Fatalf("%s: %d requests, want %d", reason, n, wantReq)
			}
		})
	}
}

// WP2: with the account throttle, a request that keeps getting rate limited
// is retried after each shared pause until MaxRateLimitWait has passed since
// its first 429 (not just MaxRetries+1 = 6 times), then the rate limit is
// returned. Non-rate-limit reasons are unaffected.
func TestBackoff_RateLimitBudgetWithThrottle(t *testing.T) {
	for _, reason := range []string{testutil.ReasonRateLimitExceeded429, testutil.ReasonUserRateLimitExceeded} {
		t.Run(reason, func(t *testing.T) {
			m := simulation.NewMockDriveServer(nil)
			t.Cleanup(m.Close)
			tr := m.BackoffTransport(nil)
			tr.MaxRateLimitWait = 1500 * time.Millisecond
			srv, err := m.DriveServiceWithTransport(context.Background(), tr)
			if err != nil {
				t.Fatal(err)
			}
			m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesList, Reason: reason})
			start := time.Now()
			_, err = srv.Files.List().Context(context.Background()).Do()
			took := time.Since(start)
			var gErr *googleapi.Error
			if !errors.As(err, &gErr) || gErr.Code != testutil.MustError(reason).Code {
				t.Fatalf("want the rate-limit error after the budget, got %v", err)
			}
			n := m.Calls(simulation.EndpointFilesList)
			t.Logf("%s: %d requests in %v (budget 1.5s)", reason, n, took)
			if n <= 6 || took < 1500*time.Millisecond || took > 10*time.Second {
				t.Fatalf("%d requests in %v: want > 6 requests over ≈ the 1.5 s budget", n, took)
			}
			if st := m.Throttle().Stats(); st.RateLimited != n || st.Pauses < 1 {
				t.Fatalf("throttle stats %+v, want RateLimited=%d", st, n)
			}
		})
	}
}
