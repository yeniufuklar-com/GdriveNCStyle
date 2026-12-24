package ncommander

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/config"
)

// fxpFTP is an in-process FTP server with an in-memory file system that can
// take part in FXP (PASV as target, PORT as source).
type fxpFTP struct {
	port int
	ln   net.Listener
	quit chan struct{}

	mu    sync.Mutex
	files map[string]*[]byte
	conns []io.Closer

	// Set before use.
	countSessions bool          // keep live and peak
	listDelay     time.Duration // before the listing is sent
	early150      bool
	noSize        bool
	hang          string            // command that gets no reply; "GREETING"; "TRANSFER": RETR stops halfway
	reply         map[string]string // command -> reply instead of handling it
	// Source side, PORT mode only:
	truncate bool          // sends one byte less
	corrupt  bool          // sends the right size, wrong content
	failHalf bool          // sends half, then 451
	pause    time.Duration // between the two halves

	hung     chan struct{} // a session reached the hanging point
	ports    atomic.Int32  // PORT commands
	retrs    atomic.Int32  // RETR over a passive connection
	sessions atomic.Int32
	live     atomic.Int32
	peak     atomic.Int32
}

func startFXPFTP(t *testing.T, files map[string]string, setup func(*fxpFTP)) *fxpFTP {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &fxpFTP{
		port: ln.Addr().(*net.TCPAddr).Port, ln: ln,
		quit:  make(chan struct{}),
		files: map[string]*[]byte{},
		hung:  make(chan struct{}, 100),
	}
	for p, body := range files {
		b := []byte(body)
		s.files[p] = &b
	}
	if setup != nil {
		setup(s)
	}
	t.Cleanup(func() {
		close(s.quit)
		ln.Close()
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, c := range s.conns {
			c.Close()
		}
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.track(c)
			s.sessions.Add(1)
			go s.serve(c)
		}
	}()
	return s
}

// configure changes the behaviour of a server nobody dialed yet.
func (s *fxpFTP) configure(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f()
}

func (s *fxpFTP) track(c io.Closer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.conns = append(s.conns, c)
}

func (s *fxpFTP) profile() config.RemoteServerProfile {
	return config.RemoteServerProfile{Protocol: "ftp", Host: "127.0.0.1", Port: s.port, Username: "u", Password: "p"}
}

func (s *fxpFTP) content(p string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.files[p]
	if !ok {
		return "", false
	}
	return string(*f), true
}

func (s *fxpFTP) partFiles() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for p := range s.files {
		if strings.Contains(p, ".part.") {
			out = append(out, p)
		}
	}
	return out
}

func (s *fxpFTP) block() {
	s.hung <- struct{}{}
	<-s.quit
}

type fxpFileWriter struct {
	s *fxpFTP
	f *[]byte
}

func (w fxpFileWriter) Write(b []byte) (int, error) {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	*w.f = append(*w.f, b...)
	return len(b), nil
}

