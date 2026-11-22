package gdrive

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

type recordedDriveReq struct {
	Method string
	Path   string
	Query  url.Values
	Body   string
}

type swmFakeDrive struct {
	mu       sync.Mutex
	requests []recordedDriveReq
	genSeq   int
}

func (f *swmFakeDrive) record(r *http.Request, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, recordedDriveReq{
		Method: r.Method,
		Path:   r.URL.Path,
		Query:  r.URL.Query(),
		Body:   body,
	})
}

func (f *swmFakeDrive) resetRequests() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = nil
}

func (f *swmFakeDrive) snapshotRequests() []recordedDriveReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]recordedDriveReq, len(f.requests))
	copy(out, f.requests)
	return out
}

func (f *swmFakeDrive) handler(w http.ResponseWriter, r *http.Request) {
	bodyBytes, _ := io.ReadAll(r.Body)
	f.record(r, string(bodyBytes))

	path := r.URL.Path
	q := r.URL.Query()

	// Media download
	if r.Method == http.MethodGet && strings.HasSuffix(path, "/files/shared-file-1") && q.Get("alt") == "media" {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("shared-content-ok"))
		return
	}
	if r.Method == http.MethodGet && strings.HasSuffix(path, "/files/nested-file-1") && q.Get("alt") == "media" {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("nested-content-ok"))
		return
	}

	w.Header().Set("Content-Type", "application/json")

	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/files/generateIds"):
		f.mu.Lock()
		f.genSeq++
		id := fmt.Sprintf("gen-id-%d", f.genSeq)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"ids": []string{id},
		})

	case r.Method == http.MethodGet && strings.HasSuffix(path, "/files"):
		queryStr := q.Get("q")
		var files []map[string]interface{}

		switch {
		case strings.Contains(queryStr, "'root' in parents"):
			if strings.Contains(queryStr, "mimeType = 'application/vnd.google-apps.folder'") {
				files = []map[string]interface{}{
					{
						"id":           "my-folder-z",
						"name":         "Zebra",
						"mimeType":     "application/vnd.google-apps.folder",
						"modifiedTime": "2026-01-01T00:00:00Z",
					},
					{
						"id":           "my-folder-a",
						"name":         "Alpha",
						"mimeType":     "application/vnd.google-apps.folder",
						"modifiedTime": "2026-01-01T00:00:00Z",
					},
				}
			} else {
				files = []map[string]interface{}{
					{
						"id":           "my-file-a",
						"name":         "a-doc.txt",
						"mimeType":     "text/plain",
						"modifiedTime": "2026-01-01T00:00:00Z",
						"size":         "12",
					},
					{
						"id":           "my-folder-a",
						"name":         "Alpha",
						"mimeType":     "application/vnd.google-apps.folder",
						"modifiedTime": "2026-01-01T00:00:00Z",
					},
				}
			}

		case strings.Contains(queryStr, "sharedWithMe = true"):
			sharedFolder := map[string]interface{}{
				"id":           "shared-folder-1",
				"name":         "Ortak Proje",
				"mimeType":     "application/vnd.google-apps.folder",
				"modifiedTime": "2026-01-02T10:00:00Z",
				"sharingUser":  map[string]interface{}{"emailAddress": "sharer@example.com"},
				"owners":       []map[string]interface{}{{"emailAddress": "owner@example.com"}},
			}
			sharedFile := map[string]interface{}{
				"id":           "shared-file-1",
				"name":         "PaylasilanNot.txt",
				"mimeType":     "text/plain",
				"modifiedTime": "2026-01-02T11:00:00Z",
				"size":         "17",
				"owners":       []map[string]interface{}{{"emailAddress": "owner-fallback@example.com"}},
			}
			if strings.Contains(queryStr, "mimeType = 'application/vnd.google-apps.folder'") {
				files = []map[string]interface{}{sharedFolder}
			} else {
				files = []map[string]interface{}{sharedFolder, sharedFile}
			}

		case strings.Contains(queryStr, "'shared-folder-1' in parents"):
			if strings.Contains(queryStr, "mimeType = 'application/vnd.google-apps.folder'") {
				files = []map[string]interface{}{
					{
						"id":           "shared-sub-2",
						"name":         "AltKlasor",
						"mimeType":     "application/vnd.google-apps.folder",
						"modifiedTime": "2026-01-03T00:00:00Z",
						"owners":       []map[string]interface{}{{"emailAddress": "subowner@example.com"}},
					},
				}
			} else {
				files = []map[string]interface{}{
					{
						"id":           "nested-file-1",
						"name":         "detay.txt",
						"mimeType":     "text/plain",
						"modifiedTime": "2026-01-03T00:00:00Z",
						"size":         "17",
						"parents":      []string{"shared-folder-1"},
						"sharingUser":  map[string]interface{}{"emailAddress": "nested-sharer@example.com"},
					},
				}
			}

		case strings.Contains(queryStr, "name contains"):
			files = []map[string]interface{}{
				{
					"id":           "search-hit-1",
					"name":         "Ortak Rapor.pdf",
					"mimeType":     "application/pdf",
					"modifiedTime": "2026-01-04T00:00:00Z",
					"size":         "42",
					"sharingUser":  map[string]interface{}{"emailAddress": "search-sharer@example.com"},
				},
			}
		}

		_ = json.NewEncoder(w).Encode(map[string]interface{}{"files": files})

	case r.Method == http.MethodGet && strings.HasSuffix(path, "/files/shared-folder-1"):
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"id":          "shared-folder-1",
			"name":        "Ortak Proje",
			"mimeType":    "application/vnd.google-apps.folder",
			"sharingUser": map[string]interface{}{"emailAddress": "sharer@example.com"},
		})

	case r.Method == http.MethodPost && strings.HasSuffix(path, "/files"):
		var payload map[string]interface{}
		_ = json.Unmarshal(bodyBytes, &payload)
		id, _ := payload["id"].(string)
		if id == "" {
			id = "created-folder-id"
		}
		name, _ := payload["name"].(string)
		mime, _ := payload["mimeType"].(string)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"id":           id,
			"name":         name,
			"mimeType":     mime,
			"modifiedTime": "2026-01-05T00:00:00Z",
		})

	case r.Method == http.MethodPatch && strings.HasSuffix(path, "/files/shared-folder-1"):
		var payload map[string]interface{}
		_ = json.Unmarshal(bodyBytes, &payload)
		name, _ := payload["name"].(string)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"id":           "shared-folder-1",
			"name":         name,
			"mimeType":     "application/vnd.google-apps.folder",
			"modifiedTime": "2026-01-05T00:00:00Z",
		})

	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"error": map[string]interface{}{
				"code":    404,
				"message": "not found: " + r.Method + " " + path,
			},
		})
	}
}

