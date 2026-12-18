package ncommander

// Etkin arama (SearchSet) deposu ve arama motoru. Tek etkin arama vardır;
// yeni arama eskisini iptal edip değiştirir. Sonuçlar ScanSink ile akar.

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/i18n"
)

// searchMaxItems sonuç üst sınırı; aşılırsa arama "limit" durumuyla durur.
var searchMaxItems = 1_000_000

// searchEmitInterval ilerleme/değişiklik olaylarının en sık yayın aralığı (≤ 4/sn).
const searchEmitInterval = 250 * time.Millisecond

// ErrSearchVirtualRoot arama sanal bir klasörde başlatılamaz.
var ErrSearchVirtualRoot = errors.New("bu konumda arama yapılamaz (sanal klasör)")

type searchSet struct {
	id          string
	createdAt   time.Time
	root        DiffRoot
	query       string
	includeDirs bool
	state       SearchState
	errMsg      string
	dirs, files int64
	items       []SearchItem
	failed      []ScanError
	totalBytes  int64
	version     uint64 // her değişiklikte artar (sonuç, hash, işlem durumu)
	limitHit    bool
	nextGroupID int // son verilen "aynı" grup numarası (search_hash.go)
}

type searchStore struct {
	mu     sync.Mutex
	set    *searchSet
	src    FileSource
	kind   FileSourceKind
	cancel context.CancelFunc
	done   chan struct{}

	hashCancel context.CancelFunc // süren "Aynıları bul" denetimi (search_hash.go)
	hashDone   chan struct{}

	jobs          map[string]*searchJob // kuyruktaki arama işleri (search_jobs.go)
	finishedEarly map[string]string     // kaydedilmeden biten işlerin durumu
}

// itemsLocked etkin setin öğeleri (yoksa nil). s.mu tutulmalıdır.
func (s *searchStore) itemsLocked() []SearchItem {
	if s.set == nil {
		return nil
	}
	return s.set.items
}

// itemLocked kimliğe göre öğe (yoksa nil). s.mu tutulmalıdır.
func (s *searchStore) itemLocked(id int64) *SearchItem {
	if s.set == nil || id < 1 || id > int64(len(s.set.items)) {
		return nil
	}
	return &s.set.items[id-1]
}

func (set *searchSet) view() *SearchSetView {
	return &SearchSetView{
		ID:          set.id,
		CreatedAt:   set.createdAt,
		Root:        set.root,
		Query:       set.query,
		IncludeDirs: set.includeDirs,
		State:       set.state,
		Error:       set.errMsg,
		Dirs:        set.dirs,
		Files:       set.files,
		Matched:     int64(len(set.items)),
		FailedDirs:  append([]ScanError{}, set.failed...),
		TotalBytes:  set.totalBytes,
		Version:     set.version,
	}
}

func searchExt(name string, isDir bool) string {
	if isDir {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
}

// StartSearch aramayı arka planda başlatır ve hemen döner. Sorgu hatası,
// bilinmeyen kaynak, geçersiz ya da sanal kök etkin aramaya dokunmadan
// reddedilir.
func (m *Manager) StartSearch(ctx context.Context, req SearchRequest) (*SearchSetView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	q, err := CompileSearchQuery(req.Query, req.Aliases)
	if err != nil {
		return nil, err
	}
	src, kind := m.resolveDiffSource(req.SourceKind)
	if src == nil {
		return nil, fmt.Errorf("arama kaynağı bulunamadı: %s", req.SourceKind)
	}
	if isDriveKind(kind) && isSharedWithMeRoot(req.RootPath) {
		return nil, ErrSearchVirtualRoot
	}
	root, err := normalizeDiffRoot(kind, req.RootPath)
	if err != nil {
		return nil, err
	}
	id, err := newDiffID()
	if err != nil {
		return nil, err
	}

	set := &searchSet{
		id:          id,
		createdAt:   time.Now(),
		root:        DiffRoot{SourceKind: req.SourceKind, RootPath: root, Display: root},
		query:       req.Query,
		includeDirs: req.IncludeDirs,
		state:       SearchRunning,
		failed:      []ScanError{},
	}
	rctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})

	s := &m.search
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
	}
	if s.hashCancel != nil {
		s.hashCancel()
		s.hashCancel = nil
	}
	s.set, s.src, s.kind, s.cancel, s.done = set, src, kind, cancel, done
	view := set.view()
	s.mu.Unlock()

	m.emitEvent("nc:search_changed", map[string]interface{}{"id": id, "state": string(SearchRunning)})
	m.diffLog("INFO", i18n.Tf("log_search_001", "NCommander: Arama başladı: %q (%s).", req.Query, root))
	go m.runSearch(rctx, cancel, done, set, src, root, q)
	return view, nil
}

