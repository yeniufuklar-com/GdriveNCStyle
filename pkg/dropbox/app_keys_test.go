package dropbox

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

const (
	testFullKey   = "testfullkey0001"
	testFolderKey = "testfolderkey0001"
	testOtherKey  = "testotherkey0002"
)

// setupAppKeysTest points the data directory at a temp dir and clears the
// build-time keys.
func setupAppKeysTest(t *testing.T) string {
	t.Helper()
	oldDir, oldFull, oldFolder := dataDir, FullDropboxAppKey, AppFolderDropboxAppKey
	tmp := t.TempDir()
	dataDir = func() string { return tmp }
	FullDropboxAppKey, AppFolderDropboxAppKey = "", ""
	t.Cleanup(func() {
		dataDir, FullDropboxAppKey, AppFolderDropboxAppKey = oldDir, oldFull, oldFolder
	})
	return tmp
}

func wantAppKey(t *testing.T, mode AccessMode, want string) {
	t.Helper()
	got, err := AppKeyForMode(mode)
	if want == "" {
		if !errors.Is(err, ErrNotConfigured) {
			t.Fatalf("AppKeyForMode(%s) = %q, %v; want ErrNotConfigured", mode, got, err)
		}
		return
	}
	if err != nil || got != want {
		t.Fatalf("AppKeyForMode(%s) = %q, %v; want %q", mode, got, err, want)
	}
}

func TestParseAppKeysFile(t *testing.T) {
	got, err := ParseAppKeysFile([]byte(`{"version":1,"full":"  testfullkey0001 ","app_folder":"testfolderkey0001"}`))
	if err != nil || got != (AppKeys{Full: testFullKey, AppFolder: testFolderKey}) {
		t.Fatalf("ParseAppKeysFile = %+v, %v", got, err)
	}
	got, err = ParseAppKeysFile([]byte("\xef\xbb\xbf" + `{"app_folder":"testfolderkey0001"}`))
	if err != nil || got != (AppKeys{AppFolder: testFolderKey}) {
		t.Fatalf("one key with BOM = %+v, %v", got, err)
	}
	for name, data := range map[string]string{
		"not json":      "full=testfullkey0001",
		"empty":         `{"version":1}`,
		"short":         `{"full":"abc1234"}`,
		"long":          `{"full":"` + strings.Repeat("a", 65) + `"}`,
		"symbols":       `{"full":"test-full-key-0001"}`,
		"one bad field": `{"full":"testfullkey0001","app_folder":"no spaces allowed"}`,
		"newer version": `{"version":2,"full":"testfullkey0001"}`,
	} {
		got, err := ParseAppKeysFile([]byte(data))
		if !errors.Is(err, ErrInvalidAppKeys) || got != (AppKeys{}) {
			t.Errorf("%s: ParseAppKeysFile = %+v, %v; want ErrInvalidAppKeys", name, got, err)
		}
		if err != nil && strings.Contains(err.Error(), "testfullkey0001") {
			t.Errorf("%s: error shows a key value: %v", name, err)
		}
	}
}

func TestAppKeyForModePrefersUserKey(t *testing.T) {
	setupAppKeysTest(t)
	wantAppKey(t, AccessModeFull, "") // neither

	FullDropboxAppKey = "builtinfull0001"
	wantAppKey(t, AccessModeFull, "builtinfull0001") // only built-in

	if err := SetAppKeys(AppKeys{Full: testFullKey, AppFolder: testFolderKey}); err != nil {
		t.Fatalf("SetAppKeys: %v", err)
	}
	wantAppKey(t, AccessModeFull, testFullKey)        // both: the user's wins
	wantAppKey(t, AccessModeAppFolder, testFolderKey) // only the user's
}

