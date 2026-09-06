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
