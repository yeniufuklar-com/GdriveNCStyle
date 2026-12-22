package relayserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/cloudrelay"
)

// A copy whose end is not confirmed keeps its target reserved until it is.
func TestEngine_UnconfirmedCopyKeepsTargetReserved(t *testing.T) {
	mb := newMockBackend()
	now := time.Now().UTC()
	mb.putFile("src1", "x.txt", 10, "", now)
	mb.putFile("src2", "x.txt", 20, "", now)
	var mu sync.Mutex
	ended := false
	var copies []string
	mb.onCopyStart = func(jobID, _ string) {
		mu.Lock()
		copies = append(copies, jobID)
		mu.Unlock()
	}
	var once sync.Once
	mb.copyErrHook = func(string, string) (err error) {
		once.Do(func() {
			err = &cloudrelay.UnconfirmedJobError{Cause: errors.New("status lost"), Confirm: func(context.Context) error {
				mu.Lock()
				defer mu.Unlock()
				if !ended {
					return errors.New("still running")
				}
				return nil
			}}
		})
		return err
	}
	r := newSafetyRig(t, mb, 2)
	r.eng.endRetry = 10 * time.Millisecond
	first := r.submit(OpTypeMove, ConflictOverwrite, "src1", "dst", item("x.txt", ""))
	r.done(first.ID)
	second := r.submit(OpTypeMove, ConflictOverwrite, "src2", "dst", item("x.txt", ""))
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	started := len(copies)
	ended = true
	mu.Unlock()
	if started != 1 {
		t.Fatalf("a second copy wrote a target rclone may still be writing")
	}
	r.done(second.ID)
	requireKept(t, mb, "dst", []string{"src1", "src2"}, 20)
}

// The engine picks nothing before the copies of an earlier run are stopped.
func TestEngine_StopsOrphanCopiesBeforeScheduling(t *testing.T) {
	var mu sync.Mutex
	running := true
	var stopped []float64
	rcd := newFakeRcd()
	rcd.put("src", "a.bin", 5, "")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch req.URL.Path {
		case "/job/list":
			ids := []int{2} // someone else's job
			if running {
				ids = []int{1, 2}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"runningIds": ids})
			return
		case "/job/status", "/job/stop":
			var body map[string]any
			_ = json.NewDecoder(req.Body).Decode(&body)
			id, _ := body["jobid"].(float64)
			if id == 9 {
				_ = json.NewEncoder(w).Encode(map[string]any{"finished": true, "success": true})
				return
			}
			if req.URL.Path == "/job/stop" {
				stopped = append(stopped, id)
				running = false
				_ = json.NewEncoder(w).Encode(map[string]any{})
				return
			}
			group := map[float64]string{1: "rs_old_1", 2: "nc_other"}[id]
			_ = json.NewEncoder(w).Encode(map[string]any{"finished": false, "group": group})
			return
		case "/operations/copyfile":
			if running {
				t.Error("copy started while an orphan copy was running")
			}
		}
		rcd.ServeHTTP(w, req)
	}))
	t.Cleanup(ts.Close)
	st := openTestStore(t)
	cipher, _ := NewEnvelopeCipher(testMasterKey(t))
	spec := func(n string) cloudrelay.RemoteSpec {
		return cloudrelay.RemoteSpec{Type: "sftp", Label: n, Params: map[string]any{"_name": n}}
	}
	env := CredentialEnvelope{Src: spec("src"), Dst: spec("dst")}
	blob, _ := cipher.Encrypt(env)
	j, _, err := st.CreateJob("pc", "PC", CreateJobRequest{OpType: OpTypeCopy, ConflictPolicy: ConflictOverwrite, ScanMode: ScanModeManifest, ManifestComplete: true, ManifestItems: []SubmitRootItem{item("a.bin", "")}, Credentials: env}, blob, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	eng := NewEngine(st, cipher, NewRcloneBackend(ts.URL, "", "", 5*time.Millisecond), DefaultConfig())
	if err := eng.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(eng.Stop)
	waitForJobStatus(t, st, j.ID, JobStatusCompleted)
	mu.Lock()
	defer mu.Unlock()
	if len(stopped) != 1 || stopped[0] != 1 {
		t.Errorf("stopped jobs: %v", stopped)
	}
}

// A move whose counters are gone completes when size and MD5 prove the copy.
func TestRcloneMove_UnprovenButHashEqual(t *testing.T) {
	rcd := sameLooking(100, "abc", "abc")
	rcd.ignoreConfig = true
	runRcdJob(t, rcd, OpTypeMove, ConflictOverwrite, "a.bin").wait(t, JobStatusCompleted)
	if rcd.has("src", "a.bin") || !rcd.has("dst", "a.bin") {
		t.Fatal("expected a completed move")
	}
}

func TestRcloneBackend_ControlCallsShareOneGroup(t *testing.T) {
	var mu sync.Mutex
	var bad []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(req.Body).Decode(&body)
		if body["_group"] != cloudrelay.ControlStatsGroup && !strings.HasSuffix(req.URL.Path, "copyfile") {
			mu.Lock()
			bad = append(bad, req.URL.Path)
			mu.Unlock()
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer ts.Close()
	b := NewRcloneBackend(ts.URL, "", "", time.Millisecond)
	ctx := context.Background()
	spec := cloudrelay.RemoteSpec{Type: "sftp"}
	_, _, _ = b.Stat(ctx, spec, "a")
	_ = b.DeleteFile(ctx, spec, "a")
	_ = b.MakeDir(ctx, spec, "a")
	_ = b.RemoveEmptyDir(ctx, spec, "a")
	_, _ = b.HealthCheck(ctx)
	if len(bad) > 0 {
		t.Errorf("calls without the control group: %v", bad)
	}
}
