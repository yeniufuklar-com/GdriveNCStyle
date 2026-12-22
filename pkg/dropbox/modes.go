package dropbox

import (
	"fmt"
	"strings"
)

// AccessMode identifies which Dropbox OAuth application a profile belongs to.
// Full Dropbox and App Folder are separate Dropbox app registrations, so each
// mode has its own app key.
type AccessMode string

const (
	AccessModeFull      AccessMode = "full"
	AccessModeAppFolder AccessMode = "app_folder"
)

const (
	// OAuthRedirectURL must be registered verbatim on both Dropbox apps.
	OAuthRedirectURL  = "http://127.0.0.1:53682/dropbox/callback"
	oauthCallbackPath = "/dropbox/callback"
)

// OAuthScopes is the minimal set needed by the NCommander file manager.
var OAuthScopes = []string{
	"account_info.read",
	"files.metadata.read",
	"files.metadata.write",
	"files.content.read",
	"files.content.write",
}

// FullDropboxAppKey and AppFolderDropboxAppKey are populated at build time with
// -ldflags -X (they are public client identifiers, not secrets). When empty the
// related connection mode is shown as not configured.
var (
	FullDropboxAppKey      = ""
	AppFolderDropboxAppKey = ""
)

// ParseAccessMode normalizes a persisted or UI-provided access mode.
func ParseAccessMode(raw string) (AccessMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(AccessModeFull), "full_dropbox":
		return AccessModeFull, nil
	case string(AccessModeAppFolder), "app-folder", "appfolder":
		return AccessModeAppFolder, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrInvalidMode, raw)
	}
}

// AppKeyForMode returns the registered Dropbox app key for mode.
func AppKeyForMode(mode AccessMode) (string, error) {
	var key string
	switch mode {
	case AccessModeFull:
		key = strings.TrimSpace(FullDropboxAppKey)
	case AccessModeAppFolder:
		key = strings.TrimSpace(AppFolderDropboxAppKey)
	default:
		return "", fmt.Errorf("%w: %q", ErrInvalidMode, mode)
	}
	if key == "" {
		return "", fmt.Errorf("%w: %s", ErrNotConfigured, mode)
	}
	return key, nil
}

// IntegrationStatus tells the UI which Dropbox connection modes are available.
type IntegrationStatus struct {
	FullConfigured      bool `json:"full_configured"`
	AppFolderConfigured bool `json:"app_folder_configured"`
}

// GetIntegrationStatus reports which Dropbox app keys were embedded at build time.
func GetIntegrationStatus() IntegrationStatus {
	return IntegrationStatus{
		FullConfigured:      strings.TrimSpace(FullDropboxAppKey) != "",
		AppFolderConfigured: strings.TrimSpace(AppFolderDropboxAppKey) != "",
	}
}
