package dropbox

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
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/fsutil"
	"golang.org/x/oauth2"
)

// OAuth endpoints; tests replace them.
var (
	oauthAuthURL  = "https://www.dropbox.com/oauth2/authorize"
	oauthTokenURL = "https://api.dropboxapi.com/oauth2/token"
)

// appKeyHint follows authorization errors that a wrong app key can cause.
const appKeyHint = "hesap başka bir Dropbox App Key ile bağlanmış olabilir; Yardım > Dropbox Kurulumu ekranından App Key'i kontrol edin"

func oauthConfig(mode AccessMode) (*oauth2.Config, error) {
	key, err := AppKeyForMode(mode)
	if err != nil {
		return nil, err
	}
	return oauthConfigWithKey(key), nil
}

func oauthConfigWithKey(key string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:    key,
		Scopes:      OAuthScopes,
		RedirectURL: OAuthRedirectURL,
		Endpoint: oauth2.Endpoint{
			AuthURL:  oauthAuthURL,
			TokenURL: oauthTokenURL,
			// Dropbox expects client_id in the form body for public/PKCE clients.
			AuthStyle: oauth2.AuthStyleInParams,
		},
	}
}

// exchangeCode trades the authorization code for a token with a refresh token.
func exchangeCode(config *oauth2.Config, code, verifier string) (*oauth2.Token, error) {
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{
		Transport: oauthHTTPTransport(),
		Timeout:   30 * time.Second,
	})
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	tok, err := config.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return nil, fmt.Errorf("Dropbox yetkilendirme kodu değiştirilemedi: %w", mapTokenError(err))
	}
	if strings.TrimSpace(tok.RefreshToken) == "" {
		return nil, fmt.Errorf("Dropbox yenileme token'ı alınamadı; uygulamanın offline erişim izni etkin olmalı")
	}
	return tok, nil
}

// redactedAuthURL hides the app key before the URL is logged.
func redactedAuthURL(authURL, appKey string) string {
	return strings.ReplaceAll(authURL, "client_id="+url.QueryEscape(appKey), "client_id=***")
}

func oauthHTTPTransport() *http.Transport {
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		return base.Clone()
	}
	return &http.Transport{}
}

// AuthorizeNewAccount runs the browser OAuth 2.0 PKCE flow for mode with
// appKey and returns the resulting token. The token includes a refresh token because offline access
// is requested.
func AuthorizeNewAccount(ctx context.Context, mode AccessMode, appKey string, logger func(string, string)) (*oauth2.Token, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	config := oauthConfigWithKey(appKey)
	listener, err := net.Listen("tcp", "127.0.0.1:53682")
	if err != nil {
		return nil, fmt.Errorf("Dropbox OAuth dinleme portu açılamadı (127.0.0.1:53682): %w", err)
	}
	defer listener.Close()

	stateBytes := make([]byte, 32)
	if _, err := rand.Read(stateBytes); err != nil {
		return nil, fmt.Errorf("Dropbox OAuth state üretilemedi: %w", err)
	}
	expectedState := base64.RawURLEncoding.EncodeToString(stateBytes)
	verifier := oauth2.GenerateVerifier()
	authURL := config.AuthCodeURL(
		expectedState,
		oauth2.SetAuthURLParam("token_access_type", "offline"),
		oauth2.S256ChallengeOption(verifier),
	)

	codeChan := make(chan string, 1)
	errChan := make(chan error, 1)
	server := &http.Server{
		Handler:           newDropboxOAuthCallbackHandler(expectedState, codeChan, errChan),
		ReadHeaderTimeout: 10 * time.Second,
	}
	shutdown := func() {
		sdCtx, sdCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer sdCancel()
		_ = server.Shutdown(sdCtx)
	}
	go func() {
		if serveErr := server.Serve(listener); serveErr != nil && serveErr != http.ErrServerClosed {
			select {
			case errChan <- serveErr:
			default:
			}
		}
	}()

	if logger != nil {
		logger("DEBUG", fmt.Sprintf("Dropbox OAuth tarayıcısı açılıyor (mod: %s): %s", mode, redactedAuthURL(authURL, appKey)))
	}
	openDropboxBrowser(authURL)

	waitCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	var code string
	select {
	case code = <-codeChan:
	case err = <-errChan:
		shutdown()
		return nil, err
	case <-waitCtx.Done():
		shutdown()
		if errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("Dropbox tarayıcı yetkilendirme işlemi zaman aşımına uğradı (3 dakika); Dropbox sayfasında hata gördüyseniz Yardım > Dropbox Kurulumu ekranından App Key'i ve yönlendirme adresini kontrol edin")
		}
		return nil, waitCtx.Err()
	}
	shutdown()

	return exchangeCode(config, code, verifier)
}

