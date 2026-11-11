package gdrive

import (
	"context"
	"math/rand"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"weak"

	"google.golang.org/api/drive/v3"
)

// WP2 (plan §4): per-account coordination and shared Retry-After.
//
// An AccountThrottle is the rate-limit state of ONE Google account, shared by
// every HTTP transport built for that account (default Drive service, the
// account list service, the per-account NCommander source, upload/download
// engines) and therefore by every worker of every engine. When any request of
// the account gets a rate limit (429 / 403 rateLimitExceeded...), the account
// is paused for Retry-After (or the computed backoff); during the pause NO
// request of that account leaves the process. Other accounts and non-Google
// transfers are unaffected (they have their own throttle or none).
//
// Resuming is herd-free: when the pause ends, exactly one request (the probe)
// goes first; the others wait for its outcome (or ProbeTimeout) and are then
// released spread over a random jitter window.

// DefaultMaxRetryAfter caps a single server-requested pause (Retry-After) so a
// bogus header cannot park an account for hours.
const DefaultMaxRetryAfter = 5 * time.Minute

const (
	defaultProbeTimeout    = 10 * time.Second
	defaultMaxResumeJitter = 2 * time.Second
	minResumeJitter        = 50 * time.Millisecond
)

// ThrottleOptions tunes an AccountThrottle. Zero values select the defaults.
type ThrottleOptions struct {
	// MaxPause caps one pause (default DefaultMaxRetryAfter).
	MaxPause time.Duration
	// ProbeTimeout: how long the others wait for the probe request after a
	// pause before going anyway (a probe may be a long upload). Default 10 s.
	ProbeTimeout time.Duration
	// MaxResumeJitter bounds the random delay of each waiter after the probe
	// (default 2 s; the effective bound is min(MaxResumeJitter, pause/2), at
	// least 50 ms).
	MaxResumeJitter time.Duration
	// Rand returns a number in [0,1) (tests); nil = math/rand.
	Rand func() float64
}

func (o ThrottleOptions) withDefaults() ThrottleOptions {
	if o.MaxPause <= 0 {
		o.MaxPause = DefaultMaxRetryAfter
	}
	if o.ProbeTimeout <= 0 {
		o.ProbeTimeout = defaultProbeTimeout
	}
	if o.MaxResumeJitter <= 0 {
		o.MaxResumeJitter = defaultMaxResumeJitter
	}
	if o.Rand == nil {
		o.Rand = rand.Float64
	}
	return o
}

// ThrottleEventKind identifies a throttle event.
type ThrottleEventKind string

const (
	// ThrottleEventRateLimited: a request of the account was rate limited and
	// the account was paused (Pause/PausedUntil describe the pause).
	ThrottleEventRateLimited ThrottleEventKind = "rate_limited"
	// ThrottleEventResumed: the probe after a pause was not rate limited; the
	// account's requests flow again.
	ThrottleEventResumed ThrottleEventKind = "resumed"
)

// ThrottleEvent is delivered to subscribers (WP3 adaptive concurrency, WP10
// statistics). Subscribers are called synchronously, outside the throttle
// lock, on the goroutine that observed the event: they must be fast and must
// not block.
type ThrottleEvent struct {
	Key         string
	AccountID   string
	Kind        ThrottleEventKind
	Status      int           // HTTP status of the rate-limited response
	Reason      string        // Google reason (e.g. rateLimitExceeded)
	RetryAfter  time.Duration // server-supplied Retry-After (capped), 0 if none
	Pause       time.Duration // pause applied for this event (capped)
	PausedUntil time.Time     // end of the account's pause after this event
	At          time.Time
}

// ThrottleStats is a snapshot of an account's counters.
type ThrottleStats struct {
	Requests        int64         // requests sent to Google (attempts, retries included)
	RateLimited     int64         // 429 / 403-rate responses
	Retries         int64         // retried attempts (any retryable reason)
	Pauses          int64         // account-wide pauses started
	WaitTime        time.Duration // total time requests spent waiting for the account's pause/probe
	PausedUntil     time.Time
	LastRateLimitAt time.Time
}

// ThrottleTicket is returned by Acquire and must be handed back to Release
// exactly once (after the response headers arrived or the request failed).
type ThrottleTicket struct{ probe uint64 }

// IsProbe reports whether this request is the single probe after a pause.
func (tk ThrottleTicket) IsProbe() bool { return tk.probe != 0 }

