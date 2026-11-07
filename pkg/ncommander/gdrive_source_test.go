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
	"google.golang.org/api/option"
)

func TestGDriveSource_Singleflight(t *testing.T) {
	var g callGroup
	var callCount atomic.Int32

	const concurrency = 20
	var wg sync.WaitGroup
	wg.Add(concurrency)

	for i := 0; i < concurrency; i++ {
		go func() {
			defer wg.Done()
			val, err := g.Do(context.Background(), "folder:/test", func() (any, error) {
				callCount.Add(1)
				time.Sleep(10 * time.Millisecond)
				return "folder-123", nil
			})
			if err != nil {
				t.Errorf("unexpected error: %v", err)
			}
			if val != "folder-123" {
				t.Errorf("unexpected value: %v", val)
			}
		}()
	}

	wg.Wait()

	if count := callCount.Load(); count != 1 {
		t.Fatalf("Singleflight expected exactly 1 invocation, got %d", count)
	}
}

func TestGDriveSource_Singleflight_LeaderCanceled(t *testing.T) {
	var g callGroup
	leaderStarted := make(chan struct{})

	ctxLeader, cancelLeader := context.WithCancel(context.Background())

	var wg sync.WaitGroup
	wg.Add(2)

	var leaderErr error
	var waiterErr error
	var waiterVal any

	// Leader
	go func() {
		defer wg.Done()
		_, leaderErr = g.Do(ctxLeader, "folder:/cancel_test", func() (any, error) {
			close(leaderStarted)
			// Wait for cancel
			<-ctxLeader.Done()
			return nil, ctxLeader.Err()
		})
	}()

	// Waiter
	go func() {
		defer wg.Done()
		<-leaderStarted
		// Give small pause to ensure waiter enters g.Do before leader finishes
		time.Sleep(10 * time.Millisecond)
		waiterVal, waiterErr = g.Do(context.Background(), "folder:/cancel_test", func() (any, error) {
			// This retry function will be called once leader fails with canceled context
			return "waiter-recovered-id", nil
		})
	}()

	// Wait for leader to start, then cancel leader
	<-leaderStarted
	time.Sleep(20 * time.Millisecond)
	cancelLeader()

	wg.Wait()

	if leaderErr == nil {
		t.Errorf("leader should have received error on cancel")
	}
	if waiterErr != nil {
		t.Errorf("waiter should have recovered from leader cancellation, got err: %v", waiterErr)
	}
	if waiterVal != "waiter-recovered-id" {
		t.Errorf("waiter should have executed retry and gotten id, got: %v", waiterVal)
	}
}

func TestGDriveSource_Singleflight_WaiterCanceled(t *testing.T) {
	var g callGroup
	leaderBlock := make(chan struct{})

	var wg sync.WaitGroup
	wg.Add(2)

	// Leader
	go func() {
		defer wg.Done()
		_, _ = g.Do(context.Background(), "folder:/block_test", func() (any, error) {
			<-leaderBlock
			return "leader-ok", nil
		})
	}()

	time.Sleep(10 * time.Millisecond)

	ctxWaiter, cancelWaiter := context.WithCancel(context.Background())
	var waiterErr error

	// Waiter
	go func() {
		defer wg.Done()
		_, waiterErr = g.Do(ctxWaiter, "folder:/block_test", func() (any, error) {
			return "not-reached", nil
		})
	}()

	time.Sleep(10 * time.Millisecond)
	cancelWaiter()

	// Waiter should return immediately despite leader being blocked
	waiterDone := make(chan struct{})
	go func() {
		// Waiter goroutine should complete
		time.Sleep(30 * time.Millisecond)
		close(waiterDone)
	}()

	select {
	case <-waiterDone:
		// success
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("waiter was blocked by leader and did not return on cancel")
	}

	close(leaderBlock)
	wg.Wait()

	if waiterErr == nil || waiterErr != context.Canceled {
		t.Errorf("expected context.Canceled for waiter, got: %v", waiterErr)
	}
}

func TestGDriveSource_AuthoritativeIndexAndReservation(t *testing.T) {
	src := NewGDriveFileSource(nil)

	// 1. Initially empty authoritative folder
	src.initAuthoritativeFolder("/Docs", "f_docs")
	idx, ok := src.getFolderIndex("/Docs")
	if !ok || !idx.authoritative {
		t.Fatalf("expected authoritative index for /Docs")
	}

	// 2. Reserve name "report.pdf"
	reserved, cleanup := src.reserveFileInIndex("/Docs", "report.pdf")
	if !reserved {
		t.Fatalf("first reservation should succeed")
	}

	// 3. Second reservation for "report.pdf" (case-insensitive) should fail
	reserved2, _ := src.reserveFileInIndex("/Docs", "REPORT.pdf")
	if reserved2 {
		t.Fatalf("second reservation should fail due to active reservation")
	}

	// 4. Commit file
	src.commitFileInIndex("/Docs", &drive.File{
		Id:          "file-101",
		Name:        "report.pdf",
		Size:        1024,
		Md5Checksum: "abc123md5",
		MimeType:    "application/pdf",
	})

	// Cleanup should be harmless now
	cleanup()

	// Verify committed state
	idx, _ = src.getFolderIndex("/Docs")
	item, found := idx.files["report.pdf"]
	if !found || item.state != ReservationCommitted || item.id != "file-101" {
		t.Fatalf("file should be committed in index: %+v", item)
	}

	// 5. Remove file from index
	src.removeFileFromIndex("/Docs", "report.pdf")
	idx, _ = src.getFolderIndex("/Docs")
	if _, found := idx.files["report.pdf"]; found {
		t.Fatalf("file should have been removed from index")
	}
}

