package ncommander

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
)

func setupTestShareHost(t *testing.T, perm string, pin string) (*NCShareHostManager, *NCShareInfo, string) {
	t.Helper()
	dir := t.TempDir()

	// Create sample files
	if err := os.WriteFile(filepath.Join(dir, "welcome.txt"), []byte("Hello NCShare"), 0644); err != nil {
		t.Fatalf("Failed to create welcome.txt: %v", err)
	}
	subDir := filepath.Join(dir, "documents")
	if err := os.Mkdir(subDir, 0755); err != nil {
		t.Fatalf("Failed to create documents dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "report.pdf"), []byte("%PDF-1.4 sample content 1234567890"), 0644); err != nil {
		t.Fatalf("Failed to create report.pdf: %v", err)
	}

	mgr := NewNCShareHostManager()
	t.Cleanup(func() {
		_ = mgr.Close()
	})

	if err := mgr.StartServer("127.0.0.1:0"); err != nil {
		t.Fatalf("StartServer failed: %v", err)
	}

	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    dir,
		Name:         "TestShare",
		Permission:   perm,
		PIN:          pin,
		EnableTunnel: false,
		Persistent:   false,
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}

	return mgr, info, dir
}

func doRequest(t *testing.T, method, url, token, clientID, pin string, body io.Reader, extraHeaders map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatalf("NewRequest error: %v", err)
	}
	if token != "" {
		req.Header.Set(HeaderNCShareAuthorization, "Bearer "+token)
	}
	if clientID != "" {
		req.Header.Set(HeaderNCShareClientID, clientID)
	}
	if pin != "" {
		req.Header.Set(HeaderNCSharePIN, pin)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("HTTP request failed: %v", err)
	}
	return resp
}

func TestNCShareHostManager_StartupAndShutdown(t *testing.T) {
	mgr := NewNCShareHostManager()
	if err := mgr.StartServer("127.0.0.1:0"); err != nil {
		t.Fatalf("StartServer error: %v", err)
	}
	if mgr.Port() <= 0 {
		t.Errorf("Expected valid allocated port, got %d", mgr.Port())
	}
	if !strings.HasPrefix(mgr.BaseURL(), "http://127.0.0.1:") {
		t.Errorf("Unexpected BaseURL: %s", mgr.BaseURL())
	}
	if !strings.HasPrefix(mgr.fingerprint, "SHA256:") {
		t.Errorf("Expected valid SHA256 TLS fingerprint, got %q", mgr.fingerprint)
	}
	rawFP := strings.TrimPrefix(mgr.fingerprint, "SHA256:")
	if strings.Contains(rawFP, "=") {
		t.Errorf("Expected unpadded raw std base64 fingerprint, got padding '=' in %q", mgr.fingerprint)
	}
	if decoded, err := base64.RawStdEncoding.DecodeString(rawFP); err != nil || len(decoded) != 32 {
		t.Errorf("Expected 32-byte SHA256 raw std base64, decoded err=%v len=%d", err, len(decoded))
	}
	if err := mgr.Close(); err != nil {
		t.Errorf("Close error: %v", err)
	}
}

func TestNCShareHostManager_ShareLifecycle(t *testing.T) {
	dir := t.TempDir()
	mgr := NewNCShareHostManager()
	defer mgr.Close()

	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    dir,
		Name:         "Docs",
		Permission:   NCSharePermRO,
		Persistent:   false,
		EnableTunnel: false,
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}
	if info.ShareID == "" || info.MagnetURI == "" {
		t.Fatalf("Missing ShareID or MagnetURI: %+v", info)
	}

	// Verify duplicate create on same path returns existing share
	dupInfo, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath: dir,
	})
	if err != nil {
		t.Fatalf("Duplicate CreateShare failed: %v", err)
	}
	if dupInfo.ShareID != info.ShareID {
		t.Errorf("Expected duplicate to return same ShareID %q, got %q", info.ShareID, dupInfo.ShareID)
	}

	// Update share settings
	newPerm := NCSharePermRW
	updated, err := mgr.UpdateShare(info.ShareID, NCShareUpdateRequest{
		Permission: newPerm,
	})
	if err != nil {
		t.Fatalf("UpdateShare failed: %v", err)
	}
	if updated.Permission != newPerm {
		t.Errorf("Permission not updated: got %q, want %q", updated.Permission, newPerm)
	}

	// Check GetShares
	allShares := mgr.GetShares()
	if len(allShares) != 1 {
		t.Fatalf("Expected 1 active share, got %d", len(allShares))
	}

	// Stop share
	if err := mgr.StopShare(info.ShareID); err != nil {
		t.Fatalf("StopShare failed: %v", err)
	}
	if len(mgr.GetShares()) != 0 {
		t.Errorf("Expected 0 active shares after stop, got %d", len(mgr.GetShares()))
	}
}

func TestNCShareServer_AuthAndHandshake(t *testing.T) {
	pin := "8765"
	mgr, info, _ := setupTestShareHost(t, NCSharePermRO, pin)
	baseURL := mgr.BaseURL()

	// Extract token from magnet
	payload, _, err := ParseMagnetURI(info.MagnetURI)
	if err != nil {
		t.Fatalf("ParseMagnetURI failed: %v", err)
	}
	token := payload.Token

	t.Run("missing_auth_header", func(t *testing.T) {
		resp := doRequest(t, http.MethodGet, baseURL+"/api/v1/info", "", "client-1", pin, nil, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("Expected 401 Unauthorized, got %d", resp.StatusCode)
		}
	})

	t.Run("invalid_bearer_token", func(t *testing.T) {
		resp := doRequest(t, http.MethodGet, baseURL+"/api/v1/info", "wrong-token", "client-1", pin, nil, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("Expected 401 Unauthorized, got %d", resp.StatusCode)
		}
	})

	t.Run("missing_pin_when_required", func(t *testing.T) {
		resp := doRequest(t, http.MethodGet, baseURL+"/api/v1/info", token, "client-1", "", nil, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("Expected 401 for missing PIN, got %d", resp.StatusCode)
		}
	})

	t.Run("wrong_pin", func(t *testing.T) {
		resp := doRequest(t, http.MethodGet, baseURL+"/api/v1/info", token, "client-1", "0000", nil, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("Expected 401 for wrong PIN, got %d", resp.StatusCode)
		}
	})

	t.Run("successful_handshake", func(t *testing.T) {
		resp := doRequest(t, http.MethodGet, baseURL+"/api/v1/info", token, "client-1", pin, nil, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("Expected 200 OK, got %d", resp.StatusCode)
		}

		var receivedInfo NCShareInfo
		if err := json.NewDecoder(resp.Body).Decode(&receivedInfo); err != nil {
			t.Fatalf("Decode error: %v", err)
		}
		if receivedInfo.ShareID != info.ShareID {
			t.Errorf("ShareID mismatch: got %q, want %q", receivedInfo.ShareID, info.ShareID)
		}
	})
}

