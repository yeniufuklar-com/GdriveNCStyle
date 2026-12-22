package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"gdrive_mirror_wails/pkg/cloudrelay"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/ncommander"
	"gdrive_mirror_wails/pkg/shareservice"
	"github.com/google/uuid"
)

func (a *App) ensureCloudRelayClientIdentity(cfg *config.AppConfig) bool {
	if cfg == nil {
		return false
	}
	if cfg.CloudRelay == nil {
		cfg.CloudRelay = config.DefaultCloudRelayConfig()
	}
	changed := false
	if strings.TrimSpace(cfg.CloudRelay.ClientID) == "" {
		cfg.CloudRelay.ClientID = "pc-" + uuid.NewString()
		changed = true
	}
	if strings.TrimSpace(cfg.CloudRelay.ClientName) == "" {
		if hn, err := os.Hostname(); err == nil && strings.TrimSpace(hn) != "" {
			cfg.CloudRelay.ClientName = strings.TrimSpace(hn)
			changed = true
		}
	}
	return changed
}

func (a *App) setSessionSupervisorToken(token string) {
	a.relaySupSessionMu.Lock()
	a.relaySessionSupToken = strings.TrimSpace(token)
	a.relaySupSessionMu.Unlock()
}

func (a *App) sessionSupervisorToken() string {
	a.relaySupSessionMu.Lock()
	defer a.relaySupSessionMu.Unlock()
	return a.relaySessionSupToken
}

// applySessionSupervisorToken injects the temporary in-memory Supervisor token
// into an in-memory provider config. DecryptPassword returns plaintext as-is, so
// this stays memory-only and never touches config.json.
func (a *App) applySessionSupervisorToken(rc *config.CloudRelayConfig) {
	if rc == nil {
		return
	}
	if tok := a.sessionSupervisorToken(); tok != "" {
		rc.SupervisorToken = tok
	}
}

func (a *App) activeRelayServerClient() (*cloudrelay.RelayServerClient, error) {
	cfg, err := config.LoadConfig()
	if err != nil {
		return nil, err
	}
	a.ensureCloudRelayClientIdentity(cfg)
	rc := cfg.CloudRelayConfigValue()
	a.applySessionSupervisorToken(&rc)
	if !rc.Enabled || rc.Provider != config.CloudRelayProviderRelayServer {
		return nil, fmt.Errorf("GDriveTools Bulut Röle Sunucusu etkin değil")
	}
	prov, err := cloudrelay.NewProvider(&rc)
	if err != nil {
		return nil, err
	}
	cli, ok := prov.(*cloudrelay.RelayServerClient)
	if !ok {
		return nil, fmt.Errorf("yapılandırılmış sağlayıcı relay_server değil")
	}
	return cli, nil
}

func (a *App) clearLocalSupervisorToken() {
	a.setSessionSupervisorToken("")
	cfg, err := config.LoadConfig()
	if err != nil || cfg == nil {
		return
	}
	if cfg.CloudRelay == nil {
		cfg.CloudRelay = config.DefaultCloudRelayConfig()
	}
	cfg.CloudRelay.SupervisorToken = ""
	cfg.CloudRelay.SupervisorRemember = false
	cfg.CloudRelay.ClearSupervisorToken = true
	_ = config.SaveConfig(cfg)
	a.applyCloudRelayConfig(cfg)
	a.emit("cloudrelay:supervisor-invalidated", map[string]string{"reason": "supervisor_token_invalid"})
}

