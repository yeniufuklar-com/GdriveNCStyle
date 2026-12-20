package cloudrelay

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/gdrive"
)

// EndpointKind identifies a relay-capable remote storage backend.
// Future cloud providers (e.g. "dropbox", "s3", "onedrive") register under their kind.
type EndpointKind string

const (
	EndpointFTP    EndpointKind = "ftp"
	EndpointSFTP   EndpointKind = "sftp"
	EndpointGDrive EndpointKind = "gdrive"
)

// AdapterBuilder constructs a stateless RemoteSpec from a caller-provided payload.
type AdapterBuilder func(payload any) (RemoteSpec, error)

var (
	adapterMu       sync.RWMutex
	adapterRegistry = make(map[EndpointKind]AdapterBuilder)
)

// RegisterAdapter registers or replaces an EndpointAdapter builder for a backend kind.
func RegisterAdapter(kind EndpointKind, builder AdapterBuilder) {
	adapterMu.Lock()
	defer adapterMu.Unlock()
	adapterRegistry[kind] = builder
}

// BuildAdapterSpec resolves a registered adapter by kind and produces a RemoteSpec.
func BuildAdapterSpec(kind EndpointKind, payload any) (RemoteSpec, error) {
	adapterMu.RLock()
	builder, ok := adapterRegistry[kind]
	adapterMu.RUnlock()
	if !ok || builder == nil {
		return RemoteSpec{}, fmt.Errorf("kayıtlı röle adaptörü bulunamadı: %s", kind)
	}
	return builder(payload)
}

// RegisteredAdapterKinds returns all currently registered endpoint adapter kinds.
func RegisteredAdapterKinds() []EndpointKind {
	adapterMu.RLock()
	defer adapterMu.RUnlock()
	out := make([]EndpointKind, 0, len(adapterRegistry))
	for k := range adapterRegistry {
		out = append(out, k)
	}
	return out
}

func normalizeRelativeRemotePath(remotePath string) string {
	cleaned := path.Clean("/" + strings.ReplaceAll(remotePath, "\\", "/"))
	return strings.TrimPrefix(cleaned, "/")
}

func maybeDecryptProfilePassword(raw string) (string, error) {
	if strings.HasPrefix(raw, config.EncryptedPrefix) {
		return config.DecryptPassword(raw)
	}
	return raw, nil
}

// FTPAdapterInput carries parameters for BuildFTPSpec.
type FTPAdapterInput struct {
	Profile         config.RemoteServerProfile
	RemotePath      string
	AllowSelfSigned bool
}

// BuildFTPSpec builds an inline rclone FTP/FTPS RemoteSpec matching FTPFileSource's TLS convention.
func BuildFTPSpec(profile config.RemoteServerProfile, remotePath string, allowSelfSigned bool) (RemoteSpec, error) {
	if strings.TrimSpace(profile.Host) == "" {
		return RemoteSpec{}, fmt.Errorf("FTP sunucu adresi boş")
	}
	port := profile.Port
	if port <= 0 {
		port = 21
	}
	user := strings.TrimSpace(profile.Username)
	pass := profile.Password
	if user == "" {
		user = "anonymous"
		pass = "anonymous"
	} else {
		dec, err := maybeDecryptProfilePassword(pass)
		if err != nil {
			return RemoteSpec{}, fmt.Errorf("FTP parolası çözülemedi: %w", err)
		}
		pass = dec
		if pass == "" && (strings.EqualFold(user, "anonymous") || strings.EqualFold(user, "ftp")) {
			pass = "anonymous"
		}
	}

	params := map[string]any{
		"type":  "ftp",
		"host":  strings.TrimSpace(profile.Host),
		"port":  strconv.Itoa(port),
		"user":  user,
		"_root": "/",
	}
	if profile.TLS || strings.EqualFold(profile.Protocol, "ftps") {
		// Matches FTPFileSource (ftp.DialWithTLS) and ftp_fxp.go (direct tls.Client) — implicit TLS.
		params["tls"] = "true"
		if allowSelfSigned {
			params["no_check_certificate"] = "true"
		}
	}

	plainSecrets := map[string]string{}
	if pass != "" {
		plainSecrets["pass"] = pass
	}

	return RemoteSpec{
		Type:         "ftp",
		Params:       params,
		PlainSecrets: plainSecrets,
		RemotePath:   normalizeRelativeRemotePath(remotePath),
		Label:        profile.Name,
	}, nil
}

// SFTPAdapterInput carries parameters for BuildSFTPSpec.
type SFTPAdapterInput struct {
	Profile    config.RemoteServerProfile
	RemotePath string
}

