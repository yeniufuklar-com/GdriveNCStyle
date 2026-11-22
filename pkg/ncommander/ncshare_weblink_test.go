package ncommander

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newTestWebLinkManager(t *testing.T) *NCShareHostManager {
	t.Helper()
	tmpDir := t.TempDir()
	mgr := NewNCShareHostManager()
	mgr.SetCertDir(tmpDir)
	mgr.SetStoragePath(filepath.Join(tmpDir, "nc_shares.json"))
	mgr.SetUseTLS(false)
	t.Cleanup(func() {
		_ = mgr.Close()
	})
	if err := mgr.StartServer("127.0.0.1:0"); err != nil {
		t.Fatalf("StartServer failed: %v", err)
	}
	return mgr
}

func extractTokenFromWebURL(t *testing.T, webURL string) string {
	t.Helper()
	u, err := url.Parse(webURL)
	if err != nil {
		t.Fatalf("invalid WebURL %q: %v", webURL, err)
	}
	tok := u.Query().Get("t")
	if tok == "" {
		t.Fatalf("missing token query param in WebURL %q", webURL)
	}
	return tok
}

func TestWebLink_SingleFileDefaultsAndDownloadLimit(t *testing.T) {
	mgr := newTestWebLinkManager(t)
	dir := t.TempDir()
	filePath := filepath.Join(dir, "sample-archive.txt")
	content := []byte("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	if err := os.WriteFile(filePath, content, 0644); err != nil {
		t.Fatalf("write sample file failed: %v", err)
	}

	before := time.Now()
	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    filePath,
		ShareKind:    NCShareKindWebLink,
		EnableTunnel: false,
		Persistent:   false,
	})
	if err != nil {
		t.Fatalf("CreateShare weblink failed: %v", err)
	}

	if info.ShareKind != NCShareKindWebLink {
		t.Fatalf("expected share_kind=%q, got %q", NCShareKindWebLink, info.ShareKind)
	}
	if !info.IsFile {
		t.Fatalf("expected is_file=true")
	}
	if info.MagnetURI != "" {
		t.Fatalf("expected empty magnet_uri for weblink, got %q", info.MagnetURI)
	}
	if info.WebURL == "" || !strings.Contains(info.WebURL, "/d/"+info.ShareID) {
		t.Fatalf("unexpected WebURL: %q", info.WebURL)
	}
	if info.MaxDownloads != DefaultWebLinkMaxDownloads {
		t.Fatalf("expected default MaxDownloads=%d, got %d", DefaultWebLinkMaxDownloads, info.MaxDownloads)
	}
	if info.DownloadCount != 0 {
		t.Fatalf("expected initial DownloadCount=0, got %d", info.DownloadCount)
	}
	if info.ExpiresAt == nil {
		t.Fatalf("expected default 24h ExpiresAt to be set")
	}
	expectedMin := before.Add(23*time.Hour + 55*time.Minute)
	expectedMax := before.Add(24*time.Hour + 5*time.Minute)
	if info.ExpiresAt.Before(expectedMin) || info.ExpiresAt.After(expectedMax) {
		t.Fatalf("expected ExpiresAt ~24h from now, got %v", info.ExpiresAt)
	}

	tok := extractTokenFromWebURL(t, info.WebURL)

	// 1. HTML landing page
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"?t="+tok, nil)
	mgr.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for landing page, got %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "sample-archive.txt") || !strings.Contains(body, "4 / 4") {
		t.Fatalf("landing page missing filename or remaining limit: %s", body)
	}

	// 2. Wrong token rejected
	recBadTok := httptest.NewRecorder()
	mgr.ServeHTTP(recBadTok, httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"?t=wrong", nil))
	if recBadTok.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong token, got %d", recBadTok.Code)
	}

	// 3. HEAD request does NOT consume credit
	recHead := httptest.NewRecorder()
	mgr.ServeHTTP(recHead, httptest.NewRequest(http.MethodHead, "/d/"+info.ShareID+"/raw?t="+tok, nil))
	if recHead.Code != http.StatusOK {
		t.Fatalf("expected 200 for HEAD, got %d", recHead.Code)
	}

	// 4. Range resume & small probe requests do NOT consume credit
	for _, rHdr := range []string{"bytes=5-", "bytes=0-1"} {
		recRange := httptest.NewRecorder()
		rReq := httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"/raw?t="+tok, nil)
		rReq.Header.Set("Range", rHdr)
		mgr.ServeHTTP(recRange, rReq)
		if recRange.Code != http.StatusPartialContent {
			t.Fatalf("expected 206 for Range %q, got %d", rHdr, recRange.Code)
		}
	}

	// Verify DownloadCount is still 0 after HEAD + Range probes/resume
	st0, err := mgr.GetShareStatus(info.ShareID)
	if err != nil || st0.ShareInfo.DownloadCount != 0 {
		t.Fatalf("expected DownloadCount=0 after HEAD/Range, got %d (err=%v)", st0.ShareInfo.DownloadCount, err)
	}

	// 5. Perform 4 full downloads
	for i := 1; i <= 4; i++ {
		recDL := httptest.NewRecorder()
		mgr.ServeHTTP(recDL, httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"/raw?t="+tok, nil))
		if recDL.Code != http.StatusOK {
			t.Fatalf("download #%d expected 200, got %d", i, recDL.Code)
		}
		if !bytes.Equal(recDL.Body.Bytes(), content) {
			t.Fatalf("download #%d body mismatch", i)
		}
		if cd := recDL.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
			t.Fatalf("expected attachment Content-Disposition, got %q", cd)
		}
	}

	// 6. 5th download and subsequent page visit must return 410 Gone
	rec5 := httptest.NewRecorder()
	mgr.ServeHTTP(rec5, httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"/raw?t="+tok, nil))
	if rec5.Code != http.StatusGone {
		t.Fatalf("5th download expected 410 Gone, got %d", rec5.Code)
	}
	recPageAfter := httptest.NewRecorder()
	mgr.ServeHTTP(recPageAfter, httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"?t="+tok, nil))
	if recPageAfter.Code != http.StatusGone {
		t.Fatalf("landing page after limit expected 410 Gone, got %d", recPageAfter.Code)
	}
}

