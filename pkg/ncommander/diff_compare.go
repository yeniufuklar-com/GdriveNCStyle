package ncommander

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
)

// DiffCompareRequest bir karşılaştırma isteği. *Kind değerleri GetSource'un
// kabul ettiği kaynak türleridir ("local", "gdrive:<hesap>", "profile:<id>" …).
type DiffCompareRequest struct {
	LeftKind      string `json:"left_kind"`
	LeftPath      string `json:"left_path"`
	RightKind     string `json:"right_kind"`
	RightPath     string `json:"right_path"`
	ContentVerify bool   `json:"content_verify"`
}

// diffProgressInterval aynı taraf için iki nc:diff_progress olayı arasındaki
// en kısa süre (en fazla 4/sn).
const diffProgressInterval = 250 * time.Millisecond

var errDiffRootsNested = errors.New("kaynak ve hedef klasör aynı ya da iç içe olamaz")

// RunDiffCompare iki kökü paralel tarar, fark listesini üretir ve hazır
// (State=ready) bir DiffSet döner. Tarama sırasında taraf başına en fazla
// 4/sn "nc:diff_progress" {side, dirs, files} olayı yayınlanır; her tarafın
// taraması bitince son toplamlarla bir olay daha gelir. Aynı kaynakta
// aynı ya da iç içe kökler reddedilir. Kök okunamazsa ya da ctx iptal
// edilirse hata döner (DiffSet oluşmaz).
func (m *Manager) RunDiffCompare(ctx context.Context, req DiffCompareRequest) (*DiffSet, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	lsrc, err := m.GetSource(req.LeftKind)
	if err != nil {
		return nil, fmt.Errorf("sol kaynak: %w", err)
	}
	rsrc, err := m.GetSource(req.RightKind)
	if err != nil {
		return nil, fmt.Errorf("sağ kaynak: %w", err)
	}
	if lsrc == nil || rsrc == nil {
		return nil, errors.New("karşılaştırma kaynağı bulunamadı")
	}
	lk, rk := lsrc.Kind(), rsrc.Kind()

	sameKind := strings.EqualFold(strings.TrimSpace(req.LeftKind), strings.TrimSpace(req.RightKind))
	if (sameKind || m.sameSource(lsrc, rsrc)) && diffRootsNested(lk, req.LeftPath, req.RightPath) {
		return nil, errDiffRootsNested
	}

	opts := DiffOptions{ContentVerify: req.ContentVerify && diffContentVerifySupported(lk, rk)}
	profile := ProfileFor(lk, rk, opts)

	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg      sync.WaitGroup
		results [2]*ScanResult
		errs    [2]error
	)
	for i, src := range [2]FileSource{lsrc, rsrc} {
		root := req.LeftPath
		if i == 1 {
			root = req.RightPath
		}
		wg.Add(1)
		go func(i int, src FileSource, root string) {
			defer wg.Done()
			res, sErr := NewTreeScanner(src).Scan(sctx, root, m.diffProgressEmitter(diffSides[i]))
			results[i], errs[i] = res, sErr
			if sErr != nil {
				cancel() // diğer tarafın taraması boşa sürmesin
				return
			}
			// Son toplamlar kısıtlamasız bir kez bildirilir (kısıtlama ara
			// olayları yutmuş olabilir).
			m.emitDiffProgress(diffSides[i], res.Dirs, res.Files)
		}(i, src, root)
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for i, sErr := range errs {
		// Bir tarafın hatası diğerini iptal eder; asıl hatayı bildir.
		if sErr != nil && !errors.Is(sErr, context.Canceled) {
			return nil, fmt.Errorf("%s taraf taranamadı: %w", diffSideName(diffSides[i]), sErr)
		}
	}
	for i, sErr := range errs {
		if sErr != nil {
			return nil, fmt.Errorf("%s taraf taranamadı: %w", diffSideName(diffSides[i]), sErr)
		}
	}

	kinds := [2]FileSourceKind{lk, rk}
	md5 := func(ctx context.Context, side DiffSide, e ScanEntry) (string, error) {
		kind := kinds[0]
		if side == DiffSideRight {
			kind = kinds[1]
		}
		if kind != SourceLocal || e.IsDir {
			return "", nil // MD5 yok → içerik doğrulanamaz (modified)
		}
		return diffLocalMD5(ctx, e.FullPath)
	}
	items, sum, same, child, err := BuildDiff(ctx, results[0], results[1], profile, opts, md5)
	if err != nil {
		return nil, err
	}

	id, err := newDiffID()
	if err != nil {
		return nil, err
	}
	return &DiffSet{
		ID:              id,
		CreatedAt:       time.Now(),
		Left:            DiffRoot{SourceKind: req.LeftKind, RootPath: req.LeftPath, Display: req.LeftPath},
		Right:           DiffRoot{SourceKind: req.RightKind, RootPath: req.RightPath, Display: req.RightPath},
		Profile:         profile,
		Options:         opts,
		Items:           items,
		Summary:         sum,
		State:           DiffStateReady,
		ScanErrors:      diffScanErrors(results[0], results[1]),
		SameFilesPerDir: same,
		ChildCount:      child,
		DirPaths:        diffDirPaths(results[0], results[1]),
	}, nil
}

