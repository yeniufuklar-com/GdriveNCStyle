package ncommander

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"golang.org/x/crypto/ssh"
)

// ---------------------------------------------------------
// Mock cloudflaredProcess for F6 offline tests
// ---------------------------------------------------------

type mockCloudflaredProcess struct {
	mu            sync.Mutex
	ctx           context.Context
	binPath       string
	args          []string
	pr            *io.PipeReader
	pw            *io.PipeWriter
	started       atomic.Bool
	killed        atomic.Bool
	waited        atomic.Bool
	waitErr       error
	exitCh        chan struct{}
	exitOnce      sync.Once
	startedCh     chan struct{}
	startedOnce   sync.Once
	killWaitDelay time.Duration
}

func newMockCloudflaredProcess(ctx context.Context, binPath string, args []string) *mockCloudflaredProcess {
	pr, pw := io.Pipe()
	return &mockCloudflaredProcess{
		ctx:     ctx,
		binPath: binPath,
		args:    append([]string(nil), args...),
		pr:      pr,
		pw:      pw,
		exitCh:  make(chan struct{}),
	}
}

func (m *mockCloudflaredProcess) StderrPipe() (io.ReadCloser, error) {
	return m.pr, nil
}

func (m *mockCloudflaredProcess) Start() error {
	m.started.Store(true)
	if m.startedCh != nil {
		m.startedOnce.Do(func() { close(m.startedCh) })
	}
	return nil
}

func (m *mockCloudflaredProcess) finish(err error) {
	m.exitOnce.Do(func() {
		m.mu.Lock()
		m.waitErr = err
		m.mu.Unlock()
		_ = m.pw.Close()
		close(m.exitCh)
	})
}

func (m *mockCloudflaredProcess) Wait() error {
	<-m.exitCh
	m.waited.Store(true)
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.waitErr
}

func (m *mockCloudflaredProcess) Kill() error {
	m.killed.Store(true)
	if m.killWaitDelay > 0 {
		time.AfterFunc(m.killWaitDelay, func() {
			m.finish(errors.New("killed"))
		})
		return nil
	}
	m.finish(errors.New("killed"))
	return nil
}

// ---------------------------------------------------------
// F6: CloudflareNamedTunnelProvider & CloudflareTunnelProvider Tests
// ---------------------------------------------------------

func TestCloudflareNamedTunnelProvider_ArgsLifecycleAndDraining(t *testing.T) {
	t.Parallel()

	// 1. Empty token is unavailable
	emptyProv := NewCloudflareNamedTunnelProvider("", "http")
	emptyProv.cmdFactory = func(ctx context.Context, bin string, args ...string) cloudflaredProcess {
		return newMockCloudflaredProcess(ctx, bin, args)
	}
	if emptyProv.IsAvailable() {
		t.Fatal("expected IsAvailable=false for empty token")
	}

	// 2. HTTPS scheme adds --no-tls-verify and returns normalized PublicHost URL
	type launchedProc struct {
		proc    *mockCloudflaredProcess
		procCtx context.Context
	}
	launchedCh := make(chan launchedProc, 1)
	prov := NewCloudflareNamedTunnelProvider("tok-secret-123", "https").WithPublicHost("share.example.com/")
	prov.cmdFactory = func(ctx context.Context, bin string, args ...string) cloudflaredProcess {
		p := newMockCloudflaredProcess(ctx, bin, args)
		launchedCh <- launchedProc{proc: p, procCtx: ctx}
		return p
	}
	if !prov.IsAvailable() {
		t.Fatal("expected IsAvailable=true with token + cmdFactory")
	}
	if prov.Name() != "cloudflare_named_tunnel" {
		t.Fatalf("unexpected Name() = %q", prov.Name())
	}

	startCtx, cancelStart := context.WithTimeout(context.Background(), 2*time.Second)
	errCh := make(chan error, 1)
	urlCh := make(chan string, 1)
	go func() {
		u, err := prov.Start(startCtx, 8443)
		if err != nil {
			errCh <- err
			return
		}
		urlCh <- u
	}()

	var launched launchedProc
	select {
	case launched = <-launchedCh:
	case <-time.After(1 * time.Second):
		t.Fatal("mock process was not created")
	}
	proc := launched.proc
	capturedProcCtx := launched.procCtx

	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if proc.started.Load() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !proc.started.Load() {
		t.Fatal("mock process was not started")
	}

	wantArgs := []string{"tunnel", "--no-autoupdate", "--no-tls-verify", "run", "--token", "tok-secret-123"}
	if strings.Join(proc.args, " ") != strings.Join(wantArgs, " ") {
		t.Fatalf("got args %v, want %v", proc.args, wantArgs)
	}

	// Emit readiness line + extra chatter
	_, _ = fmt.Fprintln(proc.pw, "2026-11-17 INF Starting tunnel")
	_, _ = fmt.Fprintln(proc.pw, "2026-11-17 INF Registered tunnel connection connIndex=0")

	var gotURL string
	select {
	case gotURL = <-urlCh:
	case err := <-errCh:
		t.Fatalf("Start failed: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for Start")
	}
	if gotURL != "https://share.example.com" {
		t.Fatalf("got URL %q, want %q", gotURL, "https://share.example.com")
	}

	// CRITICAL LIFECYCLE CHECK: canceling caller's startCtx must NOT kill procCtx!
	cancelStart()
	time.Sleep(20 * time.Millisecond)
	if capturedProcCtx.Err() != nil {
		t.Fatalf("canceling CreateShare startCtx unexpectedly canceled procCtx: %v", capturedProcCtx.Err())
	}

	// Continuous stderr draining: writing many lines after Start must not block
	drainDone := make(chan struct{})
	go func() {
		for i := 0; i < 200; i++ {
			_, _ = fmt.Fprintf(proc.pw, "2026-11-17 DBG heartbeat log line %d\n", i)
		}
		close(drainDone)
	}()
	select {
	case <-drainDone:
	case <-time.After(1 * time.Second):
		t.Fatal("stderr writer blocked; stderr is not being drained continuously")
	}

	// Stop() must cancel procCtx, kill, and wait
	if err := prov.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if capturedProcCtx.Err() == nil {
		t.Errorf("expected procCtx to be canceled on Stop()")
	}
	if !proc.killed.Load() || !proc.waited.Load() {
		t.Errorf("expected Stop() to kill (%v) and wait (%v)", proc.killed.Load(), proc.waited.Load())
	}
}

