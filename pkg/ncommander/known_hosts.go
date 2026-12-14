package ncommander

// Trust-on-first-use (TOFU) pinning of remote server identities:
//   - SFTP: the SSH host key (ssh.FingerprintSHA256)
//   - FTPS: the leaf certificate, only when normal x509 verification fails
//     (self-signed etc.): "SHA256:" + base64.RawStdEncoding(sha256(DER)).
//     Hosts that pass CA verification are recorded as "x509-ca" (fingerprint
//     informational, renewals accepted) so that a later non-CA-valid
//     certificate is a mismatch instead of a silent new TOFU pin.
//
// Records live in known_hosts.json next to the executable. The file is a
// security file: if it is unreadable or corrupt, connections are refused and
// the file is never silently replaced.

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/fsutil"
	"gdrive_mirror_wails/pkg/i18n"
	"golang.org/x/crypto/ssh"
)

// KnownHostsFileName is the store's file name (next to the executable).
const KnownHostsFileName = "known_hosts.json"

// HostKeyMismatchMarker is a fixed token in mismatch errors that the frontend
// looks for to offer the "forget and re-trust" dialog.
const HostKeyMismatchMarker = "[HOSTKEY_MISMATCH]"

// Protocol prefixes of known_hosts records. SSH and TLS identities on the same
// host:port are kept apart.
const (
	KnownHostProtoSFTP = "sftp"
	KnownHostProtoFTPS = "ftps"
)

// knownHostAlgX509 is the algorithm recorded for pinned (TOFU) TLS
// certificates; knownHostAlgX509CA marks a host verified through a CA.
const (
	knownHostAlgX509   = "x509"
	knownHostAlgX509CA = "x509-ca"
)

var (
	// ErrHostKeyMismatch is wrapped by every identity mismatch error.
	ErrHostKeyMismatch = errors.New(HostKeyMismatchMarker + " sunucu kimliği kayıtlı olanla eşleşmiyor")
	// ErrKnownHostsCorrupt is returned when known_hosts.json cannot be trusted.
	ErrKnownHostsCorrupt = errors.New("known_hosts.json bozuk veya okunamıyor")
)

// KnownHostInfo is a pinned server identity (exposed to the frontend).
type KnownHostInfo struct {
	Protocol    string `json:"protocol"`    // "sftp" | "ftps"
	HostPort    string `json:"host_port"`   // net.JoinHostPort form, host lower-case
	Algorithm   string `json:"algorithm"`   // ssh key type, "x509" or "x509-ca"
	Fingerprint string `json:"fingerprint"` // "SHA256:<base64 raw std>"
	FirstSeen   string `json:"first_seen"`  // RFC3339 UTC
}

// HostKeyMismatchError reports a server identity that differs from the pinned
// one. errors.Is(err, ErrHostKeyMismatch) is true for it.
type HostKeyMismatchError struct {
	Protocol             string
	HostPort             string
	StoredAlgorithm      string
	StoredFingerprint    string
	PresentedAlgorithm   string
	PresentedFingerprint string
}

func (e *HostKeyMismatchError) Error() string {
	return fmt.Sprintf("%s %s sunucusunun kimliği (anahtar/sertifika) değişti; olası ortadaki adam (MITM) saldırısı, bağlantı reddedildi. "+
		"target=%s|%s stored_alg=%s stored_fp=%s new_alg=%s new_fp=%s",
		HostKeyMismatchMarker, e.HostPort,
		e.Protocol, e.HostPort, e.StoredAlgorithm, e.StoredFingerprint, e.PresentedAlgorithm, e.PresentedFingerprint)
}

func (e *HostKeyMismatchError) Unwrap() error { return ErrHostKeyMismatch }

type knownHostRecord struct {
	Algorithm   string    `json:"algorithm"`
	Fingerprint string    `json:"fingerprint"`
	FirstSeen   time.Time `json:"first_seen"`
}

type knownHostsFile struct {
	Version int                        `json:"version"`
	Hosts   map[string]knownHostRecord `json:"hosts"`
}

const knownHostsVersion = 1

var (
	// knownHostsMu serializes every read-modify-write of the store (all
	// connections of the process share it).
	knownHostsMu       sync.Mutex
	knownHostsPathOver string // guarded by knownHostsMu; "" = next to executable

	knownHostsLogger atomic.Pointer[func(level, msg string)]
)

