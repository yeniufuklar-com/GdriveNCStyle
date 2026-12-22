package shareservice

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/fsutil"
	"gdrive_mirror_wails/pkg/ncommander"
)

const ServiceStateFileName = "service_state.json"

// ServiceState persists scheduler & mail status across service restarts.
type ServiceState struct {
	LastReportAt     *time.Time `json:"last_report_at,omitempty"`
	LastReportStatus string     `json:"last_report_status,omitempty"`
	LastReportError  string     `json:"last_report_error,omitempty"`
	TotalReportsSent int        `json:"total_reports_sent,omitempty"`
	TotalAlertsSent  int        `json:"total_alerts_sent,omitempty"`
}

// LoadServiceState reads service_state.json (returning zero state if missing).
func LoadServiceState(statePath string) ServiceState {
	if strings.TrimSpace(statePath) == "" {
		statePath = appdir.Path(ServiceStateFileName)
	}
	data, err := os.ReadFile(statePath)
	if err != nil {
		return ServiceState{}
	}
	var st ServiceState
	_ = json.Unmarshal(data, &st)
	return st
}

// SaveServiceState atomically writes service_state.json with 0600 permissions.
func SaveServiceState(statePath string, st ServiceState) error {
	if strings.TrimSpace(statePath) == "" {
		statePath = appdir.Path(ServiceStateFileName)
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(statePath, data, 0o600)
}

// IPCountStat summarizes activity per remote IP.
type IPCountStat struct {
	IP     string `json:"ip"`
	Events int    `json:"events"`
	Bytes  int64  `json:"bytes"`
}

// ShareDigestItem summarizes one active share for the digest report.
type ShareDigestItem struct {
	ShareID      string `json:"share_id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	Permission   string `json:"permission"`
	Downloads    int    `json:"downloads"`
	MaxDownloads int    `json:"max_downloads"`
	ExpiresText  string `json:"expires_text"`
	TunnelActive bool   `json:"tunnel_active"`
}

// DigestStats aggregates share activity, security events, and service metrics for an email report.
type DigestStats struct {
	WindowStart       time.Time
	WindowEnd         time.Time
	Hostname          string
	Uptime            time.Duration
	ActiveShareCount  int
	WebLinkCount      int
	MagnetShareCount  int
	ArchivedLinkCount int
	TotalDownloads    int
	TotalUploads      int
	TotalBytes        int64
	SecurityBlocks    int
	IPBans            int
	TunnelDrops       int
	ServiceErrors     int
	TopIPs            []IPCountStat
	ActiveShares      []ShareDigestItem
}

// AggregateDigestStats scans audit-*.jsonl in logDir for [since, until] and combines with live share data.
func AggregateDigestStats(
	logDir string,
	since time.Time,
	until time.Time,
	uptime time.Duration,
	dash ncommander.NCWebLinkDashboard,
	allShares []ncommander.NCShareInfo,
) DigestStats {
	hostname, _ := os.Hostname()
	stats := DigestStats{
		WindowStart:       since,
		WindowEnd:         until,
		Hostname:          hostname,
		Uptime:            uptime,
		ActiveShareCount:  len(allShares),
		ArchivedLinkCount: len(dash.Archive),
	}

	for _, sh := range allShares {
		kind := sh.ShareKind
		if kind == "" {
			kind = ncommander.NCShareKindMagnet
		}
		if kind == ncommander.NCShareKindWebLink {
			stats.WebLinkCount++
		} else {
			stats.MagnetShareCount++
		}
		expText := "Süresiz"
		if sh.ExpiresAt != nil {
			expText = sh.ExpiresAt.Local().Format("2006-01-02 15:04")
		}
		stats.ActiveShares = append(stats.ActiveShares, ShareDigestItem{
			ShareID:      sh.ShareID,
			Name:         sh.Name,
			Kind:         kind,
			Permission:   sh.Permission,
			Downloads:    sh.DownloadCount,
			MaxDownloads: sh.MaxDownloads,
			ExpiresText:  expText,
			TunnelActive: sh.TunnelActive,
		})
	}

	ipMap := make(map[string]*IPCountStat)
	entries, err := os.ReadDir(logDir)
	if err == nil {
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasPrefix(ent.Name(), "audit-") || !strings.HasSuffix(ent.Name(), ".jsonl") {
				continue
			}
			f, err := os.Open(filepath.Join(logDir, ent.Name()))
			if err != nil {
				continue
			}
			sc := bufio.NewScanner(f)
			sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
			for sc.Scan() {
				var e AuditEntry
				if json.Unmarshal(sc.Bytes(), &e) != nil {
					continue
				}
				if !since.IsZero() && e.Timestamp.Before(since) {
					continue
				}
				if !until.IsZero() && e.Timestamp.After(until) {
					continue
				}
				switch e.Category {
				case "share":
					switch e.Event {
					case ncommander.NCShareActionDownload:
						if e.Status == ncommander.NCShareStatusCompleted {
							stats.TotalDownloads++
							stats.TotalBytes += e.Bytes
						}
					case ncommander.NCShareActionUpload:
						if e.Status == ncommander.NCShareStatusCompleted {
							stats.TotalUploads++
							stats.TotalBytes += e.Bytes
						}
					}
					if e.RemoteIP != "" {
						st := ipMap[e.RemoteIP]
						if st == nil {
							st = &IPCountStat{IP: e.RemoteIP}
							ipMap[e.RemoteIP] = st
						}
						st.Events++
						st.Bytes += e.Bytes
					}
				case "security":
					stats.SecurityBlocks++
					if e.Event == "ip_banned" {
						stats.IPBans++
					}
				case "tunnel":
					if e.Event == "tunnel_dropped" || e.Level == "ERROR" {
						stats.TunnelDrops++
					}
				}
				if e.Level == "ERROR" {
					stats.ServiceErrors++
				}
			}
			_ = f.Close()
		}
	}

	for _, st := range ipMap {
		stats.TopIPs = append(stats.TopIPs, *st)
	}
	sort.Slice(stats.TopIPs, func(i, j int) bool {
		if stats.TopIPs[i].Events == stats.TopIPs[j].Events {
			return stats.TopIPs[i].Bytes > stats.TopIPs[j].Bytes
		}
		return stats.TopIPs[i].Events > stats.TopIPs[j].Events
	})
	if len(stats.TopIPs) > 10 {
		stats.TopIPs = stats.TopIPs[:10]
	}
	return stats
}

func formatBytesHuman(b int64) string {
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

// RenderDigestEmail formats DigestStats into subject, plain text, and responsive HTML.
func RenderDigestEmail(stats DigestStats) (subject, textBody, htmlBody string) {
	host := stats.Hostname
	if host == "" {
		host = "localhost"
	}
	subject = brandedMailSubject("Sistem Raporu", stats.WindowEnd.Local().Format("02.01.2006"))

	var tb strings.Builder
	tb.WriteString(fmt.Sprintf("GDrive Araçları 7/24 Paylaşım Servisi Raporu (%s)\n", host))
	tb.WriteString(fmt.Sprintf("Dönem: %s - %s\n", stats.WindowStart.Local().Format("2006-01-02 15:04"), stats.WindowEnd.Local().Format("2006-01-02 15:04")))
	tb.WriteString(fmt.Sprintf("Çalışma Süresi: %s\n\n", stats.Uptime.Round(time.Second)))
	tb.WriteString(fmt.Sprintf("- Aktif Paylaşımlar: %d (Web Link: %d, Magnet: %d)\n", stats.ActiveShareCount, stats.WebLinkCount, stats.MagnetShareCount))
	tb.WriteString(fmt.Sprintf("- Arşivlenmiş Linkler: %d\n", stats.ArchivedLinkCount))
	tb.WriteString(fmt.Sprintf("- İndirmeler: %d | Yüklemeler: %d | Aktarılan Veri: %s\n", stats.TotalDownloads, stats.TotalUploads, formatBytesHuman(stats.TotalBytes)))
	tb.WriteString(fmt.Sprintf("- Güvenlik Engellemeleri: %d (Otomatik IP Ban: %d) | Tünel Kopmaları: %d | Hatalar: %d\n", stats.SecurityBlocks, stats.IPBans, stats.TunnelDrops, stats.ServiceErrors))

	if len(stats.ActiveShares) > 0 {
		tb.WriteString("\nAktif Paylaşımlar:\n")
		for _, s := range stats.ActiveShares {
			lim := "Sınırsız"
			if s.MaxDownloads > 0 {
				lim = fmt.Sprintf("%d/%d", s.Downloads, s.MaxDownloads)
			}
			tb.WriteString(fmt.Sprintf("  * %s [%s/%s] (%s) — İndirme: %s, Bitiş: %s\n",
				s.Name, s.Kind, s.Permission, s.ShareID, lim, s.ExpiresText))
		}
	}
	if len(stats.TopIPs) > 0 {
		tb.WriteString("\nEn Aktif İstemci IP'leri:\n")
		for _, ip := range stats.TopIPs {
			tb.WriteString(fmt.Sprintf("  * %s — %d işlem (%s)\n", ip.IP, ip.Events, formatBytesHuman(ip.Bytes)))
		}
	}
	textBody = tb.String()

	var hb strings.Builder
	hb.WriteString(`<!DOCTYPE html><html><body style="font-family:Segoe UI,Roboto,Arial,sans-serif;background:#f8fafc;color:#0f172a;padding:20px;">`)
	hb.WriteString(`<div style="max-width:680px;margin:0 auto;background:#ffffff;border:1px solid #e2e8f0;border-radius:10px;padding:22px;">`)
	hb.WriteString(fmt.Sprintf(`<h2 style="margin:0 0 6px 0;color:#1e40af;">GDrive Araçları Paylaşım Servisi Raporu</h2>`))
	hb.WriteString(fmt.Sprintf(`<p style="margin:0 0 16px 0;font-size:13px;color:#64748b;">Sunucu: <strong>%s</strong> • Dönem: %s – %s • Uptime: %s</p>`,
		html.EscapeString(host),
		stats.WindowStart.Local().Format("2006-01-02 15:04"),
		stats.WindowEnd.Local().Format("2006-01-02 15:04"),
		stats.Uptime.Round(time.Second)))

	hb.WriteString(`<table style="width:100%;border-collapse:collapse;margin-bottom:18px;font-size:13px;">`)
	row := func(k, v string) {
		hb.WriteString(fmt.Sprintf(`<tr><td style="padding:7px 10px;border-bottom:1px solid #e2e8f0;color:#475569;">%s</td><td style="padding:7px 10px;border-bottom:1px solid #e2e8f0;font-weight:600;text-align:right;">%s</td></tr>`,
			html.EscapeString(k), html.EscapeString(v)))
	}
	row("Aktif Paylaşımlar", fmt.Sprintf("%d (Web Link: %d, Magnet: %d)", stats.ActiveShareCount, stats.WebLinkCount, stats.MagnetShareCount))
	row("Arşivlenmiş Web Linkler", fmt.Sprintf("%d", stats.ArchivedLinkCount))
	row("Tamamlanan İndirme / Yükleme", fmt.Sprintf("%d / %d", stats.TotalDownloads, stats.TotalUploads))
	row("Toplam Aktarılan Veri", formatBytesHuman(stats.TotalBytes))
	row("Güvenlik Engellemeleri / Otomatik IP Ban", fmt.Sprintf("%d / %d", stats.SecurityBlocks, stats.IPBans))
	row("Tünel Kopmaları / Servis Hataları", fmt.Sprintf("%d / %d", stats.TunnelDrops, stats.ServiceErrors))
	hb.WriteString(`</table>`)

	if len(stats.ActiveShares) > 0 {
		hb.WriteString(`<h3 style="margin:14px 0 8px 0;font-size:14px;">Aktif Paylaşımlar</h3>`)
		hb.WriteString(`<table style="width:100%;border-collapse:collapse;font-size:12.5px;margin-bottom:16px;">`)
		hb.WriteString(`<tr style="background:#f1f5f9;"><th style="text-align:left;padding:6px 8px;">Ad</th><th style="text-align:left;padding:6px 8px;">Tür/Yetki</th><th style="text-align:left;padding:6px 8px;">İndirme</th><th style="text-align:left;padding:6px 8px;">Bitiş</th></tr>`)
		for _, s := range stats.ActiveShares {
			lim := "Sınırsız"
			if s.MaxDownloads > 0 {
				lim = fmt.Sprintf("%d/%d", s.Downloads, s.MaxDownloads)
			}
			hb.WriteString(fmt.Sprintf(`<tr><td style="padding:6px 8px;border-bottom:1px solid #e2e8f0;">%s</td><td style="padding:6px 8px;border-bottom:1px solid #e2e8f0;">%s (%s)</td><td style="padding:6px 8px;border-bottom:1px solid #e2e8f0;">%s</td><td style="padding:6px 8px;border-bottom:1px solid #e2e8f0;">%s</td></tr>`,
				html.EscapeString(s.Name), html.EscapeString(s.Kind), html.EscapeString(s.Permission), html.EscapeString(lim), html.EscapeString(s.ExpiresText)))
		}
		hb.WriteString(`</table>`)
	}

	if len(stats.TopIPs) > 0 {
		hb.WriteString(`<h3 style="margin:14px 0 8px 0;font-size:14px;">En Aktif İstemci IP'leri</h3>`)
		hb.WriteString(`<table style="width:100%;border-collapse:collapse;font-size:12.5px;">`)
		hb.WriteString(`<tr style="background:#f1f5f9;"><th style="text-align:left;padding:6px 8px;">IP Adresi</th><th style="text-align:right;padding:6px 8px;">İşlem</th><th style="text-align:right;padding:6px 8px;">Veri</th></tr>`)
		for _, ip := range stats.TopIPs {
			hb.WriteString(fmt.Sprintf(`<tr><td style="padding:6px 8px;border-bottom:1px solid #e2e8f0;">%s</td><td style="padding:6px 8px;border-bottom:1px solid #e2e8f0;text-align:right;">%d</td><td style="padding:6px 8px;border-bottom:1px solid #e2e8f0;text-align:right;">%s</td></tr>`,
				html.EscapeString(ip.IP), ip.Events, html.EscapeString(formatBytesHuman(ip.Bytes))))
		}
		hb.WriteString(`</table>`)
	}

	hb.WriteString(`<p style="margin:18px 0 0 0;font-size:11px;color:#94a3b8;">Not: Güvenlik gereği erişim anahtarları (token) ve PIN kodları bu rapora dahil edilmez.</p>`)
	hb.WriteString(`</div></body></html>`)
	htmlBody = hb.String()
	return subject, textBody, htmlBody
}

