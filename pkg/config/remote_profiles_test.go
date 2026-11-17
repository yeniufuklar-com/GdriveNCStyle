package config

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEncryptDecryptPassword(t *testing.T) {
	plain := "SuperSecretFTPPassword123!@#"

	// Test encryption
	enc1, err := EncryptPassword(plain)
	if err != nil {
		t.Fatalf("EncryptPassword failed: %v", err)
	}
	if !strings.HasPrefix(enc1, EncryptedPrefix) {
		t.Errorf("Expected prefix %s, got %s", EncryptedPrefix, enc1)
	}

	// Test random nonce generates different ciphertexts
	enc2, err := EncryptPassword(plain)
	if err != nil {
		t.Fatalf("EncryptPassword second call failed: %v", err)
	}
	if enc1 == enc2 {
		t.Errorf("Expected different ciphertexts due to random nonce, got identical")
	}

	// Test decryption
	dec, err := DecryptPassword(enc1)
	if err != nil {
		t.Fatalf("DecryptPassword failed: %v", err)
	}
	if dec != plain {
		t.Errorf("Decrypted password mismatch. Got %s, want %s", dec, plain)
	}

	// Test empty password
	encEmpty, err := EncryptPassword("")
	if err != nil || encEmpty != "" {
		t.Errorf("Encrypt empty password failed: %v, got %s", err, encEmpty)
	}
	decEmpty, err := DecryptPassword("")
	if err != nil || decEmpty != "" {
		t.Errorf("Decrypt empty password failed: %v, got %s", err, decEmpty)
	}

	// Test already encrypted
	encAgain, err := EncryptPassword(enc1)
	if err != nil || encAgain != enc1 {
		t.Errorf("Encrypting already encrypted should return as-is. Got %s, want %s", encAgain, enc1)
	}

	// Test legacy fallback decryption
	// Manually encrypt with legacy fallback key to verify backward compatibility
	legacyKeyHash := sha256.New()
	legacyKeyHash.Write([]byte(appMasterSalt))
	legacyKey := legacyKeyHash.Sum(nil)
	block, _ := aes.NewCipher(legacyKey)
	gcm, _ := cipher.NewGCM(block)
	nonce := make([]byte, gcm.NonceSize())
	io.ReadFull(rand.Reader, nonce)
	ciphertext := gcm.Seal(nil, nonce, []byte("LegacyPassword123!"), nil)
	payload := append(nonce, ciphertext...)
	legacyEnc := EncryptedPrefix + base64.StdEncoding.EncodeToString(payload)

	decLegacy, err := DecryptPassword(legacyEnc)
	if err != nil {
		t.Fatalf("Decrypting legacy ciphertext failed: %v", err)
	}
	if decLegacy != "LegacyPassword123!" {
		t.Errorf("Legacy decryption mismatch. Got %s, want LegacyPassword123!", decLegacy)
	}
}

func TestSaveAndLoadRemoteProfiles(t *testing.T) {
	tempDir := t.TempDir()
	profilesFile := filepath.Join(tempDir, RemoteProfilesFileName)

	profiles := []RemoteServerProfile{
		{
			ID:       "remote_1",
			Name:     "Test FTP 1",
			Protocol: "ftp",
			Host:     "ftp.example.com",
			Port:     21,
			Username: "ftpuser",
			Password: "MyPlainPassword1",
			RootPath: "/public_html",
			Passive:  true,
		},
		{
			ID:       "remote_2",
			Name:     "Test SFTP 2",
			Protocol: "sftp",
			Host:     "sftp.example.com",
			Port:     22,
			Username: "sshuser",
			Password: "MyPlainPassword2",
			RootPath: "/var/www",
			Passive:  false,
		},
	}

	// Save
	if err := SaveRemoteProfilesToPath(profiles, profilesFile); err != nil {
		t.Fatalf("SaveRemoteProfilesToPath failed: %v", err)
	}

	// Inspect raw file to ensure passwords are encrypted on disk
	rawBytes, err := os.ReadFile(profilesFile)
	if err != nil {
		t.Fatalf("Failed to read raw profiles file: %v", err)
	}

	var diskProfiles []RemoteServerProfile
	if err := json.Unmarshal(rawBytes, &diskProfiles); err != nil {
		t.Fatalf("Failed to parse disk profiles: %v", err)
	}

	for _, p := range diskProfiles {
		if !strings.HasPrefix(p.Password, EncryptedPrefix) {
			t.Errorf("Profile %s password is not encrypted on disk! Value: %s", p.Name, p.Password)
		}
		if strings.Contains(p.Password, "MyPlainPassword") {
			t.Errorf("Profile %s contains plaintext password on disk!", p.Name)
		}
	}

	// Load and verify decryption
	loaded, err := LoadRemoteProfilesFromPath(profilesFile)
	if err != nil {
		t.Fatalf("LoadRemoteProfilesFromPath failed: %v", err)
	}

	if len(loaded) != 2 {
		t.Fatalf("Expected 2 profiles, got %d", len(loaded))
	}

	if loaded[0].Password != "MyPlainPassword1" {
		t.Errorf("Profile 1 password mismatch: got %s, want MyPlainPassword1", loaded[0].Password)
	}
	if loaded[1].Password != "MyPlainPassword2" {
		t.Errorf("Profile 2 password mismatch: got %s, want MyPlainPassword2", loaded[1].Password)
	}
}

