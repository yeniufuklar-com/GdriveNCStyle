package ncommander

// Kuyrukta silme iş türü (§12.2). Bir silme işi kalıcı kuyruğa girer,
// devam ettirilebilir, iptal edilebilir ve ilerlemesi öğe sayısıyla
// raporlanır. Hedefi yoktur (TgtFs nil, tgt_kind ""). Her öğe tek birim
// olarak silinir (klasör öğesi bütünüyle; alt öğeleri tek tek silinmez):
// yerelde işletim sistemi çöpüne, Drive'da Drive çöpüne, diğer kaynaklarda
// kalıcı olarak. Silmeden hemen önce öğe tam adıyla bulunur ve anlık
// görüntüsüyle yeniden doğrulanır (§12.3); korunan yollar kaynağa hiçbir
// çağrı yapılmadan reddedilir.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/dropbox"
	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/pkg/i18n"
)

// testHookBeforeDeleteItem (tests only; nil in production) runs right
// before a delete job item is located; a returned error is that item's
// delete error.
var testHookBeforeDeleteItem atomic.Pointer[func(QueueItemDetail) error]

// trasher is implemented by sources that move items to a trash instead of
// deleting them (LocalFileSource: the OS trash).
type trasher interface {
	Trash(ctx context.Context, path string) error
}

// StartDeleteJob starts (or queues) a delete job for items of srcKind and
// returns its job id. An item's Snapshot, when present, is verified right
// before it is deleted (first run and resume alike); with a diffID every item
// must have one. RelTarget and TargetSnapshot are dropped (a delete has no
// target).
func (m *Manager) StartDeleteJob(ctx context.Context, srcKind string, details []QueueItemDetail, diffID string) (string, error) {
	if len(details) == 0 {
		return "", fmt.Errorf("silinecek öğe yok")
	}
	items := make([]QueueItemDetail, len(details))
	for i, d := range details {
		if strings.TrimSpace(d.Path) == "" {
			return "", fmt.Errorf("silinecek öğenin yolu boş (sıra %d)", i)
		}
		if diffID != "" && d.Snapshot == nil {
			// A diff list delete is only ever done after re-verification:
			// an item without its snapshot is a caller error, never an
			// unverified delete.
			return "", fmt.Errorf("fark listesi silme öğesinin anlık görüntüsü yok: %s", d.Path)
		}
		if d.Name == "" {
			d.Name = extractBaseName(d.Path)
		}
		d.RelTarget = ""
		d.TargetSnapshot = nil
		d.TargetName = ""
		items[i] = d
	}
	src, err := m.GetSource(srcKind)
	if err != nil {
		return "", err
	}
	if src == nil {
		return "", fmt.Errorf("dosya kaynağı bulunamadı: %s", srcKind)
	}
	return m.transferEngine.startDeleteJob(ctx, src, items, diffID)
}

// startDeleteJob enqueues a delete job through the engine's single job entry
// (same queue record, events, resume and cancel as transfer jobs).
func (e *TransferEngine) startDeleteJob(ctx context.Context, srcFs FileSource, details []QueueItemDetail, diffID string) (string, error) {
	return e.startTransferDetails(ctx, OpDelete, srcFs, details, nil, "", ConflictAction(""), 1, 0, nil, "", diffID, nil)
}

// deleteJobGuard refuses, before the source is called at all, every path a
// queued delete must never touch: empty, relative or non-canonical paths,
// IDs, roots and volumes, protected system folders (local), the Drive root
// and virtual folders. A path must already be in its canonical form for its
// kind (the string checked is the string used): "/a/b/" would otherwise be
// split into the parent "/a/b" and the name "b". The sources keep their own
// guards as well (validateLocalDeleteTarget in LocalFileSource.Trash,
// GDriveFileSource.Delete's root checks).
func deleteJobGuard(kind FileSourceKind, p string) error {
	if strings.TrimSpace(p) == "" {
		return fmt.Errorf("silinecek yol boş")
	}
	if strings.HasPrefix(strings.TrimSpace(p), "id:") {
		return fmt.Errorf("kimlikle verilen öğe kuyrukta silinemez: %s", p)
	}
	if c := canonicalDeletePath(kind, p); c != p {
		return fmt.Errorf("silinecek yol kurallı biçimde değil (%q, beklenen %q); silinmedi", p, c)
	}
	if kind == SourceLocal {
		if !filepath.IsAbs(p) {
			return fmt.Errorf("göreli yerel yol silinemez: %s", p)
		}
		if isRootOrVolume(p) {
			return fmt.Errorf("kök dizin silinemez: %s", p)
		}
		if isProtectedSystemPath(p) {
			return fmt.Errorf("korunan sistem klasörü silinemez: %s", p)
		}
		return nil
	}
	if p == "/" || isDriveLetterRoot(p) {
		return fmt.Errorf("kök dizin silinemez: %s", p)
	}
	if kind == SourceGDrive && (isSharedWithMeRoot(p) || p == SharedWithMeVirtualPath) {
		return fmt.Errorf("kök veya sanal klasör silinemez: %s", p)
	}
	return nil
}

