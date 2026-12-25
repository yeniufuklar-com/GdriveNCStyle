package main

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/ncommander"
	"gdrive_mirror_wails/pkg/shareservice"
)

// yieldApp fakes the node: running until closed. The block switch is read
// through ncommander, with nothing ever started.
func yieldApp(t *testing.T) (a *App, running *atomic.Bool, closes *atomic.Int32) {
	t.Helper()
	a = &App{}
	running, closes = &atomic.Bool{}, &atomic.Int32{}
	a.tsYield.running = running.Load
	a.tsYield.close = func() error {
		closes.Add(1)
		running.Store(false)
		return nil
	}
	t.Cleanup(a.detachShareService)
	return a, running, closes
}

func testIPCClient(t *testing.T) *shareservice.IPCClient {
	t.Helper()
	dir := t.TempDir()
	if _, err := shareservice.LoadOrCreateIPCToken(dir); err != nil {
		t.Fatal(err)
	}
	c, err := shareservice.NewIPCClientFromDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// tailscaleBlocked asks ncommander for a node in an empty directory. It only
// reports the switch: a blocked process is refused before anything is touched,
// and an unblocked one is refused by an unusable lock path.
func tailscaleBlocked(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	restore := appdir.Override(dir)
	defer restore()
	if err := os.MkdirAll(appdir.Path("tsnet-state.lock"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := ncommander.LoginTailscale(context.Background(), "")
	if err == nil {
		t.Fatal("unexpected node")
	}
	return errors.Is(err, ncommander.ErrTailscaleNodeBusy)
}

func TestAttachShareServiceGivesUpTailscaleNode(t *testing.T) {
	a, running, closes := yieldApp(t)
	running.Store(true)
	client := testIPCClient(t)

	a.attachShareServiceClient(client)
	if !tailscaleBlocked(t) {
		t.Fatal("attached app may still start the node")
	}
	waitUntil(t, "node closed", func() bool { return closes.Load() == 1 })

	a.detachShareService()
	if tailscaleBlocked(t) {
		t.Fatal("detached app is still blocked")
	}
	a.attachShareServiceClient(client)
	a.detachShareService()
	a.attachShareServiceClient(client)
	if !tailscaleBlocked(t) {
		t.Fatal("switch does not match the final attached state")
	}
}

func TestAttachedAppHostingSharesKeepsTailscaleNode(t *testing.T) {
	a, running, closes := yieldApp(t)
	running.Store(true)
	a.tsYield.hosting = func() bool { return true }
	a.attachShareServiceClient(testIPCClient(t))
	waitUntil(t, "warning", a.tsYield.warned.Load)
	if closes.Load() != 0 {
		t.Fatal("node closed under the app's own shares")
	}
}

func TestTailscaleYieldWatcher(t *testing.T) {
	a, running, _ := yieldApp(t)
	var attaches atomic.Int32
	var hosting atomic.Bool
	a.tsYield.hosting = hosting.Load
	a.tsYield.attach = func() bool { attaches.Add(1); return false }

	// No node, or own shares: never looks for the service.
	a.checkTailscaleYield()
	running.Store(true)
	hosting.Store(true)
	a.checkTailscaleYield()
	if attaches.Load() != 0 {
		t.Fatalf("attaches = %d", attaches.Load())
	}
	hosting.Store(false)
	a.startTailscaleYieldWatcher(5 * time.Millisecond)
	a.startTailscaleYieldWatcher(5 * time.Millisecond) // second start is a no-op
	waitUntil(t, "attach attempts", func() bool { return attaches.Load() >= 2 })
	a.stopTailscaleYieldWatcher()
	n := attaches.Load()
	time.Sleep(30 * time.Millisecond)
	if attaches.Load() != n {
		t.Fatal("watcher still runs after stop")
	}

	// Attached: nothing left to look for.
	a.attachShareServiceClient(testIPCClient(t))
	running.Store(true)
	a.checkTailscaleYield()
	if attaches.Load() != n {
		t.Fatal("attached app looked for the service again")
	}
}
