package gdrive

// FolderResolver (plan WP6, F3): one folder cache and single flight per
// Google account, shared by the upload tab (UploadEngine) and NCommander
// (GDriveFileSource), so the same target folder requested by both engines at
// the same time is created once. Folders are created through CreateIdempotent
// (pre-generated ID), so a retry after an uncertain failure does not
// duplicate them either.

import (
	"gdrive_mirror_wails/pkg/i18n"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"google.golang.org/api/drive/v3"
)

// ResolverFreshness is how long a resolver entry is trusted by a caller that
// has no complete listing of the parent (same as NCommander's index TTL).
const ResolverFreshness = 10 * time.Minute

// resolverMaxEntries bounds the cache; when exceeded it is cleared.
const resolverMaxEntries = 50000

type resolverEntry struct {
	id     string
	parent string
	at     time.Time
}

type resolverCall struct {
	done    chan struct{}
	id      string
	created bool
	noCache bool // found under a differently cased name: not cached under the key
	err     error
}

// FolderResolver maps (parent ID, folder name) to a folder ID for one
// account. Safe for concurrent use.
type FolderResolver struct {
	mu       sync.Mutex
	entries  map[string]resolverEntry
	byID     map[string]map[string]struct{} // folder ID -> keys pointing at it
	byParent map[string]map[string]struct{} // parent ID -> keys below it
	owners   map[string]map[string]struct{} // folder ID -> callers it was handed to
	inflight map[string]*resolverCall
	warned   map[string]bool
	now      func() time.Time
}

// NewFolderResolver creates an empty resolver.
func NewFolderResolver() *FolderResolver {
	return &FolderResolver{
		entries:  make(map[string]resolverEntry),
		byID:     make(map[string]map[string]struct{}),
		byParent: make(map[string]map[string]struct{}),
		owners:   make(map[string]map[string]struct{}),
		inflight: make(map[string]*resolverCall),
		warned:   make(map[string]bool),
		now:      time.Now,
	}
}

func resolverKey(parentID, name string) string {
	if parentID == "" {
		parentID = "root"
	}
	return parentID + "\x00" + name
}

// EnsureFolderOptions tunes FolderResolver.Ensure.
type EnsureFolderOptions struct {
	// KnownAbsentAsOf: the caller holds a complete listing of the parent,
	// complete as of this wall-clock time (taken BEFORE the listing was
	// requested), in which the folder does not appear. No lookup is sent; a
	// resolver entry recorded at or after that time (created or found by
	// another engine meanwhile) is still used. Zero = no such listing:
	// entries younger than ResolverFreshness are used, otherwise Drive is
	// asked. Ignored while an uncertain ID-less create of the folder is
	// pending (the folder may exist although the listing did not show it).
	KnownAbsentAsOf time.Time
	// CaseInsensitiveFallback: when the exact-name query finds nothing, list
	// all child folders and accept a case-insensitive match (the upload tab's
	// pre-WP6 lookup).
	CaseInsensitiveFallback bool
	// Owner identifies the caller (engine instance). The resolver records
	// every owner a folder ID was handed to, so one engine's orphan cleanup
	// can leave alone a folder another engine is using (SharedWithOthers).
	Owner  string
	Logger func(level, msg string)
}

// Remember records that folder name under parentID has the given ID (found
// by the caller in its own index or listing), stamped now.
func (r *FolderResolver) Remember(parentID, name, id string) {
	if r == nil {
		return
	}
	r.RememberAt(parentID, name, id, r.now(), "")
}

