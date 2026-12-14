package gdrive

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/i18n"
)

// BackoffTransport wraps an http.RoundTripper and adds exponential backoff with full jitter
// on HTTP 429 (Too Many Requests), HTTP 5xx errors, HTTP 403 rate limits, and transient network errors.
// It also provides request pacing to smooth burst calls against Google Drive API limits.
type BackoffTransport struct {
	Base            http.RoundTripper
	MaxRetries      int
	InitialInterval time.Duration
	MaxInterval     time.Duration
	Multiplier      float64
	JitterFraction  float64
	MinInterval     time.Duration
	lastRequestMu   sync.Mutex
	lastRequestTime time.Time
	Logger          func(level string, msg string)
	// Throttle (WP2) is the shared rate-limit state of the account this
	// transport belongs to. Every attempt waits while the account is paused;
	// a rate-limited response (429 / 403 rate reasons) pauses the whole
	// account for Retry-After (or the computed backoff), so every worker of
	// every engine using the account stops together. nil = per-request
	// backoff only (pre-WP2 behaviour).
	Throttle *AccountThrottle
	// MaxRetryAfter caps a server-supplied Retry-After (default
	// DefaultMaxRetryAfter = 5 min).
	MaxRetryAfter time.Duration
	// MaxRateLimitWait (WP2, only with a Throttle): while a request keeps
	// getting rate limited, it is retried after each shared pause without
	// consuming MaxRetries, until this much time has passed since its first
	// rate-limited response (default DefaultMaxRateLimitWait = 60 s; a
	// negative value disables it: every rate-limited attempt then counts
	// against MaxRetries as before WP2). Only
	// the post-pause probe is sent during a rate-limit episode, so waiting
	// requests are not burnt one by one (no per-file error flood); after the
	// budget the rate limit is returned to the caller (NCommander's breaker,
	// engines' error handling).
	MaxRateLimitWait time.Duration
	// followAPILimits (WP9) is set by NewBackoffTransport: while MaxRetries /
	// MaxInterval still hold the built-in defaults, every request uses the
	// configured limits (SetAPIRetryLimits) instead, so a SaveConfig change
	// reaches already cached services. A value set explicitly on the field
	// (tests, the simulation server) wins. Struct literals never follow.
	followAPILimits bool
}

// WP9: configurable retry limits (config.json "api_max_retries" and
// "api_max_backoff_seconds"; advanced, no UI). The defaults are the
// pre-WP9 hard-coded values, so behaviour at the defaults is unchanged.
const (
	DefaultAPIMaxRetries = 5
	MinAPIMaxRetries     = 0
	MaxAPIMaxRetries     = 10
	DefaultAPIMaxBackoff = 32 * time.Second
	MinAPIMaxBackoff     = 1 * time.Second
	MaxAPIMaxBackoff     = 300 * time.Second
)

var (
	apiMaxRetries atomic.Int64 // read via APIRetryLimits
	apiMaxBackoff atomic.Int64 // nanoseconds
)

func init() {
	apiMaxRetries.Store(DefaultAPIMaxRetries)
	apiMaxBackoff.Store(int64(DefaultAPIMaxBackoff))
}

// SetAPIRetryLimits sets the retry count and the exponential backoff cap
// used by every BackoffTransport built with NewBackoffTransport (Drive and
// Gmail). Values are clamped to [MinAPIMaxRetries, MaxAPIMaxRetries] and
// [MinAPIMaxBackoff, MaxAPIMaxBackoff]; a negative retry count or a
// non-positive backoff means the default. The shared Retry-After pause
// (MaxRetryAfter) and the rate-limit wait budget (MaxRateLimitWait) are
// separate and not affected.
func SetAPIRetryLimits(maxRetries int, maxBackoff time.Duration) {
	switch {
	case maxRetries < MinAPIMaxRetries:
		maxRetries = DefaultAPIMaxRetries
	case maxRetries > MaxAPIMaxRetries:
		maxRetries = MaxAPIMaxRetries
	}
	switch {
	case maxBackoff <= 0:
		maxBackoff = DefaultAPIMaxBackoff
	case maxBackoff < MinAPIMaxBackoff:
		maxBackoff = MinAPIMaxBackoff
	case maxBackoff > MaxAPIMaxBackoff:
		maxBackoff = MaxAPIMaxBackoff
	}
	apiMaxRetries.Store(int64(maxRetries))
	apiMaxBackoff.Store(int64(maxBackoff))
}

