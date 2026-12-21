package ncommander

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"gdrive_mirror_wails/pkg/cloudrelay"
	"gdrive_mirror_wails/pkg/config"
)

func TestBuildManifestSubmitItems(t *testing.T) {
	ftpSrc := &FTPFileSource{profile: config.RemoteServerProfile{Protocol: "ftp", Host: "ftp.example.com", Port: 21}}
	gdSrc := &GDriveFileSource{}

	details := []QueueItemDetail{
		{
			Path:       "/docs/report.pdf",
			Name:       "report.pdf",
			IsDir:      false,
			RelTarget:  "2026/Q4",
			TargetName: "report_final.pdf",
			Snapshot:   &ItemSnapshot{Size: 4096},
		},
		{
			Path:      "root/backup/archive.tar.gz",
			Name:      "archive.tar.gz",
			IsDir:     false,
			RelTarget: "",
			Snapshot:  &ItemSnapshot{Size: 999},
		},
		{
			Path:  "   ",
			Name:  "skip.txt",
			IsDir: false,
		},
	}

	ftpItems := buildManifestSubmitItems(ftpSrc, details)
	if len(ftpItems) != 2 {
		t.Fatalf("expected 2 items, got %d", len(ftpItems))
	}
	if ftpItems[0].Path != "docs/report.pdf" ||
		ftpItems[0].RelTarget != "2026/Q4" ||
		ftpItems[0].TargetName != "report_final.pdf" ||
		ftpItems[0].Size != 4096 {
		t.Fatalf("unexpected ftp item[0]: %+v", ftpItems[0])
	}

	gdItems := buildManifestSubmitItems(gdSrc, details[1:2])
	if len(gdItems) != 1 || gdItems[0].Path != "backup/archive.tar.gz" || gdItems[0].Size != 999 {
		t.Fatalf("unexpected gdrive item: %+v", gdItems)
	}
}

func TestSubmitManifestJob_Batching(t *testing.T) {
	var mu sync.Mutex
	var createReq cloudrelay.RelayCreateJobRequest
	type appendCall struct {
		Items    []cloudrelay.RelaySubmitItem `json:"items"`
		Complete bool                         `json:"complete"`
	}
	var appends []appendCall

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/jobs":
			mu.Lock()
			_ = json.NewDecoder(r.Body).Decode(&createReq)
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(cloudrelay.RelayJobInfo{
				ID:       "job-manifest-1",
				ScanMode: "manifest",
				Status:   "SCANNING",
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/jobs/job-manifest-1/items":
			var body appendCall
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			appends = append(appends, body)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(cloudrelay.RelayJobInfo{
				ID:       "job-manifest-1",
				ScanMode: "manifest",
				Status:   "PENDING",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cli, err := cloudrelay.NewRelayServerClient(cloudrelay.RelayServerOptions{
		EndpointURL: srv.URL,
		ClientID:    "pc-test",
		ClientName:  "TestPC",
	})
	if err != nil {
		t.Fatalf("NewRelayServerClient: %v", err)
	}
	cfg := &config.CloudRelayConfig{
		Enabled:  true,
		Provider: config.CloudRelayProviderRelayServer,
	}
	bridge := NewNCommanderCloudRelayBridge(cfg, cli, nil, nil)

	src := &FTPFileSource{profile: config.RemoteServerProfile{Protocol: "ftp", Host: "src.example.com", Port: 21, Username: "anonymous"}}
	tgt := &FTPFileSource{profile: config.RemoteServerProfile{Protocol: "ftp", Host: "dst.example.com", Port: 21, Username: "anonymous"}}

	const totalItems = 1205
	details := make([]QueueItemDetail, totalItems)
	for i := 0; i < totalItems; i++ {
		details[i] = QueueItemDetail{
			Path:      fmt.Sprintf("/dir/file_%04d.bin", i),
			Name:      fmt.Sprintf("file_%04d.bin", i),
			RelTarget: "sub",
			Snapshot:  &ItemSnapshot{Size: int64(i + 1)},
		}
	}

	info, err := bridge.SubmitManifestJob(context.Background(), OpCopy, src, tgt, details, "/dest", ConflictOverwrite)
	if err != nil {
		t.Fatalf("SubmitManifestJob failed: %v", err)
	}
	if info == nil || info.ID != "job-manifest-1" {
		t.Fatalf("unexpected job info: %+v", info)
	}

	mu.Lock()
	defer mu.Unlock()
	if createReq.ScanMode != "manifest" {
		t.Fatalf("expected scan_mode=manifest, got %q", createReq.ScanMode)
	}
	if createReq.ManifestComplete {
		t.Fatalf("expected initial manifest_complete=false for %d items", totalItems)
	}
	if len(createReq.ManifestItems) != relayManifestBatchSize {
		t.Fatalf("expected first batch size %d, got %d", relayManifestBatchSize, len(createReq.ManifestItems))
	}
	if len(appends) != 1 {
		t.Fatalf("expected 1 append call, got %d", len(appends))
	}
	if len(appends[0].Items) != totalItems-relayManifestBatchSize || !appends[0].Complete {
		t.Fatalf("unexpected append batch: len=%d complete=%v", len(appends[0].Items), appends[0].Complete)
	}
}
