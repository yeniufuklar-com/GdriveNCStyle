package ncommander

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/config"
)

// Compile-time interface assertions
var (
	_ FileSource         = (*NCShareFileSource)(nil)
	_ DirCreationTracker = (*NCShareFileSource)(nil)
)

var ncshareIOBufPool = sync.Pool{
	New: func() interface{} {
		return make([]byte, 1024*1024)
	},
}

// Client sentinel errors
var (
	ErrSessionRevoked = errors.New("oturum sunucu tarafından sonlandırıldı")
	ErrConflictExists = errors.New("çakışma: hedef dosya zaten mevcut")
)

// NCShareFileSource implements the FileSource interface for NCShare magnet connections.
type NCShareFileSource struct {
	profile        config.RemoteServerProfile
	payload        NCMagnetPayload
	clientID       string
	clientName     string
	pin            string
	activeEndpoint string
	httpClient     *http.Client
	mu             sync.RWMutex
}

// NewNCShareFileSource creates a new NCShareFileSource from a remote server profile.
func NewNCShareFileSource(profile config.RemoteServerProfile) (*NCShareFileSource, error) {
	var payload NCMagnetPayload
	var alias string

	magnet := strings.TrimSpace(profile.MagnetURI)
	if magnet != "" {
		p, a, err := ParseMagnetURI(magnet)
		if err != nil && !errors.Is(err, ErrMagnetExpired) {
			return nil, fmt.Errorf("geçersiz magnet URI: %w", err)
		}
		if p != nil {
			payload = *p
		}
		alias = a
	} else if profile.Host != "" {
		scheme := "http"
		if profile.TLS {
			scheme = "https"
		}
		port := profile.Port
		if port == 0 {
			if profile.TLS {
				port = 443
			} else {
				port = 80
			}
		}
		ep := fmt.Sprintf("%s://%s:%d", scheme, profile.Host, port)
		payload = NCMagnetPayload{
			ShareID:    profile.ID,
			Token:      profile.Password,
			Endpoints:  []string{ep},
			Name:       profile.Name,
			Permission: NCSharePermRW,
		}
	} else {
		return nil, errors.New("magnet URI veya geçerli sunucu profili gereklidir")
	}

	clientID := fmt.Sprintf("ncclient-%d-%s", time.Now().UnixNano(), randHex(4))
	if profile.ID != "" {
		clientID = fmt.Sprintf("ncclient-%s-%s", profile.ID, randHex(4))
	}

	clientName := profile.ClientAlias
	if clientName == "" {
		clientName = alias
	}
	if clientName == "" {
		clientName = profile.Name
	}
	if clientName == "" {
		if h, err := os.Hostname(); err == nil {
			clientName = h
		}
	}

	pin := profile.Password

	// Custom transport with TLS fingerprint pinning and embedded Tailscale tsnet routing
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialNCShareEndpoint,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   30 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	tr.TLSClientConfig = &tls.Config{
		InsecureSkipVerify: true,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			return verifyNCSharePeerCertificates(rawCerts, payload.Fingerprint)
		},
	}

	httpClient := &http.Client{
		Transport: tr,
		Timeout:   0, // MANDATORY: streaming transfers must have no client-level timeout
	}

	src := &NCShareFileSource{
		profile:    profile,
		payload:    payload,
		clientID:   clientID,
		clientName: clientName,
		pin:        pin,
		httpClient: httpClient,
	}

	return src, nil
}

// NewNCShareFileSourceFromMagnet creates an NCShareFileSource directly from a magnet URI.
func NewNCShareFileSourceFromMagnet(magnetURI, pin, clientAlias string) (*NCShareFileSource, error) {
	payload, alias, err := ParseMagnetURI(magnetURI)
	if err != nil && !errors.Is(err, ErrMagnetExpired) {
		return nil, err
	}
	if clientAlias == "" {
		clientAlias = alias
	}
	shareID := ""
	shareName := ""
	if payload != nil {
		shareID = payload.ShareID
		shareName = payload.Name
	}
	profile := config.RemoteServerProfile{
		ID:          shareID,
		Name:        shareName,
		Protocol:    string(SourceNCShare),
		MagnetURI:   magnetURI,
		Password:    pin,
		ClientAlias: clientAlias,
	}
	return NewNCShareFileSource(profile)
}

