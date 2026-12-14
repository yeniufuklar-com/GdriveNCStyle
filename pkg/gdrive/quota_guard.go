package gdrive

// WP4 (docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md §4): Drive quota
// pre-flight, per-account daily upload counter and the in-job free space
// guard. Shared by the NCommander transfer engine and the upload tab.
//
// Google's numbers are deliberately NOT hard-coded (plan §9 lists them as
// unverified assumptions): the daily soft limit is a setting
// (daily_upload_soft_limit_gb, default 700, 0 = off), the counter uses a
// rolling 24 h window because Google's reset time is unknown, and a real
// dailyLimitExceeded answer is retried after DailyLimitRetryDelay.

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"google.golang.org/api/drive/v3"

	"gdrive_mirror_wails/pkg/i18n"
)

const (
	// UsageWindow is the rolling window of the daily upload counter.
	UsageWindow = 24 * time.Hour
	// UsageBucketSize is the granularity of the persisted counter. A bucket
	// counts while any part of it is inside the window (conservative).
	UsageBucketSize = 10 * time.Minute
	// DailyLimitRetryDelay is the suggested resume delay after Google itself
	// answered dailyLimitExceeded (its reset time is not documented).
	DailyLimitRetryDelay = 24 * time.Hour
	// DefaultDailyUploadSoftLimitGB is the default soft limit (GiB per 24 h).
	DefaultDailyUploadSoftLimitGB = 700
	// SpaceCheckEveryBytes: the free space is re-read after this many bytes
	// were written since the last read.
	SpaceCheckEveryBytes = int64(5) << 30
	// SpaceCheckMaxAge: a free space answer is reused for at most this long.
	SpaceCheckMaxAge = 60 * time.Second
	// preflightFullThreshold: with an unknown total, a Drive with less free
	// space than this is reported as full by the pre-flight.
	preflightFullThreshold = int64(1) << 20

	// ReasonDailySoftLimit / ReasonStoragePreflight are the ErrorInfo
	// reasons of the WP4 guard errors.
	ReasonDailySoftLimit   = "daily_soft_limit"
	ReasonStoragePreflight = "storage_preflight"
)

var (
	// ErrDailySoftLimit: the next file would push the account past the daily
	// soft limit. Classified as ClassDailyLimit (the job pauses).
	ErrDailySoftLimit = errors.New("günlük yükleme yumuşak limitine ulaşıldı")
	// ErrStorageWouldFill: the next file does not fit into the Drive's free
	// space. Classified as ClassStorageFull (the job stops before the Drive
	// rejects an upload).
	ErrStorageWouldFill = errors.New("Google Drive boş alanı bir sonraki dosya için yetersiz")
)

// DailySoftLimitError is the ErrDailySoftLimit returned by RunQuota.Before
// with the account's last-24h upload total and the configured limit, so the
// pause message can show them. errors.Is(err, ErrDailySoftLimit) holds.
type DailySoftLimitError struct {
	Used  int64
	Limit int64
}

func (e *DailySoftLimitError) Error() string {
	return fmt.Sprintf("%v (son 24 saat: %s, limit: %s)", ErrDailySoftLimit, formatBytes(e.Used), formatBytes(e.Limit))
}

func (e *DailySoftLimitError) Unwrap() error { return ErrDailySoftLimit }

// ---------------------------------------------------------------------------
// Daily upload counter
// ---------------------------------------------------------------------------

// UsageBucket is the uploaded byte count of one counter bucket.
type UsageBucket struct {
	Start time.Time
	Bytes int64
}

// UsageStore persists the counter (implemented by the NCommander queue.db).
type UsageStore interface {
	AddUploadUsage(account string, bucketStart time.Time, bytes int64) error
	LoadUploadUsage(account string, since time.Time) ([]UsageBucket, error)
}

// QuotaCheck is the answer of DailyUploadTracker.Check.
type QuotaCheck struct {
	OK       bool
	Used     int64     // bytes in the current window
	Limit    int64     // soft limit (0 = off)
	ResumeAt time.Time // when the refused amount would fit (zero when OK)
}

// DailyUploadTracker counts, per Google account, the bytes successfully
// uploaded or copied to Drive in a rolling 24 h window. All methods are safe
// for concurrent use and nil-safe (a nil tracker counts nothing, allows all).
type DailyUploadTracker struct {
	mu        sync.Mutex
	store     UsageStore
	now       func() time.Time
	softLimit int64
	resolve   func() string
	logf      func(level, msg string)
	accounts  map[string]map[int64]int64 // account -> bucket start (unix) -> bytes
}

