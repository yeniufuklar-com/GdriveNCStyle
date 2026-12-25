package ncommander

import (
	"archive/zip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/fsutil"
)

// ---------------------------------------------------------
// Web Link Route Dispatcher (/d/<shareID>[/raw|/zip])
// ---------------------------------------------------------

func (m *NCShareHostManager) handleWebLink(w http.ResponseWriter, r *http.Request, cleanPath string) {
	trimmed := strings.TrimPrefix(cleanPath, "/d")
	trimmed = strings.TrimPrefix(trimmed, "/")
	if trimmed == "" {
		writeWebErrorPage(w, http.StatusNotFound, "Link Bulunamadı", "Geçersiz veya eksik paylaşım bağlantısı.")
		return
	}

	parts := strings.Split(trimmed, "/")
	shareID := parts[0]
	var subRoute string
	if len(parts) == 2 {
		subRoute = parts[1]
	} else if len(parts) > 2 {
		writeWebErrorPage(w, http.StatusNotFound, "Sayfa Bulunamadı", "İstenen bağlantı yolu geçersiz.")
		return
	}

	m.mu.RLock()
	inst := m.shares[shareID]
	m.mu.RUnlock()

	token := strings.TrimSpace(r.URL.Query().Get("t"))
	if token == "" {
		token = strings.TrimSpace(r.URL.Query().Get("token"))
	}
	if token == "" {
		if c, err := r.Cookie(webLinkTokenCookieName(shareID)); err == nil {
			token = strings.TrimSpace(c.Value)
		}
	}

	if inst == nil {
		if archived, ok := m.findArchivedWebLink(shareID, token); ok {
			switch archived.ArchiveReason {
			case NCWebLinkArchiveReasonExpired:
				writeWebErrorPage(w, http.StatusGone, "Bağlantı Süresi Doldu", "Bu indirme bağlantısının geçerlilik süresi sona ermiştir.")
			case NCWebLinkArchiveReasonLimitReached:
				writeWebErrorPage(
					w,
					http.StatusGone,
					"İndirme Limiti Doldu",
					fmt.Sprintf("Bu paylaşım bağlantısı maksimum indirme sayısına ulaştı (%d/%d).", archived.DownloadCount, archived.MaxDownloads),
				)
			default:
				writeWebErrorPage(w, http.StatusGone, "Paylaşım Sonlandırıldı", "Bu indirme bağlantısı sahibi tarafından sonlandırılmıştır.")
			}
			return
		}
		writeWebErrorPage(w, http.StatusNotFound, "Paylaşım Bulunamadı", "Bu indirme bağlantısı kaldırılmış, süresi dolmuş veya geçersiz.")
		return
	}

	snap := inst.GetSettingsSnapshot()
	if snap.ShareKind != NCShareKindWebLink {
		writeWebErrorPage(w, http.StatusNotFound, "Paylaşım Bulunamadı", "Bu bağlantı tarayıcı indirmesi için etkin değil.")
		return
	}

	// Authenticate token from ?t=, ?token=, or session cookie
	if len(token) == 0 || subtle.ConstantTimeCompare([]byte(token), []byte(inst.Token)) != 1 {
		m.recordSecurityFailure(extractWebClientIP(r), "unauthorized", inst.ShareID, cleanPath, "invalid or missing weblink token")
		writeWebErrorPage(w, http.StatusForbidden, "Erişim Reddedildi", "Paylaşım anahtarı geçersiz veya eksik.")
		return
	}

	// Check expiration
	if snap.ExpiresAt != nil && time.Now().After(*snap.ExpiresAt) {
		go m.SweepExpiredWebLinks()
		writeWebErrorPage(w, http.StatusGone, "Bağlantı Süresi Doldu", "Bu indirme bağlantısının geçerlilik süresi sona ermiştir.")
		return
	}

	// Check download limit (folder shares allow visitors with an active 2-hour session pass)
	if snap.MaxDownloads > 0 && snap.DownloadCount >= snap.MaxDownloads {
		sid := readWebLinkSessionID(r, inst.ShareID)
		hasPass := false
		if !snap.IsFile {
			hasPass, _ = hasValidSessionPass(inst, sid, time.Now())
		}
		if !hasPass {
			writeWebErrorPage(
				w,
				http.StatusGone,
				"İndirme Limiti Doldu",
				fmt.Sprintf("Bu paylaşım bağlantısı maksimum indirme sayısına ulaştı (%d/%d).", snap.DownloadCount, snap.MaxDownloads),
			)
			return
		}
	}

	// PIN Protection
	if snap.PINRequired {
		handled := m.enforceWebLinkPIN(w, r, inst, snap, token, subRoute)
		if !handled {
			return
		}
	}

	switch subRoute {
	case "":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeWebErrorPage(w, http.StatusMethodNotAllowed, "Geçersiz İstek", "Bu adres yalnızca GET isteklerini destekler.")
			return
		}
		m.handleWebLinkPage(w, r, inst, snap, token)
	case "raw":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeWebErrorPage(w, http.StatusMethodNotAllowed, "Geçersiz İstek", "Bu adres yalnızca GET isteklerini destekler.")
			return
		}
		m.handleWebLinkRaw(w, r, inst, snap)
	case "zip":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeWebErrorPage(w, http.StatusMethodNotAllowed, "Geçersiz İstek", "Bu adres yalnızca GET isteklerini destekler.")
			return
		}
		m.handleWebLinkZip(w, r, inst, snap)
	default:
		writeWebErrorPage(w, http.StatusNotFound, "Sayfa Bulunamadı", "İstenen indirme rotası geçersiz.")
	}
}

// ---------------------------------------------------------
// PIN Verification & Cookie Signing
// ---------------------------------------------------------

func webLinkTokenCookieName(shareID string) string {
	return "ncw_tok_" + shareID
}

func webLinkPINCookieName(shareID string) string {
	return "ncw_pin_" + shareID
}

func computeWebLinkPINProof(secretToken, shareID, pinHash string) string {
	mac := hmac.New(sha256.New, []byte(secretToken))
	_, _ = mac.Write([]byte(shareID + ":" + pinHash))
	return hex.EncodeToString(mac.Sum(nil))
}

