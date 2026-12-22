package relayserver

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxSupervisorFailures = 5
	supervisorBanDuration = 15 * time.Minute
	minSupervisorPassLen  = 8
	ssePingInterval       = 15 * time.Second
	maxRequestBodyBytes   = 8 * 1024 * 1024
)

type authFailureState struct {
	count    int
	bannedAt time.Time
	banUntil time.Time
}

// authGuard protects /api/v1/supervisor/auth against brute-force guessing per IP.
type authGuard struct {
	mu     sync.Mutex
	states map[string]*authFailureState
}

func newAuthGuard() *authGuard {
	return &authGuard{states: make(map[string]*authFailureState)}
}

func (g *authGuard) checkAllowed(ip string, now time.Time) (bool, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	st, ok := g.states[ip]
	if !ok {
		return true, 0
	}
	if !st.banUntil.IsZero() && now.Before(st.banUntil) {
		retryAfter := int(time.Until(st.banUntil).Seconds())
		if retryAfter < 1 {
			retryAfter = 1
		}
		return false, retryAfter
	}
	if !st.banUntil.IsZero() && !now.Before(st.banUntil) {
		delete(g.states, ip)
	}
	return true, 0
}

func (g *authGuard) recordFailure(ip string, now time.Time) (banned bool, retryAfter int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	st, ok := g.states[ip]
	if !ok {
		st = &authFailureState{}
		g.states[ip] = st
	}
	if !st.banUntil.IsZero() && now.Before(st.banUntil) {
		ra := int(st.banUntil.Sub(now).Seconds())
		if ra < 1 {
			ra = 1
		}
		return true, ra
	}
	st.count++
	if st.count >= maxSupervisorFailures {
		st.bannedAt = now
		st.banUntil = now.Add(supervisorBanDuration)
		return true, int(supervisorBanDuration.Seconds())
	}
	return false, 0
}

func (g *authGuard) recordSuccess(ip string) {
	g.mu.Lock()
	delete(g.states, ip)
	g.mu.Unlock()
}

type reqIdentity struct {
	clientID     string
	clientName   string
	isSupervisor bool
}

// Server exposes the HTTP/TLS REST + SSE API for gdrivetools-relay.
type Server struct {
	cfg       Config
	store     *Store
	cipher    *EnvelopeCipher
	engine    *Engine
	masterKey []byte
	guard     *authGuard
	mux       *http.ServeMux
	nowFunc   func() time.Time
}

// NewServer builds an HTTP handler wiring authentication, supervisor controls,
// job endpoints, delta cursor sync, and live SSE streaming.
func NewServer(cfg Config, store *Store, cipher *EnvelopeCipher, engine *Engine, masterKey []byte) *Server {
	cfg.Normalize()
	s := &Server{
		cfg:       cfg,
		store:     store,
		cipher:    cipher,
		engine:    engine,
		masterKey: masterKey,
		guard:     newAuthGuard(),
		mux:       http.NewServeMux(),
		nowFunc:   func() time.Time { return time.Now().UTC() },
	}
	s.registerRoutes()
	return s
}

