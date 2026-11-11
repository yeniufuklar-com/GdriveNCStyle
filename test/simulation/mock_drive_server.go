package simulation

// This file is intentionally built without the `simulation` tag: besides the
// chaos simulation suite (simulation_harness_test.go, still tag-gated) it is
// the shared in-memory Drive used by the plain `go test ./...` suites of
// pkg/ncommander and pkg/gdrive (external test package). It only listens on
// 127.0.0.1 via httptest and never touches real credentials.

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/test/simulation/testutil"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

// FolderMimeType is the Drive folder MIME type.
const FolderMimeType = "application/vnd.google-apps.folder"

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
	// DriveID marks an item of a Shared Drive (files.get "driveId").
	DriveID string `json:"driveId,omitempty"`
}

// IsFolder reports whether the item is a Drive folder.
func (f *MockFile) IsFolder() bool { return f.MimeType == FolderMimeType }

func (f *MockFile) clone() *MockFile {
	c := *f
	c.Parents = append([]string(nil), f.Parents...)
	return &c
}

// RequestRecord is one request seen by the mock (after classification).
type RequestRecord struct {
	Endpoint Endpoint
	Method   string
	Path     string
	Query    string
	At       time.Time
}

// MockDriveServer provides an in-memory Google Drive v3 REST API simulation.
//
// Measurement / fault features (WP0):
//   - per-endpoint request counters (Calls, CallCounts, ResetCounters) and a
//     request log (Requests);
//   - reason-based Google error injection with realistic JSON bodies
//     (InjectFault + testutil.Reason*), including "commit then fail" and
//     "commit then drop the connection" modes;
//   - artificial latency per endpoint (SetLatency);
//   - an about/storageQuota endpoint with optional quota enforcement
//     (SetStorageQuota);
//   - an OnRequest hook that can block requests to build deterministic
//     interleavings (e.g. two engines racing to create the same folder).
type MockDriveServer struct {
	mu          sync.RWMutex
	files       map[string]*MockFile
	server      *httptest.Server
	chaos       *ChaosEngine
	uploadSlots map[string]*uploadSlot
	DebugLogs   bool

	idSeq atomic.Int64

	statsMu  sync.Mutex
	counts   map[Endpoint]int64
	requests []RequestRecord

	faultsMu sync.Mutex
	faults   []*FaultHandle

	latencyMu      sync.RWMutex
	latency        map[Endpoint]time.Duration
	defaultLatency time.Duration

	hookMu    sync.RWMutex
	onRequest func(ep Endpoint, r *http.Request)
	// beforeRespond (WP6 review): called after the request was handled
	// (state changed, answer computed) and before the answer is sent; it
	// may block to delay the response.
	beforeRespond func(ep Endpoint, r *http.Request)

	quotaLimit   int64 // 0 = unlimited
	quotaBase    int64 // usage not represented by stored files
	enforceQuota bool

	// listFilter (optional) hides items from files.list results: return false
	// to hide f for query q (models Drive's eventually consistent listing).
	listFilter func(f *MockFile, q string) bool
	// validateParents makes creates/uploads into a missing or trashed parent
	// fail with 404 notFound, like Drive.
	validateParents bool

	throttleOnce sync.Once
	throttle     *gdrive.AccountThrottle

	// WP6 pre-generated IDs (files.generateIds), guarded by mu. A client-
	// supplied ID must have been generated here (else 400 fileIdNotUsable,
	// like Drive) and must not be in use (else 409 fileIdInUse; nothing is
	// changed). presetIDsUnusable rejects every client-supplied ID with 400
	// (models a target that does not accept preset IDs).
	generatedIDs      map[string]bool
	presetIDsUnusable bool
	acceptAnyID       bool

	// limiter is the WP3 server-side rate limit model (SetConcurrencyLimit).
	limiter atomic.Pointer[concurrencyLimiter]
}

// SetListFilter installs (nil: removes) a files.list visibility filter.
func (m *MockDriveServer) SetListFilter(fn func(f *MockFile, q string) bool) {
	m.mu.Lock()
	m.listFilter = fn
	m.mu.Unlock()
}

// SetValidateParents turns parent validation for creates/uploads on or off.
func (m *MockDriveServer) SetValidateParents(on bool) {
	m.mu.Lock()
	m.validateParents = on
	m.mu.Unlock()
}

// parentsMissingLocked reports whether validation is on and a parent of f
// does not exist (or is trashed). Caller holds m.mu.
func (m *MockDriveServer) parentsMissingLocked(parents []string) bool {
	if !m.validateParents {
		return false
	}
	for _, p := range parents {
		if p == "root" {
			continue
		}
		if pf, ok := m.files[p]; !ok || pf.Trashed {
			return true
		}
	}
	return false
}

