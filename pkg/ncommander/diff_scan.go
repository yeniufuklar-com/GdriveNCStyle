package ncommander

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/unicode/norm"
)

// ScanEntry bir taramada bulunan tek öğe. RelPath ve Name NFC'ye
// normalize edilmiştir; FullPath kaynağın döndürdüğü özgün yoldur (işlemler
// bu yol üzerinden yapılır).
type ScanEntry struct {
	RelPath string
	Name    string
	// RawName: the name exactly as the source lists it (not normalized);
	// a move enqueued from a verifying scan names its targets with it.
	RawName      string
	IsDir        bool
	Size         int64
	Mtime        *time.Time
	Md5          string
	DriveID      string
	MimeType     string
	FullPath     string
	Uncomparable bool
	driveName    string // stored Drive name (Name may add an export extension)
}

// ScanResult bir kökün tarama sonucu. Entries anahtarı NFC-normalize edilmiş
// göreli yoldur; dilim birden fazla elemanlıysa o yol mükerrerdir.
// Unreadable: okunamayan/zaman aşımına uğrayan klasörün göreli yolu → mesaj
// (alt ağacı taranmamıştır). Files/Dirs yalnızca kaydedilen öğeleri sayar.
// Skipped atlanan her öğeyi sayar; SkippedPaths bunlardan kök altında
// adreslenebilen göreli yolu olanları (NFC) nedeniyle tutar: "symlink",
// "special", "virtual", "shortcut", "unaddressable_name". BuildDiff karşı
// taraftaki aynı yolu bunlara göre işlem dışı bırakır.
type ScanResult struct {
	Entries      map[string][]ScanEntry
	Unreadable   map[string]string
	SkippedPaths map[string]string
	Skipped      int64
	Files        int64
	Dirs         int64
}

// Atlanan öğe nedenleri (ScanResult.SkippedPaths değerleri).
const (
	SkipReasonSymlink       = "symlink"
	SkipReasonSpecial       = "special"
	SkipReasonVirtual       = "virtual"
	SkipReasonShortcut      = "shortcut"
	SkipReasonUnaddressable = "unaddressable_name"
)

// ScanProgress tarama ilerlemesini bildirir (taranan klasör ve dosya sayısı).
// Tek bir goroutine'den, sırayla çağrılır.
type ScanProgress func(dirs, files int64)

// TreeScanner bir kökü alt klasörleriyle birlikte tarar.
type TreeScanner interface {
	Scan(ctx context.Context, rootPath string, progress ScanProgress) (*ScanResult, error)
}

// NewTreeScanner kaynak türüne uygun tarayıcıyı döner.
func NewTreeScanner(src FileSource) TreeScanner {
	switch src.Kind() {
	case SourceGDrive, SourceGDriveLink:
		if gd, ok := src.(*GDriveFileSource); ok {
			return newGDriveTreeScanner(gd)
		}
		return &genericScanner{src: src}
	default:
		return &genericScanner{src: src}
	}
}

// diffDirTimeoutOverride sıfırdan büyükse klasör başına zaman aşımının yerine
// geçer (testler için).
var diffDirTimeoutOverride time.Duration

func diffScanConcurrency(kind FileSourceKind) int {
	switch kind {
	case SourceLocal:
		return 8
	case SourceFTP:
		return 2
	case SourceSFTP, SourceNCShare:
		return 4
	case SourceDropbox:
		return 4
	case SourceGDrive, SourceGDriveLink:
		return 6
	}
	return 4
}

func diffDirTimeout(kind FileSourceKind) time.Duration {
	if diffDirTimeoutOverride > 0 {
		return diffDirTimeoutOverride
	}
	if kind == SourceLocal {
		return 10 * time.Second
	}
	return 60 * time.Second
}

// normName bir adı (veya göreli yolu) Unicode NFC'ye normalize eder.
func normName(s string) string {
	return norm.NFC.String(s)
}

// isWindowsStylePath sürücü harfli (C:...) ya da UNC (\\sunucu) yolları tanır.
func isWindowsStylePath(p string) bool {
	if strings.HasPrefix(p, `\\`) {
		return true
	}
	if len(p) >= 2 && p[1] == ':' {
		c := p[0]
		return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
	}
	return false
}

