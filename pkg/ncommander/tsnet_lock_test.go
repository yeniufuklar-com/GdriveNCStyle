package ncommander

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tailscale.com/tsnet"

	"gdrive_mirror_wails/pkg/appdir"
)

// fakeTsnet replaces starting, closing and logging out, so no test ever runs a
// real node. live counts the started and not yet closed ones.
type fakeTsnet struct {
	starts, live, maxLive atomic.Int32
	startErr              error
	onClose               func()
	onLogout              func()
}

func useFakeTsnet(t *testing.T) *fakeTsnet {
	t.Helper()
	restoreDir := appdir.Override(t.TempDir())
	_ = CloseEmbeddedTailscale()
	f := &fakeTsnet{}
	origStart, origClose, origLogout, origWait := tsnetStartFunc, tsnetCloseFunc, tsnetLogoutFunc, tsnetCloseWait
	tsnetStartFunc = func(*tsnet.Server) error {
		f.starts.Add(1)
		if f.startErr != nil {
			return f.startErr
		}
		n := f.live.Add(1)
		if n > f.maxLive.Load() {
			f.maxLive.Store(n)
		}
		return nil
	}
	tsnetCloseFunc = func(*tsnet.Server) error {
		if f.onClose != nil {
			f.onClose()
		}
		if f.live.Load() > 0 {
			f.live.Add(-1)
		}
		return nil
	}
	tsnetLogoutFunc = func(context.Context, *tsnet.Server) {
		if f.onLogout != nil {
			f.onLogout()
		}
	}
	t.Cleanup(func() {
		SetEmbeddedTailscaleBlocked(false)
		f.onClose, f.onLogout = nil, nil
		_ = CloseEmbeddedTailscale()
		tsnetStartFunc, tsnetCloseFunc, tsnetLogoutFunc, tsnetCloseWait = origStart, origClose, origLogout, origWait
		restoreDir()
	})
	return f
}

// lockIsHeld probes the node lock the way another process would.
func lockIsHeld(t *testing.T) bool {
	t.Helper()
	l, err := acquireTsnetLock(tsnetLockPath())
	if errors.Is(err, ErrTailscaleNodeBusy) {
		return true
	}
	if err != nil {
		t.Errorf("lock probe: %v", err)
		return false
	}
	l.release()
	return false
}

