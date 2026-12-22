package shareservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/cloudrelay"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/ncommander"
)

// RelaySyncStatus reports the health and progress of the daemon's background cloud-relay sync worker.
type RelaySyncStatus struct {
	Enabled       bool       `json:"enabled"`
	Connected     bool       `json:"connected"`
	Provider      string     `json:"provider,omitempty"`
	LastSeq       int64      `json:"last_seq"`
	LastSyncAt    *time.Time `json:"last_sync_at,omitempty"`
	LastError     string     `json:"last_error,omitempty"`
	MirroredJobs  int        `json:"mirrored_jobs"`
	SupervisorErr bool       `json:"supervisor_invalidated,omitempty"`
}

// RelaySyncWorker maintains a single authoritative delta+SSE sync connection between
// gdrivetools-relay and the local SQLite queue.db when gdrivetools-service is running.
type RelaySyncWorker struct {
	mu      sync.RWMutex
	dataDir string
	queueDB *ncommander.QueueDB
	ownsDB  bool
	cfg     config.CloudRelayConfig
	client  *cloudrelay.RelayServerClient
	logger  *ServiceLogger
	alerts  *AlertDispatcher
	ipc     *IPCServer
	status  RelaySyncStatus
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// NewRelaySyncWorker creates a RelaySyncWorker backed by dataDir/queue.db (or an injected QueueDB in tests).
func NewRelaySyncWorker(
	dataDir string,
	queueDB *ncommander.QueueDB,
	cfg config.CloudRelayConfig,
	logger *ServiceLogger,
	alerts *AlertDispatcher,
	ipc *IPCServer,
) *RelaySyncWorker {
	config.NormalizeCloudRelayConfig(&cfg)
	return &RelaySyncWorker{
		dataDir: dataDir,
		queueDB: queueDB,
		cfg:     cfg,
		logger:  logger,
		alerts:  alerts,
		ipc:     ipc,
		status: RelaySyncStatus{
			Enabled:  cfg.Enabled && cfg.Provider == config.CloudRelayProviderRelayServer,
			Provider: cfg.Provider,
		},
	}
}

func (w *RelaySyncWorker) ensureDB() (*ncommander.QueueDB, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.queueDB != nil {
		return w.queueDB, nil
	}
	dbPath := filepath.Join(w.dataDir, "queue.db")
	db, err := ncommander.NewQueueDB(dbPath)
	if err != nil {
		return nil, err
	}
	w.queueDB = db
	w.ownsDB = true
	return db, nil
}

func (w *RelaySyncWorker) buildClientLocked() (*cloudrelay.RelayServerClient, error) {
	plainPass, _ := w.cfg.DecryptPassword()
	plainSup, _ := w.cfg.DecryptSupervisorToken()
	return cloudrelay.NewRelayServerClient(cloudrelay.RelayServerOptions{
		EndpointURL:     w.cfg.EndpointURL,
		Username:        w.cfg.Username,
		Password:        plainPass,
		CACertRaw:       w.cfg.CACertPEM,
		ClientID:        w.cfg.ClientID,
		ClientName:      w.cfg.ClientName,
		SupervisorToken: plainSup,
	})
}

// Start launches the background delta+SSE sync loop when provider == relay_server.
func (w *RelaySyncWorker) Start(parent context.Context) {
	w.Stop()
	if parent == nil {
		parent = context.Background()
	}

	w.mu.Lock()
	active := w.cfg.Enabled && w.cfg.Provider == config.CloudRelayProviderRelayServer && w.cfg.EndpointURL != ""
	w.status.Enabled = active
	w.status.Provider = w.cfg.Provider
	w.status.Connected = false
	if !active {
		w.client = nil
		w.mu.Unlock()
		return
	}
	cli, err := w.buildClientLocked()
	if err != nil {
		w.status.LastError = err.Error()
		w.mu.Unlock()
		if w.logger != nil {
			w.logger.Log("WARNING", "cloudrelay", "Bulut röle istemcisi başlatılamadı: "+err.Error())
		}
		return
	}
	w.client = cli
	ctx, cancel := context.WithCancel(parent)
	w.cancel = cancel
	w.mu.Unlock()

	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		w.runLoop(ctx, cli)
	}()
}

// UpdateConfig replaces the CloudRelayConfig and restarts sync if needed.
func (w *RelaySyncWorker) UpdateConfig(parent context.Context, cfg config.CloudRelayConfig) {
	config.NormalizeCloudRelayConfig(&cfg)
	w.mu.Lock()
	w.cfg = cfg
	w.mu.Unlock()
	w.Start(parent)
}

