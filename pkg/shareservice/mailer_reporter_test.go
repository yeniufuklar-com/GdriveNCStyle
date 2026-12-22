package shareservice

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	netmail "net/mail"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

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

func TestRelayAlertFollowsServiceLifecycleSetting(t *testing.T) {
	cfg := *config.DefaultShareServiceConfig()
	cfg.MailEnabled = true
	cfg.SMTPHost = "x"
	cfg.MailRecipients = "a@example.com"
	cfg.MailFrom = "b@example.com"
	var n atomic.Int32
	m := NewSMTPMailer()
	m.dialFunc = func(context.Context, string, string) (net.Conn, error) { n.Add(1); return nil, errors.New("x") }
	d := NewAlertDispatcher(cfg, m, nil, t.TempDir()+"/s.json")
	d.Notify("service", "k", "s", "d")
	if n.Load() != 1 {
		t.Fatalf("control failed: %d", n.Load())
	}
	d.Notify("cloudrelay", "failed:1", "s", "d")
	if n.Load() != 2 {
		t.Fatal("cloudrelay alert silently dropped")
	}

	cfg.AlertOnServiceLifecycle = false
	d.UpdateConfig(cfg)
	d.Notify("cloudrelay", "failed:2", "s", "d")
	if n.Load() != 2 {
		t.Fatal("cloudrelay alert sent although service lifecycle alerts are off")
	}
}

// mimeHTMLPart returns the decoded text/html part of a multipart/alternative message.
func mimeHTMLPart(t *testing.T, raw []byte) string {
	t.Helper()
	msg, err := netmail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	_, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	mr := multipart.NewReader(msg.Body, params["boundary"])
	for {
		part, err := mr.NextPart()
		if err != nil {
			t.Fatalf("no HTML part: %v", err)
		}
		if !strings.HasPrefix(part.Header.Get("Content-Type"), "text/html") {
			continue
		}
		data, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, part))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
}

func TestHTMLFooterInsideDocument(t *testing.T) {
	_, _, h := RenderDigestEmail(DigestStats{})
	raw, err := buildMIMEMessage(&netmail.Address{Address: "a@example.com"}, []string{"b@example.com"},
		MailMessage{Subject: "s", TextBody: "x", HTMLBody: h})
	if err != nil {
		t.Fatal(err)
	}
	full := mimeHTMLPart(t, raw)
	footer := strings.Index(full, "Destek:")
	if footer < 0 || strings.Index(full, "</body>") < footer || strings.Index(full, "</html>") < footer {
		t.Fatalf("footer placed outside the document:\n%s", full)
	}
}

func TestSubjectEncodedWordLimit(t *testing.T) {
	raw, err := buildMIMEMessage(&netmail.Address{Address: "a@example.com"}, []string{"b@example.com"}, MailMessage{Subject: brandedMailSubject("Paylaşım Servisi Başlatıldı", ""), TextBody: "x"})
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(raw), "\r\n") {
		if i := strings.Index(l, "=?"); i >= 0 && len(l)-i > 75 {
			t.Errorf("encoded-word %d chars (max 75): %.30s", len(l)-i, l)
		}
	}
}

