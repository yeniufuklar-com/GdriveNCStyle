package shareservice

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// OSStatus describes the OS-level service registration and runtime state.
type OSStatus struct {
	Installed        bool   `json:"installed"`
	Running          bool   `json:"running"`
	AutoStartEnabled bool   `json:"auto_start_enabled"`
	ServiceScope     string `json:"service_scope"` // "systemd-user", "systemd-system", "windows-scm", "unsupported"
	PID              int    `json:"pid,omitempty"`
}

// ServiceBinaryName returns the platform executable name of the headless service daemon.
func ServiceBinaryName() string {
	if runtime.GOOS == "windows" {
		return "GDriveToolsService.exe"
	}
	return "gdrivetools-service"
}

// FindServiceBinary locates the headless service executable next to the running binary,
// in build/bin (dev mode), or on PATH.
func FindServiceBinary() (string, error) {
	binName := ServiceBinaryName()

	if exe, err := os.Executable(); err == nil && exe != "" {
		cand := filepath.Join(filepath.Dir(exe), binName)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand, nil
		}
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			cand2 := filepath.Join(filepath.Dir(resolved), binName)
			if info, err := os.Stat(cand2); err == nil && !info.IsDir() {
				return cand2, nil
			}
		}
	}

	devCand := filepath.Join("build", "bin", binName)
	if info, err := os.Stat(devCand); err == nil && !info.IsDir() {
		if abs, aerr := filepath.Abs(devCand); aerr == nil {
			return abs, nil
		}
		return devCand, nil
	}

	if pathBin, err := exec.LookPath(binName); err == nil && strings.TrimSpace(pathBin) != "" {
		return pathBin, nil
	}

	return "", errors.New("servis yürütülebilir dosyası (" + binName + ") bulunamadı")
}
