package main

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"

	"google.golang.org/api/drive/v3"
	gmailapi "google.golang.org/api/gmail/v1"
)

type emittedEvent struct {
	name string
	data interface{}
}

// captureEvents replaces the Wails emitter with a recorder for one test.
func captureEvents(t *testing.T) (get func() []emittedEvent) {
	t.Helper()
	var mu sync.Mutex
	var events []emittedEvent
	orig := runtimeEventsEmit
	runtimeEventsEmit = func(ctx context.Context, name string, data ...interface{}) {
		if ctx == nil {
			t.Errorf("event %q emitted with a nil context", name)
		}
		mu.Lock()
		defer mu.Unlock()
		var d interface{}
		if len(data) > 0 {
			d = data[0]
		}
		events = append(events, emittedEvent{name, d})
	}
	t.Cleanup(func() { runtimeEventsEmit = orig })
	return func() []emittedEvent {
		mu.Lock()
		defer mu.Unlock()
		return append([]emittedEvent(nil), events...)
	}
}

func hasEvent(evs []emittedEvent, name string) bool {
	for _, e := range evs {
		if e.name == name {
			return true
		}
	}
	return false
}

func warningLogs(evs []emittedEvent) []string {
	var out []string
	for _, e := range evs {
		if e.name != "log:message" {
			continue
		}
		if m, ok := e.data.(map[string]string); ok && m["level"] == "WARNING" {
			out = append(out, m["message"])
		}
	}
	return out
}

// Task 4: with a context, every event (engine callbacks, logs, notifications)
// goes through the single emit helper; without one nothing is emitted.
func TestEmit_RoutesAllEventsThroughHelper(t *testing.T) {
	get := captureEvents(t)
	app := isolateApp(t, NewApp())
	api := newFakeDriveAPI(t)
	app.driveServiceFactory = func(context.Context, string, func(string, string)) (*drive.Service, error) {
		return api.driveService(t), nil
	}
	app.gmailServiceFactory = func(context.Context, string, func(string, string)) (*gmailapi.Service, error) {
		return api.gmailService(t), nil
	}
	if !app.EnsureAuthenticated() {
		t.Fatalf("EnsureAuthenticated failed")
	}

	app.LogToUI("INFO", "before startup")
	app.getSyncEngine().EventEmitter("sync:progress", nil)
	if n := len(get()); n != 0 {
		t.Fatalf("%d event(s) emitted without a Wails context", n)
	}

	app.setContext(context.Background()) // stands in for the Wails context
	app.LogToUI("INFO", "after startup")
	app.getSyncEngine().EventEmitter("sync:finished", nil)
	app.getUploadEngine().EventEmitter("upload:finished", nil)
	app.getDedupEngine().EventEmitter("dedup:finished", nil)
	app.getGmailEngine().EventEmitter("gmail:finished", nil)

	evs := get()
	for _, name := range []string{"log:message", "sync:finished", "upload:finished", "dedup:finished", "gmail:finished", "app:notification"} {
		if !hasEvent(evs, name) {
			t.Errorf("event %q was not emitted via emit()", name)
		}
	}
}

// Task 4: the Wails context is written by startup and read by goroutines;
// it must be race free (-race).
func TestContext_ConcurrentSetAndEmit_NoRace(t *testing.T) {
	captureEvents(t)
	app := isolateApp(t, NewApp())
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			app.setContext(context.Background())
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			app.LogToUI("INFO", "x")
			_ = app.opCtx()
		}
	}()
	wg.Wait()
}

// Task 7: skipped unsafe items are logged as WARNING.
func TestSyncCompareDownload_UnsafeItemsLoggedAsWarning(t *testing.T) {
	get := captureEvents(t)
	app := isolateApp(t, NewApp())
	app.setContext(context.Background())
	api := newFakeDriveAPI(t)
	app.driveServiceFactory = func(context.Context, string, func(string, string)) (*drive.Service, error) {
		return api.driveService(t), nil
	}
	root := t.TempDir()
	res := app.SyncCompareDownload(root, "root", []gdrive.CompareItem{
		{RelativePath: "../evil.txt", FileName: "evil.txt", DriveID: "e", DriveSize: 1},
		{RelativePath: "../evildir", IsDir: true},
	})
	if res == "OK" {
		t.Errorf("only unsafe items were given; nothing should have started, got %q", res)
	}
	warns := warningLogs(get())
	if len(warns) != 2 {
		t.Fatalf("expected 2 WARNING logs for skipped items, got %d: %v", len(warns), warns)
	}
	for _, w := range warns {
		if !strings.Contains(w, "Güvensiz") {
			t.Errorf("unexpected warning text: %q", w)
		}
	}
}

func TestResolveUnderRoot(t *testing.T) {
	root := t.TempDir()
	ok := []string{"a.txt", "a/b.txt", "a/../b.txt", "./c.txt", "dir/"}
	for _, rel := range ok {
		if _, err := resolveUnderRoot(root, rel, false); err != nil {
			t.Errorf("resolveUnderRoot(%q) rejected: %v", rel, err)
		}
	}
	bad := []string{"..", "../x", "a/../../x", "/etc/passwd", "\\x", "", "."}
	for _, rel := range bad {
		if p, err := resolveUnderRoot(root, rel, false); err == nil {
			t.Errorf("resolveUnderRoot(%q) accepted -> %s", rel, p)
		}
	}
	if _, err := resolveUnderRoot(root, "", true); err != nil {
		t.Errorf("root itself must be allowed for directories: %v", err)
	}
}

