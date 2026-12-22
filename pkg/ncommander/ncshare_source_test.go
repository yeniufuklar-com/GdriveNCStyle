package ncommander

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/config"
)

func setupNCShareClientFixture(t *testing.T, perm string, pin string) (*NCShareHostManager, *NCShareFileSource, *NCShareInfo, string) {
	t.Helper()
	dir := t.TempDir()

	// Create test file structure:
	// /welcome.txt (13 bytes)
	// /documents/report.pdf (32 bytes)
	// /empty_dir/
	if err := os.WriteFile(filepath.Join(dir, "welcome.txt"), []byte("Hello NCShare"), 0644); err != nil {
		t.Fatalf("Failed to create welcome.txt: %v", err)
	}
	subDir := filepath.Join(dir, "documents")
	if err := os.Mkdir(subDir, 0755); err != nil {
		t.Fatalf("Failed to create documents dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "report.pdf"), []byte("%PDF-1.4 sample content 12345678"), 0644); err != nil {
		t.Fatalf("Failed to create report.pdf: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "empty_dir"), 0755); err != nil {
		t.Fatalf("Failed to create empty_dir: %v", err)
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
		Name:         "ClientFixtureShare",
		Permission:   perm,
		PIN:          pin,
		EnableTunnel: false,
		Persistent:   false,
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}

	profile := config.RemoteServerProfile{
		ID:          "prof_" + info.ShareID,
		Name:        info.Name,
		Protocol:    string(SourceNCShare),
		MagnetURI:   info.MagnetURI,
		Password:    pin,
		ClientAlias: "TestRunner",
	}

	src, err := NewNCShareFileSource(profile)
	if err != nil {
		t.Fatalf("NewNCShareFileSource failed: %v", err)
	}
	t.Cleanup(func() {
		_ = src.Close()
	})

	return mgr, src, info, dir
}

// -----------------------------------------------------------------------------
// Test 1: Kind and Identity
// -----------------------------------------------------------------------------
func TestNCShareSource_KindAndIdentity(t *testing.T) {
	_, src, info, _ := setupNCShareClientFixture(t, NCSharePermRW, "")

	if src.Kind() != SourceNCShare {
		t.Fatalf("Expected Kind %q, got %q", SourceNCShare, src.Kind())
	}
	if src.ShareID() != info.ShareID {
		t.Fatalf("Expected ShareID %q, got %q", info.ShareID, src.ShareID())
	}
	if src.MagnetURI() != info.MagnetURI {
		t.Fatalf("Expected MagnetURI %q, got %q", info.MagnetURI, src.MagnetURI())
	}
	prof := src.GetProfile()
	if prof.ID != "prof_"+info.ShareID {
		t.Fatalf("Expected profile ID %q, got %q", "prof_"+info.ShareID, prof.ID)
	}
	payload := src.Payload()
	if payload.ShareID != info.ShareID {
		t.Fatalf("Expected payload ShareID %q, got %q", info.ShareID, payload.ShareID)
	}
}

// -----------------------------------------------------------------------------
// Test 2: List Directory
// -----------------------------------------------------------------------------
func TestNCShareSource_List(t *testing.T) {
	ctx := context.Background()
	_, src, _, _ := setupNCShareClientFixture(t, NCSharePermRW, "")

	// 1. List root
	entries, err := src.List(ctx, "/")
	if err != nil {
		t.Fatalf("List('/') failed: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("Expected 3 entries in root, got %d: %+v", len(entries), entries)
	}

	// First two should be directories (documents, empty_dir) due to sorting, then welcome.txt
	if !entries[0].IsDir || !entries[1].IsDir {
		t.Fatalf("Expected directories first in sort order, got entries[0].IsDir=%v, entries[1].IsDir=%v", entries[0].IsDir, entries[1].IsDir)
	}

	welcomeFound := false
	for _, e := range entries {
		if e.Name == "welcome.txt" {
			welcomeFound = true
			if e.IsDir {
				t.Fatalf("welcome.txt should not be a directory")
			}
			if e.Size != 13 {
				t.Fatalf("Expected size 13, got %d", e.Size)
			}
			if !strings.HasPrefix(e.FullPath, "/") {
				t.Fatalf("Expected leading slash in FullPath: %s", e.FullPath)
			}
		}
	}
	if !welcomeFound {
		t.Fatalf("welcome.txt was not found in root listing")
	}

	// 2. List subfolder /documents
	subEntries, err := src.List(ctx, "/documents")
	if err != nil {
		t.Fatalf("List('/documents') failed: %v", err)
	}
	if len(subEntries) != 1 {
		t.Fatalf("Expected 1 entry in /documents, got %d", len(subEntries))
	}
	if subEntries[0].Name != "report.pdf" {
		t.Fatalf("Expected report.pdf, got %s", subEntries[0].Name)
	}
	if subEntries[0].FullPath != "/documents/report.pdf" {
		t.Fatalf("Expected FullPath /documents/report.pdf, got %s", subEntries[0].FullPath)
	}
}

// -----------------------------------------------------------------------------
// Test 3: Stat and Exists
// -----------------------------------------------------------------------------
func TestNCShareSource_StatAndExists(t *testing.T) {
	ctx := context.Background()
	_, src, _, _ := setupNCShareClientFixture(t, NCSharePermRW, "")

	// 1. Stat root
	rootStat, err := src.Stat(ctx, "/")
	if err != nil {
		t.Fatalf("Stat('/') failed: %v", err)
	}
	if !rootStat.IsDir {
		t.Fatalf("Expected root to be a directory")
	}

	// 2. Stat file
	fileStat, err := src.Stat(ctx, "/welcome.txt")
	if err != nil {
		t.Fatalf("Stat('/welcome.txt') failed: %v", err)
	}
	if fileStat.IsDir {
		t.Fatalf("Expected /welcome.txt to be a file")
	}
	if fileStat.Size != 13 {
		t.Fatalf("Expected size 13, got %d", fileStat.Size)
	}

	// 3. Exists
	ex, err := src.Exists(ctx, "/welcome.txt")
	if err != nil || !ex {
		t.Fatalf("Expected Exists('/welcome.txt') == true, got %v, err=%v", ex, err)
	}

	exDir, err := src.Exists(ctx, "/documents")
	if err != nil || !exDir {
		t.Fatalf("Expected Exists('/documents') == true, got %v, err=%v", exDir, err)
	}

	exRoot, err := src.Exists(ctx, "/")
	if err != nil || !exRoot {
		t.Fatalf("Expected Exists('/') == true, got %v, err=%v", exRoot, err)
	}

	exMissing, err := src.Exists(ctx, "/nonexistent.txt")
	if err != nil || exMissing {
		t.Fatalf("Expected Exists('/nonexistent.txt') == false, got %v, err=%v", exMissing, err)
	}

	// 4. Missing file Stat must return os.ErrNotExist
	_, err = src.Stat(ctx, "/nonexistent.txt")
	if err == nil {
		t.Fatalf("Expected error for missing file stat, got nil")
	}
	if !errors.Is(err, os.ErrNotExist) && !os.IsNotExist(err) {
		t.Fatalf("Expected os.ErrNotExist, got: %v", err)
	}
}

// -----------------------------------------------------------------------------
// Test 4: Download with Progress
// -----------------------------------------------------------------------------
func TestNCShareSource_Download_SuccessAndProgress(t *testing.T) {
	ctx := context.Background()
	_, src, _, _ := setupNCShareClientFixture(t, NCSharePermRW, "")

	var buf bytes.Buffer
	var lastTransferred, lastTotal int64
	progressCalls := 0

	err := src.Download(ctx, "/welcome.txt", &buf, func(transferred int64, total int64) {
		progressCalls++
		lastTransferred = transferred
		lastTotal = total
	})
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}

	if buf.String() != "Hello NCShare" {
		t.Fatalf("Expected content 'Hello NCShare', got %q", buf.String())
	}
	if progressCalls == 0 {
		t.Fatalf("Progress callback was not invoked")
	}
	if lastTransferred != 13 || lastTotal != 13 {
		t.Fatalf("Expected progress (13, 13), got (%d, %d)", lastTransferred, lastTotal)
	}
}

// -----------------------------------------------------------------------------
// Test 5: Download Context Cancellation
// -----------------------------------------------------------------------------
func TestNCShareSource_Download_ContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // canceled before call

	_, src, _, _ := setupNCShareClientFixture(t, NCSharePermRW, "")
	var buf bytes.Buffer
	err := src.Download(ctx, "/welcome.txt", &buf, nil)
	if err == nil {
		t.Fatalf("Expected error on canceled context, got nil")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Expected context.Canceled, got: %v", err)
	}
}

// -----------------------------------------------------------------------------
// Test 6: Upload with ModTime
// -----------------------------------------------------------------------------
func TestNCShareSource_Upload_SuccessAndModTime(t *testing.T) {
	ctx := context.Background()
	_, src, _, hostDir := setupNCShareClientFixture(t, NCSharePermRW, "")

	content := "Line 1\nLine 2\nLine 3"
	modTime := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)

	var lastTransferred, lastTotal int64
	err := src.Upload(ctx, strings.NewReader(content), "/uploaded_dir/test.txt", int64(len(content)), &modTime, func(transferred, total int64) {
		lastTransferred = transferred
		lastTotal = total
	})
	if err != nil {
		t.Fatalf("Upload failed: %v", err)
	}

	if lastTransferred != int64(len(content)) || lastTotal != int64(len(content)) {
		t.Fatalf("Expected progress (%d, %d), got (%d, %d)", len(content), len(content), lastTransferred, lastTotal)
	}

	// Verify file on host disk
	hostPath := filepath.Join(hostDir, "uploaded_dir", "test.txt")
	data, err := os.ReadFile(hostPath)
	if err != nil {
		t.Fatalf("Failed to read uploaded file on host: %v", err)
	}
	if string(data) != content {
		t.Fatalf("Expected host content %q, got %q", content, string(data))
	}

	fi, err := os.Stat(hostPath)
	if err != nil {
		t.Fatalf("Failed to stat uploaded file: %v", err)
	}
	if fi.ModTime().Unix() != modTime.Unix() {
		t.Fatalf("Expected modTime %v, got %v", modTime.Unix(), fi.ModTime().Unix())
	}
}

