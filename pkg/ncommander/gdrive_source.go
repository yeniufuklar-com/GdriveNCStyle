package ncommander

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"path"
	"strings"
	"sync"
	"time"

	"google.golang.org/api/drive/v3"
)

const FolderMimeType = "application/vnd.google-apps.folder"

// GDriveFileSource implements FileSource for Google Drive using official Drive API
type GDriveFileSource struct {
	srv           *drive.Service
	folderIDCache map[string]string
	cacheMu       sync.RWMutex
}

func NewGDriveFileSource(srv *drive.Service) *GDriveFileSource {
	return &GDriveFileSource{
		srv:           srv,
		folderIDCache: make(map[string]string),
	}
}

func (s *GDriveFileSource) Kind() FileSourceKind {
	return SourceGDrive
}

func (s *GDriveFileSource) SetService(srv *drive.Service) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	s.srv = srv
	s.folderIDCache = make(map[string]string)
}

func normalizeVirtualPath(p string) string {
	cleaned := strings.ReplaceAll(p, "\\", "/")
	cleaned = path.Clean(cleaned)
	if cleaned == "." || cleaned == "" {
		return "/"
	}
	if !strings.HasPrefix(cleaned, "/") {
		cleaned = "/" + cleaned
	}
	return cleaned
}

func (s *GDriveFileSource) ResolveFolderID(ctx context.Context, virtualPath string) (string, error) {
	norm := normalizeVirtualPath(virtualPath)
	if norm == "/" {
		return "root", nil
	}

	s.cacheMu.RLock()
	if id, ok := s.folderIDCache[norm]; ok {
		s.cacheMu.RUnlock()
		return id, nil
	}
	s.cacheMu.RUnlock()

	segments := strings.Split(strings.TrimPrefix(norm, "/"), "/")
	parentID := "root"
	currentPath := ""

	for _, seg := range segments {
		if seg == "" {
			continue
		}
		currentPath = currentPath + "/" + seg

		s.cacheMu.RLock()
		cachedID, exists := s.folderIDCache[currentPath]
		s.cacheMu.RUnlock()

		if exists {
			parentID = cachedID
			continue
		}

		q := fmt.Sprintf("'%s' in parents and name = '%s' and mimeType = '%s' and trashed = false",
			parentID, strings.ReplaceAll(seg, "'", "\\'"), FolderMimeType)

		res, err := s.srv.Files.List().Context(ctx).Q(q).Fields("files(id, name)").PageSize(1).Do()
		if err != nil {
			return "", fmt.Errorf("Drive klasörü aranırken hata (%s): %w", seg, err)
		}
		if len(res.Files) == 0 {
			return "", fmt.Errorf("Drive klasörü bulunamadı: %s", currentPath)
		}

		parentID = res.Files[0].Id
		s.cacheMu.Lock()
		s.folderIDCache[currentPath] = parentID
		s.cacheMu.Unlock()
	}

	return parentID, nil
}

func getVirtualDisplayName(name string, mimeType string) string {
	if !strings.HasPrefix(mimeType, "application/vnd.google-apps.") {
		return name
	}
	switch mimeType {
	case "application/vnd.google-apps.document":
		if !strings.HasSuffix(strings.ToLower(name), ".docx") {
			return name + ".docx"
		}
	case "application/vnd.google-apps.spreadsheet":
		if !strings.HasSuffix(strings.ToLower(name), ".xlsx") {
			return name + ".xlsx"
		}
	case "application/vnd.google-apps.presentation":
		if !strings.HasSuffix(strings.ToLower(name), ".pptx") {
			return name + ".pptx"
		}
	case "application/vnd.google-apps.drawing":
		if !strings.HasSuffix(strings.ToLower(name), ".png") {
			return name + ".png"
		}
	}
	return name
}

func (s *GDriveFileSource) List(ctx context.Context, virtualPath string) ([]FileEntry, error) {
	if s.srv == nil {
		return nil, fmt.Errorf("Google Drive servisi bağlı değil")
	}

	folderID, err := s.ResolveFolderID(ctx, virtualPath)
	if err != nil {
		return nil, err
	}

	var entries []FileEntry
	normPath := normalizeVirtualPath(virtualPath)

	req := s.srv.Files.List().Context(ctx).
		Q(fmt.Sprintf("'%s' in parents and trashed = false", folderID)).
		Fields("nextPageToken, files(id, name, mimeType, size, modifiedTime)").
		PageSize(1000)

	for {
		res, err := req.Do()
		if err != nil {
			return nil, fmt.Errorf("Drive listeleme hatası: %w", err)
		}

		for _, f := range res.Files {
			isDir := f.MimeType == FolderMimeType
			displayName := getVirtualDisplayName(f.Name, f.MimeType)
			fullPath := path.Join(normPath, displayName)

			var modTime *time.Time
			var modTimeStr string
			if f.ModifiedTime != "" {
				if t, parseErr := time.Parse(time.RFC3339, f.ModifiedTime); parseErr == nil {
					utc := t.UTC()
					modTime = &utc
					modTimeStr = t.Local().Format("02.01.2006 15:04")
				}
			}

			ext := path.Ext(displayName)
			entries = append(entries, FileEntry{
				Name:        displayName,
				FullPath:    fullPath,
				IsDir:       isDir,
				Size:        f.Size,
				SizeDisplay: FormatSizeDisplay(f.Size, isDir),
				TypeLabel:   ComputeTypeLabel(displayName, isDir),
				ModifiedUtc: modTime,
				ModTimeStr:  modTimeStr,
				Extension:   ext,
				DriveID:     f.Id,
				MimeType:    f.MimeType,
			})
		}

		if res.NextPageToken == "" {
			break
		}
		req.PageToken(res.NextPageToken)
	}

	return entries, nil
}

