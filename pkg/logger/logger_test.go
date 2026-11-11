package logger

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
)

func TestGetLogDirPath(t *testing.T) {
	logDir := getLogDirPath()
	if logDir == "" {
		t.Fatal("expected non-empty log directory path")
	}

	// The log directory lives in the application data directory (pinned to
	// a temp dir by TestMain).
	if expected := appdir.Path("logs"); logDir != expected {
		t.Errorf("expected logDir '%s', got '%s'", expected, logDir)
	}
}

func TestFileLogger_LogCreation(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "logger_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	fl := &FileLogger{
		enabled: true,
		logDir:  tempDir,
	}

	fl.Log("INFO", "Test log message")

	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatalf("failed to read log dir: %v", err)
	}

	if len(entries) == 0 {
		t.Fatal("expected log file to be created in logDir")
	}

	content, err := os.ReadFile(filepath.Join(tempDir, entries[0].Name()))
	if err != nil {
		t.Fatalf("failed to read created log file: %v", err)
	}

	if !strings.Contains(string(content), "Test log message") {
		t.Errorf("log file does not contain expected message: %s", string(content))
	}
}

func TestFileLogger_RetentionCleanup(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "logger_cleanup_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	fl := &FileLogger{
		enabled:  true,
		logDir:   tempDir,
		maxDays:  14,
		minLevel: "INFO",
	}

	// 1. Create an old log file (20 days old)
	oldLog := filepath.Join(tempDir, "2026-01-01.log")
	if err := os.WriteFile(oldLog, []byte("old log"), 0644); err != nil {
		t.Fatalf("failed to write old log: %v", err)
	}
	twentyDaysAgo := time.Now().AddDate(0, 0, -20)
	_ = os.Chtimes(oldLog, twentyDaysAgo, twentyDaysAgo)

	// 2. Create a recent log file (2 days old)
	recentLog := filepath.Join(tempDir, "2026-09-04.log")
	if err := os.WriteFile(recentLog, []byte("recent log"), 0644); err != nil {
		t.Fatalf("failed to write recent log: %v", err)
	}
	twoDaysAgo := time.Now().AddDate(0, 0, -2)
	_ = os.Chtimes(recentLog, twoDaysAgo, twoDaysAgo)

	// 3. Create a non-log file
	nonLog := filepath.Join(tempDir, "important.txt")
	if err := os.WriteFile(nonLog, []byte("keep me"), 0644); err != nil {
		t.Fatalf("failed to write non-log: %v", err)
	}
	_ = os.Chtimes(nonLog, twentyDaysAgo, twentyDaysAgo)

	fl.CleanOldLogs()

	// Verify old log is removed
	if _, err := os.Stat(oldLog); !os.IsNotExist(err) {
		t.Errorf("expected old log to be deleted")
	}

	// Verify recent log is kept
	if _, err := os.Stat(recentLog); os.IsNotExist(err) {
		t.Errorf("expected recent log to be kept")
	}

	// Verify non-log file is kept
	if _, err := os.Stat(nonLog); os.IsNotExist(err) {
		t.Errorf("expected non-log file to be kept")
	}
}

func TestFileLogger_SizeRotation(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "logger_rotation_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	fl := &FileLogger{
		enabled:     true,
		logDir:      tempDir,
		maxFileSize: 100, // Small limit for testing: 100 bytes
		minLevel:    "INFO",
	}

	// First log
	fl.Log("INFO", "Initial short line")

	// Verify initial log file exists
	today := time.Now().Format("2006-01-02")
	initialLog := filepath.Join(tempDir, fmt.Sprintf("%s.log", today))
	if _, err := os.Stat(initialLog); os.IsNotExist(err) {
		t.Fatalf("expected initial log %s to exist", initialLog)
	}

	// Make initial log exceed 100 bytes
	padding := strings.Repeat("A", 120)
	fl.Log("INFO", padding)

	// Next log should rotate to .1.log
	fl.Log("INFO", "Rotated line into part 1")

	part1Log := filepath.Join(tempDir, fmt.Sprintf("%s.1.log", today))
	if _, err := os.Stat(part1Log); os.IsNotExist(err) {
		t.Errorf("expected rotated log file %s to be created", part1Log)
	}
}

func TestFileLogger_LogLevelFiltering(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "logger_filter_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	fl := &FileLogger{
		enabled:  true,
		logDir:   tempDir,
		minLevel: "INFO",
	}

	// 1. DEBUG should be ignored when minLevel is INFO
	fl.Log("DEBUG", "Hidden debug detail")

	entries, err := os.ReadDir(tempDir)
	if err != nil {
		t.Fatalf("failed to read log dir: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("expected no log file to be created for ignored DEBUG log")
	}

	// 2. INFO should be written
	fl.Log("INFO", "Visible info message")

	entries, _ = os.ReadDir(tempDir)
	if len(entries) != 1 {
		t.Fatalf("expected 1 log file created, got %d", len(entries))
	}

	content, _ := os.ReadFile(filepath.Join(tempDir, entries[0].Name()))
	if strings.Contains(string(content), "Hidden debug detail") {
		t.Errorf("log file should NOT contain debug message")
	}
	if !strings.Contains(string(content), "Visible info message") {
		t.Errorf("log file should contain info message")
	}

	// 3. ERROR should also be written
	fl.Log("ERROR", "Visible error alert")
	content, _ = os.ReadFile(filepath.Join(tempDir, entries[0].Name()))
	if !strings.Contains(string(content), "Visible error alert") {
		t.Errorf("log file should contain error alert")
	}
}
