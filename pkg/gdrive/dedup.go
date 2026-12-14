package gdrive

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/api/drive/v3"

	"gdrive_mirror_wails/pkg/i18n"
)

// DuplicateFolderGroup represents a group of folders that share the exact same name under a parent
type DuplicateFolderGroup struct {
	FolderName      string    `json:"folder_name"`
	PrimaryFolderID string    `json:"primary_folder_id"`
	PrimaryCreated  time.Time `json:"primary_created"`
	DuplicateIDs    []string  `json:"duplicate_ids"`
	TotalDuplicates int       `json:"total_duplicates"`
	MovedItems      int       `json:"moved_items"`
}

// DedupResult contains the summary of the deduplication operation
type DedupResult struct {
	TargetFolderID  string                 `json:"target_folder_id"`
	ScannedFolders  int                    `json:"scanned_folders"`
	DuplicateGroups int                    `json:"duplicate_groups"`
	MergedFolders   int                    `json:"merged_folders"`
	MovedItems      int                    `json:"moved_items"`
	TrashedFolders  int                    `json:"trashed_folders"`
	Details         []DuplicateFolderGroup `json:"details"`
	Message         string                 `json:"message"`
}

type DedupProgressEvent struct {
	ProcessedGroups int    `json:"processed_groups"`
	TotalGroups     int    `json:"total_groups"`
	CurrentFolder   string `json:"current_folder"`
	MergedFolders   int    `json:"merged_folders"`
	MovedItems      int    `json:"moved_items"`
	TrashedFolders  int    `json:"trashed_folders"`
	Percent         int    `json:"percent"`
}

type DedupFinishEvent struct {
	TargetFolderID  string `json:"target_folder_id"`
	DuplicateGroups int    `json:"duplicate_groups"`
	MergedFolders   int    `json:"merged_folders"`
	MovedItems      int    `json:"moved_items"`
	TrashedFolders  int    `json:"trashed_folders"`
	Stopped         bool   `json:"stopped"`
	Message         string `json:"message"`
}

type folderMeta struct {
	id          string
	name        string
	createdTime time.Time
}

// DedupEngine manages background deduplication with pause, resume, stop, progress and logging
type DedupEngine struct {
	srv           *drive.Service
	mu            sync.Mutex
	isRunning     atomic.Bool
	isPaused      atomic.Bool
	stopRequested atomic.Bool
	activeCancel  context.CancelFunc

	Logger       func(level string, msg string)
	EventEmitter func(event string, data interface{})
}

func NewDedupEngine(srv *drive.Service, logger func(string, string), eventEmitter func(string, interface{})) *DedupEngine {
	return &DedupEngine{
		srv:          srv,
		Logger:       logger,
		EventEmitter: eventEmitter,
	}
}

func (e *DedupEngine) UpdateService(srv *drive.Service) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.srv = srv
}

func (e *DedupEngine) IsRunning() bool {
	return e.isRunning.Load()
}

func (e *DedupEngine) IsPaused() bool {
	return e.isPaused.Load()
}

func (e *DedupEngine) Pause() {
	if e.isRunning.Load() {
		e.isPaused.Store(true)
		e.log("INFO", i18n.T("log_dedup_001", "Drive Mükerrer Klasör Birleştirme işlemi duraklatıldı."))
	}
}

func (e *DedupEngine) Resume() {
	if e.isRunning.Load() {
		e.isPaused.Store(false)
		e.log("INFO", i18n.T("log_dedup_002", "Drive Mükerrer Klasör Birleştirme işlemi devam ettiriliyor."))
	}
}

func (e *DedupEngine) Stop() {
	if e.isRunning.Load() {
		e.stopRequested.Store(true)
		e.isPaused.Store(false)
		e.mu.Lock()
		if e.activeCancel != nil {
			e.activeCancel()
		}
		e.mu.Unlock()
		e.log("WARNING", i18n.T("log_dedup_003", "Drive Mükerrer Klasör Birleştirme işlemi durduruluyor..."))
	}
}

func (e *DedupEngine) log(level string, msg string) {
	if e.Logger != nil {
		e.Logger(level, msg)
	}
}

