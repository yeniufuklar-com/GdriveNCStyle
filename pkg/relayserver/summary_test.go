package relayserver

import (
	"encoding/json"
	"net/http"
	"testing"

	"gdrive_mirror_wails/pkg/cloudrelay"
)

func TestHTTPAPI_JobLabelsLiveEnrichmentAndSummary(t *testing.T) {
	srv, ts, st, _ := setupTestAPIServer(t)
	// The states below are written straight into the database; a live worker
	// would pick up the pending items of the RUNNING job on a slow machine.
	srv.engine.Stop()

	// Create a manifest job paused initially (ManifestComplete: false) so items stay deterministic
	resp := doAPIRequest(t, http.MethodPost, ts.URL+"/api/v1/jobs", "pc-alpha", "AlphaPC", "", CreateJobRequest{
		OpType:           OpTypeCopy,
		ConflictPolicy:   ConflictSmartSkip,
		ScanMode:         ScanModeManifest,
		ManifestComplete: false,
		SourceLabel:      "[FTP] Logo",
		TargetLabel:      "GDrive / Setler",
		Credentials: CredentialEnvelope{
			Src: cloudrelay.RemoteSpec{Type: "ftp", Label: "src"},
			Dst: cloudrelay.RemoteSpec{Type: "drive", Label: "dst"},
		},
		ManifestItems: []SubmitRootItem{
			{Path: "a/done1.bin", Name: "done1.bin", Size: 100},
			{Path: "a/done2.bin", Name: "done2.bin", Size: 200},
			{Path: "a/run1.bin", Name: "run1.bin", Size: 500},
			{Path: "a/pend1.bin", Name: "pend1.bin", Size: 300},
			{Path: "a/pend2.bin", Name: "pend2.bin", Size: 400},
			{Path: "a/fail1.bin", Name: "fail1.bin", Size: 600},
		},
	})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("create job status = %d", resp.StatusCode)
	}
	var created RelayJob
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	if created.SourceLabel != "[FTP] Logo" || created.TargetLabel != "GDrive / Setler" {
		t.Fatalf("unexpected labels: src=%q tgt=%q", created.SourceLabel, created.TargetLabel)
	}

	items, err := st.ListJobItems(created.ID, 0, 20)
	if err != nil || len(items) != 6 {
		t.Fatalf("ListJobItems = %d, %v", len(items), err)
	}
	// Transition statuses directly in DB to simulate live progress snapshot
	_, _ = st.db.Exec(`UPDATE relay_items SET status = ?, updated_at = '2026-12-21T12:00:01Z' WHERE id = ?`, ItemStatusCompleted, items[0].ID)
	_, _ = st.db.Exec(`UPDATE relay_items SET status = ?, updated_at = '2026-12-21T12:00:02Z' WHERE id = ?`, ItemStatusCompleted, items[1].ID)
	_, _ = st.db.Exec(`UPDATE relay_items SET status = ?, bytes_transferred = 250, updated_at = '2026-12-21T12:00:03Z' WHERE id = ?`, ItemStatusRunning, items[2].ID)
	_, _ = st.db.Exec(`UPDATE relay_items SET status = ?, error = 'ftp timeout', updated_at = '2026-12-21T12:00:04Z' WHERE id = ?`, ItemStatusFailed, items[5].ID)
	_, _ = st.db.Exec(`UPDATE relay_jobs SET status = ?, completed_items = 2, failed_items = 1 WHERE id = ?`, JobStatusRunning, created.ID)

	// Verify ListJobs enrichment
	lResp := doAPIRequest(t, http.MethodGet, ts.URL+"/api/v1/jobs", "pc-alpha", "AlphaPC", "", nil)
	if lResp.StatusCode != http.StatusOK {
		t.Fatalf("list jobs status = %d", lResp.StatusCode)
	}
	var listBody struct {
		Jobs []RelayJob `json:"jobs"`
	}
	if err := json.NewDecoder(lResp.Body).Decode(&listBody); err != nil {
		t.Fatal(err)
	}
	lResp.Body.Close()

	if len(listBody.Jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(listBody.Jobs))
	}
	j := listBody.Jobs[0]
	if j.SourceLabel != "[FTP] Logo" || j.TargetLabel != "GDrive / Setler" {
		t.Fatalf("labels lost in ListJobs: src=%q tgt=%q", j.SourceLabel, j.TargetLabel)
	}
	if len(j.ActiveItems) != 1 || j.ActiveItems[0].SrcRelPath != "a/run1.bin" || j.ActiveItems[0].BytesTransferred != 250 {
		t.Fatalf("unexpected active_items: %+v", j.ActiveItems)
	}
	if j.LastCompletedPath != "a/done2.bin" {
		t.Fatalf("expected last_completed_path=a/done2.bin, got %q", j.LastCompletedPath)
	}

	// Verify GET /api/v1/jobs/{id}/summary
	sResp := doAPIRequest(t, http.MethodGet, ts.URL+"/api/v1/jobs/"+created.ID+"/summary", "pc-alpha", "AlphaPC", "", nil)
	if sResp.StatusCode != http.StatusOK {
		t.Fatalf("summary status = %d", sResp.StatusCode)
	}
	var summary RelayJobSummary
	if err := json.NewDecoder(sResp.Body).Decode(&summary); err != nil {
		t.Fatal(err)
	}
	sResp.Body.Close()

	if summary.Counts.Running != 1 || summary.Counts.Completed != 2 || summary.Counts.Pending != 2 || summary.Counts.Failed != 1 {
		t.Fatalf("unexpected counts: %+v", summary.Counts)
	}
	if len(summary.Active) != 1 || len(summary.RecentCompleted) != 2 || len(summary.Upcoming) != 2 || len(summary.Failed) != 1 {
		t.Fatalf("unexpected summary slices: active=%d done=%d upcoming=%d failed=%d",
			len(summary.Active), len(summary.RecentCompleted), len(summary.Upcoming), len(summary.Failed))
	}
	if summary.RecentCompleted[0].SrcRelPath != "a/done2.bin" {
		t.Fatalf("expected most recent completed first, got %q", summary.RecentCompleted[0].SrcRelPath)
	}
	if summary.Failed[0].Error != "ftp timeout" {
		t.Fatalf("expected failed error 'ftp timeout', got %q", summary.Failed[0].Error)
	}

	// Verify client isolation on /summary
	otherResp := doAPIRequest(t, http.MethodGet, ts.URL+"/api/v1/jobs/"+created.ID+"/summary", "pc-beta", "BetaPC", "", nil)
	otherResp.Body.Close()
	if otherResp.StatusCode != http.StatusForbidden && otherResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 403/404 for unauthorized client, got %d", otherResp.StatusCode)
	}
}
