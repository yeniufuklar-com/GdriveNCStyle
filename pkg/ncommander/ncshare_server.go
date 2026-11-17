package ncommander

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/fsutil"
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

	// Compute SHA-256 fingerprint formatted as "SHA256:<base64 raw std>"
	h := sha256.Sum256(derBytes)
	fp := "SHA256:" + base64.RawStdEncoding.EncodeToString(h[:])

	cert := tls.Certificate{
		Certificate: [][]byte{derBytes},
		PrivateKey:  priv,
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

// NCShareHostInstance represents a single hosted folder share.
type NCShareHostInstance struct {
	mu           sync.RWMutex
	ShareID      string     `json:"share_id"`
	LocalPath    string     `json:"local_path"`
	Name         string     `json:"name"`
	Token        string     `json:"token"`
	Permission   string     `json:"permission"`
	PIN          string     `json:"pin,omitempty"`
	PINHash      string     `json:"pin_hash,omitempty"`
	PINSalt      string     `json:"pin_salt,omitempty"`
	PINRequired  bool       `json:"pin_required"`
	Port         int        `json:"port"`
	UseTunnel    bool       `json:"use_tunnel"`
	Persistent   bool       `json:"persistent"`
	CreatedAt    time.Time  `json:"created_at"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	MaxUploadMB  int        `json:"max_upload_mb,omitempty"`
	MagnetURI    string     `json:"magnet_uri"`
	DirectURL    string     `json:"direct_url,omitempty"`
	TunnelURL    string     `json:"tunnel_url,omitempty"`

	TunnelMgr    *TunnelManager               `json:"-"`
	Sessions     map[string]*NCShareSession   `json:"-"` // session_id -> session
	ClientSess   map[string]string            `json:"-"` // client_id -> session_id
	RevokedIDs   map[string]bool              `json:"-"` // client_id -> revoked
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

	return NCShareInfo{
		ShareID:      inst.ShareID,
		LocalPath:    inst.LocalPath,
		Name:         inst.Name,
		MagnetURI:    inst.MagnetURI,
		Permission:   inst.Permission,
		ActiveGuests: activeGuests,
		TunnelActive: inst.UseTunnel && inst.TunnelURL != "",
		TunnelURL:    inst.TunnelURL,
		DirectURL:    inst.DirectURL,
		Persistent:   inst.Persistent,
		HasPIN:       inst.PINRequired,
		CreatedAt:    inst.CreatedAt,
		ExpiresAt:    inst.ExpiresAt,
		MaxUploadMB:  inst.MaxUploadMB,
	}
}

// NCShareSettingsSnapshot holds a point-in-time thread-safe snapshot of mutable share configuration.
type NCShareSettingsSnapshot struct {
	Permission  string
	PINRequired bool
	PINHash     string
	PIN         string
	PINSalt     string
	MaxUploadMB int
	ExpiresAt   *time.Time
}

// GetSettingsSnapshot returns a consistent point-in-time snapshot of mutable share settings under RLock.
func (inst *NCShareHostInstance) GetSettingsSnapshot() NCShareSettingsSnapshot {
	inst.mu.RLock()
	defer inst.mu.RUnlock()
	return NCShareSettingsSnapshot{
		Permission:  inst.Permission,
		PINRequired: inst.PINRequired,
		PINHash:     inst.PINHash,
		PIN:         inst.PIN,
		PINSalt:     inst.PINSalt,
		MaxUploadMB: inst.MaxUploadMB,
		ExpiresAt:   inst.ExpiresAt,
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

// NCShareHostManager manages all active shares, dynamic HTTP/TLS server,
// persistent storage, rate limiting, and activity broadcasting.
type NCShareHostManager struct {
	mu             sync.RWMutex
	shares         map[string]*NCShareHostInstance // shareID -> instance
	sharesByPath   map[string]string               // localPath -> shareID
	sharesByToken  map[string]string               // token -> shareID
	server         *http.Server
	listener       net.Listener
	port           int
	baseURL        string
	useTLS         bool
	tlsCert        *tls.Certificate
	fingerprint    string
	activityBuffer *ActivityRingBuffer
	limiter        *PINRateLimiter
	storagePath    string
	onActivity     func(event NCShareActivityEvent)
	ctx            context.Context
	cancel         context.CancelFunc
}

// NewNCShareHostManager creates and initializes a new NCShare host manager.
func NewNCShareHostManager() *NCShareHostManager {
	ctx, cancel := context.WithCancel(context.Background())
	mgr := &NCShareHostManager{
		shares:         make(map[string]*NCShareHostInstance),
		sharesByPath:   make(map[string]string),
		sharesByToken:  make(map[string]string),
		limiter:        NewPINRateLimiter(),
		storagePath:    appdir.Path("nc_shares.json"),
		ctx:            ctx,
		cancel:         cancel,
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

	// Pre-generate TLS certificate and SHA-256 fingerprint
	cert, fp, err := generateSelfSignedCert()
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
}

// SetOnActivity sets the live activity event broadcast hook.
func (m *NCShareHostManager) SetOnActivity(cb func(event NCShareActivityEvent)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onActivity = cb
}

// StartServer binds and starts the embedded HTTP/REST server on a dynamic port.
func (m *NCShareHostManager) StartServer(addr string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.server != nil && m.listener != nil {
		return nil // already started
	}

	if addr == "" {
		addr = "127.0.0.1:0"
	}

	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("failed to bind server listener on %s: %w", addr, err)
	}

	tcpAddr := listener.Addr().(*net.TCPAddr)
	m.port = tcpAddr.Port
	m.listener = listener
	scheme := "http"
	if m.useTLS && m.tlsCert != nil {
		scheme = "https"
	}
	m.baseURL = fmt.Sprintf("%s://127.0.0.1:%d", scheme, m.port)

	srv := &http.Server{
		Handler:           m,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	m.server = srv

	go func() {
		var serveErr error
		if m.useTLS && m.tlsCert != nil {
			srv.TLSConfig = &tls.Config{
				Certificates: []tls.Certificate{*m.tlsCert},
			}
			serveErr = srv.ServeTLS(listener, "", "")
		} else {
			serveErr = srv.Serve(listener)
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			// server exited abnormally
		}
	}()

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

// Close gracefully stops the HTTP server, tunnel managers, and cleans up resources.
func (m *NCShareHostManager) Close() error {
	m.cancel()

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = m.server.Shutdown(ctx)
		m.server = nil
	}

	for _, share := range m.shares {
		if share.TunnelMgr != nil {
			_ = share.TunnelMgr.Stop()
		}
	}

	return nil
}

// ---------------------------------------------------------
// Share Creation & Management
// ---------------------------------------------------------

// CreateShare starts hosting a local folder and generates its magnet link.
func (m *NCShareHostManager) CreateShare(req NCShareCreateRequest) (*NCShareInfo, error) {
	if req.LocalPath == "" {
		return nil, errors.New("local path cannot be empty")
	}

	// Verify local path exists
	absPath, err := filepath.Abs(req.LocalPath)
	if err != nil {
		return nil, fmt.Errorf("invalid path: %w", err)
	}
	canonicalPath, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return nil, fmt.Errorf("shared directory does not exist: %w", err)
	}
	fi, err := os.Stat(canonicalPath)
	if err != nil || !fi.IsDir() {
		return nil, errors.New("shared path must be an existing directory")
	}

	// Validate permission
	perm := req.Permission
	if perm == "" {
		perm = NCSharePermRO
	} else if !IsValidPermission(perm) {
		return nil, ErrInvalidPermission
	}

	// Ensure server is running
	if err := m.StartServer("127.0.0.1:0"); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Check if already shared
	if existingID, exists := m.sharesByPath[canonicalPath]; exists {
		if existing, ok := m.shares[existingID]; ok {
			info := existing.ToShareInfo()
			return &info, nil
		}
	}

	shareID := "nc-" + randHex(6) // 16-char identifier
	token := randHex(32)         // 256-bit entropy

	name := req.Name
	if name == "" {
		name = filepath.Base(canonicalPath)
	}

	var pinHash string
	var pinSalt string
	hasPIN := false
	if req.PIN != "" {
		hasPIN = true
		pinSalt = randHex(8)
		pinHash = HashPIN(req.PIN, pinSalt)
	}

	var expiresAt *time.Time
	if req.ExpiresInMin > 0 {
		exp := time.Now().Add(time.Duration(req.ExpiresInMin) * time.Minute)
		expiresAt = &exp
	}

	scheme := "http"
	if m.useTLS {
		scheme = "https"
	}

	tunnelMgr := NewTunnelManager(m.port, scheme)
	var endpoints []string

	if req.EnableTunnel {
		// Register tunnel providers
		tunnelMgr.AddProvider(NewCloudflareTunnelProvider())
		tunnelMgr.AddProvider(NewSSHTunnelProvider())
	}

	// Start tunnel manager (discovers LAN IPs and launches tunnels)
	ctx, cancel := context.WithTimeout(m.ctx, 15*time.Second)
	defer cancel()
	endpoints, _ = tunnelMgr.Start(ctx)

	if len(endpoints) == 0 {
		endpoints = getLocalEndpoints(m.port, scheme)
	}

	var tunnelURL string
	var directURL string
	for _, ep := range endpoints {
		if strings.Contains(ep, "trycloudflare.com") || strings.Contains(ep, "localhost.run") || strings.Contains(ep, "lhr.life") {
			if tunnelURL == "" {
				tunnelURL = ep
			}
		} else if directURL == "" && !strings.Contains(ep, "127.0.0.1") {
			directURL = ep
		}
	}

	var expUnix int64
	if expiresAt != nil {
		expUnix = expiresAt.Unix()
	}

	payload := NCMagnetPayload{
		ShareID:     shareID,
		Token:       token,
		Fingerprint: m.fingerprint,
		Endpoints:   endpoints,
		Name:        name,
		Permission:  perm,
		PINRequired: hasPIN,
		ExpiresAt:   expUnix,
		Version:     NCShareProtocolVersion,
	}

	magnetURI, err := FormatMagnetURI(payload, name)
	if err != nil {
		_ = tunnelMgr.Stop()
		return nil, fmt.Errorf("failed to format magnet uri: %w", err)
	}

	inst := &NCShareHostInstance{
		ShareID:      shareID,
		LocalPath:    canonicalPath,
		Name:         name,
		Token:        token,
		Permission:   perm,
		PIN:          req.PIN,
		PINHash:      pinHash,
		PINSalt:      pinSalt,
		PINRequired:  hasPIN,
		Port:         m.port,
		UseTunnel:    req.EnableTunnel,
		Persistent:   req.Persistent,
		CreatedAt:    time.Now(),
		ExpiresAt:    expiresAt,
		MaxUploadMB:  req.MaxUploadMB,
		MagnetURI:    magnetURI,
		DirectURL:    directURL,
		TunnelURL:    tunnelURL,
		TunnelMgr:    tunnelMgr,
		Sessions:     make(map[string]*NCShareSession),
		ClientSess:   make(map[string]string),
		RevokedIDs:   make(map[string]bool),
	}

	m.shares[shareID] = inst
	m.sharesByPath[canonicalPath] = shareID
	m.sharesByToken[token] = shareID

	if req.Persistent {
		_ = m.savePersistentSharesLocked()
	}

	m.activityBuffer.Add(NCShareActivityEvent{
		ShareID:   shareID,
		Action:    NCShareActionConnect,
		Status:    NCShareStatusCompleted,
		Path:      "/",
		Timestamp: time.Now(),
	})

	info := inst.ToShareInfo()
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

// StopShare shuts down and removes a specific share.
func (m *NCShareHostManager) StopShare(shareID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, exists := m.shares[shareID]
	if !exists {
		return nil
	}

	if inst.TunnelMgr != nil {
		_ = inst.TunnelMgr.Stop()
	}

	delete(m.shares, shareID)
	delete(m.sharesByPath, inst.LocalPath)
	delete(m.sharesByToken, inst.Token)

	_ = m.savePersistentSharesLocked()

	m.activityBuffer.Add(NCShareActivityEvent{
		ShareID:   shareID,
		Action:    NCShareActionDisconnect,
		Status:    NCShareStatusCompleted,
		Path:      "/",
		Timestamp: time.Now(),
	})

	return nil
}

// StopAllShares stops all hosted shares simultaneously.
func (m *NCShareHostManager) StopAllShares() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for shareID, inst := range m.shares {
		if inst.TunnelMgr != nil {
			_ = inst.TunnelMgr.Stop()
		}
		delete(m.shares, shareID)
	}

	m.sharesByPath = make(map[string]string)
	m.sharesByToken = make(map[string]string)
	_ = m.savePersistentSharesLocked()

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

// AnnotateEntries annotates directory entries with their active NCShare status.
func (m *NCShareHostManager) AnnotateEntries(entries []FileEntry) []FileEntry {
	if len(entries) == 0 {
		return entries
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	if len(m.sharesByPath) == 0 {
		return entries
	}

	for i := range entries {
		if !entries[i].IsDir {
			continue
		}
		pathToCheck := entries[i].FullPath
		if abs, err := filepath.Abs(pathToCheck); err == nil {
			if canon, err := filepath.EvalSymlinks(abs); err == nil {
				pathToCheck = canon
			} else {
				pathToCheck = abs
			}
		}
		if shareID, ok := m.sharesByPath[pathToCheck]; ok {
			if inst, ok := m.shares[shareID]; ok {
				info := inst.ToShareInfo()
				entries[i].IsShared = true
				entries[i].ShareID = info.ShareID
				entries[i].ShareActiveCount = info.ActiveGuests
			}
		}
	}
	return entries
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
	if sess.CancelFunc != nil {
		sess.CancelFunc()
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
		state := NCShareState{
			ID:          inst.ShareID,
			LocalPath:   inst.LocalPath,
			Name:        inst.Name,
			Token:       inst.Token,
			Permission:  inst.Permission,
			PINHash:     inst.PINHash,
			PINSalt:     inst.PINSalt,
			PINRequired: inst.PINRequired,
			Port:        inst.Port,
			UseTunnel:   inst.UseTunnel,
			Persistent:  inst.Persistent,
			CreatedAt:   inst.CreatedAt,
			ExpiresAt:   inst.ExpiresAt,
			MaxUploadMB: inst.MaxUploadMB,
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

	return fsutil.WriteFileAtomic(targetFile, data, 0600)
}

// LoadPersistentShares loads persistent shares from disk and re-establishes them.
func (m *NCShareHostManager) LoadPersistentShares() ([]*NCShareHostInstance, error) {
	targetFile := m.storagePath
	if targetFile == "" {
		targetFile = appdir.Path("nc_shares.json")
	}

	data, err := os.ReadFile(targetFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var storageFile NCShareStorageFile
	if err := json.Unmarshal(data, &storageFile); err != nil {
		return nil, err
	}

	if len(storageFile.Shares) > 0 {
		if err := m.StartServer("127.0.0.1:0"); err != nil {
			return nil, err
		}
	}

	var loaded []*NCShareHostInstance
	for _, state := range storageFile.Shares {
		// Prune expired
		if state.ExpiresAt != nil && time.Now().After(*state.ExpiresAt) {
			continue
		}
		// Prune non-existent paths
		absPath, err := filepath.Abs(state.LocalPath)
		if err != nil {
			continue
		}
		canonicalPath, err := filepath.EvalSymlinks(absPath)
		if err != nil {
			continue
		}
		fi, err := os.Stat(canonicalPath)
		if err != nil || !fi.IsDir() {
			continue
		}

		m.mu.Lock()
		if existing, ok := m.shares[state.ID]; ok {
			m.mu.Unlock()
			loaded = append(loaded, existing)
			continue
		}
		if existingID, exists := m.sharesByPath[canonicalPath]; exists {
			if existing, ok := m.shares[existingID]; ok {
				m.mu.Unlock()
				loaded = append(loaded, existing)
				continue
			}
		}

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
		perm := state.Permission
		if !IsValidPermission(perm) {
			perm = NCSharePermRO
		}
		hasPIN := state.PINRequired || state.PINHash != ""

		scheme := "http"
		if m.useTLS {
			scheme = "https"
		}

		tunnelMgr := NewTunnelManager(m.port, scheme)
		if state.UseTunnel {
			tunnelMgr.AddProvider(NewCloudflareTunnelProvider())
			tunnelMgr.AddProvider(NewSSHTunnelProvider())
		}
		ctx, cancel := context.WithTimeout(m.ctx, 15*time.Second)
		endpoints, _ := tunnelMgr.Start(ctx)
		cancel()

		if len(endpoints) == 0 {
			endpoints = getLocalEndpoints(m.port, scheme)
		}

		var tunnelURL string
		var directURL string
		for _, ep := range endpoints {
			if strings.Contains(ep, "trycloudflare.com") || strings.Contains(ep, "localhost.run") || strings.Contains(ep, "lhr.life") {
				if tunnelURL == "" {
					tunnelURL = ep
				}
			} else if directURL == "" && !strings.Contains(ep, "127.0.0.1") {
				directURL = ep
			}
		}

		var expUnix int64
		if state.ExpiresAt != nil {
			expUnix = state.ExpiresAt.Unix()
		}

		payload := NCMagnetPayload{
			ShareID:     shareID,
			Token:       token,
			Fingerprint: m.fingerprint,
			Endpoints:   endpoints,
			Name:        name,
			Permission:  perm,
			PINRequired: hasPIN,
			ExpiresAt:   expUnix,
			Version:     NCShareProtocolVersion,
		}

		magnetURI, err := FormatMagnetURI(payload, name)
		if err != nil {
			_ = tunnelMgr.Stop()
			m.mu.Unlock()
			continue
		}

		createdAt := state.CreatedAt
		if createdAt.IsZero() {
			createdAt = time.Now()
		}

		inst := &NCShareHostInstance{
			ShareID:      shareID,
			LocalPath:    canonicalPath,
			Name:         name,
			Token:        token,
			Permission:   perm,
			PINHash:      state.PINHash,
			PINSalt:      state.PINSalt,
			PINRequired:  hasPIN,
			Port:         m.port,
			UseTunnel:    state.UseTunnel,
			Persistent:   true,
			CreatedAt:    createdAt,
			ExpiresAt:    state.ExpiresAt,
			MaxUploadMB:  state.MaxUploadMB,
			MagnetURI:    magnetURI,
			DirectURL:    directURL,
			TunnelURL:    tunnelURL,
			TunnelMgr:    tunnelMgr,
			Sessions:     make(map[string]*NCShareSession),
			ClientSess:   make(map[string]string),
			RevokedIDs:   make(map[string]bool),
		}

		m.shares[shareID] = inst
		m.sharesByPath[canonicalPath] = shareID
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
	// Set standard security and identification headers
	w.Header().Set(HeaderNCShareServer, "NCommander/2.x")
	w.Header().Set(HeaderNCShareServerTime, strconv.FormatInt(time.Now().Unix(), 10))

	// 1. Identify Target Share
	var shareID string
	cleanPath := path.Clean(r.URL.Path)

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

	if inst == nil {
		writeNCShareError(w, http.StatusUnauthorized, NCShareErrUnauthorized, "unauthorized: invalid or missing share identifier")
		return
	}

	// 2. Authenticate Token
	if token == "" || token != inst.Token {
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
		clientID = "client-" + ExtractClientIP(r.RemoteAddr)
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
		if err := VerifyPIN(r.RemoteAddr, pin, expected, snap.PINSalt, m.limiter); err != nil {
			if errors.Is(err, ErrPINLocked) {
				writeNCShareError(w, http.StatusTooManyRequests, NCShareErrPINLocked, "too many failed PIN attempts")
				return
			}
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
			RemoteIP:    ExtractClientIP(r.RemoteAddr),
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
		m.handleContent(w, r, inst, snap)
	case "heartbeat":
		m.handleHeartbeat(w, r, inst, snap, sessID)
	default:
		writeNCShareError(w, http.StatusNotFound, NCShareErrNotFound, "endpoint not found")
	}
}

// ---------------------------------------------------------
// Endpoint Handlers
// ---------------------------------------------------------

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

	m.activityBuffer.Add(NCShareActivityEvent{
		ShareID:   inst.ShareID,
		Action:    NCShareActionBrowse,
		Status:    NCShareStatusCompleted,
		Path:      cleanRel,
		Timestamp: time.Now(),
	})

	// If called as /list or with ?raw=true, return raw slice; else return {"entries": [...]}
	if endpoint == "list" || r.URL.Query().Get("raw") == "true" {
		if fileEntries == nil {
			fileEntries = []FileEntry{}
		}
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

	// Register transfer cancellation on session
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	inst.mu.Lock()
	if sess, ok := inst.Sessions[sessID]; ok {
		sess.CancelFunc = cancel
		sess.ActiveTransfer = relPath
	}
	inst.mu.Unlock()

	defer func() {
		inst.mu.Lock()
		if sess, ok := inst.Sessions[sessID]; ok {
			sess.CancelFunc = nil
			sess.ActiveTransfer = ""
		}
		inst.mu.Unlock()
	}()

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

	// Register transfer cancellation on session
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	r = r.WithContext(ctx)

	inst.mu.Lock()
	if sess, ok := inst.Sessions[sessID]; ok {
		sess.CancelFunc = cancel
		sess.ActiveTransfer = relPath
	}
	inst.mu.Unlock()

	defer func() {
		inst.mu.Lock()
		if sess, ok := inst.Sessions[sessID]; ok {
			sess.CancelFunc = nil
			sess.ActiveTransfer = ""
		}
		inst.mu.Unlock()
	}()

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
	if ctx.Err() != nil {
		m.activityBuffer.Add(NCShareActivityEvent{
			ShareID:   inst.ShareID,
			Action:    NCShareActionUpload,
			Status:    NCShareStatusBlocked,
			Path:      relPath,
			BytesXfer: written,
			ErrorMsg:  "transfer aborted: session terminated",
			Timestamp: time.Now(),
		})
		writeNCShareError(w, http.StatusForbidden, NCShareErrSessionRevoked, "session terminated during transfer")
		return
	}
	if err != nil {
		writeNCShareError(w, http.StatusInternalServerError, "WRITE_ERROR", err.Error())
		return
	}

	// Atomic rename to destination
	if err := os.Rename(tmpName, safePath); err != nil {
		writeNCShareError(w, http.StatusInternalServerError, "RENAME_ERROR", err.Error())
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

func (m *NCShareHostManager) handleContent(w http.ResponseWriter, r *http.Request, inst *NCShareHostInstance, snap NCShareSettingsSnapshot) {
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

		bodyBytes, err := io.ReadAll(r.Body)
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
