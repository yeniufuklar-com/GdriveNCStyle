package cloudrelay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRelayServerClient_LifecycleSupervisorAndSSE(t *testing.T) {
	var ver atomic.Int64
	ver.Store(1)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok": true, "version": "3.10.02", "rclone_ok": true, "rclone_version": "v1.69",
		})
	})
	mux.HandleFunc("POST /api/v1/jobs", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Client-ID") != "pc-1" {
			http.Error(w, "missing client id", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(RelayJobInfo{
			ID: "job-1", ClientID: "pc-1", ClientName: "Office", OpType: "copy", Status: "SCANNING",
		})
	})
	mux.HandleFunc("POST /api/v1/supervisor/auth", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in["password"] != "good-pass" {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_password", "msg": "bad"})
			return
		}
		_ = json.NewEncoder(w).Encode(RelaySupervisorAuthResponse{
			OK: true, SupervisorToken: "tok-v1", PasswordVersion: ver.Load(),
		})
	})
	mux.HandleFunc("POST /api/v1/supervisor/password", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Supervisor-Token") != "tok-v1" {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "supervisor_token_invalid", "msg": "old"})
			return
		}
		ver.Store(2)
		_ = json.NewEncoder(w).Encode(RelaySupervisorAuthResponse{
			OK: true, SupervisorToken: "tok-v2", PasswordVersion: 2,
		})
	})
	mux.HandleFunc("GET /api/v1/supervisor/status", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(RelaySupervisorStatusResponse{
			Active: true, PasswordVersion: 2, AdminSameAsSupervisor: true,
		})
	})
	mux.HandleFunc("POST /api/v1/admin/verify", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in["admin_password"] != "admin-pass" {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_admin_password", "msg": "bad"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "admin_same_as_supervisor": false})
	})
	mux.HandleFunc("GET /api/v1/jobs", func(w http.ResponseWriter, r *http.Request) {
		if tok := r.Header.Get("X-Supervisor-Token"); tok == "tok-v1" && ver.Load() == 2 {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "supervisor_token_invalid", "msg": "rotated"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jobs": []RelayJobInfo{{ID: "job-1", ClientID: "pc-1", Status: "RUNNING"}},
		})
	})
	mux.HandleFunc("GET /api/v1/events/stream", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		ev := RelayEventInfo{Seq: 7, JobID: "job-1", ClientID: "pc-1", EventType: "job.completed", PayloadJSON: "{}"}
		b, _ := json.Marshal(ev)
		_, _ = fmt.Fprintf(w, "id: 7\nevent: job.completed\ndata: %s\n\n", string(b))
		flusher.Flush()
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()

	cli, err := NewRelayServerClient(RelayServerOptions{
		EndpointURL: ts.URL,
		ClientID:    "pc-1",
		ClientName:  "Office",
	})
	if err != nil {
		t.Fatal(err)
	}

	hc, err := cli.HealthCheck(context.Background())
	if err != nil || !hc.OK || !strings.Contains(hc.Version, "rclone") {
		t.Fatalf("unexpected healthcheck: %+v err=%v", hc, err)
	}

	created, err := cli.CreateJob(context.Background(), RelayCreateJobRequest{
		OpType: "copy", ScanMode: "server_scan",
		Roots: []RelaySubmitItem{{Path: "pub", IsDir: true}},
		Credentials: RelayCredentialEnvelope{
			Src: RemoteSpec{Type: "ftp"}, Dst: RemoteSpec{Type: "drive"},
		},
	})
	if err != nil || created.ID != "job-1" {
		t.Fatalf("CreateJob failed: %+v err=%v", created, err)
	}

	auth, err := cli.SupervisorAuth(context.Background(), "good-pass")
	if err != nil || auth.SupervisorToken != "tok-v1" {
		t.Fatalf("SupervisorAuth failed: %+v err=%v", auth, err)
	}
	status, err := cli.SupervisorStatus(context.Background())
	if err != nil || !status.Active || !status.AdminSameAsSupervisor {
		t.Fatalf("SupervisorStatus failed: %+v err=%v", status, err)
	}
	if err := cli.VerifyAdminPassword(context.Background(), "admin-pass"); err != nil {
		t.Fatalf("VerifyAdminPassword failed: %v", err)
	}
	if err := cli.VerifyAdminPassword(context.Background(), "wrong-admin"); err == nil {
		t.Fatal("VerifyAdminPassword must surface invalid_admin_password")
	}

	// Rotate password -> old token rejected with ErrSupervisorTokenInvalid.
	changed, err := cli.SupervisorChangePassword(context.Background(), "admin-pass", "new-strong-pass", true)
	if err != nil || changed.SupervisorToken != "tok-v2" {
		t.Fatalf("SupervisorChangePassword failed: %+v err=%v", changed, err)
	}
	cli.SetSupervisorToken("tok-v1")
	if _, err := cli.ListJobs(context.Background(), true, "", ""); !errors.Is(err, ErrSupervisorTokenInvalid) {
		t.Fatalf("expected ErrSupervisorTokenInvalid for rotated token, got %v", err)
	}

	// SSE stream parses event cleanly.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var gotSeq int64
	_ = cli.StreamEvents(ctx, 0, false, func(ev RelayEventInfo) {
		gotSeq = ev.Seq
	})
	if gotSeq != 7 {
		t.Fatalf("expected SSE seq 7, got %d", gotSeq)
	}
}
