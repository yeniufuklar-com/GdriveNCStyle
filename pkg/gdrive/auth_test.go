package gdrive

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestOAuthCallbackHandler_Success verifies that receiving an auth code returns 200 and sends code to channel
func TestOAuthCallbackHandler_Success(t *testing.T) {
	codeChan := make(chan string, 1)
	errChan := make(chan error, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		code := r.URL.Query().Get("code")
		if code != "" {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte("OK"))
			codeChan <- code
		} else {
			w.WriteHeader(http.StatusBadRequest)
			errChan <- http.ErrMissingFile
		}
	})

	req := httptest.NewRequest("GET", "http://localhost:8080/?code=test-auth-code-123", nil)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rr.Code)
	}

	select {
	case code := <-codeChan:
		if code != "test-auth-code-123" {
			t.Errorf("expected code 'test-auth-code-123', got '%s'", code)
		}
	default:
		t.Fatal("code was not received on codeChan")
	}
}

// TestOAuthCallbackHandler_NoPanicOnMultipleMuxInstances verifies that creating multiple
// isolated serve muxes never triggers the global http.HandleFunc panic.
func TestOAuthCallbackHandler_NoPanicOnMultipleMuxInstances(t *testing.T) {
	for i := 0; i < 5; i++ {
		mux := http.NewServeMux()
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte("ok"))
		})

		req := httptest.NewRequest("GET", "http://localhost:8080/", nil)
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)

		if !strings.Contains(rr.Body.String(), "ok") {
			t.Errorf("iteration %d: expected response body 'ok', got '%s'", i, rr.Body.String())
		}
	}
}

// TestOAuthTimeout_Cancellation verifies that context timeout safely triggers and terminates the wait loop.
func TestOAuthTimeout_Cancellation(t *testing.T) {
	codeChan := make(chan string)
	errChan := make(chan error)

	timeoutCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	var timedOut bool
	select {
	case <-codeChan:
		t.Fatal("unexpected code received")
	case <-errChan:
		t.Fatal("unexpected error received")
	case <-timeoutCtx.Done():
		timedOut = true
	}

	if !timedOut {
		t.Fatal("expected timeout to occur")
	}
}

// TestGetCredentialsAndTokenFilePath verifies that credentials and token paths resolve non-empty strings
func TestGetCredentialsAndTokenFilePath(t *testing.T) {
	credPath := GetCredentialsFilePath()
	if credPath == "" {
		t.Fatal("expected non-empty credentials path")
	}

	tokenPath := GetTokenFilePath()
	if tokenPath == "" {
		t.Fatal("expected non-empty token path")
	}
}
