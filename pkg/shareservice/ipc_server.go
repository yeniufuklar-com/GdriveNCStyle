package shareservice

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/ncommander"
)

// IPCServer exposes authenticated local control and SSE streaming over Unix socket / loopback.
type IPCServer struct {
	mu          sync.Mutex
	daemon      *Daemon
	dataDir     string
	token       string
	listener    net.Listener
	server      *http.Server
	cleanup     func()
	sseMu       sync.Mutex
	subscribers map[chan SSEEvent]struct{}
	tailscale   TailscaleOps
}

// NewIPCServer creates an IPCServer bound to daemon.
func NewIPCServer(daemon *Daemon, dataDir string, token string) *IPCServer {
	return &IPCServer{
		daemon:      daemon,
		dataDir:     dataDir,
		token:       token,
		subscribers: make(map[chan SSEEvent]struct{}),
		tailscale:   defaultTailscaleOps(),
	}
}

// Start binds the platform IPC transport and serves HTTP requests.
func (s *IPCServer) Start(preferredPort int) error {
	ln, cleanup, err := listenIPC(s.dataDir, preferredPort)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           s.authMiddleware(s.routes()),
		ReadHeaderTimeout: 5 * time.Second,
	}

	s.mu.Lock()
	s.listener = ln
	s.cleanup = cleanup
	s.server = srv
	s.mu.Unlock()

	go func() {
		_ = srv.Serve(ln)
	}()
	return nil
}

// Stop gracefully closes the IPC listener and active SSE streams.
func (s *IPCServer) Stop(ctx context.Context) error {
	s.sseMu.Lock()
	for ch := range s.subscribers {
		close(ch)
		delete(s.subscribers, ch)
	}
	s.sseMu.Unlock()

	s.mu.Lock()
	srv := s.server
	cleanup := s.cleanup
	s.server = nil
	s.listener = nil
	s.cleanup = nil
	s.mu.Unlock()

	var err error
	if srv != nil {
		err = srv.Shutdown(ctx)
	}
	if cleanup != nil {
		cleanup()
	}
	return err
}

// BroadcastEvent sends an SSEEvent to all currently connected GUI subscribers.
func (s *IPCServer) BroadcastEvent(eventType string, payload interface{}) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	ev := SSEEvent{Type: eventType, Data: raw}
	s.sseMu.Lock()
	for ch := range s.subscribers {
		select {
		case ch <- ev:
		default:
			// Drop if subscriber buffer is full so IPC never blocks share traffic
		}
	}
	s.sseMu.Unlock()
}

func (s *IPCServer) addSubscriber() chan SSEEvent {
	ch := make(chan SSEEvent, 64)
	s.sseMu.Lock()
	s.subscribers[ch] = struct{}{}
	s.sseMu.Unlock()
	return ch
}

func (s *IPCServer) removeSubscriber(ch chan SSEEvent) {
	s.sseMu.Lock()
	if _, ok := s.subscribers[ch]; ok {
		delete(s.subscribers, ch)
		close(ch)
	}
	s.sseMu.Unlock()
}

func isValidLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || h == "localhost" || h == "unix" || h == "127.0.0.1" || h == "[::1]" {
		return true
	}
	if parsedHost, _, err := net.SplitHostPort(h); err == nil {
		return parsedHost == "localhost" || parsedHost == "127.0.0.1" || parsedHost == "::1"
	}
	return false
}

