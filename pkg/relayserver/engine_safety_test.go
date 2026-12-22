package relayserver

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/cloudrelay"
)

type safetyRig struct {
	t      *testing.T
	st     *Store
	cipher *EnvelopeCipher
	mb     *mockBackend
	eng    *Engine
	cfg    Config
}

func newSafetyRig(t *testing.T, mb *mockBackend, workers int) *safetyRig {
	t.Helper()
	cipher, err := NewEnvelopeCipher(testMasterKey(t))
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.GlobalMaxConcurrent = workers
	cfg.MaxPerHost = workers
	r := &safetyRig{t: t, st: openTestStore(t), cipher: cipher, mb: mb, cfg: cfg}
	r.start()
	t.Cleanup(func() { r.eng.Stop() })
	return r
}

func (r *safetyRig) start() {
	r.t.Helper()
	r.eng = NewEngine(r.st, r.cipher, r.mb, r.cfg)
	if err := r.eng.Start(context.Background()); err != nil {
		r.t.Fatal(err)
	}
}

func (r *safetyRig) submit(op, policy, srcLabel, dstLabel string, items ...SubmitRootItem) *RelayJob {
	r.t.Helper()
	env := CredentialEnvelope{
		Src: cloudrelay.RemoteSpec{Type: "sftp", Label: srcLabel},
		Dst: cloudrelay.RemoteSpec{Type: "drive", Label: dstLabel},
	}
	blob, _ := r.cipher.Encrypt(env)
	j, _, err := r.st.CreateJob("pc", "PC", CreateJobRequest{OpType: op, ConflictPolicy: policy, ScanMode: ScanModeManifest, ManifestComplete: true, ManifestItems: items, Credentials: env}, blob, time.Now().UTC().Add(time.Hour))
	if err != nil {
		r.t.Fatal(err)
	}
	r.eng.Wake()
	return j
}

