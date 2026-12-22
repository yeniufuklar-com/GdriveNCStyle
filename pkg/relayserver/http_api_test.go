package relayserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/cloudrelay"
)

func setupTestAPIServer(t *testing.T) (*Server, *httptest.Server, *Store, *mockBackend) {
	t.Helper()
	st := openTestStore(t)
	if _, err := st.EnsureSupervisorPassword("InitSupPass!1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.EnsureAdminPassword("AdminPass!1", false); err != nil {
		t.Fatal(err)
	}
	key := testMasterKey(t)
	cipher, _ := NewEnvelopeCipher(key)
	mb := newMockBackend()
	cfg := DefaultConfig()
	cfg.Version = "3.10.02-test"
	cfg.APIToken = "api-secret-token"
	eng := NewEngine(st, cipher, mb, cfg)
	if err := eng.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(eng.Stop)

	srv := NewServer(cfg, st, cipher, eng, key)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return srv, ts, st, mb
}

func doAPIRequest(t *testing.T, method, url, clientID, clientName, supToken string, body any) *http.Response {
	t.Helper()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer api-secret-token")
	if clientID != "" {
		req.Header.Set("X-Client-ID", clientID)
	}
	if clientName != "" {
		req.Header.Set("X-Client-Name", clientName)
	}
	if supToken != "" {
		req.Header.Set("X-Supervisor-Token", supToken)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestHTTPAPI_ClientIsolationSupervisorAuthBanAndRotation(t *testing.T) {
	_, ts, _, mb := setupTestAPIServer(t)
	mb.putFile("src", "doc.pdf", 42, "md5", time.Now())

	// 1. Client A submits a job -> 202 Accepted, credentials never returned.
	createResp := doAPIRequest(t, http.MethodPost, ts.URL+"/api/v1/jobs", "pc-a", "Office", "", CreateJobRequest{
		OpType: OpTypeCopy, ScanMode: ScanModeManifest, ManifestComplete: false,
		ManifestItems: []SubmitRootItem{{Path: "doc.pdf", Name: "doc.pdf", Size: 42}},
		Credentials: CredentialEnvelope{
			Src: cloudrelay.RemoteSpec{Type: "ftp", Label: "src", PlainSecrets: map[string]string{"pass": "never-leak-me"}},
			Dst: cloudrelay.RemoteSpec{Type: "drive", Label: "dst"},
		},
	})
	defer createResp.Body.Close()
	if createResp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted, got %d", createResp.StatusCode)
	}
	rawBody, _ := io.ReadAll(createResp.Body)
	if strings.Contains(string(rawBody), "never-leak-me") {
		t.Fatal("CRITICAL: secret leaked in API response!")
	}
	var jobA RelayJob
	_ = json.Unmarshal(rawBody, &jobA)

	// 2. Client B cannot read, cancel, or delete Client A's job.
	respB := doAPIRequest(t, http.MethodGet, ts.URL+"/api/v1/jobs/"+jobA.ID, "pc-b", "Home", "", nil)
	_ = respB.Body.Close()
	if respB.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for Client B reading Client A job, got %d", respB.StatusCode)
	}
	respBCancel := doAPIRequest(t, http.MethodPost, ts.URL+"/api/v1/jobs/"+jobA.ID+"/cancel", "pc-b", "Home", "", nil)
	_ = respBCancel.Body.Close()
	if respBCancel.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for Client B cancelling Client A job, got %d", respBCancel.StatusCode)
	}

	// 3. Brute-force protection: 5 wrong supervisor passwords trigger 429 ban.
	for i := 1; i <= 5; i++ {
		r := doAPIRequest(t, http.MethodPost, ts.URL+"/api/v1/supervisor/auth", "pc-b", "Home", "", map[string]string{"password": "wrong"})
		_ = r.Body.Close()
		if i < 5 && r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401, got %d", i, r.StatusCode)
		}
		if i == 5 && r.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("attempt 5: expected 429 rate_limited, got %d", r.StatusCode)
		}
	}

	// 4. Supervisor auth from another server IP? Reset guard via new server instance?
	// Test directly on a fresh server instance for clean supervisor rotation test.
	_, ts2, st2, mb2 := setupTestAPIServer(t)
	mb2.putFile("src", "x.rar", 10, "m", time.Now())

	cResp := doAPIRequest(t, http.MethodPost, ts2.URL+"/api/v1/jobs", "pc-a", "Office", "", CreateJobRequest{
		OpType: OpTypeCopy, ScanMode: ScanModeManifest, ManifestComplete: false,
		ManifestItems: []SubmitRootItem{{Path: "x.rar", Size: 10}},
		Credentials: CredentialEnvelope{
			Src: cloudrelay.RemoteSpec{Type: "ftp", Label: "src"},
			Dst: cloudrelay.RemoteSpec{Type: "drive", Label: "dst"},
		},
	})
	var j2 RelayJob
	_ = json.NewDecoder(cResp.Body).Decode(&j2)
	_ = cResp.Body.Close()

	// Auth two supervisor devices (pc-sup1, pc-sup2)
	authSup := func(cid, pass string) string {
		r := doAPIRequest(t, http.MethodPost, ts2.URL+"/api/v1/supervisor/auth", cid, cid, "", map[string]string{"password": pass})
		defer r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("supervisor auth failed for %s: %d", cid, r.StatusCode)
		}
		var out struct {
			SupervisorToken string `json:"supervisor_token"`
		}
		_ = json.NewDecoder(r.Body).Decode(&out)
		return out.SupervisorToken
	}
	tok1 := authSup("pc-sup1", "InitSupPass!1")
	tok2 := authSup("pc-sup2", "InitSupPass!1")

	// Supervisor can list all jobs including pc-a's job.
	listResp := doAPIRequest(t, http.MethodGet, ts2.URL+"/api/v1/jobs?all=1", "pc-sup1", "Sup1", tok1, nil)
	var listOut struct {
		Jobs []RelayJob `json:"jobs"`
	}
	_ = json.NewDecoder(listResp.Body).Decode(&listOut)
	_ = listResp.Body.Close()
	if len(listOut.Jobs) != 1 || listOut.Jobs[0].ID != j2.ID {
		t.Fatalf("expected supervisor to see pc-a job, got %+v", listOut.Jobs)
	}

	// Supervisor 1 changes password -> gets fresh token, Supervisor 2's old token immediately gets 401 supervisor_token_invalid!
	pwResp := doAPIRequest(t, http.MethodPost, ts2.URL+"/api/v1/supervisor/password", "pc-sup1", "Sup1", tok1, map[string]any{
		"admin_password": "AdminPass!1", "new_password": "NewSupPassword!2", "keep_session": true,
	})
	var pwOut struct {
		SupervisorToken string `json:"supervisor_token"`
	}
	_ = json.NewDecoder(pwResp.Body).Decode(&pwOut)
	_ = pwResp.Body.Close()
	if pwResp.StatusCode != http.StatusOK || pwOut.SupervisorToken == "" {
		t.Fatalf("expected password change success, got status=%d", pwResp.StatusCode)
	}

	oldResp := doAPIRequest(t, http.MethodGet, ts2.URL+"/api/v1/jobs?all=1", "pc-sup2", "Sup2", tok2, nil)
	oldBody, _ := io.ReadAll(oldResp.Body)
	_ = oldResp.Body.Close()
	if oldResp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(oldBody), "supervisor_token_invalid") {
		t.Fatalf("expected 401 supervisor_token_invalid for old token, got %d %s", oldResp.StatusCode, string(oldBody))
	}

	// New supervisor token can delete pc-a's job.
	delResp := doAPIRequest(t, http.MethodDelete, ts2.URL+"/api/v1/jobs/"+j2.ID, "pc-sup1", "Sup1", pwOut.SupervisorToken, nil)
	_ = delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("expected supervisor delete 200, got %d", delResp.StatusCode)
	}
	if _, err := st2.GetJob(j2.ID); err == nil {
		t.Fatal("expected deleted job to be removed from store")
	}
}