func (s *IPCServer) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Reject browser-originated requests (CORS/CSRF defense) and DNS rebinding hosts
		if r.Header.Get("Origin") != "" {
			writeIPCError(w, http.StatusForbidden, "ORIGIN_FORBIDDEN", "origin header not allowed on IPC")
			return
		}
		if !isValidLoopbackHost(r.Host) {
			writeIPCError(w, http.StatusForbidden, "INVALID_HOST", "invalid Host header")
			return
		}

		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer ") {
			writeIPCError(w, http.StatusUnauthorized, "UNAUTHORIZED", "missing bearer token")
			return
		}
		got := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) != 1 {
			writeIPCError(w, http.StatusUnauthorized, "UNAUTHORIZED", "invalid bearer token")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (s *IPCServer) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/health", s.handleHealth)
	mux.HandleFunc("/v1/status", s.handleStatus)
	mux.HandleFunc("/v1/shares", s.handleSharesRoot)
	mux.HandleFunc("/v1/shares/stop-all", s.handleStopAllShares)
	mux.HandleFunc("/v1/shares/", s.handleShareByID)
	mux.HandleFunc("/v1/weblinks/dashboard", s.handleWebLinkDashboard)
	mux.HandleFunc("/v1/weblinks/archive", s.handleWebLinkArchiveRoot)
	mux.HandleFunc("/v1/weblinks/archive/", s.handleWebLinkArchiveItem)
	mux.HandleFunc("/v1/weblinks/", s.handleWebLinkAction)
	mux.HandleFunc("/v1/activity", s.handleActivity)
	mux.HandleFunc("/v1/config/reload", s.handleConfigReload)
	mux.HandleFunc("/v1/logs", s.handleLogs)
	mux.HandleFunc("/v1/mail/test", s.handleMailTest)
	mux.HandleFunc("/v1/mail/send-now", s.handleMailSendNow)
	mux.HandleFunc("/v1/cloudrelay/status", s.handleCloudRelayStatus)
	mux.HandleFunc("/v1/cloudrelay/jobs", s.handleCloudRelayJobs)
	mux.HandleFunc("/v1/cloudrelay/sync-now", s.handleCloudRelaySyncNow)
	mux.HandleFunc("/v1/events", s.handleEvents)
	s.tailscaleRoutes(mux)
	return mux
}

func writeIPCJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeIPCError(w http.ResponseWriter, status int, code, msg string) {
	writeIPCJSON(w, status, IPCError{Error: msg, Code: code})
}

func (s *IPCServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "GET required")
		return
	}
	writeIPCJSON(w, http.StatusOK, HealthResponse{
		OK:      true,
		PID:     os.Getpid(),
		Version: s.daemon.Version(),
	})
}

func (s *IPCServer) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "GET required")
		return
	}
	writeIPCJSON(w, http.StatusOK, s.daemon.Status())
}

func (s *IPCServer) handleSharesRoot(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		shares := s.daemon.HostManager().GetShares()
		if shares == nil {
			shares = []ncommander.NCShareInfo{}
		}
		writeIPCJSON(w, http.StatusOK, shares)
	case http.MethodPost:
		var req ncommander.NCShareCreateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeIPCError(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
			return
		}
		info, err := s.daemon.HostManager().CreateShare(req)
		if err != nil {
			writeIPCError(w, http.StatusBadRequest, "CREATE_FAILED", err.Error())
			return
		}
		s.BroadcastEvent("nc:shares-changed", info)
		writeIPCJSON(w, http.StatusCreated, info)
	default:
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "GET or POST required")
	}
}