func TestCloudflareNamedTunnelProvider_HTTPArgsAndBadTokenExit(t *testing.T) {
	t.Parallel()

	procCh := make(chan *mockCloudflaredProcess, 1)
	prov := NewCloudflareNamedTunnelProvider("bad-tok", "http")
	prov.cmdFactory = func(ctx context.Context, bin string, args ...string) cloudflaredProcess {
		p := newMockCloudflaredProcess(ctx, bin, args)
		procCh <- p
		return p
	}

	errCh := make(chan error, 1)
	go func() {
		_, err := prov.Start(context.Background(), 9000)
		errCh <- err
	}()

	var proc *mockCloudflaredProcess
	select {
	case proc = <-procCh:
	case <-time.After(1 * time.Second):
		t.Fatal("mock process was not created")
	}
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if proc.started.Load() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	wantArgs := []string{"tunnel", "--no-autoupdate", "run", "--token", "bad-tok"}
	if strings.Join(proc.args, " ") != strings.Join(wantArgs, " ") {
		t.Fatalf("got args %v, want %v", proc.args, wantArgs)
	}

	// Simulate immediate non-zero exit due to bad token
	_, _ = fmt.Fprintln(proc.pw, "ERR invalid tunnel token")
	proc.finish(errors.New("exit status 1"))

	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("expected error when named tunnel exits before ready")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for failed Start")
	}
}

func TestCloudflareTunnelProvider_QuickTunnelSchemeAndContextLifetime(t *testing.T) {
	// Non-parallel because it temporarily overrides appdir
	tmpDir := t.TempDir()
	restoreAppdir := appdir.Override(tmpDir)
	t.Cleanup(restoreAppdir)

	origLookPath := lookPathFunc
	lookPathFunc = func(string) (string, error) { return "", errors.New("not on PATH") }
	t.Cleanup(func() { lookPathFunc = origLookPath })

	binDir := appdir.Path("bin")
	_ = os.MkdirAll(binDir, 0o755)
	fakeBin := filepath.Join(binDir, cloudflaredBinName())
	if err := os.WriteFile(fakeBin, []byte("fake"), 0o755); err != nil {
		t.Fatalf("write fakeBin: %v", err)
	}

	type launchedProc struct {
		proc    *mockCloudflaredProcess
		procCtx context.Context
	}
	launchedCh := make(chan launchedProc, 1)
	prov := NewCloudflareTunnelProviderWithScheme("https")
	if prov.binPath != fakeBin {
		t.Fatalf("expected ResolveCloudflaredBinary to pick %q, got %q", fakeBin, prov.binPath)
	}
	prov.cmdFactory = func(ctx context.Context, bin string, args ...string) cloudflaredProcess {
		p := newMockCloudflaredProcess(ctx, bin, args)
		launchedCh <- launchedProc{proc: p, procCtx: ctx}
		return p
	}

	startCtx, cancelStart := context.WithTimeout(context.Background(), 2*time.Second)
	urlCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		u, err := prov.Start(startCtx, 41234)
		if err != nil {
			errCh <- err
			return
		}
		urlCh <- u
	}()

	var launched launchedProc
	select {
	case launched = <-launchedCh:
	case <-time.After(1 * time.Second):
		t.Fatal("mock process was not created")
	}
	proc := launched.proc
	capturedProcCtx := launched.procCtx

	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if proc.started.Load() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	wantArgs := []string{"tunnel", "--url", "https://127.0.0.1:41234", "--no-autoupdate", "--no-tls-verify"}
	if strings.Join(proc.args, " ") != strings.Join(wantArgs, " ") {
		t.Fatalf("got args %v, want %v", proc.args, wantArgs)
	}
	if runtime.GOOS != "windows" && proc.binPath != fakeBin {
		t.Errorf("got binPath %q, want %q", proc.binPath, fakeBin)
	}

	_, _ = fmt.Fprintln(proc.pw, "2026-11-17 INF | https://quick-mock-test.trycloudflare.com")
	var gotURL string
	select {
	case gotURL = <-urlCh:
	case err := <-errCh:
		t.Fatalf("Start failed: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for Quick Tunnel URL")
	}
	if gotURL != "https://quick-mock-test.trycloudflare.com" {
		t.Fatalf("got URL %q", gotURL)
	}

	// Canceling caller's CreateShare ctx must NOT kill cloudflared
	cancelStart()
	time.Sleep(20 * time.Millisecond)
	if capturedProcCtx.Err() != nil {
		t.Fatalf("caller ctx cancel killed Quick Tunnel procCtx: %v", capturedProcCtx.Err())
	}

	if err := prov.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if !proc.killed.Load() || !proc.waited.Load() {
		t.Errorf("expected Quick Tunnel Stop() to kill and wait")
	}
}

