package ncommander

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/config"
)

// Compile-time verification that NCShareFileSource strictly satisfies FileSource
var _ FileSource = (*NCShareFileSource)(nil)

func setupNCShareTestFixture(t *testing.T, perm string, pin string) (*NCShareHostManager, *NCShareFileSource, *NCShareInfo, string) {
	t.Helper()
	dir := t.TempDir()

	// Initial files
	if err := os.WriteFile(filepath.Join(dir, "readme.txt"), []byte("Welcome to NCShare Integration Test"), 0644); err != nil {
		t.Fatalf("Failed to write readme.txt: %v", err)
	}
	docsDir := filepath.Join(dir, "docs")
	if err := os.Mkdir(docsDir, 0755); err != nil {
		t.Fatalf("Failed to create docs dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(docsDir, "spec.md"), []byte("# NCShare Specification"), 0644); err != nil {
		t.Fatalf("Failed to write spec.md: %v", err)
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
		Name:         "IntegrationFixtureShare",
		Permission:   perm,
		PIN:          pin,
		EnableTunnel: false,
		Persistent:   false,
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}

	profile := config.RemoteServerProfile{
		ID:          "profile_" + info.ShareID,
		Name:        info.Name,
		Protocol:    string(SourceNCShare),
		MagnetURI:   info.MagnetURI,
		Password:    pin,
		ClientAlias: "TestClientWorkerM5",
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
// Test 1: Full FileSource Contract (All 13 Methods)
// -----------------------------------------------------------------------------
func TestNCShareIntegration_FileSourceContract(t *testing.T) {
	ctx := context.Background()
	_, src, info, _ := setupNCShareTestFixture(t, NCSharePermRW, "")

	// 1. Kind()
	if got := src.Kind(); got != SourceNCShare {
		t.Fatalf("1. Kind() = %v, want %v", got, SourceNCShare)
	}

	// 2. List()
	entries, err := src.List(ctx, "")
	if err != nil {
		t.Fatalf("2. List(root) failed: %v", err)
	}
	if len(entries) < 2 {
		t.Fatalf("2. List(root) expected >= 2 entries, got %d", len(entries))
	}
	var foundReadme, foundDocs bool
	for _, e := range entries {
		if e.Name == "readme.txt" && !e.IsDir {
			foundReadme = true
		}
		if e.Name == "docs" && e.IsDir {
			foundDocs = true
		}
	}
	if !foundReadme || !foundDocs {
		t.Errorf("2. List(root) missing expected entries: foundReadme=%v, foundDocs=%v", foundReadme, foundDocs)
	}

	// List subfolder
	subEntries, err := src.List(ctx, "docs")
	if err != nil {
		t.Fatalf("2. List(docs) failed: %v", err)
	}
	if len(subEntries) != 1 || subEntries[0].Name != "spec.md" {
		t.Fatalf("2. List(docs) unexpected entries: %+v", subEntries)
	}

	// 3. Stat()
	st, err := src.Stat(ctx, "readme.txt")
	if err != nil {
		t.Fatalf("3. Stat(readme.txt) failed: %v", err)
	}
	if st.Name != "readme.txt" || st.IsDir || st.Size <= 0 {
		t.Errorf("3. Stat(readme.txt) returned unexpected file entry: %+v", st)
	}

	dirSt, err := src.Stat(ctx, "docs")
	if err != nil {
		t.Fatalf("3. Stat(docs) failed: %v", err)
	}
	if !dirSt.IsDir {
		t.Errorf("3. Stat(docs) expected IsDir=true, got false")
	}

	// 4. Exists()
	exists, err := src.Exists(ctx, "readme.txt")
	if err != nil || !exists {
		t.Errorf("4. Exists(readme.txt) = (%v, %v), want (true, nil)", exists, err)
	}
	notExists, err := src.Exists(ctx, "nonexistent.xyz")
	if err != nil || notExists {
		t.Errorf("4. Exists(nonexistent.xyz) = (%v, %v), want (false, nil)", notExists, err)
	}

	// 5. GetContent()
	content, err := src.GetContent(ctx, "readme.txt")
	if err != nil {
		t.Fatalf("5. GetContent(readme.txt) failed: %v", err)
	}
	if !strings.Contains(content, "Welcome to NCShare Integration Test") {
		t.Errorf("5. GetContent(readme.txt) unexpected content: %q", content)
	}

	// 6. SaveContent()
	newContent := "Updated content via SaveContent() - 2026-11-17"
	if err := src.SaveContent(ctx, "readme.txt", newContent); err != nil {
		t.Fatalf("6. SaveContent(readme.txt) failed: %v", err)
	}
	readBack, err := src.GetContent(ctx, "readme.txt")
	if err != nil || readBack != newContent {
		t.Errorf("6. Verification of SaveContent() failed: got %q, err=%v", readBack, err)
	}

	// 7. Upload()
	uploadData := []byte("Streamed binary upload payload 1234567890")
	now := time.Now().Truncate(time.Second)
	var uploadProgressTotal, uploadProgressTransferred int64
	err = src.Upload(ctx, bytes.NewReader(uploadData), "uploaded.bin", int64(len(uploadData)), &now, func(transferred int64, total int64) {
		uploadProgressTransferred = transferred
		uploadProgressTotal = total
	})
	if err != nil {
		t.Fatalf("7. Upload() failed: %v", err)
	}
	if uploadProgressTransferred != int64(len(uploadData)) || uploadProgressTotal != int64(len(uploadData)) {
		t.Errorf("7. Upload() progress mismatch: transferred=%d, total=%d", uploadProgressTransferred, uploadProgressTotal)
	}

	// 8. Download()
	var downloadBuf bytes.Buffer
	var downloadProgressTotal, downloadProgressTransferred int64
	err = src.Download(ctx, "uploaded.bin", &downloadBuf, func(transferred int64, total int64) {
		downloadProgressTransferred = transferred
		downloadProgressTotal = total
	})
	if err != nil {
		t.Fatalf("8. Download() failed: %v", err)
	}
	if !bytes.Equal(downloadBuf.Bytes(), uploadData) {
		t.Errorf("8. Download() content mismatch: got %q, want %q", downloadBuf.String(), string(uploadData))
	}
	if downloadProgressTransferred != int64(len(uploadData)) || downloadProgressTotal != int64(len(uploadData)) {
		t.Errorf("8. Download() progress mismatch: transferred=%d, total=%d", downloadProgressTransferred, downloadProgressTotal)
	}

	// 9. CreateDirectory()
	if err := src.CreateDirectory(ctx, "new_folder"); err != nil {
		t.Fatalf("9. CreateDirectory(new_folder) failed: %v", err)
	}
	if ok, _ := src.Exists(ctx, "new_folder"); !ok {
		t.Fatalf("9. CreateDirectory(new_folder) was not found after creation")
	}

	// 10. RemoveEmptyDirectory()
	if err := src.RemoveEmptyDirectory(ctx, "new_folder"); err != nil {
		t.Fatalf("10. RemoveEmptyDirectory(new_folder) failed: %v", err)
	}
	if ok, _ := src.Exists(ctx, "new_folder"); ok {
		t.Fatalf("10. RemoveEmptyDirectory(new_folder) still exists after removal")
	}

	// 11. Rename()
	if err := src.Rename(ctx, "uploaded.bin", "renamed.bin"); err != nil {
		t.Fatalf("11. Rename(uploaded.bin -> renamed.bin) failed: %v", err)
	}
	if ok, _ := src.Exists(ctx, "uploaded.bin"); ok {
		t.Errorf("11. Rename source uploaded.bin still exists")
	}
	if ok, _ := src.Exists(ctx, "renamed.bin"); !ok {
		t.Errorf("11. Rename target renamed.bin does not exist")
	}

	// 12. Delete()
	if err := src.Delete(ctx, "renamed.bin"); err != nil {
		t.Fatalf("12. Delete(renamed.bin) failed: %v", err)
	}
	if ok, _ := src.Exists(ctx, "renamed.bin"); ok {
		t.Errorf("12. Delete(renamed.bin) file still exists after deletion")
	}

	// 13. OpenDefault() — the OS opener is replaced so the test never opens a
	// real window on the developer's desktop.
	origLaunch := launchDefaultApp
	var launched string
	launchDefaultApp = func(localPath string) error {
		launched = localPath
		return nil
	}
	t.Cleanup(func() { launchDefaultApp = origLaunch })
	if err := src.OpenDefault(ctx, "readme.txt"); err != nil {
		t.Errorf("13. OpenDefault(readme.txt) failed: %v", err)
	}
	if filepath.Base(launched) != "readme.txt" {
		t.Errorf("13. OpenDefault launched %q, want a downloaded readme.txt", launched)
	}

	_ = info
}

// -----------------------------------------------------------------------------
// Test 2: Adversarial Security & Chroot Traversal Escapes
// -----------------------------------------------------------------------------
func TestNCShareAdversarial_ChrootTraversal(t *testing.T) {
	ctx := context.Background()

	parentDir := t.TempDir()
	shareDir := filepath.Join(parentDir, "shared_root")
	if err := os.Mkdir(shareDir, 0755); err != nil {
		t.Fatalf("Failed to create shareDir: %v", err)
	}

	// Write sensitive file outside of the share root
	sensitiveOutside := filepath.Join(parentDir, "sensitive_secret.txt")
	secretContent := "CONFIDENTIAL_ROOT_DATA_NEVER_EXPOSE"
	if err := os.WriteFile(sensitiveOutside, []byte(secretContent), 0600); err != nil {
		t.Fatalf("Failed to write sensitive outside file: %v", err)
	}

	// Inside share root
	if err := os.WriteFile(filepath.Join(shareDir, "legit.txt"), []byte("legit file"), 0644); err != nil {
		t.Fatalf("Failed to write legit.txt: %v", err)
	}

	// Create symlink escape inside shared root pointing outside
	symlinkEscape := filepath.Join(shareDir, "escape_link")
	if err := os.Symlink(sensitiveOutside, symlinkEscape); err != nil {
		t.Logf("Symlink creation not supported or failed: %v", err)
	}

	mgr := NewNCShareHostManager()
	t.Cleanup(func() { _ = mgr.Close() })
	if err := mgr.StartServer("127.0.0.1:0"); err != nil {
		t.Fatalf("StartServer failed: %v", err)
	}

	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    shareDir,
		Name:         "AdversarialShare",
		Permission:   NCSharePermRW,
		EnableTunnel: false,
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}

	profile := config.RemoteServerProfile{
		ID:          "prof_" + info.ShareID,
		Name:        info.Name,
		Protocol:    string(SourceNCShare),
		MagnetURI:   info.MagnetURI,
		ClientAlias: "Adversary",
	}

	src, err := NewNCShareFileSource(profile)
	if err != nil {
		t.Fatalf("NewNCShareFileSource failed: %v", err)
	}
	t.Cleanup(func() { _ = src.Close() })

	adversarialPaths := []string{
		"../sensitive_secret.txt",
		"/../sensitive_secret.txt",
		"../../sensitive_secret.txt",
		"legit/../../sensitive_secret.txt",
		"..//..//sensitive_secret.txt",
		"....//....//sensitive_secret.txt",
		"..\\sensitive_secret.txt",
		"\\..\\sensitive_secret.txt",
		"escape_link",
	}

	for _, badPath := range adversarialPaths {
		t.Run("GetContent_"+badPath, func(t *testing.T) {
			content, err := src.GetContent(ctx, badPath)
			if err == nil && strings.Contains(content, secretContent) {
				t.Fatalf("SECURITY VIOLATION: GetContent(%q) leaked outside file content: %q", badPath, content)
			}
		})

		t.Run("Download_"+badPath, func(t *testing.T) {
			var buf bytes.Buffer
			err := src.Download(ctx, badPath, &buf, nil)
			if err == nil && strings.Contains(buf.String(), secretContent) {
				t.Fatalf("SECURITY VIOLATION: Download(%q) leaked outside file content: %q", badPath, buf.String())
			}
		})

		t.Run("Stat_"+badPath, func(t *testing.T) {
			entry, err := src.Stat(ctx, badPath)
			if err == nil && entry != nil && !entry.IsDir && entry.Name == "sensitive_secret.txt" {
				t.Fatalf("SECURITY VIOLATION: Stat(%q) statted outside file: %+v", badPath, entry)
			}
		})

		t.Run("SaveContent_"+badPath, func(t *testing.T) {
			err := src.SaveContent(ctx, badPath, "OVERWRITTEN_BY_ATTACKER")
			if err == nil {
				// Verify sensitive file was NOT modified
				data, _ := os.ReadFile(sensitiveOutside)
				if string(data) != secretContent {
					t.Fatalf("SECURITY VIOLATION: SaveContent(%q) modified outside file!", badPath)
				}
			}
		})

		t.Run("Delete_"+badPath, func(t *testing.T) {
			err := src.Delete(ctx, badPath)
			if err == nil {
				// Verify sensitive file was NOT deleted
				if _, statErr := os.Stat(sensitiveOutside); statErr != nil {
					t.Fatalf("SECURITY VIOLATION: Delete(%q) deleted outside file!", badPath)
				}
			}
		})
	}
}

// -----------------------------------------------------------------------------
// Test 3: Adversarial Security & Permission Matrix (ro, drop, rw)
// -----------------------------------------------------------------------------
func TestNCShareAdversarial_PermissionMatrix(t *testing.T) {
	ctx := context.Background()

	// 1. Read-Only (ro)
	t.Run("Permission_RO", func(t *testing.T) {
		_, srcRO, _, _ := setupNCShareTestFixture(t, NCSharePermRO, "")

		// Non-mutating MUST succeed
		if _, err := srcRO.List(ctx, ""); err != nil {
			t.Errorf("RO List failed: %v", err)
		}
		if _, err := srcRO.Stat(ctx, "readme.txt"); err != nil {
			t.Errorf("RO Stat failed: %v", err)
		}
		var dl bytes.Buffer
		if err := srcRO.Download(ctx, "readme.txt", &dl, nil); err != nil {
			t.Errorf("RO Download failed: %v", err)
		}
		if _, err := srcRO.GetContent(ctx, "readme.txt"); err != nil {
			t.Errorf("RO GetContent failed: %v", err)
		}

		// Mutating MUST be rejected
		if err := srcRO.SaveContent(ctx, "readme.txt", "tampered"); err == nil {
			t.Errorf("RO SaveContent expected error, got nil")
		}
		if err := srcRO.Upload(ctx, strings.NewReader("newfile"), "new.txt", 7, nil, nil); err == nil {
			t.Errorf("RO Upload expected error, got nil")
		}
		if err := srcRO.CreateDirectory(ctx, "ro_mkdir"); err == nil {
			t.Errorf("RO CreateDirectory expected error, got nil")
		}
		if err := srcRO.RemoveEmptyDirectory(ctx, "docs"); err == nil {
			t.Errorf("RO RemoveEmptyDirectory expected error, got nil")
		}
		if err := srcRO.Delete(ctx, "readme.txt"); err == nil {
			t.Errorf("RO Delete expected error, got nil")
		}
		if err := srcRO.Rename(ctx, "readme.txt", "readme2.txt"); err == nil {
			t.Errorf("RO Rename expected error, got nil")
		}
	})

	// 2. Drop-box mode (drop): read allowed, new uploads allowed, create dir allowed; NO overwrite, NO delete, NO rename
	t.Run("Permission_DROP", func(t *testing.T) {
		_, srcDrop, _, _ := setupNCShareTestFixture(t, NCSharePermDrop, "")

		// Non-mutating MUST succeed
		if _, err := srcDrop.List(ctx, ""); err != nil {
			t.Errorf("DROP List failed: %v", err)
		}
		if _, err := srcDrop.Stat(ctx, "readme.txt"); err != nil {
			t.Errorf("DROP Stat failed: %v", err)
		}

		// Upload new file MUST succeed
		dropNewData := "drop_box_new_file_content"
		if err := srcDrop.Upload(ctx, strings.NewReader(dropNewData), "dropped.txt", int64(len(dropNewData)), nil, nil); err != nil {
			t.Errorf("DROP Upload new file failed: %v", err)
		}

		// Overwrite existing file MUST be rejected
		if err := srcDrop.Upload(ctx, strings.NewReader("overwrite"), "readme.txt", 9, nil, nil); err == nil {
			t.Errorf("DROP Upload overwriting existing file expected error, got nil")
		}
		if err := srcDrop.SaveContent(ctx, "readme.txt", "overwrite"); err == nil {
			t.Errorf("DROP SaveContent overwriting existing file expected error, got nil")
		}

		// CreateDirectory MUST succeed
		if err := srcDrop.CreateDirectory(ctx, "drop_subdir"); err != nil {
			t.Errorf("DROP CreateDirectory failed: %v", err)
		}

		// Deletions and Renames MUST be rejected
		if err := srcDrop.Delete(ctx, "readme.txt"); err == nil {
			t.Errorf("DROP Delete expected error, got nil")
		}
		if err := srcDrop.Delete(ctx, "dropped.txt"); err == nil {
			t.Errorf("DROP Delete dropped file expected error, got nil")
		}
		if err := srcDrop.RemoveEmptyDirectory(ctx, "drop_subdir"); err == nil {
			t.Errorf("DROP RemoveEmptyDirectory expected error, got nil")
		}
		if err := srcDrop.Rename(ctx, "dropped.txt", "dropped2.txt"); err == nil {
			t.Errorf("DROP Rename expected error, got nil")
		}
	})

	// 3. Read-Write (rw)
	t.Run("Permission_RW", func(t *testing.T) {
		_, srcRW, _, _ := setupNCShareTestFixture(t, NCSharePermRW, "")

		// All operations allowed
		if err := srcRW.Upload(ctx, strings.NewReader("rw_data"), "rw_test.txt", 7, nil, nil); err != nil {
			t.Errorf("RW Upload failed: %v", err)
		}
		if err := srcRW.SaveContent(ctx, "rw_test.txt", "updated_rw_data"); err != nil {
			t.Errorf("RW SaveContent failed: %v", err)
		}
		if err := srcRW.CreateDirectory(ctx, "rw_folder"); err != nil {
			t.Errorf("RW CreateDirectory failed: %v", err)
		}
		if err := srcRW.RemoveEmptyDirectory(ctx, "rw_folder"); err != nil {
			t.Errorf("RW RemoveEmptyDirectory failed: %v", err)
		}
		if err := srcRW.Rename(ctx, "rw_test.txt", "rw_renamed.txt"); err != nil {
			t.Errorf("RW Rename failed: %v", err)
		}
		if err := srcRW.Delete(ctx, "rw_renamed.txt"); err != nil {
			t.Errorf("RW Delete failed: %v", err)
		}
	})
}

// -----------------------------------------------------------------------------
// Test 4: Host Session Kick & Active Streaming Abort
// -----------------------------------------------------------------------------
func TestNCShareAdversarial_SessionKickAndStreamAbort(t *testing.T) {
	ctx := context.Background()
	mgr, src, info, dir := setupNCShareTestFixture(t, NCSharePermRW, "")

	// The file must be larger than the socket buffers between server and client:
	// what already left the server when the kick comes still arrives.
	const largeSize = 128 << 20
	largePath := filepath.Join(dir, "large_file.dat")
	if err := os.WriteFile(largePath, nil, 0644); err != nil {
		t.Fatalf("Failed to create large test file: %v", err)
	}
	if err := os.Truncate(largePath, largeSize); err != nil {
		t.Fatalf("Failed to size large test file: %v", err)
	}

	// Verify client connects and session is created
	entries, err := src.List(ctx, "")
	if err != nil || len(entries) == 0 {
		t.Fatalf("Initial client list failed: %v", err)
	}

	// Retrieve session ID from manager
	mgr.mu.RLock()
	inst := mgr.shares[info.ShareID]
	var sessID string
	inst.mu.RLock()
	for sid := range inst.Sessions {
		sessID = sid
		break
	}
	inst.mu.RUnlock()
	mgr.mu.RUnlock()

	if sessID == "" {
		t.Fatalf("Expected at least one active guest session, found none")
	}

	// 1. Test Stream Download Abort on Kick
	var wg sync.WaitGroup
	var downloadErr error
	var streamStarted = make(chan struct{})
	var kicked = make(chan struct{})
	writer := &gatedWriter{started: streamStarted, resume: kicked}

	wg.Add(1)
	go func() {
		defer wg.Done()
		downloadErr = src.Download(ctx, "large_file.dat", writer, nil)
	}()

	// Wait for transfer to begin
	select {
	case <-streamStarted:
	case <-time.After(3 * time.Second):
		t.Fatalf("Download stream did not start in time")
	}

	// Kick session while stream is active
	if err := mgr.KickSession(info.ShareID, sessID); err != nil {
		t.Fatalf("KickSession failed: %v", err)
	}
	close(kicked)

	wg.Wait()
	if downloadErr == nil {
		t.Errorf("Expected download to fail after session kick, but it succeeded")
	}
	if writer.written >= largeSize {
		t.Errorf("client received all %d bytes despite the kick", writer.written)
	}

	// 2. Verify all subsequent client requests fail
	_, errAfterKick := src.List(ctx, "")
	if errAfterKick == nil {
		t.Errorf("Expected client request after kick to fail, but it succeeded")
	}
}

// gatedWriter reports its first write and holds it until resume is closed.
type gatedWriter struct {
	started chan struct{}
	resume  chan struct{}
	once    sync.Once
	written int64
}

func (w *gatedWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.started) })
	<-w.resume
	w.written += int64(len(p))
	return len(p), nil
}

