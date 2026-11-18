//go:build e2e_ncshare

package ncshare_e2e

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"gdrive_mirror_wails/pkg/appdir"
)

var (
	e2eBaseAppDir  string
	e2eBaseWorkDir string
	e2eTransport   *hermeticHTTPTransport
)

// hermeticHTTPTransport intercepts all http.DefaultTransport traffic in E2E tests.
// Loopback hosts pass through to the underlying RoundTripper; external hosts are
// routed to the active per-test mock handler or rejected offline.
type hermeticHTTPTransport struct {
	base    http.RoundTripper
	mu      sync.RWMutex
	handler func(*http.Request) (*http.Response, error)
}

func (h *hermeticHTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	host := strings.ToLower(strings.TrimSpace(req.URL.Hostname()))
	if host == "127.0.0.1" || host == "localhost" || host == "::1" {
		return h.base.RoundTrip(req)
	}

	h.mu.RLock()
	fn := h.handler
	h.mu.RUnlock()
	if fn != nil {
		return fn(req)
	}
	return nil, fmt.Errorf("offline e2e guard: blocked unmocked external HTTP request to %s", req.URL.String())
}

func TestMain(m *testing.M) {
	tmpRoot, err := os.MkdirTemp("", "ncshare_e2e_root_*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "TestMain: MkdirTemp:", err)
		os.Exit(2)
	}

	homeDir := filepath.Join(tmpRoot, "home")
	xdgCfg := filepath.Join(tmpRoot, "xdg_config")
	xdgData := filepath.Join(tmpRoot, "xdg_data")
	localApp := filepath.Join(tmpRoot, "local_appdata")
	appData := filepath.Join(tmpRoot, "appdata")
	e2eBaseAppDir = filepath.Join(tmpRoot, "appdir")
	e2eBaseWorkDir = filepath.Join(tmpRoot, "work")

	for _, d := range []string{homeDir, xdgCfg, xdgData, localApp, appData, e2eBaseAppDir, e2eBaseWorkDir} {
		if mkErr := os.MkdirAll(d, 0o755); mkErr != nil {
			fmt.Fprintln(os.Stderr, "TestMain: MkdirAll:", mkErr)
			_ = os.RemoveAll(tmpRoot)
			os.Exit(2)
		}
	}

	origEnv := map[string]string{
		"HOME":            os.Getenv("HOME"),
		"XDG_CONFIG_HOME": os.Getenv("XDG_CONFIG_HOME"),
		"XDG_DATA_HOME":   os.Getenv("XDG_DATA_HOME"),
		"LOCALAPPDATA":    os.Getenv("LOCALAPPDATA"),
		"APPDATA":         os.Getenv("APPDATA"),
		"HTTP_PROXY":      os.Getenv("HTTP_PROXY"),
		"HTTPS_PROXY":     os.Getenv("HTTPS_PROXY"),
		"ALL_PROXY":       os.Getenv("ALL_PROXY"),
		"http_proxy":      os.Getenv("http_proxy"),
		"https_proxy":     os.Getenv("https_proxy"),
		"all_proxy":       os.Getenv("all_proxy"),
	}

	_ = os.Setenv("HOME", homeDir)
	_ = os.Setenv("XDG_CONFIG_HOME", xdgCfg)
	_ = os.Setenv("XDG_DATA_HOME", xdgData)
	_ = os.Setenv("LOCALAPPDATA", localApp)
	_ = os.Setenv("APPDATA", appData)
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		_ = os.Unsetenv(k)
	}

	restoreAppDir := appdir.Override(e2eBaseAppDir)
	defer restoreAppDir()

	origWd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "TestMain: Getwd:", err)
		_ = os.RemoveAll(tmpRoot)
		os.Exit(2)
	}
	if err := os.Chdir(e2eBaseWorkDir); err != nil {
		fmt.Fprintln(os.Stderr, "TestMain: Chdir:", err)
		_ = os.RemoveAll(tmpRoot)
		os.Exit(2)
	}

	origTransport := http.DefaultTransport
	e2eTransport = &hermeticHTTPTransport{base: origTransport}
	http.DefaultTransport = e2eTransport

	code := m.Run()

	http.DefaultTransport = origTransport
	_ = os.Chdir(origWd)
	for k, v := range origEnv {
		if v == "" {
			_ = os.Unsetenv(k)
		} else {
			_ = os.Setenv(k, v)
		}
	}
	_ = os.RemoveAll(tmpRoot)
	os.Exit(code)
}
