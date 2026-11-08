package ncommander

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// MockSpyFileSource embeds LocalFileSource and tracks calls to List and Stat to verify NO re-scan occurs.
type MockSpyFileSource struct {
	*LocalFileSource
	listCalls atomic.Int64
	statCalls atomic.Int64
}

func (m *MockSpyFileSource) List(ctx context.Context, dirPath string) ([]FileEntry, error) {
	m.listCalls.Add(1)
	return nil, fmt.Errorf("unexpected List call on SpyFileSource")
}

func (m *MockSpyFileSource) Stat(ctx context.Context, itemPath string) (*FileEntry, error) {
	m.statCalls.Add(1)
	return nil, fmt.Errorf("unexpected Stat call on SpyFileSource")
}

// TestChallenger2_PreviewTruncation_ExactBoundaries tests directories with 0, 50, 51, and 120 items.
func TestChallenger2_PreviewTruncation_ExactBoundaries(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "queue_trunc.db")
	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		t.Fatalf("NewQueueDB failed: %v", err)
	}
	defer qdb.Close()

	mgr := NewManager(nil, nil, nil)
	mgr.transferEngine.SetQueueDB(qdb)

	testCases := []struct {
		name                   string
		itemCount              int
		expectedItemsLen       int
		expectedTotalCount     int
		expectedHasMore        bool
		expectedTruncatedCount int
		expectedTruncatedText  string
	}{
		{
			name:                   "boundary_exact_0",
			itemCount:              0,
			expectedItemsLen:       0,
			expectedTotalCount:     0,
			expectedHasMore:        false,
			expectedTruncatedCount: 0,
			expectedTruncatedText:  "",
		},
		{
			name:                   "boundary_exact_50",
			itemCount:              50,
			expectedItemsLen:       50,
			expectedTotalCount:     50,
			expectedHasMore:        false,
			expectedTruncatedCount: 0,
			expectedTruncatedText:  "",
		},
		{
			name:                   "boundary_exact_51",
			itemCount:              51,
			expectedItemsLen:       50,
			expectedTotalCount:     51,
			expectedHasMore:        true,
			expectedTruncatedCount: 1,
			expectedTruncatedText:  "... ve 1 dosya daha (aktarımda taranacak)",
		},
		{
			name:                   "stress_120_items",
			itemCount:              120,
			expectedItemsLen:       50,
			expectedTotalCount:     120,
			expectedHasMore:        true,
			expectedTruncatedCount: 70,
			expectedTruncatedText:  "... ve 70 dosya daha (aktarımda taranacak)",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			folder := filepath.Join(tempDir, tc.name)
			if err := os.MkdirAll(folder, 0755); err != nil {
				t.Fatalf("MkdirAll failed: %v", err)
			}
			for i := 1; i <= tc.itemCount; i++ {
				f := filepath.Join(folder, fmt.Sprintf("item_%04d.dat", i))
				if err := os.WriteFile(f, []byte("x"), 0644); err != nil {
					t.Fatalf("WriteFile failed: %v", err)
				}
			}

			jobID := fmt.Sprintf("job_%s", tc.name)
			itemsJSON := fmt.Sprintf(`[{"path": %q, "name": %q, "is_dir": true}]`, folder, tc.name)
			rec := TransferJobRecord{
				ID:             jobID,
				OpType:         "copy",
				SrcKind:        "local",
				TgtKind:        "local",
				ItemsJSON:      itemsJSON,
				TargetDir:      filepath.Join(tempDir, "dest"),
				ConflictPolicy: "smart_skip",
				Status:         "PENDING",
				Priority:       0,
			}
			if err := qdb.EnqueueJob(rec); err != nil {
				t.Fatalf("EnqueueJob failed: %v", err)
			}

			res, err := mgr.GetJobPreview(jobID)
			if err != nil {
				t.Fatalf("GetJobPreview failed: %v", err)
			}

			if len(res.Items) != tc.expectedItemsLen {
				t.Errorf("[%s] expected items length %d, got %d", tc.name, tc.expectedItemsLen, len(res.Items))
			}
			if res.TotalCount != tc.expectedTotalCount {
				t.Errorf("[%s] expected TotalCount %d, got %d", tc.name, tc.expectedTotalCount, res.TotalCount)
			}
			if res.HasMore != tc.expectedHasMore {
				t.Errorf("[%s] expected HasMore %v, got %v", tc.name, tc.expectedHasMore, res.HasMore)
			}
			if res.TruncatedCount != tc.expectedTruncatedCount {
				t.Errorf("[%s] expected TruncatedCount %d, got %d", tc.name, tc.expectedTruncatedCount, res.TruncatedCount)
			}
			if res.TruncatedText != tc.expectedTruncatedText {
				t.Errorf("[%s] expected TruncatedText %q, got %q", tc.name, tc.expectedTruncatedText, res.TruncatedText)
			}
		})
	}
}

