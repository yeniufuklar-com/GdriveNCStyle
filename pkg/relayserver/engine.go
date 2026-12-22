package relayserver

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/cloudrelay"
)

const (
	scanBatchSize          = 200
	progressEmitInterval   = 500 * time.Millisecond
	schedulerIdleSleep     = 50 * time.Millisecond
	maxRenameAttempts      = 1000
	quotaDailyResumeOffset = 24 * time.Hour
	sourceModTolerance     = 2 * time.Second
)

// Item notes. ListWrittenDstPaths matches the first two, so keep them stable.
const (
	noteSourceChanged      = "kaynak aktarım sırasında değişti; kaynak silinmedi"
	noteUnknownSizeKept    = "kaynak boyutu bilinmiyor; kaynak silinmedi"
	noteUnknownSizeSkipped = "kaynak boyutu bilinmiyor; aktarım atlandı"
	noteTransferUnproven   = "aktarım kanıtlanamadı: rclone dosyayı yazdığını bildirmedi (atlanmış olabilir); kaynak silinmedi"
)

// EventBroker fans out persisted RelayEvents to live SSE subscribers.
type EventBroker struct {
	mu   sync.Mutex
	next int64
	subs map[int64]chan RelayEvent
}

// NewEventBroker constructs an EventBroker.
func NewEventBroker() *EventBroker {
	return &EventBroker{subs: make(map[int64]chan RelayEvent)}
}

// Subscribe registers a buffered channel receiving subsequent events.
func (b *EventBroker) Subscribe(bufSize int) (<-chan RelayEvent, func()) {
	if bufSize <= 0 {
		bufSize = 64
	}
	ch := make(chan RelayEvent, bufSize)
	b.mu.Lock()
	b.next++
	id := b.next
	b.subs[id] = ch
	b.mu.Unlock()

	cancel := func() {
		b.mu.Lock()
		if existing, ok := b.subs[id]; ok {
			delete(b.subs, id)
			close(existing)
		}
		b.mu.Unlock()
	}
	return ch, cancel
}

// Publish broadcasts ev without blocking slow subscribers.
func (b *EventBroker) Publish(ev RelayEvent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, ch := range b.subs {
		select {
		case ch <- ev:
		default:
			// Drop live push for slow consumer; consumer reconciles via since_seq.
		}
	}
}

type activeItemHandle struct {
	jobID  string
	itemID int64
	cancel context.CancelFunc
}

// Engine coordinates server-side scanning, fair multi-client scheduling,
// conflict policies, F6 verified moves, Drive quota pauses, and credential TTL sweeps.
type Engine struct {
	store   *Store
	cipher  *EnvelopeCipher
	backend TransferBackend
	cfg     Config
	events  *EventBroker

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	wakeCh chan struct{}
	locks  *pathLocks

	schedMu       sync.Mutex
	lastClientID  string
	activePerHost map[string]int
	activeCount   int
	activeItems   map[int64]activeItemHandle
	activeScans   map[string]context.CancelFunc
}

// NewEngine creates an Engine wired to store, cipher, and backend.
func NewEngine(store *Store, cipher *EnvelopeCipher, backend TransferBackend, cfg Config) *Engine {
	cfg.Normalize()
	broker := NewEventBroker()
	store.SetEventListener(broker.Publish)
	return &Engine{
		store:         store,
		cipher:        cipher,
		backend:       backend,
		cfg:           cfg,
		events:        broker,
		wakeCh:        make(chan struct{}, 1),
		locks:         newPathLocks(),
		activePerHost: make(map[string]int),
		activeItems:   make(map[int64]activeItemHandle),
		activeScans:   make(map[string]context.CancelFunc),
	}
}

// Events returns the live EventBroker for SSE streaming.
func (e *Engine) Events() *EventBroker {
	return e.events
}

// ActiveTransfers returns the current number of running transfer workers.
func (e *Engine) ActiveTransfers() int {
	e.schedMu.Lock()
	defer e.schedMu.Unlock()
	return e.activeCount
}

// Wake nudges the scanner and scheduler loops immediately after new work arrives.
func (e *Engine) Wake() {
	select {
	case e.wakeCh <- struct{}{}:
	default:
	}
}

