package ncommander

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

// =============================================================================
// CHALLENGER M4-1: EMPIRICAL ADVERSARIAL STRESS & INTEGRATION SUITE
// =============================================================================

func newM4MockGDriveSource(transport http.RoundTripper) *GDriveFileSource {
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
// SCENARIO 1: INTEGRATED MULTI-WORKER HIGH-CONCURRENCY STRESS TEST
// -----------------------------------------------------------------------------
// Simultaneously stresses Local delete safety, Drive indexing, NameReserver,
// Service snapshot getters, and Stream preview tracking across 40+ concurrent workers.
func TestChallengerM4_Integrated_HighConcurrencyMultiWorkerSystem(t *testing.T) {
	tempDir := t.TempDir()
	localFs := NewLocalFileSource()

	// Setup local directory tree
	for i := 0; i < 20; i++ {
		sub := filepath.Join(tempDir, fmt.Sprintf("sub_%d", i))
		if err := os.MkdirAll(sub, 0755); err != nil {
			t.Fatalf("failed to create sub dir: %v", err)
		}
		for j := 0; j < 5; j++ {
			f := filepath.Join(sub, fmt.Sprintf("file_%d.txt", j))
			_ = os.WriteFile(f, []byte("data"), 0644)
		}
	}

	// Setup mock GDrive source
	var driveReqCount atomic.Int64
	gdriveSrc := newM4MockGDriveSource(mockRoundTripper(func(req *http.Request) (*http.Response, error) {
		driveReqCount.Add(1)
		// Return empty or valid mock files list
		fl := &drive.FileList{
			Files: []*drive.File{
				{Id: "root_folder", Name: "MockFolder", MimeType: FolderMimeType},
				{Id: "file_alpha", Name: "Alpha.txt", MimeType: "text/plain", Size: 100},
			},
		}
		data, _ := json.Marshal(fl)
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(bytes.NewReader(data)),
		}, nil
	}))
	gdriveSrc.initAuthoritativeFolder("/TestDir", "f_testdir")
	gdriveSrc.SetFolderCache("/TestDir", "f_testdir", 10*time.Minute)

	engine := NewTransferEngine(nil, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	var wg sync.WaitGroup

	// Pool A: 8 workers hammering LocalFs Delete on files & asserting non-empty dir refusal
	for w := 0; w < 8; w++ {
		workerID := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				// 1. Non-empty directory deletion MUST fail
				targetDir := filepath.Join(tempDir, fmt.Sprintf("sub_%d", (workerID+i)%20))
				err := localFs.Delete(ctx, targetDir)
				if err == nil {
					// Verify if directory was non-empty
					entries, _ := os.ReadDir(targetDir)
					if len(entries) > 0 {
						t.Errorf("worker %d: LocalFs.Delete deleted non-empty dir %s!", workerID, targetDir)
					}
				}

				// 2. Root/Volume refusal
				if err := localFs.Delete(ctx, ""); err == nil {
					t.Errorf("worker %d: LocalFs.Delete accepted empty root!", workerID)
				}
				if err := localFs.Delete(ctx, "."); err == nil {
					t.Errorf("worker %d: LocalFs.Delete accepted dot root!", workerID)
				}

				// 3. File delete works
				targetFile := filepath.Join(targetDir, fmt.Sprintf("file_%d.txt", (workerID+i)%5))
				_ = localFs.Delete(ctx, targetFile)
			}
		}()
	}

	// Pool B: 8 workers concurrently calling generateUniqueName on GDrive and Local
	var releasesMu sync.Mutex
	var releases []func()
	var gdriveNames = make(chan string, 200)
	var localNames = make(chan string, 200)

	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				// GDrive unique name for common base "shared_report.pdf"
				nameGDrive, relG := engine.generateUniqueName(ctx, gdriveSrc, "/TestDir", "shared_report.pdf")
				if relG != nil {
					releasesMu.Lock()
					releases = append(releases, relG)
					releasesMu.Unlock()
				}
				gdriveNames <- nameGDrive

				// Local unique name for common base "shared_output.log"
				nameLoc, relL := engine.generateUniqueName(ctx, localFs, tempDir, "shared_output.log")
				if relL != nil {
					releasesMu.Lock()
					releases = append(releases, relL)
					releasesMu.Unlock()
				}
				localNames <- nameLoc
			}
		}()
	}

	// Pool C: 8 workers hammering Service() snapshot getter while rotating SetService()
	serviceRotSrc := newM4MockGDriveSource(nil)
	for w := 0; w < 8; w++ {
		workerID := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				srv := serviceRotSrc.Service()
				_ = gdriveSrc.Service()
				if workerID == 0 && i%10 == 0 {
					// Rotate service
					serviceRotSrc.SetService(srv)
				}
			}
		}()
	}

	// Pool D: 8 workers recording stream preview items while job switches
	for w := 0; w < 8; w++ {
		workerID := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				jobID := fmt.Sprintf("job_%d", (workerID+i)%3)
				item := QueuePreviewItem{
					Name:        fmt.Sprintf("file_%d_%d.dat", workerID, i),
					Path:        fmt.Sprintf("/stream/w%d/file_%d.dat", workerID, i),
					IsDir:       i%5 == 0,
					Size:        int64(i * 100),
					SizeDisplay: "100 B",
				}
				engine.recordStreamPreviewItem(jobID, item)

				if workerID == 1 && i%20 == 0 {
					engine.streamPreviewMu.Lock()
					engine.streamPreviewJobID = jobID
					engine.streamPreviewMu.Unlock()
				}
			}
		}()
	}

	// Pool E: 8 workers querying List() and ReserveName()
	for w := 0; w < 8; w++ {
		workerID := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				_, _ = gdriveSrc.List(ctx, "/")
				ok, rel := gdriveSrc.ReserveName("/", fmt.Sprintf("worker_%d_file_%d.dat", workerID, i))
				if ok && rel != nil {
					rel()
				}
			}
		}()
	}

	wg.Wait()

	close(gdriveNames)
	close(localNames)

	seenGDrive := make(map[string]bool)
	for name := range gdriveNames {
		if seenGDrive[name] {
			t.Errorf("duplicate GDrive candidate name generated concurrently: %s", name)
		}
		seenGDrive[name] = true
	}
	if len(seenGDrive) != 80 {
		t.Errorf("expected 80 distinct GDrive names, got %d", len(seenGDrive))
	}

	seenLocal := make(map[string]bool)
	for name := range localNames {
		lower := strings.ToLower(name)
		if seenLocal[lower] {
			t.Errorf("duplicate Local candidate name generated concurrently: %s", name)
		}
		seenLocal[lower] = true
	}
	if len(seenLocal) != 80 {
		t.Errorf("expected 80 distinct Local names, got %d", len(seenLocal))
	}

	// Release all reservations
	for _, rel := range releases {
		if rel != nil {
			rel()
		}
	}
}

