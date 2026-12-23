package cloudrelay

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/gdrive"
	"golang.org/x/oauth2"
)

func certToPEM(t *testing.T, cert *x509.Certificate) string {
	t.Helper()
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))
}

func wrapBase64(s string, width int) string {
	b64 := base64.StdEncoding.EncodeToString([]byte(s))
	var out strings.Builder
	for i := 0; i < len(b64); i += width {
		end := i + width
		if end > len(b64) {
			end = len(b64)
		}
		out.WriteString(b64[i:end])
		out.WriteByte('\n')
	}
	return out.String()
}

func TestParseCACertPEM_RawAndWrappedBase64(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()

	pemStr := certToPEM(t, srv.Certificate())
	gotRaw, err := ParseCACertPEM(pemStr)
	if err != nil || len(gotRaw) == 0 {
		t.Fatalf("ParseCACertPEM(raw) failed: %v", err)
	}

	wrapped := wrapBase64(pemStr, 40)
	gotB64, err := ParseCACertPEM(wrapped)
	if err != nil || len(gotB64) == 0 {
		t.Fatalf("ParseCACertPEM(wrapped base64) failed: %v", err)
	}

	if _, err := ParseCACertPEM("not-a-cert"); err == nil {
		t.Fatal("expected error for invalid CA string")
	}
}

