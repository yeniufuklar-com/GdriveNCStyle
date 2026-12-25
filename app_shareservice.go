package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/i18n"
	"gdrive_mirror_wails/pkg/ncommander"
	"gdrive_mirror_wails/pkg/shareservice"
)

func (a *App) tryAttachShareService() bool {
	client, err := shareservice.NewIPCClientFromDataDir(appdir.Dir())
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := client.Health(ctx); err != nil {
		return false
	}
	a.attachShareServiceClient(client)
	return true
}

func (a *App) attachShareServiceClient(client *shareservice.IPCClient) {
	if client == nil {
		return
	}
	sseCtx, sseCancel := context.WithCancel(context.Background())

	a.shareSvcMu.Lock()
	oldCancel := a.shareSvcSSECancel
	a.shareSvcClient = client
	a.shareSvcSSECancel = sseCancel
	// Flipped under the lock, so it always matches the final client state.
	ncommander.SetEmbeddedTailscaleBlocked(true)
	a.shareSvcMu.Unlock()
	go a.giveWayTailscaleNode()

	if oldCancel != nil {
		oldCancel()
	}

	go client.SubscribeEvents(sseCtx, func(ev shareservice.SSEEvent) {
		switch ev.Type {
		case "nc:share-activity":
			var act ncommander.NCShareActivityEvent
			if json.Unmarshal(ev.Data, &act) == nil {
				a.emit("nc:share-activity", act)
			}
		case "nc:shares-changed":
			var payload interface{}
			if json.Unmarshal(ev.Data, &payload) == nil {
				a.emit("nc:shares-changed", payload)
			} else {
				a.emit("nc:shares-changed", map[string]string{"action": "updated"})
			}
		case "service:status-changed":
			var payload interface{}
			_ = json.Unmarshal(ev.Data, &payload)
			a.emit("service:status-changed", payload)
		case "cloudrelay:event":
			var payload interface{}
			_ = json.Unmarshal(ev.Data, &payload)
			a.emit("cloudrelay:event", payload)
		case "cloudrelay:jobs-changed":
			var payload interface{}
			_ = json.Unmarshal(ev.Data, &payload)
			a.emit("cloudrelay:jobs-changed", payload)
		case "cloudrelay:supervisor-invalidated":
			var payload interface{}
			_ = json.Unmarshal(ev.Data, &payload)
			a.emit("cloudrelay:supervisor-invalidated", payload)
		}
	})
}

func (a *App) detachShareService() {
	a.shareSvcMu.Lock()
	cancel := a.shareSvcSSECancel
	a.shareSvcSSECancel = nil
	a.shareSvcClient = nil
	ncommander.SetEmbeddedTailscaleBlocked(false)
	a.shareSvcMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (a *App) activeShareServiceClient() *shareservice.IPCClient {
	a.shareSvcMu.RLock()
	client := a.shareSvcClient
	a.shareSvcMu.RUnlock()
	if client != nil {
		return client
	}
	if a.tryAttachShareService() {
		a.shareSvcMu.RLock()
		client = a.shareSvcClient
		a.shareSvcMu.RUnlock()
		return client
	}
	return nil
}

// GetShareServiceStatus returns merged OS service registration and live daemon telemetry.
func (a *App) GetShareServiceStatus() (*shareservice.StatusInfo, error) {
	dataDir := appdir.Dir()
	osSt := shareservice.QueryOSStatus(dataDir)
	binPath, binErr := shareservice.FindServiceBinary()

	out := &shareservice.StatusInfo{
		Installed:        osSt.Installed,
		Running:          osSt.Running,
		AutoStartEnabled: osSt.AutoStartEnabled,
		OSServiceType:    osSt.ServiceScope,
		BinaryAvailable:  binErr == nil,
		BinaryPath:       binPath,
		DataDir:          dataDir,
		PID:              osSt.PID,
	}

	if client := a.activeShareServiceClient(); client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if live, err := client.Status(ctx); err == nil && live != nil {
			live.Installed = osSt.Installed || live.Installed
			live.AutoStartEnabled = osSt.AutoStartEnabled
			live.OSServiceType = osSt.ServiceScope
			live.BinaryAvailable = binErr == nil
			live.BinaryPath = binPath
			return live, nil
		}
		a.detachShareService()
	}

	st := shareservice.LoadServiceState(filepath.Join(dataDir, shareservice.ServiceStateFileName))
	out.LastReportAt = st.LastReportAt
	out.LastReportStatus = st.LastReportStatus
	out.LastReportError = st.LastReportError
	out.TotalReportsSent = st.TotalReportsSent
	out.TotalAlertsSent = st.TotalAlertsSent
	return out, nil
}

