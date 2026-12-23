package gdrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/fsutil"

	"golang.org/x/oauth2"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// isolateHooks points every package hook at test-only fakes so no test can
// touch real credentials/tokens, open a browser or start a real OAuth flow.
// It returns the fake executable directory and counters for the hooks.
func isolateHooks(t *testing.T) (exeDir string, browserCalls, webCalls *int32) {
	t.Helper()
	exeDir = t.TempDir()
	var bc, wc int32
	origDir, origBrowser, origWeb := dataDir, openBrowserFunc, tokenFromWebFunc
	dataDir = func() string { return exeDir }
	openBrowserFunc = func(string) { atomic.AddInt32(&bc, 1) }
	tokenFromWebFunc = func(*oauth2.Config, func(string, string)) (*oauth2.Token, error) {
		atomic.AddInt32(&wc, 1)
		return nil, errors.New("test: web flow disabled")
	}
	t.Cleanup(func() {
		dataDir, openBrowserFunc, tokenFromWebFunc = origDir, origBrowser, origWeb
	})
	return exeDir, &bc, &wc
}

func testOAuthConfig(tokenURL string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     "test-client",
		ClientSecret: "test-secret",
		Endpoint: oauth2.Endpoint{
			AuthURL:  "http://127.0.0.1:1/auth",
			TokenURL: tokenURL,
		},
		Scopes: OAuthScopes,
	}
}

// writeExpiredToken writes an expired token with a refresh token so that
// TokenSource.Token() is forced to hit the token endpoint.
func writeExpiredToken(t *testing.T, path string) []byte {
	t.Helper()
	tok := &oauth2.Token{
		AccessToken:  "old-access",
		TokenType:    "Bearer",
		RefreshToken: "refresh-123",
		Expiry:       time.Now().Add(-time.Hour),
	}
	data, err := json.Marshal(tok)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return data
}

func tokenOKHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, `{"access_token":"new-access","token_type":"Bearer","expires_in":3600,"refresh_token":"refresh-123"}`)
}

func closedPortURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return "http://" + addr + "/token"
}

func noPanic(t *testing.T, name string, fn func()) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("%s panic verdi: %v", name, r)
		}
	}()
	fn()
}

// ---------------------------------------------------------------------------
// Görev 1: token yenileme hatası sınıflandırması
// ---------------------------------------------------------------------------

func TestGetClientForTokenFile_TransientRefreshError_KeepsToken(t *testing.T) {
	cases := map[string]func(t *testing.T) string{
		"http500": func(t *testing.T) string {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "backend error", http.StatusInternalServerError)
			}))
			t.Cleanup(srv.Close)
			return srv.URL + "/token"
		},
		"http503_json": func(t *testing.T) string {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				fmt.Fprint(w, `{"error":"temporarily_unavailable"}`)
			}))
			t.Cleanup(srv.Close)
			return srv.URL + "/token"
		},
		"connection_refused": closedPortURL,
		// İstemci yapılandırma sorunları: token'ı silmek onarılamaz veri kaybı olur.
		"invalid_client_401": func(t *testing.T) string {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				fmt.Fprint(w, `{"error":"invalid_client","error_description":"The OAuth client was not found."}`)
			}))
			t.Cleanup(srv.Close)
			return srv.URL + "/token"
		},
		"invalid_request_400": func(t *testing.T) string {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":"invalid_request"}`)
			}))
			t.Cleanup(srv.Close)
			return srv.URL + "/token"
		},
		"plain_400_non_json": func(t *testing.T) string {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "<html>Bad Request</html>", http.StatusBadRequest)
			}))
			t.Cleanup(srv.Close)
			return srv.URL + "/token"
		},
		"plain_401_non_json": func(t *testing.T) string {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
			}))
			t.Cleanup(srv.Close)
			return srv.URL + "/token"
		},
	}
	for name, mkURL := range cases {
		t.Run(name, func(t *testing.T) {
			_, browserCalls, webCalls := isolateHooks(t)
			tokenPath := filepath.Join(t.TempDir(), "tokens", "token_acc_1.json")
			orig := writeExpiredToken(t, tokenPath)

			client, err := getClientForTokenFile(context.Background(), testOAuthConfig(mkURL(t)), tokenPath, nil)
			if err == nil {
				t.Fatalf("geçici hatada hata bekleniyordu, client=%v", client)
			}
			got, readErr := os.ReadFile(tokenPath)
			if readErr != nil {
				t.Fatalf("token dosyası silinmemeliydi: %v", readErr)
			}
			if !bytes.Equal(got, orig) {
				t.Fatalf("token dosyası değişmemeliydi")
			}
			if n := atomic.LoadInt32(webCalls); n != 0 {
				t.Fatalf("web akışı başlatılmamalıydı (çağrı=%d)", n)
			}
			if n := atomic.LoadInt32(browserCalls); n != 0 {
				t.Fatalf("tarayıcı açılmamalıydı (çağrı=%d)", n)
			}
		})
	}
}

