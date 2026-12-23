package ncommander

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	_ "modernc.org/sqlite"
)

// QueueItemDetail represents an individual item in a transfer job with path, display name, and folder indicator.
//
// RelTarget is the item's target folder relative to the job's TargetDir
// ("/"-separated, no leading/trailing "/", "" = TargetDir itself), so a job
// can keep the source tree structure (src/a/b/c.txt, RelTarget "a/b" ->
// target/a/b/c.txt). Snapshot / TargetSnapshot record the source and target
// item as they were when the job was built (diff list jobs). All three are
// persisted in items_json; records written before they existed read them
// empty and behave as before.
type QueueItemDetail struct {
	Path           string        `json:"path"`
	Name           string        `json:"name"`
	IsDir          bool          `json:"is_dir"`
	RelTarget      string        `json:"rel_target,omitempty"`
	Snapshot       *ItemSnapshot `json:"snapshot,omitempty"`
	TargetSnapshot *ItemSnapshot `json:"target_snapshot,omitempty"`
	// ExactName: the item must be found under exactly this name (NFC
	// equal), never a case-insensitive stand-in. Set on the retry of a
	// diff list item, whose snapshots are dropped.
	ExactName bool `json:"exact_name,omitempty"`
	// TargetName (file items, optional): the name to write in the item's
	// target folder instead of the source name; a diff list overwrite keeps
	// the existing target's raw name (e.g. NFD on macOS/NCShare).
	TargetName string `json:"target_name,omitempty"`
	// DriveID: the Google Drive item the user picked; Path alone may name
	// several.
	DriveID string `json:"drive_id,omitempty"`
	// AllTwins: a retried child of a folder item: every Drive file at Path
	// belongs to the job.
	AllTwins bool `json:"all_twins,omitempty"`
}

func extractBaseName(p string) string {
	p = strings.TrimRight(p, "/\\")
	if p == "" {
		return ""
	}
	idx := strings.LastIndexAny(p, "/\\")
	if idx >= 0 && idx < len(p)-1 {
		return p[idx+1:]
	}
	return p
}

// ParseQueueItemsJSON parses items_json supporting BOTH legacy []string and new []QueueItemDetail formats.
// It handles empty strings, whitespace, null, single items, and malformed inputs robustly.
func ParseQueueItemsJSON(rawJSON string) ([]QueueItemDetail, []string) {
	trimmed := strings.TrimSpace(rawJSON)
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	if trimmed == "[]" {
		return []QueueItemDetail{}, []string{}
	}

	// 1. Try new format: []QueueItemDetail
	var details []QueueItemDetail
	if err := json.Unmarshal([]byte(trimmed), &details); err == nil {
		valid := false
		paths := make([]string, 0, len(details))
		for i := range details {
			if details[i].Path != "" {
				valid = true
			}
			if details[i].Name == "" && details[i].Path != "" {
				details[i].Name = extractBaseName(details[i].Path)
			}
			paths = append(paths, details[i].Path)
		}
		if valid || len(details) == 0 {
			return details, paths
		}
	}

	// 2. Try legacy format: []string
	var legacyPaths []string
	if err := json.Unmarshal([]byte(trimmed), &legacyPaths); err == nil {
		details = make([]QueueItemDetail, len(legacyPaths))
		for i, p := range legacyPaths {
			details[i] = QueueItemDetail{
				Path:  p,
				Name:  extractBaseName(p),
				IsDir: false,
			}
		}
		return details, legacyPaths
	}

	// 3. Try single QueueItemDetail object
	var singleDetail QueueItemDetail
	if err := json.Unmarshal([]byte(trimmed), &singleDetail); err == nil && singleDetail.Path != "" {
		if singleDetail.Name == "" {
			singleDetail.Name = extractBaseName(singleDetail.Path)
		}
		return []QueueItemDetail{singleDetail}, []string{singleDetail.Path}
	}

	// 4. Try single quoted string
	var singleStr string
	if err := json.Unmarshal([]byte(trimmed), &singleStr); err == nil && singleStr != "" {
		return []QueueItemDetail{{
			Path:  singleStr,
			Name:  extractBaseName(singleStr),
			IsDir: false,
		}}, []string{singleStr}
	}

	return nil, nil
}

// Job statuses stored in queue_jobs.status.
const (
	JobStatusPending   = "PENDING"
	JobStatusRunning   = "RUNNING"
	JobStatusCompleted = "COMPLETED"
	JobStatusFailed    = "FAILED"
	JobStatusCancelled = "CANCELLED"
	// JobStatusPausedQuota (WP4, §8-D2): halted by Google's daily limit, the
	// daily soft limit (resume_after set) or a full Drive (resume_after
	// NULL: manual resume after freeing space). Resumed only with the user's
	// consent, from where it stopped.
	JobStatusPausedQuota = "PAUSED_QUOTA"
	// JobStatusResuming (WP4 review): claimed by one resume call (atomic,
	// so the same job is never started twice). Only transient: a resume
	// replaces the record, a failed one puts it back; a crash in between
	// is undone when queue.db is opened (back to PAUSED_QUOTA / PENDING).
	JobStatusResuming = "RESUMING"
)