func TestAppendHTMLFooter(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"no body tag", "<div>x</div>", "<div>x</div>F"},
		{"lower case", "<html><body>x</body></html>", "<html><body>xF</body></html>"},
		{"upper case", "<HTML><BODY>x</BODY></HTML>", "<HTML><BODY>xF</BODY></HTML>"},
		{"last one wins", "<body><pre></body></pre></Body>", "<body><pre></body></pre>F</Body>"},
		// Lower-casing 'İ' changes its byte length; the insert position must not shift.
		{"non-ascii before tag", "<body>İİİ</body>", "<body>İİİF</body>"},
		{"empty", "", "F"},
	}
	for _, c := range cases {
		if got := appendHTMLFooter(c.body, "F"); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestEncodeSubject(t *testing.T) {
	cases := map[string]string{
		"short ascii":        "Server report",
		"long ascii":         strings.Repeat("report line ", 20) + "end",
		"long ascii token":   strings.Repeat("a", 200),
		"ascii double space": strings.Repeat("word  ", 30) + "end",
		"ascii encoded word": "=?UTF-8?B?eA==?=",
		"turkish":            brandedMailSubject("Paylaşım Servisi Başlatıldı", ""),
		"two byte runes":     strings.Repeat("ş", 150),
		"odd offset runes":   "a" + strings.Repeat("ğ€", 60),
		"four byte runes":    strings.Repeat("😀", 60),
	}
	for name, subject := range cases {
		t.Run(name, func(t *testing.T) {
			enc := encodeSubject(subject)
			for i, line := range strings.Split("Subject: "+enc, "\r\n") {
				if len(line) > 76 {
					t.Errorf("line %d is %d chars: %q", i, len(line), line)
				}
				if i > 0 && !strings.HasPrefix(line, " ") {
					t.Errorf("continuation line without leading space: %q", line)
				}
				for _, word := range strings.Fields(line) {
					if !strings.HasPrefix(word, "=?UTF-8?B?") {
						continue
					}
					if len(word) > 75 {
						t.Errorf("encoded word is %d chars: %q", len(word), word)
					}
					text, err := new(mime.WordDecoder).Decode(word)
					if err == nil && !utf8.ValidString(text) {
						t.Errorf("UTF-8 character split: %q", word)
					}
				}
			}
			msg, err := netmail.ReadMessage(strings.NewReader("Subject: " + enc + "\r\n\r\n"))
			if err != nil {
				t.Fatal(err)
			}
			got, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
			if err != nil || got != subject {
				t.Fatalf("decoded %q (%v), want %q", got, err, subject)
			}
		})
	}
	if got := encodeSubject("Server report"); got != "Server report" {
		t.Errorf("short ASCII subject must stay readable: %q", got)
	}
	if got := encodeSubject(cases["long ascii"]); strings.Contains(got, "=?") {
		t.Errorf("foldable ASCII subject must stay readable: %q", got)
	}
}

func TestSubjectHeaderInjection(t *testing.T) {
	for _, subject := range []string{
		"a\r\nBcc: evil@example.com",
		"ş\r\nBcc: evil@example.com",
		strings.Repeat("x ", 60) + "\nBcc: evil@example.com",
		"a\r\n\r\nbody",
	} {
		raw, err := buildMIMEMessage(&netmail.Address{Address: "a@example.com"}, []string{"b@example.com"},
			MailMessage{Subject: subject, TextBody: "x"})
		if err != nil {
			t.Fatal(err)
		}
		msg, err := netmail.ReadMessage(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if msg.Header.Get("Bcc") != "" || msg.Header.Get("MIME-Version") != "1.0" {
			t.Errorf("header injection via %q:\n%s", subject, raw)
		}
	}
}

func TestBrandHeadersRespectLineLimits(t *testing.T) {
	raw, err := buildMIMEMessage(&netmail.Address{Address: "a@example.com"}, []string{"b@example.com"},
		MailMessage{Subject: "s", TextBody: "x"})
	if err != nil {
		t.Fatal(err)
	}
	headers, _, _ := strings.Cut(string(raw), "\r\n\r\n")
	current := ""
	for _, line := range strings.Split(headers, "\r\n") {
		if !strings.HasPrefix(line, " ") {
			current, _, _ = strings.Cut(line, ":")
		}
		if (current == "Organization" || current == "X-Mailer") && len(line) > 76 {
			t.Errorf("%s line is %d chars: %q", current, len(line), line)
		}
	}
}

func TestUnknownAlertCategoryIsLogged(t *testing.T) {
	logger := NewServiceLogger(t.TempDir(), "info", 30, 10)
	d := NewAlertDispatcher(*config.DefaultShareServiceConfig(), nil, logger, t.TempDir()+"/s.json")
	d.Notify("cloudrely", "k", "s", "d")
	log := readServiceLog(t, logger.Dir())
	if !strings.Contains(log, "[WARN]") || !strings.Contains(log, "cloudrely") {
		t.Fatalf("unknown category not logged: %q", log)
	}
}
