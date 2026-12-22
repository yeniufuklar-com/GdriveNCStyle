package shareservice

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"strings"
	"time"
	"unicode/utf8"
)

// SMTPConfig holds resolved SMTP connection settings (with decrypted password).
type SMTPConfig struct {
	Host     string
	Port     int
	Security string // "starttls", "tls", "none"
	Username string
	Password string
	From     string
}

// MailMessage represents an outgoing email with plain text, HTML, and an optional attachment.
type MailMessage struct {
	To             []string
	Subject        string
	TextBody       string
	HTMLBody       string
	AttachmentName string
	AttachmentData []byte
}

// SMTPMailer sends emails over SMTP with STARTTLS/TLS, header injection protection, and timeouts.
type SMTPMailer struct {
	dialTimeout time.Duration
	dialFunc    func(ctx context.Context, network, addr string) (net.Conn, error)
}

// NewSMTPMailer creates a new SMTP mailer.
func NewSMTPMailer() *SMTPMailer {
	return &SMTPMailer{
		dialTimeout: 15 * time.Second,
	}
}

// ParseRecipients splits a comma/semicolon-separated recipient string into validated email addresses.
func ParseRecipients(raw string) ([]string, error) {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r'
	})
	var out []string
	seen := make(map[string]bool)
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		if hasCRLF(trimmed) {
			return nil, fmt.Errorf("geçersiz alıcı adresi: %q", trimmed)
		}
		addr, err := mail.ParseAddress(trimmed)
		if err != nil || addr.Address == "" {
			return nil, fmt.Errorf("geçersiz e-posta adresi: %q", trimmed)
		}
		lower := strings.ToLower(addr.Address)
		if !seen[lower] {
			seen[lower] = true
			out = append(out, addr.Address)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("en az bir geçerli alıcı e-posta adresi gerekli")
	}
	return out, nil
}

func hasCRLF(s string) bool {
	return strings.ContainsAny(s, "\r\n")
}

func sanitizeHeaderValue(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' {
			return ' '
		}
		return r
	}, strings.TrimSpace(s))
}

// loginAuth implements SMTP AUTH LOGIN for servers that do not advertise PLAIN.
type loginAuth struct {
	username string
	password string
}

func (a *loginAuth) Start(_ *smtp.ServerInfo) (string, []byte, error) {
	return "LOGIN", []byte(a.username), nil
}

func (a *loginAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	prompt := strings.ToLower(strings.TrimSpace(string(fromServer)))
	if strings.Contains(prompt, "user") {
		return []byte(a.username), nil
	}
	if strings.Contains(prompt, "pass") {
		return []byte(a.password), nil
	}
	return nil, fmt.Errorf("unexpected SMTP AUTH LOGIN prompt: %q", string(fromServer))
}

