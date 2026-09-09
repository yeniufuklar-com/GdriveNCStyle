package main

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/pkg/gmail"
	"gdrive_mirror_wails/pkg/logger"
	"gdrive_mirror_wails/pkg/ncommander"
	"gdrive_mirror_wails/pkg/tray"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	"google.golang.org/api/drive/v3"
	gmailapi "google.golang.org/api/gmail/v1"
)

//go:embed lang/*.json
var langFS embed.FS

const AppVersion = "1.5.4"

func (a *App) GetAppVersion() string {
	return AppVersion
}

type LocalItem struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	IsDir   bool   `json:"is_dir"`
	Size    int64  `json:"size"`
	ModTime string `json:"mod_time"`
}

// App struct
type App struct {
	ctx            context.Context
	srv            *drive.Service
	gmailSrv       *gmailapi.Service
	syncEngine     *gdrive.SyncEngine
	uploadEngine   *gdrive.UploadEngine
	compareEngine  *gdrive.CompareEngine
	gmailEngine    *gmail.GmailAttachmentEngine
	fileLogger     *logger.FileLogger
	trayManager         *tray.TrayManager
	ncManager           *ncommander.Manager
	isAppMinimized      atomic.Bool
	minimizeToTray      atomic.Bool
	enableNotifications atomic.Bool
	logLevel            atomic.Value
}

// Regex patterns to safely strip Google Drive internal IDs from log messages
var (
	reParenID     = regexp.MustCompile(`(?i)\s*\((?:Folder |Parent |Hedef Drive |Hedef |İndirme |Klasör )?ID:\s*[^)]+\)`)
	reCommaID     = regexp.MustCompile(`(?i),\s*(?:Folder |Parent |Hedef Drive |Hedef |İndirme |Klasör )?ID:\s*['"]?[a-zA-Z0-9_\-]{20,60}['"]?`)
	reHedefID     = regexp.MustCompile(`(?i)(?:Hedef|Hedef ID|İndirme ID|Folder ID|Parent ID|Klasör ID):\s*['"]?[a-zA-Z0-9_\-]{20,60}['"]?\s*,?`)
	reCleanSpaces = regexp.MustCompile(`\s{2,}`)
	reEmptyParens = regexp.MustCompile(`\(\s*\)`)
)

func sanitizeMessage(msg string) string {
	clean := reParenID.ReplaceAllString(msg, "")
	clean = reCommaID.ReplaceAllString(clean, "")
	clean = reHedefID.ReplaceAllString(clean, "")
	clean = reEmptyParens.ReplaceAllString(clean, "")
	clean = reCleanSpaces.ReplaceAllString(clean, " ")
	clean = strings.ReplaceAll(clean, " ,", ",")
	clean = strings.ReplaceAll(clean, "(, ", "(")
	clean = strings.ReplaceAll(clean, "()", "")
	return strings.TrimSpace(clean)
}

// NewApp creates a new App application struct
func NewApp() *App {
	cfg, _ := config.LoadConfig()
	enabled := true
	minToTray := false
	enableNotif := true
	if cfg != nil {
		enabled = cfg.EnableFileLogging
		minToTray = cfg.MinimizeToTray
		enableNotif = cfg.EnableNotifications
	}

	app := &App{
		fileLogger: logger.NewFileLogger(enabled),
	}
	logLvl := "normal"
	if cfg != nil && cfg.LogLevel != "" {
		logLvl = cfg.LogLevel
	}
	app.logLevel.Store(logLvl)
	if app.fileLogger != nil {
		if strings.EqualFold(logLvl, "debug") {
			app.fileLogger.SetMinLevel("DEBUG")
		} else {
			app.fileLogger.SetMinLevel("INFO")
		}
	}

	app.ncManager = ncommander.NewManager(nil, app.LogToUI, func(event string, data interface{}) {
		if app.ctx != nil {
			runtime.EventsEmit(app.ctx, event, data)
		}
	})
	app.minimizeToTray.Store(minToTray)
	app.enableNotifications.Store(enableNotif)
	return app
}

// startup is called when the app starts. The context is saved
// so we can call the runtime methods
func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	if a.ncManager != nil {
		a.ncManager.SetCallbacks(a.LogToUI, func(event string, data interface{}) {
			if a.ctx != nil {
				runtime.EventsEmit(a.ctx, event, data)
			}
		})
		if cfg, err := config.LoadConfig(); err == nil && cfg.RemoteProfiles != nil {
			for _, p := range cfg.RemoteProfiles {
				a.ncManager.RegisterRemoteProfile(p)
			}
		}
	}

	// Initialize and start Windows System Tray Manager
	a.trayManager = tray.NewTrayManager(
		func() {
			a.RestoreFromTray()
		},
		func() {
			if a.ctx != nil {
				runtime.Quit(a.ctx)
			}
		},
	)
	if a.trayManager != nil {
		_ = a.trayManager.Start()
	}

	runtime.OnFileDrop(ctx, func(x, y int, paths []string) {
		runtime.EventsEmit(ctx, "file:drop", map[string]interface{}{
			"x":     x,
			"y":     y,
			"paths": paths,
		})
	})

	// Background watcher for minimize to system tray (RAM cache based, zero disk I/O)
	go func() {
		for {
			time.Sleep(500 * time.Millisecond)
			if a.ctx == nil {
				continue
			}
			if a.minimizeToTray.Load() {
				if runtime.WindowIsMinimised(a.ctx) && a.isAppMinimized.CompareAndSwap(false, true) {
					runtime.WindowHide(a.ctx)
				}
			}
		}
	}()
}

// shutdown is called when the app closes
func (a *App) shutdown(ctx context.Context) {
	if a.trayManager != nil {
		a.trayManager.Stop()
	}
}

// RestoreFromTray unhides and restores the main application window
func (a *App) RestoreFromTray() {
	if a.ctx != nil {
		runtime.WindowShow(a.ctx)
		runtime.WindowUnminimise(a.ctx)
		a.isAppMinimized.Store(false)
	}
}

// MinimizeToTray manually hides the window into system tray
func (a *App) MinimizeToTray() {
	if a.ctx != nil {
		runtime.WindowHide(a.ctx)
		a.isAppMinimized.Store(true)
	}
}

// ShowNotification displays native Windows Tray Balloon and Toast notification
func (a *App) ShowNotification(title string, message string) {
	if !a.enableNotifications.Load() {
		return
	}

	if a.trayManager != nil {
		a.trayManager.ShowNotification(title, message)
	}

	if a.ctx != nil {
		_ = runtime.SendNotification(a.ctx, runtime.NotificationOptions{
			Title: title,
			Body:  message,
		})
	}
}