func TestGetClientForTokenFile_InvalidGrant_RemovesTokenAndStartsWebFlow(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"invalid_grant_400": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"invalid_grant","error_description":"Token has been expired or revoked."}`)
		},
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			_, browserCalls, webCalls := isolateHooks(t)
			srv := httptest.NewServer(h)
			defer srv.Close()
			tokenPath := filepath.Join(t.TempDir(), "tokens", "token_acc_1.json")
			writeExpiredToken(t, tokenPath)

			_, err := getClientForTokenFile(context.Background(), testOAuthConfig(srv.URL+"/token"), tokenPath, nil)
			if err == nil {
				t.Fatal("sahte web akışı hata döndürdüğü için hata bekleniyordu")
			}
			if _, statErr := os.Stat(tokenPath); !os.IsNotExist(statErr) {
				t.Fatalf("kesin geçersiz token silinmeliydi, stat=%v", statErr)
			}
			if n := atomic.LoadInt32(webCalls); n != 1 {
				t.Fatalf("web akışı bir kez başlatılmalıydı (çağrı=%d)", n)
			}
			if n := atomic.LoadInt32(browserCalls); n != 0 {
				t.Fatalf("gerçek tarayıcı kancası çağrılmamalıydı (çağrı=%d)", n)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// Görev 2: getTokenFromWeb callback sertleştirmesi
// ---------------------------------------------------------------------------

type webStep struct {
	name   string
	path   string
	status int
	body   string
	err    error
}

// runWebFlow runs the real getTokenFromWeb; the browser hook performs the
// given callback requests synchronously (before the flow starts waiting).
func runWebFlow(t *testing.T, tokenHandler http.HandlerFunc, mkSteps func(state string) []webStep) (*oauth2.Token, error, []webStep) {
	t.Helper()
	isolateHooks(t)
	tokenSrv := httptest.NewServer(tokenHandler)
	t.Cleanup(tokenSrv.Close)

	var steps []webStep
	openBrowserFunc = func(authURL string) {
		u, err := url.Parse(authURL)
		if err != nil {
			t.Errorf("authURL ayrıştırılamadı: %v", err)
			return
		}
		redirect := u.Query().Get("redirect_uri")
		state := u.Query().Get("state")
		client := &http.Client{Timeout: 3 * time.Second}
		steps = mkSteps(state)
		for i := range steps {
			resp, err := client.Get(redirect + steps[i].path)
			if err != nil {
				steps[i].err = err
				continue
			}
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			steps[i].status, steps[i].body = resp.StatusCode, string(b)
		}
	}

	type result struct {
		tok *oauth2.Token
		err error
	}
	done := make(chan result, 1)
	go func() {
		tok, err := getTokenFromWeb(testOAuthConfig(tokenSrv.URL+"/token"), nil)
		done <- result{tok, err}
	}()
	select {
	case r := <-done:
		return r.tok, r.err, steps
	case <-time.After(20 * time.Second):
		t.Fatal("getTokenFromWeb askıda kaldı (bloklayan kanal gönderimi / Shutdown)")
		return nil, nil, nil
	}
}

func TestGetTokenFromWeb_IgnoresForeignAndForgedRequests(t *testing.T) {
	tokenHandler := func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("code") != "good-code" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"invalid_grant"}`)
			return
		}
		tokenOKHandler(w, r)
	}
	tok, err, steps := runWebFlow(t, tokenHandler, func(state string) []webStep {
		return []webStep{
			{name: "favicon", path: "/favicon.ico"},
			{name: "no-state", path: "/?code=evil-code"},
			{name: "bad-state", path: "/?code=evil-code&state=wrong"},
			{name: "bad-state-error", path: "/?error=access_denied&state=wrong"},
			{name: "valid", path: "/?code=good-code&state=" + url.QueryEscape(state)},
			{name: "duplicate-valid", path: "/?code=second-code&state=" + url.QueryEscape(state)},
		}
	})
	want := map[int]int{0: http.StatusNotFound, 1: http.StatusBadRequest, 2: http.StatusBadRequest, 3: http.StatusBadRequest, 4: http.StatusOK}
	if len(steps) != 6 {
		t.Fatalf("tarayıcı kancası çalışmadı, adım sayısı=%d", len(steps))
	}
	for i, s := range steps {
		if s.err != nil {
			t.Errorf("adım %d (%s): istek askıda kaldı/başarısız: %v", i, s.name, s.err)
			continue
		}
		if w, ok := want[i]; ok && s.status != w {
			t.Errorf("adım %d (%s): durum %d bekleniyordu, gelen %d", i, s.name, w, s.status)
		}
	}
	if err != nil {
		t.Fatalf("akış sahte isteklerden etkilenmemeliydi, hata: %v", err)
	}
	if tok == nil || tok.AccessToken != "new-access" {
		t.Fatalf("geçerli kod ile token alınmalıydı, tok=%+v", tok)
	}
}

