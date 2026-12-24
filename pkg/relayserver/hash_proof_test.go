package relayserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/cloudrelay"
)

const (
	md5A = "0cc175b9c0f1b6a831c399e269772661"
	md5B = "92eb5ffee6ae2fec3ad71c777531578f"
)

// noMD5Pair is a source that reports no MD5 (FTP) and a same-size, same-time
// target that does.
func noMD5Pair() *mockBackend {
	mb := newMockBackend()
	now := time.Now().UTC().Truncate(time.Second)
	mb.putFile("src", "a.rar", 500, "", now)
	mb.putFile("dst", "a.rar", 500, md5A, now)
	return mb
}

func hashAnswer(sum string, err error) func(context.Context, string, string) (string, error) {
	return func(context.Context, string, string) (string, error) { return sum, err }
}

func (m *mockBackend) hashed() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := append([]string(nil), m.hashCalls...)
	sort.Strings(out)
	return out
}

func TestEngine_HashProvenMoveDeletesSource(t *testing.T) {
	mb := noMD5Pair()
	var eng *Engine
	held := true
	mb.hashHook = func(context.Context, string, string) (string, error) {
		// The target stays reserved while it is being compared.
		ls, ok := eng.locks.acquire(999, targetKey(cloudrelay.RemoteSpec{Type: "drive", Label: "dst"}, "a.rar"))
		if ok {
			held = false
			ls.release()
		}
		return md5A, nil
	}
	r := newSafetyRig(t, mb, 1)
	eng = r.eng
	j := r.submit(OpTypeMove, ConflictSmartSkip, "src", "dst", item("a.rar", ""))
	job, items := r.done(j.ID)
	if mb.hasFile("src", "a.rar") || job.Status != JobStatusCompleted || job.SkippedItems != 0 || job.CompletedItems != 1 {
		t.Fatalf("expected the proven source removed, got %+v %+v", job, items[0])
	}
	if items[0].Status != ItemStatusCompleted || items[0].Error != "" || items[0].BytesTransferred != 0 || job.TransferredBytes != 0 {
		t.Fatalf("expected COMPLETED with no bytes and no note, got %+v", items[0])
	}
	if got := mb.hashed(); !reflect.DeepEqual(got, []string{"src:a.rar"}) {
		t.Fatalf("only the missing MD5 is computed, got %v", got)
	}
	if !held {
		t.Fatal("target was not reserved during hashing")
	}
}

func TestEngine_HashProvenTargetWithoutMD5(t *testing.T) {
	mb := newMockBackend()
	now := time.Now().UTC()
	mb.putFile("src", "a.rar", 500, md5A, now)
	mb.putFile("dst", "a.rar", 500, "", now)
	mb.hashHook = hashAnswer(md5A, nil)
	r := newSafetyRig(t, mb, 1)
	j := r.submit(OpTypeMove, ConflictSmartSkip, "src", "dst", item("a.rar", ""))
	job, items := r.done(j.ID)
	if mb.hasFile("src", "a.rar") || job.SkippedItems != 0 {
		t.Fatalf("expected the source removed, got %+v", items[0])
	}
	if got := mb.hashed(); !reflect.DeepEqual(got, []string{"dst:a.rar"}) {
		t.Fatalf("expected the target hashed, got %v", got)
	}
}

func TestEngine_HashBothSidesWithoutMD5(t *testing.T) {
	mb := newMockBackend()
	now := time.Now().UTC()
	mb.putFile("src", "a.rar", 500, "", now)
	mb.putFile("dst", "a.rar", 500, "", now)
	mb.hashHook = hashAnswer(md5A, nil)
	r := newSafetyRig(t, mb, 1)
	j := r.submit(OpTypeMove, ConflictSmartSkip, "src", "dst", item("a.rar", ""))
	r.done(j.ID)
	if mb.hasFile("src", "a.rar") || !reflect.DeepEqual(mb.hashed(), []string{"dst:a.rar", "src:a.rar"}) {
		t.Fatalf("expected both sides hashed and the source removed, got %v", mb.hashed())
	}
}

