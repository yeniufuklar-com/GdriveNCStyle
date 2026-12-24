package relayserver

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/cloudrelay"
)

type mockFile struct {
	entry RemoteEntry
	data  string
}

type mockBackend struct {
	mu            sync.Mutex
	remotes       map[string]map[string]mockFile // remote label -> relPath -> mockFile
	createdDirs   []string
	removedDirs   []string
	mkdirErrHook  func(dstLabel, relPath string) error
	active        atomic.Int32
	maxActive     atomic.Int32
	copyDelay     time.Duration
	copyErrHook   func(srcRel, dstRel string) error
	statDstHook   func(dstLabel, relPath string) (*RemoteEntry, bool, bool, error) // override if handled=true
	deleteErrHook func(srcLabel, relPath string) error
	onCopyStart   func(jobID string, srcRel string)
	afterCopy     func(srcRel, dstRel string) // runs after the target object was written
	afterCopyErr  func() error                // the written copy is reported as failed
	writing       map[string]int              // target key -> copies in flight
	duplicates    []string                    // Drive-like: concurrent creations of one name
	hashHook      func(ctx context.Context, label, relPath string) (string, error)
	hashCalls     []string // "label:relPath" of every FileMD5 call
	overlaps      []string // two copies writing one target at once
}

func newMockBackend() *mockBackend {
	return &mockBackend{
		remotes: make(map[string]map[string]mockFile),
	}
}

func (m *mockBackend) putFile(label, relPath string, size int64, md5 string, mod time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.remotes[label] == nil {
		m.remotes[label] = make(map[string]mockFile)
	}
	m.remotes[label][relPath] = mockFile{
		entry: RemoteEntry{
			Path:    relPath,
			Name:    baseNameFromRel(relPath),
			Size:    size,
			MD5:     md5,
			ModTime: mod,
		},
	}
}

func (m *mockBackend) hasFile(label, relPath string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.remotes[label][relPath]
	return ok
}

func (m *mockBackend) HealthCheck(_ context.Context) (*cloudrelay.HealthStatus, error) {
	return &cloudrelay.HealthStatus{OK: true, Provider: "relay_server", Version: "mock-1.0"}, nil
}

func (m *mockBackend) ListRecursive(_ context.Context, spec cloudrelay.RemoteSpec, rootPath string, onItem func(RemoteEntry) error) error {
	m.mu.Lock()
	var entries []RemoteEntry
	prefix := strings.Trim(rootPath, "/")
	if prefix != "" {
		prefix += "/"
	}
	for rel, f := range m.remotes[spec.Label] {
		if prefix == "" || strings.HasPrefix(rel, prefix) {
			entries = append(entries, f.entry)
		}
	}
	m.mu.Unlock()
	for _, e := range entries {
		if err := onItem(e); err != nil {
			return err
		}
	}
	return nil
}

