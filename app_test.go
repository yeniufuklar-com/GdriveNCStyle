package main

import (
	"os"
	"path/filepath"
	"testing"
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
