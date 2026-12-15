package ncommander

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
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

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

type swmRecordedReq struct {
	Method string
	Path   string
	Query  url.Values
	Body   string
}

type swmMockFile struct {
	ID           string
	Name         string
	MimeType     string
	Size         int64
	Md5Checksum  string
	Parents      []string
	SharedWithMe bool
	SharingEmail string
	OwnerEmail   string
	CanShare     bool
	WebViewLink  string
	Content      string
	Trashed      bool
}

type swmMockServer struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	files  map[string]*swmMockFile
	perms  map[string][]map[string]any
	reqs   []swmRecordedReq
	seq    int
	writes int
}

func newSWMMockServer(t *testing.T) *swmMockServer {
	t.Helper()
	m := &swmMockServer{
		t:     t,
		files: make(map[string]*swmMockFile),
		perms: make(map[string][]map[string]any),
	}
	m.srv = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *swmMockServer) addFile(f *swmMockFile) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if f.WebViewLink == "" {
		f.WebViewLink = "https://drive.google.com/file/d/" + f.ID + "/view"
	}
	if f.Content != "" && f.Md5Checksum == "" {
		sum := md5.Sum([]byte(f.Content))
		f.Md5Checksum = hex.EncodeToString(sum[:])
		f.Size = int64(len(f.Content))
	}
	m.files[f.ID] = f
}

func (m *swmMockServer) source(t *testing.T, accountID, email string) *GDriveFileSource {
	t.Helper()
	svc, err := drive.NewService(
		context.Background(),
		option.WithHTTPClient(m.srv.Client()),
		option.WithEndpoint(m.srv.URL+"/"),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("drive.NewService failed: %v", err)
	}
	return NewGDriveFileSourceWithAccount(svc, accountID, email)
}

func (m *swmMockServer) service(t *testing.T) *drive.Service {
	t.Helper()
	svc, err := drive.NewService(
		context.Background(),
		option.WithHTTPClient(m.srv.Client()),
		option.WithEndpoint(m.srv.URL+"/"),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("drive.NewService failed: %v", err)
	}
	return svc
}

func (m *swmMockServer) requests() []swmRecordedReq {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]swmRecordedReq(nil), m.reqs...)
}

func (m *swmMockServer) writeCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.writes
}

func (m *swmMockServer) resetCounters() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reqs = nil
	m.writes = 0
}

func (m *swmMockServer) toDriveJSON(f *swmMockFile) map[string]any {
	out := map[string]any{
		"id":          f.ID,
		"name":        f.Name,
		"mimeType":    f.MimeType,
		"size":        fmt.Sprintf("%d", f.Size),
		"md5Checksum": f.Md5Checksum,
		"webViewLink": f.WebViewLink,
		"trashed":     f.Trashed,
		"capabilities": map[string]any{
			"canShare": f.CanShare,
		},
	}
	if f.SharingEmail != "" {
		out["sharingUser"] = map[string]any{"emailAddress": f.SharingEmail}
	}
	if f.OwnerEmail != "" {
		out["owners"] = []map[string]any{{"emailAddress": f.OwnerEmail}}
	}
	return out
}

