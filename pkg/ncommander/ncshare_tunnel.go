package ncommander

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"regexp"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// ---------------------------------------------------------
// Tunnel Provider Interface
// ---------------------------------------------------------

// TunnelProvider defines the lifecycle contract for external NAT traversal engines.
type TunnelProvider interface {
	Name() string
	IsAvailable() bool
	Start(ctx context.Context, localPort int) (string, error)
	Stop() error
}

// ---------------------------------------------------------
// Local IP & Endpoint Discovery
// ---------------------------------------------------------

// getLocalIPs enumerates non-loopback, active IPv4 addresses on local network interfaces.
func getLocalIPs() ([]string, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}

	var ips []string
	seen := make(map[string]bool)

	for _, ifi := range ifaces {
		// Ignore interfaces that are down or loopback
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}

		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}

		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}

			if ip == nil || ip.IsLoopback() {
				continue
			}

			ip4 := ip.To4()
			if ip4 != nil {
				ipStr := ip4.String()
				if !seen[ipStr] {
					seen[ipStr] = true
					ips = append(ips, ipStr)
				}
			}
		}
	}

	return ips, nil
}

// getLocalEndpoints constructs full HTTP/HTTPS URL endpoints for all local IPs and loopback.
func getLocalEndpoints(port int, scheme string) []string {
	if scheme == "" {
		scheme = "http"
	}

	ips, _ := getLocalIPs()
	var endpoints []string

	for _, ip := range ips {
		endpoints = append(endpoints, fmt.Sprintf("%s://%s:%d", scheme, ip, port))
	}

	// Always add loopback as fallback
	endpoints = append(endpoints, fmt.Sprintf("%s://127.0.0.1:%d", scheme, port))
	return endpoints
}

// ---------------------------------------------------------
// Pure-Go SSH Reverse Tunnel Provider (localhost.run / lhr.life)
// ---------------------------------------------------------

var reSSHTunnelURL = regexp.MustCompile(`https://[a-zA-Z0-9.-]+\.(?:localhost\.run|lhr\.life)`)

// SSHTunnelProvider establishes a pure-Go reverse SSH tunnel without external binaries.
type SSHTunnelProvider struct {
	mu           sync.Mutex
	primaryHost  string
	fallbackHost string
	client       *ssh.Client
	listener     net.Listener
	publicURL    string
	cancel       context.CancelFunc
	running      bool

	// Custom dial hook for unit testing and offline mocking
	dialSSHFunc func(network, addr string, config *ssh.ClientConfig) (*ssh.Client, error)
}

// NewSSHTunnelProvider creates a new SSH reverse tunnel provider.
func NewSSHTunnelProvider() *SSHTunnelProvider {
	return &SSHTunnelProvider{
		primaryHost:  "ssh.localhost.run:22",
		fallbackHost: "lhr.life:22",
	}
}

func (p *SSHTunnelProvider) Name() string {
	return "ssh_reverse_tunnel"
}

func (p *SSHTunnelProvider) IsAvailable() bool {
	return true
}

