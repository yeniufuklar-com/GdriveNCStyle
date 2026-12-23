package ncommander

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
)

// driveShortcutMimeType Drive kısayollarının türü; kısayollar takip edilmez.
const driveShortcutMimeType = "application/vnd.google-apps.shortcut"

// driveScanFields tarayıcının Files.List'te istediği alanlar.
const driveScanFields = "nextPageToken, files(id, name, mimeType, modifiedTime, size, md5Checksum, shortcutDetails, trashed)"

// driveScanPageSize Files.List sayfa boyutu (Drive üst sınırı).
const driveScanPageSize = 1000

// gdriveScanner Google Drive ağacını klasör kimlikleri üzerinden tarar
// (her klasör için yol çözümlemesi yapmadan). FullPath, GDriveFileSource.List'in
// verdiği sanal yol biçimindedir; işlemler aynı kaynak üzerinden bu yolla yapılır.
type gdriveScanner struct {
	src *GDriveFileSource
	// batched lists a whole level's folders with a few batched queries
	// instead of one query per folder (file search, search_scan_gdrive.go).
	batched bool
	// logf, when set, gets the one-time note that batched listing failed.
	logf func(msg string)
}

func newGDriveTreeScanner(src *GDriveFileSource) TreeScanner {
	return &gdriveScanner{src: src}
}

// listFolder bir klasörün tüm sayfalarını listeler. Her sayfa klasör başına
// zaman aşımıyla istenir; herhangi bir sayfa başarısızsa klasör okunamaz sayılır
// (eksik liste asla başarılı dönmez). Geri çekilme/yeniden deneme, servisin
// HTTP taşıyıcısındadır (gdrive.BackoffTransport), List ile aynı çağrı kalıbı.
func (g *gdriveScanner) listFolder(ctx context.Context, srv *drive.Service, folderID string) ([]*drive.File, error) {
	return g.listQuery(ctx, srv, fmt.Sprintf("'%s' in parents and trashed = false", folderID), driveScanFields)
}

// listQuery lists every page of one Files.List query (see listFolder).
func (g *gdriveScanner) listQuery(ctx context.Context, srv *drive.Service, q, fields string) ([]*drive.File, error) {
	timeout := diffDirTimeout(SourceGDrive)
	var all []*drive.File
	pageToken := ""
	for {
		token := pageToken
		page, err := listWithTimeout(ctx, timeout, func(lctx context.Context) (*drive.FileList, error) {
			call := srv.Files.List().Context(lctx).
				Q(q).
				Fields(googleapi.Field(fields)).
				SupportsAllDrives(true).
				IncludeItemsFromAllDrives(true).
				PageSize(driveScanPageSize)
			if token != "" {
				call = call.PageToken(token)
			}
			g.src.applyResourceKeys(call.Header())
			return call.Do()
		})
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, errDiffDirTimeout) {
				return nil, err
			}
			return nil, fmt.Errorf("Drive listeleme hatası: %w", err)
		}
		if page == nil {
			return nil, fmt.Errorf("Drive listeleme hatası: boş yanıt")
		}
		all = append(all, page.Files...)
		if page.NextPageToken == "" {
			return all, nil
		}
		pageToken = page.NextPageToken
	}
}

