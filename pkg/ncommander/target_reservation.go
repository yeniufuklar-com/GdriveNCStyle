package ncommander

// Two sources must never end in one target file. Two layers guarantee it:
//
//   - targetRegistry: every file task holds its final target (file system,
//     folder, name), and a move also its source path, from before the target
//     is looked at until it has been verified and the source deleted.
//   - jobClaims: the files the running job (or the job it resumes or retries)
//     wrote; none of them is overwritten by another source.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"gdrive_mirror_wails/pkg/i18n"
	"golang.org/x/text/cases"
)

// targetRegistry is the engine-wide set of reserved files.
//
// Lock order: mu is a leaf; nothing is called while holding it. No deadlock:
// a task only ever waits while it holds no reservation (all its keys are taken
// together or not at all), and a task that holds keys never waits for another
// one (further names are only tried).
type targetRegistry struct {
	mu       sync.Mutex
	held     map[string]bool
	released chan struct{} // closed and replaced whenever keys are freed
}

// take reserves all keys if every one of them is free; otherwise it takes
// nothing and returns the channel that is closed at the next release.
func (r *targetRegistry) take(keys []string) (func(), <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.held == nil {
		r.held = make(map[string]bool)
		r.released = make(chan struct{})
	}
	for _, k := range keys {
		if r.held[k] {
			return nil, r.released
		}
	}
	var taken []string
	for _, k := range keys {
		if !r.held[k] { // keys may repeat
			r.held[k] = true
			taken = append(taken, k)
		}
	}
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, k := range taken {
			delete(r.held, k)
		}
		taken = nil
		close(r.released)
		r.released = make(chan struct{})
	}, nil
}

// reserveTargets waits until all keys are free and takes them together. The
// wait ends with an error on stop or context cancellation; while the engine is
// paused nothing is taken.
func (e *TransferEngine) reserveTargets(ctx context.Context, keys ...string) (func(), error) {
	for {
		if e.checkPauseAndStop(ctx) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return nil, errors.New("işlem durduruldu")
		}
		release, changed := e.locks.take(keys)
		if release != nil {
			if e.isPaused.Load() {
				release()
				continue
			}
			return release, nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
		}
	}
}

// fsIdentity names the storage a source reads and writes: the account,
// profile or Drive root, not only the kind.
func fsIdentity(fs FileSource) string {
	join := func(parts ...any) string { return fmt.Sprintln(append([]any{fs.Kind()}, parts...)...) }
	switch s := fs.(type) {
	case *LocalFileSource:
		return string(SourceLocal)
	case *GDriveFileSource:
		return join(s.AccountID(), s.rootFolderID, s.singleFileID)
	case *DropboxFileSource:
		return join(s.accountID, s.mode)
	case *FTPFileSource:
		return join(strings.ToLower(s.profile.Host), s.profile.Port, s.profile.Username)
	case *SFTPFileSource:
		return join(strings.ToLower(s.profile.Host), s.profile.Port, s.profile.Username)
	case *NCShareFileSource:
		return join(s.ShareID(), strings.ToLower(s.profile.Host), s.profile.Port)
	default:
		if fs.Kind() == SourceLocal {
			return string(SourceLocal) // a wrapper of the local file system
		}
		return join(fmt.Sprintf("%p", fs))
	}
}

// resolveLocalDir follows symlinks in the existing part of dir.
func resolveLocalDir(dir string) string {
	dir = filepath.Clean(dir)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return resolved
	}
	parent := filepath.Dir(dir)
	if parent == dir {
		return dir
	}
	return filepath.Join(resolveLocalDir(parent), filepath.Base(dir))
}

// reservationKey folds letter case and Unicode form: two files that share a
// key without being one file are merely transferred one after the other.
func reservationKey(identity string, kind FileSourceKind, dir, name string) string {
	if kind == SourceLocal {
		dir = resolveLocalDir(dir)
	}
	return foldedKey(identity, kind, dir, name)
}

// foldedKey is reservationKey for an already resolved folder.
func foldedKey(identity string, kind FileSourceKind, dir, name string) string {
	return identity + "\x00" + cases.Fold().String(normName(joinPath(kind, dir, name)))
}

func targetKey(fs FileSource, dir, name string) string {
	return reservationKey(fsIdentity(fs), fs.Kind(), dir, name)
}

// sourceKey is the key of the file at p itself (same key space as targets).
func sourceKey(fs FileSource, p string) string {
	if fs.Kind() == SourceLocal {
		return targetKey(fs, filepath.Dir(p), filepath.Base(p))
	}
	return targetKey(fs, "", p)
}

// ---------------------------------------------------------------------------
// Files written by the job's lineage (see queue_db.go)
// ---------------------------------------------------------------------------

type writtenClaim struct {
	// src is the source path; "" : a remote job may still be writing path.
	src, path string
	srcID     string // Drive file ID of the source, when known
	prior     bool   // read from the database when the job started
}

// A stored claim is claimSep + source file ID + claimSep + file name (the name
// may contain anything). Rows of the previous format are the name, with
// claimSep + ID appended for a Drive source.
const claimSep = "\x1f"