func TestNCShareServer_12Endpoints(t *testing.T) {
	mgr, info, _ := setupTestShareHost(t, NCSharePermRW, "")
	baseURL := mgr.BaseURL()

	payload, _, err := ParseMagnetURI(info.MagnetURI)
	if err != nil {
		t.Fatalf("ParseMagnetURI error: %v", err)
	}
	token := payload.Token
	clientID := "client-suite-1"

	// 1. GET /api/v1/info
	t.Run("1_info", func(t *testing.T) {
		resp := doRequest(t, http.MethodGet, baseURL+"/api/v1/info", token, clientID, "", nil, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /info status: %d", resp.StatusCode)
		}
	})

	// 2. GET /api/v1/files
	t.Run("2_files_and_list", func(t *testing.T) {
		resp := doRequest(t, http.MethodGet, baseURL+"/api/v1/files?path=", token, clientID, "", nil, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /files status: %d", resp.StatusCode)
		}
		var res struct {
			Entries []FileEntry `json:"entries"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
			t.Fatalf("Decode /files error: %v", err)
		}
		if len(res.Entries) != 2 {
			t.Errorf("Expected 2 entries, got %d", len(res.Entries))
		}

		// Also test /list with raw slice
		respList := doRequest(t, http.MethodGet, baseURL+"/api/v1/list?path=", token, clientID, "", nil, nil)
		defer respList.Body.Close()
		var rawEntries []FileEntry
		if err := json.NewDecoder(respList.Body).Decode(&rawEntries); err != nil {
			t.Fatalf("Decode /list error: %v", err)
		}
		if len(rawEntries) != 2 {
			t.Errorf("Expected 2 entries from /list, got %d", len(rawEntries))
		}
	})

	// 3. GET /api/v1/stat
	t.Run("3_stat", func(t *testing.T) {
		resp := doRequest(t, http.MethodGet, baseURL+"/api/v1/stat?path=welcome.txt", token, clientID, "", nil, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /stat status: %d", resp.StatusCode)
		}
		var fe FileEntry
		if err := json.NewDecoder(resp.Body).Decode(&fe); err != nil {
			t.Fatalf("Decode stat: %v", err)
		}
		if fe.Name != "welcome.txt" || fe.IsDir {
			t.Errorf("Stat mismatch: %+v", fe)
		}
	})

	// 4. PUT /api/v1/upload
	t.Run("4_upload", func(t *testing.T) {
		content := "Resumable & Fast Upload Stream Test"
		modTimeUnix := time.Now().Add(-1 * time.Hour).Unix()
		uploadURL := fmt.Sprintf("%s/api/v1/upload?path=new_upload.txt&modtime=%d", baseURL, modTimeUnix)

		resp := doRequest(t, http.MethodPut, uploadURL, token, clientID, "", strings.NewReader(content), nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("PUT /upload status: %d", resp.StatusCode)
		}
		var uResp NCShareUploadResponse
		if err := json.NewDecoder(resp.Body).Decode(&uResp); err != nil {
			t.Fatalf("Decode upload response: %v", err)
		}
		if uResp.Size != int64(len(content)) {
			t.Errorf("Uploaded size mismatch: got %d, want %d", uResp.Size, len(content))
		}
	})

	// 5. GET /api/v1/download with Range header
	t.Run("5_download_with_range", func(t *testing.T) {
		// Full download
		resp := doRequest(t, http.MethodGet, baseURL+"/api/v1/download?path=new_upload.txt", token, clientID, "", nil, nil)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /download status: %d", resp.StatusCode)
		}
		if string(body) != "Resumable & Fast Upload Stream Test" {
			t.Errorf("Downloaded content mismatch: %q", string(body))
		}

		// Range download: first 9 bytes ("Resumable")
		headers := map[string]string{"Range": "bytes=0-8"}
		respRange := doRequest(t, http.MethodGet, baseURL+"/api/v1/download?path=new_upload.txt", token, clientID, "", nil, headers)
		rangeBody, _ := io.ReadAll(respRange.Body)
		respRange.Body.Close()

		if respRange.StatusCode != http.StatusPartialContent {
			t.Errorf("Expected 206 Partial Content, got %d", respRange.StatusCode)
		}
		if string(rangeBody) != "Resumable" {
			t.Errorf("Range content mismatch: got %q, want 'Resumable'", string(rangeBody))
		}
	})

	// 6. POST /api/v1/mkdir
	t.Run("6_mkdir", func(t *testing.T) {
		body := bytes.NewBufferString(`{"path": "new_folder"}`)
		resp := doRequest(t, http.MethodPost, baseURL+"/api/v1/mkdir", token, clientID, "", body, map[string]string{"Content-Type": "application/json"})
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("POST /mkdir status: %d", resp.StatusCode)
		}
	})

	// 7. POST /api/v1/content (save text content)
	t.Run("7_content_save_and_get", func(t *testing.T) {
		saveBody := bytes.NewBufferString(`{"path": "new_folder/note.md", "content": "# Hello Markdown"}`)
		respSave := doRequest(t, http.MethodPost, baseURL+"/api/v1/content", token, clientID, "", saveBody, map[string]string{"Content-Type": "application/json"})
		respSave.Body.Close()
		if respSave.StatusCode != http.StatusOK {
			t.Fatalf("POST /content status: %d", respSave.StatusCode)
		}

		// 8. GET /api/v1/content (read text content)
		respGet := doRequest(t, http.MethodGet, baseURL+"/api/v1/content?path=new_folder/note.md", token, clientID, "", nil, nil)
		defer respGet.Body.Close()
		if respGet.StatusCode != http.StatusOK {
			t.Fatalf("GET /content status: %d", respGet.StatusCode)
		}
		var contentRes struct {
			Content string `json:"content"`
		}
		if err := json.NewDecoder(respGet.Body).Decode(&contentRes); err != nil {
			t.Fatalf("Decode /content: %v", err)
		}
		if contentRes.Content != "# Hello Markdown" {
			t.Errorf("Content mismatch: got %q", contentRes.Content)
		}
	})

	// 9. POST /api/v1/rename
	t.Run("9_rename", func(t *testing.T) {
		// Empty new_name -> 400 Bad Request
		emptyBody := bytes.NewBufferString(`{"old_path": "new_folder/note.md", "new_name": "   "}`)
		respEmpty := doRequest(t, http.MethodPost, baseURL+"/api/v1/rename", token, clientID, "", emptyBody, map[string]string{"Content-Type": "application/json"})
		respEmpty.Body.Close()
		if respEmpty.StatusCode != http.StatusBadRequest {
			t.Errorf("Expected 400 Bad Request for empty new_name, got %d", respEmpty.StatusCode)
		}

		// Root shared directory rename -> 403 Forbidden
		rootBody := bytes.NewBufferString(`{"old_path": "", "new_name": "escaped_folder"}`)
		respRoot := doRequest(t, http.MethodPost, baseURL+"/api/v1/rename", token, clientID, "", rootBody, map[string]string{"Content-Type": "application/json"})
		respRoot.Body.Close()
		if respRoot.StatusCode != http.StatusForbidden {
			t.Errorf("Expected 403 Forbidden when renaming root shared directory, got %d", respRoot.StatusCode)
		}

		renameBody := bytes.NewBufferString(`{"old_path": "new_folder/note.md", "new_name": "renamed_note.md"}`)
		resp := doRequest(t, http.MethodPost, baseURL+"/api/v1/rename", token, clientID, "", renameBody, map[string]string{"Content-Type": "application/json"})
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST /rename status: %d", resp.StatusCode)
		}

		// Verify old file gone, new file exists
		respStat := doRequest(t, http.MethodGet, baseURL+"/api/v1/stat?path=new_folder/renamed_note.md", token, clientID, "", nil, nil)
		respStat.Body.Close()
		if respStat.StatusCode != http.StatusOK {
			t.Errorf("Stat on renamed file failed: %d", respStat.StatusCode)
		}
	})

	// 10. DELETE /api/v1/rmdir (non-empty fails, empty succeeds)
	t.Run("10_rmdir", func(t *testing.T) {
		// Attempt rmdir on non-empty folder -> 409
		respNonEmpty := doRequest(t, http.MethodDelete, baseURL+"/api/v1/rmdir?path=new_folder", token, clientID, "", nil, nil)
		respNonEmpty.Body.Close()
		if respNonEmpty.StatusCode != http.StatusConflict {
			t.Errorf("Expected 409 Conflict for non-empty rmdir, got %d", respNonEmpty.StatusCode)
		}

		// Delete inner file first
		respDel := doRequest(t, http.MethodDelete, baseURL+"/api/v1/delete?path=new_folder/renamed_note.md", token, clientID, "", nil, nil)
		respDel.Body.Close()
		if respDel.StatusCode != http.StatusOK {
			t.Fatalf("DELETE file status: %d", respDel.StatusCode)
		}

		// Now rmdir on empty directory succeeds
		respEmpty := doRequest(t, http.MethodDelete, baseURL+"/api/v1/rmdir?path=new_folder", token, clientID, "", nil, nil)
		respEmpty.Body.Close()
		if respEmpty.StatusCode != http.StatusOK {
			t.Errorf("Expected 200 OK for empty rmdir, got %d", respEmpty.StatusCode)
		}
	})

	// 11. DELETE /api/v1/delete
	t.Run("11_delete", func(t *testing.T) {
		resp := doRequest(t, http.MethodDelete, baseURL+"/api/v1/delete?path=new_upload.txt", token, clientID, "", nil, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("DELETE status: %d", resp.StatusCode)
		}
	})

	// 12. POST /api/v1/heartbeat
	t.Run("12_heartbeat", func(t *testing.T) {
		hbBody := bytes.NewBufferString(`{"current_path": "documents"}`)
		resp := doRequest(t, http.MethodPost, baseURL+"/api/v1/heartbeat", token, clientID, "", hbBody, map[string]string{"Content-Type": "application/json"})
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST /heartbeat status: %d", resp.StatusCode)
		}
		var hbRes struct {
			Status string `json:"status"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&hbRes); err != nil {
			t.Fatalf("Decode heartbeat: %v", err)
		}
		if hbRes.Status != "alive" {
			t.Errorf("Heartbeat status: got %q, want 'alive'", hbRes.Status)
		}
	})
}

func TestNCShareServer_PermissionEnforcement(t *testing.T) {
	t.Run("ro_mode_blocks_mutations", func(t *testing.T) {
		mgr, info, _ := setupTestShareHost(t, NCSharePermRO, "")
		baseURL := mgr.BaseURL()
		p, _, _ := ParseMagnetURI(info.MagnetURI)

		// Upload must be forbidden
		resp := doRequest(t, http.MethodPut, baseURL+"/api/v1/upload?path=file.txt", p.Token, "c1", "", strings.NewReader("data"), nil)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("RO: expected 403 Forbidden for upload, got %d", resp.StatusCode)
		}

		// Upload to existing file must also be strictly forbidden (403 Forbidden, not 409 Conflict)
		resp = doRequest(t, http.MethodPut, baseURL+"/api/v1/upload?path=welcome.txt", p.Token, "c1", "", strings.NewReader("overwrite ro"), nil)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("RO: expected 403 Forbidden for existing file overwrite, got %d", resp.StatusCode)
		}

		// Mkdir must be forbidden
		resp = doRequest(t, http.MethodPost, baseURL+"/api/v1/mkdir?path=dir", p.Token, "c1", "", nil, nil)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("RO: expected 403 Forbidden for mkdir, got %d", resp.StatusCode)
		}

		// Delete must be forbidden
		resp = doRequest(t, http.MethodDelete, baseURL+"/api/v1/delete?path=welcome.txt", p.Token, "c1", "", nil, nil)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("RO: expected 403 Forbidden for delete, got %d", resp.StatusCode)
		}
	})

	t.Run("drop_mode_allows_new_uploads_but_blocks_overwrite_and_deletes", func(t *testing.T) {
		mgr, info, _ := setupTestShareHost(t, NCSharePermDrop, "")
		baseURL := mgr.BaseURL()
		p, _, _ := ParseMagnetURI(info.MagnetURI)

		// Upload new file -> 201 Created
		resp := doRequest(t, http.MethodPut, baseURL+"/api/v1/upload?path=dropped.txt", p.Token, "c1", "", strings.NewReader("new file"), nil)
		resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Errorf("DROP: expected 201 Created for new file upload, got %d", resp.StatusCode)
		}

		// Overwrite existing file -> 409 Conflict
		resp = doRequest(t, http.MethodPut, baseURL+"/api/v1/upload?path=dropped.txt", p.Token, "c1", "", strings.NewReader("overwrite attempt"), nil)
		resp.Body.Close()
		if resp.StatusCode != http.StatusConflict {
			t.Errorf("DROP: expected 409 Conflict on overwrite, got %d", resp.StatusCode)
		}

		// Delete must be forbidden -> 403
		resp = doRequest(t, http.MethodDelete, baseURL+"/api/v1/delete?path=dropped.txt", p.Token, "c1", "", nil, nil)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("DROP: expected 403 Forbidden on delete, got %d", resp.StatusCode)
		}
	})
}

func TestNCShareServer_SessionKick(t *testing.T) {
	mgr, info, _ := setupTestShareHost(t, NCSharePermRW, "")
	baseURL := mgr.BaseURL()
	p, _, _ := ParseMagnetURI(info.MagnetURI)
	clientID := "guest-kick-target"

	// 1. Initial handshake
	resp := doRequest(t, http.MethodGet, baseURL+"/api/v1/info", p.Token, clientID, "", nil, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Initial info request failed: %d", resp.StatusCode)
	}

	// 2. Locate active session
	status, err := mgr.GetShareStatus(info.ShareID)
	if err != nil {
		t.Fatalf("GetShareStatus error: %v", err)
	}
	var sessID string
	for _, s := range status.Sessions {
		if s.ClientID == clientID {
			sessID = s.SessionID
			break
		}
	}
	if sessID == "" {
		t.Fatalf("Session not found for clientID %q", clientID)
	}

	// 3. Kick guest session
	if err := mgr.KickSession(info.ShareID, sessID); err != nil {
		t.Fatalf("KickSession failed: %v", err)
	}

	// 4. Subsequent request from kicked client receives 410 Gone
	respAfterKick := doRequest(t, http.MethodGet, baseURL+"/api/v1/files?path=", p.Token, clientID, "", nil, nil)
	defer respAfterKick.Body.Close()
	if respAfterKick.StatusCode != http.StatusGone {
		t.Errorf("Expected 410 Gone for kicked session, got %d", respAfterKick.StatusCode)
	}
}

func TestNCShareServer_PersistentStorageRoundTrip(t *testing.T) {
	tempStorageDir := t.TempDir()
	storageFile := filepath.Join(tempStorageDir, "nc_shares_test.json")
	shareDir := t.TempDir()

	mgr := NewNCShareHostManager()
	mgr.SetStoragePath(storageFile)
	defer mgr.Close()

	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:  shareDir,
		Name:       "PersistentPhotos",
		Permission: NCSharePermRW,
		Persistent: true,
	})
	if err != nil {
		t.Fatalf("CreateShare persistent failed: %v", err)
	}

	// Verify file was written to disk with 0600 permissions
	fi, err := os.Stat(storageFile)
	if err != nil {
		t.Fatalf("Storage file was not written: %v", err)
	}
	perm := fi.Mode().Perm()
	if perm != 0600 {
		t.Logf("Storage file permissions: %04o (expected 0600)", perm)
	}

	// Close first manager
	_ = mgr.Close()

	// Spin up second manager pointing to same storage file
	mgr2 := NewNCShareHostManager()
	mgr2.SetStoragePath(storageFile)
	defer mgr2.Close()

	loaded, err := mgr2.LoadPersistentShares()
	if err != nil {
		t.Fatalf("LoadPersistentShares failed: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("Expected 1 loaded persistent share, got %d", len(loaded))
	}
	if loaded[0].Name != "PersistentPhotos" || loaded[0].LocalPath != info.LocalPath {
		t.Errorf("Loaded share mismatch: %+v vs %+v", loaded[0], info)
	}
}

