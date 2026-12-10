package shareservice

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
)

const ServiceLogsDirName = "service_logs"

// AuditEntry represents a structured JSONL audit/service event.
type AuditEntry struct {
	Timestamp time.Time `json:"ts"`
	Level     string    `json:"level"`
	Category  string    `json:"category"` // "service", "share", "security", "tunnel", "mail"
	Event     string    `json:"event"`
	ShareID   string    `json:"share_id,omitempty"`
	ShareName string    `json:"share_name,omitempty"`
	ShareKind string    `json:"share_kind,omitempty"`
	RemoteIP  string    `json:"remote_ip,omitempty"`
	Path      string    `json:"path,omitempty"`
	Bytes     int64     `json:"bytes,omitempty"`
	Status    string    `json:"status,omitempty"`
	Detail    string    `json:"detail,omitempty"`
}

// LogQueryFilter filters structured service logs for UI inspection.
type LogQueryFilter struct {
	Level    string `json:"level,omitempty"`
	Category string `json:"category,omitempty"`
	ShareID  string `json:"share_id,omitempty"`
	RemoteIP string `json:"remote_ip,omitempty"`
	Query    string `json:"query,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

// LogQueryResult returns matched audit/log entries and directory info.
type LogQueryResult struct {
	Entries []AuditEntry `json:"entries"`
	LogDir  string       `json:"log_dir"`
	Total   int          `json:"total"`
}

var (
	reBearerSecret = regexp.MustCompile(`(?i)(Bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
	reQuerySecret  = regexp.MustCompile(`(?i)([?&](?:t|token|pin)=)[^&\s"']+`)
	reHeaderPIN    = regexp.MustCompile(`(?i)(X-NCShare-PIN\s*[:=]\s*)[^\s,;]+`)
	reCookieSecret = regexp.MustCompile(`(?i)(ncw_(?:sid|tok|pin)_[A-Za-z0-9_-]+=)[^;\s"']+`)
	reTSAuthKey    = regexp.MustCompile(`tskey-[A-Za-z0-9_-]{8,}`)
	reCFToken      = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{16,}\b`)
	reEncPrefix    = regexp.MustCompile(`enc:v1:[A-Za-z0-9+/=]{8,}`)
)

// RedactSensitive masks tokens, PINs, session cookies, tunnel keys, and encrypted blobs.
func RedactSensitive(input string, extraSecrets ...string) string {
	out := input
	if out == "" {
		return ""
	}
	for _, sec := range extraSecrets {
		if len(sec) >= 4 {
			out = strings.ReplaceAll(out, sec, "[REDACTED]")
		}
	}
	out = reBearerSecret.ReplaceAllString(out, "${1}[REDACTED]")
	out = reQuerySecret.ReplaceAllString(out, "${1}[REDACTED]")
	out = reHeaderPIN.ReplaceAllString(out, "${1}[REDACTED]")
	out = reCookieSecret.ReplaceAllString(out, "${1}[REDACTED]")
	out = reTSAuthKey.ReplaceAllString(out, "[REDACTED_TSKEY]")
	out = reCFToken.ReplaceAllString(out, "[REDACTED_TOKEN]")
	out = reEncPrefix.ReplaceAllString(out, "[REDACTED_SECRET]")
	return out
}

// ServiceLogger writes dedicated human-readable .log files and structured .jsonl audit files
// under <data_dir>/service_logs with 0600 permissions and sensitive-field redaction.
type ServiceLogger struct {
	mu            sync.Mutex
	logDir        string
	minLevel      string
	retentionDays int
	maxFileSize   int64
	secrets       []string
	dirChecked    bool
}

// NewServiceLogger creates a logger rooted at <appdir>/service_logs (or customDir if non-empty).
func NewServiceLogger(customDir string, minLevel string, retentionDays int, maxSizeMB int) *ServiceLogger {
	dir := strings.TrimSpace(customDir)
	if dir == "" {
		dir = filepath.Join(appdir.Dir(), ServiceLogsDirName)
	}
	if retentionDays <= 0 {
		retentionDays = 30
	}
	if maxSizeMB <= 0 {
		maxSizeMB = 10
	}
	sl := &ServiceLogger{
		logDir:        dir,
		minLevel:      normalizeServiceLogLevel(minLevel),
		retentionDays: retentionDays,
		maxFileSize:   int64(maxSizeMB) * 1024 * 1024,
	}
	go sl.CleanOldLogs()
	return sl
}

func normalizeServiceLogLevel(lvl string) string {
	switch strings.ToUpper(strings.TrimSpace(lvl)) {
	case "DEBUG":
		return "DEBUG"
	case "WARNING", "WARN":
		return "WARN"
	case "ERROR":
		return "ERROR"
	default:
		return "INFO"
	}
}

func serviceLogSeverity(lvl string) int {
	switch normalizeServiceLogLevel(lvl) {
	case "DEBUG":
		return 0
	case "INFO":
		return 1
	case "WARN":
		return 2
	case "ERROR":
		return 3
	default:
		return 1
	}
}

// UpdateSettings updates level, retention, and rotation size dynamically.
func (l *ServiceLogger) UpdateSettings(minLevel string, retentionDays int, maxSizeMB int) {
	l.mu.Lock()
	l.minLevel = normalizeServiceLogLevel(minLevel)
	if retentionDays > 0 {
		l.retentionDays = retentionDays
	}
	if maxSizeMB > 0 {
		l.maxFileSize = int64(maxSizeMB) * 1024 * 1024
	}
	l.mu.Unlock()
	go l.CleanOldLogs()
}

// SetSecrets registers runtime secret strings (e.g. SMTP password, IPC token) to always redact.
func (l *ServiceLogger) SetSecrets(secrets ...string) {
	l.mu.Lock()
	cleaned := make([]string, 0, len(secrets))
	for _, s := range secrets {
		if strings.TrimSpace(s) != "" {
			cleaned = append(cleaned, s)
		}
	}
	l.secrets = cleaned
	l.mu.Unlock()
}

// Dir returns the service_logs directory path.
func (l *ServiceLogger) Dir() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.logDir
}

func (l *ServiceLogger) ensureDirLocked() error {
	if l.dirChecked {
		return nil
	}
	if err := os.MkdirAll(l.logDir, 0o700); err != nil {
		return err
	}
	l.dirChecked = true
	return nil
}

func (l *ServiceLogger) targetFileLocked(prefix, ext string, now time.Time) string {
	day := now.Format("2006-01-02")
	base := filepath.Join(l.logDir, fmt.Sprintf("%s-%s.%s", prefix, day, ext))
	if l.maxFileSize <= 0 {
		return base
	}
	if st, err := os.Stat(base); os.IsNotExist(err) || (err == nil && st.Size() < l.maxFileSize) {
		return base
	}
	for part := 1; part < 1000; part++ {
		cand := filepath.Join(l.logDir, fmt.Sprintf("%s-%s.%d.%s", prefix, day, part, ext))
		if st, err := os.Stat(cand); os.IsNotExist(err) || (err == nil && st.Size() < l.maxFileSize) {
			return cand
		}
	}
	return base
}

func (l *ServiceLogger) appendLineLocked(filePath, line string) {
	f, err := os.OpenFile(filePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = f.WriteString(line)
	_ = f.Close()
	_ = os.Chmod(filePath, 0o600)
}

// Log writes a human-readable line to service-YYYY-MM-DD.log and mirrors non-debug events to audit JSONL.
func (l *ServiceLogger) Log(level, category, msg string) {
	if l == nil {
		return
	}
	normLevel := normalizeServiceLogLevel(level)
	if strings.TrimSpace(category) == "" {
		category = "service"
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if serviceLogSeverity(normLevel) < serviceLogSeverity(l.minLevel) {
		return
	}
	if err := l.ensureDirLocked(); err != nil {
		return
	}
	now := time.Now()
	cleanMsg := RedactSensitive(msg, l.secrets...)
	line := fmt.Sprintf("%s [%s] [%s] %s\n", now.Format("2006-01-02 15:04:05"), normLevel, category, cleanMsg)
	l.appendLineLocked(l.targetFileLocked("service", "log", now), line)
}

// Audit writes a structured AuditEntry to audit-YYYY-MM-DD.jsonl and a readable summary to service-YYYY-MM-DD.log.
func (l *ServiceLogger) Audit(entry AuditEntry) {
	if l == nil {
		return
	}
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now()
	}
	entry.Level = normalizeServiceLogLevel(entry.Level)
	if strings.TrimSpace(entry.Category) == "" {
		entry.Category = "service"
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if serviceLogSeverity(entry.Level) < serviceLogSeverity(l.minLevel) {
		return
	}
	if err := l.ensureDirLocked(); err != nil {
		return
	}

	secrets := l.secrets
	entry.Path = RedactSensitive(entry.Path, secrets...)
	entry.Detail = RedactSensitive(entry.Detail, secrets...)
	entry.ShareName = RedactSensitive(entry.ShareName, secrets...)

	if raw, err := json.Marshal(entry); err == nil {
		l.appendLineLocked(l.targetFileLocked("audit", "jsonl", entry.Timestamp), string(raw)+"\n")
	}

	parts := []string{entry.Event}
	if entry.ShareID != "" {
		parts = append(parts, "share="+entry.ShareID)
	}
	if entry.RemoteIP != "" {
		parts = append(parts, "ip="+entry.RemoteIP)
	}
	if entry.Path != "" {
		parts = append(parts, "path="+entry.Path)
	}
	if entry.Bytes > 0 {
		parts = append(parts, fmt.Sprintf("bytes=%d", entry.Bytes))
	}
	if entry.Status != "" {
		parts = append(parts, "status="+entry.Status)
	}
	if entry.Detail != "" {
		parts = append(parts, entry.Detail)
	}
	line := fmt.Sprintf("%s [%s] [%s] %s\n", entry.Timestamp.Format("2006-01-02 15:04:05"), entry.Level, entry.Category, strings.Join(parts, " | "))
	l.appendLineLocked(l.targetFileLocked("service", "log", entry.Timestamp), line)
}

// CleanOldLogs removes .log and .jsonl files older than retentionDays.
func (l *ServiceLogger) CleanOldLogs() {
	l.mu.Lock()
	dir := l.logDir
	days := l.retentionDays
	l.mu.Unlock()

	if days <= 0 || dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -days)
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := strings.ToLower(ent.Name())
		if !strings.HasSuffix(name, ".log") && !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		info, err := ent.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, ent.Name()))
		}
	}
}

// QueryLogs reads structured audit logs from service_logs/ matching filter (newest first).
func (l *ServiceLogger) QueryLogs(filter LogQueryFilter) (*LogQueryResult, error) {
	return QueryLogsFromDir(l.Dir(), filter)
}

// QueryLogsFromDir reads audit-*.jsonl entries from logDir matching filter (newest first).
func QueryLogsFromDir(logDir string, filter LogQueryFilter) (*LogQueryResult, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}

	res := &LogQueryResult{
		Entries: []AuditEntry{},
		LogDir:  logDir,
	}
	entries, err := os.ReadDir(logDir)
	if err != nil {
		if os.IsNotExist(err) {
			return res, nil
		}
		return res, err
	}

	var files []os.FileInfo
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if strings.HasPrefix(name, "audit-") && strings.HasSuffix(name, ".jsonl") {
			if info, err := ent.Info(); err == nil {
				files = append(files, info)
			}
		}
	}
	// Newest files first by name/modtime
	sort.Slice(files, func(i, j int) bool {
		if files[i].ModTime().Equal(files[j].ModTime()) {
			return files[i].Name() > files[j].Name()
		}
		return files[i].ModTime().After(files[j].ModTime())
	})

	lvlFilter := strings.ToUpper(strings.TrimSpace(filter.Level))
	if lvlFilter == "WARNING" {
		lvlFilter = "WARN"
	}
	catFilter := strings.ToLower(strings.TrimSpace(filter.Category))
	sidFilter := strings.TrimSpace(filter.ShareID)
	ipFilter := strings.TrimSpace(filter.RemoteIP)
	qFilter := strings.ToLower(strings.TrimSpace(filter.Query))

	matches := func(e AuditEntry) bool {
		if lvlFilter != "" && lvlFilter != "ALL" && normalizeServiceLogLevel(e.Level) != lvlFilter {
			return false
		}
		if catFilter != "" && catFilter != "all" && strings.ToLower(e.Category) != catFilter {
			return false
		}
		if sidFilter != "" && e.ShareID != sidFilter {
			return false
		}
		if ipFilter != "" && !strings.Contains(e.RemoteIP, ipFilter) {
			return false
		}
		if qFilter != "" {
			hay := strings.ToLower(e.Event + " " + e.ShareID + " " + e.ShareName + " " + e.RemoteIP + " " + e.Path + " " + e.Status + " " + e.Detail)
			if !strings.Contains(hay, qFilter) {
				return false
			}
		}
		return true
	}

	var collected []AuditEntry
	for _, fi := range files {
		p := filepath.Join(logDir, fi.Name())
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		var fileEntries []AuditEntry
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			var e AuditEntry
			if err := json.Unmarshal(scanner.Bytes(), &e); err == nil {
				if matches(e) {
					fileEntries = append(fileEntries, e)
				}
			}
		}
		_ = f.Close()

		// Reverse within file so newest comes first
		for i := len(fileEntries) - 1; i >= 0; i-- {
			collected = append(collected, fileEntries[i])
			if len(collected) >= limit {
				break
			}
		}
		if len(collected) >= limit {
			break
		}
	}

	sort.SliceStable(collected, func(i, j int) bool {
		return collected[i].Timestamp.After(collected[j].Timestamp)
	})
	if len(collected) > limit {
		collected = collected[:limit]
	}
	res.Entries = collected
	res.Total = len(collected)
	return res, nil
}

// ReadSanitizedTail returns the newest service-*.log filename and up to maxBytes of its tail (redacted).
func ReadSanitizedTail(logDir string, maxBytes int, extraSecrets ...string) (string, []byte, error) {
	if maxBytes <= 0 {
		maxBytes = 2048 * 1024
	}
	entries, err := os.ReadDir(logDir)
	if err != nil {
		return "", nil, err
	}
	var logFiles []os.FileInfo
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if strings.HasPrefix(name, "service-") && strings.HasSuffix(name, ".log") {
			if info, err := ent.Info(); err == nil {
				logFiles = append(logFiles, info)
			}
		}
	}
	if len(logFiles) == 0 {
		return "", nil, os.ErrNotExist
	}
	sort.Slice(logFiles, func(i, j int) bool {
		return logFiles[i].ModTime().After(logFiles[j].ModTime())
	})

	latest := logFiles[0]
	fullPath := filepath.Join(logDir, latest.Name())
	f, err := os.Open(fullPath)
	if err != nil {
		return "", nil, err
	}
	defer f.Close()

	size := latest.Size()
	if size > int64(maxBytes) {
		if _, err := f.Seek(size-int64(maxBytes), 0); err != nil {
			return "", nil, err
		}
	}
	data := make([]byte, 0, minInt(int(size), maxBytes))
	buf := make([]byte, 32*1024)
	for {
		n, rerr := f.Read(buf)
		if n > 0 {
			data = append(data, buf[:n]...)
			if len(data) >= maxBytes {
				data = data[len(data)-maxBytes:]
				break
			}
		}
		if rerr != nil {
			break
		}
	}
	clean := RedactSensitive(string(data), extraSecrets...)
	return latest.Name(), []byte(clean), nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
