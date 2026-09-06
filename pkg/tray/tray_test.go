package tray

import (
	"testing"
)

func TestLoword(t *testing.T) {
	val := uint32(0x12345678)
	low := loword(val)
	if low != 0x5678 {
		t.Errorf("Expected loword to be 0x5678, got 0x%X", low)
	}
}

func TestNewTrayManager(t *testing.T) {
	restored := false
	quitted := false

	tm := NewTrayManager(func() {
		restored = true
	}, func() {
		quitted = true
	})

	if tm == nil {
		t.Fatal("Expected NewTrayManager to return non-nil instance")
	}

	if tm.onRestore == nil || tm.onQuit == nil {
		t.Fatal("Expected callbacks to be set")
	}

	tm.onRestore()
	if !restored {
		t.Errorf("Expected restored to be true")
	}

	tm.onQuit()
	if !quitted {
		t.Errorf("Expected quitted to be true")
	}
}

func TestTray_SafeNoOpsWhenNotRunning(t *testing.T) {
	tm := NewTrayManager(func() {}, func() {})

	// Ensure calling methods before Start() does not panic
	tm.ShowNotification("Başlık", "Mesaj")
	tm.SetTooltip("Tooltip Metni")
	tm.Stop()

	// Verify safe behavior with extremely long strings (buffer protection)
	longTitle := string(make([]byte, 500))
	longMessage := string(make([]byte, 1000))
	tm.ShowNotification(longTitle, longMessage)
	tm.SetTooltip(longTitle)
}