// -----------------------------------------------------------------------------
// Test 5: PIN Authentication & Rate Limiting
// -----------------------------------------------------------------------------
func TestNCShareIntegration_PINAuthentication(t *testing.T) {
	correctPIN := "SecurePIN987"
	mgr, _, info, _ := setupNCShareTestFixture(t, NCSharePermRW, correctPIN)

	// 1. Client with WRONG PIN
	badProfile := config.RemoteServerProfile{
		ID:          "prof_bad_pin",
		Name:        info.Name,
		Protocol:    string(SourceNCShare),
		MagnetURI:   info.MagnetURI,
		Password:    "WrongPIN123",
		ClientAlias: "Attacker",
	}
	srcBad, err := NewNCShareFileSource(badProfile)
	if err == nil {
		_, listErr := srcBad.List(context.Background(), "")
		if listErr == nil {
			t.Errorf("Expected List with wrong PIN to fail, but succeeded")
		}
		_ = srcBad.Close()
	}

	// 2. Client with CORRECT PIN
	goodProfile := config.RemoteServerProfile{
		ID:          "prof_good_pin",
		Name:        info.Name,
		Protocol:    string(SourceNCShare),
		MagnetURI:   info.MagnetURI,
		Password:    correctPIN,
		ClientAlias: "AuthorizedGuest",
	}
	srcGood, err := NewNCShareFileSource(goodProfile)
	if err != nil {
		t.Fatalf("NewNCShareFileSource with correct PIN failed: %v", err)
	}
	defer srcGood.Close()

	entries, err := srcGood.List(context.Background(), "")
	if err != nil {
		t.Fatalf("List with correct PIN failed: %v", err)
	}
	if len(entries) == 0 {
		t.Errorf("Expected entries with correct PIN, got empty list")
	}

	_ = mgr
}

