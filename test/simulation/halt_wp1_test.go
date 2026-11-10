//go:build simulation || test

package simulation

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/test/simulation/testutil"
)

// TestSimulation_StorageFull_StopsCleanly (plan WP1): every write to the
// chaos mock answers 403 storageQuotaExceeded. The upload engine must stop
// after the in-flight attempts instead of sending one doomed request (plus
// retries) per file, and report the reason.
func TestSimulation_StorageFull_StopsCleanly(t *testing.T) {
	const (
		nFiles  = 60
		workers = 4
	)
	chaos := NewChaosEngine(ChaosConfig{ForbiddenReason: testutil.ReasonStorageQuotaExceeded})
	m := NewMockDriveServer(chaos)
	defer m.Close()

	dir := filepath.Join(t.TempDir(), "payload")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < nFiles; i++ {
		sub := dir
		if i%2 == 1 {
			sub = filepath.Join(dir, "sub")
		}
		if err := os.WriteFile(filepath.Join(sub, fmt.Sprintf("f%02d.bin", i)), []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	srv, err := m.DriveServiceWithBackoff(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan map[string]interface{}, 1)
	engine := gdrive.NewUploadEngine(srv, nil, func(event string, data interface{}) {
		if event != "upload:finished" {
			return
		}
		b, _ := json.Marshal(data)
		var v map[string]interface{}
		_ = json.Unmarshal(b, &v)
		select {
		case finished <- v:
		default:
		}
	})

	start := time.Now()
	engine.StartUpload(context.Background(), []string{dir}, "root", nil, "always_overwrite", workers, 0)
	var fin map[string]interface{}
	select {
	case fin = <-finished:
	case <-time.After(20 * time.Second):
		engine.Stop()
		t.Fatal("upload did not stop on a full Drive")
	}
	took := time.Since(start)
	_, faults := chaos.Stats()
	t.Logf("Drive full (chaos): stopped in %v, rejected write requests=%d for %d files, event=%v", took, faults, nFiles, fin)

	if fin["halt_code"] != "storage_full" {
		t.Fatalf("halt_code = %v, want storage_full", fin["halt_code"])
	}
	if faults < 1 || faults > workers {
		t.Fatalf("rejected writes = %d, want 1..%d (in-flight only, no retries)", faults, workers)
	}
	if took > 5*time.Second {
		t.Fatalf("stop took %v", took)
	}
	if n := m.Count(); n != 0 { // nothing stored besides the implicit root
		t.Fatalf("mock holds %d items, want none (every write was rejected)", n)
	}
}
