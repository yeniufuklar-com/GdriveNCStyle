package ncommander

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
)

// ---------------------------------------------------------
// Tunnel Capabilities DTO (Wails / UI Status)
// ---------------------------------------------------------

// NCShareTunnelCapabilities describes host tunnel readiness and binary availability.
type NCShareTunnelCapabilities struct {
	CloudflaredAvailable   bool   `json:"cloudflared_available"`
	CloudflaredPath        string `json:"cloudflared_path,omitempty"`
	CloudflaredVersion     string `json:"cloudflared_version,omitempty"`
	CloudflaredInstallable bool   `json:"cloudflared_installable"`
	SSHAvailable           bool   `json:"ssh_available"`
	UPnPSupported          bool   `json:"upnp_supported"`
	Platform               string `json:"platform,omitempty"`
}

// ---------------------------------------------------------
// Feature F3: Parallel Public (WAN) IP Discovery
// ---------------------------------------------------------

const (
	defaultPublicIPTimeout  = 2500 * time.Millisecond
	maxPublicIPBodyBytes    = 256
	defaultSSDPAddr         = "239.255.255.250:1900"
	defaultSSDPTimeout      = 2500 * time.Millisecond
	maxUPnPDescBodyBytes    = 1 << 20
	maxCloudflaredSizeBytes = 200 << 20
)

var (
	defaultPublicIPEndpoints = []string{
		"https://api.ipify.org",
		"https://ipv4.icanhazip.com",
		"https://v4.ident.me",
		"https://checkip.amazonaws.com",
	}
	publicIPHTTPClient = &http.Client{Timeout: defaultPublicIPTimeout}

	defaultUPnPHTTPClient = &http.Client{Timeout: 3 * time.Second}

	cloudflaredReleaseBaseURL = "https://github.com/cloudflare/cloudflared/releases/latest/download"
	cloudflaredHTTPClient     = &http.Client{Timeout: 2 * time.Minute}
	lookPathFunc              = exec.LookPath
	installCloudflaredMu      sync.Mutex
)

// DiscoverPublicIP queries multiple public IP echo endpoints in parallel with a 2.5s timeout
// and returns the first valid global IPv4/public IP address.
func DiscoverPublicIP(ctx context.Context) (string, error) {
	return discoverPublicIP(ctx, defaultPublicIPEndpoints, publicIPHTTPClient, defaultPublicIPTimeout)
}

func discoverPublicIP(ctx context.Context, endpoints []string, client *http.Client, timeout time.Duration) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(endpoints) == 0 {
		return "", errors.New("no public IP discovery endpoints configured")
	}
	if client == nil {
		client = publicIPHTTPClient
	}
	if timeout <= 0 {
		timeout = defaultPublicIPTimeout
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type ipResult struct {
		ip  string
		err error
	}

	ch := make(chan ipResult, len(endpoints))
	var wg sync.WaitGroup

	for _, ep := range endpoints {
		endpoint := strings.TrimSpace(ep)
		if endpoint == "" {
			continue
		}
		wg.Add(1)
		go func(target string) {
			defer wg.Done()
			ip, err := fetchPublicIP(reqCtx, client, target)
			ch <- ipResult{ip: ip, err: err}
		}(endpoint)
	}

	go func() {
		wg.Wait()
		close(ch)
	}()

	var lastErr error
	for res := range ch {
		if res.err == nil && res.ip != "" {
			return res.ip, nil
		}
		if res.err != nil {
			lastErr = res.err
		}
	}

	if reqCtx.Err() != nil {
		if lastErr != nil {
			return "", fmt.Errorf("public IP discovery failed (%v): %w", reqCtx.Err(), lastErr)
		}
		return "", reqCtx.Err()
	}
	if lastErr != nil {
		return "", fmt.Errorf("public IP discovery failed: %w", lastErr)
	}
	return "", errors.New("public IP discovery failed: no valid IP returned")
}

func fetchPublicIP(ctx context.Context, client *http.Client, endpoint string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "NCommander-NCShare/1.0")
	req.Header.Set("Accept", "text/plain")

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("unexpected HTTP status %d from %s", resp.StatusCode, endpoint)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPublicIPBodyBytes))
	if err != nil {
		return "", err
	}

	ip, ok := parsePublicIP(string(body))
	if !ok {
		return "", fmt.Errorf("invalid or non-public IP returned by %s", endpoint)
	}
	return ip, nil
}

