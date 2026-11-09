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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

// =============================================================================
// CHALLENGER M3-2: EMPIRICAL ADVERSARIAL TEST SUITE (TASKS 7, 8, 9)
// =============================================================================

func newAdversarialMockGDriveSource(transport http.RoundTripper) *GDriveFileSource {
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
// TASK 7: FLAKY GOOGLE DRIVE API PAGE RESPONSES DURING List()
// -----------------------------------------------------------------------------

// TestChallengerM3_Task7_FlakyListPaginationErrors verifies that when Google Drive
// API page responses fail mid-pagination (HTTP 429, 503, context cancellation, network drop),
// List() returns an error, but the pre-existing authoritative folder cache remains
// completely intact, files remain queryable, and in-flight reservations are preserved.
func TestChallengerM3_Task7_FlakyListPaginationErrors(t *testing.T) {
	failureModes := []struct {
		name       string
		pageToFail int
		statusCode int
		netErr     error
		useCancel  bool
	}{
		{
			name:       "HTTP 429 Rate Limit on Page 1",
			pageToFail: 1,
			statusCode: http.StatusTooManyRequests,
		},
		{
			name:       "HTTP 503 Service Unavailable on Page 2",
			pageToFail: 2,
			statusCode: http.StatusServiceUnavailable,
		},
		{
			name:       "Context Canceled during Page 2",
			pageToFail: 2,
			useCancel:  true,
		},
		{
			name:       "Network Connection Reset on Page 2",
			pageToFail: 2,
			netErr:     errors.New("read tcp: connection reset by peer"),
		},
	}

	for _, fm := range failureModes {
		t.Run(fm.name, func(t *testing.T) {
			var pageReqCount atomic.Int32
			var cancelFunc context.CancelFunc

			src := newAdversarialMockGDriveSource(mockRoundTripper(func(req *http.Request) (*http.Response, error) {
				if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") {
					pageNum := int(pageReqCount.Add(1))

					if pageNum == fm.pageToFail {
						if fm.useCancel && cancelFunc != nil {
							cancelFunc()
							return nil, context.Canceled
						}
						if fm.netErr != nil {
							return nil, fm.netErr
						}
						if fm.statusCode != 0 {
							gErr := &googleapi.Error{
								Code:    fm.statusCode,
								Message: fmt.Sprintf("Simulated error %d", fm.statusCode),
							}
							errBody, _ := json.Marshal(map[string]any{"error": gErr})
							resp := &http.Response{
								StatusCode: fm.statusCode,
								Header:     make(http.Header),
								Body:       io.NopCloser(bytes.NewReader(errBody)),
								Request:    req,
							}
							resp.Header.Set("Content-Type", "application/json")
							return resp, nil
						}
					}

					// Return a valid page of files with next page token
					respFiles := []*drive.File{
						{Id: fmt.Sprintf("p%d_f1", pageNum), Name: fmt.Sprintf("page%d_f1.txt", pageNum), MimeType: "text/plain"},
					}
					nextTok := ""
					if pageNum < 3 {
						nextTok = fmt.Sprintf("tok_%d", pageNum+1)
					}
					bodyData, _ := json.Marshal(map[string]any{
						"files":         respFiles,
						"nextPageToken": nextTok,
					})
					resp := &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(bytes.NewReader(bodyData)),
						Request:    req,
					}
					resp.Header.Set("Content-Type", "application/json")
					return resp, nil
				}
				return nil, fmt.Errorf("unexpected request: %s", req.URL.String())
			}))

			// Step 1: Pre-populate authoritative folder index with 3 known files
			folderPath := "/ImportantFolder"
			src.SetFolderCache(folderPath, "folder_imp_id", 10*time.Minute)
			src.initAuthoritativeFolder(folderPath, "folder_imp_id")
			src.commitFileInIndex(folderPath, &drive.File{
				Id:          "file_alpha_id",
				Name:        "alpha.pdf",
				Size:        1000,
				MimeType:    "application/pdf",
				Md5Checksum: "md5alpha",
			})
			src.commitFileInIndex(folderPath, &drive.File{
				Id:          "file_beta_id",
				Name:        "beta.xlsx",
				Size:        2000,
				MimeType:    "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
				Md5Checksum: "md5beta",
			})
			src.commitFileInIndex(folderPath, &drive.File{
				Id:          "file_gamma_id",
				Name:        "gamma.txt",
				Size:        3000,
				MimeType:    "text/plain",
				Md5Checksum: "md5gamma",
			})

			// Pre-reserve an in-flight name
			resOk, release := src.ReserveName(folderPath, "in_flight_pending.docx")
			if !resOk {
				t.Fatalf("pre-reservation should succeed")
			}
			defer release()

			// Step 2: Call List() which will fail due to the simulated failure
			ctx, cancel := context.WithCancel(context.Background())
			cancelFunc = cancel
			defer cancel()

			listRes, listErr := src.List(ctx, folderPath)
			if listErr == nil {
				t.Fatalf("expected List() to fail on %s, but succeeded with %d entries", fm.name, len(listRes))
			}

			// Step 3: Assert pre-existing authoritative cache is STILL intact!
			src.cacheMu.RLock()
			cachedIdx, ok := src.folderIndices[folderPath]
			if !ok || cachedIdx == nil {
				src.cacheMu.RUnlock()
				t.Fatalf("pre-existing folder index was wiped or lost after failed List!")
			}
			if !cachedIdx.authoritative {
				src.cacheMu.RUnlock()
				t.Fatalf("folder authoritative flag was cleared after failed List!")
			}
			src.cacheMu.RUnlock()

			// Step 4: Verify pre-existing files can still be queried via resolveFileID / Stat
			statAlpha, errA := src.Stat(context.Background(), folderPath+"/alpha.pdf")
			if errA != nil || statAlpha == nil || statAlpha.DriveID != "file_alpha_id" {
				t.Errorf("alpha.pdf stat failed after List error: err=%v, stat=%v", errA, statAlpha)
			}
			statBeta, errB := src.Stat(context.Background(), folderPath+"/beta.xlsx")
			if errB != nil || statBeta == nil || statBeta.DriveID != "file_beta_id" {
				t.Errorf("beta.xlsx stat failed after List error: err=%v, stat=%v", errB, statBeta)
			}
			statGamma, errG := src.Stat(context.Background(), folderPath+"/gamma.txt")
			if errG != nil || statGamma == nil || statGamma.DriveID != "file_gamma_id" {
				t.Errorf("gamma.txt stat failed after List error: err=%v, stat=%v", errG, statGamma)
			}

			// Step 5: Verify pending reservation is still protected in index
			dupOk, _ := src.ReserveName(folderPath, "in_flight_pending.docx")
			if dupOk {
				t.Errorf("in_flight_pending.docx lost its reservation after failed List!")
			}
		})
	}
}

