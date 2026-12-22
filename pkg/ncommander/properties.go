package ncommander

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"

	drive "google.golang.org/api/drive/v3"
)

// ItemProperties represents detailed metadata for a file, folder, or multi-selection
type ItemProperties struct {
	Name              string `json:"name"`
	FullPath          string `json:"full_path"`
	IsDir             bool   `json:"is_dir"`
	Size              int64  `json:"size"`
	SizeDisplay       string `json:"size_display"`
	SizeOnDisk        int64  `json:"size_on_disk"`
	SizeOnDiskDisplay string `json:"size_on_disk_display"`
	TypeLabel         string `json:"type_label"`
	MimeType          string `json:"mime_type,omitempty"`
	Extension         string `json:"extension,omitempty"`
	Location          string `json:"location"`
	CreatedTimeStr    string `json:"created_time_str,omitempty"`
	ModifiedTimeStr   string `json:"modified_time_str,omitempty"`
	AccessedTimeStr   string `json:"accessed_time_str,omitempty"`
	FileCount         int64  `json:"file_count"`
	FolderCount       int64  `json:"folder_count"`
	Md5Checksum       string `json:"md5_checksum,omitempty"`
	Sha256Checksum    string `json:"sha256_checksum,omitempty"`
	DriveID           string `json:"drive_id,omitempty"`
	WebViewLink       string `json:"web_view_link,omitempty"`
	OwnerEmail        string `json:"owner_email,omitempty"`
	Version           int64  `json:"version,omitempty"`
	Permissions       string `json:"permissions,omitempty"`
	Attributes        string `json:"attributes,omitempty"`
	IsSymlink         bool   `json:"is_symlink,omitempty"`
	SymlinkTarget     string `json:"symlink_target,omitempty"`
	ImageDimensions   string `json:"image_dimensions,omitempty"`

	// Multimedia properties
	MediaDuration   string `json:"media_duration,omitempty"`
	MediaResolution string `json:"media_resolution,omitempty"`
	MediaBitrate    string `json:"media_bitrate,omitempty"`
	MediaSampleRate string `json:"media_sample_rate,omitempty"`
	MediaChannels   string `json:"media_channels,omitempty"`
	AudioTitle      string `json:"audio_title,omitempty"`
	AudioArtist     string `json:"audio_artist,omitempty"`
	AudioAlbum      string `json:"audio_album,omitempty"`
	AudioYear       string `json:"audio_year,omitempty"`
	AudioGenre      string `json:"audio_genre,omitempty"`

	// Archive properties
	ArchiveFileCount               int               `json:"archive_file_count,omitempty"`
	ArchiveFolderCount             int               `json:"archive_folder_count,omitempty"`
	ArchiveUncompressedSize        int64             `json:"archive_uncompressed_size,omitempty"`
	ArchiveUncompressedSizeDisplay string            `json:"archive_uncompressed_size_display,omitempty"`
	ArchiveRatio                   string            `json:"archive_ratio,omitempty"`
	ArchiveSampleFiles             []ArchiveFileItem `json:"archive_sample_files,omitempty"`
	ArchiveHasMoreFiles            bool              `json:"archive_has_more_files,omitempty"`
	ArchiveMoreFilesCount          int               `json:"archive_more_files_count,omitempty"`
	ArchivePartial                 bool              `json:"archive_partial,omitempty"`

	// Document properties
	DocPageCount   int    `json:"doc_page_count,omitempty"`
	DocWordCount   int    `json:"doc_word_count,omitempty"`
	DocSheetCount  int    `json:"doc_sheet_count,omitempty"`
	DocSheetNames  string `json:"doc_sheet_names,omitempty"`
	DocSlideCount  int    `json:"doc_slide_count,omitempty"`
	DocSummaryText string `json:"doc_summary_text,omitempty"`
	DocAuthor      string `json:"doc_author,omitempty"`
	DocTitle       string `json:"doc_title,omitempty"`

	IsMultiSelect        bool   `json:"is_multi_select"`
	TotalSelectedFiles   int    `json:"total_selected_files"`
	TotalSelectedFolders int    `json:"total_selected_folders"`
	SourceKind           string `json:"source_kind"`
}

