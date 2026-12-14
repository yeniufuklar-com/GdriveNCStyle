package ncommander

import (
	"gdrive_mirror_wails/pkg/i18n"
	"context"
	"errors"
	"fmt"
	"net/mail"
	"os"
	"sort"
	"strings"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"

	drive "google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
)

// ShareLinkResult is the per-item result of NCGetShareLinks.
type ShareLinkResult struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	Link      string `json:"link"` // files.webViewLink, never hand-built
	ErrorCode string `json:"error_code,omitempty"`
	Error     string `json:"error,omitempty"` // Turkish, user-facing
}

// SharePermission is one user/group/domain/anyone permission of an item.
type SharePermission struct {
	ID          string `json:"id"`
	Type        string `json:"type"` // user | group | domain | anyone
	Role        string `json:"role"` // owner|organizer|fileOrganizer|writer|commenter|reader
	Email       string `json:"email,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Domain      string `json:"domain,omitempty"`
	IsOwner     bool   `json:"is_owner"`
	IsMe        bool   `json:"is_me"`
	Inherited   bool   `json:"inherited"` // shared-drive inherited (all permissionDetails inherited)
	Editable    bool   `json:"editable"`  // false for owner, self, inherited, or !can_share
}

// ShareGeneralAccess is the "anyone / domain / restricted" state of an item.
type ShareGeneralAccess struct {
	Type         string `json:"type"` // restricted | anyone | domain
	Role         string `json:"role,omitempty"`
	Domain       string `json:"domain,omitempty"`
	PermissionID string `json:"permission_id,omitempty"`
	Discoverable bool   `json:"discoverable"` // anyone/domain permission is findable via search
}

// ShareInfo is the sharing state shown in the share dialog.
type ShareInfo struct {
	DriveID            string             `json:"drive_id"` // effective target (shortcut target if shortcut)
	Name               string             `json:"name"`
	IsDir              bool               `json:"is_dir"`
	MimeType           string             `json:"mime_type"`
	WebViewLink        string             `json:"web_view_link"`
	CanShare           bool               `json:"can_share"`
	IsSharedDriveItem  bool               `json:"is_shared_drive_item"`     // file.driveId != ""
	AccountDomain      string             `json:"account_domain,omitempty"` // domain of signed-in user's email
	AccountIsWorkspace bool               `json:"account_is_workspace"`     // domain not gmail.com/googlemail.com
	GeneralAccess      ShareGeneralAccess `json:"general_access"`
	Permissions        []SharePermission  `json:"permissions"` // user/group only, owner first
}

// ShareAddRequest asks to add people to one or more items.
type ShareAddRequest struct {
	Emails  []string `json:"emails"`
	Role    string   `json:"role"` // reader | commenter | writer
	Notify  bool     `json:"notify"`
	Message string   `json:"message"` // only sent when Notify
}

// ShareOpResult is the per-item result of a multi-item share operation.
type ShareOpResult struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	OK        bool   `json:"ok"`
	ErrorCode string `json:"error_code,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Share error codes (contract).
const (
	ShareErrNotAllowed        = "not_allowed"
	ShareErrInvalidSharingReq = "invalid_sharing_request"
	ShareErrPolicyBlocked     = "policy_blocked"
	ShareErrRateLimited       = "rate_limited"
	ShareErrNotFound          = "not_found"
	ShareErrInvalidEmail      = "invalid_email"
	ShareErrInvalidRole       = "invalid_role"
	ShareErrUnsupportedSource = "unsupported_source"
	ShareErrUnknown           = "unknown"
)

// ShareError carries a contract error code and a Turkish message. Its text is
// "share_error:<code>: <message>", which the frontend parses.
type ShareError struct {
	Code string
	Msg  string
}

func (e *ShareError) Error() string { return "share_error:" + e.Code + ": " + e.Msg }

func newShareError(code, msg string) *ShareError { return &ShareError{Code: code, Msg: msg} }

// shareErrParts returns the code and Turkish message of any error.
func shareErrParts(err error) (string, string) {
	var se *ShareError
	if errors.As(err, &se) {
		return se.Code, se.Msg
	}
	se = mapShareDriveError(err)
	return se.Code, se.Msg
}

// Retry tuning; variables so tests can shorten them.
var (
	shareRetryAttempts = 3
	shareRetryInterval = 500 * time.Millisecond
)

type shareLogger = func(level, msg string)

func shareLog(logf shareLogger, level, msg string) {
	if logf != nil {
		logf(level, msg)
	}
}

// maskEmail hides most of an address for logs: "alice@x.com" -> "al***@x.com".
func maskEmail(email string) string {
	at := strings.LastIndex(email, "@")
	if at <= 0 {
		return "***"
	}
	local := email[:at]
	keep := 2
	if len(local) < keep {
		keep = len(local)
	}
	return local[:keep] + "***" + email[at:]
}

func shareReasons(err error) []string {
	var gErr *googleapi.Error
	if !errors.As(err, &gErr) {
		return nil
	}
	var out []string
	for _, e := range gErr.Errors {
		if e.Reason != "" {
			out = append(out, e.Reason)
		}
	}
	return out
}

// mapShareDriveError converts a Drive API error to a contract error.
func mapShareDriveError(err error) *ShareError {
	if err == nil {
		return nil
	}
	var se *ShareError
	if errors.As(err, &se) {
		return se
	}
	if errors.Is(err, os.ErrNotExist) {
		return newShareError(ShareErrNotFound, "Öğe bulunamadı.")
	}
	status := 0
	var gErr *googleapi.Error
	if errors.As(err, &gErr) {
		status = gErr.Code
	}
	for _, r := range shareReasons(err) {
		switch r {
		case "invalidSharingRequest":
			return newShareError(ShareErrInvalidSharingReq, "Bu adres bir Google hesabına bağlı değil; bildirim e-postası göndermeden paylaşılamaz.")
		case "publishOutNotPermitted", "shareOutNotPermitted", "shareInNotPermitted",
			"cannotShareTeamDriveTopFolderWithAnyoneOrDomains", "domainPolicy":
			return newShareError(ShareErrPolicyBlocked, "Kuruluşunuzun politikası bu paylaşıma izin vermiyor.")
		case "sharingRateLimitExceeded", "rateLimitExceeded", "userRateLimitExceeded":
			return newShareError(ShareErrRateLimited, "Çok fazla paylaşım isteği gönderildi; lütfen biraz bekleyip tekrar deneyin.")
		case "insufficientFilePermissions", "insufficientPermissions", "forbidden":
			return newShareError(ShareErrNotAllowed, "Bu öğeyi paylaşma yetkiniz yok.")
		case "notFound", "fileNotFound":
			return newShareError(ShareErrNotFound, "Öğe bulunamadı.")
		}
	}
	switch status {
	case 404:
		return newShareError(ShareErrNotFound, "Öğe bulunamadı.")
	case 429:
		return newShareError(ShareErrRateLimited, "Çok fazla paylaşım isteği gönderildi; lütfen biraz bekleyip tekrar deneyin.")
	case 403:
		return newShareError(ShareErrNotAllowed, "Bu öğeyi paylaşma yetkiniz yok.")
	}
	// Never include err text: network errors embed the full request URL
	// (addresses, message text).
	msg := "Paylaşım işlemi başarısız oldu."
	if status != 0 {
		msg = fmt.Sprintf("Paylaşım işlemi başarısız oldu (HTTP %d).", status)
	}
	if rs := shareReasons(err); len(rs) > 0 {
		msg = strings.TrimSuffix(msg, ".") + " [" + rs[0] + "]."
	}
	return newShareError(ShareErrUnknown, msg)
}

// shareDo runs one Drive call with short retries on retryable errors only and
// returns a *ShareError on failure. Retry logging carries only the error class
// and reason, never raw error text (it can embed request URLs).
func shareDo(ctx context.Context, logf shareLogger, op func() error) error {
	return shareDoAttempts(ctx, logf, shareRetryAttempts, op)
}

// shareDoOnce is shareDo without retries (non-idempotent calls).
func shareDoOnce(ctx context.Context, logf shareLogger, op func() error) error {
	return shareDoAttempts(ctx, logf, 1, op)
}

func shareDoAttempts(ctx context.Context, logf shareLogger, attempts int, op func() error) error {
	var last error
	err := gdrive.RetryWithBackoff(ctx, attempts, shareRetryInterval, nil, func() error {
		e := op()
		if e == nil {
			last = nil
			return nil
		}
		last = e
		if info := gdrive.Classify(e); info.Retryable {
			shareLog(logf, "WARNING", i18n.Tf("log_sharing_001", "Paylaşım: geçici hata (%s/%s), yeniden denenebilir", info.Class, info.Reason))
			return e
		}
		return nil // permanent: stop retrying, surface via last
	})
	if last != nil {
		return mapShareDriveError(last)
	}
	if err != nil { // context cancelled during wait
		return mapShareDriveError(err)
	}
	return nil
}

func validShareRole(role string) bool {
	return role == "reader" || role == "commenter" || role == "writer"
}

const shareFileFields = "id, name, mimeType, webViewLink, driveId, capabilities(canShare), shortcutDetails(targetId, targetMimeType)"

// resolveShareItem resolves "id:<driveId>" or a virtual path to the effective
// Drive file (a shortcut is redirected to its target). The root is refused.
func (s *GDriveFileSource) resolveShareItem(ctx context.Context, p string, logf shareLogger) (*drive.File, error) {
	srv := s.Service()
	if srv == nil {
		return nil, newShareError(ShareErrUnknown, "Google Drive servisi bağlı değil.")
	}
	norm := normalizeVirtualPath(p)
	rawID := strings.TrimPrefix(p, "id:")
	if p == "root" || p == "" || norm == "/" || (strings.HasPrefix(p, "id:") && (rawID == "" || rawID == "." || rawID == "root")) {
		return nil, newShareError(ShareErrNotAllowed, "Kök dizin paylaşılamaz.")
	}
	if isSharedWithMeRoot(p) || isSharedWithMeRoot(norm) {
		return nil, newShareError(ShareErrNotAllowed, "Sanal 'Benimle Paylaşılanlar' klasörü paylaşılamaz.")
	}

	fetch := func(id string) (*drive.File, error) {
		var f *drive.File
		err := shareDo(ctx, logf, func() error {
			var e error
			f, e = srv.Files.Get(id).Context(ctx).Fields(shareFileFields).SupportsAllDrives(true).Do()
			return e
		})
		return f, err
	}

	var f *drive.File
	// 1. Direct Drive ID
	if strings.HasPrefix(p, "id:") {
		var err error
		f, err = fetch(rawID)
		if err != nil {
			return nil, err
		}
	}
	// 2. Folder path
	var fileID string
	if f == nil {
		if id, err := s.ResolveFolderID(ctx, norm); err == nil && id != "" {
			fileID = id
		}
	}
	// 3. File path
	if f == nil && fileID == "" {
		id, _, err := s.resolveFileID(ctx, norm)
		if err != nil || id == "" {
			return nil, newShareError(ShareErrNotFound, "Öğe bulunamadı: "+p)
		}
		fileID = id
	}
	if f == nil {
		if fileID == "root" {
			return nil, newShareError(ShareErrNotAllowed, "Kök dizin paylaşılamaz.")
		}
		if fileID == SharedWithMeVirtualID {
			return nil, newShareError(ShareErrNotAllowed, "Sanal 'Benimle Paylaşılanlar' klasörü paylaşılamaz.")
		}
		var err error
		f, err = fetch(fileID)
		if err != nil {
			return nil, err
		}
	}

	// Shortcut: act on the target.
	if f.MimeType == "application/vnd.google-apps.shortcut" && f.ShortcutDetails != nil && f.ShortcutDetails.TargetId != "" {
		t, err := fetch(f.ShortcutDetails.TargetId)
		if err != nil {
			return nil, err
		}
		f = t
	}
	return f, nil
}

func fileCanShare(f *drive.File) bool {
	return f.Capabilities != nil && f.Capabilities.CanShare
}

func shareNotAllowedErr() *ShareError {
	return newShareError(ShareErrNotAllowed, "Bu öğeyi paylaşma yetkiniz yok.")
}

// ShareGetLinks returns the webViewLink of each item.
func (s *GDriveFileSource) ShareGetLinks(ctx context.Context, paths []string, logf shareLogger) ([]ShareLinkResult, error) {
	if len(paths) == 0 {
		return nil, newShareError(ShareErrNotFound, "Seçili öğe bulunamadı.")
	}
	out := make([]ShareLinkResult, 0, len(paths))
	for _, p := range paths {
		r := ShareLinkResult{Path: p}
		f, err := s.resolveShareItem(ctx, p, logf)
		if err != nil {
			r.ErrorCode, r.Error = shareErrParts(err)
		} else {
			r.Name = f.Name
			r.Link = f.WebViewLink
			if r.Link == "" {
				r.ErrorCode, r.Error = ShareErrUnknown, "Bu öğe için bağlantı alınamadı."
			}
		}
		out = append(out, r)
	}
	return out, nil
}

func (s *GDriveFileSource) shareAccountUser(ctx context.Context, logf shareLogger) (email, permID string) {
	srv := s.Service()
	if srv != nil {
		var about *drive.About
		err := shareDo(ctx, logf, func() error {
			var e error
			about, e = srv.About.Get().Context(ctx).Fields("user(emailAddress,permissionId)").Do()
			return e
		})
		if err == nil && about != nil && about.User != nil {
			email, permID = about.User.EmailAddress, about.User.PermissionId
		}
	}
	if email == "" {
		email = s.Email()
	}
	return strings.ToLower(email), permID
}

func accountDomainOf(email string) (domain string, workspace bool) {
	at := strings.LastIndex(email, "@")
	if at < 0 || at == len(email)-1 {
		return "", false
	}
	domain = strings.ToLower(email[at+1:])
	return domain, domain != "gmail.com" && domain != "googlemail.com"
}

func (s *GDriveFileSource) listSharePermissions(ctx context.Context, fileID string, logf shareLogger) ([]*drive.Permission, error) {
	srv := s.Service()
	var all []*drive.Permission
	token := ""
	for {
		var res *drive.PermissionList
		err := shareDo(ctx, logf, func() error {
			call := srv.Permissions.List(fileID).Context(ctx).
				Fields("nextPageToken, permissions(id, type, role, emailAddress, displayName, domain, deleted, allowFileDiscovery, permissionDetails(inherited, permissionType))").
				SupportsAllDrives(true).PageSize(100)
			if token != "" {
				call = call.PageToken(token)
			}
			var e error
			res, e = call.Do()
			return e
		})
		if err != nil {
			return nil, err
		}
		all = append(all, res.Permissions...)
		if res.NextPageToken == "" {
			return all, nil
		}
		token = res.NextPageToken
	}
}

// ShareGetInfo returns the sharing state of one item.
func (s *GDriveFileSource) ShareGetInfo(ctx context.Context, p string, logf shareLogger) (*ShareInfo, error) {
	f, err := s.resolveShareItem(ctx, p, logf)
	if err != nil {
		return nil, err
	}
	canShare := fileCanShare(f)
	perms, err := s.listSharePermissions(ctx, f.Id, logf)
	if err != nil {
		// A viewer cannot list permissions: show read-only info, not an error.
		if code, _ := shareErrParts(err); code != ShareErrNotAllowed {
			return nil, err
		}
		perms = nil
		canShare = false
	}
	myEmail, myPermID := s.shareAccountUser(ctx, logf)
	domain, workspace := accountDomainOf(myEmail)

	info := &ShareInfo{
		DriveID:            f.Id,
		Name:               f.Name,
		IsDir:              f.MimeType == FolderMimeType,
		MimeType:           f.MimeType,
		WebViewLink:        f.WebViewLink,
		CanShare:           canShare,
		IsSharedDriveItem:  f.DriveId != "",
		AccountDomain:      domain,
		AccountIsWorkspace: workspace,
		GeneralAccess:      ShareGeneralAccess{Type: "restricted"},
		Permissions:        []SharePermission{},
	}

	var anyone, dom *drive.Permission
	for _, pm := range perms {
		if pm.Deleted {
			continue
		}
		switch pm.Type {
		case "anyone":
			if anyone == nil {
				anyone = pm
			}
		case "domain":
			if dom == nil {
				dom = pm
			}
		case "user", "group":
			sp := SharePermission{
				ID:          pm.Id,
				Type:        pm.Type,
				Role:        pm.Role,
				Email:       pm.EmailAddress,
				DisplayName: pm.DisplayName,
				Domain:      pm.Domain,
				IsOwner:     pm.Role == "owner",
			}
			sp.IsMe = (myPermID != "" && pm.Id == myPermID) ||
				(myEmail != "" && strings.EqualFold(pm.EmailAddress, myEmail))
			if len(pm.PermissionDetails) > 0 {
				sp.Inherited = true
				for _, d := range pm.PermissionDetails {
					if !d.Inherited {
						sp.Inherited = false
						break
					}
				}
			}
			sp.Editable = canShare && !sp.IsOwner && !sp.IsMe && !sp.Inherited
			info.Permissions = append(info.Permissions, sp)
		}
	}
	// Owner first, stable otherwise.
	sort.SliceStable(info.Permissions, func(i, j int) bool {
		return info.Permissions[i].IsOwner && !info.Permissions[j].IsOwner
	})
	switch {
	case anyone != nil:
		info.GeneralAccess = ShareGeneralAccess{Type: "anyone", Role: anyone.Role, PermissionID: anyone.Id, Discoverable: anyone.AllowFileDiscovery}
	case dom != nil:
		info.GeneralAccess = ShareGeneralAccess{Type: "domain", Role: dom.Role, Domain: dom.Domain, PermissionID: dom.Id, Discoverable: dom.AllowFileDiscovery}
	}
	return info, nil
}

// normalizeShareEmails trims, lowercases, de-duplicates and validates.
func normalizeShareEmails(in []string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, raw := range in {
		e := strings.ToLower(strings.TrimSpace(raw))
		if e == "" {
			continue
		}
		addr, err := mail.ParseAddress(e)
		if err != nil || addr.Address != e || !strings.Contains(e[strings.LastIndex(e, "@")+1:], ".") {
			return nil, newShareError(ShareErrInvalidEmail, "Geçersiz e-posta adresi: "+maskEmail(e))
		}
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	if len(out) == 0 {
		return nil, newShareError(ShareErrInvalidEmail, "En az bir e-posta adresi girmelisiniz.")
	}
	return out, nil
}

// ShareAddPeople grants req.Role to each e-mail on each item.
func (s *GDriveFileSource) ShareAddPeople(ctx context.Context, paths []string, req ShareAddRequest, logf shareLogger) ([]ShareOpResult, error) {
	if !validShareRole(req.Role) {
		return nil, newShareError(ShareErrInvalidRole, "Geçersiz yetki: yalnızca görüntüleyen, yorumcu veya düzenleyen seçilebilir.")
	}
	emails, err := normalizeShareEmails(req.Emails)
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, newShareError(ShareErrNotFound, "Seçili öğe bulunamadı.")
	}
	srv := s.Service()
	if srv == nil {
		return nil, newShareError(ShareErrUnknown, "Google Drive servisi bağlı değil.")
	}
	out := make([]ShareOpResult, 0, len(paths))
	for _, p := range paths {
		res := ShareOpResult{Path: p}
		f, rErr := s.resolveShareItem(ctx, p, logf)
		if rErr != nil {
			res.ErrorCode, res.Error = shareErrParts(rErr)
			out = append(out, res)
			continue
		}
		res.Name = f.Name
		if !fileCanShare(f) {
			res.ErrorCode, res.Error = ShareErrNotAllowed, shareNotAllowedErr().Msg
			out = append(out, res)
			continue
		}
		okCount := 0
		var firstErr *ShareError
		for _, e := range emails {
			perm := &drive.Permission{Type: "user", Role: req.Role, EmailAddress: e}
			cErr := shareDoOnce(ctx, logf, func() error {
				call := srv.Permissions.Create(f.Id, perm).Context(ctx).
					SupportsAllDrives(true).SendNotificationEmail(req.Notify)
				if req.Notify && req.Message != "" {
					call = call.EmailMessage(req.Message)
				}
				_, doErr := call.Do()
				return doErr
			})
			if cErr != nil {
				se := mapShareDriveError(cErr)
				if firstErr == nil {
					firstErr = se
				}
				shareLog(logf, "WARNING", i18n.Tf("log_sharing_002", "Paylaşım: kişi eklenemedi (%s, rol=%s): %s", maskEmail(e), req.Role, se.Code))
				continue
			}
			okCount++
			shareLog(logf, "INFO", i18n.Tf("log_sharing_003", "Paylaşım: kişi eklendi (%s, rol=%s)", maskEmail(e), req.Role))
		}
		switch {
		case firstErr == nil:
			res.OK = true
		case okCount > 0:
			res.ErrorCode = firstErr.Code
			res.Error = fmt.Sprintf("%d/%d kişi eklendi. %s", okCount, len(emails), firstErr.Msg)
		default:
			res.ErrorCode, res.Error = firstErr.Code, firstErr.Msg
		}
		out = append(out, res)
	}
	return out, nil
}

// ShareUpdateRole changes the role of one permission.
func (s *GDriveFileSource) ShareUpdateRole(ctx context.Context, p, permissionID, role string, logf shareLogger) error {
	if !validShareRole(role) {
		return newShareError(ShareErrInvalidRole, "Geçersiz yetki: yalnızca görüntüleyen, yorumcu veya düzenleyen seçilebilir.")
	}
	if permissionID == "" {
		return newShareError(ShareErrNotFound, "İzin bulunamadı.")
	}
	f, err := s.resolveShareItem(ctx, p, logf)
	if err != nil {
		return err
	}
	if !fileCanShare(f) {
		return shareNotAllowedErr()
	}
	srv := s.Service()
	var cur *drive.Permission
	if gErr := shareDo(ctx, logf, func() error {
		var e error
		cur, e = srv.Permissions.Get(f.Id, permissionID).Context(ctx).Fields("id, role, type, emailAddress").SupportsAllDrives(true).Do()
		return e
	}); gErr != nil {
		return gErr
	}
	if cur.Role == "owner" {
		return newShareError(ShareErrInvalidRole, "Sahibin yetkisi değiştirilemez.")
	}
	if s.isOwnPermission(ctx, cur, permissionID, logf) {
		return newShareError(ShareErrNotAllowed, "Kendi erişiminizi değiştiremezsiniz.")
	}
	if uErr := shareDo(ctx, logf, func() error {
		_, e := srv.Permissions.Update(f.Id, permissionID, &drive.Permission{Role: role}).
			Context(ctx).SupportsAllDrives(true).Do()
		return e
	}); uErr != nil {
		return uErr
	}
	shareLog(logf, "INFO", i18n.Tf("log_sharing_004", "Paylaşım: yetki güncellendi (%s -> %s)", f.Name, role))
	return nil
}

// ShareRemove deletes one permission.
func (s *GDriveFileSource) ShareRemove(ctx context.Context, p, permissionID string, logf shareLogger) error {
	if permissionID == "" {
		return newShareError(ShareErrNotFound, "İzin bulunamadı.")
	}
	f, err := s.resolveShareItem(ctx, p, logf)
	if err != nil {
		return err
	}
	if !fileCanShare(f) {
		return shareNotAllowedErr()
	}
	srv := s.Service()
	var cur *drive.Permission
	if gErr := shareDo(ctx, logf, func() error {
		var e error
		cur, e = srv.Permissions.Get(f.Id, permissionID).Context(ctx).Fields("id, role, type, emailAddress").SupportsAllDrives(true).Do()
		return e
	}); gErr != nil {
		return gErr
	}
	if cur.Role == "owner" {
		return newShareError(ShareErrNotAllowed, "Sahibin erişimi kaldırılamaz.")
	}
	if s.isOwnPermission(ctx, cur, permissionID, logf) {
		return newShareError(ShareErrNotAllowed, "Kendi erişiminizi kaldıramazsınız.")
	}
	if dErr := shareDo(ctx, logf, func() error {
		return srv.Permissions.Delete(f.Id, permissionID).Context(ctx).SupportsAllDrives(true).Do()
	}); dErr != nil && shareCodeOf(dErr) != ShareErrNotFound {
		return dErr
	}
	shareLog(logf, "INFO", i18n.Tf("log_sharing_005", "Paylaşım: erişim kaldırıldı (%s)", f.Name))
	return nil
}

// ShareSetGeneralAccess switches items between restricted / anyone / domain.
func (s *GDriveFileSource) ShareSetGeneralAccess(ctx context.Context, paths []string, accessType, role string, logf shareLogger) ([]ShareOpResult, error) {
	switch accessType {
	case "restricted":
	case "anyone", "domain":
		if !validShareRole(role) {
			return nil, newShareError(ShareErrInvalidRole, "Geçersiz yetki: yalnızca görüntüleyen, yorumcu veya düzenleyen seçilebilir.")
		}
	default:
		return nil, newShareError(ShareErrUnknown, "Geçersiz genel erişim türü.")
	}
	if len(paths) == 0 {
		return nil, newShareError(ShareErrNotFound, "Seçili öğe bulunamadı.")
	}
	srv := s.Service()
	if srv == nil {
		return nil, newShareError(ShareErrUnknown, "Google Drive servisi bağlı değil.")
	}
	var domain string
	if accessType == "domain" {
		email, _ := s.shareAccountUser(ctx, logf)
		d, ws := accountDomainOf(email)
		if !ws {
			return nil, newShareError(ShareErrInvalidSharingReq, "Alan adı paylaşımı yalnızca Google Workspace hesaplarında kullanılabilir.")
		}
		domain = d
	}

	out := make([]ShareOpResult, 0, len(paths))
	for _, p := range paths {
		res := ShareOpResult{Path: p}
		f, rErr := s.resolveShareItem(ctx, p, logf)
		if rErr != nil {
			res.ErrorCode, res.Error = shareErrParts(rErr)
			out = append(out, res)
			continue
		}
		res.Name = f.Name
		if !fileCanShare(f) {
			res.ErrorCode, res.Error = ShareErrNotAllowed, shareNotAllowedErr().Msg
			out = append(out, res)
			continue
		}
		if opErr := s.applyGeneralAccess(ctx, f, accessType, role, domain, logf); opErr != nil {
			res.ErrorCode, res.Error = shareErrParts(opErr)
		} else {
			res.OK = true
			shareLog(logf, "INFO", i18n.Tf("log_sharing_006", "Paylaşım: genel erişim '%s' ayarlandı (%s)", accessType, f.Name))
		}
		out = append(out, res)
	}
	return out, nil
}

// isOwnPermission reports whether perm belongs to the signed-in account
// (About.user.permissionId, falling back to an e-mail match).
func (s *GDriveFileSource) isOwnPermission(ctx context.Context, perm *drive.Permission, permissionID string, logf shareLogger) bool {
	email, myID := s.shareAccountUser(ctx, logf)
	if myID != "" && (permissionID == myID || perm.Id == myID) {
		return true
	}
	return email != "" && perm.EmailAddress != "" && strings.EqualFold(perm.EmailAddress, email)
}

// permFullyInherited reports whether every permissionDetails entry is inherited.
func permFullyInherited(pm *drive.Permission) bool {
	if len(pm.PermissionDetails) == 0 {
		return false
	}
	for _, d := range pm.PermissionDetails {
		if !d.Inherited {
			return false
		}
	}
	return true
}

func shareCodeOf(e error) string {
	c, _ := shareErrParts(e)
	return c
}

func isInheritedErr(e error) bool {
	se, ok := e.(*ShareError)
	return ok && se.Code == ShareErrNotAllowed && se.Msg == errInheritedAccess().Msg
}

func errInheritedAccess() *ShareError {
	return newShareError(ShareErrNotAllowed, "Bu erişim üst klasörden veya ortak drive'dan devralındığı için burada değiştirilemez; değişikliği üst klasörde veya ortak drive'da yapın.")
}

// applyGeneralAccess moves an item to restricted / anyone / domain. Changes
// that narrow access delete the broader permissions first (fail closed);
// widening creates/updates first. Inherited permissions are never touched.
func (s *GDriveFileSource) applyGeneralAccess(ctx context.Context, f *drive.File, accessType, role, domain string, logf shareLogger) error {
	srv := s.Service()
	perms, err := s.listSharePermissions(ctx, f.Id, logf)
	if err != nil {
		return err
	}
	var anyone, ownDom, otherDom []*drive.Permission
	for _, pm := range perms {
		if pm.Deleted {
			continue
		}
		switch pm.Type {
		case "anyone":
			anyone = append(anyone, pm)
		case "domain":
			if domain != "" && strings.EqualFold(pm.Domain, domain) {
				ownDom = append(ownDom, pm)
			} else {
				otherDom = append(otherDom, pm)
			}
		}
	}

	stillShared := func(what string) *ShareError {
		return newShareError(ShareErrUnknown, "Erişim kısıtlanamadı: öğe hâlâ "+what+" paylaşılıyor. Lütfen tekrar deneyin.")
	}
	// del deletes one permission; a 404 means it is already gone (success).
	del := func(id string) error {
		e := shareDo(ctx, logf, func() error {
			return srv.Permissions.Delete(f.Id, id).Context(ctx).SupportsAllDrives(true).Do()
		})
		if e != nil {
			if c, _ := shareErrParts(e); c == ShareErrNotFound {
				return nil
			}
		}
		return e
	}
	// remove deletes the non-inherited permissions in list. Inherited ones
	// cannot be removed here: that yields not_allowed. what describes the
	// access that remains if a delete fails.
	remove := func(list []*drive.Permission, what string) error {
		var inherited bool
		for _, pm := range list {
			if permFullyInherited(pm) {
				inherited = true
				continue
			}
			if e := del(pm.Id); e != nil {
				se := stillShared(what)
				if c, _ := shareErrParts(e); c == ShareErrNotAllowed || c == ShareErrPolicyBlocked || c == ShareErrRateLimited {
					se.Code = c
				}
				return se
			}
		}
		if inherited {
			return errInheritedAccess()
		}
		return nil
	}
	create := func(want *drive.Permission) error {
		want.AllowFileDiscovery = false
		want.ForceSendFields = []string{"AllowFileDiscovery"}
		return shareDoOnce(ctx, logf, func() error {
			_, e := srv.Permissions.Create(f.Id, want).Context(ctx).SupportsAllDrives(true).SendNotificationEmail(false).Do()
			return e
		})
	}
	// upsert reuses a permission (update role) unless it is discoverable
	// (update cannot change that: delete and recreate) or inherited.
	upsert := func(existing []*drive.Permission, want *drive.Permission, what string) error {
		for _, pm := range existing {
			if permFullyInherited(pm) {
				continue
			}
			if pm.AllowFileDiscovery {
				if e := del(pm.Id); e != nil {
					return e
				}
				continue
			}
			id := pm.Id
			return shareDo(ctx, logf, func() error {
				_, e := srv.Permissions.Update(f.Id, id, &drive.Permission{Role: want.Role}).
					Context(ctx).SupportsAllDrives(true).Do()
				return e
			})
		}
		for _, pm := range existing {
			if permFullyInherited(pm) {
				if pm.Role == want.Role {
					return nil // inherited access already matches
				}
				return errInheritedAccess()
			}
		}
		return create(want)
	}

	switch accessType {
	case "restricted":
		// Try every list so one inherited permission does not block the rest.
		var first error
		for _, l := range []struct {
			list []*drive.Permission
			what string
		}{{anyone, "bağlantıyla"}, {ownDom, "alan adıyla"}, {otherDom, "alan adıyla"}} {
			if e := remove(l.list, l.what); e != nil && first == nil {
				first = e
			}
		}
		return first
	case "anyone":
		if e := upsert(anyone, &drive.Permission{Type: "anyone", Role: role}, "bağlantıyla"); e != nil {
			return e
		}
		// Link access already includes an inherited domain grant: ignore the
		// inherited-only outcome, but report real delete failures.
		for _, l := range [][]*drive.Permission{ownDom, otherDom} {
			if e := remove(l, "alan adıyla"); e != nil && !isInheritedErr(e) {
				return e
			}
		}
		return nil
	default: // domain: narrows from anyone
		if e := remove(anyone, "bağlantıyla"); e != nil {
			return e
		}
		if e := upsert(ownDom, &drive.Permission{Type: "domain", Domain: domain, Role: role}, "alan adıyla"); e != nil {
			return e
		}
		return remove(otherDom, "alan adıyla")
	}
}
