package main

import (
	"encoding/json"
	"strings"

	"gdrive_mirror_wails/pkg/appdir"
)

// showBlockingMessage shows a modal native message (Windows: MessageBoxW;
// elsewhere: stderr). releaseGuard closes the session mutex handle. Seams
// for tests.
var (
	showBlockingMessage = nativeMessage
	releaseGuard        = releaseSessionGuard
)

// blockedExitCode is the process exit code of a blocked instance.
const blockedExitCode = 3

// blockedStartupMessage returns the title and Turkish text shown by a
// blocked instance. The dictionary comes from the embedded lang_tr.json
// (the user's language setting cannot be read: config.json is not loaded in
// a blocked instance); built-in Turkish text is the fallback.
func blockedStartupMessage(s dataDirStartup) (title, text string) {
	dict := map[string]string{}
	if b, err := langFS.ReadFile("lang/lang_tr.json"); err == nil {
		_ = json.Unmarshal(b, &dict)
	}
	pick := func(key, def string) string {
		if v := strings.TrimSpace(dict[key]); v != "" {
			return v
		}
		return def
	}
	title = pick("datadir_migration_title", "Veri taşıma")
	switch {
	case s.OtherInstance:
		text = pick("datadir_other_instance", "Başka bir GDrive Araçları penceresi açık ve verilerinizin yeni klasöre taşınması gerekiyor. Bu pencere kapanacak. Tüm GDrive Araçları pencerelerini kapatın (sistem tepsisindeki GDrive Araçları simgesine sağ tıklayıp Çık'ı seçin; gerekirse Görev Yöneticisi'nden GDriveTools.exe'yi sonlandırın) ve uygulamayı yeniden açın.")
		text = strings.ReplaceAll(text, "{source}", s.PendingSource)
	case s.NoUserDir:
		text = pick("datadir_unusable", "Kullanıcı veri klasörü oluşturulamadı; ayarlar ve hesaplar kaydedilemez. Program klasörü ({source}) yazılabilir değil. %LOCALAPPDATA% klasörünün erişilebilir olduğunu denetleyin.")
		text = strings.ReplaceAll(text, "{source}", appdir.Info().ExeDir)
	}
	return title, text
}

// exitIfBlocked shows the message of a blocked instance and reports that
// main must exit (with blockedExitCode) without starting the UI. If the message cannot be shown
// the instance still exits (no deadlock, no half-started app).
func exitIfBlocked(a *App) bool {
	if a == nil || !a.dataMigration.Blocked() {
		return false
	}
	title, text := blockedStartupMessage(a.dataMigration)
	// Close our session mutex first: while the message box waits for the
	// user, this blocked instance must not count as a live instance.
	releaseGuard()
	showBlockingMessage(title, text)
	return true
}
