package ncommander

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"path"
	"runtime"
	"strings"
	"sync"
	"time"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
)

const FolderMimeType = "application/vnd.google-apps.folder"

// GDriveFileSource implements FileSource for Google Drive using official Drive API
type folderCacheEntry struct {
	id        string
	expiresAt time.Time
}

type GDriveFileSource struct {
	srv           *drive.Service
	accountID     string
	email         string
	folderIDCache map[string]folderCacheEntry
	cacheMu       sync.RWMutex
}

func NewGDriveFileSource(srv *drive.Service) *GDriveFileSource {
	return &GDriveFileSource{
		srv:           srv,
		folderIDCache: make(map[string]folderCacheEntry),
	}
}

func NewGDriveFileSourceWithAccount(srv *drive.Service, accountID, email string) *GDriveFileSource {
	return &GDriveFileSource{
		srv:           srv,
		accountID:     accountID,
		email:         email,
		folderIDCache: make(map[string]folderCacheEntry),
	}
}

func (s *GDriveFileSource) AccountID() string {
	s.cacheMu.RLock()
	defer s.cacheMu.RUnlock()
	return s.accountID
}

func (s *GDriveFileSource) Email() string {
	s.cacheMu.RLock()
	defer s.cacheMu.RUnlock()
	return s.email
}

func (s *GDriveFileSource) SetAccountInfo(accountID, email string) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	s.accountID = accountID
	s.email = email
}

func (s *GDriveFileSource) Service() *drive.Service {
	s.cacheMu.RLock()
	defer s.cacheMu.RUnlock()
	return s.srv
}

func (s *GDriveFileSource) Kind() FileSourceKind {
	return SourceGDrive
}

func (s *GDriveFileSource) SetService(srv *drive.Service) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	s.srv = srv
	s.folderIDCache = make(map[string]folderCacheEntry)
}

func (s *GDriveFileSource) SetFolderCache(virtualPath string, id string, ttl time.Duration) {
	if id == "" {
		return
	}
	norm := normalizeVirtualPath(virtualPath)
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	s.folderIDCache[norm] = folderCacheEntry{
		id:        id,
		expiresAt: time.Now().Add(ttl),
	}
}

func (s *GDriveFileSource) GetFolderCache(virtualPath string) (string, bool) {
	norm := normalizeVirtualPath(virtualPath)
	s.cacheMu.RLock()
	entry, exists := s.folderIDCache[norm]
	s.cacheMu.RUnlock()
	if !exists {
		return "", false
	}
	if time.Now().After(entry.expiresAt) {
		s.cacheMu.Lock()
		delete(s.folderIDCache, norm)
		s.cacheMu.Unlock()
		return "", false
	}
	return entry.id, true
}

func (s *GDriveFileSource) InvalidateFolderCache(virtualPath string) {
	norm := normalizeVirtualPath(virtualPath)
	prefix := norm
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	delete(s.folderIDCache, norm)
	for k := range s.folderIDCache {
		if strings.HasPrefix(k, prefix) {
			delete(s.folderIDCache, k)
		}
	}
}