// SetKnownHostsPath redirects the store to p ("" restores the default next to
// the executable). It returns a function restoring the previous value. Meant
// for tests and embedders; production code uses the default.
func SetKnownHostsPath(p string) (restore func()) {
	knownHostsMu.Lock()
	prev := knownHostsPathOver
	knownHostsPathOver = p
	knownHostsMu.Unlock()
	return func() {
		knownHostsMu.Lock()
		knownHostsPathOver = prev
		knownHostsMu.Unlock()
	}
}

// SetKnownHostsLogger routes TOFU warnings (e.g. the first-connection notice)
// to fn (level, message). nil falls back to the standard logger.
func SetKnownHostsLogger(fn func(level, msg string)) (restore func()) {
	var prev *func(string, string)
	if fn == nil {
		prev = knownHostsLogger.Swap(nil)
	} else {
		prev = knownHostsLogger.Swap(&fn)
	}
	return func() { knownHostsLogger.Store(prev) }
}

func logKnownHosts(level, msg string) {
	if fn := knownHostsLogger.Load(); fn != nil && *fn != nil {
		(*fn)(level, msg)
		return
	}
	log.Printf("[%s] %s", level, msg)
}

// knownHostsPathLocked returns the store path. Caller holds knownHostsMu.
func knownHostsPathLocked() string {
	if knownHostsPathOver != "" {
		return knownHostsPathOver
	}
	return appdir.Path(KnownHostsFileName)
}

func normalizeKnownHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	return h
}

func knownHostAddr(host string, port int) string {
	return net.JoinHostPort(normalizeKnownHost(host), strconv.Itoa(port))
}

// knownHostKey builds the record key "<proto>|<host:port>".
func knownHostKey(proto, host string, port int) string {
	return strings.ToLower(strings.TrimSpace(proto)) + "|" + knownHostAddr(host, port)
}

// knownHostTargetForProfile maps a remote profile to the identity it pins.
// proto is "" for plain FTP (nothing to pin). Ports default like the sources.
func knownHostTargetForProfile(p config.RemoteServerProfile) (proto, host string, port int) {
	host = p.Host
	port = p.Port
	if strings.EqualFold(p.Protocol, "sftp") {
		if port == 0 {
			port = 22
		}
		return KnownHostProtoSFTP, host, port
	}
	if port == 0 {
		port = 21
	}
	if p.TLS || strings.EqualFold(p.Protocol, "ftps") {
		return KnownHostProtoFTPS, host, port
	}
	return "", host, port
}

func loadKnownHostsLocked(path string) (*knownHostsFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &knownHostsFile{Version: knownHostsVersion, Hosts: map[string]knownHostRecord{}}, nil
		}
		return nil, fmt.Errorf("%w (%s): %v", ErrKnownHostsCorrupt, path, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return &knownHostsFile{Version: knownHostsVersion, Hosts: map[string]knownHostRecord{}}, nil
	}
	var f knownHostsFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("%w (%s): %v", ErrKnownHostsCorrupt, path, err)
	}
	if f.Version != knownHostsVersion {
		return nil, fmt.Errorf("%w (%s): desteklenmeyen sürüm %d", ErrKnownHostsCorrupt, path, f.Version)
	}
	if f.Hosts == nil {
		f.Hosts = map[string]knownHostRecord{}
	}
	for k, r := range f.Hosts {
		if !strings.Contains(k, "|") || r.Algorithm == "" || !strings.HasPrefix(r.Fingerprint, "SHA256:") {
			return nil, fmt.Errorf("%w (%s): geçersiz kayıt %q", ErrKnownHostsCorrupt, path, k)
		}
	}
	return &f, nil
}

func saveKnownHostsLocked(path string, f *knownHostsFile) error {
	f.Version = knownHostsVersion
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, data, 0o600)
}

