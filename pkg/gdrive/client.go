package gdrive

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"google.golang.org/api/drive/v3"
)

// SharedWithMeFolderID is the virtual folder ID representing Google Drive "Shared with me".
const SharedWithMeFolderID = "__shared_with_me__"

type DriveItem struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	MimeType     string `json:"mime_type"`
	ModifiedTime string `json:"modified_time"`
	Size         int64  `json:"size"`
	IsFolder     bool   `json:"is_folder"`
	HasChildren  bool   `json:"has_children"`
	SharedBy     string `json:"shared_by,omitempty"`
	IsVirtual    bool   `json:"is_virtual,omitempty"`
}

// SharedWithMeVirtualItem returns the synthetic DriveItem representing "Benimle Paylaşılanlar".
func SharedWithMeVirtualItem() DriveItem {
	return DriveItem{
		ID:          SharedWithMeFolderID,
		Name:        "Benimle Paylaşılanlar",
		MimeType:    "application/vnd.google-apps.folder",
		IsFolder:    true,
		HasChildren: true,
		IsVirtual:   true,
	}
}

// ExtractSharerEmail returns the sharer's email from SharingUser or falls back to Owners[0],
// returning an empty string for items owned by the active account (OwnedByMe).
func ExtractSharerEmail(file *drive.File) string {
	if file == nil || file.OwnedByMe {
		return ""
	}
	if file.SharingUser != nil {
		if email := strings.TrimSpace(file.SharingUser.EmailAddress); email != "" {
			return email
		}
	}
	if len(file.Owners) > 0 && file.Owners[0] != nil {
		if email := strings.TrimSpace(file.Owners[0].EmailAddress); email != "" {
			return email
		}
	}
	return ""
}

// GetGoogleWorkspaceExportInfo returns export MIME type and extension if mimeType is a Google Workspace format
func GetGoogleWorkspaceExportInfo(mimeType string) (exportMime string, ext string, isWorkspace bool) {
	switch mimeType {
	case "application/vnd.google-apps.spreadsheet":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", ".xlsx", true
	case "application/vnd.google-apps.document":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document", ".docx", true
	case "application/vnd.google-apps.presentation":
		return "application/vnd.openxmlformats-officedocument.presentationml.presentation", ".pptx", true
	case "application/vnd.google-apps.drawing":
		return "image/png", ".png", true
	case "application/vnd.google-apps.script":
		return "application/vnd.google-apps.script+json", ".json", true
	default:
		return "", "", false
	}
}

// GetSubfolders fetches immediate subfolders of parentID for Lazy Loading (folders only)
func GetSubfolders(srv *drive.Service, parentID string) ([]DriveItem, error) {
	if parentID == "" {
		parentID = "root"
	}

	var query string
	if parentID == SharedWithMeFolderID {
		query = "sharedWithMe = true and mimeType = 'application/vnd.google-apps.folder' and trashed = false"
	} else {
		query = fmt.Sprintf("'%s' in parents and mimeType = 'application/vnd.google-apps.folder' and trashed = false", parentID)
	}

	// Initialize empty slice (not nil) so Wails serializes it as [] instead of null in JS
	folders := make([]DriveItem, 0)
	pageToken := ""

	for {
		call := srv.Files.List().
			Q(query).
			SupportsAllDrives(true).
			IncludeItemsFromAllDrives(true).
			PageSize(100).
			Fields("nextPageToken, files(id, name, mimeType, modifiedTime, ownedByMe, sharingUser(emailAddress), owners(emailAddress))").
			PageToken(pageToken)

		res, err := call.Do()
		if err != nil {
			return nil, fmt.Errorf("klasör listelenirken hata (%s): %w", parentID, err)
		}

		for _, file := range res.Files {
			folders = append(folders, DriveItem{
				ID:           file.Id,
				Name:         file.Name,
				MimeType:     file.MimeType,
				ModifiedTime: file.ModifiedTime,
				IsFolder:     true,
				HasChildren:  true,
				SharedBy:     ExtractSharerEmail(file),
			})
		}

		pageToken = res.NextPageToken
		if pageToken == "" {
			break
		}
	}

	sort.Slice(folders, func(i, j int) bool {
		return strings.ToLower(folders[i].Name) < strings.ToLower(folders[j].Name)
	})

	if parentID == "root" {
		folders = append([]DriveItem{SharedWithMeVirtualItem()}, folders...)
	}

	return folders, nil
}

