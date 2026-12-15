package ncommander

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// ---------------------------------------------------------
// Permission Mode Constants
// ---------------------------------------------------------

// NCSharePermission defines the permission level of a shared folder.
type NCSharePermission = string

const (
	// NCSharePermRO allows read-only operations (List, Stat, Exists, Download, GetContent).
	NCSharePermRO = "ro"

	// NCSharePermDrop allows downloading and uploading new files/directories.
	// Overwriting existing files, renaming, or deleting is strictly forbidden.
	NCSharePermDrop = "drop"

	// NCSharePermRW grants full read and write operations matching local disk.
	NCSharePermRW = "rw"
)

// IsValidPermission verifies if the given permission string is supported.
func IsValidPermission(perm string) bool {
	return perm == NCSharePermRO || perm == NCSharePermDrop || perm == NCSharePermRW
}

// IsValidSharePerm is a compatibility alias for IsValidPermission.
func IsValidSharePerm(perm string) bool {
	return IsValidPermission(perm)
}

// ---------------------------------------------------------
// Magnet URI Protocol Constants
// ---------------------------------------------------------

const (
	// NCShareMagnetPrefix is the canonical URI scheme and version prefix.
	NCShareMagnetPrefix = "ncshare://v1/"

	// NCShareProtocolVersion is the current magnet schema version integer.
	NCShareProtocolVersion = 1

	// NCShareKindMagnet identifies NCommander-to-NCommander folder magnet shares.
	NCShareKindMagnet = "magnet"

	// NCShareKindWebLink identifies browser-accessible file or folder download links.
	NCShareKindWebLink = "weblink"

	// DefaultWebLinkExpiresMin is the default 24-hour expiration for Web Links.
	DefaultWebLinkExpiresMin = 24 * 60

	// DefaultWebLinkMaxDownloads is the default 4-download limit for Web Links.
	DefaultWebLinkMaxDownloads = 4

	// DefaultWebLinkSessionPassTTL is the duration a single browser session can download multiple files from a folder Web Link on 1 credit.
	DefaultWebLinkSessionPassTTL = 2 * time.Hour

	// MaxWebLinkArchiveEntries caps persisted Web Link archive entries (newest first).
	MaxWebLinkArchiveEntries = 200

	// Web Link archive reasons.
	NCWebLinkArchiveReasonExpired      = "expired"
	NCWebLinkArchiveReasonLimitReached = "limit_reached"
	NCWebLinkArchiveReasonStopped      = "stopped"
)

// ---------------------------------------------------------
// Activity Log Constants
// ---------------------------------------------------------

const (
	NCShareActionConnect    = "connect"
	NCShareActionDisconnect = "disconnect"
	NCShareActionBrowse     = "browse"
	NCShareActionDownload   = "download"
	NCShareActionUpload     = "upload"
	NCShareActionDelete     = "delete"
	NCShareActionMkdir      = "mkdir"
	NCShareActionRename     = "rename"
)

const (
	NCShareStatusStarted   = "started"
	NCShareStatusProgress  = "progress"
	NCShareStatusCompleted = "completed"
	NCShareStatusFailed    = "failed"
	NCShareStatusBlocked   = "blocked"
)

// ---------------------------------------------------------
// Standard HTTP Headers & Error Codes
// ---------------------------------------------------------

const (
	HeaderNCShareAuthorization = "Authorization"
	HeaderNCShareClientID      = "X-NCShare-Client-ID"
	HeaderNCShareScanID        = "X-NCShare-Scan-ID"
	HeaderNCShareClientName    = "X-NCShare-Client-Name"
	HeaderNCSharePIN           = "X-NCShare-PIN"
	HeaderNCShareModTime       = "X-NCShare-ModTime"
	HeaderNCShareOverwrite     = "X-NCShare-Overwrite"
	HeaderNCShareServer        = "X-NCShare-Server"
	HeaderNCSharePermissions   = "X-NCShare-Permissions"
	HeaderNCShareServerTime    = "X-NCShare-Server-Time"
)