func TestGetTokenFromWeb_ErrorParamIsHTMLEscaped(t *testing.T) {
	payload := `<script>alert(1)</script>`
	tok, err, steps := runWebFlow(t, tokenOKHandler, func(state string) []webStep {
		return []webStep{
			{name: "error", path: "/?state=" + url.QueryEscape(state) + "&error=" + url.QueryEscape(payload)},
		}
	})
	if len(steps) != 1 || steps[0].err != nil {
		t.Fatalf("istek başarısız: %+v", steps)
	}
	body := steps[0].body
	if strings.Contains(body, payload) {
		t.Fatalf("error parametresi kaçışsız yazıldı: %s", body)
	}
	if !strings.Contains(body, "&lt;script&gt;") {
		t.Fatalf("kaçışlı hata metni bekleniyordu: %s", body)
	}
	if err == nil || tok != nil {
		t.Fatalf("error parametresi akışı hata ile bitirmeliydi (tok=%v err=%v)", tok, err)
	}
}

// ---------------------------------------------------------------------------
// Görev 3: nil context
// ---------------------------------------------------------------------------

func TestGetClientForTokenFile_NilContext(t *testing.T) {
	isolateHooks(t)
	srv := httptest.NewServer(http.HandlerFunc(tokenOKHandler))
	defer srv.Close()
	tokenPath := filepath.Join(t.TempDir(), "token_acc_1.json")
	writeExpiredToken(t, tokenPath)

	var nilCtx context.Context
	noPanic(t, "getClientForTokenFile(nil)", func() {
		if _, err := getClientForTokenFile(nilCtx, testOAuthConfig(srv.URL+"/token"), tokenPath, nil); err != nil {
			t.Fatalf("beklenmeyen hata: %v", err)
		}
	})
}

func TestPublicAuthFunctions_NilContext(t *testing.T) {
	exeDir, browserCalls, _ := isolateHooks(t)
	srv := httptest.NewServer(http.HandlerFunc(tokenOKHandler))
	defer srv.Close()

	creds := fmt.Sprintf(`{"installed":{"client_id":"test-client","client_secret":"test-secret","redirect_uris":["http://127.0.0.1"],"auth_uri":"http://127.0.0.1:1/auth","token_uri":%q}}`, srv.URL+"/token")
	if err := os.WriteFile(filepath.Join(exeDir, "credentials.json"), []byte(creds), 0600); err != nil {
		t.Fatal(err)
	}
	tokenPath := filepath.Join(exeDir, "tokens", "token_acc_1.json")
	writeExpiredToken(t, tokenPath)

	tokenFromWebFunc = func(*oauth2.Config, func(string, string)) (*oauth2.Token, error) {
		return &oauth2.Token{AccessToken: "web-access", TokenType: "Bearer", RefreshToken: "r", Expiry: time.Now().Add(time.Hour)}, nil
	}

	var nilCtx context.Context
	noPanic(t, "GetDriveServiceWithTokenFile(nil)", func() {
		if _, err := GetDriveServiceWithTokenFile(nilCtx, tokenPath, nil); err != nil {
			t.Fatalf("GetDriveServiceWithTokenFile: %v", err)
		}
	})
	noPanic(t, "GetGmailServiceWithTokenFile(nil)", func() {
		if _, err := GetGmailServiceWithTokenFile(nilCtx, tokenPath, nil); err != nil {
			t.Fatalf("GetGmailServiceWithTokenFile: %v", err)
		}
	})
	dest := filepath.Join(exeDir, "tokens", "token_acc_2.json")
	noPanic(t, "AuthorizeNewAccount(nil)", func() {
		if _, err := AuthorizeNewAccount(nilCtx, dest, nil); err != nil {
			t.Fatalf("AuthorizeNewAccount: %v", err)
		}
	})
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("AuthorizeNewAccount token kaydetmeliydi: %v", err)
	}
	if n := atomic.LoadInt32(browserCalls); n != 0 {
		t.Fatalf("tarayıcı açılmamalıydı (çağrı=%d)", n)
	}
}

