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

