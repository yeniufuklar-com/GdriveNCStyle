package ncommander

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseQueueItemsJSON(t *testing.T) {
	// 1. Empty and invalid inputs
	emptyCases := []string{"", "   ", "\t\n", "null", "invalid", "{}"}
	for _, c := range emptyCases {
		details, paths := ParseQueueItemsJSON(c)
		if len(details) != 0 || len(paths) != 0 {
			t.Errorf("expected nil/empty for %q, got details=%v, paths=%v", c, details, paths)
		}
	}

	// 2. Empty array
	details, paths := ParseQueueItemsJSON("[]")
	if len(details) != 0 || len(paths) != 0 {
		t.Errorf("expected empty slices for '[]', got details=%v, paths=%v", details, paths)
	}

	// 3. Legacy format: []string
	legacyJSON := `["/home/user/docs/file1.txt", "/home/user/docs/folder1"]`
	details, paths = ParseQueueItemsJSON(legacyJSON)
	if len(details) != 2 || len(paths) != 2 {
		t.Fatalf("expected 2 items for legacy format, got %d details, %d paths", len(details), len(paths))
	}
	if paths[0] != "/home/user/docs/file1.txt" || details[0].Name != "file1.txt" || details[0].IsDir {
		t.Errorf("unexpected detail[0]: %+v", details[0])
	}
	if paths[1] != "/home/user/docs/folder1" || details[1].Name != "folder1" || details[1].IsDir {
		t.Errorf("unexpected detail[1]: %+v", details[1])
	}

	// 4. New format: []QueueItemDetail
	newJSON := `[
		{"path": "/var/data/archive", "name": "archive", "is_dir": true},
		{"path": "/var/data/readme.md", "name": "", "is_dir": false}
	]`
	details, paths = ParseQueueItemsJSON(newJSON)
	if len(details) != 2 || len(paths) != 2 {
		t.Fatalf("expected 2 items for new format, got %d details, %d paths", len(details), len(paths))
	}
	if !details[0].IsDir || details[0].Name != "archive" || paths[0] != "/var/data/archive" {
		t.Errorf("unexpected detail[0]: %+v", details[0])
	}
	// Name should be auto-filled from path when empty
	if details[1].IsDir || details[1].Name != "readme.md" || paths[1] != "/var/data/readme.md" {
		t.Errorf("unexpected detail[1]: %+v", details[1])
	}

	// 5. Single item object
	singleObjJSON := `{"path": "/opt/app", "name": "app", "is_dir": true}`
	details, paths = ParseQueueItemsJSON(singleObjJSON)
	if len(details) != 1 || len(paths) != 1 || !details[0].IsDir || details[0].Path != "/opt/app" {
		t.Errorf("unexpected single object result: %+v, paths: %v", details, paths)
	}

	// 6. Single item string
	singleStrJSON := `"/opt/app/single.txt"`
	details, paths = ParseQueueItemsJSON(singleStrJSON)
	if len(details) != 1 || len(paths) != 1 || details[0].IsDir || details[0].Name != "single.txt" {
		t.Errorf("unexpected single string result: %+v, paths: %v", details, paths)
	}
}

