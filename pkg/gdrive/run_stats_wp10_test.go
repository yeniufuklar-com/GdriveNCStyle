package gdrive_test

// WP10: upload / download runs log a Drive request summary when they end.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/test/simulation"
)

type logCollector struct {
	mu    sync.Mutex
	lines []string
}

func (c *logCollector) log(level, msg string) {
	c.mu.Lock()
	c.lines = append(c.lines, level+"|"+msg)
	c.mu.Unlock()
}

func (c *logCollector) summaries() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, l := range c.lines {
		if strings.HasPrefix(l, "INFO|") && strings.Contains(l, "Drive istekleri:") {
			out = append(out, l)
		}
	}
	return out
}

func TestUploadEngine_LogsRunSummary(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "up")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%d.txt", i)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := simulation.NewMockDriveServer(nil)
	t.Cleanup(m.Close)
	srv, err := m.DriveServiceWithBackoff(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var lc logCollector
	emit, ch := finishCatcher(t, "upload:finished")
	ue := gdrive.NewUploadEngine(srv, lc.log, emit)
	ue.StartUpload(context.Background(), []string{dir}, "root", nil, "always_overwrite", 2, 0)
	waitFinish(t, ch, 30*time.Second, ue.Stop)
	got := lc.summaries()
	if len(got) != 1 || !strings.Contains(got[0], "Yükleme") || strings.Contains(got[0], "Drive istekleri: 0 ") {
		t.Fatalf("upload summary = %v", got)
	}
	t.Logf("sample: %s", got[0])
}

func TestSyncEngine_LogsRunSummary(t *testing.T) {
	m := simulation.NewMockDriveServer(nil)
	t.Cleanup(m.Close)
	for i := 0; i < 3; i++ {
		m.AddFile(&simulation.MockFile{ID: fmt.Sprintf("dl%d", i), Name: fmt.Sprintf("d%d.txt", i), MimeType: "text/plain",
			Parents: []string{"root"}, Content: []byte("payload")})
	}
	srv, err := m.DriveServiceWithBackoff(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var lc logCollector
	emit, ch := finishCatcher(t, "sync:finished")
	se := gdrive.NewSyncEngine(srv, lc.log, emit)
	se.StartSync(context.Background(), []gdrive.FolderTarget{{ID: "root"}}, t.TempDir(), 2, 0)
	waitFinish(t, ch, 30*time.Second, se.Stop)
	got := lc.summaries()
	if len(got) != 1 || !strings.Contains(got[0], "İndirme") || strings.Contains(got[0], "Drive istekleri: 0 ") {
		t.Fatalf("download summary = %v", got)
	}
	t.Logf("sample: %s", got[0])
}
