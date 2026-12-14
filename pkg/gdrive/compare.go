package gdrive

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"google.golang.org/api/drive/v3"

	"gdrive_mirror_wails/pkg/i18n"
)

type CompareStatus string

const (
	StatusSynced    CompareStatus = "synced"     // 🟢 Both exist, size & modTime match
	StatusModified  CompareStatus = "modified"   // 🟡 Both exist, but size or modTime differs
	StatusLocalOnly CompareStatus = "local_only" // 🔵 Only exists on local disk
	StatusDriveOnly CompareStatus = "drive_only" // 🟠 Only exists on Google Drive
	StatusConflict  CompareStatus = "conflict"   // 🔴 Contradictory modifications
)

type CompareItem struct {
	RelativePath string        `json:"relative_path"`
	FileName     string        `json:"file_name"`
	IsDir        bool          `json:"is_dir"`
	LocalPath    string        `json:"local_path"`
	DriveID      string        `json:"drive_id"`
	DriveParentID string       `json:"drive_parent_id"`
	LocalSize    int64         `json:"local_size"`
	DriveSize    int64         `json:"drive_size"`
	LocalMtime   string        `json:"local_mtime"`
	DriveMtime   string        `json:"drive_mtime"`
	Status       CompareStatus `json:"status"`
	NewerSide    string        `json:"newer_side"` // "local", "drive", or "equal"
	MimeType     string        `json:"mime_type"`
}

type CompareSummary struct {
	TotalItems      int64 `json:"total_items"`
	SyncedCount     int64 `json:"synced_count"`
	ModifiedCount   int64 `json:"modified_count"`
	LocalOnlyCount  int64 `json:"local_only_count"`
	DriveOnlyCount  int64 `json:"drive_only_count"`
	ConflictCount   int64 `json:"conflict_count"`
	TotalLocalBytes int64 `json:"total_local_bytes"`
	TotalDriveBytes int64 `json:"total_drive_bytes"`
}

type CompareResult struct {
	Summary CompareSummary `json:"summary"`
	Items   []CompareItem  `json:"items"`
}

type CompareEngine struct {
	srv    *drive.Service
	Logger func(level string, msg string)
}

func NewCompareEngine(srv *drive.Service, logger func(string, string)) *CompareEngine {
	return &CompareEngine{
		srv:    srv,
		Logger: logger,
	}
}

func (c *CompareEngine) log(level string, msg string) {
	if c.Logger != nil {
		c.Logger(level, msg)
	}
}

type localMapEntry struct {
	Path    string
	IsDir   bool
	Size    int64
	ModTime time.Time
}

type driveMapEntry struct {
	ID           string
	ParentID     string
	IsDir        bool
	Size         int64
	ModifiedTime time.Time
	MimeType     string
}

