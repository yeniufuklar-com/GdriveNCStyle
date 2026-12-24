package ncommander

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/cloudrelay"
	"gdrive_mirror_wails/pkg/dropbox"
	"gdrive_mirror_wails/pkg/fsutil"
	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/pkg/i18n"
)

// QueuePreviewItem represents an individual file or directory in a job preview
type QueuePreviewItem struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	IsDir       bool   `json:"is_dir"`
	Size        int64  `json:"size"`
	SizeDisplay string `json:"size_display"`
}

// QueuePreviewResult holds the shallow ephemeral preview result for a queue job
type QueuePreviewResult struct {
	JobID          string             `json:"job_id"`
	Items          []QueuePreviewItem `json:"items"`
	TotalCount     int                `json:"total_count"`
	HasMore        bool               `json:"has_more"`
	TruncatedCount int                `json:"truncated_count"`
	TruncatedText  string             `json:"truncated_text"`
}

// TransferJob represents a single queued or active batch transfer operation
type TransferJob struct {
	ID             string
	Ctx            context.Context
	Op             OperationType
	SrcFs          FileSource
	Items          []string
	ItemsDetail    []QueueItemDetail
	TgtFs          FileSource
	TargetDir      string
	Conflict       ConflictAction
	ConflictPolicy string
	WorkerCount    int
	MaxSpeedMBps   int
	// AlreadyCompleted holds source paths a previous (halted) run of this job
	// already transferred; they are skipped and recorded COMPLETED again
	// unless CompletedCarried (their COMPLETED items were moved to this job
	// when its record was created).
	AlreadyCompleted map[string]struct{}
	CompletedCarried bool
	// DiffID: the diff list (DiffSet) this job was built from, "" for
	// ordinary jobs. CleanupDirs: source folders a diff list move may remove
	// once they are empty. Both live in memory only (not in queue.db): a
	// resumed job has neither.
	DiffID      string
	CleanupDirs []string
	// Resumed: this run continues an earlier job record (halt, pause or a
	// restart). A resumed job keeps re-verifying the snapshots stored in its
	// items (§12.5) although DiffID is gone; so does a retry (new record),
	// which keeps the stored snapshots of the retried items.
	Resumed bool
	// ForceLocalTransfer bypasses the cloud relay for this job even when the relay
	// is enabled globally (e.g. user opted to transfer locally or confirmed fallback).
	ForceLocalTransfer bool
}

// lineageKey carries the lineage root of a retried job into the new record.
type lineageKey struct{}

// TransferEngine manages multi-worker concurrent file transfers between any FileSource backends (Local, GDrive, FTP, SFTP)
type TransferEngine struct {
	mu            sync.Mutex
	isRunning     atomic.Bool
	isPaused      atomic.Bool
	stopRequested atomic.Bool
	scanningDone  atomic.Bool
	// noOrphanCleanup disables the WP7 orphan target folder cleanup (zero
	// value: cleanup on, the §8-D3 default). See SetCleanupEmptyCreatedDirs.
	noOrphanCleanup atomic.Bool
	// afterDriveTrash (optional, set once at construction by the Manager) runs
	// after the orphan cleanup moved Drive folders to the trash: other
	// GDriveFileSource instances of the same account must drop cached IDs.
	afterDriveTrash func()

	processedCount atomic.Int64
	totalTasks     atomic.Int64
	// skippedCount: items of the active job left untouched because their
	// diff list snapshot no longer matched (§12.3); not errors.
	skippedCount   atomic.Int64
	processedBytes atomic.Int64
	totalBytes     atomic.Int64
	activeWorkers  atomic.Int32
	// fxpUnreadable: running FXP transfers whose progress cannot be read.
	fxpUnreadable atomic.Int32
	// fxpOff: the running job has one worker.
	fxpOff, fxpOffLogged atomic.Bool

	RateLimiter *gdrive.RateLimiter

	activeCancel context.CancelFunc
	activeJobID  string
	queueDB      *QueueDB
	jobQueue     []TransferJob
	currentFiles sync.Map // map[int]string -> workerId: filename
	taintedDirs  sync.Map // map[string]bool -> source directory paths that must NOT be removed in OpMove

	streamPreviewMu    sync.RWMutex
	streamPreviewJobID string
	streamPreviewItems []QueuePreviewItem

	taskQueueSize int // queue capacity for taskChan (default: 131072)

	// startingJobs: jobs being recorded, not yet active or queued (by mu).
	startingJobs map[string]bool
	// locks: files reserved by running tasks (see target_reservation.go).
	locks targetRegistry
	// badTargetNames: invalid stored TargetNames already logged (once each).
	badTargetNames sync.Map

	// breakers: one circuit breaker per Google account / source (WP2).
	breakers *breakerSet
	// conc: WP3 adaptive concurrency (mode, AIMD tuning, the job's gate).
	conc           jobConcurrency
	SourceResolver func(kind string) (FileSource, error)

	// WP4: per-account daily upload counter (shared with the upload tab; nil
	// = not counted) and the clock (nil = time.Now; tests inject a fake).
	quotaTracker atomic.Pointer[gdrive.DailyUploadTracker]
	now          func() time.Time
	// noSpaceGuard: config "storage_space_guard" is off (zero value: on).
	noSpaceGuard atomic.Bool

	lastEmitTime    time.Time
	lastBytes       int64
	currentSpeedStr string
	currentSpeedBps float64
	opType          string
	srcKind         string
	tgtKind         string

	Logger       func(level string, msg string)
	EventEmitter func(event string, data interface{})

	// activeJob: the running job (guarded by mu; nil when idle).
	activeJob *TransferJob
	// cloudRelay: optional remote-to-remote cloud relay bridge and concurrency limiter.
	cloudRelayMu  sync.RWMutex
	cloudRelay    CloudRelayBridge
	cloudRelaySem chan struct{}
	// jobQueuedHook / jobFinishedHook (optional, see SetJobQueuedHook and
	// SetJobFinishedHook): the Manager's diff list store follows the jobs.
	jobQueuedHook   atomic.Pointer[func(job TransferJob, replacesJobID string)]
	jobFinishedHook atomic.Pointer[func(jobID, status string)]
}

// SetJobQueuedHook sets fn, called for every job the engine accepts (started
// or queued), right after its record is written and before it can run.
// replacesJobID is the record a resumed job replaces ("" otherwise). fn runs
// with no engine lock held, on the caller's goroutine.
func (e *TransferEngine) SetJobQueuedHook(fn func(job TransferJob, replacesJobID string)) {
	if fn == nil {
		e.jobQueuedHook.Store(nil)
		return
	}
	e.jobQueuedHook.Store(&fn)
}

// SetJobFinishedHook sets fn, called once a job has ended for good: status
// COMPLETED, FAILED or CANCELLED (a queued job cancelled before it ran
// included). A halted job that stays resumable (PENDING after a permanent
// error class, PAUSED_QUOTA) has not finished. fn runs with no engine lock
// held, before the job's nc:job_completed / nc:finished event.
func (e *TransferEngine) SetJobFinishedHook(fn func(jobID, status string)) {
	if fn == nil {
		e.jobFinishedHook.Store(nil)
		return
	}
	e.jobFinishedHook.Store(&fn)
}

func (e *TransferEngine) fireJobFinished(jobID, status string) {
	if jobID == "" {
		return
	}
	if fn := e.jobFinishedHook.Load(); fn != nil {
		(*fn)(jobID, status)
	}
}

// unfinishedJobs returns copies of the running job and of the jobs waiting
// in the in-memory queue.
func (e *TransferEngine) unfinishedJobs() []TransferJob {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]TransferJob, 0, len(e.jobQueue)+1)
	if e.activeJob != nil && e.activeJob.ID == e.activeJobID {
		out = append(out, *e.activeJob)
	}
	return append(out, e.jobQueue...)
}

// NewTransferEngine creates a new TransferEngine
func NewTransferEngine(logger func(string, string), eventEmitter func(string, interface{})) *TransferEngine {
	e := &TransferEngine{
		Logger:        logger,
		EventEmitter:  eventEmitter,
		RateLimiter:   gdrive.NewRateLimiter(0),
		taskQueueSize: 131072,
	}
	e.breakers = newBreakerSet(func(label string) *CircuitBreaker {
		cb := NewCircuitBreaker(func(evt CircuitBreakerEvent) {
			e.emit("nc:circuit_breaker", evt)
		})
		cb.setAccount(label)
		return cb
	})
	return e
}

// breakerFor returns the circuit breaker of key (created on first use, with
// the account label carried by its nc:circuit_breaker events).
func (e *TransferEngine) breakerFor(key, label string) *CircuitBreaker {
	if e.breakers == nil {
		return nil
	}
	return e.breakers.get(key, label)
}

func (e *TransferEngine) log(level string, msg string) {
	if e.Logger != nil {
		e.Logger(level, msg)
	}
}

func (e *TransferEngine) emit(event string, data interface{}) {
	if e.EventEmitter != nil {
		e.EventEmitter(event, data)
	}
}

// SetDailyUploadTracker attaches the per-account daily upload counter (WP4).
func (e *TransferEngine) SetDailyUploadTracker(t *gdrive.DailyUploadTracker) {
	e.quotaTracker.Store(t)
}

func (e *TransferEngine) clockNow() time.Time {
	if e.now != nil {
		return e.now()
	}
	return time.Now()
}

// HasJob reports whether jobID is the active job or waits in the in-memory
// queue.
func (e *TransferEngine) HasJob(jobID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if jobID != "" && e.activeJobID == jobID {
		return true
	}
	for _, j := range e.jobQueue {
		if j.ID == jobID {
			return true
		}
	}
	return false
}

func (e *TransferEngine) IsRunning() bool {
	return e.isRunning.Load()
}

func (e *TransferEngine) IsPaused() bool {
	return e.isPaused.Load()
}

func (e *TransferEngine) Pause() {
	if e.isRunning.Load() {
		e.isPaused.Store(true)
		e.log("INFO", i18n.T("log_operations_001", "NCommander: Aktarım işlemi duraklatıldı."))
	}
}

func (e *TransferEngine) Resume() {
	if e.isRunning.Load() {
		e.isPaused.Store(false)
		e.log("INFO", i18n.T("log_operations_002", "NCommander: Aktarım işlemi devam ettiriliyor."))
	}
}

// GetQueuedJobCount returns the number of jobs currently waiting in the FIFO queue
func (e *TransferEngine) GetQueuedJobCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.jobQueue)
}

// SetQueueDB attaches a persistent SQLite queue database to the transfer engine
func (e *TransferEngine) SetQueueDB(q *QueueDB) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.queueDB = q
}

// GetQueueDB returns the attached persistent SQLite queue database
func (e *TransferEngine) GetQueueDB() *QueueDB {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.queueDB
}

// CancelActiveJob cancels only the currently running active transfer job, leaving queued jobs intact to run next
func (e *TransferEngine) CancelActiveJob() {
	if !e.isRunning.Load() {
		return
	}
	e.mu.Lock()
	cancelFn := e.activeCancel
	activeID := e.activeJobID
	e.mu.Unlock()

	e.log("INFO", i18n.Tf("log_operations_003", "NCommander: Aktif aktarım işi iptal ediliyor (İş ID: %s)... Bekleyen sıradaki işe geçilecek.", activeID))
	if cancelFn != nil {
		cancelFn()
	}
}

// CancelAllJobs stops the active job and cancels/clears all waiting jobs in the queue
func (e *TransferEngine) CancelAllJobs() {
	if e.isRunning.Load() {
		e.stopRequested.Store(true)
		e.isPaused.Store(false)
		e.mu.Lock()
		remaining := e.jobQueue
		e.jobQueue = nil
		cancelFn := e.activeCancel
		activeID := e.activeJobID
		e.mu.Unlock()

		if e.queueDB != nil {
			if activeID != "" {
				_ = e.queueDB.UpdateJobStatus(activeID, "CANCELLED")
			}
			for _, j := range remaining {
				_ = e.queueDB.UpdateJobStatus(j.ID, "CANCELLED")
			}
		}
		// The active job's own goroutine reports its end; queued jobs never run.
		for _, j := range remaining {
			e.fireJobFinished(j.ID, "CANCELLED")
		}

		if cancelFn != nil {
			cancelFn()
		}

		var activeList []string
		e.currentFiles.Range(func(k, v interface{}) bool {
			if s, ok := v.(string); ok && s != "" {
				activeList = append(activeList, fmt.Sprintf("[Worker #%v: %s]", k, s))
			}
			return true
		})

		if len(activeList) > 0 {
			e.log("WARNING", i18n.Tf("log_operations_004", "NCommander: Durdurma isteği: Kalan aktif iş parçacıkları sonlandırılıyor: %s", strings.Join(activeList, ", ")))
		} else {
			e.log("INFO", i18n.T("log_operations_005", "NCommander: Tüm aktarım işleri durduruldu ve bekleyen kuyruk temizlendi."))
		}
	} else {
		e.mu.Lock()
		remaining := e.jobQueue
		e.jobQueue = nil
		e.mu.Unlock()

		if e.queueDB != nil {
			for _, j := range remaining {
				_ = e.queueDB.UpdateJobStatus(j.ID, "CANCELLED")
			}
		}
		for _, j := range remaining {
			e.fireJobFinished(j.ID, "CANCELLED")
		}
	}

	if e.breakers != nil {
		for _, cb := range e.breakers.all() {
			cb.Reset()
		}
	}
}

// clearKeepingLiveJobs runs clear with the jobs this session runs, queues or
// is starting; none of them can appear or vanish while it runs.
func (e *TransferEngine) clearKeepingLiveJobs(clear func(live []string) error) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	var live []string
	if e.activeJobID != "" {
		live = append(live, e.activeJobID)
	}
	for _, j := range e.jobQueue {
		live = append(live, j.ID)
	}
	for id := range e.startingJobs {
		live = append(live, id)
	}
	return clear(live)
}

// CancelQueueJob cancels a specific job by ID, whether it is currently running or waiting in the queue
func (e *TransferEngine) CancelQueueJob(jobID string) error {
	if jobID == "" {
		return fmt.Errorf("jobID boş olamaz")
	}

	e.mu.Lock()
	if e.activeJobID == jobID {
		cancelFn := e.activeCancel
		e.mu.Unlock()
		if e.queueDB != nil {
			_ = e.queueDB.UpdateJobStatus(jobID, "CANCELLED")
		}
		if cancelFn != nil {
			cancelFn()
		}
		e.log("INFO", i18n.Tf("log_operations_006", "NCommander: Aktif aktarım işi iptal edildi (İş ID: %s)", jobID))
		return nil
	}

	// Check in queued jobs
	foundIdx := -1
	for i, j := range e.jobQueue {
		if j.ID == jobID {
			foundIdx = i
			break
		}
	}

	if foundIdx >= 0 {
		e.jobQueue = append(e.jobQueue[:foundIdx], e.jobQueue[foundIdx+1:]...)
		e.mu.Unlock()
		if e.queueDB != nil {
			_ = e.queueDB.UpdateJobStatus(jobID, "CANCELLED")
		}
		e.fireJobFinished(jobID, "CANCELLED")
		e.log("INFO", i18n.Tf("log_operations_007", "NCommander: Kuyruktaki bekleyen iş iptal edildi ve çıkarıldı (İş ID: %s)", jobID))
		return nil
	}
	e.mu.Unlock()

	// If not in active or memory queue, update in SQLite
	if e.queueDB != nil {
		_ = e.queueDB.UpdateJobStatus(jobID, "CANCELLED")
	}
	// A paused or halted job (record only) is no longer resumable.
	e.fireJobFinished(jobID, "CANCELLED")
	return nil
}

// ReorderQueue moves a waiting queued job to newIndex and updates priorities in SQLite
func (e *TransferEngine) ReorderQueue(jobID string, newIndex int) error {
	if jobID == "" {
		return fmt.Errorf("jobID boş olamaz")
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	qLen := len(e.jobQueue)
	if qLen <= 1 {
		return nil
	}

	curIdx := -1
	for i, j := range e.jobQueue {
		if j.ID == jobID {
			curIdx = i
			break
		}
	}

	if curIdx == -1 {
		return fmt.Errorf("iş kuyrukta bulunamadı: %s", jobID)
	}

	if newIndex < 0 {
		newIndex = 0
	}
	if newIndex >= qLen {
		newIndex = qLen - 1
	}

	if curIdx == newIndex {
		return nil
	}

	// Move item from curIdx to newIndex
	job := e.jobQueue[curIdx]
	e.jobQueue = append(e.jobQueue[:curIdx], e.jobQueue[curIdx+1:]...)
	e.jobQueue = append(e.jobQueue[:newIndex], append([]TransferJob{job}, e.jobQueue[newIndex:]...)...)

	// Update priorities in SQLite: higher position gets higher priority
	if e.queueDB != nil {
		for i := range e.jobQueue {
			prio := (qLen - i) * 10
			_ = e.queueDB.UpdateJobPriority(e.jobQueue[i].ID, prio)
		}
	}

	e.log("INFO", i18n.Tf("log_operations_008", "NCommander: Kuyruk yeniden sıralandı (İş ID: %s, Yeni sıra: %d)", jobID, newIndex))
	return nil
}

func (e *TransferEngine) recordStreamPreviewItem(jobID string, item QueuePreviewItem) {
	e.streamPreviewMu.Lock()
	defer e.streamPreviewMu.Unlock()
	if jobID == "" {
		return
	}
	if e.streamPreviewJobID == "" {
		e.streamPreviewJobID = jobID
	} else if e.streamPreviewJobID != jobID {
		return
	}
	if len(e.streamPreviewItems) >= 100 {
		return
	}
	for _, existing := range e.streamPreviewItems {
		if existing.Path == item.Path {
			return
		}
	}
	e.streamPreviewItems = append(e.streamPreviewItems, item)
}

// GetJobPreview returns an ephemeral shallow preview of items for a pending or running transfer job.
// It never writes preview data to SQLite database.
func (e *TransferEngine) GetJobPreview(jobID string) (*QueuePreviewResult, error) {
	if jobID == "" {
		return nil, fmt.Errorf("jobID boş olamaz")
	}

	// 1. Check if the job is actively running
	e.mu.Lock()
	isRunning := e.isRunning.Load()
	activeID := e.activeJobID
	e.mu.Unlock()

	if isRunning && activeID == jobID {
		return e.getRunningJobPreview(jobID)
	}

	// 2. Check if the job is pending in memory (e.jobQueue)
	var pendingJob *TransferJob
	e.mu.Lock()
	for i := range e.jobQueue {
		if e.jobQueue[i].ID == jobID {
			j := e.jobQueue[i]
			pendingJob = &j
			break
		}
	}
	e.mu.Unlock()

	var srcFs FileSource
	var details []QueueItemDetail

	if pendingJob != nil {
		srcFs = pendingJob.SrcFs
		details = pendingJob.ItemsDetail
		if len(details) == 0 && len(pendingJob.Items) > 0 {
			for _, p := range pendingJob.Items {
				details = append(details, QueueItemDetail{
					Path:  p,
					Name:  extractBaseName(p),
					IsDir: false,
				})
			}
		}
	} else if e.queueDB != nil {
		rec, err := e.queueDB.GetJob(jobID)
		if err != nil {
			return nil, fmt.Errorf("kuyruk veritabanından iş okunamadı (%s): %w", jobID, err)
		}
		if rec == nil {
			return nil, fmt.Errorf("iş bulunamadı: %s", jobID)
		}

		if isRunning && rec.Status == "RUNNING" && activeID == jobID {
			return e.getRunningJobPreview(jobID)
		}

		parsedDetails, _ := ParseQueueItemsJSON(rec.ItemsJSON)
		details = parsedDetails

		if e.SourceResolver != nil {
			resolved, err := e.SourceResolver(rec.SrcKind)
			if err == nil {
				srcFs = resolved
			}
		}
	} else {
		return nil, fmt.Errorf("iş bulunamadı: %s", jobID)
	}

	if len(details) == 0 {
		return &QueuePreviewResult{
			JobID:          jobID,
			Items:          []QueuePreviewItem{},
			TotalCount:     0,
			HasMore:        false,
			TruncatedCount: 0,
			TruncatedText:  "",
		}, nil
	}

	// 3. For PENDING jobs: shallow list with 3s timeout
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	return e.buildPendingPreview(ctx, jobID, srcFs, details)
}

func (e *TransferEngine) getRunningJobPreview(jobID string) (*QueuePreviewResult, error) {
	e.streamPreviewMu.RLock()
	previewCopy := make([]QueuePreviewItem, len(e.streamPreviewItems))
	copy(previewCopy, e.streamPreviewItems)
	e.streamPreviewMu.RUnlock()

	var activeItems []QueuePreviewItem
	e.currentFiles.Range(func(key, value interface{}) bool {
		fileName, ok := value.(string)
		if ok && fileName != "" {
			alreadyPresent := false
			for _, it := range previewCopy {
				if it.Name == fileName {
					alreadyPresent = true
					break
				}
			}
			if !alreadyPresent {
				activeItems = append(activeItems, QueuePreviewItem{
					Name:        fileName,
					Path:        fileName,
					IsDir:       false,
					Size:        0,
					SizeDisplay: "Aktarılıyor...",
				})
			}
		}
		return true
	})

	combined := append(activeItems, previewCopy...)
	totalCount := len(combined)
	scannedTasks := int(e.totalTasks.Load())
	if scannedTasks > totalCount {
		totalCount = scannedTasks
	}

	hasMore := false
	truncatedCount := 0
	truncatedText := ""
	if totalCount > 50 {
		hasMore = true
		truncatedCount = totalCount - 50
		truncatedText = fmt.Sprintf("... ve %d dosya daha (aktarımda taranacak)", truncatedCount)
	}

	if len(combined) > 50 {
		combined = combined[:50]
	}

	return &QueuePreviewResult{
		JobID:          jobID,
		Items:          combined,
		TotalCount:     totalCount,
		HasMore:        hasMore,
		TruncatedCount: truncatedCount,
		TruncatedText:  truncatedText,
	}, nil
}

func (e *TransferEngine) buildPendingPreview(ctx context.Context, jobID string, srcFs FileSource, details []QueueItemDetail) (*QueuePreviewResult, error) {
	var previewItems []QueuePreviewItem
	totalCount := 0

	for _, d := range details {
		if ctx.Err() != nil {
			break
		}

		isDir := d.IsDir
		if !isDir && len(details) == 1 && srcFs != nil {
			if st, err := srcFs.Stat(ctx, d.Path); err == nil && st != nil {
				isDir = st.IsDir
			}
		}

		if isDir && srcFs != nil {
			entries, err := srcFs.List(ctx, d.Path)
			if err != nil {
				return nil, fmt.Errorf("klasör listelenemedi (%s): %w", d.Path, err)
			}
			totalCount += len(entries)
			for _, entry := range entries {
				if len(previewItems) < 50 {
					previewItems = append(previewItems, QueuePreviewItem{
						Name:        entry.Name,
						Path:        entry.FullPath,
						IsDir:       entry.IsDir,
						Size:        entry.Size,
						SizeDisplay: FormatSizeDisplay(entry.Size, entry.IsDir),
					})
				}
			}
		} else {
			totalCount++
			if len(previewItems) < 50 {
				previewItems = append(previewItems, QueuePreviewItem{
					Name:        d.Name,
					Path:        d.Path,
					IsDir:       false,
					Size:        0,
					SizeDisplay: "",
				})
			}
		}
	}

	hasMore := false
	truncatedCount := 0
	truncatedText := ""
	if totalCount > 50 {
		hasMore = true
		truncatedCount = totalCount - 50
		truncatedText = fmt.Sprintf("... ve %d dosya daha (aktarımda taranacak)", truncatedCount)
	}

	return &QueuePreviewResult{
		JobID:          jobID,
		Items:          previewItems,
		TotalCount:     totalCount,
		HasMore:        hasMore,
		TruncatedCount: truncatedCount,
		TruncatedText:  truncatedText,
	}, nil
}

// Stop stops the active transfer and clears all queued transfers
func (e *TransferEngine) Stop() {
	e.CancelAllJobs()
}

// SetMaxSpeedMBps dynamically updates the transfer rate limiter (0 = unlimited)
func (e *TransferEngine) SetMaxSpeedMBps(maxSpeedMBps int) {
	if e == nil {
		return
	}
	if maxSpeedMBps < 0 {
		maxSpeedMBps = 0
	}
	if maxSpeedMBps > 10000 {
		maxSpeedMBps = 10000
	}
	if e.RateLimiter == nil {
		e.RateLimiter = gdrive.NewRateLimiter(0)
	}
	if maxSpeedMBps > 0 {
		e.RateLimiter.SetBytesPerSec(int64(maxSpeedMBps) * 1024 * 1024)
	} else {
		e.RateLimiter.SetBytesPerSec(0)
	}
}

// SetRateLimiter sets the shared rate limiter across the transfer engine
func (e *TransferEngine) SetRateLimiter(limiter *gdrive.RateLimiter) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.RateLimiter = limiter
}