// checkKnownHost implements TOFU for one identity: unknown -> pin + WARNING
// and accept; same -> accept; different -> *HostKeyMismatchError (store
// untouched). A corrupt or unwritable store rejects the connection.
func checkKnownHost(proto, host string, port int, alg, fp string) error {
	key := knownHostKey(proto, host, port)
	addr := knownHostAddr(host, port)

	knownHostsMu.Lock()
	defer knownHostsMu.Unlock()

	path := knownHostsPathLocked()
	f, err := loadKnownHostsLocked(path)
	if err != nil {
		return err
	}
	if rec, ok := f.Hosts[key]; ok {
		if rec.Algorithm == alg && rec.Fingerprint == fp {
			return nil
		}
		return &HostKeyMismatchError{
			Protocol:             strings.ToLower(proto),
			HostPort:             addr,
			StoredAlgorithm:      rec.Algorithm,
			StoredFingerprint:    rec.Fingerprint,
			PresentedAlgorithm:   alg,
			PresentedFingerprint: fp,
		}
	}

	f.Hosts[key] = knownHostRecord{Algorithm: alg, Fingerprint: fp, FirstSeen: time.Now().UTC()}
	if err := saveKnownHostsLocked(path, f); err != nil {
		// Without a persisted pin every connection would be "first": fail closed.
		return fmt.Errorf("sunucu kimliği known_hosts dosyasına kaydedilemedi, bağlantı reddedildi (%s): %w", path, err)
	}
	logKnownHosts("WARNING", i18n.Tf("log_known_hosts_001", "NCommander: %s %s ilk bağlantı, sunucu anahtarı kaydedildi: %s %s",
		strings.ToUpper(proto), addr, alg, fp))
	return nil
}

// GetKnownHost returns the pinned identity for proto/host/port, or nil.
func GetKnownHost(proto, host string, port int) (*KnownHostInfo, error) {
	key := knownHostKey(proto, host, port)
	knownHostsMu.Lock()
	defer knownHostsMu.Unlock()
	f, err := loadKnownHostsLocked(knownHostsPathLocked())
	if err != nil {
		return nil, err
	}
	rec, ok := f.Hosts[key]
	if !ok {
		return nil, nil
	}
	return &KnownHostInfo{
		Protocol:    strings.ToLower(proto),
		HostPort:    knownHostAddr(host, port),
		Algorithm:   rec.Algorithm,
		Fingerprint: rec.Fingerprint,
		FirstSeen:   rec.FirstSeen.UTC().Format(time.RFC3339),
	}, nil
}

// ForgetKnownHost removes the pinned identity. It reports whether a record
// existed. A corrupt store is reported, never rewritten.
func ForgetKnownHost(proto, host string, port int) (bool, error) {
	key := knownHostKey(proto, host, port)
	knownHostsMu.Lock()
	defer knownHostsMu.Unlock()
	path := knownHostsPathLocked()
	f, err := loadKnownHostsLocked(path)
	if err != nil {
		return false, err
	}
	if _, ok := f.Hosts[key]; !ok {
		return false, nil
	}
	delete(f.Hosts, key)
	if err := saveKnownHostsLocked(path, f); err != nil {
		return false, fmt.Errorf("known_hosts güncellenemedi (%s): %w", path, err)
	}
	logKnownHosts("WARNING", i18n.Tf("log_known_hosts_002", "NCommander: %s %s için kayıtlı sunucu anahtarı kullanıcı onayıyla silindi; sonraki bağlantıda yeni anahtar kaydedilecek.",
		strings.ToUpper(proto), knownHostAddr(host, port)))
	return true, nil
}

// GetKnownHostForProfile returns the pinned identity of a remote profile (nil
// for plain FTP or when nothing is pinned yet).
func GetKnownHostForProfile(p config.RemoteServerProfile) (*KnownHostInfo, error) {
	proto, host, port := knownHostTargetForProfile(p)
	if proto == "" {
		return nil, nil
	}
	return GetKnownHost(proto, host, port)
}

// ForgetKnownHostForProfile forgets the pinned identity of a remote profile.
func ForgetKnownHostForProfile(p config.RemoteServerProfile) (bool, error) {
	proto, host, port := knownHostTargetForProfile(p)
	if proto == "" {
		return false, nil
	}
	return ForgetKnownHost(proto, host, port)
}

// validateTrustInput checks a user-confirmed identity before it is written.
func validateTrustInput(alg, fp string) error {
	if alg == "" || len(alg) > 128 {
		return errors.New("geçersiz algoritma")
	}
	for _, r := range alg {
		if r <= ' ' || r > '~' || r == '|' {
			return fmt.Errorf("geçersiz algoritma: %q", alg)
		}
	}
	const prefix = "SHA256:"
	if !strings.HasPrefix(fp, prefix) || len(fp) == len(prefix) || len(fp) > 128 {
		return fmt.Errorf("geçersiz parmak izi (SHA256: ile başlamalı): %q", fp)
	}
	for _, r := range fp[len(prefix):] {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '+' || r == '/' || r == '=') {
			return fmt.Errorf("geçersiz parmak izi: %q", fp)
		}
	}
	return nil
}

