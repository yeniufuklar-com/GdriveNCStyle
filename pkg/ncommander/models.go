package ncommander

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// FileSourceKind represents the type of file source backend
type FileSourceKind string

const (
	SourceLocal  FileSourceKind = "local"
	SourceGDrive FileSourceKind = "gdrive"
	SourceFTP    FileSourceKind = "ftp"
	SourceSFTP   FileSourceKind = "sftp"
)

// ConflictAction represents conflict resolution choices
type ConflictAction string

const (
	ConflictOverwrite       ConflictAction = "overwrite"
	ConflictAlwaysOverwrite ConflictAction = "always_overwrite"
	ConflictSkip            ConflictAction = "skip"
	ConflictSmartSkip       ConflictAction = "smart_skip"
	ConflictNewerOnly       ConflictAction = "newer_only"
	ConflictKeepBoth        ConflictAction = "keep_both"
	ConflictRename          ConflictAction = "rename"
	ConflictMD5Verify       ConflictAction = "md5_verify"
)

// FileEntry represents a file or directory in a panel
type FileEntry struct {
	Name        string     `json:"name"`
	FullPath    string     `json:"full_path"`
	IsDir       bool       `json:"is_dir"`
	Size        int64      `json:"size"`
	SizeDisplay string     `json:"size_display"`
	TypeLabel   string     `json:"type_label"`
	ModifiedUtc *time.Time `json:"modified_utc,omitempty"`
	ModTimeStr  string     `json:"mod_time_str"`
	Extension   string     `json:"extension"`
	DriveID     string     `json:"drive_id,omitempty"`     // Only for Google Drive
	MimeType    string     `json:"mime_type,omitempty"`    // Only for Google Drive
}

var sizeUnits = []string{"B", "KB", "MB", "GB", "TB"}

// FormatSizeDisplay converts byte count into human-readable format
func FormatSizeDisplay(size int64, isDir bool) string {
	if isDir {
		return ""
	}
	if size < 0 {
		return "0 B"
	}
	fSize := float64(size)
	unitIdx := 0
	for fSize >= 1024 && unitIdx < len(sizeUnits)-1 {
		fSize /= 1024
		unitIdx++
	}
	if unitIdx == 0 {
		return fmt.Sprintf("%.0f %s", fSize, sizeUnits[unitIdx])
	}
	return fmt.Sprintf("%.1f %s", fSize, sizeUnits[unitIdx])
}

// ComputeTypeLabel derives an Explorer/Commander-style label from the filename
func ComputeTypeLabel(name string, isDir bool) string {
	if isDir {
		return "Dosya Klasörü"
	}
	ext := strings.TrimPrefix(filepath.Ext(name), ".")
	if ext == "" {
		return "Dosya"
	}
	return strings.ToUpper(ext) + " Dosyası"
}

// OperationType represents copy or move
type OperationType string

const (
	OpCopy OperationType = "copy"
	OpMove OperationType = "move"
)

// TransferTask represents a single file transfer job within a batch
type TransferTask struct {
	SourceFs     FileSource
	SourcePath   string
	SourceName   string
	TargetFs     FileSource
	TargetDir    string
	RelativePath string
	Size         int64
	ModTime      *time.Time
	IsDir        bool
	Op           OperationType
}

// TransferScanEvent represents pre-transfer scanning status
type TransferScanEvent struct {
	CurrentFolder string `json:"current_folder"`
	FoundFiles    int64  `json:"found_files"`
	FoundBytes    int64  `json:"found_bytes"`
}

// TransferProgress represents real-time batch and file progress
type TransferProgress struct {
	BytesTransferred int64   `json:"bytes_transferred"`
	TotalBytes       int64   `json:"total_bytes"`
	Percent          float64 `json:"percent"`
	CurrentFile      string  `json:"current_file"`
	CurrentIndex     int     `json:"current_index"`
	TotalFiles       int     `json:"total_files"`
	SpeedStr         string  `json:"speed_str"`
	SpeedBps         float64 `json:"speed_bps"`
	ActiveWorkers    int     `json:"active_workers"`
	OpType           string  `json:"op_type"`
	SrcKind          string  `json:"src_kind"`
	TgtKind          string  `json:"tgt_kind"`
}

// TransferFinishEvent represents the final summary event of a transfer operation
type TransferFinishEvent struct {
	Processed      int64    `json:"processed"`
	Total          int64    `json:"total"`
	ProcessedBytes int64    `json:"processed_bytes"`
	TotalBytes     int64    `json:"total_bytes"`
	Stopped        bool     `json:"stopped"`
	OpType         string   `json:"op_type"`
	Errors         []string `json:"errors,omitempty"`
}

// TransferStatusSummary represents active state for polling/status inspection
type TransferStatusSummary struct {
	IsRunning      bool    `json:"is_running"`
	IsPaused       bool    `json:"is_paused"`
	Processed      int64   `json:"processed"`
	Total          int64   `json:"total"`
	ProcessedBytes int64   `json:"processed_bytes"`
	TotalBytes     int64   `json:"total_bytes"`
	SpeedStr       string  `json:"speed_str"`
	CurrentFile    string  `json:"current_file"`
	OpType         string  `json:"op_type"`
}

// CompareDiffItem represents an item differing in a panel comparison
type CompareDiffItem struct {
	Entry  FileEntry `json:"entry"`
	Side   string    `json:"side"`   // "left" or "right"
	Reason string    `json:"reason"` // "missing", "size", "date"
}