// AlertDispatcher sends immediate critical notifications with anti-spam cooldown per category+key.
type AlertDispatcher struct {
	mu           sync.Mutex
	cfg          config.ShareServiceConfig
	mailer       *SMTPMailer
	logger       *ServiceLogger
	statePath    string
	lastSent     map[string]time.Time
	suppressed   map[string]int
	nowFn        func() time.Time
	onStateWrite func()
}

// NewAlertDispatcher initializes an anti-spam alert dispatcher.
func NewAlertDispatcher(cfg config.ShareServiceConfig, mailer *SMTPMailer, logger *ServiceLogger, statePath string) *AlertDispatcher {
	if mailer == nil {
		mailer = NewSMTPMailer()
	}
	return &AlertDispatcher{
		cfg:        cfg,
		mailer:     mailer,
		logger:     logger,
		statePath:  statePath,
		lastSent:   make(map[string]time.Time),
		suppressed: make(map[string]int),
		nowFn:      time.Now,
	}
}

// UpdateConfig refreshes SMTP and alert flags.
func (d *AlertDispatcher) UpdateConfig(cfg config.ShareServiceConfig) {
	d.mu.Lock()
	d.cfg = cfg
	d.mu.Unlock()
}

// Notify sends an immediate alert email if enabled for category and outside the cooldown window.
func (d *AlertDispatcher) Notify(category, dedupKey, subject, detail string) {
	d.NotifyContext(context.Background(), category, dedupKey, subject, detail)
}

