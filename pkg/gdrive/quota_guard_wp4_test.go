package gdrive

// WP4 (docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md §4): per-account
// daily upload counter (rolling 24 h window, soft limit), the in-job free
// space guard and the pre-flight evaluation.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation/testutil"
)

const gib = int64(1) << 30

// memUsageStore is an in-memory UsageStore (stands in for queue.db).
type memUsageStore struct {
	mu      sync.Mutex
	rows    map[string]map[int64]int64
	adds    int
	loads   int
	failAdd error
}

func newMemUsageStore() *memUsageStore {
	return &memUsageStore{rows: map[string]map[int64]int64{}}
}

func (s *memUsageStore) AddUploadUsage(account string, bucketStart time.Time, bytes int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.adds++
	if s.failAdd != nil {
		return s.failAdd
	}
	if s.rows[account] == nil {
		s.rows[account] = map[int64]int64{}
	}
	s.rows[account][bucketStart.Unix()] += bytes
	return nil
}

func (s *memUsageStore) LoadUploadUsage(account string, since time.Time) ([]UsageBucket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loads++
	var out []UsageBucket
	for start, b := range s.rows[account] {
		if !time.Unix(start, 0).Before(since) {
			out = append(out, UsageBucket{Start: time.Unix(start, 0).UTC(), Bytes: b})
		}
	}
	return out, nil
}

func TestDailyTracker_RollingWindowSlides(t *testing.T) {
	clk := testutil.NewFakeClock(time.Time{})
	tr := NewDailyUploadTracker(newMemUsageStore(), clk.Now)
	tr.SetSoftLimitBytes(700 * gib)

	tr.Record("acc", 100*gib)
	clk.Advance(6 * time.Hour)
	tr.Record("acc", 200*gib)
	if got := tr.Used("acc"); got != 300*gib {
		t.Fatalf("used = %d GiB, want 300", got/gib)
	}
	if got := tr.Used("other"); got != 0 {
		t.Fatalf("accounts must be independent: other used %d", got)
	}
	// 18 h after the first record the first is still inside the 24 h window.
	clk.Advance(12 * time.Hour)
	if got := tr.Used("acc"); got != 300*gib {
		t.Fatalf("used at +18h = %d GiB, want 300", got/gib)
	}
	// Past 24 h (+ one bucket) the first record leaves the window.
	clk.Advance(6*time.Hour + UsageBucketSize)
	if got := tr.Used("acc"); got != 200*gib {
		t.Fatalf("used at +24h = %d GiB, want 200 (first record slid out)", got/gib)
	}
	clk.Advance(6 * time.Hour)
	if got := tr.Used("acc"); got != 0 {
		t.Fatalf("used at +30h = %d GiB, want 0", got/gib)
	}
}

func TestDailyTracker_SoftLimitAndResumeTime(t *testing.T) {
	clk := testutil.NewFakeClock(time.Time{})
	t0 := clk.Now()
	tr := NewDailyUploadTracker(nil, clk.Now)
	tr.SetSoftLimitBytes(10 * gib)

	tr.Record("acc", 4*gib)
	clk.Advance(2 * time.Hour)
	tr.Record("acc", 5*gib)

	if c := tr.Check("acc", 1*gib); !c.OK {
		t.Fatalf("9 + 1 GiB must fit a 10 GiB limit: %+v", c)
	}
	c := tr.Check("acc", 2*gib)
	if c.OK || c.Used != 9*gib || c.Limit != 10*gib {
		t.Fatalf("9 + 2 GiB must be refused: %+v", c)
	}
	// The 4 GiB record (bucket of t0) leaves the window first; after that
	// 5 + 2 <= 10.
	wantResume := t0.Truncate(UsageBucketSize).Add(UsageBucketSize + UsageWindow)
	if !c.ResumeAt.Equal(wantResume) {
		t.Fatalf("resume at %v, want %v", c.ResumeAt, wantResume)
	}
	clk.Set(wantResume)
	if c := tr.Check("acc", 2*gib); !c.OK {
		t.Fatalf("at the computed resume time the file must fit: %+v", c)
	}

	// Soft limit 0 = off; a single file larger than the limit never blocks an
	// empty window (it could never run otherwise).
	tr.SetSoftLimitBytes(0)
	if c := tr.Check("acc", 1000*gib); !c.OK {
		t.Fatalf("limit off must allow: %+v", c)
	}
	tr2 := NewDailyUploadTracker(nil, clk.Now)
	tr2.SetSoftLimitBytes(1 * gib)
	if c := tr2.Check("acc", 5*gib); !c.OK {
		t.Fatalf("empty window must allow one oversized file: %+v", c)
	}
	// nil tracker is a no-op.
	var nilTr *DailyUploadTracker
	nilTr.Record("x", 1)
	if c := nilTr.Check("x", 1); !c.OK || nilTr.Used("x") != 0 {
		t.Fatal("nil tracker must allow everything")
	}
}

