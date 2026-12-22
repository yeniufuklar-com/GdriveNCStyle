package cloudrelay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/config"
)

// ErrSupervisorTokenInvalid is returned by gdrivetools-relay when the stored
// supervisor session token is expired, malformed, or invalidated by a password rotation.
var ErrSupervisorTokenInvalid = errors.New("supervisor_token_invalid")

// RelayServerOptions configures RelayServerClient / RelayServerProvider.
type RelayServerOptions struct {
	EndpointURL     string
	Username        string
	Password        string
	APIToken        string
	CACertRaw       string
	ClientID        string
	ClientName      string
	SupervisorToken string
}

// RelaySubmitItem mirrors relayserver.SubmitRootItem without creating an import cycle.
type RelaySubmitItem struct {
	Path       string `json:"path"`
	Name       string `json:"name,omitempty"`
	IsDir      bool   `json:"is_dir,omitempty"`
	RelTarget  string `json:"rel_target,omitempty"`
	TargetName string `json:"target_name,omitempty"`
	Size       int64  `json:"size,omitempty"`
}

// RelayCredentialEnvelope mirrors relayserver.CredentialEnvelope.
type RelayCredentialEnvelope struct {
	Src             RemoteSpec `json:"src"`
	Dst             RemoteSpec `json:"dst"`
	DriveAccountKey string     `json:"drive_account_key,omitempty"`
	HostKey         string     `json:"host_key,omitempty"`
}

// RelayCreateJobRequest mirrors POST /api/v1/jobs.
type RelayCreateJobRequest struct {
	IdempotencyKey   string                  `json:"idempotency_key,omitempty"`
	OpType           string                  `json:"op_type"`
	ConflictPolicy   string                  `json:"conflict_policy,omitempty"`
	Priority         int                     `json:"priority,omitempty"`
	ScanMode         string                  `json:"scan_mode,omitempty"`
	Roots            []RelaySubmitItem       `json:"roots,omitempty"`
	ManifestItems    []RelaySubmitItem       `json:"manifest_items,omitempty"`
	ManifestComplete bool                    `json:"manifest_complete,omitempty"`
	TargetDir        string                  `json:"target_dir,omitempty"`
	SourceLabel      string                  `json:"source_label,omitempty"`
	TargetLabel      string                  `json:"target_label,omitempty"`
	Credentials      RelayCredentialEnvelope `json:"credentials"`
}

// RelayJobInfo mirrors relayserver.RelayJob.
type RelayJobInfo struct {
	ID                 string                `json:"id"`
	IdempotencyKey     string                `json:"idempotency_key,omitempty"`
	ClientID           string                `json:"client_id"`
	ClientName         string                `json:"client_name,omitempty"`
	OpType             string                `json:"op_type"`
	ConflictPolicy     string                `json:"conflict_policy"`
	Priority           int                   `json:"priority"`
	Status             string                `json:"status"`
	ScanMode           string                `json:"scan_mode"`
	TargetDir          string                `json:"target_dir,omitempty"`
	SourceLabel        string                `json:"source_label,omitempty"`
	TargetLabel        string                `json:"target_label,omitempty"`
	HostKey            string                `json:"host_key,omitempty"`
	DriveAccountKey    string                `json:"drive_account_key,omitempty"`
	TotalItems         int64                 `json:"total_items"`
	CompletedItems     int64                 `json:"completed_items"`
	SkippedItems       int64                 `json:"skipped_items"`
	FailedItems        int64                 `json:"failed_items"`
	TotalBytes         int64                 `json:"total_bytes"`
	TransferredBytes   int64                 `json:"transferred_bytes"`
	ActiveItems        []RelayActiveItemInfo `json:"active_items,omitempty"`
	LastCompletedPath  string                `json:"last_completed_path,omitempty"`
	LastScannedPath    string                `json:"last_scanned_path,omitempty"`
	PauseReason        string                `json:"pause_reason,omitempty"`
	ResumeAfter        *time.Time            `json:"resume_after,omitempty"`
	LastError          string                `json:"last_error,omitempty"`
	HasCredentials     bool                  `json:"has_credentials"`
	CredentialsExpired bool                  `json:"credentials_expired"`
	CreatedAt          time.Time             `json:"created_at"`
	UpdatedAt          time.Time             `json:"updated_at"`
}

