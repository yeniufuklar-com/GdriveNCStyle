package gdrive

import (
	"context"
	"strings"
	"sync"
	"time"
)

// WP3 (plan §4, K5): adaptive concurrency.
//
// A ConcurrencyGate is a semaphore whose capacity (the limit L) changes at
// run time, L ∈ [1, Max]. Engines keep their worker goroutines (Max of them,
// the user's slider value) and every worker passes the gate before it starts
// a task, so lowering L never interrupts a task in flight: it only stops new
// ones until fewer than L are running. The limit follows AIMD:
//
//   - multiplicative decrease: on a rate-limit signal L = max(1, L/2), and no
//     increase for IncreaseHold (default 30 s);
//   - additive increase: after IncreaseAfter (default 20) consecutive
//     successful tasks, L = min(Max, L+1).
//
// One rate-limit episode halves L once: every worker in flight typically gets
// the 429 of the same episode, and halving once per response would drop L to
// 1 at once. Signals of the same key (account) are one episode while the
// account's pause (Retry-After / backoff) lasts, at least DecreaseCoalesce.
//
// Signals come from the account throttles (Watch → ThrottleEventRateLimited),
// so the gate never parses error text; engines without a throttle feed
// classified task errors (OnRateLimited) instead.

// Concurrency modes (config "concurrency_mode", plan §8-D1: default fixed).
const (
	ConcurrencyModeFixed = "fixed"
	ConcurrencyModeAuto  = "auto"
)

// NormalizeConcurrencyMode maps a configured value to a known mode; anything
// but "auto" (case-insensitive) is "fixed".
func NormalizeConcurrencyMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), ConcurrencyModeAuto) {
		return ConcurrencyModeAuto
	}
	return ConcurrencyModeFixed
}

const (
	// MaxConcurrencyLimit is the highest worker count / gate cap (§8-D4, the
	// UI slider maximum).
	MaxConcurrencyLimit = 32
	// DefaultAIMDIncreaseAfter is K: consecutive successful tasks per +1.
	DefaultAIMDIncreaseAfter = 20
	// DefaultAIMDIncreaseHold: no increase this long after a decrease.
	DefaultAIMDIncreaseHold = 30 * time.Second
	// DefaultAIMDDecreaseCoalesce is the shortest rate-limit episode: further
	// signals of the same key within it (or within the account's pause) do
	// not halve again.
	DefaultAIMDDecreaseCoalesce = 500 * time.Millisecond
)

// AIMDTuning holds the AIMD constants; zero fields select the defaults.
type AIMDTuning struct {
	IncreaseAfter    int           // K (default DefaultAIMDIncreaseAfter)
	IncreaseHold     time.Duration // default DefaultAIMDIncreaseHold
	DecreaseCoalesce time.Duration // default DefaultAIMDDecreaseCoalesce
	Initial          int           // starting limit (default: the cap)
	Now              func() time.Time
}

func (t AIMDTuning) withDefaults() AIMDTuning {
	if t.IncreaseAfter <= 0 {
		t.IncreaseAfter = DefaultAIMDIncreaseAfter
	}
	if t.IncreaseHold <= 0 {
		t.IncreaseHold = DefaultAIMDIncreaseHold
	}
	if t.DecreaseCoalesce <= 0 {
		t.DecreaseCoalesce = DefaultAIMDDecreaseCoalesce
	}
	if t.Now == nil {
		t.Now = time.Now
	}
	return t
}

// Reasons of a ConcurrencyChange.
const (
	ConcurrencyReasonRateLimited = "rate_limited"
	ConcurrencyReasonIncrease    = "increase"
)

// ConcurrencyChange describes a limit change (OnChange callback).
type ConcurrencyChange struct {
	Old, New, Max int
	Reason        string
}

// ConcurrencyGateStats is a snapshot of a gate.
type ConcurrencyGateStats struct {
	Limit     int // current limit
	Max       int // cap (the user's worker setting)
	InUse     int // tasks running now
	MinLimit  int // lowest limit reached
	MaxLimit  int // highest limit reached
	Decreases int64
	Increases int64
}

// ConcurrencyGate is a dynamically bounded semaphore with AIMD control. All
// methods are safe for concurrent use; a nil *ConcurrencyGate is a no-op gate
// (fixed mode): Acquire never blocks.
type ConcurrencyGate struct {
	tuning   AIMDTuning
	max      int
	onChange func(ConcurrencyChange)

	mu         sync.Mutex
	limit      int
	inUse      int
	waiters    int
	wake       chan struct{} // closed and replaced when a waiter may proceed
	streak     int
	holdUntil  time.Time
	episodeEnd map[string]time.Time
	minLimit   int
	maxLimit   int
	decreases  int64
	increases  int64
}

// NewConcurrencyGate creates a gate with cap max (clamped to
// [1, MaxConcurrencyLimit]) starting at tuning.Initial (default: the cap).
// onChange (optional) is called after every limit change, outside the gate's
// lock, on the goroutine that caused it (possibly a request goroutine via
// Watch): it must be fast and must not call back into a blocking path.
func NewConcurrencyGate(max int, tuning AIMDTuning, onChange func(ConcurrencyChange)) *ConcurrencyGate {
	if max < 1 {
		max = 1
	}
	if max > MaxConcurrencyLimit {
		max = MaxConcurrencyLimit
	}
	tuning = tuning.withDefaults()
	initial := tuning.Initial
	if initial <= 0 || initial > max {
		initial = max
	}
	return &ConcurrencyGate{
		tuning:     tuning,
		max:        max,
		onChange:   onChange,
		limit:      initial,
		wake:       make(chan struct{}),
		episodeEnd: make(map[string]time.Time),
		minLimit:   initial,
		maxLimit:   initial,
	}
}