func (m *Manager) runSearch(ctx context.Context, cancel context.CancelFunc, done chan struct{}, set *searchSet, src FileSource, root string, q *CompiledQuery) {
	defer close(done)
	defer cancel()
	s := &m.search

	sink := &ScanSink{
		Discard:            true,
		EnterDuplicateDirs: true,
		Visit: func(_ string, entries []ScanEntry) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.set != set || set.limitHit {
				return
			}
			for _, e := range entries {
				if e.IsDir && !set.includeDirs {
					continue
				}
				if !q.Match(e.RawName) {
					continue
				}
				if len(set.items) >= searchMaxItems {
					set.limitHit = true
					cancel()
					return
				}
				var mt *time.Time
				if e.Mtime != nil {
					t := *e.Mtime
					mt = &t
				}
				set.items = append(set.items, SearchItem{
					ID:        int64(len(set.items) + 1),
					Name:      e.RawName,
					FullPath:  e.FullPath,
					RelPath:   e.RelPath,
					IsDir:     e.IsDir,
					Size:      e.Size,
					Mtime:     mt,
					Ext:       searchExt(e.RawName, e.IsDir),
					DriveID:   e.DriveID,
					MimeType:  e.MimeType,
					Md5:       e.Md5,
					HashState: SearchHashNone,
				})
				if !e.IsDir {
					set.totalBytes += e.Size
				}
				set.version++
			}
		},
		Unreadable: func(rel, reason string) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.set != set {
				return
			}
			set.failed = append(set.failed, ScanError{RelPath: rel, Message: reason})
			set.version++
		},
	}
	progress := func(dirs, files int64) {
		s.mu.Lock()
		if s.set == set {
			set.dirs, set.files = dirs, files
		}
		s.mu.Unlock()
	}

	stopEmit := make(chan struct{})
	emitDone := make(chan struct{})
	go func() {
		defer close(emitDone)
		t := time.NewTicker(searchEmitInterval)
		defer t.Stop()
		var lastVer uint64
		for {
			select {
			case <-stopEmit:
				return
			case <-t.C:
				lastVer = m.emitSearchProgress(set, lastVer)
			}
		}
	}()

	scanner := newSearchTreeScanner(src, func(msg string) { m.diffLog("INFO", msg) })
	_, err := scanner.Scan(WithScanSink(ctx, sink), root, progress)
	close(stopEmit)
	<-emitDone

	s.mu.Lock()
	if s.set != set {
		s.mu.Unlock()
		return
	}
	switch {
	case set.limitHit:
		set.state = SearchLimit
	case err != nil && errors.Is(err, context.Canceled):
		set.state = SearchCancelled
	case err != nil:
		set.state = SearchError
		set.errMsg = err.Error()
	default:
		set.state = SearchDone
	}
	set.version++
	state, matched, id := set.state, len(set.items), set.id
	s.mu.Unlock()

	m.emitSearchProgress(set, 0)
	m.emitEvent("nc:search_changed", map[string]interface{}{"id": id, "state": string(state)})
	if state == SearchError {
		m.diffLog("ERROR", i18n.Tf("log_search_002", "NCommander: Arama başarısız: %v", err))
	} else {
		m.diffLog("INFO", i18n.Tf("log_search_003", "NCommander: Arama bitti (%s): %d sonuç.", string(state), matched))
	}
}

// emitSearchProgress ilerlemeyi yayınlar; sürüm lastVer'den farklıysa
// sonuçların değiştiğini de bildirir. Yeni sürümü döner.
func (m *Manager) emitSearchProgress(set *searchSet, lastVer uint64) uint64 {
	s := &m.search
	s.mu.Lock()
	if s.set != set {
		s.mu.Unlock()
		return lastVer
	}
	p := map[string]interface{}{
		"id": set.id, "dirs": set.dirs, "files": set.files, "matched": len(set.items),
		"failed": len(set.failed), "state": string(set.state),
	}
	ver, state := set.version, set.state
	s.mu.Unlock()
	m.emitEvent("nc:search_progress", p)
	if ver != lastVer && state == SearchRunning {
		m.emitEvent("nc:search_changed", map[string]interface{}{"id": set.id, "state": "items", "version": ver})
	}
	return ver
}

// CancelSearch çalışan aramayı durdurur; bulunanlar kalır.
func (m *Manager) CancelSearch() {
	s := &m.search
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// CurrentSearch etkin aramanın özeti; yoksa nil.
func (m *Manager) CurrentSearch() *SearchSetView {
	s := &m.search
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.set == nil {
		return nil
	}
	return s.set.view()
}

// ClearSearch etkin aramayı iptal eder ve siler.
func (m *Manager) ClearSearch() {
	s := &m.search
	s.mu.Lock()
	if s.cancel != nil {
		s.cancel()
	}
	if s.hashCancel != nil {
		s.hashCancel()
		s.hashCancel = nil
	}
	id := ""
	if s.set != nil {
		id = s.set.id
	}
	s.set, s.src, s.cancel = nil, nil, nil
	s.mu.Unlock()
	if id != "" {
		m.emitEvent("nc:search_changed", map[string]interface{}{"id": id, "state": "cleared"})
	}
}

// searchDoneForTest son başlatılan aramanın bitiş kanalı.
func (m *Manager) searchDoneForTest() <-chan struct{} {
	m.search.mu.Lock()
	defer m.search.mu.Unlock()
	if m.search.done == nil {
		c := make(chan struct{})
		close(c)
		return c
	}
	return m.search.done
}
