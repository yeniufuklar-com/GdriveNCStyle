package ncommander

// WP0 characterization tests (docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md §4).
//
// These tests PIN TODAY'S BEHAVIOUR (v2.5.3), including behaviour the plan
// classifies as a defect. They are expected to turn red when a later work
// package changes that behaviour on purpose; that package must then update
// the test together with the change and say why (plan §5.3):
//
//   TestChar_EngineCallsCreateDirectoryPerFile    -> WP5 (job-scoped ensureTargetDir)
//   TestChar_StorageQuotaTripsBreaker             -> WP1 (error classes)
//   TestChar_UploadAndNCCreateDuplicateFolders    -> WP6 (shared DriveFolderResolver)
//
// (TestChar_BackoffRetriesPOSTOnServerError lives in pkg/gdrive.)

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/test/simulation"
	"gdrive_mirror_wails/test/simulation/testutil"
	"google.golang.org/api/googleapi"
)

// --------------------------------------------------------------------------
// F1: the engine asks the target to create the destination folder once PER
// FILE TASK (operations.go executeTask), not once per folder.
// --------------------------------------------------------------------------

func TestChar_EngineCallsCreateDirectoryPerFile(t *testing.T) {
	const (
		nFiles   = 60
		nFolders = 6
		workers  = 4
	)

	t.Run("local_to_counting_local", func(t *testing.T) {
		base := t.TempDir()
		tree := buildLocalTree(t, filepath.Join(base, "src"), "job", nFiles, nFolders, 3)
		// One empty folder: becomes a directory task (+1 CreateDirectory).
		if err := os.MkdirAll(filepath.Join(tree.Root, "empty"), 0o755); err != nil {
			t.Fatal(err)
		}
		tgtDir := filepath.Join(base, "tgt")
		if err := os.MkdirAll(tgtDir, 0o755); err != nil {
			t.Fatal(err)
		}
		tgt := NewCountingSource(NewLocalFileSource())

		res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, tgt.AsFileSource(), tgtDir,
			ConflictOverwrite, workers, 30*time.Second, nil)
		if len(res.Finish.Errors) > 0 {
			t.Fatalf("job errors: %v", res.Finish.Errors)
		}

		gotCreate := tgt.Count(CallCreateDirectory)
		distinct := len(tgt.DistinctPaths(CallCreateDirectory))
		t.Logf("files=%d folders-with-files=%d empty=1 -> CreateDirectory=%d (distinct paths %d), Stat=%d, Upload=%d",
			nFiles, nFolders, gotCreate, distinct, tgt.Count(CallStat), tgt.Count(CallUpload))

		// TODAY: one CreateDirectory per file task + one per empty-folder task.
		if gotCreate != nFiles+1 {
			t.Fatalf("CreateDirectory calls = %d, want N+1 = %d (one per file task + empty dir)", gotCreate, nFiles+1)
		}
		// ...for only M+1 distinct folders: the redundancy WP5 removes.
		if distinct != nFolders+1 {
			t.Fatalf("distinct CreateDirectory paths = %d, want %d", distinct, nFolders+1)
		}
		if tgt.Count(CallStat) != nFiles || tgt.Count(CallUpload) != nFiles {
			t.Fatalf("Stat=%d Upload=%d, want %d each", tgt.Count(CallStat), tgt.Count(CallUpload), nFiles)
		}
	})

	t.Run("local_to_mock_drive", func(t *testing.T) {
		base := t.TempDir()
		tree := buildLocalTree(t, base, "job", nFiles, nFolders, 1)
		g, m := newMockDriveSource(t, false)
		m.AddFolder("root", "Target")
		tgt := NewCountingSource(g)

		res := runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, tgt.AsFileSource(), "/Target",
			ConflictOverwrite, workers, 30*time.Second, nil)
		if len(res.Finish.Errors) > 0 {
			t.Fatalf("job errors: %v", res.Finish.Errors)
		}

		counts := m.CallCounts()
		t.Logf("files=%d folders=%d -> wrapper CreateDirectory=%d; HTTP %v", nFiles, nFolders, tgt.Count(CallCreateDirectory), counts)

		// Engine level: still one CreateDirectory per file.
		if got := tgt.Count(CallCreateDirectory); got != nFiles {
			t.Fatalf("CreateDirectory calls = %d, want %d", got, nFiles)
		}
		// HTTP level: the Drive source's cache absorbs the repeats.
		// files.create (metadata) = "job" + M sub-folders; uploads = N.
		if got := counts[simulation.EndpointFilesCreate]; got != int64(nFolders+1) {
			t.Fatalf("folder creates = %d, want %d", got, nFolders+1)
		}
		if got := counts[simulation.EndpointUploadCreate]; got != nFiles {
			t.Fatalf("upload creates = %d, want %d", got, nFiles)
		}
		// files.list: name lookups for /Target and /Target/job only (new
		// sub-folders of a just-created folder are authoritative).
		if got := counts[simulation.EndpointFilesList]; got != 2 {
			t.Fatalf("files.list = %d, want 2", got)
		}
		if d := m.DuplicateNames(); len(d) != 0 {
			t.Fatalf("unexpected duplicates: %v", d)
		}
	})
}

