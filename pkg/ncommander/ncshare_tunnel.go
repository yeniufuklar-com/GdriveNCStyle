package ncommander

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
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

func normalizeTunnelScheme(scheme string) string {
	if strings.EqualFold(strings.TrimSpace(scheme), "https") {
		return "https"
	}
	return "http"
}

func normalizePublicTunnelURL(host string) string {
	h := strings.TrimSpace(host)
	h = strings.TrimRight(h, "/")
	if h == "" {
		return ""
	}
	lower := strings.ToLower(h)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		return h
	}
	return "https://" + h
}

// ---------------------------------------------------------
// Local IP & Endpoint Discovery
// ---------------------------------------------------------

func isVirtualInterfaceName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return false
	}
	virtualPrefixes := []string{
		"docker", "veth", "br-", "virbr", "vmnet", "vboxnet",
		"cni", "flannel", "podman", "kube", "wsl", "vethernet", "lxc", "lxd",
	}
	for _, p := range virtualPrefixes {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}

func isVPNInterfaceName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return false
	}
	vpnPrefixes := []string{
		"tun", "tap", "wg", "tailscale", "zt", "utun", "ppp",
		"nord", "mullvad", "wireguard", "proton",
	}
	for _, p := range vpnPrefixes {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}

func isCGNATIPv4(ip4 net.IP) bool {
	ip4 = ip4.To4()
	if ip4 == nil {
		return false
	}
	return ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127
}

// classifyLocalIP ranks local IPv4 candidates:
// 0 = Private LAN RFC1918 (non-virtual, non-VPN)
// 1 = VPN / CGNAT (100.64.0.0/10 or VPN interface)
// 2 = Other non-virtual unicast IPv4
// 3 = Virtual / container bridges
func classifyLocalIP(ifaceName string, ip net.IP) int {
	if isVirtualInterfaceName(ifaceName) {
		return 3
	}
	ip4 := ip.To4()
	if ip4 != nil && isCGNATIPv4(ip4) {
		return 1
	}
	if isVPNInterfaceName(ifaceName) {
		return 1
	}
	if ip4 != nil && ip4.IsPrivate() {
		return 0
	}
	return 2
}

// getLocalIPs enumerates non-loopback, non-link-local active IPv4 addresses on local interfaces,
// prioritized as LAN RFC1918 -> VPN/CGNAT -> other unicast -> virtual bridges.
func getLocalIPs() ([]string, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}

	type ipCandidate struct {
		ip   string
		tier int
	}

	var candidates []ipCandidate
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

			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
				continue
			}

			ip4 := ip.To4()
			if ip4 != nil {
				ipStr := ip4.String()
				if !seen[ipStr] {
					seen[ipStr] = true
					candidates = append(candidates, ipCandidate{
						ip:   ipStr,
						tier: classifyLocalIP(ifi.Name, ip4),
					})
				}
			}
		}
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].tier < candidates[j].tier
	})

	ips := make([]string, len(candidates))
	for i, c := range candidates {
		ips[i] = c.ip
	}
	return ips, nil
}

// getLocalEndpoints constructs full HTTP/HTTPS URL endpoints for all local IPs and loopback.
func getLocalEndpoints(port int, scheme string) []string {
	scheme = normalizeTunnelScheme(scheme)

	ips, _ := getLocalIPs()
	endpoints := make([]string, 0, len(ips)+1)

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
	mu            sync.Mutex
	primaryHost   string
	fallbackHost  string
	localScheme   string
	client        *ssh.Client
	listener      net.Listener
	session       *ssh.Session
	publicURL     string
	cancel        context.CancelFunc
	attemptCancel context.CancelFunc
	gen           uint64
	running       bool

	// Custom dial hook for unit testing and offline mocking
	dialSSHFunc func(network, addr string, config *ssh.ClientConfig) (*ssh.Client, error)
}

// NewSSHTunnelProvider creates a new SSH reverse tunnel provider (defaulting to http local forwarding).
func NewSSHTunnelProvider() *SSHTunnelProvider {
	return &SSHTunnelProvider{
		primaryHost:  "ssh.localhost.run:22",
		fallbackHost: "lhr.life:22",
		localScheme:  "http",
	}
}

// NewSSHTunnelProviderWithScheme creates a new SSH reverse tunnel provider targeting http or https locally.
func NewSSHTunnelProviderWithScheme(localScheme string) *SSHTunnelProvider {
	return &SSHTunnelProvider{
		primaryHost:  "ssh.localhost.run:22",
		fallbackHost: "lhr.life:22",
		localScheme:  normalizeTunnelScheme(localScheme),
	}
}

// WithLocalScheme sets the local server scheme ("http" or "https") used when forwarding incoming tunnel traffic.
func (p *SSHTunnelProvider) WithLocalScheme(scheme string) *SSHTunnelProvider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.localScheme = normalizeTunnelScheme(scheme)
	return p
}

func (p *SSHTunnelProvider) Name() string {
	return "ssh_reverse_tunnel"
}

func (p *SSHTunnelProvider) IsAvailable() bool {
	return true
}

