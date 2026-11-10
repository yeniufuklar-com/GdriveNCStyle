package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/pkg/gmail"

	"golang.org/x/oauth2"
	"google.golang.org/api/drive/v3"
	gmailapi "google.golang.org/api/gmail/v1"
	"google.golang.org/api/option"
)

const twoAccountsJSON = `[
  {"id":"acc_a","email":"a@example.test","is_default":true,"token_path":"tokens/token_acc_a.json"},
  {"id":"acc_b","email":"b@example.test","is_default":false,"token_path":"tokens/token_acc_b.json"}
]`

// accountFakes routes every auth seam of the App to one fake Drive/Gmail API
// per account, keyed by account id or token file name.
type accountFakes struct {
	a, b *fakeDriveAPI
}

func (f *accountFakes) pick(key string) *fakeDriveAPI {
	if strings.Contains(key, "acc_b") {
		return f.b
	}
	return f.a
}

func wireAccountFakes(t *testing.T, app *App) *accountFakes {
	t.Helper()
	f := &accountFakes{a: newFakeDriveAPI(t), b: newFakeDriveAPI(t)}
	app.driveServiceFactory = func(_ context.Context, tokenFile string, _ func(string, string)) (*drive.Service, error) {
		return f.pick(tokenFile).driveService(t), nil
	}
	app.gmailServiceFactory = func(_ context.Context, tokenFile string, _ func(string, string)) (*gmailapi.Service, error) {
		return f.pick(tokenFile).gmailService(t), nil
	}
	app.accountServiceFactory = func(_ context.Context, id string) (*drive.Service, *gdrive.GDriveAccountProfile, error) {
		return f.pick(id).driveService(t), &gdrive.GDriveAccountProfile{ID: id}, nil
	}
	return f
}

// Task 2: after switching the default account every engine (download, upload,
// dedup, gmail) must talk to the new account's service.
func TestSetDefaultGDriveAccount_AllEnginesUseNewAccount(t *testing.T) {
	writeTestAccounts(t, twoAccountsJSON, "token_acc_a.json", "token_acc_b.json")
	app := isolateApp(t, NewApp())
	fakes := wireAccountFakes(t, app)

	if !app.EnsureAuthenticated() {
		t.Fatalf("initial EnsureAuthenticated failed")
	}
	if err := app.SetDefaultGDriveAccount("acc_b"); err != nil {
		t.Fatalf("SetDefaultGDriveAccount: %v", err)
	}
	baseA := fakes.a.hits.Load()

	check := func(step string) {
		t.Helper()
		if got := fakes.a.hits.Load(); got != baseA {
			t.Errorf("%s: old account service received %d request(s) after the switch", step, got-baseA)
			baseA = got
		}
	}

	// Download
	beforeB := fakes.b.hits.Load()
	if res := app.SyncCompareDownload(t.TempDir(), "root", []gdrive.CompareItem{{RelativePath: "x.txt", FileName: "x.txt", DriveID: "id-x", DriveSize: 1}}); res != "OK" {
		t.Fatalf("SyncCompareDownload: %s", res)
	}
	waitUntil(t, "download", func() bool { return !app.getSyncEngine().IsRunning() })
	check("download")
	if fakes.b.hits.Load() == beforeB {
		t.Errorf("download: new account service was not used")
	}

	// Upload
	local := filepath.Join(t.TempDir(), "u.txt")
	if err := os.WriteFile(local, []byte("u"), 0o600); err != nil {
		t.Fatal(err)
	}
	beforeB = fakes.b.hits.Load()
	if res := app.SyncCompareUpload(filepath.Dir(local), "root", []gdrive.CompareItem{{RelativePath: "u.txt", FileName: "u.txt", LocalPath: local}}); res != "OK" {
		t.Fatalf("SyncCompareUpload: %s", res)
	}
	waitUntil(t, "upload", func() bool { return !app.getUploadEngine().IsRunning() })
	check("upload")
	if fakes.b.hits.Load() == beforeB {
		t.Errorf("upload: new account service was not used")
	}

	// Dedup
	beforeB = fakes.b.hits.Load()
	if res := app.StartDeduplicateDriveFolders("root"); res != "OK" {
		t.Fatalf("StartDeduplicateDriveFolders: %s", res)
	}
	waitUntil(t, "dedup", func() bool { return !app.getDedupEngine().IsRunning() })
	check("dedup")
	if fakes.b.hits.Load() == beforeB {
		t.Errorf("dedup: new account service was not used")
	}

	// Gmail
	beforeB = fakes.b.hits.Load()
	if err := app.StartGmailAttachmentSave(gmail.GmailAttachmentConfig{}); err != nil {
		t.Fatalf("StartGmailAttachmentSave: %v", err)
	}
	waitUntil(t, "gmail", func() bool { return !app.getGmailEngine().IsRunning() })
	check("gmail")
	if fakes.b.hits.Load() == beforeB {
		t.Errorf("gmail: new account service was not used")
	}
}

