package ncommander

// Arama sonuçlarına kopyala / taşı / sil (tasarım §7.5). İşler NC kalıcı
// kuyruğuna StartTransferDetailed / StartDeleteJob ile girer; yapı korunur
// (keep_tree) ya da tek klasöre düzleştirilir (flatten).

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/i18n"
)

// SearchJobRequest bir arama işinin isteği. IDs boşsa View'in tüm öğeleri,
// ikisi de yoksa setin tümü seçilir.
type SearchJobRequest struct {
	SearchID            string         `json:"search_id"`
	Op                  string         `json:"op"` // copy|move|delete
	IDs                 []int64        `json:"ids"`
	View                *SearchView    `json:"view"`
	Layout              string         `json:"layout"` // keep_tree|flatten
	Conflict            ConflictAction `json:"conflict"`
	TargetKind          string         `json:"target_kind"`
	TargetPath          string         `json:"target_path"`
	TargetDriveFolderID string         `json:"target_drive_folder_id"`
	WorkerCount         int            `json:"worker_count"`
	MaxSpeedMBps        int            `json:"max_speed_mbps"`
	ForceLocal          bool           `json:"force_local,omitempty"`
}

// SearchJobPreview onay penceresinin verisi; Items en fazla 500 öğedir,
// sayılar tüm seçimi kapsar.
type SearchJobPreview struct {
	Items             []SearchItem `json:"items"`
	Files             int          `json:"files"`
	Dirs              int          `json:"dirs"`
	Bytes             int64        `json:"bytes"`
	Renamed           int          `json:"renamed"`
	SkippedSelf       int          `json:"skipped_self"`
	ExcludedAmbiguous int          `json:"excluded_ambiguous"`
	ExcludedDone      int          `json:"excluded_done"`
	RunningSearch     bool         `json:"running_search"`
	Target            DiffRoot     `json:"target"`
	PermanentDelete   bool         `json:"permanent_delete"`
	// IDs: the result IDs this scope resolved to. The confirm dialog starts
	// the job with exactly these, so results found later are not included.
	IDs []int64 `json:"ids"`
}

const searchPreviewMaxItems = 500

// searchJob kuyruktaki bir arama işinin izi (iş bitince op_state yazılır).
type searchJob struct {
	setID string
	op    OperationType
	ids   []int64
	paths []string // kaynak yolları (ids ile aynı sıra)
	srcFs FileSource
}

var errSearchNothingToDo = errors.New("işlenecek arama sonucu yok")

type searchJobPlan struct {
	op       OperationType
	srcKind  string
	srcFs    FileSource
	tgtKind  string
	tgtFs    FileSource
	tgtRoot  string
	details  []QueueItemDetail
	items    []SearchItem
	preview  SearchJobPreview
	setID    string
	conflict ConflictAction
}

func parseSearchOp(op string) (OperationType, error) {
	switch strings.ToLower(strings.TrimSpace(op)) {
	case "copy":
		return OpCopy, nil
	case "move":
		return OpMove, nil
	case "delete":
		return OpDelete, nil
	}
	return "", fmt.Errorf("desteklenmeyen arama işi: %q", op)
}

