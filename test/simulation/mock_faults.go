package simulation

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"

	"gdrive_mirror_wails/test/simulation/testutil"
)

// Endpoint names a Drive v3 operation as seen by the mock server.
type Endpoint string

const (
	EndpointAny Endpoint = "*"

	EndpointAbout          Endpoint = "about.get"
	EndpointFilesList      Endpoint = "files.list"
	EndpointFilesGet       Endpoint = "files.get"
	EndpointFilesCreate    Endpoint = "files.create" // metadata-only POST /files (folders, empty files)
	EndpointFilesUpdate    Endpoint = "files.update" // metadata-only PATCH /files/{id} (rename, trash, move)
	EndpointFilesDelete    Endpoint = "files.delete"
	EndpointFilesCopy      Endpoint = "files.copy"
	EndpointFilesExport    Endpoint = "files.export"
	EndpointFilesDownload  Endpoint = "files.download" // GET /files/{id}?alt=media
	EndpointUploadCreate   Endpoint = "upload.create"  // POST /upload/... multipart or media
	EndpointUploadUpdate   Endpoint = "upload.update"  // PATCH /upload/.../files/{id} multipart or media
	EndpointResumableInit  Endpoint = "upload.resumable.init"
	EndpointResumableChunk Endpoint = "upload.resumable.chunk"
	EndpointChanges        Endpoint = "changes"
	EndpointGenerateIDs    Endpoint = "files.generateIds" // WP6
	EndpointOther          Endpoint = "other"
)

// CreatingEndpoints are the endpoints whose (non-idempotent) POST can create a
// new Drive item. Retrying one of these after an ambiguous failure may create
// a duplicate (plan K2).
var CreatingEndpoints = []Endpoint{EndpointFilesCreate, EndpointFilesCopy, EndpointUploadCreate, EndpointResumableInit}

// ClassifyRequest maps an HTTP request to the Drive endpoint it targets.
func ClassifyRequest(r *http.Request) Endpoint {
	p := r.URL.Path
	q := r.URL.Query()

	if strings.HasPrefix(p, resumableSessionPrefix) {
		return EndpointResumableChunk
	}
	if strings.HasPrefix(p, "/upload/") {
		resumable := q.Get("uploadType") == "resumable"
		switch {
		case r.Method == http.MethodPost && resumable:
			return EndpointResumableInit
		case r.Method == http.MethodPost:
			return EndpointUploadCreate
		case r.Method == http.MethodPatch && resumable:
			return EndpointResumableInit
		case r.Method == http.MethodPatch:
			return EndpointUploadUpdate
		}
		return EndpointOther
	}

	clean := strings.TrimPrefix(p, "/drive/v3")
	switch {
	case clean == "/about":
		return EndpointAbout
	case clean == "/files" || clean == "/files/":
		if r.Method == http.MethodGet {
			return EndpointFilesList
		}
		if r.Method == http.MethodPost {
			return EndpointFilesCreate
		}
	case strings.HasPrefix(clean, "/files/"):
		rest := strings.TrimPrefix(clean, "/files/")
		parts := strings.Split(rest, "/")
		if len(parts) > 1 {
			switch parts[1] {
			case "copy":
				return EndpointFilesCopy
			case "export":
				return EndpointFilesExport
			}
			return EndpointOther
		}
		switch r.Method {
		case http.MethodGet:
			if parts[0] == "generateIds" {
				return EndpointGenerateIDs
			}
			if q.Get("alt") == "media" {
				return EndpointFilesDownload
			}
			return EndpointFilesGet
		case http.MethodPatch:
			return EndpointFilesUpdate
		case http.MethodDelete:
			return EndpointFilesDelete
		}
	case strings.HasPrefix(clean, "/changes"):
		return EndpointChanges
	}
	return EndpointOther
}

// FaultMode selects when and how an injected fault hits a request.
type FaultMode int

const (
	// FaultRespond answers with the error; the request has no effect.
	FaultRespond FaultMode = iota
	// FaultAfterCommit performs the request (state changes, e.g. the folder is
	// created) and then answers with the error instead of the real response.
	FaultAfterCommit
	// FaultDropAfterCommit performs the request and then closes the TCP
	// connection without any response ("create, then drop the connection").
	// The client sees a transport error (EOF / connection reset).
	FaultDropAfterCommit
	// FaultDropBeforeCommit closes the connection without performing the request.
	FaultDropBeforeCommit
)