func newSWMFake(t *testing.T) (*swmFakeDrive, *drive.Service) {
	t.Helper()
	fake := &swmFakeDrive{}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	t.Cleanup(srv.Close)

	ds, err := drive.NewService(
		context.Background(),
		option.WithHTTPClient(srv.Client()),
		option.WithEndpoint(srv.URL+"/"),
	)
	if err != nil {
		t.Fatalf("drive.NewService failed: %v", err)
	}
	return fake, ds
}

func TestExtractSharerEmail_PrecedenceAndNilSafety(t *testing.T) {
	if got := ExtractSharerEmail(nil); got != "" {
		t.Fatalf("expected empty for nil file, got %q", got)
	}
	both := &drive.File{
		SharingUser: &drive.User{EmailAddress: "  sharer@example.com  "},
		Owners:      []*drive.User{{EmailAddress: "owner@example.com"}},
	}
	if got := ExtractSharerEmail(both); got != "sharer@example.com" {
		t.Fatalf("expected sharingUser priority, got %q", got)
	}
	fallback := &drive.File{
		SharingUser: &drive.User{EmailAddress: "   "},
		Owners:      []*drive.User{{EmailAddress: "owner@example.com"}},
	}
	if got := ExtractSharerEmail(fallback); got != "owner@example.com" {
		t.Fatalf("expected owners[0] fallback, got %q", got)
	}
	empty := &drive.File{}
	if got := ExtractSharerEmail(empty); got != "" {
		t.Fatalf("expected empty when no user fields, got %q", got)
	}
	ownedByMe := &drive.File{
		OwnedByMe:   true,
		SharingUser: &drive.User{EmailAddress: "sharer@example.com"},
		Owners:      []*drive.User{{EmailAddress: "me@example.com"}},
	}
	if got := ExtractSharerEmail(ownedByMe); got != "" {
		t.Fatalf("expected empty when OwnedByMe is true, got %q", got)
	}
}

