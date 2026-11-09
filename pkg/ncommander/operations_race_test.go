package ncommander

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// TestStartTransfer_NoDeferClobbersNextJob verifies that when a transfer finishes,
// the exiting goroutine defer does NOT clobber the state (isRunning, activeJobID, streamPreviewJobID)
// of a successor job that starts immediately.
func TestStartTransfer_NoDeferClobbersNextJob(t *testing.T) {
	tempDir := t.TempDir()
	srcFile := filepath.Join(tempDir, "sample.txt")
	if err := os.WriteFile(srcFile, []byte("race test payload data"), 0644); err != nil {
		t.Fatalf("failed to create sample file: %v", err)
	}

	localFs := NewLocalFileSource()

	for iter := 0; iter < 25; iter++ {
		engine := NewTransferEngine(nil, nil)
		destDir := filepath.Join(tempDir, fmt.Sprintf("dest_%d", iter))
		_ = os.MkdirAll(destDir, 0755)

		finishedCh := make(chan string, 10)
		engine.EventEmitter = func(event string, data interface{}) {
			if event == "nc:finished" {
				if fin, ok := data.(TransferFinishEvent); ok {
					finishedCh <- fin.OpType
				} else {
					finishedCh <- "finished"
				}
			}
		}

		ctx1, cancel1 := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel1()

		// Start Job 1
		engine.StartTransfer(ctx1, OpCopy, localFs, []string{srcFile}, localFs, destDir, ConflictOverwrite, 1, 0)

		select {
		case <-finishedCh:
		case <-time.After(5 * time.Second):
			t.Fatalf("iter %d: Job 1 timed out waiting for finish", iter)
		}

		// Immediately start Job 2 to race against Job 1's defer
		ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel2()

		destDir2 := filepath.Join(tempDir, fmt.Sprintf("dest_%d_job2", iter))
		_ = os.MkdirAll(destDir2, 0755)

		engine.StartTransfer(ctx2, OpCopy, localFs, []string{srcFile}, localFs, destDir2, ConflictOverwrite, 1, 0)

		// Inspect Job 2 state immediately under lock
		engine.mu.Lock()
		activeID := engine.activeJobID
		running := engine.isRunning.Load()
		engine.mu.Unlock()

		engine.streamPreviewMu.Lock()
		previewJobID := engine.streamPreviewJobID
		engine.streamPreviewMu.Unlock()

		// If Job 1's defer clobbered Job 2, running would be false or activeID would be empty
		if !running {
			t.Fatalf("iter %d: Job 1 defer clobbered Job 2 isRunning! running=false", iter)
		}
		if activeID == "" {
			t.Fatalf("iter %d: Job 1 defer wiped Job 2 activeJobID!", iter)
		}
		if previewJobID == "" {
			t.Fatalf("iter %d: Job 1 defer wiped Job 2 streamPreviewJobID!", iter)
		}

		select {
		case <-finishedCh:
		case <-time.After(5 * time.Second):
			t.Fatalf("iter %d: Job 2 timed out waiting for finish", iter)
		}
	}
}

// TestRecordStreamPreviewItem_ConcurrentWithJobSwitch verifies that recordStreamPreviewItem
// does not have any data race with concurrent job starts, activeJobID transitions, or preview readers.
func TestRecordStreamPreviewItem_ConcurrentWithJobSwitch(t *testing.T) {
	engine := NewTransferEngine(nil, nil)

	const (
		numWriters = 6
		numSwitchers = 3
		numReaders = 3
		iterations = 100
	)

	var wg sync.WaitGroup

	// Goroutine group 1: Stream preview item recorders
	for w := 0; w < numWriters; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				jobID := fmt.Sprintf("job_%d", (workerID+i)%4)
				item := QueuePreviewItem{
					Name:        fmt.Sprintf("file_%d_%d.dat", workerID, i),
					Path:        fmt.Sprintf("/stream/w%d/file_%d.dat", workerID, i),
					IsDir:       i%5 == 0,
					Size:        int64(i * 100),
					SizeDisplay: "100 B",
				}
				engine.recordStreamPreviewItem(jobID, item)
			}
		}(w)
	}

	// Goroutine group 2: Job switchers mutating activeJobID under mu and streamPreviewJobID under streamPreviewMu
	for s := 0; s < numSwitchers; s++ {
		wg.Add(1)
		go func(switcherID int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				targetJob := fmt.Sprintf("job_%d", (switcherID+i)%4)

				engine.mu.Lock()
				engine.activeJobID = targetJob
				engine.isRunning.Store(i%2 == 0)
				engine.mu.Unlock()

				engine.streamPreviewMu.Lock()
				engine.streamPreviewJobID = targetJob
				if i%10 == 0 {
					engine.streamPreviewItems = nil
				}
				engine.streamPreviewMu.Unlock()
			}
		}(s)
	}

	// Goroutine group 3: Preview readers
	for r := 0; r < numReaders; r++ {
		wg.Add(1)
		go func(readerID int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				queryJob := fmt.Sprintf("job_%d", (readerID+i)%4)
				_, _ = engine.GetJobPreview(queryJob)
			}
		}(r)
	}

	wg.Wait()
}
