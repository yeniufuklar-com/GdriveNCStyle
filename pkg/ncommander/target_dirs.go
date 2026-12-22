package ncommander

import (
	"context"
	"errors"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// JobScopedCache is optionally implemented by a FileSource whose metadata
// cache expires over time (WP5, plan F2). The TransferEngine opens a scope on
// the job's source and target for the lifetime of each job: entries the job
// uses or creates stay valid until the returned end function is called, so a
// long job never re-lists folders it already knows. Scopes may overlap; end
// must be idempotent.
type JobScopedCache interface {
	BeginJobScope() (end func())
}

// beginJobScopes opens a job scope on every distinct FileSource that supports
// it and returns one function closing them all.
func beginJobScopes(sources ...FileSource) (end func()) {
	var ends []func()
	for _, s := range sources {
		if js, ok := s.(JobScopedCache); ok && js != nil {
			ends = append(ends, js.BeginJobScope())
		}
	}
	return func() {
		for _, e := range ends {
			if e != nil {
				e()
			}
		}
	}
}

// targetDirOrigin records how a job came to know a target directory exists.
// It says nothing about who created a directory: WP7 records that separately
// (jobTargetDirs.created, filled from DirCreationTracker reports only).
type targetDirOrigin int

const (
	dirOriginEnsured targetDirOrigin = iota + 1 // CreateDirectory(path) returned nil for this job
	dirOriginImplied                            // ancestor of an ensured directory (recursive create)
)

// EnsuredTargetDir is one entry of a job's target directory index.
type EnsuredTargetDir struct {
	Path   string
	Origin targetDirOrigin
}

type targetDirEntry struct {
	path   string
	origin targetDirOrigin
	ok     bool          // guaranteed to exist for the rest of the job
	done   chan struct{} // closed when the in-flight ensure finishes (nil once ok)
	err    error         // result of the in-flight ensure, valid after done
}

// jobTargetDirs is the job-scoped target directory index (WP5, plan F1).
//
// The engine used to call TargetFs.CreateDirectory for every file task; on
// targets without their own folder cache (FTP: one MKD per path level, SFTP:
// one Stat, local: one MkdirAll) that made folder traffic proportional to the
// number of files. jobTargetDirs makes it proportional to the number of
// folders, for every FileSource kind:
//
//   - one CreateDirectory per directory per job (single flight: concurrent
//     workers wait for the one in-flight call and share its result);
//   - CreateDirectory is recursive for every FileSource, so a success for
//     /a/b/c also guarantees /a and /a/b;
//   - a failure is NOT remembered: the waiters of that call get its error,
//     the next task asks again (transient errors heal, permanent ones are
//     classified per task by the WP1 JobHalter).
//
// It lives exactly as long as one executeTransferJob call, so directories
// removed by someone else between jobs are recreated by the next job.
//
// WP7: when the target implements DirCreationTracker, the index also records
// which directories this job really created (created) and which ones an
// empty-folder task created on purpose (protected); see cleanupCandidates.
type jobTargetDirs struct {
	kind      FileSourceKind
	mu        sync.Mutex
	entries   map[string]*targetDirEntry
	created   map[string]CreatedDir // key -> directory this job created itself
	protected map[string]bool       // key -> must survive any cleanup
	filled    map[string]bool       // key -> received a file in this job (or an ancestor of one)
	// track: ask a DirCreationTracker who created what (WP7). Off when the
	// cleanup is disabled, so no extra round trip is paid (FTP: one CWD).
	track bool
}

func newJobTargetDirs(kind FileSourceKind) *jobTargetDirs {
	return &jobTargetDirs{
		kind:      kind,
		entries:   make(map[string]*targetDirEntry),
		created:   make(map[string]CreatedDir),
		protected: make(map[string]bool),
		filled:    make(map[string]bool),
		track:     true,
	}
}

// targetDirKey normalizes a target directory path for the index.
func targetDirKey(kind FileSourceKind, p string) string {
	switch kind {
	case SourceLocal:
		c := filepath.Clean(p)
		if runtime.GOOS == "windows" {
			c = strings.ToLower(c)
		}
		return c
	case SourceGDrive:
		if strings.HasPrefix(p, "id:") {
			return p
		}
		return normalizeVirtualPath(p)
	case SourceDropbox:
		return normalizeVirtualPath(p)
	default:
		c := path.Clean(strings.ReplaceAll(p, "\\", "/"))
		if !strings.HasPrefix(c, "/") {
			c = "/" + c
		}
		return c
	}
}

// parentDirKey returns the parent of a normalized key, or "" at the root.
func parentDirKey(kind FileSourceKind, key string) string {
	if kind == SourceGDrive && strings.HasPrefix(key, "id:") {
		return ""
	}
	var parent string
	if kind == SourceLocal {
		parent = filepath.Dir(key)
	} else {
		parent = path.Dir(key)
	}
	if parent == key || parent == "." || parent == "" {
		return ""
	}
	return parent
}

// ensure guarantees dir exists on fs, calling fs.CreateDirectory at most once
// per directory for the lifetime of the index (unless a call fails).
func (d *jobTargetDirs) ensure(ctx context.Context, fs FileSource, dir string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	key := targetDirKey(d.kind, dir)
	for {
		d.mu.Lock()
		e, exists := d.entries[key]
		if exists && e.ok {
			d.mu.Unlock()
			return nil
		}
		if exists {
			// Another worker is ensuring this directory: share its result.
			done := e.done
			d.mu.Unlock()
			select {
			case <-done:
			case <-ctx.Done():
				return ctx.Err()
			}
			if e.err == nil {
				return nil
			}
			if ctx.Err() == nil && isContextErr(e.err) {
				continue // leader was cancelled, we were not: retry as leader
			}
			return e.err
		}
		e = &targetDirEntry{path: dir, origin: dirOriginEnsured, done: make(chan struct{})}
		d.entries[key] = e
		d.mu.Unlock()

		var created []CreatedDir
		var err error
		if tr, ok := fs.(DirCreationTracker); ok && d.track {
			created, err = tr.CreateDirectoryTracked(ctx, dir)
		} else {
			err = fs.CreateDirectory(ctx, dir)
		}

		d.mu.Lock()
		for _, c := range created { // recorded even when a deeper level failed
			if c.Path != "" {
				d.created[targetDirKey(d.kind, c.Path)] = c
			}
		}
		e.err = err
		if err == nil {
			e.ok = true
			d.markAncestorsLocked(key)
		} else if d.entries[key] == e {
			delete(d.entries, key) // not cached: the next task tries again
		}
		close(e.done)
		d.mu.Unlock()
		return err
	}
}

func (d *jobTargetDirs) markAncestorsLocked(key string) {
	for p := parentDirKey(d.kind, key); p != ""; p = parentDirKey(d.kind, p) {
		cur, exists := d.entries[p]
		if exists && cur.ok {
			return // its own ancestors were marked when it was
		}
		if exists {
			continue // in flight: let its own call settle it
		}
		d.entries[p] = &targetDirEntry{path: p, origin: dirOriginImplied, ok: true}
	}
}

// snapshot returns the guaranteed directories, deepest first (the order a
// cleanup pass would visit them).
func (d *jobTargetDirs) snapshot() []EnsuredTargetDir {
	d.mu.Lock()
	out := make([]EnsuredTargetDir, 0, len(d.entries))
	for _, e := range d.entries {
		if e.ok {
			out = append(out, EnsuredTargetDir{Path: e.path, Origin: e.origin})
		}
	}
	d.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].Path) != len(out[j].Path) {
			return len(out[i].Path) > len(out[j].Path)
		}
		return out[i].Path < out[j].Path
	})
	return out
}