// GetItemProperties extracts rich metadata for one or multiple items
func (m *Manager) GetItemProperties(ctx context.Context, sourceKind string, paths []string) (*ItemProperties, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("seçili öğe bulunamadı")
	}

	src, err := m.GetSource(sourceKind)
	if err != nil {
		return nil, err
	}

	if len(paths) > 1 {
		return m.getMultiSelectProperties(ctx, src, sourceKind, paths)
	}

	targetPath := paths[0]
	if sourceKind == string(SourceLocal) {
		return m.getLocalItemProperties(ctx, targetPath)
	}

	if strings.HasPrefix(sourceKind, "gdrive") {
		if gdriveSrc, ok := src.(*GDriveFileSource); ok {
			return m.getGDriveItemProperties(ctx, gdriveSrc, sourceKind, targetPath)
		}
	}

	// Remote FTP / SFTP fallback
	return m.getGenericItemProperties(ctx, src, sourceKind, targetPath)
}

// getLocalItemProperties extracts rich metadata for local filesystem items
func (m *Manager) getLocalItemProperties(ctx context.Context, localPath string) (*ItemProperties, error) {
	info, err := os.Stat(localPath)
	if err != nil {
		return nil, fmt.Errorf("öğe bilgisi okunamadı (%s): %w", localPath, err)
	}

	isDir := info.IsDir()
	name := info.Name()
	dirLocation := filepath.Dir(localPath)
	ext := strings.TrimPrefix(filepath.Ext(name), ".")
	typeLabel := ComputeTypeLabel(name, isDir)

	modTime := info.ModTime()
	modTimeStr := modTime.Local().Format("02.01.2006 15:04:05")

	createdTime, accessedTime, sizeOnDisk, perms, attrs, isSymlink, symlinkTarget := getLocalPlatformMetadata(info, localPath)

	var createdTimeStr, accessedTimeStr string
	if createdTime != nil {
		createdTimeStr = createdTime.Local().Format("02.01.2006 15:04:05")
	} else {
		createdTimeStr = modTimeStr
	}
	if accessedTime != nil {
		accessedTimeStr = accessedTime.Local().Format("02.01.2006 15:04:05")
	} else {
		accessedTimeStr = modTimeStr
	}

	props := &ItemProperties{
		Name:              name,
		FullPath:          localPath,
		IsDir:             isDir,
		Size:              info.Size(),
		SizeDisplay:       FormatSizeDisplay(info.Size(), false),
		SizeOnDisk:        sizeOnDisk,
		SizeOnDiskDisplay: FormatSizeDisplay(sizeOnDisk, false),
		TypeLabel:         typeLabel,
		Extension:         ext,
		Location:          dirLocation,
		CreatedTimeStr:    createdTimeStr,
		ModifiedTimeStr:   modTimeStr,
		AccessedTimeStr:   accessedTimeStr,
		Permissions:       perms,
		Attributes:        attrs,
		IsSymlink:         isSymlink,
		SymlinkTarget:     symlinkTarget,
		SourceKind:        string(SourceLocal),
	}

	// Metadata extractions for local files
	if !isDir {
		lowExt := "." + strings.ToLower(ext)
		// Image dimensions
		if _, isImg := imageExtensions[lowExt]; isImg && info.Size() < 50*1024*1024 {
			if f, oErr := os.Open(localPath); oErr == nil {
				if cfg, _, dErr := image.DecodeConfig(f); dErr == nil && cfg.Width > 0 && cfg.Height > 0 {
					props.ImageDimensions = fmt.Sprintf("%d × %d piksel", cfg.Width, cfg.Height)
				}
				f.Close()
			}
		}

		// Multimedia metadata (.mp3, .wav, .mp4, .mkv, etc.)
		if isMediaExt(lowExt) {
			if mediaMeta := ExtractMediaMetadata(localPath); mediaMeta != nil {
				props.MediaDuration = mediaMeta.Duration
				props.MediaResolution = mediaMeta.Resolution
				props.MediaBitrate = mediaMeta.Bitrate
				props.MediaSampleRate = mediaMeta.SampleRate
				props.MediaChannels = mediaMeta.Channels
				props.AudioTitle = mediaMeta.Title
				props.AudioArtist = mediaMeta.Artist
				props.AudioAlbum = mediaMeta.Album
				props.AudioYear = mediaMeta.Year
				props.AudioGenre = mediaMeta.Genre
			}
		}

		// Archive inspection (.zip, .rar, .7z, .tar, .tar.gz, etc.)
		if isArchiveExt(lowExt) {
			if arcMeta := InspectArchive(localPath); arcMeta != nil {
				props.ArchiveFileCount = arcMeta.TotalFiles
				props.ArchiveFolderCount = arcMeta.TotalFolders
				props.ArchiveUncompressedSize = arcMeta.UncompressedSize
				props.ArchiveUncompressedSizeDisplay = arcMeta.UncompressedSizeDisplay
				props.ArchiveRatio = arcMeta.CompressionRatio
				props.ArchiveSampleFiles = arcMeta.SampleFiles
				props.ArchiveHasMoreFiles = arcMeta.HasMoreFiles
				props.ArchiveMoreFilesCount = arcMeta.MoreFilesCount
				props.ArchivePartial = arcMeta.Partial
			}
		}

		// Document metadata (.pdf, .docx, .xlsx, .pptx)
		if isDocExt(lowExt) {
			if docMeta := ExtractDocMetadata(localPath); docMeta != nil {
				props.DocPageCount = docMeta.PageCount
				props.DocWordCount = docMeta.WordCount
				props.DocSheetCount = docMeta.SheetCount
				props.DocSheetNames = docMeta.SheetNames
				props.DocSlideCount = docMeta.SlideCount
				props.DocSummaryText = docMeta.SummaryText
				props.DocAuthor = docMeta.Author
				props.DocTitle = docMeta.Title
			}
		}
	}

	return props, nil
}

