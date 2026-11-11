package ncommander

// WP6 review findings (H1, H2, M1, M2 at the NCommander / upload tab level).
// Each test reproduces the reviewer's scenario on the mock Drive.

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/test/simulation"
)

// dropAllWhile drops every request (before it is processed) while on is
// true. The first files.create is committed and its connection dropped.
func dropFirstCreateThenAll(m *simulation.MockDriveServer) *atomic.Bool {
	var dropping atomic.Bool
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesCreate, Mode: simulation.FaultDropAfterCommit, Times: 1,
		Match: func(r *http.Request) bool {
			dropping.Store(true) // everything after this create is dropped
			return true
		}})
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointAny, Mode: simulation.FaultDropBeforeCommit,
		Match: func(r *http.Request) bool { return dropping.Load() }})
	return &dropping
}

// H1: the folder create committed but every confirmation failed (connection
// flap); the next ensure of the same folder (parent index authoritative, so
// no lookup) must not create a second folder under a fresh ID.
func TestWP6Review_H1_RetryAfterUnconfirmedFolderCreate_NoDuplicate(t *testing.T) {
	ctx := context.Background()
	g, m := newMockDriveSource(t, true)
	if _, err := g.List(ctx, "/"); err != nil { // authoritative root
		t.Fatal(err)
	}
	dropping := dropFirstCreateThenAll(m)
	if _, err := g.EnsureDirectory(ctx, "/A"); err == nil {
		t.Fatal("first ensure should fail (all confirmations dropped)")
	}
	dropping.Store(false)
	m.ClearFaults()
	id, err := g.EnsureDirectory(ctx, "/A")
	if err != nil {
		t.Fatal(err)
	}
	got := m.FindChildren("root", "A")
	if len(got) != 1 || got[0].ID != id {
		t.Fatalf("folders A = %d (ensure returned %q), want exactly 1", len(got), id)
	}
}

// H1 for a file of an NCommander job: the upload committed, its response and
// every confirmation were lost; the retried upload of the same file must
// confirm the first one (409 on the same ID) instead of adding a second file.
func TestWP6Review_H1_RetryAfterUnconfirmedUpload_NoDuplicate(t *testing.T) {
	ctx := context.Background()
	g, m := newMockDriveSource(t, true)
	if _, err := g.List(ctx, "/"); err != nil {
		t.Fatal(err)
	}
	var dropping atomic.Bool
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Mode: simulation.FaultDropAfterCommit, Times: 1,
		Match: func(r *http.Request) bool { dropping.Store(true); return true }})
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointAny, Mode: simulation.FaultDropBeforeCommit,
		Match: func(r *http.Request) bool { return dropping.Load() }})
	content := "same-content"
	if err := g.Upload(ctx, strings.NewReader(content), "/f.txt", int64(len(content)), nil, nil); err == nil {
		t.Fatal("first upload should fail")
	}
	dropping.Store(false)
	m.ClearFaults()
	if err := g.Upload(ctx, strings.NewReader(content), "/f.txt", int64(len(content)), nil, nil); err != nil {
		t.Fatal(err)
	}
	if n := len(m.FindChildren("root", "f.txt")); n != 1 {
		t.Fatalf("files = %d, want 1", n)
	}
}