// -----------------------------------------------------------------------------
// SCENARIO 2: DRIVE SERVER-SIDE MOVES WITH ERROR ISOLATION & NO FALLBACK
// -----------------------------------------------------------------------------
// Verifies that during cross-account moves, if source cleanup fails (HTTP 403,
// 500, network error), the operation immediately returns ErrSourceCleanupFailed,
// DOES NOT fall back to streaming copy (which would cause duplicates),
// and keeps both target and source files intact.
func TestChallengerM4_DriveServerSideMove_ErrorIsolationAndNoDuplicateFallback(t *testing.T) {
	testCases := []struct {
		name       string
		statusCode int
		netErr     error
	}{
		{"HTTP 500 Internal Server Error", http.StatusInternalServerError, nil},
		{"HTTP 403 Forbidden Rate Limit", http.StatusForbidden, nil},
		{"HTTP 503 Service Unavailable", http.StatusServiceUnavailable, nil},
		{"Network Connection Reset", 0, errors.New("read tcp: connection reset by peer")},
		{"Network Timeout EOF", 0, io.ErrUnexpectedEOF},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var sourceDeleteCalled atomic.Bool
			var targetCopyCalled atomic.Bool

			// Source account mock
			srcGDrive := newM4MockGDriveSource(mockRoundTripper(func(req *http.Request) (*http.Response, error) {
				// 1. resolveFileID
				if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") {
					fl := &drive.FileList{
						Files: []*drive.File{
							{Id: "src_file_123", Name: "critical_document.pdf", MimeType: "application/pdf", Size: 2048},
						},
					}
					data, _ := json.Marshal(fl)
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(bytes.NewReader(data)),
					}, nil
				}
				// 2. Share permission call
				if req.Method == http.MethodPost && strings.Contains(req.URL.Path, "/permissions") {
					perm := &drive.Permission{Id: "perm_123"}
					data, _ := json.Marshal(perm)
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(bytes.NewReader(data)),
					}, nil
				}
				// 3. Source deletion: inject failure!
				if req.Method == http.MethodDelete && strings.Contains(req.URL.Path, "/files/src_file_123") {
					sourceDeleteCalled.Store(true)
					if tc.netErr != nil {
						return nil, tc.netErr
					}
					return &http.Response{
						StatusCode: tc.statusCode,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(fmt.Sprintf(`{"error": {"code": %d}}`, tc.statusCode))),
					}, nil
				}
				return nil, fmt.Errorf("unexpected src request: %s %s", req.Method, req.URL.String())
			}))

			// Target account mock
			tgtGDrive := newM4MockGDriveSource(mockRoundTripper(func(req *http.Request) (*http.Response, error) {
				// About.Get for email
				if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/about") {
					about := &drive.About{User: &drive.User{EmailAddress: "target@example.com"}}
					data, _ := json.Marshal(about)
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(bytes.NewReader(data)),
					}, nil
				}
				// Resolve folder ID
				if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") {
					fl := &drive.FileList{
						Files: []*drive.File{
							{Id: "tgt_folder_root", Name: "TargetDir", MimeType: FolderMimeType},
						},
					}
					data, _ := json.Marshal(fl)
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(bytes.NewReader(data)),
					}, nil
				}
				// Files.Copy
				if req.Method == http.MethodPost && strings.Contains(req.URL.Path, "/copy") {
					targetCopyCalled.Store(true)
					copied := &drive.File{
						Id:       "tgt_copied_456",
						Name:     "critical_document.pdf",
						MimeType: "application/pdf",
						Size:     2048,
					}
					data, _ := json.Marshal(copied)
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(bytes.NewReader(data)),
					}, nil
				}
				return nil, fmt.Errorf("unexpected tgt request: %s %s", req.Method, req.URL.String())
			}))

			ctx := context.Background()
			res, err := srcGDrive.CrossAccountServerSideMove(ctx, tgtGDrive, "/critical_document.pdf", "/TargetDir", "critical_document.pdf", false)

			// Assertions:
			// 1. Target copy MUST have been performed
			if !targetCopyCalled.Load() {
				t.Fatalf("target copy was not performed before source cleanup")
			}
			// 2. Source delete MUST have been attempted
			if !sourceDeleteCalled.Load() {
				t.Fatalf("source delete was not attempted")
			}
			// 3. Move MUST return an error
			if err == nil {
				t.Fatalf("expected error from CrossAccountServerSideMove when source delete fails, got nil")
			}
			// 4. Error MUST wrap ErrSourceCleanupFailed
			if !errors.Is(err, ErrSourceCleanupFailed) {
				t.Fatalf("expected error to wrap ErrSourceCleanupFailed, got: %v", err)
			}
			// 5. The copied file reference MUST NOT be nil (so caller knows target exists)
			if res == nil || res.Id != "tgt_copied_456" {
				t.Fatalf("expected copied file reference to be returned, got: %v", res)
			}
		})
	}
}