// TestChallenger2_MultiFolderTruncation tests multiple directories totaling > 50 items.
func TestChallenger2_MultiFolderTruncation(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "queue_multifolder.db")
	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		t.Fatalf("NewQueueDB failed: %v", err)
	}
	defer qdb.Close()

	mgr := NewManager(nil, nil, nil)
	mgr.transferEngine.SetQueueDB(qdb)

	dir1 := filepath.Join(tempDir, "dir1")
	dir2 := filepath.Join(tempDir, "dir2")
	_ = os.MkdirAll(dir1, 0755)
	_ = os.MkdirAll(dir2, 0755)

	for i := 1; i <= 30; i++ {
		_ = os.WriteFile(filepath.Join(dir1, fmt.Sprintf("d1_%02d.txt", i)), []byte("1"), 0644)
	}
	for i := 1; i <= 35; i++ {
		_ = os.WriteFile(filepath.Join(dir2, fmt.Sprintf("d2_%02d.txt", i)), []byte("2"), 0644)
	}

	jobID := "job_multi_folder"
	itemsJSON := fmt.Sprintf(`[
		{"path": %q, "name": "dir1", "is_dir": true},
		{"path": %q, "name": "dir2", "is_dir": true}
	]`, dir1, dir2)

	rec := TransferJobRecord{
		ID:             jobID,
		OpType:         "copy",
		SrcKind:        "local",
		TgtKind:        "local",
		ItemsJSON:      itemsJSON,
		TargetDir:      filepath.Join(tempDir, "dest"),
		ConflictPolicy: "smart_skip",
		Status:         "PENDING",
		Priority:       0,
	}
	_ = qdb.EnqueueJob(rec)

	res, err := mgr.GetJobPreview(jobID)
	if err != nil {
		t.Fatalf("GetJobPreview failed: %v", err)
	}

	// 30 + 35 = 65 total items
	if res.TotalCount != 65 {
		t.Errorf("expected TotalCount 65, got %d", res.TotalCount)
	}
	if len(res.Items) != 50 {
		t.Errorf("expected 50 preview items, got %d", len(res.Items))
	}
	if !res.HasMore {
		t.Errorf("expected HasMore=true")
	}
	if res.TruncatedCount != 15 {
		t.Errorf("expected TruncatedCount=15, got %d", res.TruncatedCount)
	}
	expectedText := "... ve 15 dosya daha (aktarımda taranacak)"
	if res.TruncatedText != expectedText {
		t.Errorf("expected TruncatedText %q, got %q", expectedText, res.TruncatedText)
	}
}

