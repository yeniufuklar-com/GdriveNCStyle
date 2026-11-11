package ncommander

// WP10: end-of-job observability log (Drive requests / rate limits / waits
// per account, auto-concurrency summary).

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation"
	"gdrive_mirror_wails/test/simulation/testutil"
)

// runLoggedJob runs a job like runEngineCopy but keeps every log line.
func runLoggedJob(t *testing.T, src FileSource, items []string, tgt FileSource, targetDir string, workers int, configure func(*TransferEngine)) []string {
	t.Helper()
	var mu sync.Mutex
	var logs []string
	done := make(chan struct{}, 1)
	e := NewTransferEngine(func(level, msg string) {
		mu.Lock()
		logs = append(logs, level+"|"+msg)
		mu.Unlock()
	}, func(event string, data interface{}) {
		if event == "nc:finished" {
			select {
			case done <- struct{}{}:
			default:
			}
		}
	})
	if configure != nil {
		configure(e)
	}
	e.StartTransfer(context.Background(), OpCopy, src, items, tgt, targetDir, ConflictOverwrite, workers, 0)
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		e.CancelAllJobs()
		t.Fatal("job did not finish")
	}
	// The summary is logged when executeTransferJob returns, which can be a
	// moment after nc:finished is emitted by the queue loop.
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	return append([]string(nil), logs...)
}

func summaryLines(logs []string) (acct, conc []string) {
	for _, l := range logs {
		if !strings.HasPrefix(l, "INFO|") {
			continue
		}
		switch {
		case strings.Contains(l, "Drive istekleri:"):
			acct = append(acct, l)
		case strings.Contains(l, "otomatik eşzamanlılık özeti"):
			conc = append(conc, l)
		}
	}
	return
}

func TestJobStats_LogsPerAccountSummary(t *testing.T) {
	tree := buildLocalTree(t, t.TempDir(), "src", 6, 2, 1)
	tgt, m := newMockDriveSource(t, true)
	logs := runLoggedJob(t, NewLocalFileSource(), []string{tree.Root}, tgt, "/", 2, nil)
	acct, conc := summaryLines(logs)
	if len(acct) != 1 {
		t.Fatalf("want exactly one account summary line, got %v\nall logs: %v", acct, logs)
	}
	if strings.Contains(acct[0], "Drive istekleri: 0 ") {
		t.Fatalf("summary reports no requests although the job uploaded files: %s (mock calls %d)", acct[0], m.Calls(simulation.EndpointUploadCreate))
	}
	if len(conc) != 0 {
		t.Fatalf("fixed mode must not log a concurrency summary: %v", conc)
	}
	t.Logf("sample: %s", acct[0])
}

func TestJobStats_AutoModeAddsConcurrencySummary(t *testing.T) {
	tree := buildLocalTree(t, t.TempDir(), "src", 8, 1, 1)
	tgt, _ := newMockDriveSource(t, true)
	logs := runLoggedJob(t, NewLocalFileSource(), []string{tree.Root}, tgt, "/", 4, func(e *TransferEngine) {
		e.SetConcurrencyMode("auto")
	})
	acct, conc := summaryLines(logs)
	if len(acct) != 1 || len(conc) != 1 {
		t.Fatalf("want 1 account + 1 concurrency line, got %v / %v", acct, conc)
	}
	for _, want := range []string{"başlangıç", "son", "en düşük", "azalış", "artış"} {
		if !strings.Contains(conc[0], want) {
			t.Fatalf("concurrency summary lacks %q: %s", want, conc[0])
		}
	}
	t.Logf("sample: %s", conc[0])
}

func TestJobStats_LoggedOnHalt(t *testing.T) {
	tree := buildLocalTree(t, t.TempDir(), "src", 5, 1, 1)
	tgt, m := newMockDriveSource(t, true)
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: testutil.ReasonStorageQuotaExceeded})
	logs := runLoggedJob(t, NewLocalFileSource(), []string{tree.Root}, tgt, "/", 2, nil)
	if acct, _ := summaryLines(logs); len(acct) != 1 {
		t.Fatalf("a halted job must still log its summary, got %v", acct)
	}
}

func TestJobStats_LocalToLocalStaysSilent(t *testing.T) {
	tree := buildLocalTree(t, t.TempDir(), "src", 3, 1, 1)
	logs := runLoggedJob(t, NewLocalFileSource(), []string{tree.Root}, NewLocalFileSource(), t.TempDir(), 2, nil)
	if acct, conc := summaryLines(logs); len(acct)+len(conc) != 0 {
		t.Fatalf("no Google account touched, nothing may be logged: %v %v", acct, conc)
	}
}

func TestJobStats_RateLimitedRunCountsRateLimits(t *testing.T) {
	tree := buildLocalTree(t, t.TempDir(), "src", 4, 1, 1)
	tgt, m := newMockDriveSource(t, true)
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: testutil.ReasonRateLimitExceeded429, Times: 2, RetryAfter: "1"})
	logs := runLoggedJob(t, NewLocalFileSource(), []string{tree.Root}, tgt, "/", 1, nil)
	acct, _ := summaryLines(logs)
	if len(acct) != 1 || strings.Contains(acct[0], "hız sınırı: 0 ") {
		t.Fatalf("rate limits must be counted: %v", acct)
	}
	t.Logf("sample: %s", acct[0])
}