// RememberAt is Remember with the time the caller's knowledge dates from
// (e.g. its listing time) and the caller as owner. An existing newer entry
// is kept.
func (r *FolderResolver) RememberAt(parentID, name, id string, at time.Time, owner string) {
	if r == nil || id == "" || name == "" {
		return
	}
	if parentID == "" {
		parentID = "root"
	}
	if at.IsZero() {
		at = r.now()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	key := resolverKey(parentID, name)
	if e, ok := r.entries[key]; ok && e.at.After(at) {
		r.addOwnerLocked(e.id, owner)
		return
	}
	r.putAtLocked(key, parentID, id, at)
	r.addOwnerLocked(id, owner)
}

func (r *FolderResolver) putLocked(key, parentID, id string) {
	r.putAtLocked(key, parentID, id, r.now())
}

func (r *FolderResolver) putAtLocked(key, parentID, id string, at time.Time) {
	if len(r.entries) >= resolverMaxEntries {
		r.entries = make(map[string]resolverEntry)
		r.byID = make(map[string]map[string]struct{})
		r.byParent = make(map[string]map[string]struct{})
		r.owners = make(map[string]map[string]struct{})
	}
	if old, ok := r.entries[key]; ok {
		r.unindexLocked(key, old)
	}
	r.entries[key] = resolverEntry{id: id, parent: parentID, at: at}
	addKey(r.byID, id, key)
	addKey(r.byParent, parentID, key)
}

func addKey(m map[string]map[string]struct{}, k, key string) {
	set := m[k]
	if set == nil {
		set = make(map[string]struct{})
		m[k] = set
	}
	set[key] = struct{}{}
}

func dropKey(m map[string]map[string]struct{}, k, key string) {
	if set := m[k]; set != nil {
		delete(set, key)
		if len(set) == 0 {
			delete(m, k)
		}
	}
}

func (r *FolderResolver) unindexLocked(key string, e resolverEntry) {
	dropKey(r.byID, e.id, key)
	dropKey(r.byParent, e.parent, key)
}

func (r *FolderResolver) deleteLocked(key string) {
	if e, ok := r.entries[key]; ok {
		r.unindexLocked(key, e)
		delete(r.entries, key)
	}
}

func (r *FolderResolver) addOwnerLocked(id, owner string) {
	if id == "" || owner == "" {
		return
	}
	addKey(r.owners, id, owner)
}

// SharedWithOthers reports whether folder id was handed to a caller other
// than owner (another engine may be writing into it).
func (r *FolderResolver) SharedWithOthers(id, owner string) bool {
	if r == nil || id == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for o := range r.owners[id] {
		if o != owner {
			return true
		}
	}
	return false
}

// Lookup returns the cached ID of (parentID, name) if the entry is younger
// than maxAge (maxAge <= 0: any age).
func (r *FolderResolver) Lookup(parentID, name string, maxAge time.Duration) (string, bool) {
	if r == nil {
		return "", false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[resolverKey(parentID, name)]
	if !ok || (maxAge > 0 && r.now().Sub(e.at) >= maxAge) {
		return "", false
	}
	return e.id, true
}

// Forget drops the entry of (parentID, name).
func (r *FolderResolver) Forget(parentID, name string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.deleteLocked(resolverKey(parentID, name))
	r.mu.Unlock()
}

// ForgetID drops every entry pointing at id or having id as parent (the
// folder was renamed, moved, trashed or deleted). O(entries involved).
func (r *FolderResolver) ForgetID(id string) {
	if r == nil || id == "" {
		return
	}
	r.mu.Lock()
	var keys []string
	for k := range r.byID[id] {
		keys = append(keys, k)
	}
	for k := range r.byParent[id] {
		keys = append(keys, k)
	}
	for _, k := range keys {
		r.deleteLocked(k)
	}
	delete(r.owners, id)
	r.mu.Unlock()
}

func (r *FolderResolver) usable(e resolverEntry, opts *EnsureFolderOptions) bool {
	if !opts.KnownAbsentAsOf.IsZero() {
		return !e.at.Before(opts.KnownAbsentAsOf)
	}
	return r.now().Sub(e.at) < ResolverFreshness
}

// Ensure returns the ID of folder name under parentID, creating it when it
// does not exist. created is true only for the caller whose own create
// produced the folder (single-flight waiters and folders found by lookup
// report false), which keeps orphan cleanup (WP7) away from folders this
// caller did not create.
func (r *FolderResolver) Ensure(ctx context.Context, srv *drive.Service, parentID, name string, opts EnsureFolderOptions) (id string, created bool, err error) {
	if r == nil {
		r = NewFolderResolver() // no shared state (no service): still correct, just not shared
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if parentID == "" {
		parentID = "root"
	}
	key := resolverKey(parentID, name)
	for {
		r.mu.Lock()
		if e, ok := r.entries[key]; ok && r.usable(e, &opts) {
			r.addOwnerLocked(e.id, opts.Owner)
			r.mu.Unlock()
			return e.id, false, nil
		}
		if c, ok := r.inflight[key]; ok {
			r.mu.Unlock()
			select {
			case <-c.done:
			case <-ctx.Done():
				return "", false, ctx.Err()
			}
			if c.err != nil {
				if (errors.Is(c.err, context.Canceled) || errors.Is(c.err, context.DeadlineExceeded)) && ctx.Err() == nil {
					// The leader was cancelled, possibly after its create
					// was sent: become the new leader, but look the folder
					// up instead of trusting an older complete listing.
					opts.KnownAbsentAsOf = time.Time{}
					continue
				}
				return "", false, c.err
			}
			r.mu.Lock()
			r.addOwnerLocked(c.id, opts.Owner)
			r.mu.Unlock()
			return c.id, false, nil
		}
		c := &resolverCall{done: make(chan struct{})}
		r.inflight[key] = c
		r.mu.Unlock()

		func() {
			defer func() {
				if p := recover(); p != nil {
					c.err = fmt.Errorf("klasör çözümleyici panik: %v", p)
				}
				r.mu.Lock()
				if c.err == nil && c.id != "" && !c.noCache {
					r.putLocked(key, parentID, c.id)
				}
				if c.err == nil {
					r.addOwnerLocked(c.id, opts.Owner)
				}
				delete(r.inflight, key)
				close(c.done)
				r.mu.Unlock()
			}()
			c.id, c.created, c.err = r.lookupOrCreate(ctx, srv, parentID, name, &opts)
			if errors.Is(c.err, errCaseMatch) {
				c.err, c.noCache = nil, true
			}
		}()
		return c.id, c.created, c.err
	}
}

func (r *FolderResolver) log(opts *EnsureFolderOptions, level, msg string) {
	if opts.Logger != nil {
		opts.Logger(level, msg)
		return
	}
	if p := idemLogger.Load(); p != nil {
		(*p)(level, msg)
	}
}

func (r *FolderResolver) lookupOrCreate(ctx context.Context, srv *drive.Service, parentID, name string, opts *EnsureFolderOptions) (string, bool, error) {
	if srv == nil {
		return "", false, fmt.Errorf("Google Drive servisi bağlı değil")
	}
	pool := IDPoolFor(srv)
	pendKey := PendingKey(CreateFolder, parentID, name)
	if opts.KnownAbsentAsOf.IsZero() || pool.pendingIDLess(pendKey) {
		// (An uncertain ID-less create may have produced the folder after
		// the caller's listing: look it up. An uncertain create WITH an ID
		// needs no lookup: CreateIdempotent reuses that ID -> 409 -> adopt.)
		q := fmt.Sprintf("'%s' in parents and name = '%s' and mimeType = '%s' and trashed = false",
			EscapeDriveQueryLiteral(parentID), EscapeDriveQueryLiteral(name), driveFolderMime)
		res, err := srv.Files.List().Q(q).Fields("files(id, name)").SupportsAllDrives(true).
			IncludeItemsFromAllDrives(true).PageSize(10).Context(ctx).Do()
		if err != nil {
			return "", false, fmt.Errorf("Drive klasörü kontrol edilirken hata (%s): %w", name, err)
		}
		if len(res.Files) > 0 {
			if len(res.Files) > 1 {
				r.warnDuplicates(opts, parentID, name, len(res.Files))
			}
			pool.clearPending(pendKey) // resolved
			return res.Files[0].Id, false, nil
		}
		if pool.pendingIDLess(pendKey) {
			// Fresh listing after the uncertain ID-less create: not there.
			pool.clearPending(pendKey)
		}
		if opts.CaseInsensitiveFallback {
			fb, fbErr := srv.Files.List().
				Q(fmt.Sprintf("'%s' in parents and mimeType = '%s' and trashed = false", EscapeDriveQueryLiteral(parentID), driveFolderMime)).
				Fields("files(id, name)").SupportsAllDrives(true).IncludeItemsFromAllDrives(true).
				PageSize(1000).Context(ctx).Do()
			if fbErr == nil {
				for _, f := range fb.Files {
					if strings.EqualFold(strings.TrimSpace(f.Name), name) {
						if f.Name != name {
							// Cache under the real name only, so another
							// engine asking for the exact name is not
							// redirected to a differently cased folder.
							r.Remember(parentID, f.Name, f.Id)
							return f.Id, false, errCaseMatch
						}
						return f.Id, false, nil
					}
				}
			}
		}
	}

	res, err := CreateIdempotent(ctx, srv, CreateSpec{
		Kind:     CreateFolder,
		ParentID: parentID,
		Name:     name,
		MimeType: driveFolderMime,
		Size:     -1,
		Logger:   opts.Logger,
	}, func(ctx context.Context, id string) (*drive.File, error) {
		f := &drive.File{Name: name, MimeType: driveFolderMime, Parents: []string{parentID}}
		if id != "" {
			f.Id = id
		}
		return srv.Files.Create(f).Context(ctx).Fields("id, name").SupportsAllDrives(true).Do()
	})
	if err != nil {
		return "", false, err
	}
	if res.File == nil || res.File.Id == "" {
		return "", false, fmt.Errorf("Drive klasörü oluşturuldu ancak kimlik dönmedi (%s)", name)
	}
	return res.File.Id, res.Created, nil
}

// errCaseMatch is an internal marker: the folder was found under a
// differently cased name; the result must not be cached under the requested
// name. Ensure turns it into a success.
var errCaseMatch = errors.New("case-insensitive match")

func (r *FolderResolver) warnDuplicates(opts *EnsureFolderOptions, parentID, name string, n int) {
	r.mu.Lock()
	key := resolverKey(parentID, name)
	first := !r.warned[key]
	r.warned[key] = true
	r.mu.Unlock()
	if first {
		r.log(opts, "WARNING", i18n.Tf("log_folder_resolver_001", "Drive'da aynı üst klasörde '%s' adlı %d klasör var (mükerrer). İlk bulunan kullanılıyor; \"Mükerrer klasörleri birleştir\" aracıyla birleştirmeniz önerilir.", name, n))
	}
}
