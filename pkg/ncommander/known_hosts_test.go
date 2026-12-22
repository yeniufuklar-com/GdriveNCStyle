package ncommander

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/config"
)

// TestMain points the known_hosts store of the whole package test binary at a
// throw-away directory so no test (including the older SFTP tests that now go
// through TOFU) ever reads or writes a real known_hosts.json.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "ncommander_known_hosts_*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "TestMain: MkdirTemp:", err)
		os.Exit(2)
	}
	// Pin the application data directory too, so nothing in this package
	// can resolve or create the real one (build/bin, ~/.config/GDriveTools).
	restoreDataDir := appdir.Override(dir)
	restore := SetKnownHostsPath(filepath.Join(dir, "known_hosts.json"))
	// The SSH fallback tunnel dials ssh.localhost.run; no test may leave the
	// machine. Tests of the SSH provider itself construct it with a dial hook.
	sshTunnelFactory = func(string) TunnelProvider {
		p := NewMockTunnelProvider("ssh_reverse_tunnel", "")
		p.startErr = errors.New("ssh tunnel disabled in tests")
		return p
	}
	code := m.Run()
	restore()
	restoreDataDir()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// useTempKnownHosts gives a test its own empty known_hosts.json.
func useTempKnownHosts(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "known_hosts.json")
	restore := SetKnownHostsPath(p)
	t.Cleanup(restore)
	return p
}

type logCapture struct {
	mu    sync.Mutex
	lines []string
}

func (l *logCapture) log(level, msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, level+" "+msg)
}

func (l *logCapture) find(substr string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, s := range l.lines {
		if strings.Contains(s, substr) {
			out = append(out, s)
		}
	}
	return out
}

func captureKnownHostsLog(t *testing.T) *logCapture {
	t.Helper()
	lc := &logCapture{}
	restore := SetKnownHostsLogger(lc.log)
	t.Cleanup(restore)
	return lc
}

func readFileOrEmpty(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return b
}

func TestKnownHosts_KeyNormalization(t *testing.T) {
	cases := []struct {
		proto, host string
		port        int
		want        string
	}{
		{"sftp", "Example.COM", 22, "sftp|example.com:22"},
		{"SFTP", " example.com ", 2222, "sftp|example.com:2222"},
		{"ftps", "127.0.0.1", 990, "ftps|127.0.0.1:990"},
		{"sftp", "::1", 22, "sftp|[::1]:22"},
		{"sftp", "[FE80::1]", 22, "sftp|[fe80::1]:22"},
	}
	for _, c := range cases {
		if got := knownHostKey(c.proto, c.host, c.port); got != c.want {
			t.Errorf("knownHostKey(%q,%q,%d) = %q, want %q", c.proto, c.host, c.port, got, c.want)
		}
	}
	if knownHostKey("sftp", "h", 21) == knownHostKey("ftps", "h", 21) {
		t.Fatal("sftp and ftps records on the same host:port must not collide")
	}
}

func TestKnownHosts_FirstSeenRecordsMatchPassesMismatchRejects(t *testing.T) {
	p := useTempKnownHosts(t)
	lc := captureKnownHostsLog(t)

	if err := checkKnownHost("sftp", "Host.Example", 22, "ssh-ed25519", "SHA256:AAA"); err != nil {
		t.Fatalf("first sight must be accepted: %v", err)
	}
	if w := lc.find("ilk bağlantı, sunucu anahtarı kaydedildi: ssh-ed25519 SHA256:AAA"); len(w) != 1 || !strings.HasPrefix(w[0], "WARNING ") {
		t.Fatalf("expected one WARNING about first connection, got %v", lc.lines)
	}
	info, err := GetKnownHost("sftp", "host.example", 22)
	if err != nil || info == nil {
		t.Fatalf("GetKnownHost = %+v, %v", info, err)
	}
	if info.Algorithm != "ssh-ed25519" || info.Fingerprint != "SHA256:AAA" || info.HostPort != "host.example:22" || info.Protocol != "sftp" || info.FirstSeen == "" {
		t.Fatalf("unexpected record %+v", info)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("known_hosts.json perm = %o, want 600", st.Mode().Perm())
		}
	}
	before := readFileOrEmpty(t, p)

	if err := checkKnownHost("sftp", "host.example", 22, "ssh-ed25519", "SHA256:AAA"); err != nil {
		t.Fatalf("matching key must pass: %v", err)
	}

	err = checkKnownHost("sftp", "host.example", 22, "ssh-rsa", "SHA256:BBB")
	if !errors.Is(err, ErrHostKeyMismatch) {
		t.Fatalf("mismatch must wrap ErrHostKeyMismatch, got %v", err)
	}
	var mm *HostKeyMismatchError
	if !errors.As(err, &mm) {
		t.Fatalf("mismatch must be a *HostKeyMismatchError, got %T", err)
	}
	msg := err.Error()
	for _, want := range []string{HostKeyMismatchMarker, "SHA256:AAA", "SHA256:BBB", "ssh-ed25519", "ssh-rsa", "host.example:22"} {
		if !strings.Contains(msg, want) {
			t.Errorf("mismatch message %q must contain %q", msg, want)
		}
	}
	if after := readFileOrEmpty(t, p); string(after) != string(before) {
		t.Fatalf("known_hosts.json changed on mismatch:\nbefore=%s\nafter=%s", before, after)
	}

	// Same host:port but other protocol is a separate record.
	if err := checkKnownHost("ftps", "host.example", 22, "x509", "SHA256:CCC"); err != nil {
		t.Fatalf("ftps record must not collide with sftp: %v", err)
	}
}

