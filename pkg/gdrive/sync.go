package gdrive

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/api/drive/v3"

	"gdrive_mirror_wails/pkg/i18n"
)

type FolderTarget struct {
	ID           string `json:"id"`
	RelativePath string `json:"relative_path"`
}

type SyncEngine struct {
	srv            *drive.Service
	mu             sync.Mutex
	isRunning      atomic.Bool
	isPaused       atomic.Bool
	stopRequested  atomic.Bool
	processedCount atomic.Int64
	totalTasks     atomic.Int64
	processedBytes atomic.Int64
	totalBytes     atomic.Int64
	CautionSuffix  string
	ConflictMode   string
	RateLimiter    *RateLimiter

	activeCancel context.CancelFunc
	activeFiles  sync.Map // map[int]string -> workerId: filePath

	// WP1: per-run permanent-error tracking (see JobHalter).
	halter atomic.Pointer[JobHalter]
	halted atomic.Bool

	// WP3: adaptive concurrency ("auto" mode); promotes SetConcurrencyMode,
	// SetAIMDTuning and ConcurrencyStats.
	engineConcurrency

	Logger       func(level string, msg string)
	EventEmitter func(event string, data interface{})
}

type DownloadTask struct {
	FileID         string
	FileName       string
	LocalPath      string
	DriveMtime     string
	DriveSize      int64
	DriveMd5       string
	MimeType       string
	ExportMimeType string
}

type SyncFinishEvent struct {
	Processed      int64 `json:"processed"`
	Total          int64 `json:"total"`
	ProcessedBytes int64 `json:"processed_bytes"`
	TotalBytes     int64 `json:"total_bytes"`
	Stopped        bool  `json:"stopped"`
	// HaltCode / HaltMessageKey are set when the run was stopped by a
	// permanent error class (WP1): gdrive.ErrorClass code and i18n key.
	HaltCode       string `json:"halt_code,omitempty"`
	HaltMessageKey string `json:"halt_message_key,omitempty"`
}

// beginRunHalter installs a fresh JobHalter for a new run.
func beginRunHalter(p *atomic.Pointer[JobHalter], halted *atomic.Bool) {
	p.Store(NewJobHalter())
	halted.Store(false)
}

// observeRunFailure classifies a failed Drive call of the current run. On the
// failure that halts the run it sets halted and returns the classification.
func observeRunFailure(p *atomic.Pointer[JobHalter], halted *atomic.Bool, err error) (ErrorInfo, bool) {
	h := p.Load()
	if h == nil || err == nil {
		return ErrorInfo{}, false
	}
	info, halt := h.ObserveError(err)
	if halt {
		halted.Store(true)
	}
	return info, halt
}

func observeRunSuccess(p *atomic.Pointer[JobHalter]) {
	if h := p.Load(); h != nil {
		h.ObserveSuccess()
	}
}

// runHaltFields returns the halt code and message key of the current run.
func runHaltFields(p *atomic.Pointer[JobHalter]) (string, string) {
	if h := p.Load(); h != nil {
		if info, _, ok := h.Halted(); ok {
			return info.Class.String(), info.UserMessageKey
		}
	}
	return "", ""
}

// observeFailure records a failed Drive call; on a halting failure it logs
// the reason once. Workers then stop taking new tasks (checkPauseAndStop).
func (s *SyncEngine) observeFailure(err error) {
	s.noteFailure(err) // WP3
	if info, halt := observeRunFailure(&s.halter, &s.halted, err); halt {
		s.log("ERROR", i18n.Tf("log_sync_001", "İndirme işlemi kalıcı bir hata nedeniyle durduruldu [%s/%s]: %v. Kalan dosyalar başlatılmayacak (başarısız sayılmaz).", info.Class, info.Reason, err))
	}
}

func (s *SyncEngine) finishEvent() SyncFinishEvent {
	code, key := runHaltFields(&s.halter)
	return SyncFinishEvent{
		Processed:      s.processedCount.Load(),
		Total:          s.totalTasks.Load(),
		ProcessedBytes: s.processedBytes.Load(),
		TotalBytes:     s.totalBytes.Load(),
		Stopped:        s.stopRequested.Load(),
		HaltCode:       code,
		HaltMessageKey: key,
	}
}

func NewSyncEngine(srv *drive.Service, logger func(string, string), eventEmitter func(string, interface{})) *SyncEngine {
	return &SyncEngine{
		srv:          srv,
		Logger:       logger,
		EventEmitter: eventEmitter,
	}
}

// describeAuthError returns a user-facing message for Drive authorization
// errors. Engines only log these and fail the item: they never delete token
// files. A per-file insufficientPermissions must not wipe the account's
// token, and token recovery (invalid_grant only, for the default account's
// actual token) is done by the App.
func describeAuthError(err error, target string) (string, bool) {
	if err == nil {
		return "", false
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "invalid_grant"):
		return "Google Drive oturumu geçersiz veya iptal edilmiş (invalid_grant); hesabı yeniden bağlayın.", true
	case strings.Contains(msg, "insufficientPermissions"):
		return fmt.Sprintf("'%s' için Google Drive üzerinde yetki yok (insufficientPermissions); bu öğe atlandı.", target), true
	}
	return "", false
}

