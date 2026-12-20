package ncommander

import (
	"context"
	"errors"
	"io"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/cloudrelay"
)

type fakeRelayFS struct {
	kind          FileSourceKind
	downloadCalls atomic.Int32
	uploadCalls   atomic.Int32
	deleteCalls   atomic.Int32
	files         map[string]*FileEntry
}

func (f *fakeRelayFS) Kind() FileSourceKind { return f.kind }
func (f *fakeRelayFS) List(_ context.Context, _ string) ([]FileEntry, error) {
	return nil, nil
}
func (f *fakeRelayFS) Download(_ context.Context, p string, w io.Writer, _ func(int64, int64)) error {
	f.downloadCalls.Add(1)
	_, err := w.Write([]byte("local-fallback-bytes"))
	return err
}
func (f *fakeRelayFS) Upload(_ context.Context, r io.Reader, p string, _ int64, _ *time.Time, _ func(int64, int64)) error {
	f.uploadCalls.Add(1)
	data, _ := io.ReadAll(r)
	if f.files == nil {
		f.files = make(map[string]*FileEntry)
	}
	f.files[p] = &FileEntry{Name: extractBaseName(p), FullPath: p, Size: int64(len(data))}
	return nil
}
func (f *fakeRelayFS) Delete(_ context.Context, p string) error {
	f.deleteCalls.Add(1)
	delete(f.files, p)
	return nil
}
func (f *fakeRelayFS) CreateDirectory(_ context.Context, _ string) error      { return nil }
func (f *fakeRelayFS) RemoveEmptyDirectory(_ context.Context, _ string) error { return nil }
func (f *fakeRelayFS) Exists(_ context.Context, p string) (bool, error) {
	_, ok := f.files[p]
	return ok, nil
}
func (f *fakeRelayFS) Stat(_ context.Context, p string) (*FileEntry, error) {
	e, ok := f.files[p]
	if !ok {
		return nil, os.ErrNotExist
	}
	return e, nil
}
func (f *fakeRelayFS) Rename(_ context.Context, _, _ string) error       { return nil }
func (f *fakeRelayFS) GetContent(_ context.Context, _ string) (string, error) { return "", nil }
func (f *fakeRelayFS) SaveContent(_ context.Context, _, _ string) error  { return nil }
func (f *fakeRelayFS) OpenDefault(_ context.Context, _ string) error     { return nil }

type fakeCloudRelayBridge struct {
	enabled       bool
	maxConcurrent int
	calls         atomic.Int32
	copyFn        func(ctx context.Context, jobID string, task TransferTask, finalTargetDir, finalTargetName string, onProgress func(int64, int64)) error
}

func (b *fakeCloudRelayBridge) IsEnabled() bool    { return b.enabled }
func (b *fakeCloudRelayBridge) ProviderName() string { return "fake_relay" }
func (b *fakeCloudRelayBridge) MaxConcurrent() int {
	if b.maxConcurrent <= 0 {
		return 2
	}
	return b.maxConcurrent
}
func (b *fakeCloudRelayBridge) SupportsPair(src, tgt FileSource) bool {
	return (src.Kind() == SourceFTP && tgt.Kind() == SourceGDrive) ||
		(src.Kind() == SourceGDrive && tgt.Kind() == SourceFTP)
}
func (b *fakeCloudRelayBridge) HealthCheck(_ context.Context) (*cloudrelay.HealthStatus, error) {
	return &cloudrelay.HealthStatus{OK: b.enabled, Provider: "fake_relay", Version: "v1.68.0"}, nil
}
func (b *fakeCloudRelayBridge) CopyFile(ctx context.Context, jobID string, task TransferTask, finalTargetDir, finalTargetName string, onProgress func(int64, int64)) error {
	b.calls.Add(1)
	if b.copyFn != nil {
		return b.copyFn(ctx, jobID, task, finalTargetDir, finalTargetName, onProgress)
	}
	return nil
}

