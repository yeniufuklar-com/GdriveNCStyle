package dropbox

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

type fakeDropboxAccountAPI struct {
	mu    sync.Mutex
	email string
	used  int64
	total int64
	fail  bool
}

func (f *fakeDropboxAccountAPI) setUsage(used, total int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.used, f.total = used, total
}

func (f *fakeDropboxAccountAPI) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	email, used, total, fail := f.email, f.used, f.total, f.fail
	f.mu.Unlock()
	if fail {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error_summary":"invalid_access_token/"}`))
		return
	}
	switch r.URL.Path {
	case "/2/users/get_current_account":
		_, _ = w.Write([]byte(fmt.Sprintf(
			`{"account_id":"dbid:1","email":%q,"name":{"display_name":"Test User"},"account_type":{".tag":"individual"},"profile_photo_url":"https://example.com/avatar.png"}`,
			email,
		)))
	case "/2/users/get_space_usage":
		_, _ = w.Write([]byte(fmt.Sprintf(
			`{"used":%d,"allocation":{".tag":"individual","allocated":%d}}`, used, total,
		)))
	default:
		http.NotFound(w, r)
	}
}

func setupDropboxAccountManagerTest(t *testing.T) (string, *AccountManager) {
	t.Helper()
	oldDir := dataDir
	oldFull := FullDropboxAppKey
	oldAppFolder := AppFolderDropboxAppKey
	tmp := t.TempDir()
	dataDir = func() string { return tmp }
	FullDropboxAppKey = "full-key"
	AppFolderDropboxAppKey = "app-folder-key"
	t.Cleanup(func() {
		dataDir = oldDir
		FullDropboxAppKey = oldFull
		AppFolderDropboxAppKey = oldAppFolder
	})
	return tmp, NewAccountManager(nil)
}

func countDropboxTokenFiles(t *testing.T, dir string) int {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "tokens", "token_dropbox_*.json"))
	if err != nil {
		t.Fatalf("glob token files: %v", err)
	}
	return len(matches)
}