type uploadSlot struct {
	file     *MockFile
	updateID string // non-empty for Files.Update media sessions
}

// NewMockDriveServer creates and starts an in-memory Google Drive API server.
// chaos may be nil.
func NewMockDriveServer(chaos *ChaosEngine) *MockDriveServer {
	m := &MockDriveServer{
		files:        make(map[string]*MockFile),
		chaos:        chaos,
		uploadSlots:  make(map[string]*uploadSlot),
		counts:       make(map[Endpoint]int64),
		latency:      make(map[Endpoint]time.Duration),
		generatedIDs: make(map[string]bool),
	}

	m.files["root"] = &MockFile{
		ID:           "root",
		Name:         "My Drive",
		MimeType:     FolderMimeType,
		ModifiedTime: time.Now().UTC().Format(time.RFC3339),
	}

	m.server = httptest.NewServer(http.HandlerFunc(m.serveHTTP))
	return m
}

func (m *MockDriveServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if m.DebugLogs {
		log.Printf("[MockServer] Method: %s, Path: %s, RawQuery: %s", r.Method, r.URL.Path, r.URL.RawQuery)
	}
	ep := ClassifyRequest(r)
	m.record(ep, r)

	release, ok := m.admitConcurrency(ep, w)
	if !ok {
		return // answered 429 by the rate limit model (WP3)
	}
	defer release()

	if d := m.latencyFor(ep); d > 0 {
		t := time.NewTimer(d)
		select {
		case <-t.C:
		case <-r.Context().Done():
			t.Stop()
			return
		}
	}

	m.hookMu.RLock()
	hook := m.onRequest
	m.hookMu.RUnlock()
	if hook != nil {
		hook(ep, r)
	}

	if m.chaos != nil && m.chaos.Intercept(w, r) {
		return
	}

	if f := m.matchFault(ep, r); f != nil {
		m.applyFault(f, w, r)
		return
	}

	m.hookMu.RLock()
	after := m.beforeRespond
	m.hookMu.RUnlock()
	if after == nil {
		m.dispatch(w, r)
		return
	}
	rec := httptest.NewRecorder()
	m.dispatch(rec, r)
	after(ep, r)
	for k, v := range rec.Header() {
		w.Header()[k] = v
	}
	w.WriteHeader(rec.Code)
	_, _ = w.Write(rec.Body.Bytes())
}

// SetBeforeRespond installs a hook called after a request was handled and
// before its response is sent (nil removes it). It may block (honour
// r.Context()) to deliver a response late, e.g. a listing computed before a
// concurrent create.
func (m *MockDriveServer) SetBeforeRespond(fn func(ep Endpoint, r *http.Request)) {
	m.hookMu.Lock()
	defer m.hookMu.Unlock()
	m.beforeRespond = fn
}

