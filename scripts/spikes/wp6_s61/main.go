//go:build spike

// Spike S6.1 (WP6): empirical behaviour of Google Drive idempotent creation.
//
// Run (only on the dedicated test account, see docs §5.4-A):
//
//	GDT_SPIKE_TOKEN=/path/to/copy/of/token.json \
//	GDT_SPIKE_CREDENTIALS=/path/to/copy/of/credentials.json \
//	GDT_SPIKE_OUT=/path/to/results.json \
//	go run -tags spike ./scripts/spikes/wp6_s61
//
// Optional: GDT_SPIKE_ROOT=<folder id> reuses an existing spike root folder
// instead of creating a new one.
//
// Safety: the program never prints or writes token/credential contents or
// account e-mail addresses. It refreshes the access token only in memory (the
// token file is never written). Everything is created under
// GDriveTools-TEST/spike-S61-<timestamp>/; nothing is deleted or trashed.
package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/gmail/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

const folderMime = "application/vnd.google-apps.folder"

// Call is one recorded API call (no secrets).
type Call struct {
	Step      string `json:"step"`
	Op        string `json:"op"`
	Status    int    `json:"status"` // 200 on success, HTTP code on googleapi.Error, 0 on other errors
	Reason    string `json:"reason,omitempty"`
	Message   string `json:"message,omitempty"`
	ErrClass  string `json:"err_class,omitempty"`
	ID        string `json:"id,omitempty"`
	Name      string `json:"name,omitempty"`
	MD5       string `json:"md5,omitempty"`
	ElapsedMs int64  `json:"elapsed_ms"`
	AtMs      int64  `json:"at_ms"` // since program start
}

type Poll struct {
	OffsetMs  int    `json:"offset_ms"`  // scheduled offset after create returned
	ActualMs  int64  `json:"actual_ms"`  // actual start offset
	ElapsedMs int64  `json:"elapsed_ms"` // list call duration
	Status    int    `json:"status"`
	Found     int    `json:"found"`
	Reason    string `json:"reason,omitempty"`
}

type RAW struct {
	Kind          string `json:"kind"` // folder|file
	Trial         int    `json:"trial"`
	CreateMs      int64  `json:"create_ms"`
	GetStatus     int    `json:"get_status"`
	GetMs         int64  `json:"get_ms"`
	Polls         []Poll `json:"polls"`
	FirstSeenAtMs int    `json:"first_seen_offset_ms"` // -1 = never within schedule
}

type Results struct {
	StartedAt     string         `json:"started_at"`
	FinishedAt    string         `json:"finished_at"`
	SpikeRootID   string         `json:"spike_root_id"`
	SpikeRootName string         `json:"spike_root_name"`
	Calls         []Call         `json:"calls"`
	ReadAfter     []RAW          `json:"read_after_write"`
	Summary       map[string]any `json:"summary"`
	TotalRequests int            `json:"total_requests"`
	CreatedOK     int            `json:"created_ok"` // successful create calls
}

var (
	start   = time.Now()
	res     = &Results{StartedAt: time.Now().UTC().Format(time.RFC3339), Summary: map[string]any{}}
	mu      sync.Mutex
	lastReq time.Time
	pace    = 700 * time.Millisecond // minimum spacing for non-poll requests
)

func paceWait() {
	mu.Lock()
	defer mu.Unlock()
	if d := time.Until(lastReq.Add(pace)); d > 0 {
		time.Sleep(d)
	}
	lastReq = time.Now()
}

func record(c Call) Call {
	mu.Lock()
	defer mu.Unlock()
	res.Calls = append(res.Calls, c)
	res.TotalRequests++
	if (c.Status == 200 && (c.Op == "create_folder" || c.Op == "create_file" || c.Op == "copy")) || (c.Op == "resumable_put" && (c.Status == 200 || c.Status == 201)) {
		res.CreatedOK++
	}
	fmt.Printf("%-28s %-14s status=%d reason=%s id=%s %dms %s\n", c.Step, c.Op, c.Status, c.Reason, c.ID, c.ElapsedMs, c.ErrClass)
	return c
}

