package ncommander

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalSource_GetDrivesAndRootList(t *testing.T) {
	drives := GetDrives()
	if len(drives) == 0 {
		t.Fatal("Expected at least 1 root drive/mount point")
	}

	for _, d := range drives {
		if d.FullPath == "" {
			t.Errorf("Expected non-empty FullPath for drive entry: %+v", d)
		}
		if !d.IsDir {
			t.Errorf("Expected IsDir to be true for drive entry: %+v", d)
		}
	}

	src := NewLocalFileSource()
	ctx := context.Background()

	// Listing ComputerRootPath should return GetDrives()
	rootEntries, err := src.List(ctx, ComputerRootPath)
	if err != nil {
		t.Fatalf("src.List(ComputerRootPath) failed: %v", err)
	}
	if len(rootEntries) != len(drives) {
		t.Errorf("Expected %d root entries, got %d", len(drives), len(rootEntries))
	}
}

func TestLocalSource_RemoveEmptyDirectory(t *testing.T) {
	src := NewLocalFileSource()
	ctx := context.Background()

	tmpDir := t.TempDir()
	emptySub := filepath.Join(tmpDir, "empty_sub")
	if err := os.Mkdir(emptySub, 0755); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}

	// 1. Removing empty dir should succeed
	if err := src.RemoveEmptyDirectory(ctx, emptySub); err != nil {
		t.Fatalf("RemoveEmptyDirectory on empty dir failed: %v", err)
	}
	if _, err := os.Stat(emptySub); !os.IsNotExist(err) {
		t.Fatalf("empty dir should have been removed")
	}

	// 2. Removing non-empty dir should fail and NOT delete contents
	nonEmptySub := filepath.Join(tmpDir, "non_empty_sub")
	if err := os.Mkdir(nonEmptySub, 0755); err != nil {
		t.Fatalf("failed to create dir: %v", err)
	}
	testFile := filepath.Join(nonEmptySub, "important.txt")
	if err := os.WriteFile(testFile, []byte("preserve me"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	err := src.RemoveEmptyDirectory(ctx, nonEmptySub)
	if err == nil {
		t.Fatalf("RemoveEmptyDirectory on non-empty dir should fail!")
	}

	// Verify file was NOT deleted
	data, rErr := os.ReadFile(testFile)
	if rErr != nil || string(data) != "preserve me" {
		t.Fatalf("file in non-empty dir was corrupted or deleted: %v", rErr)
	}
}

func TestLocalSource_AtomicUpload(t *testing.T) {
	src := NewLocalFileSource()
	ctx := context.Background()

	tmpDir := t.TempDir()
	targetFile := filepath.Join(tmpDir, "sub", "uploaded.txt")
	content := "Hello, atomic upload!"
	reader := strings.NewReader(content)
	now := time.Now().Add(-1 * time.Hour).Truncate(time.Second)

	err := src.Upload(ctx, reader, targetFile, int64(len(content)), &now, nil)
	if err != nil {
		t.Fatalf("Upload failed: %v", err)
	}

	readContent, err := src.GetContent(ctx, targetFile)
	if err != nil {
		t.Fatalf("GetContent failed: %v", err)
	}
	if readContent != content {
		t.Errorf("content mismatch: got %q, want %q", readContent, content)
	}

	stat, err := src.Stat(ctx, targetFile)
	if err != nil {
		t.Fatalf("Stat failed: %v", err)
	}
	if stat.Size != int64(len(content)) {
		t.Errorf("size mismatch: got %d, want %d", stat.Size, len(content))
	}
	if stat.ModifiedUtc == nil || stat.ModifiedUtc.Unix() != now.Unix() {
		t.Errorf("modTime mismatch: got %v, want %v", stat.ModifiedUtc, now)
	}
}

func TestLocalSource_Upload_RejectDirectory(t *testing.T) {
	src := NewLocalFileSource()
	ctx := context.Background()

	tmpDir := t.TempDir()
	targetDir := filepath.Join(tmpDir, "existing_folder")
	if err := os.Mkdir(targetDir, 0755); err != nil {
		t.Fatalf("Mkdir failed: %v", err)
	}

	content := "This should fail because target is a directory"
	err := src.Upload(ctx, strings.NewReader(content), targetDir, int64(len(content)), nil, nil)
	if err == nil {
		t.Fatalf("Upload to directory should return error, got nil")
	}
}

func TestLocalSource_Download_RejectDirectory(t *testing.T) {
	src := NewLocalFileSource()
	ctx := context.Background()

	tmpDir := t.TempDir()
	targetDir := filepath.Join(tmpDir, "dir_to_download")
	if err := os.Mkdir(targetDir, 0755); err != nil {
		t.Fatalf("Mkdir failed: %v", err)
	}

	var buf strings.Builder
	err := src.Download(ctx, targetDir, &buf, nil)
	if err == nil {
		t.Fatalf("Download on directory should return error, got nil")
	}
}

func TestLocalSource_RemoveEmptyDirectory_Root(t *testing.T) {
	src := NewLocalFileSource()
	ctx := context.Background()

	if err := src.RemoveEmptyDirectory(ctx, "/"); err == nil {
		t.Errorf("RemoveEmptyDirectory on root should fail")
	}
	if err := src.RemoveEmptyDirectory(ctx, ""); err == nil {
		t.Errorf("RemoveEmptyDirectory on empty path should fail")
	}
}

func TestLocalSource_AtomicUpload_SizeMismatchCleanup(t *testing.T) {
	src := NewLocalFileSource()
	ctx := context.Background()

	t.Run("ShortData_FailsAndCleansUp", func(t *testing.T) {
		tmpDir := t.TempDir()
		targetFile := filepath.Join(tmpDir, "incomplete_sub", "target.dat")

		shortData := "only 10 b"
		reader := strings.NewReader(shortData)
		expectedBytes := int64(100) // Expect 100 bytes, but only provide 9 bytes

		err := src.Upload(ctx, reader, targetFile, expectedBytes, nil, nil)
		if err == nil {
			t.Fatalf("expected error on size mismatch, got nil")
		}
		if !strings.Contains(err.Error(), "eksik yerel yazım") {
			t.Fatalf("unexpected error message: %v", err)
		}

		// Verify destination target file was never created
		if _, statErr := os.Stat(targetFile); !os.IsNotExist(statErr) {
			t.Fatalf("target file should not exist, statErr=%v", statErr)
		}

		// Verify temporary .gdrivetools-tmp-* file was cleaned up
		subDir := filepath.Dir(targetFile)
		entries, rErr := os.ReadDir(subDir)
		if rErr != nil {
			t.Fatalf("failed to read dir: %v", rErr)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".gdrivetools-tmp-") {
				t.Fatalf("found leftover temp file: %s", entry.Name())
			}
		}
	})

	t.Run("OverlengthData_FailsAndCleansUp", func(t *testing.T) {
		tmpDir := t.TempDir()
		targetFile := filepath.Join(tmpDir, "overlength_sub", "target.dat")

		longData := strings.Repeat("a", 200)
		reader := strings.NewReader(longData)
		expectedBytes := int64(100) // Expect 100 bytes, but provide 200 bytes

		err := src.Upload(ctx, reader, targetFile, expectedBytes, nil, nil)
		if err == nil {
			t.Fatalf("expected error on size mismatch, got nil")
		}
		if !strings.Contains(err.Error(), "eksik yerel yazım") {
			t.Fatalf("unexpected error message: %v", err)
		}

		// Verify destination target file was never created
		if _, statErr := os.Stat(targetFile); !os.IsNotExist(statErr) {
			t.Fatalf("target file should not exist, statErr=%v", statErr)
		}

		// Verify temporary .gdrivetools-tmp-* file was cleaned up
		subDir := filepath.Dir(targetFile)
		entries, rErr := os.ReadDir(subDir)
		if rErr != nil {
			t.Fatalf("failed to read dir: %v", rErr)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".gdrivetools-tmp-") {
				t.Fatalf("found leftover temp file: %s", entry.Name())
			}
		}
	})

	t.Run("ZeroByteFile_Succeeds", func(t *testing.T) {
		tmpDir := t.TempDir()
		targetFile := filepath.Join(tmpDir, "zero_sub", "empty.dat")

		err := src.Upload(ctx, strings.NewReader(""), targetFile, 0, nil, nil)
		if err != nil {
			t.Fatalf("zero-byte upload should succeed, got: %v", err)
		}

		st, statErr := os.Stat(targetFile)
		if statErr != nil {
			t.Fatalf("expected target file to exist: %v", statErr)
		}
		if st.Size() != 0 {
			t.Fatalf("expected 0 bytes, got %d", st.Size())
		}
	})

	t.Run("NegativeTotalBytes_UnknownSize_Succeeds", func(t *testing.T) {
		tmpDir := t.TempDir()
		targetFile := filepath.Join(tmpDir, "unknown_sub", "stream.dat")

		data := "streaming arbitrary content without known size"
		err := src.Upload(ctx, strings.NewReader(data), targetFile, -1, nil, nil)
		if err != nil {
			t.Fatalf("upload with -1 totalBytes should succeed, got: %v", err)
		}

		st, statErr := os.Stat(targetFile)
		if statErr != nil {
			t.Fatalf("expected target file to exist: %v", statErr)
		}
		if st.Size() != int64(len(data)) {
			t.Fatalf("expected %d bytes, got %d", len(data), st.Size())
		}
	})
}