// ---------------------------------------------------------------------------
// Görev 4: about.User nil
// ---------------------------------------------------------------------------

func TestApplyMigratedAbout_NilUserDoesNotPanic(t *testing.T) {
	dir := t.TempDir()
	mgr := &AccountManager{
		filePath: filepath.Join(dir, "accounts.json"),
		services: make(map[string]*drive.Service),
		profiles: []GDriveAccountProfile{{ID: "acc_1", Email: "Ana Hesap", IsDefault: true, TokenPath: "tokens/token_acc_1.json"}},
	}
	noPanic(t, "applyMigratedAbout(User=nil)", func() {
		mgr.applyMigratedAbout("acc_1", &drive.About{StorageQuota: &drive.AboutStorageQuota{Usage: 5, Limit: 10}})
	})
	p := mgr.GetAccountByID("acc_1")
	if p == nil || p.StorageUsed != 5 || p.StorageTotal != 10 || p.Email != "Ana Hesap" {
		t.Fatalf("kota güncellenmeli, e-posta korunmalıydı: %+v", p)
	}
}

// ---------------------------------------------------------------------------
// Görev 5: atomik yazım + izinler
// ---------------------------------------------------------------------------

func assertPerm(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Mode().Perm(); got != want {
		t.Fatalf("%s izni %o, beklenen %o", path, got, want)
	}
}

func assertNoTempLeftovers(t *testing.T, dir string) {
	t.Helper()
	matches, _ := filepath.Glob(filepath.Join(dir, "*.tmp-*"))
	if len(matches) != 0 {
		t.Fatalf("geçici dosya artığı kaldı: %v", matches)
	}
}

func TestSaveToken_PermissionsAndAtomic(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX izinleri Windows'ta anlamlı değil")
	}
	base := t.TempDir()
	tokensDir := filepath.Join(base, "tokens")
	newPath := filepath.Join(tokensDir, "token_acc_1.json")
	tok := &oauth2.Token{AccessToken: "a", TokenType: "Bearer", RefreshToken: "r"}

	if err := saveToken(newPath, tok); err != nil {
		t.Fatal(err)
	}
	assertPerm(t, tokensDir, 0700)
	assertPerm(t, newPath, 0600)

	// Mevcut ama gevşek izinli dosya: yazımdan sonra 0600 olmalı.
	loose := filepath.Join(tokensDir, "token_acc_2.json")
	if err := os.WriteFile(loose, []byte("{}"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(loose, 0644); err != nil {
		t.Fatal(err)
	}
	if err := saveToken(loose, tok); err != nil {
		t.Fatal(err)
	}
	assertPerm(t, loose, 0600)
	got, err := tokenFromFile(loose)
	if err != nil || got.AccessToken != "a" || got.RefreshToken != "r" {
		t.Fatalf("token geri okunamadı: %+v %v", got, err)
	}
	assertNoTempLeftovers(t, tokensDir)
}

func TestGetTokensDirPath_CreatesWith0700_KeepsExisting(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX izinleri Windows'ta anlamlı değil")
	}
	exeDir, _, _ := isolateHooks(t)
	got := GetTokensDirPath()
	if got != filepath.Join(exeDir, "tokens") {
		t.Fatalf("beklenmeyen tokens dizini: %s", got)
	}
	assertPerm(t, got, 0700)

	// Var olan dizinin iznine dokunulmamalı.
	other := t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, "tokens"), 0755); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(filepath.Join(other, "tokens"), 0755)
	dataDir = func() string { return other }
	assertPerm(t, GetTokensDirPath(), 0755)
}

