package ncommander

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/fsutil"
)

// freezeClock makes every name and ID be derived from one instant, as happens
// on Windows for calls within one clock step.
func freezeClock(t *testing.T) {
	t.Helper()
	at := time.Now().UnixNano()
	t.Cleanup(fsutil.SetClockForTest(func() int64 { return at }))
}

func TestCoarseClock_JobsGetTheirOwnID(t *testing.T) {
	freezeClock(t)
	root := t.TempDir()
	qdb, err := NewQueueDB(filepath.Join(root, "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer qdb.Close()
	src := filepath.Join(root, "a.txt")
	writeTestFile(t, src, "a")

	e := NewTransferEngine(nil, nil)
	defer e.Stop()
	e.SetQueueDB(qdb)
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		id, err := e.startTransferDetails(context.Background(), OpCopy, NewLocalFileSource(), []QueueItemDetail{{Path: src, Name: "a.txt"}},
			NewLocalFileSource(), filepath.Join(root, "out"), ConflictSkip, 1, 0, nil, "", "", nil)
		if err != nil {
			t.Fatalf("job %d refused: %v", i, err)
		}
		if seen[id] || !strings.HasPrefix(id, "job_") {
			t.Fatalf("job %d: ID %q is a duplicate or has another form", i, id)
		}
		seen[id] = true
	}
}

// existsFails cannot tell whether a name is taken, which makes
// generateUniqueName fall back to a time-based name.
type existsFails struct{ *LocalFileSource }

func (existsFails) Exists(context.Context, string) (bool, error) { return false, io.ErrUnexpectedEOF }

func TestCoarseClock_FallbackNamesDiffer(t *testing.T) {
	freezeClock(t)
	e := NewTransferEngine(nil, nil)
	defer e.Stop()
	tgt := existsFails{NewLocalFileSource()}
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		name, release := e.generateUniqueName(context.Background(), tgt, t.TempDir(), "report.txt")
		release()
		if seen[name] {
			t.Fatalf("two files would be written as %q", name)
		}
		seen[name] = true
	}
}

func TestCoarseClock_RemoteProfileIDsDiffer(t *testing.T) {
	freezeClock(t)
	m := NewManager(nil, nil, nil)
	for i := 0; i < 10; i++ {
		m.RegisterRemoteProfile(config.RemoteServerProfile{Protocol: "ftp", Host: "192.0.2.1", Port: 21})
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for id := range m.remoteSources {
		if strings.HasPrefix(id, "remote_") {
			n++
		}
	}
	if n != 10 {
		t.Fatalf("%d profiles registered, want 10", n)
	}
}