func TestWebLink_FolderListingTraversalAndZipStream(t *testing.T) {
	mgr := newTestWebLinkManager(t)
	root := t.TempDir()
	sub := filepath.Join(root, "docs")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "readme.txt"), []byte("root readme"), 0644); err != nil {
		t.Fatalf("write readme failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sub, "spec.md"), []byte("# Spec Doc"), 0644); err != nil {
		t.Fatalf("write spec failed: %v", err)
	}

	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    root,
		Name:         "ProjectBundle",
		ShareKind:    NCShareKindWebLink,
		MaxDownloads: -1, // unlimited
		ExpiresInMin: -1, // unlimited
	})
	if err != nil {
		t.Fatalf("CreateShare folder weblink failed: %v", err)
	}
	if info.IsFile {
		t.Fatalf("expected is_file=false for folder")
	}
	if info.MaxDownloads != 0 || info.ExpiresAt != nil {
		t.Fatalf("expected unlimited MaxDownloads=0 and ExpiresAt=nil, got max=%d exp=%v", info.MaxDownloads, info.ExpiresAt)
	}
	tok := extractTokenFromWebURL(t, info.WebURL)

	// 1. Root HTML listing
	recRoot := httptest.NewRecorder()
	mgr.ServeHTTP(recRoot, httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"?t="+tok, nil))
	if recRoot.Code != http.StatusOK {
		t.Fatalf("expected 200 root page, got %d", recRoot.Code)
	}
	rootHTML := recRoot.Body.String()
	if !strings.Contains(rootHTML, "readme.txt") || !strings.Contains(rootHTML, "docs") || !strings.Contains(rootHTML, "/zip") {
		t.Fatalf("folder page missing expected items/zip button: %s", rootHTML)
	}

	// 2. Subfolder navigation
	recSub := httptest.NewRecorder()
	mgr.ServeHTTP(recSub, httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"?t="+tok+"&sub=docs", nil))
	if recSub.Code != http.StatusOK || !strings.Contains(recSub.Body.String(), "spec.md") {
		t.Fatalf("subfolder page failed: status=%d body=%s", recSub.Code, recSub.Body.String())
	}

	// 3. Traversal blocked
	recTrav := httptest.NewRecorder()
	mgr.ServeHTTP(recTrav, httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"/raw?t="+tok+"&path=../../etc/passwd", nil))
	if recTrav.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for traversal, got %d", recTrav.Code)
	}

	// 4. Single file inside folder
	recSingle := httptest.NewRecorder()
	mgr.ServeHTTP(recSingle, httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"/raw?t="+tok+"&path=docs/spec.md", nil))
	if recSingle.Code != http.StatusOK || recSingle.Body.String() != "# Spec Doc" {
		t.Fatalf("folder single file download failed: status=%d body=%q", recSingle.Code, recSingle.Body.String())
	}

	// 5. ZIP stream download
	recZip := httptest.NewRecorder()
	mgr.ServeHTTP(recZip, httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"/zip?t="+tok, nil))
	if recZip.Code != http.StatusOK {
		t.Fatalf("zip download expected 200, got %d", recZip.Code)
	}
	if ct := recZip.Header().Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("expected application/zip, got %q", ct)
	}
	zr, err := zip.NewReader(bytes.NewReader(recZip.Body.Bytes()), int64(recZip.Body.Len()))
	if err != nil {
		t.Fatalf("invalid zip stream: %v", err)
	}
	foundFiles := map[string]string{}
	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() {
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			t.Fatalf("open zip entry %s failed: %v", zf.Name, err)
		}
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		foundFiles[zf.Name] = string(b)
	}
	if foundFiles["readme.txt"] != "root readme" || foundFiles["docs/spec.md"] != "# Spec Doc" {
		t.Fatalf("zip contents mismatch: %+v", foundFiles)
	}
}

func TestWebLink_ExpiryAndPINProtection(t *testing.T) {
	mgr := newTestWebLinkManager(t)
	dir := t.TempDir()
	filePath := filepath.Join(dir, "secret.bin")
	if err := os.WriteFile(filePath, []byte("top-secret-bytes"), 0644); err != nil {
		t.Fatalf("write secret file failed: %v", err)
	}

	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath: filePath,
		ShareKind: NCShareKindWebLink,
		PIN:       "4321",
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}
	tok := extractTokenFromWebURL(t, info.WebURL)

	// 1. Landing page without PIN renders PIN form (200)
	recPrompt := httptest.NewRecorder()
	mgr.ServeHTTP(recPrompt, httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"?t="+tok, nil))
	if recPrompt.Code != http.StatusOK || !strings.Contains(recPrompt.Body.String(), `name="pin"`) {
		t.Fatalf("expected PIN prompt page, got %d: %s", recPrompt.Code, recPrompt.Body.String())
	}

	// 2. Direct raw without PIN is rejected (401)
	recNoPIN := httptest.NewRecorder()
	mgr.ServeHTTP(recNoPIN, httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"/raw?t="+tok, nil))
	if recNoPIN.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without PIN, got %d", recNoPIN.Code)
	}

	// 3. Wrong PIN POST returns 401
	formBad := url.Values{"pin": {"9999"}}.Encode()
	reqBad := httptest.NewRequest(http.MethodPost, "/d/"+info.ShareID+"?t="+tok, strings.NewReader(formBad))
	reqBad.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recBad := httptest.NewRecorder()
	mgr.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong PIN POST, got %d", recBad.Code)
	}

	// 4. Valid PIN POST sets signed cookie and redirects (303)
	formOK := url.Values{"pin": {"4321"}}.Encode()
	reqOK := httptest.NewRequest(http.MethodPost, "/d/"+info.ShareID+"?t="+tok, strings.NewReader(formOK))
	reqOK.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recOK := httptest.NewRecorder()
	mgr.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 redirect on valid PIN, got %d", recOK.Code)
	}
	cookies := recOK.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected auth cookies after valid PIN")
	}

	// 5. Raw download with cookie succeeds
	reqDL := httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"/raw?t="+tok, nil)
	for _, c := range cookies {
		reqDL.AddCookie(c)
	}
	recDL := httptest.NewRecorder()
	mgr.ServeHTTP(recDL, reqDL)
	if recDL.Code != http.StatusOK || recDL.Body.String() != "top-secret-bytes" {
		t.Fatalf("download with PIN cookie failed: status=%d body=%q", recDL.Code, recDL.Body.String())
	}

	// 6. Force expiration and confirm 410 Gone
	inst, ok := mgr.GetShare(info.ShareID)
	if !ok {
		t.Fatalf("share missing")
	}
	past := time.Now().Add(-1 * time.Minute)
	inst.mu.Lock()
	inst.ExpiresAt = &past
	inst.mu.Unlock()

	reqExp := httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"?t="+tok, nil)
	for _, c := range cookies {
		reqExp.AddCookie(c)
	}
	recExp := httptest.NewRecorder()
	mgr.ServeHTTP(recExp, reqExp)
	if recExp.Code != http.StatusGone {
		t.Fatalf("expected 410 Gone for expired share, got %d", recExp.Code)
	}
}

