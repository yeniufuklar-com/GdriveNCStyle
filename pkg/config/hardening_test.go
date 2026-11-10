package config

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func useKeyPath(t *testing.T, p string) {
	t.Helper()
	old := masterKeyPathFn
	masterKeyPathFn = func() string { return p }
	t.Cleanup(func() { masterKeyPathFn = old })
}

func TestDeviceKey_CreatesWhenMissing(t *testing.T) {
	p := filepath.Join(t.TempDir(), MasterKeyFile)
	useKeyPath(t, p)
	k, err := getOrCreateDeviceKey()
	if err != nil || len(k) != 32 {
		t.Fatalf("err=%v len=%d", err, len(k))
	}
	disk, _ := os.ReadFile(p)
	if !bytes.Equal(disk, k) {
		t.Fatal("key not persisted")
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(p); st.Mode().Perm() != 0600 {
			t.Fatalf("perm %v", st.Mode().Perm())
		}
	}
}

func TestDeviceKey_BadSizeNotOverwritten(t *testing.T) {
	p := filepath.Join(t.TempDir(), MasterKeyFile)
	orig := []byte("short-key")
	_ = os.WriteFile(p, orig, 0600)
	useKeyPath(t, p)
	if _, err := getOrCreateDeviceKey(); err == nil {
		t.Fatal("expected error for wrong-size key file")
	}
	disk, _ := os.ReadFile(p)
	if !bytes.Equal(disk, orig) {
		t.Fatal("existing key file was overwritten")
	}
	if _, err := EncryptPassword("secret"); err == nil {
		t.Fatal("EncryptPassword must fail when device key unavailable")
	}
}

func TestDeviceKey_ReadErrorReturnsError(t *testing.T) {
	// key path is a directory -> ReadFile fails with non-NotExist error
	d := filepath.Join(t.TempDir(), MasterKeyFile)
	_ = os.Mkdir(d, 0700)
	useKeyPath(t, d)
	if _, err := getOrCreateDeviceKey(); err == nil {
		t.Fatal("expected error")
	}
}

func TestDeviceKey_WriteFailureReturnsError(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	_ = os.WriteFile(blocker, []byte("x"), 0600)
	useKeyPath(t, filepath.Join(blocker, MasterKeyFile)) // parent is a file
	if k, err := getOrCreateDeviceKey(); err == nil {
		t.Fatalf("expected error, got in-memory key len=%d", len(k))
	}
	if _, err := EncryptPassword("secret"); err == nil {
		t.Fatal("EncryptPassword must fail")
	}
}

func TestDecrypt_LegacyKeyWorksWithoutDeviceKey(t *testing.T) {
	// produce legacy-encrypted value using legacy key #3 (salt only)
	p := filepath.Join(t.TempDir(), MasterKeyFile)
	useKeyPath(t, p)
	keys, _ := getMasterKeys() // [dev, legacy1, legacy2]
	if len(keys) < 3 {
		t.Fatalf("keys=%d", len(keys))
	}
	enc := encryptWithKey(t, keys[len(keys)-1], "legacy-pass")

	// now break device key
	_ = os.WriteFile(p, []byte("bad"), 0600)
	got, err := DecryptPassword(enc)
	if err != nil || got != "legacy-pass" {
		t.Fatalf("got %q err=%v", got, err)
	}
}

func TestSaveRemoteProfiles_EncryptFailureWritesNothing(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	_ = os.WriteFile(blocker, []byte("x"), 0600)
	useKeyPath(t, filepath.Join(blocker, MasterKeyFile))

	target := filepath.Join(dir, "remote_profiles.json")
	err := SaveRemoteProfilesToPath([]RemoteServerProfile{{Name: "a", Password: "plain-secret"}}, target)
	if err == nil {
		t.Fatal("expected error")
	}
	if b, rErr := os.ReadFile(target); rErr == nil {
		t.Fatalf("file must not be written, got %q", b)
	}
}

func TestSaveRemoteProfiles_EncryptFailurePreservesExisting(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	_ = os.WriteFile(blocker, []byte("x"), 0600)
	useKeyPath(t, filepath.Join(blocker, MasterKeyFile))
	target := filepath.Join(dir, "remote_profiles.json")
	_ = os.WriteFile(target, []byte("[]"), 0600)
	_ = SaveRemoteProfilesToPath([]RemoteServerProfile{{Name: "a", Password: "p"}}, target)
	b, _ := os.ReadFile(target)
	if strings.Contains(string(b), "\"p\"") || string(b) != "[]" {
		t.Fatalf("existing file changed: %q", b)
	}
}

func TestSaveConfigToPath_AtomicPerm(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("perm bits")
	}
	p := filepath.Join(t.TempDir(), "config.json")
	_ = os.WriteFile(p, []byte("{}"), 0644)
	if err := SaveConfigToPath(&AppConfig{}, p); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0600 {
		t.Fatalf("perm %v (atomic write should enforce 0600)", st.Mode().Perm())
	}
	ents, _ := os.ReadDir(filepath.Dir(p))
	if len(ents) != 1 {
		t.Fatalf("leftover temp: %v", ents)
	}
}

func TestSaveRemoteProfilesToPath_AtomicPerm(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("perm bits")
	}
	dir := t.TempDir()
	useKeyPath(t, filepath.Join(dir, MasterKeyFile))
	p := filepath.Join(dir, "remote_profiles.json")
	_ = os.WriteFile(p, []byte("[]"), 0644)
	if err := SaveRemoteProfilesToPath([]RemoteServerProfile{{Name: "a"}}, p); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0600 {
		t.Fatalf("perm %v", st.Mode().Perm())
	}
}

func encryptWithKey(t *testing.T, key []byte, plain string) string {
	t.Helper()
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)
	nonce := make([]byte, gcm.NonceSize())
	_, _ = io.ReadFull(rand.Reader, nonce)
	return EncryptedPrefix + base64.StdEncoding.EncodeToString(append(nonce, gcm.Seal(nil, nonce, []byte(plain), nil)...))
}
