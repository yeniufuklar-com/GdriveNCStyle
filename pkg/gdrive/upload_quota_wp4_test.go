package gdrive_test

// WP4: the upload tab feeds the per-account daily counter, stops before the
// daily soft limit is passed and before the Drive is full (no failed file),
// and an unlimited Drive is never blocked.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/test/simulation"
)

const upPayload = "payload!" // 8 bytes

func writeUploadDir(t *testing.T, n int) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "up")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%02d.txt", i)), []byte(upPayload), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func runUpload(t *testing.T, m *simulation.MockDriveServer, dir string, tr *gdrive.DailyUploadTracker, workers int) map[string]interface{} {
	t.Helper()
	srv, err := m.DriveServiceWithBackoff(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	emit, ch := finishCatcher(t, "upload:finished")
	ue := gdrive.NewUploadEngine(srv, nil, emit)
	ue.SetDailyUploadTracker(tr)
	ue.StartUpload(context.Background(), []string{dir}, "root", nil, "always_overwrite", workers, 0)
	fin, _ := waitFinish(t, ch, 20*time.Second, ue.Stop)
	return fin
}

func TestUploadEngine_FeedsDailyCounter(t *testing.T) {
	m := simulation.NewMockDriveServer(nil)
	t.Cleanup(m.Close)
	tr := gdrive.NewDailyUploadTracker(nil, nil)
	tr.SetDefaultAccountResolver(func() string { return "acc_default" })
	fin := runUpload(t, m, writeUploadDir(t, 6), tr, 2)
	if fin["halt_code"] != nil {
		t.Fatalf("unexpected halt: %v", fin)
	}
	if got := tr.Used("acc_default"); got != 6*int64(len(upPayload)) {
		t.Fatalf("counter = %d, want %d", got, 6*len(upPayload))
	}
}

func TestUploadEngine_DailySoftLimit_PausesWithoutFailures(t *testing.T) {
	const allowed = 5
	m := simulation.NewMockDriveServer(nil)
	t.Cleanup(m.Close)
	tr := gdrive.NewDailyUploadTracker(nil, nil)
	tr.SetSoftLimitBytes(allowed * int64(len(upPayload)))
	fin := runUpload(t, m, writeUploadDir(t, 20), tr, 3)
	uploads := m.Calls(simulation.EndpointUploadCreate, simulation.EndpointResumableInit)
	if fin["halt_code"] != "daily_limit" || fin["halt_message_key"] != "nc_halt_daily_limit" {
		t.Fatalf("finish = %v, want daily_limit halt", fin)
	}
	if uploads != allowed {
		t.Fatalf("uploads = %d, want exactly %d (never past the soft limit)", uploads, allowed)
	}
}

func TestUploadEngine_SpaceGuard_StopsBeforeFull(t *testing.T) {
	const fitting = 4
	m := simulation.NewMockDriveServer(nil)
	t.Cleanup(m.Close)
	m.SetStorageQuota(500+fitting*int64(len(upPayload)), 500, true)
	fin := runUpload(t, m, writeUploadDir(t, 15), nil, 3)
	uploads := m.Calls(simulation.EndpointUploadCreate, simulation.EndpointResumableInit)
	if fin["halt_code"] != "storage_full" {
		t.Fatalf("finish = %v, want storage_full", fin)
	}
	if uploads != fitting {
		t.Fatalf("upload requests = %d, want %d: the guard must stop before the Drive answers 403", uploads, fitting)
	}
	if p, _ := fin["processed"].(float64); int(p) != fitting {
		t.Fatalf("processed = %v, want %d", fin["processed"], fitting)
	}
}

func TestUploadEngine_UnlimitedStorage_NotBlocked(t *testing.T) {
	m := simulation.NewMockDriveServer(nil)
	t.Cleanup(m.Close)
	m.SetStorageQuota(0, 1<<50, false)
	fin := runUpload(t, m, writeUploadDir(t, 5), nil, 2)
	if fin["halt_code"] != nil {
		t.Fatalf("unlimited storage halted: %v", fin)
	}
}

// Review 4: uploading into a Shared Drive folder ignores the (full) My Drive
// quota; the storage_space_guard setting turns the guard off.
func TestUploadEngine_SharedDriveTarget_GuardOff(t *testing.T) {
	m := simulation.NewMockDriveServer(nil)
	t.Cleanup(m.Close)
	m.SetStorageQuota(1, 1, false)
	m.AddFile(&simulation.MockFile{ID: "sd_root", Name: "Team", MimeType: simulation.FolderMimeType, Parents: []string{"root"}, DriveID: "sd1"})
	srv, err := m.DriveServiceWithBackoff(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	emit, ch := finishCatcher(t, "upload:finished")
	ue := gdrive.NewUploadEngine(srv, nil, emit)
	ue.StartUpload(context.Background(), []string{writeUploadDir(t, 4)}, "sd_root", nil, "always_overwrite", 2, 0)
	fin, _ := waitFinish(t, ch, 20*time.Second, ue.Stop)
	if fin["halt_code"] != nil || m.Calls(simulation.EndpointAbout) != 0 {
		t.Fatalf("Shared Drive upload stopped by the My Drive quota: %v (about=%d)", fin, m.Calls(simulation.EndpointAbout))
	}

	m2 := simulation.NewMockDriveServer(nil)
	t.Cleanup(m2.Close)
	m2.SetStorageQuota(1, 1, false)
	srv2, _ := m2.DriveServiceWithBackoff(context.Background(), nil)
	emit2, ch2 := finishCatcher(t, "upload:finished")
	ue2 := gdrive.NewUploadEngine(srv2, nil, emit2)
	ue2.SetStorageSpaceGuard(false)
	ue2.StartUpload(context.Background(), []string{writeUploadDir(t, 3)}, "root", nil, "always_overwrite", 2, 0)
	fin2, _ := waitFinish(t, ch2, 20*time.Second, ue2.Stop)
	if fin2["halt_code"] != nil || m2.Calls(simulation.EndpointAbout) != 0 {
		t.Fatalf("guard off must not stop or query: %v", fin2)
	}
}