func (m *swmMockServer) handle(w http.ResponseWriter, r *http.Request) {
	var bodyBytes []byte
	if r.Body != nil {
		bodyBytes, _ = io.ReadAll(r.Body)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	cleanPath := strings.TrimPrefix(r.URL.Path, "/upload")
	cleanPath = strings.TrimPrefix(cleanPath, "/drive/v3")
	m.reqs = append(m.reqs, swmRecordedReq{
		Method: r.Method,
		Path:   cleanPath,
		Query:  r.URL.Query(),
		Body:   string(bodyBytes),
	})

	if r.Method != http.MethodGet {
		m.writes++
	}

	parts := strings.Split(strings.Trim(cleanPath, "/"), "/")

	switch {
	case cleanPath == "/about" && r.Method == http.MethodGet:
		shareWriteJSON(w, http.StatusOK, map[string]any{
			"user": map[string]any{"emailAddress": "me@example.org", "permissionId": "perm-me"},
		})

	case cleanPath == "/files/generateIds" && r.Method == http.MethodGet:
		m.seq++
		shareWriteJSON(w, http.StatusOK, map[string]any{
			"kind":  "drive#generatedIds",
			"space": "drive",
			"ids":   []string{fmt.Sprintf("gen_%d", m.seq)},
		})

	case cleanPath == "/files" && r.Method == http.MethodGet:
		q := r.URL.Query().Get("q")
		isSharedQuery := strings.Contains(q, "sharedWithMe = true")
		var parentFilter string
		if idx := strings.Index(q, "' in parents"); idx > 0 {
			prefix := q[:idx]
			if qIdx := strings.LastIndex(prefix, "'"); qIdx >= 0 {
				parentFilter = prefix[qIdx+1:]
			}
		}
		var nameFilter string
		if idx := strings.Index(q, "name = '"); idx >= 0 {
			rest := q[idx+len("name = '"):]
			if end := strings.Index(rest, "'"); end >= 0 {
				nameFilter = strings.ReplaceAll(rest[:end], `\'`, `'`)
			}
		}
		foldersOnly := strings.Contains(q, "mimeType = '"+FolderMimeType+"'")

		var out []map[string]any
		for _, f := range m.files {
			if f.Trashed {
				continue
			}
			if isSharedQuery {
				if !f.SharedWithMe {
					continue
				}
			} else if parentFilter != "" {
				matchedParent := false
				for _, p := range f.Parents {
					if p == parentFilter {
						matchedParent = true
						break
					}
				}
				if !matchedParent {
					continue
				}
			}
			if nameFilter != "" && f.Name != nameFilter {
				continue
			}
			if foldersOnly && f.MimeType != FolderMimeType {
				continue
			}
			out = append(out, m.toDriveJSON(f))
		}
		shareWriteJSON(w, http.StatusOK, map[string]any{"files": out})

	case cleanPath == "/files" && r.Method == http.MethodPost:
		// Both metadata-only Create (mkdir) and multipart Upload
		bodyStr := string(bodyBytes)
		var meta struct {
			ID       string   `json:"id"`
			Name     string   `json:"name"`
			MimeType string   `json:"mimeType"`
			Parents  []string `json:"parents"`
		}
		// Extract JSON part if multipart
		if idx := strings.Index(bodyStr, "{"); idx >= 0 {
			if end := strings.Index(bodyStr[idx:], "}"); end >= 0 {
				_ = json.Unmarshal([]byte(bodyStr[idx:idx+end+1]), &meta)
			}
		}
		if meta.ID == "" {
			m.seq++
			meta.ID = fmt.Sprintf("created_%d", m.seq)
		}
		if meta.MimeType == "" {
			meta.MimeType = "text/plain"
		}
		var content string
		if strings.Contains(r.URL.Query().Get("uploadType"), "multipart") {
			// Extract second part payload (after second blank line)
			boundaryIdx := strings.Index(bodyStr, "\r\n\r\n")
			if boundaryIdx >= 0 {
				rest := bodyStr[boundaryIdx+4:]
				secondBlank := strings.Index(rest, "\r\n\r\n")
				if secondBlank >= 0 {
					payload := rest[secondBlank+4:]
					if endBoundary := strings.Index(payload, "\r\n--"); endBoundary >= 0 {
						content = payload[:endBoundary]
					}
				}
			}
		}
		sum := md5.Sum([]byte(content))
		nf := &swmMockFile{
			ID:          meta.ID,
			Name:        meta.Name,
			MimeType:    meta.MimeType,
			Parents:     meta.Parents,
			Content:     content,
			Size:        int64(len(content)),
			Md5Checksum: hex.EncodeToString(sum[:]),
		}
		if meta.MimeType == FolderMimeType {
			nf.Size = 0
			nf.Md5Checksum = ""
		}
		m.files[nf.ID] = nf
		shareWriteJSON(w, http.StatusOK, m.toDriveJSON(nf))

	case len(parts) == 2 && parts[0] == "files" && r.Method == http.MethodGet:
		id := parts[1]
		f, ok := m.files[id]
		if !ok || f.Trashed {
			shareWriteJSON(w, http.StatusNotFound, map[string]any{
				"error": map[string]any{"code": 404, "message": "not found", "errors": []map[string]any{{"reason": "notFound"}}},
			})
			return
		}
		if r.URL.Query().Get("alt") == "media" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(f.Content))
			return
		}
		shareWriteJSON(w, http.StatusOK, m.toDriveJSON(f))

	case len(parts) == 2 && parts[0] == "files" && (r.Method == http.MethodPatch || r.Method == http.MethodPut):
		id := parts[1]
		f, ok := m.files[id]
		if !ok {
			shareWriteJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": 404, "message": "not found"}})
			return
		}
		var patch struct {
			Name    string `json:"name"`
			Trashed *bool  `json:"trashed"`
		}
		_ = json.Unmarshal(bodyBytes, &patch)
		if patch.Name != "" {
			f.Name = patch.Name
		}
		if patch.Trashed != nil {
			f.Trashed = *patch.Trashed
		}
		if addP := r.URL.Query().Get("addParents"); addP != "" {
			f.Parents = append(f.Parents, strings.Split(addP, ",")...)
		}
		if remP := r.URL.Query().Get("removeParents"); remP != "" {
			var kept []string
			for _, p := range f.Parents {
				if p != remP {
					kept = append(kept, p)
				}
			}
			f.Parents = kept
		}
		shareWriteJSON(w, http.StatusOK, m.toDriveJSON(f))

	case len(parts) == 3 && parts[0] == "files" && parts[2] == "copy" && r.Method == http.MethodPost:
		srcID := parts[1]
		srcF, ok := m.files[srcID]
		if !ok {
			shareWriteJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": 404, "message": "not found"}})
			return
		}
		var reqBody struct {
			ID      string   `json:"id"`
			Name    string   `json:"name"`
			Parents []string `json:"parents"`
		}
		_ = json.Unmarshal(bodyBytes, &reqBody)
		if reqBody.ID == "" {
			m.seq++
			reqBody.ID = fmt.Sprintf("copy_%d", m.seq)
		}
		if reqBody.Name == "" {
			reqBody.Name = srcF.Name
		}
		cp := &swmMockFile{
			ID:          reqBody.ID,
			Name:        reqBody.Name,
			MimeType:    srcF.MimeType,
			Parents:     reqBody.Parents,
			Content:     srcF.Content,
			Size:        srcF.Size,
			Md5Checksum: srcF.Md5Checksum,
		}
		m.files[cp.ID] = cp
		shareWriteJSON(w, http.StatusOK, m.toDriveJSON(cp))

	case len(parts) == 3 && parts[0] == "files" && parts[2] == "permissions":
		fileID := parts[1]
		if r.Method == http.MethodGet {
			shareWriteJSON(w, http.StatusOK, map[string]any{"permissions": m.perms[fileID]})
			return
		}
		if r.Method == http.MethodPost {
			var p map[string]any
			_ = json.Unmarshal(bodyBytes, &p)
			m.seq++
			p["id"] = fmt.Sprintf("perm_%d", m.seq)
			m.perms[fileID] = append(m.perms[fileID], p)
			shareWriteJSON(w, http.StatusOK, p)
			return
		}

	default:
		shareWriteJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": 404, "message": "unhandled " + cleanPath}})
	}
}