// Task 3: EnsureAuthenticated (Drive connected, Gmail not yet) must never
// replace an engine that is running; otherwise the transfer is orphaned.
func TestEnsureAuthenticated_DoesNotReplaceRunningEngine(t *testing.T) {
	app := isolateApp(t, NewApp())
	api := newFakeDriveAPI(t)
	api.blocking.Store(true)
	app.driveServiceFactory = func(context.Context, string, func(string, string)) (*drive.Service, error) {
		return api.driveService(t), nil
	}
	app.gmailServiceFactory = func(context.Context, string, func(string, string)) (*gmailapi.Service, error) {
		return api.gmailService(t), nil
	}

	if !app.EnsureDriveAuthenticated() {
		t.Fatalf("EnsureDriveAuthenticated failed")
	}
	if res := app.SyncCompareDownload(t.TempDir(), "root", []gdrive.CompareItem{{RelativePath: "big.bin", FileName: "big.bin", DriveID: "id-big", DriveSize: 1}}); res != "OK" {
		t.Fatalf("SyncCompareDownload: %s", res)
	}
	api.waitFirstHit(t)
	running := app.getSyncEngine()
	upload, dedup := app.getUploadEngine(), app.getDedupEngine()
	if !running.IsRunning() {
		t.Fatalf("download engine expected to be running")
	}

	if !app.EnsureAuthenticated() {
		t.Fatalf("EnsureAuthenticated failed")
	}
	if app.getSyncEngine() != running {
		t.Errorf("EnsureAuthenticated replaced the running download engine")
	}
	if app.getUploadEngine() != upload || app.getDedupEngine() != dedup {
		t.Errorf("EnsureAuthenticated replaced existing upload/dedup engines")
	}
	if !app.IsAnyOperationRunning() {
		t.Errorf("IsAnyOperationRunning lost track of the running download")
	}

	app.StopDownload()
	waitUntil(t, "orphan-free stop", func() bool { return !running.IsRunning() })
}

// Task 3: concurrent auth calls and fast readers must be race free (-race).
func TestAuth_ConcurrentCalls_NoRace(t *testing.T) {
	app := isolateApp(t, NewApp())
	api := newFakeDriveAPI(t)
	app.driveServiceFactory = func(context.Context, string, func(string, string)) (*drive.Service, error) {
		time.Sleep(time.Millisecond)
		return api.driveService(t), nil
	}
	app.gmailServiceFactory = func(context.Context, string, func(string, string)) (*gmailapi.Service, error) {
		time.Sleep(time.Millisecond)
		return api.gmailService(t), nil
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(4)
		go func() { defer wg.Done(); _ = app.EnsureDriveAuthenticated() }()
		go func() { defer wg.Done(); _ = app.EnsureAuthenticated() }()
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = app.GetAllEngineStates()
				_ = app.IsAnyOperationRunning()
				_ = app.GetSyncState()
				app.PauseSync()
				app.ResumeSync()
				app.StopDedup()
			}
		}()
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				app.SetMaxSpeedMBps(j)
				_ = app.GetGmailSaveState()
			}
		}()
	}
	wg.Wait()
	if !app.EnsureAuthenticated() {
		t.Fatalf("EnsureAuthenticated failed after concurrent calls")
	}
}

