package dropbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"gdrive_mirror_wails/pkg/fsutil"
)

// AppKeysFileName is the user's own Dropbox app keys in the data directory.
const AppKeysFileName = "dropbox_app_keys.json"

const appKeysFileVersion = 1

// Sources of the key in use, as reported in IntegrationStatus.
const (
	keySourceUser    = "user"
	keySourceBuiltin = "builtin"
)

// ErrInvalidAppKeys marks key input or a key file that cannot be used.
var ErrInvalidAppKeys = errors.New("dropbox: invalid app keys")

// errDamagedAppKeys marks a stored key file whose content cannot be used; it
// may be replaced by keys the user saves.
var errDamagedAppKeys = errors.New("dropbox: stored app key file is damaged")

var appKeyPattern = regexp.MustCompile(`^[A-Za-z0-9]{8,64}$`)

var appKeysMu sync.Mutex

// AppKeys holds the Dropbox app keys (public client identifiers) per access
// mode. The App Secret is never used.
type AppKeys struct {
	Full      string `json:"full,omitempty"`
	AppFolder string `json:"app_folder,omitempty"`
}

// normalized trims both keys and rejects invalid or all-empty input.
func (k AppKeys) normalized() (AppKeys, error) {
	k.Full = strings.TrimSpace(k.Full)
	k.AppFolder = strings.TrimSpace(k.AppFolder)
	if k.Full == "" && k.AppFolder == "" {
		return AppKeys{}, fmt.Errorf("%w: App Key girilmedi", ErrInvalidAppKeys)
	}
	for _, key := range []string{k.Full, k.AppFolder} {
		if key != "" && !appKeyPattern.MatchString(key) {
			return AppKeys{}, fmt.Errorf("%w: App Key yalnızca harf ve rakamdan oluşur (8-64 karakter)", ErrInvalidAppKeys)
		}
	}
	return k, nil
}

// ParseAppKeysFile reads the content of a dropbox_app_keys.json file.
func ParseAppKeysFile(data []byte) (AppKeys, error) {
	var file struct {
		Version int `json:"version"`
		AppKeys
	}
	// Notepad and PowerShell write a byte order mark.
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if err := json.Unmarshal(data, &file); err != nil {
		return AppKeys{}, fmt.Errorf("%w: JSON okunamadı: %v", ErrInvalidAppKeys, err)
	}
	if file.Version > appKeysFileVersion {
		return AppKeys{}, fmt.Errorf("%w: dosya sürümü desteklenmiyor: %d", ErrInvalidAppKeys, file.Version)
	}
	return file.AppKeys.normalized()
}

func appKeysPath() string {
	return filepath.Join(dataDir(), AppKeysFileName)
}

// loadUserAppKeys returns the stored keys; a missing file is not an error.
func loadUserAppKeys() (AppKeys, error) {
	data, err := os.ReadFile(appKeysPath())
	if errors.Is(err, os.ErrNotExist) {
		return AppKeys{}, nil
	}
	if err != nil {
		return AppKeys{}, fmt.Errorf("%s okunamadı: %w", AppKeysFileName, err)
	}
	keys, err := ParseAppKeysFile(data)
	if err != nil {
		return AppKeys{}, fmt.Errorf("%w: %w", errDamagedAppKeys, err)
	}
	return keys, nil
}

func encodeAppKeys(keys AppKeys) ([]byte, error) {
	data, err := json.MarshalIndent(struct {
		Version int `json:"version"`
		AppKeys
	}{appKeysFileVersion, keys}, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

func writeAppKeys(keys AppKeys) error {
	data, err := encodeAppKeys(keys)
	if err != nil {
		return err
	}
	path := appKeysPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, data, 0o600)
}

// MergeAppKeys updates the keys given in in and leaves the other one as it is
// (file import).
func MergeAppKeys(in AppKeys) error {
	in, err := in.normalized()
	if err != nil {
		return err
	}
	appKeysMu.Lock()
	defer appKeysMu.Unlock()
	keys, err := loadUserAppKeys()
	if err != nil && !errors.Is(err, errDamagedAppKeys) {
		return err
	}
	if in.Full != "" {
		keys.Full = in.Full
	}
	if in.AppFolder != "" {
		keys.AppFolder = in.AppFolder
	}
	return writeAppKeys(keys)
}

// SetAppKeys stores both keys (manual entry): an empty field removes the
// user's key of that mode. Both empty changes nothing.
func SetAppKeys(in AppKeys) error {
	in, err := in.normalized()
	if err != nil {
		return err
	}
	appKeysMu.Lock()
	defer appKeysMu.Unlock()
	return writeAppKeys(in)
}

// ExportAppKeys returns the keys in use in the key file format.
func ExportAppKeys() ([]byte, error) {
	var keys AppKeys
	keys.Full, _ = AppKeyForMode(AccessModeFull)
	keys.AppFolder, _ = AppKeyForMode(AccessModeAppFolder)
	if keys == (AppKeys{}) {
		return nil, ErrNotConfigured
	}
	return encodeAppKeys(keys)
}