// planSearchJob seçimi çözer, hedefi doğrular ve kuyruk ayrıntılarını kurar.
// Hedef klasörün listesi (düzleştirmede ad çakışması) kilit dışında okunur.
func (m *Manager) planSearchJob(ctx context.Context, req SearchJobRequest) (*searchJobPlan, error) {
	op, err := parseSearchOp(req.Op)
	if err != nil {
		return nil, err
	}
	flatten := false
	switch req.Layout {
	case "", "keep_tree":
	case "flatten":
		flatten = true
	default:
		return nil, fmt.Errorf("geçersiz yerleşim: %q", req.Layout)
	}

	var ids []int64
	if len(req.IDs) > 0 {
		ids = req.IDs
	} else if req.View != nil {
		ids = m.SearchResolveIDs(*req.View)
	}

	s := &m.search
	s.mu.Lock()
	if s.set == nil || s.set.id != req.SearchID {
		s.mu.Unlock()
		return nil, fmt.Errorf("arama sonucu artık geçerli değil (yeni arama yapıldı)")
	}
	set := s.set
	if len(req.IDs) == 0 && req.View == nil {
		for _, it := range set.items {
			ids = append(ids, it.ID)
		}
	}
	srcFs, srcKind := s.src, set.root.SourceKind
	srcRoot := set.root.RootPath
	kind := s.kind
	running := set.state == SearchRunning
	var picked []SearchItem
	seen := map[int64]bool{}
	excludedDone := 0
	for _, id := range ids {
		it := s.itemLocked(id)
		if it == nil || seen[id] {
			continue
		}
		seen[id] = true
		if it.OpState == SearchOpMoved || it.OpState == SearchOpDeleted || it.OpState == SearchOpQueued {
			excludedDone++
			continue
		}
		picked = append(picked, *it)
	}
	relCount := map[string]int{}
	for _, it := range set.items {
		relCount[it.RelPath]++
	}
	setID := set.id
	s.mu.Unlock()

	plan := &searchJobPlan{op: op, srcKind: srcKind, srcFs: srcFs, setID: setID, conflict: req.Conflict}
	plan.preview.IDs = append([]int64{}, ids...)
	plan.preview.RunningSearch = running
	plan.preview.ExcludedDone = excludedDone
	if plan.conflict == "" {
		plan.conflict = ConflictSmartSkip
	}

	// Aynı yolu taşıyan sonuçlar (Drive'da aynı adlı kardeşler) kuyrukta ayırt
	// edilemez: hiçbiri işleme girmez.
	var clear []SearchItem
	for _, it := range picked {
		if relCount[it.RelPath] > 1 {
			plan.preview.ExcludedAmbiguous++
			continue
		}
		clear = append(clear, it)
	}

	// Seçili bir klasörün altındaki seçili öğeler klasörle zaten işlenir.
	var dirs []string
	for _, it := range clear {
		if it.IsDir {
			dirs = append(dirs, it.RelPath)
		}
	}
	var top []SearchItem
	for _, it := range clear {
		inside := false
		for _, d := range dirs {
			if it.RelPath != d && strings.HasPrefix(it.RelPath, d+"/") {
				inside = true
				break
			}
		}
		if !inside {
			top = append(top, it)
		}
	}

	if op != OpDelete {
		tgtFs, tgtKind := m.resolveDiffSource(req.TargetKind)
		if tgtFs == nil {
			return nil, fmt.Errorf("hedef kaynak bulunamadı: %s", req.TargetKind)
		}
		tgtRoot, err := normalizeDiffRoot(tgtKind, req.TargetPath)
		if err != nil {
			return nil, err
		}
		plan.tgtKind, plan.tgtFs, plan.tgtRoot = req.TargetKind, tgtFs, tgtRoot
		plan.preview.Target = DiffRoot{SourceKind: req.TargetKind, RootPath: tgtRoot, Display: tgtRoot}

		taken := map[string]bool{}
		if flatten {
			if list, lErr := tgtFs.List(ctx, tgtRoot); lErr == nil {
				for _, e := range list {
					taken[strings.ToLower(e.Name)] = true
				}
			}
		}
		sameFs := tgtFs == srcFs
		for _, it := range top {
			raw, err := diffRelUnder(kind, srcRoot, it.FullPath)
			if err != nil {
				return nil, err
			}
			name := extractBaseName(it.FullPath)
			d := QueueItemDetail{Path: it.FullPath, Name: name, IsDir: it.IsDir, ExactName: true, Snapshot: searchSnapshot(&it)}
			if !flatten {
				d.RelTarget = diffParent(raw)
			}
			finalName := name
			if flatten && !it.IsDir {
				own := joinPath(tgtKind, tgtRoot, targetChildName(tgtKind, name))
				if !(sameFs && samePath(kind, own, it.FullPath)) {
					finalName = flattenName(name, func(n string) bool { return taken[strings.ToLower(n)] })
				}
				if finalName != name {
					d.TargetName = finalName
					plan.preview.Renamed++
				}
			}
			if !validRelTarget(d.RelTarget) {
				return nil, fmt.Errorf("geçersiz göreli hedef yolu: %q (%s)", d.RelTarget, it.RelPath)
			}
			tgtFull := joinPath(tgtKind, itemTargetDir(tgtKind, tgtRoot, d.RelTarget), targetChildName(tgtKind, finalName))
			if sameFs && (samePath(kind, tgtFull, it.FullPath) || (it.IsDir && isSubPath(kind, it.FullPath, tgtFull))) {
				plan.preview.SkippedSelf++
				if d.TargetName != "" {
					plan.preview.Renamed--
				}
				continue
			}
			if flatten && !it.IsDir {
				taken[strings.ToLower(finalName)] = true
			}
			plan.details = append(plan.details, d)
			plan.items = append(plan.items, it)
		}
	} else {
		for _, it := range top {
			it := it
			plan.details = append(plan.details, QueueItemDetail{Path: it.FullPath, Name: extractBaseName(it.FullPath), IsDir: it.IsDir, ExactName: true, Snapshot: searchSnapshot(&it)})
			plan.items = append(plan.items, it)
		}
		plan.preview.PermanentDelete = !(kind == SourceLocal || isDriveKind(kind))
	}

	for _, it := range plan.items {
		if it.IsDir {
			plan.preview.Dirs++
		} else {
			plan.preview.Files++
			plan.preview.Bytes += it.Size
		}
		if len(plan.preview.Items) < searchPreviewMaxItems {
			plan.preview.Items = append(plan.preview.Items, it)
		}
	}
	if plan.preview.Items == nil {
		plan.preview.Items = []SearchItem{}
	}
	return plan, nil
}