func TestTransferEngine_CloudRelayCopyAndProgress(t *testing.T) {
	src := &fakeRelayFS{kind: SourceFTP, files: map[string]*FileEntry{
		"/src/a.bin": {Name: "a.bin", FullPath: "/src/a.bin", Size: 1024},
	}}
	tgt := &fakeRelayFS{kind: SourceGDrive, files: map[string]*FileEntry{}}

	bridge := &fakeCloudRelayBridge{
		enabled: true,
		copyFn: func(_ context.Context, _ string, task TransferTask, targetDir, targetName string, onProgress func(int64, int64)) error {
			onProgress(512, 1024)
			onProgress(1024, 1024)
			tgt.files[joinPath(tgt.kind, targetDir, targetName)] = &FileEntry{Name: targetName, Size: 1024}
			return nil
		},
	}

	eng := NewTransferEngine(nil, nil)
	eng.SetCloudRelay(bridge)

	task := TransferTask{
		Op:         OpCopy,
		SourceFs:   src,
		SourcePath: "/src/a.bin",
		SourceName: "a.bin",
		TargetFs:   tgt,
		TargetDir:  "/dest",
		Size:       1024,
	}
	if err := eng.executeTask(context.Background(), 1, task, ConflictOverwrite); err != nil {
		t.Fatalf("executeTask failed: %v", err)
	}
	if bridge.calls.Load() != 1 {
		t.Errorf("expected 1 relay call, got %d", bridge.calls.Load())
	}
	if src.downloadCalls.Load() != 0 || tgt.uploadCalls.Load() != 0 {
		t.Errorf("expected 0 local stream calls, got download=%d upload=%d", src.downloadCalls.Load(), tgt.uploadCalls.Load())
	}
	if eng.processedBytes.Load() != 1024 {
		t.Errorf("processedBytes = %d, want 1024", eng.processedBytes.Load())
	}
}

func TestTransferEngine_CloudRelayMoveZeroLocalVerify(t *testing.T) {
	// 1. Matching target size -> source deleted with 0 Download calls
	src := &fakeRelayFS{kind: SourceFTP, files: map[string]*FileEntry{
		"/src/m.bin": {Name: "m.bin", FullPath: "/src/m.bin", Size: 2048},
	}}
	tgt := &fakeRelayFS{kind: SourceGDrive, files: map[string]*FileEntry{}}

	bridge := &fakeCloudRelayBridge{
		enabled: true,
		copyFn: func(_ context.Context, _ string, _ TransferTask, targetDir, targetName string, _ func(int64, int64)) error {
			tgt.files[joinPath(tgt.kind, targetDir, targetName)] = &FileEntry{Name: targetName, Size: 2048}
			return nil
		},
	}
	eng := NewTransferEngine(nil, nil)
	eng.SetCloudRelay(bridge)

	task := TransferTask{
		Op: OpMove, SourceFs: src, SourcePath: "/src/m.bin", SourceName: "m.bin",
		TargetFs: tgt, TargetDir: "/dest", Size: 2048,
	}
	if err := eng.executeTask(context.Background(), 1, task, ConflictOverwrite); err != nil {
		t.Fatalf("move executeTask failed: %v", err)
	}
	if src.downloadCalls.Load() != 0 {
		t.Errorf("expected 0 local downloads for move verification, got %d", src.downloadCalls.Load())
	}
	if src.deleteCalls.Load() != 1 {
		t.Errorf("expected source deleted once, got %d", src.deleteCalls.Load())
	}

	// 2. Mismatched target size -> source MUST be preserved and error returned
	src2 := &fakeRelayFS{kind: SourceFTP, files: map[string]*FileEntry{
		"/src/bad.bin": {Name: "bad.bin", FullPath: "/src/bad.bin", Size: 2048},
	}}
	tgt2 := &fakeRelayFS{kind: SourceGDrive, files: map[string]*FileEntry{}}
	bridge2 := &fakeCloudRelayBridge{
		enabled: true,
		copyFn: func(_ context.Context, _ string, _ TransferTask, targetDir, targetName string, _ func(int64, int64)) error {
			tgt2.files[joinPath(tgt2.kind, targetDir, targetName)] = &FileEntry{Name: targetName, Size: 1000} // wrong size!
			return nil
		},
	}
	eng2 := NewTransferEngine(nil, nil)
	eng2.SetCloudRelay(bridge2)
	task2 := TransferTask{
		Op: OpMove, SourceFs: src2, SourcePath: "/src/bad.bin", SourceName: "bad.bin",
		TargetFs: tgt2, TargetDir: "/dest", Size: 2048,
	}
	if err := eng2.executeTask(context.Background(), 1, task2, ConflictOverwrite); err == nil {
		t.Fatal("expected size mismatch error on move verification")
	}
	if src2.deleteCalls.Load() != 0 {
		t.Errorf("expected source preserved on size mismatch, got %d deletes", src2.deleteCalls.Load())
	}
}

