package ncommander

import (
	"bufio"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/config"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// -----------------------------------------------------------------------------
// SFTP: 127.0.0.1 SSH+SFTP server whose host key can be swapped at runtime, so
// the same host:port can present a different key (simulated MITM / reinstall).
// The serving loop mirrors startTestSFTPServer in hardening_c_test.go.
// -----------------------------------------------------------------------------

type switchableSFTPServer struct {
	port   int
	active atomic.Pointer[ssh.ServerConfig]
}

func newSSHServerConfig(t *testing.T, signers ...ssh.Signer) *ssh.ServerConfig {
	t.Helper()
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "tester" && string(pass) == "pw" {
				return nil, nil
			}
			return nil, fmt.Errorf("denied")
		},
	}
	for _, signer := range signers {
		cfg.AddHostKey(signer)
	}
	return cfg
}

func startSwitchableSFTPServer(t *testing.T, signer ssh.Signer) *switchableSFTPServer {
	t.Helper()
	s := &switchableSFTPServer{}
	s.active.Store(newSSHServerConfig(t, signer))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	go func() {
		for {
			nConn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func(nConn net.Conn) {
				defer wg.Done()
				defer nConn.Close()
				_, chans, reqs, err := ssh.NewServerConn(nConn, s.active.Load())
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for newCh := range chans {
					if newCh.ChannelType() != "session" {
						_ = newCh.Reject(ssh.UnknownChannelType, "unsupported")
						continue
					}
					ch, requests, err := newCh.Accept()
					if err != nil {
						continue
					}
					go func(in <-chan *ssh.Request) {
						for req := range in {
							ok := req.Type == "subsystem" && len(req.Payload) > 4 && string(req.Payload[4:]) == "sftp"
							_ = req.Reply(ok, nil)
						}
					}(requests)
					go func(ch ssh.Channel) {
						srv, err := sftp.NewServer(ch)
						if err != nil {
							return
						}
						_ = srv.Serve()
						_ = srv.Close()
					}(ch)
				}
			}(nConn)
		}
	}()
	s.port = ln.Addr().(*net.TCPAddr).Port
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *switchableSFTPServer) setKey(t *testing.T, signers ...ssh.Signer) {
	s.active.Store(newSSHServerConfig(t, signers...))
}

func (s *switchableSFTPServer) profile() config.RemoteServerProfile {
	return config.RemoteServerProfile{ID: "sftp_pin", Name: "pin", Protocol: "sftp", Host: "127.0.0.1", Port: s.port, Username: "tester", Password: "pw", RootPath: "/"}
}

