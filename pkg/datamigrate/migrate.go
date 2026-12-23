// Package datamigrate moves the application data of an old Windows install
// (kept next to the program under Program Files, or redirected into the
// user's VirtualStore) into the per-user data directory chosen by
// pkg/appdir for the installed layout.
//
// The code is OS-independent so it can be tested anywhere; the caller only
// invokes it for appdir.SourceWindowsInstalled, before anything reads the
// data directory. Nothing in the source is deleted before the target copy is
// committed, durably flushed and re-verified.
//
// State files in the target directory:
//
//	.migration.lock              owner token; created only with O_EXCL; held
//	                             while working; heartbeat (mtime) every
//	                             lockHeartbeat, stale after lockStaleAfter
//	.migration.lock.takeover     short-lived O_EXCL guard: heartbeat, stale
//	                             takeover and release happen only under it
//	                             (see "Lock scheme" below)
//	.migration-pending           a source exists and nothing was committed yet:
//	                             the next start retries even if this session
//	                             creates config.json
//	.migration-journal           JSON: phase, source, staging, ordered moves,
//	                             every file with size + SHA-256
//	.migrated-from-programfiles  marker: committed, never migrate again
//
// Protocol (every step is re-entrant; "crash" = process killed at any point):
//
//	no journal ──copy+verify into staging──► journal{committing}
//	committing ──renames (asides first, config/accounts last)──► journal{committed}
//	committed  ──marker, drop pending──► fsync + re-hash target ──► journal{verified}
//	verified   ──delete source files still matching the journal──► journal{done}
//	done       ──after leftoverRetention: drop asides/staging, journal──► (marker only)
//
//	Lost lock (this process stalled > lockStaleAfter and was taken over):
//	ownership is verified before each mutation (journal and marker writes,
//	every rename incl. rollback, every deletion incl. leftovers and empty
//	source directories, pending writes); a TOCTOU window of one operation
//	remains (laptop sleep/hibernate can make a live holder look stale). The
//	attempt then stops, removes only its own unreferenced staging copy,
//	waits for the lock again and re-reads the whole state; a journal written
//	by it is finished by whoever holds the lock.
//
//	Source deletion rule (single, no exceptions): a source file is deleted
//	only if its target copy has exactly the journal's SHA-256. A missing or
//	different target (whatever its mtime: clocks step, FAT has 2 s
//	granularity) keeps its source copy forever (TargetKept, told once), also
//	when the app legitimately rewrote it later. Files that failed in the
//	committing run are recorded in VerifyFailed before anything else (if
//	that record cannot be written, nothing is deleted). Only a missing
//	queue.db-wal/-shm is accepted. Journal version 2; a v1 journal in phase
//	"verified" is re-verified under this rule before any deletion.
//
//	At start with journal{committing}: roll FORWARD if every staged/committed
//	file still matches the journal hashes, else roll BACK to the
//	pre-migration state (asides restored) and start over from the source.
//	journal{committed} means "finish, never redo".
package datamigrate

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// MarkerFile records a committed migration in the target.
	MarkerFile = ".migrated-from-programfiles"
	// PendingFile records a source that still has to be migrated.
	PendingFile = ".migration-pending"
	// JournalFile records an unfinished (or recently finished) migration.
	JournalFile = ".migration-journal"
	lockFile    = ".migration.lock"
	// stagingPrefix names the staging directories inside the target.
	stagingPrefix = ".migration-staging-"
	// asideInfix names target entries moved out of the way of migrated data.
	asideInfix = ".premigration-"
	// rolledBackPrefix names kept copies of items undone by a recovery
	// rollback (they may hold data a session wrote after a failed rollback).
	rolledBackPrefix = ".migration-rolled-back-"
)

// Journal phases.
const (
	PhaseCommitting = "committing"
	PhaseCommitted  = "committed"
	PhaseVerified   = "verified"
	PhaseDone       = "done"
)

// Tunables (variables so tests can shorten them).
var (
	lockHeartbeat     = 2 * time.Second
	lockStaleAfter    = 30 * time.Second
	lockWaitMax       = 5 * time.Minute // only reachable while the holder's heartbeat is fresh
	lockPoll          = 100 * time.Millisecond
	leftoverRetention = 14 * 24 * time.Hour
	now               = time.Now
)

// Items are the top-level data entries that are migrated. logs/ and lang/
// are deliberately not migrated. .master_key travels together with
// remote_profiles.json (the stored passwords are encrypted with it); the
// queue database travels with its WAL and shared-memory files as one unit.
// token.json is the pre-v2 single-account token the account manager still
// imports.
var Items = []string{
	"config.json",
	"accounts.json",
	"dropbox_accounts.json",
	"dropbox_app_keys.json",
	"credentials.json",
	"tokens",
	"token.json",
	".master_key",
	"favorites.json",
	"remote_profiles.json",
	"known_hosts.json",
	"nc_shares.json",
	"nc_weblink_archive.json",
	"ncshare_cert.pem",
	"ncshare_key.pem",
	"tsnet-state",
	"queue.db",
	"queue.db-wal",
	"queue.db-shm",
}

// queueUnit is moved as one unit: if any of them is migrated, every existing
// target entry of the unit is moved aside so no foreign WAL/SHM stays beside
// the migrated database.
var queueUnit = []string{"queue.db", "queue.db-wal", "queue.db-shm"}

// triggerItems mark a source as holding data worth migrating and the target
// as already having data.
var triggerItems = []string{"config.json", "accounts.json", "dropbox_accounts.json"}

// ErrBusy: another instance kept the migration lock for longer than
// lockWaitMax while staying alive.
var ErrBusy = errors.New("başka bir uygulama örneği veri taşıma işlemini yürütüyor")

// errLockLost: the lock was taken over (this process was suspended for
// longer than lockStaleAfter); the run stops before any further change.
var errLockLost = errors.New("taşıma kilidi kaybedildi")

// Status is the outcome of Run.
type Status int

const (
	// StatusNotApplicable: the caller did not run a migration.
	StatusNotApplicable Status = iota
	// StatusNotNeeded: the target already has data or no source has any.
	StatusNotNeeded
	// StatusAlreadyDone: an earlier run committed the migration (this run
	// may have finished its later phases).
	StatusAlreadyDone
	// StatusMigrated: this run committed the migration.
	StatusMigrated
	// StatusFailed: nothing was committed; the source is untouched and the
	// pending marker makes the next start retry.
	StatusFailed
)

func (s Status) String() string {
	switch s {
	case StatusNotApplicable:
		return "not-applicable"
	case StatusNotNeeded:
		return "not-needed"
	case StatusAlreadyDone:
		return "already-done"
	case StatusMigrated:
		return "migrated"
	case StatusFailed:
		return "failed"
	}
	return "unknown"
}

