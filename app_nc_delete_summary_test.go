package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gdrive_mirror_wails/pkg/ncommander"
)

func TestApp_NCDeleteSummary(t *testing.T) {
	// 1. nil ncManager error
	a := NewApp()
	a.ncManager = nil
	if _, err := a.NCDeleteSummary("local", []string{"/tmp"}); err == nil {
		t.Fatal("expected error when ncManager is nil, got nil")
	}

	// Initialize ncManager
	a.ncManager = ncommander.NewManager(nil, nil, nil)

	// 2. Unknown source error
	if _, err := a.NCDeleteSummary("unknown_source_xyz", []string{"/some/path"}); err == nil {
		t.Fatal("expected error on unknown source, got nil")
	} else if !strings.Contains(err.Error(), "tanımsız") {
		t.Logf("got error on unknown source: %v", err)
	}

	// 3. Valid local call
	tempDir := t.TempDir()
	testFile := filepath.Join(tempDir, "file.txt")
	if err := os.WriteFile(testFile, []byte("hello"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	summary, err := a.NCDeleteSummary("local", []string{testFile})
	if err != nil {
		t.Fatalf("NCDeleteSummary on local source failed: %v", err)
	}
	if summary == nil {
		t.Fatal("expected non-nil summary")
	}
	if summary.TotalFiles != 1 {
		t.Errorf("expected TotalFiles=1, got %d", summary.TotalFiles)
	}
	if summary.TotalBytes != 5 {
		t.Errorf("expected TotalBytes=5, got %d", summary.TotalBytes)
	}
	if summary.HasNonEmpty {
		t.Errorf("expected HasNonEmpty=false for single file, got true")
	}
}
