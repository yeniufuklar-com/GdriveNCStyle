package gdrive_test

// WP3 (plan §4): adaptive concurrency (AIMD) in the upload tab (UploadEngine)
// and the download tab (SyncEngine). The mock Drive models Google's write rate
// limit as a server-side concurrency cap (SetConcurrencyLimit): above the cap
// requests get 429 rateLimitExceeded.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/test/simulation"

	"google.golang.org/api/drive/v3"
)

// testAIMDTuning shortens the production constants (K=20, 30 s hold) to fit a
// sub-second run; the algorithm is unchanged.
var testAIMDTuning = gdrive.AIMDTuning{IncreaseAfter: 4, IncreaseHold: 100 * time.Millisecond}

// limitRecorder collects the concurrency fields of progress events.
type limitRecorder struct {
	mu     sync.Mutex
	limits []int
	modes  map[string]int
	keys   int // payloads that carried any concurrency_* key
	inner  func(string, interface{})
	event  string
}

func newLimitRecorder(event string, inner func(string, interface{})) *limitRecorder {
	return &limitRecorder{modes: map[string]int{}, inner: inner, event: event}
}

func (r *limitRecorder) emit(event string, data interface{}) {
	if event == r.event {
		if m, ok := data.(map[string]interface{}); ok {
			r.mu.Lock()
			_, hasMode := m["concurrency_mode"]
			_, hasLimit := m["concurrency_limit"]
			_, hasMax := m["concurrency_max"]
			if hasMode || hasLimit || hasMax {
				r.keys++
			}
			if mode, ok := m["concurrency_mode"].(string); ok {
				r.modes[mode]++
			}
			if l, ok := m["concurrency_limit"].(int); ok {
				r.limits = append(r.limits, l)
			}
			r.mu.Unlock()
		}
	}
	if r.inner != nil {
		r.inner(event, data)
	}
}

func (r *limitRecorder) snapshot() (limits []int, modes map[string]int, keys int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	modes = map[string]int{}
	for k, v := range r.modes {
		modes[k] = v
	}
	return append([]int(nil), r.limits...), modes, r.keys
}

// rateLimitedMock returns a mock Drive whose ep admits at most capN requests
// at once (latency per request), and a service with the production
// BackoffTransport (throttle bound) without request pacing.
func rateLimitedMock(t *testing.T, ep simulation.Endpoint, capN int, latency time.Duration, withBackoff bool) (*simulation.MockDriveServer, func() *drive.Service) {
	t.Helper()
	m := simulation.NewMockDriveServer(nil)
	t.Cleanup(m.Close)
	m.SetLatency(ep, latency)
	m.SetConcurrencyLimit(simulation.ConcurrencyLimit{MaxConcurrent: capN, Endpoints: []simulation.Endpoint{ep}})
	return m, func() *drive.Service {
		ctx := context.Background()
		if !withBackoff {
			srv, err := m.DriveService(ctx)
			if err != nil {
				t.Fatal(err)
			}
			return srv
		}
		tr := m.BackoffTransport(nil)
		tr.MinInterval = 0
		srv, err := m.DriveServiceWithTransport(ctx, tr)
		if err != nil {
			t.Fatal(err)
		}
		return srv
	}
}

func writeFiles(t *testing.T, n int) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "up")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%03d.txt", i)), []byte("payload"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func checkLimits(t *testing.T, limits []int, max int) (minSeen int) {
	t.Helper()
	minSeen = max
	for _, l := range limits {
		if l < 1 || l > max {
			t.Fatalf("progress reported concurrency limit %d outside [1,%d]", l, max)
		}
		if l < minSeen {
			minSeen = l
		}
	}
	return minSeen
}

func TestUploadEngine_AutoConcurrency_AdaptsToServerLimit(t *testing.T) {
	const nFiles, workers, serverCap = 150, 12, 3
	dir := writeFiles(t, nFiles)
	m, service := rateLimitedMock(t, simulation.EndpointUploadCreate, serverCap, 20*time.Millisecond, true)
	srv := service()

	emit, ch := finishCatcher(t, "upload:finished")
	rec := newLimitRecorder("upload:progress", emit)
	ue := gdrive.NewUploadEngine(srv, nil, rec.emit)
	ue.SetConcurrencyMode("auto")
	ue.SetAIMDTuning(testAIMDTuning)
	ue.StartUpload(context.Background(), []string{dir}, "root", nil, "always_overwrite", workers, 0)
	fin, took := waitFinish(t, ch, 60*time.Second, ue.Stop)

	st := ue.ConcurrencyStats()
	lim := m.ConcurrencyLimitStats()
	limits, modes, _ := rec.snapshot()
	t.Logf("upload auto (cap %d, server %d): %v, uploaded %d, 429=%d, server peak %d, gate %+v, progress limits %d samples",
		workers, serverCap, took, m.Count()-m.FolderCount(), lim.RateLimited, lim.Peak, st, len(limits))

	if uploaded := m.Count() - m.FolderCount(); uploaded != nFiles {
		t.Fatalf("uploaded %d/%d (event %v)", uploaded, nFiles, fin)
	}
	if st.Max != workers {
		t.Fatalf("gate max %d, want the slider value %d", st.Max, workers)
	}
	if st.Decreases < 1 || st.MinLimit > workers/2 {
		t.Fatalf("the server's rate limit did not halve the concurrency: %+v", st)
	}
	if st.Increases < 1 {
		t.Fatalf("no additive increase after the hold: %+v", st)
	}
	if st.MinLimit < 1 || st.MaxLimit > workers {
		t.Fatalf("limit left [1,%d]: %+v", workers, st)
	}
	if lim.Peak > workers {
		t.Fatalf("server saw %d concurrent uploads > cap %d", lim.Peak, workers)
	}
	if modes["auto"] == 0 || len(limits) == 0 {
		t.Fatalf("upload:progress carries no auto concurrency fields (modes %v)", modes)
	}
	if checkLimits(t, limits, workers) >= workers {
		t.Fatalf("progress never showed a reduced limit: %v", limits)
	}
}