func TestDailyTracker_PersistsThroughStore(t *testing.T) {
	clk := testutil.NewFakeClock(time.Time{})
	store := newMemUsageStore()
	tr := NewDailyUploadTracker(store, clk.Now)
	tr.Record("acc", 3*gib)
	tr.Record("acc", 2*gib)
	clk.Advance(time.Hour)

	// "Restart": a new tracker on the same store sees the usage.
	tr2 := NewDailyUploadTracker(store, clk.Now)
	if got := tr2.Used("acc"); got != 5*gib {
		t.Fatalf("restarted tracker used = %d, want 5 GiB", got)
	}
	// A store write failure keeps the in-memory count (never blocks a job).
	store.failAdd = errors.New("disk full")
	tr2.Record("acc", 1*gib)
	if got := tr2.Used("acc"); got != 6*gib {
		t.Fatalf("used after failed store write = %d, want 6 GiB", got)
	}
}

func TestDailyTracker_DefaultAccountResolver(t *testing.T) {
	tr := NewDailyUploadTracker(nil, time.Now)
	tr.SetDefaultAccountResolver(func() string { return "acc_default" })
	tr.Record("", 7)
	if tr.Used("acc_default") != 7 || tr.Used("") != 7 {
		t.Fatalf("empty account must resolve to the default account")
	}
}

// quotaFn is a fake about.get(storageQuota) counting calls.
type quotaFn struct {
	mu    sync.Mutex
	limit int64
	usage int64
	err   error
	calls int
}

func (q *quotaFn) get(ctx context.Context) (int64, int64, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.calls++
	return q.limit, q.usage, q.err
}

func (q *quotaFn) addUsage(n int64) {
	q.mu.Lock()
	q.usage += n
	q.mu.Unlock()
}

func (q *quotaFn) n() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.calls
}

func TestPreflight_ChecksEvery5GB(t *testing.T) {
	clk := testutil.NewFakeClock(time.Time{})
	q := &quotaFn{limit: 1000 * gib, usage: 0}
	g := NewStorageSpaceGuard(q.get, clk.Now)
	ctx := context.Background()
	// 12 files of 1 GiB, the clock frozen: one initial check plus one per
	// ~5 GiB written (not one per file).
	for i := 0; i < 12; i++ {
		if err := g.Reserve(ctx, gib); err != nil {
			t.Fatalf("file %d: %v", i, err)
		}
		q.addUsage(gib)
		g.Release(gib, true)
	}
	if n := q.n(); n < 2 || n > 4 {
		t.Fatalf("quota queries = %d for 12 GiB, want 2..4 (every ~5 GiB)", n)
	}
	// 60 s cache: with nothing written the next check happens after MaxAge.
	before := q.n()
	_ = g.Reserve(ctx, 1)
	g.Release(1, false)
	if q.n() != before {
		t.Fatalf("query within the 60 s cache window")
	}
	clk.Advance(SpaceCheckMaxAge + time.Second)
	_ = g.Reserve(ctx, 1)
	g.Release(1, false)
	if q.n() != before+1 {
		t.Fatalf("queries = %d, want %d after the cache expired", q.n(), before+1)
	}
}

func TestSpaceGuard_StopsBeforeFull(t *testing.T) {
	clk := testutil.NewFakeClock(time.Time{})
	q := &quotaFn{limit: 10 * gib, usage: 7 * gib} // 3 GiB free
	g := NewStorageSpaceGuard(q.get, clk.Now)
	ctx := context.Background()

	// Two 1 GiB files in flight (not yet visible in usage), a third fits.
	for i := 0; i < 3; i++ {
		if err := g.Reserve(ctx, gib); err != nil {
			t.Fatalf("reserve %d: %v", i, err)
		}
	}
	err := g.Reserve(ctx, gib)
	if !errors.Is(err, ErrStorageWouldFill) {
		t.Fatalf("4th GiB with 3 GiB free must be refused before upload, got %v", err)
	}
	if info := Classify(fmt.Errorf("wrapped: %w", err)); info.Class != ClassStorageFull || info.UserMessageKey != "nc_halt_storage_full" {
		t.Fatalf("guard error must classify as StorageFull, got %+v", info)
	}
	// A failed (not written) file frees its reservation.
	g.Release(gib, false)
	if err := g.Reserve(ctx, gib); err != nil {
		t.Fatalf("after a failed file the space is free again: %v", err)
	}
}

func TestSpaceGuard_UnlimitedAndErrorsNeverBlock(t *testing.T) {
	clk := testutil.NewFakeClock(time.Time{})
	unl := &quotaFn{limit: 0, usage: 50 * gib}
	g := NewStorageSpaceGuard(unl.get, clk.Now)
	for i := 0; i < 5; i++ {
		if err := g.Reserve(context.Background(), 100*gib); err != nil {
			t.Fatalf("unlimited storage must never block: %v", err)
		}
	}
	bad := &quotaFn{err: errors.New("about.get: 500")}
	g2 := NewStorageSpaceGuard(bad.get, clk.Now)
	if err := g2.Reserve(context.Background(), gib); err != nil {
		t.Fatalf("a failed quota query must not block the job: %v", err)
	}
	var nilG *StorageSpaceGuard
	if err := nilG.Reserve(context.Background(), gib); err != nil {
		t.Fatal(err)
	}
	nilG.Release(gib, true)
}