func TestGDriveSource_InvalidateCache(t *testing.T) {
	src := NewGDriveFileSource(nil)

	src.initAuthoritativeFolder("/Docs/Reports", "f_sub")
	src.SetFolderCache("/Docs/Reports", "f_sub", 10*time.Minute)

	if _, ok := src.GetFolderCache("/Docs/Reports"); !ok {
		t.Fatalf("cache should exist")
	}

	src.InvalidateFolderCache("/Docs")

	// Child cache should also be invalidated
	if _, ok := src.GetFolderCache("/Docs/Reports"); ok {
		t.Fatalf("sub-cache should have been invalidated")
	}
	if _, ok := src.getFolderIndex("/Docs/Reports"); ok {
		t.Fatalf("folder index should have been invalidated")
	}
}

func TestGDriveSource_GoogleDocsVirtualIndexing(t *testing.T) {
	src := NewGDriveFileSource(nil)

	src.initAuthoritativeFolder("/Work", "f_work")

	// Commit a Google Document (raw name has no extension)
	src.commitFileInIndex("/Work", &drive.File{
		Id:          "gdoc-999",
		Name:        "MeetingNotes",
		MimeType:    "application/vnd.google-apps.document",
		Size:        0,
		Md5Checksum: "",
	})

	// 1. Must be resolvable via virtual display name "MeetingNotes.docx"
	fID, meta, err := src.resolveFileID(context.Background(), "/Work/MeetingNotes.docx")
	if err != nil {
		t.Fatalf("resolveFileID failed for virtual docx: %v", err)
	}
	if fID != "gdoc-999" || meta.MimeType != "application/vnd.google-apps.document" {
		t.Fatalf("unexpected meta for virtual docx: id=%s, mime=%s", fID, meta.MimeType)
	}

	// 2. Must also be resolvable via raw name "MeetingNotes"
	fIDRaw, _, errRaw := src.resolveFileID(context.Background(), "/Work/MeetingNotes")
	if errRaw != nil {
		t.Fatalf("resolveFileID failed for raw name: %v", errRaw)
	}
	if fIDRaw != "gdoc-999" {
		t.Fatalf("unexpected id for raw name: %s", fIDRaw)
	}

	// 3. Remove by virtual name should clean up both keys
	src.removeFileFromIndex("/Work", "MeetingNotes.docx")
	idx, _ := src.getFolderIndex("/Work")
	if _, found := idx.files["meetingnotes.docx"]; found {
		t.Errorf("meetingnotes.docx should have been removed")
	}
	if _, found := idx.files["meetingnotes"]; found {
		t.Errorf("meetingnotes should have been removed")
	}
}

type mockRoundTripper func(req *http.Request) (*http.Response, error)

func (m mockRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return m(req)
}

func TestGDriveSource_UploadNFiles_SingleListCall(t *testing.T) {
	var listCalls atomic.Int32
	var createCalls atomic.Int32
	var fileCounter atomic.Int32

	mockClient := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			// Files.List call
			if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") {
				listCalls.Add(1)
				respBody := `{"files":[],"nextPageToken":""}`
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(respBody)),
					Request:    req,
				}
				resp.Header.Set("Content-Type", "application/json")
				return resp, nil
			}

			// Files.Create call (Upload)
			if req.Method == http.MethodPost {
				createCalls.Add(1)
				num := fileCounter.Add(1)
				respFile := drive.File{
					Id:          fmt.Sprintf("file_id_%d", num),
					Name:        fmt.Sprintf("file_%d.txt", num),
					Size:        10,
					Md5Checksum: "",
					MimeType:    "text/plain",
				}
				data, _ := json.Marshal(respFile)
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(bytes.NewReader(data)),
					Request:    req,
				}
				resp.Header.Set("Content-Type", "application/json")
				return resp, nil
			}

			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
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

	// Pre-seed the existing folder cache
	src.SetFolderCache("/ExistingFolder", "existing_folder_id", 10*time.Minute)

	const nFiles = 5
	ctx := context.Background()

	for i := 1; i <= nFiles; i++ {
		filePath := fmt.Sprintf("/ExistingFolder/file_%d.txt", i)

		// 1. Stat (which calls resolveFileID). Must return os.ErrNotExist since folder is empty
		_, statErr := src.Stat(ctx, filePath)
		if !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected os.ErrNotExist for %s before upload, got: %v", filePath, statErr)
		}

		// 2. Upload file
		content := "1234567890" // 10 bytes
		uErr := src.Upload(ctx, strings.NewReader(content), filePath, int64(len(content)), nil, nil)
		if uErr != nil {
			t.Fatalf("Upload failed for %s: %v", filePath, uErr)
		}
	}

	// Verify Files.List was called EXACTLY ONCE across all N files!
	if got := listCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 Files.List call for the folder index, but got %d calls", got)
	}

	// Verify Files.Create was called exactly N times
	if got := createCalls.Load(); got != nFiles {
		t.Fatalf("expected %d Files.Create calls, got %d", nFiles, got)
	}

	// Verify subsequent Stat calls for uploaded files now succeed with 0 additional Files.List calls
	for i := 1; i <= nFiles; i++ {
		filePath := fmt.Sprintf("/ExistingFolder/file_%d.txt", i)
		entry, err := src.Stat(ctx, filePath)
		if err != nil {
			t.Fatalf("Stat failed for uploaded file %s: %v", filePath, err)
		}
		if entry.DriveID != fmt.Sprintf("file_id_%d", i) {
			t.Fatalf("unexpected DriveID for %s: %s", filePath, entry.DriveID)
		}
	}

	// Files.List call count should STILL be 1!
	if got := listCalls.Load(); got != 1 {
		t.Fatalf("expected Files.List count to remain 1 after fast-path Stats, got %d", got)
	}
}

