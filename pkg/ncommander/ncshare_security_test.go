package ncommander

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestResolveSafeSharePath_ValidPaths(t *testing.T) {
	tempDir := t.TempDir()
	subDir := filepath.Join(tempDir, "sub", "dir")
	if err := os.MkdirAll(subDir, 0755); err != nil {
		t.Fatalf("Failed to create subDir: %v", err)
	}
	testFile := filepath.Join(subDir, "doc.pdf")
	if err := os.WriteFile(testFile, []byte("test content"), 0644); err != nil {
		t.Fatalf("Failed to write test file: %v", err)
	}

	canonicalRoot, err := filepath.EvalSymlinks(tempDir)
	if err != nil {
		t.Fatalf("EvalSymlinks failed: %v", err)
	}

	tests := []struct {
		name     string
		relPath  string
		wantPath string
	}{
		{"root_empty", "", canonicalRoot},
		{"root_slash", "/", canonicalRoot},
		{"root_dot", ".", canonicalRoot},
		{"sub_dir", "sub/dir", filepath.Join(canonicalRoot, "sub", "dir")},
		{"sub_dir_leading_slash", "/sub/dir", filepath.Join(canonicalRoot, "sub", "dir")},
		{"existing_file", "sub/dir/doc.pdf", filepath.Join(canonicalRoot, "sub", "dir", "doc.pdf")},
		{"non_existent_file_in_existing_dir", "sub/dir/new.txt", filepath.Join(canonicalRoot, "sub", "dir", "new.txt")},
		{"non_existent_nested_file", "sub/newdir/nested.txt", filepath.Join(canonicalRoot, "sub", "newdir", "nested.txt")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveSafeSharePath(tempDir, tt.relPath)
			if err != nil {
				t.Fatalf("resolveSafeSharePath(%q) unexpected error: %v", tt.relPath, err)
			}
			if got != tt.wantPath {
				t.Errorf("resolveSafeSharePath(%q) = %q, want %q", tt.relPath, got, tt.wantPath)
			}
		})
	}
}

func TestResolveSafeSharePath_PathTraversal(t *testing.T) {
	tempDir := t.TempDir()

	traversalVectors := []string{
		"../secret.txt",
		"/../secret.txt",
		"dir/../../secret.txt",
		"dir/../..",
		"..",
		"....//....//etc/passwd",
		"foo/bar/../../../outside",
		"/sub/../../outside",
		"..//..//outside",
	}

	for _, vec := range traversalVectors {
		t.Run(vec, func(t *testing.T) {
			got, err := resolveSafeSharePath(tempDir, vec)
			if err == nil {
				t.Fatalf("Expected traversal error for %q, but got path %q", vec, got)
			}
			if !errors.Is(err, ErrPathTraversal) {
				t.Logf("Got error %v for vector %q (expected ErrPathTraversal or subtype)", err, vec)
			}
		})
	}
}

func TestResolveSafeSharePath_BackslashTraversal(t *testing.T) {
	tempDir := t.TempDir()

	backslashVectors := []string{
		"..\\secret.txt",
		"sub\\..\\..\\secret.txt",
		"\\..\\secret.txt",
		"dir\\..\\..\\outside",
	}

	for _, vec := range backslashVectors {
		t.Run(vec, func(t *testing.T) {
			got, err := resolveSafeSharePath(tempDir, vec)
			if err == nil {
				t.Fatalf("Expected backslash traversal error for %q, but got path %q", vec, got)
			}
		})
	}
}

func TestResolveSafeSharePath_NullBytesAndControlChars(t *testing.T) {
	tempDir := t.TempDir()

	illegalVectors := []struct {
		name string
		vec  string
	}{
		{"null_byte_extension", "file.txt\x00.png"},
		{"null_byte_only", "\x00"},
		{"null_byte_in_sub", "sub/\x00/file"},
		{"control_char_soh", "file\x01.txt"},
		{"control_char_us", "sub\x1f/file"},
	}

	for _, tt := range illegalVectors {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveSafeSharePath(tempDir, tt.vec)
			if err == nil {
				t.Fatalf("Expected error for vector with illegal character %q, but got path %q", tt.name, got)
			}
		})
	}
}

func TestResolveSafeSharePath_URLEncodedBypasses(t *testing.T) {
	tempDir := t.TempDir()

	encodedVectors := []string{
		"%2e%2e/secret.txt",
		"%2e%2e%2fsecret.txt",
		"%252e%252e/secret.txt", // double encoded ..
		"%2e%2e%5csecret.txt",   // encoded ..\
		"sub/%2e%2e/%2e%2e/root",
		"file.txt%00.png", // encoded null byte
	}

	for _, vec := range encodedVectors {
		t.Run(vec, func(t *testing.T) {
			got, err := resolveSafeSharePath(tempDir, vec)
			if err == nil {
				t.Fatalf("Expected error for URL-encoded traversal %q, but got path %q", vec, got)
			}
		})
	}
}

