package gdrive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"

	"gdrive_mirror_wails/pkg/i18n"
)

type UploadEngine struct {
	srv            *drive.Service
	mu             sync.Mutex
	isRunning      atomic.Bool
	isPaused       atomic.Bool
	stopRequested  atomic.Bool
	processedCount atomic.Int64
	totalTasks     atomic.Int64
	processedBytes atomic.Int64
	totalBytes     atomic.Int64

	activeCancel context.CancelFunc
	activeFiles  sync.Map // map[int]string -> workerId: filePath

	rootDriveFolderID string
	conflictMode      string
	folderCache       map[string]string // Cache for relativePath -> driveFolderID
	RateLimiter       *RateLimiter

	lastEmitTime time.Time
	lastLogTime  time.Time

	// WP1: per-run permanent-error tracking (see JobHalter).
	halter atomic.Pointer[JobHalter]
	halted atomic.Bool

	// WP3: adaptive concurrency ("auto" mode); promotes SetConcurrencyMode,
	// SetAIMDTuning and ConcurrencyStats.
	engineConcurrency

	// WP4: per-account daily upload counter (shared with NCommander; nil =
	// not counted) and the quota state of the current run (soft limit + free
	// space guard).
	quotaTracker atomic.Pointer[DailyUploadTracker]
	runQuota     atomic.Pointer[RunQuota]
	noSpaceGuard atomic.Bool // config "storage_space_guard" off

	Logger       func(level string, msg string)
	EventEmitter func(event string, data interface{})
}

type UploadTask struct {
	LocalPath          string
	FileName           string
	RelativeFolderPath string
	LocalSize          int64
	LocalMtime         time.Time
}

type readDirResult struct {
	entries []os.DirEntry
	err     error
}

func readDirWithTimeout(path string, timeout time.Duration) ([]os.DirEntry, error) {
	ch := make(chan readDirResult, 1)
	go func() {
		entries, err := os.ReadDir(path)
		ch <- readDirResult{entries: entries, err: err}
	}()

	select {
	case res := <-ch:
		return res.entries, res.err
	case <-time.After(timeout):
		return nil, fmt.Errorf("Windows dosya kilidi nedeniyle klasör okuma zaman aşımına uğradı (1.5 sn)")
	}
}

func NewUploadEngine(srv *drive.Service, logger func(string, string), eventEmitter func(string, interface{})) *UploadEngine {
	return &UploadEngine{
		srv:          srv,
		Logger:       logger,
		EventEmitter: eventEmitter,
		folderCache:  make(map[string]string),
	}
}