const (
	NCShareErrUnauthorized          = "UNAUTHORIZED"
	NCShareErrInvalidPIN            = "INVALID_PIN"
	NCShareErrPINLocked             = "PIN_LOCKED"
	NCShareErrSessionRevoked        = "SESSION_REVOKED"
	NCShareErrShareExpired          = "SHARE_EXPIRED"
	NCShareErrPathTraversalDetected = "PATH_TRAVERSAL_DETECTED"
	NCShareErrPermissionDenied      = "PERMISSION_DENIED"
	NCShareErrNotFound              = "NOT_FOUND"
	NCShareErrConflictExists        = "CONFLICT_EXISTS"
	NCShareErrDirectoryNotEmpty     = "DIRECTORY_NOT_EMPTY"
	NCShareErrPayloadTooLarge       = "PAYLOAD_TOO_LARGE"
	NCShareErrDownloadLimitReached  = "DOWNLOAD_LIMIT_REACHED"
)

// ---------------------------------------------------------
// Sentinel Errors
// ---------------------------------------------------------

var (
	ErrInvalidMagnetScheme    = errors.New("invalid magnet scheme: must start with ncshare://v1/")
	ErrCorruptedMagnetPayload = errors.New("corrupted magnet payload: base64 decode failed")
	ErrInvalidMagnetJSON      = fmt.Errorf("%w: json unmarshal failed", ErrCorruptedMagnetPayload)
	ErrMissingRequiredFields  = errors.New("missing required fields in magnet payload")
	ErrMissingShareID         = fmt.Errorf("%w: missing share ID (sid)", ErrMissingRequiredFields)
	ErrMissingToken           = fmt.Errorf("%w: missing bearer token (tok)", ErrMissingRequiredFields)
	ErrMissingEndpoints       = fmt.Errorf("%w: missing reachability endpoints (ep)", ErrMissingRequiredFields)
	ErrMissingShareName       = fmt.Errorf("%w: missing share name (name)", ErrMissingRequiredFields)
	ErrInvalidPermission      = errors.New("invalid permission mode: must be ro, drop, or rw")
	ErrMagnetExpired          = errors.New("magnet link has expired")

	// Compatibility aliases
	ErrInvalidScheme    = ErrInvalidMagnetScheme
	ErrCorruptedPayload = ErrCorruptedMagnetPayload
)

// ---------------------------------------------------------
// Magnet Link Payload & Preview
// ---------------------------------------------------------

// NCMagnetPayload is the compact JSON payload encoded inside an ncshare://v1/ URI.
type NCMagnetPayload struct {
	ShareID     string   `json:"sid"`
	Token       string   `json:"tok"`
	Fingerprint string   `json:"fp,omitempty"`
	Endpoints   []string `json:"ep"`
	Name        string   `json:"name"`
	HostName    string   `json:"host,omitempty"`
	Permission  string   `json:"perm"`
	PINRequired bool     `json:"pin,omitempty"`
	ExpiresAt   int64    `json:"exp,omitempty"`
	Version     int      `json:"v,omitempty"`
}

// NCShareMagnetPayload is a type alias for NCMagnetPayload.
type NCShareMagnetPayload = NCMagnetPayload

// NCMagnetPreview represents the parsed preview information presented to the user
// in the Remote Connection modal before connecting.
type NCMagnetPreview struct {
	ShareID     string   `json:"share_id"`
	Name        string   `json:"name"`
	HostName    string   `json:"host_name"`
	Permission  string   `json:"permission"`
	Endpoints   []string `json:"endpoints"`
	RequiresPIN bool     `json:"requires_pin"`
	IsExpired   bool     `json:"is_expired"`
	ExpiresAt   int64    `json:"expires_at,omitempty"`
	Alias       string   `json:"alias,omitempty"`
}

// ---------------------------------------------------------
// Share Creation & Update Requests (Wails DTOs)
// ---------------------------------------------------------