func TestEngine_HashDiffersCopiesUnderNewName(t *testing.T) {
	mb := noMD5Pair() // equal mod times
	mb.hashHook = hashAnswer(md5B, nil)
	r := newSafetyRig(t, mb, 1)
	j := r.submit(OpTypeMove, ConflictSmartSkip, "src", "dst", item("a.rar", ""))
	job, items := r.done(j.ID)
	mb.mu.Lock()
	old := mb.remotes["dst"]["a.rar"].entry.MD5
	mb.mu.Unlock()
	if old != md5A || !mb.hasFile("dst", "a (1).rar") {
		t.Fatalf("expected the target untouched and a numbered copy, got %+v", items[0])
	}
	if job.CompletedItems != 1 || mb.hasFile("src", "a.rar") {
		t.Fatalf("expected the verified move finished, got %+v", items[0])
	}
}

func TestEngine_HashFailureKeepsSource(t *testing.T) {
	for name, answer := range map[string]func(context.Context, string, string) (string, error){
		"error": hashAnswer("", errors.New("read failed")),
		"empty": hashAnswer("", nil),
	} {
		t.Run(name, func(t *testing.T) {
			mb := noMD5Pair()
			mb.hashHook = answer
			r := newSafetyRig(t, mb, 1)
			j := r.submit(OpTypeMove, ConflictSmartSkip, "src", "dst", item("a.rar", ""))
			_, items := r.done(j.ID)
			if !mb.hasFile("src", "a.rar") || mb.hasFile("dst", "a (1).rar") {
				t.Fatal("DATA LOSS or needless copy without a hash")
			}
			if items[0].Status != ItemStatusSkipped || items[0].Error != "içerik eşitliği doğrulanamadı; kaynak silinmedi" {
				t.Fatalf("expected the old note, got %q %q", items[0].Status, items[0].Error)
			}
		})
	}
}

func TestEngine_HashInterruptedDeletesNothing(t *testing.T) {
	for name, c := range map[string]struct {
		stop func(*Engine, string) error
		want string
	}{
		"pause":  {(*Engine).PauseJob, ItemStatusPending},
		"cancel": {(*Engine).CancelJob, ItemStatusCancelled},
	} {
		t.Run(name, func(t *testing.T) {
			mb := noMD5Pair()
			started := make(chan struct{})
			var once sync.Once
			returned := make(chan struct{})
			mb.hashHook = func(ctx context.Context, _, _ string) (string, error) {
				once.Do(func() { close(started) })
				<-ctx.Done()
				defer close(returned)
				return md5A, nil // a late answer must not delete anything
			}
			r := newSafetyRig(t, mb, 1)
			j := r.submit(OpTypeMove, ConflictSmartSkip, "src", "dst", item("a.rar", ""))
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("hashing never started")
			}
			if err := c.stop(r.eng, j.ID); err != nil {
				t.Fatal(err)
			}
			<-returned
			r.eng.Stop() // waits for the worker
			if !mb.hasFile("src", "a.rar") || mb.hasFile("dst", "a (1).rar") {
				t.Fatal("DATA LOSS: interrupted comparison changed files")
			}
			if got := r.items(j.ID)[0].Status; got != c.want {
				t.Fatalf("item status = %s, want %s", got, c.want)
			}
		})
	}
}

func TestEngine_HashThenSourceChangedKeepsSource(t *testing.T) {
	mb := noMD5Pair()
	mb.hashHook = func(context.Context, string, string) (string, error) {
		mb.putFile("src", "a.rar", 501, "", time.Now().UTC())
		return md5A, nil
	}
	r := newSafetyRig(t, mb, 1)
	j := r.submit(OpTypeMove, ConflictSmartSkip, "src", "dst", item("a.rar", ""))
	_, items := r.done(j.ID)
	if !mb.hasFile("src", "a.rar") || items[0].Status != ItemStatusSkipped || items[0].Error != noteSourceChanged {
		t.Fatalf("DATA LOSS or unnoted change: %+v", items[0])
	}
}