func TestTransferEngine_CloudRelayNoSilentFallbackAndForceLocal(t *testing.T) {
	// 1. Relay error -> NO fallback to local Download
	src := &fakeRelayFS{kind: SourceFTP, files: map[string]*FileEntry{
		"/src/fail.bin": {Name: "fail.bin", FullPath: "/src/fail.bin", Size: 500},
	}}
	tgt := &fakeRelayFS{kind: SourceGDrive, files: map[string]*FileEntry{}}
	wantErr := errors.New("remote rclone disk/network error")
	bridge := &fakeCloudRelayBridge{
		enabled: true,
		copyFn: func(_ context.Context, _ string, _ TransferTask, _, _ string, _ func(int64, int64)) error {
			return wantErr
		},
	}

	eng := NewTransferEngine(nil, nil)
	eng.SetCloudRelay(bridge)
	task := TransferTask{
		Op: OpCopy, SourceFs: src, SourcePath: "/src/fail.bin", SourceName: "fail.bin",
		TargetFs: tgt, TargetDir: "/dest", Size: 500,
	}
	err := eng.executeTask(context.Background(), 1, task, ConflictOverwrite)
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected relay error %v, got %v", wantErr, err)
	}
	if src.downloadCalls.Load() != 0 || tgt.uploadCalls.Load() != 0 {
		t.Errorf("relay error must NOT fall back to local stream (download=%d, upload=%d)", src.downloadCalls.Load(), tgt.uploadCalls.Load())
	}

	// 2. ForceLocalTransfer: true -> bypasses relay and uses local streamCopyFile
	bridge.calls.Store(0)
	eng.mu.Lock()
	eng.activeJobID = "job_force_local"
	eng.activeJob = &TransferJob{ID: "job_force_local", ForceLocalTransfer: true}
	eng.mu.Unlock()

	if err := eng.executeTask(context.Background(), 1, task, ConflictOverwrite); err != nil {
		t.Fatalf("force-local executeTask failed: %v", err)
	}
	if bridge.calls.Load() != 0 {
		t.Errorf("expected relay bypassed when ForceLocalTransfer=true, got %d calls", bridge.calls.Load())
	}
	if src.downloadCalls.Load() != 1 || tgt.uploadCalls.Load() != 1 {
		t.Errorf("expected local stream used, got download=%d upload=%d", src.downloadCalls.Load(), tgt.uploadCalls.Load())
	}
}

func TestParseRelaySubmitRoots_JSONAndPlainPaths(t *testing.T) {
	src := &fakeRelayFS{
		kind: SourceFTP,
		files: map[string]*FileEntry{
			"/Windows/NETSISERP/9_0_66_0.rar": {Name: "9_0_66_0.rar", FullPath: "/Windows/NETSISERP/9_0_66_0.rar", Size: 12345},
			"/Windows/Docs":                   {Name: "Docs", FullPath: "/Windows/Docs", IsDir: true},
		},
	}

	rawItems := []string{
		`{"path":"/Windows/NETSISERP/9_0_66_0.rar","name":"9_0_66_0.rar","is_dir":false}`,
		`/Windows/Docs`,
	}

	roots := parseRelaySubmitRoots(context.Background(), src, rawItems)
	if len(roots) != 2 {
		t.Fatalf("expected 2 roots, got %d (%+v)", len(roots), roots)
	}
	if roots[0].Path != "Windows/NETSISERP/9_0_66_0.rar" || roots[0].Name != "9_0_66_0.rar" || roots[0].IsDir || roots[0].Size != 12345 {
		t.Fatalf("unexpected first root: %+v", roots[0])
	}
	if roots[1].Path != "Windows/Docs" || roots[1].Name != "Docs" || !roots[1].IsDir {
		t.Fatalf("unexpected second root: %+v", roots[1])
	}
}