// NCShareCreateRequest contains parameters for creating a new local share.
// For ShareKind == "weblink", ExpiresInMin == 0 defaults to 24h (1440m) and < 0 means unlimited;
// MaxDownloads == 0 defaults to 4 and < 0 means unlimited.
type NCShareCreateRequest struct {
	LocalPath    string `json:"local_path"`
	Name         string `json:"name,omitempty"`
	HostName     string `json:"host_name,omitempty"`
	ShareKind    string `json:"share_kind,omitempty"` // "magnet" (default) or "weblink"
	Permission   string `json:"permission"`           // "ro", "drop", "rw"
	EnableTunnel bool   `json:"enable_tunnel"`
	PIN          string `json:"pin,omitempty"`
	Persistent   bool   `json:"persistent"`
	ExpiresInMin int    `json:"expires_in_min,omitempty"`
	MaxDownloads int    `json:"max_downloads,omitempty"`
	MaxUploadMB  int    `json:"max_upload_mb,omitempty"`
}

// NCShareUpdateRequest contains mutable settings for an active share.
type NCShareUpdateRequest struct {
	Permission   string  `json:"permission,omitempty"`
	PIN          *string `json:"pin,omitempty"` // If non-nil and empty string, clears PIN.
	HasPIN       *bool   `json:"has_pin,omitempty"`
	EnableTunnel *bool   `json:"enable_tunnel,omitempty"` // If non-nil, toggles cloud tunnel.
	Persistent   *bool   `json:"persistent,omitempty"`
	MaxUploadMB  *int    `json:"max_upload_mb,omitempty"`
	MaxDownloads *int    `json:"max_downloads,omitempty"`
	ExpiresInMin *int    `json:"expires_in_min,omitempty"`
}

// ---------------------------------------------------------
// Share Information & Status DTOs
// ---------------------------------------------------------

// NCShareInfo represents the authoritative public descriptor of an active or persistent share.
type NCShareInfo struct {
	ShareID         string                   `json:"share_id"`
	LocalPath       string                   `json:"local_path"`
	Name            string                   `json:"name"`
	HostName        string                   `json:"host_name,omitempty"`
	ShareKind       string                   `json:"share_kind,omitempty"`
	IsFile          bool                     `json:"is_file,omitempty"`
	MagnetURI       string                   `json:"magnet_uri"`
	WebURL          string                   `json:"web_url,omitempty"`
	Permission      string                   `json:"permission"`
	ActiveGuests    int                      `json:"active_guests"`
	TunnelActive    bool                     `json:"tunnel_active"`
	TunnelURL       string                   `json:"tunnel_url,omitempty"`
	DirectURL       string                   `json:"direct_url,omitempty"`
	Persistent      bool                     `json:"persistent"`
	HasPIN          bool                     `json:"has_pin"`
	CreatedAt       time.Time                `json:"created_at"`
	ExpiresAt       *time.Time               `json:"expires_at,omitempty"`
	ActivePassUntil *time.Time               `json:"active_pass_until,omitempty"`
	MaxDownloads    int                      `json:"max_downloads,omitempty"`
	DownloadCount   int                      `json:"download_count,omitempty"`
	Downloads       []NCWebLinkDownloadEvent `json:"downloads,omitempty"`
	MaxUploadMB     int                      `json:"max_upload_mb,omitempty"`
}

// NCWebLinkDownloadEvent captures a single browser download event for a Web Link.
type NCWebLinkDownloadEvent struct {
	Timestamp   time.Time `json:"timestamp"`
	RemoteIP    string    `json:"remote_ip"`
	Path        string    `json:"path"`
	Size        int64     `json:"size,omitempty"`
	UserAgent   string    `json:"user_agent,omitempty"`
	SameSession bool      `json:"same_session,omitempty"`
}