func seedSWMFixture(t *testing.T) (*swmMockServer, *GDriveFileSource) {
	t.Helper()
	mock := newSWMMockServer(t)
	mock.addFile(&swmMockFile{
		ID: "my_folder_1", Name: "MyFolder", MimeType: FolderMimeType, Parents: []string{"root"},
	})
	mock.addFile(&swmMockFile{
		ID: "my_file_1", Name: "notes.txt", MimeType: "text/plain", Parents: []string{"root"}, Content: "hello my drive",
	})
	mock.addFile(&swmMockFile{
		ID: "sf1", Name: "SharedFolder", MimeType: FolderMimeType, SharedWithMe: true,
		SharingEmail: "sharer@example.com", OwnerEmail: "owner@example.com", CanShare: true,
	})
	mock.addFile(&swmMockFile{
		ID: "sfile_top", Name: "shared_file.txt", MimeType: "text/plain", SharedWithMe: true,
		OwnerEmail: "owner_only@example.com", Content: "top shared content", CanShare: true,
	})
	mock.addFile(&swmMockFile{
		ID: "sub1", Name: "Sub", MimeType: FolderMimeType, Parents: []string{"sf1"},
		SharingEmail: "sub_sharer@example.com", CanShare: true,
	})
	mock.addFile(&swmMockFile{
		ID: "sf_file1", Name: "file.txt", MimeType: "text/plain", Parents: []string{"sf1"},
		Content: "inside shared folder", SharingEmail: "doc_sharer@example.com", CanShare: true,
	})
	mock.addFile(&swmMockFile{
		ID: "sub_file1", Name: "deep.txt", MimeType: "text/plain", Parents: []string{"sub1"},
		Content: "deep shared content", OwnerEmail: "deep_owner@example.com", CanShare: true,
	})
	return mock, mock.source(t, "acc1", "me@example.org")
}

func TestSharedWithMe_ListRootPrependsVirtualAndNoCollision(t *testing.T) {
	ctx := context.Background()

	t.Run("non-empty root prepends virtual folder first", func(t *testing.T) {
		mock, src := seedSWMFixture(t)
		mock.addFile(&swmMockFile{
			ID: "real_same_name", Name: SharedWithMeDisplayName, MimeType: FolderMimeType, Parents: []string{"root"},
		})

		entries, err := src.List(ctx, "/")
		if err != nil {
			t.Fatalf("List('/') failed: %v", err)
		}
		if len(entries) != 4 {
			t.Fatalf("expected 4 entries (1 virtual + 3 real), got %d", len(entries))
		}
		v := entries[0]
		if v.Name != SharedWithMeDisplayName || v.FullPath != SharedWithMeVirtualPath || v.DriveID != SharedWithMeVirtualID || !v.IsDir || !v.IsVirtual || v.MimeType != FolderMimeType {
			t.Fatalf("unexpected virtual entry at index 0: %+v", v)
		}
		for i := 1; i < len(entries); i++ {
			if entries[i].IsVirtual {
				t.Fatalf("unexpected virtual flag on real entry %+v", entries[i])
			}
		}

		// Real My Drive folder named "Benimle Paylaşılanlar" must not collide with __shared_with_me__
		realID, err := src.ResolveFolderID(ctx, "/"+SharedWithMeDisplayName)
		if err != nil {
			t.Fatalf("ResolveFolderID real folder failed: %v", err)
		}
		if realID != "real_same_name" {
			t.Fatalf("expected real_same_name, got %q", realID)
		}
		vID, err := src.ResolveFolderID(ctx, SharedWithMeVirtualPath)
		if err != nil || vID != SharedWithMeVirtualID {
			t.Fatalf("expected %q, got %q (err=%v)", SharedWithMeVirtualID, vID, err)
		}
	})

	t.Run("empty root still returns virtual folder", func(t *testing.T) {
		mock := newSWMMockServer(t)
		src := mock.source(t, "acc1", "me@example.org")

		entries, err := src.List(ctx, "/")
		if err != nil {
			t.Fatalf("List('/') on empty drive failed: %v", err)
		}
		if len(entries) != 1 || !entries[0].IsVirtual || entries[0].DriveID != SharedWithMeVirtualID {
			t.Fatalf("expected single virtual entry on empty root, got %+v", entries)
		}
	})
}

