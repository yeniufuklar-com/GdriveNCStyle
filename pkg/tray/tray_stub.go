//go:build !windows

package tray

type TrayManager struct{}

func NewTrayManager(onRestore func(), onQuit func()) *TrayManager {
	return &TrayManager{}
}

func (tm *TrayManager) Start() error {
	return nil
}

func (tm *TrayManager) Stop() {}

func (tm *TrayManager) ShowNotification(title string, message string) {}

func (tm *TrayManager) SetTooltip(tooltip string) {}
