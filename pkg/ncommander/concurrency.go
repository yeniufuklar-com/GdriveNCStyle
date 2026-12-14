package ncommander

import (
	"sync"
	"sync/atomic"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/pkg/i18n"
)

// WP3 (plan §4): adaptive concurrency (AIMD) of NCommander jobs.
//
// In "fixed" mode (default, §8-D1) a job runs job.WorkerCount workers exactly
// as before WP3 (no gate). In "auto" mode the job still starts WorkerCount
// workers — the slider value is the cap (§8-D4) — but every task passes a
// gdrive.ConcurrencyGate first, so only Limit() tasks run at once.
//
// The gate belongs to the JOB, the signal to the ACCOUNTS: the gate
// subscribes to the AccountThrottle of every Google account the job touches
// (source and target; both for a cross-account copy), and any of them being
// rate limited halves the job's limit, since every task of the job uses both
// sides. Another engine writing to the same account (the upload tab) has its
// own gate subscribed to the same throttle, so one rate-limit episode halves
// both and the account's total load halves too; each then grows back by +1
// per K successes (AIMD flows sharing one congestion signal converge to a
// fair share). A per-account limit shared by all engines would have to merge
// different caps and modes (a fixed-mode job does not take part) and would
// couple unrelated engines' lifecycles; per job keeps the user's cap per job.
type jobConcurrency struct {
	mu     sync.Mutex
	mode   string
	tuning gdrive.AIMDTuning

	gate atomic.Pointer[gdrive.ConcurrencyGate] // running job (nil: fixed / idle)
	last atomic.Pointer[gdrive.ConcurrencyGate] // last auto job (stats)
}

// SetConcurrencyMode selects "fixed" or "auto" (anything else = "fixed") for
// the jobs started after the call; a running job keeps its mode.
func (e *TransferEngine) SetConcurrencyMode(mode string) {
	e.conc.mu.Lock()
	e.conc.mode = gdrive.NormalizeConcurrencyMode(mode)
	e.conc.mu.Unlock()
}

// ConcurrencyMode returns the mode of the next job.
func (e *TransferEngine) ConcurrencyMode() string {
	e.conc.mu.Lock()
	defer e.conc.mu.Unlock()
	return gdrive.NormalizeConcurrencyMode(e.conc.mode)
}

// SetAIMDTuning overrides the AIMD constants of the next auto jobs (tests;
// zero fields keep the gdrive.DefaultAIMD* values).
func (e *TransferEngine) SetAIMDTuning(t gdrive.AIMDTuning) {
	e.conc.mu.Lock()
	e.conc.tuning = t
	e.conc.mu.Unlock()
}

// ConcurrencyStats returns the gate statistics of the running (or last) auto
// job; zero when no auto job ran.
func (e *TransferEngine) ConcurrencyStats() gdrive.ConcurrencyGateStats {
	if g := e.conc.gate.Load(); g != nil {
		return g.Stats()
	}
	if g := e.conc.last.Load(); g != nil {
		return g.Stats()
	}
	return gdrive.ConcurrencyGateStats{}
}

// SetConcurrencyMode forwards the mode to the transfer engine.
func (m *Manager) SetConcurrencyMode(mode string) {
	if m == nil || m.transferEngine == nil {
		return
	}
	m.transferEngine.SetConcurrencyMode(mode)
}

// beginJobGate creates the job's gate in auto mode (nil in fixed mode),
// subscribed to the account throttles of jbs. errSignal reports that no
// throttle is watched, so rate-limited task errors must feed the gate.
func (e *TransferEngine) beginJobGate(workers int, jbs []jobBreaker) (gate *gdrive.ConcurrencyGate, errSignal bool, end func()) {
	e.conc.mu.Lock()
	mode, tuning := gdrive.NormalizeConcurrencyMode(e.conc.mode), e.conc.tuning
	e.conc.mu.Unlock()
	if mode != gdrive.ConcurrencyModeAuto {
		e.conc.gate.Store(nil)
		return nil, false, func() {}
	}
	g := gdrive.NewConcurrencyGate(workers, tuning, func(ch gdrive.ConcurrencyChange) {
		if ch.Reason == gdrive.ConcurrencyReasonRateLimited {
			e.log("WARNING", i18n.Tf("log_concurrency_001", "NCommander: Google hız sınırı — otomatik eşzamanlılık %d → %d (en fazla %d).", ch.Old, ch.New, ch.Max))
		} else {
			e.log("DEBUG", i18n.Tf("log_concurrency_002", "NCommander: otomatik eşzamanlılık artırıldı %d → %d (en fazla %d).", ch.Old, ch.New, ch.Max))
		}
	})
	var ths []*gdrive.AccountThrottle
	for _, jb := range jbs {
		if jb.throttle != nil {
			ths = append(ths, jb.throttle)
		}
	}
	stop := g.Watch(ths...)
	e.conc.gate.Store(g)
	e.conc.last.Store(g)
	e.log("INFO", i18n.Tf("log_concurrency_003", "NCommander: otomatik eşzamanlılık açık (başlangıç %d, en fazla %d iş parçacığı).", g.Limit(), g.Max()))
	return g, len(ths) == 0, func() {
		stop()
		e.conc.gate.CompareAndSwap(g, nil)
	}
}

// concurrencyProgress returns the auto-mode fields of nc:progress (zero
// values, omitted from the JSON, in fixed mode).
func (e *TransferEngine) concurrencyProgress() (mode string, limit, max int) {
	if g := e.conc.gate.Load(); g != nil {
		return gdrive.ConcurrencyModeAuto, g.Limit(), g.Max()
	}
	return "", 0, 0
}

// ConcurrencyMode returns the transfer engine's mode for the next job.
func (m *Manager) ConcurrencyMode() string {
	if m == nil || m.transferEngine == nil {
		return gdrive.ConcurrencyModeFixed
	}
	return m.transferEngine.ConcurrencyMode()
}
