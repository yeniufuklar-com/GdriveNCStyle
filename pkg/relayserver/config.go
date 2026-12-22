package relayserver

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	DefaultListenAddr          = "127.0.0.1:8443"
	DefaultDataDir             = "./relay_data"
	DefaultRcloneURL           = "http://127.0.0.1:5572"
	DefaultGlobalMaxConcurrent = 2
	MinGlobalMaxConcurrent     = 1
	MaxGlobalMaxConcurrent     = 32
	DefaultMaxPerHost          = 2
	MinMaxPerHost              = 1
	MaxMaxPerHost              = 16
	DefaultCredentialTTL       = 7 * 24 * time.Hour
	DefaultSupervisorTokenTTL  = 30 * 24 * time.Hour
	DefaultPollInterval        = 400 * time.Millisecond
	DefaultMaintenanceInterval = time.Minute
	MasterKeyFileName          = ".relay_master_key"
	DatabaseFileName           = "relay_queue.db"
)

// Config holds runtime configuration for gdrivetools-relay.
type Config struct {
	Version                   string
	ListenAddr                string
	DataDir                   string
	TLSCertFile               string
	TLSKeyFile                string
	APIUsername               string
	APIPassword               string
	APIToken                  string
	RcloneURL                 string
	RcloneUsername            string
	RclonePassword            string
	MasterKeyHex              string
	InitialSupervisorPassword string
	InitialAdminPassword      string
	GlobalMaxConcurrent       int
	MaxPerHost                int
	CredentialTTL             time.Duration
	SupervisorTokenTTL        time.Duration
	QuotaAutoResumeDefault    bool
	PollInterval              time.Duration
	MaintenanceInterval       time.Duration
}

// DefaultConfig returns sensible defaults suitable for an e2-micro / small VPS.
func DefaultConfig() Config {
	return Config{
		ListenAddr:             DefaultListenAddr,
		DataDir:                DefaultDataDir,
		RcloneURL:              DefaultRcloneURL,
		GlobalMaxConcurrent:    DefaultGlobalMaxConcurrent,
		MaxPerHost:             DefaultMaxPerHost,
		CredentialTTL:          DefaultCredentialTTL,
		SupervisorTokenTTL:     DefaultSupervisorTokenTTL,
		QuotaAutoResumeDefault: true,
		PollInterval:           DefaultPollInterval,
		MaintenanceInterval:    DefaultMaintenanceInterval,
	}
}

// Normalize fills defaults and clamps bounded numeric limits.
func (c *Config) Normalize() {
	if c == nil {
		return
	}
	if strings.TrimSpace(c.ListenAddr) == "" {
		c.ListenAddr = DefaultListenAddr
	}
	if strings.TrimSpace(c.DataDir) == "" {
		c.DataDir = DefaultDataDir
	}
	if strings.TrimSpace(c.RcloneURL) == "" {
		c.RcloneURL = DefaultRcloneURL
	}
	c.RcloneURL = strings.TrimRight(strings.TrimSpace(c.RcloneURL), "/")
	if c.GlobalMaxConcurrent < MinGlobalMaxConcurrent {
		c.GlobalMaxConcurrent = DefaultGlobalMaxConcurrent
	}
	if c.GlobalMaxConcurrent > MaxGlobalMaxConcurrent {
		c.GlobalMaxConcurrent = MaxGlobalMaxConcurrent
	}
	if c.MaxPerHost < MinMaxPerHost {
		c.MaxPerHost = DefaultMaxPerHost
	}
	if c.MaxPerHost > MaxMaxPerHost {
		c.MaxPerHost = MaxMaxPerHost
	}
	if c.CredentialTTL <= 0 {
		c.CredentialTTL = DefaultCredentialTTL
	}
	if c.SupervisorTokenTTL <= 0 {
		c.SupervisorTokenTTL = DefaultSupervisorTokenTTL
	}
	if c.PollInterval <= 0 {
		c.PollInterval = DefaultPollInterval
	}
	if c.MaintenanceInterval <= 0 {
		c.MaintenanceInterval = DefaultMaintenanceInterval
	}
}

// LoadOrGenerateMasterKey resolves the 32-byte AES-256-GCM master key from envHex
// or dataDir/.relay_master_key, generating and persisting a new key (0600) if missing.
func LoadOrGenerateMasterKey(dataDir, envHex string) ([]byte, error) {
	if trimmed := strings.TrimSpace(envHex); trimmed != "" {
		key, err := hex.DecodeString(trimmed)
		if err != nil {
			return nil, fmt.Errorf("RELAY_MASTER_KEY geçerli bir hex dize değil: %w", err)
		}
		if len(key) != 32 {
			return nil, fmt.Errorf("RELAY_MASTER_KEY 32 byte (64 hex karakter) olmalıdır, alınan: %d byte", len(key))
		}
		return key, nil
	}

	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("veri dizini oluşturulamadı: %w", err)
	}
	keyPath := filepath.Join(dataDir, MasterKeyFileName)
	if raw, err := os.ReadFile(keyPath); err == nil {
		trimmed := strings.TrimSpace(string(raw))
		key, dErr := hex.DecodeString(trimmed)
		if dErr != nil {
			return nil, fmt.Errorf("%s içindeki anahtar geçersiz: %w", keyPath, dErr)
		}
		if len(key) != 32 {
			return nil, fmt.Errorf("%s içindeki anahtar 32 byte olmalıdır", keyPath)
		}
		return key, nil
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("master key dosyası okunamadı: %w", err)
	}

	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("rastgele master key üretilemedi: %w", err)
	}
	tmpPath := keyPath + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		return nil, fmt.Errorf("master key yazılamadı: %w", err)
	}
	if err := os.Rename(tmpPath, keyPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("master key kaydedilemedi: %w", err)
	}
	return key, nil
}
