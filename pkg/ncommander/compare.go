package ncommander

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
)

// CompareDirectories compares two sets of file entries (left and right)
// and returns the entries that differ or are missing on either side.
func CompareDirectories(left []FileEntry, right []FileEntry) ([]FileEntry, []FileEntry) {
	leftByName := make(map[string]FileEntry)
	for _, e := range left {
		if e.Name != ".." {
			leftByName[strings.ToLower(e.Name)] = e
		}
	}

	rightByName := make(map[string]FileEntry)
	for _, e := range right {
		if e.Name != ".." {
			rightByName[strings.ToLower(e.Name)] = e
		}
	}

	var leftDiffering []FileEntry
	var rightDiffering []FileEntry

	for k, lEntry := range leftByName {
		rEntry, found := rightByName[k]
		if !found {
			leftDiffering = append(leftDiffering, lEntry)
		} else if !areEntriesEqual(lEntry, rEntry) {
			leftDiffering = append(leftDiffering, lEntry)
			rightDiffering = append(rightDiffering, rEntry)
		}
	}

	for k, rEntry := range rightByName {
		if _, found := leftByName[k]; !found {
			rightDiffering = append(rightDiffering, rEntry)
		}
	}

	return leftDiffering, rightDiffering
}

func areEntriesEqual(a, b FileEntry) bool {
	if a.IsDir != b.IsDir {
		return false
	}
	if a.IsDir {
		return true
	}
	if a.Size != b.Size {
		return false
	}
	return datesEqual(a.ModifiedUtc, b.ModifiedUtc)
}

func datesEqual(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	diff := math.Abs(a.Sub(*b).Seconds())
	return diff <= 2.0 // 2.0s tolerance aligned with gdrive.CompareEngine
}

// FilterDifferingEntriesFromCompareItems determines which top-level panel entries
// (files or folders containing differences) should be marked as differing/selected.
func FilterDifferingEntriesFromCompareItems(
	leftItems []FileEntry,
	rightItems []FileEntry,
	items []gdrive.CompareItem,
	leftIsLocal bool,
) ([]FileEntry, []FileEntry) {
	leftDiffMap := make(map[string]bool)
	rightDiffMap := make(map[string]bool)

	for _, item := range items {
		if item.Status == gdrive.StatusSynced {
			continue
		}

		relPath := item.RelativePath
		if relPath == "" || relPath == "." {
			continue
		}

		parts := strings.Split(relPath, "/")
		topName := strings.ToLower(parts[0])

		switch item.Status {
		case gdrive.StatusLocalOnly:
			if leftIsLocal {
				leftDiffMap[topName] = true
			} else {
				rightDiffMap[topName] = true
			}
		case gdrive.StatusDriveOnly:
			if leftIsLocal {
				rightDiffMap[topName] = true
			} else {
				leftDiffMap[topName] = true
			}
		case gdrive.StatusModified, gdrive.StatusConflict:
			leftDiffMap[topName] = true
			rightDiffMap[topName] = true
		}
	}

	var leftDiffering []FileEntry
	for _, e := range leftItems {
		if e.Name == ".." {
			continue
		}
		if leftDiffMap[strings.ToLower(e.Name)] {
			leftDiffering = append(leftDiffering, e)
		}
	}

	var rightDiffering []FileEntry
	for _, e := range rightItems {
		if e.Name == ".." {
			continue
		}
		if rightDiffMap[strings.ToLower(e.Name)] {
			rightDiffering = append(rightDiffering, e)
		}
	}

	return leftDiffering, rightDiffering
}

type localDirEntry struct {
	Path    string
	IsDir   bool
	Size    int64
	ModTime time.Time
}

