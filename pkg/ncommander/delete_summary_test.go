package ncommander

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeFileSource implements FileSource for testing DeleteSummary in isolation
type fakeFileSource struct {
	kind           FileSourceKind
	statMap        map[string]*FileEntry
	listMap        map[string][]FileEntry
	listDelay      time.Duration
	delayOnlyPaths map[string]bool
}

func newFakeFileSource(kind FileSourceKind) *fakeFileSource {
	return &fakeFileSource{
		kind:           kind,
		statMap:        make(map[string]*FileEntry),
		listMap:        make(map[string][]FileEntry),
		delayOnlyPaths: make(map[string]bool),
	}
}

func (f *fakeFileSource) Kind() FileSourceKind { return f.kind }
func (f *fakeFileSource) List(ctx context.Context, path string) ([]FileEntry, error) {
	shouldDelay := f.listDelay > 0 && (len(f.delayOnlyPaths) == 0 || f.delayOnlyPaths[path])
	if shouldDelay {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(f.listDelay):
		}
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if entries, ok := f.listMap[path]; ok {
		return entries, nil
	}
	return nil, nil
}
func (f *fakeFileSource) Stat(ctx context.Context, path string) (*FileEntry, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if entry, ok := f.statMap[path]; ok {
		return entry, nil
	}
	return nil, os.ErrNotExist
}
func (f *fakeFileSource) Download(ctx context.Context, remotePath string, target io.Writer, progress func(int64, int64)) error {
	return nil
}
func (f *fakeFileSource) Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(int64, int64)) error {
	return nil
}
func (f *fakeFileSource) Delete(ctx context.Context, path string) error             { return nil }
func (f *fakeFileSource) CreateDirectory(ctx context.Context, path string) error     { return nil }
func (f *fakeFileSource) RemoveEmptyDirectory(ctx context.Context, path string) error { return nil }
func (f *fakeFileSource) Exists(ctx context.Context, path string) (bool, error)     { return true, nil }
func (f *fakeFileSource) Rename(ctx context.Context, oldPath, newName string) error { return nil }
func (f *fakeFileSource) GetContent(ctx context.Context, path string) (string, error) {
	return "", nil
}
func (f *fakeFileSource) SaveContent(ctx context.Context, path, content string) error {
	return nil
}
func (f *fakeFileSource) OpenDefault(ctx context.Context, path string) error { return nil }

func TestDeleteSummary_EmptyDirectory(t *testing.T) {
	fake := newFakeFileSource(SourceLocal)
	fake.statMap["/empty_folder"] = &FileEntry{
		Name:     "empty_folder",
		FullPath: "/empty_folder",
		IsDir:    true,
	}
	fake.listMap["/empty_folder"] = []FileEntry{}

	ctx := context.Background()
	summary, err := CalculateDeleteSummary(ctx, fake, []string{"/empty_folder"}, 0)
	if err != nil {
		t.Fatalf("CalculateDeleteSummary failed: %v", err)
	}

	if summary.HasNonEmpty {
		t.Errorf("expected HasNonEmpty=false, got true")
	}
	if summary.TotalFiles != 0 {
		t.Errorf("expected TotalFiles=0, got %d", summary.TotalFiles)
	}
	if summary.TotalDirs != 0 {
		t.Errorf("expected TotalDirs=0, got %d", summary.TotalDirs)
	}
	if summary.Truncated {
		t.Errorf("expected Truncated=false, got true")
	}
	if len(summary.Items) != 1 {
		t.Fatalf("expected 1 item summary, got %d", len(summary.Items))
	}
	if summary.Items[0].NonEmpty {
		t.Errorf("expected item.NonEmpty=false, got true")
	}
}