func TestHTTPAPI_DeltaEventsAndSSE(t *testing.T) {
	_, ts, st, mb := setupTestAPIServer(t)
	mb.putFile("src", "ev.bin", 10, "m", time.Now())

	// Create a job so at least one event exists before connecting.
	resp := doAPIRequest(t, http.MethodPost, ts.URL+"/api/v1/jobs", "pc-1", "PC 1", "", CreateJobRequest{
		OpType: OpTypeCopy, ScanMode: ScanModeManifest, ManifestComplete: false,
		ManifestItems: []SubmitRootItem{{Path: "ev.bin", Size: 10}},
		Credentials: CredentialEnvelope{
			Src: cloudrelay.RemoteSpec{Type: "ftp", Label: "src"},
			Dst: cloudrelay.RemoteSpec{Type: "drive", Label: "dst"},
		},
	})
	var j RelayJob
	_ = json.NewDecoder(resp.Body).Decode(&j)
	_ = resp.Body.Close()

	// Delta sync with since_seq=0 returns job.created.
	evResp := doAPIRequest(t, http.MethodGet, ts.URL+"/api/v1/events?since_seq=0", "pc-1", "PC 1", "", nil)
	var evOut struct {
		Events  []RelayEvent `json:"events"`
		NextSeq int64        `json:"next_seq"`
	}
	_ = json.NewDecoder(evResp.Body).Decode(&evOut)
	_ = evResp.Body.Close()
	if len(evOut.Events) == 0 || evOut.NextSeq <= 0 {
		t.Fatalf("expected delta events, got %+v", evOut)
	}

	// Open SSE stream starting at since_seq=0 and verify live event arrival.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/events/stream?since_seq=0", nil)
	req.Header.Set("Authorization", "Bearer api-secret-token")
	req.Header.Set("X-Client-ID", "pc-1")
	sseResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()

	scanner := bufio.NewScanner(sseResp.Body)
	gotCreated := false
	gotLive := false
	triggered := false
	for scanner.Scan() {
		line := scanner.Text()
		if strings.Contains(line, "event: job.created") {
			gotCreated = true
			if !triggered {
				triggered = true
				go func() {
					_ = st.UpdateJobPriority(j.ID, 5)
				}()
			}
		}
		if strings.Contains(line, "event: job.updated") {
			gotLive = true
			break
		}
	}
	if !gotCreated || !gotLive {
		t.Fatalf("expected both replayed and live SSE events, gotCreated=%v gotLive=%v", gotCreated, gotLive)
	}
}