// Handler returns the root http.Handler.
func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /health", s.handleHealth)

	s.mux.HandleFunc("POST /api/v1/supervisor/auth", s.withAPIAuth(s.handleSupervisorAuth))
	s.mux.HandleFunc("GET /api/v1/supervisor/status", s.withAPIAuth(s.handleSupervisorStatus))
	s.mux.HandleFunc("POST /api/v1/supervisor/password", s.withAPIAuth(s.handleSupervisorPassword))
	s.mux.HandleFunc("POST /api/v1/supervisor/revoke-all", s.withAPIAuth(s.handleSupervisorRevokeAll))
	s.mux.HandleFunc("POST /api/v1/admin/password", s.withAPIAuth(s.handleAdminPassword))
	s.mux.HandleFunc("POST /api/v1/admin/verify", s.withAPIAuth(s.handleAdminVerify))

	s.mux.HandleFunc("GET /api/v1/clients", s.withAPIAuth(s.handleListClients))

	s.mux.HandleFunc("POST /api/v1/jobs", s.withAPIAuth(s.handleCreateJob))
	s.mux.HandleFunc("GET /api/v1/jobs", s.withAPIAuth(s.handleListJobs))
	s.mux.HandleFunc("GET /api/v1/jobs/{id}", s.withAPIAuth(s.handleGetJob))
	s.mux.HandleFunc("GET /api/v1/jobs/{id}/summary", s.withAPIAuth(s.handleGetJobSummary))
	s.mux.HandleFunc("POST /api/v1/jobs/{id}/items", s.withAPIAuth(s.handleAppendItems))
	s.mux.HandleFunc("POST /api/v1/jobs/{id}/pause", s.withAPIAuth(s.handlePauseJob))
	s.mux.HandleFunc("POST /api/v1/jobs/{id}/resume", s.withAPIAuth(s.handleResumeJob))
	s.mux.HandleFunc("POST /api/v1/jobs/{id}/cancel", s.withAPIAuth(s.handleCancelJob))
	s.mux.HandleFunc("POST /api/v1/jobs/{id}/retry", s.withAPIAuth(s.handleRetryJob))
	s.mux.HandleFunc("PATCH /api/v1/jobs/{id}/priority", s.withAPIAuth(s.handleUpdatePriority))
	s.mux.HandleFunc("DELETE /api/v1/jobs/{id}", s.withAPIAuth(s.handleDeleteJob))

	s.mux.HandleFunc("GET /api/v1/events", s.withAPIAuth(s.handleListEvents))
	s.mux.HandleFunc("GET /api/v1/events/stream", s.withAPIAuth(s.handleEventsStream))
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{
		"ok":    false,
		"error": code,
		"msg":   msg,
	})
}

func clientIPFromRequest(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func secureEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func (s *Server) checkAPIAuth(r *http.Request) bool {
	hasBearer := strings.TrimSpace(s.cfg.APIToken) != ""
	hasBasic := strings.TrimSpace(s.cfg.APIUsername) != "" || s.cfg.APIPassword != ""
	if !hasBearer && !hasBasic {
		return true
	}

	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if hasBearer && strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
		token := strings.TrimSpace(authHeader[7:])
		if secureEqual(token, strings.TrimSpace(s.cfg.APIToken)) {
			return true
		}
	}
	if hasBasic {
		if u, p, ok := r.BasicAuth(); ok {
			if secureEqual(u, strings.TrimSpace(s.cfg.APIUsername)) && secureEqual(p, s.cfg.APIPassword) {
				return true
			}
		}
	}
	return false
}

func (s *Server) withAPIAuth(next func(http.ResponseWriter, *http.Request, reqIdentity)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.checkAPIAuth(r) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "API kimlik doğrulaması başarısız")
			return
		}
		clientID := strings.TrimSpace(r.Header.Get("X-Client-ID"))
		if clientID == "" {
			writeError(w, http.StatusBadRequest, "missing_client_id", "X-Client-ID başlığı zorunludur")
			return
		}
		clientName := strings.TrimSpace(r.Header.Get("X-Client-Name"))
		_ = s.store.TouchClient(clientID, clientName)

		id := reqIdentity{
			clientID:   clientID,
			clientName: clientName,
		}

		// Optional X-Supervisor-Token header. On supervisor-authorized endpoints an
		// invalid/outdated token returns 401 supervisor_token_invalid so clients
		// immediately detect password rotation. Admin-password-authenticated endpoints
		// (plus login/status) must keep working even when the client still carries an
		// old Supervisor token after a password reset or rotation.
		if supToken := strings.TrimSpace(r.Header.Get("X-Supervisor-Token")); supToken != "" {
			_, ver, err := s.store.GetSupervisorAuthState()
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal_error", "supervisor durumu okunamadı")
				return
			}
			if _, vErr := VerifySupervisorToken(s.masterKey, supToken, ver, s.nowFunc()); vErr != nil {
				if !supervisorTokenOptionalPath(r.URL.Path) {
					writeError(w, http.StatusUnauthorized, "supervisor_token_invalid", "supervisor oturumu geçersiz veya parola değiştirildi")
					return
				}
			} else {
				id.isSupervisor = true
			}
		}

		next(w, r, id)
	}
}