// Start recovers any interrupted work from prior crashes and launches background loops.
func (e *Engine) Start(parent context.Context) error {
	if parent == nil {
		parent = context.Background()
	}
	if err := e.store.RecoverAfterRestart(); err != nil {
		return fmt.Errorf("başlangıç kurtarma hatası: %w", err)
	}
	e.ctx, e.cancel = context.WithCancel(parent)

	e.wg.Add(3)
	go func() {
		defer e.wg.Done()
		e.scanLoop()
	}()
	go func() {
		defer e.wg.Done()
		e.scheduleLoop()
	}()
	go func() {
		defer e.wg.Done()
		e.maintenanceLoop()
	}()
	return nil
}

// Stop cancels all running workers and waits for background goroutines to exit.
func (e *Engine) Stop() {
	if e.cancel != nil {
		e.cancel()
	}
	e.schedMu.Lock()
	for _, h := range e.activeItems {
		h.cancel()
	}
	for _, cfn := range e.activeScans {
		cfn()
	}
	e.schedMu.Unlock()
	e.wg.Wait()
}

func (e *Engine) cancelActiveForJob(jobID string) {
	e.schedMu.Lock()
	if sfn, ok := e.activeScans[jobID]; ok {
		sfn()
	}
	for _, h := range e.activeItems {
		if h.jobID == jobID {
			h.cancel()
		}
	}
	e.schedMu.Unlock()
}

// CancelJob marks the job CANCELLED (shredding credentials) and stops active transfers.
func (e *Engine) CancelJob(jobID string) error {
	if err := e.store.MarkJobTerminal(jobID, JobStatusCancelled, ""); err != nil {
		return err
	}
	e.cancelActiveForJob(jobID)
	e.locks.forgetJob(jobID)
	e.Wake()
	return nil
}

// PauseJob pauses the job and interrupts in-flight items so they return to PENDING.
func (e *Engine) PauseJob(jobID string) error {
	if err := e.store.PauseJob(jobID); err != nil {
		return err
	}
	e.cancelActiveForJob(jobID)
	return nil
}

// ResumeJob resumes a paused or quota-paused job and wakes the scheduler.
func (e *Engine) ResumeJob(jobID string) error {
	if err := e.store.ResumeJob(jobID); err != nil {
		return err
	}
	e.Wake()
	return nil
}

// RetryFailedItems re-queues failed items and wakes the scheduler.
func (e *Engine) RetryFailedItems(jobID string) (int64, error) {
	n, err := e.store.RetryFailedItems(jobID)
	if err != nil {
		return 0, err
	}
	e.Wake()
	return n, nil
}

// DeleteJob cancels active work, shreds credentials, and removes the job.
func (e *Engine) DeleteJob(jobID string) error {
	e.cancelActiveForJob(jobID)
	e.locks.forgetJob(jobID)
	return e.store.DeleteJob(jobID)
}

func (e *Engine) sleepOrWake(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-e.ctx.Done():
		return false
	case <-e.wakeCh:
		return true
	case <-t.C:
		return true
	}
}

func (e *Engine) maintenanceLoop() {
	ticker := time.NewTicker(e.cfg.MaintenanceInterval)
	defer ticker.Stop()
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-ticker.C:
			now := time.Now().UTC()
			if _, err := e.store.SweepExpiredCredentials(now); err != nil {
				log.Printf("[relay-engine] TTL temizleme hatası: %v", err)
			}
			if e.cfg.QuotaAutoResumeDefault {
				if resumed, err := e.store.ResumeDueQuotaJobs(now); err == nil && resumed > 0 {
					e.Wake()
				}
			}
		}
	}
}

func (e *Engine) scanLoop() {
	for {
		if e.ctx.Err() != nil {
			return
		}
		job, err := e.store.NextScanningJob()
		if err != nil {
			log.Printf("[relay-engine] tarama kuyruğu sorgu hatası: %v", err)
			if !e.sleepOrWake(250 * time.Millisecond) {
				return
			}
			continue
		}
		if job == nil {
			if !e.sleepOrWake(schedulerIdleSleep) {
				return
			}
			continue
		}
		e.runScanJob(job)
	}
}