func TestHTTPAPI_AdminRBAC(t *testing.T) {
	_, ts, _, _ := setupTestAPIServer(t)
	auth := func(cid, pass string) (string, int) {
		r := doAPIRequest(t, http.MethodPost, ts.URL+"/api/v1/supervisor/auth", cid, cid, "", map[string]string{"password": pass})
		defer r.Body.Close()
		var out struct {
			SupervisorToken string `json:"supervisor_token"`
		}
		_ = json.NewDecoder(r.Body).Decode(&out)
		return out.SupervisorToken, r.StatusCode
	}
	post := func(path, tok string, body any) int {
		r := doAPIRequest(t, http.MethodPost, ts.URL+path, "pc-x", "X", tok, body)
		_ = r.Body.Close()
		return r.StatusCode
	}

	tok1, c1 := auth("pc-1", "InitSupPass!1")
	tok2, c2 := auth("pc-2", "InitSupPass!1")
	if c1 != 200 || c2 != 200 {
		t.Fatalf("two concurrent supervisors must be allowed: %d %d", c1, c2)
	}

	// A supervisor token alone, or the supervisor password, must NOT rotate the supervisor password.
	if c := post("/api/v1/supervisor/password", tok1, map[string]any{"new_password": "Hijack!12345"}); c != http.StatusUnauthorized {
		t.Fatalf("supervisor token without admin password must be 401, got %d", c)
	}
	if c := post("/api/v1/supervisor/password", tok1, map[string]any{"admin_password": "InitSupPass!1", "new_password": "Hijack!12345"}); c != http.StatusUnauthorized {
		t.Fatalf("supervisor password is not the admin password, got %d", c)
	}
	// Both sessions still valid.
	if _, c := auth("pc-3", "InitSupPass!1"); c != 200 {
		t.Fatalf("supervisor password must be unchanged, got %d", c)
	}

	// Revoke-all with admin password invalidates all tokens but keeps the password.
	if c := post("/api/v1/supervisor/revoke-all", tok1, map[string]any{"admin_password": "AdminPass!1"}); c != http.StatusOK {
		t.Fatalf("revoke-all expected 200, got %d", c)
	}
	for _, tok := range []string{tok1, tok2} {
		r := doAPIRequest(t, http.MethodGet, ts.URL+"/api/v1/jobs?all=1", "pc-x", "X", tok, nil)
		_ = r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("revoked token must be 401, got %d", r.StatusCode)
		}
	}
	if _, c := auth("pc-1", "InitSupPass!1"); c != 200 {
		t.Fatalf("re-login with unchanged supervisor password must work, got %d", c)
	}

	// Admin rotates the supervisor password (no session kept), old password dies, new works.
	if c := post("/api/v1/supervisor/password", "", map[string]any{"admin_password": "AdminPass!1", "new_password": "RotatedSup!99"}); c != http.StatusOK {
		t.Fatalf("admin supervisor-password rotation expected 200, got %d", c)
	}
	if _, c := auth("pc-1", "InitSupPass!1"); c != http.StatusUnauthorized {
		t.Fatalf("old supervisor password must fail, got %d", c)
	}
	if _, c := auth("pc-1", "RotatedSup!99"); c != 200 {
		t.Fatalf("new supervisor password must work, got %d", c)
	}

	// Admin password rotation requires the current admin password.
	if c := post("/api/v1/admin/password", "", map[string]any{"current_admin_password": "nope-nope", "new_admin_password": "AdminNew!4567"}); c != http.StatusUnauthorized {
		t.Fatalf("wrong current admin password must be 401, got %d", c)
	}
	if c := post("/api/v1/admin/password", "", map[string]any{"current_admin_password": "AdminPass!1", "new_admin_password": "short"}); c != http.StatusBadRequest {
		t.Fatalf("weak admin password must be 400, got %d", c)
	}
	if c := post("/api/v1/admin/password", "", map[string]any{"current_admin_password": "AdminPass!1", "new_admin_password": "AdminNew!4567"}); c != http.StatusOK {
		t.Fatalf("admin password change expected 200, got %d", c)
	}
	if c := post("/api/v1/supervisor/revoke-all", "", map[string]any{"admin_password": "AdminPass!1"}); c != http.StatusUnauthorized {
		t.Fatalf("old admin password must fail, got %d", c)
	}
}