func (m *NCShareHostManager) enforceWebLinkPIN(
	w http.ResponseWriter,
	r *http.Request,
	inst *NCShareHostInstance,
	snap NCShareSettingsSnapshot,
	token string,
	subRoute string,
) bool {
	expectedHash := snap.PINHash
	if expectedHash == "" {
		expectedHash = snap.PIN
	}
	expectedProof := computeWebLinkPINProof(inst.Token, inst.ShareID, expectedHash)

	// 1. Check valid signed cookie
	if c, err := r.Cookie(webLinkPINCookieName(inst.ShareID)); err == nil {
		if subtle.ConstantTimeCompare([]byte(c.Value), []byte(expectedProof)) == 1 {
			return true
		}
	}

	// 2. Allow header/query PIN (primarily for automated/non-interactive clients)
	directPIN := r.Header.Get(HeaderNCSharePIN)
	if directPIN == "" {
		directPIN = r.URL.Query().Get("pin")
	}
	if directPIN != "" {
		clientIP := extractWebClientIP(r)
		if err := VerifyPIN(clientIP, directPIN, expectedHash, snap.PINSalt, m.limiter); err == nil {
			setWebLinkCookies(w, r, inst.ShareID, token, expectedProof)
			return true
		} else if errors.Is(err, ErrPINLocked) {
			m.recordSecurityFailure(clientIP, "pin_locked", inst.ShareID, r.URL.Path, "weblink PIN locked")
			writeWebErrorPage(w, http.StatusTooManyRequests, "Çok Fazla Deneme", "Çok fazla hatalı PIN denemesi yaptınız. Lütfen biraz sonra tekrar deneyin.")
			return false
		}
		m.recordSecurityFailure(clientIP, "invalid_pin", inst.ShareID, r.URL.Path, "invalid weblink PIN")
		if subRoute != "" {
			writeWebErrorPage(w, http.StatusUnauthorized, "Hatalı PIN", "Girilen PIN kodu hatalı.")
			return false
		}
		writeWebPINPage(w, http.StatusUnauthorized, inst.ShareID, inst.Name, token, "Girilen PIN kodu hatalı.")
		return false
	}

	// 3. Handle POST form submission on /d/<shareID>
	if r.Method == http.MethodPost && subRoute == "" {
		if err := r.ParseForm(); err == nil {
			formPIN := r.FormValue("pin")
			clientIP := extractWebClientIP(r)
			if err := VerifyPIN(clientIP, formPIN, expectedHash, snap.PINSalt, m.limiter); err != nil {
				if errors.Is(err, ErrPINLocked) {
					m.recordSecurityFailure(clientIP, "pin_locked", inst.ShareID, r.URL.Path, "weblink form PIN locked")
					writeWebErrorPage(w, http.StatusTooManyRequests, "Çok Fazla Deneme", "Çok fazla hatalı PIN denemesi yaptınız. Lütfen biraz sonra tekrar deneyin.")
					return false
				}
				m.recordSecurityFailure(clientIP, "invalid_pin", inst.ShareID, r.URL.Path, "invalid weblink form PIN")
				writeWebPINPage(w, http.StatusUnauthorized, inst.ShareID, inst.Name, token, "PIN kodu hatalı. Lütfen tekrar deneyin.")
				return false
			}
			setWebLinkCookies(w, r, inst.ShareID, token, expectedProof)
			redirectURL := fmt.Sprintf("/d/%s?t=%s", url.PathEscape(inst.ShareID), url.QueryEscape(token))
			http.Redirect(w, r, redirectURL, http.StatusSeeOther)
			return false
		}
	}

	// 4. Reject raw/zip without PIN, or show PIN form on landing page
	if subRoute != "" {
		writeWebErrorPage(w, http.StatusUnauthorized, "PIN Gerekli", "Bu içeriği indirmek için önce PIN doğrulaması yapmalısınız.")
		return false
	}
	writeWebPINPage(w, http.StatusOK, inst.ShareID, inst.Name, token, "")
	return false
}

func setWebLinkCookies(w http.ResponseWriter, r *http.Request, shareID, token, pinProof string) {
	cookiePath := "/d/" + shareID
	secure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	http.SetCookie(w, &http.Cookie{
		Name:     webLinkPINCookieName(shareID),
		Value:    pinProof,
		Path:     cookiePath,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
		MaxAge:   3600 * 24,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     webLinkTokenCookieName(shareID),
		Value:    token,
		Path:     cookiePath,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
		MaxAge:   3600 * 24,
	})
}

// ---------------------------------------------------------
// Session Pass, Client IP & Range Download Credit Helpers
// ---------------------------------------------------------

func latestActiveSessionPass(passes map[string]time.Time, now time.Time) *time.Time {
	var latest time.Time
	for _, exp := range passes {
		if exp.After(now) && exp.After(latest) {
			latest = exp
		}
	}
	if latest.IsZero() {
		return nil
	}
	cp := latest
	return &cp
}

func cloneActiveSessionPasses(passes map[string]time.Time, now time.Time) map[string]time.Time {
	if len(passes) == 0 {
		return nil
	}
	var out map[string]time.Time
	for k, exp := range passes {
		if exp.After(now) {
			if out == nil {
				out = make(map[string]time.Time)
			}
			out[k] = exp
		}
	}
	return out
}

func webLinkSessionCookieName(shareID string) string {
	return "ncw_sid_" + shareID
}

func readWebLinkSessionID(r *http.Request, shareID string) string {
	if r == nil || shareID == "" {
		return ""
	}
	c, err := r.Cookie(webLinkSessionCookieName(shareID))
	if err != nil {
		return ""
	}
	val := strings.TrimSpace(c.Value)
	if val == "" || len(val) > 64 {
		return ""
	}
	return val
}

func setWebLinkSessionCookie(w http.ResponseWriter, r *http.Request, shareID, sid string, ttl time.Duration) {
	if w == nil || shareID == "" || sid == "" {
		return
	}
	secure := r != nil && (r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"))
	maxAge := int(ttl.Seconds())
	if maxAge <= 0 {
		maxAge = 3600 * 24
	}
	http.SetCookie(w, &http.Cookie{
		Name:     webLinkSessionCookieName(shareID),
		Value:    sid,
		Path:     "/d/" + shareID,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
		MaxAge:   maxAge,
	})
}

func hasValidSessionPass(inst *NCShareHostInstance, sid string, now time.Time) (bool, time.Time) {
	if inst == nil || sid == "" {
		return false, time.Time{}
	}
	inst.mu.RLock()
	defer inst.mu.RUnlock()
	if inst.IsFile || len(inst.SessionPasses) == 0 {
		return false, time.Time{}
	}
	exp, ok := inst.SessionPasses[sid]
	if ok && now.Before(exp) {
		return true, exp
	}
	return false, time.Time{}
}

func extractWebClientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	// A forwarded tailnet guest writes the headers itself; never consult them.
	if ip := forwardedGuestIP(r); ip != "" {
		return ip
	}
	direct := ExtractClientIP(r.RemoteAddr)
	if ip := net.ParseIP(direct); ip != nil && ip.IsLoopback() {
		if cfIP := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cfIP != "" {
			if parsed := net.ParseIP(ExtractClientIP(cfIP)); parsed != nil {
				return parsed.String()
			}
		}
		if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
			for _, part := range strings.Split(xff, ",") {
				cand := ExtractClientIP(strings.TrimSpace(part))
				if parsed := net.ParseIP(cand); parsed != nil {
					return parsed.String()
				}
			}
		}
		if realIP := strings.TrimSpace(r.Header.Get("X-Real-IP")); realIP != "" {
			if parsed := net.ParseIP(ExtractClientIP(realIP)); parsed != nil {
				return parsed.String()
			}
		}
	}
	return direct
}

// isCreditableDownloadRequest returns true when a request represents a fresh download initiation
// rather than an HTTP HEAD probe, a Range continuation/resume chunk (start > 0), or a tiny prefix probe (e.g. bytes=0-1).
func isCreditableDownloadRequest(r *http.Request, fileSize int64) bool {
	if r.Method == http.MethodHead {
		return false
	}
	rangeHdr := strings.TrimSpace(r.Header.Get("Range"))
	if rangeHdr == "" {
		return true
	}
	lower := strings.ToLower(rangeHdr)
	if !strings.HasPrefix(lower, "bytes=") {
		return false
	}
	spec := strings.TrimSpace(lower[len("bytes="):])
	if idx := strings.IndexByte(spec, ','); idx >= 0 {
		spec = strings.TrimSpace(spec[:idx])
	}
	dash := strings.IndexByte(spec, '-')
	if dash < 0 {
		return false
	}
	startStr := strings.TrimSpace(spec[:dash])
	endStr := strings.TrimSpace(spec[dash+1:])

	// Continuation chunks (e.g., bytes=1048576- or suffix bytes=-500) must not double-charge.
	if startStr != "0" {
		return false
	}
	// Open-ended bytes=0- is a full-file download request.
	if endStr == "" {
		return true
	}
	// Bounded range starting at 0: exclude only tiny header/sniff probes that don't span the full file;
	// count real chunked downloads and whole-file bounded ranges once.
	endVal, err := strconv.ParseInt(endStr, 10, 64)
	if err != nil || endVal < 0 {
		return false
	}
	if endVal <= 1024 && (fileSize <= 0 || endVal < fileSize-1) {
		return false
	}
	return true
}

