package ncommander

// "Aynı mı?" denetimi (tasarım §7.6): aynı ad + aynı boyuttaki dosyalar MD5
// ile karşılaştırılır. Drive sunucu MD5'ini kullanır (indirme yok); yerel
// dosyalar akışla okunur ve sonuç önbelleğe yazılır; uzak kaynaklar
// Download ile belleğe değil doğrudan hasher'a akıtılır.

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/i18n"
)

// ErrSearchRunning arama sürerken yapılamayan bir işlem istendi.
var ErrSearchRunning = errors.New("arama sürerken bu işlem yapılamaz")

// SearchHashPreview "Aynıları bul" onayının verisi.
type SearchHashPreview struct {
	Candidates     int              `json:"candidates"`
	Groups         int              `json:"groups"`
	LocalBytes     int64            `json:"local_bytes"`
	DownloadBytes  int64            `json:"download_bytes"`
	DownloadByKind map[string]int64 `json:"download_by_kind"`
	Unhashable     int              `json:"unhashable"`
}

// searchMD5CachePath yerel MD5 önbelleğinin dosyası (testler değiştirir).
var searchMD5CachePath = func() string { return appdir.Path("search_md5_cache.db") }

const searchHashWorkers = 2

// hashCandidate bir aday dosyanın arama anındaki bilgisi.
type hashCandidate struct {
	id    int64
	path  string
	size  int64
	md5   string // önceden bilinen (Drive ya da önceki denetim)
	known bool   // md5 yeniden okunmadan kullanılabilir
}

type hashPlan struct {
	setID      string
	kind       FileSourceKind
	src        FileSource
	groups     [][]hashCandidate // aynı ad+boyut, en az 2 öğe
	singles    []int64           // tek kalan → different
	unhashable []int64
}

func searchUnhashableMime(mime string) bool {
	return isGoogleWorkspaceNative(mime) && mime != "application/vnd.google-apps.shortcut"
}

// planDuplicatesLocked seçimi ad+boyut gruplarına ayırır. s.mu tutulur.
func (s *searchStore) planDuplicatesLocked(ids []int64) *hashPlan {
	p := &hashPlan{setID: s.set.id, kind: s.kind, src: s.src}
	byKey := map[string][]hashCandidate{}
	var keys []string
	seen := map[int64]bool{}
	for _, id := range ids {
		it := s.itemLocked(id)
		if it == nil || seen[id] || it.OpState == SearchOpMoved || it.OpState == SearchOpDeleted {
			continue
		}
		seen[id] = true
		driveNoMd5 := isDriveKind(s.kind) && it.Md5 == "" && it.Size > 0
		if it.IsDir || searchUnhashableMime(it.MimeType) || driveNoMd5 {
			p.unhashable = append(p.unhashable, id)
			continue
		}
		c := hashCandidate{id: id, path: it.FullPath, size: it.Size, md5: it.Md5}
		c.known = it.Md5 != "" && (isDriveKind(s.kind) || it.HashState == SearchHashSame || it.HashState == SearchHashDifferent)
		key := foldSearchText(it.Name) + "|" + strconv.FormatInt(it.Size, 10)
		if _, ok := byKey[key]; !ok {
			keys = append(keys, key)
		}
		byKey[key] = append(byKey[key], c)
	}
	for _, k := range keys {
		g := byKey[k]
		if len(g) < 2 {
			p.singles = append(p.singles, g[0].id)
			continue
		}
		p.groups = append(p.groups, g)
	}
	return p
}

// resolveHashIDs: ids, yoksa view, o da yoksa setin tümü. s.mu tutulmaz.
func (m *Manager) resolveHashIDs(searchID string, ids []int64, view *SearchView) ([]int64, error) {
	if len(ids) == 0 && view != nil {
		ids = m.SearchResolveIDs(*view)
	}
	s := &m.search
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.set == nil || s.set.id != searchID {
		return nil, errors.New("arama sonucu artık geçerli değil (yeni arama yapıldı)")
	}
	if s.set.state == SearchRunning {
		return nil, ErrSearchRunning
	}
	if len(ids) == 0 && view == nil {
		for _, it := range s.set.items {
			ids = append(ids, it.ID)
		}
	}
	return ids, nil
}

// PreviewFindDuplicates okunacak bayt miktarını hesaplar (G/Ç yapmaz).
func (m *Manager) PreviewFindDuplicates(searchID string, ids []int64, view *SearchView) (*SearchHashPreview, error) {
	ids, err := m.resolveHashIDs(searchID, ids, view)
	if err != nil {
		return nil, err
	}
	s := &m.search
	s.mu.Lock()
	if s.set == nil || s.set.id != searchID {
		s.mu.Unlock()
		return nil, errors.New("arama sonucu artık geçerli değil (yeni arama yapıldı)")
	}
	p := s.planDuplicatesLocked(ids)
	s.mu.Unlock()

	out := &SearchHashPreview{DownloadByKind: map[string]int64{}, Groups: len(p.groups), Unhashable: len(p.unhashable)}
	for _, g := range p.groups {
		out.Candidates += len(g)
		for _, c := range g {
			if c.known || c.size == 0 {
				continue
			}
			if p.kind == SourceLocal {
				out.LocalBytes += c.size
			} else {
				out.DownloadBytes += c.size
				out.DownloadByKind[string(p.kind)] += c.size
			}
		}
	}
	return out, nil
}