// -----------------------------------------------------------------------------
// Test 7: Directory Lifecycle (Create, RemoveEmpty)
// -----------------------------------------------------------------------------
func TestNCShareSource_DirectoryLifecycle(t *testing.T) {
	ctx := context.Background()
	_, src, _, hostDir := setupNCShareClientFixture(t, NCSharePermRW, "")

	// 1. Create directory hierarchy
	err := src.CreateDirectory(ctx, "/deep/nested/subfolder")
	if err != nil {
		t.Fatalf("CreateDirectory failed: %v", err)
	}

	hostDeep := filepath.Join(hostDir, "deep", "nested", "subfolder")
	if fi, err := os.Stat(hostDeep); err != nil || !fi.IsDir() {
		t.Fatalf("Expected deep directory on host, err=%v", err)
	}

	// 2. Remove empty directory
	err = src.RemoveEmptyDirectory(ctx, "/deep/nested/subfolder")
	if err != nil {
		t.Fatalf("RemoveEmptyDirectory failed: %v", err)
	}
	if _, err := os.Stat(hostDeep); !os.IsNotExist(err) {
		t.Fatalf("Expected removed empty directory to not exist, err=%v", err)
	}

	// 3. Remove non-empty directory should fail with ErrDirNotEmpty
	err = src.RemoveEmptyDirectory(ctx, "/documents")
	if err == nil {
		t.Fatalf("Expected ErrDirNotEmpty for non-empty directory, got nil")
	}
	if !errors.Is(err, ErrDirNotEmpty) {
		t.Fatalf("Expected ErrDirNotEmpty, got: %v", err)
	}
}

