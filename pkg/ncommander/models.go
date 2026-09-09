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
	ConflictOverwrite ConflictAction = "overwrite"
	ConflictSkip      ConflictAction = "skip"
	ConflictRename    ConflictAction = "rename"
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

// TransferProgress represents real-time batch and file progress
type TransferProgress struct {
	BytesTransferred int64   `json:"bytes_transferred"`
	TotalBytes       int64   `json:"total_bytes"`
	Percent          float64 `json:"percent"`
	CurrentFile      string  `json:"current_file"`
	CurrentIndex     int     `json:"current_index"`
	TotalFiles       int     `json:"total_files"`
	SpeedStr         string  `json:"speed_str"`
}

// CompareDiffItem represents an item differing in a panel comparison
type CompareDiffItem struct {
	Entry  FileEntry `json:"entry"`
	Side   string    `json:"side"`   // "left" or "right"
	Reason string    `json:"reason"` // "missing", "size", "date"
}
