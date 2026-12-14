package gdrive

import (
	"sync"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/i18n"
)

// WP3 (plan §4): adaptive concurrency of the upload tab (UploadEngine) and the
// download tab (SyncEngine). Both embed engineConcurrency, which promotes
// SetConcurrencyMode, SetAIMDTuning and ConcurrencyStats.
//
// In "fixed" mode (the default, §8-D1) no gate exists and every code path is
// exactly the pre-WP3 one: the engine runs workerCount workers. In "auto"
// mode the engine still starts workerCount workers (the user's slider is the
// cap, §8-D4), but a ConcurrencyGate lets at most Limit() of them work on a
// file at a time; the gate halves the limit on the account's rate-limit
// events and grows it again slowly (AIMD).
type engineConcurrency struct {
	modeMu sync.Mutex
	mode   string
	tuning AIMDTuning

	gate atomic.Pointer[ConcurrencyGate] // current run (nil: fixed mode / idle)
	last atomic.Pointer[ConcurrencyGate] // last auto run (stats)
	// errSignal: the run has no account throttle, so rate-limited task
	// errors are the decrease signal (with a throttle its events are).
	errSignal atomic.Bool
}

// SetConcurrencyMode selects "fixed" or "auto" (anything else = "fixed") for
// the next run; a running run keeps its mode.
func (c *engineConcurrency) SetConcurrencyMode(mode string) {
	c.modeMu.Lock()
	c.mode = NormalizeConcurrencyMode(mode)
	c.modeMu.Unlock()
}

// ConcurrencyMode returns the mode of the next run.
func (c *engineConcurrency) ConcurrencyMode() string {
	c.modeMu.Lock()
	defer c.modeMu.Unlock()
	return NormalizeConcurrencyMode(c.mode)
}

// SetAIMDTuning overrides the AIMD constants of the next auto run (tests and
// advanced tuning; zero fields keep the defaults).
func (c *engineConcurrency) SetAIMDTuning(t AIMDTuning) {
	c.modeMu.Lock()
	c.tuning = t
	c.modeMu.Unlock()
}

// ConcurrencyStats returns the gate statistics of the running (or last) auto
// run; zero when no auto run happened.
func (c *engineConcurrency) ConcurrencyStats() ConcurrencyGateStats {
	if g := c.gate.Load(); g != nil {
		return g.Stats()
	}
	if g := c.last.Load(); g != nil {
		return g.Stats()
	}
	return ConcurrencyGateStats{}
}

// beginRun creates the run's gate in auto mode (nil in fixed mode) and
// subscribes it to th. end must be called when the run's workers are done.
func (c *engineConcurrency) beginRun(workers int, th *AccountThrottle, logf func(level, msg string), label string) (*ConcurrencyGate, func()) {
	c.modeMu.Lock()
	mode, tuning := NormalizeConcurrencyMode(c.mode), c.tuning
	c.modeMu.Unlock()
	if mode != ConcurrencyModeAuto {
		c.gate.Store(nil)
		return nil, func() {}
	}
	g := NewConcurrencyGate(workers, tuning, func(ch ConcurrencyChange) {
		if logf == nil {
			return
		}
		if ch.Reason == ConcurrencyReasonRateLimited {
			logf("WARNING", i18n.Tf("log_engine_concurrency_001", "%s: Google hız sınırı — otomatik eşzamanlılık %d → %d (en fazla %d).", label, ch.Old, ch.New, ch.Max))
		} else {
			logf("DEBUG", i18n.Tf("log_engine_concurrency_002", "%s: otomatik eşzamanlılık artırıldı %d → %d (en fazla %d).", label, ch.Old, ch.New, ch.Max))
		}
	})
	stop := g.Watch(th)
	c.errSignal.Store(th == nil)
	c.gate.Store(g)
	c.last.Store(g)
	if logf != nil {
		logf("INFO", i18n.Tf("log_engine_concurrency_003", "%s: otomatik eşzamanlılık açık (başlangıç %d, en fazla %d iş parçacığı).", label, g.Limit(), g.Max()))
	}
	return g, func() {
		stop()
		c.gate.CompareAndSwap(g, nil)
	}
}

// noteSuccess feeds a successful task to the gate (additive increase).
func (c *engineConcurrency) noteSuccess() {
	c.gate.Load().OnSuccess()
}

// noteFailure feeds a failed task to the gate: it breaks the success streak;
// without an account throttle a rate-limited error is the decrease signal.
func (c *engineConcurrency) noteFailure(err error) {
	g := c.gate.Load()
	if g == nil || err == nil {
		return
	}
	if c.errSignal.Load() && Classify(err).Class == ClassRateLimited {
		g.OnRateLimited("", time.Now(), time.Time{})
		return
	}
	g.OnFailure()
}

// addProgressFields adds the auto-mode fields to a progress payload map
// (fixed mode: the payload is left exactly as before).
func (c *engineConcurrency) addProgressFields(data interface{}) {
	g := c.gate.Load()
	if g == nil {
		return
	}
	m, ok := data.(map[string]interface{})
	if !ok {
		return
	}
	m["concurrency_mode"] = ConcurrencyModeAuto
	m["concurrency_limit"] = g.Limit()
	m["concurrency_max"] = g.Max()
}