func (e *TransferEngine) GetStatus() TransferStatusSummary {
	var curFile string
	e.currentFiles.Range(func(k, v interface{}) bool {
		if s, ok := v.(string); ok && s != "" {
			curFile = s
			return false
		}
		return true
	})

	e.mu.Lock()
	speed := e.currentSpeedStr
	op := e.opType
	qJobs := len(e.jobQueue)
	activeID := e.activeJobID
	e.mu.Unlock()

	return TransferStatusSummary{
		IsRunning:      e.isRunning.Load(),
		IsPaused:       e.isPaused.Load(),
		Processed:      e.processedCount.Load(),
		Total:          e.totalTasks.Load(),
		ProcessedBytes: e.processedBytes.Load(),
		TotalBytes:     e.totalBytes.Load(),
		SpeedStr:       speed,
		CurrentFile:    curFile,
		OpType:         op,
		QueuedJobs:     qJobs,
		ActiveJobID:    activeID,
	}
}

// GetCircuitBreaker returns a representative CircuitBreaker (WP2: breakers
// are per account/source): the one set by SetCircuitBreaker, else the first
// breaker that is not CLOSED, else an idle CLOSED breaker. Never nil.
func (e *TransferEngine) GetCircuitBreaker() *CircuitBreaker {
	return e.breakers.representative()
}

// CircuitBreakers returns every per-account/source breaker created so far.
func (e *TransferEngine) CircuitBreakers() []*CircuitBreaker {
	return e.breakers.all()
}

// SetCircuitBreaker routes every account/source to the single breaker cb
// (legacy single-breaker mode, e.g. for testing); nil restores per-account
// breakers.
func (e *TransferEngine) SetCircuitBreaker(cb *CircuitBreaker) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.breakers == nil {
		// zero-value engine (tests): plain breakers without events
		e.breakers = newBreakerSet(func(label string) *CircuitBreaker {
			b := NewCircuitBreaker(nil)
			b.setAccount(label)
			return b
		})
	}
	e.breakers.setOverride(cb)
}

// ResumeCircuitBreaker manually skips the remaining cooldown of every OPEN
// breaker (all accounts) and switches it to HALF_OPEN Canary mode.
func (e *TransferEngine) ResumeCircuitBreaker() {
	for _, cb := range e.breakers.all() {
		cb.ResumeCircuitBreaker()
	}
}

// RetryFailedItems retrieves all failed items for jobID (or all failed items if jobID is empty)
// and enqueues them as a new TransferJob with status PENDING.
func (e *TransferEngine) RetryFailedItems(jobID string) error {
	return e.retryJob(jobID, nil)
}

// retryJob is RetryFailedItems without the source paths in taken.
func (e *TransferEngine) retryJob(jobID string, taken map[string]bool) error {
	if e.queueDB == nil {
		return fmt.Errorf("kuyruk veritabanı başlatılmamış")
	}

	failedItems, err := e.queueDB.GetFailedItems(jobID)
	if err != nil {
		return fmt.Errorf("hatalı aktarım kayıtları sorgulanamadı: %w", err)
	}
	if jobID == "" {
		return e.retryAllJobs(e.withoutDeleteJobItems(onlyFailedRows(failedItems)))
	}
	nothingToRetry := fmt.Errorf("bu işlem için (%s) yeniden denenecek hatalı dosya bulunamadı", jobID)
	if len(failedItems) == 0 {
		return nothingToRetry
	}
	// A SKIPPED item was left alone on purpose (diff item changed since the
	// compare, move onto itself): retrying it could move it somewhere else.
	failedItems = onlyFailedRows(failedItems)
	if len(taken) > 0 {
		var rest []QueueItemRecord
		for _, it := range failedItems {
			if !taken[it.SrcPath] {
				rest = append(rest, it)
			}
		}
		if failedItems = rest; len(rest) == 0 {
			return nil
		}
	}

	// Determine operation details from the original job if available
	var op OperationType = OpCopy
	var srcKind, tgtKind, targetDir, conflictPolicy string
	conflict := ConflictSmartSkip
	workers, maxSpeed := 4, 0
	// Item details of the original job: when any item has a RelTarget the
	// job keeps the source tree structure and so must its retry.
	var origDetails []QueueItemDetail

	origJob, err := e.queueDB.GetJob(jobID)
	if err != nil || origJob == nil {
		// Operation, sources and target folder are unknown: nothing is copied.
		return errors.New(i18n.Tf("log_operations_073", "NCommander: '%s' işinin kaydı bulunamadı; dosyaların hedef klasörü bilinmediği için yeniden deneme yapılmadı.", jobID))
	}
	origDetails, _ = ParseQueueItemsJSON(origJob.ItemsJSON)
	if len(failedItems) == 0 && isDiffJobDetails(origDetails) {
		return fmt.Errorf("bu işte (%s) yeniden denenecek hatalı öğe yok; atlanan öğeler için yeniden karşılaştırın (F9)", jobID)
	}
	parsed, perr := parseJobOp(origJob.OpType)
	if perr != nil {
		return perr
	}
	op = parsed
	srcKind = origJob.SrcKind
	tgtKind = origJob.TgtKind
	targetDir = origJob.TargetDir
	conflictPolicy = origJob.ConflictPolicy
	if conflictPolicy != "" {
		conflict = ConflictAction(conflictPolicy)
	}
	if origJob.WorkerCount > 0 { // WP4: original settings when known
		workers = origJob.WorkerCount
	}
	if origJob.MaxSpeedMBps > 0 {
		maxSpeed = origJob.MaxSpeedMBps
	}

	if len(failedItems) == 0 {
		return nothingToRetry
	}

	// Collect unique failed file paths
	var items []string
	seen := make(map[string]bool)
	for _, it := range failedItems {
		if !seen[it.SrcPath] {
			seen[it.SrcPath] = true
			items = append(items, it.SrcPath)
		}
	}

	if len(items) == 0 {
		return fmt.Errorf("yeniden denenecek geçerli dosya yolu bulunamadı")
	}

	if e.SourceResolver == nil {
		return fmt.Errorf("dosya kaynak çözümleyicisi tanımlanmamış")
	}

	srcFs, err := e.SourceResolver(srcKind)
	if err != nil {
		return fmt.Errorf("kaynak dosya sistemi çözümlenemedi (%s): %w", srcKind, err)
	}

	if op == OpDelete {
		// A delete job's retry is a delete job again: same source, exact
		// names, the stored snapshots (re-verified again), no target.
		e.log("INFO", i18n.Tf("log_operations_009", "NCommander: %d adet başarısız dosya yeniden kuyruğa ekleniyor (Orijinal İş: %s)...", len(items), jobID))
		_, err := e.startDeleteJob(context.Background(), srcFs, deleteRetryDetails(origDetails, failedItems), "")
		return err
	}

	tgtFs, err := e.SourceResolver(tgtKind)
	if err != nil {
		return fmt.Errorf("hedef dosya sistemi çözümlenemedi (%s): %w", tgtKind, err)
	}

	e.log("INFO", i18n.Tf("log_operations_009", "NCommander: %d adet başarısız dosya yeniden kuyruğa ekleniyor (Orijinal İş: %s)...", len(items), jobID))

	root, err := e.queueDB.lineageRoot(jobID)
	if err != nil {
		return fmt.Errorf("aktarım kayıtları sorgulanamadı: %w", err)
	}
	ctx := context.WithValue(context.Background(), lineageKey{}, root)

	// An empty folder of a remote target means its root.
	if tgtFs.Kind() != SourceLocal {
		if targetDir == "" {
			targetDir = "/"
		}
		for i := range failedItems {
			if failedItems[i].TgtDir == "" {
				failedItems[i].TgtDir = "/"
			}
		}
	}

	// An item found inside a folder item goes back to the folder it had, so
	// that folder must be inside the job's target.
	inFolder := false
	for _, it := range failedItems {
		if isJobItem(srcFs.Kind(), origDetails, it.SrcPath) {
			continue
		}
		inFolder = true
		if rel, ok := relUnder(tgtFs.Kind(), targetDir, it.TgtDir); !ok || !validRelTarget(rel) {
			return errors.New(i18n.Tf("log_operations_074", "NCommander: '%s' için kayıtlı hedef klasör ('%s') işin hedefinin dışında; yeniden deneme yapılmadı.", it.SrcPath, it.TgtDir))
		}
	}

	if inFolder || hasRelTarget(origDetails) || hasDriveID(origDetails) || isDiffJobDetails(origDetails) {
		// A retried diff item keeps its stored snapshots (Snapshot,
		// TargetSnapshot): it is re-verified like the first attempt, so an
		// item changed since the compare (or by the failed attempt) is
		// SKIPPED again — the safe direction. Children of a folder item
		// carry no snapshot (size+MD5 verification still applies to
		// moves). Every item keeps its exact name (ExactName).
		details := withExactName(retryItemDetails(srcFs.Kind(), tgtFs.Kind(), targetDir, origDetails, failedItems), isDiffJobDetails(origDetails))
		_, err := e.startTransferDetails(ctx, op, srcFs, details, tgtFs, targetDir, conflict, workers, maxSpeed, nil, "", "", nil)
		return err
	}

	return e.startTransfer(ctx, op, srcFs, items, tgtFs, targetDir, conflict, workers, maxSpeed, nil, "")
}

// retryAllJobs retries the failed items job by job: each job has its own
// operation, sources, target and policy. A file that failed in several jobs of
// one lineage is queued once, by the newest.
func (e *TransferEngine) retryAllJobs(failed []QueueItemRecord) error {
	var jobs []string
	paths := map[string][]string{}
	for i := len(failed) - 1; i >= 0; i-- {
		it := failed[i]
		if it.JobID == "" {
			continue
		}
		if paths[it.JobID] == nil {
			jobs = append(jobs, it.JobID)
		}
		paths[it.JobID] = append(paths[it.JobID], it.SrcPath)
	}
	if len(jobs) == 0 {
		return fmt.Errorf("yeniden denenecek hatalı dosya bulunamadı")
	}
	var errs []error
	taken := map[string]map[string]bool{} // lineage root -> source paths
	for _, id := range jobs {
		root, err := e.queueDB.lineageRoot(id)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if taken[root] == nil {
			taken[root] = map[string]bool{}
		}
		if err := e.retryJob(id, taken[root]); err != nil {
			errs = append(errs, err)
			continue
		}
		for _, p := range paths[id] {
			taken[root][p] = true
		}
	}
	return errors.Join(errs...)
}

// isJobItem reports whether p is one of the job's own items (not something
// found inside a folder item).
func isJobItem(kind FileSourceKind, items []QueueItemDetail, p string) bool {
	for _, d := range items {
		if rel, ok := relUnder(kind, d.Path, p); ok && rel == "" {
			return true
		}
	}
	return false
}

// hasDriveID reports whether any item names the picked Drive file.
func hasDriveID(details []QueueItemDetail) bool {
	for _, d := range details {
		if d.DriveID != "" {
			return true
		}
	}
	return false
}

// hasRelTarget reports whether any item keeps a relative target folder.
func hasRelTarget(details []QueueItemDetail) bool {
	for _, d := range details {
		if d.RelTarget != "" {
			return true
		}
	}
	return false
}

// retryItemDetails rebuilds the item details of a retry job so every failed
// item goes back to its original target folder (one detail per distinct
// source path, in failed order):
//   - an item of the original job (same source path): its detail as stored
//     (RelTarget, Snapshot, TargetSnapshot);
//   - a file or folder found inside a folder item: the recorded target folder
//     (queue_items.tgt_dir), which for a folder is the folder itself; when
//     that is unusable, the nearest item's target folder + its name + the sub
//     folders in between (no snapshot: the stored one describes the whole
//     folder);
//   - otherwise the recorded target folder (queue_items.tgt_dir) relative
//     to the job's target folder, or the target folder itself.
func retryItemDetails(srcKind, tgtKind FileSourceKind, targetDir string, orig []QueueItemDetail, failed []QueueItemRecord) []QueueItemDetail {
	seen := make(map[string]bool, len(failed))
	out := make([]QueueItemDetail, 0, len(failed))
	for _, it := range failed {
		if it.SrcPath == "" || seen[it.SrcPath] {
			continue
		}
		seen[it.SrcPath] = true
		d := retryItemDetail(srcKind, tgtKind, targetDir, orig, it)
		out = append(out, d)
		if d.DriveID == "" {
			continue
		}
		// Several picked Drive files share this path and the record does not
		// say which one failed; those already transferred are recognised.
		for _, o := range orig {
			if o.Path == it.SrcPath && o.DriveID != "" && o.DriveID != d.DriveID && validRelTarget(o.RelTarget) {
				out = append(out, o)
			}
		}
	}
	return out
}

func retryItemDetail(srcKind, tgtKind FileSourceKind, targetDir string, orig []QueueItemDetail, it QueueItemRecord) QueueItemDetail {
	d := QueueItemDetail{Path: it.SrcPath, Name: extractBaseName(it.SrcPath)}

	var parent *QueueItemDetail
	parentRel := ""
	for i := range orig {
		o := &orig[i]
		if o.Path == "" {
			continue
		}
		rel, ok := relUnder(srcKind, o.Path, it.SrcPath)
		if !ok {
			continue
		}
		if rel == "" { // the item itself
			exact := *o
			exact.Path = it.SrcPath
			if exact.Name == "" {
				exact.Name = d.Name
			}
			if validRelTarget(exact.RelTarget) {
				return exact
			}
			break
		}
		if parent == nil || len(o.Path) > len(parent.Path) {
			parent, parentRel = o, rel
		}
	}
	derived := ""
	if parent != nil {
		d.AllTwins = srcKind == SourceGDrive
		segs := []string{}
		if parent.RelTarget != "" {
			segs = append(segs, parent.RelTarget)
		}
		segs = append(segs, extractBaseName(parent.Path))
		if i := strings.LastIndex(parentRel, "/"); i >= 0 {
			segs = append(segs, parentRel[:i])
		}
		if rel := strings.Join(segs, "/"); validRelTarget(rel) {
			derived = rel
		}
	}
	rel, ok := relUnder(tgtKind, targetDir, it.TgtDir)
	if !ok || !validRelTarget(rel) {
		d.RelTarget = derived
		return d
	}
	if derived != "" {
		// A folder's own record names the folder itself: its parent is meant.
		own := itemTargetDir(tgtKind, targetDir, derived+"/"+d.Name)
		if same, under := relUnder(tgtKind, own, it.TgtDir); under && same == "" {
			rel = path.Dir(rel)
			if rel == "." {
				rel = ""
			}
		}
	}
	d.RelTarget = rel
	return d
}

// relUnder returns child's "/"-separated path relative to parent ("" when
// they are the same path) and whether child is parent or below it, with
// kind's path rules.
func relUnder(kind FileSourceKind, parent, child string) (string, bool) {
	if parent == "" || child == "" || !isSubPath(kind, parent, child) {
		return "", false
	}
	var rel string
	if kind == SourceLocal {
		r, err := filepath.Rel(filepath.Clean(parent), filepath.Clean(child))
		if err != nil {
			return "", false
		}
		rel = filepath.ToSlash(r)
	} else {
		p := strings.TrimSuffix(normalizeVirtualPath(parent), "/")
		rel = strings.TrimPrefix(strings.TrimPrefix(normalizeVirtualPath(child), p), "/")
	}
	if rel == "." {
		rel = ""
	}
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return rel, true
}

