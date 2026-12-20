package ncommander

import (
	"path/filepath"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/cloudrelay"
)

func TestQueueDB_RelayReconciliationAndLocalWorkerIsolation(t *testing.T) {
	db, err := NewQueueDB(filepath.Join(t.TempDir(), "queue.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Insert a normal local job
	if err := db.EnqueueJob(TransferJobRecord{
		ID: "local-1", OpType: "copy", SrcKind: "local", TgtKind: "gdrive",
		ItemsJSON: `[]`, TargetDir: "/dst", ConflictPolicy: "smart_skip", Status: JobStatusPending,
	}); err != nil {
		t.Fatal(err)
	}

	// Mirror a cloud-relay job in PENDING state
	ra := time.Now().UTC().Add(time.Hour)
	err = db.UpsertRemoteRelayJob(cloudrelay.RelayJobInfo{
		ID: "rjob-42", ClientID: "pc-office", ClientName: "Office",
		OpType: "move", TargetDir: "backups", ConflictPolicy: "smart_skip",
		Status: JobStatusPending, Priority: 5, ResumeAfter: &ra,
		TotalItems: 10, CompletedItems: 3, TotalBytes: 1000, TransferredBytes: 300,
	}, 12)
	if err != nil {
		t.Fatal(err)
	}

	// Local worker MUST NOT pick up the cloud-relay job.
	pending, err := db.GetPendingJobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].ID != "local-1" {
		t.Fatalf("expected only local-1 in GetPendingJobs, got %+v", pending)
	}

	unfinished, err := db.GetUnfinishedJobs()
	if err != nil {
		t.Fatal(err)
	}
	if len(unfinished) != 1 || unfinished[0].ID != "local-1" {
		t.Fatalf("expected only local-1 in GetUnfinishedJobs, got %+v", unfinished)
	}

	// Mirror list returns relay job accurately.
	mirrored, err := db.ListRemoteRelayJobs()
	if err != nil || len(mirrored) != 1 || mirrored[0].RemoteJobID != "rjob-42" || mirrored[0].CompletedItems != 3 {
		t.Fatalf("unexpected mirrored relay jobs: %+v err=%v", mirrored, err)
	}

	// Cursor is monotonic.
	if err := db.SetRelayCursor(12); err != nil {
		t.Fatal(err)
	}
	if err := db.SetRelayCursor(5); err != nil {
		t.Fatal(err)
	}
	cur, err := db.GetRelayCursor()
	if err != nil || cur != 12 {
		t.Fatalf("expected monotonic cursor 12, got %d err=%v", cur, err)
	}

	// Delete removes mirror.
	if err := db.DeleteByRemoteJobID("rjob-42"); err != nil {
		t.Fatal(err)
	}
	mirroredAfter, _ := db.ListRemoteRelayJobs()
	if len(mirroredAfter) != 0 {
		t.Fatalf("expected 0 mirrored jobs after delete, got %d", len(mirroredAfter))
	}
}