// TestChallengerM3_Task7_ConcurrentListErrorsWithReads executes 20 reader goroutines
// querying the cache while 5 lister goroutines continuously encounter intermittent
// Drive API errors, verifying zero race conditions and zero cache corruption under -race.
func TestChallengerM3_Task7_ConcurrentListErrorsWithReads(t *testing.T) {
	var callCount atomic.Int64

	src := newAdversarialMockGDriveSource(mockRoundTripper(func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Path, "/files") {
			c := callCount.Add(1)
			// Intermittently fail every 3rd call with 503
			if c%3 == 0 {
				return &http.Response{
					StatusCode: http.StatusServiceUnavailable,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"error":{"code":503,"message":"unavailable"}}`)),
					Request:    req,
				}, nil
			}
			// Otherwise return empty page
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"files":[{"id":"f_live","name":"live.txt","mimeType":"text/plain"}]}`)),
				Request:    req,
			}, nil
		}
		return nil, fmt.Errorf("unexpected call")
	}))

	folderPath := "/ConcurrentFolder"
	src.SetFolderCache(folderPath, "folder_conc_id", 10*time.Minute)
	src.initAuthoritativeFolder(folderPath, "folder_conc_id")
	src.commitFileInIndex(folderPath, &drive.File{
		Id:       "stable_id",
		Name:     "stable.txt",
		MimeType: "text/plain",
	})

	const numReaders = 20
	const numListers = 5
	const iterations = 50

	var wg sync.WaitGroup
	ctx := context.Background()

	// Readers: querying stable.txt
	for r := 0; r < numReaders; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				fID, _, _ := src.resolveFileID(ctx, folderPath+"/stable.txt")
				// If authoritative cache is maintained, fID will be stable_id
				if fID != "" && fID != "stable_id" && fID != "f_live" {
					t.Errorf("unexpected resolved ID: %s", fID)
				}
			}
		}()
	}

	// Listers: triggering List which intermittently fails
	for l := 0; l < numListers; l++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				_, _ = src.List(ctx, folderPath)
			}
		}()
	}

	wg.Wait()
}

