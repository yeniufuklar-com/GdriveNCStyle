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

// FullDropboxAppKey and AppFolderDropboxAppKey can be populated at build time
// with -ldflags -X (they are public client identifiers, not secrets). The
// user's dropbox_app_keys.json takes precedence; see app_keys.go.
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

// AppKeyForMode returns the app key to use for mode: the user's own key, else
// the one embedded at build time.
func AppKeyForMode(mode AccessMode) (string, error) {
	if mode != AccessModeFull && mode != AccessModeAppFolder {
		return "", fmt.Errorf("%w: %q", ErrInvalidMode, mode)
	}
	// A damaged key file is reported by GetIntegrationStatus.
	user, _ := loadUserAppKeys()
	key, _ := effectiveAppKey(mode, user)
	if key == "" {
		return "", fmt.Errorf("%w: %s", ErrNotConfigured, mode)
	}
	return key, nil
}

func effectiveAppKey(mode AccessMode, user AppKeys) (key, source string) {
	own, builtin := user.Full, FullDropboxAppKey
	if mode == AccessModeAppFolder {
		own, builtin = user.AppFolder, AppFolderDropboxAppKey
	}
	if own != "" {
		return own, keySourceUser
	}
	if builtin = strings.TrimSpace(builtin); builtin != "" {
		return builtin, keySourceBuiltin
	}
	return "", ""
}

// IntegrationStatus tells the UI which Dropbox connection modes are available.
type IntegrationStatus struct {
	FullConfigured      bool `json:"full_configured"`
	AppFolderConfigured bool `json:"app_folder_configured"`
	// Sources are "user", "builtin" or "" (no key).
	FullSource      string `json:"full_source"`
	AppFolderSource string `json:"app_folder_source"`
	// Only the user's own keys, to fill the form.
	FullKey      string   `json:"full_key"`
	AppFolderKey string   `json:"app_folder_key"`
	KeysError    string   `json:"keys_error"`
	RedirectURL  string   `json:"redirect_url"`
	Scopes       []string `json:"scopes"`
}

// GetIntegrationStatus reports which Dropbox app keys are available.
func GetIntegrationStatus() IntegrationStatus {
	user, err := loadUserAppKeys()
	status := IntegrationStatus{
		FullKey:      user.Full,
		AppFolderKey: user.AppFolder,
		RedirectURL:  OAuthRedirectURL,
		Scopes:       append([]string(nil), OAuthScopes...),
	}
	if err != nil {
		status.KeysError = err.Error()
	}
	_, status.FullSource = effectiveAppKey(AccessModeFull, user)
	_, status.AppFolderSource = effectiveAppKey(AccessModeAppFolder, user)
	status.FullConfigured = status.FullSource != ""
	status.AppFolderConfigured = status.AppFolderSource != ""
	return status
}
