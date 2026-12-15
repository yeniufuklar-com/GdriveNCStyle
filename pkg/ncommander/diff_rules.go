package ncommander

import (
	"math"
	"strings"
	"time"
)

// CompareProfile iki kaynak türünün karşılaştırma kurallarını tanımlar (§9).
type CompareProfile struct {
	Name                    string        `json:"name"`
	MtimeTolerance          time.Duration `json:"mtime_tolerance"`
	Md5BothSides            bool          `json:"md5_both_sides"`
	LocalMd5OnMtimeMismatch bool          `json:"local_md5_on_mtime_mismatch"`
	FTPHourShift            bool          `json:"ftp_hour_shift"`
}

func isDriveKind(k FileSourceKind) bool { return k == SourceGDrive || k == SourceGDriveLink }

// ProfileFor iki tarafın daha az hassas olanına göre profil seçer.
// opts.ContentVerify profil adını değiştirmez; BuildDiff okur.
func ProfileFor(left, right FileSourceKind, opts DiffOptions) CompareProfile {
	either := func(k FileSourceKind) bool { return left == k || right == k }
	switch {
	case either(SourceFTP):
		return CompareProfile{Name: "ftp", MtimeTolerance: DiffFTPMtimeTolerance, FTPHourShift: true}
	case isDriveKind(left) && isDriveKind(right):
		return CompareProfile{Name: "drive", MtimeTolerance: DiffMtimeTolerance, Md5BothSides: true}
	case (left == SourceLocal && isDriveKind(right)) || (right == SourceLocal && isDriveKind(left)):
		return CompareProfile{Name: "local_drive", MtimeTolerance: DiffMtimeTolerance, LocalMd5OnMtimeMismatch: true}
	case either(SourceSFTP):
		return CompareProfile{Name: "sftp", MtimeTolerance: DiffMtimeTolerance}
	case (left == SourceNCShare && isDriveKind(right)) || (right == SourceNCShare && isDriveKind(left)):
		return CompareProfile{Name: "ncshare_drive", MtimeTolerance: DiffMtimeTolerance}
	}
	return CompareProfile{Name: "strict", MtimeTolerance: DiffMtimeTolerance}
}

// FileFacts bir dosyanın karşılaştırma için gereken bilgisi.
type FileFacts struct {
	Size  int64
	Mtime *time.Time
	Md5   string
}

func newerOf(l, r FileFacts) string {
	if l.Mtime == nil || r.Mtime == nil {
		return "unknown"
	}
	switch {
	case l.Mtime.After(*r.Mtime):
		return "left"
	case r.Mtime.After(*l.Mtime):
		return "right"
	}
	return "equal"
}

// hourShifted FTP sunucusunun yerel saati UTC gibi bildirmesinden doğan
// tam saat katı farkı (±60 sn) tespit eder.
func hourShifted(d time.Duration) bool {
	k := math.Round(float64(d) / float64(time.Hour))
	if k < 1 || k > 14 {
		return false
	}
	return math.Abs(float64(d)-k*float64(time.Hour)) <= float64(DiffFTPMtimeTolerance)
}

// splitModified içeriği/boyutu farklı bilinen çifti conflict/modified olarak ayırır:
// boyut farklı ve tarih farkı DiffConflictWindow'dan küçük (veya tarih yok) -> conflict.
func splitModified(l, r FileFacts) (DiffStatus, string) {
	newer := newerOf(l, r)
	if l.Size != r.Size {
		if l.Mtime == nil || r.Mtime == nil {
			return DiffConflict, newer
		}
		if time.Duration(math.Abs(float64(l.Mtime.Sub(*r.Mtime)))) < DiffConflictWindow {
			return DiffConflict, newer
		}
	}
	return DiffModified, newer
}

// ClassifyFile iki dosyayı karşılaştırır. status=="" "aynı" demektir.
// needMd5=true ise çağıran yerel MD5'i hesaplayıp ResolveWithMd5 çağırmalıdır.
func ClassifyFile(l, r FileFacts, p CompareProfile) (DiffStatus, string, bool) {
	if p.Md5BothSides && l.Md5 != "" && r.Md5 != "" {
		if strings.EqualFold(l.Md5, r.Md5) {
			return "", "equal", false
		}
		st, newer := splitModified(l, r)
		return st, newer, false
	}

	if l.Mtime == nil || r.Mtime == nil {
		if l.Size == r.Size {
			return "", "unknown", false
		}
		return DiffConflict, "unknown", false
	}

	if l.Size != r.Size {
		st, newer := splitModified(l, r)
		return st, newer, false
	}
	newer := newerOf(l, r)
	abs := time.Duration(math.Abs(float64(l.Mtime.Sub(*r.Mtime))))

	if abs <= p.MtimeTolerance {
		return "", "equal", false
	}
	if p.FTPHourShift && hourShifted(abs) {
		return "", "equal", false
	}
	if p.LocalMd5OnMtimeMismatch {
		return "", newer, true
	}
	return DiffModified, newer, false
}

// ResolveWithMd5 MD5 sonuçlarıyla boyutu eşit, tarihi farklı dosyayı çözer.
// Herhangi bir MD5 boşsa içerik doğrulanamadığından modified döner.
func ResolveWithMd5(l, r FileFacts, localMd5, driveMd5 string) (DiffStatus, string) {
	if localMd5 != "" && driveMd5 != "" && strings.EqualFold(localMd5, driveMd5) {
		return "", "equal"
	}
	return DiffModified, newerOf(l, r)
}
