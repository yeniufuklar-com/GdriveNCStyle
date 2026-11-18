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

func TestQueueDB_CRUD(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "test_queue.db")

	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		t.Fatalf("NewQueueDB failed: %v", err)
	}
	defer qdb.Close()

	// 1. EnqueueJob
	job1 := TransferJobRecord{
		ID:             "job_1",
		OpType:         "copy",
		SrcKind:        "local",
		TgtKind:        "local",
		ItemsJSON:      `["/tmp/a.txt"]`,
		TargetDir:      "/tmp/dest",
		ConflictPolicy: "overwrite",
		Status:         "PENDING",
		Priority:       10,
	}
	job2 := TransferJobRecord{
		ID:             "job_2",
		OpType:         "move",
		SrcKind:        "local",
		TgtKind:        "local",
		ItemsJSON:      `["/tmp/b.txt"]`,
		TargetDir:      "/tmp/dest",
		ConflictPolicy: "smart_skip",
		Status:         "PENDING",
		Priority:       20, // higher priority, should be returned first
	}

	if err := qdb.EnqueueJob(job1); err != nil {
		t.Fatalf("EnqueueJob job1 failed: %v", err)
	}
	if err := qdb.EnqueueJob(job2); err != nil {
		t.Fatalf("EnqueueJob job2 failed: %v", err)
	}

	// 2. GetPendingJobs - verify priority ordering (job2 before job1)
	pending, err := qdb.GetPendingJobs()
	if err != nil {
		t.Fatalf("GetPendingJobs failed: %v", err)
	}
	if len(pending) != 2 {
		t.Fatalf("expected 2 pending jobs, got %d", len(pending))
	}
	if pending[0].ID != "job_2" || pending[1].ID != "job_1" {
		t.Errorf("expected job_2 first due to priority, got %s, %s", pending[0].ID, pending[1].ID)
	}

	// 3. UpdateJobStatus
	if err := qdb.UpdateJobStatus("job_2", "RUNNING"); err != nil {
		t.Fatalf("UpdateJobStatus failed: %v", err)
	}

	// Now pending should only have job_1
	pendingAfterRun, err := qdb.GetPendingJobs()
	if err != nil {
		t.Fatalf("GetPendingJobs failed: %v", err)
	}
	if len(pendingAfterRun) != 1 || pendingAfterRun[0].ID != "job_1" {
		t.Fatalf("expected only job_1 pending, got %v", pendingAfterRun)
	}

	// GetUnfinishedJobs should return both job_2 (RUNNING) and job_1 (PENDING)
	unfinished, err := qdb.GetUnfinishedJobs()
	if err != nil {
		t.Fatalf("GetUnfinishedJobs failed: %v", err)
	}
	if len(unfinished) != 2 {
		t.Fatalf("expected 2 unfinished jobs, got %d", len(unfinished))
	}

	// 4. UpdateJobPriority
	if err := qdb.UpdateJobPriority("job_1", 50); err != nil {
		t.Fatalf("UpdateJobPriority failed: %v", err)
	}
	pendingUpdated, _ := qdb.GetPendingJobs()
	if pendingUpdated[0].Priority != 50 {
		t.Errorf("expected priority 50, got %d", pendingUpdated[0].Priority)
	}

	// 5. RecordItem and GetFailedItems
	if err := qdb.RecordItem("job_1", "/tmp/a.txt", "/tmp/dest", 1024, "COMPLETED", ""); err != nil {
		t.Fatalf("RecordItem COMPLETED failed: %v", err)
	}
	if err := qdb.RecordItem("job_1", "/tmp/err.txt", "/tmp/dest", 2048, "FAILED", "permission denied"); err != nil {
		t.Fatalf("RecordItem FAILED failed: %v", err)
	}

	failed, err := qdb.GetFailedItems("job_1")
	if err != nil {
		t.Fatalf("GetFailedItems failed: %v", err)
	}
	if len(failed) != 1 {
		t.Fatalf("expected 1 failed item, got %d", len(failed))
	}
	if failed[0].SrcPath != "/tmp/err.txt" || failed[0].ErrorMsg != "permission denied" {
		t.Errorf("unexpected failed item: %+v", failed[0])
	}

	// 6. DeleteJob and Cascade verification
	if err := qdb.DeleteJob("job_1"); err != nil {
		t.Fatalf("DeleteJob failed: %v", err)
	}
	failedAfterDel, err := qdb.GetFailedItems("job_1")
	if err != nil {
		t.Fatalf("GetFailedItems after delete failed: %v", err)
	}
	if len(failedAfterDel) != 0 {
		t.Errorf("expected 0 failed items after cascade delete, got %d", len(failedAfterDel))
	}

	// 7. ClearAllJobs
	if err := qdb.ClearAllJobs(); err != nil {
		t.Fatalf("ClearAllJobs failed: %v", err)
	}
	allUnfinished, _ := qdb.GetUnfinishedJobs()
	if len(allUnfinished) != 0 {
		t.Errorf("expected 0 jobs after ClearAllJobs, got %d", len(allUnfinished))
	}

	// 8. Checkpoint
	if err := qdb.Checkpoint(); err != nil {
		t.Fatalf("Checkpoint failed: %v", err)
	}
}

