package ncommander

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"google.golang.org/api/drive/v3"
)

// Manager is the top-level facade coordinating sources and operations
type Manager struct {
	localSource  *LocalFileSource
	gdriveSource *GDriveFileSource
	opsService   *OperationsService
	mu           sync.RWMutex
}

func NewManager(driveSrv *drive.Service) *Manager {
	return &Manager{
		localSource:  NewLocalFileSource(),
		gdriveSource: NewGDriveFileSource(driveSrv),
		opsService:   NewOperationsService(),
	}
}

func (m *Manager) SetDriveService(srv *drive.Service) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gdriveSource.SetService(srv)
}

func (m *Manager) GetSource(kind FileSourceKind) (FileSource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	switch kind {
	case SourceLocal:
		return m.localSource, nil
	case SourceGDrive:
		return m.gdriveSource, nil
	default:
		return nil, fmt.Errorf("desteklenmeyen dosya kaynağı: %s", kind)
	}
}

func (m *Manager) GetDrives() []FileEntry {
	return GetDrives()
}

func (m *Manager) ListEntries(ctx context.Context, kind FileSourceKind, targetPath string) ([]FileEntry, error) {
	if kind == SourceLocal && IsArchivePath(targetPath) {
		archiveFile, innerPath := SplitArchivePath(targetPath)
		return ListArchiveEntries(archiveFile, innerPath)
	}

	src, err := m.GetSource(kind)
	if err != nil {
		return nil, err
	}
	return src.List(ctx, targetPath)
}

func (m *Manager) Cancel() {
	m.opsService.Cancel()
}

func (m *Manager) Copy(
	ctx context.Context,
	srcKind FileSourceKind,
	itemPaths []string,
	targetKind FileSourceKind,
	targetDir string,
	conflict ConflictAction,
	onProgress func(p TransferProgress),
) error {
	src, err := m.GetSource(srcKind)
	if err != nil {
		return err
	}
	tgt, err := m.GetSource(targetKind)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	m.opsService.SetCancel(cancel)
	defer m.opsService.SetCancel(nil)

	// Pre-count files for accurate progress
	var entries []FileEntry
	totalFiles := 0

	for _, itemPath := range itemPaths {
		baseName := filepath.Base(itemPath)
		if srcKind == SourceGDrive {
			baseName = path.Base(normalizeVirtualPath(itemPath))
		}
		parentPath := filepath.Dir(itemPath)
		if srcKind == SourceGDrive {
			parentPath = path.Dir(normalizeVirtualPath(itemPath))
		}

		list, err := src.List(ctx, parentPath)
		if err != nil {
			return err
		}

		var matched *FileEntry
		for _, e := range list {
			if strings.EqualFold(e.Name, baseName) {
				matched = &e
				break
			}
		}

		if matched != nil {
			entries = append(entries, *matched)
			totalFiles += CountFiles(ctx, src, *matched)
		}
	}

	if totalFiles == 0 {
		totalFiles = len(entries)
	}
	if totalFiles == 0 {
		totalFiles = 1
	}

	currentIdx := 0
	for _, entry := range entries {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		err := m.opsService.CopyEntry(ctx, src, entry, tgt, targetDir, conflict, onProgress, &currentIdx, totalFiles)
		if err != nil {
			return err
		}
	}

	return nil
}

func (m *Manager) Move(
	ctx context.Context,
	srcKind FileSourceKind,
	itemPaths []string,
	targetKind FileSourceKind,
	targetDir string,
	conflict ConflictAction,
	onProgress func(p TransferProgress),
) error {
	src, err := m.GetSource(srcKind)
	if err != nil {
		return err
	}
	tgt, err := m.GetSource(targetKind)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	m.opsService.SetCancel(cancel)
	defer m.opsService.SetCancel(nil)

	var entries []FileEntry
	totalFiles := 0

	for _, itemPath := range itemPaths {
		baseName := filepath.Base(itemPath)
		if srcKind == SourceGDrive {
			baseName = path.Base(normalizeVirtualPath(itemPath))
		}
		parentPath := filepath.Dir(itemPath)
		if srcKind == SourceGDrive {
			parentPath = path.Dir(normalizeVirtualPath(itemPath))
		}

		list, err := src.List(ctx, parentPath)
		if err != nil {
			return err
		}

		var matched *FileEntry
		for _, e := range list {
			if strings.EqualFold(e.Name, baseName) {
				matched = &e
				break
			}
		}

		if matched != nil {
			entries = append(entries, *matched)
			totalFiles += CountFiles(ctx, src, *matched)
		}
	}

	if totalFiles == 0 {
		totalFiles = len(entries)
	}
	if totalFiles == 0 {
		totalFiles = 1
	}

	currentIdx := 0
	for _, entry := range entries {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		err := m.opsService.MoveEntry(ctx, src, entry, tgt, targetDir, conflict, onProgress, &currentIdx, totalFiles)
		if err != nil {
			return err
		}
	}

	return nil
}

