package ncommander

import (
	"context"
	"testing"
)

func TestLocalSource_GetDrivesAndRootList(t *testing.T) {
	drives := GetDrives()
	if len(drives) == 0 {
		t.Fatal("Expected at least 1 root drive/mount point")
	}

	for _, d := range drives {
		if d.FullPath == "" {
			t.Errorf("Expected non-empty FullPath for drive entry: %+v", d)
		}
		if !d.IsDir {
			t.Errorf("Expected IsDir to be true for drive entry: %+v", d)
		}
	}

	src := NewLocalFileSource()
	ctx := context.Background()

	// Listing ComputerRootPath should return GetDrives()
	rootEntries, err := src.List(ctx, ComputerRootPath)
	if err != nil {
		t.Fatalf("src.List(ComputerRootPath) failed: %v", err)
	}
	if len(rootEntries) != len(drives) {
		t.Errorf("Expected %d root entries, got %d", len(drives), len(rootEntries))
	}
}
