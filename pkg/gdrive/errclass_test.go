package gdrive

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"syscall"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation/testutil"
	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"
)

// apiErr builds the *googleapi.Error the Drive client produces for a
// catalogued Google error (same path as googleapi.CheckResponse).
func apiErr(t *testing.T, reason string, retryAfter string) error {
	t.Helper()
	resp := testutil.MustError(reason).ErrorResponse(nil, retryAfter)
	err := googleapi.CheckResponse(resp)
	if err == nil {
		t.Fatalf("%s: CheckResponse returned nil", reason)
	}
	return err
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

func TestClassify_Table(t *testing.T) {
	type want struct {
		class     ErrorClass
		retryable bool
		key       string
	}
	perm := func(c ErrorClass, key string) want { return want{c, false, key} }
	retry := func(c ErrorClass) want { return want{c, true, ""} }

	cases := []struct {
		name string
		err  error
		want want
	}{
		// --- Google 403 / 429 reasons (real JSON bodies via CheckResponse)
		{"403 rateLimitExceeded", apiErr(t, testutil.ReasonRateLimitExceeded, ""), retry(ClassRateLimited)},
		{"429 rateLimitExceeded", apiErr(t, testutil.ReasonRateLimitExceeded429, ""), retry(ClassRateLimited)},
		{"403 userRateLimitExceeded", apiErr(t, testutil.ReasonUserRateLimitExceeded, ""), retry(ClassRateLimited)},
		{"403 sharingRateLimitExceeded", apiErr(t, testutil.ReasonSharingRateLimitExceeded, ""), retry(ClassRateLimited)},
		{"403 dailyLimitExceeded", apiErr(t, testutil.ReasonDailyLimitExceeded, ""), perm(ClassDailyLimit, "nc_halt_daily_limit")},
		{"403 storageQuotaExceeded", apiErr(t, testutil.ReasonStorageQuotaExceeded, ""), perm(ClassStorageFull, "nc_halt_storage_full")},
		{"403 forbidden", apiErr(t, testutil.ReasonForbidden, ""), perm(ClassPermissionDenied, "nc_halt_permission")},
		{"403 insufficientFilePermissions", apiErr(t, testutil.ReasonInsufficientFilePermissions, ""), perm(ClassPermissionDenied, "nc_halt_permission")},
		{"403 appNotAuthorizedToFile", apiErr(t, testutil.ReasonAppNotAuthorizedToFile, ""), perm(ClassPermissionDenied, "nc_halt_permission")},
		{"401 authError", apiErr(t, testutil.ReasonAuthError, ""), perm(ClassAuthInvalid, "nc_halt_auth")},
		{"404 notFound", apiErr(t, testutil.ReasonNotFound, ""), perm(ClassNotFound, "")},
		{"400 badRequest", apiErr(t, testutil.ReasonBadRequest, ""), perm(ClassUnknown, "")},
		{"500 backendError", apiErr(t, testutil.ReasonBackendError, ""), retry(ClassTransient)},
		{"502 bare", &googleapi.Error{Code: 502}, retry(ClassTransient)},
		{"503 bare", &googleapi.Error{Code: 503}, retry(ClassTransient)},
		{"504 bare", &googleapi.Error{Code: 504}, retry(ClassTransient)},
		{"429 bare", &googleapi.Error{Code: 429}, retry(ClassRateLimited)},
		{"403 unknown reason", &googleapi.Error{Code: 403, Errors: []googleapi.ErrorItem{{Reason: "cannotDownloadAbusiveFile"}}}, perm(ClassUnknown, "")},
		// wrapped with %w and flattened with %v (type lost) keep their class
		{"wrapped %w storage", fmt.Errorf("upload: %w", apiErr(t, testutil.ReasonStorageQuotaExceeded, "")), perm(ClassStorageFull, "nc_halt_storage_full")},
		{"flattened %v storage", fmt.Errorf("upload: %v", apiErr(t, testutil.ReasonStorageQuotaExceeded, "")), perm(ClassStorageFull, "nc_halt_storage_full")},
		{"flattened %v daily", fmt.Errorf("x: %v", apiErr(t, testutil.ReasonDailyLimitExceeded, "")), perm(ClassDailyLimit, "nc_halt_daily_limit")},
		{"flattened %v rate", fmt.Errorf("x: %v", apiErr(t, testutil.ReasonUserRateLimitExceeded, "")), retry(ClassRateLimited)},
		{"text Too Many Requests", errors.New("Too Many Requests"), retry(ClassRateLimited)},
		{"text quota exceeded (not storage)", errors.New("userRateLimitExceeded: quota exceeded"), retry(ClassRateLimited)},
		{"text bare quotaExceeded", errors.New("googleapi: Error 403: Quota exceeded for quota metric 'Queries', quotaExceeded"), retry(ClassRateLimited)},
		{"text storage wins over quotaExceeded", errors.New("x: storageQuotaExceeded"), perm(ClassStorageFull, "nc_halt_storage_full")},
		// --- auth
		{"oauth invalid_grant", &url.Error{Op: "Post", URL: "https://oauth2.googleapis.com/token", Err: &oauth2.RetrieveError{ErrorCode: "invalid_grant"}}, perm(ClassAuthInvalid, "nc_halt_auth")},
		{"oauth invalid_client (config)", &oauth2.RetrieveError{ErrorCode: "invalid_client"}, perm(ClassUnknown, "")},
		{"oauth 503 from token endpoint", &oauth2.RetrieveError{Response: &http.Response{StatusCode: 503}}, retry(ClassTransient)},
		{"invalid_grant text only", errors.New(`googleapi: Error 400: q="invalid_grant"`), perm(ClassUnknown, "")},
		// --- network
		{"connection reset", &url.Error{Op: "Get", URL: "u", Err: &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}}, retry(ClassNetwork)},
		{"connection refused", &url.Error{Op: "Get", URL: "u", Err: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}}, retry(ClassNetwork)},
		{"broken pipe text", errors.New("write: broken pipe"), retry(ClassNetwork)},
		{"dns", &url.Error{Op: "Get", URL: "u", Err: &net.DNSError{Err: "no such host", Name: "www.googleapis.com", IsNotFound: true}}, retry(ClassNetwork)},
		{"timeout net.Error", &url.Error{Op: "Get", URL: "u", Err: timeoutErr{}}, retry(ClassNetwork)},
		{"unexpected EOF", &url.Error{Op: "Get", URL: "u", Err: io.ErrUnexpectedEOF}, retry(ClassNetwork)},
		{"tls unknown authority", &url.Error{Op: "Get", URL: "u", Err: x509.UnknownAuthorityError{}}, want{ClassNetwork, false, ""}},
		{"deadline exceeded", context.DeadlineExceeded, retry(ClassNetwork)},
		// --- cancellation and plain errors
		{"context canceled", context.Canceled, perm(ClassCancelled, "")},
		{"wrapped canceled", fmt.Errorf("upload: %w", context.Canceled), perm(ClassCancelled, "")},
		{"local not exist", os.ErrNotExist, perm(ClassUnknown, "")},
		{"plain unknown", errors.New("something odd"), perm(ClassUnknown, "")},
	}
	if len(cases) < 25 {
		t.Fatalf("plan requires >= 25 cases, have %d", len(cases))
	}
	for _, tc := range cases {
		got := Classify(tc.err)
		if got.Class != tc.want.class || got.Retryable != tc.want.retryable || got.UserMessageKey != tc.want.key {
			t.Errorf("%s: Classify = {%s retry=%v key=%q reason=%q}, want {%s retry=%v key=%q}  (err: %v)",
				tc.name, got.Class, got.Retryable, got.UserMessageKey, got.Reason, tc.want.class, tc.want.retryable, tc.want.key, tc.err)
		}
	}
	if got := Classify(nil); got.Class != ClassNone {
		t.Errorf("Classify(nil) = %s, want none", got.Class)
	}
}

