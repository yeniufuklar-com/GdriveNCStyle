package ncommander

import (
	"archive/zip"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const ArchiveSeparator = "::"

// IsArchivePath checks if the path points to an archive file or an inner archive directory
func IsArchivePath(p string) bool {
	lower := strings.ToLower(p)
	return strings.Contains(lower, ".zip::") || strings.HasSuffix(lower, ".zip")
}

// SplitArchivePath splits a virtual archive path into the real archive file path and the inner relative path
func SplitArchivePath(p string) (archiveFile string, innerPath string) {
	idx := strings.Index(p, ArchiveSeparator)
	if idx >= 0 {
		archiveFile = p[:idx]
		innerPath = strings.TrimPrefix(p[idx+len(ArchiveSeparator):], "/")
	} else {
		archiveFile = p
		innerPath = ""
	}
	innerPath = strings.Trim(innerPath, "/\\")
	return archiveFile, innerPath
}

// ListArchiveEntries lists files and folders inside a .zip archive at the given inner path
func ListArchiveEntries(archiveFile string, innerPath string) ([]FileEntry, error) {
	r, err := zip.OpenReader(archiveFile)
	if err != nil {
		return nil, fmt.Errorf("Arşiv açılamadı: %w", err)
	}
	defer r.Close()

	innerNorm := strings.ReplaceAll(innerPath, "\\", "/")
	innerNorm = strings.Trim(innerNorm, "/")
	if innerNorm != "" {
		innerNorm = innerNorm + "/"
	}

	seenDirs := make(map[string]bool)
	var entries []FileEntry

	for _, f := range r.File {
		entryName := strings.ReplaceAll(f.Name, "\\", "/")

		// Check if inside innerPath
		if innerNorm != "" && !strings.HasPrefix(entryName, innerNorm) {
			continue
		}

		// Relative to current inner path
		rel := strings.TrimPrefix(entryName, innerNorm)
		if rel == "" {
			continue
		}

		parts := strings.Split(strings.Trim(rel, "/"), "/")
		firstPart := parts[0]

		if len(parts) > 1 || f.FileInfo().IsDir() {
			// It's a directory
			if !seenDirs[firstPart] {
				seenDirs[firstPart] = true
				subFullPath := archiveFile + ArchiveSeparator + "/" + path.Join(innerNorm, firstPart)
				entries = append(entries, FileEntry{
					Name:        firstPart,
					FullPath:    subFullPath,
					IsDir:       true,
					Size:        0,
					SizeDisplay: "",
					TypeLabel:   "Arşiv Klasörü",
					ModTimeStr:  "-",
					Extension:   "",
				})
			}
		} else {
			// Direct file entry
			size := int64(f.UncompressedSize64)
			var modTime *time.Time
			var modTimeStr string
			if !f.Modified.IsZero() {
				t := f.Modified.UTC()
				modTime = &t
				modTimeStr = f.Modified.Format("02.01.2006 15:04")
			}
			fullPath := archiveFile + ArchiveSeparator + "/" + path.Join(innerNorm, firstPart)
			entries = append(entries, FileEntry{
				Name:        firstPart,
				FullPath:    fullPath,
				IsDir:       false,
				Size:        size,
				SizeDisplay: FormatSizeDisplay(size, false),
				TypeLabel:   ComputeTypeLabel(firstPart, false),
				ModifiedUtc: modTime,
				ModTimeStr:  modTimeStr,
				Extension:   filepath.Ext(firstPart),
			})
		}
	}

	return entries, nil
}

// ExtractArchiveFile reads a specific file from inside an archive and writes to target writer
func ExtractArchiveFile(archiveFile string, innerPath string, target io.Writer) error {
	r, err := zip.OpenReader(archiveFile)
	if err != nil {
		return err
	}
	defer r.Close()

	innerNorm := strings.ReplaceAll(innerPath, "\\", "/")
	innerNorm = strings.Trim(innerNorm, "/")

	for _, f := range r.File {
		fNorm := strings.ReplaceAll(f.Name, "\\", "/")
		fNorm = strings.Trim(fNorm, "/")
		if strings.EqualFold(fNorm, innerNorm) {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			defer rc.Close()
			_, err = io.Copy(target, rc)
			return err
		}
	}

	return fmt.Errorf("Arşiv içinde dosya bulunamadı: %s", innerPath)
}