// RelayGetSyncStatus returns dual-mode sync status (via gdrivetools-service when attached, else direct).
func (a *App) RelayGetSyncStatus() shareservice.RelaySyncStatus {
	if svc := a.activeShareServiceClient(); svc != nil {
		if st, err := svc.CloudRelayStatus(a.opCtx()); err == nil && st != nil {
			return *st
		}
	}
	a.directRelayMu.Lock()
	st := a.directRelayStatus
	a.directRelayMu.Unlock()

	if cfg, err := config.LoadConfig(); err == nil && cfg != nil {
		rc := cfg.CloudRelayConfigValue()
		st.Enabled = rc.Enabled && rc.Provider == config.CloudRelayProviderRelayServer
		st.Provider = rc.Provider
	}
	if a.ncManager != nil && a.ncManager.GetQueueDB() != nil {
		if jobs, jErr := a.ncManager.GetQueueDB().ListRemoteRelayJobs(); jErr == nil {
			st.MirroredJobs = len(jobs)
		}
		if seq, sErr := a.ncManager.GetQueueDB().GetRelayCursor(); sErr == nil && seq > st.LastSeq {
			st.LastSeq = seq
		}
	}
	return st
}

func (a *App) stopDirectRelaySyncLoop() {
	a.directRelayMu.Lock()
	cancel := a.directRelayCancel
	a.directRelayCancel = nil
	a.directRelayStatus.Connected = false
	a.directRelayMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (a *App) restartDirectRelaySyncLoop(cfg *config.AppConfig) {
	a.stopDirectRelaySyncLoop()
	if cfg == nil {
		return
	}
	rc := cfg.CloudRelayConfigValue()
	a.applySessionSupervisorToken(&rc)
	active := rc.Enabled && rc.Provider == config.CloudRelayProviderRelayServer && strings.TrimSpace(rc.EndpointURL) != ""
	a.directRelayMu.Lock()
	a.directRelayStatus = shareservice.RelaySyncStatus{
		Enabled:  active,
		Provider: rc.Provider,
	}
	a.directRelayMu.Unlock()
	if !active {
		return
	}
	prov, err := cloudrelay.NewProvider(&rc)
	if err != nil {
		a.directRelayMu.Lock()
		a.directRelayStatus.LastError = err.Error()
		a.directRelayMu.Unlock()
		return
	}
	cli, ok := prov.(*cloudrelay.RelayServerClient)
	if !ok {
		return
	}
	ctx, cancel := context.WithCancel(a.opCtx())
	a.directRelayMu.Lock()
	a.directRelayCancel = cancel
	a.directRelayMu.Unlock()
	go a.runDirectRelaySyncLoop(ctx, cli)
}

func (a *App) runDirectRelaySyncLoop(ctx context.Context, cli *cloudrelay.RelayServerClient) {
	backoff := 3 * time.Second
	const maxBackoff = 15 * time.Second
	const serviceCheckInterval = 5 * time.Second

	for {
		if ctx.Err() != nil {
			a.directRelayMu.Lock()
			a.directRelayStatus.Connected = false
			a.directRelayMu.Unlock()
			return
		}
		// When gdrivetools-service is attached, it owns the authoritative SSE connection.
		if a.activeShareServiceClient() != nil {
			a.directRelayMu.Lock()
			a.directRelayStatus.Connected = false
			a.directRelayMu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-time.After(serviceCheckInterval):
			}
			continue
		}

		nextSeq, err := a.directRelaySyncDelta(ctx, cli)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, cloudrelay.ErrSupervisorTokenInvalid) {
				a.directRelayMu.Lock()
				a.directRelayStatus.SupervisorErr = true
				a.directRelayStatus.LastError = err.Error()
				a.directRelayStatus.Connected = false
				a.directRelayMu.Unlock()
				a.clearLocalSupervisorToken()
				return
			}
			a.directRelayMu.Lock()
			a.directRelayStatus.Connected = false
			a.directRelayStatus.LastError = err.Error()
			a.directRelayMu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < maxBackoff {
				backoff *= 2
				if backoff > maxBackoff {
					backoff = maxBackoff
				}
			}
			continue
		}

		now := time.Now().UTC()
		a.directRelayMu.Lock()
		a.directRelayStatus.Connected = true
		a.directRelayStatus.LastError = ""
		a.directRelayStatus.SupervisorErr = false
		if nextSeq > a.directRelayStatus.LastSeq {
			a.directRelayStatus.LastSeq = nextSeq
		}
		a.directRelayStatus.LastSyncAt = &now
		a.directRelayMu.Unlock()
		backoff = 3 * time.Second

		includeAll := cli.HasSupervisorToken()
		sErr := cli.StreamEvents(ctx, nextSeq, includeAll, func(ev cloudrelay.RelayEventInfo) {
			if a.activeShareServiceClient() != nil {
				return
			}
			a.directRelayApplyEvent(ctx, cli, ev)
		})
		if ctx.Err() != nil {
			a.directRelayMu.Lock()
			a.directRelayStatus.Connected = false
			a.directRelayMu.Unlock()
			return
		}
		if errors.Is(sErr, cloudrelay.ErrSupervisorTokenInvalid) {
			a.directRelayMu.Lock()
			a.directRelayStatus.SupervisorErr = true
			a.directRelayStatus.LastError = sErr.Error()
			a.directRelayStatus.Connected = false
			a.directRelayMu.Unlock()
			a.clearLocalSupervisorToken()
			return
		}
		a.directRelayMu.Lock()
		a.directRelayStatus.Connected = false
		if sErr != nil {
			a.directRelayStatus.LastError = sErr.Error()
		}
		a.directRelayMu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
	}
}

