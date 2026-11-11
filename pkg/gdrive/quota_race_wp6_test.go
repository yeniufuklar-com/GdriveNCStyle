package gdrive

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// RunQuota.Before must admit concurrently at most as many files as fit under
// the daily soft limit. Before the fix the check and the in-flight
// reservation were two separate steps, so concurrent workers could all see
// room for "one more" file and together pass the limit (the flaky
// TestEngine_DailySoftLimit_PausesBeforeExceeding: "uploads = 11, want 10").
func TestRunQuota_ConcurrentBefore_NeverPassesSoftLimit(t *testing.T) {
	const (
		size    = int64(100)
		allowed = 10
		workers = 64
	)
	for round := 0; round < 50; round++ {
		tr := NewDailyUploadTracker(nil, func() time.Time { return time.Unix(1_800_000_000, 0) })
		tr.SetSoftLimitBytes(allowed * size)
		tr.Record("acc", size) // non-empty window (an empty one always admits)
		q := NewRunQuota("acc", tr, nil, nil)

		var admitted atomic.Int64
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if q.Before(context.Background(), size) == nil {
					admitted.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()
		if got := admitted.Load(); got != allowed-1 {
			t.Fatalf("round %d: admitted %d files, want exactly %d (limit %d, 1 already used)", round, got, allowed-1, allowed)
		}
	}
}

// After counts the bytes and ends the reservation atomically: a Before
// running between the two must neither under- nor double-count the file.
func TestRunQuota_AfterThenBefore_ExactCount(t *testing.T) {
	const size = int64(10)
	tr := NewDailyUploadTracker(nil, func() time.Time { return time.Unix(1_800_000_000, 0) })
	tr.SetSoftLimitBytes(3 * size)
	q := NewRunQuota("acc", tr, nil, nil)
	for i := 0; i < 3; i++ {
		if err := q.Before(context.Background(), size); err != nil {
			t.Fatalf("file %d: %v", i, err)
		}
		q.After(size, true)
	}
	if err := q.Before(context.Background(), size); err == nil {
		t.Fatal("4th file admitted past the soft limit")
	}
	if got := tr.Used("acc"); got != 3*size {
		t.Fatalf("used = %d, want %d", got, 3*size)
	}
}

// lockProbeStore fails the test when the RunQuota lock is held during store
// I/O (WP6 review L5).
type lockProbeStore struct {
	t      *testing.T
	q      **RunQuota
	writes atomic.Int64
	loads  atomic.Int64
}

func (s *lockProbeStore) probe(what string) {
	if q := *s.q; q != nil {
		if !q.mu.TryLock() {
			s.t.Errorf("%s while RunQuota.mu is held", what)
			return
		}
		q.mu.Unlock()
	}
}

func (s *lockProbeStore) AddUploadUsage(string, time.Time, int64) error {
	s.writes.Add(1)
	s.probe("store write")
	return nil
}

func (s *lockProbeStore) LoadUploadUsage(string, time.Time) ([]UsageBucket, error) {
	s.loads.Add(1)
	s.probe("store load")
	return nil, nil
}

// L5: the account key resolver (App.defaultAccountID -> App locks) and the
// usage store (disk I/O) are never called with RunQuota.mu held.
func TestRunQuota_NoResolverOrStoreIOUnderLock(t *testing.T) {
	var q *RunQuota
	store := &lockProbeStore{t: t, q: &q}
	tr := NewDailyUploadTracker(store, func() time.Time { return time.Unix(1_800_000_000, 0) })
	tr.SetSoftLimitBytes(1 << 30)
	var resolves atomic.Int64
	tr.SetDefaultAccountResolver(func() string {
		resolves.Add(1)
		if q != nil {
			if !q.mu.TryLock() {
				t.Error("account resolver called while RunQuota.mu is held")
			} else {
				q.mu.Unlock()
			}
		}
		return "acc"
	})
	q = NewRunQuota("", tr, nil, nil) // "" = default account, resolved via the App
	for i := 0; i < 5; i++ {
		if err := q.Before(context.Background(), 10); err != nil {
			t.Fatal(err)
		}
		q.After(10, true)
	}
	if store.writes.Load() != 5 || resolves.Load() == 0 || store.loads.Load() == 0 {
		t.Fatalf("writes=%d resolves=%d loads=%d", store.writes.Load(), resolves.Load(), store.loads.Load())
	}
	if got := tr.Used("acc"); got != 50 {
		t.Fatalf("used = %d, want 50", got)
	}
}
