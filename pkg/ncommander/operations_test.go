package ncommander

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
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

// -----------------------------------------------------------------------------
// Test Helpers & Mock FileSources for Concurrency, Fault-Injection & Streaming
// -----------------------------------------------------------------------------

type delayedScanSource struct {
	*LocalFileSource
	onList func(p string)
}

func (s *delayedScanSource) List(ctx context.Context, p string) ([]FileEntry, error) {
	if s.onList != nil {
		s.onList(p)
	}
	entries, err := s.LocalFileSource.List(ctx, p)
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name < entries[j].Name
	})
	return entries, nil
}

type eventTargetSource struct {
	*LocalFileSource
	onUpload func(remotePath string)
}

func (t *eventTargetSource) Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(transferred int64, total int64)) error {
	err := t.LocalFileSource.Upload(ctx, source, remotePath, totalBytes, modTime, progress)
	if t.onUpload != nil {
		t.onUpload(remotePath)
	}
	return err
}

type mockLargeFileSource struct {
	totalItems        int
	workerBlockedOnce sync.Once
	workerBlocked     chan struct{}
}

func (m *mockLargeFileSource) Kind() FileSourceKind {
	return SourceFTP
}
func (m *mockLargeFileSource) List(ctx context.Context, p string) ([]FileEntry, error) {
	if p == "/virtual" {
		return []FileEntry{
			{Name: "src", FullPath: "/virtual/src", IsDir: true},
		}, nil
	}
	if p == "/virtual/src" {
		entries := make([]FileEntry, m.totalItems)
		for i := 0; i < m.totalItems; i++ {
			entries[i] = FileEntry{
				Name:     fmt.Sprintf("file_%04d.txt", i),
				FullPath: fmt.Sprintf("/virtual/src/file_%04d.txt", i),
				IsDir:    false,
				Size:     100,
			}
		}
		return entries, nil
	}
	return nil, nil
}
func (m *mockLargeFileSource) Stat(ctx context.Context, p string) (*FileEntry, error) {
	return &FileEntry{
		Name:     filepath.Base(p),
		FullPath: p,
		IsDir:    p == "/virtual/src" || p == "/virtual",
	}, nil
}
func (m *mockLargeFileSource) Download(ctx context.Context, remotePath string, target io.Writer, progress func(transferred int64, total int64)) error {
	if m.workerBlocked != nil {
		m.workerBlockedOnce.Do(func() {
			close(m.workerBlocked)
		})
	}
	<-ctx.Done()
	return ctx.Err()
}
func (m *mockLargeFileSource) Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(transferred int64, total int64)) error {
	return nil
}
func (m *mockLargeFileSource) Delete(ctx context.Context, path string) error               { return nil }
func (m *mockLargeFileSource) CreateDirectory(ctx context.Context, path string) error      { return nil }
func (m *mockLargeFileSource) RemoveEmptyDirectory(ctx context.Context, path string) error { return nil }
func (m *mockLargeFileSource) Exists(ctx context.Context, path string) (bool, error)      { return true, nil }
func (m *mockLargeFileSource) Rename(ctx context.Context, oldPath string, newName string) error {
	return nil
}
func (m *mockLargeFileSource) GetContent(ctx context.Context, path string) (string, error) {
	return "", nil
}
func (m *mockLargeFileSource) SaveContent(ctx context.Context, path string, content string) error {
	return nil
}
func (m *mockLargeFileSource) OpenDefault(ctx context.Context, path string) error { return nil }

type mockTargetFileSource struct{}

func (m *mockTargetFileSource) Kind() FileSourceKind {
	return SourceFTP
}
func (m *mockTargetFileSource) List(ctx context.Context, path string) ([]FileEntry, error) {
	return nil, nil
}
func (m *mockTargetFileSource) Download(ctx context.Context, remotePath string, target io.Writer, progress func(transferred int64, total int64)) error {
	return nil
}
func (m *mockTargetFileSource) Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(transferred int64, total int64)) error {
	<-ctx.Done()
	return ctx.Err()
}
func (m *mockTargetFileSource) Delete(ctx context.Context, path string) error               { return nil }
func (m *mockTargetFileSource) CreateDirectory(ctx context.Context, path string) error      { return nil }
func (m *mockTargetFileSource) RemoveEmptyDirectory(ctx context.Context, path string) error { return nil }
func (m *mockTargetFileSource) Exists(ctx context.Context, path string) (bool, error) {
	return false, nil
}
func (m *mockTargetFileSource) Stat(ctx context.Context, path string) (*FileEntry, error) {
	return nil, os.ErrNotExist
}
func (m *mockTargetFileSource) Rename(ctx context.Context, oldPath string, newName string) error {
	return nil
}
func (m *mockTargetFileSource) GetContent(ctx context.Context, path string) (string, error) {
	return "", nil
}
func (m *mockTargetFileSource) SaveContent(ctx context.Context, path string, content string) error {
	return nil
}
func (m *mockTargetFileSource) OpenDefault(ctx context.Context, path string) error { return nil }

type faultInjectingTargetSource struct {
	*LocalFileSource
	failSubstr string
}

func (f *faultInjectingTargetSource) Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(transferred int64, total int64)) error {
	if strings.Contains(remotePath, f.failSubstr) {
		return errors.New("simulated network upload failure")
	}
	return f.LocalFileSource.Upload(ctx, source, remotePath, totalBytes, modTime, progress)
}

type statFailTargetSource struct {
	*LocalFileSource
	failPathSubstr  string
	statErr         error
	uploadAttempted atomic.Bool
}

func (s *statFailTargetSource) Stat(ctx context.Context, p string) (*FileEntry, error) {
	if strings.Contains(p, s.failPathSubstr) {
		return nil, s.statErr
	}
	return s.LocalFileSource.Stat(ctx, p)
}

func (s *statFailTargetSource) Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(transferred int64, total int64)) error {
	if strings.Contains(remotePath, s.failPathSubstr) {
		s.uploadAttempted.Store(true)
	}
	return s.LocalFileSource.Upload(ctx, source, remotePath, totalBytes, modTime, progress)
}

type toctouMutatingTargetSource struct {
	*LocalFileSource
	onAfterUpload func()
	mutateOnce    sync.Once
}

func (t *toctouMutatingTargetSource) Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(transferred int64, total int64)) error {
	err := t.LocalFileSource.Upload(ctx, source, remotePath, totalBytes, modTime, progress)
	t.mutateOnce.Do(func() {
		if t.onAfterUpload != nil {
			t.onAfterUpload()
		}
	})
	return err
}

type noMD5TargetSource struct {
	*LocalFileSource
}

func (n *noMD5TargetSource) Kind() FileSourceKind {
	return SourceSFTP
}

// -----------------------------------------------------------------------------
// Requirement 1: TestTransferEngine_StreamingParallelExecution
// -----------------------------------------------------------------------------