func TestNCShareServer_ActivityRingBuffer(t *testing.T) {
	var captured []NCShareActivityEvent
	var mu sync.Mutex

	buf := NewActivityRingBuffer(5, func(ev NCShareActivityEvent) {
		mu.Lock()
		captured = append(captured, ev)
		mu.Unlock()
	})

	for i := 1; i <= 10; i++ {
		buf.Add(NCShareActivityEvent{
			ShareID: "share-1",
			Action:  fmt.Sprintf("action-%d", i),
		})
	}

	recent := buf.GetRecent("share-1", 10)
	if len(recent) != 5 {
		t.Errorf("Ring buffer capacity should be 5, got %d", len(recent))
	}
	// Most recent should be action-10
	if recent[0].Action != "action-10" {
		t.Errorf("Most recent event should be action-10, got %s", recent[0].Action)
	}
}

func TestNCShareTunnel_DiscoveryAndManager(t *testing.T) {
	// 1. Test local endpoint discovery
	endpoints := getLocalEndpoints(49821, "http")
	if len(endpoints) == 0 {
		t.Fatalf("Expected at least 1 local endpoint")
	}
	foundLoopback := false
	for _, ep := range endpoints {
		if strings.Contains(ep, "127.0.0.1:49821") {
			foundLoopback = true
			break
		}
	}
	if !foundLoopback {
		t.Errorf("Expected loopback endpoint in getLocalEndpoints, got: %v", endpoints)
	}

	// 2. Test TunnelManager with MockTunnelProvider
	mgr := NewTunnelManager(49821, "http")
	mock := NewMockTunnelProvider("test_mock", "https://mock-test.trycloudflare.com")
	mgr.AddProvider(mock)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	activeEndpoints, err := mgr.Start(ctx)
	if err != nil {
		t.Fatalf("TunnelManager.Start failed: %v", err)
	}

	if len(activeEndpoints) < 2 {
		t.Fatalf("Expected at least tunnel + loopback endpoints, got: %v", activeEndpoints)
	}
	if activeEndpoints[0] != "https://mock-test.trycloudflare.com" {
		t.Errorf("Expected public tunnel URL to be first endpoint, got: %s", activeEndpoints[0])
	}
	if !mock.started {
		t.Errorf("Mock tunnel provider was not started")
	}

	// 3. Test TunnelManager.Stop
	if err := mgr.Stop(); err != nil {
		t.Fatalf("TunnelManager.Stop failed: %v", err)
	}
	if !mock.stopped {
		t.Errorf("Mock tunnel provider was not stopped")
	}
}

func TestNCShareTunnel_RegexPatterns(t *testing.T) {
	// SSH tunnel banner regex tests
	sshSamples := []struct {
		line  string
		match string
	}{
		{"Connect to your tunnel: https://sub-987.localhost.run", "https://sub-987.localhost.run"},
		{"assigned domain: https://node12.lhr.life ready", "https://node12.lhr.life"},
		{"unrelated output from motd", ""},
	}

	for _, s := range sshSamples {
		got := reSSHTunnelURL.FindString(s.line)
		if got != s.match {
			t.Errorf("reSSHTunnelURL(%q) = %q, want %q", s.line, got, s.match)
		}
	}

	// Cloudflare tunnel stderr regex tests
	cfSamples := []struct {
		line  string
		match string
	}{
		{"2026-11-16 INF | https://random-name-1234.trycloudflare.com", "https://random-name-1234.trycloudflare.com"},
		{"Connection established https://my-tunnel.trycloudflare.com registered", "https://my-tunnel.trycloudflare.com"},
		{"Waiting for tunnel connection...", ""},
	}

	for _, s := range cfSamples {
		got := reCloudflareURL.FindString(s.line)
		if got != s.match {
			t.Errorf("reCloudflareURL(%q) = %q, want %q", s.line, got, s.match)
		}
	}
}