// Send transmits msg via cfg.
func (m *SMTPMailer) Send(ctx context.Context, cfg SMTPConfig, msg MailMessage) error {
	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		return errors.New("SMTP sunucu adresi (host) boş olamaz")
	}
	if hasCRLF(host) || hasCRLF(cfg.Username) {
		return errors.New("geçersiz SMTP yapılandırma karakteri")
	}
	port := cfg.Port
	if port <= 0 || port > 65535 {
		port = 587
	}
	fromRaw := strings.TrimSpace(cfg.From)
	if fromRaw == "" {
		fromRaw = strings.TrimSpace(cfg.Username)
	}
	fromAddr, err := mail.ParseAddress(fromRaw)
	if err != nil || fromAddr.Address == "" || hasCRLF(fromRaw) {
		return errors.New("geçerli bir gönderici (From) e-posta adresi gerekli")
	}
	if len(msg.To) == 0 {
		return errors.New("alıcı listesi boş")
	}
	cleanTo := make([]string, 0, len(msg.To))
	for _, rcpt := range msg.To {
		if hasCRLF(rcpt) {
			return errors.New("alıcı adresinde geçersiz satır sonu karakteri")
		}
		parsed, err := mail.ParseAddress(rcpt)
		if err != nil || parsed.Address == "" {
			return fmt.Errorf("geçersiz alıcı adresi: %q", rcpt)
		}
		cleanTo = append(cleanTo, parsed.Address)
	}

	rawMIME, err := buildMIMEMessage(fromAddr, cleanTo, msg)
	if err != nil {
		return err
	}

	if ctx == nil {
		ctx = context.Background()
	}
	timeout := m.dialTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	sec := strings.ToLower(strings.TrimSpace(cfg.Security))
	if sec == "" {
		sec = "starttls"
	}

	dial := m.dialFunc
	if dial == nil {
		d := &net.Dialer{Timeout: timeout}
		dial = d.DialContext
	}

	tlsCfg := &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
	}

	var conn net.Conn
	// Cancelling ctx must also end a stalled SMTP conversation, not only the dial.
	stopWatch := func() bool { return false }
	defer func() { stopWatch() }()
	if sec == "tls" {
		rawConn, derr := dial(dialCtx, "tcp", addr)
		if derr != nil {
			return fmt.Errorf("SMTP TLS bağlantısı başarısız (%s): %w", addr, derr)
		}
		stopWatch = context.AfterFunc(ctx, func() { _ = rawConn.Close() })
		tConn := tls.Client(rawConn, tlsCfg)
		if herr := tConn.HandshakeContext(dialCtx); herr != nil {
			_ = rawConn.Close()
			return fmt.Errorf("SMTP TLS el sıkışması başarısız: %w", herr)
		}
		conn = tConn
	} else {
		rawConn, derr := dial(dialCtx, "tcp", addr)
		if derr != nil {
			return fmt.Errorf("SMTP bağlantısı başarısız (%s): %w", addr, derr)
		}
		stopWatch = context.AfterFunc(ctx, func() { _ = rawConn.Close() })
		conn = rawConn
	}

	_ = conn.SetDeadline(time.Now().Add(timeout * 2))
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("SMTP istemcisi başlatılamadı: %w", err)
	}
	defer client.Close()

	if sec == "starttls" {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(tlsCfg); err != nil {
				return fmt.Errorf("SMTP STARTTLS başarısız: %w", err)
			}
		} else {
			return errors.New("SMTP sunucusu STARTTLS desteklemiyor")
		}
	}

	if strings.TrimSpace(cfg.Username) != "" {
		if ok, mechs := client.Extension("AUTH"); ok {
			var auth smtp.Auth
			if strings.Contains(strings.ToUpper(mechs), "LOGIN") && !strings.Contains(strings.ToUpper(mechs), "PLAIN") {
				auth = &loginAuth{username: cfg.Username, password: cfg.Password}
			} else {
				auth = smtp.PlainAuth("", cfg.Username, cfg.Password, host)
			}
			if err := client.Auth(auth); err != nil {
				return fmt.Errorf("SMTP kimlik doğrulaması başarısız: %w", err)
			}
		}
	}

	if err := client.Mail(fromAddr.Address); err != nil {
		return fmt.Errorf("SMTP MAIL FROM hatası: %w", err)
	}
	for _, rcpt := range cleanTo {
		if err := client.Rcpt(rcpt); err != nil {
			return fmt.Errorf("SMTP RCPT TO (%s) hatası: %w", rcpt, err)
		}
	}

	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("SMTP DATA hatası: %w", err)
	}
	if _, err := w.Write(rawMIME); err != nil {
		_ = w.Close()
		return fmt.Errorf("SMTP gövde yazma hatası: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("SMTP DATA kapatma hatası: %w", err)
	}
	return client.Quit()
}

func randomBoundary() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "GDT_" + hex.EncodeToString(b)
}

func buildMIMEMessage(from *mail.Address, to []string, msg MailMessage) ([]byte, error) {
	if from == nil || strings.TrimSpace(from.Address) == "" {
		return nil, errors.New("gönderici adresi boş")
	}
	if strings.TrimSpace(from.Name) == "" {
		from.Name = mailFromDisplayName
	}
	subject := sanitizeHeaderValue(msg.Subject)
	if subject == "" {
		subject = brandedMailSubject("Sistem Bildirimi", "")
	}
	textBody := strings.TrimRight(msg.TextBody, "\r\n") + "\n\n" + mailFooterPlain(from.Address)
	htmlBody := ""
	if strings.TrimSpace(msg.HTMLBody) != "" {
		htmlBody = appendHTMLFooter(strings.TrimRight(msg.HTMLBody, "\r\n"), mailFooterHTML(from.Address))
	}
	var buf bytes.Buffer

	writeHeader := func(k, v string) {
		buf.WriteString(k)
		buf.WriteString(": ")
		buf.WriteString(sanitizeHeaderValue(v))
		buf.WriteString("\r\n")
	}
	// writeTextHeader writes free text; encodeHeaderText sanitizes it and its
	// folding CRLFs must survive.
	writeTextHeader := func(k, v string) {
		buf.WriteString(k + ": " + encodeHeaderText(k, v) + "\r\n")
	}

	writeHeader("From", from.String())
	writeHeader("To", strings.Join(to, ", "))
	writeHeader("Reply-To", from.Address)
	writeTextHeader("Subject", subject)
	writeHeader("Date", time.Now().Format(time.RFC1123Z))
	writeHeader("Message-ID", newMessageID(from.Address))
	writeTextHeader("Organization", mailBrandName)
	writeTextHeader("X-Mailer", mailXMailer)
	writeHeader("Auto-Submitted", "auto-generated")
	writeHeader("MIME-Version", "1.0")

	hasAttach := len(msg.AttachmentData) > 0 && strings.TrimSpace(msg.AttachmentName) != ""
	mixedBoundary := randomBoundary()
	altBoundary := randomBoundary()

	if hasAttach {
		writeHeader("Content-Type", fmt.Sprintf(`multipart/mixed; boundary="%s"`, mixedBoundary))
		buf.WriteString("\r\n")
		buf.WriteString("--" + mixedBoundary + "\r\n")
	}

	if htmlBody != "" {
		buf.WriteString(fmt.Sprintf("Content-Type: multipart/alternative; boundary=\"%s\"\r\n\r\n", altBoundary))

		// Plain text part
		buf.WriteString("--" + altBoundary + "\r\n")
		buf.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
		buf.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
		writeBase64Wrapped(&buf, []byte(textBody))

		// HTML part
		buf.WriteString("--" + altBoundary + "\r\n")
		buf.WriteString("Content-Type: text/html; charset=UTF-8\r\n")
		buf.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
		writeBase64Wrapped(&buf, []byte(htmlBody))

		buf.WriteString("--" + altBoundary + "--\r\n")
	} else {
		buf.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
		buf.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
		writeBase64Wrapped(&buf, []byte(textBody))
	}

	if hasAttach {
		attachName := sanitizeHeaderValue(msg.AttachmentName)
		attachName = strings.ReplaceAll(attachName, `"`, "_")
		buf.WriteString("--" + mixedBoundary + "\r\n")
		buf.WriteString(fmt.Sprintf("Content-Type: text/plain; charset=UTF-8; name=\"%s\"\r\n", attachName))
		buf.WriteString(fmt.Sprintf("Content-Disposition: attachment; filename=\"%s\"\r\n", attachName))
		buf.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
		writeBase64Wrapped(&buf, msg.AttachmentData)
		buf.WriteString("--" + mixedBoundary + "--\r\n")
	}

	return buf.Bytes(), nil
}

