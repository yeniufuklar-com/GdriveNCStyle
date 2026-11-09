package ncommander

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// 1. Adversarial edge cases for ParseQueueItemsJSON
func TestAdversarial_ParseQueueItemsJSON(t *testing.T) {
	testCases := []struct {
		name        string
		input       string
		expectEmpty bool
		expectedLen int
	}{
		// Malformed JSON strings
		{"truncated object", `{"path": "incomplete`, true, 0},
		{"truncated array", `[{"path": "incomplete"`, true, 0},
		{"unclosed string", `"unclosed`, true, 0},
		{"random gibberish", `!@#$%^&*()_+<>?:{}|~`, true, 0},
		{"number literal", `123456`, true, 0},
		{"float literal", `3.14159`, true, 0},
		{"boolean true", `true`, true, 0},
		{"boolean false", `false`, true, 0},
		{"null literal", `null`, true, 0},
		{"array of numbers", `[1, 2, 3]`, true, 0},
		{"array of booleans", `[true, false]`, true, 0},
		// In Go json.Unmarshal, [null, null] unmarshals into legacy []string{"", ""}
		{"array of nulls", `[null, null]`, false, 2},
		{"empty object", `{}`, true, 0},
		{"object without path", `{"name": "noname", "is_dir": true}`, true, 0},
		{"array with empty path object", `[{"path": ""}]`, true, 0},

		// Whitespace variations
		{"empty string", ``, true, 0},
		{"spaces only", `    `, true, 0},
		{"tabs and newlines", "\t\r\n  \r\n\t", true, 0},
		{"empty array with spaces", `   [   ]   `, true, 0},
		{"null with spaces", `   null   `, true, 0},

		// Mixed / partial formats
		{"mixed array object and number", `[{"path": "/valid"}, 123]`, true, 0},
		{"mixed array object and string", `[{"path": "/valid"}, "/valid2"]`, true, 0},

		// Valid new format with extra fields (forward compatibility)
		{"object with unknown extra fields", `[{"path": "/valid/path", "name": "custom", "is_dir": true, "extra": "data", "id": 99}]`, false, 1},

		// Unicode, Turkish characters, emojis
		{"unicode and turkish chars in legacy", `["/home/kullanıcı/belgeler/öçşİğü/türkçe_dosya.txt"]`, false, 1},
		{"emojis in new format", `[{"path": "/home/user/📁klasör/📄dosya.txt", "name": "📄dosya.txt", "is_dir": false}]`, false, 1},

		// Windows backslashes
		{"windows path in legacy", `["C:\\Users\\User\\Documents\\report.docx"]`, false, 1},
		{"windows path in new format", `[{"path": "D:\\Backup\\Archive.zip", "name": "Archive.zip", "is_dir": false}]`, false, 1},

		// Root / boundary paths
		{"root path unix", `["/"]`, false, 1},
		{"path with trailing slashes", `["/var/log////"]`, false, 1},
		{"single dot path", `["."]`, false, 1},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			details, paths := ParseQueueItemsJSON(tc.input)
			if tc.expectEmpty {
				if len(details) != 0 || len(paths) != 0 {
					t.Fatalf("expected empty result for %s, got details=%d, paths=%d", tc.name, len(details), len(paths))
				}
			} else {
				if len(details) != tc.expectedLen || len(paths) != tc.expectedLen {
					t.Fatalf("expected %d items for %s, got details=%d, paths=%d", tc.expectedLen, tc.name, len(details), len(paths))
				}
				for i := range details {
					if tc.name != "array of nulls" && details[i].Path == "" {
						t.Errorf("item %d has empty path in %s", i, tc.name)
					}
				}
			}
		})
	}
}

// 2. High-volume stress test for ParseQueueItemsJSON
func TestAdversarial_ParseQueueItemsJSON_MassivePayload(t *testing.T) {
	const count = 5000
	var sb strings.Builder
	sb.WriteString("[")
	for i := 0; i < count; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(fmt.Sprintf(`{"path": "/stress/test/path_%d.bin", "name": "path_%d.bin", "is_dir": false}`, i, i))
	}
	sb.WriteString("]")

	jsonPayload := sb.String()
	start := time.Now()
	details, paths := ParseQueueItemsJSON(jsonPayload)
	elapsed := time.Since(start)

	if len(details) != count || len(paths) != count {
		t.Fatalf("expected %d items, got details=%d, paths=%d", count, len(details), len(paths))
	}
	if elapsed > 500*time.Millisecond {
		t.Errorf("parsing 5000 items took too long: %v", elapsed)
	}
}