// -----------------------------------------------------------------------------
// Endpoint Discovery & Prioritization
// -----------------------------------------------------------------------------

func isTailscaleCGNAT(ip net.IP) bool {
	if ip == nil {
		return false
	}
	ip4 := ip.To4()
	return ip4 != nil && ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127
}

func prioritizeEndpoints(eps []string) []string {
	var lan []string
	var others []string
	var loopback []string
	for _, ep := range eps {
		ep = strings.TrimRight(strings.TrimSpace(ep), "/")
		if ep == "" {
			continue
		}
		u, err := url.Parse(ep)
		if err != nil {
			others = append(others, ep)
			continue
		}
		host := strings.ToLower(strings.TrimSpace(u.Hostname()))
		ip := net.ParseIP(host)
		if host == "localhost" || strings.HasPrefix(host, "127.") || (ip != nil && ip.IsLoopback()) {
			loopback = append(loopback, ep)
		} else if strings.HasSuffix(host, ".local") || (ip != nil && (ip.IsPrivate() || isTailscaleCGNAT(ip))) {
			lan = append(lan, ep)
		} else {
			others = append(others, ep)
		}
	}
	res := make([]string, 0, len(lan)+len(others)+len(loopback))
	res = append(res, lan...)
	res = append(res, others...)
	res = append(res, loopback...)
	return res
}

func verifyNCSharePeerCertificates(rawCerts [][]byte, pinnedFingerprint string) error {
	return verifyNCSharePeerCertificatesWithRoots(rawCerts, pinnedFingerprint, nil)
}

func verifyNCSharePeerCertificatesWithRoots(rawCerts [][]byte, pinnedFingerprint string, roots *x509.CertPool) error {
	if len(rawCerts) == 0 {
		return errors.New("sunucu TLS sertifikası bulunamadı")
	}
	fp := tlsCertFingerprintSHA256(rawCerts[0])
	if pinnedFingerprint != "" && fp == pinnedFingerprint {
		return nil
	}
	// Fallback: verify against trusted CA pool including intermediate chain (Cloudflare Quick Tunnels / Tailscale Funnel)
	cert, err := x509.ParseCertificate(rawCerts[0])
	if err != nil {
		return fmt.Errorf("%s sertifika ayrıştırılamadı: %w", HostKeyMismatchMarker, err)
	}
	intermediates := x509.NewCertPool()
	for _, rawInter := range rawCerts[1:] {
		if inter, parseErr := x509.ParseCertificate(rawInter); parseErr == nil {
			intermediates.AddCert(inter)
		}
	}
	opts := x509.VerifyOptions{
		Intermediates: intermediates,
		Roots:         roots,
	}
	if _, verifyErr := cert.Verify(opts); verifyErr == nil {
		return nil
	} else {
		if pinnedFingerprint != "" {
			return fmt.Errorf("%s sunucu TLS parmak izi eşleşmedi: beklenen %s, sunulan %s", HostKeyMismatchMarker, pinnedFingerprint, fp)
		}
		return fmt.Errorf("TLS sertifika doğrulaması başarısız: %w", verifyErr)
	}
}

var osDialContextFunc = (&net.Dialer{
	Timeout:   10 * time.Second,
	KeepAlive: 30 * time.Second,
}).DialContext

var publicDNSLookupFunc = lookupPublicDNSForHost

