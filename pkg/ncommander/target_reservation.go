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
// Files written by the job
// ---------------------------------------------------------------------------

// queueItemStatusClaimed marks a queue_items row recording that the job is
// about to write (or keeps as its copy) tgt_dir + error_msg (the file name)
// for src_path. It is stored before anything can delete the source.
const queueItemStatusClaimed = "CLAIMED"

type writtenClaim struct {
	src, path string
	prior     bool // from an earlier run, or from the job being retried
}

// jobClaims are the files of one job. A nil *jobClaims records nothing.
type jobClaims struct {
	jobID     string
	completed map[string]struct{} // sources recorded COMPLETED before this run

	mu    sync.Mutex
	files map[string][]writtenClaim // target key -> claims
}

type jobClaimsKey struct{}

func claimsFrom(ctx context.Context) *jobClaims {
	c, _ := ctx.Value(jobClaimsKey{}).(*jobClaims)
	return c
}

func (c *jobClaims) add(tgtFs FileSource, dir, name, src string, prior bool) {
	if c == nil {
		return
	}
	key := targetKey(tgtFs, dir, name)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.files[key] = append(c.files[key], writtenClaim{src: src, path: joinPath(tgtFs.Kind(), dir, name), prior: prior})
}

// claimRows returns the files a stored job wrote: its CLAIMED rows and, for
// completed items without one (jobs of older versions), the natural name in
// the recorded folder. completed holds the COMPLETED source paths.
func (e *TransferEngine) claimRows(jobID string, tgtKind FileSourceKind) (rows []QueueItemRecord, completed map[string]struct{}, err error) {
	all, err := e.queueDB.getClaimAndCompletedItems(jobID)
	if err != nil {
		return nil, nil, err
	}
	claimed := map[string]bool{}
	completed = map[string]struct{}{}
	for _, it := range all {
		if it.Status == queueItemStatusClaimed {
			claimed[it.SrcPath] = true
			rows = append(rows, it)
		}
	}
	for _, it := range all {
		if it.Status != queueItemStatusClaimed {
			completed[it.SrcPath] = struct{}{}
			if !claimed[it.SrcPath] {
				it.ErrorMsg = targetChildName(tgtKind, extractBaseName(it.SrcPath))
				rows = append(rows, it)
			}
		}
	}
	return rows, completed, nil
}

func (e *TransferEngine) loadJobClaims(jobID string, tgtFs FileSource) (*jobClaims, error) {
	c := &jobClaims{jobID: jobID, files: map[string][]writtenClaim{}}
	if e.queueDB == nil || jobID == "" {
		return c, nil
	}
	rows, completed, err := e.claimRows(jobID, tgtFs.Kind())
	if err != nil {
		return nil, err
	}
	c.completed = completed
	for _, it := range rows {
		c.add(tgtFs, it.TgtDir, it.ErrorMsg, it.SrcPath, true)
	}
	return c, nil
}

// claimTarget persists that the job is about to write, or to rely on,
// dir/name as the copy of task's source.
func (e *TransferEngine) claimTarget(c *jobClaims, task TransferTask, dir, name string) error {
	if c == nil || c.jobID == "" || e.queueDB == nil {
		return nil
	}
	if err := e.queueDB.RecordItem(c.jobID, task.SourcePath, dir, task.Size, queueItemStatusClaimed, name); err != nil {
		return fmt.Errorf("hedef dosya kaydı yazılamadı (%s): %w", joinPath(task.TargetFs.Kind(), dir, name), err)
	}
	return nil
}

// writtenByOther reports whether the file found at targetPath (key: its
// reservation key) is one the job wrote from another source. A source that
// did not complete in an earlier run may replace its own earlier attempt
// (never on Drive, where two files may share one source path).
func (c *jobClaims) writtenByOther(task TransferTask, key, targetPath string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	claims := append([]writtenClaim(nil), c.files[key]...)
	c.mu.Unlock()
	for _, w := range claims {
		if w.prior && w.src == task.SourcePath && task.SourceFs.Kind() != SourceGDrive {
			if _, done := c.completed[w.src]; !done {
				continue
			}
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

// provenIdentical reports whether the target's content is proven equal to the
// source's.
func (e *TransferEngine) provenIdentical(ctx context.Context, task TransferTask, targetPath string, tgt *FileEntry) bool {
	if tgt.Size != task.Size {
		return false
	}
	equal, known, err := e.sameContent(ctx, task.SourceFs, task.SourcePath, task.TargetFs, targetPath, nil)
	if err != nil {
		return false
	}
	if known {
		return equal
	}
	src, srcErr := e.getFileMD5(ctx, task.SourceFs, task.SourcePath, nil)
	dst, dstErr := e.getFileMD5(ctx, task.TargetFs, targetPath, tgt)
	return srcErr == nil && dstErr == nil && src != "" && strings.EqualFold(src, dst)
}
