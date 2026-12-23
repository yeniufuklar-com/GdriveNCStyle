package ncommander

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gdrive_mirror_wails/pkg/gdrive"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
)

const FolderMimeType = "application/vnd.google-apps.folder"

const (
	SharedWithMeVirtualID   = gdrive.SharedWithMeFolderID
	SharedWithMeVirtualPath = "/__shared_with_me__"
	SharedWithMeDisplayName = "Benimle Paylaşılanlar"
)

func isSharedWithMeRoot(p string) bool {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, "id:") {
		rawID := strings.TrimSpace(strings.TrimPrefix(trimmed, "id:"))
		rawID = strings.Trim(rawID, "/\\")
		return rawID == SharedWithMeVirtualID
	}
	if trimmed == SharedWithMeVirtualID {
		return true
	}
	return normalizeVirtualPath(trimmed) == SharedWithMeVirtualPath
}

func sharedWithMeVirtualEntry() FileEntry {
	return FileEntry{
		Name:        SharedWithMeDisplayName,
		FullPath:    SharedWithMeVirtualPath,
		IsDir:       true,
		IsVirtual:   true,
		SizeDisplay: FormatSizeDisplay(0, true),
		TypeLabel:   "Google Drive Klasörü",
		DriveID:     SharedWithMeVirtualID,
		MimeType:    FolderMimeType,
	}
}

var ErrSourceCleanupFailed = errors.New("kaynak dosya kopyalandı ancak silinemedi")
var ErrAmbiguous = errors.New("büyük/küçük harf duyarsız aramada birden fazla dosya bulundu")


// callGroup implements lightweight singleflight request coalescing with context-awareness
type callGroup struct {
	mu sync.Mutex
	m  map[string]*call
}

type call struct {
	done chan struct{}
	val  any
	err  error
}

func (g *callGroup) Do(ctx context.Context, key string, fn func() (any, error)) (any, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	g.mu.Lock()
	if g.m == nil {
		g.m = make(map[string]*call)
	}
	if c, ok := g.m[key]; ok {
		g.mu.Unlock()
		select {
		case <-c.done:
			// If leader canceled but waiter's context is not canceled, retry as new leader
			if c.err != nil && (errors.Is(c.err, context.Canceled) || errors.Is(c.err, context.DeadlineExceeded)) && ctx.Err() == nil {
				return g.Do(ctx, key, fn)
			}
			return c.val, c.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	c := &call{
		done: make(chan struct{}),
	}
	g.m[key] = c
	g.mu.Unlock()

	func() {
		defer func() {
			if r := recover(); r != nil {
				c.err = fmt.Errorf("singleflight panic: %v", r)
			}
			g.mu.Lock()
			if g.m[key] == c {
				delete(g.m, key)
			}
			close(c.done)
			g.mu.Unlock()
		}()
		c.val, c.err = fn()
	}()

	return c.val, c.err
}

type FileReservationState int

const (
	ReservationNone FileReservationState = iota
	ReservationPending
	ReservationCommitted
)

type cachedFileItem struct {
	id          string
	name        string
	isDir       bool
	size        int64
	modTime     *time.Time
	md5Checksum string
	mimeType    string
	sharedBy    string
	state       FileReservationState
}

type folderIndexEntry struct {
	folderID      string
	authoritative bool
	updatedAt     time.Time
	// wallAt (WP6) is updatedAt on the wall clock: the time of the listing
	// (or creation) the authoritative index reflects, compared with the
	// shared folder resolver's entries (s.now may be a fake clock in tests).
	wallAt time.Time
	// pinGen (WP5): job-scope generation this entry is pinned to. While that
	// scope is active the entry does not expire (see indexFreshLocked). Atomic
	// so a reader holding only cacheMu.RLock can pin an entry it uses.
	pinGen atomic.Uint64
	files  map[string]*cachedFileItem // key: exact name (and exact virtual displayName)
	dirs   map[string]*cachedFileItem // key: exact name
}

// GDriveFileSource implements FileSource for Google Drive using official Drive API
type folderCacheEntry struct {
	id        string
	expiresAt time.Time
	pinGen    uint64 // WP5: job-scope generation (0 = not pinned)
}

// driveIndexTTL is how long a folder ID / authoritative folder index entry is
// trusted outside a transfer job (idle browsing). Inside a job scope, entries
// the job uses or creates do not expire (WP5, plan F2).
const driveIndexTTL = 10 * time.Minute

type GDriveFileSource struct {
	srv             *drive.Service
	accountID       string
	email           string
	rootFolderID    string
	singleFileID    string
	resourceKey     string
	serviceResolver func() (*drive.Service, string, string)
	folderIDCache   map[string]folderCacheEntry
	folderIndices   map[string]*folderIndexEntry
	sf              callGroup
	cacheMu         sync.RWMutex
	// now is the clock used for cache expiry (nil = time.Now); tests inject a
	// fake clock.
	now func() time.Time
	// Job scope (WP5), guarded by cacheMu: jobRefs counts active scopes,
	// jobGen identifies the current run of overlapping scopes (bumped when the
	// first scope begins, so pins from an earlier job never count again).
	jobRefs int
	jobGen  uint64
	// uploadConcurrencyHint: eşzamanlı yükleme işçi sayısı ipucu (0 = varsayılan 8).
	uploadConcurrencyHint atomic.Int32
}

// ScopedGDriveOptions configures a GDriveFileSource rooted at a specific shared
// folder or wrapping a single shared file, optionally bound dynamically to a
// live Google Drive account service.
type ScopedGDriveOptions struct {
	RootFolderID    string
	SingleFileID    string
	ResourceKey     string
	AccountID       string
	Email           string
	ServiceResolver func() (*drive.Service, string, string)
}

func NewGDriveFileSource(srv *drive.Service) *GDriveFileSource {
	return &GDriveFileSource{
		srv:           srv,
		folderIDCache: make(map[string]folderCacheEntry),
		folderIndices: make(map[string]*folderIndexEntry),
	}
}

func NewGDriveFileSourceWithAccount(srv *drive.Service, accountID, email string) *GDriveFileSource {
	return &GDriveFileSource{
		srv:           srv,
		accountID:     accountID,
		email:         email,
		folderIDCache: make(map[string]folderCacheEntry),
		folderIndices: make(map[string]*folderIndexEntry),
	}
}

// NewScopedGDriveFileSource constructs a GDriveFileSource scoped to a shared
// folder (RootFolderID) or a single shared file (SingleFileID).
func NewScopedGDriveFileSource(srv *drive.Service, opts ScopedGDriveOptions) *GDriveFileSource {
	return &GDriveFileSource{
		srv:             srv,
		accountID:       strings.TrimSpace(opts.AccountID),
		email:           strings.TrimSpace(opts.Email),
		rootFolderID:    strings.TrimSpace(opts.RootFolderID),
		singleFileID:    strings.TrimSpace(opts.SingleFileID),
		resourceKey:     strings.TrimSpace(opts.ResourceKey),
		serviceResolver: opts.ServiceResolver,
		folderIDCache:   make(map[string]folderCacheEntry),
		folderIndices:   make(map[string]*folderIndexEntry),
	}
}

func (s *GDriveFileSource) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// activeJobGenLocked returns the generation of the active job scope, or 0 if
// no job scope is active. Caller holds cacheMu (read or write).
func (s *GDriveFileSource) activeJobGenLocked() uint64 {
	if s.jobRefs > 0 {
		return s.jobGen
	}
	return 0
}

// indexFreshLocked reports whether idx may be trusted without asking Drive:
// it is pinned to the active job scope, or younger than driveIndexTTL. A
// fresh entry read during a job scope is pinned to it, so it stays usable for
// the rest of the job. Caller holds cacheMu (read or write).
func (s *GDriveFileSource) indexFreshLocked(idx *folderIndexEntry) bool {
	if idx == nil {
		return false
	}
	gen := s.activeJobGenLocked()
	if gen != 0 && idx.pinGen.Load() == gen {
		return true
	}
	if s.clock().Sub(idx.updatedAt) >= driveIndexTTL {
		return false
	}
	if gen != 0 {
		idx.pinGen.Store(gen)
	}
	return true
}

// touchIndexLocked stamps idx as refreshed now (and pins it to the active
// job scope, if any). wallAt is the wall-clock time the content of idx is
// known to be complete AS OF: taken BEFORE the first files.list page (or
// before the create of a new folder), so a folder another engine creates
// while the listing is in flight is newer than wallAt (WP6 shared resolver).
// Caller holds cacheMu for writing.
func (s *GDriveFileSource) touchIndexLocked(idx *folderIndexEntry, wallAt time.Time) {
	idx.updatedAt = s.clock()
	if wallAt.IsZero() {
		wallAt = time.Now()
	}
	idx.wallAt = wallAt
	idx.pinGen.Store(s.activeJobGenLocked())
}

// newFolderCacheEntryLocked builds a folder ID cache entry valid for
// driveIndexTTL (and pinned to the active job scope, if any).
func (s *GDriveFileSource) newFolderCacheEntryLocked(id string) folderCacheEntry {
	return folderCacheEntry{id: id, expiresAt: s.clock().Add(driveIndexTTL), pinGen: s.activeJobGenLocked()}
}

// BeginJobScope implements JobScopedCache (WP5): until the returned function
// is called, folder IDs and folder indices this source uses or creates do not
// expire, so a long transfer job never re-lists folders it already knows
// (including the folders it created itself). Idle browsing keeps the
// driveIndexTTL expiry. Scopes may overlap (e.g. the same account as source
// and target); the returned function is idempotent.
func (s *GDriveFileSource) BeginJobScope() (end func()) {
	s.cacheMu.Lock()
	if s.jobRefs == 0 {
		s.jobGen++ // new run of scopes: pins of an earlier job do not count
	}
	s.jobRefs++
	s.cacheMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.cacheMu.Lock()
			s.jobRefs--
			s.cacheMu.Unlock()
		})
	}
}

var _ JobScopedCache = (*GDriveFileSource)(nil)

func (s *GDriveFileSource) effectiveRootID() string {
	if s.rootFolderID != "" {
		return s.rootFolderID
	}
	return "root"
}

func (s *GDriveFileSource) isScopedLink() bool {
	return s.rootFolderID != "" || s.singleFileID != ""
}

func (s *GDriveFileSource) isSingleFileLink() bool {
	return s.singleFileID != ""
}

func (s *GDriveFileSource) isRootFolderID(id string) bool {
	if id == "" || id == "root" {
		return true
	}
	return s.rootFolderID != "" && id == s.rootFolderID
}

func (s *GDriveFileSource) resourceKeyHeaderValue() string {
	if s.resourceKey == "" {
		return ""
	}
	targetID := s.singleFileID
	if targetID == "" {
		targetID = s.rootFolderID
	}
	if targetID == "" {
		return ""
	}
	return targetID + "/" + s.resourceKey
}

func (s *GDriveFileSource) applyResourceKeys(h http.Header) {
	if h == nil {
		return
	}
	if hdr := s.resourceKeyHeaderValue(); hdr != "" {
		h.Set("X-Goog-Drive-Resource-Keys", hdr)
	}
}

func (s *GDriveFileSource) AccountID() string {
	if s.serviceResolver != nil {
		if _, accID, _ := s.serviceResolver(); accID != "" {
			return accID
		}
	}
	s.cacheMu.RLock()
	defer s.cacheMu.RUnlock()
	return s.accountID
}

func (s *GDriveFileSource) Email() string {
	if s.serviceResolver != nil {
		if _, _, email := s.serviceResolver(); email != "" {
			return email
		}
	}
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
	if s.serviceResolver != nil {
		if srv, _, _ := s.serviceResolver(); srv != nil {
			return srv
		}
	}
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
	s.folderIndices = make(map[string]*folderIndexEntry)
}