func summarizeUserAgent(ua string) string {
	raw := strings.TrimSpace(ua)
	if raw == "" {
		return "-"
	}
	low := strings.ToLower(raw)

	var browser string
	switch {
	case strings.Contains(low, "edg/") || strings.Contains(low, "edge/"):
		browser = "Edge"
	case strings.Contains(low, "opr/") || strings.Contains(low, "opera"):
		browser = "Opera"
	case strings.Contains(low, "firefox/"):
		browser = "Firefox"
	case strings.Contains(low, "chrome/") || strings.Contains(low, "crios/"):
		browser = "Chrome"
	case strings.Contains(low, "safari/"):
		browser = "Safari"
	case strings.Contains(low, "curl/"):
		browser = "curl"
	case strings.Contains(low, "wget/"):
		browser = "wget"
	default:
		if len(raw) > 28 {
			return raw[:28] + "…"
		}
		return raw
	}

	var osName string
	switch {
	case strings.Contains(low, "windows"):
		osName = "Windows"
	case strings.Contains(low, "android"):
		osName = "Android"
	case strings.Contains(low, "iphone") || strings.Contains(low, "ipad"):
		osName = "iOS"
	case strings.Contains(low, "mac os x") || strings.Contains(low, "macintosh"):
		osName = "macOS"
	case strings.Contains(low, "linux"):
		osName = "Linux"
	}

	if osName != "" {
		return browser + " / " + osName
	}
	return browser
}

func (m *NCShareHostManager) tryConsumeDownloadCredit(
	w http.ResponseWriter,
	r *http.Request,
	inst *NCShareHostInstance,
	relPath string,
	size int64,
) (allowed bool, count int, max int, expired bool) {
	now := time.Now()
	remoteIP := extractWebClientIP(r)
	uaSummary := summarizeUserAgent(r.UserAgent())
	sid := ""
	if !inst.IsFile {
		sid = readWebLinkSessionID(r, inst.ShareID)
	}

	var needSetCookieSID string
	sameSession := false

	inst.mu.Lock()
	if inst.ExpiresAt != nil && now.After(*inst.ExpiresAt) {
		count = inst.DownloadCount
		max = inst.MaxDownloads
		inst.mu.Unlock()
		return false, count, max, true
	}

	// Prune expired folder session passes
	for k, exp := range inst.SessionPasses {
		if !now.Before(exp) {
			delete(inst.SessionPasses, k)
		}
	}

	if !inst.IsFile {
		if sid != "" {
			if exp, ok := inst.SessionPasses[sid]; ok && now.Before(exp) {
				sameSession = true
			}
		}
		if !sameSession {
			if inst.MaxDownloads > 0 && inst.DownloadCount >= inst.MaxDownloads {
				count = inst.DownloadCount
				max = inst.MaxDownloads
				inst.mu.Unlock()
				return false, count, max, false
			}
			inst.DownloadCount++
			if sid == "" {
				sid = randHex(16)
				needSetCookieSID = sid
			}
			passExp := now.Add(DefaultWebLinkSessionPassTTL)
			if inst.ExpiresAt != nil && passExp.After(*inst.ExpiresAt) {
				passExp = *inst.ExpiresAt
			}
			if inst.SessionPasses == nil {
				inst.SessionPasses = make(map[string]time.Time)
			}
			inst.SessionPasses[sid] = passExp
		}
	} else {
		if inst.MaxDownloads > 0 && inst.DownloadCount >= inst.MaxDownloads {
			count = inst.DownloadCount
			max = inst.MaxDownloads
			inst.mu.Unlock()
			return false, count, max, false
		}
		inst.DownloadCount++
	}

	inst.activeDownloads++
	inst.Downloads = append(inst.Downloads, NCWebLinkDownloadEvent{
		Timestamp:   now,
		RemoteIP:    remoteIP,
		Path:        relPath,
		Size:        size,
		UserAgent:   uaSummary,
		SameSession: sameSession,
	})
	if len(inst.Downloads) > MaxWebLinkArchiveEntries {
		inst.Downloads = inst.Downloads[len(inst.Downloads)-MaxWebLinkArchiveEntries:]
	}
	count = inst.DownloadCount
	max = inst.MaxDownloads
	isPersistent := inst.Persistent
	shareID := inst.ShareID
	inst.mu.Unlock()

	if needSetCookieSID != "" && w != nil {
		setWebLinkSessionCookie(w, r, shareID, needSetCookieSID, 24*time.Hour)
	}

	if isPersistent {
		m.mu.Lock()
		_ = m.savePersistentSharesLocked()
		m.mu.Unlock()
	}

	m.activityBuffer.Add(NCShareActivityEvent{
		ShareID:   shareID,
		RemoteIP:  remoteIP,
		Action:    NCShareActionDownload,
		Status:    NCShareStatusStarted,
		Path:      relPath,
		Size:      size,
		Timestamp: now,
	})

	return true, count, max, false
}

func (m *NCShareHostManager) finishWebLinkDownload(inst *NCShareHostInstance) {
	if inst == nil {
		return
	}
	now := time.Now()
	var archiveReason string
	var shareID string

	inst.mu.Lock()
	if inst.activeDownloads > 0 {
		inst.activeDownloads--
	}
	if inst.activeDownloads == 0 && inst.ShareKind == NCShareKindWebLink {
		if inst.ExpiresAt != nil && now.After(*inst.ExpiresAt) {
			archiveReason = NCWebLinkArchiveReasonExpired
		} else if inst.MaxDownloads > 0 && inst.DownloadCount >= inst.MaxDownloads && latestActiveSessionPass(inst.SessionPasses, now) == nil {
			archiveReason = NCWebLinkArchiveReasonLimitReached
		}
	}
	shareID = inst.ShareID
	inst.mu.Unlock()

	if archiveReason != "" {
		m.archiveAndStopWebLink(shareID, archiveReason)
	}
}

// ---------------------------------------------------------
// HTML Page Handler (Single File & Folder Browser)
// ---------------------------------------------------------

type webLinkItemView struct {
	Name        string
	IsDir       bool
	SizeText    string
	ModTimeText string
	Href        string
}

type webLinkPageData struct {
	ShareID        string
	Name           string
	IsFile         bool
	Token          string
	SizeText       string
	RemainingText  string
	DownloadsText  string
	DownloadHref   string
	ZipHref        string
	SubPath        string
	ParentHref     string
	HasParent      bool
	Items          []webLinkItemView
	TotalFileCount int
}