func TestHTTPAPI_AdminVerifyWorksWithStaleSupervisorToken(t *testing.T) {
	_, ts, _, _ := setupTestAPIServer(t)
	auth := func(cid, pass string) string {
		r := doAPIRequest(t, http.MethodPost, ts.URL+"/api/v1/supervisor/auth", cid, cid, "", map[string]string{"password": pass})
		defer r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("supervisor auth failed: %d", r.StatusCode)
		}
		var out struct {
			SupervisorToken string `json:"supervisor_token"`
		}
		_ = json.NewDecoder(r.Body).Decode(&out)
		if out.SupervisorToken == "" {
			t.Fatal("supervisor token missing")
		}
		return out.SupervisorToken
	}

	staleTok := auth("pc-1", "InitSupPass!1")
	// Rotate the supervisor password so staleTok becomes invalid server-side.
	r := doAPIRequest(t, http.MethodPost, ts.URL+"/api/v1/supervisor/password", "pc-admin", "Admin", staleTok, map[string]any{
		"admin_password": "AdminPass!1", "new_password": "NewSupPassword!2",
	})
	_ = r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("supervisor password rotation expected 200, got %d", r.StatusCode)
	}

	// The stale token must still fail on a supervisor-authorized endpoint.
	r = doAPIRequest(t, http.MethodGet, ts.URL+"/api/v1/jobs?all=1", "pc-x", "X", staleTok, nil)
	_ = r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stale supervisor token must be 401 on jobs, got %d", r.StatusCode)
	}

	// But it must not mask the Admin-password check on Admin endpoints.
	r = doAPIRequest(t, http.MethodPost, ts.URL+"/api/v1/admin/verify", "pc-x", "X", staleTok, map[string]any{
		"admin_password": "AdminPass!1",
	})
	_ = r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("admin verify with stale supervisor token expected 200, got %d", r.StatusCode)
	}

	// Wrong Admin password still reports invalid_admin_password, not supervisor_token_invalid.
	r = doAPIRequest(t, http.MethodPost, ts.URL+"/api/v1/admin/verify", "pc-x", "X", staleTok, map[string]any{
		"admin_password": "wrong-admin",
	})
	var errOut struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(r.Body).Decode(&errOut)
	_ = r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized || errOut.Error != "invalid_admin_password" {
		t.Fatalf("wrong admin verify expected 401 invalid_admin_password, got %d %q", r.StatusCode, errOut.Error)
	}

	// Reset the per-IP failure counter with a successful check, then five failures
	// must trigger the shared ban.
	r = doAPIRequest(t, http.MethodPost, ts.URL+"/api/v1/admin/verify", "pc-x", "X", staleTok, map[string]any{
		"admin_password": "AdminPass!1",
	})
	_ = r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("successful admin verify expected 200, got %d", r.StatusCode)
	}
	for i := 0; i < maxSupervisorFailures; i++ {
		r = doAPIRequest(t, http.MethodPost, ts.URL+"/api/v1/admin/verify", "pc-x", "X", staleTok, map[string]any{
			"admin_password": "wrong-admin",
		})
		_ = r.Body.Close()
		want := http.StatusUnauthorized
		if i == maxSupervisorFailures-1 {
			want = http.StatusTooManyRequests
		}
		if r.StatusCode != want {
			t.Fatalf("admin verify failure %d: expected %d, got %d", i+1, want, r.StatusCode)
		}
	}
}