func isDNSLookupFailure(err error) bool {
	if err == nil {
		return false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such host") || strings.Contains(msg, "server misbehaving")
}

func lookupPublicDNSForHost(ctx context.Context, host string) ([]string, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, errors.New("boş alan adı")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	publicServers := []string{"1.1.1.1:53", "8.8.8.8:53"}
	var lastErr error
	for _, dnsAddr := range publicServers {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		serverAddr := dnsAddr
		resolver := &net.Resolver{
			PreferGo: true,
			Dial: func(dCtx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(dCtx, "udp", serverAddr)
			},
		}
		rCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		addrs, err := resolver.LookupHost(rCtx, host)
		cancel()
		if err != nil {
			lastErr = err
			continue
		}

		var v4, v6 []string
		for _, a := range addrs {
			ip := net.ParseIP(strings.TrimSpace(a))
			if ip == nil || ip.IsLoopback() || ip.IsUnspecified() {
				continue
			}
			if ip.To4() != nil {
				v4 = append(v4, ip.String())
			} else {
				v6 = append(v6, ip.String())
			}
		}
		ordered := append(v4, v6...)
		if len(ordered) > 0 {
			return ordered, nil
		}
	}

	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("genel DNS yanıtında adres bulunamadı: %s", host)
}

func dialOSOrPublicDNSForTsNet(ctx context.Context, network, addr, host, port string, isTsNet bool) (net.Conn, error) {
	conn, err := osDialContextFunc(ctx, network, addr)
	if err == nil || !isTsNet || !isDNSLookupFailure(err) || publicDNSLookupFunc == nil {
		return conn, err
	}

	resolvedIPs, dnsErr := publicDNSLookupFunc(ctx, host)
	if dnsErr != nil || len(resolvedIPs) == 0 {
		return nil, err
	}

	targetPort := port
	if targetPort == "" {
		targetPort = "443"
	}
	for _, resolvedIP := range resolvedIPs {
		dConn, dErr := osDialContextFunc(ctx, network, net.JoinHostPort(resolvedIP, targetPort))
		if dErr == nil {
			return dConn, nil
		}
	}
	return nil, err
}

func dialNCShareEndpoint(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
		port = ""
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	ip := net.ParseIP(host)
	isTsNet := strings.HasSuffix(strings.ToLower(host), ".ts.net")
	isTailnetTarget := (ip != nil && isTailscaleCGNAT(ip)) || isTsNet

	if isTailnetTarget && CanDialEmbeddedTailscale() {
		conn, derr := DialEmbeddedTailscale(ctx, network, addr)
		if derr == nil {
			return conn, nil
		}
		// Fallback briefly to OS network in case system Tailscale or public Funnel is reachable
		if ctx == nil {
			ctx = context.Background()
		}
		osCtx, osCancel := context.WithTimeout(ctx, 3*time.Second)
		osConn, osErr := dialOSOrPublicDNSForTsNet(osCtx, network, addr, host, port, isTsNet)
		osCancel()
		if osErr == nil {
			return osConn, nil
		}
		return nil, fmt.Errorf("gömülü Tailscale: %w; sistem ağı: %v", derr, osErr)
	}

	return dialOSOrPublicDNSForTsNet(ctx, network, addr, host, port, isTsNet)
}

const ncshareEndpointProbeTimeout = 35 * time.Second

func (s *NCShareFileSource) probeEndpoint(ctx context.Context, ep string) error {
	probeURL := fmt.Sprintf("%s/api/v1/share/%s/info", ep, s.payload.ShareID)
	probeCtx, cancel := context.WithTimeout(ctx, ncshareEndpointProbeTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, probeURL, nil)
	if err != nil {
		return err
	}

	req.Header.Set(HeaderNCShareAuthorization, "Bearer "+s.payload.Token)
	req.Header.Set(HeaderNCShareClientID, s.clientID)
	if s.clientName != "" {
		req.Header.Set(HeaderNCShareClientName, s.clientName)
	}
	if s.pin != "" {
		req.Header.Set(HeaderNCSharePIN, s.pin)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		return nil
	}

	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	var errResp NCShareErrorResponse
	if json.Unmarshal(bodyBytes, &errResp) == nil {
		switch errResp.Error.Code {
		case NCShareErrInvalidPIN, NCShareErrPINLocked, NCShareErrShareExpired, NCShareErrSessionRevoked:
			// ShareID and 256-bit Bearer Token matched on this host; allow
			// the subsequent operation to surface the specific PIN/expiry/revocation error.
			return nil
		}
	}

	return s.parseErrorBytes(resp.StatusCode, resp.Status, bodyBytes)
}

func (s *NCShareFileSource) getActiveEndpoint(ctx context.Context) (string, error) {
	s.mu.RLock()
	if s.activeEndpoint != "" {
		ep := s.activeEndpoint
		s.mu.RUnlock()
		return ep, nil
	}
	s.mu.RUnlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeEndpoint != "" {
		return s.activeEndpoint, nil
	}

	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	endpoints := prioritizeEndpoints(s.payload.Endpoints)
	if len(endpoints) == 0 {
		return "", errors.New("ncshare sunucu uç noktası bulunamadı")
	}

	// Probe all endpoints concurrently so unreachable LAN/VPN addresses do not
	// delay or starve slower remote tunnels (e.g. Cloudflare Quick Tunnels).
	probeGroupCtx, cancelAll := context.WithCancel(ctx)
	defer cancelAll()

	type probeResult struct {
		idx int
		ep  string
		err error
	}

	results := make(chan probeResult, len(endpoints))
	for i, ep := range endpoints {
		go func(idx int, endpoint string) {
			err := s.probeEndpoint(probeGroupCtx, endpoint)
			results <- probeResult{idx: idx, ep: endpoint, err: err}
		}(i, ep)
	}

	errs := make([]error, len(endpoints))
	for range endpoints {
		res := <-results
		if res.err == nil {
			cancelAll()
			s.activeEndpoint = res.ep
			return s.activeEndpoint, nil
		}
		errs[res.idx] = res.err
	}

	if err := ctx.Err(); err != nil {
		return "", err
	}

	errParts := make([]string, 0, len(endpoints))
	for i, ep := range endpoints {
		if errs[i] != nil {
			errParts = append(errParts, fmt.Sprintf("%s (%v)", ep, errs[i]))
		}
	}
	return "", fmt.Errorf("ncshare sunucusuna bağlanılamadı: %s", strings.Join(errParts, "; "))
}

// -----------------------------------------------------------------------------
// Request Helpers & Error Parsing
// -----------------------------------------------------------------------------

func (s *NCShareFileSource) newRequest(ctx context.Context, method, action string, q url.Values, body io.Reader) (*http.Request, error) {
	endpoint, err := s.getActiveEndpoint(ctx)
	if err != nil {
		return nil, err
	}

	urlStr := fmt.Sprintf("%s/api/v1/share/%s/%s", endpoint, s.payload.ShareID, action)
	if len(q) > 0 {
		urlStr += "?" + q.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, method, urlStr, body)
	if err != nil {
		return nil, err
	}

	req.Header.Set(HeaderNCShareAuthorization, "Bearer "+s.payload.Token)
	req.Header.Set(HeaderNCShareClientID, s.clientID)
	if s.clientName != "" {
		req.Header.Set(HeaderNCShareClientName, s.clientName)
	}
	if s.pin != "" {
		req.Header.Set(HeaderNCSharePIN, s.pin)
	}
	if ctx != nil {
		if id, ok := ctx.Value(ncShareScanIDKey{}).(string); ok && id != "" {
			req.Header.Set(HeaderNCShareScanID, id)
		}
	}

	return req, nil
}

type ncShareScanIDKey struct{}

// WithNCShareScanID, bu bağlamla yapılan NCShare isteklerine tarama kimliği
// başlığını ekletir; sunucu aynı kimlikle gelen listelemeleri tek etkinlik sayar.
func WithNCShareScanID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ncShareScanIDKey{}, id)
}

