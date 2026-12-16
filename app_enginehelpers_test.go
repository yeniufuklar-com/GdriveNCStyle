package main

import (
	"os"

	"gdrive_mirror_wails/pkg/gdrive"
)

// startTestDownload starts a one-file download through the app's real sync
// engine (the production wiring: auth check, engine lock, shared limiter).
// It replaces the legacy SyncCompareDownload entry point as a test driver.
func startTestDownload(a *App, localRoot, fileID string, size int64) string {
	if !a.EnsureDriveAuthenticated() {
		return "Drive servisine bağlanılamadı."
	}
	se := a.getSyncEngine()
	if se == nil {
		return "Drive servisine bağlanılamadı."
	}
	a.engineMu.Lock()
	defer a.engineMu.Unlock()
	if se.IsRunning() {
		return "İndirme işlemi zaten çalışıyor."
	}
	se.StartDownloadExplicitTasks(a.opCtx(), []gdrive.DownloadTask{{
		FileID: fileID, FileName: fileID, LocalPath: localRoot + string(os.PathSeparator) + fileID, DriveSize: size,
	}}, localRoot, 1, 0)
	return "OK"
}

// startTestUpload starts a one-file upload through the app's real upload engine.
func startTestUpload(a *App, localPath string) string {
	if !a.EnsureDriveAuthenticated() {
		return "Drive servisine bağlanılamadı."
	}
	ue := a.getUploadEngine()
	if ue == nil {
		return "Drive servisine bağlanılamadı."
	}
	fi, err := os.Stat(localPath)
	if err != nil {
		return err.Error()
	}
	a.engineMu.Lock()
	defer a.engineMu.Unlock()
	if ue.IsRunning() {
		return "Yükleme işlemi zaten çalışıyor."
	}
	ue.StartUploadExplicitTasks(a.opCtx(), []gdrive.UploadTask{{
		LocalPath: localPath, FileName: fi.Name(), LocalSize: fi.Size(), LocalMtime: fi.ModTime(),
	}}, "root", "always_overwrite", 1, 0)
	return "OK"
}
