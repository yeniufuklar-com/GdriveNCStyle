package ncommander

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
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
// CHALLENGER M3-1: EMPIRICAL ADVERSARIAL STRESS TEST SUITE
// =============================================================================

// -----------------------------------------------------------------------------
// CHALLENGE 1: Task 7 Stress Test — Concurrent List Pagination & Mid-Page Network Errors
// -----------------------------------------------------------------------------
// Launch 50 concurrent goroutines calling Stat, Exists, and Upload while List()
// is actively paginating large result sets and when mid-page network errors occur.
// Verify that unpaginated files never receive premature false-404s and pending
// reservations are never wiped.
func TestChallenger_Task7_ConcurrentListAndErrors(t *testing.T) {
	const totalFiles = 600
	const pageSize = 200 // 3 pages: [0..199], [200..399], [400..599]

	var failMidPage atomic.Bool
	var page2Requested atomic.Bool

	mockClient := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			urlStr := req.URL.String()

			// 1. Files.List
			if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") && !strings.Contains(req.URL.Path, "/files/") {
				q := req.URL.Query().Get("q")
				pageToken := req.URL.Query().Get("pageToken")

				// Folder lookup query for "/StressFolder"
				if strings.Contains(q, "mimeType = 'application/vnd.google-apps.folder'") {
					respBody := `{"files":[{"id":"f_stress_id","name":"StressFolder","mimeType":"application/vnd.google-apps.folder"}]}`
					resp := &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(respBody)),
						Request:    req,
					}
					resp.Header.Set("Content-Type", "application/json")
					return resp, nil
				}

				// Child listing in f_stress_id
				if strings.Contains(q, "'f_stress_id' in parents") {
					startIdx := 0
					nextTok := "page_2"
					if pageToken == "page_2" {
						page2Requested.Store(true)
						if failMidPage.Load() {
							return &http.Response{
								StatusCode: http.StatusInternalServerError,
								Header:     make(http.Header),
								Body:       io.NopCloser(strings.NewReader(`{"error":{"code":500,"message":"Simulated mid-page network failure"}}`)),
								Request:    req,
							}, nil
						}
						startIdx = 200
						nextTok = "page_3"
						// Artificial delay to keep List() in mid-pagination during concurrency test
						time.Sleep(30 * time.Millisecond)
					} else if pageToken == "page_3" {
						startIdx = 400
						nextTok = ""
						time.Sleep(20 * time.Millisecond)
					} else {
						// Page 1
						time.Sleep(10 * time.Millisecond)
					}

					var fileItems []string
					endIdx := startIdx + pageSize
					if endIdx > totalFiles {
						endIdx = totalFiles
					}
					for i := startIdx; i < endIdx; i++ {
						fileItems = append(fileItems, fmt.Sprintf(
							`{"id":"id_file_%04d","name":"file_%04d.dat","size":"1024","mimeType":"application/octet-stream","md5Checksum":"md5_%04d"}`,
							i, i, i,
						))
					}
					// Also include a pre-existing known file
					if startIdx == 0 {
						fileItems = append(fileItems, `{"id":"id_known_file","name":"known_file.dat","size":"2048","mimeType":"application/octet-stream","md5Checksum":"md5_known"}`)
					}

					respBody := fmt.Sprintf(`{"files":[%s],"nextPageToken":"%s"}`, strings.Join(fileItems, ","), nextTok)
					resp := &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(respBody)),
						Request:    req,
					}
					resp.Header.Set("Content-Type", "application/json")
					return resp, nil
				}
			}

			// 2. Individual Files.Get (for Stat on unpaginated items)
			if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files/") {
				rawID := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
				respBody := fmt.Sprintf(`{"id":"%s","name":"file_%s.dat","size":"1024","mimeType":"application/octet-stream","md5Checksum":"md5_get"}`, rawID, rawID)
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(respBody)),
					Request:    req,
				}
				resp.Header.Set("Content-Type", "application/json")
				return resp, nil
			}

			// 3. Files.Create (for Upload)
			if req.Method == http.MethodPost && (strings.Contains(req.URL.Path, "/files") || strings.Contains(urlStr, "/upload/drive/v3/files")) {
				respBody := `{"id":"id_new_upload","name":"upload.dat","size":"4","mimeType":"application/octet-stream"}`
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(respBody)),
					Request:    req,
				}
				resp.Header.Set("Content-Type", "application/json")
				return resp, nil
			}

			return nil, fmt.Errorf("unexpected request: %s", urlStr)
		}),
	}

	srv, err := drive.NewService(context.Background(),
		option.WithHTTPClient(mockClient),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("drive.NewService failed: %v", err)
	}

	src := NewGDriveFileSource(srv)
	src.SetFolderCache("/StressFolder", "f_stress_id", 10*time.Minute)

	// Pre-seed an in-flight pending reservation
	reserved, cleanup := src.ReserveName("/StressFolder", "pending_in_flight.dat")
	if !reserved {
		t.Fatalf("initial reservation should succeed")
	}
	defer cleanup()

	// Pre-seed an existing committed file in folder index
	src.commitFileInIndex("/StressFolder", &drive.File{
		Id:          "id_known_file",
		Name:        "known_file.dat",
		Size:        2048,
		MimeType:    "application/octet-stream",
		Md5Checksum: "md5_known",
	})

	ctx := context.Background()

	// PHASE 1: Launch List() in background with multi-page pagination.
	// Simultaneously launch 50 concurrent goroutines calling Stat, Exists, Upload, and checking reservations.
	var listDone = make(chan struct{})
	go func() {
		defer close(listDone)
		_, lErr := src.List(ctx, "/StressFolder")
		if lErr != nil {
			t.Errorf("List failed in phase 1: %v", lErr)
		}
	}()

	const numGoroutines = 50
	var wg sync.WaitGroup
	var false404Count atomic.Int64
	var reservationWipedCount atomic.Int64
	var uploadErrors atomic.Int64
	var unexpectedErrors atomic.Int64

	startSignal := make(chan struct{})

	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		workerID := i
		go func() {
			defer wg.Done()
			<-startSignal

			switch workerID % 5 {
			case 0:
				// Stat on Page 3 file (file_0450.dat) which is unpaginated during initial List pages
				entry, statErr := src.Stat(ctx, "/StressFolder/file_0450.dat")
				if errors.Is(statErr, os.ErrNotExist) {
					false404Count.Add(1)
				} else if statErr != nil {
					// Some other transient error (not false 404)
					unexpectedErrors.Add(1)
				} else if entry == nil || entry.Name != "file_0450.dat" {
					unexpectedErrors.Add(1)
				}

			case 1:
				// Exists on Page 2 file (file_0250.dat)
				exists, existsErr := src.Exists(ctx, "/StressFolder/file_0250.dat")
				if existsErr != nil {
					unexpectedErrors.Add(1)
				} else if !exists {
					false404Count.Add(1)
				}

			case 2:
				// Stat on known_file.dat
				entry, statErr := src.Stat(ctx, "/StressFolder/known_file.dat")
				if errors.Is(statErr, os.ErrNotExist) {
					false404Count.Add(1)
				} else if statErr != nil {
					unexpectedErrors.Add(1)
				} else if entry == nil || entry.Name != "known_file.dat" {
					unexpectedErrors.Add(1)
				}

			case 3:
				// Verify pending reservation is NEVER wiped or available for collision
				ok, rel := src.ReserveName("/StressFolder", "pending_in_flight.dat")
				if ok {
					// Should NOT succeed because pending_in_flight.dat is already reserved!
					reservationWipedCount.Add(1)
					if rel != nil {
						rel()
					}
				}

			case 4:
				// Concurrent Upload during active List pagination
				uploadPath := fmt.Sprintf("/StressFolder/concurrent_upload_%02d.dat", workerID)
				uErr := src.Upload(ctx, strings.NewReader("test"), uploadPath, 4, nil, nil)
				if uErr != nil {
					uploadErrors.Add(1)
				}
			}
		}()
	}

	// Release all 50 workers while List() is paginating
	close(startSignal)
	wg.Wait()
	<-listDone

	if false404Count.Load() > 0 {
		t.Fatalf("VIOLATION: Detected %d premature false-404s on unpaginated files during List()!", false404Count.Load())
	}
	if reservationWipedCount.Load() > 0 {
		t.Fatalf("VIOLATION: Pending reservation was wiped during List()! Count: %d", reservationWipedCount.Load())
	}
	if unexpectedErrors.Load() > 0 {
		t.Fatalf("Unexpected errors during concurrent Stat/Exists: %d", unexpectedErrors.Load())
	}
	if uploadErrors.Load() > 0 {
		t.Fatalf("Upload errors during concurrent List: %d", uploadErrors.Load())
	}

	// Verify pending reservation survived List() completion
	idx, hasIdx := src.getFolderIndex("/StressFolder")
	if !hasIdx || idx == nil || !idx.authoritative {
		t.Fatalf("index must be authoritative after successful List()")
	}
	pendingItem, foundPending := idx.files["pending_in_flight.dat"]
	if !foundPending || pendingItem == nil || pendingItem.state != ReservationPending {
		t.Fatalf("pending reservation was clobbered in final authoritative index commit: %+v", pendingItem)
	}

	// PHASE 2: Mid-page network failure.
	// Enable mid-page failure on page 2.
	failMidPage.Store(true)

	// Invalidate folder index cache to force a re-list, but keep a pending reservation
	reserved2, cleanup2 := src.ReserveName("/StressFolder", "mid_page_test_res.bin")
	if !reserved2 {
		t.Fatalf("reservation 2 should succeed")
	}
	defer cleanup2()

	_, listErr := src.List(ctx, "/StressFolder")
	if listErr == nil {
		t.Fatalf("expected error from List() when page 2 fails with HTTP 500")
	}

	// Verify that mid-page error did NOT wipe pending reservations or previous valid items
	idxAfterErr, hasAfterErr := src.getFolderIndex("/StressFolder")
	if !hasAfterErr || idxAfterErr == nil {
		t.Fatalf("index entry must survive mid-page error")
	}
	itemRes2, okRes2 := idxAfterErr.files["mid_page_test_res.bin"]
	if !okRes2 || itemRes2 == nil || itemRes2.state != ReservationPending {
		t.Fatalf("pending reservation must survive mid-page error without being wiped")
	}
	itemPending1, okPending1 := idxAfterErr.files["pending_in_flight.dat"]
	if !okPending1 || itemPending1 == nil || itemPending1.state != ReservationPending {
		t.Fatalf("original pending reservation must also survive mid-page error")
	}
}