// TransferJobRecord represents a queued or processed transfer job in SQLite
type TransferJobRecord struct {
	ID             string    `json:"id"`
	OpType         string    `json:"op_type"`
	SrcKind        string    `json:"src_kind"`
	TgtKind        string    `json:"tgt_kind"`
	ItemsJSON      string    `json:"items_json"`
	TargetDir      string    `json:"target_dir"`
	ConflictPolicy string    `json:"conflict_policy"`
	Status         string    `json:"status"` // PENDING, RUNNING, COMPLETED, FAILED, CANCELLED, PAUSED_QUOTA
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	Priority       int       `json:"priority"`
	// WP4 (schema v1). Worker count / speed limit the job was started with
	// (0 in records written before WP4: the resume falls back to defaults).
	WorkerCount  int `json:"worker_count"`
	MaxSpeedMBps int `json:"max_speed_mbps"`
	// PauseReason is the halt code of a PAUSED_QUOTA job (daily_limit,
	// storage_full); ResumeAfter is when it may be offered to resume (nil:
	// manual resume only).
	PauseReason string     `json:"pause_reason,omitempty"`
	ResumeAfter *time.Time `json:"resume_after,omitempty"`
}

// QueueItemRecord represents an individual file or directory item processed within a transfer job
type QueueItemRecord struct {
	ID       int64  `json:"id"`
	JobID    string `json:"job_id"`
	SrcPath  string `json:"src_path"`
	TgtDir   string `json:"tgt_dir"`
	Size     int64  `json:"size"`
	Status   string `json:"status"` // PENDING, COMPLETED, FAILED, CANCELLED, SKIPPED (ErrorMsg = reason code)
	ErrorMsg string `json:"error_msg"`
}

// QueueDB manages persistent queue storage and crash recovery using pure-Go SQLite WAL mode
type QueueDB struct {
	db     *sql.DB
	dbPath string
	mu     sync.Mutex
}

// NewQueueDB creates or opens the SQLite database at dbPath with WAL mode and anti-deadlock single connection limit
func NewQueueDB(dbPath string) (*QueueDB, error) {
	if dir := filepath.Dir(dbPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return nil, fmt.Errorf("veritabanı dizini oluşturulamadı (%s): %w", dir, err)
		}
	}

	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)", filepath.ToSlash(dbPath))

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("sqlite açılamadı: %w", err)
	}

	// KİLİTLENME ÖNLEYİCİ: Single connection serialization to prevent lock contention
	db.SetMaxOpenConns(1)

	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("sqlite bağlantı testi başarısız: %w", err)
	}

	q := &QueueDB{
		db:     db,
		dbPath: dbPath,
	}

	if err := q.initSchema(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("sqlite şeması oluşturulamadı: %w", err)
	}

	return q, nil
}

// queueDBSchemaVersion is the PRAGMA user_version of the current schema.
// v0: the original tables (v2.5.x, WP1–WP7); v1 (WP4): pause/resume columns,
// worker count / speed limit, quota_usage.
const queueDBSchemaVersion = 2

// queueMigration upgrades the schema to version inside one transaction.
type queueMigration struct {
	version int
	name    string
	apply   func(tx *sql.Tx) error
}

// queueDBMigrations run in order for every version above the file's
// user_version. A package variable so tests can inject a failing step.
var queueDBMigrations = []queueMigration{
	{version: 1, name: "wp4_pause_resume_quota", apply: func(tx *sql.Tx) error {
		for _, stmt := range []string{
			`ALTER TABLE queue_jobs ADD COLUMN worker_count INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE queue_jobs ADD COLUMN max_speed_mbps INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE queue_jobs ADD COLUMN pause_reason TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE queue_jobs ADD COLUMN resume_after TEXT`,
			`CREATE TABLE IF NOT EXISTS quota_usage (
				account_id TEXT NOT NULL,
				bucket_start INTEGER NOT NULL,
				bytes INTEGER NOT NULL DEFAULT 0,
				PRIMARY KEY(account_id, bucket_start)
			)`,
		} {
			if _, err := tx.Exec(stmt); err != nil {
				return err
			}
		}
		return nil
	}},
	{version: 2, name: "relay_server_sync", apply: func(tx *sql.Tx) error {
		for _, stmt := range []string{
			`ALTER TABLE queue_jobs ADD COLUMN remote_job_id TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE queue_jobs ADD COLUMN origin_client_id TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE queue_jobs ADD COLUMN origin_client_name TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE queue_jobs ADD COLUMN is_cloud_relay INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE queue_jobs ADD COLUMN last_event_seq INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE queue_jobs ADD COLUMN relay_progress_bytes INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE queue_jobs ADD COLUMN relay_total_bytes INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE queue_jobs ADD COLUMN relay_completed_items INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE queue_jobs ADD COLUMN relay_failed_items INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE queue_jobs ADD COLUMN relay_skipped_items INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE queue_jobs ADD COLUMN relay_total_items INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE queue_jobs ADD COLUMN last_error TEXT NOT NULL DEFAULT ''`,
			`CREATE UNIQUE INDEX IF NOT EXISTS idx_queue_jobs_remote_job_id ON queue_jobs(remote_job_id) WHERE remote_job_id <> ''`,
			`CREATE TABLE IF NOT EXISTS queue_meta (
				key TEXT PRIMARY KEY,
				value TEXT NOT NULL
			)`,
		} {
			if _, err := tx.Exec(stmt); err != nil {
				return err
			}
		}
		return nil
	}},
}

