package ncommander

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Larger than anything the socket buffers and HTTP/2 windows can hold, so a
// download nobody reads stays running.
const transferTestSize = 64 << 20

type transferProto struct {
	name string
	tls  bool
	h2   bool
}

// The guest app speaks HTTP/2 over TLS; tunnels and other clients HTTP/1.1.
var transferProtos = []transferProto{
	{name: "http1"},
	{name: "http1-tls", tls: true},
	{name: "http2-tls", tls: true, h2: true},
}

type transferFixture struct {
	t      *testing.T
	mgr    *NCShareHostManager
	proto  transferProto
	dir    string
	info   *NCShareInfo
	token  string
	client *http.Client
	frozen atomic.Bool // the client stops reading its sockets
}

type freezableConn struct {
	net.Conn
	frozen *atomic.Bool
	closed chan struct{}
}

func (c *freezableConn) Read(p []byte) (int, error) {
	for c.frozen.Load() {
		select {
		case <-c.closed:
			return 0, net.ErrClosed
		case <-time.After(5 * time.Millisecond):
		}
	}
	return c.Conn.Read(p)
}

func (c *freezableConn) Close() error {
	select {
	case <-c.closed:
	default:
		close(c.closed)
	}
	return c.Conn.Close()
}

func newTransferFixture(t *testing.T, proto transferProto) *transferFixture {
	t.Helper()
	f := &transferFixture{t: t, proto: proto, dir: t.TempDir()}
	f.writeSparse(filepath.Join(f.dir, "big.zip"))
	if err := os.WriteFile(filepath.Join(f.dir, "small.txt"), []byte("small"), 0644); err != nil {
		t.Fatal(err)
	}

	state := t.TempDir()
	f.mgr = NewNCShareHostManager()
	f.mgr.SetCertDir(state)
	f.mgr.SetStoragePath(filepath.Join(state, "nc_shares.json"))
	f.mgr.SetUseTLS(proto.tls)
	if err := f.mgr.StartServer("127.0.0.1:0"); err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	t.Cleanup(func() { _ = f.mgr.Close() })

	f.info = f.share(NCShareCreateRequest{LocalPath: f.dir, Permission: NCSharePermRW})
	payload, _, err := ParseMagnetURI(f.info.MagnetURI)
	if err != nil {
		t.Fatalf("ParseMagnetURI: %v", err)
	}
	f.token = payload.Token

	var protocols http.Protocols
	protocols.SetHTTP1(!proto.h2)
	protocols.SetHTTP2(proto.h2)
	tr := &http.Transport{
		Protocols:       &protocols,
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			_ = c.(*net.TCPConn).SetReadBuffer(32 << 10)
			return &freezableConn{Conn: c, frozen: &f.frozen, closed: make(chan struct{})}, nil
		},
	}
	f.client = &http.Client{Transport: tr, Timeout: 30 * time.Second}
	// Runs before the manager is closed.
	t.Cleanup(func() {
		f.frozen.Store(false)
		tr.CloseIdleConnections()
	})
	return f
}

func (f *transferFixture) writeSparse(p string) {
	f.t.Helper()
	if err := os.WriteFile(p, nil, 0644); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Truncate(p, transferTestSize); err != nil {
		f.t.Fatal(err)
	}
}

func (f *transferFixture) share(req NCShareCreateRequest) *NCShareInfo {
	f.t.Helper()
	info, err := f.mgr.CreateShare(req)
	if err != nil {
		f.t.Fatalf("CreateShare: %v", err)
	}
	return info
}

func (f *transferFixture) request(method, endpoint, clientID string, body io.Reader) *http.Request {
	f.t.Helper()
	req, err := http.NewRequest(method, f.mgr.BaseURL()+"/api/v1/share/"+f.info.ShareID+"/"+endpoint, body)
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set(HeaderNCShareAuthorization, "Bearer "+f.token)
	req.Header.Set(HeaderNCShareClientID, clientID)
	return req
}

// open starts a GET and returns with the response body still unread.
func (f *transferFixture) open(req *http.Request) *http.Response {
	f.t.Helper()
	resp, err := f.client.Do(req)
	if err != nil {
		f.t.Fatalf("GET: %v", err)
	}
	f.t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		f.t.Fatalf("GET status %d", resp.StatusCode)
	}
	if f.proto.h2 != (resp.ProtoMajor == 2) {
		f.t.Fatalf("unexpected protocol %s", resp.Proto)
	}
	return resp
}