func (p *SSHTunnelProvider) Start(ctx context.Context, localPort int) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.running && p.publicURL != "" {
		return p.publicURL, nil
	}

	sshConfig := &ssh.ClientConfig{
		User:            "nokey",
		Auth:            []ssh.AuthMethod{},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         10 * time.Second,
	}

	dialer := p.dialSSHFunc
	if dialer == nil {
		dialer = ssh.Dial
	}

	var client *ssh.Client
	var err error

	// Try primary host, fallback to secondary
	hosts := []string{p.primaryHost, p.fallbackHost}
	for _, host := range hosts {
		if host == "" {
			continue
		}
		client, err = dialer("tcp", host, sshConfig)
		if err == nil && client != nil {
			break
		}
	}

	if err != nil || client == nil {
		return "", fmt.Errorf("ssh tunnel connection failed: %w", err)
	}

	// Request remote port forwarding (port 80 requests dynamic subdomain on localhost.run)
	remoteListener, err := client.Listen("tcp", "0.0.0.0:80")
	if err != nil {
		// Try localhost:80
		remoteListener, err = client.Listen("tcp", "localhost:80")
	}
	if err != nil {
		client.Close()
		return "", fmt.Errorf("remote port forward request failed: %w", err)
	}

	// Open an interactive session to read the MOTD / tunnel URL
	session, err := client.NewSession()
	if err != nil {
		remoteListener.Close()
		client.Close()
		return "", fmt.Errorf("failed to open ssh session: %w", err)
	}

	stdout, err := session.StdoutPipe()
	if err != nil {
		session.Close()
		remoteListener.Close()
		client.Close()
		return "", fmt.Errorf("failed to pipe session stdout: %w", err)
	}

	if err := session.RequestPty("xterm", 80, 40, ssh.TerminalModes{}); err != nil {
		// Non-fatal, try to continue
	}

	if err := session.Shell(); err != nil {
		session.Close()
		remoteListener.Close()
		client.Close()
		return "", fmt.Errorf("failed to start ssh shell: %w", err)
	}

	// Parse assigned public URL from banner output
	urlChan := make(chan string, 1)
	errChan := make(chan error, 1)

	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			line := scanner.Text()
			if match := reSSHTunnelURL.FindString(line); match != "" {
				urlChan <- match
				return
			}
		}
		if serr := scanner.Err(); serr != nil {
			errChan <- serr
		} else {
			errChan <- errors.New("ssh banner ended without assigned tunnel URL")
		}
	}()

	select {
	case url := <-urlChan:
		p.publicURL = url
	case uerr := <-errChan:
		session.Close()
		remoteListener.Close()
		client.Close()
		return "", fmt.Errorf("failed to read tunnel URL: %w", uerr)
	case <-ctx.Done():
		session.Close()
		remoteListener.Close()
		client.Close()
		return "", ctx.Err()
	case <-time.After(12 * time.Second):
		session.Close()
		remoteListener.Close()
		client.Close()
		return "", errors.New("timeout waiting for ssh tunnel URL")
	}

	p.client = client
	p.listener = remoteListener
	p.running = true

	// Accept remote incoming connections and proxy them to localPort
	tunnelCtx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel

	go func() {
		defer remoteListener.Close()
		for {
			remoteConn, err := remoteListener.Accept()
			if err != nil {
				return
			}

			go func(rConn net.Conn) {
				defer rConn.Close()
				localConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", localPort), 5*time.Second)
				if err != nil {
					return
				}
				defer localConn.Close()

				// Bidirectional proxy
				done := make(chan struct{}, 2)
				go func() {
					io.Copy(localConn, rConn)
					done <- struct{}{}
				}()
				go func() {
					io.Copy(rConn, localConn)
					done <- struct{}{}
				}()

				select {
				case <-done:
				case <-tunnelCtx.Done():
				}
			}(remoteConn)
		}
	}()

	return p.publicURL, nil
}

func (p *SSHTunnelProvider) Stop() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.running {
		return nil
	}

	p.running = false
	if p.cancel != nil {
		p.cancel()
	}
	if p.listener != nil {
		p.listener.Close()
	}
	if p.client != nil {
		p.client.Close()
	}
	p.publicURL = ""
	return nil
}

// ---------------------------------------------------------
// Cloudflare Quick Tunnel Provider (cloudflared)
// ---------------------------------------------------------

var reCloudflareURL = regexp.MustCompile(`https://[a-zA-Z0-9-]+\.trycloudflare\.com`)

// CloudflareTunnelProvider launches an ephemeral cloudflared tunnel process.
type CloudflareTunnelProvider struct {
	mu        sync.Mutex
	binPath   string
	cmd       *exec.Cmd
	publicURL string
	running   bool
}

// NewCloudflareTunnelProvider detects and initializes cloudflared.
func NewCloudflareTunnelProvider() *CloudflareTunnelProvider {
	bin, _ := exec.LookPath("cloudflared")
	return &CloudflareTunnelProvider{
		binPath: bin,
	}
}

func (p *CloudflareTunnelProvider) Name() string {
	return "cloudflare_quick_tunnel"
}

func (p *CloudflareTunnelProvider) IsAvailable() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.binPath != ""
}