func (p *SSHTunnelProvider) Start(ctx context.Context, localPort int) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	p.mu.Lock()
	if p.running && p.publicURL != "" {
		url := p.publicURL
		p.mu.Unlock()
		return url, nil
	}

	primaryHost := p.primaryHost
	fallbackHost := p.fallbackHost
	localScheme := normalizeTunnelScheme(p.localScheme)
	dialer := p.dialSSHFunc

	handshakeCtx, handshakeCancel := context.WithCancel(ctx)
	p.gen++
	gen := p.gen
	p.attemptCancel = handshakeCancel
	p.mu.Unlock()

	clearAttemptCancel := func() {
		p.mu.Lock()
		if p.gen == gen {
			p.attemptCancel = nil
		}
		p.mu.Unlock()
	}

	// Generate ephemeral in-memory Ed25519 keypair per tunnel start
	_, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		handshakeCancel()
		clearAttemptCancel()
		return "", fmt.Errorf("failed to generate ephemeral ed25519 key: %w", err)
	}
	signer, err := ssh.NewSignerFromKey(privKey)
	if err != nil {
		handshakeCancel()
		clearAttemptCancel()
		return "", fmt.Errorf("failed to create ssh signer: %w", err)
	}

	sshConfig := &ssh.ClientConfig{
		User:            "nokey",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         10 * time.Second,
	}

	if dialer == nil {
		dialer = func(network, addr string, cfg *ssh.ClientConfig) (*ssh.Client, error) {
			d := &net.Dialer{Timeout: 4 * time.Second}
			conn, derr := d.DialContext(handshakeCtx, network, addr)
			if derr != nil {
				return nil, derr
			}
			stopConnWatch := context.AfterFunc(handshakeCtx, func() {
				_ = conn.Close()
			})
			c, chans, reqs, herr := ssh.NewClientConn(conn, addr, cfg)
			stopConnWatch()
			if herr != nil {
				_ = conn.Close()
				return nil, herr
			}
			return ssh.NewClient(c, chans, reqs), nil
		}
	}

	var client *ssh.Client
	hosts := []string{primaryHost, fallbackHost}
	for _, host := range hosts {
		if host == "" {
			continue
		}
		if handshakeCtx.Err() != nil {
			err = handshakeCtx.Err()
			break
		}
		client, err = dialer("tcp", host, sshConfig)
		if err == nil && client != nil {
			break
		}
	}

	if err != nil || client == nil {
		handshakeCancel()
		clearAttemptCancel()
		return "", fmt.Errorf("ssh tunnel connection failed: %w", err)
	}

	// Abort in-progress SSH setup immediately if Stop() or ctx cancels before completion.
	var startupDone atomic.Bool
	go func() {
		<-handshakeCtx.Done()
		if !startupDone.Load() {
			_ = client.Close()
		}
	}()

	// Request remote port forwarding (port 80 requests dynamic subdomain on localhost.run)
	remoteListener, err := client.Listen("tcp", "0.0.0.0:80")
	if err != nil {
		remoteListener, err = client.Listen("tcp", "localhost:80")
	}
	if err != nil {
		startupDone.Store(true)
		handshakeCancel()
		_ = client.Close()
		clearAttemptCancel()
		return "", fmt.Errorf("remote port forward request failed: %w", err)
	}

	// Open an interactive session to read the MOTD / tunnel URL
	session, err := client.NewSession()
	if err != nil {
		startupDone.Store(true)
		handshakeCancel()
		_ = remoteListener.Close()
		_ = client.Close()
		clearAttemptCancel()
		return "", fmt.Errorf("failed to open ssh session: %w", err)
	}

	stdout, err := session.StdoutPipe()
	if err != nil {
		startupDone.Store(true)
		handshakeCancel()
		_ = session.Close()
		_ = remoteListener.Close()
		_ = client.Close()
		clearAttemptCancel()
		return "", fmt.Errorf("failed to pipe session stdout: %w", err)
	}

	_ = session.RequestPty("xterm", 80, 40, ssh.TerminalModes{})

	if err := session.Shell(); err != nil {
		startupDone.Store(true)
		handshakeCancel()
		_ = session.Close()
		_ = remoteListener.Close()
		_ = client.Close()
		clearAttemptCancel()
		return "", fmt.Errorf("failed to start ssh shell: %w", err)
	}

	// Parse assigned public URL from banner output and keep draining stdout until EOF
	urlChan := make(chan string, 1)
	errChan := make(chan error, 1)

	go func() {
		matched := false
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			if !matched {
				if match := reSSHTunnelURL.FindString(line); match != "" {
					matched = true
					urlChan <- match
				}
			}
		}
		if !matched {
			if serr := scanner.Err(); serr != nil {
				errChan <- serr
			} else {
				errChan <- errors.New("ssh banner ended without assigned tunnel URL")
			}
		}
	}()

	var assignedURL string
	select {
	case assignedURL = <-urlChan:
	case uerr := <-errChan:
		startupDone.Store(true)
		handshakeCancel()
		_ = session.Close()
		_ = remoteListener.Close()
		_ = client.Close()
		clearAttemptCancel()
		return "", fmt.Errorf("failed to read tunnel URL: %w", uerr)
	case <-handshakeCtx.Done():
		startupDone.Store(true)
		handshakeCancel()
		_ = session.Close()
		_ = remoteListener.Close()
		_ = client.Close()
		clearAttemptCancel()
		return "", handshakeCtx.Err()
	case <-time.After(12 * time.Second):
		startupDone.Store(true)
		handshakeCancel()
		_ = session.Close()
		_ = remoteListener.Close()
		_ = client.Close()
		clearAttemptCancel()
		return "", errors.New("timeout waiting for ssh tunnel URL")
	}

	tunnelCtx, tunnelCancel := context.WithCancel(context.Background())

	p.mu.Lock()
	if p.gen != gen || ctx.Err() != nil {
		p.mu.Unlock()
		startupDone.Store(true)
		handshakeCancel()
		tunnelCancel()
		_ = session.Close()
		_ = remoteListener.Close()
		_ = client.Close()
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("ssh tunnel start aborted")
	}

	p.client = client
	p.listener = remoteListener
	p.session = session
	p.publicURL = assignedURL
	p.running = true
	p.cancel = tunnelCancel
	p.attemptCancel = nil
	// Set startupDone BEFORE handshakeCancel() so the abort watcher does not close the live client.
	startupDone.Store(true)
	p.mu.Unlock()

	handshakeCancel()

	// Accept remote incoming connections and proxy them to localPort
	go func() {
		defer remoteListener.Close()
		defer tunnelCancel()
		localAddr := fmt.Sprintf("127.0.0.1:%d", localPort)
		netDialer := &net.Dialer{Timeout: 5 * time.Second}

		for {
			remoteConn, err := remoteListener.Accept()
			if err != nil {
				return
			}

			go func(rConn net.Conn) {
				defer rConn.Close()

				var localConn net.Conn
				var dialErr error
				if localScheme == "https" {
					tlsDialer := &tls.Dialer{
						NetDialer: netDialer,
						Config:    &tls.Config{InsecureSkipVerify: true},
					}
					localConn, dialErr = tlsDialer.DialContext(tunnelCtx, "tcp", localAddr)
				} else {
					localConn, dialErr = netDialer.DialContext(tunnelCtx, "tcp", localAddr)
				}
				if dialErr != nil {
					return
				}
				defer localConn.Close()

				// Unblock both io.Copy directions if tunnelCtx is canceled (Stop() or SSH drop).
				stopWatch := context.AfterFunc(tunnelCtx, func() {
					_ = localConn.Close()
					_ = rConn.Close()
				})
				defer stopWatch()

				type closeWriter interface {
					CloseWrite() error
				}

				// Bidirectional proxy with half-close (CloseWrite) propagation
				var wg sync.WaitGroup
				wg.Add(2)
				go func() {
					defer wg.Done()
					_, _ = io.Copy(localConn, rConn)
					if cw, ok := localConn.(closeWriter); ok {
						_ = cw.CloseWrite()
					}
				}()
				go func() {
					defer wg.Done()
					_, _ = io.Copy(rConn, localConn)
					if cw, ok := rConn.(closeWriter); ok {
						_ = cw.CloseWrite()
					}
				}()

				wg.Wait()
			}(remoteConn)
		}
	}()

	return assignedURL, nil
}