func TestTransferEngine_StreamingParallelExecution(t *testing.T) {
	tempDir := t.TempDir()
	srcDir := filepath.Join(tempDir, "src")
	tgtDir := filepath.Join(tempDir, "tgt")

	sub1 := filepath.Join(srcDir, "sub1")
	sub2 := filepath.Join(srcDir, "sub2")
	if err := os.MkdirAll(sub1, 0755); err != nil {
		t.Fatalf("failed to create sub1: %v", err)
	}
	if err := os.MkdirAll(sub2, 0755); err != nil {
		t.Fatalf("failed to create sub2: %v", err)
	}
	if err := os.MkdirAll(tgtDir, 0755); err != nil {
		t.Fatalf("failed to create tgtDir: %v", err)
	}

	file1 := filepath.Join(sub1, "file1.txt")
	file2 := filepath.Join(sub2, "file2.txt")
	if err := os.WriteFile(file1, []byte("file1 content data"), 0644); err != nil {
		t.Fatalf("failed to write file1: %v", err)
	}
	if err := os.WriteFile(file2, []byte("file2 content data"), 0644); err != nil {
		t.Fatalf("failed to write file2: %v", err)
	}

	sub2ScanStarted := make(chan struct{})
	unblockSub2 := make(chan struct{})
	var sub2Once sync.Once

	srcFs := &delayedScanSource{
		LocalFileSource: NewLocalFileSource(),
		onList: func(p string) {
			if strings.HasSuffix(filepath.Clean(p), "sub2") {
				sub2Once.Do(func() {
					close(sub2ScanStarted)
				})
				<-unblockSub2
			}
		},
	}

	file1Uploaded := make(chan struct{})
	var file1Once sync.Once
	tgtFs := &eventTargetSource{
		LocalFileSource: NewLocalFileSource(),
		onUpload: func(remotePath string) {
			if strings.Contains(remotePath, "file1.txt") {
				file1Once.Do(func() {
					close(file1Uploaded)
				})
			}
		},
	}

	var mu sync.Mutex
	var maxPercentDuringScan float64
	var scanDoneAtFinish bool
	var finishedPercent float64
	finishedChan := make(chan bool, 1)

	var engine *TransferEngine
	engine = NewTransferEngine(func(level, msg string) {
		t.Logf("[%s] %s", level, msg)
	}, func(event string, data interface{}) {
		mu.Lock()
		defer mu.Unlock()
		if event == "nc:progress" {
			if p, ok := data.(TransferProgress); ok {
				if !engine.scanningDone.Load() {
					if p.Percent > maxPercentDuringScan {
						maxPercentDuringScan = p.Percent
					}
				} else {
					finishedPercent = p.Percent
				}
			}
		} else if event == "nc:finished" {
			scanDoneAtFinish = engine.scanningDone.Load()
			finishedChan <- true
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	engine.StartTransfer(ctx, OpCopy, srcFs, []string{srcDir}, tgtFs, tgtDir, ConflictOverwrite, 2, 0)

	// 1. Wait for scanner to reach sub2 and pause there
	select {
	case <-sub2ScanStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for scanner to reach sub2")
	}

	// 2. While scanner is paused at sub2, verify file1 is uploaded and completed by worker pool
	select {
	case <-file1Uploaded:
		// Worker uploaded file1.txt while producer is still blocked scanning sub2!
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for file1.txt to upload while scanner is blocked on sub2")
	}

	// Wait briefly for worker to complete executeTask for file1.txt
	workerDeadline := time.Now().Add(2 * time.Second)
	for engine.processedCount.Load() < 1 && time.Now().Before(workerDeadline) {
		time.Sleep(5 * time.Millisecond)
	}

	// 3. Force progress emission while scanning is still unfinished, to verify capping at <= 99%
	engine.emitProgressThrottled(true)

	mu.Lock()
	if engine.scanningDone.Load() {
		t.Error("engine.scanningDone should be false while scanner is blocked at sub2")
	}
	if maxPercentDuringScan <= 0.0 || maxPercentDuringScan > 99.0 {
		t.Errorf("maxPercentDuringScan was %.2f%%, expected to be > 0 and <= 99.0%% while scanningDone is false", maxPercentDuringScan)
	}
	if maxPercentDuringScan != 99.0 {
		t.Errorf("maxPercentDuringScan was %.2f%%, expected exactly 99.0%% (capped while scanningDone is false)", maxPercentDuringScan)
	}
	mu.Unlock()

	// 4. Unblock scanner so sub2 can proceed
	close(unblockSub2)

	// 5. Wait for transfer to complete
	select {
	case <-finishedChan:
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for transfer to finish after unblocking scanner")
	}

	mu.Lock()
	if !scanDoneAtFinish {
		t.Error("expected scanningDone to be true at finish")
	}
	if finishedPercent != 100.0 {
		t.Errorf("expected finishedPercent to reach exactly 100.0%%, got %.2f%%", finishedPercent)
	}
	mu.Unlock()

	tgtFile1 := filepath.Join(tgtDir, filepath.Base(srcDir), "sub1", "file1.txt")
	tgtFile2 := filepath.Join(tgtDir, filepath.Base(srcDir), "sub2", "file2.txt")
	if _, err := os.Stat(tgtFile1); err != nil {
		t.Errorf("tgtFile1 was not copied: %v", err)
	}
	if _, err := os.Stat(tgtFile2); err != nil {
		t.Errorf("tgtFile2 was not copied: %v", err)
	}
}

// -----------------------------------------------------------------------------
// Requirement 2: TestTransferEngine_StopDuringFullQueue_NoDeadlock
// -----------------------------------------------------------------------------

func TestTransferEngine_StopDuringFullQueue_NoDeadlock(t *testing.T) {
	workerStarted := make(chan struct{})

	mockSrc := &mockLargeFileSource{
		totalItems:    5000,
		workerBlocked: workerStarted,
	}
	mockTgt := &mockTargetFileSource{}

	engine := NewTransferEngine(nil, nil)
	engine.taskQueueSize = 4096
	ctx := context.Background()

	engine.StartTransfer(ctx, OpCopy, mockSrc, []string{"/virtual/src"}, mockTgt, "/virtual/tgt", ConflictOverwrite, 1, 0)

	// Wait for worker to pick up task 1 and block in Download
	select {
	case <-workerStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("Worker did not start first download")
	}

	// Wait until taskChan (cap 4096) is filled to capacity
	deadline := time.Now().Add(3 * time.Second)
	for engine.totalTasks.Load() < 4096 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	enqueued := engine.totalTasks.Load()
	if enqueued < 4096 {
		t.Fatalf("Expected at least 4096 tasks enqueued to fill bounded queue, got %d", enqueued)
	}

	// Channel is now full. Give producer a moment to block on `taskChan <- task`.
	time.Sleep(25 * time.Millisecond)

	// Call Stop() and verify producer exits immediately via ctx.Done() without deadlock.
	stopTime := time.Now()
	engine.Stop()

	stopDeadline := time.Now().Add(2 * time.Second)
	for engine.IsRunning() && time.Now().Before(stopDeadline) {
		time.Sleep(20 * time.Millisecond)
	}

	elapsed := time.Since(stopTime)
	if engine.IsRunning() {
		t.Fatalf("TransferEngine deadlocked on Stop() during full queue! Still running after %v", elapsed)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("Engine stopped too slowly: took %v (limit 2s)", elapsed)
	}

	// Verify producer stopped early without completing all 5000 tasks
	finalTasks := engine.totalTasks.Load()
	if finalTasks >= 5000 {
		t.Errorf("Expected producer to stop before enqueuing all 5000 tasks, but totalTasks reached %d", finalTasks)
	}
}

// -----------------------------------------------------------------------------
// Requirement 3: TestTransferEngine_MovePartialFailure_PreservesSourceAndTaintedDirs
// -----------------------------------------------------------------------------

func TestTransferEngine_MovePartialFailure_PreservesSourceAndTaintedDirs(t *testing.T) {
	tempDir := t.TempDir()
	srcDir := filepath.Join(tempDir, "src")
	tgtDir := filepath.Join(tempDir, "tgt")

	dirA := filepath.Join(srcDir, "dirA")
	sub1 := filepath.Join(dirA, "sub1")
	sub2 := filepath.Join(dirA, "sub2")
	dirB := filepath.Join(srcDir, "dirB")

	_ = os.MkdirAll(sub1, 0755)
	_ = os.MkdirAll(sub2, 0755)
	_ = os.MkdirAll(dirB, 0755)
	_ = os.MkdirAll(tgtDir, 0755)

	ok1Path := filepath.Join(sub1, "ok.txt")
	failPath := filepath.Join(sub2, "fail.txt")
	ok2Path := filepath.Join(dirB, "ok2.txt")

	_ = os.WriteFile(ok1Path, []byte("ok1 content"), 0644)
	_ = os.WriteFile(failPath, []byte("fail content"), 0644)
	_ = os.WriteFile(ok2Path, []byte("ok2 content"), 0644)

	faultTgt := &faultInjectingTargetSource{
		LocalFileSource: NewLocalFileSource(),
		failSubstr:      "fail.txt",
	}

	finishedChan := make(chan bool, 1)
	var finishedEvent TransferFinishEvent
	engine := NewTransferEngine(nil, func(event string, data interface{}) {
		if event == "nc:finished" {
			if fe, ok := data.(TransferFinishEvent); ok {
				finishedEvent = fe
			}
			finishedChan <- true
		}
	})

	localFs := NewLocalFileSource()
	ctx := context.Background()

	engine.StartTransfer(ctx, OpMove, localFs, []string{dirA, dirB}, faultTgt, tgtDir, ConflictOverwrite, 1, 0)

	select {
	case <-finishedChan:
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for move to complete")
	}

	// 1. Verify fail.txt source file was preserved
	if _, err := os.Stat(failPath); err != nil {
		t.Errorf("failPath should have been preserved: %v", err)
	}

	// Verify ok.txt and ok2.txt were deleted from source after successful move
	if _, err := os.Stat(ok1Path); !os.IsNotExist(err) {
		t.Errorf("ok1Path should have been deleted from source: %v", err)
	}
	if _, err := os.Stat(ok2Path); !os.IsNotExist(err) {
		t.Errorf("ok2Path should have been deleted from source: %v", err)
	}

	// 2. Verify sub2 directory was preserved (marked as tainted)
	if _, err := os.Stat(sub2); err != nil {
		t.Errorf("sub2 directory should have been preserved: %v", err)
	}

	// 3. Verify dirA ancestor directory was preserved (marked as tainted)
	if _, err := os.Stat(dirA); err != nil {
		t.Errorf("dirA ancestor directory should have been preserved: %v", err)
	}

	// 4. Verify sub1 and dirB were cleaned up (emptied and deleted via RemoveEmptyDirectory)
	if _, err := os.Stat(sub1); !os.IsNotExist(err) {
		t.Errorf("sub1 directory should have been deleted: %v", err)
	}
	if _, err := os.Stat(dirB); !os.IsNotExist(err) {
		t.Errorf("dirB directory should have been deleted: %v", err)
	}

	// 5. Verify target files
	tgtOk1 := filepath.Join(tgtDir, "dirA", "sub1", "ok.txt")
	tgtOk2 := filepath.Join(tgtDir, "dirB", "ok2.txt")
	tgtFail := filepath.Join(tgtDir, "dirA", "sub2", "fail.txt")

	if _, err := os.Stat(tgtOk1); err != nil {
		t.Errorf("tgtOk1 not found on target: %v", err)
	}
	if _, err := os.Stat(tgtOk2); err != nil {
		t.Errorf("tgtOk2 not found on target: %v", err)
	}
	if _, err := os.Stat(tgtFail); !os.IsNotExist(err) {
		t.Errorf("tgtFail should NOT exist on target: %v", err)
	}

	if len(finishedEvent.Errors) == 0 {
		t.Error("Expected error recorded for failed upload in finished event")
	}
}

// -----------------------------------------------------------------------------
// Requirement 4: TestTransferEngine_MoveConflictSkipAndNewerOnly_PreservesSource
// -----------------------------------------------------------------------------

func TestTransferEngine_MoveConflictSkipAndNewerOnly_PreservesSource(t *testing.T) {
	t.Run("ScenarioA_ConflictSkip", func(t *testing.T) {
		srcDir := t.TempDir()
		tgtDir := t.TempDir()

		sub := filepath.Join(srcDir, "sub")
		_ = os.MkdirAll(sub, 0755)
		srcFile := filepath.Join(sub, "fileA.txt")
		_ = os.WriteFile(srcFile, []byte("source content A"), 0644)

		tgtSub := filepath.Join(tgtDir, "sub")
		_ = os.MkdirAll(tgtSub, 0755)
		tgtFile := filepath.Join(tgtSub, "fileA.txt")
		_ = os.WriteFile(tgtFile, []byte("target existing content A"), 0644)

		finishedChan := make(chan bool, 1)
		engine := NewTransferEngine(nil, func(event string, data interface{}) {
			if event == "nc:finished" {
				finishedChan <- true
			}
		})

		localFs := NewLocalFileSource()
		ctx := context.Background()

		engine.StartTransfer(ctx, OpMove, localFs, []string{sub}, localFs, tgtDir, ConflictSkip, 1, 0)

		select {
		case <-finishedChan:
		case <-time.After(5 * time.Second):
			t.Fatal("Timeout waiting for move to finish")
		}

		// Source file must be preserved
		if _, err := os.Stat(srcFile); err != nil {
			t.Errorf("Source file should NOT be deleted on ConflictSkip: %v", err)
		}
		// Parent directory must be preserved
		if _, err := os.Stat(sub); err != nil {
			t.Errorf("Parent directory should NOT be deleted on ConflictSkip: %v", err)
		}
		// Target file remains untouched
		data, _ := os.ReadFile(tgtFile)
		if string(data) != "target existing content A" {
			t.Errorf("Target file content changed unexpectedly: %s", string(data))
		}
	})

	t.Run("ScenarioB_ConflictNewerOnly_TargetNewer", func(t *testing.T) {
		srcDir := t.TempDir()
		tgtDir := t.TempDir()

		sub := filepath.Join(srcDir, "sub")
		_ = os.MkdirAll(sub, 0755)
		srcFile := filepath.Join(sub, "fileB.txt")
		_ = os.WriteFile(srcFile, []byte("source older content B"), 0644)
		pastTime := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
		_ = os.Chtimes(srcFile, pastTime, pastTime)

		tgtSub := filepath.Join(tgtDir, "sub")
		_ = os.MkdirAll(tgtSub, 0755)
		tgtFile := filepath.Join(tgtSub, "fileB.txt")
		_ = os.WriteFile(tgtFile, []byte("target newer content B"), 0644)
		recentTime := time.Now().Truncate(time.Second)
		_ = os.Chtimes(tgtFile, recentTime, recentTime)

		finishedChan := make(chan bool, 1)
		engine := NewTransferEngine(nil, func(event string, data interface{}) {
			if event == "nc:finished" {
				finishedChan <- true
			}
		})

		localFs := NewLocalFileSource()
		ctx := context.Background()

		engine.StartTransfer(ctx, OpMove, localFs, []string{sub}, localFs, tgtDir, ConflictNewerOnly, 1, 0)

		select {
		case <-finishedChan:
		case <-time.After(5 * time.Second):
			t.Fatal("Timeout waiting for move to finish")
		}

		// Source file must be preserved
		if _, err := os.Stat(srcFile); err != nil {
			t.Errorf("Source file should NOT be deleted when target is newer: %v", err)
		}
		// Parent directory must be preserved
		if _, err := os.Stat(sub); err != nil {
			t.Errorf("Parent directory should NOT be deleted when target is newer: %v", err)
		}
		// Target file remains untouched
		data, _ := os.ReadFile(tgtFile)
		if string(data) != "target newer content B" {
			t.Errorf("Target file content changed unexpectedly: %s", string(data))
		}
	})

	t.Run("ScenarioC_ConflictNewerOnly_TargetOlderSizeMismatch", func(t *testing.T) {
		srcDir := t.TempDir()
		tgtDir := t.TempDir()

		sub := filepath.Join(srcDir, "sub")
		_ = os.MkdirAll(sub, 0755)
		srcFile := filepath.Join(sub, "fileC.txt")
		_ = os.WriteFile(srcFile, []byte("source newer content C - long payload 12345"), 0644)
		recentTime := time.Now().Truncate(time.Second)
		_ = os.Chtimes(srcFile, recentTime, recentTime)

		tgtSub := filepath.Join(tgtDir, "sub")
		_ = os.MkdirAll(tgtSub, 0755)
		tgtFile := filepath.Join(tgtSub, "fileC.txt")
		_ = os.WriteFile(tgtFile, []byte("old"), 0644)
		pastTime := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
		_ = os.Chtimes(tgtFile, pastTime, pastTime)

		finishedChan := make(chan bool, 1)
		engine := NewTransferEngine(nil, func(event string, data interface{}) {
			if event == "nc:finished" {
				finishedChan <- true
			}
		})

		localFs := NewLocalFileSource()
		ctx := context.Background()

		engine.StartTransfer(ctx, OpMove, localFs, []string{sub}, localFs, tgtDir, ConflictNewerOnly, 1, 0)

		select {
		case <-finishedChan:
		case <-time.After(5 * time.Second):
			t.Fatal("Timeout waiting for move to finish")
		}

		// Since source was newer, target was overwritten with new source payload
		tgtData, err := os.ReadFile(tgtFile)
		if err != nil || string(tgtData) != "source newer content C - long payload 12345" {
			t.Errorf("Target file should be overwritten with newer source content: %v, content: %s", err, string(tgtData))
		}
		// Source file should be deleted after successful move
		if _, err := os.Stat(srcFile); !os.IsNotExist(err) {
			t.Errorf("Source file should have been deleted after move: %v", err)
		}
		// Sub directory was emptied and should be deleted
		if _, err := os.Stat(sub); !os.IsNotExist(err) {
			t.Errorf("Sub directory should have been deleted after move: %v", err)
		}
	})

	t.Run("ScenarioD_ConflictSmartSkip_UnverifiedEquality_PreservesSource", func(t *testing.T) {
		srcDir := t.TempDir()
		tgtDir := t.TempDir()

		sub := filepath.Join(srcDir, "sub")
		_ = os.MkdirAll(sub, 0755)
		srcFile := filepath.Join(sub, "fileD.txt")
		// Same size (12 bytes), different timestamps, target backend does not support MD5
		_ = os.WriteFile(srcFile, []byte("exact12bytes"), 0644)
		pastTime := time.Now().Add(-10 * time.Hour).Truncate(time.Second)
		_ = os.Chtimes(srcFile, pastTime, pastTime)

		tgtSub := filepath.Join(tgtDir, "sub")
		_ = os.MkdirAll(tgtSub, 0755)
		tgtFile := filepath.Join(tgtSub, "fileD.txt")
		_ = os.WriteFile(tgtFile, []byte("other12bytes"), 0644)
		recentTime := time.Now().Truncate(time.Second)
		_ = os.Chtimes(tgtFile, recentTime, recentTime)

		finishedChan := make(chan bool, 1)
		engine := NewTransferEngine(nil, func(event string, data interface{}) {
			if event == "nc:finished" {
				finishedChan <- true
			}
		})

		localFs := NewLocalFileSource()
		noMd5Tgt := &noMD5TargetSource{LocalFileSource: NewLocalFileSource()}
		ctx := context.Background()

		engine.StartTransfer(ctx, OpMove, localFs, []string{sub}, noMd5Tgt, tgtDir, ConflictSmartSkip, 1, 0)

		select {
		case <-finishedChan:
		case <-time.After(5 * time.Second):
			t.Fatal("Timeout waiting for move to finish")
		}

		// When MD5 cannot prove content equality and timestamps differ, source file MUST NOT be deleted
		if _, err := os.Stat(srcFile); err != nil {
			t.Errorf("Source file should NOT be deleted when equality is unproven: %v", err)
		}
		// Parent directory must NOT be deleted
		if _, err := os.Stat(sub); err != nil {
			t.Errorf("Parent directory should NOT be deleted when equality is unproven: %v", err)
		}
		// Target file remains untouched
		data, _ := os.ReadFile(tgtFile)
		if string(data) != "other12bytes" {
			t.Errorf("Target file content changed unexpectedly: %s", string(data))
		}
	})
}

// -----------------------------------------------------------------------------
// Requirement 5: TestTransferEngine_FailClosedOnStatError
// -----------------------------------------------------------------------------

func TestTransferEngine_FailClosedOnStatError(t *testing.T) {
	srcDir := t.TempDir()
	tgtDir := t.TempDir()

	sub := filepath.Join(srcDir, "sub")
	_ = os.MkdirAll(sub, 0755)
	criticalFile := filepath.Join(sub, "critical.txt")
	_ = os.WriteFile(criticalFile, []byte("vital data payload"), 0644)

	mockTgt := &statFailTargetSource{
		LocalFileSource: NewLocalFileSource(),
		failPathSubstr:  "critical.txt",
		statErr:         errors.New("transient network timeout"),
	}

	finishedChan := make(chan bool, 1)
	var finishedEvent TransferFinishEvent
	engine := NewTransferEngine(nil, func(event string, data interface{}) {
		if event == "nc:finished" {
			if fe, ok := data.(TransferFinishEvent); ok {
				finishedEvent = fe
			}
			finishedChan <- true
		}
	})

	localFs := NewLocalFileSource()
	ctx := context.Background()

	engine.StartTransfer(ctx, OpMove, localFs, []string{sub}, mockTgt, tgtDir, ConflictOverwrite, 1, 0)

	select {
	case <-finishedChan:
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for transfer to finish")
	}

	// 1. Fail-closed: Upload must NOT have been attempted
	if mockTgt.uploadAttempted.Load() {
		t.Error("Fail-closed violation: Upload was attempted despite Stat error!")
	}

	// 2. Source file must NOT be deleted
	if _, err := os.Stat(criticalFile); err != nil {
		t.Errorf("Critical source file must be preserved: %v", err)
	}

	// 3. Source directory must NOT be deleted
	if _, err := os.Stat(sub); err != nil {
		t.Errorf("Source directory must be preserved: %v", err)
	}

	// 4. Target file must NOT exist
	tgtFile := filepath.Join(tgtDir, "sub", "critical.txt")
	if _, err := os.Stat(tgtFile); !os.IsNotExist(err) {
		t.Errorf("Target file should not exist on Stat error: %v", err)
	}

	// 5. An error must be recorded
	if len(finishedEvent.Errors) == 0 {
		t.Error("Expected error in finished event for transient Stat error")
	}
	var foundError bool
	for _, e := range finishedEvent.Errors {
		if strings.Contains(e, "transient network timeout") || strings.Contains(e, "hedef durum kontrolü başarısız") {
			foundError = true
			break
		}
	}
	if !foundError {
		t.Errorf("Expected network timeout error in: %v", finishedEvent.Errors)
	}
}

// -----------------------------------------------------------------------------
// Requirement 6: TestTransferEngine_TOCTOU_SourceModifiedDuringMove
// -----------------------------------------------------------------------------

func TestTransferEngine_TOCTOU_SourceModifiedDuringMove(t *testing.T) {
	t.Run("SizeModified", func(t *testing.T) {
		srcDir := t.TempDir()
		tgtDir := t.TempDir()

		sub := filepath.Join(srcDir, "sub")
		_ = os.MkdirAll(sub, 0755)
		srcFile := filepath.Join(sub, "toctou_size.txt")
		_ = os.WriteFile(srcFile, []byte("initial source payload"), 0644)

		mutatingTgt := &toctouMutatingTargetSource{
			LocalFileSource: NewLocalFileSource(),
			onAfterUpload: func() {
				_ = os.WriteFile(srcFile, []byte("initial source payload - CONCURRENTLY MUTATED AFTER READ"), 0644)
			},
		}

		finishedChan := make(chan bool, 1)
		var finishedEvent TransferFinishEvent
		engine := NewTransferEngine(nil, func(event string, data interface{}) {
			if event == "nc:finished" {
				if fe, ok := data.(TransferFinishEvent); ok {
					finishedEvent = fe
				}
				finishedChan <- true
			}
		})

		localFs := NewLocalFileSource()
		ctx := context.Background()

		engine.StartTransfer(ctx, OpMove, localFs, []string{sub}, mutatingTgt, tgtDir, ConflictOverwrite, 1, 0)

		select {
		case <-finishedChan:
		case <-time.After(5 * time.Second):
			t.Fatal("Timeout waiting for move to finish")
		}

		// 1. Source file must NOT be deleted because TOCTOU detected size modification
		if _, err := os.Stat(srcFile); err != nil {
			t.Errorf("Source file should NOT have been deleted after TOCTOU violation: %v", err)
		}

		// 2. Source file must contain the modified data
		data, err := os.ReadFile(srcFile)
		if err != nil || string(data) != "initial source payload - CONCURRENTLY MUTATED AFTER READ" {
			t.Errorf("Unexpected source file content: %s", string(data))
		}

		// 3. Parent directory must NOT be deleted
		if _, err := os.Stat(sub); err != nil {
			t.Errorf("Parent directory should have been preserved as tainted: %v", err)
		}

		// 4. TOCTOU size error should be recorded
		var foundToctouError bool
		for _, e := range finishedEvent.Errors {
			if strings.Contains(e, "dosya boyutu aktarım sırasında değişti") {
				foundToctouError = true
				break
			}
		}
		if !foundToctouError {
			t.Errorf("Expected TOCTOU size modification error in finished event errors: %v", finishedEvent.Errors)
		}
	})

	t.Run("TimestampModified", func(t *testing.T) {
		srcDir := t.TempDir()
		tgtDir := t.TempDir()

		sub := filepath.Join(srcDir, "sub")
		_ = os.MkdirAll(sub, 0755)
		srcFile := filepath.Join(sub, "toctou_time.txt")
		// 20 bytes payload
		payload := []byte("payload_exact_20_byt")
		_ = os.WriteFile(srcFile, payload, 0644)
		pastTime := time.Now().Add(-1 * time.Hour).Truncate(time.Second)
		_ = os.Chtimes(srcFile, pastTime, pastTime)

		mutatingTgt := &toctouMutatingTargetSource{
			LocalFileSource: NewLocalFileSource(),
			onAfterUpload: func() {
				// Keep exact same size, but mutate timestamp into the future by 10 minutes
				newTime := time.Now().Add(10 * time.Minute).Truncate(time.Second)
				_ = os.Chtimes(srcFile, newTime, newTime)
			},
		}

		finishedChan := make(chan bool, 1)
		var finishedEvent TransferFinishEvent
		engine := NewTransferEngine(nil, func(event string, data interface{}) {
			if event == "nc:finished" {
				if fe, ok := data.(TransferFinishEvent); ok {
					finishedEvent = fe
				}
				finishedChan <- true
			}
		})

		localFs := NewLocalFileSource()
		ctx := context.Background()

		engine.StartTransfer(ctx, OpMove, localFs, []string{sub}, mutatingTgt, tgtDir, ConflictOverwrite, 1, 0)

		select {
		case <-finishedChan:
		case <-time.After(5 * time.Second):
			t.Fatal("Timeout waiting for move to finish")
		}

		// 1. Source file must NOT be deleted because TOCTOU detected timestamp change
		if _, err := os.Stat(srcFile); err != nil {
			t.Errorf("Source file should NOT have been deleted after TOCTOU timestamp change: %v", err)
		}

		// 2. Parent directory must NOT be deleted
		if _, err := os.Stat(sub); err != nil {
			t.Errorf("Parent directory should have been preserved as tainted: %v", err)
		}

		// 3. TOCTOU timestamp error should be recorded
		var foundToctouTimeError bool
		for _, e := range finishedEvent.Errors {
			if strings.Contains(e, "değiştirilme tarihi aktarım sırasında değişti") {
				foundToctouTimeError = true
				break
			}
		}
		if !foundToctouTimeError {
			t.Errorf("Expected TOCTOU timestamp modification error in finished event errors: %v", finishedEvent.Errors)
		}
	})
}

// -----------------------------------------------------------------------------
// Requirement 7: TestTransferEngine_SpecialFilesAndCycleSkip
// -----------------------------------------------------------------------------

func TestTransferEngine_SpecialFilesAndCycleSkip(t *testing.T) {
	srcDir := t.TempDir()
	tgtDir := t.TempDir()

	// 1. Normal file
	normalFile := filepath.Join(srcDir, "valid.txt")
	_ = os.WriteFile(normalFile, []byte("regular valid file"), 0644)

	// 2. Symlink to file
	symFile := filepath.Join(srcDir, "sym_file.txt")
	symFileCreated := os.Symlink(normalFile, symFile) == nil

	// 3. Cyclical directory symlink inside subDir, alongside a valid nested file
	subDir := filepath.Join(srcDir, "sub")
	_ = os.MkdirAll(subDir, 0755)
	loopSymlink := filepath.Join(subDir, "loop_to_parent")
	loopSymlinkCreated := os.Symlink(srcDir, loopSymlink) == nil

	subValidFile := filepath.Join(subDir, "sub_valid.txt")
	_ = os.WriteFile(subValidFile, []byte("nested valid file inside sub"), 0644)

	// 4. FIFO named pipe (on Unix)
	var fifoCreated bool
	fifoPath := filepath.Join(srcDir, "test.fifo")
	if runtime.GOOS != "windows" {
		if err := exec.Command("mkfifo", fifoPath).Run(); err == nil {
			fifoCreated = true
			defer os.Remove(fifoPath)
		}
	}

	finishedChan := make(chan bool, 1)
	var finishedEvent TransferFinishEvent
	engine := NewTransferEngine(nil, func(event string, data interface{}) {
		if event == "nc:finished" {
			if fe, ok := data.(TransferFinishEvent); ok {
				finishedEvent = fe
			}
			finishedChan <- true
		}
	})

	localFs := NewLocalFileSource()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	engine.StartTransfer(ctx, OpCopy, localFs, []string{srcDir}, localFs, tgtDir, ConflictOverwrite, 2, 0)

	select {
	case <-finishedChan:
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout: TransferEngine blocked on special files or infinite cycle loop!")
	}

	srcBase := filepath.Base(srcDir)

	// 1. Root normal file copied successfully
	tgtNormal := filepath.Join(tgtDir, srcBase, "valid.txt")
	normalData, err := os.ReadFile(tgtNormal)
	if err != nil || string(normalData) != "regular valid file" {
		t.Errorf("Normal file was not copied correctly: %v, content: %s", err, string(normalData))
	}

	// 2. Nested valid file inside subDir copied successfully (proving cycle skip did not abort subDir)
	tgtSubValid := filepath.Join(tgtDir, srcBase, "sub", "sub_valid.txt")
	subValidData, err := os.ReadFile(tgtSubValid)
	if err != nil || string(subValidData) != "nested valid file inside sub" {
		t.Errorf("Nested valid file inside sub was not copied correctly: %v, content: %s", err, string(subValidData))
	}

	// 3. Symlinks must NOT be copied
	if symFileCreated {
		tgtSymFile := filepath.Join(tgtDir, srcBase, "sym_file.txt")
		if _, err := os.Lstat(tgtSymFile); !os.IsNotExist(err) {
			t.Errorf("Symlink file was copied to target when it should be skipped: %s", tgtSymFile)
		}
	}

	if loopSymlinkCreated {
		tgtLoop := filepath.Join(tgtDir, srcBase, "sub", "loop_to_parent")
		if _, err := os.Lstat(tgtLoop); !os.IsNotExist(err) {
			t.Errorf("Cyclical directory symlink was copied to target: %s", tgtLoop)
		}
	}

	// 4. FIFO must NOT be copied
	if fifoCreated {
		tgtFifo := filepath.Join(tgtDir, srcBase, "test.fifo")
		if _, err := os.Lstat(tgtFifo); !os.IsNotExist(err) {
			t.Errorf("FIFO named pipe was copied to target: %s", tgtFifo)
		}
	}

	if len(finishedEvent.Errors) > 0 {
		t.Errorf("Transfer had unexpected errors: %v", finishedEvent.Errors)
	}
}

// -----------------------------------------------------------------------------
// Requirement 8: TestTransferEngine_GetStatus_ConcurrentRace
// -----------------------------------------------------------------------------

func TestTransferEngine_GetStatus_ConcurrentRace(t *testing.T) {
	srcDir := t.TempDir()
	tgtDir := t.TempDir()

	const numFiles = 30
	for i := 0; i < numFiles; i++ {
		filePath := filepath.Join(srcDir, fmt.Sprintf("file_%02d.txt", i))
		_ = os.WriteFile(filePath, []byte(fmt.Sprintf("race test payload data %d", i)), 0644)
	}

	finishedChan := make(chan bool, 1)
	engine := NewTransferEngine(nil, func(event string, data interface{}) {
		if event == "nc:finished" {
			finishedChan <- true
		}
	})

	localFs := NewLocalFileSource()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	engine.StartTransfer(ctx, OpCopy, localFs, []string{srcDir}, localFs, tgtDir, ConflictOverwrite, 4, 0)

	var stopReaders atomic.Bool
	var readerWg sync.WaitGroup
	var observedRunning atomic.Bool

	for g := 0; g < 4; g++ {
		readerWg.Add(1)
		go func(id int) {
			defer readerWg.Done()
			iter := 0
			for !stopReaders.Load() {
				iter++
				st := engine.GetStatus()
				if st.IsRunning {
					observedRunning.Store(true)
				}
				_ = st.IsPaused
				_ = st.Processed
				_ = st.Total
				_ = st.ProcessedBytes
				_ = st.TotalBytes
				_ = st.SpeedStr
				_ = st.CurrentFile
				_ = st.OpType

				// Periodically pause and resume without stalling worker loops continuously
				if id == 0 && iter%25 == 0 {
					engine.Pause()
					time.Sleep(200 * time.Microsecond)
					engine.Resume()
				}
				time.Sleep(50 * time.Microsecond)
			}
		}(g)
	}

	select {
	case <-finishedChan:
	case <-time.After(10 * time.Second):
		t.Fatal("Timeout waiting for race transfer to complete")
	}

	stopReaders.Store(true)
	readerWg.Wait()

	if !observedRunning.Load() {
		t.Error("Expected GetStatus to observe IsRunning == true during transfer")
	}

	finalStatus := engine.GetStatus()
	if finalStatus.IsRunning {
		t.Error("Expected IsRunning to be false at transfer completion")
	}
	if finalStatus.Processed != int64(numFiles) {
		t.Errorf("Expected %d processed files, got %d", numFiles, finalStatus.Processed)
	}
}

// -----------------------------------------------------------------------------
// Tests for generateUniqueName & taintedDirs reset (Bulgu 6 verification)
// -----------------------------------------------------------------------------

type mockExistsFileSource struct {
	kind        FileSourceKind
	existsFunc  func(ctx context.Context, path string) (bool, error)
	existsCalls atomic.Int64
}

func (m *mockExistsFileSource) Kind() FileSourceKind {
	if m.kind != "" {
		return m.kind
	}
	return SourceLocal
}
func (m *mockExistsFileSource) Exists(ctx context.Context, path string) (bool, error) {
	m.existsCalls.Add(1)
	if m.existsFunc != nil {
		return m.existsFunc(ctx, path)
	}
	return false, nil
}
func (m *mockExistsFileSource) List(ctx context.Context, path string) ([]FileEntry, error) {
	return nil, nil
}
func (m *mockExistsFileSource) Stat(ctx context.Context, path string) (*FileEntry, error) {
	return &FileEntry{Name: filepath.Base(path), FullPath: path}, nil
}
func (m *mockExistsFileSource) Download(ctx context.Context, remotePath string, target io.Writer, progress func(transferred int64, total int64)) error {
	return nil
}
func (m *mockExistsFileSource) Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(transferred int64, total int64)) error {
	return nil
}
func (m *mockExistsFileSource) Delete(ctx context.Context, path string) error               { return nil }
func (m *mockExistsFileSource) CreateDirectory(ctx context.Context, path string) error      { return nil }
func (m *mockExistsFileSource) RemoveEmptyDirectory(ctx context.Context, path string) error { return nil }
func (m *mockExistsFileSource) Rename(ctx context.Context, oldPath string, newName string) error {
	return nil
}
func (m *mockExistsFileSource) GetContent(ctx context.Context, path string) (string, error) {
	return "", nil
}
func (m *mockExistsFileSource) SaveContent(ctx context.Context, path string, content string) error {
	return nil
}
func (m *mockExistsFileSource) OpenDefault(ctx context.Context, path string) error { return nil }

func TestTransferEngine_GenerateUniqueName(t *testing.T) {
	engine := NewTransferEngine(nil, nil)

	t.Run("NormalCandidate1Free", func(t *testing.T) {
		mockFs := &mockExistsFileSource{
			existsFunc: func(ctx context.Context, p string) (bool, error) {
				return false, nil
			},
		}
		cand, rel := engine.generateUniqueName(context.Background(), mockFs, "/dir", "file.txt")
		if rel != nil {
			defer rel()
		}
		if cand != "file (1).txt" {
			t.Errorf("Expected 'file (1).txt', got '%s'", cand)
		}
		if calls := mockFs.existsCalls.Load(); calls != 1 {
			t.Errorf("Expected 1 call to Exists, got %d", calls)
		}
	})

	t.Run("CollisionAdvanceToCandidate2", func(t *testing.T) {
		mockFs := &mockExistsFileSource{
			existsFunc: func(ctx context.Context, p string) (bool, error) {
				if strings.Contains(p, "file (1).txt") {
					return true, nil
				}
				return false, nil
			},
		}
		cand, rel := engine.generateUniqueName(context.Background(), mockFs, "/dir", "file.txt")
		if rel != nil {
			defer rel()
		}
		if cand != "file (2).txt" {
			t.Errorf("Expected 'file (2).txt', got '%s'", cand)
		}
		if calls := mockFs.existsCalls.Load(); calls != 2 {
			t.Errorf("Expected 2 calls to Exists, got %d", calls)
		}
	})

	t.Run("ExistsErrorFallbackWithout9999Loop", func(t *testing.T) {
		mockFs := &mockExistsFileSource{
			existsFunc: func(ctx context.Context, p string) (bool, error) {
				return false, errors.New("simulated remote I/O connection timeout")
			},
		}
		start := time.Now()
		cand, rel := engine.generateUniqueName(context.Background(), mockFs, "/dir", "file.txt")
		if rel != nil {
			defer rel()
		}
		elapsed := time.Since(start)

		if !strings.HasPrefix(cand, "file_") || !strings.HasSuffix(cand, ".txt") {
			t.Errorf("Expected timestamped fallback name starting with 'file_' and ending with '.txt', got '%s'", cand)
		}
		calls := mockFs.existsCalls.Load()
		if calls > 3 {
			t.Errorf("Expected <= 3 calls to Exists on error before timestamp fallback, got %d", calls)
		}
		if elapsed > 100*time.Millisecond {
			t.Errorf("generateUniqueName took too long on Exists errors: %v", elapsed)
		}
	})

	t.Run("CancelledContextInstantFallback", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		mockFs := &mockExistsFileSource{
			existsFunc: func(ctx context.Context, p string) (bool, error) {
				return false, ctx.Err()
			},
		}
		cand, rel := engine.generateUniqueName(ctx, mockFs, "/dir", "file.txt")
		if rel != nil {
			defer rel()
		}
		if !strings.HasPrefix(cand, "file_") || !strings.HasSuffix(cand, ".txt") {
			t.Errorf("Expected timestamped fallback name starting with 'file_', got '%s'", cand)
		}
		if calls := mockFs.existsCalls.Load(); calls != 0 {
			t.Errorf("Expected 0 calls to Exists on already cancelled context, got %d", calls)
		}
	})
}

func TestTransferEngine_TaintedDirsReset(t *testing.T) {
	engine := NewTransferEngine(nil, nil)

	// Populate taintedDirs manually
	engine.taintedDirs.Store("/some/tainted/dir", true)
	engine.taintedDirs.Store("/another/tainted/dir", true)

	// Verify entries exist
	count := 0
	engine.taintedDirs.Range(func(k, v interface{}) bool {
		count++
		return true
	})
	if count != 2 {
		t.Fatalf("Expected 2 tainted entries before reset, got %d", count)
	}

	// Trigger StartTransfer (it resets taintedDirs without copying sync.Map)
	localFs := NewLocalFileSource()
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately so transfer doesn't do work

	engine.StartTransfer(ctx, OpCopy, localFs, []string{}, localFs, "/tmp", ConflictOverwrite, 1, 0)

	// Verify taintedDirs is completely empty
	countAfter := 0
	engine.taintedDirs.Range(func(k, v interface{}) bool {
		countAfter++
		return true
	})
	if countAfter != 0 {
		t.Errorf("Expected 0 tainted entries after StartTransfer reset, got %d", countAfter)
	}
}

func TestTransferEngine_HybridPercentAndQueueSize(t *testing.T) {
	var emittedProgress []TransferProgress
	var emittedScan []TransferScanEvent
	var mu sync.Mutex

	engine := NewTransferEngine(nil, func(event string, data interface{}) {
		mu.Lock()
		defer mu.Unlock()
		if event == "nc:progress" {
			if p, ok := data.(TransferProgress); ok {
				emittedProgress = append(emittedProgress, p)
			}
		} else if event == "nc:scan_progress" {
			if s, ok := data.(TransferScanEvent); ok {
				emittedScan = append(emittedScan, s)
			}
		}
	})

	if engine.taskQueueSize != 131072 {
		t.Fatalf("Expected default taskQueueSize 131072, got %d", engine.taskQueueSize)
	}

	// 1. Test hybrid percent: totTasks > 1 && totBytes > 0
	// 1000 tasks, 10 MB total (10 * 1024 * 1024 = 10485760 bytes)
	// 64 KB = 65536 bytes
	// weightedTot = 1000 * 65536 + 10485760 = 65536000 + 10485760 = 76021760
	// Say 500 tasks done, 1 MB done (1048576 bytes)
	// weightedCur = 500 * 65536 + 1048576 = 32768000 + 1048576 = 33816576
	// percent = (33816576 / 76021760) * 100 = 44.4827...%
	engine.scanningDone.Store(true)
	engine.totalTasks.Store(1000)
	engine.totalBytes.Store(10485760)
	engine.processedCount.Store(500)
	engine.processedBytes.Store(1048576)

	engine.emitProgressThrottled(true)

	mu.Lock()
	if len(emittedProgress) == 0 {
		t.Fatal("Expected at least one progress event")
	}
	p1 := emittedProgress[len(emittedProgress)-1]
	mu.Unlock()

	expectedPercent := (float64(500*65536+1048576) / float64(1000*65536+10485760)) * 100.0
	if p1.Percent < expectedPercent-0.01 || p1.Percent > expectedPercent+0.01 {
		t.Errorf("Expected percent ~%.2f, got %.2f", expectedPercent, p1.Percent)
	}

	// 2. Single large file: totTasks == 1 && totBytes > 0
	engine.totalTasks.Store(1)
	engine.totalBytes.Store(1000000)
	engine.processedCount.Store(0)
	engine.processedBytes.Store(250000)
	engine.emitProgressThrottled(true)

	mu.Lock()
	p2 := emittedProgress[len(emittedProgress)-1]
	mu.Unlock()
	if p2.Percent != 25.0 {
		t.Errorf("Expected 25%% for single file 250k/1M, got %.2f", p2.Percent)
	}

	// 3. Scanning not done capping at 99%
	engine.scanningDone.Store(false)
	engine.processedBytes.Store(1000000)
	engine.emitProgressThrottled(true)

	mu.Lock()
	p3 := emittedProgress[len(emittedProgress)-1]
	mu.Unlock()
	if p3.Percent != 99.0 {
		t.Errorf("Expected percent capped at 99%% while scanning not done, got %.2f", p3.Percent)
	}

	// 4. Zero-byte tasks (totBytes == 0 && totTasks > 0)
	engine.scanningDone.Store(true)
	engine.totalTasks.Store(10)
	engine.totalBytes.Store(0)
	engine.processedCount.Store(5)
	engine.processedBytes.Store(0)
	engine.emitProgressThrottled(true)

	mu.Lock()
	p4 := emittedProgress[len(emittedProgress)-1]
	mu.Unlock()
	if p4.Percent != 50.0 {
		t.Errorf("Expected 50%% for zero-byte tasks (5/10), got %.2f", p4.Percent)
	}

	// 5. emitScanProgressThrottled triggers both nc:scan_progress and nc:progress
	engine.emitScanProgressThrottled("/test/folder", 100, 500000)

	mu.Lock()
	if len(emittedScan) == 0 {
		t.Error("Expected scan event from emitScanProgressThrottled")
	} else {
		lastScan := emittedScan[len(emittedScan)-1]
		if lastScan.CurrentFolder != "/test/folder" || lastScan.FoundFiles != 100 {
			t.Errorf("Unexpected scan event data: %+v", lastScan)
		}
	}
	mu.Unlock()
}

type mockRemoteThrottledSource struct {
	fileMap map[string][]byte
}

func newMockRemoteThrottledSource() *mockRemoteThrottledSource {
	return &mockRemoteThrottledSource{
		fileMap: make(map[string][]byte),
	}
}

func (m *mockRemoteThrottledSource) Kind() FileSourceKind {
	return SourceGDrive
}

func (m *mockRemoteThrottledSource) List(ctx context.Context, p string) ([]FileEntry, error) {
	now := time.Now()
	var entries []FileEntry
	for path, data := range m.fileMap {
		entries = append(entries, FileEntry{
			Name:        filepath.Base(path),
			FullPath:    path,
			IsDir:       false,
			Size:        int64(len(data)),
			ModifiedUtc: &now,
		})
	}
	return entries, nil
}

func (m *mockRemoteThrottledSource) Stat(ctx context.Context, p string) (*FileEntry, error) {
	data, ok := m.fileMap[p]
	if !ok {
		return nil, os.ErrNotExist
	}
	now := time.Now()
	return &FileEntry{
		Name:        filepath.Base(p),
		FullPath:    p,
		IsDir:       false,
		Size:        int64(len(data)),
		ModifiedUtc: &now,
	}, nil
}

func (m *mockRemoteThrottledSource) Download(ctx context.Context, remotePath string, target io.Writer, progress func(transferred int64, total int64)) error {
	data, ok := m.fileMap[remotePath]
	if !ok {
		return os.ErrNotExist
	}
	total := int64(len(data))
	chunkSize := 64 * 1024
	var transferred int64

	for offset := 0; offset < len(data); {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		end := offset + chunkSize
		if end > len(data) {
			end = len(data)
		}
		chunk := data[offset:end]
		n, err := target.Write(chunk)
		if err != nil {
			return err
		}
		transferred += int64(n)
		offset += n
		if progress != nil {
			progress(transferred, total)
		}
		time.Sleep(6 * time.Millisecond) // Yield to ensure transfer is actively running during transitions
	}
	return nil
}

func (m *mockRemoteThrottledSource) Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(transferred int64, total int64)) error {
	return nil
}
func (m *mockRemoteThrottledSource) Delete(ctx context.Context, path string) error               { return nil }
func (m *mockRemoteThrottledSource) CreateDirectory(ctx context.Context, path string) error      { return nil }
func (m *mockRemoteThrottledSource) RemoveEmptyDirectory(ctx context.Context, path string) error { return nil }
func (m *mockRemoteThrottledSource) Exists(ctx context.Context, path string) (bool, error)      { return true, nil }
func (m *mockRemoteThrottledSource) Rename(ctx context.Context, oldPath string, newName string) error {
	return nil
}
func (m *mockRemoteThrottledSource) GetContent(ctx context.Context, path string) (string, error) {
	return "", nil
}
func (m *mockRemoteThrottledSource) SaveContent(ctx context.Context, path string, content string) error {
	return nil
}
func (m *mockRemoteThrottledSource) OpenDefault(ctx context.Context, path string) error { return nil }

