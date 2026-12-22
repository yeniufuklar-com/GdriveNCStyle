package shareservice

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"net"
	netmail "net/mail"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/ncommander"
)

type fakeSMTPServer struct {
	ln       net.Listener
	mu       sync.Mutex
	messages []string
}

func startFakeSMTP(t *testing.T) *fakeSMTPServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &fakeSMTPServer{ln: ln}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go srv.handleConn(c)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return srv
}

func (s *fakeSMTPServer) handleConn(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	writeLine := func(line string) { _, _ = fmt.Fprintf(c, "%s\r\n", line) }
	writeLine("220 fake.smtp.local ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		upper := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
			writeLine("250-fake.smtp.local")
			writeLine("250 AUTH PLAIN LOGIN")
		case strings.HasPrefix(upper, "AUTH"):
			writeLine("235 Authentication successful")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			writeLine("250 OK")
		case strings.HasPrefix(upper, "RCPT TO:"):
			writeLine("250 OK")
		case upper == "DATA":
			writeLine("354 End data with <CR><LF>.<CR><LF>")
			var body strings.Builder
			for {
				dline, derr := r.ReadString('\n')
				if derr != nil {
					return
				}
				if strings.TrimRight(dline, "\r\n") == "." {
					break
				}
				body.WriteString(dline)
			}
			s.mu.Lock()
			s.messages = append(s.messages, body.String())
			s.mu.Unlock()
			writeLine("250 Queued")
		case upper == "QUIT":
			writeLine("221 Bye")
			return
		default:
			writeLine("250 OK")
		}
	}
}

func TestSMTPMailerReportAndAlertCooldown(t *testing.T) {
	smtpSrv := startFakeSMTP(t)
	host, portStr, _ := net.SplitHostPort(smtpSrv.ln.Addr().String())
	var port int
	_, _ = fmt.Sscanf(portStr, "%d", &port)

	tmp := t.TempDir()
	logDir := filepath.Join(tmp, "service_logs")
	statePath := filepath.Join(tmp, "service_state.json")

	logger := NewServiceLogger(logDir, "info", 30, 10)
	logger.Audit(AuditEntry{
		Level:    "INFO",
		Category: "share",
		Event:    ncommander.NCShareActionDownload,
		ShareID:  "nc-1",
		RemoteIP: "198.51.100.20",
		Bytes:    2048,
		Status:   ncommander.NCShareStatusCompleted,
	})
	logger.Audit(AuditEntry{
		Level:    "ERROR",
		Category: "security",
		Event:    "ip_banned",
		ShareID:  "nc-1",
		RemoteIP: "203.0.113.5",
		Status:   "blocked",
	})

	svcCfg := *config.DefaultShareServiceConfig()
	svcCfg.MailEnabled = true
	svcCfg.SMTPHost = host
	svcCfg.SMTPPort = port
	svcCfg.SMTPSecurity = "none"
	svcCfg.SMTPUsername = "sender@example.com"
	svcCfg.SMTPPassword = "plain-test-password"
	svcCfg.MailFrom = "sender@example.com"
	svcCfg.MailRecipients = "admin@example.com; ops@example.com"
	svcCfg.AttachLogFile = true
	svcCfg.AlertCooldownMin = 15

	mailer := NewSMTPMailer()

	// CRLF injection attempt must fail
	if err := mailer.Send(context.Background(), SMTPConfig{
		Host: host, Port: port, Security: "none", From: "a@b.com",
	}, MailMessage{
		To: []string{"bad\r\n@b.com"}, Subject: "test", TextBody: "hi",
	}); err == nil {
		t.Fatalf("expected CRLF recipient rejection")
	}

	// Digest send with attachment
	sched := NewReportScheduler(svcCfg, mailer, logger, nil, statePath, time.Now().Add(-1*time.Hour))
	if err := sched.SendNow(context.Background()); err != nil {
		t.Fatalf("SendNow failed: %v", err)
	}

	// Alert dispatcher cooldown (two quick identical alerts -> only 1 email sent)
	now := time.Now()
	alerts := NewAlertDispatcher(svcCfg, mailer, logger, statePath)
	alerts.nowFn = func() time.Time { return now }
	alertSubject := brandedMailSubject("Güvenlik Bildirimi", "Security Alert")
	alerts.Notify("security", "ban:203.0.113.5", alertSubject, "IP banned")
	alerts.Notify("security", "ban:203.0.113.5", alertSubject, "IP banned again")

	// Past cooldown -> second alert succeeds with suppressed note
	now = now.Add(16 * time.Minute)
	alerts.Notify("security", "ban:203.0.113.5", alertSubject, "IP banned third")

	smtpSrv.mu.Lock()
	count := len(smtpSrv.messages)
	firstMsg := ""
	if count > 0 {
		firstMsg = smtpSrv.messages[0]
	}
	smtpSrv.mu.Unlock()

	if count != 3 {
		t.Fatalf("expected 3 SMTP messages (1 digest + 2 alerts), got %d", count)
	}
	if !strings.Contains(firstMsg, "multipart/mixed") || !strings.Contains(firstMsg, "attachment;") {
		t.Fatalf("expected MIME attachment in digest email:\n%s", firstMsg)
	}
	for _, header := range []string{
		"Message-ID: <",
		"Organization: ",
		"Reply-To: sender@example.com",
		"Auto-Submitted: auto-generated",
		"X-Mailer: ",
	} {
		if !strings.Contains(firstMsg, header) {
			t.Fatalf("digest email must contain %q:\n%s", header, firstMsg)
		}
	}

	// Verify scheduler due-time logic
	last := time.Date(2026, 11, 28, 8, 55, 0, 0, time.Local)
	atNine := time.Date(2026, 11, 28, 9, 5, 0, 0, time.Local)
	if !IsReportDue(svcCfg, &last, atNine) {
		t.Fatalf("expected daily 09:00 report to be due at 09:05 when last sent at 08:55")
	}
	if IsReportDue(svcCfg, &atNine, atNine.Add(10*time.Minute)) {
		t.Fatalf("should not re-send daily report same day after 09:00")
	}
}