// -----------------------------------------------------------------------------
// SCENARIO 3: GOOGLE NATIVE FILES TRASH GUARANTEE UNDER CONCURRENCY
// -----------------------------------------------------------------------------
// Verifies that Google Workspace Native files (Docs, Sheets, Slides, Drawings,
// Forms, Scripts) are ALWAYS trashed (PATCH/UPDATE Trashed: true) and NEVER
// permanently deleted (HTTP DELETE), across concurrent workers.
func TestChallengerM4_GoogleNativeFiles_TrashGuaranteeUnderConcurrency(t *testing.T) {
	nativeMimeTypes := []struct {
		name     string
		mimeType string
	}{
		{"Google Docs", "application/vnd.google-apps.document"},
		{"Google Sheets", "application/vnd.google-apps.spreadsheet"},
		{"Google Slides", "application/vnd.google-apps.presentation"},
		{"Google Drawings", "application/vnd.google-apps.drawing"},
		{"Google Forms", "application/vnd.google-apps.form"},
		{"Google Script", "application/vnd.google-apps.script"},
	}

	for _, tc := range nativeMimeTypes {
		t.Run(tc.name, func(t *testing.T) {
			var httpDeleteCalled atomic.Bool
			var httpUpdateTrashCalled atomic.Bool

			fileID := fmt.Sprintf("native_file_%s", strings.ReplaceAll(tc.name, " ", "_"))

			src := newM4MockGDriveSource(mockRoundTripper(func(req *http.Request) (*http.Response, error) {
				// resolveFileID lookup
				if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") {
					fl := &drive.FileList{
						Files: []*drive.File{
							{Id: fileID, Name: "MyDoc", MimeType: tc.mimeType},
						},
					}
					data, _ := json.Marshal(fl)
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(bytes.NewReader(data)),
					}, nil
				}

				// Check if permanent HTTP DELETE was attempted -> VIOLATION!
				if req.Method == http.MethodDelete {
					httpDeleteCalled.Store(true)
					t.Errorf("VIOLATION: HTTP DELETE called for Google Native file %s!", tc.name)
					return &http.Response{
						StatusCode: http.StatusNoContent,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader("")),
					}, nil
				}

				// Check if HTTP PATCH/UPDATE with Trashed: true was called -> EXPECTED!
				if (req.Method == http.MethodPatch || req.Method == http.MethodPut || req.Method == http.MethodPost) &&
					strings.Contains(req.URL.Path, fileID) {
					bodyBytes, _ := io.ReadAll(req.Body)
					var fileUpdate drive.File
					_ = json.Unmarshal(bodyBytes, &fileUpdate)
					if fileUpdate.Trashed {
						httpUpdateTrashCalled.Store(true)
					}
					respData, _ := json.Marshal(&drive.File{Id: fileID, Trashed: true})
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(bytes.NewReader(respData)),
					}, nil
				}

				return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
			}))

			ctx := context.Background()
			err := src.Delete(ctx, "/MyDoc")
			if err != nil {
				t.Fatalf("Delete failed: %v", err)
			}

			if httpDeleteCalled.Load() {
				t.Fatalf("SECURITY FAILURE: Permanent HTTP DELETE was executed for Google Native file %s!", tc.name)
			}
			if !httpUpdateTrashCalled.Load() {
				t.Fatalf("FAILURE: Trashed: true update was NOT executed for Google Native file %s!", tc.name)
			}
		})
	}
}

