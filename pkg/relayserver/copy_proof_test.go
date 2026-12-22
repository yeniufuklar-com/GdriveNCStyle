package relayserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/cloudrelay"
)

// fakeRcd behaves like rclone rcd for one file operations: a copyfile onto a
// target of equal size and mod time is skipped unless it honours IgnoreTimes.
type fakeRcd struct {
	mu            sync.Mutex
	files         map[string]rcListItem // "<remote>/<path>"
	ignoreConfig  bool                  // an rcd that drops _config
	failStats     bool
	failDeletes   int
	stats         map[string]int // group -> transfers
	checks        map[string]int
	configs       []any
	transferCount int
}

func newFakeRcd() *fakeRcd {
	return &fakeRcd{files: map[string]rcListItem{}, stats: map[string]int{}, checks: map[string]int{}}
}

func (f *fakeRcd) put(remote, p string, size int64, md5 string) {
	it := rcListItem{Path: p, Name: baseNameFromRel(p), Size: size, ModTime: "2026-01-02T03:04:05Z"}
	if md5 != "" {
		it.Hashes = map[string]string{"md5": md5}
	}
	f.files[remote+"/"+p] = it
}

func (f *fakeRcd) has(remote, p string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.files[remote+"/"+p]
	return ok
}

func (f *fakeRcd) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	name := func(k string) string {
		m, _ := body[k].(map[string]any)
		s, _ := m["_name"].(string)
		return s
	}
	str := func(k string) string { s, _ := body[k].(string); return s }
	f.mu.Lock()
	defer f.mu.Unlock()
	var out any = map[string]any{}
	switch r.URL.Path {
	case "/operations/stat":
		if it, ok := f.files[name("fs")+"/"+str("remote")]; ok {
			out = map[string]any{"item": it}
		} else {
			out = map[string]any{"item": nil}
		}
	case "/operations/copyfile":
		f.configs = append(f.configs, body["_config"])
		cfg, _ := body["_config"].(map[string]any)
		src := f.files[name("srcFs")+"/"+str("srcRemote")]
		key := name("dstFs") + "/" + str("dstRemote")
		old, exists := f.files[key]
		if exists && old.Size == src.Size && old.ModTime == src.ModTime && (f.ignoreConfig || cfg["IgnoreTimes"] != true) {
			f.checks[str("_group")]++
		} else {
			src.Path, src.Name = str("dstRemote"), baseNameFromRel(str("dstRemote"))
			f.files[key] = src
			f.stats[str("_group")]++
			f.transferCount++
		}
		out = map[string]any{"jobid": 9}
	case "/job/list":
		out = map[string]any{"runningIds": []int{}}
	case "/job/status":
		out = map[string]any{"finished": true, "success": true}
	case "/core/stats":
		if f.failStats {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		out = map[string]any{"transfers": f.stats[str("group")], "checks": f.checks[str("group")], "bytes": 0}
	case "/core/stats-delete":
		delete(f.stats, str("group"))
		delete(f.checks, str("group"))
	case "/operations/deletefile":
		if f.failDeletes > 0 {
			f.failDeletes--
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		delete(f.files, name("fs")+"/"+str("remote"))
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(out)
}

type rcdRig struct {
	st  *Store
	eng *Engine
	rcd *fakeRcd
	job *RelayJob
}

func runRcdJob(t *testing.T, rcd *fakeRcd, op, policy, path string) *rcdRig {
	t.Helper()
	ts := httptest.NewServer(rcd)
	t.Cleanup(ts.Close)
	st := openTestStore(t)
	cipher, _ := NewEnvelopeCipher(testMasterKey(t))
	eng := NewEngine(st, cipher, NewRcloneBackend(ts.URL, "", "", 5*time.Millisecond), DefaultConfig())
	if err := eng.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(eng.Stop)
	spec := func(n string) cloudrelay.RemoteSpec {
		return cloudrelay.RemoteSpec{Type: "sftp", Label: n, Params: map[string]any{"_name": n}}
	}
	env := CredentialEnvelope{Src: spec("src"), Dst: spec("dst")}
	blob, _ := cipher.Encrypt(env)
	j, _, err := st.CreateJob("pc", "PC", CreateJobRequest{OpType: op, ConflictPolicy: policy, ScanMode: ScanModeManifest, ManifestComplete: true, ManifestItems: []SubmitRootItem{{Path: path, Name: path}}, Credentials: env}, blob, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	eng.Wake()
	return &rcdRig{st: st, eng: eng, rcd: rcd, job: j}
}

func (r *rcdRig) wait(t *testing.T, status string) RelayItem {
	t.Helper()
	waitForJobStatus(t, r.st, r.job.ID, status)
	items, err := r.st.ListJobItems(r.job.ID, 0, 10)
	if err != nil || len(items) != 1 {
		t.Fatalf("list items: %v %+v", err, items)
	}
	return items[0]
}

// sameLooking is a target that rclone would take for the source without hashing.
func sameLooking(size int64, srcMD5, dstMD5 string) *fakeRcd {
	rcd := newFakeRcd()
	rcd.put("src", "a.bin", size, srcMD5)
	rcd.put("dst", "a.bin", size, dstMD5)
	return rcd
}

func TestRcloneCopy_OverwriteTransfersSameLookingTarget(t *testing.T) {
	rcd := sameLooking(100, "", "")
	runRcdJob(t, rcd, OpTypeMove, ConflictOverwrite, "a.bin").wait(t, JobStatusCompleted)
	if rcd.transferCount != 1 || rcd.has("src", "a.bin") {
		t.Fatalf("expected one real transfer and the source removed, transfers=%d", rcd.transferCount)
	}
	if cfg, _ := rcd.configs[0].(map[string]any); cfg["IgnoreTimes"] != true {
		t.Fatalf("copyfile must send _config.IgnoreTimes, got %v", rcd.configs[0])
	}
}

func TestRcloneCopy_SkippedTransferKeepsSource(t *testing.T) {
	for name, set := range map[string]func(*fakeRcd){
		"config ignored":   func(f *fakeRcd) { f.ignoreConfig = true },
		"stats unreadable": func(f *fakeRcd) { f.failStats = true },
	} {
		t.Run(name, func(t *testing.T) {
			rcd := sameLooking(100, "", "")
			set(rcd)
			it := runRcdJob(t, rcd, OpTypeMove, ConflictOverwrite, "a.bin").wait(t, JobStatusFailed)
			if !rcd.has("src", "a.bin") {
				t.Fatal("DATA LOSS: source deleted without a proven transfer")
			}
			if it.Status != ItemStatusFailed || it.Error != noteTransferUnproven {
				t.Fatalf("expected a clear failure, got %q %q", it.Status, it.Error)
			}
		})
	}
}

func TestRcloneCopy_UnprovenPlainCopy(t *testing.T) {
	cases := map[string]struct {
		srcMD5, dstMD5, status string
	}{
		"equal hash":     {"abc", "abc", JobStatusCompleted},
		"different hash": {"abc", "def", JobStatusFailed},
		"no hash":        {"", "", JobStatusFailed},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			rcd := sameLooking(100, c.srcMD5, c.dstMD5)
			rcd.ignoreConfig = true
			runRcdJob(t, rcd, OpTypeCopy, ConflictOverwrite, "a.bin").wait(t, c.status)
			if !rcd.has("src", "a.bin") {
				t.Fatal("copy removed the source")
			}
		})
	}
}

func TestRcloneCopy_ZeroByteTransfer(t *testing.T) {
	rcd := newFakeRcd()
	rcd.put("src", "empty", 0, "")
	runRcdJob(t, rcd, OpTypeMove, ConflictSmartSkip, "empty").wait(t, JobStatusCompleted)
	if rcd.has("src", "empty") || !rcd.has("dst", "empty") {
		t.Fatal("zero byte move did not finish")
	}
}

// The first attempt writes the target and fails to delete the source.
func TestRcloneCopy_RetryAfterTargetWasWritten(t *testing.T) {
	rcd := newFakeRcd()
	rcd.put("src", "a.bin", 100, "")
	rcd.failDeletes = 1
	r := runRcdJob(t, rcd, OpTypeMove, ConflictOverwrite, "a.bin")
	r.wait(t, JobStatusFailed)
	if _, err := r.eng.RetryFailedItems(r.job.ID); err != nil {
		t.Fatal(err)
	}
	r.wait(t, JobStatusCompleted)
	if rcd.transferCount != 2 || rcd.has("src", "a.bin") {
		t.Fatalf("retry must transfer again and finish, transfers=%d", rcd.transferCount)
	}
}