func (e *Engine) runScanJob(job *RelayJob) {
	scanCtx, scanCancel := context.WithCancel(e.ctx)
	e.schedMu.Lock()
	e.activeScans[job.ID] = scanCancel
	e.schedMu.Unlock()
	defer func() {
		scanCancel()
		e.schedMu.Lock()
		delete(e.activeScans, job.ID)
		e.schedMu.Unlock()
	}()

	blob, expired, err := e.store.GetJobCredentials(job.ID)
	if err != nil || len(blob) == 0 {
		msg := "kimlik bilgileri bulunamadı"
		if expired {
			msg = "kimlik bilgilerinin süresi doldu"
		}
		_ = e.store.MarkJobTerminal(job.ID, JobStatusFailed, msg)
		return
	}
	env, err := e.cipher.Decrypt(blob)
	if err != nil {
		_ = e.store.MarkJobTerminal(job.ID, JobStatusFailed, "kimlik zarfı çözülemedi: "+err.Error())
		return
	}
	roots, err := e.store.GetJobRoots(job.ID)
	if err != nil {
		_ = e.store.MarkJobTerminal(job.ID, JobStatusFailed, "kök yollar okunamadı: "+err.Error())
		return
	}

	batch := make([]SubmitRootItem, 0, scanBatchSize)
	flush := func(complete bool) error {
		if len(batch) == 0 && !complete {
			return nil
		}
		toSend := batch
		batch = make([]SubmitRootItem, 0, scanBatchSize)
		return e.store.AppendManifestItems(job.ID, toSend, complete)
	}

	for _, root := range roots {
		if scanCtx.Err() != nil {
			return
		}
		rootPath := strings.Trim(strings.ReplaceAll(root.Path, "\\", "/"), "/")
		rootName := strings.TrimSpace(root.Name)
		if rootName == "" {
			rootName = baseNameFromRel(rootPath)
		}

		if !root.IsDir {
			batch = append(batch, SubmitRootItem{
				Path:       rootPath,
				Name:       rootName,
				IsDir:      false,
				RelTarget:  root.RelTarget,
				TargetName: root.TargetName,
				Size:       root.Size,
			})
			if len(batch) >= scanBatchSize {
				if err := flush(false); err != nil {
					if !errors.Is(err, ErrInvalidState) {
						_ = e.store.MarkJobTerminal(job.ID, JobStatusFailed, err.Error())
					}
					return
				}
			}
			continue
		}

		// Record the root directory itself (for F6 empty-dir cleanup)
		rootDstRel := joinRel(root.RelTarget, rootName)
		batch = append(batch, SubmitRootItem{
			Path:      rootPath,
			Name:      rootName,
			IsDir:     true,
			RelTarget: root.RelTarget,
		})
		if len(batch) >= scanBatchSize {
			if err := flush(false); err != nil {
				if !errors.Is(err, ErrInvalidState) {
					_ = e.store.MarkJobTerminal(job.ID, JobStatusFailed, err.Error())
				}
				return
			}
		}

		err := e.backend.ListRecursive(scanCtx, env.Src, rootPath, func(entry RemoteEntry) error {
			if scanCtx.Err() != nil {
				return scanCtx.Err()
			}
			entryPath := strings.Trim(strings.ReplaceAll(entry.Path, "\\", "/"), "/")
			relInside := strings.TrimPrefix(entryPath, rootPath)
			relInside = strings.TrimPrefix(relInside, "/")
			relDir := ""
			if idx := strings.LastIndex(relInside, "/"); idx >= 0 {
				relDir = relInside[:idx]
			}
			batch = append(batch, SubmitRootItem{
				Path:      entryPath,
				Name:      entry.Name,
				IsDir:     entry.IsDir,
				RelTarget: joinRel(rootDstRel, relDir),
				Size:      entry.Size,
			})
			if len(batch) >= scanBatchSize {
				return flush(false)
			}
			return nil
		})
		if err != nil {
			if scanCtx.Err() != nil {
				return
			}
			if !errors.Is(err, ErrInvalidState) {
				_ = e.store.MarkJobTerminal(job.ID, JobStatusFailed, "tarama hatası: "+err.Error())
			}
			return
		}
	}

	if err := flush(true); err != nil && !errors.Is(err, ErrInvalidState) {
		_ = e.store.MarkJobTerminal(job.ID, JobStatusFailed, err.Error())
		return
	}
	e.Wake()
}

