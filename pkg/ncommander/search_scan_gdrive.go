package ncommander

import (
	"context"
	"strings"

	"google.golang.org/api/drive/v3"

	"gdrive_mirror_wails/pkg/i18n"
)

// driveBatchParents is how many folders one batched Drive listing asks for
// ("('a' in parents or 'b' in parents …) and trashed = false"); a var for tests.
var driveBatchParents = 40

// driveBatchFields: the scanner fields plus parents, which tell the folder
// each returned item belongs to.
const driveBatchFields = "nextPageToken, files(id, name, mimeType, modifiedTime, size, md5Checksum, shortcutDetails, trashed, parents)"

// newSearchTreeScanner gives the file search its scanner. On Google Drive it
// lists a level's folders in batches; logf gets the note when batching fails
// and the scan goes on folder by folder. Other sources use NewTreeScanner.
func newSearchTreeScanner(src FileSource, logf func(msg string)) TreeScanner {
	if gd, ok := src.(*GDriveFileSource); ok {
		return &gdriveScanner{src: gd, batched: true, logf: logf}
	}
	return NewTreeScanner(src)
}

type driveBatch struct {
	ids   []string
	files []*drive.File
	err   error
}

// walkBatched walks the tree below the root level by level. Each level's
// folders are listed in batches of driveBatchParents distinct IDs, workers
// at a time; each returned item goes to every folder of the batch among its
// parents, and each folder's items go through record exactly as a per-folder
// listing would (same entries, same skips, same duplicate-folder rule). A
// folder reached by two paths (two parents) is listed once and recorded
// under both. When a batch fails (not cancellation), the note is logged once
// and the rest of the walk, that batch's folders included, falls back to the
// per-folder pool (visit), which reports unreadable folders itself.
func (g *gdriveScanner) walkBatched(ctx context.Context, srv *drive.Service, workers int, first scanDirResult,
	record func(scanDirJob, []*drive.File) scanDirResult, visit func(scanDirJob) scanDirResult, progress ScanProgress) error {
	sink := scanSinkFrom(ctx)
	dirs, files := first.dirs, first.files
	if progress != nil {
		progress(dirs, files)
	}
	if workers < 1 {
		workers = 1
	}
	level := first.subdirs
	for len(level) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		jobsByID := make(map[string][]scanDirJob, len(level))
		var ids []string
		for _, j := range level {
			if _, ok := jobsByID[j.id]; !ok {
				ids = append(ids, j.id)
			}
			jobsByID[j.id] = append(jobsByID[j.id], j)
		}
		var batches [][]string
		for len(ids) > 0 {
			n := driveBatchParents
			if n < 1 {
				n = 1
			}
			if n > len(ids) {
				n = len(ids)
			}
			batches = append(batches, ids[:n])
			ids = ids[n:]
		}

		results := make(chan driveBatch)
		sem := make(chan struct{}, workers)
		lctx, cancel := context.WithCancel(ctx)
		go func() {
			for _, b := range batches {
				select {
				case sem <- struct{}{}:
				case <-lctx.Done():
					results <- driveBatch{ids: b, err: lctx.Err()}
					continue
				}
				go func(b []string) {
					defer func() { <-sem }()
					fs, err := g.listQuery(lctx, srv, driveBatchQuery(b), driveBatchFields)
					results <- driveBatch{ids: b, files: fs, err: err}
				}(b)
			}
		}()

		var next, retry []scanDirJob
		failed := false
		for range batches {
			r := <-results
			if r.err != nil {
				if ctx.Err() != nil {
					continue // drained below
				}
				if !failed {
					failed = true
					cancel() // stop the rest of this level's batches
					if g.logf != nil {
						g.logf(i18n.Tf("log_search_006", "NCommander: Drive toplu listeleme başarısız, klasör klasör devam ediliyor: %v", r.err))
					}
				}
				for _, id := range r.ids {
					retry = append(retry, jobsByID[id]...)
				}
				continue
			}
			inBatch := make(map[string]bool, len(r.ids))
			for _, id := range r.ids {
				inBatch[id] = true
			}
			byParent := make(map[string][]*drive.File, len(r.ids))
			for _, f := range r.files {
				if f == nil {
					continue
				}
				for _, p := range f.Parents {
					if inBatch[p] {
						byParent[p] = append(byParent[p], f)
					}
				}
			}
			for _, id := range r.ids {
				for _, job := range jobsByID[id] {
					res := record(job, byParent[id])
					sink.visit(job.rel, res)
					next = append(next, res.subdirs...)
					dirs += res.dirs
					files += res.files
				}
			}
			if progress != nil {
				progress(dirs, files)
			}
		}
		cancel()
		if err := ctx.Err(); err != nil {
			return err
		}
		if failed {
			rest := scanDirResult{subdirs: append(retry, next...), dirs: dirs, files: files}
			return runScanPool(ctx, workers, rest, visit, progress)
		}
		level = next
	}
	return ctx.Err()
}

// driveBatchQuery: "('a' in parents or 'b' in parents) and trashed = false".
func driveBatchQuery(ids []string) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = "'" + strings.ReplaceAll(id, "'", `\'`) + "' in parents"
	}
	return "(" + strings.Join(parts, " or ") + ") and trashed = false"
}