func writeSavedTsnetState(t *testing.T) {
	t.Helper()
	if err := os.MkdirAll(tsnetStateDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tsnetStateFilePath(), []byte(`{"_current-profile":"p"}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestTsnetLockHelper is not a test: it is the second process of the tests below.
func TestTsnetLockHelper(t *testing.T) {
	path := os.Getenv("NCTEST_TSNET_LOCK")
	if path == "" {
		t.Skip("helper process only")
	}
	l, err := acquireTsnetLock(path)
	switch {
	case errors.Is(err, ErrTailscaleNodeBusy):
		fmt.Println("BUSY")
		return
	case err != nil:
		fmt.Println("ERROR", err)
		return
	}
	defer l.release()
	fmt.Println("LOCKED")
	_, _ = io.Copy(io.Discard, os.Stdin) // hold until killed or the parent goes away
}

// startLockHelper runs this test binary again and returns what it got.
func startLockHelper(t *testing.T) (string, func()) {
	t.Helper()
	tmp := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestTsnetLockHelper$", "-test.v")
	cmd.Env = append(os.Environ(), "NCTEST_TSNET_LOCK="+tsnetLockPath(), "TMPDIR="+tmp, "TMP="+tmp, "TEMP="+tmp)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var once atomic.Bool
	kill := func() {
		if once.CompareAndSwap(false, true) {
			_ = cmd.Process.Kill()
			_ = stdin.Close()
			_ = cmd.Wait()
		}
	}
	t.Cleanup(kill)
	lines := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "LOCKED" || line == "BUSY" || strings.HasPrefix(line, "ERROR") {
				lines <- line
				return
			}
		}
		lines <- "no answer"
	}()
	select {
	case got := <-lines:
		return got, kill
	case <-time.After(20 * time.Second):
		t.Fatal("helper process did not answer")
		return "", kill
	}
}

func TestTsnetLock_OtherProcessOwnsNodeUntilKilled(t *testing.T) {
	f := useFakeTsnet(t)

	got, kill := startLockHelper(t)
	if got != "LOCKED" {
		t.Fatalf("helper = %q", got)
	}
	if _, err := getOrStartTsnetServer(""); !errors.Is(err, ErrTailscaleNodeBusy) {
		t.Fatalf("start while another process owns the node: %v", err)
	}
	if f.starts.Load() != 0 {
		t.Fatal("a node was started next to the other process")
	}

	writeSavedTsnetState(t)
	if st := GetTailscaleStatus(context.Background()); st.BackendState != "Busy" || st.LoggedIn {
		t.Fatalf("status = %+v", st)
	}
	if err := LogoutTailscale(context.Background()); !errors.Is(err, ErrTailscaleNodeBusy) {
		t.Fatalf("logout while another process owns the node: %v", err)
	}
	if _, err := os.Stat(tsnetStateFilePath()); err != nil {
		t.Fatalf("refused logout deleted the login: %v", err)
	}

	kill()
	// Windows may release a killed process's lock a little later.
	deadline := time.Now().Add(5 * time.Second)
	_, err := getOrStartTsnetServer("")
	for errors.Is(err, ErrTailscaleNodeBusy) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		_, err = getOrStartTsnetServer("")
	}
	if err != nil {
		t.Fatalf("start after the owner was killed: %v", err)
	}
	if got, _ := startLockHelper(t); got != "BUSY" {
		t.Fatalf("second process while we own the node = %q", got)
	}
	if err := CloseEmbeddedTailscale(); err != nil {
		t.Fatal(err)
	}
	if got, _ := startLockHelper(t); got != "LOCKED" {
		t.Fatalf("second process after close = %q", got)
	}
}

func TestTsnetLock_HeldUntilCloseReturns(t *testing.T) {
	f := useFakeTsnet(t)
	if _, err := getOrStartTsnetServer(""); err != nil {
		t.Fatal(err)
	}
	if !lockIsHeld(t) {
		t.Fatal("running node holds no lock")
	}
	heldDuringClose := false
	f.onClose = func() { heldDuringClose = lockIsHeld(t) }
	if err := CloseEmbeddedTailscale(); err != nil {
		t.Fatal(err)
	}
	if !heldDuringClose || lockIsHeld(t) {
		t.Fatalf("held during close=%v, after=%v", heldDuringClose, lockIsHeld(t))
	}
}

func TestTsnetLock_ReleasedWhenStartFails(t *testing.T) {
	f := useFakeTsnet(t)
	f.startErr = errors.New("boom")
	heldDuringClose := false
	f.onClose = func() { heldDuringClose = lockIsHeld(t) }
	if _, err := getOrStartTsnetServer(""); !errors.Is(err, f.startErr) {
		t.Fatalf("err = %v", err)
	}
	if !heldDuringClose || lockIsHeld(t) {
		t.Fatalf("held during close=%v, after=%v", heldDuringClose, lockIsHeld(t))
	}
}

// blockClose makes the next close wait until the returned release is called.
func blockClose(f *fakeTsnet) (entered chan struct{}, release func()) {
	entered = make(chan struct{})
	gate := make(chan struct{})
	var first atomic.Bool
	f.onClose = func() {
		if first.CompareAndSwap(false, true) {
			close(entered)
			<-gate
		}
	}
	var once atomic.Bool
	return entered, func() {
		if once.CompareAndSwap(false, true) {
			close(gate)
		}
	}
}

func TestTsnetLock_StartDuringCloseWaits(t *testing.T) {
	f := useFakeTsnet(t)
	if _, err := getOrStartTsnetServer(""); err != nil {
		t.Fatal(err)
	}
	entered, release := blockClose(f)
	defer release()
	closed := make(chan error, 1)
	go func() { closed <- CloseEmbeddedTailscale() }()
	<-entered

	started := make(chan error, 1)
	go func() {
		_, err := getOrStartTsnetServer("")
		started <- err
	}()
	select {
	case err := <-started:
		t.Fatalf("start did not wait for the close: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	release()
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if err := <-started; err != nil {
		t.Fatalf("start after close: %v", err)
	}
	if f.starts.Load() != 2 || f.maxLive.Load() != 1 {
		t.Fatalf("starts=%d maxLive=%d", f.starts.Load(), f.maxLive.Load())
	}
}

func TestTsnetLock_StartGivesUpOnAHangingClose(t *testing.T) {
	f := useFakeTsnet(t)
	if _, err := getOrStartTsnetServer(""); err != nil {
		t.Fatal(err)
	}
	tsnetCloseWait = 100 * time.Millisecond
	entered, release := blockClose(f)
	closed := make(chan error, 1)
	go func() { closed <- CloseEmbeddedTailscale() }()
	<-entered
	_, err := getOrStartTsnetServer("")
	release()
	<-closed
	if err == nil || errors.Is(err, ErrTailscaleNodeBusy) {
		t.Fatalf("err = %v, want a closing error that is not busy", err)
	}
	if f.starts.Load() != 1 {
		t.Fatalf("starts = %d", f.starts.Load())
	}
}

func TestTsnetLock_BlockedProcess(t *testing.T) {
	f := useFakeTsnet(t)
	origCanDial := canDialEmbeddedTailscaleFunc
	defer func() { canDialEmbeddedTailscaleFunc = origCanDial }()
	canDialEmbeddedTailscaleFunc = func() bool { return true }

	SetEmbeddedTailscaleBlocked(true)
	if _, err := getOrStartTsnetServer("key"); !errors.Is(err, ErrTailscaleNodeBusy) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(tsnetLockPath()); !os.IsNotExist(err) {
		t.Fatalf("blocked start touched the lock: %v", err)
	}
	if CanDialEmbeddedTailscale() {
		t.Fatal("blocked without a node must not dial through tsnet")
	}
	if err := LogoutTailscale(context.Background()); !errors.Is(err, ErrTailscaleNodeBusy) {
		t.Fatalf("blocked logout: %v", err)
	}

	SetEmbeddedTailscaleBlocked(false)
	first, err := getOrStartTsnetServer("")
	if err != nil {
		t.Fatal(err)
	}
	SetEmbeddedTailscaleBlocked(true)
	again, err := getOrStartTsnetServer("")
	if err != nil || again != first || !CanDialEmbeddedTailscale() || !EmbeddedTailscaleRunning() {
		t.Fatalf("running node must keep working: %v", err)
	}
	if f.starts.Load() != 1 {
		t.Fatalf("starts = %d", f.starts.Load())
	}
}

func TestTsnetLock_LogoutDeletesOnlyWhileHolding(t *testing.T) {
	for _, running := range []bool{true, false} {
		t.Run(fmt.Sprintf("running=%v", running), func(t *testing.T) {
			f := useFakeTsnet(t)
			writeSavedTsnetState(t)
			if running {
				if _, err := getOrStartTsnetServer(""); err != nil {
					t.Fatal(err)
				}
				heldAtLogout := false
				f.onLogout = func() { heldAtLogout = lockIsHeld(t) }
				defer func() {
					if !heldAtLogout {
						t.Error("logout ran without the lock")
					}
				}()
			}
			if err := LogoutTailscale(context.Background()); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(tsnetStateDir()); !os.IsNotExist(err) {
				t.Fatalf("state dir still there: %v", err)
			}
			if _, err := os.Stat(tsnetLockPath()); err != nil {
				t.Fatalf("lock file must stay: %v", err)
			}
			if lockIsHeld(t) || f.live.Load() != 0 {
				t.Fatal("lock or node left behind")
			}
		})
	}
}

func TestTsnetLock_CannotOpenIsNotBusy(t *testing.T) {
	f := useFakeTsnet(t)
	if err := os.MkdirAll(tsnetLockPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := getOrStartTsnetServer("")
	var pathErr *os.PathError
	if err == nil || errors.Is(err, ErrTailscaleNodeBusy) || !errors.As(err, &pathErr) {
		t.Fatalf("err = %v, want the real cause", err)
	}
	if err := WaitEmbeddedTailscaleFree(context.Background()); err == nil || errors.Is(err, ErrTailscaleNodeBusy) {
		t.Fatalf("wait = %v", err)
	}
	if f.starts.Load() != 0 {
		t.Fatal("node started without a lock")
	}
}

func TestTsnetLock_ReadOnlyLockFileCanBeLocked(t *testing.T) {
	useFakeTsnet(t)
	if err := os.WriteFile(tsnetLockPath(), nil, 0o400); err != nil {
		t.Fatal(err)
	}
	if _, err := getOrStartTsnetServer(""); err != nil {
		t.Fatal(err)
	}
	if !lockIsHeld(t) {
		t.Fatal("read-only lock file was not locked")
	}
}

func TestWaitEmbeddedTailscaleFree(t *testing.T) {
	useFakeTsnet(t)
	other, err := acquireTsnetLock(tsnetLockPath())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := WaitEmbeddedTailscaleFree(ctx); !errors.Is(err, ErrTailscaleNodeBusy) {
		t.Fatalf("held: %v", err)
	}
	time.AfterFunc(100*time.Millisecond, other.release)
	long, cancelLong := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelLong()
	if err := WaitEmbeddedTailscaleFree(long); err != nil {
		t.Fatalf("released: %v", err)
	}
	if lockIsHeld(t) {
		t.Fatal("wait kept the lock")
	}
	// Our own running node counts as free.
	if _, err := getOrStartTsnetServer(""); err != nil {
		t.Fatal(err)
	}
	if err := WaitEmbeddedTailscaleFree(long); err != nil {
		t.Fatalf("own node: %v", err)
	}
}