func TestWebLink_PersistenceAndMagnetCoexistence(t *testing.T) {
	tmpDir := t.TempDir()
	storageFile := filepath.Join(tmpDir, "nc_shares.json")
	sharedDir := t.TempDir()
	fileInDir := filepath.Join(sharedDir, "data.txt")
	if err := os.WriteFile(fileInDir, []byte("persistent-payload"), 0644); err != nil {
		t.Fatalf("write failed: %v", err)
	}

	mgr1 := NewNCShareHostManager()
	mgr1.SetCertDir(tmpDir)
	mgr1.SetStoragePath(storageFile)
	mgr1.SetUseTLS(false)
	if err := mgr1.StartServer("127.0.0.1:0"); err != nil {
		t.Fatalf("StartServer failed: %v", err)
	}

	// Create both a Magnet share and a Web Link on the SAME folder
	magInfo, err := mgr1.CreateShare(NCShareCreateRequest{
		LocalPath:  sharedDir,
		Name:       "FolderMagnet",
		Permission: NCSharePermRO,
		Persistent: true,
	})
	if err != nil {
		t.Fatalf("CreateShare magnet failed: %v", err)
	}

	webInfo, err := mgr1.CreateShare(NCShareCreateRequest{
		LocalPath:    sharedDir,
		Name:         "FolderWeb",
		ShareKind:    NCShareKindWebLink,
		MaxDownloads: 3,
		Persistent:   true,
	})
	if err != nil {
		t.Fatalf("CreateShare weblink failed: %v", err)
	}
	if magInfo.ShareID == webInfo.ShareID {
		t.Fatalf("magnet and weblink collided on share_id")
	}

	// Consume 1 download credit on the Web Link
	tok := extractTokenFromWebURL(t, webInfo.WebURL)
	recDL := httptest.NewRecorder()
	mgr1.ServeHTTP(recDL, httptest.NewRequest(http.MethodGet, "/d/"+webInfo.ShareID+"/raw?t="+tok+"&path=data.txt", nil))
	if recDL.Code != http.StatusOK {
		t.Fatalf("expected 200 download, got %d", recDL.Code)
	}

	// Stopping the Web Link must NOT affect Magnet share's path mapping
	// Let's also create an exhausted weblink to test pruning on reload
	exhInfo, err := mgr1.CreateShare(NCShareCreateRequest{
		LocalPath:    fileInDir,
		ShareKind:    NCShareKindWebLink,
		MaxDownloads: 1,
		Persistent:   true,
	})
	if err != nil {
		t.Fatalf("CreateShare exhausted failed: %v", err)
	}
	exhTok := extractTokenFromWebURL(t, exhInfo.WebURL)
	recExh := httptest.NewRecorder()
	mgr1.ServeHTTP(recExh, httptest.NewRequest(http.MethodGet, "/d/"+exhInfo.ShareID+"/raw?t="+exhTok, nil))
	if recExh.Code != http.StatusOK {
		t.Fatalf("expected 200 on exhausted-to-be download, got %d", recExh.Code)
	}

	_ = mgr1.Close()

	// Reload into mgr2
	mgr2 := NewNCShareHostManager()
	mgr2.SetCertDir(tmpDir)
	mgr2.SetStoragePath(storageFile)
	mgr2.SetUseTLS(false)
	t.Cleanup(func() {
		_ = mgr2.Close()
	})
	loaded, err := mgr2.LoadPersistentShares()
	if err != nil {
		t.Fatalf("LoadPersistentShares failed: %v", err)
	}

	// Exhausted weblink should have been pruned; Magnet + FolderWeb should remain
	if len(loaded) != 2 {
		t.Fatalf("expected 2 loaded persistent shares (exhausted pruned), got %d", len(loaded))
	}
	stWeb, err := mgr2.GetShareStatus(webInfo.ShareID)
	if err != nil {
		t.Fatalf("reloaded weblink missing: %v", err)
	}
	if stWeb.ShareInfo.DownloadCount != 1 || stWeb.ShareInfo.MaxDownloads != 3 {
		t.Fatalf("reloaded download counters mismatch: count=%d max=%d", stWeb.ShareInfo.DownloadCount, stWeb.ShareInfo.MaxDownloads)
	}
	if stWeb.ShareInfo.WebURL == "" {
		t.Fatalf("expected reloaded WebURL to be populated")
	}

	// Stop the weblink and verify magnet still works
	if err := mgr2.StopShare(webInfo.ShareID); err != nil {
		t.Fatalf("StopShare weblink failed: %v", err)
	}
	if _, ok := mgr2.GetShare(magInfo.ShareID); !ok {
		t.Fatalf("magnet share was unexpectedly removed when stopping weblink")
	}
}

