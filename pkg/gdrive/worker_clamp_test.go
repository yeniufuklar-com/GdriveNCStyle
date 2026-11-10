package gdrive

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestClampWorkerCount(t *testing.T) {
	cases := []struct{ in, want int }{
		{20, 20}, {40, 32}, {0, 6}, {-3, 6}, {1, 1}, {32, 32}, {33, 32},
	}
	for _, c := range cases {
		if got := clampWorkerCount(c.in); got != c.want {
			t.Errorf("clampWorkerCount(%d) = %d; want %d", c.in, got, c.want)
		}
	}
}

// StartDownloadExplicitTasks, boş görev listesiyle çağrıldığında başlangıç
// logunda kullanılan efektif işçi sayısını yazar; sınırı davranışsal olarak gözlemleriz.
func TestSyncStartDownloadExplicitTasks_WorkerClamp(t *testing.T) {
	cases := []struct{ in, want int }{{20, 20}, {40, 32}, {0, 6}, {-3, 6}}
	for _, c := range cases {
		var mu sync.Mutex
		var logs []string
		done := make(chan struct{}, 1)
		eng := NewSyncEngine(nil,
			func(_, msg string) { mu.Lock(); logs = append(logs, msg); mu.Unlock() },
			func(ev string, _ interface{}) {
				if ev == "sync:finished" {
					done <- struct{}{}
				}
			})
		eng.StartDownloadExplicitTasks(context.Background(), nil, t.TempDir(), c.in, 0)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("workers=%d: timeout", c.in)
		}
		want := fmt.Sprintf("Paralel Worker: %d,", c.want)
		found := false
		mu.Lock()
		for _, l := range logs {
			if strings.Contains(l, want) {
				found = true
			}
		}
		mu.Unlock()
		if !found {
			t.Errorf("workers=%d: log %q not found in %v", c.in, want, logs)
		}
	}
}
