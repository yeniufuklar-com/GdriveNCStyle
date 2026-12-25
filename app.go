package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/cloudrelay"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/dropbox"
	"gdrive_mirror_wails/pkg/fsutil"
	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/pkg/gmail"
	"gdrive_mirror_wails/pkg/i18n"
	"gdrive_mirror_wails/pkg/logger"
	"gdrive_mirror_wails/pkg/ncommander"
	"gdrive_mirror_wails/pkg/shareservice"
	"gdrive_mirror_wails/pkg/tray"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	"google.golang.org/api/drive/v3"
	gmailapi "google.golang.org/api/gmail/v1"
)

//go:embed lang/*.json
var langFS embed.FS

const AppVersion = "3.12.5"

func (a *App) GetAppVersion() string {
	return AppVersion
}

type SetupStatus struct {
	HasCredentials bool   `json:"has_credentials"`
	HasAccounts    bool   `json:"has_accounts"`
	DefaultLang    string `json:"default_lang"`
	AppVersion     string `json:"app_version"`
	BaseDir        string `json:"base_dir"`
	// Windows installed layout: outcome of the one-time move of the old
	// data out of Program Files ("" = nothing to report, "failed",
	// "cleanup_failed", "elevated", "datadir_unusable", "other_instance",
	// "datadir_roaming"), the old location and the error text.
	MigrationStatus string `json:"migration_status"`
	MigrationSource string `json:"migration_source"`
	MigrationError  string `json:"migration_error"`
}

type LocalItem struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	IsDir   bool   `json:"is_dir"`
	Size    int64  `json:"size"`
	ModTime string `json:"mod_time"`
}

// App struct
//
// Concurrency model (Wails calls bound methods concurrently):
//   - authMu serializes authentication flows (an OAuth browser flow may take
//     minutes). It is never needed by the fast state readers.
//   - stateMu guards the service/engine/account-manager fields below. It is
//     only held for short reads/writes, never during network I/O or OAuth, so
//     IsAnyOperationRunning, GetAllEngineStates, Pause/Resume/Stop never block
//     behind an authentication.
//   - engineMu serializes engine creation, service propagation into engines and
//     the "check not running -> configure -> start" sections of the starters.
//   - Lock order: authMu -> engineMu -> stateMu.
type App struct {
	// ctxPtr holds the Wails lifecycle context. It is written by startup and
	// read from bound methods and background goroutines, hence atomic.
	ctxPtr atomic.Pointer[context.Context]

	authMu   sync.Mutex
	engineMu sync.Mutex
	stateMu  sync.RWMutex

	// Guarded by stateMu.
	srv                   *drive.Service
	gmailSrv              *gmailapi.Service
	syncEngine            *gdrive.SyncEngine
	uploadEngine          *gdrive.UploadEngine
	dedupEngine           *gdrive.DedupEngine
	gmailEngine           *gmail.GmailAttachmentEngine
	accountManager        *gdrive.AccountManager
	dropboxAccountManager *dropbox.AccountManager
	trayManager           *tray.TrayManager

	fileLogger          *logger.FileLogger
	ncManager           *ncommander.Manager
	globalRateLimiter   *gdrive.RateLimiter
	isAppMinimized      atomic.Bool
	minimizeToTray      atomic.Bool
	enableNotifications atomic.Bool
	logLevel            atomic.Value

	// profilesMu serializes the load-modify-save cycle of remote profiles.
	profilesMu sync.Mutex

	// deleteMu tracks only the active NCommander delete / folder-scan cancellation.
	deleteMu     sync.Mutex
	deleteCancel context.CancelFunc
	deleteOpSeq  uint64

	// Minimize-to-tray watcher lifecycle (stopped by shutdown).
	trayWatchMu     sync.Mutex
	trayWatchCancel context.CancelFunc
	trayWatchDone   chan struct{}

	// WP4: per-account daily upload counter (shared by NCommander and the
	// upload tab; persisted in queue.db once it is open) and the watcher
	// that reports paused jobs whose resume time has come.
	quotaTracker     *gdrive.DailyUploadTracker
	spaceGuardOff    atomic.Bool // config storage_space_guard=false
	quotaWatchMu     sync.Mutex
	quotaWatcher     *ncommander.QuotaResumeWatcher
	quotaWatchCancel context.CancelFunc

	// Outcome of the startup data directory checks and migration (Windows
	// installed layout); written once in NewApp, read-only afterwards.
	dataMigration dataDirStartup

	// IPC client attached to running gdrivetools-service daemon (if active).
	shareSvcMu        sync.RWMutex
	shareSvcClient    *shareservice.IPCClient
	shareSvcSSECancel context.CancelFunc

	tsYield tailscaleYield
	// Test seam; nil opens the default browser.
	tsOpenURL func(string) error

	// Direct-mode background SSE+delta sync (active only when gdrivetools-service is not attached).
	directRelayMu     sync.Mutex
	directRelayCancel context.CancelFunc
	directRelayStatus shareservice.RelaySyncStatus

	// relaySupSessionMu guards the in-memory (remember=false) supervisor session
	// token. Temporary tokens are never written to config.json.
	relaySupSessionMu    sync.Mutex
	relaySessionSupToken string

	// Package-internal seams (nil = production default) so tests never reach
	// real OAuth, credentials, tokens or the user's config files.
	driveServiceFactory   func(ctx context.Context, tokenFile string, logger func(string, string)) (*drive.Service, error)
	gmailServiceFactory   func(ctx context.Context, tokenFile string, logger func(string, string)) (*gmailapi.Service, error)
	accountServiceFactory func(ctx context.Context, accountID string) (*drive.Service, *gdrive.GDriveAccountProfile, error)
	addAccountFunc        func(ctx context.Context) (*gdrive.GDriveAccountProfile, error)
	loadRemoteProfiles    func() ([]config.RemoteServerProfile, error)
	saveRemoteProfiles    func([]config.RemoteServerProfile) error
}

// runtimeEventsEmit is the Wails event emitter; tests replace it to observe events.
var runtimeEventsEmit = runtime.EventsEmit

func (a *App) setContext(ctx context.Context) {
	if ctx == nil {
		a.ctxPtr.Store(nil)
		return
	}
	a.ctxPtr.Store(&ctx)
}

// runtimeCtx returns the Wails context, or nil before startup. Every
// runtime.* call must check it: Wails calls log.Fatalf on a nil context.
func (a *App) runtimeCtx() context.Context {
	if p := a.ctxPtr.Load(); p != nil {
		return *p
	}
	return nil
}