// H2: NCommander lists the parent; while that listing is in flight the
// upload tab creates folder X. The listing (computed before X existed)
// arrives after it, and NCommander then ensures X: it must find X through
// the resolver (its index is complete only as of BEFORE the listing).
func TestWP6Review_H2_CreateDuringListing_OneFolder(t *testing.T) {
	ctx := context.Background()
	g, m := newMockDriveSource(t, false)
	ue := gdrive.NewUploadEngine(g.Service(), nil, nil)
	inListing := make(chan struct{})
	release := make(chan struct{})
	var first atomic.Bool
	m.SetBeforeRespond(func(ep simulation.Endpoint, r *http.Request) {
		q := r.URL.Query().Get("q")
		if ep != simulation.EndpointFilesList || strings.Contains(q, "name =") || !strings.Contains(q, "'root' in parents") {
			return
		}
		if !first.CompareAndSwap(false, true) {
			return // only the first (NCommander's) listing is delayed
		}
		close(inListing)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	listDone := make(chan error, 1)
	go func() { _, err := g.List(ctx, "/"); listDone <- err }()
	<-inListing
	ueID := ue.EnsureDriveFolder("root", "X")
	close(release)
	if err := <-listDone; err != nil || ueID == "" {
		t.Fatalf("list err=%v ueID=%q", err, ueID)
	}
	m.SetBeforeRespond(nil)
	id, err := g.EnsureDirectory(ctx, "/X")
	if err != nil {
		t.Fatal(err)
	}
	if n := len(m.FindChildren("root", "X")); n != 1 || id != ueID {
		t.Fatalf("folders X = %d, NC id %q, upload tab id %q; want 1 shared folder", n, id, ueID)
	}
}

// M1: a folder an NCommander job created and the upload tab then received
// through the shared resolver is never trashed by the job's orphan cleanup.
func TestWP6Review_M1_CleanupSkipsFolderHandedToOtherEngine(t *testing.T) {
	ctx := context.Background()
	g, m := newMockDriveSource(t, false)
	created, err := g.CreateDirectoryTracked(ctx, "/job")
	if err != nil || len(created) != 1 {
		t.Fatalf("created=%v err=%v", created, err)
	}
	ue := gdrive.NewUploadEngine(g.Service(), nil, nil)
	if id := ue.EnsureDriveFolder("root", "job"); id != created[0].ID {
		t.Fatalf("upload tab got %q, want %q", id, created[0].ID)
	}
	err = g.RemoveCreatedEmptyDirectory(ctx, created[0])
	if !errors.Is(err, ErrDirNotEmpty) {
		t.Fatalf("want ErrDirNotEmpty (kept), got %v", err)
	}
	if f, ok := m.GetFile(created[0].ID); !ok || f.Trashed {
		t.Fatal("folder used by the upload tab was trashed")
	}

	// Control: a folder only this job knows is still cleaned up.
	own, err := g.CreateDirectoryTracked(ctx, "/own")
	if err != nil || len(own) != 1 {
		t.Fatal(err)
	}
	if err := g.RemoveCreatedEmptyDirectory(ctx, own[0]); err != nil {
		t.Fatalf("own empty folder: %v", err)
	}
}

// M1: an ensure running while a folder is renamed/trashed may re-cache its
// ID between the "before" invalidation and the mutation; the resolver entry
// is dropped again after the mutation.
func TestWP6Review_M1_ForgetIDAfterMutation(t *testing.T) {
	ctx := context.Background()
	g, m := newMockDriveSource(t, false)
	id, err := g.EnsureDirectory(ctx, "/R")
	if err != nil {
		t.Fatal(err)
	}
	r := gdrive.FolderResolverFor(g.Service())
	m.SetOnRequest(func(ep simulation.Endpoint, req *http.Request) {
		if ep == simulation.EndpointFilesUpdate {
			r.Remember("root", "R", id) // concurrent re-cache during the update
		}
	})
	if err := g.Rename(ctx, "/R", "R2"); err != nil {
		t.Fatal(err)
	}
	m.SetOnRequest(nil)
	if got, ok := r.Lookup("root", "R", 0); ok {
		t.Fatalf("stale resolver entry %q survived the rename", got)
	}
}

// M2: upload tab, keep_both. The renamed target "a (1).txt" already exists
// with the same size but other content; the ID-less create is answered 500
// without being applied. The old file must not be adopted: the new content is
// uploaded (verification compares the local MD5).
func TestWP6Review_M2_UploadTabNeverAdoptsDifferentContent(t *testing.T) {
	defer gdrive.SetVerifyRequeryDelay(10 * time.Millisecond)()
	m := simulation.NewMockDriveServer(nil)
	t.Cleanup(m.Close)
	srv, err := m.DriveServiceWithBackoff(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	m.AddFile(&simulation.MockFile{ID: "old_a", Name: "a.txt", Parents: []string{"root"}, Content: []byte("AAAAAAAA")})
	m.AddFile(&simulation.MockFile{ID: "old_a1", Name: "a (1).txt", Parents: []string{"root"}, Content: []byte("BBBBBBBB")})
	m.SetPresetIDsUnusable(true)
	// 1st upload POST (with ID) -> 400; 2nd (ID-less) -> 500, not applied.
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Status: 500, Mode: simulation.FaultRespond, Skip: 1, Times: 1})

	dir := t.TempDir()
	p := filepath.Join(dir, "a.txt")
	newContent := []byte("NEWNEWNE") // same size as both existing files
	if err := os.WriteFile(p, newContent, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{}, 1)
	ue := gdrive.NewUploadEngine(srv, nil, func(ev string, _ interface{}) {
		if ev == "upload:finished" {
			select {
			case done <- struct{}{}:
			default:
			}
		}
	})
	ue.StartUploadExplicitTasks(context.Background(), []gdrive.UploadTask{{LocalPath: p, FileName: "a.txt", LocalSize: int64(len(newContent)), LocalMtime: time.Now()}}, "root", "keep_both", 1, 0)
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("upload did not finish")
	}
	sum := md5.Sum(newContent)
	want := hex.EncodeToString(sum[:])
	found := false
	for _, f := range m.FindChildren("root", "a (1).txt") {
		if f.Md5Checksum == want {
			found = true
		}
	}
	if !found {
		t.Fatal("the new content was never uploaded (an older same-size file was adopted)")
	}
	if f, _ := m.GetFile("old_a1"); string(f.Content) != "BBBBBBBB" {
		t.Fatal("old file changed")
	}
}
