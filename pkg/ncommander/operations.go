package ncommander

import (
	"context"
	"fmt"
	"io"
	"os"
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

		var activeList []string
		e.currentFiles.Range(func(k, v interface{}) bool {
			if s, ok := v.(string); ok && s != "" {
				activeList = append(activeList, fmt.Sprintf("[Worker #%v: %s]", k, s))
			}
			return true
		})

		if len(activeList) > 0 {
			e.log("WARNING", fmt.Sprintf("NCommander: Durdurma isteği: Kalan aktif iş parçacıkları sonlandırılıyor: %s", strings.Join(activeList, ", ")))
		} else {
			e.log("INFO", "NCommander: Durdurma isteği gönderildi. İş parçacıkları sonlandırılıyor...")
		}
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
			// If OpMove and we have source folders (e.g. empty folder or tree of empty folders)
			isStopped := e.stopRequested.Load() || transferCtx.Err() != nil
			if op == OpMove && len(sourceFolders) > 0 && !isStopped {
				// Sort from longest path to shortest path (deepest child first)
				sort.Slice(sourceFolders, func(i, j int) bool {
					return len(sourceFolders[i]) > len(sourceFolders[j])
				})

				deletedCount := 0
				for _, sDir := range sourceFolders {
					if e.checkPauseAndStop(transferCtx) {
						break
					}
					if delErr := srcFs.Delete(transferCtx, sDir); delErr == nil {
						deletedCount++
						e.log("INFO", fmt.Sprintf("NCommander: Boş kaynak klasör taşındı/silindi: '%s'", sDir))
					} else {
						e.log("WARNING", fmt.Sprintf("NCommander: Boş kaynak klasör silinemedi ('%s'): %v", sDir, delErr))
					}
				}
				e.log("INFO", fmt.Sprintf("NCommander: Taşıma tamamlandı (0 dosya, %d boş klasör taşındı/silindi).", deletedCount))
			} else {
				e.log("INFO", "NCommander: Aktarılacak dosya bulunamadı.")
			}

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

// deleteSourceIfMove deletes the source file if task is OpMove and operation is not cancelled.
func (e *TransferEngine) deleteSourceIfMove(ctx context.Context, task TransferTask, reason string) {
	if task.Op != OpMove || e.stopRequested.Load() || (ctx != nil && ctx.Err() != nil) {
		return
	}
	delErr := task.SourceFs.Delete(ctx, task.SourcePath)
	if delErr != nil {
		e.log("WARNING", fmt.Sprintf("NCommander: Taşıma (%s) - Kaynak dosya silinemedi ('%s'): %v", reason, task.SourceName, delErr))
	} else {
		e.log("INFO", fmt.Sprintf("NCommander: Taşıma (%s) - '%s' hedefte mevcut olduğundan kaynak dosya silindi.", reason, task.SourceName))
	}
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
			e.deleteSourceIfMove(ctx, task, "Kullanıcı Kuralı: Atla")
			return nil

		case ConflictSmartSkip, "":
			// Smart Skip: If size matches
			if targetEntry.Size == task.Size {
				// 1. Fast Path: If timestamps match within 2 seconds
				if task.ModTime != nil && targetEntry.ModifiedUtc != nil {
					diffSec := task.ModTime.Sub(*targetEntry.ModifiedUtc).Seconds()
					if diffSec <= 2 && diffSec >= -2 {
						e.log("INFO", fmt.Sprintf("NCommander: '%s' hedefte güncel (Boyut & Tarih aynı), aktarım atlandı.", task.SourceName))
						e.processedBytes.Add(task.Size)
						e.deleteSourceIfMove(ctx, task, "Akıllı Atla: Boyut & Tarih Aynı")
						return nil
					}
				}

				// 2. Timestamps differ (or missing), but size matches: Verify MD5 hash
				srcMD5, srcErr := e.getFileMD5(ctx, task.SourceFs, task.SourcePath, nil)
				tgtMD5, tgtErr := e.getFileMD5(ctx, task.TargetFs, targetPath, targetEntry)

				if srcErr == nil && tgtErr == nil && srcMD5 != "" && tgtMD5 != "" {
					if strings.EqualFold(srcMD5, tgtMD5) {
						e.log("INFO", fmt.Sprintf("NCommander: '%s' hedefte mevcut, MD5 hash doğrulandı (%s), aktarım atlandı.", task.SourceName, srcMD5))
						e.processedBytes.Add(task.Size)
						e.deleteSourceIfMove(ctx, task, "Akıllı Atla: MD5 Hash Doğrulandı")
						return nil
					} else {
						// MD5 differs: Same name & size, but different contents! Number/rename to protect target
						uniqueName := e.generateUniqueName(ctx, task.TargetFs, finalTargetDir, task.SourceName)
						finalTargetName = uniqueName
						targetPath = joinPath(task.TargetFs.Kind(), finalTargetDir, finalTargetName)
						e.log("WARNING", fmt.Sprintf("NCommander: '%s' hedefte mevcut ancak MD5 hash farklı! Güvenlik için numaralandırılıyor -> '%s'", task.SourceName, finalTargetName))
					}
				} else if task.ModTime == nil || targetEntry.ModifiedUtc == nil {
					e.log("INFO", fmt.Sprintf("NCommander: '%s' hedefte mevcut ve boyutu aynı (%s), aktarım atlandı.", task.SourceName, FormatSizeDisplay(task.Size, false)))
					e.processedBytes.Add(task.Size)
					e.deleteSourceIfMove(ctx, task, "Akıllı Atla: Boyut Aynı")
					return nil
				}
			} else {
				// Different size: Auto-number to prevent collision and preserve both files on Windows/target
				uniqueName := e.generateUniqueName(ctx, task.TargetFs, finalTargetDir, task.SourceName)
				finalTargetName = uniqueName
				targetPath = joinPath(task.TargetFs.Kind(), finalTargetDir, finalTargetName)
				e.log("WARNING", fmt.Sprintf("NCommander: '%s' hedefte farklı boyutta mevcut (%s vs %s). Windows ortamında çakışmaması için numaralandırılıyor -> '%s'",
					task.SourceName, FormatSizeDisplay(task.Size, false), FormatSizeDisplay(targetEntry.Size, false), finalTargetName))
			}

		case ConflictNewerOnly:
			// Newer Only: Overwrite only if source is newer than target
			if task.ModTime != nil && targetEntry.ModifiedUtc != nil {
				if !task.ModTime.After(targetEntry.ModifiedUtc.Add(2 * time.Second)) {
					e.log("INFO", fmt.Sprintf("NCommander: '%s' hedef dosya güncel veya daha yeni, aktarım atlandı.", task.SourceName))
					e.processedBytes.Add(task.Size)
					e.deleteSourceIfMove(ctx, task, "Hedef Güncel")
					return nil
				}
			}

		case ConflictMD5Verify:
			// MD5 Verify: Check exact content MD5 hash
			if targetEntry.Size == task.Size {
				srcMD5, srcErr := e.getFileMD5(ctx, task.SourceFs, task.SourcePath, nil)
				tgtMD5, tgtErr := e.getFileMD5(ctx, task.TargetFs, targetPath, targetEntry)
				if srcErr == nil && tgtErr == nil && srcMD5 != "" && tgtMD5 != "" && strings.EqualFold(srcMD5, tgtMD5) {
					e.log("INFO", fmt.Sprintf("NCommander: '%s' hedefte doğrulandı (MD5 hash eşleşti), aktarım atlandı.", task.SourceName))
					e.processedBytes.Add(task.Size)
					e.deleteSourceIfMove(ctx, task, "MD5 Doğrulandı")
					return nil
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

	opLabel := "Kopyalama"
	if task.Op == OpMove {
		opLabel = "Taşıma"
	}
	sizeStr := FormatSizeDisplay(task.Size, false)
	e.log("INFO", fmt.Sprintf("[Worker #%d] 🚀 %s başladı: '%s' (%s)", workerID, opLabel, task.SourceName, sizeStr))
	startTime := time.Now()

	// ⚡ HIGH PERFORMANCE: Google Drive ➔ Google Drive Server-Side Cloud Acceleration (0 KB Internet Usage)
	if task.SourceFs.Kind() == SourceGDrive && task.TargetFs.Kind() == SourceGDrive {
		srcGDrive, okSrc := task.SourceFs.(*GDriveFileSource)
		tgtGDrive, okTgt := task.TargetFs.(*GDriveFileSource)
		if okSrc && okTgt {
			var cloudErr error
			isSameAccount := (srcGDrive == tgtGDrive) || (srcGDrive.AccountID() == tgtGDrive.AccountID())
			if isSameAccount {
				if task.Op == OpMove {
					e.log("INFO", fmt.Sprintf("[Worker #%d] ⚡ [Drive Cloud Server-Side] Taşıma yapılıyor (0 KB İnternet): '%s' ➔ '%s'", workerID, task.SourceName, finalTargetDir))
					_, cloudErr = srcGDrive.ServerSideMove(ctx, task.SourcePath, finalTargetDir, finalTargetName)
				} else {
					e.log("INFO", fmt.Sprintf("[Worker #%d] ⚡ [Drive Cloud Server-Side] Kopyalama yapılıyor (0 KB İnternet): '%s' ➔ '%s'", workerID, task.SourceName, finalTargetDir))
					_, cloudErr = srcGDrive.ServerSideCopy(ctx, task.SourcePath, finalTargetDir, finalTargetName)
				}
			} else {
				// 🚀 Cross-Account Transfer: Yöntem A (Bulut İçi Paylaşım Köprüsü - 0 KB İnternet)
				tgtEmail := tgtGDrive.Email()
				if tgtEmail == "" {
					tgtEmail = "Hedef Hesap"
				}
				if task.Op == OpMove {
					e.log("INFO", fmt.Sprintf("[Worker #%d] 🚀 [Hesaplar Arası Bulut MOVE (Yöntem A)] '%s' ➔ %s (%s)", workerID, task.SourceName, tgtEmail, finalTargetDir))
					_, cloudErr = srcGDrive.CrossAccountServerSideMove(ctx, tgtGDrive, task.SourcePath, finalTargetDir, finalTargetName, true)
				} else {
					e.log("INFO", fmt.Sprintf("[Worker #%d] 🚀 [Hesaplar Arası Bulut COPY (Yöntem A)] '%s' ➔ %s (%s)", workerID, task.SourceName, tgtEmail, finalTargetDir))
					_, cloudErr = srcGDrive.CrossAccountServerSideCopy(ctx, tgtGDrive, task.SourcePath, finalTargetDir, finalTargetName)
				}
			}

			if cloudErr == nil {
				e.processedBytes.Add(task.Size)
				e.emitProgressThrottled(true)
				duration := time.Since(startTime).Round(time.Millisecond)
				e.log("INFO", fmt.Sprintf("[Worker #%d] ✅ [Drive Bulut Aktarımı] %s tamamlandı: '%s' (%s - Süre: %v)",
					workerID, opLabel, finalTargetName, sizeStr, duration))
				return nil
			}
			e.log("WARNING", fmt.Sprintf("[Worker #%d] Bulut içi aktarım başarısız veya kısıtlı (%v). Yöntem B (RAM Streaming) akışına geçiliyor...", workerID, cloudErr))
		}
	}

	// ⚡ HIGH PERFORMANCE: FTP ➔ FTP FXP Server-to-Server Direct Transfer (0 KB Internet Usage)
	if task.SourceFs.Kind() == SourceFTP && task.TargetFs.Kind() == SourceFTP {
		srcFtp, okSrc := task.SourceFs.(*FTPFileSource)
		tgtFtp, okTgt := task.TargetFs.(*FTPFileSource)
		if okSrc && okTgt {
			e.log("INFO", fmt.Sprintf("[Worker #%d] ⚡ [FXP Doğrudan Sunucu Transferi Deneniyor] '%s' ➔ '%s' (0 KB İnternet)...", workerID, task.SourceName, finalTargetDir))
			fxpErr := TryFXPTransfer(ctx, srcFtp.GetProfile(), task.SourcePath, tgtFtp.GetProfile(), targetPath, task.Size)
			if fxpErr == nil {
				e.processedBytes.Add(task.Size)
				e.emitProgressThrottled(true)
				duration := time.Since(startTime).Round(time.Millisecond)
				e.log("INFO", fmt.Sprintf("[Worker #%d] ✅ [FXP Sunucular Arası Aktarım] %s tamamlandı: '%s' (%s - Süre: %v)",
					workerID, opLabel, finalTargetName, sizeStr, duration))

				// If Move operation, delete source file
				if task.Op == OpMove && !e.stopRequested.Load() && (ctx == nil || ctx.Err() == nil) {
					if delErr := task.SourceFs.Delete(ctx, task.SourcePath); delErr != nil {
						e.log("WARNING", fmt.Sprintf("NCommander kaynak silinemedi (%s): %v", task.SourcePath, delErr))
					} else {
						e.log("INFO", fmt.Sprintf("NCommander: Kaynak dosya silindi -> '%s'", task.SourcePath))
					}
				}
				return nil
			}
			e.log("INFO", fmt.Sprintf("[Worker #%d] ℹ️ Sunucu FXP kısıtlaması nedeniyle (%v) güvenli tamponlu aktarıma geçiliyor...", workerID, fxpErr))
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

	// Stream copy from source to target
	err := e.streamCopyFile(ctx, task.SourceFs, task.SourcePath, task.TargetFs, targetPath, task.Size, task.ModTime, reportProgress)
	if err != nil {
		if (ctx != nil && ctx.Err() != nil) || e.stopRequested.Load() {
			e.log("WARNING", fmt.Sprintf("[Worker #%d] 🛑 %s durduruldu: '%s'", workerID, opLabel, task.SourceName))
		}
		return err
	}

	// Ensure accurate remainder
	remainder := task.Size - taskTransferred.Load()
	if remainder > 0 {
		e.processedBytes.Add(remainder)
	}

	duration := time.Since(startTime).Round(time.Millisecond)
	e.log("INFO", fmt.Sprintf("[Worker #%d] ✅ %s tamamlandı: '%s' (Süre: %v)", workerID, opLabel, finalTargetName, duration))

	// If Move operation, delete source file
	if task.Op == OpMove && !e.stopRequested.Load() && (ctx == nil || ctx.Err() == nil) {
		if delErr := task.SourceFs.Delete(ctx, task.SourcePath); delErr != nil {
			e.log("WARNING", fmt.Sprintf("NCommander kaynak silinemedi (%s): %v", task.SourcePath, delErr))
		} else {
			e.log("INFO", fmt.Sprintf("NCommander: Kaynak dosya silindi -> '%s'", task.SourcePath))
		}
	}

	return nil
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
) error {
	// 1. Direct optimization: Local -> Remote (e.g. Local -> GDrive, Local -> FTP, Local -> SFTP)
	if sourceFs.Kind() == SourceLocal {
		localFile, err := os.Open(sourcePath)
		if err == nil {
			defer localFile.Close()
			var r io.Reader = localFile
			if e.RateLimiter != nil {
				r = gdrive.NewRateLimitedReader(ctx, localFile, e.RateLimiter)
			}
			return targetFs.Upload(ctx, r, targetPath, size, modTime, onProgress)
		}
	}

	// 2. Direct optimization: Remote -> Local (e.g. GDrive -> Local, FTP -> Local, SFTP -> Local)
	if targetFs.Kind() == SourceLocal {
		dir := filepath.Dir(targetPath)
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
		localFile, err := os.Create(targetPath)
		if err != nil {
			return err
		}
		defer localFile.Close()

		var w io.Writer = localFile
		err = sourceFs.Download(ctx, sourcePath, w, onProgress)
		if err != nil {
			_ = os.Remove(targetPath)
			return err
		}
		if modTime != nil {
			_ = os.Chtimes(targetPath, *modTime, *modTime)
		}
		return nil
	}

	// 3. Remote -> Remote (e.g. FTP -> GDrive, SFTP -> GDrive, GDrive -> FTP, GDrive -> SFTP, FTP -> SFTP)
	return e.spoolCopyRemoteToRemote(ctx, sourceFs, sourcePath, targetFs, targetPath, size, modTime, onProgress)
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

	err = sourceFs.Download(ctx, sourcePath, spoolFile, downloadProgress)
	if err != nil {
		return fmt.Errorf("kaynaktan indirme hatası: %w", err)
	}

	if e.checkPauseAndStop(ctx) {
		return ctx.Err()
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
