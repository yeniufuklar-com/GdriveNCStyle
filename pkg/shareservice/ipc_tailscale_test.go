package shareservice

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/ncommander"
)

const (
	testTSKey      = "tskey-auth-kTESTONLY-000000000000"
	testTSLoginURL = "https://login.tailscale.com/a/testonly123"
)

// tailscaleDaemon starts a real daemon whose Tailscale functions are fakes.
func tailscaleDaemon(t *testing.T, ops TailscaleOps) (*IPCClient, string) {
	t.Helper()
	tmp, err := os.MkdirTemp("", "ts") // short: the unix socket path is limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	t.Cleanup(appdir.Override(tmp))
	cfg := &config.AppConfig{
		NCShareIncludePublicIP: boolPtr(false),
		NCShareEnableUPnP:      boolPtr(false),
		NCShareFixedPort:       freeTCPPort(t),
		ShareService:           config.DefaultShareServiceConfig(),
	}
	if err := config.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	d, err := NewDaemon("test", tmp)
	if err != nil {
		t.Fatal(err)
	}
	d.ipc.SetTailscaleOps(ops)
	if err := d.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = d.Shutdown(ctx)
	})
	if err := d.WaitSharesLoaded(context.Background()); err != nil {
		t.Fatal(err)
	}
	c, err := NewIPCClientFromDataDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	return c, tmp
}

func fakeTailscaleOps() TailscaleOps {
	return TailscaleOps{
		Status: func(context.Context) ncommander.NCShareTailscaleStatus {
			return ncommander.NCShareTailscaleStatus{BackendState: "Running", LoggedIn: true, AuthURL: testTSLoginURL}
		},
		Login: func(_ context.Context, _ string, open func(string) error) (string, error) {
			_ = open(testTSLoginURL)
			return testTSLoginURL, nil
		},
		Funnel: func(context.Context, func(string) error) (string, error) { return "enabled", nil },
		Logout: func(context.Context) error { return nil },
	}
}

func TestIPCTailscaleCalls(t *testing.T) {
	var gotKey atomic.Value
	var logouts atomic.Int32
	ops := fakeTailscaleOps()
	login := ops.Login
	ops.Login = func(ctx context.Context, key string, open func(string) error) (string, error) {
		gotKey.Store(key)
		return login(ctx, key, open)
	}
	ops.Logout = func(context.Context) error { logouts.Add(1); return nil }
	c, dir := tailscaleDaemon(t, ops)
	ctx := context.Background()

	st, err := c.TailscaleStatus(ctx)
	if err != nil || !st.LoggedIn || st.BackendState != "Running" {
		t.Fatalf("status = %+v, %v", st, err)
	}
	if st.AuthURL != "" {
		t.Fatal("status must not carry the login address")
	}
	res, err := c.TailscaleLogin(ctx, testTSKey)
	if err != nil || res.Result != testTSLoginURL || res.OpenURL != testTSLoginURL || gotKey.Load() != testTSKey {
		t.Fatalf("login = %+v, %v", res, err)
	}
	res, err = c.TailscaleFunnel(ctx)
	if err != nil || res.Result != "enabled" || res.OpenURL != "" {
		t.Fatalf("funnel = %+v, %v", res, err)
	}
	if err := c.TailscaleLogout(ctx); err != nil || logouts.Load() != 1 {
		t.Fatalf("logout: %v", err)
	}
	assertNotLogged(t, c, dir, testTSKey, testTSLoginURL)
}

