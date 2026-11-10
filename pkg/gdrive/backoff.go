package gdrive

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"strings"
	"sync"
	"time"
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
}

// NewBackoffTransport creates a new BackoffTransport wrapping the given base transport.
func NewBackoffTransport(base http.RoundTripper, logger func(string, string)) *BackoffTransport {
	if base == nil {
		base = http.DefaultTransport
	}
	return &BackoffTransport{
		Base:            base,
		MaxRetries:      5,
		InitialInterval: 1 * time.Second,
		MaxInterval:     32 * time.Second,
		Multiplier:      2.0,
		JitterFraction:  0.2,
		MinInterval:     25 * time.Millisecond,
		Logger:          logger,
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
	maxAttempts := t.MaxRetries + 1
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

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		// Respect context cancellation before issuing the request
		if err := req.Context().Err(); err != nil {
			return nil, err
		}

		// Rewind request body on retries if GetBody is available
		if attempt > 1 && req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				t.log("ERROR", fmt.Sprintf("Yeniden deneme sırasında request body okunamadı: %v", err))
				return nil, err
			}
			req.Body = body
		}

		// Smooth burst rate (media upload/download streams are exempt from the 25ms pace barrier)
		isMediaStream := req.URL != nil && (strings.Contains(req.URL.Path, "/upload/") || req.URL.Query().Get("alt") == "media")
		if !isMediaStream {
			if pErr := t.pace(req.Context()); pErr != nil {
				return nil, pErr
			}
		}

		resp, err := t.Base.RoundTrip(req)

		// If this is the last attempt, return whatever we got
		if attempt >= maxAttempts {
			return resp, err
		}

		// Check if error or status is retryable
		shouldRetry := false
		var reason string
		var retryAfterDuration time.Duration

		if err != nil {
			// Don't retry if the context itself was canceled
			if req.Context().Err() != nil {
				return nil, req.Context().Err()
			}
			// A definitive invalid_grant from the token endpoint can never
			// succeed on retry (WP1 error classes). Every other transport
			// error keeps the pre-WP1 retry policy (WP6 owns that policy).
			if Classify(err).Class == ClassAuthInvalid {
				return resp, err
			}
			shouldRetry = true
			reason = fmt.Sprintf("Ağ/Bağlantı Hatası: %v", err)
		} else if resp != nil {
			switch {
			case resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests:
				// 403/429: decide by the Google error class (WP1). Only
				// RateLimited/Transient are retried; StorageFull, DailyLimit,
				// PermissionDenied and unknown 403 reasons return at once.
				bodyBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
				_ = resp.Body.Close()
				resp.Body = io.NopCloser(bytes.NewReader(bodyBytes))
				var info ErrorInfo
				if readErr == nil {
					info = ClassifyResponse(resp.StatusCode, bodyBytes)
				} else {
					info = ClassifyResponse(resp.StatusCode, nil)
				}
				if info.Class == ClassRateLimited || info.Class == ClassTransient {
					shouldRetry = true
					reason = fmt.Sprintf("HTTP %d (Google İstek Hız Sınırı: %s)", resp.StatusCode, reasonOr(info.Reason, http.StatusText(resp.StatusCode)))
					retryAfterDuration = ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
				}
			case isRetryableStatus(resp.StatusCode):
				shouldRetry = true
				reason = fmt.Sprintf("HTTP %d (%s)", resp.StatusCode, http.StatusText(resp.StatusCode))
				// Retry-After (delta-seconds or HTTP-date) if returned by Google API
				retryAfterDuration = ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
			}
		}

		if !shouldRetry {
			return resp, err
		}

		// Drain and close previous response body to avoid connection leaks
		if resp != nil && resp.Body != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
		}

		// Calculate backoff duration with jitter
		var delay time.Duration
		if retryAfterDuration > 0 {
			delay = retryAfterDuration
		} else {
			baseDelay := float64(t.InitialInterval) * math.Pow(t.Multiplier, float64(attempt-1))
			if baseDelay > float64(t.MaxInterval) {
				baseDelay = float64(t.MaxInterval)
			}
			// Add ±JitterFraction random fluctuation
			jitter := (rand.Float64()*2 - 1) * t.JitterFraction * baseDelay
			delay = time.Duration(baseDelay + jitter)
			if delay < 100*time.Millisecond {
				delay = 100 * time.Millisecond
			}
		}

		t.log("WARNING", fmt.Sprintf("⚠️ Google API Geçici Hata [%s] (İstek: %s %s). %v sonra yeniden denenecek (Deneme: %d/%d)...",
			reason, req.Method, req.URL.Path, delay.Round(time.Millisecond), attempt, t.MaxRetries))

		// Wait with context cancellation support
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-req.Context().Done():
			timer.Stop()
			return nil, req.Context().Err()
		}
	}

	return nil, fmt.Errorf("maksimum yeniden deneme sayısı (%d) aşıldı", t.MaxRetries)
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
			logger("WARNING", fmt.Sprintf("⚠️ İşlem hatası: %v. %v sonra yeniden denenecek (%d/%d)...",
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