// RelayItemInfo mirrors relayserver.RelayItem.
type RelayItemInfo struct {
	ID               int64     `json:"id"`
	JobID            string    `json:"job_id"`
	SrcRelPath       string    `json:"src_rel_path"`
	DstRelPath       string    `json:"dst_rel_path"`
	Name             string    `json:"name"`
	IsDir            bool      `json:"is_dir"`
	Size             int64     `json:"size"`
	Status           string    `json:"status"`
	BytesTransferred int64     `json:"bytes_transferred"`
	RemoteJobID      int64     `json:"remote_job_id,omitempty"`
	Error            string    `json:"error,omitempty"`
	Attempts         int       `json:"attempts"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// RelayEventInfo mirrors relayserver.RelayEvent.
type RelayEventInfo struct {
	Seq         int64     `json:"seq"`
	JobID       string    `json:"job_id,omitempty"`
	ClientID    string    `json:"client_id,omitempty"`
	EventType   string    `json:"event_type"`
	PayloadJSON string    `json:"payload_json"`
	CreatedAt   time.Time `json:"created_at"`
}

// RelayClientInfo mirrors relayserver.RelayClient.
type RelayClientInfo struct {
	ClientID   string    `json:"client_id"`
	ClientName string    `json:"client_name"`
	LastSeenAt time.Time `json:"last_seen_at"`
	ActiveJobs int64     `json:"active_jobs"`
}

// RelaySupervisorAuthResponse is returned by supervisor login and password change endpoints.
type RelaySupervisorAuthResponse struct {
	OK              bool   `json:"ok"`
	SupervisorToken string `json:"supervisor_token"`
	PasswordVersion int64  `json:"password_version"`
	ExpiresAt       string `json:"expires_at"`
}

// RelaySupervisorStatusResponse is returned by GET /api/v1/supervisor/status.
type RelaySupervisorStatusResponse struct {
	Active                bool  `json:"active"`
	PasswordVersion       int64 `json:"password_version"`
	Remember              bool  `json:"remember"`
	AdminSameAsSupervisor bool  `json:"admin_same_as_supervisor"`
}

// RelayEventsResponse is returned by GET /api/v1/events.
type RelayEventsResponse struct {
	Events  []RelayEventInfo `json:"events"`
	NextSeq int64            `json:"next_seq"`
}

// RelayActiveItemInfo mirrors relayserver.RelayActiveItem.
type RelayActiveItemInfo struct {
	ID               int64  `json:"id"`
	SrcRelPath       string `json:"src_rel_path"`
	DstRelPath       string `json:"dst_rel_path"`
	Name             string `json:"name"`
	Size             int64  `json:"size"`
	BytesTransferred int64  `json:"bytes_transferred"`
}

// RelayJobStatusCounts mirrors relayserver.RelayJobStatusCounts.
type RelayJobStatusCounts struct {
	Running   int64 `json:"running"`
	Pending   int64 `json:"pending"`
	Completed int64 `json:"completed"`
	Skipped   int64 `json:"skipped"`
	Failed    int64 `json:"failed"`
}

// RelayJobSummaryResponse is returned by GET /api/v1/jobs/{id}/summary.
type RelayJobSummaryResponse struct {
	Job             RelayJobInfo         `json:"job"`
	Counts          RelayJobStatusCounts `json:"counts"`
	Active          []RelayItemInfo      `json:"active"`
	RecentCompleted []RelayItemInfo      `json:"recent_completed"`
	Upcoming        []RelayItemInfo      `json:"upcoming"`
	Failed          []RelayItemInfo      `json:"failed"`
}

// RelayJobDetailResponse is returned by GET /api/v1/jobs/{id}.
type RelayJobDetailResponse struct {
	Job   RelayJobInfo    `json:"job"`
	Items []RelayItemInfo `json:"items"`
}

// RelayServerClient communicates with a 24/7 gdrivetools-relay server over pinned HTTPS/TLS.
type RelayServerClient struct {
	mu              sync.RWMutex
	endpointURL     string
	username        string
	password        string
	apiToken        string
	clientID        string
	clientName      string
	supervisorToken string
	httpClient      *http.Client
	sseClient       *http.Client
}

// NewRelayServerClient builds a RelayServerClient with pinned TLS 1.2+ support.
func NewRelayServerClient(opts RelayServerOptions) (*RelayServerClient, error) {
	endpoint := strings.TrimRight(strings.TrimSpace(opts.EndpointURL), "/")
	if endpoint == "" {
		return nil, fmt.Errorf("Bulut Röle Sunucu adresi (Endpoint URL) tanımlı değil")
	}
	if !strings.HasPrefix(endpoint, "https://") && !strings.HasPrefix(endpoint, "http://") {
		return nil, fmt.Errorf("geçersiz Röle Sunucu URL (https:// ile başlamalı): %s", endpoint)
	}
	tlsCfg, err := NewPinnedTLSConfig(opts.CACertRaw)
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{
		TLSClientConfig:     tlsCfg,
		MaxIdleConns:        16,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     60 * time.Second,
	}
	return &RelayServerClient{
		endpointURL:     endpoint,
		username:        strings.TrimSpace(opts.Username),
		password:        opts.Password,
		apiToken:        strings.TrimSpace(opts.APIToken),
		clientID:        strings.TrimSpace(opts.ClientID),
		clientName:      strings.TrimSpace(opts.ClientName),
		supervisorToken: strings.TrimSpace(opts.SupervisorToken),
		httpClient:      &http.Client{Transport: tr, Timeout: 30 * time.Second},
		sseClient:       &http.Client{Transport: tr},
	}, nil
}

// SetSupervisorToken updates the active supervisor token used on outgoing requests.
func (c *RelayServerClient) SetSupervisorToken(tok string) {
	c.mu.Lock()
	c.supervisorToken = strings.TrimSpace(tok)
	c.mu.Unlock()
}

// HasSupervisorToken reports whether a supervisor session token is configured.
func (c *RelayServerClient) HasSupervisorToken() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.supervisorToken != ""
}

// ClientID returns this client's configured device identifier.
func (c *RelayServerClient) ClientID() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.clientID
}

// Name satisfies Provider.
func (c *RelayServerClient) Name() string {
	return config.CloudRelayProviderRelayServer
}

func (c *RelayServerClient) applyHeaders(req *http.Request, hasBody bool) {
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	c.mu.RLock()
	token := c.apiToken
	user := c.username
	pass := c.password
	cid := c.clientID
	cname := c.clientName
	sup := c.supervisorToken
	c.mu.RUnlock()

	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	} else if user != "" || pass != "" {
		req.SetBasicAuth(user, pass)
	}
	if cid != "" {
		req.Header.Set("X-Client-ID", cid)
	}
	if cname != "" {
		req.Header.Set("X-Client-Name", cname)
	}
	if sup != "" {
		req.Header.Set("X-Supervisor-Token", sup)
	}
}

type relayAPIErrorBody struct {
	Error string `json:"error"`
	Msg   string `json:"msg"`
}

func (c *RelayServerClient) doJSON(ctx context.Context, method, path string, reqBody any, out any) (int, error) {
	var bodyReader io.Reader
	hasBody := false
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return 0, err
		}
		bodyReader = bytes.NewReader(b)
		hasBody = true
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpointURL+path, bodyReader)
	if err != nil {
		return 0, err
	}
	c.applyHeaders(req, hasBody)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return resp.StatusCode, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var eb relayAPIErrorBody
		if json.Unmarshal(raw, &eb) == nil {
			if eb.Error == "supervisor_token_invalid" {
				return resp.StatusCode, ErrSupervisorTokenInvalid
			}
			if eb.Msg != "" {
				return resp.StatusCode, fmt.Errorf("röle sunucu hatası (HTTP %d, %s): %s", resp.StatusCode, eb.Error, eb.Msg)
			}
		}
		return resp.StatusCode, fmt.Errorf("röle sunucu hatası (HTTP %d)", resp.StatusCode)
	}
	if out != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, fmt.Errorf("röle sunucu yanıtı çözümlenemedi: %w", err)
		}
	}
	return resp.StatusCode, nil
}

// HealthCheck probes GET /health on gdrivetools-relay.
func (c *RelayServerClient) HealthCheck(ctx context.Context) (*HealthStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	hcCtx, cancel := context.WithTimeout(ctx, defaultHealthCheckTimeout)
	defer cancel()

	start := time.Now()
	req, err := http.NewRequestWithContext(hcCtx, http.MethodGet, c.endpointURL+"/health", nil)
	if err != nil {
		return &HealthStatus{OK: false, Provider: c.Name(), Error: err.Error()}, err
	}
	resp, err := c.httpClient.Do(req)
	lat := time.Since(start).Milliseconds()
	if err != nil {
		return &HealthStatus{OK: false, Provider: c.Name(), LatencyMs: lat, Error: err.Error()}, err
	}
	defer resp.Body.Close()

	var h struct {
		OK            bool   `json:"ok"`
		Version       string `json:"version"`
		RcloneOK      bool   `json:"rclone_ok"`
		RcloneVersion string `json:"rclone_version"`
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("röle sağlık kontrolü HTTP %d", resp.StatusCode)
		return &HealthStatus{OK: false, Provider: c.Name(), LatencyMs: lat, Error: err.Error()}, err
	}
	if err := json.NewDecoder(resp.Body).Decode(&h); err != nil {
		return &HealthStatus{OK: false, Provider: c.Name(), LatencyMs: lat, Error: err.Error()}, err
	}
	ver := "relay " + h.Version
	if h.RcloneOK && h.RcloneVersion != "" {
		ver = fmt.Sprintf("relay %s / rclone %s", h.Version, h.RcloneVersion)
	}
	if !h.OK {
		err := fmt.Errorf("röle sunucu hazır değil")
		return &HealthStatus{OK: false, Provider: c.Name(), Version: ver, LatencyMs: lat, Error: err.Error()}, err
	}
	return &HealthStatus{OK: true, Provider: c.Name(), Version: ver, LatencyMs: lat}, nil
}

// CopyFile is not used directly in async submit-and-disconnect relay_server mode;
// callers submit jobs via CreateJob / AppendJobItems instead.
func (c *RelayServerClient) CopyFile(ctx context.Context, req CopyFileRequest, onProgress func(TransferProgress)) (*TransferResult, error) {
	return nil, fmt.Errorf("relay_server modunda doğrudan CopyFile yerine CreateJob kullanılmalıdır")
}

// CreateJob submits a new server_scan or manifest job.
func (c *RelayServerClient) CreateJob(ctx context.Context, req RelayCreateJobRequest) (*RelayJobInfo, error) {
	var out RelayJobInfo
	if _, err := c.doJSON(ctx, http.MethodPost, "/api/v1/jobs", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// AppendJobItems uploads a manifest batch (e.g. 1000 items) and optionally marks the job ready.
func (c *RelayServerClient) AppendJobItems(ctx context.Context, jobID string, items []RelaySubmitItem, complete bool) (*RelayJobInfo, error) {
	var out RelayJobInfo
	body := map[string]any{
		"items":    items,
		"complete": complete,
	}
	if _, err := c.doJSON(ctx, http.MethodPost, "/api/v1/jobs/"+url.PathEscape(jobID)+"/items", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListJobs retrieves visible jobs (own device by default, or all devices when supervisor sets includeAll=true).
func (c *RelayServerClient) ListJobs(ctx context.Context, includeAll bool, filterClientID string, status string) ([]RelayJobInfo, error) {
	q := url.Values{}
	if includeAll {
		q.Set("all", "1")
	}
	if strings.TrimSpace(filterClientID) != "" {
		q.Set("client_id", strings.TrimSpace(filterClientID))
	}
	if strings.TrimSpace(status) != "" {
		q.Set("status", strings.TrimSpace(status))
	}
	path := "/api/v1/jobs"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var out struct {
		Jobs []RelayJobInfo `json:"jobs"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	if out.Jobs == nil {
		out.Jobs = []RelayJobInfo{}
	}
	return out.Jobs, nil
}