// UpdateService swaps the Drive service used by the engine. It is rejected
// (ErrEngineRunning) while an upload is running and the service then stays
// unchanged. The folder cache belongs to the previous account, so it is reset.
func (u *UploadEngine) UpdateService(srv *drive.Service) error {
	if srv == nil {
		return errors.New("Google Drive servisi nil olamaz")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.isRunning.Load() {
		return ErrEngineRunning
	}
	if u.srv != srv {
		u.folderCache = make(map[string]string)
	}
	u.srv = srv
	return nil
}

// service returns the current Drive service under the engine lock. Code that
// already holds u.mu (getOrCreateDriveFolderID) reads u.srv directly.
func (u *UploadEngine) service() *drive.Service {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.srv
}

// SetDailyUploadTracker attaches the per-account daily upload counter (WP4).
// The upload tab writes with the App's default Drive service: it counts under
// the empty account, which the tracker resolves to the default account.
func (u *UploadEngine) SetDailyUploadTracker(t *DailyUploadTracker) {
	u.quotaTracker.Store(t)
}

// SetStorageSpaceGuard turns the free space guard on or off (config
// "storage_space_guard", default on).
func (u *UploadEngine) SetStorageSpaceGuard(on bool) { u.noSpaceGuard.Store(!on) }

// beginRunQuota installs the quota state of a new run (WP4). The free space
// guard is off for a Shared Drive target folder and when the setting is off.
func (u *UploadEngine) beginRunQuota(rootFolderID string) {
	srv := u.service()
	var guard *StorageSpaceGuard
	if !u.noSpaceGuard.Load() {
		query := SharedDriveAwareQuota(func(ctx context.Context) (bool, error) {
			return FolderInSharedDrive(ctx, srv, rootFolderID)
		}, func(ctx context.Context) (int64, int64, error) {
			return DriveStorageQuota(ctx, srv)
		}, u.log)
		guard = NewStorageSpaceGuard(query, nil)
		guard.SetLogger(u.log)
	}
	u.runQuota.Store(NewRunQuota("", u.quotaTracker.Load(), guard, nil))
}

func (u *UploadEngine) IsRunning() bool {
	return u.isRunning.Load()
}

func (u *UploadEngine) IsPaused() bool {
	return u.isPaused.Load()
}

func (u *UploadEngine) Pause() {
	if u.isRunning.Load() {
		u.isPaused.Store(true)
		u.log("INFO", i18n.T("log_upload_001", "Yükleme işlemi duraklatıldı."))
	}
}

func (u *UploadEngine) Resume() {
	if u.isRunning.Load() {
		u.isPaused.Store(false)
		u.log("INFO", i18n.T("log_upload_002", "Yükleme işlemi devam ettiriliyor."))
	}
}

func (u *UploadEngine) Stop() {
	if u.isRunning.Load() {
		u.stopRequested.Store(true)
		u.isPaused.Store(false)

		u.mu.Lock()
		if u.activeCancel != nil {
			u.activeCancel()
		}
		u.mu.Unlock()

		var activeList []string
		u.activeFiles.Range(func(k, v interface{}) bool {
			if s, ok := v.(string); ok && s != "" {
				activeList = append(activeList, fmt.Sprintf("[Worker #%v: %s]", k, filepath.Base(s)))
			}
			return true
		})

		if len(activeList) > 0 {
			u.log("WARNING", i18n.Tf("log_sync_004", "Durdurma isteği: Kalan aktif iş parçacıkları sonlandırılıyor: %s", strings.Join(activeList, ", ")))
		} else {
			u.log("INFO", i18n.T("log_upload_003", "Durdurma isteği gönderildi. Yükleme iş parçacıkları sonlandırılıyor..."))
		}
	}
}

// checkPauseAndStop blocks while isPaused is true, and returns true immediately if stopRequested is set.
// It also returns true once the run is halted by a permanent error (WP1).
func (u *UploadEngine) checkPauseAndStop() bool {
	for u.isPaused.Load() && !u.stopRequested.Load() && !u.halted.Load() {
		time.Sleep(100 * time.Millisecond)
	}
	return u.stopRequested.Load() || u.halted.Load()
}

// observeFailure records a failed Drive call; on a halting failure it logs
// the reason once. Workers then stop taking new tasks (checkPauseAndStop).
func (u *UploadEngine) observeFailure(err error) {
	u.noteFailure(err) // WP3
	if info, halt := observeRunFailure(&u.halter, &u.halted, err); halt {
		u.log("ERROR", i18n.Tf("log_upload_004", "Yükleme işlemi kalıcı bir hata nedeniyle durduruldu [%s/%s]: %v. Kalan dosyalar başlatılmayacak (başarısız sayılmaz).", info.Class, info.Reason, err))
	}
}

func (u *UploadEngine) finishEvent() SyncFinishEvent {
	code, key := runHaltFields(&u.halter)
	return SyncFinishEvent{
		Processed:      u.processedCount.Load(),
		Total:          u.totalTasks.Load(),
		ProcessedBytes: u.processedBytes.Load(),
		TotalBytes:     u.totalBytes.Load(),
		Stopped:        u.stopRequested.Load(),
		HaltCode:       code,
		HaltMessageKey: key,
	}
}

func (u *UploadEngine) log(level string, msg string) {
	if u.Logger != nil {
		u.Logger(level, msg)
	}
}

func (u *UploadEngine) emit(event string, data interface{}) {
	if u.EventEmitter != nil {
		if event == "upload:progress" {
			u.addProgressFields(data) // WP3: auto mode only
		}
		u.EventEmitter(event, data)
	}
}

func (u *UploadEngine) StartUpload(ctx context.Context, localPaths []string, rootTargetDriveFolderID string, customSelections map[string]map[string]bool, conflictMode string, workerCount int, maxSpeedMBps int) {
	if u.isRunning.Swap(true) {
		u.log("WARNING", i18n.T("log_upload_005", "Yükleme işlemi zaten çalışıyor."))
		return
	}
	beginRunHalter(&u.halter, &u.halted)
	u.beginRunQuota(rootTargetDriveFolderID)

	u.isPaused.Store(false)
	u.stopRequested.Store(false)
	u.processedCount.Store(0)
	u.totalTasks.Store(0)
	u.processedBytes.Store(0)
	u.totalBytes.Store(0)

	if rootTargetDriveFolderID == "" {
		rootTargetDriveFolderID = "root"
	}

	var targetBps int64
	if maxSpeedMBps > 0 {
		targetBps = int64(maxSpeedMBps) * 1024 * 1024
	}
	if u.RateLimiter == nil {
		u.RateLimiter = NewRateLimiter(targetBps)
	} else {
		u.RateLimiter.SetBytesPerSec(targetBps)
	}

	cancelCtx, cancel := context.WithCancel(ctx)
	u.mu.Lock()
	u.activeCancel = cancel
	u.rootDriveFolderID = rootTargetDriveFolderID
	u.conflictMode = conflictMode
	if u.folderCache == nil || u.folderCache[""] != rootTargetDriveFolderID {
		u.folderCache = make(map[string]string)
		u.folderCache[""] = rootTargetDriveFolderID
	}
	u.lastEmitTime = time.Time{}
	u.lastLogTime = time.Time{}
	u.mu.Unlock()

	go func() {
		defer func() {
			u.mu.Lock()
			if u.activeCancel != nil {
				u.activeCancel = nil
			}
			u.mu.Unlock()
			cancel()
			u.isRunning.Store(false)
			u.isPaused.Store(false)
			u.emit("upload:finished", u.finishEvent())
		}()

		workerCount = clampWorkerCount(workerCount)
		gate, endGate := u.beginRun(workerCount, ThrottleForService(u.service()), u.log, "Yükleme")
		defer endGate()
		// WP10: run summary (Drive requests / rate limits / waits) at the end.
		defer BeginRunStats(ThrottleForService(u.service()), u.log, "Yükleme")()

		speedLog := "Sınırsız"
		if maxSpeedMBps > 0 {
			speedLog = fmt.Sprintf("%d MB/s", maxSpeedMBps)
		}
		u.log("INFO", i18n.Tf("log_upload_006", "Yükleme işlemi başlatılıyor (Paralel Worker: %d, Hız Limiti: %s, Hedef Drive ID: %s)...", workerCount, speedLog, rootTargetDriveFolderID))
		u.emit("upload:start", map[string]interface{}{
			"total":       0,
			"total_bytes": 0,
		})

		taskChan := make(chan UploadTask, 5000)
		var wg sync.WaitGroup

		// Start Worker Pool IMMEDIATELY so workers actively consume taskChan in parallel with scanning!
		for i := 1; i <= workerCount; i++ {
			wg.Add(1)
			go func(workerID int) {
				defer wg.Done()
				u.log("DEBUG", i18n.Tf("log_upload_007", "[Upload Worker #%d] Yükleme iş parçacığı başlatıldı.", workerID))
				for task := range taskChan {
					if u.halted.Load() {
						continue // halted: drain without processing so the scanner never blocks
					}
					if u.checkPauseAndStop() || cancelCtx.Err() != nil {
						return // Exit worker thread immediately on Stop request
					}
					// WP2: do not start a new file while the account is paused by
					// a rate limit (shared Retry-After of the account throttle).
					if WaitForService(cancelCtx, u.service()) != nil {
						return
					}
					// WP3: auto mode admits only gate.Limit() files at once
					// (nil gate in fixed mode: no-op).
					if gate.Acquire(cancelCtx) != nil {
						return
					}
					u.processUploadTask(cancelCtx, workerID, task)
					gate.Release()
				}
				u.log("DEBUG", i18n.Tf("log_upload_008", "[Upload Worker #%d] Yükleme iş parçacığı tamamlandı.", workerID))
			}(i)
		}

		visitedPaths := make(map[string]bool)

		// Traverse local paths fast in parallel with worker pool
		for i, localPath := range localPaths {
			if u.checkPauseAndStop() || cancelCtx.Err() != nil {
				u.log("WARNING", i18n.T("log_upload_009", "Durdurma isteği üzerine yerel dosya taraması sonlandırıldı."))
				break
			}
			u.log("INFO", i18n.Tf("log_upload_010", "Yerel klasör/dosya [%d/%d] taranıyor -> '%s'", i+1, len(localPaths), localPath))
			u.traverseLocalPath(cancelCtx, localPath, customSelections, visitedPaths, taskChan)
		}

		close(taskChan)
		wg.Wait()

		totalCount := u.totalTasks.Load()

		if code, _ := runHaltFields(&u.halter); code != "" && !u.stopRequested.Load() {
			u.log("WARNING", i18n.Tf("log_upload_011", "Yükleme işlemi kalıcı hata (%s) nedeniyle durdu. Toplam %d / %d dosya işlendi; kalanlar başlatılmadı.", code, u.processedCount.Load(), totalCount))
		} else if u.stopRequested.Load() || cancelCtx.Err() != nil {
			u.log("INFO", i18n.Tf("log_upload_012", "Yükleme işlemi kullanıcı tarafından durduruldu. Toplam %d / %d dosya işlendi.", u.processedCount.Load(), totalCount))
		} else {
			u.log("INFO", i18n.Tf("log_upload_013", "Yükleme işlemi tüm detaylarıyla tamamlandı. Toplam %d / %d dosya işlendi.", u.processedCount.Load(), totalCount))
		}
	}()
}

// StartUploadExplicitTasks streams and uploads an explicit pre-filtered list of tasks directly without local directory re-scanning.
// This is used for precise synchronization from Compare & Diff results or explicit batch queues.
func (u *UploadEngine) StartUploadExplicitTasks(ctx context.Context, tasks []UploadTask, rootTargetDriveFolderID string, conflictMode string, workerCount int, maxSpeedMBps int) {
	if u.isRunning.Swap(true) {
		u.log("WARNING", i18n.T("log_upload_005", "Yükleme işlemi zaten çalışıyor."))
		return
	}
	beginRunHalter(&u.halter, &u.halted)
	u.beginRunQuota(rootTargetDriveFolderID)

	u.isPaused.Store(false)
	u.stopRequested.Store(false)
	u.processedCount.Store(0)
	u.totalTasks.Store(int64(len(tasks)))
	u.processedBytes.Store(0)

	var totalBytes int64
	for _, t := range tasks {
		totalBytes += t.LocalSize
	}
	u.totalBytes.Store(totalBytes)

	if rootTargetDriveFolderID == "" {
		rootTargetDriveFolderID = "root"
	}

	var targetBps int64
	if maxSpeedMBps > 0 {
		targetBps = int64(maxSpeedMBps) * 1024 * 1024
	}
	if u.RateLimiter == nil {
		u.RateLimiter = NewRateLimiter(targetBps)
	} else {
		u.RateLimiter.SetBytesPerSec(targetBps)
	}

	cancelCtx, cancel := context.WithCancel(ctx)
	u.mu.Lock()
	u.activeCancel = cancel
	u.rootDriveFolderID = rootTargetDriveFolderID
	u.conflictMode = conflictMode
	if u.folderCache == nil || u.folderCache[""] != rootTargetDriveFolderID {
		u.folderCache = make(map[string]string)
		u.folderCache[""] = rootTargetDriveFolderID
	}
	u.lastEmitTime = time.Time{}
	u.lastLogTime = time.Time{}
	u.mu.Unlock()

	go func() {
		defer func() {
			u.mu.Lock()
			if u.activeCancel != nil {
				u.activeCancel = nil
			}
			u.mu.Unlock()
			cancel()
			u.isRunning.Store(false)
			u.isPaused.Store(false)
			u.emit("upload:finished", u.finishEvent())
		}()

		workerCount = clampWorkerCount(workerCount)
		gate, endGate := u.beginRun(workerCount, ThrottleForService(u.service()), u.log, "Yükleme")
		defer endGate()
		// WP10: run summary (Drive requests / rate limits / waits) at the end.
		defer BeginRunStats(ThrottleForService(u.service()), u.log, "Yükleme")()

		speedLog := "Sınırsız"
		if maxSpeedMBps > 0 {
			speedLog = fmt.Sprintf("%d MB/s", maxSpeedMBps)
		}
		u.log("INFO", i18n.Tf("log_upload_014", "Doğrudan fark yükleme işlemi başlatılıyor (%d dosya, Paralel Worker: %d, Hız Limiti: %s, Hedef Drive ID: %s)...", len(tasks), workerCount, speedLog, rootTargetDriveFolderID))
		u.emit("upload:start", map[string]interface{}{
			"total":       len(tasks),
			"total_bytes": totalBytes,
		})

		taskChan := make(chan UploadTask, 5000)
		var wg sync.WaitGroup

		for i := 1; i <= workerCount; i++ {
			wg.Add(1)
			go func(workerID int) {
				defer wg.Done()
				u.log("DEBUG", i18n.Tf("log_upload_007", "[Upload Worker #%d] Yükleme iş parçacığı başlatıldı.", workerID))
				for task := range taskChan {
					if u.halted.Load() {
						continue // halted: drain without processing so the scanner never blocks
					}
					if u.checkPauseAndStop() || cancelCtx.Err() != nil {
						return
					}
					// WP2: do not start a new file while the account is paused by
					// a rate limit (shared Retry-After of the account throttle).
					if WaitForService(cancelCtx, u.service()) != nil {
						return
					}
					// WP3: auto mode admits only gate.Limit() files at once
					// (nil gate in fixed mode: no-op).
					if gate.Acquire(cancelCtx) != nil {
						return
					}
					u.processUploadTask(cancelCtx, workerID, task)
					gate.Release()
				}
				u.log("DEBUG", i18n.Tf("log_upload_008", "[Upload Worker #%d] Yükleme iş parçacığı tamamlandı.", workerID))
			}(i)
		}

		// Enqueue explicit tasks directly
		for _, task := range tasks {
			if u.checkPauseAndStop() || cancelCtx.Err() != nil {
				u.log("WARNING", i18n.T("log_upload_015", "Durdurma isteği üzerine görev kuyruğa alımı sonlandırıldı."))
				break
			}
			taskChan <- task
		}

		close(taskChan)
		wg.Wait()

		totalCount := u.totalTasks.Load()
		if code, _ := runHaltFields(&u.halter); code != "" && !u.stopRequested.Load() {
			u.log("WARNING", i18n.Tf("log_upload_011", "Yükleme işlemi kalıcı hata (%s) nedeniyle durdu. Toplam %d / %d dosya işlendi; kalanlar başlatılmadı.", code, u.processedCount.Load(), totalCount))
		} else if u.stopRequested.Load() || cancelCtx.Err() != nil {
			u.log("INFO", i18n.Tf("log_upload_012", "Yükleme işlemi kullanıcı tarafından durduruldu. Toplam %d / %d dosya işlendi.", u.processedCount.Load(), totalCount))
		} else {
			u.log("INFO", i18n.Tf("log_upload_016", "Fark yükleme işlemi başarıyla tamamlandı. Toplam %d / %d dosya işlendi.", u.processedCount.Load(), totalCount))
		}
	}()
}

func (u *UploadEngine) isPathSelected(path string, isDir bool, selectionMap map[string]bool, rootLocalPath string) (bool, bool) {
	if selectionMap == nil || len(selectionMap) == 0 {
		return true, false
	}

	normPath := filepath.Clean(path)
	normRoot := filepath.Clean(rootLocalPath)

	lookup := func(p string) (bool, bool) {
		for k, v := range selectionMap {
			if strings.EqualFold(filepath.Clean(k), filepath.Clean(p)) {
				return v, true
			}
		}
		return false, false
	}

	// 1. Direct match in selection map
	if selected, found := lookup(normPath); found {
		if isDir {
			if selected {
				return true, false
			}
			// Directory marked false (partial or unchecked) -> check if any child is selected true
			normPrefix := normPath + string(filepath.Separator)
			hasSelectedChild := false
			for k, v := range selectionMap {
				if v && strings.HasPrefix(strings.ToLower(filepath.Clean(k)), strings.ToLower(normPrefix)) {
					hasSelectedChild = true
					break
				}
			}
			if hasSelectedChild {
				return true, false // Continue into folder
			}
			return false, true // Skip whole directory
		}
		return selected, false
	}

	// 2. Not directly in map -> find closest configured parent directory
	curr := filepath.Dir(normPath)
	for len(curr) >= len(normRoot) {
		if parentSel, found := lookup(curr); found {
			if !parentSel {
				// Closest ancestor is false (partial or unchecked).
				if isDir {
					normPrefix := normPath + string(filepath.Separator)
					hasSelectedChild := false
					for k, v := range selectionMap {
						if v && strings.HasPrefix(strings.ToLower(filepath.Clean(k)), strings.ToLower(normPrefix)) {
							hasSelectedChild = true
							break
						}
					}
					if hasSelectedChild {
						return true, false
					}
					return false, true
				}
				return false, false
			}
			return true, false
		}
		if curr == filepath.Dir(curr) || strings.EqualFold(curr, normRoot) {
			break
		}
		curr = filepath.Dir(curr)
	}

	return true, false
}

func (u *UploadEngine) traverseLocalPath(ctx context.Context, localPath string, customSelections map[string]map[string]bool, visitedPaths map[string]bool, taskChan chan<- UploadTask) {
	if u.checkPauseAndStop() {
		return
	}

	info, err := os.Lstat(localPath)
	if err != nil {
		u.log("ERROR", i18n.Tf("log_upload_017", "Yerel yol okunamadı ('%s'): %v", localPath, err))
		return
	}

	var selectionMap map[string]bool
	if customSelections != nil {
		selectionMap = customSelections[localPath]
	}

	if !info.IsDir() {
		shouldProcess, _ := u.isPathSelected(localPath, false, selectionMap, localPath)
		if !shouldProcess {
			u.log("INFO", i18n.Tf("log_upload_018", "Seçim dışı bırakıldığı için atlandı: '%s'", localPath))
			return
		}
		u.totalBytes.Add(info.Size())
		u.totalTasks.Add(1)
		taskChan <- UploadTask{
			LocalPath:          localPath,
			FileName:           info.Name(),
			RelativeFolderPath: "",
			LocalSize:          info.Size(),
			LocalMtime:         info.ModTime(),
		}
		return
	}

	baseDir := filepath.Dir(localPath)

	// Process root directory itself
	shouldProcessRoot, _ := u.isPathSelected(localPath, true, selectionMap, localPath)
	if shouldProcessRoot {
		u.scanDirectoryResilient(ctx, localPath, baseDir, localPath, selectionMap, visitedPaths, taskChan)
	}
}

func (u *UploadEngine) scanDirectoryResilient(ctx context.Context, currentDir string, baseDir string, rootLocalPath string, selectionMap map[string]bool, visitedPaths map[string]bool, taskChan chan<- UploadTask) {
	if u.checkPauseAndStop() {
		return
	}

	normDir := strings.ToLower(filepath.Clean(currentDir))
	if visitedPaths[normDir] {
		u.log("WARNING", i18n.Tf("log_upload_019", "Döngüsel klasör bağı/Junction tespit edildi, atlanıyor -> '%s'", currentDir))
		return
	}
	visitedPaths[normDir] = true

	// Timeout-guarded os.ReadDir to prevent OS kernel locks from freezing the engine or Stop button
	entries, err := readDirWithTimeout(currentDir, 1500*time.Millisecond)
	if err != nil {
		u.log("WARNING", i18n.Tf("log_upload_020", "Dizin okunamadı veya kilitli, atlanıyor -> '%s': %v", currentDir, err))
		return
	}

	if len(entries) == 0 {
		relPath, relErr := filepath.Rel(baseDir, currentDir)
		if relErr == nil {
			relClean := strings.ReplaceAll(relPath, "\\", "/")
			if _, folderErr := u.getOrCreateDriveFolderID(ctx, u.rootDriveFolderID, relClean); folderErr == nil {
				u.log("INFO", i18n.Tf("log_upload_021", "Boş yerel klasör Drive üzerinde oluşturuldu -> '%s'", relClean))
			}
		}
		return
	}

	for _, entry := range entries {
		if u.checkPauseAndStop() {
			return
		}

		fullPath := filepath.Join(currentDir, entry.Name())

		// Use os.Lstat to strictly inspect Reparse Points (Windows Junctions / Symlinks) without following target!
		lInfo, lErr := os.Lstat(fullPath)
		if lErr != nil {
			u.log("WARNING", i18n.Tf("log_upload_022", "Dosya bilgisi okunamadı, atlanıyor -> '%s': %v", fullPath, lErr))
			continue
		}

		lMode := lInfo.Mode()
		// Instantly skip Symlinks, Junctions, Reparse Points, NamedPipes, Devices
		if lMode&os.ModeSymlink != 0 || lMode&os.ModeDevice != 0 || lMode&os.ModeNamedPipe != 0 || lMode&os.ModeSocket != 0 || lMode&os.ModeIrregular != 0 {
			u.log("INFO", i18n.Tf("log_upload_023", "Sembolik bağ veya Junction (Reparse Point) atlanıyor -> '%s'", fullPath))
			continue
		}

		isDir := lInfo.IsDir()

		// Hierarchical Selection filtering: Check if user selected or excluded this path
		shouldProcess, shouldSkipDir := u.isPathSelected(fullPath, isDir, selectionMap, rootLocalPath)
		if !shouldProcess {
			if isDir {
				if shouldSkipDir {
					u.log("INFO", i18n.Tf("log_upload_024", "Seçim dışı alt klasör atlanıyor -> '%s'", fullPath))
				}
				continue
			}
			u.log("INFO", i18n.Tf("log_upload_025", "Seçim dışı dosya atlanıyor -> '%s'", fullPath))
			continue
		}

		if isDir {
			u.log("INFO", i18n.Tf("log_upload_026", "Yerel klasör taranıyor -> '%s'", fullPath))
			u.emit("upload:scan_progress", map[string]interface{}{
				"current_file":  fullPath,
				"scanned_count": u.totalTasks.Load(),
				"scanned_bytes": u.totalBytes.Load(),
			})
			// Recurse into subdirectory safely
			u.scanDirectoryResilient(ctx, fullPath, baseDir, rootLocalPath, selectionMap, visitedPaths, taskChan)
			continue
		}

		relPath, err := filepath.Rel(baseDir, fullPath)
		if err != nil {
			continue
		}

		parentRelPath := filepath.Dir(relPath)
		parentRelPathClean := strings.ReplaceAll(parentRelPath, "\\", "/")
		if parentRelPathClean == "." {
			parentRelPathClean = ""
		}

		u.totalBytes.Add(lInfo.Size())
		newCount := u.totalTasks.Add(1)

		now := time.Now()
		u.mu.Lock()
		if now.Sub(u.lastEmitTime) > 60*time.Millisecond {
			u.lastEmitTime = now
			u.emit("upload:scan_progress", map[string]interface{}{
				"current_file":  fullPath,
				"scanned_count": newCount,
				"scanned_bytes": u.totalBytes.Load(),
			})
		}

		if now.Sub(u.lastLogTime) > 1200*time.Millisecond {
			u.lastLogTime = now
			u.log("INFO", i18n.Tf("log_upload_027", "Tarama sürdürülüyor... [%d dosya saptandı] -> '%s'", newCount, fullPath))
		}
		u.mu.Unlock()

		taskChan <- UploadTask{
			LocalPath:          fullPath,
			FileName:           entry.Name(),
			RelativeFolderPath: parentRelPathClean,
			LocalSize:          lInfo.Size(),
			LocalMtime:         lInfo.ModTime(),
		}
	}
}

// EnsureDriveFolder ensures that the full relative folder hierarchy exists under rootDriveFolderID on Google Drive.
// It returns the folder ID, or "" if the hierarchy could not be created.
func (u *UploadEngine) EnsureDriveFolder(rootDriveFolderID string, relativeFolderPath string) string {
	if rootDriveFolderID == "" {
		rootDriveFolderID = "root"
	}
	id, err := u.getOrCreateDriveFolderID(context.Background(), rootDriveFolderID, relativeFolderPath)
	if err != nil {
		return ""
	}
	return id
}

func (u *UploadEngine) EmitFinish(processed int64, total int64) {
	u.emit("upload:finished", SyncFinishEvent{
		Processed:      processed,
		Total:          total,
		ProcessedBytes: 0,
		TotalBytes:     0,
		Stopped:        false,
	})
}

// getOrCreateDriveFolderID is strictly mutex-guarded across all workers to prevent duplicate folder creation on Drive.
// On failure it returns an error (callers must not fall back to a parent folder).
func (u *UploadEngine) getOrCreateDriveFolderID(ctx context.Context, rootDriveFolderID string, relativeFolderPath string) (string, error) {
	if relativeFolderPath == "" || relativeFolderPath == "." {
		return rootDriveFolderID, nil
	}

	u.mu.Lock()
	defer u.mu.Unlock()

	if u.folderCache == nil {
		u.folderCache = make(map[string]string)
		u.folderCache[""] = rootDriveFolderID
	}

	parts := strings.Split(relativeFolderPath, "/")
	currentParentID := rootDriveFolderID
	currentPath := ""

	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}

		if currentPath == "" {
			currentPath = part
		} else {
			currentPath = currentPath + "/" + part
		}

		// Check memory cache under mutex
		if cachedID, ok := u.folderCache[currentPath]; ok {
			currentParentID = cachedID
			continue
		}

		// Call getOrCreateSubfolder under mutex lock so ONLY 1 worker creates the folder on Drive!
		// WP6: with strict idempotent creation the account's shared folder
		// resolver is used instead, so NCommander creating the same folder
		// at the same time ends up with the same single folder.
		var driveID string
		var err error
		if StrictIdempotentCreate() {
			driveID, _, err = FolderResolverFor(u.srv).Ensure(ctx, u.srv, currentParentID, strings.TrimSpace(part), EnsureFolderOptions{
				CaseInsensitiveFallback: true,
				Owner:                   fmt.Sprintf("upload:%p", u),
				Logger:                  u.Logger,
			})
		} else {
			driveID, err = getOrCreateSubfolder(ctx, u.srv, currentParentID, part)
		}
		if err != nil {
			if authMsg, ok := describeAuthError(err, currentPath); ok {
				u.log("ERROR", i18n.Tf("log_upload_028", "Drive üzerinde klasör oluşturulamadı: %s: %v", authMsg, err))
			} else {
				u.log("ERROR", i18n.Tf("log_upload_029", "Drive üzerinde klasör oluşturulamadı ('%s'): %v", part, err))
			}
			return "", fmt.Errorf("Drive klasörü oluşturulamadı ('%s'): %w", currentPath, err)
		}

		u.log("DEBUG", i18n.Tf("log_upload_030", "Drive klasörü hazır -> '%s' (ID: %s)", currentPath, driveID))
		u.folderCache[currentPath] = driveID
		currentParentID = driveID
	}

	return currentParentID, nil
}