// The target can vanish or change during a long hash; the source may then be
// the only copy.
func TestEngine_HashThenTargetChangedKeepsSource(t *testing.T) {
	changes := map[string]func(*mockBackend){
		"deleted": func(mb *mockBackend) {
			_ = mb.DeleteFile(context.Background(), cloudrelay.RemoteSpec{Type: "drive", Label: "dst"}, "a.rar")
		},
		"replaced": func(mb *mockBackend) { mb.putFile("dst", "a.rar", 500, md5B, time.Now().UTC()) },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			mb := noMD5Pair()
			mb.hashHook = func(context.Context, string, string) (string, error) {
				change(mb)
				return md5A, nil
			}
			r := newSafetyRig(t, mb, 1)
			j := r.submit(OpTypeMove, ConflictSmartSkip, "src", "dst", item("a.rar", ""))
			_, items := r.done(j.ID)
			if !mb.hasFile("src", "a.rar") || items[0].Status != ItemStatusSkipped {
				t.Fatalf("DATA LOSS: the source must stay, got %+v", items[0])
			}
		})
	}
}

func TestEngine_NoHashWhenNotNeeded(t *testing.T) {
	now := time.Now().UTC()
	for name, c := range map[string]struct{ op, srcMD5, dstMD5 string }{
		"copy":                  {OpTypeCopy, "", md5A},
		"move with both hashes": {OpTypeMove, md5B, md5A},
	} {
		t.Run(name, func(t *testing.T) {
			mb := newMockBackend()
			mb.putFile("src", "a.rar", 500, c.srcMD5, now)
			mb.putFile("dst", "a.rar", 500, c.dstMD5, now)
			mb.hashHook = hashAnswer(md5A, nil)
			r := newSafetyRig(t, mb, 1)
			j := r.submit(c.op, ConflictSmartSkip, "src", "dst", item("a.rar", ""))
			_, items := r.done(j.ID)
			if len(mb.hashed()) != 0 || items[0].Status != ItemStatusSkipped || !mb.hasFile("src", "a.rar") {
				t.Fatalf("expected an unhashed skip, got %v %+v", mb.hashed(), items[0])
			}
		})
	}
}

func TestEngine_AllVerifiedMoveRemovesEmptySourceDirs(t *testing.T) {
	mb := newMockBackend()
	now := time.Now().UTC()
	mb.putFile("src", "d/a.rar", 500, "", now)
	mb.putFile("dst", "d/a.rar", 500, md5A, now)
	mb.hashHook = hashAnswer(md5A, nil)
	r := newSafetyRig(t, mb, 1)
	j := r.submit(OpTypeMove, ConflictSmartSkip, "src", "dst",
		SubmitRootItem{Path: "d", Name: "d", IsDir: true},
		SubmitRootItem{Path: "d/a.rar", Name: "a.rar", RelTarget: "d", Size: 500})
	job, _ := r.done(j.ID)
	mb.mu.Lock()
	defer mb.mu.Unlock()
	if job.TotalItems != 1 || !reflect.DeepEqual(mb.removedDirs, []string{"d"}) {
		t.Fatalf("total=%d removed=%v, want 1 and [d]", job.TotalItems, mb.removedDirs)
	}
}