// GetJob retrieves a job and a page of its items.
func (c *RelayServerClient) GetJob(ctx context.Context, jobID string, offset, limit int) (*RelayJobDetailResponse, error) {
	q := url.Values{}
	if offset > 0 {
		q.Set("offset", strconv.Itoa(offset))
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/api/v1/jobs/" + url.PathEscape(jobID)
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var out RelayJobDetailResponse
	if _, err := c.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetJobSummary retrieves a compact categorized snapshot of a job for the expandable UI drawer.
func (c *RelayServerClient) GetJobSummary(ctx context.Context, jobID string) (*RelayJobSummaryResponse, error) {
	var out RelayJobSummaryResponse
	if _, err := c.doJSON(ctx, http.MethodGet, "/api/v1/jobs/"+url.PathEscape(jobID)+"/summary", nil, &out); err != nil {
		return nil, err
	}
	if out.Active == nil {
		out.Active = []RelayItemInfo{}
	}
	if out.RecentCompleted == nil {
		out.RecentCompleted = []RelayItemInfo{}
	}
	if out.Upcoming == nil {
		out.Upcoming = []RelayItemInfo{}
	}
	if out.Failed == nil {
		out.Failed = []RelayItemInfo{}
	}
	return &out, nil
}

// ListClients returns registered devices (requires supervisor token).
func (c *RelayServerClient) ListClients(ctx context.Context) ([]RelayClientInfo, error) {
	var out struct {
		Clients []RelayClientInfo `json:"clients"`
	}
	if _, err := c.doJSON(ctx, http.MethodGet, "/api/v1/clients", nil, &out); err != nil {
		return nil, err
	}
	if out.Clients == nil {
		out.Clients = []RelayClientInfo{}
	}
	return out.Clients, nil
}

// PauseJob pauses a job on the relay server.
func (c *RelayServerClient) PauseJob(ctx context.Context, jobID string) (*RelayJobInfo, error) {
	var out RelayJobInfo
	_, err := c.doJSON(ctx, http.MethodPost, "/api/v1/jobs/"+url.PathEscape(jobID)+"/pause", nil, &out)
	return &out, err
}

// ResumeJob resumes a paused or quota-paused job on the relay server.
func (c *RelayServerClient) ResumeJob(ctx context.Context, jobID string) (*RelayJobInfo, error) {
	var out RelayJobInfo
	_, err := c.doJSON(ctx, http.MethodPost, "/api/v1/jobs/"+url.PathEscape(jobID)+"/resume", nil, &out)
	return &out, err
}

// CancelJob cancels a job (and shreds its remote credentials).
func (c *RelayServerClient) CancelJob(ctx context.Context, jobID string) (*RelayJobInfo, error) {
	var out RelayJobInfo
	_, err := c.doJSON(ctx, http.MethodPost, "/api/v1/jobs/"+url.PathEscape(jobID)+"/cancel", nil, &out)
	return &out, err
}

// RetryJob retries failed items in a job.
func (c *RelayServerClient) RetryJob(ctx context.Context, jobID string) (*RelayJobInfo, int64, error) {
	var out struct {
		Job     RelayJobInfo `json:"job"`
		Retried int64        `json:"retried"`
	}
	_, err := c.doJSON(ctx, http.MethodPost, "/api/v1/jobs/"+url.PathEscape(jobID)+"/retry", nil, &out)
	return &out.Job, out.Retried, err
}

// UpdatePriority updates a job's scheduling priority.
func (c *RelayServerClient) UpdatePriority(ctx context.Context, jobID string, priority int) (*RelayJobInfo, error) {
	var out RelayJobInfo
	_, err := c.doJSON(ctx, http.MethodPatch, "/api/v1/jobs/"+url.PathEscape(jobID)+"/priority", map[string]int{"priority": priority}, &out)
	return &out, err
}

// DeleteJob deletes a job from the relay server.
func (c *RelayServerClient) DeleteJob(ctx context.Context, jobID string) error {
	_, err := c.doJSON(ctx, http.MethodDelete, "/api/v1/jobs/"+url.PathEscape(jobID), nil, nil)
	return err
}

// SupervisorAuth exchanges the supervisor password for a signed session token.
func (c *RelayServerClient) SupervisorAuth(ctx context.Context, password string) (*RelaySupervisorAuthResponse, error) {
	var out RelaySupervisorAuthResponse
	_, err := c.doJSON(ctx, http.MethodPost, "/api/v1/supervisor/auth", map[string]string{"password": password}, &out)
	if err != nil {
		return nil, err
	}
	c.SetSupervisorToken(out.SupervisorToken)
	return &out, nil
}

// SupervisorStatus checks whether the current supervisor token is valid.
func (c *RelayServerClient) SupervisorStatus(ctx context.Context) (*RelaySupervisorStatusResponse, error) {
	var out RelaySupervisorStatusResponse
	_, err := c.doJSON(ctx, http.MethodGet, "/api/v1/supervisor/status", nil, &out)
	return &out, err
}

// SupervisorChangePassword rotates the supervisor password (Admin password required).
// When keepSession is true the response carries a fresh supervisor token for this device;
// otherwise every supervisor session (including this device) is invalidated.
func (c *RelayServerClient) SupervisorChangePassword(ctx context.Context, adminPassword, newPassword string, keepSession bool) (*RelaySupervisorAuthResponse, error) {
	var out RelaySupervisorAuthResponse
	_, err := c.doJSON(ctx, http.MethodPost, "/api/v1/supervisor/password", map[string]any{
		"admin_password": adminPassword,
		"new_password":   newPassword,
		"keep_session":   keepSession,
	}, &out)
	if err != nil {
		return nil, err
	}
	if keepSession && out.SupervisorToken != "" {
		c.SetSupervisorToken(out.SupervisorToken)
	} else {
		c.SetSupervisorToken("")
	}
	return &out, nil
}

// SupervisorRevokeAll invalidates every supervisor session (Admin password required).
func (c *RelayServerClient) SupervisorRevokeAll(ctx context.Context, adminPassword string) error {
	_, err := c.doJSON(ctx, http.MethodPost, "/api/v1/supervisor/revoke-all", map[string]string{"admin_password": adminPassword}, nil)
	if err == nil {
		c.SetSupervisorToken("")
	}
	return err
}

// AdminChangePassword rotates the Admin password (current Admin password required).
func (c *RelayServerClient) AdminChangePassword(ctx context.Context, currentAdminPassword, newAdminPassword string) error {
	_, err := c.doJSON(ctx, http.MethodPost, "/api/v1/admin/password", map[string]string{
		"current_admin_password": currentAdminPassword,
		"new_admin_password":     newAdminPassword,
	}, nil)
	return err
}

// VerifyAdminPassword checks the Admin password against the relay server. It
// does not change any credential and is used by the desktop UI to unlock the
// Admin operations for the current settings panel session.
func (c *RelayServerClient) VerifyAdminPassword(ctx context.Context, adminPassword string) error {
	_, err := c.doJSON(ctx, http.MethodPost, "/api/v1/admin/verify", map[string]string{
		"admin_password": adminPassword,
	}, nil)
	return err
}

// ListEventsSince performs cursor-based delta synchronization.
func (c *RelayServerClient) ListEventsSince(ctx context.Context, sinceSeq int64, includeAll bool, limit int) (*RelayEventsResponse, error) {
	q := url.Values{}
	q.Set("since_seq", strconv.FormatInt(sinceSeq, 10))
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if includeAll {
		q.Set("all", "1")
	}
	var out RelayEventsResponse
	_, err := c.doJSON(ctx, http.MethodGet, "/api/v1/events?"+q.Encode(), nil, &out)
	if err != nil {
		return nil, err
	}
	if out.Events == nil {
		out.Events = []RelayEventInfo{}
	}
	return &out, nil
}

// StreamEvents connects to GET /api/v1/events/stream and invokes onEvent for each received event
// until ctx is cancelled or the stream ends. Returns ErrSupervisorTokenInvalid if the server
// rejects the supervisor token.
func (c *RelayServerClient) StreamEvents(ctx context.Context, sinceSeq int64, includeAll bool, onEvent func(RelayEventInfo)) error {
	q := url.Values{}
	q.Set("since_seq", strconv.FormatInt(sinceSeq, 10))
	if includeAll {
		q.Set("all", "1")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpointURL+"/api/v1/events/stream?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	c.applyHeaders(req, false)
	req.Header.Set("Accept", "text/event-stream")

	resp, err := c.sseClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if strings.Contains(string(raw), "supervisor_token_invalid") {
			return ErrSupervisorTokenInvalid
		}
		return fmt.Errorf("SSE kimlik doğrulama hatası (HTTP 401)")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("SSE bağlantı hatası (HTTP %d)", resp.StatusCode)
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var dataBuf strings.Builder
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "data:") {
			if dataBuf.Len() > 0 {
				dataBuf.WriteByte('\n')
			}
			dataBuf.WriteString(strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			continue
		}
		if line == "" && dataBuf.Len() > 0 {
			var ev RelayEventInfo
			if jErr := json.Unmarshal([]byte(dataBuf.String()), &ev); jErr == nil && onEvent != nil {
				onEvent(ev)
			}
			dataBuf.Reset()
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return ctx.Err()
}
