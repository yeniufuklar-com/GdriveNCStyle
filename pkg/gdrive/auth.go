package gdrive

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/gmail/v1"
	"google.golang.org/api/option"
)

func GetCredentialsFilePath() string {
	exe, err := os.Executable()
	if err == nil {
		p := filepath.Join(filepath.Dir(exe), "credentials.json")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if _, err := os.Stat("credentials.json"); err == nil {
		return "credentials.json"
	}
	binP := filepath.Join("build", "bin", "credentials.json")
	if _, err := os.Stat(binP); err == nil {
		return binP
	}
	if err == nil {
		return filepath.Join(filepath.Dir(exe), "credentials.json")
	}
	return "credentials.json"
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
	if err := os.WriteFile(targetPath, data, 0600); err != nil {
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

	// 1. If the path exists as-is, return it
	if _, err := os.Stat(tokenFile); err == nil {
		return tokenFile
	}

	// 2. Normalize path separators (convert Windows backslashes)
	clean := strings.ReplaceAll(tokenFile, "\\", "/")
	fileName := path.Base(clean)

	// 3. Check in tokens dir relative to executable
	exe, err := os.Executable()
	baseDir := "."
	if err == nil {
		baseDir = filepath.Dir(exe)
	}

	candidate := filepath.Join(baseDir, "tokens", fileName)
	if _, err := os.Stat(candidate); err == nil {
		return candidate
	}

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

	// 6. Check in base directory directly
	rootCandidate := filepath.Join(baseDir, fileName)
	if _, err := os.Stat(rootCandidate); err == nil {
		return rootCandidate
	}

	return candidate
}

func GetTokenFilePath() string {
	exe, err := os.Executable()
	baseDir := "."
	if err == nil {
		baseDir = filepath.Dir(exe)
	}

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
	tokenFile = ResolveTokenPath(tokenFile)
	credFile := GetCredentialsFilePath()
	if logger != nil {
		logger("DEBUG", fmt.Sprintf("Kimlik doğrulama başlatıldı. İstemci dosyası okunuyor: %s (Token: %s)", credFile, tokenFile))
	}

	credBytes, err := os.ReadFile(credFile)
	if err != nil {
		if logger != nil {
			logger("ERROR", fmt.Sprintf("credentials.json okunurken hata: %v", err))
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

	if logger != nil {
		logger("INFO", fmt.Sprintf("Google Drive servisi başarıyla doğrulandı ve başlatıldı (%s).", filepath.Base(tokenFile)))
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
		logger("INFO", "Yeni Google Hesabı yetkilendirmesi için tarayıcı açılıyor...")
	}

	tok, err := getTokenFromWeb(config, logger)
	if err != nil {
		return nil, err
	}

	if err := saveToken(destTokenFile, tok); err != nil {
		return nil, fmt.Errorf("yeni token kaydedilemedi (%s): %w", destTokenFile, err)
	}

	ctx = context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Transport: newHighThroughputTransport()})
	client := config.Client(ctx, tok)
	client.Transport = NewBackoffTransport(client.Transport, logger)

	return drive.NewService(ctx, option.WithHTTPClient(client))
}


// GetGmailService loads credentials and returns an authenticated Gmail v1 service.
func GetGmailService(ctx context.Context, logger func(string, string)) (*gmail.Service, error) {
	return GetGmailServiceWithTokenFile(ctx, GetTokenFilePath(), logger)
}

// GetGmailServiceWithTokenFile loads credentials and returns an authenticated Gmail v1 service using a specific token file.
func GetGmailServiceWithTokenFile(ctx context.Context, tokenFile string, logger func(string, string)) (*gmail.Service, error) {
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

	srv, err := gmail.NewService(ctx, option.WithHTTPClient(client))
	if err != nil {
		return nil, fmt.Errorf("Gmail servisi oluşturulamadı: %w", err)
	}

	if logger != nil {
		logger("INFO", fmt.Sprintf("Gmail servisi başarıyla doğrulandı ve başlatıldı (%s).", filepath.Base(tokenFile)))
	}

	return srv, nil
}

func getClient(ctx context.Context, config *oauth2.Config, logger func(string, string)) (*http.Client, error) {
	return getClientForTokenFile(ctx, config, GetTokenFilePath(), logger)
}

func getClientForTokenFile(ctx context.Context, config *oauth2.Config, tokenFile string, logger func(string, string)) (*http.Client, error) {
	ctx = context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Transport: newHighThroughputTransport()})
	tokenFile = ResolveTokenPath(tokenFile)
	tok, err := tokenFromFile(tokenFile)
	if err == nil && tok != nil {
		// Test token validity & refresh token source to catch insufficient scope / invalid grant early
		ts := config.TokenSource(ctx, tok)
		refreshedTok, refreshErr := ts.Token()
		if refreshErr != nil {
			if logger != nil {
				logger("WARNING", fmt.Sprintf("Mevcut OAuth token yetkisi yetersiz veya süresi dolmuş (%v). Yenileniyor...", refreshErr))
			}
			_ = os.Remove(tokenFile)
			tok = nil
		} else {
			if refreshedTok.AccessToken != tok.AccessToken {
				_ = saveToken(tokenFile, refreshedTok)
				if logger != nil {
					logger("DEBUG", fmt.Sprintf("Yenilenen OAuth erişim token'ı kaydedildi: %s", tokenFile))
				}
			}
			tok = refreshedTok
		}
	}

	if tok == nil {
		if logger != nil {
			logger("INFO", "Google Drive Okuma ve Yazma yetkisi için yeni OAuth oturumu açılıyor, lütfen tarayıcıda izin verin...")
		}
		var err error
		tok, err = getTokenFromWeb(config, logger)
		if err != nil {
			return nil, err
		}
		if err := saveToken(tokenFile, tok); err != nil && logger != nil {
			logger("WARNING", fmt.Sprintf("Token kaydedilemedi: %v", err))
		} else if logger != nil {
			logger("DEBUG", fmt.Sprintf("Yeni Okuma/Yazma OAuth token kaydedildi: %s", tokenFile))
		}
	}
	client := config.Client(ctx, tok)
	client.Transport = NewBackoffTransport(client.Transport, logger)
	return client, nil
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

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		incomingState := r.URL.Query().Get("state")
		if incomingState != expectedState {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintln(w, "<html><body><h2>Hata: Geçersiz veya yetkisiz OAuth state doğrulaması! (CSRF koruması engellendi)</h2></body></html>")
			errChan <- fmt.Errorf("geçersiz OAuth state token (CSRF koruması engellendi)")
			return
		}

		code := r.URL.Query().Get("code")
		if code != "" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintln(w, "<html><body><h2>Google Drive Okuma & Yazma Yetkilendirmesi Başarılı! Bu pencereyi kapatabilirsiniz.</h2></body></html>")
			codeChan <- code
		} else {
			errDesc := r.URL.Query().Get("error")
			if errDesc == "" {
				errDesc = "Kod alınamadı"
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, "<html><body><h2>Hata: %s</h2></body></html>\n", errDesc)
			errChan <- fmt.Errorf("yetkilendirme hatası: %s", errDesc)
		}
	})

	server := &http.Server{
		Handler: mux,
	}

	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			errChan <- err
		}
	}()

	if logger != nil {
		logger("DEBUG", fmt.Sprintf("Tarayıcı açılıyor (Port: %d): %s", port, authURL))
	}
	openBrowser(authURL)

	timeoutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	timeoutCtx = context.WithValue(timeoutCtx, oauth2.HTTPClient, &http.Client{Transport: newHighThroughputTransport()})

	var code string
	select {
	case code = <-codeChan:
		if logger != nil {
			logger("DEBUG", "OAuth doğrulama kodu başarıyla yakalandı.")
		}
	case err := <-errChan:
		_ = server.Shutdown(context.Background())
		return nil, err
	case <-timeoutCtx.Done():
		_ = server.Shutdown(context.Background())
		if logger != nil {
			logger("WARNING", "OAuth tarayıcı yetkilendirme işlemi zaman aşımına uğradı (3 dakika).")
		}
		return nil, fmt.Errorf("OAuth tarayıcı yetkilendirme işlemi zaman aşımına uğradı (3 dakika)")
	}

	_ = server.Shutdown(context.Background())
	return config.Exchange(timeoutCtx, code)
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
		_ = os.MkdirAll(dir, 0755)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	return json.NewEncoder(f).Encode(token)
}