// supervisorTokenOptionalPath lists endpoints that authenticate their own
// credentials (Supervisor login or Admin password) or report session state, so
// a stale X-Supervisor-Token header must not mask the real authentication result.
func supervisorTokenOptionalPath(path string) bool {
	switch path {
	case "/api/v1/supervisor/auth",
		"/api/v1/supervisor/status",
		"/api/v1/supervisor/password",
		"/api/v1/supervisor/revoke-all",
		"/api/v1/admin/password",
		"/api/v1/admin/verify":
		return true
	default:
		return false
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	hc, _ := s.engine.backend.HealthCheck(r.Context())
	rcloneOK := false
	rcloneVer := ""
	if hc != nil {
		rcloneOK = hc.OK
		rcloneVer = hc.Version
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"version":          s.cfg.Version,
		"rclone_ok":        rcloneOK,
		"rclone_version":   rcloneVer,
		"active_transfers": s.engine.ActiveTransfers(),
		"max_concurrent":   s.cfg.GlobalMaxConcurrent,
	})
}

func (s *Server) handleSupervisorAuth(w http.ResponseWriter, r *http.Request, id reqIdentity) {
	ip := clientIPFromRequest(r)
	now := s.nowFunc()
	if allowed, retryAfter := s.guard.checkAllowed(ip, now); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		writeError(w, http.StatusTooManyRequests, "rate_limited", "çok fazla başarısız deneme; lütfen daha sonra tekrar deneyin")
		return
	}

	var req struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "geçersiz JSON gövdesi")
		return
	}

	hash, ver, err := s.store.GetSupervisorAuthState()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "supervisor parolası okunamadı")
		return
	}
	ok, err := VerifyPassword(req.Password, hash)
	if err != nil || !ok {
		banned, retryAfter := s.guard.recordFailure(ip, now)
		if banned {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			writeError(w, http.StatusTooManyRequests, "rate_limited", "çok fazla başarısız deneme; IP geçici olarak engellendi")
			return
		}
		writeError(w, http.StatusUnauthorized, "invalid_password", "supervisor parolası hatalı")
		return
	}
	s.guard.recordSuccess(ip)

	expiresAt := now.Add(s.cfg.SupervisorTokenTTL)
	token, err := SignSupervisorToken(s.masterKey, SupervisorClaims{
		Version:   ver,
		ClientID:  id.clientID,
		IssuedAt:  now.Unix(),
		ExpiresAt: expiresAt.Unix(),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "supervisor token üretilemedi")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"supervisor_token": token,
		"password_version": ver,
		"expires_at":       expiresAt.Format(time.RFC3339),
	})
}

func (s *Server) handleSupervisorStatus(w http.ResponseWriter, _ *http.Request, id reqIdentity) {
	_, ver, err := s.store.GetSupervisorAuthState()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "supervisor durumu okunamadı")
		return
	}
	adminSame, err := s.store.IsAdminSameAsSupervisor()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "admin durumu okunamadı")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"active":                   id.isSupervisor,
		"password_version":         ver,
		"admin_same_as_supervisor": adminSame,
	})
}

