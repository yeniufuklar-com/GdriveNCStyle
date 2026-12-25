package ncommander

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/fsutil"
	"gdrive_mirror_wails/pkg/i18n"
)

// ---------------------------------------------------------
// Helper: Random Hex Generator
// ---------------------------------------------------------

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ---------------------------------------------------------
// Self-Signed TLS Certificate & Fingerprinting
// ---------------------------------------------------------

const (
	ncShareCertFileName = "ncshare_cert.pem"
	ncShareKeyFileName  = "ncshare_key.pem"
)

// generateSelfSignedCert generates an in-memory ECDSA TLS certificate and its SHA-256 fingerprint.
func generateSelfSignedCert() (tls.Certificate, string, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("failed to generate ecdsa key: %w", err)
	}

	serialNumberLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serialNumber, err := rand.Int(rand.Reader, serialNumberLimit)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("failed to generate serial number: %w", err)
	}

	template := x509.Certificate{
		SerialNumber: serialNumber,
		Subject: pkix.Name{
			Organization: []string{"NCommander"},
			CommonName:   "NCommander NCShare",
		},
		NotBefore:             time.Now().Add(-10 * time.Minute),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
	}

	// Add localhost and discovered LAN IPs
	template.IPAddresses = append(template.IPAddresses, net.ParseIP("127.0.0.1"), net.ParseIP("::1"))
	if ips, err := getLocalIPs(); err == nil {
		for _, ipStr := range ips {
			if ip := net.ParseIP(ipStr); ip != nil {
				template.IPAddresses = append(template.IPAddresses, ip)
			}
		}
	}

	derBytes, err := x509.CreateCertificate(rand.Reader, &template, &template, &priv.PublicKey, priv)
	if err != nil {
		return tls.Certificate{}, "", fmt.Errorf("failed to create certificate: %w", err)
	}

	fp := tlsCertFingerprintSHA256(derBytes)

	cert := tls.Certificate{
		Certificate: [][]byte{derBytes},
		PrivateKey:  priv,
	}

	return cert, fp, nil
}

// loadOrCreateCert loads a valid persistent ECDSA TLS certificate from certDir, or generates
// and atomically persists a new one (ncshare_cert.pem 0644, ncshare_key.pem 0600) so magnet
// fingerprints remain stable across restarts.
func loadOrCreateCert(certDir string) (tls.Certificate, string, error) {
	dir := strings.TrimSpace(certDir)
	if dir == "" {
		dir = appdir.Dir()
	}

	certPath := filepath.Join(dir, ncShareCertFileName)
	keyPath := filepath.Join(dir, ncShareKeyFileName)

	if cert, err := tls.LoadX509KeyPair(certPath, keyPath); err == nil && len(cert.Certificate) > 0 {
		if leaf, perr := x509.ParseCertificate(cert.Certificate[0]); perr == nil {
			now := time.Now()
			if !now.Before(leaf.NotBefore) && now.Add(24*time.Hour).Before(leaf.NotAfter) {
				fp := tlsCertFingerprintSHA256(cert.Certificate[0])
				return cert, fp, nil
			}
		}
	}

	cert, fp, err := generateSelfSignedCert()
	if err != nil {
		return tls.Certificate{}, "", err
	}

	priv, ok := cert.PrivateKey.(*ecdsa.PrivateKey)
	if !ok {
		return cert, fp, nil
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return cert, fp, nil
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	if mkErr := os.MkdirAll(dir, 0o700); mkErr == nil {
		if wErr := fsutil.WriteFileAtomic(certPath, certPEM, 0o644); wErr == nil {
			_ = fsutil.WriteFileAtomic(keyPath, keyPEM, 0o600)
		}
	}

	return cert, fp, nil
}

// ---------------------------------------------------------
// Activity Ring Buffer (Bounded 500 Events)
// ---------------------------------------------------------

const defaultActivityCapacity = 500

// ActivityRingBuffer stores the most recent activity events with zero unbounded memory growth.
type ActivityRingBuffer struct {
	mu       sync.RWMutex
	capacity int
	events   []NCShareActivityEvent
	onEvent  func(event NCShareActivityEvent)
}

// NewActivityRingBuffer creates an in-memory activity ring buffer.
func NewActivityRingBuffer(capacity int, onEvent func(event NCShareActivityEvent)) *ActivityRingBuffer {
	if capacity <= 0 {
		capacity = defaultActivityCapacity
	}
	return &ActivityRingBuffer{
		capacity: capacity,
		events:   make([]NCShareActivityEvent, 0, capacity),
		onEvent:  onEvent,
	}
}

// Add appends an event, evicting the oldest entry when capacity is exceeded.
func (b *ActivityRingBuffer) Add(event NCShareActivityEvent) {
	if event.EventID == "" {
		event.EventID = fmt.Sprintf("evt-%d-%s", time.Now().UnixNano(), randHex(4))
	}
	if event.Timestamp.IsZero() {
		event.Timestamp = time.Now()
	}

	b.mu.Lock()
	if len(b.events) >= b.capacity {
		b.events = b.events[1:]
	}
	b.events = append(b.events, event)
	callback := b.onEvent
	b.mu.Unlock()

	if callback != nil {
		go callback(event)
	}
}

// GetRecent returns up to limit recent events, optionally filtered by shareID.
func (b *ActivityRingBuffer) GetRecent(shareID string, limit int) []NCShareActivityEvent {
	b.mu.RLock()
	defer b.mu.RUnlock()

	var result []NCShareActivityEvent
	// Iterate backwards from most recent
	for i := len(b.events) - 1; i >= 0; i-- {
		ev := b.events[i]
		if shareID == "" || ev.ShareID == shareID {
			result = append(result, ev)
			if limit > 0 && len(result) >= limit {
				break
			}
		}
	}
	return result
}

// ---------------------------------------------------------
// NCShare Host Instance
// ---------------------------------------------------------

// NCShareHostInstance represents a single hosted folder or file share.
type NCShareHostInstance struct {
	mu            sync.RWMutex
	ShareID       string                   `json:"share_id"`
	LocalPath     string                   `json:"local_path"`
	Name          string                   `json:"name"`
	HostName      string                   `json:"host_name,omitempty"`
	ShareKind     string                   `json:"share_kind,omitempty"`
	IsFile        bool                     `json:"is_file,omitempty"`
	Token         string                   `json:"token"`
	Permission    string                   `json:"permission"`
	PIN           string                   `json:"pin,omitempty"`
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
	MagnetURI     string                   `json:"magnet_uri"`
	WebURL        string                   `json:"web_url,omitempty"`
	DirectURL     string                   `json:"direct_url,omitempty"`
	TunnelURL     string                   `json:"tunnel_url,omitempty"`

	activeDownloads int                        `json:"-"`
	transfers       []*ncShareTransfer         `json:"-"`
	stopped         bool                       `json:"-"`
	TunnelMgr       *TunnelManager             `json:"-"`
	Sessions        map[string]*NCShareSession `json:"-"` // session_id -> session
	ClientSess      map[string]string          `json:"-"` // client_id -> session_id
	RevokedIDs      map[string]bool            `json:"-"` // client_id -> revoked
}

// ToShareInfo converts the instance to the external NCShareInfo DTO.
func (inst *NCShareHostInstance) ToShareInfo() NCShareInfo {
	inst.mu.RLock()
	defer inst.mu.RUnlock()

	activeGuests := 0
	for _, sess := range inst.Sessions {
		if !sess.Revoked && time.Since(sess.LastSeen) < 5*time.Minute {
			activeGuests++
		}
	}

	kind := inst.ShareKind
	if kind == "" {
		kind = NCShareKindMagnet
	}

	var downloadsCopy []NCWebLinkDownloadEvent
	if len(inst.Downloads) > 0 {
		downloadsCopy = make([]NCWebLinkDownloadEvent, len(inst.Downloads))
		copy(downloadsCopy, inst.Downloads)
	}
	activePassUntil := latestActiveSessionPass(inst.SessionPasses, time.Now())

	return NCShareInfo{
		ShareID:         inst.ShareID,
		LocalPath:       inst.LocalPath,
		Name:            inst.Name,
		HostName:        inst.HostName,
		ShareKind:       kind,
		IsFile:          inst.IsFile,
		MagnetURI:       inst.MagnetURI,
		WebURL:          inst.WebURL,
		Permission:      inst.Permission,
		ActiveGuests:    activeGuests,
		TunnelActive:    inst.UseTunnel && inst.TunnelURL != "",
		TunnelURL:       inst.TunnelURL,
		DirectURL:       inst.DirectURL,
		Persistent:      inst.Persistent,
		HasPIN:          inst.PINRequired,
		CreatedAt:       inst.CreatedAt,
		ExpiresAt:       inst.ExpiresAt,
		ActivePassUntil: activePassUntil,
		MaxDownloads:    inst.MaxDownloads,
		DownloadCount:   inst.DownloadCount,
		Downloads:       downloadsCopy,
		MaxUploadMB:     inst.MaxUploadMB,
	}
}

// NCShareSettingsSnapshot holds a point-in-time thread-safe snapshot of mutable share configuration.
type NCShareSettingsSnapshot struct {
	ShareKind     string
	IsFile        bool
	Permission    string
	PINRequired   bool
	PINHash       string
	PIN           string
	PINSalt       string
	MaxUploadMB   int
	MaxDownloads  int
	DownloadCount int
	ExpiresAt     *time.Time
}

// GetSettingsSnapshot returns a consistent point-in-time snapshot of mutable share settings under RLock.
func (inst *NCShareHostInstance) GetSettingsSnapshot() NCShareSettingsSnapshot {
	inst.mu.RLock()
	defer inst.mu.RUnlock()
	kind := inst.ShareKind
	if kind == "" {
		kind = NCShareKindMagnet
	}
	return NCShareSettingsSnapshot{
		ShareKind:     kind,
		IsFile:        inst.IsFile,
		Permission:    inst.Permission,
		PINRequired:   inst.PINRequired,
		PINHash:       inst.PINHash,
		PIN:           inst.PIN,
		PINSalt:       inst.PINSalt,
		MaxUploadMB:   inst.MaxUploadMB,
		MaxDownloads:  inst.MaxDownloads,
		DownloadCount: inst.DownloadCount,
		ExpiresAt:     inst.ExpiresAt,
	}
}

// GetPermission returns the active permission level under RLock.
func (inst *NCShareHostInstance) GetPermission() string {
	inst.mu.RLock()
	defer inst.mu.RUnlock()
	return inst.Permission
}

// GetMaxUploadMB returns the max upload limit in MB under RLock.
func (inst *NCShareHostInstance) GetMaxUploadMB() int {
	inst.mu.RLock()
	defer inst.mu.RUnlock()
	return inst.MaxUploadMB
}

// GetPINSettings returns PIN protection settings under RLock.
func (inst *NCShareHostInstance) GetPINSettings() (required bool, pinHash string, pinSalt string) {
	inst.mu.RLock()
	defer inst.mu.RUnlock()
	return inst.PINRequired, inst.PINHash, inst.PINSalt
}

// ---------------------------------------------------------
// NCShare Host Manager
// ---------------------------------------------------------

// NCShareNetworkConfig configures WAN reachability, fixed listening port, UPnP, and Cloudflare/Tailscale tunnels.
type NCShareNetworkConfig struct {
	PublicHost       string `json:"public_host"`
	FixedPort        int    `json:"fixed_port"`
	IncludePublicIP  bool   `json:"include_public_ip"`
	EnableUPnP       bool   `json:"enable_upnp"`
	CloudflareToken  string `json:"cloudflare_token"`
	TunnelProvider   string `json:"tunnel_provider"`
	TailscaleAuthKey string `json:"tailscale_auth_key"`
}

func normalizeTunnelProviderMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "tailscale", "cloudflare", "both":
		return strings.ToLower(strings.TrimSpace(mode))
	default:
		return "auto"
	}
}

func normalizeNetworkConfig(cfg NCShareNetworkConfig) NCShareNetworkConfig {
	cfg.PublicHost = strings.TrimSpace(cfg.PublicHost)
	cfg.CloudflareToken = strings.TrimSpace(cfg.CloudflareToken)
	cfg.TunnelProvider = normalizeTunnelProviderMode(cfg.TunnelProvider)
	cfg.TailscaleAuthKey = strings.TrimSpace(cfg.TailscaleAuthKey)
	if cfg.FixedPort < 0 || cfg.FixedPort > 65535 {
		cfg.FixedPort = 0
	}
	return cfg
}

// NCShareHostManager manages all active shares, dynamic HTTP/TLS server,
// persistent storage, rate limiting, and activity broadcasting.
type NCShareHostManager struct {
	mu                   sync.RWMutex
	closeMu              sync.Mutex                      // serializes Close() calls; lock order: closeMu -> m.mu
	upnpMu               sync.Mutex                      // lock order: upnpMu -> m.mu (never acquire upnpMu while holding m.mu)
	shares               map[string]*NCShareHostInstance // shareID -> instance
	sharesByPath         map[string]string               // localPath -> shareID
	sharesByToken        map[string]string               // token -> shareID
	server               *http.Server
	listener             net.Listener
	port                 int
	baseURL              string
	useTLS               bool
	tlsCert              *tls.Certificate
	fingerprint          string
	certDir              string
	netConfig            NCShareNetworkConfig
	fixedPortBound       bool
	upnpMappedPort       int
	upnpGen              uint64
	upnpLastAddedPort    int
	upnpLastAddedGen     uint64
	discoverPublicIPFunc func(ctx context.Context) (string, error)
	upnpAddFunc          func(ctx context.Context, internalPort, externalPort int, protocol, description string, leaseDuration int) (string, error)
	upnpDeleteFunc       func(ctx context.Context, externalPort int, protocol string) error
	activityBuffer       *ActivityRingBuffer
	scanSeenMu           sync.Mutex
	scanSeen             map[string]time.Time // tarama kimliği -> ilk görülme
	scanPrunedAt         time.Time
	limiter              *PINRateLimiter
	storagePath          string
	weblinkArchive       []NCWebLinkArchiveEntry
	archiveLoaded        bool
	onActivity           func(event NCShareActivityEvent)
	logger               func(level, msg string)
	accessGuard          *NCShareAccessGuard
	onSecurityEvent      func(event NCShareSecurityEvent)
	onShareLifecycle     func(event string, info NCShareInfo, reason string)
	forcePersistent      bool
	activeHTTPTransfers  atomic.Int64
	ctx                  context.Context
	cancel               context.CancelFunc
	closed               bool
	inFlight             sync.WaitGroup
}