func (s *GDriveFileSource) SetFolderCache(virtualPath string, id string, ttl time.Duration) {
	if id == "" {
		return
	}
	norm := normalizeVirtualPath(virtualPath)
	if ttl <= 0 {
		ttl = driveIndexTTL
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	s.folderIDCache[norm] = folderCacheEntry{
		id:        id,
		expiresAt: s.clock().Add(ttl),
		pinGen:    s.activeJobGenLocked(),
	}
}

func (s *GDriveFileSource) GetFolderCache(virtualPath string) (string, bool) {
	norm := normalizeVirtualPath(virtualPath)
	s.cacheMu.RLock()
	entry, exists := s.folderIDCache[norm]
	gen := s.activeJobGenLocked()
	expired := exists && !(gen != 0 && entry.pinGen == gen) && s.clock().After(entry.expiresAt)
	s.cacheMu.RUnlock()
	if !exists {
		return "", false
	}
	if expired {
		s.cacheMu.Lock()
		if cur, ok := s.folderIDCache[norm]; ok && cur == entry {
			delete(s.folderIDCache, norm)
		}
		s.cacheMu.Unlock()
		return "", false
	}
	if gen != 0 && entry.pinGen != gen {
		// WP5: an entry used while a job is active is pinned to that job.
		s.cacheMu.Lock()
		if cur, ok := s.folderIDCache[norm]; ok && cur.id == entry.id && s.activeJobGenLocked() == gen {
			cur.pinGen = gen
			s.folderIDCache[norm] = cur
		}
		s.cacheMu.Unlock()
	}
	return entry.id, true
}

func (s *GDriveFileSource) initAuthoritativeFolder(virtualPath string, folderID string) {
	s.initAuthoritativeFolderAt(virtualPath, folderID, time.Now())
}

// initAuthoritativeFolderAt marks a folder this source just created as
// authoritative and empty as of createStart (the wall-clock time before its
// create was sent; see touchIndexLocked).
func (s *GDriveFileSource) initAuthoritativeFolderAt(virtualPath string, folderID string, createStart time.Time) {
	norm := normalizeVirtualPath(virtualPath)
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	idx := &folderIndexEntry{
		folderID:      folderID,
		authoritative: true,
		files:         make(map[string]*cachedFileItem),
		dirs:          make(map[string]*cachedFileItem),
	}
	s.touchIndexLocked(idx, createStart)
	s.folderIndices[norm] = idx
}

func (s *GDriveFileSource) getFolderIndex(virtualPath string) (*folderIndexEntry, bool) {
	norm := normalizeVirtualPath(virtualPath)
	s.cacheMu.RLock()
	defer s.cacheMu.RUnlock()
	entry, exists := s.folderIndices[norm]
	return entry, exists
}

func (s *GDriveFileSource) getFileFromIndex(parentVirtualPath, baseName string) (*cachedFileItem, bool) {
	norm := normalizeVirtualPath(parentVirtualPath)
	s.cacheMu.RLock()
	defer s.cacheMu.RUnlock()
	idx, ok := s.folderIndices[norm]
	if !ok || idx == nil || !idx.authoritative || !s.indexFreshLocked(idx) {
		return nil, false
	}
	item, found := idx.files[baseName]
	if !found || item == nil || item.state != ReservationCommitted {
		return nil, false
	}
	return item, true
}

// ReserveName implements the NameReserver interface for GDriveFileSource.
func (s *GDriveFileSource) ReserveName(dir, name string) (bool, func()) {
	return s.reserveFileInIndex(dir, name)
}

func (s *GDriveFileSource) reserveFileInIndex(parentVirtualPath, baseName string) (bool, func()) {
	norm := normalizeVirtualPath(parentVirtualPath)
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()

	idx, ok := s.folderIndices[norm]
	if !ok || idx == nil {
		idx = &folderIndexEntry{
			authoritative: false,
			files:         make(map[string]*cachedFileItem),
			dirs:          make(map[string]*cachedFileItem),
		}
		s.folderIndices[norm] = idx
	}

	if existing, found := idx.files[baseName]; found && existing != nil {
		if existing.state == ReservationPending || existing.state == ReservationCommitted {
			return false, nil
		}
	}

	idx.files[baseName] = &cachedFileItem{
		name:  baseName,
		state: ReservationPending,
	}

	cleanup := func() {
		s.cacheMu.Lock()
		defer s.cacheMu.Unlock()
		if cur, ok := idx.files[baseName]; ok && cur != nil && cur.state == ReservationPending {
			delete(idx.files, baseName)
		}
	}
	return true, cleanup
}

func sharerEmailForFileWithSelf(f *drive.File, selfEmail string) string {
	email := gdrive.ExtractSharerEmail(f)
	if email == "" {
		return ""
	}
	if self := strings.TrimSpace(selfEmail); self != "" && strings.EqualFold(email, self) {
		return ""
	}
	return email
}

func (s *GDriveFileSource) sharerEmailForFile(f *drive.File) string {
	return sharerEmailForFileWithSelf(f, s.Email())
}

func (s *GDriveFileSource) sharerEmailForFileLocked(f *drive.File) string {
	return sharerEmailForFileWithSelf(f, s.email)
}

func (s *GDriveFileSource) commitFileInIndexLocked(parentVirtualPath string, idx *folderIndexEntry, f *drive.File) {
	if f == nil || idx == nil {
		return
	}
	if idx.files == nil {
		idx.files = make(map[string]*cachedFileItem)
	}
	if idx.dirs == nil {
		idx.dirs = make(map[string]*cachedFileItem)
	}
	dispName := getVirtualDisplayName(f.Name, f.MimeType)

	var modTime *time.Time
	if f.ModifiedTime != "" {
		if t, err := time.Parse(time.RFC3339, f.ModifiedTime); err == nil {
			utc := t.UTC()
			modTime = &utc
		}
	}

	cached := &cachedFileItem{
		id:          f.Id,
		name:        f.Name,
		isDir:       f.MimeType == FolderMimeType,
		size:        f.Size,
		modTime:     modTime,
		md5Checksum: f.Md5Checksum,
		mimeType:    f.MimeType,
		sharedBy:    s.sharerEmailForFileLocked(f),
		state:       ReservationCommitted,
	}

	if cached.isDir {
		idx.dirs[f.Name] = cached
		if cur, exists := idx.files[f.Name]; !exists || cur.isDir {
			idx.files[f.Name] = cached
		}
	} else {
		idx.files[f.Name] = cached
		if dispName != f.Name {
			idx.files[dispName] = cached
		}
	}
}

func (s *GDriveFileSource) commitFileInIndex(parentVirtualPath string, f *drive.File) {
	if f == nil {
		return
	}
	resolvedEmail := s.Email()
	norm := normalizeVirtualPath(parentVirtualPath)
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if resolvedEmail != "" && s.email != resolvedEmail {
		s.email = resolvedEmail
	}

	idx, ok := s.folderIndices[norm]
	if !ok || idx == nil {
		idx = &folderIndexEntry{
			authoritative: false,
			files:         make(map[string]*cachedFileItem),
			dirs:          make(map[string]*cachedFileItem),
		}
		s.folderIndices[norm] = idx
	}

	s.commitFileInIndexLocked(parentVirtualPath, idx, f)
}

func (s *GDriveFileSource) removeFileFromIndex(parentVirtualPath, baseName string) {
	norm := normalizeVirtualPath(parentVirtualPath)
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if idx, ok := s.folderIndices[norm]; ok && idx != nil {
		if item, ok := idx.files[baseName]; ok && item != nil {
			delete(idx.files, item.name)
			disp := getVirtualDisplayName(item.name, item.mimeType)
			delete(idx.files, disp)
		}
		delete(idx.files, baseName)
		if idx.dirs != nil {
			if item, ok := idx.dirs[baseName]; ok && item != nil {
				delete(idx.dirs, item.name)
			}
			delete(idx.dirs, baseName)
		}
	}
}

// forgetID drops exactly the item with this ID from the folder indices (and a
// folder's own cache entries); a same-named item stays.
func (s *GDriveFileSource) forgetID(ctx context.Context, id string, meta *drive.File) {
	drop := func(idx *folderIndexEntry) {
		if idx == nil || meta == nil {
			return
		}
		for _, name := range []string{meta.Name, getVirtualDisplayName(meta.Name, meta.MimeType)} {
			for _, items := range []map[string]*cachedFileItem{idx.files, idx.dirs} {
				if it := items[name]; it != nil && it.id == id {
					delete(items, name)
				}
			}
		}
	}
	var folders []string
	s.cacheMu.Lock()
	if listed := listedSource(ctx, id); listed != nil && !listed.IsDir && !strings.HasPrefix(listed.FullPath, "id:") {
		drop(s.folderIndices[path.Dir(normalizeVirtualPath(listed.FullPath))])
	} else {
		for p, idx := range s.folderIndices {
			drop(idx)
			if idx != nil && idx.folderID == id {
				folders = append(folders, p)
			}
		}
		for p, e := range s.folderIDCache {
			if e.id == id {
				folders = append(folders, p)
			}
		}
	}
	s.cacheMu.Unlock()
	for _, p := range folders {
		s.invalidateFolderIfID(p, id)
	}
}

// onlyItemAt asks Drive whether the listed file is still the only item with
// its name in its folder.
func (s *GDriveFileSource) onlyItemAt(ctx context.Context, listed *FileEntry) (bool, error) {
	srv := s.Service()
	if srv == nil {
		return false, fmt.Errorf("Google Drive servisi bağlı değil")
	}
	if s.isSingleFileLink() {
		return true, nil
	}
	parentID := listed.driveParentID
	if parentID == "" {
		var err error
		if parentID, err = s.ResolveFolderID(ctx, path.Dir(normalizeVirtualPath(listed.FullPath))); err != nil {
			return false, err
		}
	}
	name := gdrive.EscapeDriveQueryLiteral(driveFileOf(listed).Name)
	q := fmt.Sprintf("'%s' in parents and name = '%s' and trashed = false", parentID, name)
	if parentID == SharedWithMeVirtualID {
		q = fmt.Sprintf("sharedWithMe = true and name = '%s' and trashed = false", name)
	}
	call := srv.Files.List().Context(ctx).Q(q).Fields("files(id, name)").SupportsAllDrives(true).IncludeItemsFromAllDrives(true).PageSize(100)
	s.applyResourceKeys(call.Header())
	res, err := call.Do()
	if err != nil {
		return false, err
	}
	n, found := 0, false
	for _, f := range res.Files {
		if f.Name == driveFileOf(listed).Name {
			n++
			found = found || f.Id == listed.DriveID
		}
	}
	return found && n == 1, nil
}

// matchFileInIndexLocked looks up baseName in idx.files prioritizing exact match,
// then falls back to case-insensitive match (returning ErrAmbiguous if >1 match found).
func matchFileInIndexLocked(idx *folderIndexEntry, baseName string) (*cachedFileItem, error) {
	if idx == nil || idx.files == nil {
		return nil, os.ErrNotExist
	}

	// 1. Exact match priority
	if item, found := idx.files[baseName]; found && item != nil && item.state == ReservationCommitted {
		return item, nil
	}

	// 2. Case-insensitive fallback
	var matchedItem *cachedFileItem
	matchCount := 0
	seenIDs := make(map[string]bool)

	for _, item := range idx.files {
		if item == nil || item.state != ReservationCommitted {
			continue
		}
		if item.id != "" && seenIDs[item.id] {
			continue
		}
		dispName := getVirtualDisplayName(item.name, item.mimeType)
		if strings.EqualFold(item.name, baseName) || strings.EqualFold(dispName, baseName) {
			if item.id != "" {
				seenIDs[item.id] = true
			}
			matchedItem = item
			matchCount++
		}
	}

	if matchCount > 1 {
		return nil, ErrAmbiguous
	}
	if matchCount == 1 && matchedItem != nil {
		return matchedItem, nil
	}

	return nil, os.ErrNotExist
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
	delete(s.folderIndices, norm)
	for k := range s.folderIDCache {
		if strings.HasPrefix(k, prefix) {
			delete(s.folderIDCache, k)
		}
	}
	for k := range s.folderIndices {
		if strings.HasPrefix(k, prefix) {
			delete(s.folderIndices, k)
		}
	}
}

// invalidateFolderIfID drops the cache/index entries of virtualPath (and the
// folders below it) only while they still point at folderID; the parent's
// index entry for it is dropped under the same condition.
func (s *GDriveFileSource) invalidateFolderIfID(virtualPath, folderID string) {
	norm := normalizeVirtualPath(virtualPath)
	if norm == "/" || folderID == "" || s.isRootFolderID(folderID) {
		return
	}
	s.noteItemChanged(folderID)
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	matched := false
	if e, ok := s.folderIDCache[norm]; ok && e.id == folderID {
		delete(s.folderIDCache, norm)
		matched = true
	}
	if idx, ok := s.folderIndices[norm]; ok && idx != nil && idx.folderID == folderID {
		delete(s.folderIndices, norm)
		matched = true
	}
	if pIdx, ok := s.folderIndices[path.Dir(norm)]; ok && pIdx != nil {
		base := path.Base(norm)
		if it, ok := pIdx.dirs[base]; ok && it != nil && it.id == folderID {
			delete(pIdx.dirs, base)
			matched = true
		}
		if it, ok := pIdx.files[base]; ok && it != nil && it.id == folderID {
			delete(pIdx.files, base)
			matched = true
		}
	}
	if !matched {
		return
	}
	prefix := norm + "/"
	for k := range s.folderIDCache {
		if strings.HasPrefix(k, prefix) {
			delete(s.folderIDCache, k)
		}
	}
	for k := range s.folderIndices {
		if strings.HasPrefix(k, prefix) {
			delete(s.folderIndices, k)
		}
	}
}

func (s *GDriveFileSource) ClearFolderCache() {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	s.folderIDCache = make(map[string]folderCacheEntry)
	s.folderIndices = make(map[string]*folderIndexEntry)
}

func (s *GDriveFileSource) InvalidateCache() {
	s.ClearFolderCache()
}

// InvalidateFolderIndex drops the cached listing index for a single virtual folder
// without wiping unrelated folders (used right after a cloud relay upload so Stat
// immediately observes the newly created file).
func (s *GDriveFileSource) InvalidateFolderIndex(dirPath string) {
	norm := normalizeVirtualPath(dirPath)
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if s.folderIndices != nil {
		delete(s.folderIndices, norm)
	}
}

// ResolveRelaySourceLocation resolves the Drive parent folder ID, base file name,
// shared-with-me flag, and whether the file is a Google Workspace native document
// (Docs/Sheets/Slides) for a remote-to-remote cloud relay transfer.
func (s *GDriveFileSource) ResolveRelaySourceLocation(ctx context.Context, remotePath string) (parentFolderID string, fileName string, sharedWithMe bool, isGoogleNative bool, err error) {
	fileID, meta, err := s.resolveFileID(ctx, remotePath)
	if err != nil {
		return "", "", false, false, err
	}
	if meta == nil {
		return "", "", false, false, fmt.Errorf("Drive dosya üstverisi alınamadı: %s", remotePath)
	}
	isGoogleNative = isGoogleWorkspaceNative(meta.MimeType)
	fileName = meta.Name

	if strings.HasPrefix(remotePath, "id:") {
		srv := s.Service()
		if srv == nil {
			return "", "", false, isGoogleNative, fmt.Errorf("Google Drive servisi bağlı değil")
		}
		getCall := srv.Files.Get(fileID).Context(ctx).Fields("id, name, parents, mimeType, sharedWithMeTime").SupportsAllDrives(true)
		s.applyResourceKeys(getCall.Header())
		full, gErr := getCall.Do()
		if gErr != nil {
			return "", "", false, isGoogleNative, gErr
		}
		if full.Name != "" {
			fileName = full.Name
		}
		isGoogleNative = isGoogleWorkspaceNative(full.MimeType)
		if len(full.Parents) > 0 && strings.TrimSpace(full.Parents[0]) != "" {
			parentFolderID = full.Parents[0]
		} else if full.SharedWithMeTime != "" {
			sharedWithMe = true
		} else {
			parentFolderID = s.effectiveRootID()
		}
		return parentFolderID, fileName, sharedWithMe, isGoogleNative, nil
	}

	norm := normalizeVirtualPath(remotePath)
	parentPath := path.Dir(norm)
	if fileName == "" {
		fileName = path.Base(norm)
	}
	if strings.HasPrefix(norm, SharedWithMeVirtualPath+"/") {
		sharedWithMe = true
		if parentPath == SharedWithMeVirtualPath {
			return "", fileName, true, isGoogleNative, nil
		}
	}
	parentID, pErr := s.ResolveFolderID(ctx, parentPath)
	if pErr != nil {
		return "", "", sharedWithMe, isGoogleNative, pErr
	}
	if parentID == SharedWithMeVirtualID {
		return "", fileName, true, isGoogleNative, nil
	}
	return parentID, fileName, sharedWithMe, isGoogleNative, nil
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
	if s.isSingleFileLink() {
		return "", fmt.Errorf("tek dosya paylaşım bağlantısı bir klasör değildir: %s: %w", virtualPath, os.ErrNotExist)
	}
	if s.isScopedLink() && isSharedWithMeRoot(virtualPath) {
		return "", fmt.Errorf("paylaşılan bağlantı içinde sanal klasör desteklenmez: %s: %w", virtualPath, os.ErrNotExist)
	}
	if virtualPath == "root" || virtualPath == "/" || virtualPath == "" || virtualPath == "." || virtualPath == ".." {
		return s.effectiveRootID(), nil
	}
	if isSharedWithMeRoot(virtualPath) {
		return SharedWithMeVirtualID, nil
	}
	if strings.HasPrefix(virtualPath, "id:") {
		id := strings.TrimPrefix(virtualPath, "id:")
		if id == "" || id == "." || id == "root" {
			return s.effectiveRootID(), nil
		}
		return id, nil
	}

	norm := normalizeVirtualPath(virtualPath)
	if norm == "/" || norm == "." || norm == "" {
		return s.effectiveRootID(), nil
	}

	// 1. Direct cache check
	if id, ok := s.GetFolderCache(norm); ok && id != "" {
		return id, nil
	}
	s.cacheMu.RLock()
	if idx, ok := s.folderIndices[norm]; ok && idx != nil && idx.folderID != "" && idx.authoritative && s.indexFreshLocked(idx) {
		s.cacheMu.RUnlock()
		s.SetFolderCache(norm, idx.folderID, driveIndexTTL)
		return idx.folderID, nil
	}
	s.cacheMu.RUnlock()

	val, err := s.sf.Do(ctx, "resFolder:"+norm, func() (any, error) {
		if id, ok := s.GetFolderCache(norm); ok && id != "" {
			return id, nil
		}
		s.cacheMu.RLock()
		if idx, ok := s.folderIndices[norm]; ok && idx != nil && idx.folderID != "" && idx.authoritative && s.indexFreshLocked(idx) {
			s.cacheMu.RUnlock()
			s.SetFolderCache(norm, idx.folderID, driveIndexTTL)
			return idx.folderID, nil
		}
		s.cacheMu.RUnlock()

		segments := strings.Split(strings.TrimPrefix(norm, "/"), "/")
		parentID := s.effectiveRootID()
		currentPath := ""

		for _, seg := range segments {
			if seg == "" || seg == "." || seg == ".." {
				continue
			}
			if currentPath == "" && seg == SharedWithMeVirtualID && !s.isScopedLink() {
				currentPath = SharedWithMeVirtualPath
				parentID = SharedWithMeVirtualID
				continue
			}
			prevPath := currentPath
			if prevPath == "" {
				prevPath = "/"
			}
			currentPath = currentPath + "/" + seg

			if cachedID, exists := s.GetFolderCache(currentPath); exists && cachedID != "" {
				parentID = cachedID
				continue
			}
			s.cacheMu.RLock()
			if cIdx, exists := s.folderIndices[currentPath]; exists && cIdx != nil && cIdx.folderID != "" && cIdx.authoritative && s.indexFreshLocked(cIdx) {
				s.cacheMu.RUnlock()
				s.SetFolderCache(currentPath, cIdx.folderID, driveIndexTTL)
				parentID = cIdx.folderID
				continue
			}
			// Check if parent path has an authoritative index
			if pIdx, ok := s.folderIndices[prevPath]; ok && pIdx != nil && pIdx.authoritative && s.indexFreshLocked(pIdx) {
				if pIdx.dirs != nil {
					if item, found := pIdx.dirs[seg]; found && item != nil && item.state == ReservationCommitted {
						s.cacheMu.RUnlock()
						s.SetFolderCache(currentPath, item.id, driveIndexTTL)
						parentID = item.id
						continue
					}
				}
				if item, found := pIdx.files[seg]; found && item != nil && item.state == ReservationCommitted && item.isDir {
					s.cacheMu.RUnlock()
					s.SetFolderCache(currentPath, item.id, driveIndexTTL)
					parentID = item.id
					continue
				}
				s.cacheMu.RUnlock()
				return "", fmt.Errorf("Drive klasörü bulunamadı: %s: %w", currentPath, os.ErrNotExist)
			}
			s.cacheMu.RUnlock()

			if parentID == "" || parentID == "." {
				parentID = s.effectiveRootID()
			}

			srv := s.Service()
			if srv == nil {
				return "", fmt.Errorf("Google Drive servisi bağlı değil")
			}

			safeSeg := gdrive.EscapeDriveQueryLiteral(seg)
			var q string
			if parentID == SharedWithMeVirtualID {
				q = fmt.Sprintf("sharedWithMe = true and name = '%s' and mimeType = '%s' and trashed = false",
					safeSeg, FolderMimeType)
			} else {
				q = fmt.Sprintf("'%s' in parents and name = '%s' and mimeType = '%s' and trashed = false",
					parentID, safeSeg, FolderMimeType)
			}

			listCall := srv.Files.List().Context(ctx).Q(q).Fields("files(id, name, mimeType, ownedByMe, owners(emailAddress, displayName), sharingUser(emailAddress, displayName))").SupportsAllDrives(true).IncludeItemsFromAllDrives(true).PageSize(1)
			s.applyResourceKeys(listCall.Header())
			res, err := listCall.Do()
			if err != nil {
				return "", fmt.Errorf("Drive klasörü aranırken hata (%s): %w", seg, err)
			}
			if len(res.Files) == 0 {
				s.InvalidateFolderCache(currentPath)
				return "", fmt.Errorf("Drive klasörü bulunamadı: %s: %w", currentPath, os.ErrNotExist)
			}

			foundItem := res.Files[0]
			if foundItem.MimeType == "" {
				foundItem.MimeType = FolderMimeType
			}
			parentID = foundItem.Id
			s.SetFolderCache(currentPath, parentID, driveIndexTTL)
			s.commitFileInIndex(prevPath, foundItem)
		}

		return parentID, nil
	})

	if err != nil {
		return "", err
	}
	return val.(string), nil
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
	srv := s.Service()
	if srv == nil {
		return nil, fmt.Errorf("Google Drive servisi bağlı değil")
	}

	var entries []FileEntry
	normPath := normalizeVirtualPath(virtualPath)
	var folderID string
	var collectedFiles []*drive.File
	listStart := time.Now() // WP6: completeness time = before page 1

	if s.isSingleFileLink() {
		if normPath != "/" {
			return nil, fmt.Errorf("Drive klasörü bulunamadı: %s: %w", normPath, os.ErrNotExist)
		}
		folderID = s.singleFileID
		getCall := srv.Files.Get(s.singleFileID).
			Context(ctx).
			SupportsAllDrives(true).
			Fields("id, name, mimeType, size, modifiedTime, md5Checksum, trashed, ownedByMe, owners(emailAddress, displayName), sharingUser(emailAddress, displayName)")
		s.applyResourceKeys(getCall.Header())
		f, err := getCall.Do()
		if err != nil {
			return nil, fmt.Errorf("Drive dosya bilgisi alınamadı: %w", err)
		}
		if f != nil && !f.Trashed {
			collectedFiles = []*drive.File{f}
		}
	} else {
		var err error
		folderID, err = s.ResolveFolderID(ctx, virtualPath)
		if err != nil {
			return nil, err
		}
		if folderID == "" || folderID == "." {
			folderID = s.effectiveRootID()
		}
		if isSharedWithMeRoot(virtualPath) || folderID == SharedWithMeVirtualID {
			if s.isScopedLink() {
				return nil, fmt.Errorf("paylaşılan bağlantı içinde sanal klasör desteklenmez: %s: %w", virtualPath, os.ErrNotExist)
			}
			normPath = SharedWithMeVirtualPath
		}

		pageToken := ""
		for {
			q := fmt.Sprintf("'%s' in parents and trashed = false", folderID)
			if folderID == SharedWithMeVirtualID {
				q = "sharedWithMe = true and trashed = false"
			}
			call := srv.Files.List().Context(ctx).
				Q(q).
				Fields("nextPageToken, files(id, name, mimeType, size, modifiedTime, md5Checksum, ownedByMe, owners(emailAddress, displayName), sharingUser(emailAddress, displayName))").
				SupportsAllDrives(true).
				IncludeItemsFromAllDrives(true).
				PageSize(1000)
			if pageToken != "" {
				call = call.PageToken(pageToken)
			}
			s.applyResourceKeys(call.Header())

			res, err := call.Do()
			if err != nil {
				return nil, fmt.Errorf("Drive listeleme hatası: %w", err)
			}

			collectedFiles = append(collectedFiles, res.Files...)

			if res.NextPageToken == "" {
				break
			}
			pageToken = res.NextPageToken
		}
	}

	resolvedEmail := s.Email()
	// Commit authoritative folder index atomically ONLY after all pages succeeded without error
	s.cacheMu.Lock()
	if resolvedEmail != "" && s.email != resolvedEmail {
		s.email = resolvedEmail
	}
	curIdx, exists := s.folderIndices[normPath]
	if !exists || curIdx == nil {
		curIdx = &folderIndexEntry{
			folderID:      folderID,
			authoritative: true,
			files:         make(map[string]*cachedFileItem),
			dirs:          make(map[string]*cachedFileItem),
		}
		s.touchIndexLocked(curIdx, listStart)
		s.folderIndices[normPath] = curIdx
	} else {
		curIdx.authoritative = true
		s.touchIndexLocked(curIdx, listStart)
		if curIdx.folderID == "" {
			curIdx.folderID = folderID
		}
		// Reset stale items while preserving any in-flight ReservationPending items
		preservedFiles := make(map[string]*cachedFileItem)
		for k, v := range curIdx.files {
			if v != nil && v.state == ReservationPending {
				preservedFiles[k] = v
			}
		}
		curIdx.files = preservedFiles
		curIdx.dirs = make(map[string]*cachedFileItem)
	}

	for _, f := range collectedFiles {
		if f.Name == "" || f.Name == "." || f.Name == ".." {
			continue
		}
		s.commitFileInIndexLocked(normPath, curIdx, f)

		isDir := f.MimeType == FolderMimeType
		displayName := getVirtualDisplayName(f.Name, f.MimeType)
		fullPath := path.Join(normPath, displayName)
		if normPath == "/" {
			fullPath = "/" + displayName
		}

		if isDir && f.Id != "" {
			s.folderIDCache[fullPath] = s.newFolderCacheEntryLocked(f.Id)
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
			SharedBy:    s.sharerEmailForFileLocked(f),

			driveName: f.Name, driveParentID: folderID,
		})
	}
	s.cacheMu.Unlock()

	if normPath == "/" && !s.isScopedLink() {
		entries = append([]FileEntry{sharedWithMeVirtualEntry()}, entries...)
	}

	return entries, nil
}

