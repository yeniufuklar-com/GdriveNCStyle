package shareservice

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"html"
	"strings"
)

const (
	mailBrandName       = "GDrive Araçları Rapor Servis Hizmeti"
	mailFromDisplayName = mailBrandName
	mailXMailer         = mailBrandName
)

// brandedMailSubject keeps every automated message visually tied to the
// product and company. The visible subject is still encoded as RFC 2047 when
// it contains Turkish characters.
func brandedMailSubject(base, detail string) string {
	base = strings.TrimSpace(base)
	detail = strings.TrimSpace(detail)
	switch {
	case base != "" && detail != "":
		return fmt.Sprintf("[%s] %s — %s", mailBrandName, base, detail)
	case base != "":
		return fmt.Sprintf("[%s] %s", mailBrandName, base)
	case detail != "":
		return fmt.Sprintf("[%s] %s", mailBrandName, detail)
	default:
		return fmt.Sprintf("[%s]", mailBrandName)
	}
}

func newMessageID(address string) string {
	domain := "gdrivetools.local"
	address = strings.TrimSpace(address)
	if at := strings.LastIndex(address, "@"); at >= 0 && at < len(address)-1 {
		domain = address[at+1:]
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return fmt.Sprintf("<%s@%s>", hex.EncodeToString(b), domain)
}

func mailFooterPlain(supportAddress string) string {
	return fmt.Sprintf(
		"—\n%s\n7-24 Paylaşım Servisi\nBu e-posta, paylaşım servisi bildirim/raporlama ayarları nedeniyle otomatik olarak gönderilmiştir.\nDestek: %s",
		mailBrandName, strings.TrimSpace(supportAddress))
}

func mailFooterHTML(supportAddress string) string {
	support := html.EscapeString(strings.TrimSpace(supportAddress))
	return fmt.Sprintf(
		`<div style="font-family:Segoe UI,Roboto,Arial,sans-serif;margin-top:18px;padding-top:12px;border-top:1px solid #cbd5e1;font-size:11px;line-height:1.6;color:#64748b;"><strong>%s</strong><br>7-24 Paylaşım Servisi<br>Bu e-posta, paylaşım servisi bildirim/raporlama ayarları nedeniyle otomatik olarak gönderilmiştir.<br>Destek: <a href="mailto:%s" style="color:#2563eb;text-decoration:none;">%s</a></div>`,
		html.EscapeString(mailBrandName), support, support)
}

// appendHTMLFooter inserts footer before the last </body> tag (any letter
// case), or at the end when the body has none.
func appendHTMLFooter(body, footer string) string {
	const tag = "</body>"
	// Compare in place: strings.ToLower can change byte offsets.
	for i := len(body) - len(tag); i >= 0; i-- {
		if strings.EqualFold(body[i:i+len(tag)], tag) {
			return body[:i] + footer + body[i:]
		}
	}
	return body + footer
}
