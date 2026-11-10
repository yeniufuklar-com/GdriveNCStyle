package gdrive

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

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

const (
	bodyInsufficientPermissions = `{"error":{"code":403,"message":"The user does not have sufficient permissions for this file.","errors":[{"domain":"global","reason":"insufficientPermissions","message":"The user does not have sufficient permissions for this file."}]}}`
	bodyInvalidGrant            = `{"error":{"code":401,"message":"oauth2: \"invalid_grant\" \"Token has been expired or revoked.\"","errors":[{"domain":"global","reason":"authError","message":"invalid_grant"}]}}`
)

// errorDrive answers every request with the given status/body.
func errorDrive(t *testing.T, status int, body string) *drive.Service {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	s, err := drive.NewService(context.Background(), option.WithHTTPClient(srv.Client()), option.WithEndpoint(srv.URL+"/"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// isolatedTokenFile creates a token file that gdrive.GetTokenFilePath()
// resolves to (fake executable dir via isolateHooks), i.e. exactly the file
// RemoveTokenFile() would delete.
func isolatedTokenFile(t *testing.T) string {
	t.Helper()
	exeDir, _, _ := isolateHooks(t)
	tokDir := filepath.Join(exeDir, "tokens")
	if err := os.MkdirAll(tokDir, 0o700); err != nil {
		t.Fatal(err)
	}
	tok := filepath.Join(tokDir, "token_acc_1.json")
	if err := os.WriteFile(tok, []byte(`{"access_token":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := GetTokenFilePath(); got != tok {
		t.Fatalf("test setup: GetTokenFilePath() = %q, want %q", got, tok)
	}
	return tok
}

type logRecorder struct {
	mu   sync.Mutex
	logs []string
}

func (r *logRecorder) log(level, msg string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.logs = append(r.logs, level+": "+msg)
}

func (r *logRecorder) hasError(substr string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, l := range r.logs {
		if strings.HasPrefix(l, "ERROR: ") && strings.Contains(l, substr) {
			return true
		}
	}
	return false
}

func waitIdle(t *testing.T, running func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for running() {
		if time.Now().After(deadline) {
			t.Fatalf("engine did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

var authErrorCases = []struct {
	name, body, wantLog string
	status              int
}{
	{"insufficientPermissions", bodyInsufficientPermissions, "yetki yok", http.StatusForbidden},
	{"invalid_grant", bodyInvalidGrant, "yeniden bağlayın", http.StatusUnauthorized},
}

// Engines must never delete a token file: a per-file permission error would
// wipe the whole account, and GetTokenFilePath() may not even be the token in
// use. Token recovery is the App's job (invalid_grant only).
func TestSyncEngine_AuthErrors_NeverRemoveToken(t *testing.T) {
	for _, tc := range authErrorCases {
		t.Run(tc.name, func(t *testing.T) {
			tok := isolatedTokenFile(t)
			rec := &logRecorder{}
			eng := NewSyncEngine(errorDrive(t, tc.status, tc.body), rec.log, nil)
			dir := t.TempDir()
			eng.StartDownloadExplicitTasks(context.Background(),
				[]DownloadTask{{FileID: "f1", FileName: "a.bin", LocalPath: filepath.Join(dir, "a.bin"), DriveSize: 1}},
				dir, 1, 0)
			waitIdle(t, eng.IsRunning)

			if _, err := os.Stat(tok); err != nil {
				t.Errorf("token file was removed by the download engine: %v", err)
			}
			if !rec.hasError(tc.wantLog) {
				t.Errorf("missing ERROR log containing %q; logs: %v", tc.wantLog, rec.logs)
			}
			if eng.processedCount.Load() != 0 {
				t.Errorf("failed download counted as processed")
			}
			if _, err := os.Stat(filepath.Join(dir, "a.bin")); err == nil {
				t.Errorf("failed download produced a file")
			}
		})
	}
}

func TestUploadEngine_AuthErrors_NeverRemoveToken(t *testing.T) {
	for _, tc := range authErrorCases {
		t.Run(tc.name, func(t *testing.T) {
			tok := isolatedTokenFile(t)
			rec := &logRecorder{}
			eng := NewUploadEngine(errorDrive(t, tc.status, tc.body), rec.log, nil)
			local := filepath.Join(t.TempDir(), "u.bin")
			if err := os.WriteFile(local, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			eng.StartUploadExplicitTasks(context.Background(), []UploadTask{
				// root-level file: exercises the file create/update error path
				{LocalPath: local, FileName: "u.bin", LocalSize: 1, LocalMtime: time.Now()},
				// sub folder: exercises the folder creation error path
				{LocalPath: local, FileName: "u.bin", RelativeFolderPath: "sub", LocalSize: 1, LocalMtime: time.Now()},
			}, "root", "smart_skip", 1, 0)
			waitIdle(t, eng.IsRunning)

			if _, err := os.Stat(tok); err != nil {
				t.Errorf("token file was removed by the upload engine: %v", err)
			}
			if !rec.hasError(tc.wantLog) {
				t.Errorf("missing ERROR log containing %q; logs: %v", tc.wantLog, rec.logs)
			}
			if eng.processedCount.Load() != 0 {
				t.Errorf("failed upload counted as processed")
			}
		})
	}
}

// Folder creation via EnsureDriveFolder (used by SyncCompareUpload) must not
// remove the token either.
func TestUploadEngine_EnsureDriveFolder_AuthErrors_NeverRemoveToken(t *testing.T) {
	for _, tc := range authErrorCases {
		t.Run(tc.name, func(t *testing.T) {
			tok := isolatedTokenFile(t)
			rec := &logRecorder{}
			eng := NewUploadEngine(errorDrive(t, tc.status, tc.body), rec.log, nil)
			_ = eng.EnsureDriveFolder("root", "a/b")
			if _, err := os.Stat(tok); err != nil {
				t.Errorf("token file was removed by EnsureDriveFolder: %v", err)
			}
			if !rec.hasError(tc.wantLog) {
				t.Errorf("missing ERROR log containing %q; logs: %v", tc.wantLog, rec.logs)
			}
		})
	}
}

// When the target sub folder cannot be created (e.g. no write permission on a
// shared folder) the task must fail; it must not be uploaded into the parent
// folder instead, and EnsureDriveFolder must report failure ("").
func TestUploadEngine_FolderCreateFailure_TaskFailsNotUploadedToParent(t *testing.T) {
	isolatedTokenFile(t)
	var mu sync.Mutex
	uploads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "upload"):
			mu.Lock()
			uploads++
			mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"uploaded"}`))
		case r.Method == http.MethodPost: // folder create
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(bodyInsufficientPermissions))
		default: // listings
			_, _ = w.Write([]byte(`{"files":[]}`))
		}
	}))
	t.Cleanup(srv.Close)
	ds, err := drive.NewService(context.Background(), option.WithHTTPClient(srv.Client()), option.WithEndpoint(srv.URL+"/"))
	if err != nil {
		t.Fatal(err)
	}
	rec := &logRecorder{}
	eng := NewUploadEngine(ds, rec.log, nil)

	if id := eng.EnsureDriveFolder("root", "sub"); id != "" {
		t.Errorf("EnsureDriveFolder must return \"\" on failure, got %q", id)
	}

	local := filepath.Join(t.TempDir(), "u.bin")
	if err := os.WriteFile(local, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	eng.StartUploadExplicitTasks(context.Background(), []UploadTask{
		{LocalPath: local, FileName: "u.bin", RelativeFolderPath: "sub", LocalSize: 1, LocalMtime: time.Now()},
	}, "root", "smart_skip", 1, 0)
	waitIdle(t, eng.IsRunning)

	mu.Lock()
	defer mu.Unlock()
	if uploads != 0 {
		t.Errorf("file was uploaded although its target folder could not be created (%d upload(s))", uploads)
	}
	if eng.processedCount.Load() != 0 {
		t.Errorf("failed task counted as processed")
	}
	if !rec.hasError("yetki yok") {
		t.Errorf("missing permission ERROR log; logs: %v", rec.logs)
	}
}