// NewDailyUploadTracker returns a tracker persisting to store (nil = memory
// only) and reading time from now (nil = time.Now). The soft limit starts off.
func NewDailyUploadTracker(store UsageStore, now func() time.Time) *DailyUploadTracker {
	if now == nil {
		now = time.Now
	}
	return &DailyUploadTracker{store: store, now: now, accounts: map[string]map[int64]int64{}}
}

// SetStore attaches (or replaces) the persistent store; accounts are
// reloaded from it on next use, keeping what was counted in memory.
func (t *DailyUploadTracker) SetStore(store UsageStore) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.store = store
	t.accounts = map[string]map[int64]int64{}
}

// SetSoftLimitBytes sets the soft limit (<= 0: off).
func (t *DailyUploadTracker) SetSoftLimitBytes(n int64) {
	if t == nil {
		return
	}
	if n < 0 {
		n = 0
	}
	t.mu.Lock()
	t.softLimit = n
	t.mu.Unlock()
}

// SoftLimitBytes returns the soft limit (0 = off).
func (t *DailyUploadTracker) SoftLimitBytes() int64 {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.softLimit
}

// SetDefaultAccountResolver maps the empty account (the App's default Drive
// service, used by the upload tab and the default NCommander source) to the
// default account ID, so both engines feed the same counter.
func (t *DailyUploadTracker) SetDefaultAccountResolver(fn func() string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.resolve = fn
	t.mu.Unlock()
}

// SetLogger sets the logger used for store failures.
func (t *DailyUploadTracker) SetLogger(fn func(level, msg string)) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.logf = fn
	t.mu.Unlock()
}

// Now returns the tracker's current time.
func (t *DailyUploadTracker) Now() time.Time {
	if t == nil {
		return time.Now()
	}
	return t.now()
}

// key resolves the account key. It must be called WITHOUT t.mu held: the
// resolver may take other locks (App state).
func (t *DailyUploadTracker) key(account string) string {
	if account == "" {
		t.mu.Lock()
		fn := t.resolve
		t.mu.Unlock()
		if fn != nil {
			account = fn()
		}
	}
	if account == "" {
		account = "default"
	}
	return account
}

func (t *DailyUploadTracker) log(level, msg string) {
	if t.logf != nil {
		t.logf(level, msg)
	}
}

// bucketsLocked returns the in-memory buckets of key, loading them from the
// store on first use and dropping the ones that left the window.
func (t *DailyUploadTracker) bucketsLocked(key string, now time.Time) map[int64]int64 {
	b, ok := t.accounts[key]
	if !ok {
		b = map[int64]int64{}
		if t.store != nil {
			rows, err := t.store.LoadUploadUsage(key, now.Add(-UsageWindow-UsageBucketSize))
			if err != nil {
				t.log("WARNING", i18n.Tf("log_quota_guard_001", "Günlük yükleme sayacı okunamadı (%s): %v", key, err))
			}
			for _, r := range rows {
				b[r.Start.Unix()] += r.Bytes
			}
		}
		t.accounts[key] = b
	}
	cutoff := now.Add(-UsageWindow).Unix()
	for start := range b {
		if start+int64(UsageBucketSize/time.Second) <= cutoff {
			delete(b, start)
		}
	}
	return b
}

// Record adds n bytes written to Drive for account.
func (t *DailyUploadTracker) Record(account string, n int64) {
	if t == nil || n <= 0 {
		return
	}
	key := t.key(account)
	start := t.addLocal(key, n)
	t.persist(key, start, n)
}

// addLocal adds n bytes to the in-memory window of an already resolved key
// and returns the bucket start (for persist). No I/O except the one-time
// load of a key never seen before (see warm).
func (t *DailyUploadTracker) addLocal(key string, n int64) time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	start := now.Truncate(UsageBucketSize)
	t.bucketsLocked(key, now)[start.Unix()] += n
	return start
}

// persist writes a counted amount to the store (disk I/O; call without
// other locks held).
func (t *DailyUploadTracker) persist(key string, start time.Time, n int64) {
	t.mu.Lock()
	store := t.store
	t.mu.Unlock()
	if store == nil {
		return
	}
	if err := store.AddUploadUsage(key, start.UTC(), n); err != nil {
		t.mu.Lock()
		t.log("WARNING", i18n.Tf("log_quota_guard_002", "Günlük yükleme sayacı kaydedilemedi (%s): %v", key, err))
		t.mu.Unlock()
	}
}

