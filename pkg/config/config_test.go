package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestConfig_Defaults(t *testing.T) {
	cfg := &AppConfig{
		DriveFolderID:              "",
		LocalSyncPath:              "",
		EnableFileLogging:          true,
		UploadTargetDriveID:        "root",
		UploadTargetDriveName:      "Google Drive Kök (root)",
		UploadLocalPaths:           make([]string, 0),
		ActiveTab:                  "download",
		SelectedLanguage:           "tr",
		DownloadConflictMode:       "smart_skip",
		UploadConflictMode:         "smart_skip",
		ConcurrentWorkers:          6,
		MaxSpeedMBps:               0,
		GmailTargetDriveFolderID:   "",
		GmailTargetDriveFolderName: "Gelen Maillerim",
		GmailGroupingType:          "subject_grouped",
		GmailAllowedExtensions:     "doc;docx;txt;pdf;xls;xlsx;jpg;jpeg;png;zip;rar;mp3;mp4;psd;crd;gz;xlsm",
		GmailStartDate:             "",
		GmailEndDate:               "",
		GmailNDaysBefore:           30,
		GmailEmailFilter:           "",
		GmailProcessLabelName:      "Drive'a Kaydedildi",
	}

	if cfg.ConcurrentWorkers != 6 {
		t.Errorf("expected ConcurrentWorkers 6, got %d", cfg.ConcurrentWorkers)
	}

	if cfg.MaxSpeedMBps != 0 {
		t.Errorf("expected MaxSpeedMBps 0, got %d", cfg.MaxSpeedMBps)
	}

	if cfg.DownloadConflictMode != "smart_skip" {
		t.Errorf("expected DownloadConflictMode 'smart_skip', got '%s'", cfg.DownloadConflictMode)
	}

	if cfg.UploadConflictMode != "smart_skip" {
		t.Errorf("expected UploadConflictMode 'smart_skip', got '%s'", cfg.UploadConflictMode)
	}

	if cfg.SelectedLanguage != "tr" {
		t.Errorf("expected SelectedLanguage 'tr', got '%s'", cfg.SelectedLanguage)
	}
}

func TestConfig_SaveAndLoadRoundTrip(t *testing.T) {
	tempDir := t.TempDir()
	tempConfigFile := filepath.Join(tempDir, "config.json")

	originalCfg := &AppConfig{
		DriveFolderID:              "folder-123",
		LocalSyncPath:              "D:/SyncDir",
		EnableFileLogging:          true,
		UploadTargetDriveID:        "target-456",
		UploadTargetDriveName:      "Hedef Klasör",
		UploadLocalPaths:           []string{"C:/Data/Folder1", "C:/Data/Folder2"},
		UploadItemCustomStates: map[string]map[string]bool{
			"C:/Data/Folder1": {
				"C:/Data/Folder1/a.txt": true,
				"C:/Data/Folder1/b.txt": false,
			},
		},
		UploadPathSelections: map[string]PathSelectionSummary{
			"C:/Data/Folder1": {
				SelectedFiles:   1,
				SelectedFolders: 0,
			},
		},
		ActiveTab:                  "upload",
		SelectedLanguage:           "en",
		DownloadConflictMode:       "md5_verify",
		UploadConflictMode:         "newer_only",
		GmailTargetDriveFolderID:   "gmail-789",
		GmailTargetDriveFolderName: "My Emails",
		GmailGroupingType:          "date_grouped",
		GmailAllowedExtensions:     "pdf;docx;xlsx",
		GmailStartDate:             "2026-01-01",
		GmailEndDate:               "2026-09-01",
		GmailNDaysBefore:           60,
		GmailEmailFilter:           "invoice",
		GmailProcessLabelName:      "Saved",
		GmailSaveBodyAsImage:       true,
	}

	data, err := json.MarshalIndent(originalCfg, "", "  ")
	if err != nil {
		t.Fatalf("failed to marshal config: %v", err)
	}

	if err := os.WriteFile(tempConfigFile, data, 0644); err != nil {
		t.Fatalf("failed to write config file: %v", err)
	}

	readData, err := os.ReadFile(tempConfigFile)
	if err != nil {
		t.Fatalf("failed to read written config: %v", err)
	}

	loadedCfg := &AppConfig{}
	if err := json.Unmarshal(readData, loadedCfg); err != nil {
		t.Fatalf("failed to unmarshal config: %v", err)
	}

	if loadedCfg.DownloadConflictMode != "md5_verify" {
		t.Errorf("expected DownloadConflictMode 'md5_verify', got '%s'", loadedCfg.DownloadConflictMode)
	}

	if loadedCfg.UploadConflictMode != "newer_only" {
		t.Errorf("expected UploadConflictMode 'newer_only', got '%s'", loadedCfg.UploadConflictMode)
	}

	if loadedCfg.SelectedLanguage != "en" {
		t.Errorf("expected SelectedLanguage 'en', got '%s'", loadedCfg.SelectedLanguage)
	}

	if len(loadedCfg.UploadLocalPaths) != 2 {
		t.Errorf("expected 2 upload local paths, got %d", len(loadedCfg.UploadLocalPaths))
	}

	if len(loadedCfg.UploadItemCustomStates["C:/Data/Folder1"]) != 2 {
		t.Errorf("expected 2 custom item states, got %d", len(loadedCfg.UploadItemCustomStates["C:/Data/Folder1"]))
	}

	if loadedCfg.UploadPathSelections["C:/Data/Folder1"].SelectedFiles != 1 {
		t.Errorf("expected 1 selected file, got %d", loadedCfg.UploadPathSelections["C:/Data/Folder1"].SelectedFiles)
	}
}

