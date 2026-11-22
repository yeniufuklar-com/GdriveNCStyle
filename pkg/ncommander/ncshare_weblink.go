package ncommander

import (
	"archive/zip"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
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

	if inst == nil {
		writeWebErrorPage(w, http.StatusNotFound, "Paylaşım Bulunamadı", "Bu indirme bağlantısı kaldırılmış, süresi dolmuş veya geçersiz.")
		return
	}

	snap := inst.GetSettingsSnapshot()
	if snap.ShareKind != NCShareKindWebLink {
		writeWebErrorPage(w, http.StatusNotFound, "Paylaşım Bulunamadı", "Bu bağlantı tarayıcı indirmesi için etkin değil.")
		return
	}

	// Authenticate token from ?t=, ?token=, or session cookie
	token := strings.TrimSpace(r.URL.Query().Get("t"))
	if token == "" {
		token = strings.TrimSpace(r.URL.Query().Get("token"))
	}
	if token == "" {
		if c, err := r.Cookie(webLinkTokenCookieName(shareID)); err == nil {
			token = strings.TrimSpace(c.Value)
		}
	}
	if len(token) == 0 || subtle.ConstantTimeCompare([]byte(token), []byte(inst.Token)) != 1 {
		writeWebErrorPage(w, http.StatusForbidden, "Erişim Reddedildi", "Paylaşım anahtarı geçersiz veya eksik.")
		return
	}

	// Check expiration
	if snap.ExpiresAt != nil && time.Now().After(*snap.ExpiresAt) {
		writeWebErrorPage(w, http.StatusGone, "Bağlantı Süresi Doldu", "Bu indirme bağlantısının geçerlilik süresi sona ermiştir.")
		return
	}

	// Check download limit
	if snap.MaxDownloads > 0 && snap.DownloadCount >= snap.MaxDownloads {
		writeWebErrorPage(
			w,
			http.StatusGone,
			"İndirme Limiti Doldu",
			fmt.Sprintf("Bu paylaşım bağlantısı maksimum indirme sayısına ulaştı (%d/%d).", snap.DownloadCount, snap.MaxDownloads),
		)
		return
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
		if err := VerifyPIN(r.RemoteAddr, directPIN, expectedHash, snap.PINSalt, m.limiter); err == nil {
			setWebLinkCookies(w, r, inst.ShareID, token, expectedProof)
			return true
		} else if errors.Is(err, ErrPINLocked) {
			writeWebErrorPage(w, http.StatusTooManyRequests, "Çok Fazla Deneme", "Çok fazla hatalı PIN denemesi yaptınız. Lütfen biraz sonra tekrar deneyin.")
			return false
		}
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
			if err := VerifyPIN(r.RemoteAddr, formPIN, expectedHash, snap.PINSalt, m.limiter); err != nil {
				if errors.Is(err, ErrPINLocked) {
					writeWebErrorPage(w, http.StatusTooManyRequests, "Çok Fazla Deneme", "Çok fazla hatalı PIN denemesi yaptınız. Lütfen biraz sonra tekrar deneyin.")
					return false
				}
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
// Download Credit Accounting & Range Detection
// ---------------------------------------------------------

// isCreditableDownloadRequest returns true when a request represents a fresh download initiation
// rather than an HTTP HEAD probe, a Range continuation/resume chunk, or a tiny prefix probe (e.g. bytes=0-1).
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
	// Bounded range starting at 0 (e.g. bytes=0-1 probe or small chunk): only charge if it spans the whole file.
	if fileSize > 0 {
		if endVal, err := strconv.ParseInt(endStr, 10, 64); err == nil && endVal >= fileSize-1 {
			return true
		}
	}
	return false
}

func (m *NCShareHostManager) tryConsumeDownloadCredit(
	inst *NCShareHostInstance,
	relPath string,
	size int64,
	remoteAddr string,
) (allowed bool, count int, max int, expired bool) {
	inst.mu.Lock()
	if inst.ExpiresAt != nil && time.Now().After(*inst.ExpiresAt) {
		inst.mu.Unlock()
		return false, inst.DownloadCount, inst.MaxDownloads, true
	}
	if inst.MaxDownloads > 0 && inst.DownloadCount >= inst.MaxDownloads {
		count = inst.DownloadCount
		max = inst.MaxDownloads
		inst.mu.Unlock()
		return false, count, max, false
	}
	inst.DownloadCount++
	count = inst.DownloadCount
	max = inst.MaxDownloads
	isPersistent := inst.Persistent
	shareID := inst.ShareID
	inst.mu.Unlock()

	if isPersistent {
		m.mu.Lock()
		_ = m.savePersistentSharesLocked()
		m.mu.Unlock()
	}

	m.activityBuffer.Add(NCShareActivityEvent{
		ShareID:   shareID,
		RemoteIP:  ExtractClientIP(remoteAddr),
		Action:    NCShareActionDownload,
		Status:    NCShareStatusStarted,
		Path:      relPath,
		Size:      size,
		Timestamp: time.Now(),
	})

	return true, count, max, false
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

	credited := isCreditableDownloadRequest(r, fi.Size())
	if credited {
		allowed, count, max, expired := m.tryConsumeDownloadCredit(inst, relPath, fi.Size(), r.RemoteAddr)
		if expired {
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
	}

	setAttachmentHeaders(w, fi.Name())
	w.Header().Set("Content-Type", "application/octet-stream")
	crs := &contextReadSeeker{ctx: r.Context(), r: f}
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), crs)

	if credited && r.Context().Err() == nil {
		m.activityBuffer.Add(NCShareActivityEvent{
			ShareID:   inst.ShareID,
			RemoteIP:  ExtractClientIP(r.RemoteAddr),
			Action:    NCShareActionDownload,
			Status:    NCShareStatusCompleted,
			Path:      relPath,
			Size:      fi.Size(),
			Timestamp: time.Now(),
		})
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

	totalBytes, _ := summarizeFolderForWeb(inst.LocalPath)
	allowed, count, max, expired := m.tryConsumeDownloadCredit(inst, "/"+zipName, totalBytes, r.RemoteAddr)
	if expired {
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

	setAttachmentHeaders(w, zipName)
	w.Header().Set("Content-Type", "application/zip")
	w.WriteHeader(http.StatusOK)

	zw := zip.NewWriter(w)
	buf := make([]byte, 64*1024)
	ctx := r.Context()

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
			RemoteIP:  ExtractClientIP(r.RemoteAddr),
			Action:    NCShareActionDownload,
			Status:    NCShareStatusCompleted,
			Path:      "/" + zipName,
			Size:      totalBytes,
			Timestamp: time.Now(),
		})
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
