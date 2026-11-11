package gdrive_test

// WP1: the upload tab (UploadEngine) and the download tab (SyncEngine) stop on
// a permanent error class instead of failing every remaining file one by one,
// and report the reason through their existing *:finished event (new optional
// fields halt_code / halt_message_key).

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/test/simulation"
	"gdrive_mirror_wails/test/simulation/testutil"
)

// finishCatcher captures the JSON view of the first event named name.
func finishCatcher(t *testing.T, name string) (func(string, interface{}), <-chan map[string]interface{}) {
	t.Helper()
	ch := make(chan map[string]interface{}, 1)
	return func(event string, data interface{}) {
		if event != name {
			return
		}
		b, _ := json.Marshal(data)
		var m map[string]interface{}
		_ = json.Unmarshal(b, &m)
		select {
		case ch <- m:
		default:
		}
	}, ch
}

func waitFinish(t *testing.T, ch <-chan map[string]interface{}, timeout time.Duration, stop func()) (map[string]interface{}, time.Duration) {
	t.Helper()
	start := time.Now()
	select {
	case m := <-ch:
		return m, time.Since(start)
	case <-time.After(timeout):
		stop()
		t.Fatalf("engine did not finish within %v", timeout)
	}
	return nil, 0
}

func TestUploadEngine_StorageFull_HaltsWithoutFlood(t *testing.T) {
	const (
		nFiles  = 40
		workers = 3
	)
	dir := filepath.Join(t.TempDir(), "up")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < nFiles; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%02d.txt", i)), []byte("payload"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := simulation.NewMockDriveServer(nil)
	t.Cleanup(m.Close)
	// Every upload -> 403 storageQuotaExceeded. A fault, not SetStorageQuota:
	// with a full quota the WP4 space guard stops the run before any upload
	// (TestUploadEngine_SpaceGuard_StopsBeforeFull); this test covers the
	// Drive's own 403.
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: testutil.ReasonStorageQuotaExceeded})
	srv, err := m.DriveServiceWithBackoff(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	emit, ch := finishCatcher(t, "upload:finished")
	ue := gdrive.NewUploadEngine(srv, nil, emit)

	ue.StartUpload(context.Background(), []string{dir}, "root", nil, "always_overwrite", workers, 0)
	fin, took := waitFinish(t, ch, 20*time.Second, ue.Stop)

	attempts := m.Calls(simulation.EndpointUploadCreate, simulation.EndpointResumableInit)
	t.Logf("upload tab, Drive full: finished in %v, upload attempts=%d/%d, event=%v", took, attempts, nFiles, fin)
	if attempts < 1 || attempts > workers {
		t.Fatalf("upload attempts = %d, want 1..%d (no per-file error flood)", attempts, workers)
	}
	if fin["halt_code"] != "storage_full" || fin["halt_message_key"] != "nc_halt_storage_full" {
		t.Fatalf("upload:finished halt fields = %v / %v, want storage_full / nc_halt_storage_full", fin["halt_code"], fin["halt_message_key"])
	}
	if fin["stopped"] == true {
		t.Fatalf("halt must not be reported as a user stop: %v", fin)
	}
}

func TestSyncEngine_DailyLimit_HaltsWithoutFlood(t *testing.T) {
	const (
		nFiles  = 30
		workers = 3
	)
	m := simulation.NewMockDriveServer(nil)
	t.Cleanup(m.Close)
	for i := 0; i < nFiles; i++ {
		m.AddFile(&simulation.MockFile{
			ID: fmt.Sprintf("dl%02d", i), Name: fmt.Sprintf("d%02d.txt", i), MimeType: "text/plain",
			Parents: []string{"root"}, Content: []byte("payload"),
		})
	}
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesDownload, Reason: testutil.ReasonDailyLimitExceeded})
	srv, err := m.DriveServiceWithBackoff(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	emit, ch := finishCatcher(t, "sync:finished")
	se := gdrive.NewSyncEngine(srv, nil, emit)

	se.StartSync(context.Background(), []gdrive.FolderTarget{{ID: "root"}}, t.TempDir(), workers, 0)
	fin, took := waitFinish(t, ch, 30*time.Second, se.Stop)

	downloads := m.Calls(simulation.EndpointFilesDownload)
	t.Logf("download tab, daily limit: finished in %v, download requests=%d (files %d), event=%v", took, downloads, nFiles, fin)
	if downloads < 1 || downloads > workers {
		t.Fatalf("download requests = %d, want 1..%d", downloads, workers)
	}
	if fin["halt_code"] != "daily_limit" || fin["halt_message_key"] != "nc_halt_daily_limit" {
		t.Fatalf("sync:finished halt fields = %v / %v, want daily_limit / nc_halt_daily_limit", fin["halt_code"], fin["halt_message_key"])
	}
}

func TestUploadEngine_TransientErrorsDoNotHalt(t *testing.T) {
	// Guard: a 500 on one upload is retried by the transport and the job
	// completes normally without any halt fields.
	dir := filepath.Join(t.TempDir(), "up")
	_ = os.MkdirAll(dir, 0o755)
	for i := 0; i < 5; i++ {
		_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%d.txt", i)), []byte("x"), 0o644)
	}
	m := simulation.NewMockDriveServer(nil)
	t.Cleanup(m.Close)
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Status: 503, Times: 1})
	srv, _ := m.DriveServiceWithBackoff(context.Background(), nil)
	emit, ch := finishCatcher(t, "upload:finished")
	ue := gdrive.NewUploadEngine(srv, nil, emit)
	ue.StartUpload(context.Background(), []string{dir}, "root", nil, "always_overwrite", 2, 0)
	fin, _ := waitFinish(t, ch, 20*time.Second, ue.Stop)
	if _, ok := fin["halt_code"]; ok {
		t.Fatalf("transient error must not halt: %v", fin)
	}
	if fin["processed"] != float64(5) {
		t.Fatalf("processed = %v, want 5", fin["processed"])
	}
}