// GetPathMetadata returns details (is_dir, size, name) about a local file or folder
func (a *App) GetPathMetadata(targetPath string) (*LocalItem, error) {
	cleanPath := filepath.Clean(strings.TrimSpace(targetPath))
	info, err := os.Stat(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("Dosya/klasör okunamadı '%s': %w", cleanPath, err)
	}
	return &LocalItem{
		Name:    info.Name(),
		Path:    cleanPath,
		IsDir:   info.IsDir(),
		Size:    info.Size(),
		ModTime: info.ModTime().Format(time.RFC3339),
	}, nil
}

func (a *App) LogToUI(level string, message string) {
	currentLevel, _ := a.logLevel.Load().(string)
	if strings.EqualFold(level, "DEBUG") && !strings.EqualFold(currentLevel, "debug") {
		return
	}

	cleanMsg := sanitizeMessage(message)

	// Send cleaned live event to UI
	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "log:message", map[string]string{
			"level":   level,
			"message": cleanMsg,
		})
	}

	// Write identical message to background log file
	if a.fileLogger != nil {
		a.fileLogger.Log(level, cleanMsg)
	}
}

// LogFromUI is called from Frontend JS to record user UI events into log file
func (a *App) LogFromUI(level string, message string) {
	a.LogToUI(level, message)
}

// SelectFolderDialog opens native Windows folder selection dialog
func (a *App) SelectFolderDialog() string {
	selection, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Yerel Senkronizasyon Klasörünü Seçin",
	})
	if err != nil {
		a.LogToUI("ERROR", fmt.Sprintf("Klasör seçimi hatası: %v", err))
		return ""
	}
	return selection
}

// GetLocalDirectoryContents reads subdirectories and files inside a local path
func (a *App) GetLocalDirectoryContents(dirPath string) ([]LocalItem, error) {
	cleanPath := filepath.Clean(strings.TrimSpace(dirPath))
	entries, err := os.ReadDir(cleanPath)
	if err != nil {
		return nil, fmt.Errorf("Dizin okunamadı '%s': %w", cleanPath, err)
	}

	items := make([]LocalItem, 0, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		items = append(items, LocalItem{
			Name:    entry.Name(),
			Path:    filepath.Join(cleanPath, entry.Name()),
			IsDir:   entry.IsDir(),
			Size:    info.Size(),
			ModTime: info.ModTime().Format(time.RFC3339),
		})
	}
	return items, nil
}

// SearchLocalPaths searches for files and folders inside given local rootPaths recursively matching query
func (a *App) SearchLocalPaths(rootPaths []string, query string, maxResults int) ([]LocalItem, error) {
	query = strings.TrimSpace(strings.ToLower(query))
	if query == "" {
		return []LocalItem{}, nil
	}
	if maxResults <= 0 || maxResults > 500 {
		maxResults = 200
	}

	results := make([]LocalItem, 0)

	for _, rootPath := range rootPaths {
		rootPath = filepath.Clean(strings.TrimSpace(rootPath))
		if rootPath == "" {
			continue
		}

		stat, err := os.Stat(rootPath)
		if err != nil {
			continue
		}

		// If rootPath is a single file
		if !stat.IsDir() {
			if strings.Contains(strings.ToLower(stat.Name()), query) {
				results = append(results, LocalItem{
					Name:    stat.Name(),
					Path:    rootPath,
					IsDir:   false,
					Size:    stat.Size(),
					ModTime: stat.ModTime().Format(time.RFC3339),
				})
			}
			continue
		}

		// If rootPath is a directory, walk it recursively with loop prevention
		visitedDirs := make(map[string]bool)
		if absRoot, err := filepath.Abs(rootPath); err == nil {
			visitedDirs[strings.ToLower(absRoot)] = true
		}

		err = filepath.WalkDir(rootPath, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // Skip unreadable items
			}

			// Don't match the root directory itself
			if path == rootPath {
				return nil
			}

			// Prevent symlink / directory loops
			if d.IsDir() {
				if abs, err := filepath.Abs(path); err == nil {
					lowerAbs := strings.ToLower(abs)
					if visitedDirs[lowerAbs] {
						return filepath.SkipDir
					}
					visitedDirs[lowerAbs] = true
				}
			} else if d.Type()&fs.ModeSymlink != 0 {
				if realTarget, err := filepath.EvalSymlinks(path); err == nil {
					if targetStat, err := os.Stat(realTarget); err == nil && targetStat.IsDir() {
						if targetAbs, err := filepath.Abs(realTarget); err == nil {
							if visitedDirs[strings.ToLower(targetAbs)] {
								return nil // Skip circular symlink
							}
						}
					}
				}
			}

			name := d.Name()
			if strings.Contains(strings.ToLower(name), query) {
				info, err := d.Info()
				size := int64(0)
				modTime := ""
				if err == nil {
					size = info.Size()
					modTime = info.ModTime().Format(time.RFC3339)
				}
				results = append(results, LocalItem{
					Name:    name,
					Path:    path,
					IsDir:   d.IsDir(),
					Size:    size,
					ModTime: modTime,
				})

				if len(results) >= maxResults {
					return filepath.SkipAll
				}
			}
			return nil
		})
		if err != nil && err != filepath.SkipAll {
			a.LogToUI("WARNING", fmt.Sprintf("Yerel arama sırasında hata (%s): %v", rootPath, err))
		}

		if len(results) >= maxResults {
			break
		}
	}

	return results, nil
}

// GetConfig loads settings
func (a *App) GetConfig() (*config.AppConfig, error) {
	return config.LoadConfig()
}