func TestClassify_ReasonAndStatus(t *testing.T) {
	info := Classify(fmt.Errorf("w: %w", apiErr(t, testutil.ReasonStorageQuotaExceeded, "")))
	if info.Reason != "storageQuotaExceeded" || info.HTTPStatus != 403 {
		t.Fatalf("reason/status = %q/%d", info.Reason, info.HTTPStatus)
	}
	if !info.Class.HaltsJob() || ClassRateLimited.HaltsJob() || ClassUnknown.HaltsJob() {
		t.Fatal("HaltsJob: only StorageFull, DailyLimit, AuthInvalid halt immediately")
	}
	if ClassPermissionDenied.HaltsJob() {
		t.Fatal("PermissionDenied halts only after repeated denials (JobHalter)")
	}
}

func TestClassify_RetryAfter(t *testing.T) {
	info := Classify(apiErr(t, testutil.ReasonRateLimitExceeded429, "7"))
	if info.RetryAfter != 7*time.Second {
		t.Fatalf("RetryAfter seconds = %v", info.RetryAfter)
	}
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	if d := ParseRetryAfter("120", now); d != 2*time.Minute {
		t.Fatalf("seconds: %v", d)
	}
	if d := ParseRetryAfter(now.Add(90*time.Second).Format(http.TimeFormat), now); d != 90*time.Second {
		t.Fatalf("http-date: %v", d)
	}
	if d := ParseRetryAfter(now.Add(-time.Minute).Format(http.TimeFormat), now); d != 0 {
		t.Fatalf("past date: %v", d)
	}
	for _, bad := range []string{"", "  ", "-5", "0", "soon", "Wed, 99 Foo"} {
		if d := ParseRetryAfter(bad, now); d != 0 {
			t.Fatalf("%q: %v, want 0", bad, d)
		}
	}
}

