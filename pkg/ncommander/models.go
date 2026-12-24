package ncommander

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

)

// FileSourceKind represents the type of file source backend
type FileSourceKind string

const (
	SourceLocal      FileSourceKind = "local"
	SourceGDrive     FileSourceKind = "gdrive"
	SourceGDriveLink FileSourceKind = "gdrive_link"
	SourceDropbox    FileSourceKind = "dropbox"
	SourceFTP        FileSourceKind = "ftp"
	SourceSFTP       FileSourceKind = "sftp"
	SourceNCShare    FileSourceKind = "ncshare"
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
	IsSymlink   bool       `json:"is_symlink,omitempty"`
	Size        int64      `json:"size"`
	SizeDisplay string     `json:"size_display"`
	TypeLabel   string     `json:"type_label"`
	ModifiedUtc *time.Time `json:"modified_utc,omitempty"`
	ModTimeStr  string     `json:"mod_time_str"`
	Extension   string     `json:"extension"`
	DriveID     string     `json:"drive_id,omitempty"`     // Only for Google Drive
	MimeType    string     `json:"mime_type,omitempty"`    // Only for Google Drive
	Md5Checksum string     `json:"md5_checksum,omitempty"` // MD5 digest for Google Drive / Hash-verified files
	ContentHash string     `json:"content_hash,omitempty"` // Dropbox content_hash (files only)
	SharedBy    string     `json:"shared_by,omitempty"`    // Only for Google Drive shared items
	IsVirtual   bool       `json:"is_virtual,omitempty"`   // Virtual folder marker (e.g. __shared_with_me__)

	// NCShare folder/file badge and sharing status fields
	IsShared         bool   `json:"is_shared,omitempty"`
	ShareID          string `json:"share_id,omitempty"`
	ShareActiveCount int    `json:"share_active_count,omitempty"`
	WebLinkShared    bool   `json:"weblink_shared,omitempty"`
	WebLinkShareID   string `json:"weblink_share_id,omitempty"`
	WebLinkCount     int    `json:"weblink_count,omitempty"`

	// Google Drive listings only: the stored name (Name may add an export
	// extension) and the ID of the listed folder.
	driveName, driveParentID string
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
	if size < 1024 {
		return fmt.Sprintf("%d B", size)
	}
	fSize := float64(size)
	unitIdx := 0
	for fSize >= 1024 && unitIdx < len(sizeUnits)-1 {
		fSize /= 1024
		unitIdx++
	}
	return fmt.Sprintf("%.2f %s", fSize, sizeUnits[unitIdx])
}