// warm loads the window of key from the store if not loaded yet, so later
// calls under a caller's lock do no disk I/O.
func (t *DailyUploadTracker) warm(key string) {
	t.mu.Lock()
	t.bucketsLocked(key, t.now())
	t.mu.Unlock()
}

// Used returns the bytes counted for account in the current 24 h window.
func (t *DailyUploadTracker) Used(account string) int64 {
	if t == nil {
		return 0
	}
	key := t.key(account)
	t.mu.Lock()
	defer t.mu.Unlock()
	var sum int64
	for _, v := range t.bucketsLocked(key, t.now()) {
		sum += v
	}
	return sum
}

// Check reports whether next more bytes fit under the soft limit. An empty
// window always allows (a single file larger than the limit could never run
// otherwise).
func (t *DailyUploadTracker) Check(account string, next int64) QuotaCheck {
	if t == nil {
		return QuotaCheck{OK: true}
	}
	return t.checkKey(t.key(account), next)
}

// checkKey is Check for an already resolved key (no resolver call).
func (t *DailyUploadTracker) checkKey(key string, next int64) QuotaCheck {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	b := t.bucketsLocked(key, now)
	var used int64
	for _, v := range b {
		used += v
	}
	c := QuotaCheck{OK: true, Used: used, Limit: t.softLimit}
	if t.softLimit <= 0 || used == 0 || used+next <= t.softLimit {
		return c
	}
	c.OK = false
	c.ResumeAt = resumeTime(b, used, next, t.softLimit, now)
	return c
}

// ResumeAt returns the earliest time at which next more bytes fit under the
// soft limit (now when they already fit or the limit is off).
func (t *DailyUploadTracker) ResumeAt(account string, next int64) time.Time {
	if t == nil {
		return time.Now()
	}
	key := t.key(account)
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	b := t.bucketsLocked(key, now)
	var used int64
	for _, v := range b {
		used += v
	}
	if t.softLimit <= 0 || used == 0 || used+next <= t.softLimit {
		return now
	}
	return resumeTime(b, used, next, t.softLimit, now)
}

// resumeTime walks the buckets oldest first: when a bucket leaves the window
// its bytes stop counting.
func resumeTime(b map[int64]int64, used, next, limit int64, now time.Time) time.Time {
	starts := make([]int64, 0, len(b))
	for s := range b {
		starts = append(starts, s)
	}
	sort.Slice(starts, func(i, j int) bool { return starts[i] < starts[j] })
	remaining := used
	for _, s := range starts {
		remaining -= b[s]
		if remaining == 0 || remaining+next <= limit {
			return time.Unix(s, 0).UTC().Add(UsageBucketSize + UsageWindow)
		}
	}
	return now.Add(UsageWindow)
}

// ---------------------------------------------------------------------------
// Free space guard
// ---------------------------------------------------------------------------

// StorageQuotaFunc returns the Drive storage limit and usage in bytes
// (limit <= 0: unlimited).
type StorageQuotaFunc func(ctx context.Context) (limit, usage int64, err error)

// DriveStorageQuota reads about.storageQuota with srv.
func DriveStorageQuota(ctx context.Context, srv *drive.Service) (int64, int64, error) {
	if srv == nil {
		return 0, 0, errors.New("Google Drive servisi yok")
	}
	call := srv.About.Get().Fields("storageQuota(limit,usage)")
	if ctx != nil {
		call = call.Context(ctx)
	}
	about, err := call.Do()
	if err != nil {
		return 0, 0, err
	}
	if about.StorageQuota == nil {
		return 0, 0, nil
	}
	return about.StorageQuota.Limit, about.StorageQuota.Usage, nil
}

// FolderInSharedDrive reports whether folderID lives in a Shared Drive
// (files.get driveId). Files there do not count towards the user's My Drive
// storage quota, so the free space guard does not apply. "root"/"" is My
// Drive.
func FolderInSharedDrive(ctx context.Context, srv *drive.Service, folderID string) (bool, error) {
	if folderID == "" || folderID == "root" || folderID == SharedWithMeFolderID {
		return false, nil
	}
	if srv == nil {
		return false, errors.New("Google Drive servisi yok")
	}
	call := srv.Files.Get(folderID).Fields("id,driveId").SupportsAllDrives(true)
	if ctx != nil {
		call = call.Context(ctx)
	}
	f, err := call.Do()
	if err != nil {
		return false, err
	}
	return f.DriveId != "", nil
}