// parsePublicIP validates and normalizes an IP string, rejecting private, loopback,
// link-local, multicast, unspecified, and CGNAT (100.64.0.0/10) addresses.
func parsePublicIP(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	ip := net.ParseIP(s)
	if ip == nil {
		return "", false
	}
	if !ip.IsGlobalUnicast() || ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return "", false
	}
	if ip4 := ip.To4(); ip4 != nil {
		// Reject Carrier-Grade NAT 100.64.0.0/10 (RFC 6598, e.g., Tailscale/ISP CGNAT)
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return "", false
		}
		return ip4.String(), true
	}
	return ip.String(), true
}

// ---------------------------------------------------------
// Feature F4: Pure-Go SSDP + SOAP IGD UPnP Port Mapping
// ---------------------------------------------------------

var ssdpSearchTargets = []string{
	"urn:schemas-upnp-org:device:InternetGatewayDevice:1",
	"urn:schemas-upnp-org:service:WANIPConnection:1",
	"urn:schemas-upnp-org:service:WANPPPConnection:1",
}

type upnpOptions struct {
	ssdpAddr    string
	ssdpTimeout time.Duration
	httpClient  *http.Client
	localIPFunc func(controlURL string) (string, error)
	discoverFn  func(ctx context.Context) (*upnpIGDService, error)
}

func defaultUPnPOptions() upnpOptions {
	return upnpOptions{
		ssdpAddr:    defaultSSDPAddr,
		ssdpTimeout: defaultSSDPTimeout,
		httpClient:  defaultUPnPHTTPClient,
		localIPFunc: determineUPnPInternalClient,
	}
}

type upnpIGDService struct {
	serviceType string
	controlURL  string
	locationURL string
}

type upnpRootDesc struct {
	XMLName xml.Name   `xml:"root"`
	URLBase string     `xml:"URLBase"`
	Device  upnpDevice `xml:"device"`
}

type upnpDevice struct {
	DeviceType  string        `xml:"deviceType"`
	ServiceList []upnpService `xml:"serviceList>service"`
	DeviceList  []upnpDevice  `xml:"deviceList>device"`
}

type upnpService struct {
	ServiceType string `xml:"serviceType"`
	ControlURL  string `xml:"controlURL"`
}

// UPnPAddPortMapping discovers a UPnP IGD router via SSDP M-SEARCH and requests an
// external->internal port mapping, returning the router's reported external IP (if available).
func UPnPAddPortMapping(ctx context.Context, internalPort, externalPort int, protocol, description string, leaseDuration int) (string, error) {
	return upnpAddPortMapping(ctx, internalPort, externalPort, protocol, description, leaseDuration, defaultUPnPOptions())
}

// UPnPDeletePortMapping discovers a UPnP IGD router and removes a previously mapped external port.
func UPnPDeletePortMapping(ctx context.Context, externalPort int, protocol string) error {
	return upnpDeletePortMapping(ctx, externalPort, protocol, defaultUPnPOptions())
}

func normalizeUPnPProtocol(proto string) (string, error) {
	p := strings.ToUpper(strings.TrimSpace(proto))
	if p == "" {
		p = "TCP"
	}
	if p != "TCP" && p != "UDP" {
		return "", fmt.Errorf("invalid UPnP protocol %q: must be TCP or UDP", proto)
	}
	return p, nil
}

