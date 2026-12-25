package shareservice

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/fsutil"
)

const (
	IPCTokenFileName   = ".service_ipc_token"
	IPCSocketFileName  = "service.sock"
	IPCEndpointFile    = "service_ipc.json"
	WindowsServiceName = "GDriveToolsShareService"
	LinuxUnitName      = "gdrivetools-share.service"
)

// StatusInfo combines OS service manager status with live daemon telemetry.
type StatusInfo struct {
	Installed          bool       `json:"installed"`
	Running            bool       `json:"running"`
	IPCConnected       bool       `json:"ipc_connected"`
	AutoStartEnabled   bool       `json:"auto_start_enabled"`
	OSServiceType      string     `json:"os_service_type"` // "systemd-user", "systemd-system", "windows-scm", "unsupported"
	BinaryAvailable    bool       `json:"binary_available"`
	BinaryPath         string     `json:"binary_path,omitempty"`
	DataDir            string     `json:"data_dir"`
	PID                int        `json:"pid,omitempty"`
	Version            string     `json:"version,omitempty"`
	StartedAt          *time.Time `json:"started_at,omitempty"`
	UptimeSec          int64      `json:"uptime_sec,omitempty"`
	ActiveShares       int        `json:"active_shares"`
	ActiveWebLinks     int        `json:"active_weblinks"`
	ActiveMagnetShares int        `json:"active_magnet_shares"`
	ActiveGuests       int        `json:"active_guests"`
	ActiveTransfers    int        `json:"active_transfers"`
	ListeningPort      int        `json:"listening_port,omitempty"`
	QuickTunnelWarning bool       `json:"quick_tunnel_warning"`
	BannedIPsCount     int        `json:"banned_ips_count"`
	LastReportAt       *time.Time `json:"last_report_at,omitempty"`
	LastReportStatus   string     `json:"last_report_status,omitempty"`
	LastReportError    string     `json:"last_report_error,omitempty"`
	TotalReportsSent   int        `json:"total_reports_sent"`
	TotalAlertsSent    int        `json:"total_alerts_sent"`
	LastError          string     `json:"last_error,omitempty"`
}

// HealthResponse is returned by GET /v1/health.
type HealthResponse struct {
	OK      bool   `json:"ok"`
	PID     int    `json:"pid"`
	Version string `json:"version"`
}

// IPCError is the structured error envelope returned by IPC endpoints.
type IPCError struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}

// SSEEvent wraps live server-sent events pushed from daemon to GUI.
type SSEEvent struct {
	Type string          `json:"type"` // "nc:share-activity", "nc:shares-changed", "service:status-changed"
	Data json.RawMessage `json:"data"`
}

// TailscaleLoginRequest is the body of POST /v1/tailscale/login.
type TailscaleLoginRequest struct {
	AuthKey string `json:"auth_key"`
}

// TailscaleActionResponse answers a login or Funnel call. OpenURL is the page
// the caller's desktop has to show: the service has none.
type TailscaleActionResponse struct {
	Result  string `json:"result"`
	OpenURL string `json:"open_url,omitempty"`
}

// windowsIPCEndpoint stores the active loopback port for Windows IPC discovery.
type windowsIPCEndpoint struct {
	Addr string `json:"addr"`
	PID  int    `json:"pid"`
}

func ipcTokenPath(dataDir string) string {
	if strings.TrimSpace(dataDir) == "" {
		return appdir.Path(IPCTokenFileName)
	}
	return filepath.Join(dataDir, IPCTokenFileName)
}

func ipcSocketPath(dataDir string) string {
	if strings.TrimSpace(dataDir) == "" {
		return appdir.Path(IPCSocketFileName)
	}
	return filepath.Join(dataDir, IPCSocketFileName)
}

func ipcEndpointPath(dataDir string) string {
	if strings.TrimSpace(dataDir) == "" {
		return appdir.Path(IPCEndpointFile)
	}
	return filepath.Join(dataDir, IPCEndpointFile)
}

// LoadOrCreateIPCToken loads the 256-bit IPC bearer token or atomically generates one (0600).
func LoadOrCreateIPCToken(dataDir string) (string, error) {
	p := ipcTokenPath(dataDir)
	if data, err := os.ReadFile(p); err == nil {
		tok := strings.TrimSpace(string(data))
		if len(tok) >= 32 {
			return tok, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(buf)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", err
	}
	if err := fsutil.WriteFileAtomic(p, []byte(tok+"\n"), 0o600); err != nil {
		return "", err
	}
	return tok, nil
}

// ReadIPCToken reads an existing IPC token from disk.
func ReadIPCToken(dataDir string) (string, error) {
	p := ipcTokenPath(dataDir)
	data, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	tok := strings.TrimSpace(string(data))
	if tok == "" {
		return "", os.ErrNotExist
	}
	return tok, nil
}