func TestWebLink_FallbackToCloudflareWhenTailscaleFunnelUnavailable(t *testing.T) {
	origTS := tailscaleProviderFactory
	origCF := cloudflareTunnelFactory
	origTSStatus := tailscaleStatusQueryFunc
	defer func() {
		tailscaleProviderFactory = origTS
		cloudflareTunnelFactory = origCF
		tailscaleStatusQueryFunc = origTSStatus
	}()

	var sawRequirePublic bool
	tailscaleProviderFactory = func(scheme, authKey string) TunnelProvider {
		p := NewTailscaleFunnelProvider(scheme, authKey)
		p.statusFunc = func(context.Context) NCShareTailscaleStatus {
			return NCShareTailscaleStatus{Installed: true, Managed: true, LoggedIn: true, TailscaleIPs: []string{"100.101.102.104"}}
		}
		p.startFunnelFunc = func(context.Context, int) (string, error) {
			p.mu.Lock()
			sawRequirePublic = p.requirePublic
			p.mu.Unlock()
			return "", errors.New("tailscale funnel disabled")
		}
		return p
	}
	cloudflareTunnelFactory = func(scheme string) TunnelProvider {
		return NewMockTunnelProvider("cloudflare", "https://demo-weblink.trycloudflare.com")
	}
	tailscaleStatusQueryFunc = func(context.Context) NCShareTailscaleStatus {
		return NCShareTailscaleStatus{LoggedIn: true, TailscaleIPs: []string{"100.101.102.104"}}
	}

	mgr := newTestWebLinkManager(t)
	dir := t.TempDir()
	filePath := filepath.Join(dir, "public-doc.pdf")
	if err := os.WriteFile(filePath, []byte("%PDF-1.4"), 0644); err != nil {
		t.Fatalf("write failed: %v", err)
	}

	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    filePath,
		ShareKind:    NCShareKindWebLink,
		EnableTunnel: true,
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}
	if !sawRequirePublic {
		t.Fatalf("expected TailscaleFunnelProvider to have requirePublic=true for Web Link")
	}
	if !strings.HasPrefix(info.WebURL, "https://demo-weblink.trycloudflare.com/d/") {
		t.Fatalf("expected WebURL to fall back to Cloudflare URL, got %q", info.WebURL)
	}
}

func TestBuildWebShareURL_LANOnlySkipsWANAndTailscaleIPs(t *testing.T) {
	endpoints := []string{
		"https://203.0.113.218:48921",
		"https://100.101.102.104:48921",
		"https://192.168.1.45:48921",
		"https://127.0.0.1:48921",
	}

	got := buildWebShareURL(false, "", "https://203.0.113.218:48921", endpoints, "nc-123", "tok")
	if !strings.HasPrefix(got, "https://192.168.1.45:48921/d/nc-123?t=tok") {
		t.Fatalf("expected LAN IP 192.168.1.45, got %q", got)
	}

	// If no LAN IP exists, must fall back to loopback (not WAN or Tailscale 100.x)
	noLAN := []string{
		"https://203.0.113.218:48921",
		"https://100.101.102.104:48921",
		"https://127.0.0.1:48921",
	}
	gotLoop := buildWebShareURL(false, "", "https://203.0.113.218:48921", noLAN, "nc-123", "tok")
	if !strings.HasPrefix(gotLoop, "https://127.0.0.1:48921/d/nc-123?t=tok") {
		t.Fatalf("expected loopback fallback when no LAN IP exists, got %q", gotLoop)
	}
}

func TestWebLink_LANOnlyIgnoresPublicIPAndTailscale(t *testing.T) {
	origTSStatus := tailscaleStatusQueryFunc
	defer func() {
		tailscaleStatusQueryFunc = origTSStatus
	}()

	var tsStatusCalled atomic.Bool
	tailscaleStatusQueryFunc = func(context.Context) NCShareTailscaleStatus {
		tsStatusCalled.Store(true)
		return NCShareTailscaleStatus{LoggedIn: true, TailscaleIPs: []string{"100.101.102.104"}}
	}

	mgr := newTestWebLinkManager(t)
	var discoverCalled atomic.Bool
	mgr.mu.Lock()
	mgr.netConfig = NCShareNetworkConfig{
		IncludePublicIP: true,
		EnableUPnP:      true,
		PublicHost:      "myhost.ddns.example",
	}
	mgr.discoverPublicIPFunc = func(context.Context) (string, error) {
		discoverCalled.Store(true)
		return "203.0.113.218", nil
	}
	mgr.upnpAddFunc = func(context.Context, int, int, string, string, int) (string, error) {
		return "203.0.113.218", nil
	}
	mgr.mu.Unlock()

	dir := t.TempDir()
	filePath := filepath.Join(dir, "lan-file.txt")
	if err := os.WriteFile(filePath, []byte("lan"), 0644); err != nil {
		t.Fatalf("write failed: %v", err)
	}

	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    filePath,
		ShareKind:    NCShareKindWebLink,
		EnableTunnel: false,
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}

	if discoverCalled.Load() {
		t.Fatalf("expected discoverPublicIPFunc NOT to be called for LAN-only Web Link")
	}
	if tsStatusCalled.Load() {
		t.Fatalf("expected tailscaleStatusQueryFunc NOT to be called for LAN-only Web Link")
	}
	if strings.Contains(info.WebURL, "203.0.113.218") || strings.Contains(info.WebURL, "100.101.102.104") || strings.Contains(info.WebURL, "myhost.ddns.example") {
		t.Fatalf("LAN-only WebURL leaked WAN/Tailscale/DDNS address: %q", info.WebURL)
	}
	if info.WebURL == "" {
		t.Fatalf("expected non-empty WebURL")
	}
}