func isMediaExt(ext string) bool {
	switch ext {
	case ".mp3", ".wav", ".waw", ".mp4", ".m4a", ".mov", ".mkv", ".webm", ".avi", ".flac", ".ogg", ".aac":
		return true
	}
	return false
}

func isArchiveExt(ext string) bool {
	switch ext {
	case ".zip", ".rar", ".7z", ".tar", ".gz", ".tgz", ".bz2", ".tbz2", ".jar", ".apk":
		return true
	}
	return false
}

func isDocExt(ext string) bool {
	switch ext {
	case ".pdf", ".docx", ".docm", ".xlsx", ".xlsm", ".pptx", ".pptm":
		return true
	}
	return false
}

// getGDriveItemProperties extracts rich metadata for Google Drive items
func (m *Manager) getGDriveItemProperties(ctx context.Context, src *GDriveFileSource, sourceKind string, virtualPath string) (*ItemProperties, error) {
	if src == nil || src.Service() == nil {
		return nil, fmt.Errorf("Google Drive servisi bağlı değil")
	}

	normPath := normalizeVirtualPath(virtualPath)
	rawID := strings.TrimPrefix(virtualPath, "id:")
	rawID = strings.TrimPrefix(rawID, "/")

	if virtualPath == "root" || normPath == "/" || rawID == "root" || rawID == "" {
		return &ItemProperties{
			Name:       "Google Drive (Kök Dizin)",
			FullPath:   "/",
			IsDir:      true,
			TypeLabel:  "Google Drive Klasörü",
			Location:   "Google Drive",
			DriveID:    "root",
			SourceKind: sourceKind,
		}, nil
	}
	if isSharedWithMeRoot(virtualPath) || isSharedWithMeRoot(normPath) || rawID == SharedWithMeVirtualID {
		return &ItemProperties{
			Name:       SharedWithMeDisplayName,
			FullPath:   SharedWithMeVirtualPath,
			IsDir:      true,
			TypeLabel:  "Google Drive Sanal Klasörü",
			Location:   "Google Drive",
			DriveID:    SharedWithMeVirtualID,
			SourceKind: sourceKind,
		}, nil
	}

	var f *drive.File
	var fileID string
	var isDir bool
	var displayName string
	dirLocation := "Google Drive"

	const gdrivePropsFields = "id, name, mimeType, size, modifiedTime, createdTime, md5Checksum, webViewLink, owners(emailAddress, displayName), version, trashed, description, imageMediaMetadata(width, height, time), videoMediaMetadata(width, height, durationMillis)"

	// 1. Direct Drive ID check
	if strings.HasPrefix(virtualPath, "id:") {
		driveID := strings.TrimPrefix(virtualPath, "id:")
		if driveID != "" && driveID != "." && driveID != "root" {
			fDirect, fErr := src.Service().Files.Get(driveID).
				Context(ctx).
				Fields(gdrivePropsFields).
				SupportsAllDrives(true).
				Do()
			if fErr == nil && fDirect != nil {
				f = fDirect
				fileID = fDirect.Id
				isDir = fDirect.MimeType == FolderMimeType
				displayName = getVirtualDisplayName(fDirect.Name, fDirect.MimeType)
			}
		}
	}

	// 2. Resolve via folder path
	if f == nil {
		resolvedFolderID, err := src.ResolveFolderID(ctx, normPath)
		if err == nil && resolvedFolderID != "" {
			fileID = resolvedFolderID
			isDir = true
			displayName = path.Base(normPath)
			dirLocation = path.Dir(normPath)
			if dirLocation == "." || dirLocation == "" {
				dirLocation = "Google Drive"
			}
		}
	}

	// 3. Resolve via file path
	if f == nil && fileID == "" {
		fID, fMeta, fErr := src.resolveFileID(ctx, normPath)
		if fErr == nil && fID != "" {
			fileID = fID
			f = fMeta
			isDir = fMeta.MimeType == FolderMimeType
			displayName = getVirtualDisplayName(fMeta.Name, fMeta.MimeType)
			dirLocation = path.Dir(normPath)
			if dirLocation == "." || dirLocation == "" {
				dirLocation = "Google Drive"
			}
		}
	}

	if f == nil && fileID == "" {
		return nil, fmt.Errorf("Drive öğesi bulunamadı: %s", virtualPath)
	}

	if f == nil {
		fFetched, err := src.Service().Files.Get(fileID).
			Context(ctx).
			Fields(gdrivePropsFields).
			SupportsAllDrives(true).
			Do()
		if err != nil {
			return nil, fmt.Errorf("Drive metaveri sorgulama hatası (%s): %w", fileID, err)
		}
		f = fFetched
	}

	if f.MimeType == FolderMimeType {
		isDir = true
	}
	if displayName == "" {
		displayName = getVirtualDisplayName(f.Name, f.MimeType)
	}

	ext := strings.TrimPrefix(path.Ext(displayName), ".")
	typeLabel := ComputeTypeLabel(displayName, isDir)
	if isDir {
		typeLabel = "Google Drive Klasörü"
	}

	var createdTimeStr, modTimeStr string
	if f.CreatedTime != "" {
		if t, parseErr := time.Parse(time.RFC3339, f.CreatedTime); parseErr == nil {
			createdTimeStr = t.Local().Format("02.01.2006 15:04:05")
		}
	}
	if f.ModifiedTime != "" {
		if t, parseErr := time.Parse(time.RFC3339, f.ModifiedTime); parseErr == nil {
			modTimeStr = t.Local().Format("02.01.2006 15:04:05")
		}
	}

	var ownerEmail string
	if len(f.Owners) > 0 {
		ownerEmail = f.Owners[0].EmailAddress
		if f.Owners[0].DisplayName != "" {
			ownerEmail = fmt.Sprintf("%s (%s)", f.Owners[0].DisplayName, f.Owners[0].EmailAddress)
		}
	}

	var imgDims, mediaRes, mediaDur string
	if f.ImageMediaMetadata != nil {
		if f.ImageMediaMetadata.Width > 0 && f.ImageMediaMetadata.Height > 0 {
			imgDims = fmt.Sprintf("%d × %d piksel", f.ImageMediaMetadata.Width, f.ImageMediaMetadata.Height)
		}
	}
	if f.VideoMediaMetadata != nil {
		if f.VideoMediaMetadata.Width > 0 && f.VideoMediaMetadata.Height > 0 {
			mediaRes = formatResolution(int(f.VideoMediaMetadata.Width), int(f.VideoMediaMetadata.Height))
		}
		if f.VideoMediaMetadata.DurationMillis > 0 {
			mediaDur = formatDuration(float64(f.VideoMediaMetadata.DurationMillis) / 1000.0)
		}
	}

	props := &ItemProperties{
		Name:            displayName,
		FullPath:        normPath,
		IsDir:           isDir,
		Size:            f.Size,
		SizeDisplay:     FormatSizeDisplay(f.Size, false),
		TypeLabel:       typeLabel,
		MimeType:        f.MimeType,
		Extension:       ext,
		Location:        dirLocation,
		CreatedTimeStr:  createdTimeStr,
		ModifiedTimeStr: modTimeStr,
		DriveID:         f.Id,
		WebViewLink:     f.WebViewLink,
		OwnerEmail:      ownerEmail,
		Version:         f.Version,
		Md5Checksum:     f.Md5Checksum,
		ImageDimensions: imgDims,
		MediaResolution: mediaRes,
		MediaDuration:   mediaDur,
		SourceKind:      sourceKind,
	}

	if !isDir && f.Size > 0 {
		lowExt := "." + strings.ToLower(ext)
		if isArchiveExt(lowExt) {
			if arcMeta := InspectRemoteArchive(ctx, src.Service(), f.Id, displayName, f.Size); arcMeta != nil {
				props.ArchiveFileCount = arcMeta.TotalFiles
				props.ArchiveFolderCount = arcMeta.TotalFolders
				props.ArchiveUncompressedSize = arcMeta.UncompressedSize
				props.ArchiveUncompressedSizeDisplay = arcMeta.UncompressedSizeDisplay
				props.ArchiveRatio = arcMeta.CompressionRatio
				props.ArchiveSampleFiles = arcMeta.SampleFiles
				props.ArchiveHasMoreFiles = arcMeta.HasMoreFiles
				props.ArchiveMoreFilesCount = arcMeta.MoreFilesCount
				props.ArchivePartial = arcMeta.Partial
			}
		}
	}

	return props, nil
}

