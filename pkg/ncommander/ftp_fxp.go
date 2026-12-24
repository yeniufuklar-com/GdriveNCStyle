package ncommander

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/textproto"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gdrive_mirror_wails/pkg/config"
)

var pasvRegex = regexp.MustCompile(`\(([0-9]+),([0-9]+),([0-9]+),([0-9]+),([0-9]+),([0-9]+)\)`)

// FXPControlConn represents an active RFC 959 control connection for FXP transactions
type FXPControlConn struct {
	rawConn net.Conn
	tp      *textproto.Conn
}

func dialFXPControl(ctx context.Context, profile config.RemoteServerProfile) (*FXPControlConn, error) {
	port := profile.Port
	if port == 0 {
		port = 21
	}
	addr := ftpHostAddr(profile.Host, port)
	// PASV/PORT carry IPv4 addresses only.
	dialAddr := addr
	if !ftpIsIPLiteral(profile.Host) {
		if ip, err := ftpLookupIPv4(ctx, profile.Host); err == nil {
			dialAddr = net.JoinHostPort(ip.String(), strconv.Itoa(port))
		}
	}

	var d net.Dialer
	d.Timeout = 15 * time.Second

	rawConn, err := d.DialContext(ctx, "tcp", dialAddr)
	if err != nil {
		return nil, fmt.Errorf("FTP bağlantı hatası (%s): %w", addr, err)
	}

	if profile.TLS || strings.EqualFold(profile.Protocol, "ftps") {
		// Same policy as FTPFileSource: system-root x509 verification first,
		// TOFU certificate pinning (known_hosts.json) as fallback.
		pin := newFTPSPinVerifier(profile.Host, port)
		tlsConfig := &tls.Config{
			InsecureSkipVerify:    true,
			ServerName:            profile.Host,
			VerifyPeerCertificate: pin.verify,
		}
		tlsConn := tls.Client(rawConn, tlsConfig)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = tlsConn.Close()
			if pinErr := pin.lastErr(); pinErr != nil {
				return nil, fmt.Errorf("FTPS sunucu sertifikası doğrulanamadı (%s): %w", addr, pinErr)
			}
			return nil, fmt.Errorf("FTPS TLS el sıkışma hatası (%s): %w", addr, err)
		}
		rawConn = tlsConn
	}

	tp := textproto.NewConn(rawConn)

	// Read initial greeting (e.g. 220 Service Ready)
	code, msg, err := tp.ReadResponse(220)
	if err != nil {
		_ = rawConn.Close()
		return nil, fmt.Errorf("FTP karşılama hatası (%d %s): %w", code, msg, err)
	}

	user := profile.Username
	if user == "" {
		user = "anonymous"
	}
	pass := profile.Password
	if pass == "" {
		pass = "anonymous"
	}

	// USER command
	id, err := tp.Cmd("USER %s", user)
	if err != nil {
		_ = rawConn.Close()
		return nil, err
	}
	tp.StartResponse(id)
	code, msg, err = tp.ReadResponse(331)
	if err != nil && code != 230 { // 230 means no password required
		tp.EndResponse(id)
		_ = rawConn.Close()
		return nil, fmt.Errorf("FTP USER hatası (%d %s): %w", code, msg, err)
	}
	tp.EndResponse(id)

	// PASS command if needed
	if code == 331 {
		id, err = tp.Cmd("PASS %s", pass)
		if err != nil {
			_ = rawConn.Close()
			return nil, err
		}
		tp.StartResponse(id)
		code, msg, err = tp.ReadResponse(230)
		if err != nil {
			tp.EndResponse(id)
			_ = rawConn.Close()
			return nil, fmt.Errorf("FTP PASS hatası (%d %s): %w", code, msg, err)
		}
		tp.EndResponse(id)
	}

	// Binary mode (TYPE I)
	id, err = tp.Cmd("TYPE I")
	if err == nil {
		tp.StartResponse(id)
		_, _, _ = tp.ReadResponse(200)
		tp.EndResponse(id)
	}

	return &FXPControlConn{
		rawConn: rawConn,
		tp:      tp,
	}, nil
}

func (c *FXPControlConn) Close() {
	if c.tp != nil {
		id, err := c.tp.Cmd("QUIT")
		if err == nil {
			c.tp.StartResponse(id)
			_, _, _ = c.tp.ReadResponse(221)
			c.tp.EndResponse(id)
		}
		_ = c.tp.Close()
	}
	if c.rawConn != nil {
		_ = c.rawConn.Close()
	}
}