func (e *Engine) scheduleLoop() {
	for {
		if e.ctx.Err() != nil {
			return
		}
		e.schedMu.Lock()
		canRun := e.activeCount < e.cfg.GlobalMaxConcurrent
		hostSnapshot := make(map[string]int, len(e.activePerHost))
		for k, v := range e.activePerHost {
			hostSnapshot[k] = v
		}
		lastCID := e.lastClientID
		e.schedMu.Unlock()

		if !canRun {
			if !e.sleepOrWake(schedulerIdleSleep) {
				return
			}
			continue
		}

		job, item, err := e.store.PickNextRunnableItem(hostSnapshot, e.cfg.MaxPerHost, lastCID)
		if err != nil {
			log.Printf("[relay-engine] zamanlayıcı hatası: %v", err)
			if !e.sleepOrWake(100 * time.Millisecond) {
				return
			}
			continue
		}
		if job == nil || item == nil {
			if dirJob, dErr := e.store.NextEmptyDirOnlyJob(); dErr == nil && dirJob != nil {
				e.runEmptyDirOnlyJob(dirJob)
				continue
			}
			if !e.sleepOrWake(schedulerIdleSleep) {
				return
			}
			continue
		}

		itemCtx, itemCancel := context.WithCancel(e.ctx)
		e.schedMu.Lock()
		e.lastClientID = job.ClientID
		e.activeCount++
		if job.HostKey != "" {
			e.activePerHost[job.HostKey]++
		}
		e.activeItems[item.ID] = activeItemHandle{
			jobID:  job.ID,
			itemID: item.ID,
			cancel: itemCancel,
		}
		e.schedMu.Unlock()

		e.wg.Add(1)
		go func(j *RelayJob, it *RelayItem, ctx context.Context, cfn context.CancelFunc) {
			defer e.wg.Done()
			defer func() {
				cfn()
				e.schedMu.Lock()
				e.activeCount--
				if j.HostKey != "" {
					e.activePerHost[j.HostKey]--
					if e.activePerHost[j.HostKey] <= 0 {
						delete(e.activePerHost, j.HostKey)
					}
				}
				delete(e.activeItems, it.ID)
				e.schedMu.Unlock()
				e.Wake()
			}()
			e.executeItem(ctx, j, it)
		}(job, item, itemCtx, itemCancel)
	}
}

func isDriveQuotaError(err error) (bool, string) {
	if err == nil {
		return false, ""
	}
	lower := strings.ToLower(err.Error())
	switch {
	case strings.Contains(lower, "storagequotaexceeded"):
		return true, PauseReasonStorageFull
	case strings.Contains(lower, "dailylimitexceeded"),
		strings.Contains(lower, "userratelimitexceeded"),
		strings.Contains(lower, "quotaexceeded"):
		return true, PauseReasonDailyLimit
	default:
		return false, ""
	}
}

func buildRenamedPath(dstRel string, n int) string {
	dir, file := path.Split(dstRel)
	ext := path.Ext(file)
	base := strings.TrimSuffix(file, ext)
	if base == "" {
		return fmt.Sprintf("%s%s (%d)", dir, file, n)
	}
	return fmt.Sprintf("%s%s (%d)%s", dir, base, n, ext)
}

// findUniqueDstPath returns a free numbered name and leaves it reserved in ls.
// Names reserved by running items or written by other items of the job are
// passed over, not waited for.
func (e *Engine) findUniqueDstPath(ctx context.Context, ls *lease, jobID string, itemID int64, dstSpec cloudrelay.RemoteSpec, dstRel string) (string, error) {
	for i := 1; i <= maxRenameAttempts; i++ {
		candidate := buildRenamedPath(dstRel, i)
		key := targetKey(dstSpec, candidate)
		if e.locks.writtenByOther(jobID, key, itemID) || !ls.try(key) {
			continue
		}
		_, exists, err := e.backend.Stat(ctx, dstSpec, candidate)
		if err != nil {
			return "", err
		}
		if !exists {
			return candidate, nil
		}
		ls.drop()
	}
	return "", fmt.Errorf("çakışmayan dosya adı bulunamadı: %s", dstRel)
}

// sameByHash reports whether the target has the source's size and MD5.
func (e *Engine) sameByHash(ctx context.Context, dst cloudrelay.RemoteSpec, rel string, src *RemoteEntry) bool {
	cur, exists, err := e.backend.Stat(ctx, dst, rel)
	return err == nil && exists && cur != nil && src.MD5 != "" &&
		cur.Size == src.Size && strings.EqualFold(cur.MD5, src.MD5)
}