func (s *IPCServer) handleStopAllShares(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "POST required")
		return
	}
	if err := s.daemon.HostManager().StopAllShares(); err != nil {
		writeIPCError(w, http.StatusInternalServerError, "STOP_ALL_FAILED", err.Error())
		return
	}
	s.BroadcastEvent("nc:shares-changed", map[string]string{"action": "stopped_all"})
	writeIPCJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *IPCServer) handleShareByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/v1/shares/")
	rest = strings.Trim(rest, "/")
	if rest == "" {
		writeIPCError(w, http.StatusBadRequest, "MISSING_ID", "share_id required")
		return
	}
	parts := strings.Split(rest, "/")
	shareID := parts[0]

	if len(parts) == 2 && parts[1] == "kick" {
		if r.Method != http.MethodPost {
			writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "POST required")
			return
		}
		var body struct {
			SessionID string `json:"session_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.SessionID) == "" {
			writeIPCError(w, http.StatusBadRequest, "INVALID_REQUEST", "session_id required")
			return
		}
		if err := s.daemon.HostManager().KickSession(shareID, body.SessionID); err != nil {
			writeIPCError(w, http.StatusBadRequest, "KICK_FAILED", err.Error())
			return
		}
		writeIPCJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}

	if len(parts) > 1 {
		writeIPCError(w, http.StatusNotFound, "NOT_FOUND", "unknown share subroute")
		return
	}

	switch r.Method {
	case http.MethodGet:
		st, err := s.daemon.HostManager().GetShareStatus(shareID)
		if err != nil {
			writeIPCError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
			return
		}
		writeIPCJSON(w, http.StatusOK, st)
	case http.MethodPatch:
		var req ncommander.NCShareUpdateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeIPCError(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
			return
		}
		info, err := s.daemon.HostManager().UpdateShare(shareID, req)
		if err != nil {
			writeIPCError(w, http.StatusBadRequest, "UPDATE_FAILED", err.Error())
			return
		}
		s.BroadcastEvent("nc:shares-changed", info)
		writeIPCJSON(w, http.StatusOK, info)
	case http.MethodDelete:
		if err := s.daemon.HostManager().StopShare(shareID); err != nil {
			writeIPCError(w, http.StatusBadRequest, "STOP_FAILED", err.Error())
			return
		}
		s.BroadcastEvent("nc:shares-changed", map[string]string{"share_id": shareID, "action": "stopped"})
		writeIPCJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	default:
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "GET, PATCH, or DELETE required")
	}
}

func (s *IPCServer) handleWebLinkDashboard(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "GET required")
		return
	}
	dash := s.daemon.HostManager().GetWebLinkDashboard()
	if dash.Live == nil {
		dash.Live = []ncommander.NCShareInfo{}
	}
	if dash.Archive == nil {
		dash.Archive = []ncommander.NCWebLinkArchiveEntry{}
	}
	writeIPCJSON(w, http.StatusOK, dash)
}

func (s *IPCServer) handleWebLinkAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "POST required")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/v1/weblinks/")
	rest = strings.Trim(rest, "/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 {
		writeIPCError(w, http.StatusNotFound, "NOT_FOUND", "invalid weblink route")
		return
	}
	shareID, action := parts[0], parts[1]
	switch action {
	case "extend":
		var req ncommander.NCWebLinkExtendRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeIPCError(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
			return
		}
		info, err := s.daemon.HostManager().ExtendWebLink(shareID, req)
		if err != nil {
			writeIPCError(w, http.StatusBadRequest, "EXTEND_FAILED", err.Error())
			return
		}
		s.BroadcastEvent("nc:shares-changed", info)
		writeIPCJSON(w, http.StatusOK, info)
	case "reactivate":
		info, err := s.daemon.HostManager().ReactivateWebLink(shareID)
		if err != nil {
			writeIPCError(w, http.StatusBadRequest, "REACTIVATE_FAILED", err.Error())
			return
		}
		s.BroadcastEvent("nc:shares-changed", info)
		writeIPCJSON(w, http.StatusOK, info)
	default:
		writeIPCError(w, http.StatusNotFound, "NOT_FOUND", "unknown weblink action")
	}
}

func (s *IPCServer) handleWebLinkArchiveRoot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "DELETE required")
		return
	}
	if err := s.daemon.HostManager().ClearWebLinkArchive(); err != nil {
		writeIPCError(w, http.StatusInternalServerError, "CLEAR_FAILED", err.Error())
		return
	}
	s.BroadcastEvent("nc:shares-changed", map[string]string{"action": "archive_cleared"})
	writeIPCJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *IPCServer) handleWebLinkArchiveItem(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "DELETE required")
		return
	}
	shareID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/v1/weblinks/archive/"), "/")
	if shareID == "" {
		writeIPCError(w, http.StatusBadRequest, "MISSING_ID", "share_id required")
		return
	}
	if err := s.daemon.HostManager().DeleteWebLinkArchiveEntry(shareID); err != nil {
		writeIPCError(w, http.StatusBadRequest, "DELETE_FAILED", err.Error())
		return
	}
	s.BroadcastEvent("nc:shares-changed", map[string]string{"share_id": shareID, "action": "archive_deleted"})
	writeIPCJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *IPCServer) handleActivity(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "GET required")
		return
	}
	shareID := r.URL.Query().Get("share_id")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 50
	}
	events := s.daemon.HostManager().GetRecentActivity(shareID, limit)
	if events == nil {
		events = []ncommander.NCShareActivityEvent{}
	}
	writeIPCJSON(w, http.StatusOK, events)
}

func (s *IPCServer) handleConfigReload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "POST required")
		return
	}
	if err := s.daemon.ReloadConfig(); err != nil {
		writeIPCError(w, http.StatusInternalServerError, "RELOAD_FAILED", err.Error())
		return
	}
	writeIPCJSON(w, http.StatusOK, s.daemon.Status())
}

func (s *IPCServer) handleLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "GET required")
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	res, err := s.daemon.Logger().QueryLogs(LogQueryFilter{
		Level:    q.Get("level"),
		Category: q.Get("category"),
		ShareID:  q.Get("share_id"),
		RemoteIP: q.Get("ip"),
		Query:    q.Get("q"),
		Limit:    limit,
	})
	if err != nil {
		writeIPCError(w, http.StatusInternalServerError, "LOGS_ERROR", err.Error())
		return
	}
	writeIPCJSON(w, http.StatusOK, res)
}

func (s *IPCServer) handleMailTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "POST required")
		return
	}
	var svcCfg config.ShareServiceConfig
	if err := json.NewDecoder(r.Body).Decode(&svcCfg); err != nil {
		writeIPCError(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	if err := s.daemon.TestMail(r.Context(), svcCfg); err != nil {
		writeIPCError(w, http.StatusBadRequest, "MAIL_TEST_FAILED", err.Error())
		return
	}
	writeIPCJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *IPCServer) handleMailSendNow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "POST required")
		return
	}
	if err := s.daemon.SendReportNow(r.Context()); err != nil {
		writeIPCError(w, http.StatusBadRequest, "MAIL_REPORT_FAILED", err.Error())
		return
	}
	writeIPCJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *IPCServer) handleEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "GET required")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeIPCError(w, http.StatusInternalServerError, "SSE_UNSUPPORTED", "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ch := s.addSubscriber()
	defer s.removeSubscriber(ch)

	keepalive := time.NewTicker(20 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			payload, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", payload)
			flusher.Flush()
		}
	}
}

func (s *IPCServer) handleCloudRelayStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "GET required")
		return
	}
	rs := s.daemon.RelaySync()
	if rs == nil {
		writeIPCJSON(w, http.StatusOK, RelaySyncStatus{})
		return
	}
	writeIPCJSON(w, http.StatusOK, rs.Status())
}

func (s *IPCServer) handleCloudRelayJobs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "GET required")
		return
	}
	rs := s.daemon.RelaySync()
	if rs == nil {
		writeIPCJSON(w, http.StatusOK, map[string]any{"jobs": []ncommander.RemoteRelayJobRecord{}})
		return
	}
	jobs, err := rs.ListJobs()
	if err != nil {
		writeIPCError(w, http.StatusInternalServerError, "RELAY_JOBS_ERROR", err.Error())
		return
	}
	writeIPCJSON(w, http.StatusOK, map[string]any{"jobs": jobs})
}

func (s *IPCServer) handleCloudRelaySyncNow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "POST required")
		return
	}
	rs := s.daemon.RelaySync()
	if rs == nil {
		writeIPCJSON(w, http.StatusOK, RelaySyncStatus{})
		return
	}
	st, err := rs.SyncNow(r.Context())
	if err != nil {
		writeIPCError(w, http.StatusBadGateway, "RELAY_SYNC_ERROR", err.Error())
		return
	}
	writeIPCJSON(w, http.StatusOK, st)
}