func TestGetSubfolders_Root_PrependsVirtualAfterSortAndCallsAPI(t *testing.T) {
	fake, ds := newSWMFake(t)

	for _, parent := range []string{"root", ""} {
		fake.resetRequests()
		items, err := GetSubfolders(ds, parent)
		if err != nil {
			t.Fatalf("GetSubfolders(%q) failed: %v", parent, err)
		}
		reqs := fake.snapshotRequests()
		if len(reqs) != 1 {
			t.Fatalf("GetSubfolders(%q) expected 1 Files.List request, got %d", parent, len(reqs))
		}
		if reqs[0].Query.Get("supportsAllDrives") != "true" || reqs[0].Query.Get("includeItemsFromAllDrives") != "true" {
			t.Fatalf("expected supportsAllDrives=true & includeItemsFromAllDrives=true, got %v", reqs[0].Query)
		}
		if !strings.Contains(reqs[0].Query.Get("q"), "'root' in parents") {
			t.Fatalf("expected 'root' in parents query, got %q", reqs[0].Query.Get("q"))
		}
		if len(items) != 3 {
			t.Fatalf("expected 3 items (virtual + 2 real), got %d: %+v", len(items), items)
		}
		if items[0].ID != SharedWithMeFolderID || !items[0].IsVirtual || !items[0].IsFolder || !items[0].HasChildren || items[0].Name != "Benimle Paylaşılanlar" {
			t.Fatalf("expected virtual folder at index 0, got %+v", items[0])
		}
		// Alpha < Zebra sorted after virtual root
		if items[1].Name != "Alpha" || items[2].Name != "Zebra" {
			t.Fatalf("expected Alpha then Zebra after virtual folder, got %q, %q", items[1].Name, items[2].Name)
		}
	}
}

func TestGetDriveItems_Root_PrependsVirtualFirst(t *testing.T) {
	fake, ds := newSWMFake(t)

	items, err := GetDriveItems(ds, "root")
	if err != nil {
		t.Fatalf("GetDriveItems(root) failed: %v", err)
	}
	reqs := fake.snapshotRequests()
	if len(reqs) != 1 {
		t.Fatalf("expected 1 API call for root, got %d", len(reqs))
	}
	if len(items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(items))
	}
	if items[0].ID != SharedWithMeFolderID || !items[0].IsVirtual {
		t.Fatalf("expected virtual folder at index 0, got %+v", items[0])
	}
	if items[1].Name != "Alpha" || !items[1].IsFolder || items[2].Name != "a-doc.txt" || items[2].IsFolder {
		t.Fatalf("expected sorted folders then files after virtual folder, got %+v", items)
	}
}