func TestGDriveSource_EnsureDirectory_AuthoritativeFastPath(t *testing.T) {
	var listCalls atomic.Int32
	var createCalls atomic.Int32
	var listQueries []string
	var queriesMu sync.Mutex

	mockClient := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") {
				listCalls.Add(1)
				q := req.URL.Query().Get("q")
				queriesMu.Lock()
				listQueries = append(listQueries, q)
				queriesMu.Unlock()

				// Parent query for NewRoot under 'root' returns empty (so NewRoot gets created)
				respBody := `{"files":[],"nextPageToken":""}`
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(respBody)),
					Request:    req,
				}
				resp.Header.Set("Content-Type", "application/json")
				return resp, nil
			}

			if req.Method == http.MethodPost {
				createCalls.Add(1)
				var reqFile drive.File
				_ = json.NewDecoder(req.Body).Decode(&reqFile)

				createdID := "id_" + reqFile.Name
				respFile := drive.File{
					Id:       createdID,
					Name:     reqFile.Name,
					MimeType: FolderMimeType,
				}
				data, _ := json.Marshal(respFile)
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(bytes.NewReader(data)),
					Request:    req,
				}
				resp.Header.Set("Content-Type", "application/json")
				return resp, nil
			}

			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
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
	ctx := context.Background()

	// Create nested folder hierarchy /NewRoot/Child1/Child2
	finalID, err := src.EnsureDirectory(ctx, "/NewRoot/Child1/Child2")
	if err != nil {
		t.Fatalf("EnsureDirectory failed: %v", err)
	}

	if finalID != "id_Child2" {
		t.Fatalf("expected final folder ID to be id_Child2, got %s", finalID)
	}

	// Verify create was called for NewRoot, Child1, and Child2
	if got := createCalls.Load(); got != 3 {
		t.Fatalf("expected 3 Files.Create calls (NewRoot, Child1, Child2), got %d", got)
	}

	// Verify Files.List:
	// Only /NewRoot check under root is permitted.
	// Child1 and Child2 MUST have skipped Files.List completely!
	if got := listCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 Files.List call for NewRoot, but got %d calls", got)
	}

	queriesMu.Lock()
	for _, q := range listQueries {
		if strings.Contains(q, "Child1") {
			t.Fatalf("Files.List query was unexpectedly made for Child1: %s", q)
		}
		if strings.Contains(q, "Child2") {
			t.Fatalf("Files.List query was unexpectedly made for Child2: %s", q)
		}
	}
	queriesMu.Unlock()

	// Calling EnsureDirectory again for any of these folders must hit 0 HTTP calls
	beforeList := listCalls.Load()
	beforeCreate := createCalls.Load()

	idCheck, err := src.EnsureDirectory(ctx, "/NewRoot/Child1/Child2")
	if err != nil || idCheck != "id_Child2" {
		t.Fatalf("second EnsureDirectory failed: id=%s, err=%v", idCheck, err)
	}

	if listCalls.Load() != beforeList || createCalls.Load() != beforeCreate {
		t.Fatalf("second EnsureDirectory should not make any HTTP calls: list delta=%d, create delta=%d",
			listCalls.Load()-beforeList, createCalls.Load()-beforeCreate)
	}
}

