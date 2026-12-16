package ncommander

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// LocalMD5Func bir dosyanın içerik MD5'ini hesaplar (BuildDiff yalnızca
// ScanEntry.Md5 boşsa çağırır). Kaynağı MD5 veremeyen taraf için ("", nil)
// dönmelidir: içerik doğrulanamadığından dosya modified sayılır. Hata dönerse
// öğe conflict olur. ctx iptaline uymalıdır.
type LocalMD5Func func(ctx context.Context, side DiffSide, e ScanEntry) (string, error)

// diffSides BuildDiff'in iç dizinlerine karşılık gelen taraflar (0 sol, 1 sağ).
var diffSides = [2]DiffSide{DiffSideLeft, DiffSideRight}

// diffBlock işlem dışı bırakılan bir yolun kaydı. Yolun kendisi ve her iki
// taraftaki tüm torunları öğe üretmez. oneSided ise yol tek tarafta olan bir
// klasör öğesidir (item) ve torunları o öğenin alt ağaç sayılarına eklenir.
type diffBlock struct {
	item     int
	oneSided bool
	side     int
}

// diffFoldGroup yalnızca büyük/küçük harfle (Türkçe i/ı/İ/I dahil) ayrışan
// yolların kümesi. Birden fazla farklı yol içerip iki tarafta da temsil
// ediliyorsa (gerçek girdi ya da atlanan öğe) sorunludur: tek öğe üretir ve
// tüm yolları her iki tarafta işlem dışı kalır.
type diffFoldGroup struct {
	keys    map[string]struct{}
	present [2]bool   // tarafta gerçek girdi, atlanan öğe ya da okunamayan klasör var
	real    [2]bool   // tarafta gerçek girdi var
	first   [2]string // taraftaki en küçük gerçek girdi yolu
	unread  bool      // üyelerden biri okunamayan klasör
	emitted bool
}

func (g *diffFoldGroup) problem() bool {
	return len(g.keys) > 1 && g.present[0] && g.present[1]
}

type diffBuilder struct {
	ctx  context.Context
	p    CompareProfile
	opts DiffOptions
	md5  LocalMD5Func

	entries    [2]map[string][]ScanEntry
	unreadable [2]map[string]string
	skipped    [2]map[string]string

	items   []DiffItem
	blocked map[string]diffBlock
	groups  map[string]*diffFoldGroup // üye yol → sorunlu grup

	sum        DiffSummary
	samePerDir map[DiffSide]map[string]int64
	childCount map[DiffSide]map[string]int64
}