// getGenericItemProperties fallback for FTP / SFTP
func (m *Manager) getGenericItemProperties(ctx context.Context, src FileSource, sourceKind string, itemPath string) (*ItemProperties, error) {
	entry, err := src.Stat(ctx, itemPath)
	if err != nil {
		return nil, err
	}

	return &ItemProperties{
		Name:            entry.Name,
		FullPath:        entry.FullPath,
		IsDir:           entry.IsDir,
		Size:            entry.Size,
		SizeDisplay:     FormatSizeDisplay(entry.Size, false),
		TypeLabel:       entry.TypeLabel,
		Extension:       entry.Extension,
		Location:        filepath.Dir(entry.FullPath),
		ModifiedTimeStr: entry.ModTimeStr,
		SourceKind:      sourceKind,
	}, nil
}

// getMultiSelectProperties aggregates statistics for multiple selected items
func (m *Manager) getMultiSelectProperties(ctx context.Context, src FileSource, sourceKind string, paths []string) (*ItemProperties, error) {
	var totalSize int64
	var fileCount int
	var folderCount int

	for _, p := range paths {
		ent, err := src.Stat(ctx, p)
		if err == nil && ent != nil {
			if ent.IsDir {
				folderCount++
			} else {
				fileCount++
				totalSize += ent.Size
			}
		}
	}

	dirLocation := ""
	if len(paths) > 0 {
		if sourceKind == string(SourceLocal) {
			dirLocation = filepath.Dir(paths[0])
		} else {
			norm := normalizeVirtualPath(paths[0])
			dirLocation = path.Dir(norm)
			if dirLocation == "." || dirLocation == "" {
				dirLocation = "/"
			}
		}
	}

	return &ItemProperties{
		Name:                 fmt.Sprintf("%d Öğe Seçildi", len(paths)),
		FullPath:             fmt.Sprintf("%d Seçili Öğe", len(paths)),
		IsDir:                false,
		Size:                 totalSize,
		SizeDisplay:          FormatSizeDisplay(totalSize, false),
		TypeLabel:            "Çoklu Seçim",
		Location:             dirLocation,
		IsMultiSelect:        true,
		FileCount:            int64(fileCount),
		FolderCount:          int64(folderCount),
		TotalSelectedFiles:   fileCount,
		TotalSelectedFolders: folderCount,
		SourceKind:           sourceKind,
	}, nil
}