// canonicalDeletePath is the canonical form of a delete item path: local
// filepath.Clean; remote path.Clean with a leading "/" (no trailing "/",
// no "." or ".." segments, no "//"); Drive also without "\" (the Drive
// source reads it as a separator). Surrounding whitespace is never part of
// it.
func canonicalDeletePath(kind FileSourceKind, p string) string {
	t := strings.TrimSpace(p)
	if kind == SourceLocal {
		return filepath.Clean(t)
	}
	if kind == SourceGDrive {
		return normalizeVirtualPath(t)
	}
	c := path.Clean(t)
	if !strings.HasPrefix(c, "/") {
		c = "/" + c
	}
	return c
}

// isDriveLetterRoot: "/C:" (the "C:\" or "C:/" root of a Windows host).
func isDriveLetterRoot(p string) bool {
	s := strings.TrimPrefix(p, "/")
	return len(s) == 2 && s[1] == ':' && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z'))
}

// deleteItemParent splits a delete item path into its parent folder and name
// with the source's path rules. Paths are canonical (deleteJobGuard), so the
// split is exact.
func deleteItemParent(kind FileSourceKind, p string) (string, string) {
	c := canonicalDeletePath(kind, p)
	if kind == SourceLocal {
		return filepath.Dir(c), filepath.Base(c)
	}
	return path.Dir(c), path.Base(c)
}

// locateDeleteItem finds the item in its parent listing under exactly its
// name (NFC equal; never a case-insensitive stand-in). reason is
// not_found when it is gone, changed when the name is not unique (two items
// would answer to it: none is deleted, anti-goal 4).
func locateDeleteItem(ctx context.Context, srcFs FileSource, p string) (*FileEntry, string, error) {
	parent, name := deleteItemParent(srcFs.Kind(), p)
	list, err := srcFs.List(ctx, parent)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, VerifyReasonNotFound, nil
		}
		return nil, "", fmt.Errorf("üst klasör listelenemedi (%s): %w", parent, err)
	}
	want := normName(name)
	var matched *FileEntry
	n := 0
	for i := range list {
		if list[i].IsVirtual || normName(list[i].Name) != want {
			continue
		}
		// Only a child of parent: LocalFileSource.List answers a missing
		// folder with the drive list (mount points elsewhere).
		if full := list[i].FullPath; full != "" {
			if fp, _ := deleteItemParent(srcFs.Kind(), full); !samePath(srcFs.Kind(), parent, fp) {
				continue
			}
		}
		n++
		matched = &list[i]
	}
	switch {
	case n == 0:
		return nil, VerifyReasonNotFound, nil
	case n > 1:
		return nil, VerifyReasonChanged, nil
	}
	return matched, "", nil
}

// deleteOutcome is the result of one delete job item.
type deleteOutcome struct {
	skipReason string // SKIPPED (left untouched), "" otherwise
	err        error  // FAILED
	stopped    bool   // the job was stopped before the item was touched
	trashed    bool   // went to a trash (local, Drive), else permanent
	size       int64
}