// Task 3: a long OAuth flow (held by the auth lock) must not block the fast
// state readers / controls used by the UI.
func TestAuth_FastReadersNotBlockedDuringOAuth(t *testing.T) {
	app := isolateApp(t, NewApp())
	inFlow := make(chan struct{})
	finish := make(chan struct{})
	app.driveServiceFactory = func(context.Context, string, func(string, string)) (*drive.Service, error) {
		close(inFlow)
		<-finish // simulates the user sitting in the browser OAuth page
		return nil, errRealAuthDisabled
	}
	done := make(chan bool, 1)
	go func() { done <- app.EnsureDriveAuthenticated() }()
	<-inFlow

	fast := make(chan struct{})
	go func() {
		_ = app.GetAllEngineStates()
		_ = app.IsAnyOperationRunning()
		_ = app.GetSyncState()
		_ = app.GetGmailSaveState()
		app.PauseDownload()
		app.ResumeDownload()
		app.StopSync()
		app.StopAllOperations()
		app.SetMaxSpeedMBps(3)
		close(fast)
	}()
	select {
	case <-fast:
	case <-time.After(2 * time.Second):
		t.Errorf("fast readers were blocked by an in-progress OAuth flow")
	}
	close(finish)
	if <-done {
		t.Errorf("EnsureDriveAuthenticated should fail when the factory fails")
	}
}

// revokedTokenDriveService returns a Drive service whose OAuth refresh is
// rejected by the token endpoint with RFC 6749 "invalid_grant", exactly as
// Google does for a revoked/expired refresh token: the Drive call then fails
// with an *oauth2.RetrieveError (wrapped in *url.Error). The Drive API server
// itself is never reached.
func revokedTokenDriveService(t *testing.T) *drive.Service {
	t.Helper()
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"Token has been expired or revoked."}`))
	}))
	t.Cleanup(tokenSrv.Close)
	unreachedAPI := newFakeDriveAPI(t)
	cfg := &oauth2.Config{ClientID: "test", ClientSecret: "test", Endpoint: oauth2.Endpoint{TokenURL: tokenSrv.URL}}
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, tokenSrv.Client())
	expired := &oauth2.Token{AccessToken: "old", RefreshToken: "revoked", Expiry: time.Now().Add(-time.Hour)}
	s, err := drive.NewService(ctx, option.WithHTTPClient(cfg.Client(ctx, expired)), option.WithEndpoint(unreachedAPI.srv.URL+"/"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Task 3: invalid_grant recovery must delete the token of the account that is
// actually in use (the default account), never another account's token.
func TestExecuteWithAuthRecovery_InvalidGrant_RemovesOnlyDefaultToken(t *testing.T) {
	// acc_1 (listed first, token on disk) is NOT the default; the default
	// acc_2's token is already gone. gdrive.GetTokenFilePath() falls back to
	// acc_1's token in this situation.
	writeTestAccounts(t, `[
  {"id":"acc_1","email":"one@example.test","is_default":false,"token_path":"tokens/token_acc_1.json"},
  {"id":"acc_2","email":"two@example.test","is_default":true,"token_path":"tokens/token_acc_2.json"}
]`, "token_acc_1.json")
	app := isolateApp(t, NewApp())

	api := newFakeDriveAPI(t)
	var driveCalls []string
	var mu sync.Mutex
	app.driveServiceFactory = func(_ context.Context, tokenFile string, _ func(string, string)) (*drive.Service, error) {
		mu.Lock()
		driveCalls = append(driveCalls, tokenFile)
		n := len(driveCalls)
		mu.Unlock()
		if n == 1 {
			return revokedTokenDriveService(t), nil
		}
		return api.driveService(t), nil
	}
	app.gmailServiceFactory = func(context.Context, string, func(string, string)) (*gmailapi.Service, error) {
		return api.gmailService(t), nil
	}

	if _, err := app.GetSubfolders("root"); err != nil {
		t.Fatalf("GetSubfolders should succeed after invalid_grant recovery: %v", err)
	}
	if _, err := os.Stat(filepath.Join("tokens", "token_acc_1.json")); err != nil {
		t.Errorf("token of the non-default account acc_1 was deleted: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(driveCalls) != 2 {
		t.Fatalf("expected 2 Drive authentications (initial + recovery), got %d: %v", len(driveCalls), driveCalls)
	}
	for _, c := range driveCalls {
		if !strings.Contains(c, "acc_2") {
			t.Errorf("authentication used token %q, want the default account acc_2", c)
		}
	}
}

// Task 3: after invalid_grant the Gmail service must be reset too, even when
// re-authentication fails, so no stale Gmail session survives.
func TestExecuteWithAuthRecovery_InvalidGrant_ResetsGmail(t *testing.T) {
	app := isolateApp(t, NewApp())
	api := newFakeDriveAPI(t)
	var calls atomic.Int32
	app.driveServiceFactory = func(context.Context, string, func(string, string)) (*drive.Service, error) {
		if calls.Add(1) > 1 {
			return nil, errRealAuthDisabled // re-auth fails (user closed the browser)
		}
		return revokedTokenDriveService(t), nil
	}
	app.gmailServiceFactory = func(context.Context, string, func(string, string)) (*gmailapi.Service, error) {
		return api.gmailService(t), nil
	}

	if _, err := app.GetSubfolders("root"); err == nil {
		t.Fatalf("expected an error when re-authentication fails")
	}
	if app.getGmailService() != nil {
		t.Errorf("Gmail service survived an invalid_grant reset")
	}
	if app.getDriveService() != nil {
		t.Errorf("Drive service survived an invalid_grant reset")
	}
}

// writeDefaultToken creates an isolated default account whose token file
// exists, and returns its path.
func writeDefaultToken(t *testing.T) string {
	t.Helper()
	writeTestAccounts(t, `[{"id":"acc_1","email":"one@example.test","is_default":true,"token_path":"tokens/token_acc_1.json"}]`, "token_acc_1.json")
	return filepath.Join("tokens", "token_acc_1.json")
}

// 2nd round, item 3: only a real token-endpoint rejection may trigger the
// token removal. A Drive API 401 whose body merely mentions "invalid_grant"
// must not delete the token nor reset the session.
func TestExecuteWithAuthRecovery_APIErrorMentioningInvalidGrant_KeepsToken(t *testing.T) {
	tok := writeDefaultToken(t)
	app := isolateApp(t, NewApp())
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":401,"message":"oauth2: \"invalid_grant\" mentioned in an API error body"}}`))
	}))
	t.Cleanup(api.Close)
	var calls atomic.Int32
	app.driveServiceFactory = func(context.Context, string, func(string, string)) (*drive.Service, error) {
		calls.Add(1)
		return drive.NewService(context.Background(), option.WithHTTPClient(api.Client()), option.WithEndpoint(api.URL+"/"))
	}
	app.gmailServiceFactory = func(context.Context, string, func(string, string)) (*gmailapi.Service, error) {
		return gmailapi.NewService(context.Background(), option.WithHTTPClient(api.Client()), option.WithEndpoint(api.URL+"/"))
	}

	if _, err := app.GetSubfolders("root"); err == nil {
		t.Fatalf("expected the API error to be returned")
	}
	if _, err := os.Stat(tok); err != nil {
		t.Errorf("token was deleted for a non-token API error: %v", err)
	}
	if calls.Load() != 1 {
		t.Errorf("session was reset/re-authenticated (%d Drive authentications)", calls.Load())
	}
	if app.getDriveService() == nil {
		t.Errorf("Drive session was dropped for a non-token API error")
	}
}

