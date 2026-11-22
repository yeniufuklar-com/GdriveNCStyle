package ncommander

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"gdrive_mirror_wails/pkg/config"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

func TestParseGDriveShareURL(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		wantID    string
		wantKey   string
		wantError bool
	}{
		{
			name:    "folder link with usp=sharing",
			raw:     "https://drive.google.com/drive/folders/1AbCdEfGhIjKlMnOpQrStUvWxYz?usp=sharing",
			wantID:  "1AbCdEfGhIjKlMnOpQrStUvWxYz",
			wantKey: "",
		},
		{
			name:    "folder link with /u/1 and resourcekey",
			raw:     "https://drive.google.com/drive/u/1/folders/1AbCdEfGhIjKlMnOpQrStUvWxYz?resourcekey=0-AbCd12345&usp=drive_link",
			wantID:  "1AbCdEfGhIjKlMnOpQrStUvWxYz",
			wantKey: "0-AbCd12345",
		},
		{
			name:    "file /d/ view link",
			raw:     "https://drive.google.com/file/d/1XyZ_file-9876543210/view?usp=sharing",
			wantID:  "1XyZ_file-9876543210",
			wantKey: "",
		},
		{
			name:    "open?id link",
			raw:     "https://drive.google.com/open?id=1OpenID_0123456789&resourceKey=0-RK99",
			wantID:  "1OpenID_0123456789",
			wantKey: "0-RK99",
		},
		{
			name:    "uc?id link",
			raw:     "https://drive.google.com/uc?id=1UcExport_0123456789&export=download",
			wantID:  "1UcExport_0123456789",
			wantKey: "",
		},
		{
			name:    "google docs link",
			raw:     "https://docs.google.com/document/d/1DocID_0123456789/edit?usp=sharing",
			wantID:  "1DocID_0123456789",
			wantKey: "",
		},
		{
			name:    "google sheets with /u/2/",
			raw:     "https://docs.google.com/spreadsheets/u/2/d/1SheetID_0123456789/edit#gid=0",
			wantID:  "1SheetID_0123456789",
			wantKey: "",
		},
		{
			name:    "google slides without scheme",
			raw:     "docs.google.com/presentation/d/1SlideID_0123456789/present",
			wantID:  "1SlideID_0123456789",
			wantKey: "",
		},
		{
			name:    "raw drive ID",
			raw:     "1RawDriveID_0123456789",
			wantID:  "1RawDriveID_0123456789",
			wantKey: "",
		},
		{
			name:      "empty url",
			raw:       "   ",
			wantError: true,
		},
		{
			name:      "unsupported host",
			raw:       "https://example.com/drive/folders/1AbCdEfGhIjKlMnOpQrStUvWxYz",
			wantError: true,
		},
		{
			name:      "missing id in drive url",
			raw:       "https://drive.google.com/drive/my-drive",
			wantError: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotID, gotKey, err := ParseGDriveShareURL(tc.raw)
			if tc.wantError {
				if err == nil {
					t.Fatalf("expected error for %q, got id=%q key=%q", tc.raw, gotID, gotKey)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.raw, err)
			}
			if gotID != tc.wantID {
				t.Errorf("itemID = %q, want %q", gotID, tc.wantID)
			}
			if gotKey != tc.wantKey {
				t.Errorf("resourceKey = %q, want %q", gotKey, tc.wantKey)
			}
		})
	}
}

type glMockNode struct {
	ID           string
	Name         string
	MimeType     string
	Size         int64
	Parents      []string
	OwnerEmail   string
	SharingEmail string
	CanAddChild  bool
	CanEdit      bool
	CanDelete    bool
	Trashed      bool
	Content      string
}

type glMockDriveServer struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	nodes  map[string]*glMockNode
	copied []string
	headers []string
	seq    int
}

func newGLMockDriveServer(t *testing.T) *glMockDriveServer {
	t.Helper()
	m := &glMockDriveServer{
		t:     t,
		nodes: make(map[string]*glMockNode),
	}
	m.srv = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *glMockDriveServer) driveService(t *testing.T) *drive.Service {
	t.Helper()
	srv, err := drive.NewService(
		context.Background(),
		option.WithHTTPClient(m.srv.Client()),
		option.WithEndpoint(m.srv.URL+"/drive/v3/"),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("drive.NewService failed: %v", err)
	}
	return srv
}

func (m *glMockDriveServer) add(n *glMockNode) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nodes[n.ID] = n
}

