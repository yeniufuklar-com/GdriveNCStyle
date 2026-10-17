package gdrive

import (
	"context"
	"sort"
	"testing"
	"time"
)

func TestScanDuplicateFolders_NilService(t *testing.T) {
	_, err := ScanDuplicateFolders(context.Background(), nil, "root")
	if err == nil {
		t.Fatal("Expected error for nil service, got nil")
	}
}

func TestDedupEngine_StateControls(t *testing.T) {
	engine := NewDedupEngine(nil, nil, nil)
	if engine.IsRunning() {
		t.Fatal("Engine should not be running initially")
	}
	if engine.IsPaused() {
		t.Fatal("Engine should not be paused initially")
	}

	engine.Pause()
	// Should not be paused if not running
	if engine.IsPaused() {
		t.Fatal("Engine should not pause if not running")
	}

	engine.Stop()
	if engine.IsRunning() {
		t.Fatal("Engine should remain not running")
	}
}

func TestDuplicateFolderSorting_OldestFirst(t *testing.T) {
	t1, _ := time.Parse(time.RFC3339, "2024-01-01T10:00:00Z")
	t2, _ := time.Parse(time.RFC3339, "2024-02-01T10:00:00Z")
	t3, _ := time.Parse(time.RFC3339, "2024-03-01T10:00:00Z")

	folders := []folderMeta{
		{id: "id_new", name: "alt1", createdTime: t3},
		{id: "id_oldest", name: "alt1", createdTime: t1},
		{id: "id_mid", name: "alt1", createdTime: t2},
	}

	sort.Slice(folders, func(i, j int) bool {
		if !folders[i].createdTime.IsZero() && !folders[j].createdTime.IsZero() {
			return folders[i].createdTime.Before(folders[j].createdTime)
		}
		return folders[i].id < folders[j].id
	})

	if folders[0].id != "id_oldest" {
		t.Fatalf("Expected oldest folder id_oldest at index 0, got %s", folders[0].id)
	}
	if folders[1].id != "id_mid" {
		t.Fatalf("Expected id_mid at index 1, got %s", folders[1].id)
	}
	if folders[2].id != "id_new" {
		t.Fatalf("Expected id_new at index 2, got %s", folders[2].id)
	}
}
