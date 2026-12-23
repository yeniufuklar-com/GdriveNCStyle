package ncommander

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTransferEngine_MergeDuplicateFolders(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nc_merge_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	localFs := NewLocalFileSource()
	engine := NewTransferEngine(func(level, msg string) {
		t.Logf("[%s] %s", level, msg)
	}, nil)

	ctx := context.Background()

	// Create master folder (older)
	folder1 := filepath.Join(tempDir, "FolderA")
	_ = os.MkdirAll(folder1, 0755)
	fileInFolder1 := filepath.Join(folder1, "file1.txt")
	_ = os.WriteFile(fileInFolder1, []byte("Content in folder 1"), 0644)

	// Set older timestamp on folder1
	pastTime := time.Now().Add(-10 * time.Hour)
	_ = os.Chtimes(folder1, pastTime, pastTime)

	// Create duplicate folder (newer)
	folder2 := filepath.Join(tempDir, "FolderA_dup")
	_ = os.MkdirAll(folder2, 0755)
	fileInFolder2 := filepath.Join(folder2, "file2.txt")
	_ = os.WriteFile(fileInFolder2, []byte("Content in folder 2"), 0644)

	// Subfolder inside duplicate folder
	subFolder := filepath.Join(folder2, "sub")
	_ = os.MkdirAll(subFolder, 0755)
	fileInSub := filepath.Join(subFolder, "fileSub.txt")
	_ = os.WriteFile(fileInSub, []byte("Subfolder content"), 0644)

	res, err := engine.MergeDuplicateFolders(ctx, localFs, tempDir, []string{folder1, folder2})
	if err != nil {
		t.Fatalf("MergeDuplicateFolders failed: %v", err)
	}
	_ = res
}

func TestTransferEngine_DeduplicateFilesInDirectory(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nc_dedup_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	localFs := NewLocalFileSource()
	engine := NewTransferEngine(func(level, msg string) {
		t.Logf("[%s] %s", level, msg)
	}, nil)

	ctx := context.Background()

	// Case 1: Same size, different timestamp -> Newer kept, older deleted
	file1 := filepath.Join(tempDir, "doc.txt")
	_ = os.WriteFile(file1, []byte("Same length data 12345"), 0644)
	pastTime := time.Now().Add(-2 * time.Hour)
	_ = os.Chtimes(file1, pastTime, pastTime)

	file2 := filepath.Join(tempDir, "doc_dup.txt")
	_ = os.WriteFile(file2, []byte("Same length data 12345"), 0644)
	newTime := time.Now()
	_ = os.Chtimes(file2, newTime, newTime)

	res, err := engine.DeduplicateFilesInDirectory(ctx, localFs, tempDir, []string{file1, file2})
	if err != nil {
		t.Fatalf("DeduplicateFilesInDirectory error: %v", err)
	}

	if res.TotalScannedCount != 2 {
		t.Errorf("Expected 2 scanned files, got %d", res.TotalScannedCount)
	}
}

type mockFileSource struct {
	kind    FileSourceKind
	entries map[string][]FileEntry
	files   map[string][]byte
	stats   map[string]FileEntry
}

func (m *mockFileSource) Kind() FileSourceKind { return m.kind }
func (m *mockFileSource) List(ctx context.Context, p string) ([]FileEntry, error) {
	var active []FileEntry
	for _, ent := range m.entries[p] {
		if _, ok := m.stats[ent.FullPath]; ok {
			active = append(active, ent)
		}
	}
	return active, nil
}
func (m *mockFileSource) Stat(ctx context.Context, p string) (*FileEntry, error) {
	if entry, ok := m.stats[p]; ok {
		return &entry, nil
	}
	return nil, os.ErrNotExist
}
func (m *mockFileSource) Exists(ctx context.Context, p string) (bool, error) {
	_, ok := m.stats[p]
	return ok, nil
}
func (m *mockFileSource) CreateDirectory(ctx context.Context, p string) error      { return nil }
func (m *mockFileSource) RemoveEmptyDirectory(ctx context.Context, p string) error { return nil }
func (m *mockFileSource) RemoveEmptyDir(ctx context.Context, p string) error       { return nil }
func (m *mockFileSource) Delete(ctx context.Context, p string) error {
	if strings.HasPrefix(p, "id:") {
		id := strings.TrimPrefix(p, "id:")
		for k, v := range m.stats {
			if v.DriveID == id {
				delete(m.stats, k)
				delete(m.files, k)
				return nil
			}
		}
	}
	delete(m.stats, p)
	delete(m.files, p)
	return nil
}
func (m *mockFileSource) Rename(ctx context.Context, oldP string, newName string) error {
	if strings.HasPrefix(oldP, "id:") {
		id := strings.TrimPrefix(oldP, "id:")
		for k, v := range m.stats {
			if v.DriveID == id {
				v.Name = newName
				delete(m.stats, k)
				newPath := "/" + newName
				v.FullPath = newPath
				m.stats[newPath] = v
				return nil
			}
		}
	}
	if entry, ok := m.stats[oldP]; ok {
		entry.Name = newName
		delete(m.stats, oldP)
		newPath := filepath.Join(filepath.Dir(oldP), newName)
		entry.FullPath = newPath
		m.stats[newPath] = entry
	}
	return nil
}
func (m *mockFileSource) GetContent(ctx context.Context, p string) (string, error) {
	return string(m.files[p]), nil
}
func (m *mockFileSource) SaveContent(ctx context.Context, p string, c string) error {
	m.files[p] = []byte(c)
	return nil
}
func (m *mockFileSource) OpenDefault(ctx context.Context, p string) error { return nil }
func (m *mockFileSource) Download(ctx context.Context, remotePath string, target io.Writer, progress func(transferred int64, total int64)) error {
	if id, ok := strings.CutPrefix(remotePath, "id:"); ok {
		for p, entry := range m.stats {
			if entry.DriveID == id {
				remotePath = p
			}
		}
	}
	if data, ok := m.files[remotePath]; ok {
		_, err := target.Write(data)
		return err
	}
	return nil
}
func (m *mockFileSource) Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(transferred int64, total int64)) error {
	data, err := io.ReadAll(source)
	if err != nil {
		return err
	}
	m.files[remotePath] = data
	return nil
}