// deleteJobItem deletes one item (a file, or a folder as one unit):
// guard → exact name → snapshot re-verification → trash / delete.
func (e *TransferEngine) deleteJobItem(ctx context.Context, srcFs FileSource, item QueueItemDetail) deleteOutcome {
	kind := srcFs.Kind()
	if err := deleteJobGuard(kind, item.Path); err != nil {
		return deleteOutcome{err: err}
	}
	if hook := testHookBeforeDeleteItem.Load(); hook != nil {
		if err := (*hook)(item); err != nil {
			return deleteOutcome{err: err}
		}
	}
	matched, reason, err := locateDeleteItem(ctx, srcFs, item.Path)
	if err != nil {
		if ctx.Err() != nil {
			return deleteOutcome{stopped: true}
		}
		return deleteOutcome{err: err}
	}
	if reason != "" {
		return deleteOutcome{skipReason: reason}
	}
	target := matched.FullPath
	if target == "" {
		target = item.Path
	}
	// The listed path is guarded too (it may differ from item.Path in
	// normalization only, but it is what gets deleted).
	if err := deleteJobGuard(kind, target); err != nil {
		return deleteOutcome{err: err}
	}

	// Drive: the path GDriveFileSource resolves (for the verification and
	// the delete) must be the listed item, never a same-named other one. An
	// entry without an ID cannot be told apart: changed.
	driveIdentity := func() *deleteOutcome {
		if kind != SourceGDrive {
			return nil
		}
		if matched.DriveID == "" {
			return &deleteOutcome{skipReason: VerifyReasonChanged}
		}
		st, sErr := srcFs.Stat(ctx, target)
		if sErr != nil {
			if ctx.Err() != nil {
				return &deleteOutcome{stopped: true}
			}
			if errors.Is(sErr, os.ErrNotExist) {
				return &deleteOutcome{skipReason: VerifyReasonNotFound}
			}
			return &deleteOutcome{err: sErr}
		}
		if st == nil || st.DriveID != matched.DriveID {
			return &deleteOutcome{skipReason: VerifyReasonChanged}
		}
		return nil
	}
	if o := driveIdentity(); o != nil {
		return *o
	}

	if item.Snapshot != nil {
		if _, real := srcFs.(*LocalFileSource); real {
			// The compare never lists symlinks or special files: one at
			// this path now is not the compared item.
			fi, lErr := os.Lstat(target)
			if lErr != nil {
				if os.IsNotExist(lErr) {
					return deleteOutcome{skipReason: VerifyReasonNotFound}
				}
				return deleteOutcome{err: lErr}
			}
			if fi.Mode()&(os.ModeSymlink|os.ModeNamedPipe|os.ModeSocket|os.ModeDevice|os.ModeCharDevice) != 0 {
				return deleteOutcome{skipReason: VerifyReasonChanged}
			}
		}
		ok, why, verr := verifySnapshot(ctx, srcFs, target, item.Snapshot, snapshotTolerance(kind))
		if verr != nil {
			if ctx.Err() != nil {
				return deleteOutcome{stopped: true}
			}
			return deleteOutcome{err: fmt.Errorf("silinmeden önce yeniden doğrulanamadı (%s): %w", target, verr)}
		}
		if !ok {
			return deleteOutcome{skipReason: why}
		}
	}

	// Drive: checked again right before the delete (the verification of a
	// large folder takes time).
	if kind == SourceGDrive {
		if o := driveIdentity(); o != nil {
			return *o
		}
	}

	if e.stopRequested.Load() || ctx.Err() != nil {
		return deleteOutcome{stopped: true}
	}

	out := deleteOutcome{size: matched.Size}
	switch kind {
	case SourceLocal:
		// Local deletes always go to the OS trash, never permanent.
		tr, ok := srcFs.(trasher)
		if !ok {
			return deleteOutcome{err: fmt.Errorf("yerel kaynak çöp kutusunu desteklemiyor, silinmedi: %s", target)}
		}
		out.err = tr.Trash(ctx, target)
		out.trashed = true
	case SourceGDrive:
		// GDriveFileSource.Delete moves the item to the Drive trash (and
		// keeps its folder caches right). By ID: another item may take the
		// path after the check just above.
		out.err = srcFs.Delete(withListedSource(ctx, matched), "id:"+matched.DriveID)
		out.trashed = true
		if out.err == nil && matched.IsDir && e.afterDriveTrash != nil {
			// Other sources of the account must drop the folder's IDs.
			e.afterDriveTrash()
		}
	case SourceDropbox:
		// files/delete_v2 moves the item to Dropbox's deleted files, so the
		// delete is recoverable (never use permanent delete here).
		out.err = srcFs.Delete(ctx, target)
		out.trashed = true
	default:
		out.err = srcFs.Delete(ctx, target)
	}
	return out
}