func TestStartTransfer_QueueItemDetailStamping(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "queue.db")
	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		t.Fatalf("NewQueueDB failed: %v", err)
	}
	defer qdb.Close()

	engine := NewTransferEngine(nil, nil)
	engine.SetQueueDB(qdb)

	localFs := NewLocalFileSource()

	// Create test file and test directory
	testFile := filepath.Join(tempDir, "sample.txt")
	if err := os.WriteFile(testFile, []byte("hello world"), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	testDir := filepath.Join(tempDir, "sample_dir")
	if err := os.MkdirAll(testDir, 0755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}

	destDir := filepath.Join(tempDir, "dest")
	_ = os.MkdirAll(destDir, 0755)

	// Set engine as running so newly started transfers are queued as PENDING in SQLite
	engine.isRunning.Store(true)
	engine.activeJobID = "active_dummy_job"

	// 1. Enqueue with raw paths: should determine is_dir via O(1) stat
	engine.StartTransfer(
		context.Background(),
		OpCopy,
		localFs,
		[]string{testFile, testDir},
		localFs,
		destDir,
		ConflictSmartSkip,
		2,
		0,
	)

	pending, err := qdb.GetPendingJobs()
	if err != nil {
		t.Fatalf("GetPendingJobs failed: %v", err)
	}
	if len(pending) == 0 {
		t.Fatalf("expected enqueued job in DB")
	}

	var stampedDetails []QueueItemDetail
	if err := json.Unmarshal([]byte(pending[0].ItemsJSON), &stampedDetails); err != nil {
		t.Fatalf("unmarshal ItemsJSON failed: %v", err)
	}
	if len(stampedDetails) != 2 {
		t.Fatalf("expected 2 stamped details, got %d", len(stampedDetails))
	}

	if stampedDetails[0].IsDir {
		t.Errorf("expected sample.txt is_dir=false, got true")
	}
	if stampedDetails[0].Name != "sample.txt" {
		t.Errorf("expected name 'sample.txt', got %q", stampedDetails[0].Name)
	}

	if !stampedDetails[1].IsDir {
		t.Errorf("expected sample_dir is_dir=true, got false")
	}
	if stampedDetails[1].Name != "sample_dir" {
		t.Errorf("expected name 'sample_dir', got %q", stampedDetails[1].Name)
	}

	// 2. Enqueue with pre-encoded QueueItemDetail JSON string
	preEncodedItem := `{"path": "/remote/test/fake.log", "name": "fake.log", "is_dir": false}`
	preEncodedDir := `{"path": "/remote/test/fake_folder", "name": "fake_folder", "is_dir": true}`

	engine.StartTransfer(
		context.Background(),
		OpCopy,
		localFs,
		[]string{preEncodedItem, preEncodedDir},
		localFs,
		destDir,
		ConflictSmartSkip,
		2,
		0,
	)

	pendingJobs, _ := qdb.GetPendingJobs()
	var preEncodedJob *TransferJobRecord
	for _, pj := range pendingJobs {
		if strings.Contains(pj.ItemsJSON, "fake.log") {
			j := pj
			preEncodedJob = &j
			break
		}
	}
	if preEncodedJob == nil {
		t.Fatalf("could not find preEncodedJob in pending jobs")
	}

	var preDetails []QueueItemDetail
	_ = json.Unmarshal([]byte(preEncodedJob.ItemsJSON), &preDetails)
	if len(preDetails) != 2 {
		t.Fatalf("expected 2 preDetails, got %d", len(preDetails))
	}
	if preDetails[0].IsDir || preDetails[0].Name != "fake.log" {
		t.Errorf("unexpected preDetail[0]: %+v", preDetails[0])
	}
	if !preDetails[1].IsDir || preDetails[1].Name != "fake_folder" {
		t.Errorf("unexpected preDetail[1]: %+v", preDetails[1])
	}

	engine.isRunning.Store(false)
	engine.CancelAllJobs()
}

func TestGetJobPreview_PendingJobTruncationAndEphemeral(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "queue_preview.db")
	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		t.Fatalf("NewQueueDB failed: %v", err)
	}
	defer qdb.Close()

	mgr := NewManager(nil, nil, nil)
	mgr.transferEngine.SetQueueDB(qdb)

	// Create a folder with 75 files to test > 50 truncation
	bigFolder := filepath.Join(tempDir, "big_folder")
	if err := os.MkdirAll(bigFolder, 0755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	for i := 1; i <= 75; i++ {
		filePath := filepath.Join(bigFolder, fmt.Sprintf("file_%03d.dat", i))
		_ = os.WriteFile(filePath, []byte("data"), 0644)
	}

	// Create record in SQLite queue directly as PENDING
	jobID := "job_preview_test_pending_75"
	itemsJSON := fmt.Sprintf(`[{"path": %q, "name": "big_folder", "is_dir": true}]`, bigFolder)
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

	// Verify ephemeral guarantee: count records before preview
	beforePending, _ := qdb.GetPendingJobs()

	// Call GetJobPreview
	result, err := mgr.GetJobPreview(jobID)
	if err != nil {
		t.Fatalf("GetJobPreview failed: %v", err)
	}

	if result.JobID != jobID {
		t.Errorf("expected JobID %q, got %q", jobID, result.JobID)
	}
	if len(result.Items) != 50 {
		t.Errorf("expected exactly 50 preview items, got %d", len(result.Items))
	}
	if result.TotalCount != 75 {
		t.Errorf("expected TotalCount=75, got %d", result.TotalCount)
	}
	if !result.HasMore {
		t.Errorf("expected HasMore=true, got false")
	}
	if result.TruncatedCount != 25 {
		t.Errorf("expected TruncatedCount=25, got %d", result.TruncatedCount)
	}
	expectedTruncatedText := "... ve 25 dosya daha (aktarımda taranacak)"
	if result.TruncatedText != expectedTruncatedText {
		t.Errorf("expected TruncatedText %q, got %q", expectedTruncatedText, result.TruncatedText)
	}

	// Verify item properties
	firstItem := result.Items[0]
	if firstItem.Name == "" || firstItem.Path == "" {
		t.Errorf("invalid first item in preview: %+v", firstItem)
	}

	// Verify ephemeral guarantee: database was NOT modified by preview
	afterPending, _ := qdb.GetPendingJobs()
	if len(beforePending) != len(afterPending) {
		t.Errorf("SQLite database was modified during preview! before=%d, after=%d", len(beforePending), len(afterPending))
	}
}