func (s *fxpFTP) serve(c net.Conn) {
	defer c.Close()
	// Pairs with configure: the behaviour fields are set before any dial.
	s.mu.Lock()
	s.mu.Unlock() //nolint:staticcheck
	r := bufio.NewReader(c)
	say := func(f string, a ...any) { fmt.Fprintf(c, f+"\r\n", a...) }
	if s.countSessions {
		// The client closes a connection before it dials the next one; give
		// that session time to end before this one is counted.
		time.Sleep(30 * time.Millisecond)
		n := s.live.Add(1)
		defer s.live.Add(-1)
		for p := s.peak.Load(); n > p && !s.peak.CompareAndSwap(p, n); p = s.peak.Load() {
		}
	}
	if s.hang == "GREETING" {
		s.block()
		return
	}
	say("220 ready")
	var dataLn net.Listener
	portAddr, renameFrom := "", ""
	open := func() (net.Conn, error) {
		if portAddr != "" {
			return net.DialTimeout("tcp4", portAddr, 2*time.Second)
		}
		if dataLn == nil {
			return nil, errors.New("no data connection")
		}
		defer dataLn.Close()
		_ = dataLn.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
		return dataLn.Accept()
	}
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd, arg, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		if cmd == "PORT" {
			s.ports.Add(1)
		}
		if cmd == s.hang {
			s.block()
			return
		}
		if custom, ok := s.reply[cmd]; ok {
			say("%s", custom)
			continue
		}
		switch cmd {
		case "USER":
			say("331 password please")
		case "PASS":
			say("230 ok")
		case "FEAT":
			say("211-Features:\r\n211 End")
		case "PASV":
			l, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				return
			}
			s.track(l)
			dataLn, portAddr = l, ""
			p := l.Addr().(*net.TCPAddr).Port
			say("227 Entering Passive Mode (127,0,0,1,%d,%d)", p/256, p%256)
		case "PORT":
			var h [6]int
			fmt.Sscanf(arg, "%d,%d,%d,%d,%d,%d", &h[0], &h[1], &h[2], &h[3], &h[4], &h[5])
			portAddr = fmt.Sprintf("127.0.0.1:%d", h[4]*256+h[5])
			say("200 ok")
		case "STOR":
			// Like Pure-FTPd, unless early150: 150 only once the peer connected.
			f := &[]byte{}
			create := func() {
				s.mu.Lock()
				s.files[path.Clean(arg)] = f
				s.mu.Unlock()
				say("150 opening")
			}
			if s.early150 {
				create()
			}
			d, err := open()
			if err != nil {
				say("425 no data connection")
				continue
			}
			s.track(d)
			if !s.early150 {
				create()
			}
			_, err = io.Copy(fxpFileWriter{s, f}, d)
			d.Close()
			if err != nil {
				say("426 aborted")
				continue
			}
			say("226 done")
		case "RETR":
			body, ok := s.content(path.Clean(arg))
			if !ok {
				say("550 not found")
				continue
			}
			active := portAddr != ""
			if !active {
				s.retrs.Add(1)
			}
			d, err := open()
			if err != nil {
				say("425 cannot connect")
				continue
			}
			s.track(d)
			say("150 opening")
			if active && s.truncate {
				body = body[:len(body)-1]
			}
			if active && s.corrupt {
				body = strings.Repeat("#", len(body))
			}
			io.WriteString(d, body[:len(body)/2])
			if s.hang == "TRANSFER" {
				s.block()
				return
			}
			if active && s.failHalf {
				time.Sleep(s.pause)
				d.Close()
				say("451 read error")
				continue
			}
			time.Sleep(s.pause)
			io.WriteString(d, body[len(body)/2:])
			d.Close()
			say("226 done")
		case "LIST":
			d, err := open()
			if err != nil {
				say("425 no data connection")
				continue
			}
			say("150 opening")
			time.Sleep(s.listDelay)
			io.WriteString(d, s.listing(arg))
			d.Close()
			say("226 done")
		case "SIZE":
			if s.noSize {
				say("502 not implemented")
			} else if body, ok := s.content(path.Clean(arg)); ok {
				say("213 %d", len(body))
			} else {
				say("550 no such file")
			}
		case "RNFR":
			renameFrom = path.Clean(arg)
			say("350 go on")
		case "RNTO":
			s.mu.Lock()
			s.files[path.Clean(arg)] = s.files[renameFrom]
			delete(s.files, renameFrom)
			s.mu.Unlock()
			say("250 ok")
		case "DELE":
			s.mu.Lock()
			_, ok := s.files[path.Clean(arg)]
			delete(s.files, path.Clean(arg))
			s.mu.Unlock()
			if ok {
				say("250 ok")
			} else {
				say("550 no such file")
			}
		case "MKD":
			say("257 created")
		case "CWD":
			say("250 ok")
		case "QUIT":
			say("221 bye")
			return
		default:
			say("200 ok")
		}
	}
}

// listing shows the files directly in dir and the folders implied by paths.
func (s *fxpFTP) listing(dir string) string {
	dir = strings.TrimSpace(strings.TrimPrefix(dir, "-a"))
	prefix := strings.TrimSuffix(path.Clean("/"+dir), "/") + "/"
	s.mu.Lock()
	defer s.mu.Unlock()
	var b strings.Builder
	seen := map[string]bool{}
	for p, body := range s.files {
		rest, ok := strings.CutPrefix(p, prefix)
		if !ok || rest == "" {
			continue
		}
		if name, _, isDir := strings.Cut(rest, "/"); isDir {
			if !seen[name] {
				seen[name] = true
				fmt.Fprintf(&b, "drwxr-xr-x 1 u g 0 Jan 02 2024 %s\r\n", name)
			}
		} else {
			fmt.Fprintf(&b, "-rw-r--r-- 1 u g %d Jan 02 2024 %s\r\n", len(*body), rest)
		}
	}
	return b.String()
}