func TestMergeDuplicateFolders_MockGDrive(t *testing.T) {
	now := time.Now()
	olderTime := now.Add(-5 * time.Hour)
	newerTime := now.Add(-1 * time.Hour)

	mockSrc := &mockFileSource{
		kind:    SourceGDrive,
		entries: make(map[string][]FileEntry),
		files:   make(map[string][]byte),
		stats:   make(map[string]FileEntry),
	}

	// Two folders with IDENTICAL name "Projects" in the root directory (allowed in GDrive)
	folder1 := FileEntry{
		Name:        "Projects",
		FullPath:    "/Projects_1",
		IsDir:       true,
		DriveID:     "id_proj_old",
		ModifiedUtc: &olderTime,
		ModTimeStr:  olderTime.Format("2006-01-02 15:04:05"),
	}
	folder2 := FileEntry{
		Name:        "Projects",
		FullPath:    "/Projects_2",
		IsDir:       true,
		DriveID:     "id_proj_new",
		ModifiedUtc: &newerTime,
		ModTimeStr:  newerTime.Format("2006-01-02 15:04:05"),
	}

	mockSrc.entries["/"] = []FileEntry{folder1, folder2}
	mockSrc.stats[folder1.FullPath] = folder1
	mockSrc.stats[folder2.FullPath] = folder2

	// Inside older folder: fileA
	fileA := FileEntry{
		Name:        "fileA.txt",
		FullPath:    "/Projects_1/fileA.txt",
		IsDir:       false,
		Size:        100,
		DriveID:     "id_file_a",
		Md5Checksum: "md5_a",
		ModifiedUtc: &olderTime,
	}
	mockSrc.entries["/Projects_1"] = []FileEntry{fileA}
	mockSrc.stats[fileA.FullPath] = fileA
	// Real content matching the declared size: moves are now MD5/byte-count verified.
	mockSrc.files[fileA.FullPath] = []byte(strings.Repeat("a", 100))

	// Inside newer folder: fileB
	fileB := FileEntry{
		Name:        "fileB.txt",
		FullPath:    "/Projects_2/fileB.txt",
		IsDir:       false,
		Size:        200,
		DriveID:     "id_file_b",
		Md5Checksum: "md5_b",
		ModifiedUtc: &newerTime,
	}
	mockSrc.entries["/Projects_2"] = []FileEntry{fileB}
	mockSrc.stats[fileB.FullPath] = fileB
	mockSrc.files[fileB.FullPath] = []byte(strings.Repeat("b", 200))

	engine := NewTransferEngine(func(level, msg string) {
		t.Logf("[%s] %s", level, msg)
	}, nil)

	ctx := context.Background()
	res, err := engine.MergeDuplicateFolders(ctx, mockSrc, "/", nil)
	if err != nil {
		t.Fatalf("MergeDuplicateFolders failed: %v", err)
	}

	if res.MasterFolderPath != "/Projects_1" {
		t.Errorf("Expected master folder to be /Projects_1, got %s", res.MasterFolderPath)
	}
	if len(res.DeletedFolders) != 1 || res.DeletedFolders[0] != "/Projects_2" {
		t.Errorf("Expected /Projects_2 to be deleted, got %v", res.DeletedFolders)
	}
}

