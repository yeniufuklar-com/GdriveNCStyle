package ncommander

// WP0 measurement infrastructure for pkg/ncommander tests and benchmarks:
//
//   - CountingSource: a FileSource wrapper with per-method call counters,
//     optional per-method latency and error injection, and first/last Upload
//     timestamps (time to first file).
//   - buildLocalTree: deterministic N files / M folders source tree.
//   - runEngineCopy: runs a TransferEngine job to completion and returns
//     duration, time-to-first-file and the job errors.
//   - newMockDriveSource: a GDriveFileSource backed by the shared in-memory
//     Drive (test/simulation.MockDriveServer, 127.0.0.1 only).

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation"
)

// CountingMethod names a FileSource method counted by CountingSource.
type CountingMethod string

const (
	CallList                 CountingMethod = "List"
	CallDownload             CountingMethod = "Download"
	CallUpload               CountingMethod = "Upload"
	CallDelete               CountingMethod = "Delete"
	CallCreateDirectory      CountingMethod = "CreateDirectory"
	CallRemoveEmptyDirectory CountingMethod = "RemoveEmptyDirectory"
	CallExists               CountingMethod = "Exists"
	CallStat                 CountingMethod = "Stat"
	CallRename               CountingMethod = "Rename"
	CallGetContent           CountingMethod = "GetContent"
	CallSaveContent          CountingMethod = "SaveContent"
	CallOpenDefault          CountingMethod = "OpenDefault"
	CallReserveName          CountingMethod = "ReserveName"
)

// CountingSource wraps a FileSource and counts every call. Kind() is
// forwarded and not counted.
//
// The wrapper hides the concrete type of Inner: engine fast paths that
// type-assert (*GDriveFileSource server-side copy, FXP, move MD5 via Drive
// metadata) are NOT taken through it. Wrap the target of local->X copies, or
// count at the HTTP level (MockDriveServer.Calls) when those paths matter.
// Use AsFileSource() so NameReserver is forwarded only when Inner has it.
type CountingSource struct {
	Inner FileSource

	mu        sync.Mutex
	counts    map[CountingMethod]int64
	paths     map[CountingMethod][]string
	latency   map[CountingMethod]time.Duration
	failFn    func(m CountingMethod, path string) error
	firstUp   time.Time
	lastUp    time.Time
	uploadsOK atomic.Int64
}

// NewCountingSource wraps inner.
func NewCountingSource(inner FileSource) *CountingSource {
	return &CountingSource{
		Inner:   inner,
		counts:  make(map[CountingMethod]int64),
		paths:   make(map[CountingMethod][]string),
		latency: make(map[CountingMethod]time.Duration),
	}
}

// countingReserver adds NameReserver forwarding (only used when Inner
// implements it, so wrapping never changes the engine's reservation path).
type countingReserver struct{ *CountingSource }

func (c countingReserver) ReserveName(dir, name string) (bool, func()) {
	c.count(CallReserveName, dir+"/"+name)
	return c.Inner.(NameReserver).ReserveName(dir, name)
}

// AsFileSource returns the wrapper as a FileSource, implementing NameReserver
// iff Inner does.
func (c *CountingSource) AsFileSource() FileSource {
	if _, ok := c.Inner.(NameReserver); ok {
		return countingReserver{c}
	}
	return c
}

// SetLatency adds an artificial delay before method m reaches Inner
// (context-aware). Models one round trip of a remote backend.
func (c *CountingSource) SetLatency(m CountingMethod, d time.Duration) {
	c.mu.Lock()
	c.latency[m] = d
	c.mu.Unlock()
}

// SetLatencyAll applies d to every I/O method.
func (c *CountingSource) SetLatencyAll(d time.Duration) {
	for _, m := range []CountingMethod{CallList, CallDownload, CallUpload, CallDelete, CallCreateDirectory,
		CallRemoveEmptyDirectory, CallExists, CallStat, CallRename, CallGetContent, CallSaveContent} {
		c.SetLatency(m, d)
	}
}

// SetFailFunc installs an error injector: a non-nil return fails the call
// before it reaches Inner (the call is still counted).
func (c *CountingSource) SetFailFunc(fn func(m CountingMethod, path string) error) {
	c.mu.Lock()
	c.failFn = fn
	c.mu.Unlock()
}

// Count returns the number of calls to m.
func (c *CountingSource) Count(m CountingMethod) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.counts[m]
}

