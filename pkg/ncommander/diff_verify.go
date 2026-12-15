package ncommander

import (
	"context"
	"errors"
	"math"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"gdrive_mirror_wails/pkg/i18n"
)

// Yeniden doğrulama neden kodları (§12.3). Atlanan kuyruk öğesinin
// error_msg alanına yazılır; arayüz bunları "atlandı" nedeni olarak gösterir.
const (
	VerifyReasonChanged  = "changed_since_compare"
	VerifyReasonNotFound = "not_found"
	VerifyReasonTooLarge = "too_large_to_verify"
)

// QueueItemStatusSkipped: fark listesi işinde yeniden doğrulamadan geçemeyen
// ve bu yüzden işlenmeyen öğe. Hata değildir (iş başarısız sayılmaz), ancak
// "başarısız öğeleri yeniden dene" akışında görünür.
const QueueItemStatusSkipped = "SKIPPED"

// diffVerifyMaxEntries bir klasör yeniden doğrulamasında sayılacak en fazla
// girdi (dosya + klasör). Aşılırsa klasör doğrulanamaz ve atlanır (§17:
// sınır aşılırsa silinmez/taşınmaz). Testler düşürebilir.
var diffVerifyMaxEntries int64 = 20000

// snapshotTolerance kaynak türünün tarih toleransı: FTP için
// DiffFTPMtimeTolerance, diğerleri DiffMtimeTolerance. FTP'de ayrıca tam saat
// kayması (hourShifted) kabul edilir (bkz. fileMatchesSnapshot).
func snapshotTolerance(kind FileSourceKind) time.Duration {
	if kind == SourceFTP {
		return DiffFTPMtimeTolerance
	}
	return DiffMtimeTolerance
}

// verifySnapshot path'teki öğeyi yeniden okur ve snap ile karşılaştırır.
// snap==nil → true. Yok → false, "not_found". Dosya: tür, boyut, tarih (tol
// içinde; FTP'de saat kayması kuralıyla) ve iki tarafta da doluysa MD5.
// Klasör: alt ağaç Görev 2 tarayıcısıyla en fazla diffVerifyMaxEntries girdi
// sayılır; sayılar/bayt farklıysa ya da okunamayan alt klasör varsa
// "changed_since_compare", sınır aşılırsa "too_large_to_verify". err yalnızca
// doğrulamanın kendisi yapılamadığında (iptal, okuma hatası) döner; o zaman ok
// false'tur ve öğe işlenmemelidir.
func verifySnapshot(ctx context.Context, fs FileSource, p string, snap *ItemSnapshot, tol time.Duration) (ok bool, reason string, err error) {
	if snap == nil {
		return true, "", nil
	}
	if err := ctx.Err(); err != nil {
		return false, "", err
	}
	entry, err := fs.Stat(ctx, p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, VerifyReasonNotFound, nil
		}
		return false, "", err
	}
	if entry == nil {
		return false, VerifyReasonNotFound, nil
	}
	if entry.IsDir != snap.IsDir {
		return false, VerifyReasonChanged, nil
	}
	if !snap.IsDir {
		if fileMatchesSnapshot(fs.Kind(), entry, snap, tol) {
			return true, "", nil
		}
		return false, VerifyReasonChanged, nil
	}
	return verifyDirSnapshot(ctx, fs, p, snap)
}

// fileMatchesSnapshot bir dosya girdisinin anlık görüntüyle aynı olup
// olmadığını söyler. Anlık görüntüde tarih varken girdide yoksa doğrulanamaz:
// değişmiş sayılır.
func fileMatchesSnapshot(kind FileSourceKind, e *FileEntry, snap *ItemSnapshot, tol time.Duration) bool {
	if e == nil || e.IsDir != snap.IsDir || e.Size != snap.Size {
		return false
	}
	if snap.Md5 != "" && e.Md5Checksum != "" && !strings.EqualFold(snap.Md5, e.Md5Checksum) {
		return false
	}
	if snap.MtimeUnixNano != 0 {
		if e.ModifiedUtc == nil {
			return false
		}
		d := time.Duration(math.Abs(float64(e.ModifiedUtc.UnixNano() - snap.MtimeUnixNano)))
		if d > tol && !(kind == SourceFTP && hourShifted(d)) {
			return false
		}
	}
	return true
}

// errVerifyLimit tarama sınırı aşıldığında taramayı durdurmak için.
var errVerifyLimit = errors.New("verify limit exceeded")

func verifyDirSnapshot(ctx context.Context, fs FileSource, p string, snap *ItemSnapshot) (bool, string, error) {
	sctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	limit := diffVerifyMaxEntries
	res, err := NewTreeScanner(fs).Scan(sctx, p, func(dirs, files int64) {
		if dirs+files > limit {
			cancel(errVerifyLimit)
		}
	})
	if errors.Is(context.Cause(sctx), errVerifyLimit) {
		return false, VerifyReasonTooLarge, nil
	}
	if err != nil {
		if ctx.Err() != nil {
			return false, "", ctx.Err()
		}
		return false, "", err
	}
	if res.Files+res.Dirs > limit {
		return false, VerifyReasonTooLarge, nil
	}
	// Okunamayan alt klasör: alt ağaç bilinmiyor, güvenle doğrulanamaz.
	// Atlanan öğeler (sembolik bağ, kısayol) anlık görüntüde de sayılmaz;
	// taşınmazlar ve klasörü korurlar.
	if len(res.Unreadable) > 0 {
		return false, VerifyReasonChanged, nil
	}
	var bytes int64
	for _, es := range res.Entries {
		for _, e := range es {
			if !e.IsDir {
				bytes += e.Size
			}
		}
	}
	if res.Files != snap.SubtreeFiles || res.Dirs != snap.SubtreeDirs || bytes != snap.SubtreeBytes {
		return false, VerifyReasonChanged, nil
	}
	return true, "", nil
}

