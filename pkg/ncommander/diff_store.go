package ncommander

// Görev 8: tek etkin fark listesi (DiffSet) deposu (§7.1), panel işaretleri
// (§10.1), öğe kilitleri (§12.5) ve eskime (§10.3).
//
// Kilit sırası: diffStore.mu → Manager.mu (GetSource, emitEvent) →
// TransferEngine.mu / QueueDB.mu. Ayrıca diffStore.mu → (sourceIdentity'nin
// varsayılan Drive hesabı çözücüsü üzerinden) App.stateMu →
// AccountManager.mu; bu App kilitlerini tutarken depoya giren bir yol yoktur. Motor kancaları (iş kuyruğa alındı / bitti)
// motorun kilidi bırakılmış hâlde çağrılır; böylece StartDiffJob depo
// kilidini tutarken iş başlatabilir.

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/i18n"
)

// DiffSetView ön yüze giden fark listesi özeti (öğeler DiffItems ile sayfalı
// okunur).
type DiffSetView struct {
	ID          string      `json:"id"`
	CreatedAt   time.Time   `json:"created_at"`
	Left        DiffRoot    `json:"left"`
	Right       DiffRoot    `json:"right"`
	ProfileName string      `json:"profile_name"`
	State       DiffState   `json:"state"`
	Summary     DiffSummary `json:"summary"`
	ScanErrors  []ScanError `json:"scan_errors"`
}

// DiffItemsPage DiffItems'ın bir sayfası (RelPath sırasıyla).
type DiffItemsPage struct {
	Items  []DiffItem `json:"items"`
	Total  int        `json:"total"`
	Offset int        `json:"offset"`
}

const (
	diffItemsPageDefault = 500
	diffItemsPageMax     = 5000
	// diffContainsMark: iki tarafta olan ve altında işlem yapılabilir fark
	// bulunan klasörün panel işareti.
	diffContainsMark = "contains"
)

var (
	errDiffStale     = errors.New("karşılaştırma eski, yeniden karşılaştırın")
	errDiffNone      = errors.New("etkin bir karşılaştırma yok")
	errDiffComparing = errors.New("bir karşılaştırma zaten sürüyor")
)

// diffStore Manager'ın tek etkin DiffSet'i ve ondan (ya da kökleriyle
// çakışan başka işlerden) gelen kilitler.
type diffStore struct {
	mu    sync.Mutex
	set   *DiffSet
	srcs  [2]FileSource // set kenarlarının kaynakları (çözülemediyse nil)
	kinds [2]FileSourceKind
	index map[string]int // RelPath → set.Items sırası

	comparing     bool
	compareCancel context.CancelFunc
	compareSrcs   [2]FileSource
	compareRoots  [2]DiffRoot
	scanMutated   bool // tarama sürerken köklerde değişiklik oldu
	// compareJobs: tarama başlarken bitmemiş olan ve karşılaştırılan
	// köklere dokunan işler; biri tarama sürerken biterse sonuç eskidir
	// (tarayıcı işin etkisini yarım görmüş olabilir).
	compareJobs map[string]bool
	// badFilterLogged: DiffItems'a gelen bilinmeyen süzgeçler (bir kez
	// loglanır).
	badFilterLogged map[string]bool
	gen             uint64 // ClearDiff her çağrıda artırır

	// jobs: kilit tutan (ya da tutabilecek) kuyruk işleri; iş bitince
	// (SetJobFinishedHook) silinir.
	jobs map[string]*diffJob
	// locks: geçerli set için göreli yol → iş kimliği; lockAnc: kilitli bir
	// yolun her atası → (bir) iş kimliği. Bir öğe kendisi, bir atası ya da
	// bir torunu kilitliyse kilitlidir.
	locks   map[string]string
	lockAnc map[string]string
}

// diffJob kilit tutan bir kuyruk işi. setID: işin üretildiği fark listesi
// ("" = fark listesinden gelmeyen, kökleri set ile çakışan iş).
type diffJob struct {
	id       string
	setID    string
	op       OperationType
	srcFs    FileSource
	tgtFs    FileSource
	srcKind  string // GetSource türü ("local", "gdrive:<hesap>", "profile:<id>" …)
	tgtKind  string
	srcPaths []string // işin dokunduğu kaynak yolları
	tgtPaths []string // işin yazacağı hedef yolları
	items    []diffJobItem
}

// diffJobItem fark listesi işinin bir öğesi.
type diffJobItem struct {
	rel   string
	path  string // kaynak taraftaki tam yol
	isDir bool
}

func diffSideIndex(s DiffSide) int {
	if s == DiffSideRight {
		return 1
	}
	return 0
}