// BuildDiff iki tarama sonucundan fark listesini üretir (§7.3, §9). Saf bir
// işlevdir: tek G/Ç md5 geri çağrısıdır (yalnızca gerektiğinde, ctx iptaline
// uyarak). opts.ContentVerify yalnızca desteklenen kaynak çiftlerinde açık
// gelmelidir (bkz. diffContentVerifySupported); BuildDiff onu olduğu gibi
// uygular.
//
// Kurallar: okunamayan klasör → unknown; atlanan öğenin (kısayol, sembolik bağ
// …) karşısındaki öğe → uncomparable; mükerrer yol → duplicate; dosya↔klasör
// ya da yalnızca büyük/küçük harf farkı → name_conflict. Bu yolların her iki
// taraftaki alt ağacı öğe üretmez ve sayılmaz. Tek tarafta olan klasör tek
// öğedir (alt ağaç sayılarıyla); iki tarafta olan klasör öğe değildir.
//
// samePerDir[taraf][klasör] o klasörün doğrudan altındaki aynı dosya sayısı;
// childCount[taraf][klasör] o taraftaki doğrudan çocuk sayısıdır (mükerrerler
// ayrı ayrı, atlanan öğeler dahil; işlem dışı alt ağaçlar da sayılır).
func BuildDiff(ctx context.Context, left, right *ScanResult, p CompareProfile, opts DiffOptions, md5 LocalMD5Func) (items []DiffItem, sum DiffSummary, samePerDir, childCount map[DiffSide]map[string]int64, err error) {
	if left == nil || right == nil {
		err = errors.New("fark listesi için iki tarama sonucu gerekli")
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	b := &diffBuilder{
		ctx:     ctx,
		p:       p,
		opts:    opts,
		md5:     md5,
		blocked: make(map[string]diffBlock),
		groups:  make(map[string]*diffFoldGroup),
		sum: DiffSummary{
			Counts:         make(map[DiffStatus]int64),
			Bytes:          make(map[DiffStatus]int64),
			Skipped:        left.Skipped + right.Skipped,
			UnreadableDirs: int64(len(left.Unreadable) + len(right.Unreadable)),
		},
		samePerDir: map[DiffSide]map[string]int64{DiffSideLeft: {}, DiffSideRight: {}},
		childCount: map[DiffSide]map[string]int64{DiffSideLeft: {}, DiffSideRight: {}},
	}
	for i, r := range [2]*ScanResult{left, right} {
		b.entries[i] = diffNFCEntries(r.Entries)
		b.unreadable[i] = diffNFCStrings(r.Unreadable)
		b.skipped[i] = diffNFCStrings(r.SkippedPaths)
		if _, ok := b.unreadable[i][""]; ok {
			err = fmt.Errorf("%s kök klasör okunamadı", diffSides[i])
			return
		}
	}
	if err = b.run(); err != nil {
		return nil, DiffSummary{}, nil, nil, err
	}
	return b.items, b.sum, b.samePerDir, b.childCount, nil
}

func (b *diffBuilder) run() error {
	b.countChildren()
	keys := b.unionKeys()
	b.buildFoldGroups()

	for i, k := range keys {
		if i&1023 == 0 {
			if err := b.ctx.Err(); err != nil {
				return err
			}
		}
		if blk, self, ok := b.blockedBy(k); ok {
			if !self && blk.oneSided {
				b.addToSubtree(blk, k)
			}
			continue
		}
		if err := b.visit(k); err != nil {
			return err
		}
	}

	for _, it := range b.items {
		b.sum.addItem(it)
	}
	return nil
}

// addItem counts one list item into the summary.
func (s *DiffSummary) addItem(it DiffItem) {
	s.Counts[it.Status]++
	s.Bytes[it.Status] += diffItemBytes(it)
	if it.Status == DiffModified {
		switch it.NewerSide {
		case string(DiffSideLeft):
			s.ModifiedNewerLeft++
		case string(DiffSideRight):
			s.ModifiedNewerRight++
		}
	}
}

// visit tek bir yolu (atası işlem dışı değilse) sınıflandırır.
func (b *diffBuilder) visit(k string) error {
	le, re := b.entries[0][k], b.entries[1][k]
	_, ul := b.unreadable[0][k]
	_, ur := b.unreadable[1][k]
	_, sl := b.skipped[0][k]
	_, sr := b.skipped[1][k]

	switch {
	case ul || ur:
		idx := b.emit(k, DiffUnknown, "unknown", le, re)
		b.items[idx].IsDir = true // okunamayan her zaman bir klasördür
		b.blockWithGroup(k, idx)
		return nil
	case (sl || sr) && (len(le) > 0 || len(re) > 0):
		b.blockWithGroup(k, b.emit(k, DiffUncomparable, "unknown", le, re))
		return nil
	case len(le) > 1 || len(re) > 1:
		b.blockWithGroup(k, b.emit(k, DiffDuplicate, "unknown", le, re))
		return nil
	}
	if g := b.groups[k]; g != nil {
		if !g.emitted {
			st := DiffNameConflict
			switch {
			case g.unread:
				st = DiffUnknown // bir varyant okunamadı
			case !g.real[0] || !g.real[1]:
				st = DiffUncomparable // bir tarafta yalnızca atlanan öğe var
			}
			b.blockWithGroup(k, b.emit(k, st, "unknown", b.entries[0][g.first[0]], b.entries[1][g.first[1]]))
		}
		return nil
	}

	switch {
	case len(le) == 1 && len(re) == 1:
		return b.visitPair(k, le, re)
	case len(le) == 1:
		b.visitOneSided(k, 0, le)
	case len(re) == 1:
		b.visitOneSided(k, 1, re)
	}
	return nil
}

func (b *diffBuilder) visitPair(k string, le, re []ScanEntry) error {
	l, r := le[0], re[0]
	switch {
	case l.IsDir && r.IsDir:
		b.sum.SameDirs++
	case l.IsDir != r.IsDir:
		b.block(k, b.emit(k, DiffNameConflict, "unknown", le, re))
	case l.Uncomparable || r.Uncomparable:
		b.emit(k, DiffUncomparable, "unknown", le, re)
	default:
		st, newer, err := b.classify(l, r)
		if err != nil {
			return err
		}
		if st == "" {
			b.sum.SameFiles++
			dir := diffParent(k)
			b.samePerDir[DiffSideLeft][dir]++
			b.samePerDir[DiffSideRight][dir]++
			return nil
		}
		b.emit(k, st, newer, le, re)
	}
	return nil
}

func (b *diffBuilder) visitOneSided(k string, side int, es []ScanEntry) {
	st := DiffLeftOnly
	if side == 1 {
		st = DiffRightOnly
	}
	var le, re []ScanEntry
	if side == 0 {
		le = es
	} else {
		re = es
	}
	e := es[0]
	switch {
	case e.IsDir:
		idx := b.emit(k, st, "unknown", le, re)
		b.blocked[k] = diffBlock{item: idx, oneSided: true, side: side}
	case e.Uncomparable:
		b.emit(k, DiffUncomparable, "unknown", le, re)
	default:
		b.emit(k, st, "unknown", le, re)
	}
}

// classify iki dosyayı profile göre karşılaştırır; gerekirse MD5'e başvurur.
// status=="" aynı demektir. Dönen hata yalnızca ctx iptalidir.
func (b *diffBuilder) classify(l, r ScanEntry) (DiffStatus, string, error) {
	lf := FileFacts{Size: l.Size, Mtime: l.Mtime, Md5: l.Md5}
	rf := FileFacts{Size: r.Size, Mtime: r.Mtime, Md5: r.Md5}
	st, newer, need := ClassifyFile(lf, rf, b.p)
	// "İçerik doğrula" yalnızca ek bir denetimdir: MD5'i kural değil seçenek
	// istediyse, hash alınamadığında boyut+tarih kuralının sonucu geçerlidir.
	verifyOnly := !need && b.opts.ContentVerify && lf.Size == rf.Size
	if !need && !verifyOnly {
		return st, newer, nil
	}
	lm, err := b.hash(DiffSideLeft, l)
	var rm string
	if err == nil {
		rm, err = b.hash(DiffSideRight, r)
	}
	if err != nil {
		if cerr := b.ctx.Err(); cerr != nil {
			return "", "", cerr
		}
		if verifyOnly {
			return st, newer, nil
		}
		return DiffConflict, newer, nil // kural 9: MD5 hatası → conflict
	}
	if verifyOnly && (lm == "" || rm == "") {
		return st, newer, nil
	}
	st, newer = ResolveWithMd5(lf, rf, lm, rm)
	return st, newer, nil
}

// hash bir tarafın MD5'ini döner: kaynağın verdiği (Drive) varsa o, yoksa
// md5 geri çağrısı. md5 nil ise "" (doğrulanamaz → modified).
func (b *diffBuilder) hash(side DiffSide, e ScanEntry) (string, error) {
	if e.Md5 != "" {
		return e.Md5, nil
	}
	if err := b.ctx.Err(); err != nil {
		return "", err
	}
	if b.md5 == nil {
		return "", nil
	}
	return b.md5(b.ctx, side, e)
}

// emit bir öğe ekler; Left/Right her tarafın ilk girdisinden doldurulur.
func (b *diffBuilder) emit(k string, st DiffStatus, newer string, le, re []ScanEntry) int {
	it := DiffItem{
		RelPath:   k,
		Name:      diffBase(k),
		Status:    st,
		NewerSide: newer,
		Left:      diffMetaOf(le),
		Right:     diffMetaOf(re),
	}
	it.IsDir = (it.Left != nil && it.Left.IsDir) || (it.Right != nil && it.Right.IsDir)
	b.items = append(b.items, it)
	return len(b.items) - 1
}

// block yolu ve her iki taraftaki alt ağacını işlem dışı bırakır.
func (b *diffBuilder) block(k string, item int) {
	b.blocked[k] = diffBlock{item: item}
}

// blockWithGroup yolu ve, sorunlu bir büyük/küçük harf grubunun üyesiyse,
// grubun tüm yollarını işlem dışı bırakır; grup ikinci bir öğe üretmez.
func (b *diffBuilder) blockWithGroup(k string, item int) {
	b.block(k, item)
	if g := b.groups[k]; g != nil {
		g.emitted = true
		for m := range g.keys {
			b.block(m, item)
		}
	}
}

// blockedBy yolun kendisinin (self) ya da en yakın atasının işlem dışı
// kaydını döner. Atalar yol parçası sınırında aranır ("P", "P/a"yı kapsar
// ama "Pa"yı kapsamaz).
func (b *diffBuilder) blockedBy(k string) (blk diffBlock, self, ok bool) {
	if len(b.blocked) == 0 {
		return diffBlock{}, false, false
	}
	if blk, ok = b.blocked[k]; ok {
		return blk, true, true
	}
	for i := strings.LastIndexByte(k, '/'); i > 0; i = strings.LastIndexByte(k[:i], '/') {
		if blk, ok = b.blocked[k[:i]]; ok {
			return blk, false, true
		}
	}
	return diffBlock{}, false, false
}

// addToSubtree tek tarafta olan klasör öğesinin alt ağaç sayılarına bir
// torunu ekler. Alt ağaçta okunamayan bir klasör (ya da beklenmedik biçimde
// karşı tarafta bir girdi) varsa klasörün tamamı bilinmiyor (unknown),
// mükerrer bir yol varsa duplicate sayılır: eksik bilinen ya da hedefte
// birbirinin üzerine yazılacak bir alt ağaç işleme girmez (anti-hedef 2, 4).
func (b *diffBuilder) addToSubtree(blk diffBlock, k string) {
	it := &b.items[blk.item]
	es := b.entries[blk.side][k]
	if len(es) > 1 && it.Status != DiffUnknown {
		it.Status = DiffDuplicate
	}
	for _, e := range es {
		if e.IsDir {
			it.SubtreeDirs++
		} else {
			it.SubtreeFiles++
			it.SubtreeBytes += e.Size
		}
	}
	_, ul := b.unreadable[0][k]
	_, ur := b.unreadable[1][k]
	if ul || ur || len(b.entries[1-blk.side][k]) > 0 {
		it.Status = DiffUnknown
		it.NewerSide = "unknown"
	}
}

// countChildren her taraftaki doğrudan çocuk sayılarını doldurur.
func (b *diffBuilder) countChildren() {
	for i, side := range diffSides {
		cc := b.childCount[side]
		for k, es := range b.entries[i] {
			cc[diffParent(k)] += int64(len(es))
		}
		for k := range b.skipped[i] {
			cc[diffParent(k)]++
		}
	}
}

// unionKeys iki taraftaki girdi yollarını ve okunamayan klasörleri sıralı
// döner. Sözlük sırası her atayı torunlarından önce getirir.
func (b *diffBuilder) unionKeys() []string {
	l, r := b.entries[0], b.entries[1]
	keys := make([]string, 0, len(l)+len(r)/4+1)
	for k := range l {
		keys = append(keys, k)
	}
	for k := range r {
		if _, ok := l[k]; !ok {
			keys = append(keys, k)
		}
	}
	var extra map[string]struct{}
	for i := range b.unreadable {
		for k := range b.unreadable[i] {
			_, inL := l[k]
			_, inR := r[k]
			if inL || inR {
				continue
			}
			if extra == nil {
				extra = make(map[string]struct{})
			}
			if _, dup := extra[k]; !dup {
				extra[k] = struct{}{}
				keys = append(keys, k)
			}
		}
	}
	sort.Strings(keys)
	return keys
}

// buildFoldGroups yalnızca karşılığı olmayan bir yolun bulunduğu klasörlerdeki
// adları büyük/küçük harf duyarsız gruplar ve sorunlu grupları kaydeder.
// Atalar farklıysa (ör. "Docs" / "docs") alt yollar zaten işlem dışıdır; bu
// yüzden tam yol üzerinden katlama yeterlidir.
func (b *diffBuilder) buildFoldGroups() {
	l, r := b.entries[0], b.entries[1]
	parents := make(map[string]struct{})
	for k := range l {
		if _, ok := r[k]; !ok {
			parents[diffParent(k)] = struct{}{}
		}
	}
	for k := range r {
		if _, ok := l[k]; !ok {
			parents[diffParent(k)] = struct{}{}
		}
	}
	for i := 0; i < 2; i++ {
		for k := range b.unreadable[i] {
			parents[diffParent(k)] = struct{}{}
		}
	}
	if len(parents) == 0 {
		return
	}
	folds := make(map[string]*diffFoldGroup)
	add := func(k string, side int, real, unread bool) {
		if _, ok := parents[diffParent(k)]; !ok {
			return
		}
		fk := diffFoldKey(k)
		g := folds[fk]
		if g == nil {
			g = &diffFoldGroup{keys: make(map[string]struct{}, 2)}
			folds[fk] = g
		}
		g.keys[k] = struct{}{}
		g.present[side] = true
		if unread {
			g.unread = true
		}
		if real {
			if !g.real[side] || k < g.first[side] {
				g.first[side] = k
			}
			g.real[side] = true
		}
	}
	for i := 0; i < 2; i++ {
		for k := range b.entries[i] {
			add(k, i, true, false)
		}
		for k := range b.skipped[i] {
			add(k, i, false, false)
		}
		for k := range b.unreadable[i] {
			add(k, i, false, true)
		}
	}
	for _, g := range folds {
		if g.problem() {
			for k := range g.keys {
				b.groups[k] = g
			}
		}
	}
}

// diffFoldKey bir yolu büyük/küçük harf duyarsız karşılaştırma için katlar:
// her harf unicode.SimpleFold yörüngesinin en küçük üyesine indirgenir;
// Türkçe İ/ı, I/i ile aynı sayılır.
func diffFoldKey(s string) string {
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	if ascii {
		return strings.ToLower(s)
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range s {
		sb.WriteRune(diffFoldRune(r))
	}
	return sb.String()
}

func diffFoldRune(r rune) rune {
	switch r {
	case 'İ', 'ı':
		return 'i'
	}
	if r < utf8.RuneSelf {
		return unicode.ToLower(r)
	}
	min := r
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		if f < min {
			min = f
		}
	}
	return unicode.ToLower(min)
}

// diffNFCEntries anahtarları NFC değilse normalize eder; aynı NFC anahtarına
// düşen girdiler tek dilimde birleşir (mükerrer). Tarayıcılar zaten NFC
// anahtar üretir; bu, elle kurulmuş girdilere karşı savunmadır.
func diffNFCEntries(m map[string][]ScanEntry) map[string][]ScanEntry {
	clean := true
	for k := range m {
		if !norm.NFC.IsNormalString(k) {
			clean = false
			break
		}
	}
	if clean {
		if m == nil {
			return map[string][]ScanEntry{}
		}
		return m
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make(map[string][]ScanEntry, len(m))
	for _, k := range keys {
		nk := normName(k)
		out[nk] = append(out[nk], m[k]...)
	}
	return out
}

func diffNFCStrings(m map[string]string) map[string]string {
	clean := true
	for k := range m {
		if !norm.NFC.IsNormalString(k) {
			clean = false
			break
		}
	}
	if clean {
		if m == nil {
			return map[string]string{}
		}
		return m
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[normName(k)] = v
	}
	return out
}

// diffParent göreli yolun üst klasörünü döner (kök "").
func diffParent(rel string) string {
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		return rel[:i]
	}
	return ""
}

// diffBase göreli yolun son parçasını döner.
func diffBase(rel string) string {
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		return rel[i+1:]
	}
	return rel
}

