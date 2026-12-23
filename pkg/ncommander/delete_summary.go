package ncommander

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// DeleteSummary contains statistics about items to be deleted
type DeleteSummary struct {
	Items       []DeleteItemSummary `json:"items"`
	TotalFiles  int                 `json:"totalFiles"`
	TotalDirs   int                 `json:"totalDirs"`
	TotalBytes  int64               `json:"totalBytes"`
	Truncated   bool                `json:"truncated"`
	HasNonEmpty bool                `json:"hasNonEmpty"`
}

// DeleteItemSummary represents a single selected item's content statistics
type DeleteItemSummary struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	IsDir     bool   `json:"isDir"`
	IsSymlink bool   `json:"isSymlink,omitempty"`
	Files     int    `json:"files"`
	Dirs      int    `json:"dirs"`
	Bytes     int64  `json:"bytes"`
	NonEmpty  bool   `json:"nonEmpty"`
}

// DeleteSummary inspects the given items in the source and returns a DeleteSummary
func (m *Manager) DeleteSummary(ctx context.Context, sourceKind string, items []string, limit int) (*DeleteSummary, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}

	src, err := m.GetSource(sourceKind)
	if err != nil {
		return nil, err
	}

	return CalculateDeleteSummary(ctx, src, items, limit)
}

