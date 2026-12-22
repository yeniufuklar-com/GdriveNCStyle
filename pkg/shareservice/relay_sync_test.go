package shareservice

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	netmail "net/mail"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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

// fakeRelay serves a fixed event list plus the job endpoints syncDelta needs.
func fakeRelay(t *testing.T, events []cloudrelay.RelayEventInfo, onGetJob func(r *http.Request, id string)) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/events", func(w http.ResponseWriter, r *http.Request) {
		since, _ := strconv.ParseInt(r.URL.Query().Get("since_seq"), 10, 64)
		out := cloudrelay.RelayEventsResponse{NextSeq: since}
		for _, ev := range events {
			if ev.Seq > since {
				out.Events = append(out.Events, ev)
				out.NextSeq = ev.Seq
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("GET /api/v1/events/stream", func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	mux.HandleFunc("GET /api/v1/jobs", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"jobs": []cloudrelay.RelayJobInfo{}})
	})
	mux.HandleFunc("GET /api/v1/jobs/{id}", func(w http.ResponseWriter, r *http.Request) {
		if onGetJob != nil {
			onGetJob(r, r.PathValue("id"))
		}
		_ = json.NewEncoder(w).Encode(cloudrelay.RelayJobDetailResponse{
			Job: cloudrelay.RelayJobInfo{ID: r.PathValue("id"), ClientID: "pc-1", OpType: "copy", Status: "COMPLETED"},
		})
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func outcomeEvents(n int, createdAt time.Time, types ...string) []cloudrelay.RelayEventInfo {
	out := make([]cloudrelay.RelayEventInfo, n)
	for i := range out {
		out[i] = cloudrelay.RelayEventInfo{
			Seq: int64(i + 1), JobID: fmt.Sprintf("rj-%d", i+1),
			EventType: types[i%len(types)], PayloadJSON: "{}", CreatedAt: createdAt,
		}
	}
	return out
}

func mailConfig(t *testing.T, smtp *fakeSMTPServer) config.ShareServiceConfig {
	t.Helper()
	host, portStr, _ := net.SplitHostPort(smtp.ln.Addr().String())
	cfg := *config.DefaultShareServiceConfig()
	cfg.MailEnabled = true
	cfg.SMTPHost = host
	cfg.SMTPPort, _ = strconv.Atoi(portStr)
	cfg.SMTPSecurity = "none"
	cfg.MailFrom = "sender@example.com"
	cfg.MailRecipients = "admin@example.com"
	return cfg
}

func newMailWorker(t *testing.T, url string, alerts *AlertDispatcher, window time.Duration) (*RelaySyncWorker, *ncommander.QueueDB) {
	t.Helper()
	db, err := ncommander.NewQueueDB(filepath.Join(t.TempDir(), "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	logger := NewServiceLogger(t.TempDir(), "info", 30, 10)
	w := NewRelaySyncWorker(t.TempDir(), db, config.CloudRelayConfig{
		Enabled: true, Provider: config.CloudRelayProviderRelayServer, EndpointURL: url, ClientID: "pc-1",
	}, logger, alerts, nil)
	w.mailWindow = window
	t.Cleanup(w.Stop)
	return w, db
}

func waitFor(t *testing.T, what string, timeout time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func cursorAt(db *ncommander.QueueDB, seq int64) func() bool {
	return func() bool { cur, _ := db.GetRelayCursor(); return cur == seq }
}

func (s *fakeSMTPServer) received() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.messages...)
}

// decodedMail returns the decoded subject and plain-text body of a received message.
func decodedMail(t *testing.T, raw string) (string, string) {
	t.Helper()
	msg, err := netmail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(msg.Body)
	if err != nil {
		t.Fatal(err)
	}
	// First base64 block of the multipart/alternative body is the plain text.
	_, part, _ := bytes.Cut(bytes.ReplaceAll(body, []byte("\r\n"), []byte("\n")), []byte("base64\n\n"))
	part, _, _ = bytes.Cut(part, []byte("\n--"))
	text, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(string(part), "\n", ""))
	if err != nil {
		t.Fatal(err)
	}
	return subject, string(text)
}

func TestRelayOutcomesCoalescedIntoOneMail(t *testing.T) {
	smtp := startFakeSMTP(t)
	alerts := NewAlertDispatcher(mailConfig(t, smtp), nil, nil, filepath.Join(t.TempDir(), "s.json"))
	ts := fakeRelay(t, outcomeEvents(50, time.Now(), "job.completed", "job.completed", "job.failed", "job.paused_quota", "job.completed"), nil)
	w, db := newMailWorker(t, ts.URL, alerts, time.Second)

	w.Start(context.Background())
	waitFor(t, "cursor 50", 5*time.Second, cursorAt(db, 50))
	if n := len(smtp.received()); n != 0 {
		t.Fatalf("sync waited for mail: %d already sent", n)
	}
	waitFor(t, "summary mail", 5*time.Second, func() bool { return len(smtp.received()) > 0 })
	time.Sleep(1500 * time.Millisecond)
	got := smtp.received()
	if len(got) != 1 {
		t.Fatalf("expected 1 mail, got %d", len(got))
	}
	_, text := decodedMail(t, got[0])
	for _, want := range []string{"Tamamlanan: 30", "Hatalı: 10", "Kota nedeniyle duraklatılan: 10", "rj-20:", "… ve 30 iş daha"} {
		if !strings.Contains(text, want) {
			t.Errorf("summary misses %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "rj-21") {
		t.Errorf("more than 20 job lines:\n%s", text)
	}
}

func TestRelaySummaryNotSwallowedByCooldown(t *testing.T) {
	smtp := startFakeSMTP(t)
	alerts := NewAlertDispatcher(mailConfig(t, smtp), nil, nil, filepath.Join(t.TempDir(), "s.json"))
	w, db := newMailWorker(t, fakeRelay(t, nil, nil).URL, alerts, 100*time.Millisecond)
	w.Start(context.Background())
	cli := w.client
	events := outcomeEvents(4, time.Now(), "job.completed")
	for i, ev := range events {
		w.applyEvent(context.Background(), cli, db, ev)
		if i%2 == 1 {
			waitFor(t, "summary mail", 5*time.Second, func() bool { return len(smtp.received()) == (i+1)/2 })
		}
	}
}

func TestRelaySingleOutcomeKeepsItsOwnMail(t *testing.T) {
	smtp := startFakeSMTP(t)
	alerts := NewAlertDispatcher(mailConfig(t, smtp), nil, nil, filepath.Join(t.TempDir(), "s.json"))
	// An event without a creation time counts as current.
	w, _ := newMailWorker(t, fakeRelay(t, outcomeEvents(1, time.Time{}, "job.failed"), nil).URL, alerts, 100*time.Millisecond)
	w.Start(context.Background())
	waitFor(t, "mail", 5*time.Second, func() bool { return len(smtp.received()) == 1 })
	subject, text := decodedMail(t, smtp.received()[0])
	if subject != brandedMailSubject("Bulut Aktarım Hatası", "") {
		t.Errorf("unexpected subject %q", subject)
	}
	if !strings.Contains(text, "Bulut aktarım işi (rj-1) hatayla sonlandı.\nDetay: {}") &&
		!strings.Contains(text, "Bulut aktarım işi (rj-1) hatayla sonlandı.\r\nDetay: {}") {
		t.Errorf("unexpected text:\n%s", text)
	}
}

func TestRelayOldOutcomesNotMailed(t *testing.T) {
	smtp := startFakeSMTP(t)
	alerts := NewAlertDispatcher(mailConfig(t, smtp), nil, nil, filepath.Join(t.TempDir(), "s.json"))
	ts := fakeRelay(t, outcomeEvents(3, time.Now().Add(-25*time.Hour), "job.completed"), nil)
	w, db := newMailWorker(t, ts.URL, alerts, 50*time.Millisecond)
	w.Start(context.Background())
	waitFor(t, "cursor 3", 5*time.Second, cursorAt(db, 3))
	time.Sleep(500 * time.Millisecond)
	if n := len(smtp.received()); n != 0 {
		t.Fatalf("history was mailed: %d", n)
	}
}

func TestRelayStopDuringHangingSMTP(t *testing.T) {
	entered := make(chan struct{}, 8)
	m := NewSMTPMailer()
	m.dialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) {
		entered <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	cfg := mailConfig(t, startFakeSMTP(t))
	alerts := NewAlertDispatcher(cfg, m, nil, filepath.Join(t.TempDir(), "s.json"))
	w, db := newMailWorker(t, fakeRelay(t, outcomeEvents(2, time.Now(), "job.completed"), nil).URL, alerts, 50*time.Millisecond)
	w.Start(context.Background())
	waitFor(t, "cursor 2", 2*time.Second, cursorAt(db, 2))
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no mail attempt")
	}
	start := time.Now()
	w.Stop()
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("Stop took %s", d)
	}
}

// A server that accepts and then stays silent must not hold Stop either.
func TestRelayStopDuringSilentSMTPServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	accepted := make(chan net.Conn, 1)
	go func() {
		if c, err := ln.Accept(); err == nil {
			accepted <- c
		}
	}()
	cfg := mailConfig(t, &fakeSMTPServer{ln: ln})
	alerts := NewAlertDispatcher(cfg, nil, nil, filepath.Join(t.TempDir(), "s.json"))
	w, _ := newMailWorker(t, fakeRelay(t, outcomeEvents(1, time.Now(), "job.completed"), nil).URL, alerts, 50*time.Millisecond)
	w.Start(context.Background())
	select {
	case c := <-accepted:
		defer c.Close()
	case <-time.After(5 * time.Second):
		t.Fatal("no mail attempt")
	}
	start := time.Now()
	w.Stop()
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("Stop took %s", d)
	}
}