func TestDeleteSummary_NonEmptyDirectory(t *testing.T) {
	fake := newFakeFileSource(SourceLocal)
	fake.statMap["/parent"] = &FileEntry{
		Name:     "parent",
		FullPath: "/parent",
		IsDir:    true,
	}
	fake.listMap["/parent"] = []FileEntry{
		{Name: "file1.txt", FullPath: "/parent/file1.txt", IsDir: false, Size: 100},
		{Name: "sub", FullPath: "/parent/sub", IsDir: true},
	}
	fake.listMap["/parent/sub"] = []FileEntry{
		{Name: "file2.txt", FullPath: "/parent/sub/file2.txt", IsDir: false, Size: 250},
	}

	ctx := context.Background()
	summary, err := CalculateDeleteSummary(ctx, fake, []string{"/parent"}, 0)
	if err != nil {
		t.Fatalf("CalculateDeleteSummary failed: %v", err)
	}

	if !summary.HasNonEmpty {
		t.Errorf("expected HasNonEmpty=true, got false")
	}
	if summary.TotalFiles != 2 {
		t.Errorf("expected TotalFiles=2, got %d", summary.TotalFiles)
	}
	if summary.TotalDirs != 1 {
		t.Errorf("expected TotalDirs=1 (1 subfolder), got %d", summary.TotalDirs)
	}
	if summary.TotalBytes != 350 {
		t.Errorf("expected TotalBytes=350, got %d", summary.TotalBytes)
	}
	if len(summary.Items) != 1 {
		t.Fatalf("expected 1 item summary, got %d", len(summary.Items))
	}
	if !summary.Items[0].NonEmpty {
		t.Errorf("expected item.NonEmpty=true, got false")
	}
	if summary.Items[0].Files != 2 {
		t.Errorf("expected item.Files=2, got %d", summary.Items[0].Files)
	}
	if summary.Items[0].Dirs != 1 {
		t.Errorf("expected item.Dirs=1, got %d", summary.Items[0].Dirs)
	}
	if summary.Items[0].Bytes != 350 {
		t.Errorf("expected item.Bytes=350, got %d", summary.Items[0].Bytes)
	}
}

func TestDeleteSummary_SymlinkDirectoryNotEntered(t *testing.T) {
	fake := newFakeFileSource(SourceLocal)
	fake.statMap["/symlink_folder"] = &FileEntry{
		Name:      "symlink_folder",
		FullPath:  "/symlink_folder",
		IsDir:     true,
		IsSymlink: true,
		Size:      40,
	}
	// Even if listMap had entries, CalculateDeleteSummary MUST NOT call List on symlink folder
	fake.listMap["/symlink_folder"] = []FileEntry{
		{Name: "target_file.txt", FullPath: "/symlink_folder/target_file.txt", Size: 9999},
	}

	ctx := context.Background()
	summary, err := CalculateDeleteSummary(ctx, fake, []string{"/symlink_folder"}, 0)
	if err != nil {
		t.Fatalf("CalculateDeleteSummary failed: %v", err)
	}

	if summary.HasNonEmpty {
		t.Errorf("expected HasNonEmpty=false for symlink dir, got true")
	}
	if summary.TotalFiles != 1 {
		t.Errorf("expected TotalFiles=1 (symlink treated as 1 item/file), got %d", summary.TotalFiles)
	}
	if summary.TotalDirs != 0 {
		t.Errorf("expected TotalDirs=0 (symlink not entered), got %d", summary.TotalDirs)
	}
	if len(summary.Items) != 1 {
		t.Fatalf("expected 1 item summary, got %d", len(summary.Items))
	}
	if summary.Items[0].NonEmpty {
		t.Errorf("expected symlink folder NonEmpty=false, got true")
	}
}

func TestDeleteSummary_NestedSymlinkFolderNotEntered(t *testing.T) {
	fake := newFakeFileSource(SourceLocal)
	fake.statMap["/parent"] = &FileEntry{
		Name:     "parent",
		FullPath: "/parent",
		IsDir:    true,
	}
	fake.listMap["/parent"] = []FileEntry{
		{Name: "link_dir", FullPath: "/parent/link_dir", IsDir: true, IsSymlink: true, Size: 50},
	}
	fake.listMap["/parent/link_dir"] = []FileEntry{
		{Name: "nested.txt", FullPath: "/parent/link_dir/nested.txt", IsDir: false, Size: 1000},
	}

	ctx := context.Background()
	summary, err := CalculateDeleteSummary(ctx, fake, []string{"/parent"}, 0)
	if err != nil {
		t.Fatalf("CalculateDeleteSummary failed: %v", err)
	}

	// Symlink folder inside parent is counted as 1 file/item, not a subfolder to enter
	if summary.TotalFiles != 1 {
		t.Errorf("expected TotalFiles=1, got %d", summary.TotalFiles)
	}
	if summary.TotalDirs != 0 {
		t.Errorf("expected TotalDirs=0 (nested symlink dir was not traversed), got %d", summary.TotalDirs)
	}
	if summary.TotalBytes != 50 {
		t.Errorf("expected TotalBytes=50 (not 1000), got %d", summary.TotalBytes)
	}
}

