//go:build windows

package shareservice

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"gdrive_mirror_wails/pkg/fsutil"
)

func listenIPC(dataDir string, preferredPort int) (net.Listener, func(), error) {
	if preferredPort < 0 || preferredPort > 65535 {
		preferredPort = 0
	}
	addr := fmt.Sprintf("127.0.0.1:%d", preferredPort)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		// Fallback to dynamic loopback port if preferred port is busy
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, nil, fmt.Errorf("Windows IPC dinleyicisi açılamadı: %w", err)
		}
	}

	epPath := ipcEndpointPath(dataDir)
	_ = os.MkdirAll(filepath.Dir(epPath), 0o700)
	ep := windowsIPCEndpoint{
		Addr: ln.Addr().String(),
		PID:  os.Getpid(),
	}
	raw, _ := json.Marshal(ep)
	if err := fsutil.WriteFileAtomic(epPath, raw, 0o600); err != nil {
		_ = ln.Close()
		return nil, nil, err
	}

	cleanup := func() {
		_ = os.Remove(epPath)
	}
	return ln, cleanup, nil
}

func readWindowsEndpoint(dataDir string) (string, error) {
	epPath := ipcEndpointPath(dataDir)
	data, err := os.ReadFile(epPath)
	if err != nil {
		return "", err
	}
	var ep windowsIPCEndpoint
	if err := json.Unmarshal(data, &ep); err != nil {
		return "", err
	}
	if strings.TrimSpace(ep.Addr) == "" {
		return "", os.ErrNotExist
	}
	return ep.Addr, nil
}

func dialIPC(ctx context.Context, dataDir string) (net.Conn, string, error) {
	addr, err := readWindowsEndpoint(dataDir)
	if err != nil {
		return nil, "", err
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, "", err
	}
	return conn, "http://" + addr, nil
}

func ipcBaseURL(dataDir string) (string, error) {
	addr, err := readWindowsEndpoint(dataDir)
	if err != nil {
		return "", err
	}
	return "http://" + addr, nil
}
