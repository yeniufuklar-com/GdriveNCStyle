package ncommander

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
)

// ---------------------------------------------------------
// F3: DiscoverPublicIP Tests
// ---------------------------------------------------------

func TestDiscoverPublicIP_FirstValidWinsParallel(t *testing.T) {
	t.Parallel()

	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(1200 * time.Millisecond):
			_, _ = w.Write([]byte("198.51.100.99"))
		}
	}))
	defer slowSrv.Close()

	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream error", http.StatusBadGateway)
	}))
	defer errSrv.Close()

	privateSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("192.168.1.55\n"))
	}))
	defer privateSrv.Close()

	cgnatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("100.64.12.34"))
	}))
	defer cgnatSrv.Close()

	validSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("  203.0.113.42 \n"))
	}))
	defer validSrv.Close()

	start := time.Now()
	ip, err := discoverPublicIP(
		context.Background(),
		[]string{slowSrv.URL, errSrv.URL, privateSrv.URL, cgnatSrv.URL, validSrv.URL},
		&http.Client{Timeout: 2 * time.Second},
		1500*time.Millisecond,
	)
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("discoverPublicIP failed: %v", err)
	}
	if ip != "203.0.113.42" {
		t.Fatalf("got IP %q, want %q", ip, "203.0.113.42")
	}
	if elapsed > 700*time.Millisecond {
		t.Errorf("discoverPublicIP took too long (%v); expected immediate return on first valid response", elapsed)
	}
}

func TestDiscoverPublicIP_RejectsNonPublicIPs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw  string
		want string
		ok   bool
	}{
		{"203.0.113.7\n", "203.0.113.7", true},
		{"198.51.100.9", "198.51.100.9", true},
		{"100.128.0.1", "100.128.0.1", true}, // Outside 100.64.0.0/10
		{"10.0.0.1", "", false},
		{"172.16.5.4", "", false},
		{"192.168.0.1", "", false},
		{"127.0.0.1", "", false},
		{"::1", "", false},
		{"100.64.0.1", "", false},     // CGNAT lower bound
		{"100.127.255.254", "", false}, // CGNAT upper bound
		{"169.254.10.20", "", false},  // Link-local
		{"0.0.0.0", "", false},
		{"224.0.0.1", "", false},       // Multicast
		{"255.255.255.255", "", false}, // Limited broadcast (non-global unicast)
		{"<html>error</html>", "", false},
		{"", "", false},
	}

	for _, tc := range cases {
		got, ok := parsePublicIP(tc.raw)
		if ok != tc.ok || got != tc.want {
			t.Errorf("parsePublicIP(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestDiscoverPublicIP_TimeoutAndContextCancel(t *testing.T) {
	t.Parallel()

	hangSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer hangSrv.Close()

	if _, err := discoverPublicIP(context.Background(), []string{hangSrv.URL}, &http.Client{}, 80*time.Millisecond); err == nil {
		t.Fatal("expected timeout error from discoverPublicIP, got nil")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := discoverPublicIP(ctx, []string{hangSrv.URL}, &http.Client{}, 2*time.Second); err == nil {
		t.Fatal("expected canceled context error, got nil")
	}
}

func TestDiscoverPublicIP_ExportedWrapper(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("198.51.100.77"))
	}))
	defer srv.Close()

	origEndpoints := defaultPublicIPEndpoints
	origClient := publicIPHTTPClient
	defaultPublicIPEndpoints = []string{srv.URL}
	publicIPHTTPClient = srv.Client()
	t.Cleanup(func() {
		defaultPublicIPEndpoints = origEndpoints
		publicIPHTTPClient = origClient
	})

	got, err := DiscoverPublicIP(context.Background())
	if err != nil {
		t.Fatalf("DiscoverPublicIP failed: %v", err)
	}
	if got != "198.51.100.77" {
		t.Fatalf("got %q, want %q", got, "198.51.100.77")
	}
}

