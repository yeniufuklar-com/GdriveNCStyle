package logger

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type FileLogger struct {
	mu          sync.Mutex
	enabled     bool
	logDir      string
	maxDays     int
	maxFileSize int64
	minLevel    string
	dirChecked  bool
}

func getLogDirPath() string {
	exe, err := os.Executable()
	if err == nil {
		return filepath.Join(filepath.Dir(exe), "logs")
	}
	return "logs"
}

func parseLogLevel(level string) int {
	switch strings.ToUpper(strings.TrimSpace(level)) {
	case "DEBUG":
		return 0
	case "INFO":
		return 1
	case "WARNING", "WARN":
		return 2
	case "ERROR":
		return 3
	default:
		return 1
	}
}

func (fl *FileLogger) shouldLog(level string) bool {
	return parseLogLevel(level) >= parseLogLevel(fl.minLevel)
}

func NewFileLogger(enabled bool) *FileLogger {
	fl := &FileLogger{
		enabled:     enabled,
		logDir:      getLogDirPath(),
		maxDays:     14,
		maxFileSize: 10 * 1024 * 1024, // 10 MB
		minLevel:    "INFO",
	}

	if enabled {
		go fl.CleanOldLogs()
	}

	return fl
}

func (fl *FileLogger) SetEnabled(enabled bool) {
	fl.mu.Lock()
	fl.enabled = enabled
	fl.mu.Unlock()

	if enabled {
		go fl.CleanOldLogs()
	}
}

func (fl *FileLogger) IsEnabled() bool {
	fl.mu.Lock()
	defer fl.mu.Unlock()
	return fl.enabled
}

func (fl *FileLogger) SetMaxDays(days int) {
	fl.mu.Lock()
	defer fl.mu.Unlock()
	fl.maxDays = days
}

func (fl *FileLogger) SetMaxFileSize(bytes int64) {
	fl.mu.Lock()
	defer fl.mu.Unlock()
	fl.maxFileSize = bytes
}

func (fl *FileLogger) SetMinLevel(level string) {
	fl.mu.Lock()
	defer fl.mu.Unlock()
	fl.minLevel = level
}

func (fl *FileLogger) CleanOldLogs() {
	fl.mu.Lock()
	dir := fl.logDir
	maxDays := fl.maxDays
	fl.mu.Unlock()

	if maxDays <= 0 {
		return
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}

	cutoff := time.Now().AddDate(0, 0, -maxDays)

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".log") {
			continue
		}

		info, err := entry.Info()
		if err != nil {
			continue
		}

		if info.ModTime().Before(cutoff) {
			filePath := filepath.Join(dir, entry.Name())
			_ = os.Remove(filePath)
		}
	}
}

func (fl *FileLogger) getTargetLogFilePath() (string, error) {
	today := time.Now().Format("2006-01-02")
	basePath := filepath.Join(fl.logDir, fmt.Sprintf("%s.log", today))

	if fl.maxFileSize <= 0 {
		return basePath, nil
	}

	stat, err := os.Stat(basePath)
	if os.IsNotExist(err) || stat.Size() < fl.maxFileSize {
		return basePath, nil
	}

	for part := 1; part < 1000; part++ {
		partPath := filepath.Join(fl.logDir, fmt.Sprintf("%s.%d.log", today, part))
		pStat, pErr := os.Stat(partPath)
		if os.IsNotExist(pErr) || pStat.Size() < fl.maxFileSize {
			return partPath, nil
		}
	}

	return basePath, nil
}

func (fl *FileLogger) Log(level string, message string) {
	fl.mu.Lock()
	defer fl.mu.Unlock()

	if !fl.enabled {
		return
	}

	if !fl.shouldLog(level) {
		return
	}

	if !fl.dirChecked {
		if err := os.MkdirAll(fl.logDir, 0755); err != nil {
			fmt.Fprintf(os.Stderr, "[FileLogger ERROR] Log dizini olusturulamadi: %v\n", err)
			return
		}
		fl.dirChecked = true
	}

	filename, err := fl.getTargetLogFilePath()
	if err != nil {
		fmt.Fprintf(os.Stderr, "[FileLogger ERROR] Hedef log dosyasi belirlenemedi: %v\n", err)
		return
	}

	f, err := os.OpenFile(filename, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[FileLogger ERROR] Log dosyasi acilamadi (%s): %v\n", filename, err)
		return
	}
	defer f.Close()

	timestamp := time.Now().Format("2006-01-02 15:04:05")
	upperLevel := strings.ToUpper(strings.TrimSpace(level))
	logLine := fmt.Sprintf("%s [%s] %s\n", timestamp, upperLevel, message)

	if _, err := f.WriteString(logLine); err != nil {
		fmt.Fprintf(os.Stderr, "[FileLogger ERROR] Log satiri yazilamadi: %v\n", err)
	}
}