// fixed (default) mode: no gate, the progress payload is unchanged.
func TestUploadEngine_FixedConcurrency_Unchanged(t *testing.T) {
	const nFiles, workers = 30, 4
	dir := writeFiles(t, nFiles)
	m, service := rateLimitedMock(t, simulation.EndpointUploadCreate, 1000, 0, true)
	srv := service()
	emit, ch := finishCatcher(t, "upload:finished")
	rec := newLimitRecorder("upload:progress", emit)
	ue := gdrive.NewUploadEngine(srv, nil, rec.emit)
	if ue.ConcurrencyMode() != gdrive.ConcurrencyModeFixed {
		t.Fatalf("default mode %q, want fixed (§8-D1)", ue.ConcurrencyMode())
	}
	ue.SetConcurrencyMode("bogus")
	ue.StartUpload(context.Background(), []string{dir}, "root", nil, "always_overwrite", workers, 0)
	waitFinish(t, ch, 30*time.Second, ue.Stop)
	if uploaded := m.Count() - m.FolderCount(); uploaded != nFiles {
		t.Fatalf("uploaded %d/%d", uploaded, nFiles)
	}
	if _, _, keys := rec.snapshot(); keys != 0 {
		t.Fatalf("%d fixed-mode progress payloads carry concurrency fields", keys)
	}
	if st := ue.ConcurrencyStats(); st != (gdrive.ConcurrencyGateStats{}) {
		t.Fatalf("fixed mode created a gate: %+v", st)
	}
}

// Without an account throttle (plain client) the rate-limited task errors are
// the decrease signal.
func TestUploadEngine_AutoConcurrency_NoThrottle_UsesErrorSignal(t *testing.T) {
	const nFiles, workers, serverCap = 60, 8, 2
	dir := writeFiles(t, nFiles)
	m, service := rateLimitedMock(t, simulation.EndpointUploadCreate, serverCap, 15*time.Millisecond, false)
	srv := service()
	if gdrive.ThrottleForService(srv) != nil {
		t.Fatal("test setup: the plain service must not have a throttle")
	}
	emit, ch := finishCatcher(t, "upload:finished")
	ue := gdrive.NewUploadEngine(srv, nil, emit)
	ue.SetConcurrencyMode("auto")
	ue.SetAIMDTuning(gdrive.AIMDTuning{IncreaseAfter: 1000, IncreaseHold: time.Hour})
	ue.StartUpload(context.Background(), []string{dir}, "root", nil, "always_overwrite", workers, 0)
	waitFinish(t, ch, 30*time.Second, ue.Stop)
	st := ue.ConcurrencyStats()
	t.Logf("no throttle: 429=%d, gate %+v", m.ConcurrencyLimitStats().RateLimited, st)
	if st.Decreases < 1 || st.Limit >= workers {
		t.Fatalf("rate-limited task errors did not lower the limit: %+v", st)
	}
}

func TestSyncEngine_AutoConcurrency_AdaptsToServerLimit(t *testing.T) {
	const nFiles, workers, serverCap = 100, 8, 2
	m, service := rateLimitedMock(t, simulation.EndpointFilesDownload, serverCap, 20*time.Millisecond, true)
	for i := 0; i < nFiles; i++ {
		m.AddFile(&simulation.MockFile{
			ID: fmt.Sprintf("dl%03d", i), Name: fmt.Sprintf("d%03d.txt", i), MimeType: "text/plain",
			Parents: []string{"root"}, Content: []byte("payload"),
		})
	}
	srv := service()
	emit, ch := finishCatcher(t, "sync:finished")
	rec := newLimitRecorder("sync:progress", emit)
	se := gdrive.NewSyncEngine(srv, nil, rec.emit)
	se.SetConcurrencyMode("auto")
	se.SetAIMDTuning(testAIMDTuning)
	local := t.TempDir()
	se.StartSync(context.Background(), []gdrive.FolderTarget{{ID: "root"}}, local, workers, 0)
	fin, took := waitFinish(t, ch, 60*time.Second, se.Stop)

	st := se.ConcurrencyStats()
	lim := m.ConcurrencyLimitStats()
	limits, _, _ := rec.snapshot()
	t.Logf("download auto (cap %d, server %d): %v, 429=%d, gate %+v, event %v", workers, serverCap, took, lim.RateLimited, st, fin)
	got := 0
	_ = filepath.WalkDir(local, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			got++
		}
		return nil
	})
	if got != nFiles {
		t.Fatalf("downloaded %d/%d files", got, nFiles)
	}
	if st.Decreases < 1 || st.MinLimit > workers/2 || st.Max != workers {
		t.Fatalf("download concurrency did not adapt: %+v", st)
	}
	if len(limits) == 0 {
		t.Fatal("sync:progress carries no auto concurrency fields")
	}
	checkLimits(t, limits, workers)
}