// InstallShareService installs the OS background sharing service.
func (a *App) InstallShareService() (*shareservice.StatusInfo, error) {
	cfg, _ := config.LoadConfig()
	svcCfg := cfg.ShareServiceConfigValue()
	if err := shareservice.InstallService(appdir.Dir(), svcCfg); err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_shareservice_001", "Paylaşım servisi kurulamadı: %v", err))
		return nil, err
	}
	a.LogToUI("INFO", i18n.T("log_app_shareservice_002", "Paylaşım servisi işletim sistemine kuruldu."))
	st, err := a.GetShareServiceStatus()
	a.emit("service:status-changed", st)
	return st, err
}

// UninstallShareService stops and removes the OS background service. Share configs are always preserved;
// service_logs/ is deleted only if purgeLogs is true.
func (a *App) UninstallShareService(purgeLogs bool) (*shareservice.StatusInfo, error) {
	a.detachShareService()
	dataDir := appdir.Dir()
	if err := shareservice.UninstallService(dataDir); err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_shareservice_003", "Paylaşım servisi kaldırılamadı: %v", err))
		return nil, err
	}
	if purgeLogs {
		_ = os.RemoveAll(filepath.Join(dataDir, shareservice.ServiceLogsDirName))
	}
	a.LogToUI("INFO", i18n.T("log_app_shareservice_004", "Paylaşım servisi kaldırıldı (paylaşım yapılandırmaları korundu)."))
	st, err := a.GetShareServiceStatus()
	a.emit("service:status-changed", st)
	a.emit("nc:shares-changed", map[string]string{"action": "service_uninstalled"})
	return st, err
}

// StartShareService seamlessly hands off active in-process shares to the OS background service and starts it.
func (a *App) StartShareService() (*shareservice.StatusInfo, error) {
	dataDir := appdir.Dir()
	if a.ncManager != nil {
		if hostMgr := a.ncManager.HostManager(); hostMgr != nil {
			if n, err := hostMgr.PersistAllSharesForHandoff(); err == nil && n > 0 {
				a.LogToUI("INFO", i18n.Tf("log_app_shareservice_005", "NCShare: %d aktif paylaşım arka plan servisine devrediliyor...", n))
			}
			// Release ports and tunnels cleanly before OS service binds them
			a.ncManager.ResetHostManager()
			_ = ncommander.CloseEmbeddedTailscale()
		}
	}

	// Ensure IPC token exists under the current user's permissions before LocalSystem service starts.
	_, _ = shareservice.LoadOrCreateIPCToken(dataDir)

	if err := shareservice.StartService(dataDir); err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_shareservice_006", "Paylaşım servisi başlatılamadı: %v", err))
		return nil, err
	}

	// Wait up to 10s for daemon IPC readiness
	deadline := time.Now().Add(10 * time.Second)
	attached := false
	for time.Now().Before(deadline) {
		if a.tryAttachShareService() {
			attached = true
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !attached {
		a.LogToUI("WARNING", i18n.T("log_app_shareservice_007", "Paylaşım servisi başlatıldı ancak IPC bağlantısı zaman aşımına uğradı."))
	} else {
		a.LogToUI("INFO", i18n.T("log_app_shareservice_008", "Paylaşım servisi başlatıldı ve yerel IPC üzerinden bağlanıldı."))
	}

	st, err := a.GetShareServiceStatus()
	a.emit("service:status-changed", st)
	a.emit("nc:shares-changed", map[string]string{"action": "service_started"})
	return st, err
}

// StopShareService stops the running OS background service.
func (a *App) StopShareService() (*shareservice.StatusInfo, error) {
	a.detachShareService()
	if err := shareservice.StopService(appdir.Dir()); err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_shareservice_009", "Paylaşım servisi durdurulamadı: %v", err))
		return nil, err
	}
	a.LogToUI("INFO", i18n.T("log_app_shareservice_010", "Paylaşım servisi durduruldu."))
	st, err := a.GetShareServiceStatus()
	a.emit("service:status-changed", st)
	a.emit("nc:shares-changed", map[string]string{"action": "service_stopped"})
	return st, err
}

