package ncommander

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalDelete_FileOK(t *testing.T) {
	tempDir := t.TempDir()
	filePath := filepath.Join(tempDir, "testfile.txt")
	if err := os.WriteFile(filePath, []byte("data"), 0644); err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}

	src := NewLocalFileSource()
	ctx := context.Background()

	if err := src.Delete(ctx, filePath); err != nil {
		t.Fatalf("Delete failed on normal file: %v", err)
	}

	if _, err := os.Stat(filePath); !os.IsNotExist(err) {
		t.Fatalf("expected file to be deleted, but os.Stat returned: %v", err)
	}
}

func TestLocalDelete_NonEmptyDirRecursive(t *testing.T) {
	tempDir := t.TempDir()
	parentDir := filepath.Join(tempDir, "parent_folder")
	childDir := filepath.Join(parentDir, "child_folder")
	if err := os.MkdirAll(childDir, 0755); err != nil {
		t.Fatalf("failed to create child dir: %v", err)
	}
	childFile := filepath.Join(childDir, "child_file.txt")
	content := []byte("important user data")
	if err := os.WriteFile(childFile, content, 0644); err != nil {
		t.Fatalf("failed to create child file: %v", err)
	}
	parentFile := filepath.Join(parentDir, "parent_file.txt")
	if err := os.WriteFile(parentFile, []byte("parent data"), 0644); err != nil {
		t.Fatalf("failed to create parent file: %v", err)
	}

	src := NewLocalFileSource()
	ctx := context.Background()

	// Calling Delete on a non-empty directory must now recursively delete it
	err := src.Delete(ctx, parentDir)
	if err != nil {
		t.Fatalf("expected Delete on non-empty directory to succeed, but failed: %v", err)
	}

	// Verify directory and children are completely gone
	if _, statErr := os.Stat(parentDir); !os.IsNotExist(statErr) {
		t.Fatalf("parent dir still exists after Delete: %v", statErr)
	}
}

func TestLocalDelete_ChildSymlinkDoesNotDeleteTarget(t *testing.T) {
	tempDir := t.TempDir()

	// External target directory and file
	externalDir := filepath.Join(tempDir, "external")
	if err := os.MkdirAll(externalDir, 0755); err != nil {
		t.Fatalf("failed to create external dir: %v", err)
	}
	targetFile := filepath.Join(externalDir, "target_file.txt")
	targetContent := []byte("original target content outside parent")
	if err := os.WriteFile(targetFile, targetContent, 0644); err != nil {
		t.Fatalf("failed to create target file: %v", err)
	}

	// Parent folder with symlink pointing to external target
	parentDir := filepath.Join(tempDir, "parent_with_symlink")
	if err := os.MkdirAll(parentDir, 0755); err != nil {
		t.Fatalf("failed to create parent dir: %v", err)
	}
	linkPath := filepath.Join(parentDir, "symlink_to_target.txt")
	if err := os.Symlink(targetFile, linkPath); err != nil {
		t.Skipf("skipping symlink test: symlinks not permitted: %v", err)
	}

	src := NewLocalFileSource()
	ctx := context.Background()

	// Delete parent directory
	if err := src.Delete(ctx, parentDir); err != nil {
		t.Fatalf("failed to delete parent directory with symlink: %v", err)
	}

	// Parent dir should be deleted
	if _, err := os.Stat(parentDir); !os.IsNotExist(err) {
		t.Fatalf("parent dir still exists: %v", err)
	}

	// External target file MUST still exist and be completely intact
	gotData, err := os.ReadFile(targetFile)
	if err != nil {
		t.Fatalf("external target file was deleted when parent directory was removed: %v", err)
	}
	if string(gotData) != string(targetContent) {
		t.Fatalf("external target content changed: got %s, want %s", string(gotData), string(targetContent))
	}
}

