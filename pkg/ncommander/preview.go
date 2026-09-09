package ncommander

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// FilePreview represents formatted preview data for F3 viewer
type FilePreview struct {
	Type     string `json:"type"`      // "text", "image", "docx", "pdf", "binary"
	Content  string `json:"content"`   // Text content or base64 data for image
	MimeType string `json:"mime_type"` // e.g. image/jpeg, text/plain
	Size     int64  `json:"size"`
	Name     string `json:"name"`
	Info     string `json:"info"`
}

var textExtensions = map[string]bool{
	".txt": true, ".log": true, ".md": true, ".json": true, ".xml": true,
	".html": true, ".htm": true, ".css": true, ".js": true, ".ts": true,
	".go": true, ".cs": true, ".py": true, ".c": true, ".cpp": true,
	".h": true, ".java": true, ".sql": true, ".yaml": true, ".yml": true,
	".ini": true, ".cfg": true, ".conf": true, ".bat": true, ".cmd": true,
	".sh": true, ".ps1": true, ".csv": true, ".tsv": true, ".env": true,
	".gitignore": true, ".dockerignore": true,
}

var imageExtensions = map[string]string{
	".jpg": "image/jpeg", ".jpeg": "image/jpeg",
	".png": "image/png", ".gif": "image/gif",
	".bmp": "image/bmp", ".webp": "image/webp",
	".svg": "image/svg+xml", ".ico": "image/x-icon",
}

// GenerateLocalFilePreview generates preview data for a local file
func GenerateLocalFilePreview(ctx context.Context, localPath string) (*FilePreview, error) {
	fi, err := os.Stat(localPath)
	if err != nil {
		return nil, err
	}
	if fi.IsDir() {
		return nil, fmt.Errorf("klasörler için önizleme yapılamaz")
	}

	name := fi.Name()
	ext := strings.ToLower(filepath.Ext(name))
	size := fi.Size()

	// 1. IMAGE PREVIEW
	if mimeType, isImg := imageExtensions[ext]; isImg {
		if size > 25*1024*1024 {
			return &FilePreview{
				Type:    "text",
				Name:    name,
				Size:    size,
				Content: fmt.Sprintf("Resim dosyası önizleme için çok büyük (%s). Harici programla açabilirsiniz.", FormatSizeDisplay(size, false)),
			}, nil
		}

		data, err := os.ReadFile(localPath)
		if err != nil {
			return nil, err
		}

		b64 := base64.StdEncoding.EncodeToString(data)
		return &FilePreview{
			Type:     "image",
			Name:     name,
			Size:     size,
			MimeType: mimeType,
			Content:  b64,
			Info:     fmt.Sprintf("%s (%s)", mimeType, FormatSizeDisplay(size, false)),
		}, nil
	}

	// 2. DOCX WORD DOCUMENT PREVIEW
	if ext == ".docx" {
		text, err := extractDocxText(localPath)
		if err == nil && len(text) > 0 {
			return &FilePreview{
				Type:     "text",
				Name:     name,
				Size:     size,
				MimeType: "text/plain",
				Content:  text,
				Info:     fmt.Sprintf("Word Belgesi (%s) — Metin Önizleme", FormatSizeDisplay(size, false)),
			}, nil
		}
		// If extract failed, fallback to external prompt
		return &FilePreview{
			Type:    "text",
			Name:    name,
			Size:    size,
			Content: fmt.Sprintf("📄 Word Belgesi (%s)\n\nBu belgeyi Microsoft Word veya ilişkili varsayılan programda açmak için Enter tuşuna basabilir veya çift tıklayabilirsiniz.", name),
			Info:    "DOCX Belgesi",
		}, nil
	}

	// 3. PDF PREVIEW PROMPT
	if ext == ".pdf" {
		return &FilePreview{
			Type:    "text",
			Name:    name,
			Size:    size,
			Content: fmt.Sprintf("📕 PDF Belgesi (%s)\nBoyut: %s\n\nPDF belgesini görüntülemek için Enter tuşuna basarak varsayılan PDF okuyucunuzda açabilirsiniz.", name, FormatSizeDisplay(size, false)),
			Info:    "PDF Dosyası",
		}, nil
	}

	// 4. TEXT FILE PREVIEW
	if textExtensions[ext] || isTextFile(localPath) {
		if size > 15*1024*1024 {
			return &FilePreview{
				Type:    "text",
				Name:    name,
				Size:    size,
				Content: fmt.Sprintf("Metin dosyası çok büyük (%s, maks 15 MB önizlenebilir).", FormatSizeDisplay(size, false)),
			}, nil
		}

		data, err := os.ReadFile(localPath)
		if err != nil {
			return nil, err
		}

		return &FilePreview{
			Type:     "text",
			Name:     name,
			Size:     size,
			MimeType: "text/plain",
			Content:  string(data),
			Info:     fmt.Sprintf("Metin Dosyası (%s, %d karakter)", FormatSizeDisplay(size, false), len(data)),
		}, nil
	}

	// 5. BINARY / OTHER FILE (HEX VIEW)
	f, err := os.Open(localPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	head := make([]byte, 4096)
	n, _ := f.Read(head)
	hexDump := formatHexDump(head[:n])

	return &FilePreview{
		Type:     "text",
		Name:     name,
		Size:     size,
		MimeType: "application/octet-stream",
		Content:  fmt.Sprintf("İkili (Binary) Dosya - Hex Önizleme (İlk %d bayt):\n\n%s", n, hexDump),
		Info:     fmt.Sprintf("İkili Dosya (%s)", FormatSizeDisplay(size, false)),
	}, nil
}

// extractDocxText extracts paragraph text from a .docx file's word/document.xml
func extractDocxText(docxPath string) (string, error) {
	r, err := zip.OpenReader(docxPath)
	if err != nil {
		return "", err
	}
	defer r.Close()

	var docFile *zip.File
	for _, f := range r.File {
		if f.Name == "word/document.xml" {
			docFile = f
			break
		}
	}
	if docFile == nil {
		return "", fmt.Errorf("word/document.xml bulunamadı")
	}

	rc, err := docFile.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()

	var sb strings.Builder
	decoder := xml.NewDecoder(rc)

	inText := false
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		switch t := token.(type) {
		case xml.StartElement:
			if t.Name.Local == "t" {
				inText = true
			} else if t.Name.Local == "p" || t.Name.Local == "br" {
				sb.WriteString("\n")
			}
		case xml.EndElement:
			if t.Name.Local == "t" {
				inText = false
			}
		case xml.CharData:
			if inText {
				sb.WriteString(string(t))
			}
		}
	}

	return strings.TrimSpace(sb.String()), nil
}

func isTextFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	buf := make([]byte, 512)
	n, err := f.Read(buf)
	if err != nil && err != io.EOF {
		return false
	}
	if n == 0 {
		return true
	}

	contentType := http.DetectContentType(buf[:n])
	return strings.HasPrefix(contentType, "text/")
}

func formatHexDump(data []byte) string {
	var sb strings.Builder
	for i := 0; i < len(data); i += 16 {
		end := i + 16
		if end > len(data) {
			end = len(data)
		}
		chunk := data[i:end]

		// Offset
		sb.WriteString(fmt.Sprintf("%08X: ", i))

		// Hex bytes
		for j := 0; j < 16; j++ {
			if j < len(chunk) {
				sb.WriteString(fmt.Sprintf("%02X ", chunk[j]))
			} else {
				sb.WriteString("   ")
			}
			if j == 7 {
				sb.WriteString(" ")
			}
		}

		sb.WriteString(" |")
		// ASCII representation
		for _, b := range chunk {
			if b >= 32 && b <= 126 {
				sb.WriteByte(b)
			} else {
				sb.WriteByte('.')
			}
		}
		sb.WriteString("|\n")
	}
	return sb.String()
}

// GenerateGDriveFilePreview generates preview data for a Google Drive file
func (s *GDriveFileSource) GeneratePreview(ctx context.Context, virtualPath string) (*FilePreview, error) {
	var buf bytes.Buffer
	err := s.Download(ctx, virtualPath, &buf, nil)
	if err != nil {
		return nil, err
	}

	data := buf.Bytes()
	name := filepath.Base(virtualPath)
	ext := strings.ToLower(filepath.Ext(name))
	size := int64(len(data))

	if mimeType, isImg := imageExtensions[ext]; isImg {
		b64 := base64.StdEncoding.EncodeToString(data)
		return &FilePreview{
			Type:     "image",
			Name:     name,
			Size:     size,
			MimeType: mimeType,
			Content:  b64,
			Info:     fmt.Sprintf("%s (%s)", mimeType, FormatSizeDisplay(size, false)),
		}, nil
	}

	if ext == ".docx" {
		textReader, err := zip.NewReader(bytes.NewReader(data), size)
		if err == nil {
			for _, f := range textReader.File {
				if f.Name == "word/document.xml" {
					rc, err := f.Open()
					if err == nil {
						var sb strings.Builder
						dec := xml.NewDecoder(rc)
						inText := false
						for {
							token, tErr := dec.Token()
							if tErr != nil {
								break
							}
							switch t := token.(type) {
							case xml.StartElement:
								if t.Name.Local == "t" {
									inText = true
								} else if t.Name.Local == "p" {
									sb.WriteString("\n")
								}
							case xml.EndElement:
								if t.Name.Local == "t" {
									inText = false
								}
							case xml.CharData:
								if inText {
									sb.WriteString(string(t))
								}
							}
						}
						_ = rc.Close()
						return &FilePreview{
							Type:     "text",
							Name:     name,
							Size:     size,
							MimeType: "text/plain",
							Content:  strings.TrimSpace(sb.String()),
							Info:     fmt.Sprintf("Google Drive Word Belgesi (%s)", FormatSizeDisplay(size, false)),
						}, nil
					}
				}
			}
		}
	}

	// Text or hex
	contentType := http.DetectContentType(data)
	if strings.HasPrefix(contentType, "text/") || textExtensions[ext] {
		return &FilePreview{
			Type:     "text",
			Name:     name,
			Size:     size,
			MimeType: "text/plain",
			Content:  string(data),
			Info:     fmt.Sprintf("Google Drive Metin Dosyası (%s)", FormatSizeDisplay(size, false)),
		}, nil
	}

	// Hex dump
	limit := len(data)
	if limit > 4096 {
		limit = 4096
	}
	hexDump := formatHexDump(data[:limit])

	return &FilePreview{
		Type:     "text",
		Name:     name,
		Size:     size,
		MimeType: "application/octet-stream",
		Content:  fmt.Sprintf("Google Drive İkili Dosya - Hex Önizleme:\n\n%s", hexDump),
		Info:     fmt.Sprintf("Google Drive Dosyası (%s)", FormatSizeDisplay(size, false)),
	}, nil
}