// ---------------------------------------------------------
// F7: SSHTunnelProvider Ed25519 Auth, Lock-Free Abort & TLS Proxy Tests
// ---------------------------------------------------------

func startMockSSHTunnelServer(t *testing.T, emitBanner string, onAuth func(ssh.ConnMetadata, ssh.PublicKey)) (addr string, forwardDial func(target string) (net.Conn, error), closeFn func()) {
	t.Helper()

	hostKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate host key: %v", err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		t.Fatalf("host signer: %v", err)
	}

	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if onAuth != nil {
				onAuth(conn, key)
			}
			return &ssh.Permissions{}, nil
		},
	}
	cfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ssh mock: %v", err)
	}

	var mu sync.Mutex
	var serverConn *ssh.ServerConn
	var fwdHost string
	var fwdPort uint32

	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
		if err != nil {
			_ = c.Close()
			return
		}
		mu.Lock()
		serverConn = sc
		mu.Unlock()

		// Handle global tcpip-forward requests
		go func() {
			for req := range reqs {
				if req.Type == "tcpip-forward" {
					// Parse string host + uint32 port
					if len(req.Payload) >= 8 {
						hostLen := int(binary.BigEndian.Uint32(req.Payload[:4]))
						if 4+hostLen+4 <= len(req.Payload) {
							mu.Lock()
							fwdHost = string(req.Payload[4 : 4+hostLen])
							fwdPort = binary.BigEndian.Uint32(req.Payload[4+hostLen : 8+hostLen])
							mu.Unlock()
						}
					}
					if req.WantReply {
						// Return uint32 bound port 80
						var resp [4]byte
						binary.BigEndian.PutUint32(resp[:], 80)
						_ = req.Reply(true, resp[:])
					}
					continue
				}
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
			}
		}()

		// Handle session channels
		for newChan := range chans {
			if newChan.ChannelType() != "session" {
				_ = newChan.Reject(ssh.UnknownChannelType, "unknown")
				continue
			}
			ch, sReqs, err := newChan.Accept()
			if err != nil {
				continue
			}
			go func() {
				defer ch.Close()
				for sReq := range sReqs {
					switch sReq.Type {
					case "pty-req":
						if sReq.WantReply {
							_ = sReq.Reply(true, nil)
						}
					case "shell":
						if sReq.WantReply {
							_ = sReq.Reply(true, nil)
						}
						if emitBanner != "" {
							_, _ = io.WriteString(ch, emitBanner+"\n")
						}
					default:
						if sReq.WantReply {
							_ = sReq.Reply(false, nil)
						}
					}
				}
			}()
		}
	}()

	forwardFn := func(originAddr string) (net.Conn, error) {
		mu.Lock()
		sc := serverConn
		host := fwdHost
		port := fwdPort
		mu.Unlock()
		if sc == nil {
			return nil, errors.New("no active ssh client connection")
		}
		if host == "" {
			host = "0.0.0.0"
		}
		if port == 0 {
			port = 80
		}
		// Build forwarded-tcpip payload: connected addr, connected port, origin addr, origin port
		var payload []byte
		appendStr := func(s string) {
			var b [4]byte
			binary.BigEndian.PutUint32(b[:], uint32(len(s)))
			payload = append(payload, b[:]...)
			payload = append(payload, s...)
		}
		appendU32 := func(v uint32) {
			var b [4]byte
			binary.BigEndian.PutUint32(b[:], v)
			payload = append(payload, b[:]...)
		}
		appendStr(host)
		appendU32(port)
		appendStr(originAddr)
		appendU32(12345)

		ch, reqs, err := sc.OpenChannel("forwarded-tcpip", payload)
		if err != nil {
			return nil, err
		}
		go ssh.DiscardRequests(reqs)
		return &sshChanNetConn{Channel: ch}, nil
	}

	closeFn = func() {
		_ = ln.Close()
		mu.Lock()
		if serverConn != nil {
			_ = serverConn.Close()
		}
		mu.Unlock()
	}

	return ln.Addr().String(), forwardFn, closeFn
}

type sshChanNetConn struct {
	ssh.Channel
}

func (s *sshChanNetConn) LocalAddr() net.Addr                { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80} }
func (s *sshChanNetConn) RemoteAddr() net.Addr               { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 12345} }
func (s *sshChanNetConn) SetDeadline(time.Time) error        { return nil }
func (s *sshChanNetConn) SetReadDeadline(time.Time) error    { return nil }
func (s *sshChanNetConn) SetWriteDeadline(time.Time) error   { return nil }