func TestSharedWithMe_ListVirtualRootAndSharedByPrecedence(t *testing.T) {
	ctx := context.Background()
	mock, src := seedSWMFixture(t)

	for _, pathVariant := range []string{SharedWithMeVirtualPath, SharedWithMeVirtualID, "id:" + SharedWithMeVirtualID} {
		mock.resetCounters()
		src.ClearFolderCache()

		entries, err := src.List(ctx, pathVariant)
		if err != nil {
			t.Fatalf("List(%q) failed: %v", pathVariant, err)
		}
		if len(entries) != 2 {
			t.Fatalf("List(%q): expected 2 shared entries, got %d", pathVariant, len(entries))
		}

		byName := map[string]FileEntry{}
		for _, e := range entries {
			byName[e.Name] = e
		}
		sf, ok := byName["SharedFolder"]
		if !ok || !sf.IsDir || sf.FullPath != "/__shared_with_me__/SharedFolder" || sf.SharedBy != "sharer@example.com" {
			t.Fatalf("unexpected SharedFolder entry for %q: %+v", pathVariant, sf)
		}
		sfile, ok := byName["shared_file.txt"]
		if !ok || sfile.IsDir || sfile.FullPath != "/__shared_with_me__/shared_file.txt" || sfile.SharedBy != "owner_only@example.com" {
			t.Fatalf("unexpected shared_file.txt entry for %q: %+v", pathVariant, sfile)
		}

		// Verify query parameters on Files.List
		var listReq *swmRecordedReq
		for _, r := range mock.requests() {
			if r.Method == http.MethodGet && r.Path == "/files" {
				rcopy := r
				listReq = &rcopy
				break
			}
			if r.Method == http.MethodGet && r.Path == "/files/"+SharedWithMeVirtualID {
				t.Fatalf("unexpected Files.Get(%s) during List(%q)", SharedWithMeVirtualID, pathVariant)
			}
		}
		if listReq == nil {
			t.Fatalf("List(%q): expected Files.List request", pathVariant)
		}
		if gotQ := listReq.Query.Get("q"); gotQ != "sharedWithMe = true and trashed = false" {
			t.Fatalf("List(%q): expected sharedWithMe query, got %q", pathVariant, gotQ)
		}
		if listReq.Query.Get("supportsAllDrives") != "true" || listReq.Query.Get("includeItemsFromAllDrives") != "true" {
			t.Fatalf("List(%q): missing supportsAllDrives/includeItemsFromAllDrives: %v", pathVariant, listReq.Query)
		}
		fields := listReq.Query.Get("fields")
		if !strings.Contains(fields, "sharingUser") || !strings.Contains(fields, "owners") {
			t.Fatalf("List(%q): fields missing sharingUser/owners: %q", pathVariant, fields)
		}
	}

	// Subfolder listing uses real folder ID and propagates SharedBy
	subEntries, err := src.List(ctx, "/__shared_with_me__/SharedFolder")
	if err != nil {
		t.Fatalf("List subfolder failed: %v", err)
	}
	if len(subEntries) != 2 {
		t.Fatalf("expected 2 entries in SharedFolder, got %d", len(subEntries))
	}
	for _, e := range subEntries {
		if e.Name == "file.txt" && e.SharedBy != "doc_sharer@example.com" {
			t.Fatalf("expected file.txt SharedBy=doc_sharer@example.com, got %q", e.SharedBy)
		}
	}
}

func TestSharedWithMe_PathResolutionStatAndExists_ColdAndWarm(t *testing.T) {
	ctx := context.Background()

	runCheck := func(t *testing.T, warmRoot, warmVirtual bool) {
		mock, src := seedSWMFixture(t)
		if warmRoot {
			if _, err := src.List(ctx, "/"); err != nil {
				t.Fatalf("warm List('/') failed: %v", err)
			}
		}
		if warmVirtual {
			if _, err := src.List(ctx, SharedWithMeVirtualPath); err != nil {
				t.Fatalf("warm List(virtual) failed: %v", err)
			}
		}

		for _, vr := range []string{SharedWithMeVirtualPath, SharedWithMeVirtualID, "id:" + SharedWithMeVirtualID, "id:/" + SharedWithMeVirtualID} {
			id, err := src.ResolveFolderID(ctx, vr)
			if err != nil || id != SharedWithMeVirtualID {
				t.Fatalf("ResolveFolderID(%q) = (%q, %v)", vr, id, err)
			}
			st, err := src.Stat(ctx, vr)
			if err != nil || !st.IsDir || !st.IsVirtual || st.DriveID != SharedWithMeVirtualID {
				t.Fatalf("Stat(%q) = (%+v, %v)", vr, st, err)
			}
			ok, err := src.Exists(ctx, vr)
			if err != nil || !ok {
				t.Fatalf("Exists(%q) = (%v, %v)", vr, ok, err)
			}
		}

		// Subfolder resolution
		sfID, err := src.ResolveFolderID(ctx, "/__shared_with_me__/SharedFolder")
		if err != nil || sfID != "sf1" {
			t.Fatalf("ResolveFolderID(SharedFolder) = (%q, %v)", sfID, err)
		}
		subID, err := src.ResolveFolderID(ctx, "/__shared_with_me__/SharedFolder/Sub")
		if err != nil || subID != "sub1" {
			t.Fatalf("ResolveFolderID(Sub) = (%q, %v)", subID, err)
		}

		// File resolution (top-level shared & deep nested)
		topFileID, topMeta, err := src.resolveFileID(ctx, "/__shared_with_me__/shared_file.txt")
		if err != nil || topFileID != "sfile_top" || topMeta == nil {
			t.Fatalf("resolveFileID(shared_file.txt) = (%q, %v)", topFileID, err)
		}
		deepID, _, err := src.resolveFileID(ctx, "/__shared_with_me__/SharedFolder/Sub/deep.txt")
		if err != nil || deepID != "sub_file1" {
			t.Fatalf("resolveFileID(deep.txt) = (%q, %v)", deepID, err)
		}
		stDeep, err := src.Stat(ctx, "/__shared_with_me__/SharedFolder/Sub/deep.txt")
		if err != nil || stDeep.DriveID != "sub_file1" || stDeep.SharedBy != "deep_owner@example.com" {
			t.Fatalf("Stat(deep.txt) = (%+v, %v)", stDeep, err)
		}

		// Missing folder under virtual root returns os.ErrNotExist
		_, err = src.ResolveFolderID(ctx, "/__shared_with_me__/DoesNotExist")
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected os.ErrNotExist for missing shared folder, got %v", err)
		}

		// Ensure Files.Get(__shared_with_me__) was NEVER called
		for _, r := range mock.requests() {
			if r.Path == "/files/"+SharedWithMeVirtualID {
				t.Fatalf("forbidden API request to /files/%s: %+v", SharedWithMeVirtualID, r)
			}
		}
	}

	t.Run("cold", func(t *testing.T) { runCheck(t, false, false) })
	t.Run("warm_root_authoritative", func(t *testing.T) { runCheck(t, true, false) })
	t.Run("warm_both_authoritative", func(t *testing.T) { runCheck(t, true, true) })
}