func TestSharedWithMe_ListingAndSubfolderNavigation(t *testing.T) {
	fake, ds := newSWMFake(t)

	// 1. GetSubfolders("__shared_with_me__")
	folders, err := GetSubfolders(ds, SharedWithMeFolderID)
	if err != nil {
		t.Fatalf("GetSubfolders(__shared_with_me__) failed: %v", err)
	}
	reqs := fake.snapshotRequests()
	if len(reqs) != 1 {
		t.Fatalf("expected 1 request, got %d", len(reqs))
	}
	wantFolderQ := "sharedWithMe = true and mimeType = 'application/vnd.google-apps.folder' and trashed = false"
	if gotQ := reqs[0].Query.Get("q"); gotQ != wantFolderQ {
		t.Fatalf("GetSubfolders query = %q, want %q", gotQ, wantFolderQ)
	}
	if reqs[0].Query.Get("supportsAllDrives") != "true" || reqs[0].Query.Get("includeItemsFromAllDrives") != "true" {
		t.Fatalf("missing all-drives params: %v", reqs[0].Query)
	}
	if fields := reqs[0].Query.Get("fields"); !strings.Contains(fields, "sharingUser") || !strings.Contains(fields, "owners") {
		t.Fatalf("fields missing sharingUser/owners: %q", fields)
	}
	if len(folders) != 1 || folders[0].ID != "shared-folder-1" || folders[0].SharedBy != "sharer@example.com" || folders[0].IsVirtual {
		t.Fatalf("unexpected shared subfolders: %+v", folders)
	}

	// 2. GetDriveItems("__shared_with_me__")
	fake.resetRequests()
	items, err := GetDriveItems(ds, SharedWithMeFolderID)
	if err != nil {
		t.Fatalf("GetDriveItems(__shared_with_me__) failed: %v", err)
	}
	reqs = fake.snapshotRequests()
	wantItemsQ := "sharedWithMe = true and trashed = false"
	if gotQ := reqs[0].Query.Get("q"); gotQ != wantItemsQ {
		t.Fatalf("GetDriveItems query = %q, want %q", gotQ, wantItemsQ)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 shared items, got %d", len(items))
	}
	if items[0].ID != "shared-folder-1" || items[0].SharedBy != "sharer@example.com" {
		t.Fatalf("expected folder first with sharingUser email, got %+v", items[0])
	}
	if items[1].ID != "shared-file-1" || items[1].SharedBy != "owner-fallback@example.com" {
		t.Fatalf("expected file second with owners[0] fallback email, got %+v", items[1])
	}

	// 3. Navigate into shared subfolder
	fake.resetRequests()
	subFolders, err := GetSubfolders(ds, "shared-folder-1")
	if err != nil {
		t.Fatalf("GetSubfolders(shared-folder-1) failed: %v", err)
	}
	reqs = fake.snapshotRequests()
	if !strings.Contains(reqs[0].Query.Get("q"), "'shared-folder-1' in parents") {
		t.Fatalf("expected parent query for subfolder, got %q", reqs[0].Query.Get("q"))
	}
	if reqs[0].Query.Get("supportsAllDrives") != "true" || reqs[0].Query.Get("includeItemsFromAllDrives") != "true" {
		t.Fatalf("missing all-drives params for subfolder: %v", reqs[0].Query)
	}
	if len(subFolders) != 1 || subFolders[0].ID != "shared-sub-2" || subFolders[0].SharedBy != "subowner@example.com" {
		t.Fatalf("unexpected subfolder response: %+v", subFolders)
	}
}

func TestGetFolderDetails_VirtualAndReal(t *testing.T) {
	fake, ds := newSWMFake(t)

	// Virtual root must NOT hit the Drive API
	item, err := GetFolderDetails(ds, SharedWithMeFolderID)
	if err != nil {
		t.Fatalf("GetFolderDetails(__shared_with_me__) failed: %v", err)
	}
	if len(fake.snapshotRequests()) != 0 {
		t.Fatalf("expected 0 API requests for virtual folder details, got %d", len(fake.snapshotRequests()))
	}
	if item.ID != SharedWithMeFolderID || !item.IsVirtual || !item.IsFolder || item.Name != "Benimle Paylaşılanlar" {
		t.Fatalf("unexpected virtual folder details: %+v", item)
	}

	// Real shared folder must pass supportsAllDrives=true
	realItem, err := GetFolderDetails(ds, "shared-folder-1")
	if err != nil {
		t.Fatalf("GetFolderDetails(shared-folder-1) failed: %v", err)
	}
	reqs := fake.snapshotRequests()
	if len(reqs) != 1 || reqs[0].Query.Get("supportsAllDrives") != "true" {
		t.Fatalf("expected 1 Files.Get request with supportsAllDrives=true, got %+v", reqs)
	}
	if realItem.SharedBy != "sharer@example.com" {
		t.Fatalf("expected SharedBy populated, got %+v", realItem)
	}
}

