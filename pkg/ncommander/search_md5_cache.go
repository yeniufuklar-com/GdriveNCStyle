package ncommander

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

const md5CacheDefaultRetention = 90 * 24 * time.Hour

type md5Cache struct {
	db  *sql.DB
	now func() time.Time
}

func openMD5Cache(path string) (*md5Cache, error) {
	if path == "" {
		return nil, errors.New("md5 cache yolu boş olamaz")
	}

	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("md5 cache dizini oluşturulamadı: %w", err)
		}
	}

	dsn := fmt.Sprintf(
		"file:%s?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)",
		filepath.ToSlash(path),
	)

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("sqlite açılamadı: %w", err)
	}

	const createTableSQL = `
CREATE TABLE IF NOT EXISTS md5_cache (
	path TEXT PRIMARY KEY,
	size INTEGER NOT NULL,
	mtime_ns INTEGER NOT NULL,
	md5 TEXT NOT NULL,
	last_seen INTEGER NOT NULL
)`
	if _, err := db.Exec(createTableSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("md5_cache tablosu oluşturulamadı: %w", err)
	}

	c := &md5Cache{
		db:  db,
		now: time.Now,
	}
	if err := c.Prune(md5CacheDefaultRetention); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("md5_cache temizlenemedi: %w", err)
	}

	return c, nil
}

func (c *md5Cache) currentTime() time.Time {
	if c != nil && c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *md5Cache) Get(path string, size, mtimeNs int64) (string, bool) {
	if c == nil || c.db == nil {
		return "", false
	}

	var md5Sum string
	err := c.db.QueryRow(
		`SELECT md5 FROM md5_cache WHERE path = ? AND size = ? AND mtime_ns = ?`,
		path, size, mtimeNs,
	).Scan(&md5Sum)
	if err != nil {
		return "", false
	}

	_, _ = c.db.Exec(
		`UPDATE md5_cache SET last_seen = ? WHERE path = ? AND size = ? AND mtime_ns = ?`,
		c.currentTime().Unix(), path, size, mtimeNs,
	)

	return md5Sum, true
}

func (c *md5Cache) Put(path string, size, mtimeNs int64, md5 string) error {
	if c == nil || c.db == nil {
		return nil
	}

	_, err := c.db.Exec(
		`INSERT OR REPLACE INTO md5_cache(path, size, mtime_ns, md5, last_seen) VALUES (?, ?, ?, ?, ?)`,
		path, size, mtimeNs, md5, c.currentTime().Unix(),
	)
	if err != nil {
		return fmt.Errorf("md5_cache yazma hatası: %w", err)
	}
	return nil
}

func (c *md5Cache) Prune(olderThan time.Duration) error {
	if c == nil || c.db == nil {
		return nil
	}

	cutoff := c.currentTime().Add(-olderThan).Unix()
	if _, err := c.db.Exec(`DELETE FROM md5_cache WHERE last_seen < ?`, cutoff); err != nil {
		return fmt.Errorf("md5_cache budama hatası: %w", err)
	}
	return nil
}

func (c *md5Cache) Close() error {
	if c == nil || c.db == nil {
		return nil
	}
	return c.db.Close()
}