// Counts returns a snapshot of all counters.
func (c *CountingSource) Counts() map[CountingMethod]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[CountingMethod]int64, len(c.counts))
	for k, v := range c.counts {
		out[k] = v
	}
	return out
}

// Total returns the sum of all counted calls.
func (c *CountingSource) Total() int64 {
	var n int64
	for _, v := range c.Counts() {
		n += v
	}
	return n
}

// Paths returns the paths passed to m, in call order.
func (c *CountingSource) Paths(m CountingMethod) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.paths[m]...)
}

// DistinctPaths returns the sorted set of paths passed to m.
func (c *CountingSource) DistinctPaths(m CountingMethod) []string {
	set := map[string]bool{}
	for _, p := range c.Paths(m) {
		set[p] = true
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// FirstUploadAt / LastUploadAt return the completion time of the first and
// last successful Upload (zero if none).
func (c *CountingSource) FirstUploadAt() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.firstUp
}

func (c *CountingSource) LastUploadAt() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastUp
}

// SuccessfulUploads returns the number of Upload calls that returned nil.
func (c *CountingSource) SuccessfulUploads() int64 { return c.uploadsOK.Load() }

// Reset clears counters, recorded paths and upload timestamps.
func (c *CountingSource) Reset() {
	c.mu.Lock()
	c.counts = make(map[CountingMethod]int64)
	c.paths = make(map[CountingMethod][]string)
	c.firstUp, c.lastUp = time.Time{}, time.Time{}
	c.mu.Unlock()
	c.uploadsOK.Store(0)
}

func (c *CountingSource) count(m CountingMethod, p string) {
	c.mu.Lock()
	c.counts[m]++
	c.paths[m] = append(c.paths[m], p)
	c.mu.Unlock()
}

// enter counts the call, applies latency and the fail injector.
func (c *CountingSource) enter(ctx context.Context, m CountingMethod, p string) error {
	c.count(m, p)
	c.mu.Lock()
	d := c.latency[m]
	fail := c.failFn
	c.mu.Unlock()
	if d > 0 {
		t := time.NewTimer(d)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		}
	}
	if fail != nil {
		if err := fail(m, p); err != nil {
			return err
		}
	}
	return nil
}

func (c *CountingSource) Kind() FileSourceKind { return c.Inner.Kind() }

func (c *CountingSource) List(ctx context.Context, p string) ([]FileEntry, error) {
	if err := c.enter(ctx, CallList, p); err != nil {
		return nil, err
	}
	return c.Inner.List(ctx, p)
}

func (c *CountingSource) Download(ctx context.Context, remotePath string, target io.Writer, progress func(int64, int64)) error {
	if err := c.enter(ctx, CallDownload, remotePath); err != nil {
		return err
	}
	return c.Inner.Download(ctx, remotePath, target, progress)
}

func (c *CountingSource) Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(int64, int64)) error {
	if err := c.enter(ctx, CallUpload, remotePath); err != nil {
		return err
	}
	err := c.Inner.Upload(ctx, source, remotePath, totalBytes, modTime, progress)
	if err == nil {
		now := time.Now()
		c.mu.Lock()
		if c.firstUp.IsZero() {
			c.firstUp = now
		}
		c.lastUp = now
		c.mu.Unlock()
		c.uploadsOK.Add(1)
	}
	return err
}

func (c *CountingSource) Delete(ctx context.Context, p string) error {
	if err := c.enter(ctx, CallDelete, p); err != nil {
		return err
	}
	return c.Inner.Delete(ctx, p)
}

func (c *CountingSource) CreateDirectory(ctx context.Context, p string) error {
	if err := c.enter(ctx, CallCreateDirectory, p); err != nil {
		return err
	}
	return c.Inner.CreateDirectory(ctx, p)
}

// CreateDirectoryTracked forwards DirCreationTracker (WP7), counted as
// CreateDirectory. When Inner cannot report creation, it calls
// CreateDirectory and reports nothing (like an untracked source).
func (c *CountingSource) CreateDirectoryTracked(ctx context.Context, p string) ([]CreatedDir, error) {
	if err := c.enter(ctx, CallCreateDirectory, p); err != nil {
		return nil, err
	}
	if tr, ok := c.Inner.(DirCreationTracker); ok {
		return tr.CreateDirectoryTracked(ctx, p)
	}
	return nil, c.Inner.CreateDirectory(ctx, p)
}