func (u *UploadEngine) processUploadTask(ctx context.Context, workerID int, task UploadTask) {
	if u.checkPauseAndStop() || (ctx != nil && ctx.Err() != nil) {
		return
	}

	u.activeFiles.Store(workerID, task.LocalPath)
	defer u.activeFiles.Delete(workerID)

	startTime := time.Now()
	sizeStr := formatBytes(task.LocalSize)

	currentProcessed := u.processedCount.Load()
	u.emit("upload:progress", map[string]interface{}{
		"processed":       currentProcessed,
		"total":           u.totalTasks.Load(),
		"processed_bytes": u.processedBytes.Load(),
		"total_bytes":     u.totalBytes.Load(),
		"current_file":    task.LocalPath,
	})

	// 1. Resolve Target Drive Folder ID thread-safely (Mutex-guarded across workers to eliminate duplicate Drive folders)
	u.mu.Lock()
	rootID := u.rootDriveFolderID
	u.mu.Unlock()

	if u.checkPauseAndStop() || (ctx != nil && ctx.Err() != nil) {
		return
	}
	targetDriveFolderID, folderErr := u.getOrCreateDriveFolderID(ctx, rootID, task.RelativeFolderPath)
	if folderErr != nil {
		// Never fall back to the parent folder: the file would land in the wrong place.
		u.log("ERROR", i18n.Tf("log_upload_031", "[Upload Worker #%d] ❌ '%s' yüklenemedi, hedef klasör hazırlanamadı: %v", workerID, task.LocalPath, folderErr))
		if ctx == nil || ctx.Err() == nil {
			u.observeFailure(folderErr)
		}
		return
	}

	if u.checkPauseAndStop() || (ctx != nil && ctx.Err() != nil) {
		return
	}

	// 2. Evaluate Conflict Policy for existing file in Drive target folder
	srv := u.service()
	existingFile, err := getExistingDriveFile(ctx, srv, targetDriveFolderID, task.FileName)
	uploadMode := u.conflictMode
	if uploadMode == "" {
		uploadMode = "smart_skip"
	}

	uploadFileName := task.FileName

	if err == nil && existingFile != nil {
		switch uploadMode {
		case "smart_skip":
			if existingFile.Size == task.LocalSize {
				if existingFile.ModifiedTime != "" {
					if driveTime, parseErr := time.Parse(time.RFC3339, existingFile.ModifiedTime); parseErr == nil {
						diffSeconds := task.LocalMtime.Sub(driveTime).Seconds()
						if diffSeconds <= 2 && diffSeconds >= -2 {
							u.log("INFO", i18n.Tf("log_upload_032", "[Upload Worker #%d] '%s' Drive'da birebir güncel (Boyut & Tarih aynı), yükleme atlandı.", workerID, task.LocalPath))
							u.skipTask(task)
							return
						}
					}
				}

				// Dates differ, but sizes match: check MD5 hash
				if existingFile.Md5Checksum != "" {
					if localMD5, md5Err := CalculateFileMD5(task.LocalPath); md5Err == nil {
						if strings.EqualFold(localMD5, existingFile.Md5Checksum) {
							u.log("INFO", i18n.Tf("log_upload_033", "[Upload Worker #%d] '%s' Drive'da mevcut (MD5 hash doğrulandı), yükleme atlandı.", workerID, task.LocalPath))
							u.skipTask(task)
							return
						} else {
							// MD5 differs: Auto-number to prevent overwriting existing file
							uploadFileName = generateKeepBothUploadName(task.FileName)
							existingFile = nil
							u.log("WARNING", i18n.Tf("log_upload_034", "[Upload Worker #%d] '%s' Drive'da mevcut ancak MD5 hash farklı! Numaralandırılarak yükleniyor -> '%s'", workerID, task.LocalPath, uploadFileName))
						}
					}
				}
			}

		case "newer_only":
			if existingFile.ModifiedTime != "" {
				if driveTime, parseErr := time.Parse(time.RFC3339, existingFile.ModifiedTime); parseErr == nil {
					if !task.LocalMtime.After(driveTime) {
						u.log("INFO", i18n.Tf("log_upload_035", "[Upload Worker #%d] '%s' Drive'daki sürüm daha yeni veya aynı tarihte, yükleme atlandı.", workerID, task.LocalPath))
						u.skipTask(task)
						return
					}
				}
			}

		case "always_overwrite":
			// Proceed to update existingFile below

		case "keep_both":
			uploadFileName = generateKeepBothUploadName(task.FileName)
			existingFile = nil // Treat as new file creation with suffix name

		case "md5_verify":
			if existingFile.Size == task.LocalSize && existingFile.Md5Checksum != "" {
				if localMD5, md5Err := CalculateFileMD5(task.LocalPath); md5Err == nil {
					if strings.EqualFold(localMD5, existingFile.Md5Checksum) {
						u.log("INFO", i18n.Tf("log_upload_036", "[Upload Worker #%d] '%s' MD5 dijital parmak izi eşleşti, yükleme atlandı.", workerID, task.LocalPath))
						u.skipTask(task)
						return
					}
				}
			}
		}
	}

	if u.checkPauseAndStop() || (ctx != nil && ctx.Err() != nil) {
		return
	}

	// WP4: stop BEFORE the daily soft limit is passed or the Drive is full
	// (the file is not attempted, so it is not a failure).
	rq := u.runQuota.Load()
	if qerr := rq.Before(ctx, task.LocalSize); qerr != nil {
		if info, halt := observeRunFailure(&u.halter, &u.halted, qerr); halt {
			u.log("WARNING", i18n.Tf("log_upload_037", "Yükleme işlemi duraklatıldı [%s/%s]: %v. Kalan dosyalar başlatılmadı (başarısız sayılmaz).", info.Class, info.Reason, qerr))
		}
		return
	}
	written := false
	defer func() { rq.After(task.LocalSize, written) }()

	// 3. Open local file handle for 0-RAM Streaming Upload
	chunkSize := CalculateOptimalChunkSize(task.LocalSize)
	if chunkSize > 0 {
		u.log("INFO", i18n.Tf("log_upload_038", "[Upload Worker #%d] 🚀 Yükleme başladı (Parçalı): '%s' (%s, Parça: %s) -> Drive",
			workerID, task.LocalPath, sizeStr, formatBytes(int64(chunkSize))))
	} else {
		u.log("INFO", i18n.Tf("log_upload_039", "[Upload Worker #%d] 🚀 Yükleme başladı: '%s' (%s) -> Drive", workerID, task.LocalPath, sizeStr))
	}

	file, err := os.Open(task.LocalPath)
	if err != nil {
		u.log("ERROR", i18n.Tf("log_upload_040", "[Upload Worker #%d] ❌ Yerel dosya açılamadı ('%s'): %v", workerID, task.LocalPath, err))
		return
	}
	defer file.Close()

	rateLimitedFile := NewRateLimitedReader(ctx, file, u.RateLimiter)

	var mediaOptions []googleapi.MediaOption
	var lastChunkReported int64
	var progressUpdater googleapi.ProgressUpdater

	if chunkSize > 0 {
		mediaOptions = append(mediaOptions, googleapi.ChunkSize(chunkSize))
		progressUpdater = func(current, total int64) {
			if u.checkPauseAndStop() || (ctx != nil && ctx.Err() != nil) {
				return
			}
			delta := current - lastChunkReported
			if delta > 0 {
				lastChunkReported = current
				u.processedBytes.Add(delta)
				u.emit("upload:progress", map[string]interface{}{
					"processed":       u.processedCount.Load(),
					"total":           u.totalTasks.Load(),
					"processed_bytes": u.processedBytes.Load(),
					"total_bytes":     u.totalBytes.Load(),
					"current_file":    task.LocalPath,
				})
			}
		}
	}

	driveFile := &drive.File{
		Name:         uploadFileName,
		Parents:      []string{targetDriveFolderID},
		ModifiedTime: task.LocalMtime.Format(time.RFC3339),
	}

	var resFile *drive.File
	if existingFile != nil {
		// Update existing file
		updateCall := srv.Files.Update(existingFile.Id, &drive.File{
			ModifiedTime: task.LocalMtime.Format(time.RFC3339),
		}).Media(rateLimitedFile, mediaOptions...)
		if ctx != nil {
			updateCall = updateCall.Context(ctx)
		}
		if progressUpdater != nil {
			updateCall = updateCall.ProgressUpdater(progressUpdater)
		}
		resFile, err = updateCall.Do()
	} else {
		// Create new file. WP6: with a pre-generated ID (same ID for every
		// retry); the local file is re-read from the start when the
		// operation has to be sent again.
		var res CreateResult
		attempt := 0
		// The local MD5 is only needed when the result must be verified
		// (409 on our ID, or found by name after an uncertain create): a
		// same-named file is adopted only with the same content (WP6 review
		// M2). Computed lazily, at most once.
		var md5Once sync.Once
		var localMD5 string
		res, err = CreateIdempotent(ctx, srv, CreateSpec{
			Kind:     CreateFile,
			ParentID: targetDriveFolderID,
			Name:     uploadFileName,
			Size:     task.LocalSize,
			MD5: func() string {
				md5Once.Do(func() {
					if sum, mErr := CalculateFileMD5(task.LocalPath); mErr == nil {
						localMD5 = sum
					}
				})
				return localMD5
			},
			Logger: u.Logger,
		}, func(callCtx context.Context, id string) (*drive.File, error) {
			attempt++
			body := rateLimitedFile
			if attempt > 1 {
				if _, seekErr := file.Seek(0, io.SeekStart); seekErr != nil {
					return nil, seekErr
				}
				body = NewRateLimitedReader(ctx, file, u.RateLimiter)
			}
			meta := *driveFile
			meta.Id = id
			createCall := srv.Files.Create(&meta).Media(body, mediaOptions...)
			if callCtx != nil {
				createCall = createCall.Context(callCtx)
			}
			if progressUpdater != nil {
				createCall = createCall.ProgressUpdater(progressUpdater)
			}
			return createCall.Do()
		})
		resFile = res.File
		if err == nil && resFile == nil {
			err = fmt.Errorf("Drive yanıtı boş döndü ('%s')", uploadFileName)
		}
	}

	if err != nil {
		if (ctx != nil && ctx.Err() != nil) || u.stopRequested.Load() {
			u.log("WARNING", i18n.Tf("log_upload_041", "[Upload Worker #%d] 🛑 Yükleme durduruldu: '%s'", workerID, task.LocalPath))
			return
		}
		defer u.observeFailure(err)
		if authMsg, ok := describeAuthError(err, task.FileName); ok {
			u.log("ERROR", i18n.Tf("log_upload_042", "[Upload Worker #%d] ❌ Yükleme başarısız: %s ('%s'): %v", workerID, authMsg, task.LocalPath, err))
			return
		}
		u.log("ERROR", i18n.Tf("log_upload_043", "[Upload Worker #%d] ❌ '%s' Drive'a yüklenirken API hatası: %v", workerID, task.LocalPath, err))
		return
	}

	duration := time.Since(startTime).Round(time.Millisecond)
	u.log("INFO", i18n.Tf("log_upload_044", "[Upload Worker #%d] ✅ Yükleme tamamlandı: '%s' (Süre: %v, ID: %s)", workerID, task.LocalPath, duration, resFile.Id))
	written = true // WP4: counted for the daily limit
	observeRunSuccess(&u.halter)
	u.noteSuccess() // WP3
	u.completeTask(task, lastChunkReported)
}