func TestDeleteSummary_LimitExceededTruncated(t *testing.T) {
	fake := newFakeFileSource(SourceLocal)
	fake.statMap["/big_folder"] = &FileEntry{
		Name:     "big_folder",
		FullPath: "/big_folder",
		IsDir:    true,
	}

	var entries []FileEntry
	for i := 0; i < 20; i++ {
		entries = append(entries, FileEntry{
			Name:     fmt.Sprintf("file_%d.txt", i),
			FullPath: fmt.Sprintf("/big_folder/file_%d.txt", i),
			IsDir:    false,
			Size:     10,
		})
	}
	fake.listMap["/big_folder"] = entries

	ctx := context.Background()
	// Pass limit = 5
	summary, err := CalculateDeleteSummary(ctx, fake, []string{"/big_folder"}, 5)
	if err != nil {
		t.Fatalf("CalculateDeleteSummary failed: %v", err)
	}

	if !summary.Truncated {
		t.Errorf("expected Truncated=true when limit reached, got false")
	}
	if !summary.HasNonEmpty {
		t.Errorf("expected HasNonEmpty=true, got false")
	}
}

func TestDeleteSummary_ContextCancellation(t *testing.T) {
	fake := newFakeFileSource(SourceLocal)
	fake.statMap["/folder"] = &FileEntry{
		Name:     "folder",
		FullPath: "/folder",
		IsDir:    true,
	}

	// 1. Canceled context before start -> returns ctx.Err()
	ctxCancel, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := CalculateDeleteSummary(ctxCancel, fake, []string{"/folder"}, 0)
	if err != context.Canceled {
		t.Fatalf("expected context.Canceled when canceled before start, got %v", err)
	}

	// 2. Cancellation with partial data -> returns Truncated=true with nil error
	fake.listMap["/folder"] = []FileEntry{
		{Name: "file1.txt", FullPath: "/folder/file1.txt", IsDir: false, Size: 100},
		{Name: "sub", FullPath: "/folder/sub", IsDir: true},
	}
	// Simulate delay on listing "/folder/sub" so context cancels after finding non-empty /folder
	fake.delayOnlyPaths["/folder/sub"] = true
	fake.listDelay = 100 * time.Millisecond

	ctxTimeout, cancelTimeout := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancelTimeout()

	summary, err := CalculateDeleteSummary(ctxTimeout, fake, []string{"/folder"}, 0)
	if err != nil {
		t.Fatalf("expected nil error on partial data context timeout, got %v", err)
	}
	if !summary.Truncated {
		t.Errorf("expected Truncated=true on partial cancellation, got false")
	}
	if !summary.HasNonEmpty {
		t.Errorf("expected HasNonEmpty=true for partial data, got false")
	}
}

func TestDeleteSummary_LocalFilesystemIntegration(t *testing.T) {
	tempDir := t.TempDir()
	childDir := filepath.Join(tempDir, "child")
	_ = os.MkdirAll(childDir, 0755)
	file1 := filepath.Join(tempDir, "file1.txt")
	_ = os.WriteFile(file1, []byte("12345"), 0644)
	file2 := filepath.Join(childDir, "file2.txt")
	_ = os.WriteFile(file2, []byte("1234567890"), 0644)

	src := NewLocalFileSource()
	summary, err := CalculateDeleteSummary(context.Background(), src, []string{tempDir}, 0)
	if err != nil {
		t.Fatalf("local CalculateDeleteSummary failed: %v", err)
	}

	if !summary.HasNonEmpty {
		t.Errorf("expected HasNonEmpty=true, got false")
	}
	if summary.TotalFiles != 2 {
		t.Errorf("expected TotalFiles=2, got %d", summary.TotalFiles)
	}
	if summary.TotalDirs != 1 {
		t.Errorf("expected TotalDirs=1, got %d", summary.TotalDirs)
	}
	if summary.TotalBytes != 15 {
		t.Errorf("expected TotalBytes=15, got %d", summary.TotalBytes)
	}
}