func (p *SSHTunnelProvider) Stop() error {
	p.mu.Lock()
	p.gen++
	attemptCancel := p.attemptCancel
	cancel := p.cancel
	listener := p.listener
	session := p.session
	client := p.client

	p.running = false
	p.publicURL = ""
	p.cancel = nil
	p.attemptCancel = nil
	p.listener = nil
	p.session = nil
	p.client = nil
	p.mu.Unlock()

	if attemptCancel != nil {
		attemptCancel()
	}
	if cancel != nil {
		cancel()
	}
	if listener != nil {
		_ = listener.Close()
	}
	if session != nil {
		_ = session.Close()
	}
	if client != nil {
		_ = client.Close()
	}
	return nil
}

// IsRunning reports whether the reverse SSH tunnel is active.
func (p *SSHTunnelProvider) IsRunning() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.running
}

// ---------------------------------------------------------
// Shared cloudflared Process Abstraction (F6)
// ---------------------------------------------------------

// cloudflaredProcess abstracts *exec.Cmd for offline unit testing without a cloudflared binary.
type cloudflaredProcess interface {
	StderrPipe() (io.ReadCloser, error)
	Start() error
	Wait() error
	Kill() error
}

type cloudflaredCmdFactory func(ctx context.Context, binPath string, args ...string) cloudflaredProcess

type execCloudflaredProcess struct {
	cmd        *exec.Cmd
	mu         sync.Mutex
	waitCalled bool
}

func (e *execCloudflaredProcess) StderrPipe() (io.ReadCloser, error) { return e.cmd.StderrPipe() }
func (e *execCloudflaredProcess) Start() error                      { return e.cmd.Start() }
func (e *execCloudflaredProcess) Wait() error {
	e.mu.Lock()
	e.waitCalled = true
	e.mu.Unlock()
	return e.cmd.Wait()
}

type cloudflaredRunner struct {
	stopMu        sync.Mutex // lock order: stopMu -> mu (never acquired by startProcess or scanner)
	mu            sync.Mutex
	binPath       string
	localScheme   string
	proc          cloudflaredProcess
	procCancel    context.CancelFunc
	attemptCancel context.CancelFunc
	attemptDone   chan struct{}
	waitDone      chan struct{}
	gen           uint64
	publicURL     string
	running       bool
	cmdFactory    cloudflaredCmdFactory
}