func (a *App) directRelaySyncDelta(ctx context.Context, cli *cloudrelay.RelayServerClient) (int64, error) {
	var db *ncommander.QueueDB
	if a.ncManager != nil {
		db = a.ncManager.GetQueueDB()
	}
	var sinceSeq int64
	if db != nil {
		sinceSeq, _ = db.GetRelayCursor()
	}
	includeAll := cli.HasSupervisorToken()
	dCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	evResp, err := cli.ListEventsSince(dCtx, sinceSeq, includeAll, 500)
	if err != nil {
		return sinceSeq, err
	}
	nextSeq := evResp.NextSeq
	if nextSeq < sinceSeq {
		nextSeq = sinceSeq
	}
	changed := len(evResp.Events) > 0
	if db != nil {
		for _, ev := range evResp.Events {
			if ev.EventType == "job.deleted" && ev.JobID != "" {
				_ = db.DeleteByRemoteJobID(ev.JobID)
			}
			if ev.Seq > nextSeq {
				nextSeq = ev.Seq
			}
			_ = db.SetRelayCursor(ev.Seq)
		}
		if jobs, jErr := cli.ListJobs(dCtx, includeAll, "", ""); jErr == nil {
			for _, j := range jobs {
				_ = db.UpsertRemoteRelayJob(j, nextSeq)
			}
		}
	}
	if changed {
		a.emit("cloudrelay:jobs-changed", map[string]any{"action": "delta_sync", "seq": nextSeq})
	}
	return nextSeq, nil
}

func (a *App) directRelayApplyEvent(ctx context.Context, cli *cloudrelay.RelayServerClient, ev cloudrelay.RelayEventInfo) {
	var db *ncommander.QueueDB
	if a.ncManager != nil {
		db = a.ncManager.GetQueueDB()
	}
	if db != nil {
		if ev.EventType == "job.deleted" && ev.JobID != "" {
			_ = db.DeleteByRemoteJobID(ev.JobID)
			_ = db.SetRelayCursor(ev.Seq)
		} else {
			if ev.JobID != "" {
				gCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
				detail, err := cli.GetJob(gCtx, ev.JobID, 0, 1)
				cancel()
				if err == nil && detail != nil {
					_ = db.UpsertRemoteRelayJob(detail.Job, ev.Seq)
				} else if ev.EventType == "job.created" {
					var info cloudrelay.RelayJobInfo
					if json.Unmarshal([]byte(ev.PayloadJSON), &info) == nil && info.ID != "" {
						_ = db.UpsertRemoteRelayJob(info, ev.Seq)
					}
				}
			}
			_ = db.SetRelayCursor(ev.Seq)
		}
	}
	now := time.Now().UTC()
	a.directRelayMu.Lock()
	a.directRelayStatus.Connected = true
	if ev.Seq > a.directRelayStatus.LastSeq {
		a.directRelayStatus.LastSeq = ev.Seq
	}
	a.directRelayStatus.LastSyncAt = &now
	a.directRelayMu.Unlock()

	a.emit("cloudrelay:event", ev)
	a.emit("cloudrelay:jobs-changed", map[string]any{"action": ev.EventType, "remote_job_id": ev.JobID, "seq": ev.Seq})
}