func encodeClaim(name, srcID string) string {
	return claimSep + srcID + claimSep + name
}

func decodeClaim(value string) (name, srcID string) {
	if rest, ok := strings.CutPrefix(value, claimSep); ok {
		srcID, name, _ = strings.Cut(rest, claimSep)
		return name, srcID
	}
	if i := strings.LastIndex(value, claimSep); i >= 0 {
		return value[:i], value[i+len(claimSep):]
	}
	return value, ""
}

// sourceFileID identifies a Drive source file: two files may share one path.
func sourceFileID(ctx context.Context, task TransferTask) string {
	if task.sourceID != "" {
		return task.sourceID
	}
	if task.SourceFs.Kind() != SourceGDrive {
		return ""
	}
	entry, err := task.SourceFs.Stat(ctx, task.SourcePath)
	if err != nil || entry == nil {
		return ""
	}
	return entry.DriveID
}

// jobClaims are the files of one job's lineage. A nil *jobClaims records
// nothing.
type jobClaims struct {
	jobID string
	// completed: sources some job of the lineage recorded COMPLETED before
	// this run.
	completed map[string]bool

	mu    sync.Mutex
	files map[string][]writtenClaim // target key -> claims
	// prior claims by source path and by Drive file ID.
	bySource, byID map[string][]writtenClaim
}

type jobClaimsKey struct{}

func claimsFrom(ctx context.Context) *jobClaims {
	c, _ := ctx.Value(jobClaimsKey{}).(*jobClaims)
	return c
}

func (c *jobClaims) add(tgtFs FileSource, dir, name string, w writtenClaim) {
	if c == nil {
		return
	}
	w.path = joinPath(tgtFs.Kind(), dir, name)
	c.put(targetKey(tgtFs, dir, name), w)
}

func (c *jobClaims) put(key string, w writtenClaim) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.files[key] = append(c.files[key], w)
	if !w.prior || w.src == "" {
		return
	}
	if c.bySource == nil {
		c.bySource, c.byID = map[string][]writtenClaim{}, map[string][]writtenClaim{}
	}
	c.bySource[w.src] = append(c.bySource[w.src], w)
	if w.srcID != "" {
		c.byID[w.srcID] = append(c.byID[w.srcID], w)
	}
}

func (c *jobClaims) at(key string) []writtenClaim {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]writtenClaim(nil), c.files[key]...)
}

// unsettled reports whether a remote job may still be writing dir/name.
func (c *jobClaims) unsettled(tgtFs FileSource, dir, name string) bool {
	if c == nil {
		return false
	}
	for _, w := range c.at(targetKey(tgtFs, dir, name)) {
		if w.src == "" {
			return true
		}
	}
	return false
}

// hasID reports that an earlier attempt claimed a target for the Drive file.
func (c *jobClaims) hasID(id string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.byID[id]) > 0
}

func (c *jobClaims) completedBefore(src string) bool {
	return c != nil && c.completed[src]
}

// sameSource reports that w was written from task's source file: a Drive file
// is recognised by its ID, any other source by its path.
func sameSource(w writtenClaim, task TransferTask, srcID string) bool {
	if task.SourceFs.Kind() == SourceGDrive {
		return srcID != "" && w.srcID == srcID
	}
	return w.src == task.SourcePath
}

// ownCopies returns the names in dir under which an earlier attempt that
// completed task's source may have left it.
func (c *jobClaims) ownCopies(task TransferTask, dir, srcID string) []string {
	if !c.completedBefore(task.SourcePath) {
		return nil
	}
	kind := task.TargetFs.Kind()
	c.mu.Lock()
	var own []string
	seen := map[string]bool{}
	claims := c.bySource[task.SourcePath]
	if task.SourceFs.Kind() == SourceGDrive {
		claims = c.byID[srcID]
	}
	for _, w := range claims {
		name := targetChildName(kind, extractBaseName(w.path))
		if !seen[name] && sameSource(w, task, srcID) && joinPath(kind, dir, name) == w.path {
			seen[name] = true
			own = append(own, name)
		}
	}
	c.mu.Unlock()
	var out []string
	for _, name := range own {
		if !c.unsettled(task.TargetFs, dir, name) {
			out = append(out, name)
		}
	}
	return out
}