// 3. Verify O(1) top-level check in StartTransfer does NOT perform recursive directory walks
func TestAdversarial_StartTransfer_O1_NonRecursive(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "queue_o1.db")
	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		t.Fatalf("NewQueueDB failed: %v", err)
	}
	defer qdb.Close()

	engine := NewTransferEngine(nil, nil)
	engine.SetQueueDB(qdb)
	engine.isRunning.Store(true) // force queuing to DB
	engine.activeJobID = "dummy_active"

	localFs := NewLocalFileSource()

	// Create a deeply nested directory tree with 2,000 files
	topDir := filepath.Join(tempDir, "massive_top_dir")
	curr := topDir
	for level := 0; level < 20; level++ {
		curr = filepath.Join(curr, fmt.Sprintf("level_%d", level))
		if err := os.MkdirAll(curr, 0755); err != nil {
			t.Fatalf("MkdirAll failed: %v", err)
		}
		for f := 0; f < 50; f++ {
			_ = os.WriteFile(filepath.Join(curr, fmt.Sprintf("file_%d.dat", f)), []byte("test"), 0644)
		}
	}

	// Add an unreadable directory deep inside. If StartTransfer traversed recursively,
	// it would encounter permission issues or waste time scanning thousands of entries.
	unreadableDir := filepath.Join(topDir, "unreadable_subdir")
	_ = os.MkdirAll(unreadableDir, 0755)
	_ = os.WriteFile(filepath.Join(unreadableDir, "secret.txt"), []byte("secret"), 0644)
	_ = os.Chmod(unreadableDir, 0000)
	defer os.Chmod(unreadableDir, 0755) // restore for cleanup

	destDir := filepath.Join(tempDir, "dest_dir")
	_ = os.MkdirAll(destDir, 0755)

	// Measure StartTransfer execution time
	start := time.Now()
	engine.StartTransfer(
		context.Background(),
		OpCopy,
		localFs,
		[]string{topDir},
		localFs,
		destDir,
		ConflictSmartSkip,
		2,
		0,
	)
	elapsed := time.Since(start)

	// O(1) top-level stat must complete nearly instantaneously (< 50ms)
	if elapsed > 50*time.Millisecond {
		t.Fatalf("StartTransfer took %v, indicating possible recursive walk!", elapsed)
	}

	// Verify the enqueued record
	pending, err := qdb.GetPendingJobs()
	if err != nil || len(pending) == 0 {
		t.Fatalf("failed to get enqueued job: %v", err)
	}

	var details []QueueItemDetail
	if err := json.Unmarshal([]byte(pending[0].ItemsJSON), &details); err != nil {
		t.Fatalf("failed to unmarshal enqueued ItemsJSON: %v", err)
	}
	if len(details) != 1 {
		t.Fatalf("expected 1 top-level item enqueued, got %d", len(details))
	}
	if !details[0].IsDir {
		t.Errorf("expected topDir is_dir=true, got false")
	}
	if details[0].Name != "massive_top_dir" {
		t.Errorf("expected name 'massive_top_dir', got %q", details[0].Name)
	}
}