func (m *glMockDriveServer) handle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	p := r.URL.Path
	p = strings.TrimPrefix(p, "/drive/v3")

	m.mu.Lock()
	if rk := r.Header.Get("X-Goog-Drive-Resource-Keys"); rk != "" {
		m.headers = append(m.headers, rk)
	}
	m.mu.Unlock()

	switch {
	case p == "/about" && r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(map[string]any{
			"storageQuota": map[string]any{
				"limit": "16106127360",
				"usage": "1048576",
			},
		})

	case p == "/files/generateIds" && r.Method == http.MethodGet:
		m.mu.Lock()
		m.seq++
		id := "gen_id_" + string(rune('a'+m.seq))
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"ids": []string{id}})

	case p == "/files" && r.Method == http.MethodGet:
		q := r.URL.Query().Get("q")
		m.mu.Lock()
		var out []map[string]any
		for _, n := range m.nodes {
			if n.Trashed {
				continue
			}
			// Simple parent matching for "'<ID>' in parents"
			matchedParent := false
			for _, pid := range n.Parents {
				if strings.Contains(q, "'"+pid+"' in parents") {
					matchedParent = true
					break
				}
			}
			if !matchedParent {
				continue
			}
			if strings.Contains(q, "mimeType = '"+FolderMimeType+"'") && n.MimeType != FolderMimeType {
				continue
			}
			if strings.Contains(q, "name = '") {
				idx := strings.Index(q, "name = '")
				rest := q[idx+len("name = '"):]
				if end := strings.Index(rest, "'"); end >= 0 {
					wantName := rest[:end]
					if n.Name != wantName {
						continue
					}
				}
			}
			out = append(out, m.serializeLocked(n))
		}
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"files": out})

	case strings.HasPrefix(p, "/files/") && strings.HasSuffix(p, "/copy") && r.Method == http.MethodPost:
		id := strings.TrimSuffix(strings.TrimPrefix(p, "/files/"), "/copy")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		m.mu.Lock()
		srcNode := m.nodes[id]
		if srcNode == nil {
			m.mu.Unlock()
			http.Error(w, `{"error":{"code":404,"message":"not found"}}`, http.StatusNotFound)
			return
		}
		m.copied = append(m.copied, id)
		newID, _ := body["id"].(string)
		if newID == "" {
			m.seq++
			newID = "copy_id"
		}
		newName, _ := body["name"].(string)
		if newName == "" {
			newName = srcNode.Name
		}
		var parents []string
		if rawP, ok := body["parents"].([]any); ok {
			for _, rp := range rawP {
				if ps, ok := rp.(string); ok {
					parents = append(parents, ps)
				}
			}
		}
		newNode := &glMockNode{
			ID:       newID,
			Name:     newName,
			MimeType: srcNode.MimeType,
			Size:     int64(len(srcNode.Content)),
			Parents:  parents,
			Content:  srcNode.Content,
		}
		m.nodes[newID] = newNode
		resp := m.serializeLocked(newNode)
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(resp)

	case strings.HasPrefix(p, "/files/") && r.Method == http.MethodGet:
		id := strings.TrimPrefix(p, "/files/")
		m.mu.Lock()
		n := m.nodes[id]
		m.mu.Unlock()
		if n == nil {
			http.Error(w, `{"error":{"code":404,"message":"not found"}}`, http.StatusNotFound)
			return
		}
		if r.URL.Query().Get("alt") == "media" {
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte(n.Content))
			return
		}
		m.mu.Lock()
		resp := m.serializeLocked(n)
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(resp)

	default:
		http.Error(w, "unhandled route: "+r.Method+" "+p, http.StatusNotFound)
	}
}

func (m *glMockDriveServer) serializeLocked(n *glMockNode) map[string]any {
	sum := md5.Sum([]byte(n.Content))
	size := n.Size
	if size == 0 && len(n.Content) > 0 {
		size = int64(len(n.Content))
	}
	res := map[string]any{
		"id":          n.ID,
		"name":        n.Name,
		"mimeType":    n.MimeType,
		"size":        fmt.Sprintf("%d", size),
		"trashed":     n.Trashed,
		"md5Checksum": hex.EncodeToString(sum[:]),
		"capabilities": map[string]any{
			"canAddChildren": n.CanAddChild,
			"canEdit":        n.CanEdit,
			"canDelete":      n.CanDelete,
			"canTrash":       n.CanDelete,
		},
	}
	if n.OwnerEmail != "" {
		res["owners"] = []map[string]any{{"emailAddress": n.OwnerEmail}}
	}
	if n.SharingEmail != "" {
		res["sharingUser"] = map[string]any{"emailAddress": n.SharingEmail}
	}
	return res
}

