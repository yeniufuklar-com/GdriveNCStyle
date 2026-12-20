package gdrive

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestExportOAuthCredentialsForRelay_FreshToken(t *testing.T) {
	tmp := t.TempDir()
	origDataDir := dataDir
	origLegacy := legacyLookups
	dataDir = func() string { return tmp }
	legacyLookups = func() bool { return false }
	defer func() {
		dataDir = origDataDir
		legacyLookups = origLegacy
	}()

	credJSON := `{
		"installed": {
			"client_id": "test-client-id.apps.googleusercontent.com",
			"client_secret": "test-client-secret",
			"auth_uri": "https://accounts.google.com/o/oauth2/auth",
			"token_uri": "https://oauth2.googleapis.com/token",
			"redirect_uris": ["http://localhost"]
		}
	}`
	if err := os.WriteFile(filepath.Join(tmp, "credentials.json"), []byte(credJSON), 0600); err != nil {
		t.Fatal(err)
	}

	tokensDir := filepath.Join(tmp, "tokens")
	if err := os.MkdirAll(tokensDir, 0700); err != nil {
		t.Fatal(err)
	}
	tokPath := filepath.Join(tokensDir, "token_acc_1.json")
	tok := &oauth2.Token{
		AccessToken:  "valid-access",
		TokenType:    "Bearer",
		RefreshToken: "valid-refresh",
		Expiry:       time.Now().Add(45 * time.Minute),
	}
	if err := saveToken(tokPath, tok); err != nil {
		t.Fatal(err)
	}

	mgr := &AccountManager{
		profiles: []GDriveAccountProfile{
			{
				ID:        "acc_1",
				Email:     "test@example.com",
				IsDefault: true,
				TokenPath: "tokens/token_acc_1.json",
			},
		},
	}

	creds, err := mgr.ExportOAuthCredentialsForRelay(context.Background(), "default")
	if err != nil {
		t.Fatalf("ExportOAuthCredentialsForRelay failed: %v", err)
	}
	if creds.ClientID != "test-client-id.apps.googleusercontent.com" {
		t.Errorf("ClientID = %q", creds.ClientID)
	}
	if creds.ClientSecret != "test-client-secret" {
		t.Errorf("ClientSecret = %q", creds.ClientSecret)
	}
	if creds.Token == nil || creds.Token.AccessToken != "valid-access" || creds.Token.RefreshToken != "valid-refresh" {
		t.Errorf("unexpected token: %+v", creds.Token)
	}
}

func TestExportOAuthCredentialsForRelay_RefreshesExpiringToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "refreshed-access",
			"token_type":   "Bearer",
			"expires_in":   3600,
		})
	}))
	defer srv.Close()

	tmp := t.TempDir()
	origDataDir := dataDir
	origLegacy := legacyLookups
	dataDir = func() string { return tmp }
	legacyLookups = func() bool { return false }
	defer func() {
		dataDir = origDataDir
		legacyLookups = origLegacy
	}()

	credJSON := `{
		"installed": {
			"client_id": "cid",
			"client_secret": "csec",
			"auth_uri": "https://accounts.google.com/o/oauth2/auth",
			"token_uri": "` + srv.URL + `",
			"redirect_uris": ["http://localhost"]
		}
	}`
	if err := os.WriteFile(filepath.Join(tmp, "credentials.json"), []byte(credJSON), 0600); err != nil {
		t.Fatal(err)
	}

	tokensDir := filepath.Join(tmp, "tokens")
	if err := os.MkdirAll(tokensDir, 0700); err != nil {
		t.Fatal(err)
	}
	tokPath := filepath.Join(tokensDir, "token_acc_2.json")
	tok := &oauth2.Token{
		AccessToken:  "old-access",
		TokenType:    "Bearer",
		RefreshToken: "keep-refresh",
		Expiry:       time.Now().Add(1 * time.Minute),
	}
	if err := saveToken(tokPath, tok); err != nil {
		t.Fatal(err)
	}

	mgr := &AccountManager{
		profiles: []GDriveAccountProfile{
			{
				ID:        "acc_2",
				Email:     "expiring@example.com",
				TokenPath: "tokens/token_acc_2.json",
			},
		},
	}

	creds, err := mgr.ExportOAuthCredentialsForRelay(context.Background(), "acc_2")
	if err != nil {
		t.Fatalf("ExportOAuthCredentialsForRelay failed: %v", err)
	}
	if creds.Token == nil || creds.Token.AccessToken != "refreshed-access" {
		t.Fatalf("expected refreshed-access, got %+v", creds.Token)
	}

	persisted, err := tokenFromFile(tokPath)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.AccessToken != "refreshed-access" {
		t.Errorf("persisted token = %q, want refreshed-access", persisted.AccessToken)
	}
}
