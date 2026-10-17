//go:build simulation || test

package simulation

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// FixtureScenario defines specific edge case trees to populate in MockDriveServer.
type FixtureScenario struct {
	TotalFiles            int
	MaxDepth              int
	IncludeWorkspaceFiles bool
	IncludeDuplicates     bool
	IncludeForbiddenChars bool
	IncludeZeroByte       bool
	IncludeLargeFiles     bool
	IncludeUnicodeEmojis  bool
}

// GenerateVirtualDriveTree populates a MockDriveServer with a realistic or extreme directory tree.
func GenerateVirtualDriveTree(server *MockDriveServer, sc FixtureScenario) {
	parentIDs := []string{"root"}
	created := 0

	// 1. Google Workspace Native Files
	if sc.IncludeWorkspaceFiles {
		wsFiles := []struct {
			name     string
			mimeType string
		}{
			{"Yıllık Strateji Raporu 2026", "application/vnd.google-apps.document"},
			{"Finansal Bütçe ve Maliyet Tablosu", "application/vnd.google-apps.spreadsheet"},
			{"Yönetim Kurulu Sunumu", "application/vnd.google-apps.presentation"},
			{"Mimari Şema ve Diyagram", "application/vnd.google-apps.drawing"},
		}
		for i, wf := range wsFiles {
			server.AddFile(&MockFile{
				ID:           fmt.Sprintf("ws_doc_%d", i+1),
				Name:         wf.name,
				MimeType:     wf.mimeType,
				Parents:      []string{"root"},
				ModifiedTime: time.Now().UTC().Format(time.RFC3339),
			})
			created++
		}
	}

	// 2. Windows NTFS Forbidden & Edge-case Names
	if sc.IncludeForbiddenChars {
		forbiddenCases := []string{
			"Rapor: Bölüm <1> & Sonuç [v2]?.pdf",
			"CON.txt",
			"PRN.docx",
			"AUX.log",
			"NUL.dat",
			"COM1.csv",
			"Klasör Sonu Boşluklu   ",
			"Klasör Sonu Noktalı...",
			"İki*Yıldız|Ve\"Tırnak/Ters\\Slash.txt",
		}
		for i, name := range forbiddenCases {
			server.AddFile(&MockFile{
				ID:           fmt.Sprintf("forbidden_%d", i+1),
				Name:         name,
				MimeType:     "text/plain",
				Parents:      []string{"root"},
				Content:      []byte(fmt.Sprintf("Forbidden name payload for: %s", name)),
				ModifiedTime: time.Now().UTC().Format(time.RFC3339),
			})
			created++
		}
	}

	// 3. Duplicate Filenames in the Same Folder
	if sc.IncludeDuplicates {
		for i := 1; i <= 3; i++ {
			server.AddFile(&MockFile{
				ID:           fmt.Sprintf("duplicate_file_%d", i),
				Name:         "Aynı_İsimli_Çakışan_Belge.pdf",
				MimeType:     "application/pdf",
				Parents:      []string{"root"},
				Content:      []byte(fmt.Sprintf("Duplicate file content version %d - %s", i, time.Now().String())),
				ModifiedTime: time.Now().UTC().Format(time.RFC3339),
			})
			created++
		}
	}

	// 4. Unicode, Multilingual & Emoji Filenames
	if sc.IncludeUnicodeEmojis {
		unicodeCases := []string{
			"🇹🇷 Türkçe_İşletim_Sistemi_ĞğŞşİıÖöÜüÇç.pdf",
			"🇯🇵 日本語のドキュメント_プロジェクト計画.xlsx",
			"🇸🇦 تقرير_المشروع_السري.docx",
			"🚀 Proje_Planı_🔥_v1.0_⚡.zip",
		}
		for i, name := range unicodeCases {
			server.AddFile(&MockFile{
				ID:           fmt.Sprintf("unicode_%d", i+1),
				Name:         name,
				MimeType:     "application/octet-stream",
				Parents:      []string{"root"},
				Content:      []byte(fmt.Sprintf("Unicode content payload for %s", name)),
				ModifiedTime: time.Now().UTC().Format(time.RFC3339),
			})
			created++
		}
	}

	// 5. Zero-byte and Large Files
	if sc.IncludeZeroByte {
		server.AddFile(&MockFile{
			ID:           "zero_byte_file",
			Name:         "BOS_DOSYA_SIFIR_BAYT.dat",
			MimeType:     "application/octet-stream",
			Parents:      []string{"root"},
			Content:      []byte{},
			ModifiedTime: time.Now().UTC().Format(time.RFC3339),
		})
		created++
	}

	if sc.IncludeLargeFiles {
		largeData := make([]byte, 2*1024*1024) // 2MB simulated chunk
		rand.Read(largeData)
		server.AddFile(&MockFile{
			ID:           "large_sim_file",
			Name:         "Buyuk_Veri_Seti_2MB.bin",
			MimeType:     "application/octet-stream",
			Parents:      []string{"root"},
			Content:      largeData,
			ModifiedTime: time.Now().UTC().Format(time.RFC3339),
		})
		created++
	}

	// 6. Deep Nested Hierarchy (Up to MaxDepth)
	depth := sc.MaxDepth
	if depth <= 0 {
		depth = 3
	}
	currentParent := "root"
	for d := 1; d <= depth; d++ {
		folderID := fmt.Sprintf("folder_depth_%d", d)
		folderName := fmt.Sprintf("Klasör_Seviye_%d", d)
		server.AddFile(&MockFile{
			ID:           folderID,
			Name:         folderName,
			MimeType:     "application/vnd.google-apps.folder",
			Parents:      []string{currentParent},
			ModifiedTime: time.Now().UTC().Format(time.RFC3339),
		})
		parentIDs = append(parentIDs, folderID)

		// Add a file in this nested folder
		server.AddFile(&MockFile{
			ID:           fmt.Sprintf("file_at_depth_%d", d),
			Name:         fmt.Sprintf("Derin_Dosya_Seviye_%d.txt", d),
			MimeType:     "text/plain",
			Parents:      []string{folderID},
			Content:      []byte(fmt.Sprintf("Content at depth level %d", d)),
			ModifiedTime: time.Now().UTC().Format(time.RFC3339),
		})
		created++
		currentParent = folderID
	}

	// 7. Bulk Files Generation (to reach TotalFiles)
	for created < sc.TotalFiles {
		idx := created + 1
		pID := parentIDs[idx%len(parentIDs)]
		server.AddFile(&MockFile{
			ID:           fmt.Sprintf("bulk_file_%d", idx),
			Name:         "Standart_Belge_" + strconv.Itoa(idx) + ".txt",
			MimeType:     "text/plain",
			Parents:      []string{pID},
			Content:      []byte("Standard file content " + strconv.Itoa(idx)),
			ModifiedTime: time.Now().UTC().Format(time.RFC3339),
		})
		created++
	}
}

// LockFileForSimulation opens a file with exclusive lock to simulate external locks (e.g. Word/Excel/Antivirus).
// Returns a unlock cleanup function.
func LockFileForSimulation(filePath string) (func(), error) {
	f, err := os.OpenFile(filePath, os.O_RDWR|os.O_CREATE, 0666)
	if err != nil {
		return nil, err
	}
	// On Windows, keeping os.OpenFile open with O_RDWR locks write access for other processes.
	return func() {
		f.Close()
	}, nil
}

// CountLocalFiles recursively counts files in a local directory.
func CountLocalFiles(dir string) (int, error) {
	count := 0
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() {
			count++
		}
		return nil
	})
	return count, err
}