// NotifyContext is Notify with a send that is abandoned when ctx is cancelled.
func (d *AlertDispatcher) NotifyContext(ctx context.Context, category, dedupKey, subject, detail string) {
	d.notify(ctx, category, dedupKey, subject, detail, true)
}

// notifySummary sends an already-coalesced mail, which the cooldown must not swallow.
func (d *AlertDispatcher) notifySummary(ctx context.Context, category, subject, detail string) {
	d.notify(ctx, category, "summary", subject, detail, false)
}

func (d *AlertDispatcher) notify(ctx context.Context, category, dedupKey, subject, detail string, useCooldown bool) {
	if d == nil {
		return
	}
	d.mu.Lock()
	cfg := d.cfg
	logger := d.logger
	var allowed bool
	switch category {
	case "security":
		allowed = cfg.AlertOnSecurity
	case "service", "cloudrelay":
		allowed = cfg.AlertOnServiceLifecycle
	case "tunnel":
		allowed = cfg.AlertOnTunnelDrop
	case "share":
		allowed = cfg.AlertOnShareExhausted
	default:
		d.mu.Unlock()
		if logger != nil {
			logger.Log("WARNING", "mail", fmt.Sprintf("Bilinmeyen uyarı kategorisi %q, e-posta gönderilmedi: %s", category, subject))
		}
		return
	}
	if !allowed || !cfg.MailEnabled || strings.TrimSpace(cfg.SMTPHost) == "" || strings.TrimSpace(cfg.MailRecipients) == "" {
		d.mu.Unlock()
		return
	}

	now := d.nowFn()
	key := category + ":" + dedupKey
	cooldown := time.Duration(cfg.AlertCooldownMin) * time.Minute
	if cooldown <= 0 {
		cooldown = 15 * time.Minute
	}
	if last, ok := d.lastSent[key]; useCooldown && ok && now.Sub(last) < cooldown {
		d.suppressed[key]++
		d.mu.Unlock()
		return
	}
	supCount := d.suppressed[key]
	d.lastSent[key] = now
	d.suppressed[key] = 0
	mailer := d.mailer
	statePath := d.statePath
	d.mu.Unlock()

	to, err := ParseRecipients(cfg.MailRecipients)
	if err != nil {
		return
	}
	plainPwd, err := cfg.DecryptSMTPPassword()
	if err != nil {
		if logger != nil {
			logger.Log("ERROR", "mail", fmt.Sprintf("SMTP parolası çözülemedi: %v", err))
		}
		return
	}

	body := detail
	if supCount > 0 {
		body += fmt.Sprintf("\n\n(Soğuma penceresi içinde %d benzer uyarı birleştirildi.)", supCount)
	}
	hostname, _ := os.Hostname()
	htmlBody := fmt.Sprintf(`<div style="font-family:Segoe UI,Roboto,Arial,sans-serif;padding:16px;background:#fff;border:1px solid #fecaca;border-radius:8px;"><h3 style="margin:0 0 8px 0;color:#b91c1c;">%s</h3><p style="font-size:13px;color:#334155;white-space:pre-line;">%s</p><p style="font-size:11px;color:#94a3b8;margin-top:12px;">Sunucu: %s • %s</p></div>`,
		html.EscapeString(subject), html.EscapeString(body), html.EscapeString(hostname), now.Local().Format("2006-01-02 15:04:05"))

	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	err = mailer.Send(ctx, SMTPConfig{
		Host:     cfg.SMTPHost,
		Port:     cfg.SMTPPort,
		Security: cfg.SMTPSecurity,
		Username: cfg.SMTPUsername,
		Password: plainPwd,
		From:     cfg.MailFrom,
	}, MailMessage{
		To:       to,
		Subject:  subject,
		TextBody: body,
		HTMLBody: htmlBody,
	})
	if err != nil {
		if logger != nil {
			logger.Log("ERROR", "mail", fmt.Sprintf("Anlık uyarı e-postası gönderilemedi (%s): %v", subject, err))
		}
		return
	}
	if logger != nil {
		logger.Audit(AuditEntry{
			Level:    "INFO",
			Category: "mail",
			Event:    "alert_sent",
			Status:   "ok",
			Detail:   subject,
		})
	}
	st := LoadServiceState(statePath)
	st.TotalAlertsSent++
	_ = SaveServiceState(statePath, st)
}

