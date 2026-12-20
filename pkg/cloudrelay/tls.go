package cloudrelay

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"strings"
)

// ParseCACertPEM accepts either a raw PEM certificate block or a Base64-encoded PEM
// (tolerating whitespace/newlines introduced when copying from a narrow terminal).
// Returns (nil, nil) when raw is empty, meaning callers should rely on system roots.
func ParseCACertPEM(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}

	var pemBytes []byte
	if strings.Contains(trimmed, "-----BEGIN CERTIFICATE-----") {
		pemBytes = []byte(trimmed)
	} else {
		compact := strings.Map(func(r rune) rune {
			switch r {
			case ' ', '\t', '\r', '\n':
				return -1
			default:
				return r
			}
		}, trimmed)
		decoded, err := base64.StdEncoding.DecodeString(compact)
		if err != nil {
			return nil, fmt.Errorf("CA sertifikası Base64 olarak çözümlenemedi: %w", err)
		}
		pemBytes = bytes.TrimSpace(decoded)
	}

	if !bytes.Contains(pemBytes, []byte("-----BEGIN CERTIFICATE-----")) {
		return nil, fmt.Errorf("geçerli PEM sertifika başlığı (BEGIN CERTIFICATE) bulunamadı")
	}

	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, fmt.Errorf("CA sertifikası x509 olarak ayrıştırılamadı")
	}
	return pemBytes, nil
}

// NewPinnedTLSConfig returns a TLS 1.2+ config. When caRaw is non-empty, ONLY the
// provided CA certificate is trusted (strict pinning to the user's relay worker).
func NewPinnedTLSConfig(caRaw string) (*tls.Config, error) {
	pemBytes, err := ParseCACertPEM(caRaw)
	if err != nil {
		return nil, err
	}

	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
	}
	if len(pemBytes) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, fmt.Errorf("sabitlenmiş CA sertifika havuzu oluşturulamadı")
		}
		tlsCfg.RootCAs = pool
	}
	return tlsCfg, nil
}