// APIRetryLimits reports the configured retry count and backoff cap.
func APIRetryLimits() (maxRetries int, maxBackoff time.Duration) {
	return int(apiMaxRetries.Load()), time.Duration(apiMaxBackoff.Load())
}

// retryLimits returns the limits of one RoundTrip (see followAPILimits).
func (t *BackoffTransport) retryLimits() (int, time.Duration) {
	maxRetries, maxInterval := t.MaxRetries, t.MaxInterval
	if t.followAPILimits {
		cfgRetries, cfgBackoff := APIRetryLimits()
		if maxRetries == DefaultAPIMaxRetries {
			maxRetries = cfgRetries
		}
		if maxInterval == DefaultAPIMaxBackoff {
			maxInterval = cfgBackoff
		}
	}
	return maxRetries, maxInterval
}

// backoffDelay is the exponential backoff (±JitterFraction, at least
// 100 ms) before retry number retries+1, capped at maxInterval.
func (t *BackoffTransport) backoffDelay(retries int, maxInterval time.Duration) time.Duration {
	baseDelay := float64(t.InitialInterval) * math.Pow(t.Multiplier, float64(retries))
	if baseDelay > float64(maxInterval) {
		baseDelay = float64(maxInterval)
	}
	// Add ±JitterFraction random fluctuation
	jitter := (rand.Float64()*2 - 1) * t.JitterFraction * baseDelay
	delay := time.Duration(baseDelay + jitter)
	if delay < 100*time.Millisecond {
		delay = 100 * time.Millisecond
	}
	return delay
}

// DefaultMaxRateLimitWait is the default BackoffTransport.MaxRateLimitWait.
// 60 s covers Google's per-user per-minute quota window; a longer episode is
// handed to the caller (NCommander's circuit breaker shows it to the user).
const DefaultMaxRateLimitWait = 60 * time.Second

// NewBackoffTransport creates a new BackoffTransport wrapping the given base transport.
func NewBackoffTransport(base http.RoundTripper, logger func(string, string)) *BackoffTransport {
	if base == nil {
		base = http.DefaultTransport
	}
	return &BackoffTransport{
		Base:            base,
		MaxRetries:      DefaultAPIMaxRetries,
		InitialInterval: 1 * time.Second,
		MaxInterval:     DefaultAPIMaxBackoff,
		Multiplier:      2.0,
		JitterFraction:  0.2,
		MinInterval:     25 * time.Millisecond,
		Logger:          logger,
		MaxRetryAfter:   DefaultMaxRetryAfter,
		// WP2: only used with a Throttle.
		MaxRateLimitWait: DefaultMaxRateLimitWait,
		// WP9: api_max_retries / api_max_backoff_seconds.
		followAPILimits: true,
	}
}

func (t *BackoffTransport) log(level string, msg string) {
	if t.Logger != nil {
		t.Logger(level, msg)
	}
}

// pace enforces a small interval between consecutive outgoing requests to prevent burst spikes.
func (t *BackoffTransport) pace(ctx context.Context) error {
	if t.MinInterval <= 0 {
		return nil
	}
	t.lastRequestMu.Lock()
	now := time.Now()
	elapsed := now.Sub(t.lastRequestTime)
	var sleepDuration time.Duration
	if elapsed < t.MinInterval {
		sleepDuration = t.MinInterval - elapsed
		t.lastRequestTime = now.Add(sleepDuration)
	} else {
		t.lastRequestTime = now
	}
	t.lastRequestMu.Unlock()

	if sleepDuration > 0 {
		timer := time.NewTimer(sleepDuration)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}
	return nil
}

// isRetryableStatus returns true for HTTP statuses that represent transient / recoverable errors.
func isRetryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests: // 429
		return true
	case http.StatusInternalServerError: // 500
		return true
	case http.StatusBadGateway: // 502
		return true
	case http.StatusServiceUnavailable: // 503
		return true
	case http.StatusGatewayTimeout: // 504
		return true
	default:
		return false
	}
}