// ReportScheduler periodically evaluates due scheduled reports and sends digest emails.
type ReportScheduler struct {
	mu        sync.Mutex
	cfg       config.ShareServiceConfig
	mailer    *SMTPMailer
	logger    *ServiceLogger
	hostMgr   *ncommander.NCShareHostManager
	statePath string
	startedAt time.Time
	nowFn     func() time.Time
	cancel    context.CancelFunc
	wg        sync.WaitGroup
}

// NewReportScheduler creates a scheduled digest reporter.
func NewReportScheduler(
	cfg config.ShareServiceConfig,
	mailer *SMTPMailer,
	logger *ServiceLogger,
	hostMgr *ncommander.NCShareHostManager,
	statePath string,
	startedAt time.Time,
) *ReportScheduler {
	if mailer == nil {
		mailer = NewSMTPMailer()
	}
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	return &ReportScheduler{
		cfg:       cfg,
		mailer:    mailer,
		logger:    logger,
		hostMgr:   hostMgr,
		statePath: statePath,
		startedAt: startedAt,
		nowFn:     time.Now,
	}
}

// UpdateConfig updates reporting settings dynamically.
func (s *ReportScheduler) UpdateConfig(cfg config.ShareServiceConfig) {
	s.mu.Lock()
	s.cfg = cfg
	s.mu.Unlock()
}