func newEd25519Signer(t *testing.T) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func newECDSASigner(t *testing.T) ssh.Signer {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestHostKey_SFTP_TOFU_RecordMatchMismatch(t *testing.T) {
	p := useTempKnownHosts(t)
	lc := captureKnownHostsLog(t)

	keyA := newEd25519Signer(t)
	keyB := newECDSASigner(t)
	srv := startSwitchableSFTPServer(t, keyA)
	fpA := ssh.FingerprintSHA256(keyA.PublicKey())
	fpB := ssh.FingerprintSHA256(keyB.PublicKey())

	// 1) First connection records the key and warns.
	src1 := NewSFTPFileSource(srv.profile())
	if _, err := src1.List(context.Background(), "/"); err != nil {
		t.Fatalf("first connection must succeed (TOFU): %v", err)
	}
	src1.Close()
	info, err := GetKnownHost("sftp", "127.0.0.1", srv.port)
	if err != nil || info == nil {
		t.Fatalf("host key not recorded: %+v, %v", info, err)
	}
	if info.Algorithm != ssh.KeyAlgoED25519 || info.Fingerprint != fpA {
		t.Fatalf("recorded %s %s, want %s %s", info.Algorithm, info.Fingerprint, ssh.KeyAlgoED25519, fpA)
	}
	if w := lc.find("ilk bağlantı, sunucu anahtarı kaydedildi: " + ssh.KeyAlgoED25519 + " " + fpA); len(w) != 1 {
		t.Fatalf("expected first-connection WARNING, got %v", lc.lines)
	}
	stored := readFileOrEmpty(t, p)

	// 2) Same key again passes without rewriting the store.
	src2 := NewSFTPFileSource(srv.profile())
	if _, err := src2.List(context.Background(), "/"); err != nil {
		t.Fatalf("second connection with same key must pass: %v", err)
	}
	src2.Close()
	if string(readFileOrEmpty(t, p)) != string(stored) {
		t.Fatal("store rewritten on a matching connection")
	}

	// 3) Different key on the same host:port is rejected; store unchanged.
	srv.setKey(t, keyB)
	src3 := NewSFTPFileSource(srv.profile())
	_, err = src3.List(context.Background(), "/")
	src3.Close()
	if err == nil {
		t.Fatal("connection with a different host key must be rejected")
	}
	if !errors.Is(err, ErrHostKeyMismatch) {
		t.Fatalf("error must wrap ErrHostKeyMismatch: %v", err)
	}
	for _, want := range []string{HostKeyMismatchMarker, fpA, fpB, ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q must contain %q", err.Error(), want)
		}
	}
	if string(readFileOrEmpty(t, p)) != string(stored) {
		t.Fatal("store changed after a rejected connection")
	}

	// 4) The TestConnection path (fresh source) is covered by the same check.
	m := NewManager(nil, nil, nil)
	ok, err := m.TestConnection(context.Background(), srv.profile())
	if ok || !errors.Is(err, ErrHostKeyMismatch) {
		t.Fatalf("Manager.TestConnection = %v, %v; want mismatch", ok, err)
	}

	// 5) After the user explicitly forgets the key, the new one is pinned.
	if removed, err := ForgetKnownHostForProfile(srv.profile()); err != nil || !removed {
		t.Fatalf("forget = %v, %v", removed, err)
	}
	src4 := NewSFTPFileSource(srv.profile())
	if _, err := src4.List(context.Background(), "/"); err != nil {
		t.Fatalf("connection after forget must pin the new key: %v", err)
	}
	src4.Close()
	if info, _ := GetKnownHost("sftp", "127.0.0.1", srv.port); info == nil || info.Fingerprint != fpB || info.Algorithm != ssh.KeyAlgoECDSA256 {
		t.Fatalf("new key not pinned after forget: %+v", info)
	}
}

func TestHostKey_SFTP_CorruptStoreRejectsConnection(t *testing.T) {
	p := useTempKnownHosts(t)
	if err := os.WriteFile(p, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := startSwitchableSFTPServer(t, newEd25519Signer(t))
	src := NewSFTPFileSource(srv.profile())
	defer src.Close()
	if _, err := src.List(context.Background(), "/"); !errors.Is(err, ErrKnownHostsCorrupt) {
		t.Fatalf("corrupt store must reject the SFTP connection, got %v", err)
	}
	if got := readFileOrEmpty(t, p); string(got) != "garbage" {
		t.Fatalf("corrupt store overwritten: %q", got)
	}
}

func TestHostKey_SFTP_ResetConnectionsForcesReverify(t *testing.T) {
	useTempKnownHosts(t)
	keyA := newEd25519Signer(t)
	srv := startSwitchableSFTPServer(t, keyA)
	src := NewSFTPFileSource(srv.profile())
	defer src.Close()
	if _, err := src.List(context.Background(), "/"); err != nil {
		t.Fatal(err)
	}
	// Server key changes; the cached connection would hide it.
	srv.setKey(t, newECDSASigner(t))
	src.ResetConnections()
	if _, err := src.List(context.Background(), "/"); !errors.Is(err, ErrHostKeyMismatch) {
		t.Fatalf("after ResetConnections the next connection must re-verify, got %v", err)
	}
}

// -----------------------------------------------------------------------------
// FTPS: self-signed / CA-signed certificates and a minimal implicit-TLS FTP
// server on 127.0.0.1 (greeting, USER/PASS, FEAT, TYPE, PBSZ, PROT, NOOP, QUIT).
// -----------------------------------------------------------------------------

type testCert struct {
	tlsCert tls.Certificate
	leaf    *x509.Certificate
	der     []byte
}

func makeCert(t *testing.T, cn string, ips []net.IP, dns []string, isCA bool, parent *testCert) *testCert {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IPAddresses:           ips,
		DNSNames:              dns,
	}
	if isCA {
		tmpl.IsCA = true
		tmpl.KeyUsage |= x509.KeyUsageCertSign
	}
	signTmpl, signKey := tmpl, crypto.Signer(priv)
	if parent != nil {
		signTmpl = parent.leaf
		signKey = parent.tlsCert.PrivateKey.(crypto.Signer)
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, signTmpl, priv.Public(), signKey)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &testCert{tlsCert: tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv, Leaf: leaf}, leaf: leaf, der: der}
}