// taintDirAndAncestors marks dirPath and all its ancestor directories as tainted so they are not deleted during OpMove cleanup
func (e *TransferEngine) taintDirAndAncestors(kind FileSourceKind, dirPath string) {
	parentOf := filepath.Dir
	if kind == SourceGDrive || kind == SourceDropbox {
		parentOf = path.Dir
	}
	dir := sourceFolderKey(kind, dirPath)
	for dir != "" && dir != "." && dir != "/" && dir != "\\" {
		e.taintedDirs.Store(dir, true)
		parent := parentOf(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
}

// isTainted reports whether dirPath was marked by taintDirAndAncestors. Every
// reader of the tainted set must ask here: the keys have a different form per
// source kind and OS.
func (e *TransferEngine) isTainted(kind FileSourceKind, dirPath string) bool {
	_, ok := e.taintedDirs.Load(sourceFolderKey(kind, dirPath))
	return ok
}

// taintPath marks the parent directory of sourcePath and all its ancestors as tainted so they are not deleted during OpMove cleanup
func (e *TransferEngine) taintPath(kind FileSourceKind, sourcePath string) {
	if kind == SourceGDrive || kind == SourceDropbox {
		e.taintDirAndAncestors(kind, path.Dir(normalizeVirtualPath(sourcePath)))
		return
	}
	e.taintDirAndAncestors(kind, filepath.Dir(sourcePath))
}

// isSameFileSystem returns true if srcFs and tgtFs represent the same storage backend instance
func isSameFileSystem(srcFs, tgtFs FileSource) bool {
	if srcFs == tgtFs {
		return true
	}
	if srcFs.Kind() != tgtFs.Kind() {
		return false
	}
	switch srcFs.Kind() {
	case SourceLocal:
		return true
	case SourceGDrive:
		srcGDrive, okSrc := srcFs.(*GDriveFileSource)
		tgtGDrive, okTgt := tgtFs.(*GDriveFileSource)
		if okSrc && okTgt {
			return srcGDrive.AccountID() == tgtGDrive.AccountID()
		}
		return true
	case SourceDropbox:
		srcDropbox, okSrc := srcFs.(*DropboxFileSource)
		tgtDropbox, okTgt := tgtFs.(*DropboxFileSource)
		if okSrc && okTgt {
			return strings.EqualFold(srcDropbox.AccountID(), tgtDropbox.AccountID())
		}
		return true
	case SourceFTP:
		srcFtp, okSrc := srcFs.(*FTPFileSource)
		tgtFtp, okTgt := tgtFs.(*FTPFileSource)
		if okSrc && okTgt {
			return srcFtp.GetProfile().ID == tgtFtp.GetProfile().ID
		}
		return true
	case SourceSFTP:
		srcSftp, okSrc := srcFs.(*SFTPFileSource)
		tgtSftp, okTgt := tgtFs.(*SFTPFileSource)
		if okSrc && okTgt {
			return srcSftp.GetProfile().ID == tgtSftp.GetProfile().ID
		}
		return true
	case SourceNCShare:
		srcNC, okSrc := srcFs.(interface{ ShareID() string })
		tgtNC, okTgt := tgtFs.(interface{ ShareID() string })
		if okSrc && okTgt {
			return srcNC.ShareID() == tgtNC.ShareID()
		}
		return true
	}
	return true
}

func (e *TransferEngine) isSameBackendInstance(srcFs, tgtFs FileSource) bool {
	return isSameFileSystem(srcFs, tgtFs)
}

func (e *TransferEngine) checkPauseAndStop(ctx context.Context) bool {
	for e.isPaused.Load() {
		if e.stopRequested.Load() || (ctx != nil && ctx.Err() != nil) {
			return true
		}
		time.Sleep(150 * time.Millisecond)
	}
	if e.stopRequested.Load() || (ctx != nil && ctx.Err() != nil) {
		return true
	}
	return false
}

func getSourceKindLabel(fs FileSource) string {
	if fs == nil {
		return ""
	}
	label := string(fs.Kind())
	if accountSource, ok := fs.(interface{ AccountID() string }); ok {
		if accountID := accountSource.AccountID(); accountID != "" {
			label = string(fs.Kind()) + ":" + accountID
		}
	}
	return label
}

func (e *TransferEngine) prepareJobState(job TransferJob) (TransferJob, string, string) {
	if job.WorkerCount <= 0 {
		job.WorkerCount = 4
	}
	if job.WorkerCount > 32 {
		job.WorkerCount = 32
	}
	if job.MaxSpeedMBps < 0 {
		job.MaxSpeedMBps = 0
	}
	if job.MaxSpeedMBps > 10000 {
		job.MaxSpeedMBps = 10000
	}

	e.scanningDone.Store(false)
	e.processedCount.Store(0)
	e.totalTasks.Store(0)
	e.skippedCount.Store(0)
	e.processedBytes.Store(0)
	e.totalBytes.Store(0)
	e.activeWorkers.Store(0)
	e.fxpUnreadable.Store(0)

	srcLabel := getSourceKindLabel(job.SrcFs)
	tgtLabel := getSourceKindLabel(job.TgtFs)

	e.mu.Lock()
	e.lastBytes = 0
	e.currentSpeedStr = "0 KB/s"
	e.currentSpeedBps = 0
	e.opType = string(job.Op)
	e.srcKind = srcLabel
	e.tgtKind = tgtLabel
	e.mu.Unlock()

	e.taintedDirs.Range(func(k, _ interface{}) bool {
		e.taintedDirs.Delete(k)
		return true
	})
	e.currentFiles.Range(func(k, _ interface{}) bool {
		e.currentFiles.Delete(k)
		return true
	})

	if e.RateLimiter == nil {
		e.RateLimiter = gdrive.NewRateLimiter(0)
	}
	if job.MaxSpeedMBps > 0 {
		e.RateLimiter.SetBytesPerSec(int64(job.MaxSpeedMBps) * 1024 * 1024)
	} else {
		e.RateLimiter.SetBytesPerSec(0)
	}

	e.streamPreviewMu.Lock()
	e.streamPreviewJobID = job.ID
	e.streamPreviewItems = make([]QueuePreviewItem, 0, 50)
	if len(job.ItemsDetail) > 0 {
		for _, d := range job.ItemsDetail {
			if len(e.streamPreviewItems) < 50 {
				e.streamPreviewItems = append(e.streamPreviewItems, QueuePreviewItem{
					Name:        d.Name,
					Path:        d.Path,
					IsDir:       d.IsDir,
					Size:        0,
					SizeDisplay: FormatSizeDisplay(0, d.IsDir),
				})
			}
		}
	}
	e.streamPreviewMu.Unlock()

	return job, srcLabel, tgtLabel
}

// finishLocked unifies resetting active transfer job state under e.mu.
// Must be called while holding e.mu.
func (e *TransferEngine) finishLocked() {
	e.isRunning.Store(false)
	e.isPaused.Store(false)
	e.stopRequested.Store(false)
	e.scanningDone.Store(true)
	e.activeCancel = nil
	e.activeJobID = ""
	e.activeJob = nil
}

// SetCloudRelay configures (or clears, when nil) the cloud relay bridge used for
// eligible remote-to-remote transfers. Rebuilds the dedicated concurrency semaphore
// sized to bridge.MaxConcurrent() so an e2-micro relay stays protected from OOM.
func (e *TransferEngine) SetCloudRelay(bridge CloudRelayBridge) {
	var sem chan struct{}
	if bridge != nil && bridge.IsEnabled() {
		limit := bridge.MaxConcurrent()
		if limit < 1 {
			limit = 1
		}
		sem = make(chan struct{}, limit)
	}
	e.cloudRelayMu.Lock()
	e.cloudRelay = bridge
	e.cloudRelaySem = sem
	e.cloudRelayMu.Unlock()
}

// GetCloudRelay returns the currently attached CloudRelayBridge (may be nil).
func (e *TransferEngine) GetCloudRelay() CloudRelayBridge {
	e.cloudRelayMu.RLock()
	defer e.cloudRelayMu.RUnlock()
	return e.cloudRelay
}

func (e *TransferEngine) activeRelayContext() (string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.activeJob == nil {
		return e.activeJobID, false
	}
	return e.activeJobID, e.activeJob.ForceLocalTransfer
}

func (e *TransferEngine) cloudRelaySnapshot() (CloudRelayBridge, chan struct{}) {
	e.cloudRelayMu.RLock()
	defer e.cloudRelayMu.RUnlock()
	return e.cloudRelay, e.cloudRelaySem
}

func (e *TransferEngine) verifyRelayMoveAndDeleteSource(ctx context.Context, task TransferTask, targetPath string) error {
	if task.Op != OpMove || e.stopRequested.Load() || (ctx != nil && ctx.Err() != nil) {
		return nil
	}
	tgtStat, err := task.TargetFs.Stat(ctx, targetPath)
	if err != nil || tgtStat == nil || tgtStat.IsDir {
		e.taintPath(task.SourceFs.Kind(), task.SourcePath)
		e.log("ERROR", i18n.Tf("log_operations_relay_verify_fail", "[Rclone Bulut Rölesi] ❌ '%s' hedef doğrulaması başarısız (%v). Kaynak silinmedi.", task.SourceName, err))
		if err != nil {
			return fmt.Errorf("bulut rölesi taşıma doğrulaması başarısız (%s): %w", task.SourceName, err)
		}
		return fmt.Errorf("bulut rölesi taşıma doğrulaması başarısız: hedef dosya bulunamadı (%s)", task.SourceName)
	}
	if task.Size > 0 && tgtStat.Size != task.Size {
		e.taintPath(task.SourceFs.Kind(), task.SourcePath)
		e.log("ERROR", i18n.Tf("log_operations_relay_size_mismatch", "[Rclone Bulut Rölesi] ❌ '%s' boyut uyuşmazlığı (beklenen %d, hedef %d). Kaynak silinmedi.", task.SourceName, task.Size, tgtStat.Size))
		return fmt.Errorf("bulut rölesi taşıma doğrulaması başarısız: boyut uyuşmazlığı (beklenen %d, hedef %d): %s", task.Size, tgtStat.Size, task.SourceName)
	}
	sameContent := false
	if tgtStat.Md5Checksum != "" {
		if srcStat, sErr := task.SourceFs.Stat(ctx, task.readPath()); sErr == nil && srcStat != nil && srcStat.Md5Checksum != "" {
			if !strings.EqualFold(srcStat.Md5Checksum, tgtStat.Md5Checksum) {
				e.taintPath(task.SourceFs.Kind(), task.SourcePath)
				e.log("ERROR", i18n.Tf("log_operations_relay_md5_mismatch", "[Rclone Bulut Rölesi] ❌ '%s' MD5 uyuşmazlığı (kaynak %s, hedef %s). Kaynak silinmedi.", task.SourceName, srcStat.Md5Checksum, tgtStat.Md5Checksum))
				return fmt.Errorf("bulut rölesi taşıma doğrulaması başarısız: MD5 uyuşmazlığı: %s", task.SourceName)
			}
			sameContent = true
		}
	}
	if gd, ok := task.SourceFs.(*GDriveFileSource); ok && !sameContent && task.listed != nil {
		// rclone read the file by its path, and a size alone does not tell
		// which one: the path must still name only this file.
		only, oErr := gd.onlyItemAt(ctx, task.listed)
		if oErr != nil || !only {
			e.taintPath(task.SourceFs.Kind(), task.SourcePath)
			return localizedError{cause: oErr, msg: i18n.Tf("log_operations_087", "NCommander: '%s': bulut rölesinin hangi Drive dosyasını kopyaladığı kanıtlanamadı (aynı yolda başka bir dosya olabilir). Kaynak silinmedi; hedefteki dosyayı kontrol edin.", task.SourcePath)}
		}
	}
	return e.deleteSourceIfMove(ctx, task, "Rclone Bulut Rölesi Doğrulandı")
}

// StartTransfer starts concurrent transfer in a background goroutine, or queues it in FIFO order if a transfer is already running
func (e *TransferEngine) StartTransfer(
	ctx context.Context,
	op OperationType,
	srcFs FileSource,
	items []string,
	tgtFs FileSource,
	targetDir string,
	conflict ConflictAction,
	workerCount int,
	maxSpeedMBps int,
) {
	e.StartTransferSkipping(ctx, op, srcFs, items, tgtFs, targetDir, conflict, workerCount, maxSpeedMBps, nil)
}

// StartTransferSkipping is StartTransfer for resuming a halted job: source
// paths in alreadyCompleted were transferred by the earlier run and are not
// transferred again (no "(1)" copies under keep_both, no rewrite under
// overwrite). They are recorded COMPLETED under the new job id so a further
// halt/resume cycle still skips them.
func (e *TransferEngine) StartTransferSkipping(
	ctx context.Context,
	op OperationType,
	srcFs FileSource,
	items []string,
	tgtFs FileSource,
	targetDir string,
	conflict ConflictAction,
	workerCount int,
	maxSpeedMBps int,
	alreadyCompleted map[string]struct{},
) {
	_ = e.startTransfer(ctx, op, srcFs, items, tgtFs, targetDir, conflict, workerCount, maxSpeedMBps, alreadyCompleted, "")
}

// startTransfer is StartTransferSkipping that, with replacesJobID set,
// creates the job record by ReplaceJobForResume: the record of the job being
// resumed is replaced and its COMPLETED items move to the new job in one
// transaction. On a database error nothing is started and the old record
// stays (the error is returned).
func (e *TransferEngine) startTransfer(
	ctx context.Context,
	op OperationType,
	srcFs FileSource,
	items []string,
	tgtFs FileSource,
	targetDir string,
	conflict ConflictAction,
	workerCount int,
	maxSpeedMBps int,
	alreadyCompleted map[string]struct{},
	replacesJobID string,
) error {
	return e.startTransferWithOptions(ctx, op, srcFs, items, tgtFs, targetDir, conflict, workerCount, maxSpeedMBps, alreadyCompleted, replacesJobID, false)
}

func (e *TransferEngine) startTransferWithOptions(
	ctx context.Context,
	op OperationType,
	srcFs FileSource,
	items []string,
	tgtFs FileSource,
	targetDir string,
	conflict ConflictAction,
	workerCount int,
	maxSpeedMBps int,
	alreadyCompleted map[string]struct{},
	replacesJobID string,
	forceLocal bool,
) error {
	details := e.parseTransferItems(ctx, srcFs, items)
	_, err := e.startTransferDetailsWithOptions(ctx, op, srcFs, details, tgtFs, targetDir, conflict, workerCount, maxSpeedMBps, alreadyCompleted, replacesJobID, "", nil, forceLocal)
	return err
}

// parseTransferItems turns the items of StartTransfer (absolute paths, JSON
// detail objects, or one JSON array of either) into job item details.
func (e *TransferEngine) parseTransferItems(ctx context.Context, srcFs FileSource, items []string) []QueueItemDetail {
	var details []QueueItemDetail

	if len(items) == 1 && strings.HasPrefix(strings.TrimSpace(items[0]), "[") {
		if parsedDetails, parsedPaths := ParseQueueItemsJSON(items[0]); len(parsedPaths) > 0 {
			details = parsedDetails
		}
	}

	if len(details) == 0 {
		details = make([]QueueItemDetail, 0, len(items))

		for _, rawItem := range items {
			trimmed := strings.TrimSpace(rawItem)
			if trimmed == "" {
				continue
			}

			var detail QueueItemDetail
			isDetailJSON := false
			if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
				if err := json.Unmarshal([]byte(trimmed), &detail); err == nil && detail.Path != "" {
					isDetailJSON = true
					if detail.Name == "" {
						detail.Name = extractBaseName(detail.Path)
					}
				}
			}

			if isDetailJSON {
				details = append(details, detail)
			} else {
				itemPath := trimmed
				baseName := extractBaseName(itemPath)
				isDir := false

				if srcFs != nil {
					if srcFs.Kind() == SourceLocal {
						if fi, err := os.Lstat(itemPath); err == nil {
							isDir = fi.IsDir()
						}
					} else {
						statCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
						if entry, err := srcFs.Stat(statCtx, itemPath); err == nil && entry != nil {
							isDir = entry.IsDir
							if entry.Name != "" {
								baseName = entry.Name
							}
						}
						cancel()
					}
				}

				details = append(details, QueueItemDetail{
					Path:  itemPath,
					Name:  baseName,
					IsDir: isDir,
				})
			}
		}
	}
	return details
}

// startTransferDetails is the single job entry of the engine: it persists the
// job record (ReplaceJobForResume when replacesJobID is set) and starts the
// job, or queues it behind the running one. It returns the new job id.
func (e *TransferEngine) startTransferDetails(
	ctx context.Context,
	op OperationType,
	srcFs FileSource,
	details []QueueItemDetail,
	tgtFs FileSource,
	targetDir string,
	conflict ConflictAction,
	workerCount int,
	maxSpeedMBps int,
	alreadyCompleted map[string]struct{},
	replacesJobID string,
	diffID string,
	cleanupDirs []string,
) (string, error) {
	return e.startTransferDetailsWithOptions(ctx, op, srcFs, details, tgtFs, targetDir, conflict, workerCount, maxSpeedMBps, alreadyCompleted, replacesJobID, diffID, cleanupDirs, false)
}

func (e *TransferEngine) startTransferDetailsWithOptions(
	ctx context.Context,
	op OperationType,
	srcFs FileSource,
	details []QueueItemDetail,
	tgtFs FileSource,
	targetDir string,
	conflict ConflictAction,
	workerCount int,
	maxSpeedMBps int,
	alreadyCompleted map[string]struct{},
	replacesJobID string,
	diffID string,
	cleanupDirs []string,
	forceLocal bool,
) (string, error) {
	switch op {
	case OpCopy, OpMove:
		if srcFs == nil || tgtFs == nil {
			return "", fmt.Errorf("aktarım kaynağı veya hedefi yok (%s)", op)
		}
	case OpDelete:
		// A delete job has no target: nothing target-side is ever touched.
		if srcFs == nil || tgtFs != nil || targetDir != "" {
			return "", fmt.Errorf("silme işinin kaynağı olmalı, hedefi olmamalı")
		}
	default:
		return "", fmt.Errorf("desteklenmeyen iş türü: %s", op)
	}
	cleanPaths := make([]string, len(details))
	for i, d := range details {
		cleanPaths[i] = d.Path
	}

	jobID := fmt.Sprintf("job_%d_%d", fsutil.UniqueNano(), os.Getpid())
	itemsBytes, _ := json.Marshal(details)
	srcLabel := getSourceKindLabel(srcFs)
	tgtLabel := getSourceKindLabel(tgtFs)

	rec := TransferJobRecord{
		ID:             jobID,
		OpType:         string(op),
		SrcKind:        srcLabel,
		TgtKind:        tgtLabel,
		ItemsJSON:      string(itemsBytes),
		TargetDir:      targetDir,
		ConflictPolicy: string(conflict),
		Status:         "PENDING",
		Priority:       0,
		// WP4: kept so a resumed job runs with its original settings.
		WorkerCount:  workerCount,
		MaxSpeedMBps: maxSpeedMBps,
	}

	e.mu.Lock()
	if e.startingJobs == nil {
		e.startingJobs = map[string]bool{}
	}
	e.startingJobs[jobID] = true
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.startingJobs, jobID)
		e.mu.Unlock()
	}()

	carried := false
	if e.queueDB != nil {
		if replacesJobID != "" {
			if err := e.queueDB.ReplaceJobForResume(replacesJobID, rec); err != nil {
				return "", fmt.Errorf("devam ettirilen iş kaydı oluşturulamadı (İş ID: %s): %w", replacesJobID, err)
			}
			carried = true
		} else {
			var err error
			if root, ok := ctx.Value(lineageKey{}).(string); ok {
				err = e.queueDB.EnqueueLineageJob(rec, root)
			} else {
				err = e.queueDB.EnqueueJob(rec)
			}
			if err != nil {
				// An unrecorded job could not protect the files it writes.
				msg := i18n.Tf("log_operations_076", "NCommander: İş kaydı yazılamadı, işlem başlatılmadı: %v", err)
				e.log("ERROR", msg)
				return "", errors.New(msg)
			}
		}
	}

	job := TransferJob{
		ID:               jobID,
		Ctx:              ctx,
		Op:               op,
		SrcFs:            srcFs,
		Items:            cleanPaths,
		ItemsDetail:      details,
		TgtFs:            tgtFs,
		TargetDir:        targetDir,
		Conflict:         conflict,
		ConflictPolicy:   string(conflict),
		WorkerCount:      workerCount,
		MaxSpeedMBps:     maxSpeedMBps,
		AlreadyCompleted: alreadyCompleted,
		CompletedCarried: carried,
		DiffID:           diffID,
		CleanupDirs:        cleanupDirs,
		Resumed:            replacesJobID != "",
		ForceLocalTransfer: forceLocal,
	}
	if fn := e.jobQueuedHook.Load(); fn != nil {
		(*fn)(job, replacesJobID)
	}

	opTitle := i18n.T("log_op_title_copy", "Kopyalama")
	if op == OpMove {
		opTitle = i18n.T("log_op_title_move", "Taşıma")
	} else if op == OpDelete {
		opTitle = i18n.T("log_op_title_delete", "Silme")
	}

	e.mu.Lock()
	if !e.isRunning.CompareAndSwap(false, true) {
		e.jobQueue = append(e.jobQueue, job)
		qLen := len(e.jobQueue)
		e.mu.Unlock()

		e.log("INFO", i18n.Tf("log_operations_010", "NCommander: Aktif işlem devam ediyor. Yeni %s işlemi sıraya alındı (İş ID: %s, Sırada bekleyen: %d işlem).", opTitle, jobID, qLen))
		e.emit("nc:queued", map[string]interface{}{
			"job_id":      jobID,
			"queued_jobs": qLen,
			"op_type":     string(op),
			"item_count":  len(cleanPaths),
			"target_dir":  targetDir,
		})
		e.emitProgressThrottled(true)
		return jobID, nil
	}
	e.isPaused.Store(false)
	e.stopRequested.Store(false)
	e.activeJobID = jobID
	activeCopy := job
	e.activeJob = &activeCopy
	e.mu.Unlock()

	if e.queueDB != nil {
		_ = e.queueDB.UpdateJobStatus(jobID, "RUNNING")
	}

	currentJob, srcLabel, tgtLabel := e.prepareJobState(job)

	go func() {
		defer func() {
			if r := recover(); r != nil {
				e.mu.Lock()
				if e.activeJobID == currentJob.ID {
					e.finishLocked()
				}
				e.mu.Unlock()

				e.streamPreviewMu.Lock()
				if e.streamPreviewJobID == currentJob.ID {
					e.streamPreviewJobID = ""
					e.streamPreviewItems = nil
				}
				e.streamPreviewMu.Unlock()

				e.log("ERROR", i18n.Tf("log_operations_011", "[TransferEngine] PANIC in transfer goroutine: %v", r))
				e.fireJobFinished(currentJob.ID, "FAILED")
			}
		}()

		var cumulativeErrors []string
		// cumulativeSkipped: SKIPPED items of every job of this run (the
		// per-job counter resets in prepareJobState); nc:finished reports the
		// run, like cumulativeErrors, so a skip in an earlier job is not lost.
		var cumulativeSkipped int64

		for {
			stopped, jobErrors, halt := e.executeJob(currentJob, srcLabel, tgtLabel)
			if len(jobErrors) > 0 {
				cumulativeErrors = append(cumulativeErrors, jobErrors...)
			}
			cumulativeSkipped += e.skippedCount.Load()
			var finishHalt *JobHaltedEvent
			if halt != nil && !stopped {
				finishHalt = halt
			}

			var jobFinalStatus string
			if stopped {
				jobFinalStatus = "CANCELLED"
			} else if halt != nil && halt.Paused {
				// WP4 (§8-D2): daily limit / Drive full: paused, resumable from
				// where it stopped once the user agrees.
				jobFinalStatus = JobStatusPausedQuota
			} else if halt != nil {
				// WP1: halted by a permanent error class. The tasks that never
				// ran are not failures: keep the job PENDING (resumable).
				jobFinalStatus = "PENDING"
			} else if len(jobErrors) > 0 {
				jobFinalStatus = "FAILED"
			} else {
				jobFinalStatus = "COMPLETED"
			}
			if e.queueDB != nil && currentJob.ID != "" {
				if jobFinalStatus == JobStatusPausedQuota {
					_ = e.queueDB.UpdateJobPause(currentJob.ID, halt.Code, halt.resumeAt)
				} else {
					_ = e.queueDB.UpdateJobStatus(currentJob.ID, jobFinalStatus)
				}
			}
			switch jobFinalStatus {
			case "COMPLETED", "FAILED", "CANCELLED":
				e.fireJobFinished(currentJob.ID, jobFinalStatus)
			}

			e.mu.Lock()
			if e.stopRequested.Load() {
				remaining := e.jobQueue
				e.jobQueue = nil
				e.finishLocked()
				e.mu.Unlock()

				e.streamPreviewMu.Lock()
				if e.streamPreviewJobID == currentJob.ID {
					e.streamPreviewJobID = ""
					e.streamPreviewItems = nil
				}
				e.streamPreviewMu.Unlock()

				if e.queueDB != nil {
					for _, j := range remaining {
						_ = e.queueDB.UpdateJobStatus(j.ID, "CANCELLED")
					}
				}
				for _, j := range remaining {
					e.fireJobFinished(j.ID, "CANCELLED")
				}

				finalProcessed := e.processedCount.Load()
				finalTotal := e.totalTasks.Load()
				finalBytes := e.processedBytes.Load()
				totalBytes := e.totalBytes.Load()

				e.emit("nc:finished", TransferFinishEvent{
					Processed:      finalProcessed,
					Total:          finalTotal,
					ProcessedBytes: finalBytes,
					TotalBytes:     totalBytes,
					Stopped:        true,
					OpType:         string(currentJob.Op),
					Errors:         cumulativeErrors,
					QueuedJobs:     0,
					Skipped:        cumulativeSkipped,
				})
				return
			}

			if len(e.jobQueue) == 0 {
				e.finishLocked()
				e.mu.Unlock()

				e.streamPreviewMu.Lock()
				if e.streamPreviewJobID == currentJob.ID {
					e.streamPreviewJobID = ""
					e.streamPreviewItems = nil
				}
				e.streamPreviewMu.Unlock()

				finalProcessed := e.processedCount.Load()
				finalTotal := e.totalTasks.Load()
				finalBytes := e.processedBytes.Load()
				totalBytes := e.totalBytes.Load()

				e.emit("nc:finished", withHaltFields(TransferFinishEvent{
					Processed:      finalProcessed,
					Total:          finalTotal,
					ProcessedBytes: finalBytes,
					TotalBytes:     totalBytes,
					Stopped:        stopped,
					OpType:         string(currentJob.Op),
					Errors:         cumulativeErrors,
					QueuedJobs:     0,
					Skipped:        cumulativeSkipped,
				}, finishHalt))
				return
			}

			nextJob := e.jobQueue[0]
			e.jobQueue = e.jobQueue[1:]
			remainingQueue := len(e.jobQueue)
			e.activeCancel = nil
			e.activeJobID = nextJob.ID
			nextCopy := nextJob
			e.activeJob = &nextCopy
			e.mu.Unlock()

			e.emit("nc:job_completed", withHaltFields(TransferFinishEvent{
				Processed:      e.processedCount.Load(),
				Total:          e.totalTasks.Load(),
				ProcessedBytes: e.processedBytes.Load(),
				TotalBytes:     e.totalBytes.Load(),
				Stopped:        stopped,
				OpType:         string(currentJob.Op),
				Errors:         jobErrors,
				QueuedJobs:     remainingQueue,
				Skipped:        e.skippedCount.Load(),
			}, finishHalt))

			currentJob, srcLabel, tgtLabel = e.prepareJobState(nextJob)
			if e.queueDB != nil && currentJob.ID != "" {
				_ = e.queueDB.UpdateJobStatus(currentJob.ID, "RUNNING")
			}
		}
	}()
	return jobID, nil
}

// haltCodePermissionSource is the nc:job_halted code for a move whose source
// deletions are denied (copies are on the target, sources were kept).
const haltCodePermissionSource = "permission_denied_source"

// sourceDeleteError marks a failure to delete the SOURCE of a move after the
// copy succeeded. It is transparent: same message, and errors.Is/As (and so
// gdrive.Classify) see the underlying error.
type sourceDeleteError struct{ err error }

func (e *sourceDeleteError) Error() string { return e.err.Error() }
func (e *sourceDeleteError) Unwrap() error { return e.err }

// isSourceSideError reports whether err came from deleting a move's source
// (local/remote delete or the Drive server-side move cleanup).
func isSourceSideError(err error) bool {
	var sd *sourceDeleteError
	return errors.As(err, &sd) || errors.Is(err, ErrSourceCleanupFailed)
}

// uploadConcurrencyHinter is implemented by sources that size upload chunks by
// the expected number of concurrent uploads (GDriveFileSource).
type uploadConcurrencyHinter interface {
	SetUploadConcurrencyHint(n int)
}

func setUploadConcurrencyHint(fs FileSource, n int) {
	if h, ok := fs.(uploadConcurrencyHinter); ok && h != nil {
		h.SetUploadConcurrencyHint(n)
	}
}

// withHaltFields copies the halt fields of a halted (not user-stopped) job
// into a finish event; halt nil leaves ev unchanged.
func withHaltFields(ev TransferFinishEvent, halt *JobHaltedEvent) TransferFinishEvent {
	if halt == nil {
		return ev
	}
	ev.HaltCode = halt.Code
	ev.HaltMessageKey = halt.MessageKey
	ev.HaltResumeAfter = halt.ResumeAfter
	ev.HaltReason = halt.Reason
	ev.HaltPaused = halt.Paused
	ev.HaltDailyUsed = halt.DailyUsed
	ev.HaltDailyLimit = halt.DailyLimit
	return ev
}

// haltFinalLogLine is the end-of-job log line of a halted job. A paused job
// (daily limit / Drive full, PAUSED_QUOTA) is resumable and is logged as a
// pause, never as a permanent error.
func haltFinalLogLine(opTitle string, halt *JobHaltedEvent, completed, total int64) string {
	if halt.Paused {
		return i18n.Tf("log_operations_064", "NCommander: %s işlemi duraklatıldı [%s/%s]. (%d / %d işlem tamamlandı; kalanlar bekleyen, iş kuyruk panelinden devam ettirilebilir)",
			opTitle, halt.Code, halt.Reason, completed, total)
	}
	return i18n.Tf("log_operations_065", "NCommander: %s işlemi kalıcı hata (%s) nedeniyle durdu. (%d / %d işlem tamamlandı; kalanlar bekleyen)", opTitle, halt.Code, completed, total)
}

// isUserStopError reports whether a task error is only the cancellation of
// the job's context by the user (Durdur / cancel job / cancel all), not a
// transfer failure. A halt never cancels the job context (only its gate).
func isUserStopError(jobCtx context.Context, err error) bool {
	return err != nil && jobCtx.Err() != nil && errors.Is(err, context.Canceled)
}

// executeJob runs one job of the queue with the executor of its type.
func (e *TransferEngine) executeJob(job TransferJob, srcLabel, tgtLabel string) (bool, []string, *JobHaltedEvent) {
	if job.Op == OpDelete {
		return e.executeDeleteJob(job)
	}
	return e.executeTransferJob(job, srcLabel, tgtLabel)
}

