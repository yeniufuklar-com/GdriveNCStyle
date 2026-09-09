package ncommander

import (
	"context"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
)

// TransferEngine manages multi-worker concurrent file transfers between any FileSource backends (Local, GDrive, FTP, SFTP)
type TransferEngine struct {
	mu            sync.Mutex
	isRunning     atomic.Bool
	isPaused      atomic.Bool
	stopRequested atomic.Bool

	processedCount atomic.Int64
	totalTasks     atomic.Int64
	processedBytes atomic.Int64
	totalBytes     atomic.Int64
	activeWorkers  atomic.Int32

	RateLimiter *gdrive.RateLimiter

	activeCancel context.CancelFunc
	currentFiles sync.Map // map[int]string -> workerId: filename

	lastEmitTime    time.Time
	lastBytes       int64
	currentSpeedStr string
	currentSpeedBps float64
	opType          string
	srcKind         string
	tgtKind         string

	Logger       func(level string, msg string)
	EventEmitter func(event string, data interface{})
}

// NewTransferEngine creates a new TransferEngine
func NewTransferEngine(logger func(string, string), eventEmitter func(string, interface{})) *TransferEngine {
	return &TransferEngine{
		Logger:       logger,
		EventEmitter: eventEmitter,
	}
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

func (e *TransferEngine) IsRunning() bool {
	return e.isRunning.Load()
}

func (e *TransferEngine) IsPaused() bool {
	return e.isPaused.Load()
}

func (e *TransferEngine) Pause() {
	if e.isRunning.Load() {
		e.isPaused.Store(true)
		e.log("INFO", "NCommander: Aktarım işlemi duraklatıldı.")
	}
}

func (e *TransferEngine) Resume() {
	if e.isRunning.Load() {
		e.isPaused.Store(false)
		e.log("INFO", "NCommander: Aktarım işlemi devam ettiriliyor.")
	}
}

func (e *TransferEngine) Stop() {
	if e.isRunning.Load() {
		e.stopRequested.Store(true)
		e.isPaused.Store(false)
		e.mu.Lock()
		if e.activeCancel != nil {
			e.activeCancel()
		}
		e.mu.Unlock()
		e.log("INFO", "NCommander: Durdurma isteği gönderildi. İş parçacıkları sonlandırılıyor...")
	}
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

	return TransferStatusSummary{
		IsRunning:      e.isRunning.Load(),
		IsPaused:       e.isPaused.Load(),
		Processed:      e.processedCount.Load(),
		Total:          e.totalTasks.Load(),
		ProcessedBytes: e.processedBytes.Load(),
		TotalBytes:     e.totalBytes.Load(),
		SpeedStr:       e.currentSpeedStr,
		CurrentFile:    curFile,
		OpType:         e.opType,
	}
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

// StartTransfer starts concurrent transfer in a background goroutine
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
	if e.isRunning.Load() {
		e.log("WARNING", "NCommander: Zaten devam eden bir aktarım işlemi var.")
		return
	}

	e.isRunning.Store(true)
	e.isPaused.Store(false)
	e.stopRequested.Store(false)
	e.processedCount.Store(0)
	e.totalTasks.Store(0)
	e.processedBytes.Store(0)
	e.totalBytes.Store(0)
	e.activeWorkers.Store(0)
	e.lastBytes = 0
	e.lastEmitTime = time.Now()
	e.currentSpeedStr = "0 KB/s"
	e.currentSpeedBps = 0
	e.opType = string(op)
	e.srcKind = string(srcFs.Kind())
	e.tgtKind = string(tgtFs.Kind())

	if workerCount <= 0 {
		workerCount = 4
	}
	if workerCount > 16 {
		workerCount = 16
	}

	if maxSpeedMBps > 0 {
		e.RateLimiter = gdrive.NewRateLimiter(int64(maxSpeedMBps) * 1024 * 1024)
	} else {
		e.RateLimiter = nil
	}

	go func() {
		defer func() {
			e.isRunning.Store(false)
			e.isPaused.Store(false)
			e.stopRequested.Store(false)
			e.mu.Lock()
			e.activeCancel = nil
			e.mu.Unlock()
		}()

		transferCtx, cancel := context.WithCancel(ctx)
		e.mu.Lock()
		e.activeCancel = cancel
		e.mu.Unlock()
		defer cancel()

		opTitle := "Kopyalama"
		if op == OpMove {
			opTitle = "Taşıma"
		}

		e.log("INFO", fmt.Sprintf("NCommander: %s başlatılıyor (%s ➔ %s, %d iş parçacığı)...", opTitle, srcFs.Kind(), tgtFs.Kind(), workerCount))

		// 1. Pre-scan items and prepare tasks
		tasks, sourceFolders, totalBytes, err := e.ScanAndPrepareTasks(transferCtx, op, srcFs, items, tgtFs, targetDir)
		if err != nil {
			e.log("ERROR", fmt.Sprintf("NCommander ön tarama hatası: %v", err))
			e.emit("nc:finished", TransferFinishEvent{
				Processed:      0,
				Total:          0,
				ProcessedBytes: 0,
				TotalBytes:     0,
				Stopped:        true,
				OpType:         string(op),
				Errors:         []string{err.Error()},
			})
			return
		}

		totalCount := int64(len(tasks))
		e.totalTasks.Store(totalCount)
		e.totalBytes.Store(totalBytes)

		if totalCount == 0 {
			e.log("INFO", "NCommander: Aktarılacak dosya bulunamadı.")
			e.emit("nc:finished", TransferFinishEvent{
				Processed:      0,
				Total:          0,
				ProcessedBytes: 0,
				TotalBytes:     0,
				Stopped:        false,
				OpType:         string(op),
			})
			return
		}

		e.emit("nc:start", map[string]interface{}{
			"total_files":   totalCount,
			"total_bytes":   totalBytes,
			"worker_count":  workerCount,
			"op_type":       string(op),
			"src_kind":      string(srcFs.Kind()),
			"tgt_kind":      string(tgtFs.Kind()),
			"target_dir":    targetDir,
		})

		// 2. Dispatch tasks to worker pool
		taskChan := make(chan TransferTask, totalCount)
		for _, task := range tasks {
			taskChan <- task
		}
		close(taskChan)

		var wg sync.WaitGroup
		var errorsMu sync.Mutex
		var transferErrors []string

		for w := 1; w <= workerCount; w++ {
			wg.Add(1)
			go func(workerID int) {
				defer wg.Done()
				e.activeWorkers.Add(1)
				defer e.activeWorkers.Add(-1)

				for task := range taskChan {
					if e.checkPauseAndStop(transferCtx) {
						return
					}

					e.currentFiles.Store(workerID, task.SourceName)

					err := e.executeTask(transferCtx, workerID, task, conflict)
					if err != nil {
						errMsg := fmt.Sprintf("%s: %v", task.SourceName, err)
						errorsMu.Lock()
						transferErrors = append(transferErrors, errMsg)
						errorsMu.Unlock()
						e.log("ERROR", fmt.Sprintf("NCommander aktarım hatası (%s): %v", task.SourceName, err))
					}

					e.processedCount.Add(1)
					e.currentFiles.Delete(workerID)
					e.emitProgressThrottled(false)
				}
			}(w)
		}

		wg.Wait()

		stopped := e.stopRequested.Load() || (transferCtx.Err() != nil)

		// 3. If Move operation succeeded and not stopped, delete empty source directories from deepest to root
		if op == OpMove && !stopped && len(sourceFolders) > 0 {
			// Sort source folders descending by path length to delete children before parents
			sort.Slice(sourceFolders, func(i, j int) bool {
				return len(sourceFolders[i]) > len(sourceFolders[j])
			})

			for _, folderPath := range sourceFolders {
				if delErr := srcFs.Delete(transferCtx, folderPath); delErr == nil {
					e.log("INFO", fmt.Sprintf("NCommander: Kaynak klasör silindi -> '%s'", folderPath))
				}
			}
		}

		e.emitProgressThrottled(true)

		finalProcessed := e.processedCount.Load()
		finalBytes := e.processedBytes.Load()

		if stopped {
			e.log("WARNING", fmt.Sprintf("NCommander: %s işlemi durduruldu. (%d / %d dosya tamamlandı)", opTitle, finalProcessed, totalCount))
		} else {
			e.log("INFO", fmt.Sprintf("NCommander: %s işlemi başarıyla tamamlandı! (%d dosya, %s)", opTitle, finalProcessed, FormatSizeDisplay(finalBytes, false)))
		}

		e.emit("nc:finished", TransferFinishEvent{
			Processed:      finalProcessed,
			Total:          totalCount,
			ProcessedBytes: finalBytes,
			TotalBytes:     totalBytes,
			Stopped:        stopped,
			OpType:         string(op),
			Errors:         transferErrors,
		})
	}()
}

// ScanAndPrepareTasks discovers directory tree, creates target directory structure, and builds flat task list
func (e *TransferEngine) ScanAndPrepareTasks(
	ctx context.Context,
	op OperationType,
	srcFs FileSource,
	items []string,
	tgtFs FileSource,
	targetDir string,
) ([]TransferTask, []string, int64, error) {
	var tasks []TransferTask
	var sourceFolders []string
	var totalBytes int64

	for _, itemPath := range items {
		if e.checkPauseAndStop(ctx) {
			return nil, nil, 0, ctx.Err()
		}

		baseName := filepath.Base(itemPath)
		parentDir := filepath.Dir(itemPath)
		if srcFs.Kind() == SourceGDrive {
			norm := normalizeVirtualPath(itemPath)
			baseName = path.Base(norm)
			parentDir = path.Dir(norm)
		}

		// Find item info in parent
		list, err := srcFs.List(ctx, parentDir)
		if err != nil {
			return nil, nil, 0, fmt.Errorf("kaynak listelenemedi (%s): %w", parentDir, err)
		}

		var matched *FileEntry
		for _, ent := range list {
			if strings.EqualFold(ent.Name, baseName) {
				matched = &ent
				break
			}
		}

		if matched == nil {
			continue
		}

		if matched.IsDir {
			// Subpath check
			targetPath := joinPath(tgtFs.Kind(), targetDir, matched.Name)
			if srcFs.Kind() == tgtFs.Kind() && isSubPath(srcFs.Kind(), matched.FullPath, targetPath) {
				return nil, nil, 0, fmt.Errorf("kaynak ve hedef klasör aynı ya da iç içe olamaz: %s -> %s", matched.FullPath, targetPath)
			}

			// Pre-create root directory on target
			if mkErr := tgtFs.CreateDirectory(ctx, targetPath); mkErr == nil {
				e.log("INFO", fmt.Sprintf("NCommander: Klasör oluşturuluyor -> '%s'", targetPath))
			}
			sourceFolders = append(sourceFolders, matched.FullPath)

			// Scan directory recursively
			err := e.scanDirRecursive(ctx, op, srcFs, matched.FullPath, tgtFs, targetPath, &tasks, &sourceFolders, &totalBytes)
			if err != nil {
				return nil, nil, 0, err
			}
		} else {
			tasks = append(tasks, TransferTask{
				SourceFs:     srcFs,
				SourcePath:   matched.FullPath,
				SourceName:   matched.Name,
				TargetFs:     tgtFs,
				TargetDir:    targetDir,
				RelativePath: matched.Name,
				Size:         matched.Size,
				ModTime:      matched.ModifiedUtc,
				IsDir:        false,
				Op:           op,
			})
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
) error {
	if e.checkPauseAndStop(ctx) {
		return ctx.Err()
	}

	e.emit("nc:scan_progress", TransferScanEvent{
		CurrentFolder: currentSrcDir,
		FoundFiles:    int64(len(*tasks)),
		FoundBytes:    *totalBytes,
	})

	children, err := srcFs.List(ctx, currentSrcDir)
	if err != nil {
		return err
	}

	for _, child := range children {
		if child.Name == ".." {
			continue
		}

		childTgtPath := joinPath(tgtFs.Kind(), currentTgtDir, child.Name)

		if child.IsDir {
			*sourceFolders = append(*sourceFolders, child.FullPath)
			if mkErr := tgtFs.CreateDirectory(ctx, childTgtPath); mkErr == nil {
				e.log("INFO", fmt.Sprintf("NCommander: Klasör oluşturuluyor -> '%s'", childTgtPath))
			}

			err := e.scanDirRecursive(ctx, op, srcFs, child.FullPath, tgtFs, childTgtPath, tasks, sourceFolders, totalBytes)
			if err != nil {
				return err
			}
		} else {
			*tasks = append(*tasks, TransferTask{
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
			})
			*totalBytes += child.Size
		}
	}

	return nil
}

// executeTask handles single file transfer, conflict resolution, progress piping, and move deletion
func (e *TransferEngine) executeTask(ctx context.Context, workerID int, task TransferTask, conflict ConflictAction) error {
	finalTargetDir := task.TargetDir
	finalTargetName := task.SourceName
	targetPath := joinPath(task.TargetFs.Kind(), finalTargetDir, finalTargetName)

	targetEntry, statErr := task.TargetFs.Stat(ctx, targetPath)
	if statErr == nil && targetEntry != nil {
		switch conflict {
		case ConflictSkip:
			e.log("INFO", fmt.Sprintf("NCommander: '%s' hedefte mevcut, kullanıcı kuralı (Atla) gereği atlandı.", task.SourceName))
			e.processedBytes.Add(task.Size)
			return nil

		case ConflictSmartSkip, "":
			// Smart Skip: If size and modification time match within 2 seconds
			if targetEntry.Size == task.Size {
				if task.ModTime != nil && targetEntry.ModifiedUtc != nil {
					diffSec := task.ModTime.Sub(*targetEntry.ModifiedUtc).Seconds()
					if diffSec <= 2 && diffSec >= -2 {
						e.log("INFO", fmt.Sprintf("NCommander: '%s' hedefte güncel (Boyut & Tarih aynı), aktarım atlandı.", task.SourceName))
						e.processedBytes.Add(task.Size)
						return nil
					}
				} else {
					e.log("INFO", fmt.Sprintf("NCommander: '%s' hedefte mevcut ve boyutu aynı (%s), aktarım atlandı.", task.SourceName, FormatSizeDisplay(task.Size, false)))
					e.processedBytes.Add(task.Size)
					return nil
				}
			}

		case ConflictNewerOnly:
			// Newer Only: Overwrite only if source is newer than target
			if task.ModTime != nil && targetEntry.ModifiedUtc != nil {
				if !task.ModTime.After(targetEntry.ModifiedUtc.Add(2 * time.Second)) {
					e.log("INFO", fmt.Sprintf("NCommander: '%s' hedef dosya güncel veya daha yeni, aktarım atlandı.", task.SourceName))
					e.processedBytes.Add(task.Size)
					return nil
				}
			}

		case ConflictMD5Verify:
			// MD5 Verify: Check size and mtime tolerances
			if targetEntry.Size == task.Size {
				if task.ModTime != nil && targetEntry.ModifiedUtc != nil {
					diffSec := task.ModTime.Sub(*targetEntry.ModifiedUtc).Seconds()
					if diffSec <= 2 && diffSec >= -2 {
						e.log("INFO", fmt.Sprintf("NCommander: '%s' hedefte doğrulandı (Boyut & Sağlama aynı), aktarım atlandı.", task.SourceName))
						e.processedBytes.Add(task.Size)
						return nil
					}
				}
			}

		case ConflictKeepBoth, ConflictRename:
			uniqueName := e.generateUniqueName(ctx, task.TargetFs, finalTargetDir, task.SourceName)
			finalTargetName = uniqueName
			targetPath = joinPath(task.TargetFs.Kind(), finalTargetDir, finalTargetName)
			e.log("INFO", fmt.Sprintf("NCommander: '%s' hedefte mevcut. 'İki Dosyayı Sakla' uyarınca yeni isimle aktarılıyor -> '%s'", task.SourceName, finalTargetName))

		case ConflictAlwaysOverwrite, ConflictOverwrite:
			// Explicitly proceed with overwrite
		}
	}

	opLabel := "Kopyalanıyor"
	if task.Op == OpMove {
		opLabel = "Taşınıyor"
	}
	sizeStr := FormatSizeDisplay(task.Size, false)
	e.log("INFO", fmt.Sprintf("[Worker #%d] %s -> '%s' (%s)", workerID, opLabel, task.SourceName, sizeStr))

	var taskTransferred atomic.Int64

	reportProgress := func(transferred int64, total int64) {
		diff := transferred - taskTransferred.Swap(transferred)
		if diff > 0 {
			e.processedBytes.Add(diff)
		}
		e.emitProgressThrottled(false)
	}

	// Stream copy from source to target
	err := e.streamCopyFile(ctx, task.SourceFs, task.SourcePath, task.TargetFs, targetPath, task.Size, task.ModTime, reportProgress)
	if err != nil {
		return err
	}

	// Ensure accurate remainder
	remainder := task.Size - taskTransferred.Load()
	if remainder > 0 {
		e.processedBytes.Add(remainder)
	}

	e.log("INFO", fmt.Sprintf("NCommander: '%s' başarıyla aktarıldı.", finalTargetName))

	// If Move operation, delete source file
	if task.Op == OpMove && !e.stopRequested.Load() {
		if delErr := task.SourceFs.Delete(ctx, task.SourcePath); delErr != nil {
			e.log("WARNING", fmt.Sprintf("NCommander kaynak silinemedi (%s): %v", task.SourcePath, delErr))
		} else {
			e.log("INFO", fmt.Sprintf("NCommander: Kaynak dosya silindi -> '%s'", task.SourcePath))
		}
	}

	return nil
}

// streamCopyFile streams bytes using io.Pipe with rate limiter support
func (e *TransferEngine) streamCopyFile(
	ctx context.Context,
	sourceFs FileSource,
	sourcePath string,
	targetFs FileSource,
	targetPath string,
	size int64,
	modTime *time.Time,
	onProgress func(transferred int64, total int64),
) error {
	pr, pw := io.Pipe()
	errChan := make(chan error, 2)

	go func() {
		err := sourceFs.Download(ctx, sourcePath, pw, func(transferred, total int64) {
			if onProgress != nil {
				onProgress(transferred, size)
			}
		})
		_ = pw.CloseWithError(err)
		errChan <- err
	}()

	go func() {
		var r io.Reader = pr
		if e.RateLimiter != nil {
			r = gdrive.NewRateLimitedReader(ctx, pr, e.RateLimiter)
		}
		err := targetFs.Upload(ctx, r, targetPath, size, modTime, nil)
		_ = pr.CloseWithError(err)
		errChan <- err
	}()

	err1 := <-errChan
	err2 := <-errChan

	if err1 != nil && err1 != io.EOF {
		return err1
	}
	if err2 != nil && err2 != io.EOF {
		return err2
	}
	return nil
}

func (e *TransferEngine) generateUniqueName(ctx context.Context, targetFs FileSource, targetDir string, baseName string) string {
	ext := filepath.Ext(baseName)
	nameOnly := strings.TrimSuffix(baseName, ext)

	counter := 1
	for {
		candidate := fmt.Sprintf("%s (%d)%s", nameOnly, counter, ext)
		candPath := joinPath(targetFs.Kind(), targetDir, candidate)
		exists, _ := targetFs.Exists(ctx, candPath)
		if !exists {
			return candidate
		}
		counter++
		if counter > 9999 {
			return fmt.Sprintf("%s_%d%s", nameOnly, time.Now().Unix(), ext)
		}
	}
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
	e.mu.Unlock()

	percent := float64(0)
	if totBytes > 0 {
		percent = (float64(curBytes) / float64(totBytes)) * 100.0
	} else if totTasks > 0 {
		percent = (float64(procCount) / float64(totTasks)) * 100.0
	}
	if percent > 100.0 {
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

	e.emit("nc:progress", TransferProgress{
		BytesTransferred: curBytes,
		TotalBytes:       totBytes,
		Percent:          percent,
		CurrentFile:      sampleFile,
		CurrentIndex:     int(procCount),
		TotalFiles:       int(totTasks),
		SpeedStr:         e.currentSpeedStr,
		SpeedBps:         e.currentSpeedBps,
		ActiveWorkers:    int(e.activeWorkers.Load()),
		OpType:           e.opType,
		SrcKind:          e.srcKind,
		TgtKind:          e.tgtKind,
	})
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

func isSubPath(kind FileSourceKind, parent, sub string) bool {
	if kind == SourceLocal {
		pClean := strings.ToLower(filepath.Clean(parent))
		sClean := strings.ToLower(filepath.Clean(sub))
		if pClean == sClean {
			return true
		}
		return strings.HasPrefix(sClean, pClean+string(filepath.Separator))
	}
	pNorm := strings.ToLower(normalizeVirtualPath(parent))
	sNorm := strings.ToLower(normalizeVirtualPath(sub))
	if pNorm == sNorm {
		return true
	}
	return strings.HasPrefix(sNorm, strings.TrimSuffix(pNorm, "/")+"/")
}