func formatRemainingTimeText(expiresAt *time.Time) string {
	if expiresAt == nil {
		return "Süresiz"
	}
	rem := time.Until(*expiresAt)
	if rem <= 0 {
		return "Süresi doldu"
	}
	days := int(rem.Hours()) / 24
	hours := int(rem.Hours()) % 24
	mins := int(rem.Minutes()) % 60
	if days > 0 {
		return fmt.Sprintf("%d gün %d saat", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%d saat %d dk", hours, mins)
	}
	if mins > 0 {
		return fmt.Sprintf("%d dakika", mins)
	}
	return "1 dakikadan az"
}

func formatDownloadsText(count, max int) string {
	if max <= 0 {
		return fmt.Sprintf("Sınırsız (%d indirildi)", count)
	}
	rem := max - count
	if rem < 0 {
		rem = 0
	}
	return fmt.Sprintf("%d / %d hak kaldı", rem, max)
}

func summarizeFolderForWeb(rootDir string) (totalBytes int64, fileCount int) {
	const maxWalkEntries = 5000
	visited := 0
	_ = filepath.WalkDir(rootDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		visited++
		if visited > maxWalkEntries {
			return filepath.SkipAll
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.IsDir() {
			fileCount++
			if info, serr := d.Info(); serr == nil {
				totalBytes += info.Size()
			}
		}
		return nil
	})
	return totalBytes, fileCount
}

func (m *NCShareHostManager) handleWebLinkPage(
	w http.ResponseWriter,
	r *http.Request,
	inst *NCShareHostInstance,
	snap NCShareSettingsSnapshot,
	token string,
) {
	data := webLinkPageData{
		ShareID:       inst.ShareID,
		Name:          inst.Name,
		IsFile:        snap.IsFile,
		Token:         token,
		RemainingText: formatRemainingTimeText(snap.ExpiresAt),
		DownloadsText: formatDownloadsText(snap.DownloadCount, snap.MaxDownloads),
	}

	if snap.IsFile {
		fi, err := os.Stat(inst.LocalPath)
		if err != nil || fi.IsDir() {
			writeWebErrorPage(w, http.StatusNotFound, "Dosya Bulunamadı", "Paylaşılan dosya artık diskte mevcut değil.")
			return
		}
		data.SizeText = formatFileSize(fi.Size())
		data.DownloadHref = fmt.Sprintf("/d/%s/raw?t=%s", url.PathEscape(inst.ShareID), url.QueryEscape(token))
	} else {
		sub := strings.TrimSpace(r.URL.Query().Get("sub"))
		sub = strings.TrimPrefix(filepath.ToSlash(filepath.Clean("/"+sub)), "/")
		if sub == "." {
			sub = ""
		}

		safeDir, err := resolveSafeSharePath(inst.LocalPath, sub)
		if err != nil {
			m.recordSecurityFailure(extractWebClientIP(r), "path_traversal", inst.ShareID, sub, err.Error())
			writeWebErrorPage(w, http.StatusForbidden, "Geçersiz Klasör Yolu", "İstenen alt klasör yolu geçersiz.")
			return
		}
		dirInfo, err := os.Stat(safeDir)
		if err != nil || !dirInfo.IsDir() {
			writeWebErrorPage(w, http.StatusNotFound, "Klasör Bulunamadı", "İstenen klasör bulunamadı.")
			return
		}

		totalBytes, fileCount := summarizeFolderForWeb(inst.LocalPath)
		data.SizeText = formatFileSize(totalBytes)
		data.TotalFileCount = fileCount
		data.ZipHref = fmt.Sprintf("/d/%s/zip?t=%s", url.PathEscape(inst.ShareID), url.QueryEscape(token))
		data.SubPath = sub

		sid := readWebLinkSessionID(r, inst.ShareID)
		if sid == "" {
			sid = randHex(16)
			setWebLinkSessionCookie(w, r, inst.ShareID, sid, 24*time.Hour)
		} else if hasPass, passExp := hasValidSessionPass(inst, sid, time.Now()); hasPass {
			data.DownloadsText = fmt.Sprintf("Aktif oturum (%s) • %s", formatRemainingTimeText(&passExp), formatDownloadsText(snap.DownloadCount, snap.MaxDownloads))
		}

		if sub != "" {
			data.HasParent = true
			parentRel := ""
			if idx := strings.LastIndex(sub, "/"); idx > 0 {
				parentRel = sub[:idx]
			}
			if parentRel == "" {
				data.ParentHref = fmt.Sprintf("/d/%s?t=%s", url.PathEscape(inst.ShareID), url.QueryEscape(token))
			} else {
				data.ParentHref = fmt.Sprintf("/d/%s?t=%s&sub=%s", url.PathEscape(inst.ShareID), url.QueryEscape(token), url.QueryEscape(parentRel))
			}
		}

		entries, err := os.ReadDir(safeDir)
		if err == nil {
			sort.Slice(entries, func(i, j int) bool {
				di, dj := entries[i].IsDir(), entries[j].IsDir()
				if di != dj {
					return di
				}
				return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
			})
			for _, ent := range entries {
				// Skip symlinks for safety
				if ent.Type()&os.ModeSymlink != 0 {
					continue
				}
				info, ierr := ent.Info()
				if ierr != nil {
					continue
				}
				relChild := ent.Name()
				if sub != "" {
					relChild = sub + "/" + ent.Name()
				}
				item := webLinkItemView{
					Name:        ent.Name(),
					IsDir:       ent.IsDir(),
					ModTimeText: info.ModTime().Format("2006-01-02 15:04"),
				}
				if ent.IsDir() {
					item.SizeText = "Klasör"
					item.Href = fmt.Sprintf("/d/%s?t=%s&sub=%s", url.PathEscape(inst.ShareID), url.QueryEscape(token), url.QueryEscape(relChild))
				} else {
					item.SizeText = formatFileSize(info.Size())
					item.Href = fmt.Sprintf("/d/%s/raw?t=%s&path=%s", url.PathEscape(inst.ShareID), url.QueryEscape(token), url.QueryEscape(relChild))
				}
				data.Items = append(data.Items, item)
			}
		}
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_ = webLinkPageTmpl.Execute(w, data)
}

// ---------------------------------------------------------
// Raw File Download Handler (/d/<shareID>/raw)
// ---------------------------------------------------------

func setAttachmentHeaders(w http.ResponseWriter, fileName string) {
	escaped := url.PathEscape(fileName)
	asciiFallback := strings.Map(func(r rune) rune {
		if r < 32 || r > 126 || r == '"' || r == '\\' || r == ';' {
			return '_'
		}
		return r
	}, fileName)
	if asciiFallback == "" {
		asciiFallback = "download"
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, asciiFallback, escaped))
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Cache-Control", "no-store")
}

func (m *NCShareHostManager) handleWebLinkRaw(
	w http.ResponseWriter,
	r *http.Request,
	inst *NCShareHostInstance,
	snap NCShareSettingsSnapshot,
) {
	var safePath string
	var relPath string

	if snap.IsFile {
		safePath = inst.LocalPath
		relPath = "/" + filepath.Base(inst.LocalPath)
	} else {
		rel := strings.TrimSpace(r.URL.Query().Get("path"))
		if rel == "" {
			writeWebErrorPage(w, http.StatusBadRequest, "Dosya Belirtilmedi", "İndirilecek dosya yolu belirtilmedi.")
			return
		}
		resolved, err := resolveSafeSharePath(inst.LocalPath, rel)
		if err != nil {
			m.recordSecurityFailure(extractWebClientIP(r), "path_traversal", inst.ShareID, rel, err.Error())
			writeWebErrorPage(w, http.StatusForbidden, "Geçersiz Yol", "İstenen dosya yoluna erişim engellendi.")
			return
		}
		safePath = resolved
		relPath = rel
	}

	f, err := os.Open(safePath)
	if err != nil {
		if os.IsNotExist(err) {
			writeWebErrorPage(w, http.StatusNotFound, "Dosya Bulunamadı", "İstenen dosya diskte bulunamadı.")
			return
		}
		writeWebErrorPage(w, http.StatusInternalServerError, "Dosya Okunamadı", "Dosya açılırken bir hata oluştu.")
		return
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil || fi.IsDir() || !fi.Mode().IsRegular() {
		writeWebErrorPage(w, http.StatusBadRequest, "Geçersiz Hedef", "Seçilen öğe indirilebilir bir dosya değil.")
		return
	}

	ctx, xfer, ok := inst.beginTransfer(w, r, "", relPath, false)
	if !ok {
		writeWebErrorPage(w, http.StatusGone, "Paylaşım Sonlandırıldı", "Bu indirme bağlantısı sahibi tarafından sonlandırılmıştır.")
		return
	}
	defer inst.endTransfer(xfer)

	credited := isCreditableDownloadRequest(r, fi.Size())
	if credited {
		allowed, count, max, expired := m.tryConsumeDownloadCredit(w, r, inst, relPath, fi.Size())
		if expired {
			go m.SweepExpiredWebLinks()
			writeWebErrorPage(w, http.StatusGone, "Bağlantı Süresi Doldu", "Bu indirme bağlantısının geçerlilik süresi sona ermiştir.")
			return
		}
		if !allowed {
			writeWebErrorPage(
				w,
				http.StatusGone,
				"İndirme Limiti Doldu",
				fmt.Sprintf("Bu paylaşım bağlantısı maksimum indirme sayısına ulaştı (%d/%d).", count, max),
			)
			return
		}
		defer m.finishWebLinkDownload(inst)
	}

	setAttachmentHeaders(w, fi.Name())
	w.Header().Set("Content-Type", "application/octet-stream")
	crs := &contextReadSeeker{ctx: ctx, r: f}
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), crs)

	if credited && ctx.Err() == nil {
		m.activityBuffer.Add(NCShareActivityEvent{
			ShareID:   inst.ShareID,
			RemoteIP:  extractWebClientIP(r),
			Action:    NCShareActionDownload,
			Status:    NCShareStatusCompleted,
			Path:      relPath,
			Size:      fi.Size(),
			Timestamp: time.Now(),
		})
	}
	if inst.endTransfer(xfer) {
		panic(http.ErrAbortHandler) // never end an aborted response as complete
	}
}

