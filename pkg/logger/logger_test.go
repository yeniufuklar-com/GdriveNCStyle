package logger

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGetLogDirPath(t *testing.T) {
	logDir := getLogDirPath()
	if logDir == "" {
		t.Fatal("expected non-empty log directory path")
	}

	exe, err := os.Executable()
	if err == nil {
		expected := filepath.Join(filepath.Dir(exe), "logs")
		if !strings.EqualFold(logDir, expected) {
			t.Errorf("expected logDir '%s', got '%s'", expected, logDir)
		}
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