// AccountThrottle is the shared rate-limit state of one Google account.
// All methods are safe for concurrent use.
type AccountThrottle struct {
	key  string
	opts ThrottleOptions
	now  func() time.Time

	mu              sync.Mutex
	accountID       string
	pausedUntil     time.Time
	pauseLen        time.Duration
	probePending    bool // a pause was set; the next request after it is the probe
	probeInFlight   bool
	probeSeq        uint64
	probeDeadline   time.Time
	lastRateLimitAt time.Time
	changed         chan struct{}
	subs            map[int]func(ThrottleEvent)
	nextSub         int
	randMu          sync.Mutex

	requests    atomic.Int64
	rateLimited atomic.Int64
	retries     atomic.Int64
	pauses      atomic.Int64
	waitNanos   atomic.Int64
}

// NewAccountThrottle creates a standalone throttle. Production code obtains
// throttles from a ThrottleRegistry (DefaultThrottles) so that every service
// of the same account shares one instance.
func NewAccountThrottle(key string, opts ThrottleOptions) *AccountThrottle {
	return &AccountThrottle{
		key:       key,
		opts:      opts.withDefaults(),
		now:       time.Now,
		accountID: accountIDFromThrottleKey(key),
		changed:   make(chan struct{}),
		subs:      make(map[int]func(ThrottleEvent)),
	}
}

// Key is the registry key (identity) of the account.
func (t *AccountThrottle) Key() string { return t.key }

// AccountID is the display/account label (profile ID when the AccountManager
// set it, otherwise derived from the token file name; may be empty).
func (t *AccountThrottle) AccountID() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.accountID
}

// SetAccountID sets the account label (AccountManager: profile ID).
func (t *AccountThrottle) SetAccountID(id string) {
	if id == "" {
		return
	}
	t.mu.Lock()
	t.accountID = id
	t.mu.Unlock()
}

func (t *AccountThrottle) notifyLocked() {
	close(t.changed)
	t.changed = make(chan struct{})
}

func (t *AccountThrottle) rand() float64 {
	t.randMu.Lock()
	defer t.randMu.Unlock()
	return t.opts.Rand()
}

// resumeJitterBound is the upper bound of the random delay after a pause of
// length pause: min(pause/2, MaxResumeJitter), at least 50 ms (unless
// MaxResumeJitter is smaller).
func (t *AccountThrottle) resumeJitterBound(pause time.Duration) time.Duration {
	b := pause / 2
	if b < minResumeJitter {
		b = minResumeJitter
	}
	if b > t.opts.MaxResumeJitter {
		b = t.opts.MaxResumeJitter
	}
	return b
}

// gate is the shared wait loop of Acquire (claim=true) and Wait.
func (t *AccountThrottle) gate(ctx context.Context, claim bool) (ThrottleTicket, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var heldBy time.Duration // length of the pause that held us (0 = not held)
	var waited time.Duration
	defer func() {
		if waited > 0 {
			t.waitNanos.Add(int64(waited))
		}
	}()
	sleep := func(d time.Duration, ch <-chan struct{}) error {
		s := time.Now()
		err := sleepUntilChanged(ctx, d, ch)
		waited += time.Since(s)
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return ThrottleTicket{}, err
		}
		t.mu.Lock()
		now := t.now()
		var until time.Time
		switch {
		case now.Before(t.pausedUntil):
			until = t.pausedUntil
		case t.probeInFlight && now.Before(t.probeDeadline):
			until = t.probeDeadline
		}
		if !until.IsZero() {
			if t.pauseLen > heldBy {
				heldBy = t.pauseLen
			}
			ch := t.changed
			t.mu.Unlock()
			if err := sleep(until.Sub(now), ch); err != nil {
				return ThrottleTicket{}, err
			}
			continue
		}
		if t.probeInFlight {
			// The probe did not report back within ProbeTimeout (e.g. a long
			// upload): stop waiting for it.
			t.probeInFlight = false
		}
		if claim && t.probePending {
			// First request after a pause: it goes alone, without jitter.
			t.probePending = false
			t.probeInFlight = true
			t.probeSeq++
			t.probeDeadline = now.Add(t.opts.ProbeTimeout)
			tk := ThrottleTicket{probe: t.probeSeq}
			t.mu.Unlock()
			return tk, nil
		}
		t.mu.Unlock()
		if heldBy == 0 {
			return ThrottleTicket{}, nil
		}
		// Held by a pause: spread the restart (no thundering herd), then look
		// again (a new pause may have started meanwhile).
		jitter := time.Duration(t.rand() * float64(t.resumeJitterBound(heldBy)))
		heldBy = 0
		if jitter > 0 {
			if err := sleep(jitter, nil); err != nil {
				return ThrottleTicket{}, err
			}
		}
	}
}