func diffMetaOf(es []ScanEntry) *DiffMeta {
	if len(es) == 0 {
		return nil
	}
	e := es[0]
	return &DiffMeta{
		FullPath: e.FullPath,
		IsDir:    e.IsDir,
		Size:     e.Size,
		Mtime:    e.Mtime,
		Md5:      e.Md5,
		DriveID:  e.DriveID,
		MimeType: e.MimeType,
	}
}

// diffItemBytes özet için öğenin bayt büyüklüğü: tek taraflı klasörde alt
// ağaç toplamı, dosyada iki tarafın büyük olanı.
func diffItemBytes(it DiffItem) int64 {
	n := it.SubtreeBytes
	for _, m := range []*DiffMeta{it.Left, it.Right} {
		if m != nil && !m.IsDir && m.Size > n {
			n = m.Size
		}
	}
	return n
}

// diffDirPaths her tarafta var olan klasörlerin NFC göreli yolu → ham tam
// yolu. Mükerrer yollarda ilk girdi alınır (o yollar zaten işlem dışıdır).
func diffDirPaths(left, right *ScanResult) map[DiffSide]map[string]string {
	out := map[DiffSide]map[string]string{DiffSideLeft: {}, DiffSideRight: {}}
	for i, r := range [2]*ScanResult{left, right} {
		if r == nil {
			continue
		}
		m := out[diffSides[i]]
		for k, es := range r.Entries {
			for _, e := range es {
				if e.IsDir && e.FullPath != "" {
					nk := normName(k)
					if _, ok := m[nk]; !ok {
						m[nk] = e.FullPath
					}
					break
				}
			}
		}
	}
	return out
}
