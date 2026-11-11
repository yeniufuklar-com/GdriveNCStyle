//go:build spike

// Final real-Drive check of the WP6 implementation (GDT_SPIKE_MODE=final).
//
// Unlike the S6.1 / S6.1b modes this one drives the APP's own code paths:
// NCommander GDriveFileSource (EnsureDirectory, Upload, ServerSideCopy) and
// the upload tab's UploadEngine.EnsureDriveFolder, on one drive.Service built
// the way pkg/gdrive/auth.go builds it (oauth2 transport wrapped in
// gdrive.BackoffTransport with the account throttle, service bound to the
// throttle → one ID pool + folder resolver per account).
//
// Below the BackoffTransport sits a counting / fault-injecting RoundTripper:
// it records every request (method, URL path, status, whether a create/copy
// body carried an "id"), paces requests, and can — one shot — let a real POST
// reach Drive, discard the real response and return a connection error
// ("lost response").
//
// Requires GDT_SPIKE_ROOT (existing spike root). Creates wp6-final-<ts> under
// it; nothing is deleted or trashed. Never prints token/credential contents.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/pkg/ncommander"
)

type reqRec struct {
	Phase     string `json:"phase"`
	Method    string `json:"method"`
	Path      string `json:"path"`
	Status    int    `json:"status"`
	Err       string `json:"err,omitempty"`
	Kind      string `json:"kind,omitempty"` // generateIds|create_folder|create_file|copy|list|get|other
	HasID     bool   `json:"has_id,omitempty"`
	Faulted   bool   `json:"faulted,omitempty"`
	ElapsedMs int64  `json:"elapsed_ms"`
	AtMs      int64  `json:"at_ms"`
}

type faultRT struct {
	base  http.RoundTripper
	pace  time.Duration
	mu    sync.Mutex
	last  time.Time
	phase atomic.Value // string
	armed atomic.Value // string: "", "folder", "upload", "copy"
	recs  []reqRec
}

func (f *faultRT) setPhase(p string) { f.phase.Store(p) }
func (f *faultRT) arm(kind string)   { f.armed.Store(kind) }

func classify(req *http.Request) string {
	p := req.URL.Path
	switch {
	case strings.HasSuffix(p, "/generateIds"):
		return "generateIds"
	case req.Method == http.MethodPost && strings.HasSuffix(p, "/copy"):
		return "copy"
	case req.Method == http.MethodPost && strings.HasPrefix(p, "/upload/drive/v3/files"):
		return "create_file"
	case req.Method == http.MethodPost && strings.TrimRight(p, "/") == "/drive/v3/files":
		return "create_folder" // metadata-only create (folders here)
	case req.Method == http.MethodGet && strings.TrimRight(p, "/") == "/drive/v3/files":
		return "list"
	case req.Method == http.MethodGet && strings.HasPrefix(p, "/drive/v3/files/"):
		return "get"
	}
	return "other"
}

type teeBody struct {
	io.ReadCloser
	buf *bytes.Buffer
}

func (t teeBody) Read(p []byte) (int, error) {
	n, err := t.ReadCloser.Read(p)
	if n > 0 && t.buf.Len() < 64*1024 {
		t.buf.Write(p[:n])
	}
	return n, err
}