// searchSnapshot dosyanın arama anındaki görüntüsü (işlemden önce yeniden
// okunup karşılaştırılır). Klasörlerde alt ağaç sayıları bilinmediği için nil.
func searchSnapshot(it *SearchItem) *ItemSnapshot {
	if it.IsDir {
		return nil
	}
	snap := &ItemSnapshot{Size: it.Size, Md5: it.Md5}
	if it.Mtime != nil {
		snap.MtimeUnixNano = it.Mtime.UnixNano()
	}
	return snap
}

// PreviewSearchJob onay penceresi için işin özetini döner (kuyruğa bir şey eklemez).
func (m *Manager) PreviewSearchJob(ctx context.Context, req SearchJobRequest) (*SearchJobPreview, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	plan, err := m.planSearchJob(ctx, req)
	if err != nil {
		return nil, err
	}
	return &plan.preview, nil
}

// StartSearchJob işi kuyruğa ekler ve iş kimliklerini döner.
func (m *Manager) StartSearchJob(ctx context.Context, req SearchJobRequest) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	plan, err := m.planSearchJob(ctx, req)
	if err != nil {
		return nil, err
	}
	if len(plan.details) == 0 {
		return nil, errSearchNothingToDo
	}
	var id string
	if plan.op == OpDelete {
		id, err = m.StartDeleteJob(ctx, plan.srcKind, plan.details, "")
	} else {
		id, err = m.StartTransferDetailedWithOptions(ctx, plan.op, plan.srcKind, plan.details, plan.tgtKind, plan.tgtRoot,
			plan.conflict, req.WorkerCount, req.MaxSpeedMBps, "", nil, req.ForceLocal)
	}
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(id, "relay:") {
		m.diffLog("INFO", i18n.Tf("log_search_004", "NCommander: Arama sonuçlarından %s işi kuyruğa eklendi (%d öğe, İş ID: %s).", string(plan.op), len(plan.details), id))
		return []string{id}, nil
	}

	j := &searchJob{setID: plan.setID, op: plan.op, srcFs: plan.srcFs}
	for _, it := range plan.items {
		j.ids = append(j.ids, it.ID)
		j.paths = append(j.paths, it.FullPath)
	}
	s := &m.search
	s.mu.Lock()
	if s.jobs == nil {
		s.jobs = map[string]*searchJob{}
	}
	s.jobs[id] = j
	early, finished := s.finishedEarly[id]
	delete(s.finishedEarly, id)
	if s.set != nil && s.set.id == plan.setID && !finished {
		for _, iid := range j.ids {
			if it := s.itemLocked(iid); it != nil {
				it.OpState = SearchOpQueued
			}
		}
		s.set.version++
	}
	s.mu.Unlock()
	if finished {
		m.searchJobFinished(id, early)
	} else {
		m.emitEvent("nc:search_changed", map[string]interface{}{"id": plan.setID, "state": "ops"})
	}
	m.diffLog("INFO", i18n.Tf("log_search_004", "NCommander: Arama sonuçlarından %s işi kuyruğa eklendi (%d öğe, İş ID: %s).", string(plan.op), len(plan.details), id))
	return []string{id}, nil
}