// GetDriveItems fetches immediate folders and files of parentID for Tab 1 tree
func GetDriveItems(srv *drive.Service, parentID string) ([]DriveItem, error) {
	if parentID == "" {
		parentID = "root"
	}

	var query string
	if parentID == SharedWithMeFolderID {
		query = "sharedWithMe = true and trashed = false"
	} else {
		query = fmt.Sprintf("'%s' in parents and trashed = false", parentID)
	}

	items := make([]DriveItem, 0)
	pageToken := ""

	for {
		call := srv.Files.List().
			Q(query).
			SupportsAllDrives(true).
			IncludeItemsFromAllDrives(true).
			PageSize(100).
			Fields("nextPageToken, files(id, name, mimeType, modifiedTime, size, ownedByMe, sharingUser(emailAddress), owners(emailAddress))").
			PageToken(pageToken)

		res, err := call.Do()
		if err != nil {
			return nil, fmt.Errorf("öğeler listelenirken hata (%s): %w", parentID, err)
		}

		for _, file := range res.Files {
			isFolder := file.MimeType == "application/vnd.google-apps.folder"
			items = append(items, DriveItem{
				ID:           file.Id,
				Name:         file.Name,
				MimeType:     file.MimeType,
				ModifiedTime: file.ModifiedTime,
				Size:         file.Size,
				IsFolder:     isFolder,
				HasChildren:  isFolder,
				SharedBy:     ExtractSharerEmail(file),
			})
		}

		pageToken = res.NextPageToken
		if pageToken == "" {
			break
		}
	}

	// Sort folders first, then files alphabetically
	sort.Slice(items, func(i, j int) bool {
		if items[i].IsFolder != items[j].IsFolder {
			return items[i].IsFolder // Folders come first
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})

	if parentID == "root" {
		items = append([]DriveItem{SharedWithMeVirtualItem()}, items...)
	}

	return items, nil
}

// GetFolderDetails fetches name and info for a specific folder ID
func GetFolderDetails(srv *drive.Service, folderID string) (*DriveItem, error) {
	if folderID == "" || folderID == "root" {
		return &DriveItem{
			ID:          "root",
			Name:        "Google Drive Kök",
			IsFolder:    true,
			HasChildren: true,
		}, nil
	}
	if folderID == SharedWithMeFolderID {
		v := SharedWithMeVirtualItem()
		return &v, nil
	}

	f, err := srv.Files.Get(folderID).
		SupportsAllDrives(true).
		Fields("id, name, mimeType, ownedByMe, sharingUser(emailAddress), owners(emailAddress)").
		Do()
	if err != nil {
		return nil, err
	}

	isFolder := f.MimeType == "application/vnd.google-apps.folder"
	return &DriveItem{
		ID:          f.Id,
		Name:        f.Name,
		MimeType:    f.MimeType,
		IsFolder:    isFolder,
		HasChildren: isFolder,
		SharedBy:    ExtractSharerEmail(f),
	}, nil
}

// CreateDriveFolder creates a new subfolder in Google Drive under parentID
func CreateDriveFolder(srv *drive.Service, parentID string, folderName string) (*DriveItem, error) {
	if parentID == "" {
		parentID = "root"
	}
	if parentID == SharedWithMeFolderID {
		return nil, fmt.Errorf("sanal 'Benimle Paylaşılanlar' köküne doğrudan klasör oluşturulamaz")
	}
	folderName = strings.TrimSpace(folderName)
	if folderName == "" {
		return nil, fmt.Errorf("klasör adı boş olamaz")
	}

	folder := &drive.File{
		Name:     folderName,
		MimeType: "application/vnd.google-apps.folder",
		Parents:  []string{parentID},
	}

	// WP6: an explicit "new folder" is created with a pre-generated ID (a
	// retry never leaves two folders); no lookup by name, as before.
	res, err := CreateIdempotent(context.Background(), srv, CreateSpec{
		Kind:     CreateFolder,
		ParentID: parentID,
		Name:     folderName,
		MimeType: folder.MimeType,
		Size:     -1,
	}, func(ctx context.Context, id string) (*drive.File, error) {
		f := *folder
		f.Id = id
		return srv.Files.Create(&f).SupportsAllDrives(true).Context(ctx).Fields("id, name, mimeType, modifiedTime").Do()
	})
	if err != nil {
		return nil, fmt.Errorf("yeni klasör oluşturulamadı: %w", err)
	}
	created := res.File
	if created.MimeType == "" {
		created.MimeType = folder.MimeType
	}

	return &DriveItem{
		ID:           created.Id,
		Name:         created.Name,
		MimeType:     created.MimeType,
		ModifiedTime: created.ModifiedTime,
		IsFolder:     true,
		HasChildren:  true,
	}, nil
}

// RenameDriveFolder renames an existing Google Drive folder or file
func RenameDriveFolder(srv *drive.Service, itemID string, newName string) (*DriveItem, error) {
	if itemID == "" || itemID == "root" {
		return nil, fmt.Errorf("kök klasör yeniden adlandırılamaz")
	}
	if itemID == SharedWithMeFolderID {
		return nil, fmt.Errorf("sanal 'Benimle Paylaşılanlar' klasörü yeniden adlandırılamaz")
	}
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return nil, fmt.Errorf("yeni isim boş olamaz")
	}

	updated := &drive.File{
		Name: newName,
	}

	NoteDriveItemChanged(srv, itemID) // WP6 (before and after: no stale re-cache in between)
	res, err := srv.Files.Update(itemID, updated).SupportsAllDrives(true).Fields("id, name, mimeType, modifiedTime").Do()
	NoteDriveItemChanged(srv, itemID)
	if err != nil {
		return nil, fmt.Errorf("klasör yeniden adlandırılamadı: %w", err)
	}

	return &DriveItem{
		ID:           res.Id,
		Name:         res.Name,
		MimeType:     res.MimeType,
		ModifiedTime: res.ModifiedTime,
		IsFolder:     res.MimeType == "application/vnd.google-apps.folder",
		HasChildren:  res.MimeType == "application/vnd.google-apps.folder",
	}, nil
}

