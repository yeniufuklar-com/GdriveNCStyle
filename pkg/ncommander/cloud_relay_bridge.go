package ncommander

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"gdrive_mirror_wails/pkg/cloudrelay"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/pkg/i18n"
	"github.com/google/uuid"
)

// CloudRelayBridge connects TransferEngine to a configured cloudrelay.Provider.
type CloudRelayBridge interface {
	IsEnabled() bool
	MaxConcurrent() int
	SupportsPair(src FileSource, tgt FileSource) bool
	CopyFile(ctx context.Context, jobID string, task TransferTask, finalTargetDir string, finalTargetName string, onProgress func(transferred int64, total int64)) error
	HealthCheck(ctx context.Context) (*cloudrelay.HealthStatus, error)
	ProviderName() string
}

// CloudRelayPrecheckResult is returned to the UI before F5/F6 confirmation dialogs.
type CloudRelayPrecheckResult struct {
	Eligible  bool   `json:"eligible"`
	Enabled   bool   `json:"enabled"`
	Available bool   `json:"available"`
	Provider  string `json:"provider,omitempty"`
	Version   string `json:"version,omitempty"`
	LatencyMs int64  `json:"latency_ms,omitempty"`
	Error     string `json:"error,omitempty"`
}

// NCommanderCloudRelayBridge implements CloudRelayBridge using registered cloudrelay adapters.
type NCommanderCloudRelayBridge struct {
	mu               sync.RWMutex
	cfg              *config.CloudRelayConfig
	provider         cloudrelay.Provider
	initErr          error
	tokenExporter    func(ctx context.Context, accountID string) (*gdrive.RelayOAuthCredentials, error)
	defaultAccountID func() string
}

// SetInitError records a provider initialization error so prechecks and transfers
// report the exact cause instead of appearing disabled.
func (b *NCommanderCloudRelayBridge) SetInitError(err error) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.initErr = err
	b.mu.Unlock()
}

// NewNCommanderCloudRelayBridge constructs a bridge wrapping cfg and provider.
func NewNCommanderCloudRelayBridge(
	cfg *config.CloudRelayConfig,
	provider cloudrelay.Provider,
	tokenExporter func(ctx context.Context, accountID string) (*gdrive.RelayOAuthCredentials, error),
	defaultAccountID func() string,
) *NCommanderCloudRelayBridge {
	var cp *config.CloudRelayConfig
	if cfg != nil {
		cp = cfg.Clone()
		config.NormalizeCloudRelayConfig(cp)
	}
	return &NCommanderCloudRelayBridge{
		cfg:              cp,
		provider:         provider,
		tokenExporter:    tokenExporter,
		defaultAccountID: defaultAccountID,
	}
}