const (
	maxHeaderLine  = 76
	maxEncodedWord = 75
)

// encodeSubject returns the Subject value ready to follow "Subject: ".
func encodeSubject(s string) string {
	return encodeHeaderText("Subject", s)
}

// encodeHeaderText makes free text safe for the named header: CR/LF are
// neutralised, printable ASCII stays readable (folded at spaces), and anything
// else becomes folded RFC 2047 encoded words.
func encodeHeaderText(name, value string) string {
	value = sanitizeHeaderValue(value)
	firstRoom := maxHeaderLine - len(name) - len(": ")
	if folded, ok := foldPlainHeader(value, firstRoom); ok {
		return folded
	}
	return encodeWords(value, firstRoom)
}

// foldPlainHeader reports false when value cannot be sent unencoded without
// changing it or exceeding the line limit.
func foldPlainHeader(value string, firstRoom int) (string, bool) {
	for i := 0; i < len(value); i++ {
		if value[i] < ' ' || value[i] > '~' {
			return "", false
		}
	}
	if strings.Contains(value, "=?") {
		return "", false
	}
	if len(value) <= firstRoom {
		return value, true
	}
	var out strings.Builder
	room := firstRoom
	for i, word := range strings.Split(value, " ") {
		// Unfolding collapses runs of spaces, so an empty word cannot be folded.
		if word == "" {
			return "", false
		}
		switch {
		case i == 0:
		case len(word)+1 <= room:
			out.WriteByte(' ')
			room--
		default:
			out.WriteString("\r\n ")
			room = maxHeaderLine - 1
		}
		if len(word) > room {
			return "", false
		}
		out.WriteString(word)
		room -= len(word)
	}
	return out.String(), true
}

// encodeWords splits value into UTF-8 "B" encoded words on rune boundaries.
func encodeWords(value string, firstRoom int) string {
	const prefix, suffix = "=?UTF-8?B?", "?="
	var out strings.Builder
	room := firstRoom
	for value != "" {
		// Base64 emits 4 characters for every 3 input bytes.
		maxBytes := (min(room, maxEncodedWord) - len(prefix) - len(suffix)) / 4 * 3
		n := 0
		for n < len(value) {
			_, size := utf8.DecodeRuneInString(value[n:])
			if n+size > maxBytes {
				break
			}
			n += size
		}
		out.WriteString(prefix + base64.StdEncoding.EncodeToString([]byte(value[:n])) + suffix)
		value = value[n:]
		if value != "" {
			out.WriteString("\r\n ")
			room = maxHeaderLine - 1
		}
	}
	return out.String()
}

func writeBase64Wrapped(buf *bytes.Buffer, data []byte) {
	enc := base64.StdEncoding.EncodeToString(data)
	for len(enc) > 76 {
		buf.WriteString(enc[:76])
		buf.WriteString("\r\n")
		enc = enc[76:]
	}
	if len(enc) > 0 {
		buf.WriteString(enc)
		buf.WriteString("\r\n")
	}
}