func TestHTTPAPI_SupervisorStatusReportsAdminSameAsSupervisor(t *testing.T) {
	_, ts, st, _ := setupTestAPIServer(t)
	r := doAPIRequest(t, http.MethodPost, ts.URL+"/api/v1/supervisor/auth", "pc-1", "PC-1", "", map[string]string{
		"password": "InitSupPass!1",
	})
	var authOut struct {
		SupervisorToken string `json:"supervisor_token"`
	}
	_ = json.NewDecoder(r.Body).Decode(&authOut)
	_ = r.Body.Close()
	if authOut.SupervisorToken == "" {
		t.Fatal("supervisor token missing")
	}

	readFlag := func() bool {
		res := doAPIRequest(t, http.MethodGet, ts.URL+"/api/v1/supervisor/status", "pc-1", "PC-1", authOut.SupervisorToken, nil)
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("supervisor status expected 200, got %d", res.StatusCode)
		}
		var out struct {
			AdminSame bool `json:"admin_same_as_supervisor"`
		}
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out.AdminSame
	}

	if readFlag() {
		t.Fatal("freshly separated admin/supervisor passwords must not be reported as equal")
	}
	supHash, _, err := st.GetSupervisorAuthState()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateAdminPassword(supHash); err != nil {
		t.Fatal(err)
	}
	if !readFlag() {
		t.Fatal("migrated installation with identical hashes must report admin_same_as_supervisor=true")
	}

	// Change the Admin password (it currently equals the supervisor password).
	r = doAPIRequest(t, http.MethodPost, ts.URL+"/api/v1/admin/password", "pc-1", "PC-1", authOut.SupervisorToken, map[string]any{
		"current_admin_password": "InitSupPass!1",
		"new_admin_password":     "SeparateAdmin!2",
	})
	_ = r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("admin password change expected 200, got %d", r.StatusCode)
	}
	if readFlag() {
		t.Fatal("separate admin password must clear admin_same_as_supervisor")
	}
}