// NewNCShareScanID crypto/rand ile UUID v4 üretir.
func NewNCShareScanID() string {
	var b [16]byte
	if _, err := cryptorand.Read(b[:]); err != nil {
		return fmt.Sprintf("scan-%d", time.Now().UnixNano())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (s *NCShareFileSource) parseError(resp *http.Response) error {
	if resp == nil {
		return errors.New("bilinmeyen hata: boş sunucu yanıtı")
	}

	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	return s.parseErrorBytes(resp.StatusCode, resp.Status, bodyBytes)
}

func (s *NCShareFileSource) parseErrorBytes(statusCode int, statusText string, bodyBytes []byte) error {
	var errResp NCShareErrorResponse
	var code, msg string
	if err := json.Unmarshal(bodyBytes, &errResp); err == nil && errResp.Error.Code != "" {
		code = errResp.Error.Code
		msg = errResp.Error.Message
	} else {
		msg = strings.TrimSpace(string(bodyBytes))
		if msg == "" {
			msg = statusText
		}
	}

	switch statusCode {
	case http.StatusNotFound:
		if msg != "" {
			return fmt.Errorf("%w: %s", os.ErrNotExist, msg)
		}
		return os.ErrNotExist

	case http.StatusForbidden:
		if code == NCShareErrSessionRevoked {
			return ErrSessionRevoked
		}
		if msg != "" {
			return fmt.Errorf("%w: %s", ErrPermissionDenied, msg)
		}
		return ErrPermissionDenied

	case http.StatusConflict:
		if code == NCShareErrDirectoryNotEmpty || strings.Contains(strings.ToLower(msg), "not empty") {
			if msg != "" {
				return fmt.Errorf("%w: %s", ErrDirNotEmpty, msg)
			}
			return ErrDirNotEmpty
		}
		if code == NCShareErrConflictExists || strings.Contains(strings.ToLower(msg), "cannot overwrite") {
			if msg != "" {
				return fmt.Errorf("%w: %s", ErrConflictExists, msg)
			}
			return ErrConflictExists
		}
		return fmt.Errorf("çakışma hatası (%s): %s", code, msg)

	case http.StatusGone:
		if code == NCShareErrSessionRevoked {
			return ErrSessionRevoked
		}
		if code == NCShareErrShareExpired {
			return ErrMagnetExpired
		}
		return fmt.Errorf("kaynak artık mevcut değil (%s): %s", code, msg)

	case http.StatusUnauthorized:
		if code == NCShareErrInvalidPIN {
			return ErrInvalidPIN
		}
		return fmt.Errorf("yetkisiz erişim: %s", msg)

	case http.StatusTooManyRequests:
		if code == NCShareErrPINLocked {
			return ErrPINLocked
		}
		return fmt.Errorf("çok fazla istek: %s", msg)

	case http.StatusRequestEntityTooLarge:
		return errContentTooLarge

	default:
		return fmt.Errorf("HTTP %d (%s): %s", statusCode, code, msg)
	}
}

func (s *NCShareFileSource) normalizePath(p string) string {
	clean := path.Clean("/" + strings.TrimSpace(p))
	clean = strings.TrimPrefix(clean, "/")
	if clean == "." {
		return ""
	}
	return clean
}

func (s *NCShareFileSource) normalizeDisplayPath(p string) string {
	clean := path.Clean("/" + strings.TrimSpace(p))
	if clean == "." || clean == "" {
		return "/"
	}
	return clean
}

// -----------------------------------------------------------------------------
// 13 FileSource Interface Methods
// -----------------------------------------------------------------------------

// Kind returns the file source kind identifier.
func (s *NCShareFileSource) Kind() FileSourceKind {
	return SourceNCShare
}

// List retrieves the entries in the specified directory.
func (s *NCShareFileSource) List(ctx context.Context, targetPath string) ([]FileEntry, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}

	cleanRel := s.normalizePath(targetPath)
	cleanDisplay := s.normalizeDisplayPath(targetPath)

	q := url.Values{}
	if cleanRel != "" {
		q.Set("path", cleanRel)
	}

	req, err := s.newRequest(ctx, http.MethodGet, "files", q, nil)
	if err != nil {
		return nil, err
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, s.parseError(resp)
	}

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("yanıt okuma hatası: %w", err)
	}

	var rawEntries []FileEntry
	trimmed := bytes.TrimSpace(bodyBytes)
	if bytes.HasPrefix(trimmed, []byte("{")) {
		var wrapper struct {
			Entries []FileEntry `json:"entries"`
		}
		if err := json.Unmarshal(trimmed, &wrapper); err != nil {
			return nil, fmt.Errorf("JSON ayrıştırma hatası: %w", err)
		}
		if wrapper.Entries != nil {
			rawEntries = wrapper.Entries
		} else {
			rawEntries = []FileEntry{}
		}
	} else if err := json.Unmarshal(trimmed, &rawEntries); err != nil {
		return nil, fmt.Errorf("JSON ayrıştırma hatası: %w", err)
	}

	var results []FileEntry
	for _, entry := range rawEntries {
		name := entry.Name
		if name == "." || name == ".." || name == "" {
			continue
		}

		full := path.Join(cleanDisplay, name)
		if cleanDisplay == "/" {
			full = "/" + name
		}

		// Sunucu tarih vermediyse uydurma (şimdiki zaman) yazma: nil kalır.
		var modPtr *time.Time
		modStr := ""
		if entry.ModifiedUtc != nil {
			modUtc := entry.ModifiedUtc.UTC()
			modPtr = &modUtc
			modStr = modUtc.Format("02.01.2006 15:04")
		}

		results = append(results, FileEntry{
			Name:        name,
			FullPath:    full,
			IsDir:       entry.IsDir,
			Size:        entry.Size,
			SizeDisplay: FormatSizeDisplay(entry.Size, entry.IsDir),
			TypeLabel:   ComputeTypeLabel(name, entry.IsDir),
			ModifiedUtc: modPtr,
			ModTimeStr:  modStr,
			Extension:   strings.TrimPrefix(path.Ext(name), "."),
		})
	}

	sort.Slice(results, func(i, j int) bool {
		if results[i].IsDir != results[j].IsDir {
			return results[i].IsDir
		}
		return strings.ToLower(results[i].Name) < strings.ToLower(results[j].Name)
	})

	return results, nil
}

