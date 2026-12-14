package ncommander

import (
	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/pkg/i18n"
)

// WP10: end-of-job observability. beginJobStats snapshots the throttle
// counters of the Google accounts a job touches; finish logs one INFO line
// per account with the delta and, in auto concurrency mode, one line with the
// gate summary. A job without a Google account writes nothing.

type jobStatsAccount struct {
	th     *gdrive.AccountThrottle
	label  string
	before gdrive.ThrottleStats
}

type jobStats struct {
	accounts   []jobStatsAccount
	startLimit int
}

// beginJobStats takes the start snapshots (one per distinct account
// throttle of jbs).
func beginJobStats(jbs []jobBreaker, gate *gdrive.ConcurrencyGate) *jobStats {
	js := &jobStats{}
	if gate != nil {
		js.startLimit = gate.Stats().Limit
	}
	seen := map[*gdrive.AccountThrottle]bool{}
	for _, jb := range jbs {
		if jb.throttle == nil || seen[jb.throttle] {
			continue
		}
		seen[jb.throttle] = true
		label := jb.throttle.AccountID()
		if label == "" && jb.cb != nil {
			jb.cb.mu.Lock()
			label = jb.cb.account
			jb.cb.mu.Unlock()
		}
		js.accounts = append(js.accounts, jobStatsAccount{th: jb.throttle, label: label, before: jb.throttle.Stats()})
	}
	return js
}

// finish logs the summaries; call it once when the job is over (success,
// error, cancel or halt alike).
func (js *jobStats) finish(logf func(level, msg string), gate *gdrive.ConcurrencyGate) {
	if js == nil || logf == nil || len(js.accounts) == 0 {
		return
	}
	for _, a := range js.accounts {
		gdrive.LogThrottleSummary(logf, "NCommander", a.label, a.before, a.th.Stats())
	}
	if gate != nil {
		st := gate.Stats()
		logf("INFO", i18n.Tf("log_job_stats_001", "NCommander: otomatik eşzamanlılık özeti — başlangıç: %d, son: %d, en düşük: %d, en fazla: %d, azalış: %d, artış: %d",
			js.startLimit, st.Limit, st.MinLimit, st.Max, st.Decreases, st.Increases))
	}
}