func (s *GDriveFileSource) resolveFileID(ctx context.Context, remotePath string) (string, *drive.File, error) {
	if isSharedWithMeRoot(remotePath) {
		return "", nil, fmt.Errorf("sanal 'Benimle Paylaşılanlar' klasörü dosya olarak çözümlenemez: %w", os.ErrNotExist)
	}

	srv := s.Service()

	if strings.HasPrefix(remotePath, "id:") {
		if srv == nil {
			return "", nil, fmt.Errorf("Google Drive servisi bağlı değil")
		}
		rawID := strings.TrimPrefix(remotePath, "id:")
		if s.isSingleFileLink() && rawID != s.singleFileID {
			return "", nil, fmt.Errorf("Drive dosyası bulunamadı (id:%s): %w", rawID, os.ErrNotExist)
		}
		if listed := listedSource(ctx, rawID); listed != nil {
			return rawID, driveFileOf(listed), nil
		}
		getCall := srv.Files.Get(rawID).Context(ctx).Fields("id, name, mimeType, size, modifiedTime, md5Checksum, ownedByMe, owners(emailAddress, displayName), sharingUser(emailAddress, displayName)").SupportsAllDrives(true)
		s.applyResourceKeys(getCall.Header())
		f, err := getCall.Do()
		if err != nil {
			if gErr, ok := err.(*googleapi.Error); ok && gErr.Code == 404 {
				return "", nil, fmt.Errorf("Drive dosyası bulunamadı (id:%s): %w", rawID, os.ErrNotExist)
			}
			return "", nil, err
		}
		return f.Id, f, nil
	}

	norm := normalizeVirtualPath(remotePath)
	parentPath := path.Dir(norm)
	baseName := path.Base(norm)

	if s.isSingleFileLink() {
		if norm == "/" || parentPath != "/" {
			return "", nil, fmt.Errorf("Drive üzerinde dosya bulunamadı (%s): %w", baseName, os.ErrNotExist)
		}
	}

	// 1. In-memory Authoritative Folder Index Check (0 ms Fast-Path)
	s.cacheMu.RLock()
	idx, hasIdx := s.folderIndices[parentPath]
	if hasIdx && idx != nil && idx.authoritative && s.indexFreshLocked(idx) {
		item, mErr := matchFileInIndexLocked(idx, baseName)
		if mErr == nil && item != nil {
			fMeta := &drive.File{
				Id:          item.id,
				Name:        item.name,
				Size:        item.size,
				Md5Checksum: item.md5Checksum,
				MimeType:    item.mimeType,
			}
			if item.sharedBy != "" {
				fMeta.SharingUser = &drive.User{EmailAddress: item.sharedBy}
			}
			if item.modTime != nil {
				fMeta.ModifiedTime = item.modTime.Format(time.RFC3339)
			}
			s.cacheMu.RUnlock()
			return item.id, fMeta, nil
		}
		s.cacheMu.RUnlock()
		if errors.Is(mErr, ErrAmbiguous) {
			return "", nil, ErrAmbiguous
		}
		return "", nil, fmt.Errorf("Drive üzerinde dosya bulunamadı (%s): %w", baseName, os.ErrNotExist)
	}
	s.cacheMu.RUnlock()

	if srv == nil {
		return "", nil, fmt.Errorf("Google Drive servisi bağlı değil")
	}

	if s.isSingleFileLink() {
		getCall := srv.Files.Get(s.singleFileID).
			Context(ctx).
			SupportsAllDrives(true).
			Fields("id, name, mimeType, size, modifiedTime, md5Checksum, trashed, ownedByMe, owners(emailAddress, displayName), sharingUser(emailAddress, displayName)")
		s.applyResourceKeys(getCall.Header())
		f, gErr := getCall.Do()
		if gErr != nil {
			if apiErr, ok := gErr.(*googleapi.Error); ok && apiErr.Code == 404 {
				return "", nil, fmt.Errorf("Drive dosyası bulunamadı (%s): %w", baseName, os.ErrNotExist)
			}
			return "", nil, gErr
		}
		if f == nil || f.Trashed {
			return "", nil, fmt.Errorf("Drive üzerinde dosya bulunamadı (%s): %w", baseName, os.ErrNotExist)
		}
		resolvedEmail := s.Email()
		s.cacheMu.Lock()
		if resolvedEmail != "" && s.email != resolvedEmail {
			s.email = resolvedEmail
		}
		idx := &folderIndexEntry{
			folderID:      s.singleFileID,
			authoritative: true,
			files:         make(map[string]*cachedFileItem),
			dirs:          make(map[string]*cachedFileItem),
		}
		s.touchIndexLocked(idx, time.Now())
		s.commitFileInIndexLocked("/", idx, f)
		s.folderIndices["/"] = idx
		s.cacheMu.Unlock()

		disp := getVirtualDisplayName(f.Name, f.MimeType)
		if strings.EqualFold(f.Name, baseName) || strings.EqualFold(disp, baseName) {
			return f.Id, f, nil
		}
		return "", nil, fmt.Errorf("Drive üzerinde dosya bulunamadı (%s): %w", baseName, os.ErrNotExist)
	}

	// 2. Populate folder's authoritative index via singleflight coalesced paginated list
	_, err := s.sf.Do(ctx, "idx:"+parentPath, func() (any, error) {
		s.cacheMu.RLock()
		if curIdx, exists := s.folderIndices[parentPath]; exists && curIdx != nil && curIdx.authoritative && s.indexFreshLocked(curIdx) {
			s.cacheMu.RUnlock()
			return nil, nil
		}
		s.cacheMu.RUnlock()

		parentID, rErr := s.ResolveFolderID(ctx, parentPath)
		if rErr != nil {
			return nil, rErr
		}
		if parentID == "" || parentID == "." {
			parentID = s.effectiveRootID()
		}

		var collectedFiles []*drive.File
		listStart := time.Now() // WP6: completeness time = before page 1
		pageToken := ""
		for {
			q := fmt.Sprintf("'%s' in parents and trashed = false", parentID)
			if parentID == SharedWithMeVirtualID {
				q = "sharedWithMe = true and trashed = false"
			}
			call := srv.Files.List().Context(ctx).
				Q(q).
				Fields("nextPageToken, files(id, name, mimeType, size, modifiedTime, md5Checksum, ownedByMe, owners(emailAddress, displayName), sharingUser(emailAddress, displayName))").
				SupportsAllDrives(true).
				IncludeItemsFromAllDrives(true).
				PageSize(1000)
			if pageToken != "" {
				call = call.PageToken(pageToken)
			}
			s.applyResourceKeys(call.Header())

			res, pErr := call.Do()
			if pErr != nil {
				return nil, pErr
			}

			collectedFiles = append(collectedFiles, res.Files...)

			if res.NextPageToken == "" {
				break
			}
			pageToken = res.NextPageToken
		}

		resolvedEmail := s.Email()
		// Mark authoritative and commit all files atomically ONLY when all pages succeeded without error
		s.cacheMu.Lock()
		if resolvedEmail != "" && s.email != resolvedEmail {
			s.email = resolvedEmail
		}
		curIdx, exists := s.folderIndices[parentPath]
		if !exists || curIdx == nil {
			curIdx = &folderIndexEntry{
				folderID:      parentID,
				authoritative: true,
				files:         make(map[string]*cachedFileItem),
				dirs:          make(map[string]*cachedFileItem),
			}
			s.touchIndexLocked(curIdx, listStart)
			s.folderIndices[parentPath] = curIdx
		} else {
			curIdx.authoritative = true
			s.touchIndexLocked(curIdx, listStart)
			if curIdx.folderID == "" {
				curIdx.folderID = parentID
			}
			if curIdx.dirs == nil {
				curIdx.dirs = make(map[string]*cachedFileItem)
			}
			// Reset stale items while preserving any in-flight ReservationPending items
			preserved := make(map[string]*cachedFileItem)
			for k, v := range curIdx.files {
				if v != nil && v.state == ReservationPending {
					preserved[k] = v
				}
			}
			curIdx.files = preserved
			curIdx.dirs = make(map[string]*cachedFileItem)
		}

		for _, f := range collectedFiles {
			if f.Name == "" || f.Name == "." || f.Name == ".." {
				continue
			}
			s.commitFileInIndexLocked(parentPath, curIdx, f)
			if f.MimeType == FolderMimeType {
				subPath := path.Join(parentPath, f.Name)
				if parentPath == "/" {
					subPath = "/" + f.Name
				}
				s.folderIDCache[subPath] = s.newFolderCacheEntryLocked(f.Id)
			}
		}
		s.cacheMu.Unlock()

		return nil, nil
	})
	if err != nil {
		return "", nil, err
	}

	// 3. Fast lookup in newly authoritative folder index (0 ms)
	s.cacheMu.RLock()
	defer s.cacheMu.RUnlock()
	idx, hasIdx = s.folderIndices[parentPath]
	if hasIdx && idx != nil {
		item, mErr := matchFileInIndexLocked(idx, baseName)
		if mErr == nil && item != nil {
			fMeta := &drive.File{
				Id:          item.id,
				Name:        item.name,
				Size:        item.size,
				Md5Checksum: item.md5Checksum,
				MimeType:    item.mimeType,
			}
			if item.sharedBy != "" {
				fMeta.SharingUser = &drive.User{EmailAddress: item.sharedBy}
			}
			if item.modTime != nil {
				fMeta.ModifiedTime = item.modTime.Format(time.RFC3339)
			}
			return item.id, fMeta, nil
		}
		if errors.Is(mErr, ErrAmbiguous) {
			return "", nil, ErrAmbiguous
		}
	}

	return "", nil, fmt.Errorf("Drive üzerinde dosya bulunamadı (%s): %w", baseName, os.ErrNotExist)
}

var gdriveIOBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 1024*1024)
		return &b
	},
}

func (s *GDriveFileSource) Download(ctx context.Context, remotePath string, target io.Writer, progress func(transferred int64, total int64)) error {
	if isSharedWithMeRoot(remotePath) {
		return fmt.Errorf("sanal 'Benimle Paylaşılanlar' klasörü indirilemez: %s", remotePath)
	}
	srv := s.Service()
	if srv == nil {
		return fmt.Errorf("Google Drive servisi bağlı değil")
	}

	fileID, meta, err := s.resolveFileID(ctx, remotePath)
	if err != nil {
		return err
	}
	if meta != nil && meta.MimeType == FolderMimeType {
		return fmt.Errorf("klasörler doğrudan indirilemez: %s", remotePath)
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

		exportCall := srv.Files.Export(fileID, exportMime).Context(ctx)
		s.applyResourceKeys(exportCall.Header())
		res, err := exportCall.Download()
		if err != nil {
			return fmt.Errorf("Google Doküman dışa aktarma hatası: %w", err)
		}
		respBody = res.Body
	} else {
		dlCall := srv.Files.Get(fileID).Context(ctx).SupportsAllDrives(true)
		s.applyResourceKeys(dlCall.Header())
		res, err := dlCall.Download()
		if err != nil {
			return fmt.Errorf("Drive indirme hatası: %w", err)
		}
		respBody = res.Body
	}
	defer respBody.Close()

	bufPtr := gdriveIOBufPool.Get().(*[]byte)
	defer gdriveIOBufPool.Put(bufPtr)
	buf := *bufPtr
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
			if wN < n {
				return io.ErrShortWrite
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
	if s.isSingleFileLink() {
		return fmt.Errorf("tek dosya paylaşım bağlantısına dosya yüklenemez (single-file shared link is read-only)")
	}
	srv := s.Service()
	if srv == nil {
		return fmt.Errorf("Google Drive servisi bağlı değil")
	}

	norm := normalizeVirtualPath(remotePath)
	parentPath := path.Dir(norm)
	baseName := path.Base(norm)

	if isSharedWithMeRoot(remotePath) || isSharedWithMeRoot(norm) || parentPath == SharedWithMeVirtualPath {
		return fmt.Errorf("sanal 'Benimle Paylaşılanlar' köküne doğrudan dosya yüklenemez: %s", remotePath)
	}

	parentID, err := s.ResolveFolderID(ctx, parentPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: %w", ErrTargetFolderMissing, err)
		}
		return err
	}

	// Fast resolution of existingID: check cache/authoritative index first
	existingID := ""
	s.cacheMu.RLock()
	if idx, ok := s.folderIndices[parentPath]; ok && idx != nil && idx.authoritative && s.indexFreshLocked(idx) {
		if idx.dirs != nil {
			if dirItem, isDirFound := idx.dirs[baseName]; isDirFound && dirItem != nil && dirItem.state == ReservationCommitted {
				s.cacheMu.RUnlock()
				return fmt.Errorf("hedef bir klasör olduğu için dosya yüklenemez: %s", remotePath)
			}
		}
		if item, found := idx.files[baseName]; found && item != nil && item.state == ReservationCommitted {
			if item.isDir {
				s.cacheMu.RUnlock()
				return fmt.Errorf("hedef bir klasör olduğu için dosya yüklenemez: %s", remotePath)
			}
			existingID = item.id
		}
	}
	s.cacheMu.RUnlock()

	if existingID == "" {
		s.cacheMu.RLock()
		idx := s.folderIndices[parentPath]
		isAuth := idx != nil && idx.authoritative && s.indexFreshLocked(idx)
		s.cacheMu.RUnlock()

		if !isAuth {
			if fID, meta, resolveErr := s.resolveFileID(ctx, remotePath); resolveErr == nil {
				if meta != nil && meta.MimeType == FolderMimeType {
					return fmt.Errorf("hedef bir klasör olduğu için dosya yüklenemez: %s", remotePath)
				}
				existingID = fID
			} else if !errors.Is(resolveErr, os.ErrNotExist) {
				return resolveErr
			}
		}
	}

	// Name reservation for new files
	if existingID == "" {
		if !isTargetReservedInContext(ctx, SourceGDrive, remotePath) {
			reserved, cleanup := s.reserveFileInIndex(parentPath, baseName)
			if !reserved {
				return fmt.Errorf("dosya adı aktarım için rezerve edilmiş durumda: %s", baseName)
			}
			defer cleanup()
		}
	}

	// MD5 hashing stream via io.TeeReader wrapped with contextReader for prompt cancellation
	hasher := md5.New()
	teeReader := io.TeeReader(&contextReader{ctx: ctx, r: source}, hasher)

	cr := &countingReader{
		reader:     teeReader,
		total:      totalBytes,
		onProgress: progress,
	}

	var modTimeStr string
	if modTime != nil {
		modTimeStr = modTime.Format(time.RFC3339)
	}

	var mediaOptions []googleapi.MediaOption
	chunkSize := s.uploadChunkSize(totalBytes)
	if chunkSize > 0 {
		mediaOptions = append(mediaOptions, googleapi.ChunkSize(chunkSize))
	}


	var resFile *drive.File
	// ownsResult: the file was created by this upload (it may be deleted
	// again when the integrity check fails). A file found by name after an
	// uncertain failure (WP6) may belong to someone else: never deleted.
	ownsResult := existingID == ""
	if existingID != "" {
		driveFile := &drive.File{
			Name: baseName,
		}
		if modTimeStr != "" {
			driveFile.ModifiedTime = modTimeStr
		}
		updCall := srv.Files.Update(existingID, driveFile).
			Context(ctx).
			SupportsAllDrives(true).
			Fields("id, name, size, md5Checksum, mimeType, modifiedTime").
			Media(cr, mediaOptions...)
		s.applyResourceKeys(updCall.Header())
		resFile, err = updCall.Do()
	} else {
		driveFile := &drive.File{
			Name:    baseName,
			Parents: []string{parentID},
		}
		if modTimeStr != "" {
			driveFile.ModifiedTime = modTimeStr
		}
		// WP6: created with a pre-generated ID (idempotent on retry). The
		// operation can be sent once more (ID-less fallback) only while the
		// source stream has not been read.
		var res gdrive.CreateResult
		res, err = gdrive.CreateIdempotent(ctx, srv, gdrive.CreateSpec{
			Kind:     gdrive.CreateFile,
			ParentID: parentID,
			Name:     baseName,
			Size:     totalBytes,
			MD5: func() string {
				if totalBytes >= 0 && cr.transferred == totalBytes {
					return hex.EncodeToString(hasher.Sum(nil))
				}
				return ""
			},
			CanRedo: func() bool { return cr.transferred == 0 },
		}, func(callCtx context.Context, id string) (*drive.File, error) {
			meta := *driveFile
			meta.Id = id
			createCall := srv.Files.Create(&meta).
				Context(callCtx).
				SupportsAllDrives(true).
				Fields("id, name, size, md5Checksum, mimeType, modifiedTime").
				Media(cr, mediaOptions...)
			s.applyResourceKeys(createCall.Header())
			return createCall.Do()
		})
		resFile = res.File
		ownsResult = res.Created
		if err == nil && resFile == nil {
			err = fmt.Errorf("Drive yanıtı boş döndü")
		}
	}

	if err != nil {
		var gErr *googleapi.Error
		if existingID == "" && errors.As(err, &gErr) && gErr.Code == 404 {
			// Create answered 404: the parent folder is gone (deleted during
			// the job). Drop exactly that cached folder ID; a newer ID
			// (already recreated by another worker) is kept, so no duplicate.
			s.invalidateFolderIfID(parentPath, parentID)
			return fmt.Errorf("Drive yükleme hatası (%s): %w: %w", baseName, ErrTargetFolderMissing, err)
		}
		return fmt.Errorf("Drive yükleme hatası (%s): %w", baseName, err)
	}

	// Verify integrity: stream size, MD5 checksum, and Drive file size
	writtenBytes := cr.transferred
	if totalBytes >= 0 && writtenBytes != totalBytes {
		if existingID == "" && ownsResult && resFile != nil && resFile.Id != "" {
			delCtx, delCancel := context.WithTimeout(context.Background(), 10*time.Second)
			_ = srv.Files.Delete(resFile.Id).Context(delCtx).SupportsAllDrives(true).Do()
			delCancel()
		} else if existingID != "" {
			s.removeFileFromIndex(parentPath, baseName)
		}
		return fmt.Errorf("Drive yükleme bütünlük hatası: okunan bayt eşleşmiyor (beklenen: %d, okunan: %d)", totalBytes, writtenBytes)
	}

	localMD5 := hex.EncodeToString(hasher.Sum(nil))
	if resFile != nil && resFile.Md5Checksum != "" {
		if !strings.EqualFold(resFile.Md5Checksum, localMD5) {
			if existingID == "" && ownsResult && resFile.Id != "" {
				delCtx, delCancel := context.WithTimeout(context.Background(), 10*time.Second)
				_ = srv.Files.Delete(resFile.Id).Context(delCtx).SupportsAllDrives(true).Do()
				delCancel()
			} else if existingID != "" {
				s.removeFileFromIndex(parentPath, baseName)
			}
			return fmt.Errorf("Drive yükleme bütünlük hatası: MD5 eşleşmiyor (yerel: %s, drive: %s)", localMD5, resFile.Md5Checksum)
		}
	}

	if totalBytes > 0 && resFile != nil && resFile.Size > 0 && resFile.Size != totalBytes {
		if existingID == "" && ownsResult && resFile.Id != "" {
			delCtx, delCancel := context.WithTimeout(context.Background(), 10*time.Second)
			_ = srv.Files.Delete(resFile.Id).Context(delCtx).SupportsAllDrives(true).Do()
			delCancel()
		} else if existingID != "" {
			s.removeFileFromIndex(parentPath, baseName)
		}
		return fmt.Errorf("Drive yükleme bütünlük hatası: boyut eşleşmiyor (yerel: %d, drive: %d)", totalBytes, resFile.Size)
	}

	if resFile != nil {
		s.commitFileInIndex(parentPath, resFile)
	}

	return nil
}

