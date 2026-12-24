package ncommander

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/fsutil"
	"gdrive_mirror_wails/pkg/dropbox"
	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/pkg/i18n"
	"google.golang.org/api/drive/v3"
)

// Manager is the top-level facade coordinating sources, remote connections, and operations
type Manager struct {
	localSource    *LocalFileSource
	gdriveSource   *GDriveFileSource
	gdriveSources  map[string]*GDriveFileSource
	dropboxSources map[string]*DropboxFileSource
	remoteSources  map[string]FileSource
	search         searchStore // etkin dosya araması (search_store.go)
	transferEngine *TransferEngine
	hostManager    *NCShareHostManager
	logger         func(string, string)
	eventEmitter   func(string, interface{})
	mu             sync.RWMutex
	// now is the clock for pause/resume decisions (nil = time.Now; tests).
	now func() time.Time
	// resumeMu serializes resumes; resumedIDs: job records this session
	// already resumed (replaced), so a late duplicate request is a no-op.
	resumeMu   sync.Mutex
	resumedIDs map[string]bool
	// diff: the single active diff list (DiffSet), its item locks and the
	// jobs holding them (diff_store.go).
	diff diffStore
	// defaultGDriveAccount resolves the account ID of the default Drive
	// source ("gdrive"), so it is recognized as the same Drive as
	// "gdrive:<id>" (nil or "" = unknown).
	defaultGDriveAccount func() string
}

func NewManager(driveSrv *drive.Service, logger func(string, string), eventEmitter func(string, interface{})) *Manager {
	m := &Manager{
		localSource:    NewLocalFileSource(),
		gdriveSource:   NewGDriveFileSource(driveSrv),
		gdriveSources:  make(map[string]*GDriveFileSource),
		dropboxSources: make(map[string]*DropboxFileSource),
		remoteSources:  make(map[string]FileSource),
		transferEngine: NewTransferEngine(logger, eventEmitter),
		logger:         logger,
		eventEmitter:   eventEmitter,
		hostManager:    NewNCShareHostManager(),
	}
	if m.hostManager != nil {
		if logger != nil {
			m.hostManager.SetLogger(logger)
		}
		if eventEmitter != nil {
			m.hostManager.SetOnActivity(func(ev NCShareActivityEvent) {
				eventEmitter("nc:share-activity", ev)
			})
		}
	}
	m.transferEngine.SourceResolver = m.GetSource
	// WP7 review: a trashed orphan folder may be cached by another Drive
	// source instance of the same account (default source vs. per account).
	m.transferEngine.afterDriveTrash = m.InvalidateAllGDriveCaches
	// Diff list store: locks follow the queue jobs (§12.5, §10.3).
	m.transferEngine.SetJobQueuedHook(m.diffJobQueued)
	m.transferEngine.SetJobFinishedHook(func(jobID, status string) {
		m.diffJobFinished(jobID, status)
		m.searchJobFinished(jobID, status) // arama sonuçlarının işlem durumu
	})
	return m
}

func (m *Manager) SetDriveService(srv *drive.Service) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gdriveSource.SetService(srv)
}

func (m *Manager) RegisterGDriveAccount(accountID, email string, srv *drive.Service) *GDriveFileSource {
	m.mu.Lock()
	defer m.mu.Unlock()
	src := NewGDriveFileSourceWithAccount(srv, accountID, email)
	m.gdriveSources[accountID] = src
	return src
}

func (m *Manager) UnregisterGDriveAccount(accountID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.gdriveSources, accountID)
}

// RegisterDropboxAccount registers (or replaces) one Dropbox account source.
func (m *Manager) RegisterDropboxAccount(accountID, email string, mode dropbox.AccessMode, client *dropbox.Client) *DropboxFileSource {
	m.mu.Lock()
	defer m.mu.Unlock()
	src := NewDropboxFileSource(accountID, email, mode, client)
	m.dropboxSources[accountID] = src
	return src
}

// UnregisterDropboxAccount removes a Dropbox account source.
func (m *Manager) UnregisterDropboxAccount(accountID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.dropboxSources, accountID)
}

// InvalidateAllGDriveCaches clears folder ID and index caches for all registered Google Drive sources
func (m *Manager) InvalidateAllGDriveCaches() {
	m.mu.RLock()
	var sources []*GDriveFileSource
	if m.gdriveSource != nil {
		sources = append(sources, m.gdriveSource)
	}
	for _, src := range m.gdriveSources {
		if src != nil {
			sources = append(sources, src)
		}
	}
	for _, src := range m.remoteSources {
		if gSrc, ok := src.(*GDriveFileSource); ok && gSrc != nil {
			sources = append(sources, gSrc)
		}
	}
	m.mu.RUnlock()
	for _, src := range sources {
		src.InvalidateCache()
	}
}

func (m *Manager) SetCallbacks(logger func(string, string), eventEmitter func(string, interface{})) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logger = logger
	m.eventEmitter = eventEmitter
	m.transferEngine.Logger = logger
	m.transferEngine.EventEmitter = eventEmitter
	if m.hostManager != nil {
		if logger != nil {
			m.hostManager.SetLogger(logger)
		}
		if eventEmitter != nil {
			m.hostManager.SetOnActivity(func(ev NCShareActivityEvent) {
				eventEmitter("nc:share-activity", ev)
			})
		}
	}
}

func (m *Manager) emitEvent(name string, payload interface{}) {
	m.mu.RLock()
	emitter := m.eventEmitter
	m.mu.RUnlock()
	if emitter != nil {
		emitter(name, payload)
	}
}

// HostManager returns the active NCShareHostManager instance.
func (m *Manager) HostManager() *NCShareHostManager {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.hostManager
}

// SetHostManager sets or replaces the NCShareHostManager instance.
func (m *Manager) SetHostManager(hm *NCShareHostManager) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hostManager = hm
}

// ResetHostManager closes the current in-process NCShareHostManager (releasing ports and tunnels)
// and installs a fresh idle instance.
func (m *Manager) ResetHostManager() {
	m.mu.Lock()
	old := m.hostManager
	logger := m.logger
	emitter := m.eventEmitter
	fresh := NewNCShareHostManager()
	if fresh != nil {
		if logger != nil {
			fresh.SetLogger(logger)
		}
		if emitter != nil {
			fresh.SetOnActivity(func(ev NCShareActivityEvent) {
				emitter("nc:share-activity", ev)
			})
		}
	}
	m.hostManager = fresh
	m.mu.Unlock()

	if old != nil {
		_ = old.Close()
	}
}