func upnpAddPortMapping(ctx context.Context, internalPort, externalPort int, protocol, description string, leaseDuration int, opts upnpOptions) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if internalPort < 1 || internalPort > 65535 {
		return "", fmt.Errorf("invalid internalPort %d: must be 1..65535", internalPort)
	}
	if externalPort < 1 || externalPort > 65535 {
		return "", fmt.Errorf("invalid externalPort %d: must be 1..65535", externalPort)
	}
	normProto, err := normalizeUPnPProtocol(protocol)
	if err != nil {
		return "", err
	}
	if leaseDuration < 0 {
		leaseDuration = 0
	}

	opts = fillDefaultUPnPOptions(opts)

	var igd *upnpIGDService
	if opts.discoverFn != nil {
		igd, err = opts.discoverFn(ctx)
	} else {
		igd, err = discoverUPnPIGD(ctx, opts)
	}
	if err != nil {
		return "", err
	}

	internalClient, err := opts.localIPFunc(igd.controlURL)
	if err != nil || internalClient == "" {
		return "", fmt.Errorf("failed to determine UPnP internal client IP: %w", err)
	}

	desc := strings.TrimSpace(description)
	if desc == "" {
		desc = "NCommander NCShare"
	}

	soapBody := fmt.Sprintf(
		`<?xml version="1.0" encoding="utf-8"?>`+
			`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">`+
			`<s:Body>`+
			`<u:AddPortMapping xmlns:u="%s">`+
			`<NewRemoteHost></NewRemoteHost>`+
			`<NewExternalPort>%d</NewExternalPort>`+
			`<NewProtocol>%s</NewProtocol>`+
			`<NewInternalPort>%d</NewInternalPort>`+
			`<NewInternalClient>%s</NewInternalClient>`+
			`<NewEnabled>1</NewEnabled>`+
			`<NewPortMappingDescription>%s</NewPortMappingDescription>`+
			`<NewLeaseDuration>%d</NewLeaseDuration>`+
			`</u:AddPortMapping>`+
			`</s:Body>`+
			`</s:Envelope>`,
		escapeXMLText(igd.serviceType),
		externalPort,
		escapeXMLText(normProto),
		internalPort,
		escapeXMLText(internalClient),
		escapeXMLText(desc),
		leaseDuration,
	)

	if _, err := callUPnPSOAP(ctx, opts.httpClient, igd.controlURL, igd.serviceType, "AddPortMapping", soapBody); err != nil {
		return "", err
	}

	// Best-effort query for router external IP; AddPortMapping already succeeded.
	extIPBody := fmt.Sprintf(
		`<?xml version="1.0" encoding="utf-8"?>`+
			`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">`+
			`<s:Body>`+
			`<u:GetExternalIPAddress xmlns:u="%s"></u:GetExternalIPAddress>`+
			`</s:Body>`+
			`</s:Envelope>`,
		escapeXMLText(igd.serviceType),
	)

	respBytes, err := callUPnPSOAP(ctx, opts.httpClient, igd.controlURL, igd.serviceType, "GetExternalIPAddress", extIPBody)
	if err != nil {
		return "", nil
	}

	extIP := parseXMLElementText(respBytes, "NewExternalIPAddress")
	if ip := net.ParseIP(strings.TrimSpace(extIP)); ip != nil && !ip.IsUnspecified() {
		if ip4 := ip.To4(); ip4 != nil {
			return ip4.String(), nil
		}
		return ip.String(), nil
	}
	return "", nil
}

func upnpDeletePortMapping(ctx context.Context, externalPort int, protocol string, opts upnpOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if externalPort < 1 || externalPort > 65535 {
		return fmt.Errorf("invalid externalPort %d: must be 1..65535", externalPort)
	}
	normProto, err := normalizeUPnPProtocol(protocol)
	if err != nil {
		return err
	}

	opts = fillDefaultUPnPOptions(opts)

	var igd *upnpIGDService
	if opts.discoverFn != nil {
		igd, err = opts.discoverFn(ctx)
	} else {
		igd, err = discoverUPnPIGD(ctx, opts)
	}
	if err != nil {
		return err
	}

	soapBody := fmt.Sprintf(
		`<?xml version="1.0" encoding="utf-8"?>`+
			`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">`+
			`<s:Body>`+
			`<u:DeletePortMapping xmlns:u="%s">`+
			`<NewRemoteHost></NewRemoteHost>`+
			`<NewExternalPort>%d</NewExternalPort>`+
			`<NewProtocol>%s</NewProtocol>`+
			`</u:DeletePortMapping>`+
			`</s:Body>`+
			`</s:Envelope>`,
		escapeXMLText(igd.serviceType),
		externalPort,
		escapeXMLText(normProto),
	)

	_, err = callUPnPSOAP(ctx, opts.httpClient, igd.controlURL, igd.serviceType, "DeletePortMapping", soapBody)
	return err
}