// RelayGetJobs returns live cloud-relay jobs (falling back to mirrored queue.db records when offline).
func (a *App) RelayGetJobs(includeAll bool, filterClientID string) ([]cloudrelay.RelayJobInfo, error) {
	cli, err := a.activeRelayServerClient()
	if err != nil {
		return a.mirroredRelayJobsAsInfo(), nil
	}
	ctx, cancel := context.WithTimeout(a.opCtx(), 8*time.Second)
	defer cancel()

	jobs, err := cli.ListJobs(ctx, includeAll && cli.HasSupervisorToken(), filterClientID, "")
	if err != nil {
		if errors.Is(err, cloudrelay.ErrSupervisorTokenInvalid) {
			a.clearLocalSupervisorToken()
			return nil, err
		}
		return a.mirroredRelayJobsAsInfo(), err
	}
	if a.ncManager != nil && a.ncManager.GetQueueDB() != nil {
		for _, j := range jobs {
			_ = a.ncManager.GetQueueDB().UpsertRemoteRelayJob(j, 0)
		}
	}
	return jobs, nil
}

// RelayGetJobSummary returns a lightweight categorized snapshot (active, recent completed,
// upcoming, failed) for an expanded job drawer in the Relay Hub modal.
func (a *App) RelayGetJobSummary(remoteJobID string) (*cloudrelay.RelayJobSummaryResponse, error) {
	cli, err := a.activeRelayServerClient()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.opCtx(), 8*time.Second)
	defer cancel()
	sum, err := cli.GetJobSummary(ctx, remoteJobID)
	if errors.Is(err, cloudrelay.ErrSupervisorTokenInvalid) {
		a.clearLocalSupervisorToken()
		return nil, err
	}
	return sum, err
}

func (a *App) mirroredRelayJobsAsInfo() []cloudrelay.RelayJobInfo {
	if a.ncManager == nil || a.ncManager.GetQueueDB() == nil {
		return []cloudrelay.RelayJobInfo{}
	}
	recs, err := a.ncManager.GetQueueDB().ListRemoteRelayJobs()
	if err != nil || len(recs) == 0 {
		return []cloudrelay.RelayJobInfo{}
	}
	out := make([]cloudrelay.RelayJobInfo, 0, len(recs))
	for _, r := range recs {
		out = append(out, cloudrelay.RelayJobInfo{
			ID:               r.RemoteJobID,
			ClientID:         r.OriginClientID,
			ClientName:       r.OriginClientName,
			OpType:           r.OpType,
			ConflictPolicy:   r.ConflictPolicy,
			Priority:         r.Priority,
			Status:           r.Status,
			TargetDir:        r.TargetDir,
			TotalItems:       r.TotalItems,
			CompletedItems:   r.CompletedItems,
			SkippedItems:     r.SkippedItems,
			FailedItems:      r.FailedItems,
			TotalBytes:       r.TotalBytes,
			TransferredBytes: r.ProgressBytes,
			PauseReason:      r.PauseReason,
			ResumeAfter:      r.ResumeAfter,
			LastError:        r.LastError,
			UpdatedAt:        r.UpdatedAt,
		})
	}
	return out
}

// RelayGetClients lists devices registered on the relay server (requires active supervisor token).
func (a *App) RelayGetClients() ([]cloudrelay.RelayClientInfo, error) {
	cli, err := a.activeRelayServerClient()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.opCtx(), 8*time.Second)
	defer cancel()
	clients, err := cli.ListClients(ctx)
	if errors.Is(err, cloudrelay.ErrSupervisorTokenInvalid) {
		a.clearLocalSupervisorToken()
		return nil, err
	}
	return clients, err
}