func TestSSHTunnelProvider_Ed25519AuthAndTLSForwarding(t *testing.T) {
	t.Parallel()

	// Local HTTPS target server with self-signed TLS cert
	localTLS := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("hello-over-ssh-tls-tunnel"))
	}))
	defer localTLS.Close()
	_, portStr, _ := net.SplitHostPort(strings.TrimPrefix(localTLS.URL, "https://"))
	var localPort int
	_, _ = fmt.Sscanf(portStr, "%d", &localPort)

	var seenUser string
	var seenKeyType string
	sshAddr, forwardDial, closeServer := startMockSSHTunnelServer(
		t,
		"Welcome to localhost.run\nhttps://ed25519-mock.localhost.run tunneled",
		func(conn ssh.ConnMetadata, key ssh.PublicKey) {
			seenUser = conn.User()
			seenKeyType = key.Type()
		},
	)
	defer closeServer()

	prov := NewSSHTunnelProviderWithScheme("https")
	prov.primaryHost = sshAddr
	prov.fallbackHost = ""
	prov.dialSSHFunc = func(network, addr string, config *ssh.ClientConfig) (*ssh.Client, error) {
		return ssh.Dial(network, addr, config)
	}

	u, err := prov.Start(context.Background(), localPort)
	if err != nil {
		t.Fatalf("SSHTunnelProvider.Start failed: %v", err)
	}
	if u != "https://ed25519-mock.localhost.run" {
		t.Fatalf("got tunnel URL %q, want %q", u, "https://ed25519-mock.localhost.run")
	}
	if seenUser != "nokey" {
		t.Errorf("expected SSH user 'nokey', got %q", seenUser)
	}
	if seenKeyType != ssh.KeyAlgoED25519 {
		t.Errorf("expected SSH auth key type %q, got %q", ssh.KeyAlgoED25519, seenKeyType)
	}

	// Proxy an HTTP request through the SSH forwarded channel to the local HTTPS server
	fwdConn, err := forwardDial("198.51.100.5")
	if err != nil {
		t.Fatalf("forwardDial failed: %v", err)
	}
	httpClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return fwdConn, nil
			},
		},
		Timeout: 2 * time.Second,
	}
	resp, err := httpClient.Get("http://ed25519-mock.localhost.run/test")
	if err != nil {
		t.Fatalf("proxied HTTP GET failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "hello-over-ssh-tls-tunnel" {
		t.Fatalf("unexpected proxied response: status=%d body=%q", resp.StatusCode, string(body))
	}

	if err := prov.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
}

func TestSSHTunnelProvider_HalfCloseHTTPAndHTTPS(t *testing.T) {
	cases := []struct {
		name   string
		scheme string
	}{
		{name: "http", scheme: "http"},
		{name: "https", scheme: "https"},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/plain")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("part1-"))
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				time.Sleep(15 * time.Millisecond)
				_, _ = w.Write([]byte("part2"))
			})

			var srv *httptest.Server
			if tc.scheme == "https" {
				srv = httptest.NewTLSServer(handler)
			} else {
				srv = httptest.NewServer(handler)
			}
			defer srv.Close()

			trimmed := strings.TrimPrefix(strings.TrimPrefix(srv.URL, "https://"), "http://")
			_, portStr, err := net.SplitHostPort(trimmed)
			if err != nil {
				t.Fatalf("SplitHostPort(%q): %v", srv.URL, err)
			}
			var localPort int
			_, _ = fmt.Sscanf(portStr, "%d", &localPort)

			sshAddr, forwardDial, closeServer := startMockSSHTunnelServer(
				t,
				"Welcome to localhost.run\nhttps://halfclose.localhost.run tunneled",
				nil,
			)
			defer closeServer()

			prov := NewSSHTunnelProviderWithScheme(tc.scheme)
			prov.primaryHost = sshAddr
			prov.fallbackHost = ""
			prov.dialSSHFunc = func(network, addr string, config *ssh.ClientConfig) (*ssh.Client, error) {
				return ssh.Dial(network, addr, config)
			}

			if _, err := prov.Start(context.Background(), localPort); err != nil {
				t.Fatalf("SSHTunnelProvider.Start failed: %v", err)
			}
			defer func() { _ = prov.Stop() }()

			fwdConn, err := forwardDial("198.51.100.10")
			if err != nil {
				t.Fatalf("forwardDial failed: %v", err)
			}
			defer fwdConn.Close()

			reqRaw := "GET /halfclose HTTP/1.0\r\nHost: halfclose.localhost.run\r\n\r\n"
			if _, err := io.WriteString(fwdConn, reqRaw); err != nil {
				t.Fatalf("write request failed: %v", err)
			}

			cw, ok := fwdConn.(interface{ CloseWrite() error })
			if !ok {
				t.Fatalf("fwdConn does not implement CloseWrite()")
			}
			if err := cw.CloseWrite(); err != nil {
				t.Fatalf("CloseWrite failed: %v", err)
			}

			type readResult struct {
				data []byte
				err  error
			}
			resCh := make(chan readResult, 1)
			go func() {
				b, rerr := io.ReadAll(fwdConn)
				resCh <- readResult{data: b, err: rerr}
			}()

			select {
			case res := <-resCh:
				if res.err != nil {
					t.Fatalf("io.ReadAll failed: %v", res.err)
				}
				respStr := string(res.data)
				if !strings.Contains(respStr, "200 OK") {
					t.Fatalf("expected 200 OK in response, got %q", respStr)
				}
				if !strings.HasSuffix(respStr, "part1-part2") {
					t.Fatalf("expected full body ending with part1-part2, got %q", respStr)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("timed out reading half-closed HTTP/1.0 response through SSH tunnel")
			}
		})
	}
}