func TestSaveProfilesLocked_PermissionsAndAtomic(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX izinleri Windows'ta anlamlı değil")
	}
	dir := t.TempDir()
	accFile := filepath.Join(dir, "accounts.json")
	if err := os.WriteFile(accFile, []byte("[]"), 0644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(accFile, 0644)
	mgr := &AccountManager{
		filePath: accFile,
		services: make(map[string]*drive.Service),
		profiles: []GDriveAccountProfile{{ID: "acc_1", Email: "a@b.c", IsDefault: true, TokenPath: "tokens/token_acc_1.json"}},
	}
	mgr.mu.Lock()
	err := mgr.saveProfilesLocked()
	mgr.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	assertPerm(t, accFile, 0600)
	var profs []GDriveAccountProfile
	data, _ := os.ReadFile(accFile)
	if err := json.Unmarshal(data, &profs); err != nil || len(profs) != 1 || profs[0].Email != "a@b.c" {
		t.Fatalf("profiller geri okunamadı: %v %+v", err, profs)
	}
	assertNoTempLeftovers(t, dir)
}

// ---------------------------------------------------------------------------
// Görev 6: bozuk accounts.json
// ---------------------------------------------------------------------------

func TestLoadOrMigrate_CorruptAccountsJSON_BackupAndNoMigration(t *testing.T) {
	exeDir, _, webCalls := isolateHooks(t)
	accFile := filepath.Join(exeDir, "accounts.json")
	corrupt := []byte(`[{"id":"acc_1","email":"user@example.com"`) // yarım kalmış JSON
	if err := os.WriteFile(accFile, corrupt, 0600); err != nil {
		t.Fatal(err)
	}
	legacyDefault := filepath.Join(exeDir, "tokens", "token_default.json")
	writeExpiredToken(t, legacyDefault)
	legacyRoot := filepath.Join(exeDir, "token.json")
	writeExpiredToken(t, legacyRoot)

	var mu sync.Mutex
	var logs []string
	mgr := &AccountManager{
		filePath: accFile,
		services: make(map[string]*drive.Service),
		logger: func(level, msg string) {
			mu.Lock()
			defer mu.Unlock()
			logs = append(logs, level+": "+msg)
		},
	}
	mgr.loadOrMigrate()

	if accs := mgr.GetAccounts(); len(accs) != 0 {
		t.Errorf("profiller boş başlamalıydı, %d profil var: %+v", len(accs), accs)
	}
	for _, p := range []string{legacyDefault, legacyRoot} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("legacy token taşınmamalı/silinmemeliydi (%s): %v", p, err)
		}
	}
	matches, _ := filepath.Glob(accFile + ".corrupt-*")
	if len(matches) != 1 {
		t.Fatalf("tek bir yedek dosyası bekleniyordu, bulunan: %v", matches)
	}
	if !regexp.MustCompile(`accounts\.json\.corrupt-\d{8}-\d{6}$`).MatchString(matches[0]) {
		t.Errorf("yedek adı biçimi hatalı: %s", matches[0])
	}
	if b, _ := os.ReadFile(matches[0]); !bytes.Equal(b, corrupt) {
		t.Errorf("yedek içeriği orijinal bozuk içerik olmalıydı: %q", b)
	}
	if b, err := os.ReadFile(accFile); err == nil && !bytes.Equal(b, corrupt) {
		t.Errorf("accounts.json yeni içerikle ezilmemeliydi: %q", b)
	}
	mu.Lock()
	hasError := false
	for _, l := range logs {
		if strings.HasPrefix(l, "ERROR: ") {
			hasError = true
		}
	}
	mu.Unlock()
	if !hasError {
		t.Errorf("ERROR seviyesinde log bekleniyordu: %v", logs)
	}
	if n := atomic.LoadInt32(webCalls); n != 0 {
		t.Errorf("web akışı başlatılmamalıydı (%d)", n)
	}
}

