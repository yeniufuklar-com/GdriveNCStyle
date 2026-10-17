//go:build !windows

package tray

import (
	"os/exec"
	"runtime"
)

type TrayManager struct {
	onRestore func()
	onQuit    func()
}

func loword(l uint32) uint16 {
	return uint16(l & 0xffff)
}

func NewTrayManager(onRestore func(), onQuit func()) *TrayManager {
	return &TrayManager{
		onRestore: onRestore,
		onQuit:    onQuit,
	}
}

func (tm *TrayManager) Start() error {
	return nil
}

func (tm *TrayManager) Stop() {}

func (tm *TrayManager) ShowNotification(title string, message string) {
	if runtime.GOOS == "linux" {
		if path, err := exec.LookPath("notify-send"); err == nil && path != "" {
			_ = exec.Command(path, "-a", "GDrive Araçları", title, message).Start()
		}
	} else if runtime.GOOS == "darwin" {
		script := "display notification \"" + message + "\" with title \"" + title + "\""
		_ = exec.Command("osascript", "-e", script).Start()
	}
}

func (tm *TrayManager) SetTooltip(tooltip string) {}

// HasTraySupport returns whether the current OS platform has native system tray icon support.
func HasTraySupport() bool {
	return false
}

