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

func TestCalculateOptimalChunkSizeWithBudget(t *testing.T) {
	tests := []struct {
		name        string
		fileSize    int64
		workerCount int
		expected    int
	}{
		// Claude K5 Test Cases:
		{"<8MB (worker 6)", 4 * 1024 * 1024, 6, 0},
		{"<8MB (worker 0)", 7*1024*1024 + 500*1024, 0, 0},
		{"32MB (worker 6)", 32 * 1024 * 1024, 6, 8 * 1024 * 1024},
		{"128MB (worker 6)", 128 * 1024 * 1024, 6, 16 * 1024 * 1024},
		{"500MB (worker 6)", 500 * 1024 * 1024, 6, 32 * 1024 * 1024},
		{"2GB (workerCount = 6)", 2 * 1024 * 1024 * 1024, 6, 64 * 1024 * 1024},
		{"2GB (workerCount = 16, 512MB budget)", 2 * 1024 * 1024 * 1024, 16, 32 * 1024 * 1024},
		{"2GB (workerCount = 32, 512MB budget)", 2 * 1024 * 1024 * 1024, 32, 16 * 1024 * 1024},

		// Additional boundary & floor checks:
		{"2GB (workerCount = 64, floor 8MB)", 2 * 1024 * 1024 * 1024, 64, 8 * 1024 * 1024},
		{"2GB (workerCount = 128, minFloor 8MB)", 2 * 1024 * 1024 * 1024, 128, 8 * 1024 * 1024},

		// Edge & boundary cases:
		{"0 byte file", 0, 6, 0},
		{"negative file size", -1024, 6, 0},
		{"workerCount 0 unconstrained", 2 * 1024 * 1024 * 1024, 0, 64 * 1024 * 1024},
		{"workerCount negative unconstrained", 2 * 1024 * 1024 * 1024, -4, 64 * 1024 * 1024},
		{"exactly 8MB boundary", 8 * 1024 * 1024, 6, 8 * 1024 * 1024},
		{"exactly 64MB boundary", 64 * 1024 * 1024, 6, 16 * 1024 * 1024},
		{"exactly 256MB boundary", 256 * 1024 * 1024, 6, 32 * 1024 * 1024},
		{"exactly 1024MB boundary", 1024 * 1024 * 1024, 6, 64 * 1024 * 1024},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := CalculateOptimalChunkSizeWithBudget(tt.fileSize, tt.workerCount)
			if got != tt.expected {
				t.Errorf("CalculateOptimalChunkSizeWithBudget(%d, %d) = %d; want %d", tt.fileSize, tt.workerCount, got, tt.expected)
			}
			if got > 0 && got%(256*1024) != 0 {
				t.Errorf("chunk size %d is not a multiple of 256KB", got)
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