// --------------------------------------------------------------------------
// K1: circuit_breaker.go isHTTP429Error treats storageQuotaExceeded ("Drive
// is full", permanent) as a rate limit because of the "quotaexceeded"
// substring, so the breaker opens and cycles instead of stopping the job.
// --------------------------------------------------------------------------

// mockDriveErr performs one real API call against the mock with the given
// reason injected and returns the resulting (wrapped) error, exactly as the
// engine would receive it from GDriveFileSource.Upload.
func mockDriveErr(t *testing.T, reason string) error {
	t.Helper()
	g, m := newMockDriveSource(t, false)
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: reason})
	err := g.Upload(context.Background(), strings.NewReader("x"), "/f.txt", 1, nil, nil)
	if err == nil {
		t.Fatalf("%s: expected an error", reason)
	}
	var gErr *googleapi.Error
	if !errors.As(err, &gErr) {
		t.Fatalf("%s: want wrapped *googleapi.Error, got %T: %v", reason, err, err)
	}
	return err
}

func TestChar_StorageQuotaTripsBreaker(t *testing.T) {
	t.Run("classification_table", func(t *testing.T) {
		// TODAY's isHTTP429Error verdict per Google reason (WP1 changes rows
		// marked "K1").
		want := map[string]bool{
			testutil.ReasonRateLimitExceeded:     true,
			testutil.ReasonRateLimitExceeded429:  true,
			testutil.ReasonUserRateLimitExceeded: true,
			testutil.ReasonStorageQuotaExceeded:  true, // K1: permanent "Drive full" treated as rate limit
			testutil.ReasonDailyLimitExceeded:    false,
			testutil.ReasonForbidden:             false,
		}
		for reason, w := range want {
			err := mockDriveErr(t, reason)
			if got := isHTTP429Error(err); got != w {
				t.Errorf("%s: isHTTP429Error=%v, want %v (err: %v)", reason, got, w, err)
			}
		}
	})

	t.Run("single_error_opens_breaker", func(t *testing.T) {
		err := mockDriveErr(t, testutil.ReasonStorageQuotaExceeded)
		cb := NewCircuitBreakerWithConfig(CircuitBreakerConfig{BackoffLadder: []int{60}, TickInterval: time.Hour})
		defer cb.Close()
		cb.OnTransferError(err)
		st := cb.GetStatus()
		t.Logf("storageQuotaExceeded -> breaker %s, reason %q", st.State, st.Reason)
		if cb.State() != CircuitOpen {
			t.Fatalf("breaker state = %s, want OPEN after ONE storageQuotaExceeded", cb.State())
		}
		if !strings.Contains(st.Reason, "429") {
			t.Fatalf("breaker reason %q should be the rate-limit (429) reason", st.Reason)
		}

		// dailyLimitExceeded does not open it (counted neither as 429 nor network).
		daily := NewCircuitBreakerWithConfig(CircuitBreakerConfig{BackoffLadder: []int{60}, TickInterval: time.Hour})
		defer daily.Close()
		for i := 0; i < 10; i++ {
			daily.OnTransferError(mockDriveErr(t, testutil.ReasonDailyLimitExceeded))
		}
		if daily.State() != CircuitClosed {
			t.Fatalf("dailyLimitExceeded x10: breaker %s, want CLOSED", daily.State())
		}
	})

	t.Run("engine_job_parks_instead_of_halting", func(t *testing.T) {
		const workers = 2
		base := t.TempDir()
		tree := buildLocalTree(t, base, "job", 20, 2, 1)
		g, m := newMockDriveSource(t, false)
		m.SetStorageQuota(1, 1, true) // full: every upload -> 403 storageQuotaExceeded

		opened := make(chan CircuitBreakerEvent, 8)
		cb := NewCircuitBreakerWithConfig(CircuitBreakerConfig{
			BackoffLadder: []int{60}, TickInterval: time.Hour, // stays OPEN for the whole test
			OnEvent: func(ev CircuitBreakerEvent) {
				if ev.State == CircuitOpen.String() {
					select {
					case opened <- ev:
					default:
					}
				}
			},
		})
		defer cb.Close()

		finished := make(chan TransferFinishEvent, 1)
		engine := NewTransferEngine(nil, func(event string, data interface{}) {
			if event == "nc:finished" {
				if fe, ok := data.(TransferFinishEvent); ok {
					finished <- fe
				}
			}
		})
		engine.SetCircuitBreaker(cb)
		engine.StartTransfer(context.Background(), OpCopy, NewLocalFileSource(), []string{tree.Root}, g, "/", ConflictOverwrite, workers, 0)

		select {
		case ev := <-opened:
			t.Logf("breaker opened: %q", ev.Reason)
		case <-time.After(10 * time.Second):
			engine.CancelAllJobs()
			t.Fatal("breaker did not open on storageQuotaExceeded")
		}

		// The job neither fails nor finishes: workers park in BeforeTransfer.
		// Wait until the attempt counter is stable, then check it stays put.
		var attempts int64
		deadline := time.Now().Add(5 * time.Second)
		for {
			a := m.Calls(simulation.EndpointUploadCreate)
			time.Sleep(150 * time.Millisecond)
			if a == m.Calls(simulation.EndpointUploadCreate) {
				attempts = a
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("upload attempts did not settle")
			}
		}
		if !engine.IsRunning() {
			t.Fatal("job ended; today it parks behind the OPEN breaker")
		}
		select {
		case fe := <-finished:
			t.Fatalf("job finished unexpectedly: %+v", fe)
		default:
		}
		t.Logf("upload attempts before parking: %d (workers=%d, files=20)", attempts, workers)
		if attempts < 1 || attempts > workers {
			t.Fatalf("upload attempts = %d, want 1..%d (in-flight tasks only)", attempts, workers)
		}

		engine.CancelAllJobs()
		select {
		case fe := <-finished:
			if !fe.Stopped {
				t.Fatalf("cancelled job should report Stopped: %+v", fe)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("job did not stop after cancel")
		}
	})
}

// --------------------------------------------------------------------------
// F3: the upload tab (gdrive.UploadEngine folder cache) and NCommander
// (GDriveFileSource index) do not share state, so both can create a folder
// with the same name under the same parent.
// --------------------------------------------------------------------------

func TestChar_UploadAndNCCreateDuplicateFolders(t *testing.T) {
	ctx := context.Background()

	t.Run("stale_authoritative_index_sequential", func(t *testing.T) {
		g, m := newMockDriveSource(t, false)
		// 1. NCommander shows My Drive: root index becomes authoritative (10 min).
		if _, err := g.List(ctx, "/"); err != nil {
			t.Fatal(err)
		}
		// 2. The upload tab creates "Shared" in My Drive.
		ue := gdrive.NewUploadEngine(g.Service(), nil, nil)
		if id := ue.EnsureDriveFolder("root", "Shared"); id == "" {
			t.Fatal("upload engine could not create folder")
		}
		// 3. NCommander copies into /Shared: the stale authoritative index says
		//    "absent", so it creates without asking Drive.
		m.ResetCounters()
		if err := g.CreateDirectory(ctx, "/Shared"); err != nil {
			t.Fatal(err)
		}
		got := len(m.FindChildren("root", "Shared"))
		t.Logf("folders named Shared: %d; NC HTTP calls for its ensure: %v", got, m.CallCounts())
		if got != 2 {
			t.Fatalf("folders named Shared = %d, want 2 (duplicate reproduced today)", got)
		}
		if m.Calls(simulation.EndpointFilesList) != 0 || m.Calls(simulation.EndpointFilesCreate) != 1 {
			t.Fatalf("NC should create blindly (0 list, 1 create), got %v", m.CallCounts())
		}
	})

	t.Run("concurrent_check_then_create", func(t *testing.T) {
		g, m := newMockDriveSource(t, false)
		ue := gdrive.NewUploadEngine(g.Service(), nil, nil)

		// Hold every folder create until both engines have issued theirs, i.e.
		// both finished their "does it exist?" lookups first. If the second
		// create never comes, release after 3 s and let the assertion fail.
		var mu sync.Mutex
		arrived := 0
		release := make(chan struct{})
		m.SetOnRequest(func(ep simulation.Endpoint, r *http.Request) {
			if ep != simulation.EndpointFilesCreate {
				return
			}
			mu.Lock()
			arrived++
			if arrived == 2 {
				close(release)
			}
			mu.Unlock()
			select {
			case <-release:
			case <-time.After(3 * time.Second):
			case <-r.Context().Done():
			}
		})

		var wg sync.WaitGroup
		var ncErr error
		var ueID string
		wg.Add(2)
		go func() { defer wg.Done(); ueID = ue.EnsureDriveFolder("root", "Shared2") }()
		go func() { defer wg.Done(); ncErr = g.CreateDirectory(ctx, "/Shared2") }()
		wg.Wait()
		if ncErr != nil || ueID == "" {
			t.Fatalf("ncErr=%v ueID=%q", ncErr, ueID)
		}
		got := len(m.FindChildren("root", "Shared2"))
		t.Logf("folders named Shared2: %d; HTTP %v", got, m.CallCounts())
		if got != 2 {
			t.Fatalf("folders named Shared2 = %d, want 2 (duplicate reproduced today)", got)
		}
	})

	t.Run("nc_first_then_upload_tab_no_duplicate", func(t *testing.T) {
		// Opposite order: the upload engine looks the name up on Drive, so it
		// reuses the folder. The duplicate is order-dependent.
		g, m := newMockDriveSource(t, false)
		if err := g.CreateDirectory(ctx, "/Shared3"); err != nil {
			t.Fatal(err)
		}
		ue := gdrive.NewUploadEngine(g.Service(), nil, nil)
		if id := ue.EnsureDriveFolder("root", "Shared3"); id == "" {
			t.Fatal("upload engine failed")
		}
		if got := len(m.FindChildren("root", "Shared3")); got != 1 {
			t.Fatalf("folders named Shared3 = %d, want 1", got)
		}
	})
}
