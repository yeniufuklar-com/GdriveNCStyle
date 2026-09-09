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
