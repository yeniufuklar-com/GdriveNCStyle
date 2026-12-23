package fsutil

import (
	"sync/atomic"
	"time"
)

var (
	clockNano  atomic.Pointer[func() int64] // test seam; nil means the system clock
	lastNano   atomic.Int64
	lastMillis atomic.Int64
)

func nowNano() int64 {
	if f := clockNano.Load(); f != nil {
		return (*f)()
	}
	return time.Now().UnixNano()
}

// SetClockForTest replaces the clock behind UniqueNano and UniqueMilli until
// the returned function is called.
func SetClockForTest(now func() int64) (restore func()) {
	clockNano.Store(&now)
	return func() { clockNano.Store(nil) }
}

// UniqueNano returns the current Unix time in nanoseconds, moved forward where
// needed so that no two calls in this process return the same value. Names and
// IDs must use it instead of time.Now().UnixNano(): the Windows clock advances
// in steps, and every call within one step reads the same time.
func UniqueNano() int64 { return nextStamp(&lastNano, nowNano()) }

// UniqueMilli is UniqueNano in milliseconds.
func UniqueMilli() int64 { return nextStamp(&lastMillis, nowNano()/int64(time.Millisecond)) }

func nextStamp(last *atomic.Int64, now int64) int64 {
	for {
		prev := last.Load()
		next := max(now, prev+1)
		if last.CompareAndSwap(prev, next) {
			return next
		}
	}
}