func TestGetJobPreview_SingleFileAndLegacyFormat(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "queue_preview_legacy.db")
	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		t.Fatalf("NewQueueDB failed: %v", err)
	}
	defer qdb.Close()

	mgr := NewManager(nil, nil, nil)
	mgr.transferEngine.SetQueueDB(qdb)

	singleFile := filepath.Join(tempDir, "single_document.pdf")
	_ = os.WriteFile(singleFile, []byte("dummy pdf content"), 0644)

	// Legacy format: raw string array
	jobID := "job_legacy_single"
	rec := TransferJobRecord{
		ID:             jobID,
		OpType:         "copy",
		SrcKind:        "local",
		TgtKind:        "local",
		ItemsJSON:      fmt.Sprintf(`[%q]`, singleFile),
		TargetDir:      tempDir,
		ConflictPolicy: "smart_skip",
		Status:         "PENDING",
		Priority:       0,
	}
	_ = qdb.EnqueueJob(rec)

	res, err := mgr.GetJobPreview(jobID)
	if err != nil {
		t.Fatalf("GetJobPreview on legacy format failed: %v", err)
	}

	if len(res.Items) != 1 {
		t.Fatalf("expected 1 preview item, got %d", len(res.Items))
	}
	if res.Items[0].Name != "single_document.pdf" {
		t.Errorf("expected Name 'single_document.pdf', got %q", res.Items[0].Name)
	}
	if res.HasMore || res.TruncatedCount != 0 {
		t.Errorf("expected HasMore=false, TruncatedCount=0, got %+v", res)
	}
}

func TestGetJobPreview_RunningJobStreamBuffer(t *testing.T) {
	engine := NewTransferEngine(nil, nil)

	jobID := "job_running_stream_test"
	engine.activeJobID = jobID
	engine.isRunning.Store(true)

	// Populate stream preview buffer
	engine.recordStreamPreviewItem(jobID, QueuePreviewItem{
		Name:        "streaming_1.txt",
		Path:        "/stream/streaming_1.txt",
		IsDir:       false,
		Size:        1024,
		SizeDisplay: "1.00 KB",
	})
	engine.recordStreamPreviewItem(jobID, QueuePreviewItem{
		Name:        "streaming_folder",
		Path:        "/stream/streaming_folder",
		IsDir:       true,
		Size:        0,
		SizeDisplay: "",
	})

	// Add worker current file
	engine.currentFiles.Store(1, "active_transfer_file.zip")

	res, err := engine.GetJobPreview(jobID)
	if err != nil {
		t.Fatalf("GetJobPreview for running job failed: %v", err)
	}

	if res.JobID != jobID {
		t.Errorf("expected JobID %q, got %q", jobID, res.JobID)
	}
	if len(res.Items) < 3 {
		t.Fatalf("expected at least 3 items (active file + 2 stream items), got %d", len(res.Items))
	}

	// Verify active file is included
	foundActive := false
	for _, it := range res.Items {
		if it.Name == "active_transfer_file.zip" {
			foundActive = true
			if it.SizeDisplay != "Aktarılıyor..." {
				t.Errorf("expected SizeDisplay 'Aktarılıyor...', got %q", it.SizeDisplay)
			}
		}
	}
	if !foundActive {
		t.Errorf("active_transfer_file.zip was not found in running preview result")
	}

	// Cleanup
	engine.isRunning.Store(false)
	engine.activeJobID = ""
}

func TestResumeUnfinishedJobs_DualFormat(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "recovery_dual.db")
	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		t.Fatalf("NewQueueDB failed: %v", err)
	}
	defer qdb.Close()

	file1 := filepath.Join(tempDir, "file1.txt")
	_ = os.WriteFile(file1, []byte("f1"), 0644)
	file2 := filepath.Join(tempDir, "file2.txt")
	_ = os.WriteFile(file2, []byte("f2"), 0644)

	// 1. Legacy job
	legacyJob := TransferJobRecord{
		ID:             "job_rec_legacy",
		OpType:         "copy",
		SrcKind:        "local",
		TgtKind:        "local",
		ItemsJSON:      fmt.Sprintf(`[%q]`, file1),
		TargetDir:      filepath.Join(tempDir, "out1"),
		ConflictPolicy: "smart_skip",
		Status:         "PENDING",
		Priority:       1,
	}
	// 2. New job
	newJob := TransferJobRecord{
		ID:             "job_rec_new",
		OpType:         "copy",
		SrcKind:        "local",
		TgtKind:        "local",
		ItemsJSON:      fmt.Sprintf(`[{"path": %q, "name": "file2.txt", "is_dir": false}]`, file2),
		TargetDir:      filepath.Join(tempDir, "out2"),
		ConflictPolicy: "overwrite",
		Status:         "RUNNING",
		Priority:       2,
	}

	_ = qdb.EnqueueJob(legacyJob)
	_ = qdb.EnqueueJob(newJob)

	mgr := NewManager(nil, nil, nil)
	mgr.transferEngine.SetQueueDB(qdb)

	ctx := context.Background()
	if err := mgr.ResumeUnfinishedJobs(ctx); err != nil {
		t.Fatalf("ResumeUnfinishedJobs failed: %v", err)
	}

	// Both jobs should have been cleaned from old DB records and re-enqueued into StartTransfer
	time.Sleep(100 * time.Millisecond)

	mgr.transferEngine.CancelAllJobs()
}