func (b *NCommanderCloudRelayBridge) IsEnabled() bool {
	if b == nil {
		return false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.cfg != nil && b.cfg.Enabled
}

func (b *NCommanderCloudRelayBridge) ProviderName() string {
	if b == nil {
		return ""
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.provider != nil {
		return b.provider.Name()
	}
	if b.cfg != nil {
		return b.cfg.Provider
	}
	return ""
}

func (b *NCommanderCloudRelayBridge) MaxConcurrent() int {
	if b == nil {
		return config.DefaultCloudRelayMaxConcurrent
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.cfg == nil {
		return config.DefaultCloudRelayMaxConcurrent
	}
	if b.cfg.MaxConcurrentTransfers < config.MinCloudRelayMaxConcurrent {
		return config.MinCloudRelayMaxConcurrent
	}
	if b.cfg.MaxConcurrentTransfers > config.MaxCloudRelayMaxConcurrent {
		return config.MaxCloudRelayMaxConcurrent
	}
	return b.cfg.MaxConcurrentTransfers
}

// isRelayRemoteSource reports whether src is a classic remote protocol eligible
// for cloud relay (extensible as new cloud adapters such as Dropbox/S3 are added).
func isRelayRemoteSource(src FileSource) bool {
	if src == nil {
		return false
	}
	switch src.Kind() {
	case SourceFTP, SourceSFTP:
		return true
	default:
		return false
	}
}

func isRelayGDriveSource(src FileSource) bool {
	if src == nil {
		return false
	}
	gd, ok := src.(*GDriveFileSource)
	return ok && gd != nil && !gd.isScopedLink()
}

// SupportsPair reports whether transfers from src to tgt are eligible for the cloud relay.
// Today: bidirectional FTP/FTPS/SFTP <-> Google Drive. Local, NCShare, scoped share links,
// and same/cross GDrive server-side transfers stay on their existing engines.
func (b *NCommanderCloudRelayBridge) SupportsPair(src FileSource, tgt FileSource) bool {
	if src == nil || tgt == nil {
		return false
	}
	return (isRelayRemoteSource(src) && isRelayGDriveSource(tgt)) ||
		(isRelayGDriveSource(src) && isRelayRemoteSource(tgt))
}

// HealthCheck probes the underlying cloud relay provider.
func (b *NCommanderCloudRelayBridge) HealthCheck(ctx context.Context) (*cloudrelay.HealthStatus, error) {
	if b == nil {
		return &cloudrelay.HealthStatus{OK: false, Error: "bulut rölesi yapılandırılmadı"}, fmt.Errorf("bulut rölesi yapılandırılmadı")
	}
	b.mu.RLock()
	prov := b.provider
	initErr := b.initErr
	b.mu.RUnlock()
	if prov == nil {
		err := initErr
		if err == nil {
			err = fmt.Errorf("bulut rölesi sağlayıcısı hazır değil")
		}
		return &cloudrelay.HealthStatus{OK: false, Provider: b.ProviderName(), Error: err.Error()}, err
	}
	return prov.HealthCheck(ctx)
}

func (b *NCommanderCloudRelayBridge) resolveAccountID(gd *GDriveFileSource) string {
	if gd == nil {
		return ""
	}
	if id := strings.TrimSpace(gd.AccountID()); id != "" {
		return id
	}
	if b.defaultAccountID != nil {
		if id := strings.TrimSpace(b.defaultAccountID()); id != "" {
			return id
		}
	}
	return "default"
}

func (b *NCommanderCloudRelayBridge) buildRemoteSpec(
	ctx context.Context,
	fs FileSource,
	remotePath string,
	targetDir string,
	targetFileName string,
	isSource bool,
	allowSelfSigned bool,
) (cloudrelay.RemoteSpec, error) {
	switch s := fs.(type) {
	case *FTPFileSource:
		return cloudrelay.BuildAdapterSpec(cloudrelay.EndpointFTP, cloudrelay.FTPAdapterInput{
			Profile:         s.GetProfile(),
			RemotePath:      remotePath,
			AllowSelfSigned: allowSelfSigned,
		})
	case *SFTPFileSource:
		return cloudrelay.BuildAdapterSpec(cloudrelay.EndpointSFTP, cloudrelay.SFTPAdapterInput{
			Profile:    s.GetProfile(),
			RemotePath: remotePath,
		})
	case *GDriveFileSource:
		if b.tokenExporter == nil {
			return cloudrelay.RemoteSpec{}, fmt.Errorf("Google Drive OAuth aktarım sağlayıcısı bağlı değil")
		}
		accountID := b.resolveAccountID(s)
		creds, err := b.tokenExporter(ctx, accountID)
		if err != nil {
			return cloudrelay.RemoteSpec{}, fmt.Errorf("Google Drive OAuth token alınamadı: %w", err)
		}
		if isSource {
			parentID, fileName, sharedWithMe, isNative, rErr := s.ResolveRelaySourceLocation(ctx, remotePath)
			if rErr != nil {
				return cloudrelay.RemoteSpec{}, rErr
			}
			if isNative {
				return cloudrelay.RemoteSpec{}, errRelayUnsupportedNativeDoc
			}
			return cloudrelay.BuildAdapterSpec(cloudrelay.EndpointGDrive, cloudrelay.GDriveAdapterInput{
				Creds:        creds,
				FolderID:     parentID,
				FileName:     fileName,
				SharedWithMe: sharedWithMe,
			})
		}
		folderID, eErr := s.EnsureDirectory(ctx, targetDir)
		if eErr != nil {
			return cloudrelay.RemoteSpec{}, fmt.Errorf("hedef Google Drive klasörü hazırlanamadı: %w", eErr)
		}
		return cloudrelay.BuildAdapterSpec(cloudrelay.EndpointGDrive, cloudrelay.GDriveAdapterInput{
			Creds:    creds,
			FolderID: folderID,
			FileName: targetFileName,
		})
	default:
		return cloudrelay.RemoteSpec{}, fmt.Errorf("bulut rölesi için desteklenmeyen kaynak türü: %s", fs.Kind())
	}
}

// errRelayUnsupportedNativeDoc signals that a Google Docs/Sheets/Slides item should bypass
// the relay and use the local export path instead.
var errRelayUnsupportedNativeDoc = fmt.Errorf("Google Dokümanlar/Tablolar yerel dışa aktarma gerektirir")

// CopyFile executes a single file transfer through the cloud relay provider.
func (b *NCommanderCloudRelayBridge) CopyFile(
	ctx context.Context,
	jobID string,
	task TransferTask,
	finalTargetDir string,
	finalTargetName string,
	onProgress func(transferred int64, total int64),
) error {
	b.mu.RLock()
	prov := b.provider
	initErr := b.initErr
	allowSelfSigned := b.cfg != nil && b.cfg.FTPSAllowSelfSigned
	b.mu.RUnlock()
	if prov == nil {
		if initErr != nil {
			return initErr
		}
		return fmt.Errorf("bulut rölesi sağlayıcısı hazır değil")
	}

	targetPath := joinPath(task.TargetFs.Kind(), finalTargetDir, finalTargetName)
	srcSpec, err := b.buildRemoteSpec(ctx, task.SourceFs, task.SourcePath, "", "", true, allowSelfSigned)
	if err != nil {
		return err
	}
	dstSpec, err := b.buildRemoteSpec(ctx, task.TargetFs, targetPath, finalTargetDir, finalTargetName, false, allowSelfSigned)
	if err != nil {
		return err
	}

	req := cloudrelay.CopyFileRequest{
		JobID:        jobID,
		TaskID:       task.SourceName,
		Src:          srcSpec,
		Dst:          dstSpec,
		ExpectedSize: task.Size,
	}

	_, err = prov.CopyFile(ctx, req, func(pr cloudrelay.TransferProgress) {
		if onProgress != nil {
			onProgress(pr.Bytes, pr.Size)
		}
	})
	if errors.Is(err, cloudrelay.ErrTransferNotProven) {
		return relayUnprovenError{cause: err}
	}
	return err
}

// relayUnprovenError words cloudrelay.ErrTransferNotProven in the UI language.
type relayUnprovenError struct{ cause error }

func (e relayUnprovenError) Error() string {
	return i18n.T("log_relay_transfer_unproven", "aktarım kanıtlanamadı: rclone dosyayı yazdığını bildirmedi (atlanmış olabilir); kaynak silinmedi")
}

func (e relayUnprovenError) Unwrap() error { return e.cause }

func relayHostKeyForSource(fs FileSource) string {
	switch s := fs.(type) {
	case *FTPFileSource:
		p := s.GetProfile()
		port := p.Port
		if port <= 0 {
			port = 21
		}
		scheme := "ftp"
		if p.TLS || strings.EqualFold(p.Protocol, "ftps") {
			scheme = "ftps"
		}
		return fmt.Sprintf("%s://%s:%d", scheme, strings.ToLower(strings.TrimSpace(p.Host)), port)
	case *SFTPFileSource:
		p := s.GetProfile()
		port := p.Port
		if port <= 0 {
			port = 22
		}
		return fmt.Sprintf("sftp://%s:%d", strings.ToLower(strings.TrimSpace(p.Host)), port)
	default:
		return ""
	}
}

// relayConflictString maps a conflict action to the relay server policy with the
// meaning the desktop engine gives it. Actions the relay cannot honour, and
// unknown ones, are errors: the job must not be submitted.
func relayConflictString(conflict ConflictAction) (string, error) {
	switch conflict {
	case ConflictSmartSkip, "":
		return "smart_skip", nil
	case ConflictSkip:
		return "skip", nil
	case ConflictOverwrite, ConflictAlwaysOverwrite:
		return "overwrite", nil
	case ConflictRename, ConflictKeepBoth:
		return "rename", nil
	case ConflictNewerOnly, ConflictMD5Verify:
		return "", errors.New(i18n.Tf("log_relay_policy_unsupported", "Bulut Röle Sunucusu '%s' çakışma kuralını uygulayamaz; iş gönderilmedi. Onay penceresinde 'Bu işlemde Rclone yerine yerel bilgisayar üzerinden aktar' seçeneğini işaretleyin veya başka bir çakışma kuralı seçin.", string(conflict)))
	default:
		return "", errors.New(i18n.Tf("log_relay_policy_unknown", "Bilinmeyen çakışma kuralı '%s'; bulut işi gönderilmedi.", string(conflict)))
	}
}

func relayOpString(op OperationType) string {
	if op == OpMove {
		return "move"
	}
	return "copy"
}

// RelayServerClient returns the underlying *cloudrelay.RelayServerClient when configured.
func (b *NCommanderCloudRelayBridge) RelayServerClient() *cloudrelay.RelayServerClient {
	if b == nil {
		return nil
	}
	b.mu.RLock()
	prov := b.provider
	b.mu.RUnlock()
	if cli, ok := prov.(*cloudrelay.RelayServerClient); ok {
		return cli
	}
	return nil
}

func parseRelaySubmitRoots(ctx context.Context, src FileSource, items []string) []cloudrelay.RelaySubmitItem {
	_, isGDriveSrc := src.(*GDriveFileSource)
	roots := make([]cloudrelay.RelaySubmitItem, 0, len(items))
	for _, rawEntry := range items {
		trimmed := strings.TrimSpace(rawEntry)
		if trimmed == "" {
			continue
		}
		parsedDetails, _ := ParseQueueItemsJSON(trimmed)
		if len(parsedDetails) == 0 {
			parsedDetails = []QueueItemDetail{{
				Path: trimmed,
				Name: extractBaseName(trimmed),
			}}
		}
		for _, d := range parsedDetails {
			p := strings.TrimSpace(d.Path)
			if p == "" {
				continue
			}
			isDir := d.IsDir
			var size int64
			if src != nil {
				if info, sErr := src.Stat(ctx, p); sErr == nil && info != nil {
					isDir = info.IsDir
					size = info.Size
				}
			}
			rel := strings.Trim(strings.ReplaceAll(p, "\\", "/"), "/")
			if isGDriveSrc {
				rel = strings.TrimPrefix(rel, "root/")
				if rel == "root" {
					rel = ""
				}
			}
			name := strings.TrimSpace(d.Name)
			if name == "" {
				name = extractBaseName(rel)
			}
			roots = append(roots, cloudrelay.RelaySubmitItem{
				Path:       rel,
				Name:       name,
				IsDir:      isDir,
				RelTarget:  d.RelTarget,
				TargetName: d.TargetName,
				Size:       size,
			})
		}
	}
	return roots
}

const relayManifestBatchSize = 1000

func (b *NCommanderCloudRelayBridge) buildServerJobEnvelope(
	ctx context.Context,
	src FileSource,
	tgt FileSource,
	targetDir string,
	allowSelfSigned bool,
) (srcSpec cloudrelay.RemoteSpec, dstSpec cloudrelay.RemoteSpec, driveKey string, hostKey string, reqTargetDir string, err error) {
	if gdSrc, ok := src.(*GDriveFileSource); ok {
		if b.tokenExporter == nil {
			return srcSpec, dstSpec, "", "", "", fmt.Errorf("Google Drive OAuth aktarım sağlayıcısı bağlı değil")
		}
		creds, cErr := b.tokenExporter(ctx, b.resolveAccountID(gdSrc))
		if cErr != nil {
			return srcSpec, dstSpec, "", "", "", fmt.Errorf("Google Drive OAuth token alınamadı: %w", cErr)
		}
		srcSpec, err = cloudrelay.BuildAdapterSpec(cloudrelay.EndpointGDrive, cloudrelay.GDriveAdapterInput{
			Creds: creds,
		})
	} else {
		srcSpec, err = b.buildRemoteSpec(ctx, src, "", "", "", true, allowSelfSigned)
	}
	if err != nil {
		return srcSpec, dstSpec, "", "", "", err
	}
	dstSpec, err = b.buildRemoteSpec(ctx, tgt, "", targetDir, "", false, allowSelfSigned)
	if err != nil {
		return srcSpec, dstSpec, "", "", "", err
	}

	reqTargetDir = strings.Trim(strings.ReplaceAll(targetDir, "\\", "/"), "/")
	if gd, ok := tgt.(*GDriveFileSource); ok {
		driveKey = b.resolveAccountID(gd)
		// dstSpec is already rooted at targetDir via root_folder_id; keep TargetDir empty
		// so relayserver writes directly inside that Drive folder instead of nesting it twice.
		reqTargetDir = ""
	} else if gd, ok := src.(*GDriveFileSource); ok {
		driveKey = b.resolveAccountID(gd)
	}
	hostKey = relayHostKeyForSource(src)
	if hostKey == "" {
		hostKey = relayHostKeyForSource(tgt)
	}
	return srcSpec, dstSpec, driveKey, hostKey, reqTargetDir, nil
}

func buildManifestSubmitItems(src FileSource, details []QueueItemDetail) []cloudrelay.RelaySubmitItem {
	_, isGDriveSrc := src.(*GDriveFileSource)
	out := make([]cloudrelay.RelaySubmitItem, 0, len(details))
	for _, d := range details {
		p := strings.TrimSpace(d.Path)
		if p == "" {
			continue
		}
		rel := strings.Trim(strings.ReplaceAll(p, "\\", "/"), "/")
		if isGDriveSrc {
			rel = strings.TrimPrefix(rel, "root/")
			if rel == "root" {
				rel = ""
			}
		}
		name := strings.TrimSpace(d.Name)
		if name == "" {
			name = extractBaseName(rel)
		}
		var size int64
		if d.Snapshot != nil && d.Snapshot.Size > 0 {
			size = d.Snapshot.Size
		}
		out = append(out, cloudrelay.RelaySubmitItem{
			Path:       rel,
			Name:       name,
			IsDir:      d.IsDir,
			RelTarget:  strings.Trim(strings.ReplaceAll(d.RelTarget, "\\", "/"), "/"),
			TargetName: strings.TrimSpace(d.TargetName),
			Size:       size,
		})
	}
	return out
}

func relaySourceLabel(src FileSource) string {
	switch s := src.(type) {
	case *FTPFileSource:
		p := s.GetProfile()
		proto := "FTP"
		if p.TLS || strings.EqualFold(p.Protocol, "ftps") {
			proto = "FTPS"
		}
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = strings.TrimSpace(p.Host)
		}
		return fmt.Sprintf("[%s] %s", proto, name)
	case *SFTPFileSource:
		p := s.GetProfile()
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = strings.TrimSpace(p.Host)
		}
		return "[SFTP] " + name
	case *GDriveFileSource:
		return "GDrive"
	default:
		return ""
	}
}

func relayTargetLabel(tgt FileSource, targetDir string) string {
	base := relaySourceLabel(tgt)
	clean := strings.Trim(strings.ReplaceAll(strings.TrimSpace(targetDir), "\\", "/"), "/")
	if base == "" {
		if clean == "" {
			return "/"
		}
		return clean
	}
	if clean == "" {
		return base + " /"
	}
	return base + " / " + clean
}

// SubmitServerJob submits a server_scan transfer job to gdrivetools-relay and returns immediately (202 Accepted).
func (b *NCommanderCloudRelayBridge) SubmitServerJob(
	ctx context.Context,
	op OperationType,
	src FileSource,
	tgt FileSource,
	items []string,
	targetDir string,
	conflict ConflictAction,
) (*cloudrelay.RelayJobInfo, error) {
	policy, err := relayConflictString(conflict)
	if err != nil {
		return nil, err
	}
	cli := b.RelayServerClient()
	if cli == nil {
		return nil, fmt.Errorf("Bulut Röle Sunucusu istemcisi hazır değil")
	}
	b.mu.RLock()
	allowSelfSigned := b.cfg != nil && b.cfg.FTPSAllowSelfSigned
	b.mu.RUnlock()

	roots := parseRelaySubmitRoots(ctx, src, items)
	if len(roots) == 0 {
		return nil, fmt.Errorf("aktarılacak geçerli öğe bulunamadı")
	}

	srcSpec, dstSpec, driveKey, hostKey, reqTargetDir, err := b.buildServerJobEnvelope(ctx, src, tgt, targetDir, allowSelfSigned)
	if err != nil {
		return nil, err
	}

	req := cloudrelay.RelayCreateJobRequest{
		IdempotencyKey: uuid.NewString(),
		OpType:         relayOpString(op),
		ConflictPolicy: policy,
		ScanMode:       "server_scan",
		Roots:          roots,
		TargetDir:      reqTargetDir,
		SourceLabel:    relaySourceLabel(src),
		TargetLabel:    relayTargetLabel(tgt, targetDir),
		Credentials: cloudrelay.RelayCredentialEnvelope{
			Src:             srcSpec,
			Dst:             dstSpec,
			DriveAccountKey: driveKey,
			HostKey:         hostKey,
		},
	}
	return cli.CreateJob(ctx, req)
}

// SubmitManifestJob submits an explicit manifest transfer job (e.g. from F9 Diff List or Alt+F7 Search)
// to gdrivetools-relay in batches of up to 1000 items.
func (b *NCommanderCloudRelayBridge) SubmitManifestJob(
	ctx context.Context,
	op OperationType,
	src FileSource,
	tgt FileSource,
	details []QueueItemDetail,
	targetDir string,
	conflict ConflictAction,
) (*cloudrelay.RelayJobInfo, error) {
	policy, err := relayConflictString(conflict)
	if err != nil {
		return nil, err
	}
	cli := b.RelayServerClient()
	if cli == nil {
		return nil, fmt.Errorf("Bulut Röle Sunucusu istemcisi hazır değil")
	}
	b.mu.RLock()
	allowSelfSigned := b.cfg != nil && b.cfg.FTPSAllowSelfSigned
	b.mu.RUnlock()

	manifestItems := buildManifestSubmitItems(src, details)
	if len(manifestItems) == 0 {
		return nil, fmt.Errorf("aktarılacak geçerli öğe bulunamadı")
	}

	srcSpec, dstSpec, driveKey, hostKey, reqTargetDir, err := b.buildServerJobEnvelope(ctx, src, tgt, targetDir, allowSelfSigned)
	if err != nil {
		return nil, err
	}

	firstEnd := len(manifestItems)
	complete := true
	if firstEnd > relayManifestBatchSize {
		firstEnd = relayManifestBatchSize
		complete = false
	}

	req := cloudrelay.RelayCreateJobRequest{
		IdempotencyKey:   uuid.NewString(),
		OpType:           relayOpString(op),
		ConflictPolicy:   policy,
		ScanMode:         "manifest",
		ManifestItems:    manifestItems[:firstEnd],
		ManifestComplete: complete,
		TargetDir:        reqTargetDir,
		SourceLabel:      relaySourceLabel(src),
		TargetLabel:      relayTargetLabel(tgt, targetDir),
		Credentials: cloudrelay.RelayCredentialEnvelope{
			Src:             srcSpec,
			Dst:             dstSpec,
			DriveAccountKey: driveKey,
			HostKey:         hostKey,
		},
	}
	info, err := cli.CreateJob(ctx, req)
	if err != nil {
		return nil, err
	}
	if complete || info == nil {
		return info, nil
	}

	for offset := firstEnd; offset < len(manifestItems); offset += relayManifestBatchSize {
		end := offset + relayManifestBatchSize
		isLast := false
		if end >= len(manifestItems) {
			end = len(manifestItems)
			isLast = true
		}
		updated, aErr := cli.AppendJobItems(ctx, info.ID, manifestItems[offset:end], isLast)
		if aErr != nil {
			_, _ = cli.CancelJob(ctx, info.ID)
			return nil, fmt.Errorf("manifest öğeleri sunucuya yüklenemedi (%d/%d): %w", offset, len(manifestItems), aErr)
		}
		if updated != nil {
			info = updated
		}
	}
	return info, nil
}