func TestSSHTunnelProvider_StopUnblocksActiveProxy(t *testing.T) {
	t.Parallel()

	handlerEntered := make(chan struct{})
	reqCanceled := make(chan struct{})
	releaseHandler := make(chan struct{})
	var enterOnce sync.Once

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enterOnce.Do(func() {
			close(handlerEntered)
		})
		select {
		case <-r.Context().Done():
			close(reqCanceled)
		case <-releaseHandler:
		}
	}))
	defer func() {
		close(releaseHandler)
		srv.Close()
	}()

	_, portStr, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatalf("SplitHostPort(%q): %v", srv.URL, err)
	}
	var localPort int
	_, _ = fmt.Sscanf(portStr, "%d", &localPort)

	sshAddr, forwardDial, closeServer := startMockSSHTunnelServer(
		t,
		"Welcome to localhost.run\nhttps://hang.localhost.run tunneled",
		nil,
	)
	defer closeServer()

	prov := NewSSHTunnelProviderWithScheme("http")
	prov.primaryHost = sshAddr
	prov.fallbackHost = ""
	prov.dialSSHFunc = func(network, addr string, config *ssh.ClientConfig) (*ssh.Client, error) {
		return ssh.Dial(network, addr, config)
	}

	if _, err := prov.Start(context.Background(), localPort); err != nil {
		t.Fatalf("SSHTunnelProvider.Start failed: %v", err)
	}

	fwdConn, err := forwardDial("198.51.100.11")
	if err != nil {
		t.Fatalf("forwardDial failed: %v", err)
	}
	defer fwdConn.Close()

	if _, err := io.WriteString(fwdConn, "GET /hang HTTP/1.1\r\nHost: hang.localhost.run\r\n\r\n"); err != nil {
		t.Fatalf("write request failed: %v", err)
	}

	select {
	case <-handlerEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("handler never entered")
	}

	readDone := make(chan error, 1)
	go func() {
		_, rerr := io.ReadAll(fwdConn)
		readDone <- rerr
	}()

	stopDone := make(chan error, 1)
	go func() {
		stopDone <- prov.Stop()
	}()

	select {
	case err := <-stopDone:
		if err != nil {
			t.Fatalf("Stop() returned error: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Stop() hung with active proxied connection")
	}

	select {
	case <-readDone:
	case <-time.After(1 * time.Second):
		t.Fatal("fwdConn ReadAll did not unblock after Stop()")
	}

	select {
	case <-reqCanceled:
	case <-time.After(1 * time.Second):
		t.Fatal("local server request context was not canceled after Stop() closed proxy connection")
	}
}

func TestSSHTunnelProvider_ConcurrentStopDoesNotDeadlock(t *testing.T) {
	t.Parallel()

	prov := NewSSHTunnelProvider()
	dialEntered := make(chan struct{})
	releaseDial := make(chan struct{})

	prov.dialSSHFunc = func(network, addr string, config *ssh.ClientConfig) (*ssh.Client, error) {
		close(dialEntered)
		<-releaseDial
		return nil, errors.New("dial aborted")
	}

	startErrCh := make(chan error, 1)
	go func() {
		_, err := prov.Start(context.Background(), 12345)
		startErrCh <- err
	}()

	<-dialEntered

	// Stop() must return immediately without blocking on p.mu held by Start()
	stopDone := make(chan struct{})
	go func() {
		_ = prov.Stop()
		close(stopDone)
	}()

	select {
	case <-stopDone:
	case <-time.After(500 * time.Millisecond):
		close(releaseDial)
		t.Fatal("Stop() deadlocked waiting on Start() mutex")
	}

	close(releaseDial)
	select {
	case err := <-startErrCh:
		if err == nil {
			t.Fatal("expected Start() error after aborted dial")
		}
	case <-time.After(1 * time.Second):
		t.Fatal("Start() did not exit cleanly")
	}
}

// ---------------------------------------------------------
// TunnelManager Race & Local IP Classification Tests
// ---------------------------------------------------------

type slowMockProvider struct {
	name      string
	delay     time.Duration
	url       string
	stopped   atomic.Bool
	unblockCh chan struct{}
}

func (s *slowMockProvider) Name() string      { return s.name }
func (s *slowMockProvider) IsAvailable() bool { return true }
func (s *slowMockProvider) Start(ctx context.Context, _ int) (string, error) {
	if s.unblockCh != nil {
		<-s.unblockCh
	} else {
		time.Sleep(s.delay)
	}
	return s.url, nil
}
func (s *slowMockProvider) Stop() error {
	s.stopped.Store(true)
	return nil
}

func TestTunnelManager_AbandonedSlowProviderRaceAndStop(t *testing.T) {
	t.Parallel()

	mgr := NewTunnelManager(48000, "http")
	fast := NewMockTunnelProvider("fast", "https://fast.trycloudflare.com")
	unblockSlow := make(chan struct{})
	slow := &slowMockProvider{
		name:      "slow",
		url:       "https://slow.localhost.run",
		unblockCh: unblockSlow,
	}
	mgr.AddProvider(fast)
	mgr.AddProvider(slow)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	eps, err := mgr.Start(ctx)
	if err != nil {
		t.Fatalf("TunnelManager.Start failed: %v", err)
	}
	if len(eps) == 0 || eps[0] != "https://fast.trycloudflare.com" {
		t.Errorf("expected fast tunnel URL first, got %v", eps)
	}

	// Trigger slow provider completion AFTER Start() already returned on ctx.Done()
	close(unblockSlow)
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if slow.stopped.Load() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !slow.stopped.Load() {
		t.Errorf("expected late-completing abandoned provider to be stopped")
	}

	urls := mgr.GetTunnelURLs()
	if len(urls) != 1 || urls[0] != "https://fast.trycloudflare.com" {
		t.Errorf("unexpected GetTunnelURLs() = %v", urls)
	}

	if err := mgr.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
}

