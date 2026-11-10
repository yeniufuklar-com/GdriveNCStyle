package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"gdrive_mirror_wails/pkg/fsutil"
)

const RemoteProfilesFileName = "remote_profiles.json"

var remoteProfilesMutex sync.RWMutex

// GetRemoteProfilesFilePath returns the path to remote_profiles.json adjacent to the executable or in current dir.
func GetRemoteProfilesFilePath() string {
	exe, err := os.Executable()
	if err == nil {
		return filepath.Join(filepath.Dir(exe), RemoteProfilesFileName)
	}
	return RemoteProfilesFileName
}

// saveRemoteProfilesToPathUnlocked writes profiles without locking remoteProfilesMutex. Caller must hold the lock.
func saveRemoteProfilesToPathUnlocked(profiles []RemoteServerProfile, targetPath string) error {
	toSave := make([]RemoteServerProfile, len(profiles))
	for i, p := range profiles {
		toSave[i] = p
		if p.Password != "" {
			enc, err := EncryptPassword(p.Password)
			if err != nil {
				return fmt.Errorf("failed to encrypt password for profile %q: %w", p.Name, err)
			}
			toSave[i].Password = enc
		}
	}

	data, err := json.MarshalIndent(toSave, "", "  ")
	if err != nil {
		return err
	}

	dir := filepath.Dir(targetPath)
	if dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0755)
	}

	return fsutil.WriteFileAtomic(targetPath, data, 0600)
}

// LoadRemoteProfiles loads remote server profiles from remote_profiles.json,
// decrypting passwords. If remote_profiles.json does not exist, it checks config.json for legacy profiles.
func LoadRemoteProfiles() ([]RemoteServerProfile, error) {
	return LoadRemoteProfilesFromPath(GetRemoteProfilesFilePath())
}

// LoadRemoteProfilesFromPath reads and decrypts profiles from a specific path.
func LoadRemoteProfilesFromPath(targetPath string) ([]RemoteServerProfile, error) {
	remoteProfilesMutex.Lock()
	defer remoteProfilesMutex.Unlock()

	if _, err := os.Stat(targetPath); os.IsNotExist(err) {
		// Migration: check if companion config.json exists in the same directory
		dir := filepath.Dir(targetPath)
		companionConfigPath := filepath.Join(dir, ConfigFileName)
		if _, statErr := os.Stat(companionConfigPath); statErr == nil {
			if cfg, loadErr := LoadConfigFromPath(companionConfigPath); loadErr == nil && len(cfg.RemoteProfiles) > 0 {
				migrated := make([]RemoteServerProfile, len(cfg.RemoteProfiles))
				copy(migrated, cfg.RemoteProfiles)

				// Safe 2-phase synchronous migration:
				// Only clear RemoteProfiles from config.json if writing to remote_profiles.json succeeds and file is non-empty.
				if saveErr := saveRemoteProfilesToPathUnlocked(migrated, targetPath); saveErr == nil {
					if stat, sErr := os.Stat(targetPath); sErr == nil && stat.Size() > 0 {
						cfg.RemoteProfiles = nil
						_ = SaveConfigToPath(cfg, companionConfigPath)
					}
				}

				// Decrypt in memory before returning
				for i := range migrated {
					if dec, decErr := DecryptPassword(migrated[i].Password); decErr == nil {
						migrated[i].Password = dec
					}
				}
				return migrated, nil
			}
		}
		return []RemoteServerProfile{}, nil
	}

	data, err := os.ReadFile(targetPath)
	if err != nil {
		return []RemoteServerProfile{}, err
	}

	var profiles []RemoteServerProfile
	if err := json.Unmarshal(data, &profiles); err != nil {
		return []RemoteServerProfile{}, err
	}

	for i := range profiles {
		if profiles[i].Password != "" {
			if dec, decErr := DecryptPassword(profiles[i].Password); decErr == nil {
				profiles[i].Password = dec
			}
		}
	}

	return profiles, nil
}

// SaveRemoteProfiles encrypts passwords and saves profiles to remote_profiles.json.
func SaveRemoteProfiles(profiles []RemoteServerProfile) error {
	return SaveRemoteProfilesToPath(profiles, GetRemoteProfilesFilePath())
}

// SaveRemoteProfilesToPath encrypts passwords and writes profiles to the given file path.
func SaveRemoteProfilesToPath(profiles []RemoteServerProfile, targetPath string) error {
	remoteProfilesMutex.Lock()
	defer remoteProfilesMutex.Unlock()

	return saveRemoteProfilesToPathUnlocked(profiles, targetPath)
}
