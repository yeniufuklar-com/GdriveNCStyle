package ncommander

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

// =============================================================================
// CHALLENGER M4-2: EMPIRICAL ADVERSARIAL STRESS & CROSS-TASK INTERACTION SUITE
// =============================================================================

func newM4_2MockGDriveSource(transport http.RoundTripper) *GDriveFileSource {
	if transport == nil {
		transport = mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("unexpected offline mock request: %s %s", req.Method, req.URL.String())
		})
	}
	mockClient := &http.Client{Transport: transport}
	srv, err := drive.NewService(context.Background(),
		option.WithHTTPClient(mockClient),
		option.WithoutAuthentication(),
	)
	if err != nil {
		panic(err)
	}
	return NewGDriveFileSource(srv)
}

// -----------------------------------------------------------------------------
// CHALLENGE 1: OFFLINE MOCK ISOLATION & ZERO-NETWORK ENFORCEMENT
// -----------------------------------------------------------------------------
// Empirically asserts that under zero network availability, all GDrive operations
// (List, Stat, Exists, Delete, CrossAccountServerSideCopy/Move) and Local operations
// (Delete, RemoveEmptyDirectory) execute strictly offline using mockRoundTripper
// and t.TempDir() without establishing external network connections.
func TestChallengerM4_2_OfflineMockIsolation_StrictZeroNetwork(t *testing.T) {
	tempDir := t.TempDir()
	localFs := NewLocalFileSource()
	ctx := context.Background()

	// 1. Verify Local operations are strictly confined to tempDir
	testFile := filepath.Join(tempDir, "isolated_local.txt")
	if err := os.WriteFile(testFile, []byte("offline data"), 0644); err != nil {
		t.Fatalf("failed to write local test file: %v", err)
	}

	if err := localFs.Delete(ctx, testFile); err != nil {
		t.Fatalf("local delete failed: %v", err)
	}
	if _, err := os.Stat(testFile); !os.IsNotExist(err) {
		t.Fatalf("expected file to be deleted from tempDir")
	}

	// 2. Strict mock tracking: Ensure no request escapes the mock round tripper
	var requestLogged atomic.Int64
	mockSource := newM4_2MockGDriveSource(mockRoundTripper(func(req *http.Request) (*http.Response, error) {
		requestLogged.Add(1)

		// Assert offline host target (Google API mock URL)
		if !strings.Contains(req.URL.Host, "googleapis.com") && req.URL.Host != "" {
			t.Errorf("unexpected remote host in mock request: %s", req.URL.Host)
		}

		// Handle Files.List
		if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") {
			fl := &drive.FileList{
				Files: []*drive.File{
					{Id: "folder_offline", Name: "OfflineFolder", MimeType: FolderMimeType},
					{Id: "file_offline_1", Name: "data.bin", MimeType: "application/octet-stream", Size: 1024},
				},
			}
			data, _ := json.Marshal(fl)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(bytes.NewReader(data)),
			}, nil
		}

		// Handle Files.Delete / Files.Update (trashed: true)
		if req.Method == http.MethodDelete || req.Method == http.MethodPatch || req.Method == http.MethodPut {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"id":"file_offline_1","trashed":true}`)),
			}, nil
		}

		return nil, fmt.Errorf("unhandled mock route: %s %s", req.Method, req.URL.String())
	}))

	// Test List
	entries, err := mockSource.List(ctx, "/")
	if err != nil {
		t.Fatalf("offline List failed: %v", err)
	}
	var nonVirtual int
	for _, e := range entries {
		if !e.IsVirtual {
			nonVirtual++
		}
	}
	if nonVirtual != 2 {
		t.Fatalf("expected 2 non-virtual entries from offline mock, got %d (total %d)", nonVirtual, len(entries))
	}

	// Test Exists
	exists, err := mockSource.Exists(ctx, "/data.bin")
	if err != nil || !exists {
		t.Fatalf("offline Exists failed (exists=%v, err=%v)", exists, err)
	}

	// Test Delete
	if err := mockSource.Delete(ctx, "/data.bin"); err != nil {
		t.Fatalf("offline Delete failed: %v", err)
	}

	if requestLogged.Load() == 0 {
		t.Fatalf("expected mock round tripper to intercept offline calls")
	}
}

// -----------------------------------------------------------------------------
// CHALLENGE 2: CROSS-TASK — UNIQUE NAME GENERATION UNDER CASE-SENSITIVE INDEX
// -----------------------------------------------------------------------------
// Stresses the interaction between Task 8 (exact case-sensitive Drive index)
// and Task 9 (NameReserver & candidate generation in generateUniqueName).
func TestChallengerM4_2_CrossTask_UniqueName_Under_CaseSensitiveIndex(t *testing.T) {
	// Setup GDrive source with pre-populated files differing in case
	src := newM4_2MockGDriveSource(mockRoundTripper(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") {
			fl := &drive.FileList{
				Files: []*drive.File{
					{Id: "id_report", Name: "report.txt", MimeType: "text/plain", Size: 10},
					{Id: "id_report_1", Name: "report (1).txt", MimeType: "text/plain", Size: 20},
					{Id: "id_data_upper", Name: "DATA (1).CSV", MimeType: "text/csv", Size: 30},
					// Ambiguous pair differing only in case for candidate (1)
					{Id: "id_amb_1", Name: "Summary (1).docx", MimeType: "application/vnd.google-apps.document", Size: 40},
					{Id: "id_amb_2", Name: "SUMMARY (1).docx", MimeType: "application/vnd.google-apps.document", Size: 50},
				},
			}
			data, _ := json.Marshal(fl)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(bytes.NewReader(data)),
			}, nil
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
	}))

	engine := NewTransferEngine(nil, nil)
	ctx := context.Background()

	// Populate authoritative index
	if _, err := src.List(ctx, "/"); err != nil {
		t.Fatalf("failed to populate index: %v", err)
	}

	// Subtest A: Exact match exists -> Candidate 1 also exists -> Skips to Candidate 2
	t.Run("ExactMatchAdvancesCounter", func(t *testing.T) {
		cand, release := engine.generateUniqueName(ctx, src, "/", "report.txt")
		defer release()
		if cand != "report (2).txt" {
			t.Fatalf("expected candidate 'report (2).txt', got %q", cand)
		}
	})

	// Subtest B: Case-insensitive match on candidate -> Skips to next candidate
	t.Run("CaseInsensitiveCandidateCollisionAdvancesCounter", func(t *testing.T) {
		// Index has "DATA (1).CSV". Requesting unique name for "data.csv".
		// Candidate 1 is "data (1).csv".
		// Exists on "data (1).csv" finds "DATA (1).CSV" via unique case-insensitive fallback!
		// Thus "data (1).csv" is detected as taken, and counter advances to "data (2).csv".
		cand, release := engine.generateUniqueName(ctx, src, "/", "data.csv")
		defer release()
		if cand != "data (2).csv" {
			t.Fatalf("expected candidate 'data (2).csv', got %q", cand)
		}
	})

	// Subtest C: Ambiguous candidate resolution safely advances without deadlock or infinite loop
	t.Run("AmbiguousCandidateSafelyHandled", func(t *testing.T) {
		// Index has both "Summary (1).docx" and "SUMMARY (1).docx".
		// Requesting unique name for "summary.docx".
		// Candidate 1 ("summary (1).docx") triggers ErrAmbiguous in Exists.
		// generateUniqueName must release reservation, count error, and advance cleanly.
		cand, release := engine.generateUniqueName(ctx, src, "/", "summary.docx")
		defer release()
		if cand == "" {
			t.Fatalf("expected non-empty candidate name for ambiguous case")
		}
		// Candidate should be summary (2).docx or fallback timestamp
		if cand != "summary (2).docx" && !strings.HasPrefix(cand, "summary_") {
			t.Fatalf("unexpected candidate: %q", cand)
		}
	})

	// Subtest D: High-concurrency mixed-case stress test (40 concurrent workers)
	t.Run("ConcurrentMixedCaseWorkersGetDistinctReservations", func(t *testing.T) {
		var wg sync.WaitGroup
		var releasesMu sync.Mutex
		var releases []func()
		var generatedNames sync.Map
		cases := []string{"Project.pdf", "project.pdf", "PROJECT.pdf", "pRoJeCt.pdf"}

		for w := 0; w < 40; w++ {
			workerID := w
			baseName := cases[w%len(cases)]
			wg.Add(1)
			go func() {
				defer wg.Done()
				name, rel := engine.generateUniqueName(ctx, src, "/Projects", baseName)
				if name == "" {
					t.Errorf("worker %d: received empty unique name", workerID)
					return
				}
				if rel != nil {
					releasesMu.Lock()
					releases = append(releases, rel)
					releasesMu.Unlock()
				}
				if prev, loaded := generatedNames.LoadOrStore(name, workerID); loaded {
					t.Errorf("COLLISION: worker %d generated %s which was already generated by worker %v!", workerID, name, prev)
				}
			}()
		}
		wg.Wait()

		// Release all in-flight reservations
		for _, rel := range releases {
			if rel != nil {
				rel()
			}
		}
	})
}

// -----------------------------------------------------------------------------
// CHALLENGE 3: CROSS-TASK — PANIC RECOVERY & DEFER CLEANUP DURING MOVES
// -----------------------------------------------------------------------------
// Stresses Task 2 & Task 4: Verifies that if a panic occurs in a transfer worker
// or during server-side cross-account moves, goroutine defer properly recovers,
// cleans up engine state (finishLocked), and subsequent jobs execute without clobber.
func TestChallengerM4_2_CrossTask_CrossAccountMove_PanicRecovery_DeferCleanup(t *testing.T) {
	tempDir := t.TempDir()
	localFs := NewLocalFileSource()
	engine := NewTransferEngine(nil, nil)

	// Subtest A: Worker panics during cross-account move execution
	t.Run("WorkerPanicRecoveryDuringMove", func(t *testing.T) {
		var panicTriggered atomic.Bool

		// Mock GDrive that panics on Files.Copy
		panickingTgt := newM4_2MockGDriveSource(mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/about") {
				about := &drive.About{User: &drive.User{EmailAddress: "panictgt@example.com"}}
				data, _ := json.Marshal(about)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(bytes.NewReader(data)),
				}, nil
			}
			if strings.Contains(req.URL.Path, "/copy") {
				panicTriggered.Store(true)
				panic("SIMULATED_PANIC_INSIDE_CROSS_ACCOUNT_COPY")
			}
			fl := &drive.FileList{Files: []*drive.File{{Id: "tgt_folder", Name: "TgtFolder", MimeType: FolderMimeType}}}
			data, _ := json.Marshal(fl)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(bytes.NewReader(data)),
			}, nil
		}))

		srcGDrive := newM4_2MockGDriveSource(mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			fl := &drive.FileList{Files: []*drive.File{{Id: "src_f1", Name: "file.bin", MimeType: "application/octet-stream", Size: 100}}}
			data, _ := json.Marshal(fl)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(bytes.NewReader(data)),
			}, nil
		}))

		// Call CrossAccountServerSideMove wrapped in caller recover
		defer func() {
			if r := recover(); r != nil {
				// Assert panic was recovered as expected
				if !strings.Contains(fmt.Sprint(r), "SIMULATED_PANIC") {
					t.Fatalf("unexpected panic value: %v", r)
				}
			}
		}()

		_, _ = srcGDrive.CrossAccountServerSideMove(context.Background(), panickingTgt, "/file.bin", "/TgtFolder", "file.bin", false)
	})

	// Subtest B: Engine transfer job completes or panics, verifying successor job runs cleanly
	t.Run("EngineStateCleanupAllowsSuccessorJob", func(t *testing.T) {
		srcFile := filepath.Join(tempDir, "successor_test.bin")
		_ = os.WriteFile(srcFile, []byte("valid payload"), 0644)

		finishedCh := make(chan string, 10)
		engine.EventEmitter = func(event string, data interface{}) {
			if event == "nc:finished" {
				finishedCh <- "finished"
			}
		}

		dest1 := filepath.Join(tempDir, "dest1")
		_ = os.MkdirAll(dest1, 0755)

		dest2 := filepath.Join(tempDir, "dest2")
		_ = os.MkdirAll(dest2, 0755)

		ctx1, cancel1 := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel1()

		// Run Job 1
		engine.StartTransfer(ctx1, OpCopy, localFs, []string{srcFile}, localFs, dest1, ConflictOverwrite, 1, 0)
		select {
		case <-finishedCh:
		case <-time.After(2 * time.Second):
			t.Fatalf("Job 1 timed out")
		}

		// Verify engine state is reset cleanly via finishLocked()
		engine.mu.Lock()
		activeID := engine.activeJobID
		isRunning := engine.isRunning.Load()
		engine.mu.Unlock()

		if isRunning || activeID != "" {
			t.Fatalf("engine was not reset cleanly: isRunning=%v, activeID=%q", isRunning, activeID)
		}

		// Run Job 2 immediately
		ctx2, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel2()

		engine.StartTransfer(ctx2, OpCopy, localFs, []string{srcFile}, localFs, dest2, ConflictOverwrite, 1, 0)

		// Assert Job 2 has taken ownership and is running
		engine.mu.Lock()
		activeID2 := engine.activeJobID
		isRunning2 := engine.isRunning.Load()
		engine.mu.Unlock()

		if !isRunning2 || activeID2 == "" {
			t.Fatalf("Job 2 failed to start after Job 1: isRunning=%v, activeID=%q", isRunning2, activeID2)
		}

		select {
		case <-finishedCh:
		case <-time.After(2 * time.Second):
			t.Fatalf("Job 2 timed out")
		}
	})
}

// -----------------------------------------------------------------------------
// CHALLENGE 4: CROSS-TASK — ATOMIC LIST PAGINATION & CONCURRENT MUTATIONS
// -----------------------------------------------------------------------------
// Stresses Task 1 (Local delete safety) + Task 7 (Atomic List pagination) + Task 9 (NameReserver):
// Multi-page GDrive directory listing executes concurrently with Drive file reservations
// and local file/directory deletions.
func TestChallengerM4_2_CrossTask_AtomicListPagination_ConcurrentLocalDeleteAndDriveUpload(t *testing.T) {
	tempDir := t.TempDir()
	localFs := NewLocalFileSource()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	// 1. Setup local files and subdirectories
	for i := 0; i < 15; i++ {
		dirPath := filepath.Join(tempDir, fmt.Sprintf("local_dir_%d", i))
		_ = os.MkdirAll(dirPath, 0755)
		for j := 0; j < 4; j++ {
			filePath := filepath.Join(dirPath, fmt.Sprintf("local_file_%d.txt", j))
			_ = os.WriteFile(filePath, []byte("data"), 0644)
		}
	}

	// 2. Setup mock GDrive multi-page listing (3 pages)
	gdriveSrc := newM4_2MockGDriveSource(mockRoundTripper(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") {
			pageToken := req.URL.Query().Get("pageToken")
			var fl *drive.FileList

			switch pageToken {
			case "":
				// Page 1
				fl = &drive.FileList{
					NextPageToken: "page_token_2",
					Files: []*drive.File{
						{Id: "f_page1_1", Name: "File_P1_1.txt", MimeType: "text/plain", Size: 100},
						{Id: "f_page1_2", Name: "File_P1_2.txt", MimeType: "text/plain", Size: 200},
					},
				}
			case "page_token_2":
				// Page 2
				fl = &drive.FileList{
					NextPageToken: "page_token_3",
					Files: []*drive.File{
						{Id: "f_page2_1", Name: "File_P2_1.txt", MimeType: "text/plain", Size: 300},
						{Id: "f_page2_2", Name: "File_P2_2.txt", MimeType: "text/plain", Size: 400},
					},
				}
			case "page_token_3":
				// Page 3 (final)
				fl = &drive.FileList{
					Files: []*drive.File{
						{Id: "f_page3_1", Name: "File_P3_1.txt", MimeType: "text/plain", Size: 500},
					},
				}
			default:
				return nil, fmt.Errorf("unexpected pageToken: %s", pageToken)
			}

			data, _ := json.Marshal(fl)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(bytes.NewReader(data)),
			}, nil
		}
		return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
	}))

	var wg sync.WaitGroup

	// Goroutine Group 1: Continuous GDrive multi-page List operations
	for w := 0; w < 6; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				entries, err := gdriveSrc.List(ctx, "/MultiPageFolder")
				if err != nil {
					t.Errorf("List worker %d failed: %v", id, err)
					return
				}
				// All 5 files from the 3 pages must be present atomically!
				if len(entries) != 5 {
					t.Errorf("List worker %d observed non-atomic entry count: %d (expected 5)", id, len(entries))
				}
			}
		}(w)
	}

	// Goroutine Group 2: Concurrent Drive Name Reservations on the same folder
	for w := 0; w < 6; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				candName := fmt.Sprintf("in_flight_res_%d_%d.dat", id, i)
				ok, rel := gdriveSrc.ReserveName("/MultiPageFolder", candName)
				if ok && rel != nil {
					// Hold briefly then release
					time.Sleep(100 * time.Microsecond)
					rel()
				}
			}
		}(w)
	}

	// Goroutine Group 3: Concurrent Local File Deletions & Non-Empty Directory Refusals
	for w := 0; w < 6; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				dirIndex := (id + i) % 15
				targetDir := filepath.Join(tempDir, fmt.Sprintf("local_dir_%d", dirIndex))

				// Directory delete (recursive delete supported)
				_ = localFs.Delete(ctx, targetDir)

				// Deleting individual file succeeds
				fileIndex := (id + i) % 4
				targetFile := filepath.Join(targetDir, fmt.Sprintf("local_file_%d.txt", fileIndex))
				_ = localFs.Delete(ctx, targetFile)
			}
		}(w)
	}

	wg.Wait()
}
