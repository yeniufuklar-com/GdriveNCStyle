package gdrive

// Error classification shared by every transfer layer (plan WP1,
// docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md): BackoffTransport
// (retry or not), the NCommander circuit breaker (trip or not) and the
// transfer/upload/download engines (halt the job or not) all decide from the
// same ErrorInfo.
//
// Design rule: permanent classes are kept narrow. Anything that is not
// positively recognised is ClassUnknown, which every layer treats exactly as
// before WP1 (per-file failure, no halt, no breaker trip, no new retries).

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"
)

// ErrorClass is the coarse category of a Drive / transfer error.
type ErrorClass int

const (
	ClassNone             ErrorClass = iota // no error
	ClassUnknown                            // not recognised: behaves as before WP1
	ClassTransient                          // 5xx / backendError: retry
	ClassRateLimited                        // 429, 403 (user)rateLimitExceeded: retry, trips breaker
	ClassDailyLimit                         // 403 dailyLimitExceeded: permanent for the day
	ClassStorageFull                        // 403 storageQuotaExceeded: permanent until space is freed
	ClassPermissionDenied                   // 403 forbidden / insufficientFilePermissions / appNotAuthorizedToFile
	ClassNotFound                           // 404
	ClassAuthInvalid                        // 401, definitive oauth2 invalid_grant
	ClassNetwork                            // connection reset/refused, DNS, timeout, unexpected EOF, TLS
	ClassCancelled                          // context.Canceled
)

var classNames = map[ErrorClass]string{
	ClassNone:             "none",
	ClassUnknown:          "unknown",
	ClassTransient:        "transient",
	ClassRateLimited:      "rate_limited",
	ClassDailyLimit:       "daily_limit",
	ClassStorageFull:      "storage_full",
	ClassPermissionDenied: "permission_denied",
	ClassNotFound:         "not_found",
	ClassAuthInvalid:      "auth_invalid",
	ClassNetwork:          "network",
	ClassCancelled:        "cancelled",
}

// String returns the stable snake_case code used in events and logs.
func (c ErrorClass) String() string {
	if s, ok := classNames[c]; ok {
		return s
	}
	return "unknown"
}

// HaltsJob reports whether a single error of this class stops a whole job.
// AuthInvalid and PermissionDenied go through JobHalter streaks instead: a
// definitive invalid_grant halts at once, a plain HTTP 401 only on the second
// consecutive observation, and PermissionDenied after repeated denials, so
// one stray 401 or one forbidden file does not stop an otherwise working job.
func (c ErrorClass) HaltsJob() bool {
	switch c {
	case ClassStorageFull, ClassDailyLimit:
		return true
	}
	return false
}

// IsPermanent reports whether retrying the same request cannot help.
func (c ErrorClass) IsPermanent() bool {
	switch c {
	case ClassStorageFull, ClassDailyLimit, ClassAuthInvalid, ClassPermissionDenied:
		return true
	}
	return false
}

// UserMessageKey returns the i18n key shown when a job is halted by this
// class ("" for classes that never halt a job).
func (c ErrorClass) UserMessageKey() string {
	switch c {
	case ClassStorageFull:
		return "nc_halt_storage_full"
	case ClassDailyLimit:
		return "nc_halt_daily_limit"
	case ClassPermissionDenied:
		return "nc_halt_permission"
	case ClassAuthInvalid:
		return "nc_halt_auth"
	}
	return ""
}

// ErrorInfo is the classification result.
type ErrorInfo struct {
	Class          ErrorClass
	Retryable      bool          // worth re-sending the same request
	RetryAfter     time.Duration // server-requested wait (0 = none)
	Reason         string        // Google reason or a short code ("timeout", "invalid_grant", ...)
	HTTPStatus     int           // 0 when not an HTTP error
	UserMessageKey string        // i18n key for a job halt ("" if this class never halts)
}

func newInfo(c ErrorClass, reason string, status int) ErrorInfo {
	return ErrorInfo{
		Class:          c,
		Retryable:      c == ClassTransient || c == ClassRateLimited || c == ClassNetwork,
		Reason:         reason,
		HTTPStatus:     status,
		UserMessageKey: c.UserMessageKey(),
	}
}

