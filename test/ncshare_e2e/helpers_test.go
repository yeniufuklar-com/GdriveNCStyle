//go:build e2e_ncshare

package ncshare_e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/ncommander"
)

func boolPtr(v bool) *bool {
	return &v
}

func intPtr(v int) *int {
	return &v
}

// withIsolatedAppDir overrides appdir.Dir() for the duration of the test and restores e2eBaseAppDir.
func withIsolatedAppDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "appdir")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll appdir: %v", err)
	}
	restore := appdir.Override(dir)
	t.Cleanup(restore)
	return dir
}

// withMockHTTPTransport installs an offline mock HTTP RoundTripper for non-loopback requests.
func withMockHTTPTransport(t *testing.T, fn func(*http.Request) (*http.Response, error)) {
	t.Helper()
	e2eTransport.mu.Lock()
	prev := e2eTransport.handler
	e2eTransport.handler = fn
	e2eTransport.mu.Unlock()
	t.Cleanup(func() {
		e2eTransport.mu.Lock()
		e2eTransport.handler = prev
		e2eTransport.mu.Unlock()
	})
}

func newHTTPResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func newBytesHTTPResponse(status int, body []byte) *http.Response {
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(string(body))),
	}
}

// newTestHostManager creates an isolated NCShareHostManager using temp certDir and storagePath.
func newTestHostManager(t *testing.T, useTLS bool) *ncommander.NCShareHostManager {
	t.Helper()
	mgr := ncommander.NewNCShareHostManager()
	mgr.SetCertDir(t.TempDir())
	mgr.SetStoragePath(filepath.Join(t.TempDir(), "nc_shares.json"))
	mgr.SetUseTLS(useTLS)
	t.Cleanup(func() {
		_ = mgr.Close()
	})
	return mgr
}

// reserveFreeTCPPort discovers an available ephemeral TCP port on 0.0.0.0.
func reserveFreeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatalf("reserveFreeTCPPort: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func resolveSleepBin() string {
	if p, err := exec.LookPath("sleep"); err == nil && p != "" {
		return p
	}
	if _, err := os.Stat("/bin/sleep"); err == nil {
		return "/bin/sleep"
	}
	return "/usr/bin/sleep"
}

func cloudflaredBinFileName() string {
	if runtime.GOOS == "windows" {
		return "cloudflared.exe"
	}
	return "cloudflared"
}

// buildFakeCloudflaredScript builds a POSIX shell script emulating cloudflared CLI behavior.
// It resolves /bin/sleep (or /usr/bin/sleep) explicitly so it works even when PATH="".
func buildFakeCloudflaredScript(opts fakeCloudflaredOpts) string {
	sleepBin := resolveSleepBin()
	version := opts.Version
	if version == "" {
		version = "cloudflared version 2026.1.0 (built 2026-01-01)"
	}

	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	if opts.PIDFile != "" {
		fmt.Fprintf(&b, "printf '%%s\\n' \"$$\" > %q\n", opts.PIDFile)
	}
	if opts.ArgsLogFile != "" {
		fmt.Fprintf(&b, "printf '%%s\\n' \"$@\" > %q\n", opts.ArgsLogFile)
	}
	b.WriteString("if [ \"$1\" = \"--version\" ]; then\n")
	fmt.Fprintf(&b, "  printf '%%s\\n' %q\n", version)
	b.WriteString("  exit 0\n")
	b.WriteString("fi\n")

	if opts.ExitCode != 0 {
		fmt.Fprintf(&b, "printf '%%s\\n' %q >&2\n", "ERR mock cloudflared failed")
		fmt.Fprintf(&b, "exit %d\n", opts.ExitCode)
		return b.String()
	}
	if opts.HangForever {
		fmt.Fprintf(&b, "exec %s 60\n", sleepBin)
		return b.String()
	}
	if opts.DelayBeforeReady != "" {
		fmt.Fprintf(&b, "%s %s\n", sleepBin, opts.DelayBeforeReady)
	}
	if opts.StderrReadyLine != "" {
		fmt.Fprintf(&b, "printf '%%s\\n' %q >&2\n", opts.StderrReadyLine)
	}
	fmt.Fprintf(&b, "exec %s 60\n", sleepBin)
	return b.String()
}

type fakeCloudflaredOpts struct {
	Version          string
	ArgsLogFile      string
	PIDFile          string
	StderrReadyLine  string
	DelayBeforeReady string
	HangForever      bool
	ExitCode         int
}

func writeFakeCloudflaredToDir(t *testing.T, dir string, opts fakeCloudflaredOpts) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll %s: %v", dir, err)
	}
	binPath := filepath.Join(dir, cloudflaredBinFileName())
	script := buildFakeCloudflaredScript(opts)
	if err := os.WriteFile(binPath, []byte(script), 0o755); err != nil {
		t.Fatalf("WriteFile %s: %v", binPath, err)
	}
	return binPath
}

func readPIDFile(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("readPIDFile %s: %v", path, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("invalid pid in %s (%q): %v", path, string(data), err)
	}
	return pid
}

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func createTempShareDir(t *testing.T, files map[string][]byte) string {
	t.Helper()
	root := t.TempDir()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("MkdirAll %s: %v", full, err)
		}
		if err := os.WriteFile(full, content, 0o644); err != nil {
			t.Fatalf("WriteFile %s: %v", full, err)
		}
	}
	return root
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func sha256File(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("sha256File(%s): %v", path, err)
	}
	return sha256Hex(data)
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func indexOfString(list []string, target string) int {
	for i, s := range list {
		if s == target {
			return i
		}
	}
	return -1
}