func TestWebLink_DownloadHistoryPersistenceAndAutoArchive(t *testing.T) {
	tmpDir := t.TempDir()
	storageFile := filepath.Join(tmpDir, "nc_shares.json")
	filePath := filepath.Join(t.TempDir(), "report.pdf")
	payload := []byte("%PDF-1.4 tracked payload")
	if err := os.WriteFile(filePath, payload, 0644); err != nil {
		t.Fatalf("write failed: %v", err)
	}

	mgr1 := NewNCShareHostManager()
	mgr1.SetCertDir(tmpDir)
	mgr1.SetStoragePath(storageFile)
	mgr1.SetUseTLS(false)
	if err := mgr1.StartServer("127.0.0.1:0"); err != nil {
		t.Fatalf("StartServer failed: %v", err)
	}

	info, err := mgr1.CreateShare(NCShareCreateRequest{
		LocalPath:    filePath,
		ShareKind:    NCShareKindWebLink,
		MaxDownloads: 2,
		Persistent:   true,
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}
	tok := extractTokenFromWebURL(t, info.WebURL)

	// 1st download with IP + User-Agent
	req1 := httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"/raw?t="+tok, nil)
	req1.RemoteAddr = "203.0.113.55:54321"
	req1.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/130.0.0.0 Safari/537.36")
	rec1 := httptest.NewRecorder()
	mgr1.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("1st download expected 200, got %d", rec1.Code)
	}
	_ = mgr1.Close()

	// Reload into mgr2 and confirm download history persisted
	mgr2 := NewNCShareHostManager()
	mgr2.SetCertDir(tmpDir)
	mgr2.SetStoragePath(storageFile)
	mgr2.SetUseTLS(false)
	t.Cleanup(func() { _ = mgr2.Close() })
	if _, err := mgr2.LoadPersistentShares(); err != nil {
		t.Fatalf("LoadPersistentShares failed: %v", err)
	}

	dash1 := mgr2.GetWebLinkDashboard()
	if len(dash1.Live) != 1 || len(dash1.Live[0].Downloads) != 1 {
		t.Fatalf("expected 1 live link with 1 persisted download, got live=%+v", dash1.Live)
	}
	if dash1.Live[0].Downloads[0].RemoteIP != "203.0.113.55" || dash1.Live[0].Downloads[0].UserAgent != "Chrome / Windows" {
		t.Fatalf("unexpected download event metadata: %+v", dash1.Live[0].Downloads[0])
	}

	// 2nd download exhausts limit (2/2) -> auto-archives immediately on completion
	req2 := httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"/raw?t="+tok, nil)
	req2.RemoteAddr = "198.51.100.12:12345"
	req2.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64; rv:131.0) Gecko/20100101 Firefox/131.0")
	rec2 := httptest.NewRecorder()
	mgr2.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("2nd download expected 200, got %d", rec2.Code)
	}

	dash2 := mgr2.GetWebLinkDashboard()
	if len(dash2.Live) != 0 {
		t.Fatalf("expected 0 live links after reaching 2/2 limit, got %d", len(dash2.Live))
	}
	if len(dash2.Archive) != 1 {
		t.Fatalf("expected 1 archived link, got %d", len(dash2.Archive))
	}
	arch := dash2.Archive[0]
	if arch.ArchiveReason != NCWebLinkArchiveReasonLimitReached || arch.DownloadCount != 2 || len(arch.Downloads) != 2 {
		t.Fatalf("unexpected archive state: %+v", arch)
	}

	// Subsequent visit to archived link still returns 410 Gone
	recAfter := httptest.NewRecorder()
	mgr2.ServeHTTP(recAfter, httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"?t="+tok, nil))
	if recAfter.Code != http.StatusGone {
		t.Fatalf("expected 410 Gone for archived link, got %d", recAfter.Code)
	}
}

func TestWebLink_ExtendDurationAndDownloadLimit(t *testing.T) {
	mgr := newTestWebLinkManager(t)
	filePath := filepath.Join(t.TempDir(), "bundle.zip")
	if err := os.WriteFile(filePath, []byte("PK-sample"), 0644); err != nil {
		t.Fatalf("write failed: %v", err)
	}

	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    filePath,
		ShareKind:    NCShareKindWebLink,
		ExpiresInMin: 60,
		MaxDownloads: 4,
		Persistent:   true,
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}
	origExp := *info.ExpiresAt

	// +120 min & +4 downloads
	ext1, err := mgr.ExtendWebLink(info.ShareID, NCWebLinkExtendRequest{
		AddMinutes:   120,
		AddDownloads: 4,
	})
	if err != nil {
		t.Fatalf("ExtendWebLink failed: %v", err)
	}
	if ext1.MaxDownloads != 8 {
		t.Fatalf("expected MaxDownloads=8, got %d", ext1.MaxDownloads)
	}
	if ext1.ExpiresAt == nil || ext1.ExpiresAt.Sub(origExp) < 119*time.Minute {
		t.Fatalf("expected ExpiresAt extended by ~120m, orig=%v new=%v", origExp, ext1.ExpiresAt)
	}

	// Set unlimited expiry & downloads
	ext2, err := mgr.ExtendWebLink(info.ShareID, NCWebLinkExtendRequest{
		SetUnlimitedExpiry:    true,
		SetUnlimitedDownloads: true,
	})
	if err != nil {
		t.Fatalf("ExtendWebLink unlimited failed: %v", err)
	}
	if ext2.ExpiresAt != nil || ext2.MaxDownloads != 0 {
		t.Fatalf("expected unlimited expiry=nil and max=0, got exp=%v max=%d", ext2.ExpiresAt, ext2.MaxDownloads)
	}
}

