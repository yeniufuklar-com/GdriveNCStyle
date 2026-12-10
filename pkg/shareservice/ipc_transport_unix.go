//go:build !windows

package shareservice

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

func listenIPC(dataDir string, _ int) (net.Listener, func(), error) {
	sockPath := ipcSocketPath(dataDir)
	if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
		return nil, nil, err
	}
	// Remove stale socket file if present
	if _, err := os.Lstat(sockPath); err == nil {
		// Check if another daemon is actively listening
		if conn, derr := net.DialTimeout("unix", sockPath, 300*time.Millisecond); derr == nil {
			_ = conn.Close()
			return nil, nil, fmt.Errorf("başka bir paylaşım servisi zaten dinliyor (%s)", sockPath)
		}
		_ = os.Remove(sockPath)
	}

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, nil, fmt.Errorf("unix IPC soketi açılamadı (%s): %w", sockPath, err)
	}
	_ = os.Chmod(sockPath, 0o600)

	cleanup := func() {
		_ = os.Remove(sockPath)
	}
	return ln, cleanup, nil
}

func dialIPC(ctx context.Context, dataDir string) (net.Conn, string, error) {
	sockPath := ipcSocketPath(dataDir)
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", sockPath)
	if err != nil {
		return nil, "", err
	}
	return conn, "http://localhost", nil
}

func ipcBaseURL(dataDir string) (string, error) {
	sockPath := ipcSocketPath(dataDir)
	if _, err := os.Stat(sockPath); err != nil {
		return "", err
	}
	return "http://localhost", nil
}