func TestNCShareServer_SessionKick_AbortsTransfer(t *testing.T) {
	mgr, info, shareDir := setupTestShareHost(t, NCSharePermRW, "")
	baseURL := mgr.BaseURL()
	p, _, _ := ParseMagnetURI(info.MagnetURI)
	clientID := "guest-kick-abort"

	// 1. Initial handshake
	resp := doRequest(t, http.MethodGet, baseURL+"/api/v1/info", p.Token, clientID, "", nil, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Initial info request failed: %d", resp.StatusCode)
	}

	status, err := mgr.GetShareStatus(info.ShareID)
	if err != nil {
		t.Fatalf("GetShareStatus error: %v", err)
	}
	var sessID string
	for _, s := range status.Sessions {
		if s.ClientID == clientID {
			sessID = s.SessionID
			break
		}
	}
	if sessID == "" {
		t.Fatalf("Session not found for clientID %q", clientID)
	}

	// 2. Start an upload transfer that streams data using a pipe
	pr, pw := io.Pipe()
	uploadErrCh := make(chan error, 1)
	uploadStatusCh := make(chan int, 1)

	go func() {
		req, _ := http.NewRequest(http.MethodPut, baseURL+"/api/v1/upload?path=inflight.bin", pr)
		req.Header.Set("Authorization", "Bearer "+p.Token)
		req.Header.Set("X-NCShare-Client-ID", clientID)
		client := &http.Client{Timeout: 5 * time.Second}
		respUp, err := client.Do(req)
		if err != nil {
			uploadErrCh <- err
			return
		}
		defer respUp.Body.Close()
		uploadStatusCh <- respUp.StatusCode
	}()

	// Write first chunk into pipe
	_, _ = pw.Write([]byte("start-of-data-chunk-1234567890"))

	// Wait until server registers the active transfer
	transferFound := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st, _ := mgr.GetShareStatus(info.ShareID)
		for _, s := range st.Sessions {
			if s.SessionID == sessID && s.ActiveTransfer == "inflight.bin" {
				transferFound = true
				break
			}
		}
		if transferFound {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !transferFound {
		t.Fatalf("Server did not register ActiveTransfer for inflight.bin before kick")
	}

	// 3. Kick guest session while upload is in progress
	if err := mgr.KickSession(info.ShareID, sessID); err != nil {
		t.Fatalf("KickSession failed: %v", err)
	}

	// Close pipe to allow routine to finish if blocked
	_ = pw.CloseWithError(io.ErrUnexpectedEOF)

	select {
	case sc := <-uploadStatusCh:
		t.Logf("Upload completed with status %d", sc)
	case err := <-uploadErrCh:
		t.Logf("Upload ended with error: %v", err)
	case <-time.After(3 * time.Second):
		t.Error("Upload did not terminate promptly after session kick")
	}

	// 4. Wait for activity buffer to record blocked status for the kicked upload
	// (client.Do may return unexpected EOF before handleUpload finishes cleanup).
	var foundBlocked bool
	actDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(actDeadline) {
		events := mgr.activityBuffer.GetRecent(info.ShareID, 50)
		for _, ev := range events {
			if ev.Action == NCShareActionUpload && ev.Status == NCShareStatusBlocked {
				foundBlocked = true
				break
			}
		}
		if foundBlocked {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !foundBlocked {
		t.Errorf("Expected NCShareStatusBlocked event for kicked upload in activity buffer")
	}

	// 5. Verify uncommitted file is NOT present on disk and session is revoked
	targetFile := filepath.Join(shareDir, "inflight.bin")
	if _, err := os.Stat(targetFile); !os.IsNotExist(err) {
		t.Errorf("In-flight upload file should not exist on disk after kick, stat err: %v", err)
	}
	if st, err := mgr.GetShareStatus(info.ShareID); err == nil {
		for _, s := range st.Sessions {
			if s.SessionID == sessID && !s.Revoked {
				t.Errorf("Expected kicked session %s to be marked Revoked", sessID)
			}
		}
	}
}

func TestNCShareServer_PersistentShareIdentityPreserved(t *testing.T) {
	tempStorageDir := t.TempDir()
	storageFile := filepath.Join(tempStorageDir, "nc_shares_test.json")
	shareDir := t.TempDir()

	mgr := NewNCShareHostManager()
	mgr.SetStoragePath(storageFile)
	defer mgr.Close()

	originalPIN := "554433"
	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:  shareDir,
		Name:       "PreservedShare",
		Permission: NCSharePermRW,
		PIN:        originalPIN,
		Persistent: true,
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}

	inst, ok := mgr.GetShare(info.ShareID)
	if !ok {
		t.Fatalf("Share not found: %s", info.ShareID)
	}

	savedID := inst.ShareID
	savedToken := inst.Token
	savedPINHash := inst.PINHash
	savedPINSalt := inst.PINSalt

	if savedPINHash == "" || savedPINSalt == "" {
		t.Fatalf("Expected non-empty PINHash and PINSalt, got hash=%q salt=%q", savedPINHash, savedPINSalt)
	}

	// Close first manager
	_ = mgr.Close()

	// Verify storage file on disk contains pin_salt
	diskData, err := os.ReadFile(storageFile)
	if err != nil {
		t.Fatalf("Failed to read storage file: %v", err)
	}
	var sf NCShareStorageFile
	if err := json.Unmarshal(diskData, &sf); err != nil {
		t.Fatalf("Failed to parse storage json: %v", err)
	}
	if len(sf.Shares) != 1 {
		t.Fatalf("Expected 1 saved share on disk, got %d", len(sf.Shares))
	}
	if sf.Shares[0].PINSalt != savedPINSalt {
		t.Errorf("Disk PINSalt mismatch: got %q, want %q", sf.Shares[0].PINSalt, savedPINSalt)
	}
	if sf.Shares[0].PINHash != savedPINHash {
		t.Errorf("Disk PINHash mismatch: got %q, want %q", sf.Shares[0].PINHash, savedPINHash)
	}
	if sf.Shares[0].Token != savedToken {
		t.Errorf("Disk Token mismatch: got %q, want %q", sf.Shares[0].Token, savedToken)
	}
	if sf.Shares[0].ID != savedID {
		t.Errorf("Disk ID mismatch: got %q, want %q", sf.Shares[0].ID, savedID)
	}

	// Spin up second manager pointing to the same storage file
	mgr2 := NewNCShareHostManager()
	mgr2.SetStoragePath(storageFile)
	defer mgr2.Close()

	loaded, err := mgr2.LoadPersistentShares()
	if err != nil {
		t.Fatalf("LoadPersistentShares failed: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("Expected 1 loaded persistent share, got %d", len(loaded))
	}

	reloaded := loaded[0]
	if reloaded.ShareID != savedID {
		t.Errorf("Restored ShareID mismatch: got %q, want %q", reloaded.ShareID, savedID)
	}
	if reloaded.Token != savedToken {
		t.Errorf("Restored Token mismatch: got %q, want %q", reloaded.Token, savedToken)
	}
	if reloaded.PINHash != savedPINHash {
		t.Errorf("Restored PINHash mismatch: got %q, want %q", reloaded.PINHash, savedPINHash)
	}
	if reloaded.PINSalt != savedPINSalt {
		t.Errorf("Restored PINSalt mismatch: got %q, want %q", reloaded.PINSalt, savedPINSalt)
	}
	if !reloaded.PINRequired {
		t.Errorf("Restored PINRequired should be true")
	}

	// Verify guest can authenticate against reloaded server using saved token and PIN
	baseURL2 := mgr2.BaseURL()

	// 1. Handshake with correct token and PIN -> 200 OK
	respOk := doRequest(t, http.MethodGet, baseURL2+"/api/v1/info", savedToken, "guest-reloaded", originalPIN, nil, nil)
	respOk.Body.Close()
	if respOk.StatusCode != http.StatusOK {
		t.Errorf("Expected 200 OK with restored token and PIN, got %d", respOk.StatusCode)
	}

	// 2. Handshake with correct token and WRONG PIN -> 401 Unauthorized
	respWrongPIN := doRequest(t, http.MethodGet, baseURL2+"/api/v1/info", savedToken, "guest-bad-pin", "wrong_pin", nil, nil)
	respWrongPIN.Body.Close()
	if respWrongPIN.StatusCode != http.StatusUnauthorized {
		t.Errorf("Expected 401 Unauthorized with wrong PIN, got %d", respWrongPIN.StatusCode)
	}
}

func TestNCShareServer_AnnotateEntries(t *testing.T) {
	tempDir := t.TempDir()
	sharedFolder := filepath.Join(tempDir, "shared_folder")
	unsharedFolder := filepath.Join(tempDir, "regular_folder")
	regularFile := filepath.Join(tempDir, "regular_file.txt")

	_ = os.MkdirAll(sharedFolder, 0755)
	_ = os.MkdirAll(unsharedFolder, 0755)
	_ = os.WriteFile(regularFile, []byte("hello"), 0644)

	mgr := NewNCShareHostManager()
	defer mgr.Close()

	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:  sharedFolder,
		Name:       "SharedTest",
		Permission: NCSharePermRO,
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}

	entries := []FileEntry{
		{Name: "shared_folder", FullPath: sharedFolder, IsDir: true},
		{Name: "regular_folder", FullPath: unsharedFolder, IsDir: true},
		{Name: "regular_file.txt", FullPath: regularFile, IsDir: false},
	}

	annotated := mgr.AnnotateEntries(entries)
	if len(annotated) != 3 {
		t.Fatalf("Expected 3 entries, got %d", len(annotated))
	}

	// 1. shared folder must be annotated
	if !annotated[0].IsShared {
		t.Errorf("Expected shared_folder to be marked IsShared=true")
	}
	if annotated[0].ShareID != info.ShareID {
		t.Errorf("Expected ShareID=%s, got %s", info.ShareID, annotated[0].ShareID)
	}

	// 2. regular folder must NOT be annotated
	if annotated[1].IsShared {
		t.Errorf("Expected regular_folder to have IsShared=false")
	}

	// 3. file must NOT be annotated
	if annotated[2].IsShared {
		t.Errorf("Expected file to have IsShared=false")
	}
}

func TestNCShareConcurrency_DynamicUpdateShareAndServeHTTP(t *testing.T) {
	mgr, info, _ := setupTestShareHost(t, NCSharePermRW, "")

	payload, _, err := ParseMagnetURI(info.MagnetURI)
	if err != nil {
		t.Fatalf("ParseMagnetURI failed: %v", err)
	}
	token := payload.Token

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var wg sync.WaitGroup

	// Goroutine 1: Rapidly mutate share settings
	wg.Add(1)
	go func() {
		defer wg.Done()
		perms := []string{NCSharePermRW, NCSharePermRO, NCSharePermDrop}
		pins := []string{"", "1234", "9999"}
		limits := []int{0, 10, 50}
		idx := 0
		for {
			select {
			case <-ctx.Done():
				return
			default:
				perm := perms[idx%len(perms)]
				pin := pins[idx%len(pins)]
				limit := limits[idx%len(limits)]
				var pinPtr *string
				if pin != "" {
					pinPtr = &pin
				}
				_, _ = mgr.UpdateShare(info.ShareID, NCShareUpdateRequest{
					Permission:  perm,
					PIN:         pinPtr,
					MaxUploadMB: &limit,
				})
				idx++
				time.Sleep(1 * time.Millisecond)
			}
		}
	}()

	// Goroutines 2-5: Concurrent HTTP requests hitting ServeHTTP and handlers
	for g := 0; g < 4; g++ {
		wg.Add(1)
		gID := g
		go func() {
			defer wg.Done()
			cliID := fmt.Sprintf("bench_client_%d", gID)
			for {
				select {
				case <-ctx.Done():
					return
				default:
					// List files
					resp := doRequest(t, http.MethodGet, mgr.BaseURL()+"/api/v1/share/"+info.ShareID+"/files", token, cliID, "1234", nil, nil)
					if resp != nil {
						_ = resp.Body.Close()
					}
					// Stat
					statResp := doRequest(t, http.MethodGet, mgr.BaseURL()+"/api/v1/share/"+info.ShareID+"/stat?path=welcome.txt", token, cliID, "1234", nil, nil)
					if statResp != nil {
						_ = statResp.Body.Close()
					}
					time.Sleep(1 * time.Millisecond)
				}
			}
		}()
	}

	wg.Wait()
}

// ---------------------------------------------------------
// F8 & F9: Persistent Cert, Fixed Port, Smart Endpoints, UPnP Lifecycle & Lock-Free Concurrency Tests
// ---------------------------------------------------------

func reserveFreeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to reserve free TCP port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func TestNCShareHostManager_PersistentTLSCert(t *testing.T) {
	t.Parallel()

	certDir := t.TempDir()
	mgr1 := NewNCShareHostManager()
	mgr1.SetCertDir(certDir)
	defer mgr1.Close()

	certPath := filepath.Join(certDir, ncShareCertFileName)
	keyPath := filepath.Join(certDir, ncShareKeyFileName)

	posixModes := runtime.GOOS != "windows"
	if !posixModes {
		t.Log("skipping the file mode checks: Windows has no POSIX permission bits")
	}
	certInfo, err := os.Stat(certPath)
	if err != nil {
		t.Fatalf("expected %s to be created: %v", certPath, err)
	}
	if posixModes && certInfo.Mode().Perm() != 0o644 {
		t.Errorf("expected cert mode 0644, got %04o", certInfo.Mode().Perm())
	}
	keyInfo, err := os.Stat(keyPath)
	if err != nil {
		t.Fatalf("expected %s to be created: %v", keyPath, err)
	}
	if posixModes && keyInfo.Mode().Perm() != 0o600 {
		t.Errorf("expected key mode 0600, got %04o", keyInfo.Mode().Perm())
	}

	fp1 := mgr1.fingerprint
	if !strings.HasPrefix(fp1, "SHA256:") {
		t.Fatalf("unexpected fingerprint %q", fp1)
	}

	// Second manager pointing to same certDir must load identical fingerprint
	mgr2 := NewNCShareHostManager()
	mgr2.SetCertDir(certDir)
	defer mgr2.Close()

	if mgr2.fingerprint != fp1 {
		t.Fatalf("expected persistent fingerprint %q across restarts, got %q", fp1, mgr2.fingerprint)
	}

	// Corrupt certificate on disk -> must regenerate with a new valid fingerprint
	if err := os.WriteFile(certPath, []byte("corrupt-pem"), 0o644); err != nil {
		t.Fatalf("write corrupt cert: %v", err)
	}
	mgr3 := NewNCShareHostManager()
	mgr3.SetCertDir(certDir)
	defer mgr3.Close()

	if mgr3.fingerprint == "" || mgr3.fingerprint == fp1 {
		t.Errorf("expected regenerated fingerprint after corrupt PEM, got %q (old %q)", mgr3.fingerprint, fp1)
	}
}

func TestNCShareHostManager_FixedPortAndIdleRestart(t *testing.T) {
	t.Parallel()

	port1 := reserveFreeTCPPort(t)
	port2 := reserveFreeTCPPort(t)
	if port1 == port2 {
		port2 = reserveFreeTCPPort(t)
	}

	shareDir := t.TempDir()
	mgr := NewNCShareHostManager()
	mgr.SetStoragePath(filepath.Join(t.TempDir(), "nc_shares.json"))
	defer mgr.Close()

	// Normalization test: invalid FixedPort clamped to 0, strings trimmed
	mgr.SetNetworkConfig(NCShareNetworkConfig{
		PublicHost:      "  my.ddns.example  ",
		FixedPort:       70000,
		CloudflareToken: "  tok-abc  ",
	})
	gotCfg := mgr.GetNetworkConfig()
	if gotCfg.FixedPort != 0 || gotCfg.PublicHost != "my.ddns.example" || gotCfg.CloudflareToken != "tok-abc" {
		t.Fatalf("unexpected normalized config: %+v", gotCfg)
	}

	// Set FixedPort = port1 and create share
	mgr.SetNetworkConfig(NCShareNetworkConfig{FixedPort: port1})
	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    shareDir,
		Name:         "FixedPortShare",
		Permission:   NCSharePermRO,
		EnableTunnel: false,
	})
	if err != nil {
		t.Fatalf("CreateShare(port1) failed: %v", err)
	}
	if mgr.Port() != port1 {
		t.Fatalf("expected server bound to FixedPort %d, got %d", port1, mgr.Port())
	}

	// Changing FixedPort while a share is active must NOT disrupt the active server
	mgr.SetNetworkConfig(NCShareNetworkConfig{FixedPort: port2})
	if mgr.Port() != port1 {
		t.Fatalf("expected active server to remain on port %d while share active, got %d", port1, mgr.Port())
	}

	// Stop the active share; now creating a new share binds port2
	if err := mgr.StopShare(info.ShareID); err != nil {
		t.Fatalf("StopShare failed: %v", err)
	}
	info2, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    shareDir,
		Name:         "FixedPortShare2",
		Permission:   NCSharePermRO,
		EnableTunnel: false,
	})
	if err != nil {
		t.Fatalf("CreateShare(port2) failed: %v", err)
	}
	if mgr.Port() != port2 {
		t.Fatalf("expected idle server to rebind to new FixedPort %d, got %d", port2, mgr.Port())
	}

	// SetNetworkConfig while idle and server running shuts down idle server
	_ = mgr.StopShare(info2.ShareID)
	mgr.SetNetworkConfig(NCShareNetworkConfig{FixedPort: 0})
	if mgr.Port() != 0 {
		t.Errorf("expected idle server to shut down on FixedPort change, still on %d", mgr.Port())
	}
}

