package ncommander

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// DocMetadata contains document-specific properties like page count, word count, sheet count
type DocMetadata struct {
	PageCount   int    `json:"page_count,omitempty"`
	WordCount   int    `json:"word_count,omitempty"`
	SheetCount  int    `json:"sheet_count,omitempty"`
	SheetNames  string `json:"sheet_names,omitempty"`
	SlideCount  int    `json:"slide_count,omitempty"`
	Title       string `json:"title,omitempty"`
	Author      string `json:"author,omitempty"`
	SummaryText string `json:"summary_text,omitempty"`
}

var (
	rePagesTag   = regexp.MustCompile(`(?i)<Pages>(\d+)</Pages>`)
	reWordsTag   = regexp.MustCompile(`(?i)<Words>(\d+)</Words>`)
	reSlidesTag  = regexp.MustCompile(`(?i)<Slides>(\d+)</Slides>`)
	reTitleTag   = regexp.MustCompile(`(?i)<dc:title[^>]*>(.*?)</dc:title>`)
	reCreatorTag = regexp.MustCompile(`(?i)<dc:creator[^>]*>(.*?)</dc:creator>`)
	reSheetTag   = regexp.MustCompile(`(?i)<sheet\s+[^>]*name="([^"]+)"`)
	rePdfCount   = regexp.MustCompile(`(?i)/Type\s*/Pages.*?/Count\s+(\d+)`)
	rePdfPage    = regexp.MustCompile(`(?i)/Type\s*/Page\b`)
	rePdfTitle   = regexp.MustCompile(`(?i)/Title\s*\(([^)]+)\)`)
	rePdfAuthor  = regexp.MustCompile(`(?i)/Author\s*\(([^)]+)\)`)
)

// maxDocMetaEntryBytes bounds how much of a single zip entry (e.g. docProps/core.xml)
// is decompressed while extracting metadata, to defuse zip bombs.
const maxDocMetaEntryBytes = 8 << 20

// readZipEntryLimited decompresses at most maxDocMetaEntryBytes of a zip entry.
// It returns ok=false when the entry cannot be opened or is larger than the
// limit (declared or actual); the caller then skips that piece of metadata.
func readZipEntryLimited(f *zip.File) ([]byte, bool) {
	if f.UncompressedSize64 > maxDocMetaEntryBytes {
		return nil, false
	}
	rc, err := f.Open()
	if err != nil {
		return nil, false
	}
	defer rc.Close()
	// Read errors are ignored like before (partial data is still parsed),
	// only the size bound is enforced.
	data, _ := io.ReadAll(io.LimitReader(rc, maxDocMetaEntryBytes+1))
	if len(data) > maxDocMetaEntryBytes {
		return nil, false
	}
	return data, true
}

// ExtractDocMetadata extracts metadata for PDF and Office documents (.docx, .xlsx, .pptx)
func ExtractDocMetadata(filePath string) *DocMetadata {
	ext := strings.ToLower(filepath.Ext(filePath))

	switch ext {
	case ".pdf":
		return parsePDF(filePath)
	case ".docx", ".docm":
		return parseDocx(filePath)
	case ".xlsx", ".xlsm":
		return parseXlsx(filePath)
	case ".pptx", ".pptm":
		return parsePptx(filePath)
	}

	return nil
}

// ----------------------------------------------------------------------
// PDF Parser
// ----------------------------------------------------------------------