func (m *Manager) resolveGDriveAccountService(accountID string) (*drive.Service, string, string) {
	accID := strings.TrimSpace(accountID)

	m.mu.RLock()
	var candidate *GDriveFileSource
	if accID == "" || strings.EqualFold(accID, "default") {
		candidate = m.gdriveSource
	} else {
		if src, ok := m.gdriveSources[accID]; ok && src != nil {
			candidate = src
		} else {
			for id, src := range m.gdriveSources {
				if src != nil && strings.EqualFold(id, accID) {
					candidate = src
					break
				}
			}
		}
		if candidate == nil && m.gdriveSource != nil && strings.EqualFold(m.gdriveSource.AccountID(), accID) {
			candidate = m.gdriveSource
		}
	}

	var allNamed []*GDriveFileSource
	if candidate == m.gdriveSource && len(m.gdriveSources) > 0 {
		for _, src := range m.gdriveSources {
			if src != nil {
				allNamed = append(allNamed, src)
			}
		}
	}
	m.mu.RUnlock()

	if candidate != nil {
		srv := candidate.Service()
		id := candidate.AccountID()
		email := candidate.Email()
		// If default m.gdriveSource shares the same *drive.Service as a named account,
		// prefer the named account's ID and email so same-account optimizations match.
		if srv != nil && id == "" {
			for _, named := range allNamed {
				if named.Service() == srv {
					if nid := named.AccountID(); nid != "" {
						id = nid
					}
					if nemail := named.Email(); nemail != "" {
						email = nemail
					}
					break
				}
			}
		}
		if srv != nil {
			return srv, id, email
		}
	}

	// Fallback if requesting default and only named accounts are populated
	if (accID == "" || strings.EqualFold(accID, "default")) && len(allNamed) > 0 {
		for _, named := range allNamed {
			if srv := named.Service(); srv != nil {
				return srv, named.AccountID(), named.Email()
			}
		}
	}
	return nil, accID, ""
}

func (m *Manager) newGDriveLinkSource(profile config.RemoteServerProfile) (*GDriveFileSource, error) {
	itemID := strings.TrimSpace(profile.DriveItemID)
	resKey := strings.TrimSpace(profile.DriveResourceKey)
	if itemID == "" && strings.TrimSpace(profile.ShareURL) != "" {
		parsedID, parsedKey, err := ParseGDriveShareURL(profile.ShareURL)
		if err != nil {
			return nil, err
		}
		itemID = parsedID
		if resKey == "" {
			resKey = parsedKey
		}
	}
	if itemID == "" {
		return nil, fmt.Errorf("geçersiz Google Drive paylaşım bağlantısı")
	}

	accountID := strings.TrimSpace(profile.DriveAccountID)
	opts := ScopedGDriveOptions{
		ResourceKey: resKey,
		AccountID:   accountID,
		ServiceResolver: func() (*drive.Service, string, string) {
			return m.resolveGDriveAccountService(accountID)
		},
	}
	if profile.DriveItemIsFile {
		opts.SingleFileID = itemID
	} else {
		opts.RootFolderID = itemID
	}
	return NewScopedGDriveFileSource(nil, opts), nil
}

// InspectGDriveLink parses and validates a Google Drive share URL using the specified
// (or default) connected Google Drive account.
func (m *Manager) InspectGDriveLink(ctx context.Context, rawURL string, accountID string) (*GDriveLinkPreview, error) {
	srv, accID, accEmail := m.resolveGDriveAccountService(accountID)
	return InspectGDriveLink(ctx, srv, accID, accEmail, rawURL)
}

func (m *Manager) RegisterRemoteProfile(profile config.RemoteServerProfile) FileSource {
	m.mu.Lock()
	defer m.mu.Unlock()

	protocol := strings.ToLower(strings.TrimSpace(profile.Protocol))
	magnet := strings.TrimSpace(profile.MagnetURI)
	isNCShare := protocol == string(SourceNCShare) || strings.HasPrefix(magnet, NCShareMagnetPrefix)
	isGDriveLink := protocol == string(SourceGDriveLink)

	if profile.ID == "" {
		if isNCShare && strings.HasPrefix(magnet, NCShareMagnetPrefix) {
			if payload, _, err := ParseMagnetURI(magnet); err == nil && payload != nil && payload.ShareID != "" {
				profile.ID = payload.ShareID
			}
		}
		if profile.ID == "" {
			profile.ID = fmt.Sprintf("remote_%d", fsutil.UniqueNano())
		}
	}

	// Clean up existing instance if already registered
	if oldSrc, exists := m.remoteSources[profile.ID]; exists && oldSrc != nil {
		if closer, ok := oldSrc.(interface{ Close() error }); ok {
			_ = closer.Close()
		} else if closer, ok := oldSrc.(interface{ Close() }); ok {
			closer.Close()
		}
	}

	var src FileSource
	if strings.EqualFold(protocol, "sftp") {
		src = NewSFTPFileSource(profile)
	} else if isNCShare {
		ncSrc, err := NewNCShareFileSource(profile)
		if err != nil && m.logger != nil {
			m.logger("WARN", i18n.Tf("log_manager_001", "NCShare FileSource oluşturulamadı: %v", err))
		}
		src = ncSrc
	} else if isGDriveLink {
		gdSrc, err := m.newGDriveLinkSource(profile)
		if err != nil && m.logger != nil {
			m.logger("WARN", i18n.Tf("log_manager_002", "Google Drive paylaşım bağlantısı kaynağı oluşturulamadı: %v", err))
		}
		src = gdSrc
	} else {
		ftpSrc := NewFTPFileSource(profile)
		ftpSrc.SetLogger(m.logCurrent)
		src = ftpSrc
	}

	m.remoteSources[profile.ID] = src
	if profile.Protocol != "" && !isGDriveLink {
		m.remoteSources[strings.ToLower(profile.Protocol)] = src
	}
	if isNCShare {
		m.remoteSources[string(SourceNCShare)] = src
		if ncSrc, ok := src.(interface{ ShareID() string }); ok && ncSrc.ShareID() != "" {
			m.remoteSources["ncshare:"+ncSrc.ShareID()] = src
		}
	}
	if isGDriveLink {
		m.remoteSources["gdrive_link:"+profile.ID] = src
	}
	return src
}

func (m *Manager) RemoveRemoteProfile(profileID string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	targetSrc := m.remoteSources[profileID]
	if targetSrc == nil {
		for _, alias := range []string{"profile:" + profileID, "ncshare:" + profileID, "gdrive_link:" + profileID} {
			if s := m.remoteSources[alias]; s != nil {
				targetSrc = s
				break
			}
		}
	}
	if targetSrc != nil {
		if closer, ok := targetSrc.(interface{ Close() error }); ok {
			_ = closer.Close()
		} else if closer, ok := targetSrc.(interface{ Close() }); ok {
			closer.Close()
		}
		for k, v := range m.remoteSources {
			if v == targetSrc {
				delete(m.remoteSources, k)
			}
		}
	}
	delete(m.remoteSources, profileID)
	delete(m.remoteSources, "profile:"+profileID)
	delete(m.remoteSources, "ncshare:"+profileID)
	delete(m.remoteSources, "gdrive_link:"+profileID)
}