// diffGuessKind bir kaynak türü dizgisinden (çözülemediğinde) dosya kaynağı
// türünü tahmin eder; bilinmiyorsa "".
func diffGuessKind(kind string) FileSourceKind {
	k := strings.ToLower(strings.TrimSpace(kind))
	if i := strings.IndexByte(k, ':'); i >= 0 {
		k = k[:i]
	}
	switch FileSourceKind(k) {
	case SourceLocal, SourceGDrive, SourceGDriveLink, SourceDropbox, SourceFTP, SourceSFTP, SourceNCShare:
		return FileSourceKind(k)
	}
	return ""
}

// resolveDiffSource bir kaynak türü dizgisinin kaynağını ve türünü döner.
// Depo kilidi tutulurken çağrılabilir (yalnızca Manager.mu okunur).
func (m *Manager) resolveDiffSource(kind string) (FileSource, FileSourceKind) {
	src, err := m.GetSource(kind)
	if err != nil || src == nil {
		return nil, diffGuessKind(kind)
	}
	return src, src.Kind()
}

func (m *Manager) diffLog(level, msg string) {
	m.mu.RLock()
	logger := m.logger
	m.mu.RUnlock()
	if logger != nil {
		logger(level, msg)
	}
}

// diffChange: depo kilidi bırakıldıktan sonra yayılacak nc:diff_changed.
type diffChange struct {
	id    string
	state DiffState
}

func (m *Manager) emitDiffChanges(ch []diffChange) {
	for _, c := range ch {
		m.emitEvent("nc:diff_changed", map[string]interface{}{"id": c.id, "state": string(c.state)})
	}
}

// ---------------------------------------------------------------------------
// Karşılaştırma ve görünüm

// StartDiffCompare iki kökü karşılaştırır ve sonucu tek etkin DiffSet olarak
// saklar (eskisinin yerini alır). Tarama sürerken ikinci bir karşılaştırma
// reddedilir; kuyruk işleri çalışmaya devam eder. Her durum değişikliğinde
// "nc:diff_changed" {id, state} yayılır.
func (m *Manager) StartDiffCompare(ctx context.Context, req DiffCompareRequest) (*DiffSetView, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	placeholderID, err := newDiffID()
	if err != nil {
		return nil, err
	}
	lsrc, lk := m.resolveDiffSource(req.LeftKind)
	rsrc, rk := m.resolveDiffSource(req.RightKind)
	// Kökler kaynak türünün kurallarıyla normalize edilir; DiffRoot (ön yüz,
	// işler, eskime denetimi) bu değeri saklar. Geçersiz kök etkin listeye
	// dokunmadan reddedilir.
	if req, err = normalizeDiffRequest(req, lk, rk); err != nil {
		return nil, err
	}

	s := &m.diff
	s.mu.Lock()
	if s.comparing {
		s.mu.Unlock()
		return nil, errDiffComparing
	}
	cctx, cancel := context.WithCancel(ctx)
	s.comparing = true
	s.compareCancel = cancel
	s.compareSrcs = [2]FileSource{lsrc, rsrc}
	s.compareRoots = [2]DiffRoot{
		{SourceKind: req.LeftKind, RootPath: req.LeftPath, Display: req.LeftPath},
		{SourceKind: req.RightKind, RootPath: req.RightPath, Display: req.RightPath},
	}
	s.scanMutated = false
	s.compareJobs = m.compareJobsLocked()
	gen := s.gen
	placeholder := &DiffSet{
		ID:         placeholderID,
		CreatedAt:  time.Now(),
		Left:       s.compareRoots[0],
		Right:      s.compareRoots[1],
		State:      DiffStateScanning,
		Summary:    DiffSummary{Counts: map[DiffStatus]int64{}, Bytes: map[DiffStatus]int64{}},
		ScanErrors: []ScanError{},
	}
	m.installDiffSetLocked(placeholder)
	s.mu.Unlock()
	m.emitDiffChanges([]diffChange{{placeholderID, DiffStateScanning}})

	ds, runErr := m.RunDiffCompare(cctx, req)
	cancel()
	if h := testHookAfterDiffScan.Load(); h != nil {
		(*h)()
	}

	s.mu.Lock()
	s.comparing = false
	s.compareCancel = nil
	mutated := s.scanMutated
	s.scanMutated = false
	s.compareJobs = nil
	if gen != s.gen || s.set != placeholder {
		// ClearDiff çağrıldı: sonuç atılır.
		s.mu.Unlock()
		if runErr != nil {
			return nil, runErr
		}
		return nil, errors.New("karşılaştırma temizlendi")
	}
	if runErr != nil {
		if errors.Is(runErr, context.Canceled) {
			placeholder.State = DiffStateCancelled
		} else {
			placeholder.State = DiffStateFailed
		}
		ch := []diffChange{{placeholder.ID, placeholder.State}}
		s.mu.Unlock()
		m.emitDiffChanges(ch)
		return nil, runErr
	}
	if mutated {
		ds.State = DiffStateStale
		m.diffLog("WARNING", i18n.Tf("log_diff_016", "NCommander: Karşılaştırma sürerken karşılaştırılan klasörlerde değişiklik yapıldı; sonuç eski olarak işaretlendi (%s ↔ %s).", req.LeftPath, req.RightPath))
	}
	m.installDiffSetLocked(ds)
	view := diffViewOf(ds)
	s.mu.Unlock()
	m.emitDiffChanges([]diffChange{{ds.ID, ds.State}})
	m.diffLog("INFO", i18n.Tf("log_diff_017", "NCommander: Karşılaştırma tamamlandı: %d fark, %d aynı dosya (%s ↔ %s).", len(ds.Items), ds.Summary.SameFiles, req.LeftPath, req.RightPath))
	return view, nil
}