func TestClassifyLocalIP_OrderingAndFiltering(t *testing.T) {
	t.Parallel()

	lanTier := classifyLocalIP("eth0", net.ParseIP("192.168.1.10"))
	vpnCGNATTier := classifyLocalIP("tailscale0", net.ParseIP("100.64.1.2"))
	cgnatOnEthTier := classifyLocalIP("en0", net.ParseIP("100.100.5.5"))
	otherTier := classifyLocalIP("eth1", net.ParseIP("198.51.100.4"))
	dockerTier := classifyLocalIP("docker0", net.ParseIP("172.17.0.1"))
	vethTier := classifyLocalIP("veth1234", net.ParseIP("10.244.0.5"))

	if !(lanTier < vpnCGNATTier && vpnCGNATTier < otherTier && otherTier < dockerTier) {
		t.Errorf("unexpected tier ranking: lan=%d vpn=%d other=%d docker=%d", lanTier, vpnCGNATTier, otherTier, dockerTier)
	}
	if cgnatOnEthTier != 1 {
		t.Errorf("expected CGNAT 100.64.0.0/10 to be tier 1, got %d", cgnatOnEthTier)
	}
	if vethTier != 3 {
		t.Errorf("expected veth interface to be tier 3, got %d", vethTier)
	}

	// Ensure getLocalIPs never includes 169.254.0.0/16 or 127.0.0.1
	ips, err := getLocalIPs()
	if err == nil {
		for _, ipStr := range ips {
			ip := net.ParseIP(ipStr)
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				t.Errorf("getLocalIPs returned disallowed IP %q", ipStr)
			}
		}
	}
}

func TestCloudflaredRunner_MidStartupStopKillsAndWaits(t *testing.T) {
	t.Parallel()

	runMode := func(t *testing.T, named bool) {
		t.Helper()
		const rounds = 20
		for round := 0; round < rounds; round++ {
			procCh := make(chan *mockCloudflaredProcess, 1)
			factory := func(ctx context.Context, bin string, args ...string) cloudflaredProcess {
				p := newMockCloudflaredProcess(ctx, bin, args)
				p.startedCh = make(chan struct{})
				p.killWaitDelay = 20 * time.Millisecond
				procCh <- p
				return p
			}

			var prov TunnelProvider
			if named {
				p := NewCloudflareNamedTunnelProvider("tok-mid-stop", "https").WithPublicHost("mid.example.com")
				p.binPath = "fake-cloudflared"
				p.cmdFactory = factory
				prov = p
			} else {
				p := NewCloudflareTunnelProviderWithScheme("https")
				p.binPath = "fake-cloudflared"
				p.cmdFactory = factory
				prov = p
			}

			startErrCh := make(chan error, 1)
			go func() {
				_, err := prov.Start(context.Background(), 48000+round)
				startErrCh <- err
			}()

			var proc *mockCloudflaredProcess
			select {
			case proc = <-procCh:
			case <-time.After(2 * time.Second):
				t.Fatalf("round %d: timed out waiting for mock process creation", round)
			}

			select {
			case <-proc.startedCh:
			case <-time.After(2 * time.Second):
				t.Fatalf("round %d: timed out waiting for process Start()", round)
			}

			if err := prov.Stop(); err != nil {
				t.Fatalf("round %d: Stop() returned error: %v", round, err)
			}

			// Immediately upon Stop() returning, Kill() and Wait() MUST both have completed.
			if !proc.killed.Load() {
				t.Fatalf("round %d: expected proc.killed=true immediately after Stop()", round)
			}
			if !proc.waited.Load() {
				t.Fatalf("round %d: expected proc.waited=true immediately after Stop()", round)
			}

			select {
			case err := <-startErrCh:
				if err == nil {
					t.Fatalf("round %d: expected non-nil Start() error after Stop()", round)
				}
			case <-time.After(2 * time.Second):
				t.Fatalf("round %d: Start() did not exit after Stop()", round)
			}
		}
	}

	t.Run("QuickTunnel", func(t *testing.T) {
		t.Parallel()
		runMode(t, false)
	})
	t.Run("NamedTunnel", func(t *testing.T) {
		t.Parallel()
		runMode(t, true)
	})
}