func (r *cloudflaredRunner) startProcess(
	ctx context.Context,
	args []string,
	matchFn func(line string) (string, bool),
	emptyReadyErr string,
	timeoutErr string,
) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	var (
		binPath     string
		factory     cloudflaredCmdFactory
		procCtx     context.Context
		procCancel  context.CancelFunc
		attemptDone chan struct{}
		gen         uint64
	)

	for {
		r.mu.Lock()
		if r.running {
			url := r.publicURL
			r.mu.Unlock()
			return url, nil
		}
		if r.attemptDone != nil {
			prevDone := r.attemptDone
			r.mu.Unlock()
			select {
			case <-prevDone:
				continue
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}

		binPath = r.binPath
		factory = r.cmdFactory
		if binPath == "" && factory == nil {
			r.mu.Unlock()
			return "", errors.New("cloudflared binary not found on PATH or appdir/bin")
		}
		if err := ctx.Err(); err != nil {
			r.mu.Unlock()
			return "", err
		}
		if binPath == "" {
			binPath = "cloudflared"
		}
		if factory == nil {
			factory = defaultCloudflaredCmdFactory
		}

		// Process lifetime is owned by the provider, NOT caller ctx (which may cancel after 6s).
		procCtx, procCancel = context.WithCancel(context.Background())
		r.gen++
		gen = r.gen
		attemptDone = make(chan struct{})
		r.attemptCancel = procCancel
		r.attemptDone = attemptDone
		r.mu.Unlock()
		break
	}

	var proc cloudflaredProcess
	var waitDone chan struct{}

	finishFailedAttempt := func(killAndWait bool) {
		procCancel()
		if killAndWait && proc != nil {
			_ = proc.Kill()
		}
		if killAndWait && waitDone != nil {
			select {
			case <-waitDone:
			case <-time.After(2 * time.Second):
			}
		}
		r.mu.Lock()
		if r.gen == gen {
			r.running = false
			r.publicURL = ""
			r.proc = nil
			r.procCancel = nil
			r.waitDone = nil
			r.attemptCancel = nil
			r.attemptDone = nil
		}
		r.mu.Unlock()
		close(attemptDone)
	}

	r.mu.Lock()
	abortedBeforeFactory := r.gen != gen || ctx.Err() != nil || procCtx.Err() != nil
	r.mu.Unlock()
	if abortedBeforeFactory {
		finishFailedAttempt(false)
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return "", errors.New("cloudflared tunnel stopped during startup")
	}

	proc = factory(procCtx, binPath, args...)
	stderr, err := proc.StderrPipe()
	if err != nil {
		finishFailedAttempt(false)
		return "", fmt.Errorf("failed to pipe cloudflared stderr: %w", err)
	}

	r.mu.Lock()
	abortedBeforeStart := r.gen != gen || ctx.Err() != nil || procCtx.Err() != nil
	r.mu.Unlock()
	if abortedBeforeStart {
		_ = stderr.Close()
		finishFailedAttempt(false)
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return "", errors.New("cloudflared tunnel stopped during startup")
	}

	if err := proc.Start(); err != nil {
		finishFailedAttempt(false)
		return "", fmt.Errorf("failed to start cloudflared process: %w", err)
	}

	waitDone = make(chan struct{})
	readyCh := make(chan string, 1)
	errCh := make(chan error, 1)

	go func() {
		defer close(waitDone)
		matched := false
		scanner := bufio.NewScanner(stderr)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			if !matched {
				if val, ok := matchFn(line); ok {
					matched = true
					readyCh <- val
				}
			}
			// Keep draining stderr until EOF so OS pipe buffer never stalls cloudflared.
		}
		scanErr := scanner.Err()
		waitErr := proc.Wait()
		if !matched {
			if waitErr != nil {
				errCh <- waitErr
			} else if scanErr != nil {
				errCh <- scanErr
			} else {
				errCh <- errors.New(emptyReadyErr)
			}
			return
		}

		// Unexpected process exit after startup: clean up running state if still current generation.
		// Do not clear attemptCancel/attemptDone here; startProcess owns closing attemptDone.
		r.mu.Lock()
		if r.gen == gen && r.proc == proc {
			r.running = false
			r.proc = nil
			r.procCancel = nil
			r.waitDone = nil
			r.publicURL = ""
		}
		r.mu.Unlock()
	}()

	// Immediately register proc/procCancel/waitDone so stopProcess() kills and reaps
	// an in-flight process even if Stop() is called before readyCh fires.
	r.mu.Lock()
	procAlreadyDead := false
	select {
	case <-waitDone:
		procAlreadyDead = true
	default:
	}
	if r.gen != gen || procAlreadyDead || ctx.Err() != nil || procCtx.Err() != nil {
		r.mu.Unlock()
		finishFailedAttempt(true)
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if procAlreadyDead {
			return "", errors.New("cloudflared exited before completing startup")
		}
		return "", errors.New("cloudflared tunnel stopped during startup")
	}
	r.proc = proc
	r.procCancel = procCancel
	r.waitDone = waitDone
	r.mu.Unlock()

	var resultURL string
	select {
	case resultURL = <-readyCh:
	case uerr := <-errCh:
		finishFailedAttempt(true)
		return "", uerr
	case <-ctx.Done():
		finishFailedAttempt(true)
		return "", ctx.Err()
	case <-procCtx.Done():
		finishFailedAttempt(true)
		return "", errors.New("cloudflared tunnel stopped during startup")
	case <-time.After(15 * time.Second):
		finishFailedAttempt(true)
		return "", errors.New(timeoutErr)
	}

	r.mu.Lock()
	procDeadAfterBanner := false
	select {
	case <-waitDone:
		procDeadAfterBanner = true
	default:
	}
	if r.gen != gen || r.proc != proc || procDeadAfterBanner || ctx.Err() != nil || procCtx.Err() != nil {
		r.mu.Unlock()
		finishFailedAttempt(true)
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if procDeadAfterBanner {
			return "", errors.New("cloudflared exited immediately after publishing banner")
		}
		return "", errors.New("cloudflared tunnel start aborted")
	}

	r.attemptCancel = nil
	r.attemptDone = nil
	r.publicURL = resultURL
	r.running = true
	r.mu.Unlock()
	close(attemptDone)

	return resultURL, nil
}