// Stop cancels the sync loop and closes any QueueDB opened by this worker.
func (w *RelaySyncWorker) Stop() {
	w.mu.Lock()
	cancel := w.cancel
	w.cancel = nil
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	w.wg.Wait()
}

// Close stops the worker and releases an owned QueueDB handle.
func (w *RelaySyncWorker) Close() {
	w.Stop()
	w.mu.Lock()
	db := w.queueDB
	owns := w.ownsDB
	if owns {
		w.queueDB = nil
		w.ownsDB = false
	}
	w.mu.Unlock()
	if owns && db != nil {
		_ = db.Close()
	}
}

// Status returns a snapshot of the sync worker state.
func (w *RelaySyncWorker) Status() RelaySyncStatus {
	w.mu.RLock()
	st := w.status
	db := w.queueDB
	w.mu.RUnlock()
	if db != nil {
		if jobs, err := db.ListRemoteRelayJobs(); err == nil {
			st.MirroredJobs = len(jobs)
		}
		if cur, err := db.GetRelayCursor(); err == nil && cur > st.LastSeq {
			st.LastSeq = cur
		}
	}
	return st
}

// ListJobs returns mirrored cloud-relay jobs from the local queue.db.
func (w *RelaySyncWorker) ListJobs() ([]ncommander.RemoteRelayJobRecord, error) {
	db, err := w.ensureDB()
	if err != nil {
		return nil, err
	}
	jobs, err := db.ListRemoteRelayJobs()
	if err != nil {
		return nil, err
	}
	if jobs == nil {
		jobs = []ncommander.RemoteRelayJobRecord{}
	}
	return jobs, nil
}

// SyncNow triggers an immediate delta reconciliation against gdrivetools-relay.
func (w *RelaySyncWorker) SyncNow(ctx context.Context) (*RelaySyncStatus, error) {
	w.mu.RLock()
	cli := w.client
	w.mu.RUnlock()
	if cli == nil {
		st := w.Status()
		return &st, nil
	}
	if err := w.syncDelta(ctx, cli); err != nil {
		return nil, err
	}
	st := w.Status()
	return &st, nil
}

func (w *RelaySyncWorker) broadcast(eventType string, payload any) {
	if w.ipc != nil {
		w.ipc.BroadcastEvent(eventType, payload)
	}
}

func (w *RelaySyncWorker) handleSupervisorInvalidated(cli *cloudrelay.RelayServerClient) {
	cli.SetSupervisorToken("")
	w.mu.Lock()
	w.status.SupervisorErr = true
	w.status.LastError = "supervisor_token_invalid"
	w.mu.Unlock()
	if w.logger != nil {
		w.logger.Log("WARNING", "cloudrelay", "Supervisor oturumu geçersiz kılındı (parola değiştirilmiş olabilir).")
	}
	w.broadcast("cloudrelay:supervisor-invalidated", map[string]string{
		"reason": "supervisor_token_invalid",
	})
}

func (w *RelaySyncWorker) applyEvent(ctx context.Context, cli *cloudrelay.RelayServerClient, db *ncommander.QueueDB, ev cloudrelay.RelayEventInfo) {
	if ev.EventType == "job.deleted" && ev.JobID != "" {
		_ = db.DeleteByRemoteJobID(ev.JobID)
		_ = db.SetRelayCursor(ev.Seq)
		w.broadcast("cloudrelay:jobs-changed", map[string]any{"action": "deleted", "remote_job_id": ev.JobID, "seq": ev.Seq})
		return
	}

	if ev.JobID != "" {
		if detail, err := cli.GetJob(ctx, ev.JobID, 0, 1); err == nil && detail != nil {
			_ = db.UpsertRemoteRelayJob(detail.Job, ev.Seq)
		} else if ev.EventType == "job.created" {
			var info cloudrelay.RelayJobInfo
			if json.Unmarshal([]byte(ev.PayloadJSON), &info) == nil && info.ID != "" {
				_ = db.UpsertRemoteRelayJob(info, ev.Seq)
			}
		}
	}

	_ = db.SetRelayCursor(ev.Seq)
	now := time.Now().UTC()
	w.mu.Lock()
	if ev.Seq > w.status.LastSeq {
		w.status.LastSeq = ev.Seq
	}
	w.status.LastSyncAt = &now
	w.mu.Unlock()

	w.broadcast("cloudrelay:event", ev)
	if ev.EventType == "job.completed" || ev.EventType == "job.failed" || ev.EventType == "job.cancelled" || ev.EventType == "job.paused_quota" {
		w.broadcast("cloudrelay:jobs-changed", map[string]any{"action": ev.EventType, "remote_job_id": ev.JobID, "seq": ev.Seq})
		w.notifyOutcome(ev)
	}
}