func (m *MockDriveServer) dispatch(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path

	cleanPath := strings.TrimPrefix(path, "/drive/v3")

	switch {
	case strings.HasPrefix(path, "/upload/"):
		m.handleUploads(w, r)
	case cleanPath == "/about":
		m.handleAbout(w, r)
	case cleanPath == "/files" || cleanPath == "/files/":
		m.handleFiles(w, r)
	case cleanPath == "/files/generateIds" && r.Method == http.MethodGet:
		m.handleGenerateIDs(w, r)
	case strings.HasPrefix(cleanPath, "/files/"):
		m.handleFileOperations(w, r, strings.TrimPrefix(cleanPath, "/files/"))
	case cleanPath == "/changes/startPageToken":
		m.handleStartPageToken(w, r)
	case cleanPath == "/changes":
		m.handleChanges(w, r)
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

// DriveService creates a *drive.Service pointing directly to this mock server
// (no retries: every API call maps to exactly one HTTP request).
func (m *MockDriveServer) DriveService(ctx context.Context) (*drive.Service, error) {
	return drive.NewService(ctx,
		option.WithEndpoint(m.server.URL),
		option.WithHTTPClient(m.server.Client()),
	)
}

// DriveServiceWithBackoff creates a *drive.Service with the production
// BackoffTransport (shortened intervals) between the client and the mock.
//
// The mock server stands for ONE Google account: every service/transport
// built here shares the server's AccountThrottle (WP2), like the production
// services built from one token file, and the service is bound to it
// (gdrive.ThrottleForService).
func (m *MockDriveServer) DriveServiceWithBackoff(ctx context.Context, logger func(string, string)) (*drive.Service, error) {
	return m.DriveServiceWithTransport(ctx, m.BackoffTransport(logger))
}

// DriveServiceWithTransport creates a *drive.Service using transport (e.g. a
// BackoffTransport from m.BackoffTransport with test-specific settings) and
// binds the service to the transport's throttle.
func (m *MockDriveServer) DriveServiceWithTransport(ctx context.Context, transport *gdrive.BackoffTransport) (*drive.Service, error) {
	srv, err := drive.NewService(ctx,
		option.WithEndpoint(m.server.URL),
		option.WithHTTPClient(&http.Client{Transport: transport}),
	)
	if err != nil {
		return nil, err
	}
	gdrive.BindServiceThrottle(srv, transport.Throttle)
	return srv, nil
}

// BackoffTransport returns the production gdrive.BackoffTransport wrapping
// this server's transport, with intervals shortened for tests (the transport
// still enforces its own 100 ms minimum retry delay). It uses the server's
// shared AccountThrottle.
func (m *MockDriveServer) BackoffTransport(logger func(string, string)) *gdrive.BackoffTransport {
	transport := gdrive.NewBackoffTransport(m.server.Client().Transport, logger)
	transport.InitialInterval = 30 * time.Millisecond
	transport.MaxInterval = 200 * time.Millisecond
	transport.Throttle = m.Throttle()
	return transport
}

// Throttle returns the AccountThrottle of the account this server simulates
// (one per server, created on first use; never shared with another server).
func (m *MockDriveServer) Throttle() *gdrive.AccountThrottle {
	m.throttleOnce.Do(func() {
		m.throttle = gdrive.NewAccountThrottle("mock:"+m.server.URL, gdrive.ThrottleOptions{})
	})
	return m.throttle
}

func (m *MockDriveServer) newID(prefix string) string {
	return fmt.Sprintf("%s%d", prefix, m.idSeq.Add(1))
}

// SetPresetIDsUnusable makes every create/copy carrying a client-supplied ID
// fail with 400 fileIdNotUsable (WP6 fallback path).
func (m *MockDriveServer) SetPresetIDsUnusable(on bool) {
	m.mu.Lock()
	m.presetIDsUnusable = on
	m.mu.Unlock()
}

// SetAcceptAnyPresetID accepts client-supplied IDs that were not generated by
// files.generateIds (pre-WP6 mock behaviour; still 409 when in use).
func (m *MockDriveServer) SetAcceptAnyPresetID(on bool) {
	m.mu.Lock()
	m.acceptAnyID = on
	m.mu.Unlock()
}

// GeneratedIDs returns how many IDs files.generateIds handed out.
func (m *MockDriveServer) GeneratedIDs() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.generatedIDs)
}

// presetIDRejectLocked checks a client-supplied ID for a create/copy: ""
// when usable (or none given), else the Google reason to answer. In-use is
// checked separately (Drive checks it when the item is committed). Caller
// holds m.mu.
func (m *MockDriveServer) presetIDRejectLocked(id string) string {
	if id == "" {
		return ""
	}
	if m.presetIDsUnusable {
		return testutil.ReasonFileIDNotUsable
	}
	if !m.generatedIDs[id] && !m.acceptAnyID {
		if _, exists := m.files[id]; !exists {
			return testutil.ReasonFileIDNotUsable
		}
	}
	return ""
}

// presetIDInUseLocked reports whether a client-supplied ID is taken.
func (m *MockDriveServer) presetIDInUseLocked(id string) bool {
	if id == "" {
		return false
	}
	_, exists := m.files[id]
	return exists
}

// handleGenerateIDs serves files.generateIds (count 1..1000, default 10).
func (m *MockDriveServer) handleGenerateIDs(w http.ResponseWriter, r *http.Request) {
	n := 10
	if c, err := strconv.Atoi(r.URL.Query().Get("count")); err == nil && c > 0 {
		n = c
	}
	if n > 1000 {
		n = 1000
	}
	ids := make([]string, 0, n)
	m.mu.Lock()
	for i := 0; i < n; i++ {
		id := m.newID("gen_")
		m.generatedIDs[id] = true
		ids = append(ids, id)
	}
	m.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"kind":  "drive#generatedIds",
		"space": "drive",
		"ids":   ids,
	})
}

// ---------------------------------------------------------------------------
// State helpers
// ---------------------------------------------------------------------------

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

// AddFolder adds a folder under parentID and returns its ID.
func (m *MockDriveServer) AddFolder(parentID, name string) string {
	id := m.newID("seed_folder_")
	m.AddFile(&MockFile{ID: id, Name: name, MimeType: FolderMimeType, Parents: []string{parentID}})
	return id
}

