package cloudrelay

import (
	"context"
	"fmt"

	"gdrive_mirror_wails/pkg/config"
)

// CloudRunJobProvider is a planned provider placeholder for serverless Google Cloud Run Jobs.
// Keeping it behind the Provider interface allows adding it later with zero changes to NCommander.
type CloudRunJobProvider struct {
	cfg *config.CloudRelayConfig
}

// NewCloudRunJobProvider constructs the Cloud Run Jobs placeholder provider.
func NewCloudRunJobProvider(cfg *config.CloudRelayConfig) *CloudRunJobProvider {
	return &CloudRunJobProvider{cfg: cfg.Clone()}
}

func (p *CloudRunJobProvider) Name() string {
	return config.CloudRelayProviderCloudRunJobs
}

func (p *CloudRunJobProvider) HealthCheck(_ context.Context) (*HealthStatus, error) {
	err := fmt.Errorf("Google Cloud Run Jobs sağlayıcısı henüz etkinleştirilmedi (planlanan faz)")
	return &HealthStatus{
		OK:       false,
		Provider: p.Name(),
		Error:    err.Error(),
	}, err
}

func (p *CloudRunJobProvider) CopyFile(_ context.Context, _ CopyFileRequest, _ func(TransferProgress)) (*TransferResult, error) {
	return nil, fmt.Errorf("Google Cloud Run Jobs sağlayıcısı henüz etkinleştirilmedi (planlanan faz)")
}
