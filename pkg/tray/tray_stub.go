//go:build !windows

package tray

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

func (tm *TrayManager) ShowNotification(title string, message string) {}

func (tm *TrayManager) SetTooltip(tooltip string) {}