// baseSchemaV0 is the original schema; migrations build on it.
const baseSchemaV0 = `
	CREATE TABLE IF NOT EXISTS queue_jobs (
		id TEXT PRIMARY KEY,
		op_type TEXT NOT NULL,
		src_kind TEXT NOT NULL,
		tgt_kind TEXT NOT NULL,
		items_json TEXT NOT NULL,
		target_dir TEXT NOT NULL,
		conflict_policy TEXT NOT NULL,
		status TEXT NOT NULL,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		priority INTEGER DEFAULT 0
	);

	CREATE TABLE IF NOT EXISTS queue_items (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		job_id TEXT NOT NULL,
		src_path TEXT NOT NULL,
		tgt_dir TEXT NOT NULL,
		size INTEGER DEFAULT 0,
		status TEXT DEFAULT 'PENDING',
		error_msg TEXT,
		FOREIGN KEY(job_id) REFERENCES queue_jobs(id) ON DELETE CASCADE
	);

	CREATE INDEX IF NOT EXISTS idx_queue_jobs_status ON queue_jobs(status, priority DESC, created_at ASC);
	CREATE INDEX IF NOT EXISTS idx_queue_items_job_id ON queue_items(job_id);
	`

// initSchema creates the base tables and migrates the file to
// queueDBSchemaVersion. An existing file older than that is first backed up
// next to itself (queue.db.v<N>-<time>.bak, VACUUM INTO: consistent, WAL
// content included). Each migration step runs in a transaction, so a failure
// leaves the file at its previous version; the error is returned and the
// caller (the app) continues without the queue.
func (q *QueueDB) initSchema() error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.db == nil {
		return nil
	}

	var version int
	if err := q.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("şema sürümü okunamadı: %w", err)
	}
	var existing int
	if err := q.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='queue_jobs'`).Scan(&existing); err != nil {
		return fmt.Errorf("şema denetlenemedi: %w", err)
	}

	latest := 0
	for _, m := range queueDBMigrations {
		if m.version > latest {
			latest = m.version
		}
	}
	if existing > 0 && version < latest && q.dbPath != "" {
		if err := q.backupLocked(version); err != nil {
			return fmt.Errorf("kuyruk veritabanı yedeklenemedi, şema güncellemesi yapılmadı: %w", err)
		}
	}

	if _, err := q.db.Exec(baseSchemaV0); err != nil {
		return err
	}
	for _, m := range queueDBMigrations {
		if m.version <= version {
			continue
		}
		tx, err := q.db.Begin()
		if err != nil {
			return err
		}
		if err := m.apply(tx); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("kuyruk veritabanı şema güncellemesi v%d (%s) başarısız: %w", m.version, m.name, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, m.version)); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		version = m.version
	}
	// A resume that was interrupted (crash) leaves its claim: undo it so the
	// job is offered again.
	if _, err := q.db.Exec(`UPDATE queue_jobs SET status = ` + resumeClaimRestore + ` WHERE status = 'RESUMING';`); err != nil {
		return err
	}
	return nil
}

// resumeClaimRestore is the status a RESUMING job goes back to: a paused job
// keeps its pause reason, anything else becomes PENDING.
const resumeClaimRestore = `CASE WHEN pause_reason <> '' THEN 'PAUSED_QUOTA' ELSE 'PENDING' END`

// backupLocked writes a consistent copy of the database before a migration.
func (q *QueueDB) backupLocked(fromVersion int) error {
	backup := fmt.Sprintf("%s.v%d-%s.bak", q.dbPath, fromVersion, time.Now().UTC().Format("20060102T150405.000000000"))
	if _, err := os.Stat(backup); err == nil {
		return fmt.Errorf("yedek dosyası zaten var: %s", backup)
	}
	_, err := q.db.Exec(`VACUUM INTO ?`, backup)
	return err
}

func parseSQLiteTime(val interface{}) time.Time {
	switch v := val.(type) {
	case time.Time:
		return v
	case string:
		for _, layout := range []string{
			time.RFC3339Nano,
			time.RFC3339,
			"2006-01-02 15:04:05.999999999-07:00",
			"2006-01-02 15:04:05.999999999",
			"2006-01-02 15:04:05",
			"2006-01-02T15:04:05Z",
			"2006-01-02T15:04:05",
		} {
			if t, err := time.Parse(layout, v); err == nil {
				return t
			}
		}
	}
	return time.Now()
}

// jobColumns is the SELECT list matching scanJob.
const jobColumns = `id, op_type, src_kind, tgt_kind, items_json, target_dir, conflict_policy, status, created_at, updated_at, priority,
	worker_count, max_speed_mbps, pause_reason, resume_after`

type rowScanner interface {
	Scan(dest ...interface{}) error
}

func scanJob(r rowScanner) (TransferJobRecord, error) {
	var j TransferJobRecord
	var rawCreated, rawUpdated interface{}
	var resumeAfter sql.NullString
	err := r.Scan(
		&j.ID,
		&j.OpType,
		&j.SrcKind,
		&j.TgtKind,
		&j.ItemsJSON,
		&j.TargetDir,
		&j.ConflictPolicy,
		&j.Status,
		&rawCreated,
		&rawUpdated,
		&j.Priority,
		&j.WorkerCount,
		&j.MaxSpeedMBps,
		&j.PauseReason,
		&resumeAfter,
	)
	if err != nil {
		return j, err
	}
	j.CreatedAt = parseSQLiteTime(rawCreated)
	j.UpdatedAt = parseSQLiteTime(rawUpdated)
	if resumeAfter.Valid && resumeAfter.String != "" {
		if t, perr := time.Parse(time.RFC3339, resumeAfter.String); perr == nil {
			t = t.UTC()
			j.ResumeAfter = &t
		}
	}
	return j, nil
}

func (q *QueueDB) queryJobsLocked(query string, args ...interface{}) ([]TransferJobRecord, error) {
	rows, err := q.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jobs []TransferJobRecord
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

// EnqueueJob inserts a new transfer job record into queue_jobs
func (q *QueueDB) EnqueueJob(job TransferJobRecord) error {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.db == nil {
		return nil
	}
	return insertJob(q.db, job)
}

type sqlExecer interface {
	Exec(query string, args ...interface{}) (sql.Result, error)
}

func insertJob(db sqlExecer, job TransferJobRecord) error {
	if job.Status == "" {
		job.Status = JobStatusPending
	}
	nowStr := time.Now().UTC().Format(time.RFC3339)
	var resumeAfter interface{}
	if job.ResumeAfter != nil && !job.ResumeAfter.IsZero() {
		resumeAfter = job.ResumeAfter.UTC().Format(time.RFC3339)
	}

	query := `
	INSERT INTO queue_jobs (id, op_type, src_kind, tgt_kind, items_json, target_dir, conflict_policy, status, created_at, updated_at, priority,
		worker_count, max_speed_mbps, pause_reason, resume_after)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);
	`
	_, err := db.Exec(query,
		job.ID,
		job.OpType,
		job.SrcKind,
		job.TgtKind,
		job.ItemsJSON,
		job.TargetDir,
		job.ConflictPolicy,
		job.Status,
		nowStr,
		nowStr,
		job.Priority,
		job.WorkerCount,
		job.MaxSpeedMBps,
		job.PauseReason,
		resumeAfter,
	)
	return err
}

// GetPendingJobs returns all jobs currently marked as PENDING ordered by priority (DESC) then created_at (ASC)
func (q *QueueDB) GetPendingJobs() ([]TransferJobRecord, error) {
	if q == nil {
		return nil, nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.db == nil {
		return nil, nil
	}
	return q.queryJobsLocked(`SELECT ` + jobColumns + ` FROM queue_jobs WHERE status = 'PENDING' AND is_cloud_relay = 0 ORDER BY priority DESC, created_at ASC;`)
}

// GetQueueJobs returns the jobs shown in the queue drawer: PENDING jobs
// first, then PAUSED_QUOTA (WP4); within each group by priority (desc),
// creation time, then resume time (no resume time last).
func (q *QueueDB) GetQueueJobs() ([]TransferJobRecord, error) {
	if q == nil {
		return nil, nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil {
		return nil, nil
	}
	return q.queryJobsLocked(`SELECT ` + jobColumns + ` FROM queue_jobs WHERE status IN ('PENDING', 'PAUSED_QUOTA')
		ORDER BY CASE status WHEN 'PAUSED_QUOTA' THEN 1 ELSE 0 END, priority DESC, created_at ASC, COALESCE(resume_after, '9999');`)
}

// GetUnfinishedJobs returns all jobs marked as PENDING, RUNNING,
// PAUSED_QUOTA or RESUMING for crash recovery / resume.
func (q *QueueDB) GetUnfinishedJobs() ([]TransferJobRecord, error) {
	if q == nil {
		return nil, nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.db == nil {
		return nil, nil
	}
	return q.queryJobsLocked(`SELECT ` + jobColumns + ` FROM queue_jobs WHERE status IN ('PENDING', 'RUNNING', 'PAUSED_QUOTA', 'RESUMING') AND is_cloud_relay = 0 ORDER BY priority DESC, created_at ASC;`)
}

// GetDuePausedJobs returns the PAUSED_QUOTA jobs whose resume time is set and
// not after now, oldest resume time first.
func (q *QueueDB) GetDuePausedJobs(now time.Time) ([]TransferJobRecord, error) {
	if q == nil {
		return nil, nil
	}
	q.mu.Lock()
	jobs, err := func() ([]TransferJobRecord, error) {
		defer q.mu.Unlock()
		if q.db == nil {
			return nil, nil
		}
		return q.queryJobsLocked(`SELECT ` + jobColumns + ` FROM queue_jobs WHERE status = 'PAUSED_QUOTA' AND is_cloud_relay = 0 AND resume_after IS NOT NULL AND resume_after <> '';`)
	}()
	if err != nil {
		return nil, err
	}
	var due []TransferJobRecord
	for _, j := range jobs {
		if j.ResumeAfter != nil && !j.ResumeAfter.After(now) {
			due = append(due, j)
		}
	}
	sort.SliceStable(due, func(a, b int) bool { return due[a].ResumeAfter.Before(*due[b].ResumeAfter) })
	return due, nil
}

// IsScheduledPause reports whether j is PAUSED_QUOTA with a resume time
// still in the future (it must not be resumed or cleared with the recovered
// jobs; the resume watcher offers it when it is due).
func (j TransferJobRecord) IsScheduledPause(now time.Time) bool {
	return j.Status == JobStatusPausedQuota && j.ResumeAfter != nil && j.ResumeAfter.After(now)
}

// GetJob retrieves a specific job record by its ID
func (q *QueueDB) GetJob(jobID string) (*TransferJobRecord, error) {
	if q == nil {
		return nil, nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.db == nil {
		return nil, nil
	}

	j, err := scanJob(q.db.QueryRow(`SELECT `+jobColumns+` FROM queue_jobs WHERE id = ?;`, jobID))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &j, nil
}

// UpdateJobStatus updates the status and updated_at timestamp of a job. Any
// status other than PAUSED_QUOTA clears the pause fields.
func (q *QueueDB) UpdateJobStatus(jobID string, status string) error {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.db == nil {
		return nil
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	query := `UPDATE queue_jobs SET status = ?, updated_at = ?,
		pause_reason = CASE WHEN ? = 'PAUSED_QUOTA' THEN pause_reason ELSE '' END,
		resume_after = CASE WHEN ? = 'PAUSED_QUOTA' THEN resume_after ELSE NULL END
		WHERE id = ?;`
	_, err := q.db.Exec(query, status, nowStr, status, status, jobID)
	return err
}

// UpdateJobPause marks a job PAUSED_QUOTA with its reason (halt code) and the
// time it may be offered to resume (zero: manual resume only).
func (q *QueueDB) UpdateJobPause(jobID string, reason string, resumeAfter time.Time) error {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil {
		return nil
	}
	var ra interface{}
	if !resumeAfter.IsZero() {
		ra = resumeAfter.UTC().Format(time.RFC3339)
	}
	nowStr := time.Now().UTC().Format(time.RFC3339)
	_, err := q.db.Exec(`UPDATE queue_jobs SET status = 'PAUSED_QUOTA', pause_reason = ?, resume_after = ?, updated_at = ? WHERE id = ?;`,
		reason, ra, nowStr, jobID)
	return err
}

// UpdateJobPriority updates the priority and updated_at timestamp of a job
func (q *QueueDB) UpdateJobPriority(jobID string, priority int) error {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.db == nil {
		return nil
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	query := `UPDATE queue_jobs SET priority = ?, updated_at = ? WHERE id = ?;`
	_, err := q.db.Exec(query, priority, nowStr, jobID)
	return err
}

// DeleteJob removes a job from queue_jobs (and cascades to queue_items)
func (q *QueueDB) DeleteJob(jobID string) error {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.db == nil {
		return nil
	}

	query := `DELETE FROM queue_jobs WHERE id = ?;`
	_, err := q.db.Exec(query, jobID)
	return err
}

// ClearAllJobs clears all jobs and items, except the jobs in keep (running or
// queued ones), jobs being resumed and their lineages.
func (q *QueueDB) ClearAllJobs(keep ...string) error {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.db == nil {
		return nil
	}
	return q.clearExceptLocked(keep)
}

// clearExceptLocked deletes every job except those in keep, the RESUMING ones
// and all members of their lineages: a living job must not lose the files its
// lineage wrote. Unfinished jobs kept only for that are CANCELLED.
func (q *QueueDB) clearExceptLocked(keep []string) error {
	tx, err := q.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	ids := func(query string, args ...interface{}) ([]string, error) {
		rows, err := tx.Query(query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			out = append(out, id)
		}
		return out, rows.Err()
	}
	resuming, err := ids(`SELECT id FROM queue_jobs WHERE status = 'RESUMING';`)
	if err != nil {
		return err
	}
	living := map[string]bool{}
	for _, id := range append(resuming, keep...) {
		living[id] = true
	}
	kept := map[string]bool{}
	for id := range living {
		root, err := lineageRootOf(tx, id)
		if err != nil {
			return err
		}
		members, err := ids(`SELECT job_id FROM queue_items WHERE status = 'LINEAGE' AND error_msg = ?;`, root)
		if err != nil {
			return err
		}
		for _, m := range append(members, root, id) {
			kept[m] = true
		}
	}

	var where string
	args := []interface{}{}
	for id := range kept {
		args = append(args, id)
	}
	if len(args) > 0 {
		where = ` NOT IN (` + strings.TrimSuffix(strings.Repeat("?,", len(args)), ",") + `)`
	}
	if where == "" {
		if _, err := tx.Exec(`DELETE FROM queue_items;`); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM queue_jobs;`); err != nil {
			return err
		}
		return tx.Commit()
	}
	if _, err := tx.Exec(`DELETE FROM queue_items WHERE job_id`+where+`;`, args...); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM queue_jobs WHERE id`+where+`;`, args...); err != nil {
		return err
	}
	for id := range kept {
		if living[id] {
			continue
		}
		if _, err := tx.Exec(`UPDATE queue_jobs SET status = 'CANCELLED' WHERE id = ? AND status IN ('PENDING', 'RUNNING', 'PAUSED_QUOTA');`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RecordItem logs an individual file transfer item and its status/error
func (q *QueueDB) RecordItem(jobID string, srcPath, tgtDir string, size int64, status string, errMsg string) error {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.db == nil {
		return nil
	}

	if status == "" {
		status = "PENDING"
	}

	query := `
	INSERT INTO queue_items (job_id, src_path, tgt_dir, size, status, error_msg)
	VALUES (?, ?, ?, ?, ?, ?);
	`
	_, err := q.db.Exec(query, jobID, srcPath, tgtDir, size, status, errMsg)
	return err
}

// GetFailedItems returns all failed items for a specific job, or all failed items if jobID is empty.
// SKIPPED items (left untouched on purpose: diff list re-verification or a
// move onto itself; error_msg = reason code) are listed too, for display:
// RetryFailedItems never retries them.
func (q *QueueDB) GetFailedItems(jobID string) ([]QueueItemRecord, error) {
	if q == nil {
		return nil, nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.db == nil {
		return nil, nil
	}

	var rows *sql.Rows
	var err error
	if jobID != "" {
		query := `
		SELECT id, job_id, src_path, tgt_dir, size, status, COALESCE(error_msg, '')
		FROM queue_items
		WHERE job_id = ? AND status IN ('FAILED', 'SKIPPED')
		ORDER BY id ASC;
		`
		rows, err = q.db.Query(query, jobID)
	} else {
		query := `
		SELECT id, job_id, src_path, tgt_dir, size, status, COALESCE(error_msg, '')
		FROM queue_items
		WHERE status IN ('FAILED', 'SKIPPED')
		ORDER BY id ASC;
		`
		rows, err = q.db.Query(query)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []QueueItemRecord
	for rows.Next() {
		var it QueueItemRecord
		err := rows.Scan(
			&it.ID,
			&it.JobID,
			&it.SrcPath,
			&it.TgtDir,
			&it.Size,
			&it.Status,
			&it.ErrorMsg,
		)
		if err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

// Claims are shared by a job lineage: a job, its retries and the resumed
// records that replace them. Every member but an original job carries one
// LINEAGE row whose error_msg is the root job ID (only an identifier: that job
// record may be gone).
const (
	// queueItemStatusClaimed marks a row recording that the job is about to
	// write (or keeps as its copy) a file: tgt_dir + error_msg (encodeClaim)
	// for src_path. It is stored before anything can delete the source. An
	// empty src_path: a remote job may still be writing that file.
	queueItemStatusClaimed = "CLAIMED"
	queueItemStatusLineage = "LINEAGE"
)

var errQueueClosed = errors.New("kuyruk veritabanı kapalı")

// insertClaim records a claim; unlike RecordItem a closed database is an error.
func (q *QueueDB) insertClaim(jobID, srcPath, tgtDir string, size int64, value string) (int64, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil {
		return 0, errQueueClosed
	}
	res, err := q.db.Exec(`INSERT INTO queue_items (job_id, src_path, tgt_dir, size, status, error_msg) VALUES (?, ?, ?, ?, ?, ?);`,
		jobID, srcPath, tgtDir, size, queueItemStatusClaimed, value)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (q *QueueDB) deleteItem(id int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil {
		return errQueueClosed
	}
	_, err := q.db.Exec(`DELETE FROM queue_items WHERE id = ?;`, id)
	return err
}

// EnqueueLineageJob records a job and its place in the lineage of root in one
// transaction.
func (q *QueueDB) EnqueueLineageJob(job TransferJobRecord, root string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil {
		return errQueueClosed
	}
	tx, err := q.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := insertJob(tx, job); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO queue_items (job_id, src_path, tgt_dir, size, status, error_msg) VALUES (?, '', '', 0, ?, ?);`,
		job.ID, queueItemStatusLineage, root); err != nil {
		return err
	}
	return tx.Commit()
}

