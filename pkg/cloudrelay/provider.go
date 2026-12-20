package cloudrelay

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gdrive_mirror_wails/pkg/config"
)

// HealthStatus reports the reachability and runtime identity of a cloud relay provider.
type HealthStatus struct {
	OK        bool   `json:"ok"`
	Provider  string `json:"provider"`
	Version   string `json:"version,omitempty"`
	LatencyMs int64  `json:"latency_ms,omitempty"`
	Error     string `json:"error,omitempty"`
}

// RemoteSpec describes a stateless, on-the-fly remote endpoint for a relay transfer.
// PlainSecrets maps config keys (e.g. "pass") whose plaintext values must be obscured
// exclusively inside the relay call (never persisted to disk and never logged).
type RemoteSpec struct {
	Type         string
	Params       map[string]any
	PlainSecrets map[string]string
	RemotePath   string
	Label        string
}

// CopyFileRequest describes a single remote-to-remote file copy executed by the relay.
type CopyFileRequest struct {
	JobID        string
	TaskID       string
	Src          RemoteSpec
	Dst          RemoteSpec
	ExpectedSize int64
}

// TransferProgress reports live transfer metrics emitted by the relay.
type TransferProgress struct {
	Bytes      int64
	Size       int64
	SpeedBps   float64
	Percentage float64
}

// TransferResult summarizes a completed relay transfer.
type TransferResult struct {
	BytesTransferred int64
	Duration         time.Duration
	RemoteJobID      int64
}

// Provider abstracts the remote transfer engine (today: RcloneDaemonProvider on e2-micro/VPS;
// future: CloudRunJobProvider for serverless batch transfers).
type Provider interface {
	Name() string
	HealthCheck(ctx context.Context) (*HealthStatus, error)
	CopyFile(ctx context.Context, req CopyFileRequest, onProgress func(TransferProgress)) (*TransferResult, error)
}

// NewProvider builds the configured cloud relay Provider. Encrypted passwords are
// decrypted in memory here so callers can pass either disk-loaded or UI-supplied configs.
func NewProvider(cfg *config.CloudRelayConfig) (Provider, error) {
	if cfg == nil {
		return nil, fmt.Errorf("bulut röle yapılandırması boş")
	}
	cp := cfg.Clone()
	config.NormalizeCloudRelayConfig(cp)

	switch cp.Provider {
	case config.CloudRelayProviderCloudRunJobs:
		return NewCloudRunJobProvider(cp), nil
	case config.CloudRelayProviderRelayServer:
		plainPass := ""
		if strings.TrimSpace(cp.Password) != "" {
			dec, err := cp.DecryptPassword()
			if err != nil {
				return nil, fmt.Errorf("bulut röle parolası çözülemedi: %w", err)
			}
			plainPass = dec
		}
		plainSup := ""
		if strings.TrimSpace(cp.SupervisorToken) != "" {
			if dec, err := cp.DecryptSupervisorToken(); err == nil {
				plainSup = dec
			}
		}
		return NewRelayServerClient(RelayServerOptions{
			EndpointURL:     cp.EndpointURL,
			Username:        cp.Username,
			Password:        plainPass,
			CACertRaw:       cp.CACertPEM,
			ClientID:        cp.ClientID,
			ClientName:      cp.ClientName,
			SupervisorToken: plainSup,
		})
	case config.CloudRelayProviderRcloneDaemon, "":
		plainPass := ""
		if strings.TrimSpace(cp.Password) != "" {
			dec, err := cp.DecryptPassword()
			if err != nil {
				return nil, fmt.Errorf("bulut röle parolası çözülemedi: %w", err)
			}
			plainPass = dec
		}
		return NewRcloneDaemonProvider(RcloneDaemonOptions{
			EndpointURL: cp.EndpointURL,
			Username:    cp.Username,
			Password:    plainPass,
			CACertRaw:   cp.CACertPEM,
		})
	default:
		return nil, fmt.Errorf("desteklenmeyen bulut röle sağlayıcısı: %s", cp.Provider)
	}
}
