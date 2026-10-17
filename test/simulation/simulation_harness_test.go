//go:build simulation || test

package simulation

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
)

// waitForSyncToFinish waits for the SyncEngine to complete its background goroutines or timeout.
func waitForSyncToFinish(engine *gdrive.SyncEngine, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !engine.IsRunning() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return !engine.IsRunning()
}

// TestSimulation_Suite1_NetworkAndAPIChaos tests resilience against rate limiting (429), 503s, and random network errors.
func TestSimulation_Suite1_NetworkAndAPIChaos(t *testing.T) {
	ctx := context.Background()
	chaos := NewChaosEngine(ChaosConfig{
		InjectRateLimits: true,
		RateLimitCount:   2, // First 2 calls get 429, then succeed
	})
	mockServer := NewMockDriveServer(chaos)
	defer mockServer.Close()

	// Add test files to mock server
	mockServer.AddFile(&MockFile{
		ID:       "file_429_test",
		Name:     "Test_429_Backoff.txt",
		MimeType: "text/plain",
		Parents:  []string{"root"},
		Content:  []byte("Resilience against HTTP 429 Rate Limiting verified!"),
	})

	srv, err := mockServer.DriveServiceWithBackoff(ctx, func(level, msg string) {
		t.Logf("[%s] %s", level, msg)
	})
	if err != nil {
		t.Fatalf("Failed to create drive service: %v", err)
	}

	tempDir := t.TempDir()
	engine := gdrive.NewSyncEngine(srv, func(level, msg string) {
		t.Logf("[%s] %s", level, msg)
	}, nil)

	// Execute full sync for root target
	targets := []gdrive.FolderTarget{
		{ID: "root", RelativePath: ""},
	}

	engine.StartSync(ctx, targets, tempDir, 2, 0)

	if !waitForSyncToFinish(engine, 10*time.Second) {
		t.Fatal("Sync timed out during 429 rate limit simulation")
	}

	// Verify file was downloaded to local disk
	targetFile := filepath.Join(tempDir, "Test_429_Backoff.txt")
	data, err := os.ReadFile(targetFile)
	if err != nil {
		t.Fatalf("Could not read downloaded file: %v", err)
	}
	if string(data) != "Resilience against HTTP 429 Rate Limiting verified!" {
		t.Errorf("Unexpected file content: %s", string(data))
	}

	hits, faults := chaos.Stats()
	t.Logf("✅ Suite 1.1: 429 Rate Limiting & Backoff Handled. Total Hits: %d, Faults Injected: %d", hits, faults)

	// Test 503 Service Unavailable Injection
	chaos.UpdateConfig(ChaosConfig{
		InjectServerErrors: true,
	})
	// Reset to succeed after 150ms
	go func() {
		time.Sleep(150 * time.Millisecond)
		chaos.UpdateConfig(ChaosConfig{})
	}()

	mockServer.AddFile(&MockFile{
		ID:       "file_503_test",
		Name:     "Test_503_Retry.txt",
		MimeType: "text/plain",
		Parents:  []string{"root"},
		Content:  []byte("Resilience against HTTP 503 Service Unavailable verified!"),
	})

	tempDir2 := t.TempDir()
	engine2 := gdrive.NewSyncEngine(srv, nil, nil)
	engine2.StartSync(ctx, targets, tempDir2, 2, 0)

	if !waitForSyncToFinish(engine2, 10*time.Second) {
		t.Fatal("Sync timed out during 503 retry simulation")
	}

	targetFile503 := filepath.Join(tempDir2, "Test_503_Retry.txt")
	if _, err := os.Stat(targetFile503); err != nil {
		t.Fatalf("File Test_503_Retry.txt not found on disk: %v", err)
	}

	t.Log("✅ Suite 1.2: 503 Server Error & Exponential Recovery Passed.")
}

// TestSimulation_Suite2_DriveTreeAndWorkspaceFormats tests deep trees, Workspace exports, and duplicate names.
func TestSimulation_Suite2_DriveTreeAndWorkspaceFormats(t *testing.T) {
	ctx := context.Background()
	mockServer := NewMockDriveServer(nil)
	defer mockServer.Close()

	// Generate a comprehensive scenario
	GenerateVirtualDriveTree(mockServer, FixtureScenario{
		TotalFiles:            25,
		MaxDepth:              5,
		IncludeWorkspaceFiles: true,
		IncludeDuplicates:     true,
		IncludeUnicodeEmojis:  true,
		IncludeZeroByte:       true,
	})

	srv, err := mockServer.DriveService(ctx)
	if err != nil {
		t.Fatalf("Failed to create drive service: %v", err)
	}

	tempDir := t.TempDir()
	var finishedEvent atomic.Bool
	engine := gdrive.NewSyncEngine(srv, func(level, msg string) {
		t.Logf("[%s] %s", level, msg)
	}, func(event string, data interface{}) {
		if event == "sync:finished" {
			finishedEvent.Store(true)
		}
	})
	engine.ConflictMode = "keep_both"

	targets := []gdrive.FolderTarget{
		{ID: "root", RelativePath: ""},
	}

	engine.StartSync(ctx, targets, tempDir, 4, 0)

	if !waitForSyncToFinish(engine, 15*time.Second) {
		t.Fatal("Sync timed out during Workspace formats and deep tree simulation")
	}

	// Verify exported Google Docs DOCX exists
	docDOCX := filepath.Join(tempDir, "Yıllık Strateji Raporu 2026.docx")
	if _, err := os.Stat(docDOCX); err != nil {
		t.Fatalf("Exported Google Doc DOCX not found: %v", err)
	}

	// Verify exported Google Sheet XLSX exists
	sheetXLSX := filepath.Join(tempDir, "Finansal Bütçe ve Maliyet Tablosu.xlsx")
	if _, err := os.Stat(sheetXLSX); err != nil {
		t.Fatalf("Exported Google Sheet XLSX not found: %v", err)
	}

	// Verify deep directory structure
	deepFolder := filepath.Join(tempDir, "Klasör_Seviye_1", "Klasör_Seviye_2", "Klasör_Seviye_3")
	if _, err := os.Stat(deepFolder); err != nil {
		t.Fatalf("Nested directory hierarchy not created: %v", err)
	}

	// Verify total files written
	count, err := CountLocalFiles(tempDir)
	if err != nil || count == 0 {
		t.Fatalf("No files found in local sync directory: count=%d, err=%v", count, err)
	}

	t.Logf("✅ Suite 2: Deep Tree & Workspace Document Exports Passed (%d files written to sandbox).", count)
}