// RestartShareService restarts the OS background service and re-attaches IPC.
func (a *App) RestartShareService() (*shareservice.StatusInfo, error) {
	a.detachShareService()
	if err := shareservice.RestartService(appdir.Dir()); err != nil {
		a.LogToUI("ERROR", i18n.Tf("log_app_shareservice_011", "Paylaşım servisi yeniden başlatılamadı: %v", err))
		return nil, err
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if a.tryAttachShareService() {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	a.LogToUI("INFO", i18n.T("log_app_shareservice_012", "Paylaşım servisi yeniden başlatıldı."))
	st, err := a.GetShareServiceStatus()
	a.emit("service:status-changed", st)
	a.emit("nc:shares-changed", map[string]string{"action": "service_restarted"})
	return st, err
}

// GetShareServiceLogs retrieves filtered service & audit logs via IPC or directly from service_logs/.
func (a *App) GetShareServiceLogs(filter shareservice.LogQueryFilter) (*shareservice.LogQueryResult, error) {
	if client := a.activeShareServiceClient(); client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if res, err := client.QueryLogs(ctx, filter); err == nil {
			return res, nil
		}
	}
	return shareservice.QueryLogsFromDir(filepath.Join(appdir.Dir(), shareservice.ServiceLogsDirName), filter)
}

// OpenShareServiceLogsFolder creates service_logs/ if absent and opens it in the OS file explorer.
func (a *App) OpenShareServiceLogsFolder() error {
	target := filepath.Join(appdir.Dir(), shareservice.ServiceLogsDirName)
	if err := os.MkdirAll(target, 0o700); err != nil {
		return err
	}
	var cmd *exec.Cmd
	switch goruntime.GOOS {
	case "windows":
		cmd = exec.Command("explorer", target)
	case "darwin":
		cmd = exec.Command("open", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	return cmd.Start()
}

// TestShareServiceMail sends a test email using the provided or stored SMTP settings.
func (a *App) TestShareServiceMail(mailCfg config.ShareServiceConfig) error {
	if strings.TrimSpace(mailCfg.SMTPPassword) == "" || mailCfg.SMTPPassword == "********" {
		if onDisk, err := config.LoadConfig(); err == nil && onDisk != nil && onDisk.ShareService != nil {
			mailCfg.SMTPPassword = onDisk.ShareService.SMTPPassword
		}
	}
	if client := a.activeShareServiceClient(); client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		if err := client.TestMail(ctx, mailCfg); err == nil {
			return nil
		} else {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	return shareservice.SendTestMail(ctx, mailCfg, nil)
}

// SendShareServiceReportNow triggers an immediate digest report email.
func (a *App) SendShareServiceReportNow() error {
	if client := a.activeShareServiceClient(); client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return client.SendReportNow(ctx)
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		return err
	}
	svcCfg := cfg.ShareServiceConfigValue()
	logDir := filepath.Join(appdir.Dir(), shareservice.ServiceLogsDirName)
	statePath := filepath.Join(appdir.Dir(), shareservice.ServiceStateFileName)
	sl := shareservice.NewServiceLogger(logDir, svcCfg.LogLevel, svcCfg.LogRetentionDays, svcCfg.LogMaxSizeMB)
	var hostMgr *ncommander.NCShareHostManager
	if a.ncManager != nil {
		hostMgr = a.ncManager.HostManager()
	}
	sched := shareservice.NewReportScheduler(svcCfg, nil, sl, hostMgr, statePath, time.Now().Add(-24*time.Hour))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return sched.SendNow(ctx)
}