// CalculateDeleteSummary traverses the given items with BFS and calculates statistics
func CalculateDeleteSummary(ctx context.Context, src FileSource, items []string, limit int) (*DeleteSummary, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}

	if limit <= 0 {
		if src != nil && (src.Kind() == SourceGDrive || strings.HasPrefix(strings.ToLower(string(src.Kind())), "gdrive")) {
			limit = 2000
		} else {
			limit = 10000
		}
	}

	summary := &DeleteSummary{
		Items: make([]DeleteItemSummary, 0, len(items)),
	}

	totalItemsCounted := 0

	picked := driveSelection{fs: src, single: len(items) == 1}
	for _, raw := range items {
		item := selectedItem(raw)
		itemPath := item.Path
		if ctx != nil && ctx.Err() != nil {
			if summary.HasNonEmpty || len(summary.Items) > 0 {
				summary.Truncated = true
				return summary, nil
			}
			return nil, ctx.Err()
		}

		if summary.Truncated {
			break
		}

		var st *FileEntry
		itemCtx, target, err := picked.locate(ctx, item)
		if err == nil {
			st, err = src.Stat(itemCtx, target)
		}
		if err != nil {
			if ctx != nil && ctx.Err() != nil {
				if summary.HasNonEmpty || len(summary.Items) > 0 {
					summary.Truncated = true
					return summary, nil
				}
				return nil, ctx.Err()
			}
			if summary.HasNonEmpty || len(summary.Items) > 0 {
				summary.Truncated = true
				return summary, nil
			}
			return nil, err
		}

		isSymlink := st.IsSymlink
		if src.Kind() == SourceLocal {
			if lfi, lerr := os.Lstat(itemPath); lerr == nil && lfi.Mode()&os.ModeSymlink != 0 {
				isSymlink = true
			}
		}

		itemName := st.Name
		if itemName == "" {
			itemName = filepath.Base(itemPath)
			if itemName == "" || itemName == "." || itemName == "/" || itemName == "\\" {
				itemName = itemPath
			}
		}

		itemSum := DeleteItemSummary{
			Path:      itemPath,
			Name:      itemName,
			IsDir:     st.IsDir,
			IsSymlink: isSymlink,
		}

		// Symlink handling: If selected item is a symlink, DO NOT traverse into it even if IsDir is true.
		if isSymlink || !st.IsDir {
			itemSum.NonEmpty = false
			itemSum.Bytes = st.Size
			summary.Items = append(summary.Items, itemSum)
			summary.TotalFiles++
			summary.TotalBytes += st.Size
			continue
		}

		// Regular directory: perform BFS walk
		queue := []string{target}
		walkDone := false

		for len(queue) > 0 && !walkDone {
			if ctx != nil && ctx.Err() != nil {
				if summary.HasNonEmpty || itemSum.NonEmpty || len(summary.Items) > 0 {
					itemSum.NonEmpty = (itemSum.Files > 0 || itemSum.Dirs > 0)
					if itemSum.NonEmpty {
						summary.HasNonEmpty = true
					}
					summary.Items = append(summary.Items, itemSum)
					summary.TotalFiles += itemSum.Files
					summary.TotalDirs += itemSum.Dirs
					summary.TotalBytes += itemSum.Bytes
					summary.Truncated = true
					return summary, nil
				}
				return nil, ctx.Err()
			}

			currentDir := queue[0]
			queue = queue[1:]

			entries, listErr := src.List(ctx, currentDir)
			if listErr != nil {
				if ctx != nil && ctx.Err() != nil {
					if summary.HasNonEmpty || itemSum.NonEmpty || len(summary.Items) > 0 {
						itemSum.NonEmpty = (itemSum.Files > 0 || itemSum.Dirs > 0)
						if itemSum.NonEmpty {
							summary.HasNonEmpty = true
						}
						summary.Items = append(summary.Items, itemSum)
						summary.TotalFiles += itemSum.Files
						summary.TotalDirs += itemSum.Dirs
						summary.TotalBytes += itemSum.Bytes
						summary.Truncated = true
						return summary, nil
					}
					return nil, ctx.Err()
				}
				// Skip unreadable directory
				continue
			}

			for _, de := range entries {
				if ctx != nil && ctx.Err() != nil {
					if summary.HasNonEmpty || itemSum.NonEmpty || len(summary.Items) > 0 {
						itemSum.NonEmpty = (itemSum.Files > 0 || itemSum.Dirs > 0)
						if itemSum.NonEmpty {
							summary.HasNonEmpty = true
						}
						summary.Items = append(summary.Items, itemSum)
						summary.TotalFiles += itemSum.Files
						summary.TotalDirs += itemSum.Dirs
						summary.TotalBytes += itemSum.Bytes
						summary.Truncated = true
						return summary, nil
					}
					return nil, ctx.Err()
				}

				totalItemsCounted++
				if totalItemsCounted >= limit {
					summary.Truncated = true
					walkDone = true
					entryIsSymlink := de.IsSymlink
					if src.Kind() == SourceLocal && !entryIsSymlink {
						if lfi, lerr := os.Lstat(de.FullPath); lerr == nil && lfi.Mode()&os.ModeSymlink != 0 {
							entryIsSymlink = true
						}
					}
					if de.IsDir && !entryIsSymlink {
						itemSum.Dirs++
						itemSum.NonEmpty = true
					} else {
						itemSum.Files++
						itemSum.Bytes += de.Size
						itemSum.NonEmpty = true
					}
					break
				}

				entryIsSymlink := de.IsSymlink
				if src.Kind() == SourceLocal && !entryIsSymlink {
					if lfi, lerr := os.Lstat(de.FullPath); lerr == nil && lfi.Mode()&os.ModeSymlink != 0 {
						entryIsSymlink = true
					}
				}

				if de.IsDir && !entryIsSymlink {
					itemSum.Dirs++
					itemSum.NonEmpty = true
					next := de.FullPath
					if strings.HasPrefix(currentDir, "id:") && de.DriveID != "" {
						next = "id:" + de.DriveID // a path below an ID does not resolve
					}
					queue = append(queue, next)
				} else {
					itemSum.Files++
					itemSum.Bytes += de.Size
					itemSum.NonEmpty = true
				}
			}
		}

		itemSum.NonEmpty = (itemSum.Files > 0 || itemSum.Dirs > 0)
		if itemSum.NonEmpty {
			summary.HasNonEmpty = true
		}
		summary.Items = append(summary.Items, itemSum)
		summary.TotalFiles += itemSum.Files
		summary.TotalDirs += itemSum.Dirs
		summary.TotalBytes += itemSum.Bytes
	}

	return summary, nil
}