// SaveConfig saves all settings including selectedLanguage, upload target ID/name, local upload paths, active tab, and Gmail settings
func (a *App) SaveConfig(cfg config.AppConfig) error {
	if cfg.UploadLocalPaths == nil {
		cfg.UploadLocalPaths = make([]string, 0)
	}
	if cfg.DownloadSelectedTargets == nil {
		cfg.DownloadSelectedTargets = make(map[string]config.DownloadTargetItem)
	}
	if cfg.UploadTargetDriveID == "" {
		cfg.UploadTargetDriveID = "root"
		cfg.UploadTargetDriveName = "Google Drive Kök (root)"
	}
	if cfg.SelectedLanguage == "" {
		cfg.SelectedLanguage = "tr"
	}

	a.minimizeToTray.Store(cfg.MinimizeToTray)
	a.enableNotifications.Store(cfg.EnableNotifications)

	if cfg.LogLevel == "" {
		cfg.LogLevel = "normal"
	}
	a.logLevel.Store(cfg.LogLevel)

	if a.fileLogger != nil {
		a.fileLogger.SetEnabled(cfg.EnableFileLogging)
		if strings.EqualFold(cfg.LogLevel, "debug") {
			a.fileLogger.SetMinLevel("DEBUG")
		} else {
			a.fileLogger.SetMinLevel("INFO")
		}
	}

	a.LogToUI("INFO", fmt.Sprintf("Yapılandırma kaydedildi (Dil: '%s', İndirme Klasörü ID: '%s', Yükleme Drive: '%s', Yüklenecek Klasörler: %d adet, Sekme: '%s')", cfg.SelectedLanguage, cfg.DriveFolderID, cfg.UploadTargetDriveName, len(cfg.UploadLocalPaths), cfg.ActiveTab))
	return config.SaveConfig(&cfg)
}

// GetLanguageFile reads external lang/lang_XX.json dictionary first (so user edits take effect immediately),
// and falls back to embedded dictionary if disk files are missing.
func (a *App) GetLanguageFile(langCode string) (string, error) {
	if langCode == "" {
		langCode = "tr"
	}

	// 1. FIRST PRIORITY: Read DISK file (User's custom edits in lang/*.json take immediate effect!)
	fileName := fmt.Sprintf("lang/lang_%s.json", langCode)
	bytes, err := os.ReadFile(fileName)
	if err != nil {
		exePath, exeErr := os.Executable()
		if exeErr == nil {
			fileName = filepath.Join(filepath.Dir(exePath), "lang", fmt.Sprintf("lang_%s.json", langCode))
			bytes, err = os.ReadFile(fileName)
		}
	}
	if err == nil && len(bytes) > 0 {
		return string(bytes), nil
	}

	// 2. SECOND PRIORITY (FALLBACK): Read EMBEDDED dictionary if disk file is missing/deleted
	embedBytes, embedErr := langFS.ReadFile(fmt.Sprintf("lang/lang_%s.json", langCode))
	if embedErr == nil {
		return string(embedBytes), nil
	}

	return "", err
}

// EnsureAuthenticated initializes Drive & Gmail services if not done already
func (a *App) EnsureAuthenticated() bool {
	if a.srv != nil && a.gmailSrv != nil {
		return true
	}

	a.LogToUI("INFO", "Google Drive & Gmail servisleri doğrulanıyor...")
	srv, err := gdrive.GetDriveService(a.ctx, a.LogToUI)
	if err != nil {
		a.LogToUI("ERROR", fmt.Sprintf("Drive kimlik doğrulama başarısız: %v", err))
		return false
	}

	gmailSrv, err := gdrive.GetGmailService(a.ctx, a.LogToUI)
	if err != nil {
		a.LogToUI("ERROR", fmt.Sprintf("Gmail kimlik doğrulama başarısız: %v", err))
		return false
	}

	a.srv = srv
	a.gmailSrv = gmailSrv
	if a.ncManager != nil {
		a.ncManager.SetDriveService(srv)
	}
	a.syncEngine = gdrive.NewSyncEngine(a.srv, a.LogToUI, func(event string, data interface{}) {
		runtime.EventsEmit(a.ctx, event, data)
		if event == "sync:finished" {
			a.ShowNotification("Google Drive Senkronize Aracı", "Google Drive -> Yerel İndirme işlemi başarıyla tamamlandı.")
		}
	})
	a.uploadEngine = gdrive.NewUploadEngine(a.srv, a.LogToUI, func(event string, data interface{}) {
		runtime.EventsEmit(a.ctx, event, data)
		if event == "upload:finished" {
			a.ShowNotification("Google Drive Senkronize Aracı", "Yerel -> Google Drive Yükleme işlemi başarıyla tamamlandı.")
		}
	})
	a.compareEngine = gdrive.NewCompareEngine(a.srv, a.LogToUI)
	a.gmailEngine = gmail.NewGmailAttachmentEngine(a.gmailSrv, a.srv, a.LogToUI, func(event string, data interface{}) {
		runtime.EventsEmit(a.ctx, event, data)
		if event == "gmail:finished" {
			a.ShowNotification("Google Drive Senkronize Aracı", "Gmail eklerini kaydetme işlemi başarıyla tamamlandı.")
		}
	})
	return true
}

// CompareFolders performs recursive comparison between local folder and Google Drive folder
func (a *App) CompareFolders(localRootPath string, driveFolderID string) (*gdrive.CompareResult, error) {
	if !a.EnsureAuthenticated() {
		return nil, fmt.Errorf("Drive servisine bağlanılamadı.")
	}
	if localRootPath == "" {
		return nil, fmt.Errorf("Lütfen geçerli bir yerel klasör yolu belirtin.")
	}

	return a.compareEngine.CompareFolders(a.ctx, localRootPath, driveFolderID)
}

