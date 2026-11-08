package main

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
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

const AppVersion = "2.4.1"

func (a *App) GetAppVersion() string {
	return AppVersion
}

type SetupStatus struct {
	HasCredentials bool   `json:"has_credentials"`
	HasAccounts    bool   `json:"has_accounts"`
	DefaultLang    string `json:"default_lang"`
	AppVersion     string `json:"app_version"`
	BaseDir        string `json:"base_dir"`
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
	ctx                 context.Context
	srv                 *drive.Service
	gmailSrv            *gmailapi.Service
	syncEngine          *gdrive.SyncEngine
	uploadEngine        *gdrive.UploadEngine
	compareEngine       *gdrive.CompareEngine
	dedupEngine         *gdrive.DedupEngine
	gmailEngine         *gmail.GmailAttachmentEngine
	fileLogger          *logger.FileLogger
	trayManager         *tray.TrayManager
	ncManager           *ncommander.Manager
	accountManager      *gdrive.AccountManager
	globalRateLimiter   *gdrive.RateLimiter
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

// BootstrapEnvironment initializes required runtime folders (lang/, logs/, tokens/) and extracts
// embedded language dictionaries to disk if running in a fresh standalone installation directory.
func (a *App) BootstrapEnvironment() {
	exe, err := os.Executable()
	baseDir := "."
	if err == nil {
		baseDir = filepath.Dir(exe)
	}

	// 1. Ensure required runtime directories exist
	langDir := filepath.Join(baseDir, "lang")
	logsDir := filepath.Join(baseDir, "logs")
	tokensDir := filepath.Join(baseDir, "tokens")

	_ = os.MkdirAll(langDir, 0755)
	_ = os.MkdirAll(logsDir, 0755)
	_ = os.MkdirAll(tokensDir, 0755)

	// 2. Extract embedded language JSON files to disk if missing
	if entries, readErr := fs.ReadDir(langFS, "lang"); readErr == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			targetPath := filepath.Join(langDir, entry.Name())
			if _, statErr := os.Stat(targetPath); os.IsNotExist(statErr) {
				if data, embErr := langFS.ReadFile("lang/" + entry.Name()); embErr == nil && len(data) > 0 {
					_ = os.WriteFile(targetPath, data, 0644)
				}
			}
		}
	}

	// 3. Write initial startup bootstrap log
	if a.fileLogger != nil {
		a.fileLogger.Log("INFO", fmt.Sprintf("GDrive Araçları v%s başlatıldı. Çalışma dizini: '%s'", AppVersion, baseDir))
	}
}

// GetSetupStatus returns the current readiness status of the application credentials, accounts, and environment.
func (a *App) GetSetupStatus() SetupStatus {
	exe, err := os.Executable()
	baseDir := "."
	if err == nil {
		baseDir = filepath.Dir(exe)
	}

	hasCreds := gdrive.CheckCredentialsExist()
	hasAccs := false
	if a.accountManager != nil {
		hasAccs = len(a.accountManager.GetAccounts()) > 0
	}

	defLang := "tr"
	if cfg, _ := config.LoadConfig(); cfg != nil && cfg.SelectedLanguage != "" {
		defLang = cfg.SelectedLanguage
	}

	return SetupStatus{
		HasCredentials: hasCreds,
		HasAccounts:    hasAccs,
		DefaultLang:    defLang,
		AppVersion:     AppVersion,
		BaseDir:        baseDir,
	}
}

// SelectAndImportCredentialsFile displays an OS file dialog for credentials.json, validates its Google OAuth format, and saves it.
func (a *App) SelectAndImportCredentialsFile() (bool, error) {
	if a.ctx == nil {
		return false, fmt.Errorf("uygulama henüz hazır değil")
	}

	selectedFile, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Google Cloud credentials.json Dosyasını Seçin",
		Filters: []runtime.FileFilter{
			{
				DisplayName: "JSON Dosyaları (*.json)",
				Pattern:     "*.json",
			},
		},
	})
	if err != nil {
		return false, err
	}
	if selectedFile == "" {
		return false, nil // user cancelled dialog
	}

	data, err := os.ReadFile(selectedFile)
	if err != nil {
		a.LogToUI("ERROR", fmt.Sprintf("credentials dosyası okunamadı: %v", err))
		return false, fmt.Errorf("seçilen dosya okunamadı: %w", err)
	}

	targetPath, err := gdrive.ValidateAndSaveCredentials(data)
	if err != nil {
		a.LogToUI("ERROR", fmt.Sprintf("Geçersiz credentials.json formatı: %v", err))
		return false, err
	}

	a.LogToUI("INFO", fmt.Sprintf("✅ Google OAuth credentials.json başarıyla içe aktarıldı: %s", targetPath))
	return true, nil
}

// OpenGoogleCloudConsole opens the Google Cloud API Credentials dashboard in the default browser.
func (a *App) OpenGoogleCloudConsole() {
	if a.ctx != nil {
		runtime.BrowserOpenURL(a.ctx, "https://console.cloud.google.com/apis/credentials")
	}
}

// OpenWorkingFolder opens the specified subfolder or application root in the operating system's file explorer.
func (a *App) OpenWorkingFolder(folderName string) error {
	exe, err := os.Executable()
	baseDir := "."
	if err == nil {
		baseDir = filepath.Dir(exe)
	}

	target := baseDir
	switch folderName {
	case "logs":
		target = filepath.Join(baseDir, "logs")
	case "tokens":
		target = filepath.Join(baseDir, "tokens")
	case "lang":
		target = filepath.Join(baseDir, "lang")
	default:
		target = baseDir
	}

	_ = os.MkdirAll(target, 0755)

	if goruntime.GOOS == "windows" {
		localApp := os.Getenv("LOCALAPPDATA")
		if localApp != "" {
			vPath := filepath.Join(localApp, "VirtualStore", strings.TrimPrefix(target, filepath.VolumeName(target)))
			if fi, err := os.Stat(vPath); err == nil && fi.IsDir() {
				target = vPath
			}
		}
	}

	var cmd *exec.Cmd
	switch goruntime.GOOS {
	case "windows":
		cmd = exec.Command("explorer", target)
	case "darwin":
		cmd = exec.Command("open", target)
	default: // linux, bsd, etc.
		cmd = exec.Command("xdg-open", target)
	}
	return cmd.Start()
}