// RelayJobAction runs pause, resume, cancel, retry, delete, or priority changes on a remote job.
func (a *App) RelayJobAction(remoteJobID string, action string, priority int) error {
	cli, err := a.activeRelayServerClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(a.opCtx(), 10*time.Second)
	defer cancel()

	var job *cloudrelay.RelayJobInfo
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "pause":
		job, err = cli.PauseJob(ctx, remoteJobID)
	case "resume":
		job, err = cli.ResumeJob(ctx, remoteJobID)
	case "cancel":
		job, err = cli.CancelJob(ctx, remoteJobID)
	case "retry":
		job, _, err = cli.RetryJob(ctx, remoteJobID)
	case "priority":
		job, err = cli.UpdatePriority(ctx, remoteJobID, priority)
	case "delete":
		err = cli.DeleteJob(ctx, remoteJobID)
		if err == nil && a.ncManager != nil && a.ncManager.GetQueueDB() != nil {
			_ = a.ncManager.GetQueueDB().DeleteByRemoteJobID(remoteJobID)
		}
	default:
		return fmt.Errorf("bilinmeyen bulut iş eylemi: %s", action)
	}
	if errors.Is(err, cloudrelay.ErrSupervisorTokenInvalid) {
		a.clearLocalSupervisorToken()
		return err
	}
	if err != nil {
		return err
	}
	if job != nil && a.ncManager != nil && a.ncManager.GetQueueDB() != nil {
		_ = a.ncManager.GetQueueDB().UpsertRemoteRelayJob(*job, 0)
	}
	a.emit("cloudrelay:jobs-changed", map[string]string{"action": action, "remote_job_id": remoteJobID})
	return nil
}

// supervisorRelayClient returns a relay_server client for supervisor/admin operations. Unlike
// activeRelayServerClient it works even when the "use cloud relay" checkbox is off, so the
// Settings page can always show (and manage) the real server-side session state.
func (a *App) supervisorRelayClient() (*cloudrelay.RelayServerClient, error) {
	cfg, err := config.LoadConfig()
	if err != nil {
		return nil, err
	}
	a.ensureCloudRelayClientIdentity(cfg)
	rc := cfg.CloudRelayConfigValue()
	a.applySessionSupervisorToken(&rc)
	if rc.Provider != config.CloudRelayProviderRelayServer || strings.TrimSpace(rc.EndpointURL) == "" {
		return nil, fmt.Errorf("GDriveTools Bulut Röle Sunucusu yapılandırılmamış")
	}
	rc.Enabled = true
	prov, err := cloudrelay.NewProvider(&rc)
	if err != nil {
		return nil, err
	}
	cli, ok := prov.(*cloudrelay.RelayServerClient)
	if !ok {
		return nil, fmt.Errorf("yapılandırılmış sağlayıcı relay_server değil")
	}
	return cli, nil
}

// storeSupervisorToken stores this device's supervisor session. remember=true
// persists the token encrypted in config.json; remember=false keeps it only in
// memory and removes any previously persisted token.
func (a *App) storeSupervisorToken(token string, remember bool) error {
	token = strings.TrimSpace(token)
	cfg, err := config.LoadConfig()
	if err != nil {
		return err
	}
	if cfg.CloudRelay == nil {
		cfg.CloudRelay = config.DefaultCloudRelayConfig()
	}
	if token == "" {
		a.setSessionSupervisorToken("")
		cfg.CloudRelay.SupervisorToken = ""
		cfg.CloudRelay.SupervisorRemember = false
		cfg.CloudRelay.ClearSupervisorToken = true
	} else if remember {
		a.setSessionSupervisorToken("")
		cfg.CloudRelay.SupervisorToken = token
		cfg.CloudRelay.SupervisorRemember = true
		cfg.CloudRelay.ClearSupervisorToken = false
	} else {
		a.setSessionSupervisorToken(token)
		cfg.CloudRelay.SupervisorToken = ""
		cfg.CloudRelay.SupervisorRemember = false
		cfg.CloudRelay.ClearSupervisorToken = true
	}
	if err := config.SaveConfig(cfg); err != nil {
		return err
	}
	a.applyCloudRelayConfig(cfg)
	if svc := a.activeShareServiceClient(); svc != nil {
		_, _ = svc.ReloadConfig(a.opCtx())
	}
	return nil
}