func (e *DedupEngine) emit(event string, data interface{}) {
	if e.EventEmitter != nil {
		e.EventEmitter(event, data)
	}
}

func (e *DedupEngine) checkPauseAndStop(ctx context.Context) bool {
	for e.isPaused.Load() {
		if e.stopRequested.Load() || (ctx != nil && ctx.Err() != nil) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return e.stopRequested.Load() || (ctx != nil && ctx.Err() != nil)
}

// ScanDuplicateFolders lists folders under targetFolderID and identifies duplicate groups (dry-run preview)
func ScanDuplicateFolders(ctx context.Context, srv *drive.Service, targetFolderID string) (*DedupResult, error) {
	if srv == nil {
		return nil, fmt.Errorf("Google Drive servisi bağlı değil")
	}
	if targetFolderID == "" {
		targetFolderID = "root"
	}

	result := &DedupResult{
		TargetFolderID: targetFolderID,
		Details:        make([]DuplicateFolderGroup, 0),
	}

	q := fmt.Sprintf("'%s' in parents and mimeType = 'application/vnd.google-apps.folder' and trashed = false", targetFolderID)
	allFolders := make([]folderMeta, 0)
	pageToken := ""

	for {
		call := srv.Files.List().
			Q(q).
			Fields("nextPageToken, files(id, name, createdTime)").
			SupportsAllDrives(true).
			IncludeItemsFromAllDrives(true).
			PageSize(1000)

		if ctx != nil {
			call = call.Context(ctx)
		}
		if pageToken != "" {
			call = call.PageToken(pageToken)
		}

		res, err := call.Do()
		if err != nil {
			return nil, fmt.Errorf("klasörler listelenirken hata: %w", err)
		}

		for _, f := range res.Files {
			var created time.Time
			if f.CreatedTime != "" {
				if t, parseErr := time.Parse(time.RFC3339, f.CreatedTime); parseErr == nil {
					created = t
				}
			}
			allFolders = append(allFolders, folderMeta{
				id:          f.Id,
				name:        strings.TrimSpace(f.Name),
				createdTime: created,
			})
		}

		if res.NextPageToken == "" {
			break
		}
		pageToken = res.NextPageToken
	}

	result.ScannedFolders = len(allFolders)

	nameGroups := make(map[string][]folderMeta)
	for _, f := range allFolders {
		normKey := strings.ToLower(f.name)
		nameGroups[normKey] = append(nameGroups[normKey], f)
	}

	for _, group := range nameGroups {
		if len(group) <= 1 {
			continue
		}

		sort.Slice(group, func(i, j int) bool {
			if !group[i].createdTime.IsZero() && !group[j].createdTime.IsZero() {
				return group[i].createdTime.Before(group[j].createdTime)
			}
			return group[i].id < group[j].id
		})

		primary := group[0]
		dupMetas := group[1:]

		dupIDs := make([]string, 0, len(dupMetas))
		for _, d := range dupMetas {
			dupIDs = append(dupIDs, d.id)
		}

		result.DuplicateGroups++
		result.MergedFolders += len(dupMetas)
		result.Details = append(result.Details, DuplicateFolderGroup{
			FolderName:      primary.name,
			PrimaryFolderID: primary.id,
			PrimaryCreated:  primary.createdTime,
			DuplicateIDs:    dupIDs,
			TotalDuplicates: len(dupMetas),
		})
	}

	if result.DuplicateGroups == 0 {
		result.Message = fmt.Sprintf("Taranan %d klasör içinde mükerrer (aynı isimli) klasör bulunamadı.", result.ScannedFolders)
	} else {
		result.Message = fmt.Sprintf("%d adet mükerrer klasör grubu tespit edildi (%d adet fazla klasör birleştirilebilir).",
			result.DuplicateGroups, result.MergedFolders)
	}

	return result, nil
}

// StartDeduplicate starts background merging of duplicate folders with progress reporting and pause/stop controls
func (e *DedupEngine) StartDeduplicate(ctx context.Context, targetFolderID string) {
	if e.isRunning.Swap(true) {
		e.log("WARNING", i18n.T("log_dedup_004", "Mükerrer klasör birleştirme işlemi zaten çalışıyor."))
		return
	}

	e.isPaused.Store(false)
	e.stopRequested.Store(false)

	cancelCtx, cancel := context.WithCancel(ctx)
	e.mu.Lock()
	e.activeCancel = cancel
	srv := e.srv
	e.mu.Unlock()

	go func() {
		defer func() {
			e.mu.Lock()
			if e.activeCancel != nil {
				e.activeCancel = nil
			}
			e.mu.Unlock()
			cancel()
			e.isRunning.Store(false)
			e.isPaused.Store(false)
		}()

		if srv == nil {
			e.log("ERROR", i18n.T("log_dedup_005", "Google Drive servisi bağlı değil."))
			e.emit("dedup:finished", DedupFinishEvent{
				Message: "Google Drive servisi bağlı değil.",
				Stopped: true,
			})
			return
		}

		if targetFolderID == "" {
			targetFolderID = "root"
		}

		e.log("INFO", i18n.Tf("log_dedup_006", "Hedef Drive klasöründeki mükerrer klasörler taranıyor (Hedef ID: %s)...", targetFolderID))
		scanResult, err := ScanDuplicateFolders(cancelCtx, srv, targetFolderID)
		if err != nil {
			e.log("ERROR", i18n.Tf("log_dedup_007", "Mükerrer klasörler taranırken hata oluştu: %v", err))
			e.emit("dedup:finished", DedupFinishEvent{
				TargetFolderID: targetFolderID,
				Message:        fmt.Sprintf("Tarama hatası: %v", err),
				Stopped:        true,
			})
			return
		}

		totalGroups := len(scanResult.Details)
		if totalGroups == 0 {
			e.log("INFO", i18n.Tf("log_dedup_008", "Taranan %d klasör içinde mükerrer klasör bulunamadı. Klasörleriniz zaten temiz!", scanResult.ScannedFolders))
			e.emit("dedup:finished", DedupFinishEvent{
				TargetFolderID: targetFolderID,
				Message:        "Mükerrer klasör bulunamadı.",
				Stopped:        false,
			})
			return
		}

		e.log("INFO", i18n.Tf("log_dedup_009", "Toplam %d adet mükerrer klasör grubu bulundu (%d adet fazla klasör). Birleştirme başlatılıyor...", totalGroups, scanResult.MergedFolders))
		e.emit("dedup:start", map[string]interface{}{
			"target_folder_id": targetFolderID,
			"total_groups":     totalGroups,
			"merged_folders":   scanResult.MergedFolders,
		})

		totalMoved := 0
		totalTrashed := 0
		processedGroups := 0

		for i, group := range scanResult.Details {
			if e.checkPauseAndStop(cancelCtx) {
				e.log("WARNING", i18n.T("log_dedup_010", "Mükerrer klasör birleştirme işlemi kullanıcı tarafından durduruldu."))
				e.emit("dedup:finished", DedupFinishEvent{
					TargetFolderID:  targetFolderID,
					DuplicateGroups: totalGroups,
					MergedFolders:   processedGroups,
					MovedItems:      totalMoved,
					TrashedFolders:  totalTrashed,
					Stopped:         true,
					Message:         "İşlem kullanıcı tarafından durduruldu.",
				})
				return
			}

			e.log("INFO", i18n.Tf("log_dedup_011", "🧹 [%d/%d] Mükerrer Klasör Grubu İşleniyor: '%s' (%d adet kopya) -> Ana Klasör ID: '%s'",
				i+1, totalGroups, group.FolderName, len(group.DuplicateIDs), group.PrimaryFolderID))

			percent := int((float64(i) / float64(totalGroups)) * 100)
			e.emit("dedup:progress", DedupProgressEvent{
				ProcessedGroups: i,
				TotalGroups:     totalGroups,
				CurrentFolder:   group.FolderName,
				MergedFolders:   processedGroups,
				MovedItems:      totalMoved,
				TrashedFolders:  totalTrashed,
				Percent:         percent,
			})

			for _, dupID := range group.DuplicateIDs {
				if e.checkPauseAndStop(cancelCtx) {
					e.log("WARNING", i18n.T("log_dedup_012", "Mükerrer klasör birleştirme işlemi durduruldu."))
					e.emit("dedup:finished", DedupFinishEvent{
						TargetFolderID:  targetFolderID,
						DuplicateGroups: totalGroups,
						MergedFolders:   processedGroups,
						MovedItems:      totalMoved,
						TrashedFolders:  totalTrashed,
						Stopped:         true,
						Message:         "İşlem durduruldu.",
					})
					return
				}

				e.log("INFO", i18n.Tf("log_dedup_013", "  ↳ Kopya klasör inceleniyor (ID: %s)...", dupID))
				err := e.mergeFolderRecursive(cancelCtx, srv, group.PrimaryFolderID, dupID, group.FolderName, &totalMoved, &totalTrashed)
				if err != nil && cancelCtx.Err() != nil {
					return
				}
				processedGroups++
			}
		}

		// Final 100% progress
		e.emit("dedup:progress", DedupProgressEvent{
			ProcessedGroups: totalGroups,
			TotalGroups:     totalGroups,
			CurrentFolder:   "Tamamlandı",
			MergedFolders:   processedGroups,
			MovedItems:      totalMoved,
			TrashedFolders:  totalTrashed,
			Percent:         100,
		})

		finishMsg := i18n.Tf("log_dedup_027", "Mükerrer klasör birleştirmesi tamamlandı! Toplam %d grupta %d adet klasör birleştirildi, %d dosya ana klasörlere aktarıldı, %d kopya çöpe atıldı.",
			totalGroups, processedGroups, totalMoved, totalTrashed)
		e.log("INFO", finishMsg)

		e.emit("dedup:finished", DedupFinishEvent{
			TargetFolderID:  targetFolderID,
			DuplicateGroups: totalGroups,
			MergedFolders:   processedGroups,
			MovedItems:      totalMoved,
			TrashedFolders:  totalTrashed,
			Stopped:         false,
			Message:         finishMsg,
		})
	}()
}

// mergeFolderRecursive merges all contents of dupFolderID into primaryFolderID recursively.
// If a subfolder exists in both, it recursively merges them instead of creating duplicate subfolders.
func (e *DedupEngine) mergeFolderRecursive(
	ctx context.Context,
	srv *drive.Service,
	primaryFolderID string,
	dupFolderID string,
	folderPath string,
	totalMoved *int,
	totalTrashed *int,
) error {
	if e.checkPauseAndStop(ctx) {
		return ctx.Err()
	}

	// 1. Fetch all direct child items in dupFolderID
	childQ := fmt.Sprintf("'%s' in parents and trashed = false", dupFolderID)
	dupChildren, err := listFolderItems(ctx, srv, childQ)
	if err != nil {
		e.log("WARNING", i18n.Tf("log_dedup_014", "  ↳ Klasör içeriği listelenemedi ('%s'): %v", folderPath, err))
		return err
	}

	var files []*drive.File
	var subfolders []*drive.File
	for _, item := range dupChildren {
		if item.MimeType == "application/vnd.google-apps.folder" {
			subfolders = append(subfolders, item)
		} else {
			files = append(files, item)
		}
	}

	// 2. Move files directly to primaryFolderID
	for _, file := range files {
		if e.checkPauseAndStop(ctx) {
			return ctx.Err()
		}

		updateCall := srv.Files.Update(file.Id, nil).
			AddParents(primaryFolderID).
			RemoveParents(dupFolderID).
			SupportsAllDrives(true).
			Context(ctx)

		if _, mvErr := updateCall.Do(); mvErr == nil {
			*totalMoved++
			e.log("INFO", i18n.Tf("log_dedup_015", "    ↳ Dosya aktarıldı: '%s' ➔ '%s'", file.Name, folderPath))
		} else {
			e.log("WARNING", i18n.Tf("log_dedup_016", "    ↳ Dosya aktarılamadı ('%s'): %v", file.Name, mvErr))
		}
	}

	// 3. Handle subfolders: Check existing subfolders in primaryFolderID
	if len(subfolders) > 0 {
		primaryQ := fmt.Sprintf("'%s' in parents and mimeType = 'application/vnd.google-apps.folder' and trashed = false", primaryFolderID)
		primarySubfolders, pErr := listFolderItems(ctx, srv, primaryQ)
		if pErr != nil {
			primarySubfolders = nil
		}

		// Pre-deduplicate existing subfolders under primaryFolderID if any duplicates already exist
		subGroups := make(map[string][]*drive.File)
		for _, ps := range primarySubfolders {
			norm := strings.ToLower(strings.TrimSpace(ps.Name))
			subGroups[norm] = append(subGroups[norm], ps)
		}

		primarySubMap := make(map[string]*drive.File)
		for norm, group := range subGroups {
			if len(group) == 1 {
				primarySubMap[norm] = group[0]
				continue
			}

			// Sort oldest first
			sort.Slice(group, func(i, j int) bool {
				tI, _ := time.Parse(time.RFC3339, group[i].CreatedTime)
				tJ, _ := time.Parse(time.RFC3339, group[j].CreatedTime)
				if !tI.IsZero() && !tJ.IsZero() {
					return tI.Before(tJ)
				}
				return group[i].Id < group[j].Id
			})

			oldestPrimary := group[0]
			for _, dupPrimary := range group[1:] {
				if e.checkPauseAndStop(ctx) {
					return ctx.Err()
				}
				e.log("INFO", i18n.Tf("log_dedup_017", "    📂 Ana klasör içi mükerrer alt klasör birleştiriliyor: '%s' (ID: %s ➔ En Eski ID: %s)",
					dupPrimary.Name, dupPrimary.Id, oldestPrimary.Id))
				_ = e.mergeFolderRecursive(ctx, srv, oldestPrimary.Id, dupPrimary.Id, folderPath+"/"+oldestPrimary.Name, totalMoved, totalTrashed)
			}
			primarySubMap[norm] = oldestPrimary
		}

		for _, subfolder := range subfolders {
			if e.checkPauseAndStop(ctx) {
				return ctx.Err()
			}

			normSubName := strings.ToLower(strings.TrimSpace(subfolder.Name))
			existingPrimarySub, exists := primarySubMap[normSubName]
			subPath := folderPath + "/" + subfolder.Name

			if !exists {
				// No duplicate in primary: Simply move the entire subfolder into primary!
				NoteDriveItemChanged(srv, subfolder.Id) // WP6: resolver entry moves
				updateCall := srv.Files.Update(subfolder.Id, nil).
					AddParents(primaryFolderID).
					RemoveParents(dupFolderID).
					SupportsAllDrives(true).
					Context(ctx)

				_, mvErr := updateCall.Do()
				NoteDriveItemChanged(srv, subfolder.Id) // WP6: again after the move (no stale re-cache)
				if mvErr == nil {
					*totalMoved++
					primarySubMap[normSubName] = subfolder
					e.log("INFO", i18n.Tf("log_dedup_018", "    ↳ Benzersiz alt klasör taşındı: '%s' ➔ '%s'", subfolder.Name, folderPath))
				} else {
					e.log("WARNING", i18n.Tf("log_dedup_019", "    ↳ Alt klasör taşınamadı ('%s'): %v", subfolder.Name, mvErr))
				}
			} else {
				// Duplicate subfolder exists! Compare CreatedTime to preserve the oldest subfolder
				tPrimary, _ := time.Parse(time.RFC3339, existingPrimarySub.CreatedTime)
				tDup, _ := time.Parse(time.RFC3339, subfolder.CreatedTime)

				dupIsOlder := false
				if !tDup.IsZero() && !tPrimary.IsZero() {
					dupIsOlder = tDup.Before(tPrimary)
				}

				if dupIsOlder {
					e.log("INFO", i18n.Tf("log_dedup_020", "    📂 Ortak alt klasör tespit edildi: '%s' (Kopya klasördeki daha eski: %s < %s). En eski alt klasör korunuyor...",
						subfolder.Name, subfolder.CreatedTime, existingPrimarySub.CreatedTime))

					// 1. Move the older subfolder under primaryFolderID
					NoteDriveItemChanged(srv, subfolder.Id) // WP6
					mvOldCall := srv.Files.Update(subfolder.Id, nil).
						AddParents(primaryFolderID).
						RemoveParents(dupFolderID).
						SupportsAllDrives(true).
						Context(ctx)

					_, mvErr := mvOldCall.Do()
					NoteDriveItemChanged(srv, subfolder.Id) // WP6: again after the move
					if mvErr != nil {
						e.log("WARNING", i18n.Tf("log_dedup_021", "    ↳ En eski alt klasör ana klasöre taşınamadı: %v, yedek akış deneniyor", mvErr))
						_ = e.mergeFolderRecursive(ctx, srv, existingPrimarySub.Id, subfolder.Id, subPath, totalMoved, totalTrashed)
						continue
					}
					*totalMoved++

					// 2. Now merge the newer existingPrimarySub into the older subfolder
					// This moves all files from existingPrimarySub into subfolder and trashes existingPrimarySub
					_ = e.mergeFolderRecursive(ctx, srv, subfolder.Id, existingPrimarySub.Id, subPath, totalMoved, totalTrashed)

					// 3. Update primarySubMap so future occurrences merge into this oldest subfolder
					primarySubMap[normSubName] = subfolder
				} else {
					e.log("INFO", i18n.Tf("log_dedup_022", "    📂 Ortak alt klasör tespit edildi: '%s' (Ana klasördeki daha eski veya eşit: %s <= %s). Birleştiriliyor...",
						subfolder.Name, existingPrimarySub.CreatedTime, subfolder.CreatedTime))

					// existingPrimarySub is older (or same age).
					// Recursively merge subfolder into existingPrimarySub (files moved, subfolders merged, subfolder trashed).
					_ = e.mergeFolderRecursive(ctx, srv, existingPrimarySub.Id, subfolder.Id, subPath, totalMoved, totalTrashed)
				}
			}
		}
	}

	// 4. Trash the duplicate folder only if it is really empty now. Moves above
	// may have failed (permissions, quota, network); trashing a folder that
	// still holds items would send them to the trash too.
	if e.checkPauseAndStop(ctx) {
		return ctx.Err()
	}
	remaining, lErr := listFolderItems(ctx, srv, fmt.Sprintf("'%s' in parents and trashed = false", dupFolderID))
	if lErr != nil {
		e.log("WARNING", i18n.Tf("log_dedup_023", "  ↳ Mükerrer klasörün boş olduğu doğrulanamadı, çöpe taşınmadı ('%s'): %v", folderPath, lErr))
		return lErr
	}
	if len(remaining) > 0 {
		e.log("WARNING", i18n.Tf("log_dedup_024", "  ↳ Mükerrer klasörde %d öğe taşınamadan kaldı, klasör çöpe taşınmadı ('%s', ID: %s)", len(remaining), folderPath, dupFolderID))
		return fmt.Errorf("mükerrer klasör boş değil (%d öğe kaldı): %s", len(remaining), folderPath)
	}

	NoteDriveItemChanged(srv, dupFolderID) // WP6: never resolve to a trashed duplicate
	trashCall := srv.Files.Update(dupFolderID, &drive.File{Trashed: true}).
		SupportsAllDrives(true).
		Context(ctx)

	_, trErr := trashCall.Do()
	NoteDriveItemChanged(srv, dupFolderID) // WP6: again after the trash
	if trErr == nil {
		*totalTrashed++
		e.log("INFO", i18n.Tf("log_dedup_025", "  ↳ Boşalan mükerrer klasör çöpe taşındı: '%s' (ID: %s)", folderPath, dupFolderID))
	} else {
		e.log("WARNING", i18n.Tf("log_dedup_026", "  ↳ Mükerrer klasör çöpe taşınamadı ('%s'): %v", folderPath, trErr))
	}

	return nil
}

func listFolderItems(ctx context.Context, srv *drive.Service, query string) ([]*drive.File, error) {
	var items []*drive.File
	pageToken := ""
	for {
		call := srv.Files.List().
			Q(query).
			Fields("nextPageToken, files(id, name, mimeType, createdTime)").
			SupportsAllDrives(true).
			IncludeItemsFromAllDrives(true).
			PageSize(1000)

		if ctx != nil {
			call = call.Context(ctx)
		}
		if pageToken != "" {
			call = call.PageToken(pageToken)
		}

		res, err := call.Do()
		if err != nil {
			return items, err
		}

		items = append(items, res.Files...)
		if res.NextPageToken == "" {
			break
		}
		pageToken = res.NextPageToken
	}
	return items, nil
}