func TestNCShareHostManager_SmartEndpointsAndNamedTunnel(t *testing.T) {
	t.Parallel()

	// 1. Direct unit check of 5-tier ordering & deduplication
	eps, tunnelURL, directURL := buildOrderedEndpoints(
		"https",
		44444,
		NCShareNetworkConfig{
			PublicHost:      "share.example.com",
			IncludePublicIP: true,
		},
		[]string{"https://share.example.com", "https://backup.trycloudflare.com"},
		true,
		"203.0.113.55",
	)
	if tunnelURL != "https://share.example.com" {
		t.Errorf("expected Tier 1 tunnelURL https://share.example.com, got %q", tunnelURL)
	}
	if directURL != "https://share.example.com:44444" {
		t.Errorf("expected Tier 2 directURL https://share.example.com:44444, got %q", directURL)
	}
	if len(eps) < 4 {
		t.Fatalf("expected at least 4 ordered endpoints, got %v", eps)
	}
	if eps[0] != "https://share.example.com" || eps[1] != "https://backup.trycloudflare.com" {
		t.Errorf("expected Tier 1 cloud tunnels first, got %v", eps)
	}
	if eps[2] != "https://share.example.com:44444" {
		t.Errorf("expected Tier 2 DDNS at index 2, got %v", eps)
	}
	if eps[3] != "https://203.0.113.55:44444" {
		t.Errorf("expected Tier 3 WAN IP at index 3, got %v", eps)
	}
	if eps[len(eps)-1] != "https://127.0.0.1:44444" {
		t.Errorf("expected Tier 5 loopback last, got %v", eps)
	}

	// 2. HostManager integration with EnableTunnel=false, PublicHost + IncludePublicIP=true
	shareDir := t.TempDir()
	mgr := NewNCShareHostManager()
	mgr.SetStoragePath(filepath.Join(t.TempDir(), "nc_shares.json"))
	mgr.discoverPublicIPFunc = func(context.Context) (string, error) {
		return "198.51.100.22", nil
	}
	defer mgr.Close()

	mgr.SetNetworkConfig(NCShareNetworkConfig{
		PublicHost:      "ddns.example.org",
		IncludePublicIP: true,
	})
	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    shareDir,
		Name:         "DirectDDNSShare",
		Permission:   NCSharePermRO,
		EnableTunnel: false,
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}

	payload, _, err := ParseMagnetURI(info.MagnetURI)
	if err != nil {
		t.Fatalf("ParseMagnetURI failed: %v", err)
	}
	wantDDNS := fmt.Sprintf("http://ddns.example.org:%d", mgr.Port())
	wantWAN := fmt.Sprintf("http://198.51.100.22:%d", mgr.Port())
	if payload.Endpoints[0] != wantDDNS {
		t.Errorf("expected DDNS %q first when EnableTunnel=false, got %v", wantDDNS, payload.Endpoints)
	}
	if payload.Endpoints[1] != wantWAN {
		t.Errorf("expected WAN IP %q second, got %v", wantWAN, payload.Endpoints)
	}
	if info.DirectURL != wantDDNS || info.TunnelActive {
		t.Errorf("unexpected DirectURL=%q TunnelActive=%v", info.DirectURL, info.TunnelActive)
	}

	// 3. IncludePublicIP=false excludes WAN IP
	shareDir2 := t.TempDir()
	mgr.SetNetworkConfig(NCShareNetworkConfig{
		PublicHost:      "",
		IncludePublicIP: false,
	})
	info2, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    shareDir2,
		Name:         "LocalOnlyShare",
		Permission:   NCSharePermRO,
		EnableTunnel: false,
	})
	if err != nil {
		t.Fatalf("CreateShare(2) failed: %v", err)
	}
	p2, _, _ := ParseMagnetURI(info2.MagnetURI)
	for _, ep := range p2.Endpoints {
		if strings.Contains(ep, "198.51.100.22") {
			t.Errorf("WAN IP leaked when IncludePublicIP=false: %v", p2.Endpoints)
		}
	}
}

func TestNCShareHostManager_UPnPLifecycle(t *testing.T) {
	t.Parallel()

	var addCalls atomic.Int32
	var delCalls atomic.Int32
	var lastDeletedPort atomic.Int32

	mgr := NewNCShareHostManager()
	mgr.SetStoragePath(filepath.Join(t.TempDir(), "nc_shares.json"))
	mgr.upnpAddFunc = func(_ context.Context, internalPort, externalPort int, protocol, description string, leaseDuration int) (string, error) {
		addCalls.Add(1)
		return "203.0.113.10", nil
	}
	mgr.upnpDeleteFunc = func(_ context.Context, externalPort int, protocol string) error {
		delCalls.Add(1)
		lastDeletedPort.Store(int32(externalPort))
		return nil
	}
	mgr.SetNetworkConfig(NCShareNetworkConfig{
		EnableUPnP:      true,
		IncludePublicIP: false,
	})
	defer mgr.Close()

	dir1 := t.TempDir()
	dir2 := t.TempDir()

	s1, err := mgr.CreateShare(NCShareCreateRequest{LocalPath: dir1, Name: "S1", Permission: NCSharePermRO})
	if err != nil {
		t.Fatalf("CreateShare S1: %v", err)
	}
	s2, err := mgr.CreateShare(NCShareCreateRequest{LocalPath: dir2, Name: "S2", Permission: NCSharePermRO})
	if err != nil {
		t.Fatalf("CreateShare S2: %v", err)
	}
	if addCalls.Load() != 1 {
		t.Fatalf("expected UPnPAddPortMapping once for shared server port, got %d", addCalls.Load())
	}

	// Stopping share 1 while share 2 remains active must NOT delete UPnP mapping
	if err := mgr.StopShare(s1.ShareID); err != nil {
		t.Fatalf("StopShare S1: %v", err)
	}
	if delCalls.Load() != 0 {
		t.Fatalf("expected 0 UPnP deletes while S2 still active, got %d", delCalls.Load())
	}

	// Stopping last share (S2) MUST delete UPnP mapping once
	portBeforeStop := mgr.Port()
	if err := mgr.StopShare(s2.ShareID); err != nil {
		t.Fatalf("StopShare S2: %v", err)
	}
	if delCalls.Load() != 1 || int(lastDeletedPort.Load()) != portBeforeStop {
		t.Fatalf("expected 1 UPnP delete for port %d, got calls=%d port=%d", portBeforeStop, delCalls.Load(), lastDeletedPort.Load())
	}

	// StopAllShares cleanup
	if _, err := mgr.CreateShare(NCShareCreateRequest{LocalPath: dir1, Name: "S3", Permission: NCSharePermRO}); err != nil {
		t.Fatalf("CreateShare S3: %v", err)
	}
	if err := mgr.StopAllShares(); err != nil {
		t.Fatalf("StopAllShares: %v", err)
	}
	if delCalls.Load() != 2 {
		t.Fatalf("expected UPnP delete on StopAllShares, got %d", delCalls.Load())
	}

	// Close() cleanup
	if _, err := mgr.CreateShare(NCShareCreateRequest{LocalPath: dir2, Name: "S4", Permission: NCSharePermRO}); err != nil {
		t.Fatalf("CreateShare S4: %v", err)
	}
	if err := mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if delCalls.Load() != 3 {
		t.Fatalf("expected UPnP delete on Close(), got %d", delCalls.Load())
	}
}

func TestNCShareHostManager_LockFreeConcurrencyRace(t *testing.T) {
	t.Parallel()

	storageFile := filepath.Join(t.TempDir(), "nc_shares.json")
	shareDir1 := t.TempDir()
	shareDir2 := t.TempDir()

	mgr := NewNCShareHostManager()
	mgr.SetStoragePath(storageFile)
	defer mgr.Close()

	inNetIO := make(chan struct{})
	releaseNetIO := make(chan struct{})
	var blockOnce sync.Once

	mgr.discoverPublicIPFunc = func(ctx context.Context) (string, error) {
		blockOnce.Do(func() {
			close(inNetIO)
			select {
			case <-releaseNetIO:
			case <-ctx.Done():
			}
		})
		return "203.0.113.99", nil
	}
	mgr.SetNetworkConfig(NCShareNetworkConfig{
		IncludePublicIP: true,
	})

	createErrCh := make(chan error, 1)
	go func() {
		_, err := mgr.CreateShare(NCShareCreateRequest{
			LocalPath:  shareDir1,
			Name:       "SlowNetShare",
			Permission: NCSharePermRO,
			Persistent: true,
		})
		createErrCh <- err
	}()

	<-inNetIO

	// While CreateShare is blocked inside network I/O, GetShares/GetNetworkConfig/AnnotateEntries MUST NOT block!
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		_ = mgr.GetShares()
		_ = mgr.GetNetworkConfig()
		_ = mgr.Port()
		_ = mgr.AnnotateEntries([]FileEntry{{Name: "d", FullPath: shareDir2, IsDir: true}})
	}()

	select {
	case <-readDone:
	case <-time.After(300 * time.Millisecond):
		close(releaseNetIO)
		t.Fatal("m.mu was held across network I/O; concurrent GetShares/AnnotateEntries blocked")
	}

	close(releaseNetIO)
	if err := <-createErrCh; err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}
	_ = mgr.Close()

	// Verify LoadPersistentShares is also lock-free during network I/O
	mgr2 := NewNCShareHostManager()
	mgr2.SetStoragePath(storageFile)
	defer mgr2.Close()

	inLoadNet := make(chan struct{})
	releaseLoadNet := make(chan struct{})
	mgr2.discoverPublicIPFunc = func(ctx context.Context) (string, error) {
		close(inLoadNet)
		select {
		case <-releaseLoadNet:
		case <-ctx.Done():
		}
		return "203.0.113.99", nil
	}
	mgr2.SetNetworkConfig(NCShareNetworkConfig{IncludePublicIP: true})

	loadErrCh := make(chan error, 1)
	go func() {
		_, err := mgr2.LoadPersistentShares()
		loadErrCh <- err
	}()

	<-inLoadNet
	loadReadDone := make(chan struct{})
	go func() {
		defer close(loadReadDone)
		_ = mgr2.GetShares()
		_ = mgr2.GetNetworkConfig()
	}()

	select {
	case <-loadReadDone:
	case <-time.After(300 * time.Millisecond):
		close(releaseLoadNet)
		t.Fatal("LoadPersistentShares held m.mu across network I/O")
	}

	close(releaseLoadNet)
	if err := <-loadErrCh; err != nil {
		t.Fatalf("LoadPersistentShares failed: %v", err)
	}
}

