package ncommander

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"gdrive_mirror_wails/pkg/dropbox"
)

// DropboxFileSource exposes one Dropbox account as an NCommander FileSource.
type DropboxFileSource struct {
	accountID string
	email     string
	mode      dropbox.AccessMode
	client    *dropbox.Client
}

// NewDropboxFileSource creates a Dropbox account source.
func NewDropboxFileSource(accountID, email string, mode dropbox.AccessMode, client *dropbox.Client) *DropboxFileSource {
	return &DropboxFileSource{
		accountID: strings.TrimSpace(accountID),
		email:     strings.TrimSpace(email),
		mode:      mode,
		client:    client,
	}
}

func (s *DropboxFileSource) Kind() FileSourceKind { return SourceDropbox }
func (s *DropboxFileSource) AccountID() string    { return s.accountID }
func (s *DropboxFileSource) Email() string        { return s.email }
func (s *DropboxFileSource) AccessMode() dropbox.AccessMode {
	return s.mode
}

func dropboxModTime(raw string) (*time.Time, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, ""
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, ""
	}
	utc := t.UTC()
	return &utc, t.Local().Format("02.01.2006 15:04")
}

func dropboxEntryToFileEntry(entry dropbox.Metadata, parentDisplay string) FileEntry {
	isDir := strings.EqualFold(entry.Tag, "folder")
	name := entry.Name
	fullPath := ""
	if strings.TrimSpace(entry.PathDisplay) != "" {
		fullPath = dropbox.DisplayPath(entry.PathDisplay)
	} else {
		fullPath = path.Join(parentDisplay, name)
		if fullPath == "" {
			fullPath = "/"
		}
	}
	if name == "" {
		name = path.Base(fullPath)
	}
	// client_modified is the file's own date; server_modified is the upload
	// time and would make every uploaded file look changed.
	modTime, modTimeStr := dropboxModTime(entry.ClientModified)
	if modTime == nil {
		modTime, modTimeStr = dropboxModTime(entry.ServerModified)
	}
	var size int64
	var contentHash string
	if !isDir {
		size = entry.Size
		contentHash = entry.ContentHash
	}
	return FileEntry{
		Name:        name,
		FullPath:    fullPath,
		IsDir:       isDir,
		Size:        size,
		SizeDisplay: FormatSizeDisplay(size, isDir),
		TypeLabel:   ComputeTypeLabel(name, isDir),
		ModifiedUtc: modTime,
		ModTimeStr:  modTimeStr,
		Extension:   path.Ext(name),
		ContentHash: contentHash,
	}
}