func selfSigned(t *testing.T) *testCert {
	return makeCert(t, "127.0.0.1", []net.IP{net.ParseIP("127.0.0.1")}, nil, false, nil)
}

func certFingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

type fakeFTPSServer struct {
	port int
	cert atomic.Pointer[tls.Certificate]
}

func startFakeFTPS(t *testing.T, c *testCert) *fakeFTPSServer {
	t.Helper()
	f := &fakeFTPSServer{}
	f.setCert(c)
	cfg := &tls.Config{GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return f.cert.Load(), nil }}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveFakeFTP(tls.Server(conn, cfg))
		}
	}()
	f.port = ln.Addr().(*net.TCPAddr).Port
	t.Cleanup(func() { _ = ln.Close() })
	return f
}

func (f *fakeFTPSServer) setCert(c *testCert) { tc := c.tlsCert; f.cert.Store(&tc) }

func (f *fakeFTPSServer) profile() config.RemoteServerProfile {
	return config.RemoteServerProfile{ID: "ftps_pin", Name: "ftps", Protocol: "ftps", TLS: true, Host: "127.0.0.1", Port: f.port, Username: "u", Password: "p", RootPath: "/", Passive: true}
}

func serveFakeFTP(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	w := bufio.NewWriter(conn)
	reply := func(s string) bool {
		_, err := w.WriteString(s + "\r\n")
		if err == nil {
			err = w.Flush()
		}
		return err == nil
	}
	if !reply("220 fake ftps ready") {
		return
	}
	sc := bufio.NewScanner(conn)
	for sc.Scan() {
		cmd := strings.ToUpper(strings.SplitN(strings.TrimSpace(sc.Text()), " ", 2)[0])
		var r string
		switch cmd {
		case "USER":
			r = "331 password please"
		case "PASS":
			r = "230 logged in"
		case "FEAT":
			r = "502 no features"
		case "TYPE", "PBSZ", "PROT", "OPTS", "NOOP":
			r = "200 ok"
		case "QUIT":
			reply("221 bye")
			return
		default:
			r = "502 not implemented"
		}
		if !reply(r) {
			return
		}
	}
}