// done waits until the job reaches a final status and returns it with its items.
func (r *safetyRig) done(jobID string) (*RelayJob, []RelayItem) {
	r.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		j, err := r.st.GetJob(jobID)
		if err == nil && (j.Status == JobStatusCompleted || j.Status == JobStatusFailed) {
			return j, r.items(jobID)
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("job %s did not finish: %+v %+v", jobID, j, r.items(jobID))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (r *safetyRig) items(jobID string) []RelayItem {
	r.t.Helper()
	items, err := r.st.ListJobItems(jobID, 0, 100)
	if err != nil {
		r.t.Fatal(err)
	}
	sort.Slice(items, func(i, k int) bool { return items[i].ID < items[k].ID })
	return items
}

func item(path, targetName string) SubmitRootItem {
	return SubmitRootItem{Path: path, Name: baseNameFromRel(path), TargetName: targetName}
}

func (m *mockBackend) sizes(label string) []int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []int64
	for _, f := range m.remotes[label] {
		out = append(out, f.entry.Size)
	}
	sort.Slice(out, func(i, k int) bool { return out[i] < out[k] })
	return out
}

// requireKept fails when a content (identified by its size) is gone from both
// the sources and the target, or when two copies wrote one target at once.
func requireKept(t *testing.T, mb *mockBackend, dstLabel string, srcLabels []string, sizes ...int64) {
	t.Helper()
	have := map[int64]bool{}
	for _, l := range append(srcLabels, dstLabel) {
		for _, s := range mb.sizes(l) {
			have[s] = true
		}
	}
	for _, s := range sizes {
		if !have[s] {
			t.Errorf("DATA LOSS: content of size %d is gone (dst=%v)", s, mb.sizes(dstLabel))
		}
	}
	mb.mu.Lock()
	defer mb.mu.Unlock()
	if len(mb.overlaps) > 0 || len(mb.duplicates) > 0 {
		t.Errorf("concurrent writes to one target: overlaps=%v duplicates=%v", mb.overlaps, mb.duplicates)
	}
}

// slowFirst makes the copy of srcRel finish clearly after the others.
func slowFirst(mb *mockBackend, srcRel string) {
	mb.copyDelay = 15 * time.Millisecond
	mb.onCopyStart = func(_, s string) {
		if s == srcRel {
			time.Sleep(40 * time.Millisecond)
		}
	}
}

func TestEngine_RenameRaceKeepsBothContents(t *testing.T) {
	for _, workers := range []int{2, 4} {
		for round := 0; round < 5; round++ {
			t.Run(fmt.Sprintf("w%d_%d", workers, round), func(t *testing.T) {
				mb := newMockBackend()
				now := time.Now().UTC()
				mb.putFile("src", "x.txt", 10, "", now)
				mb.putFile("src", "x (1).txt", 20, "", now)
				mb.putFile("src", "x (2).txt", 30, "", now)
				mb.putFile("dst", "x.txt", 99, "", now)
				slowFirst(mb, "x (1).txt")
				r := newSafetyRig(t, mb, workers)
				j := r.submit(OpTypeMove, ConflictSmartSkip, "src", "dst", item("x.txt", ""), item("x (1).txt", ""), item("x (2).txt", ""))
				r.done(j.ID)
				requireKept(t, mb, "dst", []string{"src"}, 10, 20, 30, 99)
			})
		}
	}
}

func TestEngine_TwoJobsSameTarget(t *testing.T) {
	for _, policy := range []string{ConflictSmartSkip, ConflictRename} {
		for round := 0; round < 3; round++ {
			t.Run(fmt.Sprintf("%s_%d", policy, round), func(t *testing.T) {
				mb := newMockBackend()
				now := time.Now().UTC()
				mb.putFile("src1", "x.txt", 10, "", now)
				mb.putFile("src2", "x.txt", 20, "", now)
				mb.copyDelay = 30 * time.Millisecond
				r := newSafetyRig(t, mb, 4)
				a := r.submit(OpTypeMove, policy, "src1", "dst", item("x.txt", ""))
				b := r.submit(OpTypeMove, policy, "src2", "dst", item("x.txt", ""))
				r.done(a.ID)
				r.done(b.ID)
				requireKept(t, mb, "dst", []string{"src1", "src2"}, 10, 20)
			})
		}
	}
}

func TestEngine_OverwriteNeverReplacesPathWrittenBySameJob(t *testing.T) {
	for _, workers := range []int{1, 2, 4} {
		for round := 0; round < 3; round++ {
			t.Run(fmt.Sprintf("w%d_%d", workers, round), func(t *testing.T) {
				mb := newMockBackend()
				now := time.Now().UTC()
				mb.putFile("src", "a/x.txt", 10, "", now)
				mb.putFile("src", "b/x.txt", 20, "", now)
				mb.putFile("src", "c/X.TXT", 30, "", now)
				mb.putFile("dst", "x.txt", 99, "", now) // the user chose to overwrite this one
				mb.copyDelay = 15 * time.Millisecond
				r := newSafetyRig(t, mb, workers)
				j := r.submit(OpTypeMove, ConflictOverwrite, "src", "dst", item("a/x.txt", ""), item("b/x.txt", ""), item("c/X.TXT", ""))
				job, items := r.done(j.ID)
				if job.CompletedItems != 3 {
					t.Fatalf("expected 3 completed, got %+v", items)
				}
				requireKept(t, mb, "dst", []string{"src"}, 10, 20, 30)
				seen := map[string]bool{}
				for _, it := range items {
					key := strings.ToLower(it.DstRelPath)
					if seen[key] || !mb.hasFile("dst", it.DstRelPath) {
						t.Errorf("persisted target %q is not the item's own final path: %+v", it.DstRelPath, items)
					}
					seen[key] = true
				}
			})
		}
	}
}

func TestEngine_ResumeAfterRestartKeepsWrittenPaths(t *testing.T) {
	mb := newMockBackend()
	now := time.Now().UTC()
	mb.putFile("src", "a/x.txt", 10, "", now)
	mb.putFile("src", "b/x.txt", 20, "", now)
	var mu sync.Mutex
	quota := true
	mb.copyErrHook = func(srcRel, _ string) error {
		mu.Lock()
		defer mu.Unlock()
		if srcRel == "b/x.txt" && quota {
			return errors.New("userRateLimitExceeded")
		}
		return nil
	}
	r := newSafetyRig(t, mb, 1)
	j := r.submit(OpTypeMove, ConflictOverwrite, "src", "dst", item("a/x.txt", ""), item("b/x.txt", ""))
	waitForJobStatus(t, r.st, j.ID, JobStatusPausedQuota)
	r.eng.Stop()
	mu.Lock()
	quota = false
	mu.Unlock()
	r.start()
	if err := r.eng.ResumeJob(j.ID); err != nil {
		t.Fatal(err)
	}
	_, items := r.done(j.ID)
	requireKept(t, mb, "dst", []string{"src"}, 10, 20)
	if items[1].DstRelPath != "x (1).txt" {
		t.Errorf("renamed target not persisted: %+v", items[1])
	}
}

// blockedPair starts a job whose copy is held open and a second job that must
// wait for the same target.
func blockedPair(t *testing.T, workers int) (r *safetyRig, first, second *RelayJob, release func()) {
	t.Helper()
	mb := newMockBackend()
	now := time.Now().UTC()
	mb.putFile("src1", "x.txt", 10, "", now)
	mb.putFile("src2", "x.txt", 20, "", now)
	gate := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(gate) }) }
	started := make(chan struct{}, 8)
	var mu sync.Mutex
	var firstID string
	mb.onCopyStart = func(jobID, _ string) {
		mu.Lock()
		if firstID == "" {
			firstID = jobID
		}
		isFirst := jobID == firstID
		mu.Unlock()
		started <- struct{}{}
		if isFirst {
			<-gate
		}
	}
	r = newSafetyRig(t, mb, workers)
	t.Cleanup(release) // runs before Stop
	first = r.submit(OpTypeMove, ConflictRename, "src1", "dst", item("x.txt", ""))
	<-started
	second = r.submit(OpTypeMove, ConflictRename, "src2", "dst", item("x.txt", ""))
	// The waiting item is back in the queue and holds no worker slot.
	waitUntil(t, "second item set aside", func() bool {
		return len(r.eng.locks.blockedItems()) == 1 && r.eng.ActiveTransfers() == 1 &&
			r.items(second.ID)[0].Status == ItemStatusPending
	})
	time.Sleep(100 * time.Millisecond)
	if len(started) != 0 {
		t.Fatal("second item copies while its target is being written")
	}
	return r, first, second, release
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestEngine_WaitingItemIsCancellable(t *testing.T) {
	r, first, second, release := blockedPair(t, 4)
	if err := r.eng.CancelJob(second.ID); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "waiter gone", func() bool { return r.eng.ActiveTransfers() == 1 })
	release()
	r.done(first.ID)
	if !r.mb.hasFile("src2", "x.txt") {
		t.Fatal("cancelled job lost its source")
	}
	if got := r.mb.sizes("dst"); len(got) != 1 || got[0] != 10 {
		t.Fatalf("cancelled job wrote the target: %v", got)
	}
}