func TestSharedWithMe_VirtualRootWriteDeleteRenameMoveProtection(t *testing.T) {
	ctx := context.Background()
	mock, src := seedSWMFixture(t)
	_, dst := seedSWMFixture(t)
	mock.resetCounters()

	// 1. Upload & SaveContent to virtual root or directly inside virtual root
	if err := src.Upload(ctx, strings.NewReader("abc"), "/__shared_with_me__/x.txt", 3, nil, nil); err == nil {
		t.Fatal("expected Upload to /__shared_with_me__/x.txt to fail")
	}
	if err := src.SaveContent(ctx, "/__shared_with_me__/x.txt", "abc"); err == nil {
		t.Fatal("expected SaveContent to /__shared_with_me__/x.txt to fail")
	}
	if err := src.Upload(ctx, strings.NewReader("abc"), "/__shared_with_me__", 3, nil, nil); err == nil {
		t.Fatal("expected Upload to /__shared_with_me__ to fail")
	}

	// 2. CreateDirectory / EnsureDirectory / CreateDirectoryTracked on virtual root and non-existent top-level dir
	for _, dirPath := range []string{SharedWithMeVirtualPath, SharedWithMeVirtualID, "/__shared_with_me__/NewDir"} {
		if err := src.CreateDirectory(ctx, dirPath); err == nil {
			t.Fatalf("expected CreateDirectory(%q) to fail", dirPath)
		}
		if _, err := src.EnsureDirectory(ctx, dirPath); err == nil {
			t.Fatalf("expected EnsureDirectory(%q) to fail", dirPath)
		}
		if _, err := src.CreateDirectoryTracked(ctx, dirPath); err == nil {
			t.Fatalf("expected CreateDirectoryTracked(%q) to fail", dirPath)
		}
	}

	// 3. Delete / RemoveEmptyDirectory / RemoveCreatedEmptyDirectory / Rename / Download / GetContent / OpenDefault
	for _, vr := range []string{SharedWithMeVirtualPath, SharedWithMeVirtualID, "id:" + SharedWithMeVirtualID} {
		if err := src.Delete(ctx, vr); err == nil {
			t.Fatalf("expected Delete(%q) to fail", vr)
		}
		if err := src.RemoveEmptyDirectory(ctx, vr); err == nil {
			t.Fatalf("expected RemoveEmptyDirectory(%q) to fail", vr)
		}
		if err := src.Rename(ctx, vr, "hacked"); err == nil {
			t.Fatalf("expected Rename(%q) to fail", vr)
		}
		if err := src.Download(ctx, vr, io.Discard, nil); err == nil {
			t.Fatalf("expected Download(%q) to fail", vr)
		}
		if _, err := src.GetContent(ctx, vr); err == nil {
			t.Fatalf("expected GetContent(%q) to fail", vr)
		}
		if err := src.OpenDefault(ctx, vr); err == nil {
			t.Fatalf("expected OpenDefault(%q) to fail", vr)
		}
	}
	if err := src.RemoveCreatedEmptyDirectory(ctx, CreatedDir{Path: SharedWithMeVirtualPath, ID: SharedWithMeVirtualID}); err == nil {
		t.Fatal("expected RemoveCreatedEmptyDirectory on virtual ID to fail")
	}

	// 4. ServerSideCopy / ServerSideMove / CrossAccount* targeting or sourcing virtual root
	if _, err := src.ServerSideCopy(ctx, SharedWithMeVirtualPath, "/MyFolder", "copy"); err == nil {
		t.Fatal("expected ServerSideCopy from virtual root to fail")
	}
	if _, err := src.ServerSideCopy(ctx, "/notes.txt", SharedWithMeVirtualPath, "copy.txt"); err == nil {
		t.Fatal("expected ServerSideCopy into virtual root to fail")
	}
	if _, err := src.ServerSideMove(ctx, SharedWithMeVirtualPath, "/MyFolder", "mv"); err == nil {
		t.Fatal("expected ServerSideMove from virtual root to fail")
	}
	if _, err := src.ServerSideMove(ctx, "/notes.txt", SharedWithMeVirtualPath, "mv.txt"); err == nil {
		t.Fatal("expected ServerSideMove into virtual root to fail")
	}
	if _, err := src.ServerSideMove(ctx, "/__shared_with_me__/shared_file.txt", "/MyFolder", "mv.txt"); err == nil {
		t.Fatal("expected ServerSideMove of top-level shared item out of virtual root to fail")
	}
	if _, err := src.CrossAccountServerSideCopy(ctx, dst, "/notes.txt", SharedWithMeVirtualPath, "x.txt"); err == nil {
		t.Fatal("expected CrossAccountServerSideCopy into virtual root to fail")
	}
	if _, err := src.CrossAccountServerSideMove(ctx, dst, SharedWithMeVirtualPath, "/MyFolder", "x", true); err == nil {
		t.Fatal("expected CrossAccountServerSideMove from virtual root to fail")
	}

	// 5. TargetInSharedDrive must not hit Files.Get(__shared_with_me__)
	inShared, err := src.TargetInSharedDrive(ctx, SharedWithMeVirtualPath)
	if err != nil || inShared {
		t.Fatalf("TargetInSharedDrive(virtual) = (%v, %v), want (false, nil)", inShared, err)
	}

	// Assert ZERO mutating HTTP requests and ZERO /files/__shared_with_me__ requests occurred!
	if gotWrites := mock.writeCount(); gotWrites != 0 {
		t.Fatalf("expected 0 write HTTP calls during virtual root protection checks, got %d (%+v)", gotWrites, mock.requests())
	}
	for _, r := range mock.requests() {
		if r.Path == "/files/"+SharedWithMeVirtualID {
			t.Fatalf("unexpected Files.Get(%s): %+v", SharedWithMeVirtualID, r)
		}
	}
}

