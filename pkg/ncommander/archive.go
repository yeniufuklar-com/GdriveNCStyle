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

	// Note: zip.OpenReader above has already allocated the whole central
	// directory (known, pre-existing); the cap below bounds only the number of
	// entries returned for the requested directory.
	total := 0
	addEntry := func(e FileEntry) {
		total++
		if total <= maxArchiveEntries {
			entries = append(entries, e)
		}
	}

	for _, f := range r.File {
		entryName, ok := normalizeEntryName(f.Name)
		if !ok {
			continue // "..": would leave the archive's virtual root
		}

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
				addEntry(FileEntry{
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
			addEntry(FileEntry{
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

	if total > maxArchiveEntries {
		return nil, &archiveLimitError{fmt.Sprintf("Bu klasörde çok fazla öğe var (%d, en fazla 100.000). Listelenemiyor.", total)}
	}
	return entries, nil
}

// normalizeEntryName converts an archive entry name into a clean,
// slash-separated relative name: backslashes become "/", leading "/" and "."
// / empty components are dropped. ok is false when any component is exactly
// "..", so such entries can never escape the virtual root.
func normalizeEntryName(name string) (string, bool) {
	parts := strings.Split(strings.ReplaceAll(name, "\\", "/"), "/")
	out := parts[:0]
	for _, p := range parts {
		switch p {
		case "", ".":
			continue
		case "..":
			return "", false
		}
		out = append(out, p)
	}
	return strings.Join(out, "/"), true
}

// ExtractArchiveFile reads a specific file from inside an archive and writes to target writer.
// Entries larger than maxArchivePreviewBytes are refused (ErrArchiveLimit).
func ExtractArchiveFile(archiveFile string, innerPath string, target io.Writer) error {
	return extractArchiveFileLimit(archiveFile, innerPath, target, maxArchivePreviewBytes)
}

// archiveTooLargeError: size==0 means the real size is unknown (copy-time cap
// tripped on a lying/streamed entry), so only "larger than limit" is stated.
func archiveTooLargeError(size uint64, limit int64) error {
	if size == 0 {
		return &archiveLimitError{fmt.Sprintf("Arşiv içindeki dosya önizleme için çok büyük (en az %d MB). Arşivi açarak görüntüleyin.", limit>>20)}
	}
	disp := FormatSizeDisplay(int64(min(size, uint64(1)<<62)), false)
	return &archiveLimitError{fmt.Sprintf("Arşiv içindeki dosya önizleme için çok büyük (%s, en fazla %d MB). Arşivi açarak görüntüleyin.", disp, limit>>20)}
}

// extractArchiveFileLimit is ExtractArchiveFile with an explicit byte cap. The
// cap is checked against the declared size up front and again while copying,
// because declared sizes in a crafted header can lie.
func extractArchiveFileLimit(archiveFile string, innerPath string, target io.Writer, limit int64) error {
	r, err := zip.OpenReader(archiveFile)
	if err != nil {
		return err
	}
	defer r.Close()

	innerNorm := strings.ReplaceAll(innerPath, "\\", "/")
	innerNorm = strings.Trim(innerNorm, "/")

	for _, f := range r.File {
		fNorm, ok := normalizeEntryName(f.Name)
		if !ok {
			continue
		}
		if strings.EqualFold(fNorm, innerNorm) {
			if f.UncompressedSize64 > uint64(limit) {
				return archiveTooLargeError(f.UncompressedSize64, limit)
			}
			rc, err := f.Open()
			if err != nil {
				return err
			}
			defer rc.Close()
			n, err := io.Copy(target, io.LimitReader(rc, limit+1))
			if err != nil {
				return err
			}
			if n > limit {
				return archiveTooLargeError(0, limit)
			}
			return nil
		}
	}

	return fmt.Errorf("Arşiv içinde dosya bulunamadı: %s", innerPath)
}