func TestSaveConfigDoesNotWipeRemoteProfiles(t *testing.T) {
	tempDir := t.TempDir()
	profilesFile := filepath.Join(tempDir, RemoteProfilesFileName)
	configFile := filepath.Join(tempDir, ConfigFileName)

	profiles := []RemoteServerProfile{
		{
			ID:       "remote_prod",
			Name:     "Production Server",
			Protocol: "ftps",
			Host:     "secure.company.com",
			Port:     990,
			Username: "admin",
			Password: "SecretProductionPassword",
			RootPath: "/",
			Passive:  true,
		},
	}

	// Save remote profiles to dedicated file
	if err := SaveRemoteProfilesToPath(profiles, profilesFile); err != nil {
		t.Fatalf("SaveRemoteProfilesToPath failed: %v", err)
	}

	// Simulate user clicking "Ayarları Kaydet" in UI, which saves config.json without RemoteProfiles
	userSettings := &AppConfig{
		DriveFolderID:       "root",
		LocalSyncPath:       "C:\\Users\\Test\\Sync",
		EnableFileLogging:   true,
		SelectedLanguage:    "tr",
		UploadTargetDriveID: "root",
		ConcurrentWorkers:   8,
		// RemoteProfiles is nil / empty!
	}

	if err := SaveConfigToPath(userSettings, configFile); err != nil {
		t.Fatalf("SaveConfigToPath failed: %v", err)
	}

	// Verify remote profiles in remote_profiles.json are completely unharmed
	loaded, err := LoadRemoteProfilesFromPath(profilesFile)
	if err != nil {
		t.Fatalf("LoadRemoteProfilesFromPath failed: %v", err)
	}

	if len(loaded) != 1 {
		t.Fatalf("Expected 1 profile to survive config save, got %d", len(loaded))
	}
	if loaded[0].Name != "Production Server" || loaded[0].Password != "SecretProductionPassword" {
		t.Errorf("Remote profile corrupted after SaveConfig! Got %+v", loaded[0])
	}
}

func TestMigrationFromConfigJson_SynchronousAndSafe(t *testing.T) {
	tempDir := t.TempDir()
	profilesFile := filepath.Join(tempDir, RemoteProfilesFileName)
	configFile := filepath.Join(tempDir, ConfigFileName)

	encPass, err := EncryptPassword("LegacyPass999!")
	if err != nil {
		t.Fatalf("EncryptPassword failed: %v", err)
	}

	legacyConfig := &AppConfig{
		DriveFolderID:    "root",
		SelectedLanguage: "tr",
		RemoteProfiles: []RemoteServerProfile{
			{
				ID:       "legacy_1",
				Name:     "Legacy Server 1",
				Protocol: "ftp",
				Host:     "ftp.legacy.com",
				Port:     21,
				Username: "legacyuser",
				Password: encPass,
			},
		},
	}

	if err := SaveConfigToPath(legacyConfig, configFile); err != nil {
		t.Fatalf("SaveConfigToPath failed: %v", err)
	}

	// Verify remote_profiles.json does not exist yet
	if _, err := os.Stat(profilesFile); !os.IsNotExist(err) {
		t.Fatalf("remote_profiles.json should not exist before migration")
	}

	// Trigger load which initiates migration
	loaded, err := LoadRemoteProfilesFromPath(profilesFile)
	if err != nil {
		t.Fatalf("LoadRemoteProfilesFromPath failed during migration: %v", err)
	}

	if len(loaded) != 1 {
		t.Fatalf("Expected 1 migrated profile, got %d", len(loaded))
	}
	if loaded[0].Password != "LegacyPass999!" {
		t.Errorf("Password was not decrypted correctly: got %s, want LegacyPass999!", loaded[0].Password)
	}

	// Verify remote_profiles.json was created on disk
	stat, err := os.Stat(profilesFile)
	if err != nil || stat.Size() == 0 {
		t.Fatalf("remote_profiles.json was not created or is empty on disk")
	}

	// Verify config.json was updated to remove RemoteProfiles
	updatedConfig, err := LoadConfigFromPath(configFile)
	if err != nil {
		t.Fatalf("Failed to reload updated config.json: %v", err)
	}
	if len(updatedConfig.RemoteProfiles) != 0 {
		t.Errorf("RemoteProfiles was not cleared in config.json after migration, got %d items", len(updatedConfig.RemoteProfiles))
	}
}

