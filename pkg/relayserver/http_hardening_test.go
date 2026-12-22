package relayserver

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestConfigHasAPICredentialMatchesMiddleware(t *testing.T) {
	cases := []Config{
		{},
		{APIToken: "   "},
		{APIUsername: "   "},
		{APIToken: "tok"},
		{APIUsername: "relay"},
		{APIPassword: "pw"},
		{APIUsername: "relay", APIPassword: "pw"},
	}
	for i, cfg := range cases {
		srv := &Server{cfg: cfg}
		anonymousAllowed := srv.checkAPIAuth(httptest.NewRequest(http.MethodGet, "/", nil))
		if cfg.HasAPICredential() == anonymousAllowed {
			t.Errorf("case %d: HasAPICredential=%v, anonymous request allowed=%v", i, cfg.HasAPICredential(), anonymousAllowed)
		}
	}
}

func supervisorLogin(t *testing.T, baseURL, clientID string) string {
	t.Helper()
	resp := doAPIRequest(t, http.MethodPost, baseURL+"/api/v1/supervisor/auth", clientID, "", "", map[string]string{"password": "InitSupPass!1"})
	defer resp.Body.Close()
	var out struct {
		SupervisorToken string `json:"supervisor_token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if out.SupervisorToken == "" {
		t.Fatalf("supervisor login failed: %d", resp.StatusCode)
	}
	return out.SupervisorToken
}

// openSSE returns a channel of received lines; it is closed when the stream ends.
func openSSE(t *testing.T, url, supToken string) <-chan string {
	t.Helper()
	resp := doAPIRequest(t, http.MethodGet, url, "pc-sup", "", supToken, nil)
	t.Cleanup(func() { _ = resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE open: HTTP %d", resp.StatusCode)
	}
	lines := make(chan string, 1024)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			default:
			}
		}
	}()
	return lines
}

func waitForPing(t *testing.T, lines <-chan string) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case line, open := <-lines:
			if !open {
				t.Fatal("SSE stream closed while waiting for ping")
			}
			if line == ": ping" {
				return
			}
		case <-deadline:
			t.Fatal("no SSE ping received")
		}
	}
}

func waitForClose(t *testing.T, lines <-chan string) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case _, open := <-lines:
			if !open {
				return
			}
		case <-deadline:
			t.Fatal("supervisor SSE stream stayed open after its authorisation ended")
		}
	}
}

func drainLines(lines <-chan string) {
	for {
		select {
		case <-lines:
		default:
			return
		}
	}
}

func TestHTTPAPI_SSEClosesWhenSupervisorAuthorisationEnds(t *testing.T) {
	cases := []struct {
		name string
		end  func(t *testing.T, st *Store, clockOffset *atomic.Int64)
	}{
		{"password changed", func(t *testing.T, st *Store, _ *atomic.Int64) {
			hash, err := HashPassword("NewSupPass!2")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.UpdateSupervisorPassword(hash); err != nil {
				t.Fatal(err)
			}
		}},
		{"sessions revoked", func(t *testing.T, st *Store, _ *atomic.Int64) {
			if _, err := st.BumpSupervisorVersion(); err != nil {
				t.Fatal(err)
			}
		}},
		{"token expired", func(_ *testing.T, _ *Store, clockOffset *atomic.Int64) {
			clockOffset.Store(int64(DefaultSupervisorTokenTTL + time.Hour))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, ts, st, _ := setupTestAPIServer(t)
			var clockOffset atomic.Int64
			srv.nowFunc = func() time.Time { return time.Now().UTC().Add(time.Duration(clockOffset.Load())) }
			srv.pingInterval = 20 * time.Millisecond
			tok := supervisorLogin(t, ts.URL, "pc-sup")

			all := openSSE(t, ts.URL+"/api/v1/events/stream?all=1", tok)
			own := openSSE(t, ts.URL+"/api/v1/events/stream", tok)
			waitForPing(t, all)
			waitForPing(t, own)

			tc.end(t, st, &clockOffset)
			waitForClose(t, all)

			// A stream without all=1 is not affected.
			drainLines(own)
			waitForPing(t, own)

			resp := doAPIRequest(t, http.MethodGet, ts.URL+"/api/v1/events/stream?all=1", "pc-sup", "", tok, nil)
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), "supervisor_token_invalid") {
				t.Fatalf("reconnect: HTTP %d %s", resp.StatusCode, body)
			}
		})
	}
}

// slowBodyRequest sends headers and only part of the announced body, then
// waits for the server to answer.
func slowBodyRequest(t *testing.T, ts *httptest.Server, path string) {
	t.Helper()
	conn, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, err = fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: relay\r\nAuthorization: Bearer api-secret-token\r\nX-Client-ID: pc-a\r\nContent-Length: 100\r\n\r\n{\"admin_", path)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("server did not give up on a stalled body: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", resp.StatusCode)
	}
}

type unwrapWriter struct{ inner http.ResponseWriter }

func (u unwrapWriter) Header() http.Header         { return u.inner.Header() }
func (u unwrapWriter) Write(b []byte) (int, error) { return u.inner.Write(b) }
func (u unwrapWriter) WriteHeader(code int)        { u.inner.WriteHeader(code) }
func (u unwrapWriter) Unwrap() http.ResponseWriter { return u.inner }

func TestHTTPAPI_StalledJSONBodyHitsReadDeadline(t *testing.T) {
	paths := []string{
		"/api/v1/supervisor/auth",
		"/api/v1/supervisor/password",
		"/api/v1/supervisor/revoke-all",
		"/api/v1/admin/password",
		"/api/v1/admin/verify",
		"/api/v1/jobs",
	}
	srv, ts, _, _ := setupTestAPIServer(t)
	srv.bodyReadTimeout = 100 * time.Millisecond
	for _, path := range paths {
		t.Run(path, func(t *testing.T) { slowBodyRequest(t, ts, path) })
	}
	t.Run("wrapped ResponseWriter", func(t *testing.T) {
		wrapped := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			srv.Handler().ServeHTTP(unwrapWriter{w}, r)
		}))
		defer wrapped.Close()
		slowBodyRequest(t, wrapped, "/api/v1/admin/verify")
	})
}

func TestHTTPAPI_BodyDeadlineLeavesKeepAliveAndSSEAlone(t *testing.T) {
	srv, ts, _, _ := setupTestAPIServer(t)
	srv.bodyReadTimeout = 100 * time.Millisecond
	srv.pingInterval = 20 * time.Millisecond

	conn, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	br := bufio.NewReader(conn)
	body := `{"admin_password":"AdminPass!1"}`
	for i := 0; i < 2; i++ {
		_, err = fmt.Fprintf(conn, "POST /api/v1/admin/verify HTTP/1.1\r\nHost: relay\r\nAuthorization: Bearer api-secret-token\r\nX-Client-ID: pc-a\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.ReadResponse(br, nil)
		if err != nil {
			t.Fatalf("request %d on kept-alive connection: %v", i+1, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("request %d: HTTP %d", i+1, resp.StatusCode)
		}
		time.Sleep(250 * time.Millisecond)
	}

	lines := openSSE(t, ts.URL+"/api/v1/events/stream", "")
	time.Sleep(250 * time.Millisecond)
	drainLines(lines)
	waitForPing(t, lines)
}

func TestHTTPAPI_DeadlineUnsupportedWriterAndDefaults(t *testing.T) {
	srv, _, _, _ := setupTestAPIServer(t)
	if srv.bodyReadTimeout != 30*time.Second || srv.pingInterval != ssePingInterval {
		t.Fatalf("defaults: bodyReadTimeout=%v pingInterval=%v", srv.bodyReadTimeout, srv.pingInterval)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/verify", strings.NewReader(`{"admin_password":"AdminPass!1"}`))
	req.Header.Set("Authorization", "Bearer api-secret-token")
	req.Header.Set("X-Client-ID", "pc-a")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("recorder request: HTTP %d %s", rec.Code, rec.Body.String())
	}
}
