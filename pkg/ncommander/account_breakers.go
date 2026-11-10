package ncommander

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
)

// WP2 (plan §4): one circuit breaker per Google account / source instead of a
// single global one. A rate limit on account A opens only A's breaker: jobs
// and tasks that do not touch A (another account, FTP/SFTP, local->local) are
// never held by it.
//
// Keys:
//   - Google Drive: "gdrive:" + the account throttle key (token file of the
//     account, see gdrive.TokenThrottleKey) when the source's service is bound
//     to one, so the default "gdrive" source and the per-account
//     "gdrive:<id>" source of the same account share a breaker. Fallbacks:
//     "gdrive:id:<accountID>", then a per-source-instance key (never shared
//     by mistake).
//   - Local: "local". Other sources (FTP/SFTP...): kind + instance.
//
// The breakers outlive jobs (an account that is still rate limited stays
// gated for the next job), live in the TransferEngine and are created
// lazily; CancelAllJobs resets all of them.

// breakerKeyer lets a FileSource (or a test wrapper) choose its breaker key.
type breakerKeyer interface {
	circuitBreakerKey() (key, label string)
}

// breakerKeyFor returns the breaker key and the account label of fs.
func breakerKeyFor(fs FileSource) (key, label string) {
	if fs == nil {
		return "", ""
	}
	if k, ok := fs.(breakerKeyer); ok {
		return k.circuitBreakerKey()
	}
	switch s := fs.(type) {
	case *GDriveFileSource:
		return s.circuitBreakerKey()
	case *LocalFileSource:
		return string(SourceLocal), string(SourceLocal)
	}
	kind := string(fs.Kind())
	return fmt.Sprintf("%s:%p", kind, fs), kind
}

// circuitBreakerKey implements breakerKeyer for Google Drive sources.
func (s *GDriveFileSource) circuitBreakerKey() (string, string) {
	id := s.AccountID()
	if th := gdrive.ThrottleForService(s.Service()); th != nil {
		label := th.AccountID()
		if label == "" {
			label = id
		}
		return "gdrive:" + th.Key(), label
	}
	if id != "" {
		return "gdrive:id:" + id, id
	}
	return fmt.Sprintf("gdrive:src:%p", s), "default"
}

// throttleFor returns the account throttle of a Drive source (nil otherwise).
func throttleFor(fs FileSource) *gdrive.AccountThrottle {
	if g, ok := fs.(*GDriveFileSource); ok && g != nil {
		return gdrive.ThrottleForService(g.Service())
	}
	return nil
}

// breakerSet owns the per-key breakers of a TransferEngine.
type breakerSet struct {
	mu       sync.Mutex
	m        map[string]*CircuitBreaker
	override *CircuitBreaker // SetCircuitBreaker: legacy single breaker for every key
	idle     *CircuitBreaker // returned by GetCircuitBreaker when nothing else fits
	newFn    func(label string) *CircuitBreaker
}

func newBreakerSet(newFn func(label string) *CircuitBreaker) *breakerSet {
	return &breakerSet{m: make(map[string]*CircuitBreaker), newFn: newFn}
}

func (bs *breakerSet) get(key, label string) *CircuitBreaker {
	if bs == nil {
		return nil
	}
	bs.mu.Lock()
	defer bs.mu.Unlock()
	if bs.override != nil {
		return bs.override
	}
	cb, ok := bs.m[key]
	if !ok {
		cb = bs.newFn(label)
		bs.m[key] = cb
	}
	return cb
}

func (bs *breakerSet) setOverride(cb *CircuitBreaker) {
	if bs == nil {
		return
	}
	bs.mu.Lock()
	bs.override = cb
	bs.mu.Unlock()
}

// all returns every breaker (override included), in key order.
func (bs *breakerSet) all() []*CircuitBreaker {
	if bs == nil {
		return nil
	}
	bs.mu.Lock()
	defer bs.mu.Unlock()
	keys := make([]string, 0, len(bs.m))
	for k := range bs.m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]*CircuitBreaker, 0, len(keys)+1)
	if bs.override != nil {
		out = append(out, bs.override)
	}
	for _, k := range keys {
		out = append(out, bs.m[k])
	}
	return out
}

