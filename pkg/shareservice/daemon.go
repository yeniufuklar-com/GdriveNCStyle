package shareservice

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/i18n"
	"gdrive_mirror_wails/pkg/ncommander"
)

// How long loading waits for another process (the app) to give up the embedded
// Tailscale node. Variables so tests need no real lock.
var (
	tailscaleNodeWait = 15 * time.Second
	waitTailscaleFree = ncommander.WaitEmbeddedTailscaleFree
)

// Daemon runs the 24/7 headless NCShare service, security guard, watchdog, logger, mailer, and IPC server.
type Daemon struct {
	mu           sync.RWMutex
	version      string
	dataDir      string
	startedAt    time.Time
	cfg          *config.AppConfig
	svcCfg       config.ShareServiceConfig
	logger       *ServiceLogger
	guard        *ncommander.NCShareAccessGuard
	hostMgr      *ncommander.NCShareHostManager
	mailer       *SMTPMailer
	alerts       *AlertDispatcher
	scheduler    *ReportScheduler
	watchdog     *TunnelWatchdog
	ipc          *IPCServer
	relaySync    *RelaySyncWorker
	cancel       context.CancelFunc
	sharesLoaded chan struct{}
	wg           sync.WaitGroup
	stoppedOnce  sync.Once
}

// NewDaemon constructs a Daemon rooted at dataDir (or appdir.Dir() when empty).
func NewDaemon(version string, dataDir string) (*Daemon, error) {
	if strings.TrimSpace(dataDir) != "" {
		appdir.Override(dataDir)
	}
	resolvedDir := appdir.Dir()

	cfg, err := config.LoadConfig()
	if err != nil {
		return nil, fmt.Errorf("yapılandırma yüklenemedi: %w", err)
	}
	svcCfg := cfg.ShareServiceConfigValue()

	token, err := LoadOrCreateIPCToken(resolvedDir)
	if err != nil {
		return nil, fmt.Errorf("IPC belirteci hazırlanamadı: %w", err)
	}

	logger := NewServiceLogger(
		filepath.Join(resolvedDir, ServiceLogsDirName),
		svcCfg.LogLevel,
		svcCfg.LogRetentionDays,
		svcCfg.LogMaxSizeMB,
	)
	if plainPwd, derr := svcCfg.DecryptSMTPPassword(); derr == nil && plainPwd != "" {
		logger.SetSecrets(token, plainPwd, cfg.NCShareCloudflareToken, cfg.NCShareTailscaleAuthKey)
	} else {
		logger.SetSecrets(token, cfg.NCShareCloudflareToken, cfg.NCShareTailscaleAuthKey)
	}

	mailer := NewSMTPMailer()
	statePath := filepath.Join(resolvedDir, ServiceStateFileName)
	alerts := NewAlertDispatcher(svcCfg, mailer, logger, statePath)

	d := &Daemon{
		version:      version,
		dataDir:      resolvedDir,
		startedAt:    time.Now(),
		cfg:          cfg,
		svcCfg:       svcCfg,
		logger:       logger,
		mailer:       mailer,
		alerts:       alerts,
		sharesLoaded: make(chan struct{}),
	}

	guard := ncommander.NewNCShareAccessGuard(ncommander.NCShareGuardConfig{
		RateLimitPerMin:     svcCfg.RateLimitPerMin,
		BruteForceThreshold: svcCfg.BruteForceThreshold,
		BruteForceBanMin:    svcCfg.BruteForceBanMin,
		IPAllowlist:         svcCfg.IPAllowlist,
		IPBlocklist:         svcCfg.IPBlocklist,
	}, d.handleSecurityEvent)

	hostMgr := ncommander.NewNCShareHostManager()
	hostMgr.SetForcePersistent(true)
	hostMgr.SetAccessGuard(guard)
	hostMgr.SetOnSecurityEvent(d.handleSecurityEvent)
	hostMgr.SetOnShareLifecycle(d.handleShareLifecycle)
	hostMgr.SetOnActivity(d.handleShareActivity)

	fixedPort := cfg.NCShareFixedPortValue()
	if fixedPort == 0 {
		fixedPort = config.DefaultNCShareFixedPort
	}
	hostMgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{
		PublicHost:       cfg.NCSharePublicHost,
		FixedPort:        fixedPort,
		IncludePublicIP:  cfg.NCShareIncludePublicIPEnabled(),
		EnableUPnP:       cfg.NCShareEnableUPnPEnabled(),
		CloudflareToken:  cfg.NCShareCloudflareToken,
		TunnelProvider:   cfg.NCShareTunnelProviderValue(),
		TailscaleAuthKey: cfg.NCShareTailscaleAuthKey,
	})
	ncommander.SetTailscaleLogFunc(func(lvl, msg string) {
		logger.Log(lvl, "tunnel", msg)
	})

	d.guard = guard
	d.hostMgr = hostMgr
	d.scheduler = NewReportScheduler(svcCfg, mailer, logger, hostMgr, statePath, d.startedAt)
	d.watchdog = NewTunnelWatchdog(hostMgr, logger, alerts, svcCfg.TunnelWatchdogSec)
	d.ipc = NewIPCServer(d, resolvedDir, token)
	d.relaySync = NewRelaySyncWorker(resolvedDir, nil, cfg.CloudRelayConfigValue(), logger, alerts, d.ipc)

	return d, nil
}