// SyncCompareUpload uploads explicit diff items directly to the target Drive folder, preserving relative subfolder structures.
func (a *App) SyncCompareUpload(localRootPath string, driveFolderID string, diffItems []gdrive.CompareItem) string {
	if !a.EnsureAuthenticated() {
		return "Drive servisine bağlanılamadı."
	}
	if a.uploadEngine != nil && a.uploadEngine.IsRunning() {
		return "Yükleme işlemi zaten çalışıyor."
	}
	if len(diffItems) == 0 {
		return "Yüklenecek farklı dosya bulunamadı."
	}
	if driveFolderID == "" {
		driveFolderID = "root"
	}

	cfg, err := config.LoadConfig()
	conflictMode := "always_overwrite"
	workerCount := 6
	maxSpeedMBps := 0
	if err == nil {
		if cfg.UploadConflictMode != "" {
			conflictMode = cfg.UploadConflictMode
		}
		if cfg.ConcurrentWorkers > 0 {
			workerCount = cfg.ConcurrentWorkers
		}
		if cfg.MaxSpeedMBps >= 0 {
			maxSpeedMBps = cfg.MaxSpeedMBps
		}
	}

	tasks := make([]gdrive.UploadTask, 0, len(diffItems))
	dirCount := 0

	for _, item := range diffItems {
		if item.IsDir {
			relDir := strings.ReplaceAll(item.RelativePath, "\\", "/")
			if relDir != "" && relDir != "." {
				driveID := a.uploadEngine.EnsureDriveFolder(driveFolderID, relDir)
				if driveID != "" {
					dirCount++
					a.LogToUI("INFO", fmt.Sprintf("Drive üzerinde klasör oluşturuldu/doğrulandı: '%s'", relDir))
				}
			}
			continue
		}

		filePath := item.LocalPath
		if filePath == "" && localRootPath != "" {
			filePath = filepath.Join(localRootPath, filepath.FromSlash(item.RelativePath))
		}

		fi, err := os.Stat(filePath)
		if err != nil {
			a.LogToUI("WARNING", fmt.Sprintf("Fark dosyası yerelde bulunamadı, atlanıyor: '%s'", filePath))
			continue
		}

		relDir := filepath.ToSlash(filepath.Dir(item.RelativePath))
		if relDir == "." {
			relDir = ""
		}

		tasks = append(tasks, gdrive.UploadTask{
			LocalPath:          filePath,
			FileName:           item.FileName,
			RelativeFolderPath: relDir,
			LocalSize:          fi.Size(),
			LocalMtime:         fi.ModTime(),
		})
	}

	if len(tasks) == 0 {
		if dirCount > 0 {
			a.LogToUI("INFO", fmt.Sprintf("Toplam %d adet klasör Drive üzerinde başarıyla oluşturuldu.", dirCount))
			a.uploadEngine.EmitFinish(int64(dirCount), int64(dirCount))
			return "OK"
		}
		return "Yüklenecek geçerli yerel dosya veya klasör bulunamadı."
	}

	a.LogToUI("INFO", fmt.Sprintf("Karşılaştırma Fark Yüklemesi başlatılıyor: %d dosya (Hedef Drive ID: %s, Worker: %d)...", len(tasks), driveFolderID, workerCount))
	a.uploadEngine.StartUploadExplicitTasks(a.ctx, tasks, driveFolderID, conflictMode, workerCount, maxSpeedMBps)
	return "OK"
}

// SyncCompareDownload downloads explicit diff items directly to localRootPath, preserving relative subfolder structures.
func (a *App) SyncCompareDownload(localRootPath string, driveFolderID string, diffItems []gdrive.CompareItem) string {
	if !a.EnsureAuthenticated() {
		return "Drive servisine bağlanılamadı."
	}
	if a.syncEngine != nil && a.syncEngine.IsRunning() {
		return "İndirme işlemi zaten çalışıyor."
	}
	if len(diffItems) == 0 {
		return "İndirilecek farklı dosya bulunamadı."
	}
	if localRootPath == "" {
		return "Lütfen yerel hedef klasör yolunu belirtin."
	}

	cfg, err := config.LoadConfig()
	workerCount := 6
	maxSpeedMBps := 0
	conflictMode := "always_overwrite"
	if err == nil {
		if cfg.DownloadConflictMode != "" {
			conflictMode = cfg.DownloadConflictMode
		}
		if cfg.ConcurrentWorkers > 0 {
			workerCount = cfg.ConcurrentWorkers
		}
		if cfg.MaxSpeedMBps >= 0 {
			maxSpeedMBps = cfg.MaxSpeedMBps
		}
	}
	a.syncEngine.ConflictMode = conflictMode

	tasks := make([]gdrive.DownloadTask, 0, len(diffItems))
	dirCount := 0

	for _, item := range diffItems {
		if item.IsDir {
			targetDirPath := filepath.Join(localRootPath, filepath.FromSlash(item.RelativePath))
			if err := os.MkdirAll(targetDirPath, 0755); err == nil {
				dirCount++
				a.LogToUI("INFO", fmt.Sprintf("Yerel klasör oluşturuldu: '%s'", targetDirPath))
			}
			continue
		}

		targetLocalPath := filepath.Join(localRootPath, filepath.FromSlash(item.RelativePath))
		cleanName := gdrive.SanitizeFileName(item.FileName)
		exportMime, ext, isWorkspace := gdrive.GetGoogleWorkspaceExportInfo(item.MimeType)
		if isWorkspace && !strings.HasSuffix(strings.ToLower(cleanName), ext) {
			cleanName += ext
			if !strings.HasSuffix(strings.ToLower(targetLocalPath), ext) {
				targetLocalPath += ext
			}
		}

		tasks = append(tasks, gdrive.DownloadTask{
			FileID:         item.DriveID,
			FileName:       cleanName,
			LocalPath:      targetLocalPath,
			DriveMtime:     item.DriveMtime,
			DriveSize:      item.DriveSize,
			MimeType:       item.MimeType,
			ExportMimeType: exportMime,
		})
	}

	if len(tasks) == 0 {
		if dirCount > 0 {
			a.LogToUI("INFO", fmt.Sprintf("Toplam %d adet klasör bilgisayarınızda başarıyla oluşturuldu.", dirCount))
			a.syncEngine.EmitFinish(int64(dirCount), int64(dirCount))
			return "OK"
		}
		return "İndirilecek geçerli Drive dosyası veya klasörü bulunamadı."
	}

	a.LogToUI("INFO", fmt.Sprintf("Karşılaştırma Fark İndirmesi başlatılıyor: %d dosya (Yerel Hedef: '%s', Worker: %d)...", len(tasks), localRootPath, workerCount))
	a.syncEngine.StartDownloadExplicitTasks(a.ctx, tasks, localRootPath, workerCount, maxSpeedMBps)
	return "OK"
}

// executeWithAuthRecovery runs a Drive operation with authentication check, debug logging, and automatic invalid_grant token recovery
func executeWithAuthRecovery[T any](a *App, debugMsg string, op func() (T, error)) (T, error) {
	if !a.EnsureAuthenticated() {
		var zero T
		return zero, fmt.Errorf("Drive servisine bağlanılamadı")
	}
	if debugMsg != "" {
		a.LogToUI("DEBUG", debugMsg)
	}
	res, err := op()
	if err != nil && strings.Contains(err.Error(), "invalid_grant") {
		a.LogToUI("WARNING", "OAuth token süresi dolmuş veya iptal edilmiş (invalid_grant). Oturum sıfırlanıp yeniden giriş isteniyor...")
		_ = gdrive.RemoveTokenFile()
		a.srv = nil
		if a.EnsureAuthenticated() {
			return op()
		}
	}
	return res, err
}