func TestResolveSafeSharePath_WindowsPrefixes(t *testing.T) {
	tempDir := t.TempDir()

	windowsVectors := []string{
		"C:/Windows/System32",
		"D:\\Data\\Secret",
		"//host/share/file",
		"\\\\host\\share\\file",
	}

	for _, vec := range windowsVectors {
		t.Run(vec, func(t *testing.T) {
			got, err := resolveSafeSharePath(tempDir, vec)
			if err == nil {
				t.Fatalf("Expected error for Windows prefix %q, but got path %q", vec, got)
			}
		})
	}
}

func TestResolveSafeSharePath_SymlinkEscapes(t *testing.T) {
	tempDir := t.TempDir()
	outsideDir := t.TempDir()

	// 1. Outside target file
	outsideFile := filepath.Join(outsideDir, "secret_host_file.txt")
	if err := os.WriteFile(outsideFile, []byte("super secret"), 0644); err != nil {
		t.Fatalf("Failed to write outside file: %v", err)
	}

	// 2. Symlink inside tempDir pointing to outsideFile
	symlinkToFile := filepath.Join(tempDir, "link_to_outside_file")
	if err := os.Symlink(outsideFile, symlinkToFile); err != nil {
		t.Skipf("Symlinks not supported on this platform/filesystem: %v", err)
	}

	// 3. Symlink inside tempDir pointing to outsideDir
	symlinkToDir := filepath.Join(tempDir, "link_to_outside_dir")
	if err := os.Symlink(outsideDir, symlinkToDir); err != nil {
		t.Skipf("Symlinks not supported on this platform/filesystem: %v", err)
	}

	// 4. Safe symlink inside tempDir pointing to another file inside tempDir
	insideFile := filepath.Join(tempDir, "inside_target.txt")
	if err := os.WriteFile(insideFile, []byte("inside"), 0644); err != nil {
		t.Fatalf("Failed to write inside file: %v", err)
	}
	symlinkSafe := filepath.Join(tempDir, "link_safe")
	if err := os.Symlink(insideFile, symlinkSafe); err != nil {
		t.Skipf("Symlinks not supported: %v", err)
	}

	t.Run("symlink_pointing_outside_file_forbidden", func(t *testing.T) {
		got, err := resolveSafeSharePath(tempDir, "link_to_outside_file")
		if err == nil {
			t.Fatalf("Expected ErrSymlinkEscapeForbidden, got path %q", got)
		}
		if !errors.Is(err, ErrSymlinkEscapeForbidden) {
			t.Errorf("Expected ErrSymlinkEscapeForbidden, got %v", err)
		}
	})

	t.Run("symlink_pointing_outside_dir_forbidden", func(t *testing.T) {
		got, err := resolveSafeSharePath(tempDir, "link_to_outside_dir")
		if err == nil {
			t.Fatalf("Expected ErrSymlinkEscapeForbidden, got path %q", got)
		}
		if !errors.Is(err, ErrSymlinkEscapeForbidden) {
			t.Errorf("Expected ErrSymlinkEscapeForbidden, got %v", err)
		}
	})

	t.Run("traverse_via_outside_symlink_dir_forbidden", func(t *testing.T) {
		got, err := resolveSafeSharePath(tempDir, "link_to_outside_dir/secret_host_file.txt")
		if err == nil {
			t.Fatalf("Expected ErrSymlinkEscapeForbidden, got path %q", got)
		}
		if !errors.Is(err, ErrSymlinkEscapeForbidden) {
			t.Errorf("Expected ErrSymlinkEscapeForbidden, got %v", err)
		}
	})

	t.Run("create_file_under_outside_symlink_dir_forbidden", func(t *testing.T) {
		got, err := resolveSafeSharePath(tempDir, "link_to_outside_dir/new_trojan.txt")
		if err == nil {
			t.Fatalf("Expected ErrSymlinkEscapeForbidden for new file under outside symlink, got path %q", got)
		}
		if !errors.Is(err, ErrSymlinkEscapeForbidden) {
			t.Errorf("Expected ErrSymlinkEscapeForbidden, got %v", err)
		}
	})

	t.Run("safe_inside_symlink_allowed", func(t *testing.T) {
		got, err := resolveSafeSharePath(tempDir, "link_safe")
		if err != nil {
			t.Fatalf("Unexpected error for safe inside symlink: %v", err)
		}
		canonicalInside, err := filepath.EvalSymlinks(insideFile)
		if err != nil {
			t.Fatalf("EvalSymlinks failed: %v", err)
		}
		if got != canonicalInside {
			t.Errorf("Expected resolved path %q, got %q", canonicalInside, got)
		}
	})
}