// CompareLocalDirectoriesRecursive performs deep recursive comparison between two local directories
func CompareLocalDirectoriesRecursive(
	leftDir string,
	rightDir string,
	leftItems []FileEntry,
	rightItems []FileEntry,
) (*gdrive.CompareResult, []FileEntry, []FileEntry, error) {
	leftMap := make(map[string]localDirEntry)
	rightMap := make(map[string]localDirEntry)

	visitedLeft := make(map[string]bool)
	if err := scanLocalDirRecursive(leftDir, leftDir, visitedLeft, leftMap); err != nil {
		return nil, nil, nil, err
	}

	visitedRight := make(map[string]bool)
	if err := scanLocalDirRecursive(rightDir, rightDir, visitedRight, rightMap); err != nil {
		return nil, nil, nil, err
	}

	allRelPaths := make(map[string]bool)
	for p := range leftMap {
		allRelPaths[p] = true
	}
	for p := range rightMap {
		allRelPaths[p] = true
	}

	var result gdrive.CompareResult
	result.Items = make([]gdrive.CompareItem, 0, len(allRelPaths))

	for relPath := range allRelPaths {
		if relPath == "" || relPath == "." {
			continue
		}
		lEntry, hasLeft := leftMap[relPath]
		rEntry, hasRight := rightMap[relPath]

		fileName := filepath.Base(relPath)
		item := gdrive.CompareItem{
			RelativePath: relPath,
			FileName:     fileName,
		}

		if hasLeft {
			item.LocalPath = lEntry.Path
			item.LocalSize = lEntry.Size
			item.LocalMtime = lEntry.ModTime.Format(time.RFC3339)
			item.IsDir = lEntry.IsDir
			result.Summary.TotalLocalBytes += lEntry.Size
		}

		if hasRight {
			item.DriveSize = rEntry.Size
			item.DriveMtime = rEntry.ModTime.Format(time.RFC3339)
			if !hasLeft {
				item.IsDir = rEntry.IsDir
			}
			result.Summary.TotalDriveBytes += rEntry.Size
		}

		if hasLeft && !hasRight {
			item.Status = gdrive.StatusLocalOnly
			item.NewerSide = "local"
			result.Summary.LocalOnlyCount++
		} else if !hasLeft && hasRight {
			item.Status = gdrive.StatusDriveOnly
			item.NewerSide = "drive"
			result.Summary.DriveOnlyCount++
		} else {
			if lEntry.IsDir && rEntry.IsDir {
				item.Status = gdrive.StatusSynced
				item.NewerSide = "equal"
				result.Summary.SyncedCount++
			} else {
				sizeMatch := (lEntry.Size == rEntry.Size)
				timeDiffSec := math.Abs(lEntry.ModTime.Sub(rEntry.ModTime).Seconds())
				timeMatch := (timeDiffSec <= 2.0)

				if lEntry.ModTime.After(rEntry.ModTime.Add(2 * time.Second)) {
					item.NewerSide = "local"
				} else if rEntry.ModTime.After(lEntry.ModTime.Add(2 * time.Second)) {
					item.NewerSide = "drive"
				} else {
					item.NewerSide = "equal"
				}

				if sizeMatch && timeMatch {
					item.Status = gdrive.StatusSynced
					result.Summary.SyncedCount++
				} else if !timeMatch && timeDiffSec < 10.0 && !sizeMatch {
					item.Status = gdrive.StatusConflict
					result.Summary.ConflictCount++
				} else {
					item.Status = gdrive.StatusModified
					result.Summary.ModifiedCount++
				}
			}
		}

		result.Summary.TotalItems++
		result.Items = append(result.Items, item)
	}

	leftDiff, rightDiff := FilterDifferingEntriesFromCompareItems(leftItems, rightItems, result.Items, true)
	return &result, leftDiff, rightDiff, nil
}

func scanLocalDirRecursive(currentDir string, rootDir string, visited map[string]bool, outMap map[string]localDirEntry) error {
	normDir := strings.ToLower(filepath.Clean(currentDir))
	if visited[normDir] {
		return nil
	}
	visited[normDir] = true

	entries, err := os.ReadDir(currentDir)
	if err != nil {
		return err
	}

	for _, entry := range entries {
		fullPath := filepath.Join(currentDir, entry.Name())
		lInfo, lErr := entry.Info()
		if lErr != nil {
			continue
		}

		lMode := lInfo.Mode()
		if lMode&os.ModeSymlink != 0 || lMode&os.ModeDevice != 0 || lMode&os.ModeNamedPipe != 0 || lMode&os.ModeSocket != 0 {
			continue
		}

		relPath, rErr := filepath.Rel(rootDir, fullPath)
		if rErr != nil {
			continue
		}
		relClean := strings.ReplaceAll(relPath, "\\", "/")

		outMap[relClean] = localDirEntry{
			Path:    fullPath,
			IsDir:   lInfo.IsDir(),
			Size:    lInfo.Size(),
			ModTime: lInfo.ModTime(),
		}

		if lInfo.IsDir() {
			_ = scanLocalDirRecursive(fullPath, rootDir, visited, outMap)
		}
	}

	return nil
}