// GetSubfolders fetches immediate subfolders for Lazy Loading with invalid_grant auto-recovery
func (a *App) GetSubfolders(parentID string) ([]gdrive.DriveItem, error) {
	return executeWithAuthRecovery(a, fmt.Sprintf("Alt klasörler talep edildi (Parent ID: '%s')", parentID), func() ([]gdrive.DriveItem, error) {
		return gdrive.GetSubfolders(a.srv, parentID)
	})
}

// GetDriveItems fetches immediate folders and files for Tab 1 tree with invalid_grant auto-recovery
func (a *App) GetDriveItems(parentID string) ([]gdrive.DriveItem, error) {
	return executeWithAuthRecovery(a, fmt.Sprintf("Drive öğeleri talep edildi (Parent ID: '%s')", parentID), func() ([]gdrive.DriveItem, error) {
		return gdrive.GetDriveItems(a.srv, parentID)
	})
}

// GetFolderDetails fetches folder info with invalid_grant auto-recovery
func (a *App) GetFolderDetails(folderID string) (*gdrive.DriveItem, error) {
	return executeWithAuthRecovery(a, fmt.Sprintf("Klasör detayları alınıyor (Folder ID: '%s')", folderID), func() (*gdrive.DriveItem, error) {
		return gdrive.GetFolderDetails(a.srv, folderID)
	})
}

// SearchDrive searches files/folders across the entire Google Drive recursively by name
func (a *App) SearchDrive(query string, foldersOnly bool) ([]gdrive.DriveItem, error) {
	return executeWithAuthRecovery(a, fmt.Sprintf("Drive derin araması yapılıyor (Sorgu: '%s', Klasörler: %v)", query, foldersOnly), func() ([]gdrive.DriveItem, error) {
		return gdrive.SearchDriveItems(a.srv, query, foldersOnly, 100)
	})
}

func getCautionSuffixByLang(lang string) string {
	switch lang {
	case "en":
		return "attention"
	case "de":
		return "achtung"
	case "es":
		return "atencion"
	case "fr":
		return "attention"
	case "ru":
		return "vnimanie"
	case "ar":
		return "intibah"
	case "el":
		return "prosoxi"
	case "fa":
		return "tavajjoh"
	default:
		return "dikkat"
	}
}

// StartSync starts parallel streaming sync with folder targets preserving relative paths (GDrive -> Local)
func (a *App) StartSync(targets []gdrive.FolderTarget, localBasePath string) string {
	if !a.EnsureAuthenticated() {
		return "Drive servisine bağlanılamadı."
	}
	if len(targets) == 0 {
		return "Lütfen senkronize etmek için en az bir klasör seçin."
	}
	if localBasePath == "" {
		return "Lütfen yerel senkronizasyon yolunu belirtin."
	}

	if a.syncEngine != nil && a.syncEngine.IsRunning() {
		return "İndirme işlemi zaten çalışıyor."
	}

	cfg, err := config.LoadConfig()
	cautionSuffix := "dikkat"
	conflictMode := "smart_skip"
	workerCount := 6
	maxSpeedMBps := 0
	if err == nil {
		if cfg.SelectedLanguage != "" {
			cautionSuffix = getCautionSuffixByLang(cfg.SelectedLanguage)
		}
		if cfg.DownloadConflictMode != "" {
			conflictMode = cfg.DownloadConflictMode
		}
		if cfg.ConcurrentWorkers > 0 {
			workerCount = cfg.ConcurrentWorkers
		}
		if cfg.MaxSpeedMBps >= 0 {
			maxSpeedMBps = cfg.MaxSpeedMBps
		}
	}
	a.syncEngine.CautionSuffix = cautionSuffix
	a.syncEngine.ConflictMode = conflictMode

	speedLog := "Sınırsız"
	if maxSpeedMBps > 0 {
		speedLog = fmt.Sprintf("%d MB/s", maxSpeedMBps)
	}
	a.LogToUI("INFO", fmt.Sprintf("GDrive -> Lokal Senkronizasyon başlatılıyor... Seçilen Klasör Sayısı: %d, Yerel Yol: '%s' (Worker: %d, Hız: %s)", len(targets), localBasePath, workerCount, speedLog))
	a.syncEngine.StartSync(a.ctx, targets, localBasePath, workerCount, maxSpeedMBps)
	return "OK"
}

// StartUpload starts parallel streaming upload (Local -> GDrive) with custom selections filter
func (a *App) StartUpload(localPaths []string, rootTargetDriveFolderID string, customSelections map[string]map[string]bool) string {
	if !a.EnsureAuthenticated() {
		return "Drive servisine bağlanılamadı."
	}
	if len(localPaths) == 0 {
		return "Lütfen yüklenecek en az bir yerel klasör veya dosya seçin."
	}

	if a.uploadEngine != nil && a.uploadEngine.IsRunning() {
		return "Yükleme işlemi zaten çalışıyor."
	}

	cfg, err := config.LoadConfig()
	conflictMode := "smart_skip"
	workerCount := 6
	maxSpeedMBps := 0
	if err == nil {
		if cfg.UploadConflictMode != "" {
			conflictMode = cfg.UploadConflictMode
		}
		if cfg.ConcurrentWorkers > 0 {
			workerCount = cfg.ConcurrentWorkers
		}
		if cfg.MaxSpeedMBps >= 0 {
			maxSpeedMBps = cfg.MaxSpeedMBps
		}
	}

	speedLog := "Sınırsız"
	if maxSpeedMBps > 0 {
		speedLog = fmt.Sprintf("%d MB/s", maxSpeedMBps)
	}
	a.LogToUI("INFO", fmt.Sprintf("Lokal -> GDrive Yükleme başlatılıyor... Seçilen Yol Sayısı: %d (Hedef ID: %s, Çakışma Modu: %s, Worker: %d, Hız: %s)", len(localPaths), rootTargetDriveFolderID, conflictMode, workerCount, speedLog))
	a.uploadEngine.StartUpload(a.ctx, localPaths, rootTargetDriveFolderID, customSelections, conflictMode, workerCount, maxSpeedMBps)
	return "OK"
}

// PauseDownload pauses syncEngine (download)
func (a *App) PauseDownload() {
	if a.syncEngine != nil && a.syncEngine.IsRunning() {
		a.syncEngine.Pause()
	}
}

// ResumeDownload resumes syncEngine (download)
func (a *App) ResumeDownload() {
	if a.syncEngine != nil && a.syncEngine.IsRunning() {
		a.syncEngine.Resume()
	}
}