// Scan kökü tarar. Kök okunamazsa, "Benimle Paylaşılanlar" sanal köküyse ya
// da kaynak tek dosyalı bir paylaşım bağlantısıysa hata döner. Alt klasör
// hataları ve zaman aşımları Unreadable'a yazılır ve tarama sürer. ctx
// iptalinde ctx.Err() döner.
func (g *gdriveScanner) Scan(ctx context.Context, rootPath string, progress ScanProgress) (*ScanResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	src := g.src
	if src == nil {
		return nil, fmt.Errorf("Google Drive kaynağı yok")
	}
	if src.isSingleFileLink() {
		return nil, fmt.Errorf("tek dosyaya işaret eden Drive paylaşım bağlantısı karşılaştırılamaz")
	}
	if isSharedWithMeRoot(rootPath) {
		return nil, fmt.Errorf("'%s' sanal klasörü karşılaştırılamaz", SharedWithMeDisplayName)
	}
	srv := src.Service()
	if srv == nil {
		return nil, fmt.Errorf("Google Drive servisi bağlı değil")
	}

	rootID, err := src.ResolveFolderID(ctx, rootPath)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("kök klasör okunamadı: %s: %w", rootPath, err)
	}
	if rootID == "" || rootID == "." {
		rootID = src.effectiveRootID()
	}
	if rootID == SharedWithMeVirtualID {
		return nil, fmt.Errorf("'%s' sanal klasörü karşılaştırılamaz", SharedWithMeDisplayName)
	}
	rootVirtual := normalizeVirtualPath(rootPath)

	res := &ScanResult{
		Entries:      make(map[string][]ScanEntry),
		Unreadable:   make(map[string]string),
		SkippedPaths: make(map[string]string),
	}
	var mu sync.Mutex // res için tek kilit
	sink := scanSinkFrom(ctx)

	// record bir klasörün içeriğini sonuca yazar ve girilecek alt klasörleri
	// döner. Aynı klasörde aynı adı taşıyan öğelerin hepsi aynı anahtarın
	// dilimine eklenir; aynı adlı klasörler birleştirilmez ve içlerine
	// girilmez (bu yolun alt ağacı zaten işleme giremez, §7.3 kural 4).
	record := func(parent scanDirJob, files []*drive.File) scanDirResult {
		type item struct {
			f    *drive.File
			name string
			key  string
		}
		var out scanDirResult
		items := make([]item, 0, len(files))
		count := make(map[string]int, len(files))

		// skip atlanan öğeyi sayar; adı kökte adreslenebilir bir göreli yol
		// oluşturuyorsa ("/" içermeyen, "." / ".." olmayan) yolu da kaydeder.
		// "/" içeren bir ad başka bir kaynakta aynı yolu gösteremez.
		skip := func(name, reason string) {
			res.Skipped++
			if name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
				return
			}
			key := normName(name)
			if parent.rel != "" {
				key = parent.rel + "/" + key
			}
			res.SkippedPaths[key] = reason
		}

		mu.Lock()
		defer mu.Unlock()
		for _, f := range files {
			if f == nil || f.Trashed {
				continue
			}
			if f.MimeType == driveShortcutMimeType || f.ShortcutDetails != nil {
				skip(f.Name, SkipReasonShortcut)
				continue
			}
			name := getVirtualDisplayName(f.Name, f.MimeType)
			// Ayraç içeren ya da özel adlar sanal yol olarak adreslenemez.
			if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
				skip(name, SkipReasonUnaddressable)
				continue
			}
			key := normName(name)
			if parent.rel != "" {
				key = parent.rel + "/" + key
			}
			items = append(items, item{f: f, name: name, key: key})
			count[key]++
		}

		for _, it := range items {
			f := it.f
			isDir := f.MimeType == FolderMimeType
			var mt *time.Time
			if f.ModifiedTime != "" {
				if t, pErr := time.Parse(time.RFC3339, f.ModifiedTime); pErr == nil {
					utc := t.UTC()
					mt = &utc
				}
			}
			full := path.Join(parent.full, it.name)
			se := ScanEntry{
				RelPath:      it.key,
				Name:         normName(it.name),
				RawName:      it.name,
				IsDir:        isDir,
				Size:         f.Size,
				Mtime:        mt,
				Md5:          f.Md5Checksum,
				DriveID:      f.Id,
				MimeType:     f.MimeType,
				FullPath:     full,
				Uncomparable: isGoogleWorkspaceNative(f.MimeType),
				driveName:    f.Name,
			}
			if sink == nil || !sink.Discard {
				res.Entries[it.key] = append(res.Entries[it.key], se)
			}
			if sink != nil {
				out.batch = append(out.batch, se)
			}
			if isDir {
				res.Dirs++
				out.dirs++
				enter := count[it.key] == 1 || (sink != nil && sink.EnterDuplicateDirs)
				if enter && f.Id != "" {
					out.subdirs = append(out.subdirs, scanDirJob{full: full, rel: it.key, id: f.Id})
				}
			} else {
				res.Files++
				out.files++
			}
		}
		return out
	}

	// Kök: hata taramayı bitirir.
	rootFiles, err := g.listFolder(ctx, srv, rootID)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("kök klasör okunamadı: %s: %w", rootPath, err)
	}
	first := record(scanDirJob{full: rootVirtual, rel: "", id: rootID}, rootFiles)
	sink.visit("", first)

	visit := func(job scanDirJob) scanDirResult {
		files, lErr := g.listFolder(ctx, srv, job.id)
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
			r := record(job, files)
			sink.visit(job.rel, r)
			return r
		}
	}
	walk := runScanPool
	if g.batched {
		walk = func(ctx context.Context, workers int, first scanDirResult, visit func(scanDirJob) scanDirResult, progress ScanProgress) error {
			return g.walkBatched(ctx, srv, workers, first, record, visit, progress)
		}
	}
	if err := walk(ctx, diffScanConcurrency(SourceGDrive), first, visit, progress); err != nil {
		return nil, err
	}
	return res, nil
}