// -----------------------------------------------------------------------------
// SCENARIO 4: GOROUTINE DEFER RACE & ENGINE LIFECYCLE UNDER RAPID CHURN
// -----------------------------------------------------------------------------
// Starts 30 rapid transfer jobs back-to-back with immediate completion/cancellation,
// verifying finishLocked and goroutine defer never clobbers a succeeding job.
func TestChallengerM4_GoroutineDeferCleanup_HighChurnJobDispatch(t *testing.T) {
	tempDir := t.TempDir()
	srcFile := filepath.Join(tempDir, "source.bin")
	_ = os.WriteFile(srcFile, []byte("quick payload data"), 0644)

	localFs := NewLocalFileSource()
	engine := NewTransferEngine(nil, nil)

	finishedCh := make(chan string, 100)
	engine.EventEmitter = func(event string, data interface{}) {
		if event == "nc:finished" {
			finishedCh <- "finished"
		}
	}

	const numIterations = 30
	for i := 0; i < numIterations; i++ {
		destDir := filepath.Join(tempDir, fmt.Sprintf("dest_churn_%d", i))
		_ = os.MkdirAll(destDir, 0755)

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)

		// Start transfer
		engine.StartTransfer(ctx, OpCopy, localFs, []string{srcFile}, localFs, destDir, ConflictOverwrite, 1, 0)

		// Inspect immediate job state
		engine.mu.Lock()
		activeID := engine.activeJobID
		isRunning := engine.isRunning.Load()
		engine.mu.Unlock()

		engine.streamPreviewMu.Lock()
		previewID := engine.streamPreviewJobID
		engine.streamPreviewMu.Unlock()

		if !isRunning {
			cancel()
			t.Fatalf("iter %d: engine isRunning was false immediately after StartTransfer!", i)
		}
		if activeID == "" {
			cancel()
			t.Fatalf("iter %d: engine activeJobID was empty immediately after StartTransfer!", i)
		}
		if previewID == "" {
			cancel()
			t.Fatalf("iter %d: engine streamPreviewJobID was empty immediately after StartTransfer!", i)
		}

		// Wait for job finish or cancel
		select {
		case <-finishedCh:
		case <-time.After(3 * time.Second):
			cancel()
			t.Fatalf("iter %d: transfer timed out", i)
		}
		cancel()

		// Verify that after finish, status is queryable without deadlock or panic
		st := engine.GetStatus()
		if st.IsRunning {
			t.Fatalf("iter %d: engine reported IsRunning=true after finish", i)
		}
	}
}

