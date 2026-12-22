package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/fsutil"
)

type PathSelectionSummary struct {
	SelectedFiles   int `json:"selectedFiles"`
	SelectedFolders int `json:"selectedFolders"`
}

type DownloadTargetItem struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	IsFolder bool   `json:"is_folder"`
	Size     int64  `json:"size"`
	MimeType string `json:"mime_type"`
}

type RemoteServerProfile struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Protocol         string `json:"protocol"` // "ftp", "ftps", "sftp", "ncshare", "gdrive_link"
	Host             string `json:"host"`
	Port             int    `json:"port"`
	Username         string `json:"username"`
	Password         string `json:"password"`
	KeyPath          string `json:"key_path,omitempty"`
	RootPath         string `json:"root_path"`
	Passive          bool   `json:"passive"`
	TLS              bool   `json:"tls"`
	MagnetURI        string `json:"magnet_uri,omitempty"`
	ClientAlias      string `json:"client_alias,omitempty"`
	ShareURL         string `json:"share_url,omitempty"`
	DriveItemID      string `json:"drive_item_id,omitempty"`
	DriveResourceKey string `json:"drive_resource_key,omitempty"`
	DriveAccountID   string `json:"drive_account_id,omitempty"`
	DriveOwnerEmail  string `json:"drive_owner_email,omitempty"`
	DriveItemIsFile  bool   `json:"drive_item_is_file,omitempty"`
}

type NCThemeSlot struct {
	Name   string            `json:"name"`
	Colors map[string]string `json:"colors"`
}

type AppConfig struct {
	DriveFolderID              string                          `json:"drive_folder_id"`
	LocalSyncPath              string                          `json:"local_sync_path"`
	EnableFileLogging          bool                            `json:"enable_file_logging"`
	DownloadSelectedTargets    map[string]DownloadTargetItem   `json:"download_selected_targets,omitempty"`
	UploadTargetDriveID        string                          `json:"upload_target_drive_id"`
	UploadTargetDriveName      string                          `json:"upload_target_drive_name"`
	UploadLocalPaths           []string                        `json:"upload_local_paths"`
	UploadItemCustomStates     map[string]map[string]bool      `json:"upload_item_custom_states,omitempty"`
	UploadPathSelections       map[string]PathSelectionSummary `json:"upload_path_selections,omitempty"`
	ActiveTab                  string                          `json:"active_tab"`
	ShowTabDownload            bool                            `json:"show_tab_download"`
	ShowTabUpload              bool                            `json:"show_tab_upload"`
	ShowTabCompare             bool                            `json:"show_tab_compare"`
	ShowTabGmail               bool                            `json:"show_tab_gmail"`
	SelectedLanguage           string                          `json:"selected_language"`
	GmailTargetDriveFolderID   string                          `json:"gmail_target_drive_folder_id"`
	GmailTargetDriveFolderName string                          `json:"gmail_target_drive_folder_name"`
	GmailGroupingType          string                          `json:"gmail_grouping_type"`
	GmailAllowedExtensions     string                          `json:"gmail_allowed_extensions"`
	GmailStartDate             string                          `json:"gmail_start_date"`
	GmailEndDate               string                          `json:"gmail_end_date"`
	GmailNDaysBefore           int                             `json:"gmail_ndays_before"`
	GmailEmailFilter           string                          `json:"gmail_email_filter"`
	GmailProcessLabelName      string                          `json:"gmail_process_label_name"`
	GmailSaveBodyAsImage       bool                            `json:"gmail_save_body_as_image"`
	DownloadConflictMode       string                          `json:"download_conflict_mode"`
	UploadConflictMode         string                          `json:"upload_conflict_mode"`
	ConcurrentWorkers          int                             `json:"concurrent_workers"`
	MaxSpeedMBps               int                             `json:"max_speed_mbps"`
	MinimizeToTray             bool                            `json:"minimize_to_tray"`
	EnableNotifications        bool                            `json:"enable_notifications"`
	LogLevel                   string                          `json:"log_level"` // "normal" or "debug"
	RemoteProfiles             []RemoteServerProfile           `json:"remote_profiles,omitempty"`
	NCTheme                    map[string]string               `json:"nc_theme,omitempty"`
	NCThemeSlots               []*NCThemeSlot                  `json:"nc_theme_slots,omitempty"`
	NCColumnConfig             map[string]interface{}          `json:"nc_column_config,omitempty"`
	NCConflictMode             string                          `json:"nc_conflict_mode,omitempty"`
	DriveTreeSortOrder         string                          `json:"drive_tree_sort_order,omitempty"`
	LogHeight                  int                             `json:"log_height,omitempty"`
	// CleanupEmptyCreatedDirs (WP7, plan §8-D3): when an NCommander job ends
	// cancelled, halted or with errors, remove the still-empty target folders
	// the job itself created (Drive: to the trash). Default ON. A pointer so
	// "absent" (old config.json, or a frontend that does not manage this
	// backend-only setting) is told apart from an explicit false; read it with
	// CleanupEmptyCreatedDirsEnabled.
	CleanupEmptyCreatedDirs *bool `json:"cleanup_empty_created_dirs,omitempty"`
	// ConcurrencyMode (WP3, plan §8-D1): "fixed" (default) runs exactly
	// ConcurrentWorkers workers; "auto" treats ConcurrentWorkers as the upper
	// bound and adapts the concurrency to Google's rate limits (AIMD).
	// Managed by the UI (settings panel, next to the worker slider). An old
	// config.json without the key, or an unknown value, means "fixed".
	ConcurrencyMode string `json:"concurrency_mode"`
	// ProgressAutoHideSec: seconds after which a cleanly finished progress
	// bar closes by itself (counted only while the window is attended). -1 =
	// off (close with ✕ only). Managed and normalised by the UI
	// (progressAutoHideCore.js); a stored 0 / missing key means the default 8.
	ProgressAutoHideSec int `json:"progress_auto_hide_sec"`
	// DailyUploadSoftLimitGB (WP4): per Google account, the GiB uploaded or
	// copied to Drive in a rolling 24 h window after which Drive jobs pause
	// (PAUSED_QUOTA) instead of running into Google's daily limit. Absent or
	// negative = DefaultDailyUploadSoftLimitGB, 0 = off. config.json only
	// (no UI control); kept across UI saves by KeepBackendOnlySettings.
	// Google's real limit is not hard-coded (plan §9: unverified).
	DailyUploadSoftLimitGB *int `json:"daily_upload_soft_limit_gb,omitempty"`
	// StorageSpaceGuard (WP4 review): the in-job free space guard and the
	// pre-flight storage check (default ON; absent/null = on). Turn it off
	// when about.storageQuota does not reflect the target (e.g. unusual
	// workspace storage). config.json only; kept by KeepBackendOnlySettings.
	StorageSpaceGuard *bool `json:"storage_space_guard,omitempty"`
	// StrictIdempotentCreate (WP6): create Drive files/folders and server-side
	// copies with pre-generated IDs, never re-send an ID-less create after an
	// uncertain failure, and share one folder resolver per account between
	// the upload tab and NCommander (no duplicate items). Default ON
	// (absent/null = on); false restores the pre-WP6 behaviour exactly.
	// config.json only (no UI control); kept by KeepBackendOnlySettings.
	StrictIdempotentCreate *bool `json:"strict_idempotent_create,omitempty"`
	// APIMaxRetries (WP9): how many times one Google API request is retried
	// after a transient error (5xx, 429/403 rate limit, network). Absent,
	// null or negative = DefaultAPIMaxRetries; clamped to
	// [MinAPIMaxRetries, MaxAPIMaxRetries]; read it with APIMaxRetriesValue.
	// config.json only (advanced, no UI); kept by KeepBackendOnlySettings.
	APIMaxRetries *int `json:"api_max_retries,omitempty"`
	// APIMaxBackoffSeconds (WP9): upper bound of the exponential backoff
	// between two retries (a server Retry-After has its own 5 min cap).
	// Absent, null or <= 0 = DefaultAPIMaxBackoffSeconds; clamped to
	// [MinAPIMaxBackoffSeconds, MaxAPIMaxBackoffSeconds]; read it with
	// APIMaxBackoffSecondsValue. config.json only; kept by
	// KeepBackendOnlySettings.
	APIMaxBackoffSeconds *int `json:"api_max_backoff_seconds,omitempty"`
	// NCShare network, DDNS, UPnP, Cloudflare & Tailscale Funnel settings.
	NCSharePublicHost       string              `json:"ncshare_public_host,omitempty"`
	NCShareFixedPort        *int                `json:"ncshare_fixed_port,omitempty"`
	NCShareIncludePublicIP  *bool               `json:"ncshare_include_public_ip,omitempty"`
	NCShareEnableUPnP       *bool               `json:"ncshare_enable_upnp,omitempty"`
	NCShareCloudflareToken  string              `json:"ncshare_cloudflare_token,omitempty"`
	NCShareTunnelProvider   string              `json:"ncshare_tunnel_provider,omitempty"`
	NCShareTailscaleAuthKey string              `json:"ncshare_tailscale_auth_key,omitempty"`
	NCShareDomainName       string              `json:"ncshare_domain_name,omitempty"`
	ShareService            *ShareServiceConfig `json:"share_service,omitempty"`
	CloudRelay              *CloudRelayConfig   `json:"cloud_relay,omitempty"`
}