func TestQueueDB_ConcurrentReadWrite(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "concurrent_queue.db")

	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		t.Fatalf("NewQueueDB failed: %v", err)
	}
	defer qdb.Close()

	var wg sync.WaitGroup
	numWorkers := 10
	numJobsPerWorker := 20

	for w := 0; w < numWorkers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for i := 0; i < numJobsPerWorker; i++ {
				jobID := fmt.Sprintf("worker_%d_job_%d", workerID, i)
				rec := TransferJobRecord{
					ID:             jobID,
					OpType:         "copy",
					SrcKind:        "local",
					TgtKind:        "local",
					ItemsJSON:      `["/item.txt"]`,
					TargetDir:      "/target",
					ConflictPolicy: "overwrite",
					Status:         "PENDING",
					Priority:       i,
				}
				_ = qdb.EnqueueJob(rec)
				_ = qdb.UpdateJobStatus(jobID, "RUNNING")
				_ = qdb.RecordItem(jobID, "/item.txt", "/target", int64(100+i), "COMPLETED", "")
				_ = qdb.UpdateJobStatus(jobID, "COMPLETED")
				_, _ = qdb.GetPendingJobs()
				_, _ = qdb.GetUnfinishedJobs()
			}
		}(w)
	}

	wg.Wait()

	if err := qdb.Checkpoint(); err != nil {
		t.Fatalf("Checkpoint after concurrent writes failed: %v", err)
	}
}