// StopDownload stops syncEngine (download)
func (a *App) StopDownload() {
	if a.syncEngine != nil && a.syncEngine.IsRunning() {
		a.syncEngine.Stop()
	}
}

// PauseUpload pauses uploadEngine (upload)
func (a *App) PauseUpload() {
	if a.uploadEngine != nil && a.uploadEngine.IsRunning() {
		a.uploadEngine.Pause()
	}
}

// ResumeUpload resumes uploadEngine (upload)
func (a *App) ResumeUpload() {
	if a.uploadEngine != nil && a.uploadEngine.IsRunning() {
		a.uploadEngine.Resume()
	}
}

// StopUpload stops uploadEngine (upload)
func (a *App) StopUpload() {
	if a.uploadEngine != nil && a.uploadEngine.IsRunning() {
		a.uploadEngine.Stop()
	}
}

// PauseSync pauses sync or upload
func (a *App) PauseSync() {
	if a.syncEngine != nil && a.syncEngine.IsRunning() {
		a.syncEngine.Pause()
	}
	if a.uploadEngine != nil && a.uploadEngine.IsRunning() {
		a.uploadEngine.Pause()
	}
}

// ResumeSync resumes sync or upload
func (a *App) ResumeSync() {
	if a.syncEngine != nil && a.syncEngine.IsRunning() {
		a.syncEngine.Resume()
	}
	if a.uploadEngine != nil && a.uploadEngine.IsRunning() {
		a.uploadEngine.Resume()
	}
}

// StopSync stops sync or upload
func (a *App) StopSync() {
	if a.syncEngine != nil && a.syncEngine.IsRunning() {
		a.syncEngine.Stop()
	}
	if a.uploadEngine != nil && a.uploadEngine.IsRunning() {
		a.uploadEngine.Stop()
	}
}

// GetSyncState returns running/paused state of either engine
func (a *App) GetSyncState() map[string]interface{} {
	isRunning := false
	isPaused := false

	if a.syncEngine != nil && a.syncEngine.IsRunning() {
		isRunning = true
		isPaused = a.syncEngine.IsPaused()
	} else if a.uploadEngine != nil && a.uploadEngine.IsRunning() {
		isRunning = true
		isPaused = a.uploadEngine.IsPaused()
	}

	return map[string]interface{}{
		"is_running": isRunning,
		"is_paused":  isPaused,
	}
}

// StartGmailAttachmentSave begins downloading email attachments to Google Drive
func (a *App) StartGmailAttachmentSave(cfg gmail.GmailAttachmentConfig) error {
	if _, err := os.Stat(gdrive.GetTokenFilePath()); os.IsNotExist(err) {
		a.srv = nil
		a.gmailSrv = nil
	}

	if !a.EnsureAuthenticated() {
		return fmt.Errorf("Google Drive veya Gmail servisine bağlanılamadı.")
	}

	if a.gmailEngine != nil && a.gmailEngine.IsRunning() {
		return fmt.Errorf("Gmail ek kaydetme işlemi zaten çalışıyor.")
	}

	a.gmailEngine.UpdateServices(a.gmailSrv, a.srv)
	a.gmailEngine.StartSaveAttachments(a.ctx, cfg)
	return nil
}

// PauseGmailAttachmentSave pauses the active Gmail saver process
func (a *App) PauseGmailAttachmentSave() {
	if a.gmailEngine != nil && a.gmailEngine.IsRunning() {
		a.gmailEngine.Pause()
	}
}

// ResumeGmailAttachmentSave resumes the paused Gmail saver process
func (a *App) ResumeGmailAttachmentSave() {
	if a.gmailEngine != nil && a.gmailEngine.IsRunning() {
		a.gmailEngine.Resume()
	}
}

// StopGmailAttachmentSave halts the active Gmail saver process
func (a *App) StopGmailAttachmentSave() {
	if a.gmailEngine != nil && a.gmailEngine.IsRunning() {
		a.gmailEngine.Stop()
	}
}

// GetGmailSaveState returns running/paused state of Gmail attachment engine
func (a *App) GetGmailSaveState() map[string]interface{} {
	isRunning := false
	isPaused := false

	if a.gmailEngine != nil && a.gmailEngine.IsRunning() {
		isRunning = true
		isPaused = a.gmailEngine.IsPaused()
	}

	return map[string]interface{}{
		"is_running": isRunning,
		"is_paused":  isPaused,
	}
}

// GetAllEngineStates returns independent state of all 3 engines
func (a *App) GetAllEngineStates() map[string]interface{} {
	isDownloadRunning := (a.syncEngine != nil && a.syncEngine.IsRunning())
	isDownloadPaused := (a.syncEngine != nil && a.syncEngine.IsPaused())

	isUploadRunning := (a.uploadEngine != nil && a.uploadEngine.IsRunning())
	isUploadPaused := (a.uploadEngine != nil && a.uploadEngine.IsPaused())

	isGmailRunning := (a.gmailEngine != nil && a.gmailEngine.IsRunning())
	isGmailPaused := (a.gmailEngine != nil && a.gmailEngine.IsPaused())

	return map[string]interface{}{
		"is_download_running": isDownloadRunning,
		"is_download_paused":  isDownloadPaused,
		"is_upload_running":   isUploadRunning,
		"is_upload_paused":     isUploadPaused,
		"is_gmail_running":    isGmailRunning,
		"is_gmail_paused":     isGmailPaused,
	}
}

// CreateDriveFolder creates a new folder in Google Drive under parentID
func (a *App) CreateDriveFolder(parentID string, folderName string) (*gdrive.DriveItem, error) {
	if !a.EnsureAuthenticated() {
		return nil, fmt.Errorf("Drive servisine bağlanılamadı")
	}
	a.LogToUI("INFO", fmt.Sprintf("Yeni Drive Klasörü Oluşturuluyor: '%s' (Hedef ID: %s)", folderName, parentID))
	item, err := gdrive.CreateDriveFolder(a.srv, parentID, folderName)
	if err != nil {
		a.LogToUI("ERROR", fmt.Sprintf("Klasör oluşturulurken hata: %v", err))
		return nil, err
	}
	a.LogToUI("INFO", fmt.Sprintf("Yeni Drive Klasörü Oluşturuldu: '%s' (ID: %s)", item.Name, item.ID))
	return item, nil
}

