package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/cloudrelay"
	"gdrive_mirror_wails/pkg/ncommander"
)

func TestDirectRelaySyncLoop_MirrorsJobsAndStopsCleanly(t *testing.T) {
	now := time.Now().UTC()
	job := cloudrelay.RelayJobInfo{
		ID:             "remote-job-direct-1",
		ClientID:       "pc-test",
		ClientName:     "TestPC",
		OpType:         "copy",
		ConflictPolicy: "smart_skip",
		Status:         "RUNNING",
		TargetDir:      "/backup",
		TotalItems:     2,
		CompletedItems: 1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	var mu sync.Mutex
	sseConnected := make(chan struct{})
	var once sync.Once

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/events":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(cloudrelay.RelayEventsResponse{
				Events:  []cloudrelay.RelayEventInfo{},
				NextSeq: 5,
			})
		case "/api/v1/jobs":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jobs": []cloudrelay.RelayJobInfo{job},
			})
		case "/api/v1/jobs/remote-job-direct-1":
			w.Header().Set("Content-Type", "application/json")
			mu.Lock()
			j := job
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(cloudrelay.RelayJobDetailResponse{Job: j})
		case "/api/v1/events/stream":
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, ok := w.(http.Flusher)
			if !ok {
				http.Error(w, "no flusher", http.StatusInternalServerError)
				return
			}
			mu.Lock()
			job.Status = "COMPLETED"
			job.CompletedItems = 2
			mu.Unlock()
			ev := cloudrelay.RelayEventInfo{
				Seq:       6,
				JobID:     "remote-job-direct-1",
				EventType: "job.completed",
				CreatedAt: time.Now().UTC(),
			}
			raw, _ := json.Marshal(ev)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", string(raw))
			flusher.Flush()
			once.Do(func() { close(sseConnected) })
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dbPath := filepath.Join(t.TempDir(), "queue.db")
	app := NewApp()
	app.ncManager = ncommander.NewManager(nil, nil, nil)
	if err := app.ncManager.InitQueueDB(dbPath); err != nil {
		t.Fatalf("InitQueueDB: %v", err)
	}
	qdb := app.ncManager.GetQueueDB()
	defer qdb.Close()

	origEmit := runtimeEventsEmit
	defer func() { runtimeEventsEmit = origEmit }()
	var evMu sync.Mutex
	var emitted []string
	runtimeEventsEmit = func(_ context.Context, name string, _ ...interface{}) {
		evMu.Lock()
		emitted = append(emitted, name)
		evMu.Unlock()
	}

	cli, err := cloudrelay.NewRelayServerClient(cloudrelay.RelayServerOptions{
		EndpointURL: srv.URL,
		ClientID:    "pc-test",
		ClientName:  "TestPC",
	})
	if err != nil {
		t.Fatalf("NewRelayServerClient: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.runDirectRelaySyncLoop(ctx, cli)
	}()

	select {
	case <-sseConnected:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("timed out waiting for SSE event stream")
	}

	// Wait briefly for the client to process event seq=6 and update QueueDB.
	deadline := time.Now().Add(3 * time.Second)
	var mirrored []ncommander.RemoteRelayJobRecord
	for time.Now().Before(deadline) {
		mirrored, _ = qdb.ListRemoteRelayJobs()
		if len(mirrored) == 1 && mirrored[0].Status == "COMPLETED" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	if len(mirrored) != 1 || mirrored[0].RemoteJobID != "remote-job-direct-1" || mirrored[0].Status != "COMPLETED" {
		cancel()
		<-done
		t.Fatalf("expected mirrored COMPLETED job, got %+v", mirrored)
	}

	app.directRelayMu.Lock()
	connected := app.directRelayStatus.Connected
	lastSeq := app.directRelayStatus.LastSeq
	app.directRelayMu.Unlock()
	if !connected || lastSeq < 6 {
		cancel()
		<-done
		t.Fatalf("expected connected=true and lastSeq>=6, got connected=%v lastSeq=%d", connected, lastSeq)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("direct relay sync loop did not stop cleanly on cancel")
	}

	app.directRelayMu.Lock()
	connectedAfter := app.directRelayStatus.Connected
	app.directRelayMu.Unlock()
	if connectedAfter {
		t.Fatal("expected connected=false after loop stopped")
	}
}