// WaitSharesLoaded blocks until initial persistent share loading finishes or ctx is canceled.
func (d *Daemon) WaitSharesLoaded(ctx context.Context) error {
	if d == nil || d.sharesLoaded == nil {
		return nil
	}
	if ctx == nil {
		<-d.sharesLoaded
		return nil
	}
	select {
	case <-d.sharesLoaded:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Start launches IPC, watchdog, scheduler, sweeper, and loads persistent shares asynchronously.
func (d *Daemon) Start(parent context.Context) error {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	d.mu.Lock()
	d.cancel = cancel
	d.mu.Unlock()

	if err := d.ipc.Start(d.svcCfg.IPCPort); err != nil {
		cancel()
		return err
	}

	d.watchdog.Start(ctx)
	d.scheduler.Start(ctx)
	if d.relaySync != nil {
		d.relaySync.Start(ctx)
	}

	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				d.hostMgr.SweepExpiredWebLinks()
			}
		}
	}()

	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer close(d.sharesLoaded)

		if !d.waitForTailscaleNode(ctx) {
			return
		}
		loaded, loadErr := d.hostMgr.LoadPersistentShares()
		if loadErr != nil {
			d.logger.Log("ERROR", "service", fmt.Sprintf("Kalıcı paylaşımlar yüklenirken hata: %v", loadErr))
		} else {
			d.logger.Audit(AuditEntry{
				Level:    "INFO",
				Category: "service",
				Event:    "service_started",
				Status:   "ok",
				Detail:   fmt.Sprintf("loaded_shares=%d pid=%d version=%s", len(loaded), os.Getpid(), d.version),
			})
		}

		if ctx.Err() == nil && d.ipc != nil {
			d.ipc.BroadcastEvent("nc:shares-changed", map[string]interface{}{
				"action": "persistent_loaded",
				"count":  len(loaded),
			})
		}
		if ctx.Err() == nil {
			d.alerts.Notify(
				"service",
				"started",
				brandedMailSubject("Paylaşım Servisi Başlatıldı", ""),
				fmt.Sprintf("Servis PID %d ile başlatıldı.\nYüklenen kalıcı paylaşım sayısı: %d", os.Getpid(), len(loaded)),
			)
		}
	}()

	return nil
}

// waitForTailscaleNode gives the app time to close its node, so persistent
// shares start with Tailscale. It returns false only when ctx ended meanwhile.
func (d *Daemon) waitForTailscaleNode(ctx context.Context) bool {
	d.mu.RLock()
	authKey := strings.TrimSpace(d.cfg.NCShareTailscaleAuthKey)
	d.mu.RUnlock()
	if authKey == "" && !ncommander.HasSavedTailscaleLogin() {
		return true
	}
	wctx, cancel := context.WithTimeout(ctx, tailscaleNodeWait)
	defer cancel()
	err := waitTailscaleFree(wctx)
	if ctx.Err() != nil {
		return false
	}
	if err != nil {
		d.logger.Log("WARN", "service", i18n.Tf("log_shareservice_tailscale_001", "Gömülü Tailscale kullanılamıyor, paylaşımlar yine de yükleniyor: %v", err))
	}
	return true
}

// Shutdown gracefully drains HTTP transfers, stops background workers, and closes IPC.
func (d *Daemon) Shutdown(ctx context.Context) error {
	var outErr error
	d.stoppedOnce.Do(func() {
		d.mu.RLock()
		drainSec := d.svcCfg.GracefulDrainSec
		cancel := d.cancel
		d.mu.RUnlock()
		if drainSec <= 0 {
			drainSec = 15
		}

		d.logger.Audit(AuditEntry{
			Level:    "INFO",
			Category: "service",
			Event:    "service_stopping",
			Status:   "draining",
			Detail:   fmt.Sprintf("drain_timeout=%ds", drainSec),
		})

		if cancel != nil {
			cancel()
		}
		d.watchdog.Stop()
		d.scheduler.Stop()
		if d.relaySync != nil {
			d.relaySync.Close()
		}

		if ctx == nil {
			var c context.CancelFunc
			ctx, c = context.WithTimeout(context.Background(), time.Duration(drainSec+5)*time.Second)
			defer c()
		}
		if err := d.ipc.Stop(ctx); err != nil {
			outErr = err
		}
		if err := d.hostMgr.CloseWithTimeout(time.Duration(drainSec) * time.Second); err != nil && outErr == nil {
			outErr = err
		}
		_ = ncommander.CloseEmbeddedTailscale()
		d.wg.Wait()

		d.logger.Audit(AuditEntry{
			Level:    "INFO",
			Category: "service",
			Event:    "service_stopped",
			Status:   "ok",
		})
	})
	return outErr
}