// executeTransferJob executes a single TransferJob and returns (stopped,
// errors, halt). halt is non-nil when a permanent error class stopped the job
// (WP1); the event has already been emitted as "nc:job_halted".
func (e *TransferEngine) executeTransferJob(job TransferJob, srcLabel string, tgtLabel string) (bool, []string, *JobHaltedEvent) {
	baseCtx := job.Ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	transferCtx, cancel := context.WithCancel(dropbox.WithLongRetryWait(baseCtx))
	e.mu.Lock()
	e.activeCancel = cancel
	if e.stopRequested.Load() {
		cancel()
	}
	e.mu.Unlock()
	defer cancel()

	op := job.Op
	srcFs := job.SrcFs
	if (op != OpCopy && op != OpMove) || srcFs == nil || job.TgtFs == nil {
		// Never reached through startTransferDetails (it validates the
		// job); a job of another type or without a target is not run.
		msg := i18n.Tf("log_diff_014", "NCommander: Desteklenmeyen aktarım işi çalıştırılmadı (%s).", op)
		e.log("ERROR", msg)
		return false, []string{msg}, nil
	}
	// Every item that carries snapshots is re-verified (§12.3): jobs built
	// from a diff list, their resumed runs (§12.5) and their retries (which
	// keep the stored snapshots). Ordinary jobs carry no snapshots.
	items := jobItemDetails(job)
	tgtFs := job.TgtFs
	targetDir := job.TargetDir
	conflict := job.Conflict
	workerCount := job.WorkerCount

	opTitle := i18n.T("log_op_title_copy", "Kopyalama")
	if op == OpMove {
		opTitle = i18n.T("log_op_title_move", "Taşıma")
	}

	e.log("INFO", i18n.Tf("log_operations_012", "NCommander: %s başlatılıyor (%s ➔ %s, %d iş parçacığı)...", opTitle, srcFs.Kind(), tgtFs.Kind(), workerCount))

	// Size Drive upload chunks for this job's real concurrency (memory budget).
	setUploadConcurrencyHint(tgtFs, workerCount)
	setUploadConcurrencyHint(srcFs, workerCount)

	e.fxpOff.Store(workerCount == 1)
	e.fxpOffLogged.Store(false)
	if workerCount == 1 {
		// Shared hosts may ban a client with many connections.
		defer limitFTPConns(srcFs, tgtFs)()
	}

	// WP5: folder metadata used or created by this job does not expire while
	// it runs (no periodic re-listing in long jobs), and every target folder
	// is ensured once per job instead of once per file task.
	endJobScopes := beginJobScopes(srcFs, tgtFs)
	defer endJobScopes()
	targetDirs := e.newJobTargetDirsFor(tgtFs.Kind())
	claims, err := e.loadJobClaims(job.ID, tgtFs)
	if err != nil {
		// Without the list of written files nothing may be overwritten.
		msg := i18n.Tf("log_operations_077", "NCommander: İşin daha önce yazdığı dosyaların kaydı okunamadı, işlem çalıştırılmadı: %v", err)
		e.log("ERROR", msg)
		return false, []string{msg}, nil
	}

	// WP1: a permanent error class halts the job. gateCtx stops the scanner and
	// every worker before its next task (including workers parked behind the
	// circuit breaker); tasks already in flight keep transferCtx and finish or
	// fail on their own, so nothing is interrupted half-way (moves included).
	halter := gdrive.NewJobHalter()
	// WP2: the breakers of the accounts/sources this job touches; a rate limit
	// on another account never gates this job.
	jobCBs := e.jobBreakers(srcFs, tgtFs)
	gateCtx, closeGate := context.WithCancel(transferCtx)
	defer closeGate()
	// WP3: in auto mode the job's workers pass an AIMD concurrency gate fed
	// by the rate-limit events of the accounts this job touches (nil gate in
	// fixed mode: every call below is a no-op and the job runs as before).
	gate, gateErrSignal, endGate := e.beginJobGate(workerCount, jobCBs)
	defer endGate()
	// WP10: per-account request / rate-limit / wait summary when the job ends.
	jobStatsRec := beginJobStats(jobCBs, gate)
	defer func() { jobStatsRec.finish(e.log, gate) }()
	concurrencyMode := gdrive.ConcurrencyModeFixed
	if gate != nil {
		concurrencyMode = gdrive.ConcurrencyModeAuto
	}
	var haltMu sync.Mutex
	var haltEvent *JobHaltedEvent
	// Tasks of this job that really finished (transferred, or carried over
	// from an earlier run). processedCount also counts failed tasks; the
	// stop / halt log lines report completed work only.
	var completedTasks atomic.Int64
	// WP4: daily soft limit + free space guard of a Drive target (nil for
	// other targets). Same-account Drive moves change parents only: they
	// neither consume storage nor upload bytes, so they are not counted.
	jobQuota, sameAccountMove := e.newJobQuota(job)
	quotaCounts := func(task TransferTask) bool {
		return jobQuota != nil && !task.IsDir && !sameAccountMove
	}
	newHaltEvent := func(info gdrive.ErrorInfo, err error, failedSoFar int, firstFailed []string, nextSize int64) *JobHaltedEvent {
		ev := &JobHaltedEvent{
			JobID:       job.ID,
			OpType:      string(op),
			Code:        info.Class.String(),
			MessageKey:  info.UserMessageKey,
			Reason:      info.Reason,
			Error:       err.Error(),
			Failed:      failedSoFar,
			FailedFiles: firstFailed,
			Processed:   e.processedCount.Load(),
			Total:       e.totalTasks.Load(),
		}
		var softErr *gdrive.DailySoftLimitError
		if errors.As(err, &softErr) {
			ev.DailyUsed, ev.DailyLimit = softErr.Used, softErr.Limit
		}
		if info.Class == gdrive.ClassStorageFull || info.Class == gdrive.ClassDailyLimit {
			ev.Paused = true
			if jobQuota != nil {
				ev.resumeAt = jobQuota.ResumeAfter(info, nextSize)
			} else if info.Class == gdrive.ClassDailyLimit {
				ev.resumeAt = e.clockNow().Add(gdrive.DailyLimitRetryDelay).UTC()
			}
			if !ev.resumeAt.IsZero() {
				ev.ResumeAfter = ev.resumeAt.Format(time.RFC3339)
			}
		}
		return ev
	}

	e.emit("nc:start", map[string]interface{}{
		"job_id":       job.ID,
		"total_files":  int64(0),
		"total_bytes":  int64(0),
		"worker_count": workerCount,
		"op_type":      string(op),
		"src_kind":     srcLabel,
		"tgt_kind":     tgtLabel,
		"target_dir":   targetDir,
		"queued_jobs":  e.GetQueuedJobCount(),
		// WP3: "fixed" or "auto" (worker_count is then the cap).
		"concurrency_mode": concurrencyMode,
	})

	// Bounded task channel (default capacity 131072)
	qSize := e.taskQueueSize
	if qSize <= 0 {
		qSize = 131072
	}
	taskChan := make(chan TransferTask, qSize)
	var sourceFolders []string
	var sourceFoldersMu sync.Mutex
	var scanErr error
	var scanErrMu sync.Mutex

	// 1. Start streaming producer (scanning goroutine)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				e.log("ERROR", i18n.Tf("log_operations_013", "NCommander tarayıcı panik kurtarıldı: %v", r))
			}
			e.scanningDone.Store(true)
			e.emitProgressThrottled(true)
			close(taskChan)
		}()
		scanOpts := scanEnqueueOpts{claims: claims}
		if job.Resumed {
			scanOpts.alreadyCompleted = job.AlreadyCompleted
			// The carried COMPLETED items now belong to this job's record.
			if job.CompletedCarried && e.queueDB != nil && job.ID != "" {
				if sizes, sErr := e.queueDB.GetCompletedItemSizes(job.ID); sErr == nil {
					scanOpts.completedSizes = sizes
				}
			}
		}
		err := e.streamScanAndEnqueueOpts(gateCtx, job.ID, op, srcFs, items, tgtFs, targetDir, taskChan, &sourceFolders, &sourceFoldersMu, scanOpts)
		if err != nil && halter.IsHalted() && errors.Is(err, context.Canceled) {
			err = nil // scan stopped by the halt, not a scan failure
		}
		if err != nil {
			scanErrMu.Lock()
			scanErr = err
			scanErrMu.Unlock()
			e.log("ERROR", i18n.Tf("log_operations_014", "NCommander tarama hatası: %v", err))
		}
	}()

	// 2. Start consumer worker pool immediately
	var wg sync.WaitGroup
	var errorsMu sync.Mutex
	var transferErrors []string

	for w := 1; w <= workerCount; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer func() {
				if r := recover(); r != nil {
					e.log("ERROR", i18n.Tf("log_operations_015", "NCommander iş parçacığı #%d panik kurtarıldı: %v", workerID, r))
				}
				wg.Done()
			}()
			e.activeWorkers.Add(1)
			defer e.activeWorkers.Add(-1)
			// WP3: the gate slot this worker holds (released on a panic too).
			holdingSlot := false
			defer func() {
				if holdingSlot {
					gate.Release()
				}
			}()

			for task := range taskChan {
				if halter.IsHalted() {
					return
				}
				if e.checkPauseAndStop(transferCtx) {
					return
				}

				// A Drive path does not identify a file: a twin, or on a move
				// whatever still is there, takes the normal (proven) path.
				_, done := job.AlreadyCompleted[task.SourcePath]
				if done && !(task.SourceFs.Kind() == SourceGDrive && (task.twin || task.Op == OpMove)) {
					// Resumed job: transferred by the earlier (halted) run.
					targetDirs.markFilled(task.TargetDir) // WP7: holds that file
					if e.queueDB != nil && job.ID != "" && !job.CompletedCarried {
						_ = e.queueDB.RecordItem(job.ID, task.SourcePath, task.TargetDir, task.Size, "COMPLETED", "")
					}
					e.processedBytes.Add(task.Size)
					e.processedCount.Add(1)
					completedTasks.Add(1)
					e.emitProgressThrottled(false)
					continue
				}

				if task.skipReason != "" {
					// Diff list item that failed its snapshot check in the
					// scanner (folder item, vanished item): nothing to run.
					e.recordDiffSkip(job.ID, task, task.skipReason, "")
					e.processedCount.Add(1)
					e.emitProgressThrottled(false)
					continue
				}

				// WP3: wait for a slot of the auto-mode gate (a halt or a
				// cancel closes gateCtx and releases the waiters).
				if gate.Acquire(gateCtx) != nil {
					return
				}
				holdingSlot = true
				canaries, cbErr := breakersBefore(gateCtx, jobCBs)
				if cbErr != nil {
					return // the deferred release frees the slot
				}
				if halter.IsHalted() {
					releaseCanaries(jobCBs, canaries)
					return
				}

				// WP4: pause BEFORE the daily soft limit is passed or the Drive
				// is full. The task never ran: it is not a failure and stays
				// pending for the resume.
				counted := quotaCounts(task)
				if counted {
					if qerr := jobQuota.Before(transferCtx, task.Size); qerr != nil {
						releaseCanaries(jobCBs, canaries)
						info, haltNow := halter.ObserveError(qerr)
						if haltNow {
							errorsMu.Lock()
							failedSoFar := len(transferErrors)
							firstFailed := append([]string(nil), transferErrors[:min(failedSoFar, 10)]...)
							errorsMu.Unlock()
							ev := newHaltEvent(info, qerr, failedSoFar, firstFailed, task.Size)
							haltMu.Lock()
							haltEvent = ev
							haltMu.Unlock()
							closeGate()
							e.log("WARNING", i18n.Tf("log_operations_016", "NCommander: %s işlemi duraklatıldı [%s/%s]: %v. Başlamamış dosyalar bekleyen olarak kaldı; iş kaldığı yerden devam ettirilebilir.",
								opTitle, ev.Code, ev.Reason, qerr))
							e.emit("nc:job_halted", *ev)
						}
						return // the deferred release frees the gate slot
					}
				}

				e.currentFiles.Store(workerID, task.SourceName)

				taskStarted := time.Now()
				outcome := &taskOutcome{}
				// Review: a panicking task still gives back its breaker canary
				// and its quota reservation (the worker's recover then ends
				// the worker; the gate slot is released by its defer).
				err := func() (err error) {
					defer func() {
						if r := recover(); r != nil {
							releaseCanaries(jobCBs, canaries)
							if counted {
								jobQuota.After(task.Size, outcome.written.Load())
							}
							panic(r)
						}
					}()
					if hook := testHookBeforeTask.Load(); hook != nil {
						if herr := (*hook)(task); herr != nil {
							return herr
						}
					}
					taskCtx := context.WithValue(withTaskOutcome(transferCtx, outcome), jobClaimsKey{}, claims)
					return e.executeTaskWithDirs(taskCtx, workerID, task, conflict, targetDirs)
				}()
				if counted {
					jobQuota.After(task.Size, outcome.written.Load())
				}
				skip := asDiffSkip(err)
				if err == nil || isSourceSideError(err) || (skip != nil && skip.targetHolds) {
					// WP7: the file is in its target folder (a move whose source
					// could not be deleted included): never an orphan.
					targetDirs.markFilled(task.TargetDir)
				} else if errors.Is(err, ErrTargetFolderMissing) {
					// WP5: the folder vanished on the target; the next task
					// recreates it instead of failing against the stale one.
					targetDirs.forget(task.TargetDir)
				}
				userStopped := false
				if skip != nil {
					// §12.3: changed since the compare: left untouched and
					// reported, not an error (no breaker / halt accounting).
					releaseCanaries(jobCBs, canaries)
					e.recordDiffSkip(job.ID, task, skip.reason, skip.targetPath)
				} else if err != nil {
					info, haltNow := halter.ObserveError(err)
					breakersError(jobCBs, canaries, err, taskStarted)
					if gateErrSignal && info.Class == gdrive.ClassRateLimited {
						// No account throttle to watch: the task error is the
						// rate-limit signal (WP3).
						gate.OnRateLimited("", time.Now(), time.Time{})
					} else {
						gate.OnFailure()
					}
					if task.Op == OpMove {
						if task.IsDir {
							e.taintDirAndAncestors(task.SourceFs.Kind(), task.SourcePath)
						} else {
							e.taintPath(task.SourceFs.Kind(), task.SourcePath)
						}
					}
					errMsg := fmt.Sprintf("%s: %v", task.SourceName, err)
					errorsMu.Lock()
					transferErrors = append(transferErrors, errMsg)
					failedSoFar := len(transferErrors)
					var firstFailed []string
					if haltNow {
						n := failedSoFar
						if n > 10 {
							n = 10
						}
						firstFailed = append([]string(nil), transferErrors[:n]...)
					}
					errorsMu.Unlock()
					userStopped = isUserStopError(transferCtx, err)
					if userStopped {
						// The user stopped the job: the file was interrupted,
						// not failed by the transfer. Its accounting (error
						// list, FAILED item, move taint) stays as before.
						e.log("WARNING", i18n.Tf("log_operations_017", "NCommander: '%s' aktarımı durdurma isteğiyle yarıda kaldı; dosya tamamlanmadı.", task.SourceName))
					} else {
						e.log("ERROR", i18n.Tf("log_operations_018", "NCommander aktarım hatası (%s): %v", task.SourceName, err))
					}

					if e.queueDB != nil && job.ID != "" {
						_ = e.queueDB.RecordItem(job.ID, task.SourcePath, task.TargetDir, task.Size, "FAILED", errMsg)
					}

					if haltNow {
						ev := newHaltEvent(info, err, failedSoFar, firstFailed, task.Size)
						if info.Class == gdrive.ClassPermissionDenied && isSourceSideError(err) {
							// The copy reached the target; only deleting the
							// source (move) was denied: say so, not "check the
							// target folder permissions".
							ev.Code = haltCodePermissionSource
							ev.MessageKey = "nc_halt_permission_source"
						}
						haltMu.Lock()
						haltEvent = ev
						haltMu.Unlock()
						closeGate()
						if ev.Paused {
							// WP4: daily limit / Drive full reported by Google:
							// the job pauses and can be resumed (PAUSED_QUOTA).
							e.log("WARNING", i18n.Tf("log_operations_019", "NCommander: %s işlemi duraklatıldı [%s/%s]: %v. Yeni görev başlatılmayacak; başlamamış dosyalar bekleyen olarak kaldı, iş kaldığı yerden devam ettirilebilir.",
								opTitle, ev.Code, ev.Reason, err))
						} else {
							e.log("ERROR", i18n.Tf("log_operations_020", "NCommander: %s işlemi kalıcı bir hata nedeniyle durduruldu [%s/%s]: %v. Yeni görev başlatılmayacak; çalışan aktarımlar tamamlanınca iş sonlanır, başlamamış görevler bekleyen (PENDING) olarak kalır.",
								opTitle, ev.Code, ev.Reason, err))
						}
						e.emit("nc:job_halted", *ev)
					}
				} else {
					halter.ObserveSuccess()
					breakersSuccess(jobCBs)
					gate.OnSuccess() // WP3: additive increase
					if e.queueDB != nil && job.ID != "" {
						// A resumed job already carries the row of a file
						// found transferred.
						if !(job.CompletedCarried && outcome.alreadyDone.Load()) {
							_ = e.queueDB.RecordItem(job.ID, task.SourcePath, task.TargetDir, task.Size, "COMPLETED", "")
						}
					}
					completedTasks.Add(1)
				}
				// WP3: free the slot only now, after a halt was recorded and the
				// gate context closed: a waiting worker must not start a doomed
				// task in between.
				holdingSlot = false
				gate.Release()

				// A file interrupted by the user's stop is not processed: the
				// progress / finish counts must not report it as done.
				if !userStopped {
					e.processedCount.Add(1)
				}
				e.currentFiles.Delete(workerID)
				e.emitProgressThrottled(false)
			}
		}(w)
	}

	wg.Wait()

	scanErrMu.Lock()
	if scanErr != nil {
		errorsMu.Lock()
		transferErrors = append(transferErrors, fmt.Sprintf("Tarama hatası: %v", scanErr))
		errorsMu.Unlock()
	}
	scanErrMu.Unlock()

	stopped := e.stopRequested.Load() || (transferCtx.Err() != nil)

	haltMu.Lock()
	halt := haltEvent
	haltMu.Unlock()

	// 3. If Move operation succeeded and not stopped, delete empty source directories from deepest to root
	// (not after a halt: the untransferred remainder is still in the source folders).
	// A diff list move also offers its CleanupDirs (§12.4): only those
	// strictly inside the compare root and on the path of a job item; like
	// every other folder they go only when really empty and not tainted.
	var diffCleanup []string
	if op == OpMove && job.DiffID != "" {
		diffCleanup = e.diffCleanupDirs(srcFs.Kind(), jobItemDetails(job), job.CleanupDirs)
	}
	if op == OpMove && !stopped && halt == nil && scanErr == nil && (len(sourceFolders) > 0 || len(diffCleanup) > 0) {
		sourceFoldersMu.Lock()
		foldersCopy := make([]string, len(sourceFolders), len(sourceFolders)+len(diffCleanup))
		copy(foldersCopy, sourceFolders)
		sourceFoldersMu.Unlock()

		// Deduplicate folders
		seenFolders := make(map[string]bool, len(foldersCopy)+len(diffCleanup))
		var uniqueFolders []string
		for _, f := range foldersCopy {
			key := sourceFolderKey(srcFs.Kind(), f)
			if !seenFolders[key] {
				seenFolders[key] = true
				uniqueFolders = append(uniqueFolders, f)
			}
		}
		// Folders known only from the CleanupDirs list were never scanned
		// by this job: each must still be a folder when its turn comes.
		cleanupOnly := make(map[string]bool, len(diffCleanup))
		for _, f := range diffCleanup {
			key := sourceFolderKey(srcFs.Kind(), f)
			if !seenFolders[key] {
				seenFolders[key] = true
				cleanupOnly[key] = true
				uniqueFolders = append(uniqueFolders, f)
			}
		}
		foldersCopy = uniqueFolders

		// Sort source folders descending by path length to delete children before parents
		sort.Slice(foldersCopy, func(i, j int) bool {
			return len(foldersCopy[i]) > len(foldersCopy[j])
		})

		for _, folderPath := range foldersCopy {
			if e.checkPauseAndStop(transferCtx) {
				break
			}

			if e.isTainted(srcFs.Kind(), folderPath) {
				e.log("INFO", i18n.Tf("log_operations_021", "NCommander: Kaynak klasör korundu (içinde aktarılmayan/korunan öğeler var): '%s'", folderPath))
				continue
			}

			if cleanupOnly[sourceFolderKey(srcFs.Kind(), folderPath)] {
				entry, stErr := srcFs.Stat(transferCtx, folderPath)
				if stErr != nil || entry == nil || !entry.IsDir {
					continue // gone already, or not a folder: never removed
				}
				// Expected for a folder that holds items outside the job
				// (same files, skipped items): kept, not a failure.
				if children, lErr := srcFs.List(transferCtx, folderPath); lErr == nil && countRealChildren(children) > 0 {
					e.log("INFO", i18n.Tf("log_diff_004", "NCommander: Kaynak klasör boş değil, korundu: '%s'", folderPath))
					continue
				}
			}

			if delErr := srcFs.RemoveEmptyDirectory(transferCtx, folderPath); delErr == nil {
				e.log("INFO", i18n.Tf("log_operations_022", "NCommander: Boşalan kaynak klasör silindi -> '%s'", folderPath))
			} else {
				e.taintDirAndAncestors(srcFs.Kind(), folderPath)
				e.log("WARNING", i18n.Tf("log_operations_023", "NCommander: Kaynak klasör silinemedi ('%s'): %v", folderPath, delErr))
			}
		}
	}

	// 4. WP7: the job did not complete (cancelled, halted or with errors):
	// remove the target folders it created and never filled. Every worker has
	// returned (wg.Wait above), so no task of this job writes any more. A
	// completed job keeps everything (empty-folder tasks create empty folders
	// on purpose). A halted job resumed later simply recreates its folders.
	errorsMu.Lock()
	jobHadErrors := len(transferErrors) > 0
	errorsMu.Unlock()
	if (stopped || halt != nil || jobHadErrors) && e.CleanupEmptyCreatedDirs() {
		cleanupCtx, cancelCleanup := context.WithTimeout(context.WithoutCancel(baseCtx), orphanCleanupTimeout)
		e.cleanupOrphanTargetDirs(cleanupCtx, tgtFs, targetDir, targetDirs)
		cancelCleanup()
	}

	e.emitProgressThrottled(true)

	finalProcessed := e.processedCount.Load()
	finalTotal := e.totalTasks.Load()
	finalBytes := e.processedBytes.Load()

	if finalTotal == 0 && scanErr == nil {
		e.log("INFO", i18n.T("log_operations_024", "NCommander: Aktarılacak dosya veya klasör bulunamadı."))
	} else if stopped {
		e.log("WARNING", i18n.Tf("log_operations_025", "NCommander: %s işlemi durduruldu. (%d / %d işlem tamamlandı)", opTitle, completedTasks.Load(), finalTotal))
	} else if halt != nil {
		e.log("WARNING", haltFinalLogLine(opTitle, halt, completedTasks.Load(), finalTotal))
	} else if jobHadErrors {
		errorsMu.Lock()
		errCount := len(transferErrors)
		errorsMu.Unlock()
		e.log("WARNING", i18n.Tf("log_operations_026", "NCommander: %s işlemi %d hata ile tamamlandı. (%d işlem, %s)", opTitle, errCount, finalProcessed, FormatSizeDisplay(finalBytes, false)))
	} else if skipped := e.skippedCount.Load(); skipped > 0 {
		// Items left alone (diff list items changed since the compare, moves
		// onto themselves): the job ran to the end, but not everything listed
		// was done.
		e.log("WARNING", i18n.Tf("log_operations_066", "NCommander: %s işlemi tamamlandı; %d öğe atlandı. (%d işlem, %s)", opTitle, skipped, finalProcessed, FormatSizeDisplay(finalBytes, false)))
	} else {
		e.log("INFO", i18n.Tf("log_operations_027", "NCommander: %s işlemi başarıyla tamamlandı! (%d işlem, %s)", opTitle, finalProcessed, FormatSizeDisplay(finalBytes, false)))
	}

	return stopped, transferErrors, halt
}

// streamScanAndEnqueue scans source items and enqueues TransferTasks into taskChan in streaming fashion
func (e *TransferEngine) streamScanAndEnqueue(
	ctx context.Context,
	jobID string,
	op OperationType,
	srcFs FileSource,
	items []QueueItemDetail,
	tgtFs FileSource,
	targetDir string,
	taskChan chan<- TransferTask,
	sourceFolders *[]string,
	sourceFoldersMu *sync.Mutex,
) error {
	return e.streamScanAndEnqueueOpts(ctx, jobID, op, srcFs, items, tgtFs, targetDir, taskChan, sourceFolders, sourceFoldersMu, scanEnqueueOpts{})
}

// scanEnqueueOpts: job state the scan needs beyond its items.
type scanEnqueueOpts struct {
	// alreadyCompleted: source paths an earlier run of a resumed job already
	// transferred. A diff folder move item with such paths inside it is
	// verified without the count/bytes comparison (part of it is moved
	// already); each remaining file keeps its own move checks.
	alreadyCompleted map[string]struct{}
	// completedSizes: recorded sizes of those paths (nil: unknown, the
	// comparison is then relaxed for folders with completed paths).
	completedSizes map[string]int64
	// claims of the job's lineage (nil: none).
	claims *jobClaims
}

// sourceGone reports that the source is certainly no longer there. The parent
// listing is shared with the scan (cache).
func sourceGone(ctx context.Context, fs FileSource, cache map[string][]FileEntry, parentDir, name, p string) bool {
	list, ok := cache[parentDir]
	if !ok {
		var err error
		list, err = fs.List(ctx, parentDir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			_, err = fs.Stat(ctx, p)
			return errors.Is(err, os.ErrNotExist)
		}
		cache[parentDir] = list // a missing parent: empty
	}
	for i := range list {
		if list[i].Name == name {
			return false
		}
		if strings.EqualFold(normName(list[i].Name), normName(name)) {
			_, err := fs.Stat(ctx, p)
			return errors.Is(err, os.ErrNotExist)
		}
	}
	return true
}