// -----------------------------------------------------------------------------
// Test 8: Delete File and Directory
// -----------------------------------------------------------------------------
func TestNCShareSource_Delete(t *testing.T) {
	ctx := context.Background()
	_, src, _, hostDir := setupNCShareClientFixture(t, NCSharePermRW, "")

	// 1. Delete file
	err := src.Delete(ctx, "/welcome.txt")
	if err != nil {
		t.Fatalf("Delete file failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(hostDir, "welcome.txt")); !os.IsNotExist(err) {
		t.Fatalf("Expected welcome.txt deleted from host, err=%v", err)
	}

	// 2. Delete directory tree
	err = src.Delete(ctx, "/documents")
	if err != nil {
		t.Fatalf("Delete directory failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(hostDir, "documents")); !os.IsNotExist(err) {
		t.Fatalf("Expected documents folder deleted from host, err=%v", err)
	}

	// 3. Delete root must fail with ErrPermissionDenied
	err = src.Delete(ctx, "/")
	if err == nil {
		t.Fatalf("Expected error deleting root directory, got nil")
	}
	if !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("Expected ErrPermissionDenied, got: %v", err)
	}
}

// -----------------------------------------------------------------------------
// Test 9: Rename
// -----------------------------------------------------------------------------
func TestNCShareSource_Rename(t *testing.T) {
	ctx := context.Background()
	_, src, _, hostDir := setupNCShareClientFixture(t, NCSharePermRW, "")

	// 1. Valid rename
	err := src.Rename(ctx, "/welcome.txt", "greetings.txt")
	if err != nil {
		t.Fatalf("Rename failed: %v", err)
	}

	if _, err := os.Stat(filepath.Join(hostDir, "welcome.txt")); !os.IsNotExist(err) {
		t.Fatalf("Expected old file removed, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(hostDir, "greetings.txt")); err != nil {
		t.Fatalf("Expected new file greetings.txt on host, err=%v", err)
	}

	// 2. Invalid rename with separator
	err = src.Rename(ctx, "/greetings.txt", "sub/evil.txt")
	if err == nil {
		t.Fatalf("Expected error renaming with path separator, got nil")
	}

	// 3. Rename root
	err = src.Rename(ctx, "/", "newroot")
	if err == nil {
		t.Fatalf("Expected error renaming root, got nil")
	}
	if !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("Expected ErrPermissionDenied, got: %v", err)
	}
}

// -----------------------------------------------------------------------------
// Test 10: GetContent and SaveContent
// -----------------------------------------------------------------------------
func TestNCShareSource_Content(t *testing.T) {
	ctx := context.Background()
	_, src, _, _ := setupNCShareClientFixture(t, NCSharePermRW, "")

	// 1. Get initial content
	content, err := src.GetContent(ctx, "/welcome.txt")
	if err != nil {
		t.Fatalf("GetContent failed: %v", err)
	}
	if content != "Hello NCShare" {
		t.Fatalf("Expected 'Hello NCShare', got %q", content)
	}

	// 2. Save new content
	newContent := "Updated via SaveContent API"
	err = src.SaveContent(ctx, "/welcome.txt", newContent)
	if err != nil {
		t.Fatalf("SaveContent failed: %v", err)
	}

	// 3. Read back
	content2, err := src.GetContent(ctx, "/welcome.txt")
	if err != nil {
		t.Fatalf("GetContent after save failed: %v", err)
	}
	if content2 != newContent {
		t.Fatalf("Expected %q, got %q", newContent, content2)
	}
}

// -----------------------------------------------------------------------------
// Test 11: OpenDefault
// -----------------------------------------------------------------------------
func TestNCShareSource_OpenDefault(t *testing.T) {
	ctx := context.Background()
	_, src, _, _ := setupNCShareClientFixture(t, NCSharePermRW, "")

	prev := launchDefaultApp
	var launchedPath string
	launchDefaultApp = func(localPath string) error {
		launchedPath = localPath
		return nil
	}
	t.Cleanup(func() {
		launchDefaultApp = prev
	})

	err := src.OpenDefault(ctx, "/welcome.txt")
	if err != nil {
		t.Fatalf("OpenDefault failed: %v", err)
	}

	if launchedPath == "" {
		t.Fatalf("launchDefaultApp was not called")
	}

	data, err := os.ReadFile(launchedPath)
	if err != nil {
		t.Fatalf("Failed to read launched file: %v", err)
	}
	if string(data) != "Hello NCShare" {
		t.Fatalf("Expected launched file content 'Hello NCShare', got %q", string(data))
	}
}

// -----------------------------------------------------------------------------
// Test 12: Permission Matrix — Read Only (ro)
// -----------------------------------------------------------------------------
func TestNCShareSource_Permissions_RO(t *testing.T) {
	ctx := context.Background()
	_, src, _, _ := setupNCShareClientFixture(t, NCSharePermRO, "")

	// Reads must SUCCEED
	if _, err := src.List(ctx, "/"); err != nil {
		t.Fatalf("List failed in ro mode: %v", err)
	}
	if _, err := src.Stat(ctx, "/welcome.txt"); err != nil {
		t.Fatalf("Stat failed in ro mode: %v", err)
	}
	var buf bytes.Buffer
	if err := src.Download(ctx, "/welcome.txt", &buf, nil); err != nil {
		t.Fatalf("Download failed in ro mode: %v", err)
	}
	if _, err := src.GetContent(ctx, "/welcome.txt"); err != nil {
		t.Fatalf("GetContent failed in ro mode: %v", err)
	}

	// Mutations must FAIL with ErrPermissionDenied
	if err := src.Upload(ctx, strings.NewReader("bad"), "/bad.txt", 3, nil, nil); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("Upload: expected ErrPermissionDenied, got: %v", err)
	}
	if err := src.Delete(ctx, "/welcome.txt"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("Delete: expected ErrPermissionDenied, got: %v", err)
	}
	if err := src.CreateDirectory(ctx, "/bad_dir"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("CreateDirectory: expected ErrPermissionDenied, got: %v", err)
	}
	if err := src.RemoveEmptyDirectory(ctx, "/empty_dir"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("RemoveEmptyDirectory: expected ErrPermissionDenied, got: %v", err)
	}
	if err := src.Rename(ctx, "/welcome.txt", "rename.txt"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("Rename: expected ErrPermissionDenied, got: %v", err)
	}
	if err := src.SaveContent(ctx, "/welcome.txt", "new"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("SaveContent: expected ErrPermissionDenied, got: %v", err)
	}
}