// protect marks dir as created on purpose (an empty-folder task mirrored an
// empty source folder): it is never an orphan cleanup candidate.
func (d *jobTargetDirs) protect(dir string) {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.protected[targetDirKey(d.kind, dir)] = true
	d.mu.Unlock()
}

// markFilled records that a task of this job ended with its file in dir
// (uploaded, skipped as already present, completed by an earlier run, or
// copied but the move's source could not be deleted). dir and all of its
// ancestors are then never cleanup candidates: a Drive listing may lag behind
// a fresh upload, so emptiness checks alone are not trusted for them, and on
// other backends the useless List/RMD round trips are saved.
func (d *jobTargetDirs) markFilled(dir string) {
	if d == nil {
		return
	}
	key := targetDirKey(d.kind, dir)
	d.mu.Lock()
	for p := key; p != ""; p = parentDirKey(d.kind, p) {
		if d.filled[p] {
			break // its ancestors are marked already
		}
		d.filled[p] = true
	}
	d.mu.Unlock()
}

// forget drops the existence guarantee for dir and everything below it (the
// folder vanished on the target, WP5 review): the next task ensures it again.
// What the job created stays recorded.
func (d *jobTargetDirs) forget(dir string) {
	if d == nil {
		return
	}
	key := targetDirKey(d.kind, dir)
	d.mu.Lock()
	for k, e := range d.entries {
		if !e.ok {
			continue // in flight: its own call settles it
		}
		if k == key || isStrictlyBelowKey(d.kind, key, k) {
			delete(d.entries, k)
		}
	}
	d.mu.Unlock()
}

// cleanupCandidates returns the directories this job created itself and that
// are neither protected nor filled, deepest first (children before parents).
func (d *jobTargetDirs) cleanupCandidates() []CreatedDir {
	d.mu.Lock()
	out := make([]CreatedDir, 0, len(d.created))
	for k, c := range d.created {
		if d.protected[k] || d.filled[k] {
			continue
		}
		out = append(out, c)
	}
	d.mu.Unlock()
	depth := func(c CreatedDir) int {
		n := 0
		for p := parentDirKey(d.kind, targetDirKey(d.kind, c.Path)); p != ""; p = parentDirKey(d.kind, p) {
			n++
		}
		return n
	}
	sort.Slice(out, func(i, j int) bool {
		di, dj := depth(out[i]), depth(out[j])
		if di != dj {
			return di > dj
		}
		return out[i].Path < out[j].Path
	})
	return out
}

func isContextErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