// fxpTestTimers shortens every FXP timer and forgets remembered pairs.
func fxpTestTimers(t *testing.T) {
	t.Helper()
	reply, start, stall, poll, small, minSize, cleanup := fxpReplyTimeout, fxpStartTimeout, fxpStallTimeout,
		fxpPollInterval, fxpSmallPollDelay, fxpProgressMinSize, fxpCleanupTimeout
	reset := func() {
		fxpPairsMu.Lock()
		fxpPairs, fxpHosts = map[string]bool{}, map[string]*fxpHost{}
		fxpPairsMu.Unlock()
	}
	reset()
	fxpReplyTimeout, fxpStartTimeout, fxpStallTimeout = 5*time.Second, 5*time.Second, 5*time.Second
	fxpPollInterval, fxpSmallPollDelay, fxpProgressMinSize = 20*time.Millisecond, 0, 0
	fxpCleanupTimeout = 500 * time.Millisecond
	t.Cleanup(func() {
		fxpReplyTimeout, fxpStartTimeout, fxpStallTimeout, fxpPollInterval, fxpSmallPollDelay,
			fxpProgressMinSize, fxpCleanupTimeout = reply, start, stall, poll, small, minSize, cleanup
		reset()
	})
}

const fxpBody = "0123456789abcdefghij"

func runFXP(ctx context.Context, src, tgt *fxpFTP, obs fxpObserver) error {
	return TryFXPTransfer(ctx, src.profile(), "/a.bin", tgt.profile(), "/b.bin", int64(len(fxpBody)), obs)
}

func wantOldTarget(t *testing.T, tgt *fxpFTP) {
	t.Helper()
	if got, _ := tgt.content("/b.bin"); got != "old" {
		t.Fatalf("existing target = %q, want it untouched", got)
	}
	if parts := tgt.partFiles(); len(parts) != 0 {
		t.Fatalf("part files left: %v", parts)
	}
}

func isPairErr(err error) bool {
	var p *fxpPairError
	return errors.As(err, &p)
}

func TestFXP_CompletesWith150BeforeAndAfterDataConnection(t *testing.T) {
	for _, early := range []bool{true, false} {
		for _, noSize := range []bool{false, true} {
			t.Run(fmt.Sprintf("early=%v noSize=%v", early, noSize), func(t *testing.T) {
				fxpTestTimers(t)
				src := startFXPFTP(t, map[string]string{"/a.bin": fxpBody}, func(s *fxpFTP) { s.early150 = early })
				tgt := startFXPFTP(t, map[string]string{"/b.bin": "old"}, func(s *fxpFTP) { s.early150, s.noSize = early, noSize })
				if err := runFXP(context.Background(), src, tgt, fxpObserver{}); err != nil {
					t.Fatal(err)
				}
				if got, _ := tgt.content("/b.bin"); got != fxpBody || len(tgt.partFiles()) != 0 {
					t.Fatalf("target = %q, parts %v", got, tgt.partFiles())
				}
			})
		}
	}
}

func TestFXP_CancelAtEveryStepReturnsQuickly(t *testing.T) {
	cases := []struct {
		side, step string
	}{
		{"tgt", "GREETING"}, {"src", "GREETING"}, {"tgt", "USER"}, {"src", "PASS"}, {"tgt", "TYPE"},
		{"tgt", "PASV"}, {"src", "PORT"}, {"tgt", "STOR"}, {"src", "RETR"}, {"src", "TRANSFER"},
		{"tgt", "SIZE"}, {"tgt", "RNFR"},
	}
	for _, c := range cases {
		t.Run(c.side+" "+c.step, func(t *testing.T) {
			fxpTestTimers(t)
			// Only the cancel may end these.
			fxpReplyTimeout, fxpStartTimeout, fxpStallTimeout = time.Minute, time.Minute, time.Minute
			if c.step == "SIZE" || c.step == "RNFR" {
				fxpSmallPollDelay = time.Minute // hang the verification, not the poll
			}
			src := startFXPFTP(t, map[string]string{"/a.bin": fxpBody}, nil)
			tgt := startFXPFTP(t, map[string]string{"/b.bin": "old"}, nil)
			hanging := src
			if c.side == "tgt" {
				hanging = tgt
			}
			hanging.configure(func() { hanging.hang = c.step })
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- runFXP(ctx, src, tgt, fxpObserver{}) }()
			select {
			case <-hanging.hung:
			case err := <-done:
				t.Fatalf("returned before the hang: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("server never reached the step")
			}
			start := time.Now()
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("err = %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("still running 3 s after cancel")
			}
			if d := time.Since(start); d > 2*time.Second {
				t.Fatalf("cancel took %v", d)
			}
			wantOldTarget(t, tgt)
		})
	}
}