func TestHTTPAPI_AdminPasswordChangeWithStaleSupervisorToken(t *testing.T) {
	_, ts, _, _ := setupTestAPIServer(t)
	r := doAPIRequest(t, http.MethodPost, ts.URL+"/api/v1/supervisor/auth", "pc-1", "PC-1", "", map[string]string{
		"password": "InitSupPass!1",
	})
	var authOut struct {
		SupervisorToken string `json:"supervisor_token"`
	}
	_ = json.NewDecoder(r.Body).Decode(&authOut)
	_ = r.Body.Close()
	if authOut.SupervisorToken == "" {
		t.Fatal("supervisor token missing")
	}

	// Invalidate the token by rotating the Supervisor password.
	r = doAPIRequest(t, http.MethodPost, ts.URL+"/api/v1/supervisor/password", "pc-admin", "Admin", authOut.SupervisorToken, map[string]any{
		"admin_password": "AdminPass!1", "new_password": "RotatedSup!2",
	})
	_ = r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("supervisor password rotation expected 200, got %d", r.StatusCode)
	}

	// Admin password changes must still authenticate with the Admin password, not the stale token.
	r = doAPIRequest(t, http.MethodPost, ts.URL+"/api/v1/admin/password", "pc-admin", "Admin", authOut.SupervisorToken, map[string]any{
		"current_admin_password": "AdminPass!1",
		"new_admin_password":     "RotatedAdmin!3",
	})
	_ = r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("admin password rotation with stale supervisor token expected 200, got %d", r.StatusCode)
	}

	r = doAPIRequest(t, http.MethodPost, ts.URL+"/api/v1/admin/verify", "pc-admin", "Admin", authOut.SupervisorToken, map[string]any{
		"admin_password": "AdminPass!1",
	})
	_ = r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old admin password expected 401, got %d", r.StatusCode)
	}
	r = doAPIRequest(t, http.MethodPost, ts.URL+"/api/v1/admin/verify", "pc-admin", "Admin", authOut.SupervisorToken, map[string]any{
		"admin_password": "RotatedAdmin!3",
	})
	_ = r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("new admin password with stale supervisor token expected 200, got %d", r.StatusCode)
	}
}

func TestStore_BumpSupervisorVersionKeepsHash(t *testing.T) {
	st := openTestStore(t)
	if _, err := st.EnsureSupervisorPassword("LegacySup!123"); err != nil {
		t.Fatal(err)
	}
	hashBefore, verBefore, err := st.GetSupervisorAuthState()
	if err != nil {
		t.Fatal(err)
	}
	verAfter, err := st.BumpSupervisorVersion()
	if err != nil {
		t.Fatal(err)
	}
	hashAfter, currentVer, err := st.GetSupervisorAuthState()
	if err != nil {
		t.Fatal(err)
	}
	if hashAfter != hashBefore {
		t.Fatal("bump must not rewrite the supervisor password hash")
	}
	if verAfter != verBefore+1 || currentVer != verAfter {
		t.Fatalf("expected version %d, got returned=%d stored=%d", verBefore+1, verAfter, currentVer)
	}
	if ok, err := VerifyPassword("LegacySup!123", hashAfter); err != nil || !ok {
		t.Fatalf("supervisor password must remain valid after bump: ok=%v err=%v", ok, err)
	}
}

func TestStore_AdminPasswordMigrationSeedsFromSupervisor(t *testing.T) {
	st := openTestStore(t)
	if _, err := st.EnsureSupervisorPassword("LegacySup!123"); err != nil {
		t.Fatal(err)
	}
	if gen, err := st.EnsureAdminPassword("", true); err != nil || gen != "" {
		t.Fatalf("seed from supervisor must not generate: gen=%q err=%v", gen, err)
	}
	h, _ := st.GetAdminHash()
	if ok, _ := VerifyPassword("LegacySup!123", h); !ok {
		t.Fatal("admin password must initially equal legacy supervisor password")
	}
	if same, err := st.IsAdminSameAsSupervisor(); err != nil || !same {
		t.Fatalf("migrated admin must be reported as same as supervisor: same=%v err=%v", same, err)
	}
	newHash, err := HashPassword("SeparateAdmin!2")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateAdminPassword(newHash); err != nil {
		t.Fatal(err)
	}
	if same, err := st.IsAdminSameAsSupervisor(); err != nil || same {
		t.Fatalf("separate admin must not be reported as same as supervisor: same=%v err=%v", same, err)
	}
}