func (m *Manager) TestConnection(ctx context.Context, profile config.RemoteServerProfile) (bool, error) {
	protocol := strings.ToLower(strings.TrimSpace(profile.Protocol))
	magnet := strings.TrimSpace(profile.MagnetURI)
	isNCShare := protocol == string(SourceNCShare) || strings.HasPrefix(magnet, NCShareMagnetPrefix)
	isGDriveLink := protocol == string(SourceGDriveLink)

	if isGDriveLink {
		srv, accID, accEmail := m.resolveGDriveAccountService(profile.DriveAccountID)
		target := strings.TrimSpace(profile.ShareURL)
		if target == "" {
			target = strings.TrimSpace(profile.DriveItemID)
		}
		preview, err := InspectGDriveLink(ctx, srv, accID, accEmail, target)
		if err != nil {
			return false, err
		}
		profile.DriveItemID = preview.ItemID
		profile.DriveResourceKey = preview.ResourceKey
		profile.DriveItemIsFile = !preview.IsFolder
		gdSrc, err := m.newGDriveLinkSource(profile)
		if err != nil {
			return false, err
		}
		if _, err := gdSrc.List(ctx, "/"); err != nil {
			return false, err
		}
		return true, nil
	}

	var src FileSource
	if strings.EqualFold(protocol, "sftp") {
		sftpSrc := NewSFTPFileSource(profile)
		defer sftpSrc.Close()
		src = sftpSrc
	} else if isNCShare {
		ncSrc, err := NewNCShareFileSource(profile)
		if err != nil {
			return false, err
		}
		defer ncSrc.Close()
		src = ncSrc
	} else {
		ftpSrc := NewFTPFileSource(profile)
		defer ftpSrc.Close()
		ftpSrc.SetLogger(m.logCurrent)
		src = ftpSrc
	}

	root := profile.RootPath
	if root == "" {
		root = "/"
	}
	_, err := src.List(ctx, root)
	if err != nil {
		return false, err
	}
	return true, nil
}

func (m *Manager) GetSource(kind string) (FileSource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	k := strings.ToLower(strings.TrimSpace(kind))
	switch k {
	case string(SourceLocal):
		return m.localSource, nil
	case string(SourceGDrive):
		return m.gdriveSource, nil
	case string(SourceDropbox):
		return nil, fmt.Errorf("Dropbox hesabı belirtilmedi; dropbox:<hesap-id> kullanın")
	default:
		// Dropbox with account ID: "dropbox:<id>". Dropbox has no implicit
		// default account, so a bare "dropbox" is not resolved.
		if strings.HasPrefix(k, "dropbox:") {
			accID := strings.TrimSpace(k[len("dropbox:"):])
			if accID == "" {
				return nil, fmt.Errorf("Dropbox hesabı belirtilmedi: %s", kind)
			}
			if src, ok := m.dropboxSources[accID]; ok {
				return src, nil
			}
			for id, src := range m.dropboxSources {
				if strings.EqualFold(id, accID) {
					return src, nil
				}
			}
			return nil, fmt.Errorf("Dropbox hesabı bulunamadı: %s", accID)
		}

		// 1. Google Drive with account ID: "gdrive:<id>"
		if strings.HasPrefix(k, "gdrive:") {
			accID := strings.TrimPrefix(kind, "gdrive:")
			if accID == "" || accID == "default" {
				return m.gdriveSource, nil
			}
			if src, ok := m.gdriveSources[accID]; ok {
				return src, nil
			}
			for id, src := range m.gdriveSources {
				if strings.EqualFold(id, accID) {
					return src, nil
				}
			}
			return nil, fmt.Errorf("Google Drive hesabı bulunamadı: %s", accID)
		}

		// 2. Profile prefix: "profile:<id>"
		if strings.HasPrefix(k, "profile:") {
			profID := strings.TrimSpace(kind[len("profile:"):])
			if profID == "" {
				return nil, fmt.Errorf("geçersiz profil kimliği: %s", kind)
			}
			if src, ok := m.remoteSources[profID]; ok {
				return src, nil
			}
			for id, src := range m.remoteSources {
				if strings.EqualFold(id, profID) {
					return src, nil
				}
			}
			return nil, fmt.Errorf("uzak sunucu profili bulunamadı: %s", profID)
		}

		// 3. Raw Magnet URI: "ncshare://v1/..."
		if strings.HasPrefix(k, NCShareMagnetPrefix) {
			for _, src := range m.remoteSources {
				if ncSrc, ok := src.(interface{ MagnetURI() string }); ok {
					if ncSrc.MagnetURI() == kind {
						return src, nil
					}
				}
			}
			if payload, _, err := ParseMagnetURI(kind); err == nil && payload != nil {
				for _, src := range m.remoteSources {
					if ncSrc, ok := src.(interface{ ShareID() string }); ok {
						if strings.EqualFold(ncSrc.ShareID(), payload.ShareID) {
							return src, nil
						}
					}
				}
			}
			return nil, fmt.Errorf("ncshare magnet bağlantısı kayıtlı bir profil ile eşleşmedi: %s", kind)
		}

		// 4. NCShare prefix: "ncshare:<id>"
		if strings.HasPrefix(k, "ncshare:") {
			target := strings.TrimSpace(kind[len("ncshare:"):])
			if target == "" {
				if src, ok := m.remoteSources[string(SourceNCShare)]; ok {
					return src, nil
				}
				return nil, fmt.Errorf("geçersiz ncshare kaynağı: %s", kind)
			}
			if src, ok := m.remoteSources[target]; ok {
				return src, nil
			}
			for id, src := range m.remoteSources {
				if strings.EqualFold(id, target) {
					return src, nil
				}
			}
			for _, src := range m.remoteSources {
				if ncSrc, ok := src.(interface{ ShareID() string }); ok {
					if strings.EqualFold(ncSrc.ShareID(), target) {
						return src, nil
					}
				}
			}
			return nil, fmt.Errorf("ncshare kaynağı bulunamadı: %s", target)
		}

		// 5. Bare "ncshare"
		if k == string(SourceNCShare) {
			if src, ok := m.remoteSources[string(SourceNCShare)]; ok {
				return src, nil
			}
			var singleMatch FileSource
			matchCount := 0
			for _, src := range m.remoteSources {
				if src.Kind() == SourceNCShare {
					singleMatch = src
					matchCount++
				}
			}
			if matchCount == 1 {
				return singleMatch, nil
			} else if matchCount > 1 {
				return nil, fmt.Errorf("birden fazla aktif ncshare kaynağı mevcut, lütfen profil veya paylaşım ID belirtin (örn: ncshare:<id>)")
			}
		}

		// 6. Direct lookup by key in m.remoteSources
		if src, ok := m.remoteSources[kind]; ok {
			return src, nil
		}
		if src, ok := m.remoteSources[k]; ok {
			return src, nil
		}
		for id, src := range m.remoteSources {
			if strings.EqualFold(id, kind) {
				return src, nil
			}
		}

		return nil, fmt.Errorf("tanımsız veya yapılandırılmamış dosya kaynağı: %s", kind)
	}
}