// -----------------------------------------------------------------------------
// Test 13: Permission Matrix — Drop Mode (drop)
// -----------------------------------------------------------------------------
func TestNCShareSource_Permissions_Drop(t *testing.T) {
	ctx := context.Background()
	_, src, _, _ := setupNCShareClientFixture(t, NCSharePermDrop, "")

	// Reads must succeed
	if _, err := src.List(ctx, "/"); err != nil {
		t.Fatalf("List failed in drop mode: %v", err)
	}

	// New upload must SUCCEED
	newContent := "drop content"
	if err := src.Upload(ctx, strings.NewReader(newContent), "/drop_new.txt", int64(len(newContent)), nil, nil); err != nil {
		t.Fatalf("Upload new file failed in drop mode: %v", err)
	}

	// Overwrite upload must FAIL with ErrConflictExists
	if err := src.Upload(ctx, strings.NewReader("overwrite"), "/welcome.txt", 9, nil, nil); !errors.Is(err, ErrConflictExists) {
		t.Fatalf("Upload overwrite: expected ErrConflictExists, got: %v", err)
	}

	// Delete and Rename must FAIL with ErrPermissionDenied
	if err := src.Delete(ctx, "/welcome.txt"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("Delete: expected ErrPermissionDenied, got: %v", err)
	}
	if err := src.Rename(ctx, "/welcome.txt", "hacked.txt"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("Rename: expected ErrPermissionDenied, got: %v", err)
	}
}

// -----------------------------------------------------------------------------
// Test 14: PIN Authentication & Lockout
// -----------------------------------------------------------------------------
func TestNCShareSource_PINAuthentication(t *testing.T) {
	ctx := context.Background()
	mgr, validSrc, info, _ := setupNCShareClientFixture(t, NCSharePermRW, "8421")

	// 1. Valid PIN client succeeds
	if _, err := validSrc.List(ctx, "/"); err != nil {
		t.Fatalf("Valid PIN client failed: %v", err)
	}

	// 2. Wrong PIN client fails with ErrInvalidPIN
	badProf := config.RemoteServerProfile{
		ID:          "prof_bad_pin",
		Protocol:    string(SourceNCShare),
		MagnetURI:   info.MagnetURI,
		Password:    "9999", // wrong PIN
		ClientAlias: "BadPINClient",
	}
	badSrc, err := NewNCShareFileSource(badProf)
	if err != nil {
		t.Fatalf("NewNCShareFileSource failed: %v", err)
	}
	defer badSrc.Close()

	// Failed attempts: initial endpoint probe is failure #1.
	// 3 additional List requests produce failures #2, #3, #4 (each returning ErrInvalidPIN).
	for i := 1; i <= 3; i++ {
		_, err := badSrc.List(ctx, "/")
		if !errors.Is(err, ErrInvalidPIN) {
			t.Fatalf("Attempt %d: expected ErrInvalidPIN, got: %v", i, err)
		}
	}

	// The 5th failed attempt triggers lockout -> ErrPINLocked
	_, lockErr := badSrc.List(ctx, "/")
	if !errors.Is(lockErr, ErrPINLocked) {
		t.Fatalf("5th failed attempt: expected ErrPINLocked, got: %v", lockErr)
	}

	// Reset limiter on manager so subsequent tests are clean
	mgr.limiter = NewPINRateLimiter()
}

// -----------------------------------------------------------------------------
// Test 15: Session Revocation (Kick)
// -----------------------------------------------------------------------------
func TestNCShareSource_SessionRevocation(t *testing.T) {
	ctx := context.Background()
	mgr, src, info, _ := setupNCShareClientFixture(t, NCSharePermRW, "")

	// 1. Perform request to create active session
	if _, err := src.List(ctx, "/"); err != nil {
		t.Fatalf("Initial List failed: %v", err)
	}

	// Retrieve session ID from manager
	mgr.mu.RLock()
	inst := mgr.shares[info.ShareID]
	var targetSessID string
	inst.mu.RLock()
	for sessID := range inst.Sessions {
		targetSessID = sessID
		break
	}
	inst.mu.RUnlock()
	mgr.mu.RUnlock()

	if targetSessID == "" {
		t.Fatalf("No session was created on host instance")
	}

	// 2. Host kicks session
	if err := mgr.KickSession(info.ShareID, targetSessID); err != nil {
		t.Fatalf("KickSession failed: %v", err)
	}

	// 3. Subsequent request receives ErrSessionRevoked
	_, err := src.List(ctx, "/")
	if err == nil {
		t.Fatalf("Expected ErrSessionRevoked, got nil")
	}
	if !errors.Is(err, ErrSessionRevoked) {
		t.Fatalf("Expected ErrSessionRevoked, got: %v", err)
	}
}