func TestAppKeysFileFormatAndRemoval(t *testing.T) {
	tmp := setupAppKeysTest(t)
	path := filepath.Join(tmp, AppKeysFileName)
	if err := SetAppKeys(AppKeys{Full: " " + testFullKey + " ", AppFolder: testFolderKey}); err != nil {
		t.Fatalf("SetAppKeys: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("key file mode = %v, %v; want 0600", info, err)
		}
	}
	if err := SetAppKeys(AppKeys{Full: testFullKey}); err != nil {
		t.Fatalf("SetAppKeys one mode: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read key file: %v", err)
	}
	if !strings.Contains(string(data), `"version": 1`) || strings.Contains(string(data), "app_folder") {
		t.Fatalf("key file = %s", data)
	}
	wantAppKey(t, AccessModeAppFolder, "")

	// Invalid or all-empty input changes nothing.
	for _, in := range []AppKeys{{}, {Full: "bad key"}, {Full: testOtherKey, AppFolder: "x"}} {
		if err := SetAppKeys(in); !errors.Is(err, ErrInvalidAppKeys) {
			t.Fatalf("SetAppKeys(%+v) = %v, want ErrInvalidAppKeys", in, err)
		}
		if err := MergeAppKeys(in); !errors.Is(err, ErrInvalidAppKeys) {
			t.Fatalf("MergeAppKeys(%+v) = %v, want ErrInvalidAppKeys", in, err)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(data) {
		t.Fatalf("key file changed by rejected input: %s, %v", after, err)
	}
}

// Review Focus 3: a file with one mode's key keeps the other mode's key.
func TestMergeAppKeysKeepsTheOtherMode(t *testing.T) {
	setupAppKeysTest(t)
	if err := SetAppKeys(AppKeys{Full: testFullKey, AppFolder: testFolderKey}); err != nil {
		t.Fatalf("SetAppKeys: %v", err)
	}
	if err := MergeAppKeys(AppKeys{Full: testOtherKey}); err != nil {
		t.Fatalf("MergeAppKeys full: %v", err)
	}
	wantAppKey(t, AccessModeFull, testOtherKey)
	wantAppKey(t, AccessModeAppFolder, testFolderKey)
	if err := MergeAppKeys(AppKeys{AppFolder: testOtherKey}); err != nil {
		t.Fatalf("MergeAppKeys app folder: %v", err)
	}
	wantAppKey(t, AccessModeFull, testOtherKey)
	wantAppKey(t, AccessModeAppFolder, testOtherKey)
}

// Review Focus 4: a damaged key file does not stop the program, is reported,
// and stays untouched until the user saves new keys.
func TestCorruptAppKeysFile(t *testing.T) {
	tmp := setupAppKeysTest(t)
	path := filepath.Join(tmp, AppKeysFileName)
	const damaged = `{"version":1,"full":`
	if err := os.WriteFile(path, []byte(damaged), 0o600); err != nil {
		t.Fatalf("write damaged file: %v", err)
	}
	FullDropboxAppKey = "builtinfull0001"

	m := NewAccountManager(nil)
	if len(m.GetAccounts()) != 0 {
		t.Fatal("unexpected accounts")
	}
	status := GetIntegrationStatus()
	if status.KeysError == "" || status.FullSource != "builtin" || status.FullKey != "" {
		t.Fatalf("status with damaged file = %+v", status)
	}
	wantAppKey(t, AccessModeFull, "builtinfull0001")
	wantAppKey(t, AccessModeAppFolder, "")
	if _, err := ExportAppKeys(); err != nil {
		t.Fatalf("ExportAppKeys: %v", err)
	}
	if err := MergeAppKeys(AppKeys{}); err == nil {
		t.Fatal("empty input accepted")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != damaged {
		t.Fatalf("damaged file was touched: %q, %v", data, err)
	}

	if err := MergeAppKeys(AppKeys{AppFolder: testFolderKey}); err != nil {
		t.Fatalf("saving over the damaged file: %v", err)
	}
	if status := GetIntegrationStatus(); status.KeysError != "" || status.AppFolderKey != testFolderKey {
		t.Fatalf("status after saving = %+v", status)
	}
}

func TestIntegrationStatusAndExport(t *testing.T) {
	setupAppKeysTest(t)
	if _, err := ExportAppKeys(); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("ExportAppKeys without keys = %v", err)
	}
	status := GetIntegrationStatus()
	if status.FullConfigured || status.AppFolderConfigured || status.FullSource != "" || status.KeysError != "" {
		t.Fatalf("empty status = %+v", status)
	}
	if status.RedirectURL != OAuthRedirectURL || strings.Join(status.Scopes, ",") != strings.Join(OAuthScopes, ",") {
		t.Fatalf("status redirect/scopes = %+v", status)
	}

	AppFolderDropboxAppKey = "builtinfolder0001"
	if err := SetAppKeys(AppKeys{Full: testFullKey}); err != nil {
		t.Fatalf("SetAppKeys: %v", err)
	}
	status = GetIntegrationStatus()
	if !status.FullConfigured || !status.AppFolderConfigured ||
		status.FullSource != "user" || status.AppFolderSource != "builtin" ||
		status.FullKey != testFullKey || status.AppFolderKey != "" {
		t.Fatalf("status = %+v", status)
	}
	data, err := ExportAppKeys()
	if err != nil {
		t.Fatalf("ExportAppKeys: %v", err)
	}
	got, err := ParseAppKeysFile(data)
	if err != nil || got != (AppKeys{Full: testFullKey, AppFolder: "builtinfolder0001"}) {
		t.Fatalf("exported = %+v, %v", got, err)
	}
}

// fakeTokenServer is a Dropbox token endpoint that knows which app key the
// refresh token belongs to.
type fakeTokenServer struct {
	mu        sync.Mutex
	validKey  string
	errorCode string
	clientIDs []string
}

func startFakeTokenServer(t *testing.T, validKey string) *fakeTokenServer {
	t.Helper()
	f := &fakeTokenServer{validKey: validKey, errorCode: "invalid_grant"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		id := r.PostFormValue("client_id")
		f.clientIDs = append(f.clientIDs, id)
		w.Header().Set("Content-Type", "application/json")
		if id != f.validKey {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `{"error":%q}`, f.errorCode)
			return
		}
		fmt.Fprintf(w, `{"access_token":"fresh-%d","token_type":"bearer","expires_in":14400}`, len(f.clientIDs))
	}))
	t.Cleanup(srv.Close)
	old := oauthTokenURL
	oauthTokenURL = srv.URL
	t.Cleanup(func() { oauthTokenURL = old })
	return f
}