// Cloud relay provider identifiers.
const (
	CloudRelayProviderRcloneDaemon = "rclone_daemon"
	CloudRelayProviderRelayServer  = "relay_server"
	CloudRelayProviderCloudRunJobs = "cloud_run_jobs"

	DefaultCloudRelayMaxConcurrent = 2
	MinCloudRelayMaxConcurrent     = 1
	MaxCloudRelayMaxConcurrent     = 8
)

// CloudRelayConfig holds settings for remote-to-remote cloud relay transfers
// (e.g. FTP/SFTP <-> Google Drive via an rclone RC daemon, 24/7 gdrivetools-relay server,
// or future Cloud Run Jobs).
type CloudRelayConfig struct {
	Enabled                bool   `json:"enabled"`
	Provider               string `json:"provider"` // "rclone_daemon", "relay_server", "cloud_run_jobs"
	EndpointURL            string `json:"endpoint_url,omitempty"`
	Username               string `json:"username,omitempty"`
	Password               string `json:"password,omitempty"`
	PasswordSet            bool   `json:"password_set,omitempty"`
	ClearPassword          bool   `json:"clear_password,omitempty"`
	CACertPEM              string `json:"ca_cert_pem,omitempty"` // accepts Base64-encoded PEM or raw PEM
	MaxConcurrentTransfers int    `json:"max_concurrent_transfers"`
	FTPSAllowSelfSigned    bool   `json:"ftps_allow_self_signed"`

	// 24/7 Relay Server (multi-client + supervisor) settings
	ClientID             string `json:"client_id,omitempty"`
	ClientName           string `json:"client_name,omitempty"`
	SupervisorToken      string `json:"supervisor_token,omitempty"`
	SupervisorActive     bool   `json:"supervisor_active,omitempty"`
	// SupervisorRemember: true = token persists across restarts (30 days); false = session-only,
	// cleared on app startup/shutdown.
	SupervisorRemember   bool   `json:"supervisor_remember,omitempty"`
	ClearSupervisorToken bool   `json:"clear_supervisor_token,omitempty"`
	LastRelayEventSeq    int64  `json:"last_relay_event_seq,omitempty"`
}

