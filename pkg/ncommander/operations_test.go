package ncommander

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTransferEngine_LocalToLocalCopy(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nc_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	srcDir := filepath.Join(tempDir, "src")
	tgtDir := filepath.Join(tempDir, "tgt")
	_ = os.MkdirAll(srcDir, 0755)
	_ = os.MkdirAll(tgtDir, 0755)

	file1 := filepath.Join(srcDir, "test1.txt")
	_ = os.WriteFile(file1, []byte("Hello NCommander Transfer Engine 1"), 0644)

	subDir := filepath.Join(srcDir, "subdir")
	_ = os.MkdirAll(subDir, 0755)
	file2 := filepath.Join(subDir, "test2.txt")
	_ = os.WriteFile(file2, []byte("Hello NCommander Subfile 2"), 0644)

	var finishedReceived bool
	finishedChan := make(chan bool, 1)

	engine := NewTransferEngine(func(level, msg string) {
		t.Logf("[%s] %s", level, msg)
	}, func(event string, data interface{}) {
		if event == "nc:finished" {
			finishedReceived = true
			finishedChan <- true
		}
	})

	localFs := NewLocalFileSource()
	ctx := context.Background()

	engine.StartTransfer(ctx, OpCopy, localFs, []string{file1, subDir}, localFs, tgtDir, ConflictOverwrite, 2, 0)

	select {
	case <-finishedChan:
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for transfer to finish")
	}

	if !finishedReceived {
		t.Error("Expected nc:finished event")
	}

	tgtFile1 := filepath.Join(tgtDir, "test1.txt")
	if _, err := os.Stat(tgtFile1); err != nil {
		t.Errorf("Target file 1 was not copied: %v", err)
	}

	tgtFile2 := filepath.Join(tgtDir, "subdir", "test2.txt")
	if _, err := os.Stat(tgtFile2); err != nil {
		t.Errorf("Target file 2 in subdir was not copied: %v", err)
	}
}

func TestTransferEngine_LocalToLocalMove(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nc_test_move_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	srcDir := filepath.Join(tempDir, "src")
	tgtDir := filepath.Join(tempDir, "tgt")
	_ = os.MkdirAll(srcDir, 0755)
	_ = os.MkdirAll(tgtDir, 0755)

	file1 := filepath.Join(srcDir, "moveme.txt")
	_ = os.WriteFile(file1, []byte("Move content"), 0644)

	finishedChan := make(chan bool, 1)

	engine := NewTransferEngine(nil, func(event string, data interface{}) {
		if event == "nc:finished" {
			finishedChan <- true
		}
	})

	localFs := NewLocalFileSource()
	ctx := context.Background()

	engine.StartTransfer(ctx, OpMove, localFs, []string{file1}, localFs, tgtDir, ConflictOverwrite, 2, 0)

	select {
	case <-finishedChan:
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for move to finish")
	}

	tgtFile1 := filepath.Join(tgtDir, "moveme.txt")
	if _, err := os.Stat(tgtFile1); err != nil {
		t.Errorf("Target file not found after move: %v", err)
	}
	if _, err := os.Stat(file1); !os.IsNotExist(err) {
		t.Errorf("Source file should have been deleted after move: %v", err)
	}
}

func TestLocalFileSource_Rename(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nc_rename_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	oldFile := filepath.Join(tempDir, "original.txt")
	_ = os.WriteFile(oldFile, []byte("Rename content"), 0644)

	localFs := NewLocalFileSource()
	ctx := context.Background()

	// 1. Rename via LocalFileSource
	err = localFs.Rename(ctx, oldFile, "renamed.txt")
	if err != nil {
		t.Fatalf("Rename failed: %v", err)
	}

	newFile := filepath.Join(tempDir, "renamed.txt")
	if _, err := os.Stat(newFile); err != nil {
		t.Errorf("Renamed file does not exist: %v", err)
	}
	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Errorf("Old file should not exist after rename: %v", err)
	}

	// 2. Rename via Manager
	mgr := NewManager(nil, nil, nil)
	err = mgr.Rename(ctx, string(SourceLocal), newFile, "manager_renamed.txt")
	if err != nil {
		t.Fatalf("Manager Rename failed: %v", err)
	}

	finalFile := filepath.Join(tempDir, "manager_renamed.txt")
	if _, err := os.Stat(finalFile); err != nil {
		t.Errorf("Final renamed file does not exist: %v", err)
	}
}

