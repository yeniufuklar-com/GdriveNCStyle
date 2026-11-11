package ncommander

// WP6 (docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md, K2/F3): no
// duplicate Drive items from retries after an uncertain failure, and one
// folder when the upload tab and NCommander create the same target path at
// the same time (shared per-account gdrive.FolderResolver).

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/test/simulation"
	"gdrive_mirror_wails/test/simulation/testutil"
)

// Folder (CreateDirectory), file (Upload) and server-side copy: the server
// commits the create, then the response is lost (500 or dropped connection).
// Exactly one object must exist afterwards, and the call succeeds.
func TestDrive_CreateThenDropConnection_NoDuplicates(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []simulation.FaultMode{simulation.FaultAfterCommit, simulation.FaultDropAfterCommit} {
		t.Run("folder_"+mode.String(), func(t *testing.T) {
			g, m := newMockDriveSource(t, true)
			m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesCreate, Status: 500, Mode: mode, Times: 1})
			if err := g.CreateDirectory(ctx, "/A/B"); err != nil {
				t.Fatal(err)
			}
			a := m.FindChildren("root", "A")
			if len(a) != 1 {
				t.Fatalf("folders A = %d, want 1", len(a))
			}
			if n := len(m.FindChildren(a[0].ID, "B")); n != 1 {
				t.Fatalf("folders B = %d, want 1", n)
			}
			if d := m.DuplicateNames(); len(d) != 0 {
				t.Fatalf("duplicates: %v", d)
			}
		})
		t.Run("file_"+mode.String(), func(t *testing.T) {
			g, m := newMockDriveSource(t, true)
			m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Status: 500, Mode: mode, Times: 1})
			content := "file-content-123"
			if err := g.Upload(ctx, strings.NewReader(content), "/f.txt", int64(len(content)), nil, nil); err != nil {
				t.Fatal(err)
			}
			files := m.FindChildren("root", "f.txt")
			if len(files) != 1 || string(files[0].Content) != content {
				t.Fatalf("files = %d, want 1 with the content", len(files))
			}
		})
		t.Run("copy_"+mode.String(), func(t *testing.T) {
			g, m := newMockDriveSource(t, true)
			m.AddFile(&simulation.MockFile{ID: "src1", Name: "s.txt", Parents: []string{"root"}, Content: []byte("copy me"), MimeType: "text/plain"})
			m.AddFolder("root", "dst")
			m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesCopy, Status: 500, Mode: mode, Times: 1})
			if _, err := g.ServerSideCopy(ctx, "/s.txt", "/dst", ""); err != nil {
				t.Fatal(err)
			}
			dst := m.FindChildren("root", "dst")[0]
			if n := len(m.FindChildren(dst.ID, "s.txt")); n != 1 {
				t.Fatalf("copies = %d, want 1", n)
			}
		})
	}
}

// The upload tab (UploadEngine) and an NCommander TransferEngine job write
// into the same target path at the same time (8 goroutines in total): one
// folder per path level, no duplicates.
func TestCrossEngine_SameTargetPath_ExactlyOneFolder(t *testing.T) {
	for round := 0; round < 3; round++ {
		t.Run(fmt.Sprintf("round%d", round), func(t *testing.T) {
			tree := buildLocalTree(t, t.TempDir(), "job", 16, 1, 1) // job/d000/<16 files>
			g, m := newMockDriveSource(t, true)
			m.SetLatency(simulation.EndpointFilesList, 15*time.Millisecond)
			m.SetLatency(simulation.EndpointFilesCreate, 15*time.Millisecond)
			// A second service of the same account (the upload tab's).
			srv2, err := m.DriveServiceWithBackoff(context.Background(), nil)
			if err != nil {
				t.Fatal(err)
			}
			ue := gdrive.NewUploadEngine(srv2, nil, nil)

			start := make(chan struct{})
			var wg sync.WaitGroup
			ueIDs := make([]string, 4)
			for i := 0; i < 4; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					<-start
					ueIDs[i] = ue.EnsureDriveFolder("root", "job/d000")
				}(i)
			}
			var res engineRunResult
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				res = runEngineCopy(t, OpCopy, NewLocalFileSource(), []string{tree.Root}, g, "/", ConflictOverwrite, 4, 30*time.Second, nil)
			}()
			close(start)
			wg.Wait()

			if len(res.Finish.Errors) > 0 {
				t.Fatalf("job errors: %v", res.Finish.Errors)
			}
			job := m.FindChildren("root", "job")
			if len(job) != 1 {
				t.Fatalf("folders 'job' = %d, want 1", len(job))
			}
			d := m.FindChildren(job[0].ID, "d000")
			if len(d) != 1 {
				t.Fatalf("folders 'd000' = %d, want 1", len(d))
			}
			for _, id := range ueIDs {
				if id != d[0].ID {
					t.Fatalf("upload engine resolved %q, want %q", id, d[0].ID)
				}
			}
			if dups := m.DuplicateNames(); len(dups) != 0 {
				t.Fatalf("duplicates: %v", dups)
			}
			if got := len(m.Children(d[0].ID)); got != tree.Files {
				t.Fatalf("files in d000 = %d, want %d", got, tree.Files)
			}
		})
	}
}