// GetFile retrieves a mock file by ID (a copy; mutate through the API).
func (m *MockDriveServer) GetFile(id string) (*MockFile, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	f, exists := m.files[id]
	if !exists {
		return nil, false
	}
	return f.clone(), true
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

// FolderCount returns the number of non-trashed folders (root excluded).
func (m *MockDriveServer) FolderCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c := 0
	for _, f := range m.files {
		if !f.Trashed && f.ID != "root" && f.IsFolder() {
			c++
		}
	}
	return c
}

// Children returns copies of the non-trashed direct children of parentID,
// sorted by name then ID.
func (m *MockDriveServer) Children(parentID string) []*MockFile {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []*MockFile
	for _, f := range m.files {
		if f.Trashed || f.ID == "root" {
			continue
		}
		for _, p := range f.Parents {
			if p == parentID {
				out = append(out, f.clone())
				break
			}
		}
	}
	sortFiles(out)
	return out
}

// FindChildren returns the non-trashed children of parentID named name. More
// than one result means Drive holds duplicates (Drive allows equal names).
func (m *MockDriveServer) FindChildren(parentID, name string) []*MockFile {
	var out []*MockFile
	for _, f := range m.Children(parentID) {
		if f.Name == name {
			out = append(out, f)
		}
	}
	return out
}

// FindPath resolves a slash-separated path from root, following the FIRST
// match at every level, and returns the items named like the last segment
// under the resolved parent. It reports ok=false when an intermediate
// segment does not exist.
func (m *MockDriveServer) FindPath(p string) (matches []*MockFile, ok bool) {
	parent := "root"
	segs := strings.Split(strings.Trim(p, "/"), "/")
	for i, seg := range segs {
		found := m.FindChildren(parent, seg)
		if i == len(segs)-1 {
			return found, true
		}
		if len(found) == 0 {
			return nil, false
		}
		parent = found[0].ID
	}
	return nil, false
}

// DuplicateNames returns, for every parent, names that occur more than once
// among its non-trashed children ("parentID/name" -> count).
func (m *MockDriveServer) DuplicateNames() map[string]int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	seen := make(map[string]int)
	for _, f := range m.files {
		if f.Trashed || f.ID == "root" {
			continue
		}
		for _, p := range f.Parents {
			seen[p+"/"+f.Name]++
		}
	}
	out := make(map[string]int)
	for k, v := range seen {
		if v > 1 {
			out[k] = v
		}
	}
	return out
}

func sortFiles(fs []*MockFile) {
	sort.Slice(fs, func(i, j int) bool {
		if fs[i].Name != fs[j].Name {
			return fs[i].Name < fs[j].Name
		}
		return fs[i].ID < fs[j].ID
	})
}

// ---------------------------------------------------------------------------
// Counters, latency, hooks
// ---------------------------------------------------------------------------

func (m *MockDriveServer) record(ep Endpoint, r *http.Request) {
	m.statsMu.Lock()
	m.counts[ep]++
	m.requests = append(m.requests, RequestRecord{
		Endpoint: ep,
		Method:   r.Method,
		Path:     r.URL.Path,
		Query:    r.URL.RawQuery,
		At:       time.Now(),
	})
	m.statsMu.Unlock()
}

// Calls returns the number of requests received for the given endpoints
// (summed). With no argument it returns the total of all requests.
func (m *MockDriveServer) Calls(eps ...Endpoint) int64 {
	m.statsMu.Lock()
	defer m.statsMu.Unlock()
	var n int64
	if len(eps) == 0 {
		for _, v := range m.counts {
			n += v
		}
		return n
	}
	for _, ep := range eps {
		n += m.counts[ep]
	}
	return n
}

// CallCounts returns a snapshot of all per-endpoint counters.
func (m *MockDriveServer) CallCounts() map[Endpoint]int64 {
	m.statsMu.Lock()
	defer m.statsMu.Unlock()
	out := make(map[Endpoint]int64, len(m.counts))
	for k, v := range m.counts {
		out[k] = v
	}
	return out
}

// Requests returns a copy of the request log.
func (m *MockDriveServer) Requests() []RequestRecord {
	m.statsMu.Lock()
	defer m.statsMu.Unlock()
	return append([]RequestRecord(nil), m.requests...)
}

// ResetCounters clears the counters and the request log (state is kept).
func (m *MockDriveServer) ResetCounters() {
	m.statsMu.Lock()
	defer m.statsMu.Unlock()
	m.counts = make(map[Endpoint]int64)
	m.requests = nil
}