func TestNCShareHostManager_CreateShareCloseRace(t *testing.T) {
	t.Parallel()

	mgr := NewNCShareHostManager()
	mgr.SetStoragePath(filepath.Join(t.TempDir(), "nc_shares.json"))
	shareDir := t.TempDir()

	var addCalls atomic.Int32
	var delCalls atomic.Int32
	var addedPort atomic.Int32
	var deletedPort atomic.Int32

	upnpAdded := make(chan struct{})
	var upnpAddedOnce sync.Once
	inNetIO := make(chan struct{})
	var inNetIOOnce sync.Once

	mgr.upnpAddFunc = func(_ context.Context, internalPort, externalPort int, protocol, description string, leaseDuration int) (string, error) {
		addCalls.Add(1)
		addedPort.Store(int32(externalPort))
		upnpAddedOnce.Do(func() { close(upnpAdded) })
		return "203.0.113.50", nil
	}
	mgr.upnpDeleteFunc = func(_ context.Context, externalPort int, protocol string) error {
		delCalls.Add(1)
		deletedPort.Store(int32(externalPort))
		return nil
	}
	mgr.discoverPublicIPFunc = func(ctx context.Context) (string, error) {
		inNetIOOnce.Do(func() { close(inNetIO) })
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
		return "", ctx.Err()
	}

	mgr.SetNetworkConfig(NCShareNetworkConfig{
		EnableUPnP:      true,
		IncludePublicIP: true,
	})

	createErrCh := make(chan error, 1)
	go func() {
		_, err := mgr.CreateShare(NCShareCreateRequest{
			LocalPath:  shareDir,
			Name:       "RaceShare",
			Permission: NCSharePermRO,
		})
		createErrCh <- err
	}()

	select {
	case <-inNetIO:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for CreateShare to enter discoverPublicIPFunc")
	}
	select {
	case <-upnpAdded:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for UPnP add")
	}

	if err := mgr.Close(); err != nil {
		t.Fatalf("Close() failed: %v", err)
	}

	// Immediately upon Close() returning (even before reading createErrCh),
	// zero shares, zero bound port, and UPnP mapping cleaned up must hold.
	if shares := mgr.GetShares(); len(shares) != 0 {
		t.Fatalf("expected 0 shares immediately after Close(), got %d", len(shares))
	}
	if port := mgr.Port(); port != 0 {
		t.Fatalf("expected Port()==0 immediately after Close(), got %d", port)
	}
	if delCalls.Load() != 1 || deletedPort.Load() != addedPort.Load() {
		t.Fatalf("expected 1 UPnP delete for port %d immediately after Close(), got calls=%d port=%d",
			addedPort.Load(), delCalls.Load(), deletedPort.Load())
	}

	select {
	case createErr := <-createErrCh:
		if !errors.Is(createErr, context.Canceled) {
			t.Fatalf("expected CreateShare error wrapping context.Canceled, got %v", createErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("CreateShare did not return after Close()")
	}

	// Post-close CreateShare must fail immediately without resurrecting state
	if _, postErr := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:  shareDir,
		Name:       "PostClose",
		Permission: NCSharePermRO,
	}); !errors.Is(postErr, context.Canceled) {
		t.Fatalf("expected post-close CreateShare to return context.Canceled, got %v", postErr)
	}
	if len(mgr.GetShares()) != 0 || mgr.Port() != 0 {
		t.Fatalf("post-close CreateShare mutated manager state")
	}
}

func resolveSleepBinaryForTest(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("sleep")
	if err != nil || strings.TrimSpace(p) == "" {
		t.Fatalf("sleep binary not found on PATH: %v", err)
	}
	return p
}

func waitForPIDAlive(t *testing.T, pidFile string, timeout time.Duration) (int, *os.Process) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(pidFile); err == nil {
			if p, perr := strconv.Atoi(strings.TrimSpace(string(b))); perr == nil && p > 0 {
				proc, ferr := os.FindProcess(p)
				if ferr != nil {
					t.Fatalf("os.FindProcess(%d): %v", p, ferr)
				}
				if sigErr := proc.Signal(syscall.Signal(0)); sigErr != nil {
					t.Fatalf("fake cloudflared PID %d not alive before Close(): %v", p, sigErr)
				}
				return p, proc
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for fake cloudflared PID file %s", pidFile)
	return 0, nil
}

func assertPIDDeadImmediately(t *testing.T, proc *os.Process, pid int, ctxLabel string) {
	t.Helper()
	if proc == nil {
		return
	}
	if sigErr := proc.Signal(syscall.Signal(0)); sigErr == nil {
		_ = proc.Kill()
		t.Fatalf("%s: cloudflared PID %d still alive immediately after Close() returned", ctxLabel, pid)
	}
}

func TestNCShareHostManager_CreateShareCloseRace_CloudflaredProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script fake cloudflared test")
	}

	sleepBin := resolveSleepBinaryForTest(t)
	t.Setenv("PATH", "")

	rootTmpDir := t.TempDir()
	const rounds = 20

	for round := 0; round < rounds; round++ {
		roundAppDir := filepath.Join(rootTmpDir, fmt.Sprintf("round_%d", round))
		binDir := filepath.Join(roundAppDir, "bin")
		if err := os.MkdirAll(binDir, 0755); err != nil {
			t.Fatalf("round %d MkdirAll binDir: %v", round, err)
		}
		pidFile := filepath.Join(roundAppDir, "cloudflared.pid")
		fakeBin := filepath.Join(binDir, "cloudflared")
		// Blocked-before-ready-banner: writes PID, does NOT emit ready URL/banner, sleeps via exec.
		script := fmt.Sprintf("#!/bin/sh\necho \"$$\" > %q\nexec %q 30\n", pidFile, sleepBin)
		if err := os.WriteFile(fakeBin, []byte(script), 0755); err != nil {
			t.Fatalf("round %d WriteFile fake cloudflared: %v", round, err)
		}

		restoreAppdir := appdir.Override(roundAppDir)

		mgr := NewNCShareHostManager()
		mgr.SetStoragePath(filepath.Join(roundAppDir, "nc_shares.json"))
		shareDir := filepath.Join(roundAppDir, "share")
		if err := os.MkdirAll(shareDir, 0755); err != nil {
			restoreAppdir()
			t.Fatalf("round %d MkdirAll shareDir: %v", round, err)
		}

		var delCalls atomic.Int32
		upnpAdded := make(chan struct{})
		var upnpOnce sync.Once

		mgr.upnpAddFunc = func(_ context.Context, internalPort, externalPort int, protocol, description string, leaseDuration int) (string, error) {
			upnpOnce.Do(func() { close(upnpAdded) })
			return "203.0.113.51", nil
		}
		mgr.upnpDeleteFunc = func(_ context.Context, externalPort int, protocol string) error {
			delCalls.Add(1)
			return nil
		}
		mgr.discoverPublicIPFunc = func(ctx context.Context) (string, error) {
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
			}
			return "", ctx.Err()
		}

		netCfg := NCShareNetworkConfig{
			EnableUPnP:      true,
			IncludePublicIP: true,
		}
		tunnelMode := "quick"
		if round%2 == 0 {
			tunnelMode = "named"
			netCfg.CloudflareToken = "cf-tok"
			netCfg.PublicHost = "host.example"
		}
		mgr.SetNetworkConfig(netCfg)

		createErrCh := make(chan error, 1)
		go func() {
			_, err := mgr.CreateShare(NCShareCreateRequest{
				LocalPath:    shareDir,
				Name:         fmt.Sprintf("CFBlockedRace_%d", round),
				Permission:   NCSharePermRO,
				EnableTunnel: true,
			})
			createErrCh <- err
		}()

		pid, proc := waitForPIDAlive(t, pidFile, 5*time.Second)

		select {
		case <-upnpAdded:
		case <-time.After(3 * time.Second):
			_ = mgr.Close()
			restoreAppdir()
			t.Fatalf("round %d (%s): timed out waiting for UPnP add", round, tunnelMode)
		}
		if mgr.Port() <= 0 {
			_ = mgr.Close()
			restoreAppdir()
			t.Fatalf("round %d (%s): expected Port() > 0 before Close()", round, tunnelMode)
		}

		// Verify child is still alive immediately before Close()
		if sigErr := proc.Signal(syscall.Signal(0)); sigErr != nil {
			_ = mgr.Close()
			restoreAppdir()
			t.Fatalf("round %d (%s): cloudflared PID %d died before Close(): %v", round, tunnelMode, pid, sigErr)
		}

		if err := mgr.Close(); err != nil {
			restoreAppdir()
			t.Fatalf("round %d (%s): Close() failed: %v", round, tunnelMode, err)
		}
		restoreAppdir()

		assertPIDDeadImmediately(t, proc, pid, fmt.Sprintf("round %d (%s)", round, tunnelMode))
		if len(mgr.GetShares()) != 0 {
			t.Fatalf("round %d (%s): expected 0 shares after Close(), got %d", round, tunnelMode, len(mgr.GetShares()))
		}
		if mgr.Port() != 0 {
			t.Fatalf("round %d (%s): expected Port()==0 after Close(), got %d", round, tunnelMode, mgr.Port())
		}
		if delCalls.Load() != 1 {
			t.Fatalf("round %d (%s): expected 1 UPnP delete after Close(), got %d", round, tunnelMode, delCalls.Load())
		}

		select {
		case createErr := <-createErrCh:
			if !errors.Is(createErr, context.Canceled) {
				t.Fatalf("round %d (%s): expected CreateShare error wrapping context.Canceled, got %v", round, tunnelMode, createErr)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("round %d (%s): CreateShare did not return after Close()", round, tunnelMode)
		}
	}
}

