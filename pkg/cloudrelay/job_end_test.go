package cloudrelay

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// endRC is an rc server with one copy job and switchable faults.
type endRC struct {
	mu           sync.Mutex
	group        string
	running      bool
	stops        int
	statusFails  int  // the next n job/status calls fail
	dropStart    bool // start the job, then lose the reply
	ignoreStop   bool // the job does not react to job/stop
	groupGone    bool // the stats group was evicted
	srcMD5       string
	dstMD5       string
	finishAfter  int // status calls until the job finishes by itself
	statusCalls  int
	controlCalls map[string]string // rc path -> _group
}

func (f *endRC) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.controlCalls == nil {
		f.controlCalls = map[string]string{}
	}
	if r.URL.Path != "/operations/copyfile" {
		g, _ := body["_group"].(string)
		f.controlCalls[r.URL.Path] = g
	}
	var out any = map[string]any{}
	switch r.URL.Path {
	case "/operations/copyfile":
		f.group, _ = body["_group"].(string)
		f.running = true
		if f.dropStart {
			panic(http.ErrAbortHandler)
		}
		out = map[string]any{"jobid": 7}
	case "/job/status":
		if f.statusFails > 0 {
			f.statusFails--
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		f.statusCalls++
		if f.finishAfter > 0 && f.statusCalls >= f.finishAfter {
			f.running = false
		}
		out = map[string]any{"finished": !f.running, "success": !f.running && f.stops == 0, "group": f.group}
	case "/job/list":
		ids := []int64{}
		if f.running {
			ids = []int64{7}
		}
		out = map[string]any{"runningIds": ids}
	case "/job/stop":
		f.stops++
		if !f.ignoreStop {
			f.running = false
		}
	case "/core/stats":
		n := 1
		if f.groupGone {
			n = 0
		}
		out = map[string]any{"transfers": n}
	case "/operations/stat":
		fs, _ := body["fs"].(map[string]any)
		md5 := f.srcMD5
		if fs["_name"] == "dst" {
			md5 = f.dstMD5
		}
		out = map[string]any{"item": map[string]any{"Size": 5, "Hashes": map[string]string{"md5": md5}}}
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (f *endRC) state() (running bool, stops int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running, f.stops
}

func runEndRC(t *testing.T, f *endRC) error {
	t.Helper()
	old := JobEndTimeout
	JobEndTimeout = time.Second
	t.Cleanup(func() { JobEndTimeout = old })
	ts := httptest.NewServer(f)
	t.Cleanup(ts.Close)
	p, err := NewRcloneDaemonProvider(RcloneDaemonOptions{EndpointURL: ts.URL, PollInterval: 5 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	spec := func(n string) RemoteSpec {
		return RemoteSpec{Type: "sftp", Params: map[string]any{"_name": n}, RemotePath: "a"}
	}
	_, err = p.CopyFile(context.Background(), CopyFileRequest{JobID: "j", TaskID: "t", Src: spec("src"), Dst: spec("dst"), ExpectedSize: 5}, nil)
	return err
}

func TestJobEnd_TransientStatusErrorsAreTolerated(t *testing.T) {
	f := &endRC{statusFails: 3, finishAfter: 1}
	if err := runEndRC(t, f); err != nil {
		t.Fatal(err)
	}
}

func TestJobEnd_PersistentStatusErrorsStopTheJob(t *testing.T) {
	f := &endRC{statusFails: StatusErrorLimit}
	err := runEndRC(t, f)
	if err == nil || errors.Is(err, ErrJobMayBeRunning) {
		t.Fatalf("expected a confirmed failure, got %v", err)
	}
	if running, stops := f.state(); running || stops == 0 {
		t.Fatalf("job left running (stops=%d)", stops)
	}
}

func TestJobEnd_LostStartReplyStopsTheJob(t *testing.T) {
	f := &endRC{dropStart: true}
	err := runEndRC(t, f)
	if err == nil || errors.Is(err, ErrJobMayBeRunning) {
		t.Fatalf("expected a confirmed failure, got %v", err)
	}
	if running, stops := f.state(); running || stops == 0 {
		t.Fatalf("job left running (stops=%d)", stops)
	}
}

func TestJobEnd_UnconfirmedEndIsReported(t *testing.T) {
	for name, f := range map[string]*endRC{
		"status errors": {statusFails: StatusErrorLimit, ignoreStop: true},
		"lost start":    {dropStart: true, ignoreStop: true},
	} {
		t.Run(name, func(t *testing.T) {
			err := runEndRC(t, f)
			var unc *UnconfirmedJobError
			if !errors.As(err, &unc) || !errors.Is(err, ErrJobMayBeRunning) {
				t.Fatalf("got %v", err)
			}
			f.mu.Lock()
			f.ignoreStop = false
			f.mu.Unlock()
			if err := unc.Confirm(context.Background()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestJobEnd_EvictedStatsGroup(t *testing.T) {
	if err := runEndRC(t, &endRC{groupGone: true, finishAfter: 1, srcMD5: "ab", dstMD5: "ab"}); err != nil {
		t.Errorf("a target proven by size and MD5 is a good copy: %v", err)
	}
	for _, md5 := range []string{"", "cd"} {
		err := runEndRC(t, &endRC{groupGone: true, finishAfter: 1, srcMD5: "ab", dstMD5: md5})
		if !errors.Is(err, ErrTransferNotProven) {
			t.Errorf("md5 %q: got %v", md5, err)
		}
	}
}

func TestJobEnd_ControlCallsShareOneGroup(t *testing.T) {
	f := &endRC{statusFails: StatusErrorLimit, groupGone: true}
	_ = runEndRC(t, f)
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, path := range []string{"/job/status", "/job/stop", "/core/stats-delete"} {
		if f.controlCalls[path] != ControlStatsGroup {
			t.Errorf("%s: _group=%q", path, f.controlCalls[path])
		}
	}
}

// A restarted rcd numbers its jobs from 1 again.
func TestJobEnd_NeverStopsAnotherCopysJob(t *testing.T) {
	f := &endRC{group: "rs_other_1", running: true}
	ts := httptest.NewServer(f)
	defer ts.Close()
	p, err := NewRcloneDaemonProvider(RcloneDaemonOptions{EndpointURL: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := StopJob(context.Background(), p.postRC, 7, "rs_mine_1"); err != nil {
		t.Fatal(err)
	}
	if _, stops := f.state(); stops != 0 {
		t.Fatal("stopped a foreign job")
	}
}
