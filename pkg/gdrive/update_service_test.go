package gdrive

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

// fakeDrive is a local (127.0.0.1) Drive API stand-in. Every request is
// counted; when block is set, requests are held until release() is called or
// the request context is cancelled, which keeps an engine "running".
type fakeDrive struct {
	srv      *httptest.Server
	hits     atomic.Int32
	block    bool
	release  chan struct{}
	once     sync.Once
	firstHit chan struct{}
	hitOnce  sync.Once
}

func newFakeDrive(t *testing.T, block bool) *fakeDrive {
	t.Helper()
	fd := &fakeDrive{block: block, release: make(chan struct{}), firstHit: make(chan struct{})}
	fd.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fd.hits.Add(1)
		fd.hitOnce.Do(func() { close(fd.firstHit) })
		if fd.block {
			select {
			case <-fd.release:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"files":[]}`))
	}))
	t.Cleanup(func() {
		fd.unblock()
		fd.srv.Close()
	})
	return fd
}

func (fd *fakeDrive) unblock() { fd.once.Do(func() { close(fd.release) }) }

func (fd *fakeDrive) service(t *testing.T) *drive.Service {
	t.Helper()
	s, err := drive.NewService(context.Background(),
		option.WithHTTPClient(fd.srv.Client()),
		option.WithEndpoint(fd.srv.URL+"/"),
	)
	if err != nil {
		t.Fatalf("drive.NewService: %v", err)
	}
	return s
}

func (fd *fakeDrive) waitFirstHit(t *testing.T) {
	t.Helper()
	select {
	case <-fd.firstHit:
	case <-time.After(5 * time.Second):
		t.Fatalf("fake drive server never received a request")
	}
}

func waitNotRunning(t *testing.T, isRunning func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for isRunning() {
		if time.Now().After(deadline) {
			t.Fatalf("engine did not stop in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func downloadTask(dir string) []DownloadTask {
	return []DownloadTask{{FileID: "f1", FileName: "a.bin", LocalPath: filepath.Join(dir, "a.bin"), DriveSize: 1}}
}

func uploadTask(t *testing.T) []UploadTask {
	t.Helper()
	p := filepath.Join(t.TempDir(), "u.bin")
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return []UploadTask{{LocalPath: p, FileName: "u.bin", LocalSize: 1, LocalMtime: time.Now()}}
}

func TestSyncEngine_UpdateService_IdleSwitchesService(t *testing.T) {
	a := newFakeDrive(t, false)
	b := newFakeDrive(t, false)
	eng := NewSyncEngine(a.service(t), nil, nil)

	if err := eng.UpdateService(b.service(t)); err != nil {
		t.Fatalf("UpdateService on idle engine returned error: %v", err)
	}
	eng.StartDownloadExplicitTasks(context.Background(), downloadTask(t.TempDir()), t.TempDir(), 1, 0)
	b.waitFirstHit(t)
	waitNotRunning(t, eng.IsRunning)

	if a.hits.Load() != 0 {
		t.Errorf("old service received %d requests after UpdateService", a.hits.Load())
	}
}

func TestSyncEngine_UpdateService_RejectedWhileRunning(t *testing.T) {
	a := newFakeDrive(t, true)
	b := newFakeDrive(t, false)
	eng := NewSyncEngine(a.service(t), nil, nil)

	eng.StartDownloadExplicitTasks(context.Background(), downloadTask(t.TempDir()), t.TempDir(), 1, 0)
	a.waitFirstHit(t)
	if !eng.IsRunning() {
		t.Fatalf("engine expected to be running")
	}

	if err := eng.UpdateService(b.service(t)); err == nil {
		t.Errorf("UpdateService while running must return an error")
	}
	if got := eng.service(); got == nil || got.BasePath != a.srv.URL+"/" {
		t.Errorf("service changed while running: %+v", got)
	}

	eng.Stop()
	a.unblock()
	waitNotRunning(t, eng.IsRunning)
	if b.hits.Load() != 0 {
		t.Errorf("rejected service received %d requests", b.hits.Load())
	}
}

func TestSyncEngine_UpdateService_NilRejected(t *testing.T) {
	a := newFakeDrive(t, false)
	eng := NewSyncEngine(a.service(t), nil, nil)
	if err := eng.UpdateService(nil); err == nil {
		t.Errorf("UpdateService(nil) must return an error")
	}
	if eng.service() == nil {
		t.Errorf("service must not be cleared by a rejected UpdateService(nil)")
	}
}

func TestUploadEngine_UpdateService_IdleSwitchesService(t *testing.T) {
	a := newFakeDrive(t, false)
	b := newFakeDrive(t, false)
	eng := NewUploadEngine(a.service(t), nil, nil)

	if err := eng.UpdateService(b.service(t)); err != nil {
		t.Fatalf("UpdateService on idle engine returned error: %v", err)
	}
	eng.StartUploadExplicitTasks(context.Background(), uploadTask(t), "root", "smart_skip", 1, 0)
	b.waitFirstHit(t)
	waitNotRunning(t, eng.IsRunning)

	if a.hits.Load() != 0 {
		t.Errorf("old service received %d requests after UpdateService", a.hits.Load())
	}
}

func TestUploadEngine_UpdateService_RejectedWhileRunning(t *testing.T) {
	a := newFakeDrive(t, true)
	b := newFakeDrive(t, false)
	eng := NewUploadEngine(a.service(t), nil, nil)

	eng.StartUploadExplicitTasks(context.Background(), uploadTask(t), "root", "smart_skip", 1, 0)
	a.waitFirstHit(t)
	if !eng.IsRunning() {
		t.Fatalf("engine expected to be running")
	}

	if err := eng.UpdateService(b.service(t)); err == nil {
		t.Errorf("UpdateService while running must return an error")
	}
	if got := eng.service(); got == nil || got.BasePath != a.srv.URL+"/" {
		t.Errorf("service changed while running: %+v", got)
	}

	eng.Stop()
	a.unblock()
	waitNotRunning(t, eng.IsRunning)
	if b.hits.Load() != 0 {
		t.Errorf("rejected service received %d requests", b.hits.Load())
	}
}

func TestUploadEngine_UpdateService_NilRejected(t *testing.T) {
	a := newFakeDrive(t, false)
	eng := NewUploadEngine(a.service(t), nil, nil)
	if err := eng.UpdateService(nil); err == nil {
		t.Errorf("UpdateService(nil) must return an error")
	}
	if eng.service() == nil {
		t.Errorf("service must not be cleared by a rejected UpdateService(nil)")
	}
}

// Run with -race: UpdateService hammering from another goroutine while the
// engines start and their workers use the service must not be a data race.
func TestEngines_UpdateService_ConcurrentWithRun_NoRace(t *testing.T) {
	a := newFakeDrive(t, false)
	b := newFakeDrive(t, false)
	sa, sb := a.service(t), b.service(t)
	se := NewSyncEngine(sa, nil, nil)
	ue := NewUploadEngine(sa, nil, nil)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		i := 0
		for {
			select {
			case <-stop:
				return
			default:
			}
			s := sa
			if i%2 == 0 {
				s = sb
			}
			_ = se.UpdateService(s)
			_ = ue.UpdateService(s)
			i++
			time.Sleep(time.Millisecond)
		}
	}()

	for i := 0; i < 5; i++ {
		se.StartDownloadExplicitTasks(context.Background(), downloadTask(t.TempDir()), t.TempDir(), 2, 0)
		ue.StartUploadExplicitTasks(context.Background(), uploadTask(t), "root", "smart_skip", 2, 0)
		waitNotRunning(t, se.IsRunning)
		waitNotRunning(t, ue.IsRunning)
	}
	close(stop)
	wg.Wait()
}