// ---------------------------------------------------------------------------
// Revizyon: legacy token silme / okuma hatası / rename hatası / RefreshQuota
// ---------------------------------------------------------------------------

func newTestManager(accFile string, logs *[]string, mu *sync.Mutex) *AccountManager {
	return &AccountManager{
		filePath: accFile,
		services: make(map[string]*drive.Service),
		logger: func(level, msg string) {
			mu.Lock()
			defer mu.Unlock()
			*logs = append(*logs, level+": "+msg)
		},
	}
}

func hasLogLevel(mu *sync.Mutex, logs []string, level string) bool {
	mu.Lock()
	defer mu.Unlock()
	for _, l := range logs {
		if strings.HasPrefix(l, level+": ") {
			return true
		}
	}
	return false
}

func writeProfiles(t *testing.T, accFile string, profs []GDriveAccountProfile) {
	t.Helper()
	data, err := json.Marshal(profs)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(accFile, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func skipIfNoPermEnforcement(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX izinleri Windows'ta anlamlı değil")
	}
	if os.Geteuid() == 0 {
		t.Skip("root dizin izinlerini yok sayar")
	}
}

// Profiller yüklendiğinde, hiçbir profile taşınmamış legacy token dosyaları silinmemeli.
func TestLoadOrMigrate_LoadedProfiles_KeepsUnmigratedLegacyTokens(t *testing.T) {
	exeDir, _, _ := isolateHooks(t)
	accFile := filepath.Join(exeDir, "accounts.json")
	writeExpiredToken(t, filepath.Join(exeDir, "tokens", "token_acc_1.json"))
	writeProfiles(t, accFile, []GDriveAccountProfile{{ID: "acc_1", Email: "a@b.c", IsDefault: true, TokenPath: "tokens/token_acc_1.json"}})
	legacyDefault := filepath.Join(exeDir, "tokens", "token_default.json")
	legacyRoot := filepath.Join(exeDir, "token.json")
	writeExpiredToken(t, legacyDefault)
	writeExpiredToken(t, legacyRoot)

	var mu sync.Mutex
	var logs []string
	mgr := newTestManager(accFile, &logs, &mu)
	mgr.loadOrMigrate()

	if accs := mgr.GetAccounts(); len(accs) != 1 || accs[0].ID != "acc_1" {
		t.Fatalf("profil yüklenmeliydi: %+v", accs)
	}
	for _, p := range []string{legacyDefault, legacyRoot} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("profile taşınmamış legacy token silinmemeliydi (%s): %v", p, err)
		}
	}
}

// Legacy profil başarıyla taşındığında yalnızca taşınan dosya ortadan kalkar; ilgisiz legacy dosyaya dokunulmaz.
func TestLoadOrMigrate_LoadedProfiles_MigratesOnlyReferencedLegacyToken(t *testing.T) {
	exeDir, _, _ := isolateHooks(t)
	accFile := filepath.Join(exeDir, "accounts.json")
	legacyDefault := filepath.Join(exeDir, "tokens", "token_default.json")
	legacyRoot := filepath.Join(exeDir, "token.json")
	origDefault := writeExpiredToken(t, legacyDefault)
	writeExpiredToken(t, legacyRoot)
	writeProfiles(t, accFile, []GDriveAccountProfile{{ID: "default", Email: "a@b.c", IsDefault: true, TokenPath: "tokens/token_default.json"}})

	var mu sync.Mutex
	var logs []string
	mgr := newTestManager(accFile, &logs, &mu)
	mgr.loadOrMigrate()

	accs := mgr.GetAccounts()
	if len(accs) != 1 || accs[0].ID == "default" || !strings.HasPrefix(accs[0].TokenPath, "tokens/token_acc_") {
		t.Fatalf("legacy profil yeni kimliğe taşınmalıydı: %+v", accs)
	}
	moved := filepath.Join(exeDir, filepath.FromSlash(accs[0].TokenPath))
	if b, err := os.ReadFile(moved); err != nil || !bytes.Equal(b, origDefault) {
		t.Fatalf("token yeni yola taşınmalıydı (%s): %v", moved, err)
	}
	if _, err := os.Stat(legacyDefault); !os.IsNotExist(err) {
		t.Errorf("taşınan kaynak artık eski yerde olmamalıydı: %v", err)
	}
	if _, err := os.Stat(legacyRoot); err != nil {
		t.Errorf("ilgisiz legacy token.json silinmemeliydi: %v", err)
	}
}