func fillErr(c *Call, err error) {
	if err == nil {
		c.Status = 200
		return
	}
	var ge *googleapi.Error
	if errors.As(err, &ge) {
		c.Status = ge.Code
		c.Message = ge.Message
		if len(ge.Errors) > 0 {
			c.Reason = ge.Errors[0].Reason
			if c.Message == "" {
				c.Message = ge.Errors[0].Message
			}
		}
		return
	}
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		c.ErrClass = "oauth2.RetrieveError:" + re.ErrorCode
		return
	}
	c.ErrClass = fmt.Sprintf("%T", err)
}

func authFatal(c Call) {
	if c.ErrClass != "" && len(c.ErrClass) > 6 && c.ErrClass[:6] == "oauth2" || c.Status == 401 {
		fmt.Printf("AUTH FAILURE: class=%s status=%d reason=%s — stopping\n", c.ErrClass, c.Status, c.Reason)
		res.Summary["auth_failure"] = c.ErrClass + fmt.Sprintf(" status=%d", c.Status)
		save()
		os.Exit(3)
	}
}

func save() {
	res.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	out := os.Getenv("GDT_SPIKE_OUT")
	if out == "" {
		out = "spike_s61_results.json"
	}
	b, _ := json.MarshalIndent(res, "", "  ")
	if err := os.WriteFile(out, b, 0o600); err != nil {
		fmt.Println("write results failed:", err)
	}
}

func ms(d time.Duration) int64 { return d.Milliseconds() }
func now() int64               { return ms(time.Since(start)) }

type spike struct {
	ctx context.Context
	srv *drive.Service
	hc  *http.Client
}

func (s *spike) copyFile(step, srcID, name, parent, id string) Call {
	paceWait()
	f := &drive.File{Name: name, Parents: []string{parent}}
	if id != "" {
		f.Id = id
	}
	t := time.Now()
	c := Call{Step: step, Op: "copy", Name: name, AtMs: now()}
	got, err := s.srv.Files.Copy(srcID, f).Context(s.ctx).SupportsAllDrives(true).Fields("id,name,md5Checksum,mimeType").Do()
	c.ElapsedMs = ms(time.Since(t))
	fillErr(&c, err)
	if got != nil {
		c.ID = got.Id
		c.MD5 = got.Md5Checksum
	}
	authFatal(c)
	return record(c)
}

// rawCall records a raw HTTP call (used for the manual resumable session).
func (s *spike) rawCall(step, op string, req *http.Request) (Call, *http.Response, []byte) {
	paceWait()
	t := time.Now()
	c := Call{Step: step, Op: op, AtMs: now()}
	resp, err := s.hc.Do(req)
	c.ElapsedMs = ms(time.Since(t))
	var body []byte
	if err != nil {
		fillErr(&c, err)
		authFatal(c)
		return record(c), nil, nil
	}
	defer resp.Body.Close()
	body, _ = io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	c.Status = resp.StatusCode
	if resp.StatusCode >= 400 {
		var e struct {
			Error struct {
				Message string `json:"message"`
				Errors  []struct {
					Reason string `json:"reason"`
				} `json:"errors"`
			} `json:"error"`
		}
		if json.Unmarshal(body, &e) == nil {
			c.Message = e.Error.Message
			if len(e.Error.Errors) > 0 {
				c.Reason = e.Error.Errors[0].Reason
			}
		}
	} else if resp.StatusCode == 200 || resp.StatusCode == 201 {
		var f struct {
			ID  string `json:"id"`
			MD5 string `json:"md5Checksum"`
		}
		if json.Unmarshal(body, &f) == nil {
			c.ID, c.MD5 = f.ID, f.MD5
		}
	} else if resp.StatusCode == 308 {
		c.Message = "Range: " + resp.Header.Get("Range")
	}
	if c.Status == 401 {
		authFatal(c)
	}
	return record(c), resp, body
}

