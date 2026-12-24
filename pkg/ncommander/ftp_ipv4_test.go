package ncommander

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/textproto"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/config"
)

const fakeFTPHost = "ftp.example.test"

// dualFTP is an in-process FTP server with one listener on [::1] and one on
// 127.0.0.1, both on the same port.
type dualFTP struct {
	port   int
	v6, v4 *dualSide

	mu      sync.Mutex
	files   map[string]string
	folders map[string]bool
}

type dualSide struct {
	srv *dualFTP
	ln  net.Listener

	// data: "" works, "refuse" announces a closed port, "425" refuses
	// EPSV/PASV with a 425 reply.
	data atomic.Value
	// hook, when set, may take over a data command after the data connection
	// is open; it returns the final reply ("" = not handled).
	hook atomic.Value // func(cmd, arg string, c net.Conn) string

	tlsCert atomic.Pointer[tls.Certificate]

	controls, logins, transfers, noops atomic.Int32
	// silentNoop leaves NOOP unanswered.
	silentNoop atomic.Bool
}

func (d *dualSide) mode() string     { v, _ := d.data.Load().(string); return v }
func (d *dualSide) setMode(m string) { d.data.Store(m) }

func startDualFTP(t *testing.T, tlsCert *testCert) *dualFTP {
	t.Helper()
	var l4, l6 net.Listener
	for try := 0; ; try++ {
		a, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		b, err := net.Listen("tcp6", "[::1]:"+strconv.Itoa(a.Addr().(*net.TCPAddr).Port))
		if err == nil {
			l4, l6 = a, b
			break
		}
		a.Close()
		if try == 20 {
			t.Skipf("no IPv6 loopback: %v", err)
		}
	}
	srv := &dualFTP{
		port:    l4.Addr().(*net.TCPAddr).Port,
		files:   map[string]string{"/a.txt": "hello world"},
		folders: map[string]bool{"/": true},
	}
	srv.v4 = &dualSide{srv: srv, ln: l4}
	srv.v6 = &dualSide{srv: srv, ln: l6}
	for _, d := range []*dualSide{srv.v4, srv.v6} {
		d := d
		if tlsCert != nil {
			d.setCert(tlsCert)
		}
		t.Cleanup(func() { d.ln.Close() })
		go func() {
			for {
				c, err := d.ln.Accept()
				if err != nil {
					return
				}
				d.controls.Add(1)
				go d.serve(d.wrap(c))
			}
		}()
	}
	return srv
}

func (d *dualSide) setCert(c *testCert) {
	d.tlsCert.Store(&c.tlsCert)
}

func (d *dualSide) wrap(c net.Conn) net.Conn {
	if d.tlsCert.Load() == nil {
		return c
	}
	return tls.Server(c, &tls.Config{
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return d.tlsCert.Load(), nil },
	})
}

