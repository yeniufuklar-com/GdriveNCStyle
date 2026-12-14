package gdrive

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/fsutil"
	"gdrive_mirror_wails/pkg/i18n"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/gmail/v1"
	"google.golang.org/api/option"
)

// Package-internal hooks so tests can isolate the filesystem location,
// avoid launching a real browser and fake the interactive OAuth web flow.
var (
	dataDir          = appdir.Dir
	legacyLookups    = appdir.LegacyLookups
	openBrowserFunc  = openBrowser
	tokenFromWebFunc = getTokenFromWeb
)

// GetCredentialsFilePath returns credentials.json in the application data
// directory. In the exe-dir layout, existing copies in the working directory
// and in ./build/bin (developer runs) are still honoured when the data
// directory has none; in the user-config layout only the data dir is used.
func GetCredentialsFilePath() string {
	p := filepath.Join(dataDir(), "credentials.json")
	if _, err := os.Stat(p); err == nil || !legacyLookups() {
		return p
	}
	if _, err := os.Stat("credentials.json"); err == nil {
		return "credentials.json"
	}
	binP := filepath.Join("build", "bin", "credentials.json")
	if _, err := os.Stat(binP); err == nil {
		return binP
	}
	return p
}

// CheckCredentialsExist returns true if a valid credentials.json file exists and is parseable.
func CheckCredentialsExist() bool {
	credFile := GetCredentialsFilePath()
	data, err := os.ReadFile(credFile)
	if err != nil || len(data) == 0 {
		return false
	}
	_, err = google.ConfigFromJSON(data, drive.DriveScope)
	return err == nil
}

// ValidateCredentialsData verifies that the provided byte slice is a valid Google OAuth Client configuration.
func ValidateCredentialsData(data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("dosya içeriği boş")
	}
	_, err := google.ConfigFromJSON(data, drive.DriveScope)
	if err != nil {
		return fmt.Errorf("geçersiz Google OAuth credentials.json formatı: %w", err)
	}
	return nil
}

// ValidateAndSaveCredentials validates the provided data and saves it to the credentials.json path.
func ValidateAndSaveCredentials(data []byte) (string, error) {
	if err := ValidateCredentialsData(data); err != nil {
		return "", err
	}
	targetPath := GetCredentialsFilePath()
	if !legacyLookups() {
		// User-config layout: never write outside the data directory.
		targetPath = filepath.Join(dataDir(), "credentials.json")
	}
	// Atomic write (temp file + rename) so an interrupted import never leaves a
	// truncated credentials.json. Known trade-offs vs. a plain write:
	//  - the directory must be writable, even if the existing file itself is;
	//  - on Windows the rename can fail while another process (antivirus,
	//    editor) holds the existing file open;
	//  - a symlinked credentials.json is replaced by a regular file.
	if err := fsutil.WriteFileAtomic(targetPath, data, 0600); err != nil {
		return "", fmt.Errorf("credentials.json kaydedilemedi (%s): %w", targetPath, err)
	}
	return targetPath, nil
}

// ResolveTokenPath resolves a token file path across platforms and network shares.
func ResolveTokenPath(tokenFile string) string {
	tokenFile = strings.TrimSpace(tokenFile)
	if tokenFile == "" {
		return GetTokenFilePath()
	}

	legacy := legacyLookups()

	// 1. If the path exists as-is, return it. A relative path is resolved
	// against the working directory, which is only trusted in the exe-dir
	// layout.
	if legacy && !filepath.IsAbs(tokenFile) {
		// Only the canonical stored forms "tokens/<base>" and "<base>" prefer
		// the data directory, so a stray tokens/ folder in the cwd cannot
		// shadow the real token. Any other relative path (e.g.
		// "other/tokens/x.json") is an explicit location and keeps the
		// cwd-relative lookup below.
		clean := path.Clean(strings.ReplaceAll(tokenFile, "\\", "/"))
		base := path.Base(clean)
		if clean == base || clean == "tokens/"+base {
			dataCandidate := filepath.Join(dataDir(), "tokens", base)
			if _, err := os.Stat(dataCandidate); err == nil {
				return dataCandidate
			}
		}
	}
	if legacy || filepath.IsAbs(tokenFile) {
		if _, err := os.Stat(tokenFile); err == nil {
			return tokenFile
		}
	}

	// 2. Normalize path separators (convert Windows backslashes)
	clean := strings.ReplaceAll(tokenFile, "\\", "/")
	fileName := path.Base(clean)

	// 3. Check in tokens dir of the application data directory
	baseDir := dataDir()

	candidate := filepath.Join(baseDir, "tokens", fileName)
	if _, err := os.Stat(candidate); err == nil {
		return candidate
	}

	if legacy {
		// 4. Check relative to working directory
		relCandidate := filepath.Join("tokens", fileName)
		if _, err := os.Stat(relCandidate); err == nil {
			return relCandidate
		}

		// 5. Check in build/bin/tokens (dev mode)
		devCandidate := filepath.Join("build", "bin", "tokens", fileName)
		if _, err := os.Stat(devCandidate); err == nil {
			return devCandidate
		}
	}

	// 6. Check in base directory directly
	rootCandidate := filepath.Join(baseDir, fileName)
	if _, err := os.Stat(rootCandidate); err == nil {
		return rootCandidate
	}

	return candidate
}