// Task 2/3: a running engine keeps its service (UpdateService refuses) and the
// error is reported; once idle it is switched to the current service.
func TestEnsureEngines_RunningEngineUpdatedWhenIdle(t *testing.T) {
	app := isolateApp(t, NewApp())
	a, b := newFakeDriveAPI(t), newFakeDriveAPI(t)
	a.blocking.Store(true)
	app.driveServiceFactory = func(context.Context, string, func(string, string)) (*drive.Service, error) {
		return a.driveService(t), nil
	}
	if !app.EnsureDriveAuthenticated() {
		t.Fatalf("EnsureDriveAuthenticated failed")
	}
	if res := app.SyncCompareDownload(t.TempDir(), "root", []gdrive.CompareItem{{RelativePath: "f", FileName: "f", DriveID: "f", DriveSize: 1}}); res != "OK" {
		t.Fatalf("SyncCompareDownload: %s", res)
	}
	a.waitFirstHit(t)
	se := app.getSyncEngine()

	app.setServices(b.driveService(t), nil, false)
	if err := app.ensureEngines(); err == nil || !strings.Contains(err.Error(), "indirme motoru") {
		t.Errorf("ensureEngines must report the running download engine, got %v", err)
	}
	if app.getSyncEngine() != se {
		t.Fatalf("running engine was replaced")
	}

	app.StopDownload()
	waitUntil(t, "download stop", func() bool { return !se.IsRunning() })
	if err := app.ensureEngines(); err != nil {
		t.Errorf("idle engines must accept the new service: %v", err)
	}
	before := b.hits.Load()
	if res := app.SyncCompareDownload(t.TempDir(), "root", []gdrive.CompareItem{{RelativePath: "g", FileName: "g", DriveID: "g", DriveSize: 1}}); res != "OK" {
		t.Fatalf("SyncCompareDownload: %s", res)
	}
	waitUntil(t, "second download", func() bool { return !se.IsRunning() })
	if b.hits.Load() == before {
		t.Errorf("idle engine did not switch to the new service")
	}
}

// Task 2: if the new default account's service cannot be created, the old
// account's services must not stay in use.
func TestSetDefaultGDriveAccount_ServiceFailureDropsOldServices(t *testing.T) {
	writeTestAccounts(t, twoAccountsJSON, "token_acc_a.json", "token_acc_b.json")
	app := isolateApp(t, NewApp())
	fakes := wireAccountFakes(t, app)
	if !app.EnsureAuthenticated() {
		t.Fatalf("EnsureAuthenticated failed")
	}
	app.accountServiceFactory = func(context.Context, string) (*drive.Service, *gdrive.GDriveAccountProfile, error) {
		return nil, nil, errRealAuthDisabled
	}
	if err := app.SetDefaultGDriveAccount("acc_b"); err != nil {
		t.Fatalf("SetDefaultGDriveAccount: %v", err)
	}
	if app.getDriveService() != nil || app.getGmailService() != nil {
		t.Errorf("services of the previous default account are still installed")
	}
	// The next operation authenticates with the new default account's token.
	before := fakes.a.hits.Load()
	if res := app.SyncCompareDownload(t.TempDir(), "root", []gdrive.CompareItem{{RelativePath: "x", FileName: "x", DriveID: "x", DriveSize: 1}}); res != "OK" {
		t.Fatalf("SyncCompareDownload: %s", res)
	}
	waitUntil(t, "download", func() bool { return !app.getSyncEngine().IsRunning() })
	if fakes.a.hits.Load() != before {
		t.Errorf("old account used after a failed switch")
	}
}

// Task 3: the startup goroutine must not install a service for an account
// that is no longer the default.
func TestAdoptStartupDefaultService_SkipsStaleDefault(t *testing.T) {
	writeTestAccounts(t, twoAccountsJSON, "token_acc_a.json", "token_acc_b.json")
	app := isolateApp(t, NewApp())
	fakes := wireAccountFakes(t, app)
	if err := app.currentAccountManager().SetDefaultAccount("acc_b"); err != nil {
		t.Fatal(err)
	}
	app.adoptStartupDefaultService("acc_a", fakes.a.driveService(t))
	if app.getDriveService() != nil {
		t.Errorf("stale default account service was installed")
	}
	srvB := fakes.b.driveService(t)
	app.adoptStartupDefaultService("acc_b", srvB)
	if app.getDriveService() != srvB {
		t.Errorf("current default account service was not installed")
	}
	if app.getSyncEngine() == nil {
		t.Errorf("engines were not prepared for the startup service")
	}
}

// Task 9: stopTrayWatcher reports when the goroutine has exited.
func TestTrayWatcher_StopSignalsDone(t *testing.T) {
	app := &App{}
	app.startTrayWatcher(time.Millisecond)
	app.startTrayWatcher(time.Millisecond) // second start is a no-op
	done := app.stopTrayWatcher()
	if done == nil {
		t.Fatalf("expected a done channel for the running watcher")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("tray watcher did not exit")
	}
	if app.stopTrayWatcher() != nil {
		t.Errorf("stopping an already stopped watcher should return nil")
	}
}