func TestEngine_PauseWhileWaiting(t *testing.T) {
	r, first, second, release := blockedPair(t, 4)
	if err := r.eng.PauseJob(second.ID); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "waiter requeued", func() bool { return r.items(second.ID)[0].Status == ItemStatusPending })
	release()
	r.done(first.ID)
	if err := r.eng.ResumeJob(second.ID); err != nil {
		t.Fatal(err)
	}
	r.done(second.ID)
	requireKept(t, r.mb, "dst", []string{"src1", "src2"}, 10, 20)
}

func TestEngine_ShutdownWhileWaiting(t *testing.T) {
	r, _, second, release := blockedPair(t, 4)
	stopped := make(chan struct{})
	go func() {
		r.eng.Stop()
		close(stopped)
	}()
	// The holder's mock copy ignores cancellation until released.
	waitUntil(t, "waiter requeued", func() bool { return r.items(second.ID)[0].Status == ItemStatusPending })
	release()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop hangs with a waiting item")
	}
	if !r.mb.hasFile("src2", "x.txt") {
		t.Fatal("waiting item lost its source")
	}
}

func TestEngine_SameSourceNeverRunsTwiceAtOnce(t *testing.T) {
	mb := newMockBackend()
	mb.putFile("src", "x.txt", 10, "", time.Now().UTC())
	var mu sync.Mutex
	running, peak := 0, 0
	mb.onCopyStart = func(_, _ string) {
		mu.Lock()
		running++
		peak = max(peak, running)
		mu.Unlock()
		time.Sleep(60 * time.Millisecond)
		mu.Lock()
		running--
		mu.Unlock()
	}
	r := newSafetyRig(t, mb, 4)
	a := r.submit(OpTypeCopy, ConflictOverwrite, "src", "dst", item("x.txt", "one.txt"))
	b := r.submit(OpTypeCopy, ConflictOverwrite, "src", "dst", item("x.txt", "two.txt"))
	r.done(a.ID)
	r.done(b.ID)
	mu.Lock()
	defer mu.Unlock()
	if peak != 1 {
		t.Fatalf("same source copied %d times at once", peak)
	}
}