// Download streams a file from the share to the provided writer.
func (s *NCShareFileSource) Download(ctx context.Context, remotePath string, target io.Writer, progress func(transferred int64, total int64)) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	cleanRel := s.normalizePath(remotePath)
	if cleanRel == "" {
		return fmt.Errorf("klasör indirilemez: %s", remotePath)
	}

	q := url.Values{"path": []string{cleanRel}}
	req, err := s.newRequest(ctx, http.MethodGet, "download", q, nil)
	if err != nil {
		return err
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return s.parseError(resp)
	}

	total := resp.ContentLength
	if progress != nil && total > 0 {
		progress(0, total)
	}

	buf := ncshareIOBufPool.Get().([]byte)
	defer ncshareIOBufPool.Put(buf)

	var transferred int64
	for {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}

		nr, rErr := resp.Body.Read(buf)
		if nr > 0 {
			nw, wErr := target.Write(buf[:nr])
			if nw > 0 {
				transferred += int64(nw)
				if progress != nil {
					progress(transferred, total)
				}
			}
			if wErr != nil {
				return wErr
			}
			if nw != nr {
				return io.ErrShortWrite
			}
		}

		if rErr != nil {
			if errors.Is(rErr, io.EOF) {
				break
			}
			return rErr
		}
	}

	return nil
}