// DefaultCloudRelayConfig returns safe defaults tuned for an e2-micro (1 GB RAM) relay.
func DefaultCloudRelayConfig() *CloudRelayConfig {
	return &CloudRelayConfig{
		Enabled:                false,
		Provider:               CloudRelayProviderRcloneDaemon,
		MaxConcurrentTransfers: DefaultCloudRelayMaxConcurrent,
		FTPSAllowSelfSigned:    false,
	}
}

// Clone returns a copy of CloudRelayConfig.
func (c *CloudRelayConfig) Clone() *CloudRelayConfig {
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}

// DecryptPassword decrypts the stored relay password if encrypted.
func (c *CloudRelayConfig) DecryptPassword() (string, error) {
	if c == nil || strings.TrimSpace(c.Password) == "" {
		return "", nil
	}
	return DecryptPassword(c.Password)
}

// DecryptSupervisorToken decrypts the stored supervisor session token if present.
func (c *CloudRelayConfig) DecryptSupervisorToken() (string, error) {
	if c == nil || strings.TrimSpace(c.SupervisorToken) == "" {
		return "", nil
	}
	return DecryptPassword(c.SupervisorToken)
}

// SanitizeForUI removes encrypted/plaintext secrets before sending config to the frontend.
func (c *CloudRelayConfig) SanitizeForUI() {
	if c == nil {
		return
	}
	c.PasswordSet = strings.TrimSpace(c.Password) != ""
	c.Password = ""
	c.ClearPassword = false
	c.SupervisorActive = strings.TrimSpace(c.SupervisorToken) != ""
	c.SupervisorToken = ""
	c.ClearSupervisorToken = false
}

// CloudRelayConfigValue returns a normalized copy of AppConfig.CloudRelay.
func (c *AppConfig) CloudRelayConfigValue() CloudRelayConfig {
	if c == nil || c.CloudRelay == nil {
		return *DefaultCloudRelayConfig()
	}
	cp := c.CloudRelay.Clone()
	NormalizeCloudRelayConfig(cp)
	return *cp
}

// NormalizeCloudRelayConfig normalizes and clamps CloudRelayConfig fields in place.
func NormalizeCloudRelayConfig(c *CloudRelayConfig) {
	if c == nil {
		return
	}
	switch strings.ToLower(strings.TrimSpace(c.Provider)) {
	case CloudRelayProviderRelayServer:
		c.Provider = CloudRelayProviderRelayServer
	case CloudRelayProviderCloudRunJobs:
		c.Provider = CloudRelayProviderCloudRunJobs
	default:
		c.Provider = CloudRelayProviderRcloneDaemon
	}
	c.EndpointURL = strings.TrimRight(strings.TrimSpace(c.EndpointURL), "/")
	c.Username = strings.TrimSpace(c.Username)
	c.CACertPEM = strings.TrimSpace(c.CACertPEM)
	c.ClientID = strings.TrimSpace(c.ClientID)
	c.ClientName = strings.TrimSpace(c.ClientName)
	if c.LastRelayEventSeq < 0 {
		c.LastRelayEventSeq = 0
	}
	c.MaxConcurrentTransfers = clampInt(c.MaxConcurrentTransfers, MinCloudRelayMaxConcurrent, MaxCloudRelayMaxConcurrent, DefaultCloudRelayMaxConcurrent)
}

// ShareServiceConfig holds settings for the 24/7 background NCShare daemon,
// dedicated service logging, security hardening, and SMTP reporting.
type ShareServiceConfig struct {
	// Lifecycle
	Enabled            bool `json:"enabled"`
	AutoStartOnBoot    bool `json:"auto_start_on_boot"`
	AutoRestartOnCrash bool `json:"auto_restart_on_crash"`
	RestartDelaySec    int  `json:"restart_delay_sec"`
	GracefulDrainSec   int  `json:"graceful_drain_sec"`
	IPCPort            int  `json:"ipc_port,omitempty"`

	// Security & Reliability
	RateLimitPerMin     int      `json:"rate_limit_per_min"`
	BruteForceThreshold int      `json:"brute_force_threshold"`
	BruteForceBanMin    int      `json:"brute_force_ban_min"`
	IPAllowlist         []string `json:"ip_allowlist,omitempty"`
	IPBlocklist         []string `json:"ip_blocklist,omitempty"`
	TunnelWatchdogSec   int      `json:"tunnel_watchdog_sec"`

	// Dedicated Service Logging
	LogLevel         string `json:"log_level"`
	LogRetentionDays int    `json:"log_retention_days"`
	LogMaxSizeMB     int    `json:"log_max_size_mb"`

	// Email Reporting (SMTP)
	MailEnabled             bool   `json:"mail_enabled"`
	SMTPHost                string `json:"smtp_host,omitempty"`
	SMTPPort                int    `json:"smtp_port"`
	SMTPSecurity            string `json:"smtp_security"` // "starttls", "tls", "none"
	SMTPUsername            string `json:"smtp_username,omitempty"`
	SMTPPassword            string `json:"smtp_password,omitempty"`
	SMTPPasswordSet         bool   `json:"smtp_password_set,omitempty"`
	ClearSMTPPassword       bool   `json:"clear_smtp_password,omitempty"`
	MailFrom                string `json:"mail_from,omitempty"`
	MailRecipients          string `json:"mail_recipients,omitempty"`
	ReportSchedule          string `json:"report_schedule"` // "off", "daily", "weekly", "interval"
	ReportTimeHHMM          string `json:"report_time_hhmm"`
	ReportWeekday           int    `json:"report_weekday"` // 0=Sun..6=Sat
	ReportIntervalHours     int    `json:"report_interval_hours"`
	AttachLogFile           bool   `json:"attach_log_file"`
	AttachLogMaxKB          int    `json:"attach_log_max_kb"`
	AlertOnSecurity         bool   `json:"alert_on_security"`
	AlertOnServiceLifecycle bool   `json:"alert_on_service_lifecycle"`
	AlertOnTunnelDrop       bool   `json:"alert_on_tunnel_drop"`
	AlertOnShareExhausted   bool   `json:"alert_on_share_exhausted"`
	AlertCooldownMin        int    `json:"alert_cooldown_min"`
}

