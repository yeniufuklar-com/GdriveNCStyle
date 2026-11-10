package ncommander

// SFTP-specific hardening tests split out of hardening_c_test.go so that each
// commit of the hardening series builds and tests green on its own: these
// exercise SFTP source changes (preview limit, private temp open, rename
// validation) that landed together with the host key pinning work.

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gdrive_mirror_wails/pkg/config"
)

func TestHardening_SFTPGetContent_SizeLimit(t *testing.T) {
	src := startTestSFTPServer(t)
	dir := t.TempDir()

	small := filepath.Join(dir, "small.txt")
	_ = os.WriteFile(small, []byte("hello sftp"), 0644)
	got, err := src.GetContent(context.Background(), small)
	if err != nil || got != "hello sftp" {
		t.Fatalf("small GetContent = %q, %v", got, err)
	}

	big := filepath.Join(dir, "big.bin")
	f, _ := os.Create(big)
	_ = f.Truncate(10*1024*1024 + 1) // sparse, fast
	_ = f.Close()
	got, err = src.GetContent(context.Background(), big)
	if err == nil {
		t.Fatalf("GetContent over 10 MB must fail, got %d bytes", len(got))
	}
}

func TestHardening_SFTPOpenDefault_PrivateTempAndClosedFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a ':' file name on the server side and TMPDIR")
	}
	tmpRoot := t.TempDir()
	t.Setenv("TMPDIR", tmpRoot)
	capture := installOpenHook(t)
	src := startTestSFTPServer(t)

	serveDir := t.TempDir()
	evilName := `report:stream?.txt` // ':' would create an NTFS alternate data stream on Windows
	_ = os.WriteFile(filepath.Join(serveDir, evilName), []byte("evil payload"), 0644)
	_ = os.WriteFile(filepath.Join(serveDir, "doc.txt"), []byte("doc payload"), 0644)

	for _, name := range []string{evilName, "doc.txt", "doc.txt"} {
		if err := src.OpenDefault(context.Background(), path.Join(serveDir, name)); err != nil {
			t.Fatalf("OpenDefault(%q): %v", name, err)
		}
	}

	if len(capture.paths) != 3 {
		t.Fatalf("expected 3 launches, got %d", len(capture.paths))
	}
	want := []string{"evil payload", "doc payload", "doc payload"}
	for i, p := range capture.paths {
		dir := filepath.Dir(p)
		if filepath.Clean(dir) == filepath.Clean(os.TempDir()) {
			t.Errorf("launch %d: file placed directly in shared temp dir: %s", i, p)
		}
		if !strings.HasPrefix(filepath.Base(dir), "gdrivetools-open-") {
			t.Errorf("launch %d: expected private gdrivetools-open-* dir, got %s", i, dir)
		}
		if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0700 {
			t.Errorf("launch %d: private dir must be 0700: %v %v", i, fi, err)
		}
		base := filepath.Base(p)
		if strings.ContainsAny(base, `/\:*?"<>|`) || base == ".." || base == "." {
			t.Errorf("launch %d: unsanitized file name %q", i, base)
		}
		if capture.contents[i] != want[i] {
			t.Errorf("launch %d: content %q, want %q", i, capture.contents[i], want[i])
		}
		if capture.openAtFn[i] {
			t.Errorf("launch %d: file still open when the app was launched", i)
		}
	}
	if capture.paths[1] == capture.paths[2] {
		t.Errorf("each open must use a fresh unpredictable path, got %s twice", capture.paths[1])
	}
}

func TestHardening_RemoteRename_InvalidNames(t *testing.T) {
	src := startTestSFTPServer(t)
	dir := t.TempDir()
	f := filepath.Join(dir, "orig.txt")
	_ = os.WriteFile(f, []byte("x"), 0644)

	// FTP: validation happens before any connection attempt (port 1 is never dialed successfully).
	ftpSrc := NewFTPFileSource(config.RemoteServerProfile{Host: "127.0.0.1", Port: 1})
	defer ftpSrc.Close()

	// '\' is a valid name character on FTP/SFTP servers (see TestHardening2_Rename_*).
	for _, name := range []string{"", ".", "..", "a/b", "../up.txt"} {
		if err := src.Rename(context.Background(), f, name); err == nil {
			t.Errorf("SFTP Rename(%q) should fail", name)
		}
		if err := ftpSrc.Rename(context.Background(), "/x/orig.txt", name); err == nil || !strings.Contains(err.Error(), "ad") {
			t.Errorf("FTP Rename(%q) should fail validation, got %v", name, err)
		}
	}
	if _, err := os.Stat(f); err != nil {
		t.Fatalf("original must be untouched: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "up.txt")); !os.IsNotExist(err) {
		t.Errorf("rename escaped the directory")
	}
	// A valid SFTP rename still works.
	if err := src.Rename(context.Background(), f, "renamed.txt"); err != nil {
		t.Fatalf("valid SFTP rename failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "renamed.txt")); err != nil {
		t.Errorf("renamed file missing: %v", err)
	}
}