func (u *UploadEngine) completeTask(task UploadTask, alreadyReportedBytes int64) {
	remaining := task.LocalSize - alreadyReportedBytes
	if remaining > 0 {
		u.processedBytes.Add(remaining)
	}
	newCount := u.processedCount.Add(1)
	u.emit("upload:progress", map[string]interface{}{
		"processed":       newCount,
		"total":           u.totalTasks.Load(),
		"processed_bytes": u.processedBytes.Load(),
		"total_bytes":     u.totalBytes.Load(),
		"current_file":    task.LocalPath,
	})
}

func (u *UploadEngine) skipTask(task UploadTask) {
	u.processedBytes.Add(task.LocalSize)
	newCount := u.processedCount.Add(1)
	u.emit("upload:progress", map[string]interface{}{
		"processed":       newCount,
		"total":           u.totalTasks.Load(),
		"processed_bytes": u.processedBytes.Load(),
		"total_bytes":     u.totalBytes.Load(),
		"current_file":    task.LocalPath,
	})
}

// CalculateOptimalChunkSize returns optimal chunk size for resumable upload in multiples of 256KB.
// For files < 8MB, returns 0 (standard single-request upload).
// For 8MB - 100MB, returns 8MB chunks.
// For 100MB+, returns 16MB chunks.
// For 1GB+, returns 32MB chunks.
func CalculateOptimalChunkSize(fileSize int64) int {
	if fileSize < 8*1024*1024 {
		return 0
	}
	if fileSize < 100*1024*1024 {
		return 8 * 1024 * 1024
	}
	if fileSize < 1024*1024*1024 {
		return 16 * 1024 * 1024
	}
	return 32 * 1024 * 1024
}

