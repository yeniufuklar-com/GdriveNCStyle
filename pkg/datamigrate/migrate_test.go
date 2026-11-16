package datamigrate

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/appdir"

	_ "modernc.org/sqlite"
)

// TestMain pins the application data directory to a temp dir like every
// other package, although this package only works on the directories it is
// given.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "gdt_datamigrate_test_*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "TestMain:", err)
		os.Exit(2)
	}
	restore := appdir.Override(dir)
	code := m.Run()
	restore()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// legacyData is a typical v2.7.0 data set kept next to the program.
var legacyData = map[string]string{
	"config.json":             `{"selected_language":"en","concurrent_workers":7}`,
	"accounts.json":           `[{"id":"acc_a","email":"a@example.com","is_default":true,"token_path":"tokens/token_acc_a.json"}]`,
	"credentials.json":        `{"installed":{"client_id":"x"}}`,
	"tokens/token_acc_a.json": `{"refresh_token":"ra"}`,
	"tokens/token_acc_b.json": `{"refresh_token":"rb"}`,
	".master_key":             strings.Repeat("k", 32),
	"remote_profiles.json":    `[{"id":"p1","password":"enc:abc"}]`,
	"favorites.json":          `[{"path":"/x"}]`,
	"known_hosts.json":        `{"h":"key"}`,
	"queue.db":                "sqlite-main",
	"queue.db-wal":            "sqlite-wal",
	"queue.db-shm":            "sqlite-shm",
	"logs/app_2026-11-01.log": "old log",
	"lang/lang_tr.json":       `{"a":"b"}`,
	"GDriveTools.exe":         "MZ",
	"unrelated-user-file.txt": "keep me",
}

// notMigrated stay in the source (program files, logs, unrelated files).
var notMigrated = map[string]bool{
	"logs/app_2026-11-01.log": true,
	"lang/lang_tr.json":       true,
	"GDriveTools.exe":         true,
	"unrelated-user-file.txt": true,
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func assertTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || string(got) != content {
			t.Errorf("%s/%s: got %q (%v), want %q", root, rel, got, err, content)
		}
	}
}

func assertAbsent(t *testing.T, root string, names ...string) {
	t.Helper()
	for _, n := range names {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(n))); err == nil {
			t.Errorf("%s/%s should not exist", root, n)
		}
	}
}

func globTarget(t *testing.T, target, pattern string) []string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(target, pattern))
	return m
}

// assertNoLeftovers: no staging, no lock, no aside copies.
func assertNoLeftovers(t *testing.T, target string) {
	t.Helper()
	entries, _ := os.ReadDir(target)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), stagingPrefix) || strings.HasPrefix(e.Name(), lockFile) {
			t.Errorf("leftover in target: %s", e.Name())
		}
	}
}

func migrated() map[string]string {
	out := map[string]string{}
	for k, v := range legacyData {
		if !notMigrated[k] {
			out[k] = v
		}
	}
	return out
}

func journalPhase(t *testing.T, target string) string {
	t.Helper()
	j, err := readJournal(target)
	if err != nil {
		t.Fatalf("journal: %v", err)
	}
	if j == nil {
		return ""
	}
	return j.Phase
}

// setup returns a populated exe dir (source) and an empty target.
func setup(t *testing.T) (source, target string) {
	t.Helper()
	source = filepath.Join(t.TempDir(), "Program Files", "GDriveTools")
	target = filepath.Join(t.TempDir(), "AppData", "Local", "GDriveTools")
	writeTree(t, source, legacyData)
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	return source, target
}

// fastLocks shortens the lock timings so a crashed run's lock goes stale
// quickly; hooks are reset afterwards.
func fastLocks(t *testing.T) {
	t.Helper()
	hb, stale, wait, poll := lockHeartbeat, lockStaleAfter, lockWaitMax, lockPoll
	// The stale timeout stays far above the heartbeat so that scheduling
	// delays under -race and CPU contention never make a live lock stale.
	lockHeartbeat, lockStaleAfter, lockWaitMax, lockPoll = 10*time.Millisecond, 300*time.Millisecond, 30*time.Second, 5*time.Millisecond
	t.Cleanup(func() {
		lockHeartbeat, lockStaleAfter, lockWaitMax, lockPoll = hb, stale, wait, poll
		hookStep, hookAfterCopy, hookLock = nil, nil, nil
	})
}

// noFsync disables fsync for crash sweeps (thousands of runs).
func noFsync(t *testing.T) {
	t.Helper()
	syncEnabled = false
	t.Cleanup(func() { syncEnabled = true })
}

// ageLock makes a lock left by a simulated crash stale at once (as if the
// stale timeout had passed) so a restart does not have to wait.
func ageLock(t *testing.T, target string) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(filepath.Join(target, lockFile), old, old)
}

func run(target, source string, more ...string) Result {
	return Run(Options{Target: target, Sources: append([]string{source}, more...)})
}

func TestRun_FullSuccess(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	var steps []string
	hookStep = func(s string) error { steps = append(steps, s); return nil }
	r := run(target, source)
	if r.Status != StatusMigrated || r.Err != nil || r.Source != source || r.Phase != PhaseDone {
		t.Fatalf("result %+v", r)
	}
	if len(r.CleanupErrors) != 0 {
		t.Fatalf("cleanup errors: %v", r.CleanupErrors)
	}
	want := migrated()
	if len(r.Files) != len(want) {
		t.Fatalf("migrated %d files %v, want %d", len(r.Files), r.Files, len(want))
	}
	assertTree(t, target, want)
	if _, err := os.Stat(filepath.Join(target, MarkerFile)); err != nil {
		t.Fatalf("marker missing: %v", err)
	}
	assertAbsent(t, target, "logs", "lang", "GDriveTools.exe", PendingFile)
	assertNoLeftovers(t, target)
	if runtime.GOOS != "windows" {
		for rel := range want {
			fi, err := os.Stat(filepath.Join(target, filepath.FromSlash(rel)))
			if err == nil && fi.Mode().Perm() != 0o600 {
				t.Errorf("%s: mode %v, want 0600", rel, fi.Mode().Perm())
			}
		}
	}
	for rel := range want {
		assertAbsent(t, source, rel)
	}
	assertAbsent(t, source, "tokens")
	for rel := range notMigrated {
		assertTree(t, source, map[string]string{rel: legacyData[rel]})
	}
	// Order: copy/verify, journal, renames (config.json last, accounts.json
	// right before it), committed, marker, verification, deletion.
	idx := func(s string) int {
		for i, x := range steps {
			if x == s {
				return i
			}
		}
		t.Fatalf("step %s missing in %v", s, steps)
		return -1
	}
	order := []string{"staged", "journal:committing", "renamed:accounts.json", "renamed:config.json", "journal:committed", "marker", "pending-removed", "synced", "journal:verified", "delete:config.json", "journal:done"}
	for i := 1; i < len(order); i++ {
		if idx(order[i-1]) >= idx(order[i]) {
			t.Fatalf("%s must come before %s: %v", order[i-1], order[i], steps)
		}
	}
	for _, s := range steps {
		if strings.HasPrefix(s, "renamed:") && idx(s) > idx("renamed:accounts.json") && s != "renamed:config.json" {
			t.Fatalf("%s renamed after accounts.json", s)
		}
	}
}

// stepID is one occurrence of a named step (names repeat, e.g. the journal
// is written several times).
type stepID struct {
	name string
	n    int // 1-based occurrence
}

func (s stepID) String() string { return fmt.Sprintf("%s#%d", s.name, s.n) }

