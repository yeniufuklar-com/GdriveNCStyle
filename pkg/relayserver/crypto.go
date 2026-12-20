package relayserver

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

const (
	argon2Memory      uint32 = 64 * 1024
	argon2Iterations  uint32 = 1
	argon2Parallelism uint8  = 4
	argon2SaltLen            = 16
	argon2KeyLen      uint32 = 32
)

// EnvelopeCipher encrypts and decrypts CredentialEnvelope blobs using AES-256-GCM.
type EnvelopeCipher struct {
	aead cipher.AEAD
}

// NewEnvelopeCipher creates an EnvelopeCipher from a 32-byte master key.
func NewEnvelopeCipher(masterKey []byte) (*EnvelopeCipher, error) {
	if len(masterKey) != 32 {
		return nil, fmt.Errorf("EnvelopeCipher 32 byte anahtar gerektirir, alınan: %d", len(masterKey))
	}
	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &EnvelopeCipher{aead: aead}, nil
}

// Encrypt serializes env to JSON and seals it with a random 12-byte GCM nonce.
func (c *EnvelopeCipher) Encrypt(env CredentialEnvelope) ([]byte, error) {
	if c == nil || c.aead == nil {
		return nil, errors.New("EnvelopeCipher başlatılmadı")
	}
	plain, err := json.Marshal(env)
	if err != nil {
		return nil, fmt.Errorf("kimlik zarfı serileştirilemedi: %w", err)
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("rastgele nonce üretilemedi: %w", err)
	}
	return c.aead.Seal(nonce, nonce, plain, nil), nil
}

// Decrypt authenticates and decrypts a blob produced by Encrypt.
func (c *EnvelopeCipher) Decrypt(blob []byte) (CredentialEnvelope, error) {
	if c == nil || c.aead == nil {
		return CredentialEnvelope{}, errors.New("EnvelopeCipher başlatılmadı")
	}
	ns := c.aead.NonceSize()
	if len(blob) < ns {
		return CredentialEnvelope{}, errors.New("şifreli kimlik zarfı bozuk (çok kısa)")
	}
	plain, err := c.aead.Open(nil, blob[:ns], blob[ns:], nil)
	if err != nil {
		return CredentialEnvelope{}, fmt.Errorf("kimlik zarfı çözülemedi: %w", err)
	}
	var env CredentialEnvelope
	if err := json.Unmarshal(plain, &env); err != nil {
		return CredentialEnvelope{}, fmt.Errorf("kimlik zarfı JSON ayrıştırılamadı: %w", err)
	}
	return env, nil
}

// HashPassword hashes a plaintext password using Argon2id.
// Format: argon2id$v=19$m=65536,t=1,p=4$<b64salt>$<b64hash>
func HashPassword(password string) (string, error) {
	if password == "" {
		return "", errors.New("parola boş olamaz")
	}
	salt := make([]byte, argon2SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("rastgele salt üretilemedi: %w", err)
	}
	hash := argon2.IDKey([]byte(password), salt, argon2Iterations, argon2Memory, argon2Parallelism, argon2KeyLen)
	return fmt.Sprintf("argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		argon2Memory,
		argon2Iterations,
		argon2Parallelism,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash),
	), nil
}

// VerifyPassword checks password against an Argon2id hash string in constant time.
func VerifyPassword(password, encoded string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 5 || parts[0] != "argon2id" {
		return false, errors.New("geçersiz Argon2id hash biçimi")
	}
	var version int
	if _, err := fmt.Sscanf(parts[1], "v=%d", &version); err != nil || version != argon2.Version {
		return false, errors.New("desteklenmeyen Argon2id sürümü")
	}
	var mem, iters uint32
	var par uint8
	if _, err := fmt.Sscanf(parts[2], "m=%d,t=%d,p=%d", &mem, &iters, &par); err != nil {
		return false, errors.New("geçersiz Argon2id parametreleri")
	}
	if mem == 0 || iters == 0 || par == 0 {
		return false, errors.New("geçersiz Argon2id parametre değerleri")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil {
		return false, fmt.Errorf("Argon2id salt çözülemedi: %w", err)
	}
	wantHash, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(wantHash) == 0 {
		return false, errors.New("Argon2id hash çözülemedi")
	}
	gotHash := argon2.IDKey([]byte(password), salt, iters, mem, par, uint32(len(wantHash)))
	return subtle.ConstantTimeCompare(gotHash, wantHash) == 1, nil
}

// GenerateRandomPassword returns a URL-safe random password of at least 16 chars.
func GenerateRandomPassword(length int) (string, error) {
	if length < 16 {
		length = 20
	}
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
	buf := make([]byte, length)
	raw := make([]byte, length)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	for i := range buf {
		buf[i] = alphabet[int(raw[i])%len(alphabet)]
	}
	return string(buf), nil
}

// SupervisorClaims is embedded inside signed supervisor session tokens.
type SupervisorClaims struct {
	Version   int64  `json:"ver"`
	ClientID  string `json:"cid,omitempty"`
	IssuedAt  int64  `json:"iat"`
	ExpiresAt int64  `json:"exp"`
}

func deriveTokenKey(masterKey []byte) []byte {
	mac := hmac.New(sha256.New, masterKey)
	mac.Write([]byte("gdrivetools-relay:supervisor-token-v1"))
	return mac.Sum(nil)
}

// SignSupervisorToken creates an HMAC-SHA256 signed token: v1.<b64url(json)>.<b64url(mac)>.
func SignSupervisorToken(masterKey []byte, claims SupervisorClaims) (string, error) {
	if len(masterKey) != 32 {
		return "", fmt.Errorf("token imzalama 32 byte master key gerektirir")
	}
	payloadBytes, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payloadPart := base64.RawURLEncoding.EncodeToString(payloadBytes)
	signingInput := "v1." + payloadPart
	mac := hmac.New(sha256.New, deriveTokenKey(masterKey))
	mac.Write([]byte(signingInput))
	sigPart := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return signingInput + "." + sigPart, nil
}

// ErrSupervisorTokenInvalid is returned when a supervisor token fails verification,
// has expired, or carries an outdated password_version.
var ErrSupervisorTokenInvalid = errors.New("supervisor_token_invalid")

// VerifySupervisorToken verifies token signature, expiration, and password version.
func VerifySupervisorToken(masterKey []byte, token string, currentVersion int64, now time.Time) (*SupervisorClaims, error) {
	if len(masterKey) != 32 {
		return nil, ErrSupervisorTokenInvalid
	}
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 || parts[0] != "v1" {
		return nil, ErrSupervisorTokenInvalid
	}
	signingInput := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, deriveTokenKey(masterKey))
	mac.Write([]byte(signingInput))
	wantSig := mac.Sum(nil)
	gotSig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || subtle.ConstantTimeCompare(gotSig, wantSig) != 1 {
		return nil, ErrSupervisorTokenInvalid
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrSupervisorTokenInvalid
	}
	var claims SupervisorClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, ErrSupervisorTokenInvalid
	}
	if claims.Version != currentVersion {
		return nil, ErrSupervisorTokenInvalid
	}
	if claims.ExpiresAt <= now.Unix() {
		return nil, ErrSupervisorTokenInvalid
	}
	return &claims, nil
}

// FormatUnixSeconds is a helper for consistent meta storage.
func FormatInt64(v int64) string {
	return strconv.FormatInt(v, 10)
}