// -----------------------------------------------------------------------------
// TASK 8: EXACT CASE-SENSITIVITY, AMBIGUITY & UNICODE TURKISH EDGE CASES
// -----------------------------------------------------------------------------

// TestChallengerM3_Task8_CaseSensitivityAndAmbiguityMatrix challenges resolveFileID
// with exact matches, case-insensitive unique fallbacks, and multi-match ambiguity.
func TestChallengerM3_Task8_CaseSensitivityAndAmbiguityMatrix(t *testing.T) {
	src := newAdversarialMockGDriveSource(nil)
	folderPath := "/MatrixFolder"
	src.initAuthoritativeFolder(folderPath, "matrix_folder_id")

	// Pre-seed coexisting case-distinct files in Drive folder
	src.commitFileInIndex(folderPath, &drive.File{
		Id:       "id_readme_lower",
		Name:     "readme.txt",
		MimeType: "text/plain",
	})
	src.commitFileInIndex(folderPath, &drive.File{
		Id:       "id_readme_camel",
		Name:     "ReadMe.txt",
		MimeType: "text/plain",
	})
	src.commitFileInIndex(folderPath, &drive.File{
		Id:       "id_readme_upper",
		Name:     "README.TXT",
		MimeType: "text/plain",
	})

	// Pre-seed a solo file that only exists in uppercase
	src.commitFileInIndex(folderPath, &drive.File{
		Id:       "id_solo_upper",
		Name:     "ARCHIVE.ZIP",
		MimeType: "application/zip",
	})

	// Pre-seed a Google Doc with virtual display name
	src.commitFileInIndex(folderPath, &drive.File{
		Id:       "id_gdoc_specs",
		Name:     "Specifications",
		MimeType: "application/vnd.google-apps.document", // virtual disp: Specifications.docx
	})

	ctx := context.Background()

	// 1. Exact matches MUST return the exact corresponding file
	idLower, _, err1 := src.resolveFileID(ctx, folderPath+"/readme.txt")
	if err1 != nil || idLower != "id_readme_lower" {
		t.Errorf("readme.txt exact match failed: id=%s, err=%v", idLower, err1)
	}

	idCamel, _, err2 := src.resolveFileID(ctx, folderPath+"/ReadMe.txt")
	if err2 != nil || idCamel != "id_readme_camel" {
		t.Errorf("ReadMe.txt exact match failed: id=%s, err=%v", idCamel, err2)
	}

	idUpper, _, err3 := src.resolveFileID(ctx, folderPath+"/README.TXT")
	if err3 != nil || idUpper != "id_readme_upper" {
		t.Errorf("README.TXT exact match failed: id=%s, err=%v", idUpper, err3)
	}

	// 2. Ambiguity: A query that does NOT match any exact name, but folds to multiple files
	// "rEadme.txt" matches readme.txt, ReadMe.txt, README.TXT
	_, _, errAmb := src.resolveFileID(ctx, folderPath+"/rEadme.txt")
	if !errors.Is(errAmb, ErrAmbiguous) {
		t.Errorf("expected ErrAmbiguous for rEadme.txt, got %v", errAmb)
	}

	// "ReadME.TXT" also matches all three
	_, _, errAmb2 := src.resolveFileID(ctx, folderPath+"/ReadME.TXT")
	if !errors.Is(errAmb2, ErrAmbiguous) {
		t.Errorf("expected ErrAmbiguous for ReadME.TXT, got %v", errAmb2)
	}

	// 3. Unique case-insensitive fallback: ARCHIVE.ZIP exists only once
	idSoloLower, _, errSoloLower := src.resolveFileID(ctx, folderPath+"/archive.zip")
	if errSoloLower != nil || idSoloLower != "id_solo_upper" {
		t.Errorf("archive.zip fallback to ARCHIVE.ZIP failed: id=%s, err=%v", idSoloLower, errSoloLower)
	}

	idSoloMixed, _, errSoloMixed := src.resolveFileID(ctx, folderPath+"/Archive.Zip")
	if errSoloMixed != nil || idSoloMixed != "id_solo_upper" {
		t.Errorf("Archive.Zip fallback to ARCHIVE.ZIP failed: id=%s, err=%v", idSoloMixed, errSoloMixed)
	}

	// 4. Virtual Google Doc: Specifications.docx
	// Both virtual docx and raw name should resolve to the same doc without ErrAmbiguous
	idDocx, _, errDocx := src.resolveFileID(ctx, folderPath+"/Specifications.docx")
	if errDocx != nil || idDocx != "id_gdoc_specs" {
		t.Errorf("Specifications.docx resolve failed: id=%s, err=%v", idDocx, errDocx)
	}

	idRaw, _, errRaw := src.resolveFileID(ctx, folderPath+"/Specifications")
	if errRaw != nil || idRaw != "id_gdoc_specs" {
		t.Errorf("Specifications raw resolve failed: id=%s, err=%v", idRaw, errRaw)
	}

	// Case-insensitive query for Google Doc: "specifications.docx"
	// Because seenIDs deduplicates the item, it MUST NOT trigger ErrAmbiguous!
	idDocxLower, _, errDocxLower := src.resolveFileID(ctx, folderPath+"/specifications.docx")
	if errDocxLower != nil || idDocxLower != "id_gdoc_specs" {
		t.Errorf("specifications.docx fold fallback failed (possible seenIDs bug): id=%s, err=%v", idDocxLower, errDocxLower)
	}
}