// representative implements GetCircuitBreaker: the override, else the first
// breaker (key order) that is not CLOSED, else an idle CLOSED breaker.
func (bs *breakerSet) representative() *CircuitBreaker {
	if bs == nil {
		return nil
	}
	bs.mu.Lock()
	override := bs.override
	bs.mu.Unlock()
	if override != nil {
		return override
	}
	for _, cb := range bs.all() {
		if cb.State() != CircuitClosed {
			return cb
		}
	}
	bs.mu.Lock()
	defer bs.mu.Unlock()
	if bs.idle == nil {
		bs.idle = bs.newFn("")
	}
	return bs.idle
}

// jobBreaker is one breaker a job's tasks go through.
type jobBreaker struct {
	cb       *CircuitBreaker
	isGoogle bool
	isLocal  bool
	throttle *gdrive.AccountThrottle
}

// jobBreakers returns the breakers of a job (source and target, deduplicated,
// in key order so that tasks always claim them in the same order: no
// deadlock between two canaries).
func (e *TransferEngine) jobBreakers(fss ...FileSource) []jobBreaker {
	type item struct {
		key string
		jb  jobBreaker
	}
	seen := map[*CircuitBreaker]bool{}
	var items []item
	for _, fs := range fss {
		key, label := breakerKeyFor(fs)
		if key == "" {
			continue
		}
		cb := e.breakerFor(key, label)
		if cb == nil || seen[cb] {
			continue
		}
		seen[cb] = true
		_, google := fs.(*GDriveFileSource)
		if !google && fs.Kind() == SourceGDrive {
			google = true
		}
		items = append(items, item{key, jobBreaker{cb: cb, isGoogle: google, isLocal: fs.Kind() == SourceLocal, throttle: throttleFor(fs)}})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].key < items[j].key })
	out := make([]jobBreaker, len(items))
	for i, it := range items {
		out[i] = it.jb
	}
	return out
}

// breakersBefore waits on every breaker of the task (in order). canaries[i]
// reports whether the task claimed breaker i's canary slot. On error every
// claimed canary is released.
func breakersBefore(ctx context.Context, jbs []jobBreaker) (canaries []bool, err error) {
	canaries = make([]bool, len(jbs))
	for i, jb := range jbs {
		c, err := jb.cb.beforeTransfer(ctx)
		if err != nil {
			releaseCanaries(jbs, canaries)
			return nil, err
		}
		canaries[i] = c
	}
	return canaries, nil
}

func releaseCanaries(jbs []jobBreaker, canaries []bool) {
	for i, c := range canaries {
		if c {
			jbs[i].cb.releaseCanary()
		}
	}
}

func breakersSuccess(jbs []jobBreaker) {
	for _, jb := range jbs {
		jb.cb.OnTransferSuccess()
	}
}

// breakersError reports a task error to the breakers it concerns:
//   - RateLimited: the Google accounts whose throttle saw a rate limit since
//     the task started; without that evidence every Google breaker of the
//     task (or all of them for a Google-free task).
//   - Network: the non-local breakers (a local disk does not have network
//     errors); all if there are none.
//   - Anything else: all (permanent classes close a HALF_OPEN breaker, other
//     classes are ignored by a CLOSED one, as before WP2).
//
// A breaker the error is not attributed to only gets its canary slot back.
func breakersError(jbs []jobBreaker, canaries []bool, err error, started time.Time) {
	info := gdrive.Classify(err)
	target := make([]bool, len(jbs))
	found := false
	mark := func(pred func(jobBreaker) bool) {
		for i, jb := range jbs {
			if pred(jb) {
				target[i] = true
				found = true
			}
		}
	}
	switch {
	case info.Class == gdrive.ClassRateLimited:
		mark(func(jb jobBreaker) bool { return jb.throttle != nil && jb.throttle.RateLimitedSince(started) })
		if !found {
			mark(func(jb jobBreaker) bool { return jb.isGoogle })
		}
	case info.Class == gdrive.ClassNetwork:
		mark(func(jb jobBreaker) bool { return !jb.isLocal })
	}
	if !found {
		mark(func(jobBreaker) bool { return true })
	}
	for i, jb := range jbs {
		switch {
		case target[i]:
			jb.cb.OnTransferError(err)
		case canaries != nil && canaries[i]:
			jb.cb.releaseCanary()
		}
	}
}