func toIDs(names []string) []stepID {
	seen := map[string]int{}
	out := make([]stepID, 0, len(names))
	for _, n := range names {
		seen[n]++
		out = append(out, stepID{n, seen[n]})
	}
	return out
}

// crashScenario prepares the target before the migration.
type crashScenario struct {
	name    string
	session map[string]string // pre-existing target files that must survive (aside)
}

var crashScenarios = []crashScenario{
	{name: "clean"},
	{name: "preexisting", session: map[string]string{
		PendingFile:             "pending",
		"config.json":           `{"session":true}`,
		"tokens/token_new.json": `{"refresh_token":"session"}`,
		"queue.db-wal":          "foreign-wal",
	}},
}

// crashEnv drives one sweep case: hook crashes at the given occurrence of a
// step in the given run (0 = first run, 1 = first recovery run), records the
// steps of every run and whether the target was ever verified.
type crashEnv struct {
	t        *testing.T
	sc       crashScenario
	source   string
	target   string
	verified bool
}

func newCrashEnv(t *testing.T, sc crashScenario) *crashEnv {
	source, target := setup(t)
	writeTree(t, target, sc.session)
	return &crashEnv{t: t, sc: sc, source: source, target: target}
}

// runOnce runs Run with a crash at crashAt (zero value = no crash) and
// returns the result and the recorded steps.
func (e *crashEnv) runOnce(crashAt stepID) (Result, []string) {
	var steps []string
	seen := map[string]int{}
	hookStep = func(s string) error {
		steps = append(steps, s)
		seen[s]++
		if s == "journal:"+PhaseVerified {
			e.verified = true
		}
		if crashAt.name != "" && s == crashAt.name && seen[s] == crashAt.n {
			return errSimulatedCrash
		}
		return nil
	}
	r := run(e.target, e.source)
	hookStep = nil
	ageLock(e.t, e.target) // a killed process's lock goes stale
	return r, steps
}

// checkNoLoss: every migrated file and every pre-existing session file is
// intact somewhere; before the target was verified the source is intact.
func (e *crashEnv) checkNoLoss(where string) {
	t := e.t
	t.Helper()
	if !e.verified {
		assertTree(t, e.source, legacyData)
	}
	contents := map[string]bool{}
	for _, root := range []string{e.source, e.target} {
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if b, rErr := os.ReadFile(p); rErr == nil {
					contents[string(b)] = true
				}
			}
			return nil
		})
	}
	for rel, c := range migrated() {
		if !contents[c] {
			t.Fatalf("%s lost after %s", rel, where)
		}
	}
	for rel, c := range e.sc.session {
		if rel != PendingFile && !contents[c] {
			t.Fatalf("pre-existing %s lost after %s", rel, where)
		}
	}
}

// finishAndCheck restarts until done and checks the final state.
func (e *crashEnv) finishAndCheck(where string) {
	t := e.t
	t.Helper()
	var last Result
	for i := 0; i < 4 && (i == 0 || journalPhase(t, e.target) != PhaseDone); i++ {
		last, _ = e.runOnce(stepID{})
		if last.Status == StatusFailed {
			t.Fatalf("restart %d after %s: %+v", i, where, last)
		}
	}
	if journalPhase(t, e.target) != PhaseDone {
		t.Fatalf("not done after %s: %+v", where, last)
	}
	assertTree(t, e.target, migrated())
	if _, err := os.Stat(filepath.Join(e.target, MarkerFile)); err != nil {
		t.Fatalf("marker missing after %s", where)
	}
	assertAbsent(t, e.target, PendingFile, lockFile, guardFile)
	for rel := range migrated() {
		assertAbsent(t, e.source, rel)
	}
	e.verified = true
	e.checkNoLoss(where)
	// Migrated data is never shelved: asides only hold pre-existing files.
	for _, a := range globTarget(t, e.target, "*"+asideInfix+"*") {
		if e.sc.session == nil {
			t.Fatalf("migrated data shelved after %s: %s", where, a)
		}
	}
}

// Every step of the protocol is killed in turn, with a clean target and with
// pre-existing target data (pending marker, session config/token, foreign
// WAL). Then every recovery run is killed again at its own steps (one level
// deep; all of them with GDT_CRASH_SWEEP=full, else a deterministic sample of
// at least six per first crash point). The starts after that must end with
// all data in the target, nothing lost at any point, and the source intact
// until the target was verified.
func TestRun_CrashAtEveryStep(t *testing.T) {
	fastLocks(t)
	noFsync(t)
	full := os.Getenv("GDT_CRASH_SWEEP") == "full"
	for _, sc := range crashScenarios {
		t.Run(sc.name, func(t *testing.T) {
			_, steps := newCrashEnv(t, sc).runOnce(stepID{})
			if len(steps) < 20 {
				t.Fatalf("too few steps recorded: %v", steps)
			}
			for k, first := range toIDs(steps) {
				t.Run(fmt.Sprintf("%02d_%s", k, first), func(t *testing.T) {
					e := newCrashEnv(t, sc)
					r, _ := e.runOnce(first)
					if !errors.Is(r.Err, errSimulatedCrash) {
						t.Fatalf("crash not simulated: %+v", r)
					}
					e.checkNoLoss("crash at " + first.String())
					e.finishAndCheck("crash at " + first.String())

					// The recovery run's own steps from this crash point.
					probe := newCrashEnv(t, sc)
					probe.runOnce(first)
					_, rec := probe.runOnce(stepID{})
					ids := toIDs(rec)
					stride := 1
					if !full && len(ids) > 6 {
						stride = len(ids) / 6
					}
					for m := 0; m < len(ids); m += stride {
						second := ids[m]
						where := fmt.Sprintf("crash at %s, then at %s during recovery", first, second)
						e2 := newCrashEnv(t, sc)
						e2.runOnce(first)
						if r, _ := e2.runOnce(second); !errors.Is(r.Err, errSimulatedCrash) {
							t.Fatalf("%s: second crash not simulated: %+v", where, r)
						}
						e2.checkNoLoss(where)
						e2.finishAndCheck(where)
					}
				})
			}
		})
	}
}

// Crashes while undoing an interrupted commit (rollback) at each undo step:
// nothing is lost and the next start completes the migration; the undone
// copy is kept aside, never deleted.
func TestRun_CrashDuringRollback(t *testing.T) {
	fastLocks(t)
	noFsync(t)
	prepare := func(t *testing.T) *crashEnv {
		e := newCrashEnv(t, crashScenarios[1])
		e.runOnce(stepID{"renamed:accounts.json", 1})
		j, err := readJournal(e.target)
		if err != nil || j == nil || j.Phase != PhaseCommitting {
			t.Fatalf("journal after crash: %+v %v", j, err)
		}
		// Make roll-forward impossible: a staged file no longer verifies.
		if err := os.WriteFile(filepath.Join(e.target, j.Staging, "config.json"), []byte("garbage"), 0o600); err != nil {
			t.Fatal(err)
		}
		return e
	}
	_, steps := prepare(t).runOnce(stepID{})
	var undo []stepID
	for _, id := range toIDs(steps) {
		if strings.HasPrefix(id.name, "undo:") || strings.HasPrefix(id.name, "restore:") {
			undo = append(undo, id)
		}
	}
	if len(undo) < 3 {
		t.Fatalf("too few undo steps: %v", steps)
	}
	for _, id := range undo {
		t.Run(id.String(), func(t *testing.T) {
			e := prepare(t)
			if r, _ := e.runOnce(id); !errors.Is(r.Err, errSimulatedCrash) {
				t.Fatalf("crash not simulated: %+v", r)
			}
			e.checkNoLoss("crash during rollback at " + id.String())
			e.finishAndCheck("crash during rollback at " + id.String())
		})
	}
}