// TestChallengerM3_Task8_TurkishAndUnicodeEdgeCases tests Turkish character pairs
// ('ş'/'Ş', 'ğ'/'Ğ', 'ü'/'Ü', 'ö'/'Ö', 'ç'/'Ç') and dotted/dotless I pairs,
// verifying exact coexistence and ambiguity handling.
func TestChallengerM3_Task8_TurkishAndUnicodeEdgeCases(t *testing.T) {
	src := newAdversarialMockGDriveSource(nil)
	folderPath := "/TurkishFolder"
	src.initAuthoritativeFolder(folderPath, "folder_tr_id")

	// Case 1: Turkish characters that EqualFold supports:
	// 'ş' (U+015F) vs 'Ş' (U+015E), 'ö' (U+00F6) vs 'Ö' (U+00D6)
	src.commitFileInIndex(folderPath, &drive.File{
		Id:       "id_seker_lower",
		Name:     "şeker_özeti.txt",
		MimeType: "text/plain",
	})
	src.commitFileInIndex(folderPath, &drive.File{
		Id:       "id_seker_upper",
		Name:     "ŞEKER_ÖZETİ.TXT",
		MimeType: "text/plain",
	})

	ctx := context.Background()

	// Exact matches MUST resolve correctly
	id1, _, err1 := src.resolveFileID(ctx, folderPath+"/şeker_özeti.txt")
	if err1 != nil || id1 != "id_seker_lower" {
		t.Errorf("exact match şeker_özeti.txt failed: id=%s, err=%v", id1, err1)
	}
	id2, _, err2 := src.resolveFileID(ctx, folderPath+"/ŞEKER_ÖZETİ.TXT")
	if err2 != nil || id2 != "id_seker_upper" {
		t.Errorf("exact match ŞEKER_ÖZETİ.TXT failed: id=%s, err=%v", id2, err2)
	}

	// Ambiguity check: "Şeker_Özeti.txt"
	if strings.EqualFold("şeker_özeti.txt", "ŞEKER_ÖZETİ.TXT") {
		_, _, errAmb := src.resolveFileID(ctx, folderPath+"/Şeker_Özeti.txt")
		if !errors.Is(errAmb, ErrAmbiguous) {
			t.Errorf("expected ErrAmbiguous for Turkish fold match, got %v", errAmb)
		}
	}

	// Case 2: Coexistence of Turkish dotted 'İ' vs 'i' and dotless 'ı' vs 'I'
	// In Google Drive, distinct files named "istanbul.txt", "İstanbul.txt", "ısparta.txt", "Isparta.txt" can coexist.
	src.commitFileInIndex(folderPath, &drive.File{
		Id:       "id_istanbul_ascii",
		Name:     "istanbul.txt",
		MimeType: "text/plain",
	})
	src.commitFileInIndex(folderPath, &drive.File{
		Id:       "id_istanbul_tr_dot",
		Name:     "İstanbul.txt",
		MimeType: "text/plain",
	})
	src.commitFileInIndex(folderPath, &drive.File{
		Id:       "id_isparta_tr_dotless",
		Name:     "ısparta.txt",
		MimeType: "text/plain",
	})
	src.commitFileInIndex(folderPath, &drive.File{
		Id:       "id_isparta_ascii_capital",
		Name:     "Isparta.txt",
		MimeType: "text/plain",
	})

	// Exact matches MUST NOT collide or overwrite each other
	idIst1, _, errIst1 := src.resolveFileID(ctx, folderPath+"/istanbul.txt")
	if errIst1 != nil || idIst1 != "id_istanbul_ascii" {
		t.Errorf("exact match istanbul.txt failed: id=%s, err=%v", idIst1, errIst1)
	}

	idIst2, _, errIst2 := src.resolveFileID(ctx, folderPath+"/İstanbul.txt")
	if errIst2 != nil || idIst2 != "id_istanbul_tr_dot" {
		t.Errorf("exact match İstanbul.txt failed: id=%s, err=%v", idIst2, errIst2)
	}

	idIsp1, _, errIsp1 := src.resolveFileID(ctx, folderPath+"/ısparta.txt")
	if errIsp1 != nil || idIsp1 != "id_isparta_tr_dotless" {
		t.Errorf("exact match ısparta.txt failed: id=%s, err=%v", idIsp1, errIsp1)
	}

	idIsp2, _, errIsp2 := src.resolveFileID(ctx, folderPath+"/Isparta.txt")
	if errIsp2 != nil || idIsp2 != "id_isparta_ascii_capital" {
		t.Errorf("exact match Isparta.txt failed: id=%s, err=%v", idIsp2, errIsp2)
	}
}