// opCtx returns the context for background operations (never nil).
func (a *App) opCtx() context.Context {
	if ctx := a.runtimeCtx(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// emit is the single, nil-safe path for every Wails event (engine callbacks included).
func (a *App) emit(event string, data any) {
	ctx := a.runtimeCtx()
	if ctx == nil {
		return
	}
	runtimeEventsEmit(ctx, event, data)
}

func (a *App) newDriveService(ctx context.Context, tokenFile string) (*drive.Service, error) {
	if a.driveServiceFactory != nil {
		return a.driveServiceFactory(ctx, tokenFile, a.LogToUI)
	}
	return gdrive.GetDriveServiceWithTokenFile(ctx, tokenFile, a.LogToUI)
}

func (a *App) newGmailService(ctx context.Context, tokenFile string) (*gmailapi.Service, error) {
	if a.gmailServiceFactory != nil {
		return a.gmailServiceFactory(ctx, tokenFile, a.LogToUI)
	}
	return gdrive.GetGmailServiceWithTokenFile(ctx, tokenFile, a.LogToUI)
}

func (a *App) accountService(ctx context.Context, accountID string) (*drive.Service, *gdrive.GDriveAccountProfile, error) {
	if a.accountServiceFactory != nil {
		return a.accountServiceFactory(ctx, accountID)
	}
	return a.accounts().GetServiceForAccount(ctx, accountID)
}

// --- stateMu guarded accessors ---

func (a *App) getDriveService() *drive.Service {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.srv
}

func (a *App) getGmailService() *gmailapi.Service {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.gmailSrv
}

func (a *App) getSyncEngine() *gdrive.SyncEngine {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.syncEngine
}

func (a *App) getUploadEngine() *gdrive.UploadEngine {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.uploadEngine
}

func (a *App) getDedupEngine() *gdrive.DedupEngine {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.dedupEngine
}

func (a *App) getGmailEngine() *gmail.GmailAttachmentEngine {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.gmailEngine
}

func (a *App) getTrayManager() *tray.TrayManager {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.trayManager
}

// currentAccountManager returns the account manager without creating one.
func (a *App) currentAccountManager() *gdrive.AccountManager {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.accountManager
}

// accounts returns the account manager, creating it on first use.
func (a *App) accounts() *gdrive.AccountManager {
	if m := a.currentAccountManager(); m != nil {
		return m
	}
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if a.accountManager == nil {
		a.accountManager = gdrive.NewAccountManager(a.LogToUI)
	}
	return a.accountManager
}

func (a *App) currentDropboxAccountManager() *dropbox.AccountManager {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.dropboxAccountManager
}

func (a *App) dropboxAccounts() *dropbox.AccountManager {
	if m := a.currentDropboxAccountManager(); m != nil {
		return m
	}
	a.stateMu.Lock()
	defer a.stateMu.Unlock()
	if a.dropboxAccountManager == nil {
		a.dropboxAccountManager = dropbox.NewAccountManager(a.LogToUI)
	}
	return a.dropboxAccountManager
}

// setServices installs the Drive service (and, when setGmail is true, the
// Gmail service) and forwards the Drive service to NCommander. Engines are
// updated separately by ensureEngines.
func (a *App) setServices(srv *drive.Service, gm *gmailapi.Service, setGmail bool) {
	a.stateMu.Lock()
	a.srv = srv
	if setGmail {
		a.gmailSrv = gm
	}
	a.stateMu.Unlock()
	if srv != nil && a.ncManager != nil {
		a.ncManager.SetDriveService(srv)
	}
}

// defaultTokenFile returns the token file of the default account (the one
// whose services the App uses), falling back to gdrive.GetTokenFilePath.
func (a *App) defaultTokenFile() string {
	if m := a.currentAccountManager(); m != nil {
		if defAcc := m.GetDefaultAccount(); defAcc != nil && defAcc.TokenPath != "" {
			return defAcc.TokenPath
		}
	}
	return gdrive.GetTokenFilePath()
}

// --- engine construction ---

func (a *App) newSyncEngine(srv *drive.Service) *gdrive.SyncEngine {
	e := gdrive.NewSyncEngine(srv, a.LogToUI, func(event string, data interface{}) {
		a.emit(event, data)
		if event == "sync:finished" {
			a.ShowNotification("GDrive Araçları", "Google Drive -> Yerel İndirme işlemi başarıyla tamamlandı.")
		}
	})
	e.RateLimiter = a.globalRateLimiter
	return e
}

func (a *App) newUploadEngine(srv *drive.Service) *gdrive.UploadEngine {
	e := gdrive.NewUploadEngine(srv, a.LogToUI, func(event string, data interface{}) {
		a.emit(event, data)
		if event == "upload:finished" {
			if a.ncManager != nil {
				a.ncManager.InvalidateAllGDriveCaches()
			}
			a.ShowNotification("GDrive Araçları", "Yerel -> Google Drive Yükleme işlemi başarıyla tamamlandı.")
		}
	})
	e.RateLimiter = a.globalRateLimiter
	e.SetDailyUploadTracker(a.quotaTracker) // WP4
	return e
}

func (a *App) newDedupEngine(srv *drive.Service) *gdrive.DedupEngine {
	return gdrive.NewDedupEngine(srv, a.LogToUI, func(event string, data interface{}) {
		a.emit(event, data)
		if event == "dedup:finished" {
			if a.ncManager != nil {
				a.ncManager.InvalidateAllGDriveCaches()
			}
		}
	})
}

func (a *App) newGmailEngine(gm *gmailapi.Service, srv *drive.Service) *gmail.GmailAttachmentEngine {
	return gmail.NewGmailAttachmentEngine(gm, srv, a.LogToUI, func(event string, data interface{}) {
		a.emit(event, data)
		if event == "gmail:finished" {
			if a.ncManager != nil {
				a.ncManager.InvalidateAllGDriveCaches()
			}
			a.ShowNotification("GDrive Araçları", "Gmail eklerini kaydetme işlemi başarıyla tamamlandı.")
		}
	})
}

// ensureEngines is the single place where engines are created and where the
// current services are pushed into them:
//   - a missing engine is created for the current service;
//   - an existing engine is NEVER replaced (a running transfer would be
//     orphaned: impossible to stop and invisible to IsRunning); its service is
//     switched with UpdateService instead;
//   - a running engine keeps its service (UpdateService rejects it); the
//     returned error lists those engines. They are updated on a later call,
//     at the latest right before the next start.
//
// The compare engine is stateless and synchronous, so it is rebuilt when the
// service changes.
func (a *App) ensureEngines() error {
	a.engineMu.Lock()
	defer a.engineMu.Unlock()

	a.stateMu.Lock()
	srv, gm := a.srv, a.gmailSrv
	if srv == nil {
		a.stateMu.Unlock()
		return nil
	}
	if a.syncEngine == nil {
		a.syncEngine = a.newSyncEngine(srv)
	}
	if a.uploadEngine == nil {
		a.uploadEngine = a.newUploadEngine(srv)
	}
	if a.dedupEngine == nil {
		a.dedupEngine = a.newDedupEngine(srv)
	}
	if a.gmailEngine == nil && gm != nil {
		a.gmailEngine = a.newGmailEngine(gm, srv)
	}
	se, ue, de, ge := a.syncEngine, a.uploadEngine, a.dedupEngine, a.gmailEngine
	a.stateMu.Unlock()

	// UpdateService takes the engine's own lock, so it is called outside stateMu.
	var errs []error
	if err := se.UpdateService(srv); err != nil {
		errs = append(errs, fmt.Errorf("indirme motoru: %w", err))
	}
	if err := ue.UpdateService(srv); err != nil {
		errs = append(errs, fmt.Errorf("yükleme motoru: %w", err))
	}
	// DedupEngine snapshots its service at start; skip it while running so a
	// running deduplication is reported consistently with the other engines.
	if de.IsRunning() {
		errs = append(errs, fmt.Errorf("mükerrer klasör motoru: %w", gdrive.ErrEngineRunning))
	} else {
		de.UpdateService(srv)
	}
	// The Gmail engine reads its services without a lock while running, so it
	// is only updated when idle. Its starter holds engineMu, so it cannot start
	// between this check and UpdateServices.
	if ge != nil && gm != nil {
		if ge.IsRunning() {
			errs = append(errs, fmt.Errorf("Gmail motoru: %w", gdrive.ErrEngineRunning))
		} else {
			ge.UpdateServices(gm, srv)
		}
	}
	return errors.Join(errs...)
}

func (a *App) loadProfiles() ([]config.RemoteServerProfile, error) {
	if a.loadRemoteProfiles != nil {
		return a.loadRemoteProfiles()
	}
	return config.LoadRemoteProfiles()
}

func (a *App) saveProfiles(profiles []config.RemoteServerProfile) error {
	if a.saveRemoteProfiles != nil {
		return a.saveRemoteProfiles(profiles)
	}
	return config.SaveRemoteProfiles(profiles)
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

// BootstrapEnvironment initializes required runtime folders (lang/, logs/, tokens/) in the
// application data directory (see pkg/appdir) and extracts embedded language dictionaries
// to disk if running in a fresh portable/standalone directory.
func (a *App) BootstrapEnvironment() {
	dirInfo := appdir.Info()
	baseDir := dirInfo.Dir

	// 1. Ensure required runtime directories exist
	langDir := filepath.Join(baseDir, "lang")
	logsDir := filepath.Join(baseDir, "logs")
	tokensDir := filepath.Join(baseDir, "tokens")

	// lang/ is only materialised in the portable layout (data dir == exe
	// dir). In an installed copy (data dir under the user config dir, or
	// %LOCALAPPDATA%\GDriveTools for a Windows Program Files install) the
	// embedded dictionaries are used directly, so a package upgrade is never
	// shadowed by dictionaries extracted by an older version; files a user
	// places in <data dir>/lang still take precedence (GetLanguageFile).
	extractLang := appdir.IsExeDir()
	if extractLang {
		_ = os.MkdirAll(langDir, 0755)
	}
	_ = os.MkdirAll(logsDir, 0755)
	// tokens/ holds OAuth refresh tokens: private to the user.
	_ = os.MkdirAll(tokensDir, 0700)
	a.tightenTokensDir(tokensDir)

	// 2. Extract embedded language JSON files to disk if missing (portable layout only)
	if entries, readErr := fs.ReadDir(langFS, "lang"); extractLang && readErr == nil {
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
		a.fileLogger.Log("INFO", i18n.Tf("log_app_001", "GDrive Araçları v%s başlatıldı. %s", AppVersion, dataDirLogLine(dirInfo)))
	}
}

// dataDirLogLine describes which data directory is in use and why.
func dataDirLogLine(r appdir.Result) string {
	switch r.Source {
	case appdir.SourceExeDir:
		return fmt.Sprintf("Veri dizini: '%s' (program klasörü)", r.Dir)
	case appdir.SourceUserConfig:
		return fmt.Sprintf("Veri dizini: '%s' (kullanıcı yapılandırma klasörü; program klasörü '%s' yazılabilir değil)", r.Dir, r.ExeDir)
	case appdir.SourceWindowsInstalled:
		if r.UserDirFallback {
			return fmt.Sprintf("Veri dizini: '%s' (kurulu düzen: dolaşan profil klasörü, %%LOCALAPPDATA%% kullanılamadı; program klasörü '%s' yalnızca okunur)", r.Dir, r.ExeDir)
		}
		return fmt.Sprintf("Veri dizini: '%s' (kurulu düzen: kullanıcıya özel klasör; program klasörü '%s' yalnızca okunur)", r.Dir, r.ExeDir)
	case appdir.SourceWindowsNoUserDir:
		return fmt.Sprintf("Veri dizini: '%s' (HATA: kurulu düzen ama kullanıcıya özel klasör oluşturulamadı; program klasörü yazılabilir değil, ayarlar kaydedilemez)", r.Dir)
	case appdir.SourceOverride:
		return fmt.Sprintf("Veri dizini: '%s' (test ayarı)", r.Dir)
	default:
		return fmt.Sprintf("Veri dizini: '%s' (yedek konum; program klasörü ve kullanıcı yapılandırma klasörü kullanılamadı)", r.Dir)
	}
}

// tightenTokensDir best-effort restricts an existing tokens/ directory that
// is accessible by group/others (e.g. 0755 from older versions) to 0700, but
// only when it is owned by the current user. Windows ACLs are not touched.
func (a *App) tightenTokensDir(dir string) {
	if goruntime.GOOS == "windows" {
		return
	}
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0o077 == 0 || !ownedByCurrentUser(fi) {
		return
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		a.LogToUI("WARNING", i18n.Tf("log_app_002", "tokens klasörünün izinleri 0700 yapılamadı (%s): %v", dir, err))
	}
}

// ownedByCurrentUser reports whether fi belongs to the current user. The
// owner is read reflectively from the platform stat structure (Uid field on
// POSIX systems) so app.go keeps building on Windows; unknown -> false.
func ownedByCurrentUser(fi os.FileInfo) bool {
	v := reflect.ValueOf(fi.Sys())
	if v.Kind() == reflect.Ptr {
		if v.IsNil() {
			return false
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return false
	}
	uid := v.FieldByName("Uid")
	if !uid.IsValid() {
		return false
	}
	cur := os.Getuid()
	if cur < 0 {
		return false
	}
	switch uid.Kind() {
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return uid.Uint() == uint64(cur)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return uid.Int() == int64(cur)
	}
	return false
}

// GetSetupStatus returns the current readiness status of the application credentials, accounts, and environment.
func (a *App) GetSetupStatus() SetupStatus {
	baseDir := appdir.Dir()

	hasCreds := gdrive.CheckCredentialsExist()
	hasAccs := false
	if m := a.currentAccountManager(); m != nil {
		hasAccs = len(m.GetAccounts()) > 0
	}

	defLang := "tr"
	if cfg, _ := config.LoadConfig(); cfg != nil && cfg.SelectedLanguage != "" {
		defLang = cfg.SelectedLanguage
	}

	migStatus, migSource, migErr := migrationUIStatus(a.dataMigration)
	return SetupStatus{
		HasCredentials:  hasCreds,
		HasAccounts:     hasAccs,
		DefaultLang:     defLang,
		AppVersion:      AppVersion,
		BaseDir:         baseDir,
		MigrationStatus: migStatus,
		MigrationSource: migSource,
		MigrationError:  migErr,
	}
}

// SelectAndImportCredentialsFile displays an OS file dialog for credentials.json, validates its Google OAuth format, and saves it.
func (a *App) SelectAndImportCredentialsFile() (bool, error) {
	rctx := a.runtimeCtx()
	if rctx == nil {
		return false, fmt.Errorf("uygulama henüz hazır değil")
	}

	selectedFile, err := runtime.OpenFileDialog(rctx, runtime.OpenDialogOptions{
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
		a.LogToUI("ERROR", i18n.Tf("log_app_003", "credentials dosyası okunamadı: %v", err))
		return false, fmt.Errorf("seçilen dosya okunamadı: %w", err)
	}

	targetPath, err := gdrive.ValidateAndSaveCredentials(data)
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_004", "Geçersiz credentials.json formatı: %v", err))
		return false, err
	}

	a.LogToUI("INFO", i18n.Tf("log_app_005", "✅ Google OAuth credentials.json başarıyla içe aktarıldı: %s", targetPath))
	return true, nil
}

// OpenGoogleCloudConsole opens the Google Cloud API Credentials dashboard in the default browser.
func (a *App) OpenGoogleCloudConsole() {
	if rctx := a.runtimeCtx(); rctx != nil {
		runtime.BrowserOpenURL(rctx, "https://console.cloud.google.com/apis/credentials")
	}
}

// workingFolderTarget is the folder OpenWorkingFolder shows: the data
// directory or one of its logs/tokens/lang subfolders (created if missing).
// On Windows, in the exe-dir layout only, a folder whose writes were
// redirected by UAC virtualization is shown from the VirtualStore instead;
// the installed layout's per-user folder is never virtualised.
func workingFolderTarget(goos, folderName, localAppData string) string {
	baseDir := appdir.Dir()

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

	if goos == "windows" && appdir.IsExeDir() && localAppData != "" {
		vPath := appdir.VirtualStoreDir(localAppData, target)
		if fi, err := os.Stat(vPath); err == nil && fi.IsDir() {
			target = vPath
		}
	}
	return target
}

// OpenWorkingFolder opens the specified subfolder or the application data directory
// (see pkg/appdir) in the operating system's file explorer.
func (a *App) OpenWorkingFolder(folderName string) error {
	target := workingFolderTarget(goruntime.GOOS, folderName, os.Getenv("LOCALAPPDATA"))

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

// concurrencyModeOf returns the configured concurrency mode (WP3); "fixed"
// when the config could not be loaded (§8-D1 default).
func concurrencyModeOf(cfg *config.AppConfig, err error) string {
	if err != nil || cfg == nil {
		return config.ConcurrencyModeFixed
	}
	return config.NormalizeConcurrencyMode(cfg.ConcurrencyMode)
}

// NewApp creates a new App application struct
func NewApp() *App {
	// Windows installed layout: move the old data out of Program Files
	// BEFORE anything below reads config.json, accounts.json, tokens or
	// .master_key, and before startup opens queue.db. No-op elsewhere.
	migration := migrateInstalledDataDir()
	if migration.Blocked() {
		// Another instance blocks a needed migration, or no per-user data
		// directory is usable: do nothing at all here (no config, logger,
		// directories, accounts, tokens, tray or queue). main shows a
		// message and exits without starting the UI.
		return &App{dataMigration: migration}
	}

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
		dataMigration:     migration,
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
	app.logDataMigration(migration)

	app.accountManager = gdrive.NewAccountManager(app.LogToUI)
	// WP4: daily upload counter; queue.db is attached as its store at startup.
	app.quotaTracker = gdrive.NewDailyUploadTracker(nil, nil)
	app.quotaTracker.SetSoftLimitBytes(cfg.DailyUploadSoftLimitBytes())
	app.quotaTracker.SetDefaultAccountResolver(app.defaultAccountID)
	app.quotaTracker.SetLogger(app.LogToUI)
	app.ncManager = ncommander.NewManager(nil, app.LogToUI, app.emit)
	// SFTP/FTPS TOFU notices (first connection, forgotten key) go to the UI log.
	ncommander.SetKnownHostsLogger(app.LogToUI)
	if app.ncManager != nil {
		app.ncManager.SetRateLimiter(app.globalRateLimiter)
		// Diff list: "gdrive" and "gdrive:<default account>" are the same Drive.
		app.ncManager.SetDefaultGDriveAccountResolver(app.defaultAccountID)
		// WP7: orphan target folder cleanup (config.json only, default on).
		app.ncManager.SetCleanupEmptyCreatedDirs(cfg.CleanupEmptyCreatedDirsEnabled())
		// WP3: fixed / auto (AIMD) concurrency, default fixed (§8-D1).
		app.ncManager.SetConcurrencyMode(concurrencyModeOf(cfg, nil))
		app.ncManager.SetDailyUploadTracker(app.quotaTracker) // WP4
		app.setStorageSpaceGuard(cfg.StorageSpaceGuardEnabled())
	}
	// WP6: idempotent Drive creates (config.json only, default on).
	gdrive.SetStrictIdempotentCreate(cfg.StrictIdempotentCreateEnabled())
	gdrive.SetIdempotentCreateLogger(app.LogToUI)
	// WP9: API retry count and backoff cap (config.json only).
	gdrive.SetAPIRetryLimits(cfg.APIMaxRetriesValue(), time.Duration(cfg.APIMaxBackoffSecondsValue())*time.Second)
	// WP10: Google rate-limit pauses are shown in the UI (drive:throttle).
	app.attachThrottleEvents(gdrive.DefaultThrottles)
	app.minimizeToTray.Store(minToTray)
	app.enableNotifications.Store(enableNotif)
	return app
}

// startup is called when the app starts. The context is saved
// so we can call the runtime methods
func (a *App) startup(ctx context.Context) {
	a.setContext(ctx)
	if a.dataMigration.Blocked() {
		// main never starts the UI for a blocked instance; this is a last
		// safety net if it ever does.
		if ctx != nil {
			runtime.Quit(ctx)
		}
		return
	}
	if cfg, err := config.LoadConfig(); err == nil && cfg != nil {
		a.SetLogLanguage(cfg.SelectedLanguage)
	}
	if a.ncManager != nil {
		a.ncManager.SetCallbacks(a.LogToUI, a.emit)
		ncommander.SetTailscaleLogFunc(a.LogToUI)
		if profiles, err := a.loadProfiles(); err == nil && len(profiles) > 0 {
			for _, p := range profiles {
				a.ncManager.RegisterRemoteProfile(p)
			}
		}
		a.dropSessionOnlySupervisorToken()
		if hostMgr := a.ncManager.HostManager(); hostMgr != nil {
			if cfg, err := config.LoadConfig(); err == nil && cfg != nil {
				a.applyNCShareNetworkConfig(cfg)
				a.applyCloudRelayConfig(cfg)
			}
			if a.tryAttachShareService() {
				a.LogToUI("INFO", i18n.T("log_app_006", "Paylaşım servisi arka planda çalışıyor — yerel IPC üzerinden bağlanıldı."))
				a.emit("nc:shares-changed", map[string]string{"action": "service_attached"})
			} else {
				loadShares := func(hm *ncommander.NCShareHostManager) {
					loaded, err := hm.LoadPersistentShares()
					if err != nil {
						a.LogToUI("ERROR", i18n.Tf("log_app_007", "NCShare: Kalıcı paylaşımlar yüklenemedi: %v", err))
						return
					}
					if len(loaded) > 0 {
						a.LogToUI("INFO", i18n.Tf("log_app_008", "NCShare: %d kalıcı paylaşım başarıyla yüklendi", len(loaded)))
						a.emit("nc:shares-changed", map[string]interface{}{"action": "loaded", "count": len(loaded)})
					}
				}
				if ctx != nil {
					go loadShares(hostMgr)
				} else {
					loadShares(hostMgr)
				}
			}
		}
		if m := a.currentAccountManager(); m != nil {
			for _, acc := range m.GetAccounts() {
				go func(profile gdrive.GDriveAccountProfile) {
					srv, _, err := a.accountService(a.opCtx(), profile.ID)
					if err == nil && srv != nil {
						a.ncManager.RegisterGDriveAccount(profile.ID, profile.Email, srv)
						if profile.IsDefault {
							a.adoptStartupDefaultService(profile.ID, srv)
						}
					}
				}(acc)
			}
		}

		// Initialize SQLite persistent queue (not in an instance that must
		// close because another instance blocks the data migration: it must
		// not create queue.db in the not yet migrated data directory).
		if a.dataMigration.OtherInstance {
			a.LogToUI("WARNING", i18n.T("log_app_009", "Kuyruk veritabanı açılmadı: başka bir GDrive Araçları penceresi açık ve veri taşıma bekliyor."))
		} else if a.initQueueDB(queueDBPath()) {
			a.startQuotaResumeWatcher(quotaResumeCheckInterval)
		}
	}

	// Initialize and start Windows System Tray Manager
	tm := tray.NewTrayManager(
		func() {
			a.RestoreFromTray()
		},
		func() {
			if rctx := a.runtimeCtx(); rctx != nil {
				runtime.Quit(rctx)
			}
		},
	)
	a.stateMu.Lock()
	a.trayManager = tm
	a.stateMu.Unlock()
	if tm != nil {
		_ = tm.Start()
	}

	if ctx != nil {
		runtime.OnFileDrop(ctx, func(x, y int, paths []string) {
			a.emit("file:drop", map[string]interface{}{
				"x":     x,
				"y":     y,
				"paths": paths,
			})
		})
	}

	// Background watcher for minimize to system tray (RAM cache based, zero disk I/O)
	a.startTrayWatcher(500 * time.Millisecond)
	a.startTailscaleYieldWatcher(tailscaleYieldInterval)
}

// quotaResumeCheckInterval is how often paused jobs are checked for their
// resume time (WP4).
const quotaResumeCheckInterval = 30 * time.Second

// queueDBPath is the persistent NCommander queue in the application data directory.
func queueDBPath() string { return appdir.Path("queue.db") }

// initQueueDB opens queue.db (migrating an old file, WP4), attaches it to the
// daily upload counter and offers the unfinished jobs of the previous session
// to the user ("nc:unrecovered_jobs"). Paused jobs whose resume time is still
// ahead are not offered now: the resume watcher asks when they are due. A
// queue.db that cannot be opened or migrated is logged and the app runs on
// without the persistent queue. Returns whether the queue is available.
func (a *App) initQueueDB(dbPath string) bool {
	if initErr := a.ncManager.InitQueueDB(dbPath); initErr != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_010", "NCommander SQLite veritabanı başlatılamadı (kuyruk kaydı bu oturumda kullanılamayacak): %v", initErr))
		return false
	}
	if a.quotaTracker != nil {
		a.quotaTracker.SetStore(a.ncManager.GetQueueDB())
	}
	watcher := ncommander.NewQuotaResumeWatcher(a.ncManager)
	a.quotaWatchMu.Lock()
	a.quotaWatcher = watcher
	a.quotaWatchMu.Unlock()
	// Unfinished (PENDING, RUNNING, due/manual PAUSED_QUOTA) jobs from
	// previous sessions.
	if unrecovered, qErr := a.ncManager.GetRecoverableJobs(); qErr == nil && len(unrecovered) > 0 {
		watcher.MarkNotified(unrecovered)
		a.LogToUI("WARNING", i18n.Tf("log_app_011", "NCommander: Önceki oturumdan kalan %d tamamlanmamış aktarım işi tespit edildi.", len(unrecovered)))
		a.emit("nc:unrecovered_jobs", unrecovered)
	}
	return true
}

// checkQuotaResumeDue reports paused jobs whose resume time has come (each
// once) as "nc:quota_resume_due"; the UI asks the user whether to resume
// them. Nothing is started here (§8-D2: no silent automatic start).
func (a *App) checkQuotaResumeDue(now time.Time) {
	a.quotaWatchMu.Lock()
	w := a.quotaWatcher
	a.quotaWatchMu.Unlock()
	if w == nil {
		return
	}
	if due := w.Due(now); len(due) > 0 {
		a.LogToUI("INFO", i18n.Tf("log_app_012", "NCommander: Kota nedeniyle duraklatılan %d işin bekleme süresi doldu; devam ettirme onayı isteniyor.", len(due)))
		a.emit("nc:quota_resume_due", due)
	}
}

// startQuotaResumeWatcher checks paused jobs every interval until shutdown.
func (a *App) startQuotaResumeWatcher(interval time.Duration) {
	a.quotaWatchMu.Lock()
	defer a.quotaWatchMu.Unlock()
	if a.quotaWatchCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.quotaWatchCancel = cancel
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				a.checkQuotaResumeDue(now)
			}
		}
	}()
}

func (a *App) stopQuotaResumeWatcher() {
	a.quotaWatchMu.Lock()
	cancel := a.quotaWatchCancel
	a.quotaWatchCancel = nil
	a.quotaWatchMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// setStorageSpaceGuard applies config storage_space_guard (WP4 review) to
// NCommander and the pre-flight; the upload engine gets it at each start.
func (a *App) setStorageSpaceGuard(on bool) {
	a.spaceGuardOff.Store(!on)
	if a.ncManager != nil {
		a.ncManager.SetStorageSpaceGuard(on)
	}
}

// defaultAccountID returns the default Google account ID ("" if none): the
// daily counter key of the App's default Drive service (upload tab, default
// NCommander source).
func (a *App) defaultAccountID() string {
	if m := a.currentAccountManager(); m != nil {
		if def := m.GetDefaultAccount(); def != nil {
			return def.ID
		}
	}
	return ""
}

// adoptStartupDefaultService installs the default account's service fetched
// in the background at startup. It runs under authMu and is skipped when the
// account is no longer the default (SetDefaultGDriveAccount ran meanwhile) or
// a service is already installed (an explicit authentication won the race).
func (a *App) adoptStartupDefaultService(accountID string, srv *drive.Service) {
	a.authMu.Lock()
	defer a.authMu.Unlock()
	if m := a.currentAccountManager(); m != nil {
		if def := m.GetDefaultAccount(); def == nil || def.ID != accountID {
			return
		}
	}
	if a.getDriveService() != nil {
		return
	}
	a.setServices(srv, nil, false)
	if err := a.ensureEngines(); err != nil {
		a.LogToUI("WARNING", i18n.Tf("log_app_013", "Başlangıç hesabı motorlara aktarılamadı: %v", err))
	}
}

// startTrayWatcher starts the minimize-to-tray watcher (at most one). It is
// stopped by stopTrayWatcher (called from shutdown).
func (a *App) startTrayWatcher(interval time.Duration) {
	a.trayWatchMu.Lock()
	defer a.trayWatchMu.Unlock()
	if a.trayWatchCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	a.trayWatchCancel, a.trayWatchDone = cancel, done
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				a.checkMinimizeToTray()
			}
		}
	}()
}

func (a *App) checkMinimizeToTray() {
	rctx := a.runtimeCtx()
	if rctx == nil {
		return
	}
	if tray.HasTraySupport() && a.minimizeToTray.Load() {
		if runtime.WindowIsMinimised(rctx) && a.isAppMinimized.CompareAndSwap(false, true) {
			runtime.WindowHide(rctx)
		}
	}
}