// NCommander's root index is authoritative (it listed My Drive), then the
// upload tab creates a folder there. NCommander must find it through the
// shared resolver instead of creating a second one blindly (was
// TestChar_UploadAndNCCreateDuplicateFolders/stale_authoritative_index_sequential).
func TestCrossEngine_StaleAuthoritativeIndex_UsesResolver(t *testing.T) {
	ctx := context.Background()
	g, m := newMockDriveSource(t, false)
	if _, err := g.List(ctx, "/"); err != nil {
		t.Fatal(err)
	}
	ue := gdrive.NewUploadEngine(g.Service(), nil, nil)
	id := ue.EnsureDriveFolder("root", "Shared")
	if id == "" {
		t.Fatal("upload engine could not create folder")
	}
	m.ResetCounters()
	got, err := g.EnsureDirectory(ctx, "/Shared")
	if err != nil {
		t.Fatal(err)
	}
	if got != id || len(m.FindChildren("root", "Shared")) != 1 {
		t.Fatalf("NC resolved %q (upload tab: %q), folders=%d", got, id, len(m.FindChildren("root", "Shared")))
	}
	if n := m.Calls(); n != 0 {
		t.Fatalf("NC sent %d requests, want 0 (resolver hit)", n)
	}

	// A resolver entry OLDER than NCommander's complete listing is not
	// trusted: the listing (which did not contain it) is newer.
	r := gdrive.FolderResolverFor(g.Service())
	r.Remember("root", "Ghost", "ghost-id-trashed-meanwhile")
	time.Sleep(5 * time.Millisecond)
	g.InvalidateFolderCache("/")
	if _, err := g.List(ctx, "/"); err != nil {
		t.Fatal(err)
	}
	gid, err := g.EnsureDirectory(ctx, "/Ghost")
	if err != nil {
		t.Fatal(err)
	}
	if gid == "ghost-id-trashed-meanwhile" || len(m.FindChildren("root", "Ghost")) != 1 {
		t.Fatalf("stale resolver entry used: %q", gid)
	}
}

// WP7 + WP6: a folder NCommander adopted (created by the upload tab, or found
// by name after an uncertain create) is never treated as created by the job,
// so the orphan cleanup of a failed job does not trash it. Folders the job
// really created are still cleaned up.
func TestWP6_OrphanCleanup_NeverRemovesAdoptedFolder(t *testing.T) {
	t.Run("created_by_upload_tab", func(t *testing.T) {
		tree := buildLocalTree(t, t.TempDir(), "job", 6, 2, 1)
		g, m := newMockDriveSource(t, false)
		if _, err := g.List(context.Background(), "/"); err != nil {
			t.Fatal(err)
		}
		ue := gdrive.NewUploadEngine(g.Service(), nil, nil)
		jobID := ue.EnsureDriveFolder("root", "job") // empty, made by the upload tab
		if jobID == "" {
			t.Fatal("upload engine failed")
		}
		m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: testutil.ReasonStorageQuotaExceeded})
		run := runHaltJob(t, NewLocalFileSource(), []string{tree.Root}, g, "/", 2, 20*time.Second)
		assertHalt(t, run, "storage_full", "nc_halt_storage_full")
		if f, ok := m.GetFile(jobID); !ok || f.Trashed {
			t.Fatalf("adopted folder 'job' (upload tab's) was removed (ok=%v)", ok)
		}
		// The job's own sub-folders were cleaned up (trash).
		for _, c := range m.Children(jobID) {
			if c.IsFolder() {
				t.Fatalf("job-created empty folder %q left behind", c.Name)
			}
		}
	})
	t.Run("found_by_name_after_outcome_unknown", func(t *testing.T) {
		defer gdrive.SetVerifyRequeryDelay(10 * time.Millisecond)()
		tree := buildLocalTree(t, t.TempDir(), "job", 4, 1, 1)
		g, m := newMockDriveSource(t, true)
		m.SetPresetIDsUnusable(true) // ID-less path (b)
		// The ID-less create of "job" commits but its response is lost.
		m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesCreate, Status: 500, Mode: simulation.FaultAfterCommit, Skip: 1, Times: 1,
			Match: func(r *http.Request) bool { return r.Method == http.MethodPost }})
		m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointUploadCreate, Reason: testutil.ReasonStorageQuotaExceeded})
		run := runHaltJob(t, NewLocalFileSource(), []string{tree.Root}, g, "/", 1, 20*time.Second)
		assertHalt(t, run, "storage_full", "nc_halt_storage_full")
		job := m.FindChildren("root", "job")
		if len(job) != 1 {
			t.Fatalf("folders 'job' = %d, want 1 (adopted, not trashed)", len(job))
		}
	})
}

// A pre-existing duplicate in the target makes the verification path refuse
// to pick one: NCommander's ensure fails with ErrAmbiguous (no silent choice).
func TestWP6_NC_AmbiguousAfterOutcomeUnknown(t *testing.T) {
	defer gdrive.SetVerifyRequeryDelay(10 * time.Millisecond)()
	ctx := context.Background()
	g, m := newMockDriveSource(t, true)
	if _, err := g.List(ctx, "/"); err != nil { // authoritative root: no lookup before create
		t.Fatal(err)
	}
	m.AddFolder("root", "Dup") // appear after the listing (another client)
	m.AddFolder("root", "Dup")
	m.SetPresetIDsUnusable(true)
	m.InjectFault(simulation.Fault{Endpoint: simulation.EndpointFilesCreate, Status: 500, Mode: simulation.FaultAfterCommit, Skip: 1, Times: 1})
	_, err := g.EnsureDirectory(ctx, "/Dup")
	if !errors.Is(err, ErrAmbiguous) || !errors.Is(err, gdrive.ErrAmbiguousTarget) {
		t.Fatalf("want ErrAmbiguous, got %v", err)
	}
}