func TestRcloneDaemonProvider_TLSPinningAndAuth(t *testing.T) {
	const wantUser = "rcadmin"
	const wantPass = "s3cr3t!"

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != wantUser || p != wantPass {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "unauthorized", "status": 401})
			return
		}
		if r.URL.Path == "/core/version" {
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "v1.68.2"})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	caB64 := wrapBase64(certToPEM(t, srv.Certificate()), 50)

	// 1. Valid pinned CA + valid auth -> OK
	p, err := NewRcloneDaemonProvider(RcloneDaemonOptions{
		EndpointURL: srv.URL,
		Username:    wantUser,
		Password:    wantPass,
		CACertRaw:   caB64,
	})
	if err != nil {
		t.Fatal(err)
	}
	hc, err := p.HealthCheck(context.Background())
	if err != nil {
		t.Fatalf("HealthCheck failed: %v", err)
	}
	if !hc.OK || hc.Version != "v1.68.2" {
		t.Errorf("unexpected health check result: %+v", hc)
	}

	// 2. Wrong CA (no pinning for self-signed server cert) -> TLS failure
	pBadTLS, err := NewRcloneDaemonProvider(RcloneDaemonOptions{
		EndpointURL: srv.URL,
		Username:    wantUser,
		Password:    wantPass,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pBadTLS.HealthCheck(context.Background()); err == nil {
		t.Fatal("expected TLS verification failure without pinned CA")
	}

	// 3. Wrong password -> 401 error
	pBadAuth, err := NewRcloneDaemonProvider(RcloneDaemonOptions{
		EndpointURL: srv.URL,
		Username:    wantUser,
		Password:    "wrong",
		CACertRaw:   caB64,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pBadAuth.HealthCheck(context.Background()); err == nil {
		t.Fatal("expected auth failure for wrong password")
	}
}

func TestRcloneDaemonProvider_CopyFileProgressAndObscureCache(t *testing.T) {
	var (
		obscureCalls atomic.Int32
		statusCalls  atomic.Int32
		statsDelCall atomic.Int32
		mu           sync.Mutex
		capturedSrc  map[string]any
		capturedGrp  string
	)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/core/obscure":
			obscureCalls.Add(1)
			clear, _ := body["clear"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{"obscured": "OBS_" + clear})
		case "/operations/copyfile":
			mu.Lock()
			capturedSrc, _ = body["srcFs"].(map[string]any)
			capturedGrp, _ = body["_group"].(string)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"jobid": 42})
		case "/core/stats":
			n := statusCalls.Load()
			bytes := int64(500)
			if n >= 1 {
				bytes = 1000
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"bytes":      bytes,
				"transfers":  1,
				"totalBytes": 1000,
				"speed":      512.0,
			})
		case "/job/status":
			n := statusCalls.Add(1)
			if n < 2 {
				_ = json.NewEncoder(w).Encode(map[string]any{"finished": false, "success": false})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"finished": true, "success": true, "error": ""})
		case "/core/stats-delete":
			statsDelCall.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p, err := NewRcloneDaemonProvider(RcloneDaemonOptions{
		EndpointURL:  srv.URL,
		CACertRaw:    certToPEM(t, srv.Certificate()),
		PollInterval: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	ftpSpec, err := BuildFTPSpec(config.RemoteServerProfile{
		Host:     "ftp.example.com",
		Port:     21,
		Username: "alice",
		Password: "ftp-password",
		Protocol: "ftp",
	}, "/dir/video.mp4", false)
	if err != nil {
		t.Fatal(err)
	}
	driveSpec, err := BuildGDriveSpec(&gdrive.RelayOAuthCredentials{
		ClientID:     "cid",
		ClientSecret: "csec",
		Token: &oauth2.Token{
			AccessToken:  "at",
			RefreshToken: "rt",
			TokenType:    "Bearer",
			Expiry:       time.Now().Add(time.Hour),
		},
	}, "folder123", "video.mp4", false)
	if err != nil {
		t.Fatal(err)
	}

	var seenBytes []int64
	req := CopyFileRequest{
		JobID:        "job-1",
		TaskID:       "task-1",
		Src:          ftpSpec,
		Dst:          driveSpec,
		ExpectedSize: 1000,
	}
	res, err := p.CopyFile(context.Background(), req, func(pr TransferProgress) {
		seenBytes = append(seenBytes, pr.Bytes)
	})
	if err != nil {
		t.Fatalf("CopyFile failed: %v", err)
	}
	if res.RemoteJobID != 42 || res.BytesTransferred != 1000 {
		t.Errorf("unexpected result: %+v", res)
	}
	if len(seenBytes) == 0 || seenBytes[len(seenBytes)-1] != 1000 {
		t.Errorf("expected progress reaching 1000, got %v", seenBytes)
	}
	if statsDelCall.Load() != 1 {
		t.Errorf("expected stats-delete called once, got %d", statsDelCall.Load())
	}
	mu.Lock()
	if capturedSrc["pass"] != "OBS_ftp-password" {
		t.Errorf("expected obscured pass in srcFs, got %v", capturedSrc["pass"])
	}
	if capturedGrp == "" {
		t.Errorf("expected non-empty _group")
	}
	mu.Unlock()

	// Second call with same plaintext password should hit obscure cache
	if _, err := p.CopyFile(context.Background(), req, nil); err != nil {
		t.Fatalf("second CopyFile failed: %v", err)
	}
	if obscureCalls.Load() != 1 {
		t.Errorf("expected obscure cache hit (1 call), got %d", obscureCalls.Load())
	}
}

func TestRcloneDaemonProvider_CancelCallsJobStop(t *testing.T) {
	var stoppedJobID atomic.Int64
	// Cancel only once the job is being watched: a wall-clock deadline could
	// expire during the start call, which is the lost-start-reply path.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/operations/copyfile":
			_ = json.NewEncoder(w).Encode(map[string]any{"jobid": 77})
		case "/core/stats":
			_ = json.NewEncoder(w).Encode(map[string]any{"bytes": 100, "totalBytes": 1000})
		case "/job/status":
			cancel()
			_ = json.NewEncoder(w).Encode(map[string]any{"finished": stoppedJobID.Load() != 0})
		case "/job/stop":
			if id, ok := body["jobid"].(float64); ok {
				stoppedJobID.Store(int64(id))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case "/core/stats-delete":
			_ = json.NewEncoder(w).Encode(map[string]any{})
		}
	}))
	defer srv.Close()

	p, err := NewRcloneDaemonProvider(RcloneDaemonOptions{
		EndpointURL:  srv.URL,
		CACertRaw:    certToPEM(t, srv.Certificate()),
		PollInterval: 15 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = p.CopyFile(ctx, CopyFileRequest{
		JobID: "cancel-job",
		TaskID: "t1",
		Src: RemoteSpec{Type: "ftp", Params: map[string]any{"type": "ftp"}, RemotePath: "a"},
		Dst: RemoteSpec{Type: "drive", Params: map[string]any{"type": "drive"}, RemotePath: "b"},
	}, nil)
	if err == nil {
		t.Fatal("expected cancellation error")
	}
	if stoppedJobID.Load() != 77 {
		t.Errorf("expected /job/stop for jobid 77, got %d", stoppedJobID.Load())
	}
}

func TestAdapters_FTPSAndSFTPAndCloudRunStub(t *testing.T) {
	// FTPS without self-signed
	ftpsStrict, err := BuildFTPSpec(config.RemoteServerProfile{
		Host: "ftps.example.com", Port: 990, Protocol: "ftps", TLS: true, Username: "u", Password: "p",
	}, "/a/b.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	if ftpsStrict.Params["tls"] != "true" {
		t.Errorf("expected tls=true, got %v", ftpsStrict.Params["tls"])
	}
	if _, exists := ftpsStrict.Params["no_check_certificate"]; exists {
		t.Errorf("did not expect no_check_certificate when allowSelfSigned=false")
	}

	// FTPS with self-signed allowed
	ftpsSelf, err := BuildFTPSpec(config.RemoteServerProfile{
		Host: "ftps.example.com", Port: 990, Protocol: "ftps", TLS: true, Username: "u", Password: "p",
	}, "/a/b.txt", true)
	if err != nil {
		t.Fatal(err)
	}
	if ftpsSelf.Params["no_check_certificate"] != "true" {
		t.Errorf("expected no_check_certificate=true when allowSelfSigned=true")
	}

	// SFTP with key file
	keyFile := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyFile, []byte("FAKE-KEY-PEM"), 0600); err != nil {
		t.Fatal(err)
	}
	sftpSpec, err := BuildSFTPSpec(config.RemoteServerProfile{
		Host: "sftp.example.com", Port: 2222, Protocol: "sftp", Username: "bob", KeyPath: keyFile,
	}, "\\nested\\doc.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if sftpSpec.Params["key_pem"] != "FAKE-KEY-PEM" || sftpSpec.RemotePath != "nested/doc.pdf" {
		t.Errorf("unexpected SFTP spec: %+v", sftpSpec)
	}

	// Adapter registry
	if len(RegisteredAdapterKinds()) < 3 {
		t.Errorf("expected at least 3 registered adapters, got %v", RegisteredAdapterKinds())
	}

	// CloudRun stub via factory
	prov, err := NewProvider(&config.CloudRelayConfig{Provider: config.CloudRelayProviderCloudRunJobs})
	if err != nil {
		t.Fatal(err)
	}
	if prov.Name() != config.CloudRelayProviderCloudRunJobs {
		t.Errorf("unexpected provider name: %s", prov.Name())
	}
	if _, err := prov.HealthCheck(context.Background()); err == nil {
		t.Fatal("expected CloudRunJobProvider stub to return error")
	}
}

