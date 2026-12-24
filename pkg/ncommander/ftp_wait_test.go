package ncommander

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

func shortenFTPWaits(t *testing.T) {
	t.Helper()
	probe, idle, slow := ftpProbeTimeout, ftpIdleMax, ftpSlowStep
	t.Cleanup(func() { ftpProbeTimeout, ftpIdleMax, ftpSlowStep = probe, idle, slow })
}

// within runs op and fails when it is still running after limit.
func within(t *testing.T, limit time.Duration, op func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- op() }()
	select {
	case err := <-done:
		return err
	case <-time.After(limit):
		t.Fatalf("still running after %v", limit)
		return nil
	}
}

func pooledSource(t *testing.T) (*ftpEnv, *FTPFileSource) {
	t.Helper()
	e := newFTPEnv(t, nil)
	s := e.source(t, e.srv.profile())
	if _, err := s.List(context.Background(), "/"); err != nil {
		t.Fatal(err)
	}
	return e, s
}

func TestFTPPool_SilentConnectionIsReplaced(t *testing.T) {
	shortenFTPWaits(t)
	ftpProbeTimeout = 200 * time.Millisecond
	e, s := pooledSource(t)
	e.srv.v6.silentNoop.Store(true)
	if err := within(t, 3*time.Second, func() error {
		_, err := s.List(context.Background(), "/")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := e.srv.v6.controls.Load(); n != 2 || s.curConns != 1 {
		t.Fatalf("connections dialed %d, held %d", n, s.curConns)
	}
}

func TestFTPPool_CancelDuringProbe(t *testing.T) {
	shortenFTPWaits(t)
	ftpProbeTimeout = time.Minute
	e, s := pooledSource(t)
	e.srv.v6.silentNoop.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(100*time.Millisecond, cancel)
	err := within(t, 2*time.Second, func() error {
		_, err := s.List(ctx, "/")
		return err
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.curConns != 0 || e.srv.v6.controls.Load() != 1 {
		t.Fatalf("held %d, dialed %d", s.curConns, e.srv.v6.controls.Load())
	}
}

func TestFTPPool_IdleConnectionIsNotProbed(t *testing.T) {
	e, s := pooledSource(t)
	ctx := context.Background()
	if _, err := s.List(ctx, "/"); err != nil {
		t.Fatal(err)
	}
	if e.srv.v6.noops.Load() != 1 || e.srv.v6.controls.Load() != 1 {
		t.Fatalf("fresh connection: NOOP %d, dialed %d", e.srv.v6.noops.Load(), e.srv.v6.controls.Load())
	}
	e.clock.Store(int64(61 * time.Second))
	if _, err := s.List(ctx, "/"); err != nil {
		t.Fatal(err)
	}
	if e.srv.v6.noops.Load() != 1 || e.srv.v6.controls.Load() != 2 {
		t.Fatalf("idle connection: NOOP %d, dialed %d", e.srv.v6.noops.Load(), e.srv.v6.controls.Load())
	}
}

func TestFTPPool_WaiterWakes(t *testing.T) {
	for _, how := range []string{"release", "close", "restore", "cancel"} {
		t.Run(how, func(t *testing.T) {
			e := newFTPEnv(t, nil)
			s := e.source(t, e.srv.profile())
			restore := s.limitConns(1)
			held, err := s.acquireConn(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { s.releaseConn(held, nil) }()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				c, err := s.acquireConn(ctx)
				if err == nil {
					s.releaseConn(c, nil)
				}
				done <- err
			}()
			select {
			case err := <-done:
				t.Fatalf("did not wait: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
			switch how {
			case "release":
				s.releaseConn(held, nil)
				held = nil
			case "close":
				s.Close()
			case "restore":
				restore()
			case "cancel":
				cancel()
			}
			select {
			case err := <-done:
				if failed := how == "close" || how == "cancel"; failed != (err != nil) {
					t.Fatalf("err = %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("still waiting")
			}
		})
	}
}

func TestFTPSlowStep(t *testing.T) {
	shortenFTPWaits(t)
	e, s := pooledSource(t)
	if got := e.log.find("sürdü"); len(got) != 0 {
		t.Fatalf("fast steps logged: %v", got)
	}
	ftpSlowStep = 150 * time.Millisecond
	e.srv.v6.hook.Store(func(string, string, net.Conn) string {
		time.Sleep(300 * time.Millisecond)
		return ""
	})
	if _, err := s.List(context.Background(), "/"); err != nil {
		t.Fatal(err)
	}
	got := e.log.find("sürdü")
	if len(got) != 1 || !strings.Contains(got[0], "klasör listeleme") || !strings.Contains(got[0], fakeFTPHost) {
		t.Fatalf("lines = %v", got)
	}
}

func TestFXPPair_HostNameAndAddressAreOne(t *testing.T) {
	e := newFTPEnv(t, nil)
	fxpTestTimers(t)
	ctx := context.Background()
	byName, byIP := e.srv.profile(), e.srv.profile()
	byName.Host, byIP.Host = strings.ToUpper(fakeFTPHost), "127.0.0.1"
	fxpRememberFailure(fxpPairKey(ctx, byIP, byIP))
	for i, want := range []bool{true, false} {
		if skip, first := fxpPairSkipped(fxpPairKey(ctx, byName, byName)); !skip || first != want {
			t.Fatalf("call %d: skip=%v first=%v", i, skip, first)
		}
	}
	if n := e.lookups.Load(); n != 1 {
		t.Fatalf("lookups = %d, want 1", n)
	}

	ftpLookupIPv4 = func(ctx context.Context, _ string) (netip.Addr, error) {
		e.lookups.Add(1)
		return netip.Addr{}, ctx.Err()
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	for range 2 {
		if got := fxpHostAddr(canceled, "Other.test"); got != "other.test" {
			t.Fatalf("key = %q", got)
		}
	}
	if n := e.lookups.Load(); n != 3 {
		t.Fatalf("a canceled lookup must not be remembered: %d", n)
	}
}

func TestFXPEngine_OneWorkerDoesNotUseFXP(t *testing.T) {
	fxpTestTimers(t)
	files, items := fxpFiles(3)
	src := startFXPFTP(t, files, nil)
	tgt := startFXPFTP(t, nil, nil)
	f := newFXPEngine()
	f.start(t, OpCopy, src, tgt, items, 1)
	f.wait(t)
	if got, _ := tgt.content("/dst/f2.bin"); got != fxpBody {
		t.Fatalf("copy: %q", got)
	}
	if n, lines := src.ports.Load(), f.log.find("FXP (sunucudan"); n != 0 || len(lines) != 1 {
		t.Fatalf("PORT %d, lines %v", n, lines)
	}
	f.start(t, OpCopy, src, tgt, items, 2)
	f.wait(t)
	if src.ports.Load() == 0 {
		t.Fatal("two workers did not try FXP")
	}
}

func maxConnsOf(s *FTPFileSource) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxLocked()
}

func listAll(t *testing.T, s *FTPFileSource, n int) {
	t.Helper()
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.List(context.Background(), "/"); err != nil {
				t.Errorf("list: %v", err)
			}
		}()
	}
	wg.Wait()
}

func TestFTPEngine_OneWorkerKeepsTwoConnections(t *testing.T) {
	for _, c := range []string{"two servers", "one server", "one account twice", "stop"} {
		t.Run(c, func(t *testing.T) {
			fxpTestTimers(t)
			files, items := fxpFiles(4)
			setup := func(s *fxpFTP) {
				s.countSessions, s.listDelay, s.pause = true, 60*time.Millisecond, 150*time.Millisecond
			}
			src := startFXPFTP(t, files, setup)
			tgt, servers := src, []*fxpFTP{src}
			s := NewFTPFileSource(src.profile())
			t.Cleanup(s.Close)
			d := s
			if c != "one server" {
				if c != "one account twice" {
					tgt = startFXPFTP(t, nil, setup)
					servers = append(servers, tgt)
				}
				d = NewFTPFileSource(tgt.profile())
				t.Cleanup(d.Close)
			}

			// The panels left more connections behind than the job may hold.
			listAll(t, s, 5)
			if n := src.live.Load(); n <= 2 {
				t.Fatalf("warm-up opened %d connections", n)
			}

			f := newFXPEngine()
			f.e.StartTransfer(context.Background(), OpCopy, s, items, d, "/dst", ConflictAlwaysOverwrite, 1, 0)
			deadline := time.Now().Add(5 * time.Second)
			for maxConnsOf(s) > 2 || src.live.Load() > 2 {
				if time.Now().After(deadline) {
					t.Fatalf("surplus connections stay open: %d", src.live.Load())
				}
				time.Sleep(5 * time.Millisecond)
			}
			for _, srv := range servers {
				srv.peak.Store(srv.live.Load())
			}
			// Panel work during the job shares the same pool.
			listAll(t, s, 4)
			if c == "stop" {
				f.e.CancelAllJobs()
			}
			f.wait(t)
			for _, srv := range servers {
				if n := srv.peak.Load(); n > 2 {
					t.Fatalf("%d simultaneous sessions", n)
				}
			}
			if got, _ := tgt.content("/dst/f3.bin"); c != "stop" && got != fxpBody {
				t.Fatalf("copy: %q", got)
			}
			if maxConnsOf(s) != 10 || maxConnsOf(d) != 10 {
				t.Fatalf("limit not restored: %d %d", maxConnsOf(s), maxConnsOf(d))
			}
		})
	}
}