func (f *faultRT) RoundTrip(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	if d := time.Until(f.last.Add(f.pace)); d > 0 {
		time.Sleep(d)
	}
	f.last = time.Now()
	f.mu.Unlock()

	kind := classify(req)
	var buf *bytes.Buffer
	if req.Method == http.MethodPost && req.Body != nil {
		buf = &bytes.Buffer{}
		req.Body = teeBody{req.Body, buf}
	}
	phase, _ := f.phase.Load().(string)
	rec := reqRec{Phase: phase, Method: req.Method, Path: req.URL.Path, Kind: kind, AtMs: now()}

	fault := false
	if a, _ := f.armed.Load().(string); a != "" {
		if (a == "folder" && kind == "create_folder") || (a == "upload" && kind == "create_file") || (a == "copy" && kind == "copy") {
			fault = f.armed.CompareAndSwap(a, "")
		}
	}

	t := time.Now()
	resp, err := f.base.RoundTrip(req)
	rec.ElapsedMs = ms(time.Since(t))
	if buf != nil {
		b := buf.Bytes()
		rec.HasID = bytes.Contains(b, []byte(`"id":"`)) || bytes.Contains(b, []byte(`"id": "`))
	}
	if err != nil {
		rec.Err = fmt.Sprintf("%T", err)
	} else {
		rec.Status = resp.StatusCode
	}
	if fault && err == nil {
		// The real request reached Drive and was processed; the client never
		// sees the answer.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		rec.Faulted = true
		f.record(rec)
		fmt.Printf("  [fault] %s %s real_status=%d -> response dropped, connection error returned\n", req.Method, req.URL.Path, rec.Status)
		return nil, &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer (spike: response dropped)")}
	}
	f.record(rec)
	return resp, err
}

func (f *faultRT) record(r reqRec) {
	f.mu.Lock()
	f.recs = append(f.recs, r)
	f.mu.Unlock()
}

func (f *faultRT) phaseRecs(phase string) []reqRec {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []reqRec
	for _, r := range f.recs {
		if r.Phase == phase {
			out = append(out, r)
		}
	}
	return out
}

type phaseStats struct {
	Requests    int      `json:"requests"`
	GenerateIds int      `json:"generate_ids"`
	CreatesCopy int      `json:"create_or_copy_posts"`
	WithID      int      `json:"create_or_copy_with_id"`
	Faulted     int      `json:"faulted"`
	Statuses    []string `json:"create_copy_statuses"`
}

func statsOf(rs []reqRec) phaseStats {
	var s phaseStats
	for _, r := range rs {
		s.Requests++
		switch r.Kind {
		case "generateIds":
			s.GenerateIds++
		case "create_folder", "create_file", "copy":
			s.CreatesCopy++
			if r.HasID {
				s.WithID++
			}
			st := fmt.Sprint(r.Status)
			if r.Err != "" {
				st = r.Err
			}
			if r.Faulted {
				st += "(dropped)"
			}
			s.Statuses = append(s.Statuses, r.Kind+":"+st)
		}
		if r.Faulted {
			s.Faulted++
		}
	}
	return s
}

type finalCheck struct {
	Name     string     `json:"name"`
	Expected string     `json:"expected"`
	Observed string     `json:"observed"`
	Pass     bool       `json:"pass"`
	Stats    phaseStats `json:"stats"`
	Errors   []string   `json:"errors,omitempty"`
}