// A crash between accounts.json and config.json with a staged file that no
// longer verifies is rolled back; the migration then starts over.
func TestRun_InterruptedCommitRollsBackWhenStagingCorrupt(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	hookStep = func(s string) error {
		if s == "renamed:accounts.json" {
			return errSimulatedCrash
		}
		return nil
	}
	run(target, source)
	hookStep = nil
	ageLock(t, target)
	j, err := readJournal(target)
	if err != nil || j == nil || j.Phase != PhaseCommitting {
		t.Fatalf("journal after crash: %+v %v", j, err)
	}
	if err := os.WriteFile(filepath.Join(target, j.Staging, "config.json"), []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := run(target, source)
	if !r.RolledBack || r.Status != StatusMigrated {
		t.Fatalf("result %+v", r)
	}
	assertTree(t, target, migrated())
}

func TestRun_RenameFailureRollsBack(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	hookStep = func(s string) error {
		if s == "renamed:accounts.json" {
			return errors.New("simulated rename failure")
		}
		return nil
	}
	r := run(target, source)
	if r.Status != StatusFailed {
		t.Fatalf("result %+v", r)
	}
	for rel := range migrated() {
		assertAbsent(t, target, rel)
	}
	assertAbsent(t, target, "tokens", JournalFile, MarkerFile)
	assertTree(t, source, legacyData)
	if _, err := os.Stat(filepath.Join(target, PendingFile)); err != nil {
		t.Fatal("pending missing after failure")
	}
	assertNoLeftovers(t, target)
	hookStep = nil
	if r := run(target, source); r.Status != StatusMigrated {
		t.Fatalf("retry: %+v", r)
	}
	assertTree(t, target, migrated())
}

func TestRun_TargetAlreadyHasData(t *testing.T) {
	for _, name := range triggerItems {
		t.Run(name, func(t *testing.T) {
			source, target := setup(t)
			existing := map[string]string{name: `{"mine":true}`}
			writeTree(t, target, existing)
			r := run(target, source)
			if r.Status != StatusNotNeeded {
				t.Fatalf("result %+v", r)
			}
			assertTree(t, source, legacyData)
			assertTree(t, target, existing)
			assertAbsent(t, target, MarkerFile, "tokens", lockFile, PendingFile)
		})
	}
}

func TestRun_VerificationFailureKeepsSource(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	hookAfterCopy = func(rel, staged string) {
		if rel == "accounts.json" {
			f, err := os.OpenFile(staged, os.O_WRONLY|os.O_APPEND, 0)
			if err == nil {
				_, _ = f.WriteString("X")
				_ = f.Close()
			}
		}
	}
	r := run(target, source)
	if r.Status != StatusFailed || r.Err == nil || !strings.Contains(r.Err.Error(), "doğrulama") {
		t.Fatalf("result %+v", r)
	}
	assertTree(t, source, legacyData)
	for rel := range migrated() {
		assertAbsent(t, target, rel)
	}
	assertNoLeftovers(t, target)
}

func TestRun_VerificationCatchesSameSizeCorruption(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	hookAfterCopy = func(rel, staged string) {
		if rel == ".master_key" {
			_ = os.WriteFile(staged, []byte(strings.Repeat("z", 32)), 0o600)
		}
	}
	if r := run(target, source); r.Status != StatusFailed {
		t.Fatalf("result %+v", r)
	}
	assertTree(t, source, legacyData)
}

// The marker cannot be written: the journal says "committed", so the next
// start finishes instead of migrating again over the session's newer data.
func TestRun_MarkerWriteFailureDoesNotRemigrate(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	hookStep = func(s string) error {
		if s == "marker" {
			return errors.New("disk full")
		}
		return nil
	}
	r := run(target, source)
	hookStep = nil
	if r.Status != StatusMigrated || len(r.CleanupErrors) == 0 || r.Phase != PhaseCommitted {
		t.Fatalf("result %+v", r)
	}
	assertTree(t, source, legacyData)
	assertTree(t, target, migrated())
	// The session changes its settings.
	newer := `{"selected_language":"tr","session":true}`
	cfg := filepath.Join(target, "config.json")
	if err := os.WriteFile(cfg, []byte(newer), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Second)
	_ = os.Chtimes(cfg, future, future)

	r = run(target, source)
	if r.Status != StatusAlreadyDone || r.Phase != PhaseDone {
		t.Fatalf("second start: %+v", r)
	}
	assertTree(t, target, map[string]string{"config.json": newer})
	if _, err := os.Stat(filepath.Join(target, MarkerFile)); err != nil {
		t.Fatal("marker not written by the second start")
	}
	assertAbsent(t, target, PendingFile)
	if a := globTarget(t, target, "*"+asideInfix+"*"); len(a) != 0 {
		t.Fatalf("session data shelved: %v", a)
	}
	// Single deletion rule: the rewritten config.json no longer matches the
	// journal, so its old copy is kept (told once); everything else goes.
	assertTree(t, source, map[string]string{"config.json": legacyData["config.json"]})
	if !r.NotifyCleanup {
		t.Fatal("kept copy not reported")
	}
	for rel := range migrated() {
		if rel != "config.json" {
			assertAbsent(t, source, rel)
		}
	}
}

// commitThenStop commits a migration and kills the run right after the
// pending marker was removed (target committed, not yet verified), so the
// next start is a LATER run that verifies.
func commitThenStop(t *testing.T) (source, target string) {
	t.Helper()
	source, target = setup(t)
	hookStep = func(s string) error {
		if s == "pending-removed" {
			return errSimulatedCrash
		}
		return nil
	}
	run(target, source)
	hookStep = nil
	ageLock(t, target)
	return source, target
}

func readJ(t *testing.T, target string) *journal {
	t.Helper()
	j, err := readJournal(target)
	if err != nil || j == nil {
		t.Fatalf("journal: %+v %v", j, err)
	}
	return j
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Source deletion rule: a source file is deleted only if its target copy
// matches the journal (a), or in a later run differs with an mtime strictly
// after the commit (b). Missing or older-but-different targets keep their
// source copy (TargetKept), the user is told once, and it is never retried.
func TestRun_SourceDeletionRule(t *testing.T) {
	fastLocks(t)
	old := time.Now().Add(-time.Hour)

	t.Run("reviewer repro: zero-filled accounts.json with old mtime", func(t *testing.T) {
		source, target := commitThenStop(t)
		acc := filepath.Join(target, "accounts.json")
		if err := os.WriteFile(acc, make([]byte, 12), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(acc, old, old)
		r := run(target, source)
		if !r.NotifyCleanup || r.Phase != PhaseDone {
			t.Fatalf("first later run: %+v", r)
		}
		assertTree(t, source, map[string]string{"accounts.json": legacyData["accounts.json"]})
		j := readJ(t, target)
		if !containsStr(j.TargetKept, "accounts.json") || !j.Notified {
			t.Fatalf("journal: %+v", j)
		}
		r = run(target, source)
		if r.NotifyCleanup {
			t.Fatalf("notified twice: %+v", r)
		}
		assertTree(t, source, map[string]string{"accounts.json": legacyData["accounts.json"]})
		// Every other source file (target proven good) was deleted.
		assertAbsent(t, source, "config.json", "tokens")
	})
	t.Run("(a) target matches the journal", func(t *testing.T) {
		source, target := commitThenStop(t)
		if r := run(target, source); r.Phase != PhaseDone || len(r.CleanupErrors) != 0 {
			t.Fatalf("%+v", r)
		}
		for rel := range migrated() {
			assertAbsent(t, source, rel)
		}
	})
	t.Run("former (b): target changed after the commit with a newer mtime is KEPT", func(t *testing.T) {
		source, target := commitThenStop(t)
		cfg := filepath.Join(target, "config.json")
		_ = os.WriteFile(cfg, []byte(`{"changed":true}`), 0o600)
		future := time.Now().Add(time.Hour)
		_ = os.Chtimes(cfg, future, future)
		r := run(target, source)
		if r.Phase != PhaseDone || !r.NotifyCleanup {
			t.Fatalf("%+v", r)
		}
		assertTree(t, source, map[string]string{"config.json": legacyData["config.json"]})
		if !containsStr(readJ(t, target).TargetKept, "config.json") {
			t.Fatal("not in TargetKept")
		}
	})
	t.Run("reviewer repro: clock stepped back before the commit", func(t *testing.T) {
		source, target := setup(t)
		// The clock steps back one hour between copy and commit. The offset
		// is atomic: the lock heartbeat goroutine reads the clock too.
		realNow := now
		var skew atomic.Int64
		now = func() time.Time { return realNow().Add(time.Duration(skew.Load())) }
		t.Cleanup(func() { now = realNow })
		hookStep = func(s string) error {
			switch s {
			case "staged":
				skew.Store(int64(-time.Hour))
			case "pending-removed":
				return errSimulatedCrash
			}
			return nil
		}
		run(target, source)
		hookStep = nil
		skew.Store(0)
		ageLock(t, target)
		// Zero-fill accounts.json but keep its (real, later-than-commit) mtime.
		acc := filepath.Join(target, "accounts.json")
		fi, err := os.Stat(acc)
		if err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(acc, make([]byte, 12), 0o600)
		_ = os.Chtimes(acc, fi.ModTime(), fi.ModTime())
		if !fi.ModTime().After(readJ(t, target).CommittedAt) {
			t.Fatal("test setup: the mtime must look later than the commit")
		}
		r := run(target, source)
		if r.Phase != PhaseDone || !r.NotifyCleanup {
			t.Fatalf("%+v", r)
		}
		assertTree(t, source, map[string]string{"accounts.json": legacyData["accounts.json"]})
		if !containsStr(readJ(t, target).TargetKept, "accounts.json") {
			t.Fatal("not in TargetKept")
		}
	})
	t.Run("VerifyFailed cannot be recorded: nothing deleted, stays committed", func(t *testing.T) {
		source, target := setup(t)
		hookStep = func(s string) error {
			switch s {
			case "synced":
				_ = os.WriteFile(filepath.Join(target, "accounts.json"), []byte("[]"), 0o600)
			case "verify-failed-recorded":
				return errors.New("disk full")
			}
			return nil
		}
		r := run(target, source)
		hookStep = nil
		if r.Phase != PhaseCommitted || !r.NotifyCleanup || len(r.CleanupErrors) == 0 {
			t.Fatalf("%+v", r)
		}
		assertTree(t, source, legacyData)
		// The next start verifies again and still keeps the bad file's source.
		ageLock(t, target)
		r = run(target, source)
		if r.Phase != PhaseDone {
			t.Fatalf("next start: %+v", r)
		}
		assertTree(t, source, map[string]string{"accounts.json": legacyData["accounts.json"]})
		assertAbsent(t, source, "config.json")
	})
	t.Run("missing target (e.g. token removed by the app) keeps the source copy", func(t *testing.T) {
		source, target := commitThenStop(t)
		_ = os.Remove(filepath.Join(target, "tokens", "token_acc_b.json"))
		r := run(target, source)
		if r.Phase != PhaseDone || !r.NotifyCleanup {
			t.Fatalf("%+v", r)
		}
		assertTree(t, source, map[string]string{"tokens/token_acc_b.json": legacyData["tokens/token_acc_b.json"]})
		assertAbsent(t, source, "tokens/token_acc_a.json", "config.json")
		if !containsStr(readJ(t, target).TargetKept, "tokens/token_acc_b.json") {
			t.Fatal("not recorded")
		}
	})
	t.Run("missing queue.db is kept, missing WAL/SHM accepted", func(t *testing.T) {
		source, target := commitThenStop(t)
		for _, n := range queueUnit {
			_ = os.Remove(filepath.Join(target, n))
		}
		r := run(target, source)
		j := readJ(t, target)
		if r.Phase != PhaseDone || !containsStr(j.TargetKept, "queue.db") || containsStr(j.TargetKept, "queue.db-wal") || containsStr(j.TargetKept, "queue.db-shm") {
			t.Fatalf("%+v / %+v", r, j)
		}
		assertTree(t, source, map[string]string{"queue.db": "sqlite-main"})
		assertAbsent(t, source, "queue.db-wal", "queue.db-shm")
	})
	t.Run("same-run failure is persisted and never accepted later", func(t *testing.T) {
		source, target := setup(t)
		hookStep = func(s string) error {
			switch s {
			case "synced":
				_ = os.WriteFile(filepath.Join(target, "accounts.json"), []byte("[]"), 0o600)
			case "verify-failed-recorded":
				return errSimulatedCrash
			}
			return nil
		}
		run(target, source)
		hookStep = nil
		ageLock(t, target)
		j := readJ(t, target)
		if !containsStr(j.VerifyFailed, "accounts.json") || j.Phase != PhaseCommitted {
			t.Fatalf("not persisted: %+v", j)
		}
		// Make it look like a later app change (new mtime): still refused.
		future := time.Now().Add(time.Second)
		_ = os.Chtimes(filepath.Join(target, "accounts.json"), future, future)
		r := run(target, source)
		if r.Phase != PhaseDone || !r.NotifyCleanup {
			t.Fatalf("%+v", r)
		}
		assertTree(t, source, map[string]string{"accounts.json": legacyData["accounts.json"]})
	})
	t.Run("same run mismatch", func(t *testing.T) {
		source, target := setup(t)
		hookStep = func(s string) error {
			if s == "synced" {
				_ = os.WriteFile(filepath.Join(target, "accounts.json"), []byte("[]"), 0o600)
			}
			return nil
		}
		r := run(target, source)
		hookStep = nil
		if r.Status != StatusMigrated || !r.NotifyCleanup || r.Phase != PhaseDone {
			t.Fatalf("result %+v", r)
		}
		j := readJ(t, target)
		if !containsStr(j.VerifyFailed, "accounts.json") || !containsStr(j.TargetKept, "accounts.json") {
			t.Fatalf("%+v", j)
		}
		assertTree(t, source, map[string]string{"accounts.json": legacyData["accounts.json"]})
		assertAbsent(t, source, "config.json")
	})
}

// A failed deletion keeps the journal at "verified"; a later start retries.
func TestRun_DeleteFailureRetriedLater(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	hookStep = func(s string) error {
		if s == "delete:tokens/token_acc_a.json" {
			return errors.New("access denied")
		}
		return nil
	}
	r := run(target, source)
	hookStep = nil
	if r.Status != StatusMigrated || len(r.CleanupErrors) == 0 || r.Phase != PhaseVerified {
		t.Fatalf("result %+v", r)
	}
	assertTree(t, source, map[string]string{"tokens/token_acc_a.json": legacyData["tokens/token_acc_a.json"]})
	r = run(target, source)
	if r.Status != StatusAlreadyDone || r.Phase != PhaseDone || r.NotifyCleanup {
		t.Fatalf("retry: %+v", r)
	}
	assertAbsent(t, source, "tokens")
}

// A source file changed after the copy (e.g. an old version ran) is not
// deleted.
func TestRun_SourceChangedAfterCopyIsKept(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	hookStep = func(s string) error {
		if s == "synced" {
			_ = os.WriteFile(filepath.Join(source, "favorites.json"), []byte(`[{"path":"/new"}]`), 0o644)
		}
		return nil
	}
	r := run(target, source)
	if r.Status != StatusMigrated || r.Phase != PhaseDone || len(r.CleanupErrors) == 0 {
		t.Fatalf("result %+v", r)
	}
	assertTree(t, source, map[string]string{"favorites.json": `[{"path":"/new"}]`})
	assertAbsent(t, source, "config.json")
}

// queue.db* is one unit: a foreign WAL in the target never stays beside the
// migrated database.
func TestRun_QueueUnitMovesForeignWALAside(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	_ = os.Remove(filepath.Join(source, "queue.db-wal"))
	_ = os.Remove(filepath.Join(source, "queue.db-shm"))
	writeTree(t, target, map[string]string{"queue.db-wal": "foreign-wal", "queue.db-shm": "foreign-shm"})
	r := run(target, source)
	if r.Status != StatusMigrated {
		t.Fatalf("result %+v", r)
	}
	assertTree(t, target, map[string]string{"queue.db": "sqlite-main"})
	assertAbsent(t, target, "queue.db-wal", "queue.db-shm")
	if a := globTarget(t, target, "queue.db-wal"+asideInfix+"*"); len(a) != 1 {
		t.Fatalf("foreign WAL not kept aside: %v", a)
	}
}

// queue.db is copied together with its WAL before anything opens it: rows
// that exist only in the WAL survive the move.
func TestRun_QueueDBWithWAL(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	for _, n := range queueUnit {
		_ = os.Remove(filepath.Join(source, n))
	}
	scratch := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(scratch, "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	for _, q := range []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA wal_autocheckpoint=0",
		"CREATE TABLE jobs(id INTEGER PRIMARY KEY, name TEXT)",
		"INSERT INTO jobs(name) VALUES ('a'),('b'),('c')",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	walSize := 0
	for _, n := range queueUnit {
		b, err := os.ReadFile(filepath.Join(scratch, n))
		if err != nil {
			t.Fatalf("snapshot %s: %v", n, err)
		}
		if n == "queue.db-wal" {
			walSize = len(b)
		}
		if err := os.WriteFile(filepath.Join(source, n), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()
	if walSize == 0 {
		t.Fatal("test setup: WAL is empty")
	}
	if r := run(target, source); r.Status != StatusMigrated {
		t.Fatalf("result %+v", r)
	}
	tdb, err := sql.Open("sqlite", filepath.Join(target, "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer tdb.Close()
	var n int
	if err := tdb.QueryRow("SELECT COUNT(*) FROM jobs").Scan(&n); err != nil || n != 3 {
		t.Fatalf("rows in migrated queue.db: %d (%v), want 3", n, err)
	}
}

func TestRun_MasterKeyTravelsWithRemoteProfiles(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	hookStep = func(s string) error {
		if s == "copied:.master_key" {
			return errors.New("unreadable key")
		}
		return nil
	}
	if r := run(target, source); r.Status != StatusFailed {
		t.Fatalf("result %+v", r)
	}
	assertAbsent(t, target, "remote_profiles.json", ".master_key")
	hookStep = nil
	if r := run(target, source); r.Status != StatusMigrated {
		t.Fatalf("result %+v", r)
	}
	assertTree(t, target, map[string]string{".master_key": legacyData[".master_key"], "remote_profiles.json": legacyData["remote_profiles.json"]})
}

func TestRun_SourceNotDeletableIsTolerated(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("POSIX permissions only")
	}
	fastLocks(t)
	source, target := setup(t)
	if err := os.Chmod(source, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(source, 0o755) })
	r := run(target, source)
	if r.Status != StatusMigrated || r.Err != nil || len(r.CleanupErrors) == 0 || !r.NotifyCleanup {
		t.Fatalf("result %+v", r)
	}
	assertTree(t, target, migrated())
	// Later starts retry quietly (log only) and do nothing else.
	if r := run(target, source); r.Status != StatusAlreadyDone || r.NotifyCleanup || r.Phase != PhaseVerified {
		t.Fatalf("second run: %+v", r)
	}
}

func TestRun_VirtualStoreSource(t *testing.T) {
	fastLocks(t)
	exeDir := filepath.Join(t.TempDir(), "Program Files", "GDriveTools")
	writeTree(t, exeDir, map[string]string{"GDriveTools.exe": "MZ", "lang/lang_tr.json": "{}"})
	local := t.TempDir()
	vs := appdir.VirtualStoreDir(local, exeDir)
	writeTree(t, vs, migrated())
	target := filepath.Join(local, appdir.AppDirName)
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	r := run(target, exeDir, vs)
	if r.Status != StatusMigrated || r.Source != vs {
		t.Fatalf("result %+v", r)
	}
	assertTree(t, target, migrated())
	assertTree(t, exeDir, map[string]string{"GDriveTools.exe": "MZ"})
}

func TestRun_SourceOrder(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	vs := t.TempDir()
	writeTree(t, vs, map[string]string{"config.json": `{"from":"virtualstore"}`})
	if r := run(target, source, vs); r.Status != StatusMigrated || r.Source != source {
		t.Fatalf("result %+v", r)
	}
	assertTree(t, vs, map[string]string{"config.json": `{"from":"virtualstore"}`})
}

func TestRun_Idempotent(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	if r := run(target, source); r.Status != StatusMigrated {
		t.Fatalf("first: %+v", r)
	}
	writeTree(t, source, map[string]string{"config.json": `{"old":"again"}`})
	if r := run(target, source); r.Status != StatusAlreadyDone {
		t.Fatalf("second: %+v", r)
	}
	_ = os.Remove(filepath.Join(target, "config.json"))
	_ = os.Remove(filepath.Join(target, "accounts.json"))
	writeTree(t, target, map[string]string{PendingFile: "stale"})
	if r := run(target, source); r.Status != StatusAlreadyDone {
		t.Fatalf("third: %+v", r)
	}
	assertTree(t, source, map[string]string{"config.json": `{"old":"again"}`})
	assertAbsent(t, target, "config.json", PendingFile)
}

func TestRun_SameDirIsSkipped(t *testing.T) {
	fastLocks(t)
	target := t.TempDir()
	data := map[string]string{"config.json": "{}", "tokens/token_x.json": "t", "favorites.json": "[]"}
	writeTree(t, target, data)
	writeTree(t, target, map[string]string{PendingFile: "x"})
	link := filepath.Join(t.TempDir(), "link")
	sources := []string{target, target + string(filepath.Separator) + ".", filepath.Join(target, "..", filepath.Base(target))}
	if err := os.Symlink(target, link); err == nil {
		sources = append(sources, link)
	}
	r := Run(Options{Target: target, Sources: sources})
	if r.Status != StatusNotNeeded {
		t.Fatalf("result %+v", r)
	}
	assertTree(t, target, data)
	assertAbsent(t, target, MarkerFile, lockFile, JournalFile)
}

// After a failed attempt the app may have created config.json in the
// target; the retry still migrates and keeps the session's files aside
// until the retention period has passed.
func TestRun_PendingRetryOverSessionDataAndLeftoverRetention(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	hookStep = func(s string) error {
		if s == "staged" {
			return errors.New("disk error")
		}
		return nil
	}
	if r := run(target, source); r.Status != StatusFailed {
		t.Fatalf("result %+v", r)
	}
	hookStep = nil
	writeTree(t, target, map[string]string{"config.json": `{"session":true}`, "tokens/token_new.json": "new"})

	r := run(target, source)
	if r.Status != StatusMigrated || r.Phase != PhaseDone {
		t.Fatalf("retry: %+v", r)
	}
	assertTree(t, target, migrated())
	asides := globTarget(t, target, "config.json"+asideInfix+"*")
	if len(asides) != 1 {
		t.Fatalf("session config.json not kept aside: %v", asides)
	}
	if !containsStr(r.Shelved, asides[0]) {
		t.Fatalf("shelved entries not reported: %v", r.Shelved)
	}
	if tok := globTarget(t, target, "tokens"+asideInfix+"*/token_new.json"); len(tok) != 1 {
		t.Fatalf("session token not kept aside: %v", tok)
	}
	// Before the retention period: kept.
	if r := run(target, source); r.Phase != PhaseDone {
		t.Fatalf("early run: %+v", r)
	}
	if len(globTarget(t, target, "*"+asideInfix+"*")) == 0 {
		t.Fatal("asides removed before the retention period")
	}
	// After it: removed, together with the journal; the marker stays.
	old := leftoverRetention
	leftoverRetention = 0
	t.Cleanup(func() { leftoverRetention = old })
	if r := run(target, source); r.Status != StatusAlreadyDone || r.Phase != "" {
		t.Fatalf("retention run: %+v", r)
	}
	if a := globTarget(t, target, "*"+asideInfix+"*"); len(a) != 0 {
		t.Fatalf("asides left: %v", a)
	}
	assertAbsent(t, target, JournalFile)
	assertTree(t, target, migrated())
}

func TestRun_NoSourceClearsPending(t *testing.T) {
	fastLocks(t)
	target := t.TempDir()
	writeTree(t, target, map[string]string{PendingFile: "x"})
	empty := t.TempDir()
	if r := Run(Options{Target: target, Sources: []string{empty, filepath.Join(empty, "missing")}}); r.Status != StatusNotNeeded {
		t.Fatalf("result %+v", r)
	}
	assertAbsent(t, target, PendingFile)
}

func TestRun_CorruptJournalTouchesNothing(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	writeTree(t, target, map[string]string{JournalFile: "{not json"})
	r := run(target, source)
	if r.Status != StatusFailed || r.Err == nil {
		t.Fatalf("result %+v", r)
	}
	assertTree(t, source, legacyData)
	assertAbsent(t, target, "config.json", MarkerFile)
}

// --- Lock -----------------------------------------------------------------

func TestLock_StaleLockIsTakenOver(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	lock := filepath.Join(target, lockFile)
	writeTree(t, target, map[string]string{lockFile: "pid=1 nonce=dead\n"})
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(lock, old, old)
	if r := run(target, source); r.Status != StatusMigrated {
		t.Fatalf("result %+v", r)
	}
	assertNoLeftovers(t, target)
}

// A live holder (fresh heartbeat) is waited for; on timeout the run fails
// WITH a pending marker and touches nothing.
func TestLock_BusyTimeoutWritesPending(t *testing.T) {
	fastLocks(t)
	lockWaitMax = 150 * time.Millisecond
	source, target := setup(t)
	lock := filepath.Join(target, lockFile)
	writeTree(t, target, map[string]string{lockFile: "pid=1 nonce=alive\n"})
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { // a live holder's heartbeat
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
				n := time.Now()
				_ = os.Chtimes(lock, n, n)
			}
		}
	}()
	r := run(target, source)
	close(stop)
	wg.Wait()
	if r.Status != StatusFailed || !errors.Is(r.Err, ErrBusy) {
		t.Fatalf("result %+v", r)
	}
	if _, err := os.Stat(filepath.Join(target, PendingFile)); err != nil {
		t.Fatal("no pending marker after contention")
	}
	assertTree(t, source, legacyData)
	assertTree(t, target, map[string]string{lockFile: "pid=1 nonce=alive\n"})
}

// Two instances start at once: exactly one migrates, the other waits and
// then sees the finished migration; nothing is shelved or lost. The
// migration is slowed so the waiter must rely on the heartbeat.
func TestLock_ConcurrentRunsOneMigrates(t *testing.T) {
	for _, stale := range []bool{false, true} {
		t.Run(fmt.Sprintf("stale_lock_%v", stale), func(t *testing.T) {
			fastLocks(t)
			source, target := setup(t)
			if stale {
				writeTree(t, target, map[string]string{lockFile: "pid=1 nonce=dead\n"})
				old := time.Now().Add(-time.Hour)
				_ = os.Chtimes(filepath.Join(target, lockFile), old, old)
			}
			// Longer than lockStaleAfter: only the heartbeat keeps the lock.
			hookStep = func(s string) error {
				if s == "staged" {
					time.Sleep(4 * lockStaleAfter)
				}
				return nil
			}
			var wg sync.WaitGroup
			results := make([]Result, 3)
			for i := range results {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					results[i] = run(target, source)
				}(i)
			}
			wg.Wait()
			nMigrated := 0
			for _, r := range results {
				switch r.Status {
				case StatusMigrated:
					nMigrated++
				case StatusAlreadyDone:
				default:
					t.Fatalf("unexpected result %+v", r)
				}
			}
			if nMigrated != 1 {
				t.Fatalf("%d runs migrated, want 1: %+v", nMigrated, results)
			}
			assertTree(t, target, migrated())
			if a := globTarget(t, target, "*"+asideInfix+"*"); len(a) != 0 {
				t.Fatalf("data shelved by a concurrent run: %v", a)
			}
			assertNoLeftovers(t, target)
			if journalPhase(t, target) != PhaseDone {
				t.Fatal("not done")
			}
		})
	}
}

// A holder whose lock was taken over (it stalled too long) stops before the
// commit, removes only its own staging copy, waits for the new holder and
// then sees the finished migration: it never fails and never starts empty.
func TestLock_LostLockBeforeCommitWaitsAndSeesDone(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	var fired atomic.Bool
	var other Result
	hookStep = func(s string) error {
		if s != "staged" || !fired.CompareAndSwap(false, true) {
			return nil
		}
		func() {
			// Simulate the takeover: the stalled holder's lock is gone and
			// another instance migrates completely in the meantime.
			_ = os.Remove(filepath.Join(target, lockFile))
			done := make(chan struct{})
			go func() {
				defer close(done)
				other = run(target, source)
			}()
			<-done
		}()
		return nil
	}
	r := run(target, source)
	if r.Status != StatusAlreadyDone || r.Err != nil {
		t.Fatalf("stalled instance: %+v", r)
	}
	if other.Status != StatusMigrated {
		t.Fatalf("other instance: %+v", other)
	}
	assertTree(t, target, migrated())
	if a := globTarget(t, target, "*"+asideInfix+"*"); len(a) != 0 {
		t.Fatalf("data shelved: %v", a)
	}
	if st := globTarget(t, target, stagingPrefix+"*"); len(st) != 0 {
		t.Fatalf("abandoned staging copy left: %v", st)
	}
	assertNoLeftovers(t, target)
	assertAbsent(t, target, guardFile, PendingFile)
}

// Two instances observe the SAME stale lock and only then try to take it
// over (forced interleaving). Exactly one may take it; the other must not
// remove the fresh lock, must wait, and then sees the finished migration.
func TestLock_ForcedStaleTakeoverInterleaving(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	writeTree(t, target, map[string]string{lockFile: "pid=1 nonce=dead\n"})
	ageLock(t, target)

	var mu sync.Mutex
	arrived := 0
	both := make(chan struct{})
	hookLock = func(event string) {
		if event != "stale-observed" {
			return
		}
		mu.Lock()
		arrived++
		n := arrived
		mu.Unlock()
		if n == 2 {
			close(both)
		}
		if n <= 2 {
			select { // both act on the same stale observation
			case <-both:
			case <-time.After(5 * time.Second):
			}
		}
	}
	// The holder works longer than the stale timeout: only its heartbeat
	// keeps the lock.
	hookStep = func(s string) error {
		if s == "staged" {
			time.Sleep(2 * lockStaleAfter)
		}
		return nil
	}
	var wg sync.WaitGroup
	results := make([]Result, 2)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = run(target, source)
		}(i)
	}
	wg.Wait()
	mu.Lock()
	if arrived < 2 {
		t.Fatalf("interleaving not forced: %d stale observations", arrived)
	}
	mu.Unlock()
	statuses := map[Status]int{}
	for _, r := range results {
		statuses[r.Status]++
	}
	if statuses[StatusMigrated] != 1 || statuses[StatusAlreadyDone] != 1 {
		t.Fatalf("want one migrated and one already-done: %+v", results)
	}
	assertTree(t, target, migrated())
	assertNoLeftovers(t, target)
	assertAbsent(t, target, guardFile)
}

// A guard left by a process killed inside the guarded window is broken
// after guardStaleAfter; a fresh guard is never broken.
func TestLock_StaleGuardIsBroken(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	writeTree(t, target, map[string]string{lockFile: "pid=1 nonce=dead\n", guardFile: "pid=1 nonce=guard\n"})
	ageLock(t, target)
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(filepath.Join(target, guardFile), old, old)
	if r := run(target, source); r.Status != StatusMigrated {
		t.Fatalf("result %+v", r)
	}
	assertAbsent(t, target, guardFile, lockFile)

	dir := t.TempDir()
	writeTree(t, dir, map[string]string{guardFile: "fresh"})
	breakStaleGuard(filepath.Join(dir, guardFile))
	assertTree(t, dir, map[string]string{guardFile: "fresh"})
}

func TestStatusString(t *testing.T) {
	for s, want := range map[Status]string{StatusNotApplicable: "not-applicable", StatusNotNeeded: "not-needed",
		StatusAlreadyDone: "already-done", StatusMigrated: "migrated", StatusFailed: "failed", Status(99): "unknown"} {
		if s.String() != want {
			t.Errorf("%d: %q", s, s.String())
		}
	}
}

// The journal is valid JSON with sizes and hashes.
func TestJournal_Contents(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	run(target, source)
	b, err := os.ReadFile(filepath.Join(target, JournalFile))
	if err != nil {
		t.Fatal(err)
	}
	var j journal
	if err := json.Unmarshal(b, &j); err != nil {
		t.Fatal(err)
	}
	if j.Phase != PhaseDone || j.Source != source || len(j.Files) != len(migrated()) {
		t.Fatalf("journal %+v", j)
	}
	for _, f := range j.Files {
		if len(f.SHA256) != 64 || f.Size != int64(len(legacyData[f.Rel])) {
			t.Fatalf("journal file %+v", f)
		}
	}
}

func TestNeedsMigration(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	opts := Options{Target: target, Sources: []string{source}}
	if !NeedsMigration(opts) {
		t.Fatal("empty target with a source must need a migration")
	}
	hookStep = func(s string) error {
		if s == "renamed:accounts.json" {
			return errSimulatedCrash
		}
		return nil
	}
	run(target, source)
	hookStep = nil
	ageLock(t, target)
	if !NeedsMigration(opts) {
		t.Fatal("journal{committing} must need a migration")
	}
	if r := run(target, source); r.Status != StatusMigrated {
		t.Fatalf("%+v", r)
	}
	if NeedsMigration(opts) {
		t.Fatal("finished migration must not need one")
	}
	// Finishing phases (here: deleting the old copy failed) do not count.
	source2, target2 := setup(t)
	hookStep = func(s string) error {
		if s == "delete:config.json" {
			return errors.New("denied")
		}
		return nil
	}
	if r := run(target2, source2); r.Phase != PhaseVerified {
		t.Fatalf("%+v", r)
	}
	hookStep = nil
	if NeedsMigration(Options{Target: target2, Sources: []string{source2}}) {
		t.Fatal("a pending source deletion must not count as a needed migration")
	}
	// Target with its own data and no pending marker: nothing to do.
	source3, target3 := setup(t)
	writeTree(t, target3, map[string]string{"config.json": "{}"})
	if NeedsMigration(Options{Target: target3, Sources: []string{source3}}) {
		t.Fatal("target with data")
	}
	writeTree(t, target3, map[string]string{PendingFile: "x"})
	if !NeedsMigration(Options{Target: target3, Sources: []string{source3}}) {
		t.Fatal("pending with a source")
	}
}

// Leftover temp files of interrupted atomic writes are removed with the
// other leftovers once they are older than a day.
func TestRun_LeftoverTempFilesRemoved(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	if r := run(target, source); r.Status != StatusMigrated {
		t.Fatalf("%+v", r)
	}
	writeTree(t, target, map[string]string{".migration-journal.tmp-123": "x", "config.json.tmp-9": "y", ".migration-rolled-back-1": "z"})
	old := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(filepath.Join(target, ".migration-journal.tmp-123"), old, old)
	r := leftoverRetention
	leftoverRetention = 0
	t.Cleanup(func() { leftoverRetention = r })
	run(target, source)
	assertAbsent(t, target, ".migration-journal.tmp-123", ".migration-rolled-back-1")
	assertTree(t, target, map[string]string{"config.json.tmp-9": "y"}) // younger than a day
}

// A session that ran on a half-committed target (e.g. after a rollback that
// could not complete) changed a committed file. The next recovery cannot
// roll forward; it rolls back and KEEPS the undone items (with the
// session's change) in a rolled-back folder, warns, and migrates again.
func TestRun_RecoveryRollbackKeepsSessionData(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	hookStep = func(s string) error {
		if s == "renamed:accounts.json" {
			return errSimulatedCrash
		}
		return nil
	}
	run(target, source)
	hookStep = nil
	ageLock(t, target)
	session := `{"refresh_token":"written-by-session"}`
	if err := os.WriteFile(filepath.Join(target, "tokens", "token_acc_a.json"), []byte(session), 0o600); err != nil {
		t.Fatal(err)
	}
	r := run(target, source)
	if !r.RolledBack || r.Status != StatusMigrated || !r.NotifyCleanup || len(r.CleanupErrors) == 0 {
		t.Fatalf("%+v", r)
	}
	assertTree(t, target, migrated())
	kept := globTarget(t, target, rolledBackPrefix+"*/tokens/token_acc_a.json")
	if len(kept) != 1 {
		t.Fatalf("session data not kept: %v", kept)
	}
	assertTree(t, filepath.Dir(kept[0]), map[string]string{"token_acc_a.json": session})
}

// snapshotTree lists every path under root with its content (lock and guard
// files excluded).
func snapshotTree(root string) map[string]string {
	out := map[string]string{}
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || p == root {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		if strings.HasPrefix(rel, lockFile) {
			return nil
		}
		v := "<dir>"
		if !d.IsDir() {
			b, _ := os.ReadFile(p)
			v = string(b)
		}
		out[rel] = v
		return nil
	})
	return out
}