// CalculateFolderStats recursively counts files, folders, total size, and size on disk inside a directory
func (m *Manager) CalculateFolderStats(ctx context.Context, sourceKind string, folderPath string) (int64, int64, int64, int64, error) {
	src, err := m.GetSource(sourceKind)
	if err != nil {
		return 0, 0, 0, 0, err
	}

	if sourceKind == string(SourceLocal) {
		var totalFiles int64
		var totalFolders int64
		var totalBytes int64
		var totalSizeOnDisk int64

		err := filepath.WalkDir(folderPath, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if p == folderPath {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}

			if d.IsDir() {
				totalFolders++
			} else {
				totalFiles++
				if info, iErr := d.Info(); iErr == nil {
					totalBytes += info.Size()
					totalSizeOnDisk += calculateLocalFileSizeOnDisk(info)
				}
			}
			return nil
		})
		return totalFiles, totalFolders, totalBytes, totalSizeOnDisk, err
	}

	// Google Drive / Remote tree walk
	var totalFiles int64
	var totalFolders int64
	var totalBytes int64

	var scanDir func(p string) error
	scanDir = func(p string) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		entries, listErr := src.List(ctx, p)
		if listErr != nil {
			return listErr
		}
		for _, ent := range entries {
			if ent.Name == ".." || ent.IsVirtual {
				continue
			}
			if ent.IsDir {
				totalFolders++
				nextPath := ent.FullPath
				if ent.DriveID != "" {
					nextPath = "id:" + ent.DriveID
				}
				if err := scanDir(nextPath); err != nil {
					return err
				}
			} else {
				totalFiles++
				totalBytes += ent.Size
			}
		}
		return nil
	}

	err = scanDir(folderPath)
	return totalFiles, totalFolders, totalBytes, 0, err
}

// CalculateFileHash calculates SHA256 or MD5 on demand for a local file
func (m *Manager) CalculateFileHash(ctx context.Context, sourceKind string, filePath string, hashType string) (string, error) {
	if sourceKind != string(SourceLocal) {
		src, err := m.GetSource(sourceKind)
		if err != nil {
			return "", err
		}
		if gdriveSrc, ok := src.(*GDriveFileSource); ok {
			_, f, err := gdriveSrc.resolveFileID(ctx, filePath)
			if err == nil && f.Md5Checksum != "" {
				return f.Md5Checksum, nil
			}
		}
		var h hash.Hash
		switch strings.ToLower(strings.TrimSpace(hashType)) {
		case "md5":
			h = md5.New()
		default:
			h = sha256.New()
		}
		if err := src.Download(ctx, filePath, h, nil); err != nil {
			return "", err
		}
		return hex.EncodeToString(h.Sum(nil)), nil
	}

	if strings.EqualFold(hashType, "md5") {
		return gdrive.CalculateFileMD5(filePath)
	}

	// Default: SHA-256
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
