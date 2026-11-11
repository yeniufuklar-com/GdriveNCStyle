package ncommander

// WP4: queue.db schema migration (PRAGMA user_version). An old (pre-WP4)
// queue.db must open, keep its data, be backed up before it is migrated, and
// gain the new columns/status/table. A failed migration leaves the file as it
// was (and the app opens without the queue).

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// legacySchemaV0 is the queue.db schema of v2.5.x / WP1–WP7 (no user_version).
const legacySchemaV0 = `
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

// writeLegacyQueueDB creates a pre-WP4 queue.db with two jobs and three items.
func writeLegacyQueueDB(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(legacySchemaV0); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO queue_jobs (id, op_type, src_kind, tgt_kind, items_json, target_dir, conflict_policy, status, created_at, updated_at, priority)
		 VALUES ('old_pending', 'copy', 'local', 'gdrive:acc1', '["/a"]', '/dst', 'keep_both', 'PENDING', '2026-11-01T10:00:00Z', '2026-11-01T10:00:00Z', 3)`,
		`INSERT INTO queue_jobs (id, op_type, src_kind, tgt_kind, items_json, target_dir, conflict_policy, status, created_at, updated_at, priority)
		 VALUES ('old_done', 'move', 'gdrive', 'local', '["/b"]', '/x', 'overwrite', 'COMPLETED', '2026-11-01T09:00:00Z', '2026-11-01T09:30:00Z', 0)`,
		`INSERT INTO queue_items (job_id, src_path, tgt_dir, size, status, error_msg) VALUES ('old_pending', '/a/1', '/dst/a', 10, 'COMPLETED', NULL)`,
		`INSERT INTO queue_items (job_id, src_path, tgt_dir, size, status, error_msg) VALUES ('old_pending', '/a/2', '/dst/a', 20, 'FAILED', 'boom')`,
		`INSERT INTO queue_items (job_id, src_path, tgt_dir, size, status, error_msg) VALUES ('old_done', '/b/1', '/x/b', 30, 'COMPLETED', '')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	// Leave data in the WAL on purpose (no checkpoint): the backup must still
	// contain it.
}

func userVersion(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestQueueDBMigration_LegacyFileOpensKeepsDataAndBacksUp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "queue.db")
	writeLegacyQueueDB(t, path)

	q, err := NewQueueDB(path)
	if err != nil {
		t.Fatalf("legacy queue.db must open: %v", err)
	}
	// Data preserved.
	jobs, err := q.GetUnfinishedJobs()
	if err != nil || len(jobs) != 1 || jobs[0].ID != "old_pending" {
		t.Fatalf("unfinished after migration = %v (%v), want old_pending", jobs, err)
	}
	j := jobs[0]
	if j.ConflictPolicy != "keep_both" || j.TgtKind != "gdrive:acc1" || j.Priority != 3 || j.ItemsJSON != `["/a"]` {
		t.Fatalf("job fields changed by the migration: %+v", j)
	}
	if j.WorkerCount != 0 || j.MaxSpeedMBps != 0 || j.ResumeAfter != nil || j.PauseReason != "" {
		t.Fatalf("new columns must default to empty for old rows: %+v", j)
	}
	done, _ := q.GetJob("old_done")
	if done == nil || done.Status != "COMPLETED" || done.OpType != "move" {
		t.Fatalf("completed job lost: %+v", done)
	}
	completed, _ := q.GetCompletedItemPaths("old_pending")
	if _, ok := completed["/a/1"]; !ok || len(completed) != 1 {
		t.Fatalf("items lost: %v", completed)
	}
	failed, _ := q.GetFailedItems("old_pending")
	if len(failed) != 1 || failed[0].ErrorMsg != "boom" {
		t.Fatalf("failed items lost: %v", failed)
	}

	// New status + columns work on the migrated file.
	ra := time.Date(2026, 11, 12, 8, 30, 0, 0, time.UTC)
	if err := q.UpdateJobPause("old_pending", "daily_limit", ra); err != nil {
		t.Fatal(err)
	}
	if err := q.AddUploadUsage("acc1", ra.Truncate(time.Hour), 42); err != nil {
		t.Fatalf("quota_usage table must exist after migration: %v", err)
	}
	_ = q.Close()

	if v := userVersion(t, path); v != queueDBSchemaVersion {
		t.Fatalf("user_version = %d, want %d", v, queueDBSchemaVersion)
	}

	// Backup of the pre-migration file (with the WAL content) exists and is
	// still the old schema.
	backups, _ := filepath.Glob(filepath.Join(dir, "queue.db.v0-*.bak"))
	if len(backups) != 1 {
		t.Fatalf("backups = %v, want exactly one queue.db.v0-*.bak", backups)
	}
	bdb, err := sql.Open("sqlite", "file:"+filepath.ToSlash(backups[0]))
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := bdb.QueryRow(`SELECT COUNT(*) FROM queue_jobs`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("backup jobs = %d (%v), want 2", n, err)
	}
	if _, err := bdb.Exec(`SELECT resume_after FROM queue_jobs`); err == nil {
		t.Fatalf("backup must be the pre-migration schema")
	}
	_ = bdb.Close()

	// Reopen: no second migration / backup, the paused state survives.
	q2, err := NewQueueDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer q2.Close()
	rec, _ := q2.GetJob("old_pending")
	if rec == nil || rec.Status != JobStatusPausedQuota || rec.PauseReason != "daily_limit" || rec.ResumeAfter == nil || !rec.ResumeAfter.Equal(ra) {
		t.Fatalf("paused state after reopen = %+v", rec)
	}
	if backups2, _ := filepath.Glob(filepath.Join(dir, "*.bak")); len(backups2) != 1 {
		t.Fatalf("reopening a migrated file must not back it up again: %v", backups2)
	}
}

func TestQueueDBMigration_FreshFileNoBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "queue.db")
	q, err := NewQueueDB(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := q.EnqueueJob(TransferJobRecord{ID: "j", OpType: "copy", SrcKind: "local", TgtKind: "local",
		ItemsJSON: "[]", TargetDir: "/", ConflictPolicy: "skip", WorkerCount: 9, MaxSpeedMBps: 12}); err != nil {
		t.Fatal(err)
	}
	rec, _ := q.GetJob("j")
	if rec == nil || rec.WorkerCount != 9 || rec.MaxSpeedMBps != 12 {
		t.Fatalf("worker count / speed limit not stored: %+v", rec)
	}
	_ = q.Close()
	if v := userVersion(t, path); v != queueDBSchemaVersion {
		t.Fatalf("user_version = %d", v)
	}
	if b, _ := filepath.Glob(filepath.Join(dir, "*.bak")); len(b) != 0 {
		t.Fatalf("a new file needs no backup: %v", b)
	}
}

func TestQueueDBMigration_FailureLeavesFileUsable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "queue.db")
	writeLegacyQueueDB(t, path)

	orig := queueDBMigrations
	queueDBMigrations = append(append([]queueMigration(nil), orig...), queueMigration{
		version: queueDBSchemaVersion + 1,
		name:    "broken",
		apply: func(tx *sql.Tx) error {
			if _, err := tx.Exec(`ALTER TABLE queue_jobs ADD COLUMN half_done TEXT`); err != nil {
				return err
			}
			return errors.New("injected migration failure")
		},
	})
	_, err := NewQueueDB(path)
	queueDBMigrations = orig
	if err == nil || !strings.Contains(err.Error(), "injected migration failure") {
		t.Fatalf("failed migration must be reported, got %v", err)
	}
	// The broken step was rolled back; the file opens with the real migrations
	// and the data is intact.
	q, err := NewQueueDB(path)
	if err != nil {
		t.Fatalf("file unusable after a failed migration: %v", err)
	}
	defer q.Close()
	if _, err := q.db.Exec(`SELECT half_done FROM queue_jobs`); err == nil {
		t.Fatalf("partial DDL of the failed step was not rolled back")
	}
	jobs, _ := q.GetUnfinishedJobs()
	if len(jobs) != 1 || jobs[0].ID != "old_pending" {
		t.Fatalf("data after failed migration = %v", jobs)
	}

	// The manager (and so the app) survives a queue.db that cannot be opened.
	m := NewManager(nil, nil, nil)
	bad := filepath.Join(dir, "not_a_db")
	if err := os.WriteFile(bad, []byte("this is not sqlite"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.InitQueueDB(bad); err == nil {
		t.Fatalf("garbage file must fail InitQueueDB")
	}
	if m.GetQueueDB() != nil {
		t.Fatalf("no queue DB must be attached after a failure")
	}
	if jobs, err := m.GetUnfinishedJobs(); err != nil || len(jobs) != 0 {
		t.Fatalf("manager without queue DB: %v %v", jobs, err)
	}
}

func TestQueueDB_StatusTransitionsAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.db")
	q, err := NewQueueDB(path)
	if err != nil {
		t.Fatal(err)
	}
	add := func(id string) {
		if err := q.EnqueueJob(TransferJobRecord{ID: id, OpType: "copy", SrcKind: "local", TgtKind: "gdrive",
			ItemsJSON: `["/s"]`, TargetDir: "/", ConflictPolicy: "smart_skip", WorkerCount: 5, MaxSpeedMBps: 7}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	add("pending")
	add("daily")
	add("full")
	add("later")
	_ = q.UpdateJobStatus("daily", JobStatusRunning)
	if err := q.UpdateJobPause("daily", "daily_limit", now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := q.UpdateJobPause("full", "storage_full", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := q.UpdateJobPause("later", "daily_limit", now.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}

	unfinished, _ := q.GetUnfinishedJobs()
	if len(unfinished) != 4 {
		t.Fatalf("PAUSED_QUOTA must be unfinished: %v", unfinished)
	}
	due, _ := q.GetDuePausedJobs(now)
	if len(due) != 1 || due[0].ID != "daily" {
		t.Fatalf("due paused jobs = %v, want [daily] (storage_full has no time, later not due)", due)
	}
	waiting, _ := q.GetQueueJobs()
	if len(waiting) != 4 || waiting[0].ID != "pending" || waiting[len(waiting)-1].Status != JobStatusPausedQuota {
		t.Fatalf("drawer list = %v, want pending first then the paused jobs", ids(waiting))
	}
	// A paused job that is resumed goes back to PENDING and forgets its pause.
	if err := q.UpdateJobStatus("full", JobStatusPending); err != nil {
		t.Fatal(err)
	}
	if rec, _ := q.GetJob("full"); rec.PauseReason != "" || rec.ResumeAfter != nil {
		t.Fatalf("leaving PAUSED_QUOTA must clear the pause fields: %+v", rec)
	}
	_ = q.Checkpoint()
	_ = q.Close()

	// Close & reopen: everything persisted.
	q2, err := NewQueueDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer q2.Close()
	rec, _ := q2.GetJob("later")
	if rec == nil || rec.Status != JobStatusPausedQuota || rec.ResumeAfter == nil || !rec.ResumeAfter.Equal(now.Add(3*time.Hour)) ||
		rec.WorkerCount != 5 || rec.MaxSpeedMBps != 7 || rec.PauseReason != "daily_limit" {
		t.Fatalf("paused job after reopen = %+v", rec)
	}
	due2, _ := q2.GetDuePausedJobs(now.Add(3 * time.Hour))
	if got := ids(due2); got != "daily,later" {
		t.Fatalf("due after 3h = %s", got)
	}
	// Keep scheduled (not yet due) paused jobs when the user clears the
	// recovered ones.
	if err := q2.ClearJobsExceptScheduled(now); err != nil {
		t.Fatal(err)
	}
	left, _ := q2.GetUnfinishedJobs()
	if got := ids(left); got != "later" {
		t.Fatalf("after clear = %s, want only the not-yet-due paused job", got)
	}
}

func ids(jobs []TransferJobRecord) string {
	var s []string
	for _, j := range jobs {
		s = append(s, j.ID)
	}
	return strings.Join(s, ",")
}
