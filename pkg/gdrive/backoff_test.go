package gdrive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBackoffTransport_SuccessOnFirstTry(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("success"))
	}))
	defer ts.Close()

	transport := NewBackoffTransport(http.DefaultTransport, nil)
	client := &http.Client{Transport: transport}

	resp, err := client.Get(ts.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK, got %d", resp.StatusCode)
	}
}

func TestBackoffTransport_RetryOn429ThenSuccess(t *testing.T) {
	var attempts atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := attempts.Add(1)
		if count < 3 {
			w.WriteHeader(http.StatusTooManyRequests) // 429
			_, _ = w.Write([]byte("Rate limit exceeded"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("all good now"))
	}))
	defer ts.Close()

	transport := NewBackoffTransport(http.DefaultTransport, nil)
	transport.InitialInterval = 20 * time.Millisecond // fast test
	client := &http.Client{Transport: transport}

	resp, err := client.Get(ts.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK after retries, got %d", resp.StatusCode)
	}
	if string(body) != "all good now" {
		t.Errorf("unexpected body: %s", string(body))
	}
	if attempts.Load() != 3 {
		t.Errorf("expected 3 attempts, got %d", attempts.Load())
	}
}

func TestBackoffTransport_RetryOn503WithRetryAfter(t *testing.T) {
	var attempts atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := attempts.Add(1)
		if count == 1 {
			w.Header().Set("Retry-After", "1") // 1 second
			w.WriteHeader(http.StatusServiceUnavailable) // 503
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	transport := NewBackoffTransport(http.DefaultTransport, nil)
	transport.InitialInterval = 10 * time.Millisecond
	client := &http.Client{Transport: transport}

	start := time.Now()
	resp, err := client.Get(ts.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	elapsed := time.Since(start)
	if elapsed < 900*time.Millisecond {
		t.Errorf("expected to respect Retry-After header >= 900ms, got %v", elapsed)
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK, got %d", resp.StatusCode)
	}
}

func TestBackoffTransport_NonRetryableStatus(t *testing.T) {
	var attempts atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusNotFound) // 404
	}))
	defer ts.Close()

	transport := NewBackoffTransport(http.DefaultTransport, nil)
	client := &http.Client{Transport: transport}

	resp, err := client.Get(ts.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("expected 404, got %d", resp.StatusCode)
	}
	if attempts.Load() != 1 {
		t.Errorf("expected only 1 attempt for 404, got %d", attempts.Load())
	}
}

func TestBackoffTransport_ContextCancellation(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer ts.Close()

	transport := NewBackoffTransport(http.DefaultTransport, nil)
	transport.InitialInterval = 5 * time.Second // long interval
	client := &http.Client{Transport: transport}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL, nil)
	_, err := client.Do(req)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("expected DeadlineExceeded error, got: %v", err)
	}
}

func TestBackoffTransport_WithRequestBodyRewind(t *testing.T) {
	var attempts atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		count := attempts.Add(1)
		if string(body) != "test body payload" {
			t.Errorf("attempt %d received corrupted body: %s", count, string(body))
		}
		if count < 2 {
			w.WriteHeader(http.StatusBadGateway) // 502
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	transport := NewBackoffTransport(http.DefaultTransport, nil)
	transport.InitialInterval = 20 * time.Millisecond
	client := &http.Client{Transport: transport}

	req, _ := http.NewRequest(http.MethodPost, ts.URL, strings.NewReader("test body payload"))
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK after body rewind, got %d", resp.StatusCode)
	}
}

func TestRetryWithBackoff_Helper(t *testing.T) {
	var count int
	err := RetryWithBackoff(context.Background(), 3, 10*time.Millisecond, nil, func() error {
		count++
		if count < 3 {
			return fmt.Errorf("temporary error %d", count)
		}
		return nil
	})

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 3 {
		t.Errorf("expected 3 tries, got %d", count)
	}
}