func TestTransferEngine_MoveWithSmartSkipDeletesSource(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nc_test_smartskip_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	srcDir := filepath.Join(tempDir, "src")
	tgtDir := filepath.Join(tempDir, "tgt")
	_ = os.MkdirAll(srcDir, 0755)
	_ = os.MkdirAll(tgtDir, 0755)

	srcFile := filepath.Join(srcDir, "duplicate.txt")
	tgtFile := filepath.Join(tgtDir, "duplicate.txt")

	content := []byte("Identical content in both source and target")
	_ = os.WriteFile(srcFile, content, 0644)
	_ = os.WriteFile(tgtFile, content, 0644)

	// Set exact same modification time
	now := time.Now().Truncate(time.Second)
	_ = os.Chtimes(srcFile, now, now)
	_ = os.Chtimes(tgtFile, now, now)

	finishedChan := make(chan bool, 1)
	engine := NewTransferEngine(nil, func(event string, data interface{}) {
		if event == "nc:finished" {
			finishedChan <- true
		}
	})

	localFs := NewLocalFileSource()
	ctx := context.Background()

	// Perform Move with ConflictSmartSkip
	engine.StartTransfer(ctx, OpMove, localFs, []string{srcFile}, localFs, tgtDir, ConflictSmartSkip, 2, 0)

	select {
	case <-finishedChan:
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for move to finish")
	}

	// Target file must still exist intact
	if _, err := os.Stat(tgtFile); err != nil {
		t.Errorf("Target file should exist after smart skip move: %v", err)
	}
	// Source file MUST be deleted because it was a Move operation
	if _, err := os.Stat(srcFile); !os.IsNotExist(err) {
		t.Errorf("Source file should have been deleted on smart skip move: %v", err)
	}
}

func TestTransferEngine_MoveEmptyFolder(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nc_test_empty_folder_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	srcDir := filepath.Join(tempDir, "src")
	tgtDir := filepath.Join(tempDir, "tgt")
	emptyFolder := filepath.Join(srcDir, "EmptyChildFolder")
	_ = os.MkdirAll(emptyFolder, 0755)
	_ = os.MkdirAll(tgtDir, 0755)

	finishedChan := make(chan bool, 1)
	engine := NewTransferEngine(nil, func(event string, data interface{}) {
		if event == "nc:finished" {
			finishedChan <- true
		}
	})

	localFs := NewLocalFileSource()
	ctx := context.Background()

	// Perform Move on the empty folder
	engine.StartTransfer(ctx, OpMove, localFs, []string{emptyFolder}, localFs, tgtDir, ConflictSmartSkip, 2, 0)

	select {
	case <-finishedChan:
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for empty folder move to finish")
	}

	tgtEmptyFolder := filepath.Join(tgtDir, "EmptyChildFolder")
	// Target empty folder must exist
	if fi, err := os.Stat(tgtEmptyFolder); err != nil || !fi.IsDir() {
		t.Errorf("Target empty folder should exist after move: %v", err)
	}
	// Source empty folder must be deleted
	if _, err := os.Stat(emptyFolder); !os.IsNotExist(err) {
		t.Errorf("Source empty folder should be deleted after move: %v", err)
	}
}