func TestDeviceKeyPersistence(t *testing.T) {
	key1, err := getOrCreateDeviceKey()
	if err != nil {
		t.Fatalf("First getOrCreateDeviceKey failed: %v", err)
	}
	if len(key1) != 32 {
		t.Fatalf("Expected 32-byte key, got %d bytes", len(key1))
	}

	key2, err := getOrCreateDeviceKey()
	if err != nil {
		t.Fatalf("Second getOrCreateDeviceKey failed: %v", err)
	}
	if string(key1) != string(key2) {
		t.Errorf("Device key changed between calls, should be persisted")
	}
}

func TestSaveAndLoadNCShareProfile(t *testing.T) {
	tempDir := t.TempDir()
	profilesFile := filepath.Join(tempDir, RemoteProfilesFileName)

	ncProfile := RemoteServerProfile{
		ID:          "ncshare_test_1",
		Name:        "Test NCShare Remote",
		Protocol:    "ncshare",
		MagnetURI:   "ncshare://v1/eyJzaWQiOiJuYy10ZXN0LTEyMyJ9#TestShare",
		ClientAlias: "Alice-Workstation",
		Password:    "SecretPIN1234",
	}

	// 1. Save profile
	if err := SaveRemoteProfilesToPath([]RemoteServerProfile{ncProfile}, profilesFile); err != nil {
		t.Fatalf("SaveRemoteProfilesToPath failed: %v", err)
	}

	// 2. Verify disk representation: password must be encrypted, magnet_uri and client_alias preserved
	rawBytes, err := os.ReadFile(profilesFile)
	if err != nil {
		t.Fatalf("Failed to read raw profiles file: %v", err)
	}
	rawStr := string(rawBytes)

	if strings.Contains(rawStr, "SecretPIN1234") {
		t.Errorf("Plaintext PIN found on disk: %s", rawStr)
	}
	if !strings.Contains(rawStr, EncryptedPrefix) {
		t.Errorf("Encrypted prefix %s missing from disk: %s", EncryptedPrefix, rawStr)
	}
	if !strings.Contains(rawStr, "ncshare://v1/eyJzaWQiOiJuYy10ZXN0LTEyMyJ9#TestShare") {
		t.Errorf("MagnetURI missing from disk JSON: %s", rawStr)
	}
	if !strings.Contains(rawStr, "Alice-Workstation") {
		t.Errorf("ClientAlias missing from disk JSON: %s", rawStr)
	}

	// 3. Load profile and verify in-memory decryption
	loaded, err := LoadRemoteProfilesFromPath(profilesFile)
	if err != nil {
		t.Fatalf("LoadRemoteProfilesFromPath failed: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("Expected 1 profile, got %d", len(loaded))
	}

	p := loaded[0]
	if p.ID != ncProfile.ID || p.Name != ncProfile.Name || p.Protocol != "ncshare" {
		t.Errorf("Profile metadata mismatch: %+v", p)
	}
	if p.MagnetURI != ncProfile.MagnetURI {
		t.Errorf("MagnetURI mismatch: got %q, want %q", p.MagnetURI, ncProfile.MagnetURI)
	}
	if p.ClientAlias != ncProfile.ClientAlias {
		t.Errorf("ClientAlias mismatch: got %q, want %q", p.ClientAlias, ncProfile.ClientAlias)
	}
	if p.Password != "SecretPIN1234" {
		t.Errorf("PIN was not decrypted back to plaintext: got %q, want SecretPIN1234", p.Password)
	}
}

