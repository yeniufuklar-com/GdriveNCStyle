package relayserver

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path"
	"slices"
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
	noteSourceChanged        = "kaynak aktarım sırasında değişti; kaynak silinmedi"
	noteUnknownSizeKept      = "kaynak boyutu bilinmiyor; kaynak silinmedi"
	noteUnknownSizeSkipped   = "kaynak boyutu bilinmiyor; aktarım atlandı"
	noteSourceGoneUnverified = "kaynak artık yok ve kayıtlı hedef doğrulanamadı; hedefi elle kontrol edin"
	noteTransferUnproven     = "aktarım kanıtlanamadı: rclone dosyayı yazdığını bildirmedi (atlanmış olabilir); kaynak silinmedi"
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
	seq    uint64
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

	schedMu        sync.Mutex
	lastClientID   string
	activePerHost  map[string]int
	activeCount    int
	activeItems    map[int64]activeItemHandle
	handleSeq      uint64 // guarded by schedMu
	endRetry       time.Duration
	afterPathsRead func() // test hook
	activeScans    map[string]context.CancelFunc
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
		endRetry:      2 * time.Second,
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
	e.locks.forgetJob(jobID)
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
	if !e.stopOrphans() {
		return
	}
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

		job, item, err := e.store.PickNextRunnableItem(hostSnapshot, e.cfg.MaxPerHost, lastCID, e.locks.blockedItems()...)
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
		e.handleSeq++
		seq := e.handleSeq
		e.activeItems[item.ID] = activeItemHandle{
			seq:    seq,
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
				// A requeued item may already have a newer worker.
				if e.activeItems[it.ID].seq == seq {
					delete(e.activeItems, it.ID)
				}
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
		taken, err := e.writtenByOther(jobID, dstSpec, key, itemID)
		if err != nil {
			return "", err
		}
		if taken || !ls.try(key) {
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

// verifiedCopy returns the path of an earlier proven copy of src by this item
// that still has its size and MD5, leaving it reserved in ls; else "". A record
// of a copy that was only started never counts, and neither does anything that
// cannot be checked now: the caller then copies as usual.
func (e *Engine) verifiedCopy(ctx context.Context, job *RelayJob, item *RelayItem, env *CredentialEnvelope, ls *lease, src *RemoteEntry, records []writeRecord) string {
	for _, rec := range records {
		if !rec.verified || src.Size < 0 || src.MD5 == "" || !sameSource(&rec.source, src) {
			continue
		}
		key := targetKey(env.Dst, rec.rel)
		if taken, err := e.writtenByOther(job.ID, env.Dst, key, item.ID); err != nil || taken {
			continue
		}
		// The natural target is already held; a numbered one is taken now.
		tried := !slices.Contains(ls.keys, key)
		if tried && !ls.try(key) {
			continue
		}
		if e.sameByHash(ctx, env.Dst, rec.rel, src) {
			return rec.rel
		}
		if tried {
			ls.drop()
		}
	}
	return ""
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
// path this item wrote, "" when it wrote nothing. targetRel is the proven
// target; it is recorded before the delete.
func (e *Engine) removeSource(ctx context.Context, job *RelayJob, item *RelayItem, env *CredentialEnvelope, base *RemoteEntry, targetRel, writtenRel, errPrefix string) bool {
	size := max(base.Size, 0)
	if writtenRel == "" {
		size = 0
	}
	cur, exists, err := e.backend.Stat(ctx, env.Src, item.SrcRelPath)
	if ctx.Err() != nil {
		e.requeue(item.ID)
		return false
	}
	if err == nil {
		if !exists || cur == nil {
			return true
		}
		if !sameSource(base, cur) {
			e.finishWritten(job, item.ID, ItemStatusSkipped, size, noteSourceChanged, writtenRel)
			e.maybeFinalizeJob(job, env)
			return false
		}
		if rErr := e.store.RecordWrite(job.ID, item.ID, targetRel, base, true); rErr != nil {
			e.finish(job, item.ID, ItemStatusFailed, size, "hedef kaydı yazılamadı; kaynak silinmedi: "+rErr.Error())
			e.maybeFinalizeJob(job, env)
			return false
		}
		e.locks.markWritten(job.ID, targetKey(env.Dst, targetRel), item.ID)
		err = e.backend.DeleteFile(ctx, env.Src, item.SrcRelPath)
	}
	if err != nil && ctx.Err() != nil {
		e.requeue(item.ID) // interrupted, not failed: the delete is retried
		return false
	}
	if err != nil {
		e.finish(job, item.ID, ItemStatusFailed, size, errPrefix+err.Error())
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

// compareByHash settles a same-size conflict by computing the MD5s the remotes
// do not report. Without both it keeps the source.
func (e *Engine) compareByHash(ctx context.Context, job *RelayJob, item *RelayItem, env *CredentialEnvelope, src, dst *RemoteEntry, dstRel string) smartSkipDecision {
	srcMD5, dstMD5 := src.MD5, dst.MD5
	var err error
	if srcMD5 == "" {
		srcMD5, err = e.backend.FileMD5(ctx, job.ID, item.ID, env.Src, item.SrcRelPath)
	}
	if err == nil && dstMD5 == "" {
		dstMD5, err = e.backend.FileMD5(ctx, job.ID, item.ID, env.Dst, dstRel)
	}
	if err != nil || srcMD5 == "" || dstMD5 == "" {
		if ctx.Err() == nil {
			log.Printf("[relay-engine] içerik karşılaştırılamadı, kaynak korunuyor (öğe %d): %s", item.ID, hashFailure(err))
		}
		return smartSkipKeepSource
	}
	if !strings.EqualFold(srcMD5, dstMD5) {
		return smartSkipRename
	}
	// Hashing can take minutes: the target must still be the file that was
	// compared, or the source may be the only copy left.
	cur, exists, err := e.backend.Stat(ctx, env.Dst, dstRel)
	if err != nil || !exists || cur == nil || !sameSource(dst, cur) {
		if ctx.Err() == nil {
			log.Printf("[relay-engine] hedef karşılaştırma sırasında değişti veya okunamadı, kaynak korunuyor (öğe %d)", item.ID)
		}
		return smartSkipKeepSource
	}
	return smartSkipVerified
}

// hashFailure names why hashing failed. rclone's own messages can carry host
// names and account details, so they are not logged.
func hashFailure(err error) string {
	var failed *rcJobError
	switch {
	case err == nil || errors.Is(err, errNoMD5):
		return errNoMD5.Error()
	case errors.As(err, &failed):
		return "rclone hash işi hata verdi"
	default:
		return "rclone hash işi başlatılamadı veya izlenemedi"
	}
}

func (e *Engine) finish(job *RelayJob, itemID int64, status string, bytes int64, note string) {
	e.finishWritten(job, itemID, status, bytes, note, "")
}

// finishWritten records an item outcome. An item whose outcome cannot be stored
// stays RUNNING and is run again after a restart; what it wrote is already in
// relay_writes.
func (e *Engine) finishWritten(job *RelayJob, itemID int64, status string, bytes int64, note, dstRel string) {
	if err := e.store.FinishWrittenItem(job.ID, job.ClientID, itemID, status, bytes, note, dstRel); err != nil {
		log.Printf("[relay-engine] öğe sonucu kaydedilemedi (öğe %d, %s): %v", itemID, status, err)
	}
}

// requeue puts an interrupted item back. It only touches a RUNNING item, so a
// cancelled one stays cancelled.
func (e *Engine) requeue(itemID int64) {
	if err := e.store.RequeueItem(itemID); err != nil {
		log.Printf("[relay-engine] öğe kuyruğa geri alınamadı (öğe %d): %v", itemID, err)
	}
}

// finishMovedEarlier ends a retried item whose source is gone. It completed only
// if this item was about to delete that source and its recorded target still
// matches it.
func (e *Engine) finishMovedEarlier(ctx context.Context, job *RelayJob, item *RelayItem, env *CredentialEnvelope, records []writeRecord) {
	for _, rec := range records {
		if !rec.verified || rec.source.Size < 0 {
			continue
		}
		cur, exists, err := e.backend.Stat(ctx, env.Dst, rec.rel)
		if ctx.Err() != nil {
			e.requeue(item.ID)
			return
		}
		if err == nil && exists && cur != nil && cur.Size == rec.source.Size &&
			(rec.source.MD5 == "" || cur.MD5 == "" || strings.EqualFold(rec.source.MD5, cur.MD5)) {
			e.finishWritten(job, item.ID, ItemStatusCompleted, rec.source.Size, "", rec.rel)
			e.maybeFinalizeJob(job, env)
			return
		}
	}
	note := "kaynak dosya bulunamadı: " + item.SrcRelPath
	if len(records) > 0 {
		note = noteSourceGoneUnverified
	}
	e.finish(job, item.ID, ItemStatusFailed, 0, note)
	e.maybeFinalizeJob(job, env)
}

func (e *Engine) executeItem(ctx context.Context, job *RelayJob, item *RelayItem) {
	blob, expired, err := e.store.GetJobCredentials(job.ID)
	if err != nil || len(blob) == 0 {
		msg := "kimlik bilgileri mevcut değil"
		if expired {
			msg = "kimlik bilgilerinin süresi doldu"
		}
		e.finish(job, item.ID, ItemStatusFailed, 0, msg)
		e.maybeFinalizeJob(job, nil)
		return
	}

	env, err := e.cipher.Decrypt(blob)
	if err != nil {
		e.finish(job, item.ID, ItemStatusFailed, 0, "kimlik zarfı çözülemedi")
		e.maybeFinalizeJob(job, nil)
		return
	}

	// Reserve the source and the natural target before looking at either, and
	// keep them until this item is finished.
	dstRel := item.DstRelPath
	dstKey := targetKey(env.Dst, dstRel)
	ls, ok := e.locks.acquire(item.ID, targetKey(env.Src, item.SrcRelPath), dstKey)
	if !ok {
		e.requeue(item.ID) // passed over until the files are free
		return
	}
	defer ls.release()

	// The job may have been paused or cancelled while this item waited.
	current, err := e.store.GetJob(job.ID)
	if err != nil || current.Status == JobStatusPaused || current.Status == JobStatusPausedQuota {
		e.requeue(item.ID) // no-op when the job is gone
		return
	}
	if current.Status == JobStatusCancelled {
		return
	}

	srcEntry, srcExists, err := e.backend.Stat(ctx, env.Src, item.SrcRelPath)
	if err != nil {
		if ctx.Err() != nil {
			e.requeue(item.ID)
			return
		}
		if ok, reason := isDriveQuotaError(err); ok {
			e.pauseForQuota(job, item, reason, err.Error())
			return
		}
		e.finish(job, item.ID, ItemStatusFailed, 0, err.Error())
		e.maybeFinalizeJob(job, &env)
		return
	}
	records, err := e.store.ItemWrites(item.ID)
	if err != nil {
		e.finish(job, item.ID, ItemStatusFailed, 0, "yazılan hedefler okunamadı: "+err.Error())
		e.maybeFinalizeJob(job, &env)
		return
	}
	if !srcExists || srcEntry == nil {
		e.finishMovedEarlier(ctx, job, item, &env, records)
		return
	}

	// A retried rename move whose copy is already proven only has its source
	// left to delete; copying again would add another numbered file each time.
	if job.OpType == OpTypeMove && job.ConflictPolicy == ConflictRename {
		if rel := e.verifiedCopy(ctx, job, item, &env, ls, srcEntry, records); rel != "" {
			if e.removeSource(ctx, job, item, &env, srcEntry, rel, rel, "F6 kaynak silinemedi: ") {
				e.finishWritten(job, item.ID, ItemStatusCompleted, srcEntry.Size, "", rel)
				e.maybeFinalizeJob(job, &env)
			}
			return
		}
	}

	expectedSize := srcEntry.Size // negative: unknown (e.g. Google Docs)
	unknownSize := expectedSize < 0
	knownSize := max(expectedSize, 0)

	dstEntry, dstExists, err := e.backend.Stat(ctx, env.Dst, dstRel)
	if err != nil {
		if ctx.Err() != nil {
			e.requeue(item.ID)
			return
		}
		if ok, reason := isDriveQuotaError(err); ok {
			e.pauseForQuota(job, item, reason, err.Error())
			return
		}
		e.finish(job, item.ID, ItemStatusFailed, 0, err.Error())
		e.maybeFinalizeJob(job, &env)
		return
	}

	// A path another item of this job wrote is never written again. Nor is a
	// path holding this item's verified copy of a source that has since changed:
	// it may be the only copy of the old content.
	rename, err := e.writtenByOther(job.ID, env.Dst, dstKey, item.ID)
	if err != nil {
		e.finish(job, item.ID, ItemStatusFailed, 0, "yazılan hedefler okunamadı: "+err.Error())
		e.maybeFinalizeJob(job, &env)
		return
	}
	for _, rec := range records {
		if rec.verified && targetKey(env.Dst, rec.rel) == dstKey && !sameSource(&rec.source, srcEntry) {
			rename = true
		}
	}

	if dstExists && dstEntry != nil {
		switch job.ConflictPolicy {
		case ConflictSkip:
			e.finish(job, item.ID, ItemStatusSkipped, 0, "")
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
				e.finish(job, item.ID, ItemStatusSkipped, 0, note)
				e.maybeFinalizeJob(job, &env)
				return
			}
			decision := decideSmartSkip(srcEntry, dstEntry, expectedSize, job.OpType)
			// A move would have to keep the source only because a side (FTP,
			// SFTP) reports no MD5: compute it and decide on the content.
			if decision == smartSkipKeepSource && job.OpType == OpTypeMove && (srcEntry.MD5 == "" || dstEntry.MD5 == "") {
				decision = e.compareByHash(ctx, job, item, &env, srcEntry, dstEntry, dstRel)
				if ctx.Err() != nil {
					e.requeue(item.ID)
					return
				}
			}
			switch decision {
			case smartSkipVerified:
				// Content proven identical; for F6 move it is safe to remove the source.
				// A moved item is COMPLETED: in a move, SKIPPED means the source was kept.
				status := ItemStatusSkipped
				if job.OpType == OpTypeMove {
					if !e.removeSource(ctx, job, item, &env, srcEntry, dstRel, "", "kaynak silinemedi: ") {
						return
					}
					status = ItemStatusCompleted
				}
				e.finish(job, item.ID, status, 0, "")
				e.maybeFinalizeJob(job, &env)
				return
			case smartSkipKeepSource:
				note := "içerik eşitliği doğrulanamadı; aktarım atlandı"
				if job.OpType == OpTypeMove {
					note = "içerik eşitliği doğrulanamadı; kaynak silinmedi"
				}
				e.finish(job, item.ID, ItemStatusSkipped, 0, note)
				e.maybeFinalizeJob(job, &env)
				return
			case smartSkipRename:
				rename = true
			}
		case ConflictOverwrite:
			// Overwrite, unless this job wrote the path itself (see rename above).
		default:
			e.finish(job, item.ID, ItemStatusFailed, 0, "bilinmeyen çakışma kuralı: "+job.ConflictPolicy)
			e.maybeFinalizeJob(job, &env)
			return
		}
	}

	if rename {
		uniquePath, uErr := e.findUniqueDstPath(ctx, ls, job.ID, item.ID, env.Dst, dstRel)
		if uErr != nil {
			if ctx.Err() != nil {
				e.requeue(item.ID)
				return
			}
			e.finish(job, item.ID, ItemStatusFailed, 0, uErr.Error())
			e.maybeFinalizeJob(job, &env)
			return
		}
		dstRel = uniquePath
		dstKey = targetKey(env.Dst, dstRel)
	}

	// Record the target before writing it, so that a half-written or finished
	// copy is known whatever happens next.
	if err := e.store.RecordWrite(job.ID, item.ID, dstRel, srcEntry, false); err != nil {
		e.finish(job, item.ID, ItemStatusFailed, 0, "hedef kaydı yazılamadı; aktarım başlatılmadı: "+err.Error())
		e.maybeFinalizeJob(job, &env)
		return
	}
	e.locks.markWritten(job.ID, dstKey, item.ID)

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
	// rclone may still be writing: nothing else may touch the target until it
	// is seen to have stopped. The path is already recorded as this item's.
	var unconfirmed *cloudrelay.UnconfirmedJobError
	if errors.As(err, &unconfirmed) && ls.detach(dstKey) {
		e.holdUntilEnded(dstKey, unconfirmed.Confirm)
	}
	// Without rclone's own proof, a target of equal size and MD5 is proof enough.
	if errors.Is(err, cloudrelay.ErrTransferNotProven) && e.sameByHash(ctx, env.Dst, dstRel, srcEntry) {
		err = nil
	}
	if err != nil {
		if ctx.Err() != nil {
			e.requeue(item.ID)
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
		e.finish(job, item.ID, ItemStatusFailed, 0, msg)
		e.maybeFinalizeJob(job, &env)
		return
	}

	// F6 Move: verify destination existence, size, and MD5 (when both sides report MD5)
	// before deleting the source file. Never delete source on verification mismatch.
	if job.OpType == OpTypeMove {
		verifiedDst, exists, vErr := e.backend.Stat(ctx, env.Dst, dstRel)
		if ctx.Err() != nil {
			e.requeue(item.ID)
			return
		}
		if vErr != nil {
			e.finish(job, item.ID, ItemStatusFailed, knownSize, "F6 hedef doğrulama hatası: "+vErr.Error())
			e.maybeFinalizeJob(job, &env)
			return
		}
		if !exists || verifiedDst == nil {
			e.finish(job, item.ID, ItemStatusFailed, knownSize, "F6 doğrulama başarısız: hedef dosya bulunamadı")
			e.maybeFinalizeJob(job, &env)
			return
		}
		if unknownSize {
			// Nothing to verify the copy against: keep both.
			e.finishWritten(job, item.ID, ItemStatusSkipped, 0, noteUnknownSizeKept, dstRel)
			e.maybeFinalizeJob(job, &env)
			return
		}
		if verifiedDst.Size != expectedSize {
			e.finish(job, item.ID, ItemStatusFailed, verifiedDst.Size,
				fmt.Sprintf("F6 doğrulama başarısız: boyut uyuşmuyor (kaynak=%d, hedef=%d)", expectedSize, verifiedDst.Size))
			e.maybeFinalizeJob(job, &env)
			return
		}
		if srcEntry.MD5 != "" && verifiedDst.MD5 != "" && !strings.EqualFold(srcEntry.MD5, verifiedDst.MD5) {
			e.finish(job, item.ID, ItemStatusFailed, verifiedDst.Size,
				"F6 doğrulama başarısız: MD5 uyuşmuyor")
			e.maybeFinalizeJob(job, &env)
			return
		}
		if !e.removeSource(ctx, job, item, &env, srcEntry, dstRel, dstRel, "F6 kaynak silinemedi: ") {
			return
		}
	}

	_ = e.store.UpdateItemProgress(job.ID, job.ClientID, item.ID, remoteJobID, knownSize)
	e.finishWritten(job, item.ID, ItemStatusCompleted, knownSize, "", dstRel)
	e.maybeFinalizeJob(job, &env)
}

// holdUntilEnded keeps key reserved until the job writing it is seen to end.
// Call it from a worker, so that e.wg is still held.
func (e *Engine) holdUntilEnded(key string, confirm func(context.Context) error) {
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		for {
			select {
			case <-e.ctx.Done():
				return
			case <-time.After(e.endRetry):
			}
			ctx, cancel := context.WithTimeout(e.ctx, cloudrelay.JobEndTimeout)
			err := confirm(ctx)
			cancel()
			if err == nil {
				e.locks.free(key)
				e.Wake()
				return
			}
		}
	}()
}

// stopOrphans ends the copies an earlier run left in rclone before anything is
// scheduled: a killed relay does not stop them. It returns false on shutdown.
func (e *Engine) stopOrphans() bool {
	backend, ok := e.backend.(interface{ StopOrphanJobs(context.Context) error })
	for logged := false; ok; {
		ctx, cancel := context.WithTimeout(e.ctx, cloudrelay.JobEndTimeout)
		err := backend.StopOrphanJobs(ctx)
		cancel()
		if err == nil {
			break
		}
		if !logged {
			logged = true
			log.Printf("[relay-engine] rclone'da önceki çalışmadan kalan işler denetlenemedi; kuyruk bekliyor: %v", err)
		}
		if !e.sleepOrWake(e.endRetry) {
			return false
		}
	}
	return e.ctx.Err() == nil
}

func (e *Engine) pauseForQuota(job *RelayJob, item *RelayItem, reason, errMsg string) {
	e.requeue(item.ID)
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
	// A retried job reloads its paths from the database.
	if done, _, err := e.store.FinalizeJobIfDone(job.ID); err == nil && done {
		e.locks.forgetJob(job.ID)
	}
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