func (s *DropboxFileSource) List(ctx context.Context, dirPath string) ([]FileEntry, error) {
	if s.client == nil {
		return nil, fmt.Errorf("Dropbox istemcisi bağlı değil")
	}
	parentDisplay := dropbox.DisplayPath(dirPath)
	entries, err := s.client.ListFolder(ctx, dirPath)
	if err != nil {
		if errors.Is(err, dropbox.ErrNotFound) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	result := make([]FileEntry, 0, len(entries))
	for _, entry := range entries {
		if strings.EqualFold(entry.Tag, "deleted") {
			continue
		}
		if entry.Name == "" || entry.Name == "." || entry.Name == ".." {
			continue
		}
		result = append(result, dropboxEntryToFileEntry(entry, parentDisplay))
	}
	return result, nil
}

func (s *DropboxFileSource) Download(ctx context.Context, remotePath string, target io.Writer, progress func(int64, int64)) error {
	if s.client == nil {
		return fmt.Errorf("Dropbox istemcisi bağlı değil")
	}
	apiPath := dropbox.NormalizePath(remotePath)
	if apiPath == "" {
		return fmt.Errorf("Dropbox kök dizini indirilemez")
	}
	entry, err := s.Stat(ctx, remotePath)
	if err != nil {
		return err
	}
	if entry.IsDir {
		return fmt.Errorf("klasörler doğrudan indirilemez: %s", remotePath)
	}
	body, contentLength, err := s.client.Download(ctx, apiPath)
	if err != nil {
		return err
	}
	defer body.Close()
	total := entry.Size
	if contentLength > 0 {
		total = contentLength
	}
	bufPtr := localIOBufPool.Get().(*[]byte)
	defer localIOBufPool.Put(bufPtr)
	buf := *bufPtr
	var transferred int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := body.Read(buf)
		if n > 0 {
			written, writeErr := target.Write(buf[:n])
			if writeErr != nil {
				return writeErr
			}
			if written < n {
				return io.ErrShortWrite
			}
			transferred += int64(written)
			if progress != nil {
				progress(transferred, total)
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}

func (s *DropboxFileSource) Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(int64, int64)) error {
	if s.client == nil {
		return fmt.Errorf("Dropbox istemcisi bağlı değil")
	}
	if err := s.client.Upload(ctx, remotePath, source, totalBytes, modTime, progress); err != nil {
		if errors.Is(err, dropbox.ErrNotFound) {
			return fmt.Errorf("%w: %w", ErrTargetFolderMissing, err)
		}
		return err
	}
	return nil
}

func (s *DropboxFileSource) Delete(ctx context.Context, itemPath string) error {
	if s.client == nil {
		return fmt.Errorf("Dropbox istemcisi bağlı değil")
	}
	if dropbox.IsRoot(itemPath) {
		return fmt.Errorf("Dropbox kök dizini silinemez")
	}
	if err := s.client.Delete(ctx, itemPath); err != nil {
		if errors.Is(err, dropbox.ErrNotFound) {
			return os.ErrNotExist
		}
		return err
	}
	return nil
}

func (s *DropboxFileSource) CreateDirectory(ctx context.Context, dirPath string) error {
	_, err := s.CreateDirectoryTracked(ctx, dirPath)
	return err
}

// CreateDirectoryTracked implements DirCreationTracker. Dropbox has no atomic
// recursive create, so missing path components are created one at a time.
func (s *DropboxFileSource) CreateDirectoryTracked(ctx context.Context, dirPath string) ([]CreatedDir, error) {
	if s.client == nil {
		return nil, fmt.Errorf("Dropbox istemcisi bağlı değil")
	}
	norm := dropbox.NormalizePath(dirPath)
	if norm == "" {
		return nil, nil
	}
	parts := strings.Split(strings.TrimPrefix(norm, "/"), "/")
	created := make([]CreatedDir, 0, len(parts))
	current := ""
	for _, part := range parts {
		if part == "" {
			continue
		}
		current += "/" + part
		meta, statErr := s.client.GetMetadata(ctx, current)
		if statErr == nil {
			if !strings.EqualFold(meta.Tag, "folder") {
				return created, fmt.Errorf("hedef klasör oluşturulamıyor; yol bir dosya: %s", dropbox.DisplayPath(current))
			}
			continue
		}
		if !errors.Is(statErr, dropbox.ErrNotFound) {
			return created, statErr
		}
		if createErr := s.client.CreateFolder(ctx, current); createErr != nil {
			if errors.Is(createErr, dropbox.ErrConflict) {
				// A concurrent creator won the race; only report a folder as
				// newly created when this call actually created it.
				if metaAfter, afterErr := s.client.GetMetadata(ctx, current); afterErr == nil && strings.EqualFold(metaAfter.Tag, "folder") {
					continue
				}
			}
			return created, createErr
		}
		created = append(created, CreatedDir{Path: dropbox.DisplayPath(current)})
	}
	return created, nil
}

func (s *DropboxFileSource) removeDropboxEmptyDirectory(ctx context.Context, itemPath string) error {
	norm := dropbox.NormalizePath(itemPath)
	if norm == "" {
		return fmt.Errorf("Dropbox kök dizini silinemez")
	}
	entries, err := s.client.ListFolder(ctx, norm)
	if err != nil {
		if errors.Is(err, dropbox.ErrNotFound) {
			return errDirGone
		}
		return err
	}
	if len(entries) > 0 {
		return ErrDirNotEmpty
	}
	if err := s.client.Delete(ctx, norm); err != nil {
		if errors.Is(err, dropbox.ErrNotFound) {
			return errDirGone
		}
		return err
	}
	return nil
}

func (s *DropboxFileSource) RemoveEmptyDirectory(ctx context.Context, dirPath string) error {
	if s.client == nil {
		return fmt.Errorf("Dropbox istemcisi bağlı değil")
	}
	return s.removeDropboxEmptyDirectory(ctx, dirPath)
}

// RemoveCreatedEmptyDirectory implements CreatedDirCleaner using Dropbox's
// recoverable delete_v2 (moved to deleted files, not permanently erased).
func (s *DropboxFileSource) RemoveCreatedEmptyDirectory(ctx context.Context, dir CreatedDir) error {
	if s.client == nil {
		return fmt.Errorf("Dropbox istemcisi bağlı değil")
	}
	return s.removeDropboxEmptyDirectory(ctx, dir.Path)
}

func (s *DropboxFileSource) Exists(ctx context.Context, itemPath string) (bool, error) {
	if s.client == nil {
		return false, fmt.Errorf("Dropbox istemcisi bağlı değil")
	}
	if dropbox.IsRoot(itemPath) {
		return true, nil
	}
	if _, err := s.client.GetMetadata(ctx, itemPath); err != nil {
		if errors.Is(err, dropbox.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (s *DropboxFileSource) Stat(ctx context.Context, itemPath string) (*FileEntry, error) {
	if s.client == nil {
		return nil, fmt.Errorf("Dropbox istemcisi bağlı değil")
	}
	norm := dropbox.NormalizePath(itemPath)
	if norm == "" {
		return &FileEntry{
			Name:        "Dropbox",
			FullPath:    "/",
			IsDir:       true,
			TypeLabel:   "Dropbox Klasörü",
			SizeDisplay: "-",
		}, nil
	}
	meta, err := s.client.GetMetadata(ctx, norm)
	if err != nil {
		if errors.Is(err, dropbox.ErrNotFound) {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	parentDisplay := dropbox.DisplayPath(path.Dir(norm))
	entry := dropboxEntryToFileEntry(*meta, parentDisplay)
	if strings.TrimSpace(entry.FullPath) == "" {
		entry.FullPath = dropbox.DisplayPath(norm)
	}
	return &entry, nil
}

func (s *DropboxFileSource) Rename(ctx context.Context, oldPath string, newName string) error {
	if s.client == nil {
		return fmt.Errorf("Dropbox istemcisi bağlı değil")
	}
	if err := validateRenameName(SourceDropbox, newName); err != nil {
		return err
	}
	norm := dropbox.NormalizePath(oldPath)
	if norm == "" {
		return fmt.Errorf("Dropbox kök dizini yeniden adlandırılamaz")
	}
	parent := path.Dir(norm)
	newPath := path.Join(parent, newName)
	if newPath == norm {
		return nil
	}
	if err := s.client.Move(ctx, norm, newPath); err != nil {
		if errors.Is(err, dropbox.ErrNotFound) {
			return os.ErrNotExist
		}
		return err
	}
	return nil
}

func (s *DropboxFileSource) GetContent(ctx context.Context, itemPath string) (string, error) {
	return fetchRemoteContentLimited(ctx,
		func(ctx context.Context) (*FileEntry, error) { return s.Stat(ctx, itemPath) },
		func(ctx context.Context, w io.Writer) error { return s.Download(ctx, itemPath, w, nil) },
	)
}

func (s *DropboxFileSource) SaveContent(ctx context.Context, itemPath string, content string) error {
	now := time.Now()
	return s.Upload(ctx, strings.NewReader(content), itemPath, int64(len(content)), &now, nil)
}

func (s *DropboxFileSource) OpenDefault(ctx context.Context, itemPath string) error {
	norm := dropbox.NormalizePath(itemPath)
	if norm == "" {
		return fmt.Errorf("Dropbox kök dizini açılamaz")
	}
	return downloadToPrivateTempAndOpen(ctx, norm,
		func(ctx context.Context, w io.Writer) error { return s.Download(ctx, itemPath, w, nil) },
	)
}