func (m *Manager) GetDrives() []FileEntry {
	return GetDrives()
}

func (m *Manager) ResolveGDriveFolderID(ctx context.Context, virtualPath string) (string, error) {
	if m.gdriveSource == nil {
		return "", fmt.Errorf("Google Drive servisi bağlı değil")
	}
	return m.gdriveSource.ResolveFolderID(ctx, virtualPath)
}

func (m *Manager) ListEntries(ctx context.Context, sourceKind string, targetPath string) ([]FileEntry, error) {
	if sourceKind == string(SourceLocal) && IsArchivePath(targetPath) {
		archiveFile, innerPath := SplitArchivePath(targetPath)
		return ListArchiveEntries(archiveFile, innerPath)
	}

	src, err := m.GetSource(sourceKind)
	if err != nil {
		return nil, err
	}
	entries, err := src.List(ctx, targetPath)
	if err != nil {
		return nil, err
	}
	if (sourceKind == string(SourceLocal) || strings.HasPrefix(sourceKind, "local")) && m.hostManager != nil {
		entries = m.hostManager.AnnotateEntries(entries)
	}
	return entries, nil
}

func (m *Manager) StartTransfer(
	ctx context.Context,
	op OperationType,
	srcKind string,
	items []string,
	targetKind string,
	targetDir string,
	conflict ConflictAction,
	workerCount int,
	maxSpeedMBps int,
) error {
	return m.StartTransferWithOptions(ctx, op, srcKind, items, targetKind, targetDir, conflict, workerCount, maxSpeedMBps, false)
}

// StartTransferWithOptions starts (or queues) a copy/move job with optional local override
// bypassing the cloud relay for this job only.
func (m *Manager) StartTransferWithOptions(
	ctx context.Context,
	op OperationType,
	srcKind string,
	items []string,
	targetKind string,
	targetDir string,
	conflict ConflictAction,
	workerCount int,
	maxSpeedMBps int,
	forceLocal bool,
) error {
	src, tgt, err := m.transferSources(srcKind, targetKind)
	if err != nil {
		return err
	}

	if !forceLocal && m.transferEngine != nil {
		if bridge := m.transferEngine.GetCloudRelay(); bridge != nil &&
			bridge.IsEnabled() &&
			bridge.ProviderName() == config.CloudRelayProviderRelayServer &&
			bridge.SupportsPair(src, tgt) {
			if rb, ok := bridge.(*NCommanderCloudRelayBridge); ok {
				if tErr := refuseRelayTwins(ctx, src, items); tErr != nil {
					return tErr
				}
				info, rErr := rb.SubmitServerJob(ctx, op, src, tgt, items, targetDir, conflict)
				if rErr != nil {
					return rErr
				}
				if m.transferEngine.queueDB != nil && info != nil {
					_ = m.transferEngine.queueDB.UpsertRemoteRelayJob(*info, 0)
				}
				if info != nil {
					m.transferEngine.log("INFO", fmt.Sprintf("☁️ Bulut Röle Sunucusuna teslim edildi (job=%s, %d kök öğe). Uygulamayı kapatabilirsiniz.", info.ID, len(items)))
				}
				return nil
			}
		}
	}

	return m.transferEngine.startTransferWithOptions(ctx, op, src, items, tgt, targetDir, conflict, workerCount, maxSpeedMBps, nil, "", forceLocal)
}

// SetCloudRelay configures (or disables, when nil) the cloud relay bridge on the engine.
func (m *Manager) SetCloudRelay(bridge CloudRelayBridge) {
	if m == nil || m.transferEngine == nil {
		return
	}
	m.transferEngine.SetCloudRelay(bridge)
}

// CheckCloudRelay evaluates whether a (srcKind -> targetKind) transfer is eligible for
// the cloud relay, whether it is enabled, and probes its live reachability.
func (m *Manager) CheckCloudRelay(ctx context.Context, srcKind, targetKind string) CloudRelayPrecheckResult {
	res := CloudRelayPrecheckResult{}
	if m == nil || m.transferEngine == nil {
		return res
	}
	bridge := m.transferEngine.GetCloudRelay()
	if bridge == nil {
		return res
	}
	res.Provider = bridge.ProviderName()
	res.Enabled = bridge.IsEnabled()

	src, tgt, err := m.transferSources(srcKind, targetKind)
	if err != nil {
		return res
	}
	res.Eligible = bridge.SupportsPair(src, tgt)
	if !res.Eligible || !res.Enabled {
		return res
	}

	hc, hcErr := bridge.HealthCheck(ctx)
	if hc != nil {
		res.Available = hc.OK
		res.Version = hc.Version
		res.LatencyMs = hc.LatencyMs
		res.Error = hc.Error
		if hc.Provider != "" {
			res.Provider = hc.Provider
		}
	}
	if hcErr != nil && res.Error == "" {
		res.Error = hcErr.Error()
		res.Available = false
	}
	return res
}

// StartTransferDetailed starts (or queues) a copy/move job from item details
// and returns its job id. It goes through the same engine entry as
// StartTransfer (same queue record, events and resume), but every item may
// carry a RelTarget (its target folder below targetDir) and snapshots.
// diffID and cleanupDirs are kept on the in-memory job only. workerCount and
// maxSpeedMBps are defaulted like StartTransfer's (<=0: 4 workers, no limit).
func (m *Manager) StartTransferDetailed(
	ctx context.Context,
	op OperationType,
	srcKind string,
	details []QueueItemDetail,
	tgtKind string,
	targetDir string,
	conflict ConflictAction,
	workerCount int,
	maxSpeedMBps int,
	diffID string,
	cleanupDirs []string,
) (string, error) {
	return m.StartTransferDetailedWithOptions(ctx, op, srcKind, details, tgtKind, targetDir, conflict, workerCount, maxSpeedMBps, diffID, cleanupDirs, false)
}