// Start runs the background 60s report check loop.
func (s *ReportScheduler) Start(parent context.Context) {
	s.mu.Lock()
	if s.cancel != nil {
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	s.cancel = cancel
	s.wg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.CheckAndSendDue(ctx)
			}
		}
	}()
}

// Stop halts the background report loop.
func (s *ReportScheduler) Stop() {
	s.mu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
}

// IsReportDue returns true when the configured schedule indicates a report should be sent at now.
func IsReportDue(cfg config.ShareServiceConfig, lastSent *time.Time, now time.Time) bool {
	if !cfg.MailEnabled || strings.EqualFold(cfg.ReportSchedule, "off") {
		return false
	}
	if strings.TrimSpace(cfg.SMTPHost) == "" || strings.TrimSpace(cfg.MailRecipients) == "" {
		return false
	}

	parseHHMM := func(s string) (int, int) {
		parts := strings.Split(s, ":")
		if len(parts) != 2 {
			return 9, 0
		}
		h, err1 := strconv.Atoi(parts[0])
		m, err2 := strconv.Atoi(parts[1])
		if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
			return 9, 0
		}
		return h, m
	}

	locNow := now.Local()
	switch cfg.ReportSchedule {
	case "interval":
		hrs := cfg.ReportIntervalHours
		if hrs <= 0 {
			hrs = 24
		}
		if lastSent == nil {
			return true
		}
		return locNow.Sub(lastSent.Local()) >= time.Duration(hrs)*time.Hour
	case "weekly":
		hr, min := parseHHMM(cfg.ReportTimeHHMM)
		if int(locNow.Weekday()) != cfg.ReportWeekday {
			return false
		}
		target := time.Date(locNow.Year(), locNow.Month(), locNow.Day(), hr, min, 0, 0, locNow.Location())
		if locNow.Before(target) {
			return false
		}
		if lastSent != nil && !lastSent.Local().Before(target) {
			return false
		}
		return true
	default: // "daily"
		hr, min := parseHHMM(cfg.ReportTimeHHMM)
		target := time.Date(locNow.Year(), locNow.Month(), locNow.Day(), hr, min, 0, 0, locNow.Location())
		if locNow.Before(target) {
			return false
		}
		if lastSent != nil && !lastSent.Local().Before(target) {
			return false
		}
		return true
	}
}