// Options are the inputs of Run.
type Options struct {
	Target  string   // the new (per-user) data directory; must exist
	Sources []string // candidate old data directories, in priority order
}

// Result describes what Run did.
type Result struct {
	Status Status
	Source string   // the source that was (or is being) migrated
	Target string   // the target directory
	Files  []string // migrated files, relative to Source (slash separated)
	// Phase is the journal phase at the end of the run ("" = no journal).
	Phase string
	// RolledForward / RolledBack: an interrupted commit was completed or
	// undone by this run.
	RolledForward, RolledBack bool
	// CleanupErrors lists problems after a committed migration (source
	// files not deleted, target re-verification mismatch, marker write).
	// Never fatal; the source is kept whenever in doubt.
	CleanupErrors []string
	// NotifyCleanup: CleanupErrors should be shown in the UI (once, on the
	// run that committed or detected a verification problem).
	NotifyCleanup bool
	// Shelved: entries that already were in the target (e.g. written by a
	// session after a failed attempt) and were moved aside by this commit
	// (paths in the target; kept for leftoverRetention).
	Shelved []string
	Err     error // set for StatusFailed
}

// Test hooks (nil in production).
var (
	// hookStep is called at every named step (see step names in the code:
	// "copied:<rel>", "staged", "journal:committing", "aside:<name>",
	// "renamed:<name>", "journal:committed", "marker", "pending-removed",
	// "synced", "journal:verified", "delete:<rel>", "journal:done").
	// Returning errSimulatedCrash aborts the run like a kill (no cleanup);
	// any other error is treated as a failure of that step.
	hookStep func(step string) error
	// hookAfterCopy is called with each staged file after it was written and
	// before it is verified (simulated corruption).
	hookAfterCopy func(rel, staged string)
)

// errSimulatedCrash makes Run stop at once, leaving every file as a killed
// process would (tests only).
var errSimulatedCrash = errors.New("simulated crash")

type crashPanic struct{}

// journalMove is one planned rename: an entry of the target moved aside
// (Aside != "") and/or a staged item moved into place (Staged).
type journalMove struct {
	Name   string `json:"name"`
	Staged bool   `json:"staged"`
	Aside  string `json:"aside,omitempty"`
}