func TestFTPS_VerifyPeerCertificate_TOFU(t *testing.T) {
	p := useTempKnownHosts(t)
	lc := captureKnownHostsLog(t)
	a, b := selfSigned(t), selfSigned(t)

	if err := verifyFTPSPeerCertificate("127.0.0.1", 990, [][]byte{a.der}); err != nil {
		t.Fatalf("first self-signed cert must be accepted (TOFU): %v", err)
	}
	info, _ := GetKnownHost("ftps", "127.0.0.1", 990)
	if info == nil || info.Algorithm != "x509" || info.Fingerprint != certFingerprint(a.der) {
		t.Fatalf("certificate not pinned correctly: %+v (want %s)", info, certFingerprint(a.der))
	}
	if len(lc.find("ilk bağlantı, sunucu anahtarı kaydedildi: x509 "+certFingerprint(a.der))) != 1 {
		t.Fatalf("expected first-connection WARNING, got %v", lc.lines)
	}
	stored := readFileOrEmpty(t, p)

	if err := verifyFTPSPeerCertificate("127.0.0.1", 990, [][]byte{a.der}); err != nil {
		t.Fatalf("same cert must pass: %v", err)
	}
	err := verifyFTPSPeerCertificate("127.0.0.1", 990, [][]byte{b.der})
	if !errors.Is(err, ErrHostKeyMismatch) || !strings.Contains(err.Error(), HostKeyMismatchMarker) ||
		!strings.Contains(err.Error(), certFingerprint(a.der)) || !strings.Contains(err.Error(), certFingerprint(b.der)) {
		t.Fatalf("different cert must be rejected with both fingerprints, got %v", err)
	}
	if string(readFileOrEmpty(t, p)) != string(stored) {
		t.Fatal("store changed on certificate mismatch")
	}
	if err := verifyFTPSPeerCertificate("127.0.0.1", 990, nil); err == nil {
		t.Fatal("no certificate must be rejected")
	}
	if err := verifyFTPSPeerCertificate("127.0.0.1", 990, [][]byte{[]byte("not a cert")}); err == nil {
		t.Fatal("unparsable certificate must be rejected")
	}
}

func TestFTPS_VerifyPeerCertificate_TrustedChainNeedsNoPin(t *testing.T) {
	useTempKnownHosts(t)
	ca := makeCert(t, "Test Root CA", nil, nil, true, nil)
	inter := makeCert(t, "Test Intermediate", nil, nil, true, ca)
	leaf := makeCert(t, "srv", []net.IP{net.ParseIP("127.0.0.1")}, []string{"ftp.test.example"}, false, inter)
	pool := x509.NewCertPool()
	pool.AddCert(ca.leaf)
	restore := setFTPSRootCAsForTest(pool)
	defer restore()

	// Valid chain (intermediate supplied by the server) for the profile host:
	// accepted; recorded as "x509-ca" (informational fingerprint, not pinned).
	if err := verifyFTPSPeerCertificate("ftp.test.example", 21, [][]byte{leaf.der, inter.der}); err != nil {
		t.Fatalf("CA-valid chain must be accepted: %v", err)
	}
	if info, _ := GetKnownHost("ftps", "ftp.test.example", 21); info == nil || info.Algorithm != "x509-ca" || info.Fingerprint != certFingerprint(leaf.der) {
		t.Fatalf("CA-valid host must be recorded as x509-ca: %+v", info)
	}
	// Valid chain but wrong host name: normal verification fails -> TOFU applies.
	if err := verifyFTPSPeerCertificate("other.example", 21, [][]byte{leaf.der, inter.der}); err != nil {
		t.Fatalf("first sight via TOFU: %v", err)
	}
	if info, _ := GetKnownHost("ftps", "other.example", 21); info == nil {
		t.Fatal("name-mismatched certificate must fall back to TOFU pinning")
	}
}

func TestFTPS_EndToEnd_DialNewConn(t *testing.T) {
	p := useTempKnownHosts(t)
	a, b := selfSigned(t), selfSigned(t)
	srv := startFakeFTPS(t, a)

	src := NewFTPFileSource(srv.profile())
	c, err := src.dialNewConn()
	if err != nil {
		t.Fatalf("first FTPS connection must succeed (TOFU): %v", err)
	}
	_ = c.Quit()
	if info, _ := GetKnownHost("ftps", "127.0.0.1", srv.port); info == nil || info.Fingerprint != certFingerprint(a.der) {
		t.Fatalf("certificate not pinned: %+v", info)
	}
	c, err = src.dialNewConn()
	if err != nil {
		t.Fatalf("same certificate must pass: %v", err)
	}
	_ = c.Quit()
	stored := readFileOrEmpty(t, p)

	srv.setCert(b)
	c, err = src.dialNewConn()
	if err == nil {
		_ = c.Quit()
		t.Fatal("different certificate on the same host:port must be rejected")
	}
	if !errors.Is(err, ErrHostKeyMismatch) || !strings.Contains(err.Error(), HostKeyMismatchMarker) {
		t.Fatalf("expected HOSTKEY_MISMATCH, got %v", err)
	}
	if string(readFileOrEmpty(t, p)) != string(stored) {
		t.Fatal("store changed on FTPS mismatch")
	}
}

