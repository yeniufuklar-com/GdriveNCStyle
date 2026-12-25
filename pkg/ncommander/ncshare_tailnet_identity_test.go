package ncommander

import (
	"bufio"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"tailscale.com/ipn"

	"gdrive_mirror_wails/pkg/appdir"
)

type addrConn struct {
	net.Conn
	remote net.Addr
}

func (c addrConn) RemoteAddr() net.Addr { return c.remote }

// addrListener hands out loopback connections that report a chosen remote address.
type addrListener struct {
	net.Listener
	wrap func(net.Conn) net.Conn
}

func (l addrListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return l.wrap(c), nil
}

func newAddrListener(t *testing.T, wrap func(net.Conn) net.Conn) addrListener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return addrListener{Listener: ln, wrap: wrap}
}

// startTestForwarder runs the real tailnet forwarder for a guest that has the given address.
func startTestForwarder(t *testing.T, guest string, port int) string {
	t.Helper()
	remote := net.TCPAddrFromAddrPort(netip.MustParseAddrPort(guest))
	ln := newAddrListener(t, func(c net.Conn) net.Conn { return addrConn{c, remote} })
	go acceptAndPipeTailnet(ln, port)
	return ln.Addr().String()
}

func newIdentityHost(t *testing.T, pin string) (*NCShareHostManager, *NCShareInfo) {
	t.Helper()
	return newIdentityHostTLS(t, true, pin)
}

func newIdentityHostTLS(t *testing.T, useTLS bool, pin string) (*NCShareHostManager, *NCShareInfo) {
	t.Helper()
	t.Cleanup(appdir.Override(t.TempDir()))
	mgr := NewNCShareHostManager()
	mgr.SetUseTLS(useTLS)
	t.Cleanup(func() { _ = mgr.Close() })
	if err := mgr.StartServer("127.0.0.1:0"); err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	info, err := mgr.CreateShare(NCShareCreateRequest{LocalPath: t.TempDir(), Name: "s", Permission: NCSharePermRO, PIN: pin})
	if err != nil {
		t.Fatalf("CreateShare: %v", err)
	}
	return mgr, info
}

func identityClient(t *testing.T) *http.Client {
	tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, Timeout: 5 * time.Second}
}

var spoofedHeaders = map[string]string{
	"CF-Connecting-IP": "198.51.100.1",
	"X-Forwarded-For":  "198.51.100.2",
	"X-Real-IP":        "198.51.100.3",
	"Forwarded":        "for=198.51.100.4",
}