// -----------------------------------------------------------------------------
// CHALLENGE 2: Task 8 Stress Test — Case-Sensitivity with 256 Case-Variants & ErrAmbiguous
// -----------------------------------------------------------------------------
// Challenge case-sensitivity with hundreds of case-variant filenames (e.g. file.txt, FILE.TXT, File.Txt, fILe.TxT).
// Verify zero map key collisions, correct exact resolution, and verify that ambiguous queries return ErrAmbiguous.
func TestChallenger_Task8_CaseSensitivityStressAndAmbiguous(t *testing.T) {
	src := NewGDriveFileSource(nil)
	src.initAuthoritativeFolder("/CaseStress", "f_case_id")

	// Generate 256 distinct casing variants of "filename" (8 chars -> 2^8 = 256 combinations)
	const numVariants = 256
	baseChars := []rune("filename")
	var variants []string
	variantMap := make(map[string]string) // variant -> ID

	for i := 0; i < numVariants; i++ {
		var sb strings.Builder
		for bit := 0; bit < len(baseChars); bit++ {
			c := baseChars[bit]
			if (i & (1 << bit)) != 0 {
				sb.WriteString(strings.ToUpper(string(c)))
			} else {
				sb.WriteString(strings.ToLower(string(c)))
			}
		}
		sb.WriteString(".dat")
		variantName := sb.String()
		variantID := fmt.Sprintf("id_var_%03d", i)
		variants = append(variants, variantName)
		variantMap[variantName] = variantID

		src.commitFileInIndex("/CaseStress", &drive.File{
			Id:          variantID,
			Name:        variantName,
			Size:        int64(100 + i),
			MimeType:    "application/octet-stream",
			Md5Checksum: fmt.Sprintf("md5_var_%03d", i),
		})
	}

	// 1. Verify zero map key collisions in folder index across all 256 variants
	idx, ok := src.getFolderIndex("/CaseStress")
	if !ok || idx == nil {
		t.Fatalf("expected folder index for /CaseStress")
	}
	if len(idx.files) != numVariants {
		t.Fatalf("MAP KEY COLLISION DETECTED: expected %d distinct map keys, got %d", numVariants, len(idx.files))
	}

	ctx := context.Background()

	// 2. Verify correct exact resolution for all 256 variants concurrently
	var wg sync.WaitGroup
	var resolutionFailures atomic.Int64

	for _, v := range variants {
		wg.Add(1)
		vName := v
		expectedID := variantMap[vName]
		go func() {
			defer wg.Done()
			id, fMeta, err := src.resolveFileID(ctx, path.Join("/CaseStress", vName))
			if err != nil {
				resolutionFailures.Add(1)
				return
			}
			if id != expectedID || fMeta.Name != vName {
				resolutionFailures.Add(1)
				return
			}
		}()
	}
	wg.Wait()

	if resolutionFailures.Load() > 0 {
		t.Fatalf("Exact resolution failed for %d / %d case-variant files!", resolutionFailures.Load(), numVariants)
	}

	// 3. Verify Ambiguous Queries return ErrAmbiguous
	// Folder with 3 specific case variants: "Invoice.pdf", "invoice.PDF", "INVOICE.pdf"
	src.initAuthoritativeFolder("/AmbiguousFolder", "f_amb_id")
	src.commitFileInIndex("/AmbiguousFolder", &drive.File{
		Id:       "id_invoice_1",
		Name:     "Invoice.pdf",
		MimeType: "application/pdf",
	})
	src.commitFileInIndex("/AmbiguousFolder", &drive.File{
		Id:       "id_invoice_2",
		Name:     "invoice.PDF",
		MimeType: "application/pdf",
	})
	src.commitFileInIndex("/AmbiguousFolder", &drive.File{
		Id:       "id_invoice_3",
		Name:     "INVOICE.pdf",
		MimeType: "application/pdf",
	})

	// Query an inexact case variant: "iNvOiCe.PdF"
	_, _, errAmb := src.resolveFileID(ctx, "/AmbiguousFolder/iNvOiCe.PdF")
	if !errors.Is(errAmb, ErrAmbiguous) {
		t.Fatalf("expected ErrAmbiguous for ambiguous query 'iNvOiCe.PdF', got: %v", errAmb)
	}

	// Query an exact case variant: "Invoice.pdf" must succeed with exact priority without returning ErrAmbiguous
	idExact, fExact, errExact := src.resolveFileID(ctx, "/AmbiguousFolder/Invoice.pdf")
	if errExact != nil || idExact != "id_invoice_1" || fExact.Name != "Invoice.pdf" {
		t.Fatalf("exact match priority failed for 'Invoice.pdf', got id=%s, err=%v", idExact, errExact)
	}

	// Unique case-insensitive fallback: folder with single file "Contract.DOCX"
	src.initAuthoritativeFolder("/SingleDocFolder", "f_single_id")
	src.commitFileInIndex("/SingleDocFolder", &drive.File{
		Id:       "id_contract",
		Name:     "Contract.DOCX",
		MimeType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	})

	idSolo, fSolo, errSolo := src.resolveFileID(ctx, "/SingleDocFolder/contract.docx")
	if errSolo != nil || idSolo != "id_contract" || fSolo.Name != "Contract.DOCX" {
		t.Fatalf("unique case-insensitive fallback failed: id=%s, err=%v", idSolo, errSolo)
	}

	// 4. Case-Variant Name Reservations:
	// Verify that reserving 30 distinct case variations succeeds independently
	var resCleanups []func()
	defer func() {
		for _, clean := range resCleanups {
			if clean != nil {
				clean()
			}
		}
	}()

	for i := 0; i < 30; i++ {
		candName := fmt.Sprintf("Report_%d.PDF", i)
		ok1, clean1 := src.ReserveName("/CaseStress", candName)
		if !ok1 {
			t.Fatalf("reservation for '%s' failed", candName)
		}
		resCleanups = append(resCleanups, clean1)

		candLower := fmt.Sprintf("report_%d.pdf", i)
		ok2, clean2 := src.ReserveName("/CaseStress", candLower)
		if !ok2 {
			t.Fatalf("reservation for lower '%s' failed", candLower)
		}
		resCleanups = append(resCleanups, clean2)

		// Duplicate reservation must fail
		okDup, _ := src.ReserveName("/CaseStress", candName)
		if okDup {
			t.Fatalf("duplicate reservation for '%s' must fail", candName)
		}
	}
}