func (m *Manager) Delete(ctx context.Context, kind FileSourceKind, itemPaths []string) error {
	src, err := m.GetSource(kind)
	if err != nil {
		return err
	}

	for _, p := range itemPaths {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		if err := src.Delete(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) CreateFolder(ctx context.Context, kind FileSourceKind, parentPath string, name string) error {
	src, err := m.GetSource(kind)
	if err != nil {
		return err
	}

	full := filepath.Join(parentPath, name)
	if kind == SourceGDrive {
		full = path.Join(normalizeVirtualPath(parentPath), name)
	}

	return src.CreateDirectory(ctx, full)
}

func (m *Manager) GetContent(ctx context.Context, kind FileSourceKind, itemPath string) (string, error) {
	if kind == SourceLocal && IsArchivePath(itemPath) && strings.Contains(itemPath, ArchiveSeparator) {
		archiveFile, innerPath := SplitArchivePath(itemPath)
		var buf bytes.Buffer
		err := ExtractArchiveFile(archiveFile, innerPath, &buf)
		if err != nil {
			return "", err
		}
		return buf.String(), nil
	}

	src, err := m.GetSource(kind)
	if err != nil {
		return "", err
	}
	return src.GetContent(ctx, itemPath)
}

func (m *Manager) GetPreview(ctx context.Context, kind FileSourceKind, itemPath string) (*FilePreview, error) {
	if kind == SourceLocal {
		if IsArchivePath(itemPath) && strings.Contains(itemPath, ArchiveSeparator) {
			archiveFile, innerPath := SplitArchivePath(itemPath)
			var buf bytes.Buffer
			err := ExtractArchiveFile(archiveFile, innerPath, &buf)
			if err != nil {
				return nil, err
			}
			name := filepath.Base(innerPath)
			ext := strings.ToLower(filepath.Ext(name))
			size := int64(buf.Len())

			if mimeType, isImg := imageExtensions[ext]; isImg {
				return &FilePreview{
					Type:     "image",
					Name:     name,
					Size:     size,
					MimeType: mimeType,
					Content:  base64.StdEncoding.EncodeToString(buf.Bytes()),
					Info:     fmt.Sprintf("%s (%s)", mimeType, FormatSizeDisplay(size, false)),
				}, nil
			}

			return &FilePreview{
				Type:     "text",
				Name:     name,
				Size:     size,
				MimeType: "text/plain",
				Content:  buf.String(),
				Info:     fmt.Sprintf("Arşiv Dosyası (%s)", FormatSizeDisplay(size, false)),
			}, nil
		}
		return GenerateLocalFilePreview(ctx, itemPath)
	}

	if kind == SourceGDrive {
		return m.gdriveSource.GeneratePreview(ctx, itemPath)
	}

	return nil, fmt.Errorf("desteklenmeyen kaynak: %s", kind)
}

func (m *Manager) SaveContent(ctx context.Context, kind FileSourceKind, itemPath string, content string) error {
	src, err := m.GetSource(kind)
	if err != nil {
		return err
	}
	return src.SaveContent(ctx, itemPath, content)
}

func (m *Manager) OpenFile(ctx context.Context, kind FileSourceKind, itemPath string) error {
	src, err := m.GetSource(kind)
	if err != nil {
		return err
	}
	return src.OpenDefault(ctx, itemPath)
}