func TestTransferEngine_LiveSpeedLimitAndDownloadThrottling(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nc_throttled_download_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	// Prepare 4 remote files of 1MB each (total 4MB)
	mockSrc := newMockRemoteThrottledSource()
	var remotePaths []string
	const fileCount = 4
	const fileSize = 1024 * 1024

	for i := 0; i < fileCount; i++ {
		p := fmt.Sprintf("/remote/file_%d.bin", i)
		content := bytes.Repeat([]byte{byte(i + 10)}, fileSize)
		mockSrc.fileMap[p] = content
		remotePaths = append(remotePaths, p)
	}

	finishedChan := make(chan bool, 1)
	engine := NewTransferEngine(func(level, msg string) {
		t.Logf("[%s] %s", level, msg)
	}, func(event string, data interface{}) {
		if event == "nc:finished" {
			finishedChan <- true
		}
	})

	localFs := NewLocalFileSource()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Start transfer with maxSpeedMBps = 0 (Unlimited)
	engine.StartTransfer(ctx, OpCopy, mockSrc, remotePaths, localFs, tempDir, ConflictOverwrite, 4, 0)

	// Concurrently invoke SetMaxSpeedMBps: 1000 -> 5000 -> 10000 -> 0 while transfer is active
	doneSpeedTransitions := make(chan struct{})
	go func() {
		defer close(doneSpeedTransitions)
		transitions := []int{1000, 5000, 10000, 0}
		for _, spd := range transitions {
			time.Sleep(15 * time.Millisecond)
			st := engine.GetStatus()
			if !st.IsRunning {
				t.Errorf("expected transfer to be actively running during SetMaxSpeedMBps(%d)", spd)
			}
			engine.SetMaxSpeedMBps(spd)
			expectedBps := int64(spd) * 1024 * 1024
			if engine.RateLimiter.GetBytesPerSec() != expectedBps {
				t.Errorf("expected rate limiter bps %d, got %d", expectedBps, engine.RateLimiter.GetBytesPerSec())
			}
		}
	}()

	// Ensure transitions complete while transfer is actively progressing
	select {
	case <-doneSpeedTransitions:
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for speed transitions to complete")
	}

	select {
	case <-finishedChan:
	case <-time.After(8 * time.Second):
		t.Fatal("Timeout waiting for throttled download transfer to complete")
	}

	// Verify all files were written completely and correctly by RateLimitedWriter to local disk
	for i := 0; i < fileCount; i++ {
		fileName := fmt.Sprintf("file_%d.bin", i)
		localPath := filepath.Join(tempDir, fileName)
		writtenData, readErr := os.ReadFile(localPath)
		if readErr != nil {
			t.Fatalf("Failed to read downloaded local file %s: %v", fileName, readErr)
		}
		expectedData := mockSrc.fileMap[fmt.Sprintf("/remote/file_%d.bin", i)]
		if len(writtenData) != len(expectedData) {
			t.Fatalf("File %s size mismatch: got %d, expected %d", fileName, len(writtenData), len(expectedData))
		}
		if !bytes.Equal(writtenData, expectedData) {
			t.Fatalf("File %s content corruption detected after rate limited download", fileName)
		}
	}
}

