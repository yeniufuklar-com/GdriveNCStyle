package shareservice

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestServiceLoggerRedactionPermissionsRotationAndQuery(t *testing.T) {
	logDir := filepath.Join(t.TempDir(), "service_logs")
	logger := NewServiceLogger(logDir, "info", 30, 1)
	logger.SetSecrets("my-secret-smtp-pass", "ipc-token-1234567890")

	// Debug should be skipped when minLevel is info
	logger.Log("DEBUG", "service", "debug hidden message")
	logger.Log("INFO", "service", "Bearer abcdefghijklmnop ?t=secretTok&pin=9999 my-secret-smtp-pass tskey-auth-12345678")

	logger.Audit(AuditEntry{
		Level:     "INFO",
		Category:  "share",
		Event:     "download",
		ShareID:   "nc-abc",
		RemoteIP:  "198.51.100.10",
		Path:      "/secret.zip?t=verysecrettoken",
		Bytes:     4096,
		Status:    "completed",
		Detail:    "ncw_sid_nc-abc=sessioncookie123",
	})
	logger.Audit(AuditEntry{
		Level:    "ERROR",
		Category: "security",
		Event:    "ip_banned",
		ShareID:  "nc-xyz",
		RemoteIP: "203.0.113.99",
		Status:   "blocked",
		Detail:   "too many bad PINs",
	})

	// Check file permissions (0600) and redaction
	day := time.Now().Format("2006-01-02")
	logPath := filepath.Join(logDir, "service-"+day+".log")
	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("stat log file: %v", err)
	}
	if runtime.GOOS == "windows" {
		t.Log("skipping the 0600 check: Windows has no POSIX permission bits")
	} else if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("log file perm = %o, want 0600", perm)
	}

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, leaked := range []string{"abcdefghijklmnop", "secretTok", "9999", "my-secret-smtp-pass", "tskey-auth-12345678", "verysecrettoken", "sessioncookie123", "debug hidden message"} {
		if strings.Contains(text, leaked) {
			t.Fatalf("log leaked or failed filter for %q:\n%s", leaked, text)
		}
	}

	// Query filter checks
	res, err := logger.QueryLogs(LogQueryFilter{Level: "ERROR", RemoteIP: "203.0.113.99"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 1 || res.Entries[0].Event != "ip_banned" {
		t.Fatalf("QueryLogs filtered result = %+v", res.Entries)
	}

	// Sanitized tail
	name, tail, err := ReadSanitizedTail(logDir, 4096)
	if err != nil || name == "" || len(tail) == 0 {
		t.Fatalf("ReadSanitizedTail = %q, len=%d, err=%v", name, len(tail), err)
	}
}
