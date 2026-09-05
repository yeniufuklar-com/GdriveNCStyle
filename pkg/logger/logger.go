package logger

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type FileLogger struct {
	mu      sync.Mutex
	enabled bool
	logDir  string
}

func getLogDirPath() string {
	exe, err := os.Executable()
	if err == nil {
		return filepath.Join(filepath.Dir(exe), "logs")
	}
	return "logs"
}

func NewFileLogger(enabled bool) *FileLogger {
	return &FileLogger{
		enabled: enabled,
		logDir:  getLogDirPath(),
	}
}

func (fl *FileLogger) SetEnabled(enabled bool) {
	fl.mu.Lock()
	defer fl.mu.Unlock()
	fl.enabled = enabled
}

func (fl *FileLogger) IsEnabled() bool {
	fl.mu.Lock()
	defer fl.mu.Unlock()
	return fl.enabled
}

func (fl *FileLogger) Log(level string, message string) {
	fl.mu.Lock()
	defer fl.mu.Unlock()

	if !fl.enabled {
		return
	}

	if err := os.MkdirAll(fl.logDir, 0755); err != nil {
		return
	}

	today := time.Now().Format("2006-01-02")
	filename := filepath.Join(fl.logDir, fmt.Sprintf("%s.log", today))

	f, err := os.OpenFile(filename, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return
	}
	defer f.Close()

	timestamp := time.Now().Format("2006-01-02 15:04:05")
	logLine := fmt.Sprintf("%s - %s - %s\n", timestamp, level, message)

	_, _ = f.WriteString(logLine)
}