func (s *GDriveFileSource) resolveFileID(ctx context.Context, remotePath string) (string, *drive.File, error) {
	norm := normalizeVirtualPath(remotePath)
	parentPath := path.Dir(norm)
	baseName := path.Base(norm)

	parentID, err := s.ResolveFolderID(ctx, parentPath)
	if err != nil {
		return "", nil, err
	}

	q := fmt.Sprintf("'%s' in parents and trashed = false", parentID)
	res, err := s.srv.Files.List().Context(ctx).Q(q).Fields("files(id, name, mimeType, size, modifiedTime, md5Checksum)").PageSize(1000).Do()
	if err != nil {
		return "", nil, err
	}

	for _, f := range res.Files {
		disp := getVirtualDisplayName(f.Name, f.MimeType)
		if strings.EqualFold(disp, baseName) || strings.EqualFold(f.Name, baseName) {
			return f.Id, f, nil
		}
	}

	return "", nil, fmt.Errorf("Drive üzerinde dosya bulunamadı: %s", baseName)
}

func (s *GDriveFileSource) Download(ctx context.Context, remotePath string, target io.Writer, progress func(transferred int64, total int64)) error {
	if s.srv == nil {
		return fmt.Errorf("Google Drive servisi bağlı değil")
	}

	fileID, meta, err := s.resolveFileID(ctx, remotePath)
	if err != nil {
		return err
	}

	var totalBytes = meta.Size
	var respBody io.ReadCloser

	if strings.HasPrefix(meta.MimeType, "application/vnd.google-apps.") && meta.MimeType != FolderMimeType {
		exportMime := "application/pdf"
		switch meta.MimeType {
		case "application/vnd.google-apps.document":
			exportMime = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
		case "application/vnd.google-apps.spreadsheet":
			exportMime = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
		case "application/vnd.google-apps.presentation":
			exportMime = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
		case "application/vnd.google-apps.drawing":
			exportMime = "image/png"
		}

		res, err := s.srv.Files.Export(fileID, exportMime).Context(ctx).Download()
		if err != nil {
			return fmt.Errorf("Google Doküman dışa aktarma hatası: %w", err)
		}
		respBody = res.Body
	} else {
		res, err := s.srv.Files.Get(fileID).Context(ctx).Download()
		if err != nil {
			return fmt.Errorf("Drive indirme hatası: %w", err)
		}
		respBody = res.Body
	}
	defer respBody.Close()

	buf := make([]byte, 128*1024)
	var transferred int64

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		n, rErr := respBody.Read(buf)
		if n > 0 {
			wN, wErr := target.Write(buf[:n])
			if wErr != nil {
				return wErr
			}
			transferred += int64(wN)
			if progress != nil {
				progress(transferred, totalBytes)
			}
		}
		if rErr != nil {
			if rErr == io.EOF {
				break
			}
			return rErr
		}
	}

	return nil
}

type countingReader struct {
	reader      io.Reader
	transferred int64
	total       int64
	onProgress  func(transferred int64, total int64)
}

func (cr *countingReader) Read(p []byte) (int, error) {
	n, err := cr.reader.Read(p)
	if n > 0 {
		cr.transferred += int64(n)
		if cr.onProgress != nil {
			cr.onProgress(cr.transferred, cr.total)
		}
	}
	return n, err
}

func (s *GDriveFileSource) Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(transferred int64, total int64)) error {
	if s.srv == nil {
		return fmt.Errorf("Google Drive servisi bağlı değil")
	}

	norm := normalizeVirtualPath(remotePath)
	parentPath := path.Dir(norm)
	baseName := path.Base(norm)

	parentID, err := s.ResolveFolderID(ctx, parentPath)
	if err != nil {
		return err
	}

	existingID, _, _ := s.resolveFileID(ctx, remotePath)
	cr := &countingReader{
		reader:     source,
		total:      totalBytes,
		onProgress: progress,
	}

	var modTimeStr string
	if modTime != nil {
		modTimeStr = modTime.Format(time.RFC3339)
	}

	if existingID != "" {
		driveFile := &drive.File{
			Name: baseName,
		}
		if modTimeStr != "" {
			driveFile.ModifiedTime = modTimeStr
		}
		_, err = s.srv.Files.Update(existingID, driveFile).Context(ctx).Media(cr).Do()
	} else {
		driveFile := &drive.File{
			Name:    baseName,
			Parents: []string{parentID},
		}
		if modTimeStr != "" {
			driveFile.ModifiedTime = modTimeStr
		}
		_, err = s.srv.Files.Create(driveFile).Context(ctx).Media(cr).Do()
	}

	return err
}