// ---------------------------------------------------------
// Streaming ZIP Folder Download Handler (/d/<shareID>/zip)
// ---------------------------------------------------------

func isPrecompressedExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".zip", ".gz", ".tgz", ".bz2", ".xz", ".7z", ".rar",
		".jpg", ".jpeg", ".png", ".webp", ".gif",
		".mp4", ".mkv", ".avi", ".mov", ".webm",
		".mp3", ".aac", ".ogg", ".flac", ".pdf":
		return true
	default:
		return false
	}
}

func (m *NCShareHostManager) handleWebLinkZip(
	w http.ResponseWriter,
	r *http.Request,
	inst *NCShareHostInstance,
	snap NCShareSettingsSnapshot,
) {
	if snap.IsFile {
		writeWebErrorPage(w, http.StatusBadRequest, "ZIP Desteklenmiyor", "ZIP indirme yalnızca paylaşılan klasörler için kullanılabilir.")
		return
	}

	fi, err := os.Stat(inst.LocalPath)
	if err != nil || !fi.IsDir() {
		writeWebErrorPage(w, http.StatusNotFound, "Klasör Bulunamadı", "Paylaşılan klasör artık diskte mevcut değil.")
		return
	}

	zipName := inst.Name
	if zipName == "" {
		zipName = filepath.Base(inst.LocalPath)
	}
	if !strings.HasSuffix(strings.ToLower(zipName), ".zip") {
		zipName += ".zip"
	}

	if r.Method == http.MethodHead {
		setAttachmentHeaders(w, zipName)
		w.Header().Set("Content-Type", "application/zip")
		w.WriteHeader(http.StatusOK)
		return
	}

	ctx, xfer, ok := inst.beginTransfer(w, r, "", "/"+zipName, false)
	if !ok {
		writeWebErrorPage(w, http.StatusGone, "Paylaşım Sonlandırıldı", "Bu indirme bağlantısı sahibi tarafından sonlandırılmıştır.")
		return
	}
	defer inst.endTransfer(xfer)

	totalBytes, _ := summarizeFolderForWeb(inst.LocalPath)
	allowed, count, max, expired := m.tryConsumeDownloadCredit(w, r, inst, "/"+zipName, totalBytes)
	if expired {
		go m.SweepExpiredWebLinks()
		writeWebErrorPage(w, http.StatusGone, "Bağlantı Süresi Doldu", "Bu indirme bağlantısının geçerlilik süresi sona ermiştir.")
		return
	}
	if !allowed {
		writeWebErrorPage(
			w,
			http.StatusGone,
			"İndirme Limiti Doldu",
			fmt.Sprintf("Bu paylaşım bağlantısı maksimum indirme sayısına ulaştı (%d/%d).", count, max),
		)
		return
	}
	defer m.finishWebLinkDownload(inst)

	setAttachmentHeaders(w, zipName)
	w.Header().Set("Content-Type", "application/zip")
	w.WriteHeader(http.StatusOK)

	zw := zip.NewWriter(w)
	buf := make([]byte, 64*1024)

	walkErr := filepath.WalkDir(inst.LocalPath, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if p == inst.LocalPath {
			return nil
		}
		// Never follow symlinks outside root
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(inst.LocalPath, p)
		if err != nil {
			return nil
		}
		zipRel := filepath.ToSlash(rel)
		if zipRel == "." || strings.HasPrefix(zipRel, "../") {
			return nil
		}

		info, err := d.Info()
		if err != nil {
			return nil
		}

		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return nil
		}
		header.Name = zipRel
		if d.IsDir() {
			if !strings.HasSuffix(header.Name, "/") {
				header.Name += "/"
			}
			header.Method = zip.Store
			_, err = zw.CreateHeader(header)
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if isPrecompressedExt(info.Name()) {
			header.Method = zip.Store
		} else {
			header.Method = zip.Deflate
		}

		entryWriter, err := zw.CreateHeader(header)
		if err != nil {
			return err
		}
		file, err := os.Open(p)
		if err != nil {
			return nil
		}
		_, copyErr := io.CopyBuffer(entryWriter, &contextReader{ctx: ctx, r: file}, buf)
		_ = file.Close()
		return copyErr
	})

	_ = zw.Close()

	if walkErr == nil && ctx.Err() == nil {
		m.activityBuffer.Add(NCShareActivityEvent{
			ShareID:   inst.ShareID,
			RemoteIP:  extractWebClientIP(r),
			Action:    NCShareActionDownload,
			Status:    NCShareStatusCompleted,
			Path:      "/" + zipName,
			Size:      totalBytes,
			Timestamp: time.Now(),
		})
	}
	if inst.endTransfer(xfer) {
		panic(http.ErrAbortHandler) // otherwise the chunked ZIP ends cleanly
	}
}

// ---------------------------------------------------------
// Self-Contained HTML Templates
// ---------------------------------------------------------

func writeWebErrorPage(w http.ResponseWriter, status int, title, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = webErrorTmpl.Execute(w, struct {
		Status  int
		Title   string
		Message string
	}{
		Status:  status,
		Title:   title,
		Message: message,
	})
}

func writeWebPINPage(w http.ResponseWriter, status int, shareID, name, token, errMsg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = webPINTmpl.Execute(w, struct {
		ShareID string
		Name    string
		Token   string
		Error   string
	}{
		ShareID: shareID,
		Name:    name,
		Token:   token,
		Error:   errMsg,
	})
}