// executeDeleteJob runs a delete job item by item (one at a time; progress
// is the item count). Completed items of an earlier run (resume) are not
// touched again. Pause, stop and cancel use the transfer job controls; a
// permanent error class halts the job like a transfer (the rest stays
// pending and resumable).
func (e *TransferEngine) executeDeleteJob(job TransferJob) (bool, []string, *JobHaltedEvent) {
	baseCtx := job.Ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(dropbox.WithLongRetryWait(baseCtx))
	e.mu.Lock()
	e.activeCancel = cancel
	if e.stopRequested.Load() {
		cancel()
	}
	e.mu.Unlock()
	defer cancel()

	srcFs := job.SrcFs
	opTitle := i18n.T("log_op_title_delete", "Silme")
	if srcFs == nil {
		msg := i18n.Tf("log_diff_010", "NCommander: '%s' silinemedi: %v", job.ID, "kaynak yok")
		e.log("ERROR", msg)
		return false, []string{msg}, nil
	}
	// Every stored snapshot is verified, first run and resume alike (a
	// retry stores none: the user chose to delete those items again).
	items := jobItemDetails(job)
	srcLabel := getSourceKindLabel(srcFs)

	e.totalTasks.Store(int64(len(items)))
	e.scanningDone.Store(true)
	e.log("INFO", i18n.Tf("log_diff_006", "NCommander: Silme işi başlatılıyor (%s, %d öğe)...", srcLabel, len(items)))
	e.emit("nc:start", map[string]interface{}{
		"job_id":           job.ID,
		"total_files":      int64(len(items)),
		"total_bytes":      int64(0),
		"worker_count":     1,
		"op_type":          string(OpDelete),
		"src_kind":         srcLabel,
		"tgt_kind":         "",
		"target_dir":       "",
		"queued_jobs":      e.GetQueuedJobCount(),
		"concurrency_mode": gdrive.ConcurrencyModeFixed,
	})
	e.emitProgressThrottled(true)

	halter := gdrive.NewJobHalter()
	jobCBs := e.jobBreakers(srcFs)
	var errs []string
	var halt *JobHaltedEvent
	var deleted, skipped int64

	record := func(p string, size int64, status, msg string) {
		if e.queueDB != nil && job.ID != "" {
			_ = e.queueDB.RecordItem(job.ID, p, "", size, status, msg)
		}
	}

	for _, item := range items {
		if halter.IsHalted() || e.checkPauseAndStop(ctx) {
			break
		}
		if _, done := job.AlreadyCompleted[item.Path]; done {
			// Resumed job: deleted by the earlier run; whatever is at that
			// path now is not touched.
			if !job.CompletedCarried {
				record(item.Path, 0, "COMPLETED", "")
			}
			deleted++
			e.processedCount.Add(1)
			e.emitProgressThrottled(true)
			continue
		}

		canaries, cbErr := breakersBefore(ctx, jobCBs)
		if cbErr != nil {
			break // stopped while waiting for the breaker
		}
		e.currentFiles.Store(1, item.Name)
		started := time.Now()
		out := e.deleteJobItem(ctx, srcFs, item)
		e.currentFiles.Delete(1)

		switch {
		case out.stopped:
			releaseCanaries(jobCBs, canaries)
		case out.skipReason != "":
			releaseCanaries(jobCBs, canaries)
			skipped++
			e.skippedCount.Add(1)
			e.log("WARNING", i18n.Tf("log_diff_009", "NCommander: '%s' karşılaştırmadan sonra değişmiş ya da bulunamadı (%s); silinmedi.", item.Path, out.skipReason))
			record(item.Path, out.size, QueueItemStatusSkipped, out.skipReason)
		case out.err != nil:
			breakersError(jobCBs, canaries, out.err, started)
			info, haltNow := halter.ObserveError(out.err)
			errMsg := fmt.Sprintf("%s: %v", item.Path, out.err)
			errs = append(errs, errMsg)
			if isUserStopError(ctx, out.err) {
				e.log("WARNING", i18n.Tf("log_diff_010", "NCommander: '%s' silinemedi: %v", item.Path, out.err))
			} else {
				e.log("ERROR", i18n.Tf("log_diff_010", "NCommander: '%s' silinemedi: %v", item.Path, out.err))
			}
			record(item.Path, out.size, "FAILED", errMsg)
			if haltNow {
				halt = e.deleteHaltEvent(job, info, out.err, errs)
				e.emit("nc:job_halted", *halt)
			}
		default:
			halter.ObserveSuccess()
			breakersSuccess(jobCBs)
			deleted++
			if out.trashed {
				e.log("INFO", i18n.Tf("log_diff_007", "NCommander: Çöp kutusuna taşındı -> '%s'", item.Path))
			} else {
				e.log("INFO", i18n.Tf("log_diff_008", "NCommander: Kalıcı olarak silindi -> '%s'", item.Path))
			}
			record(item.Path, out.size, "COMPLETED", "")
		}
		if out.stopped {
			break
		}
		e.processedCount.Add(1)
		e.emitProgressThrottled(true)
	}

	stopped := e.stopRequested.Load() || ctx.Err() != nil
	e.emitProgressThrottled(true)
	total := int64(len(items))
	switch {
	case stopped:
		e.log("WARNING", i18n.Tf("log_diff_013", "NCommander: Silme işi durduruldu. (%d / %d öğe işlendi)", e.processedCount.Load(), total))
	case halt != nil:
		e.log("WARNING", haltFinalLogLine(opTitle, halt, deleted, total))
	default:
		e.log("INFO", i18n.Tf("log_diff_012", "NCommander: Silme işi bitti: %d silindi, %d atlandı, %d hata.", deleted, skipped, len(errs)))
	}
	return stopped, errs, halt
}