func TestEngine_SourceRecheckedBeforeDelete(t *testing.T) {
	base := time.Now().UTC().Truncate(time.Second)
	cases := []struct {
		name    string
		size    int64
		md5     string
		mod     time.Time
		deleted bool
	}{
		{"size changed", 11, "m", base, false},
		{"md5 changed", 10, "other", base, false},
		{"md5 gone", 10, "", base, false},
		{"mod time changed", 10, "m", base.Add(3 * time.Second), false},
		{"mod time within tolerance", 10, "m", base.Add(time.Second), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mb := newMockBackend()
			mb.putFile("src", "a.bin", 10, "m", base)
			mb.afterCopy = func(_, _ string) { mb.putFile("src", "a.bin", c.size, c.md5, c.mod) }
			r := newSafetyRig(t, mb, 1)
			j := r.submit(OpTypeMove, ConflictSmartSkip, "src", "dst", item("a.bin", ""))
			_, items := r.done(j.ID)
			if mb.hasFile("src", "a.bin") == c.deleted {
				t.Fatalf("source present=%v, want deleted=%v (%+v)", !c.deleted, c.deleted, items[0])
			}
			if !c.deleted && (items[0].Status != ItemStatusSkipped || items[0].Error != noteSourceChanged) {
				t.Fatalf("expected skip with a note, got %q %q", items[0].Status, items[0].Error)
			}
		})
	}
}

// Under smart_skip the proof is the existing target: the source changes after
// the entries were read.
func TestEngine_SmartSkipVerifiedRechecksSource(t *testing.T) {
	mb := newMockBackend()
	now := time.Now().UTC()
	mb.putFile("src", "a.bin", 10, "m", now)
	mb.putFile("dst", "a.bin", 10, "m", now)
	mb.statDstHook = func(label, _ string) (*RemoteEntry, bool, bool, error) {
		if label == "dst" {
			mb.putFile("src", "a.bin", 12, "new", now)
		}
		return nil, false, false, nil
	}
	r := newSafetyRig(t, mb, 1)
	j := r.submit(OpTypeMove, ConflictSmartSkip, "src", "dst", item("a.bin", ""))
	_, items := r.done(j.ID)
	if !mb.hasFile("src", "a.bin") || items[0].Error != noteSourceChanged {
		t.Fatalf("DATA LOSS: changed source deleted or unnoted: %+v", items[0])
	}
}

func TestEngine_SourceGoneBeforeDelete(t *testing.T) {
	mb := newMockBackend()
	mb.putFile("src", "a.bin", 10, "m", time.Now().UTC())
	mb.afterCopy = func(_, _ string) {
		_ = mb.DeleteFile(context.Background(), cloudrelay.RemoteSpec{Label: "src"}, "a.bin")
	}
	r := newSafetyRig(t, mb, 1)
	j := r.submit(OpTypeMove, ConflictSmartSkip, "src", "dst", item("a.bin", ""))
	if job, items := r.done(j.ID); job.CompletedItems != 1 {
		t.Fatalf("verified target must count as success: %+v", items[0])
	}
}