func (f *fakeTokenServer) lastClientID(t *testing.T) string {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.clientIDs) == 0 {
		t.Fatal("no refresh request was sent")
	}
	return f.clientIDs[len(f.clientIDs)-1]
}

// writeAccount stores one account and its token the way 3.11.22 did, with the
// given app_key ("" = no field).
func writeAccount(t *testing.T, dir, appKey string, expiry time.Time) (profilesPath, tokenPath string) {
	t.Helper()
	tokenPath = filepath.Join(dir, "tokens", "token_dropbox_1.json")
	if err := SaveToken(tokenPath, &oauth2.Token{
		AccessToken: "stored", RefreshToken: "refresh", TokenType: "bearer", Expiry: expiry,
	}); err != nil {
		t.Fatalf("SaveToken: %v", err)
	}
	extra := ""
	if appKey != "" {
		extra = fmt.Sprintf(`,"app_key":%q`, appKey)
	}
	profilesPath = filepath.Join(dir, AccountsFileName)
	data := `[{"id":"dropbox_1","access_mode":"full","email":"user@example.com","token_path":"tokens/token_dropbox_1.json"` + extra + `}]`
	if err := os.WriteFile(profilesPath, []byte(data), 0o600); err != nil {
		t.Fatalf("write accounts: %v", err)
	}
	return profilesPath, tokenPath
}

func savedAppKey(t *testing.T) string {
	t.Helper()
	p, err := NewAccountManager(nil).GetAccount("dropbox_1")
	if err != nil {
		t.Fatalf("GetAccount: %v", err)
	}
	return p.AppKey
}

// Review Focus 1: an account connected before app_key existed works with the
// imported key without signing in again, and is pinned to it by the refresh.
func TestLegacyAccountWorksWithImportedKey(t *testing.T) {
	tmp := setupAppKeysTest(t)
	srv := startFakeTokenServer(t, testFullKey)
	_, tokenPath := writeAccount(t, tmp, "", time.Now().Add(-time.Hour))
	if err := MergeAppKeys(AppKeys{Full: testFullKey}); err != nil {
		t.Fatalf("MergeAppKeys: %v", err)
	}
	m := NewAccountManager(nil)
	if _, err := m.ClientForAccount(context.Background(), "dropbox_1"); err != nil {
		t.Fatalf("ClientForAccount: %v", err)
	}
	if got := srv.lastClientID(t); got != testFullKey {
		t.Fatalf("refresh client_id = %q", got)
	}
	tok, err := LoadToken(tokenPath)
	if err != nil || !strings.HasPrefix(tok.AccessToken, "fresh-") || tok.RefreshToken != "refresh" {
		t.Fatalf("stored token = %+v, %v", tok, err)
	}
	if got := savedAppKey(t); got != testFullKey {
		t.Fatalf("saved app_key = %q, want pinned", got)
	}
}