func (m FaultMode) String() string {
	switch m {
	case FaultRespond:
		return "respond"
	case FaultAfterCommit:
		return "after-commit"
	case FaultDropAfterCommit:
		return "drop-after-commit"
	case FaultDropBeforeCommit:
		return "drop-before-commit"
	}
	return fmt.Sprintf("FaultMode(%d)", int(m))
}

// Fault describes one injected failure.
type Fault struct {
	// Endpoint restricts the fault to one endpoint ("" or EndpointAny = all).
	Endpoint Endpoint
	// Match optionally narrows the fault further (must not consume r.Body).
	Match func(r *http.Request) bool
	// Reason is a testutil.Reason* key; the response carries that reason's
	// realistic Drive JSON body and HTTP status.
	Reason string
	// Status overrides the HTTP status. With an empty Reason a generic Google
	// error body for Status is sent (e.g. Status 500 = plain backend error).
	Status int
	// RetryAfter, if set, is sent verbatim as the Retry-After header.
	RetryAfter string
	// Mode chooses respond / commit-then-fail / drop variants.
	Mode FaultMode
	// Skip lets the first Skip matching requests through untouched.
	Skip int
	// Times is how many matching requests are hit after Skip (0 = all).
	Times int
}

// FaultHandle tracks an injected fault.
type FaultHandle struct {
	Fault
	seen  atomic.Int64
	fired atomic.Int64
	off   atomic.Bool
}

// Fired returns how many requests the fault has hit.
func (h *FaultHandle) Fired() int64 { return h.fired.Load() }

// Disable stops the fault from firing again.
func (h *FaultHandle) Disable() { h.off.Store(true) }

// InjectFault registers a fault. Faults are evaluated in registration order;
// the first one that claims a request wins.
func (m *MockDriveServer) InjectFault(f Fault) *FaultHandle {
	if f.Reason != "" {
		testutil.MustError(f.Reason) // fail fast on typos
	}
	h := &FaultHandle{Fault: f}
	m.faultsMu.Lock()
	m.faults = append(m.faults, h)
	m.faultsMu.Unlock()
	return h
}

// ClearFaults removes every injected fault.
func (m *MockDriveServer) ClearFaults() {
	m.faultsMu.Lock()
	m.faults = nil
	m.faultsMu.Unlock()
}

func (m *MockDriveServer) matchFault(ep Endpoint, r *http.Request) *FaultHandle {
	m.faultsMu.Lock()
	defer m.faultsMu.Unlock()
	for _, h := range m.faults {
		if h.off.Load() {
			continue
		}
		if h.Endpoint != "" && h.Endpoint != EndpointAny && h.Endpoint != ep {
			continue
		}
		if h.Match != nil && !h.Match(r) {
			continue
		}
		n := h.seen.Add(1)
		if n <= int64(h.Skip) {
			continue
		}
		if h.Times > 0 && n > int64(h.Skip+h.Times) {
			continue
		}
		h.fired.Add(1)
		return h
	}
	return nil
}

func (f Fault) spec() testutil.ErrorSpec {
	var s testutil.ErrorSpec
	if f.Reason != "" {
		s = testutil.MustError(f.Reason)
	} else {
		code := f.Status
		if code == 0 {
			code = http.StatusInternalServerError
		}
		s = testutil.ErrorSpec{Code: code, Domain: "global", Reason: "backendError", Message: http.StatusText(code)}
		if code >= 500 {
			s.Message = "Backend Error"
		}
	}
	if f.Status != 0 {
		s.Code = f.Status
	}
	return s
}

func (m *MockDriveServer) applyFault(h *FaultHandle, w http.ResponseWriter, r *http.Request) {
	switch h.Mode {
	case FaultRespond:
		h.spec().WriteError(w, h.RetryAfter)
	case FaultAfterCommit:
		m.dispatch(httptest.NewRecorder(), r)
		h.spec().WriteError(w, h.RetryAfter)
	case FaultDropAfterCommit:
		m.dispatch(httptest.NewRecorder(), r)
		dropConnection(w)
	case FaultDropBeforeCommit:
		dropConnection(w)
	}
}

func dropConnection(w http.ResponseWriter) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		// Not hijackable (HTTP/2): best effort, abort the handler.
		panic(http.ErrAbortHandler)
	}
	conn, _, err := hj.Hijack()
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	_ = conn.Close()
}