func isGoogleWorkspaceNative(mimeType string) bool {
	return strings.HasPrefix(mimeType, "application/vnd.google-apps.") && mimeType != FolderMimeType
}

func (s *GDriveFileSource) Delete(ctx context.Context, virtualPath string) error {
	if isSharedWithMeRoot(virtualPath) {
		return fmt.Errorf("sanal 'Benimle Paylaşılanlar' klasörü silinemez")
	}
	srv := s.Service()
	if srv == nil {
		return fmt.Errorf("Google Drive servisi bağlı değil")
	}

	norm := normalizeVirtualPath(virtualPath)
	if norm == "/" || virtualPath == "root" || virtualPath == "id:root" || (s.rootFolderID != "" && virtualPath == "id:"+s.rootFolderID) {
		if s.isScopedLink() {
			return fmt.Errorf("cannot delete root shared directory")
		}
		return fmt.Errorf("kök veya sanal klasör silinemez: %s", virtualPath)
	}

	fileID, meta, err := s.resolveFileID(ctx, virtualPath)
	if err != nil {
		folderID, fErr := s.ResolveFolderID(ctx, virtualPath)
		if fErr == nil && folderID != "" && !s.isRootFolderID(folderID) && folderID != SharedWithMeVirtualID {
			fileID = folderID
		} else {
			return err
		}
	}
	if fileID == "" || s.isRootFolderID(fileID) || fileID == SharedWithMeVirtualID {
		if s.isScopedLink() {
			return fmt.Errorf("cannot delete root shared directory")
		}
		return fmt.Errorf("kök veya sanal klasör silinemez: %s", virtualPath)
	}

	s.noteItemChanged(fileID)
	defer s.noteItemChanged(fileID) // and again after the mutation (M1)
	delCall := srv.Files.Update(fileID, &drive.File{Trashed: true}).Context(ctx).SupportsAllDrives(true)
	s.applyResourceKeys(delCall.Header())
	_, err = delCall.Do()

	if err == nil {
		s.InvalidateFolderCache(virtualPath)
		if strings.HasPrefix(virtualPath, "id:") {
			s.forgetID(ctx, fileID, meta)
		} else {
			s.removeFileFromIndex(path.Dir(norm), path.Base(norm))
			if meta != nil && meta.Name != "" {
				s.removeFileFromIndex(path.Dir(norm), meta.Name)
			}
		}
	}
	return err
}

func (s *GDriveFileSource) EnsureDirectory(ctx context.Context, virtualPath string) (string, error) {
	return s.ensureDirectory(ctx, virtualPath, nil)
}