// RenameDriveFolder renames a folder in Google Drive
func (a *App) RenameDriveFolder(folderID string, newName string) error {
	if !a.EnsureAuthenticated() {
		return fmt.Errorf("Drive servisine bağlanılamadı")
	}
	a.LogToUI("INFO", fmt.Sprintf("Drive Klasörü Yeniden Adlandırılıyor (ID: %s) -> '%s'", folderID, newName))
	item, err := gdrive.RenameDriveFolder(a.srv, folderID, newName)
	if err != nil {
		a.LogToUI("ERROR", fmt.Sprintf("Klasör yeniden adlandırılırken hata: %v", err))
		return err
	}
	a.LogToUI("INFO", fmt.Sprintf("Drive Klasörü Başarıyla Yeniden Adlandırıldı: '%s' (ID: %s)", item.Name, item.ID))
	return nil
}

// --- NCOMMANDER WAILS API METHODS ---

// NCGetDrives returns all available local Windows drives
func (a *App) NCGetDrives() []ncommander.FileEntry {
	if a.ncManager == nil {
		return ncommander.GetDrives()
	}
	return a.ncManager.GetDrives()
}

// NCListEntries lists files and folders for the given source kind and path
func (a *App) NCListEntries(sourceKind string, targetPath string) ([]ncommander.FileEntry, error) {
	if strings.EqualFold(sourceKind, string(ncommander.SourceGDrive)) {
		if !a.EnsureAuthenticated() {
			return nil, fmt.Errorf("Google Drive bağlantısı kurulamadı")
		}
	}
	return a.ncManager.ListEntries(a.ctx, sourceKind, targetPath)
}

// NCStartCopy starts multi-worker concurrent copy between sources
func (a *App) NCStartCopy(srcKind string, items []string, targetKind string, targetDir string, conflictAction string, workerCount int, maxSpeedMBps int) error {
	if strings.EqualFold(srcKind, string(ncommander.SourceGDrive)) || strings.EqualFold(targetKind, string(ncommander.SourceGDrive)) {
		if !a.EnsureAuthenticated() {
			return fmt.Errorf("Google Drive bağlantısı kurulamadı")
		}
	}

	return a.ncManager.StartTransfer(
		a.ctx,
		ncommander.OpCopy,
		srcKind,
		items,
		targetKind,
		targetDir,
		ncommander.ConflictAction(conflictAction),
		workerCount,
		maxSpeedMBps,
	)
}

// NCStartMove starts multi-worker concurrent move between sources
func (a *App) NCStartMove(srcKind string, items []string, targetKind string, targetDir string, conflictAction string, workerCount int, maxSpeedMBps int) error {
	if strings.EqualFold(srcKind, string(ncommander.SourceGDrive)) || strings.EqualFold(targetKind, string(ncommander.SourceGDrive)) {
		if !a.EnsureAuthenticated() {
			return fmt.Errorf("Google Drive bağlantısı kurulamadı")
		}
	}

	return a.ncManager.StartTransfer(
		a.ctx,
		ncommander.OpMove,
		srcKind,
		items,
		targetKind,
		targetDir,
		ncommander.ConflictAction(conflictAction),
		workerCount,
		maxSpeedMBps,
	)
}

// NCPauseTransfer pauses running NCommander transfer
func (a *App) NCPauseTransfer() {
	if a.ncManager != nil {
		a.ncManager.Pause()
	}
}

// NCResumeTransfer resumes paused NCommander transfer
func (a *App) NCResumeTransfer() {
	if a.ncManager != nil {
		a.ncManager.Resume()
	}
}

// NCStopTransfer stops active NCommander transfer
func (a *App) NCStopTransfer() {
	if a.ncManager != nil {
		a.ncManager.Stop()
	}
}

// NCGetTransferStatus returns summary of NCommander transfer
func (a *App) NCGetTransferStatus() ncommander.TransferStatusSummary {
	if a.ncManager != nil {
		return a.ncManager.GetTransferStatus()
	}
	return ncommander.TransferStatusSummary{}
}

// Backward-compatible wrappers for older call signatures
func (a *App) NCCopy(srcKind string, items []string, targetKind string, targetDir string, conflictAction string) error {
	return a.NCStartCopy(srcKind, items, targetKind, targetDir, conflictAction, 4, 0)
}

func (a *App) NCMove(srcKind string, items []string, targetKind string, targetDir string, conflictAction string) error {
	return a.NCStartMove(srcKind, items, targetKind, targetDir, conflictAction, 4, 0)
}

func (a *App) NCCancelOperation() {
	a.NCStopTransfer()
}

// NCDelete deletes items from the specified source (local, gdrive, ftp, sftp)
func (a *App) NCDelete(sourceKind string, items []string) error {
	if a.ncManager == nil {
		return fmt.Errorf("NCommander başlatılamadı")
	}
	if strings.EqualFold(sourceKind, string(ncommander.SourceGDrive)) {
		if !a.EnsureAuthenticated() {
			return fmt.Errorf("Google Drive bağlantısı kurulamadı")
		}
	}
	a.LogToUI("INFO", fmt.Sprintf("NCommander: Siliniyor (%s, %d öğe)...", sourceKind, len(items)))
	err := a.ncManager.Delete(a.ctx, sourceKind, items)
	if err != nil {
		a.LogToUI("ERROR", fmt.Sprintf("NCommander silme hatası: %v", err))
		return err
	}
	a.LogToUI("INFO", fmt.Sprintf("NCommander: Silme işlemi tamamlandı (%d öğe)", len(items)))
	return nil
}

// NCCreateFolder creates a new folder in the specified source and path
func (a *App) NCCreateFolder(sourceKind string, parentPath string, name string) error {
	if a.ncManager == nil {
		return fmt.Errorf("NCommander başlatılamadı")
	}
	if strings.EqualFold(sourceKind, string(ncommander.SourceGDrive)) {
		if !a.EnsureAuthenticated() {
			return fmt.Errorf("Google Drive bağlantısı kurulamadı")
		}
	}
	a.LogToUI("INFO", fmt.Sprintf("NCommander: Klasör oluşturuluyor: '%s' (%s, %s)...", name, sourceKind, parentPath))
	err := a.ncManager.CreateFolder(a.ctx, sourceKind, parentPath, name)
	if err != nil {
		a.LogToUI("ERROR", fmt.Sprintf("NCommander klasör oluşturma hatası: %v", err))
		return err
	}
	a.LogToUI("INFO", fmt.Sprintf("NCommander: Klasör oluşturuldu: '%s'", name))
	return nil
}