func TestPreflight_FreeSpaceLessThanEstimate_Warns(t *testing.T) {
	r := EvaluateQuotaPreflight(QuotaPreflightInput{Limit: 100 * gib, Usage: 95 * gib, Required: 10 * gib, SizeKnown: true})
	if !r.Checked || !r.StorageInsufficient || !r.Warn || r.Free != 5*gib || r.Required != 10*gib {
		t.Fatalf("5 GiB free < 10 GiB needed must warn: %+v", r)
	}
	ok := EvaluateQuotaPreflight(QuotaPreflightInput{Limit: 100 * gib, Usage: 50 * gib, Required: 10 * gib, SizeKnown: true})
	if ok.Warn || ok.StorageInsufficient {
		t.Fatalf("enough space must not warn: %+v", ok)
	}
	// Daily soft limit: 695 GiB used + 10 GiB > 700 GiB.
	d := EvaluateQuotaPreflight(QuotaPreflightInput{Limit: 0, Required: 10 * gib, SizeKnown: true, DailyUsed: 695 * gib, DailyLimit: 700 * gib})
	if !d.Unlimited || !d.DailyWouldExceed || !d.Warn || d.StorageInsufficient {
		t.Fatalf("daily soft limit overrun must warn (unlimited storage): %+v", d)
	}
}

func TestPreflight_UnknownTotal_NoBlock(t *testing.T) {
	r := EvaluateQuotaPreflight(QuotaPreflightInput{Limit: 100 * gib, Usage: 99 * gib, Required: 0, SizeKnown: false})
	if r.Warn || r.StorageInsufficient {
		t.Fatalf("unknown total with free space left must not warn/block: %+v", r)
	}
	full := EvaluateQuotaPreflight(QuotaPreflightInput{Limit: 100 * gib, Usage: 100 * gib, SizeKnown: false})
	if !full.Warn || !full.StorageInsufficient {
		t.Fatalf("a full Drive must warn even with an unknown total: %+v", full)
	}
	unl := EvaluateQuotaPreflight(QuotaPreflightInput{Limit: 0, Usage: 5000 * gib, Required: 999 * gib, SizeKnown: true})
	if unl.Warn || !unl.Unlimited {
		t.Fatalf("unlimited storage (limit 0) must not warn: %+v", unl)
	}
	e := EvaluateQuotaPreflight(QuotaPreflightInput{QuotaErr: errors.New("offline"), Required: 10 * gib, SizeKnown: true})
	if e.Warn || e.Checked || e.Error == "" {
		t.Fatalf("a failed quota query must not warn (never block): %+v", e)
	}
}

func TestClassify_WP4GuardErrors(t *testing.T) {
	if info := Classify(fmt.Errorf("x: %w", ErrDailySoftLimit)); info.Class != ClassDailyLimit || info.Reason != ReasonDailySoftLimit || info.Retryable {
		t.Fatalf("soft daily limit: %+v", info)
	}
	if info := Classify(ErrStorageWouldFill); info.Class != ClassStorageFull || info.Reason != ReasonStoragePreflight {
		t.Fatalf("storage guard: %+v", info)
	}
}

func TestRunQuota_ResumeAfter(t *testing.T) {
	clk := testutil.NewFakeClock(time.Time{})
	tr := NewDailyUploadTracker(nil, clk.Now)
	tr.SetSoftLimitBytes(10 * gib)
	tr.Record("acc", 10*gib)
	rq := NewRunQuota("acc", tr, nil, clk.Now)

	err := rq.Before(context.Background(), gib)
	if !errors.Is(err, ErrDailySoftLimit) {
		t.Fatalf("Before at the soft limit = %v, want ErrDailySoftLimit", err)
	}
	soft := rq.ResumeAfter(Classify(err), gib)
	if want := clk.Now().Truncate(UsageBucketSize).Add(UsageBucketSize + UsageWindow); !soft.Equal(want) {
		t.Fatalf("soft limit resume = %v, want %v", soft, want)
	}
	google := rq.ResumeAfter(ErrorInfo{Class: ClassDailyLimit, Reason: "dailyLimitExceeded"}, gib)
	if !google.Equal(clk.Now().Add(DailyLimitRetryDelay)) {
		t.Fatalf("Google daily limit resume = %v, want now+%v", google, DailyLimitRetryDelay)
	}
	if full := rq.ResumeAfter(ErrorInfo{Class: ClassStorageFull}, gib); !full.IsZero() {
		t.Fatalf("Drive full has no automatic resume time, got %v", full)
	}
	rq.After(gib, true)
	if tr.Used("acc") != 11*gib {
		t.Fatalf("After(written) must feed the counter")
	}
	rq.After(gib, false)
	if tr.Used("acc") != 11*gib {
		t.Fatalf("a file that was not written must not be counted")
	}
}