// Acquire blocks until fewer than Limit() tasks run, then takes a slot. It
// returns ctx's error (without a slot) when ctx ends first, also when ctx is
// already done. Every successful Acquire must be paired with one Release.
func (g *ConcurrencyGate) Acquire(ctx context.Context) error {
	if g == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		g.mu.Lock()
		if g.inUse < g.limit {
			g.inUse++
			g.mu.Unlock()
			return nil
		}
		g.waiters++
		ch := g.wake
		g.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
		}
		g.mu.Lock()
		g.waiters--
		g.mu.Unlock()
	}
}

// Release returns a slot taken by Acquire.
func (g *ConcurrencyGate) Release() {
	if g == nil {
		return
	}
	g.mu.Lock()
	if g.inUse > 0 {
		g.inUse--
	}
	if g.inUse < g.limit {
		g.wakeLocked()
	}
	g.mu.Unlock()
}

func (g *ConcurrencyGate) wakeLocked() {
	if g.waiters == 0 {
		return
	}
	close(g.wake)
	g.wake = make(chan struct{})
}

// Limit is the current limit (0 for a nil gate).
func (g *ConcurrencyGate) Limit() int {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.limit
}

// Max is the cap (0 for a nil gate).
func (g *ConcurrencyGate) Max() int {
	if g == nil {
		return 0
	}
	return g.max
}

// InUse is the number of slots taken now.
func (g *ConcurrencyGate) InUse() int {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.inUse
}

// Stats returns a snapshot (zero for a nil gate).
func (g *ConcurrencyGate) Stats() ConcurrencyGateStats {
	if g == nil {
		return ConcurrencyGateStats{}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return ConcurrencyGateStats{
		Limit: g.limit, Max: g.max, InUse: g.inUse,
		MinLimit: g.minLimit, MaxLimit: g.maxLimit,
		Decreases: g.decreases, Increases: g.increases,
	}
}

// OnRateLimited is the multiplicative-decrease signal: a request of account
// key was rate limited at `at`; pausedUntil (optional) is the end of the
// account's pause. It halves the limit unless the signal belongs to the
// episode that already halved it, and returns whether it did.
func (g *ConcurrencyGate) OnRateLimited(key string, at, pausedUntil time.Time) bool {
	if g == nil {
		return false
	}
	if at.IsZero() {
		at = g.tuning.Now()
	}
	g.mu.Lock()
	if end, ok := g.episodeEnd[key]; ok && at.Before(end) {
		if pausedUntil.After(end) {
			g.episodeEnd[key] = pausedUntil // the episode's pause was extended
		}
		g.mu.Unlock()
		return false
	}
	end := at.Add(g.tuning.DecreaseCoalesce)
	if pausedUntil.After(end) {
		end = pausedUntil
	}
	g.episodeEnd[key] = end
	old := g.limit
	g.limit = old / 2
	if g.limit < 1 {
		g.limit = 1
	}
	g.streak = 0
	g.holdUntil = g.tuning.Now().Add(g.tuning.IncreaseHold)
	changed := g.limit != old
	if changed {
		g.decreases++
		if g.limit < g.minLimit {
			g.minLimit = g.limit
		}
	}
	ch := ConcurrencyChange{Old: old, New: g.limit, Max: g.max, Reason: ConcurrencyReasonRateLimited}
	g.mu.Unlock()
	if changed && g.onChange != nil {
		g.onChange(ch)
	}
	return true
}

// OnSuccess is the additive-increase signal: a task succeeded. After
// IncreaseAfter consecutive successes outside the hold the limit grows by 1.
func (g *ConcurrencyGate) OnSuccess() {
	if g == nil {
		return
	}
	g.mu.Lock()
	if g.tuning.Now().Before(g.holdUntil) {
		g.streak = 0
		g.mu.Unlock()
		return
	}
	g.streak++
	if g.streak < g.tuning.IncreaseAfter {
		g.mu.Unlock()
		return
	}
	g.streak = 0
	if g.limit >= g.max {
		g.mu.Unlock()
		return
	}
	old := g.limit
	g.limit++
	g.increases++
	if g.limit > g.maxLimit {
		g.maxLimit = g.limit
	}
	g.wakeLocked()
	ch := ConcurrencyChange{Old: old, New: g.limit, Max: g.max, Reason: ConcurrencyReasonIncrease}
	g.mu.Unlock()
	if g.onChange != nil {
		g.onChange(ch)
	}
}

// OnFailure records a failed task (not a rate limit): it breaks the streak of
// consecutive successes.
func (g *ConcurrencyGate) OnFailure() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.streak = 0
	g.mu.Unlock()
}

// Watch subscribes the gate to the rate-limit events of the given account
// throttles (nil and duplicate entries are ignored). The returned function
// unsubscribes (idempotent).
func (g *ConcurrencyGate) Watch(ths ...*AccountThrottle) (stop func()) {
	if g == nil {
		return func() {}
	}
	seen := make(map[*AccountThrottle]bool, len(ths))
	var unsubs []func()
	for _, th := range ths {
		if th == nil || seen[th] {
			continue
		}
		seen[th] = true
		unsubs = append(unsubs, th.Subscribe(func(ev ThrottleEvent) {
			if ev.Kind == ThrottleEventRateLimited {
				g.OnRateLimited(ev.Key, ev.At, ev.PausedUntil)
			}
		}))
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			for _, u := range unsubs {
				u()
			}
		})
	}
}