// ---------------------------------------------------------
// F4: Pure-Go SSDP + SOAP UPnP Tests
// ---------------------------------------------------------

func TestUPnP_SSDPAndSOAP_AddAndDelete(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var actions []string
	var lastAddBody string
	var lastDeleteBody string
	var lastSOAPAction string

	var httpSrv *httptest.Server
	httpSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/rootDesc.xml":
			w.Header().Set("Content-Type", "text/xml")
			_, _ = fmt.Fprintf(w, `<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
  <URLBase>%s</URLBase>
  <device>
    <deviceType>urn:schemas-upnp-org:device:InternetGatewayDevice:1</deviceType>
    <deviceList>
      <device>
        <deviceType>urn:schemas-upnp-org:device:WANDevice:1</deviceType>
        <deviceList>
          <device>
            <deviceType>urn:schemas-upnp-org:device:WANConnectionDevice:1</deviceType>
            <serviceList>
              <service>
                <serviceType>urn:schemas-upnp-org:service:WANIPConnection:1</serviceType>
                <controlURL>/ctl/IPConn</controlURL>
              </service>
            </serviceList>
          </device>
        </deviceList>
      </device>
    </deviceList>
  </device>
</root>`, httpSrv.URL)
		case "/ctl/IPConn":
			bodyBytes, _ := io.ReadAll(r.Body)
			body := string(bodyBytes)
			soapAction := r.Header.Get("SOAPAction")

			mu.Lock()
			actions = append(actions, soapAction)
			lastSOAPAction = soapAction
			if strings.Contains(soapAction, "#AddPortMapping") {
				lastAddBody = body
			} else if strings.Contains(soapAction, "#DeletePortMapping") {
				lastDeleteBody = body
			}
			mu.Unlock()

			w.Header().Set("Content-Type", `text/xml; charset="utf-8"`)
			switch {
			case strings.Contains(soapAction, "#AddPortMapping"):
				_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:AddPortMappingResponse xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:1"/></s:Body></s:Envelope>`))
			case strings.Contains(soapAction, "#GetExternalIPAddress"):
				_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetExternalIPAddressResponse xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:1"><NewExternalIPAddress>203.0.113.88</NewExternalIPAddress></u:GetExternalIPAddressResponse></s:Body></s:Envelope>`))
			case strings.Contains(soapAction, "#DeletePortMapping"):
				_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:DeletePortMappingResponse xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:1"/></s:Body></s:Envelope>`))
			default:
				http.Error(w, "unknown action", http.StatusBadRequest)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer httpSrv.Close()

	// Real local UDP SSDP responder
	udpConn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen mock SSDP UDP: %v", err)
	}
	defer udpConn.Close()

	var msearchTargets atomic.Int32
	go func() {
		buf := make([]byte, 4096)
		for {
			n, addr, rerr := udpConn.ReadFrom(buf)
			if rerr != nil {
				return
			}
			pkt := string(buf[:n])
			if strings.Contains(pkt, "M-SEARCH") && strings.Contains(pkt, `"ssdp:discover"`) {
				msearchTargets.Add(1)
				reply := fmt.Sprintf(
					"HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=120\r\nlocation: %s/rootDesc.xml\r\nST: urn:schemas-upnp-org:device:InternetGatewayDevice:1\r\n\r\n",
					httpSrv.URL,
				)
				_, _ = udpConn.WriteTo([]byte(reply), addr)
			}
		}
	}()

	opts := upnpOptions{
		ssdpAddr:    udpConn.LocalAddr().String(),
		ssdpTimeout: 1 * time.Second,
		httpClient:  httpSrv.Client(),
	}

	extIP, err := upnpAddPortMapping(context.Background(), 45678, 45678, "tcp", "Share & <Test>", 3600, opts)
	if err != nil {
		t.Fatalf("upnpAddPortMapping failed: %v", err)
	}
	if extIP != "203.0.113.88" {
		t.Errorf("got external IP %q, want %q", extIP, "203.0.113.88")
	}
	if msearchTargets.Load() < 1 {
		t.Errorf("expected SSDP M-SEARCH packets, got %d", msearchTargets.Load())
	}

	if err := upnpDeletePortMapping(context.Background(), 45678, "tcp", opts); err != nil {
		t.Fatalf("upnpDeletePortMapping failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(lastAddBody, "<NewPortMappingDescription>Share &amp; &lt;Test&gt;</NewPortMappingDescription>") {
		t.Errorf("expected XML-escaped description in AddPortMapping SOAP body, got:\n%s", lastAddBody)
	}
	if !strings.Contains(lastAddBody, "<NewProtocol>TCP</NewProtocol>") || !strings.Contains(lastAddBody, "<NewExternalPort>45678</NewExternalPort>") {
		t.Errorf("unexpected AddPortMapping parameters:\n%s", lastAddBody)
	}
	if !strings.Contains(lastDeleteBody, "<NewExternalPort>45678</NewExternalPort>") || !strings.Contains(lastDeleteBody, "<NewProtocol>TCP</NewProtocol>") {
		t.Errorf("unexpected DeletePortMapping parameters:\n%s", lastDeleteBody)
	}
	if lastSOAPAction != `"urn:schemas-upnp-org:service:WANIPConnection:1#DeletePortMapping"` {
		t.Errorf("unexpected last SOAPAction header: %q", lastSOAPAction)
	}
	if len(actions) != 3 {
		t.Errorf("expected 3 SOAP calls (Add, GetExternalIP, Delete), got %d (%v)", len(actions), actions)
	}
}

func TestUPnP_SkipsNonIGDResponderAndUsesWANPPPConnection(t *testing.T) {
	t.Parallel()

	nonIGDSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<root><device><deviceType>urn:schemas-upnp-org:device:MediaRenderer:1</deviceType></device></root>`))
	}))
	defer nonIGDSrv.Close()

	pppSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/igd.xml" {
			_, _ = w.Write([]byte(`<root>
  <device>
    <deviceType>urn:schemas-upnp-org:device:InternetGatewayDevice:1</deviceType>
    <serviceList>
      <service>
        <serviceType>urn:schemas-upnp-org:service:WANPPPConnection:1</serviceType>
        <controlURL>upnp/control/WANPPPConn1</controlURL>
      </service>
    </serviceList>
  </device>
</root>`))
			return
		}
		if r.URL.Path == "/upnp/control/WANPPPConn1" {
			sa := r.Header.Get("SOAPAction")
			if strings.Contains(sa, "#AddPortMapping") {
				_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:AddPortMappingResponse/></s:Body></s:Envelope>`))
				return
			}
			if strings.Contains(sa, "#GetExternalIPAddress") {
				http.Error(w, "unsupported", http.StatusInternalServerError)
				return
			}
		}
		http.NotFound(w, r)
	}))
	defer pppSrv.Close()

	udpConn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen UDP: %v", err)
	}
	defer udpConn.Close()

	var replied atomic.Bool
	go func() {
		buf := make([]byte, 4096)
		for {
			_, addr, rerr := udpConn.ReadFrom(buf)
			if rerr != nil {
				return
			}
			if replied.CompareAndSwap(false, true) {
				_, _ = udpConn.WriteTo([]byte("HTTP/1.1 200 OK\r\nLOCATION: "+nonIGDSrv.URL+"/media.xml\r\n\r\n"), addr)
				_, _ = udpConn.WriteTo([]byte("HTTP/1.1 200 OK\r\nLOCATION: "+pppSrv.URL+"/igd.xml\r\n\r\n"), addr)
			}
		}
	}()

	extIP, err := upnpAddPortMapping(context.Background(), 50000, 50000, "UDP", "PPPShare", 0, upnpOptions{
		ssdpAddr:    udpConn.LocalAddr().String(),
		ssdpTimeout: 1 * time.Second,
		httpClient:  pppSrv.Client(),
	})
	if err != nil {
		t.Fatalf("expected AddPortMapping to succeed even if GetExternalIPAddress fails, got: %v", err)
	}
	if extIP != "" {
		t.Errorf("expected empty external IP when GetExternalIPAddress failed, got %q", extIP)
	}
}

