package ncommander

import (
	"context"
	"errors"
	"math"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/i18n"
)

// Yeniden doğrulama neden kodları (§12.3). Atlanan kuyruk öğesinin
// error_msg alanına yazılır; arayüz bunları "atlandı" nedeni olarak gösterir.
const (
	VerifyReasonChanged  = "changed_since_compare"
	VerifyReasonNotFound = "not_found"
	VerifyReasonTooLarge = "too_large_to_verify"
	// VerifyReasonSameFile: a move whose target is the source file itself.
	VerifyReasonSameFile = "same_file"
	// VerifyReasonSamePath: one of several Drive files with one path, left
	// alone by the conflict policy.
	VerifyReasonSamePath = "same_path"
)

// QueueItemStatusSkipped: bilerek işlenmeyen öğe (yeniden doğrulamadan
// geçemeyen fark listesi öğesi, kendi üzerine taşınan dosya). Hata değildir (iş başarısız sayılmaz), ancak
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
	ok, reason, _, err = verifyDirScan(ctx, fs, p, snap, folderCompare{})
	return ok, reason, err
}

// verifyFolder is verifySnapshot for a folder item that also returns the
// verifying scan: a diff move enqueues the folder's children from it, so
// nothing that appears after the check is moved. cmp.relaxed skips
// only the count/bytes comparison (a resumed job that already moved some of
// the folder's files); existence, type, the size limit, unreadable
// subfolders and duplicate names are still checked.
func verifyFolder(ctx context.Context, fs FileSource, p string, snap *ItemSnapshot, cmp folderCompare) (bool, string, *ScanResult, error) {
	if err := ctx.Err(); err != nil {
		return false, "", nil, err
	}
	entry, err := fs.Stat(ctx, p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, VerifyReasonNotFound, nil, nil
		}
		return false, "", nil, err
	}
	if entry == nil {
		return false, VerifyReasonNotFound, nil, nil
	}
	if !entry.IsDir || (snap != nil && !snap.IsDir) {
		return false, VerifyReasonChanged, nil, nil
	}
	if snap == nil {
		cmp.relaxed = true
	}
	return verifyDirScan(ctx, fs, p, snap, cmp)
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

// folderCompare says how a folder's scan is compared with its snapshot.
// moved: files an earlier run of a resumed job already moved out of the
// folder (NFC relative path → recorded size); those no longer in the folder
// are added back before the comparison. relaxed: no count/bytes comparison
// (a resumed job whose moved sizes are unknown).
type folderCompare struct {
	moved   map[string]int64
	relaxed bool
}

func verifyDirScan(ctx context.Context, fs FileSource, p string, snap *ItemSnapshot, cmp folderCompare) (bool, string, *ScanResult, error) {
	sctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	limit := diffVerifyMaxEntries
	res, err := NewTreeScanner(fs).Scan(sctx, p, func(dirs, files int64) {
		if dirs+files > limit {
			cancel(errVerifyLimit)
		}
	})
	if errors.Is(context.Cause(sctx), errVerifyLimit) {
		return false, VerifyReasonTooLarge, nil, nil
	}
	if err != nil {
		if ctx.Err() != nil {
			return false, "", nil, ctx.Err()
		}
		return false, "", nil, err
	}
	if res.Files+res.Dirs > limit {
		return false, VerifyReasonTooLarge, nil, nil
	}
	// Okunamayan alt klasör: alt ağaç bilinmiyor, güvenle doğrulanamaz.
	// Atlanan öğeler (sembolik bağ, kısayol) anlık görüntüde de sayılmaz;
	// taşınmazlar ve klasörü korurlar.
	if len(res.Unreadable) > 0 {
		return false, VerifyReasonChanged, nil, nil
	}
	var bytes int64
	for _, es := range res.Entries {
		// Aynı yolda iki öğe (Drive mükerrer adı): karşılaştırmada yoktu
		// (işlem dışıdır); hangisinin taşınacağı belirsiz (anti-hedef 4).
		if len(es) > 1 {
			return false, VerifyReasonChanged, nil, nil
		}
		for _, e := range es {
			if !e.IsDir {
				bytes += e.Size
			}
		}
	}
	if !cmp.relaxed {
		files := res.Files
		for rel, size := range cmp.moved {
			// Still in the folder: completed without leaving the source
			// (a folder task, a kept source); already counted by the scan.
			if _, still := res.Entries[rel]; still {
				continue
			}
			files++
			bytes += size
		}
		if files != snap.SubtreeFiles || res.Dirs != snap.SubtreeDirs || bytes != snap.SubtreeBytes {
			return false, VerifyReasonChanged, nil, nil
		}
	}
	return true, "", res, nil
}