// NewNCShareHostManager creates and initializes a new NCShare host manager.
func NewNCShareHostManager() *NCShareHostManager {
	ctx, cancel := context.WithCancel(context.Background())
	certDir := appdir.Dir()
	mgr := &NCShareHostManager{
		shares:               make(map[string]*NCShareHostInstance),
		sharesByPath:         make(map[string]string),
		sharesByToken:        make(map[string]string),
		certDir:              certDir,
		discoverPublicIPFunc: DiscoverPublicIP,
		upnpAddFunc:          UPnPAddPortMapping,
		upnpDeleteFunc:       UPnPDeletePortMapping,
		limiter:              NewPINRateLimiter(),
		storagePath:          appdir.Path("nc_shares.json"),
		ctx:                  ctx,
		cancel:               cancel,
	}

	// Initialize activity buffer
	mgr.activityBuffer = NewActivityRingBuffer(defaultActivityCapacity, func(ev NCShareActivityEvent) {
		mgr.mu.RLock()
		cb := mgr.onActivity
		mgr.mu.RUnlock()
		if cb != nil {
			cb(ev)
		}
	})

	// Load or persist TLS certificate and SHA-256 fingerprint
	cert, fp, err := loadOrCreateCert(certDir)
	if err != nil {
		cert, fp, err = generateSelfSignedCert()
	}
	if err == nil {
		mgr.tlsCert = &cert
		mgr.fingerprint = fp
	}

	return mgr
}

// SetStoragePath allows overriding the storage file path (primarily for testing).
func (m *NCShareHostManager) SetStoragePath(p string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.storagePath = p
	m.archiveLoaded = false
	m.weblinkArchive = nil
}

// SetCertDir sets the directory used to persist ncshare_cert.pem and ncshare_key.pem,
// loading or generating a persistent certificate for that directory.
func (m *NCShareHostManager) SetCertDir(dir string) {
	resolved := strings.TrimSpace(dir)
	if resolved == "" {
		resolved = appdir.Dir()
	}
	cert, fp, err := loadOrCreateCert(resolved)

	m.mu.Lock()
	defer m.mu.Unlock()
	m.certDir = resolved
	if err == nil {
		m.tlsCert = &cert
		m.fingerprint = fp
	}
}

// SetUseTLS enables or disables TLS for subsequent server starts.
func (m *NCShareHostManager) SetUseTLS(enabled bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.useTLS = enabled
}

// SetNetworkConfig updates NCShare network, DDNS, UPnP, fixed port, and Cloudflare tunnel settings.
// If the server is idle (no active shares) and FixedPort changed, the idle server is shut down
// outside m.mu so the next StartServer/CreateShare binds the new port.
func (m *NCShareHostManager) SetNetworkConfig(cfg NCShareNetworkConfig) {
	norm := normalizeNetworkConfig(cfg)

	m.mu.Lock()
	prev := m.netConfig
	m.netConfig = norm
	var oldSrv *http.Server
	if m.server != nil && len(m.shares) == 0 && prev.FixedPort != norm.FixedPort {
		oldSrv = m.server
		m.server = nil
		m.listener = nil
		m.port = 0
		m.baseURL = ""
		m.fixedPortBound = false
	}
	m.mu.Unlock()

	if oldSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = oldSrv.Shutdown(ctx)
		cancel()
	}
}

// GetNetworkConfig returns a copy of the active NCShare network configuration.
func (m *NCShareHostManager) GetNetworkConfig() NCShareNetworkConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.netConfig
}

// SetOnActivity sets the live activity event broadcast hook.
func (m *NCShareHostManager) SetOnActivity(cb func(event NCShareActivityEvent)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onActivity = cb
}

// SetLogger sets an optional logging callback for persistence and startup diagnostics.
func (m *NCShareHostManager) SetLogger(cb func(level, msg string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logger = cb
}

func (m *NCShareHostManager) logMsg(level, msg string) {
	m.mu.RLock()
	cb := m.logger
	m.mu.RUnlock()
	if cb != nil {
		cb(level, msg)
	}
}

// SetAccessGuard configures external access filtering, rate limiting, and brute-force IP bans.
func (m *NCShareHostManager) SetAccessGuard(g *NCShareAccessGuard) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.accessGuard = g
}

// SetOnSecurityEvent sets a callback for security-relevant server events.
func (m *NCShareHostManager) SetOnSecurityEvent(cb func(event NCShareSecurityEvent)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onSecurityEvent = cb
}

// SetOnShareLifecycle sets a callback for share lifecycle transitions (created, stopped, archived).
func (m *NCShareHostManager) SetOnShareLifecycle(cb func(event string, info NCShareInfo, reason string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onShareLifecycle = cb
}

// SetForcePersistent forces all newly created shares to be persistent (used in 24/7 service mode).
func (m *NCShareHostManager) SetForcePersistent(force bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.forcePersistent = force
}

// ActiveTransferCount returns the number of currently active HTTP share requests.
func (m *NCShareHostManager) ActiveTransferCount() int {
	return int(m.activeHTTPTransfers.Load())
}

func (m *NCShareHostManager) recordSecurityFailure(remoteIP, kind, shareID, reqPath, detail string) {
	m.mu.RLock()
	guard := m.accessGuard
	cb := m.onSecurityEvent
	m.mu.RUnlock()

	if guard != nil {
		// guard emits to its own onSecurityEvent if configured; if not, emit via manager hook
		guard.RecordSecurityFailure(remoteIP, kind, shareID, reqPath, detail)
		return
	}
	if cb != nil {
		go cb(NCShareSecurityEvent{
			Timestamp: time.Now(),
			Kind:      kind,
			RemoteIP:  ExtractClientIP(remoteIP),
			ShareID:   shareID,
			Path:      reqPath,
			Detail:    detail,
		})
	}
}

func (m *NCShareHostManager) emitShareLifecycle(event string, info NCShareInfo, reason string) {
	m.mu.RLock()
	cb := m.onShareLifecycle
	m.mu.RUnlock()
	if cb != nil {
		go cb(event, info, reason)
	}
}

// PersistAllSharesForHandoff marks all currently active shares persistent and writes nc_shares.json
// so a starting background service can seamlessly inherit them.
func (m *NCShareHostManager) PersistAllSharesForHandoff() (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	count := 0
	for _, inst := range m.shares {
		inst.mu.Lock()
		inst.Persistent = true
		inst.mu.Unlock()
		count++
	}
	if count == 0 {
		return 0, nil
	}
	if err := m.savePersistentSharesLocked(); err != nil {
		return count, err
	}
	return count, nil
}

// TunnelHealthItem describes the tunnel state of an active share.
type TunnelHealthItem struct {
	ShareID        string `json:"share_id"`
	Name           string `json:"name"`
	ShareKind      string `json:"share_kind"`
	UseTunnel      bool   `json:"use_tunnel"`
	TunnelURL      string `json:"tunnel_url,omitempty"`
	IsQuickTunnel  bool   `json:"is_quick_tunnel"`
	ProviderActive bool   `json:"provider_active"`
}

// TunnelHealthSnapshot returns tunnel health across all active shares.
func (m *NCShareHostManager) TunnelHealthSnapshot() []TunnelHealthItem {
	m.mu.RLock()
	shares := make([]*NCShareHostInstance, 0, len(m.shares))
	for _, inst := range m.shares {
		shares = append(shares, inst)
	}
	m.mu.RUnlock()

	out := make([]TunnelHealthItem, 0, len(shares))
	for _, inst := range shares {
		inst.mu.RLock()
		shareID := inst.ShareID
		name := inst.Name
		kind := inst.ShareKind
		useTunnel := inst.UseTunnel
		tURL := inst.TunnelURL
		tm := inst.TunnelMgr
		inst.mu.RUnlock()

		if kind == "" {
			kind = NCShareKindMagnet
		}
		active := false
		if useTunnel && tm != nil {
			active = tm.IsAnyProviderRunning()
		}
		isQuick := strings.Contains(strings.ToLower(tURL), ".trycloudflare.com") ||
			strings.Contains(strings.ToLower(tURL), ".localhost.run") ||
			strings.Contains(strings.ToLower(tURL), ".lhr.life")
		out = append(out, TunnelHealthItem{
			ShareID:        shareID,
			Name:           name,
			ShareKind:      kind,
			UseTunnel:      useTunnel,
			TunnelURL:      tURL,
			IsQuickTunnel:  isQuick,
			ProviderActive: active,
		})
	}
	return out
}

// ReconnectShareTunnel tears down and re-establishes tunnel networking for a share.
func (m *NCShareHostManager) ReconnectShareTunnel(ctx context.Context, shareID string) error {
	m.mu.RLock()
	if m.closed || m.ctx.Err() != nil {
		err := m.closedErr()
		m.mu.RUnlock()
		return err
	}
	inst, ok := m.shares[shareID]
	if !ok {
		m.mu.RUnlock()
		return ErrMissingShareID
	}
	port := m.port
	useTLS := m.useTLS
	fingerprint := m.fingerprint
	netCfg := m.netConfig
	discoverIPFn := m.discoverPublicIPFunc
	upnpAddFn := m.upnpAddFunc
	upnpDelFn := m.upnpDeleteFunc
	m.inFlight.Add(1)
	defer m.inFlight.Done()
	m.mu.RUnlock()

	if port <= 0 {
		return errors.New("server listener not active")
	}
	inst.mu.RLock()
	useTunnel := inst.UseTunnel
	shareKind := inst.ShareKind
	oldTM := inst.TunnelMgr
	token := inst.Token
	name := inst.Name
	hostName := inst.HostName
	perm := inst.Permission
	hasPIN := inst.PINRequired
	expiresAt := inst.ExpiresAt
	inst.mu.RUnlock()

	if !useTunnel {
		return nil
	}
	if oldTM != nil {
		_ = oldTM.Stop()
	}

	scheme := "http"
	if useTLS {
		scheme = "https"
	}
	if ctx == nil {
		ctx = m.ctx
	}

	netRes := setupShareNetworkingEx(
		ctx,
		port,
		scheme,
		true,
		netCfg,
		discoverIPFn,
		func(uCtx context.Context) (string, bool) {
			return m.tryAddUPnPMapping(uCtx, port, upnpAddFn, upnpDelFn)
		},
		8*time.Second,
		shareKind == NCShareKindWebLink,
	)

	var expUnix int64
	if expiresAt != nil {
		expUnix = expiresAt.Unix()
	}
	var newMagnet, newWebURL string
	if shareKind == NCShareKindWebLink {
		newWebURL = buildWebShareURL(true, netRes.tunnelURL, netRes.directURL, netRes.endpoints, shareID, token)
	} else {
		payload := NCMagnetPayload{
			ShareID:     shareID,
			Token:       token,
			Fingerprint: fingerprint,
			Endpoints:   netRes.endpoints,
			Name:        name,
			HostName:    hostName,
			Permission:  perm,
			PINRequired: hasPIN,
			ExpiresAt:   expUnix,
			Version:     NCShareProtocolVersion,
		}
		if formatted, err := FormatMagnetURI(payload, name); err == nil {
			newMagnet = formatted
		}
	}

	inst.mu.Lock()
	inst.TunnelMgr = netRes.tunnelMgr
	inst.TunnelURL = netRes.tunnelURL
	inst.DirectURL = netRes.directURL
	if newWebURL != "" {
		inst.WebURL = newWebURL
	}
	if newMagnet != "" {
		inst.MagnetURI = newMagnet
	}
	isPersistent := inst.Persistent
	inst.mu.Unlock()

	if isPersistent {
		m.mu.Lock()
		_ = m.savePersistentSharesLocked()
		m.mu.Unlock()
	}
	if netRes.tunnelURL == "" {
		return errors.New("tunnel reconnect succeeded locally without public tunnel URL")
	}
	return nil
}

func (m *NCShareHostManager) closedErr() error {
	if err := m.ctx.Err(); err != nil {
		return err
	}
	return context.Canceled
}

func (m *NCShareHostManager) tryAddUPnPMapping(
	ctx context.Context,
	port int,
	upnpAddFn func(ctx context.Context, internalPort, externalPort int, protocol, description string, leaseDuration int) (string, error),
	upnpDelFn func(ctx context.Context, externalPort int, protocol string) error,
) (string, bool) {
	if upnpAddFn == nil || port <= 0 {
		return "", false
	}

	m.upnpMu.Lock()
	defer m.upnpMu.Unlock()

	m.mu.RLock()
	skip := m.closed || m.ctx.Err() != nil || m.upnpMappedPort == port
	m.mu.RUnlock()
	if skip {
		return "", false
	}

	extIP, err := upnpAddFn(ctx, port, port, "TCP", "NCommander NCShare", 0)
	if err != nil {
		return "", false
	}

	m.mu.Lock()
	if m.closed || m.ctx.Err() != nil {
		m.mu.Unlock()
		if upnpDelFn != nil {
			uCtx, uCancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = upnpDelFn(uCtx, port, "TCP")
			uCancel()
		}
		return "", false
	}
	m.upnpGen++
	m.upnpMappedPort = port
	m.upnpLastAddedPort = port
	m.upnpLastAddedGen = m.upnpGen
	m.mu.Unlock()
	return extIP, true
}

func (m *NCShareHostManager) releaseUPnPIfUnused(
	port int,
	upnpDelFn func(ctx context.Context, externalPort int, protocol string) error,
) {
	if port <= 0 || upnpDelFn == nil {
		return
	}
	m.upnpMu.Lock()
	defer m.upnpMu.Unlock()

	m.mu.Lock()
	shouldDelete := len(m.shares) == 0 && m.upnpMappedPort == port
	if shouldDelete {
		m.upnpMappedPort = 0
		m.upnpGen++
	}
	m.mu.Unlock()

	if shouldDelete {
		uCtx, uCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = upnpDelFn(uCtx, port, "TCP")
		uCancel()
	}
}

func (m *NCShareHostManager) deleteUPnPIfNotSuperseded(
	port int,
	delGen uint64,
	upnpDelFn func(ctx context.Context, externalPort int, protocol string) error,
) {
	if port <= 0 || upnpDelFn == nil {
		return
	}
	m.upnpMu.Lock()
	defer m.upnpMu.Unlock()

	m.mu.RLock()
	superseded := m.upnpLastAddedPort == port && m.upnpLastAddedGen > delGen
	m.mu.RUnlock()
	if superseded {
		return
	}

	uCtx, uCancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = upnpDelFn(uCtx, port, "TCP")
	uCancel()
}

// Test seams of listenShareServer.
var (
	listenTCP         = func(addr string) (net.Listener, error) { return net.Listen("tcp", addr) }
	probeLoopbackPort = runtime.GOOS == "windows"
)

// listenShareServer opens the server's listener. Windows lets a wildcard
// address be bound although another program holds the same port on 127.0.0.1;
// that program would then get the connections meant for this server (baseURL
// and the tunnels use 127.0.0.1), so there a chosen port is tried on loopback
// first. Elsewhere the wildcard bind itself fails.
func listenShareServer(addr string) (net.Listener, error) {
	if port, ok := strings.CutPrefix(addr, "0.0.0.0:"); ok && port != "0" && probeLoopbackPort {
		probe, err := listenTCP("127.0.0.1:" + port)
		if err != nil {
			return nil, err
		}
		_ = probe.Close()
	}
	return listenTCP(addr)
}

// StartServer binds and starts the embedded HTTP/REST server without holding m.mu across network I/O.
func (m *NCShareHostManager) StartServer(addr string) error {
	m.mu.Lock()
	if m.closed || m.ctx.Err() != nil {
		err := m.closedErr()
		m.mu.Unlock()
		return err
	}
	var oldSrv *http.Server
	if m.server != nil && m.listener != nil {
		needRebind := addr == "" && len(m.shares) == 0 &&
			((m.netConfig.FixedPort > 0 && m.port != m.netConfig.FixedPort) ||
				(m.netConfig.FixedPort == 0 && m.fixedPortBound))
		if !needRebind {
			m.mu.Unlock()
			return nil // already started
		}
		oldSrv = m.server
		m.server = nil
		m.listener = nil
		m.port = 0
		m.baseURL = ""
		m.fixedPortBound = false
	}

	bindAddr := addr
	bindingFixed := false
	if bindAddr == "" {
		if m.netConfig.FixedPort >= 1 && m.netConfig.FixedPort <= 65535 {
			bindAddr = fmt.Sprintf("0.0.0.0:%d", m.netConfig.FixedPort)
			bindingFixed = true
		} else {
			bindAddr = "0.0.0.0:0"
		}
	}
	useTLS := m.useTLS
	tlsCert := m.tlsCert
	m.inFlight.Add(1)
	defer m.inFlight.Done()
	m.mu.Unlock()

	if oldSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = oldSrv.Shutdown(ctx)
		cancel()
	}

	listener, err := listenShareServer(bindAddr)
	if err != nil {
		if bindingFixed {
			err = errors.New(i18n.Tf("log_ncshare_server_016", "Sabit port kullanılamıyor; başka bir program kullanıyor veya işletim sistemi ayırmış olabilir. NCShare ayarlarından başka bir sabit port seçin (%v)", err))
		}
		return fmt.Errorf("failed to bind server listener on %s: %w", bindAddr, err)
	}

	tcpAddr := listener.Addr().(*net.TCPAddr)
	scheme := "http"
	withTLS := useTLS && tlsCert != nil
	if withTLS {
		scheme = "https"
	}

	srv := &http.Server{
		Handler:           m,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			ctx = context.WithValue(ctx, ncSharePeerKey{}, &ncSharePeer{})
			return context.WithValue(ctx, ncShareConnKey{}, c)
		},
	}
	if withTLS {
		srv.TLSConfig = &tls.Config{
			Certificates: []tls.Certificate{*tlsCert},
			// Look the guest up on the ClientHello, before the server writes anything.
			GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
				if p, ok := hello.Context().Value(ncSharePeerKey{}).(*ncSharePeer); ok {
					p.resolve(hello.Conn.RemoteAddr().String())
				}
				return nil, nil
			},
		}
	}

	m.mu.Lock()
	if m.closed || m.ctx.Err() != nil {
		err := m.closedErr()
		m.mu.Unlock()
		_ = listener.Close()
		return err
	}
	if m.server != nil && m.listener != nil {
		m.mu.Unlock()
		_ = listener.Close()
		return nil
	}
	m.port = tcpAddr.Port
	m.listener = listener
	m.server = srv
	m.fixedPortBound = bindingFixed
	m.baseURL = fmt.Sprintf("%s://127.0.0.1:%d", scheme, m.port)
	m.mu.Unlock()

	go func(s *http.Server, l net.Listener, serveTLS bool) {
		var serveErr error
		if serveTLS {
			serveErr = s.ServeTLS(l, "", "")
		} else {
			serveErr = s.Serve(l)
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			// server exited abnormally
		}
	}(srv, listener, withTLS)

	return nil
}