func (r *cloudflaredRunner) stopProcess() error {
	r.stopMu.Lock()
	defer r.stopMu.Unlock()

	r.mu.Lock()
	r.gen++
	attemptCancel := r.attemptCancel
	attemptDone := r.attemptDone
	procCancel := r.procCancel
	proc := r.proc
	waitDone := r.waitDone

	r.running = false
	r.publicURL = ""
	r.proc = nil
	r.procCancel = nil
	r.attemptCancel = nil
	r.attemptDone = nil
	r.waitDone = nil
	r.mu.Unlock()

	if attemptCancel != nil {
		attemptCancel()
	}
	if procCancel != nil {
		procCancel()
	}
	if proc != nil {
		_ = proc.Kill()
	}

	deadlineCtx, deadlineCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer deadlineCancel()

	if waitDone != nil {
		select {
		case <-waitDone:
		case <-deadlineCtx.Done():
		}
	}
	if attemptDone != nil {
		select {
		case <-attemptDone:
		case <-deadlineCtx.Done():
		}
	}
	return nil
}

// IsRunning reports whether the cloudflared subprocess is currently active.
func (r *cloudflaredRunner) IsRunning() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running && r.proc != nil
}

// ---------------------------------------------------------
// Cloudflare Quick Tunnel Provider (cloudflared)
// ---------------------------------------------------------

var reCloudflareURL = regexp.MustCompile(`https://[a-zA-Z0-9-]+\.trycloudflare\.com`)

// CloudflareTunnelProvider launches an ephemeral cloudflared Quick Tunnel process.
type CloudflareTunnelProvider struct {
	cloudflaredRunner
}

// NewCloudflareTunnelProvider detects cloudflared via ResolveCloudflaredBinary and initializes a Quick Tunnel provider.
func NewCloudflareTunnelProvider() *CloudflareTunnelProvider {
	return NewCloudflareTunnelProviderWithScheme("http")
}

// NewCloudflareTunnelProviderWithScheme creates a Quick Tunnel provider targeting http or https locally.
func NewCloudflareTunnelProviderWithScheme(localScheme string) *CloudflareTunnelProvider {
	return &CloudflareTunnelProvider{
		cloudflaredRunner: cloudflaredRunner{
			binPath:     ResolveCloudflaredBinary(),
			localScheme: normalizeTunnelScheme(localScheme),
		},
	}
}

// WithLocalScheme sets the local target scheme ("http" or "https").
func (p *CloudflareTunnelProvider) WithLocalScheme(scheme string) *CloudflareTunnelProvider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.localScheme = normalizeTunnelScheme(scheme)
	return p
}

func (p *CloudflareTunnelProvider) Name() string {
	return "cloudflare_quick_tunnel"
}

func (p *CloudflareTunnelProvider) IsAvailable() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.binPath != "" || p.cmdFactory != nil
}

func (p *CloudflareTunnelProvider) Start(ctx context.Context, localPort int) (string, error) {
	p.mu.Lock()
	scheme := normalizeTunnelScheme(p.localScheme)
	p.mu.Unlock()

	targetURL := fmt.Sprintf("%s://127.0.0.1:%d", scheme, localPort)
	args := []string{"tunnel", "--url", targetURL, "--no-autoupdate"}
	if scheme == "https" {
		args = append(args, "--no-tls-verify")
	}

	return p.startProcess(
		ctx,
		args,
		func(line string) (string, bool) {
			if match := reCloudflareURL.FindString(line); match != "" {
				return match, true
			}
			return "", false
		},
		"cloudflared process exited without publishing tunnel URL",
		"timeout waiting for cloudflared tunnel URL",
	)
}

func (p *CloudflareTunnelProvider) Stop() error {
	return p.stopProcess()
}

// ---------------------------------------------------------
// Cloudflare Named Tunnel Provider (Token-based, F6)
// ---------------------------------------------------------

var reCloudflareNamedReady = regexp.MustCompile(`(?i)(registered tunnel connection|connection\s+\d*\s*registered)`)

// CloudflareNamedTunnelProvider launches a token-authenticated Cloudflare Named Tunnel.
type CloudflareNamedTunnelProvider struct {
	cloudflaredRunner
	token      string
	publicHost string
}

// NewCloudflareNamedTunnelProvider creates a Cloudflare Named Tunnel provider using a tunnel token.
func NewCloudflareNamedTunnelProvider(token string, localScheme string) *CloudflareNamedTunnelProvider {
	return &CloudflareNamedTunnelProvider{
		cloudflaredRunner: cloudflaredRunner{
			binPath:     ResolveCloudflaredBinary(),
			localScheme: normalizeTunnelScheme(localScheme),
		},
		token: strings.TrimSpace(token),
	}
}

