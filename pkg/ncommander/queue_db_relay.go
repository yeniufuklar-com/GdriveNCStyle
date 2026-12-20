package ncommander

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"gdrive_mirror_wails/pkg/cloudrelay"
)

const queueMetaRelayCursorKey = "relay_last_seq"

// RemoteRelayJobRecord is the locally mirrored state of a gdrivetools-relay job in queue.db.
type RemoteRelayJobRecord struct {
	LocalID          string     `json:"local_id"`
	RemoteJobID      string     `json:"remote_job_id"`
	OriginClientID   string     `json:"origin_client_id"`
	OriginClientName string     `json:"origin_client_name"`
	OpType           string     `json:"op_type"`
	TargetDir        string     `json:"target_dir"`
	ConflictPolicy   string     `json:"conflict_policy"`
	Status           string     `json:"status"`
	Priority         int        `json:"priority"`
	PauseReason      string     `json:"pause_reason,omitempty"`
	ResumeAfter      *time.Time `json:"resume_after,omitempty"`
	LastEventSeq     int64      `json:"last_event_seq"`
	ProgressBytes    int64      `json:"progress_bytes"`
	TotalBytes       int64      `json:"total_bytes"`
	CompletedItems   int64      `json:"completed_items"`
	FailedItems      int64      `json:"failed_items"`
	SkippedItems     int64      `json:"skipped_items"`
	TotalItems       int64      `json:"total_items"`
	LastError        string     `json:"last_error,omitempty"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// UpsertRemoteRelayJob inserts or updates a cloud-relay job mirror in queue.db.
func (q *QueueDB) UpsertRemoteRelayJob(info cloudrelay.RelayJobInfo, eventSeq int64) error {
	if q == nil || strings.TrimSpace(info.ID) == "" {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil {
		return nil
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	localID := "relay:" + info.ID
	var resumeAfter any
	if info.ResumeAfter != nil && !info.ResumeAfter.IsZero() {
		resumeAfter = info.ResumeAfter.UTC().Format(time.RFC3339)
	}

	_, err := q.db.Exec(`
		INSERT INTO queue_jobs (
			id, op_type, src_kind, tgt_kind, items_json, target_dir, conflict_policy,
			status, created_at, updated_at, priority, worker_count, max_speed_mbps,
			pause_reason, resume_after,
			remote_job_id, origin_client_id, origin_client_name, is_cloud_relay,
			last_event_seq, relay_progress_bytes, relay_total_bytes,
			relay_completed_items, relay_failed_items, relay_skipped_items, relay_total_items,
			last_error
		) VALUES (?, ?, 'relay', 'relay', '[]', ?, ?, ?, ?, ?, ?, 0, 0, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			status = excluded.status,
			updated_at = excluded.updated_at,
			priority = excluded.priority,
			pause_reason = excluded.pause_reason,
			resume_after = excluded.resume_after,
			origin_client_id = excluded.origin_client_id,
			origin_client_name = excluded.origin_client_name,
			last_event_seq = CASE WHEN excluded.last_event_seq > queue_jobs.last_event_seq THEN excluded.last_event_seq ELSE queue_jobs.last_event_seq END,
			relay_progress_bytes = excluded.relay_progress_bytes,
			relay_total_bytes = excluded.relay_total_bytes,
			relay_completed_items = excluded.relay_completed_items,
			relay_failed_items = excluded.relay_failed_items,
			relay_skipped_items = excluded.relay_skipped_items,
			relay_total_items = excluded.relay_total_items,
			last_error = excluded.last_error
	`,
		localID,
		info.OpType,
		info.TargetDir,
		info.ConflictPolicy,
		info.Status,
		nowStr,
		nowStr,
		info.Priority,
		info.PauseReason,
		resumeAfter,
		info.ID,
		info.ClientID,
		info.ClientName,
		eventSeq,
		info.TransferredBytes,
		info.TotalBytes,
		info.CompletedItems,
		info.FailedItems,
		info.SkippedItems,
		info.TotalItems,
		info.LastError,
	)
	return err
}

// DeleteByRemoteJobID removes a locally mirrored cloud-relay job.
func (q *QueueDB) DeleteByRemoteJobID(remoteJobID string) error {
	if q == nil || strings.TrimSpace(remoteJobID) == "" {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil {
		return nil
	}
	_, err := q.db.Exec(`DELETE FROM queue_jobs WHERE remote_job_id = ?`, strings.TrimSpace(remoteJobID))
	return err
}

// ListRemoteRelayJobs returns mirrored cloud-relay jobs ordered by priority desc then updated_at desc.
func (q *QueueDB) ListRemoteRelayJobs() ([]RemoteRelayJobRecord, error) {
	if q == nil {
		return nil, nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil {
		return nil, nil
	}
	rows, err := q.db.Query(`
		SELECT id, remote_job_id, origin_client_id, origin_client_name, op_type, target_dir,
		       conflict_policy, status, priority, pause_reason, resume_after, last_event_seq,
		       relay_progress_bytes, relay_total_bytes,
		       relay_completed_items, relay_failed_items, relay_skipped_items, relay_total_items,
		       last_error, updated_at
		FROM queue_jobs
		WHERE is_cloud_relay = 1
		ORDER BY priority DESC, updated_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []RemoteRelayJobRecord
	for rows.Next() {
		var r RemoteRelayJobRecord
		var resumeAfter sql.NullString
		var rawUpd interface{}
		if err := rows.Scan(
			&r.LocalID, &r.RemoteJobID, &r.OriginClientID, &r.OriginClientName, &r.OpType, &r.TargetDir,
			&r.ConflictPolicy, &r.Status, &r.Priority, &r.PauseReason, &resumeAfter, &r.LastEventSeq,
			&r.ProgressBytes, &r.TotalBytes,
			&r.CompletedItems, &r.FailedItems, &r.SkippedItems, &r.TotalItems,
			&r.LastError, &rawUpd,
		); err != nil {
			return nil, err
		}
		if resumeAfter.Valid && resumeAfter.String != "" {
			if t, perr := time.Parse(time.RFC3339, resumeAfter.String); perr == nil {
				tu := t.UTC()
				r.ResumeAfter = &tu
			}
		}
		r.UpdatedAt = parseSQLiteTime(rawUpd)
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetRelayCursor returns the last applied relay event seq stored in queue_meta.
func (q *QueueDB) GetRelayCursor() (int64, error) {
	if q == nil {
		return 0, nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil {
		return 0, nil
	}
	var raw string
	err := q.db.QueryRow(`SELECT value FROM queue_meta WHERE key = ?`, queueMetaRelayCursorKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || n < 0 {
		return 0, nil
	}
	return n, nil
}

// SetRelayCursor persists the highest applied relay event seq monotonically.
func (q *QueueDB) SetRelayCursor(seq int64) error {
	if q == nil || seq <= 0 {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil {
		return nil
	}
	_, err := q.db.Exec(`
		INSERT INTO queue_meta(key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = CASE
			WHEN CAST(excluded.value AS INTEGER) > CAST(queue_meta.value AS INTEGER) THEN excluded.value
			ELSE queue_meta.value
		END
	`, queueMetaRelayCursorKey, strconv.FormatInt(seq, 10))
	return err
}