func (c *CountingSource) RemoveEmptyDirectory(ctx context.Context, p string) error {
	if err := c.enter(ctx, CallRemoveEmptyDirectory, p); err != nil {
		return err
	}
	return c.Inner.RemoveEmptyDirectory(ctx, p)
}

func (c *CountingSource) Exists(ctx context.Context, p string) (bool, error) {
	if err := c.enter(ctx, CallExists, p); err != nil {
		return false, err
	}
	return c.Inner.Exists(ctx, p)
}

func (c *CountingSource) Stat(ctx context.Context, p string) (*FileEntry, error) {
	if err := c.enter(ctx, CallStat, p); err != nil {
		return nil, err
	}
	return c.Inner.Stat(ctx, p)
}

func (c *CountingSource) Rename(ctx context.Context, oldPath string, newName string) error {
	if err := c.enter(ctx, CallRename, oldPath); err != nil {
		return err
	}
	return c.Inner.Rename(ctx, oldPath, newName)
}

func (c *CountingSource) GetContent(ctx context.Context, p string) (string, error) {
	if err := c.enter(ctx, CallGetContent, p); err != nil {
		return "", err
	}
	return c.Inner.GetContent(ctx, p)
}

func (c *CountingSource) SaveContent(ctx context.Context, p string, content string) error {
	if err := c.enter(ctx, CallSaveContent, p); err != nil {
		return err
	}
	return c.Inner.SaveContent(ctx, p, content)
}

func (c *CountingSource) OpenDefault(ctx context.Context, p string) error {
	c.count(CallOpenDefault, p)
	return c.Inner.OpenDefault(ctx, p)
}

// BeginJobScope forwards JobScopedCache (WP5) so a wrapped Drive source keeps
// its job-scoped index; a no-op when Inner has no expiring cache. Not counted.
func (c *CountingSource) BeginJobScope() func() {
	if js, ok := c.Inner.(JobScopedCache); ok {
		return js.BeginJobScope()
	}
	return func() {}
}

var _ FileSource = (*CountingSource)(nil)
var _ JobScopedCache = (*CountingSource)(nil)
var _ DirCreationTracker = (*CountingSource)(nil)
var _ NameReserver = countingReserver{}

// ---------------------------------------------------------------------------
// Source tree builder
// ---------------------------------------------------------------------------

// localTree describes a generated source tree.
type localTree struct {
	Root    string // the directory to pass as the single transfer item
	Files   int
	Folders int // folders below Root that contain files (Root excluded)
	Depth   int
}

// buildLocalTree creates root/<name>/ with `folders` sub-folders nested
// `depth` levels deep (d1/d2/..., distributed round-robin) and spreads
// `files` small files evenly across them (none directly in root/<name>).
// depth <= 1 gives a flat layout root/<name>/dNN/.
func buildLocalTree(tb testing.TB, base, name string, files, folders, depth int) localTree {
	tb.Helper()
	if folders < 1 {
		folders = 1
	}
	if depth < 1 {
		depth = 1
	}
	root := filepath.Join(base, name)
	dirs := make([]string, folders)
	for i := 0; i < folders; i++ {
		// Folder i lives at depth 1 + i%depth under a chain of "lvlK" parents,
		// so deep trees also exercise ancestor creation.
		rel := ""
		for d := 0; d < i%depth; d++ {
			rel = filepath.Join(rel, fmt.Sprintf("lvl%d", d))
		}
		dirs[i] = filepath.Join(root, rel, fmt.Sprintf("d%03d", i))
		if err := os.MkdirAll(dirs[i], 0o755); err != nil {
			tb.Fatalf("mkdir: %v", err)
		}
	}
	for i := 0; i < files; i++ {
		p := filepath.Join(dirs[i%folders], fmt.Sprintf("f%05d.txt", i))
		if err := os.WriteFile(p, []byte(fmt.Sprintf("content-%05d", i)), 0o644); err != nil {
			tb.Fatalf("write: %v", err)
		}
	}
	return localTree{Root: root, Files: files, Folders: folders, Depth: depth}
}

// ---------------------------------------------------------------------------
// Engine runner
// ---------------------------------------------------------------------------

type engineRunResult struct {
	Start    time.Time
	Duration time.Duration
	Finish   TransferFinishEvent
	Events   map[string]int
	Logs     []string // ERROR/WARNING lines only
}