func (s *Server) handleSupervisorPassword(w http.ResponseWriter, r *http.Request, id reqIdentity) {
	var req struct {
		AdminPassword string `json:"admin_password"`
		NewPassword   string `json:"new_password"`
		KeepSession   bool   `json:"keep_session"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "geçersiz JSON gövdesi")
		return
	}
	if !s.verifyAdmin(w, r, req.AdminPassword) {
		return
	}
	if len(req.NewPassword) < minSupervisorPassLen {
		writeError(w, http.StatusBadRequest, "weak_password", fmt.Sprintf("yeni parola en az %d karakter olmalıdır", minSupervisorPassLen))
		return
	}

	newHash, err := HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "yeni parola hash'lenemedi")
		return
	}
	newVer, err := s.store.UpdateSupervisorPassword(newHash)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "parola güncellenemedi")
		return
	}

	now := s.nowFunc()
	if !req.KeepSession {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "password_version": newVer})
		return
	}
	expiresAt := now.Add(s.cfg.SupervisorTokenTTL)
	newToken, err := SignSupervisorToken(s.masterKey, SupervisorClaims{
		Version:   newVer,
		ClientID:  id.clientID,
		IssuedAt:  now.Unix(),
		ExpiresAt: expiresAt.Unix(),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "yeni token üretilemedi")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"supervisor_token": newToken,
		"password_version": newVer,
		"expires_at":       expiresAt.Format(time.RFC3339),
	})
}

// verifyAdmin checks the Admin password with the shared brute-force guard.
// On failure it writes the HTTP error response and returns false.
func (s *Server) verifyAdmin(w http.ResponseWriter, r *http.Request, password string) bool {
	ip := clientIPFromRequest(r)
	now := s.nowFunc()
	if allowed, retryAfter := s.guard.checkAllowed(ip, now); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		writeError(w, http.StatusTooManyRequests, "rate_limited", "çok fazla başarısız deneme; lütfen daha sonra tekrar deneyin")
		return false
	}
	hash, err := s.store.GetAdminHash()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "admin parolası okunamadı")
		return false
	}
	ok, vErr := VerifyPassword(password, hash)
	if vErr != nil || !ok {
		banned, retryAfter := s.guard.recordFailure(ip, now)
		if banned {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			writeError(w, http.StatusTooManyRequests, "rate_limited", "IP geçici olarak engellendi")
			return false
		}
		writeError(w, http.StatusUnauthorized, "invalid_admin_password", "admin parolası hatalı")
		return false
	}
	s.guard.recordSuccess(ip)
	return true
}

// handleSupervisorRevokeAll invalidates every supervisor session (Admin password required).
func (s *Server) handleSupervisorRevokeAll(w http.ResponseWriter, r *http.Request, _ reqIdentity) {
	var req struct {
		AdminPassword string `json:"admin_password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "geçersiz JSON gövdesi")
		return
	}
	if !s.verifyAdmin(w, r, req.AdminPassword) {
		return
	}
	ver, err := s.store.BumpSupervisorVersion()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "oturumlar sonlandırılamadı")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "password_version": ver})
}

// handleAdminPassword rotates the Admin password (current Admin password required).
func (s *Server) handleAdminPassword(w http.ResponseWriter, r *http.Request, _ reqIdentity) {
	var req struct {
		CurrentAdminPassword string `json:"current_admin_password"`
		NewAdminPassword     string `json:"new_admin_password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "geçersiz JSON gövdesi")
		return
	}
	if !s.verifyAdmin(w, r, req.CurrentAdminPassword) {
		return
	}
	if len(req.NewAdminPassword) < minSupervisorPassLen {
		writeError(w, http.StatusBadRequest, "weak_password", fmt.Sprintf("yeni parola en az %d karakter olmalıdır", minSupervisorPassLen))
		return
	}
	h, err := HashPassword(req.NewAdminPassword)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "yeni parola hash'lenemedi")
		return
	}
	if err := s.store.UpdateAdminPassword(h); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "admin parolası güncellenemedi")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleAdminVerify checks the Admin password without changing it. The UI uses
// this to unlock the destructive Admin operations for the current panel session.
func (s *Server) handleAdminVerify(w http.ResponseWriter, r *http.Request, _ reqIdentity) {
	var req struct {
		AdminPassword string `json:"admin_password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "geçersiz JSON gövdesi")
		return
	}
	if !s.verifyAdmin(w, r, req.AdminPassword) {
		return
	}
	adminSame, err := s.store.IsAdminSameAsSupervisor()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "admin durumu okunamadı")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                       true,
		"admin_same_as_supervisor": adminSame,
	})
}

func (s *Server) handleListClients(w http.ResponseWriter, _ *http.Request, id reqIdentity) {
	if !id.isSupervisor {
		writeError(w, http.StatusForbidden, "forbidden", "cihaz listesi yalnızca supervisor yetkisiyle görüntülenebilir")
		return
	}
	clients, err := s.store.ListClients()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	if clients == nil {
		clients = []RelayClient{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"clients": clients})
}

func (s *Server) authorizeJob(w http.ResponseWriter, jobID string, id reqIdentity) (*RelayJob, bool) {
	job, err := s.store.GetJob(jobID)
	if errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "iş bulunamadı")
		return nil, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return nil, false
	}
	if !id.isSupervisor && job.ClientID != id.clientID {
		writeError(w, http.StatusForbidden, "forbidden", "bu işe erişim yetkiniz yok")
		return nil, false
	}
	return job, true
}