// RoundTrip executes a single HTTP transaction, retrying upon transient errors, 429/5xx status codes, or 403 rate limits.
func (t *BackoffTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	maxRetries, maxInterval := t.retryLimits()
	maxAttempts := maxRetries + 1
	if maxAttempts < 1 {
		maxAttempts = 1
	}

	// Buffer small JSON request bodies (e.g. JSON metadata for folder creation/updates/queries)
	// so they can be safely re-sent on subsequent retry attempts if GetBody is not natively provided.
	// Streaming media uploads (multipart/octet-stream/resumable chunks) manage their own chunking/retries.
	contentType := req.Header.Get("Content-Type")
	isJSONReq := strings.Contains(contentType, "application/json") || contentType == ""
	if isJSONReq && req.Body != nil && req.GetBody == nil && req.ContentLength >= 0 && req.ContentLength < 2*1024*1024 {
		bodyBytes, readErr := io.ReadAll(req.Body)
		if readErr == nil {
			req.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			req.GetBody = func() (io.ReadCloser, error) {
				return io.NopCloser(bytes.NewReader(bodyBytes)), nil
			}
		}
	}

	// WP6: a non-idempotent POST (create/copy without a pre-generated ID) is
	// re-sent only when the server certainly did not process it.
	strict := StrictIdempotentCreate() && requiresCertainRetry(req)

	th := t.Throttle
	retries := 0                   // retries done so far (backoff exponent)
	var rateLimitedSince time.Time // first rate-limited response of this request
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		// Respect context cancellation before issuing the request
		if err := req.Context().Err(); err != nil {
			return nil, err
		}

		// Rewind request body on retries if GetBody is available
		if retries > 0 && req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				t.log("ERROR", i18n.Tf("log_backoff_001", "Yeniden deneme sırasında request body okunamadı: %v", err))
				return nil, err
			}
			req.Body = body
		}

		// WP2: wait while the account is paused (shared Retry-After), then
		// pace. The pause is checked again after pacing so a request never
		// leaves while its account is paused.
		ticket, err := t.admit(req)
		if err != nil {
			return nil, err
		}
		if th != nil {
			th.noteRequest()
		}

		attemptReq := req
		var wrote atomic.Bool
		if strict {
			attemptReq = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
				WroteRequest: func(info httptrace.WroteRequestInfo) {
					if info.Err == nil {
						wrote.Store(true)
					}
				},
			}))
		}
		resp, err := t.baseRoundTrip(attemptReq, th, ticket)

		// Check if error or status is retryable
		shouldRetry := false
		rateLimited := false
		var reason string
		var retryAfterDuration time.Duration
		var info ErrorInfo

		if err != nil {
			if req.Context().Err() != nil {
				// Don't retry if the context itself was canceled
				if th != nil {
					th.Release(ticket)
				}
				if attempt >= maxAttempts {
					return resp, err
				}
				return nil, req.Context().Err()
			}
			// A definitive invalid_grant from the token endpoint can never
			// succeed on retry (WP1 error classes). Every other transport
			// error keeps the pre-WP1 retry policy (WP6 owns that policy).
			if Classify(err).Class != ClassAuthInvalid {
				shouldRetry = true
				reason = fmt.Sprintf("Ağ/Bağlantı Hatası: %v", err)
			}
		} else if resp != nil {
			switch {
			case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests:
				// 403/429: decide by the Google error class (WP1). Only
				// RateLimited/Transient are retried; StorageFull, DailyLimit,
				// PermissionDenied and unknown 403 reasons return at once.
				// Peek at the first 4 KiB for the Google reason; the caller
				// still gets the complete body.
				bodyBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
				resp.Body = readCloser{io.MultiReader(bytes.NewReader(bodyBytes), resp.Body), resp.Body}
				if readErr == nil {
					info = ClassifyResponse(resp.StatusCode, bodyBytes)
				} else {
					info = ClassifyResponse(resp.StatusCode, nil)
				}
				if info.Class == ClassRateLimited || info.Class == ClassTransient {
					shouldRetry = true
					rateLimited = info.Class == ClassRateLimited
					reason = fmt.Sprintf("HTTP %d (Google İstek Hız Sınırı: %s)", resp.StatusCode, reasonOr(info.Reason, http.StatusText(resp.StatusCode)))
					retryAfterDuration = t.capRetryAfter(ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now()))
				}
			case isRetryableStatus(resp.StatusCode):
				shouldRetry = true
				reason = fmt.Sprintf("HTTP %d (%s)", resp.StatusCode, http.StatusText(resp.StatusCode))
				// Retry-After (delta-seconds or HTTP-date) if returned by Google API
				retryAfterDuration = t.capRetryAfter(ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now()))
			}
		}

		// WP6: an uncertain failure of a non-idempotent POST is not retried:
		// the server may have created the item already (a 429 / rate-limited
		// 403 is a refusal, and a transport error before the request was
		// fully written cannot have been processed).
		if shouldRetry && strict && !rateLimited && (err == nil || wrote.Load()) {
			status := 0
			if resp != nil {
				status = resp.StatusCode
				if resp.Body != nil {
					_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
					_ = resp.Body.Close()
				}
			}
			if th != nil {
				th.Release(ticket)
			}
			t.log("WARNING", i18n.Tf("log_backoff_002", "⚠️ Google API isteğinin sonucu belirsiz [%s] (İstek: %s %s); yinelenen öğe oluşmaması için yeniden gönderilmiyor, doğrulanacak.", reason, req.Method, req.URL.Path))
			return nil, &OutcomeUnknownError{Method: req.Method, Path: req.URL.Path, Status: status, Cause: err}
		}

		// Backoff delay of this attempt (Retry-After wins).
		var delay time.Duration
		if retryAfterDuration > 0 {
			delay = retryAfterDuration
		} else {
			delay = t.backoffDelay(retries, maxInterval)
		}

		// WP2: a rate limit is account-wide: pause every request of the
		// account (also on the last attempt, for the other workers).
		if th != nil {
			if rateLimited {
				applied := th.Pause(delay, resp.StatusCode, info.Reason, retryAfterDuration)
				if applied >= time.Second || attempt == 1 {
					t.log("WARNING", i18n.Tf("log_backoff_003", "⏸️ Google hesabı hız sınırında (%s): bu hesabın tüm istekleri %v bekletiliyor.", reasonOr(info.Reason, http.StatusText(resp.StatusCode)), applied.Round(time.Millisecond)))
				}
			}
			th.Release(ticket)
		}

		// WP2: a coordinated rate limit does not burn the retry budget
		// while the request is within MaxRateLimitWait.
		withinRateLimitBudget := false
		if rateLimited && th != nil {
			now := time.Now()
			if rateLimitedSince.IsZero() {
				rateLimitedSince = now
			}
			withinRateLimitBudget = now.Sub(rateLimitedSince) < t.maxRateLimitWait()
		}

		// If this is the last attempt, return whatever we got
		if !shouldRetry || (attempt >= maxAttempts && !withinRateLimitBudget) {
			return resp, err
		}
		if withinRateLimitBudget {
			attempt-- // the loop's attempt++ keeps the MaxRetries budget intact
		}
		retries++
		if th != nil {
			th.noteRetry()
		}

		// Drain and close previous response body to avoid connection leaks
		if resp != nil && resp.Body != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
		}

		t.log("WARNING", i18n.Tf("log_backoff_004", "⚠️ Google API Geçici Hata [%s] (İstek: %s %s). %v sonra yeniden denenecek (Deneme: %d/%d)...",
			reason, req.Method, req.URL.Path, delay.Round(time.Millisecond), attempt, maxRetries))

		if rateLimited && th != nil {
			// The shared pause (Acquire at the top of the loop) is the wait.
			continue
		}

		// Wait with context cancellation support
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-req.Context().Done():
			timer.Stop()
			return nil, req.Context().Err()
		}
	}

	return nil, fmt.Errorf("maksimum yeniden deneme sayısı (%d) aşıldı", maxRetries)
}