func fillDefaultUPnPOptions(opts upnpOptions) upnpOptions {
	if strings.TrimSpace(opts.ssdpAddr) == "" {
		opts.ssdpAddr = defaultSSDPAddr
	}
	if opts.ssdpTimeout <= 0 {
		opts.ssdpTimeout = defaultSSDPTimeout
	}
	if opts.httpClient == nil {
		opts.httpClient = defaultUPnPHTTPClient
	}
	if opts.localIPFunc == nil {
		opts.localIPFunc = determineUPnPInternalClient
	}
	return opts
}

func discoverUPnPIGD(ctx context.Context, opts upnpOptions) (*upnpIGDService, error) {
	dstAddr, err := net.ResolveUDPAddr("udp4", opts.ssdpAddr)
	if err != nil {
		return nil, fmt.Errorf("invalid SSDP address %q: %w", opts.ssdpAddr, err)
	}

	pc, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return nil, fmt.Errorf("failed to open SSDP UDP socket: %w", err)
	}
	defer pc.Close()

	stopWatch := context.AfterFunc(ctx, func() {
		_ = pc.Close()
	})
	defer stopWatch()

	for _, st := range ssdpSearchTargets {
		msg := fmt.Sprintf(
			"M-SEARCH * HTTP/1.1\r\nHOST: %s\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: %s\r\n\r\n",
			opts.ssdpAddr, st,
		)
		if _, werr := pc.WriteTo([]byte(msg), dstAddr); werr != nil {
			return nil, fmt.Errorf("failed to send SSDP M-SEARCH: %w", werr)
		}
	}

	deadline := time.Now().Add(opts.ssdpTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = pc.SetReadDeadline(deadline)

	buf := make([]byte, 8192)
	seenLocations := make(map[string]bool)
	var lastFetchErr error

	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		n, _, rerr := pc.ReadFrom(buf)
		if n > 0 {
			loc := parseSSDPResponseLocation(string(buf[:n]))
			if loc != "" && !seenLocations[loc] {
				seenLocations[loc] = true
				igd, ferr := fetchIGDService(ctx, opts.httpClient, loc)
				if ferr == nil && igd != nil {
					return igd, nil
				}
				if ferr != nil {
					lastFetchErr = ferr
				}
			}
		}
		if rerr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if ne, ok := rerr.(net.Error); ok && ne.Timeout() {
				break
			}
			break
		}
	}

	if lastFetchErr != nil {
		return nil, fmt.Errorf("no usable UPnP IGD router discovered: %w", lastFetchErr)
	}
	return nil, errors.New("no UPnP IGD router responded to SSDP M-SEARCH")
}