// sameSource reports whether cur is still the file the copy was based on.
func sameSource(base, cur *RemoteEntry) bool {
	if base.Size != cur.Size || !strings.EqualFold(base.MD5, cur.MD5) {
		return false
	}
	if base.ModTime.IsZero() || cur.ModTime.IsZero() {
		return base.ModTime.IsZero() && cur.ModTime.IsZero()
	}
	return absDuration(base.ModTime.Sub(cur.ModTime)) <= sourceModTolerance
}

// removeSource deletes a moved file's source after its target was proven. The
// source is read again right before the delete; a changed one is kept. A source
// that is already gone counts as removed. When it returns false the item has
// been finished (or requeued) and the caller only returns. writtenRel is the
// path this item wrote, "" when it wrote nothing.
func (e *Engine) removeSource(ctx context.Context, job *RelayJob, item *RelayItem, env *CredentialEnvelope, base *RemoteEntry, writtenRel, errPrefix string) bool {
	size := max(base.Size, 0)
	if writtenRel == "" {
		size = 0
	}
	cur, exists, err := e.backend.Stat(ctx, env.Src, item.SrcRelPath)
	if ctx.Err() != nil {
		e.handleItemCancellation(job.ID, item.ID)
		return false
	}
	if err == nil {
		if !exists || cur == nil {
			return true
		}
		if !sameSource(base, cur) {
			_ = e.store.FinishWrittenItem(job.ID, job.ClientID, item.ID, ItemStatusSkipped, size, noteSourceChanged, writtenRel)
			e.maybeFinalizeJob(job, env)
			return false
		}
		err = e.backend.DeleteFile(ctx, env.Src, item.SrcRelPath)
	}
	if err != nil {
		_ = e.store.FinishItem(job.ID, job.ClientID, item.ID, ItemStatusFailed, size, errPrefix+err.Error())
		e.maybeFinalizeJob(job, env)
		return false
	}
	return true
}

type smartSkipDecision int

const (
	smartSkipVerified   smartSkipDecision = iota // content proven identical
	smartSkipKeepSource                          // unproven: transfer nothing, delete nothing
	smartSkipRename                              // different: copy under a unique name
)

// decideSmartSkip resolves a smart_skip conflict. Equality is proven only by
// matching size and MD5; size and modification time alone are never enough.
func decideSmartSkip(src, dst *RemoteEntry, expectedSize int64, op string) smartSkipDecision {
	if expectedSize < 0 {
		return smartSkipKeepSource
	}
	if dst.Size != expectedSize {
		return smartSkipRename
	}
	if src.MD5 == "" || dst.MD5 == "" {
		return smartSkipKeepSource
	}
	if strings.EqualFold(src.MD5, dst.MD5) {
		return smartSkipVerified
	}
	sameTime := !src.ModTime.IsZero() && !dst.ModTime.IsZero() &&
		absDuration(src.ModTime.Sub(dst.ModTime)) <= 2*time.Second
	if sameTime && op == OpTypeMove {
		return smartSkipKeepSource
	}
	return smartSkipRename
}

func (e *Engine) handleItemCancellation(jobID string, itemID int64) {
	j, err := e.store.GetJob(jobID)
	if err != nil {
		return
	}
	if j.Status == JobStatusPaused || j.Status == JobStatusPausedQuota || e.ctx.Err() != nil {
		_ = e.store.RequeueItem(itemID)
	}
}

