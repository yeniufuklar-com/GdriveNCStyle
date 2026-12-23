package ncommander

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"gdrive_mirror_wails/pkg/i18n"
)

// MergeFoldersResult contains summary information for a folder merge operation
type MergeFoldersResult struct {
	MergedFoldersCount int      `json:"merged_folders_count"`
	MovedFilesCount    int      `json:"moved_files_count"`
	SkippedFilesCount  int      `json:"skipped_files_count"`
	RenamedFilesCount  int      `json:"renamed_files_count"`
	DeletedFolders     []string `json:"deleted_folders"`
	MasterFolderPath   string   `json:"master_folder_path"`
	Errors             []string `json:"errors"`
}

// DeduplicateFilesResult contains summary information for file deduplication
type DeduplicateFilesResult struct {
	TotalScannedCount int      `json:"total_scanned_count"`
	DeletedFilesCount int      `json:"deleted_files_count"`
	RenamedFilesCount int      `json:"renamed_files_count"`
	SkippedFilesCount int      `json:"skipped_files_count"`
	DeletedFiles      []string `json:"deleted_files"`
	Errors            []string `json:"errors"`
}

// MergeDuplicateFolders identifies duplicate folders sharing the same name in currentPath or selected items,
// designates the oldest folder as the master folder, moves all contents from newer folders into the master
// using the Smart Skip (with MD5 verification) policy, and safely deletes the emptied duplicate folders.
func (e *TransferEngine) MergeDuplicateFolders(
	ctx context.Context,
	fs FileSource,
	currentPath string,
	selectedPaths []string,
) (*MergeFoldersResult, error) {
	if fs == nil {
		return nil, fmt.Errorf("geçersiz dosya kaynağı")
	}
	if !e.isRunning.CompareAndSwap(false, true) {
		return nil, fmt.Errorf("devam eden bir aktarım işlemi varken bu işlem başlatılamaz, lütfen mevcut işlemin bitmesini bekleyin")
	}
	defer e.isRunning.Store(false)

	result := &MergeFoldersResult{
		DeletedFolders: make([]string, 0),
		Errors:         make([]string, 0),
	}
	e.taintedDirs.Range(func(k, _ interface{}) bool {
		e.taintedDirs.Delete(k)
		return true
	})

	// 1. Gather folder entries to evaluate
	var folderEntries []FileEntry
	if len(selectedPaths) >= 2 {
		for _, sp := range selectedPaths {
			entry, err := fs.Stat(ctx, sp)
			if err == nil && entry != nil && entry.IsDir {
				folderEntries = append(folderEntries, *entry)
			}
		}
	}

	// If fewer than 2 specific folders selected, scan current directory
	if len(folderEntries) < 2 {
		folderEntries = nil
		entries, err := fs.List(ctx, currentPath)
		if err != nil {
			return nil, fmt.Errorf("dizin listelenemedi (%s): %w", currentPath, err)
		}
		for _, ent := range entries {
			if ent.IsDir && ent.Name != ".." {
				folderEntries = append(folderEntries, ent)
			}
		}
	}

	if len(folderEntries) < 2 {
		return result, nil
	}

	// 2. Group folders by normalized name
	groups := make(map[string][]FileEntry)
	for _, f := range folderEntries {
		key := strings.ToLower(strings.TrimSpace(f.Name))
		groups[key] = append(groups[key], f)
	}

	// 3. Process each duplicate group
	for _, group := range groups {
		if len(group) < 2 {
			continue
		}

		// Sort group by ModifiedUtc ascending (oldest folder first)
		sort.Slice(group, func(i, j int) bool {
			if group[i].ModifiedUtc == nil {
				return false
			}
			if group[j].ModifiedUtc == nil {
				return true
			}
			return group[i].ModifiedUtc.Before(*group[j].ModifiedUtc)
		})

		masterFolder := group[0]
		result.MasterFolderPath = masterFolder.FullPath
		e.log("INFO", i18n.Tf("log_merge_ops_001", "NCommander [Klasörleri Birleştir]: '%s' ana klasör (en eski: %s) olarak belirlendi.",
			masterFolder.Name, masterFolder.ModTimeStr))

		// Move contents of all other duplicate folders into masterFolder
		for idx := 1; idx < len(group); idx++ {
			dupFolder := group[idx]
			e.log("INFO", i18n.Tf("log_merge_ops_002", "NCommander [Klasörleri Birleştir]: '%s' klasörünün içeriği ana klasöre aktarılıyor...", dupFolder.FullPath))

			// List all direct children of duplicate folder
			children, err := fs.List(ctx, dupFolder.FullPath)
			if err != nil {
				errMsg := i18n.Tf("log_merge_ops_009", "'%s' klasör içeriği okunamadı: %v", dupFolder.FullPath, err)
				result.Errors = append(result.Errors, errMsg)
				e.log("ERROR", errMsg)
				continue
			}

			var childItems []QueueItemDetail
			for _, ch := range children {
				if ch.Name != ".." {
					childItems = append(childItems, QueueItemDetail{Path: ch.FullPath, Name: ch.Name, IsDir: ch.IsDir, DriveID: ch.DriveID})
				}
			}

			if len(childItems) > 0 {
				tasks, subFolders, _, scanErr := e.scanAndPrepareTasksDetailed(ctx, OpMove, fs, childItems, fs, masterFolder.FullPath)
				if scanErr != nil {
					errMsg := i18n.Tf("log_merge_ops_010", "Ön tarama hatası (%s): %v", dupFolder.FullPath, scanErr)
					result.Errors = append(result.Errors, errMsg)
					e.log("ERROR", errMsg)
					continue
				}

				for _, task := range tasks {
					err := e.executeTask(ctx, 1, task, ConflictSmartSkip)
					// Folders with one name can share one path (Drive): their
					// files are already there, logged and left alone.
					if s := asDiffSkip(err); s != nil && s.reason == VerifyReasonSameFile {
						continue
					}
					if err != nil {
						if task.IsDir {
							e.taintDirAndAncestors(task.SourceFs.Kind(), task.SourcePath)
						} else {
							e.taintPath(task.SourceFs.Kind(), task.SourcePath)
						}
						errMsg := i18n.Tf("log_merge_ops_011", "Aktarım hatası (%s): %v", task.SourceName, err)
						result.Errors = append(result.Errors, errMsg)
						e.log("ERROR", errMsg)
					} else {
						if !task.IsDir {
							result.MovedFilesCount++
						}
					}
				}

				// Clean up empty subfolders deepest first
				if len(subFolders) > 0 {
					sort.Slice(subFolders, func(i, j int) bool {
						return len(subFolders[i]) > len(subFolders[j])
					})
					for _, sf := range subFolders {
						isTainted := false
						if fs.Kind() == SourceGDrive {
							norm := normalizeVirtualPath(sf)
							if _, ok := e.taintedDirs.Load(norm); ok {
								isTainted = true
							}
						} else {
							clean := filepath.Clean(sf)
							if runtime.GOOS == "windows" {
								clean = strings.ToLower(clean)
							}
							if _, ok := e.taintedDirs.Load(clean); ok {
								isTainted = true
							}
						}
						if isTainted {
							continue
						}
						if delErr := fs.RemoveEmptyDirectory(ctx, sf); delErr != nil {
							e.taintDirAndAncestors(fs.Kind(), sf)
						}
					}
				}
			}

			// Verify duplicate folder is now empty and delete it safely using RemoveEmptyDirectory
			remaining, _ := fs.List(ctx, dupFolder.FullPath)
			hasItems := false
			for _, r := range remaining {
				if r.Name != ".." && r.Name != "." {
					hasItems = true
					break
				}
			}

			if !hasItems {
				deleteTarget := dupFolder.FullPath
				if dupFolder.DriveID != "" && fs.Kind() == SourceGDrive {
					deleteTarget = "id:" + dupFolder.DriveID
				}
				if delErr := fs.RemoveEmptyDirectory(ctx, deleteTarget); delErr == nil {
					result.DeletedFolders = append(result.DeletedFolders, dupFolder.FullPath)
					result.MergedFoldersCount++
					e.log("INFO", i18n.Tf("log_merge_ops_003", "NCommander [Klasörleri Birleştir]: Boşalan mükerrer klasör silindi -> '%s'", dupFolder.FullPath))
				} else {
					errMsg := i18n.Tf("log_merge_ops_012", "Boşalan klasör silinemedi ('%s'): %v", dupFolder.FullPath, delErr)
					result.Errors = append(result.Errors, errMsg)
					e.log("WARNING", errMsg)
				}
			} else {
				e.log("WARNING", i18n.Tf("log_merge_ops_004", "NCommander: '%s' klasöründe aktarılamayan öğeler kaldığından silinmedi.", dupFolder.FullPath))
			}
		}
	}

	return result, nil
}