func TestTunnelManager_MidStartupCancelAndStopRace(t *testing.T) {
	t.Parallel()

	t.Run("StopWhileStartBlocked", func(t *testing.T) {
		t.Parallel()
		const rounds = 10
		for round := 0; round < rounds; round++ {
			mgr := NewTunnelManager(48100+round, "https")

			quickProcCh := make(chan *mockCloudflaredProcess, 1)
			quick := NewCloudflareTunnelProviderWithScheme("https")
			quick.binPath = "fake-cloudflared"
			quick.cmdFactory = func(ctx context.Context, bin string, args ...string) cloudflaredProcess {
				p := newMockCloudflaredProcess(ctx, bin, args)
				p.startedCh = make(chan struct{})
				p.killWaitDelay = 20 * time.Millisecond
				quickProcCh <- p
				return p
			}

			namedProcCh := make(chan *mockCloudflaredProcess, 1)
			named := NewCloudflareNamedTunnelProvider("tok-mgr", "https").WithPublicHost("mgr.example.com")
			named.binPath = "fake-cloudflared"
			named.cmdFactory = func(ctx context.Context, bin string, args ...string) cloudflaredProcess {
				p := newMockCloudflaredProcess(ctx, bin, args)
				p.startedCh = make(chan struct{})
				p.killWaitDelay = 20 * time.Millisecond
				namedProcCh <- p
				return p
			}

			mgr.AddProvider(quick)
			mgr.AddProvider(named)

			startDone := make(chan struct{})
			go func() {
				defer close(startDone)
				_, _ = mgr.Start(context.Background())
			}()

			var qProc, nProc *mockCloudflaredProcess
			select {
			case qProc = <-quickProcCh:
			case <-time.After(2 * time.Second):
				t.Fatalf("round %d: quick process not created", round)
			}
			select {
			case nProc = <-namedProcCh:
			case <-time.After(2 * time.Second):
				t.Fatalf("round %d: named process not created", round)
			}

			select {
			case <-qProc.startedCh:
			case <-time.After(2 * time.Second):
				t.Fatalf("round %d: quick process not started", round)
			}
			select {
			case <-nProc.startedCh:
			case <-time.After(2 * time.Second):
				t.Fatalf("round %d: named process not started", round)
			}

			if err := mgr.Stop(); err != nil {
				t.Fatalf("round %d: mgr.Stop() failed: %v", round, err)
			}

			// Immediately upon mgr.Stop() returning, both processes MUST be killed and reaped.
			if !qProc.killed.Load() || !qProc.waited.Load() {
				t.Fatalf("round %d: quick proc killed=%v waited=%v after mgr.Stop()", round, qProc.killed.Load(), qProc.waited.Load())
			}
			if !nProc.killed.Load() || !nProc.waited.Load() {
				t.Fatalf("round %d: named proc killed=%v waited=%v after mgr.Stop()", round, nProc.killed.Load(), nProc.waited.Load())
			}
			if urls := mgr.GetTunnelURLs(); len(urls) != 0 {
				t.Fatalf("round %d: expected empty GetTunnelURLs() after Stop(), got %v", round, urls)
			}

			select {
			case <-startDone:
			case <-time.After(2 * time.Second):
				t.Fatalf("round %d: mgr.Start() did not return after Stop()", round)
			}
		}
	})

	t.Run("CancelStartThenStop", func(t *testing.T) {
		t.Parallel()
		const rounds = 10
		for round := 0; round < rounds; round++ {
			mgr := NewTunnelManager(48200+round, "https")

			procCh := make(chan *mockCloudflaredProcess, 1)
			named := NewCloudflareNamedTunnelProvider("tok-cancel-stop", "https").WithPublicHost("cancel.example.com")
			named.binPath = "fake-cloudflared"
			named.cmdFactory = func(ctx context.Context, bin string, args ...string) cloudflaredProcess {
				p := newMockCloudflaredProcess(ctx, bin, args)
				p.startedCh = make(chan struct{})
				p.killWaitDelay = 25 * time.Millisecond
				procCh <- p
				return p
			}
			mgr.AddProvider(named)

			startCtx, cancelStart := context.WithCancel(context.Background())
			startDone := make(chan struct{})
			go func() {
				defer close(startDone)
				_, _ = mgr.Start(startCtx)
			}()

			var proc *mockCloudflaredProcess
			select {
			case proc = <-procCh:
			case <-time.After(2 * time.Second):
				cancelStart()
				t.Fatalf("round %d: process not created", round)
			}
			select {
			case <-proc.startedCh:
			case <-time.After(2 * time.Second):
				cancelStart()
				t.Fatalf("round %d: process not started", round)
			}

			cancelStart()
			select {
			case <-startDone:
			case <-time.After(2 * time.Second):
				t.Fatalf("round %d: Start() did not unblock on ctx cancellation", round)
			}

			if err := mgr.Stop(); err != nil {
				t.Fatalf("round %d: Stop() failed: %v", round, err)
			}
			if !proc.killed.Load() || !proc.waited.Load() {
				t.Fatalf("round %d: expected killed=true waited=true after Cancel+Stop, got killed=%v waited=%v", round, proc.killed.Load(), proc.waited.Load())
			}
			if urls := mgr.GetTunnelURLs(); len(urls) != 0 {
				t.Fatalf("round %d: expected empty GetTunnelURLs() after Stop(), got %v", round, urls)
			}
		}
	})
}