func TestFTPS_EndToEnd_FXPControlConn(t *testing.T) {
	useTempKnownHosts(t)
	a, b := selfSigned(t), selfSigned(t)
	srv := startFakeFTPS(t, a)
	ctx := context.Background()

	cc, err := dialFXPControl(ctx, srv.profile())
	if err != nil {
		t.Fatalf("first FXP control connection must succeed (TOFU): %v", err)
	}
	cc.Close()
	if info, _ := GetKnownHost("ftps", "127.0.0.1", srv.port); info == nil || info.Fingerprint != certFingerprint(a.der) {
		t.Fatalf("certificate not pinned by FXP: %+v", info)
	}
	cc, err = dialFXPControl(ctx, srv.profile())
	if err != nil {
		t.Fatalf("same certificate must pass on FXP: %v", err)
	}
	cc.Close()

	srv.setCert(b)
	cc, err = dialFXPControl(ctx, srv.profile())
	if err == nil {
		cc.Close()
		t.Fatal("FXP must reject a changed certificate")
	}
	if !errors.Is(err, ErrHostKeyMismatch) {
		t.Fatalf("expected ErrHostKeyMismatch from FXP, got %v", err)
	}
}

func TestFTP_ResetConnectionsDrainsPoolAndStaysUsable(t *testing.T) {
	useTempKnownHosts(t)
	srv := startFakeFTPS(t, selfSigned(t))
	src := NewFTPFileSource(srv.profile())
	defer src.Close()
	ctx := context.Background()

	idle, err := src.acquireConn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	busy, err := src.acquireConn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	src.releaseConn(idle, nil) // pooled

	src.ResetConnections()
	src.mu.Lock()
	cur, pooled := src.curConns, len(src.pool)
	src.mu.Unlock()
	if pooled != 0 || cur != 1 {
		t.Fatalf("after reset pool=%d cur=%d; want pool=0 cur=1 (only the busy conn)", pooled, cur)
	}

	// A connection that was in use during the reset must not go back to the pool.
	src.releaseConn(busy, nil)
	src.mu.Lock()
	cur, pooled = src.curConns, len(src.pool)
	src.mu.Unlock()
	if pooled != 0 || cur != 0 {
		t.Fatalf("stale busy conn re-pooled: pool=%d cur=%d", pooled, cur)
	}

	// The source is still usable (unlike Close) and dials a fresh, re-verified connection.
	c, err := src.acquireConn(ctx)
	if err != nil {
		t.Fatalf("source must stay usable after ResetConnections: %v", err)
	}
	src.releaseConn(c, nil)
}

func TestFTP_PlainFTPDoesNotTouchStore(t *testing.T) {
	p := useTempKnownHosts(t)
	if proto, _, _ := knownHostTargetForProfile(config.RemoteServerProfile{Protocol: "ftp", Host: "h"}); proto != "" {
		t.Fatalf("plain FTP must not be pinned, got %q", proto)
	}
	if b := readFileOrEmpty(t, p); len(b) != 0 {
		t.Fatalf("store unexpectedly written: %s", b)
	}
}

