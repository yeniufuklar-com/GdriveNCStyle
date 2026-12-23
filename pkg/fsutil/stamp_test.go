package fsutil

import (
	"sync"
	"testing"
	"time"
)

// The Windows clock advances in steps: many calls read the same time.
func TestUniqueStampsWithAFrozenClock(t *testing.T) {
	frozen := time.Now().Add(time.Minute).UnixNano()
	defer SetClockForTest(func() int64 { return frozen })()

	for name, stamp := range map[string]func() int64{"nano": UniqueNano, "milli": UniqueMilli} {
		const workers, each = 8, 1000
		var mu sync.Mutex
		var wg sync.WaitGroup
		seen := make(map[int64]bool)
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				prev := int64(0)
				for i := 0; i < each; i++ {
					v := stamp()
					if v <= prev {
						t.Errorf("%s: %d after %d", name, v, prev)
					}
					prev = v
					mu.Lock()
					seen[v] = true
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if len(seen) != workers*each {
			t.Errorf("%s: %d different values, want %d", name, len(seen), workers*each)
		}
	}
	if v := UniqueNano(); v < frozen || v > frozen+int64(time.Millisecond) {
		t.Errorf("stamp %d is not near the clock %d", v, frozen)
	}
}
