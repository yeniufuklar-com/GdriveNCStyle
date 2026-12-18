package ncommander

import (
	"path/filepath"
	"testing"
	"time"
)

func TestMD5Cache_HitMissAndPrune(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "md5_cache.db")
	c, err := openMD5Cache(dbPath)
	if err != nil {
		t.Fatalf("openMD5Cache başarısız: %v", err)
	}
	defer func() { _ = c.Close() }()

	now := time.Now().Add(-100 * 24 * time.Hour).Truncate(time.Second)
	c.now = func() time.Time { return now }

	if err := c.Put("/a", 10, 100, "abc"); err != nil {
		t.Fatalf("Put başarısız: %v", err)
	}

	if got, ok := c.Get("/a", 10, 100); !ok || got != "abc" {
		t.Fatalf("Get(/a, 10, 100) = (%q, %v), beklenen (\"abc\", true)", got, ok)
	}
	if got, ok := c.Get("/a", 11, 100); ok || got != "" {
		t.Fatalf("boyut değişince miss bekleniyordu, gelen (%q, %v)", got, ok)
	}
	if got, ok := c.Get("/a", 10, 101); ok || got != "" {
		t.Fatalf("mtime değişince miss bekleniyordu, gelen (%q, %v)", got, ok)
	}
	if got, ok := c.Get("/b", 10, 100); ok || got != "" {
		t.Fatalf("olmayan yol için miss bekleniyordu, gelen (%q, %v)", got, ok)
	}

	if err := c.Put("/a", 20, 200, "def"); err != nil {
		t.Fatalf("Put güncelleme başarısız: %v", err)
	}
	if got, ok := c.Get("/a", 10, 100); ok || got != "" {
		t.Fatalf("eski değer kalmamalıydı, gelen (%q, %v)", got, ok)
	}
	if got, ok := c.Get("/a", 20, 200); !ok || got != "def" {
		t.Fatalf("güncel değer bekleniyordu, gelen (%q, %v)", got, ok)
	}

	now = now.Add(100 * 24 * time.Hour)
	if err := c.Put("/fresh", 30, 300, "fff"); err != nil {
		t.Fatalf("taze kayıt Put başarısız: %v", err)
	}
	if err := c.Prune(90 * 24 * time.Hour); err != nil {
		t.Fatalf("Prune başarısız: %v", err)
	}

	if got, ok := c.Get("/a", 20, 200); ok || got != "" {
		t.Fatalf("süresi dolan kayıt silinmeliydi, gelen (%q, %v)", got, ok)
	}
	if got, ok := c.Get("/fresh", 30, 300); !ok || got != "fff" {
		t.Fatalf("taze kayıt Prune sonrası kalmalıydı, gelen (%q, %v)", got, ok)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close başarısız: %v", err)
	}

	reopened, err := openMD5Cache(dbPath)
	if err != nil {
		t.Fatalf("yeniden openMD5Cache başarısız: %v", err)
	}
	defer func() { _ = reopened.Close() }()

	if got, ok := reopened.Get("/fresh", 30, 300); !ok || got != "fff" {
		t.Fatalf("yeniden açılış sonrası taze kayıt okunmalıydı, gelen (%q, %v)", got, ok)
	}

	var nilCache *md5Cache
	if got, ok := nilCache.Get("/a", 10, 100); ok || got != "" {
		t.Fatalf("nil alıcıda Get miss dönmeliydi, gelen (%q, %v)", got, ok)
	}
	if err := nilCache.Put("/a", 10, 100, "abc"); err != nil {
		t.Fatalf("nil alıcıda Put nil dönmeliydi, gelen: %v", err)
	}
	if err := nilCache.Prune(time.Hour); err != nil {
		t.Fatalf("nil alıcıda Prune nil dönmeliydi, gelen: %v", err)
	}
	if err := nilCache.Close(); err != nil {
		t.Fatalf("nil alıcıda Close nil dönmeliydi, gelen: %v", err)
	}
}
