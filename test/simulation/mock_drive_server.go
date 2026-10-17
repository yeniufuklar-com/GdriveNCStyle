//go:build simulation || test

package simulation

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

// MockFile represents a virtual file or folder stored in-memory.
type MockFile struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	MimeType     string            `json:"mimeType"`
	Parents      []string          `json:"parents,omitempty"`
	Size         int64             `json:"size,string,omitempty"`
	Md5Checksum  string            `json:"md5Checksum,omitempty"`
	ModifiedTime string            `json:"modifiedTime,omitempty"`
	Trashed      bool              `json:"trashed"`
	Content      []byte            `json:"-"`
	Properties   map[string]string `json:"properties,omitempty"`
}

// MockDriveServer provides a full in-memory Google Drive v3 REST API simulation.
type MockDriveServer struct {
	mu          sync.RWMutex
	files       map[string]*MockFile
	server      *httptest.Server
	chaos       *ChaosEngine
	uploadSlots map[string]*MockFile
	DebugLogs   bool
}

// NewMockDriveServer creates and starts an in-memory Google Drive API server.
func NewMockDriveServer(chaos *ChaosEngine) *MockDriveServer {
	m := &MockDriveServer{
		files:       make(map[string]*MockFile),
		chaos:       chaos,
		uploadSlots: make(map[string]*MockFile),
		DebugLogs:   false,
	}

	// Add root folder
	m.files["root"] = &MockFile{
		ID:           "root",
		Name:         "My Drive",
		MimeType:     "application/vnd.google-apps.folder",
		ModifiedTime: time.Now().UTC().Format(time.RFC3339),
	}

	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m.DebugLogs {
			log.Printf("[MockServer] Method: %s, Path: %s, RawQuery: %s", r.Method, r.URL.Path, r.URL.RawQuery)
		}
		if m.chaos != nil && m.chaos.Intercept(w, r) {
			return
		}
		m.dispatch(w, r)
	}))

	return m
}

func (m *MockDriveServer) dispatch(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path

	// Normalise path (strip /drive/v3 or handle direct /files)
	cleanPath := path
	if strings.HasPrefix(cleanPath, "/drive/v3") {
		cleanPath = strings.TrimPrefix(cleanPath, "/drive/v3")
	}

	switch {
	case cleanPath == "/files" || cleanPath == "/files/":
		m.handleFiles(w, r)
	case strings.HasPrefix(cleanPath, "/files/"):
		m.handleFileOperations(w, r, strings.TrimPrefix(cleanPath, "/files/"))
	case cleanPath == "/changes/startPageToken":
		m.handleStartPageToken(w, r)
	case cleanPath == "/changes":
		m.handleChanges(w, r)
	case strings.HasPrefix(path, "/upload/"):
		m.handleUploads(w, r)
	default:
		http.NotFound(w, r)
	}
}

// URL returns the base URL of the mock server.
func (m *MockDriveServer) URL() string {
	return m.server.URL
}

// Close shuts down the mock server.
func (m *MockDriveServer) Close() {
	if m.server != nil {
		m.server.Close()
	}
}

// Client returns an HTTP client configured to communicate with the mock server.
func (m *MockDriveServer) Client() *http.Client {
	return m.server.Client()
}

// DriveService creates an authenticated *drive.Service pointing directly to this mock server.
func (m *MockDriveServer) DriveService(ctx context.Context) (*drive.Service, error) {
	return drive.NewService(ctx,
		option.WithEndpoint(m.server.URL),
		option.WithHTTPClient(m.server.Client()),
	)
}

// DriveServiceWithBackoff creates an authenticated *drive.Service with BackoffTransport enabled.
func (m *MockDriveServer) DriveServiceWithBackoff(ctx context.Context, logger func(string, string)) (*drive.Service, error) {
	transport := gdrive.NewBackoffTransport(m.server.Client().Transport, logger)
	transport.InitialInterval = 30 * time.Millisecond
	transport.MaxInterval = 200 * time.Millisecond

	client := &http.Client{
		Transport: transport,
	}

	return drive.NewService(ctx,
		option.WithEndpoint(m.server.URL),
		option.WithHTTPClient(client),
	)
}

// AddFile adds a mock file or folder to the in-memory storage.
func (m *MockDriveServer) AddFile(file *MockFile) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if file.ModifiedTime == "" {
		file.ModifiedTime = time.Now().UTC().Format(time.RFC3339)
	}
	if file.Content != nil {
		file.Size = int64(len(file.Content))
		hash := md5.Sum(file.Content)
		file.Md5Checksum = hex.EncodeToString(hash[:])
	}
	m.files[file.ID] = file
}