// Upload streams a file from the reader to the specified path on the share.
func (s *NCShareFileSource) Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(transferred int64, total int64)) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	cleanRel := s.normalizePath(remotePath)
	if cleanRel == "" {
		return fmt.Errorf("dosya adı belirtilmeden kök dizine yükleme yapılamaz")
	}

	q := url.Values{"path": []string{cleanRel}}
	if modTime != nil && !modTime.IsZero() {
		q.Set("modtime", strconv.FormatInt(modTime.Unix(), 10))
	}

	pr := &ncshareProgressReader{
		r:        source,
		ctx:      ctx,
		total:    totalBytes,
		progress: progress,
	}

	if progress != nil && totalBytes > 0 {
		progress(0, totalBytes)
	}

	req, err := s.newRequest(ctx, http.MethodPut, "upload", q, pr)
	if err != nil {
		return err
	}

	req.ContentLength = totalBytes
	req.Header.Set("Content-Type", "application/octet-stream")
	if modTime != nil && !modTime.IsZero() {
		req.Header.Set(HeaderNCShareModTime, strconv.FormatInt(modTime.Unix(), 10))
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return s.parseError(resp)
	}

	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

// Delete removes a file or directory tree recursively.
func (s *NCShareFileSource) Delete(ctx context.Context, pathStr string) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	cleanRel := s.normalizePath(pathStr)
	if cleanRel == "" {
		return fmt.Errorf("%w: kök paylaşılan dizin silinemez", ErrPermissionDenied)
	}

	q := url.Values{"path": []string{cleanRel}}
	req, err := s.newRequest(ctx, http.MethodDelete, "delete", q, nil)
	if err != nil {
		return err
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return s.parseError(resp)
	}

	return nil
}

// CreateDirectory creates the directory and its ancestors on the share.
func (s *NCShareFileSource) CreateDirectory(ctx context.Context, pathStr string) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	cleanRel := s.normalizePath(pathStr)
	if cleanRel == "" {
		return nil
	}

	q := url.Values{"path": []string{cleanRel}}
	req, err := s.newRequest(ctx, http.MethodPost, "mkdir", q, nil)
	if err != nil {
		return err
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return s.parseError(resp)
	}

	return nil
}