func (e *TransferEngine) streamScanAndEnqueueOpts(
	ctx context.Context,
	jobID string,
	op OperationType,
	srcFs FileSource,
	items []QueueItemDetail,
	tgtFs FileSource,
	targetDir string,
	taskChan chan<- TransferTask,
	sourceFolders *[]string,
	sourceFoldersMu *sync.Mutex,
	opts scanEnqueueOpts,
) error {
	if tgtFs.Kind() == SourceGDrive && isSharedWithMeRoot(targetDir) {
		return fmt.Errorf("sanal 'Benimle Paylaşılanlar' köküne doğrudan aktarım yapılamaz")
	}
	parentCache := make(map[string][]FileEntry)
	driveLists := make(map[string]*driveListing)
	twinsSent := map[string]bool{} // Drive file IDs

	send := func(task TransferTask) error {
		select {
		case taskChan <- task:
			e.totalTasks.Add(1)
			e.emitProgressThrottled(false)
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	// enqueueSkip hands a diff list item that failed its snapshot check to
	// the workers, which record it SKIPPED (§12.3) without running anything.
	// targetName: the item's TargetName (file items; "" otherwise).
	enqueueSkip := func(p, name, tgtDir string, isDir bool, reason, targetName string) error {
		if isDir {
			targetName = ""
		}
		return send(TransferTask{
			SourceFs:     srcFs,
			SourcePath:   p,
			SourceName:   name,
			TargetFs:     tgtFs,
			TargetDir:    tgtDir,
			RelativePath: name,
			IsDir:        isDir,
			Op:           op,
			TargetName:   targetName,
			skipReason:   reason,
		})
	}

	for _, item := range items {
		if e.checkPauseAndStop(ctx) {
			return ctx.Err()
		}
		itemPath := item.Path
		// A diff list item (snapshots set) is the exact path the compare
		// saw: no case-insensitive stand-in for it. Children of a retried
		// folder item have no snapshot but keep the exact name (ExactName).
		diffItem := item.hasSnapshots() || item.ExactName
		// The item's own target folder (RelTarget "" = the job's TargetDir).
		itemTgtDir := itemTargetDir(tgtFs.Kind(), targetDir, item.RelTarget)
		if srcFs.Kind() == SourceGDrive && isSharedWithMeRoot(itemPath) {
			return fmt.Errorf("sanal 'Benimle Paylaşılanlar' klasörü doğrudan kopyalanamaz veya taşınamaz")
		}

		baseName := filepath.Base(itemPath)
		parentDir := filepath.Dir(itemPath)
		if srcFs.Kind() == SourceGDrive {
			parentDir, baseName = driveItemParent(item)
		} else if srcFs.Kind() != SourceLocal {
			baseName = path.Base(itemPath)
			parentDir = path.Dir(itemPath)
		}

		// An earlier attempt of the lineage moved it away: nothing to do, no
		// error. (A resumed job's own completed items are handled as before.)
		if _, resumed := opts.alreadyCompleted[itemPath]; op == OpMove && item.DriveID == "" && !resumed && opts.claims.completedBefore(itemPath) &&
			sourceGone(ctx, srcFs, parentCache, parentDir, baseName, itemPath) {
			e.log("INFO", i18n.Tf("log_operations_082", "NCommander: '%s' bu işin başka bir denemesinde daha önce taşınmıştı; kaynakta artık yok.", itemPath))
			continue
		}

		// Find item info in parent cache
		list, ok := parentCache[parentDir]
		if !ok {
			var err error
			list, err = srcFs.List(ctx, parentDir)
			if err != nil {
				// Fallback to direct Stat if parent directory listing fails
				entry, statErr := srcFs.Stat(ctx, itemPath)
				if statErr == nil && entry != nil && item.DriveID == "" {
					list = []FileEntry{*entry}
				} else {
					return fmt.Errorf("kaynak listelenemedi (%s): %w", parentDir, err)
				}
			}
			parentCache[parentDir] = list
		}
		if _, ok := driveLists[parentDir]; !ok {
			driveLists[parentDir] = newDriveListing(srcFs.Kind(), list)
		}
		listing := driveLists[parentDir]
		if strings.HasPrefix(itemPath, "id:") {
			listing = nil // its folder is not known
		}
		byID := listing != nil && item.DriveID != ""

		if diffItem && !byID {
			// More than one entry answers to the item's name (exact or
			// NFC): a duplicate appeared after the compare (Drive allows
			// same-named items). Neither is known to be the compared item.
			n := 0
			for i := range list {
				if !list[i].IsVirtual && normName(list[i].Name) == normName(baseName) {
					n++
				}
			}
			// Drive twins without a snapshot (retried folder children) are
			// each transferred by ID.
			if n > 1 && !(srcFs.Kind() == SourceGDrive && !item.IsDir && !item.hasSnapshots()) {
				e.log("WARNING", i18n.Tf("log_diff_026", "NCommander: '%s' adını taşıyan birden fazla öğe var (karşılaştırmadan sonra eklenmiş olabilir); atlandı.", itemPath))
				skipTgt := itemTgtDir
				if item.IsDir {
					skipTgt = joinPath(tgtFs.Kind(), itemTgtDir, targetChildName(tgtFs.Kind(), baseName))
				}
				if err := enqueueSkip(itemPath, baseName, skipTgt, item.IsDir, VerifyReasonChanged, item.TargetName); err != nil {
					return err
				}
				continue
			}
		}

		var matched *FileEntry
		if byID {
			if matched = listing.withID(item.DriveID); matched == nil {
				// The picked file is not in its folder any more. Another file
				// with its name is not a stand-in for it.
				_, done := opts.alreadyCompleted[itemPath]
				if (done || opts.claims.completedBefore(itemPath)) && opts.claims.hasID(item.DriveID) {
					if op == OpMove {
						e.log("INFO", i18n.Tf("log_operations_082", "NCommander: '%s' bu işin başka bir denemesinde daha önce taşınmıştı; kaynakta artık yok.", itemPath))
					} else {
						e.log("WARNING", i18n.Tf("log_operations_028", "NCommander: Öğe bulunamadı, atlandı: '%s'", itemPath))
					}
					continue
				}
				if err := send(TransferTask{SourceFs: srcFs, SourcePath: itemPath, SourceName: baseName, TargetFs: tgtFs, TargetDir: itemTgtDir,
					RelativePath: baseName, IsDir: item.IsDir, Op: op, skipReason: VerifyReasonNotFound, twin: true}); err != nil {
					return err
				}
				continue
			}
		}
		for i := range list {
			if matched != nil {
				break
			}
			if !list[i].IsVirtual && list[i].Name == baseName {
				matched = &list[i]
			}
		}
		if matched == nil && diffItem {
			for i := range list {
				if !list[i].IsVirtual && normName(list[i].Name) == normName(baseName) {
					matched = &list[i]
					break
				}
			}
		}
		if matched == nil && !diffItem {
			for i := range list {
				if list[i].IsVirtual {
					continue
				}
				if strings.EqualFold(list[i].Name, baseName) {
					matched = &list[i]
					break
				}
			}
		}

		if matched == nil {
			entry, statErr := srcFs.Stat(ctx, itemPath)
			if statErr == nil && entry != nil && (!diffItem || normName(entry.Name) == normName(baseName)) {
				matched = entry
			}
		}

		if matched == nil {
			e.log("WARNING", i18n.Tf("log_operations_028", "NCommander: Öğe bulunamadı, atlandı: '%s'", itemPath))
			if diffItem {
				// §12.3: "source not found" is reported, not an error. A
				// folder item's record names the folder's own target path
				// (as for a changed folder).
				skipTgt := itemTgtDir
				if item.IsDir {
					skipTgt = joinPath(tgtFs.Kind(), itemTgtDir, targetChildName(tgtFs.Kind(), baseName))
				}
				if err := enqueueSkip(itemPath, baseName, skipTgt, item.IsDir, VerifyReasonNotFound, item.TargetName); err != nil {
					return err
				}
			}
			continue
		}
		if listing != nil && !byID {
			files, dirs := listing.files[matched.Name], listing.dirs[matched.Name]
			ambiguous := files > 1 || files > 0 && dirs > 0
			if matched.Name != baseName && !diffItem {
				// Found ignoring letter case only.
				n := 0
				for i := range list {
					if !list[i].IsVirtual && strings.EqualFold(list[i].Name, baseName) {
						n++
					}
				}
				ambiguous = ambiguous || n > 1
			}
			switch {
			case !ambiguous || item.AllTwins:
			case item.IsDir && dirs > 0:
				for i := range list {
					if list[i].IsDir && !list[i].IsVirtual && list[i].Name == matched.Name {
						matched = &list[i]
						break
					}
				}
			case op == OpMove || dirs > 0 || matched.Name != baseName:
				if err := send(TransferTask{SourceFs: srcFs, SourcePath: itemPath, SourceName: baseName, TargetFs: tgtFs, TargetDir: itemTgtDir,
					RelativePath: baseName, Op: op, twin: true, refusal: errAmbiguousDrivePath(itemPath).Error()}); err != nil {
					return err
				}
				continue
			default:
				e.log("WARNING", i18n.Tf("log_operations_086", "NCommander: '%s' yolunda aynı adlı %d Drive dosyası var; hangisinin istendiği belli olmadığı için hepsi kopyalanıyor.", itemPath, files))
			}
		}
		if listing != nil && listing.dirs[matched.Name] > 1 && (matched.IsDir || item.AllTwins) {
			refused := nestedTwinFolders(op, srcFs, *matched, tgtFs, itemTgtDir)
			if !item.AllTwins {
				refused.refusal = errTwinFolders(itemPath).Error()
			}
			if err := send(refused); err != nil {
				return err
			}
			continue
		}
		if matched.IsVirtual || (srcFs.Kind() == SourceGDrive && isSharedWithMeRoot(matched.FullPath)) {
			return fmt.Errorf("sanal 'Benimle Paylaşılanlar' klasörü doğrudan kopyalanamaz veya taşınamaz")
		}

		// Filter out special files and symlinks on SourceLocal
		var localFi os.FileInfo
		if srcFs.Kind() == SourceLocal {
			fi, lErr := os.Lstat(matched.FullPath)
			if lErr != nil {
				e.log("WARNING", i18n.Tf("log_operations_029", "NCommander: Dosya bilgisi okunamadı ('%s'): %v", matched.FullPath, lErr))
				continue
			}
			localFi = fi
			mode := fi.Mode()
			if mode&(os.ModeSymlink|os.ModeNamedPipe|os.ModeSocket|os.ModeDevice|os.ModeCharDevice) != 0 {
				e.log("WARNING", i18n.Tf("log_operations_030", "NCommander: Özel dosya veya sembolik bağ atlandı: '%s'", matched.FullPath))
				if op == OpMove {
					// It stays in its folder: that folder is not empty.
					e.taintPath(srcFs.Kind(), matched.FullPath)
				}
				if diffItem {
					if err := enqueueSkip(matched.FullPath, matched.Name, itemTgtDir, false, VerifyReasonChanged, item.TargetName); err != nil {
						return err
					}
				}
				continue
			}
		}

		// §12.3: a move or copy re-verifies the item's source before
		// anything of it is enqueued. A folder item is verified once, as a
		// whole (subtree counts and bytes); on failure none of its children
		// is touched. File items are verified again right before they are
		// copied (and, on a move, before the source is deleted). The
		// folder's children are then enqueued from that verifying scan,
		// never from a new listing: what appears later is not moved/copied.
		var verifiedScan *ScanResult
		if (op == OpMove || op == OpCopy) && item.Snapshot != nil {
			skipReason := ""
			if item.Snapshot.IsDir != matched.IsDir {
				skipReason = VerifyReasonChanged
			} else if matched.IsDir {
				cmp, _ := completedFolderCompare(srcFs.Kind(), matched.FullPath, opts.alreadyCompleted, opts.completedSizes)
				if cmp.relaxed {
					e.log("INFO", i18n.Tf("log_diff_005", "NCommander: Devam ettirilen işte '%s' klasörünün bir kısmı zaten taşınmıştı; klasör sayı/boyut karşılaştırması atlandı, kalan her dosya taşınırken ayrıca doğrulanır.", matched.FullPath))
				}
				ok, reason, res, verr := verifyFolder(ctx, srcFs, matched.FullPath, item.Snapshot, cmp)
				if verr != nil && ctx.Err() != nil {
					return ctx.Err()
				}
				if ok && verr == nil {
					verifiedScan = res
				}
				if verr != nil {
					e.log("WARNING", i18n.Tf("log_diff_003", "NCommander: '%s' klasörü yeniden doğrulanamadı: %v", matched.FullPath, verr))
					reason = VerifyReasonChanged
				}
				if !ok || verr != nil {
					skipReason = reason
				}
			}
			if skipReason != "" {
				tgt := itemTgtDir
				if matched.IsDir {
					tgt = joinPath(tgtFs.Kind(), itemTgtDir, targetChildName(tgtFs.Kind(), matched.Name))
				}
				if err := enqueueSkip(matched.FullPath, matched.Name, tgt, matched.IsDir, skipReason, item.TargetName); err != nil {
					return err
				}
				continue
			}
		}

		if matched.IsDir {
			targetPath := joinPath(tgtFs.Kind(), itemTgtDir, targetChildName(tgtFs.Kind(), matched.Name))
			if isFolderIntoItself(srcFs, matched.FullPath, tgtFs, targetPath) {
				return fmt.Errorf("kaynak ve hedef klasör aynı ya da iç içe olamaz: %s -> %s", matched.FullPath, targetPath)
			}

			if verifiedScan != nil {
				if hook := testHookAfterFolderVerify.Load(); hook != nil {
					(*hook)(matched.FullPath)
				}
				plan, ok := e.planVerifiedFolder(op, srcFs, matched, verifiedScan, tgtFs, targetPath)
				if !ok {
					if err := enqueueSkip(matched.FullPath, matched.Name, targetPath, true, VerifyReasonChanged, ""); err != nil {
						return err
					}
					continue
				}
				sourceFoldersMu.Lock()
				*sourceFolders = append(*sourceFolders, matched.FullPath)
				sourceFoldersMu.Unlock()
				for _, pt := range plan {
					if pt.folder != "" {
						sourceFoldersMu.Lock()
						*sourceFolders = append(*sourceFolders, pt.folder)
						sourceFoldersMu.Unlock()
					}
					if pt.preview.Path != "" {
						e.recordStreamPreviewItem(jobID, pt.preview)
					}
					if pt.task.SourcePath == "" {
						continue
					}
					select {
					case taskChan <- pt.task:
						e.totalTasks.Add(1)
						e.totalBytes.Add(pt.task.Size)
						e.emitProgressThrottled(false)
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				continue
			}

			sourceFoldersMu.Lock()
			*sourceFolders = append(*sourceFolders, matched.FullPath)
			sourceFoldersMu.Unlock()

			var ancestors []os.FileInfo
			if localFi != nil {
				ancestors = append(ancestors, localFi)
			}

			err := e.streamScanDirRecursive(ctx, jobID, op, srcFs, matched.FullPath, tgtFs, targetPath, taskChan, sourceFolders, sourceFoldersMu, ancestors)
			if err != nil {
				return err
			}
		} else {
			files := []FileEntry{*matched}
			twin := listing.shared(matched.Name)
			if byID && twinsSent[matched.DriveID] {
				continue
			}
			if byID {
				twinsSent[matched.DriveID] = true
			} else if twin {
				// The path names several files: each goes by its own ID.
				files = files[:0]
				for i := range list {
					if !list[i].IsDir && !list[i].IsVirtual && list[i].Name == matched.Name && !twinsSent[list[i].DriveID] {
						twinsSent[list[i].DriveID] = true
						files = append(files, list[i])
					}
				}
			}
			for _, file := range files {
				e.recordStreamPreviewItem(jobID, QueuePreviewItem{
					Name:        file.Name,
					Path:        file.FullPath,
					IsDir:       false,
					Size:        file.Size,
					SizeDisplay: FormatSizeDisplay(file.Size, false),
				})

				task := TransferTask{
					SourceFs:       srcFs,
					SourcePath:     file.FullPath,
					SourceName:     file.Name,
					TargetFs:       tgtFs,
					TargetDir:      itemTgtDir,
					RelativePath:   file.Name,
					Size:           file.Size,
					ModTime:        file.ModifiedUtc,
					IsDir:          false,
					Op:             op,
					Snapshot:       item.Snapshot,
					TargetSnapshot: item.TargetSnapshot,
					TargetName:     item.TargetName,
				}
				task.setDriveSource(file, twin)
				select {
				case taskChan <- task:
					e.totalTasks.Add(1)
					e.totalBytes.Add(task.Size)
					e.emitProgressThrottled(false)
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
	}

	return nil
}

func (e *TransferEngine) streamScanDirRecursive(
	ctx context.Context,
	jobID string,
	op OperationType,
	srcFs FileSource,
	currentSrcDir string,
	tgtFs FileSource,
	currentTgtDir string,
	taskChan chan<- TransferTask,
	sourceFolders *[]string,
	sourceFoldersMu *sync.Mutex,
	ancestors []os.FileInfo,
) error {
	if e.checkPauseAndStop(ctx) {
		return ctx.Err()
	}

	e.emitScanProgressThrottled(currentSrcDir, e.totalTasks.Load(), e.totalBytes.Load())

	children, err := srcFs.List(ctx, currentSrcDir)
	if err != nil {
		return err
	}

	var validChildren []FileEntry
	for _, child := range children {
		if child.Name == ".." || child.Name == "." {
			continue
		}
		if srcFs.Kind() == SourceLocal {
			cfi, lErr := os.Lstat(child.FullPath)
			if lErr != nil {
				e.log("WARNING", i18n.Tf("log_operations_029", "NCommander: Dosya bilgisi okunamadı ('%s'): %v", child.FullPath, lErr))
				continue
			}
			mode := cfi.Mode()
			if mode&(os.ModeSymlink|os.ModeNamedPipe|os.ModeSocket|os.ModeDevice|os.ModeCharDevice) != 0 {
				e.log("WARNING", i18n.Tf("log_operations_030", "NCommander: Özel dosya veya sembolik bağ atlandı: '%s'", child.FullPath))
				if op == OpMove {
					// It stays in this folder: the folder is not empty
					// after the move and must not be removed.
					e.taintPath(srcFs.Kind(), child.FullPath)
				}
				continue
			}
		}
		validChildren = append(validChildren, child)
	}

	if len(validChildren) == 0 {
		baseName := filepath.Base(currentSrcDir)
		if srcFs.Kind() == SourceGDrive {
			baseName = path.Base(normalizeVirtualPath(currentSrcDir))
		} else if srcFs.Kind() != SourceLocal {
			baseName = path.Base(currentSrcDir)
		}
		dirTask := TransferTask{
			SourceFs:     srcFs,
			SourcePath:   currentSrcDir,
			SourceName:   baseName,
			TargetFs:     tgtFs,
			TargetDir:    currentTgtDir,
			RelativePath: baseName,
			Size:         0,
			ModTime:      nil,
			IsDir:        true,
			Op:           op,
		}
		select {
		case taskChan <- dirTask:
			e.totalTasks.Add(1)
			e.emitProgressThrottled(false)
		case <-ctx.Done():
			return ctx.Err()
		}
		return nil
	}

	listing := newDriveListing(srcFs.Kind(), validChildren)
	twinFolders := map[string]bool{} // reported names
	for _, child := range validChildren {
		childTgtPath := joinPath(tgtFs.Kind(), currentTgtDir, targetChildName(tgtFs.Kind(), child.Name))

		if child.IsDir && listing != nil && listing.dirs[child.Name] > 1 {
			// Walking by path would read one of them for all.
			if twinFolders[child.Name] {
				continue
			}
			twinFolders[child.Name] = true
			e.recordStreamPreviewItem(jobID, QueuePreviewItem{Name: child.Name, Path: child.FullPath, IsDir: true})
			select {
			case taskChan <- nestedTwinFolders(op, srcFs, child, tgtFs, currentTgtDir):
				e.totalTasks.Add(1)
				e.emitProgressThrottled(false)
			case <-ctx.Done():
				return ctx.Err()
			}
			continue
		}

		if child.IsDir {
			sourceFoldersMu.Lock()
			*sourceFolders = append(*sourceFolders, child.FullPath)
			sourceFoldersMu.Unlock()

			e.recordStreamPreviewItem(jobID, QueuePreviewItem{
				Name:        child.Name,
				Path:        child.FullPath,
				IsDir:       true,
				Size:        0,
				SizeDisplay: "",
			})

			childAncestors := ancestors
			if srcFs.Kind() == SourceLocal {
				childFi, statErr := os.Stat(child.FullPath)
				if statErr == nil {
					isCycle := false
					for _, anc := range ancestors {
						if os.SameFile(childFi, anc) {
							e.log("WARNING", i18n.Tf("log_operations_031", "NCommander: Döngüsel dizin (cycle) algılandı, atlandı: '%s'", child.FullPath))
							isCycle = true
							break
						}
					}
					if isCycle {
						continue
					}
					childAncestors = append(childAncestors, childFi)
				}
			}

			err := e.streamScanDirRecursive(ctx, jobID, op, srcFs, child.FullPath, tgtFs, childTgtPath, taskChan, sourceFolders, sourceFoldersMu, childAncestors)
			if err != nil {
				return err
			}
		} else {
			e.recordStreamPreviewItem(jobID, QueuePreviewItem{
				Name:        child.Name,
				Path:        child.FullPath,
				IsDir:       false,
				Size:        child.Size,
				SizeDisplay: FormatSizeDisplay(child.Size, false),
			})

			fileTask := TransferTask{
				SourceFs:     srcFs,
				SourcePath:   child.FullPath,
				SourceName:   child.Name,
				TargetFs:     tgtFs,
				TargetDir:    currentTgtDir,
				RelativePath: child.Name,
				Size:         child.Size,
				ModTime:      child.ModifiedUtc,
				IsDir:        false,
				Op:           op,
			}
			fileTask.setDriveSource(child, listing.shared(child.Name))
			select {
			case taskChan <- fileTask:
				e.totalTasks.Add(1)
				e.totalBytes.Add(fileTask.Size)
				e.emitProgressThrottled(false)
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}

	return nil
}

// ScanAndPrepareTasks discovers directory tree and builds flat task list without creating directories on target during scan
func (e *TransferEngine) ScanAndPrepareTasks(
	ctx context.Context,
	op OperationType,
	srcFs FileSource,
	items []string,
	tgtFs FileSource,
	targetDir string,
) ([]TransferTask, []string, int64, error) {
	return e.scanAndPrepareTasksDetailed(ctx, op, srcFs, detailsForPaths(items), tgtFs, targetDir)
}

// scanAndPrepareTasksDetailed is ScanAndPrepareTasks for job item details:
// every item lands in its own target folder (itemTargetDir of its RelTarget).
func (e *TransferEngine) scanAndPrepareTasksDetailed(
	ctx context.Context,
	op OperationType,
	srcFs FileSource,
	items []QueueItemDetail,
	tgtFs FileSource,
	targetDir string,
) ([]TransferTask, []string, int64, error) {
	if tgtFs.Kind() == SourceGDrive && isSharedWithMeRoot(targetDir) {
		return nil, nil, 0, fmt.Errorf("sanal 'Benimle Paylaşılanlar' köküne doğrudan aktarım yapılamaz")
	}
	var tasks []TransferTask
	var sourceFolders []string
	var totalBytes int64

	parentCache := make(map[string][]FileEntry)
	driveLists := make(map[string]*driveListing)

	for _, item := range items {
		if e.checkPauseAndStop(ctx) {
			return nil, nil, 0, ctx.Err()
		}
		itemPath := item.Path
		itemTgtDir := itemTargetDir(tgtFs.Kind(), targetDir, item.RelTarget)
		if srcFs.Kind() == SourceGDrive && isSharedWithMeRoot(itemPath) {
			return nil, nil, 0, fmt.Errorf("sanal 'Benimle Paylaşılanlar' klasörü doğrudan kopyalanamaz veya taşınamaz")
		}

		baseName := filepath.Base(itemPath)
		parentDir := filepath.Dir(itemPath)
		if srcFs.Kind() == SourceGDrive {
			parentDir, baseName = driveItemParent(item)
		} else if srcFs.Kind() != SourceLocal {
			baseName = path.Base(itemPath)
			parentDir = path.Dir(itemPath)
		}

		// Find item info in parent cache
		list, ok := parentCache[parentDir]
		if !ok {
			var err error
			list, err = srcFs.List(ctx, parentDir)
			if err != nil {
				// Fallback to direct Stat if parent directory listing fails
				entry, statErr := srcFs.Stat(ctx, itemPath)
				if statErr == nil && entry != nil {
					list = []FileEntry{*entry}
				} else {
					return nil, nil, 0, fmt.Errorf("kaynak listelenemedi (%s): %w", parentDir, err)
				}
			}
			parentCache[parentDir] = list
		}

		if _, ok := driveLists[parentDir]; !ok {
			driveLists[parentDir] = newDriveListing(srcFs.Kind(), list)
		}
		listing := driveLists[parentDir]
		matched := listing.withID(item.DriveID)
		if matched == nil && item.DriveID != "" {
			e.log("WARNING", i18n.Tf("log_operations_028", "NCommander: Öğe bulunamadı, atlandı: '%s'", itemPath))
			continue
		}
		for i := range list {
			if matched != nil {
				break
			}
			if !list[i].IsVirtual && list[i].Name == baseName {
				matched = &list[i]
			}
		}
		if matched == nil {
			for i := range list {
				if list[i].IsVirtual {
					continue
				}
				if strings.EqualFold(list[i].Name, baseName) {
					matched = &list[i]
					break
				}
			}
		}

		if matched == nil {
			entry, statErr := srcFs.Stat(ctx, itemPath)
			if statErr == nil && entry != nil {
				matched = entry
			}
		}

		if matched == nil {
			e.log("WARNING", i18n.Tf("log_operations_028", "NCommander: Öğe bulunamadı, atlandı: '%s'", itemPath))
			continue
		}
		if matched.IsVirtual || (srcFs.Kind() == SourceGDrive && isSharedWithMeRoot(matched.FullPath)) {
			return nil, nil, 0, fmt.Errorf("sanal 'Benimle Paylaşılanlar' klasörü doğrudan kopyalanamaz veya taşınamaz")
		}

		var localFi os.FileInfo
		if srcFs.Kind() == SourceLocal {
			fi, lErr := os.Lstat(matched.FullPath)
			if lErr != nil {
				e.log("WARNING", i18n.Tf("log_operations_029", "NCommander: Dosya bilgisi okunamadı ('%s'): %v", matched.FullPath, lErr))
				continue
			}
			localFi = fi
			mode := fi.Mode()
			if mode&(os.ModeSymlink|os.ModeNamedPipe|os.ModeSocket|os.ModeDevice|os.ModeCharDevice) != 0 {
				e.log("WARNING", i18n.Tf("log_operations_030", "NCommander: Özel dosya veya sembolik bağ atlandı: '%s'", matched.FullPath))
				continue
			}
		}

		if matched.IsDir && listing != nil && listing.dirs[matched.Name] > 1 {
			tasks = append(tasks, nestedTwinFolders(op, srcFs, *matched, tgtFs, itemTgtDir))
			continue
		}

		if matched.IsDir {
			targetPath := joinPath(tgtFs.Kind(), itemTgtDir, targetChildName(tgtFs.Kind(), matched.Name))
			if isFolderIntoItself(srcFs, matched.FullPath, tgtFs, targetPath) {
				return nil, nil, 0, fmt.Errorf("kaynak ve hedef klasör aynı ya da iç içe olamaz: %s -> %s", matched.FullPath, targetPath)
			}

			sourceFolders = append(sourceFolders, matched.FullPath)

			var ancestors []os.FileInfo
			if localFi != nil {
				ancestors = append(ancestors, localFi)
			}

			err := e.scanDirRecursive(ctx, op, srcFs, matched.FullPath, tgtFs, targetPath, &tasks, &sourceFolders, &totalBytes, ancestors)
			if err != nil {
				return nil, nil, 0, err
			}
		} else {
			task := TransferTask{
				SourceFs:     srcFs,
				SourcePath:   matched.FullPath,
				SourceName:   matched.Name,
				TargetFs:     tgtFs,
				TargetDir:    itemTgtDir,
				RelativePath: matched.Name,
				Size:         matched.Size,
				ModTime:      matched.ModifiedUtc,
				IsDir:        false,
				Op:           op,
				TargetName:   item.TargetName,
			}
			task.setDriveSource(*matched, listing.shared(matched.Name))
			tasks = append(tasks, task)
			totalBytes += matched.Size
		}
	}

	return tasks, sourceFolders, totalBytes, nil
}

func (e *TransferEngine) scanDirRecursive(
	ctx context.Context,
	op OperationType,
	srcFs FileSource,
	currentSrcDir string,
	tgtFs FileSource,
	currentTgtDir string,
	tasks *[]TransferTask,
	sourceFolders *[]string,
	totalBytes *int64,
	ancestors []os.FileInfo,
) error {
	if e.checkPauseAndStop(ctx) {
		return ctx.Err()
	}

	e.emitScanProgressThrottled(currentSrcDir, int64(len(*tasks)), *totalBytes)

	children, err := srcFs.List(ctx, currentSrcDir)
	if err != nil {
		return err
	}

	var validChildren []FileEntry
	for _, child := range children {
		if child.Name == ".." || child.Name == "." {
			continue
		}
		if srcFs.Kind() == SourceLocal {
			cfi, lErr := os.Lstat(child.FullPath)
			if lErr != nil {
				e.log("WARNING", i18n.Tf("log_operations_029", "NCommander: Dosya bilgisi okunamadı ('%s'): %v", child.FullPath, lErr))
				continue
			}
			mode := cfi.Mode()
			if mode&(os.ModeSymlink|os.ModeNamedPipe|os.ModeSocket|os.ModeDevice|os.ModeCharDevice) != 0 {
				e.log("WARNING", i18n.Tf("log_operations_030", "NCommander: Özel dosya veya sembolik bağ atlandı: '%s'", child.FullPath))
				continue
			}
		}
		validChildren = append(validChildren, child)
	}

	if len(validChildren) == 0 {
		baseName := filepath.Base(currentSrcDir)
		if srcFs.Kind() == SourceGDrive {
			baseName = path.Base(normalizeVirtualPath(currentSrcDir))
		} else if srcFs.Kind() != SourceLocal {
			baseName = path.Base(currentSrcDir)
		}
		*tasks = append(*tasks, TransferTask{
			SourceFs:     srcFs,
			SourcePath:   currentSrcDir,
			SourceName:   baseName,
			TargetFs:     tgtFs,
			TargetDir:    currentTgtDir,
			RelativePath: baseName,
			Size:         0,
			ModTime:      nil,
			IsDir:        true,
			Op:           op,
		})
		return nil
	}

	listing := newDriveListing(srcFs.Kind(), validChildren)
	twinFolders := map[string]bool{} // reported names
	for _, child := range validChildren {
		childTgtPath := joinPath(tgtFs.Kind(), currentTgtDir, targetChildName(tgtFs.Kind(), child.Name))

		if child.IsDir && listing != nil && listing.dirs[child.Name] > 1 {
			if !twinFolders[child.Name] {
				twinFolders[child.Name] = true
				*tasks = append(*tasks, nestedTwinFolders(op, srcFs, child, tgtFs, currentTgtDir))
			}
			continue
		}

		if child.IsDir {
			*sourceFolders = append(*sourceFolders, child.FullPath)

			childAncestors := ancestors
			if srcFs.Kind() == SourceLocal {
				childFi, statErr := os.Stat(child.FullPath)
				if statErr == nil {
					isCycle := false
					for _, anc := range ancestors {
						if os.SameFile(childFi, anc) {
							e.log("WARNING", i18n.Tf("log_operations_031", "NCommander: Döngüsel dizin (cycle) algılandı, atlandı: '%s'", child.FullPath))
							isCycle = true
							break
						}
					}
					if isCycle {
						continue
					}
					childAncestors = append(childAncestors, childFi)
				}
			}

			err := e.scanDirRecursive(ctx, op, srcFs, child.FullPath, tgtFs, childTgtPath, tasks, sourceFolders, totalBytes, childAncestors)
			if err != nil {
				return err
			}
		} else {
			task := TransferTask{
				SourceFs:     srcFs,
				SourcePath:   child.FullPath,
				SourceName:   child.Name,
				TargetFs:     tgtFs,
				TargetDir:    currentTgtDir,
				RelativePath: child.Name,
				Size:         child.Size,
				ModTime:      child.ModifiedUtc,
				IsDir:        false,
				Op:           op,
			}
			task.setDriveSource(child, listing.shared(child.Name))
			*tasks = append(*tasks, task)
			*totalBytes += child.Size
		}
	}

	return nil
}

// deleteSourceIfMove deletes the source file if task is OpMove and operation is not cancelled.
// Performs a TOCTOU check on SourceLocal to ensure the file has not been modified since queued.
func (e *TransferEngine) deleteSourceIfMove(ctx context.Context, task TransferTask, reason string) error {
	if task.Op != OpMove || e.stopRequested.Load() || (ctx != nil && ctx.Err() != nil) {
		return nil
	}
	if task.IsDir {
		return fmt.Errorf("taşıma sırasında klasör doğrudan Delete ile silinemez: %s", task.SourcePath)
	}

	// §12.3: a diff list move re-reads the source right before deleting it;
	// changed since the compare (also during the copy) → kept and skipped.
	// The target holds the copy that was just verified.
	if task.Snapshot != nil {
		ok, why, verr := verifySnapshot(freshSource(ctx), task.SourceFs, task.readPath(), task.Snapshot, snapshotTolerance(task.SourceFs.Kind()))
		if verr != nil {
			e.taintPath(task.SourceFs.Kind(), task.SourcePath)
			return fmt.Errorf("kaynak silinmeden önce yeniden doğrulanamadı (%s): %w", task.SourcePath, verr)
		}
		if !ok {
			e.taintPath(task.SourceFs.Kind(), task.SourcePath)
			return &diffSkipError{reason: why, targetHolds: true}
		}
	}

	// TOCTOU check on SourceLocal: verify size and modification time haven't changed since queued
	if task.SourceFs.Kind() == SourceLocal {
		fi, err := os.Lstat(task.SourcePath)
		if err != nil {
			e.log("WARNING", i18n.Tf("log_operations_032", "NCommander: Taşıma (%s) - TOCTOU kontrolü başarısız ('%s'): %v", reason, task.SourcePath, err))
			e.taintPath(task.SourceFs.Kind(), task.SourcePath)
			return err
		}
		if fi.Size() != task.Size {
			e.log("WARNING", i18n.Tf("log_operations_033", "NCommander: Taşıma (%s) - TOCTOU uyarısı: '%s' boyutu değişti (%d != %d), silme iptal edildi!",
				reason, task.SourcePath, fi.Size(), task.Size))
			e.taintPath(task.SourceFs.Kind(), task.SourcePath)
			return fmt.Errorf("dosya boyutu aktarım sırasında değişti: %s", task.SourcePath)
		}
		if task.ModTime != nil {
			diff := fi.ModTime().Sub(*task.ModTime)
			if diff < -1*time.Second || diff > 1*time.Second {
				e.log("WARNING", i18n.Tf("log_operations_034", "NCommander: Taşıma (%s) - TOCTOU uyarısı: '%s' değiştirilme tarihi değişti (%v != %v), silme iptal edildi!",
					reason, task.SourcePath, fi.ModTime(), *task.ModTime))
				e.taintPath(task.SourceFs.Kind(), task.SourcePath)
				return fmt.Errorf("dosya değiştirilme tarihi aktarım sırasında değişti: %s", task.SourcePath)
			}
		}
	}

	delErr := task.SourceFs.Delete(ctx, task.readPath())
	if delErr != nil {
		e.log("WARNING", i18n.Tf("log_operations_035", "NCommander: Taşıma (%s) - Kaynak dosya silinemedi ('%s'): %v", reason, task.SourceName, delErr))
		e.taintPath(task.SourceFs.Kind(), task.SourcePath)
		return &sourceDeleteError{err: delErr}
	}
	e.log("INFO", i18n.Tf("log_operations_036", "NCommander: Taşıma (%s) - Kaynak dosya silindi: '%s'", reason, task.SourceName))
	return nil
}

// sameDriveRoot reports whether two Drive sources resolve paths from the same
// root: a share link and My Drive of one account are one file system whose
// equal paths name different files.
func sameDriveRoot(a, b FileSource) bool {
	ga, okA := a.(*GDriveFileSource)
	gb, okB := b.(*GDriveFileSource)
	if okA && okB {
		return ga.rootFolderID == gb.rootFolderID && ga.singleFileID == gb.singleFileID
	}
	return true
}

// sameFileTarget reports whether tgtPath names the very file at srcPath: the
// same file system and equal paths (Dropbox paths ignore letter case, Drive
// paths count only under the same root), or on Local the same inode (symlinked folders, bind mounts, hard links). A Stat
// error proves nothing by inode; the path comparison still applies.
func sameFileTarget(srcFs FileSource, srcPath string, tgtFs FileSource, tgtPath string) bool {
	if !isSameFileSystem(srcFs, tgtFs) {
		return false
	}
	switch kind := srcFs.Kind(); kind {
	case SourceDropbox:
		return strings.EqualFold(normalizeVirtualPath(srcPath), normalizeVirtualPath(tgtPath))
	case SourceLocal:
		if samePath(kind, srcPath, tgtPath) {
			return true
		}
		src, srcErr := os.Stat(srcPath)
		tgt, tgtErr := os.Stat(tgtPath)
		return srcErr == nil && tgtErr == nil && os.SameFile(src, tgt)
	case SourceGDrive:
		// Other roots: left to sameDriveFile, which compares IDs.
		return sameDriveRoot(srcFs, tgtFs) && samePath(kind, srcPath, tgtPath)
	default:
		return samePath(kind, srcPath, tgtPath)
	}
}

// sameDriveFile reports whether the existing target entry is the source file
// itself: Drive IDs are global, so this also holds across accounts and for
// different paths ("id:" sources, shared folders). An error means the two
// could not be told apart: nothing may be overwritten or deleted then.
func sameDriveFile(ctx context.Context, srcFs FileSource, srcPath string, tgtFs FileSource, tgtPath string, tgt *FileEntry) (bool, error) {
	if srcFs.Kind() != SourceGDrive || tgtFs.Kind() != SourceGDrive || tgt == nil {
		return false, nil
	}
	src, err := srcFs.Stat(ctx, srcPath)
	if err != nil {
		return false, fmt.Errorf("kaynak ve hedefin aynı dosya olup olmadığı doğrulanamadı (%s): %w", srcPath, err)
	}
	if src != nil && src.DriveID != "" && tgt.DriveID != "" {
		return src.DriveID == tgt.DriveID, nil
	}
	// Without both IDs only two different plain paths of one root prove it.
	if !strings.HasPrefix(srcPath, "id:") && !strings.HasPrefix(tgtPath, "id:") &&
		sameDriveRoot(srcFs, tgtFs) && !samePath(SourceGDrive, srcPath, tgtPath) {
		return false, nil
	}
	return false, fmt.Errorf("kaynak ve hedefin aynı dosya olup olmadığı doğrulanamadı (Drive kimliği yok): %s", srcPath)
}

// skipSelfMove leaves a file that would be moved onto itself alone: nothing
// is written or deleted, its folders are kept and it is reported as skipped.
func (e *TransferEngine) skipSelfMove(task TransferTask) error {
	e.processedBytes.Add(task.Size)
	e.taintPath(task.SourceFs.Kind(), task.SourcePath)
	e.log("WARNING", i18n.Tf("log_operations_071", "NCommander: '%s' zaten hedef klasörde (kaynak ve hedef aynı dosya); taşıma atlandı, dosyaya dokunulmadı.", task.SourcePath))
	return &diffSkipError{reason: VerifyReasonSameFile, targetHolds: true}
}

// executeTask handles single file transfer, conflict resolution, progress piping, and move deletion
func (e *TransferEngine) executeTask(ctx context.Context, workerID int, task TransferTask, conflict ConflictAction) error {
	return e.executeTaskWithDirs(ctx, workerID, task, conflict, nil)
}

// ensureTargetDir guarantees dir exists on the task's target: through the
// job's index when the task runs inside a job (once per folder per job),
// directly otherwise (single tasks, merge).
func ensureTargetDir(ctx context.Context, dirs *jobTargetDirs, fs FileSource, dir string) error {
	if dirs != nil && dirs.kind == fs.Kind() {
		return dirs.ensure(ctx, fs, dir)
	}
	return fs.CreateDirectory(ctx, dir)
}

// executeTaskWithDirs is executeTask with the job's target directory index
// (nil: no index, CreateDirectory is called for the task).
func (e *TransferEngine) executeTaskWithDirs(ctx context.Context, workerID int, task TransferTask, conflict ConflictAction, dirs *jobTargetDirs) error {
	finalTargetDir := task.TargetDir
	finalTargetName := targetChildName(task.TargetFs.Kind(), task.SourceName)
	if task.TargetName != "" && !task.IsDir {
		if validTargetName(task.TargetName) {
			// Diff list overwrite: the existing target's own (raw) name, which
			// may differ from the source's in Unicode normalization (NFD/NFC).
			finalTargetName = targetChildName(task.TargetFs.Kind(), task.TargetName)
		} else if _, seen := e.badTargetNames.LoadOrStore(task.TargetName, true); !seen {
			// A tampered or corrupt stored detail: never join a path-like
			// name into the target folder; the source name is used.
			e.log("WARNING", i18n.Tf("log_diff_025", "NCommander: Geçersiz hedef adı yok sayıldı (%q, kaynak '%s'); kaynak adı kullanılıyor.", task.TargetName, task.SourcePath))
		}
	}

	if task.skipReason != "" {
		return &diffSkipError{reason: task.skipReason}
	}
	if task.refusal != "" {
		return errors.New(task.refusal)
	}
	if task.listed != nil {
		ctx = withListedSource(ctx, task.listed)
	}
	// A move may delete its source on these comparisons alone.
	proofCtx := ctx
	if task.Op == OpMove {
		proofCtx = freshSource(ctx)
	}

	// 1. Directory task: create lazily on target and return
	if task.IsDir {
		if err := ensureTargetDir(ctx, dirs, task.TargetFs, task.TargetDir); err != nil {
			return fmt.Errorf("hedef klasör oluşturulamadı (%s): %w", task.TargetDir, err)
		}
		// WP7: an empty source folder is mirrored on purpose; never an orphan.
		if dirs != nil && dirs.kind == task.TargetFs.Kind() {
			dirs.protect(task.TargetDir)
		}
		e.log("INFO", i18n.Tf("log_operations_037", "NCommander: Klasör oluşturuldu -> '%s'", task.TargetDir))
		return nil
	}

	// 2. File task (!task.IsDir):
	// A move onto itself would end with the only copy deleted (or renamed):
	// checked before anything is read, created or resolved as a conflict.
	if task.Op == OpMove && sameFileTarget(task.SourceFs, task.SourcePath, task.TargetFs, joinPath(task.TargetFs.Kind(), finalTargetDir, finalTargetName)) {
		return e.skipSelfMove(task)
	}

	// No other task may look at or write this target, or (on a move) take
	// this source, until the file is verified and the source deleted.
	naturalName := finalTargetName
	naturalKey := targetKey(task.TargetFs, finalTargetDir, naturalName)
	keys := []string{naturalKey}
	if task.Op == OpMove {
		keys = append(keys, sourceKey(task.SourceFs, task.SourcePath))
	}
	releaseTargets, err := e.reserveTargets(ctx, keys...)
	if err != nil {
		return err
	}
	defer releaseTargets()
	claims := claimsFrom(ctx)
	srcID := ""
	if claims != nil {
		srcID = sourceFileID(ctx, task)
	}

	// §12.3: a diff list move or copy verifies its source before anything
	// is copied (a source changed since the compare — even emptied by
	// mistake — never replaces the other side; a same-account Drive move
	// deletes the source as part of the move); a move verifies it again
	// right before the source is deleted.
	if (task.Op == OpMove || task.Op == OpCopy) && task.Snapshot != nil {
		ok, why, verr := verifySnapshot(ctx, task.SourceFs, task.readPath(), task.Snapshot, snapshotTolerance(task.SourceFs.Kind()))
		if verr != nil {
			return fmt.Errorf("kaynak yeniden doğrulanamadı (%s): %w", task.SourcePath, verr)
		}
		if !ok {
			e.processedBytes.Add(task.Size)
			return &diffSkipError{reason: why}
		}
	}

	// Ensure the target directory FIRST before Stat so the authoritative folder
	// index is initialized (once per folder per job, WP5).
	if err := ensureTargetDir(ctx, dirs, task.TargetFs, finalTargetDir); err != nil {
		return fmt.Errorf("hedef klasör oluşturulamadı (%s): %w", finalTargetDir, err)
	}

	targetPath := joinPath(task.TargetFs.Kind(), finalTargetDir, finalTargetName)
	if task.TargetName == "" && finalTargetName != task.SourceName {
		e.log("INFO", i18n.Tf("log_operations_038", "NCommander: '%s' adı Windows'ta geçersiz karakter içeriyor, hedefe '%s' olarak yazılıyor.", task.SourceName, finalTargetName))
	}

	targetEntry, statErr := task.TargetFs.Stat(ctx, targetPath)
	if statErr != nil {
		if !errors.Is(statErr, os.ErrNotExist) {
			return fmt.Errorf("hedef durum kontrolü başarısız (%s): %w", targetPath, statErr)
		}
		targetEntry = nil
	}
	if task.Op == OpMove {
		same, err := sameDriveFile(ctx, task.SourceFs, task.readPath(), task.TargetFs, targetPath, targetEntry)
		if err != nil {
			return err
		}
		if same {
			return e.skipSelfMove(task)
		}
	}

	// §12.3: the diff list saw a file at the target. It must still be the
	// same file before the job's conflict policy may replace it; gone or
	// changed → skipped. (No TargetSnapshot: the conflict policy alone
	// decides, never a silent overwrite.)
	if task.TargetSnapshot != nil {
		why := ""
		if targetEntry == nil {
			why = VerifyReasonNotFound
		} else if !fileMatchesSnapshot(task.TargetFs.Kind(), targetEntry, task.TargetSnapshot, snapshotTolerance(task.TargetFs.Kind())) {
			why = VerifyReasonChanged
		}
		if why != "" {
			e.processedBytes.Add(task.Size)
			return &diffSkipError{reason: why, targetPath: targetPath}
		}
	}

	// keepAsCopy records, before a move deletes its source, that the existing
	// target is now that file's copy.
	keepAsCopy := func() error {
		if task.Op != OpMove {
			return nil
		}
		if err := e.claimTarget(claims, task, finalTargetDir, finalTargetName, srcID); err != nil {
			e.taintPath(task.SourceFs.Kind(), task.SourcePath)
			return err
		}
		claims.add(task.TargetFs, finalTargetDir, finalTargetName, writtenClaim{src: task.SourcePath, srcID: srcID})
		return nil
	}

	// A target an earlier remote job may still be writing is left to it,
	// whatever the policy and whether or not the file is there yet.
	if !(conflict == ConflictSkip && targetEntry != nil) && claims.unsettled(task.TargetFs, finalTargetDir, naturalName) {
		uniqueName, rel := e.generateUniqueName(ctx, task.TargetFs, finalTargetDir, targetChildName(task.TargetFs.Kind(), task.SourceName))
		if rel != nil {
			defer rel()
		}
		finalTargetName = uniqueName
		targetPath = joinPath(task.TargetFs.Kind(), finalTargetDir, finalTargetName)
		ctx = WithReservedTarget(ctx, task.TargetFs.Kind(), targetPath)
		e.log("WARNING", i18n.Tf("log_operations_078", "NCommander: '%s' için hedefe önceki bir rclone işi hâlâ yazıyor olabilir; yeni adla aktarılıyor -> '%s'", task.SourceName, finalTargetName))
		targetEntry = nil
	}

	// left reports a twin the policy leaves alone: its content is not at the
	// target, so it is not done. Other files count as before.
	left := func() error {
		if !task.twin {
			return nil
		}
		return &diffSkipError{reason: VerifyReasonSamePath, targetHolds: true}
	}

	// Transferred by an earlier attempt and unchanged there: skipped as
	// identical (a move still deletes its proven source).
	if conflict != ConflictSkip || task.twin {
		for _, name := range claims.ownCopies(task, finalTargetDir, srcID) {
			copyPath := joinPath(task.TargetFs.Kind(), finalTargetDir, name)
			entry, err := task.TargetFs.Stat(ctx, copyPath)
			if err != nil || entry == nil || !e.provenIdentical(ctx, task, copyPath, entry) {
				continue
			}
			finalTargetName = name
			markAlreadyDone(ctx)
			e.log("INFO", i18n.Tf("log_operations_080", "NCommander: '%s' bu işin başka bir denemesinde daha önce aktarılmıştı ve hedefte aynı; aktarım atlandı.", task.SourceName))
			e.processedBytes.Add(task.Size)
			if err := keepAsCopy(); err != nil {
				return err
			}
			return e.deleteSourceIfMove(ctx, task, "Aynı içerik doğrulandı")
		}
	}

	// A file this job wrote from another source is never overwritten, whatever
	// the policy: identical content is skipped, anything else gets a new name.
	// (Twins also under Skip: the sibling's file is not one the user had.)
	if targetEntry != nil && (conflict != ConflictSkip || task.twin) && conflict != ConflictKeepBoth && conflict != ConflictRename &&
		claims.writtenByOther(task, naturalKey, targetPath, srcID) {
		if e.provenIdentical(ctx, task, targetPath, targetEntry) {
			e.log("INFO", i18n.Tf("log_operations_049", "NCommander: '%s' hedefte doğrulandı (MD5 hash eşleşti), aktarım atlandı.", task.SourceName))
			e.processedBytes.Add(task.Size)
			if err := keepAsCopy(); err != nil {
				return err
			}
			return e.deleteSourceIfMove(ctx, task, "Aynı içerik doğrulandı")
		}
		uniqueName, rel := e.generateUniqueName(ctx, task.TargetFs, finalTargetDir, targetChildName(task.TargetFs.Kind(), task.SourceName))
		if rel != nil {
			defer rel()
		}
		finalTargetName = uniqueName
		targetPath = joinPath(task.TargetFs.Kind(), finalTargetDir, finalTargetName)
		ctx = WithReservedTarget(ctx, task.TargetFs.Kind(), targetPath)
		e.log("WARNING", i18n.Tf("log_operations_072", "NCommander: '%s' için hedef bu işte başka bir kaynaktan yazıldı; üzerine yazılmıyor, yeni adla aktarılıyor -> '%s'", task.SourceName, finalTargetName))
		targetEntry = nil
	}

	if targetEntry != nil {
		switch conflict {
		case ConflictSkip:
			e.log("INFO", i18n.Tf("log_operations_039", "NCommander: '%s' hedefte mevcut, kullanıcı kuralı (Atla) gereği atlandı.", task.SourceName))
			e.processedBytes.Add(task.Size)
			if task.Op == OpMove {
				e.taintPath(task.SourceFs.Kind(), task.SourcePath)
			} else if task.twin && e.provenIdentical(ctx, task, targetPath, targetEntry) {
				return nil
			}
			return left()

		case ConflictSmartSkip, "":
			// Smart Skip: If size matches
			if targetEntry.Size == task.Size {
				// 1. Fast Path: If timestamps match within 2 seconds
				if !task.twin && task.ModTime != nil && targetEntry.ModifiedUtc != nil {
					diffSec := task.ModTime.Sub(*targetEntry.ModifiedUtc).Seconds()
					if diffSec <= 2 && diffSec >= -2 {
						if task.Op != OpMove {
							// Copy: cheap size+date fast path (unchanged)
							e.log("INFO", i18n.Tf("log_operations_040", "NCommander: '%s' hedefte güncel (Boyut & Tarih aynı), aktarım atlandı.", task.SourceName))
							e.processedBytes.Add(task.Size)
							return nil
						}

						// Move: size+date equality is NOT proof of equal content.
						// The source may only be deleted after content equality is proven.
						e.processedBytes.Add(task.Size)
						equal, known, hashErr := e.sameContent(ctx, task.SourceFs, task.readPath(), task.TargetFs, targetPath, nil)
						if hashErr != nil && ctx.Err() != nil {
							return ctx.Err()
						}
						if equal {
							e.log("INFO", i18n.Tf("log_operations_067", "NCommander: '%s' hedefte mevcut, Dropbox content_hash doğrulandı, aktarım atlandı.", task.SourceName))
							if err := keepAsCopy(); err != nil {
								return err
							}
							return e.deleteSourceIfMove(ctx, task, "Akıllı Atla: Dropbox content_hash")
						}
						if known || hashErr != nil {
							if known {
								e.log("WARNING", i18n.Tf("log_operations_069", "NCommander: '%s' hedefte aynı boyut ve tarihle mevcut ancak Dropbox content_hash farklı! Taşıma atlandı, kaynak silinmedi.", task.SourceName))
							} else {
								e.log("WARNING", i18n.Tf("log_operations_070", "NCommander: '%s' hedefte aynı boyutta mevcut ancak Dropbox content_hash alınamadı (%v). Aktarım atlandı, kaynak silinmedi.", task.SourceName, hashErr))
							}
							e.taintPath(task.SourceFs.Kind(), task.SourcePath)
							return nil
						}
						srcMD5, srcErr := e.computeContentMD5(proofCtx, task.SourceFs, task.readPath())
						tgtMD5, tgtErr := e.computeContentMD5(ctx, task.TargetFs, targetPath)
						if srcErr == nil && tgtErr == nil && srcMD5 != "" && tgtMD5 != "" {
							if strings.EqualFold(srcMD5, tgtMD5) {
								e.log("INFO", i18n.Tf("log_operations_041", "NCommander: '%s' hedefte güncel (Boyut & Tarih aynı, MD5 doğrulandı: %s), aktarım atlandı.", task.SourceName, srcMD5))
								if err := keepAsCopy(); err != nil {
									return err
								}
								return e.deleteSourceIfMove(ctx, task, "Akıllı Atla: Boyut & Tarih Aynı + MD5 Doğrulandı")
							}
							e.log("WARNING", i18n.Tf("log_operations_042", "NCommander: '%s' hedefte aynı boyut ve tarihle mevcut ancak MD5 farklı (kaynak %s, hedef %s)! Taşıma atlandı, kaynak silinmedi.", task.SourceName, srcMD5, tgtMD5))
						} else {
							e.log("WARNING", i18n.Tf("log_operations_043", "NCommander: '%s' hedefte aynı boyut ve tarihle mevcut ancak MD5 hesaplanamadı (kaynak: %v, hedef: %v). Taşıma atlandı, kaynak silinmedi.", task.SourceName, srcErr, tgtErr))
						}
						e.taintPath(task.SourceFs.Kind(), task.SourcePath)
						return nil
					}
				}

				// 2. Timestamps differ (or missing), but size matches: compare
				// content (Dropbox content_hash, otherwise MD5)
				proof := targetEntry
				if task.Op == OpMove {
					proof = nil // a move is proven by a fresh Stat only
				}
				equal, known, hashErr := e.sameContent(ctx, task.SourceFs, task.readPath(), task.TargetFs, targetPath, proof)
				if hashErr != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					e.log("WARNING", i18n.Tf("log_operations_070", "NCommander: '%s' hedefte aynı boyutta mevcut ancak Dropbox content_hash alınamadı (%v). Aktarım atlandı, kaynak silinmedi.", task.SourceName, hashErr))
					e.processedBytes.Add(task.Size)
					if task.Op == OpMove {
						e.taintPath(task.SourceFs.Kind(), task.SourcePath)
					}
					return left()
				}
				var srcMD5, tgtMD5 string
				md5Known := false
				if !known {
					var srcErr, tgtErr error
					srcMD5, srcErr = e.getFileMD5(proofCtx, task.SourceFs, task.readPath(), nil)
					tgtMD5, tgtErr = e.getFileMD5(ctx, task.TargetFs, targetPath, targetEntry)
					md5Known = srcErr == nil && tgtErr == nil && srcMD5 != "" && tgtMD5 != ""
					equal = md5Known && strings.EqualFold(srcMD5, tgtMD5)
				}

				switch {
				case equal:
					reason := "Akıllı Atla: MD5 Hash Doğrulandı"
					if known {
						reason = "Akıllı Atla: Dropbox content_hash"
						e.log("INFO", i18n.Tf("log_operations_067", "NCommander: '%s' hedefte mevcut, Dropbox content_hash doğrulandı, aktarım atlandı.", task.SourceName))
					} else {
						e.log("INFO", i18n.Tf("log_operations_044", "NCommander: '%s' hedefte mevcut, MD5 hash doğrulandı (%s), aktarım atlandı.", task.SourceName, srcMD5))
					}
					e.processedBytes.Add(task.Size)
					if err := keepAsCopy(); err != nil {
						return err
					}
					return e.deleteSourceIfMove(ctx, task, reason)

				case known || md5Known:
					// Same name & size, but different contents! Number/rename to protect target
					uniqueName, rel := e.generateUniqueName(ctx, task.TargetFs, finalTargetDir, targetChildName(task.TargetFs.Kind(), task.SourceName))
					if rel != nil {
						defer rel()
					}
					finalTargetName = uniqueName
					targetPath = joinPath(task.TargetFs.Kind(), finalTargetDir, finalTargetName)
					ctx = WithReservedTarget(ctx, task.TargetFs.Kind(), targetPath)
					if known {
						e.log("WARNING", i18n.Tf("log_operations_068", "NCommander: '%s' hedefte mevcut ancak Dropbox content_hash farklı! Güvenlik için numaralandırılıyor -> '%s'", task.SourceName, finalTargetName))
					} else {
						e.log("WARNING", i18n.Tf("log_operations_045", "NCommander: '%s' hedefte mevcut ancak MD5 hash farklı! Güvenlik için numaralandırılıyor -> '%s'", task.SourceName, finalTargetName))
					}

				default:
					// Fallback when both MD5 and ModTime cannot verify equality:
					// Content equality not proven: DO NOT delete source in OpMove!
					e.log("INFO", i18n.Tf("log_operations_046", "NCommander: '%s' hedefte mevcut ve boyutu aynı (%s), ancak içerik eşitliği doğrulanamadığından aktarım atlandı.", task.SourceName, FormatSizeDisplay(task.Size, false)))
					e.processedBytes.Add(task.Size)
					if task.Op == OpMove {
						e.taintPath(task.SourceFs.Kind(), task.SourcePath)
					}
					return left()
				}
			} else {
				// Different size: Auto-number to prevent collision and preserve both files on Windows/target
				uniqueName, rel := e.generateUniqueName(ctx, task.TargetFs, finalTargetDir, targetChildName(task.TargetFs.Kind(), task.SourceName))
				if rel != nil {
					defer rel()
				}
				finalTargetName = uniqueName
				targetPath = joinPath(task.TargetFs.Kind(), finalTargetDir, finalTargetName)
				ctx = WithReservedTarget(ctx, task.TargetFs.Kind(), targetPath)
				e.log("WARNING", i18n.Tf("log_operations_047", "NCommander: '%s' hedefte farklı boyutta mevcut (%s vs %s). Windows ortamında çakışmaması için numaralandırılıyor -> '%s'",
					task.SourceName, FormatSizeDisplay(task.Size, false), FormatSizeDisplay(targetEntry.Size, false), finalTargetName))
			}

		case ConflictNewerOnly:
			// Newer Only: Overwrite only if source is newer than target
			if task.ModTime != nil && targetEntry.ModifiedUtc != nil {
				if !task.ModTime.After(targetEntry.ModifiedUtc.Add(2 * time.Second)) {
					e.log("INFO", i18n.Tf("log_operations_048", "NCommander: '%s' hedef dosya güncel veya daha yeni, aktarım atlandı.", task.SourceName))
					e.processedBytes.Add(task.Size)
					if task.Op == OpMove {
						e.taintPath(task.SourceFs.Kind(), task.SourcePath)
					}
					return left()
				}
			}

		case ConflictMD5Verify:
			// MD5 Verify: compare exact content (Dropbox content_hash, otherwise MD5)
			if targetEntry.Size == task.Size {
				proof := targetEntry
				if task.Op == OpMove {
					proof = nil // a move is proven by a fresh Stat only
				}
				equal, known, hashErr := e.sameContent(ctx, task.SourceFs, task.readPath(), task.TargetFs, targetPath, proof)
				if hashErr != nil && ctx.Err() != nil {
					return ctx.Err()
				}
				if !known && hashErr == nil {
					srcMD5, srcErr := e.getFileMD5(proofCtx, task.SourceFs, task.readPath(), nil)
					tgtMD5, tgtErr := e.getFileMD5(ctx, task.TargetFs, targetPath, targetEntry)
					equal = srcErr == nil && tgtErr == nil && srcMD5 != "" && tgtMD5 != "" && strings.EqualFold(srcMD5, tgtMD5)
				}
				if equal {
					reason := "MD5 Doğrulandı"
					if known {
						reason = "Dropbox content_hash"
						e.log("INFO", i18n.Tf("log_operations_067", "NCommander: '%s' hedefte mevcut, Dropbox content_hash doğrulandı, aktarım atlandı.", task.SourceName))
					} else {
						e.log("INFO", i18n.Tf("log_operations_049", "NCommander: '%s' hedefte doğrulandı (MD5 hash eşleşti), aktarım atlandı.", task.SourceName))
					}
					e.processedBytes.Add(task.Size)
					if err := keepAsCopy(); err != nil {
						return err
					}
					if err := e.deleteSourceIfMove(ctx, task, reason); err != nil {
						return err
					}
					return nil
				}
			}

		case ConflictKeepBoth, ConflictRename:
			uniqueName, rel := e.generateUniqueName(ctx, task.TargetFs, finalTargetDir, targetChildName(task.TargetFs.Kind(), task.SourceName))
			if rel != nil {
				defer rel()
			}
			finalTargetName = uniqueName
			targetPath = joinPath(task.TargetFs.Kind(), finalTargetDir, finalTargetName)
			ctx = WithReservedTarget(ctx, task.TargetFs.Kind(), targetPath)
			e.log("INFO", i18n.Tf("log_operations_050", "NCommander: '%s' hedefte mevcut. 'İki Dosyayı Sakla' uyarınca yeni isimle aktarılıyor -> '%s'", task.SourceName, finalTargetName))

		case ConflictAlwaysOverwrite, ConflictOverwrite:
			// Explicitly proceed with overwrite
		}
	}

	opLabel := "Kopyalama"
	if task.Op == OpMove {
		opLabel = "Taşıma"
	}
	sizeStr := FormatSizeDisplay(task.Size, false)
	e.log("INFO", i18n.Tf("log_operations_051", "[Worker #%d] 🚀 %s başladı: '%s' (%s)", workerID, opLabel, task.SourceName, sizeStr))
	startTime := time.Now()

	isOverwrite := targetEntry != nil && (conflict == ConflictOverwrite || conflict == ConflictAlwaysOverwrite)

	// Claimed before anything is written, so a crash keeps the claim too. A
	// write that then fails only makes a later source take a new name.
	if err := e.claimTarget(claims, task, finalTargetDir, finalTargetName, srcID); err != nil {
		return err
	}
	claims.add(task.TargetFs, finalTargetDir, finalTargetName, writtenClaim{src: task.SourcePath, srcID: srcID})

	// ⚡ HIGH PERFORMANCE: Google Drive ➔ Google Drive Server-Side Cloud Acceleration (0 KB Internet Usage)
	if !isOverwrite && task.SourceFs.Kind() == SourceGDrive && task.TargetFs.Kind() == SourceGDrive {
		srcGDrive, okSrc := task.SourceFs.(*GDriveFileSource)
		tgtGDrive, okTgt := task.TargetFs.(*GDriveFileSource)
		if okSrc && okTgt {
			var cloudErr error
			isSameAccount := (srcGDrive == tgtGDrive) || (srcGDrive.AccountID() == tgtGDrive.AccountID())
			if isSameAccount {
				if task.Op == OpMove {
					e.log("INFO", i18n.Tf("log_operations_052", "[Worker #%d] ⚡ [Drive Cloud Server-Side] Taşıma yapılıyor (0 KB İnternet): '%s' ➔ '%s'", workerID, task.SourceName, finalTargetDir))
					_, cloudErr = srcGDrive.ServerSideMoveTo(ctx, tgtGDrive, task.readPath(), finalTargetDir, finalTargetName)
				} else {
					e.log("INFO", i18n.Tf("log_operations_053", "[Worker #%d] ⚡ [Drive Cloud Server-Side] Kopyalama yapılıyor (0 KB İnternet): '%s' ➔ '%s'", workerID, task.SourceName, finalTargetDir))
					_, cloudErr = srcGDrive.ServerSideCopyTo(ctx, tgtGDrive, task.readPath(), finalTargetDir, finalTargetName)
				}
			} else {
				// 🚀 Cross-Account Transfer: Yöntem A (Bulut İçi Paylaşım Köprüsü - 0 KB İnternet)
				tgtEmail := tgtGDrive.Email()
				if tgtEmail == "" {
					tgtEmail = "Hedef Hesap"
				}
				if task.Op == OpMove {
					e.log("INFO", i18n.Tf("log_operations_054", "[Worker #%d] 🚀 [Hesaplar Arası Bulut MOVE (Yöntem A)] '%s' ➔ %s (%s)", workerID, task.SourceName, tgtEmail, finalTargetDir))
					_, cloudErr = srcGDrive.CrossAccountServerSideMove(ctx, tgtGDrive, task.readPath(), finalTargetDir, finalTargetName, true)
				} else {
					e.log("INFO", i18n.Tf("log_operations_055", "[Worker #%d] 🚀 [Hesaplar Arası Bulut COPY (Yöntem A)] '%s' ➔ %s (%s)", workerID, task.SourceName, tgtEmail, finalTargetDir))
					_, cloudErr = srcGDrive.CrossAccountServerSideCopy(ctx, tgtGDrive, task.readPath(), finalTargetDir, finalTargetName)
				}
			}

			if cloudErr == nil {
				markTaskWritten(ctx)
				e.processedBytes.Add(task.Size)
				e.emitProgressThrottled(true)
				duration := time.Since(startTime).Round(time.Millisecond)
				e.log("INFO", i18n.Tf("log_operations_056", "[Worker #%d] ✅ [Drive Bulut Aktarımı] %s tamamlandı: '%s' (%s - Süre: %v)",
					workerID, opLabel, finalTargetName, sizeStr, duration))
				return nil
			}

			if errors.Is(cloudErr, errMoveUnverified) {
				// Copy succeeded on the target, but equality was not proven: keep source.
				markTaskWritten(ctx)
				e.processedBytes.Add(task.Size)
				e.emitProgressThrottled(true)
				e.log("WARNING", i18n.Tf("log_operations_057", "[Worker #%d] ⚠️ '%s' hedefe kopyalandı ancak MD5 ile doğrulanamadığı için kaynak silinmedi: %v", workerID, task.SourceName, cloudErr))
				e.taintPath(task.SourceFs.Kind(), task.SourcePath)
				return nil
			}

			if errors.Is(cloudErr, ErrSourceCleanupFailed) {
				markTaskWritten(ctx) // the copy reached the target
				e.log("ERROR", i18n.Tf("log_operations_058", "[Worker #%d] ❌ Hedefe kopyalandı fakat kaynak silinemedi: %v. Mükerrer kopyayı engellemek için Yöntem B iptal edildi.", workerID, cloudErr))
				e.taintPath(task.SourceFs.Kind(), task.SourcePath)
				return cloudErr
			}

			e.log("WARNING", i18n.Tf("log_operations_059", "[Worker #%d] Bulut içi aktarım başarısız veya kısıtlı (%v). Yöntem B (RAM Streaming) akışına geçiliyor...", workerID, cloudErr))
		}
	}

	// ⚡ HIGH PERFORMANCE: FTP ➔ FTP FXP Server-to-Server Direct Transfer (0 KB Internet Usage)
	if task.SourceFs.Kind() == SourceFTP && task.TargetFs.Kind() == SourceFTP {
		srcFtp, okSrc := task.SourceFs.(*FTPFileSource)
		tgtFtp, okTgt := task.TargetFs.(*FTPFileSource)
		if okSrc && okTgt {
			copied, fxpErr := e.tryFXPTask(ctx, workerID, task, srcFtp.GetProfile(), tgtFtp.GetProfile(), finalTargetDir, targetPath)
			if fxpErr != nil {
				e.log("WARNING", fmt.Sprintf("[Worker #%d] 🛑 %s durduruldu: '%s'", workerID, opLabel, task.SourceName))
				return fxpErr
			}
			if copied {
				markTaskWritten(ctx)
				duration := time.Since(startTime).Round(time.Millisecond)
				e.log("INFO", i18n.Tf("log_operations_061", "[Worker #%d] ✅ [FXP Sunucular Arası Aktarım] %s tamamlandı: '%s' (%s - Süre: %v)",
					workerID, opLabel, finalTargetName, sizeStr, duration))

				// FXP is server-to-server: there is no local stream to hash, so both
				// sides are hashed separately (download) before the source may be deleted.
				return e.verifyMoveAndDeleteSource(ctx, task, targetPath, nil, "FXP Başarılı Aktarım")
			}
		}
	}

	// ⚡ HIGH PERFORMANCE: Remote ⇄ Cloud Relay Transfer (0 KB Local Internet Usage)
	if relay, relaySem := e.cloudRelaySnapshot(); relay != nil && relay.IsEnabled() && relay.SupportsPair(task.SourceFs, task.TargetFs) {
		jobID, forceLocal := e.activeRelayContext()
		if !forceLocal && !isGoogleNativeSource(ctx, task.SourceFs, task.readPath()) {
			if task.twin {
				// rclone would pick one of them by path; no silent local fallback.
				return errors.New(i18n.Tf("log_operations_083", "NCommander: '%s' yolunda aynı adlı birden fazla Drive dosyası var; bulut rölesi bunları ayırt edemediği için aktarılmadı. Birinin adını değiştirip yeniden deneyin.", task.SourcePath))
			}
			if relaySem != nil {
				select {
				case relaySem <- struct{}{}:
					defer func() { <-relaySem }()
				case <-ctx.Done():
					return ctx.Err()
				}
			}

			e.log("INFO", i18n.Tf("log_operations_relay_start", "[Worker #%d] ⚡ [Rclone Bulut Rölesi] %s başlatılıyor (0 KB Yerel Trafik): '%s' ➔ '%s'", workerID, opLabel, task.SourceName, finalTargetDir))
			var relayTransferred atomic.Int64
			relayProgress := func(transferred int64, total int64) {
				diff := transferred - relayTransferred.Swap(transferred)
				if diff > 0 {
					e.processedBytes.Add(diff)
				}
				e.emitProgressThrottled(false)
			}

			// Stored before the copy: a kill or a closing database must not
			// lose that rclone may be writing this target.
			settle, err := e.markUnsettled(claims, task, finalTargetDir, finalTargetName)
			if err != nil {
				return err
			}
			relayErr := relay.CopyFile(ctx, jobID, task, finalTargetDir, finalTargetName, relayProgress)
			if !errors.Is(relayErr, cloudrelay.ErrJobMayBeRunning) {
				settle()
			}
			if errors.Is(relayErr, errRelayUnsupportedNativeDoc) {
				// Google Docs/Sheets/Slides require local export; fall through to standard path.
			} else if errors.Is(relayErr, cloudrelay.ErrJobMayBeRunning) {
				// Nothing else may use this target, not even this source
				// again; no local fallback and the source stays.
				claims.add(task.TargetFs, finalTargetDir, finalTargetName, writtenClaim{})
				msg := i18n.Tf("log_relay_job_unconfirmed", "NCommander: '%s': rclone işinin bittiği doğrulanamadı; hedefe hâlâ yazıyor olabilir. Kaynak silinmedi ve yerel aktarıma geçilmedi. Hedef klasörü kontrol edin, sonra yeniden deneyin; yeniden deneme numaralı bir kopya yazar.", task.SourceName)
				e.log("ERROR", msg)
				return localizedError{msg: msg, cause: relayErr}
			} else if relayErr != nil {
				if (ctx != nil && ctx.Err() != nil) || e.stopRequested.Load() {
					e.log("WARNING", fmt.Sprintf("[Worker #%d] 🛑 %s durduruldu: '%s'", workerID, opLabel, task.SourceName))
				} else {
					// Decision 5: never silently fall back to local internet mid-transfer.
					e.log("ERROR", i18n.Tf("log_operations_relay_error", "[Worker #%d] ❌ [Rclone Bulut Rölesi] '%s' aktarım hatası (yerel internet kotasını korumak için yerel akışa düşülmedi): %v", workerID, task.SourceName, relayErr))
				}
				return relayErr
			} else {
				markTaskWritten(ctx)
				remainder := task.Size - relayTransferred.Load()
				if remainder > 0 {
					e.processedBytes.Add(remainder)
				}
				e.emitProgressThrottled(true)
				if tgtGD, ok := task.TargetFs.(*GDriveFileSource); ok && tgtGD != nil {
					tgtGD.InvalidateFolderIndex(finalTargetDir)
				}
				duration := time.Since(startTime).Round(time.Millisecond)
				e.log("INFO", i18n.Tf("log_operations_relay_done", "[Worker #%d] ✅ [Rclone Bulut Rölesi] %s tamamlandı: '%s' (%s - Süre: %v)", workerID, opLabel, finalTargetName, sizeStr, duration))
				return e.verifyRelayMoveAndDeleteSource(ctx, task, targetPath)
			}
		}
	}

	var taskTransferred atomic.Int64

	reportProgress := func(transferred int64, total int64) {
		diff := transferred - taskTransferred.Swap(transferred)
		if diff > 0 {
			e.processedBytes.Add(diff)
		}
		e.emitProgressThrottled(false)
	}

	// Moves hash the source stream inline so the target can be verified without
	// re-reading the source. Copies pass nil and are unaffected.
	var srcHash *contentHasher
	if task.Op == OpMove {
		srcHash = newContentHasher()
	}

	// Stream copy from source to target
	err = e.streamCopyFile(ctx, task.SourceFs, task.readPath(), task.TargetFs, targetPath, task.Size, task.ModTime, reportProgress, srcHash)
	if err != nil {
		if (ctx != nil && ctx.Err() != nil) || e.stopRequested.Load() {
			e.log("WARNING", fmt.Sprintf("[Worker #%d] 🛑 %s durduruldu: '%s'", workerID, opLabel, task.SourceName))
		}
		return err
	}

	markTaskWritten(ctx) // WP4: the bytes reached the target

	// Ensure accurate remainder
	remainder := task.Size - taskTransferred.Load()
	if remainder > 0 {
		e.processedBytes.Add(remainder)
	}

	duration := time.Since(startTime).Round(time.Millisecond)
	e.log("INFO", i18n.Tf("log_operations_063", "[Worker #%d] ✅ %s tamamlandı: '%s' (Süre: %v)", workerID, opLabel, finalTargetName, duration))

	return e.verifyMoveAndDeleteSource(ctx, task, targetPath, srcHash, "Başarılı Aktarım")
}

// limitFTPConns allows each FTP account among sources 2 connections until
// restore is called. No caller holds one while it asks for another, so 1 each
// is enough when two sources share an account.
func limitFTPConns(sources ...FileSource) (restore func()) {
	accounts := map[*FTPFileSource]string{}
	shared := map[string]int{}
	for _, fs := range sources {
		if s, ok := fs.(*FTPFileSource); ok && accounts[s] == "" {
			accounts[s] = fsIdentity(s)
			shared[accounts[s]]++
		}
	}
	var restores []func()
	for s, account := range accounts {
		restores = append(restores, s.limitConns(max(1, 2/shared[account])))
	}
	return func() {
		for _, r := range restores {
			r()
		}
	}
}

// tryFXPTask copies task server to server where that is possible. copied=false
// with a nil error means the caller has to transfer the file itself; an error
// is returned only when the user stopped the job.
func (e *TransferEngine) tryFXPTask(ctx context.Context, workerID int, task TransferTask,
	src, tgt config.RemoteServerProfile, targetDir, targetPath string) (copied bool, err error) {
	if fxpUsesTLS(src) || fxpUsesTLS(tgt) {
		return false, nil
	}
	if e.fxpOff.Load() {
		if e.fxpOffLogged.CompareAndSwap(false, true) {
			e.log("INFO", i18n.T("log_operations_092", "NCommander: Tek iş parçacığında FXP (sunucudan sunucuya doğrudan aktarım) kapalıdır; kullanmak için 2 veya daha fazla iş parçacığı seçin."))
		}
		return false, nil
	}
	pairKey := fxpPairKey(ctx, src, tgt)
	if skip, first := fxpPairSkipped(pairKey); skip {
		if first {
			e.log("INFO", i18n.Tf("log_operations_090", "NCommander: FXP bu sunucu çiftinde olmadı (%s); program kapanana kadar denenmeyecek, dosyalar bu bilgisayar üzerinden aktarılıyor.", fxpPairName(src, tgt)))
		}
		return false, nil
	}
	e.log("INFO", i18n.Tf("log_operations_060", "[Worker #%d] ⚡ [FXP Doğrudan Sunucu Transferi Deneniyor] '%s' ➔ '%s' (0 KB İnternet)...", workerID, task.SourceName, targetDir))

	var counted int64
	unreadable := false
	setUnreadable := func(v bool) {
		if v == unreadable {
			return
		}
		unreadable = v
		if v {
			e.fxpUnreadable.Add(1)
		} else {
			e.fxpUnreadable.Add(-1)
		}
		e.emitProgressThrottled(true)
	}
	defer setUnreadable(false)

	err = TryFXPTransfer(ctx, src, task.readPath(), tgt, targetPath, task.Size, fxpObserver{
		Progress: func(n int64) {
			if n = min(n, task.Size); n > counted {
				e.processedBytes.Add(n - counted)
				counted = n
				e.emitProgressThrottled(false)
			}
		},
		Unreadable: setUnreadable,
		Tick:       func() { e.emitProgressThrottled(false) },
		CleanupFailed: func(part string, derr error) {
			e.log("WARNING", i18n.Tf("log_operations_091", "NCommander: Yarım kalan geçici dosya hedefte silinemedi ('%s'): %v", part, derr))
		},
	})
	if err == nil {
		e.processedBytes.Add(task.Size - counted)
		e.emitProgressThrottled(true)
		return true, nil
	}
	e.processedBytes.Add(-counted)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if e.stopRequested.Load() {
		return false, context.Canceled
	}
	var pairErr *fxpPairError
	if errors.As(err, &pairErr) {
		fxpRememberFailure(pairKey)
	}
	e.log("INFO", i18n.Tf("log_operations_062", "[Worker #%d] ℹ️ Sunucu FXP kısıtlaması nedeniyle (%v) güvenli tamponlu aktarıma geçiliyor...", workerID, err))
	e.emitProgressThrottled(true)
	return false, nil
}

// streamCopyFile streams bytes using direct file I/O (when Local is involved) or temporary spool buffer (Remote to Remote)
func (e *TransferEngine) streamCopyFile(
	ctx context.Context,
	sourceFs FileSource,
	sourcePath string,
	targetFs FileSource,
	targetPath string,
	size int64,
	modTime *time.Time,
	onProgress func(transferred int64, total int64),
	srcHash *contentHasher, // optional: receives every byte read from the source (move verification)
) error {
	// 1. Direct optimization: Local -> Remote (e.g. Local -> GDrive, Local -> FTP, Local -> SFTP)
	if sourceFs.Kind() == SourceLocal {
		localFile, err := os.Open(sourcePath)
		if err != nil {
			return err
		}
		defer localFile.Close()
		var src io.Reader = localFile
		if srcHash != nil {
			src = io.TeeReader(localFile, srcHash)
		}
		var r io.Reader = src
		if e.RateLimiter != nil {
			r = gdrive.NewRateLimitedReader(ctx, src, e.RateLimiter)
		}
		return targetFs.Upload(ctx, r, targetPath, size, modTime, onProgress)
	}

	// 2. Direct optimization: Remote -> Local (e.g. GDrive -> Local, FTP -> Local, SFTP -> Local)
	if targetFs.Kind() == SourceLocal {
		cleanTarget := filepath.Clean(targetPath)
		if st, err := os.Stat(cleanTarget); err == nil && st.IsDir() {
			return fmt.Errorf("hedef yol bir klasördür, dosya yazılamaz: %s", cleanTarget)
		}

		dir := filepath.Dir(cleanTarget)
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}

		tmpFile, err := os.CreateTemp(dir, ".gdrivetools-tmp-*")
		if err != nil {
			return err
		}
		tmpPath := tmpFile.Name()

		success := false
		defer func() {
			if tmpFile != nil {
				_ = tmpFile.Close()
			}
			if !success {
				_ = os.Remove(tmpPath)
			}
		}()

		counter := &countingWriter{w: tmpFile}
		var sink io.Writer = counter
		if srcHash != nil {
			sink = io.MultiWriter(counter, srcHash)
		}
		var w io.Writer = sink
		if e.RateLimiter != nil {
			w = gdrive.NewRateLimitedWriter(ctx, sink, e.RateLimiter)
		}
		downloadErr := sourceFs.Download(ctx, sourcePath, w, onProgress)
		if downloadErr != nil {
			return downloadErr
		}
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if e.stopRequested.Load() {
			return fmt.Errorf("işlem durduruldu")
		}
		// A source that reports success but delivers fewer (or more) bytes than
		// declared must not replace the target. Google Docs are exported on
		// download, so their listed size is not comparable. The listed size can
		// also be stale (symlink listed with its own size, file grew since the
		// scan): a fresh Stat that matches the written bytes is accepted.
		if size > 0 && counter.n != size && !isGoogleNativeSource(ctx, sourceFs, sourcePath) &&
			!sizeConfirmedByRestat(ctx, sourceFs, sourcePath, counter.n) {
			return fmt.Errorf("eksik indirme: beklenen %d bayt, yazılan %d bayt (%s)", size, counter.n, sourcePath)
		}

		if syncErr := tmpFile.Sync(); syncErr != nil {
			return syncErr
		}
		closeErr := tmpFile.Close()
		tmpFile = nil
		if closeErr != nil {
			return closeErr
		}

		// os.Rename replaces an existing target on every platform (MoveFileEx with
		// MOVEFILE_REPLACE_EXISTING on Windows). Removing the target first would
		// lose it if the rename then failed.
		if err := os.Rename(tmpPath, cleanTarget); err != nil {
			return fmt.Errorf("geçici dosya adlandırılamadı (%s -> %s): %w", tmpPath, cleanTarget, err)
		}
		success = true

		if modTime != nil {
			_ = os.Chtimes(cleanTarget, *modTime, *modTime)
		}
		return nil
	}

	// 3. Remote -> Remote (e.g. FTP -> GDrive, SFTP -> GDrive, GDrive -> FTP, GDrive -> SFTP, FTP -> SFTP)
	return e.spoolCopyRemoteToRemote(ctx, sourceFs, sourcePath, targetFs, targetPath, size, modTime, onProgress, srcHash)
}

func (e *TransferEngine) spoolCopyRemoteToRemote(
	ctx context.Context,
	sourceFs FileSource,
	sourcePath string,
	targetFs FileSource,
	targetPath string,
	size int64,
	modTime *time.Time,
	onProgress func(transferred int64, total int64),
	srcHash *contentHasher, // optional: receives every byte downloaded from the source
) error {
	spoolFile, err := os.CreateTemp("", "nc_spool_*")
	if err != nil {
		return fmt.Errorf("geçici tampon dosya oluşturulamadı: %w", err)
	}
	spoolPath := spoolFile.Name()
	defer func() {
		_ = spoolFile.Close()
		_ = os.Remove(spoolPath)
	}()

	// Phase 1: Download from remote source to temporary local spool
	downloadProgress := func(transferred int64, total int64) {
		if onProgress != nil {
			if size > 0 {
				onProgress(transferred/2, size)
			} else {
				onProgress(transferred/2, -1)
			}
		}
	}

	var spoolSink io.Writer = spoolFile
	if srcHash != nil {
		spoolSink = io.MultiWriter(spoolFile, srcHash)
	}
	var spoolWriter io.Writer = spoolSink
	if e.RateLimiter != nil {
		spoolWriter = gdrive.NewRateLimitedWriter(ctx, spoolSink, e.RateLimiter)
	}

	err = sourceFs.Download(ctx, sourcePath, spoolWriter, downloadProgress)
	if err != nil {
		return fmt.Errorf("kaynaktan indirme hatası: %w", err)
	}

	if e.checkPauseAndStop(ctx) {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		// Stop was requested via stopRequested: ctx.Err() is nil here, and
		// returning it would report the task as successful without uploading.
		return fmt.Errorf("işlem durduruldu")
	}

	// Determine actual file size from spool
	spoolInfo, statErr := spoolFile.Stat()
	var actualSize int64 = size
	if statErr == nil && spoolInfo.Size() > 0 {
		actualSize = spoolInfo.Size()
	}

	// Rewind spool file for upload
	if _, err := spoolFile.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("tampon dosya başa sarılamadı: %w", err)
	}

	// Phase 2: Upload from spool to remote target
	var reader io.Reader = spoolFile
	if e.RateLimiter != nil {
		reader = gdrive.NewRateLimitedReader(ctx, spoolFile, e.RateLimiter)
	}

	uploadProgress := func(transferred int64, total int64) {
		if onProgress != nil {
			onProgress(actualSize/2+transferred/2, actualSize)
		}
	}

	err = targetFs.Upload(ctx, reader, targetPath, actualSize, modTime, uploadProgress)
	if err != nil {
		return fmt.Errorf("hedefe yükleme hatası: %w", err)
	}

	if onProgress != nil {
		onProgress(actualSize, actualSize)
	}

	return nil
}

func (e *TransferEngine) reserveInFlight(kind FileSourceKind, dir, name string) (bool, func()) {
	release, _ := e.locks.take([]string{reservationKey(string(kind), kind, dir, name)})
	return release != nil, release
}

// reserveCandidate claims a generated name without ever waiting: in the
// engine's registry and, above it, in the source's own index (Drive).
func (e *TransferEngine) reserveCandidate(fs FileSource, dir, name string) (bool, func()) {
	release, _ := e.locks.take([]string{targetKey(fs, dir, name)})
	if release == nil {
		return false, nil
	}
	reserver, ok := fs.(NameReserver)
	if !ok {
		return true, release
	}
	reserved, undo := reserver.ReserveName(dir, name)
	if !reserved {
		release()
		return false, nil
	}
	return true, func() {
		if undo != nil {
			undo()
		}
		release()
	}
}

func (e *TransferEngine) generateUniqueName(ctx context.Context, targetFs FileSource, targetDir string, baseName string) (string, func()) {
	ext := filepath.Ext(baseName)
	nameOnly := strings.TrimSuffix(baseName, ext)

	counter := 1
	errCount := 0
	for {
		if ctx != nil && ctx.Err() != nil {
			cand := fmt.Sprintf("%s_%d%s", nameOnly, fsutil.UniqueNano(), ext)
			return cand, func() {}
		}
		candidate := fmt.Sprintf("%s (%d)%s", nameOnly, counter, ext)
		candPath := joinPath(targetFs.Kind(), targetDir, candidate)

		if counter <= 9999 && claimsFrom(ctx).unsettled(targetFs, targetDir, candidate) {
			counter++
			continue
		}

		reserved, release := e.reserveCandidate(targetFs, targetDir, candidate)

		if !reserved {
			// Already reserved by another worker in-flight
			counter++
			if counter > 9999 {
				cand := fmt.Sprintf("%s_%d%s", nameOnly, fsutil.UniqueNano(), ext)
				return cand, func() {}
			}
			continue
		}

		// Candidate reserved in-flight; check if it exists on target storage
		exists, err := targetFs.Exists(ctx, candPath)
		if err == nil && !exists {
			return candidate, release
		}

		// If candidate already exists on storage or checking failed, release reservation
		if release != nil {
			release()
		}

		if err != nil {
			errCount++
			if errCount >= 3 {
				cand := fmt.Sprintf("%s_%d%s", nameOnly, fsutil.UniqueNano(), ext)
				return cand, func() {}
			}
		}
		counter++
		if counter > 9999 {
			cand := fmt.Sprintf("%s_%d%s", nameOnly, fsutil.UniqueNano(), ext)
			return cand, func() {}
		}
	}
}

// getFileMD5 resolves MD5 checksum for a file on Local, Google Drive, or cached FileEntry
func (e *TransferEngine) getFileMD5(ctx context.Context, fs FileSource, filePath string, cachedEntry *FileEntry) (string, error) {
	if cachedEntry != nil && cachedEntry.Md5Checksum != "" {
		return cachedEntry.Md5Checksum, nil
	}
	if fs.Kind() == SourceLocal {
		return gdrive.CalculateFileMD5(filePath)
	}
	if fs.Kind() == SourceGDrive {
		gdriveFs, ok := fs.(*GDriveFileSource)
		if ok {
			_, f, err := gdriveFs.resolveFileID(ctx, filePath)
			if err != nil {
				return "", err
			}
			return f.Md5Checksum, nil
		}
	}
	return "", fmt.Errorf("MD5 hash bu dosya kaynağı için desteklenmiyor")
}

// sameContent compares two files by Dropbox content_hash. It applies to
// Local↔Dropbox and Dropbox↔Dropbox only; any other pair returns known=false
// with a nil error, and the caller uses MD5. known=true: both hashes were
// obtained. An error (also a missing hash) proves nothing.
//
// tgt is the target's listing entry, whose hash may be reused; nil reads it
// again (required when the result permits deleting a source).
func (e *TransferEngine) sameContent(ctx context.Context, srcFs FileSource, srcPath string, tgtFs FileSource, tgtPath string, tgt *FileEntry) (equal, known bool, err error) {
	src, dst := srcFs.Kind(), tgtFs.Kind()
	if !(src == SourceDropbox && (dst == SourceDropbox || dst == SourceLocal)) &&
		!(src == SourceLocal && dst == SourceDropbox) {
		return false, false, nil
	}
	srcHash, err := dropboxContentHashOf(ctx, srcFs, srcPath, nil)
	if err != nil {
		return false, false, err
	}
	tgtHash, err := dropboxContentHashOf(ctx, tgtFs, tgtPath, tgt)
	if err != nil {
		return false, false, err
	}
	return strings.EqualFold(srcHash, tgtHash), true, nil
}

// dropboxContentHashOf returns the content_hash of a Dropbox file (from
// metadata) or of a local file (computed by streaming it).
func dropboxContentHashOf(ctx context.Context, fs FileSource, filePath string, cached *FileEntry) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if fs.Kind() == SourceLocal {
		f, err := os.Open(filePath)
		if err != nil {
			return "", err
		}
		defer f.Close()
		return dropbox.ContentHashHex(&contextReader{ctx: ctx, r: f})
	}
	if cached == nil || cached.ContentHash == "" {
		entry, err := fs.Stat(ctx, filePath)
		if err != nil {
			return "", err
		}
		cached = entry
	}
	if cached == nil || cached.ContentHash == "" {
		return "", fmt.Errorf("content_hash yok: %s", filePath)
	}
	return cached.ContentHash, nil
}

func (e *TransferEngine) emitProgressThrottled(force bool) {
	now := time.Now()
	e.mu.Lock()
	elapsed := now.Sub(e.lastEmitTime)
	if !force && elapsed < 100*time.Millisecond {
		e.mu.Unlock()
		return
	}

	curBytes := e.processedBytes.Load()
	totBytes := e.totalBytes.Load()
	procCount := e.processedCount.Load()
	totTasks := e.totalTasks.Load()

	if elapsed.Seconds() > 0.05 {
		deltaBytes := curBytes - e.lastBytes
		if deltaBytes < 0 {
			deltaBytes = 0
		}
		instSpeed := float64(deltaBytes) / elapsed.Seconds()
		if e.currentSpeedBps == 0 {
			e.currentSpeedBps = instSpeed
		} else {
			e.currentSpeedBps = e.currentSpeedBps*0.7 + instSpeed*0.3
		}
		e.currentSpeedStr = formatSpeed(e.currentSpeedBps)
		e.lastBytes = curBytes
		e.lastEmitTime = now
	}
	curSpeedStr := e.currentSpeedStr
	curSpeedBps := e.currentSpeedBps
	opType := e.opType
	srcKind := e.srcKind
	tgtKind := e.tgtKind
	queuedJobs := len(e.jobQueue)
	e.mu.Unlock()

	percent := float64(0)
	if totTasks > 1 && totBytes > 0 {
		const virtualFileWeight = float64(64 * 1024)
		weightedCur := float64(procCount)*virtualFileWeight + float64(curBytes)
		weightedTot := float64(totTasks)*virtualFileWeight + float64(totBytes)
		if weightedTot > 0 {
			percent = (weightedCur / weightedTot) * 100.0
		}
	} else if totTasks == 1 && totBytes > 0 {
		percent = (float64(curBytes) / float64(totBytes)) * 100.0
	} else if totBytes == 0 && totTasks > 0 {
		percent = (float64(procCount) / float64(totTasks)) * 100.0
	}

	if !e.scanningDone.Load() {
		if percent > 99.0 {
			percent = 99.0
		}
	} else if percent > 100.0 {
		percent = 100.0
	}

	// Active file sample
	var sampleFile string
	e.currentFiles.Range(func(k, v interface{}) bool {
		if s, ok := v.(string); ok && s != "" {
			sampleFile = s
			return false
		}
		return true
	})

	serverToServer := e.fxpUnreadable.Load() > 0
	runningFiles := 0
	if serverToServer {
		e.currentFiles.Range(func(_, _ interface{}) bool {
			runningFiles++
			return true
		})
	}

	concMode, concLimit, concMax := e.concurrencyProgress()
	e.emit("nc:progress", TransferProgress{
		ServerToServer:   serverToServer,
		RunningFiles:     runningFiles,
		BytesTransferred: curBytes,
		TotalBytes:       totBytes,
		Percent:          percent,
		CurrentFile:      sampleFile,
		CurrentIndex:     int(procCount),
		TotalFiles:       int(totTasks),
		SpeedStr:         curSpeedStr,
		SpeedBps:         curSpeedBps,
		ActiveWorkers:    int(e.activeWorkers.Load()),
		OpType:           opType,
		SrcKind:          srcKind,
		TgtKind:          tgtKind,
		QueuedJobs:       queuedJobs,
		ConcurrencyMode:  concMode,
		ConcurrencyLimit: concLimit,
		ConcurrencyMax:   concMax,
	})
}

// emitScanProgressThrottled emits scan progress and triggers progress update
func (e *TransferEngine) emitScanProgressThrottled(folder string, foundFiles, foundBytes int64) {
	e.emit("nc:scan_progress", TransferScanEvent{
		CurrentFolder: folder,
		FoundFiles:    foundFiles,
		FoundBytes:    foundBytes,
	})
	e.emitProgressThrottled(false)
}

func formatSpeed(bps float64) string {
	if bps <= 0 {
		return "0 KB/s"
	}
	kb := bps / 1024
	if kb < 1024 {
		return fmt.Sprintf("%.1f KB/s", kb)
	}
	mb := kb / 1024
	return fmt.Sprintf("%.2f MB/s", mb)
}

func joinPath(kind FileSourceKind, dir, file string) string {
	if kind == SourceLocal {
		return filepath.Join(dir, file)
	}
	return path.Join(dir, file)
}

// itemTargetDir is the target folder of one job item: base itself for an
// empty rel, otherwise base joined with rel's "/"-separated segments (with the
// target's path rules: Windows separators on a local Windows target, the
// same per-name sanitizing as a recursive copy). "", "." and ".." segments
// are dropped, so the result never leaves base.
func itemTargetDir(kind FileSourceKind, base, rel string) string {
	if rel == "" {
		return base
	}
	dir := base
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		dir = joinPath(kind, dir, targetChildName(kind, seg))
	}
	return dir
}

// validTargetName: a QueueItemDetail.TargetName is empty or a single name
// segment: no separator ("/" or "\\"), not "." or "..", no NUL, no
// surrounding whitespace.
func validTargetName(name string) bool {
	if name == "" {
		return true
	}
	if name == "." || name == ".." || strings.TrimSpace(name) != name {
		return false
	}
	return !strings.ContainsAny(name, "/\\\x00")
}

// validRelTarget reports whether rel is a clean relative target path: ""
// (the job's target folder) or "/"-separated names without empty, "." or
// ".." segments and without a leading or trailing "/".
func validRelTarget(rel string) bool {
	if rel == "" {
		return true
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// detailsForPaths wraps plain source paths as job item details (no
// RelTarget: every item lands directly in the job's target folder).
func detailsForPaths(paths []string) []QueueItemDetail {
	details := make([]QueueItemDetail, len(paths))
	for i, p := range paths {
		details[i] = QueueItemDetail{Path: p, Name: extractBaseName(p)}
	}
	return details
}

// jobItemDetails returns the items the job's scan walks: ItemsDetail when it
// matches Items one to one (every job built by startTransferDetails), plain
// paths otherwise.
func jobItemDetails(job TransferJob) []QueueItemDetail {
	if len(job.ItemsDetail) == len(job.Items) {
		return job.ItemsDetail
	}
	return detailsForPaths(job.Items)
}

// isFolderIntoItself reports whether the target folder is the source folder or
// lies inside it: by path (Dropbox ignores letter case), and on Local also an
// existing target that is the source folder under another name (symlink).
func isFolderIntoItself(srcFs FileSource, srcDir string, tgtFs FileSource, tgtDir string) bool {
	if !isSameFileSystem(srcFs, tgtFs) {
		return false
	}
	kind := srcFs.Kind()
	parent, sub := srcDir, tgtDir
	if kind == SourceDropbox {
		parent, sub = strings.ToLower(parent), strings.ToLower(sub)
	}
	return isSubPath(kind, parent, sub) || (kind == SourceLocal && sameFileTarget(srcFs, srcDir, tgtFs, tgtDir))
}

func isSubPath(kind FileSourceKind, parent, sub string) bool {
	if kind == SourceLocal {
		pClean := filepath.Clean(parent)
		sClean := filepath.Clean(sub)
		if runtime.GOOS == "windows" {
			pClean = strings.ToLower(pClean)
			sClean = strings.ToLower(sClean)
		}
		if pClean == sClean {
			return true
		}
		sep := string(filepath.Separator)
		if !strings.HasSuffix(pClean, sep) {
			pClean += sep
		}
		return strings.HasPrefix(sClean, pClean)
	}
	pNorm := normalizeVirtualPath(parent)
	sNorm := normalizeVirtualPath(sub)
	if pNorm == sNorm {
		return true
	}
	return strings.HasPrefix(sNorm, strings.TrimSuffix(pNorm, "/")+"/")
}
