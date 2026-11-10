package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigFromPath_ConcurrentWorkersClamp(t *testing.T) {
	cases := []struct{ in, want int }{
		{20, 20}, {40, 32}, {0, 6}, {-3, 6}, {1, 1}, {32, 32}, {33, 32},
	}
	for _, c := range cases {
		p := filepath.Join(t.TempDir(), "config.json")
		data, _ := json.Marshal(map[string]int{"concurrent_workers": c.in})
		if err := os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfigFromPath(p)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.ConcurrentWorkers != c.want {
			t.Errorf("workers %d -> %d; want %d", c.in, cfg.ConcurrentWorkers, c.want)
		}
	}
}