// WithPublicHost sets the optional custom hostname routed by this named tunnel (e.g. "share.example.com").
func (p *CloudflareNamedTunnelProvider) WithPublicHost(host string) *CloudflareNamedTunnelProvider {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.publicHost = strings.TrimSpace(host)
	return p
}

func (p *CloudflareNamedTunnelProvider) Name() string {
	return "cloudflare_named_tunnel"
}

func (p *CloudflareNamedTunnelProvider) IsAvailable() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.token != "" && (p.binPath != "" || p.cmdFactory != nil)
}

func (p *CloudflareNamedTunnelProvider) Start(ctx context.Context, _ int) (string, error) {
	p.mu.Lock()
	token := strings.TrimSpace(p.token)
	scheme := normalizeTunnelScheme(p.localScheme)
	publicHost := p.publicHost
	p.mu.Unlock()

	if token == "" {
		return "", errors.New("cloudflare named tunnel token is empty")
	}

	args := []string{"tunnel", "--no-autoupdate"}
	if scheme == "https" {
		args = append(args, "--no-tls-verify")
	}
	args = append(args, "run", "--token", token)

	expectedURL := normalizePublicTunnelURL(publicHost)

	return p.startProcess(
		ctx,
		args,
		func(line string) (string, bool) {
			if reCloudflareNamedReady.MatchString(line) {
				return expectedURL, true
			}
			return "", false
		},
		"cloudflared named tunnel exited before registering connection",
		"timeout waiting for cloudflared named tunnel connection",
	)
}

func (p *CloudflareNamedTunnelProvider) Stop() error {
	return p.stopProcess()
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

func (m *MockTunnelProvider) IsRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.started && !m.stopped
}

// ---------------------------------------------------------
// Tunnel Manager
// ---------------------------------------------------------

// TunnelManager coordinates zero-config NAT traversal tunnels and local IP discovery.
type TunnelManager struct {
	mu           sync.RWMutex
	stopMu       sync.Mutex // lock order: stopMu -> m.mu (never acquire stopMu while holding m.mu)
	startWG      sync.WaitGroup
	localPort    int
	scheme       string
	providers    []TunnelProvider
	activeURLs   []string
	lanEndpoints []string
	running      bool
	stopped      bool
	nextStartID  uint64
	startCancels map[uint64]context.CancelFunc
}

// NewTunnelManager creates an orchestrator for local and cloud endpoints.
func NewTunnelManager(localPort int, scheme string) *TunnelManager {
	return &TunnelManager{
		localPort:    localPort,
		scheme:       normalizeTunnelScheme(scheme),
		providers:    make([]TunnelProvider, 0),
		startCancels: make(map[uint64]context.CancelFunc),
	}
}

// AddProvider registers a tunnel provider.
func (m *TunnelManager) AddProvider(provider TunnelProvider) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.providers = append(m.providers, provider)
}

// Start launches registered available tunnel providers in parallel and gathers local LAN endpoints.
func (m *TunnelManager) Start(ctx context.Context) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	m.mu.RLock()
	stopped := m.stopped
	providers := make([]TunnelProvider, len(m.providers))
	copy(providers, m.providers)
	localPort := m.localPort
	scheme := m.scheme
	m.mu.RUnlock()

	// 1. Gather local network endpoints
	lanEndpoints := getLocalEndpoints(localPort, scheme)
	if stopped {
		return lanEndpoints, nil
	}

	availProviders := make([]TunnelProvider, 0, len(providers))
	for _, p := range providers {
		if p != nil && p.IsAvailable() {
			availProviders = append(availProviders, p)
		}
	}

	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return lanEndpoints, nil
	}
	if ctx.Err() != nil || len(availProviders) == 0 {
		if ctx.Err() == nil {
			m.lanEndpoints = lanEndpoints
			m.activeURLs = nil
			m.running = true
		}
		m.mu.Unlock()
		return lanEndpoints, nil
	}

	runCtx, runCancel := context.WithCancel(ctx)
	m.nextStartID++
	startID := m.nextStartID
	if m.startCancels == nil {
		m.startCancels = make(map[uint64]context.CancelFunc)
	}
	m.startCancels[startID] = runCancel
	m.startWG.Add(len(availProviders) + 1)
	m.mu.Unlock()

	defer func() {
		runCancel()
		m.mu.Lock()
		delete(m.startCancels, startID)
		m.mu.Unlock()
	}()

	// 2. Start available tunnel providers in parallel so one slow provider does not block others
	var wg sync.WaitGroup
	var urlsMu sync.Mutex
	var tunnelURLs []string
	abandoned := false

	wg.Add(len(availProviders))
	for _, p := range availProviders {
		go func(prov TunnelProvider) {
			defer m.startWG.Done()
			defer wg.Done()
			url, err := prov.Start(runCtx, localPort)
			if err != nil {
				return
			}
			urlsMu.Lock()
			if abandoned {
				urlsMu.Unlock()
				_ = prov.Stop()
				return
			}
			if url != "" {
				tunnelURLs = append(tunnelURLs, url)
			}
			urlsMu.Unlock()
		}(p)
	}

	done := make(chan struct{})
	go func() {
		defer m.startWG.Done()
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-runCtx.Done():
	}

	urlsMu.Lock()
	abandoned = true
	capturedURLs := make([]string, len(tunnelURLs))
	copy(capturedURLs, tunnelURLs)
	urlsMu.Unlock()

	m.mu.Lock()
	delete(m.startCancels, startID)
	stoppedNow := m.stopped
	if !stoppedNow {
		m.lanEndpoints = lanEndpoints
		m.activeURLs = capturedURLs
		m.running = true
	}
	m.mu.Unlock()

	if stoppedNow {
		return lanEndpoints, nil
	}

	// Combine endpoints: public tunnel URLs first, then LAN endpoints
	combined := make([]string, 0, len(capturedURLs)+len(lanEndpoints))
	combined = append(combined, capturedURLs...)
	combined = append(combined, lanEndpoints...)
	return combined, nil
}