// RemoveEmptyDirectory removes an empty directory on the share.
func (s *NCShareFileSource) RemoveEmptyDirectory(ctx context.Context, pathStr string) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	cleanRel := s.normalizePath(pathStr)
	if cleanRel == "" {
		return fmt.Errorf("%w: kök paylaşılan dizin silinemez", ErrPermissionDenied)
	}

	q := url.Values{"path": []string{cleanRel}}
	req, err := s.newRequest(ctx, http.MethodDelete, "rmdir", q, nil)
	if err != nil {
		return err
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return s.parseError(resp)
	}

	return nil
}

// Exists checks whether a file or directory exists.
func (s *NCShareFileSource) Exists(ctx context.Context, pathStr string) (bool, error) {
	if ctx != nil && ctx.Err() != nil {
		return false, ctx.Err()
	}

	cleanRel := s.normalizePath(pathStr)
	if cleanRel == "" {
		return true, nil
	}

	_, err := s.Stat(ctx, pathStr)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) || os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}

// Stat retrieves metadata for the specified path.
func (s *NCShareFileSource) Stat(ctx context.Context, pathStr string) (*FileEntry, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}

	cleanRel := s.normalizePath(pathStr)
	if cleanRel == "" {
		return &FileEntry{
			Name:        "/",
			FullPath:    "/",
			IsDir:       true,
			Size:        0,
			SizeDisplay: "",
			TypeLabel:   "Klasör",
		}, nil
	}

	q := url.Values{"path": []string{cleanRel}}
	req, err := s.newRequest(ctx, http.MethodGet, "stat", q, nil)
	if err != nil {
		return nil, err
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, s.parseError(resp)
	}

	var fe FileEntry
	if err := json.NewDecoder(resp.Body).Decode(&fe); err != nil {
		return nil, fmt.Errorf("JSON ayrıştırma hatası: %w", err)
	}

	full := s.normalizeDisplayPath(fe.FullPath)
	if fe.Name == "" {
		fe.Name = path.Base(full)
	}

	var modPtr *time.Time
	modStr := ""
	if fe.ModifiedUtc != nil {
		modUtc := fe.ModifiedUtc.UTC()
		modPtr = &modUtc
		modStr = modUtc.Format("02.01.2006 15:04")
	}

	return &FileEntry{
		Name:        fe.Name,
		FullPath:    full,
		IsDir:       fe.IsDir,
		Size:        fe.Size,
		SizeDisplay: FormatSizeDisplay(fe.Size, fe.IsDir),
		TypeLabel:   ComputeTypeLabel(fe.Name, fe.IsDir),
		ModifiedUtc: modPtr,
		ModTimeStr:  modStr,
		Extension:   strings.TrimPrefix(path.Ext(fe.Name), "."),
	}, nil
}

// Rename renames a file or directory within its parent directory.
func (s *NCShareFileSource) Rename(ctx context.Context, oldPath string, newName string) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	if err := validateRenameName(SourceNCShare, newName); err != nil {
		return err
	}

	cleanRel := s.normalizePath(oldPath)
	if cleanRel == "" {
		return fmt.Errorf("%w: kök paylaşılan dizin yeniden adlandırılamaz", ErrPermissionDenied)
	}

	q := url.Values{
		"path":    []string{cleanRel},
		"newname": []string{newName},
	}
	req, err := s.newRequest(ctx, http.MethodPost, "rename", q, nil)
	if err != nil {
		return err
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return s.parseError(resp)
	}

	return nil
}

// GetContent retrieves text file content up to 10MB.
func (s *NCShareFileSource) GetContent(ctx context.Context, pathStr string) (string, error) {
	if ctx != nil && ctx.Err() != nil {
		return "", ctx.Err()
	}

	cleanRel := s.normalizePath(pathStr)
	if cleanRel == "" {
		return "", fmt.Errorf("klasör içeriği metin olarak okunamadı: %s", pathStr)
	}

	q := url.Values{"path": []string{cleanRel}}
	req, err := s.newRequest(ctx, http.MethodGet, "content", q, nil)
	if err != nil {
		return "", err
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", s.parseError(resp)
	}

	var res struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return "", fmt.Errorf("JSON ayrıştırma hatası: %w", err)
	}

	return res.Content, nil
}