func (s *spike) runB(rootID string) {
	base := s.createFolder("B", "copy-S61b", rootID, "")
	if base.Status != 200 {
		return
	}
	b := base.ID
	res.Summary["B_folder"] = b
	src := s.createFile("B-src", "src.txt", b, "", []byte("spike S6.1b copy source\n"), "media")
	if src.Status != 200 {
		return
	}
	_, ids := s.generateIDs("B-ids", 5, "drive", "files")
	if len(ids) < 4 {
		fmt.Println("not enough ids")
		return
	}

	// Q1: copy with pre-generated id, twice.
	c1 := s.copyFile("B1-copy-id-first", src.ID, "copy-id.txt", b, ids[0])
	c2 := s.copyFile("B1-copy-id-repeat", src.ID, "copy-id.txt", b, ids[0])
	c3 := s.copyFile("B1-copy-id-repeat-othername", src.ID, "copy-id-other.txt", b, ids[0])
	_, kids := s.listChildren("B1-count", b, "copy-id.txt", true)
	_, kids2 := s.listChildren("B1-count-other", b, "copy-id-other.txt", true)
	res.Summary["B1_copy_with_id"] = fmt.Sprintf("first=%d id_kept=%v md5_eq_src=%v repeat=%d %s repeat_othername=%d %s objects=%d objects_othername=%d",
		c1.Status, c1.ID == ids[0], c1.MD5 == src.MD5, c2.Status, c2.Reason, c3.Status, c3.Reason, len(kids), len(kids2))

	// Q1b: copy a folder (normally not allowed).
	sf := s.createFolder("B1b-src-folder", "src-folder", b, "")
	if sf.Status == 200 {
		cf := s.copyFile("B1b-copy-folder-id", sf.ID, "src-folder-copy", b, ids[1])
		res.Summary["B1b_copy_folder"] = fmt.Sprintf("%d %s %s", cf.Status, cf.Reason, cf.Message)
	}

	// Q2: copy without id, twice.
	n1 := s.copyFile("B2-copy-noid-1", src.ID, "copy-noid.txt", b, "")
	n2 := s.copyFile("B2-copy-noid-2", src.ID, "copy-noid.txt", b, "")
	_, nk := s.listChildren("B2-count", b, "copy-noid.txt", true)
	res.Summary["B2_copy_without_id"] = fmt.Sprintf("%d / %d objects=%d distinct_ids=%v", n1.Status, n2.Status, len(nk), n1.ID != n2.ID)

	// Q3: resumable session with id, abandoned after first chunk, then a fresh Create with the same id.
	id := ids[2]
	const total = 600 * 1024
	const chunk = 256 * 1024
	payload := bytes.Repeat([]byte("S61b-resumable-abandon-payload\n"), total/31+1)[:total]
	meta, _ := json.Marshal(map[string]any{"id": id, "name": "abandoned.bin", "parents": []string{b}})
	req, _ := http.NewRequestWithContext(s.ctx, "POST",
		"https://www.googleapis.com/upload/drive/v3/files?uploadType=resumable&supportsAllDrives=true&fields=id,md5Checksum",
		bytes.NewReader(meta))
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("X-Upload-Content-Type", "application/octet-stream")
	req.Header.Set("X-Upload-Content-Length", fmt.Sprint(total))
	ic, iresp, _ := s.rawCall("B3-session-init", "resumable_init", req)
	if ic.Status != 200 || iresp == nil {
		res.Summary["B3"] = fmt.Sprintf("init failed %d %s", ic.Status, ic.Reason)
		return
	}
	loc := iresp.Header.Get("Location") // session URI: never printed or saved
	put := func(step string, from, to int) Call {
		r, _ := http.NewRequestWithContext(s.ctx, "PUT", loc, bytes.NewReader(payload[from:to]))
		r.ContentLength = int64(to - from)
		r.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, to-1, total))
		c, _, _ := s.rawCall(step, "resumable_put", r)
		return c
	}
	p1 := put("B3-chunk1", 0, chunk)
	// Session is now open and unfinished. Fresh Create with the same id.
	fc := s.createFile("B3-fresh-create-same-id", "abandoned-fresh.txt", b, id, []byte("fresh create while session open\n"), "media")
	// Now try to finish the abandoned session (what an old, late retry would do).
	p2 := put("B3-finish-old-session", chunk, total)
	g, _ := s.get("B3-get", id)
	_, ak := s.listChildren("B3-count-abandoned", b, "abandoned.bin", true)
	_, fk := s.listChildren("B3-count-fresh", b, "abandoned-fresh.txt", true)
	res.Summary["B3_abandoned_session"] = fmt.Sprintf("init=%d chunk1=%d(%s) fresh_create=%d %s finish_old=%d %s %s get=%d name=%s md5=%s objects_abandoned=%d objects_fresh=%d",
		ic.Status, p1.Status, p1.Message, fc.Status, fc.Reason, p2.Status, p2.Reason, p2.Message, g.Status, g.Name, g.MD5, len(ak), len(fk))

	_, all := s.listChildren("B-inventory", b, "", true)
	res.Summary["B_inventory_objects_in_copy-S61b"] = len(all)
	fmt.Printf("DONE-B folder=%s created_ok=%d requests=%d inventory=%d\n", b, res.CreatedOK, res.TotalRequests, len(all))
}

