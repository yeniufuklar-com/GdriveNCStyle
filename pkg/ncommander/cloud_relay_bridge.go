package ncommander

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"gdrive_mirror_wails/pkg/cloudrelay"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/gdrive"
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
	return err
}