// SetLatency sets an artificial delay applied before the request is handled.
// EndpointAny sets the default for endpoints without a specific value.
func (m *MockDriveServer) SetLatency(ep Endpoint, d time.Duration) {
	m.latencyMu.Lock()
	defer m.latencyMu.Unlock()
	if ep == EndpointAny {
		m.defaultLatency = d
		return
	}
	m.latency[ep] = d
}

func (m *MockDriveServer) latencyFor(ep Endpoint) time.Duration {
	m.latencyMu.RLock()
	defer m.latencyMu.RUnlock()
	if d, ok := m.latency[ep]; ok {
		return d
	}
	return m.defaultLatency
}

// SetOnRequest installs a hook called for every request after counting and
// latency, before chaos/fault handling. The hook may block (honour
// r.Context()) to force an interleaving. nil removes it.
func (m *MockDriveServer) SetOnRequest(fn func(ep Endpoint, r *http.Request)) {
	m.hookMu.Lock()
	defer m.hookMu.Unlock()
	m.onRequest = fn
}

// ---------------------------------------------------------------------------
// Storage quota (about endpoint)
// ---------------------------------------------------------------------------

// SetStorageQuota configures about.storageQuota. limit 0 means unlimited.
// baseUsage is usage not represented by stored files. When enforce is true,
// uploads/copies that would exceed limit fail with 403 storageQuotaExceeded
// (realistic body) before anything is stored.
func (m *MockDriveServer) SetStorageQuota(limit, baseUsage int64, enforce bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.quotaLimit = limit
	m.quotaBase = baseUsage
	m.enforceQuota = enforce
}

// StorageUsage returns baseUsage + the size of every non-trashed stored file.
func (m *MockDriveServer) StorageUsage() int64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.storageUsageLocked()
}

func (m *MockDriveServer) storageUsageLocked() int64 {
	u := m.quotaBase
	for _, f := range m.files {
		if !f.Trashed {
			u += f.Size
		}
	}
	return u
}

// quotaRejectsLocked reports whether storing add more bytes would exceed an
// enforced quota.
func (m *MockDriveServer) quotaRejectsLocked(add int64) bool {
	return m.enforceQuota && m.quotaLimit > 0 && m.storageUsageLocked()+add > m.quotaLimit
}

func (m *MockDriveServer) handleAbout(w http.ResponseWriter, r *http.Request) {
	m.mu.RLock()
	usage := m.storageUsageLocked()
	limit := m.quotaLimit
	m.mu.RUnlock()

	quota := map[string]string{
		"usage":             strconv.FormatInt(usage, 10),
		"usageInDrive":      strconv.FormatInt(usage, 10),
		"usageInDriveTrash": "0",
	}
	if limit > 0 {
		quota["limit"] = strconv.FormatInt(limit, 10)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"kind": "drive#about",
		"user": map[string]interface{}{
			"kind":         "drive#user",
			"displayName":  "Mock User",
			"emailAddress": "mock-user@example.test",
			"me":           true,
		},
		"storageQuota": quota,
	})
}

// ---------------------------------------------------------------------------
// Files
// ---------------------------------------------------------------------------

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
	query := r.URL.Query().Get("q")
	pageSize := 100
	if ps, err := strconv.Atoi(r.URL.Query().Get("pageSize")); err == nil && ps > 0 {
		pageSize = ps
	}

	m.mu.RLock()
	var matched []*MockFile
	filter := m.listFilter
	for _, f := range m.files {
		if f.ID == "root" {
			continue
		}
		if filter != nil && !filter(f, query) {
			continue
		}
		if matchQuery(f, query) {
			matched = append(matched, f.clone())
		}
	}
	m.mu.RUnlock()

	// Stable order so that page tokens (offsets) stay valid across pages.
	sortFiles(matched)

	offset := 0
	if off, err := strconv.Atoi(r.URL.Query().Get("pageToken")); err == nil && off > 0 {
		offset = off
	}
	if offset > len(matched) {
		offset = len(matched)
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
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"kind":          "drive#fileList",
		"files":         resultFiles,
		"nextPageToken": nextPageToken,
	})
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
			// Find the closing quote, skipping escaped quotes (\').
			rest := parts[1]
			endQuote := -1
			for i := 0; i < len(rest); i++ {
				if rest[i] == '\\' {
					i++
					continue
				}
				if rest[i] == '\'' {
					endQuote = i
					break
				}
			}
			if endQuote != -1 {
				name := rest[:endQuote]
				name = strings.ReplaceAll(name, "\\'", "'")
				name = strings.ReplaceAll(name, "\\\\", "\\")
				if f.Name != name {
					return false
				}
			}
		}
	}

	if strings.Contains(q, "mimeType = '"+FolderMimeType+"'") {
		if f.MimeType != FolderMimeType {
			return false
		}
	}
	if strings.Contains(q, "mimeType != '"+FolderMimeType+"'") {
		if f.MimeType == FolderMimeType {
			return false
		}
	}

	return true
}