// ensureDirectory is EnsureDirectory; onCreated (optional, WP7) is called for
// every folder a Files.Create of THIS call created (leaf and ancestors). A
// folder found in the cache/index/remote, or created by a concurrent caller
// whose single-flight result this call shared, is not reported.
func (s *GDriveFileSource) ensureDirectory(ctx context.Context, virtualPath string, onCreated func(CreatedDir)) (string, error) {
	if s.isSingleFileLink() {
		return "", fmt.Errorf("tek dosya paylaşım bağlantısına klasör oluşturulamaz (single-file shared link is read-only)")
	}
	srv := s.Service()
	if srv == nil {
		return "", fmt.Errorf("Google Drive servisi bağlı değil")
	}

	norm := normalizeVirtualPath(virtualPath)
	if norm == "/" {
		return s.effectiveRootID(), nil
	}
	if isSharedWithMeRoot(virtualPath) || norm == SharedWithMeVirtualPath {
		if s.isScopedLink() {
			return "", fmt.Errorf("paylaşılan bağlantı içinde sanal klasör desteklenmez")
		}
		return "", fmt.Errorf("sanal 'Benimle Paylaşılanlar' klasörü oluşturulamaz veya değiştirilemez")
	}

	// 1. In-memory cache check
	if cachedID, exists := s.GetFolderCache(norm); exists && cachedID != "" {
		return cachedID, nil
	}

	parentPath := path.Dir(norm)
	dirName := path.Base(norm)

	s.cacheMu.RLock()
	if pIdx, ok := s.folderIndices[parentPath]; ok && pIdx != nil && pIdx.authoritative && s.indexFreshLocked(pIdx) {
		if pIdx.dirs != nil {
			if item, found := pIdx.dirs[dirName]; found && item != nil && item.state == ReservationCommitted {
				s.cacheMu.RUnlock()
				s.SetFolderCache(norm, item.id, driveIndexTTL)
				return item.id, nil
			}
		}
		if item, found := pIdx.files[dirName]; found && item != nil && item.state == ReservationCommitted && item.isDir {
			s.cacheMu.RUnlock()
			s.SetFolderCache(norm, item.id, driveIndexTTL)
			return item.id, nil
		}
	}
	s.cacheMu.RUnlock()

	if parentPath == SharedWithMeVirtualPath {
		id, rErr := s.ResolveFolderID(ctx, norm)
		if rErr == nil && id != "" {
			return id, nil
		}
		if errors.Is(rErr, os.ErrNotExist) {
			return "", fmt.Errorf("sanal 'Benimle Paylaşılanlar' köküne doğrudan yeni klasör oluşturulamaz: %s", norm)
		}
		return "", rErr
	}

	// 2. Ensure parent exists first
	parentID, pErr := s.ensureDirectory(ctx, parentPath, onCreated)
	if pErr != nil {
		return "", pErr
	}

	// 3. Singleflight coalescing per path
	val, err := s.sf.Do(ctx, "ensureDir:"+norm, func() (any, error) {
		if cachedID, exists := s.GetFolderCache(norm); exists && cachedID != "" {
			return cachedID, nil
		}

		s.cacheMu.RLock()
		idx, hasIdx := s.folderIndices[parentPath]
		isAuth := hasIdx && idx != nil && idx.authoritative && s.indexFreshLocked(idx)
		var listedAt time.Time
		if isAuth {
			listedAt = idx.wallAt
		}
		var existingFolderID string
		if isAuth {
			if idx.dirs != nil {
				if item, found := idx.dirs[dirName]; found && item != nil && item.state == ReservationCommitted {
					existingFolderID = item.id
				}
			}
			if existingFolderID == "" {
				if item, found := idx.files[dirName]; found && item != nil && item.state == ReservationCommitted && item.isDir {
					existingFolderID = item.id
				}
			}
		}
		s.cacheMu.RUnlock()

		if existingFolderID != "" {
			s.SetFolderCache(norm, existingFolderID, driveIndexTTL)
			if gdrive.StrictIdempotentCreate() {
				// Stamped with the listing time the index dates from (L3).
				gdrive.FolderResolverFor(srv).RememberAt(parentID, dirName, existingFolderID, listedAt, s.resolverOwner())
			}
			return existingFolderID, nil
		}

		if gdrive.StrictIdempotentCreate() {
			return s.ensureDirViaResolver(ctx, srv, norm, parentPath, parentID, dirName, isAuth, listedAt, onCreated)
		}

		if !isAuth {
			// Parent is not authoritative: check remote if folder already exists
			safeDirName := gdrive.EscapeDriveQueryLiteral(dirName)
			q := fmt.Sprintf("'%s' in parents and name = '%s' and mimeType = '%s' and trashed = false", parentID, safeDirName, FolderMimeType)
			chkCall := srv.Files.List().Context(ctx).Q(q).Fields("files(id, name, mimeType)").SupportsAllDrives(true).IncludeItemsFromAllDrives(true).PageSize(1)
			s.applyResourceKeys(chkCall.Header())
			chkRes, chkErr := chkCall.Do()
			if chkErr != nil {
				return "", fmt.Errorf("Drive klasörü kontrol edilirken hata (%s): %w", dirName, chkErr)
			}
			if len(chkRes.Files) > 0 {
				folderID := chkRes.Files[0].Id
				s.SetFolderCache(norm, folderID, driveIndexTTL)
				folderItem := chkRes.Files[0]
				if folderItem.MimeType == "" {
					folderItem.MimeType = FolderMimeType
				}
				s.commitFileInIndex(parentPath, folderItem)
				return folderID, nil
			}
		}

		// Create new directory on Google Drive (skipping remote check if parent is authoritative)
		folderFile := &drive.File{
			Name:     dirName,
			MimeType: FolderMimeType,
			Parents:  []string{parentID},
		}

		createCall := srv.Files.Create(folderFile).Context(ctx).Fields("id").SupportsAllDrives(true)
		s.applyResourceKeys(createCall.Header())
		created, cErr := createCall.Do()
		if cErr != nil {
			return "", fmt.Errorf("Drive klasörü oluşturulamadı (%s): %w", dirName, cErr)
		}

		s.SetFolderCache(norm, created.Id, driveIndexTTL)
		s.commitFileInIndex(parentPath, &drive.File{Id: created.Id, Name: dirName, MimeType: FolderMimeType})
		s.initAuthoritativeFolder(norm, created.Id)
		if onCreated != nil {
			onCreated(CreatedDir{Path: norm, ID: created.Id})
		}
		return created.Id, nil
	})

	if err != nil {
		return "", err
	}
	return val.(string), nil
}

func (s *GDriveFileSource) CreateDirectory(ctx context.Context, virtualPath string) error {
	_, err := s.EnsureDirectory(ctx, virtualPath)
	return err
}

// ensureDirViaResolver (WP6) finds or creates folder dirName under parentID
// through the account's shared gdrive.FolderResolver (one cache and single
// flight per account for NCommander and the upload tab; folders are created
// with a pre-generated ID). When the parent index is authoritative (complete
// listing, or created by this source), no lookup is sent; a folder that
// another engine created after that listing is still found in the resolver.
// onCreated (WP7) is called only when this call's own create produced the
// folder: a folder found, shared from a concurrent caller or confirmed by
// name after an uncertain failure is never reported as created.
func (s *GDriveFileSource) ensureDirViaResolver(ctx context.Context, srv *drive.Service, norm, parentPath, parentID, dirName string, isAuth bool, listedAt time.Time, onCreated func(CreatedDir)) (string, error) {
	opts := gdrive.EnsureFolderOptions{Owner: s.resolverOwner()}
	createStart := time.Now() // an empty new folder is complete as of this time
	if isAuth {
		opts.KnownAbsentAsOf = listedAt
		if opts.KnownAbsentAsOf.IsZero() {
			opts.KnownAbsentAsOf = time.Now()
		}
	}
	id, created, err := gdrive.FolderResolverFor(srv).Ensure(ctx, srv, parentID, dirName, opts)
	if err != nil {
		if errors.Is(err, gdrive.ErrAmbiguousTarget) {
			return "", fmt.Errorf("Drive klasörü oluşturulamadı (%s): %w: %w", dirName, ErrAmbiguous, err)
		}
		if strings.HasPrefix(err.Error(), "Drive klasörü") {
			return "", err
		}
		return "", fmt.Errorf("Drive klasörü oluşturulamadı (%s): %w", dirName, err)
	}
	s.SetFolderCache(norm, id, driveIndexTTL)
	s.commitFileInIndex(parentPath, &drive.File{Id: id, Name: dirName, MimeType: FolderMimeType})
	if created {
		s.initAuthoritativeFolderAt(norm, id, createStart)
		if onCreated != nil {
			onCreated(CreatedDir{Path: norm, ID: id})
		}
	}
	return id, nil
}

// resolverOwner identifies this source in the shared folder resolver.
func (s *GDriveFileSource) resolverOwner() string { return fmt.Sprintf("nc:%p", s) }

// noteItemChanged (WP6) drops the shared folder resolver's entries for an
// item that was renamed, moved, trashed or deleted.
func (s *GDriveFileSource) noteItemChanged(id string) {
	if s.isRootFolderID(id) || id == SharedWithMeVirtualID {
		return
	}
	gdrive.NoteDriveItemChanged(s.Service(), id)
}

// CreateDirectoryTracked implements DirCreationTracker (WP7): the folders a
// Files.Create of this call created, with their IDs (so cleanup acts on that
// exact folder, never on a same-named one found by path).
func (s *GDriveFileSource) CreateDirectoryTracked(ctx context.Context, virtualPath string) ([]CreatedDir, error) {
	var created []CreatedDir
	_, err := s.ensureDirectory(ctx, virtualPath, func(c CreatedDir) {
		created = append(created, c)
	})
	return created, err
}

// RemoveCreatedEmptyDirectory implements CreatedDirCleaner (WP7): the folder
// with dir.ID is moved to the TRASH (recoverable; never Files.Delete) when a
// live query shows it is still a folder, not trashed, and has no non-trashed
// children. Caches/indices for dir.Path are dropped so a resumed job creates
// the folder again instead of writing into the trashed one.
func (s *GDriveFileSource) RemoveCreatedEmptyDirectory(ctx context.Context, dir CreatedDir) error {
	srv := s.Service()
	if srv == nil {
		return fmt.Errorf("Google Drive servisi bağlı değil")
	}
	id := strings.TrimSpace(dir.ID)
	if s.isRootFolderID(id) || id == SharedWithMeVirtualID || isSharedWithMeRoot(dir.Path) {
		return fmt.Errorf("klasör kimliği yok veya kök: %q", dir.Path)
	}
	getMetaCall := srv.Files.Get(id).Context(ctx).Fields("id, mimeType, trashed").SupportsAllDrives(true)
	s.applyResourceKeys(getMetaCall.Header())
	meta, err := getMetaCall.Do()
	if err != nil {
		var gErr *googleapi.Error
		if errors.As(err, &gErr) && gErr.Code == 404 {
			return errDirGone
		}
		return fmt.Errorf("Drive klasörü kontrol edilirken hata: %w", err)
	}
	if meta.Trashed {
		return errDirGone
	}
	if meta.MimeType != FolderMimeType {
		return fmt.Errorf("öğe bir klasör değil: %s", dir.Path)
	}
	q := fmt.Sprintf("'%s' in parents and trashed = false", id)
	listCall := srv.Files.List().Context(ctx).Q(q).Fields("files(id)").SupportsAllDrives(true).IncludeItemsFromAllDrives(true).PageSize(1)
	s.applyResourceKeys(listCall.Header())
	res, err := listCall.Do()
	if err != nil {
		return fmt.Errorf("Drive klasörü kontrol edilirken hata: %w", err)
	}
	if len(res.Files) > 0 {
		return ErrDirNotEmpty
	}
	// WP6 review M1: a folder this job created but handed (through the
	// shared resolver) to another engine, e.g. the upload tab, may be in use
	// there right now: never trash it.
	if gdrive.StrictIdempotentCreate() && gdrive.FolderResolverFor(srv).SharedWithOthers(id, s.resolverOwner()) {
		return fmt.Errorf("%w: başka bir aktarım (ör. yükleme sekmesi) da bu klasörü kullanıyor", ErrDirNotEmpty)
	}
	s.noteItemChanged(id)
	defer s.noteItemChanged(id) // and again after the mutation (M1)
	updCall := srv.Files.Update(id, &drive.File{Trashed: true}).Context(ctx).Fields("id").SupportsAllDrives(true)
	s.applyResourceKeys(updCall.Header())
	if _, err := updCall.Do(); err != nil {
		return fmt.Errorf("Drive klasörü çöp kutusuna taşınamadı: %w", err)
	}
	if dir.Path != "" && !strings.HasPrefix(dir.Path, "id:") {
		norm := normalizeVirtualPath(dir.Path)
		s.InvalidateFolderCache(norm)
		s.removeFileFromIndex(path.Dir(norm), path.Base(norm))
	} else {
		s.ClearFolderCache()
	}
	return nil
}