func TestWebLink_StopArchiveReactivateAndClear(t *testing.T) {
	tmpDir := t.TempDir()
	storageFile := filepath.Join(tmpDir, "nc_shares.json")
	filePath := filepath.Join(t.TempDir(), "setup.exe")
	if err := os.WriteFile(filePath, []byte("MZ-binary"), 0644); err != nil {
		t.Fatalf("write failed: %v", err)
	}

	mgr := NewNCShareHostManager()
	mgr.SetCertDir(tmpDir)
	mgr.SetStoragePath(storageFile)
	mgr.SetUseTLS(false)
	t.Cleanup(func() { _ = mgr.Close() })
	if err := mgr.StartServer("127.0.0.1:0"); err != nil {
		t.Fatalf("StartServer failed: %v", err)
	}

	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:  filePath,
		ShareKind:  NCShareKindWebLink,
		Persistent: true,
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}
	origTok := extractTokenFromWebURL(t, info.WebURL)

	// Consume 1 download before stopping
	rec1 := httptest.NewRecorder()
	mgr.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"/raw?t="+origTok, nil))
	if rec1.Code != http.StatusOK {
		t.Fatalf("download failed: %d", rec1.Code)
	}

	// Stop -> moves to Archive with reason="stopped"
	if err := mgr.StopShare(info.ShareID); err != nil {
		t.Fatalf("StopShare failed: %v", err)
	}
	dash1 := mgr.GetWebLinkDashboard()
	if len(dash1.Live) != 0 || len(dash1.Archive) != 1 {
		t.Fatalf("expected 0 live and 1 archive after stop, got live=%d arch=%d", len(dash1.Live), len(dash1.Archive))
	}
	if dash1.Archive[0].ArchiveReason != NCWebLinkArchiveReasonStopped {
		t.Fatalf("expected reason=%q, got %q", NCWebLinkArchiveReasonStopped, dash1.Archive[0].ArchiveReason)
	}

	// Reactivate -> keeps ShareID & Token, resets count=0 & max=4, keeps download history
	reactivated, err := mgr.ReactivateWebLink(info.ShareID)
	if err != nil {
		t.Fatalf("ReactivateWebLink failed: %v", err)
	}
	if reactivated.ShareID != info.ShareID || extractTokenFromWebURL(t, reactivated.WebURL) != origTok {
		t.Fatalf("expected preserved ShareID and Token on reactivate, got id=%s url=%s", reactivated.ShareID, reactivated.WebURL)
	}
	if reactivated.DownloadCount != 0 || reactivated.MaxDownloads != DefaultWebLinkMaxDownloads || len(reactivated.Downloads) != 1 {
		t.Fatalf("unexpected reactivated counters/history: count=%d max=%d hist=%d", reactivated.DownloadCount, reactivated.MaxDownloads, len(reactivated.Downloads))
	}

	// Verify old link works again
	rec2 := httptest.NewRecorder()
	mgr.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"/raw?t="+origTok, nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("download after reactivation expected 200, got %d", rec2.Code)
	}

	// Stop again and test Delete + Clear archive
	_ = mgr.StopShare(info.ShareID)
	if err := mgr.DeleteWebLinkArchiveEntry(info.ShareID); err != nil {
		t.Fatalf("DeleteWebLinkArchiveEntry failed: %v", err)
	}
	if len(mgr.GetWebLinkDashboard().Archive) != 0 {
		t.Fatalf("expected empty archive after delete")
	}

	// Test ClearWebLinkArchive with a fresh stopped share
	info2, err := mgr.CreateShare(NCShareCreateRequest{LocalPath: filePath, ShareKind: NCShareKindWebLink, Persistent: true})
	if err != nil {
		t.Fatalf("CreateShare 2 failed: %v", err)
	}
	_ = mgr.StopShare(info2.ShareID)
	if err := mgr.ClearWebLinkArchive(); err != nil {
		t.Fatalf("ClearWebLinkArchive failed: %v", err)
	}
	if len(mgr.GetWebLinkDashboard().Archive) != 0 {
		t.Fatalf("expected empty archive after clear")
	}
}

