package relayserver

import (
	"time"

	"gdrive_mirror_wails/pkg/cloudrelay"
)

// Job lifecycle statuses stored in relay_jobs.status.
const (
	JobStatusPending     = "PENDING"
	JobStatusScanning    = "SCANNING"
	JobStatusRunning     = "RUNNING"
	JobStatusPaused      = "PAUSED"
	JobStatusPausedQuota = "PAUSED_QUOTA"
	JobStatusCompleted   = "COMPLETED"
	JobStatusFailed      = "FAILED"
	JobStatusCancelled   = "CANCELLED"
)

// Item lifecycle statuses stored in relay_items.status.
const (
	ItemStatusPending   = "PENDING"
	ItemStatusRunning   = "RUNNING"
	ItemStatusCompleted = "COMPLETED"
	ItemStatusSkipped   = "SKIPPED"
	ItemStatusFailed    = "FAILED"
	ItemStatusCancelled = "CANCELLED"
)

// Supported operation types.
const (
	OpTypeCopy = "copy"
	OpTypeMove = "move"
)

// Supported conflict policies.
const (
	ConflictSmartSkip = "smart_skip"
	ConflictOverwrite = "overwrite"
	ConflictRename    = "rename"
	ConflictSkip      = "skip"
)

// Supported job scan modes.
const (
	ScanModeServerScan = "server_scan"
	ScanModeManifest   = "manifest"
)

// Event types persisted in relay_events and streamed over SSE.
const (
	EventJobCreated     = "job.created"
	EventJobUpdated     = "job.updated"
	EventJobProgress    = "job.progress"
	EventItemUpdated    = "item.updated"
	EventJobCompleted   = "job.completed"
	EventJobFailed      = "job.failed"
	EventJobCancelled   = "job.cancelled"
	EventJobPausedQuota = "job.paused_quota"
	EventJobDeleted     = "job.deleted"
)

// Pause reason codes.
const (
	PauseReasonDailyLimit  = "daily_limit"
	PauseReasonStorageFull = "storage_full"
)

// CredentialEnvelope holds per-job endpoint specs and secrets. It is encrypted
// at rest with AES-256-GCM and MUST NEVER be serialized into API responses, logs,
// or event payloads.
type CredentialEnvelope struct {
	Src             cloudrelay.RemoteSpec `json:"src"`
	Dst             cloudrelay.RemoteSpec `json:"dst"`
	DriveAccountKey string                `json:"drive_account_key,omitempty"`
	HostKey         string                `json:"host_key,omitempty"`
}

// SubmitRootItem describes either a root entry to scan on the server or an
// explicit file/dir item supplied in manifest mode.
type SubmitRootItem struct {
	Path       string `json:"path"`
	Name       string `json:"name,omitempty"`
	IsDir      bool   `json:"is_dir,omitempty"`
	RelTarget  string `json:"rel_target,omitempty"`
	TargetName string `json:"target_name,omitempty"`
	Size       int64  `json:"size,omitempty"`
}

// CreateJobRequest is accepted by POST /api/v1/jobs.
type CreateJobRequest struct {
	IdempotencyKey   string             `json:"idempotency_key,omitempty"`
	OpType           string             `json:"op_type"`
	ConflictPolicy   string             `json:"conflict_policy,omitempty"`
	Priority         int                `json:"priority,omitempty"`
	ScanMode         string             `json:"scan_mode,omitempty"`
	Roots            []SubmitRootItem   `json:"roots,omitempty"`
	ManifestItems    []SubmitRootItem   `json:"manifest_items,omitempty"`
	ManifestComplete bool               `json:"manifest_complete,omitempty"`
	TargetDir        string             `json:"target_dir,omitempty"`
	SourceLabel      string             `json:"source_label,omitempty"`
	TargetLabel      string             `json:"target_label,omitempty"`
	Credentials      CredentialEnvelope `json:"credentials"`
}

// AppendItemsRequest is accepted by POST /api/v1/jobs/{id}/items.
type AppendItemsRequest struct {
	Items    []SubmitRootItem `json:"items"`
	Complete bool             `json:"complete,omitempty"`
}