// ComputeTypeLabel derives an Explorer/Commander-style label from the filename
func ComputeTypeLabel(name string, isDir bool) string {
	if isDir {
		return "Dosya Klasörü"
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	if ext == "" {
		return "Dosya"
	}
	switch ext {
	case "txt":
		return "Metin Belgesi (.txt)"
	case "zip":
		return "ZIP Arşivi (.zip)"
	case "rar":
		return "RAR Arşivi (.rar)"
	case "7z":
		return "7-Zip Arşivi (.7z)"
	case "tar", "gz", "bz2", "xz":
		return "Sıkıştırılmış Arşiv (." + ext + ")"
	case "pdf":
		return "Adobe Acrobat Belgesi (.pdf)"
	case "doc", "docx":
		return "Microsoft Word Belgesi (." + ext + ")"
	case "xls", "xlsx":
		return "Microsoft Excel Çalışma Sayfası (." + ext + ")"
	case "ppt", "pptx":
		return "Microsoft PowerPoint Sunusu (." + ext + ")"
	case "png":
		return "PNG Resmi (.png)"
	case "jpg", "jpeg":
		return "JPEG Resmi (." + ext + ")"
	case "gif":
		return "GIF Resmi (.gif)"
	case "webp":
		return "WebP Resmi (.webp)"
	case "svg":
		return "SVG Vektör Grafiği (.svg)"
	case "bmp":
		return "Bitmap Resmi (.bmp)"
	case "mp3":
		return "MP3 Ses Dosyası (.mp3)"
	case "wav", "flac", "ogg", "m4a":
		return "Ses Dosyası (." + ext + ")"
	case "mp4", "mkv", "avi", "mov", "wmv":
		return "Video Dosyası (." + ext + ")"
	case "exe":
		return "Uygulama (.exe)"
	case "dll":
		return "Dinamik Bağlantı Kitaplığı (.dll)"
	case "iso":
		return "Disk Görüntüsü (.iso)"
	case "json":
		return "JSON Kaynak Dosyası (.json)"
	case "xml":
		return "XML Belgesi (.xml)"
	case "html", "htm":
		return "HTML Belgesi (." + ext + ")"
	case "css":
		return "CSS Stil Sayfası (.css)"
	case "js":
		return "JavaScript Dosyası (.js)"
	case "ts":
		return "TypeScript Dosyası (.ts)"
	case "go":
		return "Go Kaynak Dosyası (.go)"
	case "py":
		return "Python Kaynak Dosyası (.py)"
	case "sh":
		return "Kabuk Betiği (.sh)"
	case "bat", "cmd":
		return "Windows Komut Dosyası (." + ext + ")"
	default:
		return strings.ToUpper(ext) + " Dosyası (." + ext + ")"
	}
}

// OperationType represents copy, move or (queued) delete
type OperationType string

const (
	OpCopy OperationType = "copy"
	OpMove OperationType = "move"
	// OpDelete: a queued delete job (§12.2). It has no target (TgtFs nil,
	// tgt_kind ""): local items go to the OS trash, Drive items to the
	// Drive trash, FTP/SFTP/NCShare items are deleted permanently.
	OpDelete OperationType = "delete"
)

// parseJobOp maps a stored op_type to its OperationType ("" is a legacy
// copy record). An unknown value is an error: it is never run as a copy.
func parseJobOp(s string) (OperationType, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", string(OpCopy):
		return OpCopy, nil
	case string(OpMove):
		return OpMove, nil
	case string(OpDelete):
		return OpDelete, nil
	}
	return "", fmt.Errorf("bilinmeyen iş türü: %q", s)
}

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
	// Diff list jobs only (§12.3; nil otherwise): Snapshot is verified
	// before a move deletes (or moves) the source, TargetSnapshot before an
	// existing target is overwritten.
	Snapshot       *ItemSnapshot
	TargetSnapshot *ItemSnapshot
	// TargetName (files only, "" = derived from SourceName): the name the
	// file is written under in TargetDir (a diff list overwrite keeps the
	// target's own raw name).
	TargetName string
	// skipReason: set by the scanner for an item that failed its snapshot
	// check before any work (a folder item, a vanished item); the worker
	// records it SKIPPED and runs nothing.
	skipReason string
	// refusal: the scan could not tell which file is meant; the worker
	// records the item FAILED with this message.
	refusal string
	// sourceID: the listed Drive file; it is read, proven and deleted by this
	// ID. listed is its listing entry.
	sourceID string
	listed   *FileEntry
	// twin: other entries of the Drive folder have the same path.
	twin bool
}

// readPath is what the source file is read and deleted by. SourcePath stays
// the readable path used for names, records and folder bookkeeping.
func (t TransferTask) readPath() string {
	if t.sourceID != "" {
		return "id:" + t.sourceID
	}
	return t.SourcePath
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
	QueuedJobs       int     `json:"queued_jobs"`
	// WP3: auto concurrency mode only (omitted in fixed mode): the current
	// limit of the job's gate and its cap (the slider value), e.g. 5/12.
	ConcurrencyMode  string `json:"concurrency_mode,omitempty"`
	ConcurrencyLimit int    `json:"concurrency_limit,omitempty"`
	ConcurrencyMax   int    `json:"concurrency_max,omitempty"`
	// ServerToServer: an FXP transfer runs whose progress cannot be read;
	// RunningFiles is set only then.
	ServerToServer bool `json:"server_to_server,omitempty"`
	RunningFiles   int  `json:"running_files,omitempty"`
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
	QueuedJobs     int      `json:"queued_jobs"`
	// HaltCode / HaltMessageKey are set when the (last) job was halted by a
	// permanent error class (WP1); see JobHaltedEvent. Empty otherwise.
	HaltCode       string `json:"halt_code,omitempty"`
	HaltMessageKey string `json:"halt_message_key,omitempty"`
	// HaltResumeAfter (WP4): RFC3339 time from which a job paused by a daily
	// limit may be resumed; empty otherwise.
	HaltResumeAfter string `json:"halt_resume_after,omitempty"`
	// HaltReason / HaltPaused / HaltDailyUsed / HaltDailyLimit mirror the
	// JobHaltedEvent fields so the finished card can tell the app's own daily
	// soft limit (reason daily_soft_limit) from a limit Google reported, and
	// a resumable pause from a permanent halt.
	HaltReason     string `json:"halt_reason,omitempty"`
	HaltPaused     bool   `json:"halt_paused,omitempty"`
	HaltDailyUsed  int64  `json:"halt_daily_used,omitempty"`
	HaltDailyLimit int64  `json:"halt_daily_limit,omitempty"`
	// Skipped: items of the (last) job that failed their re-verification
	// against the diff list snapshot and were left untouched (§12.3). They
	// are not errors.
	Skipped int64 `json:"skipped,omitempty"`
}