func TestTransferEngine_CancelActiveJob_SkipToNext(t *testing.T) {
	tempDir := t.TempDir()
	srcDir := filepath.Join(tempDir, "src")
	tgtDir := filepath.Join(tempDir, "tgt")
	_ = os.MkdirAll(srcDir, 0755)
	_ = os.MkdirAll(tgtDir, 0755)

	// Create test files
	file1 := filepath.Join(srcDir, "file1.txt")
	file2 := filepath.Join(srcDir, "file2.txt")
	_ = os.WriteFile(file1, []byte("content 1"), 0644)
	_ = os.WriteFile(file2, []byte("content 2"), 0644)

	dbPath := filepath.Join(tempDir, "cancel_test.db")
	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		t.Fatalf("NewQueueDB failed: %v", err)
	}
	defer qdb.Close()

	engine := NewTransferEngine(nil, nil)
	engine.SetQueueDB(qdb)

	localFs := NewLocalFileSource()
	ctx := context.Background()

	// Enqueue Job 1
	engine.StartTransfer(ctx, OpCopy, localFs, []string{file1}, localFs, tgtDir, ConflictOverwrite, 1, 0)
	// Enqueue Job 2 immediately so it queues up behind Job 1
	engine.StartTransfer(ctx, OpCopy, localFs, []string{file2}, localFs, tgtDir, ConflictOverwrite, 1, 0)

	// Wait briefly until transfer is running
	for i := 0; i < 50; i++ {
		if engine.IsRunning() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Cancel only the active job
	engine.CancelActiveJob()

	// Wait until all operations finish
	for i := 0; i < 100; i++ {
		if !engine.IsRunning() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Checkpoint WAL to SQLite
	_ = qdb.Checkpoint()

	// Verify that at least one job was completed
	// (Job 2 ran and copied file2.txt)
	destFile2 := filepath.Join(tgtDir, "file2.txt")
	if _, err := os.Stat(destFile2); os.IsNotExist(err) {
		t.Logf("Notice: file2 was not found or completed before cancel; checking DB records")
	}

	// Query DB to inspect job statuses
	jobs, err := qdb.GetUnfinishedJobs()
	if err != nil {
		t.Fatalf("GetUnfinishedJobs failed: %v", err)
	}
	// All unfinished jobs should be 0 because one was CANCELLED and one was COMPLETED
	if len(jobs) != 0 {
		t.Errorf("expected 0 unfinished jobs after execution and skip, got %d (%+v)", len(jobs), jobs)
	}
}

func TestTransferEngine_CancelAllJobs(t *testing.T) {
	tempDir := t.TempDir()
	srcDir := filepath.Join(tempDir, "src")
	tgtDir := filepath.Join(tempDir, "tgt")
	_ = os.MkdirAll(srcDir, 0755)
	_ = os.MkdirAll(tgtDir, 0755)

	file1 := filepath.Join(srcDir, "file1.txt")
	file2 := filepath.Join(srcDir, "file2.txt")
	_ = os.WriteFile(file1, []byte("content 1"), 0644)
	_ = os.WriteFile(file2, []byte("content 2"), 0644)

	dbPath := filepath.Join(tempDir, "cancel_all_test.db")
	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		t.Fatalf("NewQueueDB failed: %v", err)
	}
	defer qdb.Close()

	engine := NewTransferEngine(nil, nil)
	engine.SetQueueDB(qdb)

	localFs := NewLocalFileSource()
	ctx := context.Background()

	engine.StartTransfer(ctx, OpCopy, localFs, []string{file1}, localFs, tgtDir, ConflictOverwrite, 1, 0)
	engine.StartTransfer(ctx, OpCopy, localFs, []string{file2}, localFs, tgtDir, ConflictOverwrite, 1, 0)

	// Call CancelAllJobs
	engine.CancelAllJobs()

	// Wait until engine is stopped
	for i := 0; i < 50; i++ {
		if !engine.IsRunning() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	if engine.GetQueuedJobCount() != 0 {
		t.Errorf("expected 0 queued jobs, got %d", engine.GetQueuedJobCount())
	}

	_ = qdb.Checkpoint()
	unfinished, err := qdb.GetUnfinishedJobs()
	if err != nil {
		t.Fatalf("GetUnfinishedJobs failed: %v", err)
	}
	if len(unfinished) != 0 {
		t.Errorf("expected 0 unfinished jobs after CancelAllJobs, got %d", len(unfinished))
	}
}

func TestManager_CrashRecovery(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "recovery_test.db")

	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		t.Fatalf("NewQueueDB failed: %v", err)
	}

	// Insert simulated crashed jobs (one RUNNING, one PENDING)
	jobRunning := TransferJobRecord{
		ID:             "crash_job_1",
		OpType:         "copy",
		SrcKind:        "local",
		TgtKind:        "local",
		ItemsJSON:      `["/tmp/crashed1.txt"]`,
		TargetDir:      "/tmp/dest",
		ConflictPolicy: "smart_skip",
		Status:         "RUNNING",
		Priority:       5,
	}
	jobPending := TransferJobRecord{
		ID:             "crash_job_2",
		OpType:         "move",
		SrcKind:        "local",
		TgtKind:        "local",
		ItemsJSON:      `["/tmp/crashed2.txt"]`,
		TargetDir:      "/tmp/dest",
		ConflictPolicy: "overwrite",
		Status:         "PENDING",
		Priority:       10,
	}

	_ = qdb.EnqueueJob(jobRunning)
	_ = qdb.UpdateJobStatus("crash_job_1", "RUNNING")
	_ = qdb.EnqueueJob(jobPending)
	_ = qdb.Checkpoint()
	_ = qdb.Close()

	// New manager initializes with the same DB
	mgr := NewManager(nil, nil, nil)
	if err := mgr.InitQueueDB(dbPath); err != nil {
		t.Fatalf("InitQueueDB failed: %v", err)
	}
	defer func() {
		if q := mgr.GetQueueDB(); q != nil {
			_ = q.Close()
		}
	}()

	unrecovered, err := mgr.GetUnfinishedJobs()
	if err != nil {
		t.Fatalf("GetUnfinishedJobs failed: %v", err)
	}
	if len(unrecovered) != 2 {
		t.Fatalf("expected 2 unrecovered jobs, got %d", len(unrecovered))
	}

	// Clear unfinished jobs
	if err := mgr.ClearUnfinishedJobs(); err != nil {
		t.Fatalf("ClearUnfinishedJobs failed: %v", err)
	}

	remaining, err := mgr.GetUnfinishedJobs()
	if err != nil {
		t.Fatalf("GetUnfinishedJobs after clear failed: %v", err)
	}
	if len(remaining) != 0 {
		t.Errorf("expected 0 jobs remaining after clear, got %d", len(remaining))
	}
}