func TestConfig_DownloadSelectedTargetsRoundTrip(t *testing.T) {
	tempDir := t.TempDir()
	tempConfigFile := filepath.Join(tempDir, "config.json")

	originalCfg := &AppConfig{
		DriveFolderID: "root",
		LocalSyncPath: "C:/SyncFolder",
		DownloadSelectedTargets: map[string]DownloadTargetItem{
			"folder_123": {
				ID:       "folder_123",
				Name:     "Belgeler 2026",
				IsFolder: true,
				Size:     0,
				MimeType: "application/vnd.google-apps.folder",
			},
			"file_456": {
				ID:       "file_456",
				Name:     "rapor.pdf",
				IsFolder: false,
				Size:     1048576,
				MimeType: "application/pdf",
			},
		},
	}

	data, err := json.MarshalIndent(originalCfg, "", "  ")
	if err != nil {
		t.Fatalf("failed to marshal config: %v", err)
	}

	if err := os.WriteFile(tempConfigFile, data, 0644); err != nil {
		t.Fatalf("failed to write config file: %v", err)
	}

	loadedCfg, err := LoadConfigFromPath(tempConfigFile)
	if err != nil {
		t.Fatalf("LoadConfigFromPath failed: %v", err)
	}

	if loadedCfg.DownloadSelectedTargets == nil {
		t.Fatal("expected non-nil DownloadSelectedTargets")
	}

	if len(loadedCfg.DownloadSelectedTargets) != 2 {
		t.Fatalf("expected 2 items, got %d", len(loadedCfg.DownloadSelectedTargets))
	}

	folderItem, ok := loadedCfg.DownloadSelectedTargets["folder_123"]
	if !ok {
		t.Fatalf("expected key folder_123 to exist")
	}
	if !folderItem.IsFolder || folderItem.Name != "Belgeler 2026" {
		t.Errorf("unexpected folderItem: %+v", folderItem)
	}

	fileItem, ok := loadedCfg.DownloadSelectedTargets["file_456"]
	if !ok {
		t.Fatalf("expected key file_456 to exist")
	}
	if fileItem.IsFolder || fileItem.Name != "rapor.pdf" || fileItem.Size != 1048576 {
		t.Errorf("unexpected fileItem: %+v", fileItem)
	}
}

func TestConfig_BackwardCompatibility_NoDownloadTargets(t *testing.T) {
	tempDir := t.TempDir()
	tempConfigFile := filepath.Join(tempDir, "legacy_config.json")

	// Simulate legacy JSON that has no download_selected_targets field
	legacyJSON := `{
		"drive_folder_id": "root",
		"local_sync_path": "C:/OldSync",
		"enable_file_logging": true
	}`

	if err := os.WriteFile(tempConfigFile, []byte(legacyJSON), 0644); err != nil {
		t.Fatalf("failed to write legacy config file: %v", err)
	}

	loadedCfg, err := LoadConfigFromPath(tempConfigFile)
	if err != nil {
		t.Fatalf("LoadConfigFromPath failed on legacy json: %v", err)
	}

	// Must be automatically initialized to non-nil empty map by LoadConfig
	if loadedCfg.DownloadSelectedTargets == nil {
		t.Fatal("expected DownloadSelectedTargets to be non-nil empty map on legacy config load")
	}

	if len(loadedCfg.DownloadSelectedTargets) != 0 {
		t.Errorf("expected 0 targets, got %d", len(loadedCfg.DownloadSelectedTargets))
	}
}