func (s *spike) createFolder(step, name, parent, id string) Call {
	paceWait()
	f := &drive.File{Name: name, MimeType: folderMime, Parents: []string{parent}}
	if id != "" {
		f.Id = id
	}
	t := time.Now()
	c := Call{Step: step, Op: "create_folder", Name: name, AtMs: now()}
	got, err := s.srv.Files.Create(f).Context(s.ctx).Fields("id,name").SupportsAllDrives(true).Do()
	c.ElapsedMs = ms(time.Since(t))
	fillErr(&c, err)
	if got != nil {
		c.ID = got.Id
	}
	authFatal(c)
	return record(c)
}

// createFile mirrors the app's upload path: Files.Create(...).Media(...) with
// no ChunkSize option for small files (gdrive_source.go uploadChunkSize → 0
// below 8 MB) — mode "media". Mode "resumable" forces a resumable session.
func (s *spike) createFile(step, name, parent, id string, content []byte, mode string) Call {
	paceWait()
	f := &drive.File{Name: name, Parents: []string{parent}}
	if id != "" {
		f.Id = id
	}
	t := time.Now()
	c := Call{Step: step, Op: "create_file", Name: name, AtMs: now()}
	call := s.srv.Files.Create(f).Context(s.ctx).SupportsAllDrives(true).Fields("id,name,md5Checksum,size")
	switch mode {
	case "resumable":
		//nolint:staticcheck // deliberately forcing a resumable session
		call = call.ResumableMedia(s.ctx, bytes.NewReader(content), int64(len(content)), "text/plain")
	case "media_chunked":
		call = call.Media(bytes.NewReader(content), googleapi.ChunkSize(256*1024))
	default:
		call = call.Media(bytes.NewReader(content))
	}
	got, err := call.Do()
	c.ElapsedMs = ms(time.Since(t))
	c.Op = "create_file"
	c.Step = step + "[" + mode + "]"
	fillErr(&c, err)
	if got != nil {
		c.ID = got.Id
		c.MD5 = got.Md5Checksum
	}
	authFatal(c)
	return record(c)
}

func (s *spike) get(step, id string) (Call, *drive.File) {
	paceWait()
	t := time.Now()
	c := Call{Step: step, Op: "get", ID: id, AtMs: now()}
	got, err := s.srv.Files.Get(id).Context(s.ctx).Fields("id,name,mimeType,md5Checksum,parents,trashed").SupportsAllDrives(true).Do()
	c.ElapsedMs = ms(time.Since(t))
	fillErr(&c, err)
	if got != nil {
		c.Name = got.Name
		c.MD5 = got.Md5Checksum
	}
	authFatal(c)
	return record(c), got
}

// listChildren lists ONLY the children of a parent that this spike created.
func (s *spike) listChildren(step, parent, name string, paced bool) (Call, []*drive.File) {
	if paced {
		paceWait()
	}
	q := fmt.Sprintf("'%s' in parents and trashed=false", parent)
	if name != "" {
		q = fmt.Sprintf("'%s' in parents and name='%s' and trashed=false", parent, name)
	}
	t := time.Now()
	c := Call{Step: step, Op: "list", Name: name, AtMs: now()}
	var all []*drive.File
	err := s.srv.Files.List().Context(s.ctx).Q(q).Fields("nextPageToken, files(id,name,mimeType,md5Checksum)").
		SupportsAllDrives(true).IncludeItemsFromAllDrives(true).PageSize(1000).
		Pages(s.ctx, func(fl *drive.FileList) error { all = append(all, fl.Files...); return nil })
	c.ElapsedMs = ms(time.Since(t))
	fillErr(&c, err)
	authFatal(c)
	return record(c), all
}