func GetTokenFilePath() string {
	baseDir := dataDir()

	// 1. Try to read accounts.json and find the default profile
	accFile := GetAccountsFilePath()
	if data, err := os.ReadFile(accFile); err == nil {
		var profs []GDriveAccountProfile
		if err := json.Unmarshal(data, &profs); err == nil && len(profs) > 0 {
			for _, p := range profs {
				if p.IsDefault && p.TokenPath != "" {
					resolved := ResolveTokenPath(p.TokenPath)
					if _, err := os.Stat(resolved); err == nil {
						return resolved
					}
				}
			}
			if profs[0].TokenPath != "" {
				resolved := ResolveTokenPath(profs[0].TokenPath)
				if _, err := os.Stat(resolved); err == nil {
					return resolved
				}
			}
		}
	}

	// 2. Scan tokens/ directory for any token_acc_*.json
	tokensDir := GetTokensDirPath()
	if entries, err := os.ReadDir(tokensDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasPrefix(e.Name(), "token_acc_") && strings.HasSuffix(e.Name(), ".json") {
				return filepath.Join(tokensDir, e.Name())
			}
		}
	}

	// 3. Fallback: check tokens/token_default.json or token.json if still lingering
	legacyDefault := filepath.Join(tokensDir, "token_default.json")
	if _, err := os.Stat(legacyDefault); err == nil {
		return legacyDefault
	}
	legacyRoot := filepath.Join(baseDir, "token.json")
	if _, err := os.Stat(legacyRoot); err == nil {
		return legacyRoot
	}

	return filepath.Join(tokensDir, fmt.Sprintf("token_acc_%d.json", time.Now().UnixMilli()))
}

func RemoveTokenFile() error {
	return os.Remove(GetTokenFilePath())
}

var OAuthScopes = []string{
	drive.DriveScope,
	gmail.GmailModifyScope,
}

// GetDriveService loads credentials and returns an authenticated Drive v3 service with Read & Write scopes.
func GetDriveService(ctx context.Context, logger func(string, string)) (*drive.Service, error) {
	return GetDriveServiceWithTokenFile(ctx, GetTokenFilePath(), logger)
}

// GetDriveServiceWithTokenFile loads credentials and returns an authenticated Drive v3 service using a specific token file.
func GetDriveServiceWithTokenFile(ctx context.Context, tokenFile string, logger func(string, string)) (*drive.Service, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tokenFile = ResolveTokenPath(tokenFile)
	credFile := GetCredentialsFilePath()
	if logger != nil {
		logger("DEBUG", i18n.Tf("log_auth_001", "Kimlik doğrulama başlatıldı. İstemci dosyası okunuyor: %s (Token: %s)", credFile, tokenFile))
	}

	credBytes, err := os.ReadFile(credFile)
	if err != nil {
		if logger != nil {
			logger("ERROR", i18n.Tf("log_auth_002", "credentials.json okunurken hata: %v", err))
		}
		return nil, fmt.Errorf("credentials.json bulunamadı veya okunamadı (%s): %w", credFile, err)
	}

	config, err := google.ConfigFromJSON(credBytes, OAuthScopes...)
	if err != nil {
		return nil, fmt.Errorf("OAuth config oluşturulamadı: %w", err)
	}

	client, err := getClientForTokenFile(ctx, config, tokenFile, logger)
	if err != nil {
		return nil, err
	}

	srv, err := drive.NewService(ctx, option.WithHTTPClient(client))
	if err != nil {
		return nil, fmt.Errorf("Drive servisi oluşturulamadı: %w", err)
	}
	// WP2: engines holding only the service find the account's shared state.
	BindServiceThrottle(srv, clientThrottle(client))

	if logger != nil {
		logger("INFO", i18n.Tf("log_auth_003", "Google Drive servisi başarıyla doğrulandı ve başlatıldı (%s).", filepath.Base(tokenFile)))
	}

	return srv, nil
}

