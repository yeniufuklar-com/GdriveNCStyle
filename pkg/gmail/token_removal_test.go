package gmail

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/gmail/v1"
	"google.golang.org/api/option"
)

// isolateTokenEnv cwd'yi geçici dizine alır, bir sahte token dosyası oluşturur
// ve GetTokenFilePath()'in gerçek bir dosyaya işaret etmediğini doğrular.
func isolateTokenEnv(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	t.Chdir(tmp)

	tokensDir := filepath.Join(tmp, "build", "bin", "tokens")
	if err := os.MkdirAll(tokensDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tokenPath := filepath.Join(tokensDir, "token_acc_test.json")
	if err := os.WriteFile(tokenPath, []byte(`{"access_token":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	got := gdrive.GetTokenFilePath()
	absGot, _ := filepath.Abs(got)
	realGot, _ := filepath.EvalSymlinks(absGot)
	realTmp, _ := filepath.EvalSymlinks(tmp)
	if realGot == "" || realTmp == "" || !strings.HasPrefix(realGot, realTmp) {
		t.Fatalf("GetTokenFilePath() geçici dizin dışını gösteriyor (gerçek token riski): %s", got)
	}
	return absGot
}

func assertTokenIntact(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("token dosyası silinmemeliydi: %v", err)
	}
}

func scopeErrServer(t *testing.T, onlyList bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/files") {
			_, _ = w.Write([]byte(`{"files":[{"id":"f1","name":"x"}]}`))
			return
		}
		if onlyList && r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/labels") {
			_, _ = w.Write([]byte(`{"labels":[]}`))
			return
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Request had insufficient authentication scopes.","errors":[{"reason":"insufficientPermissions","message":"Insufficient Permission"}],"status":"PERMISSION_DENIED"}}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newGmailSvc(t *testing.T, url string) *gmail.Service {
	t.Helper()
	s, err := gmail.NewService(context.Background(), option.WithHTTPClient(http.DefaultClient), option.WithEndpoint(url+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLabelListScopeErrorKeepsToken(t *testing.T) {
	tokenPath := isolateTokenEnv(t)
	srv := scopeErrServer(t, false)
	e := NewGmailAttachmentEngine(newGmailSvc(t, srv.URL), nil, nil, nil)

	_, err := e.getOrCreateGmailLabel("etiket")
	if err == nil {
		t.Fatal("hata bekleniyordu")
	}
	if !strings.Contains(err.Error(), "Gmail izni eksik") || strings.Contains(err.Error(), "silindi") {
		t.Errorf("beklenmeyen hata metni: %v", err)
	}
	assertTokenIntact(t, tokenPath)
}

func TestLabelCreateScopeErrorKeepsToken(t *testing.T) {
	tokenPath := isolateTokenEnv(t)
	srv := scopeErrServer(t, true)
	e := NewGmailAttachmentEngine(newGmailSvc(t, srv.URL), nil, nil, nil)

	_, err := e.getOrCreateGmailLabel("etiket")
	if err == nil {
		t.Fatal("hata bekleniyordu")
	}
	if !strings.Contains(err.Error(), "Gmail izni eksik") {
		t.Errorf("sarmalanmış açıklayıcı hata bekleniyordu: %v", err)
	}
	assertTokenIntact(t, tokenPath)
}

func TestMessageListScopeErrorKeepsToken(t *testing.T) {
	tokenPath := isolateTokenEnv(t)
	srv := scopeErrServer(t, false)
	driveSvc, err := drive.NewService(context.Background(), option.WithHTTPClient(http.DefaultClient), option.WithEndpoint(srv.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var logs []string
	done := make(chan struct{})
	e := NewGmailAttachmentEngine(newGmailSvc(t, srv.URL), driveSvc,
		func(level, msg string) { mu.Lock(); logs = append(logs, level+": "+msg); mu.Unlock() },
		func(ev string, _ interface{}) {
			if ev == "gmail:finished" {
				close(done)
			}
		})

	e.StartSaveAttachments(context.Background(), GmailAttachmentConfig{TargetDriveFolderID: "folder1"})
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("zaman aşımı")
	}

	assertTokenIntact(t, tokenPath)
	mu.Lock()
	defer mu.Unlock()
	all := strings.Join(logs, "\n")
	if strings.Contains(all, "token.json") && strings.Contains(all, "silindi") {
		t.Errorf("yanıltıcı 'silindi' logu: %s", all)
	}
	if !strings.Contains(all, "ERROR") || !strings.Contains(all, "Gmail izni eksik") {
		t.Errorf("açık ERROR logu bekleniyordu: %s", all)
	}
}