func TestKnownHosts_CorruptFileRejectsAndIsNotOverwritten(t *testing.T) {
	p := useTempKnownHosts(t)
	corrupt := []byte("{ this is not json")
	if err := os.WriteFile(p, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	err := checkKnownHost("sftp", "h", 22, "ssh-ed25519", "SHA256:AAA")
	if err == nil || !errors.Is(err, ErrKnownHostsCorrupt) {
		t.Fatalf("corrupt store must reject the connection with ErrKnownHostsCorrupt, got %v", err)
	}
	if _, err := GetKnownHost("sftp", "h", 22); !errors.Is(err, ErrKnownHostsCorrupt) {
		t.Fatalf("GetKnownHost on corrupt store: %v", err)
	}
	if _, err := ForgetKnownHost("sftp", "h", 22); !errors.Is(err, ErrKnownHostsCorrupt) {
		t.Fatalf("ForgetKnownHost on corrupt store: %v", err)
	}
	if got := readFileOrEmpty(t, p); string(got) != string(corrupt) {
		t.Fatalf("corrupt known_hosts.json was overwritten: %q", got)
	}

	// Structurally valid JSON with a wrong shape is corrupt as well.
	if err := os.WriteFile(p, []byte(`{"version":1,"hosts":{"sftp|h:22":{"algorithm":"ssh-ed25519","fingerprint":""}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkKnownHost("sftp", "h", 22, "ssh-ed25519", "SHA256:AAA"); !errors.Is(err, ErrKnownHostsCorrupt) {
		t.Fatalf("record without fingerprint must be treated as corrupt, got %v", err)
	}
}

func TestKnownHosts_ConcurrentFirstSightsAreAllPersisted(t *testing.T) {
	p := useTempKnownHosts(t)
	const n = 40
	var wg sync.WaitGroup
	errs := make(chan error, n*2)
	for i := 0; i < n; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			errs <- checkKnownHost("sftp", "127.0.0.1", 10000+i, "ssh-ed25519", fmt.Sprintf("SHA256:K%d", i))
		}(i)
		// Same host:port raced twice with the same key must also pass.
		go func(i int) {
			defer wg.Done()
			errs <- checkKnownHost("sftp", "127.0.0.1", 10000+i, "ssh-ed25519", fmt.Sprintf("SHA256:K%d", i))
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent check failed: %v", err)
		}
	}
	var f struct {
		Version int                        `json:"version"`
		Hosts   map[string]json.RawMessage `json:"hosts"`
	}
	b := readFileOrEmpty(t, p)
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatalf("store is not valid JSON after concurrent writes: %v", err)
	}
	if len(f.Hosts) != n {
		t.Fatalf("expected %d records, got %d (lost update)", n, len(f.Hosts))
	}
}

func TestKnownHosts_ForgetRemovesOnlyThatRecord(t *testing.T) {
	useTempKnownHosts(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(checkKnownHost("sftp", "h", 22, "ssh-ed25519", "SHA256:A"))
	must(checkKnownHost("ftps", "h", 22, "x509", "SHA256:B"))
	must(checkKnownHost("sftp", "h", 2222, "ssh-ed25519", "SHA256:C"))

	removed, err := ForgetKnownHost("sftp", "H", 22)
	if err != nil || !removed {
		t.Fatalf("ForgetKnownHost = %v, %v", removed, err)
	}
	if info, _ := GetKnownHost("sftp", "h", 22); info != nil {
		t.Fatalf("record still present: %+v", info)
	}
	if info, _ := GetKnownHost("ftps", "h", 22); info == nil {
		t.Fatal("ftps record on same host:port must be kept")
	}
	if info, _ := GetKnownHost("sftp", "h", 2222); info == nil {
		t.Fatal("record on other port must be kept")
	}
	removed, err = ForgetKnownHost("sftp", "h", 22)
	if err != nil || removed {
		t.Fatalf("second forget = %v, %v; want false, nil", removed, err)
	}
	// After forgetting, a new key is accepted (TOFU again).
	must(checkKnownHost("sftp", "h", 22, "ssh-rsa", "SHA256:NEW"))
}

func TestKnownHosts_ProfileMapping(t *testing.T) {
	useTempKnownHosts(t)
	cases := []struct {
		p     config.RemoteServerProfile
		proto string
		port  int
	}{
		{config.RemoteServerProfile{Protocol: "sftp", Host: "S.example"}, "sftp", 22},
		{config.RemoteServerProfile{Protocol: "SFTP", Host: "s.example", Port: 2200}, "sftp", 2200},
		{config.RemoteServerProfile{Protocol: "ftps", Host: "f.example"}, "ftps", 21},
		{config.RemoteServerProfile{Protocol: "ftp", TLS: true, Host: "f.example", Port: 990}, "ftps", 990},
		{config.RemoteServerProfile{Protocol: "ftp", Host: "plain.example"}, "", 21},
	}
	for _, c := range cases {
		proto, host, port := knownHostTargetForProfile(c.p)
		if proto != c.proto || port != c.port || host != c.p.Host {
			t.Errorf("knownHostTargetForProfile(%+v) = %q,%q,%d; want %q,%q,%d", c.p, proto, host, port, c.proto, c.p.Host, c.port)
		}
	}

	if err := checkKnownHost("sftp", "s.example", 22, "ssh-ed25519", "SHA256:A"); err != nil {
		t.Fatal(err)
	}
	info, err := GetKnownHostForProfile(config.RemoteServerProfile{Protocol: "sftp", Host: "S.Example"})
	if err != nil || info == nil || info.Fingerprint != "SHA256:A" {
		t.Fatalf("GetKnownHostForProfile = %+v, %v", info, err)
	}
	// Plain FTP has nothing to pin.
	info, err = GetKnownHostForProfile(config.RemoteServerProfile{Protocol: "ftp", Host: "s.example", Port: 22})
	if err != nil || info != nil {
		t.Fatalf("plain FTP must have no record: %+v, %v", info, err)
	}
	removed, err := ForgetKnownHostForProfile(config.RemoteServerProfile{Protocol: "sftp", Host: "s.example"})
	if err != nil || !removed {
		t.Fatalf("ForgetKnownHostForProfile = %v, %v", removed, err)
	}
}

func TestKnownHosts_TrustReplacesRecordAndValidatesInput(t *testing.T) {
	p := useTempKnownHosts(t)
	if err := checkKnownHost("sftp", "h", 22, "ssh-ed25519", "SHA256:OLD"); err != nil {
		t.Fatal(err)
	}
	if err := checkKnownHost("ftps", "h", 22, "x509", "SHA256:TLS"); err != nil {
		t.Fatal(err)
	}
	if err := TrustKnownHost("sftp", "H", 22, "ssh-rsa", "SHA256:NEW"); err != nil {
		t.Fatalf("TrustKnownHost: %v", err)
	}
	if info, _ := GetKnownHost("sftp", "h", 22); info == nil || info.Algorithm != "ssh-rsa" || info.Fingerprint != "SHA256:NEW" {
		t.Fatalf("record not replaced: %+v", info)
	}
	if info, _ := GetKnownHost("ftps", "h", 22); info == nil || info.Fingerprint != "SHA256:TLS" {
		t.Fatal("other protocol record must be kept")
	}
	if err := checkKnownHost("sftp", "h", 22, "ssh-rsa", "SHA256:NEW"); err != nil {
		t.Fatalf("trusted key must match: %v", err)
	}
	if err := checkKnownHost("sftp", "h", 22, "ssh-ed25519", "SHA256:OLD"); !errors.Is(err, ErrHostKeyMismatch) {
		t.Fatalf("old key must now be a mismatch, got %v", err)
	}

	before := readFileOrEmpty(t, p)
	for _, bad := range [][2]string{{"", "SHA256:X"}, {"ssh-rsa", ""}, {"ssh-rsa", "MD5:aa"}, {"ssh-rsa", "SHA256:"}, {"ssh rsa", "SHA256:X"}, {"ssh-rsa|x", "SHA256:X"}, {"ssh-rsa", "SHA256:a b"}} {
		if err := TrustKnownHost("sftp", "h", 22, bad[0], bad[1]); err == nil {
			t.Errorf("TrustKnownHost(%q, %q) must be rejected", bad[0], bad[1])
		}
	}
	if err := TrustKnownHostForProfile(config.RemoteServerProfile{Protocol: "ftp", Host: "h"}, "x509", "SHA256:X"); err == nil {
		t.Error("plain FTP has nothing to trust")
	}
	if string(readFileOrEmpty(t, p)) != string(before) {
		t.Fatal("store changed by rejected trust requests")
	}

	if err := os.WriteFile(p, []byte("{ corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := TrustKnownHost("sftp", "h", 22, "ssh-rsa", "SHA256:X"); !errors.Is(err, ErrKnownHostsCorrupt) {
		t.Fatalf("corrupt store must be reported, got %v", err)
	}
	if got := readFileOrEmpty(t, p); string(got) != "{ corrupt" {
		t.Fatal("corrupt store overwritten by trust")
	}
}