func (c *CompareEngine) CompareFolders(ctx context.Context, localRootPath string, driveFolderID string) (*CompareResult, error) {
	if driveFolderID == "" {
		driveFolderID = "root"
	}

	c.log("INFO", i18n.Tf("log_compare_001", "Karşılaştırma başlatılıyor -> Yerel: '%s' ↔ Drive (ID: %s)...", localRootPath, driveFolderID))

	localMap := make(map[string]localMapEntry)
	driveMap := make(map[string]driveMapEntry)

	var wg sync.WaitGroup
	var localErr, driveErr error

	// 1. Scan Local Directory Recursively in background goroutine
	wg.Add(1)
	go func() {
		defer wg.Done()
		visited := make(map[string]bool)
		localErr = c.scanLocalRecursive(localRootPath, localRootPath, visited, localMap)
	}()

	// 2. Scan Drive Directory Hierarchy Concurrently in background goroutine
	wg.Add(1)
	go func() {
		defer wg.Done()
		driveErr = c.scanDriveConcurrent(ctx, driveFolderID, driveMap)
	}()

	wg.Wait()

	if localErr != nil {
		c.log("ERROR", i18n.Tf("log_compare_002", "Yerel klasör taranırken hata: %v", localErr))
		return nil, localErr
	}
	if driveErr != nil {
		c.log("ERROR", i18n.Tf("log_compare_003", "Drive klasörü taranırken hata: %v", driveErr))
		return nil, driveErr
	}

	c.log("INFO", i18n.Tf("log_compare_004", "Tarama tamamlandı (%d yerel, %d drive öğesi). Karşılaştırma yapılıyor...", len(localMap), len(driveMap)))

	// 3. Union all relative paths and determine statuses
	allRelPaths := make(map[string]bool)
	for p := range localMap {
		allRelPaths[p] = true
	}
	for p := range driveMap {
		allRelPaths[p] = true
	}

	var result CompareResult
	result.Items = make([]CompareItem, 0, len(allRelPaths))

	for relPath := range allRelPaths {
		lEntry, hasLocal := localMap[relPath]
		dEntry, hasDrive := driveMap[relPath]

		fileName := filepath.Base(relPath)
		if relPath == "" || relPath == "." {
			continue
		}

		item := CompareItem{
			RelativePath: relPath,
			FileName:     fileName,
		}

		if hasLocal {
			item.LocalPath = lEntry.Path
			item.LocalSize = lEntry.Size
			item.LocalMtime = lEntry.ModTime.Format(time.RFC3339)
			item.IsDir = lEntry.IsDir
			result.Summary.TotalLocalBytes += lEntry.Size
		}

		if hasDrive {
			item.DriveID = dEntry.ID
			item.DriveParentID = dEntry.ParentID
			item.DriveSize = dEntry.Size
			item.DriveMtime = dEntry.ModifiedTime.Format(time.RFC3339)
			item.MimeType = dEntry.MimeType
			if !hasLocal {
				item.IsDir = dEntry.IsDir
			}
			result.Summary.TotalDriveBytes += dEntry.Size
		}

		// Status calculation
		if hasLocal && !hasDrive {
			item.Status = StatusLocalOnly
			item.NewerSide = "local"
			result.Summary.LocalOnlyCount++
		} else if !hasLocal && hasDrive {
			item.Status = StatusDriveOnly
			item.NewerSide = "drive"
			result.Summary.DriveOnlyCount++
		} else {
			// Exists on both sides
			if lEntry.IsDir && dEntry.IsDir {
				item.Status = StatusSynced
				item.NewerSide = "equal"
				result.Summary.SyncedCount++
			} else {
				sizeMatch := (lEntry.Size == dEntry.Size)
				timeDiffSec := math.Abs(lEntry.ModTime.Sub(dEntry.ModifiedTime).Seconds())
				timeMatch := (timeDiffSec <= 2.0)

				if lEntry.ModTime.After(dEntry.ModifiedTime.Add(2 * time.Second)) {
					item.NewerSide = "local"
				} else if dEntry.ModifiedTime.After(lEntry.ModTime.Add(2 * time.Second)) {
					item.NewerSide = "drive"
				} else {
					item.NewerSide = "equal"
				}

				if sizeMatch && timeMatch {
					item.Status = StatusSynced
					result.Summary.SyncedCount++
				} else if !timeMatch && timeDiffSec < 10.0 && !sizeMatch {
					item.Status = StatusConflict
					result.Summary.ConflictCount++
				} else {
					item.Status = StatusModified
					result.Summary.ModifiedCount++
				}
			}
		}

		result.Summary.TotalItems++
		result.Items = append(result.Items, item)
	}

	c.log("INFO", i18n.Tf("log_compare_005", "Karşılaştırma tamamlandı: %d Eşleşen, %d Değişen, %d Sadece Lokalde, %d Sadece Drive'da, %d Çakışan.",
		result.Summary.SyncedCount, result.Summary.ModifiedCount, result.Summary.LocalOnlyCount, result.Summary.DriveOnlyCount, result.Summary.ConflictCount))

	return &result, nil
}