func assertNotLogged(t *testing.T, c *IPCClient, dir string, secrets ...string) {
	t.Helper()
	check := func(where, text string) {
		for _, s := range secrets {
			if strings.Contains(text, s) {
				t.Errorf("secret in %s", where)
			}
		}
	}
	res, err := c.QueryLogs(context.Background(), LogQueryFilter{Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range res.Entries {
		check("log query", e.Detail)
	}
	err = filepath.WalkDir(filepath.Join(dir, ServiceLogsDirName), func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		raw, err := os.ReadFile(p)
		check(p, string(raw))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestIPCTailscaleErrorsHideKeyAndAddress(t *testing.T) {
	ops := fakeTailscaleOps()
	ops.Login = func(context.Context, string, func(string) error) (string, error) {
		return "", errors.New("rejected " + testTSKey + " see " + testTSLoginURL)
	}
	ops.Logout = func(context.Context) error { return ncommander.ErrTailscaleNodeBusy }
	c, dir := tailscaleDaemon(t, ops)
	_, err := c.TailscaleLogin(context.Background(), testTSKey)
	if err == nil || strings.Contains(err.Error(), testTSKey) || strings.Contains(err.Error(), testTSLoginURL) ||
		!strings.Contains(err.Error(), "rejected") {
		t.Fatalf("err = %v", err)
	}
	if err := c.TailscaleLogout(context.Background()); !errors.Is(err, ncommander.ErrTailscaleNodeBusy) {
		t.Fatalf("busy = %v", err)
	}
	if errors.Is(err, ErrTailscaleUnsupported) {
		t.Fatal("a real failure is not an old service")
	}
	assertNotLogged(t, c, dir, testTSKey, testTSLoginURL)
}

func TestIPCTailscaleNeedsTokenAndMethod(t *testing.T) {
	var calls atomic.Int32
	ops := TailscaleOps{
		Status: func(context.Context) ncommander.NCShareTailscaleStatus {
			calls.Add(1)
			return ncommander.NCShareTailscaleStatus{}
		},
		Login:  func(context.Context, string, func(string) error) (string, error) { calls.Add(1); return "", nil },
		Funnel: func(context.Context, func(string) error) (string, error) { calls.Add(1); return "", nil },
		Logout: func(context.Context) error { calls.Add(1); return nil },
	}
	c, dir := tailscaleDaemon(t, ops)
	base, err := ipcBaseURL(dir)
	if err != nil {
		t.Fatal(err)
	}
	for path, method := range map[string]string{"status": "GET", "login": "POST", "funnel": "POST", "logout": "POST"} {
		wrong := "GET"
		if method == "GET" {
			wrong = "POST"
		}
		for _, tc := range []struct {
			method, token string
			want          int
		}{{method, "", 401}, {method, "wrong", 401}, {wrong, c.token, 405}} {
			req, _ := http.NewRequest(tc.method, base+"/v1/tailscale/"+path, nil)
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			resp, err := c.httpClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != tc.want {
				t.Errorf("%s %s token=%t: %d, want %d", tc.method, path, tc.token != "", resp.StatusCode, tc.want)
			}
		}
	}
	if calls.Load() != 0 {
		t.Fatal("a refused request reached Tailscale")
	}
}

func TestIPCTailscaleLoginOutlivesSharedLimitAndCancel(t *testing.T) {
	ops := fakeTailscaleOps()
	ctxErr := make(chan error, 1)
	entered := make(chan struct{}, 4)
	ops.Login = func(ctx context.Context, _ string, _ func(string) error) (string, error) {
		entered <- struct{}{}
		time.Sleep(500 * time.Millisecond)
		select {
		case ctxErr <- ctx.Err():
		default:
		}
		return "connected", nil
	}
	status := ops.Status
	ops.Status = func(ctx context.Context) ncommander.NCShareTailscaleStatus {
		time.Sleep(500 * time.Millisecond)
		return status(ctx)
	}
	c, _ := tailscaleDaemon(t, ops)
	if c.loginClient.Timeout != 40*time.Second ||
		c.loginClient.Transport.(*http.Transport).ResponseHeaderTimeout != 40*time.Second {
		t.Fatal("login limit must be 40s")
	}
	if c.httpClient.Timeout != 20*time.Second {
		t.Fatal("shared limit changed")
	}
	c.httpClient.Timeout = 100 * time.Millisecond
	c.httpClient.Transport.(*http.Transport).ResponseHeaderTimeout = 100 * time.Millisecond

	if _, err := c.TailscaleStatus(context.Background()); err == nil {
		t.Fatal("the shortened shared limit is not in effect")
	}
	res, err := c.TailscaleLogin(context.Background(), "")
	if err != nil || res.Result != "connected" {
		t.Fatalf("login = %+v, %v", res, err)
	}
	<-ctxErr
	<-entered

	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-entered; cancel() }()
	if _, err := c.TailscaleLogin(ctx, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled call = %v", err)
	}
	if err := <-ctxErr; err != nil {
		t.Fatalf("ending the request aborted the login: %v", err)
	}
}

func TestIPCTailscaleOlderService(t *testing.T) {
	dir, err := os.MkdirTemp("", "ts")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	tok, err := LoadOrCreateIPCToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewIPCServer(nil, dir, tok)
	srv.SetTailscaleOps(TailscaleOps{}) // no routes, as before these calls existed
	if err := srv.Start(0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Stop(context.Background()) })
	c, err := NewIPCClientFromDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	_, e1 := c.TailscaleStatus(ctx)
	_, e2 := c.TailscaleLogin(ctx, testTSKey)
	_, e3 := c.TailscaleFunnel(ctx)
	e4 := c.TailscaleLogout(ctx)
	for i, err := range []error{e1, e2, e3, e4} {
		if !errors.Is(err, ErrTailscaleUnsupported) {
			t.Errorf("call %d = %v", i, err)
		}
	}
}

// The service has no desktop: only the wrappers may start a browser, and the
// server's handlers pass their own opener.
func TestTailscaleServiceNeverStartsBrowser(t *testing.T) {
	read := func(p string) string {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(raw), "\r\n", "\n")
	}
	src := read(filepath.Join("..", "ncommander", "ncshare_tailscale.go"))
	for _, name := range []string{"func EnableTailscaleFunnelWith(", "func LoginTailscaleWith("} {
		i := strings.Index(src, name)
		if i < 0 {
			t.Fatalf("%s missing", name)
		}
		body := src[i:]
		body = body[:strings.Index(body, "\n}\n")]
		if strings.Contains(body, "launchDefaultApp") || !strings.Contains(body, "open(") {
			t.Errorf("%s must use the given opener", name)
		}
	}
	server := read("ipc_server.go") + read("ipc_tailscale.go")
	for _, banned := range []string{"ncommander.LoginTailscale(", "ncommander.EnableTailscaleFunnel(", "OpenInDefaultBrowser"} {
		if strings.Contains(server, banned) {
			t.Errorf("server calls %s", banned)
		}
	}
}