func (s *Server) handleCreateJob(w http.ResponseWriter, r *http.Request, id reqIdentity) {
	var req CreateJobRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "geçersiz JSON gövdesi")
		return
	}
	if req.Credentials.Src.Type == "" || req.Credentials.Dst.Type == "" {
		writeError(w, http.StatusBadRequest, "invalid_credentials", "kaynak ve hedef bağlantı bilgileri eksik")
		return
	}
	credBlob, err := s.cipher.Encrypt(req.Credentials)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "kimlik zarfı şifrelenemedi")
		return
	}

	credExpires := s.nowFunc().Add(s.cfg.CredentialTTL)
	job, created, err := s.store.CreateJob(id.clientID, id.clientName, req, credBlob, credExpires)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	if created {
		s.engine.Wake()
		writeJSON(w, http.StatusAccepted, job)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request, id reqIdentity) {
	q := r.URL.Query()
	includeAll := false
	filterClientID := id.clientID
	if id.isSupervisor {
		if q.Get("all") == "1" || strings.EqualFold(q.Get("all"), "true") {
			includeAll = true
			filterClientID = strings.TrimSpace(q.Get("client_id"))
		} else if cid := strings.TrimSpace(q.Get("client_id")); cid != "" {
			includeAll = true
			filterClientID = cid
		}
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))

	jobs, err := s.store.ListJobs(JobListFilter{
		ClientID:   filterClientID,
		IncludeAll: includeAll,
		Status:     q.Get("status"),
		Limit:      limit,
		Offset:     offset,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	if jobs == nil {
		jobs = []RelayJob{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": jobs})
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request, id reqIdentity) {
	jobID := r.PathValue("id")
	job, ok := s.authorizeJob(w, jobID, id)
	if !ok {
		return
	}
	q := r.URL.Query()
	offset, _ := strconv.Atoi(q.Get("offset"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	items, err := s.store.ListJobItems(jobID, offset, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	if items == nil {
		items = []RelayItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"job":   job,
		"items": items,
	})
}

func (s *Server) handleGetJobSummary(w http.ResponseWriter, r *http.Request, id reqIdentity) {
	jobID := r.PathValue("id")
	if _, ok := s.authorizeJob(w, jobID, id); !ok {
		return
	}
	summary, err := s.store.GetJobSummary(jobID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) handleAppendItems(w http.ResponseWriter, r *http.Request, id reqIdentity) {
	jobID := r.PathValue("id")
	if _, ok := s.authorizeJob(w, jobID, id); !ok {
		return
	}
	var req AppendItemsRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "geçersiz JSON gövdesi")
		return
	}
	if err := s.store.AppendManifestItems(jobID, req.Items, req.Complete); err != nil {
		if errors.Is(err, ErrInvalidState) {
			writeError(w, http.StatusConflict, "invalid_state", "iş öğe kabul edecek durumda değil")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	if req.Complete {
		s.engine.Wake()
	}
	job, _ := s.store.GetJob(jobID)
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handlePauseJob(w http.ResponseWriter, r *http.Request, id reqIdentity) {
	jobID := r.PathValue("id")
	if _, ok := s.authorizeJob(w, jobID, id); !ok {
		return
	}
	if err := s.engine.PauseJob(jobID); err != nil {
		if errors.Is(err, ErrInvalidState) {
			writeError(w, http.StatusConflict, "invalid_state", "bu iş duraklatılamaz")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	job, _ := s.store.GetJob(jobID)
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleResumeJob(w http.ResponseWriter, r *http.Request, id reqIdentity) {
	jobID := r.PathValue("id")
	if _, ok := s.authorizeJob(w, jobID, id); !ok {
		return
	}
	if err := s.engine.ResumeJob(jobID); err != nil {
		if errors.Is(err, ErrCredentialsMissing) {
			writeError(w, http.StatusConflict, "credentials_missing", "işin kimlik bilgileri silinmiş veya süresi dolmuş")
			return
		}
		if errors.Is(err, ErrInvalidState) {
			writeError(w, http.StatusConflict, "invalid_state", "bu iş devam ettirilemez")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	job, _ := s.store.GetJob(jobID)
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request, id reqIdentity) {
	jobID := r.PathValue("id")
	if _, ok := s.authorizeJob(w, jobID, id); !ok {
		return
	}
	if err := s.engine.CancelJob(jobID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	job, _ := s.store.GetJob(jobID)
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleRetryJob(w http.ResponseWriter, r *http.Request, id reqIdentity) {
	jobID := r.PathValue("id")
	if _, ok := s.authorizeJob(w, jobID, id); !ok {
		return
	}
	retried, err := s.engine.RetryFailedItems(jobID)
	if err != nil {
		if errors.Is(err, ErrCredentialsMissing) {
			writeError(w, http.StatusConflict, "credentials_missing", "işin kimlik bilgileri silinmiş veya süresi dolmuş")
			return
		}
		if errors.Is(err, ErrInvalidState) {
			writeError(w, http.StatusConflict, "invalid_state", "yeniden denenecek hatalı öğe yok")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	job, _ := s.store.GetJob(jobID)
	writeJSON(w, http.StatusOK, map[string]any{
		"job":     job,
		"retried": retried,
	})
}

func (s *Server) handleUpdatePriority(w http.ResponseWriter, r *http.Request, id reqIdentity) {
	jobID := r.PathValue("id")
	if _, ok := s.authorizeJob(w, jobID, id); !ok {
		return
	}
	var req struct {
		Priority int `json:"priority"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "geçersiz JSON gövdesi")
		return
	}
	if err := s.store.UpdateJobPriority(jobID, req.Priority); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	s.engine.Wake()
	job, _ := s.store.GetJob(jobID)
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleDeleteJob(w http.ResponseWriter, r *http.Request, id reqIdentity) {
	jobID := r.PathValue("id")
	if _, ok := s.authorizeJob(w, jobID, id); !ok {
		return
	}
	if err := s.engine.DeleteJob(jobID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": jobID})
}

func (s *Server) handleListEvents(w http.ResponseWriter, r *http.Request, id reqIdentity) {
	q := r.URL.Query()
	sinceSeq, _ := strconv.ParseInt(q.Get("since_seq"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	includeAll := id.isSupervisor && (q.Get("all") == "1" || strings.EqualFold(q.Get("all"), "true"))

	events, err := s.store.ListEventsSince(sinceSeq, id.clientID, includeAll, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	if events == nil {
		events = []RelayEvent{}
	}
	nextSeq := sinceSeq
	if len(events) > 0 {
		nextSeq = events[len(events)-1].Seq
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"events":   events,
		"next_seq": nextSeq,
	})
}

func (s *Server) handleEventsStream(w http.ResponseWriter, r *http.Request, id reqIdentity) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "sse_unsupported", "SSE akışı desteklenmiyor")
		return
	}
	q := r.URL.Query()
	sinceSeq, _ := strconv.ParseInt(q.Get("since_seq"), 10, 64)
	includeAll := id.isSupervisor && (q.Get("all") == "1" || strings.EqualFold(q.Get("all"), "true"))

	// Subscribe BEFORE replaying missed events so no event falls into the gap.
	liveCh, unsub := s.engine.Events().Subscribe(128)
	defer unsub()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	writeEv := func(ev RelayEvent) bool {
		b, err := json.Marshal(ev)
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.Seq, ev.EventType, string(b)); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	lastSeq := sinceSeq
	missed, err := s.store.ListEventsSince(sinceSeq, id.clientID, includeAll, 500)
	if err == nil {
		for _, ev := range missed {
			if !writeEv(ev) {
				return
			}
			if ev.Seq > lastSeq {
				lastSeq = ev.Seq
			}
		}
	}

	ping := time.NewTicker(ssePingInterval)
	defer ping.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case ev, open := <-liveCh:
			if !open {
				return
			}
			if ev.Seq <= lastSeq {
				continue
			}
			if !includeAll && ev.ClientID != id.clientID {
				continue
			}
			if !writeEv(ev) {
				return
			}
			lastSeq = ev.Seq
		}
	}
}