func TestSharedWithMe_SharedSubfolderOperationsSucceed(t *testing.T) {
	ctx := context.Background()
	mock, src := seedSWMFixture(t)

	// 1. CreateDirectoryTracked on EXISTING shared folder resolves without creating or reporting onCreated
	createdExisting, err := src.CreateDirectoryTracked(ctx, "/__shared_with_me__/SharedFolder")
	if err != nil {
		t.Fatalf("CreateDirectoryTracked(existing SharedFolder) failed: %v", err)
	}
	if len(createdExisting) != 0 {
		t.Fatalf("expected 0 created dirs for existing SharedFolder, got %+v", createdExisting)
	}

	// 2. CreateDirectoryTracked on NEW nested subfolder creates only NewSub under sf1
	createdNested, err := src.CreateDirectoryTracked(ctx, "/__shared_with_me__/SharedFolder/NewSub")
	if err != nil {
		t.Fatalf("CreateDirectoryTracked(SharedFolder/NewSub) failed: %v", err)
	}
	if len(createdNested) != 1 || createdNested[0].Path != "/__shared_with_me__/SharedFolder/NewSub" {
		t.Fatalf("expected 1 created dir NewSub, got %+v", createdNested)
	}

	// 3. Upload into SharedFolder
	payload := "uploaded into shared folder"
	if err := src.Upload(ctx, strings.NewReader(payload), "/__shared_with_me__/SharedFolder/up.txt", int64(len(payload)), nil, nil); err != nil {
		t.Fatalf("Upload into SharedFolder failed: %v", err)
	}

	// 4. Download from SharedFolder
	var dlBuf bytes.Buffer
	if err := src.Download(ctx, "/__shared_with_me__/SharedFolder/file.txt", &dlBuf, nil); err != nil {
		t.Fatalf("Download from SharedFolder failed: %v", err)
	}
	if dlBuf.String() != "inside shared folder" {
		t.Fatalf("unexpected downloaded content: %q", dlBuf.String())
	}

	// 5. ServerSideCopy from SharedFolder to MyFolder
	cpFile, err := src.ServerSideCopy(ctx, "/__shared_with_me__/SharedFolder/file.txt", "/MyFolder", "copied_from_shared.txt")
	if err != nil || cpFile == nil || cpFile.Name != "copied_from_shared.txt" {
		t.Fatalf("ServerSideCopy from SharedFolder failed: (%+v, %v)", cpFile, err)
	}

	// 6. ServerSideMove inside SharedFolder -> Sub
	mock.resetCounters()
	mvFile, err := src.ServerSideMove(ctx, "/__shared_with_me__/SharedFolder/file.txt", "/__shared_with_me__/SharedFolder/Sub", "")
	if err != nil || mvFile == nil {
		t.Fatalf("ServerSideMove inside SharedFolder failed: (%+v, %v)", mvFile, err)
	}
	var sawMovePatch bool
	for _, r := range mock.requests() {
		if r.Method == http.MethodPatch && r.Path == "/files/sf_file1" {
			sawMovePatch = true
			if r.Query.Get("removeParents") != "sf1" || r.Query.Get("addParents") != "sub1" || r.Query.Get("supportsAllDrives") != "true" {
				t.Fatalf("unexpected ServerSideMove query params: %v", r.Query)
			}
		}
	}
	if !sawMovePatch {
		t.Fatal("expected PATCH /files/sf_file1 for ServerSideMove")
	}

	// 7. Rename & Delete inside SharedFolder/Sub
	if err := src.Rename(ctx, "/__shared_with_me__/SharedFolder/Sub/deep.txt", "deep_renamed.txt"); err != nil {
		t.Fatalf("Rename inside SharedFolder/Sub failed: %v", err)
	}
	if err := src.Delete(ctx, "/__shared_with_me__/SharedFolder/Sub/deep_renamed.txt"); err != nil {
		t.Fatalf("Delete inside SharedFolder/Sub failed: %v", err)
	}
}

