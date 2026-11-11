package ncommander

// v2.6.0 field report fixes:
//   - a job paused by the app's own daily soft limit carries the reason
//     daily_soft_limit, the last-24h usage and the configured limit (so the UI
//     can say "the app's limit", not "Google refused"), and neither its halt
//     log nor its end-of-job log calls it a permanent error ("kalıcı hata");
//   - a pause caused by a daily limit Google reported is a pause too (no
//     "kalıcı"), without the soft-limit numbers; a truly permanent halt
//     (auth) keeps the "kalıcı" wording;
//   - a file interrupted by the user's stop is not reported as completed and
//     is not logged as an ERROR / "aktarım hatası", while its accounting (error
//     list, FAILED queue item) and the move semantics (source kept) stay.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/test/simulation"
	"gdrive_mirror_wails/test/simulation/testutil"
)

type pauseLogLine struct{ Level, Msg string }

type loggedRun struct {
	Finish TransferFinishEvent
	Halted []map[string]interface{}
	Logs   []pauseLogLine
	JobID  string
	QDB    *QueueDB
}

func (r loggedRun) logsContaining(sub string) []pauseLogLine {
	var out []pauseLogLine
	for _, l := range r.Logs {
		if strings.Contains(l.Msg, sub) {
			out = append(out, l)
		}
	}
	return out
}