// NCWebLinkArchiveEntry represents an expired, exhausted, or manually stopped Web Link.
type NCWebLinkArchiveEntry struct {
	ShareID       string                   `json:"share_id"`
	Token         string                   `json:"token"`
	LocalPath     string                   `json:"local_path"`
	Name          string                   `json:"name"`
	IsFile        bool                     `json:"is_file,omitempty"`
	WebURL        string                   `json:"web_url,omitempty"`
	UseTunnel     bool                     `json:"use_tunnel"`
	PINHash       string                   `json:"pin_hash,omitempty"`
	PINSalt       string                   `json:"pin_salt,omitempty"`
	PINRequired   bool                     `json:"pin_required,omitempty"`
	CreatedAt     time.Time                `json:"created_at"`
	ExpiresAt     *time.Time               `json:"expires_at,omitempty"`
	ArchivedAt    time.Time                `json:"archived_at"`
	ArchiveReason string                   `json:"archive_reason"`
	MaxDownloads  int                      `json:"max_downloads,omitempty"`
	DownloadCount int                      `json:"download_count,omitempty"`
	Downloads     []NCWebLinkDownloadEvent `json:"downloads,omitempty"`
}

// NCWebLinkArchiveFile represents the root JSON schema for appdir.Path("nc_weblink_archive.json").
type NCWebLinkArchiveFile struct {
	Version int                     `json:"version"`
	Entries []NCWebLinkArchiveEntry `json:"entries"`
}

// NCWebLinkExtendRequest updates expiry and/or download limit on an active Web Link.
type NCWebLinkExtendRequest struct {
	AddMinutes            int  `json:"add_minutes,omitempty"`
	SetUnlimitedExpiry    bool `json:"set_unlimited_expiry,omitempty"`
	AddDownloads          int  `json:"add_downloads,omitempty"`
	SetUnlimitedDownloads bool `json:"set_unlimited_downloads,omitempty"`
}

// NCWebLinkDashboard provides both active Web Links and archived Web Links for the tracker modal.
type NCWebLinkDashboard struct {
	Live    []NCShareInfo           `json:"live"`
	Archive []NCWebLinkArchiveEntry `json:"archive"`
}

// NCShareDetailedStatus provides the complete live state of a share for the Live Monitor modal.
type NCShareDetailedStatus struct {
	ShareInfo    NCShareInfo          `json:"share_info"`
	Sessions     []NCShareSession     `json:"sessions"`
	RecentEvents []NCShareActivityLog `json:"recent_events"`
}

// ---------------------------------------------------------
// Guest Session & Activity Log Models
// ---------------------------------------------------------

// NCShareSession represents a connected guest client session.
type NCShareSession struct {
	SessionID       string             `json:"session_id"`
	ClientID        string             `json:"client_id"`
	ClientName      string             `json:"client_name"`
	RemoteIP        string             `json:"remote_ip"`
	ConnectedAt     time.Time          `json:"connected_at"`
	LastSeen        time.Time          `json:"last_seen"`
	CurrentPath     string             `json:"current_path"`
	ActiveTransfer  string             `json:"active_transfer,omitempty"`
	TransferBytes   int64              `json:"transfer_bytes,omitempty"`
	TransferTotal   int64              `json:"transfer_total,omitempty"`
	TransferPercent float64            `json:"transfer_percent,omitempty"`
	TransferSpeed   float64            `json:"transfer_speed,omitempty"`
	Revoked         bool               `json:"revoked"`
	CancelFunc      context.CancelFunc `json:"-"`
}

// NCShareActivityLog records a discrete event performed by a guest in the ring buffer.
type NCShareActivityLog struct {
	EventID    string    `json:"event_id"`
	ShareID    string    `json:"share_id"`
	ClientID   string    `json:"client_id"`
	ClientName string    `json:"client_name"`
	RemoteIP   string    `json:"remote_ip"`
	Action     string    `json:"action"` // "connect", "disconnect", "browse", "download", "upload", "delete", "mkdir", "rename"
	Path       string    `json:"path"`   // Relative file/folder path
	Size       int64     `json:"size,omitempty"`
	BytesXfer  int64     `json:"bytes_xfer,omitempty"`
	SpeedMBs   float64   `json:"speed_mbs,omitempty"`
	Status     string    `json:"status"` // "started", "progress", "completed", "failed", "blocked"
	ErrorMsg   string    `json:"error_msg,omitempty"`
	Timestamp  time.Time `json:"timestamp"`
}