func (m *MockDriveServer) handleCreateFileMetadata(w http.ResponseWriter, r *http.Request) {
	var f MockFile
	if err := json.NewDecoder(r.Body).Decode(&f); err != nil && err != io.EOF {
		testutil.MustError(testutil.ReasonBadRequest).WriteError(w, "")
		return
	}

	m.mu.Lock()
	if reason := m.presetIDRejectLocked(f.ID); reason != "" {
		m.mu.Unlock()
		testutil.MustError(reason).WriteError(w, "")
		return
	}
	if m.presetIDInUseLocked(f.ID) {
		m.mu.Unlock()
		testutil.MustError(testutil.ReasonFileIDInUse).WriteError(w, "")
		return
	}
	if f.ID == "" {
		f.ID = m.newID("mock_file_")
	}
	if f.ModifiedTime == "" {
		f.ModifiedTime = time.Now().UTC().Format(time.RFC3339)
	}
	if len(f.Parents) == 0 {
		f.Parents = []string{"root"}
	}
	if m.parentsMissingLocked(f.Parents) {
		m.mu.Unlock()
		testutil.MustError(testutil.ReasonNotFound).WriteError(w, "")
		return
	}
	stored := f.clone()
	m.files[f.ID] = stored
	resp := stored.clone()
	m.mu.Unlock()

	writeJSON(w, http.StatusOK, resp)
}

func (m *MockDriveServer) handleFileOperations(w http.ResponseWriter, r *http.Request, relPath string) {
	parts := strings.Split(relPath, "/")
	fileID := parts[0]

	m.mu.RLock()
	file, exists := m.files[fileID]
	var snap *MockFile
	if exists {
		snap = file.clone()
		snap.Content = file.Content
	}
	m.mu.RUnlock()

	if !exists {
		testutil.MustError(testutil.ReasonNotFound).WriteError(w, "")
		return
	}

	if len(parts) > 1 {
		switch parts[1] {
		case "export":
			m.handleExport(w, r, snap)
			return
		case "copy":
			if r.Method == http.MethodPost {
				m.handleCopy(w, r, fileID)
				return
			}
		}
	}

	if r.Method == http.MethodGet && r.URL.Query().Get("alt") == "media" {
		m.handleDownloadMedia(w, r, snap)
		return
	}

	switch r.Method {
	case http.MethodGet:
		snap.Content = nil
		writeJSON(w, http.StatusOK, snap)
	case http.MethodPatch:
		m.handlePatchFile(w, r, fileID)
	case http.MethodDelete:
		m.mu.Lock()
		delete(m.files, fileID)
		m.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	}
}

func (m *MockDriveServer) handlePatchFile(w http.ResponseWriter, r *http.Request, fileID string) {
	var patch map[string]interface{}
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil && err != io.EOF {
		testutil.MustError(testutil.ReasonBadRequest).WriteError(w, "")
		return
	}

	m.mu.Lock()
	file, ok := m.files[fileID]
	if !ok {
		m.mu.Unlock()
		testutil.MustError(testutil.ReasonNotFound).WriteError(w, "")
		return
	}
	applyPatchLocked(file, patch, r)
	resp := file.clone()
	m.mu.Unlock()

	writeJSON(w, http.StatusOK, resp)
}

// applyPatchLocked applies metadata fields and addParents/removeParents.
func applyPatchLocked(file *MockFile, patch map[string]interface{}, r *http.Request) {
	if name, ok := patch["name"].(string); ok {
		file.Name = name
	}
	if trashed, ok := patch["trashed"].(bool); ok {
		file.Trashed = trashed
	}
	if mt, ok := patch["modifiedTime"].(string); ok && mt != "" {
		file.ModifiedTime = mt
	} else {
		file.ModifiedTime = time.Now().UTC().Format(time.RFC3339)
	}
	if rm := r.URL.Query().Get("removeParents"); rm != "" {
		drop := make(map[string]bool)
		for _, p := range strings.Split(rm, ",") {
			drop[p] = true
		}
		var kept []string
		for _, p := range file.Parents {
			if !drop[p] {
				kept = append(kept, p)
			}
		}
		file.Parents = kept
	}
	if add := r.URL.Query().Get("addParents"); add != "" {
		file.Parents = append(file.Parents, strings.Split(add, ",")...)
	}
}

