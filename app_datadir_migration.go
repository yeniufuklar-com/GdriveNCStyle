package main

import (
	"os"
	"strings"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/datamigrate"
	"gdrive_mirror_wails/pkg/i18n"
)

// Data directory states reported to the UI through SetupStatus.MigrationStatus.
const (
	migrationUIFailed          = "failed"
	migrationUICleanupFailed   = "cleanup_failed"
	migrationUIElevated        = "elevated"
	migrationUIDataDirUnusable = "datadir_unusable"
	migrationUIOtherInstance   = "other_instance"
	migrationUIRoaming         = "datadir_roaming"
	migrationUIShelved         = "shelved"
)

// sessionGuardState is what the session guard (named mutex) says about
// other live instances.
type sessionGuardState int

const (
	guardAlone sessionGuardState = iota
	guardShared
	// guardUnknown: the mutex could not be created or opened. Never read as
	// "alone": the migration still runs only under its own lock protocol,
	// and the state is logged.
	guardUnknown
)

// elevationType is the UAC elevation type of the process token.
type elevationType int

const (
	// elevationDefault: no split token (UAC off, built-in Administrator,
	// non-Windows). The process runs with its user's normal profile, so the
	// migration runs normally.
	elevationDefault elevationType = iota
	// elevationFull: elevated half of a split token ("Run as administrator",
	// over-the-shoulder elevation); possibly another account's profile.
	elevationFull
	// elevationLimited: the normal, filtered token.
	elevationLimited
)

// Seams for tests.
var (
	processElevation     = processElevationType
	sessionGuardIsShared = otherInstanceAlive
)

// dataDirStartup is the outcome of the startup data directory checks
// (Windows installed layout); written once in NewApp, read-only afterwards.
type dataDirStartup struct {
	Migration datamigrate.Result
	// Elevated: the migration was skipped because the process runs with a
	// full (split) administrator token.
	Elevated bool
	// OtherInstance: a migration is needed but another instance of this
	// user is running; this instance must not start normally.
	OtherInstance bool
	// PendingSource: the old data location still waiting to be migrated
	// (set when the migration was skipped).
	PendingSource string
	// NoUserDir: no per-user data directory is usable (hard error).
	NoUserDir bool
	// Roaming: the roaming %APPDATA%\GDriveTools is used (warning).
	Roaming bool
	// GuardUnknown: the session guard could not tell whether another
	// instance is alive.
	GuardUnknown bool
}

// Blocked reports whether this instance must not start at all: another
// instance blocks a needed migration, or no per-user data directory is
// usable. NewApp then returns at once and main shows a message and exits.
func (s dataDirStartup) Blocked() bool { return s.OtherInstance || s.NoUserDir }

// migrationSources are the old data locations of an installed copy: the
// program folder, then the user's VirtualStore copy of it.
func migrationSources(info appdir.Result) []string {
	sources := []string{info.ExeDir}
	if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
		sources = append(sources, appdir.VirtualStoreDir(local, info.ExeDir))
	}
	return sources
}

// migrateInstalledDataDir moves the data of an old Windows install (next to
// the program under Program Files, or in the user's VirtualStore) into the
// per-user data directory. It must run before anything reads config.json,
// accounts.json, tokens, .master_key or opens queue.db, so NewApp calls it
// first. It only acts in the Windows installed layout; everywhere else
// (portable, build/bin, Linux, macOS, tests) it is a no-op.
//
// Order:
//  1. Session guard: every installed-layout instance keeps a named mutex
//     open for its lifetime. If a migration is still needed and another
//     instance is alive, this instance does not migrate and does not start
//     normally (the other one may hold the old data in memory and would
//     overwrite the migrated files); it only marks the migration pending.
//  2. A full (split-token) administrator process does not migrate or delete
//     anything (it may even be another account's profile); it marks the
//     migration pending. UAC-off / built-in Administrator (no split token)
//     migrates normally.
//  3. Otherwise datamigrate.Run.
func migrateInstalledDataDir() dataDirStartup {
	info := appdir.Info()
	switch {
	case info.Source == appdir.SourceWindowsNoUserDir:
		return dataDirStartup{Migration: datamigrate.Result{Status: datamigrate.StatusNotApplicable, Target: info.Dir}, NoUserDir: true}
	case info.Source != appdir.SourceWindowsInstalled || info.ExeDir == "":
		return dataDirStartup{Migration: datamigrate.Result{Status: datamigrate.StatusNotApplicable, Target: info.Dir}}
	}
	opts := datamigrate.Options{Target: info.Dir, Sources: migrationSources(info)}
	skipped := dataDirStartup{Migration: datamigrate.Result{Status: datamigrate.StatusNotApplicable, Target: info.Dir}, Roaming: info.UserDirFallback}
	guard := sessionGuardIsShared(info.Dir) // always called: keeps our handle
	skipped.GuardUnknown = guard == guardUnknown
	if guard == guardShared && datamigrate.NeedsMigration(opts) {
		skipped.OtherInstance = true
		skipped.PendingSource = datamigrate.MarkPending(opts)
		return skipped
	}
	if processElevation() == elevationFull {
		skipped.Elevated = true
		skipped.PendingSource = datamigrate.MarkPending(opts)
		return skipped
	}
	// guardUnknown falls through to Run: the migration lock still
	// serialises instances that start together; it is logged as a warning.
	return dataDirStartup{Migration: datamigrate.Run(opts), Roaming: info.UserDirFallback, GuardUnknown: guard == guardUnknown}
}