// A host once verified through a CA must not silently fall back to TOFU when
// it later presents a self-signed (or otherwise non-CA-valid) certificate.
func TestFTPS_CAVerifiedHost_DowngradeRejected_RenewalAccepted(t *testing.T) {
	p := useTempKnownHosts(t)
	ca := makeCert(t, "Test Root CA", nil, nil, true, nil)
	leaf1 := makeCert(t, "srv", nil, []string{"ftp.test.example"}, false, ca)
	leaf2 := makeCert(t, "srv", nil, []string{"ftp.test.example"}, false, ca) // renewed
	pool := x509.NewCertPool()
	pool.AddCert(ca.leaf)
	defer setFTPSRootCAsForTest(pool)()

	if err := verifyFTPSPeerCertificate("ftp.test.example", 990, [][]byte{leaf1.der}); err != nil {
		t.Fatalf("CA-valid cert: %v", err)
	}
	info, _ := GetKnownHost("ftps", "ftp.test.example", 990)
	if info == nil || info.Algorithm != "x509-ca" || info.Fingerprint != certFingerprint(leaf1.der) {
		t.Fatalf("CA-verified host not recorded: %+v", info)
	}
	stored := readFileOrEmpty(t, p)

	// Downgrade to a self-signed certificate -> mismatch, store untouched.
	ss := makeCert(t, "ftp.test.example", nil, []string{"ftp.test.example"}, false, nil)
	err := verifyFTPSPeerCertificate("ftp.test.example", 990, [][]byte{ss.der})
	if !errors.Is(err, ErrHostKeyMismatch) {
		t.Fatalf("self-signed cert after CA-verified record must be a mismatch, got %v", err)
	}
	for _, want := range []string{HostKeyMismatchMarker, "x509-ca", certFingerprint(leaf1.der), certFingerprint(ss.der)} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("mismatch message %q must contain %q", err.Error(), want)
		}
	}
	if string(readFileOrEmpty(t, p)) != string(stored) {
		t.Fatal("store changed on CA downgrade")
	}

	// Renewed CA-signed certificate: accepted, informational fingerprint updated.
	if err := verifyFTPSPeerCertificate("ftp.test.example", 990, [][]byte{leaf2.der}); err != nil {
		t.Fatalf("renewed CA-valid cert must be accepted: %v", err)
	}
	if info, _ := GetKnownHost("ftps", "ftp.test.example", 990); info == nil || info.Algorithm != "x509-ca" || info.Fingerprint != certFingerprint(leaf2.der) {
		t.Fatalf("record not updated on renewal: %+v", info)
	}
}

// A TOFU-pinned (self-signed) host that later presents a CA-valid certificate is
// accepted and upgraded to x509-ca, so the old self-signed one is refused later.
func TestFTPS_TOFUPinnedHostUpgradedToCA(t *testing.T) {
	useTempKnownHosts(t)
	ca := makeCert(t, "Test Root CA", nil, nil, true, nil)
	leaf := makeCert(t, "srv", nil, []string{"ftp.test.example"}, false, ca)
	ss := makeCert(t, "ftp.test.example", nil, []string{"ftp.test.example"}, false, nil)
	pool := x509.NewCertPool()
	pool.AddCert(ca.leaf)
	defer setFTPSRootCAsForTest(pool)()

	if err := verifyFTPSPeerCertificate("ftp.test.example", 21, [][]byte{ss.der}); err != nil {
		t.Fatal(err)
	}
	if err := verifyFTPSPeerCertificate("ftp.test.example", 21, [][]byte{leaf.der}); err != nil {
		t.Fatalf("CA-valid cert must be accepted: %v", err)
	}
	if info, _ := GetKnownHost("ftps", "ftp.test.example", 21); info == nil || info.Algorithm != "x509-ca" {
		t.Fatalf("record not upgraded to x509-ca: %+v", info)
	}
	if err := verifyFTPSPeerCertificate("ftp.test.example", 21, [][]byte{ss.der}); !errors.Is(err, ErrHostKeyMismatch) {
		t.Fatalf("old self-signed cert must now be refused, got %v", err)
	}
}

