package ncommander

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalDelete_FileOK(t *testing.T) {
	tempDir := t.TempDir()
	filePath := filepath.Join(tempDir, "testfile.txt")
	if err := os.WriteFile(filePath, []byte("data"), 0644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	src := NewLocalFileSource()
	ctx := context.Background()

	if err := src.Delete(ctx, filePath); err != nil {
		t.Fatalf("Delete failed on normal file: %v", err)
	}

	if _, err := os.Stat(filePath); !os.IsNotExist(err) {
		t.Fatalf("expected file to be deleted, but os.Stat returned: %v", err)
	}
}

func TestLocalDelete_NonEmptyDirRefused(t *testing.T) {
	tempDir := t.TempDir()
	childDir := filepath.Join(tempDir, "child_folder")
	if err := os.Mkdir(childDir, 0755); err != nil {
		t.Fatalf("failed to create child dir: %v", err)
	}
	childFile := filepath.Join(childDir, "child_file.txt")
	content := []byte("important user data")
	if err := os.WriteFile(childFile, content, 0644); err != nil {
		t.Fatalf("failed to create child file: %v", err)
	}

	src := NewLocalFileSource()
	ctx := context.Background()

	// Calling Delete on a non-empty directory must be refused
	err := src.Delete(ctx, childDir)
	if err == nil {
		t.Fatalf("expected Delete on non-empty directory to fail, but it succeeded")
	}

	// Verify directory and children still exist intact
	if _, statErr := os.Stat(childDir); statErr != nil {
		t.Fatalf("child dir was deleted or inaccessible: %v", statErr)
	}
	data, readErr := os.ReadFile(childFile)
	if readErr != nil {
		t.Fatalf("child file was deleted: %v", readErr)
	}
	if string(data) != string(content) {
		t.Fatalf("child file content corrupted: got %s, want %s", string(data), string(content))
	}
}

func TestLocalDelete_RootRefused(t *testing.T) {
	src := NewLocalFileSource()
	ctx := context.Background()

	tempDir := t.TempDir()
	vol := filepath.VolumeName(tempDir)

	rootCandidates := []string{
		"",
		".",
		"/",
		"\\",
	}
	if vol != "" {
		rootCandidates = append(rootCandidates, vol, vol+"\\", vol+"/")
	}

	for _, rootPath := range rootCandidates {
		err := src.Delete(ctx, rootPath)
		if err == nil {
			t.Errorf("expected Delete(%q) to be refused as root/volume, but got nil error", rootPath)
		}
	}
}

func TestLocalDelete_SymlinkDoesNotDeleteTarget(t *testing.T) {
	tempDir := t.TempDir()
	targetPath := filepath.Join(tempDir, "target_file.txt")
	targetContent := []byte("original target content")
	if err := os.WriteFile(targetPath, targetContent, 0644); err != nil {
		t.Fatalf("failed to create target file: %v", err)
	}

	linkPath := filepath.Join(tempDir, "symlink.lnk")
	if err := os.Symlink(targetPath, linkPath); err != nil {
		t.Skipf("skipping symlink test: symlinks not permitted in this environment: %v", err)
	}

	src := NewLocalFileSource()
	ctx := context.Background()

	if err := src.Delete(ctx, linkPath); err != nil {
		t.Fatalf("failed to delete symlink: %v", err)
	}

	// Symlink should be gone
	if _, err := os.Lstat(linkPath); !os.IsNotExist(err) {
		t.Fatalf("symlink still exists after Delete: %v", err)
	}

	// Target file must still exist and be intact
	gotData, err := os.ReadFile(targetPath)
	if err != nil {
		t.Fatalf("target file was removed when symlink was deleted: %v", err)
	}
	if string(gotData) != string(targetContent) {
		t.Fatalf("target content changed: got %s, want %s", string(gotData), string(targetContent))
	}
}