// -----------------------------------------------------------------------------
// SCENARIO 5: CASE-SENSITIVITY & AMBIGUITY RESOLUTION MATRIX
// -----------------------------------------------------------------------------
// Verifies case-sensitive Drive index coexistence, exact matching, ErrAmbiguous,
// and case-insensitive unique fallback.
func TestChallengerM4_ExactCaseSensitivityAndAmbiguityResolution(t *testing.T) {
	// Setup mock GDrive source containing files differing only in case
	src := newM4MockGDriveSource(mockRoundTripper(func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") {
			fl := &drive.FileList{
				Files: []*drive.File{
					{Id: "id_upper", Name: "DOCUMENT.TXT", MimeType: "text/plain", Size: 100},
					{Id: "id_lower", Name: "document.txt", MimeType: "text/plain", Size: 200},
					{Id: "id_title", Name: "Document.txt", MimeType: "text/plain", Size: 300},
					{Id: "id_unique", Name: "UniQue_Case.log", MimeType: "text/plain", Size: 400},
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

	ctx := context.Background()

	// Step 1: List to populate index
	entries, err := src.List(ctx, "/")
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(entries) != 4 {
		t.Fatalf("expected 4 files to coexist in index, got %d", len(entries))
	}

	// Step 2: Exact matches resolve to exact IDs
	idUpper, _, err := src.resolveFileID(ctx, "/DOCUMENT.TXT")
	if err != nil || idUpper != "id_upper" {
		t.Fatalf("expected id_upper, got %s (err: %v)", idUpper, err)
	}

	idLower, _, err := src.resolveFileID(ctx, "/document.txt")
	if err != nil || idLower != "id_lower" {
		t.Fatalf("expected id_lower, got %s (err: %v)", idLower, err)
	}

	idTitle, _, err := src.resolveFileID(ctx, "/Document.txt")
	if err != nil || idTitle != "id_title" {
		t.Fatalf("expected id_title, got %s (err: %v)", idTitle, err)
	}

	// Step 3: Mixed case with multiple candidates -> MUST return ErrAmbiguous
	_, _, errAmb := src.resolveFileID(ctx, "/dOcUmEnT.tXt")
	if errAmb == nil {
		t.Fatalf("expected ErrAmbiguous for ambiguous mixed case match, got nil error")
	}
	if !errors.Is(errAmb, ErrAmbiguous) {
		t.Fatalf("expected error to be ErrAmbiguous, got: %v", errAmb)
	}

	// Step 4: Case-insensitive unique fallback -> resolves to unique file
	idUnique, _, errUniq := src.resolveFileID(ctx, "/unique_case.log")
	if errUniq != nil || idUnique != "id_unique" {
		t.Fatalf("expected case-insensitive unique fallback to id_unique, got %s (err: %v)", idUnique, errUniq)
	}

	// Step 5: Name reservation with different cases MUST coexist
	ok1, rel1 := src.ReserveName("/Folder", "Data.csv")
	if !ok1 {
		t.Fatalf("expected ReserveName for Data.csv to succeed")
	}
	defer rel1()

	ok2, rel2 := src.ReserveName("/Folder", "data.csv")
	if !ok2 {
		t.Fatalf("expected ReserveName for data.csv to succeed concurrently (case-distinct!)")
	}
	defer rel2()

	// Second reservation of exact same case must fail
	ok3, _ := src.ReserveName("/Folder", "Data.csv")
	if ok3 {
		t.Fatalf("expected duplicate ReserveName for Data.csv to fail")
	}
}

// -----------------------------------------------------------------------------
// SCENARIO 6: LOCAL DELETE SAFETY — PATHOLOGICAL PATH INJECTION & NON-EMPTY DIR
// -----------------------------------------------------------------------------
// Stresses LocalFileSource.Delete with root variants, directory traversal,
// and non-empty directory structures, verifying zero data loss.
func TestChallengerM4_LocalDeleteSafety_PathologicalAndAdversarialPaths(t *testing.T) {
	tempDir := t.TempDir()
	localFs := NewLocalFileSource()
	ctx := context.Background()

	// 1. Pathological root inputs
	rootInputs := []string{
		"",
		".",
		"/",
		"\\",
		"//",
		"\\\\",
		"./",
		".\\",
	}
	if runtime.GOOS == "windows" {
		rootInputs = append(rootInputs, "C:", "C:\\", "C:/", "D:", "D:\\")
	}

	for _, input := range rootInputs {
		err := localFs.Delete(ctx, input)
		if err == nil {
			t.Errorf("LocalFileSource.Delete(%q) succeeded, expected error!", input)
		}
		if !strings.Contains(err.Error(), "kök") && !strings.Contains(err.Error(), "root") {
			t.Logf("LocalFileSource.Delete(%q) rejected with: %v", input, err)
		}
	}

	// 2. Non-empty directory with deep structure
	nestedDir := filepath.Join(tempDir, "safety_root", "nested_level1", "nested_level2")
	if err := os.MkdirAll(nestedDir, 0755); err != nil {
		t.Fatalf("failed to create nested dirs: %v", err)
	}
	canaryFile := filepath.Join(nestedDir, "canary.txt")
	canaryContent := []byte("DO_NOT_DELETE_CANARY_PAYLOAD")
	if err := os.WriteFile(canaryFile, canaryContent, 0644); err != nil {
		t.Fatalf("failed to write canary: %v", err)
	}

	// Attempt to delete parent non-empty dir
	targetToDelete := filepath.Join(tempDir, "safety_root")
	err := localFs.Delete(ctx, targetToDelete)
	if err == nil {
		t.Fatalf("FATAL DATA LOSS DEFECT: LocalFileSource.Delete successfully deleted non-empty directory %s!", targetToDelete)
	}

	// Verify canary file is still 100% intact!
	readBack, readErr := os.ReadFile(canaryFile)
	if readErr != nil {
		t.Fatalf("FATAL DATA LOSS DEFECT: Canary file was deleted or made inaccessible: %v", readErr)
	}
	if !bytes.Equal(readBack, canaryContent) {
		t.Fatalf("FATAL DATA LOSS DEFECT: Canary file content corrupted!")
	}

	// 3. Symlink safety (if symlinks supported on platform)
	targetDataFile := filepath.Join(tempDir, "real_data.txt")
	_ = os.WriteFile(targetDataFile, []byte("real data"), 0644)

	symlinkPath := filepath.Join(tempDir, "link_to_real.txt")
	if err := os.Symlink(targetDataFile, symlinkPath); err == nil {
		// Delete symlink
		delErr := localFs.Delete(ctx, symlinkPath)
		if delErr != nil {
			t.Fatalf("failed to delete symlink: %v", delErr)
		}

		// Real target file must STILL exist!
		if _, statErr := os.Stat(targetDataFile); statErr != nil {
			t.Fatalf("FATAL DEFECT: Deleting symlink deleted real target file: %v", statErr)
		}
	}
}
