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
	"path/filepath"
	"runtime"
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
	return "credentials.json"
}

func GetTokenFilePath() string {
	exe, err := os.Executable()
	if err == nil {
		p := filepath.Join(filepath.Dir(exe), "token.json")
		if _, err := os.Stat(p); err == nil {
			return p
		}
		if _, err := os.Stat("token.json"); err == nil {
			return "token.json"
		}
		return p
	}
	return "token.json"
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
	credFile := GetCredentialsFilePath()
	if logger != nil {
		logger("DEBUG", fmt.Sprintf("Kimlik doğrulama başlatıldı. İstemci dosyası okunuyor: %s", credFile))
	}

	credBytes, err := os.ReadFile(credFile)
	if err != nil {
		if logger != nil {
			logger("ERROR", fmt.Sprintf("credentials.json okunurken hata: %v", err))
		}
		return nil, fmt.Errorf("credentials.json bulunamadı veya okunamadı (%s): %w", credFile, err)
	}

	// Full Google Drive & Gmail scopes
	config, err := google.ConfigFromJSON(credBytes, OAuthScopes...)
	if err != nil {
		return nil, fmt.Errorf("OAuth config oluşturulamadı: %w", err)
	}

	client, err := getClient(ctx, config, logger)
	if err != nil {
		return nil, err
	}

	srv, err := drive.NewService(ctx, option.WithHTTPClient(client))
	if err != nil {
		return nil, fmt.Errorf("Drive servisi oluşturulamadı: %w", err)
	}

	if logger != nil {
		logger("INFO", "Google Drive servisi (Okuma & Yazma İzinleriyle) başarıyla doğrulandı ve başlatıldı.")
	}

	return srv, nil
}

// GetGmailService loads credentials and returns an authenticated Gmail v1 service.
func GetGmailService(ctx context.Context, logger func(string, string)) (*gmail.Service, error) {
	credFile := GetCredentialsFilePath()
	credBytes, err := os.ReadFile(credFile)
	if err != nil {
		return nil, fmt.Errorf("credentials.json bulunamadı veya okunamadı (%s): %w", credFile, err)
	}

	config, err := google.ConfigFromJSON(credBytes, OAuthScopes...)
	if err != nil {
		return nil, fmt.Errorf("OAuth config oluşturulamadı: %w", err)
	}

	client, err := getClient(ctx, config, logger)
	if err != nil {
		return nil, err
	}

	srv, err := gmail.NewService(ctx, option.WithHTTPClient(client))
	if err != nil {
		return nil, fmt.Errorf("Gmail servisi oluşturulamadı: %w", err)
	}

	if logger != nil {
		logger("INFO", "Gmail servisi başarıyla doğrulandı ve başlatıldı.")
	}

	return srv, nil
}

func getClient(ctx context.Context, config *oauth2.Config, logger func(string, string)) (*http.Client, error) {
	tokenFile := GetTokenFilePath()
	tok, err := tokenFromFile(tokenFile)
	if err == nil && tok != nil {
		// Test token validity & refresh token source to catch insufficient scope / invalid grant early
		ts := config.TokenSource(ctx, tok)
		refreshedTok, refreshErr := ts.Token()
		if refreshErr != nil {
			if logger != nil {
				logger("WARNING", fmt.Sprintf("Mevcut OAuth token yetkisi yetersiz veya süresi dolmuş (%v). Eski token silinip tarayıcı ile yenilenecek...", refreshErr))
			}
			_ = RemoveTokenFile()
			tok = nil
		} else {
			if refreshedTok.AccessToken != tok.AccessToken {
				_ = saveToken(tokenFile, refreshedTok)
				if logger != nil {
					logger("DEBUG", "Yenilenen OAuth erişim token'ı diske kaydedildi.")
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
