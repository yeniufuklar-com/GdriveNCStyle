package gdrive_test

// WP6 review findings at the pkg/gdrive level (H1 ID-less variant, L1, L2,
// L4).

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/test/simulation"
)

// H1, ID-less path: the pool is unusable, the ID-less create commits, the
// response and the verification listing are lost. The next Ensure of that
// folder (caller holds an older complete listing) must look it up instead of
// creating a second one.
func TestWP6Review_H1_IDLessUncertainCreate_NextEnsureLooksUp(t *testing.T) {
	defer gdrive.SetVerifyRequeryDelay(10 * time.Millisecond)()
	m, srv := newBackoffMock(t)
	m.SetPresetIDsUnusable(true)
	listedAt := time.Now()
	var dropping atomic.Bool
	// 1st create (with ID) -> 400; 2nd (ID-less) committed, connection lost.
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesCreate, Mode: simulation.FaultDropAfterCommit, Skip: 1, Times: 1,
		Match: func(r *http.Request) bool { return true }})
	m.SetOnRequest(func(ep simulation.Endpoint, r *http.Request) {
		if ep == simulation.EndpointFilesCreate && m.Calls(simulation.EndpointFilesCreate) == 2 {
			dropping.Store(true)
		}
	})
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesList, Mode: simulation.FaultDropBeforeCommit,
		Match: func(r *http.Request) bool { return dropping.Load() }})
	r := gdrive.FolderResolverFor(srv)
	opts := gdrive.EnsureFolderOptions{KnownAbsentAsOf: listedAt}
	if _, _, err := r.Ensure(context.Background(), srv, "root", "P", opts); err == nil {
		t.Fatal("first ensure should fail (verification listing lost)")
	}
	dropping.Store(false)
	m.SetOnRequest(nil)
	m.ClearFaults()
	id, _, err := r.Ensure(context.Background(), srv, "root", "P", opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.FindChildren("root", "P"); len(got) != 1 || got[0].ID != id {
		t.Fatalf("folders P = %d, want 1 (got id %q)", len(got), id)
	}
}

// L1: when the single-flight leader is cancelled after its create was sent,
// a waiter that becomes the new leader looks the folder up (and/or confirms
// the leader's ID) instead of trusting its older complete listing.
func TestWP6Review_L1_WaiterAfterCancelledLeaderLooksUp(t *testing.T) {
	m, srv := newBackoffMock(t)
	r := gdrive.FolderResolverFor(srv)
	leaderCtx, cancel := context.WithCancel(context.Background())
	createSeen := make(chan struct{}, 4)
	m.SetOnRequest(func(ep simulation.Endpoint, req *http.Request) {
		if ep == simulation.EndpointFilesCreate {
			// Read the body first (the server only notices a client that
			// gave up once the body is consumed), keep it for the handler.
			b, _ := io.ReadAll(req.Body)
			req.Body = io.NopCloser(bytes.NewReader(b))
			createSeen <- struct{}{}
			select { // the client gives up; the create is still applied
			case <-req.Context().Done():
			case <-time.After(5 * time.Second):
			}
		}
	})
	opts := gdrive.EnsureFolderOptions{KnownAbsentAsOf: time.Now()}
	leaderErr := make(chan error, 1)
	go func() { _, _, err := r.Ensure(leaderCtx, srv, "root", "L", opts); leaderErr <- err }()
	<-createSeen
	waiterRes := make(chan error, 1)
	var waiterID string
	go func() {
		id, _, err := r.Ensure(context.Background(), srv, "root", "L", opts)
		waiterID = id
		waiterRes <- err
	}()
	time.Sleep(20 * time.Millisecond) // the waiter joins the in-flight call
	m.SetOnRequest(nil)
	cancel()
	if err := <-leaderErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("leader err = %v", err)
	}
	if err := <-waiterRes; err != nil {
		t.Fatal(err)
	}
	if got := m.FindChildren("root", "L"); len(got) != 1 || got[0].ID != waiterID {
		t.Fatalf("folders L = %d, want 1", len(got))
	}
}

// L2: callers waiting for a refill honour their own context.
func TestWP6Review_L2_IDPoolWaiterHonoursContext(t *testing.T) {
	m, srv := newBackoffMock(t)
	release := make(chan struct{})
	m.SetOnRequest(func(ep simulation.Endpoint, req *http.Request) {
		if ep == simulation.EndpointGenerateIDs {
			select {
			case <-release:
			case <-req.Context().Done():
			}
		}
	})
	pool := gdrive.NewIDPool(10)
	refillErr := make(chan error, 1)
	go func() { _, err := pool.Next(context.Background(), srv); refillErr <- err }()
	time.Sleep(30 * time.Millisecond) // the first caller is refilling
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := pool.Next(ctx, srv); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiter err = %v, want its own deadline", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("waiter returned after %v: it waited for the refill instead of its context", d)
	}
	close(release)
	if err := <-refillErr; err != nil {
		t.Fatal(err)
	}
	if m.Calls(simulation.EndpointGenerateIDs) != 1 {
		t.Fatalf("generateIds calls = %d, want 1", m.Calls(simulation.EndpointGenerateIDs))
	}
}

// L4: ForgetID drops the entries pointing at the ID and the entries below
// it, and nothing else.
func TestWP6Review_L4_ForgetIDReverseIndex(t *testing.T) {
	r := gdrive.NewFolderResolver()
	r.Remember("root", "A", "idA")
	r.Remember("idA", "B", "idB")
	r.Remember("root", "A-alias", "idA")
	r.Remember("root", "C", "idC")
	r.Remember("idB", "D", "idD")
	r.ForgetID("idA")
	for _, k := range [][2]string{{"root", "A"}, {"idA", "B"}, {"root", "A-alias"}} {
		if _, ok := r.Lookup(k[0], k[1], 0); ok {
			t.Fatalf("%v survived ForgetID(idA)", k)
		}
	}
	for _, k := range [][2]string{{"root", "C"}, {"idB", "D"}} {
		if _, ok := r.Lookup(k[0], k[1], 0); !ok {
			t.Fatalf("%v dropped by ForgetID(idA)", k)
		}
	}
	// Re-pointing a key moves it in the reverse index.
	r.Remember("root", "C", "idC2")
	r.ForgetID("idC")
	if id, ok := r.Lookup("root", "C", 0); !ok || id != "idC2" {
		t.Fatalf("re-pointed entry lost: %q %v", id, ok)
	}
}