type gatedUploadTargetSource struct {
	*LocalFileSource
	gateSubstr  string
	enteredGate chan struct{}
	enteredOnce sync.Once
	releaseGate chan struct{}
	uploadOrder *[]string
	orderMu     *sync.Mutex
}

func (g *gatedUploadTargetSource) Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(transferred int64, total int64)) error {
	if g.gateSubstr != "" && strings.Contains(remotePath, g.gateSubstr) {
		g.enteredOnce.Do(func() {
			close(g.enteredGate)
		})
		select {
		case <-g.releaseGate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	err := g.LocalFileSource.Upload(ctx, source, remotePath, totalBytes, modTime, progress)
	if err == nil && g.uploadOrder != nil && g.orderMu != nil {
		g.orderMu.Lock()
		*g.uploadOrder = append(*g.uploadOrder, filepath.Base(remotePath))
		g.orderMu.Unlock()
	}
	return err
}

func TestTransferEngine_FIFOJobQueue(t *testing.T) {
	tempDir := t.TempDir()

	src1 := filepath.Join(tempDir, "src1")
	tgt1 := filepath.Join(tempDir, "tgt1")
	src2 := filepath.Join(tempDir, "src2")
	tgt2 := filepath.Join(tempDir, "tgt2")
	src3 := filepath.Join(tempDir, "src3")
	tgt3 := filepath.Join(tempDir, "tgt3")

	for _, d := range []string{src1, tgt1, src2, tgt2, src3, tgt3} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatalf("Failed to create dir %s: %v", d, err)
		}
	}

	file1 := filepath.Join(src1, "job1_file.txt")
	file2 := filepath.Join(src2, "job2_file.txt")
	src3Sub := filepath.Join(src3, "job3_folder")
	_ = os.MkdirAll(src3Sub, 0755)
	file3 := filepath.Join(src3Sub, "job3_file.txt")

	_ = os.WriteFile(file1, []byte("Job 1 payload"), 0644)
	_ = os.WriteFile(file2, []byte("Job 2 payload"), 0644)
	_ = os.WriteFile(file3, []byte("Job 3 payload"), 0644)

	enteredGate := make(chan struct{})
	releaseGate := make(chan struct{})
	var uploadOrder []string
	var orderMu sync.Mutex

	localFs := NewLocalFileSource()
	gatedTgtFs := &gatedUploadTargetSource{
		LocalFileSource: localFs,
		gateSubstr:      "job1_file.txt",
		enteredGate:     enteredGate,
		releaseGate:     releaseGate,
		uploadOrder:     &uploadOrder,
		orderMu:         &orderMu,
	}

	var eventMu sync.Mutex
	var queuedEvents []int
	var startTargetDirs []string
	var jobCompletedCount int
	finishedChan := make(chan TransferFinishEvent, 1)

	engine := NewTransferEngine(func(level, msg string) {
		t.Logf("[%s] %s", level, msg)
	}, func(event string, data interface{}) {
		eventMu.Lock()
		defer eventMu.Unlock()
		switch event {
		case "nc:queued":
			if m, ok := data.(map[string]interface{}); ok {
				if q, ok := m["queued_jobs"].(int); ok {
					queuedEvents = append(queuedEvents, q)
				}
			}
		case "nc:start":
			if m, ok := data.(map[string]interface{}); ok {
				if td, ok := m["target_dir"].(string); ok {
					startTargetDirs = append(startTargetDirs, td)
				}
			}
		case "nc:job_completed":
			jobCompletedCount++
		case "nc:finished":
			if fin, ok := data.(TransferFinishEvent); ok {
				finishedChan <- fin
			}
		}
	})

	ctx := context.Background()

	// 1. Start Job 1 (Copy src1/job1_file.txt -> tgt1)
	engine.StartTransfer(ctx, OpCopy, localFs, []string{file1}, gatedTgtFs, tgt1, ConflictOverwrite, 2, 0)

	// Wait until Job 1 is actively blocked inside Upload
	select {
	case <-enteredGate:
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for Job 1 to enter upload gate")
	}

	// 2. While Job 1 is running, queue Job 2 (Copy src2/job2_file.txt -> tgt2) and Job 3 (Move src3/job3_folder -> tgt3)
	engine.StartTransfer(ctx, OpCopy, localFs, []string{file2}, gatedTgtFs, tgt2, ConflictOverwrite, 2, 0)
	engine.StartTransfer(ctx, OpMove, localFs, []string{src3Sub}, gatedTgtFs, tgt3, ConflictOverwrite, 2, 0)

	// Verify queue status while Job 1 is still running
	st := engine.GetStatus()
	if !st.IsRunning {
		t.Error("Expected engine to be running")
	}
	if st.QueuedJobs != 2 {
		t.Fatalf("Expected engine.GetStatus().QueuedJobs == 2, got %d", st.QueuedJobs)
	}
	if engine.GetQueuedJobCount() != 2 {
		t.Fatalf("Expected engine.GetQueuedJobCount() == 2, got %d", engine.GetQueuedJobCount())
	}

	eventMu.Lock()
	if len(queuedEvents) != 2 || queuedEvents[0] != 1 || queuedEvents[1] != 2 {
		t.Errorf("Expected nc:queued events [1, 2], got %v", queuedEvents)
	}
	eventMu.Unlock()

	// 3. Unblock Job 1 and wait for the entire FIFO queue to drain
	close(releaseGate)

	var finEvent TransferFinishEvent
	select {
	case finEvent = <-finishedChan:
	case <-time.After(8 * time.Second):
		t.Fatal("Timeout waiting for queued jobs to finish")
	}

	if finEvent.Stopped {
		t.Error("Expected transfer chain to complete without being stopped")
	}
	if finEvent.QueuedJobs != 0 {
		t.Errorf("Expected QueuedJobs == 0 on finish, got %d", finEvent.QueuedJobs)
	}
	if engine.GetStatus().QueuedJobs != 0 {
		t.Errorf("Expected GetStatus().QueuedJobs == 0 after drain, got %d", engine.GetStatus().QueuedJobs)
	}

	// Verify exact FIFO execution order across all 3 jobs
	orderMu.Lock()
	expectedFiles := []string{"job1_file.txt", "job2_file.txt", "job3_file.txt"}
	if len(uploadOrder) != 3 {
		t.Fatalf("Expected 3 files uploaded in sequence, got %v", uploadOrder)
	}
	for i, want := range expectedFiles {
		if uploadOrder[i] != want {
			t.Errorf("FIFO order mismatch at index %d: got %s, want %s", i, uploadOrder[i], want)
		}
	}
	orderMu.Unlock()

	eventMu.Lock()
	expectedDirs := []string{tgt1, tgt2, tgt3}
	if len(startTargetDirs) != 3 {
		t.Fatalf("Expected 3 nc:start events, got %v", startTargetDirs)
	}
	for i, wantDir := range expectedDirs {
		if startTargetDirs[i] != wantDir {
			t.Errorf("nc:start target_dir order mismatch at %d: got %s, want %s", i, startTargetDirs[i], wantDir)
		}
	}
	if jobCompletedCount != 2 {
		t.Errorf("Expected 2 nc:job_completed events for intermediate jobs, got %d", jobCompletedCount)
	}
	eventMu.Unlock()

	// Verify files on disk
	if data, err := os.ReadFile(filepath.Join(tgt1, "job1_file.txt")); err != nil || string(data) != "Job 1 payload" {
		t.Errorf("Job 1 target file missing or invalid: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(tgt2, "job2_file.txt")); err != nil || string(data) != "Job 2 payload" {
		t.Errorf("Job 2 target file missing or invalid: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(tgt3, "job3_folder", "job3_file.txt")); err != nil || string(data) != "Job 3 payload" {
		t.Errorf("Job 3 target file missing or invalid: %v", err)
	}
	// Verify src3Sub was removed by OpMove
	if _, err := os.Stat(src3Sub); !os.IsNotExist(err) {
		t.Errorf("Expected Job 3 source folder %s to be deleted after OpMove, err: %v", src3Sub, err)
	}
}

func TestTransferEngine_StopClearsQueuedJobs(t *testing.T) {
	tempDir := t.TempDir()

	src1 := filepath.Join(tempDir, "src1")
	tgt1 := filepath.Join(tempDir, "tgt1")
	src2 := filepath.Join(tempDir, "src2")
	tgt2 := filepath.Join(tempDir, "tgt2")

	for _, d := range []string{src1, tgt1, src2, tgt2} {
		_ = os.MkdirAll(d, 0755)
	}

	file1 := filepath.Join(src1, "job1_block.txt")
	file2 := filepath.Join(src2, "job2_should_not_run.txt")
	_ = os.WriteFile(file1, []byte("Job 1"), 0644)
	_ = os.WriteFile(file2, []byte("Job 2"), 0644)

	enteredGate := make(chan struct{})
	releaseGate := make(chan struct{})

	localFs := NewLocalFileSource()
	gatedTgtFs := &gatedUploadTargetSource{
		LocalFileSource: localFs,
		gateSubstr:      "job1_block.txt",
		enteredGate:     enteredGate,
		releaseGate:     releaseGate,
	}

	finishedChan := make(chan TransferFinishEvent, 1)
	engine := NewTransferEngine(nil, func(event string, data interface{}) {
		if event == "nc:finished" {
			if fin, ok := data.(TransferFinishEvent); ok {
				finishedChan <- fin
			}
		}
	})

	ctx := context.Background()

	// Start Job 1 and wait until it blocks in Upload
	engine.StartTransfer(ctx, OpCopy, localFs, []string{file1}, gatedTgtFs, tgt1, ConflictOverwrite, 1, 0)
	select {
	case <-enteredGate:
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for Job 1 to enter gate")
	}

	// Queue Job 2
	engine.StartTransfer(ctx, OpCopy, localFs, []string{file2}, gatedTgtFs, tgt2, ConflictOverwrite, 1, 0)
	if engine.GetStatus().QueuedJobs != 1 {
		t.Fatalf("Expected QueuedJobs == 1 before Stop(), got %d", engine.GetStatus().QueuedJobs)
	}

	// Stop the engine
	engine.Stop()

	if engine.GetStatus().QueuedJobs != 0 {
		t.Errorf("Expected Stop() to immediately clear QueuedJobs to 0, got %d", engine.GetStatus().QueuedJobs)
	}

	select {
	case fin := <-finishedChan:
		if !fin.Stopped {
			t.Error("Expected Stopped == true on nc:finished after Stop()")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for engine to finish after Stop()")
	}

	// Verify Job 2 never executed
	if _, err := os.Stat(filepath.Join(tgt2, "job2_should_not_run.txt")); !os.IsNotExist(err) {
		t.Errorf("Expected Job 2 file not to exist after Stop(), but found it or err: %v", err)
	}
}

// ============================================================================
// Milestone 3: Task 9 Unit Tests (NameReserver & In-Flight Unique Name Generation)
// ============================================================================

type mockReserverFileSource struct {
	mockExistsFileSource
	mu       sync.Mutex
	reserved map[string]struct{}
}

func (m *mockReserverFileSource) Kind() FileSourceKind {
	return SourceGDrive
}

func (m *mockReserverFileSource) ReserveName(dir, name string) (bool, func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.reserved == nil {
		m.reserved = make(map[string]struct{})
	}
	key := dir + "/" + name
	if _, exists := m.reserved[key]; exists {
		return false, nil
	}
	m.reserved[key] = struct{}{}
	release := func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.reserved, key)
	}
	return true, release
}

func TestGenerateUniqueName_ConcurrentWorkersGetDistinctNames(t *testing.T) {
	engine := NewTransferEngine(nil, nil)

	// Test 1: Concurrency with NameReserver source (32 workers)
	t.Run("WithNameReserverSource", func(t *testing.T) {
		reserverFs := &mockReserverFileSource{
			mockExistsFileSource: mockExistsFileSource{
				existsFunc: func(ctx context.Context, p string) (bool, error) {
					// Base file exists on filesystem, candidates (1)... do not
					return !strings.Contains(p, "("), nil
				},
			},
		}

		const numWorkers = 32
		results := make(chan string, numWorkers)
		var releasesMu sync.Mutex
		var releases []func()
		var wg sync.WaitGroup

		for i := 0; i < numWorkers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				cand, release := engine.generateUniqueName(context.Background(), reserverFs, "/SharedDir", "document.pdf")
				if release != nil {
					releasesMu.Lock()
					releases = append(releases, release)
					releasesMu.Unlock()
				}
				results <- cand
			}()
		}

		wg.Wait()
		close(results)

		// Clean up reservations after all workers have finished generating distinct names
		for _, rel := range releases {
			if rel != nil {
				rel()
			}
		}

		seen := make(map[string]bool)
		for cand := range results {
			if seen[cand] {
				t.Fatalf("duplicate candidate name generated concurrently: %s", cand)
			}
			seen[cand] = true
		}

		if len(seen) != numWorkers {
			t.Fatalf("expected %d distinct names, got %d", numWorkers, len(seen))
		}
	})

	// Test 2: Concurrency with non-NameReserver (Local) source using engine in-flight tracking (32 workers)
	t.Run("WithNonReserverLocalSource", func(t *testing.T) {
		localMock := &mockExistsFileSource{
			kind: SourceLocal,
			existsFunc: func(ctx context.Context, p string) (bool, error) {
				return !strings.Contains(p, "("), nil
			},
		}

		const numWorkers = 32
		results := make(chan string, numWorkers)
		var releasesMu sync.Mutex
		var releases []func()
		var wg sync.WaitGroup

		for i := 0; i < numWorkers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				cand, release := engine.generateUniqueName(context.Background(), localMock, "/LocalDir", "photo.jpg")
				if release != nil {
					releasesMu.Lock()
					releases = append(releases, release)
					releasesMu.Unlock()
				}
				results <- cand
			}()
		}

		wg.Wait()
		close(results)

		// Clean up reservations after all workers have finished generating distinct names
		for _, rel := range releases {
			if rel != nil {
				rel()
			}
		}

		seen := make(map[string]bool)
		for cand := range results {
			if seen[cand] {
				t.Fatalf("duplicate local candidate name generated concurrently: %s", cand)
			}
			seen[cand] = true
		}

		if len(seen) != numWorkers {
			t.Fatalf("expected %d distinct local names, got %d", numWorkers, len(seen))
		}
	})
}