func (s *GDriveFileSource) RemoveEmptyDirectory(ctx context.Context, virtualPath string) error {
	if s.isSingleFileLink() {
		return fmt.Errorf("tek dosya paylaşım bağlantısı bir klasör değildir")
	}
	if isSharedWithMeRoot(virtualPath) {
		return fmt.Errorf("sanal 'Benimle Paylaşılanlar' klasörü silinemez")
	}
	srv := s.Service()
	if srv == nil {
		return fmt.Errorf("Google Drive servisi bağlı değil")
	}

	var folderID string
	var norm string
	isID := strings.HasPrefix(virtualPath, "id:")

	if isID {
		folderID = strings.TrimSpace(strings.TrimPrefix(virtualPath, "id:"))
		if folderID == "" || s.isRootFolderID(folderID) || folderID == "." || folderID == "/" || folderID == ".." || folderID == SharedWithMeVirtualID {
			return fmt.Errorf("kök veya sanal dizin silinemez")
		}
	} else {
		norm = normalizeVirtualPath(virtualPath)
		if norm == "/" || norm == SharedWithMeVirtualPath {
			return fmt.Errorf("kök veya sanal dizin silinemez")
		}

		var err error
		folderID, err = s.ResolveFolderID(ctx, norm)
		if err != nil {
			return err
		}
		if s.isRootFolderID(folderID) || folderID == SharedWithMeVirtualID {
			return fmt.Errorf("kök veya sanal dizin silinemez")
		}
	}

	// Verify folder has 0 non-trashed children
	q := fmt.Sprintf("'%s' in parents and trashed = false", folderID)
	listCall := srv.Files.List().Context(ctx).Q(q).Fields("files(id)").SupportsAllDrives(true).IncludeItemsFromAllDrives(true).PageSize(1)
	s.applyResourceKeys(listCall.Header())
	res, err := listCall.Do()
	if err != nil {
		return fmt.Errorf("Drive klasörü kontrol edilirken hata: %w", err)
	}
	if len(res.Files) > 0 {
		return fmt.Errorf("klasör boş değil: %s", virtualPath)
	}

	s.noteItemChanged(folderID)
	defer s.noteItemChanged(folderID) // and again after the mutation (M1)
	updCall := srv.Files.Update(folderID, &drive.File{Trashed: true}).Context(ctx).SupportsAllDrives(true)
	s.applyResourceKeys(updCall.Header())
	_, err = updCall.Do()
	if err == nil {
		if isID {
			s.ClearFolderCache()
		} else {
			s.InvalidateFolderCache(norm)
			s.removeFileFromIndex(path.Dir(norm), path.Base(norm))
		}
	}
	return err
}

func (s *GDriveFileSource) RemoveEmptyDir(ctx context.Context, virtualPath string) error {
	return s.RemoveEmptyDirectory(ctx, virtualPath)
}

func (s *GDriveFileSource) Exists(ctx context.Context, virtualPath string) (bool, error) {
	if s.Service() == nil {
		return false, fmt.Errorf("Google Drive servisi bağlı değil")
	}
	_, err := s.Stat(ctx, virtualPath)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func (s *GDriveFileSource) Stat(ctx context.Context, virtualPath string) (*FileEntry, error) {
	if s.Service() == nil {
		return nil, fmt.Errorf("Google Drive servisi bağlı değil")
	}
	if virtualPath == "root" || virtualPath == "/" || virtualPath == "" || virtualPath == "." || virtualPath == ".." {
		driveID := s.effectiveRootID()
		if s.isSingleFileLink() {
			driveID = s.singleFileID
		}
		return &FileEntry{
			DriveID:     driveID,
			Name:        "Google Drive",
			FullPath:    "/",
			IsDir:       true,
			TypeLabel:   "Google Drive Klasörü",
			SizeDisplay: "-",
		}, nil
	}
	if isSharedWithMeRoot(virtualPath) {
		if s.isScopedLink() {
			return nil, os.ErrNotExist
		}
		entry := sharedWithMeVirtualEntry()
		return &entry, nil
	}

	fileID, f, err := s.resolveFileID(ctx, virtualPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			norm := normalizeVirtualPath(virtualPath)
			parentPath := path.Dir(norm)
			baseName := path.Base(norm)

			s.cacheMu.RLock()
			pIdx, hasPIdx := s.folderIndices[parentPath]
			if hasPIdx && pIdx != nil && pIdx.authoritative && s.indexFreshLocked(pIdx) {
				if pIdx.dirs != nil {
					if item, found := pIdx.dirs[baseName]; found && item != nil && item.state == ReservationCommitted {
						s.cacheMu.RUnlock()
						return &FileEntry{
							DriveID:     item.id,
							Name:        item.name,
							FullPath:    norm,
							IsDir:       true,
							MimeType:    item.mimeType,
							SharedBy:    item.sharedBy,
							TypeLabel:   "Google Drive Klasörü",
							SizeDisplay: "-",
						}, nil
					}
				}
				if item, found := pIdx.files[baseName]; found && item != nil && item.state == ReservationCommitted && item.isDir {
					s.cacheMu.RUnlock()
					return &FileEntry{
						DriveID:     item.id,
						Name:        item.name,
						FullPath:    norm,
						IsDir:       true,
						MimeType:    item.mimeType,
						SharedBy:    item.sharedBy,
						TypeLabel:   "Google Drive Klasörü",
						SizeDisplay: "-",
					}, nil
				}
				s.cacheMu.RUnlock()
				return nil, os.ErrNotExist
			}
			s.cacheMu.RUnlock()

			folderID, fErr := s.ResolveFolderID(ctx, virtualPath)
			if fErr == nil && folderID != "" && !s.isRootFolderID(folderID) && folderID != SharedWithMeVirtualID {
				return &FileEntry{
					DriveID:     folderID,
					Name:        path.Base(virtualPath),
					FullPath:    virtualPath,
					IsDir:       true,
					TypeLabel:   "Google Drive Klasörü",
					SizeDisplay: "-",
				}, nil
			}
			if fErr != nil && !errors.Is(fErr, os.ErrNotExist) {
				return nil, fErr
			}
			return nil, os.ErrNotExist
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
		MimeType:    f.MimeType,
		Md5Checksum: f.Md5Checksum,
		SharedBy:    s.sharerEmailForFile(f),
	}, nil
}

func (s *GDriveFileSource) Rename(ctx context.Context, virtualPath string, newName string) error {
	norm := normalizeVirtualPath(virtualPath)
	if isSharedWithMeRoot(virtualPath) || norm == "/" || virtualPath == "root" || virtualPath == "id:root" || (s.rootFolderID != "" && virtualPath == "id:"+s.rootFolderID) {
		if s.isScopedLink() {
			return fmt.Errorf("cannot rename root shared directory")
		}
		return fmt.Errorf("sanal 'Benimle Paylaşılanlar' klasörü veya kök dizin yeniden adlandırılamaz")
	}
	srv := s.Service()
	if srv == nil {
		return fmt.Errorf("Google Drive servisi bağlı değil")
	}
	fileID, oldMeta, err := s.resolveFileID(ctx, virtualPath)
	if err != nil {
		return err
	}
	if s.isRootFolderID(fileID) {
		return fmt.Errorf("cannot rename root shared directory")
	}
	updateFile := &drive.File{
		Name: newName,
	}
	s.noteItemChanged(fileID)
	defer s.noteItemChanged(fileID) // and again after the mutation (M1)
	updCall := srv.Files.Update(fileID, updateFile).Context(ctx).Fields("id, name, mimeType, size, modifiedTime, md5Checksum").SupportsAllDrives(true)
	s.applyResourceKeys(updCall.Header())
	res, err := updCall.Do()
	if err == nil {
		norm := normalizeVirtualPath(virtualPath)
		parentPath := path.Dir(norm)
		oldBase := path.Base(norm)
		s.removeFileFromIndex(parentPath, oldBase)
		s.InvalidateFolderCache(virtualPath)
		if res != nil {
			s.commitFileInIndex(parentPath, res)
		} else if oldMeta != nil {
			oldMeta.Name = newName
			s.commitFileInIndex(parentPath, oldMeta)
		}
	}
	return err
}

func (s *GDriveFileSource) GetContent(ctx context.Context, virtualPath string) (string, error) {
	if isSharedWithMeRoot(virtualPath) {
		return "", fmt.Errorf("sanal 'Benimle Paylaşılanlar' klasörünün içeriği okunamaz: %s", virtualPath)
	}
	return fetchRemoteContentLimited(ctx,
		func(ctx context.Context) (*FileEntry, error) {
			_, meta, err := s.resolveFileID(ctx, virtualPath)
			if err != nil || meta == nil || isGoogleWorkspaceNative(meta.MimeType) {
				// Google Docs are exported: their Drive size says nothing about the
				// exported bytes. The limiting writer still bounds the download.
				return nil, err
			}
			return &FileEntry{Size: meta.Size}, nil
		},
		func(ctx context.Context, w io.Writer) error { return s.Download(ctx, virtualPath, w, nil) },
	)
}

func (s *GDriveFileSource) SaveContent(ctx context.Context, virtualPath string, content string) error {
	reader := strings.NewReader(content)
	now := time.Now().UTC()
	return s.Upload(ctx, reader, virtualPath, int64(len(content)), &now, nil)
}

func (s *GDriveFileSource) OpenDefault(ctx context.Context, virtualPath string) error {
	if isSharedWithMeRoot(virtualPath) {
		return fmt.Errorf("sanal 'Benimle Paylaşılanlar' klasörü doğrudan açılamaz: %s", virtualPath)
	}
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
	return s.ServerSideCopyTo(ctx, s, sourceVirtualPath, targetVirtualDir, targetName)
}

// ServerSideCopyTo duplicates a file from s into target on Google Drive cloud servers without downloading or uploading bytes.
// Supports copying between a scoped shared-link GDriveFileSource and the account's main GDriveFileSource.
func (s *GDriveFileSource) ServerSideCopyTo(ctx context.Context, target *GDriveFileSource, sourceVirtualPath string, targetVirtualDir string, targetName string) (*drive.File, error) {
	if target == nil {
		target = s
	}
	if isSharedWithMeRoot(sourceVirtualPath) || isSharedWithMeRoot(targetVirtualDir) {
		return nil, fmt.Errorf("sanal 'Benimle Paylaşılanlar' klasörü kopyalanamaz veya hedef olarak kullanılamaz")
	}
	srv := target.Service()
	if srv == nil {
		srv = s.Service()
	}
	if srv == nil {
		return nil, fmt.Errorf("Google Drive servisi bağlı değil")
	}

	fileID, meta, err := s.resolveFileID(ctx, sourceVirtualPath)
	if err != nil {
		return nil, err
	}

	targetParentID, err := target.ResolveFolderID(ctx, targetVirtualDir)
	if err != nil {
		return nil, err
	}

	if targetName == "" {
		targetName = meta.Name
	}

	targetPath := path.Join(targetVirtualDir, targetName)
	if !isTargetReservedInContext(ctx, SourceGDrive, targetPath) {
		reserved, cleanup := target.reserveFileInIndex(targetVirtualDir, targetName)
		if !reserved {
			return nil, fmt.Errorf("hedef dosya adı rezerve edilemedi veya zaten mevcut: %s", targetName)
		}
		defer cleanup()
	}

	resKeys := combineResourceKeyHeaders(s.resourceKeyHeaderValue(), target.resourceKeyHeaderValue())
	copiedRes, err := idempotentCopyWithHeaders(ctx, srv, fileID, meta, targetParentID, targetName, true, resKeys)
	if err == nil && copiedRes != nil {
		target.commitFileInIndex(targetVirtualDir, copiedRes)
	}
	return copiedRes, err
}

func combineResourceKeyHeaders(parts ...string) string {
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		dup := false
		for _, existing := range out {
			if existing == p {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, p)
		}
	}
	return strings.Join(out, ",")
}