func TestGDriveSource_ResolveFileID_MultiPagePagination(t *testing.T) {
	mockClient := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") {
				token := req.URL.Query().Get("pageToken")
				var respBody string
				if token == "" {
					// Page 1
					respBody = `{
						"files": [
							{"id": "f_1", "name": "alpha.txt", "size": "100", "mimeType": "text/plain"},
							{"id": "sub_1", "name": "SubDir", "size": "0", "mimeType": "application/vnd.google-apps.folder"}
						],
						"nextPageToken": "token_page_2"
					}`
				} else if token == "token_page_2" {
					// Page 2
					respBody = `{
						"files": [
							{"id": "f_2", "name": "beta.pdf", "size": "200", "mimeType": "application/pdf"}
						],
						"nextPageToken": ""
					}`
				} else {
					return nil, fmt.Errorf("unexpected pageToken: %s", token)
				}

				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(respBody)),
					Request:    req,
				}
				resp.Header.Set("Content-Type", "application/json")
				return resp, nil
			}
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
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
	src.SetFolderCache("/MultiPageFolder", "f_multi", 10*time.Minute)

	ctx := context.Background()

	// 1. Resolve file on page 2 (beta.pdf)
	id, f, err := src.resolveFileID(ctx, "/MultiPageFolder/beta.pdf")
	if err != nil {
		t.Fatalf("resolveFileID failed for page 2 file: %v", err)
	}
	if id != "f_2" || f.Size != 200 {
		t.Fatalf("unexpected meta for page 2 file: id=%s, size=%d", id, f.Size)
	}

	// 2. Folder should now be authoritative
	idx, ok := src.getFolderIndex("/MultiPageFolder")
	if !ok || !idx.authoritative {
		t.Fatalf("expected /MultiPageFolder to be authoritative after complete pagination")
	}

	// 3. SubDir should have been cached in folder ID cache
	subID, subCached := src.GetFolderCache("/MultiPageFolder/SubDir")
	if !subCached || subID != "sub_1" {
		t.Fatalf("expected subfolder cache for SubDir to be sub_1, got: %s (cached=%v)", subID, subCached)
	}

	// 4. Resolving non-existent file in authoritative folder should return os.ErrNotExist in 0ms
	_, _, notFoundErr := src.resolveFileID(ctx, "/MultiPageFolder/missing.txt")
	if !errors.Is(notFoundErr, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for missing file, got: %v", notFoundErr)
	}
}