// StartTransferDetailedWithOptions is like StartTransferDetailed with an explicit
// forceLocal flag that bypasses the cloud relay server for this job only.
func (m *Manager) StartTransferDetailedWithOptions(
	ctx context.Context,
	op OperationType,
	srcKind string,
	details []QueueItemDetail,
	tgtKind string,
	targetDir string,
	conflict ConflictAction,
	workerCount int,
	maxSpeedMBps int,
	diffID string,
	cleanupDirs []string,
	forceLocal bool,
) (string, error) {
	if op != OpCopy && op != OpMove {
		return "", fmt.Errorf("desteklenmeyen aktarım türü: %s", op)
	}
	if len(details) == 0 {
		return "", fmt.Errorf("aktarılacak öğe yok")
	}
	items := make([]QueueItemDetail, len(details))
	for i, d := range details {
		if strings.TrimSpace(d.Path) == "" {
			return "", fmt.Errorf("aktarım öğesinin yolu boş (sıra %d)", i)
		}
		if !validRelTarget(d.RelTarget) {
			return "", fmt.Errorf("geçersiz göreli hedef yolu: %q (%s)", d.RelTarget, d.Path)
		}
		if !validTargetName(d.TargetName) {
			return "", fmt.Errorf("geçersiz hedef adı: %q (%s)", d.TargetName, d.Path)
		}
		if d.Name == "" {
			d.Name = extractBaseName(d.Path)
		}
		items[i] = d
	}
	src, tgt, err := m.transferSources(srcKind, tgtKind)
	if err != nil {
		return "", err
	}
	if !forceLocal && m.transferEngine != nil {
		if bridge := m.transferEngine.GetCloudRelay(); bridge != nil &&
			bridge.IsEnabled() &&
			bridge.ProviderName() == config.CloudRelayProviderRelayServer &&
			bridge.SupportsPair(src, tgt) {
			if rb, ok := bridge.(*NCommanderCloudRelayBridge); ok {
				info, rErr := rb.SubmitManifestJob(ctx, op, src, tgt, items, targetDir, conflict)
				if rErr != nil {
					return "", rErr
				}
				if m.transferEngine.queueDB != nil && info != nil {
					_ = m.transferEngine.queueDB.UpsertRemoteRelayJob(*info, 0)
				}
				if info != nil {
					m.emitEvent("cloudrelay:jobs-changed", map[string]string{"action": "created", "remote_job_id": info.ID})
					m.transferEngine.log("INFO", fmt.Sprintf("☁️ Manifest işi Bulut Röle Sunucusuna teslim edildi (job=%s, %d öğe). Uygulamayı kapatabilirsiniz.", info.ID, len(items)))
					return "relay:" + info.ID, nil
				}
				return "", fmt.Errorf("bulut röle sunucusundan iş kimliği alınamadı")
			}
		}
	}
	var cleanup []string
	if len(cleanupDirs) > 0 {
		cleanup = append([]string(nil), cleanupDirs...)
	}
	return m.transferEngine.startTransferDetails(ctx, op, src, items, tgt, targetDir, conflict, workerCount, maxSpeedMBps, nil, "", diffID, cleanup)
}

// transferSources resolves the source and target of a transfer job.
func (m *Manager) transferSources(srcKind, tgtKind string) (FileSource, FileSource, error) {
	src, err := m.GetSource(srcKind)
	if err != nil {
		return nil, nil, err
	}
	tgt, err := m.GetSource(tgtKind)
	if err != nil {
		return nil, nil, err
	}
	return src, tgt, nil
}

func (m *Manager) IsRunning() bool {
	if m.transferEngine != nil {
		return m.transferEngine.IsRunning()
	}
	return false
}

func (m *Manager) Pause() {
	m.transferEngine.Pause()
}

func (m *Manager) Resume() {
	m.transferEngine.Resume()
}

func (m *Manager) Stop() {
	m.transferEngine.Stop()
	m.mu.Lock()
	hm := m.hostManager
	m.mu.Unlock()
	if hm != nil {
		_ = hm.Close()
	}
}

func (m *Manager) Cancel() {
	m.transferEngine.Stop()
}

// CancelActiveJob cancels only the currently running active transfer job, moving to the next queued job
func (m *Manager) CancelActiveJob() {
	if m.transferEngine != nil {
		m.transferEngine.CancelActiveJob()
	}
}

// CancelAllJobs cancels the active transfer job and clears all queued transfers
func (m *Manager) CancelAllJobs() {
	if m.transferEngine != nil {
		m.transferEngine.CancelAllJobs()
	}
}

// ResumeCircuitBreaker manually skips remaining cooldown and immediately enters HALF_OPEN Canary mode
func (m *Manager) ResumeCircuitBreaker() {
	if m.transferEngine != nil {
		m.transferEngine.ResumeCircuitBreaker()
	}
}

// RetryFailedItems retrieves all failed items for jobID and enqueues them as a new transfer job
func (m *Manager) RetryFailedItems(jobID string) error {
	if m.transferEngine == nil {
		return fmt.Errorf("aktarım motoru başlatılmamış")
	}
	return m.transferEngine.RetryFailedItems(jobID)
}

// CancelQueueJob cancels a specific job by ID (either active or waiting in queue)
func (m *Manager) CancelQueueJob(jobID string) error {
	if m.transferEngine != nil {
		return m.transferEngine.CancelQueueJob(jobID)
	}
	return nil
}

// ReorderQueue moves a waiting queued job to newIndex and updates priorities
func (m *Manager) ReorderQueue(jobID string, newIndex int) error {
	if m.transferEngine != nil {
		return m.transferEngine.ReorderQueue(jobID, newIndex)
	}
	return nil
}

// InitQueueDB initializes the persistent SQLite WAL queue database and attaches it to the transfer engine
func (m *Manager) InitQueueDB(dbPath string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	qdb, err := NewQueueDB(dbPath)
	if err != nil {
		return err
	}
	m.transferEngine.SetQueueDB(qdb)
	return nil
}

// GetQueueDB returns the persistent SQLite queue database
func (m *Manager) GetQueueDB() *QueueDB {
	if m == nil || m.transferEngine == nil {
		return nil
	}
	return m.transferEngine.GetQueueDB()
}

// GetPendingJobs returns the jobs of the queue drawer: PENDING jobs, then
// PAUSED_QUOTA jobs (WP4) with their reason and resume time.
func (m *Manager) GetPendingJobs() ([]TransferJobRecord, error) {
	qdb := m.GetQueueDB()
	if qdb == nil {
		return nil, nil
	}
	return qdb.GetQueueJobs()
}

// GetJobPreview retrieves an ephemeral shallow preview of items for a pending or running transfer job
func (m *Manager) GetJobPreview(jobID string) (*QueuePreviewResult, error) {
	if m == nil || m.transferEngine == nil {
		return nil, fmt.Errorf("transfer motoru başlatılmamış")
	}
	return m.transferEngine.GetJobPreview(jobID)
}

// GetFailedItems returns all failed items for a specific job or all failed items from SQLite
func (m *Manager) GetFailedItems(jobID string) ([]QueueItemRecord, error) {
	qdb := m.GetQueueDB()
	if qdb == nil {
		return nil, nil
	}
	return qdb.GetFailedItems(jobID)
}

// GetUnfinishedJobs returns pending or running jobs from previous sessions
func (m *Manager) GetUnfinishedJobs() ([]TransferJobRecord, error) {
	qdb := m.GetQueueDB()
	if qdb == nil {
		return nil, nil
	}
	return qdb.GetUnfinishedJobs()
}

// ClearUnfinishedJobs clears the jobs of the persistent SQLite queue
// database, except PAUSED_QUOTA jobs whose resume time is still ahead (WP4:
// the user has not been asked about them yet).
func (m *Manager) ClearUnfinishedJobs() error {
	qdb := m.GetQueueDB()
	if qdb == nil {
		return nil
	}
	err := m.transferEngine.clearKeepingLiveJobs(func(live []string) error {
		return qdb.ClearJobsExceptScheduled(m.clock(), live...)
	})
	// Cleared jobs never finish: release the diff list locks they held.
	m.diffQueueCleared()
	return err
}

