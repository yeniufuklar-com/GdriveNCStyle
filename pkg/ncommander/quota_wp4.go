package ncommander

// WP4 (docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md §4, §8-D2): quota
// guard wiring of the transfer engine, the PAUSED_QUOTA resume flow and the
// watcher that tells the UI when a paused job may be resumed.

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
)

// testHookBeforeTask (tests only; nil in production) runs right before a
// task is executed; a non-nil error is used as the task's error.
var testHookBeforeTask atomic.Pointer[func(TransferTask) error]

// taskOutcome records whether a task's bytes reached the target (a skipped
// file, a failed upload or a parent-only move write nothing).
type taskOutcome struct {
	written atomic.Bool
	// alreadyDone: found transferred by an earlier attempt.
	alreadyDone atomic.Bool
}

type taskOutcomeKey struct{}

func withTaskOutcome(ctx context.Context, o *taskOutcome) context.Context {
	return context.WithValue(ctx, taskOutcomeKey{}, o)
}

func markAlreadyDone(ctx context.Context) {
	if o, ok := ctx.Value(taskOutcomeKey{}).(*taskOutcome); ok {
		o.alreadyDone.Store(true)
	}
}

// markTaskWritten flags the task of ctx as having written its bytes.
func markTaskWritten(ctx context.Context) {
	if ctx == nil {
		return
	}
	if o, ok := ctx.Value(taskOutcomeKey{}).(*taskOutcome); ok && o != nil {
		o.written.Store(true)
	}
}

// StorageQuota reads about.storageQuota (limit <= 0: unlimited) with the
// source's Drive service (WP4 space guard / pre-flight).
func (s *GDriveFileSource) StorageQuota(ctx context.Context) (int64, int64, error) {
	return gdrive.DriveStorageQuota(ctx, s.Service())
}

// TargetInSharedDrive reports whether the folder dir is in a Shared Drive
// (WP4 review: its files do not use the user's My Drive quota).
func (s *GDriveFileSource) TargetInSharedDrive(ctx context.Context, dir string) (bool, error) {
	id, err := s.ResolveFolderID(ctx, dir)
	if err != nil {
		return false, err
	}
	if id == SharedWithMeVirtualID {
		return false, nil
	}
	srv := s.Service()
	if srv != nil && id != "" && id != "root" && s.resourceKeyHeaderValue() != "" {
		call := srv.Files.Get(id).Fields("id,driveId").SupportsAllDrives(true)
		if ctx != nil {
			call = call.Context(ctx)
		}
		s.applyResourceKeys(call.Header())
		f, err := call.Do()
		if err != nil {
			return false, err
		}
		return f.DriveId != "", nil
	}
	return gdrive.FolderInSharedDrive(ctx, srv, id)
}

// newJobQuota returns the quota state of a job writing to a Drive target
// (nil otherwise) and whether the job is a same-account Drive move (parents
// change only: nothing is uploaded or added to the storage).
func (e *TransferEngine) newJobQuota(job TransferJob) (*gdrive.RunQuota, bool) {
	tgt, ok := job.TgtFs.(*GDriveFileSource)
	if !ok || tgt == nil {
		return nil, false
	}
	sameAccountMove := false
	if src, ok := job.SrcFs.(*GDriveFileSource); ok && src != nil && job.Op == OpMove {
		sameAccountMove = src == tgt || src.AccountID() == tgt.AccountID()
	}
	var guard *gdrive.StorageSpaceGuard
	if !e.noSpaceGuard.Load() {
		targetDir := job.TargetDir
		query := gdrive.SharedDriveAwareQuota(func(ctx context.Context) (bool, error) {
			return tgt.TargetInSharedDrive(ctx, targetDir)
		}, tgt.StorageQuota, e.log)
		guard = gdrive.NewStorageSpaceGuard(query, e.clockNow)
		guard.SetLogger(e.log)
	}
	return gdrive.NewRunQuota(tgt.AccountID(), e.quotaTracker.Load(), guard, e.clockNow), sameAccountMove
}