// stopTrayWatcher signals the watcher to exit and returns a channel closed
// when it has exited (nil if none was running). It does not wait: shutdown
// may run on the UI thread, which a pending window call would need.
func (a *App) stopTrayWatcher() <-chan struct{} {
	a.trayWatchMu.Lock()
	cancel, done := a.trayWatchCancel, a.trayWatchDone
	a.trayWatchCancel, a.trayWatchDone = nil, nil
	a.trayWatchMu.Unlock()
	if cancel != nil {
		cancel()
	}
	return done
}

// shutdown is called when the app closes
func (a *App) shutdown(ctx context.Context) {
	a.dropSessionOnlySupervisorToken()
	a.stopDirectRelaySyncLoop()
	a.stopTailscaleYieldWatcher()
	a.detachShareService()
	a.stopTrayWatcher()
	a.stopQuotaResumeWatcher()
	a.StopAllOperations()
	// Review: files that finish while the engines stop still record their
	// queue items and daily-counter bytes in queue.db. Wait (bounded) for
	// the engines before closing it; the tracker keeps the store (writes
	// after Close are dropped silently by QueueDB, never a panic).
	a.waitOperationsStopped(shutdownDrainTimeout)
	if a.ncManager != nil {
		if hostMgr := a.ncManager.HostManager(); hostMgr != nil {
			_ = hostMgr.Close()
		}
		_ = ncommander.CloseEmbeddedTailscale()
		if qdb := a.ncManager.GetQueueDB(); qdb != nil {
			_ = qdb.Checkpoint()
			_ = qdb.Close()
		}
	}
	if tm := a.getTrayManager(); tm != nil {
		tm.Stop()
	}
}

// shutdownDrainTimeout bounds how long shutdown waits for stopping engines.
const shutdownDrainTimeout = 3 * time.Second

// waitOperationsStopped polls until no engine runs or timeout passes.
func (a *App) waitOperationsStopped(timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for a.IsAnyOperationRunning() && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
}

// IsAnyOperationRunning checks if any background sync, upload, Gmail, or NCommander worker is active
func (a *App) IsAnyOperationRunning() bool {
	if ue := a.getUploadEngine(); ue != nil && ue.IsRunning() {
		return true
	}
	if se := a.getSyncEngine(); se != nil && se.IsRunning() {
		return true
	}
	if ge := a.getGmailEngine(); ge != nil && ge.IsRunning() {
		return true
	}
	if a.ncManager != nil && a.ncManager.IsRunning() {
		return true
	}
	return false
}

// StopAllOperations gracefully stops all active background processes across all engines
func (a *App) StopAllOperations() {
	if ue := a.getUploadEngine(); ue != nil && ue.IsRunning() {
		ue.Stop()
	}
	if se := a.getSyncEngine(); se != nil && se.IsRunning() {
		se.Stop()
	}
	if ge := a.getGmailEngine(); ge != nil && ge.IsRunning() {
		ge.Stop()
	}
	if a.ncManager != nil && a.ncManager.IsRunning() {
		a.ncManager.Stop()
	}
}

// confirmsClose reads the answer of the close dialog: the Windows and GTK
// dialogs answer "Yes"/"No", macOS returns the button text.
func confirmsClose(answer string) bool {
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "yes", "evet", "kapat":
		return true
	}
	return false
}

// beforeClose intercepts window close events and prompts the user if any operation is running
func (a *App) beforeClose(ctx context.Context) (prevent bool) {
	if ctx == nil {
		ctx = a.runtimeCtx()
	}
	if a.IsAnyOperationRunning() {
		if ctx == nil {
			// The confirmation dialog cannot be shown without a Wails context;
			// behave like a failed dialog: keep the window open.
			return true
		}
		// Windows ignores Buttons, shows Yes/No and selects "No" only when the
		// default button is literally "No".
		defaultButton := "Hayır"
		if goruntime.GOOS == "windows" {
			defaultButton = "No"
		}
		res, err := runtime.MessageDialog(ctx, runtime.MessageDialogOptions{
			Type:          runtime.QuestionDialog,
			Title:         "Aktif İşlem Devam Ediyor",
			Message:       "Arka planda devam eden dosya aktarım veya eşitleme işlemleri bulunmaktadır.\n\nUygulama yine de kapatılsın mı?",
			Buttons:       []string{"Evet", "Hayır"},
			DefaultButton: defaultButton,
			CancelButton:  "Hayır",
		})
		if err != nil || !confirmsClose(res) {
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
	if rctx := a.runtimeCtx(); rctx != nil {
		a.isAppMinimized.Store(false)
		runtime.WindowShow(rctx)
		runtime.WindowUnminimise(rctx)
	}
}

// MinimizeToTray manually hides the window into system tray if supported (Windows), or minimizes to taskbar.
func (a *App) MinimizeToTray() {
	if rctx := a.runtimeCtx(); rctx != nil {
		if tray.HasTraySupport() && a.minimizeToTray.Load() {
			runtime.WindowHide(rctx)
			a.isAppMinimized.Store(true)
		} else {
			runtime.WindowMinimise(rctx)
		}
	}
}

// ShowNotification displays native desktop notification (Windows Tray / Linux notify-send) and emits event
func (a *App) ShowNotification(title string, message string) {
	if !a.enableNotifications.Load() {
		return
	}

	if tm := a.getTrayManager(); tm != nil {
		tm.ShowNotification(title, message)
	}

	a.emit("app:notification", map[string]string{
		"title":   title,
		"message": message,
	})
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
	a.emit("log:message", map[string]string{
		"level":   level,
		"message": cleanMsg,
	})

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
	rctx := a.runtimeCtx()
	if rctx == nil {
		a.LogToUI("ERROR", i18n.T("log_app_014", "Klasör seçimi hatası: uygulama henüz hazır değil"))
		return ""
	}
	selection, err := runtime.OpenDirectoryDialog(rctx, runtime.OpenDialogOptions{
		Title: "Yerel Senkronizasyon Klasörünü Seçin",
	})
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_015", "Klasör seçimi hatası: %v", err))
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
			a.LogToUI("WARNING", i18n.Tf("log_app_016", "Yerel arama sırasında hata (%s): %v", rootPath, err))
		}

		if len(results) >= maxResults {
			break
		}
	}

	return results, nil
}

// GetConfig loads settings
func (a *App) GetConfig() (*config.AppConfig, error) {
	cfg, err := config.LoadConfig()
	if cfg != nil && cfg.ShareService != nil {
		cfg.ShareService.SanitizeForUI()
	}
	if cfg != nil && cfg.CloudRelay != nil {
		cfg.CloudRelay.SanitizeForUI()
		if a.sessionSupervisorToken() != "" {
			cfg.CloudRelay.SupervisorActive = true
			cfg.CloudRelay.SupervisorRemember = false
		}
	}
	return cfg, err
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

	// Always preserve backend-only settings and encrypted secrets (e.g. ShareService.SMTPPassword).
	onDisk, _ := config.LoadConfig()
	prevAutoStart := false
	if onDisk != nil && onDisk.ShareService != nil {
		prevAutoStart = onDisk.ShareService.AutoStartOnBoot
	}
	config.KeepBackendOnlySettings(&cfg, onDisk)
	cfg.ConcurrencyMode = config.NormalizeConcurrencyMode(cfg.ConcurrencyMode)
	if a.quotaTracker != nil {
		a.quotaTracker.SetSoftLimitBytes(cfg.DailyUploadSoftLimitBytes()) // WP4
	}
	a.setStorageSpaceGuard(cfg.StorageSpaceGuardEnabled())
	gdrive.SetStrictIdempotentCreate(cfg.StrictIdempotentCreateEnabled()) // WP6
	// WP9: API retry count and backoff cap.
	gdrive.SetAPIRetryLimits(cfg.APIMaxRetriesValue(), time.Duration(cfg.APIMaxBackoffSecondsValue())*time.Second)
	if a.ncManager != nil {
		a.ncManager.SetCleanupEmptyCreatedDirs(cfg.CleanupEmptyCreatedDirsEnabled())
		a.ncManager.SetConcurrencyMode(cfg.ConcurrencyMode)
		a.applyNCShareNetworkConfig(&cfg)
		a.applyCloudRelayConfig(&cfg)
	}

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

	a.LogToUI("INFO", i18n.Tf("log_app_017", "Yapılandırma kaydedildi (Dil: '%s', İndirme Klasörü ID: '%s', Yükleme Drive: '%s', Yüklenecek Klasörler: %d adet, Sekme: '%s')", cfg.SelectedLanguage, cfg.DriveFolderID, cfg.UploadTargetDriveName, len(cfg.UploadLocalPaths), cfg.ActiveTab))
	if err := config.SaveConfig(&cfg); err != nil {
		return err
	}

	if client := a.activeShareServiceClient(); client != nil {
		rCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if _, rerr := client.ReloadConfig(rCtx); rerr != nil {
			a.LogToUI("WARNING", i18n.Tf("log_app_018", "Paylaşım servisi ayarları canlı yenilenemedi: %v", rerr))
		}
		cancel()
	}
	if cfg.ShareService != nil && cfg.ShareService.AutoStartOnBoot != prevAutoStart {
		osSt := shareservice.QueryOSStatus(appdir.Dir())
		if osSt.Installed {
			if serr := shareservice.SetAutoStart(appdir.Dir(), cfg.ShareService.AutoStartOnBoot); serr != nil {
				a.LogToUI("WARNING", i18n.Tf("log_app_019", "Servis otomatik başlatma ayarı güncellenemedi: %v", serr))
			}
		}
	}
	return nil
}

// GetFavorites loads favorites from favorites.json in the working directory
func (a *App) GetFavorites() (*config.FavoritesData, error) {
	return config.LoadFavorites()
}

// SaveFavorites saves favorites into favorites.json in the working directory
func (a *App) SaveFavorites(data config.FavoritesData) error {
	return config.SaveFavorites(&data)
}