// ResumeUnfinishedJobs resumes the unfinished jobs found in SQLite (the user
// agreed at startup): PENDING/RUNNING jobs and PAUSED_QUOTA jobs that are due
// or wait for a manual resume (Drive full). PAUSED_QUOTA jobs whose resume
// time is still ahead stay paused (WP4). Each job keeps its original worker
// count, speed limit and conflict policy and skips its completed files.
func (m *Manager) ResumeUnfinishedJobs(ctx context.Context) error {
	qdb := m.GetQueueDB()
	if qdb == nil {
		return fmt.Errorf("kuyruk veritabanı başlatılmamış")
	}

	jobs, err := qdb.GetUnfinishedJobs()
	if err != nil {
		return err
	}

	now := m.clock()
	for _, j := range jobs {
		if j.IsScheduledPause(now) {
			continue
		}
		// A job of this session (running or queued) is not a leftover.
		if m.transferEngine.HasJob(j.ID) {
			continue
		}
		if err := m.resumeRecord(ctx, qdb, j, []string{JobStatusPending, JobStatusRunning, JobStatusPausedQuota}); err != nil && m.logger != nil {
			m.logger("ERROR", i18n.Tf("log_manager_003", "NCommander: Kurtarılan iş başlatılamadı (İş ID: %s): %v", j.ID, err))
		}
	}
	return nil
}

func (m *Manager) GetTransferStatus() TransferStatusSummary {
	return m.transferEngine.GetStatus()
}

func (m *Manager) GetQueuedJobCount() int {
	if m.transferEngine != nil {
		return m.transferEngine.GetQueuedJobCount()
	}
	return 0
}

// SetCleanupEmptyCreatedDirs turns the WP7 orphan target folder cleanup on
// or off (config "cleanup_empty_created_dirs", default on).
func (m *Manager) SetCleanupEmptyCreatedDirs(enabled bool) {
	if m == nil || m.transferEngine == nil {
		return
	}
	m.transferEngine.SetCleanupEmptyCreatedDirs(enabled)
}

// SetMaxSpeedMBps dynamically updates the transfer rate limiter (0 = unlimited)
func (m *Manager) SetMaxSpeedMBps(maxSpeedMBps int) {
	if m == nil || m.transferEngine == nil {
		return
	}
	m.transferEngine.SetMaxSpeedMBps(maxSpeedMBps)
}

// SetRateLimiter sets the shared rate limiter across the manager's transfer engine
func (m *Manager) SetRateLimiter(limiter *gdrive.RateLimiter) {
	if m == nil || m.transferEngine == nil {
		return
	}
	m.transferEngine.SetRateLimiter(limiter)
}

func (m *Manager) Delete(ctx context.Context, sourceKind string, itemPaths []string) error {
	return m.DeleteWithOptions(ctx, sourceKind, itemPaths, false)
}

