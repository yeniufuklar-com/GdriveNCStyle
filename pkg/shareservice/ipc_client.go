package shareservice

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/ncommander"
)

// IPCClient communicates with a running gdrivetools-service daemon over authenticated local IPC.
type IPCClient struct {
	dataDir    string
	token      string
	httpClient *http.Client
	sseClient  *http.Client
	// A Tailscale sign-in may take 25s, more than the shared limit.
	loginClient *http.Client
}

// NewIPCClientFromDataDir creates an IPCClient configured for dataDir (or appdir.Dir() if empty).
func NewIPCClientFromDataDir(dataDir string) (*IPCClient, error) {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		dir = appdir.Dir()
	}
	tok, err := ReadIPCToken(dir)
	if err != nil {
		return nil, err
	}
	dialFn := func(ctx context.Context, _, _ string) (net.Conn, error) {
		conn, _, derr := dialIPC(ctx, dir)
		return conn, derr
	}
	limited := func(limit time.Duration) *http.Client {
		return &http.Client{
			Timeout: limit,
			Transport: &http.Transport{
				DialContext:           dialFn,
				DisableKeepAlives:     false,
				MaxIdleConnsPerHost:   4,
				IdleConnTimeout:       30 * time.Second,
				ResponseHeaderTimeout: limit,
			},
		}
	}
	return &IPCClient{
		dataDir:     dir,
		token:       tok,
		httpClient:  limited(20 * time.Second),
		loginClient: limited(40 * time.Second),
		sseClient: &http.Client{
			Transport: &http.Transport{
				DialContext: dialFn,
			},
		},
	}, nil
}

// ipcStatusError is an HTTP error answer of the service.
type ipcStatusError struct {
	status    int
	code, msg string
}

func (e *ipcStatusError) Error() string { return e.msg }

func (c *IPCClient) doJSON(ctx context.Context, method, path string, reqBody interface{}, out interface{}) error {
	return c.doJSONWith(c.httpClient, ctx, method, path, reqBody, out)
}