// idempotentCopy (WP6) runs files.copy with a pre-generated ID of the
// account of srv (the account that makes the copy), so a retry after an
// uncertain failure never leaves a second copy.
func idempotentCopy(ctx context.Context, srv *drive.Service, fileID string, meta *drive.File, targetParentID, targetName string, allDrives bool) (*drive.File, error) {
	return idempotentCopyWithHeaders(ctx, srv, fileID, meta, targetParentID, targetName, allDrives, "")
}

func idempotentCopyWithHeaders(ctx context.Context, srv *drive.Service, fileID string, meta *drive.File, targetParentID, targetName string, allDrives bool, resourceKeyHeader string) (*drive.File, error) {
	spec := gdrive.CreateSpec{Kind: gdrive.CreateCopy, ParentID: targetParentID, Name: targetName, Size: -1}
	if meta != nil {
		spec.MimeType = meta.MimeType
		if meta.Md5Checksum != "" {
			spec.Size = meta.Size
			md5sum := meta.Md5Checksum
			spec.MD5 = func() string { return md5sum }
		}
	}
	res, err := gdrive.CreateIdempotent(ctx, srv, spec, func(callCtx context.Context, id string) (*drive.File, error) {
		copiedFile := &drive.File{
			Id:      id,
			Name:    targetName,
			Parents: []string{targetParentID},
		}
		call := srv.Files.Copy(fileID, copiedFile).Context(callCtx)
		if allDrives {
			call = call.SupportsAllDrives(true)
		}
		if resourceKeyHeader != "" {
			call.Header().Set("X-Goog-Drive-Resource-Keys", resourceKeyHeader)
		}
		return call.Fields("id, name, size, mimeType, modifiedTime, md5Checksum").Do()
	})
	if err != nil {
		return nil, err
	}
	return res.File, nil
}

// ServerSideMove moves a file on Google Drive cloud servers by updating its parent folders without byte transfer.
func (s *GDriveFileSource) ServerSideMove(ctx context.Context, sourceVirtualPath string, targetVirtualDir string, targetName string) (*drive.File, error) {
	return s.ServerSideMoveTo(ctx, s, sourceVirtualPath, targetVirtualDir, targetName)
}

// ServerSideMoveTo moves a file from s into target on Google Drive cloud servers (same account).
func (s *GDriveFileSource) ServerSideMoveTo(ctx context.Context, target *GDriveFileSource, sourceVirtualPath string, targetVirtualDir string, targetName string) (*drive.File, error) {
	if target == nil {
		target = s
	}
	if s.isSingleFileLink() {
		return nil, fmt.Errorf("tek dosya paylaşım bağlantısından sunucu tarafında taşıma yapılamaz; kopyalama kullanın")
	}
	if isSharedWithMeRoot(sourceVirtualPath) || isSharedWithMeRoot(targetVirtualDir) {
		return nil, fmt.Errorf("sanal 'Benimle Paylaşılanlar' klasörü taşınamaz veya hedef olarak kullanılamaz")
	}
	srv := s.Service()
	if srv == nil {
		return nil, fmt.Errorf("Google Drive servisi bağlı değil")
	}

	// A listed file read by ID keeps the folder it was listed in.
	pathInFolder, listedParentID := sourceVirtualPath, ""
	if listed := listedSource(ctx, strings.TrimPrefix(sourceVirtualPath, "id:")); listed != nil {
		pathInFolder, listedParentID = listed.FullPath, listed.driveParentID
	}
	sourceParentPath := path.Dir(normalizeVirtualPath(pathInFolder))
	if sourceParentPath == SharedWithMeVirtualPath && !s.isScopedLink() {
		return nil, fmt.Errorf("sanal 'Benimle Paylaşılanlar' kökündeki öğeler sunucu tarafında taşınamaz; kopyalama kullanın")
	}
	var sourceParentID string
	var err error
	if listedParentID != "" {
		sourceParentID = listedParentID
	} else if id, ok := strings.CutPrefix(pathInFolder, "id:"); ok {
		get := srv.Files.Get(id).Context(ctx).Fields("parents").SupportsAllDrives(true)
		s.applyResourceKeys(get.Header())
		f, gErr := get.Do()
		if gErr != nil {
			return nil, gErr
		}
		sourceParentID = strings.Join(f.Parents, ",")
	} else if sourceParentID, err = s.ResolveFolderID(ctx, sourceParentPath); err != nil {
		return nil, err
	}
	if sourceParentID == SharedWithMeVirtualID {
		return nil, fmt.Errorf("sanal 'Benimle Paylaşılanlar' kökündeki öğeler sunucu tarafında taşınamaz; kopyalama kullanın")
	}

	fileID, meta, err := s.resolveFileID(ctx, sourceVirtualPath)
	if err != nil {
		return nil, err
	}

	targetParentID, err := target.ResolveFolderID(ctx, targetVirtualDir)
	if err != nil {
		return nil, err
	}

	finalName := targetName
	if finalName == "" {
		finalName = meta.Name
	}

	targetPath := path.Join(targetVirtualDir, finalName)
	if !isTargetReservedInContext(ctx, SourceGDrive, targetPath) {
		reserved, cleanup := target.reserveFileInIndex(targetVirtualDir, finalName)
		if !reserved {
			return nil, fmt.Errorf("hedef dosya adı rezerve edilemedi veya zaten mevcut: %s", finalName)
		}
		defer cleanup()
	}

	var updateCall *drive.FilesUpdateCall
	if targetName != "" && targetName != meta.Name {
		updateCall = srv.Files.Update(fileID, &drive.File{Name: targetName}).Context(ctx)
	} else {
		updateCall = srv.Files.Update(fileID, nil).Context(ctx)
	}

	s.noteItemChanged(fileID)
	defer s.noteItemChanged(fileID) // and again after the mutation (M1)
	if resKeys := combineResourceKeyHeaders(s.resourceKeyHeaderValue(), target.resourceKeyHeaderValue()); resKeys != "" {
		updateCall.Header().Set("X-Goog-Drive-Resource-Keys", resKeys)
	}
	res, err := updateCall.AddParents(targetParentID).RemoveParents(sourceParentID).SupportsAllDrives(true).Fields("id, name, size, mimeType, modifiedTime").Do()
	if err == nil {
		if res != nil {
			target.commitFileInIndex(targetVirtualDir, res)
		}
		if strings.HasPrefix(sourceVirtualPath, "id:") {
			s.forgetID(ctx, fileID, meta)
		} else {
			s.removeFileFromIndex(sourceParentPath, meta.Name)
		}
		s.InvalidateFolderCache(sourceVirtualPath)
		target.InvalidateFolderCache(targetVirtualDir)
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
	if isSharedWithMeRoot(sourceVirtualPath) || isSharedWithMeRoot(targetVirtualDir) {
		return nil, fmt.Errorf("sanal 'Benimle Paylaşılanlar' klasörü kopyalanamaz veya hedef olarak kullanılamaz")
	}
	if targetGDrive == nil {
		return nil, fmt.Errorf("Google Drive servisleri bağlı değil")
	}
	srv := s.Service()
	targetSrv := targetGDrive.Service()
	if srv == nil || targetSrv == nil {
		return nil, fmt.Errorf("Google Drive servisleri bağlı değil")
	}

	targetEmail := targetGDrive.Email()
	if targetEmail == "" {
		about, err := targetSrv.About.Get().Fields("user(emailAddress)").Context(ctx).Do()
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

	targetPath := path.Join(targetVirtualDir, targetName)
	if !isTargetReservedInContext(ctx, SourceGDrive, targetPath) {
		reserved, cleanup := targetGDrive.reserveFileInIndex(targetVirtualDir, targetName)
		if !reserved {
			return nil, fmt.Errorf("hedef dosya adı rezerve edilemedi veya zaten mevcut: %s", targetName)
		}
		defer cleanup()
	}

	// 1. Grant temporary read permission to target account (silently without sending notification emails)
	permReq := &drive.Permission{
		Role:         "reader",
		Type:         "user",
		EmailAddress: targetEmail,
	}
	perm, err := srv.Permissions.Create(fileID, permReq).Context(ctx).SupportsAllDrives(true).SendNotificationEmail(false).Do()
	if err != nil {
		return nil, fmt.Errorf("kaynak dosyaya geçici paylaşım izni verilemedi: %w", err)
	}

	// Ensure temporary permission is cleaned up
	defer func() {
		if perm != nil && perm.Id != "" {
			_ = srv.Permissions.Delete(fileID, perm.Id).Context(context.Background()).SupportsAllDrives(true).Do()
		}
	}()

	// 2. Target account makes a server-side copy into its own parent folder
	// (WP6: with a pre-generated ID of the target account).
	copiedRes, copiedErr := idempotentCopy(ctx, targetSrv, fileID, meta, targetParentID, targetName, true)
	if copiedErr == nil && copiedRes != nil {
		targetGDrive.commitFileInIndex(targetVirtualDir, copiedRes)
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
	if isSharedWithMeRoot(sourceVirtualPath) || isSharedWithMeRoot(targetVirtualDir) {
		return nil, fmt.Errorf("sanal 'Benimle Paylaşılanlar' klasörü taşınamaz veya hedef olarak kullanılamaz")
	}
	copied, err := s.CrossAccountServerSideCopy(ctx, targetGDrive, sourceVirtualPath, targetVirtualDir, targetName)
	if err != nil {
		return nil, err
	}

	// Clean up source file
	fileID, meta, resolveErr := s.resolveFileID(ctx, sourceVirtualPath)
	if resolveErr != nil || fileID == "" {
		return copied, fmt.Errorf("%w: kaynak dosya ID çözülemedi (%v)", ErrSourceCleanupFailed, resolveErr)
	}

	srv := s.Service()
	if srv == nil {
		return copied, fmt.Errorf("%w: Google Drive servisi bağlı değil", ErrSourceCleanupFailed)
	}

	// Move safety: the source is deleted only when Drive's md5Checksum of the
	// copy equals the source md5Checksum. Both errors wrap ErrSourceCleanupFailed
	// so the engine never falls back to a second (duplicate) streaming copy.
	srcMD5, dstMD5 := "", ""
	if meta != nil {
		srcMD5 = meta.Md5Checksum
	}
	if copied != nil {
		dstMD5 = copied.Md5Checksum
	}
	if srcMD5 == "" || dstMD5 == "" {
		return copied, fmt.Errorf("%w: %w (kaynak md5: %q, kopya md5: %q)", ErrSourceCleanupFailed, errMoveUnverified, srcMD5, dstMD5)
	}
	if !strings.EqualFold(srcMD5, dstMD5) {
		return copied, fmt.Errorf("%w: kopya MD5 (%s) kaynak MD5 (%s) ile eşleşmiyor, kaynak silinmedi", ErrSourceCleanupFailed, dstMD5, srcMD5)
	}

	var delErr error
	if useTrash {
		_, delErr = srv.Files.Update(fileID, &drive.File{Trashed: true}).Context(ctx).SupportsAllDrives(true).Do()
	} else {
		delErr = srv.Files.Delete(fileID).Context(ctx).SupportsAllDrives(true).Do()
	}
	if delErr != nil {
		return copied, fmt.Errorf("%w: %v", ErrSourceCleanupFailed, delErr)
	}

	s.InvalidateFolderCache(sourceVirtualPath)
	if strings.HasPrefix(sourceVirtualPath, "id:") {
		s.forgetID(ctx, fileID, meta)
		return copied, nil
	}
	normSource := normalizeVirtualPath(sourceVirtualPath)
	sourceParentPath := path.Dir(normSource)
	s.removeFileFromIndex(sourceParentPath, path.Base(normSource))
	if meta != nil && meta.Name != "" {
		s.removeFileFromIndex(sourceParentPath, meta.Name)
	}

	return copied, nil
}

const defaultUploadConcurrency = 8

// SetUploadConcurrencyHint sets the expected number of concurrent uploads so the
// chunk-size memory budget is divided correctly. n <= 0 restores the default (8).
func (s *GDriveFileSource) SetUploadConcurrencyHint(n int) {
	if n < 0 {
		n = 0
	}
	s.uploadConcurrencyHint.Store(int32(n))
}

func (s *GDriveFileSource) uploadConcurrency() int {
	if n := int(s.uploadConcurrencyHint.Load()); n > 0 {
		return n
	}
	return defaultUploadConcurrency
}

func (s *GDriveFileSource) uploadChunkSize(totalBytes int64) int {
	return gdrive.CalculateOptimalChunkSizeWithBudget(totalBytes, s.uploadConcurrency())
}