func TestInspectGDriveLink(t *testing.T) {
	mock := newGLMockDriveServer(t)
	mock.add(&glMockNode{
		ID:          "1FolderSharedABC123",
		Name:        "Shared Design",
		MimeType:    FolderMimeType,
		OwnerEmail:  "owner@example.com",
		CanAddChild: true,
		CanDelete:   true,
	})
	mock.add(&glMockNode{
		ID:         "1FileSharedXYZ987",
		Name:       "Report.pdf",
		MimeType:   "application/pdf",
		Size:       2048,
		OwnerEmail: "alice@example.com",
		CanEdit:    false,
	})
	mock.add(&glMockNode{
		ID:       "1TrashedFolder0000",
		Name:     "Old",
		MimeType: FolderMimeType,
		Trashed:  true,
	})

	srv := mock.driveService(t)
	ctx := context.Background()

	if _, err := InspectGDriveLink(ctx, nil, "", "", "https://drive.google.com/drive/folders/1FolderSharedABC123"); err == nil {
		t.Fatal("expected error when srv is nil")
	}

	preview, err := InspectGDriveLink(ctx, srv, "acc1", "me@example.com", "https://drive.google.com/drive/folders/1FolderSharedABC123?resourcekey=0-KeyABC")
	if err != nil {
		t.Fatalf("InspectGDriveLink folder failed: %v", err)
	}
	if !preview.IsFolder || preview.Permission != "rw" || !preview.CanDelete {
		t.Fatalf("unexpected folder preview: %+v", preview)
	}
	if preview.ResourceKey != "0-KeyABC" || preview.OwnerEmail != "owner@example.com" {
		t.Fatalf("unexpected metadata: %+v", preview)
	}
	if len(mock.headers) == 0 || mock.headers[len(mock.headers)-1] != "1FolderSharedABC123/0-KeyABC" {
		t.Fatalf("expected X-Goog-Drive-Resource-Keys header, got %v", mock.headers)
	}

	filePrev, err := InspectGDriveLink(ctx, srv, "acc1", "me@example.com", "https://drive.google.com/file/d/1FileSharedXYZ987/view")
	if err != nil {
		t.Fatalf("InspectGDriveLink file failed: %v", err)
	}
	if filePrev.IsFolder || filePrev.Permission != "ro" {
		t.Fatalf("unexpected file preview: %+v", filePrev)
	}

	if _, err := InspectGDriveLink(ctx, srv, "acc1", "me@example.com", "https://drive.google.com/drive/folders/1TrashedFolder0000"); err == nil {
		t.Fatal("expected error for trashed item")
	}
}