// DeleteWithOptions deletes or trashes items on the specified source.
// When permanent is true, it is strictly restricted to LocalFileSource; Google Drive
// and shared Drive links are always rejected.
func (m *Manager) DeleteWithOptions(ctx context.Context, sourceKind string, itemPaths []string, permanent bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	sourceLower := strings.ToLower(strings.TrimSpace(sourceKind))
	if permanent && sourceLower != string(SourceLocal) {
		return fmt.Errorf("kalıcı silme yalnızca yerel disk için desteklenir (%s)", sourceKind)
	}
	src, err := m.GetSource(sourceKind)
	if err != nil {
		return err
	}

	localSrc, isLocal := src.(*LocalFileSource)
	if permanent && (!isLocal || localSrc == nil || strings.HasPrefix(sourceLower, "gdrive")) {
		return fmt.Errorf("kalıcı silme yalnızca yerel disk için desteklenir (%s)", sourceKind)
	}

	m.mu.RLock()
	logger := m.logger
	m.mu.RUnlock()

	var deletedTotal atomic.Int64
	totalTop := len(itemPaths)
	picked := driveSelection{fs: src, single: len(itemPaths) == 1}

	for _, raw := range itemPaths {
		item := selectedItem(raw)
		p := item.Path
		select {
		case <-ctx.Done():
			m.emitEvent("nc:delete-progress", DeleteProgressEvent{
				Phase:        "cancelled",
				ItemName:     filepath.Base(p),
				DeletedCount: deletedTotal.Load(),
				TotalItems:   totalTop,
				Permanent:    permanent,
				SourceKind:   sourceKind,
			})
			return ctx.Err()
		default:
		}

		itemName := filepath.Base(p)
		if itemName == "" || itemName == "." {
			itemName = p
		}

		if isLocal && localSrc != nil {
			if !permanent {
				if logger != nil {
					logger("INFO", i18n.Tf("log_manager_004", "NCommander: 🗑️ Çöp kutusuna taşınıyor -> '%s' (%s)", p, sourceKind))
				}
				m.emitEvent("nc:delete-progress", DeleteProgressEvent{
					Phase:        "trashing",
					ItemName:     itemName,
					DeletedCount: deletedTotal.Load(),
					TotalItems:   totalTop,
					Permanent:    false,
					SourceKind:   sourceKind,
				})
				if err := localSrc.Trash(ctx, p); err != nil {
					if logger != nil {
						logger("ERROR", i18n.Tf("log_manager_005", "NCommander: ❌ Çöp kutusuna taşınamadı ('%s'): %v", p, err))
					}
					phase := "error"
					if ctx.Err() != nil {
						phase = "cancelled"
					}
					m.emitEvent("nc:delete-progress", DeleteProgressEvent{
						Phase:        phase,
						ItemName:     itemName,
						DeletedCount: deletedTotal.Load(),
						TotalItems:   totalTop,
						Permanent:    false,
						SourceKind:   sourceKind,
					})
					return err
				}
				n := deletedTotal.Add(1)
				m.emitEvent("nc:delete-progress", DeleteProgressEvent{
					Phase:        "trashing",
					ItemName:     itemName,
					DeletedCount: n,
					TotalItems:   totalTop,
					Permanent:    false,
					SourceKind:   sourceKind,
				})
				if logger != nil {
					logger("INFO", i18n.Tf("log_manager_006", "NCommander: ✅ Çöp kutusuna taşındı -> '%s'", p))
				}
			} else {
				if logger != nil {
					logger("INFO", i18n.Tf("log_manager_007", "NCommander: 🔥 Kalıcı silme başladı -> '%s' (%s)", p, sourceKind))
				}
				m.emitEvent("nc:delete-progress", DeleteProgressEvent{
					Phase:        "deleting",
					ItemName:     itemName,
					DeletedCount: deletedTotal.Load(),
					TotalItems:   totalTop,
					Permanent:    true,
					SourceKind:   sourceKind,
				})

				baseTotal := deletedTotal.Load()
				var subMax atomic.Int64
				var lastEmitMs atomic.Int64
				lastEmitMs.Store(time.Now().UnixMilli())

				err := localSrc.DeleteWithProgress(ctx, p, func(curName string, subCount int64) {
					for {
						prev := subMax.Load()
						if subCount <= prev || subMax.CompareAndSwap(prev, subCount) {
							break
						}
					}
					curTotal := baseTotal + subMax.Load()
					for {
						prevTotal := deletedTotal.Load()
						if curTotal <= prevTotal || deletedTotal.CompareAndSwap(prevTotal, curTotal) {
							break
						}
					}
					nowMs := time.Now().UnixMilli()
					prevEmit := lastEmitMs.Load()
					if nowMs-prevEmit >= 200 && lastEmitMs.CompareAndSwap(prevEmit, nowMs) {
						m.emitEvent("nc:delete-progress", DeleteProgressEvent{
							Phase:        "deleting",
							ItemName:     itemName,
							CurrentItem:  curName,
							DeletedCount: curTotal,
							TotalItems:   totalTop,
							Permanent:    true,
							SourceKind:   sourceKind,
						})
					}
				})
				if err != nil {
					if logger != nil {
						logger("ERROR", i18n.Tf("log_manager_008", "NCommander: ❌ Kalıcı silinemedi ('%s'): %v", p, err))
					}
					phase := "error"
					if ctx.Err() != nil {
						phase = "cancelled"
					}
					m.emitEvent("nc:delete-progress", DeleteProgressEvent{
						Phase:        phase,
						ItemName:     itemName,
						DeletedCount: deletedTotal.Load(),
						TotalItems:   totalTop,
						Permanent:    true,
						SourceKind:   sourceKind,
					})
					return err
				}
				if subMax.Load() == 0 {
					deletedTotal.Add(1)
				}
				if logger != nil {
					logger("INFO", i18n.Tf("log_manager_009", "NCommander: ✅ Kalıcı silme tamamlandı -> '%s'", p))
				}
			}
			continue
		}

		if logger != nil {
			logger("INFO", i18n.Tf("log_manager_010", "NCommander: 🗑️ Silme başladı -> '%s' (%s)", p, sourceKind))
		}
		m.emitEvent("nc:delete-progress", DeleteProgressEvent{
			Phase:        "deleting",
			ItemName:     itemName,
			DeletedCount: deletedTotal.Load(),
			TotalItems:   totalTop,
			Permanent:    false,
			SourceKind:   sourceKind,
		})

		itemCtx, target, err := picked.locate(ctx, item)
		if err == nil {
			err = src.Delete(itemCtx, target)
		}
		if err != nil {
			if logger != nil {
				logger("ERROR", i18n.Tf("log_manager_011", "NCommander: ❌ Silinemedi ('%s'): %v", p, err))
			}
			phase := "error"
			if ctx.Err() != nil {
				phase = "cancelled"
			}
			m.emitEvent("nc:delete-progress", DeleteProgressEvent{
				Phase:        phase,
				ItemName:     itemName,
				DeletedCount: deletedTotal.Load(),
				TotalItems:   totalTop,
				Permanent:    false,
				SourceKind:   sourceKind,
			})
			return err
		}

		deletedTotal.Add(1)
		if logger != nil {
			logger("INFO", i18n.Tf("log_manager_012", "NCommander: ✅ Silme tamamlandı -> '%s'", p))
		}
	}

	m.emitEvent("nc:delete-progress", DeleteProgressEvent{
		Phase:        "done",
		DeletedCount: deletedTotal.Load(),
		TotalItems:   totalTop,
		Permanent:    permanent,
		SourceKind:   sourceKind,
	})
	return nil
}

// MergeDuplicateFolders merges duplicate folders in a directory or selected items into the oldest folder
func (m *Manager) MergeDuplicateFolders(ctx context.Context, sourceKind string, currentPath string, selectedPaths []string) (*MergeFoldersResult, error) {
	src, err := m.GetSource(sourceKind)
	if err != nil {
		return nil, err
	}
	return m.transferEngine.MergeDuplicateFolders(ctx, src, currentPath, selectedPaths)
}

// DeduplicateFiles deduplicates files in a directory or selected items
func (m *Manager) DeduplicateFiles(ctx context.Context, sourceKind string, currentPath string, selectedPaths []string) (*DeduplicateFilesResult, error) {
	src, err := m.GetSource(sourceKind)
	if err != nil {
		return nil, err
	}
	return m.transferEngine.DeduplicateFilesInDirectory(ctx, src, currentPath, selectedPaths)
}

func (m *Manager) CreateFolder(ctx context.Context, sourceKind string, parentPath string, name string) error {
	src, err := m.GetSource(sourceKind)
	if err != nil {
		return err
	}

	full := filepath.Join(parentPath, name)
	if sourceKind != string(SourceLocal) {
		full = path.Join(normalizeVirtualPath(parentPath), name)
	}

	if m.logger != nil {
		m.logger("INFO", i18n.Tf("log_manager_013", "NCommander: Klasör oluşturuluyor -> '%s' (%s)", full, sourceKind))
	}

	err = src.CreateDirectory(ctx, full)
	if err != nil {
		if m.logger != nil {
			m.logger("ERROR", i18n.Tf("log_manager_014", "NCommander: Klasör oluşturulamadı ('%s'): %v", full, err))
		}
		return err
	}

	if m.logger != nil {
		m.logger("INFO", i18n.Tf("log_manager_015", "NCommander: Klasör başarıyla oluşturuldu -> '%s'", full))
	}
	return nil
}

func (m *Manager) Rename(ctx context.Context, sourceKind string, oldPath string, newName string) error {
	src, err := m.GetSource(sourceKind)
	if err != nil {
		return err
	}

	trimmedName := strings.TrimSpace(newName)
	if trimmedName == "" {
		return fmt.Errorf("yeni isim boş olamaz")
	}

	if m.logger != nil {
		m.logger("INFO", i18n.Tf("log_manager_016", "NCommander: İsim değiştiriliyor -> '%s' ➔ '%s' (%s)", oldPath, trimmedName, sourceKind))
	}

	err = src.Rename(ctx, oldPath, trimmedName)
	if err != nil {
		if m.logger != nil {
			m.logger("ERROR", i18n.Tf("log_manager_017", "NCommander: İsim değiştirilemedi ('%s'): %v", oldPath, err))
		}
		return err
	}

	if m.logger != nil {
		m.logger("INFO", i18n.Tf("log_manager_018", "NCommander: İsim başarıyla değiştirildi -> '%s' ➔ '%s'", oldPath, trimmedName))
	}
	return nil
}