// loadJobClaims reads what the job's lineage wrote and completed. COMPLETED
// items without a claim (jobs of older versions) count under their natural
// name in the recorded folder.
func (e *TransferEngine) loadJobClaims(jobID string, tgtFs FileSource) (*jobClaims, error) {
	c := &jobClaims{jobID: jobID, completed: map[string]bool{}, files: map[string][]writtenClaim{}}
	if e.queueDB == nil || jobID == "" {
		return c, nil
	}
	rows, err := e.queueDB.lineageItems(jobID)
	if err != nil {
		return nil, err
	}
	type jobSource struct{ job, src string }
	claimed := map[jobSource]bool{}
	for _, it := range rows {
		if it.Status == queueItemStatusClaimed {
			claimed[jobSource{it.JobID, it.SrcPath}] = true
		}
	}
	identity, kind := fsIdentity(tgtFs), tgtFs.Kind()
	resolved := map[string]string{} // local folders, resolved once each
	add := func(dir, name string, w writtenClaim) {
		real := dir
		if kind == SourceLocal {
			var ok bool
			if real, ok = resolved[dir]; !ok {
				real = resolveLocalDir(dir)
				resolved[dir] = real
			}
		}
		w.path, w.prior = joinPath(kind, dir, name), true
		c.put(foldedKey(identity, kind, real, name), w)
	}
	for _, it := range rows {
		switch it.Status {
		case queueItemStatusClaimed:
			name, id := decodeClaim(it.ErrorMsg)
			add(it.TgtDir, name, writtenClaim{src: it.SrcPath, srcID: id})
			// A previous-format name containing claimSep is ambiguous: keep
			// both readings.
			if name != it.ErrorMsg && !strings.HasPrefix(it.ErrorMsg, claimSep) {
				add(it.TgtDir, it.ErrorMsg, writtenClaim{src: it.SrcPath})
			}
		case "COMPLETED":
			c.completed[it.SrcPath] = true
			if !claimed[jobSource{it.JobID, it.SrcPath}] {
				add(it.TgtDir, targetChildName(kind, extractBaseName(it.SrcPath)), writtenClaim{src: it.SrcPath})
			}
		}
	}
	return c, nil
}

// claimTarget persists that the job is about to write, or to rely on,
// dir/name as the copy of task's source.
func (e *TransferEngine) claimTarget(c *jobClaims, task TransferTask, dir, name, srcID string) error {
	if c == nil || c.jobID == "" || e.queueDB == nil {
		return nil
	}
	if _, err := e.queueDB.insertClaim(c.jobID, task.SourcePath, dir, task.Size, encodeClaim(name, srcID)); err != nil {
		return errors.New(i18n.Tf("log_operations_075", "NCommander: '%s' için hedef kaydı yazılamadı, dosya aktarılmadı: %v", joinPath(task.TargetFs.Kind(), dir, name), err))
	}
	return nil
}

// markUnsettled stores, before a remote job starts, that it may be writing
// dir/name; the returned func removes the mark once the job has ended.
func (e *TransferEngine) markUnsettled(c *jobClaims, task TransferTask, dir, name string) (func(), error) {
	if c == nil || c.jobID == "" || e.queueDB == nil {
		return func() {}, nil
	}
	id, err := e.queueDB.insertClaim(c.jobID, "", dir, task.Size, encodeClaim(name, ""))
	if err != nil {
		return nil, errors.New(i18n.Tf("log_operations_075", "NCommander: '%s' için hedef kaydı yazılamadı, dosya aktarılmadı: %v", joinPath(task.TargetFs.Kind(), dir, name), err))
	}
	// A mark that cannot be removed only makes a later attempt take a new name.
	return func() { _ = e.queueDB.deleteItem(id) }, nil
}

// writtenByOther reports whether the file found at targetPath (key: its
// reservation key) is one the lineage wrote from another source. A source may
// replace what it wrote itself (sameSource), except that a path a move already
// completed now holds another file.
func (c *jobClaims) writtenByOther(task TransferTask, key, targetPath, srcID string) bool {
	if c == nil {
		return false
	}
	for _, w := range c.at(key) {
		if w.prior && w.src != "" && sameSource(w, task, srcID) &&
			(task.SourceFs.Kind() == SourceGDrive || task.Op != OpMove || !c.completed[w.src]) {
			continue
		}
		if task.TargetFs.Kind() != SourceLocal || w.path == targetPath {
			return true
		}
		// Local: names differing in case or Unicode form may be two files.
		a, aErr := os.Stat(w.path)
		b, bErr := os.Stat(targetPath)
		if aErr == nil && bErr == nil && os.SameFile(a, b) {
			return true
		}
	}
	return false
}

// localizedError words a cause in the UI language.
type localizedError struct {
	msg   string
	cause error
}

func (e localizedError) Error() string { return e.msg }
func (e localizedError) Unwrap() error { return e.cause }

// provenIdentical reports whether the target's content is proven equal to the
// source's.
func (e *TransferEngine) provenIdentical(ctx context.Context, task TransferTask, targetPath string, tgt *FileEntry) bool {
	if tgt.Size != task.Size {
		return false
	}
	if task.Op == OpMove {
		ctx = freshSource(ctx)
	}
	equal, known, err := e.sameContent(ctx, task.SourceFs, task.readPath(), task.TargetFs, targetPath, nil)
	if err != nil {
		return false
	}
	if known {
		return equal
	}
	src, srcErr := e.getFileMD5(ctx, task.SourceFs, task.readPath(), nil)
	dst, dstErr := e.getFileMD5(ctx, task.TargetFs, targetPath, tgt)
	return srcErr == nil && dstErr == nil && src != "" && strings.EqualFold(src, dst)
}