// DefaultShareServiceConfig returns industry-standard defaults for the background share service.
func DefaultShareServiceConfig() *ShareServiceConfig {
	return &ShareServiceConfig{
		AutoRestartOnCrash:      true,
		RestartDelaySec:         5,
		GracefulDrainSec:        15,
		RateLimitPerMin:         120,
		BruteForceThreshold:     10,
		BruteForceBanMin:        15,
		IPAllowlist:             []string{},
		IPBlocklist:             []string{},
		TunnelWatchdogSec:       30,
		LogLevel:                "info",
		LogRetentionDays:        30,
		LogMaxSizeMB:            10,
		SMTPPort:                587,
		SMTPSecurity:            "starttls",
		ReportSchedule:          "daily",
		ReportTimeHHMM:          "09:00",
		ReportWeekday:           1,
		ReportIntervalHours:     24,
		AttachLogMaxKB:          2048,
		AlertOnSecurity:         true,
		AlertOnServiceLifecycle: true,
		AlertOnTunnelDrop:       true,
		AlertOnShareExhausted:   true,
		AlertCooldownMin:        15,
	}
}

// Clone returns a deep copy of ShareServiceConfig.
func (s *ShareServiceConfig) Clone() *ShareServiceConfig {
	if s == nil {
		return nil
	}
	cp := *s
	if s.IPAllowlist != nil {
		cp.IPAllowlist = append([]string(nil), s.IPAllowlist...)
	}
	if s.IPBlocklist != nil {
		cp.IPBlocklist = append([]string(nil), s.IPBlocklist...)
	}
	return &cp
}

// DecryptSMTPPassword decrypts the stored SMTP password if encrypted.
func (s *ShareServiceConfig) DecryptSMTPPassword() (string, error) {
	if s == nil || strings.TrimSpace(s.SMTPPassword) == "" {
		return "", nil
	}
	return DecryptPassword(s.SMTPPassword)
}

// SanitizeForUI removes the encrypted/plaintext SMTP password before sending config to the frontend.
func (s *ShareServiceConfig) SanitizeForUI() {
	if s == nil {
		return
	}
	s.SMTPPasswordSet = strings.TrimSpace(s.SMTPPassword) != ""
	s.SMTPPassword = ""
	s.ClearSMTPPassword = false
}

// ShareServiceConfigValue returns a normalized copy of AppConfig.ShareService.
func (c *AppConfig) ShareServiceConfigValue() ShareServiceConfig {
	if c == nil || c.ShareService == nil {
		return *DefaultShareServiceConfig()
	}
	cp := c.ShareService.Clone()
	NormalizeShareServiceConfig(cp)
	return *cp
}