// GetTunnelURLs returns a snapshot copy of currently active public tunnel URLs.
func (m *TunnelManager) GetTunnelURLs() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, len(m.activeURLs))
	copy(out, m.activeURLs)
	return out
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

// IsAnyProviderRunning reports whether at least one registered tunnel provider is currently active.
func (m *TunnelManager) IsAnyProviderRunning() bool {
	m.mu.RLock()
	providers := make([]TunnelProvider, len(m.providers))
	copy(providers, m.providers)
	activeCount := len(m.activeURLs)
	m.mu.RUnlock()

	if activeCount == 0 {
		return false
	}
	for _, p := range providers {
		if hr, ok := p.(interface{ IsRunning() bool }); ok {
			if hr.IsRunning() {
				return true
			}
		} else if p != nil && p.IsAvailable() {
			return true
		}
	}
	return false
}

// SetPreserveOnClose forwards shutdown preservation to any supporting provider (e.g. TailscaleFunnelProvider).
func (m *TunnelManager) SetPreserveOnClose(preserve bool) {
	m.mu.RLock()
	providers := make([]TunnelProvider, len(m.providers))
	copy(providers, m.providers)
	m.mu.RUnlock()

	for _, p := range providers {
		if ps, ok := p.(interface{ SetPreserveOnClose(bool) }); ok {
			ps.SetPreserveOnClose(preserve)
		}
	}
}

// PriorityFallbackProvider attempts a preferred primary provider first, and only launches fallback
// providers (in parallel) if the primary provider is unavailable or returns an error.
// The first fallback that yields an address wins; the others are cancelled and stopped.
type PriorityFallbackProvider struct {
	mu        sync.Mutex
	primary   TunnelProvider
	fallbacks []TunnelProvider
	active    TunnelProvider
	scheme    string
	runs      map[*priorityRun]struct{} // Start calls in progress
	attempts  map[int]chan struct{}     // latest attempt per provider; closed once it has settled
}

// priorityRun is one Start call. stopped is guarded by PriorityFallbackProvider.mu.
type priorityRun struct {
	cancel  context.CancelFunc
	stopped bool
}

var errTunnelStartStopped = errors.New("tünel başlatma durduruldu")

// NewPriorityFallbackProvider constructs a prioritized fallback tunnel wrapper.
func NewPriorityFallbackProvider(scheme string, primary TunnelProvider, fallbacks ...TunnelProvider) *PriorityFallbackProvider {
	return &PriorityFallbackProvider{
		scheme:    normalizeTunnelScheme(scheme),
		primary:   primary,
		fallbacks: fallbacks,
	}
}

func (p *PriorityFallbackProvider) Name() string {
	return "priority_fallback_tunnel"
}

func (p *PriorityFallbackProvider) IsAvailable() bool {
	if p.primary != nil && p.primary.IsAvailable() {
		return true
	}
	for _, fb := range p.fallbacks {
		if fb != nil && fb.IsAvailable() {
			return true
		}
	}
	return false
}

// SetPreserveOnClose forwards shutdown preservation to primary/fallback providers.
func (p *PriorityFallbackProvider) SetPreserveOnClose(preserve bool) {
	p.mu.Lock()
	primary := p.primary
	fallbacks := make([]TunnelProvider, len(p.fallbacks))
	copy(fallbacks, p.fallbacks)
	p.mu.Unlock()

	if ps, ok := primary.(interface{ SetPreserveOnClose(bool) }); ok {
		ps.SetPreserveOnClose(preserve)
	}
	for _, fb := range fallbacks {
		if ps, ok := fb.(interface{ SetPreserveOnClose(bool) }); ok {
			ps.SetPreserveOnClose(preserve)
		}
	}
}

// providerList returns the primary (index 0) followed by the fallbacks. Entries may be nil.
func (p *PriorityFallbackProvider) providerList() []TunnelProvider {
	return append([]TunnelProvider{p.primary}, p.fallbacks...)
}

func (p *PriorityFallbackProvider) Start(ctx context.Context, localPort int) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	// No provider ties its running tunnel to the Start context, so cancelling runCtx
	// on return ends the losing attempts without touching the winner.
	runCtx, cancel := context.WithCancel(ctx)
	run := &priorityRun{cancel: cancel}
	p.mu.Lock()
	if p.runs == nil {
		p.runs = make(map[*priorityRun]struct{})
		p.attempts = make(map[int]chan struct{})
	}
	p.runs[run] = struct{}{}
	p.mu.Unlock()
	defer func() {
		cancel()
		p.mu.Lock()
		delete(p.runs, run)
		p.mu.Unlock()
	}()

	var primaryErr error
	if p.primary != nil && p.primary.IsAvailable() {
		u, err := p.race(runCtx, run, localPort, []int{0})
		if err == nil || errors.Is(err, errTunnelStartStopped) {
			return u, err
		}
		primaryErr = err
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		switch {
		case primaryErr == nil:
			return "", ctxErr
		case errors.Is(primaryErr, ctxErr):
			return "", primaryErr
		}
		return "", errors.Join(primaryErr, ctxErr)
	}

	var available []int
	for i, fb := range p.fallbacks {
		if fb != nil && fb.IsAvailable() {
			available = append(available, i+1)
		}
	}
	p.mu.Lock()
	p.active = nil
	p.mu.Unlock()

	u, err := p.race(runCtx, run, localPort, available)
	if err != nil && !errors.Is(err, errTunnelStartStopped) {
		return "", fmt.Errorf("tünel sağlayıcılarından adres alınamadı: %w", errors.Join(primaryErr, err))
	}
	return u, err
}