func (c *CompareEngine) scanLocalRecursive(currentDir string, rootDir string, visited map[string]bool, outMap map[string]localMapEntry) error {
	normDir := strings.ToLower(filepath.Clean(currentDir))
	if visited[normDir] {
		return nil
	}
	visited[normDir] = true

	entries, err := readDirWithTimeout(currentDir, 1500*time.Millisecond)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		lInfo, lErr := entry.Info()
		if lErr != nil {
			continue
		}

		lMode := lInfo.Mode()
		if lMode&os.ModeSymlink != 0 || lMode&os.ModeDevice != 0 || lMode&os.ModeNamedPipe != 0 || lMode&os.ModeSocket != 0 {
			continue
		}

		fullPath := filepath.Join(currentDir, entry.Name())
		relPath, rErr := filepath.Rel(rootDir, fullPath)
		if rErr != nil {
			continue
		}
		relClean := strings.ReplaceAll(relPath, "\\", "/")

		outMap[relClean] = localMapEntry{
			Path:    fullPath,
			IsDir:   lInfo.IsDir(),
			Size:    lInfo.Size(),
			ModTime: lInfo.ModTime(),
		}

		if lInfo.IsDir() {
			_ = c.scanLocalRecursive(fullPath, rootDir, visited, outMap)
		}
	}

	return nil
}

func (c *CompareEngine) scanDriveConcurrent(ctx context.Context, rootFolderID string, outMap map[string]driveMapEntry) error {
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)

	var firstErr error
	var errOnce sync.Once

	var scanFolder func(folderID string, parentRelPath string)
	scanFolder = func(folderID string, parentRelPath string) {
		defer wg.Done()

		if ctx.Err() != nil {
			errOnce.Do(func() { firstErr = ctx.Err() })
			return
		}

		var query string
		if folderID == SharedWithMeFolderID {
			query = "sharedWithMe = true and trashed = false"
		} else {
			query = fmt.Sprintf("'%s' in parents and trashed = false", folderID)
		}
		pageToken := ""

		var childFolders []struct {
			id      string
			relPath string
		}

		for {
			select {
			case <-ctx.Done():
				errOnce.Do(func() { firstErr = ctx.Err() })
				return
			case sem <- struct{}{}:
			}

			call := c.srv.Files.List().
				Q(query).
				SupportsAllDrives(true).
				IncludeItemsFromAllDrives(true).
				PageSize(1000).
				Fields("nextPageToken, files(id, name, mimeType, modifiedTime, size, parents)").
				Context(ctx).
				PageToken(pageToken)

			res, err := call.Do()
			<-sem

			if err != nil {
				errOnce.Do(func() { firstErr = err })
				return
			}

			mu.Lock()
			for _, file := range res.Files {
				cleanName := sanitizeFileName(file.Name)
				_, ext, isWorkspace := GetGoogleWorkspaceExportInfo(file.MimeType)
				if isWorkspace && !strings.HasSuffix(strings.ToLower(cleanName), ext) {
					cleanName += ext
				}

				relPath := cleanName
				if parentRelPath != "" {
					relPath = parentRelPath + "/" + cleanName
				}

				isFolder := (file.MimeType == "application/vnd.google-apps.folder")
				var modTime time.Time
				if file.ModifiedTime != "" {
					if parsed, parseErr := time.Parse(time.RFC3339, file.ModifiedTime); parseErr == nil {
						modTime = parsed
					}
				}

				pID := folderID
				if len(file.Parents) > 0 {
					pID = file.Parents[0]
				}

				outMap[relPath] = driveMapEntry{
					ID:           file.Id,
					ParentID:     pID,
					IsDir:        isFolder,
					Size:         file.Size,
					ModifiedTime: modTime,
					MimeType:     file.MimeType,
				}

				if isFolder {
					childFolders = append(childFolders, struct {
						id      string
						relPath string
					}{id: file.Id, relPath: relPath})
				}
			}
			mu.Unlock()

			if res.NextPageToken == "" {
				break
			}
			pageToken = res.NextPageToken
		}

		// Concurrent subfolder expansion
		for _, sub := range childFolders {
			if ctx.Err() != nil {
				break
			}
			wg.Add(1)
			go scanFolder(sub.id, sub.relPath)
		}
	}

	wg.Add(1)
	go scanFolder(rootFolderID, "")
	wg.Wait()

	return firstErr
}
