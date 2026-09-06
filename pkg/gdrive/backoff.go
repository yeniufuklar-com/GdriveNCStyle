package gdrive

import (
	"context"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// BackoffTransport wraps an http.RoundTripper and adds exponential backoff with full jitter
// on HTTP 429 (Too Many Requests), HTTP 5xx errors, and transient network errors.
type BackoffTransport struct {
	Base            http.RoundTripper
	MaxRetries      int
	InitialInterval time.Duration
	MaxInterval     time.Duration
	Multiplier      float64
	JitterFraction  float64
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
		Logger:          logger,
	}
}

func (t *BackoffTransport) log(level string, msg string) {
	if t.Logger != nil {
		t.Logger(level, msg)
	}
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

// RoundTrip executes a single HTTP transaction, retrying upon transient errors or 429/5xx status codes.
func (t *BackoffTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	maxAttempts := t.MaxRetries + 1
	if maxAttempts < 1 {
		maxAttempts = 1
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
			shouldRetry = true
			reason = fmt.Sprintf("Ağ/Bağlantı Hatası: %v", err)
		} else if resp != nil {
			if isRetryableStatus(resp.StatusCode) {
				shouldRetry = true
				reason = fmt.Sprintf("HTTP %d (%s)", resp.StatusCode, http.StatusText(resp.StatusCode))

				// Check Retry-After header if returned by Google API
				if ra := resp.Header.Get("Retry-After"); ra != "" {
					if seconds, parseErr := strconv.Atoi(strings.TrimSpace(ra)); parseErr == nil && seconds > 0 {
						retryAfterDuration = time.Duration(seconds) * time.Second
					}
				}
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
