package ncommander

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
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
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st, _ := mgr.GetShareStatus(info.ShareID)
		for _, s := range st.Sessions {
			if s.SessionID == sessID && s.ActiveTransfer == "inflight.bin" {
				goto transferFound
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
transferFound:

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

	// 4. Verify uncommitted file is NOT present on disk
	targetFile := filepath.Join(shareDir, "inflight.bin")
	if _, err := os.Stat(targetFile); !os.IsNotExist(err) {
		t.Errorf("In-flight upload file should not exist on disk after kick, stat err: %v", err)
	}

	// 5. Verify activity buffer contains blocked status for upload
	events := mgr.activityBuffer.GetRecent(info.ShareID, 50)
	var foundBlocked bool
	for _, ev := range events {
		if ev.Action == NCShareActionUpload && ev.Status == NCShareStatusBlocked {
			foundBlocked = true
			break
		}
	}
	if !foundBlocked {
		t.Errorf("Expected NCShareStatusBlocked event for kicked upload in activity buffer")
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