type sqlQueryer interface {
	QueryRow(query string, args ...interface{}) *sql.Row
}

func lineageRootOf(db sqlQueryer, jobID string) (string, error) {
	var root string
	err := db.QueryRow(`SELECT error_msg FROM queue_items WHERE job_id = ? AND status = 'LINEAGE' LIMIT 1;`, jobID).Scan(&root)
	if errors.Is(err, sql.ErrNoRows) {
		return jobID, nil
	}
	return root, err
}

func (q *QueueDB) lineageRoot(jobID string) (string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil {
		return "", errQueueClosed
	}
	return lineageRootOf(q.db, jobID)
}

// lineageItems returns the CLAIMED, COMPLETED and FAILED rows of every job in
// jobID's lineage.
func (q *QueueDB) lineageItems(jobID string) ([]QueueItemRecord, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil {
		return nil, errQueueClosed
	}
	root, err := lineageRootOf(q.db, jobID)
	if err != nil {
		return nil, err
	}
	rows, err := q.db.Query(`SELECT job_id, src_path, tgt_dir, size, status, COALESCE(error_msg, '') FROM queue_items
		WHERE status IN ('CLAIMED', 'COMPLETED', 'FAILED')
		AND (job_id = ? OR job_id IN (SELECT job_id FROM queue_items WHERE status = 'LINEAGE' AND error_msg = ?))
		ORDER BY id ASC;`, root, root)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []QueueItemRecord
	for rows.Next() {
		var it QueueItemRecord
		if err := rows.Scan(&it.JobID, &it.SrcPath, &it.TgtDir, &it.Size, &it.Status, &it.ErrorMsg); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// GetCompletedItemPaths returns the distinct source paths recorded as
// COMPLETED for jobID. Used to resume a halted job without redoing the files
// it already transferred.
func (q *QueueDB) GetCompletedItemPaths(jobID string) (map[string]struct{}, error) {
	out := make(map[string]struct{})
	if q == nil || jobID == "" {
		return out, nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil {
		return out, nil
	}
	rows, err := q.db.Query(`SELECT DISTINCT src_path FROM queue_items WHERE job_id = ? AND status = 'COMPLETED';`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out[p] = struct{}{}
	}
	return out, rows.Err()
}

// GetCompletedItemSizes returns the recorded size of every source path
// recorded COMPLETED for jobID (a resumed diff folder move uses them to
// check the folder against its snapshot, the moved files included).
func (q *QueueDB) GetCompletedItemSizes(jobID string) (map[string]int64, error) {
	out := make(map[string]int64)
	if q == nil || jobID == "" {
		return out, nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil {
		return out, nil
	}
	rows, err := q.db.Query(`SELECT src_path, MAX(size) FROM queue_items WHERE job_id = ? AND status = 'COMPLETED' GROUP BY src_path;`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		var size int64
		if err := rows.Scan(&p, &size); err != nil {
			return nil, err
		}
		out[p] = size
	}
	return out, rows.Err()
}

// ClaimJobForResume atomically moves jobID from one of the from statuses to
// RESUMING. Exactly one concurrent caller gets true.
func (q *QueueDB) ClaimJobForResume(jobID string, from []string) (bool, error) {
	if q == nil {
		return false, nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil || len(from) == 0 {
		return false, nil
	}
	args := []interface{}{time.Now().UTC().Format(time.RFC3339), jobID}
	for _, st := range from {
		args = append(args, st)
	}
	res, err := q.db.Exec(`UPDATE queue_jobs SET status = 'RESUMING', updated_at = ? WHERE id = ? AND status IN (`+
		strings.TrimSuffix(strings.Repeat("?,", len(from)), ",")+`);`, args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// ReleaseResumeClaim gives a claimed (RESUMING) job back: PAUSED_QUOTA when
// it was paused, PENDING otherwise.
func (q *QueueDB) ReleaseResumeClaim(jobID string) error {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil {
		return nil
	}
	_, err := q.db.Exec(`UPDATE queue_jobs SET status = `+resumeClaimRestore+` WHERE id = ? AND status = 'RESUMING';`, jobID)
	return err
}

// ReplaceJobForResume inserts rec (the resumed job) and, in the same
// transaction, moves the COMPLETED, CLAIMED and LINEAGE items of oldID to it and deletes oldID
// with its other items. The completed set is therefore never lost: not when
// the new job pauses again before reaching those files, not on a crash.
func (q *QueueDB) ReplaceJobForResume(oldID string, rec TransferJobRecord) error {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil {
		return nil
	}
	if rec.Status == "" {
		rec.Status = JobStatusPending
	}
	nowStr := time.Now().UTC().Format(time.RFC3339)
	tx, err := q.db.Begin()
	if err != nil {
		return err
	}
	root, err := lineageRootOf(tx, oldID)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	stmts := []struct {
		q    string
		args []interface{}
	}{
		{`INSERT INTO queue_jobs (id, op_type, src_kind, tgt_kind, items_json, target_dir, conflict_policy, status, created_at, updated_at, priority,
			worker_count, max_speed_mbps, pause_reason, resume_after) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', NULL);`,
			[]interface{}{rec.ID, rec.OpType, rec.SrcKind, rec.TgtKind, rec.ItemsJSON, rec.TargetDir, rec.ConflictPolicy, rec.Status,
				nowStr, nowStr, rec.Priority, rec.WorkerCount, rec.MaxSpeedMBps}},
		{`UPDATE queue_items SET job_id = ? WHERE job_id = ? AND status IN ('COMPLETED', 'CLAIMED', 'LINEAGE');`, []interface{}{rec.ID, oldID}},
		{`INSERT INTO queue_items (job_id, src_path, tgt_dir, size, status, error_msg) SELECT ?, '', '', 0, 'LINEAGE', ?
			WHERE NOT EXISTS (SELECT 1 FROM queue_items WHERE job_id = ? AND status = 'LINEAGE');`, []interface{}{rec.ID, root, rec.ID}},
		{`DELETE FROM queue_items WHERE job_id = ?;`, []interface{}{oldID}},
		{`DELETE FROM queue_jobs WHERE id = ?;`, []interface{}{oldID}},
	}
	for _, st := range stmts {
		if _, err := tx.Exec(st.q, st.args...); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// ClearJobsExceptScheduled is ClearAllJobs that also keeps the PAUSED_QUOTA
// jobs whose resume time is still in the future: clearing the recovered jobs
// at startup must not drop a pause the user has not been asked about yet.
func (q *QueueDB) ClearJobsExceptScheduled(now time.Time, keep ...string) error {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil {
		return nil
	}
	jobs, err := q.queryJobsLocked(`SELECT ` + jobColumns + ` FROM queue_jobs WHERE status = 'PAUSED_QUOTA';`)
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if j.IsScheduledPause(now) {
			keep = append(keep, j.ID)
		}
	}
	return q.clearExceptLocked(keep)
}

// AddUploadUsage adds bytes to the daily upload counter bucket of account
// (gdrive.UsageStore, WP4).
func (q *QueueDB) AddUploadUsage(account string, bucketStart time.Time, bytes int64) error {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil {
		return nil
	}
	_, err := q.db.Exec(`INSERT INTO quota_usage (account_id, bucket_start, bytes) VALUES (?, ?, ?)
		ON CONFLICT(account_id, bucket_start) DO UPDATE SET bytes = bytes + excluded.bytes;`,
		account, bucketStart.Unix(), bytes)
	return err
}

// LoadUploadUsage returns the counter buckets of account starting at or
// after since (gdrive.UsageStore, WP4). Buckets older than two windows are
// pruned on the way.
func (q *QueueDB) LoadUploadUsage(account string, since time.Time) ([]gdrive.UsageBucket, error) {
	if q == nil {
		return nil, nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.db == nil {
		return nil, nil
	}
	_, _ = q.db.Exec(`DELETE FROM quota_usage WHERE bucket_start < ?;`, since.Add(-gdrive.UsageWindow).Unix())
	rows, err := q.db.Query(`SELECT bucket_start, bytes FROM quota_usage WHERE account_id = ? AND bucket_start >= ? ORDER BY bucket_start;`,
		account, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []gdrive.UsageBucket
	for rows.Next() {
		var start, b int64
		if err := rows.Scan(&start, &b); err != nil {
			return nil, err
		}
		out = append(out, gdrive.UsageBucket{Start: time.Unix(start, 0).UTC(), Bytes: b})
	}
	return out, rows.Err()
}

// Checkpoint executes PRAGMA wal_checkpoint(TRUNCATE) to commit WAL to the database file
func (q *QueueDB) Checkpoint() error {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.db == nil {
		return nil
	}
	_, err := q.db.Exec("PRAGMA wal_checkpoint(TRUNCATE);")
	return err
}

// Close closes the underlying SQLite database connection
func (q *QueueDB) Close() error {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.db != nil {
		err := q.db.Close()
		q.db = nil
		return err
	}
	return nil
}