// diffSkipError: bir görev yeniden doğrulamadan geçemedi ve atlandı (hata
// değil). targetHolds: hedefte yine de bu öğenin bir kopyası var (kopyalama
// bitti, yalnızca kaynağın silinmesi atlandı).
type diffSkipError struct {
	reason      string
	targetHolds bool
}

func (e *diffSkipError) Error() string { return "skipped: " + e.reason }

func asDiffSkip(err error) *diffSkipError {
	var s *diffSkipError
	if errors.As(err, &s) {
		return s
	}
	return nil
}

// withoutSnapshots öğelerin anlık görüntüsüz kopyasını döner (DiffID'siz
// işler — yeniden deneme, eski işler — karşılaştırma yapmaz).
func withoutSnapshots(items []QueueItemDetail) []QueueItemDetail {
	out := make([]QueueItemDetail, len(items))
	for i, it := range items {
		it.Snapshot = nil
		it.TargetSnapshot = nil
		out[i] = it
	}
	return out
}

// hasSnapshots öğenin bir fark listesi öğesi olarak doğrulanacağını söyler.
func (d QueueItemDetail) hasSnapshots() bool {
	return d.Snapshot != nil || d.TargetSnapshot != nil
}

// sourceParentDir path'in üst klasörü (kaynak türünün yol kurallarıyla).
func sourceParentDir(kind FileSourceKind, p string) string {
	if kind == SourceLocal {
		return filepath.Dir(filepath.Clean(p))
	}
	return path.Dir(normalizeVirtualPath(p))
}

func samePath(kind FileSourceKind, a, b string) bool {
	return isSubPath(kind, a, b) && isSubPath(kind, b, a)
}

// itemCompareRoot öğenin karşılaştırma kökü: öğenin üst klasöründen
// RelTarget'ın bölüm sayısı kadar yukarı çıkılır (fark listesi işlerinde
// RelTarget öğenin kökten göreli üst klasörüdür).
func itemCompareRoot(kind FileSourceKind, it QueueItemDetail) string {
	root := sourceParentDir(kind, it.Path)
	if it.RelTarget == "" {
		return root
	}
	for range strings.Split(it.RelTarget, "/") {
		root = sourceParentDir(kind, root)
	}
	return root
}

// cleanupDirAllowed: CleanupDirs'teki bir klasör ancak işin bir öğesinin
// karşılaştırma kökünün kesinlikle altındaysa ve ya o öğenin üst klasör
// zincirinde ya da (klasör öğesi için) öğenin kendi alt ağacındaysa
// kaldırılmaya aday olabilir. Kök, kökün üstü, işle ilgisiz klasörler ve dosya
// öğelerinin kendisi asla (§12.4, anti-hedef 5).
func cleanupDirAllowed(kind FileSourceKind, items []QueueItemDetail, dir string) bool {
	if dir == "" || strings.HasPrefix(dir, "id:") {
		return false
	}
	for _, it := range items {
		if it.Path == "" || strings.HasPrefix(it.Path, "id:") {
			continue
		}
		root := itemCompareRoot(kind, it)
		if !isSubPath(kind, root, dir) || samePath(kind, root, dir) {
			continue
		}
		if isSubPath(kind, dir, sourceParentDir(kind, it.Path)) {
			return true
		}
		if it.IsDir && isSubPath(kind, it.Path, dir) {
			return true
		}
	}
	return false
}

// sourceFolderKey: the key that identifies a source folder in the move
// cleanup (same normalization as the tainted set).
func sourceFolderKey(kind FileSourceKind, p string) string {
	if kind == SourceGDrive {
		return normalizeVirtualPath(p)
	}
	if runtime.GOOS == "windows" {
		return strings.ToLower(filepath.Clean(p))
	}
	return filepath.Clean(p)
}

// diffCleanupDirs filters a diff list move's CleanupDirs with
// cleanupDirAllowed; refused folders are logged and never removed.
func (e *TransferEngine) diffCleanupDirs(kind FileSourceKind, items []QueueItemDetail, dirs []string) []string {
	var out []string
	for _, d := range dirs {
		if cleanupDirAllowed(kind, items, d) {
			out = append(out, d)
			continue
		}
		e.log("WARNING", i18n.Tf("log_diff_002", "NCommander: Temizlik listesindeki klasör işin kapsamı dışında (karşılaştırma kökü ya da işe ait olmayan bir yol), kaldırılmayacak: '%s'", d))
	}
	return out
}

// recordDiffSkip reports one item left untouched because its diff list
// snapshot did not match any more (§12.3): SKIPPED with the reason code,
// and on a move its source folders are kept (tainted).
func (e *TransferEngine) recordDiffSkip(jobID string, task TransferTask, reason string) {
	if task.Op == OpMove {
		if task.IsDir {
			e.taintDirAndAncestors(task.SourceFs.Kind(), task.SourcePath)
		} else {
			e.taintPath(task.SourceFs.Kind(), task.SourcePath)
		}
	}
	e.skippedCount.Add(1)
	e.log("WARNING", i18n.Tf("log_diff_001", "NCommander: '%s' karşılaştırmadan sonra değişmiş ya da bulunamadı (%s); atlandı: kaynak silinmedi, hedefin üzerine yazılmadı.", task.SourcePath, reason))
	if e.queueDB != nil && jobID != "" {
		_ = e.queueDB.RecordItem(jobID, task.SourcePath, task.TargetDir, task.Size, QueueItemStatusSkipped, reason)
	}
}