const webSharedCSS = `
:root { color-scheme: light dark; --bg: #0f172a; --card: #1e293b; --border: #334155; --text: #f8fafc; --muted: #94a3b8; --accent: #3b82f6; --accent-hover: #2563eb; --danger: #ef4444; --row-hover: rgba(255,255,255,0.04); }
@media (prefers-color-scheme: light) {
  :root { --bg: #f1f5f9; --card: #ffffff; --border: #e2e8f0; --text: #0f172a; --muted: #64748b; --accent: #2563eb; --accent-hover: #1d4ed8; --danger: #dc2626; --row-hover: #f8fafc; }
}
* { box-sizing: border-box; }
body { margin: 0; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif; background: var(--bg); color: var(--text); min-height: 100vh; display: flex; align-items: center; justify-content: center; padding: 24px 16px; }
.card { width: 100%; max-width: 720px; background: var(--card); border: 1px solid var(--border); border-radius: 14px; padding: 26px; box-shadow: 0 20px 45px rgba(0,0,0,0.22); }
.narrow { max-width: 440px; text-align: center; }
.header { display: flex; align-items: flex-start; justify-content: space-between; gap: 16px; flex-wrap: wrap; border-bottom: 1px solid var(--border); padding-bottom: 16px; margin-bottom: 18px; }
.title-wrap { display: flex; align-items: center; gap: 12px; min-width: 0; }
.icon { font-size: 30px; line-height: 1; }
h1 { margin: 0; font-size: 19px; word-break: break-word; }
.meta { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 8px; }
.pill { display: inline-flex; align-items: center; gap: 5px; font-size: 12px; padding: 4px 10px; border-radius: 999px; border: 1px solid var(--border); color: var(--muted); }
.btn { display: inline-flex; align-items: center; justify-content: center; gap: 8px; background: var(--accent); color: #fff; border: none; border-radius: 9px; padding: 11px 18px; font-size: 14px; font-weight: 600; text-decoration: none; cursor: pointer; transition: background 0.15s; }
.btn:hover { background: var(--accent-hover); }
.btn-sm { padding: 6px 12px; font-size: 12.5px; border-radius: 7px; }
.subpath { font-size: 12.5px; color: var(--muted); margin-bottom: 10px; word-break: break-all; }
table { width: 100%; border-collapse: collapse; margin-top: 10px; font-size: 13.5px; }
th, td { text-align: left; padding: 10px 8px; border-bottom: 1px solid var(--border); }
th { font-size: 12px; color: var(--muted); font-weight: 600; }
tr:hover td { background: var(--row-hover); }
.name-link { color: var(--text); text-decoration: none; font-weight: 500; word-break: break-word; }
.name-link:hover { text-decoration: underline; }
.muted { color: var(--muted); font-size: 12.5px; white-space: nowrap; }
.right { text-align: right; }
.input { width: 100%; padding: 10px 12px; border-radius: 8px; border: 1px solid var(--border); background: var(--bg); color: var(--text); font-size: 15px; margin: 14px 0; }
.err { color: var(--danger); font-size: 13px; margin-bottom: 10px; }
.footer { margin-top: 16px; font-size: 11.5px; color: var(--muted); text-align: center; }
`

var webLinkPageTmpl = template.Must(template.New("weblink_page").Parse(`<!DOCTYPE html>
<html lang="tr">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>{{.Name}} — NCommander İndirme</title>
  <style>` + webSharedCSS + `</style>
</head>
<body>
  <div class="card">
    <div class="header">
      <div>
        <div class="title-wrap">
          <span class="icon">{{if .IsFile}}📄{{else}}📁{{end}}</span>
          <h1>{{.Name}}</h1>
        </div>
        <div class="meta">
          <span class="pill">💾 {{.SizeText}}</span>
          {{if not .IsFile}}<span class="pill">📦 {{.TotalFileCount}} dosya</span>{{end}}
          <span class="pill">⏳ {{.RemainingText}}</span>
          <span class="pill">⬇️ {{.DownloadsText}}</span>
        </div>
      </div>
      {{if .IsFile}}
        <a class="btn" href="{{.DownloadHref}}">⬇️ Dosyayı İndir</a>
      {{else}}
        <a class="btn" href="{{.ZipHref}}">📦 Tümünü ZIP Olarak İndir</a>
      {{end}}
    </div>

    {{if not .IsFile}}
      {{if .SubPath}}<div class="subpath">Konum: /{{.SubPath}}</div>{{end}}
      <table>
        <thead>
          <tr>
            <th>Ad</th>
            <th>Boyut</th>
            <th>Değiştirilme</th>
            <th class="right">İşlem</th>
          </tr>
        </thead>
        <tbody>
          {{if .HasParent}}
            <tr>
              <td colspan="4"><a class="name-link" href="{{.ParentHref}}">⬆️ .. (Üst Klasör)</a></td>
            </tr>
          {{end}}
          {{range .Items}}
            <tr>
              <td>
                {{if .IsDir}}📁{{else}}📄{{end}}
                <a class="name-link" href="{{.Href}}">{{.Name}}</a>
              </td>
              <td class="muted">{{.SizeText}}</td>
              <td class="muted">{{.ModTimeText}}</td>
              <td class="right">
                {{if .IsDir}}
                  <a class="btn btn-sm" href="{{.Href}}">Aç</a>
                {{else}}
                  <a class="btn btn-sm" href="{{.Href}}">⬇️ İndir</a>
                {{end}}
              </td>
            </tr>
          {{else}}
            <tr><td colspan="4" class="muted" style="text-align:center; padding: 20px;">Bu klasör boş.</td></tr>
          {{end}}
        </tbody>
      </table>
    {{end}}
    <div class="footer">NCommander Web Link ile paylaşıldı</div>
  </div>
</body>
</html>`))

var webPINTmpl = template.Must(template.New("weblink_pin").Parse(`<!DOCTYPE html>
<html lang="tr">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>PIN Gerekli — {{.Name}}</title>
  <style>` + webSharedCSS + `</style>
</head>
<body>
  <div class="card narrow">
    <div style="font-size: 36px; margin-bottom: 10px;">🔒</div>
    <h1>{{.Name}}</h1>
    <p class="muted" style="margin-top: 8px;">Bu indirme bağlantısı PIN kodu ile korunmaktadır.</p>
    {{if .Error}}<div class="err">{{.Error}}</div>{{end}}
    <form method="POST" action="/d/{{.ShareID}}?t={{.Token}}">
      <input class="input" type="password" name="pin" placeholder="PIN kodunu girin" autofocus required />
      <button class="btn" style="width: 100%;" type="submit">Kilidi Aç</button>
    </form>
  </div>
</body>
</html>`))

var webErrorTmpl = template.Must(template.New("weblink_err").Parse(`<!DOCTYPE html>
<html lang="tr">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>{{.Title}}</title>
  <style>` + webSharedCSS + `</style>
</head>
<body>
  <div class="card narrow">
    <div style="font-size: 38px; margin-bottom: 10px;">⚠️</div>
    <h1>{{.Title}}</h1>
    <p class="muted" style="white-space: normal; margin-top: 10px; line-height: 1.5;">{{.Message}}</p>
    <div class="footer">HTTP {{.Status}}</div>
  </div>
</body>
</html>`))

// ---------------------------------------------------------
// Web Link Archive Storage, Sweep, Extend & Reactivate
// ---------------------------------------------------------

func archiveEntryFromInstance(inst *NCShareHostInstance, reason string, archivedAt time.Time) NCWebLinkArchiveEntry {
	inst.mu.RLock()
	defer inst.mu.RUnlock()

	var dlCopy []NCWebLinkDownloadEvent
	if len(inst.Downloads) > 0 {
		dlCopy = make([]NCWebLinkDownloadEvent, len(inst.Downloads))
		copy(dlCopy, inst.Downloads)
	}
	return NCWebLinkArchiveEntry{
		ShareID:       inst.ShareID,
		Token:         inst.Token,
		LocalPath:     inst.LocalPath,
		Name:          inst.Name,
		IsFile:        inst.IsFile,
		WebURL:        inst.WebURL,
		UseTunnel:     inst.UseTunnel,
		PINHash:       inst.PINHash,
		PINSalt:       inst.PINSalt,
		PINRequired:   inst.PINRequired,
		CreatedAt:     inst.CreatedAt,
		ExpiresAt:     inst.ExpiresAt,
		ArchivedAt:    archivedAt,
		ArchiveReason: reason,
		MaxDownloads:  inst.MaxDownloads,
		DownloadCount: inst.DownloadCount,
		Downloads:     dlCopy,
	}
}

func archiveEntryFromState(state NCShareState, reason string, archivedAt time.Time) NCWebLinkArchiveEntry {
	var dlCopy []NCWebLinkDownloadEvent
	if len(state.Downloads) > 0 {
		dlCopy = make([]NCWebLinkDownloadEvent, len(state.Downloads))
		copy(dlCopy, state.Downloads)
	}
	return NCWebLinkArchiveEntry{
		ShareID:       state.ID,
		Token:         state.Token,
		LocalPath:     state.LocalPath,
		Name:          state.Name,
		IsFile:        state.IsFile,
		UseTunnel:     state.UseTunnel,
		PINHash:       state.PINHash,
		PINSalt:       state.PINSalt,
		PINRequired:   state.PINRequired,
		CreatedAt:     state.CreatedAt,
		ExpiresAt:     state.ExpiresAt,
		ArchivedAt:    archivedAt,
		ArchiveReason: reason,
		MaxDownloads:  state.MaxDownloads,
		DownloadCount: state.DownloadCount,
		Downloads:     dlCopy,
	}
}