func (d *dualSide) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	say := func(format string, a ...any) { fmt.Fprintf(c, format+"\r\n", a...) }
	say("220 ready")

	var dataLn net.Listener
	defer func() {
		if dataLn != nil {
			dataLn.Close()
		}
	}()
	listen := func() (int, bool) {
		host := d.ln.Addr().(*net.TCPAddr).IP.String()
		l, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
		if err != nil {
			say("421 no port")
			return 0, false
		}
		port := l.Addr().(*net.TCPAddr).Port
		if dataLn != nil {
			dataLn.Close()
		}
		if d.mode() == "refuse" {
			l.Close()
			dataLn = nil
		} else {
			dataLn = l
		}
		return port, true
	}
	cwd, renameFrom := "/", ""
	abs := func(p string) string {
		if strings.HasPrefix(p, "/") {
			return p
		}
		return strings.TrimSuffix(cwd, "/") + "/" + p
	}
	s := d.srv

	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd, arg, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		switch cmd {
		case "USER":
			say("331 password please")
		case "PASS":
			d.logins.Add(1)
			if arg != "secret" {
				say("530 Login incorrect")
				continue
			}
			say("230 ok")
		case "FEAT":
			say("211-Features:\r\n211 End")
		case "NOOP":
			d.noops.Add(1)
			if !d.silentNoop.Load() {
				say("200 ok")
			}
		case "TYPE", "PBSZ", "PROT":
			say("200 ok")
		case "EPSV", "PASV":
			if d.mode() == "425" {
				say("425 You cannot use PASV on IPv6 connections. Use EPSV instead.")
				continue
			}
			port, ok := listen()
			if !ok {
				continue
			}
			if cmd == "EPSV" {
				say("229 Entering Extended Passive Mode (|||%d|)", port)
			} else {
				say("227 Entering Passive Mode (127,0,0,1,%d,%d)", port/256, port%256)
			}
		case "LIST", "RETR", "STOR":
			if dataLn == nil {
				say("425 no data connection")
				continue
			}
			raw, err := dataLn.Accept()
			dataLn.Close()
			dataLn = nil
			if err != nil {
				return
			}
			dc := d.wrap(raw)
			say("150 opening")
			d.transfers.Add(1)
			if h, _ := d.hook.Load().(func(string, string, net.Conn) string); h != nil {
				if reply := h(cmd, abs(arg), dc); reply != "" {
					dc.Close()
					say("%s", reply)
					continue
				}
			}
			reply := "226 done"
			switch cmd {
			case "LIST":
				io.WriteString(dc, s.listing(abs(arg)))
			case "RETR":
				s.mu.Lock()
				body, ok := s.files[abs(arg)]
				s.mu.Unlock()
				if !ok {
					reply = "550 not found"
				}
				io.WriteString(dc, body)
			case "STOR":
				b, err := io.ReadAll(dc)
				if err != nil {
					reply = "426 aborted"
				}
				s.mu.Lock()
				s.files[abs(arg)] = string(b)
				s.mu.Unlock()
			}
			dc.Close()
			say("%s", reply)
		case "RNFR":
			renameFrom = abs(arg)
			say("350 go on")
		case "RNTO":
			s.mu.Lock()
			s.files[abs(arg)] = s.files[renameFrom]
			delete(s.files, renameFrom)
			s.mu.Unlock()
			say("250 ok")
		case "DELE":
			p := abs(arg)
			s.mu.Lock()
			_, ok := s.files[p]
			delete(s.files, p)
			s.mu.Unlock()
			if ok {
				say("250 ok")
			} else {
				say("550 no such file")
			}
		case "RMD":
			p := abs(arg)
			s.mu.Lock()
			ok := s.folders[p] && !s.hasChildren(p)
			if ok {
				delete(s.folders, p)
			}
			s.mu.Unlock()
			if ok {
				say("250 ok")
			} else {
				say("550 cannot remove")
			}
		case "CWD":
			p := abs(arg)
			s.mu.Lock()
			ok := s.folders[p]
			s.mu.Unlock()
			if ok {
				cwd = p
				say("250 ok")
			} else {
				say("550 no such folder")
			}
		case "CDUP":
			if i := strings.LastIndex(cwd, "/"); i > 0 {
				cwd = cwd[:i]
			} else {
				cwd = "/"
			}
			say("250 ok")
		case "PWD":
			say("257 \"%s\"", cwd)
		case "QUIT":
			say("221 bye")
			return
		default:
			say("502 not implemented")
		}
	}
}