func TestGDriveSource_ResolveFileID_PaginationError_NotAuthoritative(t *testing.T) {
	mockClient := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") {
				token := req.URL.Query().Get("pageToken")
				if token == "" {
					// Page 1 succeeds with nextPageToken
					respBody := `{
						"files": [
							{"id": "f_1", "name": "alpha.txt", "size": "100", "mimeType": "text/plain"}
						],
						"nextPageToken": "token_page_2"
					}`
					resp := &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(respBody)),
						Request:    req,
					}
					resp.Header.Set("Content-Type", "application/json")
					return resp, nil
				}
				// Page 2 fails with 500 error
				resp := &http.Response{
					StatusCode: http.StatusInternalServerError,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"error":{"code":500,"message":"internal error"}}`)),
					Request:    req,
				}
				resp.Header.Set("Content-Type", "application/json")
				return resp, nil
			}
			return nil, fmt.Errorf("unexpected request")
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
	src.SetFolderCache("/FailFolder", "f_fail", 10*time.Minute)

	ctx := context.Background()

	// Calling resolveFileID should encounter error on page 2 and fail
	_, _, err = src.resolveFileID(ctx, "/FailFolder/something.txt")
	if err == nil {
		t.Fatalf("expected error due to 500 on page 2, got nil")
	}

	// Index must NOT be marked authoritative!
	idx, _ := src.getFolderIndex("/FailFolder")
	if idx != nil && idx.authoritative {
		t.Fatalf("folder index MUST NOT be marked authoritative when pagination encounters an error")
	}
}

func TestGDriveSource_Singleflight_LeaderCanceled_HighConcurrency(t *testing.T) {
	var g callGroup
	leaderStarted := make(chan struct{})
	var executions atomic.Int32

	ctxLeader, cancelLeader := context.WithCancel(context.Background())

	const numWaiters = 30
	var wg sync.WaitGroup
	wg.Add(1 + numWaiters)

	// Leader
	go func() {
		defer wg.Done()
		_, _ = g.Do(ctxLeader, "folder:/stress_cancel", func() (any, error) {
			executions.Add(1)
			close(leaderStarted)
			<-ctxLeader.Done()
			return nil, ctxLeader.Err()
		})
	}()

	<-leaderStarted

	waiterVals := make([]any, numWaiters)
	waiterErrs := make([]error, numWaiters)

	for i := 0; i < numWaiters; i++ {
		idx := i
		go func() {
			defer wg.Done()
			waiterVals[idx], waiterErrs[idx] = g.Do(context.Background(), "folder:/stress_cancel", func() (any, error) {
				executions.Add(1)
				time.Sleep(5 * time.Millisecond)
				return "recovered-stress-id", nil
			})
		}()
	}

	// Small pause so waiters enter singleflight wait, then cancel leader
	time.Sleep(10 * time.Millisecond)
	cancelLeader()

	wg.Wait()

	for i := 0; i < numWaiters; i++ {
		if waiterErrs[i] != nil {
			t.Errorf("waiter %d got unexpected error: %v", i, waiterErrs[i])
		}
		if waiterVals[i] != "recovered-stress-id" {
			t.Errorf("waiter %d got unexpected value: %v", i, waiterVals[i])
		}
	}

	// Total executions should be exactly 2: 1 failed leader + 1 replacement leader
	if execCount := executions.Load(); execCount != 2 {
		t.Fatalf("expected exactly 2 executions (1 canceled leader + 1 replacement), got %d", execCount)
	}
}

func TestGDriveSource_UploadNFiles_DirectUpload_SingleListCall(t *testing.T) {
	var listCalls atomic.Int32
	var createCalls atomic.Int32
	var fileCounter atomic.Int32

	mockClient := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") {
				listCalls.Add(1)
				respBody := `{"files":[],"nextPageToken":""}`
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(respBody)),
					Request:    req,
				}
				resp.Header.Set("Content-Type", "application/json")
				return resp, nil
			}

			if req.Method == http.MethodPost {
				createCalls.Add(1)
				num := fileCounter.Add(1)
				respFile := drive.File{
					Id:          fmt.Sprintf("f_id_%d", num),
					Name:        fmt.Sprintf("direct_%d.dat", num),
					Size:        5,
					Md5Checksum: "",
					MimeType:    "application/octet-stream",
				}
				data, _ := json.Marshal(respFile)
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(bytes.NewReader(data)),
					Request:    req,
				}
				resp.Header.Set("Content-Type", "application/json")
				return resp, nil
			}

			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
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
	src.SetFolderCache("/DirectFolder", "direct_folder_id", 10*time.Minute)

	const nFiles = 6
	ctx := context.Background()

	// Direct uploads WITHOUT calling Stat first
	for i := 1; i <= nFiles; i++ {
		filePath := fmt.Sprintf("/DirectFolder/direct_%d.dat", i)
		content := "hello"
		err := src.Upload(ctx, strings.NewReader(content), filePath, int64(len(content)), nil, nil)
		if err != nil {
			t.Fatalf("Upload failed for %s: %v", filePath, err)
		}
	}

	// Verify Files.List was called EXACTLY ONCE
	if got := listCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 Files.List call across all %d direct uploads, got %d", nFiles, got)
	}

	if got := createCalls.Load(); got != nFiles {
		t.Fatalf("expected %d Files.Create calls, got %d", nFiles, got)
	}
}

func TestGDriveSource_EnsureDirectory_PreAuthoritativeFolder_ZeroListCalls(t *testing.T) {
	var listCalls atomic.Int32
	var createCalls atomic.Int32

	mockClient := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") {
				listCalls.Add(1)
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"files":[]}`)),
					Request:    req,
				}
				resp.Header.Set("Content-Type", "application/json")
				return resp, nil
			}

			if req.Method == http.MethodPost {
				createCalls.Add(1)
				var reqFile drive.File
				_ = json.NewDecoder(req.Body).Decode(&reqFile)
				respFile := drive.File{
					Id:       "id_" + reqFile.Name,
					Name:     reqFile.Name,
					MimeType: FolderMimeType,
				}
				data, _ := json.Marshal(respFile)
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(bytes.NewReader(data)),
					Request:    req,
				}
				resp.Header.Set("Content-Type", "application/json")
				return resp, nil
			}

			return nil, fmt.Errorf("unexpected request")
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
	// Pre-initialize /PreAuthRoot as authoritative
	src.initAuthoritativeFolder("/PreAuthRoot", "id_PreAuthRoot")
	src.SetFolderCache("/PreAuthRoot", "id_PreAuthRoot", 10*time.Minute)

	ctx := context.Background()

	// Creating /PreAuthRoot/Sub1/Sub2 should skip Files.List completely!
	finalID, err := src.EnsureDirectory(ctx, "/PreAuthRoot/Sub1/Sub2")
	if err != nil {
		t.Fatalf("EnsureDirectory failed: %v", err)
	}
	if finalID != "id_Sub2" {
		t.Fatalf("expected id_Sub2, got %s", finalID)
	}

	if got := listCalls.Load(); got != 0 {
		t.Fatalf("expected exactly 0 Files.List calls when parent is pre-authoritative, got %d", got)
	}
	if got := createCalls.Load(); got != 2 {
		t.Fatalf("expected exactly 2 Files.Create calls (Sub1, Sub2), got %d", got)
	}
}