// StartFindDuplicates denetimi arka planda başlatır; önceki denetim iptal edilir.
func (m *Manager) StartFindDuplicates(ctx context.Context, searchID string, ids []int64, view *SearchView) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ids, err := m.resolveHashIDs(searchID, ids, view)
	if err != nil {
		return err
	}
	s := &m.search
	s.mu.Lock()
	if s.set == nil || s.set.id != searchID {
		s.mu.Unlock()
		return errors.New("arama sonucu artık geçerli değil (yeni arama yapıldı)")
	}
	if s.hashCancel != nil {
		s.hashCancel()
	}
	p := s.planDuplicatesLocked(ids)
	for _, id := range p.singles {
		it := s.itemLocked(id)
		it.HashState, it.GroupID = SearchHashDifferent, 0
	}
	for _, id := range p.unhashable {
		it := s.itemLocked(id)
		it.HashState, it.GroupID = SearchHashUnhashable, 0
	}
	s.set.version++
	hctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.hashCancel, s.hashDone = cancel, done
	s.mu.Unlock()

	m.emitEvent("nc:search_changed", map[string]interface{}{"id": searchID, "state": "hash"})
	go m.runFindDuplicates(hctx, cancel, done, p)
	return nil
}

// CancelFindDuplicates süren denetimi durdurur; okunmamış öğeler "none" kalır.
func (m *Manager) CancelFindDuplicates() {
	s := &m.search
	s.mu.Lock()
	cancel := s.hashCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *Manager) hashDoneForTest() <-chan struct{} {
	m.search.mu.Lock()
	defer m.search.mu.Unlock()
	if m.search.hashDone == nil {
		c := make(chan struct{})
		close(c)
		return c
	}
	return m.search.hashDone
}

type hashResult struct {
	md5 string
	err bool
}

func (m *Manager) runFindDuplicates(ctx context.Context, cancel context.CancelFunc, done chan struct{}, p *hashPlan) {
	defer close(done)
	defer cancel()

	var cache *md5Cache
	if p.kind == SourceLocal {
		if c, err := openMD5Cache(searchMD5CachePath()); err == nil {
			cache = c
			defer cache.Close()
		} else {
			m.diffLog("WARNING", i18n.Tf("log_search_005", "NCommander: MD5 önbelleği açılamadı: %v", err))
		}
	}

	// İş listesi: bilinmeyen MD5'ler.
	var work []hashCandidate
	total := 0
	for _, g := range p.groups {
		for _, c := range g {
			total++
			if !c.known && c.size > 0 {
				work = append(work, c)
			}
		}
	}
	results := make(map[int64]hashResult, len(work))
	var mu sync.Mutex
	var doneN int
	var bytes int64
	lastEmit := time.Time{}
	emit := func(force bool) {
		mu.Lock()
		if !force && time.Since(lastEmit) < searchEmitInterval {
			mu.Unlock()
			return
		}
		lastEmit = time.Now()
		ev := map[string]interface{}{"id": p.setID, "done": doneN, "total": total, "bytes": bytes}
		mu.Unlock()
		m.emitEvent("nc:search_hash_progress", ev)
	}
	mu.Lock()
	doneN = total - len(work)
	mu.Unlock()
	emit(true)

	jobs := make(chan hashCandidate)
	var wg sync.WaitGroup
	for w := 0; w < searchHashWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c := range jobs {
				sum, ok := m.hashOne(ctx, p, cache, c)
				mu.Lock()
				if ctx.Err() == nil || ok {
					results[c.id] = hashResult{md5: sum, err: !ok}
				}
				doneN++
				bytes += c.size
				mu.Unlock()
				emit(false)
			}
		}()
	}