func (p *CloudflareTunnelProvider) Start(ctx context.Context, localPort int) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.running && p.publicURL != "" {
		return p.publicURL, nil
	}

	if p.binPath == "" {
		return "", errors.New("cloudflared binary not found on system PATH")
	}

	cmd := exec.CommandContext(ctx, p.binPath, "tunnel", "--url", fmt.Sprintf("http://127.0.0.1:%d", localPort), "--no-autoupdate")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return "", fmt.Errorf("failed to pipe cloudflared stderr: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("failed to start cloudflared process: %w", err)
	}

	urlChan := make(chan string, 1)
	errChan := make(chan error, 1)

	go func() {
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			line := scanner.Text()
			if match := reCloudflareURL.FindString(line); match != "" {
				urlChan <- match
				return
			}
		}
		if serr := scanner.Err(); serr != nil {
			errChan <- serr
		} else {
			errChan <- errors.New("cloudflared process exited without publishing tunnel URL")
		}
	}()

	select {
	case url := <-urlChan:
		p.publicURL = url
		p.cmd = cmd
		p.running = true
		return url, nil
	case uerr := <-errChan:
		_ = cmd.Process.Kill()
		return "", uerr
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		return "", ctx.Err()
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		return "", errors.New("timeout waiting for cloudflared tunnel URL")
	}
}

func (p *CloudflareTunnelProvider) Stop() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.running || p.cmd == nil || p.cmd.Process == nil {
		return nil
	}

	p.running = false
	_ = p.cmd.Process.Kill()
	_ = p.cmd.Wait()
	p.publicURL = ""
	p.cmd = nil
	return nil
}

// ---------------------------------------------------------
// Mock Tunnel Provider (for unit tests and offline testing)
// ---------------------------------------------------------

// MockTunnelProvider provides simulated tunnel URLs for automated testing.
type MockTunnelProvider struct {
	mu           sync.Mutex
	providerName string
	mockURL      string
	startErr     error
	started      bool
	stopped      bool
}

// NewMockTunnelProvider creates a mock tunnel provider.
func NewMockTunnelProvider(name, mockURL string) *MockTunnelProvider {
	return &MockTunnelProvider{
		providerName: name,
		mockURL:      mockURL,
	}
}

func (m *MockTunnelProvider) Name() string {
	if m.providerName != "" {
		return m.providerName
	}
	return "mock_tunnel"
}

func (m *MockTunnelProvider) IsAvailable() bool {
	return true
}

func (m *MockTunnelProvider) Start(ctx context.Context, localPort int) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.startErr != nil {
		return "", m.startErr
	}
	m.started = true
	m.stopped = false
	return m.mockURL, nil
}

func (m *MockTunnelProvider) Stop() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopped = true
	m.started = false
	return nil
}

// ---------------------------------------------------------
// Tunnel Manager
// ---------------------------------------------------------

// TunnelManager coordinates zero-config NAT traversal tunnels and local IP discovery.
type TunnelManager struct {
	mu           sync.RWMutex
	localPort    int
	scheme       string
	providers    []TunnelProvider
	activeURLs   []string
	lanEndpoints []string
	running      bool
}

// NewTunnelManager creates an orchestrator for local and cloud endpoints.
func NewTunnelManager(localPort int, scheme string) *TunnelManager {
	if scheme == "" {
		scheme = "http"
	}
	return &TunnelManager{
		localPort: localPort,
		scheme:    scheme,
		providers: make([]TunnelProvider, 0),
	}
}

// AddProvider registers a tunnel provider.
func (m *TunnelManager) AddProvider(provider TunnelProvider) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.providers = append(m.providers, provider)
}

// Start launches registered available tunnel providers and gathers local LAN endpoints.
func (m *TunnelManager) Start(ctx context.Context) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// 1. Gather local network endpoints
	m.lanEndpoints = getLocalEndpoints(m.localPort, m.scheme)

	// 2. Start tunnel providers
	var tunnelURLs []string
	for _, p := range m.providers {
		if !p.IsAvailable() {
			continue
		}
		url, err := p.Start(ctx, m.localPort)
		if err == nil && url != "" {
			tunnelURLs = append(tunnelURLs, url)
		}
	}

	m.activeURLs = tunnelURLs
	m.running = true

	// Combine endpoints: public tunnel URLs first, then LAN endpoints
	combined := make([]string, 0, len(tunnelURLs)+len(m.lanEndpoints))
	combined = append(combined, tunnelURLs...)
	combined = append(combined, m.lanEndpoints...)
	return combined, nil
}

// GetEndpoints returns currently active public and LAN endpoints.
func (m *TunnelManager) GetEndpoints() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	combined := make([]string, 0, len(m.activeURLs)+len(m.lanEndpoints))
	combined = append(combined, m.activeURLs...)
	combined = append(combined, m.lanEndpoints...)
	return combined
}

// Stop shuts down all active tunnel providers.
func (m *TunnelManager) Stop() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	var firstErr error
	for _, p := range m.providers {
		if err := p.Stop(); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	m.activeURLs = nil
	m.running = false
	return firstErr
}