func TestGDriveSource_SameNameFileAndDirectory_NoCollision(t *testing.T) {
	mockClient := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") {
				// Return both a folder named 'archive' and a file named 'archive'
				respBody := `{
					"files": [
						{"id": "dir_archive_id", "name": "archive", "mimeType": "application/vnd.google-apps.folder"},
						{"id": "file_archive_id", "name": "archive", "size": "1234", "mimeType": "application/zip"}
					],
					"nextPageToken": ""
				}`
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(respBody)),
					Request:    req,
				}
				resp.Header.Set("Content-Type", "application/json")
				return resp, nil
			}
			return nil, fmt.Errorf("unexpected request")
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
	src.SetFolderCache("/Bucket", "bucket_id", 10*time.Minute)
	ctx := context.Background()

	// 1. Resolve folder should find the folder ID
	folderID, err := src.ResolveFolderID(ctx, "/Bucket/archive")
	if err != nil {
		t.Fatalf("ResolveFolderID failed for directory: %v", err)
	}
	if folderID != "dir_archive_id" {
		t.Fatalf("expected folderID dir_archive_id, got %s", folderID)
	}

	// 2. Resolve file should find the file ID
	fileID, meta, err := src.resolveFileID(ctx, "/Bucket/archive")
	if err != nil {
		t.Fatalf("resolveFileID failed for file: %v", err)
	}
	if fileID != "file_archive_id" || meta.MimeType != "application/zip" {
		t.Fatalf("expected fileID file_archive_id with zip mime, got id=%s, mime=%s", fileID, meta.MimeType)
	}
}

func TestGDriveSource_Upload_RejectDirectory(t *testing.T) {
	src := NewGDriveFileSource(nil)
	src.initAuthoritativeFolder("/TestDir", "dir_root_id")
	src.commitFileInIndex("/TestDir", &drive.File{
		Id:       "sub_dir_id",
		Name:     "subfolder",
		MimeType: FolderMimeType,
	})

	content := "some content"
	err := src.Upload(context.Background(), strings.NewReader(content), "/TestDir/subfolder", int64(len(content)), nil, nil)
	if err == nil {
		t.Fatalf("Upload over existing directory should return error, got nil")
	}
}

func TestGDriveSource_Download_RejectDirectory(t *testing.T) {
	src := NewGDriveFileSource(nil)
	src.initAuthoritativeFolder("/TestDir", "dir_root_id")
	src.commitFileInIndex("/TestDir", &drive.File{
		Id:       "sub_dir_id",
		Name:     "subfolder",
		MimeType: FolderMimeType,
	})

	var buf bytes.Buffer
	err := src.Download(context.Background(), "/TestDir/subfolder", &buf, nil)
	if err == nil {
		t.Fatalf("Download of a directory should return error, got nil")
	}
}

func TestGDriveSource_Rename_UpdatesIndex(t *testing.T) {
	mockClient := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodPatch && strings.Contains(req.URL.Path, "/files/") {
				respFile := drive.File{
					Id:           "file_doc_id",
					Name:         "new_name.txt",
					MimeType:     "text/plain",
					Size:         50,
					ModifiedTime: time.Now().UTC().Format(time.RFC3339),
				}
				data, _ := json.Marshal(respFile)
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(bytes.NewReader(data)),
					Request:    req,
				}
				resp.Header.Set("Content-Type", "application/json")
				return resp, nil
			}
			return nil, fmt.Errorf("unexpected request")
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
	src.initAuthoritativeFolder("/Folder", "folder_id")
	src.commitFileInIndex("/Folder", &drive.File{
		Id:       "file_doc_id",
		Name:     "old_name.txt",
		MimeType: "text/plain",
		Size:     50,
	})

	ctx := context.Background()
	err = src.Rename(ctx, "/Folder/old_name.txt", "new_name.txt")
	if err != nil {
		t.Fatalf("Rename failed: %v", err)
	}

	// Old name should no longer exist in index
	idx, _ := src.getFolderIndex("/Folder")
	if _, found := idx.files["old_name.txt"]; found {
		t.Fatalf("old_name.txt should have been removed from index")
	}

	// New name should exist in index
	if item, found := idx.files["new_name.txt"]; !found || item.id != "file_doc_id" {
		t.Fatalf("new_name.txt should be in index with id file_doc_id")
	}
}

func TestGDriveFileSource_RemoveEmptyDirectory_IDPrefixAndNonEmpty(t *testing.T) {
	var deletedIDs []string
	var mu sync.Mutex

	mockClient := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			// Files.List check for children
			if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") {
				q := req.URL.Query().Get("q")
				var respBody string
				if strings.Contains(q, "'folder_empty_123' in parents") {
					respBody = `{"files":[]}`
				} else if strings.Contains(q, "'folder_nonempty_456' in parents") {
					respBody = `{"files":[{"id":"child_file_1"}]}`
				} else {
					respBody = `{"files":[]}`
				}
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(respBody)),
					Request:    req,
				}
				resp.Header.Set("Content-Type", "application/json")
				return resp, nil
			}

			// Files.Delete call
			if req.Method == http.MethodDelete && strings.Contains(req.URL.Path, "/files/") {
				parts := strings.Split(req.URL.Path, "/")
				targetID := parts[len(parts)-1]
				mu.Lock()
				deletedIDs = append(deletedIDs, targetID)
				mu.Unlock()
				resp := &http.Response{
					StatusCode: http.StatusNoContent,
					Header:     make(http.Header),
					Body:       io.NopCloser(bytes.NewReader(nil)),
					Request:    req,
				}
				return resp, nil
			}

			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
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
	src.SetFolderCache("/SomePath", "folder_empty_123", 10*time.Minute)
	src.initAuthoritativeFolder("/SomePath", "folder_empty_123")
	ctx := context.Background()

	// 1. Root ID checks should fail
	if err := src.RemoveEmptyDirectory(ctx, "id:root"); err == nil {
		t.Errorf("RemoveEmptyDirectory(id:root) should fail, got nil")
	}
	if err := src.RemoveEmptyDirectory(ctx, "id:"); err == nil {
		t.Errorf("RemoveEmptyDirectory(id:) should fail, got nil")
	}

	// 2. Non-empty folder by ID should fail and NOT delete
	err = src.RemoveEmptyDirectory(ctx, "id:folder_nonempty_456")
	if err == nil {
		t.Fatalf("RemoveEmptyDirectory on non-empty folder should return error, got nil")
	}
	if !strings.Contains(err.Error(), "boş değil") {
		t.Errorf("expected 'boş değil' error, got %v", err)
	}

	// 3. Empty folder by ID should succeed and delete
	err = src.RemoveEmptyDirectory(ctx, "id:folder_empty_123")
	if err != nil {
		t.Fatalf("RemoveEmptyDirectory(id:folder_empty_123) failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(deletedIDs) != 1 || deletedIDs[0] != "folder_empty_123" {
		t.Fatalf("expected deletedIDs [folder_empty_123], got %v", deletedIDs)
	}

	// Verify cache was cleared
	if _, ok := src.GetFolderCache("/SomePath"); ok {
		t.Errorf("folder cache should have been cleared after id: deletion")
	}
}