func TestUPnP_SOAPFaultAndInputValidation(t *testing.T) {
	t.Parallel()

	faultSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`<?xml version="1.0"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/">
  <s:Body>
    <s:Fault>
      <faultcode>s:Client</faultcode>
      <faultstring>UPnPError</faultstring>
      <detail>
        <UPnPError xmlns="urn:schemas-upnp-org:control-1-0">
          <errorCode>718</errorCode>
          <errorDescription>ConflictInMappingEntry</errorDescription>
        </UPnPError>
      </detail>
    </s:Fault>
  </s:Body>
</s:Envelope>`))
	}))
	defer faultSrv.Close()

	opts := upnpOptions{
		httpClient:  faultSrv.Client(),
		localIPFunc: func(string) (string, error) { return "192.168.1.50", nil },
		discoverFn: func(context.Context) (*upnpIGDService, error) {
			return &upnpIGDService{
				serviceType: "urn:schemas-upnp-org:service:WANIPConnection:1",
				controlURL:  faultSrv.URL + "/ctl",
			}, nil
		},
	}

	if _, err := upnpAddPortMapping(context.Background(), 0, 8080, "TCP", "x", 0, opts); err == nil {
		t.Error("expected error for internalPort=0")
	}
	if _, err := upnpAddPortMapping(context.Background(), 8080, 70000, "TCP", "x", 0, opts); err == nil {
		t.Error("expected error for externalPort=70000")
	}
	if _, err := upnpAddPortMapping(context.Background(), 8080, 8080, "ICMP", "x", 0, opts); err == nil {
		t.Error("expected error for invalid protocol ICMP")
	}
	if err := upnpDeletePortMapping(context.Background(), 0, "TCP", opts); err == nil {
		t.Error("expected error for delete externalPort=0")
	}

	_, err := upnpAddPortMapping(context.Background(), 8080, 8080, "TCP", "x", 0, opts)
	if err == nil || !strings.Contains(err.Error(), "718") || !strings.Contains(err.Error(), "ConflictInMappingEntry") {
		t.Fatalf("expected SOAP fault details (718 ConflictInMappingEntry), got: %v", err)
	}
}