// SharedDriveAwareQuota wraps query for a job writing into one target folder:
// the first call checks (once) whether the target is in a Shared Drive. For
// a Shared Drive target, or when that check fails (fail open: the Drive's own
// 403 is still handled, WP1), it answers "unlimited" and never reads the My
// Drive quota.
func SharedDriveAwareQuota(inShared func(ctx context.Context) (bool, error), query StorageQuotaFunc, logf func(level, msg string)) StorageQuotaFunc {
	var once sync.Once
	skip := false
	return func(ctx context.Context) (int64, int64, error) {
		once.Do(func() {
			shared, err := inShared(ctx)
			switch {
			case err != nil:
				skip = true
				if logf != nil {
					logf("WARNING", i18n.Tf("log_quota_guard_003", "Hedef klasörün paylaşılan sürücüde olup olmadığı okunamadı; boş alan denetimi bu iş için kapalı: %v", err))
				}
			case shared:
				skip = true
				if logf != nil {
					logf("INFO", i18n.T("log_quota_guard_004", "Hedef bir paylaşılan sürücüde: kişisel Drive kotası denetlenmiyor."))
				}
			}
		})
		if skip {
			return 0, 0, nil
		}
		return query(ctx)
	}
}

// StorageSpaceGuard stops a Drive job before the Drive is full when the total
// size is not known up front (streaming scan). The free space is read at the
// first file, again after every SpaceCheckEveryBytes written and when the
// answer is older than SpaceCheckMaxAge; in between the bytes written and in
// flight are subtracted locally. A failed read or an unlimited Drive never
// blocks. Nil-safe.
type StorageSpaceGuard struct {
	mu          sync.Mutex
	query       StorageQuotaFunc
	now         func() time.Time
	attempted   bool
	lastAttempt time.Time
	known       bool
	unlimited   bool
	free        int64
	doneSince   int64 // bytes written since the last successful read
	inFlight    int64 // bytes of files being written
	queries     int64
	refreshing  chan struct{} // closed when the in-flight quota read ends
	logf        func(level, msg string)
}

// NewStorageSpaceGuard returns a guard reading the quota with query.
func NewStorageSpaceGuard(query StorageQuotaFunc, now func() time.Time) *StorageSpaceGuard {
	if now == nil {
		now = time.Now
	}
	return &StorageSpaceGuard{query: query, now: now}
}

// SetLogger sets the logger used for failed quota reads.
func (g *StorageSpaceGuard) SetLogger(fn func(level, msg string)) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.logf = fn
	g.mu.Unlock()
}

// Queries returns how many quota reads were made.
func (g *StorageSpaceGuard) Queries() int64 {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.queries
}

// refresh reads the quota WITHOUT holding g.mu (review: an account in a
// rate-limit pause must not park every worker on the guard lock). Only one
// read is in flight (g.refreshing); the caller must hold g.mu, which is
// released during the read and held again on return.
func (g *StorageSpaceGuard) refreshUnlocking(ctx context.Context) {
	done := make(chan struct{})
	g.refreshing = done
	g.queries++
	g.attempted = true
	g.lastAttempt = g.now()
	sinceAtStart := g.doneSince
	g.mu.Unlock()

	limit, usage, err := g.query(ctx)

	g.mu.Lock()
	g.refreshing = nil
	close(done)
	if err != nil {
		// Keep the previous answer (if any); never block on a failed read.
		if g.logf != nil {
			g.logf("WARNING", i18n.Tf("log_quota_guard_005", "Drive boş alanı okunamadı (iş durdurulmuyor): %v", err))
		}
		return
	}
	g.known = true
	g.unlimited = limit <= 0
	g.free = limit - usage
	// Bytes written while the read was in flight may be missing from usage.
	g.doneSince -= sinceAtStart
	if g.doneSince < 0 {
		g.doneSince = 0
	}
}

