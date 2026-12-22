package main

import (
	"bytes"
	"log"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/relayserver"
)

func TestValidateExposure(t *testing.T) {
	cases := []struct {
		name    string
		cfg     relayserver.Config
		wantErr bool
	}{
		{"wildcard without credential", relayserver.Config{ListenAddr: "0.0.0.0:8443"}, true},
		{"empty host", relayserver.Config{ListenAddr: ":8080"}, true},
		{"IPv6 wildcard", relayserver.Config{ListenAddr: "[::]:8443"}, true},
		{"LAN address", relayserver.Config{ListenAddr: "192.168.1.10:8443"}, true},
		{"host name", relayserver.Config{ListenAddr: "relay.example.com:8443"}, true},
		{"localhost look-alike", relayserver.Config{ListenAddr: "localhost.example.com:8443"}, true},
		{"IPv4 loopback", relayserver.Config{ListenAddr: "127.0.0.1:8443"}, false},
		{"IPv4 loopback block", relayserver.Config{ListenAddr: "127.5.6.7:8443"}, false},
		{"IPv6 loopback", relayserver.Config{ListenAddr: "[::1]:8443"}, false},
		{"localhost", relayserver.Config{ListenAddr: "localhost:8443"}, false},
		{"password", relayserver.Config{ListenAddr: "0.0.0.0:8443", APIUsername: "relay", APIPassword: "test-pass"}, false},
		{"bearer token", relayserver.Config{ListenAddr: "0.0.0.0:8443", APIToken: "test-token"}, false},
		{"password only", relayserver.Config{ListenAddr: "0.0.0.0:8443", APIPassword: "test-pass"}, false},
		{"user without password", relayserver.Config{ListenAddr: "0.0.0.0:8443", APIUsername: "relay"}, true},
		{"user without password beside token", relayserver.Config{ListenAddr: "0.0.0.0:8443", APIUsername: "relay", APIToken: "test-token"}, true},
		{"user without password on loopback", relayserver.Config{ListenAddr: "127.0.0.1:8443", APIUsername: "relay"}, false},
		{"blank token", relayserver.Config{ListenAddr: "0.0.0.0:8443", APIToken: "  "}, true},
		{"missing port", relayserver.Config{ListenAddr: "127.0.0.1"}, true},
		{"unparsable with credential", relayserver.Config{ListenAddr: "::1:8443:x", APIToken: "test-token"}, true},
	}
	for _, tc := range cases {
		err := validateExposure(tc.cfg)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: validateExposure(%q) err=%v, wantErr=%v", tc.name, tc.cfg.ListenAddr, err, tc.wantErr)
		}
	}
}

func TestValidateExposureNamesEmptyPassword(t *testing.T) {
	for _, token := range []string{"", "test-token"} {
		err := validateExposure(relayserver.Config{ListenAddr: "0.0.0.0:8443", APIUsername: "relay", APIToken: token})
		if err == nil || !strings.Contains(err.Error(), "RELAY_API_PASS boş") {
			t.Errorf("token=%q: message must say RELAY_API_PASS is empty, got %v", token, err)
		}
	}
}

func TestRunServerRefusesOpenListenerBeforeCreatingState(t *testing.T) {
	for _, key := range []string{"RELAY_API_USER", "RELAY_API_PASS", "RELAY_API_TOKEN", "RELAY_MASTER_KEY"} {
		t.Setenv(key, "")
	}
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)

	dir := t.TempDir()
	// The port is out of range so that nothing is ever bound.
	if code := runServer([]string{"--listen", "0.0.0.0:99999", "--data-dir", dir}); code == 0 {
		t.Fatal("expected non-zero exit")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("no database or key may be created, found %v", entries)
	}
	for _, want := range []string{"RELAY_API_USER", "RELAY_API_PASS", "RELAY_API_TOKEN", "RELAY_LISTEN"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("message must name %s: %q", want, buf.String())
		}
	}
}

func TestExposureWarning(t *testing.T) {
	if exposureWarning(relayserver.Config{ListenAddr: "0.0.0.0:8443"}) == "" {
		t.Error("public listener without TLS must warn")
	}
	if exposureWarning(relayserver.Config{ListenAddr: "0.0.0.0:8443", TLSCertFile: "c"}) == "" {
		t.Error("certificate without key is not TLS and must warn")
	}
	if got := exposureWarning(relayserver.Config{ListenAddr: "0.0.0.0:8443", TLSCertFile: "c", TLSKeyFile: "k"}); got != "" {
		t.Errorf("TLS listener must not warn: %q", got)
	}
	if got := exposureWarning(relayserver.Config{ListenAddr: "127.0.0.1:8443"}); got != "" {
		t.Errorf("loopback listener must not warn: %q", got)
	}
}

func TestNewHTTPServerTimeouts(t *testing.T) {
	srv := newHTTPServer(relayserver.Config{ListenAddr: "127.0.0.1:8443"}, http.NotFoundHandler())
	if srv.IdleTimeout != 120*time.Second || srv.ReadHeaderTimeout != 15*time.Second {
		t.Fatalf("IdleTimeout=%v ReadHeaderTimeout=%v", srv.IdleTimeout, srv.ReadHeaderTimeout)
	}
	if srv.WriteTimeout != 0 || srv.ReadTimeout != 0 {
		t.Fatalf("global read/write timeouts would cut SSE: read=%v write=%v", srv.ReadTimeout, srv.WriteTimeout)
	}
}
