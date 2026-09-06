package gdrive

import (
	"testing"
)

func TestCalculateOptimalChunkSize(t *testing.T) {
	tests := []struct {
		name     string
		fileSize int64
		expected int
	}{
		{"Small File 1MB", 1 * 1024 * 1024, 0},
		{"Small File 7.9MB", 8*1024*1024 - 1, 0},
		{"Medium File 8MB", 8 * 1024 * 1024, 8 * 1024 * 1024},
		{"Medium File 50MB", 50 * 1024 * 1024, 8 * 1024 * 1024},
		{"Large File 100MB", 100 * 1024 * 1024, 16 * 1024 * 1024},
		{"Large File 500MB", 500 * 1024 * 1024, 16 * 1024 * 1024},
		{"Huge File 1GB", 1024 * 1024 * 1024, 32 * 1024 * 1024},
		{"Huge File 5GB", 5 * 1024 * 1024 * 1024, 32 * 1024 * 1024},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := CalculateOptimalChunkSize(tt.fileSize)
			if got != tt.expected {
				t.Errorf("CalculateOptimalChunkSize(%d) = %d; want %d", tt.fileSize, got, tt.expected)
			}
			// Verify that non-zero chunks are strict multiples of 256KB (Google Drive API requirement)
			if got > 0 {
				if got%(256*1024) != 0 {
					t.Errorf("chunk size %d is not a multiple of 256KB", got)
				}
			}
		})
	}
}

func TestFormatBytes(t *testing.T) {
	tests := []struct {
		bytes    int64
		expected string
	}{
		{500, "500 B"},
		{1024, "1.0 KB"},
		{10 * 1024 * 1024, "10.0 MB"},
		{1500 * 1024 * 1024, "1.5 GB"},
	}

	for _, tt := range tests {
		got := formatBytes(tt.bytes)
		if got != tt.expected {
			t.Errorf("formatBytes(%d) = '%s'; want '%s'", tt.bytes, got, tt.expected)
		}
	}
}

func TestEscapeDriveQueryLiteral(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"Normal text", "Normal Document", "Normal Document"},
		{"Single quote", "O'Reilly", "O\\'Reilly"},
		{"Multiple single quotes", "John's 'Report'", "John\\'s \\'Report\\'"},
		{"Backslash", `Folder\Subfolder`, `Folder\\Subfolder`},
		{"Backslash and single quote", `C:\Users\John's Files`, `C:\\Users\\John\'s Files`},
		{"SQL injection attempt", "foo' or '1'='1", "foo\\' or \\'1\\'=\\'1"},
		{"Empty string", "", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := EscapeDriveQueryLiteral(tt.input)
			if got != tt.expected {
				t.Errorf("EscapeDriveQueryLiteral(%q) = %q; want %q", tt.input, got, tt.expected)
			}
		})
	}
}
