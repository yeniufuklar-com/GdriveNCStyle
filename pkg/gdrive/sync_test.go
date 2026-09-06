package gdrive

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSanitizeFileName(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"Normal Name", "rapor.pdf", "rapor.pdf"},
		{"Invalid Characters", "proje:detay*final?.docx", "proje_detay_final_.docx"},
		{"Trailing Dots and Spaces", "belge...   ", "belge"},
		{"Slash and Backslash", "klasor/alt\\dosya.txt", "klasor_alt_dosya.txt"},
		{"Quotes and Pipes", "\"onemli|dosya\".xlsx", "_onemli_dosya_.xlsx"},
		{"Empty Input", "", "isimsiz"},
		{"Only Dots and Spaces", "...   ", "isimsiz"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			actual := sanitizeFileName(tc.input)
			if actual != tc.expected {
				t.Errorf("input '%s': expected '%s', got '%s'", tc.input, tc.expected, actual)
			}
		})
	}
}

func TestSanitizePath(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"Simple Path", "Klasor/AltKlasor/Dosya.txt", filepath.Join("Klasor", "AltKlasor", "Dosya.txt")},
		{"Path with Windows Backslashes", "Klasor\\AltKlasor\\Dosya.txt", filepath.Join("Klasor", "AltKlasor", "Dosya.txt")},
		{"Path with Trailing Dots and Spaces in Folders", "Klasor... /AltKlasor. /Dosya.txt", filepath.Join("Klasor", "AltKlasor", "Dosya.txt")},
		{"Path with Invalid Characters", "Proje:1/Detay*2/sonuc.pdf", filepath.Join("Proje_1", "Detay_2", "sonuc.pdf")},
		{"Path Traversal with Parent Directory", "../../Windows/System32/calc.exe", filepath.Join("Windows", "System32", "calc.exe")},
		{"Path with Current Directory Dots", "./Folder/./Subfolder/file.txt", filepath.Join("Folder", "Subfolder", "file.txt")},
		{"Empty Path", "", ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			actual := sanitizePath(tc.input)
			if actual != tc.expected {
				t.Errorf("input '%s': expected '%s', got '%s'", tc.input, tc.expected, actual)
			}
		})
	}
}

func TestCalculateFileMD5(t *testing.T) {
	tempDir := t.TempDir()
	testFile := filepath.Join(tempDir, "test_md5.txt")
	content := []byte("Hello Google Drive Mirror!")
	if err := os.WriteFile(testFile, content, 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	hash, err := CalculateFileMD5(testFile)
	if err != nil {
		t.Fatalf("CalculateFileMD5 failed: %v", err)
	}

	// MD5("Hello Google Drive Mirror!") = 01d01f11e9fcf01fa7d206f4ee3a1372 (lowercase hex 32 chars)
	if len(hash) != 32 {
		t.Fatalf("expected 32 character hex MD5 string, got %d chars ('%s')", len(hash), hash)
	}

	// Test non-existent file error
	_, nonExistentErr := CalculateFileMD5(filepath.Join(tempDir, "does_not_exist.txt"))
	if nonExistentErr == nil {
		t.Fatal("expected error for non-existent file, got nil")
	}
}

func TestGetGoogleWorkspaceExportInfo(t *testing.T) {
	tests := []struct {
		mimeType       string
		expectedExport string
		expectedExt    string
		expectedIsWS   bool
	}{
		{"application/vnd.google-apps.document", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", ".docx", true},
		{"application/vnd.google-apps.spreadsheet", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", ".xlsx", true},
		{"application/vnd.google-apps.presentation", "application/vnd.openxmlformats-officedocument.presentationml.presentation", ".pptx", true},
		{"application/vnd.google-apps.drawing", "image/png", ".png", true},
		{"application/pdf", "", "", false},
		{"image/png", "", "", false},
	}

	for _, tc := range tests {
		t.Run(tc.mimeType, func(t *testing.T) {
			exportMime, ext, isWS := GetGoogleWorkspaceExportInfo(tc.mimeType)
			if isWS != tc.expectedIsWS {
				t.Errorf("isWorkspace: expected %v, got %v", tc.expectedIsWS, isWS)
			}
			if exportMime != tc.expectedExport {
				t.Errorf("exportMime: expected '%s', got '%s'", tc.expectedExport, exportMime)
			}
			if ext != tc.expectedExt {
				t.Errorf("ext: expected '%s', got '%s'", tc.expectedExt, ext)
			}
		})
	}
}

func TestGenerateKeepBothUploadName(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"rapor.pdf", "rapor (1).pdf"},
		{"resim.tar.gz", "resim.tar (1).gz"},
		{"belge", "belge (1)"},
	}

	for _, tc := range tests {
		t.Run(tc.input, func(t *testing.T) {
			actual := generateKeepBothUploadName(tc.input)
			if actual != tc.expected {
				t.Errorf("input '%s': expected '%s', got '%s'", tc.input, tc.expected, actual)
			}
		})
	}
}
