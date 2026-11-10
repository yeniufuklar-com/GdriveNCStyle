package ncommander

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// QueueItemDetail represents an individual item in a transfer job with path, display name, and folder indicator
type QueueItemDetail struct {
	Path  string `json:"path"`
	Name  string `json:"name"`
	IsDir bool   `json:"is_dir"`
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

// TransferJobRecord represents a queued or processed transfer job in SQLite
type TransferJobRecord struct {
	ID             string    `json:"id"`
	OpType         string    `json:"op_type"`
	SrcKind        string    `json:"src_kind"`
	TgtKind        string    `json:"tgt_kind"`
	ItemsJSON      string    `json:"items_json"`
	TargetDir      string    `json:"target_dir"`
	ConflictPolicy string    `json:"conflict_policy"`
	Status         string    `json:"status"` // PENDING, RUNNING, COMPLETED, FAILED, CANCELLED
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	Priority       int       `json:"priority"`
}

// QueueItemRecord represents an individual file or directory item processed within a transfer job
type QueueItemRecord struct {
	ID       int64  `json:"id"`
	JobID    string `json:"job_id"`
	SrcPath  string `json:"src_path"`
	TgtDir   string `json:"tgt_dir"`
	Size     int64  `json:"size"`
	Status   string `json:"status"` // PENDING, COMPLETED, FAILED, CANCELLED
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

func (q *QueueDB) initSchema() error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.db == nil {
		return nil
	}

	schema := `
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
	_, err := q.db.Exec(schema)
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

	if job.Status == "" {
		job.Status = "PENDING"
	}
	nowStr := time.Now().UTC().Format(time.RFC3339)

	query := `
	INSERT INTO queue_jobs (id, op_type, src_kind, tgt_kind, items_json, target_dir, conflict_policy, status, created_at, updated_at, priority)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);
	`
	_, err := q.db.Exec(query,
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

	query := `
	SELECT id, op_type, src_kind, tgt_kind, items_json, target_dir, conflict_policy, status, created_at, updated_at, priority
	FROM queue_jobs
	WHERE status = 'PENDING'
	ORDER BY priority DESC, created_at ASC;
	`
	rows, err := q.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var jobs []TransferJobRecord
	for rows.Next() {
		var j TransferJobRecord
		var rawCreated, rawUpdated interface{}
		err := rows.Scan(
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
		)
		if err != nil {
			return nil, err
		}
		j.CreatedAt = parseSQLiteTime(rawCreated)
		j.UpdatedAt = parseSQLiteTime(rawUpdated)
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

// GetUnfinishedJobs returns all jobs marked as PENDING or RUNNING for crash recovery
func (q *QueueDB) GetUnfinishedJobs() ([]TransferJobRecord, error) {
	if q == nil {
		return nil, nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.db == nil {
		return nil, nil
	}

	query := `
	SELECT id, op_type, src_kind, tgt_kind, items_json, target_dir, conflict_policy, status, created_at, updated_at, priority
	FROM queue_jobs
	WHERE status IN ('PENDING', 'RUNNING')
	ORDER BY priority DESC, created_at ASC;
	`
	rows, err := q.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var jobs []TransferJobRecord
	for rows.Next() {
		var j TransferJobRecord
		var rawCreated, rawUpdated interface{}
		err := rows.Scan(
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
		)
		if err != nil {
			return nil, err
		}
		j.CreatedAt = parseSQLiteTime(rawCreated)
		j.UpdatedAt = parseSQLiteTime(rawUpdated)
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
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

	query := `
	SELECT id, op_type, src_kind, tgt_kind, items_json, target_dir, conflict_policy, status, created_at, updated_at, priority
	FROM queue_jobs
	WHERE id = ?;
	`
	row := q.db.QueryRow(query, jobID)
	var j TransferJobRecord
	var rawCreated, rawUpdated interface{}
	err := row.Scan(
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
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	j.CreatedAt = parseSQLiteTime(rawCreated)
	j.UpdatedAt = parseSQLiteTime(rawUpdated)
	return &j, nil
}

// UpdateJobStatus updates the status and updated_at timestamp of a job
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
	query := `UPDATE queue_jobs SET status = ?, updated_at = ? WHERE id = ?;`
	_, err := q.db.Exec(query, status, nowStr, jobID)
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

// ClearAllJobs clears all jobs and items from the database
func (q *QueueDB) ClearAllJobs() error {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.db == nil {
		return nil
	}

	if _, err := q.db.Exec(`DELETE FROM queue_items;`); err != nil {
		return err
	}
	_, err := q.db.Exec(`DELETE FROM queue_jobs;`)
	return err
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

// GetFailedItems returns all failed items for a specific job, or all failed items if jobID is empty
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
		WHERE job_id = ? AND status = 'FAILED'
		ORDER BY id ASC;
		`
		rows, err = q.db.Query(query, jobID)
	} else {
		query := `
		SELECT id, job_id, src_path, tgt_dir, size, status, COALESCE(error_msg, '')
		FROM queue_items
		WHERE status = 'FAILED'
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