func newDropboxOAuthCallbackHandler(expectedState string, codeChan chan<- string, errChan chan<- error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != oauthCallbackPath {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		incomingState := r.URL.Query().Get("state")
		if incomingState == "" || subtle.ConstantTimeCompare([]byte(incomingState), []byte(expectedState)) != 1 {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintln(w, "<html><body><h2>Hata: Geçersiz Dropbox OAuth state doğrulaması.</h2></body></html>")
			return
		}
		if code := r.URL.Query().Get("code"); code != "" {
			fmt.Fprintln(w, "<html><body><h2>Dropbox yetkilendirmesi başarılı! Bu pencereyi kapatabilirsiniz.</h2></body></html>")
			select {
			case codeChan <- code:
			default:
			}
			return
		}
		desc := r.URL.Query().Get("error_description")
		if desc == "" {
			desc = r.URL.Query().Get("error")
		}
		if desc == "" {
			desc = "yetkilendirme kodu alınamadı"
		}
		fmt.Fprintf(w, "<html><body><h2>Hata: %s</h2></body></html>\n", html.EscapeString(desc))
		select {
		case errChan <- fmt.Errorf("Dropbox yetkilendirme hatası: %s", desc):
		default:
		}
	})
}

func openDropboxBrowser(target string) {
	var err error
	switch runtime.GOOS {
	case "windows":
		err = exec.Command("rundll32", "url.dll,FileProtocolHandler", target).Start()
	case "darwin":
		err = exec.Command("open", target).Start()
	default:
		err = exec.Command("xdg-open", target).Start()
	}
	_ = err
}

// SaveToken stores an OAuth token atomically with owner-only permissions.
func SaveToken(path string, token *oauth2.Token) error {
	if token == nil {
		return errors.New("Dropbox token boş olamaz")
	}
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o700)
	}
	data, err := json.Marshal(token)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return fsutil.WriteFileAtomic(path, data, 0o600)
}

// LoadToken reads a Dropbox OAuth token file.
func LoadToken(path string) (*oauth2.Token, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var tok oauth2.Token
	if err := json.Unmarshal(data, &tok); err != nil {
		return nil, err
	}
	return &tok, nil
}

func cloneOAuthToken(t *oauth2.Token) *oauth2.Token {
	if t == nil {
		return nil
	}
	cp := *t
	return &cp
}

var tokenSaveMu sync.Mutex

type savingTokenSource struct {
	mu        sync.Mutex
	inner     oauth2.TokenSource
	tokenFile string
	last      *oauth2.Token
	logger    func(string, string)
	// onRefresh runs after Dropbox issued a new access token, which proves
	// that the app key matches the refresh token.
	onRefresh func()
}

func (s *savingTokenSource) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tok, err := s.inner.Token()
	if err != nil {
		return nil, err
	}
	changed := s.last == nil ||
		s.last.AccessToken != tok.AccessToken ||
		s.last.RefreshToken != tok.RefreshToken ||
		!s.last.Expiry.Equal(tok.Expiry)
	if changed {
		tokenSaveMu.Lock()
		saveErr := SaveToken(s.tokenFile, tok)
		tokenSaveMu.Unlock()
		if saveErr != nil && s.logger != nil {
			s.logger("WARNING", fmt.Sprintf("Dropbox token güncellenemedi: %v", saveErr))
		}
		refreshed := s.last != nil && s.last.AccessToken != tok.AccessToken
		s.last = cloneOAuthToken(tok)
		if refreshed && s.onRefresh != nil {
			s.onRefresh()
		}
	}
	return tok, nil
}

func mapTokenError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrAuth) || errors.Is(err, ErrNotConfigured) {
		return err
	}
	var retrieveErr *oauth2.RetrieveError
	if errors.As(err, &retrieveErr) {
		// Dropbox may append a description to the error code.
		if retrieveErr.ErrorCode == "invalid_grant" || strings.HasPrefix(retrieveErr.ErrorCode, "invalid_client") ||
			retrieveErr.Response != nil && retrieveErr.Response.StatusCode == 401 {
			return fmt.Errorf("%w: %s: %v", ErrAuth, appKeyHint, err)
		}
	}
	return err
}

// NewClientForTokenFile loads and refreshes a stored Dropbox token and returns
// an authenticated API client. Refreshed tokens are written back atomically.
func NewClientForTokenFile(ctx context.Context, mode AccessMode, tokenFile string, logger func(string, string)) (*Client, error) {
	key, err := AppKeyForMode(mode)
	if err != nil {
		return nil, err
	}
	return newTokenClient(key, tokenFile, logger, nil)
}

// newTokenClient is NewClientForTokenFile for a known app key; onRefresh (may
// be nil) runs after every successful token refresh.
func newTokenClient(appKey, tokenFile string, logger func(string, string), onRefresh func()) (*Client, error) {
	config := oauthConfigWithKey(appKey)
	tok, err := LoadToken(tokenFile)
	if err != nil {
		return nil, fmt.Errorf("Dropbox oturumu okunamadı (%s): %w", filepath.Base(tokenFile), err)
	}
	base := oauthHTTPTransport()
	tokenCtx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{
		Transport: base,
		Timeout:   30 * time.Second,
	})
	inner := config.TokenSource(tokenCtx, tok)
	source := &savingTokenSource{
		inner:     inner,
		tokenFile: tokenFile,
		last:      cloneOAuthToken(tok),
		logger:    logger,
		onRefresh: onRefresh,
	}
	if _, err := source.Token(); err != nil {
		return nil, fmt.Errorf("Dropbox oturumu doğrulanamadı: %w", mapTokenError(err))
	}
	httpClient := &http.Client{
		Transport: &oauth2.Transport{Source: source, Base: base},
	}
	return NewClient(ClientOptions{HTTPClient: httpClient, Logger: logger}), nil
}