// runEngineCopy runs one TransferEngine job (OpCopy unless op is set) and
// waits for nc:finished. tgt is passed through unchanged (wrap it in a
// CountingSource yourself). configure, if non-nil, runs before the job starts
// (e.g. to install a circuit breaker).
func runEngineCopy(tb testing.TB, op OperationType, src FileSource, items []string, tgt FileSource, targetDir string,
	conflict ConflictAction, workers int, timeout time.Duration, configure func(*TransferEngine)) engineRunResult {
	tb.Helper()
	if op == "" {
		op = OpCopy
	}
	var (
		mu     sync.Mutex
		res    = engineRunResult{Events: map[string]int{}}
		doneCh = make(chan TransferFinishEvent, 1)
	)
	engine := NewTransferEngine(func(level, msg string) {
		if level == "ERROR" || level == "WARNING" {
			mu.Lock()
			res.Logs = append(res.Logs, level+": "+msg)
			mu.Unlock()
		}
	}, func(event string, data interface{}) {
		mu.Lock()
		res.Events[event]++
		mu.Unlock()
		if event == "nc:finished" {
			if fe, ok := data.(TransferFinishEvent); ok {
				select {
				case doneCh <- fe:
				default:
				}
			}
		}
	})
	if configure != nil {
		configure(engine)
	}
	res.Start = time.Now()
	engine.StartTransfer(context.Background(), op, src, items, tgt, targetDir, conflict, workers, 0)
	select {
	case fe := <-doneCh:
		res.Duration = time.Since(res.Start)
		res.Finish = fe
	case <-time.After(timeout):
		engine.CancelAllJobs()
		tb.Fatalf("transfer did not finish within %v", timeout)
	}
	mu.Lock()
	defer mu.Unlock()
	out := res
	out.Events = make(map[string]int, len(res.Events))
	for k, v := range res.Events {
		out.Events[k] = v
	}
	out.Logs = append([]string(nil), res.Logs...)
	return out
}

// ---------------------------------------------------------------------------
// Mock Drive glue
// ---------------------------------------------------------------------------

// newMockDriveSource starts a mock Drive and returns a GDriveFileSource bound
// to it. withBackoff=true puts the production BackoffTransport in between
// (shortened intervals); otherwise every API call is exactly one request.
func newMockDriveSource(tb testing.TB, withBackoff bool) (*GDriveFileSource, *simulation.MockDriveServer) {
	tb.Helper()
	m := simulation.NewMockDriveServer(nil)
	tb.Cleanup(m.Close)
	ctx := context.Background()
	var err error
	var src *GDriveFileSource
	if withBackoff {
		srv, e := m.DriveServiceWithBackoff(ctx, nil)
		err = e
		src = NewGDriveFileSource(srv)
	} else {
		srv, e := m.DriveService(ctx)
		err = e
		src = NewGDriveFileSource(srv)
	}
	if err != nil {
		tb.Fatalf("mock drive service: %v", err)
	}
	return src, m
}

func TestCountingSource_CountsAndForwards(t *testing.T) {
	dir := t.TempDir()
	cs := NewCountingSource(NewLocalFileSource())
	fs := cs.AsFileSource()
	ctx := context.Background()
	if err := fs.CreateDirectory(ctx, filepath.Join(dir, "a")); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(ctx, filepath.Join(dir, "a")); err != nil {
		t.Fatal(err)
	}
	cs.SetFailFunc(func(m CountingMethod, p string) error {
		if m == CallUpload {
			return fmt.Errorf("injected")
		}
		return nil
	})
	if err := fs.Upload(ctx, nil, filepath.Join(dir, "a", "x"), 0, nil, nil); err == nil {
		t.Fatal("fail func not applied")
	}
	if cs.Count(CallCreateDirectory) != 1 || cs.Count(CallStat) != 1 || cs.Count(CallUpload) != 1 || cs.Total() != 3 {
		t.Fatalf("counts = %v", cs.Counts())
	}
	if cs.SuccessfulUploads() != 0 || !cs.FirstUploadAt().IsZero() {
		t.Fatal("failed upload must not count as success")
	}
	if _, isReserver := fs.(NameReserver); isReserver {
		t.Fatal("LocalFileSource is not a NameReserver; wrapper must not pretend to be one")
	}
	g, _ := newMockDriveSource(t, false)
	if _, isReserver := NewCountingSource(g).AsFileSource().(NameReserver); !isReserver {
		t.Fatal("GDriveFileSource reservation must be forwarded")
	}
}