func newHighThroughputTransport() *http.Transport {
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.MaxIdleConns = 128
	base.MaxIdleConnsPerHost = 64
	base.MaxConnsPerHost = 0
	base.IdleConnTimeout = 90 * time.Second
	base.WriteBufferSize = 256 * 1024
	base.ReadBufferSize = 256 * 1024
	return base
}

// AuthorizeNewAccount explicitly starts an OAuth flow to authenticate a new account and saves the token to destTokenFile.
func AuthorizeNewAccount(ctx context.Context, destTokenFile string, logger func(string, string)) (*drive.Service, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	credFile := GetCredentialsFilePath()
	credBytes, err := os.ReadFile(credFile)
	if err != nil {
		return nil, fmt.Errorf("credentials.json bulunamadı (%s): %w", credFile, err)
	}

	config, err := google.ConfigFromJSON(credBytes, OAuthScopes...)
	if err != nil {
		return nil, fmt.Errorf("OAuth config oluşturulamadı: %w", err)
	}

	if logger != nil {
		logger("INFO", i18n.T("log_auth_004", "Yeni Google Hesabı yetkilendirmesi için tarayıcı açılıyor..."))
	}

	tok, err := tokenFromWebFunc(config, logger)
	if err != nil {
		return nil, err
	}

	if err := saveToken(destTokenFile, tok); err != nil {
		return nil, fmt.Errorf("yeni token kaydedilemedi (%s): %w", destTokenFile, err)
	}

	ctx = context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Transport: newHighThroughputTransport()})
	client := config.Client(ctx, tok)
	bt := NewBackoffTransport(client.Transport, logger)
	bt.Throttle = ThrottleForTokenFile(destTokenFile)
	client.Transport = bt

	srv, err := drive.NewService(ctx, option.WithHTTPClient(client))
	if err != nil {
		return nil, err
	}
	BindServiceThrottle(srv, bt.Throttle)
	return srv, nil
}

// GetGmailService loads credentials and returns an authenticated Gmail v1 service.
func GetGmailService(ctx context.Context, logger func(string, string)) (*gmail.Service, error) {
	return GetGmailServiceWithTokenFile(ctx, GetTokenFilePath(), logger)
}

// GetGmailServiceWithTokenFile loads credentials and returns an authenticated Gmail v1 service using a specific token file.
func GetGmailServiceWithTokenFile(ctx context.Context, tokenFile string, logger func(string, string)) (*gmail.Service, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tokenFile = ResolveTokenPath(tokenFile)
	credFile := GetCredentialsFilePath()
	credBytes, err := os.ReadFile(credFile)
	if err != nil {
		return nil, fmt.Errorf("credentials.json bulunamadı veya okunamadı (%s): %w", credFile, err)
	}

	config, err := google.ConfigFromJSON(credBytes, OAuthScopes...)
	if err != nil {
		return nil, fmt.Errorf("OAuth config oluşturulamadı: %w", err)
	}

	client, err := getClientForTokenFile(ctx, config, tokenFile, logger)
	if err != nil {
		return nil, err
	}
	// Gmail quotas are separate from Drive's: a Gmail rate limit must not
	// pause the account's Drive transfers (own throttle per account).
	setClientThrottle(client, gmailThrottleFor(tokenFile))

	srv, err := gmail.NewService(ctx, option.WithHTTPClient(client))
	if err != nil {
		return nil, fmt.Errorf("Gmail servisi oluşturulamadı: %w", err)
	}

	if logger != nil {
		logger("INFO", i18n.Tf("log_auth_005", "Gmail servisi başarıyla doğrulandı ve başlatıldı (%s).", filepath.Base(tokenFile)))
	}

	return srv, nil
}

func getClient(ctx context.Context, config *oauth2.Config, logger func(string, string)) (*http.Client, error) {
	return getClientForTokenFile(ctx, config, GetTokenFilePath(), logger)
}

// isDefinitiveTokenRejection reports whether a token refresh error proves that
// the stored token itself can never work again. Only RFC 6749 "invalid_grant"
// (revoked / expired refresh token) qualifies. Everything else — network
// failures, timeouts, 5xx, and client/configuration errors such as
// invalid_client or invalid_request (a credentials.json problem) — must never
// cause the token to be discarded, since deleting it is irreversible.
func isDefinitiveTokenRejection(err error) bool {
	var rErr *oauth2.RetrieveError
	if !errors.As(err, &rErr) || rErr == nil {
		return false
	}
	return rErr.ErrorCode == "invalid_grant"
}