func TestGDriveFileSource_Upload_IntegrityMismatchDeletesNewFile(t *testing.T) {
	var deletedIDs []string
	var createdIDs []string
	var mu sync.Mutex
	var returnBadMD5 atomic.Bool
	var returnBadSize atomic.Bool

	mockClient := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			// Files.List call for folder resolution/index
			if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") {
				respBody := `{"files":[],"nextPageToken":""}`
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(respBody)),
					Request:    req,
				}
				resp.Header.Set("Content-Type", "application/json")
				return resp, nil
			}

			// Files.Create call
			if req.Method == http.MethodPost {
				id := fmt.Sprintf("created_file_%d", time.Now().UnixNano())
				mu.Lock()
				createdIDs = append(createdIDs, id)
				mu.Unlock()

				md5 := "5eb63bbbe01eeed093cb22bb8f5acdc3" // MD5 of "hello world"
				if returnBadMD5.Load() {
					md5 = "bad_md5_hash_999"
				}
				size := int64(11)
				if returnBadSize.Load() {
					size = 9999 // Mismatched size
				}

				respFile := drive.File{
					Id:          id,
					Name:        "test.txt",
					Size:        size,
					Md5Checksum: md5,
					MimeType:    "text/plain",
				}
				data, _ := json.Marshal(respFile)
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(bytes.NewReader(data)),
					Request:    req,
				}
				resp.Header.Set("Content-Type", "application/json")
				return resp, nil
			}

			// Files.Delete call
			if req.Method == http.MethodDelete && strings.Contains(req.URL.Path, "/files/") {
				parts := strings.Split(req.URL.Path, "/")
				targetID := parts[len(parts)-1]
				mu.Lock()
				deletedIDs = append(deletedIDs, targetID)
				mu.Unlock()
				resp := &http.Response{
					StatusCode: http.StatusNoContent,
					Header:     make(http.Header),
					Body:       io.NopCloser(bytes.NewReader(nil)),
					Request:    req,
				}
				return resp, nil
			}

			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
		}),
	}

	srv, err := drive.NewService(context.Background(),
		option.WithHTTPClient(mockClient),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("drive.NewService failed: %v", err)
	}

	ctx := context.Background()

	// Case 1: MD5 mismatch should delete the newly created file and report MD5 error
	src1 := NewGDriveFileSource(srv)
	src1.SetFolderCache("/Dir1", "dir1_id", 10*time.Minute)
	src1.initAuthoritativeFolder("/Dir1", "dir1_id")

	returnBadMD5.Store(true)
	returnBadSize.Store(false)

	content := "hello world"
	err = src1.Upload(ctx, strings.NewReader(content), "/Dir1/file1.txt", int64(len(content)), nil, nil)
	if err == nil {
		t.Fatalf("Upload with bad MD5 should fail")
	}
	if !strings.Contains(err.Error(), "MD5 eşleşmiyor") {
		t.Fatalf("unexpected error message for MD5 mismatch: %v", err)
	}

	mu.Lock()
	if len(deletedIDs) != 1 || len(createdIDs) != 1 || deletedIDs[0] != createdIDs[0] {
		t.Fatalf("expected created file to be deleted on MD5 mismatch, created: %v, deleted: %v", createdIDs, deletedIDs)
	}
	mu.Unlock()

	// Case 2: Size mismatch (stream read bytes != totalBytes) should delete newly created file and report stream size error
	src2 := NewGDriveFileSource(srv)
	src2.SetFolderCache("/Dir2", "dir2_id", 10*time.Minute)
	src2.initAuthoritativeFolder("/Dir2", "dir2_id")

	returnBadMD5.Store(false)
	returnBadSize.Store(false)

	// Stream has 5 bytes, but totalBytes is specified as 50 bytes
	shortContent := "short"
	err = src2.Upload(ctx, strings.NewReader(shortContent), "/Dir2/file2.txt", 50, nil, nil)
	if err == nil {
		t.Fatalf("Upload with stream size mismatch should fail")
	}
	if !strings.Contains(err.Error(), "okunan bayt eşleşmiyor") {
		t.Fatalf("expected 'okunan bayt eşleşmiyor' error, got: %v", err)
	}

	mu.Lock()
	if len(deletedIDs) != 2 || len(createdIDs) != 2 || deletedIDs[1] != createdIDs[1] {
		t.Fatalf("expected created file to be deleted on stream size mismatch, created: %v, deleted: %v", createdIDs, deletedIDs)
	}
	mu.Unlock()

	// Case 3: Remote size mismatch (resFile.Size != totalBytes) should delete newly created file and report remote size error
	src3 := NewGDriveFileSource(srv)
	src3.SetFolderCache("/Dir3", "dir3_id", 10*time.Minute)
	src3.initAuthoritativeFolder("/Dir3", "dir3_id")

	returnBadMD5.Store(false)
	returnBadSize.Store(true)

	err = src3.Upload(ctx, strings.NewReader(content), "/Dir3/file3.txt", int64(len(content)), nil, nil)
	if err == nil {
		t.Fatalf("Upload with remote size mismatch should fail")
	}
	if !strings.Contains(err.Error(), "boyut eşleşmiyor") {
		t.Fatalf("expected 'boyut eşleşmiyor' error, got: %v", err)
	}

	mu.Lock()
	if len(deletedIDs) != 3 || len(createdIDs) != 3 || deletedIDs[2] != createdIDs[2] {
		t.Fatalf("expected created file to be deleted on remote size mismatch, created: %v, deleted: %v", createdIDs, deletedIDs)
	}
	mu.Unlock()

	// Case 4: Normal successful upload should succeed without deleting
	src4 := NewGDriveFileSource(srv)
	src4.SetFolderCache("/Dir4", "dir4_id", 10*time.Minute)
	src4.initAuthoritativeFolder("/Dir4", "dir4_id")

	returnBadMD5.Store(false)
	returnBadSize.Store(false)

	err = src4.Upload(ctx, strings.NewReader(content), "/Dir4/file4.txt", int64(len(content)), nil, nil)
	if err != nil {
		t.Fatalf("normal upload should succeed, got: %v", err)
	}

	mu.Lock()
	if len(deletedIDs) != 3 || len(createdIDs) != 4 {
		t.Fatalf("successful upload should not delete the created file, created: %v, deleted: %v", createdIDs, deletedIDs)
	}
	mu.Unlock()
}