// langCodePattern restricts language codes to e.g. "tr", "en", "pt-BR" so the
// code can never be used as a path ("../", separators...).
var langCodePattern = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z]{2,4})?$`)

// GetLanguageFile reads external lang/lang_XX.json dictionary first (so user edits take effect immediately),
// and falls back to embedded dictionary if disk files are missing.
func (a *App) GetLanguageFile(langCode string) (string, error) {
	if langCode == "" {
		langCode = "tr"
	}
	if !langCodePattern.MatchString(langCode) {
		return "", fmt.Errorf("geçersiz dil kodu: %q", langCode)
	}

	// 1. FIRST PRIORITY: Read DISK file (User's custom edits in lang/*.json take immediate effect!)
	// Exe-dir layout (Windows, build/bin, portable): working directory, then
	// the data directory (= the executable's directory), as before.
	// User-config / Windows installed layout: the working directory is
	// never consulted; <data dir>/lang (user overrides), then the
	// executable's directory (e.g. packaged next to the binary).
	baseName := fmt.Sprintf("lang_%s.json", langCode)
	var bytes []byte
	err := os.ErrNotExist
	if appdir.LegacyLookups() {
		bytes, err = os.ReadFile(filepath.Join("lang", baseName))
	}
	if err != nil {
		bytes, err = os.ReadFile(appdir.Path("lang", baseName))
	}
	if err != nil {
		if exeDir := appdir.ExeDir(); exeDir != "" && exeDir != appdir.Dir() {
			bytes, err = os.ReadFile(filepath.Join(exeDir, "lang", baseName))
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

// SetLogLanguage switches the language of backend log and status messages
// to the one selected in the UI. Turkish or an unknown code keeps Turkish.
func (a *App) SetLogLanguage(langCode string) {
	if langCode == "" || langCode == "tr" {
		_ = i18n.Load("tr", "")
		return
	}
	text, err := a.GetLanguageFile(langCode)
	if err != nil {
		_ = i18n.Load("tr", "")
		return
	}
	_ = i18n.Load(langCode, text)
}

// EnsureDriveAuthenticated initializes the primary Google Drive service and engines if not already initialized, without waiting for Gmail.
func (a *App) EnsureDriveAuthenticated() bool {
	if a.getDriveService() != nil {
		_ = a.ensureEngines()
		return true
	}

	a.authMu.Lock()
	defer a.authMu.Unlock()
	if a.getDriveService() != nil { // authenticated by a concurrent caller
		_ = a.ensureEngines()
		return true
	}

	a.LogToUI("INFO", i18n.T("log_app_020", "Google Drive servisi doğrulanıyor..."))
	srv, err := a.newDriveService(a.opCtx(), a.defaultTokenFile())
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_021", "Drive kimlik doğrulama başarısız: %v", err))
		return false
	}

	a.setServices(srv, nil, false)
	if err := a.ensureEngines(); err != nil {
		a.LogToUI("WARNING", i18n.Tf("log_app_022", "Çalışan motor(lar) yeni Drive oturumuna işlem bitince geçecek: %v", err))
	}
	return true
}

// EnsureAuthenticated initializes Drive & Gmail services if not done already.
// Existing engines are never replaced; see ensureEngines.
func (a *App) EnsureAuthenticated() bool {
	if a.getDriveService() != nil && a.getGmailService() != nil {
		_ = a.ensureEngines()
		return true
	}

	a.authMu.Lock()
	defer a.authMu.Unlock()
	if a.getDriveService() != nil && a.getGmailService() != nil {
		_ = a.ensureEngines()
		return true
	}

	a.LogToUI("INFO", i18n.T("log_app_023", "Google Drive & Gmail servisleri doğrulanıyor..."))
	tokenFile := a.defaultTokenFile()
	ctx := a.opCtx()

	srv, err := a.newDriveService(ctx, tokenFile)
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_021", "Drive kimlik doğrulama başarısız: %v", err))
		return false
	}

	gmailSrv, err := a.newGmailService(ctx, tokenFile)
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_024", "Gmail kimlik doğrulama başarısız: %v", err))
		return false
	}

	a.setServices(srv, gmailSrv, true)
	if err := a.ensureEngines(); err != nil {
		a.LogToUI("WARNING", i18n.Tf("log_app_025", "Çalışan motor(lar) yeni oturuma işlem bitince geçecek: %v", err))
	}
	return true
}

// ScanDuplicateFolders returns a preview of duplicate folder groups without modifying any files
func (a *App) ScanDuplicateFolders(driveFolderID string) (*gdrive.DedupResult, error) {
	if !a.EnsureDriveAuthenticated() {
		return nil, fmt.Errorf("Drive servisine bağlanılamadı")
	}

	if driveFolderID == "" {
		driveFolderID = "root"
	}

	srv := a.getDriveService()
	if srv == nil {
		return nil, fmt.Errorf("Drive servisine bağlanılamadı")
	}
	return gdrive.ScanDuplicateFolders(a.opCtx(), srv, driveFolderID)
}

// StartDeduplicateDriveFolders starts background deduplication with progress, pause/resume and live logging
func (a *App) StartDeduplicateDriveFolders(driveFolderID string) string {
	// EnsureDriveAuthenticated creates the dedup engine if needed and pushes the
	// current Drive service into it (ensureEngines).
	if !a.EnsureDriveAuthenticated() {
		return "Drive servisine bağlanılamadı."
	}
	de := a.getDedupEngine()
	if de == nil {
		return "Drive servisine bağlanılamadı."
	}

	a.engineMu.Lock()
	defer a.engineMu.Unlock()
	if de.IsRunning() {
		return "Mükerrer klasör birleştirme işlemi zaten çalışıyor."
	}
	if driveFolderID == "" {
		driveFolderID = "root"
	}

	a.LogToUI("INFO", i18n.Tf("log_app_035", "Mükerrer Klasör Birleştirme Motoru başlatılıyor (Hedef ID: %s)...", driveFolderID))
	a.noteDriveTabTarget()
	de.StartDeduplicate(a.opCtx(), driveFolderID)
	return "OK"
}

// PauseDedup pauses active deduplication process
func (a *App) PauseDedup() {
	if de := a.getDedupEngine(); de != nil && de.IsRunning() {
		de.Pause()
	}
}

// ResumeDedup resumes paused deduplication process
func (a *App) ResumeDedup() {
	if de := a.getDedupEngine(); de != nil && de.IsRunning() {
		de.Resume()
	}
}

// StopDedup stops active deduplication process
func (a *App) StopDedup() {
	if de := a.getDedupEngine(); de != nil && de.IsRunning() {
		de.Stop()
	}
}

// executeWithAuthRecovery runs a Drive operation with authentication check, debug logging, and automatic invalid_grant token recovery
func executeWithAuthRecovery[T any](a *App, debugMsg string, op func(srv *drive.Service) (T, error)) (T, error) {
	var zero T
	if !a.EnsureAuthenticated() {
		return zero, fmt.Errorf("Drive servisine bağlanılamadı")
	}
	if debugMsg != "" {
		a.LogToUI("DEBUG", debugMsg)
	}
	srv := a.getDriveService()
	if srv == nil {
		return zero, fmt.Errorf("Drive servisine bağlanılamadı")
	}
	res, err := op(srv)
	// Only a real token-endpoint rejection counts; a substring match would
	// also fire on API error bodies or on a query text inside a network error.
	if err != nil && gdrive.IsDefinitiveTokenRejection(err) {
		a.LogToUI("WARNING", i18n.T("log_app_036", "OAuth token süresi dolmuş veya iptal edilmiş (invalid_grant). Oturum sıfırlanıp yeniden giriş isteniyor..."))
		a.resetAuthAfterInvalidGrant(srv)
		if a.EnsureAuthenticated() {
			if newSrv := a.getDriveService(); newSrv != nil {
				return op(newSrv)
			}
		}
	}
	return res, err
}

// resetAuthAfterInvalidGrant drops the Drive and Gmail services and deletes
// the token file that is actually in use: the default account's token, which
// EnsureAuthenticated loaded (gdrive.GetTokenFilePath may point at another
// account's token when the default one is missing). If another caller already
// recovered (the service is no longer the failed one) nothing is done, so a
// freshly obtained token is never deleted.
func (a *App) resetAuthAfterInvalidGrant(failed *drive.Service) {
	a.authMu.Lock()
	defer a.authMu.Unlock()

	a.stateMu.Lock()
	if a.srv != failed {
		a.stateMu.Unlock()
		return
	}
	a.srv = nil
	a.gmailSrv = nil
	a.stateMu.Unlock()

	// The account manager caches one service per account; drop the default
	// account's dead one so NCommander/startup lookups rebuild it.
	if m := a.currentAccountManager(); m != nil {
		if def := m.GetDefaultAccount(); def != nil {
			m.InvalidateService(def.ID)
		}
	}

	tokenPath := gdrive.ResolveTokenPath(a.defaultTokenFile())
	if err := os.Remove(tokenPath); err != nil && !os.IsNotExist(err) {
		a.LogToUI("WARNING", i18n.Tf("log_app_037", "Geçersiz token dosyası silinemedi (%s): %v", filepath.Base(tokenPath), err))
	}
}

// GetSubfolders fetches immediate subfolders for Lazy Loading with invalid_grant auto-recovery
func (a *App) GetSubfolders(parentID string) ([]gdrive.DriveItem, error) {
	return executeWithAuthRecovery(a, fmt.Sprintf("Alt klasörler talep edildi (Parent ID: '%s')", parentID), func(srv *drive.Service) ([]gdrive.DriveItem, error) {
		return gdrive.GetSubfolders(srv, parentID)
	})
}

// GetDriveItems fetches immediate folders and files for Tab 1 tree with invalid_grant auto-recovery
func (a *App) GetDriveItems(parentID string) ([]gdrive.DriveItem, error) {
	return executeWithAuthRecovery(a, fmt.Sprintf("Drive öğeleri talep edildi (Parent ID: '%s')", parentID), func(srv *drive.Service) ([]gdrive.DriveItem, error) {
		return gdrive.GetDriveItems(srv, parentID)
	})
}

// GetFolderDetails fetches folder info with invalid_grant auto-recovery
func (a *App) GetFolderDetails(folderID string) (*gdrive.DriveItem, error) {
	return executeWithAuthRecovery(a, fmt.Sprintf("Klasör detayları alınıyor (Folder ID: '%s')", folderID), func(srv *drive.Service) (*gdrive.DriveItem, error) {
		return gdrive.GetFolderDetails(srv, folderID)
	})
}

// SearchDrive searches files/folders across the entire Google Drive recursively by name
func (a *App) SearchDrive(query string, foldersOnly bool) ([]gdrive.DriveItem, error) {
	return executeWithAuthRecovery(a, fmt.Sprintf("Drive derin araması yapılıyor (Sorgu: '%s', Klasörler: %v)", query, foldersOnly), func(srv *drive.Service) ([]gdrive.DriveItem, error) {
		return gdrive.SearchDriveItems(srv, query, foldersOnly, 100)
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

	se := a.getSyncEngine()
	if se == nil {
		return "Drive servisine bağlanılamadı."
	}
	if se.IsRunning() {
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
	// Configure and start atomically w.r.t. other starters, so a concurrent
	// call cannot rewrite the settings of a run that has just started.
	a.engineMu.Lock()
	defer a.engineMu.Unlock()
	if se.IsRunning() {
		return "İndirme işlemi zaten çalışıyor."
	}
	se.CautionSuffix = cautionSuffix
	se.ConflictMode = conflictMode

	speedLog := "Sınırsız"
	if maxSpeedMBps > 0 {
		speedLog = fmt.Sprintf("%d MB/s", maxSpeedMBps)
	}
	a.LogToUI("INFO", i18n.Tf("log_app_038", "GDrive -> Lokal Senkronizasyon başlatılıyor... Seçilen Klasör Sayısı: %d, Yerel Yol: '%s' (Worker: %d, Hız: %s)", len(targets), localBasePath, workerCount, speedLog))
	se.SetConcurrencyMode(concurrencyModeOf(cfg, err)) // WP3
	a.noteDownloadTabTarget(localBasePath)
	se.StartSync(a.opCtx(), targets, localBasePath, workerCount, maxSpeedMBps)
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

	ue := a.getUploadEngine()
	if ue == nil {
		return "Drive servisine bağlanılamadı."
	}
	if ue.IsRunning() {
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
	a.engineMu.Lock()
	defer a.engineMu.Unlock()
	if ue.IsRunning() {
		return "Yükleme işlemi zaten çalışıyor."
	}
	a.LogToUI("INFO", i18n.Tf("log_app_039", "Lokal -> GDrive Yükleme başlatılıyor... Seçilen Yol Sayısı: %d (Hedef ID: %s, Çakışma Modu: %s, Worker: %d, Hız: %s)", len(localPaths), rootTargetDriveFolderID, conflictMode, workerCount, speedLog))
	ue.SetConcurrencyMode(concurrencyModeOf(cfg, err)) // WP3
	ue.SetStorageSpaceGuard(!a.spaceGuardOff.Load())   // WP4 review
	a.noteDriveTabTarget()
	ue.StartUpload(a.opCtx(), localPaths, rootTargetDriveFolderID, customSelections, conflictMode, workerCount, maxSpeedMBps)
	return "OK"
}

// PauseDownload pauses syncEngine (download)
func (a *App) PauseDownload() {
	if se := a.getSyncEngine(); se != nil && se.IsRunning() {
		se.Pause()
	}
}

// ResumeDownload resumes syncEngine (download)
func (a *App) ResumeDownload() {
	if se := a.getSyncEngine(); se != nil && se.IsRunning() {
		se.Resume()
	}
}

// StopDownload stops syncEngine (download)
func (a *App) StopDownload() {
	if se := a.getSyncEngine(); se != nil && se.IsRunning() {
		se.Stop()
	}
}

// PauseUpload pauses uploadEngine (upload)
func (a *App) PauseUpload() {
	if ue := a.getUploadEngine(); ue != nil && ue.IsRunning() {
		ue.Pause()
	}
}

// ResumeUpload resumes uploadEngine (upload)
func (a *App) ResumeUpload() {
	if ue := a.getUploadEngine(); ue != nil && ue.IsRunning() {
		ue.Resume()
	}
}

// StopUpload stops uploadEngine (upload)
func (a *App) StopUpload() {
	if ue := a.getUploadEngine(); ue != nil && ue.IsRunning() {
		ue.Stop()
	}
}

// PauseSync pauses sync or upload
func (a *App) PauseSync() {
	if se := a.getSyncEngine(); se != nil && se.IsRunning() {
		se.Pause()
	}
	if ue := a.getUploadEngine(); ue != nil && ue.IsRunning() {
		ue.Pause()
	}
}

// ResumeSync resumes sync or upload
func (a *App) ResumeSync() {
	if se := a.getSyncEngine(); se != nil && se.IsRunning() {
		se.Resume()
	}
	if ue := a.getUploadEngine(); ue != nil && ue.IsRunning() {
		ue.Resume()
	}
}

// StopSync stops sync or upload
func (a *App) StopSync() {
	if se := a.getSyncEngine(); se != nil && se.IsRunning() {
		se.Stop()
	}
	if ue := a.getUploadEngine(); ue != nil && ue.IsRunning() {
		ue.Stop()
	}
}

// GetSyncState returns running/paused state of either engine
func (a *App) GetSyncState() map[string]interface{} {
	isRunning := false
	isPaused := false

	if se := a.getSyncEngine(); se != nil && se.IsRunning() {
		isRunning = true
		isPaused = se.IsPaused()
	} else if ue := a.getUploadEngine(); ue != nil && ue.IsRunning() {
		isRunning = true
		isPaused = ue.IsPaused()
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
	// Engines created by the App share globalRateLimiter (set at creation,
	// never reassigned), so reading their RateLimiter field here is race free.
	if se := a.getSyncEngine(); se != nil && se.RateLimiter != nil {
		se.RateLimiter.SetBytesPerSec(bps)
	}
	if ue := a.getUploadEngine(); ue != nil && ue.RateLimiter != nil {
		ue.RateLimiter.SetBytesPerSec(bps)
	}
	if a.ncManager != nil {
		a.ncManager.SetMaxSpeedMBps(maxSpeedMBps)
	}
}

// StartGmailAttachmentSave begins downloading email attachments to Google Drive
func (a *App) StartGmailAttachmentSave(cfg gmail.GmailAttachmentConfig) error {
	// The default account's token vanished: drop the cached sessions so they
	// are re-authenticated below.
	if _, err := os.Stat(gdrive.ResolveTokenPath(a.defaultTokenFile())); os.IsNotExist(err) {
		a.authMu.Lock()
		a.setServices(nil, nil, true)
		a.authMu.Unlock()
	}

	if !a.EnsureAuthenticated() {
		return fmt.Errorf("Google Drive veya Gmail servisine bağlanılamadı.")
	}

	a.engineMu.Lock()
	defer a.engineMu.Unlock()
	ge := a.getGmailEngine()
	srv, gm := a.getDriveService(), a.getGmailService()
	if ge == nil || srv == nil || gm == nil {
		return fmt.Errorf("Google Drive veya Gmail servisine bağlanılamadı.")
	}
	if ge.IsRunning() {
		return fmt.Errorf("Gmail ek kaydetme işlemi zaten çalışıyor.")
	}

	ge.UpdateServices(gm, srv)
	ge.StartSaveAttachments(a.opCtx(), cfg)
	return nil
}

// PauseGmailAttachmentSave pauses the active Gmail saver process
func (a *App) PauseGmailAttachmentSave() {
	if ge := a.getGmailEngine(); ge != nil && ge.IsRunning() {
		ge.Pause()
	}
}

// ResumeGmailAttachmentSave resumes the paused Gmail saver process
func (a *App) ResumeGmailAttachmentSave() {
	if ge := a.getGmailEngine(); ge != nil && ge.IsRunning() {
		ge.Resume()
	}
}

// StopGmailAttachmentSave halts the active Gmail saver process
func (a *App) StopGmailAttachmentSave() {
	if ge := a.getGmailEngine(); ge != nil && ge.IsRunning() {
		ge.Stop()
	}
}

// GetGmailSaveState returns running/paused state of Gmail attachment engine
func (a *App) GetGmailSaveState() map[string]interface{} {
	isRunning := false
	isPaused := false

	if ge := a.getGmailEngine(); ge != nil && ge.IsRunning() {
		isRunning = true
		isPaused = ge.IsPaused()
	}

	return map[string]interface{}{
		"is_running": isRunning,
		"is_paused":  isPaused,
	}
}

// GetAllEngineStates returns independent state of all 3 engines
func (a *App) GetAllEngineStates() map[string]interface{} {
	se, ue, ge, de := a.getSyncEngine(), a.getUploadEngine(), a.getGmailEngine(), a.getDedupEngine()

	isDownloadRunning := (se != nil && se.IsRunning())
	isDownloadPaused := (se != nil && se.IsPaused())

	isUploadRunning := (ue != nil && ue.IsRunning())
	isUploadPaused := (ue != nil && ue.IsPaused())

	isGmailRunning := (ge != nil && ge.IsRunning())
	isGmailPaused := (ge != nil && ge.IsPaused())

	isDedupRunning := (de != nil && de.IsRunning())
	isDedupPaused := (de != nil && de.IsPaused())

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
	a.LogToUI("INFO", i18n.Tf("log_app_040", "Yeni Drive Klasörü Oluşturuluyor: '%s' (Hedef ID: %s)", folderName, parentID))
	// The service may have been dropped concurrently (invalid_grant reset).
	srv := a.getDriveService()
	if srv == nil {
		return nil, fmt.Errorf("Drive servisine bağlanılamadı")
	}
	item, err := gdrive.CreateDriveFolder(srv, parentID, folderName)
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_041", "Klasör oluşturulurken hata: %v", err))
		return nil, err
	}
	a.LogToUI("INFO", i18n.Tf("log_app_042", "Yeni Drive Klasörü Oluşturuldu: '%s' (ID: %s)", item.Name, item.ID))
	return item, nil
}

// RenameDriveFolder renames a folder in Google Drive
func (a *App) RenameDriveFolder(folderID string, newName string) error {
	if !a.EnsureAuthenticated() {
		return fmt.Errorf("Drive servisine bağlanılamadı")
	}
	a.LogToUI("INFO", i18n.Tf("log_app_043", "Drive Klasörü Yeniden Adlandırılıyor (ID: %s) -> '%s'", folderID, newName))
	srv := a.getDriveService()
	if srv == nil {
		return fmt.Errorf("Drive servisine bağlanılamadı")
	}
	item, err := gdrive.RenameDriveFolder(srv, folderID, newName)
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_044", "Klasör yeniden adlandırılırken hata: %v", err))
		return err
	}
	a.LogToUI("INFO", i18n.Tf("log_app_045", "Drive Klasörü Başarıyla Yeniden Adlandırıldı: '%s' (ID: %s)", item.Name, item.ID))
	return nil
}

// --- NCOMMANDER WAILS API METHODS ---

var errSourceNotAuthenticated = errors.New("kaynak doğrulanamadı")

// The bracketed code is the contract with the frontend, which shows its own
// localized text and a setup button for it.
var errDropboxKeyMissing = errors.New("[DROPBOX_APP_KEY_MISSING] Dropbox anahtarı eksik. Kurulum ekranından anahtarınızı girin veya içe aktarın.")

// NCGetDrives returns all available local Windows drives
func (a *App) NCGetDrives() []ncommander.FileEntry {
	if a.ncManager == nil {
		return ncommander.GetDrives()
	}
	return a.ncManager.GetDrives()
}

// connectDropboxSource registers a "dropbox:<account>" source. It returns the
// failure, already logged, so the listing can tell a missing app key apart.
func (a *App) connectDropboxSource(source string) error {
	accID := ""
	if i := strings.Index(source, ":"); i >= 0 {
		accID = strings.TrimSpace(source[i+1:])
	}
	if accID == "" {
		a.LogToUI("ERROR", "Dropbox kaynağı için hesap kimliği belirtilmedi")
		return errSourceNotAuthenticated
	}
	m := a.dropboxAccounts()
	prof, err := m.GetAccount(accID)
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_046", "Dropbox hesabı doğrulanamadı (%s): %v", accID, err))
		return err
	}
	if a.ncManager == nil {
		a.LogToUI("ERROR", "NCommander yöneticisi başlatılmadı")
		return errSourceNotAuthenticated
	}
	if _, getErr := a.ncManager.GetSource(source); getErr == nil {
		return nil
	}
	client, err := m.ClientForAccount(a.opCtx(), prof.ID)
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_046", "Dropbox hesabı doğrulanamadı (%s): %v", prof.ID, err))
		return err
	}
	a.ncManager.RegisterDropboxAccount(prof.ID, prof.Email, prof.AccessMode, client)
	return nil
}

func (a *App) ensureSourceAuthenticated(sourceKind string) bool {
	trimmed := strings.TrimSpace(sourceKind)
	k := strings.ToLower(trimmed)
	if k == "gdrive" || strings.HasPrefix(k, "gdrive:") {
		if strings.HasPrefix(k, "gdrive:") {
			// Per-account sources do not touch the App's default services; the
			// account manager guards its own service cache.
			accID := strings.TrimSpace(trimmed[len("gdrive:"):])
			if accID == "" || strings.EqualFold(accID, "default") {
				return a.EnsureAuthenticated()
			}
			srv, prof, err := a.accountService(a.opCtx(), accID)
			if err != nil || srv == nil {
				a.LogToUI("ERROR", i18n.Tf("log_app_046", "Google Drive hesabı doğrulanamadı (%s): %v", accID, err))
				return false
			}
			if a.ncManager != nil && prof != nil {
				a.ncManager.RegisterGDriveAccount(prof.ID, prof.Email, srv)
			}
			return true
		}
		return a.EnsureAuthenticated()
	}

	if k == "dropbox" || strings.HasPrefix(k, "dropbox:") {
		return a.connectDropboxSource(trimmed) == nil
	}

	profID := trimmed
	hasGDriveLinkPrefix := strings.HasPrefix(k, "gdrive_link:")
	if hasGDriveLinkPrefix {
		profID = strings.TrimSpace(trimmed[len("gdrive_link:"):])
	}
	if profID != "" {
		if prof, err := a.findRemoteProfile(profID); err == nil && strings.EqualFold(strings.TrimSpace(prof.Protocol), "gdrive_link") {
			targetKind := "gdrive"
			if accID := strings.TrimSpace(prof.DriveAccountID); accID != "" && !strings.EqualFold(accID, "default") {
				targetKind = "gdrive:" + accID
			}
			if !a.ensureSourceAuthenticated(targetKind) {
				return false
			}
			if a.ncManager != nil {
				if _, getErr := a.ncManager.GetSource(trimmed); getErr != nil {
					a.ncManager.RegisterRemoteProfile(prof)
				}
			}
			return true
		}
	}
	return true
}

// GetGDriveAccounts returns all registered Google Drive accounts
func (a *App) GetGDriveAccounts() []gdrive.GDriveAccountProfile {
	return a.accounts().GetAccounts()
}

// AddNewGDriveAccount triggers OAuth authorization to register a new Google Drive account
func (a *App) AddNewGDriveAccount() (*gdrive.GDriveAccountProfile, error) {
	m := a.accounts()
	// Interactive OAuth flow: serialized with the other authentication flows.
	a.authMu.Lock()
	defer a.authMu.Unlock()
	addAccount := m.AddNewAccount
	if a.addAccountFunc != nil {
		addAccount = a.addAccountFunc
	}
	prof, err := addAccount(a.opCtx())
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_047", "Yeni Google Drive hesabı eklenemedi: %v", err))
		return nil, err
	}
	srv, _, srvErr := a.accountService(a.opCtx(), prof.ID)
	if srvErr == nil && srv != nil && a.ncManager != nil {
		a.ncManager.RegisterGDriveAccount(prof.ID, prof.Email, srv)
	}
	// Re-authorizing the default account (same e-mail: the profile is kept and
	// only its token is replaced, e.g. to grant Gmail permission) or adding the
	// first account: the App's cached Drive/Gmail services still belong to the
	// old token (or do not exist), so switch them and the engines now.
	isDefault := prof.IsDefault
	if def := m.GetDefaultAccount(); def != nil {
		isDefault = def.ID == prof.ID
	}
	if isDefault {
		a.installDefaultAccountServices(a.opCtx(), prof.ID, prof.TokenPath, srv, srvErr)
	}
	return prof, nil
}

// RemoveGDriveAccount deletes a registered Google Drive account and its token
func (a *App) RemoveGDriveAccount(accountID string) error {
	m := a.currentAccountManager()
	if m == nil {
		return nil
	}
	err := m.RemoveAccount(accountID)
	if err == nil && a.ncManager != nil {
		a.ncManager.UnregisterGDriveAccount(accountID)
	}
	return err
}

// accountSwitchBlocked reports whether an operation that would keep using the
// current default account's services is running.
func (a *App) accountSwitchBlocked() bool {
	if a.IsAnyOperationRunning() {
		return true
	}
	de := a.getDedupEngine()
	return de != nil && de.IsRunning()
}

// SetDefaultGDriveAccount sets which account is primary and switches the App's
// Drive/Gmail services and every engine (download, upload, dedup, Gmail,
// compare) to that account.
func (a *App) SetDefaultGDriveAccount(accountID string) error {
	const busyMsg = "aktif bir işlem devam ederken varsayılan Google Drive hesabı değiştirilemez"
	if a.accountSwitchBlocked() {
		return fmt.Errorf(busyMsg)
	}
	m := a.currentAccountManager()
	if m == nil {
		return nil
	}

	a.authMu.Lock()
	defer a.authMu.Unlock()
	if a.accountSwitchBlocked() { // an operation started while waiting for authMu
		return fmt.Errorf(busyMsg)
	}

	if err := m.SetDefaultAccount(accountID); err != nil {
		return err
	}

	ctx := a.opCtx()
	srv, _, srvErr := a.accountService(ctx, accountID)
	tokenPath := ""
	if acc := m.GetAccountByID(accountID); acc != nil {
		tokenPath = acc.TokenPath
	}
	a.installDefaultAccountServices(ctx, accountID, tokenPath, srv, srvErr)
	return nil
}

// installDefaultAccountServices makes srv (and a Gmail service built from
// tokenPath) the App's default services and pushes them into the engines.
// The caller must hold authMu. If srv could not be created the current
// services are dropped, so nothing keeps using a previous account/token and
// the next operation authenticates with the default account's token.
func (a *App) installDefaultAccountServices(ctx context.Context, accountID string, tokenPath string, srv *drive.Service, srvErr error) {
	if srvErr != nil || srv == nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_048", "Varsayılan Google Drive hesabının servisi başlatılamadı (%s): %v", accountID, srvErr))
		a.setServices(nil, nil, true)
		return
	}

	var gm *gmailapi.Service
	if tokenPath != "" {
		if g, gmErr := a.newGmailService(ctx, tokenPath); gmErr == nil {
			gm = g
		} else {
			// A Gmail service of another account/token must not be combined
			// with this Drive service; it is re-authenticated on demand.
			a.LogToUI("WARNING", i18n.Tf("log_app_049", "Varsayılan hesabın Gmail servisi başlatılamadı; Gmail işlemlerinde yeniden doğrulanacak: %v", gmErr))
		}
	}

	a.setServices(srv, gm, true)
	if err := a.ensureEngines(); err != nil {
		a.LogToUI("WARNING", i18n.Tf("log_app_050", "Varsayılan hesap servisleri değişti ancak çalışan motor(lar) işlem bitene kadar önceki oturumla devam ediyor: %v", err))
	}
}

// RefreshGDriveAccountQuota fetches updated storage usage from Google API
func (a *App) RefreshGDriveAccountQuota(accountID string) (*gdrive.GDriveAccountProfile, error) {
	m := a.currentAccountManager()
	if m == nil {
		return nil, fmt.Errorf("hesap yöneticisi başlatılmadı")
	}
	return m.RefreshQuota(a.opCtx(), accountID)
}

// GetDropboxIntegrationStatus reports which Dropbox OAuth modes have an app key.
func (a *App) GetDropboxIntegrationStatus() dropbox.IntegrationStatus {
	return dropbox.GetIntegrationStatus()
}

// SaveDropboxAppKeys stores the app keys typed in the guide; an empty field
// removes the user's key of that mode.
func (a *App) SaveDropboxAppKeys(full, appFolder string) error {
	if err := dropbox.SetAppKeys(dropbox.AppKeys{Full: full, AppFolder: appFolder}); err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_127", "Dropbox App Key kaydedilemedi: %v", err))
		return err
	}
	a.dropboxAppKeysChanged()
	return nil
}

// ImportDropboxAppKeysFile displays an OS file dialog and imports the app keys
// of a dropbox_app_keys.json file.
func (a *App) ImportDropboxAppKeysFile() (bool, error) {
	rctx := a.runtimeCtx()
	if rctx == nil {
		return false, fmt.Errorf("uygulama henüz hazır değil")
	}
	selectedFile, err := runtime.OpenFileDialog(rctx, runtime.OpenDialogOptions{
		Title:   i18n.T("log_app_128", "Dropbox App Key dosyasını seçin"),
		Filters: []runtime.FileFilter{{DisplayName: "JSON (*.json)", Pattern: "*.json"}},
	})
	if err != nil {
		return false, err
	}
	if selectedFile == "" {
		return false, nil // user cancelled dialog
	}
	if err := a.importDropboxAppKeys(selectedFile); err != nil {
		return false, err
	}
	return true, nil
}

func (a *App) importDropboxAppKeys(path string) error {
	data, err := os.ReadFile(path)
	if err == nil {
		var keys dropbox.AppKeys
		if keys, err = dropbox.ParseAppKeysFile(data); err == nil {
			err = dropbox.MergeAppKeys(keys)
		}
	}
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_129", "Dropbox App Key dosyası içe aktarılamadı: %v", err))
		return err
	}
	a.dropboxAppKeysChanged()
	return nil
}

// ExportDropboxAppKeysFile saves the app keys in use to a file chosen by the user.
func (a *App) ExportDropboxAppKeysFile() (bool, error) {
	rctx := a.runtimeCtx()
	if rctx == nil {
		return false, fmt.Errorf("uygulama henüz hazır değil")
	}
	// Fail before the dialog when there is nothing to export.
	if _, err := dropbox.ExportAppKeys(); err != nil {
		return false, err
	}
	target, err := runtime.SaveFileDialog(rctx, runtime.SaveDialogOptions{
		Title:           i18n.T("log_app_130", "Dropbox App Key dosyasını kaydedin"),
		DefaultFilename: dropbox.AppKeysFileName,
		Filters:         []runtime.FileFilter{{DisplayName: "JSON (*.json)", Pattern: "*.json"}},
	})
	if err != nil {
		return false, err
	}
	if target == "" {
		return false, nil // user cancelled dialog
	}
	if err := a.exportDropboxAppKeys(target); err != nil {
		return false, err
	}
	return true, nil
}

func (a *App) exportDropboxAppKeys(path string) error {
	data, err := dropbox.ExportAppKeys()
	if err == nil {
		err = fsutil.WriteFileAtomic(path, data, 0o600)
	}
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_131", "Dropbox App Key dosyası kaydedilemedi: %v", err))
		return err
	}
	a.LogToUI("INFO", i18n.Tf("log_app_132", "Dropbox App Key dosyası kaydedildi: %s", path))
	return nil
}

// OpenDropboxAppConsole opens the Dropbox developer app list in the default browser.
func (a *App) OpenDropboxAppConsole() {
	if rctx := a.runtimeCtx(); rctx != nil {
		runtime.BrowserOpenURL(rctx, "https://www.dropbox.com/developers/apps")
	}
}

func (a *App) dropboxAppKeysChanged() {
	a.LogToUI("INFO", i18n.T("log_app_133", "✅ Dropbox App Key kaydedildi."))
	// A token refresh may wait for the network; do not block the caller.
	go a.reconnectDropboxAccounts()
}

// reconnectDropboxAccounts registers accounts as NCommander sources after the
// app keys changed: those not connected yet, and those without a stored app
// key, whose client may have been built with the previous key.
func (a *App) reconnectDropboxAccounts() {
	if a.ncManager == nil {
		return
	}
	m := a.dropboxAccounts()
	for _, prof := range m.GetAccounts() {
		if prof.AppKey != "" {
			if _, err := a.ncManager.GetSource("dropbox:" + prof.ID); err == nil {
				continue
			}
		}
		client, err := m.ClientForAccount(a.opCtx(), prof.ID)
		if err != nil {
			a.LogToUI("WARNING", i18n.Tf("log_app_046", "Dropbox hesabı doğrulanamadı (%s): %v", prof.ID, err))
			continue
		}
		// The account may have been removed meanwhile.
		if _, err := m.GetAccount(prof.ID); err != nil {
			continue
		}
		a.ncManager.RegisterDropboxAccount(prof.ID, prof.Email, prof.AccessMode, client)
	}
}

// GetDropboxAccounts returns all registered Dropbox accounts.
func (a *App) GetDropboxAccounts() []dropbox.AccountProfile {
	return a.dropboxAccounts().GetAccounts()
}

// AddNewDropboxAccount runs the Dropbox OAuth flow for the requested access
// mode ("full" or "app_folder") and registers the new account as an
// NCommander source.
func (a *App) AddNewDropboxAccount(mode string) (*dropbox.AccountProfile, error) {
	accessMode, err := dropbox.ParseAccessMode(mode)
	if err != nil {
		return nil, err
	}
	m := a.dropboxAccounts()
	a.authMu.Lock()
	defer a.authMu.Unlock()
	prof, err := m.AddNewAccount(a.opCtx(), accessMode)
	if err != nil {
		a.LogToUI("ERROR", fmt.Sprintf("Yeni Dropbox hesabı eklenemedi: %v", err))
		return nil, err
	}
	if client, clientErr := m.ClientForAccount(a.opCtx(), prof.ID); clientErr != nil {
		a.LogToUI("WARNING", fmt.Sprintf("Dropbox hesabı eklendi ancak NCommander kaynağı şimdilik bağlanamadı: %v", clientErr))
	} else if a.ncManager != nil {
		a.ncManager.RegisterDropboxAccount(prof.ID, prof.Email, prof.AccessMode, client)
	}
	return prof, nil
}

// RemoveDropboxAccount removes a Dropbox account and its NCommander source.
func (a *App) RemoveDropboxAccount(accountID string) error {
	m := a.currentDropboxAccountManager()
	if m == nil {
		return nil
	}
	err := m.RemoveAccount(accountID)
	if err == nil && a.ncManager != nil {
		a.ncManager.UnregisterDropboxAccount(accountID)
	}
	return err
}

// RefreshDropboxAccountQuota refreshes the stored Dropbox storage usage.
func (a *App) RefreshDropboxAccountQuota(accountID string) (*dropbox.AccountProfile, error) {
	m := a.currentDropboxAccountManager()
	if m == nil {
		return nil, fmt.Errorf("Dropbox hesap yöneticisi başlatılmadı")
	}
	return m.RefreshQuota(a.opCtx(), accountID)
}

// NCListEntries lists files and folders for the given source kind and path
func (a *App) NCListEntries(sourceKind string, targetPath string) ([]ncommander.FileEntry, error) {
	authenticated := false
	if trimmed := strings.TrimSpace(sourceKind); strings.HasPrefix(strings.ToLower(trimmed), "dropbox:") {
		err := a.connectDropboxSource(trimmed)
		if errors.Is(err, dropbox.ErrNotConfigured) {
			return nil, errDropboxKeyMissing
		}
		authenticated = err == nil
	} else {
		authenticated = a.ensureSourceAuthenticated(sourceKind)
	}
	if !authenticated {
		return nil, fmt.Errorf("kaynak doğrulanamadı: %s", sourceKind)
	}
	entries, err := a.ncManager.ListEntries(a.opCtx(), sourceKind, targetPath)
	if err != nil {
		return nil, err
	}
	if (sourceKind == string(ncommander.SourceLocal) || strings.HasPrefix(sourceKind, "local")) && len(entries) > 0 {
		if client := a.activeShareServiceClient(); client != nil {
			ctx, cancel := context.WithTimeout(a.opCtx(), 2*time.Second)
			svcShares, sErr := client.GetShares(ctx)
			cancel()
			if sErr == nil && len(svcShares) > 0 {
				entries = ncommander.AnnotateEntriesFromShares(entries, svcShares)
			}
		}
	}
	return entries, nil
}

// NCStartCopy starts multi-worker concurrent copy between sources
func (a *App) NCStartCopy(srcKind string, items []string, targetKind string, targetDir string, conflictAction string, workerCount int, maxSpeedMBps int) error {
	return a.NCStartCopyWithOptions(srcKind, items, targetKind, targetDir, conflictAction, workerCount, maxSpeedMBps, false)
}

// NCStartCopyWithOptions starts a copy job, optionally forcing local transfer instead of cloud relay.
func (a *App) NCStartCopyWithOptions(srcKind string, items []string, targetKind string, targetDir string, conflictAction string, workerCount int, maxSpeedMBps int, forceLocal bool) error {
	if !a.ensureSourceAuthenticated(srcKind) || !a.ensureSourceAuthenticated(targetKind) {
		return fmt.Errorf("kaynak veya hedef bağlantısı doğrulanamadı")
	}
	// Elle yapılan işlem: karşılaştırılan köklere dokunuyorsa fark listesi eskir.
	a.ncManager.NoteTransferMutation(ncommander.OpCopy, srcKind, items, targetKind, targetDir)

	return a.ncManager.StartTransferWithOptions(
		a.opCtx(),
		ncommander.OpCopy,
		srcKind,
		items,
		targetKind,
		targetDir,
		ncommander.ConflictAction(conflictAction),
		workerCount,
		maxSpeedMBps,
		forceLocal,
	)
}

// NCStartMove starts multi-worker concurrent move between sources
func (a *App) NCStartMove(srcKind string, items []string, targetKind string, targetDir string, conflictAction string, workerCount int, maxSpeedMBps int) error {
	return a.NCStartMoveWithOptions(srcKind, items, targetKind, targetDir, conflictAction, workerCount, maxSpeedMBps, false)
}

// NCStartMoveWithOptions starts a move job, optionally forcing local transfer instead of cloud relay.
func (a *App) NCStartMoveWithOptions(srcKind string, items []string, targetKind string, targetDir string, conflictAction string, workerCount int, maxSpeedMBps int, forceLocal bool) error {
	if !a.ensureSourceAuthenticated(srcKind) || !a.ensureSourceAuthenticated(targetKind) {
		return fmt.Errorf("kaynak veya hedef bağlantısı doğrulanamadı")
	}
	a.ncManager.NoteTransferMutation(ncommander.OpMove, srcKind, items, targetKind, targetDir)

	return a.ncManager.StartTransferWithOptions(
		a.opCtx(),
		ncommander.OpMove,
		srcKind,
		items,
		targetKind,
		targetDir,
		ncommander.ConflictAction(conflictAction),
		workerCount,
		maxSpeedMBps,
		forceLocal,
	)
}

// NCCheckCloudRelay probes whether a (srcKind -> targetKind) transfer can use the configured cloud relay.
func (a *App) NCCheckCloudRelay(srcKind string, targetKind string) ncommander.CloudRelayPrecheckResult {
	if a.ncManager == nil {
		return ncommander.CloudRelayPrecheckResult{}
	}
	if !a.ensureSourceAuthenticated(srcKind) || !a.ensureSourceAuthenticated(targetKind) {
		return ncommander.CloudRelayPrecheckResult{}
	}
	ctx, cancel := context.WithTimeout(a.opCtx(), 3*time.Second)
	defer cancel()
	return a.ncManager.CheckCloudRelay(ctx, srcKind, targetKind)
}

// TestCloudRelayConnection validates connectivity to the supplied (possibly unsaved) cloud relay config.
func (a *App) TestCloudRelayConnection(input config.CloudRelayConfig) (*cloudrelay.HealthStatus, error) {
	cfg := input.Clone()
	if cfg.ClearPassword {
		cfg.Password = ""
		cfg.ClearPassword = false
	} else {
		trimmedPwd := strings.TrimSpace(cfg.Password)
		if trimmedPwd == "" || trimmedPwd == "********" {
			if onDisk, err := config.LoadConfig(); err == nil && onDisk != nil && onDisk.CloudRelay != nil {
				cfg.Password = onDisk.CloudRelay.Password
			}
		}
	}
	config.NormalizeCloudRelayConfig(cfg)

	prov, err := cloudrelay.NewProvider(cfg)
	if err != nil {
		return &cloudrelay.HealthStatus{
			OK:       false,
			Provider: cfg.Provider,
			Error:    err.Error(),
		}, err
	}

	ctx, cancel := context.WithTimeout(a.opCtx(), 5*time.Second)
	defer cancel()
	return prov.HealthCheck(ctx)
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
// (PAUSED_QUOTA jobs whose resume time is still ahead stay paused, WP4).
func (a *App) NCResumeUnfinishedJobs() error {
	if a.ncManager == nil {
		return nil
	}
	// Per-account Drive sources are registered in the background at
	// startup: make sure the ones these jobs use are available.
	if jobs, err := a.ncManager.GetRecoverableJobs(); err == nil {
		seen := map[string]bool{}
		for _, j := range jobs {
			for _, k := range []string{j.SrcKind, j.TgtKind} {
				if strings.HasPrefix(strings.ToLower(k), "gdrive:") && !seen[k] {
					seen[k] = true
					a.ensureSourceAuthenticated(k)
				}
			}
		}
	}
	return a.ncManager.ResumeUnfinishedJobs(a.opCtx())
}

// NCResumeQueueJob resumes one paused (PAUSED_QUOTA) job from where it
// stopped, with its original worker count, speed limit and conflict policy
// (WP4, §8-D2). Called after the user agreed ("resume now" in the queue
// drawer, or the nc:quota_resume_due prompt).
func (a *App) NCResumeQueueJob(jobID string) error {
	if a.ncManager == nil {
		return fmt.Errorf("NCommander yöneticisi başlatılmamış")
	}
	qdb := a.ncManager.GetQueueDB()
	if qdb == nil {
		return fmt.Errorf("kuyruk veritabanı başlatılmamış")
	}
	j, err := qdb.GetJob(jobID)
	if err != nil {
		return err
	}
	if j == nil {
		return fmt.Errorf("iş bulunamadı: %s", jobID)
	}
	if !a.ensureSourceAuthenticated(j.SrcKind) || !a.ensureSourceAuthenticated(j.TgtKind) {
		return fmt.Errorf("kaynak veya hedef bağlantısı doğrulanamadı")
	}
	return a.ncManager.ResumeQueueJob(a.opCtx(), jobID)
}

func (a *App) isGDriveSourceKind(kind string) bool {
	trimmed := strings.TrimSpace(kind)
	k := strings.ToLower(trimmed)
	if k == "gdrive" || strings.HasPrefix(k, "gdrive:") || strings.HasPrefix(k, "gdrive_link:") {
		return true
	}
	if a.ncManager != nil {
		if src, err := a.ncManager.GetSource(trimmed); err == nil && src != nil && src.Kind() == ncommander.SourceGDrive {
			return true
		}
	}
	if prof, err := a.findRemoteProfile(trimmed); err == nil && strings.EqualFold(strings.TrimSpace(prof.Protocol), "gdrive_link") {
		return true
	}
	return false
}

// driveAccountOfKind returns the Google account a "gdrive" / "gdrive:<id>" /
// gdrive_link source kind writes with ("" for the default account when unknown).
func (a *App) driveAccountOfKind(kind string) string {
	k := strings.TrimSpace(kind)
	lower := strings.ToLower(k)
	if strings.HasPrefix(lower, "gdrive:") {
		if id := k[len("gdrive:"):]; id != "" && id != "default" {
			return id
		}
		return a.defaultAccountID()
	}
	profID := k
	if strings.HasPrefix(lower, "gdrive_link:") {
		profID = strings.TrimSpace(k[len("gdrive_link:"):])
	}
	if prof, err := a.findRemoteProfile(profID); err == nil && strings.EqualFold(strings.TrimSpace(prof.Protocol), "gdrive_link") {
		if accID := strings.TrimSpace(prof.DriveAccountID); accID != "" && !strings.EqualFold(accID, "default") {
			return accID
		}
	}
	return a.defaultAccountID()
}

// NCPreflightDriveQuota checks, before a copy/move/upload to Google Drive,
// whether the target's free space and the account's daily soft limit can
// take estimatedBytes (sizeKnown: the estimate is the full size; false when
// folders still have to be scanned). It never blocks: the UI shows a
// continue/cancel warning when Warn is set, and any failure answers "no
// warning" (the in-job guard still stops the job before the Drive is full).
// targetKind/srcKind are NCommander source kinds ("gdrive", "gdrive:<id>",
// "local", ...); the upload tab passes "local" / "gdrive".
//
// targetDir is the target folder (NCommander path, or "id:<folderID>" from
// the upload tab): a folder in a Shared Drive is not checked against the
// user's My Drive quota (review fix); storage_space_guard=false skips the
// storage check too. The daily soft limit is checked in every case.
func (a *App) NCPreflightDriveQuota(srcKind string, targetKind string, targetDir string, opType string, estimatedBytes int64, sizeKnown bool) (*gdrive.QuotaPreflightResult, error) {
	empty := &gdrive.QuotaPreflightResult{Required: estimatedBytes, SizeKnown: sizeKnown}
	if a.ncManager == nil || !a.isGDriveSourceKind(targetKind) {
		return empty, nil
	}
	if strings.EqualFold(opType, "move") && a.isGDriveSourceKind(srcKind) &&
		a.driveAccountOfKind(srcKind) == a.driveAccountOfKind(targetKind) {
		return empty, nil // same-account move: parents change, no storage used
	}
	if estimatedBytes < 0 {
		estimatedBytes = 0
	}
	if !a.ensureSourceAuthenticated(targetKind) {
		empty.Error = "hedef hesap doğrulanamadı"
		return empty, nil
	}
	src, err := a.ncManager.GetSource(targetKind)
	if err != nil {
		empty.Error = err.Error()
		return empty, nil
	}
	g, ok := src.(*ncommander.GDriveFileSource)
	if !ok || g == nil {
		return empty, nil
	}
	ctx, cancel := context.WithTimeout(a.opCtx(), 20*time.Second)
	defer cancel()
	in := gdrive.QuotaPreflightInput{Required: estimatedBytes, SizeKnown: sizeKnown}
	if a.spaceGuardOff.Load() {
		in.SkipStorage = true
	} else if shared, serr := g.TargetInSharedDrive(ctx, targetDir); serr != nil || shared {
		// Shared Drive (or unknown): never judged by the My Drive quota.
		in.SkipStorage, in.SharedDrive = true, shared
		if serr != nil {
			empty.Error = serr.Error()
		}
	} else {
		in.Limit, in.Usage, in.QuotaErr = g.StorageQuota(ctx)
	}
	account := g.AccountID()
	if account == "" {
		account = a.driveAccountOfKind(targetKind)
	}
	in.DailyUsed, in.DailyLimit = a.quotaTracker.Used(account), a.quotaTracker.SoftLimitBytes()
	r := gdrive.EvaluateQuotaPreflight(in)
	if r.Error == "" {
		r.Error = empty.Error
	}
	return &r, nil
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

func (a *App) startDeleteCtx(parent context.Context, timeout time.Duration) (context.Context, func()) {
	if parent == nil {
		parent = context.Background()
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(parent, timeout)
	} else {
		ctx, cancel = context.WithCancel(parent)
	}
	a.deleteMu.Lock()
	if a.deleteCancel != nil {
		a.deleteCancel()
	}
	a.deleteOpSeq++
	mySeq := a.deleteOpSeq
	a.deleteCancel = cancel
	a.deleteMu.Unlock()

	return ctx, func() {
		cancel()
		a.deleteMu.Lock()
		if a.deleteOpSeq == mySeq {
			a.deleteCancel = nil
		}
		a.deleteMu.Unlock()
	}
}

// NCCancelDelete cancels only the active NCommander delete or delete-scan operation.
func (a *App) NCCancelDelete() {
	a.deleteMu.Lock()
	cancel := a.deleteCancel
	a.deleteMu.Unlock()
	if cancel != nil {
		a.LogToUI("WARNING", i18n.T("log_app_051", "NCommander: Kullanıcı isteğiyle silme işlemi durduruluyor..."))
		cancel()
	}
}

// NCDelete deletes items from the specified source (moves to OS Trash on local, Drive Trash on Google Drive).
func (a *App) NCDelete(sourceKind string, items []string) error {
	if a.ncManager == nil {
		return fmt.Errorf("NCommander başlatılamadı")
	}
	if !a.ensureSourceAuthenticated(sourceKind) {
		return fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	ctx, cleanup := a.startDeleteCtx(dropbox.WithLongRetryWait(a.opCtx()), 0)
	defer cleanup()

	if strings.EqualFold(strings.TrimSpace(sourceKind), "local") {
		a.LogToUI("INFO", i18n.Tf("log_app_052", "NCommander: Çöp kutusuna taşınıyor (%s, %d öğe)...", sourceKind, len(items)))
	} else {
		a.LogToUI("INFO", i18n.Tf("log_app_053", "NCommander: Siliniyor (%s, %d öğe)...", sourceKind, len(items)))
	}
	a.noteNCMutations(sourceKind, items)
	err := a.ncManager.DeleteWithOptions(ctx, sourceKind, items, false)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			a.LogToUI("WARNING", i18n.T("log_app_054", "NCommander: Silme işlemi kullanıcı tarafından iptal edildi."))
		} else {
			a.LogToUI("ERROR", i18n.Tf("log_app_055", "NCommander silme hatası: %v", err))
		}
		return err
	}
	a.LogToUI("INFO", i18n.Tf("log_app_056", "NCommander: Silme işlemi tamamlandı (%d öğe)", len(items)))
	return nil
}

// NCDeletePermanent permanently deletes local items without using the OS Trash.
// Strictly restricted to the local sourceKind; Google Drive and shared Drive links are blocked.
func (a *App) NCDeletePermanent(sourceKind string, items []string) error {
	if a.ncManager == nil {
		return fmt.Errorf("NCommander başlatılamadı")
	}
	if !strings.EqualFold(strings.TrimSpace(sourceKind), "local") {
		return fmt.Errorf("kalıcı silme yalnızca yerel disk için kullanılabilir")
	}
	ctx, cleanup := a.startDeleteCtx(a.opCtx(), 0)
	defer cleanup()

	a.LogToUI("INFO", i18n.Tf("log_app_057", "NCommander: Kalıcı olarak siliniyor (%s, %d öğe)...", sourceKind, len(items)))
	a.noteNCMutations(sourceKind, items)
	err := a.ncManager.DeleteWithOptions(ctx, sourceKind, items, true)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			a.LogToUI("WARNING", i18n.T("log_app_058", "NCommander: Kalıcı silme işlemi kullanıcı tarafından iptal edildi."))
		} else {
			a.LogToUI("ERROR", i18n.Tf("log_app_059", "NCommander kalıcı silme hatası: %v", err))
		}
		return err
	}
	a.LogToUI("INFO", i18n.Tf("log_app_060", "NCommander: Kalıcı silme tamamlandı (%d öğe)", len(items)))
	return nil
}

// NCDeleteSummary inspects items to be deleted and returns count and size summary
func (a *App) NCDeleteSummary(sourceKind string, items []string) (*ncommander.DeleteSummary, error) {
	if a.ncManager == nil {
		return nil, fmt.Errorf("NCommander başlatılamadı")
	}
	if !a.ensureSourceAuthenticated(sourceKind) {
		return nil, fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	ctx, cleanup := a.startDeleteCtx(a.opCtx(), 15*time.Second)
	defer cleanup()
	return a.ncManager.DeleteSummary(ctx, sourceKind, items, 0)
}

// NCCreateFolder creates a new folder in the specified source and path
func (a *App) NCCreateFolder(sourceKind string, parentPath string, name string) error {
	if a.ncManager == nil {
		return fmt.Errorf("NCommander başlatılamadı")
	}
	if !a.ensureSourceAuthenticated(sourceKind) {
		return fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	a.LogToUI("INFO", i18n.Tf("log_app_061", "NCommander: Klasör oluşturuluyor: '%s' (%s, %s)...", name, sourceKind, parentPath))
	a.ncManager.NoteMutationChild(sourceKind, parentPath, name)
	err := a.ncManager.CreateFolder(a.opCtx(), sourceKind, parentPath, name)
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_062", "NCommander klasör oluşturma hatası: %v", err))
		return err
	}
	a.LogToUI("INFO", i18n.Tf("log_app_063", "NCommander: Klasör oluşturuldu: '%s'", name))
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
	a.ncManager.NoteMutation(sourceKind, oldPath)
	return a.ncManager.Rename(a.opCtx(), sourceKind, oldPath, trimmed)
}

// NCOpenFile opens file using default operating system application or web URL
func (a *App) NCOpenFile(sourceKind string, itemPath string) error {
	if !a.ensureSourceAuthenticated(sourceKind) {
		return fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	return a.ncManager.OpenFile(a.opCtx(), sourceKind, itemPath)
}

// NCGetContent retrieves text content for F3 View modal
func (a *App) NCGetContent(sourceKind string, itemPath string) (string, error) {
	if !a.ensureSourceAuthenticated(sourceKind) {
		return "", fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	return a.ncManager.GetContent(a.opCtx(), sourceKind, itemPath)
}

// NCGetPreview retrieves rich preview data (image, docx text, text, hex) for F3 View modal
func (a *App) NCGetPreview(sourceKind string, itemPath string) (*ncommander.FilePreview, error) {
	if !a.ensureSourceAuthenticated(sourceKind) {
		return nil, fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	return a.ncManager.GetPreview(a.opCtx(), sourceKind, itemPath)
}

// NCSaveContent saves edited text content for F4 Edit modal
func (a *App) NCSaveContent(sourceKind string, itemPath string, content string) error {
	if !a.ensureSourceAuthenticated(sourceKind) {
		return fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	a.ncManager.NoteMutation(sourceKind, itemPath)
	return a.ncManager.SaveContent(a.opCtx(), sourceKind, itemPath, content)
}

// NCMergeDuplicateFolders merges duplicate folders into the oldest folder in current path or selection
func (a *App) NCMergeDuplicateFolders(sourceKind string, currentPath string, selectedPaths []string) (*ncommander.MergeFoldersResult, error) {
	if a.ncManager == nil {
		return nil, fmt.Errorf("NCommander başlatılamadı")
	}
	if !a.ensureSourceAuthenticated(sourceKind) {
		return nil, fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	a.LogToUI("INFO", i18n.Tf("log_app_064", "NCommander: Klasörleri Birleştir başlatılıyor (%s)...", sourceKind))
	a.noteNCMutations(sourceKind, append([]string{currentPath}, selectedPaths...))
	res, err := a.ncManager.MergeDuplicateFolders(a.opCtx(), sourceKind, currentPath, selectedPaths)
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_065", "NCommander Klasörleri Birleştir hatası: %v", err))
		return nil, err
	}
	a.LogToUI("INFO", i18n.Tf("log_app_066", "NCommander: Klasörleri Birleştir tamamlandı. (Birleştirilen: %d, Taşınan: %d, Silinen Klasör: %d)",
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
	a.LogToUI("INFO", i18n.Tf("log_app_067", "NCommander: Mükerrer Dosyaları Birleştir/Temizle başlatılıyor (%s)...", sourceKind))
	a.noteNCMutations(sourceKind, append([]string{currentPath}, selectedPaths...))
	res, err := a.ncManager.DeduplicateFiles(a.opCtx(), sourceKind, currentPath, selectedPaths)
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_068", "NCommander Mükerrer Dosya Temizleme hatası: %v", err))
		return nil, err
	}
	a.LogToUI("INFO", i18n.Tf("log_app_069", "NCommander: Mükerrer Dosyaları Birleştir tamamlandı. (Taranan: %d, Silinen: %d, Numaralandırılan: %d)",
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
	return a.ncManager.GetItemProperties(a.opCtx(), sourceKind, paths)
}

// NCGetShareLinks returns the Drive web links (webViewLink) of the given items.
func (a *App) NCGetShareLinks(sourceKind string, paths []string) ([]ncommander.ShareLinkResult, error) {
	if a.ncManager == nil {
		return nil, fmt.Errorf("NCommander başlatılamadı")
	}
	if !a.ensureSourceAuthenticated(sourceKind) {
		return nil, fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	return a.ncManager.GetShareLinks(a.opCtx(), sourceKind, paths)
}

// NCGetShareInfo returns the sharing state (people, general access) of one item.
func (a *App) NCGetShareInfo(sourceKind string, path string) (*ncommander.ShareInfo, error) {
	if a.ncManager == nil {
		return nil, fmt.Errorf("NCommander başlatılamadı")
	}
	if !a.ensureSourceAuthenticated(sourceKind) {
		return nil, fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	return a.ncManager.GetShareInfo(a.opCtx(), sourceKind, path)
}

// NCShareAddPeople shares the given items with the e-mail addresses in req.
func (a *App) NCShareAddPeople(sourceKind string, paths []string, req ncommander.ShareAddRequest) ([]ncommander.ShareOpResult, error) {
	if a.ncManager == nil {
		return nil, fmt.Errorf("NCommander başlatılamadı")
	}
	if !a.ensureSourceAuthenticated(sourceKind) {
		return nil, fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	return a.ncManager.ShareAddPeople(a.opCtx(), sourceKind, paths, req)
}

// NCShareUpdateRole changes the role of one permission of an item.
func (a *App) NCShareUpdateRole(sourceKind string, path string, permissionID string, role string) error {
	if a.ncManager == nil {
		return fmt.Errorf("NCommander başlatılamadı")
	}
	if !a.ensureSourceAuthenticated(sourceKind) {
		return fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	return a.ncManager.ShareUpdateRole(a.opCtx(), sourceKind, path, permissionID, role)
}

// NCShareRemove removes one permission of an item.
func (a *App) NCShareRemove(sourceKind string, path string, permissionID string) error {
	if a.ncManager == nil {
		return fmt.Errorf("NCommander başlatılamadı")
	}
	if !a.ensureSourceAuthenticated(sourceKind) {
		return fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	return a.ncManager.ShareRemove(a.opCtx(), sourceKind, path, permissionID)
}

// NCShareSetGeneralAccess switches items between restricted / anyone / domain access.
func (a *App) NCShareSetGeneralAccess(sourceKind string, paths []string, accessType string, role string) ([]ncommander.ShareOpResult, error) {
	if a.ncManager == nil {
		return nil, fmt.Errorf("NCommander başlatılamadı")
	}
	if !a.ensureSourceAuthenticated(sourceKind) {
		return nil, fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	return a.ncManager.ShareSetGeneralAccess(a.opCtx(), sourceKind, paths, accessType, role)
}

// NCCopyToClipboard puts text on the system clipboard through the Wails runtime.
func (a *App) NCCopyToClipboard(text string) error {
	rctx := a.runtimeCtx()
	if rctx == nil {
		return fmt.Errorf("Uygulama henüz hazır değil")
	}
	return runtime.ClipboardSetText(rctx, text)
}

// NCCalculateFolderStats recursively calculates file count, folder count, and total byte size for a folder
func (a *App) NCCalculateFolderStats(sourceKind string, folderPath string) (map[string]interface{}, error) {
	if a.ncManager == nil {
		return nil, fmt.Errorf("NCommander başlatılamadı")
	}
	if !a.ensureSourceAuthenticated(sourceKind) {
		return nil, fmt.Errorf("Google Drive bağlantısı kurulamadı: %s", sourceKind)
	}
	files, folders, bytes, sizeOnDisk, err := a.ncManager.CalculateFolderStats(a.opCtx(), sourceKind, folderPath)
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
	return a.ncManager.CalculateFileHash(a.opCtx(), sourceKind, filePath, hashType)
}

// NCTestRemoteConnection tests connectivity to remote FTP/SFTP/NCShare/GDriveLink source
func (a *App) NCTestRemoteConnection(profile config.RemoteServerProfile) (bool, error) {
	if a.ncManager == nil {
		return false, fmt.Errorf("NCommander başlatılamadı")
	}
	if strings.EqualFold(strings.TrimSpace(profile.Protocol), "gdrive_link") {
		a.LogToUI("INFO", i18n.Tf("log_app_072", "NCommander: Google Drive paylaşım bağlantısı test ediliyor (%s)...", profile.Name))
	} else {
		a.LogToUI("INFO", i18n.Tf("log_app_073", "NCommander: Uzak sunucu bağlantısı test ediliyor (%s: %s@%s:%d)...", strings.ToUpper(profile.Protocol), profile.Username, profile.Host, profile.Port))
	}
	ok, err := a.ncManager.TestConnection(a.opCtx(), profile)
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_074", "NCommander uzak bağlantı hatası: %v", err))
		return false, err
	}
	a.LogToUI("INFO", i18n.T("log_app_075", "NCommander: Uzak bağlantı testi başarılı!"))
	return ok, nil
}

// NCSaveRemoteProfile saves or updates a remote/share connection profile
func (a *App) NCSaveRemoteProfile(profile config.RemoteServerProfile) error {
	a.profilesMu.Lock()
	defer a.profilesMu.Unlock()

	profiles, err := a.loadProfiles()
	if err != nil {
		// Saving an empty/partial list here would wipe every stored profile.
		a.LogToUI("ERROR", i18n.Tf("log_app_076", "NCommander: Uzak sunucu profilleri okunamadı, kayıt yapılmadı (mevcut profiller korunuyor): %v", err))
		return fmt.Errorf("uzak sunucu profilleri okunamadı, kayıt iptal edildi: %w", err)
	}
	if profiles == nil {
		profiles = []config.RemoteServerProfile{}
	}

	if strings.EqualFold(strings.TrimSpace(profile.Protocol), "ncshare") && strings.TrimSpace(profile.Host) == "" && strings.TrimSpace(profile.MagnetURI) != "" {
		if payload, _, perr := ncommander.ParseMagnetURI(profile.MagnetURI); perr == nil && payload != nil && strings.TrimSpace(payload.HostName) != "" {
			profile.Host = strings.TrimSpace(payload.HostName)
		}
	}

	if strings.EqualFold(strings.TrimSpace(profile.Protocol), "gdrive_link") {
		if strings.TrimSpace(profile.DriveItemID) == "" && strings.TrimSpace(profile.ShareURL) != "" {
			itemID, resKey, parseErr := ncommander.ParseGDriveShareURL(profile.ShareURL)
			if parseErr != nil {
				return parseErr
			}
			profile.DriveItemID = itemID
			if profile.DriveResourceKey == "" {
				profile.DriveResourceKey = resKey
			}
		}
		if strings.TrimSpace(profile.DriveOwnerEmail) == "" && strings.TrimSpace(profile.ShareURL) != "" && a.ncManager != nil {
			if prev, ierr := a.NCParseGDriveLink(profile.ShareURL, profile.DriveAccountID); ierr == nil && prev != nil {
				if owner := strings.TrimSpace(prev.OwnerEmail); owner != "" {
					profile.DriveOwnerEmail = owner
				} else if acc := strings.TrimSpace(prev.AccountEmail); acc != "" {
					profile.DriveOwnerEmail = acc
				}
			}
		}
	}

	if profile.ID == "" {
		profile.ID = fmt.Sprintf("remote_%d", fsutil.UniqueNano())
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

	if strings.EqualFold(strings.TrimSpace(profile.Protocol), "gdrive_link") {
		a.LogToUI("INFO", i18n.Tf("log_app_077", "NCommander: Google Drive paylaşım bağlantısı kaydedildi: '%s'", profile.Name))
	} else {
		a.LogToUI("INFO", i18n.Tf("log_app_078", "NCommander: Uzak sunucu profili kaydedildi: '%s' (%s)", profile.Name, profile.Host))
	}
	return a.saveProfiles(profiles)
}

// NCGetRemoteProfiles returns all saved remote connection profiles
func (a *App) NCGetRemoteProfiles() []config.RemoteServerProfile {
	profiles, err := a.loadProfiles()
	if err != nil || profiles == nil {
		return []config.RemoteServerProfile{}
	}
	return profiles
}

// NCDeleteRemoteProfile deletes a saved remote profile
func (a *App) NCDeleteRemoteProfile(profileID string) error {
	a.profilesMu.Lock()
	defer a.profilesMu.Unlock()

	profiles, err := a.loadProfiles()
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

	a.LogToUI("INFO", i18n.Tf("log_app_079", "NCommander: Uzak sunucu profili silindi (%s)", profileID))
	return a.saveProfiles(updated)
}

// NCConnectRemote registers and activates a remote source
func (a *App) NCConnectRemote(profile config.RemoteServerProfile) (string, error) {
	if a.ncManager == nil {
		return "", fmt.Errorf("NCommander başlatılamadı")
	}

	if strings.EqualFold(strings.TrimSpace(profile.Protocol), "gdrive_link") && strings.TrimSpace(profile.DriveItemID) == "" && strings.TrimSpace(profile.ShareURL) != "" {
		itemID, resKey, parseErr := ncommander.ParseGDriveShareURL(profile.ShareURL)
		if parseErr != nil {
			return "", parseErr
		}
		profile.DriveItemID = itemID
		if profile.DriveResourceKey == "" {
			profile.DriveResourceKey = resKey
		}
	}

	if profile.ID == "" {
		profile.ID = fmt.Sprintf("remote_%d", fsutil.UniqueNano())
	}

	a.ncManager.RegisterRemoteProfile(profile)
	root := profile.RootPath
	if root == "" {
		root = "/"
	}
	if strings.EqualFold(strings.TrimSpace(profile.Protocol), "gdrive_link") {
		a.LogToUI("INFO", i18n.Tf("log_app_080", "NCommander: Google Drive paylaşım bağlantısına bağlanıldı: '%s'", profile.Name))
	} else {
		a.LogToUI("INFO", i18n.Tf("log_app_081", "NCommander: Uzak sunucuya bağlanıldı: '%s' (%s:%d)", profile.Name, profile.Host, profile.Port))
	}
	return root, nil
}

// findRemoteProfile returns the saved remote profile with the given ID.
func (a *App) findRemoteProfile(profileID string) (config.RemoteServerProfile, error) {
	profiles, err := a.loadProfiles()
	if err != nil {
		return config.RemoteServerProfile{}, fmt.Errorf("uzak sunucu profilleri okunamadı: %w", err)
	}
	for _, p := range profiles {
		if p.ID == profileID {
			return p, nil
		}
	}
	return config.RemoteServerProfile{}, fmt.Errorf("uzak sunucu profili bulunamadı: %s", profileID)
}

// NCGetKnownHost returns the pinned server identity (SFTP host key or FTPS
// certificate, TOFU) of a saved remote profile. It returns nil when nothing is
// pinned yet or for plain FTP.
func (a *App) NCGetKnownHost(profileID string) (*ncommander.KnownHostInfo, error) {
	profile, err := a.findRemoteProfile(profileID)
	if err != nil {
		return nil, err
	}
	return ncommander.GetKnownHostForProfile(profile)
}

// NCForgetKnownHost removes the pinned server identity of a saved remote
// profile (after the user explicitly accepted a changed key) and resets the
// profile's open connections, so the next connection is verified again and
// the new identity is pinned on first use.
func (a *App) NCForgetKnownHost(profileID string) error {
	profile, err := a.findRemoteProfile(profileID)
	if err != nil {
		return err
	}
	removed, err := ncommander.ForgetKnownHostForProfile(profile)
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_082", "NCommander: Kayıtlı sunucu anahtarı silinemedi (%s): %v", profile.Host, err))
		return err
	}
	a.resetRemoteSourceConnections(profileID)
	if removed {
		a.LogToUI("WARNING", i18n.Tf("log_app_083", "NCommander: '%s' (%s:%d) için kayıtlı sunucu anahtarı kullanıcı onayıyla silindi.", profile.Name, profile.Host, profile.Port))
	}
	return nil
}

// NCTrustKnownHost pins exactly the identity (algorithm + SHA256 fingerprint)
// the user confirmed in the mismatch dialog, replacing the stored one, and
// resets the profile's open connections. A different key met on the retry is
// still refused, unlike forget-and-trust-on-next-use.
func (a *App) NCTrustKnownHost(profileID string, algorithm string, fingerprint string) error {
	profile, err := a.findRemoteProfile(profileID)
	if err != nil {
		return err
	}
	if err := ncommander.TrustKnownHostForProfile(profile, algorithm, fingerprint); err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_084", "NCommander: Sunucu anahtarı güvenilir olarak kaydedilemedi (%s): %v", profile.Host, err))
		return err
	}
	a.resetRemoteSourceConnections(profileID)
	a.LogToUI("WARNING", i18n.Tf("log_app_085", "NCommander: '%s' (%s:%d) için yeni sunucu anahtarı kullanıcı onayıyla kaydedildi: %s %s", profile.Name, profile.Host, profile.Port, algorithm, fingerprint))
	return nil
}

// resetRemoteSourceConnections drops the pooled/cached connections of a
// registered remote source so the next operation re-verifies the server.
func (a *App) resetRemoteSourceConnections(profileID string) {
	if a.ncManager == nil {
		return
	}
	if src, err := a.ncManager.GetSource(profileID); err == nil {
		if r, ok := src.(interface{ ResetConnections() }); ok {
			r.ResetConnections()
		}
	}
}

// ============================================================================
// NCommander NCShare Wails Bindings
// ============================================================================

// NCGetDefaultShareDomain returns the remembered custom share domain name or the OS hostname.
func (a *App) NCGetDefaultShareDomain() string {
	if cfg, err := config.LoadConfig(); err == nil && cfg != nil {
		if domain := strings.TrimSpace(cfg.NCShareDomainName); domain != "" {
			return domain
		}
	}
	if h, err := os.Hostname(); err == nil {
		return strings.TrimSpace(h)
	}
	return ""
}

// NCCreateLocalShare creates and starts hosting a local folder with NCShare.
func (a *App) NCCreateLocalShare(req ncommander.NCShareCreateRequest) (*ncommander.NCShareInfo, error) {
	if client := a.activeShareServiceClient(); client != nil {
		req.Persistent = true
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		info, err := client.CreateShare(ctx, req)
		if err != nil {
			a.LogToUI("ERROR", i18n.Tf("log_app_086", "NCShare (Servis): Paylaşım oluşturulamadı (%s): %v", req.LocalPath, err))
			return nil, err
		}
		if trimmedHost := strings.TrimSpace(req.HostName); trimmedHost != "" {
			if cfg, cerr := config.LoadConfig(); cerr == nil && cfg != nil && cfg.NCShareDomainName != trimmedHost {
				cfg.NCShareDomainName = trimmedHost
				_ = config.SaveConfig(cfg)
			}
		}
		a.LogToUI("INFO", i18n.Tf("log_app_087", "NCShare (Servis): Yeni paylaşım oluşturuldu: '%s' [%s] (%s)", info.Name, info.Permission, info.ShareID))
		a.emit("nc:shares-changed", info)
		return info, nil
	}
	if a.ncManager == nil {
		return nil, fmt.Errorf("NCommander başlatılamadı")
	}
	hostMgr := a.ncManager.HostManager()
	if hostMgr == nil {
		return nil, fmt.Errorf("NCShare host yöneticisi başlatılamadı")
	}

	if req.Persistent {
		netCfg := hostMgr.GetNetworkConfig()
		if netCfg.FixedPort == 0 {
			netCfg.FixedPort = config.DefaultNCShareFixedPort
			hostMgr.SetNetworkConfig(netCfg)
			if cfg, err := config.LoadConfig(); err == nil && cfg != nil {
				defPort := config.DefaultNCShareFixedPort
				cfg.NCShareFixedPort = &defPort
				_ = config.SaveConfig(cfg)
			}
			a.LogToUI("INFO", i18n.Tf("log_app_088", "NCShare: Kalıcı paylaşım için sabit port otomatik %d olarak ayarlandı", config.DefaultNCShareFixedPort))
		}
	}

	info, err := hostMgr.CreateShare(req)
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_089", "NCShare: Paylaşım oluşturulamadı (%s): %v", req.LocalPath, err))
		return nil, err
	}

	if trimmedHost := strings.TrimSpace(req.HostName); trimmedHost != "" {
		if cfg, cerr := config.LoadConfig(); cerr == nil && cfg != nil && cfg.NCShareDomainName != trimmedHost {
			cfg.NCShareDomainName = trimmedHost
			_ = config.SaveConfig(cfg)
		}
	}

	kindLabel := "NCShare"
	if info.ShareKind == ncommander.NCShareKindWebLink {
		kindLabel = "NCShare Web Link"
	}
	a.LogToUI("INFO", i18n.Tf("log_app_090", "%s: Yeni paylaşım oluşturuldu: '%s' [%s] (%s)", kindLabel, info.Name, info.Permission, info.ShareID))
	a.emit("nc:shares-changed", info)
	return info, nil
}

// NCUpdateLocalShare updates settings (permission, PIN, speed limit, tunnel) of an active share.
func (a *App) NCUpdateLocalShare(shareID string, req ncommander.NCShareUpdateRequest) (*ncommander.NCShareInfo, error) {
	if client := a.activeShareServiceClient(); client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		info, err := client.UpdateShare(ctx, shareID, req)
		if err != nil {
			a.LogToUI("ERROR", i18n.Tf("log_app_091", "NCShare (Servis): Paylaşım güncellenemedi (%s): %v", shareID, err))
			return nil, err
		}
		a.LogToUI("INFO", i18n.Tf("log_app_092", "NCShare (Servis): Paylaşım güncellendi: '%s' (%s)", info.Name, shareID))
		a.emit("nc:shares-changed", info)
		return info, nil
	}
	if a.ncManager == nil {
		return nil, fmt.Errorf("NCommander başlatılamadı")
	}
	hostMgr := a.ncManager.HostManager()
	if hostMgr == nil {
		return nil, fmt.Errorf("NCShare host yöneticisi başlatılamadı")
	}

	info, err := hostMgr.UpdateShare(shareID, req)
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_093", "NCShare: Paylaşım güncellenemedi (%s): %v", shareID, err))
		return nil, err
	}

	a.LogToUI("INFO", i18n.Tf("log_app_094", "NCShare: Paylaşım güncellendi: '%s' (%s)", info.Name, shareID))
	a.emit("nc:shares-changed", info)
	return info, nil
}

// NCStopLocalShare stops and removes an active local share by its shareID.
func (a *App) NCStopLocalShare(shareID string) error {
	if client := a.activeShareServiceClient(); client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := client.StopShare(ctx, shareID); err != nil {
			a.LogToUI("ERROR", i18n.Tf("log_app_095", "NCShare (Servis): Paylaşım durdurulamadı (%s): %v", shareID, err))
			return err
		}
		a.LogToUI("INFO", i18n.Tf("log_app_096", "NCShare (Servis): Paylaşım durduruldu (%s)", shareID))
		a.emit("nc:shares-changed", map[string]string{"share_id": shareID, "action": "stopped"})
		return nil
	}
	if a.ncManager == nil {
		return fmt.Errorf("NCommander başlatılamadı")
	}
	hostMgr := a.ncManager.HostManager()
	if hostMgr == nil {
		return fmt.Errorf("NCShare host yöneticisi başlatılamadı")
	}

	if err := hostMgr.StopShare(shareID); err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_097", "NCShare: Paylaşım durdurulamadı (%s): %v", shareID, err))
		return err
	}

	a.LogToUI("INFO", i18n.Tf("log_app_098", "NCShare: Paylaşım durduruldu (%s)", shareID))
	a.emit("nc:shares-changed", map[string]string{"share_id": shareID, "action": "stopped"})
	return nil
}

// NCStopAllLocalShares stops all currently active local shares.
func (a *App) NCStopAllLocalShares() error {
	if client := a.activeShareServiceClient(); client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := client.StopAllShares(ctx); err != nil {
			a.LogToUI("ERROR", i18n.Tf("log_app_099", "NCShare (Servis): Tüm paylaşımlar durdurulamadı: %v", err))
			return err
		}
		a.LogToUI("INFO", i18n.T("log_app_100", "NCShare (Servis): Tüm aktif paylaşımlar durduruldu"))
		a.emit("nc:shares-changed", map[string]string{"action": "stopped_all"})
		return nil
	}
	if a.ncManager == nil {
		return fmt.Errorf("NCommander başlatılamadı")
	}
	hostMgr := a.ncManager.HostManager()
	if hostMgr == nil {
		return fmt.Errorf("NCShare host yöneticisi başlatılamadı")
	}

	if err := hostMgr.StopAllShares(); err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_101", "NCShare: Tüm paylaşımlar durdurulamadı: %v", err))
		return err
	}

	a.LogToUI("INFO", i18n.T("log_app_102", "NCShare: Tüm aktif paylaşımlar durduruldu"))
	a.emit("nc:shares-changed", map[string]string{"action": "stopped_all"})
	return nil
}

// NCGetLocalShares returns a list of all active local shares.
func (a *App) NCGetLocalShares() ([]ncommander.NCShareInfo, error) {
	if client := a.activeShareServiceClient(); client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if shares, err := client.GetShares(ctx); err == nil {
			if shares == nil {
				shares = []ncommander.NCShareInfo{}
			}
			return shares, nil
		}
	}
	if a.ncManager == nil {
		return []ncommander.NCShareInfo{}, nil
	}
	hostMgr := a.ncManager.HostManager()
	if hostMgr == nil {
		return []ncommander.NCShareInfo{}, nil
	}

	shares := hostMgr.GetShares()
	if shares == nil {
		shares = []ncommander.NCShareInfo{}
	}
	return shares, nil
}

// NCGetLocalShareStatus returns detailed live status including connected guests and transfer logs.
func (a *App) NCGetLocalShareStatus(pathOrShareID string) (*ncommander.NCShareDetailedStatus, error) {
	if client := a.activeShareServiceClient(); client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return client.GetShareStatus(ctx, pathOrShareID)
	}
	if a.ncManager == nil {
		return nil, fmt.Errorf("NCommander başlatılamadı")
	}
	hostMgr := a.ncManager.HostManager()
	if hostMgr == nil {
		return nil, fmt.Errorf("NCShare host yöneticisi başlatılamadı")
	}

	status, err := hostMgr.GetShareStatus(pathOrShareID)
	if err != nil {
		return nil, err
	}
	return status, nil
}

// NCKickShareSession immediately disconnects and revokes a guest session.
func (a *App) NCKickShareSession(shareID string, sessionID string) error {
	if client := a.activeShareServiceClient(); client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := client.KickSession(ctx, shareID, sessionID); err != nil {
			a.LogToUI("ERROR", i18n.Tf("log_app_103", "NCShare (Servis): Misafir bağlantısı kesilemedi (%s / %s): %v", shareID, sessionID, err))
			return err
		}
		a.LogToUI("INFO", i18n.Tf("log_app_104", "NCShare (Servis): Misafir bağlantısı kesildi (Oturum: %s, Paylaşım: %s)", sessionID, shareID))
		return nil
	}
	if a.ncManager == nil {
		return fmt.Errorf("NCommander başlatılamadı")
	}
	hostMgr := a.ncManager.HostManager()
	if hostMgr == nil {
		return fmt.Errorf("NCShare host yöneticisi başlatılamadı")
	}

	if err := hostMgr.KickSession(shareID, sessionID); err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_105", "NCShare: Misafir bağlantısı kesilemedi (%s / %s): %v", shareID, sessionID, err))
		return err
	}

	a.LogToUI("INFO", i18n.Tf("log_app_106", "NCShare: Misafir bağlantısı kesildi (Oturum: %s, Paylaşım: %s)", sessionID, shareID))
	return nil
}

// NCGetWebLinkDashboard returns active (live) Web Links and historical archived Web Links.
func (a *App) NCGetWebLinkDashboard() (ncommander.NCWebLinkDashboard, error) {
	if client := a.activeShareServiceClient(); client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if dash, err := client.GetWebLinkDashboard(ctx); err == nil {
			if dash.Live == nil {
				dash.Live = []ncommander.NCShareInfo{}
			}
			if dash.Archive == nil {
				dash.Archive = []ncommander.NCWebLinkArchiveEntry{}
			}
			return dash, nil
		}
	}
	if a.ncManager == nil {
		return ncommander.NCWebLinkDashboard{Live: []ncommander.NCShareInfo{}, Archive: []ncommander.NCWebLinkArchiveEntry{}}, nil
	}
	hostMgr := a.ncManager.HostManager()
	if hostMgr == nil {
		return ncommander.NCWebLinkDashboard{Live: []ncommander.NCShareInfo{}, Archive: []ncommander.NCWebLinkArchiveEntry{}}, nil
	}
	dash := hostMgr.GetWebLinkDashboard()
	if dash.Live == nil {
		dash.Live = []ncommander.NCShareInfo{}
	}
	if dash.Archive == nil {
		dash.Archive = []ncommander.NCWebLinkArchiveEntry{}
	}
	return dash, nil
}

// NCExtendWebLink extends expiration time and/or increases max downloads on a live Web Link.
func (a *App) NCExtendWebLink(shareID string, req ncommander.NCWebLinkExtendRequest) (*ncommander.NCShareInfo, error) {
	if client := a.activeShareServiceClient(); client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		info, err := client.ExtendWebLink(ctx, shareID, req)
		if err != nil {
			a.LogToUI("ERROR", i18n.Tf("log_app_107", "NCShare Web Link (Servis): Süre/hak uzatılamadı (%s): %v", shareID, err))
			return nil, err
		}
		a.LogToUI("INFO", i18n.Tf("log_app_108", "NCShare Web Link (Servis): '%s' güncellendi (%s)", info.Name, shareID))
		a.emit("nc:shares-changed", info)
		return info, nil
	}
	if a.ncManager == nil {
		return nil, fmt.Errorf("NCommander başlatılamadı")
	}
	hostMgr := a.ncManager.HostManager()
	if hostMgr == nil {
		return nil, fmt.Errorf("NCShare host yöneticisi başlatılamadı")
	}
	info, err := hostMgr.ExtendWebLink(shareID, req)
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_109", "NCShare Web Link: Süre/hak uzatılamadı (%s): %v", shareID, err))
		return nil, err
	}
	a.LogToUI("INFO", i18n.Tf("log_app_110", "NCShare Web Link: '%s' güncellendi (%s)", info.Name, shareID))
	a.emit("nc:shares-changed", info)
	return info, nil
}

// NCReactivateWebLink brings an archived Web Link back online with the same URL/token and fresh 24h / 4-download limits.
func (a *App) NCReactivateWebLink(shareID string) (*ncommander.NCShareInfo, error) {
	if client := a.activeShareServiceClient(); client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		info, err := client.ReactivateWebLink(ctx, shareID)
		if err != nil {
			a.LogToUI("ERROR", i18n.Tf("log_app_111", "NCShare Web Link (Servis): Arşivden yeniden canlıya alınamadı (%s): %v", shareID, err))
			return nil, err
		}
		a.LogToUI("INFO", i18n.Tf("log_app_112", "NCShare Web Link (Servis): '%s' yeniden canlıya alındı (%s)", info.Name, shareID))
		a.emit("nc:shares-changed", info)
		return info, nil
	}
	if a.ncManager == nil {
		return nil, fmt.Errorf("NCommander başlatılamadı")
	}
	hostMgr := a.ncManager.HostManager()
	if hostMgr == nil {
		return nil, fmt.Errorf("NCShare host yöneticisi başlatılamadı")
	}
	info, err := hostMgr.ReactivateWebLink(shareID)
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_113", "NCShare Web Link: Arşivden yeniden canlıya alınamadı (%s): %v", shareID, err))
		return nil, err
	}
	a.LogToUI("INFO", i18n.Tf("log_app_114", "NCShare Web Link: '%s' yeniden canlıya alındı (%s)", info.Name, shareID))
	a.emit("nc:shares-changed", info)
	return info, nil
}

// NCDeleteWebLinkArchiveEntry deletes a single entry from the Web Link archive.
func (a *App) NCDeleteWebLinkArchiveEntry(shareID string) error {
	if client := a.activeShareServiceClient(); client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := client.DeleteWebLinkArchiveEntry(ctx, shareID); err != nil {
			return err
		}
		a.emit("nc:shares-changed", map[string]string{"share_id": shareID, "action": "archive_deleted"})
		return nil
	}
	if a.ncManager == nil {
		return fmt.Errorf("NCommander başlatılamadı")
	}
	hostMgr := a.ncManager.HostManager()
	if hostMgr == nil {
		return fmt.Errorf("NCShare host yöneticisi başlatılamadı")
	}
	if err := hostMgr.DeleteWebLinkArchiveEntry(shareID); err != nil {
		return err
	}
	a.emit("nc:shares-changed", map[string]string{"share_id": shareID, "action": "archive_deleted"})
	return nil
}

// NCClearWebLinkArchive clears all entries from the Web Link archive.
func (a *App) NCClearWebLinkArchive() error {
	if client := a.activeShareServiceClient(); client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := client.ClearWebLinkArchive(ctx); err != nil {
			return err
		}
		a.emit("nc:shares-changed", map[string]string{"action": "archive_cleared"})
		return nil
	}
	if a.ncManager == nil {
		return fmt.Errorf("NCommander başlatılamadı")
	}
	hostMgr := a.ncManager.HostManager()
	if hostMgr == nil {
		return fmt.Errorf("NCShare host yöneticisi başlatılamadı")
	}
	if err := hostMgr.ClearWebLinkArchive(); err != nil {
		return err
	}
	a.emit("nc:shares-changed", map[string]string{"action": "archive_cleared"})
	return nil
}

// NCParseMagnetURI parses and validates an incoming ncshare://v1/... magnet URI.
func (a *App) NCParseMagnetURI(magnetURI string) (*ncommander.NCMagnetPreview, error) {
	preview, err := ncommander.PreviewMagnetURI(magnetURI)
	if err != nil {
		return nil, err
	}
	return preview, nil
}

// NCParseGDriveLink parses a Google Drive/Docs share URL and inspects live metadata and permissions.
func (a *App) NCParseGDriveLink(rawURL string, accountID string) (*ncommander.GDriveLinkPreview, error) {
	if a.ncManager == nil {
		return nil, fmt.Errorf("NCommander başlatılamadı")
	}
	authKind := "gdrive"
	if accID := strings.TrimSpace(accountID); accID != "" && !strings.EqualFold(accID, "default") {
		authKind = "gdrive:" + accID
	}
	_ = a.ensureSourceAuthenticated(authKind)
	return a.ncManager.InspectGDriveLink(a.opCtx(), rawURL, accountID)
}

// NCTunnelCapabilities describes available zero-config tunnel backends on this host.
type NCTunnelCapabilities struct {
	CloudflaredInstalled  bool   `json:"cloudflared_installed"`
	CloudflaredManaged    bool   `json:"cloudflared_managed"`
	CloudflaredPath       string `json:"cloudflared_path,omitempty"`
	SSHTunnelAvailable    bool   `json:"ssh_tunnel_available"`
	TailscaleInstalled    bool   `json:"tailscale_installed"`
	TailscaleManaged      bool   `json:"tailscale_managed"`
	TailscalePath         string `json:"tailscale_path,omitempty"`
	TailscaleVersion      string `json:"tailscale_version,omitempty"`
	TailscaleBackendState string `json:"tailscale_backend_state,omitempty"`
	TailscaleLoggedIn     bool   `json:"tailscale_logged_in"`
	TailscaleIP           string `json:"tailscale_ip,omitempty"`
	TailscaleDNSName      string `json:"tailscale_dns_name,omitempty"`
	TailscaleFunnelURL    string `json:"tailscale_funnel_url,omitempty"`
	TailscaleFunnelReady  bool   `json:"tailscale_funnel_ready"`
	TailscaleFunnelReason string `json:"tailscale_funnel_reason,omitempty"`
	// The share service owns the node; a state ("outdated", "unavailable",
	// "busy") means the login state cannot be told or changed now.
	TailscaleViaService   bool   `json:"tailscale_via_service"`
	TailscaleServiceState string `json:"tailscale_service_state,omitempty"`
}

func (a *App) applyNCShareNetworkConfig(cfg *config.AppConfig) {
	if a.ncManager == nil || cfg == nil {
		return
	}
	if hostMgr := a.ncManager.HostManager(); hostMgr != nil {
		hostMgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{
			PublicHost:       cfg.NCSharePublicHost,
			FixedPort:        cfg.NCShareFixedPortValue(),
			IncludePublicIP:  cfg.NCShareIncludePublicIPEnabled(),
			EnableUPnP:       cfg.NCShareEnableUPnPEnabled(),
			CloudflareToken:  cfg.NCShareCloudflareToken,
			TunnelProvider:   cfg.NCShareTunnelProviderValue(),
			TailscaleAuthKey: cfg.NCShareTailscaleAuthKey,
		})
	}
}

func (a *App) applyCloudRelayConfig(cfg *config.AppConfig) {
	if a.ncManager == nil || cfg == nil {
		return
	}
	if a.ensureCloudRelayClientIdentity(cfg) {
		_ = config.SaveConfig(cfg)
	}
	relayCfg := cfg.CloudRelayConfigValue()
	a.applySessionSupervisorToken(&relayCfg)
	if !relayCfg.Enabled {
		a.ncManager.SetCloudRelay(ncommander.NewNCommanderCloudRelayBridge(&relayCfg, nil, nil, a.defaultAccountID))
		a.stopDirectRelaySyncLoop()
		return
	}
	prov, err := cloudrelay.NewProvider(&relayCfg)
	if err != nil {
		a.LogToUI("WARNING", i18n.Tf("log_app_cloudrelay_init_warn", "Bulut rölesi başlatılamadı: %v", err))
		bridge := ncommander.NewNCommanderCloudRelayBridge(&relayCfg, nil, nil, a.defaultAccountID)
		bridge.SetInitError(err)
		a.ncManager.SetCloudRelay(bridge)
		a.stopDirectRelaySyncLoop()
		return
	}
	exporter := func(ctx context.Context, accountID string) (*gdrive.RelayOAuthCredentials, error) {
		return a.accounts().ExportOAuthCredentialsForRelay(ctx, accountID)
	}
	a.ncManager.SetCloudRelay(ncommander.NewNCommanderCloudRelayBridge(&relayCfg, prov, exporter, a.defaultAccountID))
	a.restartDirectRelaySyncLoop(cfg)
}

// NCGetTunnelCapabilities reports whether cloudflared, embedded Tailscale Funnel and SSH reverse tunneling are available.
func (a *App) NCGetTunnelCapabilities() NCTunnelCapabilities {
	binPath := ncommander.ResolveCloudflaredBinary()
	tsSt, viaService, serviceState := a.embeddedTailscaleStatus()
	primaryIP := ""
	for _, ip := range tsSt.TailscaleIPs {
		if strings.TrimSpace(ip) != "" {
			primaryIP = strings.TrimSpace(ip)
			break
		}
	}
	return NCTunnelCapabilities{
		CloudflaredInstalled:  binPath != "",
		CloudflaredManaged:    ncommander.IsManagedCloudflared(),
		CloudflaredPath:       binPath,
		SSHTunnelAvailable:    true,
		TailscaleInstalled:    tsSt.Installed,
		TailscaleManaged:      tsSt.Managed,
		TailscalePath:         tsSt.BinaryPath,
		TailscaleVersion:      tsSt.Version,
		TailscaleBackendState: tsSt.BackendState,
		TailscaleLoggedIn:     tsSt.LoggedIn,
		TailscaleIP:           primaryIP,
		TailscaleDNSName:      tsSt.SelfDNSName,
		TailscaleFunnelURL:    tsSt.FunnelURL,
		TailscaleFunnelReady:  tsSt.FunnelAvailable,
		TailscaleFunnelReason: tsSt.FunnelReason,
		TailscaleViaService:   viaService,
		TailscaleServiceState: serviceState,
	}
}

// NCEnableTailscaleFunnel opens Tailscale's Funnel/HTTPS activation flow in the user's browser.
func (a *App) NCEnableTailscaleFunnel() (string, error) {
	a.LogToUI("INFO", i18n.T("log_app_115", "NCShare: Tailscale Funnel etkinleştirme sayfası açılıyor..."))
	res, err := a.enableEmbeddedTailscaleFunnel()
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_116", "NCShare: Tailscale Funnel etkinleştirilemedi: %v", err))
		return "", err
	}
	a.LogToUI("INFO", i18n.Tf("log_app_117", "NCShare: Tailscale Funnel etkinleştirme sonucu: %s", tailscaleLogResult(res)))
	return res, nil
}

// NCLogoutTailscale logs out embedded Tailscale Funnel, stops tsnet, and clears saved credentials.
func (a *App) NCLogoutTailscale() error {
	if err := a.logoutEmbeddedTailscale(); err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_118", "NCShare: Gömülü Tailscale oturumu kapatılamadı: %v", err))
		return err
	}
	a.LogToUI("INFO", i18n.T("log_app_119", "NCShare: Gömülü Tailscale oturumu kapatıldı ve Funnel devre dışı bırakıldı"))
	return nil
}

// NCUninstallTailscale delegates to NCLogoutTailscale to disable embedded Tailscale Funnel and clear its state.
func (a *App) NCUninstallTailscale() error {
	return a.NCLogoutTailscale()
}

// NCLoginTailscale signs in to embedded Tailscale silently via AuthKey or opens the interactive browser login URL.
func (a *App) NCLoginTailscale(authKey string) (string, error) {
	a.LogToUI("INFO", i18n.T("log_app_120", "NCShare: Tailscale oturum işlemi başlatılıyor..."))
	res, err := a.loginEmbeddedTailscale(authKey)
	if err != nil {
		if msg := shareservice.RedactTailscaleSecrets(err.Error(), authKey); msg != err.Error() {
			err = errors.New(msg)
		}
		a.LogToUI("ERROR", i18n.Tf("log_app_121", "NCShare: Tailscale oturumu açılamadı: %v", err))
		return "", err
	}
	a.LogToUI("INFO", i18n.Tf("log_app_122", "NCShare: Tailscale oturum sonucu: %s", tailscaleLogResult(res)))
	return res, nil
}

// NCInstallCloudflared downloads and installs the official cloudflared binary into appdir/bin.
func (a *App) NCInstallCloudflared() (string, error) {
	a.LogToUI("INFO", i18n.T("log_app_123", "NCShare: cloudflared indiriliyor ve kuruluyor..."))
	path, err := ncommander.InstallCloudflared(a.opCtx())
	if err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_124", "NCShare: cloudflared kurulamadı: %v", err))
		return "", err
	}
	a.LogToUI("INFO", fmt.Sprintf("NCShare: cloudflared kuruldu: %s", path))
	return path, nil
}

// NCUninstallCloudflared removes the managed cloudflared binary from appdir/bin.
func (a *App) NCUninstallCloudflared() error {
	if err := ncommander.RemoveCloudflared(); err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_125", "NCShare: cloudflared kaldırılamadı: %v", err))
		return err
	}
	a.LogToUI("INFO", i18n.T("log_app_126", "NCShare: cloudflared başarıyla kaldırıldı"))
	return nil
}