func TestMailBrandingHeadersSubjectsAndFooter(t *testing.T) {
	subject, textBody, htmlBody := RenderDigestEmail(DigestStats{
		WindowStart: time.Date(2026, 12, 21, 0, 0, 0, 0, time.Local),
		WindowEnd:   time.Date(2026, 12, 22, 0, 0, 0, 0, time.Local),
		Hostname:    "host-1",
	})
	if subject != "[GDrive Araçları Rapor Servis Hizmeti] Sistem Raporu — 22.12.2026" {
		t.Fatalf("unexpected digest subject: %q", subject)
	}
	if !strings.Contains(textBody, "GDrive Araçları 7/24 Paylaşım Servisi Raporu") {
		t.Fatalf("digest text body must use the product name")
	}
	if !strings.Contains(htmlBody, "GDrive Araçları Paylaşım Servisi Raporu") {
		t.Fatalf("digest HTML body must use the product name")
	}
	if got := brandedMailSubject("SMTP Bağlantı Doğrulaması", ""); got !=
		"[GDrive Araçları Rapor Servis Hizmeti] SMTP Bağlantı Doğrulaması" {
		t.Fatalf("unexpected verification subject: %q", got)
	}
	if got := brandedMailSubject("Güvenlik Bildirimi", "ip_ban (203.0.113.5)"); got !=
		"[GDrive Araçları Rapor Servis Hizmeti] Güvenlik Bildirimi — ip_ban (203.0.113.5)" {
		t.Fatalf("unexpected security subject: %q", got)
	}

	raw, err := buildMIMEMessage(&netmail.Address{Address: "sender@example.com"}, []string{"rcpt@example.com"}, MailMessage{
		Subject:  "Konu",
		TextBody: "Merhaba",
	})
	if err != nil {
		t.Fatalf("buildMIMEMessage failed: %v", err)
	}
	parsed, err := netmail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("message headers must parse: %v", err)
	}
	headers := parsed.Header
	if messageID := headers.Get("Message-ID"); !strings.HasPrefix(messageID, "<") ||
		!strings.HasSuffix(messageID, "@example.com>") {
		t.Fatalf("unexpected Message-ID: %q", messageID)
	}
	if headers.Get("Reply-To") != "sender@example.com" {
		t.Fatalf("unexpected Reply-To: %q", headers.Get("Reply-To"))
	}
	if headers.Get("Auto-Submitted") != "auto-generated" {
		t.Fatalf("unexpected Auto-Submitted: %q", headers.Get("Auto-Submitted"))
	}
	organization, err := new(mime.WordDecoder).DecodeHeader(headers.Get("Organization"))
	if err != nil || organization != mailBrandName {
		t.Fatalf("unexpected Organization header: %q (%v)", organization, err)
	}
	xmailer, err := new(mime.WordDecoder).DecodeHeader(headers.Get("X-Mailer"))
	if err != nil || xmailer != mailBrandName {
		t.Fatalf("unexpected X-Mailer header: %q (%v)", xmailer, err)
	}
	from, err := netmail.ParseAddress(headers.Get("From"))
	if err != nil {
		t.Fatalf("From header must parse: %v", err)
	}
	if from.Name != mailBrandName || from.Address != "sender@example.com" {
		t.Fatalf("unexpected From header: %#v", from)
	}
	decodedSubject, err := new(mime.WordDecoder).DecodeHeader(headers.Get("Subject"))
	if err != nil || decodedSubject != "Konu" {
		t.Fatalf("unexpected Subject header: %q (%v)", decodedSubject, err)
	}
	bodyData, err := io.ReadAll(parsed.Body)
	if err != nil {
		t.Fatalf("body must read: %v", err)
	}
	decodedBody, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(string(bodyData), "\r\n", ""))
	if err != nil {
		t.Fatalf("body must be base64: %v", err)
	}
	body := string(decodedBody)
	if !strings.Contains(body, "Merhaba") ||
		!strings.Contains(body, mailBrandName) ||
		!strings.Contains(body, "7-24 Paylaşım Servisi") ||
		!strings.Contains(body, "Destek: sender@example.com") {
		t.Fatalf("mail footer is incomplete:\n%s", body)
	}
	if strings.Contains(body, "Yeni Ufuklar Bilgisayar") ||
		strings.Contains(decodedSubject, "Yeni Ufuklar Bilgisayar") {
		t.Fatalf("mail branding must not use the old company name")
	}
}