func clampInt(v, minV, maxV, def int) int {
	if v == 0 {
		return def
	}
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

func cleanStringList(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]bool)
	for _, raw := range items {
		t := strings.TrimSpace(raw)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

// NormalizeShareServiceConfig normalizes and clamps ShareServiceConfig fields in place.
func NormalizeShareServiceConfig(s *ShareServiceConfig) {
	if s == nil {
		return
	}
	s.RestartDelaySec = clampInt(s.RestartDelaySec, 1, 300, 5)
	s.GracefulDrainSec = clampInt(s.GracefulDrainSec, 2, 120, 15)
	if s.IPCPort < 0 || s.IPCPort > 65535 {
		s.IPCPort = 0
	}
	if s.RateLimitPerMin < 0 {
		s.RateLimitPerMin = 0
	} else if s.RateLimitPerMin > 10000 {
		s.RateLimitPerMin = 10000
	}
	s.BruteForceThreshold = clampInt(s.BruteForceThreshold, 3, 100, 10)
	s.BruteForceBanMin = clampInt(s.BruteForceBanMin, 1, 1440, 15)
	s.IPAllowlist = cleanStringList(s.IPAllowlist)
	s.IPBlocklist = cleanStringList(s.IPBlocklist)
	s.TunnelWatchdogSec = clampInt(s.TunnelWatchdogSec, 10, 600, 30)

	if strings.EqualFold(strings.TrimSpace(s.LogLevel), "debug") {
		s.LogLevel = "debug"
	} else {
		s.LogLevel = "info"
	}
	s.LogRetentionDays = clampInt(s.LogRetentionDays, 1, 365, 30)
	s.LogMaxSizeMB = clampInt(s.LogMaxSizeMB, 1, 200, 10)

	s.SMTPHost = strings.TrimSpace(s.SMTPHost)
	s.SMTPPort = clampInt(s.SMTPPort, 1, 65535, 587)
	switch strings.ToLower(strings.TrimSpace(s.SMTPSecurity)) {
	case "tls":
		s.SMTPSecurity = "tls"
	case "none":
		s.SMTPSecurity = "none"
	default:
		s.SMTPSecurity = "starttls"
	}
	s.SMTPUsername = strings.TrimSpace(s.SMTPUsername)
	s.MailFrom = strings.TrimSpace(s.MailFrom)
	s.MailRecipients = strings.TrimSpace(s.MailRecipients)

	switch strings.ToLower(strings.TrimSpace(s.ReportSchedule)) {
	case "off":
		s.ReportSchedule = "off"
	case "weekly":
		s.ReportSchedule = "weekly"
	case "interval":
		s.ReportSchedule = "interval"
	default:
		s.ReportSchedule = "daily"
	}
	s.ReportTimeHHMM = strings.TrimSpace(s.ReportTimeHHMM)
	if len(s.ReportTimeHHMM) != 5 || s.ReportTimeHHMM[2] != ':' {
		s.ReportTimeHHMM = "09:00"
	}
	if s.ReportWeekday < 0 || s.ReportWeekday > 6 {
		s.ReportWeekday = 1
	}
	s.ReportIntervalHours = clampInt(s.ReportIntervalHours, 1, 168, 24)
	s.AttachLogMaxKB = clampInt(s.AttachLogMaxKB, 64, 10240, 2048)
	s.AlertCooldownMin = clampInt(s.AlertCooldownMin, 1, 1440, 15)
}

// Tunnel provider preference modes for NCShare cloud reachability.
const (
	NCShareTunnelProviderAuto       = "auto"
	NCShareTunnelProviderTailscale  = "tailscale"
	NCShareTunnelProviderCloudflare = "cloudflare"
	NCShareTunnelProviderBoth       = "both"
)

// DefaultNCShareFixedPort is the default listening port for NCShare (0 = dynamic OS port).
const DefaultNCShareFixedPort = 49821

// WP9 retry limits (same values as gdrive.DefaultAPIMaxRetries etc.; this
// package does not import gdrive).
const (
	DefaultAPIMaxRetries        = 5
	MinAPIMaxRetries            = 0
	MaxAPIMaxRetries            = 10
	DefaultAPIMaxBackoffSeconds = 32
	MinAPIMaxBackoffSeconds     = 1
	MaxAPIMaxBackoffSeconds     = 300
)

// APIMaxRetriesValue returns the api_max_retries setting, defaulted and
// clamped.
func (c *AppConfig) APIMaxRetriesValue() int {
	if c == nil || c.APIMaxRetries == nil || *c.APIMaxRetries < MinAPIMaxRetries {
		return DefaultAPIMaxRetries
	}
	if *c.APIMaxRetries > MaxAPIMaxRetries {
		return MaxAPIMaxRetries
	}
	return *c.APIMaxRetries
}

// APIMaxBackoffSecondsValue returns the api_max_backoff_seconds setting,
// defaulted and clamped.
func (c *AppConfig) APIMaxBackoffSecondsValue() int {
	if c == nil || c.APIMaxBackoffSeconds == nil || *c.APIMaxBackoffSeconds <= 0 {
		return DefaultAPIMaxBackoffSeconds
	}
	v := *c.APIMaxBackoffSeconds
	if v < MinAPIMaxBackoffSeconds {
		v = MinAPIMaxBackoffSeconds
	}
	if v > MaxAPIMaxBackoffSeconds {
		v = MaxAPIMaxBackoffSeconds
	}
	return v
}

// StrictIdempotentCreateEnabled reports the strict_idempotent_create setting
// (default on).
func (c *AppConfig) StrictIdempotentCreateEnabled() bool {
	return c == nil || c.StrictIdempotentCreate == nil || *c.StrictIdempotentCreate
}

// StorageSpaceGuardEnabled reports the storage_space_guard setting (default on).
func (c *AppConfig) StorageSpaceGuardEnabled() bool {
	return c == nil || c.StorageSpaceGuard == nil || *c.StorageSpaceGuard
}

// DefaultDailyUploadSoftLimitGB is the default daily soft limit (WP4).
const DefaultDailyUploadSoftLimitGB = 700

// DailyUploadSoftLimitBytes returns the daily soft limit in bytes (0 = off).
func (c *AppConfig) DailyUploadSoftLimitBytes() int64 {
	gb := DefaultDailyUploadSoftLimitGB
	if c != nil && c.DailyUploadSoftLimitGB != nil && *c.DailyUploadSoftLimitGB >= 0 {
		gb = *c.DailyUploadSoftLimitGB
	}
	return int64(gb) << 30
}

// Concurrency modes (same values as gdrive.ConcurrencyMode*; this package
// does not import gdrive).
const (
	ConcurrencyModeFixed = "fixed"
	ConcurrencyModeAuto  = "auto"
)

// NormalizeConcurrencyMode maps any value but "auto" (case-insensitive) to
// "fixed".
func NormalizeConcurrencyMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), ConcurrencyModeAuto) {
		return ConcurrencyModeAuto
	}
	return ConcurrencyModeFixed
}

