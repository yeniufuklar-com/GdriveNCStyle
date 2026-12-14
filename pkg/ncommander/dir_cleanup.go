package ncommander

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"gdrive_mirror_wails/pkg/i18n"
)

// WP7 (docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md §4, F4, §8-D3):
// orphan target folder cleanup.
//
// The engine creates a target folder before the first file of that folder is
// attempted. When the job then ends cancelled, halted (WP1) or with errors,
// folders the job created but never filled used to stay behind. The job now
// remembers which folders it REALLY created (not "ensured": a folder that
// already existed is never recorded) and, when the job did not complete,
// removes the ones that are still empty, deepest first.
//
// Safety rules (in doubt: do not delete):
//   - only folders reported by a DirCreationTracker as created by this job's
//     own call are candidates; a source that cannot tell (or a wrapper that
//     hides it) records nothing and nothing is removed;
//   - folders created on purpose by an empty-folder task (IsDir) are never
//     candidates;
//   - the job's target root and everything above it are never candidates;
//   - emptiness is checked on the backend itself right before removal (not
//     from a cache); a non-empty folder or a failed check means "keep";
//   - Drive folders are moved to the trash (CreatedDirCleaner), never deleted
//     permanently; a Drive target without a cleaner is not cleaned at all;
//   - the cleanup runs after every worker of the job has returned.

// CreatedDir is a directory that a DirCreationTracker call created itself.
type CreatedDir struct {
	Path string // the directory path in the source's own path space
	ID   string // backend handle when the source has one (Drive folder ID)
}

// DirCreationTracker is optionally implemented by a FileSource that can tell
// which directories a recursive CreateDirectory actually created (WP7).
//
// CreateDirectoryTracked behaves like CreateDirectory and additionally
// returns the directories this very call created. A directory that already
// existed, or that a concurrent caller created, must NOT be reported; when
// creation of a level is uncertain the level is not reported. Directories
// created before a failure are returned together with the error.
type DirCreationTracker interface {
	CreateDirectoryTracked(ctx context.Context, path string) ([]CreatedDir, error)
}

// CreatedDirCleaner is optionally implemented by a FileSource whose
// RemoveEmptyDirectory is not suitable for orphan cleanup (Drive: it deletes
// permanently). RemoveCreatedEmptyDirectory must check emptiness on the
// backend itself and return ErrDirNotEmpty (or another error) instead of
// removing a folder that has content; Drive moves the folder to the trash.
type CreatedDirCleaner interface {
	RemoveCreatedEmptyDirectory(ctx context.Context, dir CreatedDir) error
}

// ErrTargetFolderMissing marks a write that failed because its target folder
// no longer exists (e.g. deleted by someone else during the job; Drive 404 on
// the parent). The engine then drops the folder from the job's index so the
// next task recreates it (WP5 review).
var ErrTargetFolderMissing = errors.New("hedef klasör artık mevcut değil")

// ErrDirNotEmpty is returned when an orphan candidate is not empty (anymore).
var ErrDirNotEmpty = errors.New("klasör boş değil")

// errDirGone: the candidate no longer exists (already removed/trashed).
var errDirGone = errors.New("klasör artık mevcut değil")

// orphanCleanupTimeout bounds the whole cleanup pass of one job.
var orphanCleanupTimeout = 2 * time.Minute

// maxOrphanCleanupFailuresInRow stops the pass when the backend keeps failing.
const maxOrphanCleanupFailuresInRow = 3