// 2nd round, item 3: offline, a search for the text "invalid_grant" ends up in
// the *url.Error message; that must not delete the token.
func TestSearchDrive_OfflineQueryInvalidGrant_KeepsToken(t *testing.T) {
	tok := writeDefaultToken(t)
	app := isolateApp(t, NewApp())
	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	offlineURL := closed.URL
	closed.Close() // nothing listens there any more: "connection refused"
	var calls atomic.Int32
	app.driveServiceFactory = func(context.Context, string, func(string, string)) (*drive.Service, error) {
		calls.Add(1)
		return drive.NewService(context.Background(), option.WithHTTPClient(http.DefaultClient), option.WithEndpoint(offlineURL+"/"))
	}
	app.gmailServiceFactory = func(context.Context, string, func(string, string)) (*gmailapi.Service, error) {
		return gmailapi.NewService(context.Background(), option.WithHTTPClient(http.DefaultClient), option.WithEndpoint(offlineURL+"/"))
	}

	_, err := app.SearchDrive("invalid_grant", false)
	if err == nil {
		t.Fatalf("expected a network error")
	}
	if !strings.Contains(err.Error(), "invalid_grant") {
		t.Fatalf("test setup: the query should appear in the network error, got %v", err)
	}
	if _, statErr := os.Stat(tok); statErr != nil {
		t.Errorf("token was deleted because the search text appeared in a network error: %v", statErr)
	}
	if calls.Load() != 1 {
		t.Errorf("session was reset/re-authenticated (%d Drive authentications)", calls.Load())
	}
}

