// Package testutil holds dependency-free helpers shared by the test suites of
// pkg/gdrive, pkg/ncommander and test/simulation.
//
// It must stay a leaf package (standard library only): pkg/gdrive's own
// internal tests import it, and test/simulation imports pkg/gdrive, so any
// dependency on a project package here would create an import cycle.
package testutil

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"sort"
)

// Google Drive API v3 error reasons used by the fault injection helpers.
const (
	ReasonRateLimitExceeded           = "rateLimitExceeded"
	ReasonUserRateLimitExceeded       = "userRateLimitExceeded"
	ReasonDailyLimitExceeded          = "dailyLimitExceeded"
	ReasonStorageQuotaExceeded        = "storageQuotaExceeded"
	ReasonForbidden                   = "forbidden"
	ReasonInsufficientFilePermissions = "insufficientFilePermissions"
	ReasonAppNotAuthorizedToFile      = "appNotAuthorizedToFile"
	ReasonSharingRateLimitExceeded    = "sharingRateLimitExceeded"
	ReasonNotFound                    = "notFound"
	ReasonBadRequest                  = "badRequest"
	ReasonAuthError                   = "authError"
	ReasonBackendError                = "backendError"
	// WP6 (real-Drive spike S6.1): create/copy with a pre-generated ID.
	ReasonFileIDInUse     = "fileIdInUse"
	ReasonFileIDNotUsable = "fileIdNotUsable"
	// ReasonRateLimitExceeded429 is the HTTP 429 flavour of rateLimitExceeded
	// (Drive returns the same reason with either 403 or 429).
	ReasonRateLimitExceeded429 = "rateLimitExceeded/429"
)

// ErrorSpec describes one Google API error as Drive v3 returns it.
type ErrorSpec struct {
	Code    int    // HTTP status code
	Domain  string // errors[].domain
	Reason  string // errors[].reason
	Message string // error.message and errors[].message
	Status  string // optional error.status (gRPC style), omitted when empty
}

// The messages follow the Drive v3 "Resolve errors" documentation. They are
// best-effort reproductions (plan §9.4: the exact reason list is still to be
// verified against a real account); classification code must key on Reason
// and Code, never on Message.
var catalog = map[string]ErrorSpec{
	ReasonRateLimitExceeded:           {Code: 403, Domain: "usageLimits", Reason: "rateLimitExceeded", Message: "Rate Limit Exceeded"},
	ReasonRateLimitExceeded429:        {Code: 429, Domain: "usageLimits", Reason: "rateLimitExceeded", Message: "Rate Limit Exceeded", Status: "RESOURCE_EXHAUSTED"},
	ReasonUserRateLimitExceeded:       {Code: 403, Domain: "usageLimits", Reason: "userRateLimitExceeded", Message: "User Rate Limit Exceeded"},
	ReasonDailyLimitExceeded:          {Code: 403, Domain: "usageLimits", Reason: "dailyLimitExceeded", Message: "Daily Limit Exceeded"},
	ReasonStorageQuotaExceeded:        {Code: 403, Domain: "usageLimits", Reason: "storageQuotaExceeded", Message: "The user's Drive storage quota has been exceeded."},
	ReasonSharingRateLimitExceeded:    {Code: 403, Domain: "usageLimits", Reason: "sharingRateLimitExceeded", Message: "Rate limit exceeded. User message: \"Sorry, you have exceeded your sharing quota.\""},
	ReasonForbidden:                   {Code: 403, Domain: "global", Reason: "forbidden", Message: "Forbidden"},
	ReasonInsufficientFilePermissions: {Code: 403, Domain: "global", Reason: "insufficientFilePermissions", Message: "The user does not have sufficient permissions for this file."},
	ReasonAppNotAuthorizedToFile:      {Code: 403, Domain: "global", Reason: "appNotAuthorizedToFile", Message: "The user has not granted the app write access to the file."},
	ReasonNotFound:                    {Code: 404, Domain: "global", Reason: "notFound", Message: "File not found."},
	ReasonBadRequest:                  {Code: 400, Domain: "global", Reason: "badRequest", Message: "Bad Request"},
	ReasonAuthError:                   {Code: 401, Domain: "global", Reason: "authError", Message: "Invalid Credentials"},
	ReasonBackendError:                {Code: 500, Domain: "global", Reason: "backendError", Message: "Backend Error"},
	ReasonFileIDInUse:                 {Code: 409, Domain: "global", Reason: "fileIdInUse", Message: "A file already exists with the provided ID."},
	ReasonFileIDNotUsable:             {Code: 400, Domain: "global", Reason: "fileIdNotUsable", Message: "The provided file ID is not usable."},
}

// LookupError returns the catalogued spec for a reason key (see the Reason*
// constants).
func LookupError(reason string) (ErrorSpec, bool) {
	s, ok := catalog[reason]
	return s, ok
}

// ErrorReasons lists every catalogued reason key, sorted.
func ErrorReasons() []string {
	out := make([]string, 0, len(catalog))
	for k := range catalog {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// MustError returns the spec for a reason key and panics on an unknown key,
// so a typo in a test fails loudly instead of injecting a generic error.
func MustError(reason string) ErrorSpec {
	s, ok := catalog[reason]
	if !ok {
		panic("testutil: unknown Google error reason: " + reason)
	}
	return s
}

// Body renders the spec as the JSON error envelope Drive v3 returns:
//
//	{"error":{"errors":[{"domain":..,"reason":..,"message":..}],"code":403,"message":..}}
//
// googleapi.CheckResponse parses this into a *googleapi.Error whose Errors[0].Reason
// is Reason, exactly as for a real response.
func (s ErrorSpec) Body() []byte {
	type item struct {
		Domain  string `json:"domain"`
		Reason  string `json:"reason"`
		Message string `json:"message"`
	}
	type inner struct {
		Errors  []item `json:"errors"`
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status,omitempty"`
	}
	b, _ := json.Marshal(struct {
		Error inner `json:"error"`
	}{inner{
		Errors:  []item{{Domain: s.Domain, Reason: s.Reason, Message: s.Message}},
		Code:    s.Code,
		Message: s.Message,
		Status:  s.Status,
	}})
	return b
}

// ErrorBody is shorthand for MustError(reason).Body().
func ErrorBody(reason string) []byte { return MustError(reason).Body() }

// WriteError writes the spec as an HTTP response. retryAfter, when non-empty,
// is sent as the Retry-After header (seconds or HTTP-date, verbatim).
func (s ErrorSpec) WriteError(w http.ResponseWriter, retryAfter string) {
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	if retryAfter != "" {
		w.Header().Set("Retry-After", retryAfter)
	}
	w.WriteHeader(s.Code)
	_, _ = w.Write(s.Body())
}

// ErrorResponse builds an *http.Response carrying the spec, for tests that
// fake an http.RoundTripper instead of running a server.
func (s ErrorSpec) ErrorResponse(req *http.Request, retryAfter string) *http.Response {
	h := make(http.Header)
	h.Set("Content-Type", "application/json; charset=UTF-8")
	if retryAfter != "" {
		h.Set("Retry-After", retryAfter)
	}
	body := s.Body()
	return &http.Response{
		StatusCode:    s.Code,
		Status:        http.StatusText(s.Code),
		Header:        h,
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       req,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
	}
}
