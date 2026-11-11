package main

// WP4 (§8-D2): the app asks the user before resuming a paused job: at
// startup only the actionable jobs are offered, a paused job whose time has
// come is reported once with "nc:quota_resume_due", and the Drive quota
// pre-flight warns without ever blocking. The daily soft limit setting is
// applied on save and kept across UI saves.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/pkg/ncommander"
	"gdrive_mirror_wails/test/simulation"

	"google.golang.org/api/drive/v3"
)

func eventsNamed(evs []emittedEvent, name string) []emittedEvent {
	var out []emittedEvent
	for _, e := range evs {
		if e.name == name {
			out = append(out, e)
		}
	}
	return out
}

func seedPausedJob(t *testing.T, q *ncommander.QueueDB, id string, resumeAfter time.Time, reason string) {
	t.Helper()
	if err := q.EnqueueJob(ncommander.TransferJobRecord{ID: id, OpType: "copy", SrcKind: "local", TgtKind: "local",
		ItemsJSON: `["/nowhere"]`, TargetDir: "/", ConflictPolicy: "skip", WorkerCount: 5}); err != nil {
		t.Fatal(err)
	}
	if err := q.UpdateJobPause(id, reason, resumeAfter); err != nil {
		t.Fatal(err)
	}
}

func TestWP4_StartupOffersOnlyActionableJobs_ThenResumeDueOnce(t *testing.T) {
	get := captureEvents(t)
	app := isolateApp(t, NewApp())
	app.setContext(context.Background())
	dbPath := filepath.Join(t.TempDir(), "queue.db")

	// A previous session left: a crashed PENDING job, a paused job that is
	// due, and a paused job that is not due yet.
	pre, err := ncommander.NewQueueDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	_ = pre.EnqueueJob(ncommander.TransferJobRecord{ID: "crashed", OpType: "copy", SrcKind: "local", TgtKind: "local", ItemsJSON: `["/x"]`, TargetDir: "/", ConflictPolicy: "skip"})
	seedPausedJob(t, pre, "due", now.Add(-time.Minute), "daily_limit")
	seedPausedJob(t, pre, "later", now.Add(2*time.Hour), "daily_limit")
	_ = pre.Close()

	app.initQueueDB(dbPath)
	t.Cleanup(func() { _ = app.ncManager.GetQueueDB().Close() })

	rec := eventsNamed(get(), "nc:unrecovered_jobs")
	if len(rec) != 1 {
		t.Fatalf("nc:unrecovered_jobs events = %d, want 1", len(rec))
	}
	jobs, _ := rec[0].data.([]ncommander.TransferJobRecord)
	if len(jobs) != 2 || jobs[0].ID == "later" || jobs[1].ID == "later" {
		t.Fatalf("startup prompt = %v, want crashed + due (not the not-yet-due job)", jobs)
	}

	// The due job was offered at startup: the watcher does not offer it again.
	app.checkQuotaResumeDue(now)
	if n := len(eventsNamed(get(), "nc:quota_resume_due")); n != 0 {
		t.Fatalf("startup-offered job reported again (%d events)", n)
	}
	// When "later" is due it is reported once, as a question (not started).
	app.checkQuotaResumeDue(now.Add(3 * time.Hour))
	app.checkQuotaResumeDue(now.Add(4 * time.Hour))
	due := eventsNamed(get(), "nc:quota_resume_due")
	if len(due) != 1 {
		t.Fatalf("nc:quota_resume_due events = %d, want exactly 1", len(due))
	}
	b, _ := json.Marshal(due[0].data)
	var payload []map[string]interface{}
	_ = json.Unmarshal(b, &payload)
	if len(payload) != 1 || payload[0]["id"] != "later" || payload[0]["status"] != ncommander.JobStatusPausedQuota || payload[0]["resume_after"] == nil {
		t.Fatalf("payload = %s", b)
	}
	if j, _ := app.ncManager.GetQueueDB().GetJob("later"); j == nil || j.Status != ncommander.JobStatusPausedQuota {
		t.Fatalf("a due job must not be started without the user's consent: %+v", j)
	}
	if app.ncManager.IsRunning() {
		t.Fatal("nothing may start silently")
	}
}

func TestWP4_NCResumeQueueJob_UnknownAndNoQueue(t *testing.T) {
	app := isolateApp(t, NewApp())
	if err := app.NCResumeQueueJob("nope"); err == nil {
		t.Fatal("without a queue DB the resume must fail")
	}
	app.initQueueDB(filepath.Join(t.TempDir(), "queue.db"))
	t.Cleanup(func() { _ = app.ncManager.GetQueueDB().Close() })
	if err := app.NCResumeQueueJob("nope"); err == nil {
		t.Fatal("unknown job must fail")
	}
}