// Google reasons by class. Matching is case-insensitive and exact.
var reasonClasses = map[string]ErrorClass{
	"storagequotaexceeded":    ClassStorageFull,
	"dailylimitexceeded":      ClassDailyLimit,
	"dailylimitexceededunreg": ClassDailyLimit,

	"ratelimitexceeded":        ClassRateLimited,
	"userratelimitexceeded":    ClassRateLimited,
	"sharingratelimitexceeded": ClassRateLimited,
	"quotaexceeded":            ClassRateLimited, // generic per-project quota (not storage)

	"forbidden":                   ClassPermissionDenied,
	"insufficientfilepermissions": ClassPermissionDenied,
	"insufficientpermissions":     ClassPermissionDenied,
	"appnotauthorizedtofile":      ClassPermissionDenied,
	"domainpolicy":                ClassPermissionDenied,

	"notfound": ClassNotFound,

	"autherror": ClassAuthInvalid,

	"backenderror":  ClassTransient,
	"internalerror": ClassTransient,
}

// classPriority: when one response carries several reasons, the most
// specific/permanent wins.
var classPriority = []ErrorClass{
	ClassStorageFull, ClassDailyLimit, ClassAuthInvalid, ClassRateLimited,
	ClassPermissionDenied, ClassNotFound, ClassTransient,
}

func classifyReasons(reasons []string) (ErrorClass, string) {
	best, bestReason := ClassUnknown, ""
	bestRank := len(classPriority)
	for _, r := range reasons {
		c, ok := reasonClasses[strings.ToLower(strings.TrimSpace(r))]
		if !ok {
			continue
		}
		for rank, pc := range classPriority {
			if pc == c && rank < bestRank {
				best, bestReason, bestRank = c, r, rank
			}
		}
	}
	return best, bestReason
}

// classifyStatus decides from the HTTP status alone, given the class (if any)
// derived from the reasons.
func classifyStatus(status int, byReason ErrorClass, reason string) ErrorInfo {
	if byReason != ClassUnknown {
		// A permission/not-found reason only counts on its matching status;
		// 403 "forbidden" is permission, but e.g. a 500 with reason
		// "forbidden" is still a server error.
		switch byReason {
		case ClassPermissionDenied:
			if status == http.StatusForbidden {
				return newInfo(byReason, reason, status)
			}
		case ClassNotFound:
			if status == http.StatusNotFound {
				return newInfo(byReason, reason, status)
			}
		default:
			return newInfo(byReason, reason, status)
		}
	}
	switch {
	case status == http.StatusTooManyRequests:
		return newInfo(ClassRateLimited, reasonOr(reason, "http_429"), status)
	case status == http.StatusUnauthorized:
		return newInfo(ClassAuthInvalid, reasonOr(reason, "http_401"), status)
	case status == http.StatusNotFound:
		return newInfo(ClassNotFound, reasonOr(reason, "http_404"), status)
	case status == http.StatusInternalServerError, status == http.StatusBadGateway,
		status == http.StatusServiceUnavailable, status == http.StatusGatewayTimeout:
		return newInfo(ClassTransient, reasonOr(reason, "http_"+strconv.Itoa(status)), status)
	}
	return newInfo(ClassUnknown, reason, status)
}

func reasonOr(r, def string) string {
	if r != "" {
		return r
	}
	return def
}

// googleErrorEnvelope is the Drive v3 JSON error body.
type googleErrorEnvelope struct {
	Error struct {
		Code   int    `json:"code"`
		Status string `json:"status"`
		Errors []struct {
			Reason string `json:"reason"`
		} `json:"errors"`
		Details []struct {
			Reason string `json:"reason"`
		} `json:"details"`
	} `json:"error"`
}

// reasonsFromBody extracts the Google reasons from a JSON error body; for a
// non-JSON body it falls back to case-insensitive known-reason tokens.
func reasonsFromBody(body []byte) []string {
	if len(body) == 0 {
		return nil
	}
	var env googleErrorEnvelope
	if json.Unmarshal(body, &env) == nil {
		var out []string
		for _, e := range env.Error.Errors {
			out = append(out, e.Reason)
		}
		for _, d := range env.Error.Details {
			out = append(out, d.Reason)
		}
		if len(out) > 0 {
			return out
		}
	}
	return reasonTokens(strings.ToLower(string(body)))
}