// deleteHaltEvent builds the nc:job_halted event of a delete job (no quota
// state: a delete uploads nothing).
func (e *TransferEngine) deleteHaltEvent(job TransferJob, info gdrive.ErrorInfo, err error, errs []string) *JobHaltedEvent {
	ev := &JobHaltedEvent{
		JobID:       job.ID,
		OpType:      string(OpDelete),
		Code:        info.Class.String(),
		MessageKey:  info.UserMessageKey,
		Reason:      info.Reason,
		Error:       err.Error(),
		Failed:      len(errs),
		FailedFiles: append([]string(nil), errs[:min(len(errs), 10)]...),
		Processed:   e.processedCount.Load(),
		Total:       e.totalTasks.Load(),
	}
	if info.Class == gdrive.ClassStorageFull || info.Class == gdrive.ClassDailyLimit {
		ev.Paused = true
		if info.Class == gdrive.ClassDailyLimit {
			ev.resumeAt = e.clockNow().Add(gdrive.DailyLimitRetryDelay).UTC()
			ev.ResumeAfter = ev.resumeAt.Format(time.RFC3339)
		}
	}
	return ev
}

// deleteRetryDetails: the items of a delete job's retry, one per distinct
// failed path, from the original items (exact name, the stored snapshot,
// no target).
func deleteRetryDetails(orig []QueueItemDetail, failed []QueueItemRecord) []QueueItemDetail {
	seen := make(map[string]bool, len(failed))
	out := make([]QueueItemDetail, 0, len(failed))
	for _, it := range failed {
		if it.SrcPath == "" || seen[it.SrcPath] {
			continue
		}
		seen[it.SrcPath] = true
		d := QueueItemDetail{Path: it.SrcPath, Name: extractBaseName(it.SrcPath)}
		for _, o := range orig {
			if o.Path == it.SrcPath {
				d.IsDir = o.IsDir
				if o.Name != "" {
					d.Name = o.Name
				}
				// The stored snapshot stays: the retry re-verifies it.
				d.Snapshot = o.Snapshot
				break
			}
		}
		d.ExactName = true
		out = append(out, d)
	}
	return out
}

// withoutDeleteJobItems drops the items of delete jobs (and of jobs that
// cannot be read) from a list of failed items of several jobs.
func (e *TransferEngine) withoutDeleteJobItems(items []QueueItemRecord) []QueueItemRecord {
	if e.queueDB == nil {
		return items
	}
	isDelete := map[string]bool{}
	out := items[:0:0]
	for _, it := range items {
		del, known := isDelete[it.JobID]
		if !known {
			rec, err := e.queueDB.GetJob(it.JobID)
			if err != nil {
				e.log("WARNING", i18n.Tf("log_diff_015", "NCommander: İş kaydı okunamadı (İş ID: %s), öğeleri toplu yeniden denemeye alınmadı: %v", it.JobID, err))
			}
			del = err != nil || (rec != nil && strings.EqualFold(strings.TrimSpace(rec.OpType), string(OpDelete)))
			isDelete[it.JobID] = del
		}
		if !del {
			out = append(out, it)
		}
	}
	return out
}