// ---------------------------------------------------------
// F5: ResolveCloudflaredBinary, Capabilities & Install Tests
// ---------------------------------------------------------

func TestResolveCloudflaredBinary_PathAndAppdirFallback(t *testing.T) {
	tmpDir := t.TempDir()
	restoreAppdir := appdir.Override(tmpDir)
	t.Cleanup(restoreAppdir)

	origLookPath := lookPathFunc
	t.Cleanup(func() { lookPathFunc = origLookPath })

	// 1. PATH hit takes priority
	lookPathFunc = func(file string) (string, error) {
		if file == "cloudflared" {
			return "/usr/local/bin/cloudflared", nil
		}
		return "", errors.New("not found")
	}
	if got := ResolveCloudflaredBinary(); got != "/usr/local/bin/cloudflared" {
		t.Fatalf("expected PATH hit, got %q", got)
	}

	// 2. PATH miss falls back to appdir/bin/cloudflared(.exe)
	lookPathFunc = func(string) (string, error) {
		return "", errors.New("not on PATH")
	}
	if got := ResolveCloudflaredBinary(); got != "" {
		t.Fatalf("expected empty when missing in appdir/bin, got %q", got)
	}

	binDir := appdir.Path("bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir bin failed: %v", err)
	}
	binPath := filepath.Join(binDir, cloudflaredBinName())

	// Non-executable file on POSIX should be rejected
	if err := os.WriteFile(binPath, []byte("binary"), 0o644); err != nil {
		t.Fatalf("write non-exec failed: %v", err)
	}
	if runtime.GOOS != "windows" {
		if got := ResolveCloudflaredBinary(); got != "" {
			t.Fatalf("expected non-executable file to be rejected, got %q", got)
		}
	}

	// Executable file should be resolved
	if err := os.Chmod(binPath, 0o755); err != nil {
		t.Fatalf("chmod failed: %v", err)
	}
	if got := ResolveCloudflaredBinary(); got != binPath {
		t.Fatalf("expected appdir binary %q, got %q", binPath, got)
	}
}

