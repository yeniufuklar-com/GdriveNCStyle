package gdrive_test

// WP2: the upload tab (UploadEngine) and the download tab (SyncEngine) ride
// on the account's shared throttle. A rate-limit episode longer than the
// transport's 5-retry budget pauses the account instead of failing every
// in-flight file (no per-file error flood), and no file fails.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/test/simulation"
	"gdrive_mirror_wails/test/simulation/testutil"
)

// rateLimitBurst is a rate-limit episode of 24 consecutive 429 responses:
// more than workers × (MaxRetries+1) = 3 × 6 = 18, so without account-wide
// coordination every in-flight file exhausts its retries and fails.
const rateLimitBurst = 24

func TestUploadEngine_RateLimitEpisode_NoErrorFlood(t *testing.T) {
	const nFiles, workers = 12, 3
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
	fault := m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: testutil.ReasonRateLimitExceeded429, Times: rateLimitBurst})
	srv, err := m.DriveServiceWithBackoff(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	emit, ch := finishCatcher(t, "upload:finished")
	ue := gdrive.NewUploadEngine(srv, nil, emit)
	ue.StartUpload(context.Background(), []string{dir}, "root", nil, "always_overwrite", workers, 0)
	fin, took := waitFinish(t, ch, 60*time.Second, ue.Stop)

	uploaded := m.Count() - m.FolderCount()
	var st gdrive.ThrottleStats
	if th := gdrive.ThrottleForService(srv); th != nil {
		st = th.Stats()
	}
	t.Logf("upload tab, %d×429: finished in %v, uploaded %d/%d, fault fired %d, throttle %+v, event %v",
		rateLimitBurst, took, uploaded, nFiles, fault.Fired(), st, fin)
	if fault.Fired() != rateLimitBurst {
		t.Fatalf("fault fired %d times, want %d", fault.Fired(), rateLimitBurst)
	}
	if uploaded != nFiles {
		t.Fatalf("uploaded %d/%d files: a rate-limit episode must pause the account, not fail files", uploaded, nFiles)
	}
	if fin["halt_code"] != nil {
		t.Fatalf("rate limit must not halt the run: %v", fin)
	}
}

func TestSyncEngine_RateLimitEpisode_NoErrorFlood(t *testing.T) {
	const nFiles, workers = 12, 3
	m := simulation.NewMockDriveServer(nil)
	t.Cleanup(m.Close)
	for i := 0; i < nFiles; i++ {
		m.AddFile(&simulation.MockFile{
			ID: fmt.Sprintf("dl%02d", i), Name: fmt.Sprintf("d%02d.txt", i), MimeType: "text/plain",
			Parents: []string{"root"}, Content: []byte("payload"),
		})
	}
	fault := m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesDownload, Reason: testutil.ReasonRateLimitExceeded429, Times: rateLimitBurst})
	srv, err := m.DriveServiceWithBackoff(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	emit, ch := finishCatcher(t, "sync:finished")
	se := gdrive.NewSyncEngine(srv, nil, emit)
	local := t.TempDir()
	se.StartSync(context.Background(), []gdrive.FolderTarget{{ID: "root"}}, local, workers, 0)
	fin, took := waitFinish(t, ch, 60*time.Second, se.Stop)

	downloaded := 0
	_ = filepath.Walk(local, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && filepath.Ext(p) == ".txt" {
			downloaded++
		}
		return nil
	})
	t.Logf("download tab, %d×429: finished in %v, downloaded %d/%d, fault fired %d, event %v",
		rateLimitBurst, took, downloaded, nFiles, fault.Fired(), fin)
	if fault.Fired() != rateLimitBurst {
		t.Fatalf("fault fired %d times, want %d", fault.Fired(), rateLimitBurst)
	}
	if downloaded != nFiles {
		t.Fatalf("downloaded %d/%d files: a rate-limit episode must pause the account, not fail files", downloaded, nFiles)
	}
	if fin["halt_code"] != nil {
		t.Fatalf("rate limit must not halt the run: %v", fin)
	}
}