// CleanupEmptyCreatedDirsEnabled reports the WP7 orphan folder cleanup
// setting; absent (nil) means the default, ON.
func (c *AppConfig) CleanupEmptyCreatedDirsEnabled() bool {
	return c == nil || c.CleanupEmptyCreatedDirs == nil || *c.CleanupEmptyCreatedDirs
}

// NCShareFixedPortValue returns the configured fixed port, defaulting to
// DefaultNCShareFixedPort when unset.
func (c *AppConfig) NCShareFixedPortValue() int {
	if c == nil || c.NCShareFixedPort == nil {
		return DefaultNCShareFixedPort
	}
	if *c.NCShareFixedPort < 0 || *c.NCShareFixedPort > 65535 {
		return 0
	}
	return *c.NCShareFixedPort
}

// NCShareIncludePublicIPEnabled reports whether NCShare should auto-detect
// and include the external (WAN) IP in generated magnet endpoints.
// Absent (nil) or JSON null means the default, ON.
func (c *AppConfig) NCShareIncludePublicIPEnabled() bool {
	return c == nil || c.NCShareIncludePublicIP == nil || *c.NCShareIncludePublicIP
}

// NCShareEnableUPnPEnabled reports whether automatic UPnP port forwarding
// is enabled. Absent (nil) or JSON null means the default, ON.
func (c *AppConfig) NCShareEnableUPnPEnabled() bool {
	return c == nil || c.NCShareEnableUPnP == nil || *c.NCShareEnableUPnP
}

// NormalizeNCShareTunnelProvider maps any valid mode ("tailscale", "cloudflare",
// "both") case-insensitively and defaults anything else to "auto".
func NormalizeNCShareTunnelProvider(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case NCShareTunnelProviderTailscale:
		return NCShareTunnelProviderTailscale
	case NCShareTunnelProviderCloudflare:
		return NCShareTunnelProviderCloudflare
	case NCShareTunnelProviderBoth:
		return NCShareTunnelProviderBoth
	default:
		return NCShareTunnelProviderAuto
	}
}

// NCShareTunnelProviderValue returns the normalized NCShare tunnel provider mode,
// defaulting to NCShareTunnelProviderAuto ("auto") when unset.
func (c *AppConfig) NCShareTunnelProviderValue() string {
	if c == nil {
		return NCShareTunnelProviderAuto
	}
	return NormalizeNCShareTunnelProvider(c.NCShareTunnelProvider)
}

// NormalizeConfig normalizes user-editable and defaulted config fields in
// place. Must be called AFTER KeepBackendOnlySettings merges onDisk values so
// an omitted (nil) NCShareIncludePublicIP is not defaulted before onDisk is
// read.
func NormalizeConfig(cfg *AppConfig) {
	if cfg == nil {
		return
	}
	cfg.ConcurrencyMode = NormalizeConcurrencyMode(cfg.ConcurrencyMode)
	cfg.NCSharePublicHost = strings.TrimSpace(cfg.NCSharePublicHost)
	cfg.NCShareCloudflareToken = strings.TrimSpace(cfg.NCShareCloudflareToken)
	cfg.NCShareTunnelProvider = NormalizeNCShareTunnelProvider(cfg.NCShareTunnelProvider)
	cfg.NCShareTailscaleAuthKey = strings.TrimSpace(cfg.NCShareTailscaleAuthKey)
	cfg.NCShareDomainName = strings.TrimSpace(cfg.NCShareDomainName)
	if cfg.NCShareFixedPort == nil {
		defPort := DefaultNCShareFixedPort
		cfg.NCShareFixedPort = &defPort
	} else if *cfg.NCShareFixedPort < 0 || *cfg.NCShareFixedPort > 65535 {
		zero := 0
		cfg.NCShareFixedPort = &zero
	}
	if cfg.NCShareIncludePublicIP == nil {
		cfg.NCShareIncludePublicIP = boolPtr(true)
	}
	if cfg.NCShareEnableUPnP == nil {
		cfg.NCShareEnableUPnP = boolPtr(true)
	}
	if cfg.ShareService == nil {
		cfg.ShareService = DefaultShareServiceConfig()
	} else {
		NormalizeShareServiceConfig(cfg.ShareService)
	}
	if cfg.CloudRelay == nil {
		cfg.CloudRelay = DefaultCloudRelayConfig()
	} else {
		NormalizeCloudRelayConfig(cfg.CloudRelay)
	}
}