func (s *GDriveFileSource) Delete(ctx context.Context, virtualPath string) error {
	if s.srv == nil {
		return fmt.Errorf("Google Drive servisi bağlı değil")
	}

	fileID, _, err := s.resolveFileID(ctx, virtualPath)
	if err != nil {
		return err
	}

	err = s.srv.Files.Delete(fileID).Context(ctx).Do()
	if err == nil {
		s.cacheMu.Lock()
		delete(s.folderIDCache, normalizeVirtualPath(virtualPath))
		s.cacheMu.Unlock()
	}
	return err
}

func (s *GDriveFileSource) CreateDirectory(ctx context.Context, virtualPath string) error {
	if s.srv == nil {
		return fmt.Errorf("Google Drive servisi bağlı değil")
	}

	norm := normalizeVirtualPath(virtualPath)
	parentPath := path.Dir(norm)
	dirName := path.Base(norm)

	parentID, err := s.ResolveFolderID(ctx, parentPath)
	if err != nil {
		return err
	}

	folderFile := &drive.File{
		Name:     dirName,
		MimeType: FolderMimeType,
		Parents:  []string{parentID},
	}

	created, err := s.srv.Files.Create(folderFile).Context(ctx).Fields("id").Do()
	if err != nil {
		return err
	}

	s.cacheMu.Lock()
	s.folderIDCache[norm] = created.Id
	s.cacheMu.Unlock()

	return nil
}

func (s *GDriveFileSource) Exists(ctx context.Context, virtualPath string) (bool, error) {
	if s.srv == nil {
		return false, fmt.Errorf("Google Drive servisi bağlı değil")
	}
	_, _, err := s.resolveFileID(ctx, virtualPath)
	if err == nil {
		return true, nil
	}
	return false, nil
}

func (s *GDriveFileSource) Stat(ctx context.Context, virtualPath string) (*FileEntry, error) {
	if s.srv == nil {
		return nil, fmt.Errorf("Google Drive servisi bağlı değil")
	}
	fileID, f, err := s.resolveFileID(ctx, virtualPath)
	if err != nil {
		return nil, err
	}
	var modTime *time.Time
	if f.ModifiedTime != "" {
		if t, parseErr := time.Parse(time.RFC3339, f.ModifiedTime); parseErr == nil {
			modTime = &t
		}
	}
	disp := getVirtualDisplayName(f.Name, f.MimeType)
	return &FileEntry{
		DriveID:     fileID,
		Name:        disp,
		FullPath:    virtualPath,
		Size:        f.Size,
		IsDir:       f.MimeType == FolderMimeType,
		ModifiedUtc: modTime,
		Extension:   strings.TrimPrefix(path.Ext(disp), "."),
	}, nil
}

func (s *GDriveFileSource) Rename(ctx context.Context, virtualPath string, newName string) error {
	if s.srv == nil {
		return fmt.Errorf("Google Drive servisi bağlı değil")
	}
	fileID, _, err := s.resolveFileID(ctx, virtualPath)
	if err != nil {
		return err
	}
	updateFile := &drive.File{
		Name: newName,
	}
	_, err = s.srv.Files.Update(fileID, updateFile).Context(ctx).Do()
	if err == nil {
		s.cacheMu.Lock()
		delete(s.folderIDCache, normalizeVirtualPath(virtualPath))
		s.cacheMu.Unlock()
	}
	return err
}

func (s *GDriveFileSource) GetContent(ctx context.Context, virtualPath string) (string, error) {
	var buf strings.Builder
	err := s.Download(ctx, virtualPath, &buf, nil)
	if err != nil {
		return "", err
	}
	return buf.String(), nil
}

func (s *GDriveFileSource) SaveContent(ctx context.Context, virtualPath string, content string) error {
	reader := strings.NewReader(content)
	now := time.Now().UTC()
	return s.Upload(ctx, reader, virtualPath, int64(len(content)), &now, nil)
}

func (s *GDriveFileSource) OpenDefault(ctx context.Context, virtualPath string) error {
	fileID, _, err := s.resolveFileID(ctx, virtualPath)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("https://drive.google.com/file/d/%s/view", fileID)
	cmd := exec.Command("cmd", "/c", "start", "", url)
	return cmd.Start()
}