// RelayJob is the public API representation of a relay job.
// It deliberately omits the encrypted credential envelope.
type RelayJob struct {
	ID                 string     `json:"id"`
	IdempotencyKey     string     `json:"idempotency_key,omitempty"`
	ClientID           string     `json:"client_id"`
	ClientName         string     `json:"client_name,omitempty"`
	OpType             string     `json:"op_type"`
	ConflictPolicy     string     `json:"conflict_policy"`
	Priority           int        `json:"priority"`
	Status             string     `json:"status"`
	ScanMode           string            `json:"scan_mode"`
	TargetDir          string            `json:"target_dir,omitempty"`
	SourceLabel        string            `json:"source_label,omitempty"`
	TargetLabel        string            `json:"target_label,omitempty"`
	HostKey            string            `json:"host_key,omitempty"`
	DriveAccountKey    string            `json:"drive_account_key,omitempty"`
	TotalItems         int64             `json:"total_items"`
	CompletedItems     int64             `json:"completed_items"`
	SkippedItems       int64             `json:"skipped_items"`
	FailedItems        int64             `json:"failed_items"`
	TotalBytes         int64             `json:"total_bytes"`
	TransferredBytes   int64             `json:"transferred_bytes"`
	ActiveItems        []RelayActiveItem `json:"active_items,omitempty"`
	LastCompletedPath  string            `json:"last_completed_path,omitempty"`
	LastScannedPath    string            `json:"last_scanned_path,omitempty"`
	PauseReason        string            `json:"pause_reason,omitempty"`
	ResumeAfter        *time.Time `json:"resume_after,omitempty"`
	LastError          string     `json:"last_error,omitempty"`
	HasCredentials     bool       `json:"has_credentials"`
	CredentialsExpired bool       `json:"credentials_expired"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

// RelayActiveItem is a compact snapshot of a currently transferring item for job cards.
type RelayActiveItem struct {
	ID               int64  `json:"id"`
	SrcRelPath       string `json:"src_rel_path"`
	DstRelPath       string `json:"dst_rel_path"`
	Name             string `json:"name"`
	Size             int64  `json:"size"`
	BytesTransferred int64  `json:"bytes_transferred"`
}

// RelayJobStatusCounts aggregates per-status item counts for a job summary drawer.
type RelayJobStatusCounts struct {
	Running   int64 `json:"running"`
	Pending   int64 `json:"pending"`
	Completed int64 `json:"completed"`
	Skipped   int64 `json:"skipped"`
	Failed    int64 `json:"failed"`
}

// RelayJobSummary is returned by GET /api/v1/jobs/{id}/summary for lightweight UI drill-down.
type RelayJobSummary struct {
	Job             RelayJob             `json:"job"`
	Counts          RelayJobStatusCounts `json:"counts"`
	Active          []RelayItem          `json:"active"`
	RecentCompleted []RelayItem          `json:"recent_completed"`
	Upcoming        []RelayItem          `json:"upcoming"`
	Failed          []RelayItem          `json:"failed"`
}

// RelayItem represents a single file or directory task inside a RelayJob.
type RelayItem struct {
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

// RelayEvent is an append-only ordered event record for SSE and cursor delta sync.
type RelayEvent struct {
	Seq         int64     `json:"seq"`
	JobID       string    `json:"job_id,omitempty"`
	ClientID    string    `json:"client_id,omitempty"`
	EventType   string    `json:"event_type"`
	PayloadJSON string    `json:"payload_json"`
	CreatedAt   time.Time `json:"created_at"`
}

// RelayClient summarizes a client registered against the relay server.
type RelayClient struct {
	ClientID   string    `json:"client_id"`
	ClientName string    `json:"client_name"`
	LastSeenAt time.Time `json:"last_seen_at"`
	ActiveJobs int64     `json:"active_jobs"`
}

// JobListFilter restricts GET /api/v1/jobs queries.
type JobListFilter struct {
	ClientID   string
	IncludeAll bool
	Status     string
	Limit      int
	Offset     int
}

// RemoteEntry is a metadata record returned by TransferBackend ListRecursive/Stat.
type RemoteEntry struct {
	Path    string
	Name    string
	IsDir   bool
	Size    int64
	ModTime time.Time
	MD5     string
}