feed:
	for _, c := range work {
		select {
		case jobs <- c:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	cancelled := ctx.Err() != nil
	emit(true)

	// Sonuçları yaz.
	s := &m.search
	s.mu.Lock()
	if s.set == nil || s.set.id != p.setID {
		s.mu.Unlock()
		return
	}
	for _, g := range p.groups {
		byMd5 := map[string][]int64{}
		var order []string
		pending := false
		for _, c := range g {
			sum := c.md5
			if c.size == 0 {
				sum = "d41d8cd98f00b204e9800998ecf8427e" // boş içerik
			} else if !c.known {
				r, ok := results[c.id]
				if !ok {
					pending = true // iptal: okunmadı
					continue
				}
				it := s.itemLocked(c.id)
				if r.err {
					it.HashState, it.GroupID = SearchHashError, 0
					continue
				}
				sum = r.md5
				it.Md5 = sum
			}
			if _, ok := byMd5[sum]; !ok {
				order = append(order, sum)
			}
			byMd5[sum] = append(byMd5[sum], c.id)
		}
		for _, sum := range order {
			members := byMd5[sum]
			if len(members) < 2 {
				if pending {
					continue // eşi henüz okunmadı: karar verilemez
				}
				it := s.itemLocked(members[0])
				it.HashState, it.GroupID = SearchHashDifferent, 0
				continue
			}
			s.set.nextGroupID++
			gid := s.set.nextGroupID
			for _, id := range members {
				it := s.itemLocked(id)
				it.HashState, it.GroupID = SearchHashSame, gid
			}
		}
	}
	s.set.version++
	if s.hashDone == done {
		s.hashCancel = nil
	}
	s.mu.Unlock()
	state := "hash_done"
	if cancelled {
		state = "hash_cancelled"
	}
	m.emitEvent("nc:search_changed", map[string]interface{}{"id": p.setID, "state": state})
}

// hashOne bir dosyanın MD5'ini okur; boyut aramadan beri değiştiyse false.
func (m *Manager) hashOne(ctx context.Context, p *hashPlan, cache *md5Cache, c hashCandidate) (string, bool) {
	if ctx.Err() != nil {
		return "", false
	}
	st, err := p.src.Stat(ctx, c.path)
	if err != nil || st == nil || st.IsDir || st.Size != c.size {
		return "", false
	}
	var mtimeNs int64
	if st.ModifiedUtc != nil {
		mtimeNs = st.ModifiedUtc.UnixNano()
	}
	if cache != nil && mtimeNs != 0 {
		if sum, ok := cache.Get(c.path, c.size, mtimeNs); ok {
			return sum, true
		}
	}
	h := newContentHasher()
	if err := p.src.Download(ctx, c.path, h, nil); err != nil || h.n != c.size {
		return "", false
	}
	sum := h.sumHex()
	if cache != nil && mtimeNs != 0 {
		_ = cache.Put(c.path, c.size, mtimeNs, sum)
	}
	return sum, true
}

// SelectAllButOne her "aynı" grubunda birini bırakıp diğerlerinin kimliklerini
// döner. keep: shortest_path | oldest | newest; eşitlikte küçük kimlik kalır.
// groupIDs boşsa tüm gruplar.
func (m *Manager) SelectAllButOne(searchID string, groupIDs []int, keep string) []int64 {
	s := &m.search
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []int64{}
	if s.set == nil || s.set.id != searchID {
		return out
	}
	want := map[int]bool{}
	for _, g := range groupIDs {
		want[g] = true
	}
	groups := map[int][]*SearchItem{}
	var order []int
	for i := range s.set.items {
		it := &s.set.items[i]
		if it.GroupID == 0 || it.HashState != SearchHashSame || it.OpState == SearchOpMoved || it.OpState == SearchOpDeleted {
			continue
		}
		if len(want) > 0 && !want[it.GroupID] {
			continue
		}
		if _, ok := groups[it.GroupID]; !ok {
			order = append(order, it.GroupID)
		}
		groups[it.GroupID] = append(groups[it.GroupID], it)
	}
	mtime := func(it *SearchItem) int64 {
		if it.Mtime == nil {
			return 0
		}
		return it.Mtime.UnixNano()
	}
	better := func(a, b *SearchItem) bool { // a, b'nin yerine tutulmalı mı
		switch keep {
		case "oldest":
			if mtime(a) != mtime(b) {
				return mtime(a) < mtime(b)
			}
		case "newest":
			if mtime(a) != mtime(b) {
				return mtime(a) > mtime(b)
			}
		default: // shortest_path
			if len(a.FullPath) != len(b.FullPath) {
				return len(a.FullPath) < len(b.FullPath)
			}
		}
		return a.ID < b.ID
	}
	for _, g := range order {
		members := groups[g]
		if len(members) < 2 {
			continue
		}
		kept := members[0]
		for _, it := range members[1:] {
			if better(it, kept) {
				kept = it
			}
		}
		// Entries sharing a DriveID are one Drive file listed under several
		// parents: trashing any of them trashes the kept one too. Never
		// select the kept file, and select one entry per other file.
		picked := map[string]bool{}
		for _, it := range members {
			if it == kept {
				continue
			}
			if it.DriveID != "" {
				if it.DriveID == kept.DriveID || picked[it.DriveID] {
					continue
				}
				picked[it.DriveID] = true
			}
			out = append(out, it.ID)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