// Port returns the dynamically bound local port of the host server.
func (m *NCShareHostManager) Port() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.port
}

// BaseURL returns the local root HTTP URL of the server.
func (m *NCShareHostManager) BaseURL() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.baseURL
}

// Close gracefully stops the HTTP server, tunnel managers, and UPnP port mappings outside m.mu.
func (m *NCShareHostManager) Close() error {
	return m.CloseWithTimeout(2 * time.Second)
}

// CloseWithTimeout gracefully drains active HTTP requests up to drainTimeout before closing tunnels and UPnP.
func (m *NCShareHostManager) CloseWithTimeout(drainTimeout time.Duration) error {
	if drainTimeout <= 0 {
		drainTimeout = 2 * time.Second
	}
	m.closeMu.Lock()
	defer m.closeMu.Unlock()

	m.cancel()

	m.mu.Lock()
	m.closed = true
	srv := m.server
	m.server = nil
	m.listener = nil
	m.port = 0
	m.baseURL = ""
	m.fixedPortBound = false

	tunnelMgrs := make([]*TunnelManager, 0, len(m.shares))
	for _, share := range m.shares {
		if share.TunnelMgr != nil {
			share.mu.RLock()
			isPersistent := share.Persistent
			share.mu.RUnlock()
			if isPersistent {
				share.TunnelMgr.SetPreserveOnClose(true)
			}
			tunnelMgrs = append(tunnelMgrs, share.TunnelMgr)
		}
	}
	m.shares = make(map[string]*NCShareHostInstance)
	m.sharesByPath = make(map[string]string)
	m.sharesByToken = make(map[string]string)

	upnpPort := m.upnpMappedPort
	upnpDel := m.upnpDeleteFunc
	var delGen uint64
	if upnpPort > 0 {
		m.upnpMappedPort = 0
		m.upnpGen++
		delGen = m.upnpGen
	}
	m.mu.Unlock()

	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), drainTimeout)
		_ = srv.Shutdown(ctx)
		cancel()
	}

	for _, tm := range tunnelMgrs {
		_ = tm.Stop()
	}

	// Wait for all in-flight StartServer/CreateShare/LoadPersistentShares to finish aborting
	// and stopping their own listeners/tunnels/UPnP additions (holding zero locks here).
	m.inFlight.Wait()

	if upnpPort > 0 && upnpDel != nil {
		m.deleteUPnPIfNotSuperseded(upnpPort, delGen, upnpDel)
	}

	return nil
}

// ---------------------------------------------------------
// Share Networking & Smart 5-Tier Endpoint Builder (F9)
// ---------------------------------------------------------

type shareNetworkResult struct {
	tunnelMgr      *TunnelManager
	endpoints      []string
	tunnelURL      string
	directURL      string
	upnpMappedHere bool
}

func formatDDNSEndpoint(scheme, rawHost string, defaultPort int) string {
	h := strings.TrimSpace(rawHost)
	h = strings.TrimRight(h, "/")
	if h == "" {
		return ""
	}
	lower := strings.ToLower(h)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		if u, err := url.Parse(h); err == nil && u.Host != "" {
			if u.Port() != "" {
				return fmt.Sprintf("%s://%s", scheme, u.Host)
			}
			return fmt.Sprintf("%s://%s", scheme, net.JoinHostPort(u.Hostname(), strconv.Itoa(defaultPort)))
		}
	}
	if _, _, err := net.SplitHostPort(h); err == nil {
		return fmt.Sprintf("%s://%s", scheme, h)
	}
	if ip := net.ParseIP(strings.Trim(h, "[]")); ip != nil && ip.To4() == nil {
		return fmt.Sprintf("%s://%s", scheme, net.JoinHostPort(ip.String(), strconv.Itoa(defaultPort)))
	}
	return fmt.Sprintf("%s://%s", scheme, net.JoinHostPort(h, strconv.Itoa(defaultPort)))
}

var (
	tailscaleProviderFactory = func(scheme, authKey string) TunnelProvider {
		return NewTailscaleFunnelProvider(scheme, authKey)
	}
	cloudflareTunnelFactory = func(scheme string) TunnelProvider {
		return NewCloudflareTunnelProviderWithScheme(scheme)
	}
	sshTunnelFactory = func(scheme string) TunnelProvider {
		return NewSSHTunnelProviderWithScheme(scheme)
	}
	tailscaleStatusQueryFunc   = GetTailscaleStatus
	ensureTailnetForwarderFunc = EnsureEmbeddedTailnetForwarder
)

// buildOrderedEndpoints constructs the deduplicated 5-tier endpoint list:
// 1. Cloud Tunnel URLs -> 2. Dynamic DNS -> 3. External WAN IP -> 4. Local/VPN IPs -> 5. 127.0.0.1.
func buildOrderedEndpoints(
	scheme string,
	port int,
	netCfg NCShareNetworkConfig,
	tunnelURLs []string,
	namedTunnelActive bool,
	wanIP string,
) (endpoints []string, tunnelURL string, directURL string) {
	return buildOrderedEndpointsWithExtraLocalIPs(scheme, port, netCfg, tunnelURLs, namedTunnelActive, wanIP, nil)
}

func buildOrderedEndpointsWithExtraLocalIPs(
	scheme string,
	port int,
	netCfg NCShareNetworkConfig,
	tunnelURLs []string,
	namedTunnelActive bool,
	wanIP string,
	extraLocalIPs []string,
) (endpoints []string, tunnelURL string, directURL string) {
	seen := make(map[string]bool)
	addEP := func(ep string) bool {
		ep = strings.TrimRight(strings.TrimSpace(ep), "/")
		if ep == "" || seen[ep] {
			return false
		}
		seen[ep] = true
		endpoints = append(endpoints, ep)
		return true
	}

	// Tier 1: Cloud Tunnel URL(s)
	for _, u := range tunnelURLs {
		if addEP(u) && tunnelURL == "" {
			tunnelURL = strings.TrimRight(strings.TrimSpace(u), "/")
		}
	}
	if namedTunnelActive && netCfg.PublicHost != "" {
		namedURL := normalizePublicTunnelURL(netCfg.PublicHost)
		if addEP(namedURL) && tunnelURL == "" {
			tunnelURL = namedURL
		}
	}

	var tier2To4 []string

	// Tier 2: Dynamic DNS (PublicHost)
	if netCfg.PublicHost != "" {
		ddnsEP := formatDDNSEndpoint(scheme, netCfg.PublicHost, port)
		if ddnsEP != "" {
			addEP(ddnsEP)
			tier2To4 = append(tier2To4, ddnsEP)
		}
	}

	// Tier 3: External WAN IP
	if netCfg.IncludePublicIP && strings.TrimSpace(wanIP) != "" {
		wanEP := fmt.Sprintf("%s://%s", scheme, net.JoinHostPort(strings.TrimSpace(wanIP), strconv.Itoa(port)))
		addEP(wanEP)
		tier2To4 = append(tier2To4, wanEP)
	}

	// Tier 4: Local / VPN IPs (non-loopback)
	localEPs := getLocalEndpoints(port, scheme)
	loopbackEP := fmt.Sprintf("%s://127.0.0.1:%d", scheme, port)
	for _, ep := range localEPs {
		if ep == loopbackEP {
			continue
		}
		addEP(ep)
		tier2To4 = append(tier2To4, ep)
	}
	for _, extraIP := range extraLocalIPs {
		trimmed := strings.TrimSpace(extraIP)
		if trimmed == "" {
			continue
		}
		ip := net.ParseIP(trimmed)
		if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.To4() == nil {
			continue
		}
		extraEP := fmt.Sprintf("%s://%s", scheme, net.JoinHostPort(ip.String(), strconv.Itoa(port)))
		if addEP(extraEP) {
			tier2To4 = append(tier2To4, extraEP)
		}
	}

	// Tier 5: Loopback fallback
	addEP(loopbackEP)

	if len(tier2To4) > 0 {
		directURL = tier2To4[0]
	}

	return endpoints, tunnelURL, directURL
}

// setupShareNetworking runs tunnel startup, WAN IP discovery, Tailscale IP discovery, and UPnP mapping concurrently outside m.mu.
func setupShareNetworking(
	parentCtx context.Context,
	port int,
	scheme string,
	useTunnel bool,
	netCfg NCShareNetworkConfig,
	discoverIPFn func(ctx context.Context) (string, error),
	tryUPnPFn func(ctx context.Context) (string, bool),
	tunnelTimeout time.Duration,
) shareNetworkResult {
	return setupShareNetworkingEx(parentCtx, port, scheme, useTunnel, netCfg, discoverIPFn, tryUPnPFn, tunnelTimeout, false)
}