func runFinal(ctx context.Context, ts oauth2.TokenSource, tokPath, rootID, outPath string) {
	base := http.DefaultTransport.(*http.Transport).Clone()
	frt := &faultRT{base: base, pace: 700 * time.Millisecond}
	frt.setPhase("setup")
	logf := func(level, msg string) {
		if strings.Contains(msg, "@") {
			msg = "[redacted: contains @]"
		}
		if level == "DEBUG" {
			return
		}
		fmt.Printf("  app[%s] %s\n", level, msg)
	}
	// Same layering as pkg/gdrive/auth.go getClientForTokenFile, with the
	// in-memory token source (never written back) and the fault RT under it.
	bt := gdrive.NewBackoffTransport(&oauth2.Transport{Source: ts, Base: frt}, logf)
	bt.Throttle = gdrive.ThrottleForTokenFile(tokPath)
	client := &http.Client{Transport: bt}
	srv, err := drive.NewService(ctx, option.WithHTTPClient(client))
	if err != nil {
		fmt.Println("drive.NewService failed (class):", fmt.Sprintf("%T", err))
		os.Exit(2)
	}
	gdrive.BindServiceThrottle(srv, bt.Throttle)
	gdrive.SetStrictIdempotentCreate(true)
	gdrive.SetIdempotentCreateLogger(logf)

	out := map[string]any{"started_at": time.Now().UTC().Format(time.RFC3339), "spike_root_id": rootID}
	var checks []finalCheck
	saveFinal := func() {
		out["checks"] = checks
		frt.mu.Lock()
		out["requests"] = frt.recs
		out["total_requests"] = len(frt.recs)
		frt.mu.Unlock()
		out["finished_at"] = time.Now().UTC().Format(time.RFC3339)
		b, _ := json.MarshalIndent(out, "", "  ")
		_ = os.WriteFile(outPath, b, 0o600)
	}
	defer saveFinal()

	// --- setup: wp6-final-<ts> under the spike root -----------------------
	wName := "wp6-final-" + time.Now().UTC().Format("20060102T150405Z")
	w, err := srv.Files.Create(&drive.File{Name: wName, MimeType: folderMime, Parents: []string{rootID}}).
		Context(ctx).Fields("id").SupportsAllDrives(true).Do()
	if err != nil {
		var c Call
		fillErr(&c, err)
		fmt.Printf("setup failed: status=%d reason=%s class=%s\n", c.Status, c.Reason, c.ErrClass)
		return
	}
	wID := w.Id
	out["final_folder_id"] = wID
	out["final_folder_name"] = wName
	fmt.Println("FINAL_FOLDER_ID=" + wID)

	// Virtual path of the test folder inside NCommander; seeded in the cache
	// so NCommander never resolves anything above it (no listing of the
	// account root).
	vRoot := "/GDriveTools-TEST/spike-root"
	vW := vRoot + "/" + wName
	newNC := func() *ncommander.GDriveFileSource {
		s := ncommander.NewGDriveFileSource(srv)
		s.SetFolderCache(vRoot, rootID, 6*time.Hour)
		s.SetFolderCache(vW, wID, 6*time.Hour)
		return s
	}
	countNamed := func(parent, name string, folder bool) (int, error) {
		q := fmt.Sprintf("'%s' in parents and name='%s' and trashed=false", parent, name)
		if folder {
			q += " and mimeType='" + folderMime + "'"
		}
		fl, err := srv.Files.List().Context(ctx).Q(q).Fields("files(id)").SupportsAllDrives(true).IncludeItemsFromAllDrives(true).Do()
		if err != nil {
			return -1, err
		}
		return len(fl.Files), nil
	}
	errs := func(es ...error) []string {
		var o []string
		for _, e := range es {
			if e != nil {
				o = append(o, e.Error())
			}
		}
		return o
	}

	// --- Check 1: normal NC flow ------------------------------------------
	frt.setPhase("c1")
	nc := newNC()
	n2ID, e1 := nc.EnsureDirectory(ctx, vW+"/n1/n2")
	var upErrs []error
	for i := 1; i <= 3; i++ {
		body := []byte(fmt.Sprintf("wp6 final check file %d\n", i))
		upErrs = append(upErrs, nc.Upload(ctx, bytes.NewReader(body), fmt.Sprintf("%s/n1/n2/f%d.txt", vW, i), int64(len(body)), nil, nil))
	}
	cp, e2 := nc.ServerSideCopy(ctx, vW+"/n1/n2/f1.txt", vW+"/n1", "f1-copy.txt")
	frt.setPhase("c1-verify")
	n1ID, _ := nc.ResolveFolderID(ctx, vW+"/n1")
	cN1, _ := countNamed(wID, "n1", true)
	cN2, _ := countNamed(n1ID, "n2", true)
	cF := 0
	for i := 1; i <= 3; i++ {
		c, _ := countNamed(n2ID, fmt.Sprintf("f%d.txt", i), false)
		cF += c
	}
	cCp, _ := countNamed(n1ID, "f1-copy.txt", false)
	st := statsOf(frt.phaseRecs("c1"))
	cpID := ""
	if cp != nil {
		cpID = cp.Id
	}
	ch1 := finalCheck{
		Name:     "1-normal",
		Expected: "n1=1 n2=1 files=3 copy=1; generateIds>=1; every create/copy POST carries an id",
		Observed: fmt.Sprintf("n1=%d n2=%d files=%d copy=%d (copy id %s); generateIds=%d; create/copy POSTs=%d with id=%d", cN1, cN2, cF, cCp, cpID, st.GenerateIds, st.CreatesCopy, st.WithID),
		Stats:    st,
		Errors:   errs(append([]error{e1, e2}, upErrs...)...),
	}
	ch1.Pass = cN1 == 1 && cN2 == 1 && cF == 3 && cCp == 1 && st.GenerateIds >= 1 && st.CreatesCopy > 0 && st.CreatesCopy == st.WithID && len(ch1.Errors) == 0
	checks = append(checks, ch1)
	fmt.Printf("CHECK %s pass=%v :: %s\n", ch1.Name, ch1.Pass, ch1.Observed)
	saveFinal()

	// --- Check 2: lost response on a real create/upload/copy --------------
	frt.setPhase("c2-setup")
	lostID, e0 := nc.EnsureDirectory(ctx, vW+"/lost")
	frt.setPhase("c2-folder")
	frt.arm("folder")
	_, e3 := nc.EnsureDirectory(ctx, vW+"/lost/fold")
	frt.arm("")
	frt.setPhase("c2-upload")
	frt.arm("upload")
	ub := []byte("wp6 final lost-response upload\n")
	e4 := nc.Upload(ctx, bytes.NewReader(ub), vW+"/lost/up.txt", int64(len(ub)), nil, nil)
	frt.arm("")
	frt.setPhase("c2-copy")
	frt.arm("copy")
	_, e5 := nc.ServerSideCopy(ctx, vW+"/n1/n2/f2.txt", vW+"/lost", "copy.txt")
	frt.arm("")
	frt.setPhase("c2-verify")
	cFold, _ := countNamed(lostID, "fold", true)
	cUp, _ := countNamed(lostID, "up.txt", false)
	cCopy, _ := countNamed(lostID, "copy.txt", false)
	for _, part := range []struct {
		phase, name string
		n           int
		err         error
	}{{"c2-folder", "2a-lost-folder", cFold, e3}, {"c2-upload", "2b-lost-upload", cUp, e4}, {"c2-copy", "2c-lost-copy", cCopy, e5}} {
		st := statsOf(frt.phaseRecs(part.phase))
		c := finalCheck{
			Name:     part.name,
			Expected: "one dropped POST, retried with the same id, 409 fileIdInUse, adopted; exactly 1 object; no error",
			Observed: fmt.Sprintf("objects=%d; create/copy POSTs=%v; with id=%d/%d; faulted=%d", part.n, st.Statuses, st.WithID, st.CreatesCopy, st.Faulted),
			Stats:    st,
			Errors:   errs(part.err),
		}
		c.Pass = part.n == 1 && st.Faulted == 1 && part.err == nil && st.WithID == st.CreatesCopy
		checks = append(checks, c)
		fmt.Printf("CHECK %s pass=%v :: %s %v\n", c.Name, c.Pass, c.Observed, c.Errors)
	}
	if e0 != nil {
		checks = append(checks, finalCheck{Name: "2-setup", Errors: errs(e0)})
	}
	saveFinal()

	// --- Check 3: upload tab + NCommander concurrently --------------------
	frt.setPhase("c3")
	ue := gdrive.NewUploadEngine(srv, logf, func(string, interface{}) {})
	nc3 := newNC()
	var wg sync.WaitGroup
	start := make(chan struct{})
	ids := make([]string, 8)
	cerrs := make([]error, 8)
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			<-start
			ids[i] = ue.EnsureDriveFolder(wID, "cross/a/b")
			if ids[i] == "" {
				cerrs[i] = errors.New("upload tab EnsureDriveFolder returned empty id")
			}
		}(i)
		go func(i int) {
			defer wg.Done()
			<-start
			ids[4+i], cerrs[4+i] = nc3.EnsureDirectory(ctx, vW+"/cross/a/b")
		}(i)
	}
	close(start)
	wg.Wait()
	frt.setPhase("c3-verify")
	same := true
	for _, id := range ids {
		if id != ids[0] {
			same = false
		}
	}
	cCross, _ := countNamed(wID, "cross", true)
	crossID, _ := nc3.ResolveFolderID(ctx, vW+"/cross")
	aID, _ := nc3.ResolveFolderID(ctx, vW+"/cross/a")
	cA, _ := countNamed(crossID, "a", true)
	cB, _ := countNamed(aID, "b", true)
	st3 := statsOf(frt.phaseRecs("c3"))
	ch3 := finalCheck{
		Name:     "3-cross-engine",
		Expected: "cross=1 a=1 b=1; all 8 callers get the same id",
		Observed: fmt.Sprintf("cross=%d a=%d b=%d; same id for all 8=%v; create POSTs=%d with id=%d", cCross, cA, cB, same, st3.CreatesCopy, st3.WithID),
		Stats:    st3,
		Errors:   errs(cerrs...),
	}
	ch3.Pass = cCross == 1 && cA == 1 && cB == 1 && same && len(ch3.Errors) == 0
	checks = append(checks, ch3)
	fmt.Printf("CHECK %s pass=%v :: %s %v\n", ch3.Name, ch3.Pass, ch3.Observed, ch3.Errors)
	saveFinal()

	// --- Check 4: setting OFF, lost folder response (control) -------------
	frt.setPhase("c4-setup")
	nc4 := newNC()
	offID, e6 := nc4.EnsureDirectory(ctx, vW+"/off")
	frt.setPhase("c4")
	gdrive.SetStrictIdempotentCreate(false)
	frt.arm("folder")
	_, e7 := nc4.EnsureDirectory(ctx, vW+"/off/fold")
	frt.arm("")
	gdrive.SetStrictIdempotentCreate(true)
	frt.setPhase("c4-verify")
	cOff, _ := countNamed(offID, "fold", true)
	st4 := statsOf(frt.phaseRecs("c4"))
	ch4 := finalCheck{
		Name:     "4-setting-off-control",
		Expected: "old behaviour: transport re-sends the id-less POST -> 2 folders",
		Observed: fmt.Sprintf("objects=%d; create POSTs=%v; with id=%d", cOff, st4.Statuses, st4.WithID),
		Stats:    st4,
		Errors:   errs(e6, e7),
	}
	ch4.Pass = cOff == 2 && st4.WithID == 0
	checks = append(checks, ch4)
	fmt.Printf("CHECK %s pass=%v :: %s %v\n", ch4.Name, ch4.Pass, ch4.Observed, ch4.Errors)
	saveFinal()

	// --- Inventory of wp6-final-<ts> (own subtree only) -------------------
	frt.setPhase("inventory")
	total := 0
	queue := []string{wID}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		var kids []*drive.File
		err := srv.Files.List().Context(ctx).Q(fmt.Sprintf("'%s' in parents and trashed=false", p)).
			Fields("nextPageToken, files(id,mimeType)").SupportsAllDrives(true).IncludeItemsFromAllDrives(true).PageSize(1000).
			Pages(ctx, func(fl *drive.FileList) error { kids = append(kids, fl.Files...); return nil })
		if err != nil {
			out["inventory_error"] = err.Error()
			break
		}
		for _, k := range kids {
			total++
			if k.MimeType == folderMime {
				queue = append(queue, k.Id)
			}
		}
	}
	out["inventory_objects_in_final_folder"] = total
	out["objects_created_incl_final_folder"] = total + 1
	frt.mu.Lock()
	n := len(frt.recs)
	frt.mu.Unlock()
	fmt.Printf("DONE-FINAL folder=%s objects_inside=%d requests=%d\n", wID, total, n)
}