func TestGetTunnelCapabilities_PopulatesAllFields(t *testing.T) {
	tmpDir := t.TempDir()
	restoreAppdir := appdir.Override(tmpDir)
	t.Cleanup(restoreAppdir)

	origLookPath := lookPathFunc
	lookPathFunc = func(string) (string, error) { return "", errors.New("not found") }
	t.Cleanup(func() { lookPathFunc = origLookPath })

	capsMissing := GetTunnelCapabilities()
	if capsMissing.CloudflaredAvailable {
		t.Errorf("expected CloudflaredAvailable=false when missing")
	}
	if !capsMissing.SSHAvailable || !capsMissing.UPnPSupported {
		t.Errorf("expected SSHAvailable=true and UPnPSupported=true, got %+v", capsMissing)
	}
	if capsMissing.Platform != runtime.GOOS+"/"+runtime.GOARCH {
		t.Errorf("unexpected Platform %q", capsMissing.Platform)
	}

	if runtime.GOOS == "windows" {
		return
	}

	binDir := appdir.Path("bin")
	_ = os.MkdirAll(binDir, 0o755)
	binPath := filepath.Join(binDir, cloudflaredBinName())
	script := "#!/bin/sh\necho 'cloudflared version 2026.11.0 (built 2026-11-01)'\n"
	if err := os.WriteFile(binPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write dummy script failed: %v", err)
	}

	caps := GetTunnelCapabilities()
	if !caps.CloudflaredAvailable || caps.CloudflaredPath != binPath {
		t.Fatalf("expected CloudflaredAvailable=true with path %q, got %+v", binPath, caps)
	}
	if !strings.Contains(caps.CloudflaredVersion, "2026.11.0") {
		t.Errorf("expected parsed version line, got %q", caps.CloudflaredVersion)
	}
}

func TestCloudflaredAssetForPlatform_AllPlatforms(t *testing.T) {
	t.Parallel()

	cases := []struct {
		goos      string
		goarch    string
		wantAsset string
		wantTgz   bool
		wantErr   bool
	}{
		{"linux", "amd64", "cloudflared-linux-amd64", false, false},
		{"linux", "arm64", "cloudflared-linux-arm64", false, false},
		{"linux", "arm", "cloudflared-linux-arm", false, false},
		{"linux", "386", "cloudflared-linux-386", false, false},
		{"windows", "amd64", "cloudflared-windows-amd64.exe", false, false},
		{"windows", "386", "cloudflared-windows-386.exe", false, false},
		{"darwin", "amd64", "cloudflared-darwin-amd64.tgz", true, false},
		{"darwin", "arm64", "cloudflared-darwin-arm64.tgz", true, false},
		{"freebsd", "amd64", "", false, true},
		{"windows", "arm64", "", false, true},
	}

	for _, tc := range cases {
		asset, isTgz, err := cloudflaredAssetForPlatform(tc.goos, tc.goarch)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s/%s: err=%v, wantErr=%v", tc.goos, tc.goarch, err, tc.wantErr)
			continue
		}
		if asset != tc.wantAsset || isTgz != tc.wantTgz {
			t.Errorf("%s/%s: got (%q, %v), want (%q, %v)", tc.goos, tc.goarch, asset, isTgz, tc.wantAsset, tc.wantTgz)
		}
	}
}