func TestDeduplicateFiles_IdenticalMD5(t *testing.T) {
	now := time.Now()
	mockSrc := &mockFileSource{
		kind:    SourceGDrive,
		entries: make(map[string][]FileEntry),
		files:   make(map[string][]byte),
		stats:   make(map[string]FileEntry),
	}

	// Two files with identical name, identical size, identical timestamp, identical MD5
	file1 := FileEntry{
		Name:        "photo.jpg",
		FullPath:    "/photo_1.jpg",
		IsDir:       false,
		Size:        5000,
		DriveID:     "id_1",
		Md5Checksum: "same_md5_hash_123",
		ModifiedUtc: &now,
	}
	file2 := FileEntry{
		Name:        "photo.jpg",
		FullPath:    "/photo_2.jpg",
		IsDir:       false,
		Size:        5000,
		DriveID:     "id_2",
		Md5Checksum: "same_md5_hash_123",
		ModifiedUtc: &now,
	}

	mockSrc.entries["/"] = []FileEntry{file1, file2}
	mockSrc.stats[file1.FullPath] = file1
	mockSrc.stats[file2.FullPath] = file2

	engine := NewTransferEngine(func(level, msg string) {
		t.Logf("[%s] %s", level, msg)
	}, nil)

	ctx := context.Background()
	res, err := engine.DeduplicateFilesInDirectory(ctx, mockSrc, "/", nil)
	if err != nil {
		t.Fatalf("DeduplicateFilesInDirectory failed: %v", err)
	}

	if res.DeletedFilesCount != 1 {
		t.Errorf("Expected 1 deleted file, got %d", res.DeletedFilesCount)
	}
	if len(res.DeletedFiles) != 1 || res.DeletedFiles[0] != "/photo_2.jpg" {
		t.Errorf("Expected /photo_2.jpg to be deleted, got %v", res.DeletedFiles)
	}
}

func TestDeduplicateFiles_DifferentMD5(t *testing.T) {
	now := time.Now()
	mockSrc := &mockFileSource{
		kind:    SourceGDrive,
		entries: make(map[string][]FileEntry),
		files:   make(map[string][]byte),
		stats:   make(map[string]FileEntry),
	}

	// Two files with identical name, identical size, identical timestamp, BUT DIFFERENT MD5!
	file1 := FileEntry{
		Name:        "report.pdf",
		FullPath:    "/report_1.pdf",
		IsDir:       false,
		Size:        5000,
		DriveID:     "id_1",
		Md5Checksum: "hash_AAA",
		ModifiedUtc: &now,
	}
	file2 := FileEntry{
		Name:        "report.pdf",
		FullPath:    "/report_2.pdf",
		IsDir:       false,
		Size:        5000,
		DriveID:     "id_2",
		Md5Checksum: "hash_BBB",
		ModifiedUtc: &now,
	}

	mockSrc.entries["/"] = []FileEntry{file1, file2}
	mockSrc.stats[file1.FullPath] = file1
	mockSrc.stats[file2.FullPath] = file2

	engine := NewTransferEngine(func(level, msg string) {
		t.Logf("[%s] %s", level, msg)
	}, nil)

	ctx := context.Background()
	res, err := engine.DeduplicateFilesInDirectory(ctx, mockSrc, "/", nil)
	if err != nil {
		t.Fatalf("DeduplicateFilesInDirectory failed: %v", err)
	}

	if res.DeletedFilesCount != 0 {
		t.Errorf("Expected 0 deleted files (different hash should never delete), got %d", res.DeletedFilesCount)
	}
	if res.RenamedFilesCount != 1 {
		t.Errorf("Expected 1 renamed file, got %d", res.RenamedFilesCount)
	}
}

