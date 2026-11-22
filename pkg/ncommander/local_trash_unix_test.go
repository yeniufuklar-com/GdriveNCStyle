//go:build !windows

package ncommander

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFreedesktopTrash_WritesInfoAndMovesFile(t *testing.T) {
	tmpXdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", tmpXdg)

	// Place source inside another subfolder of t.TempDir() (same filesystem as tmpXdg) so os.Rename succeeds.
	srcDir := t.TempDir()
	target := filepath.Join(srcDir, "rapor dosyası.txt")
	if err := os.WriteFile(target, []byte("trashing test"), 0644); err != nil {
		t.Fatalf("write test file failed: %v", err)
	}

	if err := moveToFreedesktopTrash(target); err != nil {
		t.Fatalf("moveToFreedesktopTrash failed: %v", err)
	}

	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("expected original file moved away, got err=%v", err)
	}

	trashedFile := filepath.Join(tmpXdg, "Trash", "files", "rapor dosyası.txt")
	if _, err := os.Stat(trashedFile); err != nil {
		t.Fatalf("expected trashed file at %s, got err=%v", trashedFile, err)
	}

	infoPath := filepath.Join(tmpXdg, "Trash", "info", "rapor dosyası.txt.trashinfo")
	infoBytes, err := os.ReadFile(infoPath)
	if err != nil {
		t.Fatalf("expected .trashinfo at %s, got err=%v", infoPath, err)
	}
	infoStr := string(infoBytes)
	if !strings.Contains(infoStr, "[Trash Info]") || !strings.Contains(infoStr, "Path=") || !strings.Contains(infoStr, "DeletionDate=") {
		t.Fatalf("invalid .trashinfo contents: %s", infoStr)
	}
}
