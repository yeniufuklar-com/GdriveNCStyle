package relayserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/cloudrelay"
)

const (
	rcloneHealthTimeout  = 2500 * time.Millisecond
	rcloneStopJobTimeout = 3 * time.Second
)

var rcGroupSanitizeRe = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

// TransferBackend abstracts the underlying loopback Rclone RC daemon so the engine
// can be thoroughly tested with an in-memory mock backend.
type TransferBackend interface {
	HealthCheck(ctx context.Context) (*cloudrelay.HealthStatus, error)
	ListRecursive(ctx context.Context, spec cloudrelay.RemoteSpec, rootPath string, onItem func(RemoteEntry) error) error
	Stat(ctx context.Context, spec cloudrelay.RemoteSpec, relPath string) (*RemoteEntry, bool, error)
	CopyFile(ctx context.Context, jobID string, itemID int64, src, dst cloudrelay.RemoteSpec, srcRel, dstRel string, expectedSize int64, onProgress func(cloudrelay.TransferProgress)) (int64, error)
	DeleteFile(ctx context.Context, spec cloudrelay.RemoteSpec, relPath string) error
	MakeDir(ctx context.Context, spec cloudrelay.RemoteSpec, relPath string) error
	RemoveEmptyDir(ctx context.Context, spec cloudrelay.RemoteSpec, relPath string) error
}

// RcloneBackend communicates with a loopback `rclone rcd` daemon over HTTP (or optional HTTPS).
type RcloneBackend struct {
	endpointURL  string
	username     string
	password     string
	httpClient   *http.Client
	pollInterval time.Duration

	obscureMu    sync.Mutex
	obscureCache map[string]string
}

// NewRcloneBackend constructs an RcloneBackend targeting the local loopback rclone rcd.
func NewRcloneBackend(endpointURL, username, password string, pollInterval time.Duration) *RcloneBackend {
	if pollInterval <= 0 {
		pollInterval = DefaultPollInterval
	}
	return &RcloneBackend{
		endpointURL:  strings.TrimRight(strings.TrimSpace(endpointURL), "/"),
		username:     strings.TrimSpace(username),
		password:     password,
		httpClient:   &http.Client{},
		pollInterval: pollInterval,
		obscureCache: make(map[string]string),
	}
}

type rcErrResp struct {
	Error  string `json:"error"`
	Status int    `json:"status"`
}