// Task 4: engine callbacks with a nil Wails context must not crash
// (runtime.EventsEmit(nil) calls log.Fatalf and kills the process).
func TestEngineCallbacks_NilContext_NoCrash(t *testing.T) {
	app := isolateApp(t, NewApp())
	api := newFakeDriveAPI(t)
	app.driveServiceFactory = func(context.Context, string, func(string, string)) (*drive.Service, error) {
		return api.driveService(t), nil
	}
	app.gmailServiceFactory = func(context.Context, string, func(string, string)) (*gmailapi.Service, error) {
		return api.gmailService(t), nil
	}
	if !app.EnsureAuthenticated() {
		t.Fatalf("EnsureAuthenticated failed")
	}
	app.getSyncEngine().EventEmitter("sync:finished", nil)
	app.getUploadEngine().EventEmitter("upload:finished", nil)
	app.getDedupEngine().EventEmitter("dedup:finished", nil)
	app.getGmailEngine().EventEmitter("gmail:finished", nil)
	app.ShowNotification("t", "m")
	app.LogToUI("INFO", "nil ctx log")
}

// Task 4: dialogs and window helpers with a nil Wails context must not crash.
func TestRuntimeCalls_NilContext_NoCrash(t *testing.T) {
	app := isolateApp(t, NewApp())
	if got := app.SelectFolderDialog(); got != "" {
		t.Errorf("SelectFolderDialog with nil ctx = %q, want empty", got)
	}
	if ok, err := app.SelectAndImportCredentialsFile(); ok || err == nil {
		t.Errorf("SelectAndImportCredentialsFile with nil ctx should fail gracefully")
	}
	app.OpenGoogleCloudConsole()
	app.RestoreFromTray()
	app.MinimizeToTray()
	if prevent := app.beforeClose(nil); prevent {
		t.Errorf("beforeClose with nothing running should allow closing")
	}
}

// Task 5: a failing LoadRemoteProfiles must not overwrite the profile file.
func TestNCSaveRemoteProfile_LoadErrorDoesNotOverwrite(t *testing.T) {
	app := isolateApp(t, NewApp())
	saved := false
	app.loadRemoteProfiles = func() ([]config.RemoteServerProfile, error) { return nil, errors.New("disk read error") }
	app.saveRemoteProfiles = func([]config.RemoteServerProfile) error { saved = true; return nil }

	if err := app.NCSaveRemoteProfile(config.RemoteServerProfile{Name: "n", Host: "h"}); err == nil {
		t.Errorf("NCSaveRemoteProfile must return the load error")
	}
	if saved {
		t.Errorf("profiles were written although loading failed (all profiles would be lost)")
	}

	saved = false
	if err := app.NCDeleteRemoteProfile("x"); err == nil {
		t.Errorf("NCDeleteRemoteProfile must return the load error")
	}
	if saved {
		t.Errorf("NCDeleteRemoteProfile wrote profiles although loading failed")
	}
}