func (m *mockBackend) Stat(_ context.Context, spec cloudrelay.RemoteSpec, relPath string) (*RemoteEntry, bool, error) {
	if m.statDstHook != nil {
		if e, ok, handled, err := m.statDstHook(spec.Label, relPath); handled {
			return e, ok, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	f, ok := m.remotes[spec.Label][relPath]
	if !ok {
		return nil, false, nil
	}
	cp := f.entry
	return &cp, true, nil
}

func (m *mockBackend) CopyFile(ctx context.Context, jobID string, _ int64, src, dst cloudrelay.RemoteSpec, srcRel, dstRel string, _ int64, onProgress func(cloudrelay.TransferProgress)) (int64, error) {
	cur := m.active.Add(1)
	for {
		prev := m.maxActive.Load()
		if cur <= prev || m.maxActive.CompareAndSwap(prev, cur) {
			break
		}
	}
	defer m.active.Add(-1)

	// A Drive target looks the name up when the copy starts: two copies that
	// both find nothing create two objects, two that write one name race.
	wkey := dst.Label + "/" + strings.ToLower(dstRel)
	m.mu.Lock()
	if m.writing == nil {
		m.writing = make(map[string]int)
	}
	_, existedAtStart := m.remotes[dst.Label][dstRel]
	if m.writing[wkey] > 0 {
		m.overlaps = append(m.overlaps, dstRel)
	}
	m.writing[wkey]++
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.writing[wkey]--
		m.mu.Unlock()
	}()

	if m.onCopyStart != nil {
		m.onCopyStart(jobID, srcRel)
	}
	if m.copyDelay > 0 {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(m.copyDelay):
		}
	}
	if m.copyErrHook != nil {
		if err := m.copyErrHook(srcRel, dstRel); err != nil {
			return 0, err
		}
	}

	m.mu.Lock()
	sf, ok := m.remotes[src.Label][srcRel]
	if !ok {
		m.mu.Unlock()
		return 0, errors.New("source missing in mock")
	}
	if m.remotes[dst.Label] == nil {
		m.remotes[dst.Label] = make(map[string]mockFile)
	}
	dstEntry := sf.entry
	dstEntry.Path = dstRel
	dstEntry.Name = baseNameFromRel(dstRel)
	if _, now := m.remotes[dst.Label][dstRel]; now && !existedAtStart {
		m.duplicates = append(m.duplicates, dstRel)
	}
	m.remotes[dst.Label][dstRel] = mockFile{entry: dstEntry}
	m.mu.Unlock()
	if m.afterCopy != nil {
		m.afterCopy(srcRel, dstRel)
	}
	if m.afterCopyErr != nil {
		if err := m.afterCopyErr(); err != nil {
			return 0, err
		}
	}

	if onProgress != nil {
		onProgress(cloudrelay.TransferProgress{Bytes: dstEntry.Size, Size: dstEntry.Size, Percentage: 100})
	}
	return 1001, nil
}

// FileMD5 fails unless a test says otherwise, like a file that cannot be read.
func (m *mockBackend) FileMD5(ctx context.Context, _ string, _ int64, spec cloudrelay.RemoteSpec, relPath string) (string, error) {
	m.mu.Lock()
	m.hashCalls = append(m.hashCalls, spec.Label+":"+relPath)
	m.mu.Unlock()
	if m.hashHook != nil {
		return m.hashHook(ctx, spec.Label, relPath)
	}
	return "", errors.New("hash unavailable")
}

func (m *mockBackend) DeleteFile(_ context.Context, spec cloudrelay.RemoteSpec, relPath string) error {
	if m.deleteErrHook != nil {
		if err := m.deleteErrHook(spec.Label, relPath); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.remotes[spec.Label], relPath)
	return nil
}

func (m *mockBackend) MakeDir(_ context.Context, spec cloudrelay.RemoteSpec, relPath string) error {
	if m.mkdirErrHook != nil {
		if err := m.mkdirErrHook(spec.Label, relPath); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.createdDirs = append(m.createdDirs, relPath)
	return nil
}

func (m *mockBackend) RemoveEmptyDir(_ context.Context, _ cloudrelay.RemoteSpec, relPath string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.removedDirs = append(m.removedDirs, relPath)
	return nil
}

func waitForJobStatus(t *testing.T, st *Store, jobID string, want string) *RelayJob {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		j, err := st.GetJob(jobID)
		if err == nil && j.Status == want {
			return j
		}
		time.Sleep(20 * time.Millisecond)
	}
	j, _ := st.GetJob(jobID)
	t.Fatalf("timed out waiting for job %s status=%s (got %+v)", jobID, want, j)
	return nil
}

