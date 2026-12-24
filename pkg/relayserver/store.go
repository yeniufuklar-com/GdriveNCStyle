package relayserver

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

const (
	metaSchemaVersion     = "schema_version"
	metaSupervisorHash    = "supervisor_password_hash"
	metaSupervisorVersion = "supervisor_password_version"
	currentSchemaVersion  = "1"
)

var (
	// ErrNotFound is returned when a job or item does not exist.
	ErrNotFound = errors.New("not_found")
	// ErrInvalidState is returned when a requested transition is illegal for the current job status.
	ErrInvalidState = errors.New("invalid_state")
	// ErrCredentialsMissing is returned when a job cannot run because its credential envelope was shredded or expired.
	ErrCredentialsMissing = errors.New("credentials_missing")
)

// Store wraps the SQLite database backing gdrivetools-relay.
type Store struct {
	db      *sql.DB
	mu      sync.Mutex
	onEvent func(RelayEvent)
}

// OpenStore opens (or creates) relay_queue.db inside dataDir and runs migrations.
func OpenStore(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, fmt.Errorf("veritabanı dizini oluşturulamadı: %w", err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("SQLite açılamadı: %w", err)
	}
	db.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA busy_timeout=5000;",
		"PRAGMA foreign_keys=ON;",
		"PRAGMA synchronous=FULL;", // a write record must be durable before a source delete
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("SQLite PRAGMA hatası (%s): %w", p, err)
		}
	}

	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// SetEventListener registers a callback invoked after an event is persisted.
func (s *Store) SetEventListener(fn func(RelayEvent)) {
	s.mu.Lock()
	s.onEvent = fn
	s.mu.Unlock()
}

func (s *Store) emitEvent(ev RelayEvent) {
	s.mu.Lock()
	fn := s.onEvent
	s.mu.Unlock()
	if fn != nil {
		fn(ev)
	}
}