// CalculateOptimalChunkSizeWithBudget returns optimal chunk size for resumable uploads
// scaled for high throughput and bounded by a 512MB total memory budget across workers.
func CalculateOptimalChunkSizeWithBudget(fileSize int64, workerCount int) int {
	if fileSize < 8*1024*1024 {
		return 0
	}

	var chunk int
	if fileSize < 64*1024*1024 {
		chunk = 8 * 1024 * 1024
	} else if fileSize < 256*1024*1024 {
		chunk = 16 * 1024 * 1024
	} else if fileSize < 1024*1024*1024 {
		chunk = 32 * 1024 * 1024
	} else {
		chunk = 64 * 1024 * 1024
	}

	if workerCount > 0 {
		maxPerWorker := (512 * 1024 * 1024) / workerCount
		maxPerWorker = (maxPerWorker / (256 * 1024)) * (256 * 1024) // 256KB katına yuvarla
		if maxPerWorker < 8*1024*1024 {
			maxPerWorker = 8 * 1024 * 1024
		}
		if chunk > maxPerWorker {
			chunk = maxPerWorker
		}
	}

	return chunk
}

func formatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

func generateKeepBothUploadName(fileName string) string {
	ext := filepath.Ext(fileName)
	base := strings.TrimSuffix(fileName, ext)
	return fmt.Sprintf("%s (1)%s", base, ext)
}

