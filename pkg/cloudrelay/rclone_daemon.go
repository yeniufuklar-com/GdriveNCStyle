package cloudrelay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/config"
)

const (
	defaultHealthCheckTimeout = 2500 * time.Millisecond
	defaultPollInterval       = 400 * time.Millisecond
	stopJobTimeout            = 3 * time.Second
)

var groupSanitizeRe = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

// RcloneDaemonOptions configures an RcloneDaemonProvider instance.
type RcloneDaemonOptions struct {
	EndpointURL  string
	Username     string
	Password     string
	CACertRaw    string
	PollInterval time.Duration // optional; defaults to 400ms
}

// RcloneDaemonProvider drives a remote `rclone rcd` daemon over pinned HTTPS + Basic Auth.
type RcloneDaemonProvider struct {
	endpointURL  string
	username     string
	password     string
	httpClient   *http.Client
	pollInterval time.Duration

	obscureMu    sync.Mutex
	obscureCache map[string]string // sha256(plaintext) -> obscured
}

// NewRcloneDaemonProvider validates options and constructs a pinned-TLS Rclone RC client.
func NewRcloneDaemonProvider(opts RcloneDaemonOptions) (*RcloneDaemonProvider, error) {
	endpoint := strings.TrimRight(strings.TrimSpace(opts.EndpointURL), "/")
	if endpoint == "" {
		return nil, fmt.Errorf("Rclone RC sunucu adresi (Endpoint URL) tanımlı değil")
	}
	if !strings.HasPrefix(endpoint, "https://") && !strings.HasPrefix(endpoint, "http://") {
		return nil, fmt.Errorf("geçersiz Rclone RC URL (https:// ile başlamalı): %s", endpoint)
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

	poll := opts.PollInterval
	if poll <= 0 {
		poll = defaultPollInterval
	}

	return &RcloneDaemonProvider{
		endpointURL:  endpoint,
		username:     strings.TrimSpace(opts.Username),
		password:     opts.Password,
		httpClient:   &http.Client{Transport: tr},
		pollInterval: poll,
		obscureCache: make(map[string]string),
	}, nil
}

func (p *RcloneDaemonProvider) Name() string {
	return config.CloudRelayProviderRcloneDaemon
}

type rcErrorResponse struct {
	Error  string `json:"error"`
	Status int    `json:"status"`
}

func (p *RcloneDaemonProvider) postRC(ctx context.Context, rcPath string, payload any, out any) error {
	bodyBytes, err := json.Marshal(WithControlGroup(payload))
	if err != nil {
		return fmt.Errorf("RC isteği serileştirilemedi (%s): %w", rcPath, err)
	}

	url := p.endpointURL + "/" + strings.TrimLeft(rcPath, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return fmt.Errorf("RC HTTP isteği oluşturulamadı (%s): %w", rcPath, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if p.username != "" || p.password != "" {
		req.SetBasicAuth(p.username, p.password)
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return fmt.Errorf("RC yanıtı okunamadı (%s): %w", rcPath, err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var rcErr rcErrorResponse
		if json.Unmarshal(respBytes, &rcErr) == nil && strings.TrimSpace(rcErr.Error) != "" {
			return fmt.Errorf("rclone RC hatası (%s, HTTP %d): %s", rcPath, resp.StatusCode, rcErr.Error)
		}
		if resp.StatusCode == http.StatusUnauthorized {
			return fmt.Errorf("rclone RC kimlik doğrulama başarısız (HTTP 401)")
		}
		return fmt.Errorf("rclone RC hatası (%s, HTTP %d)", rcPath, resp.StatusCode)
	}

	if out != nil && len(bytes.TrimSpace(respBytes)) > 0 {
		if err := json.Unmarshal(respBytes, out); err != nil {
			return fmt.Errorf("RC yanıtı çözümlenemedi (%s): %w", rcPath, err)
		}
	}
	return nil
}

// HealthCheck probes /core/version with a short timeout (2.5s or caller deadline if shorter).
func (p *RcloneDaemonProvider) HealthCheck(ctx context.Context) (*HealthStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	hcCtx := ctx
	var cancel context.CancelFunc
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > defaultHealthCheckTimeout {
		hcCtx, cancel = context.WithTimeout(ctx, defaultHealthCheckTimeout)
		defer cancel()
	}

	start := time.Now()
	var verResp struct {
		Version string `json:"version"`
	}
	err := p.postRC(hcCtx, "core/version", map[string]any{}, &verResp)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return &HealthStatus{
			OK:        false,
			Provider:  p.Name(),
			LatencyMs: latency,
			Error:     err.Error(),
		}, err
	}
	return &HealthStatus{
		OK:        true,
		Provider:  p.Name(),
		Version:   verResp.Version,
		LatencyMs: latency,
	}, nil
}

func (p *RcloneDaemonProvider) obscure(ctx context.Context, plain string) (string, error) {
	sum := sha256.Sum256([]byte(plain))
	key := hex.EncodeToString(sum[:])

	p.obscureMu.Lock()
	if cached, ok := p.obscureCache[key]; ok {
		p.obscureMu.Unlock()
		return cached, nil
	}
	p.obscureMu.Unlock()

	var resp struct {
		Obscured string `json:"obscured"`
	}
	if err := p.postRC(ctx, "core/obscure", map[string]any{"clear": plain}, &resp); err != nil {
		return "", fmt.Errorf("rclone parola gizleme (/core/obscure) başarısız: %w", err)
	}
	if resp.Obscured == "" {
		return "", fmt.Errorf("rclone /core/obscure boş yanıt döndü")
	}

	p.obscureMu.Lock()
	p.obscureCache[key] = resp.Obscured
	p.obscureMu.Unlock()
	return resp.Obscured, nil
}

func (p *RcloneDaemonProvider) materializeSpec(ctx context.Context, spec RemoteSpec) (map[string]any, error) {
	out := make(map[string]any, len(spec.Params)+len(spec.PlainSecrets))
	for k, v := range spec.Params {
		out[k] = v
	}
	for k, plain := range spec.PlainSecrets {
		if plain == "" {
			continue
		}
		obscured, err := p.obscure(ctx, plain)
		if err != nil {
			return nil, err
		}
		out[k] = obscured
	}
	return out, nil
}

func sanitizeGroup(s string) string {
	cleaned := groupSanitizeRe.ReplaceAllString(strings.TrimSpace(s), "_")
	cleaned = strings.Trim(cleaned, "_")
	if cleaned == "" {
		return "x"
	}
	if len(cleaned) > 32 {
		return cleaned[:32]
	}
	return cleaned
}

func (p *RcloneDaemonProvider) deleteStatsGroup(group string) {
	if group == "" {
		return
	}
	delCtx, cancel := context.WithTimeout(context.Background(), stopJobTimeout)
	defer cancel()
	_ = p.postRC(delCtx, "core/stats-delete", map[string]any{"group": group}, nil)
}

// CopyFile executes an asynchronous single-file copy via /operations/copyfile, streams live
// progress from /core/stats, and cancels the remote job via /job/stop if ctx is canceled.
func (p *RcloneDaemonProvider) CopyFile(ctx context.Context, req CopyFileRequest, onProgress func(TransferProgress)) (*TransferResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	start := time.Now()

	srcMap, err := p.materializeSpec(ctx, req.Src)
	if err != nil {
		return nil, err
	}
	dstMap, err := p.materializeSpec(ctx, req.Dst)
	if err != nil {
		return nil, err
	}

	group := UniqueStatsGroup(fmt.Sprintf("nc_%s_%s", sanitizeGroup(req.JobID), sanitizeGroup(req.TaskID)))

	payload := map[string]any{
		"srcFs":     srcMap,
		"srcRemote": req.Src.RemotePath,
		"dstFs":     dstMap,
		"dstRemote": req.Dst.RemotePath,
		"_async":    true,
		"_group":    group,
		"_config":   CopyFileConfig(),
	}

	var startResp struct {
		JobID int64 `json:"jobid"`
	}
	if err := p.postRC(ctx, "operations/copyfile", payload, &startResp); err != nil {
		return nil, AbandonStart(p.postRC, group, err)
	}
	if startResp.JobID <= 0 {
		return nil, AbandonStart(p.postRC, group, fmt.Errorf("rclone geçerli bir jobid döndürmedi"))
	}
	jobID := startResp.JobID
	defer p.deleteStatsGroup(group)

	ticker := time.NewTicker(p.pollInterval)
	defer ticker.Stop()

	var lastBytes int64
	statusErrors := 0
	for {
		select {
		case <-ctx.Done():
			return nil, AbandonJob(p.postRC, jobID, group, ctx.Err())
		case <-ticker.C:
			// 1. Live stats (best-effort; stats group may appear slightly after job start)
			if onProgress != nil {
				var statsResp struct {
					Bytes      int64   `json:"bytes"`
					TotalBytes int64   `json:"totalBytes"`
					Speed      float64 `json:"speed"`
				}
				if sErr := p.postRC(ctx, "core/stats", map[string]any{"group": group}, &statsResp); sErr == nil {
					if statsResp.Bytes > lastBytes {
						lastBytes = statsResp.Bytes
					}
					total := req.ExpectedSize
					if statsResp.TotalBytes > total {
						total = statsResp.TotalBytes
					}
					var pct float64
					if total > 0 {
						pct = float64(lastBytes) * 100.0 / float64(total)
						if pct > 100 {
							pct = 100
						}
					}
					onProgress(TransferProgress{
						Bytes:      lastBytes,
						Size:       total,
						SpeedBps:   statsResp.Speed,
						Percentage: pct,
					})
				}
			}

			// 2. Job status
			var statusResp struct {
				Finished bool   `json:"finished"`
				Success  bool   `json:"success"`
				Error    string `json:"error"`
			}
			if stErr := p.postRC(ctx, "job/status", map[string]any{"jobid": jobID}, &statusResp); stErr != nil {
				if ctx.Err() != nil {
					return nil, AbandonJob(p.postRC, jobID, group, ctx.Err())
				}
				if IsJobNotFound(stErr) {
					return nil, fmt.Errorf("%w: %v", ErrTransferNotProven, stErr)
				}
				if statusErrors++; statusErrors < StatusErrorLimit {
					continue
				}
				return nil, AbandonJob(p.postRC, jobID, group, stErr)
			}
			statusErrors = 0

			if statusResp.Finished {
				if !statusResp.Success || strings.TrimSpace(statusResp.Error) != "" {
					errMsg := strings.TrimSpace(statusResp.Error)
					if errMsg == "" {
						errMsg = "bilinmeyen aktarım hatası"
					}
					return nil, fmt.Errorf("rclone aktarım hatası (job %d): %s", jobID, errMsg)
				}
				pErr := ConfirmTransfer(ctx, group, p.postRC)
				if errors.Is(pErr, ErrTransferNotProven) && TargetMatches(ctx, p.postRC, srcMap, req.Src.RemotePath, dstMap, req.Dst.RemotePath) {
					pErr = nil
				}
				if pErr != nil {
					return nil, pErr
				}
				transferred := lastBytes
				if req.ExpectedSize > transferred {
					transferred = req.ExpectedSize
				}
				return &TransferResult{
					BytesTransferred: transferred,
					Duration:         time.Since(start),
					RemoteJobID:      jobID,
				}, nil
			}
		}
	}
}