// EscapeDriveQueryLiteral escapes special characters in a string literal for Google Drive API Q syntax.
// Per Google Drive API specifications, backslashes must be escaped first, followed by single quotes.
func EscapeDriveQueryLiteral(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "'", "\\'")
	return s
}

// SearchDriveItems searches files/folders across the entire Drive by name containing query
func SearchDriveItems(srv *drive.Service, query string, foldersOnly bool, maxResults int) ([]DriveItem, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return []DriveItem{}, nil
	}

	escapedQuery := EscapeDriveQueryLiteral(query)
	q := fmt.Sprintf("name contains '%s' and trashed = false", escapedQuery)
	if foldersOnly {
		q += " and mimeType = 'application/vnd.google-apps.folder'"
	}

	if maxResults <= 0 || maxResults > 200 {
		maxResults = 50
	}

	call := srv.Files.List().
		Q(q).
		SupportsAllDrives(true).
		IncludeItemsFromAllDrives(true).
		PageSize(int64(maxResults)).
		Fields("files(id, name, mimeType, modifiedTime, size, ownedByMe, sharingUser(emailAddress), owners(emailAddress))")

	res, err := call.Do()
	if err != nil {
		return nil, fmt.Errorf("Drive araması başarısız oldu: %w", err)
	}

	items := make([]DriveItem, 0, len(res.Files))
	for _, f := range res.Files {
		isFolder := f.MimeType == "application/vnd.google-apps.folder"
		items = append(items, DriveItem{
			ID:           f.Id,
			Name:         f.Name,
			MimeType:     f.MimeType,
			ModifiedTime: f.ModifiedTime,
			Size:         f.Size,
			IsFolder:     isFolder,
			HasChildren:  isFolder,
			SharedBy:     ExtractSharerEmail(f),
		})
	}

	// Sort folders first, then files alphabetically
	sort.Slice(items, func(i, j int) bool {
		if items[i].IsFolder != items[j].IsFolder {
			return items[i].IsFolder
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})

	return items, nil
}