// ---------------------------------------------------------------------------
// Manager: resume with the original settings, consent, due time
// ---------------------------------------------------------------------------

func (m *Manager) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

// SetDailyUploadTracker attaches the per-account daily upload counter.
func (m *Manager) SetDailyUploadTracker(t *gdrive.DailyUploadTracker) {
	if m == nil || m.transferEngine == nil {
		return
	}
	m.transferEngine.SetDailyUploadTracker(t)
}

// resumeRecord starts job record j again from where it stopped: completed
// files are skipped, the original worker count / speed limit / conflict
// policy are kept (defaults for records written before WP4).
//
// Review fixes: the job is first claimed atomically (status in from ->
// RESUMING), so concurrent resumes of the same job (resume prompt + drawer
// button + startup recovery) start it exactly once; a losing caller does
// nothing and returns nil. The new record is created together with moving
// the COMPLETED items of the old one (ReplaceJobForResume), so the completed
// set survives a new pause or a crash. A job this session already runs or
// queues is never resumed.
func (m *Manager) resumeRecord(ctx context.Context, qdb *QueueDB, j TransferJobRecord, from []string) error {
	m.resumeMu.Lock()
	defer m.resumeMu.Unlock()
	if m.resumedIDs[j.ID] || m.transferEngine.HasJob(j.ID) {
		return nil
	}
	claimed, err := qdb.ClaimJobForResume(j.ID, from)
	if err != nil {
		return err
	}
	if !claimed {
		return nil // another caller resumed it (or its status changed)
	}
	started := false
	defer func() {
		if !started {
			_ = qdb.ReleaseResumeClaim(j.ID)
		}
	}()

	details, items := ParseQueueItemsJSON(j.ItemsJSON)
	if len(items) == 0 {
		return fmt.Errorf("kurtarılan işin öğe listesi ayrıştırılamadı (İş ID: %s)", j.ID)
	}
	// Completed files are read BEFORE the record is replaced so the resumed
	// run skips them. If they cannot be read, do not resume: redoing
	// completed files would duplicate them (keep_both) or rewrite them
	// (overwrite).
	completed, err := qdb.GetCompletedItemPaths(j.ID)
	if err != nil {
		return fmt.Errorf("kurtarılan işin tamamlanan dosyaları okunamadı, iş yeniden başlatılmadı (İş ID: %s): %w", j.ID, err)
	}

	op, err := parseJobOp(j.OpType)
	if err != nil {
		return fmt.Errorf("kurtarılan iş başlatılmadı (İş ID: %s): %w", j.ID, err)
	}
	conflict := ConflictAction(j.ConflictPolicy)
	if conflict == "" {
		conflict = ConflictSmartSkip
	}
	workers := j.WorkerCount
	if workers <= 0 {
		workers = 4
	}
	speed := j.MaxSpeedMBps
	if speed < 0 {
		speed = 0
	}

	// Resolve the sources before the old record is replaced: an account that
	// is not available yet must not lose the job.
	src, err := m.GetSource(j.SrcKind)
	if err != nil {
		return err
	}
	// A delete job has no target (tgt_kind ""): nothing to resolve.
	var tgt FileSource
	targetDir := j.TargetDir
	if op == OpDelete {
		conflict, workers, speed, targetDir = "", 1, 0, ""
	} else if tgt, err = m.GetSource(j.TgtKind); err != nil {
		return err
	}

	itemsPayload := make([]string, len(details))
	for idx, d := range details {
		b, _ := json.Marshal(d)
		itemsPayload[idx] = string(b)
	}
	if err := m.transferEngine.startTransfer(ctx, op, src, itemsPayload, tgt, targetDir, conflict, workers, speed, completed, j.ID); err != nil {
		return err
	}
	started = true
	if m.resumedIDs == nil {
		m.resumedIDs = map[string]bool{}
	}
	m.resumedIDs[j.ID] = true
	return nil
}

