package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestFavoritesSaveAndLoad(t *testing.T) {
	tempDir := t.TempDir()
	testFavPath := filepath.Join(tempDir, FavoritesFileName)

	data := &FavoritesData{
		NCFavorites: []NCFavoriteItem{
			{Path: "/test/dir1", Source: "local", Title: "Folder 1", UseCount: 3, LastUsed: 1000},
			{Path: "sftp://remote/path", Source: "remote", Title: "Remote SFTP", UseCount: 1, LastUsed: 2000},
		},
		CompareFavorites: []CompareFavoritePair{
			{LocalPath: "/local/data", DriveFolderID: "drive-123", DriveFolderName: "DriveData", Label: "My Pair"},
		},
	}

	jsonData, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		t.Fatalf("Marshal error: %v", err)
	}

	if err := os.WriteFile(testFavPath, jsonData, 0600); err != nil {
		t.Fatalf("WriteFile error: %v", err)
	}

	readBytes, err := os.ReadFile(testFavPath)
	if err != nil {
		t.Fatalf("ReadFile error: %v", err)
	}

	var loaded FavoritesData
	if err := json.Unmarshal(readBytes, &loaded); err != nil {
		t.Fatalf("Unmarshal error: %v", err)
	}

	if len(loaded.NCFavorites) != 2 {
		t.Errorf("Expected 2 NCFavorites, got %d", len(loaded.NCFavorites))
	}
	if len(loaded.CompareFavorites) != 1 {
		t.Errorf("Expected 1 CompareFavorites, got %d", len(loaded.CompareFavorites))
	}
	if loaded.NCFavorites[0].Title != "Folder 1" {
		t.Errorf("Expected 'Folder 1', got '%s'", loaded.NCFavorites[0].Title)
	}
	if loaded.CompareFavorites[0].DriveFolderID != "drive-123" {
		t.Errorf("Expected 'drive-123', got '%s'", loaded.CompareFavorites[0].DriveFolderID)
	}
}

func TestCompareFavoritePair_NewFieldsRoundTrip(t *testing.T) {
	in := CompareFavoritePair{ID: "f1", LocalPath: "/srv", LeftKind: "p_sftp", LeftPath: "/srv",
		RightKind: "gdrive:acc", RightPath: "/Yedek", RightDriveID: "d1"}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["left_drive_id"]; ok {
		t.Errorf("empty left_drive_id must be omitted: %s", b)
	}
	for _, k := range []string{"left_kind", "left_path", "right_kind", "right_path", "right_drive_id"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("missing json key %s: %s", k, b)
		}
	}
	var out CompareFavoritePair
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out != in {
		t.Errorf("round trip mismatch: %+v != %+v", out, in)
	}
	// legacy entry (pair in label) still loads and has empty new fields
	var legacy CompareFavoritePair
	if err := json.Unmarshal([]byte(`{"localPath":"/a","label":"pair:{}"}`), &legacy); err != nil || legacy.LeftKind != "" || legacy.Label != "pair:{}" {
		t.Errorf("legacy decode: %+v %v", legacy, err)
	}
}
