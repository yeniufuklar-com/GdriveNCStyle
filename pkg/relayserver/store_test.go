package relayserver

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := OpenStore(filepath.Join(t.TempDir(), DatabaseFileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestStore_IdempotencyShreddingTTLAndRecovery(t *testing.T) {
	st := openTestStore(t)
	exp := time.Now().UTC().Add(7 * 24 * time.Hour)

	req := CreateJobRequest{
		IdempotencyKey:   "idem-123",
		OpType:           OpTypeCopy,
		ScanMode:         ScanModeManifest,
		ManifestComplete: true,
		ManifestItems: []SubmitRootItem{
			{Path: "a.rar", Name: "a.rar", Size: 100},
		},
		Credentials: CredentialEnvelope{HostKey: "ftp://h1:21", DriveAccountKey: "d1"},
	}

	j1, created1, err := st.CreateJob("pc-a", "PC A", req, []byte("secret-blob"), exp)
	if err != nil || !created1 {
		t.Fatalf("expected job creation, created=%v err=%v", created1, err)
	}
	j2, created2, err := st.CreateJob("pc-a", "PC A", req, []byte("secret-blob"), exp)
	if err != nil || created2 || j1.ID != j2.ID {
		t.Fatalf("expected idempotent hit, created=%v j1=%s j2=%s err=%v", created2, j1.ID, j2.ID, err)
	}

	// Simulate crash mid-flight -> RecoverAfterRestart puts RUNNING back to PENDING.
	pickedJob, pickedItem, err := st.PickNextRunnableItem(nil, 2, "")
	if err != nil || pickedJob == nil || pickedItem == nil {
		t.Fatalf("expected runnable item: %v", err)
	}
	if err := st.RecoverAfterRestart(); err != nil {
		t.Fatal(err)
	}
	recovered, _ := st.GetJob(j1.ID)
	if recovered.Status != JobStatusPending {
		t.Fatalf("expected PENDING after recovery, got %s", recovered.Status)
	}

	// Cancel immediately shreds encrypted credentials.
	if err := st.MarkJobTerminal(j1.ID, JobStatusCancelled, ""); err != nil {
		t.Fatal(err)
	}
	blob, _, err := st.GetJobCredentials(j1.ID)
	if err != nil || len(blob) != 0 {
		t.Fatalf("expected shredded credentials on CANCELLED, got len=%d err=%v", len(blob), err)
	}

	// TTL sweep shreds expired credentials on paused/failed jobs.
	pastExp := time.Now().UTC().Add(-time.Minute)
	jTTL, _, err := st.CreateJob("pc-a", "PC A", CreateJobRequest{
		OpType: OpTypeCopy, ScanMode: ScanModeManifest, ManifestComplete: true,
		ManifestItems: []SubmitRootItem{{Path: "b.rar", Size: 50}},
	}, []byte("ttl-blob"), pastExp)
	if err != nil {
		t.Fatal(err)
	}
	swept, err := st.SweepExpiredCredentials(time.Now().UTC())
	if err != nil || swept != 1 {
		t.Fatalf("expected 1 swept credential, got %d err=%v", swept, err)
	}
	jTTLAfter, _ := st.GetJob(jTTL.ID)
	if jTTLAfter.HasCredentials || !jTTLAfter.CredentialsExpired {
		t.Fatalf("expected expired credential flags, got %+v", jTTLAfter)
	}
}

func TestStore_RoundRobinAndMaxPerHost(t *testing.T) {
	st := openTestStore(t)
	exp := time.Now().UTC().Add(time.Hour)

	// Client A submits 3 files to host1; Client B submits 1 file to host2.
	_, _, err := st.CreateJob("client-a", "A", CreateJobRequest{
		OpType: OpTypeCopy, ScanMode: ScanModeManifest, ManifestComplete: true,
		ManifestItems: []SubmitRootItem{
			{Path: "a1.bin", Size: 10},
			{Path: "a2.bin", Size: 10},
			{Path: "a3.bin", Size: 10},
		},
		Credentials: CredentialEnvelope{HostKey: "ftp://host1:21"},
	}, []byte("enc-a"), exp)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = st.CreateJob("client-b", "B", CreateJobRequest{
		OpType: OpTypeCopy, ScanMode: ScanModeManifest, ManifestComplete: true,
		ManifestItems: []SubmitRootItem{{Path: "b1.bin", Size: 10}},
		Credentials:   CredentialEnvelope{HostKey: "ftp://host2:21"},
	}, []byte("enc-b"), exp)
	if err != nil {
		t.Fatal(err)
	}

	// First pick -> client-a
	j1, _, err := st.PickNextRunnableItem(map[string]int{}, 1, "")
	if err != nil || j1 == nil || j1.ClientID != "client-a" {
		t.Fatalf("expected client-a first, got %+v err=%v", j1, err)
	}
	// Second pick with lastClientID=client-a -> client-b (round-robin!)
	j2, _, err := st.PickNextRunnableItem(map[string]int{"ftp://host1:21": 1}, 1, "client-a")
	if err != nil || j2 == nil || j2.ClientID != "client-b" {
		t.Fatalf("expected client-b second, got %+v err=%v", j2, err)
	}
	// Third pick while host1 is already at maxPerHost=1 -> nil (blocked by per-host limit)
	j3, _, err := st.PickNextRunnableItem(map[string]int{"ftp://host1:21": 1}, 1, "client-b")
	if err != nil || j3 != nil {
		t.Fatalf("expected nil due to maxPerHost=1 on host1, got %+v err=%v", j3, err)
	}
}

func TestStore_ResumeAndRetryCredentialPresence(t *testing.T) {
	st := openTestStore(t)
	exp := time.Now().UTC().Add(time.Hour)
	req := CreateJobRequest{
		OpType:           OpTypeCopy,
		ScanMode:         ScanModeManifest,
		ManifestComplete: true,
		ManifestItems:    []SubmitRootItem{{Path: "a.bin", Name: "a.bin", Size: 10}},
	}

	job, _, err := st.CreateJob("pc-resume", "PC Resume", req, []byte("encrypted-creds"), exp)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PauseJob(job.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.ResumeJob(job.ID); err != nil {
		t.Fatalf("resume with credentials must succeed (RawBytes RowScan regression): %v", err)
	}
	afterResume, err := st.GetJob(job.ID)
	if err != nil || afterResume.Status != JobStatusPending {
		t.Fatalf("expected PENDING after resume, got %+v err=%v", afterResume, err)
	}

	// RetryFailedItems used the same disallowed sql.RawBytes scan.
	if _, err := st.db.Exec(`UPDATE relay_items SET status = ?, error = 'boom' WHERE job_id = ?`, ItemStatusFailed, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.PauseJob(job.ID); err != nil {
		t.Fatal(err)
	}
	retried, err := st.RetryFailedItems(job.ID)
	if err != nil || retried != 1 {
		t.Fatalf("retry with credentials must succeed: retried=%d err=%v", retried, err)
	}
	afterRetry, err := st.GetJob(job.ID)
	if err != nil || afterRetry.Status != JobStatusPending {
		t.Fatalf("expected PENDING after retry, got %+v err=%v", afterRetry, err)
	}
	var itemStatus string
	if err := st.db.QueryRow(`SELECT status FROM relay_items WHERE job_id = ? LIMIT 1`, job.ID).Scan(&itemStatus); err != nil {
		t.Fatal(err)
	}
	if itemStatus != ItemStatusPending {
		t.Fatalf("expected failed item back to PENDING, got %s", itemStatus)
	}

	// A job whose credentials were shredded must still report ErrCredentialsMissing.
	noCreds, _, err := st.CreateJob("pc-nocred", "PC NoCred", req, nil, exp)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PauseJob(noCreds.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.ResumeJob(noCreds.ID); !errors.Is(err, ErrCredentialsMissing) {
		t.Fatalf("resume without credentials expected ErrCredentialsMissing, got %v", err)
	}
	if _, err := st.db.Exec(`UPDATE relay_items SET status = ?, error = 'boom' WHERE job_id = ?`, ItemStatusFailed, noCreds.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RetryFailedItems(noCreds.ID); !errors.Is(err, ErrCredentialsMissing) {
		t.Fatalf("retry without credentials expected ErrCredentialsMissing, got %v", err)
	}
}