func buildTestTarGz(t *testing.T, filename string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	if err := tw.WriteHeader(&tar.Header{
		Name: filename,
		Mode: 0o755,
		Size: int64(len(content)),
	}); err != nil {
		t.Fatalf("tar header: %v", err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatalf("tar write: %v", err)
	}
	_ = tw.Close()
	_ = gw.Close()
	return buf.Bytes()
}

func TestInstallCloudflared_RawBinaryAndTarGzAndFailureCleanup(t *testing.T) {
	tmpDir := t.TempDir()
	restoreAppdir := appdir.Override(tmpDir)
	t.Cleanup(restoreAppdir)

	rawPayload := []byte("#!/bin/sh\necho raw-cloudflared\n")
	tgzPayload := buildTestTarGz(t, "cloudflared", []byte("#!/bin/sh\necho darwin-cloudflared\n"))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cloudflared-linux-amd64", "/cloudflared-linux-arm64", "/cloudflared-windows-amd64.exe":
			_, _ = w.Write(rawPayload)
		case "/cloudflared-darwin-arm64.tgz":
			_, _ = w.Write(tgzPayload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. Raw binary via exported InstallCloudflared on supported host platform
	if _, _, err := cloudflaredAssetForPlatform(runtime.GOOS, runtime.GOARCH); err == nil {
		origBase := cloudflaredReleaseBaseURL
		origClient := cloudflaredHTTPClient
		cloudflaredReleaseBaseURL = srv.URL
		cloudflaredHTTPClient = srv.Client()
		t.Cleanup(func() {
			cloudflaredReleaseBaseURL = origBase
			cloudflaredHTTPClient = origClient
		})

		if runtime.GOOS == "linux" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64") {
			installed, err := InstallCloudflared(context.Background())
			if err != nil {
				t.Fatalf("InstallCloudflared failed: %v", err)
			}
			gotBytes, err := os.ReadFile(installed)
			if err != nil {
				t.Fatalf("ReadFile installed failed: %v", err)
			}
			if !bytes.Equal(gotBytes, rawPayload) {
				t.Errorf("installed payload mismatch")
			}
			fi, _ := os.Stat(installed)
			if fi.Mode().Perm()&0o111 == 0 {
				t.Errorf("expected executable permission on %s, got %04o", installed, fi.Mode().Perm())
			}
		}
	}

	// 2. macOS .tgz extraction into clean appdir
	darwinDir := t.TempDir()
	restoreDarwin := appdir.Override(darwinDir)
	defer restoreDarwin()

	darwinBin, err := installCloudflared(context.Background(), "darwin", "arm64", srv.URL, srv.Client())
	if err != nil {
		t.Fatalf("installCloudflared(darwin/arm64) failed: %v", err)
	}
	gotDarwin, err := os.ReadFile(darwinBin)
	if err != nil {
		t.Fatalf("ReadFile darwin binary failed: %v", err)
	}
	if !bytes.Contains(gotDarwin, []byte("darwin-cloudflared")) {
		t.Errorf("unexpected darwin extracted binary content: %q", string(gotDarwin))
	}

	// 3. HTTP 404 leaves no partial binary or temp files
	failDir := t.TempDir()
	restoreFail := appdir.Override(failDir)
	defer restoreFail()

	if _, err := installCloudflared(context.Background(), "linux", "386", srv.URL, srv.Client()); err == nil {
		t.Fatal("expected HTTP 404 error from installCloudflared")
	}
	entries, _ := os.ReadDir(appdir.Path("bin"))
	if len(entries) != 0 {
		t.Errorf("expected zero files in bin dir after failed install, found %d", len(entries))
	}
}
