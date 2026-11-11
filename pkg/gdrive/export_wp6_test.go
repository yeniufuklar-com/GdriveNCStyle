package gdrive

// Test hooks for the external test package (gdrive_test).

// SeedIDPoolForTest puts ids at the front of the pool (they are handed out
// next, in order).
func SeedIDPoolForTest(p *IDPool, ids ...string) {
	p.mu.Lock()
	p.ids = append(append([]string(nil), ids...), p.ids...)
	p.mu.Unlock()
}