// Two profiles migrated within one step of a coarse (Windows) clock must not
// share an ID: the second token would replace the first one on disk.
func TestLoadOrMigrate_TwoLegacyProfilesInOneClockStep(t *testing.T) {
	at := time.Now().UnixNano()
	defer fsutil.SetClockForTest(func() int64 { return at })()
	exeDir, _, _ := isolateHooks(t)
	accFile := filepath.Join(exeDir, "accounts.json")
	writeExpiredToken(t, filepath.Join(exeDir, "tokens", "token_default.json"))
	writeExpiredToken(t, filepath.Join(exeDir, "token.json"))
	writeProfiles(t, accFile, []GDriveAccountProfile{
		{ID: "default", Email: "a@b.c", IsDefault: true, TokenPath: "tokens/token_default.json"},
		{ID: "default", Email: "d@e.f", TokenPath: "token.json"},
	})

	var mu sync.Mutex
	var logs []string
	mgr := newTestManager(accFile, &logs, &mu)
	mgr.loadOrMigrate()

	accs := mgr.GetAccounts()
	if len(accs) != 2 || accs[0].ID == accs[1].ID {
		t.Fatalf("accounts share an ID: %+v", accs)
	}
	for _, a := range accs {
		if _, err := os.Stat(filepath.Join(exeDir, filepath.FromSlash(a.TokenPath))); err != nil {
			t.Errorf("token of %s is gone: %v", a.Email, err)
		}
	}
}

// Profil yüklenirken rename başarısız olursa kaynak silinmemeli ve profil eski geçerli yolda kalmalı.
func TestLoadOrMigrate_LoadedProfiles_RenameFailureKeepsToken(t *testing.T) {
	skipIfNoPermEnforcement(t)
	exeDir, _, _ := isolateHooks(t)
	accFile := filepath.Join(exeDir, "accounts.json")
	tokensDir := filepath.Join(exeDir, "tokens")
	if err := os.MkdirAll(tokensDir, 0700); err != nil {
		t.Fatal(err)
	}
	legacyRoot := filepath.Join(exeDir, "token.json")
	orig := writeExpiredToken(t, legacyRoot)
	writeProfiles(t, accFile, []GDriveAccountProfile{{ID: "default", Email: "a@b.c", IsDefault: true, TokenPath: "token.json"}})
	if err := os.Chmod(tokensDir, 0500); err != nil { // rename hedefi yazılamaz
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(tokensDir, 0700) })

	var mu sync.Mutex
	var logs []string
	mgr := newTestManager(accFile, &logs, &mu)
	mgr.loadOrMigrate()

	if b, err := os.ReadFile(legacyRoot); err != nil || !bytes.Equal(b, orig) {
		t.Fatalf("rename başarısızken kaynak token silinmemeliydi: %v", err)
	}
	accs := mgr.GetAccounts()
	if len(accs) != 1 {
		t.Fatalf("profil korunmalıydı: %+v", accs)
	}
	if resolved := ResolveTokenPath(accs[0].TokenPath); resolved != legacyRoot {
		if _, err := os.Stat(resolved); err != nil {
			t.Errorf("profil TokenPath geçerli dosyayı göstermeli (TokenPath=%q, çözülen=%q): %v", accs[0].TokenPath, resolved, err)
		}
	}
	if !hasLogLevel(&mu, logs, "ERROR") {
		t.Errorf("rename hatası ERROR olarak loglanmalıydı: %v", logs)
	}
}

