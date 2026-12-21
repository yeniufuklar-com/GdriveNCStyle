package ncommander

// Görev 8: fark listesinden kuyruk işi üretimi (§10.2, §12.1–12.5). Hedef her
// zaman DiffSet'in karşı köküdür; seçim (ScopePaths) fark listesine bir
// süzgeçtir; yalnızca işlem yapılabilir, kilitsiz ve onay penceresinde
// işaretlenmiş kategorilerdeki öğeler işe girer. Her öğe karşılaştırma
// anındaki anlık görüntüsünü taşır (§12.3).

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"gdrive_mirror_wails/pkg/i18n"
)

// DiffJobRequest fark listesinden bir iş isteği. Op: copy | move | delete |
// sync. Side: üzerinde işlem yapılan (kaynak) taraf; sync'te kullanılmaz.
// Categories: only_here, modified, modified_newer_here, modified_newer_there,
// conflict. ScopePaths: o taraftaki göreli yollar (klasör torunlarını
// kapsar); boşsa tümü. WorkerCount/MaxSpeedMBps kullanıcının NC ayarlarıdır.
type DiffJobRequest struct {
	DiffID       string   `json:"diff_id"`
	Op           string   `json:"op"`
	Side         DiffSide `json:"side"`
	Categories   []string `json:"categories"`
	ScopePaths   []string `json:"scope_paths"`
	WorkerCount  int      `json:"worker_count"`
	MaxSpeedMBps int      `json:"max_speed_mbps"`
	ForceLocal   bool     `json:"force_local,omitempty"`
}

// DiffJobPreview onay penceresinin verisi. Items en fazla 500 öğedir;
// sayılar tüm seçimi kapsar. SameFilesUntouched: kapsamdaki klasörlerde iki
// tarafta aynı olan (dokunulmayacak) dosya sayısı.
type DiffJobPreview struct {
	Items              []DiffItem `json:"items"`
	TotalItems         int        `json:"total_items"`
	Files              int        `json:"files"`
	Dirs               int        `json:"dirs"`
	Bytes              int64      `json:"bytes"`
	SameFilesUntouched int64      `json:"same_files_untouched"`
	ExcludedBlocked    int        `json:"excluded_blocked"`
	ExcludedLocked     int        `json:"excluded_locked"`
	Source             DiffRoot   `json:"source"`
	Target             DiffRoot   `json:"target"`
	PermanentDelete    bool       `json:"permanent_delete"`
	// ScopeCounts: kapsam daraltıldığında (seçim ya da alt klasör) her
	// kategorinin kapsam içindeki öğe sayısı, işaretli kategorilerden
	// bağımsız. Tüm listede ve eşitlemede nil: pencere özeti kullanır.
	ScopeCounts map[string]int `json:"scope_counts,omitempty"`
}

// DiffJobStartResult NCDiffStartJob'un sonucu: kuyruğa giren işlerin
// kimlikleri ve (varsa) hata. Bir iş başlatılamadığında önceki işler yine de
// kuyruktadır; ön yüz ikisini birlikte gösterir.
type DiffJobStartResult struct {
	JobIDs []string `json:"job_ids"`
	Error  string   `json:"error"`
}

// ErrDiffScopeInsideItem: seçilen yol fark listesinde tek başına bir öğe
// değil, tek tarafta olan bir klasör öğesinin içinde.
var ErrDiffScopeInsideItem = errors.New("seçim bir fark listesi klasörünün içinde")

// diffScopeInsideItemError seçimin içinde kaldığı klasör öğesini söyler.
type diffScopeInsideItemError struct {
	scope, item string
}

func (e *diffScopeInsideItemError) Error() string {
	return i18n.Tf("log_diff_023", "'%s' fark listesinde ayrı bir öğe değil; listedeki '%s' klasörünün parçası. İşlem için '%s' klasörünü seçin.", e.scope, e.item, e.item)
}

func (e *diffScopeInsideItemError) Unwrap() error { return ErrDiffScopeInsideItem }

// Fark listesi iş kategorileri (onay penceresindeki onay kutuları).
const (
	DiffCatOnlyHere           = "only_here"
	DiffCatModified           = "modified"
	DiffCatModifiedNewerHere  = "modified_newer_here"
	DiffCatModifiedNewerThere = "modified_newer_there"
	DiffCatConflict           = "conflict"
)