func (t *BackoffTransport) maxRateLimitWait() time.Duration {
	switch {
	case t.MaxRateLimitWait < 0:
		return 0
	case t.MaxRateLimitWait == 0:
		return DefaultMaxRateLimitWait
	}
	return t.MaxRateLimitWait
}

type readCloser struct {
	io.Reader
	io.Closer
}

// capRetryAfter bounds a server-supplied Retry-After (MaxRetryAfter, default
// DefaultMaxRetryAfter).
func (t *BackoffTransport) capRetryAfter(d time.Duration) time.Duration {
	limit := t.MaxRetryAfter
	if limit <= 0 {
		limit = DefaultMaxRetryAfter
	}
	if d > limit {
		return limit
	}
	return d
}

// admit waits for the account throttle (if any) and paces non-media
// requests. When the account got paused while this request was pacing, the
// ticket is handed back and the request waits again.
// baseRoundTrip calls Base.RoundTrip; if it panics, the throttle ticket
// (possibly the account's probe after a pause) is handed back before the
// panic goes on, so the other requests of the account are not held until the
// probe timeout. Release is a no-op for a ticket already released.
func (t *BackoffTransport) baseRoundTrip(req *http.Request, th *AccountThrottle, ticket ThrottleTicket) (*http.Response, error) {
	defer func() {
		if r := recover(); r != nil {
			if th != nil {
				th.Release(ticket)
			}
			panic(r)
		}
	}()
	return t.Base.RoundTrip(req)
}

