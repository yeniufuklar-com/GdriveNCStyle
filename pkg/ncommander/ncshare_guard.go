package ncommander

import (
	"math"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const (
	NCShareErrIPBlocked    = "IP_BLOCKED"
	NCShareErrIPNotAllowed = "IP_NOT_ALLOWED"
	NCShareErrIPBanned     = "IP_BANNED"
	NCShareErrRateLimited  = "RATE_LIMITED"
)

// NCShareGuardConfig configures external HTTP access filtering, rate limiting, and brute-force IP bans.
type NCShareGuardConfig struct {
	RateLimitPerMin     int      `json:"rate_limit_per_min"`
	BruteForceThreshold int      `json:"brute_force_threshold"`
	BruteForceBanMin    int      `json:"brute_force_ban_min"`
	IPAllowlist         []string `json:"ip_allowlist,omitempty"`
	IPBlocklist         []string `json:"ip_blocklist,omitempty"`
}

// NCShareSecurityEvent describes a security-relevant access event on the NCShare HTTP server.
type NCShareSecurityEvent struct {
	Timestamp time.Time `json:"timestamp"`
	Kind      string    `json:"kind"` // "ip_banned", "ip_blocked", "ip_not_allowed", "rate_limited", "pin_locked", "path_traversal", "unauthorized"
	RemoteIP  string    `json:"remote_ip"`
	ShareID   string    `json:"share_id,omitempty"`
	Path      string    `json:"path,omitempty"`
	Detail    string    `json:"detail,omitempty"`
}

type ipBucket struct {
	tokens   float64
	lastSeen time.Time
}

type ipFailureWindow struct {
	count     int
	firstFail time.Time
}

// NCShareAccessGuard enforces CIDR allow/blocklists, per-IP token bucket rate limits,
// and automatic temporary IP bans after repeated authentication/traversal failures.
type NCShareAccessGuard struct {
	mu                  sync.Mutex
	rateLimitPerMin     int
	bruteForceThreshold int
	bruteForceBanDur    time.Duration
	allowlist           []netip.Prefix
	blocklist           []netip.Prefix
	buckets             map[string]*ipBucket
	failures            map[string]*ipFailureWindow
	bans                map[string]time.Time
	onSecurityEvent     func(NCShareSecurityEvent)
	nowFn               func() time.Time
}

const (
	guardMaxTrackedIPs = 10000
	guardFailureWindow = 10 * time.Minute
)

// NewNCShareAccessGuard creates a configured access guard.
func NewNCShareAccessGuard(cfg NCShareGuardConfig, onEvent func(NCShareSecurityEvent)) *NCShareAccessGuard {
	g := &NCShareAccessGuard{
		buckets:         make(map[string]*ipBucket),
		failures:        make(map[string]*ipFailureWindow),
		bans:            make(map[string]time.Time),
		onSecurityEvent: onEvent,
		nowFn:           time.Now,
	}
	g.UpdateConfig(cfg)
	return g
}

// UpdateConfig atomically updates guard thresholds and IP/CIDR lists.
func (g *NCShareAccessGuard) UpdateConfig(cfg NCShareGuardConfig) {
	allow := parseCIDRPrefixes(cfg.IPAllowlist)
	block := parseCIDRPrefixes(cfg.IPBlocklist)

	rate := cfg.RateLimitPerMin
	if rate < 0 {
		rate = 0
	}
	thresh := cfg.BruteForceThreshold
	if thresh <= 0 {
		thresh = 10
	}
	banMin := cfg.BruteForceBanMin
	if banMin <= 0 {
		banMin = 15
	}

	g.mu.Lock()
	g.rateLimitPerMin = rate
	g.bruteForceThreshold = thresh
	g.bruteForceBanDur = time.Duration(banMin) * time.Minute
	g.allowlist = allow
	g.blocklist = block
	g.mu.Unlock()
}

// SetOnSecurityEvent sets the callback invoked when notable security events occur.
func (g *NCShareAccessGuard) SetOnSecurityEvent(cb func(NCShareSecurityEvent)) {
	g.mu.Lock()
	g.onSecurityEvent = cb
	g.mu.Unlock()
}

// ValidateIPRules returns any entries in items that cannot be parsed as an IP address or CIDR prefix.
func ValidateIPRules(items []string) []string {
	var invalid []string
	for _, raw := range items {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		if _, ok := parseIPOrCIDR(t); !ok {
			invalid = append(invalid, t)
		}
	}
	return invalid
}

func parseIPOrCIDR(raw string) (netip.Prefix, bool) {
	t := strings.TrimSpace(raw)
	if t == "" {
		return netip.Prefix{}, false
	}
	if pfx, err := netip.ParsePrefix(t); err == nil {
		addr := pfx.Addr().Unmap()
		bits := pfx.Bits()
		if pfx.Addr().Is4In6() && bits >= 96 {
			bits -= 96
		}
		return netip.PrefixFrom(addr, bits).Masked(), true
	}
	if addr, err := netip.ParseAddr(t); err == nil {
		u := addr.Unmap()
		return netip.PrefixFrom(u, u.BitLen()), true
	}
	return netip.Prefix{}, false
}

func parseCIDRPrefixes(items []string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(items))
	for _, raw := range items {
		if pfx, ok := parseIPOrCIDR(raw); ok {
			out = append(out, pfx)
		}
	}
	return out
}