func (m *MockDriveServer) handleCopy(w http.ResponseWriter, r *http.Request, srcID string) {
	var meta MockFile
	if err := json.NewDecoder(r.Body).Decode(&meta); err != nil && err != io.EOF {
		testutil.MustError(testutil.ReasonBadRequest).WriteError(w, "")
		return
	}

	m.mu.Lock()
	src, ok := m.files[srcID]
	if !ok {
		m.mu.Unlock()
		testutil.MustError(testutil.ReasonNotFound).WriteError(w, "")
		return
	}
	if reason := m.presetIDRejectLocked(meta.ID); reason != "" {
		m.mu.Unlock()
		testutil.MustError(reason).WriteError(w, "")
		return
	}
	if m.presetIDInUseLocked(meta.ID) {
		m.mu.Unlock()
		testutil.MustError(testutil.ReasonFileIDInUse).WriteError(w, "")
		return
	}
	if m.quotaRejectsLocked(src.Size) {
		m.mu.Unlock()
		testutil.MustError(testutil.ReasonStorageQuotaExceeded).WriteError(w, "")
		return
	}
	cp := src.clone()
	cp.Content = append([]byte(nil), src.Content...)
	cp.ID = meta.ID
	if cp.ID == "" {
		cp.ID = m.newID("copy_")
	}
	cp.Trashed = false
	if meta.Name != "" {
		cp.Name = meta.Name
	}
	if len(meta.Parents) > 0 {
		cp.Parents = append([]string(nil), meta.Parents...)
	}
	cp.ModifiedTime = time.Now().UTC().Format(time.RFC3339)
	m.files[cp.ID] = cp
	resp := cp.clone()
	m.mu.Unlock()

	writeJSON(w, http.StatusOK, resp)
}

func (m *MockDriveServer) handleDownloadMedia(w http.ResponseWriter, r *http.Request, file *MockFile) {
	w.Header().Set("Content-Type", file.MimeType)
	w.Header().Set("Content-Length", strconv.FormatInt(int64(len(file.Content)), 10))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(file.Content)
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
	_, _ = w.Write(simulatedExport)
}

// ---------------------------------------------------------------------------
// Uploads
// ---------------------------------------------------------------------------

const resumableSessionPrefix = "/upload/drive/v3/resumable/"

func (m *MockDriveServer) handleUploads(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, resumableSessionPrefix) {
		m.handleResumableUpload(w, r)
		return
	}

	// PATCH /upload/drive/v3/files/{id}: Files.Update with media.
	updateID := ""
	if rest := strings.TrimPrefix(r.URL.Path, "/upload/drive/v3/files"); rest != r.URL.Path {
		updateID = strings.Trim(rest, "/")
	}

	switch r.URL.Query().Get("uploadType") {
	case "resumable":
		m.handleInitiateResumableUpload(w, r, updateID)
	default:
		m.handleMultipartUpload(w, r, updateID)
	}
}