func setupShareNetworkingEx(
	parentCtx context.Context,
	port int,
	scheme string,
	useTunnel bool,
	netCfg NCShareNetworkConfig,
	discoverIPFn func(ctx context.Context) (string, error),
	tryUPnPFn func(ctx context.Context) (string, bool),
	tunnelTimeout time.Duration,
	requirePublicTunnel bool,
) shareNetworkResult {
	tunnelMgr := NewTunnelManager(port, scheme)
	var namedProv *CloudflareNamedTunnelProvider

	buildTSProvider := func() TunnelProvider {
		tsProv := tailscaleProviderFactory(scheme, netCfg.TailscaleAuthKey)
		if tsProv != nil && requirePublicTunnel {
			if typedTS, ok := tsProv.(*TailscaleFunnelProvider); ok {
				typedTS.WithRequirePublic(true)
			}
		}
		return tsProv
	}

	buildCFProviders := func() []TunnelProvider {
		if netCfg.CloudflareToken != "" {
			namedProv = NewCloudflareNamedTunnelProvider(netCfg.CloudflareToken, scheme).
				WithPublicHost(netCfg.PublicHost)
			return []TunnelProvider{namedProv}
		}
		return []TunnelProvider{
			cloudflareTunnelFactory(scheme),
			sshTunnelFactory(scheme),
		}
	}

	if useTunnel {
		mode := normalizeTunnelProviderMode(netCfg.TunnelProvider)
		switch mode {
		case "tailscale":
			if tsProv := buildTSProvider(); tsProv != nil {
				tunnelMgr.AddProvider(tsProv)
			}
		case "cloudflare":
			for _, cfProv := range buildCFProviders() {
				tunnelMgr.AddProvider(cfProv)
			}
		case "both":
			tsProv := buildTSProvider()
			cfProvs := buildCFProviders()
			if tsProv != nil {
				tunnelMgr.AddProvider(tsProv)
			}
			if len(cfProvs) > 0 && cfProvs[0] != nil {
				tunnelMgr.AddProvider(cfProvs[0])
			}
			// Include SSH fallback only when neither Tailscale nor cloudflared is available.
			tsAvail := tsProv != nil && tsProv.IsAvailable()
			cfAvail := len(cfProvs) > 0 && cfProvs[0] != nil && cfProvs[0].IsAvailable()
			if !tsAvail && !cfAvail && len(cfProvs) > 1 && cfProvs[1] != nil {
				tunnelMgr.AddProvider(cfProvs[1])
			}
		default: // "auto": Tailscale Funnel -> Cloudflare -> SSH
			cfProvs := buildCFProviders()
			tsProv := buildTSProvider()
			if tsProv != nil {
				tunnelMgr.AddProvider(NewPriorityFallbackProvider(scheme, tsProv, cfProvs...))
			} else {
				for _, cfProv := range cfProvs {
					tunnelMgr.AddProvider(cfProv)
				}
			}
		}
	}

	var wg sync.WaitGroup
	var resMu sync.Mutex
	var tunnelURLs []string
	var wanIP string
	var extraLocalIPs []string
	var upnpExtIP string
	var upnpMappedHere bool
	var namedTunnelActive bool

	isLANOnlyWebLink := requirePublicTunnel && !useTunnel

	// Collect userspace Tailscale IPs (if logged in) concurrently so Tier 4 includes 100.x.x.x even without OS TUN interface.
	if !isLANOnlyWebLink && tailscaleStatusQueryFunc != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tsCtx, tsCancel := context.WithTimeout(parentCtx, 1500*time.Millisecond)
			defer tsCancel()
			st := tailscaleStatusQueryFunc(tsCtx)
			if st.LoggedIn && len(st.TailscaleIPs) > 0 {
				if port > 0 && ensureTailnetForwarderFunc != nil {
					_ = ensureTailnetForwarderFunc(port)
				}
				resMu.Lock()
				extraLocalIPs = append(extraLocalIPs, st.TailscaleIPs...)
				resMu.Unlock()
			}
		}()
	}

	if useTunnel {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tCtx, tCancel := context.WithTimeout(parentCtx, tunnelTimeout)
			defer tCancel()
			_, _ = tunnelMgr.Start(tCtx)
			urls := tunnelMgr.GetTunnelURLs()

			namedRunning := false
			if namedProv != nil {
				namedProv.mu.Lock()
				namedRunning = namedProv.running
				namedProv.mu.Unlock()
			}

			resMu.Lock()
			tunnelURLs = urls
			namedTunnelActive = namedRunning
			resMu.Unlock()
		}()
	}

	if !isLANOnlyWebLink && netCfg.IncludePublicIP && discoverIPFn != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ipCtx, ipCancel := context.WithTimeout(parentCtx, defaultPublicIPTimeout)
			defer ipCancel()
			if ip, err := discoverIPFn(ipCtx); err == nil && ip != "" {
				resMu.Lock()
				wanIP = ip
				resMu.Unlock()
			}
		}()
	}

	if !isLANOnlyWebLink && netCfg.EnableUPnP && tryUPnPFn != nil && port > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			uCtx, uCancel := context.WithTimeout(parentCtx, 3500*time.Millisecond)
			defer uCancel()
			if extIP, mapped := tryUPnPFn(uCtx); mapped {
				resMu.Lock()
				upnpMappedHere = true
				upnpExtIP = extIP
				resMu.Unlock()
			}
		}()
	}

	wg.Wait()

	effectiveWANIP := wanIP
	if effectiveWANIP == "" && !isLANOnlyWebLink && netCfg.IncludePublicIP && upnpExtIP != "" {
		effectiveWANIP = upnpExtIP
	}

	endpointNetCfg := netCfg
	if isLANOnlyWebLink {
		endpointNetCfg.IncludePublicIP = false
		endpointNetCfg.PublicHost = ""
	}

	endpoints, tunnelURL, directURL := buildOrderedEndpointsWithExtraLocalIPs(
		scheme,
		port,
		endpointNetCfg,
		tunnelURLs,
		namedTunnelActive,
		effectiveWANIP,
		extraLocalIPs,
	)

	return shareNetworkResult{
		tunnelMgr:      tunnelMgr,
		endpoints:      endpoints,
		tunnelURL:      tunnelURL,
		directURL:      directURL,
		upnpMappedHere: upnpMappedHere,
	}
}

// ---------------------------------------------------------
// Share Creation & Management
// ---------------------------------------------------------

func resolveShareHostName(requested string) string {
	trimmed := strings.TrimSpace(requested)
	if trimmed != "" {
		return trimmed
	}
	if h, err := os.Hostname(); err == nil {
		return strings.TrimSpace(h)
	}
	return ""
}

// CreateShare starts hosting a local folder and generates its magnet link.
func isPrivateTailnetEndpoint(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return ip != nil && isTailscaleCGNAT(ip)
}

func isPublicHTTPSHostnameEndpoint(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" {
		return false
	}
	return net.ParseIP(u.Hostname()) == nil
}

func isPrivateLANEndpoint(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return ip != nil && ip.IsPrivate() && !isTailscaleCGNAT(ip)
}

func isLoopbackEndpoint(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return ip != nil && ip.IsLoopback()
}

func buildWebShareURL(useTunnel bool, tunnelURL, directURL string, endpoints []string, shareID, token string) string {
	var base string
	if !useTunnel {
		for _, ep := range endpoints {
			if isPrivateLANEndpoint(ep) {
				base = strings.TrimRight(strings.TrimSpace(ep), "/")
				break
			}
		}
		if base == "" && isPrivateLANEndpoint(directURL) {
			base = strings.TrimRight(strings.TrimSpace(directURL), "/")
		}
		if base == "" {
			for _, ep := range endpoints {
				if isLoopbackEndpoint(ep) {
					base = strings.TrimRight(strings.TrimSpace(ep), "/")
					break
				}
			}
		}
	} else {
		base = strings.TrimRight(strings.TrimSpace(tunnelURL), "/")
		if base == "" || isPrivateTailnetEndpoint(base) {
			for _, ep := range endpoints {
				if isPublicHTTPSHostnameEndpoint(ep) {
					base = strings.TrimRight(strings.TrimSpace(ep), "/")
					break
				}
			}
		}
	}

	if base == "" && !isPrivateTailnetEndpoint(directURL) {
		base = strings.TrimRight(strings.TrimSpace(directURL), "/")
	}
	if base == "" {
		for _, ep := range endpoints {
			if !isPrivateTailnetEndpoint(ep) {
				base = strings.TrimRight(strings.TrimSpace(ep), "/")
				break
			}
		}
	}
	if base == "" && len(endpoints) > 0 {
		base = strings.TrimRight(strings.TrimSpace(endpoints[0]), "/")
	}
	if base == "" {
		return ""
	}
	return fmt.Sprintf("%s/d/%s?t=%s", base, url.PathEscape(shareID), url.QueryEscape(token))
}

func resolveShareKind(raw string) (string, error) {
	kind := strings.ToLower(strings.TrimSpace(raw))
	if kind == "" {
		return NCShareKindMagnet, nil
	}
	if kind != NCShareKindMagnet && kind != NCShareKindWebLink {
		return "", fmt.Errorf("invalid share kind: %s", raw)
	}
	return kind, nil
}

// CreateShare initializes and launches a new local folder (magnet) or file/folder (weblink) share.
func (m *NCShareHostManager) CreateShare(req NCShareCreateRequest) (*NCShareInfo, error) {
	if req.LocalPath == "" {
		return nil, errors.New("local path cannot be empty")
	}

	shareKind, err := resolveShareKind(req.ShareKind)
	if err != nil {
		return nil, err
	}

	// Verify local path exists
	absPath, err := filepath.Abs(req.LocalPath)
	if err != nil {
		return nil, fmt.Errorf("invalid path: %w", err)
	}
	canonicalPath, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return nil, fmt.Errorf("shared path does not exist: %w", err)
	}
	fi, err := os.Stat(canonicalPath)
	if err != nil {
		return nil, fmt.Errorf("shared path does not exist: %w", err)
	}

	isFile := !fi.IsDir()
	if shareKind == NCShareKindMagnet {
		if !fi.IsDir() {
			return nil, errors.New("shared path must be an existing directory")
		}
	} else {
		if !fi.IsDir() && !fi.Mode().IsRegular() {
			return nil, errors.New("shared path must be an existing file or directory")
		}
	}

	// Validate permission
	perm := req.Permission
	if shareKind == NCShareKindWebLink {
		perm = NCSharePermRO
	} else if perm == "" {
		perm = NCSharePermRO
	} else if !IsValidPermission(perm) {
		return nil, ErrInvalidPermission
	}

	m.mu.Lock()
	if m.closed || m.ctx.Err() != nil {
		err := m.closedErr()
		m.mu.Unlock()
		return nil, err
	}
	if m.forcePersistent {
		req.Persistent = true
	}
	m.inFlight.Add(1)
	defer m.inFlight.Done()
	m.mu.Unlock()

	// Ensure server is running (binding 0.0.0.0:<FixedPort> or 0.0.0.0:0)
	if err := m.StartServer(""); err != nil {
		return nil, err
	}

	m.mu.RLock()
	if m.closed || m.ctx.Err() != nil {
		err := m.closedErr()
		m.mu.RUnlock()
		return nil, err
	}
	port := m.port
	useTLS := m.useTLS
	fingerprint := m.fingerprint
	netCfg := m.netConfig
	discoverIPFn := m.discoverPublicIPFunc
	upnpAddFn := m.upnpAddFunc
	upnpDelFn := m.upnpDeleteFunc
	parentCtx := m.ctx
	if shareKind == NCShareKindMagnet {
		if existingID, exists := m.sharesByPath[canonicalPath]; exists {
			if existing, ok := m.shares[existingID]; ok {
				m.mu.RUnlock()
				info := existing.ToShareInfo()
				return &info, nil
			}
		}
	}
	if port <= 0 {
		m.mu.RUnlock()
		return nil, errors.New("server listener not active")
	}
	m.mu.RUnlock()

	shareID := "nc-" + randHex(6) // 16-char identifier
	token := randHex(32)          // 256-bit entropy

	name := req.Name
	if name == "" {
		name = filepath.Base(canonicalPath)
	}
	hostName := resolveShareHostName(req.HostName)

	var pinHash string
	var pinSalt string
	hasPIN := false
	if req.PIN != "" {
		hasPIN = true
		pinSalt = randHex(8)
		pinHash = HashPIN(req.PIN, pinSalt)
	}

	var expiresAt *time.Time
	if shareKind == NCShareKindWebLink {
		expMin := req.ExpiresInMin
		if expMin == 0 {
			expMin = DefaultWebLinkExpiresMin
		}
		if expMin > 0 {
			exp := time.Now().Add(time.Duration(expMin) * time.Minute)
			expiresAt = &exp
		}
	} else if req.ExpiresInMin > 0 {
		exp := time.Now().Add(time.Duration(req.ExpiresInMin) * time.Minute)
		expiresAt = &exp
	}

	maxDownloads := 0
	if shareKind == NCShareKindWebLink {
		switch {
		case req.MaxDownloads == 0:
			maxDownloads = DefaultWebLinkMaxDownloads
		case req.MaxDownloads < 0:
			maxDownloads = 0
		default:
			maxDownloads = req.MaxDownloads
		}
	}

	scheme := "http"
	if useTLS {
		scheme = "https"
	}

	// Run all network I/O (tunnels, public IP, UPnP) concurrently WITHOUT holding m.mu.
	netRes := setupShareNetworkingEx(
		parentCtx,
		port,
		scheme,
		req.EnableTunnel,
		netCfg,
		discoverIPFn,
		func(uCtx context.Context) (string, bool) {
			return m.tryAddUPnPMapping(uCtx, port, upnpAddFn, upnpDelFn)
		},
		6*time.Second,
		shareKind == NCShareKindWebLink,
	)

	var expUnix int64
	if expiresAt != nil {
		expUnix = expiresAt.Unix()
	}

	var magnetURI string
	var webURL string
	if shareKind == NCShareKindWebLink {
		webURL = buildWebShareURL(req.EnableTunnel, netRes.tunnelURL, netRes.directURL, netRes.endpoints, shareID, token)
	} else {
		payload := NCMagnetPayload{
			ShareID:     shareID,
			Token:       token,
			Fingerprint: fingerprint,
			Endpoints:   netRes.endpoints,
			Name:        name,
			HostName:    hostName,
			Permission:  perm,
			PINRequired: hasPIN,
			ExpiresAt:   expUnix,
			Version:     NCShareProtocolVersion,
		}

		magnetURI, err = FormatMagnetURI(payload, name)
		if err != nil {
			_ = netRes.tunnelMgr.Stop()
			if netRes.upnpMappedHere {
				m.releaseUPnPIfUnused(port, upnpDelFn)
			}
			return nil, fmt.Errorf("failed to format magnet uri: %w", err)
		}
	}

	inst := &NCShareHostInstance{
		ShareID:       shareID,
		LocalPath:     canonicalPath,
		Name:          name,
		HostName:      hostName,
		ShareKind:     shareKind,
		IsFile:        isFile,
		Token:         token,
		Permission:    perm,
		PIN:           req.PIN,
		PINHash:       pinHash,
		PINSalt:       pinSalt,
		PINRequired:   hasPIN,
		Port:          port,
		UseTunnel:     req.EnableTunnel,
		Persistent:    req.Persistent,
		CreatedAt:     time.Now(),
		ExpiresAt:     expiresAt,
		MaxDownloads:  maxDownloads,
		MaxUploadMB:   req.MaxUploadMB,
		MagnetURI:     magnetURI,
		WebURL:        webURL,
		DirectURL:     netRes.directURL,
		TunnelURL:     netRes.tunnelURL,
		TunnelMgr:     netRes.tunnelMgr,
		SessionPasses: make(map[string]time.Time),
		Sessions:      make(map[string]*NCShareSession),
		ClientSess:    make(map[string]string),
		RevokedIDs:    make(map[string]bool),
	}

	m.mu.Lock()
	if m.closed || m.ctx.Err() != nil {
		err := m.closedErr()
		m.mu.Unlock()
		_ = netRes.tunnelMgr.Stop()
		if netRes.upnpMappedHere {
			m.releaseUPnPIfUnused(port, upnpDelFn)
		}
		return nil, err
	}
	// Re-check if another concurrent CreateShare registered the same path while we were starting tunnels (magnet only)
	if shareKind == NCShareKindMagnet {
		if existingID, exists := m.sharesByPath[canonicalPath]; exists {
			if existing, ok := m.shares[existingID]; ok {
				m.mu.Unlock()
				_ = netRes.tunnelMgr.Stop()
				info := existing.ToShareInfo()
				return &info, nil
			}
		}
		m.sharesByPath[canonicalPath] = shareID
	}
	m.shares[shareID] = inst
	m.sharesByToken[token] = shareID

	if req.Persistent {
		_ = m.savePersistentSharesLocked()
	}
	m.mu.Unlock()

	m.activityBuffer.Add(NCShareActivityEvent{
		ShareID:   shareID,
		Action:    NCShareActionConnect,
		Status:    NCShareStatusCompleted,
		Path:      "/",
		Timestamp: time.Now(),
	})

	info := inst.ToShareInfo()
	m.emitShareLifecycle("created", info, "")
	return &info, nil
}