type journalFile struct {
	Rel    string `json:"rel"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// journalVersion 2: single deletion rule (target SHA-256 must match). A v1
// journal in phase "verified" may have accepted targets by mtime, so it is
// re-verified (as "committed") before anything is deleted.
const journalVersion = 2

type journal struct {
	Version     int           `json:"version"`
	Phase       string        `json:"phase"`
	Source      string        `json:"source"`
	Staging     string        `json:"staging"` // base name inside the target
	Moves       []journalMove `json:"moves"`
	Files       []journalFile `json:"files"`
	CommittedAt time.Time     `json:"committed_at,omitempty"`
	DoneAt      time.Time     `json:"done_at,omitempty"`
	SourceKept  []string      `json:"source_kept,omitempty"`
	// Notified: a verification problem was already shown once.
	Notified bool `json:"notified,omitempty"`
	// VerifyFailed: files whose target copy failed the same-run
	// verification; recorded at once so a later run can never accept them.
	VerifyFailed []string `json:"verify_failed,omitempty"`
	// TargetKept: files whose target copy could not be proven good; their
	// source copies are never deleted (and not retried).
	TargetKept []string `json:"target_kept,omitempty"`
}

type runState struct {
	target  string
	opts    Options
	lock    *heldLock
	crashed bool
	res     *Result
	// staging created by this attempt and not yet referenced by a journal
	// (safe to remove when the attempt is abandoned).
	ownStaging string
}

// lockLostPanic unwinds an attempt whose lock was taken over; Run then waits
// for the lock again and re-reads the whole state.
type lockLostPanic struct{}

// mustOwn stops the attempt (without touching anything) when the lock is no
// longer ours. It is called before every change that another instance could
// also be making: journal writes, renames, marker, source deletions.
func (st *runState) mustOwn() {
	if st.lock != nil && st.lock.ensureOwned() != nil {
		panic(lockLostPanic{})
	}
}

func (st *runState) step(name string) error { return crashPoint(name) }

// crashPoint calls the test hook; a simulated crash unwinds the whole Run
// without any cleanup (as a killed process would).
func crashPoint(name string) error {
	if hookStep == nil {
		return nil
	}
	err := hookStep(name)
	if errors.Is(err, errSimulatedCrash) {
		panic(crashPanic{})
	}
	return err
}

// Run performs (or continues) the migration described in the package
// documentation. It never panics on I/O errors and never deletes source data
// that is not proven to be committed in the target.
//
// If the lock is lost during an attempt (another instance took it over after
// this process stalled for longer than lockStaleAfter), the attempt stops
// before its next change, removes only what it alone created and owns, and
// goes back to waiting for the lock; once it gets the lock it re-reads the
// whole state (journal, marker, pending, sources). The total wait is bounded
// by lockWaitMax.
func Run(opts Options) (res Result) {
	target := opts.Target
	res = Result{Status: StatusNotNeeded, Target: target}
	if target == "" {
		return res
	}
	defer func() {
		// A simulated crash outside the locked attempt (e.g. while writing
		// the pending marker after a lock timeout).
		if r := recover(); r != nil {
			if _, ok := r.(crashPanic); !ok {
				panic(r)
			}
			res.Status, res.Err = StatusFailed, errSimulatedCrash
		}
	}()
	deadline := now().Add(lockWaitMax)
	for {
		if !(&runState{target: target, opts: opts, res: &res}).mayNeedWork() {
			res = Result{Status: StatusNotNeeded, Target: target}
			if exists(filepath.Join(target, MarkerFile)) {
				res.Status = StatusAlreadyDone
			}
			return res
		}
		lock, err := acquireLock(target, deadline)
		if err != nil {
			// Contention or an unwritable target: never give up silently while
			// a source exists; the next start retries.
			res = Result{Status: StatusFailed, Target: target, Err: err}
			st := &runState{target: target, opts: opts, res: &res}
			if src := st.findSource(); src != "" && !exists(filepath.Join(target, MarkerFile)) {
				res.Source = src
				st.writePending(err)
			}
			return res
		}
		res = Result{Status: StatusNotNeeded, Target: target}
		st := &runState{target: target, opts: opts, res: &res, lock: lock}
		if lost := st.attempt(); !lost {
			return res
		}
		// Lost the lock: wait for it again and start over.
	}
}

// attempt runs one locked pass. It reports whether the lock was lost.
func (st *runState) attempt() (lost bool) {
	defer func() {
		r := recover()
		switch r.(type) {
		case nil:
		case crashPanic:
			st.crashed = true
			st.res.Status, st.res.Err = StatusFailed, errSimulatedCrash
		case lockLostPanic:
			lost = true
			if hookLock != nil {
				hookLock("attempt-lost")
			}
			if st.ownStaging != "" {
				_ = os.RemoveAll(st.ownStaging) // never referenced by a journal
			}
		default:
			panic(r)
		}
		st.lock.release(st.crashed)
	}()
	st.locked()
	return false
}

// mayNeedWork is the lock-free pre-check: false only when nothing at all can
// be done (no journal, no pending, and either data/marker in the target or
// no source with data).
func (st *runState) mayNeedWork() bool {
	if exists(filepath.Join(st.target, JournalFile)) || exists(filepath.Join(st.target, PendingFile)) {
		return true
	}
	if exists(filepath.Join(st.target, MarkerFile)) || hasAnyRegular(st.target, triggerItems) {
		return false
	}
	return st.findSource() != ""
}

// locked runs with the lock held; the state is re-read from scratch because
// another instance may have finished while we waited.
func (st *runState) locked() {
	res := st.res
	j, err := readJournal(st.target)
	if err != nil {
		res.Status, res.Err = StatusFailed, fmt.Errorf("taşıma günlüğü okunamadı: %w", err)
		if src := st.findSource(); src != "" {
			res.Source = src
			st.writePending(res.Err)
		}
		return
	}
	if j != nil {
		res.Source = j.Source
		if j.Phase == PhaseCommitting {
			if st.recoverCommitting(j) {
				res.Status, res.RolledForward = StatusMigrated, true
				res.NotifyCleanup = true
				res.Files = journalRels(j)
				res.Shelved = shelved(st.target, j)
				st.finish(j, true)
				return
			}
			res.RolledBack = true
			if res.Err != nil {
				// Rollback impossible: leave everything as it is (the journal
				// makes the next start try again).
				res.Status = StatusFailed
				st.writePending(res.Err)
				return
			}
			// Rolled back to the pre-migration state: start over below.
		} else {
			res.Status = StatusAlreadyDone
			st.finish(j, false)
			if exists(filepath.Join(st.target, MarkerFile)) {
				_ = os.Remove(filepath.Join(st.target, PendingFile)) // stale
			}
			return
		}
	}

	if exists(filepath.Join(st.target, MarkerFile)) {
		// Committed earlier: never migrate again; a stale pending is moot.
		_ = os.Remove(filepath.Join(st.target, PendingFile))
		res.Status = StatusAlreadyDone
		return
	}
	pending := exists(filepath.Join(st.target, PendingFile))
	if !pending && hasAnyRegular(st.target, triggerItems) {
		res.Status = StatusNotNeeded
		return
	}
	source := st.findSource()
	if source == "" {
		_ = os.Remove(filepath.Join(st.target, PendingFile))
		res.Status = StatusNotNeeded
		return
	}
	res.Source = source
	st.writePending(nil)

	j, err = st.stageAndPlan(source)
	if err != nil {
		res.Status, res.Err = StatusFailed, err
		st.writePending(err)
		return
	}
	if err := st.commit(j); err != nil {
		res.Status, res.Err = StatusFailed, err
		st.writePending(err)
		return
	}
	res.Status, res.Files, res.NotifyCleanup = StatusMigrated, journalRels(j), true
	res.Shelved = shelved(st.target, j)
	st.finish(j, true)
}

// findSource returns the first source (not the target itself) holding
// config.json or accounts.json.
func (st *runState) findSource() string {
	for _, s := range st.opts.Sources {
		if s == "" || sameDir(s, st.target) {
			continue
		}
		if hasAnyRegular(s, triggerItems) {
			return s
		}
	}
	return ""
}

func (st *runState) writePending(cause error) {
	st.mustOwn() // no-op without a lock (lock-timeout path)
	msg := fmt.Sprintf("time=%s\n", now().Format(time.RFC3339))
	if st.res.Source != "" {
		msg += "source=" + st.res.Source + "\n"
	}
	if cause != nil {
		msg += fmt.Sprintf("error=%v\n", cause)
	}
	_ = writeFileDurable(filepath.Join(st.target, PendingFile), []byte(msg), 0o600)
}

// ---------------------------------------------------------------------------
// Phase 1: copy, verify, plan.

// stageAndPlan copies the source items into a fresh staging directory,
// verifies them and returns the journal (not yet written). On error the
// staging directory (a redundant copy of the intact source) is removed.
func (st *runState) stageAndPlan(source string) (*journal, error) {
	staging, err := os.MkdirTemp(st.target, stagingPrefix)
	if err != nil {
		return nil, fmt.Errorf("geçici klasör oluşturulamadı: %w", err)
	}
	st.ownStaging = staging
	j := &journal{Version: journalVersion, Phase: PhaseCommitting, Source: source, Staging: filepath.Base(staging)}
	var staged []string
	for _, name := range Items {
		src := filepath.Join(source, name)
		fi, err := os.Stat(src)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			_ = os.RemoveAll(staging)
			return nil, fmt.Errorf("%s okunamadı: %w", name, err)
		}
		var files []journalFile
		switch {
		case fi.IsDir() && name == "tokens":
			files, err = st.copyTree(src, filepath.Join(staging, name), name)
		case fi.Mode().IsRegular():
			var f journalFile
			f, err = st.copyVerified(src, filepath.Join(staging, name), name)
			files = []journalFile{f}
		default:
			continue // unexpected type (e.g. a directory named config.json)
		}
		if err != nil {
			_ = os.RemoveAll(staging)
			return nil, err
		}
		j.Files = append(j.Files, files...)
		staged = append(staged, name)
	}
	if len(staged) == 0 {
		_ = os.RemoveAll(staging)
		return nil, errors.New("taşınacak dosya bulunamadı")
	}
	syncTree(staging)
	j.Moves = planMoves(st.target, staged, now())
	if err := st.step("staged"); err != nil {
		_ = os.RemoveAll(staging)
		return nil, err
	}
	return j, nil
}

// planMoves orders the staged items (config.json and accounts.json last, so
// an interrupted commit still triggers a retry) and plans an aside rename for
// every conflicting target entry, treating queue.db* as one unit.
func planMoves(target string, staged []string, at time.Time) []journalMove {
	stagedSet := map[string]bool{}
	for _, n := range staged {
		stagedSet[n] = true
	}
	names := append([]string(nil), staged...)
	if stagedSet["queue.db"] || stagedSet["queue.db-wal"] || stagedSet["queue.db-shm"] {
		for _, n := range queueUnit {
			if !stagedSet[n] && exists(filepath.Join(target, n)) {
				names = append(names, n)
			}
		}
	}
	rank := func(n string) int {
		switch n {
		case "accounts.json":
			return 1
		case "config.json":
			return 2
		}
		return 0
	}
	sort.SliceStable(names, func(a, b int) bool { return rank(names[a]) < rank(names[b]) })
	stamp := at.Format("20060102-150405")
	moves := make([]journalMove, 0, len(names))
	for _, n := range names {
		m := journalMove{Name: n, Staged: stagedSet[n]}
		if exists(filepath.Join(target, n)) {
			m.Aside = uniqueAside(target, n+asideInfix+stamp)
		}
		moves = append(moves, m)
	}
	return moves
}

func uniqueAside(target, base string) string {
	name := base
	for i := 2; exists(filepath.Join(target, name)); i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	return name
}

// copyTree copies the regular files below srcDir (links to files are
// followed; directory links and special files are skipped).
func (st *runState) copyTree(srcDir, dstDir, relRoot string) ([]journalFile, error) {
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		return nil, fmt.Errorf("%s oluşturulamadı: %w", relRoot, err)
	}
	var out []journalFile
	err := filepath.WalkDir(srcDir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return fmt.Errorf("%s okunamadı: %w", p, walkErr)
		}
		if p == srcDir {
			return nil
		}
		relInTree, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		rel := relRoot + "/" + filepath.ToSlash(relInTree)
		dst := filepath.Join(dstDir, relInTree)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o700)
		}
		if d.Type()&fs.ModeSymlink != 0 {
			fi, err := os.Stat(p)
			if err != nil || !fi.Mode().IsRegular() {
				return nil
			}
		} else if !d.Type().IsRegular() {
			return nil
		}
		f, err := st.copyVerified(p, dst, rel)
		if err != nil {
			return err
		}
		out = append(out, f)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// copyVerified copies src to a new file dst (0600), hashing the bytes read,
// syncs it, then re-reads dst and compares size and SHA-256. The source must
// not change while it is copied.
func (st *runState) copyVerified(src, dst, rel string) (journalFile, error) {
	f := journalFile{Rel: rel}
	before, err := os.Stat(src)
	if err != nil {
		return f, fmt.Errorf("%s okunamadı: %w", rel, err)
	}
	in, err := os.Open(src)
	if err != nil {
		return f, fmt.Errorf("%s açılamadı: %w", rel, err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return f, fmt.Errorf("%s yazılamadı: %w", rel, err)
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(out, h), in)
	syncErr := fsync(out)
	closeErr := out.Close()
	if err := errors.Join(copyErr, syncErr, closeErr); err != nil {
		return f, fmt.Errorf("%s kopyalanamadı: %w", rel, err)
	}
	if err := st.step("copied:" + rel); err != nil {
		return f, fmt.Errorf("%s kopyalanamadı: %w", rel, err)
	}
	after, err := os.Stat(src)
	if err != nil || n != before.Size() || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return f, fmt.Errorf("%s kopyalanırken değişti (başka bir program kullanıyor olabilir)", rel)
	}
	f.Size = n
	f.SHA256 = hex.EncodeToString(h.Sum(nil))

	if hookAfterCopy != nil {
		hookAfterCopy(rel, dst)
	}
	if err := checkFile(dst, f); err != nil {
		return f, fmt.Errorf("%s doğrulama hatası: kopya kaynakla aynı değil (%v)", rel, err)
	}
	return f, nil
}

// ---------------------------------------------------------------------------
// Commit.

// commit writes the journal and performs the planned renames. On a rename
// error everything is rolled back and the journal removed; the staging copy
// (redundant: the source is intact) is removed.
func (st *runState) commit(j *journal) error {
	st.mustOwn()
	if err := writeJournal(st.target, j); err != nil {
		// Journal first (in case the write did land), then the redundant
		// staging copy: never a journal without its staging folder.
		_ = os.Remove(filepath.Join(st.target, JournalFile))
		_ = os.RemoveAll(filepath.Join(st.target, j.Staging))
		return fmt.Errorf("taşıma günlüğü yazılamadı: %w", err)
	}
	st.ownStaging = "" // referenced by the journal from now on
	if err := st.step("journal:" + PhaseCommitting); err != nil {
		return st.rollback(j, err)
	}
	if err := st.applyMoves(j); err != nil {
		return st.rollback(j, err)
	}
	return nil
}

// applyMoves performs the planned renames; it is idempotent (used for the
// first commit and for roll-forward). Afterwards the journal is committed.
func (st *runState) applyMoves(j *journal) error {
	staging := filepath.Join(st.target, j.Staging)
	for _, m := range j.Moves {
		dst := filepath.Join(st.target, m.Name)
		src := filepath.Join(staging, m.Name)
		pendingItem := m.Staged && exists(src)
		if m.Aside != "" && exists(dst) && (pendingItem || !m.Staged) {
			aside := filepath.Join(st.target, m.Aside)
			if exists(aside) {
				return fmt.Errorf("%s kenara alınamadı: %s zaten var", m.Name, m.Aside)
			}
			st.mustOwn()
			if err := renameDurable(dst, aside); err != nil {
				return fmt.Errorf("mevcut %s kenara alınamadı: %w", m.Name, err)
			}
			if err := st.step("aside:" + m.Name); err != nil {
				return err
			}
		}
		if pendingItem {
			if exists(dst) {
				return fmt.Errorf("%s yerine taşınamadı: hedefte beklenmeyen öğe", m.Name)
			}
			st.mustOwn()
			if err := renameDurable(src, dst); err != nil {
				return fmt.Errorf("%s yerine taşınamadı: %w", m.Name, err)
			}
			if err := st.step("renamed:" + m.Name); err != nil {
				return err
			}
		}
	}
	syncDir(st.target)
	j.Phase, j.CommittedAt = PhaseCommitted, now()
	st.mustOwn()
	if err := writeJournal(st.target, j); err != nil {
		return fmt.Errorf("taşıma günlüğü güncellenemedi: %w", err)
	}
	_ = os.Remove(staging) // empty now; nothing secret left
	// Committed: from here on nothing may undo the migration, so a hook
	// error other than a simulated crash is ignored.
	_ = st.step("journal:" + PhaseCommitted)
	return nil
}

// rollback undoes the renames of j (newest first), restores the asides and
// removes the journal and the (redundant) staging copy. It returns cause, or
// a combined error when the rollback itself failed (then the journal stays
// so a later start retries).
func (st *runState) rollback(j *journal, cause error) error {
	st.mustOwn()
	if err := st.undoMoves(j); err != nil {
		st.res.Err = fmt.Errorf("%v; geri alma tamamlanamadı: %w", cause, err)
		return st.res.Err
	}
	syncDir(st.target)
	st.mustOwn()
	_ = os.Remove(filepath.Join(st.target, JournalFile))
	st.mustOwn()
	_ = os.RemoveAll(filepath.Join(st.target, j.Staging))
	return cause
}

func (st *runState) undoMoves(j *journal) error {
	target := st.target
	staging := filepath.Join(target, j.Staging)
	// No staging folder: the staged items were already undone (and the
	// folder renamed away) by an earlier run; only asides remain to restore.
	stagingGone := !exists(staging)
	var errs []error
	for i := len(j.Moves) - 1; i >= 0; i-- {
		m := j.Moves[i]
		dst := filepath.Join(target, m.Name)
		src := filepath.Join(staging, m.Name)
		if m.Staged && !stagingGone && !exists(src) && exists(dst) {
			st.mustOwn()
			if err := renameDurable(dst, src); err != nil {
				errs = append(errs, err)
				continue
			}
			if err := st.step("undo:" + m.Name); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		if m.Aside != "" {
			aside := filepath.Join(target, m.Aside)
			if exists(aside) && !exists(dst) {
				st.mustOwn()
				if err := renameDurable(aside, dst); err != nil {
					errs = append(errs, err)
					continue
				}
				if err := st.step("restore:" + m.Name); err != nil {
					errs = append(errs, err)
				}
			}
		}
	}
	return errors.Join(errs...)
}

// recoverCommitting handles a journal left in "committing" by a crash. It
// rolls forward when every file of the migration still verifies (in the
// staging directory or, already moved, in the target), otherwise rolls back.
// It returns true when the migration is now committed.
func (st *runState) recoverCommitting(j *journal) bool {
	staging := filepath.Join(st.target, j.Staging)
	ok := true
	for _, f := range j.Files {
		top := strings.SplitN(f.Rel, "/", 2)[0]
		p := filepath.Join(staging, filepath.FromSlash(f.Rel))
		if !exists(filepath.Join(staging, top)) {
			p = filepath.Join(st.target, filepath.FromSlash(f.Rel))
		}
		if checkFile(p, f) != nil {
			ok = false
			break
		}
	}
	if ok {
		if err := st.applyMoves(j); err == nil {
			return true
		}
	}
	st.mustOwn()
	if err := st.undoMoves(j); err != nil {
		st.res.Err = fmt.Errorf("yarım kalan taşıma geri alınamadı: %w", err)
		return false
	}
	syncDir(st.target)
	// Journal first: once the undo is complete the journal goes, so a crash
	// below can never leave a journal pointing at a renamed staging folder.
	st.mustOwn()
	_ = os.Remove(filepath.Join(st.target, JournalFile))
	_ = st.step("rollback-journal-removed")
	// The undone items may include data a session wrote after an earlier
	// failed rollback: keep them (removed only by the retention rule).
	if !isEmptyDir(staging) && exists(staging) {
		kept := filepath.Join(st.target, rolledBackPrefix+now().Format("20060102-150405"))
		st.mustOwn()
		if renameDurable(staging, kept) == nil {
			st.res.CleanupErrors = append(st.res.CleanupErrors,
				fmt.Sprintf("yarım kalan taşıma geri alındı; geri alınan dosyalar '%s' içinde saklandı", kept))
			st.res.NotifyCleanup = true
		}
	} else {
		st.mustOwn()
		_ = os.Remove(staging)
	}
	return false
}

// ---------------------------------------------------------------------------
// Finishing phases: marker, verification, source deletion, leftovers.

// finish advances a committed journal as far as possible. sameRun is true
// when the commit happened in this process (no app session ran since, so
// the target must match the journal exactly).
func (st *runState) finish(j *journal, sameRun bool) {
	res := st.res
	if j.Phase == PhaseCommitted {
		if !exists(filepath.Join(st.target, MarkerFile)) {
			marker := fmt.Sprintf("source=%s\ntime=%s\nfiles=%d\n", j.Source, j.CommittedAt.Format(time.RFC3339), len(j.Files))
			err := st.step("marker")
			st.mustOwn()
			if err == nil {
				err = writeFileDurable(filepath.Join(st.target, MarkerFile), []byte(marker), 0o600)
			}
			if err != nil {
				// The journal ("committed") already prevents a re-migration;
				// keep the source and the pending marker, retry next start.
				res.CleanupErrors = append(res.CleanupErrors, fmt.Sprintf("%s yazılamadı: %v (eski kopya silinmedi)", MarkerFile, err))
				res.Phase = j.Phase
				return
			}
		}
		st.mustOwn()
		_ = os.Remove(filepath.Join(st.target, PendingFile))
		if err := st.step("pending-removed"); err != nil {
			res.Phase = j.Phase
			return
		}
		kept, failedNow, problems := st.verifyTarget(j, sameRun)
		if len(failedNow) > 0 {
			// Persist same-run failures before anything else, so no later
			// run can accept these files.
			j.VerifyFailed = unionStrings(j.VerifyFailed, failedNow)
			st.mustOwn()
			err := writeJournal(st.target, j)
			if err == nil {
				err = st.step("verify-failed-recorded")
			}
			if err != nil {
				// Nothing may be deleted without this record: stop here, the
				// journal stays "committed" and the next start verifies again.
				res.CleanupErrors = append(res.CleanupErrors,
					fmt.Sprintf("doğrulama sonucu kaydedilemedi: %v (eski kopyalar silinmedi)", err))
				res.NotifyCleanup = true
				res.Phase = PhaseCommitted
				return
			}
		}
		j.TargetKept = unionStrings(j.TargetKept, kept)
		if len(kept) > 0 {
			res.CleanupErrors = append(res.CleanupErrors, problems...)
			res.CleanupErrors = append(res.CleanupErrors, fmt.Sprintf(
				"yeni klasörde doğrulanamayan dosyaların eski kopyaları silinmedi (%s): %s", j.Source, strings.Join(kept, ", ")))
			if !j.Notified {
				j.Notified = true
				res.NotifyCleanup = true
			}
		}
		j.Phase = PhaseVerified
		st.mustOwn()
		if err := writeJournal(st.target, j); err != nil {
			res.CleanupErrors = append(res.CleanupErrors, fmt.Sprintf("taşıma günlüğü güncellenemedi: %v", err))
			res.Phase = PhaseCommitted
			return
		}
		if err := st.step("journal:" + PhaseVerified); err != nil {
			res.Phase = j.Phase
			return
		}
	}
	if j.Phase == PhaseVerified {
		errs, kept := st.deleteSource(j)
		res.CleanupErrors = append(res.CleanupErrors, errs...)
		if len(errs) > 0 {
			res.Phase = j.Phase
			return
		}
		j.SourceKept = kept
		j.Phase, j.DoneAt = PhaseDone, now()
		st.mustOwn()
		if err := writeJournal(st.target, j); err != nil {
			res.CleanupErrors = append(res.CleanupErrors, fmt.Sprintf("taşıma günlüğü güncellenemedi: %v", err))
			res.Phase = PhaseVerified
			return
		}
		if err := st.step("journal:" + PhaseDone); err != nil {
			res.Phase = j.Phase
			return
		}
	}
	if j.Phase == PhaseDone && now().Sub(j.DoneAt) >= leftoverRetention {
		st.mustOwn()
		st.removeLeftovers(j)
		st.mustOwn()
		_ = os.Remove(filepath.Join(st.target, JournalFile))
		res.Phase = ""
		return
	}
	res.Phase = j.Phase
}

// verifyTarget flushes the committed target files and directories, then
// re-hashes them against the journal. Single rule: a source file may later
// be deleted ONLY if its target copy has exactly the journal's SHA-256.
// Anything else (missing target, different content, whatever its mtime)
// goes to kept: its source copy stays and is never retried. Only a missing
// queue.db-wal / queue.db-shm (SQLite checkpointed) is accepted. A file that
// failed in the committing run (failedNow, persisted in VerifyFailed) is
// never accepted later.
func (st *runState) verifyTarget(j *journal, sameRun bool) (kept, failedNow, problems []string) {
	dirs := map[string]bool{st.target: true}
	for _, f := range j.Files {
		p := filepath.Join(st.target, filepath.FromSlash(f.Rel))
		dirs[filepath.Dir(p)] = true
		if fh, err := os.OpenFile(p, os.O_RDWR, 0); err == nil {
			_ = fsync(fh)
			_ = fh.Close()
		}
	}
	for d := range dirs {
		syncDir(d)
	}
	_ = st.step("synced")
	failed := map[string]bool{}
	for _, r := range j.VerifyFailed {
		failed[r] = true
	}
	for _, f := range j.Files {
		if failed[f.Rel] {
			kept = append(kept, f.Rel)
			problems = append(problems, fmt.Sprintf("%s: önceki doğrulamada başarısız", f.Rel))
			continue
		}
		err := checkFile(filepath.Join(st.target, filepath.FromSlash(f.Rel)), f)
		if err == nil {
			continue
		}
		if errors.Is(err, fs.ErrNotExist) && (f.Rel == "queue.db-wal" || f.Rel == "queue.db-shm") {
			continue // SQLite checkpointed and removed its WAL/SHM
		}
		if sameRun {
			failedNow = append(failedNow, f.Rel)
		}
		kept = append(kept, f.Rel)
		problems = append(problems, fmt.Sprintf("%s: %v", f.Rel, err))
	}
	return kept, failedNow, problems
}

func unionStrings(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range append(append([]string(nil), a...), b...) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// deleteSource removes the source files that still match the journal (a
// file changed since the copy is kept and reported once in SourceKept), then
// the directories left empty. It returns real deletion errors.
func (st *runState) deleteSource(j *journal) (errs, kept []string) {
	dirs := map[string]bool{}
	targetKept := map[string]bool{}
	for _, r := range j.TargetKept {
		targetKept[r] = true
	}
	for _, f := range j.Files {
		p := filepath.Join(j.Source, filepath.FromSlash(f.Rel))
		for d := filepath.Dir(f.Rel); d != "." && d != "/" && d != ""; d = filepath.Dir(d) {
			dirs[d] = true
		}
		if targetKept[f.Rel] || !exists(p) {
			continue // target not proven good: never delete (already reported)
		}
		if checkFile(p, f) != nil {
			kept = append(kept, f.Rel)
			continue
		}
		err := st.step("delete:" + f.Rel)
		if err == nil {
			st.mustOwn()
			err = os.Remove(p)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Sprintf("%s: %v", p, err))
		}
	}
	ordered := make([]string, 0, len(dirs))
	for d := range dirs {
		ordered = append(ordered, d)
	}
	sort.Slice(ordered, func(a, b int) bool { return len(ordered[a]) > len(ordered[b]) })
	for _, d := range ordered {
		p := filepath.Join(j.Source, filepath.FromSlash(d))
		if isEmptyDir(p) {
			st.mustOwn()
			if err := os.Remove(p); err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", p, err))
			}
		}
	}
	if len(kept) > 0 && len(errs) == 0 {
		st.res.CleanupErrors = append(st.res.CleanupErrors,
			fmt.Sprintf("taşımadan sonra değişmiş eski dosyalar silinmedi (%s): %s", j.Source, strings.Join(kept, ", ")))
	}
	return errs, kept
}

// removeLeftovers deletes the aside copies and unreferenced staging
// directories (they may hold secrets) once the migration is long done.
func (st *runState) removeLeftovers(j *journal) {
	for _, m := range j.Moves {
		if m.Aside != "" && exists(filepath.Join(st.target, m.Aside)) {
			st.mustOwn()
			_ = os.RemoveAll(filepath.Join(st.target, m.Aside))
			_ = st.step("leftover:" + m.Aside)
		}
	}
	entries, err := os.ReadDir(st.target)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		switch {
		case strings.HasPrefix(name, stagingPrefix), strings.HasPrefix(name, rolledBackPrefix), strings.Contains(name, asideInfix):
			st.mustOwn()
			_ = os.RemoveAll(filepath.Join(st.target, name))
			_ = st.step("leftover:" + name)
		case strings.Contains(name, ".tmp-") && !e.IsDir():
			// Temp files of interrupted atomic writes, older than a day.
			if fi, err := e.Info(); err == nil && now().Sub(fi.ModTime()) > 24*time.Hour {
				st.mustOwn()
				_ = os.Remove(filepath.Join(st.target, name))
				_ = st.step("leftover:" + name)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Journal I/O.

func readJournal(target string) (*journal, error) {
	b, err := os.ReadFile(filepath.Join(target, JournalFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var j journal
	if err := json.Unmarshal(b, &j); err != nil {
		return nil, err
	}
	switch j.Phase {
	case PhaseCommitting, PhaseCommitted, PhaseVerified, PhaseDone:
	default:
		return nil, fmt.Errorf("bilinmeyen aşama %q", j.Phase)
	}
	if j.Staging == "" || strings.ContainsAny(j.Staging, `/\`) || j.Staging == "." || j.Staging == ".." {
		return nil, fmt.Errorf("geçersiz geçici klasör adı %q", j.Staging)
	}
	if j.Version < 2 && j.Phase == PhaseVerified {
		// v1 may have accepted a target by its mtime: verify again under the
		// single rule before deleting anything; previous acceptances are void.
		j.Phase = PhaseCommitted
	}
	return &j, nil
}

func writeJournal(target string, j *journal) error {
	j.Version = journalVersion
	b, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	return writeFileDurable(filepath.Join(target, JournalFile), b, 0o600)
}

func journalRels(j *journal) []string {
	out := make([]string, 0, len(j.Files))
	for _, f := range j.Files {
		out = append(out, f.Rel)
	}
	return out
}

// checkFile compares p with the recorded size and SHA-256.
func checkFile(p string, f journalFile) error {
	fh, err := os.Open(p)
	if err != nil {
		return err
	}
	defer fh.Close()
	h := sha256.New()
	n, err := io.Copy(h, fh)
	if err != nil {
		return err
	}
	if n != f.Size || hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
		return fmt.Errorf("boyut %d/%d veya SHA-256 farklı", n, f.Size)
	}
	return nil
}

// syncTree fsyncs every directory below root (POSIX; no-op on Windows).
func syncTree(root string) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			syncDir(p)
		}
		return nil
	})
}

// ---------------------------------------------------------------------------
// Lock.

type heldLock struct {
	target string
	path   string
	token  string
	stop   chan struct{}
	done   chan struct{}
	lost   atomic.Bool
	once   sync.Once
}

// Lock scheme
//
//   - .migration.lock holds a unique owner token. It is created only with
//     O_EXCL (CREATE_NEW on Windows), so at most one process creates it.
//   - Every other change of the lock file (heartbeat mtime update, stale
//     takeover, release) happens while holding the short-lived guard
//     .migration.lock.takeover, itself created with O_EXCL, and re-checks the
//     lock under the guard: a takeover removes the lock only if it is STILL
//     stale under the guard (no heartbeat can happen meanwhile, heartbeats
//     need the guard), the heartbeat touches it and release removes it only
//     if it still carries the owner's token. So two takers can never both act
//     on one stale observation, and nobody removes or touches a lock it does
//     not own, on POSIX and on Windows alike (both only rely on exclusive
//     create and on the guard).
//   - The guard is held for a few file operations. A guard older than
//     guardStaleAfter (left by a process killed inside that window) is
//     removed: renamed to a unique name, then verified to be the same guard
//     instance that was observed stale (else restored with a no-clobber
//     link). guard.release removes the guard only if it still carries the
//     owner's token.
//   - Residual (not atomic): if a process is killed inside the guard AND two
//     others break the stale guard at the same moment AND the restore link
//     loses a race, two processes may be inside the guard at once. Even then
//     a fresh lock can only be removed if it was re-observed stale; a holder
//     that loses its lock this way notices it (mustOwn) before its next
//     change and goes back to waiting. The worst case is "a holder waits
//     again", never "two holders change data".
//   - While an instance waits for the lock (up to lockWaitMax) the app shows
//     no window yet (NewApp has not returned); documented, kept.
var (
	guardStaleAfter = 5 * time.Second
	guardWait       = time.Second
	// hookLock is called with "stale-observed" after a stale lock was seen
	// and before the takeover is attempted (tests force interleavings).
	hookLock func(event string)
)

const guardFile = lockFile + ".takeover"

func newToken() string {
	nonce := make([]byte, 12)
	_, _ = rand.Read(nonce)
	return fmt.Sprintf("pid=%d nonce=%s\n", os.Getpid(), hex.EncodeToString(nonce))
}

// acquireLock takes the target's migration lock, waiting while another live
// instance holds it until deadline. A lock whose heartbeat is older than
// lockStaleAfter is taken over under the guard.
func acquireLock(target string, deadline time.Time) (*heldLock, error) {
	p := filepath.Join(target, lockFile)
	token := newToken()
	var permSince time.Time
	for {
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			_, wErr := f.WriteString(token)
			_ = f.Sync()
			_ = f.Close()
			l := &heldLock{target: target, path: p, token: token, stop: make(chan struct{}), done: make(chan struct{})}
			if wErr != nil {
				l.removeIfOwned()
				return nil, fmt.Errorf("kilit dosyası yazılamadı: %w", wErr)
			}
			go l.heartbeat()
			return l, nil
		}
		switch {
		case errors.Is(err, fs.ErrExist):
			permSince = time.Time{}
		case errors.Is(err, fs.ErrPermission):
			// Windows: a just-deleted lock can be "delete pending" for a
			// moment while another process still has it open.
			if permSince.IsZero() {
				permSince = now()
			} else if now().Sub(permSince) > 2*time.Second {
				return nil, fmt.Errorf("kilit dosyası oluşturulamadı: %w", err)
			}
		default:
			return nil, fmt.Errorf("kilit dosyası oluşturulamadı: %w", err)
		}
		if fi, sErr := os.Stat(p); sErr == nil && ageOf(fi) > lockStaleAfter {
			if hookLock != nil {
				hookLock("stale-observed")
			}
			if g := tryGuard(target); g != nil {
				removed := false
				if fi2, err := os.Stat(p); err == nil && ageOf(fi2) > lockStaleAfter {
					removed = os.Remove(p) == nil
				}
				g.release()
				if removed {
					continue // the path is free: try to create at once
				}
			}
		}
		if now().After(deadline) {
			return nil, ErrBusy
		}
		time.Sleep(lockPoll)
	}
}

type guard struct{ path, token string }

// tryGuard takes the guard once (no waiting); nil when it is busy.
func tryGuard(target string) *guard {
	gp := filepath.Join(target, guardFile)
	token := newToken()
	f, err := os.OpenFile(gp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		_, wErr := f.WriteString(token)
		_ = f.Close()
		g := &guard{path: gp, token: token}
		if wErr != nil {
			g.release()
			return nil
		}
		return g
	}
	if errors.Is(err, fs.ErrExist) {
		breakStaleGuard(gp)
	}
	return nil
}

// acquireGuard waits up to guardWait for the guard.
func acquireGuard(target string) *guard {
	until := now().Add(guardWait)
	for {
		if g := tryGuard(target); g != nil {
			return g
		}
		if now().After(until) {
			return nil
		}
		time.Sleep(time.Millisecond)
	}
}

// release removes the guard if it is still this instance's.
func (g *guard) release() {
	if b, err := os.ReadFile(g.path); err == nil && string(b) == g.token {
		_ = os.Remove(g.path)
	}
}

// breakStaleGuard removes a guard left by a killed process.
func breakStaleGuard(gp string) {
	fi, err := os.Stat(gp)
	if err != nil || ageOf(fi) <= guardStaleAfter {
		return
	}
	seen, err := os.ReadFile(gp)
	if err != nil {
		return
	}
	tmp := gp + ".stale-" + strings.TrimSpace(strings.ReplaceAll(newToken(), " ", "-"))
	if os.Rename(gp, tmp) != nil {
		return
	}
	if got, err := os.ReadFile(tmp); err == nil && string(got) != string(seen) {
		_ = os.Link(tmp, gp) // a fresh guard was grabbed: put it back (no clobber)
	}
	_ = os.Remove(tmp)
}

func (l *heldLock) heartbeat() {
	defer close(l.done)
	t := time.NewTicker(lockHeartbeat)
	defer t.Stop()
	for {
		select {
		case <-l.stop:
			return
		case <-t.C:
			g := acquireGuard(l.target)
			if g == nil {
				continue // try again on the next beat
			}
			if l.owned() {
				n := now()
				_ = os.Chtimes(l.path, n, n)
			} else {
				l.lost.Store(true)
			}
			g.release()
			if l.lost.Load() {
				return
			}
		}
	}
}

// owned reports whether the lock file still carries this instance's token.
// A read failing for another reason than "not found" (e.g. a Windows sharing
// violation while another process briefly opens it) is retried a few times
// before the lock is considered lost.
func (l *heldLock) owned() bool {
	for i := 0; ; i++ {
		b, err := os.ReadFile(l.path)
		if err == nil {
			return string(b) == l.token
		}
		if errors.Is(err, fs.ErrNotExist) || i >= 4 {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// ageOf is |now - mtime|: a lock or guard with a future mtime (clock moved
// back) must still go stale.
func ageOf(fi os.FileInfo) time.Duration {
	d := now().Sub(fi.ModTime())
	if d < 0 {
		d = -d
	}
	return d
}

// ensureOwned fails when the lock was taken over.
func (l *heldLock) ensureOwned() error {
	if l == nil {
		return nil
	}
	if l.lost.Load() || !l.owned() {
		l.lost.Store(true)
		return errLockLost
	}
	return nil
}

// removeIfOwned removes the lock under the guard, only if it still carries
// this instance's token.
func (l *heldLock) removeIfOwned() {
	g := acquireGuard(l.target)
	if g == nil {
		return // leave it; it goes stale and is taken over
	}
	if l.owned() {
		_ = os.Remove(l.path)
	}
	g.release()
}

// release stops the heartbeat and removes the lock file if it is still ours
// (unless crashed: a killed process leaves its lock behind, which then goes
// stale).
func (l *heldLock) release(crashed bool) {
	l.once.Do(func() {
		close(l.stop)
		<-l.done
		if !crashed {
			l.removeIfOwned()
		}
	})
}

// ---------------------------------------------------------------------------
// Small helpers.

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func hasAnyRegular(dir string, names []string) bool {
	for _, n := range names {
		if fi, err := os.Stat(filepath.Join(dir, n)); err == nil && fi.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func isEmptyDir(p string) bool {
	fi, err := os.Lstat(p)
	if err != nil || !fi.IsDir() {
		return false
	}
	entries, err := os.ReadDir(p)
	return err == nil && len(entries) == 0
}

// sameDir reports whether a and b name the same directory.
func sameDir(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb || (runtime.GOOS == "windows" && strings.EqualFold(ca, cb)) {
		return true
	}
	fa, errA := os.Stat(ca)
	fb, errB := os.Stat(cb)
	return errA == nil && errB == nil && os.SameFile(fa, fb)
}

func parentDir(p string) string { return filepath.Dir(p) }

// writeFileDurable writes data atomically (temp file, fsync, rename that
// replaces the old file and is flushed: write-through on Windows, directory
// fsync elsewhere).
func writeFileDurable(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, wErr := tmp.Write(data)
	cErr := tmp.Chmod(perm)
	if runtime.GOOS == "windows" {
		cErr = nil // mode bits are meaningless there
	}
	sErr := fsync(tmp)
	clErr := tmp.Close()
	if err := errors.Join(wErr, cErr, sErr, clErr); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := crashPoint("durable:" + filepath.Base(path)); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := replaceDurable(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

// MarkPending records, without migrating or deleting anything, that a source
// still holds data to migrate (used when the migration must be skipped, e.g.
// in an elevated process): whatever this session writes into the target,
// the next normal start migrates. It returns the source, or "" when nothing
// is pending (target already committed or no source has data).
func MarkPending(opts Options) string {
	if opts.Target == "" || exists(filepath.Join(opts.Target, MarkerFile)) || exists(filepath.Join(opts.Target, JournalFile)) {
		return ""
	}
	st := &runState{target: opts.Target, opts: opts, res: &Result{}}
	pending := exists(filepath.Join(opts.Target, PendingFile))
	if !pending && hasAnyRegular(opts.Target, triggerItems) {
		return ""
	}
	src := st.findSource()
	if src == "" {
		return ""
	}
	st.res.Source = src
	if !pending {
		st.writePending(nil)
	}
	return src
}

// NeedsMigration reports, without changing anything, whether a start would
// still have to move data into the target: an interrupted commit (journal
// "committing"), a pending marker with a source holding data, or an empty
// target with a source holding data. Finishing phases (marker, verification,
// deleting the old copy) do not count: they never change the target's data.
func NeedsMigration(opts Options) bool {
	t := opts.Target
	if t == "" {
		return false
	}
	j, err := readJournal(t)
	if err != nil {
		return true
	}
	if j != nil {
		return j.Phase == PhaseCommitting
	}
	if exists(filepath.Join(t, MarkerFile)) {
		return false
	}
	st := &runState{target: t, opts: opts, res: &Result{}}
	if !exists(filepath.Join(t, PendingFile)) && hasAnyRegular(t, triggerItems) {
		return false
	}
	return st.findSource() != ""
}

// syncEnabled turns the fsync calls off in tests that sweep thousands of
// simulated crashes (fsync cannot be observed there anyway; the durable
// paths are exercised with it on by the other tests).
var syncEnabled = true

func fsync(f *os.File) error {
	if !syncEnabled {
		return nil
	}
	return f.Sync()
}

// shelved lists the aside entries of j that exist in the target.
func shelved(target string, j *journal) []string {
	var out []string
	for _, m := range j.Moves {
		if m.Aside != "" && exists(filepath.Join(target, m.Aside)) {
			out = append(out, filepath.Join(target, m.Aside))
		}
	}
	return out
}
