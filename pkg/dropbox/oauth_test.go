package dropbox

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestDropboxOAuthCallbackHandler(t *testing.T) {
	codeChan := make(chan string, 1)
	errChan := make(chan error, 1)
	handler := newDropboxOAuthCallbackHandler("expected-state", codeChan, errChan)

	req := httptest.NewRequest(http.MethodGet, oauthCallbackPath+"?state=expected-state&code=abc123", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid callback status = %d, want 200", rec.Code)
	}
	select {
	case code := <-codeChan:
		if code != "abc123" {
			t.Fatalf("callback code = %q, want abc123", code)
		}
	default:
		t.Fatal("valid callback did not deliver the code")
	}

	badReq := httptest.NewRequest(http.MethodGet, oauthCallbackPath+"?state=wrong&code=abc123", nil)
	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("bad state status = %d, want 400", badRec.Code)
	}

	errReq := httptest.NewRequest(http.MethodGet, oauthCallbackPath+"?state=expected-state&error=access_denied", nil)
	errRec := httptest.NewRecorder()
	handler.ServeHTTP(errRec, errReq)
	select {
	case got := <-errChan:
		if got == nil || !strings.Contains(got.Error(), "access_denied") {
			t.Fatalf("error callback = %v", got)
		}
	default:
		t.Fatal("error callback did not deliver an error")
	}
}

func TestSaveAndLoadToken(t *testing.T) {
	path := t.TempDir() + "/token.json"
	tok := &oauth2.Token{
		AccessToken:  "access",
		RefreshToken: "refresh",
		TokenType:    "bearer",
		Expiry:       time.Now().Add(time.Hour).Truncate(time.Second),
	}
	if err := SaveToken(path, tok); err != nil {
		t.Fatalf("SaveToken: %v", err)
	}
	got, err := LoadToken(path)
	if err != nil {
		t.Fatalf("LoadToken: %v", err)
	}
	if got.AccessToken != tok.AccessToken || got.RefreshToken != tok.RefreshToken {
		t.Fatalf("token round-trip mismatch: %+v", got)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat token: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("token permissions = %o, want 600", info.Mode().Perm())
		}
	}
}

type changingTokenSource struct {
	mu    sync.Mutex
	token *oauth2.Token
}

func (s *changingTokenSource) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token, nil
}

func TestSavingTokenSourcePersistsChangedToken(t *testing.T) {
	path := t.TempDir() + "/saving-token.json"
	initial := &oauth2.Token{AccessToken: "old", RefreshToken: "refresh", Expiry: time.Now().Add(time.Hour)}
	if err := SaveToken(path, initial); err != nil {
		t.Fatalf("SaveToken: %v", err)
	}
	inner := &changingTokenSource{token: initial}
	source := &savingTokenSource{
		inner:     inner,
		tokenFile: path,
		last:      cloneOAuthToken(initial),
	}
	if _, err := source.Token(); err != nil {
		t.Fatalf("token source: %v", err)
	}
	updated := &oauth2.Token{AccessToken: "new", RefreshToken: "refresh", Expiry: time.Now().Add(2 * time.Hour)}
	inner.mu.Lock()
	inner.token = updated
	inner.mu.Unlock()
	if _, err := source.Token(); err != nil {
		t.Fatalf("token source refresh: %v", err)
	}
	persisted, err := LoadToken(path)
	if err != nil {
		t.Fatalf("LoadToken: %v", err)
	}
	if persisted.AccessToken != "new" {
		t.Fatalf("persisted token = %q, want new", persisted.AccessToken)
	}
}

func TestOAuthConfigAndPKCEURL(t *testing.T) {
	oldFull := FullDropboxAppKey
	t.Cleanup(func() { FullDropboxAppKey = oldFull })
	FullDropboxAppKey = "client-id"

	cfg, err := oauthConfig(AccessModeFull)
	if err != nil {
		t.Fatalf("oauthConfig: %v", err)
	}
	if cfg.ClientID != "client-id" || cfg.RedirectURL != OAuthRedirectURL {
		t.Fatalf("unexpected oauth config: %+v", cfg)
	}
	if cfg.Endpoint.AuthURL == "" || cfg.Endpoint.TokenURL == "" {
		t.Fatal("oauth endpoints are empty")
	}
	verifier := oauth2.GenerateVerifier()
	authURL := cfg.AuthCodeURL(
		"state",
		oauth2.SetAuthURLParam("token_access_type", "offline"),
		oauth2.S256ChallengeOption(verifier),
	)
	if !strings.Contains(authURL, "code_challenge_method=S256") {
		t.Fatalf("auth URL does not request PKCE: %s", authURL)
	}
	if !strings.Contains(authURL, "token_access_type=offline") {
		t.Fatalf("auth URL does not request offline access: %s", authURL)
	}
	if !strings.Contains(authURL, "client_id=client-id") {
		t.Fatalf("auth URL does not contain client_id: %s", authURL)
	}
}

func TestMapTokenErrorInvalidGrant(t *testing.T) {
	raw := []byte(`{"error":"invalid_grant","error_description":"refresh token revoked"}`)
	err := mapTokenError(&oauth2.RetrieveError{ErrorCode: "invalid_grant", Body: raw})
	if !errors.Is(err, ErrAuth) {
		t.Fatalf("mapTokenError = %v, want ErrAuth", err)
	}
	if _, marshalErr := json.Marshal(err.Error()); marshalErr != nil {
		t.Fatalf("error message should be JSON-marshalable: %v", marshalErr)
	}
}