// -----------------------------------------------------------------------------
// Test 16: Manager Integration & Routing
// -----------------------------------------------------------------------------
func TestNCShareSource_ManagerIntegration(t *testing.T) {
	ctx := context.Background()
	_, _, info, _ := setupNCShareClientFixture(t, NCSharePermRW, "")

	mgr := NewManager(nil, nil, nil)

	profile := config.RemoteServerProfile{
		ID:          "nc_prof_test_1",
		Name:        "TestShareProfile",
		Protocol:    string(SourceNCShare),
		MagnetURI:   info.MagnetURI,
		ClientAlias: "ManagerTestClient",
	}

	// 1. RegisterRemoteProfile
	fs := mgr.RegisterRemoteProfile(profile)
	if fs == nil || fs.Kind() != SourceNCShare {
		t.Fatalf("RegisterRemoteProfile failed: %+v", fs)
	}

	// 2. TestConnection
	ok, err := mgr.TestConnection(ctx, profile)
	if err != nil || !ok {
		t.Fatalf("TestConnection failed: ok=%v, err=%v", ok, err)
	}

	// 3. GetSource variations
	// 3a. Bare "ncshare"
	s1, err := mgr.GetSource("ncshare")
	if err != nil || s1 == nil {
		t.Fatalf("GetSource('ncshare') failed: %v", err)
	}

	// 3b. "profile:nc_prof_test_1"
	s2, err := mgr.GetSource("profile:nc_prof_test_1")
	if err != nil || s2 == nil {
		t.Fatalf("GetSource('profile:...') failed: %v", err)
	}

	// 3c. "ncshare:nc_prof_test_1" and "ncshare:<shareID>"
	s3, err := mgr.GetSource("ncshare:" + info.ShareID)
	if err != nil || s3 == nil {
		t.Fatalf("GetSource('ncshare:<shareID>') failed: %v", err)
	}

	// 3d. Direct magnet URI
	s4, err := mgr.GetSource(info.MagnetURI)
	if err != nil || s4 == nil {
		t.Fatalf("GetSource(magnetURI) failed: %v", err)
	}

	// 4. Test isSameBackendInstance
	te := &TransferEngine{}
	if !te.isSameBackendInstance(s1, s2) {
		t.Fatalf("isSameBackendInstance should return true for same share backend")
	}

	// Create another different share
	otherDir := t.TempDir()
	hostMgr := NewNCShareHostManager()
	t.Cleanup(func() { _ = hostMgr.Close() })
	if err := hostMgr.StartServer("127.0.0.1:0"); err != nil {
		t.Fatalf("hostMgr StartServer failed: %v", err)
	}
	otherInfo, err := hostMgr.CreateShare(NCShareCreateRequest{
		LocalPath:    otherDir,
		Name:         "OtherShare",
		Permission:   NCSharePermRW,
		EnableTunnel: false,
	})
	if err != nil {
		t.Fatalf("CreateShare other failed: %v", err)
	}
	otherProf := config.RemoteServerProfile{
		ID:        "other_prof",
		Protocol:  string(SourceNCShare),
		MagnetURI: otherInfo.MagnetURI,
	}
	otherFs := mgr.RegisterRemoteProfile(otherProf)

	if te.isSameBackendInstance(s1, otherFs) {
		t.Fatalf("isSameBackendInstance should return false for different shares")
	}

	// 5. RemoveRemoteProfile must remove profile ID and any alias keys pointing to the same source
	mgr.RemoveRemoteProfile("other_prof")
	if _, err := mgr.GetSource("profile:other_prof"); err == nil {
		t.Fatalf("Expected error for profile:other_prof after RemoveRemoteProfile, got nil")
	}
	if _, err := mgr.GetSource(string(SourceNCShare)); err == nil {
		t.Fatalf("Expected error for alias key %q after RemoveRemoteProfile, got nil", SourceNCShare)
	}
	if _, err := mgr.GetSource("ncshare:" + otherInfo.ShareID); err == nil {
		t.Fatalf("Expected error for share alias key ncshare:%s after RemoveRemoteProfile, got nil", otherInfo.ShareID)
	}

	mgr.RemoveRemoteProfile("nc_prof_test_1")
	if _, err := mgr.GetSource("profile:nc_prof_test_1"); err == nil {
		t.Fatalf("Expected error after RemoveRemoteProfile, got nil")
	}
}

