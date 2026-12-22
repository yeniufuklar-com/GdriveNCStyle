package ncommander

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"gdrive_mirror_wails/pkg/dropbox"
)

// markerSource records whether the calls of a job carry the long retry wait
// marker.
type markerSource struct {
	*LocalFileSource
	calls, unmarked *atomic.Int32
}

// Kind reports Dropbox so no local shortcut (file copy, system trash) is taken.
func (s markerSource) Kind() FileSourceKind { return SourceDropbox }

func (s markerSource) note(ctx context.Context) {
	s.calls.Add(1)
	if !dropbox.HasLongRetryWait(ctx) {
		s.unmarked.Add(1)
	}
}

func (s markerSource) Download(ctx context.Context, p string, w io.Writer, progress func(int64, int64)) error {
	s.note(ctx)
	return s.LocalFileSource.Download(ctx, p, w, progress)
}

// Delete only records: the test must not touch the system trash.
func (s markerSource) Delete(ctx context.Context, _ string) error {
	s.note(ctx)
	return nil
}

func TestJobContextsAllowLongRetryWait(t *testing.T) {
	src := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(src, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	details := []QueueItemDetail{{Path: src, Name: "a.txt"}}

	for name, op := range map[string]OperationType{"copy": OpCopy, "delete": OpDelete} {
		t.Run(name, func(t *testing.T) {
			fs := markerSource{NewLocalFileSource(), &atomic.Int32{}, &atomic.Int32{}}
			job := TransferJob{ID: "job_" + name, Op: op, SrcFs: fs, Items: []string{src}, ItemsDetail: details, WorkerCount: 1}
			if op == OpCopy {
				job.TgtFs, job.TargetDir = NewLocalFileSource(), t.TempDir()
			}
			engine := NewTransferEngine(func(string, string) {}, func(string, interface{}) {})
			_, errs, _ := engine.executeJob(job, "local", "local")
			if len(errs) > 0 {
				t.Fatalf("errors: %v", errs)
			}
			if fs.calls.Load() == 0 || fs.unmarked.Load() != 0 {
				t.Fatalf("calls = %d, unmarked = %d", fs.calls.Load(), fs.unmarked.Load())
			}
		})
	}
}