// ReloadConfig reloads config.json and applies updated settings dynamically.
func (d *Daemon) ReloadConfig() error {
	cfg, err := config.LoadConfig()
	if err != nil {
		return err
	}
	svcCfg := cfg.ShareServiceConfigValue()

	d.mu.Lock()
	d.cfg = cfg
	d.svcCfg = svcCfg
	d.mu.Unlock()

	d.logger.UpdateSettings(svcCfg.LogLevel, svcCfg.LogRetentionDays, svcCfg.LogMaxSizeMB)
	if tok, err := ReadIPCToken(d.dataDir); err == nil {
		if plainPwd, derr := svcCfg.DecryptSMTPPassword(); derr == nil && plainPwd != "" {
			d.logger.SetSecrets(tok, plainPwd, cfg.NCShareCloudflareToken, cfg.NCShareTailscaleAuthKey)
		} else {
			d.logger.SetSecrets(tok, cfg.NCShareCloudflareToken, cfg.NCShareTailscaleAuthKey)
		}
	}
	d.guard.UpdateConfig(ncommander.NCShareGuardConfig{
		RateLimitPerMin:     svcCfg.RateLimitPerMin,
		BruteForceThreshold: svcCfg.BruteForceThreshold,
		BruteForceBanMin:    svcCfg.BruteForceBanMin,
		IPAllowlist:         svcCfg.IPAllowlist,
		IPBlocklist:         svcCfg.IPBlocklist,
	})
	fixedPort := cfg.NCShareFixedPortValue()
	if fixedPort == 0 {
		fixedPort = config.DefaultNCShareFixedPort
	}
	d.hostMgr.SetNetworkConfig(ncommander.NCShareNetworkConfig{
		PublicHost:       cfg.NCSharePublicHost,
		FixedPort:        fixedPort,
		IncludePublicIP:  cfg.NCShareIncludePublicIPEnabled(),
		EnableUPnP:       cfg.NCShareEnableUPnPEnabled(),
		CloudflareToken:  cfg.NCShareCloudflareToken,
		TunnelProvider:   cfg.NCShareTunnelProviderValue(),
		TailscaleAuthKey: cfg.NCShareTailscaleAuthKey,
	})
	d.alerts.UpdateConfig(svcCfg)
	d.scheduler.UpdateConfig(svcCfg)
	d.watchdog.SetInterval(svcCfg.TunnelWatchdogSec)
	if d.relaySync != nil {
		d.relaySync.UpdateConfig(context.Background(), cfg.CloudRelayConfigValue())
	}

	d.logger.Audit(AuditEntry{
		Level:    "INFO",
		Category: "service",
		Event:    "config_reloaded",
		Status:   "ok",
	})
	return nil
}

func (d *Daemon) Version() string                             { return d.version }
func (d *Daemon) Logger() *ServiceLogger                      { return d.logger }
func (d *Daemon) HostManager() *ncommander.NCShareHostManager { return d.hostMgr }
func (d *Daemon) RelaySync() *RelaySyncWorker                 { return d.relaySync }

// Status builds a live StatusInfo snapshot of the daemon.
func (d *Daemon) Status() StatusInfo {
	shares := d.hostMgr.GetShares()
	webLinks, magnets, guests := 0, 0, 0
	for _, s := range shares {
		if s.ShareKind == ncommander.NCShareKindWebLink {
			webLinks++
		} else {
			magnets++
		}
		guests += s.ActiveGuests
	}
	st := LoadServiceState(filepath.Join(d.dataDir, ServiceStateFileName))
	started := d.startedAt
	return StatusInfo{
		Installed:          true,
		Running:            true,
		IPCConnected:       true,
		DataDir:            d.dataDir,
		PID:                os.Getpid(),
		Version:            d.version,
		StartedAt:          &started,
		UptimeSec:          int64(time.Since(d.startedAt).Seconds()),
		ActiveShares:       len(shares),
		ActiveWebLinks:     webLinks,
		ActiveMagnetShares: magnets,
		ActiveGuests:       guests,
		ActiveTransfers:    d.hostMgr.ActiveTransferCount(),
		ListeningPort:      d.hostMgr.Port(),
		QuickTunnelWarning: d.watchdog.QuickTunnelWarning(),
		BannedIPsCount:     d.guard.BannedIPCount(),
		LastReportAt:       st.LastReportAt,
		LastReportStatus:   st.LastReportStatus,
		LastReportError:    st.LastReportError,
		TotalReportsSent:   st.TotalReportsSent,
		TotalAlertsSent:    st.TotalAlertsSent,
	}
}