// GetRecoverableJobs returns the unfinished jobs the user is asked about at
// startup: everything except PAUSED_QUOTA jobs whose resume time is still in
// the future (QuotaResumeWatcher offers those when they are due).
func (m *Manager) GetRecoverableJobs() ([]TransferJobRecord, error) {
	qdb := m.GetQueueDB()
	if qdb == nil {
		return nil, nil
	}
	jobs, err := qdb.GetUnfinishedJobs()
	if err != nil {
		return nil, err
	}
	now := m.clock()
	out := make([]TransferJobRecord, 0, len(jobs))
	for _, j := range jobs {
		if !j.IsScheduledPause(now) {
			out = append(out, j)
		}
	}
	return out, nil
}

// ResumeQueueJob resumes one PAUSED_QUOTA job (or a PENDING job that is not
// queued in this session, e.g. halted by a permission error) at the user's
// request, before its resume time if the user wishes.
func (m *Manager) ResumeQueueJob(ctx context.Context, jobID string) error {
	qdb := m.GetQueueDB()
	if qdb == nil {
		return fmt.Errorf("kuyruk veritabanı başlatılmamış")
	}
	if m.alreadyResumed(jobID) {
		return nil // resumed a moment ago by another caller
	}
	j, err := qdb.GetJob(jobID)
	if err != nil {
		return err
	}
	if j == nil {
		if m.alreadyResumed(jobID) {
			return nil
		}
		return fmt.Errorf("iş bulunamadı: %s", jobID)
	}
	switch j.Status {
	case JobStatusPausedQuota, JobStatusPending, JobStatusResuming:
	default:
		return fmt.Errorf("iş devam ettirilebilir durumda değil (%s: %s)", jobID, j.Status)
	}
	return m.resumeRecord(ctx, qdb, *j, []string{JobStatusPausedQuota, JobStatusPending})
}

func (m *Manager) alreadyResumed(jobID string) bool {
	m.resumeMu.Lock()
	defer m.resumeMu.Unlock()
	return m.resumedIDs[jobID]
}

// QuotaResumeWatcher reports PAUSED_QUOTA jobs whose resume time has come,
// each job once, so the UI can ask the user whether to resume them (never a
// silent automatic start, §8-D2).
type QuotaResumeWatcher struct {
	m        *Manager
	mu       sync.Mutex
	notified map[string]struct{}
}

// NewQuotaResumeWatcher returns a watcher over m's queue database.
func NewQuotaResumeWatcher(m *Manager) *QuotaResumeWatcher {
	return &QuotaResumeWatcher{m: m, notified: map[string]struct{}{}}
}

// MarkNotified records jobs the user has already been asked about (startup
// recovery prompt).
func (w *QuotaResumeWatcher) MarkNotified(jobs []TransferJobRecord) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, j := range jobs {
		w.notified[j.ID] = struct{}{}
	}
}

// Due returns the paused jobs due at now that were not reported before.
func (w *QuotaResumeWatcher) Due(now time.Time) []TransferJobRecord {
	qdb := w.m.GetQueueDB()
	if qdb == nil {
		return nil
	}
	due, err := qdb.GetDuePausedJobs(now)
	if err != nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []TransferJobRecord
	for _, j := range due {
		if _, seen := w.notified[j.ID]; seen {
			continue
		}
		w.notified[j.ID] = struct{}{}
		out = append(out, j)
	}
	return out
}

// SetStorageSpaceGuard turns the in-job free space guard on or off (config
// "storage_space_guard", default on).
func (e *TransferEngine) SetStorageSpaceGuard(on bool) { e.noSpaceGuard.Store(!on) }

// SetStorageSpaceGuard turns the NCommander free space guard on or off.
func (m *Manager) SetStorageSpaceGuard(on bool) {
	if m == nil || m.transferEngine == nil {
		return
	}
	m.transferEngine.SetStorageSpaceGuard(on)
}
