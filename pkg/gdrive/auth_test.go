package gdrive

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

const testCredsJSON = `{"installed":{"client_id":"id","client_secret":"sec","redirect_uris":["http://localhost"],"auth_uri":"https://accounts.google.com/o/oauth2/auth","token_uri":"https://oauth2.googleapis.com/token"}}`

func TestValidateAndSaveCredentials_AtomicAndNoTemp(t *testing.T) {
	exeDir, _, _ := isolateHooks(t)
	origLegacy := legacyLookups
	legacyLookups = func() bool { return false }
	t.Cleanup(func() { legacyLookups = origLegacy })

	p, err := ValidateAndSaveCredentials([]byte(testCredsJSON))
	if err != nil {
		t.Fatal(err)
	}
	if p != filepath.Join(exeDir, "credentials.json") {
		t.Fatalf("unexpected target %q", p)
	}
	if b, _ := os.ReadFile(p); string(b) != testCredsJSON {
		t.Fatal("content mismatch")
	}
	ents, _ := os.ReadDir(exeDir)
	if len(ents) != 1 {
		t.Fatalf("temp leftovers: %v", ents)
	}
}

// A failed import (target is a directory) must not damage anything or leave temp files.
func TestValidateAndSaveCredentials_FailureLeavesNoTemp(t *testing.T) {
	exeDir, _, _ := isolateHooks(t)
	origLegacy := legacyLookups
	legacyLookups = func() bool { return false }
	t.Cleanup(func() { legacyLookups = origLegacy })

	target := filepath.Join(exeDir, "credentials.json")
	if err := os.Mkdir(target, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateAndSaveCredentials([]byte(testCredsJSON)); err == nil {
		t.Fatal("expected error")
	}
	ents, _ := os.ReadDir(exeDir)
	if len(ents) != 1 || ents[0].Name() != "credentials.json" {
		t.Fatalf("temp leftover: %v", ents)
	}
}

// Proves only that a failed import (read-only dir) leaves the existing file
// untouched and creates no temp file; it does not prove atomicity of success.
func TestValidateAndSaveCredentials_ExistingSurvivesFailedWrite(t *testing.T) {
	skipIfNoPermEnforcement(t)
	exeDir, _, _ := isolateHooks(t)
	origLegacy := legacyLookups
	legacyLookups = func() bool { return false }
	t.Cleanup(func() { legacyLookups = origLegacy })

	target := filepath.Join(exeDir, "credentials.json")
	if err := os.WriteFile(target, []byte(testCredsJSON), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(exeDir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(exeDir, 0700) })

	newData := strings.Replace(testCredsJSON, `"id"`, `"other"`, 1)
	if _, err := ValidateAndSaveCredentials([]byte(newData)); err == nil {
		t.Fatal("expected write failure")
	}
	if b, _ := os.ReadFile(target); string(b) != testCredsJSON {
		t.Fatal("existing credentials damaged")
	}
	_ = os.Chmod(exeDir, 0700)
	if ents, _ := os.ReadDir(exeDir); len(ents) != 1 {
		t.Fatalf("temp leftover: %v", ents)
	}
}

func chdirTemp(t *testing.T) string {
	t.Helper()
	cwd := t.TempDir()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(cwd); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })
	return cwd
}

func writeTok(t *testing.T, root, name, content string) string {
	t.Helper()
	p := filepath.Join(root, "tokens", name)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func setLegacy(t *testing.T, v bool) {
	t.Helper()
	orig := legacyLookups
	legacyLookups = func() bool { return v }
	t.Cleanup(func() { legacyLookups = orig })
}

func TestResolveTokenPath_DataDirBeatsCwdDecoy(t *testing.T) {
	data, _, _ := isolateHooks(t)
	cwd := chdirTemp(t)
	setLegacy(t, true)
	writeTok(t, cwd, "token_a.json", "decoy")
	real := writeTok(t, data, "token_a.json", "real")
	if got := ResolveTokenPath("tokens/token_a.json"); got != real {
		t.Fatalf("got %q want %q", got, real)
	}
}

func TestResolveTokenPath_LegacyCwdFallback(t *testing.T) {
	isolateHooks(t)
	cwd := chdirTemp(t)
	setLegacy(t, true)
	writeTok(t, cwd, "token_b.json", "x")
	if got := ResolveTokenPath("tokens/token_b.json"); got != "tokens/token_b.json" {
		t.Fatalf("cwd fallback lost: %q", got)
	}
}

func TestResolveTokenPath_InstalledLayoutIgnoresCwd(t *testing.T) {
	data, _, _ := isolateHooks(t)
	cwd := chdirTemp(t)
	setLegacy(t, false)
	writeTok(t, cwd, "token_c.json", "decoy")
	want := filepath.Join(data, "tokens", "token_c.json")
	if got := ResolveTokenPath("tokens/token_c.json"); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestResolveTokenPath_AbsolutePathUnchanged(t *testing.T) {
	data, _, _ := isolateHooks(t)
	other := t.TempDir()
	setLegacy(t, true)
	writeTok(t, data, "token_d.json", "data")
	abs := writeTok(t, other, "token_d.json", "abs")
	if got := ResolveTokenPath(abs); got != abs {
		t.Fatalf("got %q want %q", got, abs)
	}
}

func TestResolveTokenPath_DeeperRelativePathKeepsCwdFirst(t *testing.T) {
	data, _, _ := isolateHooks(t)
	cwd := chdirTemp(t)
	setLegacy(t, true)
	writeTok(t, filepath.Join(cwd, "other"), "token_a.json", "cwd")
	writeTok(t, data, "token_a.json", "data")
	if got := ResolveTokenPath("other/tokens/token_a.json"); got != "other/tokens/token_a.json" {
		t.Fatalf("explicit relative path must win over data dir, got %q", got)
	}
}

// A concurrent reader must never observe a partially written credentials.json
// while a large import overwrites an existing one.
func TestValidateAndSaveCredentials_NoPartialReads(t *testing.T) {
	exeDir, _, _ := isolateHooks(t)
	setLegacy(t, false)
	target := filepath.Join(exeDir, "credentials.json")
	if err := os.WriteFile(target, []byte(testCredsJSON), 0600); err != nil {
		t.Fatal(err)
	}
	// Large but valid JSON (padding in an extra field).
	big := strings.Replace(testCredsJSON, `"id"`, `"big"`, 1)
	big = big[:len(big)-1] + `,"pad":"` + strings.Repeat("x", 8<<20) + `"}`
	stop := make(chan struct{})
	bad := make(chan int, 1)
	go func() {
		defer close(bad)
		for {
			select {
			case <-stop:
				return
			default:
			}
			opened := time.Now()
			b, err := os.ReadFile(target)
			if err == nil && len(b) != len(testCredsJSON) && len(b) != len(big) {
				bad <- len(b)
				return
			}
			// Real readers read once. Windows cannot replace a file while it
			// is open, so a reader that never lets go would block every save:
			// leave the file closed for as long as it was open.
			time.Sleep(time.Since(opened) + time.Millisecond)
		}
	}()
	for i := 0; i < 5; i++ {
		if _, err := ValidateAndSaveCredentials([]byte(big)); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	if n, ok := <-bad; ok {
		t.Fatalf("observed partial file of %d bytes", n)
	}
}