func TestTunnelManager_RealCloudflaredMidStartupStop_KillsProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script fake cloudflared test")
	}

	sleepBin := resolveSleepBinaryForTest(t)
	t.Setenv("PATH", "")

	rootTmpDir := t.TempDir()
	const rounds = 10

	for round := 0; round < rounds; round++ {
		roundAppDir := filepath.Join(rootTmpDir, fmt.Sprintf("tm_real_%d", round))
		binDir := filepath.Join(roundAppDir, "bin")
		if err := os.MkdirAll(binDir, 0755); err != nil {
			t.Fatalf("round %d MkdirAll binDir: %v", round, err)
		}
		pidFile := filepath.Join(roundAppDir, "cloudflared.pid")
		fakeBin := filepath.Join(binDir, "cloudflared")
		script := fmt.Sprintf("#!/bin/sh\necho \"$$\" > %q\nexec %q 30\n", pidFile, sleepBin)
		if err := os.WriteFile(fakeBin, []byte(script), 0755); err != nil {
			t.Fatalf("round %d WriteFile fake cloudflared: %v", round, err)
		}

		restoreAppdir := appdir.Override(roundAppDir)
		mgr := NewTunnelManager(48300+round, "https")
		mode := "quick"
		if round%2 == 0 {
			mode = "named"
			mgr.AddProvider(NewCloudflareNamedTunnelProvider("tok-real", "https").WithPublicHost("real.example.com"))
		} else {
			mgr.AddProvider(NewCloudflareTunnelProviderWithScheme("https"))
		}

		startDone := make(chan struct{})
		go func() {
			defer close(startDone)
			_, _ = mgr.Start(context.Background())
		}()

		pid, proc := waitForPIDAlive(t, pidFile, 5*time.Second)

		if err := mgr.Stop(); err != nil {
			restoreAppdir()
			t.Fatalf("round %d (%s): mgr.Stop() failed: %v", round, mode, err)
		}
		restoreAppdir()

		if sigErr := proc.Signal(syscall.Signal(0)); sigErr == nil {
			_ = proc.Kill()
			t.Fatalf("round %d (%s): cloudflared PID %d still alive immediately after mgr.Stop()", round, mode, pid)
		}

		select {
		case <-startDone:
		case <-time.After(2 * time.Second):
			t.Fatalf("round %d (%s): mgr.Start() did not return after mgr.Stop()", round, mode)
		}
	}
}

func assertGrandchildDeadOrZombie(t *testing.T, proc *os.Process, pid int) {
	t.Helper()
	if err := proc.Signal(syscall.Signal(0)); err != nil {
		return
	}
	if runtime.GOOS == "linux" {
		deadline := time.Now().Add(200 * time.Millisecond)
		for time.Now().Before(deadline) {
			if err := proc.Signal(syscall.Signal(0)); err != nil {
				return
			}
			b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return
				}
			} else {
				s := string(b)
				if idx := strings.LastIndex(s, ") "); idx != -1 && idx+2 < len(s) {
					state := s[idx+2]
					if state == 'Z' || state == 'X' {
						return
					}
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
		_ = proc.Kill()
		t.Fatalf("grandchild PID %d still alive immediately after Stop()", pid)
	}
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		if err := proc.Signal(syscall.Signal(0)); err != nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	_ = proc.Kill()
	t.Fatalf("grandchild PID %d still alive immediately after Stop()", pid)
}

func TestCloudflaredRunner_UnixProcessGroupKillsGrandchild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX process-group kill test")
	}
	t.Parallel()

	sleepBin := resolveSleepBinaryForTest(t)
	tmpDir := t.TempDir()
	parentPidFile := filepath.Join(tmpDir, "parent.pid")
	childPidFile := filepath.Join(tmpDir, "child.pid")
	scriptPath := filepath.Join(tmpDir, "fake_cloudflared_pgid.sh")

	// Intentionally avoid `exec` so a grandchild process stays alive holding fd 2 (stderr).
	script := fmt.Sprintf(
		"#!/bin/sh\necho \"$$\" > %q\n%q 30 &\necho \"$!\" > %q\nwait\n",
		parentPidFile,
		sleepBin,
		childPidFile,
	)
	if err := os.WriteFile(scriptPath, []byte(script), 0755); err != nil {
		t.Fatalf("WriteFile script: %v", err)
	}

	prov := NewCloudflareNamedTunnelProvider("tok-pgid", "https").WithPublicHost("pgid.example.com")
	prov.binPath = scriptPath

	startErrCh := make(chan error, 1)
	go func() {
		_, err := prov.Start(context.Background(), 48400)
		startErrCh <- err
	}()

	parentPID, parentProc := waitForPIDAlive(t, parentPidFile, 5*time.Second)
	childPID, childProc := waitForPIDAlive(t, childPidFile, 5*time.Second)

	// Re-verify both parent and grandchild are alive right before Stop()
	if err := parentProc.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("parent PID %d died before Stop(): %v", parentPID, err)
	}
	if err := childProc.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("grandchild PID %d died before Stop(): %v", childPID, err)
	}

	stopStart := time.Now()
	if err := prov.Stop(); err != nil {
		t.Fatalf("prov.Stop() failed: %v", err)
	}
	elapsed := time.Since(stopStart)

	// Because -pgid SIGKILL kills the grandchild holding stderr, Stop() must return well before 2s WaitDelay.
	if elapsed >= 1500*time.Millisecond {
		t.Errorf("prov.Stop() took %v; expected fast process-group termination before WaitDelay", elapsed)
	}
	if err := parentProc.Signal(syscall.Signal(0)); err == nil {
		_ = parentProc.Kill()
		t.Fatalf("parent PID %d still alive immediately after Stop()", parentPID)
	}
	assertGrandchildDeadOrZombie(t, childProc, childPID)

	select {
	case err := <-startErrCh:
		if err == nil {
			t.Fatal("expected Start() error after Stop()")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Start() did not return after Stop()")
	}
}

