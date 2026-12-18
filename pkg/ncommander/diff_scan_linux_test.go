//go:build linux

package ncommander

// syscall.Mkfifo does not exist on Windows, so this test lives in a
// Linux-only file; otherwise the package's tests do not build there.

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestGenericScannerSkipsSpecialFiles(t *testing.T) {
	root := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(root, "pipe"), 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := NewTreeScanner(NewLocalFileSource()).Scan(context.Background(), root, nil)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if res.Skipped != 1 || res.Files != 1 {
		t.Fatalf("Skipped=%d Files=%d, want 1/1", res.Skipped, res.Files)
	}
	if got := res.SkippedPaths; len(got) != 1 || got["pipe"] != "special" {
		t.Fatalf("SkippedPaths = %v, want {pipe: special}", got)
	}
	if _, ok := res.Entries["pipe"]; ok {
		t.Fatal("FIFO must be skipped")
	}
}