func TestNCShareHostManager_CreateShareReadyBannerCloseRace_CloudflaredProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script fake cloudflared test")
	}

	sleepBin := resolveSleepBinaryForTest(t)
	t.Setenv("PATH", "")

	t.Run("DuringCreateShare_QuickAndNamed", func(t *testing.T) {
		rootTmpDir := t.TempDir()
		const rounds = 10

		for round := 0; round < rounds; round++ {
			roundAppDir := filepath.Join(rootTmpDir, fmt.Sprintf("ready_during_%d", round))
			binDir := filepath.Join(roundAppDir, "bin")
			if err := os.MkdirAll(binDir, 0755); err != nil {
				t.Fatalf("round %d MkdirAll binDir: %v", round, err)
			}
			pidFile := filepath.Join(roundAppDir, "cloudflared.pid")
			readyFile := filepath.Join(roundAppDir, "cloudflared.ready")
			fakeBin := filepath.Join(binDir, "cloudflared")

			banner := "2026-11-17 INF | https://ready-race.trycloudflare.com"
			tunnelMode := "quick"
			netCfg := NCShareNetworkConfig{
				EnableUPnP:      true,
				IncludePublicIP: true,
			}
			if round%2 == 0 {
				tunnelMode = "named"
				banner = "2026-11-17 INF Registered tunnel connection connIndex=0"
				netCfg.CloudflareToken = "cf-tok"
				netCfg.PublicHost = "host.example"
			}

			script := fmt.Sprintf(
				"#!/bin/sh\necho \"$$\" > %q\necho %q >&2\necho \"ready\" > %q\nexec %q 30\n",
				pidFile, banner, readyFile, sleepBin,
			)
			if err := os.WriteFile(fakeBin, []byte(script), 0755); err != nil {
				t.Fatalf("round %d WriteFile fake cloudflared: %v", round, err)
			}

			restoreAppdir := appdir.Override(roundAppDir)
			mgr := NewNCShareHostManager()
			mgr.SetStoragePath(filepath.Join(roundAppDir, "nc_shares.json"))
			shareDir := filepath.Join(roundAppDir, "share")
			if err := os.MkdirAll(shareDir, 0755); err != nil {
				restoreAppdir()
				t.Fatalf("round %d MkdirAll shareDir: %v", round, err)
			}

			var delCalls atomic.Int32
			upnpAdded := make(chan struct{})
			var upnpOnce sync.Once
			mgr.upnpAddFunc = func(_ context.Context, internalPort, externalPort int, protocol, description string, leaseDuration int) (string, error) {
				upnpOnce.Do(func() { close(upnpAdded) })
				return "203.0.113.51", nil
			}
			mgr.upnpDeleteFunc = func(_ context.Context, externalPort int, protocol string) error {
				delCalls.Add(1)
				return nil
			}
			mgr.discoverPublicIPFunc = func(ctx context.Context) (string, error) {
				select {
				case <-ctx.Done():
				case <-time.After(5 * time.Second):
				}
				return "", ctx.Err()
			}
			mgr.SetNetworkConfig(netCfg)

			createErrCh := make(chan error, 1)
			go func() {
				_, err := mgr.CreateShare(NCShareCreateRequest{
					LocalPath:    shareDir,
					Name:         fmt.Sprintf("CFReadyDuring_%d", round),
					Permission:   NCSharePermRO,
					EnableTunnel: true,
				})
				createErrCh <- err
			}()

			pid, proc := waitForPIDAlive(t, pidFile, 5*time.Second)

			readyDeadline := time.Now().Add(3 * time.Second)
			readySeen := false
			for time.Now().Before(readyDeadline) {
				if _, err := os.Stat(readyFile); err == nil {
					readySeen = true
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			if !readySeen {
				_ = mgr.Close()
				restoreAppdir()
				t.Fatalf("round %d (%s): timed out waiting for readyFile", round, tunnelMode)
			}

			select {
			case <-upnpAdded:
			case <-time.After(3 * time.Second):
				_ = mgr.Close()
				restoreAppdir()
				t.Fatalf("round %d (%s): timed out waiting for UPnP add", round, tunnelMode)
			}

			if sigErr := proc.Signal(syscall.Signal(0)); sigErr != nil {
				_ = mgr.Close()
				restoreAppdir()
				t.Fatalf("round %d (%s): cloudflared PID %d died before Close(): %v", round, tunnelMode, pid, sigErr)
			}

			if err := mgr.Close(); err != nil {
				restoreAppdir()
				t.Fatalf("round %d (%s): Close() failed: %v", round, tunnelMode, err)
			}
			restoreAppdir()

			assertPIDDeadImmediately(t, proc, pid, fmt.Sprintf("ready-during round %d (%s)", round, tunnelMode))
			if len(mgr.GetShares()) != 0 {
				t.Fatalf("round %d (%s): expected 0 shares after Close(), got %d", round, tunnelMode, len(mgr.GetShares()))
			}
			if mgr.Port() != 0 {
				t.Fatalf("round %d (%s): expected Port()==0 after Close(), got %d", round, tunnelMode, mgr.Port())
			}
			if delCalls.Load() != 1 {
				t.Fatalf("round %d (%s): expected 1 UPnP delete after Close(), got %d", round, tunnelMode, delCalls.Load())
			}

			select {
			case createErr := <-createErrCh:
				if !errors.Is(createErr, context.Canceled) {
					t.Fatalf("round %d (%s): expected context.Canceled, got %v", round, tunnelMode, createErr)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("round %d (%s): CreateShare did not return after Close()", round, tunnelMode)
			}
		}
	})

	t.Run("AfterCreateShareCompleted_NamedTunnel", func(t *testing.T) {
		rootTmpDir := t.TempDir()
		const rounds = 5

		for round := 0; round < rounds; round++ {
			roundAppDir := filepath.Join(rootTmpDir, fmt.Sprintf("ready_after_%d", round))
			binDir := filepath.Join(roundAppDir, "bin")
			if err := os.MkdirAll(binDir, 0755); err != nil {
				t.Fatalf("round %d MkdirAll binDir: %v", round, err)
			}
			pidFile := filepath.Join(roundAppDir, "cloudflared.pid")
			fakeBin := filepath.Join(binDir, "cloudflared")

			script := fmt.Sprintf(
				"#!/bin/sh\necho \"$$\" > %q\necho \"2026-11-17 INF Registered tunnel connection connIndex=0\" >&2\nexec %q 30\n",
				pidFile, sleepBin,
			)
			if err := os.WriteFile(fakeBin, []byte(script), 0755); err != nil {
				t.Fatalf("round %d WriteFile fake cloudflared: %v", round, err)
			}

			restoreAppdir := appdir.Override(roundAppDir)
			mgr := NewNCShareHostManager()
			mgr.SetStoragePath(filepath.Join(roundAppDir, "nc_shares.json"))
			shareDir := filepath.Join(roundAppDir, "share")
			if err := os.MkdirAll(shareDir, 0755); err != nil {
				restoreAppdir()
				t.Fatalf("round %d MkdirAll shareDir: %v", round, err)
			}

			var delCalls atomic.Int32
			mgr.upnpAddFunc = func(_ context.Context, internalPort, externalPort int, protocol, description string, leaseDuration int) (string, error) {
				return "203.0.113.51", nil
			}
			mgr.upnpDeleteFunc = func(_ context.Context, externalPort int, protocol string) error {
				delCalls.Add(1)
				return nil
			}
			mgr.discoverPublicIPFunc = func(ctx context.Context) (string, error) {
				return "203.0.113.51", nil
			}
			mgr.SetNetworkConfig(NCShareNetworkConfig{
				EnableUPnP:      true,
				IncludePublicIP: true,
				CloudflareToken: "cf-tok",
				PublicHost:      "host.example",
			})

			info, err := mgr.CreateShare(NCShareCreateRequest{
				LocalPath:    shareDir,
				Name:         fmt.Sprintf("CFReadyAfter_%d", round),
				Permission:   NCSharePermRO,
				EnableTunnel: true,
			})
			if err != nil {
				_ = mgr.Close()
				restoreAppdir()
				t.Fatalf("round %d CreateShare failed: %v", round, err)
			}
			if info.TunnelURL != "https://host.example" {
				_ = mgr.Close()
				restoreAppdir()
				t.Fatalf("round %d unexpected TunnelURL %q", round, info.TunnelURL)
			}

			pid, proc := waitForPIDAlive(t, pidFile, 5*time.Second)

			if err := mgr.Close(); err != nil {
				restoreAppdir()
				t.Fatalf("round %d Close() failed: %v", round, err)
			}
			restoreAppdir()

			assertPIDDeadImmediately(t, proc, pid, fmt.Sprintf("ready-after round %d", round))
			if len(mgr.GetShares()) != 0 {
				t.Fatalf("round %d expected 0 shares after Close(), got %d", round, len(mgr.GetShares()))
			}
			if mgr.Port() != 0 {
				t.Fatalf("round %d expected Port()==0 after Close(), got %d", round, mgr.Port())
			}
			if delCalls.Load() != 1 {
				t.Fatalf("round %d expected 1 UPnP delete after Close(), got %d", round, delCalls.Load())
			}
		}
	})
}

func TestNCShareHostManager_LoadPersistentSharesCloseRace(t *testing.T) {
	t.Parallel()

	tempDir := t.TempDir()
	storageFile := filepath.Join(tempDir, "nc_shares.json")
	shareDir := t.TempDir()

	storagePayload := NCShareStorageFile{
		Version: 1,
		Shares: []NCShareState{
			{
				ID:         "nc-persist-race",
				LocalPath:  shareDir,
				Name:       "PersistRace",
				Token:      strings.Repeat("a", 64),
				Permission: NCSharePermRO,
				Persistent: true,
				CreatedAt:  time.Now(),
			},
		},
	}
	raw, err := json.Marshal(storagePayload)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if err := os.WriteFile(storageFile, raw, 0600); err != nil {
		t.Fatalf("os.WriteFile: %v", err)
	}

	mgr := NewNCShareHostManager()
	mgr.SetStoragePath(storageFile)

	var delCalls atomic.Int32
	var addedPort atomic.Int32
	var deletedPort atomic.Int32
	upnpAdded := make(chan struct{})
	var upnpOnce sync.Once
	inLoadNet := make(chan struct{})
	var netOnce sync.Once

	mgr.upnpAddFunc = func(_ context.Context, internalPort, externalPort int, protocol, description string, leaseDuration int) (string, error) {
		addedPort.Store(int32(externalPort))
		upnpOnce.Do(func() { close(upnpAdded) })
		return "203.0.113.52", nil
	}
	mgr.upnpDeleteFunc = func(_ context.Context, externalPort int, protocol string) error {
		delCalls.Add(1)
		deletedPort.Store(int32(externalPort))
		return nil
	}
	mgr.discoverPublicIPFunc = func(ctx context.Context) (string, error) {
		netOnce.Do(func() { close(inLoadNet) })
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
		return "", ctx.Err()
	}

	mgr.SetNetworkConfig(NCShareNetworkConfig{
		EnableUPnP:      true,
		IncludePublicIP: true,
	})

	loadErrCh := make(chan error, 1)
	go func() {
		_, err := mgr.LoadPersistentShares()
		loadErrCh <- err
	}()

	select {
	case <-inLoadNet:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for LoadPersistentShares to enter network I/O")
	}
	select {
	case <-upnpAdded:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for UPnP add in LoadPersistentShares")
	}

	if err := mgr.Close(); err != nil {
		t.Fatalf("Close() failed: %v", err)
	}

	if len(mgr.GetShares()) != 0 {
		t.Fatalf("expected 0 shares immediately after Close(), got %d", len(mgr.GetShares()))
	}
	if mgr.Port() != 0 {
		t.Fatalf("expected Port()==0 immediately after Close(), got %d", mgr.Port())
	}
	if delCalls.Load() != 1 || deletedPort.Load() != addedPort.Load() {
		t.Fatalf("expected 1 UPnP delete for port %d immediately after Close(), got calls=%d port=%d",
			addedPort.Load(), delCalls.Load(), deletedPort.Load())
	}

	select {
	case loadErr := <-loadErrCh:
		if !errors.Is(loadErr, context.Canceled) {
			t.Fatalf("expected LoadPersistentShares error wrapping context.Canceled, got %v", loadErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("LoadPersistentShares did not return after Close()")
	}
}

func TestNCShareHostManager_LoadPersistentShares_PruningAndStorageRace(t *testing.T) {
	t.Parallel()

	tempDir := t.TempDir()
	storageFile1 := filepath.Join(tempDir, "nc_shares_1.json")
	storageFile2 := filepath.Join(tempDir, "nc_shares_2.json")
	existingDir := t.TempDir()
	missingDir := filepath.Join(tempDir, "does-not-exist")
	expiredAt := time.Now().Add(-1 * time.Hour)

	storagePayload := NCShareStorageFile{
		Version: 1,
		Shares: []NCShareState{
			{
				ID:         "nc-expired",
				LocalPath:  existingDir,
				Name:       "Expired",
				Token:      strings.Repeat("b", 64),
				Permission: NCSharePermRO,
				Persistent: true,
				CreatedAt:  time.Now().Add(-2 * time.Hour),
				ExpiresAt:  &expiredAt,
			},
			{
				ID:         "nc-missing",
				LocalPath:  missingDir,
				Name:       "Missing",
				Token:      strings.Repeat("c", 64),
				Permission: NCSharePermRO,
				Persistent: true,
				CreatedAt:  time.Now(),
			},
		},
	}
	raw, err := json.Marshal(storagePayload)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if err := os.WriteFile(storageFile1, raw, 0600); err != nil {
		t.Fatalf("WriteFile storageFile1: %v", err)
	}
	if err := os.WriteFile(storageFile2, raw, 0600); err != nil {
		t.Fatalf("WriteFile storageFile2: %v", err)
	}

	mgr := NewNCShareHostManager()
	defer mgr.Close()
	mgr.SetStoragePath(storageFile1)

	loaded, err := mgr.LoadPersistentShares()
	if err != nil {
		t.Fatalf("LoadPersistentShares failed: %v", err)
	}
	if len(loaded) != 0 {
		t.Fatalf("expected 0 loaded shares after pruning, got %d", len(loaded))
	}
	if mgr.Port() != 0 {
		t.Fatalf("expected server NOT to start when all shares pruned, got Port()=%d", mgr.Port())
	}

	// Concurrent SetStoragePath + LoadPersistentShares must be -race clean
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			if i%2 == 0 {
				mgr.SetStoragePath(storageFile1)
			} else {
				mgr.SetStoragePath(storageFile2)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			_, _ = mgr.LoadPersistentShares()
		}
	}()
	wg.Wait()
}

func TestNCShareHostManager_StartServerCloseRace(t *testing.T) {
	t.Parallel()

	for i := 0; i < 20; i++ {
		mgr := NewNCShareHostManager()
		mgr.SetStoragePath(filepath.Join(t.TempDir(), "nc_shares.json"))

		startCh := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-startCh
			_ = mgr.StartServer("")
		}()
		go func() {
			defer wg.Done()
			<-startCh
			_ = mgr.Close()
		}()
		close(startCh)
		wg.Wait()

		if mgr.Port() != 0 {
			t.Fatalf("iteration %d: expected Port()==0 after StartServer/Close race, got %d", i, mgr.Port())
		}
		if err := mgr.StartServer(""); !errors.Is(err, context.Canceled) {
			t.Fatalf("iteration %d: expected post-close StartServer to return context.Canceled, got %v", i, err)
		}
	}
}

type blockingStopTunnelProvider struct {
	inStop      chan struct{}
	inStopOnce  sync.Once
	releaseStop chan struct{}
}

func (b *blockingStopTunnelProvider) Name() string      { return "blocking_stop" }
func (b *blockingStopTunnelProvider) IsAvailable() bool { return true }
func (b *blockingStopTunnelProvider) Start(context.Context, int) (string, error) {
	return "", nil
}
func (b *blockingStopTunnelProvider) Stop() error {
	b.inStopOnce.Do(func() { close(b.inStop) })
	<-b.releaseStop
	return nil
}

func TestNCShareHostManager_StopShare_SynchronizesTunnelStopAndUPnP(t *testing.T) {
	t.Parallel()

	mgr := NewNCShareHostManager()
	mgr.SetStoragePath(filepath.Join(t.TempDir(), "nc_shares.json"))
	defer mgr.Close()

	var addCalls atomic.Int32
	var delCalls atomic.Int32
	var activeOnRouter atomic.Bool

	mgr.upnpAddFunc = func(_ context.Context, internalPort, externalPort int, protocol, description string, leaseDuration int) (string, error) {
		addCalls.Add(1)
		activeOnRouter.Store(true)
		return "203.0.113.60", nil
	}
	mgr.upnpDeleteFunc = func(_ context.Context, externalPort int, protocol string) error {
		delCalls.Add(1)
		activeOnRouter.Store(false)
		return nil
	}
	mgr.SetNetworkConfig(NCShareNetworkConfig{
		EnableUPnP:      true,
		IncludePublicIP: false,
	})

	dir1 := t.TempDir()
	dir2 := t.TempDir()

	s1, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:  dir1,
		Name:       "Share1",
		Permission: NCSharePermRO,
	})
	if err != nil {
		t.Fatalf("CreateShare S1: %v", err)
	}
	if addCalls.Load() != 1 || !activeOnRouter.Load() {
		t.Fatalf("expected UPnP active after S1, addCalls=%d active=%v", addCalls.Load(), activeOnRouter.Load())
	}

	inst1, ok := mgr.GetShare(s1.ShareID)
	if !ok || inst1.TunnelMgr == nil {
		t.Fatalf("expected S1 instance with TunnelMgr")
	}

	inTunnelStop := make(chan struct{})
	releaseTunnelStop := make(chan struct{})
	inst1.TunnelMgr.AddProvider(&blockingStopTunnelProvider{
		inStop:      inTunnelStop,
		releaseStop: releaseTunnelStop,
	})

	stopErrCh := make(chan error, 1)
	go func() {
		stopErrCh <- mgr.StopShare(s1.ShareID)
	}()

	select {
	case <-inTunnelStop:
	case <-time.After(2 * time.Second):
		close(releaseTunnelStop)
		t.Fatal("StopShare did not call tunnelMgr.Stop()")
	}

	// StopShare MUST NOT return until tunnelMgr.Stop() finishes
	select {
	case err := <-stopErrCh:
		close(releaseTunnelStop)
		t.Fatalf("StopShare returned early before tunnelMgr.Stop() finished (err=%v)", err)
	default:
	}

	// Concurrent CreateShare(S2) while StopShare(S1) is blocked in tunnelMgr.Stop()
	s2, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:  dir2,
		Name:       "Share2",
		Permission: NCSharePermRO,
	})
	if err != nil {
		close(releaseTunnelStop)
		t.Fatalf("CreateShare S2: %v", err)
	}
	if !activeOnRouter.Load() || addCalls.Load() != 2 {
		close(releaseTunnelStop)
		t.Fatalf("expected S2 to re-add UPnP mapping, addCalls=%d active=%v", addCalls.Load(), activeOnRouter.Load())
	}

	// Release StopShare(S1); it must NOT delete S2's newer UPnP mapping!
	close(releaseTunnelStop)
	select {
	case err := <-stopErrCh:
		if err != nil {
			t.Fatalf("StopShare S1 failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("StopShare S1 did not finish after releasing tunnel stop")
	}

	if !activeOnRouter.Load() || delCalls.Load() != 0 {
		t.Fatalf("delayed StopShare(S1) clobbered S2 UPnP mapping: active=%v delCalls=%d", activeOnRouter.Load(), delCalls.Load())
	}

	// Stopping S2 deletes the mapping once
	if err := mgr.StopShare(s2.ShareID); err != nil {
		t.Fatalf("StopShare S2 failed: %v", err)
	}
	if delCalls.Load() != 1 || activeOnRouter.Load() {
		t.Fatalf("expected 1 UPnP delete after StopShare(S2), delCalls=%d active=%v", delCalls.Load(), activeOnRouter.Load())
	}
}

func TestNCShareHostManager_StopShare_ByLocalPath(t *testing.T) {
	dir := t.TempDir()
	storageFile := filepath.Join(t.TempDir(), "nc_shares.json")

	mgr := NewNCShareHostManager()
	mgr.SetStoragePath(storageFile)
	t.Cleanup(func() { _ = mgr.Close() })

	if err := mgr.StartServer("127.0.0.1:0"); err != nil {
		t.Fatalf("StartServer failed: %v", err)
	}

	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    dir,
		Name:         "PathStopShare",
		Permission:   NCSharePermRO,
		Persistent:   true,
		EnableTunnel: false,
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}

	if shares := mgr.GetShares(); len(shares) != 1 {
		t.Fatalf("expected 1 active share, got %d", len(shares))
	}

	// Stopping via local path instead of share_id must remove the share and update persistence.
	if err := mgr.StopShare(dir); err != nil {
		t.Fatalf("StopShare(dir) failed: %v", err)
	}

	if shares := mgr.GetShares(); len(shares) != 0 {
		t.Fatalf("expected 0 shares after StopShare(dir), got %d: %+v", len(shares), shares)
	}
	if _, ok := mgr.GetShare(info.ShareID); ok {
		t.Fatalf("share %q still present in manager map after StopShare(dir)", info.ShareID)
	}

	raw, err := os.ReadFile(storageFile)
	if err != nil {
		t.Fatalf("ReadFile(%s) failed: %v", storageFile, err)
	}
	var sf NCShareStorageFile
	if err := json.Unmarshal(raw, &sf); err != nil {
		t.Fatalf("Unmarshal storage file failed: %v", err)
	}
	if len(sf.Shares) != 0 {
		t.Fatalf("expected 0 persistent shares on disk after StopShare(dir), got %d", len(sf.Shares))
	}
}

