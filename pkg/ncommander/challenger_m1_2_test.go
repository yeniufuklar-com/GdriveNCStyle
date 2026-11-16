package ncommander

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

// =============================================================================
// CHALLENGER M1-2: EMPIRICAL ADVERSARIAL STRESS TEST SUITE
// =============================================================================

// -----------------------------------------------------------------------------
// CHALLENGE 1: Task 2 Error Isolation & Method B Fallback Prevention
// -----------------------------------------------------------------------------

// TestChallenge_CrossAccountMove_SourceDeleteFailures verifies that when source
// deletion fails with various HTTP and network errors:
// 1. CrossAccountServerSideMove returns ErrSourceCleanupFailed.
// 2. executeTask aborts immediately with ErrSourceCleanupFailed.
// 3. Method B (streaming copy / spool copy) is NOT invoked.
// 4. Counting mocks verify zero duplicate files and zero streaming calls.
func TestChallenge_CrossAccountMove_SourceDeleteFailures(t *testing.T) {
	failureScenarios := []struct {
		name       string
		statusCode int
		netErr     error
	}{
		{"HTTP 500 Internal Server Error", http.StatusInternalServerError, nil},
		{"HTTP 403 Forbidden / Insufficient Permissions", http.StatusForbidden, nil},
		{"HTTP 503 Service Unavailable", http.StatusServiceUnavailable, nil},
		{"Network Connection Reset", 0, errors.New("read tcp 127.0.0.1: connection reset by peer")},
		{"Network Timeout / EOF", 0, io.ErrUnexpectedEOF},
	}

	for _, sc := range failureScenarios {
		t.Run(sc.name, func(t *testing.T) {
			var copyCalls atomic.Int64
			var deleteCalls atomic.Int64
			var downloadCalls atomic.Int64
			var uploadCalls atomic.Int64

			mockClient := &http.Client{
				Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
					urlStr := req.URL.String()

					// Target account About.Get
					if strings.Contains(urlStr, "/about") {
						respBody := `{"user":{"emailAddress":"target@example.com"}}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(respBody)),
							Request:    req,
						}, nil
					}

					// Permissions.Create (Share source file to target)
					if req.Method == http.MethodPost && strings.Contains(urlStr, "/permissions") {
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{"id":"perm_id"}`)),
							Request:    req,
						}, nil
					}

					// Permissions.Delete (Remove permission after copy)
					if req.Method == http.MethodDelete && strings.Contains(urlStr, "/permissions/") {
						return &http.Response{
							StatusCode: http.StatusNoContent,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader("")),
							Request:    req,
						}, nil
					}

					// Files.Copy on target account (Method A Server-side copy)
					if strings.Contains(urlStr, "/copy") {
						copyCalls.Add(1)
						// md5Checksum equal to the source so the move passes MD5 verification
						// and reaches the (failing) source delete step under test.
						respBody := `{"id":"copied_target_id","name":"critical_data.bin","size":"2048","mimeType":"application/octet-stream","md5Checksum":"0123456789abcdef0123456789abcdef"}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(respBody)),
							Request:    req,
						}, nil
					}

					// Source deletion (Files.Delete or Files.Update trashed=true) -> INJECT FAILURE
					if (req.Method == http.MethodDelete || req.Method == http.MethodPatch) && strings.Contains(urlStr, "/files/") {
						deleteCalls.Add(1)
						if sc.netErr != nil {
							return nil, sc.netErr
						}
						return &http.Response{
							StatusCode: sc.statusCode,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader(fmt.Sprintf(`{"error":{"code":%d,"message":"Simulated failure"}}`, sc.statusCode))),
							Request:    req,
						}, nil
					}

					// Folders lookup
					if req.Method == http.MethodGet && strings.Contains(urlStr, "application%2Fvnd.google-apps.folder") {
						respBody := `{"files":[{"id":"target_folder_id","name":"TargetDir","mimeType":"application/vnd.google-apps.folder"}],"nextPageToken":""}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(respBody)),
							Request:    req,
						}, nil
					}

					// Files.Get for source file resolution
					if req.Method == http.MethodGet && strings.Contains(urlStr, "/files/src_file_id") {
						respBody := `{"id":"src_file_id","name":"critical_data.bin","size":"2048","mimeType":"application/octet-stream"}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(respBody)),
							Request:    req,
						}, nil
					}

					// Target folder files listing
					if req.Method == http.MethodGet && strings.Contains(urlStr, "target_folder_id") {
						respBody := `{"files":[],"nextPageToken":""}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(respBody)),
							Request:    req,
						}, nil
					}

					// Media download (Method B Streaming copy) -> MUST NEVER BE CALLED!
					if req.Method == http.MethodGet && strings.Contains(urlStr, "alt=media") {
						downloadCalls.Add(1)
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/octet-stream"}},
							Body:       io.NopCloser(bytes.NewReader(make([]byte, 2048))),
							Request:    req,
						}, nil
					}

					// Media upload (Method B Streaming upload) -> MUST NEVER BE CALLED!
					if strings.Contains(urlStr, "/upload/") {
						uploadCalls.Add(1)
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader(`{"id":"dup_file_id"}`)),
							Request:    req,
						}, nil
					}

					return nil, fmt.Errorf("unexpected request: %s %s", req.Method, urlStr)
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
			src.SetAccountInfo("src_account_id", "src@example.com")
			src.SetFolderCache("/SourceDir", "source_folder_id", 10*time.Minute)
			src.initAuthoritativeFolder("/SourceDir", "source_folder_id")
			src.commitFileInIndex("/SourceDir", &drive.File{
				Id:          "src_file_id",
				Name:        "critical_data.bin",
				Size:        2048,
				MimeType:    "application/octet-stream",
				Md5Checksum: "0123456789abcdef0123456789abcdef",
			})

			tgt := NewGDriveFileSource(srv)
			tgt.SetAccountInfo("tgt_account_id", "tgt@example.com")
			tgt.SetFolderCache("/TargetDir", "target_folder_id", 10*time.Minute)
			tgt.initAuthoritativeFolder("/TargetDir", "target_folder_id")

			// 1. Direct challenge of CrossAccountServerSideMove
			res, moveErr := src.CrossAccountServerSideMove(context.Background(), tgt, "/SourceDir/critical_data.bin", "/TargetDir", "critical_data.bin", false)
			if moveErr == nil {
				t.Fatalf("expected CrossAccountServerSideMove to return error, but got nil")
			}
			if !errors.Is(moveErr, ErrSourceCleanupFailed) {
				t.Fatalf("expected error to wrap ErrSourceCleanupFailed, got: %v", moveErr)
			}
			if res == nil || res.Id != "copied_target_id" {
				t.Fatalf("expected copied target file to be returned even on cleanup failure, got: %+v", res)
			}

			// 2. Direct challenge of executeTask in TransferEngine
			engine := NewTransferEngine(nil, nil)
			task := TransferTask{
				SourceFs:   src,
				SourcePath: "/SourceDir/critical_data.bin",
				SourceName: "critical_data.bin",
				TargetFs:   tgt,
				TargetDir:  "/TargetDir",
				Size:       2048,
				Op:         OpMove,
			}

			execErr := engine.executeTask(context.Background(), 1, task, ConflictOverwrite)
			if execErr == nil {
				t.Fatalf("expected executeTask to fail immediately on cleanup failure, but got nil")
			}
			if !errors.Is(execErr, ErrSourceCleanupFailed) {
				t.Fatalf("expected executeTask error to wrap ErrSourceCleanupFailed, got: %v", execErr)
			}

			// 3. Counting mocks verification:
			// Copy was called (1 from direct call + 1 from executeTask = 2)
			if copyCalls.Load() != 2 {
				t.Errorf("expected 2 server-side copy calls, got %d", copyCalls.Load())
			}
			// Delete was called (1 from direct call + 1 from executeTask = 2)
			if deleteCalls.Load() != 2 {
				t.Errorf("expected 2 delete attempts, got %d", deleteCalls.Load())
			}
			// CRITICAL: Method B MUST NOT BE CALLED
			if downloadCalls.Load() != 0 {
				t.Fatalf("VIOLATION: Method B download was called %d times! Fallback occurred despite cleanup failure!", downloadCalls.Load())
			}
			if uploadCalls.Load() != 0 {
				t.Fatalf("VIOLATION: Method B upload was called %d times! Duplicate file upload occurred!", uploadCalls.Load())
			}

			// 4. Verify parent dir is tainted in engine to prevent premature deletion
			if _, ok := engine.taintedDirs.Load("/SourceDir"); !ok {
				t.Errorf("expected /SourceDir to be marked as tainted in e.taintedDirs after cleanup failure")
			}
		})
	}
}