func TestCheckPermission_Matrix(t *testing.T) {
	readActions := []string{"info", "list", "files", "stat", "exists", "download", "get_content", "heartbeat"}
	dropAllowedWriteActions := []string{"upload", "upload_new", "mkdir"}
	dropForbiddenActions := []string{"upload_overwrite", "delete", "rmdir", "rename", "save_content"}
	allMutations := append(dropAllowedWriteActions, dropForbiddenActions...)

	t.Run("ro_permission", func(t *testing.T) {
		for _, act := range readActions {
			if err := checkPermission(NCSharePermRO, act); err != nil {
				t.Errorf("ro should allow %q, got: %v", act, err)
			}
		}
		for _, act := range allMutations {
			if err := checkPermission(NCSharePermRO, act); !errors.Is(err, ErrPermissionDenied) {
				t.Errorf("ro should deny %q, got: %v", act, err)
			}
		}
	})

	t.Run("drop_permission", func(t *testing.T) {
		for _, act := range readActions {
			if err := checkPermission(NCSharePermDrop, act); err != nil {
				t.Errorf("drop should allow read action %q, got: %v", act, err)
			}
		}
		for _, act := range dropAllowedWriteActions {
			if err := checkPermission(NCSharePermDrop, act); err != nil {
				t.Errorf("drop should allow %q, got: %v", act, err)
			}
		}
		for _, act := range dropForbiddenActions {
			if err := checkPermission(NCSharePermDrop, act); !errors.Is(err, ErrPermissionDenied) {
				t.Errorf("drop should deny %q, got: %v", act, err)
			}
		}
	})

	t.Run("rw_permission", func(t *testing.T) {
		allActions := append(readActions, allMutations...)
		for _, act := range allActions {
			if err := checkPermission(NCSharePermRW, act); err != nil {
				t.Errorf("rw should allow %q, got: %v", act, err)
			}
		}
	})

	t.Run("invalid_permission", func(t *testing.T) {
		err := checkPermission("invalid_perm", "list")
		if !errors.Is(err, ErrInvalidPermission) {
			t.Errorf("Expected ErrInvalidPermission, got: %v", err)
		}
	})
}

func TestVerifyPIN_RateLimiting(t *testing.T) {
	limiter := NewPINRateLimiter()
	limiter.window = 2 * time.Second
	limiter.lockoutDuration = 500 * time.Millisecond

	ipA := "192.168.1.50"
	ipB := "10.0.0.25"
	pin := "1234"
	salt := "test-salt-abc"
	pinHash := HashPIN(pin, salt)

	t.Run("no_pin_required", func(t *testing.T) {
		err := VerifyPIN(ipA, "", "", "", limiter)
		if err != nil {
			t.Fatalf("Expected nil when no PIN is required, got: %v", err)
		}
	})

	t.Run("missing_pin_when_required", func(t *testing.T) {
		err := VerifyPIN(ipA, "", pin, "", limiter)
		if !errors.Is(err, ErrPINRequired) {
			t.Fatalf("Expected ErrPINRequired, got: %v", err)
		}
	})

	t.Run("correct_plaintext_pin", func(t *testing.T) {
		err := VerifyPIN(ipA, pin, pin, "", limiter)
		if err != nil {
			t.Fatalf("Expected success for correct plaintext PIN, got: %v", err)
		}
	})

	t.Run("correct_hashed_pin", func(t *testing.T) {
		err := VerifyPIN(ipA, pin, pinHash, salt, limiter)
		if err != nil {
			t.Fatalf("Expected success for correct hashed PIN, got: %v", err)
		}
	})

	t.Run("rate_limiting_locks_out_after_5_failures", func(t *testing.T) {
		limiter.Reset(ipA)

		// 4 invalid attempts should return ErrInvalidPIN
		for i := 1; i <= 4; i++ {
			err := VerifyPIN(ipA, "wrong", pin, "", limiter)
			if !errors.Is(err, ErrInvalidPIN) {
				t.Fatalf("Attempt %d: expected ErrInvalidPIN, got: %v", i, err)
			}
			if limiter.IsLocked(ipA) {
				t.Fatalf("Attempt %d: IP should not be locked yet", i)
			}
		}

		// 5th attempt should lock out and return ErrPINLocked
		err := VerifyPIN(ipA, "wrong", pin, "", limiter)
		if !errors.Is(err, ErrPINLocked) {
			t.Fatalf("5th attempt: expected ErrPINLocked, got: %v", err)
		}
		if !limiter.IsLocked(ipA) {
			t.Fatalf("IP should be locked after 5 failed attempts")
		}

		// Subsequent attempt with even correct PIN should be rejected with ErrPINLocked
		err = VerifyPIN(ipA, pin, pin, "", limiter)
		if !errors.Is(err, ErrPINLocked) {
			t.Fatalf("Locked IP: expected ErrPINLocked even for correct PIN, got: %v", err)
		}

		// IP B should NOT be locked (IP isolation)
		err = VerifyPIN(ipB, pin, pin, "", limiter)
		if err != nil {
			t.Fatalf("IP B should not be affected by IP A lockout: %v", err)
		}

		// After lockoutDuration expires, lockout should clear
		time.Sleep(600 * time.Millisecond)
		if limiter.IsLocked(ipA) {
			t.Fatalf("Lockout should expire after lockout duration")
		}

		// Correct PIN should now succeed
		err = VerifyPIN(ipA, pin, pin, "", limiter)
		if err != nil {
			t.Fatalf("Expected success after lockout expiry, got: %v", err)
		}
	})
}