func TestEngine_UnknownSizeKeepsSource(t *testing.T) {
	now := time.Now().UTC()
	for _, policy := range []string{ConflictSmartSkip, ConflictOverwrite, ConflictRename} {
		t.Run("move_"+policy, func(t *testing.T) {
			mb := newMockBackend()
			mb.putFile("src", "doc.docx", -1, "", now)
			r := newSafetyRig(t, mb, 1)
			j := r.submit(OpTypeMove, policy, "src", "dst", item("doc.docx", ""))
			_, items := r.done(j.ID)
			if !mb.hasFile("src", "doc.docx") {
				t.Fatal("DATA LOSS: source of unknown size deleted")
			}
			if items[0].Status != ItemStatusSkipped || items[0].Error != noteUnknownSizeKept {
				t.Fatalf("expected skip note, got %q %q", items[0].Status, items[0].Error)
			}
			if !mb.hasFile("dst", "doc.docx") {
				t.Fatal("the copy should stay")
			}
		})
	}
	for op, note := range map[string]string{OpTypeCopy: "kaynak boyutu bilinmiyor; aktarım atlandı", OpTypeMove: "kaynak boyutu bilinmiyor; kaynak silinmedi"} {
		t.Run("existing_target_"+op, func(t *testing.T) {
			mb := newMockBackend()
			mb.putFile("src", "doc.docx", -1, "", now)
			mb.putFile("dst", "doc.docx", 700, "", now)
			r := newSafetyRig(t, mb, 1)
			j := r.submit(op, ConflictSmartSkip, "src", "dst", item("doc.docx", ""))
			_, items := r.done(j.ID)
			if items[0].Status != ItemStatusSkipped || items[0].Error != note {
				t.Fatalf("expected %q, got %q %q", note, items[0].Status, items[0].Error)
			}
			if mb.hasFile("dst", "doc (1).docx") || !mb.hasFile("src", "doc.docx") {
				t.Fatal("expected no new copy and the source kept")
			}
		})
	}
}

func TestEngine_ZeroByteVerified(t *testing.T) {
	for name, dstSize := range map[string]int64{"match": 0, "mismatch": 5} {
		t.Run(name, func(t *testing.T) {
			mb := newMockBackend()
			mb.putFile("src", "empty", 0, "", time.Now().UTC())
			mb.afterCopy = func(_, _ string) { mb.putFile("dst", "empty", dstSize, "", time.Now().UTC()) }
			r := newSafetyRig(t, mb, 1)
			env := item("empty", "")
			env.Size = 9 // stale manifest size must not replace a real size of 0
			j := r.submit(OpTypeMove, ConflictSmartSkip, "src", "dst", env)
			job, items := r.done(j.ID)
			if dstSize == 0 && (mb.hasFile("src", "empty") || job.Status != JobStatusCompleted) {
				t.Fatalf("zero byte move failed: %+v", items[0])
			}
			if dstSize != 0 && (!mb.hasFile("src", "empty") || job.Status != JobStatusFailed) {
				t.Fatalf("DATA LOSS: zero byte source deleted on size mismatch: %+v", items[0])
			}
		})
	}
}

func TestRemoteIdentityHasNoSecrets(t *testing.T) {
	ftp := func(host, pass string) cloudrelay.RemoteSpec {
		return cloudrelay.RemoteSpec{Type: "ftp", Label: "profil", Params: map[string]any{"host": host, "port": "21", "user": "u", "pass": pass, "_root": "/"}}
	}
	if targetKey(ftp("Example.COM", "one"), "A/x.txt") != targetKey(ftp("example.com", "two"), "/a/X.TXT") {
		t.Error("same server and path (case variant) must give one key")
	}
	drive := func(root, token string) cloudrelay.RemoteSpec {
		return cloudrelay.RemoteSpec{Type: "drive", Params: map[string]any{"root_folder_id": root, "token": token, "client_secret": "s3cr3t"}}
	}
	a := targetKey(drive("folderA", "tok-1"), "x")
	if a != targetKey(drive("folderA", "tok-2"), "x") || a == targetKey(drive("folderB", "tok-1"), "x") {
		t.Error("drive identity must be the root folder, not the token")
	}
	for _, key := range []string{a, targetKey(ftp("h", "hunter2"), "x")} {
		for _, secret := range []string{"tok-1", "s3cr3t", "hunter2"} {
			if strings.Contains(key, secret) {
				t.Errorf("secret in key %q", key)
			}
		}
	}
}

func TestEngine_UnknownPolicyNeverOverwrites(t *testing.T) {
	mb := newMockBackend()
	now := time.Now().UTC()
	mb.putFile("src", "x.txt", 10, "", now)
	mb.putFile("dst", "x.txt", 99, "", now)
	r := newSafetyRig(t, mb, 1)
	j := r.submit(OpTypeMove, "newer_only", "src", "dst", item("x.txt", ""))
	job, _ := r.done(j.ID)
	if job.Status != JobStatusFailed || !mb.hasFile("src", "x.txt") {
		t.Fatalf("unknown policy must be refused: %+v", job)
	}
	requireKept(t, mb, "dst", []string{"src"}, 10, 99)
}