func getOrCreateSubfolder(ctx context.Context, srv *drive.Service, parentID string, folderName string) (string, error) {
	normName := strings.TrimSpace(folderName)
	query := fmt.Sprintf("'%s' in parents and name = '%s' and mimeType = 'application/vnd.google-apps.folder' and trashed = false", parentID, sanitizeQueryParam(normName))

	call := srv.Files.List().Q(query).Fields("files(id, name)").SupportsAllDrives(true).IncludeItemsFromAllDrives(true)
	if ctx != nil {
		call = call.Context(ctx)
	}
	res, err := call.Do()
	if err == nil && len(res.Files) > 0 {
		return res.Files[0].Id, nil
	}

	// Fallback check: List direct child folders of parentID without name filter.
	// This protects against Google Drive search index latency (eventual consistency)
	// when a folder was recently created but not yet indexed by the Q="name='...'" query.
	fallbackCall := srv.Files.List().
		Q(fmt.Sprintf("'%s' in parents and mimeType = 'application/vnd.google-apps.folder' and trashed = false", parentID)).
		Fields("files(id, name)").
		SupportsAllDrives(true).
		IncludeItemsFromAllDrives(true).
		PageSize(1000)
	if ctx != nil {
		fallbackCall = fallbackCall.Context(ctx)
	}
	if fbRes, fbErr := fallbackCall.Do(); fbErr == nil {
		for _, f := range fbRes.Files {
			if strings.EqualFold(strings.TrimSpace(f.Name), normName) {
				return f.Id, nil
			}
		}
	}

	// Create new folder
	folder := &drive.File{
		Name:     normName,
		MimeType: "application/vnd.google-apps.folder",
		Parents:  []string{parentID},
	}

	createCall := srv.Files.Create(folder).Fields("id").SupportsAllDrives(true)
	if ctx != nil {
		createCall = createCall.Context(ctx)
	}
	newFolder, err := createCall.Do()
	if err != nil {
		return "", err
	}

	return newFolder.Id, nil
}

func getExistingDriveFile(ctx context.Context, srv *drive.Service, parentID string, fileName string) (*drive.File, error) {
	query := fmt.Sprintf("'%s' in parents and name = '%s' and mimeType != 'application/vnd.google-apps.folder' and trashed = false", parentID, sanitizeQueryParam(fileName))

	call := srv.Files.List().Q(query).Fields("files(id, name, size, modifiedTime, md5Checksum)").SupportsAllDrives(true).IncludeItemsFromAllDrives(true)
	if ctx != nil {
		call = call.Context(ctx)
	}
	res, err := call.Do()
	if err != nil {
		return nil, err
	}

	if len(res.Files) > 0 {
		return res.Files[0], nil
	}

	return nil, nil
}

func sanitizeQueryParam(name string) string {
	return EscapeDriveQueryLiteral(name)
}

// clampWorkerCount normalizes the parallel worker count: values <= 0 fall back
// to the default (6), values above 32 are capped at 32 (the UI slider maximum).
func clampWorkerCount(n int) int {
	if n <= 0 {
		return 6
	}
	if n > 32 {
		return 32
	}
	return n
}