// TrustKnownHost records exactly the given identity for proto/host/port,
// replacing any existing record. It is used after the user explicitly
// accepted the fingerprint shown in the mismatch dialog, so a different key
// met on the retry is still refused.
func TrustKnownHost(proto, host string, port int, alg, fp string) error {
	proto = strings.ToLower(strings.TrimSpace(proto))
	if proto != KnownHostProtoSFTP && proto != KnownHostProtoFTPS {
		return fmt.Errorf("bu protokol için sunucu kimliği sabitlenmez: %q", proto)
	}
	if err := validateTrustInput(alg, fp); err != nil {
		return err
	}
	key := knownHostKey(proto, host, port)
	knownHostsMu.Lock()
	defer knownHostsMu.Unlock()
	path := knownHostsPathLocked()
	f, err := loadKnownHostsLocked(path)
	if err != nil {
		return err
	}
	f.Hosts[key] = knownHostRecord{Algorithm: alg, Fingerprint: fp, FirstSeen: time.Now().UTC()}
	if err := saveKnownHostsLocked(path, f); err != nil {
		return fmt.Errorf("known_hosts güncellenemedi (%s): %w", path, err)
	}
	logKnownHosts("WARNING", i18n.Tf("log_known_hosts_003", "NCommander: %s %s için sunucu anahtarı kullanıcı onayıyla güncellendi: %s %s",
		strings.ToUpper(proto), knownHostAddr(host, port), alg, fp))
	return nil
}

// TrustKnownHostForProfile is TrustKnownHost for a remote profile (error for
// plain FTP, which has no identity to pin).
func TrustKnownHostForProfile(p config.RemoteServerProfile, alg, fp string) error {
	proto, host, port := knownHostTargetForProfile(p)
	if proto == "" {
		return errors.New("düz FTP bağlantısında sabitlenecek sunucu kimliği yok")
	}
	return TrustKnownHost(proto, host, port, alg, fp)
}

// sshHostKeyAlgorithmsFor maps a recorded key type (ssh.PublicKey.Type()) to
// the host key algorithms to offer, so the server is asked for the recorded
// key type (OpenSSH behaviour). nil means "no restriction".
func sshHostKeyAlgorithmsFor(keyType string) []string {
	switch keyType {
	case "":
		return nil
	case ssh.KeyAlgoRSA:
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}
	case ssh.CertAlgoRSAv01:
		return []string{ssh.CertAlgoRSASHA512v01, ssh.CertAlgoRSASHA256v01, ssh.CertAlgoRSAv01}
	default:
		return []string{keyType}
	}
}

// recordedSFTPHostKeyAlgorithms returns the algorithms for the recorded key of
// host:port, or nil (no record, or unreadable store: the host key callback
// then reports the store error itself).
func recordedSFTPHostKeyAlgorithms(host string, port int) []string {
	info, err := GetKnownHost(KnownHostProtoSFTP, host, port)
	if err != nil || info == nil {
		return nil
	}
	return sshHostKeyAlgorithmsFor(info.Algorithm)
}