func TestConfig_NCommanderThemeAndUIFields(t *testing.T) {
	tempDir := t.TempDir()
	tempConfigFile := filepath.Join(tempDir, "theme_config.json")

	cfg := &AppConfig{
		DriveFolderID: "root",
		NCTheme: map[string]string{
			"panel_bg":    "#000080",
			"panel_fg":    "#ffffff",
			"selected_bg": "#ffff55",
			"selected_fg": "#000000",
		},
		NCThemeSlots: []*NCThemeSlot{
			{
				Name: "Koyu Tema",
				Colors: map[string]string{
					"panel_bg": "#1e1e2e",
					"panel_fg": "#cdd6f4",
				},
			},
			nil,
		},
		NCConflictMode:     "overwrite",
		DriveTreeSortOrder: "name_asc",
		LogHeight:          240,
	}

	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal error: %v", err)
	}

	if err := os.WriteFile(tempConfigFile, data, 0644); err != nil {
		t.Fatalf("write error: %v", err)
	}

	loaded, err := LoadConfigFromPath(tempConfigFile)
	if err != nil {
		t.Fatalf("load error: %v", err)
	}

	if loaded.NCTheme["panel_bg"] != "#000080" {
		t.Errorf("expected #000080, got %s", loaded.NCTheme["panel_bg"])
	}
	if len(loaded.NCThemeSlots) != 2 || loaded.NCThemeSlots[0].Name != "Koyu Tema" || loaded.NCThemeSlots[0].Colors["panel_bg"] != "#1e1e2e" || loaded.NCThemeSlots[1] != nil {
		t.Errorf("unexpected theme slots: %+v", loaded.NCThemeSlots)
	}
	if loaded.NCConflictMode != "overwrite" {
		t.Errorf("expected overwrite, got %s", loaded.NCConflictMode)
	}
	if loaded.DriveTreeSortOrder != "name_asc" {
		t.Errorf("expected name_asc, got %s", loaded.DriveTreeSortOrder)
	}
	if loaded.LogHeight != 240 {
		t.Errorf("expected 240, got %d", loaded.LogHeight)
	}
}

func TestConfigVisibleTabsDefaultsAndPersistence(t *testing.T) {
	tempDir := t.TempDir()

	// 1. Missing config file defaults to ActiveTab="ncommander" and all 4 optional tabs OFF
	missingPath := filepath.Join(tempDir, "missing_config.json")
	defCfg, err := LoadConfigFromPath(missingPath)
	if err != nil {
		t.Fatalf("LoadConfigFromPath(missing) failed: %v", err)
	}
	if defCfg.ActiveTab != "ncommander" {
		t.Errorf("expected default ActiveTab 'ncommander', got %q", defCfg.ActiveTab)
	}
	if defCfg.ShowTabDownload || defCfg.ShowTabUpload || defCfg.ShowTabCompare || defCfg.ShowTabGmail {
		t.Errorf("expected all 4 optional tabs default false, got %+v", defCfg)
	}

	// 2. Legacy config without show_tab_* fields leaves all 4 optional tabs false
	legacyPath := filepath.Join(tempDir, "legacy_config.json")
	if err := os.WriteFile(legacyPath, []byte(`{"active_tab":"download","selected_language":"tr"}`), 0644); err != nil {
		t.Fatalf("write legacy failed: %v", err)
	}
	legacyCfg, err := LoadConfigFromPath(legacyPath)
	if err != nil {
		t.Fatalf("LoadConfigFromPath(legacy) failed: %v", err)
	}
	if legacyCfg.ShowTabDownload || legacyCfg.ShowTabUpload || legacyCfg.ShowTabCompare || legacyCfg.ShowTabGmail {
		t.Errorf("expected legacy config to keep all 4 optional tabs false, got dl=%v up=%v cmp=%v gm=%v",
			legacyCfg.ShowTabDownload, legacyCfg.ShowTabUpload, legacyCfg.ShowTabCompare, legacyCfg.ShowTabGmail)
	}

	// 3. Round-trip persistence of mixed visibility flags
	roundPath := filepath.Join(tempDir, "round_config.json")
	in := &AppConfig{
		ActiveTab:       "gmail",
		ShowTabDownload: true,
		ShowTabUpload:   false,
		ShowTabCompare:  false,
		ShowTabGmail:    true,
	}
	if err := SaveConfigToPath(in, roundPath); err != nil {
		t.Fatalf("SaveConfigToPath failed: %v", err)
	}
	out, err := LoadConfigFromPath(roundPath)
	if err != nil {
		t.Fatalf("LoadConfigFromPath(round) failed: %v", err)
	}
	if !out.ShowTabDownload || out.ShowTabUpload || out.ShowTabCompare || !out.ShowTabGmail {
		t.Errorf("round-trip tab visibility mismatch: dl=%v up=%v cmp=%v gm=%v",
			out.ShowTabDownload, out.ShowTabUpload, out.ShowTabCompare, out.ShowTabGmail)
	}
}