func (w *RelaySyncWorker) notifyOutcome(ev cloudrelay.RelayEventInfo) {
	if w.alerts == nil {
		return
	}
	switch ev.EventType {
	case "job.completed":
		w.alerts.Notify(
			"cloudrelay",
			"completed:"+ev.JobID,
			brandedMailSubject("Bulut Aktarım Tamamlandı", ""),
			fmt.Sprintf("Bulut aktarım işi (%s) başarıyla tamamlandı.", ev.JobID),
		)
	case "job.failed":
		w.alerts.Notify(
			"cloudrelay",
			"failed:"+ev.JobID,
			brandedMailSubject("Bulut Aktarım Hatası", ""),
			fmt.Sprintf("Bulut aktarım işi (%s) hatayla sonlandı.\nDetay: %s", ev.JobID, ev.PayloadJSON),
		)
	case "job.paused_quota":
		w.alerts.Notify(
			"cloudrelay",
			"quota:"+ev.JobID,
			brandedMailSubject("Bulut Aktarımı Google Drive Kotası Doldu", ""),
			fmt.Sprintf("Bulut aktarım işi (%s) kota nedeniyle duraklatıldı.", ev.JobID),
		)
	}
}

func (w *RelaySyncWorker) syncDelta(ctx context.Context, cli *cloudrelay.RelayServerClient) error {
	db, err := w.ensureDB()
	if err != nil {
		return err
	}
	sinceSeq, _ := db.GetRelayCursor()
	includeAll := cli.HasSupervisorToken()

	for {
		resp, err := cli.ListEventsSince(ctx, sinceSeq, includeAll, 500)
		if err != nil {
			if errors.Is(err, cloudrelay.ErrSupervisorTokenInvalid) {
				w.handleSupervisorInvalidated(cli)
				includeAll = false
				continue
			}
			w.mu.Lock()
			w.status.LastError = err.Error()
			w.status.Connected = false
			w.mu.Unlock()
			return err
		}
		for _, ev := range resp.Events {
			w.applyEvent(ctx, cli, db, ev)
		}
		if len(resp.Events) == 0 || resp.NextSeq <= sinceSeq {
			break
		}
		sinceSeq = resp.NextSeq
		if len(resp.Events) < 500 {
			break
		}
	}

	// Reconcile full snapshot of currently visible jobs so deletions or missed updates heal.
	if jobs, err := cli.ListJobs(ctx, includeAll, "", ""); err == nil {
		for _, j := range jobs {
			_ = db.UpsertRemoteRelayJob(j, sinceSeq)
		}
	} else if errors.Is(err, cloudrelay.ErrSupervisorTokenInvalid) {
		w.handleSupervisorInvalidated(cli)
	}

	now := time.Now().UTC()
	w.mu.Lock()
	w.status.LastSeq = sinceSeq
	w.status.LastSyncAt = &now
	w.status.LastError = ""
	w.status.Connected = true
	w.mu.Unlock()
	return nil
}

func (w *RelaySyncWorker) runLoop(ctx context.Context, cli *cloudrelay.RelayServerClient) {
	backoff := time.Second
	const maxBackoff = 30 * time.Second

	for ctx.Err() == nil {
		if err := w.syncDelta(ctx, cli); err != nil {
			if ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			continue
		}

		backoff = time.Second
		db, err := w.ensureDB()
		if err != nil {
			return
		}
		sinceSeq, _ := db.GetRelayCursor()
		err = cli.StreamEvents(ctx, sinceSeq, cli.HasSupervisorToken(), func(ev cloudrelay.RelayEventInfo) {
			w.applyEvent(ctx, cli, db, ev)
		})
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, cloudrelay.ErrSupervisorTokenInvalid) {
			w.handleSupervisorInvalidated(cli)
			continue
		}
		w.mu.Lock()
		w.status.Connected = false
		if err != nil {
			w.status.LastError = err.Error()
		}
		w.mu.Unlock()

		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}