// NCShareActivityEvent is a type alias for NCShareActivityLog.
type NCShareActivityEvent = NCShareActivityLog

// ---------------------------------------------------------
// Persistent Storage Models (nc_shares.json)
// ---------------------------------------------------------

// NCShareStorageFile represents the root JSON schema for appdir.Path("nc_shares.json").
type NCShareStorageFile struct {
	Version int            `json:"version"`
	Shares  []NCShareState `json:"shares"`
}

// NCShareState represents the persistent state of a single share on disk.
type NCShareState struct {
	ID            string                   `json:"id"`
	LocalPath     string                   `json:"local_path"`
	Name          string                   `json:"name"`
	HostName      string                   `json:"host_name,omitempty"`
	ShareKind     string                   `json:"share_kind,omitempty"`
	IsFile        bool                     `json:"is_file,omitempty"`
	Token         string                   `json:"token"`
	Permission    string                   `json:"permission"`
	PINHash       string                   `json:"pin_hash,omitempty"`
	PINSalt       string                   `json:"pin_salt,omitempty"`
	PINRequired   bool                     `json:"pin_required"`
	Port          int                      `json:"port"`
	UseTunnel     bool                     `json:"use_tunnel"`
	Persistent    bool                     `json:"persistent"`
	CreatedAt     time.Time                `json:"created_at"`
	ExpiresAt     *time.Time               `json:"expires_at,omitempty"`
	MaxDownloads  int                      `json:"max_downloads,omitempty"`
	DownloadCount int                      `json:"download_count,omitempty"`
	Downloads     []NCWebLinkDownloadEvent `json:"downloads,omitempty"`
	SessionPasses map[string]time.Time     `json:"session_passes,omitempty"`
	MaxUploadMB   int                      `json:"max_upload_mb,omitempty"`
}

// ---------------------------------------------------------
// HTTP REST Control Models
// ---------------------------------------------------------

// NCShareUploadResponse is returned upon successful PUT /upload.
type NCShareUploadResponse struct {
	Status  string `json:"status"`
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"mod_time,omitempty"`
}

// NCShareErrorDetail contains error information within NCShareErrorResponse.
type NCShareErrorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"status"`
}

// NCShareErrorResponse is the uniform JSON envelope for HTTP error responses.
type NCShareErrorResponse struct {
	Error NCShareErrorDetail `json:"error"`
}

// ---------------------------------------------------------
// Magnet URI Parsing & Formatting Implementation
// ---------------------------------------------------------

// decodeBase64Flexible decodes unpadded/padded Base64URL and standard Base64.
func decodeBase64Flexible(s string) ([]byte, error) {
	// 1. RawURLEncoding (unpadded URL safe: - and _)
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	// 2. URLEncoding (padded URL safe: - and _ with =)
	if b, err := base64.URLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	// 3. RawStdEncoding (unpadded standard: + and /)
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	// 4. StdEncoding (padded standard: + and / with =)
	return base64.StdEncoding.DecodeString(s)
}

// unescapeAlias restores URL-encoded fragment strings (+ and %20).
func unescapeAlias(s string) string {
	if u, err := url.PathUnescape(s); err == nil {
		return u
	}
	if u, err := url.QueryUnescape(s); err == nil {
		return u
	}
	return s
}