// SaveContent writes text file content atomically.
func (s *NCShareFileSource) SaveContent(ctx context.Context, pathStr string, content string) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	cleanRel := s.normalizePath(pathStr)
	if cleanRel == "" {
		return fmt.Errorf("klasöre metin içeriği yazılamaz: %s", pathStr)
	}

	q := url.Values{"path": []string{cleanRel}}
	req, err := s.newRequest(ctx, http.MethodPost, "content", q, strings.NewReader(content))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return s.parseError(resp)
	}

	return nil
}

// OpenDefault downloads the remote file to a private temp directory and opens it with the default OS application.
func (s *NCShareFileSource) OpenDefault(ctx context.Context, pathStr string) error {
	return downloadToPrivateTempAndOpen(ctx, pathStr, func(dlCtx context.Context, w io.Writer) error {
		return s.Download(dlCtx, pathStr, w, nil)
	})
}

// -----------------------------------------------------------------------------
// Auxiliary Methods & Interfaces
// -----------------------------------------------------------------------------

// ShareID returns the share identifier.
func (s *NCShareFileSource) ShareID() string {
	return s.payload.ShareID
}

// MagnetURI returns the magnet URI of the connection profile.
func (s *NCShareFileSource) MagnetURI() string {
	return s.profile.MagnetURI
}

// GetProfile returns the connection profile.
func (s *NCShareFileSource) GetProfile() config.RemoteServerProfile {
	return s.profile
}

// Payload returns a copy of the parsed magnet payload.
func (s *NCShareFileSource) Payload() NCMagnetPayload {
	return s.payload
}

// RemoveEmptyDir implements an alias for RemoveEmptyDirectory.
func (s *NCShareFileSource) RemoveEmptyDir(ctx context.Context, pathStr string) error {
	return s.RemoveEmptyDirectory(ctx, pathStr)
}

// CreateDirectoryTracked implements DirCreationTracker (WP7).
func (s *NCShareFileSource) CreateDirectoryTracked(ctx context.Context, dirPath string) ([]CreatedDir, error) {
	cleanPath := s.normalizePath(dirPath)
	if cleanPath == "" || cleanPath == "/" {
		return nil, nil
	}

	return ensureDirTracked(cleanPath,
		func(p string) string {
			parent := path.Dir(p)
			if parent == "/" || parent == "." {
				return ""
			}
			return parent
		},
		func(p string) (bool, error) {
			fe, err := s.Stat(ctx, p)
			if err != nil {
				return false, err
			}
			return fe.IsDir, nil
		},
		func(p string) error {
			return s.CreateDirectory(ctx, p)
		},
		func(p string) error {
			return s.CreateDirectory(ctx, p)
		},
	)
}

// ResetConnections clears the active endpoint cache, forcing re-discovery on the next request.
func (s *NCShareFileSource) ResetConnections() {
	s.mu.Lock()
	s.activeEndpoint = ""
	s.mu.Unlock()
}

// Close closes idle HTTP connections and resets state.
func (s *NCShareFileSource) Close() error {
	s.mu.Lock()
	s.activeEndpoint = ""
	if s.httpClient != nil {
		if tr, ok := s.httpClient.Transport.(*http.Transport); ok {
			tr.CloseIdleConnections()
		}
	}
	s.mu.Unlock()
	return nil
}

// Heartbeat sends a periodic heartbeat keeping the session active on the host.
func (s *NCShareFileSource) Heartbeat(ctx context.Context, currentPath string) error {
	body, _ := json.Marshal(map[string]string{"current_path": currentPath})
	req, err := s.newRequest(ctx, http.MethodPost, "heartbeat", nil, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return s.parseError(resp)
	}

	return nil
}

// -----------------------------------------------------------------------------
// Streaming Progress Helper
// -----------------------------------------------------------------------------

type ncshareProgressReader struct {
	r           io.Reader
	ctx         context.Context
	transferred int64
	total       int64
	progress    func(transferred int64, total int64)
}

func (pr *ncshareProgressReader) Read(p []byte) (int, error) {
	if pr.ctx != nil && pr.ctx.Err() != nil {
		return 0, pr.ctx.Err()
	}
	n, err := pr.r.Read(p)
	if n > 0 {
		pr.transferred += int64(n)
		if pr.progress != nil {
			pr.progress(pr.transferred, pr.total)
		}
	}
	return n, err
}