// CheckAndSendDue checks if a scheduled report is due and sends it.
func (s *ReportScheduler) CheckAndSendDue(ctx context.Context) {
	s.mu.Lock()
	cfg := s.cfg
	statePath := s.statePath
	now := s.nowFn()
	s.mu.Unlock()

	st := LoadServiceState(statePath)
	if !IsReportDue(cfg, st.LastReportAt, now) {
		return
	}
	_ = s.SendNow(ctx)
}

// SendNow immediately compiles and mails a digest report regardless of schedule.
func (s *ReportScheduler) SendNow(ctx context.Context) error {
	s.mu.Lock()
	cfg := s.cfg
	mailer := s.mailer
	logger := s.logger
	hostMgr := s.hostMgr
	statePath := s.statePath
	startedAt := s.startedAt
	now := s.nowFn()
	s.mu.Unlock()

	if strings.TrimSpace(cfg.SMTPHost) == "" {
		return fmt.Errorf("SMTP sunucu adresi ayarlanmamış")
	}
	to, err := ParseRecipients(cfg.MailRecipients)
	if err != nil {
		return err
	}
	plainPwd, err := cfg.DecryptSMTPPassword()
	if err != nil {
		return fmt.Errorf("SMTP parolası çözülemedi: %w", err)
	}

	st := LoadServiceState(statePath)
	since := now.Add(-24 * time.Hour)
	if cfg.ReportSchedule == "weekly" {
		since = now.Add(-7 * 24 * time.Hour)
	} else if cfg.ReportSchedule == "interval" && cfg.ReportIntervalHours > 0 {
		since = now.Add(-time.Duration(cfg.ReportIntervalHours) * time.Hour)
	}
	if st.LastReportAt != nil && st.LastReportAt.After(since) && st.LastReportAt.Before(now) {
		since = *st.LastReportAt
	}

	var dash ncommander.NCWebLinkDashboard
	var shares []ncommander.NCShareInfo
	if hostMgr != nil {
		dash = hostMgr.GetWebLinkDashboard()
		shares = hostMgr.GetShares()
	}
	logDir := ""
	if logger != nil {
		logDir = logger.Dir()
	} else {
		logDir = filepath.Join(appdir.Dir(), ServiceLogsDirName)
	}

	stats := AggregateDigestStats(logDir, since, now, now.Sub(startedAt), dash, shares)
	subject, textBody, htmlBody := RenderDigestEmail(stats)

	msg := MailMessage{
		To:       to,
		Subject:  subject,
		TextBody: textBody,
		HTMLBody: htmlBody,
	}
	if cfg.AttachLogFile && logDir != "" {
		maxKB := cfg.AttachLogMaxKB
		if maxKB <= 0 {
			maxKB = 2048
		}
		if name, tailBytes, rerr := ReadSanitizedTail(logDir, maxKB*1024, plainPwd); rerr == nil && len(tailBytes) > 0 {
			msg.AttachmentName = name
			msg.AttachmentData = tailBytes
		}
	}

	sendErr := mailer.Send(ctx, SMTPConfig{
		Host:     cfg.SMTPHost,
		Port:     cfg.SMTPPort,
		Security: cfg.SMTPSecurity,
		Username: cfg.SMTPUsername,
		Password: plainPwd,
		From:     cfg.MailFrom,
	}, msg)

	nowCopy := now
	st.LastReportAt = &nowCopy
	if sendErr != nil {
		st.LastReportStatus = "error"
		st.LastReportError = sendErr.Error()
		_ = SaveServiceState(statePath, st)
		if logger != nil {
			logger.Audit(AuditEntry{
				Level:    "ERROR",
				Category: "mail",
				Event:    "report_failed",
				Status:   "failed",
				Detail:   sendErr.Error(),
			})
		}
		return sendErr
	}

	st.LastReportStatus = "ok"
	st.LastReportError = ""
	st.TotalReportsSent++
	_ = SaveServiceState(statePath, st)
	if logger != nil {
		logger.Audit(AuditEntry{
			Level:    "INFO",
			Category: "mail",
			Event:    "report_sent",
			Status:   "ok",
			Detail:   fmt.Sprintf("recipients=%d", len(to)),
		})
	}
	return nil
}