func TestFXP_Timeouts(t *testing.T) {
	cases := []struct {
		name, side, step string
	}{
		{"reply", "tgt", "PASV"},
		{"reply PORT", "src", "PORT"},
		{"start", "src", "RETR"},
		{"start target", "tgt", "STOR"},
		{"no growth", "src", "TRANSFER"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fxpTestTimers(t)
			fxpReplyTimeout, fxpStartTimeout, fxpStallTimeout = 300*time.Millisecond, 300*time.Millisecond, 300*time.Millisecond
			src := startFXPFTP(t, map[string]string{"/a.bin": fxpBody}, nil)
			tgt := startFXPFTP(t, map[string]string{"/b.bin": "old"}, nil)
			if c.side == "src" {
				src.configure(func() { src.hang = c.step })
			} else {
				tgt.configure(func() { tgt.hang = c.step })
			}
			start := time.Now()
			err := runFXP(context.Background(), src, tgt, fxpObserver{})
			if err == nil || !isPairErr(err) {
				t.Fatalf("err = %v, want a pair failure", err)
			}
			if d := time.Since(start); d > 3*time.Second {
				t.Fatalf("took %v", d)
			}
			wantOldTarget(t, tgt)
		})
	}
}

func TestFXP_UnreadableSizeNeverAbortsALongTransfer(t *testing.T) {
	fxpTestTimers(t)
	fxpStallTimeout = 100 * time.Millisecond
	src := startFXPFTP(t, map[string]string{"/a.bin": fxpBody}, func(s *fxpFTP) { s.pause = 400 * time.Millisecond })
	tgt := startFXPFTP(t, nil, func(s *fxpFTP) { s.noSize = true })
	var seen []bool
	err := runFXP(context.Background(), src, tgt, fxpObserver{Unreadable: func(v bool) { seen = append(seen, v) }})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(seen) != "[true false]" {
		t.Fatalf("unreadable = %v", seen)
	}
}

func TestFXP_ReportsTargetGrowth(t *testing.T) {
	fxpTestTimers(t)
	src := startFXPFTP(t, map[string]string{"/a.bin": fxpBody}, func(s *fxpFTP) { s.pause = 300 * time.Millisecond })
	tgt := startFXPFTP(t, nil, nil)
	var sizes []int64
	if err := runFXP(context.Background(), src, tgt, fxpObserver{Progress: func(n int64) { sizes = append(sizes, n) }}); err != nil {
		t.Fatal(err)
	}
	if len(sizes) == 0 || !strings.Contains(fmt.Sprint(sizes), "10") {
		t.Fatalf("sizes = %v, want the half-way size", sizes)
	}
}

func TestFXP_WhichFailuresConcernThePair(t *testing.T) {
	cases := []struct {
		name  string
		pair  bool
		setup func(src, tgt *fxpFTP)
	}{
		{"PORT refused", true, func(src, _ *fxpFTP) { src.reply = map[string]string{"PORT": "500 Illegal PORT command"} }},
		{"data connection refused", true, func(src, _ *fxpFTP) { src.reply = map[string]string{"RETR": "425 cannot open data connection"} }},
		{"missing source file", false, func(src, _ *fxpFTP) { src.reply = map[string]string{"RETR": "550 not found"} }},
		{"target refuses the file", false, func(_, tgt *fxpFTP) { tgt.reply = map[string]string{"STOR": "553 name not allowed"} }},
		{"short target", false, func(src, _ *fxpFTP) { src.truncate = true }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fxpTestTimers(t)
			src := startFXPFTP(t, map[string]string{"/a.bin": fxpBody}, nil)
			tgt := startFXPFTP(t, map[string]string{"/b.bin": "old"}, nil)
			src.configure(func() { tgt.configure(func() { c.setup(src, tgt) }) })
			err := runFXP(context.Background(), src, tgt, fxpObserver{})
			if err == nil || isPairErr(err) != c.pair {
				t.Fatalf("err = %v, pair = %v, want %v", err, isPairErr(err), c.pair)
			}
			wantOldTarget(t, tgt)
		})
	}
}