func (c *IPCClient) doJSONWith(hc *http.Client, ctx context.Context, method, path string, reqBody interface{}, out interface{}) error {
	if ctx == nil {
		ctx = context.Background()
	}
	base, err := ipcBaseURL(c.dataDir)
	if err != nil {
		return err
	}

	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, base+path, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		var ierr IPCError
		if json.Unmarshal(respBytes, &ierr) == nil && ierr.Error != "" {
			return &ipcStatusError{status: resp.StatusCode, code: ierr.Code, msg: ierr.Error}
		}
		return &ipcStatusError{status: resp.StatusCode, msg: fmt.Sprintf("IPC HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))}
	}
	if out != nil && len(respBytes) > 0 {
		return json.Unmarshal(respBytes, out)
	}
	return nil
}

func (c *IPCClient) Health(ctx context.Context) (*HealthResponse, error) {
	var out HealthResponse
	if err := c.doJSON(ctx, http.MethodGet, "/v1/health", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *IPCClient) Status(ctx context.Context) (*StatusInfo, error) {
	var out StatusInfo
	if err := c.doJSON(ctx, http.MethodGet, "/v1/status", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *IPCClient) GetShares(ctx context.Context) ([]ncommander.NCShareInfo, error) {
	var out []ncommander.NCShareInfo
	if err := c.doJSON(ctx, http.MethodGet, "/v1/shares", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *IPCClient) CreateShare(ctx context.Context, req ncommander.NCShareCreateRequest) (*ncommander.NCShareInfo, error) {
	var out ncommander.NCShareInfo
	if err := c.doJSON(ctx, http.MethodPost, "/v1/shares", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *IPCClient) UpdateShare(ctx context.Context, shareID string, req ncommander.NCShareUpdateRequest) (*ncommander.NCShareInfo, error) {
	var out ncommander.NCShareInfo
	if err := c.doJSON(ctx, http.MethodPatch, "/v1/shares/"+url.PathEscape(shareID), req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *IPCClient) StopShare(ctx context.Context, shareID string) error {
	return c.doJSON(ctx, http.MethodDelete, "/v1/shares/"+url.PathEscape(shareID), nil, nil)
}

func (c *IPCClient) StopAllShares(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/shares/stop-all", nil, nil)
}

func (c *IPCClient) GetShareStatus(ctx context.Context, pathOrShareID string) (*ncommander.NCShareDetailedStatus, error) {
	var out ncommander.NCShareDetailedStatus
	if err := c.doJSON(ctx, http.MethodGet, "/v1/shares/"+url.PathEscape(pathOrShareID), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *IPCClient) KickSession(ctx context.Context, shareID, sessionID string) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/shares/"+url.PathEscape(shareID)+"/kick", map[string]string{
		"session_id": sessionID,
	}, nil)
}

func (c *IPCClient) GetWebLinkDashboard(ctx context.Context) (ncommander.NCWebLinkDashboard, error) {
	var out ncommander.NCWebLinkDashboard
	err := c.doJSON(ctx, http.MethodGet, "/v1/weblinks/dashboard", nil, &out)
	return out, err
}

func (c *IPCClient) ExtendWebLink(ctx context.Context, shareID string, req ncommander.NCWebLinkExtendRequest) (*ncommander.NCShareInfo, error) {
	var out ncommander.NCShareInfo
	if err := c.doJSON(ctx, http.MethodPost, "/v1/weblinks/"+url.PathEscape(shareID)+"/extend", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *IPCClient) ReactivateWebLink(ctx context.Context, shareID string) (*ncommander.NCShareInfo, error) {
	var out ncommander.NCShareInfo
	if err := c.doJSON(ctx, http.MethodPost, "/v1/weblinks/"+url.PathEscape(shareID)+"/reactivate", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *IPCClient) DeleteWebLinkArchiveEntry(ctx context.Context, shareID string) error {
	return c.doJSON(ctx, http.MethodDelete, "/v1/weblinks/archive/"+url.PathEscape(shareID), nil, nil)
}

func (c *IPCClient) ClearWebLinkArchive(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodDelete, "/v1/weblinks/archive", nil, nil)
}

func (c *IPCClient) GetActivity(ctx context.Context, shareID string, limit int) ([]ncommander.NCShareActivityEvent, error) {
	q := url.Values{}
	if shareID != "" {
		q.Set("share_id", shareID)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out []ncommander.NCShareActivityEvent
	if err := c.doJSON(ctx, http.MethodGet, "/v1/activity?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *IPCClient) ReloadConfig(ctx context.Context) (*StatusInfo, error) {
	var out StatusInfo
	if err := c.doJSON(ctx, http.MethodPost, "/v1/config/reload", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *IPCClient) QueryLogs(ctx context.Context, filter LogQueryFilter) (*LogQueryResult, error) {
	q := url.Values{}
	if filter.Level != "" {
		q.Set("level", filter.Level)
	}
	if filter.Category != "" {
		q.Set("category", filter.Category)
	}
	if filter.ShareID != "" {
		q.Set("share_id", filter.ShareID)
	}
	if filter.RemoteIP != "" {
		q.Set("ip", filter.RemoteIP)
	}
	if filter.Query != "" {
		q.Set("q", filter.Query)
	}
	if filter.Limit > 0 {
		q.Set("limit", strconv.Itoa(filter.Limit))
	}
	var out LogQueryResult
	if err := c.doJSON(ctx, http.MethodGet, "/v1/logs?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *IPCClient) TestMail(ctx context.Context, cfg config.ShareServiceConfig) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/mail/test", cfg, nil)
}

func (c *IPCClient) SendReportNow(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/v1/mail/send-now", nil, nil)
}

func (c *IPCClient) CloudRelayStatus(ctx context.Context) (*RelaySyncStatus, error) {
	var out RelaySyncStatus
	if err := c.doJSON(ctx, http.MethodGet, "/v1/cloudrelay/status", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *IPCClient) CloudRelayJobs(ctx context.Context) ([]ncommander.RemoteRelayJobRecord, error) {
	var out struct {
		Jobs []ncommander.RemoteRelayJobRecord `json:"jobs"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/v1/cloudrelay/jobs", nil, &out); err != nil {
		return nil, err
	}
	return out.Jobs, nil
}

func (c *IPCClient) CloudRelaySyncNow(ctx context.Context) (*RelaySyncStatus, error) {
	var out RelaySyncStatus
	if err := c.doJSON(ctx, http.MethodPost, "/v1/cloudrelay/sync-now", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SubscribeEvents streams live SSE events until ctx is canceled.
func (c *IPCClient) SubscribeEvents(ctx context.Context, handler func(SSEEvent)) {
	if ctx == nil || handler == nil {
		return
	}
	for ctx.Err() == nil {
		base, err := ipcBaseURL(c.dataDir)
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
				continue
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/events", nil)
		if err != nil {
			return
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("Accept", "text/event-stream")

		resp, err := c.sseClient.Do(req)
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
				continue
			}
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
				continue
			}
		}

		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 16*1024), 1024*1024)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "data: ") {
				raw := strings.TrimPrefix(line, "data: ")
				var ev SSEEvent
				if json.Unmarshal([]byte(raw), &ev) == nil && ev.Type != "" {
					handler(ev)
				}
			}
		}
		_ = resp.Body.Close()

		select {
		case <-ctx.Done():
			return
		case <-time.After(1 * time.Second):
		}
	}
}