// logDataMigration writes the outcome of the startup checks to the log file
// (the UI is not up yet; it reads the outcome via GetSetupStatus).
func (a *App) logDataMigration(s dataDirStartup) {
	if a.fileLogger == nil {
		return
	}
	info := appdir.Info()
	if info.UserDirFallback {
		a.fileLogger.Log("WARNING", i18n.Tf("log_app_datadir_migration_001", "%%LOCALAPPDATA%% kullanılamadı ya da veriler zaten dolaşan profilde; veri klasörü olarak dolaşan profil klasörü kullanılıyor: '%s'.", info.Dir))
	}
	if s.NoUserDir {
		a.fileLogger.Log("ERROR", i18n.Tf("log_app_datadir_migration_002", "Kullanıcıya özel veri klasörü (%%LOCALAPPDATA%%\\GDriveTools veya %%APPDATA%%\\GDriveTools) kullanılamıyor. Program klasörü '%s' yazılabilir değil; ayarlar ve hesaplar kaydedilemez.", info.ExeDir))
		return
	}
	if s.OtherInstance {
		a.fileLogger.Log("WARNING", i18n.T("log_app_datadir_migration_003", "Veri taşıma gerekiyor ama başka bir GDrive Araçları penceresi açık; bu pencere taşıma yapmadan kapanacak. Tüm pencereleri kapatıp uygulamayı yeniden açın."))
		return
	}
	if s.GuardUnknown {
		a.fileLogger.Log("WARNING", i18n.T("log_app_datadir_migration_004", "Başka bir GDrive Araçları örneğinin açık olup olmadığı belirlenemedi (oturum kilidi oluşturulamadı); veri taşıma yalnızca kendi kilidiyle korunuyor."))
	}
	if s.Elevated {
		if s.PendingSource != "" {
			a.fileLogger.Log("WARNING", i18n.Tf("log_app_datadir_migration_005", "Uygulama yönetici olarak (yükseltilmiş) çalışıyor; veri taşıma ve eski veri silme yapılmadı. Eski veriler '%s' içinde duruyor; uygulama normal kullanıcı olarak açıldığında taşınacak.", s.PendingSource))
		}
		return
	}
	r := s.Migration
	switch r.Status {
	case datamigrate.StatusMigrated:
		how := ""
		if r.RolledForward {
			how = " (yarıda kalan önceki taşıma tamamlandı)"
		}
		a.fileLogger.Log("INFO", i18n.Tf("log_app_datadir_migration_006", "Kurulu düzen: veriler eski konumdan kullanıcıya özel veri klasörüne taşındı%s: '%s' → '%s' (%d dosya, boyut ve SHA-256 doğrulandı).", how, r.Source, r.Target, len(r.Files)))
	case datamigrate.StatusFailed:
		a.fileLogger.Log("ERROR", i18n.Tf("log_app_datadir_migration_007", "Veri taşıma başarısız: '%s' → '%s': %v. Eski veriler silinmedi; bir sonraki açılışta yeniden denenecek.", r.Source, r.Target, r.Err))
	}
	if r.RolledBack {
		a.fileLogger.Log("WARNING", i18n.T("log_app_datadir_migration_008", "Yarıda kalan önceki veri taşıma geri alındı; taşıma baştan yapıldı."))
	}
	for _, p := range r.Shelved {
		a.fileLogger.Log("WARNING", i18n.Tf("log_app_datadir_migration_009", "Veri klasöründe önceden bulunan öğe (önceki başarısız denemeden kalan oturum verisi) kenara alındı: '%s'. 14 gün sonra silinir; gerekirse elle geri alabilirsiniz.", p))
	}
	for _, e := range r.CleanupErrors {
		a.fileLogger.Log("WARNING", i18n.Tf("log_app_datadir_migration_010", "Taşıma sonrası temizlik: %s", e))
	}
	if len(r.CleanupErrors) > 0 && r.Source != "" {
		a.fileLogger.Log("WARNING", i18n.Tf("log_app_datadir_migration_011", "Eski veri kopyaları '%s' içinde kaldı; doğrulanınca bir sonraki açılışta ya da program kaldırılırken silinir.", r.Source))
	}
}

// migrationUIStatus maps the startup outcome to the fields shown by the UI
// (status, old location, error text), most important first.
func migrationUIStatus(s dataDirStartup) (status, source, errText string) {
	r := s.Migration
	switch {
	case s.OtherInstance:
		return migrationUIOtherInstance, s.PendingSource, ""
	case s.NoUserDir:
		return migrationUIDataDirUnusable, appdir.Info().ExeDir, ""
	case s.Elevated && s.PendingSource != "":
		return migrationUIElevated, s.PendingSource, ""
	case r.Status == datamigrate.StatusFailed:
		msg := ""
		if r.Err != nil {
			msg = r.Err.Error()
		}
		return migrationUIFailed, r.Source, msg
	case r.NotifyCleanup && len(r.CleanupErrors) > 0:
		return migrationUICleanupFailed, r.Source, strings.Join(r.CleanupErrors, "; ")
	case r.Status == datamigrate.StatusMigrated && len(r.Shelved) > 0:
		return migrationUIShelved, r.Source, strings.Join(r.Shelved, "; ")
	case s.Roaming:
		return migrationUIRoaming, "", ""
	}
	return "", "", ""
}
