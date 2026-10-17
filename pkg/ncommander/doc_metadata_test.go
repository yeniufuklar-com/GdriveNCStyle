package ncommander

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func TestParseDocx(t *testing.T) {
	tmpDir := t.TempDir()
	docxPath := filepath.Join(tmpDir, "sample.docx")

	f, err := os.Create(docxPath)
	if err != nil {
		t.Fatalf("Failed to create docx: %v", err)
	}
	zw := zip.NewWriter(f)

	appXml := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Properties xmlns="http://schemas.openxmlformats.org/officeDocument/2006/extended-properties">
    <Pages>14</Pages>
    <Words>3450</Words>
</Properties>`
	fw, _ := zw.Create("docProps/app.xml")
	fw.Write([]byte(appXml))

	coreXml := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>Proje Raporu</dc:title>
    <dc:creator>Demo</dc:creator>
</cp:coreProperties>`
	fwCore, _ := zw.Create("docProps/core.xml")
	fwCore.Write([]byte(coreXml))

	zw.Close()
	f.Close()

	meta := ExtractDocMetadata(docxPath)
	if meta == nil {
		t.Fatalf("Expected non-nil DocMetadata for DOCX")
	}

	if meta.PageCount != 14 {
		t.Errorf("Expected 14 pages, got %d", meta.PageCount)
	}
	if meta.WordCount != 3450 {
		t.Errorf("Expected 3450 words, got %d", meta.WordCount)
	}
	if meta.Title != "Proje Raporu" {
		t.Errorf("Expected title 'Proje Raporu', got '%s'", meta.Title)
	}
	if meta.Author != "Demo" {
		t.Errorf("Expected author 'Demo', got '%s'", meta.Author)
	}
}

func TestParsePDF(t *testing.T) {
	tmpDir := t.TempDir()
	pdfPath := filepath.Join(tmpDir, "sample.pdf")

	pdfContent := `%PDF-1.4
1 0 obj
<< /Type /Catalog /Pages 2 0 R >>
endobj
2 0 obj
<< /Type /Pages /Kids [3 0 R 4 0 R 5 0 R] /Count 3 >>
endobj
trailer
<< /Info 6 0 R >>
%%EOF`

	if err := os.WriteFile(pdfPath, []byte(pdfContent), 0644); err != nil {
		t.Fatalf("Failed to write pdf: %v", err)
	}

	meta := ExtractDocMetadata(pdfPath)
	if meta == nil {
		t.Fatalf("Expected non-nil DocMetadata for PDF")
	}

	if meta.PageCount != 3 {
		t.Errorf("Expected 3 pages, got %d", meta.PageCount)
	}
}