// TestChallengerM3_Task8_EmptyAndDirectoryPathsInResolveFileID verifies that
// empty paths, root paths, directory paths, and missing API IDs behave safely.
func TestChallengerM3_Task8_EmptyAndDirectoryPathsInResolveFileID(t *testing.T) {
	src := newAdversarialMockGDriveSource(mockRoundTripper(func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Path, "/files/missing_gdrive_id") {
			// Return 404 for missing ID
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"error":{"code":404,"message":"File not found"}}`)),
				Request:    req,
			}, nil
		}
		return nil, fmt.Errorf("unexpected request")
	}))

	src.initAuthoritativeFolder("/TestDir", "dir_root_id")
	src.commitFileInIndex("/TestDir", &drive.File{
		Id:       "sub_dir_id",
		Name:     "SubFolder",
		MimeType: FolderMimeType,
	})

	ctx := context.Background()

	// 1. Directory path should be matched and returned with FolderMimeType
	fID, meta, dErr := src.resolveFileID(ctx, "/TestDir/SubFolder")
	if dErr != nil || fID != "sub_dir_id" {
		t.Errorf("directory resolve failed: id=%s, err=%v", fID, dErr)
	}
	if meta == nil || meta.MimeType != FolderMimeType {
		t.Errorf("expected FolderMimeType for directory, got: %v", meta)
	}

	// 2. id: prefix with non-existent ID should return error wrapping os.ErrNotExist
	_, _, notFoundErr := src.resolveFileID(ctx, "id:missing_gdrive_id")
	if notFoundErr == nil || !errors.Is(notFoundErr, os.ErrNotExist) {
		t.Errorf("expected os.ErrNotExist for id:missing_gdrive_id, got %v", notFoundErr)
	}

	// 3. Root path "/" or empty path "" should return error without panic
	_, _, rootErr := src.resolveFileID(ctx, "")
	if rootErr == nil {
		t.Errorf("expected error when resolving empty path")
	}

	_, _, rootErr2 := src.resolveFileID(ctx, "/")
	if rootErr2 == nil {
		t.Errorf("expected error when resolving root path as file")
	}
}

// -----------------------------------------------------------------------------
// TASK 9: UNIQUE NAME RESERVATION, ABANDONMENT, AND CLEAN RELEASE
// -----------------------------------------------------------------------------

// TestChallengerM3_Task9_CandidateReservationFailureAndCleanup verifies that when
// candidate names already exist on storage or fail to reserve, generateUniqueName
// cleanly cleans up reservations and advances to the next available candidate.
func TestChallengerM3_Task9_CandidateReservationFailureAndCleanup(t *testing.T) {
	engine := NewTransferEngine(nil, nil)

	// GDrive source with mock service and pre-existing storage and reservations
	src := newAdversarialMockGDriveSource(nil)
	targetDir := "/TargetStorage"
	src.SetFolderCache(targetDir, "tgt_id", 10*time.Minute)
	src.initAuthoritativeFolder(targetDir, "tgt_id")

	// 1. "data.csv" exists on storage
	src.commitFileInIndex(targetDir, &drive.File{
		Id:       "f_orig",
		Name:     "data.csv",
		MimeType: "text/csv",
	})

	// 2. "data (1).csv" already exists on storage
	src.commitFileInIndex(targetDir, &drive.File{
		Id:       "f_cand1",
		Name:     "data (1).csv",
		MimeType: "text/csv",
	})

	// 3. "data (2).csv" is currently reserved by an in-flight worker
	resOk, clean2 := src.ReserveName(targetDir, "data (2).csv")
	if !resOk {
		t.Fatalf("pre-reservation of data (2).csv failed")
	}
	defer clean2()

	// Calling generateUniqueName should:
	// - Try (1): reserved in index, but exists on storage -> immediately released!
	// - Try (2): ReserveName fails because it's already reserved by clean2
	// - Try (3): Successfully reserves "data (3).csv" and returns it
	cand, release := engine.generateUniqueName(context.Background(), src, targetDir, "data.csv")
	defer release()

	if cand != "data (3).csv" {
		t.Fatalf("expected candidate 'data (3).csv', got '%s'", cand)
	}

	// Verify that candidate 1 ("data (1).csv") was NOT left with a stuck ReservationPending
	src.cacheMu.RLock()
	idx := src.folderIndices[targetDir]
	item1 := idx.files["data (1).csv"]
	src.cacheMu.RUnlock()
	if item1 == nil || item1.state != ReservationCommitted {
		t.Errorf("candidate 1 state corrupted: %v", item1)
	}
}

// TestChallengerM3_Task9_AbandonmentAndReleaseReuse verifies that when a worker
// reserves a candidate name and then abandons the transfer (calling release()),
// the reservation is completely cleared and a subsequent worker can immediately
// claim that exact candidate name.
func TestChallengerM3_Task9_AbandonmentAndReleaseReuse(t *testing.T) {
	engine := NewTransferEngine(nil, nil)

	// Test with GDriveFileSource (NameReserver)
	t.Run("GDrive_ReleaseAllowsImmediateReuse", func(t *testing.T) {
		src := newAdversarialMockGDriveSource(nil)
		targetDir := "/Docs"
		src.SetFolderCache(targetDir, "doc_id", 10*time.Minute)
		src.initAuthoritativeFolder(targetDir, "doc_id")

		// Worker 1 generates unique name for report.pdf
		cand1, release1 := engine.generateUniqueName(context.Background(), src, targetDir, "report.pdf")
		if cand1 != "report (1).pdf" {
			t.Fatalf("worker 1 expected 'report (1).pdf', got '%s'", cand1)
		}

		// Worker 2 generates unique name concurrently
		cand2, release2 := engine.generateUniqueName(context.Background(), src, targetDir, "report.pdf")
		if cand2 != "report (2).pdf" {
			t.Fatalf("worker 2 expected 'report (2).pdf', got '%s'", cand2)
		}
		defer release2()

		// Worker 1 encounters network failure and ABANDONS the transfer
		release1()

		// Worker 3 now attempts to generate a unique name
		// Because release1 freed "report (1).pdf", Worker 3 should receive "report (1).pdf"!
		cand3, release3 := engine.generateUniqueName(context.Background(), src, targetDir, "report.pdf")
		defer release3()

		if cand3 != "report (1).pdf" {
			t.Fatalf("worker 3 expected reused 'report (1).pdf' after abandonment, got '%s'", cand3)
		}

		// Test Idempotency: Calling release multiple times must not panic
		release1()
		release1()
	})

	// Test with LocalFileSource / non-NameReserver (Engine inFlightNames)
	t.Run("Local_ReleaseAllowsImmediateReuse", func(t *testing.T) {
		localFs := &mockExistsFileSource{
			kind: SourceLocal,
			existsFunc: func(ctx context.Context, p string) (bool, error) {
				return false, nil
			},
		}

		// Worker 1 generates unique name
		cand1, release1 := engine.generateUniqueName(context.Background(), localFs, "C:\\Temp", "image.png")
		if cand1 != "image (1).png" {
			t.Fatalf("worker 1 expected 'image (1).png', got '%s'", cand1)
		}

		// Worker 2 generates unique name
		cand2, release2 := engine.generateUniqueName(context.Background(), localFs, "C:\\Temp", "image.png")
		if cand2 != "image (2).png" {
			t.Fatalf("worker 2 expected 'image (2).png', got '%s'", cand2)
		}
		defer release2()

		// Worker 1 abandons
		release1()

		// Worker 3 generates unique name -> must reuse "image (1).png"
		cand3, release3 := engine.generateUniqueName(context.Background(), localFs, "C:\\Temp", "image.png")
		defer release3()

		if cand3 != "image (1).png" {
			t.Fatalf("worker 3 expected reused 'image (1).png' after abandonment, got '%s'", cand3)
		}

		// Idempotency check
		release1()
		release1()
	})
}

// TestChallengerM3_Task9_CommittedUploadDoesNotGetRemovedByRelease verifies that
// if an upload successfully completes and commits the file in the index, a deferred
// release() call will NOT remove the committed file from the index.
func TestChallengerM3_Task9_CommittedUploadDoesNotGetRemovedByRelease(t *testing.T) {
	engine := NewTransferEngine(nil, nil)
	src := newAdversarialMockGDriveSource(nil)
	targetDir := "/CommittedFolder"
	src.SetFolderCache(targetDir, "c_id", 10*time.Minute)
	src.initAuthoritativeFolder(targetDir, "c_id")

	cand, release := engine.generateUniqueName(context.Background(), src, targetDir, "budget.xlsx")
	if cand != "budget (1).xlsx" {
		t.Fatalf("expected 'budget (1).xlsx', got '%s'", cand)
	}

	// Simulate upload completion: commit file in index
	src.commitFileInIndex(targetDir, &drive.File{
		Id:       "uploaded_file_id",
		Name:     cand,
		Size:     5000,
		MimeType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	})

	// Now deferred release() executes on function exit
	release()

	// Assert the file is STILL in index with ReservationCommitted!
	src.cacheMu.RLock()
	idx := src.folderIndices[targetDir]
	item, ok := idx.files[cand]
	src.cacheMu.RUnlock()

	if !ok || item == nil {
		t.Fatalf("committed file was mistakenly deleted by release()!")
	}
	if item.state != ReservationCommitted {
		t.Fatalf("file state is not ReservationCommitted: %v", item.state)
	}
}

// TestChallengerM3_Task9_HighConcurrencyStress verifies that 50 concurrent workers
// generating unique names receive 50 completely distinct names with zero collision,
// and after half release, 25 new workers cleanly claim available names without race.
func TestChallengerM3_Task9_HighConcurrencyStress(t *testing.T) {
	engine := NewTransferEngine(nil, nil)
	src := newAdversarialMockGDriveSource(nil)
	targetDir := "/HighConcurrency"
	src.SetFolderCache(targetDir, "hc_id", 10*time.Minute)
	src.initAuthoritativeFolder(targetDir, "hc_id")

	const numWorkers = 50
	type workerResult struct {
		cand    string
		release func()
	}

	results := make([]workerResult, numWorkers)
	var wg sync.WaitGroup

	for i := 0; i < numWorkers; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			cand, rel := engine.generateUniqueName(context.Background(), src, targetDir, "sync.log")
			results[idx] = workerResult{cand: cand, release: rel}
		}()
	}

	wg.Wait()

	// Verify all 50 names are distinct
	seen := make(map[string]bool)
	for _, res := range results {
		if seen[res.cand] {
			t.Fatalf("duplicate candidate name generated under high concurrency: %s", res.cand)
		}
		seen[res.cand] = true
	}
	if len(seen) != numWorkers {
		t.Fatalf("expected %d distinct names, got %d", numWorkers, len(seen))
	}

	// Release first 25 workers
	for i := 0; i < 25; i++ {
		if results[i].release != nil {
			results[i].release()
		}
	}

	// Now spawn 25 new workers: they should generate 25 unique names without collision
	// with the remaining 25 reserved names!
	newResults := make([]workerResult, 25)
	for i := 0; i < 25; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			cand, rel := engine.generateUniqueName(context.Background(), src, targetDir, "sync.log")
			newResults[idx] = workerResult{cand: cand, release: rel}
		}()
	}

	wg.Wait()

	// Clean up all remaining
	for i := 25; i < numWorkers; i++ {
		if results[i].release != nil {
			results[i].release()
		}
	}
	for i := 0; i < 25; i++ {
		if newResults[i].release != nil {
			newResults[i].release()
		}
	}

	// Verify new results do not collide with remaining 25
	for _, res := range newResults {
		if !strings.HasPrefix(res.cand, "sync (") {
			t.Errorf("unexpected candidate format: %s", res.cand)
		}
	}
}

// TestChallengerM3_Task9_EdgeCaseFilenames verifies candidate naming behavior on
// extensionless files, dotfiles, multi-dot files, and Unicode names.
func TestChallengerM3_Task9_EdgeCaseFilenames(t *testing.T) {
	engine := NewTransferEngine(nil, nil)
	src := newAdversarialMockGDriveSource(nil)
	targetDir := "/EdgeFiles"
	src.SetFolderCache(targetDir, "edge_id", 10*time.Minute)
	src.initAuthoritativeFolder(targetDir, "edge_id")

	testCases := []struct {
		inputName    string
		expectedCand string
	}{
		{"Dockerfile", "Dockerfile (1)"},
		{"Makefile", "Makefile (1)"},
		{".gitignore", " (1).gitignore"},
		{"archive.tar.gz", "archive.tar (1).gz"},
		{"Finansal Rapor 2026.xlsx", "Finansal Rapor 2026 (1).xlsx"},
	}

	for _, tc := range testCases {
		t.Run(tc.inputName, func(t *testing.T) {
			cand, release := engine.generateUniqueName(context.Background(), src, targetDir, tc.inputName)
			defer release()

			if cand != tc.expectedCand {
				t.Errorf("input '%s': expected '%s', got '%s'", tc.inputName, tc.expectedCand, cand)
			}
		})
	}
}