func (m *Manager) GetContent(ctx context.Context, sourceKind string, itemPath string) (string, error) {
	if sourceKind == string(SourceLocal) && IsArchivePath(itemPath) && strings.Contains(itemPath, ArchiveSeparator) {
		archiveFile, innerPath := SplitArchivePath(itemPath)
		var buf bytes.Buffer
		err := extractArchiveFileLimit(archiveFile, innerPath, &buf, maxContentEditBytes)
		if err != nil {
			return "", err
		}
		return buf.String(), nil
	}

	src, err := m.GetSource(sourceKind)
	if err != nil {
		return "", err
	}
	return src.GetContent(ctx, itemPath)
}

func (m *Manager) GetPreview(ctx context.Context, sourceKind string, itemPath string) (*FilePreview, error) {
	if sourceKind == string(SourceLocal) {
		if IsArchivePath(itemPath) && strings.Contains(itemPath, ArchiveSeparator) {
			archiveFile, innerPath := SplitArchivePath(itemPath)
			name := filepath.Base(innerPath)
			ext := strings.ToLower(filepath.Ext(name))
			// Same limits as local previews: 25 MB images, 15 MB text.
			limit := int64(maxArchiveTextPreviewBytes)
			if _, isImg := imageExtensions[ext]; isImg {
				limit = maxArchivePreviewBytes
			}
			var buf bytes.Buffer
			err := extractArchiveFileLimit(archiveFile, innerPath, &buf, limit)
			if err != nil {
				return nil, err
			}
			size := int64(buf.Len())

			if mimeType, isImg := imageExtensions[ext]; isImg {
				return &FilePreview{
					Type:     "image",
					Name:     name,
					Size:     size,
					MimeType: mimeType,
					Content:  base64.StdEncoding.EncodeToString(buf.Bytes()),
					Info:     fmt.Sprintf("%s (%s)", mimeType, FormatSizeDisplay(size, false)),
				}, nil
			}

			return &FilePreview{
				Type:     "text",
				Name:     name,
				Size:     size,
				MimeType: "text/plain",
				Content:  buf.String(),
				Info:     fmt.Sprintf("Arşiv Dosyası (%s)", FormatSizeDisplay(size, false)),
			}, nil
		}
		return GenerateLocalFilePreview(ctx, itemPath)
	}

	if sourceKind == string(SourceGDrive) {
		return m.gdriveSource.GeneratePreview(ctx, itemPath)
	}

	// Remote FTP/SFTP file preview
	src, err := m.GetSource(sourceKind)
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	err = src.Download(ctx, itemPath, &buf, nil)
	if err != nil {
		return nil, err
	}

	name := path.Base(itemPath)
	ext := strings.ToLower(path.Ext(name))
	size := int64(buf.Len())

	if mimeType, isImg := imageExtensions[ext]; isImg {
		return &FilePreview{
			Type:     "image",
			Name:     name,
			Size:     size,
			MimeType: mimeType,
			Content:  base64.StdEncoding.EncodeToString(buf.Bytes()),
			Info:     fmt.Sprintf("%s (%s)", mimeType, FormatSizeDisplay(size, false)),
		}, nil
	}

	return &FilePreview{
		Type:     "text",
		Name:     name,
		Size:     size,
		MimeType: "text/plain",
		Content:  buf.String(),
		Info:     fmt.Sprintf("Uzak Dosya (%s)", FormatSizeDisplay(size, false)),
	}, nil
}

func (m *Manager) SaveContent(ctx context.Context, sourceKind string, itemPath string, content string) error {
	src, err := m.GetSource(sourceKind)
	if err != nil {
		return err
	}
	return src.SaveContent(ctx, itemPath, content)
}

func (m *Manager) OpenFile(ctx context.Context, sourceKind string, itemPath string) error {
	src, err := m.GetSource(sourceKind)
	if err != nil {
		return err
	}
	return src.OpenDefault(ctx, itemPath)
}

// shareSource returns the Google Drive source for sharing operations; any other
// source kind yields a share_error:unsupported_source error.
func (m *Manager) shareSource(sourceKind string) (*GDriveFileSource, error) {
	unsupported := newShareError(ShareErrUnsupportedSource, "Paylaşım yalnızca Google Drive öğeleri için kullanılabilir.")
	if !strings.HasPrefix(strings.ToLower(sourceKind), "gdrive") {
		return nil, unsupported
	}
	src, err := m.GetSource(sourceKind)
	if err != nil {
		return nil, err
	}
	g, ok := src.(*GDriveFileSource)
	if !ok || g == nil {
		return nil, unsupported
	}
	return g, nil
}

func (m *Manager) shareLogger() func(string, string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.logger
}

// logCurrent writes to whatever logger is set at call time (SetCallbacks).
func (m *Manager) logCurrent(level, msg string) {
	if logger := m.shareLogger(); logger != nil {
		logger(level, msg)
	}
}

// GetShareLinks returns the web links of the given Drive items.
func (m *Manager) GetShareLinks(ctx context.Context, sourceKind string, paths []string) ([]ShareLinkResult, error) {
	g, err := m.shareSource(sourceKind)
	if err != nil {
		return nil, err
	}
	return g.ShareGetLinks(ctx, paths, m.shareLogger())
}

// GetShareInfo returns the sharing state of one Drive item.
func (m *Manager) GetShareInfo(ctx context.Context, sourceKind, p string) (*ShareInfo, error) {
	g, err := m.shareSource(sourceKind)
	if err != nil {
		return nil, err
	}
	return g.ShareGetInfo(ctx, p, m.shareLogger())
}

// ShareAddPeople grants access to the given e-mail addresses.
func (m *Manager) ShareAddPeople(ctx context.Context, sourceKind string, paths []string, req ShareAddRequest) ([]ShareOpResult, error) {
	g, err := m.shareSource(sourceKind)
	if err != nil {
		return nil, err
	}
	return g.ShareAddPeople(ctx, paths, req, m.shareLogger())
}

// ShareUpdateRole changes the role of one permission.
func (m *Manager) ShareUpdateRole(ctx context.Context, sourceKind, p, permissionID, role string) error {
	g, err := m.shareSource(sourceKind)
	if err != nil {
		return err
	}
	return g.ShareUpdateRole(ctx, p, permissionID, role, m.shareLogger())
}

// ShareRemove removes one permission.
func (m *Manager) ShareRemove(ctx context.Context, sourceKind, p, permissionID string) error {
	g, err := m.shareSource(sourceKind)
	if err != nil {
		return err
	}
	return g.ShareRemove(ctx, p, permissionID, m.shareLogger())
}

// ShareSetGeneralAccess switches items between restricted / anyone / domain.
func (m *Manager) ShareSetGeneralAccess(ctx context.Context, sourceKind string, paths []string, accessType, role string) ([]ShareOpResult, error) {
	g, err := m.shareSource(sourceKind)
	if err != nil {
		return nil, err
	}
	return g.ShareSetGeneralAccess(ctx, paths, accessType, role, m.shareLogger())
}