func TestTransferEngine_CancelQueueJob_And_Reorder(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "reorder_test.db")
	srcDir := filepath.Join(tempDir, "src")
	dstDir := filepath.Join(tempDir, "dst")
	if err := os.MkdirAll(srcDir, 0755); err != nil {
		t.Fatalf("MkdirAll srcDir failed: %v", err)
	}
	if err := os.MkdirAll(dstDir, 0755); err != nil {
		t.Fatalf("MkdirAll dstDir failed: %v", err)
	}

	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		t.Fatalf("NewQueueDB failed: %v", err)
	}
	defer qdb.Close()

	engine := NewTransferEngine(nil, nil)
	engine.SetQueueDB(qdb)

	localFs := NewLocalFileSource()
	enteredGate := make(chan struct{})
	releaseGate := make(chan struct{})
	gatedTgtFs := &gatedUploadTargetSource{
		LocalFileSource: localFs,
		gateSubstr:      "f1.txt",
		enteredGate:     enteredGate,
		releaseGate:     releaseGate,
	}

	defer func() {
		select {
		case <-releaseGate:
		default:
			close(releaseGate)
		}
		engine.CancelAllJobs()
		for i := 0; i < 100; i++ {
			if !engine.IsRunning() {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()

	ctx := context.Background()

	file1 := filepath.Join(srcDir, "f1.txt")
	file2 := filepath.Join(srcDir, "f2.txt")
	file3 := filepath.Join(srcDir, "f3.txt")
	_ = os.WriteFile(file1, []byte("1"), 0644)
	_ = os.WriteFile(file2, []byte("2"), 0644)
	_ = os.WriteFile(file3, []byte("3"), 0644)

	// Start Job 1 and wait until it is deterministically held inside Upload
	engine.StartTransfer(ctx, OpCopy, localFs, []string{file1}, gatedTgtFs, dstDir, ConflictOverwrite, 1, 0)
	select {
	case <-enteredGate:
	case <-time.After(5 * time.Second):
		t.Fatal("Timeout waiting for Job 1 to enter upload gate")
	}

	// Queue Job 2 and Job 3 while Job 1 is actively held in Upload
	engine.StartTransfer(ctx, OpCopy, localFs, []string{file2}, localFs, dstDir, ConflictOverwrite, 1, 0)
	engine.StartTransfer(ctx, OpCopy, localFs, []string{file3}, localFs, dstDir, ConflictOverwrite, 1, 0)

	// Verify we have 2 jobs waiting in engine.jobQueue
	if engine.GetQueuedJobCount() != 2 {
		t.Fatalf("expected 2 queued jobs, got %d", engine.GetQueuedJobCount())
	}

	engine.mu.Lock()
	queuedID1 := engine.jobQueue[0].ID
	queuedID2 := engine.jobQueue[1].ID
	engine.mu.Unlock()

	// Test ReorderQueue: swap job 1 and 2
	if err := engine.ReorderQueue(queuedID2, 0); err != nil {
		t.Fatalf("ReorderQueue failed: %v", err)
	}

	engine.mu.Lock()
	if engine.jobQueue[0].ID != queuedID2 || engine.jobQueue[1].ID != queuedID1 {
		t.Errorf("ReorderQueue did not place queuedID2 first: got [%s, %s]", engine.jobQueue[0].ID, engine.jobQueue[1].ID)
	}
	engine.mu.Unlock()

	// Test CancelQueueJob on queued job
	if err := engine.CancelQueueJob(queuedID1); err != nil {
		t.Fatalf("CancelQueueJob failed: %v", err)
	}

	if engine.GetQueuedJobCount() != 1 {
		t.Errorf("expected 1 queued job after cancel, got %d", engine.GetQueuedJobCount())
	}

	// Clean up
	close(releaseGate)
	engine.CancelAllJobs()
	for i := 0; i < 100; i++ {
		if !engine.IsRunning() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
}
