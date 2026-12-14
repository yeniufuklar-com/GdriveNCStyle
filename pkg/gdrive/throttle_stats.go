package gdrive

import (
	"fmt"
	"strings"
	"time"

	"gdrive_mirror_wails/pkg/i18n"
)

// WP10: observability helpers. Pure functions over ThrottleStats snapshots
// plus the run-level summary log used by the transfer engines.

// StatsDelta returns after-before for the counters (never negative); the
// instantaneous fields (PausedUntil, LastRateLimitAt) are taken from after.
func StatsDelta(before, after ThrottleStats) ThrottleStats {
	sub := func(a, b int64) int64 {
		if a < b {
			return 0
		}
		return a - b
	}
	wait := after.WaitTime - before.WaitTime
	if wait < 0 {
		wait = 0
	}
	return ThrottleStats{
		Requests:        sub(after.Requests, before.Requests),
		RateLimited:     sub(after.RateLimited, before.RateLimited),
		Retries:         sub(after.Retries, before.Retries),
		Pauses:          sub(after.Pauses, before.Pauses),
		WaitTime:        wait,
		PausedUntil:     after.PausedUntil,
		LastRateLimitAt: after.LastRateLimitAt,
	}
}

// formatTR formats n with Turkish digit grouping ("1.240").
func formatTR(n int64) string {
	s := fmt.Sprintf("%d", n)
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(r)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

func formatWaitTR(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d >= time.Minute {
		total := int64(d.Round(time.Second) / time.Second)
		return fmt.Sprintf("%d dk %d sn", total/60, total%60)
	}
	return strings.Replace(fmt.Sprintf("%.1f", d.Seconds()), ".", ",", 1) + " sn"
}

// FormatStatsSummary renders a (delta) snapshot as one Turkish line, e.g.
// "Drive istekleri: 1.240 · hız sınırı: 3 · yeniden deneme: 7 · bekleme: 12,4 sn".
func FormatStatsSummary(s ThrottleStats) string {
	return fmt.Sprintf("Drive istekleri: %s · hız sınırı: %s · yeniden deneme: %s · bekleme: %s",
		formatTR(s.Requests), formatTR(s.RateLimited), formatTR(s.Retries), formatWaitTR(s.WaitTime))
}

// LogThrottleSummary writes one INFO line with the delta of two snapshots of
// one account. label names the run ("Yükleme", "NCommander"...), account may
// be empty. A nil logf is a no-op.
func LogThrottleSummary(logf func(level, msg string), label, account string, before, after ThrottleStats) {
	if logf == nil {
		return
	}
	who := ""
	if account != "" {
		who = " [" + account + "]"
	}
	logf("INFO", i18n.Tf("log_throttle_stats_001", "%s%s özeti — %s", label, who, FormatStatsSummary(StatsDelta(before, after))))
}

// BeginRunStats snapshots th now and returns a function that logs the run's
// delta summary when called (use `defer BeginRunStats(...)()`). A nil
// throttle or logger yields a no-op.
func BeginRunStats(th *AccountThrottle, logf func(level, msg string), label string) func() {
	if th == nil || logf == nil {
		return func() {}
	}
	before := th.Stats()
	return func() {
		LogThrottleSummary(logf, label, th.AccountID(), before, th.Stats())
	}
}

// OnCreate registers fn to be called for every throttle created by this
// registry from now on, and immediately for the throttles that already exist.
// fn runs while the registry lock is held (so no request can use a throttle
// before the hook saw it): it must be fast and must not call the registry.
func (r *ThrottleRegistry) OnCreate(fn func(*AccountThrottle)) {
	if fn == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hooks = append(r.hooks, fn)
	for _, th := range r.m {
		fn(th)
	}
}
