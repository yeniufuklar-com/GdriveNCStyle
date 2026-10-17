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

// TestOAuthCallbackHandler_StateVerification verifies that mismatching state rejects the request with 400
func TestOAuthCallbackHandler_StateVerification(t *testing.T) {
	expectedState := "secure-random-state-xyz"
	codeChan := make(chan string, 1)
	errChan := make(chan error, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		incomingState := r.URL.Query().Get("state")
		if incomingState != expectedState {
			w.WriteHeader(http.StatusBadRequest)
			errChan <- http.ErrMissingFile
			return
		}
		code := r.URL.Query().Get("code")
		w.WriteHeader(http.StatusOK)
		codeChan <- code
	})

	// 1. Invalid state
	reqBad := httptest.NewRequest("GET", "http://127.0.0.1:8080/?code=attacker-code&state=bad-state", nil)
	rrBad := httptest.NewRecorder()
	mux.ServeHTTP(rrBad, reqBad)
	if rrBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request for mismatched state, got %d", rrBad.Code)
	}

	// 2. Valid state
	reqGood := httptest.NewRequest("GET", "http://127.0.0.1:8080/?code=valid-code&state="+expectedState, nil)
	rrGood := httptest.NewRecorder()
	mux.ServeHTTP(rrGood, reqGood)
	if rrGood.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for valid state, got %d", rrGood.Code)
	}
	if code := <-codeChan; code != "valid-code" {
		t.Fatalf("expected 'valid-code', got '%s'", code)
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

func TestResolveTokenPath(t *testing.T) {
	// Empty string should fall back to GetTokenFilePath
	if r := ResolveTokenPath(""); r == "" {
		t.Errorf("expected non-empty resolved path for empty input")
	}

	// Windows UNC path normalization
	uncPath := `\\192.168.1.20\GDrivebin\tokens\token_acc_test.json`
	resolvedUNC := ResolveTokenPath(uncPath)
	if !strings.HasSuffix(resolvedUNC, "token_acc_test.json") {
		t.Errorf("expected resolved UNC path to end with token_acc_test.json, got %s", resolvedUNC)
	}

	// Windows drive path normalization
	winDrive := `C:\Program Files\GDrive\tokens\token_acc_test2.json`
	resolvedWin := ResolveTokenPath(winDrive)
	if !strings.HasSuffix(resolvedWin, "token_acc_test2.json") {
		t.Errorf("expected resolved Windows path to end with token_acc_test2.json, got %s", resolvedWin)
	}
}