// Trusting the fingerprint the user saw pins exactly that key: if the retry
// meets yet another key, it is refused again instead of being pinned.
func TestHostKey_SFTP_TrustPinsShownKeyOnly(t *testing.T) {
	useTempKnownHosts(t)
	keyA, keyB, keyC := newEd25519Signer(t), newEd25519Signer(t), newEd25519Signer(t)
	srv := startSwitchableSFTPServer(t, keyA)
	ctx := context.Background()

	src := NewSFTPFileSource(srv.profile())
	if _, err := src.List(ctx, "/"); err != nil {
		t.Fatal(err)
	}
	src.Close()

	srv.setKey(t, keyB)
	_, err := NewSFTPFileSource(srv.profile()).List(ctx, "/")
	var mm *HostKeyMismatchError
	if !errors.As(err, &mm) {
		t.Fatalf("expected mismatch, got %v", err)
	}
	// User accepts the fingerprint shown in the dialog (key B) ...
	if err := TrustKnownHostForProfile(srv.profile(), mm.PresentedAlgorithm, mm.PresentedFingerprint); err != nil {
		t.Fatalf("TrustKnownHostForProfile: %v", err)
	}
	// ... but the retry meets key C: refused, B stays pinned.
	srv.setKey(t, keyC)
	if _, err := NewSFTPFileSource(srv.profile()).List(ctx, "/"); !errors.Is(err, ErrHostKeyMismatch) {
		t.Fatalf("a key other than the trusted one must be refused, got %v", err)
	}
	if info, _ := GetKnownHost("sftp", "127.0.0.1", srv.port); info == nil || info.Fingerprint != ssh.FingerprintSHA256(keyB.PublicKey()) {
		t.Fatalf("trusted key B must stay pinned: %+v", info)
	}
	// Key B itself connects.
	srv.setKey(t, keyB)
	s2 := NewSFTPFileSource(srv.profile())
	defer s2.Close()
	if _, err := s2.List(ctx, "/"); err != nil {
		t.Fatalf("trusted key must connect: %v", err)
	}
}

func newRSASigner(t *testing.T) ssh.Signer {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A server offering several host key types must be verified with the recorded
// type (OpenSSH behaviour), not whatever the client prefers, so adding a key
// type on the server does not raise a false MITM warning.
func TestHostKey_SFTP_HostKeyAlgorithmsRestrictedToRecordedType(t *testing.T) {
	ed, rs := newEd25519Signer(t), newRSASigner(t)
	for _, only := range []ssh.Signer{ed, rs} {
		only := only
		t.Run(only.PublicKey().Type(), func(t *testing.T) {
			useTempKnownHosts(t)
			srv := startSwitchableSFTPServer(t, only)
			ctx := context.Background()
			s1 := NewSFTPFileSource(srv.profile())
			if _, err := s1.List(ctx, "/"); err != nil {
				t.Fatal(err)
			}
			s1.Close()
			if info, _ := GetKnownHost("sftp", "127.0.0.1", srv.port); info == nil || info.Algorithm != only.PublicKey().Type() {
				t.Fatalf("recorded %+v, want %s", info, only.PublicKey().Type())
			}
			// Server now offers both key types.
			srv.setKey(t, ed, rs)
			s2 := NewSFTPFileSource(srv.profile())
			defer s2.Close()
			if _, err := s2.List(ctx, "/"); err != nil {
				t.Fatalf("server offering an extra key type must still match the recorded %s key: %v", only.PublicKey().Type(), err)
			}
		})
	}
}

func TestHostKey_SSHAlgorithmsForRecordedKeyType(t *testing.T) {
	cases := map[string][]string{
		ssh.KeyAlgoRSA:      {ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA},
		ssh.KeyAlgoED25519:  {ssh.KeyAlgoED25519},
		ssh.KeyAlgoECDSA256: {ssh.KeyAlgoECDSA256},
		"":                  nil,
	}
	for in, want := range cases {
		got := sshHostKeyAlgorithmsFor(in)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("sshHostKeyAlgorithmsFor(%q) = %v, want %v", in, got, want)
		}
	}
}
