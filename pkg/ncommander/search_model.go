package ncommander

import "time"

// Dosya arama modeli (tasarım: docs/superpowers/specs/2026-12-18-dosya-arama-design.md §7.2–7.3).

// SearchRequest bir aramanın girdisi. Aliases boşsa bağlama katmanı kayıtlı
// rumuzları doldurur. DriveFolderID şimdilik bilgi amaçlıdır: Drive kökü
// RootPath'ten çözülür.
type SearchRequest struct {
	SourceKind    string        `json:"source_kind"`
	RootPath      string        `json:"root_path"`
	DriveFolderID string        `json:"drive_folder_id"`
	Query         string        `json:"query"`
	Aliases       []SearchAlias `json:"aliases"`
	IncludeDirs   bool          `json:"include_dirs"`
}

// SearchState bir aramanın durumu.
type SearchState string

const (
	SearchRunning   SearchState = "running"
	SearchDone      SearchState = "done"
	SearchCancelled SearchState = "cancelled"
	SearchError     SearchState = "error"
	SearchLimit     SearchState = "limit"
)

// "Aynı mı?" durumları (SearchItem.HashState).
const (
	SearchHashNone       = "none"
	SearchHashSame       = "same"
	SearchHashDifferent  = "different"
	SearchHashUnhashable = "unhashable"
	SearchHashError      = "error"
)

// İşlem durumları (SearchItem.OpState).
const (
	SearchOpNone    = ""
	SearchOpQueued  = "queued"
	SearchOpCopied  = "copied"
	SearchOpMoved   = "moved"
	SearchOpDeleted = "deleted"
	SearchOpFailed  = "failed"
)

// SearchItem tek bir arama sonucu. ID set içinde kararlı ve 1'den artandır.
type SearchItem struct {
	ID        int64      `json:"id"`
	Name      string     `json:"name"`
	FullPath  string     `json:"full_path"`
	RelPath   string     `json:"rel_path"`
	IsDir     bool       `json:"is_dir"`
	Size      int64      `json:"size"`
	Mtime     *time.Time `json:"mtime"`
	Ext       string     `json:"ext"`
	DriveID   string     `json:"drive_id"`
	MimeType  string     `json:"mime_type"`
	Md5       string     `json:"md5"`
	HashState string     `json:"hash_state"`
	GroupID   int        `json:"group_id"`
	OpState   string     `json:"op_state"`
}

// SearchSetView etkin aramanın özeti.
type SearchSetView struct {
	ID          string      `json:"id"`
	CreatedAt   time.Time   `json:"created_at"`
	Root        DiffRoot    `json:"root"`
	Query       string      `json:"query"`
	IncludeDirs bool        `json:"include_dirs"`
	State       SearchState `json:"state"`
	Error       string      `json:"error"`
	Dirs        int64       `json:"dirs"`
	Files       int64       `json:"files"`
	Matched     int64       `json:"matched"`
	FailedDirs  []ScanError `json:"failed_dirs"`
	TotalBytes  int64       `json:"total_bytes"`
	Version     uint64      `json:"version"`
}