func parseSSDPResponseLocation(packet string) string {
	normalized := strings.ReplaceAll(packet, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	if len(lines) == 0 {
		return ""
	}
	statusLine := strings.ToUpper(strings.TrimSpace(lines[0]))
	if !strings.HasPrefix(statusLine, "HTTP/1.") || !strings.Contains(statusLine, " 200") {
		return ""
	}
	for _, line := range lines[1:] {
		idx := strings.IndexByte(line, ':')
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		if strings.EqualFold(key, "LOCATION") {
			rawLoc := strings.TrimSpace(line[idx+1:])
			u, err := url.Parse(rawLoc)
			if err != nil || u.Host == "" {
				return ""
			}
			scheme := strings.ToLower(u.Scheme)
			if scheme != "http" && scheme != "https" {
				return ""
			}
			return u.String()
		}
	}
	return ""
}

func fetchIGDService(ctx context.Context, client *http.Client, locationURL string) (*upnpIGDService, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, locationURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("UPnP description fetch returned HTTP %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxUPnPDescBodyBytes))
	if err != nil {
		return nil, err
	}

	var root upnpRootDesc
	if err := xml.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("failed to parse UPnP device XML: %w", err)
	}

	baseURL, err := url.Parse(locationURL)
	if err != nil {
		return nil, err
	}
	if ub := strings.TrimSpace(root.URLBase); ub != "" {
		if parsedUB, uerr := url.Parse(ub); uerr == nil && parsedUB.Host != "" {
			scheme := strings.ToLower(parsedUB.Scheme)
			if scheme == "http" || scheme == "https" {
				baseURL = parsedUB
			}
		}
	}

	svcType, ctrlRaw, ok := findIGDServiceRecursive(&root.Device)
	if !ok {
		return nil, errors.New("WANIPConnection or WANPPPConnection service not found in IGD descriptor")
	}

	ctrlParsed, err := url.Parse(strings.TrimSpace(ctrlRaw))
	if err != nil {
		return nil, fmt.Errorf("invalid UPnP controlURL %q: %w", ctrlRaw, err)
	}
	resolved := baseURL.ResolveReference(ctrlParsed)
	scheme := strings.ToLower(resolved.Scheme)
	if (scheme != "http" && scheme != "https") || resolved.Host == "" {
		return nil, fmt.Errorf("resolved UPnP controlURL is invalid: %q", resolved.String())
	}

	return &upnpIGDService{
		serviceType: svcType,
		controlURL:  resolved.String(),
		locationURL: locationURL,
	}, nil
}

func findIGDServiceRecursive(dev *upnpDevice) (serviceType string, controlURL string, ok bool) {
	if dev == nil {
		return "", "", false
	}

	preferred := []string{
		"urn:schemas-upnp-org:service:WANIPConnection:2",
		"urn:schemas-upnp-org:service:WANIPConnection:1",
		"urn:schemas-upnp-org:service:WANPPPConnection:2",
		"urn:schemas-upnp-org:service:WANPPPConnection:1",
	}

	for _, target := range preferred {
		for _, svc := range dev.ServiceList {
			if strings.EqualFold(strings.TrimSpace(svc.ServiceType), target) && strings.TrimSpace(svc.ControlURL) != "" {
				return strings.TrimSpace(svc.ServiceType), strings.TrimSpace(svc.ControlURL), true
			}
		}
	}

	for i := range dev.DeviceList {
		if st, cu, found := findIGDServiceRecursive(&dev.DeviceList[i]); found {
			return st, cu, true
		}
	}
	return "", "", false
}

func determineUPnPInternalClient(controlURL string) (string, error) {
	u, err := url.Parse(controlURL)
	if err != nil {
		return "", err
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		if strings.EqualFold(u.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}

	target := net.JoinHostPort(host, port)
	targetIP := net.ParseIP(host)
	allowLoopback := targetIP != nil && targetIP.IsLoopback()

	if conn, derr := net.DialTimeout("udp4", target, 1*time.Second); derr == nil {
		defer conn.Close()
		if udpAddr, ok := conn.LocalAddr().(*net.UDPAddr); ok && udpAddr.IP != nil {
			if ip4 := udpAddr.IP.To4(); ip4 != nil && !ip4.IsUnspecified() {
				if !ip4.IsLoopback() || allowLoopback {
					return ip4.String(), nil
				}
			}
		}
	}

	ips, err := getLocalIPs()
	if err == nil && len(ips) > 0 {
		return ips[0], nil
	}
	if allowLoopback {
		return "127.0.0.1", nil
	}
	return "", errors.New("no active local IPv4 address available for UPnP")
}

func callUPnPSOAP(ctx context.Context, client *http.Client, controlURL, serviceType, action, body string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, controlURL, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", fmt.Sprintf(`"%s#%s"`, serviceType, action))

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("UPnP %s request failed: %w", action, err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxUPnPDescBodyBytes))
	if err != nil {
		return nil, fmt.Errorf("UPnP %s read failed: %w", action, err)
	}

	errCode := parseXMLElementText(respBytes, "errorCode")
	errDesc := parseXMLElementText(respBytes, "errorDescription")
	faultStr := parseXMLElementText(respBytes, "faultstring")
	if resp.StatusCode != http.StatusOK || errCode != "" || errDesc != "" || faultStr != "" {
		if errCode != "" || errDesc != "" {
			return nil, fmt.Errorf("UPnP %s SOAP fault (HTTP %d, code=%s): %s", action, resp.StatusCode, errCode, errDesc)
		}
		if faultStr != "" {
			return nil, fmt.Errorf("UPnP %s SOAP fault (HTTP %d): %s", action, resp.StatusCode, faultStr)
		}
		return nil, fmt.Errorf("UPnP %s failed with HTTP %d", action, resp.StatusCode)
	}

	return respBytes, nil
}

func escapeXMLText(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

func parseXMLElementText(data []byte, localName string) string {
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		if se, ok := tok.(xml.StartElement); ok && strings.EqualFold(se.Name.Local, localName) {
			var val string
			if derr := dec.DecodeElement(&val, &se); derr == nil {
				return strings.TrimSpace(val)
			}
		}
	}
}

// ---------------------------------------------------------
// Feature F5: cloudflared Resolution, Capabilities & Install
// ---------------------------------------------------------

func cloudflaredBinName() string {
	return cloudflaredBinNameForOS(runtime.GOOS)
}

func cloudflaredBinNameForOS(goos string) string {
	if goos == "windows" {
		return "cloudflared.exe"
	}
	return "cloudflared"
}

// ResolveCloudflaredBinary locates the cloudflared binary in PATH or appdir/bin/cloudflared(.exe).
func ResolveCloudflaredBinary() string {
	if lookPathFunc != nil {
		if p, err := lookPathFunc("cloudflared"); err == nil && strings.TrimSpace(p) != "" {
			return p
		}
	}
	candidate := appdir.Path("bin", cloudflaredBinName())
	if isExecutableFile(candidate, runtime.GOOS) {
		return candidate
	}
	return ""
}

func isExecutableFile(path string, goos string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() || fi.Size() == 0 {
		return false
	}
	if goos != "windows" && fi.Mode().Perm()&0o111 == 0 {
		return false
	}
	return true
}

func cloudflaredAssetForPlatform(goos, goarch string) (assetName string, isTarGz bool, err error) {
	switch goos + "/" + goarch {
	case "linux/amd64":
		return "cloudflared-linux-amd64", false, nil
	case "linux/arm64":
		return "cloudflared-linux-arm64", false, nil
	case "linux/arm":
		return "cloudflared-linux-arm", false, nil
	case "linux/386":
		return "cloudflared-linux-386", false, nil
	case "windows/amd64":
		return "cloudflared-windows-amd64.exe", false, nil
	case "windows/386":
		return "cloudflared-windows-386.exe", false, nil
	case "darwin/amd64":
		return "cloudflared-darwin-amd64.tgz", true, nil
	case "darwin/arm64":
		return "cloudflared-darwin-arm64.tgz", true, nil
	default:
		return "", false, fmt.Errorf("unsupported platform for automatic cloudflared installation: %s/%s", goos, goarch)
	}
}

// GetTunnelCapabilities reports available tunnel backends and cloudflared binary status.
func GetTunnelCapabilities() NCShareTunnelCapabilities {
	binPath := ResolveCloudflaredBinary()
	var version string
	if binPath != "" {
		vctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		vcmd := exec.CommandContext(vctx, binPath, "--version")
		hideCmdWindow(vcmd)
		out, err := vcmd.CombinedOutput()
		cancel()
		if err == nil {
			for _, line := range strings.Split(string(out), "\n") {
				trimmed := strings.TrimSpace(line)
				if trimmed != "" {
					version = trimmed
					break
				}
			}
		}
	}

	_, _, assetErr := cloudflaredAssetForPlatform(runtime.GOOS, runtime.GOARCH)

	return NCShareTunnelCapabilities{
		CloudflaredAvailable:   binPath != "",
		CloudflaredPath:        binPath,
		CloudflaredVersion:     version,
		CloudflaredInstallable: assetErr == nil,
		SSHAvailable:           true,
		UPnPSupported:          true,
		Platform:               runtime.GOOS + "/" + runtime.GOARCH,
	}
}

// IsManagedCloudflared reports whether cloudflared is installed inside appdir/bin.
func IsManagedCloudflared() bool {
	name := "cloudflared"
	if runtime.GOOS == "windows" {
		name = "cloudflared.exe"
	}
	localBin := appdir.Path("bin", name)
	st, err := os.Stat(localBin)
	return err == nil && !st.IsDir()
}

// RemoveCloudflared removes the managed cloudflared binary from appdir/bin.
func RemoveCloudflared() error {
	name := "cloudflared"
	if runtime.GOOS == "windows" {
		name = "cloudflared.exe"
	}
	localBin := appdir.Path("bin", name)
	if _, err := os.Stat(localBin); errors.Is(err, os.ErrNotExist) {
		if sysPath, lerr := lookPathFunc("cloudflared"); lerr == nil && sysPath != "" {
			return fmt.Errorf("cloudflared sistem genelinde kurulu (%s); işletim sistemi paket yöneticisi (winget/apt) ile kaldırabilirsiniz", sysPath)
		}
		return nil
	}
	if err := os.Remove(localBin); err != nil {
		return fmt.Errorf("cloudflared kaldırılamadı (aktif bir paylaşımda çalışıyor olabilir, önce paylaşımı durdurun): %w", err)
	}
	return nil
}

// InstallCloudflared downloads and atomically installs cloudflared into appdir/bin/.
func InstallCloudflared(ctx context.Context) (string, error) {
	installCloudflaredMu.Lock()
	defer installCloudflaredMu.Unlock()

	return installCloudflared(ctx, runtime.GOOS, runtime.GOARCH, cloudflaredReleaseBaseURL, cloudflaredHTTPClient)
}

func installCloudflared(ctx context.Context, goos, goarch, baseURL string, client *http.Client) (string, error) {
	assetName, isTarGz, err := cloudflaredAssetForPlatform(goos, goarch)
	if err != nil {
		return "", err
	}

	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	if client == nil {
		client = cloudflaredHTTPClient
	}
	if strings.TrimSpace(baseURL) == "" {
		baseURL = cloudflaredReleaseBaseURL
	}

	downloadURL := strings.TrimRight(baseURL, "/") + "/" + assetName
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return "", fmt.Errorf("failed to create download request: %w", err)
	}
	req.Header.Set("User-Agent", "NCommander-NCShare/1.0")

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("failed to download cloudflared from %s: %w", downloadURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("cloudflared download returned HTTP %d", resp.StatusCode)
	}

	binDir := appdir.Path("bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return "", fmt.Errorf("failed to create bin directory %s: %w", binDir, err)
	}

	destPath := filepath.Join(binDir, cloudflaredBinNameForOS(goos))

	var payloadReader io.Reader = io.LimitReader(resp.Body, maxCloudflaredSizeBytes)
	if isTarGz {
		gzr, gerr := gzip.NewReader(payloadReader)
		if gerr != nil {
			return "", fmt.Errorf("failed to open cloudflared tgz archive: %w", gerr)
		}
		defer gzr.Close()

		tr := tar.NewReader(gzr)
		found := false
		for {
			hdr, terr := tr.Next()
			if errors.Is(terr, io.EOF) {
				break
			}
			if terr != nil {
				return "", fmt.Errorf("failed reading cloudflared tar archive: %w", terr)
			}
			if hdr.Typeflag == tar.TypeReg && filepath.Base(hdr.Name) == "cloudflared" {
				payloadReader = io.LimitReader(tr, maxCloudflaredSizeBytes)
				found = true
				break
			}
		}
		if !found {
			return "", errors.New("cloudflared binary not found inside .tgz archive")
		}
	}

	tmpFile, err := os.CreateTemp(binDir, ".cloudflared-install-*")
	if err != nil {
		return "", fmt.Errorf("failed to create temporary binary file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTemp := true
	defer func() {
		if cleanupTemp {
			_ = os.Remove(tmpPath)
		}
	}()

	written, err := io.Copy(tmpFile, payloadReader)
	if err != nil {
		_ = tmpFile.Close()
		return "", fmt.Errorf("failed writing cloudflared binary: %w", err)
	}
	if written == 0 {
		_ = tmpFile.Close()
		return "", errors.New("downloaded cloudflared binary is empty")
	}
	if err := tmpFile.Chmod(0o755); err != nil {
		_ = tmpFile.Close()
		return "", fmt.Errorf("failed setting executable permission: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return "", fmt.Errorf("failed syncing cloudflared binary: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return "", fmt.Errorf("failed closing temporary binary file: %w", err)
	}

	if err := os.Rename(tmpPath, destPath); err != nil {
		return "", fmt.Errorf("failed moving cloudflared binary into place: %w", err)
	}
	cleanupTemp = false

	return destPath, nil
}