func TestRelayQueuedOutcomesDroppedAtStop(t *testing.T) {
	smtp := startFakeSMTP(t)
	alerts := NewAlertDispatcher(mailConfig(t, smtp), nil, nil, filepath.Join(t.TempDir(), "s.json"))
	w, db := newMailWorker(t, fakeRelay(t, outcomeEvents(3, time.Now(), "job.completed"), nil).URL, alerts, time.Hour)
	w.Start(context.Background())
	waitFor(t, "cursor 3", 5*time.Second, cursorAt(db, 3))
	time.Sleep(100 * time.Millisecond)
	w.Stop()
	if n := len(smtp.received()); n != 0 {
		t.Fatalf("queued outcomes were mailed at Stop: %d", n)
	}
	if log := readServiceLog(t, w.logger.Dir()); !strings.Contains(log, "3 aktarım sonucu") {
		t.Fatalf("drop not logged with count:\n%s", log)
	}
}

func TestRelayCancelledSyncKeepsCursor(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ts := fakeRelay(t, outcomeEvents(5, time.Now(), "job.completed"), func(r *http.Request, id string) {
		if id == "rj-3" {
			cancel()
			<-r.Context().Done()
		}
	})
	w, db := newMailWorker(t, ts.URL, nil, time.Hour)
	w.mu.Lock()
	cli, err := w.buildClientLocked()
	w.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := w.syncDelta(ctx, cli); err == nil {
		t.Fatal("expected cancellation error")
	}
	if cur, _ := db.GetRelayCursor(); cur != 2 {
		t.Fatalf("cursor = %d, want 2", cur)
	}
	// Later events delivered after cancellation must not jump the cursor either.
	w.applyEvent(ctx, cli, db, cloudrelay.RelayEventInfo{Seq: 4, JobID: "rj-4", EventType: "job.deleted"})
	if cur, _ := db.GetRelayCursor(); cur != 2 {
		t.Fatalf("cursor after late event = %d, want 2", cur)
	}
}

