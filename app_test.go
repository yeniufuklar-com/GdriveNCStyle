package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/pkg/ncommander"

	"google.golang.org/api/drive/v3"
)

func TestGetAppVersion(t *testing.T) {
	app := NewApp()
	if app.GetAppVersion() != AppVersion {
		t.Errorf("expected version %s, got %s", AppVersion, app.GetAppVersion())
	}
}

func TestGetPathMetadata(t *testing.T) {
	app := NewApp()

	// Test with a temporary directory
	tempDir, err := os.MkdirTemp("", "gdrive_test_dir_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempDir)

	metaDir, err := app.GetPathMetadata(tempDir)
	if err != nil {
		t.Fatalf("GetPathMetadata on dir failed: %v", err)
	}
	if !metaDir.IsDir {
		t.Errorf("expected is_dir = true for directory")
	}

	// Test with a temporary file
	tempFile := filepath.Join(tempDir, "test_file.txt")
	testContent := []byte("Merhaba Dunya")
	if err := os.WriteFile(tempFile, testContent, 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	metaFile, err := app.GetPathMetadata(tempFile)
	if err != nil {
		t.Fatalf("GetPathMetadata on file failed: %v", err)
	}
	if metaFile.IsDir {
		t.Errorf("expected is_dir = false for file")
	}
	if metaFile.Size != int64(len(testContent)) {
		t.Errorf("expected size %d, got %d", len(testContent), metaFile.Size)
	}
	if metaFile.Name != "test_file.txt" {
		t.Errorf("expected name 'test_file.txt', got '%s'", metaFile.Name)
	}

	// Test non-existent path
	_, nonExistentErr := app.GetPathMetadata(filepath.Join(tempDir, "non_existent.bin"))
	if nonExistentErr == nil {
		t.Errorf("expected error for non-existent path")
	}
}

func TestSearchLocalPaths(t *testing.T) {
	app := NewApp()

	tempDir, err := os.MkdirTemp("", "gdrive_search_test_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempDir)

	subDir := filepath.Join(tempDir, "alt_klasor")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}

	f1 := filepath.Join(subDir, "rapor_2026.pdf")
	if err := os.WriteFile(f1, []byte("pdf data"), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	f2 := filepath.Join(tempDir, "notlar.txt")
	if err := os.WriteFile(f2, []byte("text data"), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	// 1. Search for "rapor"
	results, err := app.SearchLocalPaths([]string{tempDir}, "rapor", 50)
	if err != nil {
		t.Fatalf("SearchLocalPaths failed: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expected 1 result for 'rapor', got %d", len(results))
	}
	if results[0].Name != "rapor_2026.pdf" {
		t.Errorf("expected rapor_2026.pdf, got %s", results[0].Name)
	}

	// 2. Search for "alt" (subfolder match)
	resultsSub, err := app.SearchLocalPaths([]string{tempDir}, "alt", 50)
	if err != nil {
		t.Fatalf("SearchLocalPaths failed: %v", err)
	}
	if len(resultsSub) != 1 || resultsSub[0].Name != "alt_klasor" {
		t.Errorf("expected 'alt_klasor', got %v", resultsSub)
	}

	// 3. Search empty query
	resultsEmpty, err := app.SearchLocalPaths([]string{tempDir}, "", 50)
	if err != nil || len(resultsEmpty) != 0 {
		t.Errorf("expected 0 results for empty query")
	}
}

func TestGetPathMetadata_HierarchyAndSpecialChars(t *testing.T) {
	app := NewApp()

	tempDir, err := os.MkdirTemp("", "gdrive_special_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempDir)

	subFolder := filepath.Join(tempDir, "Türkçe Klasör (Test & 2026)")
	if err := os.MkdirAll(subFolder, 0755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}

	testFile := filepath.Join(subFolder, "Örnek Belge [Rapor-1].txt")
	testData := []byte("Örnek Türkçe içerik: ğüşıöç ĞÜŞİÖÇ")
	if err := os.WriteFile(testFile, testData, 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	metaDir, err := app.GetPathMetadata(subFolder)
	if err != nil {
		t.Fatalf("GetPathMetadata failed on subFolder: %v", err)
	}
	if !metaDir.IsDir || metaDir.Name != "Türkçe Klasör (Test & 2026)" {
		t.Errorf("unexpected metaDir: %+v", metaDir)
	}

	metaFile, err := app.GetPathMetadata(testFile)
	if err != nil {
		t.Fatalf("GetPathMetadata failed on testFile: %v", err)
	}
	if metaFile.IsDir || metaFile.Name != "Örnek Belge [Rapor-1].txt" || metaFile.Size != int64(len(testData)) {
		t.Errorf("unexpected metaFile: %+v", metaFile)
	}
}

func TestSearchLocalPaths_MaxResultsAndFilter(t *testing.T) {
	app := NewApp()

	tempDir, err := os.MkdirTemp("", "gdrive_limit_test_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempDir)

	// Create 10 files
	for i := 1; i <= 10; i++ {
		p := filepath.Join(tempDir, filepath.Clean(filepath.Join(".", "data_doc_"+string(rune('a'+i))+".txt")))
		_ = os.WriteFile(p, []byte("data"), 0644)
	}

	// Limit to 3 results
	results, err := app.SearchLocalPaths([]string{tempDir}, "data_doc", 3)
	if len(results) != 3 {
		t.Errorf("expected 3 results due to maxResults limit, got %d", len(results))
	}
}

func TestNCComparePanels_LocalToLocal(t *testing.T) {
	app := NewApp()

	tempDir, err := os.MkdirTemp("", "nc_app_compare_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempDir)

	leftDir := filepath.Join(tempDir, "left")
	rightDir := filepath.Join(tempDir, "right")
	_ = os.MkdirAll(filepath.Join(leftDir, "subfolder"), 0755)
	_ = os.MkdirAll(filepath.Join(rightDir, "subfolder"), 0755)

	// Matching file
	_ = os.WriteFile(filepath.Join(leftDir, "file1.txt"), []byte("abc"), 0644)
	_ = os.WriteFile(filepath.Join(rightDir, "file1.txt"), []byte("abc"), 0644)
	now := time.Now()
	_ = os.Chtimes(filepath.Join(leftDir, "file1.txt"), now, now)
	_ = os.Chtimes(filepath.Join(rightDir, "file1.txt"), now, now)

	// Modified inside subfolder
	_ = os.WriteFile(filepath.Join(leftDir, "subfolder", "nested.txt"), []byte("left-data"), 0644)
	_ = os.WriteFile(filepath.Join(rightDir, "subfolder", "nested.txt"), []byte("right-data-different"), 0644)

	leftEntries := []ncommander.FileEntry{
		{Name: "file1.txt", IsDir: false},
		{Name: "subfolder", IsDir: true},
	}
	rightEntries := []ncommander.FileEntry{
		{Name: "file1.txt", IsDir: false},
		{Name: "subfolder", IsDir: true},
	}

	res, err := app.NCComparePanels("local", leftDir, leftEntries, "local", rightDir, rightEntries)
	if err != nil {
		t.Fatalf("NCComparePanels failed: %v", err)
	}
	if !res.IsDeepCompare {
		t.Errorf("expected IsDeepCompare = true")
	}
	if res.Summary.ModifiedCount != 1 {
		t.Errorf("expected 1 modified file inside subfolder, got %d", res.Summary.ModifiedCount)
	}
	if len(res.LeftDiffering) != 1 || res.LeftDiffering[0].Name != "subfolder" {
		t.Errorf("expected leftDiffering to contain 'subfolder', got %+v", res.LeftDiffering)
	}
	if len(res.RightDiffering) != 1 || res.RightDiffering[0].Name != "subfolder" {
		t.Errorf("expected rightDiffering to contain 'subfolder', got %+v", res.RightDiffering)
	}
}

func TestBootstrapEnvironmentAndSetupStatus(t *testing.T) {
	app := NewApp()
	app.BootstrapEnvironment()

	status := app.GetSetupStatus()
	if status.AppVersion != AppVersion {
		t.Errorf("expected AppVersion %s, got %s", AppVersion, status.AppVersion)
	}
	if status.DefaultLang == "" {
		t.Errorf("expected non-empty DefaultLang")
	}
	if status.BaseDir == "" {
		t.Errorf("expected non-empty BaseDir")
	}

	// Verify that language files can be retrieved via GetLanguageFile
	trData, err := app.GetLanguageFile("tr")
	if err != nil || len(trData) == 0 {
		t.Fatalf("GetLanguageFile('tr') failed: %v", err)
	}

	enData, err := app.GetLanguageFile("en")
	if err != nil || len(enData) == 0 {
		t.Fatalf("GetLanguageFile('en') failed: %v", err)
	}
}

func TestPhase3_GlobalRateLimiterAndSpeedControl(t *testing.T) {
	app := isolateApp(t, NewApp())
	if app.globalRateLimiter == nil {
		t.Fatalf("expected globalRateLimiter to be initialized in NewApp()")
	}

	// Fake Drive API on 127.0.0.1: no real credentials, no network.
	api := newFakeDriveAPI(t)
	app.driveServiceFactory = func(context.Context, string, func(string, string)) (*drive.Service, error) {
		return api.driveService(t), nil
	}

	// Update speed to 15 MB/s
	app.SetMaxSpeedMBps(15)
	expectedBps := int64(15 * 1024 * 1024)
	if app.globalRateLimiter.GetBytesPerSec() != expectedBps {
		t.Errorf("expected globalRateLimiter bps %d, got %d", expectedBps, app.globalRateLimiter.GetBytesPerSec())
	}

	if !app.EnsureDriveAuthenticated() {
		t.Fatalf("EnsureDriveAuthenticated must succeed with the fake Drive service")
	}
	syncEng, uploadEng := app.getSyncEngine(), app.getUploadEngine()
	if syncEng == nil || uploadEng == nil {
		t.Fatalf("engines must be created after authentication")
	}
	if syncEng.RateLimiter != app.globalRateLimiter {
		t.Errorf("expected syncEngine to share app.globalRateLimiter")
	}
	if uploadEng.RateLimiter != app.globalRateLimiter {
		t.Errorf("expected uploadEngine to share app.globalRateLimiter")
	}

	// Run a real (fake-backed) download so the engine emits events while the
	// Wails context is nil. Before the safe-emit fix this terminated the test
	// binary via runtime.EventsEmit(nil ctx) -> log.Fatalf.
	localRoot := t.TempDir()
	res := app.SyncCompareDownload(localRoot, "root", []gdrive.CompareItem{
		{RelativePath: "a.txt", FileName: "a.txt", DriveID: "file-a", DriveSize: 12},
	})
	if res != "OK" {
		t.Fatalf("SyncCompareDownload: %s", res)
	}
	waitUntil(t, "download to finish", func() bool { return !syncEng.IsRunning() })
	if api.hits.Load() == 0 {
		t.Errorf("download did not use the fake Drive service")
	}

	// The running engines and SetMaxSpeedMBps must keep sharing one limiter.
	app.SetMaxSpeedMBps(7)
	if syncEng.RateLimiter != app.globalRateLimiter || uploadEng.RateLimiter != app.globalRateLimiter {
		t.Errorf("engines no longer share app.globalRateLimiter after a run")
	}
	if got := syncEng.RateLimiter.GetBytesPerSec(); got != int64(7*1024*1024) {
		t.Errorf("expected shared limiter at 7 MB/s, got %d", got)
	}
}

func TestPhase3_SetDefaultGDriveAccount_LockedDuringOperation(t *testing.T) {
	app := isolateApp(t, NewApp())

	// Create a local transfer to simulate an active operation
	tempDir, err := os.MkdirTemp("", "gdrive_lock_test_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempDir)

	srcDir := filepath.Join(tempDir, "src")
	tgtDir := filepath.Join(tempDir, "tgt")
	_ = os.MkdirAll(srcDir, 0755)
	_ = os.MkdirAll(tgtDir, 0755)

	f := filepath.Join(srcDir, "large_file.dat")
	// write 2MB to keep transfer busy
	_ = os.WriteFile(f, make([]byte, 2*1024*1024), 0644)

	// Start NC transfer with 1MB/s throttle to keep it busy
	err = app.NCStartCopy("local", []string{f}, "local", tgtDir, "smart_skip", 1, 1)
	if err != nil {
		t.Fatalf("NCStartCopy failed: %v", err)
	}

	// Wait up to 500ms for operation to be running
	running := false
	for i := 0; i < 20; i++ {
		if app.IsAnyOperationRunning() {
			running = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if running {
		accErr := app.SetDefaultGDriveAccount("new_account")
		if accErr == nil {
			t.Errorf("expected error when setting default GDrive account during active operation")
		} else if accErr.Error() != "aktif bir işlem devam ederken varsayılan Google Drive hesabı değiştirilemez" {
			t.Errorf("unexpected error message: %v", accErr)
		}
	}

	app.StopAllOperations()
}