func TestClassifyResponse(t *testing.T) {
	cases := []struct {
		status int
		reason string
		want   ErrorClass
	}{
		{403, testutil.ReasonStorageQuotaExceeded, ClassStorageFull},
		{403, testutil.ReasonDailyLimitExceeded, ClassDailyLimit},
		{403, testutil.ReasonUserRateLimitExceeded, ClassRateLimited},
		{429, testutil.ReasonRateLimitExceeded429, ClassRateLimited},
		{403, testutil.ReasonForbidden, ClassPermissionDenied},
	}
	for _, c := range cases {
		got := ClassifyResponse(c.status, testutil.ErrorBody(c.reason))
		if got.Class != c.want {
			t.Errorf("%d %s: %s, want %s", c.status, c.reason, got.Class, c.want)
		}
	}
	// Non-JSON body: fall back to case-insensitive reason tokens, then status.
	if got := ClassifyResponse(403, []byte("<html>StorageQuotaExceeded</html>")); got.Class != ClassStorageFull {
		t.Errorf("html body: %s", got.Class)
	}
	if got := ClassifyResponse(429, nil); got.Class != ClassRateLimited || !got.Retryable {
		t.Errorf("bare 429: %+v", got)
	}
	if got := ClassifyResponse(403, nil); got.Class != ClassUnknown || got.Retryable {
		t.Errorf("bare 403: %+v (today: not retried)", got)
	}
}

func TestJobHalter(t *testing.T) {
	h := NewJobHalter()
	// Unknown / transient / rate-limited failures never halt.
	for _, e := range []error{errors.New("odd"), &googleapi.Error{Code: 503}, apiErr(t, testutil.ReasonUserRateLimitExceeded, ""), context.Canceled} {
		if _, halt := h.ObserveError(e); halt {
			t.Fatalf("%v must not halt", e)
		}
	}
	// Permission: only after PermissionHaltThreshold consecutive denials; a success resets.
	perm := apiErr(t, testutil.ReasonInsufficientFilePermissions, "")
	for i := 1; i < h.PermissionThreshold; i++ {
		if _, halt := h.ObserveError(perm); halt {
			t.Fatalf("permission denial #%d halted early", i)
		}
	}
	h.ObserveSuccess()
	for i := 1; i < h.PermissionThreshold; i++ {
		if _, halt := h.ObserveError(perm); halt {
			t.Fatalf("after reset, denial #%d halted early", i)
		}
	}
	info, halt := h.ObserveError(perm)
	if !halt || info.Class != ClassPermissionDenied {
		t.Fatalf("threshold reached: halt=%v class=%s", halt, info.Class)
	}
	// Exactly once.
	if _, again := h.ObserveError(apiErr(t, testutil.ReasonStorageQuotaExceeded, "")); again {
		t.Fatal("second halt reported")
	}
	if got, err, ok := h.Halted(); !ok || got.Class != ClassPermissionDenied || err == nil {
		t.Fatalf("Halted() = %v %v %v", got, err, ok)
	}

	h2 := NewJobHalter()
	if info, halt := h2.ObserveError(apiErr(t, testutil.ReasonStorageQuotaExceeded, "")); !halt || info.Class != ClassStorageFull {
		t.Fatal("storage full must halt on the first error")
	}
}

func TestJobHalter_AuthInvalid(t *testing.T) {
	http401 := apiErr(t, testutil.ReasonAuthError, "")

	// A plain HTTP 401 halts only on the second consecutive observation.
	h := NewJobHalter()
	if _, halt := h.ObserveError(http401); halt {
		t.Fatal("first 401 must not halt")
	}
	h.ObserveSuccess() // a success in between resets the streak
	if _, halt := h.ObserveError(http401); halt {
		t.Fatal("401 after a success must not halt")
	}
	info, halt := h.ObserveError(http401)
	if !halt || info.Class != ClassAuthInvalid || info.UserMessageKey != "nc_halt_auth" {
		t.Fatalf("second consecutive 401: halt=%v info=%+v", halt, info)
	}

	// A definitive invalid_grant halts at once.
	h2 := NewJobHalter()
	grant := &url.Error{Op: "Post", URL: "https://oauth2.googleapis.com/token", Err: &oauth2.RetrieveError{ErrorCode: "invalid_grant"}}
	if info, halt := h2.ObserveError(grant); !halt || info.Class != ClassAuthInvalid {
		t.Fatalf("invalid_grant: halt=%v info=%+v", halt, info)
	}
}