func TestStore_TotalItemsCountsFilesOnly(t *testing.T) {
	st := openTestStore(t)
	dir := SubmitRootItem{Path: "d", Name: "d", IsDir: true}
	file := SubmitRootItem{Path: "d/a", Name: "a", RelTarget: "d", Size: 1}
	whole, _, err := st.CreateJob("pc", "PC", CreateJobRequest{ScanMode: ScanModeManifest, ManifestComplete: true, ManifestItems: []SubmitRootItem{dir, file}}, []byte("x"), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetJob(whole.ID); got.TotalItems != 1 || whole.TotalItems != 1 {
		t.Fatalf("created total_items = %d/%d, want 1", got.TotalItems, whole.TotalItems)
	}

	for name, c := range map[string]struct {
		items  []SubmitRootItem
		total  int64
		status string
	}{
		"with a file":  {[]SubmitRootItem{dir, file}, 1, JobStatusPending},
		"only folders": {[]SubmitRootItem{dir}, 0, JobStatusPending},
		"nothing":      {nil, 0, JobStatusCompleted},
	} {
		j, _, err := st.CreateJob("pc", "PC", CreateJobRequest{ScanMode: ScanModeManifest}, []byte("x"), time.Now().Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if err := st.AppendManifestItems(j.ID, c.items, true); err != nil {
			t.Fatal(err)
		}
		got, _ := st.GetJob(j.ID)
		if got.TotalItems != c.total || got.Status != c.status {
			t.Errorf("%s: total=%d status=%s, want %d %s", name, got.TotalItems, got.Status, c.total, c.status)
		}
	}
}

// hashRcd answers one async operations/hashsumfile call.
type hashRcd struct {
	mu     sync.Mutex
	hash   string
	fail   string
	hang   bool
	start  map[string]any
	stops  int
	polled chan struct{}
	once   sync.Once
}

func (h *hashRcd) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string]any{}
	switch r.URL.Path {
	case "/operations/hashsumfile":
		h.start = body
		out["jobid"] = 7
	case "/job/status":
		switch {
		case h.hang && h.stops == 0:
			out["finished"] = false
			out["group"] = h.start["_group"]
			h.once.Do(func() { close(h.polled) })
		case h.fail != "":
			out = map[string]any{"finished": true, "success": false, "error": h.fail}
		default:
			out = map[string]any{"finished": true, "success": true, "output": map[string]any{"hash": h.hash, "hashType": "md5"}}
		}
	case "/job/stop":
		h.stops++
	case "/core/stats-delete":
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(out)
}

func hashBackend(t *testing.T, h *hashRcd) *RcloneBackend {
	t.Helper()
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return NewRcloneBackend(ts.URL, "", "", 5*time.Millisecond)
}

func TestRcloneBackend_FileMD5(t *testing.T) {
	spec := cloudrelay.RemoteSpec{Type: "ftp"}
	h := &hashRcd{hash: "0CC175B9C0F1B6A831C399E269772661"}
	sum, err := hashBackend(t, h).FileMD5(context.Background(), "job", 3, spec, "/d\\a.rar")
	if err != nil || sum != md5A {
		t.Fatalf("FileMD5 = %q, %v", sum, err)
	}
	if h.start["remote"] != "d/a.rar" || h.start["hashType"] != "md5" || h.start["download"] != true || h.start["_async"] != true || h.start["_group"] == nil {
		t.Fatalf("unexpected request: %v", h.start)
	}

	for name, h := range map[string]*hashRcd{
		"failed job": {fail: "read error"},
		"empty":      {hash: ""},
		"garbage":    {hash: "UNSUPPORTED"},
		"short":      {hash: "abc123"},
	} {
		if sum, err := hashBackend(t, h).FileMD5(context.Background(), "job", 3, spec, "a"); err == nil || sum != "" {
			t.Errorf("%s: FileMD5 = %q, %v", name, sum, err)
		}
	}
}

func TestRcloneBackend_FileMD5CancelStopsJob(t *testing.T) {
	h := &hashRcd{hang: true, polled: make(chan struct{})}
	backend := hashBackend(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-h.polled; cancel() }()
	_, err := backend.FileMD5(ctx, "job", 3, cloudrelay.RemoteSpec{Type: "ftp"}, "a")
	h.mu.Lock()
	defer h.mu.Unlock()
	if !errors.Is(err, context.Canceled) || h.stops == 0 {
		t.Fatalf("err=%v job/stop calls=%d", err, h.stops)
	}
}