func (t *BackoffTransport) admit(req *http.Request) (ThrottleTicket, error) {
	// Smooth burst rate (media upload/download streams are exempt from the 25ms pace barrier)
	isMediaStream := req.URL != nil && (strings.Contains(req.URL.Path, "/upload/") || req.URL.Query().Get("alt") == "media")
	th := t.Throttle
	for {
		var ticket ThrottleTicket
		if th != nil {
			tk, err := th.Acquire(req.Context())
			if err != nil {
				return ThrottleTicket{}, err
			}
			ticket = tk
		}
		if !isMediaStream {
			if err := t.pace(req.Context()); err != nil {
				if th != nil {
					th.Release(ticket)
				}
				return ThrottleTicket{}, err
			}
		}
		if th == nil || !th.Paused() {
			return ticket, nil
		}
		th.Release(ticket)
	}
}

// RetryWithBackoff is a general-purpose retry helper for arbitrary Go operations with exponential backoff.
func RetryWithBackoff(ctx context.Context, maxAttempts int, initialInterval time.Duration, logger func(string, string), op func() error) error {
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	if initialInterval <= 0 {
		initialInterval = 1 * time.Second
	}

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}

		err := op()
		if err == nil {
			return nil
		}

		if attempt >= maxAttempts {
			return err
		}

		baseDelay := float64(initialInterval) * math.Pow(2.0, float64(attempt-1))
		if baseDelay > 30*float64(time.Second) {
			baseDelay = 30 * float64(time.Second)
		}
		jitter := (rand.Float64()*0.4 - 0.2) * baseDelay
		delay := time.Duration(baseDelay + jitter)

		if logger != nil {
			logger("WARNING", i18n.Tf("log_backoff_005", "⚠️ İşlem hatası: %v. %v sonra yeniden denenecek (%d/%d)...",
				err, delay.Round(time.Millisecond), attempt, maxAttempts))
		}

		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}
	return nil
}

// idempotentPOSTSuffixes are POST endpoints that do not create a new item
// (re-sending them cannot leave a duplicate): Gmail label changes and trash,
// Drive permission create, watch / stop channels. Drive keeps one permission
// per grantee, but every re-sent permissions.create with notification enabled
// mails the invitee again, so "/permissions" counts as idempotent only when
// the request carries sendNotificationEmail=false (the default is true).
var idempotentPOSTSuffixes = []string{"/modify", "/batchModify", "/trash", "/untrash", "/batchDelete", "/permissions", "/watch", "/stop"}

// requiresCertainRetry reports whether req is a non-idempotent POST: any POST
// except the idempotent endpoints above and a create/copy carrying a
// pre-generated file ID (WithPresetFileID marker, or an "id" in a buffered
// JSON body).
func requiresCertainRetry(req *http.Request) bool {
	if req == nil || req.Method != http.MethodPost {
		return false
	}
	if presetFileID(req.Context()) != "" {
		return false
	}
	p := ""
	if req.URL != nil {
		p = strings.TrimRight(req.URL.Path, "/")
	}
	for _, suf := range idempotentPOSTSuffixes {
		if !strings.HasSuffix(p, suf) {
			continue
		}
		if suf == "/permissions" && (req.URL == nil || req.URL.Query().Get("sendNotificationEmail") != "false") {
			break // may send an invitation e-mail: needs a certain retry
		}
		return false
	}
	if req.GetBody != nil && strings.Contains(req.Header.Get("Content-Type"), "application/json") {
		if body, err := req.GetBody(); err == nil {
			b, _ := io.ReadAll(io.LimitReader(body, 64*1024))
			_ = body.Close()
			var probe struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(b, &probe) == nil && probe.ID != "" {
				return false
			}
		}
	}
	return true
}