func sleepUntilChanged(ctx context.Context, d time.Duration, ch <-chan struct{}) error {
	if d <= 0 {
		d = time.Millisecond
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ch:
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

// Acquire blocks while the account is paused (or its post-pause probe is in
// flight). The first caller after a pause becomes the probe; later callers
// held by the pause are released with a random jitter after the probe.
func (t *AccountThrottle) Acquire(ctx context.Context) (ThrottleTicket, error) {
	return t.gate(ctx, true)
}

// Wait blocks like Acquire but never becomes the probe; engines call it
// before starting a new file so no new work starts while the account is
// paused.
func (t *AccountThrottle) Wait(ctx context.Context) error {
	_, err := t.gate(ctx, false)
	return err
}

// Paused reports whether the account is paused right now.
func (t *AccountThrottle) Paused() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.now().Before(t.pausedUntil)
}

// Release hands back a ticket. When it is the probe's ticket and no new pause
// started, the waiting requests are released.
func (t *AccountThrottle) Release(tk ThrottleTicket) {
	if tk.probe == 0 {
		return
	}
	var ev *ThrottleEvent
	t.mu.Lock()
	if t.probeInFlight && tk.probe == t.probeSeq {
		t.probeInFlight = false
		t.notifyLocked()
		ev = &ThrottleEvent{Key: t.key, AccountID: t.accountID, Kind: ThrottleEventResumed, At: t.now()}
	}
	subs := t.subscribersLocked(ev != nil)
	t.mu.Unlock()
	if ev != nil {
		deliver(subs, *ev)
	}
}

// Pause pauses the whole account for d (capped at MaxPause) because a request
// got a rate limit (status/reason; retryAfter is the server value, 0 if
// none). An existing longer pause is kept. Returns the applied duration.
func (t *AccountThrottle) Pause(d time.Duration, status int, reason string, retryAfter time.Duration) time.Duration {
	if d <= 0 {
		d = minResumeJitter
	}
	if d > t.opts.MaxPause {
		d = t.opts.MaxPause
	}
	if retryAfter > t.opts.MaxPause {
		retryAfter = t.opts.MaxPause
	}
	t.rateLimited.Add(1)
	t.mu.Lock()
	now := t.now()
	t.lastRateLimitAt = now
	until := now.Add(d)
	if until.After(t.pausedUntil) {
		if !now.Before(t.pausedUntil) {
			t.pauses.Add(1) // a new pause, not an extension of a running one
		}
		t.pausedUntil = until
		t.pauseLen = d
	}
	t.probePending = true
	t.probeInFlight = false
	t.notifyLocked()
	ev := ThrottleEvent{
		Key: t.key, AccountID: t.accountID, Kind: ThrottleEventRateLimited,
		Status: status, Reason: reason, RetryAfter: retryAfter, Pause: d,
		PausedUntil: t.pausedUntil, At: now,
	}
	subs := t.subscribersLocked(true)
	t.mu.Unlock()
	deliver(subs, ev)
	return d
}

// PausedUntil returns the end of the current (or last) pause.
func (t *AccountThrottle) PausedUntil() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.pausedUntil
}

// RateLimitedSince reports whether a request of the account was rate limited
// at or after since (engines use it to attribute an error to an account).
func (t *AccountThrottle) RateLimitedSince(since time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.lastRateLimitAt.IsZero() && !t.lastRateLimitAt.Before(since)
}

// Stats returns a snapshot of the account's counters.
func (t *AccountThrottle) Stats() ThrottleStats {
	t.mu.Lock()
	pu, last := t.pausedUntil, t.lastRateLimitAt
	t.mu.Unlock()
	return ThrottleStats{
		Requests:        t.requests.Load(),
		RateLimited:     t.rateLimited.Load(),
		Retries:         t.retries.Load(),
		Pauses:          t.pauses.Load(),
		WaitTime:        time.Duration(t.waitNanos.Load()),
		PausedUntil:     pu,
		LastRateLimitAt: last,
	}
}

func (t *AccountThrottle) noteRequest() { t.requests.Add(1) }
func (t *AccountThrottle) noteRetry()   { t.retries.Add(1) }

// Subscribe registers fn for throttle events; the returned function removes it.
func (t *AccountThrottle) Subscribe(fn func(ThrottleEvent)) (unsubscribe func()) {
	if fn == nil {
		return func() {}
	}
	t.mu.Lock()
	id := t.nextSub
	t.nextSub++
	t.subs[id] = fn
	t.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			delete(t.subs, id)
			t.mu.Unlock()
		})
	}
}

func (t *AccountThrottle) subscribersLocked(want bool) []func(ThrottleEvent) {
	if !want || len(t.subs) == 0 {
		return nil
	}
	out := make([]func(ThrottleEvent), 0, len(t.subs))
	for _, fn := range t.subs {
		out = append(out, fn)
	}
	return out
}