// tunnelResult is the outcome of one provider's Start call.
type tunnelResult struct {
	index int
	url   string
	err   error
}

// awaitTunnelURL reads up to pending results and stops at the first non-blank address,
// preferring one that is already queued over the end of ctx. winner is -1 if there is none.
func awaitTunnelURL(ctx context.Context, results <-chan tunnelResult, pending int, providers []TunnelProvider) (winner int, url string, failures []error) {
	winner = -1
	accept := func(r tunnelResult) {
		if r.err == nil && strings.TrimSpace(r.url) == "" {
			r.err = errors.New("tünel başlatıldı ancak genel adres yapılandırılmamış veya döndürülmedi")
		}
		if r.err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", providers[r.index].Name(), r.err))
			return
		}
		winner, url = r.index, r.url
	}

	for ; pending > 0 && winner < 0; pending-- {
		select {
		case r := <-results:
			accept(r)
			continue
		case <-ctx.Done():
		}
		// An address that is already waiting wins over the deadline.
		select {
		case r := <-results:
			accept(r)
			continue
		default:
		}
		failures = append(failures, ctx.Err())
		break
	}
	return winner, url, failures
}

// race starts the given providers in parallel and returns the first non-blank address.
// Every other attempt is stopped in the background, after its Start call has returned,
// so a late success does not leave a tunnel behind.
func (p *PriorityFallbackProvider) race(ctx context.Context, run *priorityRun, localPort int, indexes []int) (string, error) {
	providers := p.providerList()
	results := make(chan tunnelResult, len(indexes))
	decided := make(chan struct{})
	winner := -1 // written only before decided is closed

	p.mu.Lock()
	if run.stopped {
		p.mu.Unlock()
		return "", errTunnelStartStopped
	}
	for _, i := range indexes {
		previous := p.attempts[i]
		settled := make(chan struct{})
		p.attempts[i] = settled
		go func(i int, prov TunnelProvider) {
			defer close(settled)
			// A late Stop from an earlier attempt must not hit this one.
			if previous != nil {
				<-previous
			}
			r := tunnelResult{index: i, err: ctx.Err()}
			if r.err == nil {
				r.url, r.err = prov.Start(ctx, localPort)
			}
			results <- r
			<-decided
			if winner != i {
				_ = prov.Stop()
			}
		}(i, providers[i])
	}
	p.mu.Unlock()

	found, url, failures := awaitTunnelURL(ctx, results, len(indexes), providers)

	p.mu.Lock()
	stopped := run.stopped
	if !stopped {
		winner = found
	}
	if winner >= 0 {
		p.active = providers[winner]
	}
	p.mu.Unlock()
	close(decided)

	switch {
	case stopped:
		return "", errTunnelStartStopped
	case winner >= 0:
		return url, nil
	case len(failures) == 0:
		return "", errors.New("kullanılabilir tünel sağlayıcısı yok")
	}
	return "", errors.Join(failures...)
}

// Stop cancels any Start in progress, stops every provider and waits for the
// outstanding attempts to finish.
func (p *PriorityFallbackProvider) Stop() error {
	p.mu.Lock()
	p.active = nil
	for run := range p.runs {
		run.stopped = true
		run.cancel()
	}
	attempts := make([]chan struct{}, 0, len(p.attempts))
	for _, settled := range p.attempts {
		attempts = append(attempts, settled)
	}
	p.mu.Unlock()

	var firstErr error
	for _, prov := range p.providerList() {
		if prov == nil {
			continue
		}
		if err := prov.Stop(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, settled := range attempts {
		<-settled
	}
	return firstErr
}

func (p *PriorityFallbackProvider) IsRunning() bool {
	p.mu.Lock()
	active := p.active
	p.mu.Unlock()

	if active == nil {
		return false
	}
	if hr, ok := active.(interface{ IsRunning() bool }); ok {
		return hr.IsRunning()
	}
	return true
}

// Stop shuts down all active tunnel providers outside m.mu and waits for abandoned Start goroutines.
func (m *TunnelManager) Stop() error {
	m.stopMu.Lock()
	defer m.stopMu.Unlock()

	m.mu.Lock()
	m.stopped = true
	providers := make([]TunnelProvider, len(m.providers))
	copy(providers, m.providers)
	cancels := make([]context.CancelFunc, 0, len(m.startCancels))
	for _, cancel := range m.startCancels {
		cancels = append(cancels, cancel)
	}
	m.activeURLs = nil
	m.running = false
	m.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}

	var firstErr error
	for _, p := range providers {
		if err := p.Stop(); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	m.startWG.Wait()
	return firstErr
}