func readServiceLog(t *testing.T, dir string) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "service-*.log"))
	if err != nil {
		t.Fatal(err)
	}
	var all strings.Builder
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		all.Write(data)
	}
	return all.String()
}

// skippedRelay reports the given skipped item count for every job; a negative
// count makes the job lookup fail.
func skippedRelay(t *testing.T, events []cloudrelay.RelayEventInfo, skipped int64) *httptest.Server {
	t.Helper()
	base := fakeRelay(t, events, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, ok := strings.CutPrefix(r.URL.Path, "/api/v1/jobs/"); ok {
			if skipped < 0 {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(cloudrelay.RelayJobDetailResponse{
				Job: cloudrelay.RelayJobInfo{ID: id, ClientID: "pc-1", OpType: "move", Status: "COMPLETED", SkippedItems: skipped},
			})
			return
		}
		base.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestRelayMailReportsSkippedItems(t *testing.T) {
	cases := []struct {
		name, event string
		skipped     int64
		want, never []string
	}{
		{"completed with skips", "job.completed", 3, []string{"tamamlandı", "Atlanan öğe: 3"}, []string{"başarıyla"}},
		{"completed clean", "job.completed", 0, []string{"başarıyla tamamlandı"}, []string{"Atlanan"}},
		{"completed, job unreadable", "job.completed", -1, []string{"tamamlandı"}, []string{"başarıyla"}},
		{"failed with skips", "job.failed", 2, []string{"hatayla sonlandı", "Atlanan öğe: 2"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			smtp := startFakeSMTP(t)
			alerts := NewAlertDispatcher(mailConfig(t, smtp), nil, nil, filepath.Join(t.TempDir(), "s.json"))
			w, _ := newMailWorker(t, skippedRelay(t, outcomeEvents(1, time.Now(), c.event), c.skipped).URL, alerts, 50*time.Millisecond)
			w.Start(context.Background())
			waitFor(t, "mail", 5*time.Second, func() bool { return len(smtp.received()) == 1 })
			_, text := decodedMail(t, smtp.received()[0])
			for _, s := range c.want {
				if !strings.Contains(text, s) {
					t.Errorf("mail misses %q:\n%s", s, text)
				}
			}
			for _, s := range c.never {
				if strings.Contains(text, s) {
					t.Errorf("mail must not say %q:\n%s", s, text)
				}
			}
		})
	}
}

func TestRelaySummaryReportsSkippedItems(t *testing.T) {
	smtp := startFakeSMTP(t)
	alerts := NewAlertDispatcher(mailConfig(t, smtp), nil, nil, filepath.Join(t.TempDir(), "s.json"))
	w, _ := newMailWorker(t, skippedRelay(t, outcomeEvents(2, time.Now(), "job.completed"), 4).URL, alerts, 300*time.Millisecond)
	w.Start(context.Background())
	waitFor(t, "summary mail", 5*time.Second, func() bool { return len(smtp.received()) == 1 })
	_, text := decodedMail(t, smtp.received()[0])
	for _, s := range []string{"Atlanan öğe: 8", "- rj-1: tamamlandı (4 öğe atlandı)"} {
		if !strings.Contains(text, s) {
			t.Errorf("summary misses %q:\n%s", s, text)
		}
	}
}