func TestUnexpiredTokenDoesNotPinTheKey(t *testing.T) {
	tmp := setupAppKeysTest(t)
	srv := startFakeTokenServer(t, testFullKey)
	writeAccount(t, tmp, "", time.Now().Add(time.Hour))
	FullDropboxAppKey = testOtherKey
	m := NewAccountManager(nil)
	if _, err := m.ClientForAccount(context.Background(), "dropbox_1"); err != nil {
		t.Fatalf("ClientForAccount: %v", err)
	}
	if len(srv.clientIDs) != 0 {
		t.Fatalf("unexpected refresh: %v", srv.clientIDs)
	}
	if got := savedAppKey(t); got != "" {
		t.Fatalf("saved app_key = %q, want none (key not proven)", got)
	}
}

// A refresh that happens later, during an API call, pins the key too.
func TestLaterRefreshPinsTheKey(t *testing.T) {
	tmp := setupAppKeysTest(t)
	startFakeTokenServer(t, testFullKey)
	// Inside oauth2's 10 s expiry margin once the pause below has passed.
	writeAccount(t, tmp, "", time.Now().Add(11*time.Second))
	FullDropboxAppKey = testFullKey
	m := NewAccountManager(nil)
	client, err := m.ClientForAccount(context.Background(), "dropbox_1")
	if err != nil {
		t.Fatalf("ClientForAccount: %v", err)
	}
	if got := savedAppKey(t); got != "" {
		t.Fatalf("pinned before any refresh: %q", got)
	}
	time.Sleep(1500 * time.Millisecond)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"used":1,"allocation":{".tag":"individual","allocated":2}}`))
	}))
	t.Cleanup(api.Close)
	client.apiBaseURL = api.URL
	if _, err := client.SpaceUsage(context.Background()); err != nil {
		t.Fatalf("SpaceUsage: %v", err)
	}
	if got := savedAppKey(t); got != testFullKey {
		t.Fatalf("saved app_key = %q after refresh", got)
	}
}

// Review Focus 2: after the key is changed, an account keeps refreshing with
// its own key.
func TestChangedKeyLeavesAccountOnItsOwnKey(t *testing.T) {
	tmp := setupAppKeysTest(t)
	srv := startFakeTokenServer(t, testFullKey)
	writeAccount(t, tmp, testFullKey, time.Now().Add(-time.Hour))
	if err := SetAppKeys(AppKeys{Full: testOtherKey}); err != nil {
		t.Fatalf("SetAppKeys: %v", err)
	}
	if _, err := NewAccountManager(nil).ClientForAccount(context.Background(), "dropbox_1"); err != nil {
		t.Fatalf("ClientForAccount: %v", err)
	}
	if got := srv.lastClientID(t); got != testFullKey {
		t.Fatalf("refresh client_id = %q, want the account's own key", got)
	}
	if got := savedAppKey(t); got != testFullKey {
		t.Fatalf("saved app_key = %q", got)
	}
}

// Review Focus 5: a wrong key fails the refresh; token and account stay and
// the message points at the key.
func TestWrongKeyKeepsTokenAndAccount(t *testing.T) {
	for _, code := range []string{"invalid_grant", "invalid_client", "invalid_client: client_id not found"} {
		t.Run(code, func(t *testing.T) {
			tmp := setupAppKeysTest(t)
			srv := startFakeTokenServer(t, testFullKey)
			srv.errorCode = code
			profiles, tokenPath := writeAccount(t, tmp, "", time.Now().Add(-time.Hour))
			FullDropboxAppKey = testOtherKey
			wantProfiles, _ := os.ReadFile(profiles)
			wantToken, _ := os.ReadFile(tokenPath)

			_, err := NewAccountManager(nil).ClientForAccount(context.Background(), "dropbox_1")
			if !errors.Is(err, ErrAuth) {
				t.Fatalf("ClientForAccount = %v, want ErrAuth", err)
			}
			for _, part := range []string{"App Key", "Yardım > Dropbox Kurulumu"} {
				if !strings.Contains(err.Error(), part) {
					t.Fatalf("error %q does not mention %q", err, part)
				}
			}
			if strings.Contains(err.Error(), testOtherKey) {
				t.Fatalf("error shows the key: %v", err)
			}
			gotProfiles, _ := os.ReadFile(profiles)
			gotToken, _ := os.ReadFile(tokenPath)
			if string(gotProfiles) != string(wantProfiles) || string(gotToken) != string(wantToken) {
				t.Fatal("profile or token changed after a failed refresh")
			}
		})
	}
}

// Review Focus 5 (new account): a rejected code exchange points at the key and
// adds nothing.
func TestWrongKeyCodeExchange(t *testing.T) {
	setupAppKeysTest(t)
	srv := startFakeTokenServer(t, testFullKey)
	srv.errorCode = "invalid_client"
	_, err := exchangeCode(oauthConfigWithKey(testOtherKey), "code", oauth2.GenerateVerifier())
	if !errors.Is(err, ErrAuth) || !strings.Contains(err.Error(), "Yardım > Dropbox Kurulumu") {
		t.Fatalf("exchangeCode = %v", err)
	}
}

// The key chosen when sign-in starts is used for the whole flow and stored,
// even if the saved key changes meanwhile; re-adding updates it.
func TestNewAccountKeepsTheKeyItStartedWith(t *testing.T) {
	setupAppKeysTest(t)
	api := &fakeDropboxAccountAPI{email: "user@example.com"}
	srv := httptest.NewServer(http.HandlerFunc(api.handler))
	t.Cleanup(srv.Close)
	if err := SetAppKeys(AppKeys{Full: testFullKey}); err != nil {
		t.Fatalf("SetAppKeys: %v", err)
	}
	m := NewAccountManager(nil)
	var authKeys, clientKeys []string
	next := testOtherKey
	m.authorize = func(ctx context.Context, mode AccessMode, appKey string) (*oauth2.Token, error) {
		authKeys = append(authKeys, appKey)
		if err := SetAppKeys(AppKeys{Full: next}); err != nil {
			t.Fatalf("SetAppKeys during sign-in: %v", err)
		}
		return &oauth2.Token{AccessToken: "a", RefreshToken: "r", Expiry: time.Now().Add(time.Hour)}, nil
	}
	m.newClient = func(ctx context.Context, appKey, tokenFile string, onRefresh func()) (*Client, error) {
		clientKeys = append(clientKeys, appKey)
		return NewClient(ClientOptions{HTTPClient: srv.Client(), APIBaseURL: srv.URL, ContentBaseURL: srv.URL}), nil
	}
	p, err := m.AddNewAccount(context.Background(), AccessModeFull)
	if err != nil {
		t.Fatalf("AddNewAccount: %v", err)
	}
	if authKeys[0] != testFullKey || clientKeys[0] != testFullKey || p.AppKey != testFullKey {
		t.Fatalf("keys: authorize=%v client=%v profile=%q", authKeys, clientKeys, p.AppKey)
	}
	next = testFullKey
	again, err := m.AddNewAccount(context.Background(), AccessModeFull)
	if err != nil {
		t.Fatalf("AddNewAccount again: %v", err)
	}
	if again.ID != p.ID || again.AppKey != testOtherKey {
		t.Fatalf("re-added profile = %+v", again)
	}
	saved, err := NewAccountManager(nil).GetAccount(p.ID)
	if err != nil || saved.AppKey != testOtherKey {
		t.Fatalf("saved profile = %+v, %v", saved, err)
	}
}

func TestAuthURLIsNotLoggedWithTheKey(t *testing.T) {
	got := redactedAuthURL("https://example.com/authorize?client_id="+testFullKey+"&state=s", testFullKey)
	if strings.Contains(got, testFullKey) || !strings.Contains(got, "state=s") {
		t.Fatalf("redactedAuthURL = %q", got)
	}
}