// UpdateShare modifies an active share's settings (permission, PIN, persistent).
func (m *NCShareHostManager) UpdateShare(shareID string, req NCShareUpdateRequest) (*NCShareInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, exists := m.shares[shareID]
	if !exists {
		return nil, ErrMissingShareID
	}

	inst.mu.Lock()
	if req.Permission != "" && IsValidPermission(req.Permission) {
		inst.Permission = req.Permission
	}
	if req.PIN != nil {
		if *req.PIN == "" {
			inst.PIN = ""
			inst.PINHash = ""
			inst.PINSalt = ""
			inst.PINRequired = false
		} else {
			inst.PIN = *req.PIN
			inst.PINSalt = randHex(8)
			inst.PINHash = HashPIN(*req.PIN, inst.PINSalt)
			inst.PINRequired = true
		}
	} else if req.HasPIN != nil && !*req.HasPIN {
		inst.PIN = ""
		inst.PINHash = ""
		inst.PINSalt = ""
		inst.PINRequired = false
	}
	if req.MaxUploadMB != nil && *req.MaxUploadMB >= 0 {
		inst.MaxUploadMB = *req.MaxUploadMB
	}
	if req.MaxDownloads != nil {
		if *req.MaxDownloads < 0 {
			inst.MaxDownloads = 0
		} else {
			inst.MaxDownloads = *req.MaxDownloads
		}
	}
	if req.ExpiresInMin != nil {
		if *req.ExpiresInMin < 0 {
			inst.ExpiresAt = nil
		} else if *req.ExpiresInMin > 0 {
			exp := time.Now().Add(time.Duration(*req.ExpiresInMin) * time.Minute)
			inst.ExpiresAt = &exp
		}
	}
	if req.Persistent != nil {
		inst.Persistent = *req.Persistent
	}
	isPersistent := inst.Persistent
	inst.mu.Unlock()

	if isPersistent {
		_ = m.savePersistentSharesLocked()
	}

	info := inst.ToShareInfo()
	return &info, nil
}

// StopShare shuts down and removes a specific share (by ID or local path), cleaning up UPnP mapping when the last share stops.
func (m *NCShareHostManager) StopShare(shareID string) error {
	m.mu.Lock()
	inst, exists := m.shares[shareID]
	if !exists {
		if mappedID, ok := m.sharesByPath[shareID]; ok {
			shareID = mappedID
			inst, exists = m.shares[shareID]
		} else if abs, err := filepath.Abs(shareID); err == nil {
			canonPath := abs
			if canon, err := filepath.EvalSymlinks(abs); err == nil {
				canonPath = canon
			}
			if mappedID, ok := m.sharesByPath[canonPath]; ok {
				shareID = mappedID
				inst, exists = m.shares[shareID]
			}
		}
	}
	if !exists {
		m.mu.Unlock()
		return nil
	}

	stoppedInfo := inst.ToShareInfo()
	delete(m.shares, shareID)
	if m.sharesByPath[inst.LocalPath] == shareID {
		delete(m.sharesByPath, inst.LocalPath)
	}
	delete(m.sharesByToken, inst.Token)
	inst.stopTransfers()

	if inst.ShareKind == NCShareKindWebLink {
		entry := archiveEntryFromInstance(inst, NCWebLinkArchiveReasonStopped, time.Now())
		m.appendWebLinkArchiveLocked(entry)
	}

	_ = m.savePersistentSharesLocked()
	tunnelMgr := inst.TunnelMgr

	var upnpPort int
	var upnpDel func(ctx context.Context, externalPort int, protocol string) error
	var delGen uint64
	if len(m.shares) == 0 && m.upnpMappedPort > 0 {
		upnpPort = m.upnpMappedPort
		upnpDel = m.upnpDeleteFunc
		m.upnpMappedPort = 0
		m.upnpGen++
		delGen = m.upnpGen
	}
	if tunnelMgr != nil || upnpPort > 0 {
		m.inFlight.Add(1)
		defer m.inFlight.Done()
	}
	m.mu.Unlock()

	if tunnelMgr != nil {
		_ = tunnelMgr.Stop()
	}

	if upnpPort > 0 && upnpDel != nil {
		m.deleteUPnPIfNotSuperseded(upnpPort, delGen, upnpDel)
	}

	m.activityBuffer.Add(NCShareActivityEvent{
		ShareID:   shareID,
		Action:    NCShareActionDisconnect,
		Status:    NCShareStatusCompleted,
		Path:      "/",
		Timestamp: time.Now(),
	})
	m.emitShareLifecycle("stopped", stoppedInfo, "stopped")

	return nil
}

// StopAllShares stops all hosted shares simultaneously and cleans up any active UPnP mapping.
func (m *NCShareHostManager) StopAllShares() error {
	m.mu.Lock()
	var tunnelMgrs []*TunnelManager
	now := time.Now()
	for shareID, inst := range m.shares {
		if inst.TunnelMgr != nil {
			tunnelMgrs = append(tunnelMgrs, inst.TunnelMgr)
		}
		if inst.ShareKind == NCShareKindWebLink {
			m.appendWebLinkArchiveLocked(archiveEntryFromInstance(inst, NCWebLinkArchiveReasonStopped, now))
		}
		delete(m.shares, shareID)
		inst.stopTransfers()
	}

	m.sharesByPath = make(map[string]string)
	m.sharesByToken = make(map[string]string)
	_ = m.savePersistentSharesLocked()

	upnpPort := m.upnpMappedPort
	upnpDel := m.upnpDeleteFunc
	var delGen uint64
	if upnpPort > 0 {
		m.upnpMappedPort = 0
		m.upnpGen++
		delGen = m.upnpGen
	}
	if len(tunnelMgrs) > 0 || upnpPort > 0 {
		m.inFlight.Add(1)
		defer m.inFlight.Done()
	}
	m.mu.Unlock()

	for _, tm := range tunnelMgrs {
		_ = tm.Stop()
	}

	if upnpPort > 0 && upnpDel != nil {
		m.deleteUPnPIfNotSuperseded(upnpPort, delGen, upnpDel)
	}

	return nil
}

// GetShares enumerates all active local shares.
func (m *NCShareHostManager) GetShares() []NCShareInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var result []NCShareInfo
	for _, inst := range m.shares {
		result = append(result, inst.ToShareInfo())
	}
	return result
}

// GetShare retrieves an active share instance by ID.
func (m *NCShareHostManager) GetShare(shareID string) (*NCShareHostInstance, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	inst, ok := m.shares[shareID]
	return inst, ok
}

// GetShareStatus returns detailed status, active guests, and activity logs.
func (m *NCShareHostManager) GetShareStatus(pathOrShareID string) (*NCShareDetailedStatus, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var inst *NCShareHostInstance
	if s, ok := m.shares[pathOrShareID]; ok {
		inst = s
	} else if id, ok := m.sharesByPath[pathOrShareID]; ok {
		inst = m.shares[id]
	}

	if inst == nil {
		return nil, errors.New("share not found")
	}

	inst.mu.RLock()
	var sessions []NCShareSession
	for _, sess := range inst.Sessions {
		sessions = append(sessions, *sess)
	}
	inst.mu.RUnlock()

	events := m.activityBuffer.GetRecent(inst.ShareID, 50)

	return &NCShareDetailedStatus{
		ShareInfo:    inst.ToShareInfo(),
		Sessions:     sessions,
		RecentEvents: events,
	}, nil
}

// GetRecentActivity returns up to limit recent activity events, optionally filtered by shareID.
func (m *NCShareHostManager) GetRecentActivity(shareID string, limit int) []NCShareActivityEvent {
	if m == nil || m.activityBuffer == nil {
		return nil
	}
	return m.activityBuffer.GetRecent(shareID, limit)
}

func normalizeShareMatchPath(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	clean := filepath.Clean(trimmed)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	if canon, err := filepath.EvalSymlinks(clean); err == nil {
		clean = canon
	}
	if runtime.GOOS == "windows" {
		clean = strings.ToLower(clean)
	}
	return clean
}

// AnnotateEntriesFromShares annotates directory/file entries using a caller-supplied share list
// (from either the in-process NCShareHostManager or the 24/7 background service over IPC).
func AnnotateEntriesFromShares(entries []FileEntry, shares []NCShareInfo) []FileEntry {
	if len(entries) == 0 || len(shares) == 0 {
		return entries
	}

	magnetByPath := make(map[string]NCShareInfo)
	webLinksByPath := make(map[string][]NCShareInfo)
	for _, s := range shares {
		key := normalizeShareMatchPath(s.LocalPath)
		if key == "" {
			continue
		}
		kind := s.ShareKind
		if kind == "" {
			kind = NCShareKindMagnet
		}
		if kind == NCShareKindWebLink {
			webLinksByPath[key] = append(webLinksByPath[key], s)
		} else if _, exists := magnetByPath[key]; !exists {
			magnetByPath[key] = s
		}
	}

	if len(magnetByPath) == 0 && len(webLinksByPath) == 0 {
		return entries
	}

	for i := range entries {
		key := normalizeShareMatchPath(entries[i].FullPath)
		if key == "" {
			continue
		}
		if entries[i].IsDir {
			if info, ok := magnetByPath[key]; ok {
				entries[i].IsShared = true
				entries[i].ShareID = info.ShareID
				entries[i].ShareActiveCount = info.ActiveGuests
			}
		}
		if list := webLinksByPath[key]; len(list) > 0 {
			entries[i].WebLinkShared = true
			entries[i].WebLinkShareID = list[0].ShareID
			entries[i].WebLinkCount = len(list)
		}
	}
	return entries
}

// AnnotateEntries annotates directory entries with their active NCShare status.
func (m *NCShareHostManager) AnnotateEntries(entries []FileEntry) []FileEntry {
	if len(entries) == 0 {
		return entries
	}
	return AnnotateEntriesFromShares(entries, m.GetShares())
}

// KickSession revokes a guest session, cancels ongoing transfers, and blocks subsequent requests.
func (m *NCShareHostManager) KickSession(shareID string, sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, exists := m.shares[shareID]
	if !exists {
		return errors.New("share not found")
	}

	inst.mu.Lock()
	sess, ok := inst.Sessions[sessionID]
	if !ok {
		inst.mu.Unlock()
		return errors.New("session not found")
	}

	sess.Revoked = true
	for _, t := range inst.transfers {
		if t.sessionID == sessionID {
			inst.abortTransferLocked(t)
		}
	}
	if sess.ClientID != "" {
		inst.RevokedIDs[sess.ClientID] = true
	}
	inst.mu.Unlock()

	m.activityBuffer.Add(NCShareActivityEvent{
		ShareID:    shareID,
		ClientID:   sess.ClientID,
		ClientName: sess.ClientName,
		RemoteIP:   sess.RemoteIP,
		Action:     NCShareActionDisconnect,
		Status:     NCShareStatusBlocked,
		ErrorMsg:   "session kicked by host",
		Timestamp:  time.Now(),
	})

	return nil
}

// ---------------------------------------------------------
// Persistent Storage (nc_shares.json)
// ---------------------------------------------------------

func (m *NCShareHostManager) savePersistentSharesLocked() error {
	var states []NCShareState
	for _, inst := range m.shares {
		inst.mu.RLock()
		if !inst.Persistent {
			inst.mu.RUnlock()
			continue
		}
		kind := inst.ShareKind
		if kind == "" {
			kind = NCShareKindMagnet
		}
		var downloadsCopy []NCWebLinkDownloadEvent
		if len(inst.Downloads) > 0 {
			downloadsCopy = make([]NCWebLinkDownloadEvent, len(inst.Downloads))
			copy(downloadsCopy, inst.Downloads)
		}
		state := NCShareState{
			ID:            inst.ShareID,
			LocalPath:     inst.LocalPath,
			Name:          inst.Name,
			HostName:      inst.HostName,
			ShareKind:     kind,
			IsFile:        inst.IsFile,
			Token:         inst.Token,
			Permission:    inst.Permission,
			PINHash:       inst.PINHash,
			PINSalt:       inst.PINSalt,
			PINRequired:   inst.PINRequired,
			Port:          inst.Port,
			UseTunnel:     inst.UseTunnel,
			Persistent:    inst.Persistent,
			CreatedAt:     inst.CreatedAt,
			ExpiresAt:     inst.ExpiresAt,
			MaxDownloads:  inst.MaxDownloads,
			DownloadCount: inst.DownloadCount,
			Downloads:     downloadsCopy,
			SessionPasses: cloneActiveSessionPasses(inst.SessionPasses, time.Now()),
			MaxUploadMB:   inst.MaxUploadMB,
		}
		inst.mu.RUnlock()
		states = append(states, state)
	}

	storageFile := NCShareStorageFile{
		Version: 1,
		Shares:  states,
	}

	data, err := json.MarshalIndent(storageFile, "", "  ")
	if err != nil {
		return err
	}

	targetFile := m.storagePath
	if targetFile == "" {
		targetFile = appdir.Path("nc_shares.json")
	}

	cb := m.logger
	if err := fsutil.WriteFileAtomic(targetFile, data, 0600); err != nil {
		if cb != nil {
			cb("ERROR", i18n.Tf("log_ncshare_server_001", "NCShare: nc_shares.json kaydedilemedi (%s): %v", targetFile, err))
		}
		return err
	}
	return nil
}