func (e *Engine) executeItem(ctx context.Context, job *RelayJob, item *RelayItem) {
	blob, expired, err := e.store.GetJobCredentials(job.ID)
	if err != nil || len(blob) == 0 {
		msg := "kimlik bilgileri mevcut değil"
		if expired {
			msg = "kimlik bilgilerinin süresi doldu"
		}
		_ = e.store.FinishItem(job.ID, job.ClientID, item.ID, ItemStatusFailed, 0, msg)
		e.maybeFinalizeJob(job, nil)
		return
	}

	env, err := e.cipher.Decrypt(blob)
	if err != nil {
		_ = e.store.FinishItem(job.ID, job.ClientID, item.ID, ItemStatusFailed, 0, "kimlik zarfı çözülemedi")
		e.maybeFinalizeJob(job, nil)
		return
	}

	// Reserve the source and the natural target before looking at either, and
	// keep them until this item is finished.
	dstRel := item.DstRelPath
	dstKey := targetKey(env.Dst, dstRel)
	ls, err := e.locks.acquire(ctx, targetKey(env.Src, item.SrcRelPath), dstKey)
	if err != nil {
		e.handleItemCancellation(job.ID, item.ID)
		return
	}
	defer ls.release()

	// The job may have been paused or cancelled while this item waited.
	current, err := e.store.GetJob(job.ID)
	if err != nil || current.Status == JobStatusPaused || current.Status == JobStatusPausedQuota {
		_ = e.store.RequeueItem(item.ID) // no-op when the job is gone
		return
	}
	if current.Status == JobStatusCancelled {
		return
	}
	if err := e.loadWritten(job.ID, env.Dst); err != nil {
		_ = e.store.FinishItem(job.ID, job.ClientID, item.ID, ItemStatusFailed, 0, "yazılan hedefler okunamadı: "+err.Error())
		e.maybeFinalizeJob(job, &env)
		return
	}

	srcEntry, srcExists, err := e.backend.Stat(ctx, env.Src, item.SrcRelPath)
	if err != nil {
		if ctx.Err() != nil {
			e.handleItemCancellation(job.ID, item.ID)
			return
		}
		if ok, reason := isDriveQuotaError(err); ok {
			e.pauseForQuota(job, item, reason, err.Error())
			return
		}
		_ = e.store.FinishItem(job.ID, job.ClientID, item.ID, ItemStatusFailed, 0, err.Error())
		e.maybeFinalizeJob(job, &env)
		return
	}
	if !srcExists || srcEntry == nil {
		_ = e.store.FinishItem(job.ID, job.ClientID, item.ID, ItemStatusFailed, 0, "kaynak dosya bulunamadı: "+item.SrcRelPath)
		e.maybeFinalizeJob(job, &env)
		return
	}

	expectedSize := srcEntry.Size // negative: unknown (e.g. Google Docs)
	unknownSize := expectedSize < 0
	knownSize := max(expectedSize, 0)

	dstEntry, dstExists, err := e.backend.Stat(ctx, env.Dst, dstRel)
	if err != nil {
		if ctx.Err() != nil {
			e.handleItemCancellation(job.ID, item.ID)
			return
		}
		if ok, reason := isDriveQuotaError(err); ok {
			e.pauseForQuota(job, item, reason, err.Error())
			return
		}
		_ = e.store.FinishItem(job.ID, job.ClientID, item.ID, ItemStatusFailed, 0, err.Error())
		e.maybeFinalizeJob(job, &env)
		return
	}

	// A path another item of this job wrote is never written again.
	rename := e.locks.writtenByOther(job.ID, dstKey, item.ID)

	if dstExists && dstEntry != nil {
		switch job.ConflictPolicy {
		case ConflictSkip:
			_ = e.store.FinishItem(job.ID, job.ClientID, item.ID, ItemStatusSkipped, 0, "")
			e.maybeFinalizeJob(job, &env)
			return
		case ConflictRename:
			rename = true
		case ConflictSmartSkip:
			if unknownSize {
				note := noteUnknownSizeSkipped
				if job.OpType == OpTypeMove {
					note = noteUnknownSizeKept
				}
				_ = e.store.FinishItem(job.ID, job.ClientID, item.ID, ItemStatusSkipped, 0, note)
				e.maybeFinalizeJob(job, &env)
				return
			}
			switch decideSmartSkip(srcEntry, dstEntry, expectedSize, job.OpType) {
			case smartSkipVerified:
				// Content proven identical; for F6 move it is safe to remove the source.
				if job.OpType == OpTypeMove && !e.removeSource(ctx, job, item, &env, srcEntry, "", "kaynak silinemedi: ") {
					return
				}
				_ = e.store.FinishItem(job.ID, job.ClientID, item.ID, ItemStatusSkipped, 0, "")
				e.maybeFinalizeJob(job, &env)
				return
			case smartSkipKeepSource:
				note := "içerik eşitliği doğrulanamadı; aktarım atlandı"
				if job.OpType == OpTypeMove {
					note = "içerik eşitliği doğrulanamadı; kaynak silinmedi"
				}
				_ = e.store.FinishItem(job.ID, job.ClientID, item.ID, ItemStatusSkipped, 0, note)
				e.maybeFinalizeJob(job, &env)
				return
			case smartSkipRename:
				rename = true
			}
		case ConflictOverwrite:
			// Overwrite, unless this job wrote the path itself (see rename above).
		default:
			_ = e.store.FinishItem(job.ID, job.ClientID, item.ID, ItemStatusFailed, 0, "bilinmeyen çakışma kuralı: "+job.ConflictPolicy)
			e.maybeFinalizeJob(job, &env)
			return
		}
	}

	if rename {
		uniquePath, uErr := e.findUniqueDstPath(ctx, ls, job.ID, item.ID, env.Dst, dstRel)
		if uErr != nil {
			if ctx.Err() != nil {
				e.handleItemCancellation(job.ID, item.ID)
				return
			}
			_ = e.store.FinishItem(job.ID, job.ClientID, item.ID, ItemStatusFailed, 0, uErr.Error())
			e.maybeFinalizeJob(job, &env)
			return
		}
		dstRel = uniquePath
		dstKey = targetKey(env.Dst, dstRel)
	}

	var progMu sync.Mutex
	var lastEmit time.Time
	var lastRemoteID int64

	remoteJobID, err := e.backend.CopyFile(ctx, job.ID, item.ID, env.Src, env.Dst, item.SrcRelPath, dstRel, knownSize, func(pr cloudrelay.TransferProgress) {
		progMu.Lock()
		shouldEmit := time.Since(lastEmit) >= progressEmitInterval
		if shouldEmit {
			lastEmit = time.Now()
		}
		rid := lastRemoteID
		progMu.Unlock()
		if shouldEmit {
			_ = e.store.UpdateItemProgress(job.ID, job.ClientID, item.ID, rid, pr.Bytes)
		}
	})
	// A plain copy deletes nothing: a target proven equal by hash is done.
	if errors.Is(err, cloudrelay.ErrTransferNotProven) && job.OpType == OpTypeCopy && e.sameByHash(ctx, env.Dst, dstRel, srcEntry) {
		err = nil
	}
	if err != nil {
		if ctx.Err() != nil {
			e.handleItemCancellation(job.ID, item.ID)
			return
		}
		if ok, reason := isDriveQuotaError(err); ok {
			e.pauseForQuota(job, item, reason, err.Error())
			return
		}
		msg := err.Error()
		if errors.Is(err, cloudrelay.ErrTransferNotProven) {
			msg = noteTransferUnproven
		}
		_ = e.store.FinishItem(job.ID, job.ClientID, item.ID, ItemStatusFailed, 0, msg)
		e.maybeFinalizeJob(job, &env)
		return
	}

	e.locks.markWritten(job.ID, dstKey, item.ID)

	// F6 Move: verify destination existence, size, and MD5 (when both sides report MD5)
	// before deleting the source file. Never delete source on verification mismatch.
	if job.OpType == OpTypeMove {
		verifiedDst, exists, vErr := e.backend.Stat(ctx, env.Dst, dstRel)
		if ctx.Err() != nil {
			e.handleItemCancellation(job.ID, item.ID)
			return
		}
		if vErr != nil {
			_ = e.store.FinishItem(job.ID, job.ClientID, item.ID, ItemStatusFailed, knownSize, "F6 hedef doğrulama hatası: "+vErr.Error())
			e.maybeFinalizeJob(job, &env)
			return
		}
		if !exists || verifiedDst == nil {
			_ = e.store.FinishItem(job.ID, job.ClientID, item.ID, ItemStatusFailed, knownSize, "F6 doğrulama başarısız: hedef dosya bulunamadı")
			e.maybeFinalizeJob(job, &env)
			return
		}
		if unknownSize {
			// Nothing to verify the copy against: keep both.
			_ = e.store.FinishWrittenItem(job.ID, job.ClientID, item.ID, ItemStatusSkipped, 0, noteUnknownSizeKept, dstRel)
			e.maybeFinalizeJob(job, &env)
			return
		}
		if verifiedDst.Size != expectedSize {
			_ = e.store.FinishItem(job.ID, job.ClientID, item.ID, ItemStatusFailed, verifiedDst.Size,
				fmt.Sprintf("F6 doğrulama başarısız: boyut uyuşmuyor (kaynak=%d, hedef=%d)", expectedSize, verifiedDst.Size))
			e.maybeFinalizeJob(job, &env)
			return
		}
		if srcEntry.MD5 != "" && verifiedDst.MD5 != "" && !strings.EqualFold(srcEntry.MD5, verifiedDst.MD5) {
			_ = e.store.FinishItem(job.ID, job.ClientID, item.ID, ItemStatusFailed, verifiedDst.Size,
				"F6 doğrulama başarısız: MD5 uyuşmuyor")
			e.maybeFinalizeJob(job, &env)
			return
		}
		if !e.removeSource(ctx, job, item, &env, srcEntry, dstRel, "F6 kaynak silinemedi: ") {
			return
		}
	}

	_ = e.store.UpdateItemProgress(job.ID, job.ClientID, item.ID, remoteJobID, knownSize)
	_ = e.store.FinishWrittenItem(job.ID, job.ClientID, item.ID, ItemStatusCompleted, knownSize, "", dstRel)
	e.maybeFinalizeJob(job, &env)
}