func TestEngine_ServerScanAndVerifiedF6Move(t *testing.T) {
	st := openTestStore(t)
	key := testMasterKey(t)
	cipher, _ := NewEnvelopeCipher(key)
	mb := newMockBackend()
	mb.putFile("ftp-src", "folder/a.rar", 100, "aaa", time.Now())
	mb.putFile("ftp-src", "folder/sub/b.rar", 200, "bbb", time.Now())

	cfg := DefaultConfig()
	cfg.GlobalMaxConcurrent = 2
	cfg.MaxPerHost = 2
	eng := NewEngine(st, cipher, mb, cfg)
	if err := eng.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer eng.Stop()

	env := CredentialEnvelope{
		Src:     cloudrelay.RemoteSpec{Type: "ftp", Label: "ftp-src"},
		Dst:     cloudrelay.RemoteSpec{Type: "drive", Label: "gdrive-dst"},
		HostKey: "ftp://src:21",
	}
	blob, _ := cipher.Encrypt(env)
	job, _, err := st.CreateJob("pc-1", "PC 1", CreateJobRequest{
		OpType:         OpTypeMove,
		ConflictPolicy: ConflictOverwrite,
		ScanMode:       ScanModeServerScan,
		Roots:          []SubmitRootItem{{Path: "folder", Name: "folder", IsDir: true}},
		TargetDir:      "backups",
		Credentials:    env,
	}, blob, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	eng.Wake()

	done := waitForJobStatus(t, st, job.ID, JobStatusCompleted)
	if done.CompletedItems != 2 || done.HasCredentials {
		t.Fatalf("expected 2 completed items and shredded creds, got %+v", done)
	}
	if mb.hasFile("ftp-src", "folder/a.rar") || mb.hasFile("ftp-src", "folder/sub/b.rar") {
		t.Fatal("expected F6 sources to be deleted after verified copy")
	}
	if !mb.hasFile("gdrive-dst", "backups/folder/a.rar") || !mb.hasFile("gdrive-dst", "backups/folder/sub/b.rar") {
		t.Fatal("expected files copied to destination")
	}
}

func TestEngine_F6MoveNeverDeletesSourceOnVerifyMismatch(t *testing.T) {
	st := openTestStore(t)
	key := testMasterKey(t)
	cipher, _ := NewEnvelopeCipher(key)
	mb := newMockBackend()
	mb.putFile("src", "imp.rar", 500, "md5-good", time.Now())
	mb.statDstHook = func(dstLabel, relPath string) (*RemoteEntry, bool, bool, error) {
		if dstLabel == "dst" && relPath == "imp.rar" && mb.hasFile("dst", "imp.rar") {
			return &RemoteEntry{Path: relPath, Name: relPath, Size: 123, MD5: "md5-bad"}, true, true, nil
		}
		return nil, false, false, nil
	}

	eng := NewEngine(st, cipher, mb, DefaultConfig())
	if err := eng.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer eng.Stop()

	env := CredentialEnvelope{
		Src: cloudrelay.RemoteSpec{Type: "ftp", Label: "src"},
		Dst: cloudrelay.RemoteSpec{Type: "drive", Label: "dst"},
	}
	blob, _ := cipher.Encrypt(env)
	job, _, err := st.CreateJob("pc-1", "PC 1", CreateJobRequest{
		OpType:           OpTypeMove,
		ConflictPolicy:   ConflictOverwrite,
		ScanMode:         ScanModeManifest,
		ManifestComplete: true,
		ManifestItems:    []SubmitRootItem{{Path: "imp.rar", Name: "imp.rar", Size: 500}},
		Credentials:      env,
	}, blob, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	eng.Wake()

	failed := waitForJobStatus(t, st, job.ID, JobStatusFailed)
	if failed.FailedItems != 1 {
		t.Fatalf("expected 1 failed item, got %+v", failed)
	}
	if !mb.hasFile("src", "imp.rar") {
		t.Fatal("CRITICAL: source file must NOT be deleted when F6 verification fails")
	}
}

func TestEngine_DriveQuotaIsolationAndConflictPolicies(t *testing.T) {
	st := openTestStore(t)
	key := testMasterKey(t)
	cipher, _ := NewEnvelopeCipher(key)
	mb := newMockBackend()
	t0 := time.Now().UTC().Truncate(time.Second)

	// Quota test files
	mb.putFile("src", "q1.bin", 10, "m1", t0)
	mb.putFile("src", "ok.bin", 10, "m2", t0)
	// Conflict test files
	mb.putFile("src", "skip.txt", 10, "s1", t0)
	mb.putFile("dst", "skip.txt", 10, "s1", t0)
	mb.putFile("src", "diff.txt", 10, "new-md5", t0)
	mb.putFile("dst", "diff.txt", 10, "old-md5", t0.Add(time.Hour))

	mb.copyErrHook = func(srcRel, _ string) error {
		if srcRel == "q1.bin" {
			return errors.New("googleapi: Error 403: User rate limit exceeded., userRateLimitExceeded")
		}
		return nil
	}

	eng := NewEngine(st, cipher, mb, DefaultConfig())
	if err := eng.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer eng.Stop()

	envQuota := CredentialEnvelope{
		Src:             cloudrelay.RemoteSpec{Type: "ftp", Label: "src"},
		Dst:             cloudrelay.RemoteSpec{Type: "drive", Label: "dst"},
		DriveAccountKey: "acc-quota",
	}
	blobQ, _ := cipher.Encrypt(envQuota)
	jobQ, _, _ := st.CreateJob("pc-1", "PC 1", CreateJobRequest{
		OpType: OpTypeCopy, ScanMode: ScanModeManifest, ManifestComplete: true,
		ManifestItems: []SubmitRootItem{{Path: "q1.bin", Size: 10}},
		Credentials:   envQuota,
	}, blobQ, time.Now().UTC().Add(time.Hour))

	envOther := CredentialEnvelope{
		Src:             cloudrelay.RemoteSpec{Type: "ftp", Label: "src"},
		Dst:             cloudrelay.RemoteSpec{Type: "drive", Label: "dst"},
		DriveAccountKey: "acc-healthy",
	}
	blobO, _ := cipher.Encrypt(envOther)
	jobO, _, _ := st.CreateJob("pc-2", "PC 2", CreateJobRequest{
		OpType: OpTypeCopy, ConflictPolicy: ConflictSmartSkip, ScanMode: ScanModeManifest, ManifestComplete: true,
		ManifestItems: []SubmitRootItem{
			{Path: "ok.bin", Size: 10},
			{Path: "skip.txt", Size: 10},
			{Path: "diff.txt", Size: 10},
		},
		Credentials: envOther,
	}, blobO, time.Now().UTC().Add(time.Hour))
	eng.Wake()

	pq := waitForJobStatus(t, st, jobQ.ID, JobStatusPausedQuota)
	if pq.PauseReason != PauseReasonDailyLimit || pq.ResumeAfter == nil {
		t.Fatalf("expected daily_limit pause with resume_after, got %+v", pq)
	}
	okJob := waitForJobStatus(t, st, jobO.ID, JobStatusCompleted)
	if okJob.CompletedItems != 2 || okJob.SkippedItems != 1 {
		t.Fatalf("expected 2 completed + 1 smart-skipped, got %+v", okJob)
	}
	if !mb.hasFile("dst", "diff (1).txt") {
		t.Fatal("expected smart_skip with same size but different MD5 to auto-rename to diff (1).txt")
	}
}

func TestEngine_GlobalAndPerHostConcurrencyCap(t *testing.T) {
	st := openTestStore(t)
	key := testMasterKey(t)
	cipher, _ := NewEnvelopeCipher(key)
	mb := newMockBackend()
	mb.copyDelay = 60 * time.Millisecond

	var items []SubmitRootItem
	for i := 0; i < 6; i++ {
		p := "f" + string(rune('0'+i)) + ".bin"
		mb.putFile("src", p, 10, "", time.Now())
		items = append(items, SubmitRootItem{Path: p, Size: 10})
	}

	cfg := DefaultConfig()
	cfg.GlobalMaxConcurrent = 2
	cfg.MaxPerHost = 1
	eng := NewEngine(st, cipher, mb, cfg)
	if err := eng.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer eng.Stop()

	env := CredentialEnvelope{
		Src:     cloudrelay.RemoteSpec{Type: "ftp", Label: "src"},
		Dst:     cloudrelay.RemoteSpec{Type: "drive", Label: "dst"},
		HostKey: "ftp://single-host:21",
	}
	blob, _ := cipher.Encrypt(env)
	job, _, _ := st.CreateJob("pc-1", "PC 1", CreateJobRequest{
		OpType: OpTypeCopy, ScanMode: ScanModeManifest, ManifestComplete: true,
		ManifestItems: items, Credentials: env,
	}, blob, time.Now().UTC().Add(time.Hour))
	eng.Wake()

	waitForJobStatus(t, st, job.ID, JobStatusCompleted)
	if mb.maxActive.Load() > 1 {
		t.Fatalf("expected max_per_host=1 to cap active transfers at 1, got %d", mb.maxActive.Load())
	}
}

func TestEngine_CopiesEmptyDirectories(t *testing.T) {
	st := openTestStore(t)
	cipher, _ := NewEnvelopeCipher(testMasterKey(t))
	mb := newMockBackend()
	mb.putFile("src", "Root/A/file.txt", 42, "md5", time.Now())

	cfg := DefaultConfig()
	cfg.GlobalMaxConcurrent = 2
	eng := NewEngine(st, cipher, mb, cfg)
	if err := eng.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer eng.Stop()

	env := CredentialEnvelope{
		Src: cloudrelay.RemoteSpec{Type: "ftp", Label: "src"},
		Dst: cloudrelay.RemoteSpec{Type: "drive", Label: "dst"},
	}
	blob, _ := cipher.Encrypt(env)

	// 1. Mixed tree: non-empty Root/A plus empty B/empty and nested C/sub/deep_empty
	mixedJob, _, err := st.CreateJob("pc-1", "PC 1", CreateJobRequest{
		OpType: OpTypeCopy, ScanMode: ScanModeManifest, ManifestComplete: true,
		ManifestItems: []SubmitRootItem{
			{Path: "Root", Name: "Root", IsDir: true},
			{Path: "Root/A", Name: "A", IsDir: true, RelTarget: "Root"},
			{Path: "Root/A/file.txt", Name: "file.txt", IsDir: false, RelTarget: "Root/A", Size: 42},
			{Path: "Root/B", Name: "B", IsDir: true, RelTarget: "Root"},
			{Path: "Root/B/empty", Name: "empty", IsDir: true, RelTarget: "Root/B"},
			{Path: "Root/C", Name: "C", IsDir: true, RelTarget: "Root"},
			{Path: "Root/C/sub", Name: "sub", IsDir: true, RelTarget: "Root/C"},
			{Path: "Root/C/sub/deep_empty", Name: "deep_empty", IsDir: true, RelTarget: "Root/C/sub"},
		},
		Credentials: env,
	}, blob, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	eng.Wake()
	waitForJobStatus(t, st, mixedJob.ID, JobStatusCompleted)

	mb.mu.Lock()
	created := append([]string(nil), mb.createdDirs...)
	mb.mu.Unlock()
	wantCreated := []string{"Root/B", "Root/C", "Root/B/empty", "Root/C/sub", "Root/C/sub/deep_empty"}
	if len(created) != len(wantCreated) {
		t.Fatalf("expected createdDirs %v, got %v", wantCreated, created)
	}
	for i, want := range wantCreated {
		if created[i] != want {
			t.Fatalf("createdDirs[%d] = %q, want %q (all: %v)", i, created[i], want, created)
		}
	}

	// 2. Empty-dir-only job (zero files)
	mb.mu.Lock()
	mb.createdDirs = nil
	mb.mu.Unlock()
	emptyOnlyJob, _, err := st.CreateJob("pc-1", "PC 1", CreateJobRequest{
		OpType: OpTypeCopy, ScanMode: ScanModeManifest, ManifestComplete: true,
		ManifestItems: []SubmitRootItem{
			{Path: "OnlyEmpty", Name: "OnlyEmpty", IsDir: true},
			{Path: "OnlyEmpty/NestedEmpty", Name: "NestedEmpty", IsDir: true, RelTarget: "OnlyEmpty"},
		},
		Credentials: env,
	}, blob, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	eng.Wake()
	waitForJobStatus(t, st, emptyOnlyJob.ID, JobStatusCompleted)

	mb.mu.Lock()
	created2 := append([]string(nil), mb.createdDirs...)
	mb.mu.Unlock()
	want2 := []string{"OnlyEmpty", "OnlyEmpty/NestedEmpty"}
	if len(created2) != len(want2) || created2[0] != want2[0] || created2[1] != want2[1] {
		t.Fatalf("expected empty-only createdDirs %v, got %v", want2, created2)
	}

	// 3. F6 Move with MakeDir failure must mark job FAILED and NOT remove source empty dir
	mb.mu.Lock()
	mb.createdDirs = nil
	mb.removedDirs = nil
	mb.mu.Unlock()
	mb.mkdirErrHook = func(_, _ string) error {
		return errors.New("permission denied")
	}
	failMoveJob, _, err := st.CreateJob("pc-1", "PC 1", CreateJobRequest{
		OpType: OpTypeMove, ScanMode: ScanModeManifest, ManifestComplete: true,
		ManifestItems: []SubmitRootItem{
			{Path: "FailEmpty", Name: "FailEmpty", IsDir: true},
		},
		Credentials: env,
	}, blob, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	eng.Wake()
	waitForJobStatus(t, st, failMoveJob.ID, JobStatusFailed)

	mb.mu.Lock()
	removed := append([]string(nil), mb.removedDirs...)
	mb.mu.Unlock()
	if len(removed) != 0 {
		t.Fatalf("expected NO source empty dirs removed on mkdir failure, got %v", removed)
	}
}

func TestEngine_SmartSkipMoveKeepsUnverifiedSource(t *testing.T) {
	st := openTestStore(t)
	cipher, _ := NewEnvelopeCipher(testMasterKey(t))
	mb := newMockBackend()
	now := time.Now()
	mb.putFile("src", "a.rar", 500, "md5-A", now)
	mb.putFile("dst", "a.rar", 500, "md5-B", now)
	eng := NewEngine(st, cipher, mb, DefaultConfig())
	if err := eng.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer eng.Stop()
	env := CredentialEnvelope{Src: cloudrelay.RemoteSpec{Type: "sftp", Label: "src"}, Dst: cloudrelay.RemoteSpec{Type: "drive", Label: "dst"}}
	blob, _ := cipher.Encrypt(env)
	j, _, err := st.CreateJob("pc", "PC", CreateJobRequest{OpType: OpTypeMove, ConflictPolicy: ConflictSmartSkip, ScanMode: ScanModeManifest, ManifestComplete: true, ManifestItems: []SubmitRootItem{{Path: "a.rar", Name: "a.rar", Size: 500}}, Credentials: env}, blob, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	eng.Wake()
	done := waitForJobStatus(t, st, j.ID, JobStatusCompleted)
	if !mb.hasFile("src", "a.rar") {
		t.Fatal("DATA LOSS: source deleted while MD5 differs from target")
	}
	if done.SkippedItems != 1 {
		t.Fatalf("expected 1 skipped item, got %+v", done)
	}
	items, err := st.ListJobItems(j.ID, 0, 10)
	if err != nil || len(items) != 1 {
		t.Fatalf("list items: %v %+v", err, items)
	}
	if items[0].Status != ItemStatusSkipped || items[0].Error != "içerik eşitliği doğrulanamadı; kaynak silinmedi" {
		t.Fatalf("unexpected item status/message: %q %q", items[0].Status, items[0].Error)
	}
}

func TestEngine_SmartSkipNeverOverwritesDifferentTarget(t *testing.T) {
	for name, sz := range map[string]int64{"different_size": 777, "same_size_diff_time_no_md5": 500} {
		t.Run(name, func(t *testing.T) {
			st := openTestStore(t)
			cipher, _ := NewEnvelopeCipher(testMasterKey(t))
			mb := newMockBackend()
			now := time.Now()
			mb.putFile("src", "a.rar", 500, "", now)
			mb.putFile("dst", "a.rar", sz, "ORIGINAL", now.Add(-time.Hour))
			eng := NewEngine(st, cipher, mb, DefaultConfig())
			if err := eng.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
			defer eng.Stop()
			env := CredentialEnvelope{Src: cloudrelay.RemoteSpec{Type: "ftp", Label: "src"}, Dst: cloudrelay.RemoteSpec{Type: "drive", Label: "dst"}}
			blob, _ := cipher.Encrypt(env)
			j, _, err := st.CreateJob("pc", "PC", CreateJobRequest{OpType: OpTypeCopy, ConflictPolicy: ConflictSmartSkip, ScanMode: ScanModeManifest, ManifestComplete: true, ManifestItems: []SubmitRootItem{{Path: "a.rar", Name: "a.rar", Size: 500}}, Credentials: env}, blob, time.Now().UTC().Add(time.Hour))
			if err != nil {
				t.Fatal(err)
			}
			eng.Wake()
			done := waitForJobStatus(t, st, j.ID, JobStatusCompleted)
			mb.mu.Lock()
			got := mb.remotes["dst"]["a.rar"].entry.MD5
			mb.mu.Unlock()
			if got != "ORIGINAL" {
				t.Fatal("target overwritten under smart_skip")
			}
			if sz != 500 {
				if !mb.hasFile("dst", "a (1).rar") {
					t.Fatal("expected different-size source to be copied as a (1).rar")
				}
				return
			}
			if done.SkippedItems != 1 || mb.hasFile("dst", "a (1).rar") {
				t.Fatalf("expected unverified same-size file to be skipped, got %+v", done)
			}
			if done.LastError != "" {
				t.Fatalf("skip note leaked into job last_error: %q", done.LastError)
			}
			items, err := st.ListJobItems(j.ID, 0, 10)
			if err != nil || len(items) != 1 {
				t.Fatalf("list items: %v %+v", err, items)
			}
			if items[0].Error != "içerik eşitliği doğrulanamadı; aktarım atlandı" {
				t.Fatalf("unexpected copy skip message: %q", items[0].Error)
			}
		})
	}
}

func TestDecideSmartSkip(t *testing.T) {
	now := time.Now()
	old := now.Add(-time.Hour)
	entry := func(size int64, md5 string, mod time.Time) *RemoteEntry {
		return &RemoteEntry{Size: size, MD5: md5, ModTime: mod}
	}
	cases := []struct {
		name     string
		src, dst *RemoteEntry
		expected int64
		op       string
		want     smartSkipDecision
	}{
		{"size differs", entry(500, "a", now), entry(777, "a", now), 500, OpTypeMove, smartSkipRename},
		{"md5 equal", entry(500, "abc", now), entry(500, "ABC", old), 500, OpTypeMove, smartSkipVerified},
		{"md5 differs, same time, move", entry(500, "a", now), entry(500, "b", now), 500, OpTypeMove, smartSkipKeepSource},
		{"md5 differs, same time, copy", entry(500, "a", now), entry(500, "b", now), 500, OpTypeCopy, smartSkipRename},
		{"md5 differs, different time, move", entry(500, "a", now), entry(500, "b", old), 500, OpTypeMove, smartSkipRename},
		{"md5 missing", entry(500, "", now), entry(500, "b", old), 500, OpTypeCopy, smartSkipKeepSource},
		{"ftp: no md5, same size and time, move", entry(500, "", now), entry(500, "b", now), 500, OpTypeMove, smartSkipKeepSource},
		{"zero byte, md5 equal", entry(0, "d41d", now), entry(0, "d41d", now), 0, OpTypeMove, smartSkipVerified},
	}
	for _, c := range cases {
		if got := decideSmartSkip(c.src, c.dst, c.expected, c.op); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// runSmartSkipJob runs a smart_skip manifest job over src/dst and waits for wantStatus.
func runSmartSkipJob(t *testing.T, mb *mockBackend, op, wantStatus string, paths ...string) (*RelayJob, []RelayItem) {
	t.Helper()
	st := openTestStore(t)
	cipher, _ := NewEnvelopeCipher(testMasterKey(t))
	cfg := DefaultConfig()
	cfg.GlobalMaxConcurrent = 1
	eng := NewEngine(st, cipher, mb, cfg)
	if err := eng.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(eng.Stop)
	env := CredentialEnvelope{Src: cloudrelay.RemoteSpec{Type: "sftp", Label: "src"}, Dst: cloudrelay.RemoteSpec{Type: "drive", Label: "dst"}}
	blob, _ := cipher.Encrypt(env)
	var items []SubmitRootItem
	for _, p := range paths {
		items = append(items, SubmitRootItem{Path: p, Name: p, Size: 500})
	}
	j, _, err := st.CreateJob("pc", "PC", CreateJobRequest{OpType: op, ConflictPolicy: ConflictSmartSkip, ScanMode: ScanModeManifest, ManifestComplete: true, ManifestItems: items, Credentials: env}, blob, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	eng.Wake()
	done := waitForJobStatus(t, st, j.ID, wantStatus)
	got, err := st.ListJobItems(j.ID, 0, 10)
	if err != nil || len(got) != len(paths) {
		t.Fatalf("list items: %v %+v", err, got)
	}
	return done, got
}

func TestEngine_SmartSkipNoteDoesNotReplaceJobError(t *testing.T) {
	mb := newMockBackend()
	now := time.Now()
	mb.putFile("src", "bad.bin", 500, "", now)
	mb.putFile("src", "a.rar", 500, "", now)
	mb.putFile("dst", "a.rar", 500, "", now)
	mb.copyErrHook = func(_, _ string) error { return errors.New("disk exploded") }

	done, _ := runSmartSkipJob(t, mb, OpTypeMove, JobStatusFailed, "bad.bin", "a.rar")
	if done.SkippedItems != 1 || done.LastError != "disk exploded" {
		t.Fatalf("expected real failure in last_error, got %q (%+v)", done.LastError, done)
	}

	only, items := runSmartSkipJob(t, mb, OpTypeMove, JobStatusCompleted, "a.rar")
	if only.LastError != "" {
		t.Fatalf("skip note leaked into job last_error: %q", only.LastError)
	}
	if items[0].Error != "içerik eşitliği doğrulanamadı; kaynak silinmedi" {
		t.Fatalf("unexpected move skip message: %q", items[0].Error)
	}
}

func TestEngine_SmartSkipVerifiedMoveDeletesSource(t *testing.T) {
	setup := func() *mockBackend {
		mb := newMockBackend()
		now := time.Now()
		mb.putFile("src", "a.rar", 500, "md5-A", now)
		mb.putFile("dst", "a.rar", 500, "md5-A", now.Add(-time.Hour))
		return mb
	}

	t.Run("deleted", func(t *testing.T) {
		mb := setup()
		_, items := runSmartSkipJob(t, mb, OpTypeMove, JobStatusCompleted, "a.rar")
		if mb.hasFile("src", "a.rar") || items[0].Status != ItemStatusCompleted {
			t.Fatalf("expected source removed and item COMPLETED, got %+v", items[0])
		}
	})

	t.Run("delete_fails", func(t *testing.T) {
		mb := setup()
		mb.deleteErrHook = func(_, _ string) error { return errors.New("permission denied") }
		_, items := runSmartSkipJob(t, mb, OpTypeMove, JobStatusFailed, "a.rar")
		if !mb.hasFile("src", "a.rar") || items[0].Status != ItemStatusFailed {
			t.Fatalf("expected source kept and item FAILED, got %+v", items[0])
		}
	})
}