func (m *MockDriveServer) handleMultipartUpload(w http.ResponseWriter, r *http.Request, updateID string) {
	var newFile MockFile
	var content []byte

	// Drive clients send multipart/related, which http.Request.MultipartReader
	// rejects (it only accepts form-data/mixed), so parse the boundary here.
	var mr *multipart.Reader
	if mt, params, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err == nil &&
		strings.HasPrefix(mt, "multipart/") && params["boundary"] != "" {
		mr = multipart.NewReader(r.Body, params["boundary"])
	}
	if mr == nil {
		// uploadType=media: raw body, no metadata.
		content, _ = io.ReadAll(r.Body)
		newFile.Name = "uploaded_file"
		newFile.MimeType = "application/octet-stream"
	} else {
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				testutil.MustError(testutil.ReasonBadRequest).WriteError(w, "")
				return
			}
			if strings.Contains(part.Header.Get("Content-Type"), "application/json") {
				_ = json.NewDecoder(part).Decode(&newFile)
			} else {
				content, _ = io.ReadAll(part)
			}
		}
	}

	resp, errReason := m.storeUpload(&newFile, content, updateID)
	if errReason != "" {
		testutil.MustError(errReason).WriteError(w, "")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// storeUpload commits an uploaded file (create, or content update when
// updateID is set). It returns a Google error reason key on failure.
func (m *MockDriveServer) storeUpload(meta *MockFile, content []byte, updateID string) (*MockFile, string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var add int64 = int64(len(content))
	var target *MockFile
	if updateID != "" {
		existing, ok := m.files[updateID]
		if !ok {
			return nil, testutil.ReasonNotFound
		}
		add -= existing.Size
		target = existing
	}
	if add > 0 && m.quotaRejectsLocked(add) {
		return nil, testutil.ReasonStorageQuotaExceeded
	}
	if target == nil && m.parentsMissingLocked(meta.Parents) {
		return nil, testutil.ReasonNotFound
	}
	if target == nil {
		if reason := m.presetIDRejectLocked(meta.ID); reason != "" {
			return nil, reason
		}
		// Drive binds a preset ID when the upload is committed (S6.1b: an
		// open resumable session does not reserve it; finishing it after the
		// ID was used answers 409).
		if m.presetIDInUseLocked(meta.ID) {
			return nil, testutil.ReasonFileIDInUse
		}
	}

	if target == nil {
		target = meta.clone()
		if target.ID == "" {
			target.ID = m.newID("uploaded_")
		}
		if len(target.Parents) == 0 {
			target.Parents = []string{"root"}
		}
		if target.MimeType == "" {
			target.MimeType = "application/octet-stream"
		}
		m.files[target.ID] = target
	} else if meta.Name != "" {
		target.Name = meta.Name
	}

	target.Content = content
	target.Size = int64(len(content))
	hash := md5.Sum(content)
	target.Md5Checksum = hex.EncodeToString(hash[:])
	if meta.ModifiedTime != "" {
		target.ModifiedTime = meta.ModifiedTime
	} else {
		target.ModifiedTime = time.Now().UTC().Format(time.RFC3339)
	}
	return target.clone(), ""
}

func (m *MockDriveServer) handleInitiateResumableUpload(w http.ResponseWriter, r *http.Request, updateID string) {
	var newFile MockFile
	_ = json.NewDecoder(r.Body).Decode(&newFile)

	m.mu.Lock()
	if updateID == "" {
		if reason := m.presetIDRejectLocked(newFile.ID); reason != "" {
			m.mu.Unlock()
			testutil.MustError(reason).WriteError(w, "")
			return
		}
		if n, err := strconv.ParseInt(r.Header.Get("X-Upload-Content-Length"), 10, 64); err == nil && m.quotaRejectsLocked(n) {
			m.mu.Unlock()
			testutil.MustError(testutil.ReasonStorageQuotaExceeded).WriteError(w, "")
			return
		}
	}
	uploadID := m.newID("session_")
	m.uploadSlots[uploadID] = &uploadSlot{file: &newFile, updateID: updateID}
	m.mu.Unlock()

	w.Header().Set("Location", m.server.URL+resumableSessionPrefix+uploadID)
	w.WriteHeader(http.StatusOK)
}

// handleResumableUpload accepts one chunk (Content-Range: bytes a-b/total or
// bytes */total). Incomplete uploads answer 308 with a Range header.
func (m *MockDriveServer) handleResumableUpload(w http.ResponseWriter, r *http.Request) {
	uploadID := strings.TrimPrefix(r.URL.Path, resumableSessionPrefix)
	body, _ := io.ReadAll(r.Body)

	m.mu.Lock()
	slot, exists := m.uploadSlots[uploadID]
	if !exists {
		m.mu.Unlock()
		testutil.MustError(testutil.ReasonNotFound).WriteError(w, "")
		return
	}
	slot.file.Content = append(slot.file.Content, body...)
	received := int64(len(slot.file.Content))
	// Content-Range: "bytes a-b/total", "bytes a-b/*" (more chunks follow,
	// total unknown) or "bytes */total" (final / status query).
	incomplete := false
	if cr := r.Header.Get("Content-Range"); cr != "" {
		if i := strings.LastIndex(cr, "/"); i >= 0 {
			if tot := cr[i+1:]; tot == "*" {
				incomplete = true
			} else if n, err := strconv.ParseInt(tot, 10, 64); err == nil && received < n {
				incomplete = true
			}
		}
	}
	if incomplete {
		m.mu.Unlock()
		if received > 0 {
			w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", received-1))
		}
		// Real Google behaviour: clients send "X-GUploader-No-308: yes" and
		// get 200 + "X-Http-Status-Code-Override: 308" instead of a bare 308.
		if strings.EqualFold(r.Header.Get("X-GUploader-No-308"), "yes") {
			w.Header().Set("X-Http-Status-Code-Override", "308")
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusPermanentRedirect)
		return
	}
	delete(m.uploadSlots, uploadID)
	content := slot.file.Content
	slot.file.Content = nil
	m.mu.Unlock()

	resp, errReason := m.storeUpload(slot.file, content, slot.updateID)
	if errReason != "" {
		testutil.MustError(errReason).WriteError(w, "")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (m *MockDriveServer) handleStartPageToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, `{"kind":"drive#startPageToken","startPageToken":"1"}`)
}

func (m *MockDriveServer) handleChanges(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, `{"kind":"drive#changeList","newStartPageToken":"2","changes":[]}`)
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