// searchJobFinished motor kancası: işin öğelerinin işlem durumunu yazar.
// İş başka (eski) bir aramaya aitse hiçbir şey yapmaz.
func (m *Manager) searchJobFinished(jobID, status string) {
	s := &m.search
	s.mu.Lock()
	j, ok := s.jobs[jobID]
	if !ok {
		if s.finishedEarly == nil {
			s.finishedEarly = map[string]string{}
		}
		// StartSearchJob iş kimliğini henüz kaydetmediyse sonuç beklemeye alınır.
		// Arama dışı işler de buraya düşer; boyutu sınırlı tutulur.
		if len(s.finishedEarly) > 64 {
			s.finishedEarly = map[string]string{}
		}
		s.finishedEarly[jobID] = status
		s.mu.Unlock()
		return
	}
	delete(s.jobs, jobID)
	if s.set == nil || s.set.id != j.setID {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	if j.op == OpCopy {
		states := make([]string, len(j.ids))
		for i := range states {
			if status == "COMPLETED" {
				states[i] = SearchOpCopied
			} else {
				states[i] = SearchOpFailed
			}
		}
		m.applySearchOpStates(j, states)
		return
	}
	// Move/delete: whether each source is gone needs a Stat per item. This
	// hook runs on the queue engine's goroutine (and in CancelQueueJob), so
	// the check runs in the background, a few at a time, each with a timeout.
	go m.statSearchJobItems(j)
}

// searchStatWorkers and searchStatTimeout bound the background check of a
// finished move/delete job's sources.
const searchStatWorkers = 4

var searchStatTimeout = 20 * time.Second

func (m *Manager) statSearchJobItems(j *searchJob) {
	states := make([]string, len(j.ids))
	sem := make(chan struct{}, searchStatWorkers)
	var wg sync.WaitGroup
	for i := range j.ids {
		if j.srcFs == nil {
			states[i] = SearchOpFailed
			continue
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(i int) {
			defer func() { <-sem; wg.Done() }()
			ctx, cancel := context.WithTimeout(context.Background(), searchStatTimeout)
			defer cancel()
			e, err := j.srcFs.Stat(ctx, j.paths[i])
			gone := (err != nil && errors.Is(err, os.ErrNotExist)) || (err == nil && e == nil)
			switch {
			case gone && j.op == OpMove:
				states[i] = SearchOpMoved
			case gone:
				states[i] = SearchOpDeleted
			default:
				states[i] = SearchOpFailed
			}
		}(i)
	}
	wg.Wait()
	m.applySearchOpStates(j, states)
}

// applySearchOpStates writes a finished job's item states, only into the
// search the job belongs to.
func (m *Manager) applySearchOpStates(j *searchJob, states []string) {
	s := &m.search
	s.mu.Lock()
	if s.set == nil || s.set.id != j.setID {
		s.mu.Unlock()
		return
	}
	for i, id := range j.ids {
		if it := s.itemLocked(id); it != nil {
			it.OpState = states[i]
		}
	}
	s.set.version++
	setID := s.set.id
	s.mu.Unlock()
	m.emitEvent("nc:search_changed", map[string]interface{}{"id": setID, "state": "ops"})
}
