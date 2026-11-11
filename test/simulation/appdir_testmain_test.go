package simulation

import (
	"fmt"
	"os"
	"testing"

	"gdrive_mirror_wails/pkg/appdir"
)

// TestMain pins the application data directory to a temporary folder before
// any test runs, so no test can resolve, create or write the real data
// directory (build/bin or ~/.config/GDriveTools), even when the test
// binary's directory is not writable.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "gdt_simulation_test_data_*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "TestMain: MkdirTemp:", err)
		os.Exit(2)
	}
	restore := appdir.Override(dir)
	code := m.Run()
	restore()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