// IsDefinitiveTokenRejection is the exported form of isDefinitiveTokenRejection
// for callers outside the package (e.g. the App's invalid_grant recovery). It
// is true only for an *oauth2.RetrieveError with ErrorCode "invalid_grant"
// coming from the token endpoint (also when wrapped, e.g. in *url.Error); a
// mere "invalid_grant" substring in an API error body, a URL or a search
// query never qualifies.
func IsDefinitiveTokenRejection(err error) bool {
	return isDefinitiveTokenRejection(err)
}

func getClientForTokenFile(ctx context.Context, config *oauth2.Config, tokenFile string, logger func(string, string)) (*http.Client, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Transport: newHighThroughputTransport()})
	tokenFile = ResolveTokenPath(tokenFile)
	tok, err := tokenFromFile(tokenFile)
	if err == nil && tok != nil {
		// Test token validity & refresh token source to catch insufficient scope / invalid grant early
		ts := config.TokenSource(ctx, tok)
		refreshedTok, refreshErr := ts.Token()
		if refreshErr != nil {
			if !isDefinitiveTokenRejection(refreshErr) {
				// Transient failure (offline, timeout, 5xx...): keep the token
				// untouched and do not start an interactive browser flow.
				if logger != nil {
					logger("WARNING", i18n.Tf("log_auth_006", "OAuth token yenilenemedi (ağ, sunucu veya istemci yapılandırma hatası); token korunuyor (%s): %v", filepath.Base(tokenFile), refreshErr))
				}
				return nil, fmt.Errorf("OAuth token yenilenemedi (ağ, sunucu veya istemci yapılandırma hatası; token korundu): %w", refreshErr)
			}
			if logger != nil {
				logger("WARNING", i18n.Tf("log_auth_007", "Mevcut OAuth token geçersiz veya iptal edilmiş (%v). Yenileniyor...", refreshErr))
			}
			_ = os.Remove(tokenFile)
			tok = nil
		} else {
			if refreshedTok.AccessToken != tok.AccessToken {
				_ = saveToken(tokenFile, refreshedTok)
				if logger != nil {
					logger("DEBUG", i18n.Tf("log_auth_008", "Yenilenen OAuth erişim token'ı kaydedildi: %s", tokenFile))
				}
			}
			tok = refreshedTok
		}
	}

	if tok == nil {
		if logger != nil {
			logger("INFO", i18n.T("log_auth_009", "Google Drive Okuma ve Yazma yetkisi için yeni OAuth oturumu açılıyor, lütfen tarayıcıda izin verin..."))
		}
		var err error
		tok, err = tokenFromWebFunc(config, logger)
		if err != nil {
			return nil, err
		}
		if err := saveToken(tokenFile, tok); err != nil && logger != nil {
			logger("WARNING", i18n.Tf("log_auth_010", "Token kaydedilemedi: %v", err))
		} else if logger != nil {
			logger("DEBUG", i18n.Tf("log_auth_011", "Yeni Okuma/Yazma OAuth token kaydedildi: %s", tokenFile))
		}
	}
	client := config.Client(ctx, tok)
	bt := NewBackoffTransport(client.Transport, logger)
	// WP2: one shared rate-limit state per account (= token file).
	bt.Throttle = ThrottleForTokenFile(tokenFile)
	client.Transport = bt
	return client, nil
}

// gmailThrottleKeySuffix separates an account's Gmail throttle from its Drive
// throttle (separate API quotas).
const gmailThrottleKeySuffix = "#gmail"

func gmailThrottleFor(tokenFile string) *AccountThrottle {
	key := TokenThrottleKey(tokenFile)
	if key == "" {
		return nil
	}
	return DefaultThrottles.For(key + gmailThrottleKeySuffix)
}

// clientThrottle returns the account throttle of a client built by
// getClientForTokenFile (nil otherwise).
func clientThrottle(c *http.Client) *AccountThrottle {
	if c == nil {
		return nil
	}
	if bt, ok := c.Transport.(*BackoffTransport); ok && bt != nil {
		return bt.Throttle
	}
	return nil
}

func setClientThrottle(c *http.Client, th *AccountThrottle) {
	if c == nil {
		return
	}
	if bt, ok := c.Transport.(*BackoffTransport); ok && bt != nil {
		bt.Throttle = th
	}
}