func TestBuildFTPSpec_AnonymousPasswordDefaults(t *testing.T) {
	cases := []struct {
		name     string
		username string
		password string
		wantUser string
		wantPass string
	}{
		{name: "empty user and pass", username: "", password: "", wantUser: "anonymous", wantPass: "anonymous"},
		{name: "whitespace user and empty pass", username: "   ", password: "", wantUser: "anonymous", wantPass: "anonymous"},
		{name: "explicit anonymous user empty pass", username: "anonymous", password: "", wantUser: "anonymous", wantPass: "anonymous"},
		{name: "explicit ANONYMOUS uppercase empty pass", username: "ANONYMOUS", password: "", wantUser: "ANONYMOUS", wantPass: "anonymous"},
		{name: "explicit ftp user empty pass", username: "ftp", password: "", wantUser: "ftp", wantPass: "anonymous"},
		{name: "anonymous with custom pass kept", username: "anonymous", password: "guest@example.com", wantUser: "anonymous", wantPass: "guest@example.com"},
		{name: "regular user empty pass unchanged", username: "alice", password: "", wantUser: "alice", wantPass: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := BuildFTPSpec(config.RemoteServerProfile{
				Host: "ftp.example.com", Port: 21, Protocol: "ftp", Username: tc.username, Password: tc.password,
			}, "/pub/file.rar", false)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := spec.Params["user"]; got != tc.wantUser {
				t.Errorf("user = %q, want %q", got, tc.wantUser)
			}
			if got := spec.PlainSecrets["pass"]; got != tc.wantPass {
				t.Errorf("pass = %q, want %q", got, tc.wantPass)
			}
		})
	}
}