func TestWebLink_FolderSessionPass(t *testing.T) {
	mgr := newTestWebLinkManager(t)
	folder := t.TempDir()
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("content-"+name), 0644); err != nil {
			t.Fatalf("write %s failed: %v", name, err)
		}
	}

	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    folder,
		Name:         "Album",
		ShareKind:    NCShareKindWebLink,
		MaxDownloads: 2,
		Persistent:   true,
	})
	if err != nil {
		t.Fatalf("CreateShare folder failed: %v", err)
	}
	tok := extractTokenFromWebURL(t, info.WebURL)

	ts := httptest.NewServer(mgr)
	defer ts.Close()

	newVisitorClient := func() *http.Client {
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatalf("cookiejar failed: %v", err)
		}
		return &http.Client{Jar: jar}
	}

	// Visitor 1: visits landing page (0 credits), downloads 3 individual files + zip -> only 1 credit used!
	v1 := newVisitorClient()
	respPage, err := v1.Get(ts.URL + "/d/" + info.ShareID + "?t=" + tok)
	if err != nil {
		t.Fatalf("v1 page get failed: %v", err)
	}
	_ = respPage.Body.Close()
	if respPage.StatusCode != http.StatusOK {
		t.Fatalf("v1 page expected 200, got %d", respPage.StatusCode)
	}

	st0, err := mgr.GetShareStatus(info.ShareID)
	if err != nil || st0.ShareInfo.DownloadCount != 0 {
		t.Fatalf("landing page must consume 0 credits, got count=%d err=%v", st0.ShareInfo.DownloadCount, err)
	}

	for _, u := range []string{
		ts.URL + "/d/" + info.ShareID + "/raw?t=" + tok + "&path=a.txt",
		ts.URL + "/d/" + info.ShareID + "/raw?t=" + tok + "&path=b.txt",
		ts.URL + "/d/" + info.ShareID + "/raw?t=" + tok + "&path=c.txt",
		ts.URL + "/d/" + info.ShareID + "/zip?t=" + tok,
	} {
		r, err := v1.Get(u)
		if err != nil {
			t.Fatalf("v1 get %s failed: %v", u, err)
		}
		_, _ = io.ReadAll(r.Body)
		_ = r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("v1 get %s expected 200, got %d", u, r.StatusCode)
		}
	}

	st1, err := mgr.GetShareStatus(info.ShareID)
	if err != nil {
		t.Fatalf("GetShareStatus failed: %v", err)
	}
	if st1.ShareInfo.DownloadCount != 1 {
		t.Fatalf("expected 1 credit consumed for entire folder session, got %d", st1.ShareInfo.DownloadCount)
	}
	if len(st1.ShareInfo.Downloads) != 4 {
		t.Fatalf("expected 4 download events logged, got %d", len(st1.ShareInfo.Downloads))
	}
	if st1.ShareInfo.Downloads[0].SameSession {
		t.Fatalf("expected first event SameSession=false")
	}
	for i := 1; i < 4; i++ {
		if !st1.ShareInfo.Downloads[i].SameSession {
			t.Fatalf("expected event %d SameSession=true", i)
		}
	}

	// Visitor 2 (separate cookie jar): consumes 2/2, share must remain LIVE because active session pass exists
	v2 := newVisitorClient()
	r2a, err := v2.Get(ts.URL + "/d/" + info.ShareID + "/raw?t=" + tok + "&path=a.txt")
	if err != nil {
		t.Fatalf("v2 get a.txt failed: %v", err)
	}
	_, _ = io.ReadAll(r2a.Body)
	_ = r2a.Body.Close()
	if r2a.StatusCode != http.StatusOK {
		t.Fatalf("v2 get a.txt expected 200, got %d", r2a.StatusCode)
	}

	dashMid := mgr.GetWebLinkDashboard()
	if len(dashMid.Live) != 1 || dashMid.Live[0].DownloadCount != 2 || dashMid.Live[0].ActivePassUntil == nil {
		t.Fatalf("expected folder link to stay live with active pass at 2/2, got live=%+v", dashMid.Live)
	}

	// Visitor 2 can still download b.txt using its active 2-hour session pass
	r2b, err := v2.Get(ts.URL + "/d/" + info.ShareID + "/raw?t=" + tok + "&path=b.txt")
	if err != nil {
		t.Fatalf("v2 get b.txt failed: %v", err)
	}
	_, _ = io.ReadAll(r2b.Body)
	_ = r2b.Body.Close()
	if r2b.StatusCode != http.StatusOK {
		t.Fatalf("v2 get b.txt within active pass expected 200, got %d", r2b.StatusCode)
	}

	// Visitor 3 (fresh visitor without pass) is rejected with 410 Gone on both landing page and /raw
	v3 := newVisitorClient()
	r3Page, err := v3.Get(ts.URL + "/d/" + info.ShareID + "?t=" + tok)
	if err != nil {
		t.Fatalf("v3 page get failed: %v", err)
	}
	_ = r3Page.Body.Close()
	if r3Page.StatusCode != http.StatusGone {
		t.Fatalf("v3 landing page expected 410 Gone, got %d", r3Page.StatusCode)
	}
	r3Raw, err := v3.Get(ts.URL + "/d/" + info.ShareID + "/raw?t=" + tok + "&path=a.txt")
	if err != nil {
		t.Fatalf("v3 raw get failed: %v", err)
	}
	_ = r3Raw.Body.Close()
	if r3Raw.StatusCode != http.StatusGone {
		t.Fatalf("v3 raw expected 410 Gone, got %d", r3Raw.StatusCode)
	}

	// Expire all session passes -> SweepExpiredWebLinks archives as limit_reached
	inst, ok := mgr.GetShare(info.ShareID)
	if !ok {
		t.Fatalf("expected share still active")
	}
	inst.mu.Lock()
	past := time.Now().Add(-1 * time.Minute)
	for k := range inst.SessionPasses {
		inst.SessionPasses[k] = past
	}
	inst.mu.Unlock()

	mgr.SweepExpiredWebLinks()
	dashEnd := mgr.GetWebLinkDashboard()
	if len(dashEnd.Live) != 0 || len(dashEnd.Archive) != 1 {
		t.Fatalf("expected 0 live and 1 archived after pass expiry sweep, got live=%d arch=%d", len(dashEnd.Live), len(dashEnd.Archive))
	}
	if dashEnd.Archive[0].ArchiveReason != NCWebLinkArchiveReasonLimitReached {
		t.Fatalf("expected archive reason=%q, got %q", NCWebLinkArchiveReasonLimitReached, dashEnd.Archive[0].ArchiveReason)
	}
}

func TestWebLink_SingleFileNoSessionPass(t *testing.T) {
	mgr := newTestWebLinkManager(t)
	filePath := filepath.Join(t.TempDir(), "single.bin")
	if err := os.WriteFile(filePath, []byte("single-file-bytes"), 0644); err != nil {
		t.Fatalf("write failed: %v", err)
	}

	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    filePath,
		ShareKind:    NCShareKindWebLink,
		MaxDownloads: 2,
		Persistent:   true,
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}
	tok := extractTokenFromWebURL(t, info.WebURL)

	ts := httptest.NewServer(mgr)
	defer ts.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	for i := 1; i <= 2; i++ {
		r, err := client.Get(ts.URL + "/d/" + info.ShareID + "/raw?t=" + tok)
		if err != nil {
			t.Fatalf("download %d failed: %v", i, err)
		}
		_, _ = io.ReadAll(r.Body)
		_ = r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("download %d expected 200, got %d", i, r.StatusCode)
		}
	}

	dash := mgr.GetWebLinkDashboard()
	if len(dash.Live) != 0 || len(dash.Archive) != 1 || dash.Archive[0].ArchiveReason != NCWebLinkArchiveReasonLimitReached {
		t.Fatalf("expected immediate limit_reached archive for single file, got live=%d arch=%+v", len(dash.Live), dash.Archive)
	}
}

