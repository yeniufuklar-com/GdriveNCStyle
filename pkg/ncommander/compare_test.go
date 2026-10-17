package ncommander_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/pkg/ncommander"
)

func TestFilterDifferingEntriesFromCompareItems(t *testing.T) {
	leftItems := []ncommander.FileEntry{
		{Name: "..", IsDir: true},
		{Name: "Documents", IsDir: true},
		{Name: "Photos", IsDir: true},
		{Name: "readme.txt", IsDir: false},
	}
	rightItems := []ncommander.FileEntry{
		{Name: "..", IsDir: true},
		{Name: "Documents", IsDir: true},
		{Name: "Photos", IsDir: true},
		{Name: "readme.txt", IsDir: false},
		{Name: "notes.txt", IsDir: false},
	}

	compareItems := []gdrive.CompareItem{
		// Documents has an internal diff
		{RelativePath: "Documents/report.docx", FileName: "report.docx", Status: gdrive.StatusModified},
		// Photos is completely synced
		{RelativePath: "Photos/1.jpg", FileName: "1.jpg", Status: gdrive.StatusSynced},
		// readme.txt is synced
		{RelativePath: "readme.txt", FileName: "readme.txt", Status: gdrive.StatusSynced},
		// notes.txt exists only on Drive (right)
		{RelativePath: "notes.txt", FileName: "notes.txt", Status: gdrive.StatusDriveOnly},
	}

	leftDiff, rightDiff := ncommander.FilterDifferingEntriesFromCompareItems(leftItems, rightItems, compareItems, true)

	if len(leftDiff) != 1 || leftDiff[0].Name != "Documents" {
		t.Fatalf("expected left differing to have Documents, got %+v", leftDiff)
	}

	if len(rightDiff) != 2 {
		t.Fatalf("expected right differing to have 2 items (Documents and notes.txt), got %+v", rightDiff)
	}
}

func TestCompareLocalDirectoriesRecursive(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nc_comp_test_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempDir)

	leftDir := filepath.Join(tempDir, "left")
	rightDir := filepath.Join(tempDir, "right")
	_ = os.MkdirAll(filepath.Join(leftDir, "sub"), 0755)
	_ = os.MkdirAll(filepath.Join(rightDir, "sub"), 0755)

	// Equal file
	_ = os.WriteFile(filepath.Join(leftDir, "same.txt"), []byte("hello"), 0644)
	_ = os.WriteFile(filepath.Join(rightDir, "same.txt"), []byte("hello"), 0644)
	now := time.Now()
	_ = os.Chtimes(filepath.Join(leftDir, "same.txt"), now, now)
	_ = os.Chtimes(filepath.Join(rightDir, "same.txt"), now, now)

	// Diff inside subfolder
	_ = os.WriteFile(filepath.Join(leftDir, "sub", "diff.txt"), []byte("left version"), 0644)
	_ = os.WriteFile(filepath.Join(rightDir, "sub", "diff.txt"), []byte("right version different size"), 0644)

	// Left only file
	_ = os.WriteFile(filepath.Join(leftDir, "only_left.txt"), []byte("left"), 0644)

	leftEntries := []ncommander.FileEntry{
		{Name: "same.txt", IsDir: false},
		{Name: "sub", IsDir: true},
		{Name: "only_left.txt", IsDir: false},
	}
	rightEntries := []ncommander.FileEntry{
		{Name: "same.txt", IsDir: false},
		{Name: "sub", IsDir: true},
	}

	res, leftDiff, rightDiff, err := ncommander.CompareLocalDirectoriesRecursive(leftDir, rightDir, leftEntries, rightEntries)
	if err != nil {
		t.Fatalf("CompareLocalDirectoriesRecursive failed: %v", err)
	}

	if res.Summary.TotalItems != 4 { // same.txt, sub, sub/diff.txt, only_left.txt
		t.Errorf("expected 4 total items, got %d", res.Summary.TotalItems)
	}
	if res.Summary.LocalOnlyCount != 1 {
		t.Errorf("expected 1 local only count, got %d", res.Summary.LocalOnlyCount)
	}
	if res.Summary.ModifiedCount != 1 {
		t.Errorf("expected 1 modified count, got %d", res.Summary.ModifiedCount)
	}
	if res.Summary.SyncedCount != 2 { // same.txt and sub folder itself
		t.Errorf("expected 2 synced count, got %d", res.Summary.SyncedCount)
	}

	if len(leftDiff) != 2 { // 'sub' (contains diff) and 'only_left.txt'
		t.Errorf("expected 2 left differing items, got %d (%+v)", len(leftDiff), leftDiff)
	}
	if len(rightDiff) != 1 { // 'sub'
		t.Errorf("expected 1 right differing item, got %d (%+v)", len(rightDiff), rightDiff)
	}
}