func assertSameTree(t *testing.T, what string, a, b map[string]string) {
	t.Helper()
	if a == nil || b == nil {
		t.Fatalf("%s: snapshot missing (steal %v, abort %v)", what, a != nil, b != nil)
	}
	for k, v := range a {
		if b[k] != v {
			t.Errorf("%s: %s changed after the lock was lost", what, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			t.Errorf("%s: %s appeared after the lock was lost", what, k)
		}
	}
}

// The lock is lost in the middle of a rollback (undoMoves): the attempt
// makes no further change, then waits and finishes correctly.
func TestLock_LostMidUndoMakesNoFurtherChange(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	hookStep = func(s string) error {
		if s == "renamed:accounts.json" {
			return errSimulatedCrash
		}
		return nil
	}
	run(target, source)
	ageLock(t, target)
	j := readJ(t, target)
	_ = os.WriteFile(filepath.Join(target, j.Staging, "config.json"), []byte("garbage"), 0o600)

	var atSteal, atAbort, srcSteal, srcAbort map[string]string
	var stolen atomic.Bool
	hookStep = func(s string) error {
		if strings.HasPrefix(s, "undo:") && stolen.CompareAndSwap(false, true) {
			_ = os.WriteFile(filepath.Join(target, lockFile), []byte("pid=9 nonce=thief\n"), 0o600)
			atSteal, srcSteal = snapshotTree(target), snapshotTree(source)
		}
		return nil
	}
	hookLock = func(event string) {
		if event == "attempt-lost" && atAbort == nil {
			atAbort, srcAbort = snapshotTree(target), snapshotTree(source)
		}
	}
	r := run(target, source)
	if !stolen.Load() {
		t.Fatal("undo step never reached")
	}
	assertSameTree(t, "target", atSteal, atAbort)
	assertSameTree(t, "source", srcSteal, srcAbort)
	if r.Status == StatusFailed {
		t.Fatalf("after waiting: %+v", r)
	}
	hookStep, hookLock = nil, nil
	ageLock(t, target)
	run(target, source)
	assertTree(t, target, migrated())
}

// The lock is lost while old leftovers are removed: no further removal.
func TestLock_LostMidLeftoversMakesNoFurtherChange(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	if r := run(target, source); r.Status != StatusMigrated {
		t.Fatalf("%+v", r)
	}
	writeTree(t, target, map[string]string{
		".migration-rolled-back-1/a": "1", ".migration-rolled-back-2/b": "2", "x" + asideInfix + "1": "3",
	})
	ret := leftoverRetention
	leftoverRetention = 0
	t.Cleanup(func() { leftoverRetention = ret })
	var stolen atomic.Bool
	var atSteal, atAbort map[string]string
	hookStep = func(s string) error {
		if strings.HasPrefix(s, "leftover:") && stolen.CompareAndSwap(false, true) {
			_ = os.WriteFile(filepath.Join(target, lockFile), []byte("pid=9 nonce=thief\n"), 0o600)
			atSteal = snapshotTree(target)
		}
		return nil
	}
	hookLock = func(event string) {
		if event == "attempt-lost" && atAbort == nil {
			atAbort = snapshotTree(target)
		}
	}
	run(target, source)
	if !stolen.Load() {
		t.Fatal("leftover step never reached")
	}
	assertSameTree(t, "target", atSteal, atAbort)
}

// A v1 journal in phase "verified" may have accepted a target by its mtime:
// it is re-verified under the single rule before anything is deleted.
func TestJournal_V1VerifiedIsReverified(t *testing.T) {
	fastLocks(t)
	source, target := commitThenStop(t)
	j := readJ(t, target)
	j.Phase = PhaseVerified
	b, _ := json.Marshal(j)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	m["version"] = 1
	b, _ = json.Marshal(m)
	if err := os.WriteFile(filepath.Join(target, JournalFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
	// A corrupted target with a "later" mtime, as v1 would have accepted.
	acc := filepath.Join(target, "accounts.json")
	_ = os.WriteFile(acc, make([]byte, 12), 0o600)
	future := time.Now().Add(time.Hour)
	_ = os.Chtimes(acc, future, future)
	r := run(target, source)
	if r.Phase != PhaseDone || !r.NotifyCleanup {
		t.Fatalf("%+v", r)
	}
	assertTree(t, source, map[string]string{"accounts.json": legacyData["accounts.json"]})
	j = readJ(t, target)
	if j.Version != 2 || !containsStr(j.TargetKept, "accounts.json") {
		t.Fatalf("%+v", j)
	}
	assertAbsent(t, source, "config.json")
}

// Crash (or lock loss) after the rollback removed the journal but before the
// staging folder was renamed aside: the next start recovers normally.
func TestRun_CrashAfterRollbackJournalRemoved(t *testing.T) {
	fastLocks(t)
	for _, mode := range []string{"crash", "lock-lost"} {
		t.Run(mode, func(t *testing.T) {
			source, target := setup(t)
			hookStep = func(s string) error {
				if s == "renamed:accounts.json" {
					return errSimulatedCrash
				}
				return nil
			}
			run(target, source)
			ageLock(t, target)
			j := readJ(t, target)
			_ = os.WriteFile(filepath.Join(target, j.Staging, "config.json"), []byte("garbage"), 0o600)
			var fired atomic.Bool
			hookStep = func(s string) error {
				if s == "rollback-journal-removed" && fired.CompareAndSwap(false, true) {
					if mode == "crash" {
						return errSimulatedCrash
					}
					_ = os.WriteFile(filepath.Join(target, lockFile), []byte("pid=9 nonce=thief\n"), 0o600)
				}
				return nil
			}
			run(target, source)
			hookStep = nil
			ageLock(t, target)
			r := run(target, source)
			if r.Status == StatusFailed {
				t.Fatalf("stuck: %+v", r)
			}
			ageLock(t, target)
			run(target, source)
			assertTree(t, target, migrated())
			if journalPhase(t, target) != PhaseDone {
				t.Fatal("not done")
			}
		})
	}
}

// A journal still "committing" whose staging folder is already gone (an
// earlier rollback undid the items and renamed the folder away) is treated
// as already undone: asides are restored and the migration starts over.
func TestRun_MissingStagingMeansAlreadyUndone(t *testing.T) {
	fastLocks(t)
	source, target := setup(t)
	writeTree(t, target, map[string]string{PendingFile: "x", "favorites.json": "session-fav"})
	hookStep = func(s string) error {
		if s == "renamed:accounts.json" {
			return errSimulatedCrash
		}
		return nil
	}
	run(target, source)
	hookStep = nil
	ageLock(t, target)
	j := readJ(t, target)
	staging := filepath.Join(target, j.Staging)
	// Simulate the old-order rollback: items moved back into staging,
	// staging renamed away, journal still present.
	for _, m := range j.Moves {
		if m.Staged && exists(filepath.Join(target, m.Name)) && !exists(filepath.Join(staging, m.Name)) {
			if err := os.Rename(filepath.Join(target, m.Name), filepath.Join(staging, m.Name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Rename(staging, filepath.Join(target, rolledBackPrefix+"old")); err != nil {
		t.Fatal(err)
	}
	r := run(target, source)
	if r.Status != StatusMigrated || !r.RolledBack {
		t.Fatalf("%+v", r)
	}
	assertTree(t, target, migrated())
	// The session's favorites.json (moved aside by the first attempt) was
	// restored, then shelved again by the new commit: never lost.
	found := false
	for _, a := range globTarget(t, target, "favorites.json"+asideInfix+"*") {
		if b, _ := os.ReadFile(a); string(b) == "session-fav" {
			found = true
		}
	}
	if !found {
		t.Fatal("session favorites.json lost")
	}
}
