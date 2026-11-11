package gdrive

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStatsDelta(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	before := ThrottleStats{Requests: 100, RateLimited: 1, Retries: 2, Pauses: 1, WaitTime: 2 * time.Second}
	after := ThrottleStats{Requests: 1340, RateLimited: 4, Retries: 9, Pauses: 3, WaitTime: 14400 * time.Millisecond,
		PausedUntil: t0, LastRateLimitAt: t0}
	d := StatsDelta(before, after)
	if d.Requests != 1240 || d.RateLimited != 3 || d.Retries != 7 || d.Pauses != 2 || d.WaitTime != 12400*time.Millisecond {
		t.Fatalf("delta = %+v", d)
	}
	if !d.LastRateLimitAt.Equal(t0) {
		t.Fatalf("LastRateLimitAt must come from after: %+v", d)
	}
	// Counters never go negative (registry reset / mismatched snapshots).
	if d := StatsDelta(after, before); d.Requests != 0 || d.RateLimited != 0 || d.WaitTime != 0 {
		t.Fatalf("negative delta must clamp to 0: %+v", d)
	}
}

func TestFormatStatsSummary(t *testing.T) {
	got := FormatStatsSummary(ThrottleStats{Requests: 1240, RateLimited: 3, Retries: 7, WaitTime: 12400 * time.Millisecond})
	want := "Drive istekleri: 1.240 · hız sınırı: 3 · yeniden deneme: 7 · bekleme: 12,4 sn"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if got := FormatStatsSummary(ThrottleStats{}); got != "Drive istekleri: 0 · hız sınırı: 0 · yeniden deneme: 0 · bekleme: 0,0 sn" {
		t.Fatalf("zero summary: %q", got)
	}
	if got := FormatStatsSummary(ThrottleStats{Requests: 5, WaitTime: 125 * time.Second}); !strings.HasSuffix(got, "bekleme: 2 dk 5 sn") {
		t.Fatalf("long wait format: %q", got)
	}
	if got := FormatStatsSummary(ThrottleStats{Requests: 1234567}); !strings.Contains(got, "1.234.567") {
		t.Fatalf("thousands separator: %q", got)
	}
}

func TestLogThrottleSummary(t *testing.T) {
	th := NewAccountThrottle("token:/x/token_acc1.json", ThrottleOptions{})
	var lines []string
	logf := func(level, msg string) { lines = append(lines, level+"|"+msg) }
	before := th.Stats()
	th.noteRequest()
	th.noteRequest()
	th.noteRetry()
	LogThrottleSummary(logf, "İndirme", "acc1", before, th.Stats())
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "INFO|") ||
		!strings.Contains(lines[0], "[acc1]") || !strings.Contains(lines[0], "Drive istekleri: 2") ||
		!strings.Contains(lines[0], "yeniden deneme: 1") {
		t.Fatalf("lines = %v", lines)
	}
	// nil logger is a no-op, not a panic.
	LogThrottleSummary(nil, "x", "", before, th.Stats())
}

func TestBeginRunStats(t *testing.T) {
	th := NewAccountThrottle("token:/x/token_acc2.json", ThrottleOptions{})
	th.SetAccountID("acc2")
	var lines []string
	end := BeginRunStats(th, func(level, msg string) { lines = append(lines, level+"|"+msg) }, "Yükleme")
	th.noteRequest()
	th.noteRequest()
	th.noteRequest()
	end()
	if len(lines) != 1 || !strings.Contains(lines[0], "Yükleme") || !strings.Contains(lines[0], "Drive istekleri: 3") || !strings.Contains(lines[0], "acc2") {
		t.Fatalf("lines = %v", lines)
	}
	// nil throttle: nothing is written, end is callable.
	lines = nil
	BeginRunStats(nil, func(level, msg string) { lines = append(lines, msg) }, "Yükleme")()
	if len(lines) != 0 {
		t.Fatalf("nil throttle must stay silent: %v", lines)
	}
}

func TestThrottleRegistryOnCreate(t *testing.T) {
	r := NewThrottleRegistry(ThrottleOptions{})
	pre := r.For("pre")
	var seen []string
	var n atomic.Int32
	r.OnCreate(func(th *AccountThrottle) { seen = append(seen, th.Key()); n.Add(1) })
	if len(seen) != 1 || seen[0] != "pre" {
		t.Fatalf("existing throttles must be passed to the hook: %v", seen)
	}
	a := r.For("a")
	if r.For("a") != a || r.For("pre") != pre {
		t.Fatal("registry identity changed")
	}
	if n.Load() != 2 || seen[1] != "a" {
		t.Fatalf("hook must run exactly once per new throttle: %v", seen)
	}
	if r.For("") != nil {
		t.Fatal("empty key stays nil")
	}
	r.OnCreate(nil) // no panic
}