func countBrowseEvents(m *NCShareHostManager, shareID string) int {
	n := 0
	for _, ev := range m.activityBuffer.GetRecent(shareID, 500) {
		if ev.Action == NCShareActionBrowse {
			n++
		}
	}
	return n
}

func TestNCShareScanIDSingleActivity(t *testing.T) {
	mgr, src, info, _ := setupNCShareClientFixture(t, NCSharePermRW, "")
	ctx := context.Background()
	base := countBrowseEvents(mgr, info.ShareID)

	scanCtx := WithNCShareScanID(ctx, "scan-aaa")
	for i := 0; i < 5; i++ {
		if _, err := src.List(scanCtx, "/"); err != nil {
			t.Fatalf("List: %v", err)
		}
	}
	if got := countBrowseEvents(mgr, info.ShareID) - base; got != 1 {
		t.Fatalf("aynı tarama kimliğiyle 5 liste: 1 etkinlik beklenir, %d", got)
	}

	// Başka kimlik yeniden kaydedilir.
	if _, err := src.List(WithNCShareScanID(ctx, "scan-bbb"), "/"); err != nil {
		t.Fatal(err)
	}
	if got := countBrowseEvents(mgr, info.ShareID) - base; got != 2 {
		t.Fatalf("yeni kimlik: 2 etkinlik beklenir, %d", got)
	}

	// Başlıksız istekler eskisi gibi.
	for i := 0; i < 2; i++ {
		if _, err := src.List(ctx, "/"); err != nil {
			t.Fatal(err)
		}
	}
	if got := countBrowseEvents(mgr, info.ShareID) - base; got != 4 {
		t.Fatalf("başlıksız 2 liste: toplam 4 etkinlik beklenir, %d", got)
	}
}

func TestNCShareScanIDBounded(t *testing.T) {
	m := &NCShareHostManager{}
	long := strings.Repeat("a", 65)
	for i := 0; i < 3; i++ {
		if !m.firstRequestForScan("s", long) {
			t.Fatal("aşırı uzun kimlik başlıksız gibi davranmalı")
		}
	}
	if !m.firstRequestForScan("s", "bad id!") || !m.firstRequestForScan("s", "bad id!") {
		t.Fatal("geçersiz karakterli kimlik başlıksız gibi davranmalı")
	}
	if len(m.scanSeen) != 0 {
		t.Fatalf("geçersiz kimlikler saklanmamalı: %d", len(m.scanSeen))
	}
	for i := 0; i < ncShareScanIDMax+50; i++ {
		if !m.firstRequestForScan("s", fmt.Sprintf("id-%d", i)) {
			t.Fatalf("yeni kimlik ilk istek sayılmalı: %d", i)
		}
	}
	if len(m.scanSeen) != ncShareScanIDMax {
		t.Fatalf("üst sınır %d olmalı, %d", ncShareScanIDMax, len(m.scanSeen))
	}
	// Saklanmayan kimlik her seferinde kaydedilir; saklanan bastırılır.
	if !m.firstRequestForScan("s", "id-5000") || !m.firstRequestForScan("s", "id-5000") {
		t.Fatal("saklanmayan kimlik her istekte kaydedilmeli")
	}
	if m.firstRequestForScan("s", "id-0") {
		t.Fatal("saklanan kimlik ikinci kez kaydedilmemeli")
	}
}
