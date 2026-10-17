package ncommander

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestInspectZip(t *testing.T) {
	tmpDir := t.TempDir()
	zipPath := filepath.Join(tmpDir, "test.zip")

	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatalf("Failed to create zip: %v", err)
	}
	zw := zip.NewWriter(f)

	// Create 15 files to test full list parsing
	for i := 1; i <= 15; i++ {
		fw, cErr := zw.Create(fmt.Sprintf("file_%02d.txt", i))
		if cErr != nil {
			t.Fatalf("Failed to create entry: %v", cErr)
		}
		fw.Write([]byte("Hello Zip Archive Content!"))
	}
	zw.Close()
	f.Close()

	meta := InspectArchive(zipPath)
	if meta == nil {
		t.Fatalf("Expected non-nil ArchiveMetadata")
	}

	if meta.TotalFiles != 15 {
		t.Errorf("Expected 15 total files, got %d", meta.TotalFiles)
	}
	if len(meta.SampleFiles) != 15 {
		t.Errorf("Expected 15 sample files, got %d", len(meta.SampleFiles))
	}
	if meta.UncompressedSize <= 0 {
		t.Errorf("Expected positive uncompressed size")
	}
}

func TestInspectTarGz(t *testing.T) {
	tmpDir := t.TempDir()
	tarGzPath := filepath.Join(tmpDir, "test.tar.gz")

	f, err := os.Create(tarGzPath)
	if err != nil {
		t.Fatalf("Failed to create tar.gz: %v", err)
	}
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)

	for i := 1; i <= 5; i++ {
		content := []byte("Tar.gz file test payload")
		hdr := &tar.Header{
			Name: fmt.Sprintf("doc_%d.pdf", i),
			Mode: 0644,
			Size: int64(len(content)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("Failed to write tar header: %v", err)
		}
		tw.Write(content)
	}

	tw.Close()
	gw.Close()
	f.Close()

	meta := InspectArchive(tarGzPath)
	if meta == nil {
		t.Fatalf("Expected non-nil ArchiveMetadata for tar.gz")
	}

	if meta.TotalFiles != 5 {
		t.Errorf("Expected 5 total files, got %d", meta.TotalFiles)
	}
	if len(meta.SampleFiles) != 5 {
		t.Errorf("Expected 5 sample files, got %d", len(meta.SampleFiles))
	}
	if meta.HasMoreFiles {
		t.Errorf("Expected HasMoreFiles to be false for 5 files")
	}
}