// DeduplicateFilesInDirectory scans files in currentPath or selected paths, finds duplicates by name and size,
// compares modification timestamps (newer kept, older deleted) and validates MD5 hashes (same hash deleted,
// differing hash auto-numbered (1) to prevent data loss).
func (e *TransferEngine) DeduplicateFilesInDirectory(
	ctx context.Context,
	fs FileSource,
	currentPath string,
	selectedPaths []string,
) (*DeduplicateFilesResult, error) {
	if fs == nil {
		return nil, fmt.Errorf("geçersiz dosya kaynağı")
	}
	if !e.isRunning.CompareAndSwap(false, true) {
		return nil, fmt.Errorf("devam eden bir aktarım işlemi varken bu işlem başlatılamaz, lütfen mevcut işlemin bitmesini bekleyin")
	}
	defer e.isRunning.Store(false)

	result := &DeduplicateFilesResult{
		DeletedFiles: make([]string, 0),
		Errors:       make([]string, 0),
	}

	var fileEntries []FileEntry
	if len(selectedPaths) >= 2 {
		sel := driveSelection{fs: fs}
		seen := map[string]bool{} // Drive IDs: a file is never its own duplicate
		for _, sp := range selectedPaths {
			item := selectedItem(sp)
			var entry *FileEntry
			var err error
			if fs.Kind() == SourceGDrive && !strings.HasPrefix(item.Path, "id:") {
				var shared bool
				entry, shared, err = sel.find(ctx, item)
				if err == nil && shared && item.DriveID == "" {
					err = errAmbiguousDrivePath(item.Path)
				}
				if err != nil {
					return nil, err
				}
			} else {
				entry, err = fs.Stat(ctx, item.Path)
			}
			if err != nil || entry == nil || entry.IsDir || seen[entry.DriveID] {
				continue
			}
			if entry.DriveID != "" {
				seen[entry.DriveID] = true
			}
			fileEntries = append(fileEntries, *entry)
		}
	}

	// If fewer than 2 specific files selected, scan current directory
	if len(fileEntries) < 2 {
		fileEntries = nil
		entries, err := fs.List(ctx, currentPath)
		if err != nil {
			return nil, fmt.Errorf("dizin listelenemedi (%s): %w", currentPath, err)
		}
		for _, ent := range entries {
			if !ent.IsDir && ent.Name != ".." {
				fileEntries = append(fileEntries, ent)
			}
		}
	}

	result.TotalScannedCount = len(fileEntries)
	if len(fileEntries) < 2 {
		return result, nil
	}

	// Group files by normalized name
	nameGroups := make(map[string][]FileEntry)
	for _, f := range fileEntries {
		key := strings.ToLower(strings.TrimSpace(f.Name))
		nameGroups[key] = append(nameGroups[key], f)
	}

	for _, group := range nameGroups {
		if len(group) < 2 {
			continue
		}

		// 1. Group by identical Size
		sizeGroups := make(map[int64][]FileEntry)
		for _, f := range group {
			sizeGroups[f.Size] = append(sizeGroups[f.Size], f)
		}

		// 2. Deduplicate within each identical-size subgroup
		var remainingAfterSizeDedup []FileEntry

		for _, sizeGroup := range sizeGroups {
			// Sort descending by ModTime (newest first)
			sort.Slice(sizeGroup, func(i, j int) bool {
				if sizeGroup[i].ModifiedUtc == nil {
					return false
				}
				if sizeGroup[j].ModifiedUtc == nil {
					return true
				}
				return sizeGroup[i].ModifiedUtc.After(*sizeGroup[j].ModifiedUtc)
			})

			masterFile := sizeGroup[0]
			remainingAfterSizeDedup = append(remainingAfterSizeDedup, masterFile)

			for idx := 1; idx < len(sizeGroup); idx++ {
				dupFile := sizeGroup[idx]

				deleteTarget := dupFile.FullPath
				if dupFile.DriveID != "" && fs.Kind() == SourceGDrive {
					deleteTarget = "id:" + dupFile.DriveID
				}

				// Same name & size. Whether or not the timestamps differ, the duplicate is
				// deleted ONLY when MD5 proves identical content (a newer timestamp says
				// nothing about content). Different MD5 -> numbered, unknown -> skipped.
				isSameTime := false
				if masterFile.ModifiedUtc != nil && dupFile.ModifiedUtc != nil {
					diffSec := masterFile.ModifiedUtc.Sub(*dupFile.ModifiedUtc).Seconds()
					isSameTime = diffSec >= -2 && diffSec <= 2
				}
				masterMD5, mErr := e.getFileMD5(ctx, fs, masterFile.FullPath, &masterFile)
				dupMD5, dErr := e.getFileMD5(ctx, fs, dupFile.FullPath, &dupFile)

				if mErr == nil && dErr == nil && masterMD5 != "" && dupMD5 != "" {
					if strings.EqualFold(masterMD5, dupMD5) {
						// Exact byte-by-byte duplicate: Delete one copy (the older one when dates differ)
						if isSameTime {
							e.log("INFO", i18n.Tf("log_merge_ops_005", "NCommander [Mükerrer Dosya]: '%s' MD5 hash (%s) birebir aynı, mükerrer kopya siliniyor -> '%s'",
								masterFile.Name, masterMD5, dupFile.FullPath))
						} else {
							e.log("INFO", i18n.Tf("log_merge_ops_006", "NCommander [Mükerrer Dosya]: '%s' MD5 hash (%s) birebir aynı, daha yeni tarihli sürüm korunuyor, eski kopya siliniyor -> '%s'",
								masterFile.Name, masterMD5, dupFile.FullPath))
						}

						if delErr := fs.Delete(ctx, deleteTarget); delErr == nil {
							result.DeletedFiles = append(result.DeletedFiles, dupFile.FullPath)
							result.DeletedFilesCount++
						} else {
							errMsg := i18n.Tf("log_merge_ops_013", "Mükerrer dosya silinemedi ('%s'): %v", dupFile.FullPath, delErr)
							result.Errors = append(result.Errors, errMsg)
							e.log("WARNING", errMsg)
						}
					} else {
						// MD5 differs: Auto-number to preserve both without data loss
						targetDir := filepath.Dir(dupFile.FullPath)
						if fs.Kind() == SourceGDrive {
							targetDir = path.Dir(normalizeVirtualPath(dupFile.FullPath))
						}
						uniqueName, rel := e.generateUniqueName(ctx, fs, targetDir, dupFile.Name)
						if rel != nil {
							defer rel()
						}
						e.log("WARNING", i18n.Tf("log_merge_ops_007", "NCommander [Mükerrer Dosya]: '%s' MD5 hash farklı! Güvenlik için numaralandırılıyor -> '%s'",
							dupFile.Name, uniqueName))

						renameTarget := dupFile.FullPath
						if dupFile.DriveID != "" && fs.Kind() == SourceGDrive {
							renameTarget = "id:" + dupFile.DriveID
						}

						if renErr := fs.Rename(ctx, renameTarget, uniqueName); renErr == nil {
							result.RenamedFilesCount++
						} else {
							errMsg := i18n.Tf("log_merge_ops_014", "Dosya yeniden adlandırılamadı ('%s' -> '%s'): %v", dupFile.FullPath, uniqueName, renErr)
							result.Errors = append(result.Errors, errMsg)
							e.log("WARNING", errMsg)
						}
					}
				} else {
					// MD5 could not be verified: do NOT delete the file to prevent unverified data loss
					warnMsg := i18n.Tf("log_merge_ops_015", "NCommander [Mükerrer Dosya]: '%s' için MD5 doğrulanamadı (masterErr=%v, dupErr=%v), veri kaybını önlemek için silme atlandı.",
						dupFile.FullPath, mErr, dErr)
					e.log("WARNING", warnMsg)
					result.SkippedFilesCount++
				}
			}
		}

		// 3. Auto-number different-sized duplicate files with the same name so they don't collide on Windows
		if len(remainingAfterSizeDedup) > 1 {
			sort.Slice(remainingAfterSizeDedup, func(i, j int) bool {
				if remainingAfterSizeDedup[i].ModifiedUtc == nil {
					return false
				}
				if remainingAfterSizeDedup[j].ModifiedUtc == nil {
					return true
				}
				return remainingAfterSizeDedup[i].ModifiedUtc.After(*remainingAfterSizeDedup[j].ModifiedUtc)
			})

			for idx := 1; idx < len(remainingAfterSizeDedup); idx++ {
				diffFile := remainingAfterSizeDedup[idx]

				targetDir := filepath.Dir(diffFile.FullPath)
				if fs.Kind() == SourceGDrive {
					targetDir = path.Dir(normalizeVirtualPath(diffFile.FullPath))
				}
				uniqueName, rel := e.generateUniqueName(ctx, fs, targetDir, diffFile.Name)
				if rel != nil {
					defer rel()
				}
				e.log("WARNING", i18n.Tf("log_merge_ops_008", "NCommander [Mükerrer Dosya]: '%s' farklı boyutta (%s). Windows ortamında çakışmaması için numaralandırılıyor -> '%s'",
					diffFile.Name, FormatSizeDisplay(diffFile.Size, false), uniqueName))

				renameTarget := diffFile.FullPath
				if diffFile.DriveID != "" && fs.Kind() == SourceGDrive {
					renameTarget = "id:" + diffFile.DriveID
				}

				if renErr := fs.Rename(ctx, renameTarget, uniqueName); renErr == nil {
					result.RenamedFilesCount++
				} else {
					errMsg := i18n.Tf("log_merge_ops_014", "Dosya yeniden adlandırılamadı ('%s' -> '%s'): %v", diffFile.FullPath, uniqueName, renErr)
					result.Errors = append(result.Errors, errMsg)
					e.log("WARNING", errMsg)
				}
			}
		}
	}

	return result, nil
}