// hasChildren and listing: the caller of hasChildren holds s.mu.
func (s *dualFTP) hasChildren(dir string) bool {
	prefix := strings.TrimSuffix(dir, "/") + "/"
	for p := range s.files {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	for p := range s.folders {
		if p != dir && strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

func (s *dualFTP) listing(dir string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	prefix := strings.TrimSuffix(dir, "/") + "/"
	child := func(p string) (string, bool) {
		rest, ok := strings.CutPrefix(p, prefix)
		return rest, ok && rest != "" && !strings.Contains(rest, "/")
	}
	for p := range s.folders {
		if n, ok := child(p); ok {
			fmt.Fprintf(&b, "drwxr-xr-x 1 u g 0 Jan 02 2024 %s\r\n", n)
		}
	}
	for p, body := range s.files {
		if n, ok := child(p); ok {
			fmt.Fprintf(&b, "-rw-r--r-- 1 u g %d Jan 02 2024 %s\r\n", len(body), n)
		}
	}
	return b.String()
}

func (s *dualFTP) file(p string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.files[p]
	return v, ok
}

func (s *dualFTP) profile() config.RemoteServerProfile {
	return config.RemoteServerProfile{Protocol: "ftp", Host: fakeFTPHost, Port: s.port, Username: "u", Password: "secret", Passive: true}
}

type ftpEnv struct {
	srv     *dualFTP
	lookups atomic.Int32
	clock   atomic.Int64 // offset added to the real time
	log     logCapture
}

// newFTPEnv maps fakeFTPHost to the IPv6 side (as a host name dial) and to
// 127.0.0.1 (as its A record).
func newFTPEnv(t *testing.T, tlsCert *testCert) *ftpEnv {
	t.Helper()
	e := &ftpEnv{srv: startDualFTP(t, tlsCert)}
	useTempKnownHosts(t)
	oldAddr, oldLookup, oldNow := ftpHostAddr, ftpLookupIPv4, ftpNow
	t.Cleanup(func() {
		ftpHostAddr, ftpLookupIPv4, ftpNow = oldAddr, oldLookup, oldNow
		resetFTPIPv4Prefs()
	})
	resetFTPIPv4Prefs()
	ftpHostAddr = func(host string, port int) string {
		if strings.EqualFold(host, fakeFTPHost) {
			return net.JoinHostPort("::1", strconv.Itoa(port))
		}
		return oldAddr(host, port)
	}
	ftpLookupIPv4 = func(context.Context, string) (netip.Addr, error) {
		e.lookups.Add(1)
		return netip.MustParseAddr("127.0.0.1"), nil
	}
	ftpNow = func() time.Time { return time.Now().Add(time.Duration(e.clock.Load())) }
	return e
}

func (e *ftpEnv) source(t *testing.T, p config.RemoteServerProfile) *FTPFileSource {
	t.Helper()
	s := NewFTPFileSource(p)
	s.SetLogger(e.log.log)
	t.Cleanup(s.Close)
	return s
}

func (e *ftpEnv) switchLines() int {
	e.log.mu.Lock()
	defer e.log.mu.Unlock()
	n := 0
	for _, l := range e.log.lines {
		if strings.Contains(l, "IPv4") && strings.Contains(l, fakeFTPHost) {
			n++
		}
	}
	return n
}

func TestFTPIPv4_ListSwitchesAndRemembers(t *testing.T) {
	e := newFTPEnv(t, nil)
	e.srv.v6.setMode("refuse")
	s := e.source(t, e.srv.profile())
	ctx := context.Background()

	got, err := s.List(ctx, "/")
	if err != nil || len(got) != 1 || got[0].Name != "a.txt" {
		t.Fatalf("List = %v, %v", got, err)
	}
	v6 := e.srv.v6.controls.Load()
	if _, err := s.List(ctx, "/"); err != nil {
		t.Fatal(err)
	}
	// Another source for the same server (connection test, second panel).
	if _, err := e.source(t, e.srv.profile()).List(ctx, "/"); err != nil {
		t.Fatal(err)
	}
	if e.srv.v6.controls.Load() != v6 {
		t.Fatal("IPv6 was tried again")
	}
	if n := e.switchLines(); n != 1 {
		t.Fatalf("log lines = %d, want 1: %v", n, e.log.lines)
	}
	if s.GetProfile().Host != fakeFTPHost {
		t.Fatalf("profile changed: %q", s.GetProfile().Host)
	}
}

func TestFTPIPv4_EveryDataOperation(t *testing.T) {
	ops := map[string]func(context.Context, *FTPFileSource) error{
		"download": func(ctx context.Context, s *FTPFileSource) error {
			var b bytes.Buffer
			if err := s.Download(ctx, "/a.txt", &b, nil); err != nil {
				return err
			}
			if b.String() != "hello world" {
				return fmt.Errorf("content %q", b.String())
			}
			return nil
		},
		"upload": func(ctx context.Context, s *FTPFileSource) error {
			return s.Upload(ctx, strings.NewReader("new data"), "/up.txt", 8, nil, nil)
		},
		"exists": func(ctx context.Context, s *FTPFileSource) error {
			ok, err := s.Exists(ctx, "/a.txt")
			if err == nil && !ok {
				err = errors.New("not found")
			}
			return err
		},
		"stat": func(ctx context.Context, s *FTPFileSource) error {
			_, err := s.Stat(ctx, "/a.txt")
			return err
		},
	}
	for name, op := range ops {
		t.Run(name, func(t *testing.T) {
			e := newFTPEnv(t, nil)
			e.srv.v6.setMode("refuse")
			if err := op(context.Background(), e.source(t, e.srv.profile())); err != nil {
				t.Fatal(err)
			}
			if name == "upload" {
				if got, _ := e.srv.file("/up.txt"); got != "new data" {
					t.Fatalf("uploaded %q", got)
				}
			}
			if e.switchLines() != 1 {
				t.Fatalf("log: %v", e.log.lines)
			}
		})
	}
}

func TestFTPIPv4_ManagerTestConnection(t *testing.T) {
	e := newFTPEnv(t, nil)
	e.srv.v6.setMode("refuse")
	m := NewManager(nil, e.log.log, nil)
	ok, err := m.TestConnection(context.Background(), e.srv.profile())
	if !ok || err != nil {
		t.Fatalf("TestConnection = %v, %v", ok, err)
	}
	if e.switchLines() != 1 {
		t.Fatalf("log: %v", e.log.lines)
	}
}

// A missing item listed over IPv4 still proves that IPv4 works.
func TestFTPIPv4_NotFoundOverIPv4Remembers(t *testing.T) {
	e := newFTPEnv(t, nil)
	e.srv.v6.setMode("refuse")
	s := e.source(t, e.srv.profile())
	_, err := s.Stat(context.Background(), "/missing")
	if !errors.Is(err, os.ErrNotExist) || strings.Contains(err.Error(), "dial") {
		t.Fatalf("err = %v", err)
	}
	if e.switchLines() != 1 {
		t.Fatalf("log: %v", e.log.lines)
	}
}

func TestFTPIPv4_425WithPassiveOff(t *testing.T) {
	e := newFTPEnv(t, nil)
	e.srv.v6.setMode("425")
	p := e.srv.profile()
	p.Passive = false
	if _, err := e.source(t, p).List(context.Background(), "/"); err != nil {
		t.Fatal(err)
	}
	if e.switchLines() != 1 {
		t.Fatalf("log: %v", e.log.lines)
	}
}

func TestFTPIPv4_LoginErrorIsNotRepeated(t *testing.T) {
	e := newFTPEnv(t, nil)
	p := e.srv.profile()
	p.Password = "wrong"
	_, err := e.source(t, p).List(context.Background(), "/")
	var tp *textproto.Error
	if !errors.As(err, &tp) || tp.Code != 530 {
		t.Fatalf("err = %v", err)
	}
	if n := e.srv.v6.logins.Load() + e.srv.v4.logins.Load(); n != 1 || e.lookups.Load() != 0 {
		t.Fatalf("logins = %d, lookups = %d", n, e.lookups.Load())
	}
}

type failingWriter struct {
	err    error
	writes int
}

func (w *failingWriter) Write([]byte) (int, error) {
	w.writes++
	return 0, w.err
}

func TestFTPIPv4_NoRepeatAfterData(t *testing.T) {
	cut := func(_, _ string, c net.Conn) string {
		io.Copy(io.Discard, c)
		return "425 transfer broken"
	}
	t.Run("download reset", func(t *testing.T) {
		e := newFTPEnv(t, nil)
		received := make(chan struct{})
		e.srv.v6.hook.Store(func(_, _ string, c net.Conn) string {
			io.WriteString(c, "par")
			<-received
			c.(*net.TCPConn).SetLinger(0) // RST instead of a clean end
			return "426 transfer broken"
		})
		var b bytes.Buffer
		var once sync.Once
		err := e.source(t, e.srv.profile()).Download(context.Background(), "/a.txt", &b,
			func(int64, int64) { once.Do(func() { close(received) }) })
		if err == nil || b.String() != "par" || e.srv.v4.controls.Load() != 0 {
			t.Fatalf("err %v, target %q, IPv4 connections %d", err, b.String(), e.srv.v4.controls.Load())
		}
	})
	// Even an error that looks like a data path failure must not restart a
	// download that already wrote to the target.
	t.Run("download after first byte", func(t *testing.T) {
		e := newFTPEnv(t, nil)
		w := &failingWriter{err: &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}}
		if err := e.source(t, e.srv.profile()).Download(context.Background(), "/a.txt", w, nil); err == nil {
			t.Fatal("want error")
		}
		if w.writes != 1 || e.srv.v4.controls.Load() != 0 {
			t.Fatalf("writes %d, IPv4 connections %d", w.writes, e.srv.v4.controls.Load())
		}
	})
	t.Run("upload", func(t *testing.T) {
		e := newFTPEnv(t, nil)
		e.srv.v6.hook.Store(cut)
		err := e.source(t, e.srv.profile()).Upload(context.Background(), strings.NewReader("replacement"), "/a.txt", 11, nil, nil)
		if err == nil {
			t.Fatal("want error")
		}
		if got, _ := e.srv.file("/a.txt"); got != "hello world" || e.srv.v4.controls.Load() != 0 {
			t.Fatalf("target %q, IPv4 connections %d", got, e.srv.v4.controls.Load())
		}
	})
}

func TestFTPIPv4_ExpiryTriesHostNameAgain(t *testing.T) {
	e := newFTPEnv(t, nil)
	e.srv.v6.setMode("refuse")
	s := e.source(t, e.srv.profile())
	ctx := context.Background()
	if _, err := s.List(ctx, "/"); err != nil {
		t.Fatal(err)
	}
	e.srv.v6.setMode("")
	v6, v4 := e.srv.v6.controls.Load(), e.srv.v4.transfers.Load()
	e.clock.Store(int64(59 * time.Minute))
	if _, err := s.List(ctx, "/"); err != nil || e.srv.v6.controls.Load() != v6 {
		t.Fatalf("before expiry: %v", err)
	}
	e.clock.Store(int64(61 * time.Minute))
	if _, err := s.List(ctx, "/"); err != nil {
		t.Fatal(err)
	}
	if e.srv.v6.controls.Load() != v6+1 || e.srv.v4.transfers.Load() != v4+1 {
		t.Fatalf("after expiry the pooled IPv4 connection was reused")
	}
}

func TestFTPIPv4_PreferenceDroppedWhenIPv4Stops(t *testing.T) {
	e := newFTPEnv(t, nil)
	e.srv.v6.setMode("refuse")
	ctx := context.Background()
	if _, err := e.source(t, e.srv.profile()).List(ctx, "/"); err != nil {
		t.Fatal(err)
	}
	e.srv.v6.setMode("")
	e.srv.v4.ln.Close()
	s := e.source(t, e.srv.profile())
	if _, err := s.List(ctx, "/"); err == nil {
		t.Fatal("want IPv4 dial error")
	}
	if _, err := s.List(ctx, "/"); err != nil {
		t.Fatalf("host name must be used again: %v", err)
	}
}

func TestFTPIPv4_NoARecordOrIPLiteral(t *testing.T) {
	t.Run("no A record", func(t *testing.T) {
		e := newFTPEnv(t, nil)
		e.srv.v6.setMode("refuse")
		ftpLookupIPv4 = func(context.Context, string) (netip.Addr, error) {
			return netip.Addr{}, errors.New("no such host")
		}
		_, err := e.source(t, e.srv.profile()).List(context.Background(), "/")
		var op *net.OpError
		if !errors.As(err, &op) || op.Op != "dial" || strings.Contains(err.Error(), "no such host") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("IP literal", func(t *testing.T) {
		e := newFTPEnv(t, nil)
		e.srv.v6.setMode("refuse")
		p := e.srv.profile()
		p.Host = "[::1]"
		if _, err := e.source(t, p).List(context.Background(), "/"); err == nil {
			t.Fatal("want error")
		}
		if e.lookups.Load() != 0 || e.srv.v4.controls.Load() != 0 {
			t.Fatal("IP literal must not be resolved")
		}
	})
}

func TestFTPIPv4_BothFail(t *testing.T) {
	e := newFTPEnv(t, nil)
	e.srv.v6.setMode("425")
	e.srv.v4.setMode("refuse")
	_, err := e.source(t, e.srv.profile()).List(context.Background(), "/")
	var tp *textproto.Error
	var op *net.OpError
	if !errors.As(err, &tp) || !errors.As(err, &op) {
		t.Fatalf("both errors expected: %v", err)
	}
	if e.switchLines() != 0 {
		t.Fatalf("log: %v", e.log.lines)
	}
	if _, ok := ftpPreferredIPv4(fakeFTPHost, e.srv.port); ok {
		t.Fatal("preference must not be stored")
	}
}

func TestFTPIPv4_Canceled(t *testing.T) {
	e := newFTPEnv(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	e.srv.v6.hook.Store(func(string, string, net.Conn) string {
		cancel()
		return "425 broken"
	})
	if _, err := e.source(t, e.srv.profile()).List(ctx, "/"); err == nil {
		t.Fatal("want error")
	}
	if e.lookups.Load() != 0 {
		t.Fatal("canceled operation must not be repeated")
	}
}

func TestFTPIPv4_DeleteFolder(t *testing.T) {
	tree := func(e *ftpEnv) {
		e.srv.folders["/d"] = true
		e.srv.folders["/d/sub"] = true
		e.srv.files["/d/1"] = "1"
		e.srv.files["/d/sub/2"] = "2"
	}
	t.Run("nothing deleted yet", func(t *testing.T) {
		e := newFTPEnv(t, nil)
		tree(e)
		e.srv.v6.setMode("refuse")
		if err := e.source(t, e.srv.profile()).Delete(context.Background(), "/d"); err != nil {
			t.Fatal(err)
		}
		e.srv.mu.Lock()
		defer e.srv.mu.Unlock()
		if e.srv.folders["/d"] || e.srv.folders["/d/sub"] || len(e.srv.files) != 1 {
			t.Fatalf("left: %v %v", e.srv.folders, e.srv.files)
		}
	})
	t.Run("partial delete is not repeated", func(t *testing.T) {
		e := newFTPEnv(t, nil)
		tree(e)
		delete(e.srv.folders, "/d/sub")
		delete(e.srv.files, "/d/sub/2")
		// Listed as: folder "z" first, then file "1".
		e.srv.folders["/d/z"] = true
		var lists atomic.Int32
		e.srv.v6.hook.Store(func(_, _ string, c net.Conn) string {
			if lists.Add(1) == 1 {
				io.WriteString(c, "-rw-r--r-- 1 u g 1 Jan 02 2024 1\r\ndrwxr-xr-x 1 u g 0 Jan 02 2024 z\r\n")
				return "226 done"
			}
			return "425 broken"
		})
		if err := e.source(t, e.srv.profile()).Delete(context.Background(), "/d"); err == nil {
			t.Fatal("a folder that is still there must not be reported deleted")
		}
		if e.srv.v4.controls.Load() != 0 {
			t.Fatal("partial delete must not be repeated")
		}
	})
}

func TestFTPIPv4_RunningTransferSurvivesSwitch(t *testing.T) {
	e := newFTPEnv(t, nil)
	started, release := make(chan struct{}), make(chan struct{})
	e.srv.v6.hook.Store(func(cmd, _ string, c net.Conn) string {
		if cmd != "RETR" {
			return ""
		}
		io.WriteString(c, "first ")
		close(started)
		<-release
		io.WriteString(c, "second")
		return "226 done"
	})
	s := e.source(t, e.srv.profile())
	ctx := context.Background()
	var b bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- s.Download(ctx, "/a.txt", &b, nil) }()
	<-started
	e.srv.v6.setMode("refuse")
	if _, err := s.List(ctx, "/"); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil || b.String() != "first second" {
		t.Fatalf("transfer: %q, %v", b.String(), err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.curConns != len(s.pool) || s.curConns != 1 {
		t.Fatalf("the old IPv6 connection must be closed: cur=%d pool=%d", s.curConns, len(s.pool))
	}
}

func TestFTPIPv4_ConcurrentTransfers(t *testing.T) {
	e := newFTPEnv(t, nil)
	e.srv.v6.setMode("refuse")
	s := e.source(t, e.srv.profile())
	s.maxConns = 2 // waiters must be woken when a failed connection frees its slot
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var b bytes.Buffer
			if err := s.Download(ctx, "/a.txt", &b, nil); err != nil || b.String() != "hello world" {
				t.Errorf("download: %q, %v", b.String(), err)
			}
		}()
	}
	wg.Wait()
	if n := e.switchLines(); n != 1 {
		t.Fatalf("log lines = %d: %v", n, e.log.lines)
	}
}

func TestFTPIPv4_FTPSVerifiesHostName(t *testing.T) {
	ca := makeCert(t, "Test Root CA", nil, nil, true, nil)
	leaf := makeCert(t, "srv", nil, []string{fakeFTPHost}, false, ca) // no IP SAN
	pool := x509.NewCertPool()
	pool.AddCert(ca.leaf)
	defer setFTPSRootCAsForTest(pool)()

	e := newFTPEnv(t, leaf)
	e.srv.v6.setMode("refuse")
	p := e.srv.profile()
	p.TLS = true
	var b bytes.Buffer
	if err := e.source(t, p).Download(context.Background(), "/a.txt", &b, nil); err != nil || b.String() != "hello world" {
		t.Fatalf("download: %q, %v", b.String(), err)
	}
	if info, _ := GetKnownHost("ftps", fakeFTPHost, e.srv.port); info == nil || info.Algorithm != "x509-ca" {
		t.Fatalf("not verified by host name: %+v", info)
	}

	resetFTPIPv4Prefs()
	e.srv.v4.setCert(selfSigned(t))
	_, err := e.source(t, p).List(context.Background(), "/")
	if !errors.Is(err, ErrHostKeyMismatch) {
		t.Fatalf("wrong certificate over IPv4 must be refused, got %v", err)
	}
}

func TestFTPIPv4_FXPControlDialsIPv4(t *testing.T) {
	e := newFTPEnv(t, nil)
	c, err := dialFXPControl(context.Background(), e.srv.profile())
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if e.srv.v4.logins.Load() != 1 || e.srv.v6.controls.Load() != 0 {
		t.Fatalf("v4 logins=%d v6 connections=%d", e.srv.v4.logins.Load(), e.srv.v6.controls.Load())
	}
}

func TestFTPIPv4_DataPathErrors(t *testing.T) {
	timeout := &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}
	readTimeout := errors.Join(&net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded})
	cases := []struct {
		err     error
		listing bool
		want    bool
	}{
		{fmt.Errorf("x: %w", timeout), false, true},
		{&net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, false, true},
		{&textproto.Error{Code: 425}, false, true},
		{&textproto.Error{Code: 522}, false, true},
		{readTimeout, true, true},
		{readTimeout, false, false},
		{&net.OpError{Op: "read", Err: syscall.ECONNRESET}, true, false},
		{&textproto.Error{Code: 550}, true, false},
		{context.Canceled, true, false},
		{x509.UnknownAuthorityError{}, true, false},
	}
	for _, c := range cases {
		if got := ftpDataPathFailed(c.err, c.listing); got != c.want {
			t.Errorf("%v listing=%v: got %v", c.err, c.listing, got)
		}
	}
}

// The IPv6 check reads the data connection address from an unexported field of
// the library; this fails loudly if an upgrade renames it.
func TestFTPIPv4_LibraryHostField(t *testing.T) {
	e := newFTPEnv(t, nil)
	s := e.source(t, e.srv.profile())
	c, err := s.dialNewConn()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Quit()
	if h := ftpDataHost(c); h != "::1" {
		t.Fatalf("data host = %q", h)
	}
}
