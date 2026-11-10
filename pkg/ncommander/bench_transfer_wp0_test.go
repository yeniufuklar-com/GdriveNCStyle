package ncommander

// WP0 baseline benchmarks (plan §4 WP0, F5): folder-creation cost of a
// streaming copy against a slow target. Run with, e.g.
//
//	go test ./pkg/ncommander -run '^$' -bench BenchmarkTransfer_FolderCreation -benchtime 3x
//
// Reported metrics (per op = one whole copy job):
//
//	first_file_ms   job start -> first successful target Upload
//	total_ms        job start -> nc:finished
//	createdir/op    target CreateDirectory calls (engine level)
//	api_calls/op    target round trips (CountingSource: all target calls;
//	                mock Drive: all HTTP requests)
//	folder_creates/op, list_calls/op, uploads/op (mock Drive only)
//
// Latency is per target call (CountingSource) or per HTTP request (mock
// Drive). WP5/WP8 re-run these for the before/after table.

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation"
)

const (
	benchFiles   = 64
	benchFolders = 8
	benchDepth   = 2
	benchWorkers = 8
)

var benchLatencies = []time.Duration{0, 100 * time.Millisecond}

func reportRun(b *testing.B, firstFile, total time.Duration, metrics map[string]float64) {
	n := float64(b.N)
	b.ReportMetric(float64(firstFile.Milliseconds())/n, "first_file_ms")
	b.ReportMetric(float64(total.Milliseconds())/n, "total_ms")
	for k, v := range metrics {
		b.ReportMetric(v/n, k)
	}
}

// BenchmarkTransfer_FolderCreation_LocalToCounting: local source -> a
// CountingSource over a local directory that charges `lat` per target call
// (a remote without a folder cache, i.e. FTP/SFTP-like).
func BenchmarkTransfer_FolderCreation_LocalToCounting(b *testing.B) {
	for _, lat := range benchLatencies {
		b.Run(fmt.Sprintf("lat=%v", lat), func(b *testing.B) {
			base := b.TempDir()
			tree := buildLocalTree(b, filepath.Join(base, "src"), "job", benchFiles, benchFolders, benchDepth)
			var firstSum, totalSum time.Duration
			sum := map[string]float64{}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				tgtDir := filepath.Join(base, fmt.Sprintf("tgt%d", i))
				if err := os.MkdirAll(tgtDir, 0o755); err != nil {
					b.Fatal(err)
				}
				tgt := NewCountingSource(NewLocalFileSource())
				tgt.SetLatencyAll(lat)
				b.StartTimer()

				res := runEngineCopy(b, OpCopy, NewLocalFileSource(), []string{tree.Root}, tgt.AsFileSource(), tgtDir,
					ConflictOverwrite, benchWorkers, 5*time.Minute, nil)

				b.StopTimer()
				if len(res.Finish.Errors) > 0 || tgt.SuccessfulUploads() != benchFiles {
					b.Fatalf("errors=%v uploads=%d", res.Finish.Errors, tgt.SuccessfulUploads())
				}
				firstSum += tgt.FirstUploadAt().Sub(res.Start)
				totalSum += res.Duration
				sum["createdir/op"] += float64(tgt.Count(CallCreateDirectory))
				sum["api_calls/op"] += float64(tgt.Total())
				b.StartTimer()
			}
			b.StopTimer()
			reportRun(b, firstSum, totalSum, sum)
		})
	}
}

// BenchmarkTransfer_FolderCreation_LocalToMockDrive: local source -> real
// GDriveFileSource over the in-memory Drive with `lat` per HTTP request (no
// BackoffTransport, so no pacing: pure API cost).
func BenchmarkTransfer_FolderCreation_LocalToMockDrive(b *testing.B) {
	for _, lat := range benchLatencies {
		b.Run(fmt.Sprintf("lat=%v", lat), func(b *testing.B) {
			base := b.TempDir()
			tree := buildLocalTree(b, base, "job", benchFiles, benchFolders, benchDepth)
			var firstSum, totalSum time.Duration
			sum := map[string]float64{}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				g, m := newMockDriveSource(b, false)
				m.AddFolder("root", "Target")
				m.SetLatency(simulation.EndpointAny, lat)
				tgt := NewCountingSource(g)
				b.StartTimer()

				res := runEngineCopy(b, OpCopy, NewLocalFileSource(), []string{tree.Root}, tgt.AsFileSource(), "/Target",
					ConflictOverwrite, benchWorkers, 5*time.Minute, nil)

				b.StopTimer()
				if len(res.Finish.Errors) > 0 || tgt.SuccessfulUploads() != benchFiles {
					b.Fatalf("errors=%v uploads=%d", res.Finish.Errors, tgt.SuccessfulUploads())
				}
				firstSum += tgt.FirstUploadAt().Sub(res.Start)
				totalSum += res.Duration
				sum["createdir/op"] += float64(tgt.Count(CallCreateDirectory))
				sum["api_calls/op"] += float64(m.Calls())
				sum["folder_creates/op"] += float64(m.Calls(simulation.EndpointFilesCreate))
				sum["list_calls/op"] += float64(m.Calls(simulation.EndpointFilesList))
				sum["uploads/op"] += float64(m.Calls(simulation.EndpointUploadCreate))
				m.Close()
				b.StartTimer()
			}
			b.StopTimer()
			reportRun(b, firstSum, totalSum, sum)
		})
	}
}