func (e *Engine) pauseForQuota(job *RelayJob, item *RelayItem, reason, errMsg string) {
	_ = e.store.RequeueItem(item.ID)
	var resumeAfter *time.Time
	if reason == PauseReasonDailyLimit {
		t := time.Now().UTC().Add(quotaDailyResumeOffset)
		resumeAfter = &t
	}
	_ = e.store.PauseJobsByDriveAccount(job.DriveAccountKey, job.ID, reason, resumeAfter, errMsg)
}

func (e *Engine) ensureEmptyDirs(ctx context.Context, job *RelayJob, env *CredentialEnvelope) {
	if env == nil {
		return
	}
	dirs, err := e.store.ListEmptyDstDirs(job.ID)
	if err != nil || len(dirs) == 0 {
		return
	}
	for _, dir := range dirs {
		if ctx.Err() != nil {
			return
		}
		if mkErr := e.backend.MakeDir(ctx, env.Dst, dir.DstRelPath); mkErr != nil {
			_ = e.store.MarkDirItemStatus(job.ID, job.ClientID, dir.ID, ItemStatusFailed, "boş klasör oluşturulamadı: "+mkErr.Error())
			continue
		}
		_ = e.store.MarkDirItemStatus(job.ID, job.ClientID, dir.ID, ItemStatusCompleted, "")
	}
}