func TestLocalDelete_DirSymlinkDoesNotDeleteTarget(t *testing.T) {
	tempDir := t.TempDir()

	realFolder := filepath.Join(tempDir, "real_folder")
	if err := os.MkdirAll(realFolder, 0755); err != nil {
		t.Fatalf("failed to create real folder: %v", err)
	}
	realFile := filepath.Join(realFolder, "nested.txt")
	content := []byte("data inside real folder")
	if err := os.WriteFile(realFile, content, 0644); err != nil {
		t.Fatalf("failed to write nested file: %v", err)
	}

	symlinkDir := filepath.Join(tempDir, "link_to_real_folder")
	if err := os.Symlink(realFolder, symlinkDir); err != nil {
		t.Skipf("skipping dir symlink test: symlinks not permitted: %v", err)
	}

	src := NewLocalFileSource()
	ctx := context.Background()

	// Delete the symlink to the directory
	if err := src.Delete(ctx, symlinkDir); err != nil {
		t.Fatalf("Delete on dir symlink failed: %v", err)
	}

	// Symlink should be removed
	if _, err := os.Lstat(symlinkDir); !os.IsNotExist(err) {
		t.Fatalf("symlink still exists after Delete: %v", err)
	}

	// Real folder and its contents MUST still exist intact!
	if _, err := os.Stat(realFolder); err != nil {
		t.Fatalf("real folder was deleted: %v", err)
	}
	readBack, err := os.ReadFile(realFile)
	if err != nil {
		t.Fatalf("file inside real folder was deleted: %v", err)
	}
	if string(readBack) != string(content) {
		t.Fatalf("file content mismatch: got %s, want %s", string(readBack), string(content))
	}
}

func TestLocalDelete_RootRefused(t *testing.T) {
	src := NewLocalFileSource()
	ctx := context.Background()

	tempDir := t.TempDir()
	vol := filepath.VolumeName(tempDir)

	rootCandidates := []string{
		"",
		".",
		"/",
		"\\",
	}
	if vol != "" {
		rootCandidates = append(rootCandidates, vol, vol+"\\", vol+"/")
	}

	for _, rootPath := range rootCandidates {
		err := src.Delete(ctx, rootPath)
		if err == nil {
			t.Errorf("expected Delete(%q) to be refused as root/volume, but got nil error", rootPath)
		}
	}
}