func getInfo(t *testing.T, client *http.Client, base string, mgr *NCShareHostManager, info *NCShareInfo, clientID, pin string, headers map[string]string) int {
	t.Helper()
	req, err := http.NewRequest("GET", base+"/api/v1/share/"+info.ShareID+"/info", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set(HeaderNCShareAuthorization, "Bearer "+shareToken(mgr, info.ShareID))
	if clientID != "" {
		req.Header.Set(HeaderNCShareClientID, clientID)
	}
	if pin != "" {
		req.Header.Set(HeaderNCSharePIN, pin)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// sessionIPs maps client IDs to the address shown in the guest list.
func sessionIPs(mgr *NCShareHostManager, shareID string) map[string]string {
	mgr.mu.RLock()
	inst := mgr.shares[shareID]
	mgr.mu.RUnlock()
	inst.mu.RLock()
	defer inst.mu.RUnlock()
	out := map[string]string{}
	for _, s := range inst.Sessions {
		out[s.ClientID] = s.RemoteIP
	}
	return out
}

func TestNCShareTailnetForwarder_GuestsHaveOwnPINLockout(t *testing.T) {
	mgr, info := newIdentityHost(t, "4321")
	a := "https://" + startTestForwarder(t, "100.64.0.11:40001", mgr.Port())
	b := "https://" + startTestForwarder(t, "100.64.0.12:40002", mgr.Port())
	client := identityClient(t)

	for i := 0; i < 6; i++ {
		getInfo(t, client, a, mgr, info, "guest-a", "0000", nil)
	}
	if code := getInfo(t, client, a, mgr, info, "guest-a", "4321", nil); code != http.StatusTooManyRequests {
		t.Fatalf("guest A should be locked out, got %d", code)
	}
	if code := getInfo(t, client, b, mgr, info, "guest-b", "4321", nil); code != http.StatusOK {
		t.Fatalf("guest B should still get in, got %d", code)
	}
}

func TestNCShareTailnetForwarder_IgnoresGuestHeaders(t *testing.T) {
	for _, useTLS := range []bool{true, false} {
		t.Run("tls="+strconv.FormatBool(useTLS), func(t *testing.T) {
			mgr, info := newIdentityHostTLS(t, useTLS, "")
			scheme := "http://"
			if useTLS {
				scheme = "https://"
			}
			base := scheme + startTestForwarder(t, "[::ffff:100.64.0.13]:40003", mgr.Port())
			client := identityClient(t)

			if code := getInfo(t, client, base, mgr, info, "", "", spoofedHeaders); code != http.StatusOK {
				t.Fatalf("status %d", code)
			}
			got := sessionIPs(mgr, info.ShareID)
			if len(got) != 1 || got["client-100.64.0.13"] != "100.64.0.13" {
				t.Fatalf("guest list = %v, want client-100.64.0.13 at 100.64.0.13", got)
			}
		})
	}
}

// The record can be gone while the server still works through buffered requests.
func TestNCShareTailnetForwarder_AddressSurvivesRecordRemoval(t *testing.T) {
	for _, useTLS := range []bool{true, false} {
		t.Run("tls="+strconv.FormatBool(useTLS), func(t *testing.T) {
			mgr, info := newIdentityHostTLS(t, useTLS, "")
			addr := startTestForwarder(t, "100.64.0.14:40004", mgr.Port())

			conn, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			if useTLS {
				tc := tls.Client(conn, &tls.Config{InsecureSkipVerify: true})
				if err := tc.Handshake(); err != nil {
					t.Fatalf("handshake: %v", err)
				}
				conn = tc
			}
			br := bufio.NewReader(conn)
			send := func(clientID string) {
				req, _ := http.NewRequest("GET", "http://x/api/v1/share/"+info.ShareID+"/info", nil)
				req.Header.Set(HeaderNCShareAuthorization, "Bearer "+shareToken(mgr, info.ShareID))
				req.Header.Set(HeaderNCShareClientID, clientID)
				req.Header.Set("CF-Connecting-IP", "198.51.100.1")
				if err := req.Write(conn); err != nil {
					t.Fatalf("write: %v", err)
				}
				resp, err := http.ReadResponse(br, req)
				if err != nil {
					t.Fatalf("read: %v", err)
				}
				_, _ = bufio.NewReader(resp.Body).WriteTo(discardWriter{})
				_ = resp.Body.Close()
			}
			// With TLS the handshake is all that has happened; without it, one request has.
			if !useTLS {
				send("first")
			}
			tailnetSources.Clear()
			send("later")
			if got := sessionIPs(mgr, info.ShareID)["later"]; got != "100.64.0.14" {
				t.Fatalf("address after record removal = %q", got)
			}
		})
	}
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

func TestNCShareTailnetForwarder_RemovesRecordOnClose(t *testing.T) {
	mgr, info := newIdentityHost(t, "")
	base := "https://" + startTestForwarder(t, "100.64.0.15:40005", mgr.Port())
	client := identityClient(t)
	if code := getInfo(t, client, base, mgr, info, "g", "", nil); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	count := func() (n int) {
		tailnetSources.Range(func(_, _ any) bool { n++; return true })
		return n
	}
	if count() == 0 {
		t.Fatal("expected a record while the connection is open")
	}
	client.CloseIdleConnections()
	deadline := time.Now().Add(5 * time.Second)
	for count() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("%d records left after close", count())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// startTestFunnel runs the real shared Funnel proxy on a loopback TLS listener.
func startTestFunnel(t *testing.T, cert tls.Certificate, scheme string, port int, wrap func(net.Conn) net.Conn) string {
	t.Helper()
	resetSharedTsnetFunnel()
	t.Cleanup(resetSharedTsnetFunnel)
	ln := newAddrListener(t, wrap)
	listen := func() (net.Listener, error) {
		return tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{cert}}), nil
	}
	if _, err := acquireSharedTsnetFunnel("test|"+t.Name(), scheme, port, "test.example.ts.net", true, listen, nil); err != nil {
		t.Fatalf("funnel: %v", err)
	}
	return "https://" + ln.Addr().String()
}

func funnelWrap(src string) func(net.Conn) net.Conn {
	// The connection's own address stands for the Funnel relay.
	relay := net.TCPAddrFromAddrPort(netip.MustParseAddrPort("100.100.100.100:999"))
	return func(c net.Conn) net.Conn {
		return &ipn.FunnelConn{Conn: addrConn{c, relay}, Src: netip.MustParseAddrPort(src)}
	}
}

func TestNCShareFunnelProxy_UsesFunnelSourceThroughTLS(t *testing.T) {
	mgr, info := newIdentityHost(t, "")
	base := startTestFunnel(t, *mgr.tlsCert, "https", mgr.Port(), funnelWrap("203.0.113.7:5555"))

	if code := getInfo(t, identityClient(t), base, mgr, info, "", "", spoofedHeaders); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	got := sessionIPs(mgr, info.ShareID)
	if len(got) != 1 || got["client-203.0.113.7"] != "203.0.113.7" {
		t.Fatalf("guest list = %v, want 203.0.113.7", got)
	}
}

func TestNCShareFunnelProxy_SetsOnlyItsOwnAddressHeader(t *testing.T) {
	mgr, _ := newIdentityHost(t, "")
	var seen atomic.Pointer[http.Request]
	backend := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seen.Store(r.Clone(r.Context()))
	}))
	t.Cleanup(backend.Close)
	u, _ := url.Parse(backend.URL)
	port, _ := strconv.Atoi(u.Port())

	cases := []struct {
		name string
		wrap func(net.Conn) net.Conn
		want string
	}{
		{"funnel", funnelWrap("[2001:db8::7]:5555"), "2001:db8::7"},
		// A tailnet guest on :443 has no FunnelConn.
		{"tailnet", func(c net.Conn) net.Conn {
			return addrConn{c, net.TCPAddrFromAddrPort(netip.MustParseAddrPort("100.64.0.16:1234"))}
		}, "100.64.0.16"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := startTestFunnel(t, *mgr.tlsCert, "http", port, tc.wrap)
			req, _ := http.NewRequest("GET", base+"/d/x?t=1;2&u=3", nil)
			req.Host = "test.example.ts.net"
			for k, v := range spoofedHeaders {
				req.Header.Set(k, v)
			}
			// Naming our header as hop-by-hop must not make the proxy drop it.
			req.Header.Set("Connection", "X-Real-IP, CF-Connecting-IP")
			resp, err := identityClient(t).Do(req)
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			_ = resp.Body.Close()

			got := seen.Load()
			for _, h := range []string{"CF-Connecting-IP", "X-Forwarded-For", "Forwarded"} {
				if v := got.Header.Values(h); len(v) != 0 {
					t.Errorf("%s reached the server: %v", h, v)
				}
			}
			if v := got.Header.Values("X-Real-IP"); len(v) != 1 || v[0] != tc.want {
				t.Errorf("X-Real-IP = %v, want [%s]", v, tc.want)
			}
			if got.Header.Get("X-Forwarded-Proto") != "https" || got.Host != "test.example.ts.net" || got.URL.RawQuery != "t=1;2&u=3" {
				t.Errorf("proto=%q host=%q query=%q", got.Header.Get("X-Forwarded-Proto"), got.Host, got.URL.RawQuery)
			}
		})
	}
}

func TestNCShareSession_ShowsAddressFromLocalTunnelHeader(t *testing.T) {
	mgr, info := newIdentityHost(t, "")
	code := getInfo(t, identityClient(t), mgr.BaseURL(), mgr, info, "cf", "", map[string]string{"CF-Connecting-IP": "198.51.100.77"})
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if got := sessionIPs(mgr, info.ShareID)["cf"]; got != "198.51.100.77" {
		t.Fatalf("guest list address = %q", got)
	}
}

func shareToken(mgr *NCShareHostManager, shareID string) string {
	mgr.mu.RLock()
	defer mgr.mu.RUnlock()
	return mgr.shares[shareID].Token
}