// ensureDirTracked creates dir level by level and reports the levels it
// created (shared by the Local and SFTP sources).
//
//   - stat(p) reports (isDir, err); an error matching os.ErrNotExist means
//     "missing", any other error means "cannot tell": then the plain
//     recursive mkdirAll runs and nothing is reported.
//   - mkdir(p) creates exactly one level; success means THIS call created it.
//     On failure the level is re-checked: an existing directory (created
//     concurrently by someone else) is fine but not reported.
func ensureDirTracked(dir string, parentOf func(string) string,
	stat func(string) (bool, error), mkdir func(string) error, mkdirAll func(string) error) ([]CreatedDir, error) {
	var missing []string
	for p := dir; ; {
		isDir, err := stat(p)
		if err == nil {
			if !isDir {
				return nil, fmt.Errorf("klasör oluşturulamadı, yol bir dosya: %s", p)
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) && !os.IsNotExist(err) {
			return nil, mkdirAll(dir) // undecidable: create, but track nothing
		}
		missing = append(missing, p)
		parent := parentOf(p)
		if parent == "" || parent == p {
			break
		}
		p = parent
	}
	var created []CreatedDir
	for i := len(missing) - 1; i >= 0; i-- {
		p := missing[i]
		if err := mkdir(p); err != nil {
			if isDir, sErr := stat(p); sErr == nil && isDir {
				continue // created concurrently by someone else: not ours
			}
			return created, err
		}
		created = append(created, CreatedDir{Path: p})
	}
	return created, nil
}

// SetCleanupEmptyCreatedDirs enables or disables the WP7 orphan folder
// cleanup (config "cleanup_empty_created_dirs", default on, §8-D3). It is read
// when a job ends, so a change applies to the running job too.
func (e *TransferEngine) SetCleanupEmptyCreatedDirs(enabled bool) {
	e.noOrphanCleanup.Store(!enabled)
}

// newJobTargetDirsFor builds a job's target folder index; creation tracking
// follows the cleanup setting at job start (turning the setting on mid-job
// therefore cleans nothing for that job: nothing was tracked).
func (e *TransferEngine) newJobTargetDirsFor(kind FileSourceKind) *jobTargetDirs {
	d := newJobTargetDirs(kind)
	d.track = e.CleanupEmptyCreatedDirs()
	return d
}

// CleanupEmptyCreatedDirs reports whether the orphan folder cleanup is on.
func (e *TransferEngine) CleanupEmptyCreatedDirs() bool {
	return !e.noOrphanCleanup.Load()
}

// cleanupOrphanTargetDirs removes the still-empty folders this job created
// below targetRoot (deepest first). It must run after every worker returned.
func (e *TransferEngine) cleanupOrphanTargetDirs(ctx context.Context, fs FileSource, targetRoot string, dirs *jobTargetDirs) {
	if dirs == nil || fs == nil {
		return
	}
	cands := dirs.cleanupCandidates()
	if len(cands) == 0 {
		return
	}
	kind := fs.Kind()
	cleaner, hasCleaner := fs.(CreatedDirCleaner)
	if kind == SourceGDrive && !hasCleaner {
		// Never delete Drive folders permanently: without a trash-based cleaner
		// the orphans are left alone.
		e.log("WARNING", i18n.Tf("log_dir_cleanup_001", "NCommander: İşin oluşturduğu %d boş hedef klasör temizlenmedi (çöp kutusu desteği yok).", len(cands)))
		return
	}
	rootKey := targetDirKey(kind, targetRoot)

	removed, kept, failedInRow := 0, 0, 0
	for _, cd := range cands {
		if failedInRow >= maxOrphanCleanupFailuresInRow {
			// e.g. revoked token / lost connection: every call would fail.
			e.log("WARNING", i18n.Tf("log_dir_cleanup_002", "NCommander: Yetim klasör temizliği art arda hatalar nedeniyle bırakıldı; kalan klasörler korunuyor (%d kaldırıldı).", removed))
			break
		}
		if ctx.Err() != nil {
			e.log("WARNING", i18n.Tf("log_dir_cleanup_003", "NCommander: Yetim klasör temizliği zaman aşımı/iptal nedeniyle yarıda kaldı (%d kaldırıldı).", removed))
			break
		}
		key := targetDirKey(kind, cd.Path)
		if !isStrictlyBelowKey(kind, rootKey, key) {
			kept++ // the target root itself or outside it: never touched
			continue
		}
		var err error
		if hasCleaner {
			err = cleaner.RemoveCreatedEmptyDirectory(ctx, cd)
		} else {
			err = removeEmptyDirChecked(ctx, fs, cd.Path)
		}
		if err == nil || errors.Is(err, errDirGone) || errors.Is(err, ErrDirNotEmpty) {
			failedInRow = 0
		} else {
			failedInRow++
		}
		switch {
		case err == nil:
			removed++
			if kind == SourceGDrive {
				e.log("INFO", i18n.Tf("log_dir_cleanup_004", "NCommander: İşin oluşturduğu boş hedef klasör çöp kutusuna taşındı -> '%s'", cd.Path))
			} else {
				e.log("INFO", i18n.Tf("log_dir_cleanup_005", "NCommander: İşin oluşturduğu boş hedef klasör kaldırıldı -> '%s'", cd.Path))
			}
		case errors.Is(err, errDirGone):
			// already gone: nothing to do
		case errors.Is(err, ErrDirNotEmpty):
			kept++
		default:
			kept++
			e.log("WARNING", i18n.Tf("log_dir_cleanup_006", "NCommander: Boş hedef klasör kaldırılamadı, korunuyor ('%s'): %v", cd.Path, err))
		}
	}
	if removed > 0 && kind == SourceGDrive && e.afterDriveTrash != nil {
		e.afterDriveTrash()
	}
	if removed > 0 {
		e.log("INFO", i18n.Tf("log_dir_cleanup_007", "NCommander: Tamamlanmayan işin oluşturduğu %d boş hedef klasör temizlendi (%d klasör korundu).", removed, kept))
	}
}

// removeEmptyDirChecked lists dir on the backend (Local/FTP/SFTP List is not
// cached) and removes it with RemoveEmptyDirectory only when it is empty.
// RemoveEmptyDirectory itself refuses non-empty folders on these backends
// (rmdir semantics), which closes the window between check and removal.
func removeEmptyDirChecked(ctx context.Context, fs FileSource, dir string) error {
	if fs.Kind() == SourceLocal {
		// LocalFileSource.List answers a missing path with the drive list.
		if _, err := os.Stat(dir); err != nil {
			if os.IsNotExist(err) {
				return errDirGone
			}
			return err
		}
	}
	entries, err := fs.List(ctx, dir)
	if err != nil {
		return fmt.Errorf("boşluk kontrolü başarısız: %w", err)
	}
	if len(entries) > 0 {
		return ErrDirNotEmpty
	}
	return fs.RemoveEmptyDirectory(ctx, dir)
}

// isStrictlyBelowKey reports whether key is a strict descendant of root (both
// normalized with targetDirKey). Unknown/empty root: false.
func isStrictlyBelowKey(kind FileSourceKind, root, key string) bool {
	if root == "" || key == "" || key == root {
		return false
	}
	for p := parentDirKey(kind, key); p != ""; p = parentDirKey(kind, p) {
		if p == root {
			return true
		}
	}
	return false
}