// dropSessionOnlySupervisorToken clears the in-memory token and removes legacy
// session-only tokens that older versions may have left on disk.
func (a *App) dropSessionOnlySupervisorToken() {
	a.setSessionSupervisorToken("")
	cfg, err := config.LoadConfig()
	if err != nil || cfg == nil || cfg.CloudRelay == nil {
		return
	}
	changed := false
	if strings.TrimSpace(cfg.CloudRelay.SupervisorToken) != "" && !cfg.CloudRelay.SupervisorRemember {
		cfg.CloudRelay.SupervisorToken = ""
		cfg.CloudRelay.ClearSupervisorToken = true
		changed = true
	}
	if strings.TrimSpace(cfg.CloudRelay.SupervisorToken) == "" && cfg.CloudRelay.SupervisorRemember {
		cfg.CloudRelay.SupervisorRemember = false
		changed = true
	}
	if !changed {
		return
	}
	_ = config.SaveConfig(cfg)
}

func supervisorRememberFromConfig() bool {
	cfg, err := config.LoadConfig()
	if err != nil || cfg == nil || cfg.CloudRelay == nil {
		return false
	}
	return cfg.CloudRelay.SupervisorRemember
}

// RelaySupervisorAuth verifies the supervisor password against gdrivetools-relay. With
// remember=true the session token is kept encrypted in config.json (30 days); otherwise it
// lives only until the app is closed.
func (a *App) RelaySupervisorAuth(password string, remember bool) (*cloudrelay.RelaySupervisorStatusResponse, error) {
	cli, err := a.supervisorRelayClient()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.opCtx(), 8*time.Second)
	defer cancel()

	resp, err := cli.SupervisorAuth(ctx, password)
	if err != nil {
		return nil, err
	}
	if err := a.storeSupervisorToken(resp.SupervisorToken, remember); err != nil {
		return nil, err
	}
	return &cloudrelay.RelaySupervisorStatusResponse{
		Active:          true,
		PasswordVersion: resp.PasswordVersion,
		Remember:        remember,
	}, nil
}

// RelaySupervisorStatus asks the server whether this device's stored session is still valid
// (works even while the relay checkbox is off).
func (a *App) RelaySupervisorStatus() (*cloudrelay.RelaySupervisorStatusResponse, error) {
	cli, err := a.supervisorRelayClient()
	if err != nil {
		return &cloudrelay.RelaySupervisorStatusResponse{Active: false}, nil
	}
	hadToken := cli.HasSupervisorToken()
	ctx, cancel := context.WithTimeout(a.opCtx(), 6*time.Second)
	defer cancel()

	st, err := cli.SupervisorStatus(ctx)
	if errors.Is(err, cloudrelay.ErrSupervisorTokenInvalid) {
		a.clearLocalSupervisorToken()
		return &cloudrelay.RelaySupervisorStatusResponse{Active: false}, nil
	}
	if err != nil {
		return nil, err
	}
	if st != nil && !st.Active {
		if hadToken {
			a.clearLocalSupervisorToken()
		}
		st.Remember = false
		return st, nil
	}
	if st != nil {
		st.Remember = supervisorRememberFromConfig()
	}
	return st, nil
}