func (s *spike) generateIDs(step string, count int64, space, typ string) (Call, []string) {
	paceWait()
	t := time.Now()
	c := Call{Step: step, Op: "generateIds", AtMs: now()}
	call := s.srv.Files.GenerateIds().Context(s.ctx).Count(count)
	if space != "" {
		call = call.Space(space)
	}
	if typ != "" {
		call = call.Type(typ)
	}
	got, err := call.Do()
	c.ElapsedMs = ms(time.Since(t))
	fillErr(&c, err)
	var ids []string
	if got != nil {
		ids = got.Ids
		c.Message = fmt.Sprintf("count=%d space=%s kind=%s", len(got.Ids), got.Space, got.Kind)
	}
	authFatal(c)
	return record(c), ids
}

func md5hex(b []byte) string { h := md5.Sum(b); return hex.EncodeToString(h[:]) }

func names(fs []*drive.File) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Name+"|"+f.Id+"|"+f.MimeType)
	}
	return out
}

func main() {
	tokPath, credPath := os.Getenv("GDT_SPIKE_TOKEN"), os.Getenv("GDT_SPIKE_CREDENTIALS")
	if tokPath == "" || credPath == "" {
		fmt.Println("GDT_SPIKE_TOKEN and GDT_SPIKE_CREDENTIALS are required")
		os.Exit(2)
	}
	ctx := context.Background()
	credBytes, err := os.ReadFile(credPath)
	if err != nil {
		fmt.Println("cannot read credentials file (class):", fmt.Sprintf("%T", err))
		os.Exit(2)
	}
	// Same scopes the app requests (pkg/gdrive/auth.go OAuthScopes).
	cfg, err := google.ConfigFromJSON(credBytes, drive.DriveScope, gmail.GmailModifyScope)
	if err != nil {
		fmt.Println("credentials parse failed (class):", fmt.Sprintf("%T", err))
		os.Exit(2)
	}
	tf, err := os.Open(tokPath)
	if err != nil {
		fmt.Println("cannot open token file (class):", fmt.Sprintf("%T", err))
		os.Exit(2)
	}
	tok := &oauth2.Token{}
	if err := json.NewDecoder(tf).Decode(tok); err != nil {
		tf.Close()
		fmt.Println("token decode failed (class):", fmt.Sprintf("%T", err))
		os.Exit(2)
	}
	tf.Close()
	if os.Getenv("GDT_SPIKE_MODE") == "final" {
		rootID := os.Getenv("GDT_SPIKE_ROOT")
		out := os.Getenv("GDT_SPIKE_OUT")
		if rootID == "" || out == "" {
			fmt.Println("GDT_SPIKE_MODE=final requires GDT_SPIKE_ROOT and GDT_SPIKE_OUT")
			os.Exit(2)
		}
		// In-memory token source (refreshes are never written to disk).
		runFinal(ctx, cfg.TokenSource(ctx, tok), tokPath, rootID, out)
		return
	}
	// In-memory token source only: a refresh is never written back to disk.
	httpClient := oauth2.NewClient(ctx, cfg.TokenSource(ctx, tok))
	httpClient.Timeout = 60 * time.Second
	srv, err := drive.NewService(ctx, option.WithHTTPClient(httpClient))
	if err != nil {
		fmt.Println("drive.NewService failed (class):", fmt.Sprintf("%T", err))
		os.Exit(2)
	}
	s := &spike{ctx: ctx, srv: srv, hc: httpClient}
	defer save()

	// Follow-up S6.1b: files.copy with ids + abandoned resumable session.
	// Requires the existing spike root (GDT_SPIKE_ROOT); never creates a new root.
	if os.Getenv("GDT_SPIKE_MODE") == "b" {
		rootID := os.Getenv("GDT_SPIKE_ROOT")
		if rootID == "" {
			fmt.Println("GDT_SPIKE_MODE=b requires GDT_SPIKE_ROOT")
			os.Exit(2)
		}
		res.SpikeRootID = rootID
		s.runB(rootID)
		return
	}

	// ---- Spike root ------------------------------------------------------
	rootID := os.Getenv("GDT_SPIKE_ROOT")
	if rootID == "" {
		paceWait()
		t := time.Now()
		c := Call{Step: "root", Op: "list", Name: "GDriveTools-TEST", AtMs: now()}
		fl, err := srv.Files.List().Context(ctx).
			Q("'root' in parents and name='GDriveTools-TEST' and mimeType='" + folderMime + "' and trashed=false").
			Fields("files(id,name)").PageSize(10).Do()
		c.ElapsedMs = ms(time.Since(t))
		fillErr(&c, err)
		authFatal(c)
		record(c)
		if err != nil {
			fmt.Println("cannot look up GDriveTools-TEST; stopping")
			return
		}
		var testDir string
		if len(fl.Files) > 0 {
			testDir = fl.Files[0].Id
			res.Summary["gdrivetools_test_existing_count"] = len(fl.Files)
		} else {
			cc := s.createFolder("root", "GDriveTools-TEST", "root", "")
			if cc.Status != 200 {
				return
			}
			testDir = cc.ID
			res.Summary["gdrivetools_test_created"] = testDir
		}
		res.SpikeRootName = "spike-S61-" + time.Now().UTC().Format("20060102T150405Z")
		cc := s.createFolder("root", res.SpikeRootName, testDir, "")
		if cc.Status != 200 {
			return
		}
		rootID = cc.ID
	}
	res.SpikeRootID = rootID
	fmt.Println("SPIKE_ROOT_ID=" + rootID)
	save()

	// ---- Q1: generateIds -------------------------------------------------
	c1, idsDrive := s.generateIDs("Q1", 10, "drive", "files")
	_, idsDefault := s.generateIDs("Q1-default", 5, "", "")
	res.Summary["Q1_generateIds_status"] = c1.Status
	if c1.Status != 200 || len(idsDrive) < 8 {
		fmt.Println("generateIds unusable; skipping id-based steps")
	}
	pool := append([]string{}, idsDrive...)
	pool = append(pool, idsDefault...)
	next := func() string {
		if len(pool) == 0 {
			return ""
		}
		id := pool[0]
		pool = pool[1:]
		return id
	}

	// ---- Q2: folder with pre-generated id, twice ------------------------
	q2 := s.createFolder("Q2", "Q2", rootID, "").ID
	if id := next(); id != "" && q2 != "" {
		a := s.createFolder("Q2a-first", "fold-A", q2, id)
		b := s.createFolder("Q2a-same-name", "fold-A", q2, id)
		c := s.createFolder("Q2a-other-name", "fold-A-renamed", q2, id)
		s.get("Q2a-get", id)
		_, kids := s.listChildren("Q2a-count", q2, "", true)
		res.Summary["Q2_first"] = a.Status
		res.Summary["Q2_same_name"] = fmt.Sprintf("%d %s", b.Status, b.Reason)
		res.Summary["Q2_other_name"] = fmt.Sprintf("%d %s", c.Status, c.Reason)
		res.Summary["Q2_children"] = names(kids)
		// Same id, different parent (the spike root).
		d := s.createFolder("Q2b-other-parent", "fold-A", rootID, id)
		res.Summary["Q2_other_parent"] = fmt.Sprintf("%d %s", d.Status, d.Reason)
		// Same id, but as a FILE.
		e := s.createFile("Q2c-id-reused-as-file", "fold-A.txt", q2, id, []byte("x"), "media")
		res.Summary["Q2_reuse_as_file"] = fmt.Sprintf("%d %s", e.Status, e.Reason)
	}
	// Default-space id (no space param) used for a folder.
	if len(idsDefault) > 0 && q2 != "" {
		id := idsDefault[0]
		pool = removeID(pool, id)
		a := s.createFolder("Q2d-default-space-id", "fold-B", q2, id)
		res.Summary["Q2_default_space_id"] = fmt.Sprintf("%d %s", a.Status, a.Reason)
	}
	// Concurrent: two goroutines, same id, same name.
	if id := next(); id != "" && q2 != "" {
		var wg sync.WaitGroup
		var r1, r2 Call
		wg.Add(2)
		go func() { defer wg.Done(); r1 = s.createFolderNoPace("Q2e-race-1", "fold-race", q2, id) }()
		go func() { defer wg.Done(); r2 = s.createFolderNoPace("Q2e-race-2", "fold-race", q2, id) }()
		wg.Wait()
		_, kids := s.listChildren("Q2e-count", q2, "fold-race", true)
		res.Summary["Q2_race"] = fmt.Sprintf("%d %s / %d %s / objects=%d", r1.Status, r1.Reason, r2.Status, r2.Reason, len(kids))
	}
	// Fabricated (not generated) id.
	{
		fake := "1SpikeS61FabricatedIdAbcdefghijk"
		if q2 != "" {
			a := s.createFolder("Q6-fabricated-id", "fold-fake", q2, fake)
			res.Summary["Q6_fabricated_id"] = fmt.Sprintf("%d %s %s", a.Status, a.Reason, a.Message)
		}
	}

	// ---- Q3: file with pre-generated id, twice --------------------------
	q3 := s.createFolder("Q3", "Q3", rootID, "").ID
	if q3 != "" {
		for _, mode := range []string{"media", "resumable", "media_chunked"} {
			id := next()
			if id == "" {
				break
			}
			c1 := []byte("spike S6.1 content one " + mode + "\n")
			c2 := []byte("spike S6.1 content TWO (different) " + mode + "\n")
			a := s.createFile("Q3-first", "file-"+mode+".txt", q3, id, c1, mode)
			b := s.createFile("Q3-same-id-same-content", "file-"+mode+".txt", q3, id, c1, mode)
			c := s.createFile("Q3-same-id-diff-content", "file-"+mode+".txt", q3, id, c2, mode)
			g, _ := s.get("Q3-get-"+mode, id)
			_, kids := s.listChildren("Q3-count-"+mode, q3, "file-"+mode+".txt", true)
			res.Summary["Q3_"+mode] = fmt.Sprintf("first=%d dup=%d %s dupdiff=%d %s objects=%d md5_after=%s md5_c1=%s md5_c2=%s",
				a.Status, b.Status, b.Reason, c.Status, c.Reason, len(kids), g.MD5, md5hex(c1), md5hex(c2))
		}
	}

	// ---- Q4: control, folders without id --------------------------------
	q4 := s.createFolder("Q4", "Q4", rootID, "").ID
	if q4 != "" {
		a := s.createFolder("Q4-noid-1", "same-name", q4, "")
		b := s.createFolder("Q4-noid-2", "same-name", q4, "")
		_, kids := s.listChildren("Q4-count", q4, "same-name", true)
		res.Summary["Q4_control"] = fmt.Sprintf("%d / %d objects=%d distinct_ids=%v", a.Status, b.Status, len(kids), a.ID != b.ID)
		fa := s.createFile("Q4-noid-file-1", "same.txt", q4, "", []byte("a"), "media")
		fb := s.createFile("Q4-noid-file-2", "same.txt", q4, "", []byte("a"), "media")
		_, fk := s.listChildren("Q4-count-file", q4, "same.txt", true)
		res.Summary["Q4_control_file"] = fmt.Sprintf("%d / %d objects=%d", fa.Status, fb.Status, len(fk))
	}

	// ---- Q6: is an id still usable later / reused generated id after use -
	// (an unused generated id from Q1 is used at the very end, ~minutes later)
	lateID := next()

	// ---- Q5: read-after-write -------------------------------------------
	q5 := s.createFolder("Q5", "Q5", rootID, "").ID
	if q5 != "" {
		offsets := []int{0, 50, 100, 250, 500, 1000, 2000, 5000}
		for i := 1; i <= 15; i++ {
			res.ReadAfter = append(res.ReadAfter, s.readAfterWrite("folder", i, q5, offsets))
			time.Sleep(1500 * time.Millisecond)
		}
		for i := 1; i <= 5; i++ {
			res.ReadAfter = append(res.ReadAfter, s.readAfterWrite("file", i, q5, offsets))
			time.Sleep(1500 * time.Millisecond)
		}
	}

	if lateID != "" && q2 != "" {
		a := s.createFolder("Q6-late-id", "fold-late", q2, lateID)
		res.Summary["Q6_late_id"] = fmt.Sprintf("%d %s after %.0fs", a.Status, a.Reason, time.Since(start).Seconds())
	}

	// ---- Final inventory (own folders only) ------------------------------
	total := 0
	for _, p := range []string{rootID, q2, q3, q4, q5} {
		if p == "" {
			continue
		}
		_, kids := s.listChildren("inventory", p, "", true)
		total += len(kids)
	}
	res.Summary["inventory_objects_under_root_incl_subfolders"] = total + 1 // +root itself
	fmt.Printf("DONE spike_root=%s created_ok=%d requests=%d\n", rootID, res.CreatedOK, res.TotalRequests)
}