// TryFXPTransfer attempts a direct server-to-server FXP transfer between two FTP servers.
// Returns an error if either server prohibits FXP (Anti-Bounce protection), prompting fallback.
func TryFXPTransfer(
	ctx context.Context,
	srcProfile config.RemoteServerProfile,
	srcPath string,
	tgtProfile config.RemoteServerProfile,
	tgtPath string,
	size int64,
) error {
	// 1. Establish control connection to Target Server
	tgtConn, err := dialFXPControl(ctx, tgtProfile)
	if err != nil {
		return fmt.Errorf("hedef FTP sunucusuna FXP bağlantısı kurulamadı: %w", err)
	}
	defer tgtConn.Close()

	// 2. Establish control connection to Source Server
	srcConn, err := dialFXPControl(ctx, srcProfile)
	if err != nil {
		return fmt.Errorf("kaynak FTP sunucusuna FXP bağlantısı kurulamadı: %w", err)
	}
	defer srcConn.Close()

	// 3. Send PASV to Target Server
	idPasv, err := tgtConn.tp.Cmd("PASV")
	if err != nil {
		return fmt.Errorf("hedef sunucuya PASV gönderilemedi: %w", err)
	}
	tgtConn.tp.StartResponse(idPasv)
	code, pasvMsg, err := tgtConn.tp.ReadResponse(227)
	tgtConn.tp.EndResponse(idPasv)
	if err != nil {
		return fmt.Errorf("hedef sunucu PASV yanıtı vermedi (%d %s): %w", code, pasvMsg, err)
	}

	matches := pasvRegex.FindStringSubmatch(pasvMsg)
	if len(matches) != 7 {
		return fmt.Errorf("hedef sunucudan geçersiz PASV yanıtı: %s", pasvMsg)
	}

	h1, h2, h3, h4 := matches[1], matches[2], matches[3], matches[4]
	p1, _ := strconv.Atoi(matches[5])
	p2, _ := strconv.Atoi(matches[6])
	targetIP := fmt.Sprintf("%s.%s.%s.%s", h1, h2, h3, h4)

	// If target returned private or loopback IP (behind NAT), resolve target host public IP
	ipObj := net.ParseIP(targetIP)
	if ipObj == nil || ipObj.IsPrivate() || ipObj.IsLoopback() || ipObj.IsUnspecified() {
		resolvedIPs, rErr := net.LookupIP(tgtProfile.Host)
		if rErr == nil && len(resolvedIPs) > 0 {
			var publicIP net.IP
			for _, r := range resolvedIPs {
				if r.To4() != nil && !r.IsPrivate() && !r.IsLoopback() {
					publicIP = r.To4()
					break
				}
			}
			if publicIP == nil {
				publicIP = resolvedIPs[0].To4()
			}
			if publicIP != nil {
				ipParts := strings.Split(publicIP.String(), ".")
				if len(ipParts) == 4 {
					h1, h2, h3, h4 = ipParts[0], ipParts[1], ipParts[2], ipParts[3]
				}
			}
		}
	}

	portArg := fmt.Sprintf("%s,%s,%s,%s,%d,%d", h1, h2, h3, h4, p1, p2)

	// 4. Send PORT <TargetIP:Port> to Source Server
	idPort, err := srcConn.tp.Cmd("PORT %s", portArg)
	if err != nil {
		return fmt.Errorf("kaynak sunucuya PORT komutu gönderilemedi: %w", err)
	}
	srcConn.tp.StartResponse(idPort)
	code, portMsg, err := srcConn.tp.ReadResponse(200)
	srcConn.tp.EndResponse(idPort)
	if err != nil {
		// Server Anti-Bounce / FXP protection triggered (500/501/550)
		return fmt.Errorf("kaynak sunucu FXP (PORT) komutunu reddetti (%d %s): %w", code, portMsg, err)
	}

	// 5. Initiate STOR on Target Server
	cleanTgtPath := path.Clean(strings.ReplaceAll(tgtPath, "\\", "/"))
	idStor, err := tgtConn.tp.Cmd("STOR %s", cleanTgtPath)
	if err != nil {
		return fmt.Errorf("hedef sunucuya STOR gönderilemedi: %w", err)
	}
	tgtConn.tp.StartResponse(idStor)
	code, storMsg, err := tgtConn.tp.ReadResponse(150)
	if err != nil && code != 125 {
		tgtConn.tp.EndResponse(idStor)
		return fmt.Errorf("hedef sunucu STOR başlatamadı (%d %s): %w", code, storMsg, err)
	}

	// 6. Initiate RETR on Source Server
	cleanSrcPath := path.Clean(strings.ReplaceAll(srcPath, "\\", "/"))
	idRetr, err := srcConn.tp.Cmd("RETR %s", cleanSrcPath)
	if err != nil {
		tgtConn.tp.EndResponse(idStor)
		return fmt.Errorf("kaynak sunucuya RETR gönderilemedi: %w", err)
	}
	srcConn.tp.StartResponse(idRetr)
	code, retrMsg, err := srcConn.tp.ReadResponse(150)
	if err != nil && code != 125 {
		srcConn.tp.EndResponse(idRetr)
		tgtConn.tp.EndResponse(idStor)
		return fmt.Errorf("kaynak sunucu RETR başlatamadı (%d %s): %w", code, retrMsg, err)
	}

	// 7. Wait for transfer completion on both servers (226 Transfer complete)
	errChan := make(chan error, 2)

	go func() {
		c, m, e := srcConn.tp.ReadResponse(226)
		srcConn.tp.EndResponse(idRetr)
		if e != nil && c != 250 && c != 200 {
			errChan <- fmt.Errorf("kaynak sunucu aktarım tamamlama hatası (%d %s): %w", c, m, e)
			return
		}
		errChan <- nil
	}()

	go func() {
		c, m, e := tgtConn.tp.ReadResponse(226)
		tgtConn.tp.EndResponse(idStor)
		if e != nil && c != 250 && c != 200 {
			errChan <- fmt.Errorf("hedef sunucu aktarım tamamlama hatası (%d %s): %w", c, m, e)
			return
		}
		errChan <- nil
	}()

	for i := 0; i < 2; i++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case tErr := <-errChan:
			if tErr != nil {
				return tErr
			}
		}
	}

	return nil
}
