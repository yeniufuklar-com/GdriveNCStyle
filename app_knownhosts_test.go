package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/ncommander"
)

const seededKnownHosts = `{
  "version": 1,
  "hosts": {
    "sftp|srv.example:2222": {"algorithm": "ssh-ed25519", "fingerprint": "SHA256:OLDSSH", "first_seen": "2026-01-02T03:04:05Z"},
    "ftps|srv.example:2222": {"algorithm": "x509", "fingerprint": "SHA256:OLDTLS", "first_seen": "2026-01-02T03:04:05Z"},
    "sftp|other.example:22": {"algorithm": "ssh-rsa", "fingerprint": "SHA256:OTHER", "first_seen": "2026-01-02T03:04:05Z"}
  }
}`

var knownHostsTestProfiles = []config.RemoteServerProfile{
	{ID: "p_sftp", Name: "sftp", Protocol: "sftp", Host: "SRV.example", Port: 2222},
	{ID: "p_ftps", Name: "ftps", Protocol: "ftp", TLS: true, Host: "srv.example", Port: 2222},
	{ID: "p_plain", Name: "plain", Protocol: "ftp", Host: "srv.example", Port: 2222},
	{ID: "p_new", Name: "new", Protocol: "sftp", Host: "new.example"},
}

// knownHostsTestApp returns an isolated App whose known_hosts store lives in
// a temp dir (never the real one next to the executable) and whose remote
// profiles come from memory.
func knownHostsTestApp(t *testing.T, seed string) (*App, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "known_hosts.json")
	t.Cleanup(ncommander.SetKnownHostsPath(p))
	if seed != "" {
		if err := os.WriteFile(p, []byte(seed), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a := isolateApp(t, NewApp())
	a.loadRemoteProfiles = func() ([]config.RemoteServerProfile, error) {
		return append([]config.RemoteServerProfile(nil), knownHostsTestProfiles...), nil
	}
	return a, p
}

func TestNCGetKnownHost(t *testing.T) {
	a, _ := knownHostsTestApp(t, seededKnownHosts)

	info, err := a.NCGetKnownHost("p_sftp")
	if err != nil || info == nil {
		t.Fatalf("NCGetKnownHost(p_sftp) = %+v, %v", info, err)
	}
	if info.Protocol != "sftp" || info.HostPort != "srv.example:2222" || info.Algorithm != "ssh-ed25519" || info.Fingerprint != "SHA256:OLDSSH" || info.FirstSeen == "" {
		t.Fatalf("unexpected sftp record: %+v", info)
	}

	info, err = a.NCGetKnownHost("p_ftps")
	if err != nil || info == nil || info.Protocol != "ftps" || info.Algorithm != "x509" || info.Fingerprint != "SHA256:OLDTLS" {
		t.Fatalf("NCGetKnownHost(p_ftps) = %+v, %v", info, err)
	}

	for _, id := range []string{"p_plain", "p_new"} {
		if info, err := a.NCGetKnownHost(id); err != nil || info != nil {
			t.Fatalf("NCGetKnownHost(%s) = %+v, %v; want nil, nil", id, info, err)
		}
	}

	if _, err := a.NCGetKnownHost("missing"); err == nil {
		t.Fatal("unknown profile must be an error")
	}

	a.loadRemoteProfiles = func() ([]config.RemoteServerProfile, error) { return nil, errors.New("disk read error") }
	if _, err := a.NCGetKnownHost("p_sftp"); err == nil {
		t.Fatal("profile load failure must be reported")
	}
}

func TestNCForgetKnownHost_RemovesOnlyThatRecord(t *testing.T) {
	a, p := knownHostsTestApp(t, seededKnownHosts)

	if err := a.NCForgetKnownHost("p_sftp"); err != nil {
		t.Fatalf("NCForgetKnownHost: %v", err)
	}
	if info, err := a.NCGetKnownHost("p_sftp"); err != nil || info != nil {
		t.Fatalf("record still present: %+v, %v", info, err)
	}

	var f struct {
		Hosts map[string]json.RawMessage `json:"hosts"`
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.Hosts["ftps|srv.example:2222"]; !ok {
		t.Fatal("ftps record on the same host:port must be kept")
	}
	if _, ok := f.Hosts["sftp|other.example:22"]; !ok {
		t.Fatal("unrelated record must be kept")
	}
	if len(f.Hosts) != 2 {
		t.Fatalf("expected 2 records left, got %d", len(f.Hosts))
	}

	// Forgetting again / a profile without record / plain FTP is not an error.
	for _, id := range []string{"p_sftp", "p_new", "p_plain"} {
		if err := a.NCForgetKnownHost(id); err != nil {
			t.Fatalf("NCForgetKnownHost(%s): %v", id, err)
		}
	}
}

func TestNCForgetKnownHost_ErrorsLeaveStoreUntouched(t *testing.T) {
	a, p := knownHostsTestApp(t, seededKnownHosts)
	if err := a.NCForgetKnownHost("missing"); err == nil {
		t.Fatal("unknown profile must be an error")
	}
	if b, _ := os.ReadFile(p); string(b) != seededKnownHosts {
		t.Fatal("store changed after a failed forget")
	}

	a2, p2 := knownHostsTestApp(t, "{ corrupt")
	err := a2.NCForgetKnownHost("p_sftp")
	if !errors.Is(err, ncommander.ErrKnownHostsCorrupt) {
		t.Fatalf("corrupt store must be reported, got %v", err)
	}
	if b, _ := os.ReadFile(p2); string(b) != "{ corrupt" {
		t.Fatal("corrupt store overwritten")
	}
}

// The registered source must be reset (not closed for good): after forgetting
// the next operation dials again, so it re-verifies the server identity.
func TestNCForgetKnownHost_ResetsRegisteredSourceAndKeepsItUsable(t *testing.T) {
	a, _ := knownHostsTestApp(t, seededKnownHosts)

	// A 127.0.0.1 port with nothing listening: dialing fails fast, offline.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	ftpsProfile := config.RemoteServerProfile{ID: "p_ftps", Name: "ftps", Protocol: "ftp", TLS: true, Host: "127.0.0.1", Port: port}
	a.loadRemoteProfiles = func() ([]config.RemoteServerProfile, error) {
		return []config.RemoteServerProfile{ftpsProfile}, nil
	}
	a.ncManager.RegisterRemoteProfile(ftpsProfile)

	if err := a.NCForgetKnownHost("p_ftps"); err != nil {
		t.Fatalf("NCForgetKnownHost: %v", err)
	}
	src, err := a.ncManager.GetSource("p_ftps")
	if err != nil {
		t.Fatalf("source must stay registered: %v", err)
	}
	_, err = src.List(context.Background(), "/")
	if err == nil {
		t.Fatal("expected a dial error against a closed port")
	}
	if strings.Contains(err.Error(), "havuzu kapatıldı") {
		t.Fatalf("source was closed for good instead of reset: %v", err)
	}
}

func TestNCTrustKnownHost_WritesShownIdentityOnly(t *testing.T) {
	a, p := knownHostsTestApp(t, seededKnownHosts)

	if err := a.NCTrustKnownHost("p_sftp", "ssh-rsa", "SHA256:NEWKEY+/="); err != nil {
		t.Fatalf("NCTrustKnownHost: %v", err)
	}
	info, err := a.NCGetKnownHost("p_sftp")
	if err != nil || info == nil || info.Algorithm != "ssh-rsa" || info.Fingerprint != "SHA256:NEWKEY+/=" {
		t.Fatalf("record not replaced with the trusted identity: %+v, %v", info, err)
	}
	if info, _ := a.NCGetKnownHost("p_ftps"); info == nil || info.Fingerprint != "SHA256:OLDTLS" {
		t.Fatalf("ftps record must be kept: %+v", info)
	}
	// A profile without a record gets one.
	if err := a.NCTrustKnownHost("p_new", "ssh-ed25519", "SHA256:abc"); err != nil {
		t.Fatal(err)
	}
	if info, _ := a.NCGetKnownHost("p_new"); info == nil || info.Fingerprint != "SHA256:abc" {
		t.Fatalf("new record missing: %+v", info)
	}

	before, _ := os.ReadFile(p)
	bad := []struct{ id, alg, fp string }{
		{"p_sftp", "", "SHA256:x"},
		{"p_sftp", "ssh-rsa", "x"},
		{"p_sftp", "ssh-rsa", "SHA256:"},
		{"p_sftp", "ssh rsa", "SHA256:x"},
		{"p_plain", "x509", "SHA256:x"},
		{"missing", "ssh-rsa", "SHA256:x"},
	}
	for _, b := range bad {
		if err := a.NCTrustKnownHost(b.id, b.alg, b.fp); err == nil {
			t.Errorf("NCTrustKnownHost(%q,%q,%q) must fail", b.id, b.alg, b.fp)
		}
	}
	if after, _ := os.ReadFile(p); string(after) != string(before) {
		t.Fatal("store changed by rejected trust requests")
	}
}

func TestNCTrustKnownHost_CorruptStoreUntouched(t *testing.T) {
	a, p := knownHostsTestApp(t, "{ corrupt")
	if err := a.NCTrustKnownHost("p_sftp", "ssh-rsa", "SHA256:x"); !errors.Is(err, ncommander.ErrKnownHostsCorrupt) {
		t.Fatalf("corrupt store must be reported, got %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "{ corrupt" {
		t.Fatal("corrupt store overwritten")
	}
}

func TestNCTrustKnownHost_ResetsRegisteredSourceAndKeepsItUsable(t *testing.T) {
	a, _ := knownHostsTestApp(t, seededKnownHosts)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	ftpsProfile := config.RemoteServerProfile{ID: "p_ftps", Name: "ftps", Protocol: "ftp", TLS: true, Host: "127.0.0.1", Port: port}
	a.loadRemoteProfiles = func() ([]config.RemoteServerProfile, error) {
		return []config.RemoteServerProfile{ftpsProfile}, nil
	}
	a.ncManager.RegisterRemoteProfile(ftpsProfile)

	if err := a.NCTrustKnownHost("p_ftps", "x509", "SHA256:abc"); err != nil {
		t.Fatalf("NCTrustKnownHost: %v", err)
	}
	src, err := a.ncManager.GetSource("p_ftps")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.List(context.Background(), "/"); err == nil || strings.Contains(err.Error(), "havuzu kapatıldı") {
		t.Fatalf("source must be reset (dial error expected), got %v", err)
	}
}