// relPathFor full yolunun root'a göre göreli yolunu "/" ayraçlı, baştaki ve
// sondaki "/" olmadan döner; kökün kendisi için "". full root'un altında
// değilse false döner. Yerel kaynakta Windows ayracı ve sürücü harfi
// (çalışılan işletim sisteminden bağımsız olarak) işlenir; POSIX yollarında
// "\" ad karakteridir ve korunur.
func relPathFor(kind FileSourceKind, root, full string) (string, bool) {
	windows := kind == SourceLocal && (runtime.GOOS == "windows" || isWindowsStylePath(root) || isWindowsStylePath(full))
	if windows {
		root = strings.ReplaceAll(root, `\`, "/")
		full = strings.ReplaceAll(full, `\`, "/")
	}
	if root == "" {
		root = "/"
	}
	root = path.Clean(root)
	full = path.Clean(full)

	equal := root == full
	if windows {
		equal = strings.EqualFold(root, full)
	}
	if equal {
		return "", true
	}
	prefix := root
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	if len(full) <= len(prefix) {
		return "", false
	}
	head := full[:len(prefix)]
	if windows {
		if !strings.EqualFold(head, prefix) {
			return "", false
		}
	} else if head != prefix {
		return "", false
	}
	rel := strings.Trim(full[len(prefix):], "/")
	if rel == "" || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return rel, true
}

// genericScanner FileSource.List üzerinden yürüyen tarayıcı (Yerel, FTP,
// SFTP, NCShare).
type genericScanner struct {
	src FileSource
}

type scanDirJob struct {
	full string // kaynağın klasör yolu (Drive: sanal yol)
	rel  string // NFC göreli yol ("" = kök)
	id   string // Drive klasör kimliği (yalnızca Drive tarayıcısı)
}

type scanDirResult struct {
	subdirs []scanDirJob
	files   int64
	dirs    int64
	err     error       // yalnızca ctx iptali; diğer hatalar Unreadable'a yazılır
	batch   []ScanEntry // klasörün kaydedilen girdileri (yalnızca ScanSink varken)
}

// ScanSink bir taramayı akış halinde izler (dosya arama): Visit her klasörün
// kaydedilen girdileriyle bir kez, kilit dışında ve aynı anda birden çok
// işçiden çağrılabilir; Unreadable okunamayan alt klasörde çağrılır. Discard
// girdileri ScanResult.Entries'e yazmaz (sayaçlar ve gezinti aynı kalır).
// EnterDuplicateDirs Drive'da aynı adlı kardeş klasörlerin içine de girer
// (fark listesi bunları atlar; aramada içerikleri de bulunmalı).
type ScanSink struct {
	Visit              func(parentRel string, entries []ScanEntry)
	Unreadable         func(rel, reason string)
	Discard            bool
	EnterDuplicateDirs bool
}

type scanSinkKey struct{}

// WithScanSink taramaya bir ScanSink bağlar.
func WithScanSink(ctx context.Context, s *ScanSink) context.Context {
	return context.WithValue(ctx, scanSinkKey{}, s)
}

func scanSinkFrom(ctx context.Context) *ScanSink {
	s, _ := ctx.Value(scanSinkKey{}).(*ScanSink)
	return s
}

func (s *ScanSink) visit(parentRel string, r scanDirResult) {
	if s != nil && s.Visit != nil && len(r.batch) > 0 {
		s.Visit(parentRel, r.batch)
	}
}

func (s *ScanSink) unreadable(rel, reason string) {
	if s != nil && s.Unreadable != nil {
		s.Unreadable(rel, reason)
	}
}

type listOutcome struct {
	entries []FileEntry
	special map[int]bool // yerel kaynakta aygıt/kanal/soket dosyaları
	err     error
}

var errDiffDirTimeout = errors.New("klasör listeleme zaman aşımına uğradı")

// errDiffForeignEntry: kaynak, listelenen klasörün altında olmayan bir yol
// döndürdü (kök farklı biçimde adreslenmiş olabilir); tarama başarısız olur.
var errDiffForeignEntry = errors.New("kaynak, taranan klasörün dışında bir yol döndürdü")

// statRootDir kökü klasör başına zaman aşımıyla Stat eder; klasör değilse
// hata döner.
func (g *genericScanner) statRootDir(ctx context.Context, rootPath string) error {
	st, err := listWithTimeout(ctx, diffDirTimeout(g.src.Kind()), func(lctx context.Context) (*FileEntry, error) {
		return g.src.Stat(lctx, rootPath)
	})
	if err != nil {
		return err
	}
	if st == nil || !st.IsDir {
		return fmt.Errorf("klasör değil: %s", rootPath)
	}
	return nil
}

// listWithTimeout fn'i klasör başına zaman aşımıyla çalıştırır. fn ctx'e uymasa
// bile çağıran zaman aşımında ya da iptalde döner (fn goroutine'i arka planda
// biter). Süresi dolmuş bir listeleme hata dönmese de eksik olabilir (ctx'i
// yutan List): bu durumda da zaman aşımı hatası döner.
func listWithTimeout[T any](ctx context.Context, timeout time.Duration, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	lctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	deadline, _ := lctx.Deadline()

	type outcome struct {
		v   T
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		v, err := fn(lctx)
		ch <- outcome{v, err}
	}()

	timedOut := func() (T, error) {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		return zero, fmt.Errorf("%w (%s)", errDiffDirTimeout, timeout)
	}
	select {
	case out := <-ch:
		if ctx.Err() != nil || lctx.Err() != nil || !time.Now().Before(deadline) {
			return timedOut()
		}
		return out.v, out.err
	case <-lctx.Done():
		return timedOut()
	}
}

// listDir klasörü zaman aşımıyla listeler (bkz. listWithTimeout).
func (g *genericScanner) listDir(ctx context.Context, dir string) ([]FileEntry, map[int]bool, error) {
	out, err := listWithTimeout(ctx, diffDirTimeout(g.src.Kind()), func(lctx context.Context) (listOutcome, error) {
		o := g.listNow(lctx, dir)
		return o, o.err
	})
	if err != nil {
		return nil, nil, err
	}
	return out.entries, out.special, nil
}

func (g *genericScanner) listNow(ctx context.Context, dir string) listOutcome {
	local := g.src.Kind() == SourceLocal
	if local {
		// LocalFileSource.List olmayan yolda sürücü listesine düşer; bu,
		// boş bir klasör gibi görünüp karşı tarafta silme adayı üretirdi.
		info, err := os.Stat(dir)
		if err != nil {
			return listOutcome{err: err}
		}
		if !info.IsDir() {
			return listOutcome{err: fmt.Errorf("klasör değil: %s", dir)}
		}
	}
	entries, err := g.src.List(ctx, dir)
	if err != nil {
		return listOutcome{err: err}
	}
	var special map[int]bool
	if local {
		for i, e := range entries {
			if e.IsDir || e.IsSymlink || e.IsVirtual {
				continue
			}
			fi, lErr := os.Lstat(e.FullPath)
			if lErr != nil {
				continue
			}
			if fi.Mode()&(os.ModeDevice|os.ModeCharDevice|os.ModeNamedPipe|os.ModeSocket) != 0 {
				if special == nil {
					special = make(map[int]bool)
				}
				special[i] = true
			}
		}
	}
	return listOutcome{entries: entries, special: special}
}

// Scan kökü tarar. Kök okunamazsa hata döner; alt klasör hataları ve zaman
// aşımları Unreadable'a yazılır ve tarama sürer. ctx iptalinde ctx.Err() döner.
func (g *genericScanner) Scan(ctx context.Context, rootPath string, progress ScanProgress) (*ScanResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if g.src.Kind() == SourceNCShare {
		ctx = WithNCShareScanID(ctx, NewNCShareScanID())
	}
	res := &ScanResult{
		Entries:      make(map[string][]ScanEntry),
		Unreadable:   make(map[string]string),
		SkippedPaths: make(map[string]string),
	}
	var mu sync.Mutex // res için tek kilit
	sink := scanSinkFrom(ctx)

	kind := g.src.Kind()

	// record bir klasörün (göreli yolu parentRel) içeriğini sonuca yazar ve
	// alt klasörleri döner. Listelenen klasörün doğrudan altında olmayan bir
	// öğe (kökün dışı, kökün kendisi ya da başka bir klasör) kaynağın yolu
	// farklı biçimlendirdiğini gösterir: tarama tümüyle başarısız olur
	// (anti-hedef: yanlış adreslenen kök boş taranıp karşı tarafta silme
	// adayı üretmesin).
	record := func(parentRel string, entries []FileEntry, special map[int]bool) (scanDirResult, error) {
		var out scanDirResult
		mu.Lock()
		defer mu.Unlock()
		for i, e := range entries {
			rel, ok := relPathFor(kind, rootPath, e.FullPath)
			key := normName(rel)
			if !ok || rel == "" || diffParent(key) != parentRel {
				return scanDirResult{}, fmt.Errorf("%w: %q (kök %q, klasör %q)", errDiffForeignEntry, e.FullPath, rootPath, parentRel)
			}
			if e.IsSymlink || e.IsVirtual || special[i] {
				res.Skipped++
				reason := SkipReasonVirtual
				switch {
				case e.IsSymlink:
					reason = SkipReasonSymlink
				case special[i]:
					reason = SkipReasonSpecial
				}
				res.SkippedPaths[key] = reason
				continue
			}
			var mt *time.Time
			if e.ModifiedUtc != nil {
				t := *e.ModifiedUtc
				mt = &t
			}
			se := ScanEntry{
				RelPath:  key,
				Name:     normName(e.Name),
				RawName:  e.Name,
				IsDir:    e.IsDir,
				Size:     e.Size,
				Mtime:    mt,
				Md5:      e.Md5Checksum,
				DriveID:  e.DriveID,
				MimeType: e.MimeType,
				FullPath: e.FullPath,

				driveName: e.driveName,
			}
			if sink == nil || !sink.Discard {
				res.Entries[key] = append(res.Entries[key], se)
			}
			if sink != nil {
				out.batch = append(out.batch, se)
			}
			if e.IsDir {
				res.Dirs++
				out.dirs++
				out.subdirs = append(out.subdirs, scanDirJob{full: e.FullPath, rel: key})
			} else {
				res.Files++
				out.files++
			}
		}
		return out, nil
	}

	// Yerel olmayan kökler önce Stat ile doğrulanır: FTP'de olmayan bir
	// klasörün LIST'i boş dönebilir ve boş bir kök gibi görünürdü.
	if kind != SourceLocal {
		if err := g.statRootDir(ctx, rootPath); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("kök klasör okunamadı: %s: %w", rootPath, err)
		}
	}

	// Kök: hata taramayı bitirir.
	rootEntries, rootSpecial, err := g.listDir(ctx, rootPath)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("kök klasör okunamadı: %s: %w", rootPath, err)
	}
	first, err := record("", rootEntries, rootSpecial)
	if err != nil {
		return nil, err
	}
	sink.visit("", first)

	visit := func(job scanDirJob) scanDirResult {
		entries, special, lErr := g.listDir(ctx, job.full)
		switch {
		case lErr != nil && ctx.Err() != nil:
			return scanDirResult{err: ctx.Err()}
		case lErr != nil:
			mu.Lock()
			res.Unreadable[job.rel] = lErr.Error()
			mu.Unlock()
			sink.unreadable(job.rel, lErr.Error())
			return scanDirResult{}
		default:
			r, rErr := record(job.rel, entries, special)
			if rErr != nil {
				return scanDirResult{err: rErr}
			}
			sink.visit(job.rel, r)
			return r
		}
	}
	if err := runScanPool(ctx, diffScanConcurrency(kind), first, visit, progress); err != nil {
		return nil, err
	}
	return res, nil
}

// runScanPool kökün sonucundan (first) başlayarak alt klasörleri workers
// işçiyle gezer. visit bir klasörü listeler ve sonuca yazar (okunamayanlar
// dahil); r.err yalnızca ctx iptalidir ve taramayı bitirir. progress tek
// goroutine'den (çağırandan), sırayla çağrılır.
func runScanPool(ctx context.Context, workers int, first scanDirResult, visit func(scanDirJob) scanDirResult, progress ScanProgress) error {
	dirs, files := first.dirs, first.files
	if progress != nil {
		progress(dirs, files)
	}

	// İş havuzu: koordinatör kuyruğu tutar, işçiler klasörleri listeler.
	jobs := make(chan scanDirJob)
	results := make(chan scanDirResult)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobs {
				r := visit(job)
				select {
				case results <- r:
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	queue := first.subdirs
	inflight := 0
	var scanErr error
	for scanErr == nil && (len(queue) > 0 || inflight > 0) {
		var send chan scanDirJob
		var next scanDirJob
		if len(queue) > 0 {
			send = jobs
			next = queue[len(queue)-1]
		}
		select {
		case send <- next:
			queue = queue[:len(queue)-1]
			inflight++
		case r := <-results:
			inflight--
			if r.err != nil {
				scanErr = r.err
				break
			}
			queue = append(queue, r.subdirs...)
			dirs += r.dirs
			files += r.files
			if progress != nil {
				progress(dirs, files)
			}
		case <-ctx.Done():
			scanErr = ctx.Err()
		}
	}
	close(jobs)
	wg.Wait()

	if scanErr != nil {
		return scanErr
	}
	return ctx.Err()
}