// -----------------------------------------------------------------------------
// Test 17: DirCreationTracker (Tracked Directory Creation)
// -----------------------------------------------------------------------------
func TestNCShareSource_DirCreationTracker(t *testing.T) {
	ctx := context.Background()
	_, src, _, _ := setupNCShareClientFixture(t, NCSharePermRW, "")

	// Compile-time check
	var tracker DirCreationTracker = src

	// Create new levels
	created, err := tracker.CreateDirectoryTracked(ctx, "/level1/level2/level3")
	if err != nil {
		t.Fatalf("CreateDirectoryTracked failed: %v", err)
	}
	if len(created) != 3 {
		t.Fatalf("Expected 3 created levels, got %d: %+v", len(created), created)
	}

	// Calling again should report 0 newly created
	createdAgain, err := tracker.CreateDirectoryTracked(ctx, "/level1/level2/level3")
	if err != nil {
		t.Fatalf("CreateDirectoryTracked 2nd call failed: %v", err)
	}
	if len(createdAgain) != 0 {
		t.Fatalf("Expected 0 created levels on duplicate call, got %d: %+v", len(createdAgain), createdAgain)
	}

	// RemoveEmptyDir alias
	if err := src.RemoveEmptyDir(ctx, "/level1/level2/level3"); err != nil {
		t.Fatalf("RemoveEmptyDir failed: %v", err)
	}
}

// -----------------------------------------------------------------------------
// Test 18: TLS Fingerprint Verification
// -----------------------------------------------------------------------------
func TestNCShareSource_TLSFingerprint(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tls_file.txt"), []byte("TLS secret"), 0644); err != nil {
		t.Fatalf("Failed to create file: %v", err)
	}

	hostMgr := NewNCShareHostManager()
	hostMgr.useTLS = true // Force HTTPS with in-memory self-signed cert
	t.Cleanup(func() { _ = hostMgr.Close() })

	if err := hostMgr.StartServer("127.0.0.1:0"); err != nil {
		t.Fatalf("StartServer TLS failed: %v", err)
	}

	info, err := hostMgr.CreateShare(NCShareCreateRequest{
		LocalPath:    dir,
		Name:         "TLSShare",
		Permission:   NCSharePermRW,
		EnableTunnel: false,
	})
	if err != nil {
		t.Fatalf("CreateShare TLS failed: %v", err)
	}

	// 1. Client with valid pinned fingerprint connects successfully
	validProfile := config.RemoteServerProfile{
		ID:        "tls_valid",
		Protocol:  string(SourceNCShare),
		MagnetURI: info.MagnetURI,
	}
	validSrc, err := NewNCShareFileSource(validProfile)
	if err != nil {
		t.Fatalf("NewNCShareFileSource TLS valid failed: %v", err)
	}
	defer validSrc.Close()

	entries, err := validSrc.List(ctx, "/")
	if err != nil {
		t.Fatalf("Valid TLS List failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "tls_file.txt" {
		t.Fatalf("Expected tls_file.txt, got %+v", entries)
	}

	// 2. Client with mismatching fingerprint fails TLS handshake
	badPayload := validSrc.Payload()
	badPayload.Fingerprint = "SHA256:mismatched_bogus_fingerprint_hash_here_12345"
	badMagnet, err := FormatMagnetURI(badPayload, "TamperedCertShare")
	if err != nil {
		t.Fatalf("FormatMagnetURI failed: %v", err)
	}

	badProfile := config.RemoteServerProfile{
		ID:        "tls_tampered",
		Protocol:  string(SourceNCShare),
		MagnetURI: badMagnet,
	}
	badSrc, err := NewNCShareFileSource(badProfile)
	if err != nil {
		t.Fatalf("NewNCShareFileSource TLS tampered failed: %v", err)
	}
	defer badSrc.Close()

	_, err = badSrc.List(ctx, "/")
	if err == nil {
		t.Fatalf("Expected TLS fingerprint mismatch error, got nil")
	}
	if !strings.Contains(err.Error(), HostKeyMismatchMarker) {
		t.Fatalf("Expected error containing %s, got: %v", HostKeyMismatchMarker, err)
	}
}

// -----------------------------------------------------------------------------
// Test 19: Endpoint Fallback
// -----------------------------------------------------------------------------
func TestNCShareSource_EndpointFallback(t *testing.T) {
	ctx := context.Background()
	_, validSrc, _, _ := setupNCShareClientFixture(t, NCSharePermRW, "")

	// Inject a dead/unreachable endpoint before the active one
	// The fixture server listens on 127.0.0.1 only; the magnet also lists LAN
	// addresses, which refuse the connection on a machine that has one.
	payload := validSrc.Payload()
	liveEndpoint := ""
	for _, ep := range payload.Endpoints {
		if strings.HasPrefix(ep, "http://127.0.0.1:") {
			liveEndpoint = ep
		}
	}
	if liveEndpoint == "" {
		t.Fatalf("fixture magnet lacks a loopback endpoint: %v", payload.Endpoints)
	}
	deadEndpoint := "http://127.0.0.1:59999" // unreachable port
	payload.Endpoints = []string{deadEndpoint, liveEndpoint}

	fallbackMagnet, err := FormatMagnetURI(payload, "FallbackTest")
	if err != nil {
		t.Fatalf("FormatMagnetURI failed: %v", err)
	}

	fbProf := config.RemoteServerProfile{
		ID:        "fb_prof",
		Protocol:  string(SourceNCShare),
		MagnetURI: fallbackMagnet,
	}

	fbSrc, err := NewNCShareFileSource(fbProf)
	if err != nil {
		t.Fatalf("NewNCShareFileSource failed: %v", err)
	}
	defer fbSrc.Close()

	// Should probe dead endpoint, fail, fallback to working endpoint and succeed
	entries, err := fbSrc.List(ctx, "/")
	if err != nil {
		t.Fatalf("List with endpoint fallback failed: %v", err)
	}
	if len(entries) < 1 {
		t.Fatalf("Expected entries via fallback endpoint, got 0")
	}
}