func getTokenFromWeb(config *oauth2.Config, logger func(string, string)) (*oauth2.Token, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("OAuth dinleme portu açılamadı: %w", err)
	}
	defer listener.Close()

	port := listener.Addr().(*net.TCPAddr).Port
	config.RedirectURL = fmt.Sprintf("http://127.0.0.1:%d", port)

	stateBytes := make([]byte, 32)
	if _, err := rand.Read(stateBytes); err != nil {
		return nil, fmt.Errorf("OAuth state token oluşturulamadı: %w", err)
	}
	expectedState := base64.RawURLEncoding.EncodeToString(stateBytes)

	authURL := config.AuthCodeURL(expectedState, oauth2.AccessTypeOffline, oauth2.ApprovalForce)

	codeChan := make(chan string, 1)
	errChan := make(chan error, 1)

	server := &http.Server{
		Handler:           newOAuthCallbackHandler(expectedState, codeChan, errChan),
		ReadHeaderTimeout: 10 * time.Second,
	}
	shutdown := func() {
		sdCtx, sdCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer sdCancel()
		_ = server.Shutdown(sdCtx)
	}

	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			select {
			case errChan <- err:
			default:
			}
		}
	}()

	if logger != nil {
		logger("DEBUG", i18n.Tf("log_auth_012", "Tarayıcı açılıyor (Port: %d): %s", port, authURL))
	}
	openBrowserFunc(authURL)

	timeoutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	timeoutCtx = context.WithValue(timeoutCtx, oauth2.HTTPClient, &http.Client{Transport: newHighThroughputTransport()})

	var code string
	select {
	case code = <-codeChan:
		if logger != nil {
			logger("DEBUG", i18n.T("log_auth_013", "OAuth doğrulama kodu başarıyla yakalandı."))
		}
	case err := <-errChan:
		shutdown()
		return nil, err
	case <-timeoutCtx.Done():
		shutdown()
		if logger != nil {
			logger("WARNING", i18n.T("log_auth_014", "OAuth tarayıcı yetkilendirme işlemi zaman aşımına uğradı (3 dakika)."))
		}
		return nil, fmt.Errorf("OAuth tarayıcı yetkilendirme işlemi zaman aşımına uğradı (3 dakika)")
	}

	shutdown()
	return config.Exchange(timeoutCtx, code)
}

// newOAuthCallbackHandler builds the loopback redirect handler for the OAuth
// flow. Only "/" is served; any other path gets 404. Requests without the
// expected state get 400 but never abort the flow, so an unrelated local
// process cannot cancel or hijack the login. Channel sends are non-blocking so
// duplicate callbacks can never wedge a handler (and thus server.Shutdown).
func newOAuthCallbackHandler(expectedState string, codeChan chan<- string, errChan chan<- error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path != "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")

		incomingState := r.URL.Query().Get("state")
		if incomingState == "" || subtle.ConstantTimeCompare([]byte(incomingState), []byte(expectedState)) != 1 {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintln(w, "<html><body><h2>Hata: Geçersiz veya yetkisiz OAuth state doğrulaması! (CSRF koruması engellendi)</h2></body></html>")
			return
		}

		code := r.URL.Query().Get("code")
		if code != "" {
			fmt.Fprintln(w, "<html><body><h2>Google Drive Okuma & Yazma Yetkilendirmesi Başarılı! Bu pencereyi kapatabilirsiniz.</h2></body></html>")
			select {
			case codeChan <- code:
			default:
			}
			return
		}

		errDesc := r.URL.Query().Get("error")
		if errDesc == "" {
			errDesc = "Kod alınamadı"
		}
		fmt.Fprintf(w, "<html><body><h2>Hata: %s</h2></body></html>\n", html.EscapeString(errDesc))
		select {
		case errChan <- fmt.Errorf("yetkilendirme hatası: %s", errDesc):
		default:
		}
	})
}

func openBrowser(url string) {
	var err error
	switch runtime.GOOS {
	case "windows":
		err = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		err = exec.Command("open", url).Start()
	default:
		err = exec.Command("xdg-open", url).Start()
	}
	_ = err
}

func tokenFromFile(file string) (*oauth2.Token, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	tok := &oauth2.Token{}
	err = json.NewDecoder(f).Decode(tok)
	return tok, err
}

func saveToken(path string, token *oauth2.Token) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0700)
	}
	data, err := json.Marshal(token)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return fsutil.WriteFileAtomic(path, data, 0600)
}