func TestSharedWithMe_TransferEngineGuards(t *testing.T) {
	ctx := context.Background()
	_, src := seedSWMFixture(t)
	local := NewLocalFileSource()
	tmpDir := t.TempDir()
	eng := NewTransferEngine(func(string, string) {}, nil)

	// 1. Direct transfer of virtual root as source must fail
	if _, _, _, err := eng.ScanAndPrepareTasks(ctx, OpCopy, src, []string{SharedWithMeVirtualPath}, local, tmpDir); err == nil {
		t.Fatal("expected ScanAndPrepareTasks to reject virtual root source")
	}
	if _, _, _, err := eng.ScanAndPrepareTasks(ctx, OpMove, src, []string{SharedWithMeVirtualPath}, local, tmpDir); err == nil {
		t.Fatal("expected ScanAndPrepareTasks(OpMove) to reject virtual root source")
	}

	// 2. Direct transfer into virtual root as target must fail
	localFile := filepath.Join(tmpDir, "a.txt")
	if err := os.WriteFile(localFile, []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := eng.ScanAndPrepareTasks(ctx, OpCopy, local, []string{localFile}, src, SharedWithMeVirtualPath); err == nil {
		t.Fatal("expected ScanAndPrepareTasks to reject virtual root target")
	}

	// 3. streamScanAndEnqueue also rejects virtual root source/target
	ch := make(chan TransferTask, 4)
	var srcFolders []string
	var mu sync.Mutex
	if err := eng.streamScanAndEnqueue(ctx, "j1", OpCopy, src, detailsForPaths([]string{SharedWithMeVirtualPath}), local, tmpDir, ch, &srcFolders, &mu); err == nil {
		t.Fatal("expected streamScanAndEnqueue to reject virtual root source")
	}
	if err := eng.streamScanAndEnqueue(ctx, "j2", OpCopy, local, detailsForPaths([]string{localFile}), src, SharedWithMeVirtualPath, ch, &srcFolders, &mu); err == nil {
		t.Fatal("expected streamScanAndEnqueue to reject virtual root target")
	}

	// 4. Copying an existing shared subfolder succeeds in scan
	tasks, _, _, err := eng.ScanAndPrepareTasks(ctx, OpCopy, src, []string{"/__shared_with_me__/SharedFolder"}, local, tmpDir)
	if err != nil {
		t.Fatalf("expected ScanAndPrepareTasks on SharedFolder to succeed, got: %v", err)
	}
	if len(tasks) != 2 {
		t.Fatalf("expected 2 file tasks from SharedFolder, got %d", len(tasks))
	}
}

func TestSharedWithMe_SharingBlockedOnVirtualRootAllowedInside(t *testing.T) {
	ctx := context.Background()
	mock, src := seedSWMFixture(t)
	logf := func(string, string) {}

	for _, p := range []string{SharedWithMeVirtualPath, SharedWithMeVirtualID, "id:" + SharedWithMeVirtualID} {
		links, err := src.ShareGetLinks(ctx, []string{p}, logf)
		if err != nil {
			t.Fatalf("ShareGetLinks(%q) returned top-level error: %v", p, err)
		}
		if len(links) != 1 || links[0].ErrorCode != ShareErrNotAllowed {
			t.Fatalf("ShareGetLinks(%q): expected ShareErrNotAllowed, got %+v", p, links)
		}

		if _, err := src.ShareGetInfo(ctx, p, logf); shareCode(err) != ShareErrNotAllowed {
			t.Fatalf("ShareGetInfo(%q): expected ShareErrNotAllowed, got %v", p, err)
		}

		addRes, err := src.ShareAddPeople(ctx, []string{p}, ShareAddRequest{Emails: []string{"alice@example.org"}, Role: "reader"}, logf)
		if err != nil {
			t.Fatalf("ShareAddPeople(%q) returned top-level error: %v", p, err)
		}
		if len(addRes) != 1 || addRes[0].ErrorCode != ShareErrNotAllowed {
			t.Fatalf("ShareAddPeople(%q): expected ShareErrNotAllowed, got %+v", p, addRes)
		}

		if err := src.ShareUpdateRole(ctx, p, "p1", "writer", logf); shareCode(err) != ShareErrNotAllowed {
			t.Fatalf("ShareUpdateRole(%q): expected ShareErrNotAllowed, got %v", p, err)
		}
		if err := src.ShareRemove(ctx, p, "p1", logf); shareCode(err) != ShareErrNotAllowed {
			t.Fatalf("ShareRemove(%q): expected ShareErrNotAllowed, got %v", p, err)
		}
		genRes, err := src.ShareSetGeneralAccess(ctx, []string{p}, "anyone", "reader", logf)
		if err != nil {
			t.Fatalf("ShareSetGeneralAccess(%q) returned top-level error: %v", p, err)
		}
		if len(genRes) != 1 || genRes[0].ErrorCode != ShareErrNotAllowed {
			t.Fatalf("ShareSetGeneralAccess(%q): expected ShareErrNotAllowed, got %+v", p, genRes)
		}
	}

	// Ensure no request hit /files/__shared_with_me__
	for _, r := range mock.requests() {
		if r.Path == "/files/"+SharedWithMeVirtualID {
			t.Fatalf("unexpected request to /files/%s: %+v", SharedWithMeVirtualID, r)
		}
	}

	// Sharing items inside /__shared_with_me__/SharedFolder/... succeeds normally
	links, err := src.ShareGetLinks(ctx, []string{"/__shared_with_me__/SharedFolder/file.txt"}, logf)
	if err != nil || len(links) != 1 || links[0].ErrorCode != "" || links[0].Link == "" {
		t.Fatalf("ShareGetLinks inside shared folder failed: (%+v, %v)", links, err)
	}
	info, err := src.ShareGetInfo(ctx, "/__shared_with_me__/SharedFolder/file.txt", logf)
	if err != nil || info.DriveID != "sf_file1" || !info.CanShare {
		t.Fatalf("ShareGetInfo inside shared folder failed: (%+v, %v)", info, err)
	}
	addRes, err := src.ShareAddPeople(ctx, []string{"/__shared_with_me__/SharedFolder/file.txt"}, ShareAddRequest{
		Emails: []string{"bob@example.org"}, Role: "reader",
	}, logf)
	if err != nil || len(addRes) != 1 || !addRes[0].OK {
		t.Fatalf("ShareAddPeople inside shared folder failed: (%+v, %v)", addRes, err)
	}
	genRes, err := src.ShareSetGeneralAccess(ctx, []string{"/__shared_with_me__/SharedFolder/file.txt"}, "anyone", "reader", logf)
	if err != nil || len(genRes) != 1 || !genRes[0].OK {
		t.Fatalf("ShareSetGeneralAccess inside shared folder failed: (%+v, %v)", genRes, err)
	}
}

func TestSharedWithMe_PropertiesAndFolderStats(t *testing.T) {
	ctx := context.Background()
	mock := newSWMMockServer(t)
	mock.addFile(&swmMockFile{
		ID: "my_f1", Name: "root_file.txt", MimeType: "text/plain", Parents: []string{"root"}, Content: "12345",
	})
	mock.addFile(&swmMockFile{
		ID: "sf1", Name: "SharedFolder", MimeType: FolderMimeType, SharedWithMe: true,
		SharingEmail: "sharer@example.com",
	})
	mock.addFile(&swmMockFile{
		ID: "sf_file1", Name: "shared_doc.txt", MimeType: "text/plain", Parents: []string{"sf1"},
		Content: "shared_payload_12345",
	})

	mgr := NewManager(mock.service(t), func(string, string) {}, nil)

	// 1. Virtual root properties return synthetic ItemProperties without hitting Files.Get(__shared_with_me__)
	for _, p := range []string{SharedWithMeVirtualPath, SharedWithMeVirtualID, "id:" + SharedWithMeVirtualID} {
		props, err := mgr.GetItemProperties(ctx, string(SourceGDrive), []string{p})
		if err != nil {
			t.Fatalf("GetItemProperties(%q) failed: %v", p, err)
		}
		if props.Name != SharedWithMeDisplayName || props.FullPath != SharedWithMeVirtualPath || props.DriveID != SharedWithMeVirtualID || !props.IsDir {
			t.Fatalf("unexpected ItemProperties for %q: %+v", p, props)
		}
	}
	for _, r := range mock.requests() {
		if r.Path == "/files/"+SharedWithMeVirtualID {
			t.Fatalf("unexpected Files.Get(%s) during GetItemProperties", SharedWithMeVirtualID)
		}
	}

	// 2. Real shared subfolder properties resolve normally
	sfProps, err := mgr.GetItemProperties(ctx, string(SourceGDrive), []string{"/__shared_with_me__/SharedFolder"})
	if err != nil || sfProps.DriveID != "sf1" || !sfProps.IsDir {
		t.Fatalf("GetItemProperties(SharedFolder) failed: (%+v, %v)", sfProps, err)
	}

	// 3. CalculateFolderStats("/") skips virtual __shared_with_me__ and only counts My Drive items
	files, folders, totalBytes, _, err := mgr.CalculateFolderStats(ctx, string(SourceGDrive), "/")
	if err != nil {
		t.Fatalf("CalculateFolderStats('/') failed: %v", err)
	}
	if files != 1 || folders != 0 || totalBytes != 5 {
		t.Fatalf("expected (files=1, folders=0, bytes=5) excluding virtual folder, got (%d, %d, %d)", files, folders, totalBytes)
	}
}