// TestChallenger2_RunningJobPreview_NoRescan tests that RUNNING jobs read from in-memory stream buffer
// and NEVER invoke disk or remote re-scan (Stat / List = 0 calls).
func TestChallenger2_RunningJobPreview_NoRescan(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "queue_running.db")
	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		t.Fatalf("NewQueueDB failed: %v", err)
	}
	defer qdb.Close()

	spyFs := &MockSpyFileSource{LocalFileSource: NewLocalFileSource()}

	mgr := NewManager(nil, nil, nil)
	mgr.transferEngine.SetQueueDB(qdb)
	mgr.transferEngine.SourceResolver = func(kind string) (FileSource, error) {
		if kind == "local" {
			return spyFs, nil
		}
		return nil, fmt.Errorf("unknown source")
	}

	jobID := "job_active_running_123"

	// Record in DB as RUNNING
	rec := TransferJobRecord{
		ID:             jobID,
		OpType:         "copy",
		SrcKind:        "local",
		TgtKind:        "local",
		ItemsJSON:      `[{"path": "/remote/deep_folder", "name": "deep_folder", "is_dir": true}]`,
		TargetDir:      filepath.Join(tempDir, "dest"),
		ConflictPolicy: "smart_skip",
		Status:         "RUNNING",
		Priority:       0,
	}
	if err := qdb.EnqueueJob(rec); err != nil {
		t.Fatalf("EnqueueJob failed: %v", err)
	}

	// Set engine state as RUNNING with this job ID
	mgr.transferEngine.isRunning.Store(true)
	mgr.transferEngine.activeJobID = jobID
	mgr.transferEngine.streamPreviewJobID = jobID

	// Seed in-memory stream buffer with 60 items (> 50 to also test running truncation)
	for i := 1; i <= 60; i++ {
		mgr.transferEngine.recordStreamPreviewItem(jobID, QueuePreviewItem{
			Name:        fmt.Sprintf("streaming_file_%03d.mp4", i),
			Path:        fmt.Sprintf("/remote/deep_folder/file_%03d.mp4", i),
			IsDir:       false,
			Size:        1024 * 1024,
			SizeDisplay: "1.00 MB",
		})
	}

	// Seed active worker currentFiles
	mgr.transferEngine.currentFiles.Store(1, "active_file_now.mp4")

	// Call GetJobPreview
	res, err := mgr.GetJobPreview(jobID)
	if err != nil {
		t.Fatalf("GetJobPreview failed: %v", err)
	}

	// CRITICAL ASSERTION: Zero List and Zero Stat calls on spyFs (no remote/disk rescan!)
	if spyFs.listCalls.Load() != 0 {
		t.Errorf("CRITICAL FAILURE: spyFs.List was called %d times! Remote/disk re-scan was invoked on RUNNING job!", spyFs.listCalls.Load())
	}
	if spyFs.statCalls.Load() != 0 {
		t.Errorf("CRITICAL FAILURE: spyFs.Stat was called %d times! Remote/disk re-scan was invoked on RUNNING job!", spyFs.statCalls.Load())
	}

	// Verify items come from in-memory stream
	if res.JobID != jobID {
		t.Errorf("expected JobID %q, got %q", jobID, res.JobID)
	}
	if len(res.Items) != 50 {
		t.Errorf("expected exactly 50 preview items capped, got %d", len(res.Items))
	}
	// Active worker file (1) + stream items (60) = 61 total
	if res.TotalCount != 61 {
		t.Errorf("expected TotalCount 61, got %d", res.TotalCount)
	}
	if !res.HasMore {
		t.Errorf("expected HasMore=true for 61 items")
	}
	if res.TruncatedCount != 11 {
		t.Errorf("expected TruncatedCount 11, got %d", res.TruncatedCount)
	}
	expectedTruncText := "... ve 11 dosya daha (aktarımda taranacak)"
	if res.TruncatedText != expectedTruncText {
		t.Errorf("expected TruncatedText %q, got %q", expectedTruncText, res.TruncatedText)
	}

	// Cleanup
	mgr.transferEngine.isRunning.Store(false)
	mgr.transferEngine.activeJobID = ""
}

// TestChallenger2_ConcurrentStreamAccess verifies thread safety under intense concurrent
// recording, worker file updates, and GetJobPreview calls.
func TestChallenger2_ConcurrentStreamAccess(t *testing.T) {
	engine := NewTransferEngine(nil, nil)
	jobID := "concurrent_job_test"
	engine.activeJobID = jobID
	engine.streamPreviewJobID = jobID
	engine.isRunning.Store(true)

	stopCh := make(chan struct{})
	var wg sync.WaitGroup

	// Goroutine 1: Rapidly recording stream preview items
	wg.Add(1)
	go func() {
		defer wg.Done()
		idx := 0
		for {
			select {
			case <-stopCh:
				return
			default:
				idx++
				engine.recordStreamPreviewItem(jobID, QueuePreviewItem{
					Name:        fmt.Sprintf("concurrent_file_%d.dat", idx%80),
					Path:        fmt.Sprintf("/path/file_%d.dat", idx%80),
					IsDir:       false,
					Size:        int64(idx * 100),
					SizeDisplay: "1 KB",
				})
				time.Sleep(1 * time.Millisecond)
			}
		}
	}()

	// Goroutine 2: Rapidly storing/deleting active worker currentFiles
	wg.Add(1)
	go func() {
		defer wg.Done()
		idx := 0
		for {
			select {
			case <-stopCh:
				return
			default:
				idx++
				workerID := idx % 4
				if idx%2 == 0 {
					engine.currentFiles.Store(workerID, fmt.Sprintf("active_worker_%d.dat", workerID))
				} else {
					engine.currentFiles.Delete(workerID)
				}
				time.Sleep(1 * time.Millisecond)
			}
		}
	}()

	// Goroutines 3-6: Concurrent GetJobPreview calls
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func(readerID int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				res, err := engine.GetJobPreview(jobID)
				if err != nil {
					t.Errorf("reader %d: GetJobPreview returned error: %v", readerID, err)
					return
				}
				if res == nil {
					t.Errorf("reader %d: GetJobPreview returned nil", readerID)
					return
				}
				if len(res.Items) > 50 {
					t.Errorf("reader %d: preview items exceeded limit 50: got %d", readerID, len(res.Items))
				}
				time.Sleep(2 * time.Millisecond)
			}
		}(r)
	}

	time.Sleep(200 * time.Millisecond)
	close(stopCh)
	wg.Wait()

	engine.isRunning.Store(false)
	engine.activeJobID = ""
}