func parseNormalizedAddr(ipStr string) (netip.Addr, string, bool) {
	clean := ExtractClientIP(strings.TrimSpace(ipStr))
	addr, err := netip.ParseAddr(clean)
	if err != nil {
		return netip.Addr{}, clean, false
	}
	u := addr.Unmap()
	return u, u.String(), true
}

func prefixContains(list []netip.Prefix, addr netip.Addr, ok bool) bool {
	if !ok || len(list) == 0 {
		return false
	}
	for _, pfx := range list {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

// CheckRequest evaluates whether remoteIP is permitted and within rate limits.
func (g *NCShareAccessGuard) CheckRequest(remoteIP string) (allowed bool, status int, code string, retryAfterSec int) {
	addr, normIP, ok := parseNormalizedAddr(remoteIP)
	now := g.nowFn()

	g.mu.Lock()
	blocklist := g.blocklist
	allowlist := g.allowlist
	rate := g.rateLimitPerMin
	cb := g.onSecurityEvent

	if prefixContains(blocklist, addr, ok) {
		g.mu.Unlock()
		if cb != nil {
			go cb(NCShareSecurityEvent{
				Timestamp: now,
				Kind:      "ip_blocked",
				RemoteIP:  normIP,
				Detail:    "IP blocked by blocklist",
			})
		}
		return false, http.StatusForbidden, NCShareErrIPBlocked, 0
	}

	if len(allowlist) > 0 && !prefixContains(allowlist, addr, ok) {
		g.mu.Unlock()
		if cb != nil {
			go cb(NCShareSecurityEvent{
				Timestamp: now,
				Kind:      "ip_not_allowed",
				RemoteIP:  normIP,
				Detail:    "IP not in allowlist",
			})
		}
		return false, http.StatusForbidden, NCShareErrIPNotAllowed, 0
	}

	if banUntil, banned := g.bans[normIP]; banned {
		if now.Before(banUntil) {
			rem := int(math.Ceil(banUntil.Sub(now).Seconds()))
			if rem < 1 {
				rem = 1
			}
			g.mu.Unlock()
			return false, http.StatusForbidden, NCShareErrIPBanned, rem
		}
		delete(g.bans, normIP)
	}

	if rate > 0 {
		if len(g.buckets) >= guardMaxTrackedIPs {
			g.pruneLocked(now)
		}
		b, exists := g.buckets[normIP]
		if !exists {
			b = &ipBucket{
				tokens:   float64(rate),
				lastSeen: now,
			}
			g.buckets[normIP] = b
		} else {
			elapsed := now.Sub(b.lastSeen).Seconds()
			if elapsed > 0 {
				b.tokens += elapsed * (float64(rate) / 60.0)
				if b.tokens > float64(rate) {
					b.tokens = float64(rate)
				}
				b.lastSeen = now
			}
		}

		if b.tokens < 1.0 {
			perSec := float64(rate) / 60.0
			waitSec := int(math.Ceil((1.0 - b.tokens) / perSec))
			if waitSec < 1 {
				waitSec = 1
			}
			g.mu.Unlock()
			if cb != nil {
				go cb(NCShareSecurityEvent{
					Timestamp: now,
					Kind:      "rate_limited",
					RemoteIP:  normIP,
					Detail:    "rate limit exceeded",
				})
			}
			return false, http.StatusTooManyRequests, NCShareErrRateLimited, waitSec
		}
		b.tokens -= 1.0
	}

	g.mu.Unlock()
	return true, http.StatusOK, "", 0
}

// RecordSecurityFailure records a failed auth/PIN/traversal event and triggers an IP ban if the threshold is reached.
func (g *NCShareAccessGuard) RecordSecurityFailure(remoteIP, kind, shareID, reqPath, detail string) bool {
	_, normIP, _ := parseNormalizedAddr(remoteIP)
	if normIP == "" {
		return false
	}
	now := g.nowFn()

	g.mu.Lock()
	if len(g.failures) >= guardMaxTrackedIPs {
		g.pruneLocked(now)
	}

	bannedNow := false
	switch kind {
	case "unauthorized", "invalid_pin", "pin_locked", "path_traversal":
		rec, exists := g.failures[normIP]
		if !exists || now.Sub(rec.firstFail) > guardFailureWindow {
			rec = &ipFailureWindow{count: 1, firstFail: now}
			g.failures[normIP] = rec
		} else {
			rec.count++
		}
		if g.bruteForceThreshold > 0 && rec.count >= g.bruteForceThreshold {
			g.bans[normIP] = now.Add(g.bruteForceBanDur)
			delete(g.failures, normIP)
			bannedNow = true
		}
	}
	cb := g.onSecurityEvent
	banMin := int(g.bruteForceBanDur.Minutes())
	g.mu.Unlock()

	if cb != nil {
		if kind == "pin_locked" || kind == "path_traversal" || kind == "unauthorized" || kind == "invalid_pin" {
			go cb(NCShareSecurityEvent{
				Timestamp: now,
				Kind:      kind,
				RemoteIP:  normIP,
				ShareID:   shareID,
				Path:      reqPath,
				Detail:    detail,
			})
		}
		if bannedNow {
			go cb(NCShareSecurityEvent{
				Timestamp: now,
				Kind:      "ip_banned",
				RemoteIP:  normIP,
				ShareID:   shareID,
				Path:      reqPath,
				Detail:    strings.TrimSpace(detail) + " (banned for " + itoa(banMin) + "m)",
			})
		}
	}

	return bannedNow
}

// BannedIPCount returns the number of currently active IP bans.
func (g *NCShareAccessGuard) BannedIPCount() int {
	now := g.nowFn()
	g.mu.Lock()
	defer g.mu.Unlock()
	count := 0
	for ip, until := range g.bans {
		if now.Before(until) {
			count++
		} else {
			delete(g.bans, ip)
		}
	}
	return count
}

// UnbanIP removes an active IP ban.
func (g *NCShareAccessGuard) UnbanIP(remoteIP string) {
	_, normIP, _ := parseNormalizedAddr(remoteIP)
	g.mu.Lock()
	delete(g.bans, normIP)
	delete(g.failures, normIP)
	g.mu.Unlock()
}

func (g *NCShareAccessGuard) pruneLocked(now time.Time) {
	for ip, until := range g.bans {
		if !now.Before(until) {
			delete(g.bans, ip)
		}
	}
	for ip, fw := range g.failures {
		if now.Sub(fw.firstFail) > guardFailureWindow {
			delete(g.failures, ip)
		}
	}
	for ip, b := range g.buckets {
		if now.Sub(b.lastSeen) > 10*time.Minute {
			delete(g.buckets, ip)
		}
	}
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// ExtractTrustedClientIP resolves the client IP, honoring proxy headers only when
// the direct peer connection comes from loopback (local tunnel forwarder).
func ExtractTrustedClientIP(r *http.Request) string {
	return extractWebClientIP(r)
}