// SendTestMail verifies SMTP settings by sending an immediate test email.
func SendTestMail(ctx context.Context, cfg config.ShareServiceConfig, mailer *SMTPMailer) error {
	if mailer == nil {
		mailer = NewSMTPMailer()
	}
	to, err := ParseRecipients(cfg.MailRecipients)
	if err != nil {
		return err
	}
	plainPwd, err := cfg.DecryptSMTPPassword()
	if err != nil {
		return fmt.Errorf("SMTP parolası çözülemedi: %w", err)
	}
	hostname, _ := os.Hostname()
	subject := brandedMailSubject("SMTP Bağlantı Doğrulaması", "")
	text := fmt.Sprintf("Bu, SMTP bağlantı doğrulaması için gönderilen otomatik bir bildirimdir.\nSunucu: %s\nZaman: %s\nSMTP yapılandırmanız başarıyla çalışıyor.",
		hostname, time.Now().Local().Format("2006-01-02 15:04:05"))
	htmlBody := fmt.Sprintf(`<div style="font-family:Segoe UI,Roboto,Arial,sans-serif;padding:18px;border:1px solid #cbd5e1;border-radius:8px;max-width:520px;"><h3 style="margin:0 0 8px 0;color:#0f766e;">GDrive Araçları SMTP Bağlantı Doğrulaması</h3><p style="font-size:13px;color:#334155;">Paylaşım servisi e-posta raporlama ayarlarınız doğrulandı.</p><p style="font-size:12px;color:#64748b;">Sunucu: <strong>%s</strong> • %s</p></div>`,
		html.EscapeString(hostname), time.Now().Local().Format("2006-01-02 15:04:05"))

	return mailer.Send(ctx, SMTPConfig{
		Host:     cfg.SMTPHost,
		Port:     cfg.SMTPPort,
		Security: cfg.SMTPSecurity,
		Username: cfg.SMTPUsername,
		Password: plainPwd,
		From:     cfg.MailFrom,
	}, MailMessage{
		To:       to,
		Subject:  subject,
		TextBody: text,
		HTMLBody: htmlBody,
	})
}