// Reserve admits a file of size bytes, or returns an error wrapping
// ErrStorageWouldFill when it would not fit. An admitted file must be
// released with Release. While another caller reads the quota, a caller with
// an earlier answer goes on with it; before the first answer (or when its
// estimate says "does not fit") it waits for that read.
func (g *StorageSpaceGuard) Reserve(ctx context.Context, size int64) error {
	if g == nil || g.query == nil {
		return nil
	}
	if size < 0 {
		size = 0
	}
	if ctx == nil {
		ctx = context.Background()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	fits := func() bool { return !g.known || g.unlimited || g.free-g.doneSince-g.inFlight >= size }
	recheck := false // a fresh answer was needed because the estimate did not fit
	for {
		if g.refreshing != nil {
			// Another caller reads the quota. With an earlier answer that
			// fits, go on with it; otherwise wait for the read.
			if g.known && fits() {
				break
			}
			if g.known {
				recheck = true
			}
			ch := g.refreshing
			g.mu.Unlock()
			select {
			case <-ch:
			case <-ctx.Done():
			}
			g.mu.Lock()
			if ctx.Err() != nil {
				g.inFlight += size // cancelled: the task fails on its own context
				return nil
			}
			continue
		}
		if !g.attempted || g.doneSince >= SpaceCheckEveryBytes || g.now().Sub(g.lastAttempt) >= SpaceCheckMaxAge {
			g.refreshUnlocking(ctx)
			continue
		}
		if !fits() && !recheck {
			recheck = true
			g.refreshUnlocking(ctx) // the local estimate may be stale: ask once more
			continue
		}
		break
	}
	if !fits() {
		return fmt.Errorf("%w (boş: %s, işlemde: %s, gereken: %s)", ErrStorageWouldFill,
			formatBytes(g.free-g.doneSince), formatBytes(g.inFlight), formatBytes(size))
	}
	g.inFlight += size
	return nil
}

// Release ends a file admitted by Reserve; written reports whether its bytes
// reached the Drive.
func (g *StorageSpaceGuard) Release(size int64, written bool) {
	if g == nil || g.query == nil {
		return
	}
	if size < 0 {
		size = 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.inFlight -= size
	if g.inFlight < 0 {
		g.inFlight = 0
	}
	if written {
		g.doneSince += size
	}
}

// ---------------------------------------------------------------------------
// Per-run combination (engines)
// ---------------------------------------------------------------------------

// RunQuota is the quota state of one job/run towards one Drive account: the
// daily counter (shared) and the run's free space guard. Nil-safe.
type RunQuota struct {
	account  string
	tracker  *DailyUploadTracker
	guard    *StorageSpaceGuard
	now      func() time.Time
	mu       sync.Mutex
	inFlight int64 // bytes admitted but not yet counted (soft limit)
}

// NewRunQuota returns the quota state of a run writing to account.
func NewRunQuota(account string, tracker *DailyUploadTracker, guard *StorageSpaceGuard, now func() time.Time) *RunQuota {
	if now == nil {
		now = time.Now
	}
	return &RunQuota{account: account, tracker: tracker, guard: guard, now: now}
}

// Before admits a file of size bytes. It returns an error wrapping
// ErrDailySoftLimit or ErrStorageWouldFill when the run must pause instead.
func (q *RunQuota) Before(ctx context.Context, size int64) error {
	if q == nil {
		return nil
	}
	// The soft-limit check and the in-flight reservation are one atomic
	// step: two workers checking at the same time could otherwise both see
	// room for one more file and together pass the limit (WP6 review: the
	// flaky "uploads = 11, want exactly 10" was this overshoot).
	// The account key is resolved (may take App locks) and the window loaded
	// (disk I/O) BEFORE q.mu is taken.
	var key string
	if q.tracker != nil {
		key = q.tracker.key(q.account)
		q.tracker.warm(key)
	}
	q.mu.Lock()
	if q.tracker != nil {
		if c := q.tracker.checkKey(key, q.inFlight+size); !c.OK {
			q.mu.Unlock()
			return &DailySoftLimitError{Used: c.Used, Limit: c.Limit}
		}
	}
	q.inFlight += size
	q.mu.Unlock()
	if err := q.guard.Reserve(ctx, size); err != nil {
		q.mu.Lock()
		q.inFlight -= size
		if q.inFlight < 0 {
			q.inFlight = 0
		}
		q.mu.Unlock()
		return err
	}
	return nil
}

// After ends a file admitted by Before; written: its bytes reached Drive
// (they are counted then).
func (q *RunQuota) After(size int64, written bool) {
	if q == nil {
		return
	}
	// Counting the written bytes and ending the in-flight reservation happen
	// under the same lock as Before's check, so a concurrent Before never
	// sees the file in neither (under-count) nor both (premature pause).
	// Key resolution and the store write (disk I/O) stay outside q.mu; only
	// the in-memory count is done under it.
	count := written && q.tracker != nil && size > 0
	var key string
	if count {
		key = q.tracker.key(q.account)
		q.tracker.warm(key)
	}
	var start time.Time
	q.mu.Lock()
	if count {
		start = q.tracker.addLocal(key, size)
	}
	q.inFlight -= size
	if q.inFlight < 0 {
		q.inFlight = 0
	}
	q.mu.Unlock()
	if count {
		q.tracker.persist(key, start, size)
	}
	q.guard.Release(size, written)
}

// ResumeAfter returns when a run halted with info may be offered to resume
// (zero: no automatic time, e.g. Drive full needs the user to free space).
func (q *RunQuota) ResumeAfter(info ErrorInfo, nextSize int64) time.Time {
	if info.Class != ClassDailyLimit {
		return time.Time{}
	}
	now := time.Now
	if q != nil && q.now != nil {
		now = q.now
	}
	if info.Reason == ReasonDailySoftLimit && q != nil && q.tracker != nil {
		// Files still in flight will be counted too: include them.
		q.mu.Lock()
		inFlight := q.inFlight
		q.mu.Unlock()
		return q.tracker.ResumeAt(q.account, inFlight+nextSize).UTC()
	}
	return now().Add(DailyLimitRetryDelay).UTC()
}

// ---------------------------------------------------------------------------
// Pre-flight
// ---------------------------------------------------------------------------

// QuotaPreflightInput is what the pre-flight decides from.
type QuotaPreflightInput struct {
	Limit, Usage int64 // about.storageQuota (Limit <= 0: unlimited)
	QuotaErr     error // the quota could not be read
	Required     int64 // estimated bytes of the job
	SizeKnown    bool  // Required is the full size (no folders to scan)
	DailyUsed    int64 // counter of the target account
	DailyLimit   int64 // soft limit (0 = off)
	// SkipStorage: no storage check (Shared Drive target, its check failed,
	// or storage_space_guard off); SharedDrive is reported to the UI.
	SkipStorage bool
	SharedDrive bool
}

// QuotaPreflightResult is returned to the UI before a Drive job starts.
type QuotaPreflightResult struct {
	Checked             bool   `json:"checked"`   // the storage quota was read
	Unlimited           bool   `json:"unlimited"` // no storage limit reported
	Limit               int64  `json:"limit"`
	Usage               int64  `json:"usage"`
	Free                int64  `json:"free"`
	Required            int64  `json:"required"`
	SizeKnown           bool   `json:"size_known"`
	StorageInsufficient bool   `json:"storage_insufficient"`
	DailyUsed           int64  `json:"daily_used"`
	DailyLimit          int64  `json:"daily_limit"`
	DailyWouldExceed    bool   `json:"daily_would_exceed"`
	SharedDrive         bool   `json:"shared_drive"` // target in a Shared Drive: My Drive quota not checked
	Warn                bool   `json:"warn"`
	Error               string `json:"error,omitempty"`
}

// EvaluateQuotaPreflight decides whether the user should be warned before a
// Drive job. It never blocks by itself: the UI asks continue/cancel. With an
// unknown total only an (almost) full Drive or an exhausted daily soft limit
// warn; the in-job guard covers the rest.
func EvaluateQuotaPreflight(in QuotaPreflightInput) QuotaPreflightResult {
	r := QuotaPreflightResult{Required: in.Required, SizeKnown: in.SizeKnown, DailyUsed: in.DailyUsed, DailyLimit: in.DailyLimit, SharedDrive: in.SharedDrive}
	if in.SkipStorage {
		// no storage check
	} else if in.QuotaErr != nil {
		r.Error = in.QuotaErr.Error()
	} else {
		r.Checked = true
		r.Limit, r.Usage = in.Limit, in.Usage
		if in.Limit <= 0 {
			r.Unlimited = true
		} else {
			r.Free = in.Limit - in.Usage
			if r.Free < 0 {
				r.Free = 0
			}
			if in.SizeKnown {
				r.StorageInsufficient = in.Required > r.Free
			} else {
				r.StorageInsufficient = r.Free < preflightFullThreshold
			}
		}
	}
	if in.DailyLimit > 0 {
		if in.DailyUsed >= in.DailyLimit || (in.SizeKnown && in.DailyUsed > 0 && in.DailyUsed+in.Required > in.DailyLimit) {
			r.DailyWouldExceed = true
		}
	}
	r.Warn = r.StorageInsufficient || r.DailyWouldExceed
	return r
}