func (m *NCShareHostManager) archiveStoragePathLocked() string {
	if strings.TrimSpace(m.storagePath) != "" {
		return filepath.Join(filepath.Dir(m.storagePath), "nc_weblink_archive.json")
	}
	return appdir.Path("nc_weblink_archive.json")
}

func (m *NCShareHostManager) ensureWebLinkArchiveLoadedLocked() {
	if m.archiveLoaded {
		return
	}
	m.archiveLoaded = true
	target := m.archiveStoragePathLocked()
	data, err := os.ReadFile(target)
	if err != nil {
		return
	}
	var file NCWebLinkArchiveFile
	if err := json.Unmarshal(data, &file); err != nil {
		return
	}
	if len(file.Entries) > MaxWebLinkArchiveEntries {
		file.Entries = file.Entries[:MaxWebLinkArchiveEntries]
	}
	m.weblinkArchive = file.Entries
}

func (m *NCShareHostManager) saveWebLinkArchiveLocked() error {
	entries := m.weblinkArchive
	if entries == nil {
		entries = []NCWebLinkArchiveEntry{}
	}
	if len(entries) > MaxWebLinkArchiveEntries {
		entries = entries[:MaxWebLinkArchiveEntries]
	}
	data, err := json.MarshalIndent(NCWebLinkArchiveFile{
		Version: 1,
		Entries: entries,
	}, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(m.archiveStoragePathLocked(), data, 0600)
}

func (m *NCShareHostManager) appendWebLinkArchiveLocked(entry NCWebLinkArchiveEntry) {
	m.ensureWebLinkArchiveLoadedLocked()
	filtered := make([]NCWebLinkArchiveEntry, 0, len(m.weblinkArchive)+1)
	filtered = append(filtered, entry)
	for _, existing := range m.weblinkArchive {
		if existing.ShareID == entry.ShareID {
			continue
		}
		filtered = append(filtered, existing)
		if len(filtered) >= MaxWebLinkArchiveEntries {
			break
		}
	}
	m.weblinkArchive = filtered
	_ = m.saveWebLinkArchiveLocked()
}

func (m *NCShareHostManager) removeWebLinkArchiveLocked(shareID string) bool {
	m.ensureWebLinkArchiveLoadedLocked()
	idx := -1
	for i, ent := range m.weblinkArchive {
		if ent.ShareID == shareID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	m.weblinkArchive = append(m.weblinkArchive[:idx], m.weblinkArchive[idx+1:]...)
	_ = m.saveWebLinkArchiveLocked()
	return true
}

func (m *NCShareHostManager) findArchivedWebLink(shareID, token string) (NCWebLinkArchiveEntry, bool) {
	if shareID == "" || token == "" {
		return NCWebLinkArchiveEntry{}, false
	}
	m.mu.Lock()
	m.ensureWebLinkArchiveLoadedLocked()
	var found *NCWebLinkArchiveEntry
	for i := range m.weblinkArchive {
		if m.weblinkArchive[i].ShareID == shareID {
			cp := m.weblinkArchive[i]
			found = &cp
			break
		}
	}
	m.mu.Unlock()
	if found == nil {
		return NCWebLinkArchiveEntry{}, false
	}
	if subtle.ConstantTimeCompare([]byte(token), []byte(found.Token)) != 1 {
		return NCWebLinkArchiveEntry{}, false
	}
	return *found, true
}

func (m *NCShareHostManager) archiveAndStopWebLink(shareID, reason string) {
	m.mu.Lock()
	inst, exists := m.shares[shareID]
	if !exists || inst.ShareKind != NCShareKindWebLink {
		m.mu.Unlock()
		return
	}
	inst.mu.RLock()
	active := inst.activeDownloads
	inst.mu.RUnlock()
	if active > 0 {
		m.mu.Unlock()
		return
	}

	archivedInfo := inst.ToShareInfo()
	entry := archiveEntryFromInstance(inst, reason, time.Now())
	m.appendWebLinkArchiveLocked(entry)
	delete(m.shares, shareID)
	delete(m.sharesByToken, inst.Token)
	_ = m.savePersistentSharesLocked()

	tunnelMgr := inst.TunnelMgr
	var upnpPort int
	var upnpDel func(ctx context.Context, externalPort int, protocol string) error
	var delGen uint64
	if len(m.shares) == 0 && m.upnpMappedPort > 0 {
		upnpPort = m.upnpMappedPort
		upnpDel = m.upnpDeleteFunc
		m.upnpMappedPort = 0
		m.upnpGen++
		delGen = m.upnpGen
	}
	if tunnelMgr != nil || upnpPort > 0 {
		m.inFlight.Add(1)
		defer m.inFlight.Done()
	}
	m.mu.Unlock()

	if tunnelMgr != nil {
		_ = tunnelMgr.Stop()
	}
	if upnpPort > 0 && upnpDel != nil {
		m.deleteUPnPIfNotSuperseded(upnpPort, delGen, upnpDel)
	}

	m.activityBuffer.Add(NCShareActivityEvent{
		ShareID:   shareID,
		Action:    NCShareActionDisconnect,
		Status:    NCShareStatusCompleted,
		Path:      "/",
		Timestamp: time.Now(),
	})
	m.emitShareLifecycle("archived", archivedInfo, reason)
}

// SweepExpiredWebLinks moves expired or exhausted inactive Web Links into the persistent archive.
func (m *NCShareHostManager) SweepExpiredWebLinks() {
	now := time.Now()
	type targetArchive struct {
		shareID string
		reason  string
	}
	var targets []targetArchive

	m.mu.RLock()
	for id, inst := range m.shares {
		if inst.ShareKind != NCShareKindWebLink {
			continue
		}
		inst.mu.RLock()
		active := inst.activeDownloads
		expired := inst.ExpiresAt != nil && now.After(*inst.ExpiresAt)
		exhausted := inst.MaxDownloads > 0 && inst.DownloadCount >= inst.MaxDownloads
		hasActivePass := latestActiveSessionPass(inst.SessionPasses, now) != nil
		inst.mu.RUnlock()

		if active == 0 {
			if expired {
				targets = append(targets, targetArchive{shareID: id, reason: NCWebLinkArchiveReasonExpired})
			} else if exhausted && !hasActivePass {
				targets = append(targets, targetArchive{shareID: id, reason: NCWebLinkArchiveReasonLimitReached})
			}
		}
	}
	m.mu.RUnlock()

	for _, tgt := range targets {
		m.archiveAndStopWebLink(tgt.shareID, tgt.reason)
	}
}

// GetWebLinkDashboard returns all currently live Web Links and the historical Web Link archive.
func (m *NCShareHostManager) GetWebLinkDashboard() NCWebLinkDashboard {
	m.SweepExpiredWebLinks()

	m.mu.Lock()
	m.ensureWebLinkArchiveLoadedLocked()

	live := make([]NCShareInfo, 0)
	for _, inst := range m.shares {
		if inst.ShareKind == NCShareKindWebLink {
			live = append(live, inst.ToShareInfo())
		}
	}
	sort.Slice(live, func(i, j int) bool {
		return live[i].CreatedAt.After(live[j].CreatedAt)
	})

	archive := make([]NCWebLinkArchiveEntry, len(m.weblinkArchive))
	for i, ent := range m.weblinkArchive {
		if len(ent.Downloads) > 0 {
			dlCopy := make([]NCWebLinkDownloadEvent, len(ent.Downloads))
			copy(dlCopy, ent.Downloads)
			ent.Downloads = dlCopy
		}
		archive[i] = ent
	}
	m.mu.Unlock()

	return NCWebLinkDashboard{
		Live:    live,
		Archive: archive,
	}
}

// ExtendWebLink extends the expiration time and/or increases the download limit of an active Web Link.
func (m *NCShareHostManager) ExtendWebLink(shareID string, req NCWebLinkExtendRequest) (*NCShareInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	inst, exists := m.shares[shareID]
	if !exists || inst.ShareKind != NCShareKindWebLink {
		return nil, errors.New("canlı tarayıcı indirme linki bulunamadı")
	}

	now := time.Now()
	inst.mu.Lock()
	if req.SetUnlimitedExpiry {
		inst.ExpiresAt = nil
	} else if req.AddMinutes > 0 {
		base := now
		if inst.ExpiresAt != nil && inst.ExpiresAt.After(now) {
			base = *inst.ExpiresAt
		}
		newExp := base.Add(time.Duration(req.AddMinutes) * time.Minute)
		inst.ExpiresAt = &newExp
	}

	if req.SetUnlimitedDownloads {
		inst.MaxDownloads = 0
	} else if req.AddDownloads > 0 {
		if inst.MaxDownloads > 0 {
			inst.MaxDownloads += req.AddDownloads
		} else {
			inst.MaxDownloads = inst.DownloadCount + req.AddDownloads
		}
	}
	isPersistent := inst.Persistent
	inst.mu.Unlock()

	if isPersistent {
		_ = m.savePersistentSharesLocked()
	}

	info := inst.ToShareInfo()
	return &info, nil
}

// ReactivateWebLink restores an archived Web Link with its original ShareID/Token,
// resetting the download counter (4 downloads) and granting a fresh 24-hour expiration.
func (m *NCShareHostManager) ReactivateWebLink(shareID string) (*NCShareInfo, error) {
	m.mu.Lock()
	if m.closed || m.ctx.Err() != nil {
		err := m.closedErr()
		m.mu.Unlock()
		return nil, err
	}
	if existing, ok := m.shares[shareID]; ok && existing.ShareKind == NCShareKindWebLink {
		m.mu.Unlock()
		info := existing.ToShareInfo()
		return &info, nil
	}
	m.ensureWebLinkArchiveLoadedLocked()
	var archived *NCWebLinkArchiveEntry
	for i := range m.weblinkArchive {
		if m.weblinkArchive[i].ShareID == shareID {
			cp := m.weblinkArchive[i]
			archived = &cp
			break
		}
	}
	if archived == nil {
		m.mu.Unlock()
		return nil, errors.New("arşivde bu kimlikte bir tarayıcı linki bulunamadı")
	}
	m.inFlight.Add(1)
	defer m.inFlight.Done()
	m.mu.Unlock()

	absPath, err := filepath.Abs(archived.LocalPath)
	if err != nil {
		return nil, fmt.Errorf("geçersiz dosya yolu: %w", err)
	}
	canonicalPath, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return nil, fmt.Errorf("paylaşılan dosya veya klasör artık diskte bulunamıyor: %w", err)
	}
	fi, err := os.Stat(canonicalPath)
	if err != nil || (!fi.IsDir() && !fi.Mode().IsRegular()) {
		return nil, errors.New("paylaşılan dosya veya klasör artık diskte mevcut değil")
	}
	isFile := !fi.IsDir()

	if err := m.StartServer(""); err != nil {
		return nil, err
	}

	m.mu.RLock()
	if m.closed || m.ctx.Err() != nil {
		err := m.closedErr()
		m.mu.RUnlock()
		return nil, err
	}
	port := m.port
	useTLS := m.useTLS
	netCfg := m.netConfig
	discoverIPFn := m.discoverPublicIPFunc
	upnpAddFn := m.upnpAddFunc
	upnpDelFn := m.upnpDeleteFunc
	parentCtx := m.ctx
	if port <= 0 {
		m.mu.RUnlock()
		return nil, errors.New("server listener not active")
	}
	m.mu.RUnlock()

	scheme := "http"
	if useTLS {
		scheme = "https"
	}

	netRes := setupShareNetworkingEx(
		parentCtx,
		port,
		scheme,
		archived.UseTunnel,
		netCfg,
		discoverIPFn,
		func(uCtx context.Context) (string, bool) {
			return m.tryAddUPnPMapping(uCtx, port, upnpAddFn, upnpDelFn)
		},
		6*time.Second,
		true,
	)

	token := archived.Token
	if token == "" {
		token = randHex(32)
	}
	webURL := buildWebShareURL(archived.UseTunnel, netRes.tunnelURL, netRes.directURL, netRes.endpoints, shareID, token)

	now := time.Now()
	exp := now.Add(time.Duration(DefaultWebLinkExpiresMin) * time.Minute)
	var dlCopy []NCWebLinkDownloadEvent
	if len(archived.Downloads) > 0 {
		dlCopy = make([]NCWebLinkDownloadEvent, len(archived.Downloads))
		copy(dlCopy, archived.Downloads)
	}
	name := archived.Name
	if name == "" {
		name = filepath.Base(canonicalPath)
	}

	inst := &NCShareHostInstance{
		ShareID:       shareID,
		LocalPath:     canonicalPath,
		Name:          name,
		HostName:      resolveShareHostName(""),
		ShareKind:     NCShareKindWebLink,
		IsFile:        isFile,
		Token:         token,
		Permission:    NCSharePermRO,
		PINHash:       archived.PINHash,
		PINSalt:       archived.PINSalt,
		PINRequired:   archived.PINRequired,
		Port:          port,
		UseTunnel:     archived.UseTunnel,
		Persistent:    true,
		CreatedAt:     now,
		ExpiresAt:     &exp,
		MaxDownloads:  DefaultWebLinkMaxDownloads,
		DownloadCount: 0,
		Downloads:     dlCopy,
		WebURL:        webURL,
		DirectURL:     netRes.directURL,
		TunnelURL:     netRes.tunnelURL,
		TunnelMgr:     netRes.tunnelMgr,
		SessionPasses: make(map[string]time.Time),
		Sessions:      make(map[string]*NCShareSession),
		ClientSess:    make(map[string]string),
		RevokedIDs:    make(map[string]bool),
	}

	m.mu.Lock()
	if m.closed || m.ctx.Err() != nil {
		err := m.closedErr()
		m.mu.Unlock()
		_ = netRes.tunnelMgr.Stop()
		if netRes.upnpMappedHere {
			m.releaseUPnPIfUnused(port, upnpDelFn)
		}
		return nil, err
	}
	if existing, ok := m.shares[shareID]; ok {
		m.mu.Unlock()
		_ = netRes.tunnelMgr.Stop()
		info := existing.ToShareInfo()
		return &info, nil
	}
	m.shares[shareID] = inst
	m.sharesByToken[token] = shareID
	m.removeWebLinkArchiveLocked(shareID)
	_ = m.savePersistentSharesLocked()
	m.mu.Unlock()

	m.activityBuffer.Add(NCShareActivityEvent{
		ShareID:   shareID,
		Action:    NCShareActionConnect,
		Status:    NCShareStatusCompleted,
		Path:      "/",
		Timestamp: now,
	})

	info := inst.ToShareInfo()
	return &info, nil
}

// DeleteWebLinkArchiveEntry removes a single entry from the Web Link archive.
func (m *NCShareHostManager) DeleteWebLinkArchiveEntry(shareID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.removeWebLinkArchiveLocked(shareID) {
		return nil
	}
	return nil
}

// ClearWebLinkArchive wipes all entries from the Web Link archive.
func (m *NCShareHostManager) ClearWebLinkArchive() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ensureWebLinkArchiveLoadedLocked()
	m.weblinkArchive = []NCWebLinkArchiveEntry{}
	return m.saveWebLinkArchiveLocked()
}