func TestDeduplicateFiles_DifferentSizes_Numbered(t *testing.T) {
	now := time.Now()
	mockSrc := &mockFileSource{
		kind:    SourceGDrive,
		entries: make(map[string][]FileEntry),
		files:   make(map[string][]byte),
		stats:   make(map[string]FileEntry),
	}

	// 3 files with identical name "video.mp4" but DIFFERENT SIZES (10MB, 20MB, 30MB)
	file1 := FileEntry{
		Name:        "video.mp4",
		FullPath:    "/video_1.mp4",
		IsDir:       false,
		Size:        10000000,
		DriveID:     "id_1",
		Md5Checksum: "md5_1",
		ModifiedUtc: &now,
	}
	t2 := now.Add(-1 * time.Hour)
	file2 := FileEntry{
		Name:        "video.mp4",
		FullPath:    "/video_2.mp4",
		IsDir:       false,
		Size:        20000000,
		DriveID:     "id_2",
		Md5Checksum: "md5_2",
		ModifiedUtc: &t2,
	}
	t3 := now.Add(-2 * time.Hour)
	file3 := FileEntry{
		Name:        "video.mp4",
		FullPath:    "/video_3.mp4",
		IsDir:       false,
		Size:        30000000,
		DriveID:     "id_3",
		Md5Checksum: "md5_3",
		ModifiedUtc: &t3,
	}

	mockSrc.entries["/"] = []FileEntry{file1, file2, file3}
	mockSrc.stats[file1.FullPath] = file1
	mockSrc.stats[file2.FullPath] = file2
	mockSrc.stats[file3.FullPath] = file3

	engine := NewTransferEngine(func(level, msg string) {
		t.Logf("[%s] %s", level, msg)
	}, nil)

	ctx := context.Background()
	res, err := engine.DeduplicateFilesInDirectory(ctx, mockSrc, "/", nil)
	if err != nil {
		t.Fatalf("DeduplicateFilesInDirectory failed: %v", err)
	}

	if res.DeletedFilesCount != 0 {
		t.Errorf("Expected 0 deleted files for different sizes, got %d", res.DeletedFilesCount)
	}
	if res.RenamedFilesCount != 2 {
		t.Errorf("Expected 2 renamed files (video (1).mp4 and video (2).mp4), got %d", res.RenamedFilesCount)
	}
}

func TestDeduplicateFiles_MissingMD5_DoesNotDelete(t *testing.T) {
	now := time.Now()
	mockSrc := &mockFileSource{
		kind:    SourceGDrive,
		entries: make(map[string][]FileEntry),
		files:   make(map[string][]byte),
		stats:   make(map[string]FileEntry),
	}

	// Two files with identical name, size, and timestamp, but empty Md5Checksum (unavailable MD5)
	file1 := FileEntry{
		Name:        "doc.pdf",
		FullPath:    "/doc_1.pdf",
		IsDir:       false,
		Size:        4096,
		DriveID:     "id_doc_1",
		Md5Checksum: "",
		ModifiedUtc: &now,
	}
	file2 := FileEntry{
		Name:        "doc.pdf",
		FullPath:    "/doc_2.pdf",
		IsDir:       false,
		Size:        4096,
		DriveID:     "id_doc_2",
		Md5Checksum: "",
		ModifiedUtc: &now,
	}

	mockSrc.entries["/"] = []FileEntry{file1, file2}
	mockSrc.stats[file1.FullPath] = file1
	mockSrc.stats[file2.FullPath] = file2

	engine := NewTransferEngine(func(level, msg string) {
		t.Logf("[%s] %s", level, msg)
	}, nil)

	res, err := engine.DeduplicateFilesInDirectory(context.Background(), mockSrc, "/", nil)
	if err != nil {
		t.Fatalf("DeduplicateFilesInDirectory failed: %v", err)
	}
	if res.DeletedFilesCount != 0 {
		t.Errorf("Expected 0 deleted files when MD5 cannot be verified, got %d", res.DeletedFilesCount)
	}
	if res.SkippedFilesCount != 1 {
		t.Errorf("Expected 1 skipped file when MD5 cannot be verified, got %d", res.SkippedFilesCount)
	}
}

func TestMergeAndDedup_BusyGuard(t *testing.T) {
	mockSrc := &mockFileSource{
		kind:    SourceLocal,
		entries: make(map[string][]FileEntry),
		files:   make(map[string][]byte),
		stats:   make(map[string]FileEntry),
	}
	engine := NewTransferEngine(nil, nil)
	engine.isRunning.Store(true)
	defer engine.isRunning.Store(false)

	if _, err := engine.MergeDuplicateFolders(context.Background(), mockSrc, "/", nil); err == nil {
		t.Errorf("Expected MergeDuplicateFolders to return busy error when transfer is running")
	}
	if _, err := engine.DeduplicateFilesInDirectory(context.Background(), mockSrc, "/", nil); err == nil {
		t.Errorf("Expected DeduplicateFilesInDirectory to return busy error when transfer is running")
	}
}

func TestManager_InvalidateAllGDriveCaches(t *testing.T) {
	mgr := NewManager(nil, nil, nil)
	mgr.gdriveSource.SetFolderCache("/RootFolder", "id_root_1", 10*time.Minute)
	accSrc := mgr.RegisterGDriveAccount("acc2", "user2@example.com", nil)
	accSrc.SetFolderCache("/Acc2Folder", "id_acc2_1", 10*time.Minute)

	mgr.InvalidateAllGDriveCaches()

	if _, ok := mgr.gdriveSource.GetFolderCache("/RootFolder"); ok {
		t.Errorf("Expected default GDrive cache to be invalidated")
	}
	if _, ok := accSrc.GetFolderCache("/Acc2Folder"); ok {
		t.Errorf("Expected secondary GDrive account cache to be invalidated")
	}
}

