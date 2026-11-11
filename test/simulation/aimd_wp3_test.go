//go:build simulation || test

package simulation

// WP3 (plan §4) acceptance measurement: an NCommander copy (local -> mock
// Drive) under a simulated Google write rate limit, run three ways:
//
//	fixed 16 workers | auto (cap 16) | fixed 4 workers
//
// The mock serves at most serverCap uploads at once (latency each) and answers
// 429 rateLimitExceeded above that (SetConcurrencyLimit). The production
// BackoffTransport + account throttle sit in between (only the per-transport
// pacing is off, so the server limit is the only bottleneck).
//
// Acceptance (plan WP3): auto gets clearly fewer 429s than fixed 16, and a
// clearly higher throughput (shorter run) than fixed 4.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/pkg/ncommander"
)

const (
	wp3Files     = 400
	wp3ServerCap = 8
	wp3Latency   = 40 * time.Millisecond
)

// wp3Tuning keeps K = 20 (production) and scales the 30 s hold down with the
// run: 1 s ≈ 25 request latencies here (30 s ≈ 30-60 latencies of a real
// Drive upload request).
var wp3Tuning = gdrive.AIMDTuning{IncreaseAfter: gdrive.DefaultAIMDIncreaseAfter, IncreaseHold: time.Second}

type wp3Result struct {
	name      string
	workers   int
	auto      bool
	took      time.Duration
	completed int
	failed    int
	rateLim   int64
	peak      int64
	pauses    int64
	gate      gdrive.ConcurrencyGateStats
}

func wp3Source(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "src")
	for d := 0; d < 8; d++ {
		dir := filepath.Join(root, fmt.Sprintf("d%02d", d))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < wp3Files; i++ {
		p := filepath.Join(root, fmt.Sprintf("d%02d", i%8), fmt.Sprintf("f%04d.bin", i))
		if err := os.WriteFile(p, []byte(fmt.Sprintf("payload-%04d", i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func wp3Run(t *testing.T, name, src string, workers int, auto bool) wp3Result {
	t.Helper()
	m := NewMockDriveServer(nil)
	defer m.Close()
	m.SetLatency(EndpointUploadCreate, wp3Latency)
	m.SetConcurrencyLimit(ConcurrencyLimit{MaxConcurrent: wp3ServerCap, Endpoints: []Endpoint{EndpointUploadCreate}})
	tr := m.BackoffTransport(nil)
	tr.MinInterval = 0
	srv, err := m.DriveServiceWithTransport(context.Background(), tr)
	if err != nil {
		t.Fatal(err)
	}
	tgt := ncommander.NewGDriveFileSource(srv)

	done := make(chan ncommander.TransferFinishEvent, 1)
	e := ncommander.NewTransferEngine(nil, func(event string, data interface{}) {
		if event == "nc:finished" {
			if fe, ok := data.(ncommander.TransferFinishEvent); ok {
				select {
				case done <- fe:
				default:
				}
			}
		}
	})
	if auto {
		e.SetConcurrencyMode(gdrive.ConcurrencyModeAuto)
		e.SetAIMDTuning(wp3Tuning)
	}
	start := time.Now()
	e.StartTransfer(context.Background(), ncommander.OpCopy, ncommander.NewLocalFileSource(), []string{src}, tgt, "/", ncommander.ConflictOverwrite, workers, 0)
	var fe ncommander.TransferFinishEvent
	select {
	case fe = <-done:
	case <-time.After(3 * time.Minute):
		e.CancelAllJobs()
		t.Fatalf("%s: did not finish", name)
	}
	r := wp3Result{name: name, workers: workers, auto: auto, took: time.Since(start), failed: len(fe.Errors)}
	r.completed = m.Count() - m.FolderCount()
	lim := m.ConcurrencyLimitStats()
	r.rateLim, r.peak = lim.RateLimited, lim.Peak
	r.pauses = m.Throttle().Stats().Pauses
	r.gate = e.ConcurrencyStats()
	return r
}

func TestSimulation_WP3_AIMD_Measurement(t *testing.T) {
	src := wp3Source(t)
	runs := []wp3Result{
		wp3Run(t, "sabit 16", src, 16, false),
		wp3Run(t, "otomatik (üst 16)", src, 16, true),
		wp3Run(t, "sabit 4", src, 4, false),
	}
	t.Logf("WP3 ölçüm: %d dosya, sunucu sınırı %d eşzamanlı yükleme, %v gecikme, AIMD K=%d, artış yasağı %v",
		wp3Files, wp3ServerCap, wp3Latency, wp3Tuning.IncreaseAfter, wp3Tuning.IncreaseHold)
	t.Logf("%-20s %8s %8s %10s %8s %6s %7s  %s", "kip", "süre", "429", "tamamlanan", "hata", "tepe", "duraklama", "kapı")
	for _, r := range runs {
		gate := "-"
		if r.auto {
			gate = fmt.Sprintf("L=%d min=%d max=%d azalış=%d artış=%d", r.gate.Limit, r.gate.MinLimit, r.gate.MaxLimit, r.gate.Decreases, r.gate.Increases)
		}
		t.Logf("%-20s %8v %8d %10d %8d %6d %7d  %s", r.name, r.took.Round(10*time.Millisecond), r.rateLim, r.completed, r.failed, r.peak, r.pauses, gate)
	}
	fixed16, auto, fixed4 := runs[0], runs[1], runs[2]
	for _, r := range runs {
		if r.completed != wp3Files || r.failed != 0 {
			t.Fatalf("%s: completed %d/%d, %d errors", r.name, r.completed, wp3Files, r.failed)
		}
	}
	if fixed4.rateLim != 0 {
		t.Fatalf("fixed 4 is below the server cap %d and must see no 429 (got %d)", wp3ServerCap, fixed4.rateLim)
	}
	if auto.rateLim*2 > fixed16.rateLim {
		t.Fatalf("auto 429s %d not clearly below fixed 16 (%d)", auto.rateLim, fixed16.rateLim)
	}
	if auto.took >= fixed4.took {
		t.Fatalf("auto (%v) not faster than fixed 4 (%v)", auto.took, fixed4.took)
	}
	if auto.gate.MinLimit < 1 || auto.gate.MaxLimit > 16 || auto.gate.Decreases < 1 {
		t.Fatalf("auto gate %+v", auto.gate)
	}
}