// LoadPersistentShares loads persistent shares from disk and re-establishes them.
func (m *NCShareHostManager) LoadPersistentShares() ([]*NCShareHostInstance, error) {
	m.mu.Lock()
	if m.closed || m.ctx.Err() != nil {
		err := m.closedErr()
		m.mu.Unlock()
		return nil, err
	}
	m.inFlight.Add(1)
	defer m.inFlight.Done()
	targetFile := m.storagePath
	m.mu.Unlock()

	if targetFile == "" {
		targetFile = appdir.Path("nc_shares.json")
	}

	data, err := os.ReadFile(targetFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		m.logMsg("ERROR", i18n.Tf("log_ncshare_server_002", "NCShare: nc_shares.json okunamadı (%s): %v", targetFile, err))
		return nil, err
	}

	var storageFile NCShareStorageFile
	if err := json.Unmarshal(data, &storageFile); err != nil {
		m.logMsg("ERROR", i18n.Tf("log_ncshare_server_003", "NCShare: nc_shares.json ayrıştırılamadı (%s): %v", targetFile, err))
		return nil, err
	}

	type validPersistentEntry struct {
		state         NCShareState
		canonicalPath string
	}
	validEntries := make([]validPersistentEntry, 0, len(storageFile.Shares))
	var prunedWebLinks []NCWebLinkArchiveEntry
	now := time.Now()
	for _, state := range storageFile.Shares {
		shareKind, err := resolveShareKind(state.ShareKind)
		if err != nil {
			m.logMsg("WARNING", i18n.Tf("log_ncshare_server_004", "NCShare: Geçersiz paylaşım türü atlandı (%s / %s): %v", state.Name, state.ID, err))
			continue
		}
		state.ShareKind = shareKind
		// Prune expired
		if state.ExpiresAt != nil && now.After(*state.ExpiresAt) {
			if shareKind == NCShareKindWebLink {
				prunedWebLinks = append(prunedWebLinks, archiveEntryFromState(state, NCWebLinkArchiveReasonExpired, now))
			}
			m.logMsg("INFO", i18n.Tf("log_ncshare_server_005", "NCShare: Süresi dolmuş kalıcı paylaşım atlandı/arşivlendi: '%s' (%s)", state.Name, state.ID))
			continue
		}
		// Prune exhausted weblinks (unless an active folder session pass still grants access)
		if shareKind == NCShareKindWebLink && state.MaxDownloads > 0 && state.DownloadCount >= state.MaxDownloads && latestActiveSessionPass(state.SessionPasses, now) == nil {
			prunedWebLinks = append(prunedWebLinks, archiveEntryFromState(state, NCWebLinkArchiveReasonLimitReached, now))
			m.logMsg("INFO", i18n.Tf("log_ncshare_server_006", "NCShare: İndirme limiti dolmuş Web Link arşivlendi: '%s' (%s)", state.Name, state.ID))
			continue
		}
		// Prune non-existent paths
		absPath, err := filepath.Abs(state.LocalPath)
		if err != nil {
			m.logMsg("WARNING", i18n.Tf("log_ncshare_server_007", "NCShare: Paylaşım yerel yolu çözümlenemedi (%s -> %s): %v", state.Name, state.LocalPath, err))
			continue
		}
		canonicalPath, err := filepath.EvalSymlinks(absPath)
		if err != nil {
			m.logMsg("WARNING", i18n.Tf("log_ncshare_server_008", "NCShare: Paylaşılan yerel yol bulunamadı veya erişilemiyor (%s -> %s): %v", state.Name, state.LocalPath, err))
			continue
		}
		fi, err := os.Stat(canonicalPath)
		if err != nil {
			m.logMsg("WARNING", i18n.Tf("log_ncshare_server_009", "NCShare: Paylaşılan yerel yol okunamadı (%s -> %s): %v", state.Name, canonicalPath, err))
			continue
		}
		if shareKind == NCShareKindMagnet && !fi.IsDir() {
			m.logMsg("WARNING", i18n.Tf("log_ncshare_server_010", "NCShare: Klasör paylaşımı artık bir dizin değil, atlandı (%s -> %s)", state.Name, canonicalPath))
			continue
		}
		if shareKind == NCShareKindWebLink {
			if !fi.IsDir() && !fi.Mode().IsRegular() {
				m.logMsg("WARNING", i18n.Tf("log_ncshare_server_011", "NCShare: Web Link dosya türü geçersiz, atlandı (%s -> %s)", state.Name, canonicalPath))
				continue
			}
			state.IsFile = !fi.IsDir()
		}
		validEntries = append(validEntries, validPersistentEntry{
			state:         state,
			canonicalPath: canonicalPath,
		})
	}

	if len(prunedWebLinks) > 0 {
		m.mu.Lock()
		for _, entry := range prunedWebLinks {
			m.appendWebLinkArchiveLocked(entry)
		}
		if len(validEntries) == 0 {
			_ = m.savePersistentSharesLocked()
		}
		m.mu.Unlock()
	}

	if len(validEntries) == 0 {
		return nil, nil
	}

	m.mu.RLock()
	needSavedPort := m.server == nil && m.netConfig.FixedPort == 0
	m.mu.RUnlock()

	var startErr error
	if needSavedPort {
		for _, entry := range validEntries {
			if entry.state.Port >= 1 && entry.state.Port <= 65535 {
				startErr = m.StartServer(fmt.Sprintf("0.0.0.0:%d", entry.state.Port))
				break
			}
		}
		if startErr != nil || m.Port() == 0 {
			if startErr != nil {
				m.logMsg("WARNING", i18n.Tf("log_ncshare_server_012", "NCShare: Önceki kayıtlı port açılamadı (%v); yedek porta geçiliyor...", startErr))
			}
			startErr = m.StartServer("")
		}
	} else {
		for attempt := 0; attempt < 4; attempt++ {
			startErr = m.StartServer("")
			if startErr == nil {
				break
			}
			if attempt < 3 {
				select {
				case <-m.ctx.Done():
					return nil, m.closedErr()
				case <-time.After(400 * time.Millisecond):
				}
			}
		}
		if startErr != nil && m.Port() == 0 {
			m.logMsg("WARNING", i18n.Tf("log_ncshare_server_013", "NCShare: Sabit port açılamadı (%v); geçici boş porta geçiliyor...", startErr))
			startErr = m.StartServer("0.0.0.0:0")
		}
	}
	if startErr != nil {
		m.logMsg("ERROR", i18n.Tf("log_ncshare_server_014", "NCShare: Kalıcı paylaşımlar için yerel sunucu başlatılamadı: %v", startErr))
		return nil, startErr
	}

	var loaded []*NCShareHostInstance
	for _, entry := range validEntries {
		state := entry.state
		canonicalPath := entry.canonicalPath

		m.mu.RLock()
		if m.closed || m.ctx.Err() != nil {
			err := m.closedErr()
			m.mu.RUnlock()
			return nil, err
		}
		if existing, ok := m.shares[state.ID]; ok {
			m.mu.RUnlock()
			loaded = append(loaded, existing)
			continue
		}
		if state.ShareKind == NCShareKindMagnet {
			if existingID, exists := m.sharesByPath[canonicalPath]; exists {
				if existing, ok := m.shares[existingID]; ok {
					m.mu.RUnlock()
					loaded = append(loaded, existing)
					continue
				}
			}
		}
		port := m.port
		useTLS := m.useTLS
		fingerprint := m.fingerprint
		netCfg := m.netConfig
		discoverIPFn := m.discoverPublicIPFunc
		upnpAddFn := m.upnpAddFunc
		upnpDelFn := m.upnpDeleteFunc
		parentCtx := m.ctx
		if port <= 0 {
			m.mu.RUnlock()
			return nil, errors.New("server listener not active")
		}
		m.mu.RUnlock()

		shareID := state.ID
		if shareID == "" {
			shareID = "nc-" + randHex(6)
		}
		token := state.Token
		if token == "" {
			token = randHex(32)
		}
		name := state.Name
		if name == "" {
			name = filepath.Base(canonicalPath)
		}
		hostName := resolveShareHostName(state.HostName)
		perm := state.Permission
		if !IsValidPermission(perm) {
			perm = NCSharePermRO
		}
		hasPIN := state.PINRequired || state.PINHash != ""

		scheme := "http"
		if useTLS {
			scheme = "https"
		}

		netRes := setupShareNetworkingEx(
			parentCtx,
			port,
			scheme,
			state.UseTunnel,
			netCfg,
			discoverIPFn,
			func(uCtx context.Context) (string, bool) {
				return m.tryAddUPnPMapping(uCtx, port, upnpAddFn, upnpDelFn)
			},
			15*time.Second,
			state.ShareKind == NCShareKindWebLink,
		)

		var expUnix int64
		if state.ExpiresAt != nil {
			expUnix = state.ExpiresAt.Unix()
		}

		var magnetURI string
		var webURL string
		if state.ShareKind == NCShareKindWebLink {
			webURL = buildWebShareURL(state.UseTunnel, netRes.tunnelURL, netRes.directURL, netRes.endpoints, shareID, token)
			perm = NCSharePermRO
		} else {
			payload := NCMagnetPayload{
				ShareID:     shareID,
				Token:       token,
				Fingerprint: fingerprint,
				Endpoints:   netRes.endpoints,
				Name:        name,
				HostName:    hostName,
				Permission:  perm,
				PINRequired: hasPIN,
				ExpiresAt:   expUnix,
				Version:     NCShareProtocolVersion,
			}

			magnetURI, err = FormatMagnetURI(payload, name)
			if err != nil {
				m.logMsg("WARNING", i18n.Tf("log_ncshare_server_015", "NCShare: Magnet URI oluşturulamadı (%s / %s): %v", name, shareID, err))
				_ = netRes.tunnelMgr.Stop()
				if netRes.upnpMappedHere {
					m.releaseUPnPIfUnused(port, upnpDelFn)
				}
				continue
			}
		}

		createdAt := state.CreatedAt
		if createdAt.IsZero() {
			createdAt = time.Now()
		}

		var downloadsCopy []NCWebLinkDownloadEvent
		if len(state.Downloads) > 0 {
			downloadsCopy = make([]NCWebLinkDownloadEvent, len(state.Downloads))
			copy(downloadsCopy, state.Downloads)
		}

		restoredPasses := cloneActiveSessionPasses(state.SessionPasses, now)
		if restoredPasses == nil {
			restoredPasses = make(map[string]time.Time)
		}

		inst := &NCShareHostInstance{
			ShareID:       shareID,
			LocalPath:     canonicalPath,
			Name:          name,
			HostName:      hostName,
			ShareKind:     state.ShareKind,
			IsFile:        state.IsFile,
			Token:         token,
			Permission:    perm,
			PINHash:       state.PINHash,
			PINSalt:       state.PINSalt,
			PINRequired:   hasPIN,
			Port:          port,
			UseTunnel:     state.UseTunnel,
			Persistent:    true,
			CreatedAt:     createdAt,
			ExpiresAt:     state.ExpiresAt,
			MaxDownloads:  state.MaxDownloads,
			DownloadCount: state.DownloadCount,
			Downloads:     downloadsCopy,
			SessionPasses: restoredPasses,
			MaxUploadMB:   state.MaxUploadMB,
			MagnetURI:     magnetURI,
			WebURL:        webURL,
			DirectURL:     netRes.directURL,
			TunnelURL:     netRes.tunnelURL,
			TunnelMgr:     netRes.tunnelMgr,
			Sessions:      make(map[string]*NCShareSession),
			ClientSess:    make(map[string]string),
			RevokedIDs:    make(map[string]bool),
		}

		m.mu.Lock()
		if m.closed || m.ctx.Err() != nil {
			err := m.closedErr()
			m.mu.Unlock()
			_ = netRes.tunnelMgr.Stop()
			if netRes.upnpMappedHere {
				m.releaseUPnPIfUnused(port, upnpDelFn)
			}
			return nil, err
		}
		if existing, ok := m.shares[shareID]; ok {
			m.mu.Unlock()
			_ = netRes.tunnelMgr.Stop()
			loaded = append(loaded, existing)
			continue
		}
		if state.ShareKind == NCShareKindMagnet {
			if existingID, exists := m.sharesByPath[canonicalPath]; exists {
				if existing, ok := m.shares[existingID]; ok {
					m.mu.Unlock()
					_ = netRes.tunnelMgr.Stop()
					loaded = append(loaded, existing)
					continue
				}
			}
			m.sharesByPath[canonicalPath] = shareID
		}

		m.shares[shareID] = inst
		m.sharesByToken[token] = shareID
		m.mu.Unlock()

		m.activityBuffer.Add(NCShareActivityEvent{
			ShareID:   shareID,
			Action:    NCShareActionConnect,
			Status:    NCShareStatusCompleted,
			Path:      "/",
			Timestamp: time.Now(),
		})

		loaded = append(loaded, inst)
	}

	return loaded, nil
}

// ---------------------------------------------------------
// HTTP Router & 12 REST/Stream Endpoints
// ---------------------------------------------------------

func writeNCShareError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(NCShareErrorResponse{
		Error: NCShareErrorDetail{
			Code:    code,
			Message: msg,
			Status:  status,
		},
	})
}

func writeNCShareJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func (m *NCShareHostManager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.activeHTTPTransfers.Add(1)
	defer m.activeHTTPTransfers.Add(-1)

	// Set standard security and identification headers
	w.Header().Set(HeaderNCShareServer, "NCommander/2.x")
	w.Header().Set(HeaderNCShareServerTime, strconv.FormatInt(time.Now().Unix(), 10))

	// 1. Identify Target Share
	var shareID string
	cleanPath := path.Clean(r.URL.Path)

	m.mu.RLock()
	guard := m.accessGuard
	m.mu.RUnlock()
	if guard != nil {
		clientIP := extractWebClientIP(r)
		if allowed, status, code, retryAfter := guard.CheckRequest(clientIP); !allowed {
			if retryAfter > 0 {
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
			}
			if cleanPath == "/d" || strings.HasPrefix(cleanPath, "/d/") {
				writeWebErrorPage(w, status, "Erişim Engellendi", "İstek güvenlik kuralları tarafından engellendi ("+code+").")
			} else {
				writeNCShareError(w, status, code, "request blocked by access guard")
			}
			return
		}
	}

	if cleanPath == "/d" || strings.HasPrefix(cleanPath, "/d/") {
		m.handleWebLink(w, r, cleanPath)
		return
	}

	if strings.HasPrefix(cleanPath, "/api/v1/share/") {
		parts := strings.Split(strings.TrimPrefix(cleanPath, "/api/v1/share/"), "/")
		if len(parts) > 0 && parts[0] != "" {
			shareID = parts[0]
		}
	}
	if shareID == "" {
		shareID = r.URL.Query().Get("sid")
	}
	if shareID == "" {
		shareID = r.Header.Get("X-NCShare-Share-ID")
	}

	// Token extraction
	authHeader := r.Header.Get(HeaderNCShareAuthorization)
	token := strings.TrimPrefix(authHeader, "Bearer ")
	if token == "" {
		token = r.Header.Get("X-NCShare-Token")
	}
	if token == "" {
		token = r.URL.Query().Get("token")
	}

	m.mu.RLock()
	var inst *NCShareHostInstance
	if shareID != "" {
		inst = m.shares[shareID]
	} else if token != "" {
		if sid, ok := m.sharesByToken[token]; ok {
			inst = m.shares[sid]
		}
	}
	m.mu.RUnlock()

	clientIP := extractWebClientIP(r)

	if inst == nil {
		m.recordSecurityFailure(clientIP, "unauthorized", shareID, cleanPath, "invalid or missing share identifier")
		writeNCShareError(w, http.StatusUnauthorized, NCShareErrUnauthorized, "unauthorized: invalid or missing share identifier")
		return
	}

	// 2. Authenticate Token
	if token == "" || token != inst.Token {
		m.recordSecurityFailure(clientIP, "unauthorized", inst.ShareID, cleanPath, "invalid bearer token")
		writeNCShareError(w, http.StatusUnauthorized, NCShareErrUnauthorized, "unauthorized: invalid bearer token")
		return
	}

	// 3. Take thread-safe settings snapshot
	snap := inst.GetSettingsSnapshot()

	// 4. Expiration Check
	if snap.ExpiresAt != nil && time.Now().After(*snap.ExpiresAt) {
		writeNCShareError(w, http.StatusGone, NCShareErrShareExpired, "share has expired")
		return
	}

	// 5. Session & Revocation Check
	clientID := r.Header.Get(HeaderNCShareClientID)
	if clientID == "" {
		clientID = "client-" + clientIP
	}

	inst.mu.RLock()
	revoked := inst.RevokedIDs[clientID]
	inst.mu.RUnlock()
	if revoked {
		writeNCShareError(w, http.StatusGone, NCShareErrSessionRevoked, "session has been revoked by host")
		return
	}

	// 6. PIN Verification
	if snap.PINRequired {
		pin := r.Header.Get(HeaderNCSharePIN)
		if pin == "" {
			pin = r.URL.Query().Get("pin")
		}
		expected := snap.PINHash
		if expected == "" {
			expected = snap.PIN
		}
		if err := VerifyPIN(clientIP, pin, expected, snap.PINSalt, m.limiter); err != nil {
			if errors.Is(err, ErrPINLocked) {
				m.recordSecurityFailure(clientIP, "pin_locked", inst.ShareID, cleanPath, "PIN locked after repeated failed attempts")
				writeNCShareError(w, http.StatusTooManyRequests, NCShareErrPINLocked, "too many failed PIN attempts")
				return
			}
			m.recordSecurityFailure(clientIP, "invalid_pin", inst.ShareID, cleanPath, "invalid or missing access PIN")
			writeNCShareError(w, http.StatusUnauthorized, NCShareErrInvalidPIN, "invalid or missing access PIN")
			return
		}
	}

	// 7. Update Guest Session
	inst.mu.Lock()
	sessID, hasSess := inst.ClientSess[clientID]
	if !hasSess {
		sessID = fmt.Sprintf("sess-%d-%s", time.Now().UnixNano(), randHex(4))
		inst.ClientSess[clientID] = sessID
		inst.Sessions[sessID] = &NCShareSession{
			SessionID:   sessID,
			ClientID:    clientID,
			ClientName:  r.Header.Get(HeaderNCShareClientName),
			RemoteIP:    clientIP,
			ConnectedAt: time.Now(),
			LastSeen:    time.Now(),
		}
	} else if sess, ok := inst.Sessions[sessID]; ok {
		sess.LastSeen = time.Now()
		if name := r.Header.Get(HeaderNCShareClientName); name != "" {
			sess.ClientName = name
		}
	}
	inst.mu.Unlock()

	w.Header().Set(HeaderNCSharePermissions, snap.Permission)

	// 8. Action Route Dispatch
	endpoint := cleanPath
	if strings.HasPrefix(endpoint, "/api/v1/share/"+inst.ShareID) {
		endpoint = strings.TrimPrefix(endpoint, "/api/v1/share/"+inst.ShareID)
	} else if strings.HasPrefix(endpoint, "/api/v1") {
		endpoint = strings.TrimPrefix(endpoint, "/api/v1")
	}
	endpoint = strings.Trim(endpoint, "/")

	switch endpoint {
	case "info":
		m.handleInfo(w, r, inst, snap)
	case "files", "list":
		m.handleFiles(w, r, inst, snap, endpoint)
	case "stat":
		m.handleStat(w, r, inst, snap)
	case "download":
		m.handleDownload(w, r, inst, snap, sessID)
	case "upload":
		m.handleUpload(w, r, inst, snap, sessID)
	case "mkdir":
		m.handleMkdir(w, r, inst, snap)
	case "rmdir":
		m.handleRmdir(w, r, inst, snap)
	case "delete":
		m.handleDelete(w, r, inst, snap)
	case "rename":
		m.handleRename(w, r, inst, snap)
	case "content":
		m.handleContent(w, r, inst, snap, sessID)
	case "heartbeat":
		m.handleHeartbeat(w, r, inst, snap, sessID)
	default:
		writeNCShareError(w, http.StatusNotFound, NCShareErrNotFound, "endpoint not found")
	}
}

// ---------------------------------------------------------
// Endpoint Handlers
// ---------------------------------------------------------

const (
	ncShareScanIDTTL      = 10 * time.Minute
	ncShareScanIDMax      = 4096
	ncShareScanIDMaxLen   = 64
	ncShareScanIDPruneGap = time.Minute
)

