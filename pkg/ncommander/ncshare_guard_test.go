package ncommander

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestAccessGuardAllowBlockRateAndBan(t *testing.T) {
	var mu sync.Mutex
	var events []NCShareSecurityEvent
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)

	guard := NewNCShareAccessGuard(NCShareGuardConfig{
		RateLimitPerMin:     3,
		BruteForceThreshold: 3,
		BruteForceBanMin:    10,
		IPAllowlist:         []string{"192.168.1.0/24", "10.0.0.5"},
		IPBlocklist:         []string{"192.168.1.99"},
	}, func(ev NCShareSecurityEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	guard.nowFn = func() time.Time { return now }

	// Blocklist overrides allowlist
	if ok, st, code, _ := guard.CheckRequest("192.168.1.99:1234"); ok || st != http.StatusForbidden || code != NCShareErrIPBlocked {
		t.Fatalf("expected IP_BLOCKED, got ok=%v status=%d code=%s", ok, st, code)
	}

	// Non-allowlisted IP rejected
	if ok, st, code, _ := guard.CheckRequest("8.8.8.8:5555"); ok || st != http.StatusForbidden || code != NCShareErrIPNotAllowed {
		t.Fatalf("expected IP_NOT_ALLOWED, got ok=%v status=%d code=%s", ok, st, code)
	}

	// Allowlisted IP within rate limit (3/min)
	for i := 0; i < 3; i++ {
		if ok, st, code, _ := guard.CheckRequest("192.168.1.10:1111"); !ok || st != http.StatusOK || code != "" {
			t.Fatalf("req %d expected allowed, got ok=%v st=%d code=%s", i, ok, st, code)
		}
	}
	// 4th request exceeds rate limit
	if ok, st, code, retry := guard.CheckRequest("192.168.1.10:1111"); ok || st != http.StatusTooManyRequests || code != NCShareErrRateLimited || retry < 1 {
		t.Fatalf("expected RATE_LIMITED, got ok=%v st=%d code=%s retry=%d", ok, st, code, retry)
	}

	// Brute force threshold on 10.0.0.5
	for i := 0; i < 2; i++ {
		if banned := guard.RecordSecurityFailure("10.0.0.5", "invalid_pin", "nc-1", "/", "bad pin"); banned {
			t.Fatalf("should not ban before threshold")
		}
	}
	if banned := guard.RecordSecurityFailure("10.0.0.5", "invalid_pin", "nc-1", "/", "bad pin"); !banned {
		t.Fatalf("expected ban at threshold 3")
	}
	if guard.BannedIPCount() != 1 {
		t.Fatalf("BannedIPCount = %d, want 1", guard.BannedIPCount())
	}
	if ok, st, code, retry := guard.CheckRequest("10.0.0.5:4444"); ok || st != http.StatusForbidden || code != NCShareErrIPBanned || retry <= 0 {
		t.Fatalf("expected IP_BANNED, got ok=%v st=%d code=%s retry=%d", ok, st, code, retry)
	}

	// Advance past ban duration -> unbanned
	now = now.Add(11 * time.Minute)
	if ok, _, _, _ := guard.CheckRequest("10.0.0.5:4444"); !ok {
		t.Fatalf("expected IP ban to expire")
	}

	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	foundBan := false
	for _, ev := range events {
		if ev.Kind == "ip_banned" && ev.RemoteIP == "10.0.0.5" {
			foundBan = true
			break
		}
	}
	mu.Unlock()
	if !foundBan {
		t.Fatalf("expected ip_banned security event callback")
	}
}

func TestExtractTrustedClientIPSpoofProtection(t *testing.T) {
	// Untrusted external peer must NOT spoof X-Forwarded-For or CF-Connecting-IP
	reqExt := httptest.NewRequest("GET", "/d/test", nil)
	reqExt.RemoteAddr = "203.0.113.50:41234"
	reqExt.Header.Set("X-Forwarded-For", "127.0.0.1")
	reqExt.Header.Set("CF-Connecting-IP", "10.0.0.1")
	if got := ExtractTrustedClientIP(reqExt); got != "203.0.113.50" {
		t.Fatalf("spoofed header trusted for non-loopback peer: got %q", got)
	}

	// Loopback tunnel proxy IS trusted
	reqLocal := httptest.NewRequest("GET", "/d/test", nil)
	reqLocal.RemoteAddr = "127.0.0.1:50000"
	reqLocal.Header.Set("CF-Connecting-IP", "198.51.100.77")
	if got := ExtractTrustedClientIP(reqLocal); got != "198.51.100.77" {
		t.Fatalf("expected CF-Connecting-IP from loopback proxy, got %q", got)
	}
}

func TestHostManagerPersistAllSharesForHandoff(t *testing.T) {
	tmp := t.TempDir()
	shareDir := filepath.Join(tmp, "shared")
	if err := os.MkdirAll(shareDir, 0o755); err != nil {
		t.Fatal(err)
	}

	mgr := NewNCShareHostManager()
	defer mgr.Close()
	mgr.SetStoragePath(filepath.Join(tmp, "nc_shares.json"))

	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    shareDir,
		ShareKind:    NCShareKindWebLink,
		Permission:   NCSharePermRO,
		EnableTunnel: false,
		Persistent:   false,
	})
	if err != nil {
		t.Fatalf("CreateShare: %v", err)
	}
	if info.Persistent {
		t.Fatalf("expected non-persistent initially")
	}

	n, err := mgr.PersistAllSharesForHandoff()
	if err != nil || n != 1 {
		t.Fatalf("PersistAllSharesForHandoff = %d, %v", n, err)
	}

	mgr2 := NewNCShareHostManager()
	defer mgr2.Close()
	mgr2.SetStoragePath(filepath.Join(tmp, "nc_shares.json"))
	loaded, err := mgr2.LoadPersistentShares()
	if err != nil || len(loaded) != 1 || loaded[0].ShareID != info.ShareID {
		t.Fatalf("LoadPersistentShares after handoff = %v, %v", loaded, err)
	}
}