func TestVirtualRootMutationGuardsAndSharedSubfolderMutations(t *testing.T) {
	fake, ds := newSWMFake(t)

	if _, err := CreateDriveFolder(ds, SharedWithMeFolderID, "YeniKlasor"); err == nil {
		t.Fatal("expected error creating folder directly under __shared_with_me__")
	}
	if _, err := RenameDriveFolder(ds, SharedWithMeFolderID, "BaskaAd"); err == nil {
		t.Fatal("expected error renaming __shared_with_me__")
	}
	if len(fake.snapshotRequests()) != 0 {
		t.Fatalf("virtual root guard should reject before calling Drive API, got %d requests", len(fake.snapshotRequests()))
	}

	// Shared subfolder mutations MUST succeed and pass supportsAllDrives=true
	created, err := CreateDriveFolder(ds, "shared-folder-1", "YeniAlt")
	if err != nil {
		t.Fatalf("CreateDriveFolder inside shared subfolder failed: %v", err)
	}
	if created.Name != "YeniAlt" || !created.IsFolder {
		t.Fatalf("unexpected created folder: %+v", created)
	}

	renamed, err := RenameDriveFolder(ds, "shared-folder-1", "YeniProjeAdi")
	if err != nil {
		t.Fatalf("RenameDriveFolder on shared folder failed: %v", err)
	}
	if renamed.Name != "YeniProjeAdi" {
		t.Fatalf("unexpected renamed folder: %+v", renamed)
	}

	reqs := fake.snapshotRequests()
	sawCreate := false
	sawPatch := false
	for _, r := range reqs {
		if r.Method == http.MethodPost && strings.HasSuffix(r.Path, "/files") {
			sawCreate = true
			if r.Query.Get("supportsAllDrives") != "true" {
				t.Fatalf("Files.Create missing supportsAllDrives=true: %v", r.Query)
			}
		}
		if r.Method == http.MethodPatch && strings.HasSuffix(r.Path, "/files/shared-folder-1") {
			sawPatch = true
			if r.Query.Get("supportsAllDrives") != "true" {
				t.Fatalf("Files.Update missing supportsAllDrives=true: %v", r.Query)
			}
		}
	}
	if !sawCreate || !sawPatch {
		t.Fatalf("expected both POST /files and PATCH /files/shared-folder-1, got %+v", reqs)
	}
}

func TestSearchDriveItems_IncludesAllDrivesAndSharedBy(t *testing.T) {
	fake, ds := newSWMFake(t)

	items, err := SearchDriveItems(ds, "Ortak", false, 20)
	if err != nil {
		t.Fatalf("SearchDriveItems failed: %v", err)
	}
	reqs := fake.snapshotRequests()
	if len(reqs) != 1 {
		t.Fatalf("expected 1 request, got %d", len(reqs))
	}
	if reqs[0].Query.Get("supportsAllDrives") != "true" || reqs[0].Query.Get("includeItemsFromAllDrives") != "true" {
		t.Fatalf("SearchDriveItems missing all-drives params: %v", reqs[0].Query)
	}
	if len(items) != 1 || items[0].SharedBy != "search-sharer@example.com" {
		t.Fatalf("unexpected search results: %+v", items)
	}
}

func TestFolderInSharedDrive_VirtualIDSkipsAPI(t *testing.T) {
	fake, ds := newSWMFake(t)

	inShared, err := FolderInSharedDrive(context.Background(), ds, SharedWithMeFolderID)
	if err != nil {
		t.Fatalf("FolderInSharedDrive failed: %v", err)
	}
	if inShared {
		t.Fatal("expected false for virtual SharedWithMeFolderID")
	}
	if len(fake.snapshotRequests()) != 0 {
		t.Fatalf("expected 0 API calls for virtual ID, got %d", len(fake.snapshotRequests()))
	}
}