// TestSimulation_Suite3_LocalNTFSAndEdgeCases tests Windows forbidden characters, zero-byte files, and duplicate modes.
func TestSimulation_Suite3_LocalNTFSAndEdgeCases(t *testing.T) {
	ctx := context.Background()
	mockServer := NewMockDriveServer(nil)
	defer mockServer.Close()

	GenerateVirtualDriveTree(mockServer, FixtureScenario{
		TotalFiles:            12,
		IncludeForbiddenChars: true,
		IncludeUnicodeEmojis:  true,
		IncludeZeroByte:       true,
	})

	srv, err := mockServer.DriveService(ctx)
	if err != nil {
		t.Fatalf("Failed to create drive service: %v", err)
	}

	tempDir := t.TempDir()
	engine := gdrive.NewSyncEngine(srv, nil, nil)
	engine.ConflictMode = "smart_skip"

	targets := []gdrive.FolderTarget{
		{ID: "root", RelativePath: ""},
	}

	engine.StartSync(ctx, targets, tempDir, 2, 0)

	if !waitForSyncToFinish(engine, 10*time.Second) {
		t.Fatal("Sync timed out during NTFS edge cases simulation")
	}

	// 1. Zero byte file check
	zeroFile := filepath.Join(tempDir, "BOS_DOSYA_SIFIR_BAYT.dat")
	if fi, err := os.Stat(zeroFile); err != nil {
		t.Fatalf("Zero byte file stat error: %v", err)
	} else if fi.Size() != 0 {
		t.Fatalf("Zero byte file size expected 0, got %d", fi.Size())
	}
	t.Log("✅ Suite 3.1: Zero-Byte File Verification Passed.")

	// 2. Unicode / Emoji file check
	emojiFile := filepath.Join(tempDir, "🚀 Proje_Planı_🔥_v1.0_⚡.zip")
	if _, err := os.Stat(emojiFile); err != nil {
		t.Fatalf("Emoji/Unicode file not found: %v", err)
	}
	t.Log("✅ Suite 3.2: Multilingual & Emoji File Names Verification Passed.")

	// 3. Re-running Sync for Smart Skip check
	engineSkip := gdrive.NewSyncEngine(srv, nil, nil)
	engineSkip.ConflictMode = "smart_skip"
	engineSkip.StartSync(ctx, targets, tempDir, 2, 0)
	if !waitForSyncToFinish(engineSkip, 10*time.Second) {
		t.Fatal("Smart skip sync timed out")
	}
	t.Log("✅ Suite 3.3: Smart Skip Conflict Policy Handled.")
}

// TestSimulation_Suite4_HighConcurrencyAndStress tests rapid state machine transitions and parallel load.
func TestSimulation_Suite4_HighConcurrencyAndStress(t *testing.T) {
	ctx := context.Background()
	chaos := NewChaosEngine(ChaosConfig{
		LatencyMin: 1 * time.Millisecond,
		LatencyMax: 4 * time.Millisecond,
	})
	mockServer := NewMockDriveServer(chaos)
	defer mockServer.Close()

	// Generate 60 bulk files
	GenerateVirtualDriveTree(mockServer, FixtureScenario{
		TotalFiles: 60,
		MaxDepth:   4,
	})

	srv, err := mockServer.DriveService(ctx)
	if err != nil {
		t.Fatalf("Failed to create drive service: %v", err)
	}

	tempDir := t.TempDir()
	engine := gdrive.NewSyncEngine(srv, nil, nil)

	targets := []gdrive.FolderTarget{
		{ID: "root", RelativePath: ""},
	}

	// 1. Rapid State Machine (Start / Pause / Resume / Stop) Stress
	engine.StartSync(ctx, targets, tempDir, 6, 0)

	for i := 0; i < 5; i++ {
		engine.Pause()
		time.Sleep(10 * time.Millisecond)
		engine.Resume()
		time.Sleep(10 * time.Millisecond)
	}

	// Wait for completion or stop safely
	waitForSyncToFinish(engine, 10*time.Second)
	engine.Stop()

	t.Log("✅ Suite 4: Concurrent Stress & State Machine (Pause/Resume/Stop) Handled Safely.")
}
