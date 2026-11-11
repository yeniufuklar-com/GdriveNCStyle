package ncommander

import "testing"

func TestUploadChunkSize_ConcurrencyHint(t *testing.T) {
	const budget = 512 * 1024 * 1024
	const twoGB = int64(2) * 1024 * 1024 * 1024

	s := NewGDriveFileSource(nil)
	if got := s.uploadConcurrency(); got != 8 {
		t.Fatalf("default hint = %d; want 8", got)
	}
	def := s.uploadChunkSize(twoGB)

	s.SetUploadConcurrencyHint(32)
	if got := s.uploadConcurrency(); got != 32 {
		t.Fatalf("hint = %d; want 32", got)
	}
	c := s.uploadChunkSize(twoGB)
	if c*32 > budget {
		t.Errorf("chunk %d x 32 = %d exceeds budget %d", c, c*32, budget)
	}
	if def*8 > budget {
		t.Errorf("default chunk %d x 8 exceeds budget", def)
	}

	s.SetUploadConcurrencyHint(0)
	if got := s.uploadConcurrency(); got != 8 {
		t.Errorf("hint reset = %d; want 8", got)
	}
}
