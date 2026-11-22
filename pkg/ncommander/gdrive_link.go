package ncommander

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"gdrive_mirror_wails/pkg/gdrive"
	"google.golang.org/api/drive/v3"
)

var validDriveItemIDRegex = regexp.MustCompile(`^[A-Za-z0-9_-]{10,128}$`)

// GDriveLinkPreview holds live metadata fetched for a pasted Google Drive or Docs share URL.
type GDriveLinkPreview struct {
	ItemID       string `json:"item_id"`
	ResourceKey  string `json:"resource_key,omitempty"`
	Name         string `json:"name"`
	MimeType     string `json:"mime_type"`
	IsFolder     bool   `json:"is_folder"`
	Size         int64  `json:"size"`
	OwnerEmail   string `json:"owner_email,omitempty"`
	CanEdit      bool   `json:"can_edit"`
	CanDelete    bool   `json:"can_delete"`
	Permission   string `json:"permission"` // "rw" or "ro"
	AccountID    string `json:"account_id,omitempty"`
	AccountEmail string `json:"account_email,omitempty"`
}

// ParseGDriveShareURL extracts a Google Drive file/folder ID and optional resourceKey
// from standard drive.google.com / docs.google.com share links or a raw item ID.
func ParseGDriveShareURL(rawURL string) (itemID string, resourceKey string, err error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", "", errors.New("Google Drive paylaşım bağlantısı boş olamaz")
	}

	// Support pasting a raw Drive file/folder ID directly.
	if !strings.Contains(trimmed, "://") && !strings.Contains(trimmed, "/") && !strings.Contains(trimmed, "?") {
		if validDriveItemIDRegex.MatchString(trimmed) {
			return trimmed, "", nil
		}
		return "", "", errors.New("geçersiz Google Drive paylaşım bağlantısı veya ID")
	}

	candidate := trimmed
	lowerCandidate := strings.ToLower(candidate)
	if !strings.Contains(candidate, "://") &&
		(strings.HasPrefix(lowerCandidate, "drive.google.com/") || strings.HasPrefix(lowerCandidate, "docs.google.com/")) {
		candidate = "https://" + candidate
	}

	u, err := url.Parse(candidate)
	if err != nil {
		return "", "", fmt.Errorf("geçersiz URL formatı: %w", err)
	}

	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host != "drive.google.com" && host != "docs.google.com" {
		return "", "", errors.New("yalnızca drive.google.com veya docs.google.com paylaşım bağlantıları desteklenir")
	}

	q := u.Query()
	resourceKey = strings.TrimSpace(q.Get("resourcekey"))
	if resourceKey == "" {
		resourceKey = strings.TrimSpace(q.Get("resourceKey"))
	}

	segments := strings.Split(strings.Trim(u.Path, "/"), "/")
	itemID = extractDriveIDFromPathSegments(segments)
	if itemID == "" {
		itemID = strings.TrimSpace(q.Get("id"))
	}

	if !validDriveItemIDRegex.MatchString(itemID) {
		return "", "", errors.New("bağlantı içinde geçerli bir Google Drive dosya/klasör ID bulunamadı")
	}

	return itemID, resourceKey, nil
}

func extractDriveIDFromPathSegments(segments []string) string {
	// Skip optional /u/<index> account selector segment when matching known patterns.
	cleaned := make([]string, 0, len(segments))
	for i := 0; i < len(segments); i++ {
		seg := strings.TrimSpace(segments[i])
		if seg == "" {
			continue
		}
		if seg == "u" && i+1 < len(segments) && isAllDigits(segments[i+1]) {
			i++
			continue
		}
		cleaned = append(cleaned, seg)
	}

	for i := 0; i < len(cleaned); i++ {
		seg := cleaned[i]
		if seg == "folders" && i+1 < len(cleaned) {
			return cleaned[i+1]
		}
		if seg == "d" && i+1 < len(cleaned) && i > 0 {
			prev := cleaned[i-1]
			switch prev {
			case "file", "document", "spreadsheets", "presentation", "drawings", "forms":
				return cleaned[i+1]
			}
		}
	}
	return ""
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// InspectGDriveLink parses rawURL and queries Google Drive Files.Get using srv
// (with X-Goog-Drive-Resource-Keys if present) to inspect live metadata and permissions.
func InspectGDriveLink(ctx context.Context, srv *drive.Service, accountID, accountEmail, rawURL string) (*GDriveLinkPreview, error) {
	itemID, resourceKey, err := ParseGDriveShareURL(rawURL)
	if err != nil {
		return nil, err
	}
	if srv == nil {
		return nil, errors.New("Google Drive hesabı bağlı değil; lütfen önce bir Google hesabı bağlayın")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	call := srv.Files.Get(itemID).
		Context(ctx).
		SupportsAllDrives(true).
		Fields("id, name, mimeType, size, trashed, ownedByMe, sharingUser(emailAddress), owners(emailAddress), capabilities(canAddChildren, canEdit, canDelete, canTrash, canRename)")
	if resourceKey != "" {
		call.Header().Set("X-Goog-Drive-Resource-Keys", fmt.Sprintf("%s/%s", itemID, resourceKey))
	}

	f, err := call.Do()
	if err != nil {
		return nil, fmt.Errorf("paylaşım bağlantısı doğrulanamadı: %w", err)
	}
	if f == nil {
		return nil, errors.New("Google Drive öğe bilgisi alınamadı")
	}
	if f.Trashed {
		return nil, errors.New("paylaşılan Google Drive öğesi çöp kutusunda olduğu için eklenemez")
	}

	isFolder := f.MimeType == FolderMimeType
	var canEdit, canDelete bool
	if f.Capabilities != nil {
		if isFolder {
			canEdit = f.Capabilities.CanAddChildren
		} else {
			canEdit = f.Capabilities.CanEdit
		}
		canDelete = f.Capabilities.CanDelete || f.Capabilities.CanTrash
	}

	permission := "ro"
	if canEdit {
		permission = "rw"
	}

	ownerEmail := gdrive.ExtractSharerEmail(f)
	if ownerEmail == "" && len(f.Owners) > 0 && f.Owners[0] != nil {
		ownerEmail = strings.TrimSpace(f.Owners[0].EmailAddress)
	}

	resolvedID := f.Id
	if resolvedID == "" {
		resolvedID = itemID
	}

	return &GDriveLinkPreview{
		ItemID:       resolvedID,
		ResourceKey:  resourceKey,
		Name:         f.Name,
		MimeType:     f.MimeType,
		IsFolder:     isFolder,
		Size:         f.Size,
		OwnerEmail:   ownerEmail,
		CanEdit:      canEdit,
		CanDelete:    canDelete,
		Permission:   permission,
		AccountID:    accountID,
		AccountEmail: accountEmail,
	}, nil
}