// diffSkipError: bir görev bilerek atlandı (hata değil): yeniden doğrulamadan
// geçemedi ya da dosya kendi üzerine taşınıyordu. targetHolds: hedefte yine de bu öğenin bir kopyası var (kopyalama
// bitti, yalnızca kaynağın silinmesi atlandı).
type diffSkipError struct {
	reason      string
	targetHolds bool
	// targetPath: set when the target (not the source) no longer matched
	// its snapshot; the log line then names the target.
	targetPath string
}

func (e *diffSkipError) Error() string { return "skipped: " + e.reason }

func asDiffSkip(err error) *diffSkipError {
	var s *diffSkipError
	if errors.As(err, &s) {
		return s
	}
	return nil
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
	if kind == SourceGDrive || kind == SourceDropbox {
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
func (e *TransferEngine) recordDiffSkip(jobID string, task TransferTask, reason, targetPath string) {
	if task.Op == OpMove {
		if task.IsDir {
			e.taintDirAndAncestors(task.SourceFs.Kind(), task.SourcePath)
		} else {
			e.taintPath(task.SourceFs.Kind(), task.SourcePath)
		}
	}
	e.skippedCount.Add(1)
	switch {
	case reason == VerifyReasonSameFile:
		// Logged where it was detected (skipSelfMove).
	case reason == VerifyReasonSamePath:
		e.log("WARNING", i18n.Tf("log_operations_084", "NCommander: '%s' yolundaki aynı adlı Drive dosyalarından biri çakışma kuralı gereği aktarılmadı; kaynakta duruyor.", task.SourcePath))
	case targetPath != "":
		e.log("WARNING", i18n.Tf("log_diff_027", "NCommander: Hedefteki '%s' karşılaştırmadan sonra değişmiş ya da silinmiş (%s); atlandı: üzerine yazılmadı, kaynak '%s' olduğu gibi duruyor.", targetPath, reason, task.SourcePath))
	default:
		e.log("WARNING", i18n.Tf("log_diff_001", "NCommander: '%s' karşılaştırmadan sonra değişmiş ya da bulunamadı (%s); atlandı: kaynak silinmedi, hedefin üzerine yazılmadı.", task.SourcePath, reason))
	}
	if e.queueDB != nil && jobID != "" {
		_ = e.queueDB.RecordItem(jobID, task.SourcePath, task.TargetDir, task.Size, QueueItemStatusSkipped, reason)
	}
}

// testHookAfterFolderVerify (tests only; nil in production) runs after a
// diff folder move item passed its verification and before any of its
// children is enqueued.
var testHookAfterFolderVerify atomic.Pointer[func(folder string)]

// verifiedFolderTask is one task planned from a verifying scan.
type verifiedFolderTask struct {
	task    TransferTask
	preview QueuePreviewItem
	folder  string // source folder to add to the move cleanup ("" = none)
}

// planVerifiedFolder turns the verifying scan of a diff folder move item into
// the tasks a fresh recursive listing would make (same target names, empty
// folders as folder tasks), so that only what was verified is moved (§12.3):
// anything that appears in the folder afterwards stays in the source and
// keeps the folder from being removed. Skipped children (symlinks, special
// files, shortcuts) stay too and taint their folder. ok=false: the scan is
// not consistent (a child without its parent folder): skip the item.
func (e *TransferEngine) planVerifiedFolder(op OperationType, srcFs FileSource, folder *FileEntry, res *ScanResult, tgtFs FileSource, folderTgt string) ([]verifiedFolderTask, bool) {
	srcKind, tgtKind := srcFs.Kind(), tgtFs.Kind()
	keys := make([]string, 0, len(res.Entries))
	children := make(map[string]int, len(res.Entries))
	for k, es := range res.Entries {
		keys = append(keys, k)
		children[diffParent(k)] += len(es)
	}
	// A parent sorts before its children (it is their prefix).
	sort.Strings(keys)

	srcDirs := map[string]string{"": folder.FullPath}
	tgtDirs := map[string]string{"": folderTgt}
	var plan []verifiedFolderTask
	for _, k := range keys {
		es := res.Entries[k]
		if len(es) != 1 {
			return nil, false
		}
		ent := es[0]
		parent := diffParent(k)
		parentTgt, ok := tgtDirs[parent]
		if !ok {
			return nil, false
		}
		name := ent.RawName
		if name == "" {
			name = ent.Name
		}
		if ent.IsDir {
			childTgt := joinPath(tgtKind, parentTgt, targetChildName(tgtKind, name))
			srcDirs[k], tgtDirs[k] = ent.FullPath, childTgt
			plan = append(plan, verifiedFolderTask{
				folder:  ent.FullPath,
				preview: QueuePreviewItem{Name: name, Path: ent.FullPath, IsDir: true},
			})
			if children[k] == 0 {
				plan = append(plan, verifiedFolderTask{task: TransferTask{
					SourceFs: srcFs, SourcePath: ent.FullPath, SourceName: name,
					TargetFs: tgtFs, TargetDir: childTgt, RelativePath: name,
					IsDir: true, Op: op,
				}})
			}
			continue
		}
		var mt *time.Time
		if ent.Mtime != nil {
			t := *ent.Mtime
			mt = &t
		}
		task := TransferTask{
			SourceFs: srcFs, SourcePath: ent.FullPath, SourceName: name,
			TargetFs: tgtFs, TargetDir: parentTgt, RelativePath: name,
			Size: ent.Size, ModTime: mt, Op: op,
		}
		task.setDriveSource(FileEntry{Name: name, FullPath: ent.FullPath, Size: ent.Size, ModifiedUtc: mt,
			DriveID: ent.DriveID, MimeType: ent.MimeType, Md5Checksum: ent.Md5, driveName: ent.driveName}, false)
		plan = append(plan, verifiedFolderTask{
			task:    task,
			preview: QueuePreviewItem{Name: name, Path: ent.FullPath, Size: ent.Size, SizeDisplay: FormatSizeDisplay(ent.Size, false)},
		})
	}
	if children[""] == 0 {
		plan = append(plan, verifiedFolderTask{task: TransferTask{
			SourceFs: srcFs, SourcePath: folder.FullPath, SourceName: folder.Name,
			TargetFs: tgtFs, TargetDir: folderTgt, RelativePath: folder.Name,
			IsDir: true, Op: op,
		}})
	}
	if op == OpMove {
		for rel := range res.SkippedPaths {
			dir, ok := srcDirs[diffParent(rel)]
			if !ok {
				dir = folder.FullPath
			}
			e.taintDirAndAncestors(srcKind, dir)
		}
		if res.Skipped > int64(len(res.SkippedPaths)) {
			// Skipped without an addressable path: keep the whole folder.
			e.taintDirAndAncestors(srcKind, folder.FullPath)
		}
	}
	return plan, true
}

// completedFolderCompare builds the folder comparison of a resumed job:
// every path an earlier run already transferred inside folder, keyed by its
// NFC path relative to folder, with its recorded size. If any size is
// unknown the comparison is relaxed. any=false: nothing inside folder was
// completed (the plain comparison applies).
func completedFolderCompare(kind FileSourceKind, folder string, done map[string]struct{}, sizes map[string]int64) (cmp folderCompare, any bool) {
	for p := range done {
		rel, ok := relUnder(kind, folder, p)
		if !ok || rel == "" {
			continue
		}
		any = true
		size, known := sizes[p]
		if !known {
			return folderCompare{relaxed: true}, true
		}
		if cmp.moved == nil {
			cmp.moved = make(map[string]int64)
		}
		cmp.moved[normName(rel)] = size
	}
	return cmp, any
}

// anyExactName reports whether a job's items must match exact names (a
// retry of diff list items).
func anyExactName(details []QueueItemDetail) bool {
	for _, d := range details {
		if d.ExactName {
			return true
		}
	}
	return false
}

// countRealChildren counts listed children, without "." and "..".
func countRealChildren(entries []FileEntry) int {
	n := 0
	for _, c := range entries {
		if c.Name != "." && c.Name != ".." {
			n++
		}
	}
	return n
}

// hasAnySnapshot reports whether a job's items came from a diff list.
func hasAnySnapshot(details []QueueItemDetail) bool {
	for _, d := range details {
		if d.hasSnapshots() {
			return true
		}
	}
	return false
}

// isDiffJobDetails reports whether a job's items came from a diff list
// (any stored snapshot or exact-name item).
func isDiffJobDetails(details []QueueItemDetail) bool {
	return hasAnySnapshot(details) || anyExactName(details)
}

// withExactName marks retry details as diff list items (exact name
// matching) when exactName is set; their snapshots are kept as stored.
func withExactName(details []QueueItemDetail, exactName bool) []QueueItemDetail {
	if exactName {
		for i := range details {
			details[i].ExactName = true
		}
	}
	return details
}

// onlyFailedRows keeps the FAILED rows of a failed-items list (drops the
// SKIPPED ones: diff items left untouched by their re-verification).
func onlyFailedRows(items []QueueItemRecord) []QueueItemRecord {
	out := items[:0:0]
	for _, it := range items {
		if !strings.EqualFold(it.Status, QueueItemStatusSkipped) {
			out = append(out, it)
		}
	}
	return out
}