// diffAllCategories: pencerenin gösterdiği tüm kategoriler.
var diffAllCategories = []string{DiffCatOnlyHere, DiffCatModified, DiffCatModifiedNewerHere, DiffCatModifiedNewerThere, DiffCatConflict}

const diffPreviewMaxItems = 500

// diffDirection bir yöndeki seçim: from tarafındaki öğeler (sıralı).
type diffDirection struct {
	from DiffSide
	idx  []int
}

type diffPlan struct {
	op              OperationType
	sync            bool
	dirs            []diffDirection
	excludedBlocked int
	excludedLocked  int
	sameUntouched   int64
	scopeCounts     map[string]int
}

func (p *diffPlan) total() int {
	n := 0
	for _, d := range p.dirs {
		n += len(d.idx)
	}
	return n
}

// diffNormScope kapsam yolunu göreli biçime getirir ("/" ayraçlı, baştaki ve
// sondaki "/" olmadan, NFC). "." ve ".." içeren yol geçersizdir.
func diffNormScope(p string) (string, error) {
	p = strings.Trim(strings.ReplaceAll(strings.TrimSpace(p), `\`, "/"), "/")
	if p == "" || p == "." {
		return "", nil
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("geçersiz kapsam yolu: %q", p)
		}
	}
	return normName(p), nil
}

// diffInScope rel kapsamdaysa (bir kapsam yolunun kendisi ya da yol parçası
// sınırında torunu) true. scopes nil → tümü.
func diffInScope(rel string, scopes []string) bool {
	if scopes == nil {
		return true
	}
	for _, sc := range scopes {
		if sc == "" || rel == sc || strings.HasPrefix(rel, sc+"/") {
			return true
		}
	}
	return false
}

// diffCategoryMatch it, from tarafından bakılınca kategorilerden birine
// giriyor mu? Öğenin from tarafında bulunması gerekir.
func diffCategoryMatch(it *DiffItem, from DiffSide, cats map[string]bool) bool {
	if diffMetaFor(it, from) == nil {
		return false
	}
	switch it.Status {
	case DiffLeftOnly, DiffRightOnly:
		here := DiffLeftOnly
		if from == DiffSideRight {
			here = DiffRightOnly
		}
		return cats[DiffCatOnlyHere] && it.Status == here
	case DiffModified:
		if cats[DiffCatModified] {
			return true
		}
		if cats[DiffCatModifiedNewerHere] && it.NewerSide == string(from) {
			return true
		}
		return cats[DiffCatModifiedNewerThere] && it.NewerSide == string(from.Other())
	case DiffConflict:
		return cats[DiffCatConflict]
	}
	return false
}

// planDiffJobLocked isteği doğrular ve seçimi çıkarır (depo kilidi tutulur).
func (m *Manager) planDiffJobLocked(req DiffJobRequest) (*diffPlan, error) {
	s := &m.diff
	set := s.set
	if set == nil {
		return nil, errDiffNone
	}
	if set.State != DiffStateReady || strings.TrimSpace(req.DiffID) != set.ID {
		return nil, errDiffStale
	}
	plan := &diffPlan{}
	switch strings.ToLower(strings.TrimSpace(req.Op)) {
	case "copy":
		plan.op = OpCopy
	case "move":
		plan.op = OpMove
	case "delete":
		plan.op = OpDelete
	case "sync":
		plan.op, plan.sync = OpCopy, true
	default:
		return nil, fmt.Errorf("desteklenmeyen fark listesi işlemi: %q", req.Op)
	}

	cats := map[string]bool{}
	for _, c := range req.Categories {
		c = strings.TrimSpace(c)
		switch c {
		case DiffCatOnlyHere, DiffCatModified, DiffCatModifiedNewerHere, DiffCatModifiedNewerThere, DiffCatConflict:
		default:
			return nil, fmt.Errorf("bilinmeyen fark kategorisi: %q", c)
		}
		if plan.sync && c != DiffCatOnlyHere && c != DiffCatModifiedNewerHere {
			// İki yönlü eşitlemede yalnızca "bu tarafta olan" ve "bu taraf
			// daha yeni" anlamlıdır; çakışanlar ve "karşı taraf daha yeni"
			// iki yönün birbirinin üzerine yazmasına yol açar.
			return nil, fmt.Errorf("eşitlemede bu kategori kullanılamaz: %q", c)
		}
		cats[c] = true
	}
	if plan.sync {
		if len(cats) == 0 {
			cats[DiffCatOnlyHere] = true
			cats[DiffCatModifiedNewerHere] = true
		}
		plan.dirs = []diffDirection{{from: DiffSideLeft}, {from: DiffSideRight}}
	} else {
		if req.Side != DiffSideLeft && req.Side != DiffSideRight {
			return nil, fmt.Errorf("geçersiz taraf: %q", req.Side)
		}
		if len(cats) == 0 {
			return nil, fmt.Errorf("hiçbir fark kategorisi seçilmedi")
		}
		plan.dirs = []diffDirection{{from: req.Side}}
	}

	var scopes []string
	blockedOuter := map[string]bool{}
	if len(req.ScopePaths) > 0 {
		scopes = []string{}
		for _, p := range req.ScopePaths {
			sc, err := diffNormScope(p)
			if err != nil {
				return nil, err
			}
			// Bir kapsam yolu tek tarafta olan bir klasör öğesinin içindeyse
			// seçim sessizce genişletilmez: kullanıcı klasörü seçmelidir.
			// İşlem dışı bir öğenin içindeyse o öğe işlem dışı sayılır.
			for a := diffParent(sc); sc != ""; a = diffParent(a) {
				if i, ok := s.index[a]; ok {
					it := &set.Items[i]
					if it.Status.Actionable() {
						return nil, &diffScopeInsideItemError{scope: sc, item: a}
					}
					blockedOuter[a] = true
					break
				}
				if a == "" {
					break
				}
			}
			scopes = append(scopes, sc)
		}
	}

	if scopes != nil && !plan.sync {
		plan.scopeCounts = map[string]int{}
		for _, c := range diffAllCategories {
			plan.scopeCounts[c] = 0
		}
	}
	for i := range set.Items {
		it := &set.Items[i]
		if !diffInScope(it.RelPath, scopes) {
			if blockedOuter[it.RelPath] {
				plan.excludedBlocked++
			}
			continue
		}
		if !it.Status.Actionable() {
			// BuildDiff işlem dışı yolların alt ağaçlarından öğe üretmez;
			// öğenin kendisi burada elenir (§7.3 kural 4).
			plan.excludedBlocked++
			continue
		}
		if plan.scopeCounts != nil {
			for _, c := range diffAllCategories {
				if diffCategoryMatch(it, plan.dirs[0].from, map[string]bool{c: true}) {
					plan.scopeCounts[c]++
				}
			}
		}
		for d := range plan.dirs {
			if !diffCategoryMatch(it, plan.dirs[d].from, cats) {
				continue
			}
			if s.lockOwnerLocked(it.RelPath) != "" {
				plan.excludedLocked++
			} else {
				plan.dirs[d].idx = append(plan.dirs[d].idx, i)
			}
			break
		}
	}

	if plan.sync {
		// Eşitleme iki tarafa da yazar: her iki tarafın kapsamdaki
		// klasörleri sayılır (aynı dosya iki tarafta bir kez).
		perDir := map[string]int64{}
		for _, side := range []DiffSide{DiffSideLeft, DiffSideRight} {
			for dir, n := range set.SameFilesPerDir[side] {
				if diffInScope(dir, scopes) && n > perDir[dir] {
					perDir[dir] = n
				}
			}
		}
		for _, n := range perDir {
			plan.sameUntouched += n
		}
	} else {
		for dir, n := range set.SameFilesPerDir[req.Side] {
			if diffInScope(dir, scopes) {
				plan.sameUntouched += n
			}
		}
	}
	return plan, nil
}

// diffRootOf setin bir tarafının kökü.
func diffRootOf(set *DiffSet, side DiffSide) DiffRoot {
	if side == DiffSideRight {
		return set.Right
	}
	return set.Left
}

// PreviewDiffJob işin onay penceresi için önizlemesini döner (hiçbir şey
// başlatmaz).
func (m *Manager) PreviewDiffJob(req DiffJobRequest) (*DiffJobPreview, error) {
	s := &m.diff
	s.mu.Lock()
	defer s.mu.Unlock()
	plan, err := m.planDiffJobLocked(req)
	if err != nil {
		return nil, err
	}
	set := s.set
	from := plan.dirs[0].from
	p := &DiffJobPreview{
		Items:              []DiffItem{},
		TotalItems:         plan.total(),
		ExcludedBlocked:    plan.excludedBlocked,
		ExcludedLocked:     plan.excludedLocked,
		SameFilesUntouched: plan.sameUntouched,
		ScopeCounts:        plan.scopeCounts,
		Source:             diffRootOf(set, from),
	}
	if plan.op != OpDelete {
		p.Target = diffRootOf(set, from.Other())
	} else {
		k := s.kinds[diffSideIndex(from)]
		p.PermanentDelete = !(k == SourceLocal || isDriveKind(k))
	}
	var all []int
	for _, d := range plan.dirs {
		for _, i := range d.idx {
			all = append(all, i)
			it := &set.Items[i]
			if it.IsDir {
				p.Dirs += 1 + int(it.SubtreeDirs)
				p.Files += int(it.SubtreeFiles)
				p.Bytes += it.SubtreeBytes
			} else {
				p.Files++
				if meta := diffMetaFor(it, d.from); meta != nil {
					p.Bytes += meta.Size
				}
			}
		}
	}
	sort.Ints(all)
	for _, i := range all {
		if len(p.Items) >= diffPreviewMaxItems {
			break
		}
		p.Items = append(p.Items, s.itemCopyLocked(i))
	}
	return p, nil
}

// diffItemSnapshot öğenin bir tarafının karşılaştırma anındaki görüntüsü
// (verifySnapshot'ın karşılaştırdığı alanlar). Klasörde alt ağaç sayıları
// yalnızca tek tarafta olan klasör öğesinde bilinir.
func diffItemSnapshot(it *DiffItem, meta *DiffMeta) (*ItemSnapshot, error) {
	if meta == nil || strings.TrimSpace(meta.FullPath) == "" {
		return nil, fmt.Errorf("öğenin bu taraftaki bilgisi yok: %s", it.RelPath)
	}
	if meta.IsDir != it.IsDir {
		return nil, fmt.Errorf("öğe türü tutarsız: %s", it.RelPath)
	}
	if meta.IsDir {
		if it.Status != DiffLeftOnly && it.Status != DiffRightOnly {
			return nil, fmt.Errorf("klasör öğesi yalnızca bir tarafta olabilir: %s", it.RelPath)
		}
		return &ItemSnapshot{IsDir: true, SubtreeFiles: it.SubtreeFiles, SubtreeDirs: it.SubtreeDirs, SubtreeBytes: it.SubtreeBytes}, nil
	}
	snap := &ItemSnapshot{Size: meta.Size, Md5: meta.Md5}
	if meta.Mtime != nil {
		snap.MtimeUnixNano = meta.Mtime.UnixNano()
	}
	return snap, nil
}

// diffTargetSide: iş hedefinin bilgileri (karşı kök).
type diffTargetSide struct {
	side DiffSide
	kind FileSourceKind
	root string
}

// diffRelUnder full'un root'a göre "/" ayraçlı göreli yolu.
func diffRelUnder(kind FileSourceKind, root, full string) (string, error) {
	rel, ok := relPathFor(kind, root, full)
	if !ok {
		return "", fmt.Errorf("%q, %q kökünün altında değil", full, root)
	}
	return rel, nil
}

// diffNewItemRelTarget karşıda olmayan bir öğenin hedefteki göreli üst
// klasörü: hedef tarafta var olan en derin atanın gerçek (ham, ör. NFD) yolu
// + kalan klasörlerin kaynak taraftaki ham adları. DirPaths yoksa NFC göreli
// yol kullanılır.
func diffNewItemRelTarget(set *DiffSet, from DiffSide, tgt diffTargetSide, rel string) (string, error) {
	parent := diffParent(rel)
	tgtDirs := set.DirPaths[tgt.side]
	srcDirs := set.DirPaths[from]
	a := parent
	for a != "" && tgtDirs[a] == "" {
		a = diffParent(a)
	}
	base := ""
	if a != "" {
		r, err := diffRelUnder(tgt.kind, tgt.root, tgtDirs[a])
		if err != nil {
			return "", err
		}
		base = r
	}
	var segs []string
	for d := parent; d != a; d = diffParent(d) {
		name := diffBase(d)
		if full := srcDirs[d]; full != "" {
			if n := extractBaseName(full); n != "" {
				name = n
			}
		}
		segs = append([]string{name}, segs...)
	}
	if base != "" {
		segs = append([]string{base}, segs...)
	}
	return strings.Join(segs, "/"), nil
}

// diffJobDetail bir öğenin kuyruk ayrıntısı: kaynak yolu, hedefteki göreli
// üst klasör (yapı korunur, hedefteki ham klasör adlarıyla), anlık
// görüntüler ve tam ad eşleşmesi. Üzerine yazılacak dosyanın hedef klasörü
// ve adı hedef taraftaki dosyanın kendi yolundan alınır.
func diffJobDetail(set *DiffSet, it *DiffItem, from DiffSide, tgt diffTargetSide, overwrite bool) (QueueItemDetail, error) {
	sm := diffMetaFor(it, from)
	snap, err := diffItemSnapshot(it, sm)
	if err != nil {
		return QueueItemDetail{}, err
	}
	d := QueueItemDetail{
		Path:      sm.FullPath,
		Name:      extractBaseName(sm.FullPath),
		IsDir:     it.IsDir,
		Snapshot:  snap,
		ExactName: true,
	}
	if tgt.root == "" && tgt.kind == "" {
		// Silme: hedef yok.
		return d, nil
	}
	if overwrite {
		tm := diffMetaFor(it, from.Other())
		if tm == nil || tm.IsDir || it.IsDir {
			return QueueItemDetail{}, fmt.Errorf("üzerine yazılacak hedef dosya bilgisi yok: %s", it.RelPath)
		}
		ts, err := diffItemSnapshot(it, tm)
		if err != nil {
			return QueueItemDetail{}, err
		}
		d.TargetSnapshot = ts
		relFile, err := diffRelUnder(tgt.kind, tgt.root, tm.FullPath)
		if err != nil {
			return QueueItemDetail{}, err
		}
		d.RelTarget = diffParent(relFile)
		d.TargetName = diffBase(relFile)
	} else {
		rt, err := diffNewItemRelTarget(set, from, tgt, it.RelPath)
		if err != nil {
			return QueueItemDetail{}, err
		}
		d.RelTarget = rt
	}
	if !validRelTarget(d.RelTarget) {
		return QueueItemDetail{}, fmt.Errorf("geçersiz göreli hedef yolu: %q (%s)", d.RelTarget, it.RelPath)
	}
	return d, nil
}

// diffCleanupDirs taşıma sonrası kaldırılabilecek kaynak klasörler: kaynak
// tarafta doğrudan çocuklarının hepsi bu taşımada olan (ya da kendisi böyle
// bir klasör olan) ve doğrudan altında aynı dosya bulunmayan klasörler; kök
// hariç, kökten derine sıralı tam yollar. Klasörler yine de ancak gerçekten
// boşsa kaldırılır (motorun son koruması).
func diffCleanupDirs(set *DiffSet, from DiffSide, kind FileSourceKind, idx []int) map[string]string {
	moved := map[string]bool{}
	cands := map[string]string{} // göreli klasör → kaynak tam yolu
	for _, i := range idx {
		it := &set.Items[i]
		moved[it.RelPath] = true
		meta := diffMetaFor(it, from)
		if meta == nil {
			continue
		}
		full := meta.FullPath
		for rel := diffParent(it.RelPath); rel != ""; rel = diffParent(rel) {
			full = sourceParentDir(kind, full)
			if _, ok := cands[rel]; !ok {
				cands[rel] = full
			}
		}
	}
	children := map[string][]string{}
	for rel := range moved {
		children[diffParent(rel)] = append(children[diffParent(rel)], rel)
	}
	for rel := range cands {
		children[diffParent(rel)] = append(children[diffParent(rel)], rel)
	}
	order := make([]string, 0, len(cands))
	for rel := range cands {
		order = append(order, rel)
	}
	depth := func(r string) int { return strings.Count(r, "/") }
	sort.Slice(order, func(a, b int) bool {
		if depth(order[a]) != depth(order[b]) {
			return depth(order[a]) > depth(order[b])
		}
		return order[a] < order[b]
	})
	covered := map[string]bool{}
	for _, d := range order {
		if set.SameFilesPerDir[from][d] > 0 {
			continue
		}
		n := int64(0)
		seen := map[string]bool{}
		for _, c := range children[d] {
			if seen[c] {
				continue
			}
			seen[c] = true
			if moved[c] || covered[c] {
				n++
			}
		}
		if n > 0 && n == set.ChildCount[from][d] {
			covered[d] = true
		}
	}
	out := map[string]string{}
	for rel := range covered {
		out[rel] = cands[rel]
	}
	return out
}

// diffCleanupFor out'taki klasörlerden işin öğelerinin atası olanlar,
// kökten derine.
func diffCleanupFor(cleanup map[string]string, rels []string) []string {
	var keys []string
	for d := range cleanup {
		for _, r := range rels {
			if strings.HasPrefix(r, d+"/") {
				keys = append(keys, d)
				break
			}
		}
	}
	sort.Slice(keys, func(a, b int) bool {
		if strings.Count(keys[a], "/") != strings.Count(keys[b], "/") {
			return strings.Count(keys[a], "/") < strings.Count(keys[b], "/")
		}
		return keys[a] < keys[b]
	})
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = cleanup[k]
	}
	return out
}

// diffJobSpec başlatılacak tek bir kuyruk işi.
type diffJobSpec struct {
	op       OperationType
	from     DiffSide
	conflict ConflictAction
	details  []QueueItemDetail
	rels     []string
	cleanup  []string
}

// StartDiffJob fark listesinden iş(ler) üretip kuyruğa ekler ve iş
// kimliklerini döner. Liste hazır değilse ya da DiffID eşleşmiyorsa hata.
// Kopyalama/taşıma: karşıda olmayan öğeler bir iş (smart_skip), üzerine
// yazılacaklar (değişmiş/çakışan) ayrı bir iş (overwrite, hedef anlık
// görüntüsüyle). Silme: StartDeleteJob. Eşitleme: iki yönde kopyalama.
// İşe giren öğeler iş bitene kadar kilitlenir.
func (m *Manager) StartDiffJob(ctx context.Context, req DiffJobRequest) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s := &m.diff
	s.mu.Lock()
	defer s.mu.Unlock()
	plan, err := m.planDiffJobLocked(req)
	if err != nil {
		return nil, err
	}
	if plan.total() == 0 {
		return nil, fmt.Errorf("işlenecek fark öğesi yok (kilitli: %d, işlem dışı: %d)", plan.excludedLocked, plan.excludedBlocked)
	}
	set := s.set

	// Önce tüm ayrıntılar kurulur: bir anlık görüntü eksikse hiçbir iş
	// başlamaz.
	var specs []diffJobSpec
	for _, dir := range plan.dirs {
		if len(dir.idx) == 0 {
			continue
		}
		fromIdx := diffSideIndex(dir.from)
		if plan.op == OpDelete {
			sp := diffJobSpec{op: OpDelete, from: dir.from}
			for _, i := range dir.idx {
				d, err := diffJobDetail(set, &set.Items[i], dir.from, diffTargetSide{}, false)
				if err != nil {
					return nil, fmt.Errorf("fark listesi işi kurulamadı: %w", err)
				}
				sp.details = append(sp.details, d)
				sp.rels = append(sp.rels, set.Items[i].RelPath)
			}
			specs = append(specs, sp)
			continue
		}
		tgt := diffTargetSide{side: dir.from.Other(), kind: s.kinds[diffSideIndex(dir.from.Other())], root: diffRootOf(set, dir.from.Other()).RootPath}
		fresh := diffJobSpec{op: plan.op, from: dir.from, conflict: ConflictSmartSkip}
		over := diffJobSpec{op: plan.op, from: dir.from, conflict: ConflictOverwrite}
		for _, i := range dir.idx {
			it := &set.Items[i]
			overwrite := it.Status == DiffModified || it.Status == DiffConflict
			d, err := diffJobDetail(set, it, dir.from, tgt, overwrite)
			if err != nil {
				return nil, fmt.Errorf("fark listesi işi kurulamadı: %w", err)
			}
			sp := &fresh
			if overwrite {
				sp = &over
			}
			sp.details = append(sp.details, d)
			sp.rels = append(sp.rels, it.RelPath)
		}
		if plan.op == OpMove {
			cleanup := diffCleanupDirs(set, dir.from, s.kinds[fromIdx], dir.idx)
			fresh.cleanup = diffCleanupFor(cleanup, fresh.rels)
			over.cleanup = diffCleanupFor(cleanup, over.rels)
		}
		for _, sp := range []diffJobSpec{fresh, over} {
			if len(sp.details) > 0 {
				specs = append(specs, sp)
			}
		}
	}

	var ids []string
	for _, sp := range specs {
		srcRoot := diffRootOf(set, sp.from)
		tgtRoot := diffRootOf(set, sp.from.Other())
		var id string
		var err error
		if sp.op == OpDelete {
			id, err = m.StartDeleteJob(ctx, srcRoot.SourceKind, sp.details, set.ID)
		} else {
			id, err = m.StartTransferDetailedWithOptions(ctx, sp.op, srcRoot.SourceKind, sp.details, tgtRoot.SourceKind, tgtRoot.RootPath,
				sp.conflict, req.WorkerCount, req.MaxSpeedMBps, set.ID, sp.cleanup, req.ForceLocal)
		}
		if err != nil {
			s.rebuildLockAncLocked()
			if len(ids) > 0 {
				return ids, fmt.Errorf("fark listesi işlerinden biri başlatılamadı (%d iş kuyrukta): %w", len(ids), err)
			}
			return nil, err
		}
		// Remote relay jobs are tracked asynchronously in the Cloud Jobs view;
		// do not lock local diff items waiting for a local engine callback.
		if !strings.HasPrefix(id, "relay:") {
			m.registerDiffJobLocked(id, sp, srcRoot, tgtRoot)
		}
		ids = append(ids, id)
		m.diffLog("INFO", i18n.Tf("log_diff_022", "NCommander: Fark listesinden %s işi kuyruğa eklendi (%d öğe, %s → %s, İş ID: %s).",
			string(sp.op), len(sp.details), srcRoot.Display, diffTargetDisplay(sp.op, tgtRoot), id))
	}
	s.rebuildLockAncLocked()
	return ids, nil
}

func diffTargetDisplay(op OperationType, tgt DiffRoot) string {
	if op == OpDelete {
		return "-"
	}
	return tgt.Display
}

// registerDiffJobLocked başlatılan işi kaydeder ve öğelerini kilitler
// (lockAnc'yi çağıran yeniden kurar).
func (m *Manager) registerDiffJobLocked(id string, sp diffJobSpec, srcRoot, tgtRoot DiffRoot) {
	s := &m.diff
	if s.jobs == nil {
		s.jobs = map[string]*diffJob{}
	}
	if s.locks == nil {
		s.locks = map[string]string{}
	}
	j := &diffJob{id: id, setID: s.set.ID, op: sp.op, srcKind: srcRoot.SourceKind}
	j.srcFs = s.srcs[diffSideIndex(sp.from)]
	if sp.op != OpDelete {
		j.tgtKind = tgtRoot.SourceKind
		j.tgtFs = s.srcs[diffSideIndex(sp.from.Other())]
	}
	tgtKind := s.kinds[diffSideIndex(sp.from.Other())]
	for i, d := range sp.details {
		rel := sp.rels[i]
		j.items = append(j.items, diffJobItem{rel: rel, path: d.Path, isDir: d.IsDir})
		j.srcPaths = append(j.srcPaths, d.Path)
		if sp.op != OpDelete {
			name := d.TargetName
			if name == "" {
				name = d.Name
			}
			j.tgtPaths = append(j.tgtPaths, joinPath(tgtKind, itemTargetDir(tgtKind, tgtRoot.RootPath, d.RelTarget), targetChildName(tgtKind, name)))
		}
		s.locks[rel] = id
	}
	s.jobs[id] = j
}