func removeID(pool []string, id string) []string {
	var out []string
	for _, p := range pool {
		if p != id {
			out = append(out, p)
		}
	}
	return out
}

func (s *spike) createFolderNoPace(step, name, parent, id string) Call {
	f := &drive.File{Name: name, MimeType: folderMime, Parents: []string{parent}, Id: id}
	t := time.Now()
	c := Call{Step: step, Op: "create_folder", Name: name, AtMs: now()}
	got, err := s.srv.Files.Create(f).Context(s.ctx).Fields("id,name").SupportsAllDrives(true).Do()
	c.ElapsedMs = ms(time.Since(t))
	fillErr(&c, err)
	if got != nil {
		c.ID = got.Id
	}
	return record(c)
}

func (s *spike) readAfterWrite(kind string, trial int, parent string, offsets []int) RAW {
	name := fmt.Sprintf("raw-%s-%02d", kind, trial)
	var c Call
	if kind == "folder" {
		c = s.createFolder("Q5-create", name, parent, "")
	} else {
		c = s.createFile("Q5-create", name+".txt", parent, "", []byte("raw "+name+"\n"), "media")
		name += ".txt"
	}
	r := RAW{Kind: kind, Trial: trial, CreateMs: c.ElapsedMs, FirstSeenAtMs: -1}
	if c.Status != 200 {
		return r
	}
	created := time.Now()
	// files.get by id immediately (same goroutine, no pacing).
	t := time.Now()
	_, gerr := s.srv.Files.Get(c.ID).Context(s.ctx).Fields("id").SupportsAllDrives(true).Do()
	gc := Call{Step: "Q5-get-immediate", Op: "get", ID: c.ID, ElapsedMs: ms(time.Since(t)), AtMs: now()}
	fillErr(&gc, gerr)
	mu.Lock()
	res.TotalRequests++
	mu.Unlock()
	r.GetStatus, r.GetMs = gc.Status, gc.ElapsedMs
	q := fmt.Sprintf("'%s' in parents and name='%s' and trashed=false", parent, name)
	for _, off := range offsets {
		if d := time.Until(created.Add(time.Duration(off) * time.Millisecond)); d > 0 {
			time.Sleep(d)
		}
		p := Poll{OffsetMs: off, ActualMs: ms(time.Since(created))}
		t := time.Now()
		fl, err := s.srv.Files.List().Context(s.ctx).Q(q).Fields("files(id)").SupportsAllDrives(true).IncludeItemsFromAllDrives(true).Do()
		p.ElapsedMs = ms(time.Since(t))
		var pc Call
		fillErr(&pc, err)
		p.Status, p.Reason = pc.Status, pc.Reason
		if fl != nil {
			p.Found = len(fl.Files)
		}
		mu.Lock()
		res.TotalRequests++
		mu.Unlock()
		r.Polls = append(r.Polls, p)
		if p.Found > 0 {
			r.FirstSeenAtMs = off
			break
		}
	}
	mu.Lock()
	lastReq = time.Now()
	mu.Unlock()
	fmt.Printf("RAW %s #%d create=%dms get=%d first_seen_offset=%d polls=%d\n", kind, trial, r.CreateMs, r.GetStatus, r.FirstSeenAtMs, len(r.Polls))
	return r
}
