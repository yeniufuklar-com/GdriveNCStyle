package main

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"testing"
)

// 2nd round, item 4: tokens/ holds OAuth refresh tokens; it must be created
// 0700, and an existing 0755 directory owned by the user is tightened.
// BootstrapEnvironment works next to the executable: the go-build temp dir of
// the test binary, never the real build/bin.
func TestBootstrapEnvironment_TokensDirPrivate(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("POSIX permissions only")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tokensDir := filepath.Join(filepath.Dir(exe), "tokens")
	app := isolateApp(t, NewApp())

	// Fresh creation.
	if err := os.RemoveAll(tokensDir); err != nil {
		t.Fatal(err)
	}
	app.BootstrapEnvironment()
	if fi, err := os.Stat(tokensDir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("new tokens dir: mode %v (err %v), want 0700", modeOf(fi), err)
	}

	// Existing, too open directory owned by the current user.
	if err := os.Chmod(tokensDir, 0o755); err != nil {
		t.Fatal(err)
	}
	app.BootstrapEnvironment()
	if fi, err := os.Stat(tokensDir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("existing 0755 tokens dir: mode %v (err %v), want 0700", modeOf(fi), err)
	}
}

func modeOf(fi os.FileInfo) os.FileMode {
	if fi == nil {
		return 0
	}
	return fi.Mode().Perm()
}