// runPauseLogJob runs one job with a logger and a queue DB attached. configure
// may adjust the engine before the start; during (optional) runs while the
// job is active, e.g. to stop it.
func runPauseLogJob(t *testing.T, op OperationType, src FileSource, items []string, tgt FileSource, targetDir string, workers int,
	configure func(*TransferEngine), during func(*TransferEngine)) loggedRun {
	t.Helper()
	qdb, err := NewQueueDB(filepath.Join(t.TempDir(), "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = qdb.Close() })
	var mu sync.Mutex
	run := loggedRun{QDB: qdb}
	done := make(chan TransferFinishEvent, 1)
	engine := NewTransferEngine(func(level, msg string) {
		mu.Lock()
		run.Logs = append(run.Logs, pauseLogLine{level, msg})
		mu.Unlock()
	}, func(event string, data interface{}) {
		switch event {
		case "nc:start":
			if m, ok := data.(map[string]interface{}); ok {
				mu.Lock()
				if id, _ := m["job_id"].(string); id != "" && run.JobID == "" {
					run.JobID = id
				}
				mu.Unlock()
			}
		case "nc:job_halted":
			v := jsonView(t, data)
			mu.Lock()
			run.Halted = append(run.Halted, v)
			mu.Unlock()
		case "nc:finished":
			select {
			case done <- data.(TransferFinishEvent):
			default:
			}
		}
	})
	engine.SetQueueDB(qdb)
	t.Cleanup(func() {
		if cb := engine.GetCircuitBreaker(); cb != nil {
			cb.Close()
		}
	})
	if configure != nil {
		configure(engine)
	}
	engine.StartTransfer(context.Background(), op, src, items, tgt, targetDir, ConflictOverwrite, workers, 0)
	if during != nil {
		during(engine)
	}
	select {
	case run.Finish = <-done:
	case <-time.After(20 * time.Second):
		engine.CancelAllJobs()
		t.Fatal("job did not finish")
	}
	mu.Lock()
	defer mu.Unlock()
	out := run
	out.Logs = append([]pauseLogLine(nil), run.Logs...)
	out.Halted = append([]map[string]interface{}(nil), run.Halted...)
	return out
}

func assertNoPermanentWording(t *testing.T, run loggedRun) {
	t.Helper()
	for _, l := range run.Logs {
		if strings.Contains(l.Msg, "kalıcı") {
			t.Errorf("a pause must not be logged as a permanent error: [%s] %s", l.Level, l.Msg)
		}
	}
}

func TestPauseLog_DailySoftLimit_IsAPauseWithUsage(t *testing.T) {
	const allowed = 4
	clk := testutil.NewFakeClock(time.Time{})
	tr := gdrive.NewDailyUploadTracker(nil, clk.Now)
	tr.SetSoftLimitBytes(allowed * wp4FileSize)
	tree := buildLocalTree(t, t.TempDir(), "job", 12, 2, 1)
	g, _ := newMockDriveSource(t, true)
	g.SetAccountInfo("acc_soft", "soft@example.com")

	run := runPauseLogJob(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, g, "/", 1,
		func(e *TransferEngine) { e.SetDailyUploadTracker(tr); e.now = clk.Now }, nil)

	if len(run.Halted) != 1 {
		t.Fatalf("want one nc:job_halted, got %v", run.Halted)
	}
	h := run.Halted[0]
	if h["code"] != "daily_limit" || h["reason"] != gdrive.ReasonDailySoftLimit || h["paused"] != true {
		t.Fatalf("soft-limit halt event = %v", h)
	}
	if used, _ := h["daily_used"].(float64); int64(used) != allowed*wp4FileSize {
		t.Fatalf("daily_used = %v, want %d", h["daily_used"], allowed*wp4FileSize)
	}
	if limit, _ := h["daily_limit"].(float64); int64(limit) != allowed*wp4FileSize {
		t.Fatalf("daily_limit = %v, want %d", h["daily_limit"], allowed*wp4FileSize)
	}
	f := run.Finish
	if f.Stopped || f.HaltCode != "daily_limit" || f.HaltReason != gdrive.ReasonDailySoftLimit || !f.HaltPaused ||
		f.HaltDailyUsed != allowed*wp4FileSize || f.HaltDailyLimit != allowed*wp4FileSize || f.HaltResumeAfter == "" {
		t.Fatalf("nc:finished must carry the soft-limit pause: %+v", f)
	}
	assertNoPermanentWording(t, run)
	final := run.logsContaining("işlemi duraklatıldı [daily_limit/daily_soft_limit]. (")
	if len(final) != 1 || final[0].Level != "WARNING" || !strings.Contains(final[0].Msg, "devam ettirilebilir") {
		t.Fatalf("end-of-job line must report a resumable pause, got %v (all: %v)", final, run.Logs)
	}
	if !strings.Contains(final[0].Msg, "(4 / ") {
		t.Fatalf("end-of-job line must count the %d completed files: %s", allowed, final[0].Msg)
	}
}

func TestPauseLog_GoogleDailyLimit_IsAPauseWithoutSoftLimitData(t *testing.T) {
	tree := buildLocalTree(t, t.TempDir(), "job", 6, 2, 1)
	g, m := newMockDriveSource(t, true)
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: testutil.ReasonDailyLimitExceeded})

	run := runPauseLogJob(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, g, "/", 1, nil, nil)
	if len(run.Halted) != 1 {
		t.Fatalf("want one nc:job_halted, got %v", run.Halted)
	}
	h := run.Halted[0]
	if h["code"] != "daily_limit" || h["reason"] == gdrive.ReasonDailySoftLimit || h["paused"] != true {
		t.Fatalf("Google daily-limit event = %v", h)
	}
	if _, ok := h["daily_used"]; ok {
		t.Fatalf("a limit Google reported has no soft-limit usage: %v", h)
	}
	if !run.Finish.HaltPaused || run.Finish.HaltReason == gdrive.ReasonDailySoftLimit || run.Finish.HaltDailyLimit != 0 {
		t.Fatalf("finish = %+v", run.Finish)
	}
	assertNoPermanentWording(t, run)
	if len(run.logsContaining("işlemi duraklatıldı [daily_limit/")) != 2 {
		t.Fatalf("want the halt line and the end-of-job line as pauses, logs: %v", run.Logs)
	}
}

func TestPauseLog_AuthInvalid_StaysPermanent(t *testing.T) {
	tree := buildLocalTree(t, t.TempDir(), "job", 4, 2, 1)
	g, m := newMockDriveSource(t, true)
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: testutil.ReasonAuthError})

	run := runPauseLogJob(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, g, "/", 1, nil, nil)
	if len(run.Halted) != 1 || run.Halted[0]["paused"] == true {
		t.Fatalf("auth halt must not be a pause: %v", run.Halted)
	}
	if run.Finish.HaltPaused || run.Finish.HaltCode != "auth_invalid" {
		t.Fatalf("finish = %+v", run.Finish)
	}
	if len(run.logsContaining("kalıcı bir hata nedeniyle durduruldu")) != 1 || len(run.logsContaining("kalıcı hata (auth_invalid) nedeniyle durdu")) != 1 {
		t.Fatalf("a permanent halt keeps its wording, logs: %v", run.Logs)
	}
	if len(run.logsContaining("duraklatıldı")) != 0 {
		t.Fatalf("a permanent halt is not a pause, logs: %v", run.Logs)
	}
}

