package gmail

import (
	"errors"
	"testing"

	"google.golang.org/api/gmail/v1"
)

func TestExtractSenderName(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"Full Name with Angle Brackets", "Ahmet Yilmaz <ahmet@example.com>", "Ahmet Yilmaz"},
		{"Quoted Name", "\"Mehmet Demir\" <mehmet@example.com>", "Mehmet Demir"},
		{"Email Only in Angle Brackets", "<onlyemail@example.com>", "<onlyemail@example.com>"},
		{"Plain Email", "plain@example.com", "plain@example.com"},
		{"Empty Header", "", "Bilinmeyen Gönderen"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			actual := extractSenderName(tc.input)
			if actual != tc.expected {
				t.Errorf("input '%s': expected '%s', got '%s'", tc.input, tc.expected, actual)
			}
		})
	}
}

func TestExtractHeader(t *testing.T) {
	headers := []*gmail.MessagePartHeader{
		{Name: "Subject", Value: "Aylik Rapor"},
		{Name: "From", Value: "Ali Veli <ali@example.com>"},
		{Name: "Date", Value: "Mon, 01 Jan 2026 12:00:00 +0300"},
	}

	if val := extractHeader(headers, "Subject"); val != "Aylik Rapor" {
		t.Errorf("expected Subject 'Aylik Rapor', got '%s'", val)
	}

	if val := extractHeader(headers, "subject"); val != "Aylik Rapor" {
		t.Errorf("expected case-insensitive match for subject, got '%s'", val)
	}

	if val := extractHeader(headers, "NonExistent"); val != "" {
		t.Errorf("expected empty string for non-existent header, got '%s'", val)
	}
}

func TestSanitizeFolderName(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"Re Prefix", "Re: Onemli Toplanti", "Onemli Toplanti"},
		{"FWD Prefix", "Fwd: Fatura No 123", "Fatura No 123"},
		{"YNT Prefix", "YNT: Musteri Talebi", "Musteri Talebi"},
		{"Invalid Chars", "Proje:Detay*Rapor?.pdf", "Proje_Detay_Rapor_.pdf"},
		{"Trailing Dots and Spaces", "Klasor Adı...   ", "Klasor Adı"},
		{"Empty Name", "", "Konusuz"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			actual := sanitizeFolderName(tc.input)
			if actual != tc.expected {
				t.Errorf("input '%s': expected '%s', got '%s'", tc.input, tc.expected, actual)
			}
		})
	}
}

func TestIsScopeError(t *testing.T) {
	if !isScopeError(errors.New("googleapi: Error 403: Insufficient Permission, insufficientPermissions")) {
		t.Error("expected true for 403 insufficient permission error")
	}

	if !isScopeError(errors.New("Request had insufficient authentication scopes")) {
		t.Error("expected true for scope error")
	}

	if isScopeError(errors.New("network timeout")) {
		t.Error("expected false for generic network error")
	}

	if isScopeError(nil) {
		t.Error("expected false for nil error")
	}
}

func TestSplitAndTrim(t *testing.T) {
	raw := "pdf; docx, xlsx ; jpg , png"
	res := splitAndTrim(raw, ";,")
	if len(res) != 5 {
		t.Fatalf("expected 5 items, got %d", len(res))
	}

	if res[0] != "pdf" || res[1] != "docx" || res[2] != "xlsx" || res[3] != "jpg" || res[4] != "png" {
		t.Errorf("unexpected elements in split result: %v", res)
	}
}

func TestTruncate(t *testing.T) {
	s := "Cok Uzun Bir E-Posta Konusu Basligi"
	if tr := truncate(s, 10); tr != "Cok Uzun B..." {
		t.Errorf("expected 'Cok Uzun B...', got '%s'", tr)
	}

	if tr := truncate("Kisa", 10); tr != "Kisa" {
		t.Errorf("expected 'Kisa', got '%s'", tr)
	}
}