func (f *transferFixture) download(clientID, name string) *http.Response {
	f.t.Helper()
	return f.open(f.request(http.MethodGet, "download?path="+name, clientID, nil))
}

func (f *transferFixture) webDownload(info *NCShareInfo, route string) *http.Response {
	f.t.Helper()
	tok := extractTokenFromWebURL(f.t, info.WebURL)
	req, err := http.NewRequest(http.MethodGet, f.mgr.BaseURL()+"/d/"+info.ShareID+"/"+route+"?t="+tok, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.open(req)
}

// upload starts a PUT that sends a first chunk and then nothing more.
func (f *transferFixture) upload(clientID, name string) (result <-chan int) {
	f.t.Helper()
	pr, pw := io.Pipe()
	f.t.Cleanup(func() { _ = pw.CloseWithError(io.ErrUnexpectedEOF) })
	req := f.request(http.MethodPut, "upload?path="+name, clientID, pr)
	status := make(chan int, 1)
	go func() {
		resp, err := f.client.Do(req)
		if err != nil {
			status <- 0
			return
		}
		resp.Body.Close()
		status <- resp.StatusCode
	}()
	go func() { _, _ = pw.Write([]byte(strings.Repeat("x", 1024))) }()
	return status
}

func (f *transferFixture) session(clientID string) NCShareSession {
	f.t.Helper()
	status, err := f.mgr.GetShareStatus(f.info.ShareID)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, s := range status.Sessions {
		if s.ClientID == clientID {
			return s
		}
	}
	f.t.Fatalf("no session for %s", clientID)
	return NCShareSession{}
}

func (f *transferFixture) kick(clientID string) {
	f.t.Helper()
	if err := f.mgr.KickSession(f.info.ShareID, f.session(clientID).SessionID); err != nil {
		f.t.Fatalf("KickSession: %v", err)
	}
}

// waitRunning waits until the server has exactly n requests left. The clients
// read nothing meanwhile.
func (f *transferFixture) waitRunning(n int) {
	f.t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for f.mgr.ActiveTransferCount() != n {
		if time.Now().After(deadline) {
			f.t.Fatalf("running requests = %d, want %d", f.mgr.ActiveTransferCount(), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (f *transferFixture) tempFiles() []string {
	f.t.Helper()
	found, err := filepath.Glob(filepath.Join(f.dir, ".nc_upload_*"))
	if err != nil {
		f.t.Fatal(err)
	}
	return found
}

func (f *transferFixture) waitTempFiles(n int) {
	f.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for len(f.tempFiles()) != n {
		if time.Now().After(deadline) {
			f.t.Fatalf("temporary files = %v, want %d", f.tempFiles(), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func assertCut(t *testing.T, label string, resp *http.Response) {
	t.Helper()
	n, err := io.Copy(io.Discard, resp.Body)
	if err == nil || n >= transferTestSize {
		t.Errorf("%s: read %d bytes, err %v; want an aborted transfer", label, n, err)
	}
}

func forEachProto(t *testing.T, test func(t *testing.T, f *transferFixture)) {
	for _, proto := range transferProtos {
		t.Run(proto.name, func(t *testing.T) { test(t, newTransferFixture(t, proto)) })
	}
}

func TestNCShareKick_AllDownloadsOfTheGuestOnly(t *testing.T) {
	forEachProto(t, func(t *testing.T, f *transferFixture) {
		first := f.download("guest-a", "big.zip")
		second := f.download("guest-a", "big.zip")
		other := f.download("guest-b", "big.zip")
		f.waitRunning(3)

		f.kick("guest-a")
		f.waitRunning(1)
		assertCut(t, "first", first)
		assertCut(t, "second", second)

		if n, err := io.Copy(io.Discard, other.Body); err != nil || n != transferTestSize {
			t.Errorf("other guest: read %d bytes, err %v", n, err)
		}
	})
}

func TestNCShareKick_AfterASmallDownloadFinished(t *testing.T) {
	forEachProto(t, func(t *testing.T, f *transferFixture) {
		big := f.download("guest-a", "big.zip")
		small := f.download("guest-a", "small.txt")
		if _, err := io.Copy(io.Discard, small.Body); err != nil {
			t.Fatal(err)
		}
		f.waitRunning(1)
		if got := f.session("guest-a").ActiveTransfer; got != "big.zip" {
			t.Errorf("ActiveTransfer = %q while big.zip is running", got)
		}

		f.kick("guest-a")
		f.waitRunning(0)
		assertCut(t, "big", big)
		if got := f.session("guest-a").ActiveTransfer; got != "" {
			t.Errorf("ActiveTransfer = %q with nothing running", got)
		}
	})
}

func TestNCShareKick_StalledUploads(t *testing.T) {
	forEachProto(t, func(t *testing.T, f *transferFixture) {
		if err := os.WriteFile(filepath.Join(f.dir, "old.bin"), []byte("old content"), 0644); err != nil {
			t.Fatal(err)
		}
		first := f.upload("guest-a", "new.bin")
		second := f.upload("guest-a", "old.bin")
		f.waitTempFiles(2)

		f.kick("guest-a")
		f.waitRunning(0)
		f.waitTempFiles(0)
		for _, result := range []<-chan int{first, second} {
			select {
			case status := <-result:
				if status == http.StatusOK || status == http.StatusCreated {
					t.Errorf("kicked upload reported status %d", status)
				}
			case <-time.After(3 * time.Second):
				t.Error("guest did not learn that the upload ended")
			}
		}
		if _, err := os.Stat(filepath.Join(f.dir, "new.bin")); !os.IsNotExist(err) {
			t.Errorf("new.bin exists after kick: %v", err)
		}
		if data, err := os.ReadFile(filepath.Join(f.dir, "old.bin")); err != nil || string(data) != "old content" {
			t.Errorf("old.bin = %q, %v", data, err)
		}
	})
}

// startEveryKind starts a direct download, a stalled upload, a web link file
// and a web link ZIP.
func startEveryKind(t *testing.T, f *transferFixture) (cut []*http.Response, linkFile, linkDir *NCShareInfo) {
	t.Helper()
	linkFile = f.share(NCShareCreateRequest{LocalPath: filepath.Join(f.dir, "big.zip"), ShareKind: NCShareKindWebLink})
	linkDir = f.share(NCShareCreateRequest{LocalPath: f.dir, ShareKind: NCShareKindWebLink})
	cut = []*http.Response{
		f.download("guest-a", "big.zip"),
		f.webDownload(linkFile, "raw"),
		f.webDownload(linkDir, "zip"),
	}
	f.upload("guest-a", "new.bin")
	f.waitTempFiles(1)
	f.waitRunning(4)
	return cut, linkFile, linkDir
}

func TestNCShareStopShare_EndsItsTransfers(t *testing.T) {
	forEachProto(t, func(t *testing.T, f *transferFixture) {
		cut, linkFile, linkDir := startEveryKind(t, f)
		for i, id := range []string{f.info.ShareID, linkFile.ShareID, linkDir.ShareID} {
			if err := f.mgr.StopShare(id); err != nil {
				t.Fatalf("StopShare %d: %v", i, err)
			}
		}
		f.waitRunning(0)
		f.waitTempFiles(0)
		for i, resp := range cut {
			assertCut(t, []string{"download", "web file", "zip"}[i], resp)
		}
	})
}

func TestNCShareStopShare_LeavesOtherShares(t *testing.T) {
	forEachProto(t, func(t *testing.T, f *transferFixture) {
		linkFile := f.share(NCShareCreateRequest{LocalPath: filepath.Join(f.dir, "big.zip"), ShareKind: NCShareKindWebLink})
		direct := f.download("guest-a", "big.zip")
		web := f.webDownload(linkFile, "raw")
		f.waitRunning(2)

		if err := f.mgr.StopShare(f.info.ShareID); err != nil {
			t.Fatal(err)
		}
		f.waitRunning(1)
		assertCut(t, "download", direct)
		if n, err := io.Copy(io.Discard, web.Body); err != nil || n != transferTestSize {
			t.Errorf("other share: read %d bytes, err %v", n, err)
		}
	})
}

func TestNCShareStopAllShares_EndsEveryTransfer(t *testing.T) {
	forEachProto(t, func(t *testing.T, f *transferFixture) {
		cut, _, _ := startEveryKind(t, f)
		if err := f.mgr.StopAllShares(); err != nil {
			t.Fatal(err)
		}
		f.waitRunning(0)
		f.waitTempFiles(0)
		for i, resp := range cut {
			assertCut(t, []string{"download", "web file", "zip"}[i], resp)
		}
	})
}

// A guest that stops reading the socket, not only the response body: the HTTP/2
// stream reset cannot be sent, so the connection has to be closed.
func TestNCShareKick_PeerThatStoppedReadingTheSocket(t *testing.T) {
	old := ncShareAbortGrace
	ncShareAbortGrace = 200 * time.Millisecond
	t.Cleanup(func() { ncShareAbortGrace = old })

	forEachProto(t, func(t *testing.T, f *transferFixture) {
		f.download("guest-a", "big.zip")
		f.frozen.Store(true)
		time.Sleep(300 * time.Millisecond) // let the socket buffers fill
		f.waitRunning(1)

		f.kick("guest-a")
		f.waitRunning(0)
	})
}

type eofHookReader struct {
	r    io.Reader
	hook func()
}

func (h *eofHookReader) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	if err == io.EOF {
		h.hook()
	}
	return n, err
}

func TestNCShareStopShare_AfterTheLastByteOfAnUpload(t *testing.T) {
	mgr, info, dir := setupTestShareHost(t, NCSharePermRW, "")
	payload, _, err := ParseMagnetURI(info.MagnetURI)
	if err != nil {
		t.Fatal(err)
	}
	body := &eofHookReader{r: strings.NewReader("new content"), hook: func() {
		if err := mgr.StopShare(info.ShareID); err != nil {
			t.Error(err)
		}
	}}
	req := httptest.NewRequest(http.MethodPut, "/api/v1/share/"+info.ShareID+"/upload?path=welcome.txt", body)
	req.Header.Set(HeaderNCShareAuthorization, "Bearer "+payload.Token)
	mgr.ServeHTTP(httptest.NewRecorder(), req)

	if data, err := os.ReadFile(filepath.Join(dir, "welcome.txt")); err != nil || string(data) != "Hello NCShare" {
		t.Errorf("welcome.txt = %q, %v", data, err)
	}
}

func TestNCShareTransfer_RegisterRefusedAfterKickOrStop(t *testing.T) {
	f := newTransferFixture(t, transferProtos[0])
	small := f.download("guest-a", "small.txt")
	_, _ = io.Copy(io.Discard, small.Body)
	inst, _ := f.mgr.GetShare(f.info.ShareID)
	sessID := f.session("guest-a").SessionID
	begin := func(sess string) bool {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		_, xfer, ok := inst.beginTransfer(httptest.NewRecorder(), req, sess, "small.txt", false)
		if ok {
			inst.endTransfer(xfer)
		}
		return ok
	}

	if !begin(sessID) {
		t.Fatal("registration refused before kick")
	}
	f.kick("guest-a")
	if begin(sessID) {
		t.Error("registered for a kicked session")
	}
	if !begin("") {
		t.Error("kick also refused a web link download")
	}
	if err := f.mgr.StopShare(f.info.ShareID); err != nil {
		t.Fatal(err)
	}
	if begin("") {
		t.Error("registered on a stopped share")
	}
}

func TestNCShareKick_StalledEditorSave(t *testing.T) {
	forEachProto(t, func(t *testing.T, f *transferFixture) {
		target := filepath.Join(f.dir, "note.txt")
		if err := os.WriteFile(target, []byte("old content"), 0644); err != nil {
			t.Fatal(err)
		}
		pr, pw := io.Pipe()
		t.Cleanup(func() { _ = pw.Close() })
		go func() {
			if resp, err := f.client.Do(f.request(http.MethodPut, "content?path=note.txt", "guest-a", pr)); err == nil {
				resp.Body.Close()
			}
		}()
		_, _ = pw.Write([]byte("new content"))
		f.waitRunning(1)
		deadline := time.Now().Add(2 * time.Second)
		for f.sessionTransfer("guest-a") == "" {
			if time.Now().After(deadline) {
				t.Fatal("the save is not a running transfer")
			}
			time.Sleep(5 * time.Millisecond)
		}

		f.kick("guest-a")
		f.waitRunning(0)
		if got, _ := os.ReadFile(target); string(got) != "old content" {
			t.Errorf("note.txt = %q after the kick", got)
		}
	})
}

// sessionTransfer is session().ActiveTransfer, or "" before the session exists.
func (f *transferFixture) sessionTransfer(clientID string) string {
	f.t.Helper()
	status, err := f.mgr.GetShareStatus(f.info.ShareID)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, s := range status.Sessions {
		if s.ClientID == clientID {
			return s.ActiveTransfer
		}
	}
	return ""
}