// NewApp creates a new App application struct
func NewApp() *App {
	cfg, _ := config.LoadConfig()
	enabled := true
	minToTray := false
	enableNotif := true
	var initialBps int64
	if cfg != nil {
		enabled = cfg.EnableFileLogging
		minToTray = cfg.MinimizeToTray
		enableNotif = cfg.EnableNotifications
		if cfg.MaxSpeedMBps > 0 {
			initialBps = int64(cfg.MaxSpeedMBps) * 1024 * 1024
		}
	}

	app := &App{
		fileLogger:        logger.NewFileLogger(enabled),
		globalRateLimiter: gdrive.NewRateLimiter(initialBps),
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

	app.BootstrapEnvironment()

	app.accountManager = gdrive.NewAccountManager(app.LogToUI)
	app.ncManager = ncommander.NewManager(nil, app.LogToUI, func(event string, data interface{}) {
		if app.ctx != nil {
			runtime.EventsEmit(app.ctx, event, data)
		}
	})
	if app.ncManager != nil {
		app.ncManager.SetRateLimiter(app.globalRateLimiter)
	}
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
		if profiles, err := config.LoadRemoteProfiles(); err == nil && len(profiles) > 0 {
			for _, p := range profiles {
				a.ncManager.RegisterRemoteProfile(p)
			}
		}
		if a.accountManager != nil {
			for _, acc := range a.accountManager.GetAccounts() {
				go func(profile gdrive.GDriveAccountProfile) {
					srv, _, err := a.accountManager.GetServiceForAccount(a.ctx, profile.ID)
					if err == nil && srv != nil {
						a.ncManager.RegisterGDriveAccount(profile.ID, profile.Email, srv)
						if profile.IsDefault {
							a.srv = srv
							a.ncManager.SetDriveService(srv)
							if a.compareEngine == nil {
								a.compareEngine = gdrive.NewCompareEngine(srv, a.LogToUI)
							}
						}
					}
				}(acc)
			}
		}

		// Initialize SQLite persistent queue
		exe, err := os.Executable()
		baseDir := "."
		if err == nil {
			baseDir = filepath.Dir(exe)
		}
		dbPath := filepath.Join(baseDir, "queue.db")
		if initErr := a.ncManager.InitQueueDB(dbPath); initErr != nil {
			a.LogToUI("ERROR", fmt.Sprintf("NCommander SQLite veritabanı başlatılamadı: %v", initErr))
		} else {
			// Check for unfinished (PENDING or RUNNING) jobs from previous sessions
			if unrecovered, qErr := a.ncManager.GetUnfinishedJobs(); qErr == nil && len(unrecovered) > 0 {
				a.LogToUI("WARNING", fmt.Sprintf("NCommander: Önceki oturumdan kalan %d tamamlanmamış aktarım işi tespit edildi.", len(unrecovered)))
				runtime.EventsEmit(ctx, "nc:unrecovered_jobs", unrecovered)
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
			if tray.HasTraySupport() && a.minimizeToTray.Load() {
				if runtime.WindowIsMinimised(a.ctx) && a.isAppMinimized.CompareAndSwap(false, true) {
					runtime.WindowHide(a.ctx)
				}
			}
		}
	}()
}

// shutdown is called when the app closes
func (a *App) shutdown(ctx context.Context) {
	a.StopAllOperations()
	if a.ncManager != nil {
		if qdb := a.ncManager.GetQueueDB(); qdb != nil {
			_ = qdb.Checkpoint()
			_ = qdb.Close()
		}
	}
	if a.trayManager != nil {
		a.trayManager.Stop()
	}
}

// IsAnyOperationRunning checks if any background sync, upload, Gmail, or NCommander worker is active
func (a *App) IsAnyOperationRunning() bool {
	if a.uploadEngine != nil && a.uploadEngine.IsRunning() {
		return true
	}
	if a.syncEngine != nil && a.syncEngine.IsRunning() {
		return true
	}
	if a.gmailEngine != nil && a.gmailEngine.IsRunning() {
		return true
	}
	if a.ncManager != nil && a.ncManager.IsRunning() {
		return true
	}
	return false
}

// StopAllOperations gracefully stops all active background processes across all engines
func (a *App) StopAllOperations() {
	if a.uploadEngine != nil && a.uploadEngine.IsRunning() {
		a.uploadEngine.Stop()
	}
	if a.syncEngine != nil && a.syncEngine.IsRunning() {
		a.syncEngine.Stop()
	}
	if a.gmailEngine != nil && a.gmailEngine.IsRunning() {
		a.gmailEngine.Stop()
	}
	if a.ncManager != nil && a.ncManager.IsRunning() {
		a.ncManager.Stop()
	}
}

// beforeClose intercepts window close events and prompts the user if any operation is running
func (a *App) beforeClose(ctx context.Context) (prevent bool) {
	if a.IsAnyOperationRunning() {
		res, err := runtime.MessageDialog(ctx, runtime.MessageDialogOptions{
			Type:          runtime.QuestionDialog,
			Title:         "Aktif İşlem Devam Ediyor",
			Message:       "Arka planda devam eden dosya aktarım veya eşitleme işlemleri bulunmaktadır.\n\nUygulamayı yine de kapatmak istiyor musunuz?",
			Buttons:       []string{"Kapat", "Vazgeç"},
			DefaultButton: "Vazgeç",
			CancelButton:  "Vazgeç",
		})
		if err != nil || res != "Kapat" {
			return true // Do not close window
		}
		a.StopAllOperations()
		if a.ncManager != nil {
			if qdb := a.ncManager.GetQueueDB(); qdb != nil {
				_ = qdb.Checkpoint()
				_ = qdb.Close()
			}
		}
		return false
	}
	if a.ncManager != nil {
		if qdb := a.ncManager.GetQueueDB(); qdb != nil {
			_ = qdb.Checkpoint()
			_ = qdb.Close()
		}
	}
	return false
}

// RestoreFromTray unhides and restores the main application window
func (a *App) RestoreFromTray() {
	if a.ctx != nil {
		a.isAppMinimized.Store(false)
		runtime.WindowShow(a.ctx)
		runtime.WindowUnminimise(a.ctx)
	}
}

// MinimizeToTray manually hides the window into system tray if supported (Windows), or minimizes to taskbar.
func (a *App) MinimizeToTray() {
	if a.ctx != nil {
		if tray.HasTraySupport() && a.minimizeToTray.Load() {
			runtime.WindowHide(a.ctx)
			a.isAppMinimized.Store(true)
		} else {
			runtime.WindowMinimise(a.ctx)
		}
	}
}

// ShowNotification displays native desktop notification (Windows Tray / Linux notify-send) and emits event
func (a *App) ShowNotification(title string, message string) {
	if !a.enableNotifications.Load() {
		return
	}

	if a.trayManager != nil {
		a.trayManager.ShowNotification(title, message)
	}

	if a.ctx != nil {
		runtime.EventsEmit(a.ctx, "app:notification", map[string]string{
			"title":   title,
			"message": message,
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
	cfg.RemoteProfiles = nil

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

// GetFavorites loads favorites from favorites.json in the working directory
func (a *App) GetFavorites() (*config.FavoritesData, error) {
	return config.LoadFavorites()
}

// SaveFavorites saves favorites into favorites.json in the working directory
func (a *App) SaveFavorites(data config.FavoritesData) error {
	return config.SaveFavorites(&data)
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

// EnsureDriveAuthenticated initializes the primary Google Drive service and engines if not already initialized, without waiting for Gmail.
func (a *App) EnsureDriveAuthenticated() bool {
	if a.srv != nil {
		if a.compareEngine == nil {
			a.compareEngine = gdrive.NewCompareEngine(a.srv, a.LogToUI)
		}
		if a.syncEngine == nil {
			a.syncEngine = gdrive.NewSyncEngine(a.srv, a.LogToUI, func(event string, data interface{}) {
				runtime.EventsEmit(a.ctx, event, data)
				if event == "sync:finished" {
					a.ShowNotification("GDrive Araçları", "Google Drive -> Yerel İndirme işlemi başarıyla tamamlandı.")
				}
			})
		}
		if a.uploadEngine == nil {
			a.uploadEngine = gdrive.NewUploadEngine(a.srv, a.LogToUI, func(event string, data interface{}) {
				runtime.EventsEmit(a.ctx, event, data)
				if event == "upload:finished" {
					if a.ncManager != nil {
						a.ncManager.InvalidateAllGDriveCaches()
					}
					a.ShowNotification("GDrive Araçları", "Yerel -> Google Drive Yükleme işlemi başarıyla tamamlandı.")
				}
			})
		}
		if a.dedupEngine == nil {
			a.dedupEngine = gdrive.NewDedupEngine(a.srv, a.LogToUI, func(event string, data interface{}) {
				runtime.EventsEmit(a.ctx, event, data)
				if event == "dedup:finished" {
					if a.ncManager != nil {
						a.ncManager.InvalidateAllGDriveCaches()
					}
				}
			})
		}
		if a.syncEngine != nil {
			a.syncEngine.RateLimiter = a.globalRateLimiter
		}
		if a.uploadEngine != nil {
			a.uploadEngine.RateLimiter = a.globalRateLimiter
		}
		return true
	}

	a.LogToUI("INFO", "Google Drive servisi doğrulanıyor...")
	defaultTokenFile := gdrive.GetTokenFilePath()
	if a.accountManager != nil {
		defAcc := a.accountManager.GetDefaultAccount()
		if defAcc != nil && defAcc.TokenPath != "" {
			defaultTokenFile = defAcc.TokenPath
		}
	}

	srv, err := gdrive.GetDriveServiceWithTokenFile(a.ctx, defaultTokenFile, a.LogToUI)
	if err != nil {
		a.LogToUI("ERROR", fmt.Sprintf("Drive kimlik doğrulama başarısız: %v", err))
		return false
	}

	a.srv = srv
	if a.ncManager != nil {
		a.ncManager.SetDriveService(srv)
	}
	a.compareEngine = gdrive.NewCompareEngine(a.srv, a.LogToUI)
	a.syncEngine = gdrive.NewSyncEngine(a.srv, a.LogToUI, func(event string, data interface{}) {
		runtime.EventsEmit(a.ctx, event, data)
		if event == "sync:finished" {
			a.ShowNotification("GDrive Araçları", "Google Drive -> Yerel İndirme işlemi başarıyla tamamlandı.")
		}
	})
	a.uploadEngine = gdrive.NewUploadEngine(a.srv, a.LogToUI, func(event string, data interface{}) {
		runtime.EventsEmit(a.ctx, event, data)
		if event == "upload:finished" {
			if a.ncManager != nil {
				a.ncManager.InvalidateAllGDriveCaches()
			}
			a.ShowNotification("GDrive Araçları", "Yerel -> Google Drive Yükleme işlemi başarıyla tamamlandı.")
		}
	})
	a.dedupEngine = gdrive.NewDedupEngine(a.srv, a.LogToUI, func(event string, data interface{}) {
		runtime.EventsEmit(a.ctx, event, data)
		if event == "dedup:finished" {
			if a.ncManager != nil {
				a.ncManager.InvalidateAllGDriveCaches()
			}
		}
	})
	if a.syncEngine != nil {
		a.syncEngine.RateLimiter = a.globalRateLimiter
	}
	if a.uploadEngine != nil {
		a.uploadEngine.RateLimiter = a.globalRateLimiter
	}
	return true
}

// EnsureAuthenticated initializes Drive & Gmail services if not done already
func (a *App) EnsureAuthenticated() bool {
	if a.srv != nil && a.gmailSrv != nil {
		if a.syncEngine != nil {
			a.syncEngine.RateLimiter = a.globalRateLimiter
		}
		if a.uploadEngine != nil {
			a.uploadEngine.RateLimiter = a.globalRateLimiter
		}
		return true
	}

	a.LogToUI("INFO", "Google Drive & Gmail servisleri doğrulanıyor...")
	defaultTokenFile := gdrive.GetTokenFilePath()
	if a.accountManager != nil {
		defAcc := a.accountManager.GetDefaultAccount()
		if defAcc != nil && defAcc.TokenPath != "" {
			defaultTokenFile = defAcc.TokenPath
		}
	}

	srv, err := gdrive.GetDriveServiceWithTokenFile(a.ctx, defaultTokenFile, a.LogToUI)
	if err != nil {
		a.LogToUI("ERROR", fmt.Sprintf("Drive kimlik doğrulama başarısız: %v", err))
		return false
	}

	gmailSrv, err := gdrive.GetGmailServiceWithTokenFile(a.ctx, defaultTokenFile, a.LogToUI)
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
			a.ShowNotification("GDrive Araçları", "Google Drive -> Yerel İndirme işlemi başarıyla tamamlandı.")
		}
	})
	a.uploadEngine = gdrive.NewUploadEngine(a.srv, a.LogToUI, func(event string, data interface{}) {
		runtime.EventsEmit(a.ctx, event, data)
		if event == "upload:finished" {
			if a.ncManager != nil {
				a.ncManager.InvalidateAllGDriveCaches()
			}
			a.ShowNotification("GDrive Araçları", "Yerel -> Google Drive Yükleme işlemi başarıyla tamamlandı.")
		}
	})
	a.compareEngine = gdrive.NewCompareEngine(a.srv, a.LogToUI)
	a.gmailEngine = gmail.NewGmailAttachmentEngine(a.gmailSrv, a.srv, a.LogToUI, func(event string, data interface{}) {
		runtime.EventsEmit(a.ctx, event, data)
		if event == "gmail:finished" {
			if a.ncManager != nil {
				a.ncManager.InvalidateAllGDriveCaches()
			}
			a.ShowNotification("GDrive Araçları", "Gmail eklerini kaydetme işlemi başarıyla tamamlandı.")
		}
	})
	a.dedupEngine = gdrive.NewDedupEngine(a.srv, a.LogToUI, func(event string, data interface{}) {
		runtime.EventsEmit(a.ctx, event, data)
		if event == "dedup:finished" {
			if a.ncManager != nil {
				a.ncManager.InvalidateAllGDriveCaches()
			}
		}
	})
	if a.syncEngine != nil {
		a.syncEngine.RateLimiter = a.globalRateLimiter
	}
	if a.uploadEngine != nil {
		a.uploadEngine.RateLimiter = a.globalRateLimiter
	}
	return true
}

// CompareFolders performs recursive comparison between local folder and Google Drive folder
func (a *App) CompareFolders(localRootPath string, driveFolderID string) (*gdrive.CompareResult, error) {
	if !a.EnsureDriveAuthenticated() {
		return nil, fmt.Errorf("Drive servisine bağlanılamadı.")
	}
	if localRootPath == "" {
		return nil, fmt.Errorf("Lütfen geçerli bir yerel klasör yolu belirtin.")
	}

	return a.compareEngine.CompareFolders(a.ctx, localRootPath, driveFolderID)
}

// SyncCompareUpload uploads explicit diff items directly to the target Drive folder, preserving relative subfolder structures.
func (a *App) SyncCompareUpload(localRootPath string, driveFolderID string, diffItems []gdrive.CompareItem) string {
	if !a.EnsureDriveAuthenticated() {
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
	if !a.EnsureDriveAuthenticated() {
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

// ScanDuplicateFolders returns a preview of duplicate folder groups without modifying any files
func (a *App) ScanDuplicateFolders(driveFolderID string) (*gdrive.DedupResult, error) {
	if !a.EnsureDriveAuthenticated() {
		return nil, fmt.Errorf("Drive servisine bağlanılamadı")
	}

	if driveFolderID == "" {
		driveFolderID = "root"
	}

	return gdrive.ScanDuplicateFolders(a.ctx, a.srv, driveFolderID)
}

// StartDeduplicateDriveFolders starts background deduplication with progress, pause/resume and live logging
func (a *App) StartDeduplicateDriveFolders(driveFolderID string) string {
	if !a.EnsureDriveAuthenticated() {
		return "Drive servisine bağlanılamadı."
	}
	if a.dedupEngine != nil && a.dedupEngine.IsRunning() {
		return "Mükerrer klasör birleştirme işlemi zaten çalışıyor."
	}
	if driveFolderID == "" {
		driveFolderID = "root"
	}

	if a.dedupEngine == nil {
		a.dedupEngine = gdrive.NewDedupEngine(a.srv, a.LogToUI, func(event string, data interface{}) {
			runtime.EventsEmit(a.ctx, event, data)
			if event == "dedup:finished" {
				if a.ncManager != nil {
					a.ncManager.InvalidateAllGDriveCaches()
				}
			}
		})
	} else {
		a.dedupEngine.UpdateService(a.srv)
	}

	a.LogToUI("INFO", fmt.Sprintf("Mükerrer Klasör Birleştirme Motoru başlatılıyor (Hedef ID: %s)...", driveFolderID))
	a.dedupEngine.StartDeduplicate(a.ctx, driveFolderID)
	return "OK"
}

// PauseDedup pauses active deduplication process
func (a *App) PauseDedup() {
	if a.dedupEngine != nil && a.dedupEngine.IsRunning() {
		a.dedupEngine.Pause()
	}
}

// ResumeDedup resumes paused deduplication process
func (a *App) ResumeDedup() {
	if a.dedupEngine != nil && a.dedupEngine.IsRunning() {
		a.dedupEngine.Resume()
	}
}

// StopDedup stops active deduplication process
func (a *App) StopDedup() {
	if a.dedupEngine != nil && a.dedupEngine.IsRunning() {
		a.dedupEngine.Stop()
	}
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

// SetMaxSpeedMBps dynamically updates the speed limit (in MB/s, 0 = Unlimited) across all active transfer engines
func (a *App) SetMaxSpeedMBps(maxSpeedMBps int) {
	if a == nil {
		return
	}
	if maxSpeedMBps < 0 {
		maxSpeedMBps = 0
	}
	if maxSpeedMBps > 10000 {
		maxSpeedMBps = 10000
	}
	bps := int64(maxSpeedMBps) * 1024 * 1024
	if a.globalRateLimiter != nil {
		a.globalRateLimiter.SetBytesPerSec(bps)
	}
	if a.syncEngine != nil && a.syncEngine.RateLimiter != nil {
		a.syncEngine.RateLimiter.SetBytesPerSec(bps)
	}
	if a.uploadEngine != nil && a.uploadEngine.RateLimiter != nil {
		a.uploadEngine.RateLimiter.SetBytesPerSec(bps)
	}
	if a.ncManager != nil {
		a.ncManager.SetMaxSpeedMBps(maxSpeedMBps)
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

	isDedupRunning := (a.dedupEngine != nil && a.dedupEngine.IsRunning())
	isDedupPaused := (a.dedupEngine != nil && a.dedupEngine.IsPaused())

	return map[string]interface{}{
		"is_download_running": isDownloadRunning,
		"is_download_paused":  isDownloadPaused,
		"is_upload_running":   isUploadRunning,
		"is_upload_paused":    isUploadPaused,
		"is_gmail_running":    isGmailRunning,
		"is_gmail_paused":     isGmailPaused,
		"is_dedup_running":    isDedupRunning,
		"is_dedup_paused":     isDedupPaused,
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

func (a *App) ensureSourceAuthenticated(sourceKind string) bool {
	k := strings.ToLower(sourceKind)
	if strings.HasPrefix(k, "gdrive") {
		if a.accountManager == nil {
			a.accountManager = gdrive.NewAccountManager(a.LogToUI)
		}
		if strings.HasPrefix(k, "gdrive:") {
			accID := strings.TrimPrefix(sourceKind, "gdrive:")
			srv, prof, err := a.accountManager.GetServiceForAccount(a.ctx, accID)
			if err != nil || srv == nil {
				a.LogToUI("ERROR", fmt.Sprintf("Google Drive hesabı doğrulanamadı (%s): %v", accID, err))
				return false
			}
			if a.ncManager != nil && prof != nil {
				a.ncManager.RegisterGDriveAccount(prof.ID, prof.Email, srv)
			}
			return true
		}
		return a.EnsureAuthenticated()
	}
	return true
}

// GetGDriveAccounts returns all registered Google Drive accounts
func (a *App) GetGDriveAccounts() []gdrive.GDriveAccountProfile {
	if a.accountManager == nil {
		a.accountManager = gdrive.NewAccountManager(a.LogToUI)
	}
	return a.accountManager.GetAccounts()
}

// AddNewGDriveAccount triggers OAuth authorization to register a new Google Drive account
func (a *App) AddNewGDriveAccount() (*gdrive.GDriveAccountProfile, error) {
	if a.accountManager == nil {
		a.accountManager = gdrive.NewAccountManager(a.LogToUI)
	}
	prof, err := a.accountManager.AddNewAccount(a.ctx)
	if err != nil {
		a.LogToUI("ERROR", fmt.Sprintf("Yeni Google Drive hesabı eklenemedi: %v", err))
		return nil, err
	}
	srv, _, srvErr := a.accountManager.GetServiceForAccount(a.ctx, prof.ID)
	if srvErr == nil && srv != nil && a.ncManager != nil {
		a.ncManager.RegisterGDriveAccount(prof.ID, prof.Email, srv)
	}
	return prof, nil
}

// RemoveGDriveAccount deletes a registered Google Drive account and its token
func (a *App) RemoveGDriveAccount(accountID string) error {
	if a.accountManager == nil {
		return nil
	}
	err := a.accountManager.RemoveAccount(accountID)
	if err == nil && a.ncManager != nil {
		a.ncManager.UnregisterGDriveAccount(accountID)
	}
	return err
}

// SetDefaultGDriveAccount sets which account is primary
func (a *App) SetDefaultGDriveAccount(accountID string) error {
	if a.IsAnyOperationRunning() {
		return fmt.Errorf("aktif bir işlem devam ederken varsayılan Google Drive hesabı değiştirilemez")
	}
	if a.accountManager == nil {
		return nil
	}
	err := a.accountManager.SetDefaultAccount(accountID)
	if err == nil {
		srv, _, srvErr := a.accountManager.GetServiceForAccount(a.ctx, accountID)
		if srvErr == nil && srv != nil {
			a.srv = srv
			if a.ncManager != nil {
				a.ncManager.SetDriveService(srv)
			}
			a.compareEngine = gdrive.NewCompareEngine(srv, a.LogToUI)
		}
		acc := a.accountManager.GetAccountByID(accountID)
		if acc != nil && acc.TokenPath != "" {
			if gm, gmErr := gdrive.GetGmailServiceWithTokenFile(a.ctx, acc.TokenPath, a.LogToUI); gmErr == nil {
				a.gmailSrv = gm
			}
		}
	}
	return err
}

// RefreshGDriveAccountQuota fetches updated storage usage from Google API
func (a *App) RefreshGDriveAccountQuota(accountID string) (*gdrive.GDriveAccountProfile, error) {
	if a.accountManager == nil {
		return nil, fmt.Errorf("hesap yöneticisi başlatılmadı")
	}
	return a.accountManager.RefreshQuota(a.ctx, accountID)
}

// NCListEntries lists files and folders for the given source kind and path
func (a *App) NCListEntries(sourceKind string, targetPath string) ([]ncommander.FileEntry, error) {
	if !a.ensureSourceAuthenticated(sourceKind) {
		return nil, fmt.Errorf("kaynak doğrulanamadı: %s", sourceKind)
	}
	return a.ncManager.ListEntries(a.ctx, sourceKind, targetPath)
}

// NCStartCopy starts multi-worker concurrent copy between sources
func (a *App) NCStartCopy(srcKind string, items []string, targetKind string, targetDir string, conflictAction string, workerCount int, maxSpeedMBps int) error {
	if !a.ensureSourceAuthenticated(srcKind) || !a.ensureSourceAuthenticated(targetKind) {
		return fmt.Errorf("kaynak veya hedef bağlantısı doğrulanamadı")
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
	if !a.ensureSourceAuthenticated(srcKind) || !a.ensureSourceAuthenticated(targetKind) {
		return fmt.Errorf("kaynak veya hedef bağlantısı doğrulanamadı")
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

// NCCancelActiveJob cancels only the currently running transfer job, advancing to the next queued job
func (a *App) NCCancelActiveJob() {
	if a.ncManager != nil {
		a.ncManager.CancelActiveJob()
	}
}

// NCCancelAllJobs cancels all running and queued jobs
func (a *App) NCCancelAllJobs() {
	if a.ncManager != nil {
		a.ncManager.CancelAllJobs()
	}
}

// NCResumeUnfinishedJobs resumes unfinished jobs recovered from SQLite
func (a *App) NCResumeUnfinishedJobs() error {
	if a.ncManager == nil {
		return nil
	}
	return a.ncManager.ResumeUnfinishedJobs(a.ctx)
}

// NCClearUnfinishedJobs clears all unfinished jobs from SQLite
func (a *App) NCClearUnfinishedJobs() error {
	if a.ncManager == nil {
		return nil
	}
	return a.ncManager.ClearUnfinishedJobs()
}

// NCGetPendingJobs returns all pending transfer jobs from SQLite
func (a *App) NCGetPendingJobs() []ncommander.TransferJobRecord {
	if a.ncManager != nil {
		jobs, err := a.ncManager.GetPendingJobs()
		if err == nil && jobs != nil {
			return jobs
		}
	}
	return []ncommander.TransferJobRecord{}
}

// NCGetJobPreview returns an ephemeral shallow preview of items for a pending or running transfer job
func (a *App) NCGetJobPreview(jobID string) (*ncommander.QueuePreviewResult, error) {
	if a.ncManager == nil {
		return nil, fmt.Errorf("NCommander yöneticisi başlatılmamış")
	}
	return a.ncManager.GetJobPreview(jobID)
}

// NCCancelQueueJob cancels a specific job by ID (either active or waiting in queue)
func (a *App) NCCancelQueueJob(jobID string) error {
	if a.ncManager == nil {
		return nil
	}
	return a.ncManager.CancelQueueJob(jobID)
}

// NCReorderQueue updates the order of waiting jobs in the transfer queue
func (a *App) NCReorderQueue(jobID string, newIndex int) error {
	if a.ncManager == nil {
		return nil
	}
	return a.ncManager.ReorderQueue(jobID, newIndex)
}

// NCGetFailedItems returns failed item records for a given job or all failed items
func (a *App) NCGetFailedItems(jobID string) []ncommander.QueueItemRecord {
	if a.ncManager != nil {
		items, err := a.ncManager.GetFailedItems(jobID)
		if err == nil && items != nil {
			return items
		}
	}
	return []ncommander.QueueItemRecord{}
}

// NCRetryFailedItems enqueues failed transfer items as a new job in the queue
func (a *App) NCRetryFailedItems(jobID string) error {
	if a.ncManager == nil {
		return fmt.Errorf("NCommander yöneticisi başlatılmamış")
	}
	return a.ncManager.RetryFailedItems(jobID)
}

// NCResumeCircuitBreaker manually skips remaining cooldown and immediately enters HALF_OPEN Canary mode
func (a *App) NCResumeCircuitBreaker() {
	if a.ncManager != nil {
		a.ncManager.ResumeCircuitBreaker()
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
	if !a.ensureSourceAuthenticated(sourceKind) {
		return fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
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
	if !a.ensureSourceAuthenticated(sourceKind) {
		return fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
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
	if !a.ensureSourceAuthenticated(sourceKind) {
		return fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	trimmed := strings.TrimSpace(newName)
	if trimmed == "" {
		return fmt.Errorf("yeni isim boş olamaz")
	}
	return a.ncManager.Rename(a.ctx, sourceKind, oldPath, trimmed)
}

// NCOpenFile opens file using default operating system application or web URL
func (a *App) NCOpenFile(sourceKind string, itemPath string) error {
	if !a.ensureSourceAuthenticated(sourceKind) {
		return fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	return a.ncManager.OpenFile(a.ctx, sourceKind, itemPath)
}

// NCGetContent retrieves text content for F3 View modal
func (a *App) NCGetContent(sourceKind string, itemPath string) (string, error) {
	if !a.ensureSourceAuthenticated(sourceKind) {
		return "", fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	return a.ncManager.GetContent(a.ctx, sourceKind, itemPath)
}

// NCGetPreview retrieves rich preview data (image, docx text, text, hex) for F3 View modal
func (a *App) NCGetPreview(sourceKind string, itemPath string) (*ncommander.FilePreview, error) {
	if !a.ensureSourceAuthenticated(sourceKind) {
		return nil, fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	return a.ncManager.GetPreview(a.ctx, sourceKind, itemPath)
}

// NCSaveContent saves edited text content for F4 Edit modal
func (a *App) NCSaveContent(sourceKind string, itemPath string, content string) error {
	if !a.ensureSourceAuthenticated(sourceKind) {
		return fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	return a.ncManager.SaveContent(a.ctx, sourceKind, itemPath, content)
}

// NCMergeDuplicateFolders merges duplicate folders into the oldest folder in current path or selection
func (a *App) NCMergeDuplicateFolders(sourceKind string, currentPath string, selectedPaths []string) (*ncommander.MergeFoldersResult, error) {
	if a.ncManager == nil {
		return nil, fmt.Errorf("NCommander başlatılamadı")
	}
	if !a.ensureSourceAuthenticated(sourceKind) {
		return nil, fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	a.LogToUI("INFO", fmt.Sprintf("NCommander: Klasörleri Birleştir başlatılıyor (%s)...", sourceKind))
	res, err := a.ncManager.MergeDuplicateFolders(a.ctx, sourceKind, currentPath, selectedPaths)
	if err != nil {
		a.LogToUI("ERROR", fmt.Sprintf("NCommander Klasörleri Birleştir hatası: %v", err))
		return nil, err
	}
	a.LogToUI("INFO", fmt.Sprintf("NCommander: Klasörleri Birleştir tamamlandı. (Birleştirilen: %d, Taşınan: %d, Silinen Klasör: %d)",
		res.MergedFoldersCount, res.MovedFilesCount, len(res.DeletedFolders)))
	return res, nil
}

// NCDeduplicateFiles deduplicates files sharing name/size/time/md5 in current path or selection
func (a *App) NCDeduplicateFiles(sourceKind string, currentPath string, selectedPaths []string) (*ncommander.DeduplicateFilesResult, error) {
	if a.ncManager == nil {
		return nil, fmt.Errorf("NCommander başlatılamadı")
	}
	if !a.ensureSourceAuthenticated(sourceKind) {
		return nil, fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	a.LogToUI("INFO", fmt.Sprintf("NCommander: Mükerrer Dosyaları Birleştir/Temizle başlatılıyor (%s)...", sourceKind))
	res, err := a.ncManager.DeduplicateFiles(a.ctx, sourceKind, currentPath, selectedPaths)
	if err != nil {
		a.LogToUI("ERROR", fmt.Sprintf("NCommander Mükerrer Dosya Temizleme hatası: %v", err))
		return nil, err
	}
	a.LogToUI("INFO", fmt.Sprintf("NCommander: Mükerrer Dosyaları Birleştir tamamlandı. (Taranan: %d, Silinen: %d, Numaralandırılan: %d)",
		res.TotalScannedCount, res.DeletedFilesCount, res.RenamedFilesCount))
	return res, nil
}

// NCGetItemProperties retrieves detailed properties and metadata for selected item(s)
func (a *App) NCGetItemProperties(sourceKind string, paths []string) (*ncommander.ItemProperties, error) {
	if a.ncManager == nil {
		return nil, fmt.Errorf("NCommander başlatılamadı")
	}
	if !a.ensureSourceAuthenticated(sourceKind) {
		return nil, fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	return a.ncManager.GetItemProperties(a.ctx, sourceKind, paths)
}

// NCCalculateFolderStats recursively calculates file count, folder count, and total byte size for a folder
func (a *App) NCCalculateFolderStats(sourceKind string, folderPath string) (map[string]interface{}, error) {
	if a.ncManager == nil {
		return nil, fmt.Errorf("NCommander başlatılamadı")
	}
	if !a.ensureSourceAuthenticated(sourceKind) {
		return nil, fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	files, folders, bytes, sizeOnDisk, err := a.ncManager.CalculateFolderStats(a.ctx, sourceKind, folderPath)
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{
		"file_count":             files,
		"folder_count":           folders,
		"total_bytes":            bytes,
		"size_display":           ncommander.FormatSizeDisplay(bytes, false),
		"size_on_disk":           sizeOnDisk,
		"size_on_disk_display":   ncommander.FormatSizeDisplay(sizeOnDisk, false),
		"size_on_disk_formatted": ncommander.FormatSizeDisplay(sizeOnDisk, false),
	}, nil
}

// NCCalculateFileHash computes MD5 hash on demand
func (a *App) NCCalculateFileHash(sourceKind string, filePath string, hashType string) (string, error) {
	if a.ncManager == nil {
		return "", fmt.Errorf("NCommander başlatılamadı")
	}
	if !a.ensureSourceAuthenticated(sourceKind) {
		return "", fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	return a.ncManager.CalculateFileHash(a.ctx, sourceKind, filePath, hashType)
}

// NCCompare compares left and right panel entries (legacy flat compare)
func (a *App) NCCompare(leftItems []ncommander.FileEntry, rightItems []ncommander.FileEntry) map[string][]ncommander.FileEntry {
	leftDiff, rightDiff := ncommander.CompareDirectories(leftItems, rightItems)
	return map[string][]ncommander.FileEntry{
		"left_differing":  leftDiff,
		"right_differing": rightDiff,
	}
}

// NCComparePanels performs deep recursive comparison between left and right panels
func (a *App) NCComparePanels(
	leftSource string,
	leftPath string,
	leftItems []ncommander.FileEntry,
	rightSource string,
	rightPath string,
	rightItems []ncommander.FileEntry,
) (*ncommander.NCCompareResult, error) {
	leftSrc := strings.ToLower(leftSource)
	rightSrc := strings.ToLower(rightSource)

	leftIsGDrive := strings.HasPrefix(leftSrc, "gdrive")
	rightIsGDrive := strings.HasPrefix(rightSrc, "gdrive")
	leftIsLocal := (leftSrc == string(ncommander.SourceLocal))
	rightIsLocal := (rightSrc == string(ncommander.SourceLocal))

	// 1. Local ↔ GDrive comparison (or GDrive ↔ Local)
	if (leftIsLocal && rightIsGDrive) || (leftIsGDrive && rightIsLocal) {

		var localPath, gdrivePath, gdriveSourceKind string
		var localItems, gdriveItems []ncommander.FileEntry

		if leftIsLocal {
			localPath = leftPath
			localItems = leftItems
			gdrivePath = rightPath
			gdriveItems = rightItems
			gdriveSourceKind = rightSource
		} else {
			localPath = rightPath
			localItems = rightItems
			gdrivePath = leftPath
			gdriveItems = leftItems
			gdriveSourceKind = leftSource
		}

		if localPath == "" {
			return nil, fmt.Errorf("lütfen yerel panelde geçerli bir klasör açın")
		}

		if !a.ensureSourceAuthenticated(gdriveSourceKind) {
			return nil, fmt.Errorf("Google Drive hesabı doğrulanamadı: %s", gdriveSourceKind)
		}

		if a.srv == nil {
			return nil, fmt.Errorf("Google Drive servisi bağlı değil")
		}

		if a.compareEngine == nil {
			a.compareEngine = gdrive.NewCompareEngine(a.srv, a.LogToUI)
		}

		var driveFolderID string
		var err error
		if a.ncManager != nil {
			src, getErr := a.ncManager.GetSource(gdriveSourceKind)
			if getErr == nil {
				if gd, ok := src.(*ncommander.GDriveFileSource); ok {
					driveFolderID, err = gd.ResolveFolderID(a.ctx, gdrivePath)
				}
			}
			if driveFolderID == "" && err == nil {
				driveFolderID, err = a.ncManager.ResolveGDriveFolderID(a.ctx, gdrivePath)
			}
			if err != nil {
				return nil, fmt.Errorf("Google Drive klasörü çözümlenemedi: %w", err)
			}
		} else {
			driveFolderID = "root"
		}

		a.LogToUI("INFO", fmt.Sprintf("NCommander Karşılaştırma: Yerel '%s' ↔ Drive '%s' (ID: %s) derin analizi başlatılıyor...", localPath, gdrivePath, driveFolderID))

		res, err := a.compareEngine.CompareFolders(a.ctx, localPath, driveFolderID)
		if err != nil {
			return nil, err
		}

		var leftDiff, rightDiff []ncommander.FileEntry
		if leftIsLocal {
			leftDiff, rightDiff = ncommander.FilterDifferingEntriesFromCompareItems(localItems, gdriveItems, res.Items, true)
		} else {
			rightDiff, leftDiff = ncommander.FilterDifferingEntriesFromCompareItems(localItems, gdriveItems, res.Items, true)
		}

		return &ncommander.NCCompareResult{
			Summary:        &res.Summary,
			Items:          res.Items,
			LeftDiffering:  leftDiff,
			RightDiffering: rightDiff,
			IsDeepCompare:  true,
			DriveFolderID:  driveFolderID,
			DrivePath:      gdrivePath,
			LocalPath:      localPath,
		}, nil
	}

	// 2. Local ↔ Local recursive comparison
	if leftSrc == string(ncommander.SourceLocal) && rightSrc == string(ncommander.SourceLocal) {
		if leftPath == "" || rightPath == "" {
			return nil, fmt.Errorf("lütfen her iki panelde de geçerli bir yerel klasör açın")
		}

		a.LogToUI("INFO", fmt.Sprintf("NCommander Karşılaştırma: Yerel '%s' ↔ Yerel '%s' derin analizi başlatılıyor...", leftPath, rightPath))

		res, leftDiff, rightDiff, err := ncommander.CompareLocalDirectoriesRecursive(leftPath, rightPath, leftItems, rightItems)
		if err != nil {
			return nil, err
		}

		return &ncommander.NCCompareResult{
			Summary:        &res.Summary,
			Items:          res.Items,
			LeftDiffering:  leftDiff,
			RightDiffering: rightDiff,
			IsDeepCompare:  true,
		}, nil
	}

	// 3. Fallback for remote/other source combinations
	leftDiff, rightDiff := ncommander.CompareDirectories(leftItems, rightItems)
	totalDiff := int64(len(leftDiff) + len(rightDiff))
	totalItems := int64(len(leftItems) + len(rightItems))

	summary := &gdrive.CompareSummary{
		TotalItems:     totalItems,
		ModifiedCount:  totalDiff,
		SyncedCount:    totalItems - totalDiff,
		LocalOnlyCount: int64(len(leftDiff)),
		DriveOnlyCount: int64(len(rightDiff)),
	}

	return &ncommander.NCCompareResult{
		Summary:        summary,
		LeftDiffering:  leftDiff,
		RightDiffering: rightDiff,
		IsDeepCompare:  false,
	}, nil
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
	profiles, err := config.LoadRemoteProfiles()
	if err != nil {
		profiles = []config.RemoteServerProfile{}
	}

	if profile.ID == "" {
		profile.ID = fmt.Sprintf("remote_%d", time.Now().UnixNano())
	}

	found := false
	for i, p := range profiles {
		if p.ID == profile.ID {
			// If incoming password is empty, keep existing password
			if profile.Password == "" && p.Password != "" {
				profile.Password = p.Password
			}
			profiles[i] = profile
			found = true
			break
		}
	}
	if !found {
		profiles = append(profiles, profile)
	}

	if a.ncManager != nil {
		a.ncManager.RegisterRemoteProfile(profile)
	}

	a.LogToUI("INFO", fmt.Sprintf("NCommander: Uzak sunucu profili kaydedildi: '%s' (%s)", profile.Name, profile.Host))
	return config.SaveRemoteProfiles(profiles)
}

// NCGetRemoteProfiles returns all saved remote connection profiles
func (a *App) NCGetRemoteProfiles() []config.RemoteServerProfile {
	profiles, err := config.LoadRemoteProfiles()
	if err != nil || profiles == nil {
		return []config.RemoteServerProfile{}
	}
	return profiles
}

// NCDeleteRemoteProfile deletes a saved remote profile
func (a *App) NCDeleteRemoteProfile(profileID string) error {
	profiles, err := config.LoadRemoteProfiles()
	if err != nil {
		return err
	}

	updated := make([]config.RemoteServerProfile, 0)
	for _, p := range profiles {
		if p.ID != profileID {
			updated = append(updated, p)
		}
	}

	if a.ncManager != nil {
		a.ncManager.RemoveRemoteProfile(profileID)
	}

	a.LogToUI("INFO", fmt.Sprintf("NCommander: Uzak sunucu profili silindi (%s)", profileID))
	return config.SaveRemoteProfiles(updated)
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