// 4. Verify GetJobPreview does NOT execute ANY SQL INSERT/UPDATE queries into SQLite database
func TestAdversarial_GetJobPreview_ZeroSQLiteWrites(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "queue_preview_nowrite.db")
	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		t.Fatalf("NewQueueDB failed: %v", err)
	}
	defer qdb.Close()

	engine := NewTransferEngine(nil, nil)
	engine.SourceResolver = func(kind string) (FileSource, error) {
		return NewLocalFileSource(), nil
	}
	engine.SetQueueDB(qdb)

	// Create test folder with 10 files
	testFolder := filepath.Join(tempDir, "preview_test_folder")
	_ = os.MkdirAll(testFolder, 0755)
	for i := 0; i < 10; i++ {
		_ = os.WriteFile(filepath.Join(testFolder, fmt.Sprintf("item_%d.txt", i)), []byte("content"), 0644)
	}

	jobID := "job_preview_readonly_test"
	itemsJSON := fmt.Sprintf(`[{"path": %q, "name": "preview_test_folder", "is_dir": true}]`, testFolder)
	rec := TransferJobRecord{
		ID:             jobID,
		OpType:         "copy",
		SrcKind:        "local",
		TgtKind:        "local",
		ItemsJSON:      itemsJSON,
		TargetDir:      tempDir,
		ConflictPolicy: "smart_skip",
		Status:         "PENDING",
		Priority:       0,
	}
	if err := qdb.EnqueueJob(rec); err != nil {
		t.Fatalf("EnqueueJob failed: %v", err)
	}

	// Helper to get total_changes from SQLite
	getTotalChanges := func() int64 {
		var changes int64
		row := qdb.db.QueryRow("SELECT total_changes();")
		if err := row.Scan(&changes); err != nil {
			t.Fatalf("failed to query total_changes: %v", err)
		}
		return changes
	}

	// Helper to calculate checksum of queue_jobs table
	getJobsChecksum := func() string {
		rows, err := qdb.db.Query("SELECT id, op_type, src_kind, tgt_kind, items_json, target_dir, conflict_policy, status, priority, created_at, updated_at FROM queue_jobs ORDER BY id")
		if err != nil {
			t.Fatalf("failed to query queue_jobs: %v", err)
		}
		defer rows.Close()

		h := sha256.New()
		for rows.Next() {
			var id, op, src, tgt, items, target, conflict, status string
			var priority int
			var createdAt, updatedAt string
			_ = rows.Scan(&id, &op, &src, &tgt, &items, &target, &conflict, &status, &priority, &createdAt, &updatedAt)
			fmt.Fprintf(h, "%s|%s|%s|%s|%s|%s|%s|%s|%d|%s|%s\n", id, op, src, tgt, items, target, conflict, status, priority, createdAt, updatedAt)
		}
		return hex.EncodeToString(h.Sum(nil))
	}

	baselineChanges := getTotalChanges()
	baselineChecksum := getJobsChecksum()

	// Call GetJobPreview 100 times concurrently across 10 goroutines
	var wg sync.WaitGroup
	errCh := make(chan error, 100)
	for g := 0; g < 10; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				res, err := engine.GetJobPreview(jobID)
				if err != nil {
					errCh <- err
					return
				}
				if len(res.Items) != 10 {
					errCh <- fmt.Errorf("expected 10 items in preview, got %d", len(res.Items))
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("GetJobPreview error during concurrent execution: %v", err)
	}

	afterChanges := getTotalChanges()
	afterChecksum := getJobsChecksum()

	// Empirical verification:
	// 1. total_changes() must NOT have increased!
	if afterChanges != baselineChanges {
		t.Fatalf("SQL WRITE DETECTED: total_changes increased from %d to %d during GetJobPreview!", baselineChanges, afterChanges)
	}

	// 2. Table checksum must be bit-for-bit identical!
	if afterChecksum != baselineChecksum {
		t.Fatalf("DATABASE MUTATION DETECTED: jobs table checksum changed from %s to %s!", baselineChecksum, afterChecksum)
	}
}

