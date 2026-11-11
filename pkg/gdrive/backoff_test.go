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

	// WP6: an ID-less POST is no longer re-sent after a 5xx (see
	// idempotent_wp6_test.go); the body rewind is exercised with a POST that
	// carries a pre-generated ID, which is retried as before.
	req, _ := http.NewRequestWithContext(WithPresetFileID(context.Background(), "preset-id"), http.MethodPost, ts.URL, strings.NewReader("test body payload"))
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

func TestBackoffTransport_MediaStreamPaceExemption(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer ts.Close()

	transport := NewBackoffTransport(http.DefaultTransport, nil)
	transport.MinInterval = 200 * time.Millisecond // 200ms pace barrier

	client := &http.Client{Transport: transport}

	// 1. Regular metadata request: should trigger pace
	req1, _ := http.NewRequest(http.MethodGet, ts.URL+"/drive/v3/files", nil)
	_, err := client.Do(req1)
	if err != nil {
		t.Fatalf("first metadata request failed: %v", err)
	}

	startPaced := time.Now()
	req2, _ := http.NewRequest(http.MethodGet, ts.URL+"/drive/v3/files", nil)
	_, err = client.Do(req2)
	if err != nil {
		t.Fatalf("second metadata request failed: %v", err)
	}
	pacedDuration := time.Since(startPaced)
	if pacedDuration < 150*time.Millisecond {
		t.Errorf("expected non-media request to be paced >= 150ms, got %v", pacedDuration)
	}

	// 2. Media upload stream: should be EXEMPT from pace barrier
	reqUpload1, _ := http.NewRequest(http.MethodPost, ts.URL+"/upload/drive/v3/files?uploadType=resumable", nil)
	_, err = client.Do(reqUpload1)
	if err != nil {
		t.Fatalf("upload request 1 failed: %v", err)
	}

	startUpload := time.Now()
	reqUpload2, _ := http.NewRequest(http.MethodPut, ts.URL+"/upload/drive/v3/files?uploadType=resumable", nil)
	_, err = client.Do(reqUpload2)
	if err != nil {
		t.Fatalf("upload request 2 failed: %v", err)
	}
	uploadDuration := time.Since(startUpload)
	if uploadDuration > 100*time.Millisecond {
		t.Errorf("expected upload media request to bypass pace barrier (<100ms), got %v", uploadDuration)
	}

	// 3. Media download stream (?alt=media): should be EXEMPT from pace barrier
	reqDown1, _ := http.NewRequest(http.MethodGet, ts.URL+"/drive/v3/files/xyz?alt=media", nil)
	_, err = client.Do(reqDown1)
	if err != nil {
		t.Fatalf("download media request 1 failed: %v", err)
	}

	startDownload := time.Now()
	reqDown2, _ := http.NewRequest(http.MethodGet, ts.URL+"/drive/v3/files/xyz?alt=media", nil)
	_, err = client.Do(reqDown2)
	if err != nil {
		t.Fatalf("download media request 2 failed: %v", err)
	}
	downloadDuration := time.Since(startDownload)
	if downloadDuration > 100*time.Millisecond {
		t.Errorf("expected download media request to bypass pace barrier (<100ms), got %v", downloadDuration)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestBackoffTransport_NilURLSafe(t *testing.T) {
	mockBase := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK}, nil
	})
	transport := NewBackoffTransport(mockBase, nil)
	// Request with nil URL should not panic
	req := &http.Request{}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("unexpected error with nil URL: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}
}