func TestGenerateUniqueName_SeesPendingReservation(t *testing.T) {
	engine := NewTransferEngine(nil, nil)

	// Subtest 1: With GDriveFileSource (NameReserver)
	t.Run("GDrivePendingReservationSkipped", func(t *testing.T) {
		mockClient := &http.Client{
			Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") {
					respBody := `{"files":[],"nextPageToken":""}`
					resp := &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(respBody)),
						Request:    req,
					}
					resp.Header.Set("Content-Type", "application/json")
					return resp, nil
				}
				return nil, fmt.Errorf("unexpected request: %s", req.URL.String())
			}),
		}
		srv, err := drive.NewService(context.Background(),
			option.WithHTTPClient(mockClient),
			option.WithoutAuthentication(),
		)
		if err != nil {
			t.Fatalf("drive.NewService failed: %v", err)
		}

		gdriveSrc := NewGDriveFileSource(srv)
		gdriveSrc.initAuthoritativeFolder("/TargetDir", "f_tgt")
		gdriveSrc.SetFolderCache("/TargetDir", "f_tgt", 10*time.Minute)

		// Pre-reserve "report (1).pdf"
		reserved, cleanup := gdriveSrc.ReserveName("/TargetDir", "report (1).pdf")
		if !reserved {
			t.Fatalf("pre-reservation of report (1).pdf should succeed")
		}
		defer cleanup()

		// generateUniqueName should see that report (1).pdf is reserved and generate report (2).pdf
		cand, rel := engine.generateUniqueName(context.Background(), gdriveSrc, "/TargetDir", "report.pdf")
		defer rel()

		if cand != "report (2).pdf" {
			t.Fatalf("expected candidate to skip reserved (1) and return 'report (2).pdf', got '%s'", cand)
		}
	})

	// Subtest 2: With Engine InFlightNames for non-NameReserver source
	t.Run("LocalInFlightReservationSkipped", func(t *testing.T) {
		localFs := &mockExistsFileSource{
			kind: SourceLocal,
			existsFunc: func(ctx context.Context, p string) (bool, error) {
				return false, nil
			},
		}

		// Pre-reserve "archive (1).zip" in engine
		reserved, cleanup := engine.reserveInFlight(SourceLocal, "/Backups", "archive (1).zip")
		if !reserved {
			t.Fatalf("pre-reservation of archive (1).zip in engine should succeed")
		}
		defer cleanup()

		cand, rel := engine.generateUniqueName(context.Background(), localFs, "/Backups", "archive.zip")
		defer rel()

		if cand != "archive (2).zip" {
			t.Fatalf("expected candidate to skip in-flight reserved (1) and return 'archive (2).zip', got '%s'", cand)
		}
	})
}




