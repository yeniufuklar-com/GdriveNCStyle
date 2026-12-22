package dropbox

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// retryPaths runs one call over each of the three request paths.
var retryPaths = map[string]func(context.Context, *Client) error{
	"json": func(ctx context.Context, c *Client) error {
		_, err := c.CurrentAccount(ctx)
		return err
	},
	"content": func(ctx context.Context, c *Client) error {
		return c.Upload(ctx, "/a.txt", bytes.NewReader([]byte("x")), 1, nil, nil)
	},
	"download": func(ctx context.Context, c *Client) error {
		body, _, err := c.Download(ctx, "/a.txt")
		if err == nil {
			_ = body.Close()
		}
		return err
	},
}

// rateLimited answers the first limit requests with 429 and Retry-After.
func rateLimited(t *testing.T, retryAfter string, limit int32, requests *atomic.Int32) *Client {
	t.Helper()
	return testDropboxClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if requests.Add(1) <= limit {
			w.Header().Set("Retry-After", retryAfter)
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error_summary":"too_many_requests/"}`)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	})
}

func TestLongRetryAfterFailsFastWithoutMarker(t *testing.T) {
	for name, call := range retryPaths {
		t.Run(name, func(t *testing.T) {
			var requests atomic.Int32
			c := rateLimited(t, "300", 1, &requests)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			err := call(ctx, c)
			var apiErr *APIError
			if !errors.As(err, &apiErr) || !errors.Is(err, ErrRateLimited) {
				t.Fatalf("error = %v, want rate limit APIError", err)
			}
			if apiErr.RetryAfter != 300*time.Second {
				t.Fatalf("RetryAfter = %v", apiErr.RetryAfter)
			}
			if !strings.Contains(err.Error(), "300 saniye") {
				t.Fatalf("message does not tell the wait: %v", err)
			}
			if n := requests.Load(); n != 1 {
				t.Fatalf("requests = %d, want 1", n)
			}
		})
	}
}

func TestShortRetryAfterStillRetries(t *testing.T) {
	for name, call := range retryPaths {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var requests atomic.Int32
			c := rateLimited(t, "1", 1, &requests)
			start := time.Now()
			if err := call(context.Background(), c); err != nil {
				t.Fatalf("call: %v", err)
			}
			if n := requests.Load(); n != 2 || time.Since(start) < time.Second {
				t.Fatalf("requests = %d after %v, want 2 after 1s", n, time.Since(start))
			}
		})
	}
}

func TestLongRetryAfterWaitsWithMarker(t *testing.T) {
	for name, call := range retryPaths {
		t.Run(name, func(t *testing.T) {
			var requests atomic.Int32
			c := rateLimited(t, "300", 1, &requests)
			ctx, cancel := context.WithCancel(WithLongRetryWait(context.Background()))
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- call(ctx, c) }()
			select {
			case err := <-done:
				t.Fatalf("returned without waiting: %v", err)
			case <-time.After(200 * time.Millisecond):
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("error = %v, want context.Canceled", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("cancel did not interrupt the wait")
			}
			if n := requests.Load(); n != 1 {
				t.Fatalf("requests = %d, want 1", n)
			}
		})
	}
}

func TestParseRetryAfterHuge(t *testing.T) {
	for _, raw := range []string{"9223372037", "9223372036854775807", "99999999999999999999999"} {
		resp := &http.Response{Header: http.Header{"Retry-After": []string{raw}}}
		if got := parseRetryAfter(resp); got < time.Duration(math.MaxInt64)-time.Second {
			t.Errorf("parseRetryAfter(%s) = %v, want clamped maximum", raw, got)
		}
	}
}