// -----------------------------------------------------------------------------
// Test 6: Manager Registration & Annotation Integration
// -----------------------------------------------------------------------------
func TestNCShareIntegration_ManagerAndAnnotate(t *testing.T) {
	ctx := context.Background()
	mgr := NewManager(nil, nil, nil)
	t.Cleanup(func() { mgr.Stop() })

	hostMgr := mgr.HostManager()
	if hostMgr == nil {
		t.Fatalf("Expected Manager.HostManager() to be non-nil")
	}
	if err := hostMgr.StartServer("127.0.0.1:0"); err != nil {
		t.Fatalf("hostMgr.StartServer failed: %v", err)
	}

	dir := t.TempDir()
	subFolder := filepath.Join(dir, "MySharedFolder")
	if err := os.Mkdir(subFolder, 0755); err != nil {
		t.Fatalf("Mkdir failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(subFolder, "data.txt"), []byte("data"), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	// Create share on MySharedFolder
	shareInfo, err := hostMgr.CreateShare(NCShareCreateRequest{
		LocalPath:  subFolder,
		Name:       "MySharedFolder",
		Permission: NCSharePermRW,
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}

	// Verify Manager.ListEntries on the parent dir annotates MySharedFolder
	entries, err := mgr.ListEntries(ctx, string(SourceLocal), dir)
	if err != nil {
		t.Fatalf("mgr.ListEntries failed: %v", err)
	}

	var foundAnnotated bool
	for _, e := range entries {
		if e.Name == "MySharedFolder" && e.IsDir {
			if !e.IsShared {
				t.Errorf("Expected MySharedFolder.IsShared = true, got false")
			}
			if e.ShareID != shareInfo.ShareID {
				t.Errorf("Expected ShareID = %q, got %q", shareInfo.ShareID, e.ShareID)
			}
			foundAnnotated = true
		}
	}
	if !foundAnnotated {
		t.Errorf("MySharedFolder was not found in Manager.ListEntries output")
	}

	// Verify RegisterRemoteProfile and GetSource
	profile := config.RemoteServerProfile{
		ID:          "prof_ncshare_test",
		Name:        "TestShareRemote",
		Protocol:    string(SourceNCShare),
		MagnetURI:   shareInfo.MagnetURI,
		ClientAlias: "ManagerTestClient",
	}
	registeredSrc := mgr.RegisterRemoteProfile(profile)
	if registeredSrc == nil {
		t.Fatalf("mgr.RegisterRemoteProfile returned nil")
	}

	src, err := mgr.GetSource("profile:prof_ncshare_test")
	if err != nil {
		t.Fatalf("mgr.GetSource failed: %v", err)
	}
	if src.Kind() != SourceNCShare {
		t.Errorf("Expected GetSource Kind = %v, got %v", SourceNCShare, src.Kind())
	}

	// Test listing via Manager's registered source
	ncEntries, err := src.List(ctx, "")
	if err != nil {
		t.Fatalf("src.List via registered profile failed: %v", err)
	}
	if len(ncEntries) != 1 || ncEntries[0].Name != "data.txt" {
		t.Errorf("Unexpected entries from registered remote source: %+v", ncEntries)
	}
}

// -----------------------------------------------------------------------------
// Test 7: Direct HTTP Raw Handshake and Range Streaming
// -----------------------------------------------------------------------------
func TestNCShareIntegration_HTTPDirectAndRange(t *testing.T) {
	mgr, _, info, dir := setupNCShareTestFixture(t, NCSharePermRW, "")

	// Create test file with recognizable pattern
	testContent := "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	testFile := filepath.Join(dir, "range_test.txt")
	if err := os.WriteFile(testFile, []byte(testContent), 0644); err != nil {
		t.Fatalf("Failed to create range_test.txt: %v", err)
	}

	p, _, err := ParseMagnetURI(info.MagnetURI)
	if err != nil {
		t.Fatalf("ParseMagnetURI failed: %v", err)
	}

	baseURL := mgr.BaseURL()

	// 1. GET /api/v1/info
	req, _ := http.NewRequest(http.MethodGet, baseURL+"/api/v1/info", nil)
	req.Header.Set(HeaderNCShareAuthorization, "Bearer "+p.Token)
	req.Header.Set(HeaderNCShareClientID, "range_client")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/v1/info failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /api/v1/info status = %d, want 200", resp.StatusCode)
	}

	// 2. GET /api/v1/download with Range header: bytes=10-19
	reqDownload, _ := http.NewRequest(http.MethodGet, baseURL+"/api/v1/download?path=range_test.txt", nil)
	reqDownload.Header.Set(HeaderNCShareAuthorization, "Bearer "+p.Token)
	reqDownload.Header.Set(HeaderNCShareClientID, "range_client")
	reqDownload.Header.Set("Range", "bytes=10-19")
	respDownload, err := http.DefaultClient.Do(reqDownload)
	if err != nil {
		t.Fatalf("GET /api/v1/download with Range failed: %v", err)
	}
	defer respDownload.Body.Close()

	if respDownload.StatusCode != http.StatusPartialContent && respDownload.StatusCode != http.StatusOK {
		t.Errorf("Range download status = %d, want 206 or 200", respDownload.StatusCode)
	}
	body, _ := io.ReadAll(respDownload.Body)
	if respDownload.StatusCode == http.StatusPartialContent {
		expectedRange := testContent[10:20] // 10 bytes: index 10 to 19 inclusive
		if string(body) != expectedRange {
			t.Errorf("Range body = %q, want %q", string(body), expectedRange)
		}
	}
}