// RelaySupervisorChangePassword (Admin only) sets a new Supervisor password. Every other
// device's supervisor session is invalidated. keepSession signs this device in with the new
// password; otherwise this device's session is cleared as well.
func (a *App) RelaySupervisorChangePassword(adminPassword, newPassword string, keepSession bool) (*cloudrelay.RelaySupervisorStatusResponse, error) {
	cli, err := a.supervisorRelayClient()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.opCtx(), 10*time.Second)
	defer cancel()

	resp, err := cli.SupervisorChangePassword(ctx, adminPassword, newPassword, keepSession)
	if err != nil {
		return nil, err
	}
	if keepSession && resp.SupervisorToken != "" {
		remember := supervisorRememberFromConfig()
		if err := a.storeSupervisorToken(resp.SupervisorToken, remember); err != nil {
			return nil, err
		}
		return &cloudrelay.RelaySupervisorStatusResponse{Active: true, PasswordVersion: resp.PasswordVersion, Remember: remember}, nil
	}
	if err := a.storeSupervisorToken("", false); err != nil {
		return nil, err
	}
	return &cloudrelay.RelaySupervisorStatusResponse{Active: false, PasswordVersion: resp.PasswordVersion}, nil
}

// RelaySupervisorRevokeAll (Admin only) terminates every device's supervisor session.
func (a *App) RelaySupervisorRevokeAll(adminPassword string) (*cloudrelay.RelaySupervisorStatusResponse, error) {
	cli, err := a.supervisorRelayClient()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.opCtx(), 10*time.Second)
	defer cancel()
	if err := cli.SupervisorRevokeAll(ctx, adminPassword); err != nil {
		return nil, err
	}
	if err := a.storeSupervisorToken("", false); err != nil {
		return nil, err
	}
	return &cloudrelay.RelaySupervisorStatusResponse{Active: false}, nil
}

// RelayAdminChangePassword (Admin only) rotates the Admin password itself.
func (a *App) RelayAdminChangePassword(currentAdminPassword, newAdminPassword string) error {
	cli, err := a.supervisorRelayClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(a.opCtx(), 10*time.Second)
	defer cancel()
	return cli.AdminChangePassword(ctx, currentAdminPassword, newAdminPassword)
}

// RelaySupervisorLogout clears both the in-memory and persisted supervisor session.
func (a *App) RelaySupervisorLogout() error {
	return a.storeSupervisorToken("", false)
}

// RelayVerifyAdminPassword validates the Admin password server-side without
// changing it. The UI gates the destructive Admin operations on this check.
func (a *App) RelayVerifyAdminPassword(adminPassword string) error {
	cli, err := a.supervisorRelayClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(a.opCtx(), 8*time.Second)
	defer cancel()
	return cli.VerifyAdminPassword(ctx, adminPassword)
}

// RelaySyncNow triggers an immediate delta sync (through gdrivetools-service if attached, else direct).
func (a *App) RelaySyncNow() (*shareservice.RelaySyncStatus, error) {
	if svc := a.activeShareServiceClient(); svc != nil {
		return svc.CloudRelaySyncNow(a.opCtx())
	}
	cli, err := a.activeRelayServerClient()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.opCtx(), 10*time.Second)
	defer cancel()

	var db *ncommander.QueueDB
	if a.ncManager != nil {
		db = a.ncManager.GetQueueDB()
	}
	var sinceSeq int64
	if db != nil {
		sinceSeq, _ = db.GetRelayCursor()
	}
	includeAll := cli.HasSupervisorToken()
	evResp, err := cli.ListEventsSince(ctx, sinceSeq, includeAll, 500)
	if errors.Is(err, cloudrelay.ErrSupervisorTokenInvalid) {
		a.clearLocalSupervisorToken()
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	if db != nil {
		for _, ev := range evResp.Events {
			if ev.EventType == "job.deleted" && ev.JobID != "" {
				_ = db.DeleteByRemoteJobID(ev.JobID)
			}
			_ = db.SetRelayCursor(ev.Seq)
		}
		if jobs, jErr := cli.ListJobs(ctx, includeAll, "", ""); jErr == nil {
			for _, j := range jobs {
				_ = db.UpsertRemoteRelayJob(j, evResp.NextSeq)
			}
		}
	}
	st := a.RelayGetSyncStatus()
	now := time.Now().UTC()
	st.Connected = true
	st.LastSyncAt = &now
	return &st, nil
}