// ErrEngineRunning is returned by UpdateService when the engine is busy.
var ErrEngineRunning = errors.New("motor çalışırken Google Drive servisi değiştirilemez")

// UpdateService swaps the Drive service used by the engine (e.g. after the
// default account changed). It is rejected while the engine is running so a
// transfer never mixes two accounts; the service then stays unchanged.
func (s *SyncEngine) UpdateService(srv *drive.Service) error {
	if srv == nil {
		return errors.New("Google Drive servisi nil olamaz")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.isRunning.Load() {
		return ErrEngineRunning
	}
	s.srv = srv
	return nil
}

// service returns the current Drive service under the engine lock. Because
// UpdateService is rejected while running, the value is constant for a run.
func (s *SyncEngine) service() *drive.Service {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.srv
}

func (s *SyncEngine) IsRunning() bool {
	return s.isRunning.Load()
}

func (s *SyncEngine) IsPaused() bool {
	return s.isPaused.Load()
}

func (s *SyncEngine) Pause() {
	if s.isRunning.Load() {
		s.isPaused.Store(true)
		s.log("INFO", i18n.T("log_sync_002", "Senkronizasyon işlemi duraklatıldı."))
	}
}

func (s *SyncEngine) Resume() {
	if s.isRunning.Load() {
		s.isPaused.Store(false)
		s.log("INFO", i18n.T("log_sync_003", "Senkronizasyon işlemi devam ettiriliyor."))
	}
}

func (s *SyncEngine) Stop() {
	if s.isRunning.Load() {
		s.stopRequested.Store(true)
		s.isPaused.Store(false)

		s.mu.Lock()
		if s.activeCancel != nil {
			s.activeCancel()
		}
		s.mu.Unlock()

		var activeList []string
		s.activeFiles.Range(func(k, v interface{}) bool {
			if str, ok := v.(string); ok && str != "" {
				activeList = append(activeList, fmt.Sprintf("[Worker #%v: %s]", k, filepath.Base(str)))
			}
			return true
		})

		if len(activeList) > 0 {
			s.log("WARNING", i18n.Tf("log_sync_004", "Durdurma isteği: Kalan aktif iş parçacıkları sonlandırılıyor: %s", strings.Join(activeList, ", ")))
		} else {
			s.log("INFO", i18n.T("log_sync_005", "Durdurma isteği gönderildi. İş parçacıkları sonlandırılıyor..."))
		}
	}
}

// It also returns true once the run is halted by a permanent error (WP1).
func (s *SyncEngine) checkPauseAndStop() bool {
	for s.isPaused.Load() && !s.stopRequested.Load() && !s.halted.Load() {
		time.Sleep(100 * time.Millisecond)
	}
	return s.stopRequested.Load() || s.halted.Load()
}

func (s *SyncEngine) log(level string, msg string) {
	if s.Logger != nil {
		s.Logger(level, msg)
	}
}

func (s *SyncEngine) emit(event string, data interface{}) {
	if s.EventEmitter != nil {
		if event == "sync:progress" {
			s.addProgressFields(data) // WP3: auto mode only
		}
		s.EventEmitter(event, data)
	}
}

func (s *SyncEngine) StartSync(ctx context.Context, targets []FolderTarget, localBasePath string, workerCount int, maxSpeedMBps int) {
	if s.isRunning.Swap(true) {
		s.log("WARNING", i18n.T("log_sync_006", "Senkronizasyon zaten çalışıyor."))
		return
	}
	beginRunHalter(&s.halter, &s.halted)

	s.isPaused.Store(false)
	s.stopRequested.Store(false)
	s.processedCount.Store(0)
	s.totalTasks.Store(0)
	s.processedBytes.Store(0)
	s.totalBytes.Store(0)

	var targetBps int64
	if maxSpeedMBps > 0 {
		targetBps = int64(maxSpeedMBps) * 1024 * 1024
	}
	if s.RateLimiter == nil {
		s.RateLimiter = NewRateLimiter(targetBps)
	} else {
		s.RateLimiter.SetBytesPerSec(targetBps)
	}

	cancelCtx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.activeCancel = cancel
	s.mu.Unlock()

	go func() {
		defer func() {
			s.mu.Lock()
			if s.activeCancel != nil {
				s.activeCancel = nil
			}
			s.mu.Unlock()
			cancel()
			s.isRunning.Store(false)
			s.isPaused.Store(false)
			s.emit("sync:finished", s.finishEvent())
		}()

		workerCount = clampWorkerCount(workerCount)
		gate, endGate := s.beginRun(workerCount, ThrottleForService(s.service()), s.log, "İndirme")
		defer endGate()
		// WP10: run summary (Drive requests / rate limits / waits) at the end.
		defer BeginRunStats(ThrottleForService(s.service()), s.log, "İndirme")()

		speedLog := "Sınırsız"
		if maxSpeedMBps > 0 {
			speedLog = fmt.Sprintf("%d MB/s", maxSpeedMBps)
		}
		s.log("INFO", i18n.Tf("log_sync_007", "Senkronizasyon işlemi başlatılıyor (Paralel Worker: %d, Hız Limiti: %s, Hedef: '%s')...", workerCount, speedLog, localBasePath))
		s.emit("sync:start", map[string]interface{}{
			"total":       0,
			"total_bytes": 0,
		})

		taskChan := make(chan DownloadTask, 5000)
		var wg sync.WaitGroup

		// Start Worker Pool IMMEDIATELY so workers actively consume taskChan in parallel with scanning!
		for i := 1; i <= workerCount; i++ {
			wg.Add(1)
			go func(workerID int) {
				defer wg.Done()
				s.log("DEBUG", i18n.Tf("log_sync_008", "[Worker #%d] İndirme iş parçacığı başlatıldı.", workerID))
				for task := range taskChan {
					if s.halted.Load() {
						continue // halted: drain without processing so producers never block
					}
					if s.checkPauseAndStop() || cancelCtx.Err() != nil {
						return
					}
					// WP2: do not start a new file while the account is paused by
					// a rate limit (shared Retry-After of the account throttle).
					if WaitForService(cancelCtx, s.service()) != nil {
						return
					}
					// WP3: auto mode admits only gate.Limit() files at once
					// (nil gate in fixed mode: no-op).
					if gate.Acquire(cancelCtx) != nil {
						return
					}
					s.processTask(cancelCtx, workerID, task)
					gate.Release()
				}
				s.log("DEBUG", i18n.Tf("log_sync_009", "[Worker #%d] İş parçacığı tamamlandı.", workerID))
			}(i)
		}

		// Traverse targets
		for i, target := range targets {
			if s.checkPauseAndStop() || cancelCtx.Err() != nil {
				s.log("WARNING", i18n.T("log_sync_010", "Durdurma isteği üzerine klasör taraması sonlandırıldı."))
				break
			}
			targetLocalPath := filepath.Join(localBasePath, sanitizePath(target.RelativePath))

			// Virtual "Benimle Paylaşılanlar" root has no real Drive file object
			if target.ID == SharedWithMeFolderID {
				s.log("INFO", i18n.Tf("log_sync_011", "Klasör [%d/%d] taranıyor -> '%s' (Hedef Yol: '%s', ID: %s)...", i+1, len(targets), target.RelativePath, targetLocalPath, target.ID))
				if err := os.MkdirAll(targetLocalPath, 0755); err != nil {
					s.log("ERROR", i18n.Tf("log_sync_012", "Hedef klasör oluşturulamadı ('%s'): %v", targetLocalPath, err))
					continue
				}
				s.traverseAndQueue(cancelCtx, SharedWithMeFolderID, targetLocalPath, taskChan)
				continue
			}

			// Check if target is a file or folder
			call := s.service().Files.Get(target.ID).SupportsAllDrives(true).Fields("id, name, mimeType, modifiedTime, size")
			if cancelCtx != nil {
				call = call.Context(cancelCtx)
			}
			f, err := call.Do()
			if err != nil {
				if cancelCtx.Err() != nil || s.stopRequested.Load() {
					break
				}
				s.log("ERROR", i18n.Tf("log_sync_013", "Hedef öğe bilgisi alınamadı (ID: %s): %v", target.ID, err))
				s.observeFailure(err)
				continue
			}

			if f.MimeType == "application/vnd.google-apps.folder" {
				s.log("INFO", i18n.Tf("log_sync_011", "Klasör [%d/%d] taranıyor -> '%s' (Hedef Yol: '%s', ID: %s)...", i+1, len(targets), target.RelativePath, targetLocalPath, target.ID))
				if err := os.MkdirAll(targetLocalPath, 0755); err != nil {
					s.log("ERROR", i18n.Tf("log_sync_012", "Hedef klasör oluşturulamadı ('%s'): %v", targetLocalPath, err))
					continue
				}
				s.traverseAndQueue(cancelCtx, target.ID, targetLocalPath, taskChan)
			} else {
				// Single file target
				cleanName := sanitizeFileName(f.Name)
				exportMime, ext, isWorkspace := GetGoogleWorkspaceExportInfo(f.MimeType)
				if isWorkspace && !strings.HasSuffix(strings.ToLower(cleanName), ext) {
					cleanName += ext
					if !strings.HasSuffix(strings.ToLower(targetLocalPath), ext) {
						targetLocalPath += ext
					}
				}

				parentDir := filepath.Dir(targetLocalPath)
				_ = os.MkdirAll(parentDir, 0755)
				s.log("INFO", i18n.Tf("log_sync_014", "Dosya [%d/%d] kuyruğa alınıyor -> '%s' (Hedef Yol: '%s', Boyut: %d bytes)...", i+1, len(targets), cleanName, targetLocalPath, f.Size))
				s.totalBytes.Add(f.Size)
				s.totalTasks.Add(1)
				taskChan <- DownloadTask{
					FileID:         f.Id,
					FileName:       cleanName,
					LocalPath:      targetLocalPath,
					DriveMtime:     f.ModifiedTime,
					DriveSize:      f.Size,
					MimeType:       f.MimeType,
					ExportMimeType: exportMime,
				}
			}
		}

		close(taskChan)
		wg.Wait()

		totalCount := s.totalTasks.Load()

		if code, _ := runHaltFields(&s.halter); code != "" && !s.stopRequested.Load() {
			s.log("WARNING", i18n.Tf("log_sync_015", "Senkronizasyon kalıcı hata (%s) nedeniyle durdu. Toplam %d / %d dosya işlendi; kalanlar başlatılmadı.", code, s.processedCount.Load(), totalCount))
		} else if s.stopRequested.Load() || cancelCtx.Err() != nil {
			s.log("INFO", i18n.Tf("log_sync_016", "Senkronizasyon kullanıcı tarafından durduruldu. Toplam %d / %d dosya işlendi.", s.processedCount.Load(), totalCount))
		} else {
			s.log("INFO", i18n.Tf("log_sync_017", "Senkronizasyon tüm detaylarıyla tamamlandı. Toplam %d / %d dosya işlendi.", s.processedCount.Load(), totalCount))
		}
	}()
}

func (s *SyncEngine) EmitFinish(processed int64, total int64) {
	s.emit("sync:finished", SyncFinishEvent{
		Processed:      processed,
		Total:          total,
		ProcessedBytes: 0,
		TotalBytes:     0,
		Stopped:        false,
	})
}

// StartDownloadExplicitTasks directly downloads a pre-filtered list of DownloadTask without scanning the Drive hierarchy.
// Used for precise synchronization from Compare & Diff results or explicit batch queues.
func (s *SyncEngine) StartDownloadExplicitTasks(ctx context.Context, tasks []DownloadTask, localBasePath string, workerCount int, maxSpeedMBps int) {
	if s.isRunning.Swap(true) {
		s.log("WARNING", i18n.T("log_sync_006", "Senkronizasyon zaten çalışıyor."))
		return
	}
	beginRunHalter(&s.halter, &s.halted)

	s.isPaused.Store(false)
	s.stopRequested.Store(false)
	s.processedCount.Store(0)
	s.totalTasks.Store(int64(len(tasks)))
	s.processedBytes.Store(0)

	var totalBytes int64
	for _, t := range tasks {
		totalBytes += t.DriveSize
	}
	s.totalBytes.Store(totalBytes)

	var targetBps int64
	if maxSpeedMBps > 0 {
		targetBps = int64(maxSpeedMBps) * 1024 * 1024
	}
	if s.RateLimiter == nil {
		s.RateLimiter = NewRateLimiter(targetBps)
	} else {
		s.RateLimiter.SetBytesPerSec(targetBps)
	}

	cancelCtx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.activeCancel = cancel
	s.mu.Unlock()

	go func() {
		defer func() {
			s.mu.Lock()
			if s.activeCancel != nil {
				s.activeCancel = nil
			}
			s.mu.Unlock()
			cancel()
			s.isRunning.Store(false)
			s.isPaused.Store(false)
			s.emit("sync:finished", s.finishEvent())
		}()

		workerCount = clampWorkerCount(workerCount)
		gate, endGate := s.beginRun(workerCount, ThrottleForService(s.service()), s.log, "İndirme")
		defer endGate()
		// WP10: run summary (Drive requests / rate limits / waits) at the end.
		defer BeginRunStats(ThrottleForService(s.service()), s.log, "İndirme")()

		speedLog := "Sınırsız"
		if maxSpeedMBps > 0 {
			speedLog = fmt.Sprintf("%d MB/s", maxSpeedMBps)
		}
		s.log("INFO", i18n.Tf("log_sync_018", "Doğrudan fark indirme işlemi başlatılıyor (%d dosya, Paralel Worker: %d, Hız Limiti: %s, Hedef: '%s')...", len(tasks), workerCount, speedLog, localBasePath))
		s.emit("sync:start", map[string]interface{}{
			"total":       len(tasks),
			"total_bytes": totalBytes,
		})

		taskChan := make(chan DownloadTask, 5000)
		var wg sync.WaitGroup

		for i := 1; i <= workerCount; i++ {
			wg.Add(1)
			go func(workerID int) {
				defer wg.Done()
				s.log("DEBUG", i18n.Tf("log_sync_008", "[Worker #%d] İndirme iş parçacığı başlatıldı.", workerID))
				for task := range taskChan {
					if s.halted.Load() {
						continue // halted: drain without processing so producers never block
					}
					if s.checkPauseAndStop() || cancelCtx.Err() != nil {
						return
					}
					// WP2: do not start a new file while the account is paused by
					// a rate limit (shared Retry-After of the account throttle).
					if WaitForService(cancelCtx, s.service()) != nil {
						return
					}
					// WP3: auto mode admits only gate.Limit() files at once
					// (nil gate in fixed mode: no-op).
					if gate.Acquire(cancelCtx) != nil {
						return
					}
					s.processTask(cancelCtx, workerID, task)
					gate.Release()
				}
				s.log("DEBUG", i18n.Tf("log_sync_009", "[Worker #%d] İş parçacığı tamamlandı.", workerID))
			}(i)
		}

		// Ensure local parent directories exist and enqueue tasks
		for _, task := range tasks {
			if s.checkPauseAndStop() || cancelCtx.Err() != nil {
				s.log("WARNING", i18n.T("log_sync_019", "Durdurma isteği üzerine indirme kuyruğa alımı sonlandırıldı."))
				break
			}
			parentDir := filepath.Dir(task.LocalPath)
			_ = os.MkdirAll(parentDir, 0755)
			taskChan <- task
		}

		close(taskChan)
		wg.Wait()

		totalCount := s.totalTasks.Load()
		if code, _ := runHaltFields(&s.halter); code != "" && !s.stopRequested.Load() {
			s.log("WARNING", i18n.Tf("log_sync_020", "İndirme işlemi kalıcı hata (%s) nedeniyle durdu. Toplam %d / %d dosya işlendi; kalanlar başlatılmadı.", code, s.processedCount.Load(), totalCount))
		} else if s.stopRequested.Load() || cancelCtx.Err() != nil {
			s.log("INFO", i18n.Tf("log_sync_021", "İndirme işlemi kullanıcı tarafından durduruldu. Toplam %d / %d dosya işlendi.", s.processedCount.Load(), totalCount))
		} else {
			s.log("INFO", i18n.Tf("log_sync_022", "Fark indirme işlemi başarıyla tamamlandı. Toplam %d / %d dosya işlendi.", s.processedCount.Load(), totalCount))
		}
	}()
}

func (s *SyncEngine) traverseAndQueue(ctx context.Context, folderID string, currentLocalPath string, taskChan chan<- DownloadTask) {
	if s.checkPauseAndStop() || (ctx != nil && ctx.Err() != nil) {
		return
	}

	var query string
	if folderID == SharedWithMeFolderID {
		query = "sharedWithMe = true and trashed = false"
	} else {
		query = fmt.Sprintf("'%s' in parents and trashed = false", folderID)
	}
	s.log("DEBUG", i18n.Tf("log_sync_023", "Drive API sorgulanıyor: Q=\"%s\"", query))
	pageToken := ""

	for {
		if s.checkPauseAndStop() || (ctx != nil && ctx.Err() != nil) {
			return
		}

		call := s.service().Files.List().
			Q(query).
			SupportsAllDrives(true).
			IncludeItemsFromAllDrives(true).
			PageSize(1000).
			Fields("nextPageToken, files(id, name, mimeType, modifiedTime, size, md5Checksum)").
			PageToken(pageToken)
		if ctx != nil {
			call = call.Context(ctx)
		}

		res, err := call.Do()
		if err != nil {
			if ctx != nil && ctx.Err() != nil {
				return
			}
			s.log("ERROR", i18n.Tf("log_sync_024", "Drive API klasör listeleme hatası (Klasör ID: %s): %v", folderID, err))
			s.observeFailure(err)
			return
		}

		s.log("DEBUG", i18n.Tf("log_sync_025", "Drive klasör içinde %d adet öğe bulundu (Klasör ID: %s).", len(res.Files), folderID))

		for _, file := range res.Files {
			if s.checkPauseAndStop() || (ctx != nil && ctx.Err() != nil) {
				return
			}

			cleanName := sanitizeFileName(file.Name)
			itemPath := filepath.Join(currentLocalPath, cleanName)

			if file.MimeType == "application/vnd.google-apps.folder" {
				s.log("DEBUG", i18n.Tf("log_sync_026", "Alt Klasör İşleniyor -> Ad: '%s', Yerel Yol: '%s' (ID: %s)", cleanName, itemPath, file.Id))
				s.emit("sync:scan_progress", map[string]interface{}{
					"current_file":  itemPath,
					"scanned_count": s.totalTasks.Load(),
					"scanned_bytes": s.totalBytes.Load(),
				})
				if err := os.MkdirAll(itemPath, 0755); err != nil {
					s.log("ERROR", i18n.Tf("log_sync_027", "Yerel klasör oluşturulamadı ('%s'): %v", itemPath, err))
					continue
				}
				s.traverseAndQueue(ctx, file.Id, itemPath, taskChan)
			} else if exportMime, ext, isWorkspace := GetGoogleWorkspaceExportInfo(file.MimeType); isWorkspace {
				fileName := cleanName
				if !strings.HasSuffix(strings.ToLower(fileName), ext) {
					fileName += ext
				}
				itemPath := filepath.Join(currentLocalPath, fileName)

				s.log("INFO", i18n.Tf("log_sync_028", "Google Workspace Belgesi Kuyruğa Alınıyor (%s -> %s) -> '%s' (Hedef: '%s')", file.MimeType, ext, fileName, itemPath))
				newCount := s.totalTasks.Add(1)
				s.emit("sync:scan_progress", map[string]interface{}{
					"current_file":  itemPath,
					"scanned_count": newCount,
					"scanned_bytes": s.totalBytes.Load(),
				})
				taskChan <- DownloadTask{
					FileID:         file.Id,
					FileName:       fileName,
					LocalPath:      itemPath,
					DriveMtime:     file.ModifiedTime,
					DriveSize:      file.Size,
					DriveMd5:       file.Md5Checksum,
					MimeType:       file.MimeType,
					ExportMimeType: exportMime,
				}
			} else if !strings.HasPrefix(file.MimeType, "application/vnd.google-apps") {
				s.log("DEBUG", i18n.Tf("log_sync_029", "Dosya İndirme Kuyruğuna Ekleniyor -> '%s' (Hedef: '%s', Boyut: %d bytes, ID: %s)", cleanName, itemPath, file.Size, file.Id))
				s.totalBytes.Add(file.Size)
				newCount := s.totalTasks.Add(1)
				s.emit("sync:scan_progress", map[string]interface{}{
					"current_file":  itemPath,
					"scanned_count": newCount,
					"scanned_bytes": s.totalBytes.Load(),
				})
				taskChan <- DownloadTask{
					FileID:     file.Id,
					FileName:   cleanName,
					LocalPath:  itemPath,
					DriveMtime: file.ModifiedTime,
					DriveSize:  file.Size,
					DriveMd5:   file.Md5Checksum,
					MimeType:   file.MimeType,
				}
			} else {
				s.log("INFO", i18n.Tf("log_sync_030", "Atlanıyor (Bilinmeyen Google Workspace Formatı): '%s' (MIME: %s)", file.Name, file.MimeType))
			}
		}

		if res.NextPageToken == "" {
			break
		}
		pageToken = res.NextPageToken
	}
}

func (s *SyncEngine) processTask(ctx context.Context, workerID int, task DownloadTask) {
	if s.checkPauseAndStop() || (ctx != nil && ctx.Err() != nil) {
		return
	}

	s.activeFiles.Store(workerID, task.LocalPath)
	defer s.activeFiles.Delete(workerID)

	startTime := time.Now()
	sizeStr := formatBytes(task.DriveSize)

	currentProcessed := s.processedCount.Load()
	s.emit("sync:progress", map[string]interface{}{
		"processed":       currentProcessed,
		"total":           s.totalTasks.Load(),
		"processed_bytes": s.processedBytes.Load(),
		"total_bytes":     s.totalBytes.Load(),
		"current_file":    task.LocalPath,
	})

	if s.checkPauseAndStop() || (ctx != nil && ctx.Err() != nil) {
		return
	}

	conflictMode := s.ConflictMode
	if conflictMode == "" {
		conflictMode = "smart_skip"
	}

	// 1. Conflict Policy Evaluation if local file exists
	if info, err := os.Stat(task.LocalPath); err == nil {
		switch conflictMode {
		case "always_overwrite":
			// Bypass existing file checks; download and overwrite directly

		case "keep_both":
			ext := filepath.Ext(task.LocalPath)
			base := strings.TrimSuffix(task.LocalPath, ext)
			counter := 1
			newPath := task.LocalPath
			for {
				newPath = fmt.Sprintf("%s (%d)%s", base, counter, ext)
				if _, statErr := os.Stat(newPath); os.IsNotExist(statErr) {
					break
				}
				counter++
			}
			s.log("INFO", i18n.Tf("log_sync_031", "[Worker #%d] '%s' yerelde mevcut. 'İki Dosyayı da Sakla' modu uyarınca yeni isimle indiriliyor -> '%s'", workerID, task.LocalPath, newPath))
			task.LocalPath = newPath

		case "newer_only":
			if task.DriveMtime != "" {
				if driveTime, parseErr := time.Parse(time.RFC3339, task.DriveMtime); parseErr == nil {
					if !driveTime.After(info.ModTime().Add(2 * time.Second)) {
						s.log("INFO", i18n.Tf("log_sync_032", "[Worker #%d] '%s' yerel dosya güncel veya daha yeni, indirme atlandı.", workerID, task.LocalPath))
						s.processedBytes.Add(task.DriveSize)
						newCount := s.processedCount.Add(1)
						s.emit("sync:progress", map[string]interface{}{
							"processed":       newCount,
							"total":           s.totalTasks.Load(),
							"processed_bytes": s.processedBytes.Load(),
							"total_bytes":     s.totalBytes.Load(),
							"current_file":    task.LocalPath,
						})
						return
					}
				}
			}

		case "md5_verify":
			if info.Size() == task.DriveSize && task.DriveMd5 != "" && task.ExportMimeType == "" {
				if localMD5, md5Err := CalculateFileMD5(task.LocalPath); md5Err == nil {
					if strings.EqualFold(localMD5, task.DriveMd5) {
						s.log("INFO", i18n.Tf("log_sync_033", "[Worker #%d] '%s' MD5 dijital parmak izi eşleşti, indirme atlandı.", workerID, task.LocalPath))
						s.processedBytes.Add(task.DriveSize)
						newCount := s.processedCount.Add(1)
						s.emit("sync:progress", map[string]interface{}{
							"processed":       newCount,
							"total":           s.totalTasks.Load(),
							"processed_bytes": s.processedBytes.Load(),
							"total_bytes":     s.totalBytes.Load(),
							"current_file":    task.LocalPath,
						})
						return
					}
				}
			}

		default: // "smart_skip"
			if info.Size() == task.DriveSize && task.ExportMimeType == "" {
				if task.DriveMtime != "" {
					if driveTime, parseErr := time.Parse(time.RFC3339, task.DriveMtime); parseErr == nil {
						diffSeconds := info.ModTime().Sub(driveTime).Seconds()
						if diffSeconds <= 2 && diffSeconds >= -2 {
							s.log("INFO", i18n.Tf("log_sync_034", "[Worker #%d] '%s' yerelde güncel (Boyut & Tarih aynı), indirme atlandı.", workerID, task.LocalPath))
							s.processedBytes.Add(task.DriveSize)
							newCount := s.processedCount.Add(1)
							s.emit("sync:progress", map[string]interface{}{
								"processed":       newCount,
								"total":           s.totalTasks.Load(),
								"processed_bytes": s.processedBytes.Load(),
								"total_bytes":     s.totalBytes.Load(),
								"current_file":    task.LocalPath,
							})
							return
						}
					}
				}

				// Dates differ, but size matches: check MD5
				if task.DriveMd5 != "" {
					if localMD5, md5Err := CalculateFileMD5(task.LocalPath); md5Err == nil {
						if strings.EqualFold(localMD5, task.DriveMd5) {
							// Align timestamp so future checks are instant 0ms
							if task.DriveMtime != "" {
								if driveTime, parseErr := time.Parse(time.RFC3339, task.DriveMtime); parseErr == nil {
									_ = os.Chtimes(task.LocalPath, driveTime, driveTime)
								}
							}
							s.log("INFO", i18n.Tf("log_sync_035", "[Worker #%d] '%s' yerelde mevcut (MD5 hash doğrulandı), indirme atlandı.", workerID, task.LocalPath))
							s.processedBytes.Add(task.DriveSize)
							newCount := s.processedCount.Add(1)
							s.emit("sync:progress", map[string]interface{}{
								"processed":       newCount,
								"total":           s.totalTasks.Load(),
								"processed_bytes": s.processedBytes.Load(),
								"total_bytes":     s.totalBytes.Load(),
								"current_file":    task.LocalPath,
							})
							return
						} else {
							// MD5 differs: Auto-number local path to preserve both files
							ext := filepath.Ext(task.LocalPath)
							base := strings.TrimSuffix(task.LocalPath, ext)
							counter := 1
							newPath := task.LocalPath
							for {
								newPath = fmt.Sprintf("%s (%d)%s", base, counter, ext)
								if _, statErr := os.Stat(newPath); os.IsNotExist(statErr) {
									break
								}
								counter++
							}
							s.log("WARNING", i18n.Tf("log_sync_036", "[Worker #%d] '%s' yerelde mevcut ancak MD5 hash farklı! Numaralandırılarak indiriliyor -> '%s'", workerID, task.LocalPath, newPath))
							task.LocalPath = newPath
						}
					}
				}
			}
		}
	}

	if s.checkPauseAndStop() || (ctx != nil && ctx.Err() != nil) {
		return
	}

	// 2. Stream-download from Drive API to local temporary file (0-RAM usage)
	s.log("INFO", i18n.Tf("log_sync_037", "[Worker #%d] 🚀 İndirme başladı: '%s' (%s) -> Yerel", workerID, task.FileName, sizeStr))

	tmpPath := task.LocalPath + ".tmp"
	out, err := os.Create(tmpPath)
	if err != nil {
		s.log("ERROR", i18n.Tf("log_sync_038", "[Worker #%d] ❌ Geçici dosya oluşturulamadı ('%s'): %v", workerID, tmpPath, err))
		return
	}

	var res *http.Response
	isAbusive := false
	srv := s.service()
	if task.ExportMimeType != "" {
		s.log("DEBUG", i18n.Tf("log_sync_039", "[Worker #%d] Google Workspace Export isteği gönderiliyor (ID: %s, Export MIME: %s)...", workerID, task.FileID, task.ExportMimeType))
		call := srv.Files.Export(task.FileID, task.ExportMimeType)
		if ctx != nil {
			call = call.Context(ctx)
		}
		res, err = call.Download()
	} else {
		call := srv.Files.Get(task.FileID).SupportsAllDrives(true)
		if ctx != nil {
			call = call.Context(ctx)
		}
		res, err = call.Download()
		if err != nil && (strings.Contains(err.Error(), "cannotDownloadAbusiveFile") || strings.Contains(err.Error(), "malware") || strings.Contains(err.Error(), "abuse")) {
			s.log("WARNING", i18n.Tf("log_sync_040", "[Worker #%d] '%s' dosyası Google tarafından güvenlik riski/zararlı yazılım olarak işaretlenmiş. AcknowledgeAbuse ile güvenli modda indiriliyor...", workerID, task.FileName))
			abuseCall := srv.Files.Get(task.FileID).SupportsAllDrives(true).AcknowledgeAbuse(true)
			if ctx != nil {
				abuseCall = abuseCall.Context(ctx)
			}
			res, err = abuseCall.Download()
			if err == nil {
				isAbusive = true
			}
		}
	}
	if err != nil {
		out.Close()
		_ = os.Remove(tmpPath)
		if (ctx != nil && ctx.Err() != nil) || s.stopRequested.Load() {
			s.log("WARNING", i18n.Tf("log_sync_041", "[Worker #%d] 🛑 İndirme durduruldu: '%s'", workerID, task.LocalPath))
			return
		}
		defer s.observeFailure(err)
		if authMsg, ok := describeAuthError(err, task.FileName); ok {
			s.log("ERROR", i18n.Tf("log_sync_042", "[Worker #%d] ❌ İndirme başarısız: %s ('%s'): %v", workerID, authMsg, task.LocalPath, err))
			return
		}
		s.log("ERROR", i18n.Tf("log_sync_043", "[Worker #%d] ❌ '%s' indirilirken API hatası: %v", workerID, task.LocalPath, err))
		return
	}

	limitedBody := NewRateLimitedReader(ctx, res.Body, s.RateLimiter)
	_, copyErr := io.Copy(out, limitedBody)
	res.Body.Close()
	out.Close()

	if copyErr != nil {
		_ = os.Remove(tmpPath)
		if (ctx != nil && ctx.Err() != nil) || s.stopRequested.Load() {
			s.log("WARNING", i18n.Tf("log_sync_041", "[Worker #%d] 🛑 İndirme durduruldu: '%s'", workerID, task.LocalPath))
			return
		}
		s.log("ERROR", i18n.Tf("log_sync_044", "[Worker #%d] ❌ '%s' yazılırken IO hatası: %v", workerID, task.LocalPath, copyErr))
		return
	}

	// Google tarafından virüs/malware uyarısı verilen dosyalara özel dil uzantısı (.dikkat / .attention vb.) eklenir
	targetLocalPath := task.LocalPath
	if isAbusive {
		suffix := s.CautionSuffix
		if suffix == "" {
			suffix = "dikkat"
		}
		targetLocalPath = task.LocalPath + "." + suffix
		s.log("WARNING", i18n.Tf("log_sync_045", "[Worker #%d] ⚠️ Güvenlik Uyarılı Dosya: Uzantısına '.%s' eklenerek kaydedildi -> '%s'", workerID, suffix, targetLocalPath))
	}

	// Rename .tmp to final path
	if err := os.Rename(tmpPath, targetLocalPath); err != nil {
		s.log("ERROR", i18n.Tf("log_sync_046", "[Worker #%d] ❌ Geçici dosya taşınamadı ('%s' -> '%s'): %v", workerID, tmpPath, targetLocalPath, err))
		return
	}

	// Preserve Drive modification time on local file
	if task.DriveMtime != "" {
		if driveTime, parseErr := time.Parse(time.RFC3339, task.DriveMtime); parseErr == nil {
			_ = os.Chtimes(targetLocalPath, driveTime, driveTime)
		}
	}

	duration := time.Since(startTime).Round(time.Millisecond)
	s.log("INFO", i18n.Tf("log_sync_047", "[Worker #%d] ✅ İndirme tamamlandı: '%s' (Süre: %v)", workerID, targetLocalPath, duration))
	observeRunSuccess(&s.halter)
	s.noteSuccess() // WP3
	s.processedBytes.Add(task.DriveSize)
	newCount := s.processedCount.Add(1)
	s.emit("sync:progress", map[string]interface{}{
		"processed":       newCount,
		"total":           s.totalTasks.Load(),
		"processed_bytes": s.processedBytes.Load(),
		"total_bytes":     s.totalBytes.Load(),
		"current_file":    task.LocalPath,
	})
}

func sanitizePath(pathStr string) string {
	if pathStr == "" {
		return ""
	}
	normalized := strings.ReplaceAll(pathStr, "\\", "/")
	parts := strings.Split(normalized, "/")
	cleanParts := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" || part == "." || part == ".." {
			continue
		}
		cleanParts = append(cleanParts, sanitizeFileName(part))
	}
	return strings.Join(cleanParts, string(filepath.Separator))
}

func sanitizeFileName(name string) string {
	return SanitizeFileName(name)
}

// SanitizeFileName cleans Windows invalid characters from file/folder names
func SanitizeFileName(name string) string {
	invalidChars := []string{"/", "\\", ":", "*", "?", "\"", "<", ">", "|"}
	clean := name
	for _, char := range invalidChars {
		clean = strings.ReplaceAll(clean, char, "_")
	}
	clean = strings.TrimRight(clean, ". ")
	if clean == "" {
		clean = "isimsiz"
	}
	return clean
}

func CalculateFileMD5(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := md5.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