// recordCAVerifiedHost notes that host:port presented a CA-valid certificate.
// The fingerprint is informational (renewals simply update it). An existing
// TOFU pin is upgraded. A corrupt store rejects the connection; a failed
// write only logs a warning, since CA verification already succeeded.
func recordCAVerifiedHost(host string, port int, fp string) error {
	key := knownHostKey(KnownHostProtoFTPS, host, port)
	addr := knownHostAddr(host, port)
	knownHostsMu.Lock()
	defer knownHostsMu.Unlock()
	path := knownHostsPathLocked()
	f, err := loadKnownHostsLocked(path)
	if err != nil {
		return err
	}
	rec, ok := f.Hosts[key]
	if ok && rec.Algorithm == knownHostAlgX509CA && rec.Fingerprint == fp {
		return nil
	}
	firstSeen := time.Now().UTC()
	if ok && !rec.FirstSeen.IsZero() {
		firstSeen = rec.FirstSeen
	}
	f.Hosts[key] = knownHostRecord{Algorithm: knownHostAlgX509CA, Fingerprint: fp, FirstSeen: firstSeen}
	if err := saveKnownHostsLocked(path, f); err != nil {
		logKnownHosts("WARNING", i18n.Tf("log_known_hosts_004", "NCommander: FTPS %s CA ile doğrulandı ancak known_hosts kaydedilemedi (%s): %v", addr, path, err))
		return nil
	}
	switch {
	case !ok:
		logKnownHosts("INFO", i18n.Tf("log_known_hosts_005", "NCommander: FTPS %s sertifikası CA ile doğrulandı ve kaydedildi: %s", addr, fp))
	case rec.Algorithm != knownHostAlgX509CA:
		logKnownHosts("WARNING", i18n.Tf("log_known_hosts_006", "NCommander: FTPS %s artık CA ile doğrulanan sertifika sunuyor; kayıt güncellendi (%s %s -> %s %s)",
			addr, rec.Algorithm, rec.Fingerprint, knownHostAlgX509CA, fp))
	}
	return nil
}

// sftpHostKeyCallback pins the SSH host key of host:port (profile values, not
// the dialed address string).
func sftpHostKeyCallback(host string, port int) ssh.HostKeyCallback {
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		return checkKnownHost(KnownHostProtoSFTP, host, port, key.Type(), ssh.FingerprintSHA256(key))
	}
}

// ftpsRootCAs overrides the system roots in tests (nil = system roots).
var ftpsRootCAs atomic.Pointer[x509.CertPool]

func setFTPSRootCAsForTest(p *x509.CertPool) (restore func()) {
	prev := ftpsRootCAs.Swap(p)
	return func() { ftpsRootCAs.Store(prev) }
}

func tlsCertFingerprintSHA256(der []byte) string {
	sum := sha256.Sum256(der)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// verifyFTPSPeerCertificate first runs normal x509 verification (system
// roots, ServerName = profile host, intermediates from the server). If that
// succeeds the host is recorded as "x509-ca". If it fails (self-signed,
// private CA, name mismatch...), the leaf certificate is pinned with the same
// TOFU rules as SSH host keys; a host recorded as "x509-ca" is then a
// mismatch (its stored algorithm differs), never a new first-sight pin.
func verifyFTPSPeerCertificate(host string, port int, rawCerts [][]byte) error {
	if len(rawCerts) == 0 {
		return errors.New("FTPS: sunucu sertifika göndermedi")
	}
	certs := make([]*x509.Certificate, 0, len(rawCerts))
	for i, raw := range rawCerts {
		c, err := x509.ParseCertificate(raw)
		if err != nil {
			return fmt.Errorf("FTPS: sunucu sertifikası çözümlenemedi (#%d): %w", i, err)
		}
		certs = append(certs, c)
	}
	opts := x509.VerifyOptions{
		DNSName:       normalizeKnownHost(host),
		Intermediates: x509.NewCertPool(),
		Roots:         ftpsRootCAs.Load(),
	}
	for _, c := range certs[1:] {
		opts.Intermediates.AddCert(c)
	}
	if _, err := certs[0].Verify(opts); err == nil {
		return recordCAVerifiedHost(host, port, tlsCertFingerprintSHA256(rawCerts[0]))
	}
	return checkKnownHost(KnownHostProtoFTPS, host, port, knownHostAlgX509, tlsCertFingerprintSHA256(rawCerts[0]))
}

// ftpsPinVerifier carries the custom verification for one profile and keeps
// the last verification error, so callers can surface it even when a library
// wraps the TLS handshake error without %w.
type ftpsPinVerifier struct {
	host string
	port int
	mu   sync.Mutex
	err  error
}

func newFTPSPinVerifier(host string, port int) *ftpsPinVerifier {
	return &ftpsPinVerifier{host: host, port: port}
}

func (v *ftpsPinVerifier) verify(rawCerts [][]byte, _ [][]*x509.Certificate) error {
	err := verifyFTPSPeerCertificate(v.host, v.port, rawCerts)
	if err != nil {
		v.mu.Lock()
		v.err = err
		v.mu.Unlock()
	}
	return err
}

func (v *ftpsPinVerifier) lastErr() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.err
}