// Close closes the underlying SQLite handle.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS relay_meta (
			key   TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS relay_clients (
			client_id    TEXT PRIMARY KEY,
			client_name  TEXT NOT NULL DEFAULT '',
			last_seen_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS relay_jobs (
			id                TEXT PRIMARY KEY,
			idempotency_key   TEXT NOT NULL DEFAULT '',
			client_id         TEXT NOT NULL,
			client_name       TEXT NOT NULL DEFAULT '',
			op_type           TEXT NOT NULL,
			conflict_policy   TEXT NOT NULL,
			priority          INTEGER NOT NULL DEFAULT 0,
			status            TEXT NOT NULL,
			scan_mode         TEXT NOT NULL,
			roots_json        TEXT NOT NULL DEFAULT '[]',
			target_dir        TEXT NOT NULL DEFAULT '',
			source_label      TEXT NOT NULL DEFAULT '',
			target_label      TEXT NOT NULL DEFAULT '',
			host_key          TEXT NOT NULL DEFAULT '',
			drive_account_key TEXT NOT NULL DEFAULT '',
			cred_envelope_enc BLOB,
			cred_expires_at   TEXT,
			cred_expired      INTEGER NOT NULL DEFAULT 0,
			total_items       INTEGER NOT NULL DEFAULT 0,
			completed_items   INTEGER NOT NULL DEFAULT 0,
			skipped_items     INTEGER NOT NULL DEFAULT 0,
			failed_items      INTEGER NOT NULL DEFAULT 0,
			total_bytes       INTEGER NOT NULL DEFAULT 0,
			transferred_bytes INTEGER NOT NULL DEFAULT 0,
			pause_reason      TEXT NOT NULL DEFAULT '',
			resume_after      TEXT,
			last_error        TEXT NOT NULL DEFAULT '',
			created_at        TEXT NOT NULL,
			updated_at        TEXT NOT NULL
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_jobs_client_idem
			ON relay_jobs(client_id, idempotency_key)
			WHERE idempotency_key <> '';`,
		`CREATE INDEX IF NOT EXISTS idx_jobs_status_priority
			ON relay_jobs(status, priority DESC, created_at ASC);`,
		`CREATE INDEX IF NOT EXISTS idx_jobs_client_created
			ON relay_jobs(client_id, created_at DESC);`,
		`CREATE TABLE IF NOT EXISTS relay_items (
			id                INTEGER PRIMARY KEY AUTOINCREMENT,
			job_id            TEXT NOT NULL REFERENCES relay_jobs(id) ON DELETE CASCADE,
			src_rel_path      TEXT NOT NULL,
			dst_rel_path      TEXT NOT NULL,
			name              TEXT NOT NULL,
			is_dir            INTEGER NOT NULL DEFAULT 0,
			size              INTEGER NOT NULL DEFAULT 0,
			status            TEXT NOT NULL,
			bytes_transferred INTEGER NOT NULL DEFAULT 0,
			remote_job_id     INTEGER NOT NULL DEFAULT 0,
			error             TEXT NOT NULL DEFAULT '',
			attempts          INTEGER NOT NULL DEFAULT 0,
			updated_at        TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_items_job_status_id
			ON relay_items(job_id, status, id);`,
		`CREATE INDEX IF NOT EXISTS idx_items_job_status_updated
			ON relay_items(job_id, status, updated_at DESC, id DESC);`,
		// Every target path an item started to write, recorded before the copy.
		// verified is set right before the source delete. Additive: an older
		// binary ignores the table and its job delete still cascades.
		`CREATE TABLE IF NOT EXISTS relay_writes (
			job_id       TEXT NOT NULL REFERENCES relay_jobs(id) ON DELETE CASCADE,
			item_id      INTEGER NOT NULL,
			dst_rel_path TEXT NOT NULL,
			size         INTEGER NOT NULL,
			md5          TEXT NOT NULL DEFAULT '',
			mod_time     TEXT NOT NULL DEFAULT '',
			verified     INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (item_id, dst_rel_path)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_writes_job ON relay_writes(job_id);`,
		`CREATE TABLE IF NOT EXISTS relay_events (
			seq          INTEGER PRIMARY KEY AUTOINCREMENT,
			job_id       TEXT NOT NULL DEFAULT '',
			client_id    TEXT NOT NULL DEFAULT '',
			event_type   TEXT NOT NULL,
			payload_json TEXT NOT NULL DEFAULT '{}',
			created_at   TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_events_client_seq
			ON relay_events(client_id, seq);`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("şema oluşturma hatası: %w", err)
		}
	}
	// Backwards-compatible column migrations for existing relay_queue.db installations.
	for _, alter := range []string{
		`ALTER TABLE relay_jobs ADD COLUMN source_label TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE relay_jobs ADD COLUMN target_label TEXT NOT NULL DEFAULT ''`,
	} {
		if _, err := s.db.Exec(alter); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
			return fmt.Errorf("şema sütun güncelleme hatası: %w", err)
		}
	}
	_, _ = s.db.Exec(`INSERT OR IGNORE INTO relay_meta(key, value) VALUES (?, ?), (?, ?)`,
		metaSchemaVersion, currentSchemaVersion,
		metaSupervisorVersion, "1",
	)
	return nil
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	return time.Time{}
}

func parseTimePtr(ns sql.NullString) *time.Time {
	if !ns.Valid || strings.TrimSpace(ns.String) == "" {
		return nil
	}
	t := parseTime(ns.String)
	if t.IsZero() {
		return nil
	}
	return &t
}

func (s *Store) insertEventTx(tx *sql.Tx, jobID, clientID, eventType string, payload any) (RelayEvent, error) {
	now := time.Now().UTC()
	var payloadJSON string
	if payload == nil {
		payloadJSON = "{}"
	} else if raw, ok := payload.(string); ok {
		payloadJSON = raw
	} else {
		b, err := json.Marshal(payload)
		if err != nil {
			payloadJSON = "{}"
		} else {
			payloadJSON = string(b)
		}
	}
	res, err := tx.Exec(
		`INSERT INTO relay_events(job_id, client_id, event_type, payload_json, created_at) VALUES (?, ?, ?, ?, ?)`,
		jobID, clientID, eventType, payloadJSON, formatTime(now),
	)
	if err != nil {
		return RelayEvent{}, err
	}
	seq, _ := res.LastInsertId()
	return RelayEvent{
		Seq:         seq,
		JobID:       jobID,
		ClientID:    clientID,
		EventType:   eventType,
		PayloadJSON: payloadJSON,
		CreatedAt:   now,
	}, nil
}

// EnsureSupervisorPassword initializes the supervisor Argon2id password hash on first run.
// If initialPass is empty and no hash exists, a secure random password is generated and returned once.
func (s *Store) EnsureSupervisorPassword(initialPass string) (string, error) {
	var existing string
	err := s.db.QueryRow(`SELECT value FROM relay_meta WHERE key = ?`, metaSupervisorHash).Scan(&existing)
	if err == nil && strings.TrimSpace(existing) != "" {
		return "", nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}

	plain := strings.TrimSpace(initialPass)
	generated := ""
	if plain == "" {
		g, gErr := GenerateRandomPassword(20)
		if gErr != nil {
			return "", gErr
		}
		plain = g
		generated = g
	}
	hash, err := HashPassword(plain)
	if err != nil {
		return "", err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`INSERT OR REPLACE INTO relay_meta(key, value) VALUES (?, ?)`, metaSupervisorHash, hash); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO relay_meta(key, value) VALUES (?, ?)`, metaSupervisorVersion, "1"); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return generated, nil
}

const (
	metaAdminHash    = "admin_password_hash"
	metaAdminVersion = "admin_password_version"
)

// HasSupervisorPassword reports whether a supervisor password hash is already stored.
func (s *Store) HasSupervisorPassword() bool {
	var v string
	err := s.db.QueryRow(`SELECT value FROM relay_meta WHERE key = ?`, metaSupervisorHash).Scan(&v)
	return err == nil && strings.TrimSpace(v) != ""
}

// EnsureAdminPassword initializes the Admin password hash if missing.
// Priority: explicit initialPass > (seedFromSupervisor: copy current supervisor hash, for
// seamless upgrades of existing installations) > random generated password (returned once).
func (s *Store) EnsureAdminPassword(initialPass string, seedFromSupervisor bool) (string, error) {
	var existing string
	err := s.db.QueryRow(`SELECT value FROM relay_meta WHERE key = ?`, metaAdminHash).Scan(&existing)
	if err == nil && strings.TrimSpace(existing) != "" {
		return "", nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	plain := strings.TrimSpace(initialPass)
	var hash, generated string
	switch {
	case plain != "":
		h, hErr := HashPassword(plain)
		if hErr != nil {
			return "", hErr
		}
		hash = h
	case seedFromSupervisor:
		var supHash string
		if qErr := s.db.QueryRow(`SELECT value FROM relay_meta WHERE key = ?`, metaSupervisorHash).Scan(&supHash); qErr == nil && strings.TrimSpace(supHash) != "" {
			hash = supHash
		}
	}
	if hash == "" {
		g, gErr := GenerateRandomPassword(20)
		if gErr != nil {
			return "", gErr
		}
		h, hErr := HashPassword(g)
		if hErr != nil {
			return "", hErr
		}
		hash, generated = h, g
	}
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`INSERT OR REPLACE INTO relay_meta(key, value) VALUES (?, ?)`, metaAdminHash, hash); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO relay_meta(key, value) VALUES (?, ?)`, metaAdminVersion, "1"); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return generated, nil
}

// GetAdminHash returns the Admin password hash (falls back to the supervisor hash when the
// admin hash has not been provisioned yet, so older databases keep working).
func (s *Store) GetAdminHash() (string, error) {
	var hash string
	err := s.db.QueryRow(`SELECT value FROM relay_meta WHERE key = ?`, metaAdminHash).Scan(&hash)
	if err == nil && strings.TrimSpace(hash) != "" {
		return hash, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	h, _, sErr := s.GetSupervisorAuthState()
	return h, sErr
}

// UpdateAdminPassword replaces the Admin Argon2id hash and bumps the admin version.
func (s *Store) UpdateAdminPassword(newHash string) error {
	if strings.TrimSpace(newHash) == "" {
		return errors.New("yeni parola hash'i boş olamaz")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var cur int64 = 1
	var verStr string
	if err := tx.QueryRow(`SELECT value FROM relay_meta WHERE key = ?`, metaAdminVersion).Scan(&verStr); err == nil {
		if p, pErr := strconv.ParseInt(strings.TrimSpace(verStr), 10, 64); pErr == nil && p >= 1 {
			cur = p
		}
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO relay_meta(key, value) VALUES (?, ?)`, metaAdminHash, newHash); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO relay_meta(key, value) VALUES (?, ?)`, metaAdminVersion, FormatInt64(cur+1)); err != nil {
		return err
	}
	return tx.Commit()
}

// IsAdminSameAsSupervisor reports whether Admin and Supervisor currently share
// the same stored hash. This is true for installations upgraded from the single
// Supervisor-password layout until a distinct Admin password is set.
func (s *Store) IsAdminSameAsSupervisor() (bool, error) {
	adminHash, err := s.GetAdminHash()
	if err != nil {
		return false, err
	}
	supHash, _, err := s.GetSupervisorAuthState()
	if err != nil {
		return false, err
	}
	return adminHash != "" && adminHash == supHash, nil
}

// BumpSupervisorVersion invalidates every issued supervisor token without changing the password.
func (s *Store) BumpSupervisorVersion() (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	// Require an existing supervisor password so a bump cannot silently create
	// state for an uninitialised database. Crucially, the hash itself is never
	// rewritten here; a concurrent password rotation must not be clobbered.
	var hash string
	if err := tx.QueryRow(`SELECT value FROM relay_meta WHERE key = ?`, metaSupervisorHash).Scan(&hash); err != nil {
		return 0, err
	}
	var verStr string
	var curVer int64 = 1
	if err := tx.QueryRow(`SELECT value FROM relay_meta WHERE key = ?`, metaSupervisorVersion).Scan(&verStr); err == nil {
		if parsed, pErr := strconv.ParseInt(strings.TrimSpace(verStr), 10, 64); pErr == nil && parsed >= 1 {
			curVer = parsed
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	newVer := curVer + 1
	if _, err := tx.Exec(`INSERT OR REPLACE INTO relay_meta(key, value) VALUES (?, ?)`, metaSupervisorVersion, FormatInt64(newVer)); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return newVer, nil
}

// GetSupervisorAuthState returns the stored Argon2id hash and current password version.
func (s *Store) GetSupervisorAuthState() (string, int64, error) {
	var hash string
	if err := s.db.QueryRow(`SELECT value FROM relay_meta WHERE key = ?`, metaSupervisorHash).Scan(&hash); err != nil {
		return "", 0, err
	}
	var verStr string
	if err := s.db.QueryRow(`SELECT value FROM relay_meta WHERE key = ?`, metaSupervisorVersion).Scan(&verStr); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return hash, 1, nil
		}
		return "", 0, err
	}
	ver, err := strconv.ParseInt(strings.TrimSpace(verStr), 10, 64)
	if err != nil || ver < 1 {
		ver = 1
	}
	return hash, ver, nil
}

// UpdateSupervisorPassword atomically replaces the Argon2id hash and increments password_version.
func (s *Store) UpdateSupervisorPassword(newHash string) (int64, error) {
	if strings.TrimSpace(newHash) == "" {
		return 0, errors.New("yeni parola hash'i boş olamaz")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var verStr string
	var curVer int64 = 1
	if err := tx.QueryRow(`SELECT value FROM relay_meta WHERE key = ?`, metaSupervisorVersion).Scan(&verStr); err == nil {
		if parsed, pErr := strconv.ParseInt(strings.TrimSpace(verStr), 10, 64); pErr == nil && parsed >= 1 {
			curVer = parsed
		}
	}
	newVer := curVer + 1
	if _, err := tx.Exec(`INSERT OR REPLACE INTO relay_meta(key, value) VALUES (?, ?)`, metaSupervisorHash, newHash); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO relay_meta(key, value) VALUES (?, ?)`, metaSupervisorVersion, FormatInt64(newVer)); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return newVer, nil
}

// TouchClient records or refreshes a client's last_seen_at timestamp and display name.
func (s *Store) TouchClient(clientID, clientName string) error {
	clientID = strings.TrimSpace(clientID)
	if clientID == "" {
		return nil
	}
	now := formatTime(time.Now().UTC())
	name := strings.TrimSpace(clientName)
	if name == "" {
		_, err := s.db.Exec(
			`INSERT INTO relay_clients(client_id, client_name, last_seen_at) VALUES (?, '', ?)
			 ON CONFLICT(client_id) DO UPDATE SET last_seen_at = excluded.last_seen_at`,
			clientID, now,
		)
		return err
	}
	_, err := s.db.Exec(
		`INSERT INTO relay_clients(client_id, client_name, last_seen_at) VALUES (?, ?, ?)
		 ON CONFLICT(client_id) DO UPDATE SET client_name = excluded.client_name, last_seen_at = excluded.last_seen_at`,
		clientID, name, now,
	)
	return err
}

// ListClients returns registered clients with their active job counts.
func (s *Store) ListClients() ([]RelayClient, error) {
	rows, err := s.db.Query(`
		SELECT c.client_id, c.client_name, c.last_seen_at,
		       COALESCE(SUM(CASE WHEN j.status IN ('PENDING','SCANNING','RUNNING','PAUSED','PAUSED_QUOTA') THEN 1 ELSE 0 END), 0) AS active_jobs
		FROM relay_clients c
		LEFT JOIN relay_jobs j ON j.client_id = c.client_id
		GROUP BY c.client_id, c.client_name, c.last_seen_at
		ORDER BY c.last_seen_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []RelayClient
	for rows.Next() {
		var c RelayClient
		var lastSeen string
		if err := rows.Scan(&c.ClientID, &c.ClientName, &lastSeen, &c.ActiveJobs); err != nil {
			return nil, err
		}
		c.LastSeenAt = parseTime(lastSeen)
		out = append(out, c)
	}
	return out, rows.Err()
}

const jobSelectCols = `
	id, idempotency_key, client_id, client_name, op_type, conflict_policy,
	priority, status, scan_mode, target_dir, source_label, target_label, host_key, drive_account_key,
	total_items, completed_items, skipped_items, failed_items,
	total_bytes, transferred_bytes, pause_reason, resume_after, last_error,
	(cred_envelope_enc IS NOT NULL) AS has_credentials,
	cred_expired, created_at, updated_at
`

func scanJobRow(scanner interface{ Scan(dest ...any) error }) (*RelayJob, error) {
	var j RelayJob
	var resumeAfter sql.NullString
	var hasCreds, credExpired int
	var createdAt, updatedAt string
	err := scanner.Scan(
		&j.ID, &j.IdempotencyKey, &j.ClientID, &j.ClientName, &j.OpType, &j.ConflictPolicy,
		&j.Priority, &j.Status, &j.ScanMode, &j.TargetDir, &j.SourceLabel, &j.TargetLabel, &j.HostKey, &j.DriveAccountKey,
		&j.TotalItems, &j.CompletedItems, &j.SkippedItems, &j.FailedItems,
		&j.TotalBytes, &j.TransferredBytes, &j.PauseReason, &resumeAfter, &j.LastError,
		&hasCreds, &credExpired, &createdAt, &updatedAt,
	)
	if err != nil {
		return nil, err
	}
	j.ResumeAfter = parseTimePtr(resumeAfter)
	j.HasCredentials = hasCreds != 0
	j.CredentialsExpired = credExpired != 0
	j.CreatedAt = parseTime(createdAt)
	j.UpdatedAt = parseTime(updatedAt)
	return &j, nil
}

// CreateJob inserts a new job (and optional initial manifest items) atomically.
// If (clientID, idempotencyKey) already exists, returns the existing job with created=false.
func (s *Store) CreateJob(
	clientID, clientName string,
	req CreateJobRequest,
	credBlob []byte,
	credExpiresAt time.Time,
) (*RelayJob, bool, error) {
	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey != "" {
		row := s.db.QueryRow(
			`SELECT `+jobSelectCols+` FROM relay_jobs WHERE client_id = ? AND idempotency_key = ?`,
			clientID, idemKey,
		)
		if existing, err := scanJobRow(row); err == nil {
			return existing, false, nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, false, err
		}
	}

	opType := strings.ToLower(strings.TrimSpace(req.OpType))
	if opType == "" {
		opType = OpTypeCopy
	}
	conflict := strings.ToLower(strings.TrimSpace(req.ConflictPolicy))
	if conflict == "" {
		conflict = ConflictSmartSkip
	}
	scanMode := strings.ToLower(strings.TrimSpace(req.ScanMode))
	if scanMode == "" {
		if len(req.ManifestItems) > 0 && len(req.Roots) == 0 {
			scanMode = ScanModeManifest
		} else {
			scanMode = ScanModeServerScan
		}
	}

	status := JobStatusScanning
	if scanMode == ScanModeManifest && req.ManifestComplete {
		status = JobStatusPending
	}
	rootsJSON, err := json.Marshal(req.Roots)
	if err != nil {
		return nil, false, err
	}

	jobID := uuid.NewString()
	now := time.Now().UTC()
	nowStr := formatTime(now)
	expStr := formatTime(credExpiresAt.UTC())

	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()

	var totalItems int64
	var totalBytes int64
	if scanMode == ScanModeManifest {
		for _, it := range req.ManifestItems {
			if it.IsDir {
				continue // total_items counts files only
			}
			totalItems++
			if it.Size > 0 {
				totalBytes += it.Size
			}
		}
	}

	_, err = tx.Exec(`
		INSERT INTO relay_jobs(
			id, idempotency_key, client_id, client_name, op_type, conflict_policy,
			priority, status, scan_mode, roots_json, target_dir, source_label, target_label, host_key, drive_account_key,
			cred_envelope_enc, cred_expires_at, cred_expired,
			total_items, completed_items, skipped_items, failed_items,
			total_bytes, transferred_bytes, pause_reason, resume_after, last_error,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, 0, 0, 0, ?, 0, '', NULL, '', ?, ?)
	`,
		jobID, idemKey, clientID, clientName, opType, conflict,
		req.Priority, status, scanMode, string(rootsJSON), req.TargetDir,
		strings.TrimSpace(req.SourceLabel), strings.TrimSpace(req.TargetLabel),
		strings.TrimSpace(req.Credentials.HostKey),
		strings.TrimSpace(req.Credentials.DriveAccountKey),
		credBlob, expStr,
		totalItems, totalBytes,
		nowStr, nowStr,
	)
	if err != nil {
		if idemKey != "" && strings.Contains(strings.ToUpper(err.Error()), "UNIQUE") {
			_ = tx.Rollback()
			row := s.db.QueryRow(
				`SELECT `+jobSelectCols+` FROM relay_jobs WHERE client_id = ? AND idempotency_key = ?`,
				clientID, idemKey,
			)
			if existing, qErr := scanJobRow(row); qErr == nil {
				return existing, false, nil
			}
		}
		return nil, false, err
	}

	if scanMode == ScanModeManifest && len(req.ManifestItems) > 0 {
		if err := s.insertItemsTx(tx, jobID, req.TargetDir, req.ManifestItems, nowStr); err != nil {
			return nil, false, err
		}
	}

	job := &RelayJob{
		ID:              jobID,
		IdempotencyKey:  idemKey,
		ClientID:        clientID,
		ClientName:      clientName,
		OpType:          opType,
		ConflictPolicy:  conflict,
		Priority:        req.Priority,
		Status:          status,
		ScanMode:        scanMode,
		TargetDir:       req.TargetDir,
		SourceLabel:     strings.TrimSpace(req.SourceLabel),
		TargetLabel:     strings.TrimSpace(req.TargetLabel),
		HostKey:         strings.TrimSpace(req.Credentials.HostKey),
		DriveAccountKey: strings.TrimSpace(req.Credentials.DriveAccountKey),
		TotalItems:      totalItems,
		TotalBytes:      totalBytes,
		HasCredentials:  len(credBlob) > 0,
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	ev, err := s.insertEventTx(tx, jobID, clientID, EventJobCreated, job)
	if err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	s.emitEvent(ev)
	return job, true, nil
}

func joinRel(a, b string) string {
	a = strings.Trim(strings.ReplaceAll(a, "\\", "/"), "/")
	b = strings.Trim(strings.ReplaceAll(b, "\\", "/"), "/")
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "/" + b
}

func baseNameFromRel(p string) string {
	p = strings.TrimRight(strings.ReplaceAll(p, "\\", "/"), "/")
	if p == "" {
		return ""
	}
	idx := strings.LastIndex(p, "/")
	if idx >= 0 && idx < len(p)-1 {
		return p[idx+1:]
	}
	return p
}

func (s *Store) insertItemsTx(tx *sql.Tx, jobID, targetDir string, items []SubmitRootItem, nowStr string) error {
	stmt, err := tx.Prepare(`
		INSERT INTO relay_items(
			job_id, src_rel_path, dst_rel_path, name, is_dir, size,
			status, bytes_transferred, remote_job_id, error, attempts, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, 0, 0, '', 0, ?)
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, it := range items {
		srcRel := strings.Trim(strings.ReplaceAll(it.Path, "\\", "/"), "/")
		name := strings.TrimSpace(it.Name)
		if name == "" {
			name = baseNameFromRel(srcRel)
		}
		dstName := strings.TrimSpace(it.TargetName)
		if dstName == "" {
			dstName = name
		}
		dstRel := joinRel(joinRel(targetDir, it.RelTarget), dstName)
		isDirInt := 0
		if it.IsDir {
			isDirInt = 1
		}
		if _, err := stmt.Exec(jobID, srcRel, dstRel, name, isDirInt, it.Size, ItemStatusPending, nowStr); err != nil {
			return err
		}
	}
	return nil
}

// AppendManifestItems appends a batch of items to a SCANNING job and updates counters.
// When markReady is true, transitions SCANNING -> PENDING (or COMPLETED if empty).
func (s *Store) AppendManifestItems(jobID string, items []SubmitRootItem, markReady bool) error {
	nowStr := formatTime(time.Now().UTC())
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var status, clientID, targetDir string
	err = tx.QueryRow(`SELECT status, client_id, target_dir FROM relay_jobs WHERE id = ?`, jobID).
		Scan(&status, &clientID, &targetDir)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if status == JobStatusCancelled {
		return ErrInvalidState
	}
	if status != JobStatusScanning && len(items) > 0 {
		return ErrInvalidState
	}

	var addItems, addBytes int64
	if len(items) > 0 {
		if err := s.insertItemsTx(tx, jobID, targetDir, items, nowStr); err != nil {
			return err
		}
		for _, it := range items {
			if it.IsDir {
				continue
			}
			addItems++
			if it.Size > 0 {
				addBytes += it.Size
			}
		}
	}

	newStatus := status
	var shred bool
	if markReady && status == JobStatusScanning {
		// Folders count too: a tree of empty folders still has to be created.
		var hasItems bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM relay_items WHERE job_id = ?)`, jobID).Scan(&hasItems); err != nil {
			return err
		}
		if !hasItems {
			newStatus = JobStatusCompleted
			shred = true
		} else {
			newStatus = JobStatusPending
		}
	}

	if shred {
		_, err = tx.Exec(`
			UPDATE relay_jobs
			SET total_items = total_items + ?,
			    total_bytes = total_bytes + ?,
			    status = ?,
			    cred_envelope_enc = NULL,
			    cred_expires_at = NULL,
			    updated_at = ?
			WHERE id = ?
		`, addItems, addBytes, newStatus, nowStr, jobID)
	} else {
		_, err = tx.Exec(`
			UPDATE relay_jobs
			SET total_items = total_items + ?,
			    total_bytes = total_bytes + ?,
			    status = ?,
			    updated_at = ?
			WHERE id = ?
		`, addItems, addBytes, newStatus, nowStr, jobID)
	}
	if err != nil {
		return err
	}

	evType := EventJobUpdated
	if newStatus == JobStatusCompleted {
		evType = EventJobCompleted
	}
	ev, err := s.insertEventTx(tx, jobID, clientID, evType, map[string]any{
		"status":      newStatus,
		"added_items": addItems,
	})
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.emitEvent(ev)
	return nil
}

// GetJob returns a job's public metadata.
func (s *Store) GetJob(jobID string) (*RelayJob, error) {
	row := s.db.QueryRow(`SELECT `+jobSelectCols+` FROM relay_jobs WHERE id = ?`, jobID)
	j, err := scanJobRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return j, err
}

// GetJobRoots returns the stored root items for server-side scanning.
func (s *Store) GetJobRoots(jobID string) ([]SubmitRootItem, error) {
	var raw string
	err := s.db.QueryRow(`SELECT roots_json FROM relay_jobs WHERE id = ?`, jobID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var roots []SubmitRootItem
	if err := json.Unmarshal([]byte(raw), &roots); err != nil {
		return nil, err
	}
	return roots, nil
}

// GetJobCredentials returns the encrypted credential blob for a job (nil if shredded).
func (s *Store) GetJobCredentials(jobID string) ([]byte, bool, error) {
	var blob []byte
	var expired int
	err := s.db.QueryRow(`SELECT cred_envelope_enc, cred_expired FROM relay_jobs WHERE id = ?`, jobID).Scan(&blob, &expired)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, ErrNotFound
	}
	if err != nil {
		return nil, false, err
	}
	return blob, expired != 0, nil
}

// NextScanningJob returns the oldest server_scan job waiting to be scanned.
func (s *Store) NextScanningJob() (*RelayJob, error) {
	row := s.db.QueryRow(`
		SELECT `+jobSelectCols+`
		FROM relay_jobs
		WHERE status = ? AND scan_mode = ?
		ORDER BY priority DESC, created_at ASC
		LIMIT 1
	`, JobStatusScanning, ScanModeServerScan)
	j, err := scanJobRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return j, err
}

// ListJobs lists jobs matching the filter.
func (s *Store) ListJobs(f JobListFilter) ([]RelayJob, error) {
	var where []string
	var args []any
	if !f.IncludeAll {
		where = append(where, "client_id = ?")
		args = append(args, f.ClientID)
	} else if strings.TrimSpace(f.ClientID) != "" {
		where = append(where, "client_id = ?")
		args = append(args, strings.TrimSpace(f.ClientID))
	}
	if strings.TrimSpace(f.Status) != "" {
		where = append(where, "status = ?")
		args = append(args, strings.ToUpper(strings.TrimSpace(f.Status)))
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}

	query := `SELECT ` + jobSelectCols + ` FROM relay_jobs`
	if len(where) > 0 {
		query += ` WHERE ` + strings.Join(where, " AND ")
	}
	query += ` ORDER BY priority DESC, created_at DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []RelayJob
	for rows.Next() {
		j, err := scanJobRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *j)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()

	// Enrich active/scanning/completed job cards with ultra-lightweight indexed lookups
	// AFTER rows is closed (SQLite SetMaxOpenConns(1)).
	for i := range out {
		s.enrichJobLiveSummary(&out[i])
	}
	return out, nil
}

func (s *Store) enrichJobLiveSummary(j *RelayJob) {
	if j == nil || j.ID == "" {
		return
	}
	if j.Status == JobStatusRunning || j.Status == JobStatusPaused || j.Status == JobStatusPausedQuota {
		rows, err := s.db.Query(`
			SELECT id, src_rel_path, dst_rel_path, name, size, bytes_transferred
			FROM relay_items
			WHERE job_id = ? AND status = ?
			ORDER BY id ASC
			LIMIT 4
		`, j.ID, ItemStatusRunning)
		if err == nil {
			for rows.Next() {
				var it RelayActiveItem
				if rows.Scan(&it.ID, &it.SrcRelPath, &it.DstRelPath, &it.Name, &it.Size, &it.BytesTransferred) == nil {
					j.ActiveItems = append(j.ActiveItems, it)
				}
			}
			_ = rows.Close()
		}
	}
	if j.CompletedItems > 0 || j.SkippedItems > 0 {
		var p string
		err := s.db.QueryRow(`
			SELECT src_rel_path
			FROM relay_items
			WHERE job_id = ? AND status IN (?, ?) AND is_dir = 0
			ORDER BY updated_at DESC, id DESC
			LIMIT 1
		`, j.ID, ItemStatusCompleted, ItemStatusSkipped).Scan(&p)
		if err == nil {
			j.LastCompletedPath = p
		}
	}
	if j.Status == JobStatusScanning {
		var p string
		err := s.db.QueryRow(`
			SELECT src_rel_path
			FROM relay_items
			WHERE job_id = ?
			ORDER BY id DESC
			LIMIT 1
		`, j.ID).Scan(&p)
		if err == nil {
			j.LastScannedPath = p
		}
	}
}

func (s *Store) queryJobItems(query string, args ...any) ([]RelayItem, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RelayItem{}
	for rows.Next() {
		var it RelayItem
		var isDir int
		var upd string
		if err := rows.Scan(
			&it.ID, &it.JobID, &it.SrcRelPath, &it.DstRelPath, &it.Name, &isDir, &it.Size,
			&it.Status, &it.BytesTransferred, &it.RemoteJobID, &it.Error, &it.Attempts, &upd,
		); err != nil {
			return nil, err
		}
		it.IsDir = isDir != 0
		it.UpdatedAt = parseTime(upd)
		out = append(out, it)
	}
	return out, rows.Err()
}

// GetJobSummary returns a compact categorized snapshot of a job for the expandable UI drawer.
func (s *Store) GetJobSummary(jobID string) (*RelayJobSummary, error) {
	job, err := s.GetJob(jobID)
	if err != nil {
		return nil, err
	}
	s.enrichJobLiveSummary(job)

	summary := &RelayJobSummary{
		Job:             *job,
		Active:          []RelayItem{},
		RecentCompleted: []RelayItem{},
		Upcoming:        []RelayItem{},
		Failed:          []RelayItem{},
	}

	cRows, err := s.db.Query(`
		SELECT status, COUNT(*)
		FROM relay_items
		WHERE job_id = ? AND is_dir = 0
		GROUP BY status
	`, jobID)
	if err != nil {
		return nil, err
	}
	for cRows.Next() {
		var st string
		var cnt int64
		if err := cRows.Scan(&st, &cnt); err != nil {
			_ = cRows.Close()
			return nil, err
		}
		switch st {
		case ItemStatusRunning:
			summary.Counts.Running = cnt
		case ItemStatusPending:
			summary.Counts.Pending = cnt
		case ItemStatusCompleted:
			summary.Counts.Completed = cnt
		case ItemStatusSkipped:
			summary.Counts.Skipped = cnt
		case ItemStatusFailed:
			summary.Counts.Failed = cnt
		}
	}
	_ = cRows.Close()

	const itemCols = `id, job_id, src_rel_path, dst_rel_path, name, is_dir, size, status, bytes_transferred, remote_job_id, error, attempts, updated_at`
	if items, err := s.queryJobItems(`SELECT `+itemCols+` FROM relay_items WHERE job_id = ? AND status = ? ORDER BY id ASC LIMIT 16`, jobID, ItemStatusRunning); err == nil {
		summary.Active = items
	}
	if items, err := s.queryJobItems(`SELECT `+itemCols+` FROM relay_items WHERE job_id = ? AND status IN (?, ?) AND is_dir = 0 ORDER BY updated_at DESC, id DESC LIMIT 5`, jobID, ItemStatusCompleted, ItemStatusSkipped); err == nil {
		summary.RecentCompleted = items
	}
	if items, err := s.queryJobItems(`SELECT `+itemCols+` FROM relay_items WHERE job_id = ? AND status = ? AND is_dir = 0 ORDER BY id ASC LIMIT 5`, jobID, ItemStatusPending); err == nil {
		summary.Upcoming = items
	}
	if items, err := s.queryJobItems(`SELECT `+itemCols+` FROM relay_items WHERE job_id = ? AND status = ? ORDER BY updated_at DESC, id DESC LIMIT 20`, jobID, ItemStatusFailed); err == nil {
		summary.Failed = items
	}
	return summary, nil
}

// ListJobItems returns a page of items belonging to a job.
func (s *Store) ListJobItems(jobID string, offset, limit int) ([]RelayItem, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.Query(`
		SELECT id, job_id, src_rel_path, dst_rel_path, name, is_dir, size,
		       status, bytes_transferred, remote_job_id, error, attempts, updated_at
		FROM relay_items
		WHERE job_id = ?
		ORDER BY id ASC
		LIMIT ? OFFSET ?
	`, jobID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []RelayItem
	for rows.Next() {
		var it RelayItem
		var isDir int
		var upd string
		if err := rows.Scan(
			&it.ID, &it.JobID, &it.SrcRelPath, &it.DstRelPath, &it.Name, &isDir, &it.Size,
			&it.Status, &it.BytesTransferred, &it.RemoteJobID, &it.Error, &it.Attempts, &upd,
		); err != nil {
			return nil, err
		}
		it.IsDir = isDir != 0
		it.UpdatedAt = parseTime(upd)
		out = append(out, it)
	}
	return out, rows.Err()
}

// ListCompletedDirItems returns directory items of a job ordered deepest-first
// so empty source folders can be removed bottom-up after a successful F6 move.
func (s *Store) ListCompletedDirItems(jobID string) ([]RelayItem, error) {
	rows, err := s.db.Query(`
		SELECT id, job_id, src_rel_path, dst_rel_path, name, is_dir, size,
		       status, bytes_transferred, remote_job_id, error, attempts, updated_at
		FROM relay_items
		WHERE job_id = ? AND is_dir = 1
	`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var dirs []RelayItem
	for rows.Next() {
		var it RelayItem
		var isDir int
		var upd string
		if err := rows.Scan(
			&it.ID, &it.JobID, &it.SrcRelPath, &it.DstRelPath, &it.Name, &isDir, &it.Size,
			&it.Status, &it.BytesTransferred, &it.RemoteJobID, &it.Error, &it.Attempts, &upd,
		); err != nil {
			return nil, err
		}
		it.IsDir = true
		it.UpdatedAt = parseTime(upd)
		dirs = append(dirs, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(dirs, func(i, j int) bool {
		di := strings.Count(dirs[i].SrcRelPath, "/")
		dj := strings.Count(dirs[j].SrcRelPath, "/")
		if di != dj {
			return di > dj
		}
		return len(dirs[i].SrcRelPath) > len(dirs[j].SrcRelPath)
	})
	return dirs, nil
}

// ShredJobCredentials wipes the encrypted credential envelope for a single job.
func (s *Store) ShredJobCredentials(jobID string) error {
	_, err := s.db.Exec(
		`UPDATE relay_jobs SET cred_envelope_enc = NULL, cred_expires_at = NULL, updated_at = ? WHERE id = ?`,
		formatTime(time.Now().UTC()), jobID,
	)
	return err
}

// SweepExpiredCredentials wipes credential blobs past cred_expires_at and marks cred_expired=1.
func (s *Store) SweepExpiredCredentials(now time.Time) (int64, error) {
	nowStr := formatTime(now.UTC())
	res, err := s.db.Exec(`
		UPDATE relay_jobs
		SET cred_envelope_enc = NULL,
		    cred_expires_at = NULL,
		    cred_expired = 1,
		    updated_at = ?
		WHERE cred_envelope_enc IS NOT NULL
		  AND cred_expires_at IS NOT NULL
		  AND cred_expires_at <= ?
	`, nowStr, nowStr)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// RecoverAfterRestart resets in-flight RUNNING items and jobs back to PENDING
// so jobs with valid credential envelopes resume automatically after a reboot.
func (s *Store) RecoverAfterRestart() error {
	nowStr := formatTime(time.Now().UTC())
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`
		UPDATE relay_items
		SET status = ?, updated_at = ?
		WHERE status = ?
	`, ItemStatusPending, nowStr, ItemStatusRunning); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		UPDATE relay_jobs
		SET status = ?, updated_at = ?
		WHERE status = ? AND cred_envelope_enc IS NOT NULL
	`, JobStatusPending, nowStr, JobStatusRunning); err != nil {
		return err
	}
	return tx.Commit()
}

// PickNextRunnableItem implements multi-client round-robin scheduling while respecting
// per-host concurrency limits. Atomically transitions the picked item to RUNNING and
// ensures its job is marked RUNNING.
func (s *Store) PickNextRunnableItem(activePerHost map[string]int, maxPerHost int, lastClientID string, skip ...int64) (*RelayJob, *RelayItem, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.Query(`
		SELECT DISTINCT j.client_id
		FROM relay_jobs j
		WHERE j.status IN (?, ?)
		  AND j.cred_envelope_enc IS NOT NULL
		  AND EXISTS (
		      SELECT 1 FROM relay_items i
		      WHERE i.job_id = j.id AND i.status = ? AND i.is_dir = 0
		  )
		ORDER BY j.client_id ASC
	`, JobStatusPending, JobStatusRunning, ItemStatusPending)
	if err != nil {
		return nil, nil, err
	}
	var clients []string
	for rows.Next() {
		var cid string
		if err := rows.Scan(&cid); err != nil {
			_ = rows.Close()
			return nil, nil, err
		}
		clients = append(clients, cid)
	}
	_ = rows.Close()
	if len(clients) == 0 {
		return nil, nil, nil
	}

	// Build round-robin client order starting right after lastClientID.
	startIdx := 0
	if lastClientID != "" {
		for i, c := range clients {
			if c > lastClientID {
				startIdx = i
				break
			}
			if c == lastClientID {
				startIdx = (i + 1) % len(clients)
				break
			}
		}
	}
	ordered := make([]string, 0, len(clients))
	for i := 0; i < len(clients); i++ {
		ordered = append(ordered, clients[(startIdx+i)%len(clients)])
	}

	// Items whose files are reserved are passed over, so they hold no slot.
	skipped := ""
	for _, id := range skip {
		skipped += "," + strconv.FormatInt(id, 10)
	}

	nowStr := formatTime(time.Now().UTC())
	for _, cid := range ordered {
		jRows, err := tx.Query(`
			SELECT `+jobSelectCols+`
			FROM relay_jobs
			WHERE client_id = ? AND status IN (?, ?) AND cred_envelope_enc IS NOT NULL
			ORDER BY priority DESC, created_at ASC
		`, cid, JobStatusPending, JobStatusRunning)
		if err != nil {
			return nil, nil, err
		}
		var candidateJobs []*RelayJob
		for jRows.Next() {
			j, sErr := scanJobRow(jRows)
			if sErr != nil {
				_ = jRows.Close()
				return nil, nil, sErr
			}
			candidateJobs = append(candidateJobs, j)
		}
		_ = jRows.Close()

		for _, j := range candidateJobs {
			if maxPerHost > 0 && j.HostKey != "" && activePerHost[j.HostKey] >= maxPerHost {
				continue
			}
			var it RelayItem
			var isDir int
			var upd string
			err := tx.QueryRow(`
				SELECT id, job_id, src_rel_path, dst_rel_path, name, is_dir, size,
				       status, bytes_transferred, remote_job_id, error, attempts, updated_at
				FROM relay_items
				WHERE job_id = ? AND status = ? AND is_dir = 0 AND id NOT IN (0`+skipped+`)
				ORDER BY id ASC
				LIMIT 1
			`, j.ID, ItemStatusPending).Scan(
				&it.ID, &it.JobID, &it.SrcRelPath, &it.DstRelPath, &it.Name, &isDir, &it.Size,
				&it.Status, &it.BytesTransferred, &it.RemoteJobID, &it.Error, &it.Attempts, &upd,
			)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return nil, nil, err
			}

			it.IsDir = isDir != 0
			it.Status = ItemStatusRunning
			it.Attempts++
			it.UpdatedAt = parseTime(nowStr)

			if _, err := tx.Exec(`
				UPDATE relay_items
				SET status = ?, attempts = attempts + 1, updated_at = ?
				WHERE id = ?
			`, ItemStatusRunning, nowStr, it.ID); err != nil {
				return nil, nil, err
			}

			var ev *RelayEvent
			if j.Status != JobStatusRunning {
				j.Status = JobStatusRunning
				if _, err := tx.Exec(`UPDATE relay_jobs SET status = ?, updated_at = ? WHERE id = ?`, JobStatusRunning, nowStr, j.ID); err != nil {
					return nil, nil, err
				}
				e, eErr := s.insertEventTx(tx, j.ID, j.ClientID, EventJobUpdated, map[string]any{"status": JobStatusRunning})
				if eErr != nil {
					return nil, nil, eErr
				}
				ev = &e
			}
			if err := tx.Commit(); err != nil {
				return nil, nil, err
			}
			if ev != nil {
				s.emitEvent(*ev)
			}
			return j, &it, nil
		}
	}
	return nil, nil, nil
}

// UpdateItemProgress persists throttled progress updates and emits job.progress.
func (s *Store) UpdateItemProgress(jobID, clientID string, itemID int64, remoteJobID int64, bytesTransferred int64) error {
	nowStr := formatTime(time.Now().UTC())
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`
		UPDATE relay_items
		SET bytes_transferred = ?, remote_job_id = CASE WHEN ? > 0 THEN ? ELSE remote_job_id END, updated_at = ?
		WHERE id = ? AND status = ?
	`, bytesTransferred, remoteJobID, remoteJobID, nowStr, itemID, ItemStatusRunning); err != nil {
		return err
	}

	var totalBytes, sumTransferred int64
	if err := tx.QueryRow(`SELECT total_bytes, COALESCE((SELECT SUM(bytes_transferred) FROM relay_items WHERE job_id = ?), 0) FROM relay_jobs WHERE id = ?`, jobID, jobID).
		Scan(&totalBytes, &sumTransferred); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE relay_jobs SET transferred_bytes = ?, updated_at = ? WHERE id = ?`, sumTransferred, nowStr, jobID); err != nil {
		return err
	}

	ev, err := s.insertEventTx(tx, jobID, clientID, EventJobProgress, map[string]any{
		"item_id":           itemID,
		"bytes_transferred": sumTransferred,
		"total_bytes":       totalBytes,
	})
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.emitEvent(ev)
	return nil
}

// FinishItem records an item outcome (COMPLETED, SKIPPED, FAILED, CANCELLED) and updates job counters.
func (s *Store) FinishItem(jobID, clientID string, itemID int64, status string, bytesTransferred int64, itemErr string) error {
	return s.FinishWrittenItem(jobID, clientID, itemID, status, bytesTransferred, itemErr, "")
}

// FinishWrittenItem is FinishItem for an item that wrote its copy: a non-empty
// dstRel is stored as the item's final target path in the same transaction.
func (s *Store) FinishWrittenItem(jobID, clientID string, itemID int64, status string, bytesTransferred int64, itemErr, dstRel string) error {
	nowStr := formatTime(time.Now().UTC())
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var prevStatus string
	if err := tx.QueryRow(`SELECT status FROM relay_items WHERE id = ?`, itemID).Scan(&prevStatus); err != nil {
		return err
	}
	if prevStatus == ItemStatusCancelled {
		// Do not overwrite an explicit cancellation.
		return nil
	}

	if _, err := tx.Exec(`
		UPDATE relay_items
		SET status = ?, bytes_transferred = CASE WHEN ? > bytes_transferred THEN ? ELSE bytes_transferred END,
		    error = ?, updated_at = ?, dst_rel_path = CASE WHEN ? <> '' THEN ? ELSE dst_rel_path END
		WHERE id = ?
	`, status, bytesTransferred, bytesTransferred, itemErr, nowStr, dstRel, dstRel, itemID); err != nil {
		return err
	}

	var completed, skipped, failed, sumTransferred int64
	if err := tx.QueryRow(`
		SELECT
			COALESCE(SUM(CASE WHEN status = 'COMPLETED' AND is_dir = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'SKIPPED' AND is_dir = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'FAILED' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(bytes_transferred), 0)
		FROM relay_items WHERE job_id = ?
	`, jobID).Scan(&completed, &skipped, &failed, &sumTransferred); err != nil {
		return err
	}

	// Only a failure may become the job's last_error; skip notes stay on the item.
	jobErr := ""
	if status == ItemStatusFailed {
		jobErr = itemErr
	}

	if _, err := tx.Exec(`
		UPDATE relay_jobs
		SET completed_items = ?, skipped_items = ?, failed_items = ?,
		    transferred_bytes = ?,
		    last_error = CASE WHEN ? <> '' THEN ? ELSE last_error END,
		    updated_at = ?
		WHERE id = ?
	`, completed, skipped, failed, sumTransferred, jobErr, jobErr, nowStr, jobID); err != nil {
		return err
	}

	ev, err := s.insertEventTx(tx, jobID, clientID, EventItemUpdated, map[string]any{
		"item_id": itemID,
		"status":  status,
		"error":   itemErr,
	})
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.emitEvent(ev)
	return nil
}

// writeRecord is one target path an item started to write and the source file
// it was writing there.
type writeRecord struct {
	itemID   int64
	rel      string
	source   RemoteEntry
	verified bool
}

// RecordWrite durably records that an item writes src to dstRel. It must
// succeed before the copy starts, and again with verified set before the
// source is deleted.
func (s *Store) RecordWrite(jobID string, itemID int64, dstRel string, src *RemoteEntry, verified bool) error {
	modTime := ""
	if !src.ModTime.IsZero() {
		modTime = formatTime(src.ModTime)
	}
	_, err := s.db.Exec(`
		INSERT INTO relay_writes (job_id, item_id, dst_rel_path, size, md5, mod_time, verified)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (item_id, dst_rel_path) DO UPDATE
		SET size = excluded.size, md5 = excluded.md5, mod_time = excluded.mod_time, verified = excluded.verified
	`, jobID, itemID, dstRel, src.Size, src.MD5, modTime, verified)
	return err
}

// ItemWrites returns the recorded target paths of one item.
func (s *Store) ItemWrites(itemID int64) ([]writeRecord, error) {
	rows, err := s.db.Query(`SELECT dst_rel_path, size, md5, mod_time, verified FROM relay_writes WHERE item_id = ?`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []writeRecord
	for rows.Next() {
		rec := writeRecord{itemID: itemID}
		var modTime string
		if err := rows.Scan(&rec.rel, &rec.source.Size, &rec.source.MD5, &modTime, &rec.verified); err != nil {
			return nil, err
		}
		if modTime != "" {
			rec.source.ModTime = parseTime(modTime)
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// ListWrittenDstPaths returns every target path of a job that an item wrote or
// started to write, whatever the item's status. Items finished by a relay
// without relay_writes are found by their status.
func (s *Store) ListWrittenDstPaths(jobID string) ([]writeRecord, error) {
	rows, err := s.db.Query(`
		SELECT item_id, dst_rel_path FROM relay_writes WHERE job_id = ?
		UNION ALL
		SELECT id, dst_rel_path FROM relay_items
		WHERE job_id = ? AND is_dir = 0 AND (status = ? OR (status = ? AND error IN (?, ?)))
	`, jobID, jobID, ItemStatusCompleted, ItemStatusSkipped, noteSourceChanged, noteUnknownSizeKept)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []writeRecord
	for rows.Next() {
		var rec writeRecord
		if err := rows.Scan(&rec.itemID, &rec.rel); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// RequeueItem resets a single item back to PENDING (e.g., on quota pause or pause signal).
func (s *Store) RequeueItem(itemID int64) error {
	_, err := s.db.Exec(
		`UPDATE relay_items SET status = ?, updated_at = ? WHERE id = ? AND status = ?`,
		ItemStatusPending, formatTime(time.Now().UTC()), itemID, ItemStatusRunning,
	)
	return err
}

// ListEmptyDstDirs returns pending directory items of a job that contain no file
// descendants, ordered shallowest-first so nested empty folders are created safely
// on FTP/FTPS/SFTP and Google Drive targets.
func (s *Store) ListEmptyDstDirs(jobID string) ([]RelayItem, error) {
	dirRows, err := s.db.Query(`
		SELECT id, job_id, src_rel_path, dst_rel_path, name, is_dir, size,
		       status, bytes_transferred, remote_job_id, error, attempts, updated_at
		FROM relay_items
		WHERE job_id = ? AND is_dir = 1 AND status = ?
	`, jobID, ItemStatusPending)
	if err != nil {
		return nil, err
	}
	var dirs []RelayItem
	for dirRows.Next() {
		var it RelayItem
		var isDir int
		var upd string
		if err := dirRows.Scan(
			&it.ID, &it.JobID, &it.SrcRelPath, &it.DstRelPath, &it.Name, &isDir, &it.Size,
			&it.Status, &it.BytesTransferred, &it.RemoteJobID, &it.Error, &it.Attempts, &upd,
		); err != nil {
			_ = dirRows.Close()
			return nil, err
		}
		it.IsDir = true
		it.UpdatedAt = parseTime(upd)
		dirs = append(dirs, it)
	}
	if err := dirRows.Err(); err != nil {
		_ = dirRows.Close()
		return nil, err
	}
	_ = dirRows.Close()

	if len(dirs) == 0 {
		return nil, nil
	}

	// Collect all file ancestor directories so non-empty folders are skipped (0 redundant mkdir calls).
	fileRows, err := s.db.Query(`
		SELECT src_rel_path
		FROM relay_items
		WHERE job_id = ? AND is_dir = 0
	`, jobID)
	if err != nil {
		return nil, err
	}
	nonEmptyDirs := make(map[string]struct{})
	for fileRows.Next() {
		var p string
		if err := fileRows.Scan(&p); err != nil {
			_ = fileRows.Close()
			return nil, err
		}
		cur := strings.Trim(strings.ReplaceAll(p, "\\", "/"), "/")
		for {
			idx := strings.LastIndex(cur, "/")
			if idx <= 0 {
				break
			}
			cur = cur[:idx]
			nonEmptyDirs[cur] = struct{}{}
		}
	}
	if err := fileRows.Err(); err != nil {
		_ = fileRows.Close()
		return nil, err
	}
	_ = fileRows.Close()

	empty := make([]RelayItem, 0, len(dirs))
	for _, d := range dirs {
		srcClean := strings.Trim(strings.ReplaceAll(d.SrcRelPath, "\\", "/"), "/")
		if _, hasFile := nonEmptyDirs[srcClean]; hasFile {
			continue
		}
		empty = append(empty, d)
	}

	sort.Slice(empty, func(i, j int) bool {
		di := strings.Count(strings.Trim(empty[i].DstRelPath, "/"), "/")
		dj := strings.Count(strings.Trim(empty[j].DstRelPath, "/"), "/")
		if di != dj {
			return di < dj
		}
		return empty[i].DstRelPath < empty[j].DstRelPath
	})
	return empty, nil
}

// MarkDirItemStatus updates a directory item's status (COMPLETED/FAILED) and
// refreshes failed_items on the parent job so failed mkdirs block F6 source cleanup.
func (s *Store) MarkDirItemStatus(jobID, clientID string, itemID int64, status, itemErr string) error {
	nowStr := formatTime(time.Now().UTC())
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`
		UPDATE relay_items
		SET status = ?, error = ?, updated_at = ?
		WHERE id = ? AND is_dir = 1 AND status <> ?
	`, status, itemErr, nowStr, itemID, ItemStatusCancelled); err != nil {
		return err
	}

	var failed int64
	if err := tx.QueryRow(`
		SELECT COALESCE(SUM(CASE WHEN status = 'FAILED' THEN 1 ELSE 0 END), 0)
		FROM relay_items WHERE job_id = ?
	`, jobID).Scan(&failed); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		UPDATE relay_jobs
		SET failed_items = ?,
		    last_error = CASE WHEN ? <> '' THEN ? ELSE last_error END,
		    updated_at = ?
		WHERE id = ?
	`, failed, itemErr, itemErr, nowStr, jobID); err != nil {
		return err
	}

	ev, err := s.insertEventTx(tx, jobID, clientID, EventItemUpdated, map[string]any{
		"item_id": itemID,
		"status":  status,
		"is_dir":  true,
		"error":   itemErr,
	})
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.emitEvent(ev)
	return nil
}

// NextEmptyDirOnlyJob returns a PENDING/RUNNING job that has no file items at all
// but still has pending directory items (e.g. copying an empty folder tree).
func (s *Store) NextEmptyDirOnlyJob() (*RelayJob, error) {
	row := s.db.QueryRow(`
		SELECT `+jobSelectCols+`
		FROM relay_jobs j
		WHERE j.status IN (?, ?)
		  AND j.cred_envelope_enc IS NOT NULL
		  AND NOT EXISTS (
		      SELECT 1 FROM relay_items i
		      WHERE i.job_id = j.id AND i.is_dir = 0
		  )
		  AND EXISTS (
		      SELECT 1 FROM relay_items i
		      WHERE i.job_id = j.id AND i.is_dir = 1 AND i.status = ?
		  )
		ORDER BY j.priority DESC, j.created_at ASC
		LIMIT 1
	`, JobStatusPending, JobStatusRunning, ItemStatusPending)
	j, err := scanJobRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return j, err
}

// HasPendingOrRunningFiles reports whether a job still has runnable or in-flight file items.
func (s *Store) HasPendingOrRunningFiles(jobID string) (bool, error) {
	var cnt int64
	err := s.db.QueryRow(`
		SELECT COUNT(1) FROM relay_items
		WHERE job_id = ? AND is_dir = 0 AND status IN (?, ?)
	`, jobID, ItemStatusPending, ItemStatusRunning).Scan(&cnt)
	return cnt > 0, err
}

// FinalizeJobIfDone transitions a job to COMPLETED (shredding credentials immediately)
// or FAILED (retaining credentials until TTL so users can retry) once no file items remain.
func (s *Store) FinalizeJobIfDone(jobID string) (finalized bool, finalStatus string, err error) {
	nowStr := formatTime(time.Now().UTC())
	tx, err := s.db.Begin()
	if err != nil {
		return false, "", err
	}
	defer func() { _ = tx.Rollback() }()

	var status, clientID string
	var failedItems int64
	err = tx.QueryRow(`SELECT status, client_id, failed_items FROM relay_jobs WHERE id = ?`, jobID).
		Scan(&status, &clientID, &failedItems)
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", ErrNotFound
	}
	if err != nil {
		return false, "", err
	}
	if status == JobStatusCompleted || status == JobStatusCancelled || status == JobStatusFailed ||
		status == JobStatusPaused || status == JobStatusPausedQuota || status == JobStatusScanning {
		return false, status, nil
	}

	var remaining int64
	if err := tx.QueryRow(`
		SELECT COUNT(1) FROM relay_items
		WHERE job_id = ? AND is_dir = 0 AND status IN (?, ?)
	`, jobID, ItemStatusPending, ItemStatusRunning).Scan(&remaining); err != nil {
		return false, "", err
	}
	if remaining > 0 {
		return false, status, nil
	}

	evType := EventJobCompleted
	newStatus := JobStatusCompleted
	if failedItems > 0 {
		newStatus = JobStatusFailed
		evType = EventJobFailed
	}

	if newStatus == JobStatusCompleted {
		_, err = tx.Exec(`
			UPDATE relay_jobs
			SET status = ?, cred_envelope_enc = NULL, cred_expires_at = NULL, updated_at = ?
			WHERE id = ?
		`, newStatus, nowStr, jobID)
	} else {
		_, err = tx.Exec(`
			UPDATE relay_jobs
			SET status = ?, updated_at = ?
			WHERE id = ?
		`, newStatus, nowStr, jobID)
	}
	if err != nil {
		return false, "", err
	}

	ev, err := s.insertEventTx(tx, jobID, clientID, evType, map[string]any{
		"status":       newStatus,
		"failed_items": failedItems,
	})
	if err != nil {
		return false, "", err
	}
	if err := tx.Commit(); err != nil {
		return false, "", err
	}
	s.emitEvent(ev)
	return true, newStatus, nil
}

// MarkJobTerminal forces a terminal job status. COMPLETED and CANCELLED shred
// credential envelopes atomically in the same transaction.
func (s *Store) MarkJobTerminal(jobID, status, lastErr string) error {
	nowStr := formatTime(time.Now().UTC())
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var clientID string
	err = tx.QueryRow(`SELECT client_id FROM relay_jobs WHERE id = ?`, jobID).Scan(&clientID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}

	if status == JobStatusCancelled {
		if _, err := tx.Exec(`
			UPDATE relay_items
			SET status = ?, updated_at = ?
			WHERE job_id = ? AND status IN (?, ?)
		`, ItemStatusCancelled, nowStr, jobID, ItemStatusPending, ItemStatusRunning); err != nil {
			return err
		}
	}

	shred := status == JobStatusCompleted || status == JobStatusCancelled
	if shred {
		_, err = tx.Exec(`
			UPDATE relay_jobs
			SET status = ?, last_error = ?, cred_envelope_enc = NULL, cred_expires_at = NULL, updated_at = ?
			WHERE id = ?
		`, status, lastErr, nowStr, jobID)
	} else {
		_, err = tx.Exec(`
			UPDATE relay_jobs
			SET status = ?, last_error = ?, updated_at = ?
			WHERE id = ?
		`, status, lastErr, nowStr, jobID)
	}
	if err != nil {
		return err
	}

	evType := EventJobUpdated
	switch status {
	case JobStatusCompleted:
		evType = EventJobCompleted
	case JobStatusCancelled:
		evType = EventJobCancelled
	case JobStatusFailed:
		evType = EventJobFailed
	}
	ev, err := s.insertEventTx(tx, jobID, clientID, evType, map[string]any{
		"status": status,
		"error":  lastErr,
	})
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.emitEvent(ev)
	return nil
}

// PauseJob transitions a PENDING/SCANNING/RUNNING job to PAUSED.
func (s *Store) PauseJob(jobID string) error {
	nowStr := formatTime(time.Now().UTC())
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var status, clientID string
	err = tx.QueryRow(`SELECT status, client_id FROM relay_jobs WHERE id = ?`, jobID).Scan(&status, &clientID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if status == JobStatusCompleted || status == JobStatusCancelled || status == JobStatusFailed {
		return ErrInvalidState
	}

	if _, err := tx.Exec(`UPDATE relay_jobs SET status = ?, updated_at = ? WHERE id = ?`, JobStatusPaused, nowStr, jobID); err != nil {
		return err
	}
	ev, err := s.insertEventTx(tx, jobID, clientID, EventJobUpdated, map[string]any{"status": JobStatusPaused})
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.emitEvent(ev)
	return nil
}

// PauseJobsByDriveAccount marks all active jobs belonging to driveAccountKey as PAUSED_QUOTA.
// Jobs belonging to other Google Drive accounts are untouched.
func (s *Store) PauseJobsByDriveAccount(driveAccountKey, fallbackJobID, reason string, resumeAfter *time.Time, lastErr string) error {
	nowStr := formatTime(time.Now().UTC())
	var resumeStr sql.NullString
	if resumeAfter != nil {
		resumeStr = sql.NullString{String: formatTime(resumeAfter.UTC()), Valid: true}
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	type target struct{ id, cid string }
	var targets []target

	if strings.TrimSpace(driveAccountKey) != "" {
		rows, err := tx.Query(`
			SELECT id, client_id FROM relay_jobs
			WHERE drive_account_key = ? AND status IN (?, ?)
		`, strings.TrimSpace(driveAccountKey), JobStatusPending, JobStatusRunning)
		if err != nil {
			return err
		}
		for rows.Next() {
			var t target
			if err := rows.Scan(&t.id, &t.cid); err != nil {
				_ = rows.Close()
				return err
			}
			targets = append(targets, t)
		}
		_ = rows.Close()
	} else {
		var cid string
		if err := tx.QueryRow(`SELECT client_id FROM relay_jobs WHERE id = ?`, fallbackJobID).Scan(&cid); err == nil {
			targets = append(targets, target{id: fallbackJobID, cid: cid})
		}
	}

	var events []RelayEvent
	for _, t := range targets {
		if _, err := tx.Exec(`
			UPDATE relay_jobs
			SET status = ?, pause_reason = ?, resume_after = ?, last_error = ?, updated_at = ?
			WHERE id = ?
		`, JobStatusPausedQuota, reason, resumeStr, lastErr, nowStr, t.id); err != nil {
			return err
		}
		ev, err := s.insertEventTx(tx, t.id, t.cid, EventJobPausedQuota, map[string]any{
			"status":       JobStatusPausedQuota,
			"pause_reason": reason,
			"resume_after": resumeAfter,
			"error":        lastErr,
		})
		if err != nil {
			return err
		}
		events = append(events, ev)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, ev := range events {
		s.emitEvent(ev)
	}
	return nil
}

// ResumeJob resumes a PAUSED or PAUSED_QUOTA job back to PENDING (requires intact credentials).
func (s *Store) ResumeJob(jobID string) error {
	nowStr := formatTime(time.Now().UTC())
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var status, clientID string
	var hasCred int
	err = tx.QueryRow(`SELECT status, client_id,
		(cred_envelope_enc IS NOT NULL AND length(cred_envelope_enc) > 0) AS has_credentials
		FROM relay_jobs WHERE id = ?`, jobID).
		Scan(&status, &clientID, &hasCred)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if status != JobStatusPaused && status != JobStatusPausedQuota {
		return ErrInvalidState
	}
	if hasCred == 0 {
		return ErrCredentialsMissing
	}

	if _, err := tx.Exec(`
		UPDATE relay_jobs
		SET status = ?, pause_reason = '', resume_after = NULL, updated_at = ?
		WHERE id = ?
	`, JobStatusPending, nowStr, jobID); err != nil {
		return err
	}
	ev, err := s.insertEventTx(tx, jobID, clientID, EventJobUpdated, map[string]any{"status": JobStatusPending})
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.emitEvent(ev)
	return nil
}

// ResumeDueQuotaJobs wakes PAUSED_QUOTA jobs whose resume_after <= now and credentials remain valid.
func (s *Store) ResumeDueQuotaJobs(now time.Time) (int64, error) {
	nowStr := formatTime(now.UTC())
	rows, err := s.db.Query(`
		SELECT id FROM relay_jobs
		WHERE status = ? AND resume_after IS NOT NULL AND resume_after <= ? AND cred_envelope_enc IS NOT NULL
	`, JobStatusPausedQuota, nowStr)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	_ = rows.Close()

	var count int64
	for _, id := range ids {
		if err := s.ResumeJob(id); err == nil {
			count++
		}
	}
	return count, nil
}

// RetryFailedItems resets FAILED items of a job back to PENDING (requires intact credentials).
func (s *Store) RetryFailedItems(jobID string) (int64, error) {
	nowStr := formatTime(time.Now().UTC())
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var status, clientID string
	var hasCred int
	err = tx.QueryRow(`SELECT status, client_id,
		(cred_envelope_enc IS NOT NULL AND length(cred_envelope_enc) > 0) AS has_credentials
		FROM relay_jobs WHERE id = ?`, jobID).
		Scan(&status, &clientID, &hasCred)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	if status != JobStatusFailed && status != JobStatusPaused && status != JobStatusPausedQuota {
		return 0, ErrInvalidState
	}
	if hasCred == 0 {
		return 0, ErrCredentialsMissing
	}

	res, err := tx.Exec(`
		UPDATE relay_items
		SET status = ?, error = '', updated_at = ?
		WHERE job_id = ? AND status = ?
	`, ItemStatusPending, nowStr, jobID, ItemStatusFailed)
	if err != nil {
		return 0, err
	}
	retried, _ := res.RowsAffected()
	if retried == 0 {
		return 0, ErrInvalidState
	}

	if _, err := tx.Exec(`
		UPDATE relay_jobs
		SET status = ?, failed_items = 0, last_error = '', pause_reason = '', resume_after = NULL, updated_at = ?
		WHERE id = ?
	`, JobStatusPending, nowStr, jobID); err != nil {
		return 0, err
	}
	ev, err := s.insertEventTx(tx, jobID, clientID, EventJobUpdated, map[string]any{
		"status":  JobStatusPending,
		"retried": retried,
	})
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.emitEvent(ev)
	return retried, nil
}

// UpdateJobPriority changes a job's scheduling priority.
func (s *Store) UpdateJobPriority(jobID string, priority int) error {
	nowStr := formatTime(time.Now().UTC())
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var clientID string
	err = tx.QueryRow(`SELECT client_id FROM relay_jobs WHERE id = ?`, jobID).Scan(&clientID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE relay_jobs SET priority = ?, updated_at = ? WHERE id = ?`, priority, nowStr, jobID); err != nil {
		return err
	}
	ev, err := s.insertEventTx(tx, jobID, clientID, EventJobUpdated, map[string]any{"priority": priority})
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.emitEvent(ev)
	return nil
}

// DeleteJob shreds credentials, deletes the job and cascaded items, and emits job.deleted.
func (s *Store) DeleteJob(jobID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var clientID string
	err = tx.QueryRow(`SELECT client_id FROM relay_jobs WHERE id = ?`, jobID).Scan(&clientID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM relay_jobs WHERE id = ?`, jobID); err != nil {
		return err
	}
	ev, err := s.insertEventTx(tx, jobID, clientID, EventJobDeleted, map[string]any{"id": jobID})
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.emitEvent(ev)
	return nil
}

// ListEventsSince returns ordered events with seq > sinceSeq scoped by clientID (or all for supervisors).
func (s *Store) ListEventsSince(sinceSeq int64, clientID string, includeAll bool, limit int) ([]RelayEvent, error) {
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	var rows *sql.Rows
	var err error
	if includeAll {
		rows, err = s.db.Query(`
			SELECT seq, job_id, client_id, event_type, payload_json, created_at
			FROM relay_events
			WHERE seq > ?
			ORDER BY seq ASC
			LIMIT ?
		`, sinceSeq, limit)
	} else {
		rows, err = s.db.Query(`
			SELECT seq, job_id, client_id, event_type, payload_json, created_at
			FROM relay_events
			WHERE seq > ? AND client_id = ?
			ORDER BY seq ASC
			LIMIT ?
		`, sinceSeq, clientID, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []RelayEvent
	for rows.Next() {
		var ev RelayEvent
		var created string
		if err := rows.Scan(&ev.Seq, &ev.JobID, &ev.ClientID, &ev.EventType, &ev.PayloadJSON, &created); err != nil {
			return nil, err
		}
		ev.CreatedAt = parseTime(created)
		out = append(out, ev)
	}
	return out, rows.Err()
}