func (e *Engine) runEmptyDirOnlyJob(job *RelayJob) {
	blob, expired, err := e.store.GetJobCredentials(job.ID)
	if err != nil || len(blob) == 0 {
		msg := "kimlik bilgileri mevcut değil"
		if expired {
			msg = "kimlik bilgilerinin süresi doldu"
		}
		_ = e.store.MarkJobTerminal(job.ID, JobStatusFailed, msg)
		return
	}
	env, err := e.cipher.Decrypt(blob)
	if err != nil {
		_ = e.store.MarkJobTerminal(job.ID, JobStatusFailed, "kimlik zarfı çözülemedi")
		return
	}
	e.ensureEmptyDirs(e.ctx, job, &env)
	if job.OpType == OpTypeMove {
		if fresh, gErr := e.store.GetJob(job.ID); gErr == nil && fresh.FailedItems == 0 && fresh.SkippedItems == 0 {
			if dirs, dErr := e.store.ListCompletedDirItems(job.ID); dErr == nil {
				for _, dir := range dirs {
					_ = e.backend.RemoveEmptyDir(e.ctx, env.Src, dir.SrcRelPath)
				}
			}
		}
	}
	_, _, _ = e.store.FinalizeJobIfDone(job.ID)
}

func (e *Engine) maybeFinalizeJob(job *RelayJob, env *CredentialEnvelope) {
	remaining, err := e.store.HasPendingOrRunningFiles(job.ID)
	if err == nil && !remaining && env != nil {
		if fresh, gErr := e.store.GetJob(job.ID); gErr == nil &&
			(fresh.Status == JobStatusPending || fresh.Status == JobStatusRunning) {
			// Mirror empty source directories onto the target (matching local NCommander behavior).
			e.ensureEmptyDirs(e.ctx, job, env)

			// Before shredding credentials on COMPLETED, run F6 empty source directory cleanup
			// only when there were zero failures and zero skips.
			if job.OpType == OpTypeMove {
				if freshAfter, aErr := e.store.GetJob(job.ID); aErr == nil &&
					freshAfter.FailedItems == 0 && freshAfter.SkippedItems == 0 {
					if dirs, dErr := e.store.ListCompletedDirItems(job.ID); dErr == nil {
						for _, dir := range dirs {
							_ = e.backend.RemoveEmptyDir(e.ctx, env.Src, dir.SrcRelPath)
						}
					}
				}
			}
		}
	}
	if done, status, err := e.store.FinalizeJobIfDone(job.ID); err == nil && done && status == JobStatusCompleted {
		e.locks.forgetJob(job.ID)
	}
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