func TestWebLink_ChunkedRangeDownloadCreditsOnce(t *testing.T) {
	mgr := newTestWebLinkManager(t)
	filePath := filepath.Join(t.TempDir(), "chunked.bin")
	payload := bytes.Repeat([]byte("A"), 100*1024)
	if err := os.WriteFile(filePath, payload, 0644); err != nil {
		t.Fatalf("write failed: %v", err)
	}

	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    filePath,
		ShareKind:    NCShareKindWebLink,
		MaxDownloads: 4,
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}
	tok := extractTokenFromWebURL(t, info.WebURL)

	// 1. Tiny sniff probe (bytes=0-1) -> 0 credits
	reqProbe := httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"/raw?t="+tok, nil)
	reqProbe.Header.Set("Range", "bytes=0-1")
	recProbe := httptest.NewRecorder()
	mgr.ServeHTTP(recProbe, reqProbe)
	if recProbe.Code != http.StatusPartialContent {
		t.Fatalf("probe expected 206, got %d", recProbe.Code)
	}
	st0, _ := mgr.GetShareStatus(info.ShareID)
	if st0.ShareInfo.DownloadCount != 0 {
		t.Fatalf("tiny probe must consume 0 credits, got %d", st0.ShareInfo.DownloadCount)
	}

	// 2. First chunk of parallel/chunked download (bytes=0-32767) -> 1 credit
	reqChunk1 := httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"/raw?t="+tok, nil)
	reqChunk1.Header.Set("Range", "bytes=0-32767")
	recChunk1 := httptest.NewRecorder()
	mgr.ServeHTTP(recChunk1, reqChunk1)
	if recChunk1.Code != http.StatusPartialContent {
		t.Fatalf("chunk1 expected 206, got %d", recChunk1.Code)
	}
	st1, _ := mgr.GetShareStatus(info.ShareID)
	if st1.ShareInfo.DownloadCount != 1 {
		t.Fatalf("chunk1 must consume 1 credit, got %d", st1.ShareInfo.DownloadCount)
	}

	// 3. Continuation chunk (bytes=32768-65535) -> 0 additional credits
	reqChunk2 := httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"/raw?t="+tok, nil)
	reqChunk2.Header.Set("Range", "bytes=32768-65535")
	recChunk2 := httptest.NewRecorder()
	mgr.ServeHTTP(recChunk2, reqChunk2)
	if recChunk2.Code != http.StatusPartialContent {
		t.Fatalf("chunk2 expected 206, got %d", recChunk2.Code)
	}
	st2, _ := mgr.GetShareStatus(info.ShareID)
	if st2.ShareInfo.DownloadCount != 1 {
		t.Fatalf("continuation chunk must stay at 1 credit, got %d", st2.ShareInfo.DownloadCount)
	}
}

func TestWebLink_ReverseProxyRealClientIP(t *testing.T) {
	mgr := newTestWebLinkManager(t)
	filePath := filepath.Join(t.TempDir(), "proxied.txt")
	if err := os.WriteFile(filePath, []byte("ip-test"), 0644); err != nil {
		t.Fatalf("write failed: %v", err)
	}

	info, err := mgr.CreateShare(NCShareCreateRequest{
		LocalPath:    filePath,
		ShareKind:    NCShareKindWebLink,
		MaxDownloads: 4,
	})
	if err != nil {
		t.Fatalf("CreateShare failed: %v", err)
	}
	tok := extractTokenFromWebURL(t, info.WebURL)

	// 1. Loopback proxy with X-Forwarded-For -> takes first XFF IP
	req1 := httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"/raw?t="+tok, nil)
	req1.RemoteAddr = "127.0.0.1:54321"
	req1.Header.Set("X-Forwarded-For", "203.0.113.45, 10.0.0.1")
	rec1 := httptest.NewRecorder()
	mgr.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("req1 expected 200, got %d", rec1.Code)
	}

	// 2. Loopback proxy with CF-Connecting-IP -> prefers CF-Connecting-IP
	req2 := httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"/raw?t="+tok, nil)
	req2.RemoteAddr = "127.0.0.1:54322"
	req2.Header.Set("CF-Connecting-IP", "198.51.100.77")
	req2.Header.Set("X-Forwarded-For", "203.0.113.99")
	rec2 := httptest.NewRecorder()
	mgr.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("req2 expected 200, got %d", rec2.Code)
	}

	// 3. Direct LAN client with spoofed X-Forwarded-For -> ignores header and keeps RemoteAddr IP
	req3 := httptest.NewRequest(http.MethodGet, "/d/"+info.ShareID+"/raw?t="+tok, nil)
	req3.RemoteAddr = "192.168.1.50:44444"
	req3.Header.Set("X-Forwarded-For", "1.2.3.4")
	rec3 := httptest.NewRecorder()
	mgr.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("req3 expected 200, got %d", rec3.Code)
	}

	st, err := mgr.GetShareStatus(info.ShareID)
	if err != nil {
		t.Fatalf("GetShareStatus failed: %v", err)
	}
	if len(st.ShareInfo.Downloads) != 3 {
		t.Fatalf("expected 3 download records, got %d", len(st.ShareInfo.Downloads))
	}
	if got := st.ShareInfo.Downloads[0].RemoteIP; got != "203.0.113.45" {
		t.Fatalf("event 0 expected 203.0.113.45, got %q", got)
	}
	if got := st.ShareInfo.Downloads[1].RemoteIP; got != "198.51.100.77" {
		t.Fatalf("event 1 expected 198.51.100.77, got %q", got)
	}
	if got := st.ShareInfo.Downloads[2].RemoteIP; got != "192.168.1.50" {
		t.Fatalf("event 2 expected 192.168.1.50 (spoof ignored), got %q", got)
	}
}
