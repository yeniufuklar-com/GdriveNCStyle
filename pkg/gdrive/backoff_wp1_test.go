package gdrive

// WP1 (docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md §4): the
// BackoffTransport retries a 403/429 only when the error class is Transient
// or RateLimited. Permanent classes (StorageFull, DailyLimit,
// PermissionDenied) and a definitive invalid_grant return at once.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation/testutil"
	"golang.org/x/oauth2"
)

// reasonServer answers the first failTimes requests (0 = all) with the
// catalogued Google error for reason, then 200 OK.
func reasonServer(t *testing.T, reason, retryAfter string, failTimes int32) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := n.Add(1)
		if failTimes == 0 || c <= failTimes {
			testutil.MustError(reason).WriteError(w, retryAfter)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(ts.Close)
	return ts, &n
}

func fastBackoff(base http.RoundTripper) *BackoffTransport {
	tr := NewBackoffTransport(base, nil)
	tr.MaxRetries = 3
	tr.InitialInterval = 5 * time.Millisecond
	tr.MaxInterval = 10 * time.Millisecond
	tr.MinInterval = 0
	return tr
}

func TestBackoff_PermanentGoogleReasonsAreNotRetried(t *testing.T) {
	for _, reason := range []string{
		testutil.ReasonStorageQuotaExceeded,
		testutil.ReasonDailyLimitExceeded,
		testutil.ReasonInsufficientFilePermissions,
		testutil.ReasonAppNotAuthorizedToFile,
		testutil.ReasonForbidden,
	} {
		reason := reason
		t.Run(reason, func(t *testing.T) {
			ts, n := reasonServer(t, reason, "", 0)
			client := &http.Client{Transport: fastBackoff(http.DefaultTransport)}
			resp, err := client.Get(ts.URL + "/drive/v3/files")
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != 403 {
				t.Fatalf("status = %d, want 403", resp.StatusCode)
			}
			if got := n.Load(); got != 1 {
				t.Fatalf("%s: %d requests, want exactly 1 (permanent class, no retry)", reason, got)
			}
		})
	}
}

func TestBackoff_RateLimitReasonsAreRetried(t *testing.T) {
	for _, reason := range []string{
		testutil.ReasonUserRateLimitExceeded,
		testutil.ReasonRateLimitExceeded,
		testutil.ReasonRateLimitExceeded429,
		testutil.ReasonSharingRateLimitExceeded,
	} {
		reason := reason
		t.Run(reason, func(t *testing.T) {
			ts, n := reasonServer(t, reason, "", 2)
			client := &http.Client{Transport: fastBackoff(http.DefaultTransport)}
			resp, err := client.Get(ts.URL + "/drive/v3/files")
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Fatalf("status = %d, want 200 after retries", resp.StatusCode)
			}
			if got := n.Load(); got != 3 {
				t.Fatalf("%s: %d requests, want 3 (2 rate-limited + 1 success)", reason, got)
			}
		})
	}
}

func TestBackoff_RetryAfterHTTPDate(t *testing.T) {
	// HTTP-date has one-second resolution: now+2s waits between ~1 s and 2 s.
	date := time.Now().Add(2 * time.Second).UTC().Format(http.TimeFormat)
	ts, n := reasonServer(t, testutil.ReasonRateLimitExceeded429, date, 1)
	client := &http.Client{Transport: fastBackoff(http.DefaultTransport)}
	start := time.Now()
	resp, err := client.Get(ts.URL + "/drive/v3/files")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	elapsed := time.Since(start)
	if n.Load() != 2 || resp.StatusCode != 200 {
		t.Fatalf("requests=%d status=%d, want 2 / 200", n.Load(), resp.StatusCode)
	}
	if elapsed < 900*time.Millisecond {
		t.Fatalf("Retry-After HTTP-date ignored: retried after %v (InitialInterval 5ms)", elapsed)
	}
}

func TestBackoff_RetryAfterSecondsOn403RateLimit(t *testing.T) {
	ts, n := reasonServer(t, testutil.ReasonUserRateLimitExceeded, "1", 1)
	client := &http.Client{Transport: fastBackoff(http.DefaultTransport)}
	start := time.Now()
	resp, err := client.Get(ts.URL + "/drive/v3/files")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if n.Load() != 2 {
		t.Fatalf("requests=%d, want 2", n.Load())
	}
	if e := time.Since(start); e < 900*time.Millisecond {
		t.Fatalf("Retry-After: 1 on 403 rate limit ignored: retried after %v", e)
	}
}

func TestBackoff_DefinitiveInvalidGrantIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, &url.Error{Op: "Get", URL: r.URL.String(), Err: &oauth2.RetrieveError{ErrorCode: "invalid_grant"}}
	})
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.invalid/drive/v3/files", nil)
	_, err := fastBackoff(base).RoundTrip(req)
	if err == nil || !IsDefinitiveTokenRejection(err) {
		t.Fatalf("want the invalid_grant error back, got %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("invalid_grant: %d attempts, want 1", got)
	}

	// A non-definitive token endpoint failure keeps today's retry behaviour.
	calls.Store(0)
	base2 := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, &url.Error{Op: "Get", URL: r.URL.String(), Err: &oauth2.RetrieveError{ErrorCode: "temporarily_unavailable"}}
	})
	_, _ = fastBackoff(base2).RoundTrip(req)
	if got := calls.Load(); got != 4 {
		t.Fatalf("temporarily_unavailable: %d attempts, want 4 (MaxRetries 3 + 1)", got)
	}
}
