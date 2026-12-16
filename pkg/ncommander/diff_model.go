package ncommander

import "time"

// Karşılaştırma sabitleri (tek yerde tanımlanır).
const (
	DiffMtimeTolerance    = 2 * time.Second
	DiffFTPMtimeTolerance = 60 * time.Second
	DiffConflictWindow    = 10 * time.Second
)

// DiffStatus bir fark öğesinin durumunu belirtir.
type DiffStatus string

const (
	DiffLeftOnly     DiffStatus = "left_only"
	DiffRightOnly    DiffStatus = "right_only"
	DiffModified     DiffStatus = "modified"
	DiffConflict     DiffStatus = "conflict"
	DiffNameConflict DiffStatus = "name_conflict"
	DiffUnknown      DiffStatus = "unknown"
	DiffUncomparable DiffStatus = "uncomparable"
	DiffDuplicate    DiffStatus = "duplicate"
)

// Actionable yalnızca işleme girebilen durumlar için true döner.
func (s DiffStatus) Actionable() bool {
	switch s {
	case DiffLeftOnly, DiffRightOnly, DiffModified, DiffConflict:
		return true
	}
	return false
}

// DiffSide karşılaştırmanın sol/sağ tarafı.
type DiffSide string

const (
	DiffSideLeft  DiffSide = "left"
	DiffSideRight DiffSide = "right"
)

// Other karşı tarafı döner.
func (s DiffSide) Other() DiffSide {
	if s == DiffSideLeft {
		return DiffSideRight
	}
	return DiffSideLeft
}

// DiffMeta bir tarafın öğe bilgisi.
type DiffMeta struct {
	FullPath string     `json:"full_path"`
	IsDir    bool       `json:"is_dir"`
	Size     int64      `json:"size"`
	Mtime    *time.Time `json:"mtime"`
	Md5      string     `json:"md5"`
	DriveID  string     `json:"drive_id"`
	MimeType string     `json:"mime_type"`
}

// ItemSnapshot bir kuyruk öğesinin karşılaştırma anındaki görüntüsü (§12.3):
// işlemden hemen önce öğe yeniden okunup bununla karşılaştırılır. Klasörlerde
// Subtree* alanları alt ağacın dosya/klasör sayısı ve toplam baytıdır.
type ItemSnapshot struct {
	IsDir         bool   `json:"is_dir"`
	Size          int64  `json:"size"`
	MtimeUnixNano int64  `json:"mtime_unix_nano"`
	Md5           string `json:"md5"`
	SubtreeFiles  int64  `json:"subtree_files"`
	SubtreeDirs   int64  `json:"subtree_dirs"`
	SubtreeBytes  int64  `json:"subtree_bytes"`
}

// DiffItem fark listesindeki tek öğe. NewerSide: left|right|equal|unknown.
type DiffItem struct {
	RelPath      string     `json:"rel_path"`
	Name         string     `json:"name"`
	IsDir        bool       `json:"is_dir"`
	Status       DiffStatus `json:"status"`
	NewerSide    string     `json:"newer_side"`
	Left         *DiffMeta  `json:"left"`
	Right        *DiffMeta  `json:"right"`
	SubtreeFiles int64      `json:"subtree_files"`
	SubtreeDirs  int64      `json:"subtree_dirs"`
	SubtreeBytes int64      `json:"subtree_bytes"`
	LockedBy     string     `json:"locked_by,omitempty"`
}

// DiffRoot karşılaştırılan kök.
type DiffRoot struct {
	SourceKind string `json:"source_kind"`
	RootPath   string `json:"root_path"`
	Display    string `json:"display"`
}

// DiffSummary sonuç özeti.
type DiffSummary struct {
	Counts         map[DiffStatus]int64 `json:"counts"`
	Bytes          map[DiffStatus]int64 `json:"bytes"`
	SameFiles      int64                `json:"same_files"`
	SameDirs       int64                `json:"same_dirs"`
	// ModifiedNewerLeft/Right: "modified" items whose newer side is known.
	ModifiedNewerLeft  int64 `json:"modified_newer_left"`
	ModifiedNewerRight int64 `json:"modified_newer_right"`
	Skipped        int64                `json:"skipped"`
	UnreadableDirs int64                `json:"unreadable_dirs"`
}

// DiffState bir DiffSet'in yaşam döngüsü durumu.
type DiffState string

const (
	DiffStateScanning  DiffState = "scanning"
	DiffStateReady     DiffState = "ready"
	DiffStateStale     DiffState = "stale"
	DiffStateCancelled DiffState = "cancelled"
	DiffStateFailed    DiffState = "failed"
	// DiffStateCleared yalnızca nc:diff_changed olayında: liste kaldırıldı.
	DiffStateCleared DiffState = "cleared"
)

// ScanError tarama sırasında okunamayan yer.
type ScanError struct {
	Side    DiffSide `json:"side"`
	RelPath string   `json:"rel_path"`
	Message string   `json:"message"`
}

// DiffOptions karşılaştırma seçenekleri.
type DiffOptions struct {
	ContentVerify bool `json:"content_verify"`
}

// DiffSet tek bir karşılaştırmanın sonucu.
type DiffSet struct {
	ID         string         `json:"id"`
	CreatedAt  time.Time      `json:"created_at"`
	Left       DiffRoot       `json:"left"`
	Right      DiffRoot       `json:"right"`
	Profile    CompareProfile `json:"profile"`
	Options    DiffOptions    `json:"options"`
	Items      []DiffItem     `json:"items"`
	Summary    DiffSummary    `json:"summary"`
	State      DiffState      `json:"state"`
	ScanErrors []ScanError    `json:"scan_errors"`

	// SameFilesPerDir[side][relDir] = klasörün doğrudan altındaki aynı dosya sayısı.
	SameFilesPerDir map[DiffSide]map[string]int64 `json:"-"`
	// ChildCount[side][relDir] = o taraftaki doğrudan çocuk sayısı.
	ChildCount map[DiffSide]map[string]int64 `json:"-"`
	// DirPaths[side][relDir] = o tarafta var olan klasörün kaynaktaki ham
	// tam yolu (NFC göreli yol → ham yol). İş hedefleri karşı taraftaki
	// gerçek (ör. NFD) klasör adlarıyla kurulur.
	DirPaths map[DiffSide]map[string]string `json:"-"`
}