func deliver(subs []func(ThrottleEvent), ev ThrottleEvent) {
	for _, fn := range subs {
		fn(ev)
	}
}

// --- registry -------------------------------------------------------------

// ThrottleRegistry owns one AccountThrottle per account key.
type ThrottleRegistry struct {
	opts  ThrottleOptions
	mu    sync.Mutex
	m     map[string]*AccountThrottle
	hooks []func(*AccountThrottle) // OnCreate (WP10)
}

// NewThrottleRegistry creates a registry whose throttles use opts.
func NewThrottleRegistry(opts ThrottleOptions) *ThrottleRegistry {
	return &ThrottleRegistry{opts: opts, m: make(map[string]*AccountThrottle)}
}

// For returns the throttle of key, creating it on first use. An empty key
// returns nil (no coordination).
func (r *ThrottleRegistry) For(key string) *AccountThrottle {
	if key == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	th, ok := r.m[key]
	if !ok {
		th = NewAccountThrottle(key, r.opts)
		r.m[key] = th
		for _, h := range r.hooks {
			h(th)
		}
	}
	return th
}

// Lookup returns the throttle of key or nil.
func (r *ThrottleRegistry) Lookup(key string) *AccountThrottle {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.m[key]
}

// All returns every throttle of the registry (WP10 statistics).
func (r *ThrottleRegistry) All() []*AccountThrottle {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*AccountThrottle, 0, len(r.m))
	for _, th := range r.m {
		out = append(out, th)
	}
	return out
}

// DefaultThrottles is the process-wide registry used by the production
// transports (auth.go) and the AccountManager.
var DefaultThrottles = NewThrottleRegistry(ThrottleOptions{})

const tokenKeyPrefix = "token:"

// TokenThrottleKey is the account key of a token file: one account profile
// owns exactly one token file, and every service of the account (Drive
// default service, account list service, NCommander per-account source) is
// built from it. The path is made absolute and cleaned (case-folded on
// Windows) so different spellings map to the same account.
func TokenThrottleKey(tokenFile string) string {
	tokenFile = strings.TrimSpace(tokenFile)
	if tokenFile == "" {
		return ""
	}
	p := filepath.Clean(tokenFile)
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return tokenKeyPrefix + p
}

// ThrottleForTokenFile returns the shared throttle of the account whose token
// is tokenFile (DefaultThrottles).
func ThrottleForTokenFile(tokenFile string) *AccountThrottle {
	return DefaultThrottles.For(TokenThrottleKey(tokenFile))
}

// accountIDFromThrottleKey derives a label from "token:/.../token_<id>.json"
// (the AccountManager naming scheme); other keys give "".
func accountIDFromThrottleKey(key string) string {
	if !strings.HasPrefix(key, tokenKeyPrefix) {
		return ""
	}
	base := filepath.Base(strings.TrimPrefix(key, tokenKeyPrefix))
	if strings.HasPrefix(base, "token_") && strings.HasSuffix(base, ".json") {
		return strings.TrimSuffix(strings.TrimPrefix(base, "token_"), ".json")
	}
	return ""
}

// --- service binding -------------------------------------------------------

// serviceThrottles maps a *drive.Service (weakly: the entry disappears when
// the service is garbage collected) to its account throttle, so engines that
// only hold a service (NCommander sources, upload/download engines) find the
// shared state of its account.
var serviceThrottles sync.Map // weak.Pointer[drive.Service] -> *AccountThrottle

// BindServiceThrottle records that srv's requests go through th.
func BindServiceThrottle(srv *drive.Service, th *AccountThrottle) {
	if srv == nil || th == nil {
		return
	}
	wp := weak.Make(srv)
	if _, loaded := serviceThrottles.Swap(wp, th); !loaded {
		runtime.AddCleanup(srv, func(k weak.Pointer[drive.Service]) { serviceThrottles.Delete(k) }, wp)
	}
}

// ThrottleForService returns the account throttle of srv, or nil when srv was
// not built by this package's service factories (tests, plain clients).
func ThrottleForService(srv *drive.Service) *AccountThrottle {
	if srv == nil {
		return nil
	}
	if v, ok := serviceThrottles.Load(weak.Make(srv)); ok {
		return v.(*AccountThrottle)
	}
	return nil
}

// WaitForService blocks while the account of srv is paused by a rate limit
// (engine pre-check before starting a new file). No-op without a throttle.
func WaitForService(ctx context.Context, srv *drive.Service) error {
	if th := ThrottleForService(srv); th != nil {
		return th.Wait(ctx)
	}
	if ctx != nil {
		return ctx.Err()
	}
	return nil
}