// diffProgressEmitter bir tarafın tarama ilerlemesini en fazla 4/sn olayla
// bildirir. ScanProgress tek goroutine'den çağrıldığı için kilit gerekmez.
func (m *Manager) diffProgressEmitter(side DiffSide) ScanProgress {
	var last time.Time
	return func(dirs, files int64) {
		now := time.Now()
		if !last.IsZero() && now.Sub(last) < diffProgressInterval {
			return
		}
		last = now
		m.emitDiffProgress(side, dirs, files)
	}
}

func (m *Manager) emitDiffProgress(side DiffSide, dirs, files int64) {
	m.emitEvent("nc:diff_progress", map[string]interface{}{
		"side":  string(side),
		"dirs":  dirs,
		"files": files,
	})
}

func diffSideName(s DiffSide) string {
	if s == DiffSideLeft {
		return "sol"
	}
	return "sağ"
}

// diffContentVerifySupported "içerik doğrula" seçeneğinin geçerli olduğu
// çiftler: Yerel↔Yerel ve Yerel↔Drive (§9). Diğerlerinde seçenek kapalıdır.
func diffContentVerifySupported(l, r FileSourceKind) bool {
	ok := func(k FileSourceKind) bool { return k == SourceLocal || isDriveKind(k) }
	return ok(l) && ok(r) && (l == SourceLocal || r == SourceLocal)
}

// diffRootsNested iki kök aynıysa ya da biri diğerini (yol parçası
// sınırında) içeriyorsa true döner. Yerelde Windows ayracı ve sürücü harfi
// relPathFor kurallarıyla işlenir.
func diffRootsNested(kind FileSourceKind, a, b string) bool {
	if _, ok := relPathFor(kind, a, b); ok {
		return true
	}
	_, ok := relPathFor(kind, b, a)
	return ok
}

// diffSameSource iki tarafın aynı kaynak örneği olup olmadığını söyler
// (ör. "gdrive" ve "gdrive:default"). Karşılaştırılamayan türlerde false.
func diffSameSource(a, b FileSource) (same bool) {
	defer func() {
		if recover() != nil {
			same = false
		}
	}()
	return a == b
}

// diffLocalMD5 yerel dosyanın MD5'ini gdrive.CalculateFileMD5 ile hesaplar;
// ctx iptalinde beklemeden döner (hesaplama arka planda biter).
func diffLocalMD5(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	type out struct {
		sum string
		err error
	}
	ch := make(chan out, 1)
	go func() {
		s, err := gdrive.CalculateFileMD5(path)
		ch <- out{s, err}
	}()
	select {
	case o := <-ch:
		return o.sum, o.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// diffScanErrors iki tarafın okunamayan klasörlerini sıralı döner.
func diffScanErrors(l, r *ScanResult) []ScanError {
	out := []ScanError{}
	for i, res := range [2]*ScanResult{l, r} {
		start := len(out)
		for rel, msg := range res.Unreadable {
			out = append(out, ScanError{Side: diffSides[i], RelPath: rel, Message: msg})
		}
		part := out[start:]
		sort.Slice(part, func(a, b int) bool { return part[a].RelPath < part[b].RelPath })
	}
	return out
}

// newDiffID rastgele bir UUID (sürüm 4) üretir.
func newDiffID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("fark listesi kimliği üretilemedi: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