// -----------------------------------------------------------------------------
// Test 20: Heartbeat
// -----------------------------------------------------------------------------
func TestNCShareSource_Heartbeat(t *testing.T) {
	ctx := context.Background()
	_, src, _, _ := setupNCShareClientFixture(t, NCSharePermRW, "")

	if err := src.Heartbeat(ctx, "/documents"); err != nil {
		t.Fatalf("Heartbeat failed: %v", err)
	}
}

// -----------------------------------------------------------------------------
// Test 21: Concurrent Probe (Slow Tunnel > 3s & Aggregated Errors)
// -----------------------------------------------------------------------------
func TestNCShareSource_ConcurrentProbe_SlowTunnelAndAggregatedErrors(t *testing.T) {
	t.Run("SlowTunnelBeyondOld3sTimeoutSucceeds", func(t *testing.T) {
		slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/info") {
				time.Sleep(3200 * time.Millisecond)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"share_id":"nc-slow","permission":"rw"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[]`))
		}))
		defer slowSrv.Close()

		payload := NCMagnetPayload{
			ShareID:    "nc-slow",
			Token:      "tok-slow",
			Endpoints:  []string{"http://127.0.0.1:59998", slowSrv.URL},
			Name:       "SlowTunnelTest",
			Permission: NCSharePermRW,
			Version:    NCShareProtocolVersion,
		}
		magnet, err := FormatMagnetURI(payload, "SlowTunnelTest")
		if err != nil {
			t.Fatalf("FormatMagnetURI failed: %v", err)
		}
		src, err := NewNCShareFileSource(config.RemoteServerProfile{
			ID:        "slow_prof",
			Protocol:  string(SourceNCShare),
			MagnetURI: magnet,
		})
		if err != nil {
			t.Fatalf("NewNCShareFileSource failed: %v", err)
		}
		defer src.Close()

		entries, err := src.List(context.Background(), "/")
		if err != nil {
			t.Fatalf("List via slow tunnel failed: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected 0 entries, got %d", len(entries))
		}
	})

	t.Run("AllEndpointsFailAggregatesErrors", func(t *testing.T) {
		ep1 := "http://127.0.0.1:59996"
		ep2 := "http://127.0.0.1:59997"
		payload := NCMagnetPayload{
			ShareID:    "nc-fail",
			Token:      "tok-fail",
			Endpoints:  []string{ep1, ep2},
			Name:       "FailAllTest",
			Permission: NCSharePermRW,
			Version:    NCShareProtocolVersion,
		}
		magnet, err := FormatMagnetURI(payload, "FailAllTest")
		if err != nil {
			t.Fatalf("FormatMagnetURI failed: %v", err)
		}
		src, err := NewNCShareFileSource(config.RemoteServerProfile{
			ID:        "fail_prof",
			Protocol:  string(SourceNCShare),
			MagnetURI: magnet,
		})
		if err != nil {
			t.Fatalf("NewNCShareFileSource failed: %v", err)
		}
		defer src.Close()

		_, err = src.List(context.Background(), "/")
		if err == nil {
			t.Fatal("expected error when all endpoints fail, got nil")
		}
		if !strings.Contains(err.Error(), ep1) || !strings.Contains(err.Error(), ep2) {
			t.Fatalf("expected error to report both endpoints (%s and %s), got: %v", ep1, ep2, err)
		}
	})
}

// -----------------------------------------------------------------------------
// Test 22: Empty Directory Handling ({"entries": null} and [])
// -----------------------------------------------------------------------------
func TestNCShareSource_EmptyDirNullEntries(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/info") {
			_, _ = w.Write([]byte(`{"share_id":"nc-empty","permission":"rw"}`))
			return
		}
		_, _ = w.Write([]byte(`{"entries": null}`))
	}))
	defer srv.Close()

	payload := NCMagnetPayload{
		ShareID:    "nc-empty",
		Token:      "tok-empty",
		Endpoints:  []string{srv.URL},
		Name:       "EmptyDirTest",
		Permission: NCSharePermRW,
		Version:    NCShareProtocolVersion,
	}
	magnet, err := FormatMagnetURI(payload, "EmptyDirTest")
	if err != nil {
		t.Fatalf("FormatMagnetURI failed: %v", err)
	}
	src, err := NewNCShareFileSource(config.RemoteServerProfile{
		ID:        "empty_prof",
		Protocol:  string(SourceNCShare),
		MagnetURI: magnet,
	})
	if err != nil {
		t.Fatalf("NewNCShareFileSource failed: %v", err)
	}
	defer src.Close()

	entries, err := src.List(context.Background(), "/empty")
	if err != nil {
		t.Fatalf("List on empty folder with null entries failed: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 entries, got %d", len(entries))
	}
}

// -----------------------------------------------------------------------------
// Test 23: Same-Port Loopback Collision Rejection & Endpoint Prioritization
// -----------------------------------------------------------------------------
func TestNCShareSource_SamePortLoopbackCollisionRejected(t *testing.T) {
	ctx := context.Background()

	// 1. Verify prioritizeEndpoints places LAN/Tailscale first, WAN/tunnel next, and loopback last.
	rawEndpoints := []string{
		"http://127.0.0.1:48921",
		"http://localhost:48921",
		"http://[::1]:48921",
		"http://203.0.113.218:48921",
		"http://100.128.0.1:48921", // Outside 100.64.0.0/10 (not Tailscale CGNAT)
		"https://tunnel.example.trycloudflare.com",
		"http://192.168.1.113:48921",
		"http://100.101.102.105:48921", // Inside 100.64.0.0/10 (Tailscale CGNAT)
		"http://host.local:48921",
	}
	gotOrder := prioritizeEndpoints(rawEndpoints)
	wantOrder := []string{
		"http://192.168.1.113:48921",
		"http://100.101.102.105:48921",
		"http://host.local:48921",
		"http://203.0.113.218:48921",
		"http://100.128.0.1:48921",
		"https://tunnel.example.trycloudflare.com",
		"http://127.0.0.1:48921",
		"http://localhost:48921",
		"http://[::1]:48921",
	}
	if len(gotOrder) != len(wantOrder) {
		t.Fatalf("prioritizeEndpoints length = %d, want %d: %v", len(gotOrder), len(wantOrder), gotOrder)
	}
	for i := range wantOrder {
		if gotOrder[i] != wantOrder[i] {
			t.Fatalf("prioritizeEndpoints[%d] = %q, want %q (full=%v)", i, gotOrder[i], wantOrder[i], gotOrder)
		}
	}

	// 2. Two independent NCShareHostManagers simulating Machine A & Machine B on the same fixed port.
	dirA := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirA, "welcome.txt"), []byte("from host A"), 0644); err != nil {
		t.Fatalf("Failed to create ShareA file: %v", err)
	}
	dirB := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirB, "local_only.txt"), []byte("from host B"), 0644); err != nil {
		t.Fatalf("Failed to create ShareB file: %v", err)
	}

	hostA := NewNCShareHostManager()
	t.Cleanup(func() { _ = hostA.Close() })
	if err := hostA.StartServer("127.0.0.1:0"); err != nil {
		t.Fatalf("hostA.StartServer failed: %v", err)
	}
	infoA, err := hostA.CreateShare(NCShareCreateRequest{
		LocalPath:    dirA,
		Name:         "ShareA",
		Permission:   NCSharePermRW,
		EnableTunnel: false,
	})
	if err != nil {
		t.Fatalf("hostA.CreateShare failed: %v", err)
	}

	hostB := NewNCShareHostManager()
	t.Cleanup(func() { _ = hostB.Close() })
	if err := hostB.StartServer("127.0.0.1:0"); err != nil {
		t.Fatalf("hostB.StartServer failed: %v", err)
	}
	if _, err := hostB.CreateShare(NCShareCreateRequest{
		LocalPath:    dirB,
		Name:         "ShareB",
		Permission:   NCSharePermRW,
		EnableTunnel: false,
	}); err != nil {
		t.Fatalf("hostB.CreateShare failed: %v", err)
	}

	// Simulate remote Tailscale latency (~30ms) on hostA so local hostB answers first with 401.
	delayedHostA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(30 * time.Millisecond)
		hostA.ServeHTTP(w, r)
	}))
	defer delayedHostA.Close()

	payload, _, err := ParseMagnetURI(infoA.MagnetURI)
	if err != nil {
		t.Fatalf("ParseMagnetURI failed: %v", err)
	}
	payload.Endpoints = []string{hostB.BaseURL(), delayedHostA.URL}
	magnet, err := FormatMagnetURI(*payload, "ShareA")
	if err != nil {
		t.Fatalf("FormatMagnetURI failed: %v", err)
	}

	src, err := NewNCShareFileSource(config.RemoteServerProfile{
		ID:        "collision_prof",
		Protocol:  string(SourceNCShare),
		MagnetURI: magnet,
	})
	if err != nil {
		t.Fatalf("NewNCShareFileSource failed: %v", err)
	}
	defer src.Close()

	entries, err := src.List(ctx, "/")
	if err != nil {
		t.Fatalf("List failed when hostB returned 401 before hostA: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "welcome.txt" {
		t.Fatalf("Expected welcome.txt from ShareA, got: %+v", entries)
	}

	src.mu.RLock()
	activeEP := src.activeEndpoint
	src.mu.RUnlock()
	if activeEP != delayedHostA.URL {
		t.Fatalf("activeEndpoint = %q, want %q (hostB should have been rejected)", activeEP, delayedHostA.URL)
	}
}

// Sunucu tarih göndermediğinde List şimdiki zamanı uydurmamalı.
func TestNCShareListNilMtime(t *testing.T) {
	_, src, _, _ := setupNCShareClientFixture(t, NCSharePermRW, "")
	ctx := context.Background()
	if _, err := src.List(ctx, "/"); err != nil { // uç noktayı çözümle
		t.Fatalf("List: %v", err)
	}
	src.mu.RLock()
	realEP := src.activeEndpoint
	src.mu.RUnlock()

	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, _ := http.NewRequestWithContext(r.Context(), r.Method, realEP+r.URL.RequestURI(), nil)
		req.Header = r.Header.Clone()
		resp, err := src.httpClient.Do(req)
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var v map[string]any
		if json.Unmarshal(raw, &v) == nil {
			delete(v, "modified_utc") // stat: tek girdi
			delete(v, "mod_time_str")
			if list, ok := v["entries"].([]any); ok {
				for _, e := range list {
					if m, ok := e.(map[string]any); ok {
						delete(m, "modified_utc")
						delete(m, "mod_time_str")
					}
				}
			}
			raw, _ = json.Marshal(v)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(raw)
	}))
	defer proxy.Close()
	src.mu.Lock()
	src.activeEndpoint = proxy.URL
	src.mu.Unlock()

	entries, err := src.List(ctx, "/")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("girdi yok")
	}
	for _, e := range entries {
		if e.ModifiedUtc != nil || e.ModTimeStr != "" {
			t.Fatalf("%s: tarih uydurulmamalı: %v %q", e.Name, e.ModifiedUtc, e.ModTimeStr)
		}
	}

	st, err := src.Stat(ctx, "/welcome.txt")
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if st.ModifiedUtc != nil || st.ModTimeStr != "" {
		t.Fatalf("stat: tarih uydurulmamalı: %v %q", st.ModifiedUtc, st.ModTimeStr)
	}
}