// GetFile retrieves a mock file by ID.
func (m *MockDriveServer) GetFile(id string) (*MockFile, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	f, exists := m.files[id]
	return f, exists
}

// Count returns the number of active non-trashed files.
func (m *MockDriveServer) Count() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c := 0
	for _, f := range m.files {
		if !f.Trashed && f.ID != "root" {
			c++
		}
	}
	return c
}

func (m *MockDriveServer) handleFiles(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		m.handleListFiles(w, r)
	case http.MethodPost:
		m.handleCreateFileMetadata(w, r)
	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

func (m *MockDriveServer) handleListFiles(w http.ResponseWriter, r *http.Request) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	query := r.URL.Query().Get("q")
	pageSizeStr := r.URL.Query().Get("pageSize")
	pageSize := 100
	if ps, err := strconv.Atoi(pageSizeStr); err == nil && ps > 0 {
		pageSize = ps
	}

	var matched []*MockFile
	for _, f := range m.files {
		if f.ID == "root" {
			continue
		}
		if matchQuery(f, query) {
			matched = append(matched, f)
		}
	}

	pageTokenStr := r.URL.Query().Get("pageToken")
	offset := 0
	if pageTokenStr != "" {
		if off, err := strconv.Atoi(pageTokenStr); err == nil {
			offset = off
		}
	}

	end := offset + pageSize
	var nextPageToken string
	if end < len(matched) {
		nextPageToken = strconv.Itoa(end)
	} else {
		end = len(matched)
	}

	resultFiles := matched[offset:end]
	if resultFiles == nil {
		resultFiles = []*MockFile{}
	}
	resp := map[string]interface{}{
		"kind":          "drive#fileList",
		"files":         resultFiles,
		"nextPageToken": nextPageToken,
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func matchQuery(f *MockFile, q string) bool {
	if q == "" {
		return true
	}
	if strings.Contains(q, "trashed = false") && f.Trashed {
		return false
	}
	if strings.Contains(q, "trashed = true") && !f.Trashed {
		return false
	}

	if strings.Contains(q, "in parents") {
		parts := strings.Split(q, "in parents")
		prefix := parts[0]
		lastSingleQuote := strings.LastIndex(prefix, "'")
		if lastSingleQuote != -1 {
			startQuote := strings.LastIndex(prefix[:lastSingleQuote], "'")
			if startQuote != -1 {
				expectedParent := prefix[startQuote+1 : lastSingleQuote]
				found := false
				for _, p := range f.Parents {
					if p == expectedParent {
						found = true
						break
					}
				}
				if !found {
					return false
				}
			}
		}
	}

	if strings.Contains(q, "name = '") {
		parts := strings.Split(q, "name = '")
		if len(parts) > 1 {
			endQuote := strings.Index(parts[1], "'")
			if endQuote != -1 {
				name := parts[1][:endQuote]
				name = strings.ReplaceAll(name, "\\'", "'")
				if f.Name != name {
					return false
				}
			}
		}
	}

	if strings.Contains(q, "mimeType = 'application/vnd.google-apps.folder'") {
		if f.MimeType != "application/vnd.google-apps.folder" {
			return false
		}
	}
	if strings.Contains(q, "mimeType != 'application/vnd.google-apps.folder'") {
		if f.MimeType == "application/vnd.google-apps.folder" {
			return false
		}
	}

	return true
}

func (m *MockDriveServer) handleCreateFileMetadata(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var f MockFile
	if err := json.NewDecoder(r.Body).Decode(&f); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if f.ID == "" {
		f.ID = fmt.Sprintf("mock_file_%d", time.Now().UnixNano())
	}
	f.ModifiedTime = time.Now().UTC().Format(time.RFC3339)
	m.files[f.ID] = &f

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(f)
}

func (m *MockDriveServer) handleFileOperations(w http.ResponseWriter, r *http.Request, relPath string) {
	parts := strings.Split(relPath, "/")
	fileID := parts[0]

	m.mu.RLock()
	file, exists := m.files[fileID]
	m.mu.RUnlock()

	if !exists {
		http.Error(w, `{"error":{"code":404,"message":"File not found"}}`, http.StatusNotFound)
		return
	}

	// /files/{id}/export
	if len(parts) > 1 && parts[1] == "export" {
		m.handleExport(w, r, file)
		return
	}

	// ?alt=media
	if r.URL.Query().Get("alt") == "media" {
		m.handleDownloadMedia(w, r, file)
		return
	}

	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(file)
	case http.MethodPatch:
		m.handlePatchFile(w, r, file)
	case http.MethodDelete:
		m.mu.Lock()
		delete(m.files, fileID)
		m.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

func (m *MockDriveServer) handlePatchFile(w http.ResponseWriter, r *http.Request, file *MockFile) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var patch map[string]interface{}
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	if name, ok := patch["name"].(string); ok {
		file.Name = name
	}
	if trashed, ok := patch["trashed"].(bool); ok {
		file.Trashed = trashed
	}
	file.ModifiedTime = time.Now().UTC().Format(time.RFC3339)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(file)
}

func (m *MockDriveServer) handleDownloadMedia(w http.ResponseWriter, r *http.Request, file *MockFile) {
	w.Header().Set("Content-Type", file.MimeType)
	w.Header().Set("Content-Length", strconv.FormatInt(int64(len(file.Content)), 10))
	w.WriteHeader(http.StatusOK)
	w.Write(file.Content)
}

func (m *MockDriveServer) handleExport(w http.ResponseWriter, r *http.Request, file *MockFile) {
	mimeType := r.URL.Query().Get("mimeType")
	if mimeType == "" {
		mimeType = "application/pdf"
	}

	simulatedExport := []byte(fmt.Sprintf("Mock Google Workspace Export for %s (Original MIME: %s, Target: %s)", file.Name, file.MimeType, mimeType))
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("Content-Length", strconv.Itoa(len(simulatedExport)))
	w.WriteHeader(http.StatusOK)
	w.Write(simulatedExport)
}

func (m *MockDriveServer) handleUploads(w http.ResponseWriter, r *http.Request) {
	uploadType := r.URL.Query().Get("uploadType")
	if uploadType == "resumable" {
		m.handleInitiateResumableUpload(w, r)
		return
	}

	m.handleMultipartUpload(w, r)
}

func (m *MockDriveServer) handleMultipartUpload(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()

	mr, err := r.MultipartReader()
	if err != nil {
		body, _ := io.ReadAll(r.Body)
		f := &MockFile{
			ID:           fmt.Sprintf("uploaded_%d", time.Now().UnixNano()),
			Name:         "uploaded_file",
			MimeType:     "application/octet-stream",
			Content:      body,
			Size:         int64(len(body)),
			ModifiedTime: time.Now().UTC().Format(time.RFC3339),
		}
		hash := md5.Sum(body)
		f.Md5Checksum = hex.EncodeToString(hash[:])
		m.files[f.ID] = f
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(f)
		return
	}

	var newFile MockFile
	var content []byte

	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		pType := part.Header.Get("Content-Type")
		if strings.Contains(pType, "application/json") {
			json.NewDecoder(part).Decode(&newFile)
		} else {
			content, _ = io.ReadAll(part)
		}
	}

	if newFile.ID == "" {
		newFile.ID = fmt.Sprintf("uploaded_%d", time.Now().UnixNano())
	}
	newFile.Content = content
	newFile.Size = int64(len(content))
	hash := md5.Sum(content)
	newFile.Md5Checksum = hex.EncodeToString(hash[:])
	newFile.ModifiedTime = time.Now().UTC().Format(time.RFC3339)

	m.files[newFile.ID] = &newFile

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(newFile)
}

func (m *MockDriveServer) handleInitiateResumableUpload(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var newFile MockFile
	json.NewDecoder(r.Body).Decode(&newFile)

	uploadID := fmt.Sprintf("session_%d", time.Now().UnixNano())
	if newFile.ID == "" {
		newFile.ID = fmt.Sprintf("uploaded_%d", time.Now().UnixNano())
	}
	m.uploadSlots[uploadID] = &newFile

	location := fmt.Sprintf("%s/upload/drive/v3/files/%s", m.server.URL, uploadID)
	w.Header().Set("Location", location)
	w.WriteHeader(http.StatusOK)
}

func (m *MockDriveServer) handleResumableUpload(w http.ResponseWriter, r *http.Request) {
	uploadID := strings.TrimPrefix(r.URL.Path, "/upload/drive/v3/files/")

	m.mu.Lock()
	defer m.mu.Unlock()

	file, exists := m.uploadSlots[uploadID]
	if !exists {
		http.Error(w, "Upload session not found", http.StatusNotFound)
		return
	}

	body, _ := io.ReadAll(r.Body)
	file.Content = append(file.Content, body...)
	file.Size = int64(len(file.Content))
	hash := md5.Sum(file.Content)
	file.Md5Checksum = hex.EncodeToString(hash[:])
	file.ModifiedTime = time.Now().UTC().Format(time.RFC3339)

	m.files[file.ID] = file
	delete(m.uploadSlots, uploadID)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(file)
}

func (m *MockDriveServer) handleStartPageToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"kind":"drive#startPageToken","startPageToken":"1"}`)
}

func (m *MockDriveServer) handleChanges(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"kind":"drive#changeList","newStartPageToken":"2","changes":[]}`)
}