func (r *RcloneBackend) postRC(ctx context.Context, rcPath string, payload any, out any) error {
	bodyBytes, err := json.Marshal(cloudrelay.WithControlGroup(payload))
	if err != nil {
		return fmt.Errorf("RC isteği serileştirilemedi (%s): %w", rcPath, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.endpointURL+"/"+strings.TrimLeft(rcPath, "/"), bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if r.username != "" || r.password != "" {
		req.SetBasicAuth(r.username, r.password)
	}

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var rcErr rcErrResp
		if json.Unmarshal(respBytes, &rcErr) == nil && strings.TrimSpace(rcErr.Error) != "" {
			return fmt.Errorf("rclone RC hatası (%s, HTTP %d): %s", rcPath, resp.StatusCode, rcErr.Error)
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

func (r *RcloneBackend) obscure(ctx context.Context, plain string) (string, error) {
	sum := sha256.Sum256([]byte(plain))
	key := hex.EncodeToString(sum[:])

	r.obscureMu.Lock()
	if cached, ok := r.obscureCache[key]; ok {
		r.obscureMu.Unlock()
		return cached, nil
	}
	r.obscureMu.Unlock()

	var resp struct {
		Obscured string `json:"obscured"`
	}
	if err := r.postRC(ctx, "core/obscure", map[string]any{"clear": plain}, &resp); err != nil {
		return "", fmt.Errorf("rclone /core/obscure başarısız: %w", err)
	}
	if resp.Obscured == "" {
		return "", fmt.Errorf("rclone /core/obscure boş yanıt döndü")
	}

	r.obscureMu.Lock()
	r.obscureCache[key] = resp.Obscured
	r.obscureMu.Unlock()
	return resp.Obscured, nil
}

func (r *RcloneBackend) materializeSpec(ctx context.Context, spec cloudrelay.RemoteSpec) (map[string]any, error) {
	out := make(map[string]any, len(spec.Params)+len(spec.PlainSecrets))
	for k, v := range spec.Params {
		out[k] = v
	}
	for k, plain := range spec.PlainSecrets {
		if plain == "" {
			continue
		}
		obscured, err := r.obscure(ctx, plain)
		if err != nil {
			return nil, err
		}
		out[k] = obscured
	}
	return out, nil
}

// HealthCheck probes /core/version on loopback rclone rcd.
func (r *RcloneBackend) HealthCheck(ctx context.Context) (*cloudrelay.HealthStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	hcCtx, cancel := context.WithTimeout(ctx, rcloneHealthTimeout)
	defer cancel()

	start := time.Now()
	var verResp struct {
		Version string `json:"version"`
	}
	err := r.postRC(hcCtx, "core/version", map[string]any{}, &verResp)
	lat := time.Since(start).Milliseconds()
	if err != nil {
		return &cloudrelay.HealthStatus{
			OK:        false,
			Provider:  "relay_server",
			LatencyMs: lat,
			Error:     err.Error(),
		}, err
	}
	return &cloudrelay.HealthStatus{
		OK:        true,
		Provider:  "relay_server",
		Version:   verResp.Version,
		LatencyMs: lat,
	}, nil
}

type rcListItem struct {
	Path    string            `json:"Path"`
	Name    string            `json:"Name"`
	Size    int64             `json:"Size"`
	ModTime string            `json:"ModTime"`
	IsDir   bool              `json:"IsDir"`
	Hashes  map[string]string `json:"Hashes"`
}

func parseRCEntry(rootPath string, item rcListItem) RemoteEntry {
	rel := strings.Trim(strings.ReplaceAll(item.Path, "\\", "/"), "/")
	if root := strings.Trim(strings.ReplaceAll(rootPath, "\\", "/"), "/"); root != "" {
		// Rclone operations/list returns item.Path already prefixed with the requested
		// remote directory (e.g. "Windows/NETSISERP/9_0_72_0/NetTLB/file.tlb").
		// Only prepend root when item.Path is relative to root.
		if rel != root && !strings.HasPrefix(rel, root+"/") {
			rel = joinRel(root, rel)
		}
	}
	var mod time.Time
	if item.ModTime != "" {
		if t, err := time.Parse(time.RFC3339Nano, item.ModTime); err == nil {
			mod = t
		} else if t, err := time.Parse(time.RFC3339, item.ModTime); err == nil {
			mod = t
		}
	}
	md5Hex := ""
	if item.Hashes != nil {
		if v, ok := item.Hashes["MD5"]; ok {
			md5Hex = strings.ToLower(strings.TrimSpace(v))
		} else if v, ok := item.Hashes["md5"]; ok {
			md5Hex = strings.ToLower(strings.TrimSpace(v))
		}
	}
	return RemoteEntry{
		Path:    rel,
		Name:    item.Name,
		IsDir:   item.IsDir,
		Size:    item.Size,
		ModTime: mod,
		MD5:     md5Hex,
	}
}

// ListRecursive recursively enumerates rootPath via operations/list and feeds entries to onItem.
func (r *RcloneBackend) ListRecursive(ctx context.Context, spec cloudrelay.RemoteSpec, rootPath string, onItem func(RemoteEntry) error) error {
	fsMap, err := r.materializeSpec(ctx, spec)
	if err != nil {
		return err
	}
	remote := strings.Trim(strings.ReplaceAll(rootPath, "\\", "/"), "/")
	var resp struct {
		List []rcListItem `json:"list"`
	}
	err = r.postRC(ctx, "operations/list", map[string]any{
		"fs":     fsMap,
		"remote": remote,
		"opt": map[string]any{
			"recurse":    true,
			"showHash":   true,
			"hashTypes":  []string{"MD5"},
			"noMimeType": true,
		},
	}, &resp)
	if err != nil {
		return err
	}
	for _, raw := range resp.List {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := onItem(parseRCEntry(remote, raw)); err != nil {
			return err
		}
	}
	return nil
}

// Stat queries a single file or directory via operations/stat.
func (r *RcloneBackend) Stat(ctx context.Context, spec cloudrelay.RemoteSpec, relPath string) (*RemoteEntry, bool, error) {
	fsMap, err := r.materializeSpec(ctx, spec)
	if err != nil {
		return nil, false, err
	}
	remote := strings.Trim(strings.ReplaceAll(relPath, "\\", "/"), "/")
	var resp struct {
		Item *rcListItem `json:"item"`
	}
	err = r.postRC(ctx, "operations/stat", map[string]any{
		"fs":     fsMap,
		"remote": remote,
		"opt": map[string]any{
			"showHash":  true,
			"hashTypes": []string{"MD5"},
		},
	}, &resp)
	if err != nil {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "not found") || strings.Contains(lower, "object not found") || strings.Contains(lower, "http 404") {
			return nil, false, nil
		}
		return nil, false, err
	}
	if resp.Item == nil {
		return nil, false, nil
	}
	entry := parseRCEntry("", *resp.Item)
	entry.Path = remote
	return &entry, true, nil
}

func (r *RcloneBackend) deleteStatsGroup(group string) {
	if group == "" {
		return
	}
	delCtx, cancel := context.WithTimeout(context.Background(), rcloneStopJobTimeout)
	defer cancel()
	_ = r.postRC(delCtx, "core/stats-delete", map[string]any{"group": group}, nil)
}

func sanitizeRCGroup(s string) string {
	cleaned := rcGroupSanitizeRe.ReplaceAllString(strings.TrimSpace(s), "_")
	cleaned = strings.Trim(cleaned, "_")
	if cleaned == "" {
		return "x"
	}
	if len(cleaned) > 24 {
		return cleaned[:24]
	}
	return cleaned
}

// relayGroupPrefix marks the stats groups of this server's copies.
const relayGroupPrefix = "rs_"

// CopyFile executes an async operations/copyfile, polls live stats and status,
// and stops the remote job via job/stop on context cancellation.
func (r *RcloneBackend) CopyFile(
	ctx context.Context,
	jobID string,
	itemID int64,
	src, dst cloudrelay.RemoteSpec,
	srcRel, dstRel string,
	expectedSize int64,
	onProgress func(cloudrelay.TransferProgress),
) (int64, error) {
	srcMap, err := r.materializeSpec(ctx, src)
	if err != nil {
		return 0, err
	}
	dstMap, err := r.materializeSpec(ctx, dst)
	if err != nil {
		return 0, err
	}

	group := cloudrelay.UniqueStatsGroup(fmt.Sprintf(relayGroupPrefix+"%s_%d", sanitizeRCGroup(jobID), itemID))
	payload := map[string]any{
		"srcFs":     srcMap,
		"srcRemote": strings.Trim(strings.ReplaceAll(srcRel, "\\", "/"), "/"),
		"dstFs":     dstMap,
		"dstRemote": strings.Trim(strings.ReplaceAll(dstRel, "\\", "/"), "/"),
		"_async":    true,
		"_group":    group,
		"_config":   cloudrelay.CopyFileConfig(),
	}

	var startResp struct {
		JobID int64 `json:"jobid"`
	}
	if err := r.postRC(ctx, "operations/copyfile", payload, &startResp); err != nil {
		return 0, cloudrelay.AbandonStart(r.postRC, group, err)
	}
	if startResp.JobID <= 0 {
		return 0, cloudrelay.AbandonStart(r.postRC, group, fmt.Errorf("rclone geçerli bir jobid döndürmedi"))
	}
	remoteJobID := startResp.JobID
	defer r.deleteStatsGroup(group)

	ticker := time.NewTicker(r.pollInterval)
	defer ticker.Stop()

	var lastBytes int64
	statusErrors := 0
	for {
		select {
		case <-ctx.Done():
			return remoteJobID, cloudrelay.AbandonJob(r.postRC, remoteJobID, group, ctx.Err())
		case <-ticker.C:
			if onProgress != nil {
				var statsResp struct {
					Bytes      int64   `json:"bytes"`
					TotalBytes int64   `json:"totalBytes"`
					Speed      float64 `json:"speed"`
				}
				if sErr := r.postRC(ctx, "core/stats", map[string]any{"group": group}, &statsResp); sErr == nil {
					if statsResp.Bytes > lastBytes {
						lastBytes = statsResp.Bytes
					}
					total := expectedSize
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
					onProgress(cloudrelay.TransferProgress{
						Bytes:      lastBytes,
						Size:       total,
						SpeedBps:   statsResp.Speed,
						Percentage: pct,
					})
				}
			}

			var statusResp struct {
				Finished bool   `json:"finished"`
				Success  bool   `json:"success"`
				Error    string `json:"error"`
			}
			if stErr := r.postRC(ctx, "job/status", map[string]any{"jobid": remoteJobID}, &statusResp); stErr != nil {
				if ctx.Err() != nil {
					return remoteJobID, cloudrelay.AbandonJob(r.postRC, remoteJobID, group, ctx.Err())
				}
				if cloudrelay.IsJobNotFound(stErr) {
					return remoteJobID, fmt.Errorf("%w: %v", cloudrelay.ErrTransferNotProven, stErr)
				}
				if statusErrors++; statusErrors < cloudrelay.StatusErrorLimit {
					continue
				}
				return remoteJobID, cloudrelay.AbandonJob(r.postRC, remoteJobID, group, stErr)
			}
			statusErrors = 0
			if statusResp.Finished {
				if !statusResp.Success || strings.TrimSpace(statusResp.Error) != "" {
					msg := strings.TrimSpace(statusResp.Error)
					if msg == "" {
						msg = "bilinmeyen aktarım hatası"
					}
					return remoteJobID, fmt.Errorf("rclone aktarım hatası (job %d): %s", remoteJobID, msg)
				}
				return remoteJobID, cloudrelay.ConfirmTransfer(ctx, group, r.postRC)
			}
		}
	}
}

// StopOrphanJobs ends copies that an earlier run of the relay left in rclone.
func (r *RcloneBackend) StopOrphanJobs(ctx context.Context) error {
	return cloudrelay.StopGroupJobs(ctx, r.postRC, func(group string) bool { return strings.HasPrefix(group, relayGroupPrefix) })
}

// DeleteFile deletes a single file via operations/deletefile.
func (r *RcloneBackend) DeleteFile(ctx context.Context, spec cloudrelay.RemoteSpec, relPath string) error {
	fsMap, err := r.materializeSpec(ctx, spec)
	if err != nil {
		return err
	}
	return r.postRC(ctx, "operations/deletefile", map[string]any{
		"fs":     fsMap,
		"remote": strings.Trim(strings.ReplaceAll(relPath, "\\", "/"), "/"),
	}, nil)
}

// MakeDir creates a directory (and any missing parents) via operations/mkdir.
func (r *RcloneBackend) MakeDir(ctx context.Context, spec cloudrelay.RemoteSpec, relPath string) error {
	fsMap, err := r.materializeSpec(ctx, spec)
	if err != nil {
		return err
	}
	remote := strings.Trim(strings.ReplaceAll(relPath, "\\", "/"), "/")
	if remote == "" {
		return nil
	}
	return r.postRC(ctx, "operations/mkdir", map[string]any{
		"fs":     fsMap,
		"remote": remote,
	}, nil)
}

// RemoveEmptyDir removes an empty directory via operations/rmdir.
func (r *RcloneBackend) RemoveEmptyDir(ctx context.Context, spec cloudrelay.RemoteSpec, relPath string) error {
	fsMap, err := r.materializeSpec(ctx, spec)
	if err != nil {
		return err
	}
	return r.postRC(ctx, "operations/rmdir", map[string]any{
		"fs":     fsMap,
		"remote": strings.Trim(strings.ReplaceAll(relPath, "\\", "/"), "/"),
	}, nil)
}