func parsePDF(filePath string) *DocMetadata {
	f, err := os.Open(filePath)
	if err != nil {
		return nil
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil || stat.Size() < 32 {
		return nil
	}

	meta := &DocMetadata{}
	readLen := int64(2 * 1024 * 1024)
	if readLen > stat.Size() {
		readLen = stat.Size()
	}

	// Read head and tail of PDF
	buf := make([]byte, readLen)
	n, _ := f.Read(buf)
	content := string(buf[:n])

	if stat.Size() > readLen {
		tailBuf := make([]byte, 64*1024)
		if tn, tErr := f.ReadAt(tailBuf, stat.Size()-int64(len(tailBuf))); tErr == nil {
			content += string(tailBuf[:tn])
		}
	}

	// Search for /Type /Pages /Count N
	matches := rePdfCount.FindAllStringSubmatch(content, -1)
	maxCount := 0
	for _, m := range matches {
		if len(m) > 1 {
			if cnt, cErr := strconv.Atoi(m[1]); cErr == nil && cnt > maxCount {
				maxCount = cnt
			}
		}
	}

	if maxCount > 0 {
		meta.PageCount = maxCount
	} else {
		// Fallback: count individual /Type /Page occurrences
		pageMatches := rePdfPage.FindAllString(content, -1)
		if len(pageMatches) > 0 {
			meta.PageCount = len(pageMatches)
		}
	}

	if tMatch := rePdfTitle.FindStringSubmatch(content); len(tMatch) > 1 {
		meta.Title = strings.TrimSpace(tMatch[1])
	}
	if aMatch := rePdfAuthor.FindStringSubmatch(content); len(aMatch) > 1 {
		meta.Author = strings.TrimSpace(aMatch[1])
	}

	if meta.PageCount > 0 {
		meta.SummaryText = fmt.Sprintf("%d Sayfa", meta.PageCount)
	}

	return meta
}

// ----------------------------------------------------------------------
// DOCX Parser (Word)
// ----------------------------------------------------------------------

func parseDocx(filePath string) *DocMetadata {
	r, err := zip.OpenReader(filePath)
	if err != nil {
		return nil
	}
	defer r.Close()

	meta := &DocMetadata{}

	for _, f := range r.File {
		if f.Name == "docProps/app.xml" {
			if data, ok := readZipEntryLimited(f); ok {
				s := string(data)
				if pMatch := rePagesTag.FindStringSubmatch(s); len(pMatch) > 1 {
					meta.PageCount, _ = strconv.Atoi(pMatch[1])
				}
				if wMatch := reWordsTag.FindStringSubmatch(s); len(wMatch) > 1 {
					meta.WordCount, _ = strconv.Atoi(wMatch[1])
				}
			}
		} else if f.Name == "docProps/core.xml" {
			if data, ok := readZipEntryLimited(f); ok {
				s := string(data)
				if tMatch := reTitleTag.FindStringSubmatch(s); len(tMatch) > 1 {
					meta.Title = strings.TrimSpace(tMatch[1])
				}
				if cMatch := reCreatorTag.FindStringSubmatch(s); len(cMatch) > 1 {
					meta.Author = strings.TrimSpace(cMatch[1])
				}
			}
		}
	}

	parts := make([]string, 0, 2)
	if meta.PageCount > 0 {
		parts = append(parts, fmt.Sprintf("%d Sayfa", meta.PageCount))
	}
	if meta.WordCount > 0 {
		parts = append(parts, fmt.Sprintf("%s Kelime", formatNumberWithDots(int64(meta.WordCount))))
	}
	if len(parts) > 0 {
		meta.SummaryText = strings.Join(parts, ", ")
	}

	return meta
}

// ----------------------------------------------------------------------
// XLSX Parser (Excel)
// ----------------------------------------------------------------------

func parseXlsx(filePath string) *DocMetadata {
	r, err := zip.OpenReader(filePath)
	if err != nil {
		return nil
	}
	defer r.Close()

	meta := &DocMetadata{}
	sheetNames := make([]string, 0)

	for _, f := range r.File {
		if f.Name == "xl/workbook.xml" {
			if data, ok := readZipEntryLimited(f); ok {
				matches := reSheetTag.FindAllStringSubmatch(string(data), -1)
				for _, m := range matches {
					if len(m) > 1 {
						name := strings.TrimSpace(m[1])
						if name != "" {
							sheetNames = append(sheetNames, name)
						}
					}
				}
			}
		} else if f.Name == "docProps/core.xml" {
			if data, ok := readZipEntryLimited(f); ok {
				s := string(data)
				if tMatch := reTitleTag.FindStringSubmatch(s); len(tMatch) > 1 {
					meta.Title = strings.TrimSpace(tMatch[1])
				}
				if cMatch := reCreatorTag.FindStringSubmatch(s); len(cMatch) > 1 {
					meta.Author = strings.TrimSpace(cMatch[1])
				}
			}
		}
	}

	meta.SheetCount = len(sheetNames)
	if meta.SheetCount > 0 {
		meta.SheetNames = strings.Join(sheetNames, ", ")
		meta.SummaryText = fmt.Sprintf("%d Çalışma Sayfası (%s)", meta.SheetCount, meta.SheetNames)
	}

	return meta
}

// ----------------------------------------------------------------------
// PPTX Parser (PowerPoint)
// ----------------------------------------------------------------------

func parsePptx(filePath string) *DocMetadata {
	r, err := zip.OpenReader(filePath)
	if err != nil {
		return nil
	}
	defer r.Close()

	meta := &DocMetadata{}

	for _, f := range r.File {
		if f.Name == "docProps/app.xml" {
			if data, ok := readZipEntryLimited(f); ok {
				if sMatch := reSlidesTag.FindStringSubmatch(string(data)); len(sMatch) > 1 {
					meta.SlideCount, _ = strconv.Atoi(sMatch[1])
				}
			}
		} else if f.Name == "docProps/core.xml" {
			if data, ok := readZipEntryLimited(f); ok {
				s := string(data)
				if tMatch := reTitleTag.FindStringSubmatch(s); len(tMatch) > 1 {
					meta.Title = strings.TrimSpace(tMatch[1])
				}
				if cMatch := reCreatorTag.FindStringSubmatch(s); len(cMatch) > 1 {
					meta.Author = strings.TrimSpace(cMatch[1])
				}
			}
		}
	}

	if meta.SlideCount > 0 {
		meta.SummaryText = fmt.Sprintf("%d Slayt", meta.SlideCount)
	}

	return meta
}

func formatNumberWithDots(n int64) string {
	in := strconv.FormatInt(n, 10)
	var out bytes.Buffer
	l := len(in)
	for i, c := range in {
		out.WriteRune(c)
		if (l-i-1)%3 == 0 && i < l-1 {
			out.WriteRune('.')
		}
	}
	return out.String()
}