func TestAccountManagerAddDedupeModeAndRemove(t *testing.T) {
	tmp, m := setupDropboxAccountManagerTest(t)
	api := &fakeDropboxAccountAPI{email: "user@example.com", used: 1000, total: 5000}
	srv := httptest.NewServer(http.HandlerFunc(api.handler))
	t.Cleanup(srv.Close)

	var authCount atomic.Int32
	m.authorize = func(ctx context.Context, mode AccessMode, appKey string) (*oauth2.Token, error) {
		n := authCount.Add(1)
		return &oauth2.Token{
			AccessToken:  fmt.Sprintf("access-%d-%s", n, mode),
			RefreshToken: "refresh",
			TokenType:    "bearer",
			Expiry:       time.Now().Add(time.Hour),
		}, nil
	}
	m.newClient = func(ctx context.Context, appKey, tokenFile string, onRefresh func()) (*Client, error) {
		return NewClient(ClientOptions{
			HTTPClient:     srv.Client(),
			APIBaseURL:     srv.URL,
			ContentBaseURL: srv.URL,
		}), nil
	}

	ctx := context.Background()
	p1, err := m.AddNewAccount(ctx, AccessModeFull)
	if err != nil {
		t.Fatalf("AddNewAccount full: %v", err)
	}
	if !strings.HasPrefix(p1.ID, "dropbox_") || p1.AccessMode != AccessModeFull || p1.Email != "user@example.com" {
		t.Fatalf("unexpected full profile: %+v", p1)
	}
	if p1.DisplayName != "Test User" || p1.StorageUsed != 1000 || p1.StorageTotal != 5000 {
		t.Fatalf("unexpected full profile details: %+v", p1)
	}
	if got := len(m.GetAccounts()); got != 1 {
		t.Fatalf("accounts after first add = %d, want 1", got)
	}
	if got := countDropboxTokenFiles(t, tmp); got != 1 {
		t.Fatalf("token files after first add = %d, want 1", got)
	}
	tokenFile1 := filepath.Join(tmp, filepath.FromSlash(p1.TokenPath))
	tok1, err := LoadToken(tokenFile1)
	if err != nil {
		t.Fatalf("LoadToken first: %v", err)
	}
	if !strings.HasPrefix(tok1.AccessToken, "access-1-full") || tok1.RefreshToken != "refresh" {
		t.Fatalf("unexpected first token: %+v", tok1)
	}

	// Same e-mail and mode: the existing profile is updated, its old token
	// file is removed and the new token is stored.
	p2, err := m.AddNewAccount(ctx, AccessModeFull)
	if err != nil {
		t.Fatalf("AddNewAccount full re-auth: %v", err)
	}
	if p2.ID != p1.ID {
		t.Fatalf("re-auth changed profile ID: %q -> %q", p1.ID, p2.ID)
	}
	accounts := m.GetAccounts()
	if len(accounts) != 1 {
		t.Fatalf("accounts after re-auth = %d, want 1", len(accounts))
	}
	if p2.TokenPath == p1.TokenPath {
		t.Fatal("re-auth should use a new token file")
	}
	if _, err := os.Stat(tokenFile1); !os.IsNotExist(err) {
		t.Fatalf("old token file still exists: %v", err)
	}
	if got := countDropboxTokenFiles(t, tmp); got != 1 {
		t.Fatalf("token files after re-auth = %d, want 1", got)
	}
	tok2, err := LoadToken(filepath.Join(tmp, filepath.FromSlash(p2.TokenPath)))
	if err != nil {
		t.Fatalf("LoadToken re-auth: %v", err)
	}
	if !strings.HasPrefix(tok2.AccessToken, "access-2-full") {
		t.Fatalf("re-auth token = %q", tok2.AccessToken)
	}

	// Same e-mail in the other Dropbox app mode is a separate profile.
	p3, err := m.AddNewAccount(ctx, AccessModeAppFolder)
	if err != nil {
		t.Fatalf("AddNewAccount app folder: %v", err)
	}
	if p3.ID == p1.ID || p3.AccessMode != AccessModeAppFolder || p3.Email != p1.Email {
		t.Fatalf("unexpected app folder profile: %+v", p3)
	}
	if got := len(m.GetAccounts()); got != 2 {
		t.Fatalf("accounts after app folder add = %d, want 2", got)
	}
	if got := countDropboxTokenFiles(t, tmp); got != 2 {
		t.Fatalf("token files after app folder add = %d, want 2", got)
	}

	// Quota refresh is persisted.
	api.setUsage(2500, 6000)
	refreshed, err := m.RefreshQuota(ctx, p1.ID)
	if err != nil {
		t.Fatalf("RefreshQuota: %v", err)
	}
	if refreshed.StorageUsed != 2500 || refreshed.StorageTotal != 6000 {
		t.Fatalf("refreshed quota = %+v", refreshed)
	}
	reloaded, err := m.GetAccount(p1.ID)
	if err != nil {
		t.Fatalf("GetAccount: %v", err)
	}
	if reloaded.StorageUsed != 2500 || reloaded.StorageTotal != 6000 {
		t.Fatalf("persisted quota = %+v", reloaded)
	}

	// Remove one profile and only its token file.
	removeProfile, err := m.GetAccount(p1.ID)
	if err != nil {
		t.Fatalf("GetAccount before remove: %v", err)
	}
	if err := m.RemoveAccount(p1.ID); err != nil {
		t.Fatalf("RemoveAccount: %v", err)
	}
	if got := len(m.GetAccounts()); got != 1 {
		t.Fatalf("accounts after remove = %d, want 1", got)
	}
	if _, err := os.Stat(filepath.Join(tmp, filepath.FromSlash(removeProfile.TokenPath))); !os.IsNotExist(err) {
		t.Fatalf("removed token file still exists: %v", err)
	}
	if got := countDropboxTokenFiles(t, tmp); got != 1 {
		t.Fatalf("token files after remove = %d, want 1", got)
	}

	// IDs are looked up case-insensitively.
	upper := strings.ToUpper(p3.ID)
	if got, err := m.GetAccount(upper); err != nil || got.ID != p3.ID {
		t.Fatalf("case-insensitive GetAccount = %+v, %v", got, err)
	}
}

func TestAccountManagerRequiresAppKey(t *testing.T) {
	_, m := setupDropboxAccountManagerTest(t)
	oldFull := FullDropboxAppKey
	FullDropboxAppKey = ""
	t.Cleanup(func() { FullDropboxAppKey = oldFull })
	if _, err := m.AddNewAccount(context.Background(), AccessModeFull); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("AddNewAccount without key = %v, want ErrNotConfigured", err)
	}
}

func TestAccountManagerCorruptFileIsBackedUp(t *testing.T) {
	oldDir := dataDir
	tmp := t.TempDir()
	dataDir = func() string { return tmp }
	t.Cleanup(func() { dataDir = oldDir })
	path := filepath.Join(tmp, AccountsFileName)
	if err := os.WriteFile(path, []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("write corrupt accounts file: %v", err)
	}
	m := NewAccountManager(nil)
	if got := len(m.GetAccounts()); got != 0 {
		t.Fatalf("corrupt file accounts = %d, want 0", got)
	}
	backups, err := filepath.Glob(path + ".corrupt-*")
	if err != nil {
		t.Fatalf("glob backups: %v", err)
	}
	if len(backups) == 0 {
		t.Fatal("corrupt accounts file was not backed up")
	}
	backupData, err := os.ReadFile(backups[0])
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(backupData) != "{not-json" {
		t.Fatalf("backup content = %q", backupData)
	}
}