// JobHaltedEvent is emitted as "nc:job_halted" when a permanent error class
// (Drive full, daily limit, revoked authorization, repeated permission
// denial) stops a job (plan WP1). No new task is started after it; tasks
// already in flight finish on their own. Tasks that never ran are not marked
// FAILED and the job record stays PENDING, so the remainder can be resumed.
type JobHaltedEvent struct {
	JobID       string   `json:"job_id"`
	OpType      string   `json:"op_type"`
	Code        string   `json:"code"`        // gdrive.ErrorClass code: storage_full, daily_limit, permission_denied, auth_invalid
	MessageKey  string   `json:"message_key"` // i18n key: nc_halt_storage_full, nc_halt_daily_limit, nc_halt_permission, nc_halt_auth
	Reason      string   `json:"reason,omitempty"`
	Error       string   `json:"error,omitempty"`
	Failed      int      `json:"failed"`                 // tasks attempted and failed so far
	FailedFiles []string `json:"failed_files,omitempty"` // first failed files (at most 10)
	Processed   int64    `json:"processed"`
	Total       int64    `json:"total"` // tasks discovered so far (scan stops on halt)
	// Paused (WP4, §8-D2): the job is PAUSED_QUOTA (daily limit / Drive full)
	// and can be resumed from where it stopped. ResumeAfter (RFC3339) is when
	// the user will be asked to resume it; empty for Drive full (manual).
	Paused      bool   `json:"paused,omitempty"`
	ResumeAfter string `json:"resume_after,omitempty"`
	// DailyUsed / DailyLimit: the account's last-24h upload total and the
	// configured soft limit when the app's own daily soft limit paused the
	// job (Reason daily_soft_limit); zero otherwise.
	DailyUsed  int64 `json:"daily_used,omitempty"`
	DailyLimit int64 `json:"daily_limit,omitempty"`
	resumeAt   time.Time
}

// TransferStatusSummary represents active state for polling/status inspection
type TransferStatusSummary struct {
	IsRunning      bool   `json:"is_running"`
	IsPaused       bool   `json:"is_paused"`
	Processed      int64  `json:"processed"`
	Total          int64  `json:"total"`
	ProcessedBytes int64  `json:"processed_bytes"`
	TotalBytes     int64  `json:"total_bytes"`
	SpeedStr       string `json:"speed_str"`
	CurrentFile    string `json:"current_file"`
	OpType         string `json:"op_type"`
	QueuedJobs     int    `json:"queued_jobs"`
	ActiveJobID    string `json:"active_job_id"`
}

// DeleteProgressEvent is emitted as "nc:delete-progress" during long-running deletions.
type DeleteProgressEvent struct {
	Phase        string `json:"phase"`
	ItemName     string `json:"item_name"`
	CurrentItem  string `json:"current_item,omitempty"`
	DeletedCount int64  `json:"deleted_count"`
	TotalItems   int    `json:"total_items"`
	Permanent    bool   `json:"permanent"`
	SourceKind   string `json:"source_kind"`
}

type countingReader struct {
	reader      io.Reader
	transferred int64
	total       int64
	onProgress  func(transferred int64, total int64)
}

func (cr *countingReader) Read(p []byte) (int, error) {
	n, err := cr.reader.Read(p)
	if n > 0 {
		cr.transferred += int64(n)
		if cr.onProgress != nil {
			cr.onProgress(cr.transferred, cr.total)
		}
	}
	return n, err
}
