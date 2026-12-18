//go:build windows

package ncommander

import "testing"

// On Windows "C:" (and "C:x") is relative to the drive's current directory:
// filepath.Clean("C:") is "C:.", which used to pass the root guard, so
// Delete("D:") recursively deleted the process's working directory. Only
// validation runs here; nothing is deleted.
func TestValidateLocalDeleteTarget_RejectsDriveRelativePaths(t *testing.T) {
	for _, p := range []string{"C:", "D:", "c:", "C:.", "C:.\\", "C:windows", "D:sub\\x"} {
		if _, _, err := validateLocalDeleteTarget(p); err == nil {
			t.Errorf("validateLocalDeleteTarget(%q) = nil error, want rejected", p)
		}
	}
}