// 5. Concurrency & Race condition stress test for GetJobPreview while Engine is actively mutating state
func TestAdversarial_GetJobPreview_ConcurrentEngineMutations(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "queue_race.db")
	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		t.Fatalf("NewQueueDB failed: %v", err)
	}
	defer qdb.Close()

	engine := NewTransferEngine(nil, nil)
	engine.SetQueueDB(qdb)

	jobID := "job_race_stress"
	rec := TransferJobRecord{
		ID:             jobID,
		OpType:         "copy",
		SrcKind:        "local",
		TgtKind:        "local",
		ItemsJSON:      `[{"path": "/tmp", "name": "tmp", "is_dir": true}]`,
		TargetDir:      tempDir,
		ConflictPolicy: "smart_skip",
		Status:         "RUNNING",
		Priority:       0,
	}
	_ = qdb.EnqueueJob(rec)

	engine.activeJobID = jobID
	engine.isRunning.Store(true)

	done := make(chan struct{})
	var wg sync.WaitGroup

	// Worker 1: Rapidly records stream preview items
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-done:
				return
			default:
				engine.recordStreamPreviewItem(jobID, QueuePreviewItem{
					Name:        fmt.Sprintf("item_%d.dat", i%150),
					Path:        fmt.Sprintf("/tmp/item_%d.dat", i%150),
					IsDir:       i%2 == 0,
					Size:        int64(i * 10),
					SizeDisplay: "10 B",
				})
				time.Sleep(time.Duration(rand.Intn(200)) * time.Microsecond)
			}
		}
	}()

	// Worker 2: Rapidly updates currentFiles map
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-done:
				return
			default:
				workerIdx := i % 8
				engine.currentFiles.Store(workerIdx, fmt.Sprintf("active_file_%d.dat", i))
				time.Sleep(time.Duration(rand.Intn(200)) * time.Microsecond)
			}
		}
	}()

	// Worker 3 & 4: Continuously query GetJobPreview
	for reader := 0; reader < 2; reader++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-done:
					return
				default:
					_, _ = engine.GetJobPreview(jobID)
					time.Sleep(time.Duration(rand.Intn(300)) * time.Microsecond)
				}
			}
		}()
	}

	// Run for 500ms under heavy contention
	time.Sleep(500 * time.Millisecond)
	close(done)
	wg.Wait()

	engine.isRunning.Store(false)
	engine.activeJobID = ""
}

// 6. Test GetJobPreview edge cases: empty jobID, unknown jobID, empty items, deleted folder, timeout handling
func TestAdversarial_GetJobPreview_EdgeCases(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "queue_edge.db")
	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		t.Fatalf("NewQueueDB failed: %v", err)
	}
	defer qdb.Close()

	engine := NewTransferEngine(nil, nil)
	engine.SourceResolver = func(kind string) (FileSource, error) {
		return NewLocalFileSource(), nil
	}
	engine.SetQueueDB(qdb)

	// Case 1: Empty jobID
	_, err = engine.GetJobPreview("")
	if err == nil || !strings.Contains(err.Error(), "boş olamaz") {
		t.Errorf("expected empty jobID error, got: %v", err)
	}

	// Case 2: Unknown jobID
	_, err = engine.GetJobPreview("non_existent_job_12345")
	if err == nil || !strings.Contains(err.Error(), "iş bulunamadı") {
		t.Errorf("expected 'iş bulunamadı' error, got: %v", err)
	}

	// Case 3: Job with empty items []
	emptyJobID := "job_empty_items"
	_ = qdb.EnqueueJob(TransferJobRecord{
		ID:             emptyJobID,
		OpType:         "copy",
		SrcKind:        "local",
		TgtKind:        "local",
		ItemsJSON:      "[]",
		TargetDir:      tempDir,
		ConflictPolicy: "smart_skip",
		Status:         "PENDING",
	})
	res, err := engine.GetJobPreview(emptyJobID)
	if err != nil {
		t.Fatalf("GetJobPreview failed on empty items job: %v", err)
	}
	if res.TotalCount != 0 || len(res.Items) != 0 || res.HasMore {
		t.Errorf("expected 0 items for empty job, got %+v", res)
	}

	// Case 4: Job whose directory has permission denied (POSIX only, Windows Chmod does not restrict directory read/traversal)
	if runtime.GOOS != "windows" {
		unreadableDir := filepath.Join(tempDir, "unreadable_folder")
		_ = os.MkdirAll(unreadableDir, 0755)
		_ = os.Chmod(unreadableDir, 0000)
		defer os.Chmod(unreadableDir, 0755)

		unreadableJobID := "job_unreadable_folder"
		_ = qdb.EnqueueJob(TransferJobRecord{
			ID:             unreadableJobID,
			OpType:         "copy",
			SrcKind:        "local",
			TgtKind:        "local",
			ItemsJSON:      fmt.Sprintf(`[{"path": %q, "name": "unreadable_folder", "is_dir": true}]`, unreadableDir),
			TargetDir:      tempDir,
			ConflictPolicy: "smart_skip",
			Status:         "PENDING",
		})

		_, err = engine.GetJobPreview(unreadableJobID)
		if err == nil {
			t.Errorf("expected error when previewing unreadable folder, got nil")
		} else if !strings.Contains(err.Error(), "klasör listelenemedi") {
			t.Errorf("expected 'klasör listelenemedi' error, got: %v", err)
		}
	}
}