// reasonTokens finds known reason names inside lower-cased free text.
// Longer names are checked first so "userratelimitexceeded" is reported as
// itself, and "storagequotaexceeded" is never mistaken for "quotaexceeded".
func reasonTokens(lower string) []string {
	var out []string
	for _, r := range []string{
		"storagequotaexceeded", "dailylimitexceededunreg", "dailylimitexceeded",
		"sharingratelimitexceeded", "userratelimitexceeded", "ratelimitexceeded",
		"insufficientfilepermissions", "appnotauthorizedtofile",
		// Generic per-project quota. Checked last: "storagequotaexceeded"
		// has already been blanked out above, so it can never match here.
		"quotaexceeded",
	} {
		if strings.Contains(lower, r) {
			out = append(out, r)
			lower = strings.ReplaceAll(lower, r, " ")
		}
	}
	return out
}

// ClassifyResponse classifies an HTTP error response from its status and
// (possibly truncated) body. Retry-After is not seen here; callers that have
// the header use ParseRetryAfter.
func ClassifyResponse(status int, body []byte) ErrorInfo {
	byReason, reason := classifyReasons(reasonsFromBody(body))
	return classifyStatus(status, byReason, reason)
}

// ParseRetryAfter parses a Retry-After header value in either delta-seconds
// or HTTP-date form. It returns 0 for an empty, invalid, non-positive or past
// value.
func ParseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs <= 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

var networkKeywords = []string{
	"connection reset",
	"broken pipe",
	"i/o timeout",
	"network is unreachable",
	"no route to host",
	"connection refused",
	"connection closed",
	"unexpected eof",
	"transport connection broken",
}

var rateLimitPhrases = []string{
	"too many requests",
	"status: 429",
	"code 429",
	"http 429",
	"error 429",
	"429 too many",
}

// Classify classifies any error returned by the Drive client, the oauth2
// token source, the network stack or a transfer engine (wrapped with %w, or
// even flattened to text with %v).
func Classify(err error) ErrorInfo {
	if err == nil {
		return ErrorInfo{Class: ClassNone}
	}
	if errors.Is(err, context.Canceled) {
		return newInfo(ClassCancelled, "cancelled", 0)
	}
	// WP4 guards: the job pauses before Google would refuse the upload.
	if errors.Is(err, ErrDailySoftLimit) {
		return newInfo(ClassDailyLimit, ReasonDailySoftLimit, 0)
	}
	if errors.Is(err, ErrStorageWouldFill) {
		return newInfo(ClassStorageFull, ReasonStoragePreflight, 0)
	}

	// WP6: a non-idempotent POST that was not re-sent after an uncertain
	// failure. Same class as the underlying failure (5xx: Transient, transport
	// error: Network), so breakers and engines react as before; the transport
	// itself never re-sends it (callers verify first, see CreateIdempotent).
	var ouErr *OutcomeUnknownError
	if errors.As(err, &ouErr) && ouErr != nil {
		if ouErr.Status != 0 {
			return newInfo(ClassTransient, "outcome_unknown", ouErr.Status)
		}
		return newInfo(ClassNetwork, "outcome_unknown", 0)
	}

	// oauth2 token endpoint. Only a definitive invalid_grant is AuthInvalid
	// (same rule as token removal, IsDefinitiveTokenRejection); configuration
	// errors (invalid_client, ...) stay Unknown, server errors Transient.
	var rErr *oauth2.RetrieveError
	if errors.As(err, &rErr) && rErr != nil {
		if isDefinitiveTokenRejection(err) {
			return newInfo(ClassAuthInvalid, "invalid_grant", 0)
		}
		if rErr.Response != nil && rErr.Response.StatusCode >= 500 {
			return newInfo(ClassTransient, "token_endpoint_"+strconv.Itoa(rErr.Response.StatusCode), rErr.Response.StatusCode)
		}
		return newInfo(ClassUnknown, reasonOr(rErr.ErrorCode, "token_error"), 0)
	}

	var gErr *googleapi.Error
	if errors.As(err, &gErr) && gErr != nil {
		var reasons []string
		for _, it := range gErr.Errors {
			reasons = append(reasons, it.Reason)
		}
		if len(reasons) == 0 {
			reasons = reasonsFromBody([]byte(gErr.Body))
		}
		byReason, reason := classifyReasons(reasons)
		info := classifyStatus(gErr.Code, byReason, reason)
		if gErr.Header != nil {
			info.RetryAfter = ParseRetryAfter(gErr.Header.Get("Retry-After"), time.Now())
		}
		return info
	}

	// TLS certificate problems are network-level but retrying cannot fix them.
	var uaErr x509.UnknownAuthorityError
	var ciErr x509.CertificateInvalidError
	var hnErr x509.HostnameError
	if errors.As(err, &uaErr) || errors.As(err, &ciErr) || errors.As(err, &hnErr) {
		info := newInfo(ClassNetwork, "tls_certificate", 0)
		info.Retryable = false
		return info
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return newInfo(ClassNetwork, "timeout", 0)
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return newInfo(ClassNetwork, "dns", 0)
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return newInfo(ClassNetwork, "net_"+opErr.Op, 0)
	}
	for _, errno := range []syscall.Errno{syscall.ECONNRESET, syscall.ECONNREFUSED, syscall.ECONNABORTED, syscall.EPIPE, syscall.ENETUNREACH, syscall.EHOSTUNREACH} {
		if errors.Is(err, errno) {
			return newInfo(ClassNetwork, "net_errno", 0)
		}
	}
	var nErr net.Error
	if errors.As(err, &nErr) && nErr.Timeout() {
		return newInfo(ClassNetwork, "timeout", 0)
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return newInfo(ClassNetwork, "unexpected_eof", 0)
	}

	// Text fallback for errors whose type was lost (fmt.Errorf("%v")).
	lower := strings.ToLower(err.Error())
	if byReason, reason := classifyReasons(reasonTokens(lower)); byReason != ClassUnknown {
		status := 0
		if byReason == ClassPermissionDenied {
			status = http.StatusForbidden // tokens only match 403-only reasons
		}
		return classifyStatus(status, byReason, reason)
	}
	for _, p := range rateLimitPhrases {
		if strings.Contains(lower, p) {
			return newInfo(ClassRateLimited, "http_429", 0)
		}
	}
	for _, kw := range networkKeywords {
		if strings.Contains(lower, kw) {
			return newInfo(ClassNetwork, "net_text", 0)
		}
	}
	return newInfo(ClassUnknown, "", 0)
}