// KeepBackendOnlySettings copies settings that the frontend does not manage
// (it builds its config object from scratch, so such fields arrive absent)
// from onDisk into cfg when cfg does not carry them: cleanup_empty_created_dirs
// (WP7), daily_upload_soft_limit_gb and storage_space_guard (WP4),
// strict_idempotent_create (WP6), api_max_retries and api_max_backoff_seconds
// (WP9), and ncshare_include_public_ip. It also keeps a stored
// concurrency_mode (WP3) when the payload has none (the current UI always
// sends it; an older frontend does not), and normalizes the result. Without
// this every auto-save from the UI would drop a value the user set in
// config.json.
func KeepBackendOnlySettings(cfg *AppConfig, onDisk *AppConfig) {
	if cfg == nil {
		return
	}
	if cfg.CleanupEmptyCreatedDirs == nil {
		v := onDisk.CleanupEmptyCreatedDirsEnabled()
		cfg.CleanupEmptyCreatedDirs = &v
	}
	if strings.TrimSpace(cfg.ConcurrencyMode) == "" && onDisk != nil {
		cfg.ConcurrencyMode = onDisk.ConcurrencyMode
	}
	if cfg.StorageSpaceGuard == nil && onDisk != nil && onDisk.StorageSpaceGuard != nil {
		v := *onDisk.StorageSpaceGuard
		cfg.StorageSpaceGuard = &v
	}
	if cfg.DailyUploadSoftLimitGB == nil && onDisk != nil && onDisk.DailyUploadSoftLimitGB != nil {
		v := *onDisk.DailyUploadSoftLimitGB
		cfg.DailyUploadSoftLimitGB = &v
	}
	if cfg.StrictIdempotentCreate == nil && onDisk != nil && onDisk.StrictIdempotentCreate != nil {
		v := *onDisk.StrictIdempotentCreate
		cfg.StrictIdempotentCreate = &v
	}
	if cfg.APIMaxRetries == nil && onDisk != nil && onDisk.APIMaxRetries != nil {
		v := *onDisk.APIMaxRetries
		cfg.APIMaxRetries = &v
	}
	if cfg.APIMaxBackoffSeconds == nil && onDisk != nil && onDisk.APIMaxBackoffSeconds != nil {
		v := *onDisk.APIMaxBackoffSeconds
		cfg.APIMaxBackoffSeconds = &v
	}
	if cfg.NCShareFixedPort == nil && onDisk != nil && onDisk.NCShareFixedPort != nil {
		v := *onDisk.NCShareFixedPort
		cfg.NCShareFixedPort = &v
	}
	if cfg.NCShareIncludePublicIP == nil {
		v := onDisk.NCShareIncludePublicIPEnabled()
		cfg.NCShareIncludePublicIP = &v
	}
	if cfg.NCShareEnableUPnP == nil && onDisk != nil && onDisk.NCShareEnableUPnP != nil {
		v := *onDisk.NCShareEnableUPnP
		cfg.NCShareEnableUPnP = &v
	}
	if strings.TrimSpace(cfg.NCShareTunnelProvider) == "" && onDisk != nil {
		cfg.NCShareTunnelProvider = onDisk.NCShareTunnelProvider
	}
	if strings.TrimSpace(cfg.NCShareDomainName) == "" && onDisk != nil {
		cfg.NCShareDomainName = onDisk.NCShareDomainName
	}
	if cfg.ShareService == nil {
		if onDisk != nil && onDisk.ShareService != nil {
			cfg.ShareService = onDisk.ShareService.Clone()
		}
	} else if cfg.ShareService.ClearSMTPPassword {
		cfg.ShareService.SMTPPassword = ""
		cfg.ShareService.SMTPPasswordSet = false
		cfg.ShareService.ClearSMTPPassword = false
	} else {
		trimmedPwd := strings.TrimSpace(cfg.ShareService.SMTPPassword)
		if (trimmedPwd == "" || trimmedPwd == "********") && onDisk != nil && onDisk.ShareService != nil {
			cfg.ShareService.SMTPPassword = onDisk.ShareService.SMTPPassword
		}
	}
	if cfg.CloudRelay == nil {
		if onDisk != nil && onDisk.CloudRelay != nil {
			cfg.CloudRelay = onDisk.CloudRelay.Clone()
		}
	} else {
		if cfg.CloudRelay.ClearPassword {
			cfg.CloudRelay.Password = ""
			cfg.CloudRelay.PasswordSet = false
			cfg.CloudRelay.ClearPassword = false
		} else {
			trimmedPwd := strings.TrimSpace(cfg.CloudRelay.Password)
			if (trimmedPwd == "" || trimmedPwd == "********") && onDisk != nil && onDisk.CloudRelay != nil {
				cfg.CloudRelay.Password = onDisk.CloudRelay.Password
			}
		}
		if cfg.CloudRelay.ClearSupervisorToken {
			cfg.CloudRelay.SupervisorToken = ""
			cfg.CloudRelay.SupervisorActive = false
			cfg.CloudRelay.SupervisorRemember = false
			cfg.CloudRelay.ClearSupervisorToken = false
		} else {
			trimmedSup := strings.TrimSpace(cfg.CloudRelay.SupervisorToken)
			if trimmedSup == "" && onDisk != nil && onDisk.CloudRelay != nil {
				cfg.CloudRelay.SupervisorToken = onDisk.CloudRelay.SupervisorToken
				cfg.CloudRelay.SupervisorRemember = onDisk.CloudRelay.SupervisorRemember
			}
		}
		if strings.TrimSpace(cfg.CloudRelay.ClientID) == "" && onDisk != nil && onDisk.CloudRelay != nil {
			cfg.CloudRelay.ClientID = onDisk.CloudRelay.ClientID
		}
		if cfg.CloudRelay.LastRelayEventSeq == 0 && onDisk != nil && onDisk.CloudRelay != nil {
			cfg.CloudRelay.LastRelayEventSeq = onDisk.CloudRelay.LastRelayEventSeq
		}
	}
	NormalizeConfig(cfg)
}

const ConfigFileName = "config.json"

func getConfigFilePath() string {
	return appdir.Path(ConfigFileName)
}

func LoadConfig() (*AppConfig, error) {
	return LoadConfigFromPath(getConfigFilePath())
}