func TestGDriveSource_AuthoritativeIndex_TTL(t *testing.T) {
	var listCalls atomic.Int32

	mockClient := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/files") {
				listCalls.Add(1)
				respBody := `{
					"files": [
						{"id": "file_fresh_id", "name": "fresh.txt", "size": "100", "mimeType": "text/plain"}
					],
					"nextPageToken": ""
				}`
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(respBody)),
					Request:    req,
				}
				resp.Header.Set("Content-Type", "application/json")
				return resp, nil
			}
			return nil, fmt.Errorf("unexpected request: %s %s", req.Method, req.URL.String())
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
	src.SetFolderCache("/TTLFolder", "ttl_folder_id", 10*time.Minute)
	src.initAuthoritativeFolder("/TTLFolder", "ttl_folder_id")

	// Pre-populate with item
	src.commitFileInIndex("/TTLFolder", &drive.File{
		Id:       "file_old_id",
		Name:     "stale.txt",
		MimeType: "text/plain",
	})

	// Before TTL expires, getFileFromIndex should find it
	item, ok := src.getFileFromIndex("/TTLFolder", "stale.txt")
	if !ok || item == nil || item.id != "file_old_id" {
		t.Fatalf("expected getFileFromIndex to return item before TTL expires")
	}

	// Artificially make the folder index 15 minutes old (exceeding 10m TTL)
	src.cacheMu.Lock()
	if idx, ok := src.folderIndices["/TTLFolder"]; ok {
		idx.updatedAt = time.Now().Add(-15 * time.Minute)
	}
	src.cacheMu.Unlock()

	// After TTL expires, getFileFromIndex should treat it as stale
	_, okAfter := src.getFileFromIndex("/TTLFolder", "stale.txt")
	if okAfter {
		t.Fatalf("expected getFileFromIndex to return false after TTL expires")
	}

	ctx := context.Background()

	// Calling Stat on fresh.txt should trigger a fresh Files.List because TTL expired!
	_, statErr := src.Stat(ctx, "/TTLFolder/fresh.txt")
	if statErr != nil {
		t.Fatalf("Stat for fresh.txt failed after TTL reload: %v", statErr)
	}

	if got := listCalls.Load(); got != 1 {
		t.Fatalf("expected Files.List to be called once after TTL expired, got %d", got)
	}
}