// DefaultPermissionHaltThreshold is the number of consecutive
// PermissionDenied failures (with no success in between) after which a job is
// halted: the target is evidently not writable, but one forbidden file alone
// does not stop a job.
const DefaultPermissionHaltThreshold = 5

// DefaultAuthHaltThreshold is the number of consecutive plain HTTP 401
// failures after which a job is halted (a definitive oauth2 invalid_grant
// halts at once).
const DefaultAuthHaltThreshold = 2

// JobHalter decides, for one job, when a permanent error stops the whole job.
// It is safe for concurrent use by the job's workers.
type JobHalter struct {
	PermissionThreshold int
	AuthThreshold       int

	mu              sync.Mutex
	consecutivePerm int
	consecutiveAuth int
	halted          bool
	info            ErrorInfo
	err             error
}

// NewJobHalter returns a JobHalter with the default thresholds.
func NewJobHalter() *JobHalter {
	return &JobHalter{PermissionThreshold: DefaultPermissionHaltThreshold, AuthThreshold: DefaultAuthHaltThreshold}
}

// ObserveSuccess records a successful task (resets the permission and auth streaks).
func (h *JobHalter) ObserveSuccess() {
	h.mu.Lock()
	h.consecutivePerm = 0
	h.consecutiveAuth = 0
	h.mu.Unlock()
}

// ObserveError records a failed task. It returns the classification and true
// exactly once: for the failure that halts the job.
func (h *JobHalter) ObserveError(err error) (ErrorInfo, bool) {
	info := Classify(err)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.halted {
		return info, false
	}
	halt := info.Class.HaltsJob()
	if info.Class == ClassPermissionDenied {
		h.consecutivePerm++
		th := h.PermissionThreshold
		if th <= 0 {
			th = DefaultPermissionHaltThreshold
		}
		halt = h.consecutivePerm >= th
	}
	if info.Class == ClassAuthInvalid {
		if info.Reason == "invalid_grant" {
			halt = true // definitive: the token can never work again
		} else {
			h.consecutiveAuth++
			th := h.AuthThreshold
			if th <= 0 {
				th = DefaultAuthHaltThreshold
			}
			halt = h.consecutiveAuth >= th
		}
	}
	if halt {
		h.halted = true
		h.info = info
		h.err = err
	}
	return info, halt
}

// Halted returns the halting classification and error, if the job is halted.
func (h *JobHalter) Halted() (ErrorInfo, error, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.info, h.err, h.halted
}

// IsHalted reports whether the job has been halted.
func (h *JobHalter) IsHalted() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.halted
}