func (s *GDriveFileSource) ClearFolderCache() {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	s.folderIDCache = make(map[string]folderCacheEntry)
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
	if virtualPath == "root" || virtualPath == "/" || virtualPath == "" || virtualPath == "." || virtualPath == ".." {
		return "root", nil
	}
	if strings.HasPrefix(virtualPath, "id:") {
		id := strings.TrimPrefix(virtualPath, "id:")
		if id == "" || id == "." || id == "root" {
			return "root", nil
		}
		return id, nil
	}

	norm := normalizeVirtualPath(virtualPath)
	if norm == "/" || norm == "." || norm == "" {
		return "root", nil
	}

	// 1. Direct cache check
	if id, ok := s.GetFolderCache(norm); ok && id != "" {
		return id, nil
	}

	segments := strings.Split(strings.TrimPrefix(norm, "/"), "/")
	parentID := "root"
	currentPath := ""

	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		currentPath = currentPath + "/" + seg

		if cachedID, exists := s.GetFolderCache(currentPath); exists && cachedID != "" {
			parentID = cachedID
			continue
		}

		if parentID == "" || parentID == "." {
			parentID = "root"
		}

		q := fmt.Sprintf("'%s' in parents and name = '%s' and mimeType = '%s' and trashed = false",
			parentID, strings.ReplaceAll(seg, "'", "\\'"), FolderMimeType)

		res, err := s.srv.Files.List().Context(ctx).Q(q).Fields("files(id, name)").SupportsAllDrives(true).IncludeItemsFromAllDrives(true).PageSize(1).Do()
		if err != nil {
			return "", fmt.Errorf("Drive klasörü aranırken hata (%s): %w", seg, err)
		}
		if len(res.Files) == 0 {
			// If not found, invalidate cache for this subpath
			s.InvalidateFolderCache(currentPath)
			return "", fmt.Errorf("Drive klasörü bulunamadı: %s", currentPath)
		}

		parentID = res.Files[0].Id
		s.SetFolderCache(currentPath, parentID, 10*time.Minute)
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
	if folderID == "" || folderID == "." {
		folderID = "root"
	}

	var entries []FileEntry
	normPath := normalizeVirtualPath(virtualPath)

	req := s.srv.Files.List().Context(ctx).
		Q(fmt.Sprintf("'%s' in parents and trashed = false", folderID)).
		Fields("nextPageToken, files(id, name, mimeType, size, modifiedTime, md5Checksum)").
		SupportsAllDrives(true).
		IncludeItemsFromAllDrives(true).
		PageSize(1000)

	for {
		res, err := req.Do()
		if err != nil {
			return nil, fmt.Errorf("Drive listeleme hatası: %w", err)
		}

		for _, f := range res.Files {
			if f.Name == "" || f.Name == "." || f.Name == ".." {
				continue
			}
			isDir := f.MimeType == FolderMimeType
			displayName := getVirtualDisplayName(f.Name, f.MimeType)
			fullPath := path.Join(normPath, displayName)

			if isDir && f.Id != "" {
				s.SetFolderCache(fullPath, f.Id, 10*time.Minute)
			}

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
				Md5Checksum: f.Md5Checksum,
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
	if strings.HasPrefix(remotePath, "id:") {
		rawID := strings.TrimPrefix(remotePath, "id:")
		f, err := s.srv.Files.Get(rawID).Context(ctx).Fields("id, name, mimeType, size, modifiedTime, md5Checksum").SupportsAllDrives(true).Do()
		if err != nil {
			return "", nil, err
		}
		return f.Id, f, nil
	}

	norm := normalizeVirtualPath(remotePath)
	parentPath := path.Dir(norm)
	baseName := path.Base(norm)

	parentID, err := s.ResolveFolderID(ctx, parentPath)
	if err != nil {
		return "", nil, err
	}
	if parentID == "" || parentID == "." {
		parentID = "root"
	}

	q := fmt.Sprintf("'%s' in parents and trashed = false", parentID)
	res, err := s.srv.Files.List().Context(ctx).Q(q).Fields("files(id, name, mimeType, size, modifiedTime, md5Checksum)").SupportsAllDrives(true).IncludeItemsFromAllDrives(true).PageSize(1000).Do()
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

	var mediaOptions []googleapi.MediaOption
	// 8MB chunk size for large files to enable Google Drive Resumable Upload
	if totalBytes > 8*1024*1024 {
		mediaOptions = append(mediaOptions, googleapi.ChunkSize(8*1024*1024))
	}

	if existingID != "" {
		driveFile := &drive.File{
			Name: baseName,
		}
		if modTimeStr != "" {
			driveFile.ModifiedTime = modTimeStr
		}
		_, err = s.srv.Files.Update(existingID, driveFile).Context(ctx).SupportsAllDrives(true).Media(cr, mediaOptions...).Do()
	} else {
		driveFile := &drive.File{
			Name:    baseName,
			Parents: []string{parentID},
		}
		if modTimeStr != "" {
			driveFile.ModifiedTime = modTimeStr
		}
		_, err = s.srv.Files.Create(driveFile).Context(ctx).SupportsAllDrives(true).Media(cr, mediaOptions...).Do()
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

	err = s.srv.Files.Delete(fileID).Context(ctx).SupportsAllDrives(true).Do()
	if err == nil {
		s.InvalidateFolderCache(virtualPath)
	}
	return err
}

func (s *GDriveFileSource) CreateDirectory(ctx context.Context, virtualPath string) error {
	if s.srv == nil {
		return fmt.Errorf("Google Drive servisi bağlı değil")
	}

	norm := normalizeVirtualPath(virtualPath)
	if norm == "/" {
		return nil
	}

	// 1. In-memory cache check: if already known, don't recreate!
	if cachedID, exists := s.GetFolderCache(norm); exists && cachedID != "" {
		return nil
	}

	parentPath := path.Dir(norm)
	dirName := path.Base(norm)

	parentID, err := s.ResolveFolderID(ctx, parentPath)
	if err != nil {
		return err
	}

	// 2. Remote check: Verify if folder with same name already exists under parent
	safeDirName := strings.ReplaceAll(dirName, "'", "\\'")
	q := fmt.Sprintf("'%s' in parents and name = '%s' and mimeType = '%s' and trashed = false", parentID, safeDirName, FolderMimeType)
	chkRes, chkErr := s.srv.Files.List().Context(ctx).Q(q).Fields("files(id, name)").SupportsAllDrives(true).IncludeItemsFromAllDrives(true).PageSize(1).Do()
	if chkErr == nil && len(chkRes.Files) > 0 {
		// Existing directory found! Reuse it and update cache.
		s.SetFolderCache(norm, chkRes.Files[0].Id, 10*time.Minute)
		return nil
	}

	// 3. Create new directory only if it doesn't exist
	folderFile := &drive.File{
		Name:     dirName,
		MimeType: FolderMimeType,
		Parents:  []string{parentID},
	}

	created, err := s.srv.Files.Create(folderFile).Context(ctx).Fields("id").SupportsAllDrives(true).Do()
	if err != nil {
		return err
	}

	s.SetFolderCache(norm, created.Id, 10*time.Minute)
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
	if virtualPath == "root" || virtualPath == "/" || virtualPath == "" || virtualPath == "." || virtualPath == ".." {
		return &FileEntry{
			DriveID:     "root",
			Name:        "Google Drive",
			FullPath:    "/",
			IsDir:       true,
			TypeLabel:   "Google Drive Klasörü",
			SizeDisplay: "-",
		}, nil
	}
	fileID, f, err := s.resolveFileID(ctx, virtualPath)
	if err != nil {
		folderID, fErr := s.ResolveFolderID(ctx, virtualPath)
		if fErr == nil && folderID != "" {
			return &FileEntry{
				DriveID:     folderID,
				Name:        path.Base(virtualPath),
				FullPath:    virtualPath,
				IsDir:       true,
				TypeLabel:   "Google Drive Klasörü",
				SizeDisplay: "-",
			}, nil
		}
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
		Md5Checksum: f.Md5Checksum,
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
		s.InvalidateFolderCache(virtualPath)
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
	switch runtime.GOOS {
	case "windows":
		return exec.Command("cmd", "/c", "start", "", url).Start()
	case "darwin":
		return exec.Command("open", url).Start()
	default:
		return exec.Command("xdg-open", url).Start()
	}
}

// ServerSideCopy duplicates a file entirely on Google Drive cloud servers without downloading or uploading bytes.
func (s *GDriveFileSource) ServerSideCopy(ctx context.Context, sourceVirtualPath string, targetVirtualDir string, targetName string) (*drive.File, error) {
	if s.srv == nil {
		return nil, fmt.Errorf("Google Drive servisi bağlı değil")
	}

	fileID, meta, err := s.resolveFileID(ctx, sourceVirtualPath)
	if err != nil {
		return nil, err
	}

	targetParentID, err := s.ResolveFolderID(ctx, targetVirtualDir)
	if err != nil {
		return nil, err
	}

	if targetName == "" {
		targetName = meta.Name
	}

	copiedFile := &drive.File{
		Name:    targetName,
		Parents: []string{targetParentID},
	}

	return s.srv.Files.Copy(fileID, copiedFile).Context(ctx).Fields("id, name, size, mimeType, modifiedTime").Do()
}

// ServerSideMove moves a file on Google Drive cloud servers by updating its parent folders without byte transfer.
func (s *GDriveFileSource) ServerSideMove(ctx context.Context, sourceVirtualPath string, targetVirtualDir string, targetName string) (*drive.File, error) {
	if s.srv == nil {
		return nil, fmt.Errorf("Google Drive servisi bağlı değil")
	}

	normSource := normalizeVirtualPath(sourceVirtualPath)
	sourceParentPath := path.Dir(normSource)
	sourceParentID, err := s.ResolveFolderID(ctx, sourceParentPath)
	if err != nil {
		return nil, err
	}

	fileID, meta, err := s.resolveFileID(ctx, sourceVirtualPath)
	if err != nil {
		return nil, err
	}

	targetParentID, err := s.ResolveFolderID(ctx, targetVirtualDir)
	if err != nil {
		return nil, err
	}

	var updateCall *drive.FilesUpdateCall
	if targetName != "" && targetName != meta.Name {
		updateCall = s.srv.Files.Update(fileID, &drive.File{Name: targetName}).Context(ctx)
	} else {
		updateCall = s.srv.Files.Update(fileID, nil).Context(ctx)
	}

	res, err := updateCall.AddParents(targetParentID).RemoveParents(sourceParentID).Fields("id, name, size, mimeType, modifiedTime").Do()
	if err == nil {
		s.InvalidateFolderCache(sourceVirtualPath)
		s.InvalidateFolderCache(targetVirtualDir)
	}
	return res, err
}

// CrossAccountServerSideCopy copies a file from this source account to targetGDrive account via temporary server-side sharing (0 KB Internet).
func (s *GDriveFileSource) CrossAccountServerSideCopy(
	ctx context.Context,
	targetGDrive *GDriveFileSource,
	sourceVirtualPath string,
	targetVirtualDir string,
	targetName string,
) (*drive.File, error) {
	if s.srv == nil || targetGDrive == nil || targetGDrive.srv == nil {
		return nil, fmt.Errorf("Google Drive servisleri bağlı değil")
	}

	targetEmail := targetGDrive.Email()
	if targetEmail == "" {
		about, err := targetGDrive.srv.About.Get().Fields("user(emailAddress)").Context(ctx).Do()
		if err == nil && about.User != nil {
			targetEmail = about.User.EmailAddress
			targetGDrive.SetAccountInfo(targetGDrive.AccountID(), targetEmail)
		}
	}
	if targetEmail == "" {
		return nil, fmt.Errorf("hedef Google hesabı e-postası tespit edilemedi")
	}

	fileID, meta, err := s.resolveFileID(ctx, sourceVirtualPath)
	if err != nil {
		return nil, err
	}

	targetParentID, err := targetGDrive.ResolveFolderID(ctx, targetVirtualDir)
	if err != nil {
		return nil, err
	}

	if targetName == "" {
		targetName = meta.Name
	}

	// 1. Grant temporary read permission to target account (silently without sending notification emails)
	permReq := &drive.Permission{
		Role:         "reader",
		Type:         "user",
		EmailAddress: targetEmail,
	}
	perm, err := s.srv.Permissions.Create(fileID, permReq).Context(ctx).SupportsAllDrives(true).SendNotificationEmail(false).Do()
	if err != nil {
		return nil, fmt.Errorf("kaynak dosyaya geçici paylaşım izni verilemedi: %w", err)
	}

	// Ensure temporary permission is cleaned up
	defer func() {
		if perm != nil && perm.Id != "" {
			_ = s.srv.Permissions.Delete(fileID, perm.Id).Context(context.Background()).SupportsAllDrives(true).Do()
		}
	}()

	// 2. Target account makes a server-side copy into its own parent folder
	copiedFile := &drive.File{
		Name:    targetName,
		Parents: []string{targetParentID},
	}

	copiedRes, copiedErr := targetGDrive.srv.Files.Copy(fileID, copiedFile).Context(ctx).SupportsAllDrives(true).Fields("id, name, size, mimeType, modifiedTime, md5Checksum").Do()
	if copiedErr == nil {
		targetGDrive.InvalidateFolderCache(targetVirtualDir)
	}
	return copiedRes, copiedErr
}

// CrossAccountServerSideMove copies file across accounts via cloud sharing, and upon success, removes or trashes the source file.
func (s *GDriveFileSource) CrossAccountServerSideMove(
	ctx context.Context,
	targetGDrive *GDriveFileSource,
	sourceVirtualPath string,
	targetVirtualDir string,
	targetName string,
	useTrash bool,
) (*drive.File, error) {
	copied, err := s.CrossAccountServerSideCopy(ctx, targetGDrive, sourceVirtualPath, targetVirtualDir, targetName)
	if err != nil {
		return nil, err
	}

	// Clean up source file
	fileID, _, resolveErr := s.resolveFileID(ctx, sourceVirtualPath)
	if resolveErr == nil && fileID != "" {
		if useTrash {
			_, _ = s.srv.Files.Update(fileID, &drive.File{Trashed: true}).Context(ctx).SupportsAllDrives(true).Do()
		} else {
			_ = s.srv.Files.Delete(fileID).Context(ctx).SupportsAllDrives(true).Do()
		}
		s.InvalidateFolderCache(sourceVirtualPath)
	}

	return copied, nil
}