// CancelDiffCompare çalışan karşılaştırmayı iptal eder (DiffSet cancelled olur).
func (m *Manager) CancelDiffCompare() {
	s := &m.diff
	s.mu.Lock()
	cancel := s.compareCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// CurrentDiff etkin fark listesinin özeti; yoksa nil.
func (m *Manager) CurrentDiff() *DiffSetView {
	s := &m.diff
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.set == nil {
		return nil
	}
	return diffViewOf(s.set)
}

// ClearDiff fark listesini kaldırır (çalışan karşılaştırma iptal edilir).
// Kuyruktaki işler sürer; kilit kayıtları işler bitince düşer.
func (m *Manager) ClearDiff() {
	s := &m.diff
	s.mu.Lock()
	cancel := s.compareCancel
	s.gen++
	var ch []diffChange
	if s.set != nil {
		ch = append(ch, diffChange{s.set.ID, DiffStateCleared})
	}
	s.set = nil
	s.index = nil
	s.srcs = [2]FileSource{}
	s.kinds = [2]FileSourceKind{}
	s.locks = nil
	s.lockAnc = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.emitDiffChanges(ch)
}

func diffViewOf(ds *DiffSet) *DiffSetView {
	errs := ds.ScanErrors
	if errs == nil {
		errs = []ScanError{}
	}
	return &DiffSetView{
		ID:          ds.ID,
		CreatedAt:   ds.CreatedAt,
		Left:        ds.Left,
		Right:       ds.Right,
		ProfileName: ds.Profile.Name,
		State:       ds.State,
		Summary:     copyDiffSummary(ds.Summary),
		ScanErrors:  append([]ScanError(nil), errs...),
	}
}

func copyDiffSummary(s DiffSummary) DiffSummary {
	out := s
	out.Counts = make(map[DiffStatus]int64, len(s.Counts))
	for k, v := range s.Counts {
		out.Counts[k] = v
	}
	out.Bytes = make(map[DiffStatus]int64, len(s.Bytes))
	for k, v := range s.Bytes {
		out.Bytes[k] = v
	}
	return out
}

// testHookAfterDiffScan (yalnızca testler): tarama bitti, sonuç henüz
// kurulmadı — bir işin tarama sırasında bitmesini canlandırmak için.
var testHookAfterDiffScan atomic.Pointer[func()]

// installDiffSetLocked ds'yi etkin set yapar: öğeleri RelPath'e göre sıralar,
// kenar kaynaklarını çözer ve hâlâ süren işlerin (önceki setten ya da
// motorda bekleyen başka işlerin) dokunduğu yolları yeni sette kilitler.
func (m *Manager) installDiffSetLocked(ds *DiffSet) {
	s := &m.diff
	sort.SliceStable(ds.Items, func(i, j int) bool { return ds.Items[i].RelPath < ds.Items[j].RelPath })
	if ds.SameFilesPerDir == nil {
		ds.SameFilesPerDir = map[DiffSide]map[string]int64{}
	}
	if ds.ChildCount == nil {
		ds.ChildCount = map[DiffSide]map[string]int64{}
	}
	s.set = ds
	s.rebuildIndexLocked()
	for i, r := range [2]DiffRoot{ds.Left, ds.Right} {
		s.srcs[i], s.kinds[i] = m.resolveDiffSource(r.SourceKind)
	}
	s.locks = map[string]string{}
	if s.jobs == nil {
		s.jobs = map[string]*diffJob{}
	}
	if ds.State != DiffStateScanning {
		for _, tj := range m.transferEngine.unfinishedJobs() {
			if _, known := s.jobs[tj.ID]; known {
				continue
			}
			j := foreignDiffJob(tj)
			if m.lockJobPathsLocked(j) {
				s.jobs[j.id] = j
			}
		}
		for _, j := range s.jobs {
			m.lockJobPathsLocked(j)
		}
	}
	s.rebuildLockAncLocked()
}

func (s *diffStore) rebuildIndexLocked() {
	s.index = make(map[string]int, len(s.set.Items))
	for i, it := range s.set.Items {
		s.index[it.RelPath] = i
	}
}

// foreignDiffJob fark listesinden gelmeyen bir motor işinin dokunduğu yollar.
func foreignDiffJob(tj TransferJob) *diffJob {
	j := &diffJob{id: tj.ID, op: tj.Op, srcFs: tj.SrcFs, tgtFs: tj.TgtFs}
	j.srcPaths, j.tgtPaths = transferJobPaths(tj)
	return j
}

// transferJobPaths bir işin kaynak öğe yolları ve (kopyalama/taşımada)
// hedefte yazacağı yollar.
func transferJobPaths(tj TransferJob) (src, tgt []string) {
	details := tj.ItemsDetail
	if len(details) == 0 {
		details = detailsForPaths(tj.Items)
	}
	for _, d := range details {
		if strings.TrimSpace(d.Path) == "" || strings.HasPrefix(d.Path, "id:") {
			continue
		}
		src = append(src, d.Path)
		if tj.TgtFs != nil && tj.Op != OpDelete {
			name := d.TargetName
			if name == "" {
				name = d.Name
			}
			if name == "" {
				name = extractBaseName(d.Path)
			}
			k := tj.TgtFs.Kind()
			tgt = append(tgt, joinPath(k, itemTargetDir(k, tj.TargetDir, d.RelTarget), targetChildName(k, name)))
		}
	}
	return src, tgt
}

// SetDefaultGDriveAccountResolver: fn returns the account ID behind the
// default Drive source ("gdrive"); used to recognize "gdrive" and
// "gdrive:<id>" as the same Drive.
func (m *Manager) SetDefaultGDriveAccountResolver(fn func() string) {
	m.mu.Lock()
	m.defaultGDriveAccount = fn
	m.mu.Unlock()
}

// sourceIdentity kaynağın kimliği: Drive'da tür ailesi + hesap kimliği
// (varsayılan kaynak için varsayılan hesap; paylaşım bağlantısı kaynakları
// kendi örnekleridir). Diğer kaynaklar için "" (örnek eşitliği kullanılır).
func (m *Manager) sourceIdentity(fs FileSource) string {
	g, ok := fs.(*GDriveFileSource)
	if !ok || g == nil {
		return ""
	}
	if g.isScopedLink() {
		return fmt.Sprintf("gdrive_link:%p", g)
	}
	acc := strings.TrimSpace(g.AccountID())
	if acc == "" || strings.EqualFold(acc, "default") {
		m.mu.RLock()
		resolve := m.defaultGDriveAccount
		m.mu.RUnlock()
		acc = ""
		if resolve != nil {
			acc = strings.TrimSpace(resolve())
		}
	}
	if acc == "" {
		return fmt.Sprintf("gdrive:%p", g)
	}
	return "gdrive:" + strings.ToLower(acc)
}

// sameSource a ve b aynı kaynak mı: aynı örnek ya da aynı Drive hesabı.
func (m *Manager) sameSource(a, b FileSource) bool {
	if diffSameSource(a, b) {
		return true
	}
	ia := m.sourceIdentity(a)
	return ia != "" && ia == m.sourceIdentity(b)
}

// sameDiffSource fs/kind, roots[i] kenarının kaynağı mı? Kaynaklar
// çözülebiliyorsa kimlikleriyle (sameSource: aynı Drive hesabının farklı
// örnekleri de aynıdır), değilse tür dizgisiyle (büyük/küçük harf duyarsız)
// karşılaştırılır.
func (m *Manager) sameDiffSource(fs FileSource, kind string, i int, roots [2]DiffRoot, srcs [2]FileSource) bool {
	if fs != nil && srcs[i] != nil {
		return m.sameSource(fs, srcs[i])
	}
	return kind != "" && strings.EqualFold(strings.TrimSpace(kind), strings.TrimSpace(roots[i].SourceKind))
}

// pathsTouchRoots paths'ten biri (fs/kind kaynağında) köklerden birinin
// kendisi, altı ya da atası mı?
func (m *Manager) pathsTouchRoots(fs FileSource, kind string, paths []string, roots [2]DiffRoot, srcs [2]FileSource, kinds [2]FileSourceKind) bool {
	for i := range roots {
		if !m.sameDiffSource(fs, kind, i, roots, srcs) {
			continue
		}
		for _, p := range paths {
			if strings.TrimSpace(p) == "" || strings.HasPrefix(p, "id:") {
				continue
			}
			if _, ok := relPathFor(kinds[i], roots[i].RootPath, p); ok {
				return true
			}
			if _, ok := relPathFor(kinds[i], p, roots[i].RootPath); ok {
				return true
			}
		}
	}
	return false
}

// compareKindsLocked süren karşılaştırmanın kenar türleri.
func (s *diffStore) compareKindsLocked() [2]FileSourceKind {
	kinds := [2]FileSourceKind{}
	for i, src := range s.compareSrcs {
		if src != nil {
			kinds[i] = src.Kind()
		} else {
			kinds[i] = diffGuessKind(s.compareRoots[i].SourceKind)
		}
	}
	return kinds
}

// compareJobsLocked tarama başlarken bitmemiş (motorda çalışan/bekleyen ya da
// kayıtlı) ve karşılaştırılacak köklere dokunan işler.
func (m *Manager) compareJobsLocked() map[string]bool {
	s := &m.diff
	kinds := s.compareKindsLocked()
	out := map[string]bool{}
	check := func(j *diffJob) {
		if m.pathsTouchRoots(j.srcFs, j.srcKind, j.srcPaths, s.compareRoots, s.compareSrcs, kinds) ||
			m.pathsTouchRoots(j.tgtFs, j.tgtKind, j.tgtPaths, s.compareRoots, s.compareSrcs, kinds) {
			out[j.id] = true
		}
	}
	for _, tj := range m.transferEngine.unfinishedJobs() {
		check(foreignDiffJob(tj))
	}
	for _, j := range s.jobs {
		check(j)
	}
	return out
}

func (s *diffStore) rootsLocked() [2]DiffRoot {
	return [2]DiffRoot{s.set.Left, s.set.Right}
}

// lockJobPathsLocked işin yollarından setin kökleri altına düşenleri işe
// kilitler; en az biri düştüyse true. Fark listesi işlerinin öğeleri ayrıca
// doğrudan göreli yollarıyla kilitlenir.
func (m *Manager) lockJobPathsLocked(j *diffJob) bool {
	s := &m.diff
	if s.set == nil {
		return false
	}
	any := false
	if j.setID != "" && j.setID == s.set.ID {
		for _, it := range j.items {
			s.locks[it.rel] = j.id
			any = true
		}
	}
	roots := s.rootsLocked()
	lock := func(fs FileSource, kind string, paths []string) {
		for i := range roots {
			if !m.sameDiffSource(fs, kind, i, roots, s.srcs) {
				continue
			}
			for _, p := range paths {
				if rel, ok := relPathFor(s.kinds[i], roots[i].RootPath, p); ok {
					s.locks[normName(rel)] = j.id
					any = true
				} else if _, ok := relPathFor(s.kinds[i], p, roots[i].RootPath); ok {
					// İş kökün bir atasına dokunuyor: her şey kilitli.
					s.locks[""] = j.id
					any = true
				}
			}
		}
	}
	lock(j.srcFs, j.srcKind, j.srcPaths)
	lock(j.tgtFs, j.tgtKind, j.tgtPaths)
	return any
}

func (s *diffStore) rebuildLockAncLocked() {
	s.lockAnc = make(map[string]string, len(s.locks))
	for rel, id := range s.locks {
		for i := strings.LastIndexByte(rel, '/'); i > 0; i = strings.LastIndexByte(rel[:i], '/') {
			s.lockAnc[rel[:i]] = id
		}
		if rel != "" {
			s.lockAnc[""] = id
		}
	}
}

// lockOwnerLocked rel'i kilitleyen iş: kendisi, bir atası ya da bir torunu
// kilitliyse o işin kimliği; değilse "".
func (s *diffStore) lockOwnerLocked(rel string) string {
	if len(s.locks) == 0 {
		return ""
	}
	if id, ok := s.locks[rel]; ok {
		return id
	}
	if id, ok := s.locks[""]; ok {
		return id
	}
	for i := strings.LastIndexByte(rel, '/'); i > 0; i = strings.LastIndexByte(rel[:i], '/') {
		if id, ok := s.locks[rel[:i]]; ok {
			return id
		}
	}
	return s.lockAnc[rel]
}

func (s *diffStore) itemCopyLocked(i int) DiffItem {
	it := s.set.Items[i]
	it.LockedBy = s.lockOwnerLocked(it.RelPath)
	return it
}

// DiffDirMarks bir taraftaki klasörün doğrudan çocuklarının işaretleri: ad →
// durum, ya da altında işlem yapılabilir fark olan (iki tarafta bulunan)
// klasör için "contains". Adlar NFC'dir. dirPath o tarafın kökü altında
// değilse boş harita.
func (m *Manager) DiffDirMarks(side DiffSide, dirPath string) map[string]string {
	out := map[string]string{}
	if side != DiffSideLeft && side != DiffSideRight {
		return out
	}
	s := &m.diff
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.set == nil || s.set.State == DiffStateScanning {
		return out
	}
	i := diffSideIndex(side)
	rel, ok := relPathFor(s.kinds[i], s.rootsLocked()[i].RootPath, dirPath)
	if !ok {
		return out
	}
	rel = normName(rel)
	prefix := ""
	if rel != "" {
		prefix = rel + "/"
	}
	for _, it := range s.set.Items {
		if !strings.HasPrefix(it.RelPath, prefix) {
			continue
		}
		rest := it.RelPath[len(prefix):]
		if rest == "" {
			continue
		}
		if j := strings.IndexByte(rest, '/'); j >= 0 {
			if it.Status.Actionable() {
				if _, set := out[rest[:j]]; !set {
					out[rest[:j]] = diffContainsMark
				}
			}
			continue
		}
		if diffMetaFor(&it, side) != nil {
			out[rest] = string(it.Status)
		}
	}
	return out
}

func diffMetaFor(it *DiffItem, side DiffSide) *DiffMeta {
	if side == DiffSideRight {
		return it.Right
	}
	return it.Left
}

// DiffItems fark öğelerinin bir sayfası. filter: all | left_only | right_only
// | modified | conflict | blocked (işlem yapılamayanlar).
func (m *Manager) DiffItems(filter string, offset, limit int) DiffItemsPage {
	page := DiffItemsPage{Items: []DiffItem{}, Offset: offset}
	if offset < 0 {
		offset = 0
		page.Offset = 0
	}
	if limit <= 0 {
		limit = diffItemsPageDefault
	}
	if limit > diffItemsPageMax {
		limit = diffItemsPageMax
	}
	var match func(DiffStatus) bool
	switch strings.TrimSpace(filter) {
	case "", "all":
		match = func(DiffStatus) bool { return true }
	case "blocked":
		match = func(st DiffStatus) bool { return !st.Actionable() }
	case string(DiffLeftOnly), string(DiffRightOnly), string(DiffModified), string(DiffConflict):
		want := DiffStatus(strings.TrimSpace(filter))
		match = func(st DiffStatus) bool { return st == want }
	default:
		m.diff.mu.Lock()
		first := !m.diff.badFilterLogged[filter]
		if first {
			if m.diff.badFilterLogged == nil {
				m.diff.badFilterLogged = map[string]bool{}
			}
			m.diff.badFilterLogged[filter] = true
		}
		m.diff.mu.Unlock()
		if first {
			m.diffLog("WARNING", i18n.Tf("log_diff_024", "NCommander: Bilinmeyen fark listesi süzgeci: %q (boş sayfa döndü).", filter))
		}
		return page
	}
	s := &m.diff
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.set == nil {
		return page
	}
	for i := range s.set.Items {
		if !match(s.set.Items[i].Status) {
			continue
		}
		if page.Total >= offset && len(page.Items) < limit {
			page.Items = append(page.Items, s.itemCopyLocked(i))
		}
		page.Total++
	}
	return page
}

// ---------------------------------------------------------------------------
// Eskime

// NoteMutation: NCommander'da elle yapılan bir değişiklik (kopyalama hedefi,
// taşıma, silme, yeniden adlandırma, klasör oluşturma, içerik kaydetme).
// Yol aynı kaynakta bir DiffSet kökünün altındaysa (ya da kökün kendisi veya
// bir atasıysa) liste eskir (stale) ve "nc:diff_changed" yayılır. Fark
// listesi işleri bunu çağırmaz: onların etkisini iş bitiş kancası işler.
func (m *Manager) NoteMutation(sourceKind, p string) {
	if m == nil || strings.TrimSpace(p) == "" {
		return
	}
	p = selectedItem(p).Path
	fs, _ := m.resolveDiffSource(sourceKind)
	s := &m.diff
	s.mu.Lock()
	ch := m.noteMutationLocked(fs, sourceKind, []string{p})
	s.mu.Unlock()
	m.emitDiffChanges(ch)
}

// NoteMutationChild NoteMutation(dir altındaki name) — yol, kaynağın yol
// kurallarıyla birleştirilir.
func (m *Manager) NoteMutationChild(sourceKind, dir, name string) {
	if m == nil {
		return
	}
	_, kind := m.resolveDiffSource(sourceKind)
	m.NoteMutation(sourceKind, joinPath(kind, dir, name))
}

// NoteTransferMutation bir NC kopyalama/taşıma işinin değiştireceği yollar:
// hedefte her öğenin yeni yolu, taşımada ayrıca kaynak öğeler.
func (m *Manager) NoteTransferMutation(op OperationType, srcKind string, items []string, tgtKind, targetDir string) {
	if m == nil {
		return
	}
	_, tk := m.resolveDiffSource(tgtKind)
	for _, it := range items {
		if strings.TrimSpace(it) == "" {
			continue
		}
		m.NoteMutation(tgtKind, joinPath(tk, targetDir, targetChildName(tk, extractBaseName(selectedItem(it).Path))))
		if op == OpMove {
			m.NoteMutation(srcKind, it)
		}
	}
}

// noteMutationLocked yolları etkin sete (ve süren taramanın köklerine) karşı
// denetler; set eskidiyse yayılacak değişikliği döner.
func (m *Manager) noteMutationLocked(fs FileSource, kind string, paths []string) []diffChange {
	s := &m.diff
	if s.comparing && !s.scanMutated {
		if m.pathsTouchRoots(fs, kind, paths, s.compareRoots, s.compareSrcs, s.compareKindsLocked()) {
			s.scanMutated = true
		}
	}
	if s.set == nil || s.set.State != DiffStateReady {
		return nil
	}
	if !m.pathsTouchRoots(fs, kind, paths, s.rootsLocked(), s.srcs, s.kinds) {
		return nil
	}
	s.set.State = DiffStateStale
	m.diffLog("INFO", i18n.Tf("log_diff_018", "NCommander: Karşılaştırılan klasörlerde değişiklik yapıldı; fark listesi eskidi, yeniden karşılaştırın (%s).", strings.Join(paths, ", ")))
	return []diffChange{{s.set.ID, DiffStateStale}}
}

// ---------------------------------------------------------------------------
// İş kancaları

// diffJobQueued motor kancası: her yeni (ya da devam ettirilen) işte çağrılır.
// Fark listesi işleri (DiffID dolu) StartDiffJob'da kaydedilir; burada depo
// kilidi alınmaz (StartDiffJob onu tutarken iş başlatır). Devam ettirilen
// kayıtlı bir iş yeni kimliğine taşınır; diğer işler köklere dokunuyorsa
// NoteMutation gibi listeyi eskitir (yeniden deneme, kurtarılan iş …).
func (m *Manager) diffJobQueued(job TransferJob, replacesJobID string) {
	if job.DiffID != "" {
		return
	}
	s := &m.diff
	s.mu.Lock()
	if replacesJobID != "" {
		if j := s.jobs[replacesJobID]; j != nil {
			delete(s.jobs, replacesJobID)
			j.id = job.ID
			s.jobs[job.ID] = j
			if s.compareJobs[replacesJobID] {
				s.compareJobs[job.ID] = true
			}
			for rel, id := range s.locks {
				if id == replacesJobID {
					s.locks[rel] = job.ID
				}
			}
			s.rebuildLockAncLocked()
			s.mu.Unlock()
			return
		}
	}
	src, tgt := transferJobPaths(job)
	var ch []diffChange
	if job.Op == OpMove || job.Op == OpDelete {
		ch = append(ch, m.noteMutationLocked(job.SrcFs, "", src)...)
	}
	if job.TgtFs != nil {
		ch = append(ch, m.noteMutationLocked(job.TgtFs, "", tgt)...)
	}
	s.mu.Unlock()
	m.emitDiffChanges(ch)
}

// diffJobFinished motor kancası: iş bitti (COMPLETED, FAILED, CANCELLED).
// Kilitleri kalkar. Bu setten üretilmiş bir işse COMPLETED kaydı olan dosya
// öğeleri ve hiçbir torunu başarısız/atlanmış olmayan (iş tamamlanmış)
// klasör öğeleri listeden düşer; yarım kalmış bir klasör öğesi listeyi
// eskitir. Başka bir iş (önceki set ya da elle başlatılmış) kökleri
// değiştirmiş olacağından liste eskir.
func (m *Manager) diffJobFinished(jobID, status string) {
	s := &m.diff
	s.mu.Lock()
	if s.comparing && s.compareJobs[jobID] {
		// Bu iş tarama sürerken bitti: tarayıcı etkisini görmemiş ya da
		// yarım görmüş olabilir; sonuç eski kurulur.
		s.scanMutated = true
	}
	j := s.jobs[jobID]
	if j == nil {
		s.mu.Unlock()
		return
	}
	delete(s.jobs, jobID)
	affected := false
	for rel, id := range s.locks {
		if id == jobID {
			delete(s.locks, rel)
			affected = true
		}
	}
	if !affected || s.set == nil {
		s.mu.Unlock()
		return
	}
	s.rebuildLockAncLocked()
	set := s.set
	if j.setID != "" && j.setID == set.ID {
		removed, partial := m.applyDiffJobResultLocked(j, status)
		if partial && set.State == DiffStateReady {
			set.State = DiffStateStale
			m.diffLog("WARNING", i18n.Tf("log_diff_019", "NCommander: Fark listesi işi (%s, %s) bir klasörü yarım bıraktı; fark listesi eskidi, yeniden karşılaştırın.", jobID, status))
		}
		m.diffLog("INFO", i18n.Tf("log_diff_020", "NCommander: Fark listesi işi bitti (%s, %s): %d öğe listeden düştü.", jobID, status, removed))
	} else if set.State == DiffStateReady {
		set.State = DiffStateStale
		m.diffLog("INFO", i18n.Tf("log_diff_021", "NCommander: Karşılaştırılan klasörlere dokunan bir iş bitti (%s); fark listesi eskidi.", jobID))
	}
	ch := []diffChange{{set.ID, set.State}}
	s.mu.Unlock()
	m.emitDiffChanges(ch)
}

// applyDiffJobResultLocked bitmiş bir fark listesi işinin tamamlanan
// öğelerini setten düşer. partial: yarım işlenmiş bir klasör öğesi var (ya da
// kuyruk kaydı okunamadı).
func (m *Manager) applyDiffJobResultLocked(j *diffJob, status string) (removed int, partial bool) {
	s := &m.diff
	if len(j.items) == 0 {
		return 0, false
	}
	q := m.GetQueueDB()
	if q == nil {
		return 0, true
	}
	completed, err := q.GetCompletedItemPaths(j.id)
	if err != nil {
		return 0, true
	}
	failed, err := q.GetFailedItems(j.id)
	if err != nil {
		return 0, true
	}
	kind := diffGuessKind(j.srcKind)
	if j.srcFs != nil {
		kind = j.srcFs.Kind()
	}
	done := make(map[string]struct{}, len(completed))
	for p := range completed {
		done[sourceFolderKey(kind, p)] = struct{}{}
	}
	drop := map[string]bool{}
	for _, it := range j.items {
		if _, ok := s.index[it.rel]; !ok {
			continue
		}
		if _, ok := done[sourceFolderKey(kind, it.path)]; ok {
			drop[it.rel] = true
			continue
		}
		if !it.isDir || j.op == OpDelete {
			continue // dosya tamamlanmadı; silmede klasör tek birimdir
		}
		bad := false
		for _, rec := range failed {
			if isSubPath(kind, it.path, rec.SrcPath) {
				bad = true
				break
			}
		}
		if status == "COMPLETED" && !bad {
			drop[it.rel] = true
			continue
		}
		for p := range completed {
			if isSubPath(kind, it.path, p) {
				partial = true
				break
			}
		}
	}
	if len(drop) == 0 {
		return 0, partial
	}
	kept := s.set.Items[:0]
	for _, it := range s.set.Items {
		if drop[it.RelPath] {
			// A completed copy makes the item identical on both sides: new
			// items go out with smart-skip (target absent, or already the
			// same size and date) and modified ones with overwrite.
			if j.op == OpCopy {
				if it.IsDir {
					s.set.Summary.SameDirs += 1 + it.SubtreeDirs
					s.set.Summary.SameFiles += it.SubtreeFiles
					// The subtree's per-folder split is unknown: its files are
					// counted on the folder itself (an overcount there only
					// keeps a folder out of move cleanup).
					s.addSameFilesPerDirLocked(it.RelPath, it.SubtreeFiles)
				} else {
					s.set.Summary.SameFiles++
					s.addSameFilesPerDirLocked(diffParent(it.RelPath), 1)
				}
			}
			continue
		}
		kept = append(kept, it)
	}
	removed = len(s.set.Items) - len(kept)
	s.set.Items = kept
	s.rebuildIndexLocked()
	// Counts/Bytes follow the remaining items; SameFiles, SameDirs and
	// SameFilesPerDir grow by completed copies above (delete and move leave
	// no identical pair).
	s.set.Summary.Counts = map[DiffStatus]int64{}
	s.set.Summary.Bytes = map[DiffStatus]int64{}
	s.set.Summary.ModifiedNewerLeft, s.set.Summary.ModifiedNewerRight = 0, 0
	for _, it := range kept {
		s.set.Summary.addItem(it)
	}
	return removed, partial
}

// addSameFilesPerDirLocked counts n identical files under rel on both sides.
func (s *diffStore) addSameFilesPerDirLocked(rel string, n int64) {
	if n <= 0 {
		return
	}
	if s.set.SameFilesPerDir == nil {
		s.set.SameFilesPerDir = map[DiffSide]map[string]int64{}
	}
	for _, side := range []DiffSide{DiffSideLeft, DiffSideRight} {
		if s.set.SameFilesPerDir[side] == nil {
			s.set.SameFilesPerDir[side] = map[string]int64{}
		}
		s.set.SameFilesPerDir[side][rel] += n
	}
}

// diffQueueCleared: kuyruk veritabanı temizlendi; motorda artık olmayan ve
// kaydı silinmiş işlerin kilitleri bırakılır.
func (m *Manager) diffQueueCleared() {
	s := &m.diff
	s.mu.Lock()
	ids := make([]string, 0, len(s.jobs))
	for id := range s.jobs {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	q := m.GetQueueDB()
	for _, id := range ids {
		if m.transferEngine.HasJob(id) {
			continue
		}
		if q != nil {
			if rec, err := q.GetJob(id); err == nil && rec != nil {
				continue
			}
		}
		m.diffJobFinished(id, "CANCELLED")
	}
}