func (d *Daemon) TestMail(ctx context.Context, incoming config.ShareServiceConfig) error {
	// Resolve stored encrypted password when caller sends empty/masked password
	resolved := incoming
	if strings.TrimSpace(resolved.SMTPPassword) == "" || resolved.SMTPPassword == "********" {
		if cfg, err := config.LoadConfig(); err == nil && cfg != nil && cfg.ShareService != nil {
			resolved.SMTPPassword = cfg.ShareService.SMTPPassword
		}
	}
	err := SendTestMail(ctx, resolved, d.mailer)
	if err != nil {
		d.logger.Audit(AuditEntry{
			Level:    "ERROR",
			Category: "mail",
			Event:    "test_mail_failed",
			Status:   "failed",
			Detail:   err.Error(),
		})
		return err
	}
	d.logger.Audit(AuditEntry{
		Level:    "INFO",
		Category: "mail",
		Event:    "test_mail_sent",
		Status:   "ok",
	})
	return nil
}

func (d *Daemon) SendReportNow(ctx context.Context) error {
	return d.scheduler.SendNow(ctx)
}

func (d *Daemon) handleShareActivity(ev ncommander.NCShareActivityEvent) {
	lvl := "INFO"
	if ev.Status == ncommander.NCShareStatusFailed || ev.Status == ncommander.NCShareStatusBlocked {
		lvl = "WARN"
	}
	bytes := ev.Size
	if ev.BytesXfer > bytes {
		bytes = ev.BytesXfer
	}
	d.logger.Audit(AuditEntry{
		Timestamp: ev.Timestamp,
		Level:     lvl,
		Category:  "share",
		Event:     ev.Action,
		ShareID:   ev.ShareID,
		RemoteIP:  ev.RemoteIP,
		Path:      ev.Path,
		Bytes:     bytes,
		Status:    ev.Status,
		Detail:    ev.ErrorMsg,
	})
	if d.ipc != nil {
		d.ipc.BroadcastEvent("nc:share-activity", ev)
	}
}

func (d *Daemon) handleSecurityEvent(ev ncommander.NCShareSecurityEvent) {
	lvl := "WARN"
	if ev.Kind == "ip_banned" || ev.Kind == "pin_locked" || ev.Kind == "path_traversal" {
		lvl = "ERROR"
	}
	d.logger.Audit(AuditEntry{
		Timestamp: ev.Timestamp,
		Level:     lvl,
		Category:  "security",
		Event:     ev.Kind,
		ShareID:   ev.ShareID,
		RemoteIP:  ev.RemoteIP,
		Path:      ev.Path,
		Status:    "blocked",
		Detail:    ev.Detail,
	})
	if ev.Kind == "ip_banned" || ev.Kind == "pin_locked" || ev.Kind == "path_traversal" {
		d.alerts.Notify(
			"security",
			ev.Kind+":"+ev.RemoteIP,
			brandedMailSubject("Güvenlik Bildirimi", fmt.Sprintf("%s (%s)", ev.Kind, ev.RemoteIP)),
			fmt.Sprintf("Olay: %s\nİstemci IP: %s\nPaylaşım: %s\nYol: %s\nDetay: %s",
				ev.Kind, ev.RemoteIP, ev.ShareID, ev.Path, ev.Detail),
		)
	}
}

func (d *Daemon) handleShareLifecycle(event string, info ncommander.NCShareInfo, reason string) {
	d.logger.Audit(AuditEntry{
		Level:     "INFO",
		Category:  "share",
		Event:     "share_" + event,
		ShareID:   info.ShareID,
		ShareName: info.Name,
		ShareKind: info.ShareKind,
		Status:    reason,
	})
	if d.ipc != nil {
		d.ipc.BroadcastEvent("nc:shares-changed", map[string]interface{}{
			"share_id": info.ShareID,
			"action":   event,
			"reason":   reason,
		})
	}
	if event == "archived" && (reason == ncommander.NCWebLinkArchiveReasonExpired || reason == ncommander.NCWebLinkArchiveReasonLimitReached) {
		d.alerts.Notify(
			"share",
			info.ShareID+":"+reason,
			brandedMailSubject("Paylaşım Bağlantısı Arşivlendi", info.Name),
			fmt.Sprintf("Paylaşım: %s (%s)\nNeden: %s\nİndirme: %d/%d",
				info.Name, info.ShareID, reason, info.DownloadCount, info.MaxDownloads),
		)
	}
}