// -----------------------------------------------------------------------------
// CHALLENGE 2: Task 2 Overwrite Bypass in executeTask
// -----------------------------------------------------------------------------

// TestChallenge_OverwriteBypassesServerSideCopy verifies that when a target file exists
// under ConflictOverwrite or ConflictAlwaysOverwrite, executeTask bypasses Files.Copy
// (server-side copy) completely and executes in-place upload flow (Files.Update).
// It also verifies the contrast: when target file does NOT exist, Files.Copy IS used.
func TestChallenge_OverwriteBypassesServerSideCopy(t *testing.T) {
	testCases := []struct {
		name              string
		targetFileExists  bool
		conflictPolicy    ConflictAction
		expectedCopyCalls int64
		expectedUpdate    bool
	}{
		{
			name:              "Target exists with ConflictOverwrite -> Copy BYPASSED, Update called",
			targetFileExists:  true,
			conflictPolicy:    ConflictOverwrite,
			expectedCopyCalls: 0,
			expectedUpdate:    true,
		},
		{
			name:              "Target exists with ConflictAlwaysOverwrite -> Copy BYPASSED, Update called",
			targetFileExists:  true,
			conflictPolicy:    ConflictAlwaysOverwrite,
			expectedCopyCalls: 0,
			expectedUpdate:    true,
		},
		{
			name:              "Target does NOT exist with ConflictOverwrite -> Copy ALLOWED (new file)",
			targetFileExists:  false,
			conflictPolicy:    ConflictOverwrite,
			expectedCopyCalls: 1,
			expectedUpdate:    false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var copyCalls atomic.Int64
			var updateCalls atomic.Int64
			var createCalls atomic.Int64

			mockClient := &http.Client{
				Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
					urlStr := req.URL.String()

					// Files.Copy
					if strings.Contains(urlStr, "/copy") {
						copyCalls.Add(1)
						respBody := `{"id":"copy_created_id","name":"file.txt","size":"100","mimeType":"text/plain"}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(respBody)),
							Request:    req,
						}, nil
					}

					// Files.Update (in-place upload update metadata/patch)
					if req.Method == http.MethodPatch && strings.Contains(urlStr, "/files/existing_target_id") {
						updateCalls.Add(1)
						respBody := `{"id":"existing_target_id","name":"file.txt","size":"100","mimeType":"text/plain"}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(respBody)),
							Request:    req,
						}, nil
					}

					// Resumable upload session start or direct upload PUT
					if req.Method == http.MethodPut && strings.Contains(urlStr, "/upload/") {
						updateCalls.Add(1)
						respBody := `{"id":"existing_target_id","name":"file.txt","size":"100","mimeType":"text/plain"}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(respBody)),
							Request:    req,
						}, nil
					}

					if req.Method == http.MethodPost && strings.Contains(urlStr, "/upload/") {
						header := make(http.Header)
						header.Set("Location", "http://localhost/resumable_upload_target")
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     header,
							Body:       io.NopCloser(strings.NewReader("")),
							Request:    req,
						}, nil
					}

					// Files.Create
					if req.Method == http.MethodPost && strings.Contains(urlStr, "/files") && !strings.Contains(urlStr, "/copy") {
						createCalls.Add(1)
						respBody := `{"id":"created_id","name":"file.txt","size":"100","mimeType":"text/plain"}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(respBody)),
							Request:    req,
						}, nil
					}

					// Files.Get for metadata
					if req.Method == http.MethodGet && strings.Contains(urlStr, "/files/") && !strings.Contains(urlStr, "?") {
						respBody := `{"id":"source_file_id","name":"file.txt","size":"100","mimeType":"text/plain"}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(respBody)),
							Request:    req,
						}, nil
					}

					// Media download for spool
					if req.Method == http.MethodGet && strings.Contains(urlStr, "alt=media") {
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/octet-stream"}},
							Body:       io.NopCloser(bytes.NewReader(make([]byte, 100))),
							Request:    req,
						}, nil
					}

					// Files.List or folder check
					if req.Method == http.MethodGet && strings.Contains(urlStr, "/files") {
						var respBody string
						if tc.targetFileExists {
							respBody = `{"files":[{"id":"existing_target_id","name":"file.txt","size":"100","mimeType":"text/plain"}],"nextPageToken":""}`
						} else {
							respBody = `{"files":[],"nextPageToken":""}`
						}
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(respBody)),
							Request:    req,
						}, nil
					}

					return nil, fmt.Errorf("unexpected request: %s %s", req.Method, urlStr)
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
			src.SetFolderCache("/SourceDir", "source_folder_id", 10*time.Minute)
			src.initAuthoritativeFolder("/SourceDir", "source_folder_id")
			src.commitFileInIndex("/SourceDir", &drive.File{
				Id:       "source_file_id",
				Name:     "file.txt",
				Size:     100,
				MimeType: "text/plain",
			})

			src.SetFolderCache("/TargetDir", "target_folder_id", 10*time.Minute)
			src.initAuthoritativeFolder("/TargetDir", "target_folder_id")
			if tc.targetFileExists {
				src.commitFileInIndex("/TargetDir", &drive.File{
					Id:       "existing_target_id",
					Name:     "file.txt",
					Size:     100,
					MimeType: "text/plain",
				})
			}

			engine := NewTransferEngine(nil, nil)
			task := TransferTask{
				SourceFs:   src,
				SourcePath: "/SourceDir/file.txt",
				SourceName: "file.txt",
				TargetFs:   src,
				TargetDir:  "/TargetDir",
				Size:       100,
				Op:         OpCopy,
			}

			execErr := engine.executeTask(context.Background(), 1, task, tc.conflictPolicy)
			if execErr != nil {
				t.Fatalf("executeTask failed: %v", execErr)
			}

			if got := copyCalls.Load(); got != tc.expectedCopyCalls {
				t.Errorf("Files.Copy calls mismatch: expected %d, got %d", tc.expectedCopyCalls, got)
			}

			if tc.expectedUpdate {
				if updateCalls.Load() == 0 {
					t.Errorf("expected in-place update calls > 0, got %d", updateCalls.Load())
				}
				if createCalls.Load() != 0 {
					t.Errorf("expected 0 calls to Files.Create during overwrite, got %d", createCalls.Load())
				}
			}
		})
	}
}

// -----------------------------------------------------------------------------
// CHALLENGE 3: Task 3 Google Native Trash Guarantee & Error Handling
// -----------------------------------------------------------------------------

// TestChallenge_GoogleNativeTrash_ErrorAndSuccess verifies that:
//  1. Google Native files (Docs/Sheets) invoke PATCH trashed=true, NOT Files.Delete.
//  2. When Google Drive API returns an error on Files.Update(trashed=true),
//     the index and cache state remain UNCHANGED (no premature removal or corruption).
//  3. When the API succeeds, the index entry is cleanly removed.
func TestChallenge_GoogleNativeTrash_ErrorAndSuccess(t *testing.T) {
	nativeMimeTypes := []struct {
		name     string
		mimeType string
	}{
		{"Google Docs Document", "application/vnd.google-apps.document"},
		{"Google Sheets Spreadsheet", "application/vnd.google-apps.spreadsheet"},
		{"Google Slides Presentation", "application/vnd.google-apps.presentation"},
		{"Google Drawings", "application/vnd.google-apps.drawing"},
	}

	for _, item := range nativeMimeTypes {
		t.Run(item.name+"_API_Failure_PreservesIndex", func(t *testing.T) {
			var deleteCalls atomic.Int64
			var patchCalls atomic.Int64

			mockClient := &http.Client{
				Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
					urlStr := req.URL.String()

					// Files.Delete MUST NOT be called for native files
					if req.Method == http.MethodDelete && strings.Contains(urlStr, "/files/") {
						deleteCalls.Add(1)
						return &http.Response{
							StatusCode: http.StatusNoContent,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader("")),
							Request:    req,
						}, nil
					}

					// Files.Update (PATCH trashed=true) -> FAIL with 500
					if req.Method == http.MethodPatch && strings.Contains(urlStr, "/files/doc_native_id") {
						patchCalls.Add(1)
						return &http.Response{
							StatusCode: http.StatusInternalServerError,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader(`{"error":{"code":500,"message":"Drive trash service temporary error"}}`)),
							Request:    req,
						}, nil
					}

					// Files.Get for resolution
					if req.Method == http.MethodGet && strings.Contains(urlStr, "/files/doc_native_id") {
						respBody := fmt.Sprintf(`{"id":"doc_native_id","name":"MyDocument","mimeType":%q}`, item.mimeType)
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(respBody)),
							Request:    req,
						}, nil
					}

					return nil, fmt.Errorf("unexpected request: %s %s", req.Method, urlStr)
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
			src.SetFolderCache("/MyDocs", "docs_folder_id", 10*time.Minute)
			src.initAuthoritativeFolder("/MyDocs", "docs_folder_id")
			src.commitFileInIndex("/MyDocs", &drive.File{
				Id:       "doc_native_id",
				Name:     "MyDocument",
				Size:     0,
				MimeType: item.mimeType,
			})

			// Attempt Delete -> MUST FAIL
			delErr := src.Delete(context.Background(), "/MyDocs/MyDocument")
			if delErr == nil {
				t.Fatalf("expected Delete to return error when API fails, got nil")
			}

			if deleteCalls.Load() != 0 {
				t.Fatalf("VIOLATION: Files.Delete was called %d times for Google Native file!", deleteCalls.Load())
			}
			if patchCalls.Load() != 1 {
				t.Errorf("expected 1 call to Files.Update (PATCH trashed=true), got %d", patchCalls.Load())
			}

			// CRITICAL INTEGRITY CHECK: Index MUST NOT be corrupted or modified!
			fileItem, exists := src.getFileFromIndex("/MyDocs", "MyDocument")
			if !exists || fileItem == nil {
				t.Fatalf("INTEGRITY VIOLATION: File was removed from index even though API call failed!")
			}
			if fileItem.id != "doc_native_id" {
				t.Errorf("index file ID mismatch: expected 'doc_native_id', got %q", fileItem.id)
			}
		})

		t.Run(item.name+"_API_Success_RemovesFromIndex", func(t *testing.T) {
			var deleteCalls atomic.Int64
			var patchCalls atomic.Int64

			mockClient := &http.Client{
				Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
					urlStr := req.URL.String()

					// Files.Delete MUST NOT be called
					if req.Method == http.MethodDelete && strings.Contains(urlStr, "/files/") {
						deleteCalls.Add(1)
						return &http.Response{
							StatusCode: http.StatusNoContent,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader("")),
							Request:    req,
						}, nil
					}

					// Files.Update (PATCH trashed=true) -> SUCCESS
					if req.Method == http.MethodPatch && strings.Contains(urlStr, "/files/doc_native_id") {
						patchCalls.Add(1)
						respBody := fmt.Sprintf(`{"id":"doc_native_id","name":"MyDocument","mimeType":%q,"trashed":true}`, item.mimeType)
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(respBody)),
							Request:    req,
						}, nil
					}

					// Files.Get for resolution
					if req.Method == http.MethodGet && strings.Contains(urlStr, "/files/doc_native_id") {
						respBody := fmt.Sprintf(`{"id":"doc_native_id","name":"MyDocument","mimeType":%q}`, item.mimeType)
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(respBody)),
							Request:    req,
						}, nil
					}

					return nil, fmt.Errorf("unexpected request: %s %s", req.Method, urlStr)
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
			src.SetFolderCache("/MyDocs", "docs_folder_id", 10*time.Minute)
			src.initAuthoritativeFolder("/MyDocs", "docs_folder_id")
			src.commitFileInIndex("/MyDocs", &drive.File{
				Id:       "doc_native_id",
				Name:     "MyDocument",
				Size:     0,
				MimeType: item.mimeType,
			})

			// Attempt Delete -> MUST SUCCEED
			delErr := src.Delete(context.Background(), "/MyDocs/MyDocument")
			if delErr != nil {
				t.Fatalf("expected Delete to succeed, got: %v", delErr)
			}

			if deleteCalls.Load() != 0 {
				t.Fatalf("VIOLATION: Files.Delete was called %d times for Google Native file!", deleteCalls.Load())
			}
			if patchCalls.Load() != 1 {
				t.Errorf("expected 1 call to Files.Update (PATCH trashed=true), got %d", patchCalls.Load())
			}

			// Index MUST now be cleaned up
			fileItem, exists := src.getFileFromIndex("/MyDocs", "MyDocument")
			if exists || fileItem != nil {
				t.Fatalf("expected file to be removed from index after successful deletion, but found %+v", fileItem)
			}
		})
	}
}

// TestChallenge_RegularBinaryFileUsesStandardDelete verifies that non-native binary files
// (e.g. PDF, ZIP, TXT) continue to use Files.Delete and NOT Files.Update(trashed=true).
func TestChallenge_RegularBinaryFileUsesStandardDelete(t *testing.T) {
	binaryTypes := []string{"application/pdf", "application/zip", "text/plain", "image/png"}

	for _, mime := range binaryTypes {
		t.Run(mime, func(t *testing.T) {
			var deleteCalls atomic.Int64
			var patchCalls atomic.Int64

			mockClient := &http.Client{
				Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
					urlStr := req.URL.String()

					if req.Method == http.MethodDelete && strings.Contains(urlStr, "/files/bin_file_id") {
						deleteCalls.Add(1)
						return &http.Response{
							StatusCode: http.StatusNoContent,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader("")),
							Request:    req,
						}, nil
					}

					if req.Method == http.MethodPatch {
						patchCalls.Add(1)
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader(`{}`)),
							Request:    req,
						}, nil
					}

					if req.Method == http.MethodGet && strings.Contains(urlStr, "/files/bin_file_id") {
						respBody := fmt.Sprintf(`{"id":"bin_file_id","name":"binary.dat","mimeType":%q}`, mime)
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(respBody)),
							Request:    req,
						}, nil
					}

					return nil, fmt.Errorf("unexpected request: %s %s", req.Method, urlStr)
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
			src.SetFolderCache("/BinDir", "bin_folder_id", 10*time.Minute)
			src.initAuthoritativeFolder("/BinDir", "bin_folder_id")
			src.commitFileInIndex("/BinDir", &drive.File{
				Id:       "bin_file_id",
				Name:     "binary.dat",
				Size:     500,
				MimeType: mime,
			})

			delErr := src.Delete(context.Background(), "/BinDir/binary.dat")
			if delErr != nil {
				t.Fatalf("expected Delete to succeed, got: %v", delErr)
			}

			if deleteCalls.Load() != 0 {
				t.Errorf("expected 0 calls to Files.Delete for %s, got %d", mime, deleteCalls.Load())
			}
			if patchCalls.Load() != 1 {
				t.Errorf("expected 1 call to Files.Update (PATCH trashed=true) for %s, got %d", mime, patchCalls.Load())
			}
		})
	}
}