func TestTransferEngine_SmartSkip_DifferentTimestamp_SameMD5(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nc_test_smartskip_md5_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	srcDir := filepath.Join(tempDir, "src")
	tgtDir := filepath.Join(tempDir, "tgt")
	_ = os.MkdirAll(srcDir, 0755)
	_ = os.MkdirAll(tgtDir, 0755)

	content := []byte("Yapay zekayi insanligin hayrina kullanma kilavuzu video icerigi")
	srcFile := filepath.Join(srcDir, "YapayZekayı.mp4")
	tgtFile := filepath.Join(tgtDir, "YapayZekayı.mp4")

	_ = os.WriteFile(srcFile, content, 0644)
	_ = os.WriteFile(tgtFile, content, 0644)

	// Set DIFFERENT timestamps on src and tgt files (e.g. 1 year apart)
	pastTime := time.Now().Add(-365 * 24 * time.Hour)
	futureTime := time.Now()
	_ = os.Chtimes(srcFile, pastTime, pastTime)
	_ = os.Chtimes(tgtFile, futureTime, futureTime)

	finishedChan := make(chan bool, 1)
	engine := NewTransferEngine(nil, func(event string, data interface{}) {
		if event == "nc:finished" {
			finishedChan <- true
		}
	})

	localFs := NewLocalFileSource()
	ctx := context.Background()

	// Perform Move with ConflictSmartSkip
	engine.StartTransfer(ctx, OpMove, localFs, []string{srcFile}, localFs, tgtDir, ConflictSmartSkip, 2, 0)

	select {
	case <-finishedChan:
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for move to finish")
	}

	// Target file must exist with original content
	tgtContent, err := os.ReadFile(tgtFile)
	if err != nil || string(tgtContent) != string(content) {
		t.Errorf("Target file content should match: %v", err)
	}

	// Source file MUST be deleted because MD5 matched and it was a Move operation
	if _, err := os.Stat(srcFile); !os.IsNotExist(err) {
		t.Errorf("Source file should have been deleted on MD5-verified smart skip move: %v", err)
	}
}

func TestTransferEngine_SmartSkip_DifferentTimestamp_DifferentMD5(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nc_test_smartskip_diff_md5_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	srcDir := filepath.Join(tempDir, "src")
	tgtDir := filepath.Join(tempDir, "tgt")
	_ = os.MkdirAll(srcDir, 0755)
	_ = os.MkdirAll(tgtDir, 0755)

	// Same size (10 bytes), different content!
	contentSrc := []byte("1234567890")
	contentTgt := []byte("0987654321")
	srcFile := filepath.Join(srcDir, "dosya.txt")
	tgtFile := filepath.Join(tgtDir, "dosya.txt")

	_ = os.WriteFile(srcFile, contentSrc, 0644)
	_ = os.WriteFile(tgtFile, contentTgt, 0644)

	pastTime := time.Now().Add(-100 * time.Hour)
	_ = os.Chtimes(srcFile, pastTime, pastTime)

	finishedChan := make(chan bool, 1)
	engine := NewTransferEngine(nil, func(event string, data interface{}) {
		if event == "nc:finished" {
			finishedChan <- true
		}
	})

	localFs := NewLocalFileSource()
	ctx := context.Background()

	// Perform Copy with ConflictSmartSkip
	engine.StartTransfer(ctx, OpCopy, localFs, []string{srcFile}, localFs, tgtDir, ConflictSmartSkip, 2, 0)

	select {
	case <-finishedChan:
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for copy to finish")
	}

	// Original target file must remain UNCHANGED with its own content
	originalTgtContent, _ := os.ReadFile(tgtFile)
	if string(originalTgtContent) != string(contentTgt) {
		t.Errorf("Original target file was overwritten! Content: %s", string(originalTgtContent))
	}

	// Numbered target file must exist with source content
	numberedTgtFile := filepath.Join(tgtDir, "dosya (1).txt")
	numberedContent, err := os.ReadFile(numberedTgtFile)
	if err != nil || string(numberedContent) != string(contentSrc) {
		t.Errorf("Numbered target file 'dosya (1).txt' should exist with source content: %v", err)
	}
}
