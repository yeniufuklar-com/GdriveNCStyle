package shareservice

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/cloudrelay"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/ncommander"
)

func TestRelaySyncWorker_DeltaSyncAndSupervisorInvalidation(t *testing.T) {
	var invalidated atomic.Bool

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/events", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Supervisor-Token") != "" && invalidated.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "supervisor_token_invalid", "msg": "rotated"})
			return
		}
		_ = json.NewEncoder(w).Encode(cloudrelay.RelayEventsResponse{
			Events: []cloudrelay.RelayEventInfo{
				{Seq: 5, JobID: "rj-1", ClientID: "pc-1", EventType: "job.completed", PayloadJSON: "{}"},
			},
			NextSeq: 5,
		})
	})
	mux.HandleFunc("GET /api/v1/jobs", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jobs": []cloudrelay.RelayJobInfo{
				{ID: "rj-1", ClientID: "pc-1", ClientName: "Home", OpType: "copy", Status: "COMPLETED", TotalItems: 1, CompletedItems: 1},
			},
		})
	})
	mux.HandleFunc("GET /api/v1/jobs/rj-1", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(cloudrelay.RelayJobDetailResponse{
			Job: cloudrelay.RelayJobInfo{
				ID: "rj-1", ClientID: "pc-1", ClientName: "Home", OpType: "copy", Status: "COMPLETED", TotalItems: 1, CompletedItems: 1,
			},
		})
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()

	db, err := ncommander.NewQueueDB(filepath.Join(t.TempDir(), "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	w := NewRelaySyncWorker(t.TempDir(), db, config.CloudRelayConfig{
		Enabled:         true,
		Provider:        config.CloudRelayProviderRelayServer,
		EndpointURL:     ts.URL,
		ClientID:        "pc-1",
		ClientName:      "Home",
		SupervisorToken: "old-tok",
	}, nil, nil, nil)

	// Normal delta sync populates queue.db and advances cursor.
	w.mu.Lock()
	cli, err := w.buildClientLocked()
	w.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := w.syncDelta(context.Background(), cli); err != nil {
		t.Fatalf("syncDelta failed: %v", err)
	}
	jobs, err := w.ListJobs()
	if err != nil || len(jobs) != 1 || jobs[0].RemoteJobID != "rj-1" || jobs[0].Status != "COMPLETED" {
		t.Fatalf("unexpected mirrored jobs: %+v err=%v", jobs, err)
	}
	cur, _ := db.GetRelayCursor()
	if cur != 5 {
		t.Fatalf("expected cursor 5, got %d", cur)
	}

	// Simulate password rotation on server -> worker clears supervisor token and falls back cleanly.
	invalidated.Store(true)
	if err := w.syncDelta(context.Background(), cli); err != nil {
		t.Fatalf("expected graceful fallback after supervisor invalidation, got %v", err)
	}
	st := w.Status()
	if !st.SupervisorErr {
		t.Fatalf("expected SupervisorErr=true after invalidation, got %+v", st)
	}
	if cli.HasSupervisorToken() {
		t.Fatal("expected invalid supervisor token to be dropped from client")
	}
	_ = time.Second
}