// NCRename renames a file or folder in the specified source and path
func (a *App) NCRename(sourceKind string, oldPath string, newName string) error {
	if a.ncManager == nil {
		return fmt.Errorf("NCommander başlatılamadı")
	}
	if strings.EqualFold(sourceKind, string(ncommander.SourceGDrive)) {
		if !a.EnsureAuthenticated() {
			return fmt.Errorf("Google Drive bağlantısı kurulamadı")
		}
	}
	trimmed := strings.TrimSpace(newName)
	if trimmed == "" {
		return fmt.Errorf("yeni isim boş olamaz")
	}
	return a.ncManager.Rename(a.ctx, sourceKind, oldPath, trimmed)
}

// NCOpenFile opens file using default operating system application or web URL
func (a *App) NCOpenFile(sourceKind string, itemPath string) error {
	if strings.EqualFold(sourceKind, string(ncommander.SourceGDrive)) {
		if !a.EnsureAuthenticated() {
			return fmt.Errorf("Google Drive bağlantısı kurulamadı")
		}
	}
	return a.ncManager.OpenFile(a.ctx, sourceKind, itemPath)
}

// NCGetContent retrieves text content for F3 View modal
func (a *App) NCGetContent(sourceKind string, itemPath string) (string, error) {
	if strings.EqualFold(sourceKind, string(ncommander.SourceGDrive)) {
		if !a.EnsureAuthenticated() {
			return "", fmt.Errorf("Google Drive bağlantısı kurulamadı")
		}
	}
	return a.ncManager.GetContent(a.ctx, sourceKind, itemPath)
}

// NCGetPreview retrieves rich preview data (image, docx text, text, hex) for F3 View modal
func (a *App) NCGetPreview(sourceKind string, itemPath string) (*ncommander.FilePreview, error) {
	if strings.EqualFold(sourceKind, string(ncommander.SourceGDrive)) {
		if !a.EnsureAuthenticated() {
			return nil, fmt.Errorf("Google Drive bağlantısı kurulamadı")
		}
	}
	return a.ncManager.GetPreview(a.ctx, sourceKind, itemPath)
}

// NCSaveContent saves edited text content for F4 Edit modal
func (a *App) NCSaveContent(sourceKind string, itemPath string, content string) error {
	if strings.EqualFold(sourceKind, string(ncommander.SourceGDrive)) {
		if !a.EnsureAuthenticated() {
			return fmt.Errorf("Google Drive bağlantısı kurulamadı")
		}
	}
	return a.ncManager.SaveContent(a.ctx, sourceKind, itemPath, content)
}

// NCCompare compares left and right panel entries
func (a *App) NCCompare(leftItems []ncommander.FileEntry, rightItems []ncommander.FileEntry) map[string][]ncommander.FileEntry {
	leftDiff, rightDiff := ncommander.CompareDirectories(leftItems, rightItems)
	return map[string][]ncommander.FileEntry{
		"left_differing":  leftDiff,
		"right_differing": rightDiff,
	}
}

// NCTestRemoteConnection tests connectivity to remote FTP/SFTP server
func (a *App) NCTestRemoteConnection(profile config.RemoteServerProfile) (bool, error) {
	if a.ncManager == nil {
		return false, fmt.Errorf("NCommander başlatılamadı")
	}
	a.LogToUI("INFO", fmt.Sprintf("NCommander: Uzak sunucu bağlantısı test ediliyor (%s: %s@%s:%d)...", strings.ToUpper(profile.Protocol), profile.Username, profile.Host, profile.Port))
	ok, err := a.ncManager.TestConnection(a.ctx, profile)
	if err != nil {
		a.LogToUI("ERROR", fmt.Sprintf("NCommander uzak sunucu bağlantı hatası: %v", err))
		return false, err
	}
	a.LogToUI("INFO", "NCommander: Uzak sunucu bağlantısı başarılı!")
	return ok, nil
}

// NCSaveRemoteProfile saves or updates an FTP/SFTP connection profile
func (a *App) NCSaveRemoteProfile(profile config.RemoteServerProfile) error {
	cfg, err := config.LoadConfig()
	if err != nil {
		return err
	}

	if profile.ID == "" {
		profile.ID = fmt.Sprintf("remote_%d", time.Now().UnixNano())
	}

	found := false
	for i, p := range cfg.RemoteProfiles {
		if p.ID == profile.ID {
			cfg.RemoteProfiles[i] = profile
			found = true
			break
		}
	}
	if !found {
		cfg.RemoteProfiles = append(cfg.RemoteProfiles, profile)
	}

	if a.ncManager != nil {
		a.ncManager.RegisterRemoteProfile(profile)
	}

	a.LogToUI("INFO", fmt.Sprintf("NCommander: Uzak sunucu profili kaydedildi: '%s' (%s)", profile.Name, profile.Host))
	return config.SaveConfig(cfg)
}

// NCGetRemoteProfiles returns all saved remote connection profiles
func (a *App) NCGetRemoteProfiles() []config.RemoteServerProfile {
	cfg, err := config.LoadConfig()
	if err != nil || cfg.RemoteProfiles == nil {
		return []config.RemoteServerProfile{}
	}
	return cfg.RemoteProfiles
}

// NCDeleteRemoteProfile deletes a saved remote profile
func (a *App) NCDeleteRemoteProfile(profileID string) error {
	cfg, err := config.LoadConfig()
	if err != nil {
		return err
	}

	updated := make([]config.RemoteServerProfile, 0)
	for _, p := range cfg.RemoteProfiles {
		if p.ID != profileID {
			updated = append(updated, p)
		}
	}
	cfg.RemoteProfiles = updated

	if a.ncManager != nil {
		a.ncManager.RemoveRemoteProfile(profileID)
	}

	a.LogToUI("INFO", fmt.Sprintf("NCommander: Uzak sunucu profili silindi (%s)", profileID))
	return config.SaveConfig(cfg)
}

// NCConnectRemote registers and activates a remote source
func (a *App) NCConnectRemote(profile config.RemoteServerProfile) (string, error) {
	if a.ncManager == nil {
		return "", fmt.Errorf("NCommander başlatılamadı")
	}

	if profile.ID == "" {
		profile.ID = fmt.Sprintf("remote_%d", time.Now().UnixNano())
	}

	a.ncManager.RegisterRemoteProfile(profile)
	root := profile.RootPath
	if root == "" {
		root = "/"
	}
	a.LogToUI("INFO", fmt.Sprintf("NCommander: Uzak sunucuya bağlanıldı: '%s' (%s:%d)", profile.Name, profile.Host, profile.Port))
	return root, nil
}