func TestLocalDelete_ProtectedSystemPaths(t *testing.T) {
	// Table tests for Windows
	winTests := []struct {
		path     string
		sysRoot  string
		homeDir  string
		expected bool
	}{
		{`C:\Windows`, `C:\Windows`, `C:\Users\TestUser`, true},
		{`c:\windows`, `C:\Windows`, `C:\Users\TestUser`, true},
		{`C:/Windows/`, `C:\Windows`, `C:\Users\TestUser`, true},
		{`C:\Program Files`, `C:\Windows`, `C:\Users\TestUser`, true},
		{`c:\program files`, `C:\Windows`, `C:\Users\TestUser`, true},
		{`C:\Program Files (x86)`, `C:\Windows`, `C:\Users\TestUser`, true},
		{`C:\ProgramData`, `C:\Windows`, `C:\Users\TestUser`, true},
		{`C:\Users`, `C:\Windows`, `C:\Users\TestUser`, true},
		{`C:\Users\TestUser`, `C:\Windows`, `C:\Users\TestUser`, true},
		{`c:\users\testuser`, `C:\Windows`, `C:\Users\TestUser`, true},
		{`C:\Windows\System32`, `C:\Windows`, `C:\Users\TestUser`, false},
		{`C:\Program Files\MyApp`, `C:\Windows`, `C:\Users\TestUser`, false},
		{`C:\Users\TestUser\Documents`, `C:\Windows`, `C:\Users\TestUser`, false},
		{`C:\MyData`, `C:\Windows`, `C:\Users\TestUser`, false},
	}

	for _, tt := range winTests {
		got := isProtectedSystemPathWithEnv(tt.path, "windows", tt.homeDir, tt.sysRoot)
		if got != tt.expected {
			t.Errorf("isProtectedSystemPathWithEnv(%q, windows) = %v; want %v", tt.path, got, tt.expected)
		}
	}

	// Table tests for Linux
	linuxTests := []struct {
		path     string
		homeDir  string
		expected bool
	}{
		{"/bin", "/home/testuser", true},
		{"/boot", "/home/testuser", true},
		{"/dev", "/home/testuser", true},
		{"/etc", "/home/testuser", true},
		{"/lib", "/home/testuser", true},
		{"/lib64", "/home/testuser", true},
		{"/proc", "/home/testuser", true},
		{"/root", "/home/testuser", true},
		{"/sbin", "/home/testuser", true},
		{"/sys", "/home/testuser", true},
		{"/usr", "/home/testuser", true},
		{"/var", "/home/testuser", true},
		{"/home", "/home/testuser", true},
		{"/opt", "/home/testuser", true},
		{"/home/testuser", "/home/testuser", true},
		{"/etc/nginx", "/home/testuser", false},
		{"/usr/local/bin", "/home/testuser", false},
		{"/home/testuser/projects", "/home/testuser", false},
		{"/tmp", "/home/testuser", false},
	}

	for _, tt := range linuxTests {
		got := isProtectedSystemPathWithEnv(tt.path, "linux", tt.homeDir, "")
		if got != tt.expected {
			t.Errorf("isProtectedSystemPathWithEnv(%q, linux) = %v; want %v", tt.path, got, tt.expected)
		}
	}

	// Table tests for Darwin (macOS)
	darwinTests := []struct {
		path     string
		homeDir  string
		expected bool
	}{
		{"/System", "/Users/testuser", true},
		{"/Applications", "/Users/testuser", true},
		{"/Library", "/Users/testuser", true},
		{"/Users", "/Users/testuser", true},
		{"/Users/testuser", "/Users/testuser", true},
		{"/private", "/Users/testuser", true},
		{"/private/etc", "/Users/testuser", true},
		{"/private/var", "/Users/testuser", true},
		{"/Applications/Notes.app", "/Users/testuser", false},
		{"/Users/testuser/Downloads", "/Users/testuser", false},
	}

	for _, tt := range darwinTests {
		got := isProtectedSystemPathWithEnv(tt.path, "darwin", tt.homeDir, "")
		if got != tt.expected {
			t.Errorf("isProtectedSystemPathWithEnv(%q, darwin) = %v; want %v", tt.path, got, tt.expected)
		}
	}

	// Delete on a protected path should be rejected
	src := NewLocalFileSource()
	ctx := context.Background()
	// Test on actual host OS protected paths
	homeDir, _ := os.UserHomeDir()
	if homeDir != "" {
		err := src.Delete(ctx, homeDir)
		if err == nil {
			t.Errorf("expected Delete(%q) on home directory to fail, but succeeded", homeDir)
		}
		if !strings.Contains(err.Error(), "korunan sistem") {
			t.Errorf("unexpected error message: %v", err)
		}
	}
}

func TestLocalDelete_ContextCancellation(t *testing.T) {
	tempDir := t.TempDir()
	parentDir := filepath.Join(tempDir, "cancellation_dir")
	if err := os.MkdirAll(parentDir, 0755); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}

	for i := 0; i < 10; i++ {
		p := filepath.Join(parentDir, filepath.Join(strings.Repeat("a", i), "file.txt"))
		_ = os.MkdirAll(filepath.Dir(p), 0755)
		_ = os.WriteFile(p, []byte("data"), 0644)
	}

	src := NewLocalFileSource()
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately

	err := src.Delete(ctx, parentDir)
	if err == nil {
		t.Fatalf("expected Delete with canceled context to fail, got nil")
	}
	if err != context.Canceled {
		t.Logf("got error on cancellation: %v", err)
	}
}