// Task 5: same with the real config load/save functions on a corrupt file,
// and a missing file must still allow saving.
func TestNCSaveRemoteProfile_CorruptFileUntouched_MissingFileSaves(t *testing.T) {
	app := isolateApp(t, NewApp())
	path := filepath.Join(t.TempDir(), "remote_profiles.json")
	app.loadRemoteProfiles = func() ([]config.RemoteServerProfile, error) { return config.LoadRemoteProfilesFromPath(path) }
	app.saveRemoteProfiles = func(p []config.RemoteServerProfile) error { return config.SaveRemoteProfilesToPath(p, path) }

	// Missing file -> saved.
	if err := app.NCSaveRemoteProfile(config.RemoteServerProfile{ID: "p1", Name: "one", Host: "h1"}); err != nil {
		t.Fatalf("save with missing file: %v", err)
	}
	got, err := config.LoadRemoteProfilesFromPath(path)
	if err != nil || len(got) != 1 || got[0].ID != "p1" {
		t.Fatalf("expected one saved profile, got %+v (err %v)", got, err)
	}

	// Corrupt file -> error, file byte-identical.
	corrupt := []byte(`[{"id":"p1","name":"one"`)
	if err := os.WriteFile(path, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := app.NCSaveRemoteProfile(config.RemoteServerProfile{ID: "p2", Name: "two", Host: "h2"}); err == nil {
		t.Errorf("save over a corrupt file must fail")
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(corrupt) {
		t.Errorf("corrupt profile file was overwritten: %q", after)
	}
}

// Task 6: GetLanguageFile must only accept language codes.
func TestGetLanguageFile_RejectsInvalidCodes(t *testing.T) {
	app := isolateApp(t, NewApp())

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(filepath.Dir(exe), "leak_secret_test.json")
	if err := os.WriteFile(secret, []byte(`{"secret":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(secret) })

	for _, code := range []string{"x/../../leak_secret_test", "../leak_secret_test", "..", "tr/../en", "TR", "t", "abcd", "en_US", "en-", "en-US-x", "/etc/passwd", `..\..\x`} {
		if data, err := app.GetLanguageFile(code); err == nil {
			t.Errorf("GetLanguageFile(%q) accepted, returned %d bytes", code, len(data))
		}
	}
	for _, code := range []string{"", "tr", "en"} {
		if data, err := app.GetLanguageFile(code); err != nil || data == "" {
			t.Errorf("GetLanguageFile(%q) failed: %v", code, err)
		}
	}
	if _, err := app.GetLanguageFile("pt-BR"); err != nil && strings.Contains(err.Error(), "geçersiz dil kodu") {
		t.Errorf("valid code pt-BR rejected by validation: %v", err)
	}
}

// Task 7: SyncCompareDownload must keep every target under localRootPath.
func TestSyncCompareDownload_RejectsPathTraversal(t *testing.T) {
	app := isolateApp(t, NewApp())
	api := newFakeDriveAPI(t)
	app.driveServiceFactory = func(context.Context, string, func(string, string)) (*drive.Service, error) {
		return api.driveService(t), nil
	}

	base := t.TempDir()
	root := filepath.Join(base, "root")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	items := []gdrive.CompareItem{
		{RelativePath: "../escape.txt", FileName: "escape.txt", DriveID: "e1", DriveSize: 1},
		{RelativePath: "sub/../../escape2.txt", FileName: "escape2.txt", DriveID: "e2", DriveSize: 1},
		{RelativePath: filepath.ToSlash(filepath.Join(base, "abs.txt")), FileName: "abs.txt", DriveID: "e3", DriveSize: 1},
		{RelativePath: "/abs/evil.txt", FileName: "evil.txt", DriveID: "e4", DriveSize: 1},
		{RelativePath: "../escdir", IsDir: true},
		{RelativePath: "/absdir", IsDir: true},
		{RelativePath: "ok/good.txt", FileName: "good.txt", DriveID: "g1", DriveSize: 1},
		{RelativePath: "okdir", IsDir: true},
	}
	if res := app.SyncCompareDownload(root, "root", items); res != "OK" {
		t.Fatalf("SyncCompareDownload: %s", res)
	}
	waitUntil(t, "download", func() bool { return !app.getSyncEngine().IsRunning() })

	for _, p := range []string{
		filepath.Join(base, "escape.txt"),
		filepath.Join(base, "escape2.txt"),
		filepath.Join(base, "escdir"),
		filepath.Join(root, "abs", "evil.txt"),
		filepath.Join(root, "absdir"),
		filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(filepath.ToSlash(base), "/")), "abs.txt"),
	} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("unsafe item was written: %s", p)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "ok", "good.txt")); err != nil {
		t.Errorf("valid item was not downloaded: %v", err)
	}
	if fi, err := os.Stat(filepath.Join(root, "okdir")); err != nil || !fi.IsDir() {
		t.Errorf("valid directory was not created: %v", err)
	}
}

// Task 9: shutdown must stop the minimize-to-tray watcher goroutine. The
// watcher's own done channel is observed (not the global goroutine count).
func TestShutdown_StopsTrayWatcher(t *testing.T) {
	app := &App{}
	app.startTrayWatcher(2 * time.Millisecond)
	app.trayWatchMu.Lock()
	done := app.trayWatchDone
	app.trayWatchMu.Unlock()
	if done == nil {
		t.Fatalf("tray watcher was not started")
	}
	time.Sleep(10 * time.Millisecond)
	app.shutdown(context.Background())

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("tray watcher goroutine still running after shutdown")
	}
}