func TestWP4_NCPreflightDriveQuota(t *testing.T) {
	app := isolateApp(t, NewApp())
	m := simulation.NewMockDriveServer(nil)
	t.Cleanup(m.Close)
	srv, err := m.DriveService(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	app.accountServiceFactory = func(_ context.Context, id string) (*drive.Service, *gdrive.GDriveAccountProfile, error) {
		return srv, &gdrive.GDriveAccountProfile{ID: id, Email: "wp4@example.com"}, nil
	}
	const gib = int64(1) << 30
	m.SetStorageQuota(100*gib, 95*gib, false)

	r, err := app.NCPreflightDriveQuota("local", "gdrive:acc1", "/", "copy", 10*gib, true)
	if err != nil || r == nil || !r.Checked || !r.Warn || !r.StorageInsufficient || r.Free != 5*gib {
		t.Fatalf("10 GiB into 5 GiB free must warn: %+v (%v)", r, err)
	}
	r, _ = app.NCPreflightDriveQuota("local", "gdrive:acc1", "/", "copy", 0, false)
	if r.Warn {
		t.Fatalf("unknown total with free space must not warn: %+v", r)
	}
	r, _ = app.NCPreflightDriveQuota("gdrive:acc1", "gdrive:acc1", "/", "move", 10*gib, true)
	if r.Checked || r.Warn {
		t.Fatalf("a same-account Drive move uses no storage: no check, got %+v", r)
	}
	r, _ = app.NCPreflightDriveQuota("gdrive:acc1", "local", "/", "copy", 10*gib, true)
	if r.Checked || r.Warn {
		t.Fatalf("non-Drive target: no check, got %+v", r)
	}
	// Daily soft limit nearly used up on this account.
	m.SetStorageQuota(0, 0, false)
	app.quotaTracker.SetSoftLimitBytes(20 * gib)
	app.quotaTracker.Record("acc1", 15*gib)
	r, _ = app.NCPreflightDriveQuota("local", "gdrive:acc1", "/", "copy", 10*gib, true)
	if !r.Warn || !r.DailyWouldExceed || r.DailyUsed != 15*gib || r.DailyLimit != 20*gib || !r.Unlimited {
		t.Fatalf("daily soft limit overrun must warn: %+v", r)
	}
	// A quota read failure never blocks.
	app.accountServiceFactory = func(context.Context, string) (*drive.Service, *gdrive.GDriveAccountProfile, error) {
		return nil, nil, errRealAuthDisabled
	}
	r, err = app.NCPreflightDriveQuota("local", "gdrive:acc2", "/", "copy", 10*gib, true)
	if err != nil || r == nil || r.Warn {
		t.Fatalf("unreachable account must not warn/block: %+v (%v)", r, err)
	}
}

func TestWP4_SaveConfig_DailySoftLimit(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(filepath.Dir(exe), config.ConfigFileName)
	if _, err := os.Stat(cfgPath); err == nil {
		t.Skipf("refusing to overwrite an existing %s", cfgPath)
	}
	t.Cleanup(func() { _ = os.Remove(cfgPath) })
	if err := os.WriteFile(cfgPath, []byte(`{"daily_upload_soft_limit_gb":0,"concurrency_mode":"fixed"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &App{ncManager: ncommander.NewManager(nil, nil, nil), quotaTracker: gdrive.NewDailyUploadTracker(nil, nil)}
	a.quotaTracker.SetSoftLimitBytes(700 << 30)
	// The UI payload has no daily limit key: the stored 0 (off) must stay
	// and be applied.
	if err := a.SaveConfig(config.AppConfig{ConcurrencyMode: "fixed"}); err != nil {
		t.Fatal(err)
	}
	if got := a.quotaTracker.SoftLimitBytes(); got != 0 {
		t.Fatalf("tracker limit = %d, want 0 (off, from config.json)", got)
	}
	disk, _ := config.LoadConfig()
	if disk.DailyUploadSoftLimitGB == nil || *disk.DailyUploadSoftLimitGB != 0 {
		t.Fatalf("stored limit lost: %v", disk.DailyUploadSoftLimitGB)
	}
}

// Review 4: a Shared Drive target folder is not checked against the user's
// My Drive quota; storage_space_guard=false skips the storage check.
func TestWP4_NCPreflightDriveQuota_SharedDriveAndSettingOff(t *testing.T) {
	app := isolateApp(t, NewApp())
	m := simulation.NewMockDriveServer(nil)
	t.Cleanup(m.Close)
	srv, err := m.DriveService(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	app.accountServiceFactory = func(_ context.Context, id string) (*drive.Service, *gdrive.GDriveAccountProfile, error) {
		return srv, &gdrive.GDriveAccountProfile{ID: id, Email: "wp4@example.com"}, nil
	}
	const gib = int64(1) << 30
	m.SetStorageQuota(100*gib, 100*gib, false) // My Drive full
	m.AddFile(&simulation.MockFile{ID: "sd_root", Name: "Team", MimeType: simulation.FolderMimeType, Parents: []string{"root"}, DriveID: "sd1"})

	r, err := app.NCPreflightDriveQuota("local", "gdrive:acc1", "/Team", "copy", 10*gib, true)
	if err != nil || r.Warn || r.StorageInsufficient || !r.SharedDrive || m.Calls(simulation.EndpointAbout) != 0 {
		t.Fatalf("Shared Drive target: no storage check/warning, got %+v (about=%d, err=%v)", r, m.Calls(simulation.EndpointAbout), err)
	}
	r, _ = app.NCPreflightDriveQuota("local", "gdrive:acc1", "id:sd_root", "copy", 10*gib, true)
	if r.Warn || !r.SharedDrive {
		t.Fatalf("upload-style id: target in a Shared Drive: %+v", r)
	}
	r, _ = app.NCPreflightDriveQuota("local", "gdrive:acc1", "/", "copy", 10*gib, true)
	if !r.Warn || !r.StorageInsufficient {
		t.Fatalf("My Drive target with a full quota must still warn: %+v", r)
	}
	app.setStorageSpaceGuard(false)
	before := m.Calls(simulation.EndpointAbout)
	r, _ = app.NCPreflightDriveQuota("local", "gdrive:acc1", "/", "copy", 10*gib, true)
	if r.Warn || r.Checked || m.Calls(simulation.EndpointAbout) != before {
		t.Fatalf("storage_space_guard=false: no storage check, got %+v", r)
	}
}