// -----------------------------------------------------------------------------
// CHALLENGE 3: Task 9 Concurrency Stress Test — 64 Goroutines Calling generateUniqueName
// -----------------------------------------------------------------------------
// Launch 64 concurrent goroutines calling generateUniqueName targeting the exact
// same directory and base name simultaneously. Verify that ALL 64 goroutines receive
// distinct unique names (e.g. name.txt, name (1).txt, ..., name (63).txt) with ZERO naming collisions.
func TestChallenger_Task9_64ConcurrentWorkersUniqueNames(t *testing.T) {
	// Subtest A: GDriveFileSource (implements NameReserver)
	t.Run("GDriveNameReserver_64ConcurrentWorkers", func(t *testing.T) {
		engine := &TransferEngine{}

		mockClient := &http.Client{
			Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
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
		gdriveSrc.initAuthoritativeFolder("/TargetDir", "f_tgt_64")
		gdriveSrc.SetFolderCache("/TargetDir", "f_tgt_64", 10*time.Minute)

		const numWorkers = 64
		var wg sync.WaitGroup
		results := make([]string, numWorkers)
		releases := make([]func(), numWorkers)
		defer func() {
			for _, rel := range releases {
				if rel != nil {
					rel()
				}
			}
		}()

		startBarrier := make(chan struct{})

		for i := 0; i < numWorkers; i++ {
			wg.Add(1)
			workerID := i
			go func() {
				defer wg.Done()
				<-startBarrier

				name, release := engine.generateUniqueName(context.Background(), gdriveSrc, "/TargetDir", "document.txt")
				results[workerID] = name
				releases[workerID] = release
			}()
		}

		// Release all 64 goroutines at the exact same instant
		close(startBarrier)
		wg.Wait()

		// Verify zero collisions
		seen := make(map[string]int)
		for _, name := range results {
			if name == "" {
				t.Fatalf("worker returned empty name")
			}
			seen[name]++
		}

		if len(seen) != numWorkers {
			t.Fatalf("NAMING COLLISION DETECTED: %d workers resulted in only %d unique names! Details: %+v",
				numWorkers, len(seen), seen)
		}

		for name, count := range seen {
			if count > 1 {
				t.Fatalf("COLLISION: name '%s' was generated %d times!", name, count)
			}
			// Verify name format: "document (1).txt" through "document (64).txt"
			if !strings.HasPrefix(name, "document (") || !strings.HasSuffix(name, ").txt") {
				t.Fatalf("Unexpected name format: '%s'", name)
			}
		}
	})

	// Subtest B: Engine In-Flight Reservation for Non-NameReserver (e.g. LocalFileSource)
	t.Run("NonReserverLocalSource_64ConcurrentWorkers", func(t *testing.T) {
		engine := &TransferEngine{}

		mockFs := &mockExistsFileSource{
			kind: SourceLocal,
			existsFunc: func(ctx context.Context, p string) (bool, error) {
				// Base file exists, but candidates don't exist yet on storage
				return false, nil
			},
		}

		const numWorkers = 64
		var wg sync.WaitGroup
		results := make([]string, numWorkers)
		releases := make([]func(), numWorkers)
		defer func() {
			for _, rel := range releases {
				if rel != nil {
					rel()
				}
			}
		}()

		startBarrier := make(chan struct{})

		for i := 0; i < numWorkers; i++ {
			wg.Add(1)
			workerID := i
			go func() {
				defer wg.Done()
				<-startBarrier

				name, release := engine.generateUniqueName(context.Background(), mockFs, "C:\\TestDir", "data.dat")
				results[workerID] = name
				releases[workerID] = release
			}()
		}

		// Release all 64 goroutines simultaneously
		close(startBarrier)
		wg.Wait()

		// Verify zero collisions
		seen := make(map[string]int)
		for _, name := range results {
			if name == "" {
				t.Fatalf("worker returned empty name")
			}
			seen[name]++
		}

		if len(seen) != numWorkers {
			t.Fatalf("NAMING COLLISION DETECTED: %d workers produced only %d unique names! Details: %+v",
				numWorkers, len(seen), seen)
		}

		for name, count := range seen {
			if count > 1 {
				t.Fatalf("COLLISION: name '%s' was generated %d times!", name, count)
			}
			if !strings.HasPrefix(name, "data (") || !strings.HasSuffix(name, ").dat") {
				t.Fatalf("Unexpected name format: '%s'", name)
			}
		}
	})

	// Subtest C: Pre-existing files on storage (candidates 1..10 exist on disk)
	t.Run("PreExistingStorageCandidates_64ConcurrentWorkers", func(t *testing.T) {
		engine := &TransferEngine{}

		// Pre-populate mock so candidates 1..10 exist on storage
		mockFs := &mockExistsFileSource{
			kind: SourceLocal,
			existsFunc: func(ctx context.Context, p string) (bool, error) {
				base := filepath.Base(p)
				for k := 1; k <= 10; k++ {
					if base == fmt.Sprintf("backup (%d).tar", k) {
						return true, nil
					}
				}
				return false, nil
			},
		}

		const numWorkers = 64
		var wg sync.WaitGroup
		results := make([]string, numWorkers)
		releases := make([]func(), numWorkers)
		defer func() {
			for _, rel := range releases {
				if rel != nil {
					rel()
				}
			}
		}()

		startBarrier := make(chan struct{})

		for i := 0; i < numWorkers; i++ {
			wg.Add(1)
			workerID := i
			go func() {
				defer wg.Done()
				<-startBarrier

				name, release := engine.generateUniqueName(context.Background(), mockFs, "D:\\Backups", "backup.tar")
				results[workerID] = name
				releases[workerID] = release
			}()
		}

		close(startBarrier)
		wg.Wait()

		seen := make(map[string]int)
		for _, name := range results {
			seen[name]++
		}

		if len(seen) != numWorkers {
			t.Fatalf("COLLISION: expected %d unique names, got %d", numWorkers, len(seen))
		}

		// Ensure that all names skipped 1..10 and are within 11..74
		for name := range seen {
			for k := 1; k <= 10; k++ {
				if name == fmt.Sprintf("backup (%d).tar", k) {
					t.Fatalf("VIOLATION: candidate was generated for pre-existing storage file: %s", name)
				}
			}
		}
	})

	// Subtest D: Context Cancellation Safe
	t.Run("ContextCancelledPromptExit", func(t *testing.T) {
		engine := &TransferEngine{}
		mockFs := &mockExistsFileSource{
			kind: SourceLocal,
			existsFunc: func(ctx context.Context, p string) (bool, error) {
				return false, nil
			},
		}

		ctx, cancel := context.WithCancel(context.Background())
		cancel() // immediately cancelled

		cand, rel := engine.generateUniqueName(ctx, mockFs, "C:\\TestDir", "fast.txt")
		if rel != nil {
			rel()
		}
		if cand == "" {
			t.Fatalf("expected fallback candidate on cancelled context")
		}
	})
}