// BuildSFTPSpec builds an inline rclone SFTP RemoteSpec (supporting password and/or key_pem).
func BuildSFTPSpec(profile config.RemoteServerProfile, remotePath string) (RemoteSpec, error) {
	if strings.TrimSpace(profile.Host) == "" {
		return RemoteSpec{}, fmt.Errorf("SFTP sunucu adresi boş")
	}
	port := profile.Port
	if port <= 0 {
		port = 22
	}
	pass, err := maybeDecryptProfilePassword(profile.Password)
	if err != nil {
		return RemoteSpec{}, fmt.Errorf("SFTP parolası çözülemedi: %w", err)
	}

	params := map[string]any{
		"type":  "sftp",
		"host":  strings.TrimSpace(profile.Host),
		"port":  strconv.Itoa(port),
		"user":  profile.Username,
		"_root": "/",
	}

	if strings.TrimSpace(profile.KeyPath) != "" {
		keyBytes, kErr := os.ReadFile(profile.KeyPath)
		if kErr != nil {
			return RemoteSpec{}, fmt.Errorf("SFTP özel anahtar dosyası okunamadı: %w", kErr)
		}
		params["key_pem"] = string(keyBytes)
	}

	plainSecrets := map[string]string{}
	if pass != "" {
		plainSecrets["pass"] = pass
	}

	return RemoteSpec{
		Type:         "sftp",
		Params:       params,
		PlainSecrets: plainSecrets,
		RemotePath:   normalizeRelativeRemotePath(remotePath),
		Label:        profile.Name,
	}, nil
}

// GDriveAdapterInput carries parameters for BuildGDriveSpec.
type GDriveAdapterInput struct {
	Creds        *gdrive.RelayOAuthCredentials
	FolderID     string
	FileName     string
	SharedWithMe bool
}

// BuildGDriveSpec builds a stateless inline rclone Google Drive RemoteSpec using a full OAuth token in RAM.
func BuildGDriveSpec(creds *gdrive.RelayOAuthCredentials, folderID string, fileName string, sharedWithMe bool) (RemoteSpec, error) {
	if creds == nil || creds.Token == nil {
		return RemoteSpec{}, fmt.Errorf("Google Drive OAuth bilgileri eksik")
	}
	if strings.TrimSpace(creds.ClientID) == "" || strings.TrimSpace(creds.ClientSecret) == "" {
		return RemoteSpec{}, fmt.Errorf("Google Drive client_id/client_secret eksik")
	}

	tokMap := map[string]any{
		"access_token":  creds.Token.AccessToken,
		"token_type":    creds.Token.TokenType,
		"refresh_token": creds.Token.RefreshToken,
	}
	if tokMap["token_type"] == "" {
		tokMap["token_type"] = "Bearer"
	}
	if !creds.Token.Expiry.IsZero() {
		tokMap["expiry"] = creds.Token.Expiry.UTC().Format(time.RFC3339)
	}
	tokJSON, err := json.Marshal(tokMap)
	if err != nil {
		return RemoteSpec{}, fmt.Errorf("OAuth token serileştirilemedi: %w", err)
	}

	params := map[string]any{
		"type":          "drive",
		"client_id":     creds.ClientID,
		"client_secret": creds.ClientSecret,
		"token":         string(tokJSON),
		"scope":         "drive",
	}
	if trimmedFolder := strings.TrimSpace(folderID); trimmedFolder != "" {
		params["root_folder_id"] = trimmedFolder
	}
	if sharedWithMe {
		params["shared_with_me"] = "true"
	}

	return RemoteSpec{
		Type:       "drive",
		Params:     params,
		RemotePath: strings.TrimPrefix(strings.ReplaceAll(fileName, "\\", "/"), "/"),
		Label:      "Google Drive",
	}, nil
}

func init() {
	RegisterAdapter(EndpointFTP, func(payload any) (RemoteSpec, error) {
		in, ok := payload.(FTPAdapterInput)
		if !ok {
			return RemoteSpec{}, fmt.Errorf("geçersiz FTP adaptör girdisi")
		}
		return BuildFTPSpec(in.Profile, in.RemotePath, in.AllowSelfSigned)
	})
	RegisterAdapter(EndpointSFTP, func(payload any) (RemoteSpec, error) {
		in, ok := payload.(SFTPAdapterInput)
		if !ok {
			return RemoteSpec{}, fmt.Errorf("geçersiz SFTP adaptör girdisi")
		}
		return BuildSFTPSpec(in.Profile, in.RemotePath)
	})
	RegisterAdapter(EndpointGDrive, func(payload any) (RemoteSpec, error) {
		in, ok := payload.(GDriveAdapterInput)
		if !ok {
			return RemoteSpec{}, fmt.Errorf("geçersiz Google Drive adaptör girdisi")
		}
		return BuildGDriveSpec(in.Creds, in.FolderID, in.FileName, in.SharedWithMe)
	})
}