// FormatMagnetURI constructs a canonical ncshare://v1/... magnet URI.
func FormatMagnetURI(payload NCMagnetPayload, alias string) (string, error) {
	if payload.ShareID == "" {
		return "", ErrMissingShareID
	}
	if payload.Token == "" {
		return "", ErrMissingToken
	}
	if len(payload.Endpoints) == 0 {
		return "", ErrMissingEndpoints
	}
	if payload.Name == "" {
		return "", ErrMissingShareName
	}
	if payload.Permission == "" {
		payload.Permission = NCSharePermRO
	} else if !IsValidPermission(payload.Permission) {
		return "", ErrInvalidPermission
	}
	if payload.Version == 0 {
		payload.Version = NCShareProtocolVersion
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("failed to marshal magnet payload: %w", err)
	}

	encoded := base64.RawURLEncoding.EncodeToString(data)
	uri := NCShareMagnetPrefix + encoded

	if alias == "" {
		if payload.HostName != "" && payload.Name != "" {
			alias = payload.HostName + " - " + payload.Name
		} else if payload.Name != "" {
			alias = payload.Name
		} else if payload.HostName != "" {
			alias = payload.HostName
		}
	}

	if alias != "" {
		uri += "#" + url.PathEscape(alias)
	}

	return uri, nil
}

// ParseMagnetURI deserializes and validates an incoming magnet URI.
// If the link has expired (exp <= time.Now().Unix()), it returns the parsed
// payload, alias, and ErrMagnetExpired.
func ParseMagnetURI(rawURI string) (*NCMagnetPayload, string, error) {
	trimmed := strings.TrimSpace(rawURI)
	lower := strings.ToLower(trimmed)
	if !strings.HasPrefix(lower, NCShareMagnetPrefix) {
		return nil, "", ErrInvalidMagnetScheme
	}

	remainder := trimmed[len(NCShareMagnetPrefix):]
	payloadStr := remainder
	var alias string

	if idx := strings.Index(remainder, "#"); idx >= 0 {
		payloadStr = remainder[:idx]
		alias = unescapeAlias(remainder[idx+1:])
	}

	if payloadStr == "" {
		return nil, alias, ErrCorruptedMagnetPayload
	}

	data, err := decodeBase64Flexible(payloadStr)
	if err != nil {
		return nil, alias, ErrCorruptedMagnetPayload
	}

	var payload NCMagnetPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, alias, ErrInvalidMagnetJSON
	}

	if payload.ShareID == "" {
		return &payload, alias, ErrMissingShareID
	}
	if payload.Token == "" {
		return &payload, alias, ErrMissingToken
	}
	if len(payload.Endpoints) == 0 {
		return &payload, alias, ErrMissingEndpoints
	}
	if payload.Name == "" {
		return &payload, alias, ErrMissingShareName
	}
	if payload.Permission == "" || !IsValidPermission(payload.Permission) {
		return &payload, alias, ErrInvalidPermission
	}

	if payload.ExpiresAt > 0 && payload.ExpiresAt <= time.Now().Unix() {
		return &payload, alias, ErrMagnetExpired
	}

	return &payload, alias, nil
}

// PreviewMagnetURI creates an NCMagnetPreview for the Wails binding NCParseMagnetURI.
// Unlike ParseMagnetURI, it does not fail on expired links; it sets IsExpired = true.
func PreviewMagnetURI(rawURI string) (*NCMagnetPreview, error) {
	payload, alias, err := ParseMagnetURI(rawURI)
	if err != nil && !errors.Is(err, ErrMagnetExpired) {
		return nil, err
	}
	if payload == nil {
		return nil, err
	}

	now := time.Now().Unix()
	isExpired := payload.ExpiresAt > 0 && payload.ExpiresAt <= now

	if alias == "" {
		if payload.HostName != "" && payload.Name != "" {
			alias = payload.HostName + " - " + payload.Name
		} else if payload.Name != "" {
			alias = payload.Name
		} else if payload.HostName != "" {
			alias = payload.HostName
		}
	}

	preview := &NCMagnetPreview{
		ShareID:     payload.ShareID,
		Name:        payload.Name,
		HostName:    payload.HostName,
		Permission:  payload.Permission,
		Endpoints:   payload.Endpoints,
		RequiresPIN: payload.PINRequired,
		IsExpired:   isExpired,
		ExpiresAt:   payload.ExpiresAt,
		Alias:       alias,
	}
	return preview, nil
}