// stopDuringUpload starts op on a single file whose upload blocks until the
// job is cancelled, presses "Durdur" (Stop) while it uploads and returns the
// run.
func stopDuringUpload(t *testing.T, op OperationType) (loggedRun, string, string) {
	t.Helper()
	base := t.TempDir()
	srcDir, tgtDir := filepath.Join(base, "src"), filepath.Join(base, "tgt")
	for _, d := range []string{srcDir, tgtDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(srcDir, "big_video.mp4")
	if err := os.WriteFile(file, []byte("payload that never completes"), 0o644); err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	tgt := &gatedUploadTargetSource{
		LocalFileSource: NewLocalFileSource(),
		gateSubstr:      "big_video.mp4",
		enteredGate:     entered,
		releaseGate:     make(chan struct{}), // never released: only the stop ends it
	}
	run := runPauseLogJob(t, op, NewLocalFileSource(), []string{file}, tgt, tgtDir, 1, nil, func(e *TransferEngine) {
		select {
		case <-entered:
		case <-time.After(10 * time.Second):
			t.Error("upload never started")
		}
		e.Stop()
	})
	return run, file, filepath.Join(tgtDir, "big_video.mp4")
}

func TestStopLog_InterruptedFileIsNotCompletedNorAnError(t *testing.T) {
	for _, op := range []OperationType{OpCopy, OpMove} {
		t.Run(string(op), func(t *testing.T) {
			run, srcFile, _ := stopDuringUpload(t, op)

			if !run.Finish.Stopped {
				t.Fatalf("finish must be stopped: %+v", run.Finish)
			}
			if run.Finish.Processed != 0 || run.Finish.Total != 1 {
				t.Fatalf("finish counts = %d / %d, want 0 / 1 (the file did not complete)", run.Finish.Processed, run.Finish.Total)
			}
			stopLines := run.logsContaining("işlemi durduruldu. (")
			if len(stopLines) != 1 || !strings.Contains(stopLines[0].Msg, "(0 / 1 işlem tamamlandı)") {
				t.Fatalf("stop line must say 0 / 1 completed, got %v (all: %v)", stopLines, run.Logs)
			}
			for _, l := range run.Logs {
				if l.Level == "ERROR" || strings.Contains(l.Msg, "aktarım hatası") {
					t.Errorf("a user stop must not be logged as an error: [%s] %s", l.Level, l.Msg)
				}
			}
			if len(run.logsContaining("durdurma isteğiyle yarıda kaldı")) != 1 {
				t.Fatalf("the interrupted file is reported once as a warning, logs: %v", run.Logs)
			}

			// Unchanged accounting: the interrupted file is in the error list and
			// a FAILED queue item (retry list), the job is CANCELLED.
			if len(run.Finish.Errors) != 1 || !strings.Contains(run.Finish.Errors[0], "big_video.mp4") {
				t.Fatalf("errors = %v, want the interrupted file", run.Finish.Errors)
			}
			failed, completed := itemCounts(t, run.QDB, run.JobID)
			if failed != 1 || completed != 0 {
				t.Fatalf("queue items FAILED=%d COMPLETED=%d, want 1 / 0", failed, completed)
			}
			if rec, err := run.QDB.GetJob(run.JobID); err != nil || rec.Status != "CANCELLED" {
				t.Fatalf("job record = %+v (%v), want CANCELLED", rec, err)
			}
			// Move: the source of an unfinished file is never deleted.
			if _, err := os.Stat(srcFile); err != nil {
				t.Fatalf("source of the interrupted %s must stay: %v", op, err)
			}
		})
	}
}