func validNCShareScanID(id string) bool {
	if id == "" || len(id) > ncShareScanIDMaxLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

func (m *NCShareHostManager) pruneScanSeenLocked(now time.Time) {
	for k, t := range m.scanSeen {
		if now.Sub(t) > ncShareScanIDTTL {
			delete(m.scanSeen, k)
		}
	}
	m.scanPrunedAt = now
}

// firstRequestForScan: başlıksız/geçersiz kimlikte her zaman true; geçerli
// kimlikte yalnızca ilk istekte true (10 dk TTL, en çok 4096 kayıt).
func (m *NCShareHostManager) firstRequestForScan(shareID, scanID string) bool {
	if !validNCShareScanID(scanID) {
		return true
	}
	now := time.Now()
	m.scanSeenMu.Lock()
	defer m.scanSeenMu.Unlock()
	if m.scanSeen == nil {
		m.scanSeen = make(map[string]time.Time)
	}
	if now.Sub(m.scanPrunedAt) >= ncShareScanIDPruneGap {
		m.pruneScanSeenLocked(now)
	}
	key := shareID + "|" + scanID
	if t, ok := m.scanSeen[key]; ok && now.Sub(t) <= ncShareScanIDTTL {
		return false
	}
	if len(m.scanSeen) >= ncShareScanIDMax {
		m.pruneScanSeenLocked(now)
		if len(m.scanSeen) >= ncShareScanIDMax {
			return true // dolu: saklama, eskisi gibi kaydet
		}
	}
	m.scanSeen[key] = now
	return true
}

func (m *NCShareHostManager) handleInfo(w http.ResponseWriter, r *http.Request, inst *NCShareHostInstance, snap NCShareSettingsSnapshot) {
	if err := checkPermission(snap.Permission, "info"); err != nil {
		writeNCShareError(w, http.StatusForbidden, NCShareErrPermissionDenied, err.Error())
		return
	}
	info := inst.ToShareInfo()
	writeNCShareJSON(w, http.StatusOK, info)
}

func (m *NCShareHostManager) handleFiles(w http.ResponseWriter, r *http.Request, inst *NCShareHostInstance, snap NCShareSettingsSnapshot, endpoint string) {
	if err := checkPermission(snap.Permission, "list"); err != nil {
		writeNCShareError(w, http.StatusForbidden, NCShareErrPermissionDenied, err.Error())
		return
	}

	relPath := r.URL.Query().Get("path")
	safePath, err := resolveSafeSharePath(inst.LocalPath, relPath)
	if err != nil {
		m.recordSecurityFailure(extractWebClientIP(r), "path_traversal", inst.ShareID, relPath, err.Error())
		writeNCShareError(w, http.StatusForbidden, NCShareErrPathTraversalDetected, err.Error())
		return
	}

	entries, err := os.ReadDir(safePath)
	if err != nil {
		if os.IsNotExist(err) {
			writeNCShareError(w, http.StatusNotFound, NCShareErrNotFound, "directory not found")
			return
		}
		writeNCShareError(w, http.StatusInternalServerError, "READ_ERROR", err.Error())
		return
	}

	cleanRel := strings.TrimPrefix(path.Clean("/"+relPath), "/")
	if cleanRel == "." {
		cleanRel = ""
	}

	var fileEntries []FileEntry
	for _, de := range entries {
		info, err := de.Info()
		if err != nil {
			continue
		}

		itemRel := path.Join(cleanRel, de.Name())
		size := int64(0)
		if !de.IsDir() {
			size = info.Size()
		}

		modUtc := info.ModTime().UTC()
		fe := FileEntry{
			Name:        de.Name(),
			FullPath:    itemRel,
			IsDir:       de.IsDir(),
			Size:        size,
			SizeDisplay: formatFileSize(size),
			ModifiedUtc: &modUtc,
			ModTimeStr:  modUtc.Format("2006-01-02 15:04:05"),
			Extension:   filepath.Ext(de.Name()),
		}
		fileEntries = append(fileEntries, fe)
	}

	if m.firstRequestForScan(inst.ShareID, r.Header.Get(HeaderNCShareScanID)) {
		m.activityBuffer.Add(NCShareActivityEvent{
			ShareID:   inst.ShareID,
			Action:    NCShareActionBrowse,
			Status:    NCShareStatusCompleted,
			Path:      cleanRel,
			Timestamp: time.Now(),
		})
	}

	if fileEntries == nil {
		fileEntries = []FileEntry{}
	}

	// If called as /list or with ?raw=true, return raw slice; else return {"entries": [...]}
	if endpoint == "list" || r.URL.Query().Get("raw") == "true" {
		writeNCShareJSON(w, http.StatusOK, fileEntries)
	} else {
		writeNCShareJSON(w, http.StatusOK, map[string]interface{}{
			"entries": fileEntries,
		})
	}
}

func (m *NCShareHostManager) handleStat(w http.ResponseWriter, r *http.Request, inst *NCShareHostInstance, snap NCShareSettingsSnapshot) {
	if err := checkPermission(snap.Permission, "stat"); err != nil {
		writeNCShareError(w, http.StatusForbidden, NCShareErrPermissionDenied, err.Error())
		return
	}

	relPath := r.URL.Query().Get("path")
	safePath, err := resolveSafeSharePath(inst.LocalPath, relPath)
	if err != nil {
		m.recordSecurityFailure(extractWebClientIP(r), "path_traversal", inst.ShareID, relPath, err.Error())
		writeNCShareError(w, http.StatusForbidden, NCShareErrPathTraversalDetected, err.Error())
		return
	}

	fi, err := os.Stat(safePath)
	if err != nil {
		if os.IsNotExist(err) {
			writeNCShareError(w, http.StatusNotFound, NCShareErrNotFound, "file not found")
			return
		}
		writeNCShareError(w, http.StatusInternalServerError, "STAT_ERROR", err.Error())
		return
	}

	cleanRel := strings.TrimPrefix(path.Clean("/"+relPath), "/")
	modUtc := fi.ModTime().UTC()
	fe := FileEntry{
		Name:        fi.Name(),
		FullPath:    cleanRel,
		IsDir:       fi.IsDir(),
		Size:        fi.Size(),
		SizeDisplay: formatFileSize(fi.Size()),
		ModifiedUtc: &modUtc,
		ModTimeStr:  modUtc.Format("2006-01-02 15:04:05"),
		Extension:   filepath.Ext(fi.Name()),
	}

	writeNCShareJSON(w, http.StatusOK, fe)
}

// contextReadSeeker wraps an io.ReadSeeker and aborts reads/seeks when ctx is canceled.
type contextReadSeeker struct {
	ctx context.Context
	r   io.ReadSeeker
}

func (c *contextReadSeeker) Read(p []byte) (int, error) {
	select {
	case <-c.ctx.Done():
		return 0, c.ctx.Err()
	default:
		return c.r.Read(p)
	}
}

func (c *contextReadSeeker) Seek(offset int64, whence int) (int64, error) {
	select {
	case <-c.ctx.Done():
		return 0, c.ctx.Err()
	default:
		return c.r.Seek(offset, whence)
	}
}

func (m *NCShareHostManager) handleDownload(w http.ResponseWriter, r *http.Request, inst *NCShareHostInstance, snap NCShareSettingsSnapshot, sessID string) {
	if err := checkPermission(snap.Permission, "download"); err != nil {
		writeNCShareError(w, http.StatusForbidden, NCShareErrPermissionDenied, err.Error())
		return
	}

	relPath := r.URL.Query().Get("path")
	safePath, err := resolveSafeSharePath(inst.LocalPath, relPath)
	if err != nil {
		m.recordSecurityFailure(extractWebClientIP(r), "path_traversal", inst.ShareID, relPath, err.Error())
		writeNCShareError(w, http.StatusForbidden, NCShareErrPathTraversalDetected, err.Error())
		return
	}

	f, err := os.Open(safePath)
	if err != nil {
		if os.IsNotExist(err) {
			writeNCShareError(w, http.StatusNotFound, NCShareErrNotFound, "file not found")
			return
		}
		writeNCShareError(w, http.StatusInternalServerError, "OPEN_ERROR", err.Error())
		return
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		writeNCShareError(w, http.StatusBadRequest, "INVALID_TARGET", "target is a directory")
		return
	}

	ctx, xfer, ok := inst.beginTransfer(w, r, sessID, relPath, false)
	if !ok {
		writeNCShareError(w, http.StatusGone, NCShareErrSessionRevoked, "session has been revoked by host")
		return
	}
	defer inst.endTransfer(xfer)

	m.activityBuffer.Add(NCShareActivityEvent{
		ShareID:   inst.ShareID,
		Action:    NCShareActionDownload,
		Status:    NCShareStatusStarted,
		Path:      relPath,
		Size:      fi.Size(),
		Timestamp: time.Now(),
	})

	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Type", "application/octet-stream")

	// Standard library ServeContent flawlessly handles Range: bytes=start-end (206 Partial Content)
	crs := &contextReadSeeker{ctx: ctx, r: f}
	http.ServeContent(w, r.WithContext(ctx), fi.Name(), fi.ModTime(), crs)

	if ctx.Err() != nil {
		m.activityBuffer.Add(NCShareActivityEvent{
			ShareID:   inst.ShareID,
			Action:    NCShareActionDownload,
			Status:    NCShareStatusBlocked,
			Path:      relPath,
			Size:      fi.Size(),
			ErrorMsg:  "transfer aborted: session terminated",
			Timestamp: time.Now(),
		})
		if inst.endTransfer(xfer) {
			// A normal return could end the response as if it were complete.
			panic(http.ErrAbortHandler)
		}
		return
	}

	m.activityBuffer.Add(NCShareActivityEvent{
		ShareID:   inst.ShareID,
		Action:    NCShareActionDownload,
		Status:    NCShareStatusCompleted,
		Path:      relPath,
		Size:      fi.Size(),
		Timestamp: time.Now(),
	})
}

func (m *NCShareHostManager) handleUpload(w http.ResponseWriter, r *http.Request, inst *NCShareHostInstance, snap NCShareSettingsSnapshot, sessID string) {
	relPath := r.URL.Query().Get("path")
	safePath, err := resolveSafeSharePath(inst.LocalPath, relPath)
	if err != nil {
		m.recordSecurityFailure(extractWebClientIP(r), "path_traversal", inst.ShareID, relPath, err.Error())
		writeNCShareError(w, http.StatusForbidden, NCShareErrPathTraversalDetected, err.Error())
		return
	}

	if snap.Permission == NCSharePermRO {
		writeNCShareError(w, http.StatusForbidden, NCShareErrPermissionDenied, "uploads not allowed under read-only permission")
		return
	}

	// Check if target already exists
	targetInfo, statErr := os.Stat(safePath)
	exists := statErr == nil

	if exists {
		if err := checkPermission(snap.Permission, "upload_overwrite"); err != nil {
			writeNCShareError(w, http.StatusConflict, NCShareErrConflictExists, "cannot overwrite existing file under drop permission")
			return
		}
	} else {
		if err := checkPermission(snap.Permission, "upload_new"); err != nil {
			writeNCShareError(w, http.StatusForbidden, NCShareErrPermissionDenied, err.Error())
			return
		}
	}

	if snap.MaxUploadMB > 0 && r.ContentLength > int64(snap.MaxUploadMB)*1024*1024 {
		writeNCShareError(w, http.StatusRequestEntityTooLarge, NCShareErrPayloadTooLarge, "upload exceeds maximum allowed file size")
		return
	}

	ctx, xfer, ok := inst.beginTransfer(w, r, sessID, relPath, true)
	if !ok {
		writeNCShareError(w, http.StatusGone, NCShareErrSessionRevoked, "session has been revoked by host")
		return
	}
	defer inst.endTransfer(xfer)

	targetDir := filepath.Dir(safePath)
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		writeNCShareError(w, http.StatusInternalServerError, "MKDIR_ERROR", err.Error())
		return
	}

	tmp, err := os.CreateTemp(targetDir, ".nc_upload_*")
	if err != nil {
		writeNCShareError(w, http.StatusInternalServerError, "TMP_CREATE_ERROR", err.Error())
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	cr := &contextReader{ctx: ctx, r: r.Body}
	written, err := io.Copy(tmp, cr)
	_ = tmp.Close()

	// Atomic rename to destination. Kick and stop abort under inst.mu, so
	// nothing appears under the final name once they have returned.
	var renameErr error
	inst.mu.Lock()
	aborted := ctx.Err() != nil
	if !aborted && err == nil {
		renameErr = os.Rename(tmpName, safePath)
	}
	inst.mu.Unlock()

	if aborted {
		m.activityBuffer.Add(NCShareActivityEvent{
			ShareID:   inst.ShareID,
			Action:    NCShareActionUpload,
			Status:    NCShareStatusBlocked,
			Path:      relPath,
			BytesXfer: written,
			ErrorMsg:  "transfer aborted: session terminated",
			Timestamp: time.Now(),
		})
		if r.ProtoMajor == 1 {
			w.Header().Set("Connection", "close") // the read deadline has passed
		}
		writeNCShareError(w, http.StatusForbidden, NCShareErrSessionRevoked, "session terminated during transfer")
		return
	}
	if err != nil {
		writeNCShareError(w, http.StatusInternalServerError, "WRITE_ERROR", err.Error())
		return
	}

	if renameErr != nil {
		writeNCShareError(w, http.StatusInternalServerError, "RENAME_ERROR", renameErr.Error())
		return
	}

	// Parse modification time if provided
	modTimeStr := r.URL.Query().Get("modtime")
	if modTimeStr == "" {
		modTimeStr = r.Header.Get(HeaderNCShareModTime)
	}
	if modTimeStr != "" {
		if unixSec, err := strconv.ParseInt(modTimeStr, 10, 64); err == nil && unixSec > 0 {
			mTime := time.Unix(unixSec, 0)
			_ = os.Chtimes(safePath, mTime, mTime)
		} else if parsedTime, err := time.Parse(time.RFC3339, modTimeStr); err == nil {
			_ = os.Chtimes(safePath, parsedTime, parsedTime)
		}
	}

	m.activityBuffer.Add(NCShareActivityEvent{
		ShareID:   inst.ShareID,
		Action:    NCShareActionUpload,
		Status:    NCShareStatusCompleted,
		Path:      relPath,
		BytesXfer: written,
		Timestamp: time.Now(),
	})

	statusCode := http.StatusOK
	if !exists {
		statusCode = http.StatusCreated
	}

	resp := NCShareUploadResponse{
		Status: "ok",
		Path:   relPath,
		Size:   written,
	}
	if exists && targetInfo != nil {
		resp.ModTime = targetInfo.ModTime().Unix()
	}

	writeNCShareJSON(w, statusCode, resp)
}

func (m *NCShareHostManager) handleMkdir(w http.ResponseWriter, r *http.Request, inst *NCShareHostInstance, snap NCShareSettingsSnapshot) {
	if err := checkPermission(snap.Permission, "mkdir"); err != nil {
		writeNCShareError(w, http.StatusForbidden, NCShareErrPermissionDenied, err.Error())
		return
	}

	relPath := r.URL.Query().Get("path")
	if relPath == "" {
		var req struct {
			Path string `json:"path"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		relPath = req.Path
	}

	safePath, err := resolveSafeSharePath(inst.LocalPath, relPath)
	if err != nil {
		writeNCShareError(w, http.StatusForbidden, NCShareErrPathTraversalDetected, err.Error())
		return
	}

	if err := os.MkdirAll(safePath, 0755); err != nil {
		writeNCShareError(w, http.StatusInternalServerError, "MKDIR_ERROR", err.Error())
		return
	}

	m.activityBuffer.Add(NCShareActivityEvent{
		ShareID:   inst.ShareID,
		Action:    NCShareActionMkdir,
		Status:    NCShareStatusCompleted,
		Path:      relPath,
		Timestamp: time.Now(),
	})

	writeNCShareJSON(w, http.StatusCreated, map[string]string{
		"status": "ok",
		"path":   relPath,
	})
}

func (m *NCShareHostManager) handleRmdir(w http.ResponseWriter, r *http.Request, inst *NCShareHostInstance, snap NCShareSettingsSnapshot) {
	if err := checkPermission(snap.Permission, "rmdir"); err != nil {
		writeNCShareError(w, http.StatusForbidden, NCShareErrPermissionDenied, err.Error())
		return
	}

	relPath := r.URL.Query().Get("path")
	safePath, err := resolveSafeSharePath(inst.LocalPath, relPath)
	if err != nil {
		m.recordSecurityFailure(extractWebClientIP(r), "path_traversal", inst.ShareID, relPath, err.Error())
		writeNCShareError(w, http.StatusForbidden, NCShareErrPathTraversalDetected, err.Error())
		return
	}

	if safePath == inst.LocalPath {
		writeNCShareError(w, http.StatusForbidden, NCShareErrPermissionDenied, "cannot remove root shared directory")
		return
	}

	entries, err := os.ReadDir(safePath)
	if err != nil {
		writeNCShareError(w, http.StatusNotFound, NCShareErrNotFound, "directory not found")
		return
	}
	if len(entries) > 0 {
		writeNCShareError(w, http.StatusConflict, NCShareErrDirectoryNotEmpty, "directory is not empty")
		return
	}

	if err := os.Remove(safePath); err != nil {
		writeNCShareError(w, http.StatusInternalServerError, "REMOVE_ERROR", err.Error())
		return
	}

	m.activityBuffer.Add(NCShareActivityEvent{
		ShareID:   inst.ShareID,
		Action:    NCShareActionDelete,
		Status:    NCShareStatusCompleted,
		Path:      relPath,
		Timestamp: time.Now(),
	})

	writeNCShareJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (m *NCShareHostManager) handleDelete(w http.ResponseWriter, r *http.Request, inst *NCShareHostInstance, snap NCShareSettingsSnapshot) {
	if err := checkPermission(snap.Permission, "delete"); err != nil {
		writeNCShareError(w, http.StatusForbidden, NCShareErrPermissionDenied, err.Error())
		return
	}

	relPath := r.URL.Query().Get("path")
	safePath, err := resolveSafeSharePath(inst.LocalPath, relPath)
	if err != nil {
		m.recordSecurityFailure(extractWebClientIP(r), "path_traversal", inst.ShareID, relPath, err.Error())
		writeNCShareError(w, http.StatusForbidden, NCShareErrPathTraversalDetected, err.Error())
		return
	}

	if safePath == inst.LocalPath {
		writeNCShareError(w, http.StatusForbidden, NCShareErrPermissionDenied, "cannot delete root shared directory")
		return
	}

	if err := os.RemoveAll(safePath); err != nil {
		writeNCShareError(w, http.StatusInternalServerError, "DELETE_ERROR", err.Error())
		return
	}

	m.activityBuffer.Add(NCShareActivityEvent{
		ShareID:   inst.ShareID,
		Action:    NCShareActionDelete,
		Status:    NCShareStatusCompleted,
		Path:      relPath,
		Timestamp: time.Now(),
	})

	writeNCShareJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (m *NCShareHostManager) handleRename(w http.ResponseWriter, r *http.Request, inst *NCShareHostInstance, snap NCShareSettingsSnapshot) {
	if err := checkPermission(snap.Permission, "rename"); err != nil {
		writeNCShareError(w, http.StatusForbidden, NCShareErrPermissionDenied, err.Error())
		return
	}

	var req struct {
		OldPath string `json:"old_path"`
		NewName string `json:"new_name"`
	}

	if r.Header.Get("Content-Type") == "application/json" {
		_ = json.NewDecoder(r.Body).Decode(&req)
	}
	if req.OldPath == "" {
		req.OldPath = r.URL.Query().Get("path")
	}
	if req.NewName == "" {
		req.NewName = r.URL.Query().Get("newname")
	}

	if strings.TrimSpace(req.NewName) == "" {
		writeNCShareError(w, http.StatusBadRequest, "INVALID_NAME", "new name cannot be empty")
		return
	}

	if strings.Contains(req.NewName, "/") || strings.Contains(req.NewName, "\\") || req.NewName == ".." || req.NewName == "." {
		writeNCShareError(w, http.StatusBadRequest, "INVALID_NAME", "new name cannot contain path separators")
		return
	}

	oldSafe, err := resolveSafeSharePath(inst.LocalPath, req.OldPath)
	if err != nil {
		writeNCShareError(w, http.StatusForbidden, NCShareErrPathTraversalDetected, err.Error())
		return
	}

	if oldSafe == inst.LocalPath {
		writeNCShareError(w, http.StatusForbidden, NCShareErrPermissionDenied, "cannot rename root shared directory")
		return
	}

	parentDir := filepath.Dir(oldSafe)
	newSafe := filepath.Join(parentDir, req.NewName)

	if err := os.Rename(oldSafe, newSafe); err != nil {
		writeNCShareError(w, http.StatusInternalServerError, "RENAME_ERROR", err.Error())
		return
	}

	m.activityBuffer.Add(NCShareActivityEvent{
		ShareID:   inst.ShareID,
		Action:    NCShareActionRename,
		Status:    NCShareStatusCompleted,
		Path:      req.OldPath,
		Timestamp: time.Now(),
	})

	writeNCShareJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (m *NCShareHostManager) handleContent(w http.ResponseWriter, r *http.Request, inst *NCShareHostInstance, snap NCShareSettingsSnapshot, sessID string) {
	relPath := r.URL.Query().Get("path")

	if r.Method == http.MethodGet {
		if err := checkPermission(snap.Permission, "get_content"); err != nil {
			writeNCShareError(w, http.StatusForbidden, NCShareErrPermissionDenied, err.Error())
			return
		}

		safePath, err := resolveSafeSharePath(inst.LocalPath, relPath)
		if err != nil {
			writeNCShareError(w, http.StatusForbidden, NCShareErrPathTraversalDetected, err.Error())
			return
		}

		fi, err := os.Stat(safePath)
		if err != nil {
			writeNCShareError(w, http.StatusNotFound, NCShareErrNotFound, "file not found")
			return
		}

		// Reject files > 10MB
		if fi.Size() > 10*1024*1024 {
			writeNCShareError(w, http.StatusRequestEntityTooLarge, NCShareErrPayloadTooLarge, "text content exceeds 10MB limit")
			return
		}

		data, err := os.ReadFile(safePath)
		if err != nil {
			writeNCShareError(w, http.StatusInternalServerError, "READ_ERROR", err.Error())
			return
		}

		writeNCShareJSON(w, http.StatusOK, map[string]string{
			"content": string(data),
		})
		return
	}

	if r.Method == http.MethodPost || r.Method == http.MethodPut {
		if err := checkPermission(snap.Permission, "save_content"); err != nil {
			writeNCShareError(w, http.StatusForbidden, NCShareErrPermissionDenied, err.Error())
			return
		}

		var req struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		}

		ctx, xfer, ok := inst.beginTransfer(w, r, sessID, relPath, true)
		if !ok {
			writeNCShareError(w, http.StatusGone, NCShareErrSessionRevoked, "session has been revoked by host")
			return
		}
		defer inst.endTransfer(xfer)

		bodyBytes, err := io.ReadAll(r.Body)
		if ctx.Err() != nil {
			if r.ProtoMajor == 1 {
				w.Header().Set("Connection", "close") // the read deadline has passed
			}
			writeNCShareError(w, http.StatusForbidden, NCShareErrSessionRevoked, "session terminated during transfer")
			return
		}
		if err != nil {
			writeNCShareError(w, http.StatusBadRequest, "INVALID_BODY", err.Error())
			return
		}

		if err := json.Unmarshal(bodyBytes, &req); err == nil && req.Path != "" {
			relPath = req.Path
		}

		safePath, err := resolveSafeSharePath(inst.LocalPath, relPath)
		if err != nil {
			writeNCShareError(w, http.StatusForbidden, NCShareErrPathTraversalDetected, err.Error())
			return
		}

		contentToWrite := []byte(req.Content)
		if req.Path == "" {
			contentToWrite = bodyBytes
		}

		if err := fsutil.WriteFileAtomic(safePath, contentToWrite, 0644); err != nil {
			writeNCShareError(w, http.StatusInternalServerError, "WRITE_ERROR", err.Error())
			return
		}

		m.activityBuffer.Add(NCShareActivityEvent{
			ShareID:   inst.ShareID,
			Action:    "save_content",
			Status:    NCShareStatusCompleted,
			Path:      relPath,
			Timestamp: time.Now(),
		})

		writeNCShareJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}

	writeNCShareError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
}

func (m *NCShareHostManager) handleHeartbeat(w http.ResponseWriter, r *http.Request, inst *NCShareHostInstance, snap NCShareSettingsSnapshot, sessID string) {
	if err := checkPermission(snap.Permission, "heartbeat"); err != nil {
		writeNCShareError(w, http.StatusForbidden, NCShareErrPermissionDenied, err.Error())
		return
	}

	var req struct {
		CurrentPath string `json:"current_path"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	inst.mu.Lock()
	if sess, ok := inst.Sessions[sessID]; ok {
		sess.LastSeen = time.Now()
		if req.CurrentPath != "" {
			sess.CurrentPath = req.CurrentPath
		}
	}
	inst.mu.Unlock()

	writeNCShareJSON(w, http.StatusOK, map[string]interface{}{
		"status":      "alive",
		"server_time": time.Now().Unix(),
	})
}

func formatFileSize(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}