func TestSyncEngine_SharedWithMe_DownloadsRecursively(t *testing.T) {
	fake, ds := newSWMFake(t)
	localBase := t.TempDir()

	done := make(chan SyncFinishEvent, 1)
	engine := NewSyncEngine(ds, nil, func(event string, data interface{}) {
		if event == "sync:finished" {
			if ev, ok := data.(SyncFinishEvent); ok {
				select {
				case done <- ev:
				default:
				}
			}
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	engine.StartSync(ctx, []FolderTarget{
		{ID: SharedWithMeFolderID, RelativePath: "Paylasilanlar"},
	}, localBase, 1, 0)

	select {
	case ev := <-done:
		if ev.Processed != 2 || ev.Total != 2 {
			t.Fatalf("expected 2/2 processed files, got %+v", ev)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for SyncEngine to finish")
	}

	rootFile, err := os.ReadFile(filepath.Join(localBase, "Paylasilanlar", "PaylasilanNot.txt"))
	if err != nil || string(rootFile) != "shared-content-ok" {
		t.Fatalf("unexpected root shared file: content=%q err=%v", string(rootFile), err)
	}
	nestedFile, err := os.ReadFile(filepath.Join(localBase, "Paylasilanlar", "Ortak Proje", "detay.txt"))
	if err != nil || string(nestedFile) != "nested-content-ok" {
		t.Fatalf("unexpected nested shared file: content=%q err=%v", string(nestedFile), err)
	}

	reqs := fake.snapshotRequests()
	sawRootSWMList := false
	sawSubfolderList := false
	sawDownloadWithAllDrives := false
	for _, r := range reqs {
		if r.Method == http.MethodGet && strings.HasSuffix(r.Path, "/files/"+SharedWithMeFolderID) {
			t.Fatalf("SyncEngine must NOT call Files.Get on virtual %s", SharedWithMeFolderID)
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.Path, "/files") {
			if r.Query.Get("q") == "sharedWithMe = true and trashed = false" {
				sawRootSWMList = true
				if r.Query.Get("supportsAllDrives") != "true" || r.Query.Get("includeItemsFromAllDrives") != "true" {
					t.Fatalf("sync SWM list missing all-drives params: %v", r.Query)
				}
			}
			if r.Query.Get("q") == "'shared-folder-1' in parents and trashed = false" {
				sawSubfolderList = true
				if r.Query.Get("supportsAllDrives") != "true" || r.Query.Get("includeItemsFromAllDrives") != "true" {
					t.Fatalf("sync subfolder list missing all-drives params: %v", r.Query)
				}
			}
		}
		if r.Method == http.MethodGet && strings.HasSuffix(r.Path, "/files/shared-file-1") && r.Query.Get("alt") == "media" {
			if r.Query.Get("supportsAllDrives") != "true" {
				t.Fatalf("download Files.Get missing supportsAllDrives=true: %v", r.Query)
			}
			sawDownloadWithAllDrives = true
		}
	}
	if !sawRootSWMList || !sawSubfolderList || !sawDownloadWithAllDrives {
		t.Fatalf("missing expected sync requests: swmList=%v subList=%v dl=%v", sawRootSWMList, sawSubfolderList, sawDownloadWithAllDrives)
	}
}

func TestCompareEngine_SharedWithMe_ScansAndCompares(t *testing.T) {
	fake, ds := newSWMFake(t)
	localRoot := t.TempDir()

	// Create matching local subfolder so nested file appears under Ortak Proje/detay.txt
	ce := NewCompareEngine(ds, nil)
	res, err := ce.CompareFolders(context.Background(), localRoot, SharedWithMeFolderID)
	if err != nil {
		t.Fatalf("CompareFolders(__shared_with_me__) failed: %v", err)
	}
	if res.Summary.DriveOnlyCount != 3 {
		t.Fatalf("expected 3 drive_only items (Ortak Proje, PaylasilanNot.txt, Ortak Proje/detay.txt), got %+v (items=%+v)", res.Summary, res.Items)
	}

	reqs := fake.snapshotRequests()
	sawSWMList := false
	sawSubList := false
	for _, r := range reqs {
		if r.Method == http.MethodGet && strings.HasSuffix(r.Path, "/files") {
			if r.Query.Get("q") == "sharedWithMe = true and trashed = false" {
				sawSWMList = true
				if r.Query.Get("supportsAllDrives") != "true" || r.Query.Get("includeItemsFromAllDrives") != "true" {
					t.Fatalf("compare SWM list missing all-drives params: %v", r.Query)
				}
			}
			if r.Query.Get("q") == "'shared-folder-1' in parents and trashed = false" {
				sawSubList = true
				if r.Query.Get("supportsAllDrives") != "true" || r.Query.Get("includeItemsFromAllDrives") != "true" {
					t.Fatalf("compare subfolder list missing all-drives params: %v", r.Query)
				}
			}
		}
	}
	if !sawSWMList || !sawSubList {
		t.Fatalf("missing expected compare requests: swmList=%v subList=%v", sawSWMList, sawSubList)
	}
}
