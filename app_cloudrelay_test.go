package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/cloudrelay"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/ncommander"
)

func isolateCloudRelayConfig(t *testing.T, endpoint string) {
	t.Helper()
	restore := appdir.Override(t.TempDir())
	t.Cleanup(restore)
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.CloudRelay == nil {
		cfg.CloudRelay = config.DefaultCloudRelayConfig()
	}
	cfg.CloudRelay.Enabled = true
	cfg.CloudRelay.Provider = config.CloudRelayProviderRelayServer
	cfg.CloudRelay.EndpointURL = endpoint
	cfg.CloudRelay.ClientID = "pc-test"
	cfg.CloudRelay.ClientName = "Test PC"
	if err := config.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
}

func TestSupervisorTemporarySessionStaysOutOfConfig(t *testing.T) {
	isolateCloudRelayConfig(t, "https://relay.example.invalid:8443")
	app := &App{}

	if err := app.storeSupervisorToken("temporary-token", false); err != nil {
		t.Fatal(err)
	}
	if got := app.sessionSupervisorToken(); got != "temporary-token" {
		t.Fatalf("temporary token must live in memory, got %q", got)
	}
	onDisk, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if onDisk.CloudRelay.SupervisorToken != "" || onDisk.CloudRelay.SupervisorRemember {
		t.Fatalf("temporary token must not be persisted: token=%q remember=%v",
			onDisk.CloudRelay.SupervisorToken, onDisk.CloudRelay.SupervisorRemember)
	}
	uiCfg, err := app.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !uiCfg.CloudRelay.SupervisorActive || uiCfg.CloudRelay.SupervisorRemember {
		t.Fatalf("UI must see an active temporary session: active=%v remember=%v",
			uiCfg.CloudRelay.SupervisorActive, uiCfg.CloudRelay.SupervisorRemember)
	}
	cli, err := app.activeRelayServerClient()
	if err != nil {
		t.Fatal(err)
	}
	if !cli.HasSupervisorToken() {
		t.Fatal("in-memory supervisor token must be injected into relay clients")
	}

	if err := app.RelaySupervisorLogout(); err != nil {
		t.Fatal(err)
	}
	if got := app.sessionSupervisorToken(); got != "" {
		t.Fatalf("logout must clear the memory token, got %q", got)
	}
	afterLogout, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if afterLogout.CloudRelay.SupervisorToken != "" || afterLogout.CloudRelay.SupervisorRemember {
		t.Fatal("logout must leave no persisted supervisor token")
	}
}

func TestSupervisorRememberedSessionPersistsEncrypted(t *testing.T) {
	isolateCloudRelayConfig(t, "https://relay.example.invalid:8443")
	app := &App{}

	if err := app.storeSupervisorToken("remembered-token", true); err != nil {
		t.Fatal(err)
	}
	if got := app.sessionSupervisorToken(); got != "" {
		t.Fatalf("remembered sessions must come from config, memory token=%q", got)
	}
	onDisk, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	raw := onDisk.CloudRelay.SupervisorToken
	if raw == "" || !strings.HasPrefix(raw, config.EncryptedPrefix) {
		t.Fatalf("remembered token must be stored encrypted, got %q", raw)
	}
	if raw == "remembered-token" {
		t.Fatal("remembered token must not be stored in plaintext")
	}
	plain, err := onDisk.CloudRelay.DecryptSupervisorToken()
	if err != nil || plain != "remembered-token" {
		t.Fatalf("remembered token must decrypt back: plain=%q err=%v", plain, err)
	}
	if !onDisk.CloudRelay.SupervisorRemember {
		t.Fatal("remember flag must be stored")
	}
	uiCfg, err := app.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !uiCfg.CloudRelay.SupervisorActive || !uiCfg.CloudRelay.SupervisorRemember {
		t.Fatalf("UI must see a remembered session: active=%v remember=%v",
			uiCfg.CloudRelay.SupervisorActive, uiCfg.CloudRelay.SupervisorRemember)
	}
}

func TestRelaySupervisorStatusQueriesServerWithoutToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/supervisor/status" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"active":                   false,
			"password_version":         7,
			"admin_same_as_supervisor": true,
		})
	}))
	defer srv.Close()
	isolateCloudRelayConfig(t, srv.URL)

	status, err := (&App{}).RelaySupervisorStatus()
	if err != nil {
		t.Fatal(err)
	}
	if status == nil || status.Active {
		t.Fatalf("expected inactive live status, got %+v", status)
	}
	if !status.AdminSameAsSupervisor || status.PasswordVersion != 7 {
		t.Fatalf("live status must include admin_same/version: %+v", status)
	}
}

func TestRelayVerifyAdminPasswordWorksWithRelayCheckboxOff(t *testing.T) {
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/admin/verify" {
			http.NotFound(w, r)
			return
		}
		requests++
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in["admin_password"] != "AdminPass!1" {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_admin_password", "msg": "bad"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "admin_same_as_supervisor": false})
	}))
	defer srv.Close()
	isolateCloudRelayConfig(t, srv.URL)
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.CloudRelay.Enabled = false
	if err := config.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	app := &App{}
	if err := app.RelayVerifyAdminPassword("AdminPass!1"); err != nil {
		t.Fatalf("verify must work while the relay checkbox is off: %v", err)
	}
	if err := app.RelayVerifyAdminPassword("wrong-admin"); err == nil {
		t.Fatal("wrong admin password must be rejected")
	}
	if requests != 2 {
		t.Fatalf("expected two live verify requests, got %d", requests)
	}
}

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