// accounts.json yokken migrasyonda rename başarısız olursa kaynak silinmemeli ve profil oluşturulmamalı.
func TestLoadOrMigrate_Migration_RenameFailureKeepsToken(t *testing.T) {
	skipIfNoPermEnforcement(t)
	exeDir, _, _ := isolateHooks(t)
	accFile := filepath.Join(exeDir, "accounts.json")
	tokensDir := filepath.Join(exeDir, "tokens")
	if err := os.MkdirAll(tokensDir, 0700); err != nil {
		t.Fatal(err)
	}
	legacyRoot := filepath.Join(exeDir, "token.json")
	orig := writeExpiredToken(t, legacyRoot)
	if err := os.Chmod(tokensDir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(tokensDir, 0700) })

	var mu sync.Mutex
	var logs []string
	mgr := newTestManager(accFile, &logs, &mu)
	mgr.loadOrMigrate()

	if b, err := os.ReadFile(legacyRoot); err != nil || !bytes.Equal(b, orig) {
		t.Fatalf("rename başarısızken kaynak token silinmemeliydi: %v", err)
	}
	if accs := mgr.GetAccounts(); len(accs) != 0 {
		t.Errorf("var olmayan token yolu için profil oluşturulmamalıydı: %+v", accs)
	}
	if _, err := os.Stat(accFile); !os.IsNotExist(err) {
		t.Errorf("accounts.json yazılmamalıydı: %v", err)
	}
	if !hasLogLevel(&mu, logs, "ERROR") {
		t.Errorf("rename hatası ERROR olarak loglanmalıydı: %v", logs)
	}
}

// accounts.json NotExist dışı bir hatayla okunamazsa migrasyona düşülmemeli, dosyaya dokunulmamalı.
func TestLoadOrMigrate_UnreadableAccountsFile_NoMigrationNoOverwrite(t *testing.T) {
	cases := map[string]func(t *testing.T, accFile string) []byte{
		"is_directory": func(t *testing.T, accFile string) []byte {
			if err := os.Mkdir(accFile, 0700); err != nil {
				t.Fatal(err)
			}
			return nil
		},
		"permission_denied": func(t *testing.T, accFile string) []byte {
			skipIfNoPermEnforcement(t)
			content := []byte(`[{"id":"acc_9","email":"x@y.z","token_path":"tokens/token_acc_9.json","is_default":true}]`)
			if err := os.WriteFile(accFile, content, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(accFile, 0000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(accFile, 0600) })
			return content
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			exeDir, _, _ := isolateHooks(t)
			accFile := filepath.Join(exeDir, "accounts.json")
			content := setup(t, accFile)
			legacyDefault := filepath.Join(exeDir, "tokens", "token_default.json")
			writeExpiredToken(t, legacyDefault)

			var mu sync.Mutex
			var logs []string
			mgr := newTestManager(accFile, &logs, &mu)
			mgr.loadOrMigrate()

			if accs := mgr.GetAccounts(); len(accs) != 0 {
				t.Errorf("profiller boş başlamalıydı: %+v", accs)
			}
			if _, err := os.Stat(legacyDefault); err != nil {
				t.Errorf("legacy token taşınmamalıydı: %v", err)
			}
			if content != nil {
				_ = os.Chmod(accFile, 0600)
				if b, err := os.ReadFile(accFile); err != nil || !bytes.Equal(b, content) {
					t.Errorf("accounts.json değişmemeliydi: %q %v", b, err)
				}
			}
			if matches, _ := filepath.Glob(accFile + ".corrupt-*"); len(matches) != 0 {
				t.Errorf("okuma hatasında dosya yeniden adlandırılmamalıydı: %v", matches)
			}
			if !hasLogLevel(&mu, logs, "ERROR") {
				t.Errorf("ERROR log bekleniyordu: %v", logs)
			}
		})
	}
}

// RefreshQuota: önbellekte servis var ama profil yoksa panik yerine hata dönmeli.
func TestRefreshQuota_MissingProfileReturnsError(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"storageQuota":{"limit":"10","usage":"5"}}`)
	}))
	defer api.Close()
	srv, err := drive.NewService(context.Background(), option.WithHTTPClient(api.Client()), option.WithEndpoint(api.URL+"/"))
	if err != nil {
		t.Fatal(err)
	}
	mgr := &AccountManager{
		filePath: filepath.Join(t.TempDir(), "accounts.json"),
		services: map[string]*drive.Service{"acc_ghost": srv},
		profiles: []GDriveAccountProfile{{ID: "acc_other", IsDefault: true, TokenPath: "tokens/token_acc_other.json"}},
	}
	noPanic(t, "RefreshQuota(profil yok)", func() {
		if _, err := mgr.RefreshQuota(context.Background(), "acc_ghost"); err == nil {
			t.Fatal("profil bulunamadığında hata bekleniyordu")
		}
	})
}