func LoadConfigFromPath(configPath string) (*AppConfig, error) {
	cfg := &AppConfig{
		DriveFolderID:              "",
		LocalSyncPath:              "",
		EnableFileLogging:          true,
		UploadTargetDriveID:        "root",
		UploadTargetDriveName:      "Google Drive Kök (root)",
		UploadLocalPaths:           make([]string, 0),
		ActiveTab:                  "ncommander",
		SelectedLanguage:           "tr",
		DownloadConflictMode:       "smart_skip",
		UploadConflictMode:         "smart_skip",
		ConcurrentWorkers:          6,
		MaxSpeedMBps:               0,
		MinimizeToTray:             true,
		EnableNotifications:        true,
		LogLevel:                   "normal",
		GmailTargetDriveFolderID:   "",
		GmailTargetDriveFolderName: "Gelen Maillerim",
		GmailGroupingType:          "subject_grouped",
		GmailAllowedExtensions:     "doc;docx;txt;pdf;xls;xlsx;jpg;jpeg;png;zip;rar;mp3;mp4;psd;crd;gz;xlsm",
		GmailStartDate:             "",
		GmailEndDate:               "",
		GmailNDaysBefore:           30,
		GmailEmailFilter:           "",
		GmailProcessLabelName:      "Drive'a Kaydedildi",
		CleanupEmptyCreatedDirs:    boolPtr(true),
		ConcurrencyMode:            ConcurrencyModeFixed,
		NCShareIncludePublicIP:     boolPtr(true),
		ShareService:               DefaultShareServiceConfig(),
	}

	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		return cfg, nil
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		return cfg, err
	}

	err = json.Unmarshal(data, cfg)
	if err != nil {
		return cfg, err
	}

	if cfg.UploadLocalPaths == nil {
		cfg.UploadLocalPaths = make([]string, 0)
	}
	if cfg.UploadItemCustomStates == nil {
		cfg.UploadItemCustomStates = make(map[string]map[string]bool)
	}
	if cfg.UploadPathSelections == nil {
		cfg.UploadPathSelections = make(map[string]PathSelectionSummary)
	}
	if cfg.DownloadSelectedTargets == nil {
		cfg.DownloadSelectedTargets = make(map[string]DownloadTargetItem)
	}
	if cfg.RemoteProfiles == nil {
		cfg.RemoteProfiles = make([]RemoteServerProfile, 0)
	}
	if cfg.UploadTargetDriveID == "" {
		cfg.UploadTargetDriveID = "root"
		cfg.UploadTargetDriveName = "Google Drive Kök (root)"
	}
	if cfg.SelectedLanguage == "" {
		cfg.SelectedLanguage = "tr"
	}
	if cfg.DownloadConflictMode == "" {
		cfg.DownloadConflictMode = "smart_skip"
	}
	if cfg.UploadConflictMode == "" {
		cfg.UploadConflictMode = "smart_skip"
	}
	if cfg.ConcurrentWorkers <= 0 {
		cfg.ConcurrentWorkers = 6
	} else if cfg.ConcurrentWorkers > 32 {
		cfg.ConcurrentWorkers = 32
	}
	if cfg.MaxSpeedMBps < 0 {
		cfg.MaxSpeedMBps = 0
	}
	if cfg.CleanupEmptyCreatedDirs == nil { // explicit null
		cfg.CleanupEmptyCreatedDirs = boolPtr(true)
	}
	NormalizeConfig(cfg)

	return cfg, nil
}

func boolPtr(v bool) *bool { return &v }

func SaveConfig(cfg *AppConfig) error {
	return SaveConfigToPath(cfg, getConfigFilePath())
}

func SaveConfigToPath(cfg *AppConfig, configPath string) error {
	if cfg != nil {
		normalized := *cfg
		if cfg.ShareService != nil {
			svcCopy := cfg.ShareService.Clone()
			if svcCopy.ClearSMTPPassword {
				svcCopy.SMTPPassword = ""
			} else if strings.TrimSpace(svcCopy.SMTPPassword) != "" && !strings.HasPrefix(svcCopy.SMTPPassword, EncryptedPrefix) {
				enc, err := EncryptPassword(svcCopy.SMTPPassword)
				if err != nil {
					return err
				}
				svcCopy.SMTPPassword = enc
			}
			svcCopy.ClearSMTPPassword = false
			svcCopy.SMTPPasswordSet = false
			normalized.ShareService = svcCopy
		}
		if cfg.CloudRelay != nil {
			relayCopy := cfg.CloudRelay.Clone()
			if relayCopy.ClearPassword {
				relayCopy.Password = ""
			} else if strings.TrimSpace(relayCopy.Password) != "" && !strings.HasPrefix(relayCopy.Password, EncryptedPrefix) {
				enc, err := EncryptPassword(relayCopy.Password)
				if err != nil {
					return err
				}
				relayCopy.Password = enc
			}
			if relayCopy.ClearSupervisorToken {
				relayCopy.SupervisorToken = ""
			} else if strings.TrimSpace(relayCopy.SupervisorToken) != "" && !strings.HasPrefix(relayCopy.SupervisorToken, EncryptedPrefix) {
				enc, err := EncryptPassword(relayCopy.SupervisorToken)
				if err != nil {
					return err
				}
				relayCopy.SupervisorToken = enc
			}
			relayCopy.ClearPassword = false
			relayCopy.PasswordSet = false
			relayCopy.ClearSupervisorToken = false
			relayCopy.SupervisorActive = false
			normalized.CloudRelay = relayCopy
		}
		NormalizeConfig(&normalized)
		cfg = &normalized
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}

	dir := filepath.Dir(configPath)
	if dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0755)
	}

	return fsutil.WriteFileAtomic(configPath, data, 0600)
}
