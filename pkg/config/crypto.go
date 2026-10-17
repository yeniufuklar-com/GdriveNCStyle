package config

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	EncryptedPrefix = "enc:v1:"
	MasterKeyFile   = ".master_key"
	appMasterSalt   = "GDriveTools-Antigravity-NCommander-Secret-Salt-2026"
)

// getMasterKeyFilePath returns the path to the device-unique random master key file.
func getMasterKeyFilePath() string {
	exe, err := os.Executable()
	if err == nil {
		return filepath.Join(filepath.Dir(exe), MasterKeyFile)
	}
	return MasterKeyFile
}

// getOrCreateDeviceKey loads or creates a cryptographically secure 32-byte master key with 0600 permissions.
func getOrCreateDeviceKey() ([]byte, error) {
	keyPath := getMasterKeyFilePath()
	if data, err := os.ReadFile(keyPath); err == nil && len(data) == 32 {
		return data, nil
	}

	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, fmt.Errorf("failed to generate random device key: %w", err)
	}

	dir := filepath.Dir(keyPath)
	if dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0700)
	}
	if err := os.WriteFile(keyPath, key, 0600); err != nil {
		// If cannot write to disk, still return the generated in-memory key
		return key, nil
	}
	return key, nil
}

// getMasterKeys returns device key (primary) and legacy fallback keys.
func getMasterKeys() ([][]byte, error) {
	var keys [][]byte

	// 1. Primary: Device-unique cryptographically secure 32-byte key
	if devKey, err := getOrCreateDeviceKey(); err == nil && len(devKey) == 32 {
		keys = append(keys, devKey)
	}

	// 2. Legacy machine-bound fallback
	hostname, _ := os.Hostname()
	user := os.Getenv("USERNAME")
	if user == "" {
		user = os.Getenv("USER")
	}
	hPrimary := sha256.New()
	hPrimary.Write([]byte(fmt.Sprintf("%s|%s|%s", hostname, user, appMasterSalt)))
	keys = append(keys, hPrimary.Sum(nil))

	// 3. Legacy salt fallback
	hFallback := sha256.New()
	hFallback.Write([]byte(appMasterSalt))
	keys = append(keys, hFallback.Sum(nil))

	return keys, nil
}

// EncryptPassword encrypts plain text password using AES-256-GCM.
// Returns an enc:v1: prefixed base64 string. If plain is empty or already encrypted, returns as-is.
func EncryptPassword(plain string) (string, error) {
	if plain == "" || strings.HasPrefix(plain, EncryptedPrefix) {
		return plain, nil
	}

	keys, err := getMasterKeys()
	if err != nil || len(keys) == 0 {
		return "", fmt.Errorf("master key derivation failed: %w", err)
	}
	key := keys[0]

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("cipher initialization error: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("gcm initialization error: %w", err)
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("nonce generation error: %w", err)
	}

	ciphertext := gcm.Seal(nil, nonce, []byte(plain), nil)
	payload := append(nonce, ciphertext...)

	return EncryptedPrefix + base64.StdEncoding.EncodeToString(payload), nil
}

// DecryptPassword decrypts an enc:v1: prefixed base64 string using AES-256-GCM.
// If cipherText is empty or does not have enc:v1: prefix, it returns cipherText as-is.
func DecryptPassword(cipherText string) (string, error) {
	if cipherText == "" || !strings.HasPrefix(cipherText, EncryptedPrefix) {
		return cipherText, nil
	}

	rawB64 := strings.TrimPrefix(cipherText, EncryptedPrefix)
	payload, err := base64.StdEncoding.DecodeString(rawB64)
	if err != nil {
		return "", fmt.Errorf("base64 decode error: %w", err)
	}

	keys, err := getMasterKeys()
	if err != nil {
		return "", fmt.Errorf("master key derivation failed: %w", err)
	}

	var lastErr error
	for _, key := range keys {
		block, err := aes.NewCipher(key)
		if err != nil {
			lastErr = err
			continue
		}

		gcm, err := cipher.NewGCM(block)
		if err != nil {
			lastErr = err
			continue
		}

		if len(payload) < gcm.NonceSize() {
			return "", errors.New("ciphertext payload too short")
		}

		nonce := payload[:gcm.NonceSize()]
		encryptedData := payload[gcm.NonceSize():]

		plain, err := gcm.Open(nil, nonce, encryptedData, nil)
		if err == nil {
			return string(plain), nil
		}
		lastErr = err
	}

	return "", fmt.Errorf("password decryption failed: %w", lastErr)
}