type fxpEngine struct {
	e        *TransferEngine
	log      logCapture
	mu       sync.Mutex
	progress []TransferProgress
}

func newFXPEngine() *fxpEngine {
	f := &fxpEngine{}
	f.e = NewTransferEngine(f.log.log, func(_ string, data interface{}) {
		if p, ok := data.(TransferProgress); ok {
			f.mu.Lock()
			f.progress = append(f.progress, p)
			f.mu.Unlock()
		}
	})
	return f
}

func (f *fxpEngine) start(t *testing.T, op OperationType, src, tgt *fxpFTP, items []string, workers int) {
	t.Helper()
	s, d := NewFTPFileSource(src.profile()), NewFTPFileSource(tgt.profile())
	t.Cleanup(s.Close)
	t.Cleanup(d.Close)
	f.e.StartTransfer(context.Background(), op, s, items, d, "/dst", ConflictAlwaysOverwrite, workers, 0)
}

func (f *fxpEngine) wait(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for f.e.IsRunning() {
		if time.Now().After(deadline) {
			t.Fatalf("job still running:\n%s", strings.Join(f.log.find(""), "\n"))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func fxpFiles(n int) (map[string]string, []string) {
	files, items := map[string]string{}, []string{}
	for i := range n {
		p := fmt.Sprintf("/f%d.bin", i)
		files[p] = fxpBody
		items = append(items, p)
	}
	return files, items
}

func TestFXPEngine_StopWithSixStuckWorkers(t *testing.T) {
	fxpTestTimers(t)
	fxpStartTimeout = time.Minute
	files, items := fxpFiles(6)
	src := startFXPFTP(t, files, func(s *fxpFTP) { s.hang = "RETR" })
	tgt := startFXPFTP(t, nil, nil)
	f := newFXPEngine()
	f.start(t, OpCopy, src, tgt, items, 6)
	for range 6 {
		select {
		case <-src.hung:
		case <-time.After(5 * time.Second):
			t.Fatal("workers did not reach RETR")
		}
	}
	start := time.Now()
	f.e.CancelAllJobs()
	f.wait(t)
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("stop took %v", d)
	}
	if got := len(tgt.partFiles()); got != 0 {
		t.Fatalf("part files left: %d", got)
	}
	if n := src.retrs.Load(); n != 0 || len(f.log.find("tamponlu")) != 0 {
		t.Fatalf("a stopped file went on to the buffered copy (RETR=%d)", n)
	}

	next := startFXPFTP(t, map[string]string{"/n.bin": fxpBody}, nil)
	f.start(t, OpCopy, next, tgt, []string{"/n.bin"}, 2)
	f.wait(t)
	if got, _ := tgt.content("/dst/n.bin"); got != fxpBody {
		t.Fatalf("following job: %q", got)
	}
}

func TestFXPEngine_RefusingPairIsRememberedAndProgressStaysWithinTotal(t *testing.T) {
	fxpTestTimers(t)
	files, items := fxpFiles(3)
	src := startFXPFTP(t, files, func(s *fxpFTP) { s.reply = map[string]string{"PORT": "500 Illegal PORT command"} })
	tgt := startFXPFTP(t, nil, nil)
	f := newFXPEngine()
	// One file first: two workers could both try before the pair is remembered.
	f.start(t, OpCopy, src, tgt, items[:1], 2)
	f.wait(t)
	f.start(t, OpCopy, src, tgt, items[1:], 2)
	f.wait(t)
	if got, _ := tgt.content("/dst/f2.bin"); got != fxpBody {
		t.Fatalf("buffered copy: %q", got)
	}
	if n := src.ports.Load(); n != 1 {
		t.Fatalf("PORT sent %d times, want 1", n)
	}
	if n := len(f.log.find("kapanana kadar")); n != 1 {
		t.Fatalf("pair lines = %d", n)
	}
}

func TestFXPEngine_FallbackTakesBackCountedBytes(t *testing.T) {
	fxpTestTimers(t)
	src := startFXPFTP(t, map[string]string{"/a.bin": fxpBody}, func(s *fxpFTP) {
		s.failHalf, s.pause = true, 300*time.Millisecond
	})
	tgt := startFXPFTP(t, nil, nil)
	f := newFXPEngine()
	f.start(t, OpCopy, src, tgt, []string{"/a.bin"}, 2)
	f.wait(t)
	if got, _ := tgt.content("/dst/a.bin"); got != fxpBody {
		t.Fatalf("target = %q", got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	half := false
	for _, p := range f.progress {
		half = half || p.BytesTransferred == int64(len(fxpBody)/2)
		if p.BytesTransferred > int64(len(fxpBody)) || p.Percent > 100 {
			t.Fatalf("progress over the total: %+v", p)
		}
	}
	if last := f.progress[len(f.progress)-1]; !half || last.BytesTransferred != int64(len(fxpBody)) {
		t.Fatalf("half seen=%v last=%+v", half, last)
	}
}

func TestFXPEngine_FlagsUnreadableProgress(t *testing.T) {
	fxpTestTimers(t)
	src := startFXPFTP(t, map[string]string{"/a.bin": fxpBody}, func(s *fxpFTP) { s.pause = 400 * time.Millisecond })
	tgt := startFXPFTP(t, nil, func(s *fxpFTP) { s.noSize = true })
	f := newFXPEngine()
	f.start(t, OpCopy, src, tgt, []string{"/a.bin"}, 2)
	f.wait(t)
	f.mu.Lock()
	defer f.mu.Unlock()
	flagged := false
	for _, p := range f.progress {
		flagged = flagged || p.ServerToServer && p.RunningFiles == 1
	}
	if last := f.progress[len(f.progress)-1]; !flagged || last.ServerToServer {
		t.Fatalf("flagged=%v last=%+v", flagged, last)
	}
}

func TestFXPEngine_MoveKeepsUnverifiedSource(t *testing.T) {
	fxpTestTimers(t)
	src := startFXPFTP(t, map[string]string{"/a.bin": fxpBody}, func(s *fxpFTP) { s.corrupt = true })
	tgt := startFXPFTP(t, nil, nil)
	f := newFXPEngine()
	f.start(t, OpMove, src, tgt, []string{"/a.bin"}, 2)
	f.wait(t)
	if got, ok := src.content("/a.bin"); !ok || got != fxpBody {
		t.Fatalf("unverified source was removed (%v %q)", ok, got)
	}
}

func TestFXPEngine_SkipsFTPS(t *testing.T) {
	fxpTestTimers(t)
	src := startFXPFTP(t, nil, nil)
	tgt := startFXPFTP(t, nil, nil)
	f := newFXPEngine()
	for _, tlsOn := range []func(s, d *config.RemoteServerProfile){
		func(s, _ *config.RemoteServerProfile) { s.Protocol = "ftps" },
		func(_, d *config.RemoteServerProfile) { d.TLS = true },
	} {
		s, d := src.profile(), tgt.profile()
		tlsOn(&s, &d)
		copied, err := f.e.tryFXPTask(context.Background(), 1, TransferTask{SourcePath: "/a.bin"}, s, d, "/", "/b.bin")
		if copied || err != nil {
			t.Fatalf("copied=%v err=%v", copied, err)
		}
	}
	if src.sessions.Load()+tgt.sessions.Load() != 0 {
		t.Fatal("FXP connected with an FTPS profile")
	}
}

func TestFXPEngine_UserCancelAndFileErrorDoNotMarkThePair(t *testing.T) {
	fxpTestTimers(t)
	src := startFXPFTP(t, map[string]string{"/a.bin": fxpBody}, func(s *fxpFTP) { s.hang = "RETR" })
	tgt := startFXPFTP(t, nil, nil)
	f := newFXPEngine()
	task := TransferTask{SourcePath: "/a.bin", SourceName: "a.bin", Size: int64(len(fxpBody))}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-src.hung; cancel() }()
	if _, err := f.e.tryFXPTask(ctx, 1, task, src.profile(), tgt.profile(), "/", "/b.bin"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if skip, _ := fxpPairSkipped(fxpPairKey(context.Background(), src.profile(), tgt.profile())); skip {
		t.Fatal("cancel marked the pair")
	}
	missing := startFXPFTP(t, nil, nil)
	if copied, err := f.e.tryFXPTask(context.Background(), 1, task, missing.profile(), tgt.profile(), "/", "/b.bin"); copied || err != nil {
		t.Fatalf("copied=%v err=%v", copied, err)
	}
	if skip, _ := fxpPairSkipped(fxpPairKey(context.Background(), missing.profile(), tgt.profile())); skip {
		t.Fatal("550 marked the pair")
	}
}
