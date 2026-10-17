package ncommander

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGetLocalItemProperties(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nc_prop_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	// Create test file
	filePath := filepath.Join(tempDir, "sample.txt")
	testContent := "Hello NCommander Properties Test!"
	if err := os.WriteFile(filePath, []byte(testContent), 0644); err != nil {
		t.Fatalf("Failed to write test file: %v", err)
	}

	mgr := NewManager(nil, func(level, msg string) {}, nil)
	ctx := context.Background()

	// 1. Test Single File Properties
	props, err := mgr.GetItemProperties(ctx, string(SourceLocal), []string{filePath})
	if err != nil {
		t.Fatalf("GetItemProperties failed: %v", err)
	}

	if props.Name != "sample.txt" {
		t.Errorf("Expected name 'sample.txt', got '%s'", props.Name)
	}
	if props.IsDir {
		t.Errorf("Expected IsDir=false for file")
	}
	if props.Size != int64(len(testContent)) {
		t.Errorf("Expected size %d, got %d", len(testContent), props.Size)
	}
	if props.ModifiedTimeStr == "" {
		t.Errorf("Expected non-empty ModifiedTimeStr")
	}
	if props.Permissions == "" {
		t.Errorf("Expected non-empty Permissions")
	}

	// 2. Test Single Folder Properties
	folderProps, err := mgr.GetItemProperties(ctx, string(SourceLocal), []string{tempDir})
	if err != nil {
		t.Fatalf("GetItemProperties failed for folder: %v", err)
	}
	if !folderProps.IsDir {
		t.Errorf("Expected IsDir=true for folder")
	}

	// 3. Test CalculateFolderStats
	subFolder := filepath.Join(tempDir, "subdir")
	_ = os.MkdirAll(subFolder, 0755)
	_ = os.WriteFile(filepath.Join(subFolder, "sub.txt"), []byte("sub content"), 0644)

	files, folders, bytes, sizeOnDisk, err := mgr.CalculateFolderStats(ctx, string(SourceLocal), tempDir)
	if err != nil {
		t.Fatalf("CalculateFolderStats failed: %v", err)
	}
	if files != 2 {
		t.Errorf("Expected 2 files, got %d", files)
	}
	if folders != 1 {
		t.Errorf("Expected 1 folder, got %d", folders)
	}
	if bytes != int64(len(testContent)+len("sub content")) {
		t.Errorf("Expected %d bytes, got %d", len(testContent)+len("sub content"), bytes)
	}
	if sizeOnDisk <= 0 {
		t.Errorf("Expected positive sizeOnDisk, got %d", sizeOnDisk)
	}

	// 4. Test Multi-Select Properties
	multiProps, err := mgr.GetItemProperties(ctx, string(SourceLocal), []string{filePath, subFolder})
	if err != nil {
		t.Fatalf("GetItemProperties failed for multi-select: %v", err)
	}
	if !multiProps.IsMultiSelect {
		t.Errorf("Expected IsMultiSelect=true")
	}
	if multiProps.TotalSelectedFiles != 1 || multiProps.TotalSelectedFolders != 1 {
		t.Errorf("Expected 1 file and 1 folder selected, got %d files, %d folders", multiProps.TotalSelectedFiles, multiProps.TotalSelectedFolders)
	}

	// 5. Test CalculateFileHash
	hash, err := mgr.CalculateFileHash(ctx, string(SourceLocal), filePath, "md5")
	if err != nil {
		t.Fatalf("CalculateFileHash failed: %v", err)
	}
	if hash == "" {
		t.Errorf("Expected non-empty MD5 hash")
	}
}

func TestGetGDriveItemProperties_Mock(t *testing.T) {
	now := time.Now()
	mockSrc := &mockFileSource{
		kind:    SourceGDrive,
		entries: make(map[string][]FileEntry),
		files:   make(map[string][]byte),
		stats:   make(map[string]FileEntry),
	}

	entry := FileEntry{
		Name:        "presentation.pdf",
		FullPath:    "/presentation.pdf",
		IsDir:       false,
		Size:        1048576,
		DriveID:     "drive_id_123",
		Md5Checksum: "mock_md5_hash",
		ModifiedUtc: &now,
		ModTimeStr:  now.Format("02.01.2006 15:04:05"),
	}
	mockSrc.stats[entry.FullPath] = entry

	mgr := NewManager(nil, func(level, msg string) {}, nil)
	mgr.remoteSources["gdrive_mock"] = mockSrc
	ctx := context.Background()

	props, err := mgr.GetItemProperties(ctx, "gdrive_mock", []string{entry.FullPath})
	if err != nil {
		t.Fatalf("GetItemProperties failed for mock gdrive: %v", err)
	}

	if props.Name != "presentation.pdf" {
		t.Errorf("Expected name presentation.pdf, got %s", props.Name)
	}
	if props.Size != 1048576 {
		t.Errorf("Expected size 1048576, got %d", props.Size)
	}
}