func TestScopedGDriveFileSource_FolderMode(t *testing.T) {
	mock := newGLMockDriveServer(t)
	mock.add(&glMockNode{
		ID:       "1ScopedRootFolder",
		Name:     "Course Material",
		MimeType: FolderMimeType,
	})
	mock.add(&glMockNode{
		ID:       "1SubFolderID",
		Name:     "Slides",
		MimeType: FolderMimeType,
		Parents:  []string{"1ScopedRootFolder"},
	})
	mock.add(&glMockNode{
		ID:           "1SlideFileID",
		Name:         "deck.pdf",
		MimeType:     "application/pdf",
		Parents:      []string{"1SubFolderID"},
		SharingEmail: "prof@example.com",
		Content:      "hello pdf",
	})
	// Root MyDrive file that must NOT show up inside scoped link root
	mock.add(&glMockNode{
		ID:       "1MyOwnRootFile",
		Name:     "private.txt",
		MimeType: "text/plain",
		Parents:  []string{"root"},
	})

	srv := mock.driveService(t)
	src := NewScopedGDriveFileSource(srv, ScopedGDriveOptions{
		RootFolderID: "1ScopedRootFolder",
		ResourceKey:  "0-FolderRK",
		AccountID:    "acc_1",
		Email:        "me@example.com",
	})

	ctx := context.Background()
	entries, err := src.List(ctx, "/")
	if err != nil {
		t.Fatalf("List(/) failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "Slides" {
		t.Fatalf("expected only [Slides] in scoped root (no __shared_with_me__, no my-drive files), got %+v", entries)
	}
	if len(mock.headers) == 0 || mock.headers[0] != "1ScopedRootFolder/0-FolderRK" {
		t.Fatalf("expected resourcekey header on List, got %v", mock.headers)
	}

	subEntries, err := src.List(ctx, "/Slides")
	if err != nil {
		t.Fatalf("List(/Slides) failed: %v", err)
	}
	if len(subEntries) != 1 || subEntries[0].Name != "deck.pdf" || subEntries[0].SharedBy != "prof@example.com" {
		t.Fatalf("unexpected /Slides entries: %+v", subEntries)
	}

	if err := src.Delete(ctx, "/"); err == nil || !strings.Contains(err.Error(), "cannot delete root shared directory") {
		t.Fatalf("expected root delete protection error, got %v", err)
	}
	if err := src.Rename(ctx, "/", "NewName"); err == nil || !strings.Contains(err.Error(), "cannot rename root shared directory") {
		t.Fatalf("expected root rename protection error, got %v", err)
	}
	if err := src.Delete(ctx, "id:1ScopedRootFolder"); err == nil || !strings.Contains(err.Error(), "cannot delete root shared directory") {
		t.Fatalf("expected id root delete protection error, got %v", err)
	}
	if _, err := src.List(ctx, SharedWithMeVirtualPath); err == nil {
		t.Fatal("expected error listing __shared_with_me__ inside scoped link")
	}
}

func TestScopedGDriveFileSource_SingleFileMode(t *testing.T) {
	mock := newGLMockDriveServer(t)
	mock.add(&glMockNode{
		ID:           "1SingleSharedFile",
		Name:         "budget.pdf",
		MimeType:     "application/pdf",
		Content:      "single-file-payload",
		SharingEmail: "finance@example.com",
	})

	srv := mock.driveService(t)
	src := NewScopedGDriveFileSource(srv, ScopedGDriveOptions{
		SingleFileID: "1SingleSharedFile",
		ResourceKey:  "0-SingleRK",
		AccountID:    "acc_1",
		Email:        "me@example.com",
	})
	ctx := context.Background()

	entries, err := src.List(ctx, "/")
	if err != nil {
		t.Fatalf("single file List(/) failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "budget.pdf" || entries[0].IsDir {
		t.Fatalf("unexpected single file entries: %+v", entries)
	}

	stRoot, err := src.Stat(ctx, "/")
	if err != nil || !stRoot.IsDir {
		t.Fatalf("Stat(/) failed: entry=%+v err=%v", stRoot, err)
	}
	stFile, err := src.Stat(ctx, "/budget.pdf")
	if err != nil || stFile.DriveID != "1SingleSharedFile" {
		t.Fatalf("Stat(/budget.pdf) failed: entry=%+v err=%v", stFile, err)
	}

	var buf bytes.Buffer
	if err := src.Download(ctx, "/budget.pdf", &buf, nil); err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if buf.String() != "single-file-payload" {
		t.Fatalf("downloaded %q, want %q", buf.String(), "single-file-payload")
	}

	if err := src.Upload(ctx, strings.NewReader("x"), "/new.txt", 1, nil, nil); err == nil || !strings.Contains(err.Error(), "single-file shared link") {
		t.Fatalf("expected single-file Upload rejection, got %v", err)
	}
	if err := src.CreateDirectory(ctx, "/dir"); err == nil || !strings.Contains(err.Error(), "single-file shared link") {
		t.Fatalf("expected single-file MkDir rejection, got %v", err)
	}
	if _, err := src.Stat(ctx, "/other.pdf"); err == nil || !os.IsNotExist(err) {
		t.Fatalf("expected NotExist for non-matching file, got %v", err)
	}
}

func TestScopedGDriveFileSource_ServerSideCopyToMainDrive(t *testing.T) {
	mock := newGLMockDriveServer(t)
	mock.add(&glMockNode{
		ID:       "1ScopedFolderCopy",
		Name:     "Shared Src",
		MimeType: FolderMimeType,
	})
	mock.add(&glMockNode{
		ID:       "1SrcFileToCopy",
		Name:     "notes.txt",
		MimeType: "text/plain",
		Parents:  []string{"1ScopedFolderCopy"},
		Content:  "copy-me",
	})
	mock.add(&glMockNode{
		ID:       "1DestFolderID",
		Name:     "Dest",
		MimeType: FolderMimeType,
		Parents:  []string{"root"},
	})

	srv := mock.driveService(t)
	srcScoped := NewScopedGDriveFileSource(srv, ScopedGDriveOptions{
		RootFolderID: "1ScopedFolderCopy",
		ResourceKey:  "0-CopyRK",
		AccountID:    "acc_1",
		Email:        "me@example.com",
	})
	tgtMain := NewGDriveFileSourceWithAccount(srv, "acc_1", "me@example.com")

	ctx := context.Background()
	copied, err := srcScoped.ServerSideCopyTo(ctx, tgtMain, "/notes.txt", "/Dest", "notes.txt")
	if err != nil {
		t.Fatalf("ServerSideCopyTo failed: %v", err)
	}
	if copied == nil || copied.Name != "notes.txt" {
		t.Fatalf("unexpected copied file: %+v", copied)
	}
	if len(mock.copied) != 1 || mock.copied[0] != "1SrcFileToCopy" {
		t.Fatalf("expected Files.Copy for 1SrcFileToCopy, got %v", mock.copied)
	}
}

func TestManager_GDriveLinkProfileLifecycle(t *testing.T) {
	mock := newGLMockDriveServer(t)
	mock.add(&glMockNode{
		ID:       "1DynFolderID",
		Name:     "Dyn",
		MimeType: FolderMimeType,
	})
	mock.add(&glMockNode{
		ID:       "1DynChildFile",
		Name:     "hello.txt",
		MimeType: "text/plain",
		Parents:  []string{"1DynFolderID"},
	})

	mgr := NewManager(nil, nil, nil)
	profile := config.RemoteServerProfile{
		ID:             "gdlink_prof_1",
		Name:           "Shared Course",
		Protocol:       "gdrive_link",
		ShareURL:       "https://drive.google.com/drive/folders/1DynFolderID",
		DriveItemID:    "1DynFolderID",
		DriveAccountID: "acc_late",
	}

	// Register profile BEFORE Drive account is connected (matches app startup order)
	if reg := mgr.RegisterRemoteProfile(profile); reg == nil {
		t.Fatal("expected non-nil FileSource when registering gdrive_link profile")
	}

	gotSrc, err := mgr.GetSource("gdlink_prof_1")
	if err != nil || gotSrc == nil {
		t.Fatalf("GetSource failed: src=%v err=%v", gotSrc, err)
	}
	if gotSrc.Kind() != SourceGDrive {
		t.Fatalf("Kind() = %q, want %q", gotSrc.Kind(), SourceGDrive)
	}

	// Now connect the Drive account dynamically
	srv := mock.driveService(t)
	mgr.RegisterGDriveAccount("acc_late", "late@example.com", srv)

	entries, err := gotSrc.List(context.Background(), "/")
	if err != nil {
		t.Fatalf("List after late account registration failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "hello.txt" {
		t.Fatalf("unexpected entries after dynamic resolution: %+v", entries)
	}

	mgr.RemoveRemoteProfile("gdlink_prof_1")
	if _, err := mgr.GetSource("gdlink_prof_1"); err == nil {
		t.Fatal("expected error getting removed gdrive_link profile")
	}
}

func TestScopedGDriveFileSource_QuotaAndSharedDriveDynamicResolver(t *testing.T) {
	mock := newGLMockDriveServer(t)
	mock.add(&glMockNode{
		ID:       "1DynQuotaFolder",
		Name:     "Shared Target",
		MimeType: FolderMimeType,
	})
	srv := mock.driveService(t)

	// Mimic gdrive_link source: static s.srv is nil, service resolved dynamically.
	src := NewScopedGDriveFileSource(nil, ScopedGDriveOptions{
		RootFolderID: "1DynQuotaFolder",
		ResourceKey:  "0-QuotaRK",
		ServiceResolver: func() (*drive.Service, string, string) {
			return srv, "acc_dyn", "dyn@example.com"
		},
	})

	ctx := context.Background()
	inShared, err := src.TargetInSharedDrive(ctx, "/")
	if err != nil {
		t.Fatalf("TargetInSharedDrive(/) failed: %v", err)
	}
	if inShared {
		t.Fatalf("TargetInSharedDrive(/) = true, want false")
	}
	if len(mock.headers) == 0 || mock.headers[len(mock.headers)-1] != "1DynQuotaFolder/0-QuotaRK" {
		t.Fatalf("expected X-Goog-Drive-Resource-Keys header on TargetInSharedDrive, got %v", mock.headers)
	}

	limit, usage, err := src.StorageQuota(ctx)
	if err != nil {
		t.Fatalf("StorageQuota failed: %v", err)
	}
	if limit != 16106127360 || usage != 1048576 {
		t.Fatalf("StorageQuota = (%d, %d), want (16106127360, 1048576)", limit, usage)
	}
}
