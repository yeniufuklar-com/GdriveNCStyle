package gdrive

// Idempotent create / copy (plan WP6, docs/PLAN_TRANSFER_QUOTA_AND_FOLDER_OPTIMIZATION.md
// K2, F3; real-Drive spike results S6.1 / S6.1b).
//
// Drive happily creates two items with the same name in the same folder, so a
// create (or files.copy) POST that is re-sent after an uncertain failure (5xx,
// connection lost after the request was written) can leave a duplicate. The
// spike showed that a create/copy carrying a pre-generated ID
// (files.generateIds) is idempotent: the second request with the same ID is
// answered 409 fileIdInUse and never creates a second object.
//
// The pieces:
//   - IDPool: per Google account, a lazily refilled batch of generated IDs;
//     an ID is handed out once and never reused.
//   - BackoffTransport (backoff.go): a POST carrying an ID is retried like any
//     idempotent request; a non-idempotent POST without an ID is retried only
//     when the server certainly did not process it (429 / 403 rate limit /
//     connection error before the request was written), otherwise it returns
//     ErrOutcomeUnknown instead of re-sending it.
//   - CreateIdempotent: runs one logical create/copy with a pool ID (the same
//     ID for every retry, also when the transport opens a new resumable
//     session), adopts the object on 409 fileIdInUse only when it matches what
//     was intended, and on 400 fileIdNotUsable (or a target refusing preset
//     IDs) falls back once to the ID-less path that verifies by listing after
//     ErrOutcomeUnknown.
//   - FolderResolver (folder_resolver.go): one folder cache + single flight
//     per account shared by the upload tab and NCommander.
//
// Setting "strict_idempotent_create" (config.json, default on) switches all of
// it; off = the pre-WP6 behaviour exactly.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"weak"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"

	"gdrive_mirror_wails/pkg/i18n"
)

// --- setting ---------------------------------------------------------------

var strictIdempotentOff atomic.Bool // zero value = strict mode ON (default)

// SetStrictIdempotentCreate turns WP6 idempotent creation on or off (config
// "strict_idempotent_create", default on). Off restores the pre-WP6 behaviour:
// no pre-generated IDs, every POST retried on 5xx/network errors, no shared
// folder resolver.
func SetStrictIdempotentCreate(on bool) { strictIdempotentOff.Store(!on) }

// StrictIdempotentCreate reports the current setting.
func StrictIdempotentCreate() bool { return !strictIdempotentOff.Load() }

// --- errors ----------------------------------------------------------------

// ErrOutcomeUnknown is returned (wrapped in *OutcomeUnknownError, and by the
// Drive client inside a *url.Error) when a non-idempotent request failed in a
// way that does not tell whether the server processed it: it was NOT re-sent,
// because a second create could leave a duplicate. Callers verify (list by
// parent and name) before trying again.
var ErrOutcomeUnknown = errors.New("istek sonucu belirsiz (sunucu isteği işlemiş olabilir; yinelenen öğe oluşmaması için yeniden gönderilmedi)")

// ErrAmbiguousTarget: verification found several items with the intended
// name in the target folder, so it cannot tell which one (if any) this
// operation created. Nothing is picked silently.
var ErrAmbiguousTarget = errors.New("hedef klasörde aynı adlı birden fazla öğe var; hangisinin kullanılacağı belirsiz")

// ErrPresetIDConflict: Drive answered 409 fileIdInUse for a pre-generated ID,
// but the object holding that ID is not the one this operation intended
// (different name, parent, type or content). It is never adopted.
var ErrPresetIDConflict = errors.New("önceden üretilmiş kimlik başka bir öğe tarafından kullanılıyor")

// OutcomeUnknownError carries the details of an ErrOutcomeUnknown.
type OutcomeUnknownError struct {
	Method string
	Path   string
	Status int   // HTTP status of the last response (0 = transport error)
	Cause  error // transport error, if any
}

func (e *OutcomeUnknownError) Error() string {
	detail := ""
	switch {
	case e.Status != 0:
		detail = fmt.Sprintf("HTTP %d", e.Status)
	case e.Cause != nil:
		detail = e.Cause.Error()
	}
	return fmt.Sprintf("%s %s: %v: %s", e.Method, e.Path, ErrOutcomeUnknown, detail)
}

// Is makes errors.Is(err, ErrOutcomeUnknown) true.
func (e *OutcomeUnknownError) Is(target error) bool { return target == ErrOutcomeUnknown }

// Unwrap returns the transport error (nil for an HTTP status).
func (e *OutcomeUnknownError) Unwrap() error { return e.Cause }

// --- context marker --------------------------------------------------------

type presetIDKey struct{}

// WithPresetFileID marks ctx as the context of a create/copy request whose
// body carries the pre-generated file ID id. BackoffTransport treats such a
// POST as idempotent (a retry is answered 409, never duplicated). Use it only
// for that single call.
func WithPresetFileID(ctx context.Context, id string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, presetIDKey{}, id)
}

func presetFileID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(presetIDKey{}).(string)
	return id
}

// --- per-account state -----------------------------------------------------

// accountDriveState is the WP6 state shared by every service of one account.
type accountDriveState struct {
	pool    *IDPool
	folders *FolderResolver
}

func newAccountDriveState() *accountDriveState {
	return &accountDriveState{pool: NewIDPool(0), folders: NewFolderResolver()}
}

var (
	throttleStates sync.Map // weak.Pointer[AccountThrottle] -> *accountDriveState
	serviceStates  sync.Map // weak.Pointer[drive.Service]   -> *accountDriveState (unbound services)
)

// driveStateFor returns the account state of srv: keyed by the account
// throttle when srv is bound to one (every production service of an account
// shares it), otherwise by the service itself (tests, plain clients).
func driveStateFor(srv *drive.Service) *accountDriveState {
	if srv == nil {
		return nil
	}
	if th := ThrottleForService(srv); th != nil {
		return loadOrStoreWeak(&throttleStates, th)
	}
	return loadOrStoreWeak(&serviceStates, srv)
}

func loadOrStoreWeak[T any](m *sync.Map, p *T) *accountDriveState {
	wp := weak.Make(p)
	if v, ok := m.Load(wp); ok {
		return v.(*accountDriveState)
	}
	v, loaded := m.LoadOrStore(wp, newAccountDriveState())
	if !loaded {
		runtime.AddCleanup(p, func(k weak.Pointer[T]) { m.Delete(k) }, wp)
	}
	return v.(*accountDriveState)
}

// IDPoolFor returns the ID pool of srv's account.
func IDPoolFor(srv *drive.Service) *IDPool {
	if st := driveStateFor(srv); st != nil {
		return st.pool
	}
	return nil
}

// FolderResolverFor returns the shared folder resolver of srv's account.
func FolderResolverFor(srv *drive.Service) *FolderResolver {
	if st := driveStateFor(srv); st != nil {
		return st.folders
	}
	return nil
}

// NoteDriveItemChanged tells the account's folder resolver that the item id
// was renamed, moved, trashed or deleted, so a cached (parent, name) -> id
// mapping pointing at it is dropped.
func NoteDriveItemChanged(srv *drive.Service, id string) {
	if id == "" || srv == nil {
		return
	}
	if r := FolderResolverFor(srv); r != nil {
		r.ForgetID(id)
	}
}

// --- ID pool ---------------------------------------------------------------

// DefaultIDPoolBatch is the number of IDs fetched per files.generateIds call.
const DefaultIDPoolBatch = 100

var (
	// idPoolFailureCooldown: after a failed refill the pool is not asked to
	// refill again for this long (operations fall back to the ID-less path).
	idPoolFailureCooldown = 30 * time.Second
	// idPoolDisableFor: after 400 fileIdNotUsable the account's pool is
	// emptied and not used for this long.
	idPoolDisableFor = 10 * time.Minute
)

var errIDPoolUnavailable = errors.New("kimlik havuzu geçici olarak kullanılamıyor")

// IDPool hands out pre-generated Drive file IDs of one account. It is safe
// for concurrent use; an ID is handed out at most once.
type IDPool struct {
	batch int

	mu            sync.Mutex
	ids           []string
	failUntil     time.Time
	disabledUntil time.Time
	refilling     chan struct{} // non-nil while one caller refills (closed when done)
	generated     atomic.Int64  // IDs fetched (statistics/tests)
	refills       atomic.Int64

	// pending (WP6 review H1): logical targets whose last create ended
	// uncertain (the object may exist). key -> the ID that create used ("" =
	// it was ID-less: the next attempt must look the target up first).
	pending map[string]pendingCreate
}

type pendingCreate struct {
	id string
	at time.Time
}

// pendingTTL bounds how long an uncertain outcome is remembered.
const pendingTTL = 2 * time.Hour

// NewIDPool creates a pool fetching batch IDs per refill (<= 0: default 100,
// Drive allows at most 1000).
func NewIDPool(batch int) *IDPool {
	if batch <= 0 {
		batch = DefaultIDPoolBatch
	}
	if batch > 1000 {
		batch = 1000
	}
	return &IDPool{batch: batch, pending: make(map[string]pendingCreate)}
}

// Next returns an unused ID, refilling the pool from srv when it is empty.
// An error means "no ID available now": the caller uses the ID-less path.
// Only one caller refills at a time; the others wait for that batch but
// honour their own ctx while waiting.
func (p *IDPool) Next(ctx context.Context, srv *drive.Service) (string, error) {
	if p == nil || srv == nil {
		return "", errIDPoolUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		p.mu.Lock()
		now := time.Now()
		if now.Before(p.disabledUntil) {
			p.mu.Unlock()
			return "", errIDPoolUnavailable
		}
		if len(p.ids) > 0 {
			id := p.ids[0]
			p.ids = p.ids[1:]
			p.mu.Unlock()
			return id, nil
		}
		if ch := p.refilling; ch != nil {
			p.mu.Unlock()
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		if now.Before(p.failUntil) {
			p.mu.Unlock()
			return "", errIDPoolUnavailable
		}
		ch := make(chan struct{})
		p.refilling = ch
		p.mu.Unlock()

		res, err := srv.Files.GenerateIds().Count(int64(p.batch)).Space("drive").Type("files").
			Fields("ids").Context(ctx).Do()

		p.mu.Lock()
		p.refilling = nil
		close(ch)
		if err != nil {
			if ctx.Err() == nil {
				p.failUntil = time.Now().Add(idPoolFailureCooldown)
			}
			p.mu.Unlock()
			return "", fmt.Errorf("files.generateIds: %w", err)
		}
		p.refills.Add(1)
		got := 0
		for _, id := range res.Ids {
			if id = strings.TrimSpace(id); id != "" {
				p.ids = append(p.ids, id)
				got++
			}
		}
		p.generated.Add(int64(got))
		if got == 0 {
			p.failUntil = time.Now().Add(idPoolFailureCooldown)
			p.mu.Unlock()
			return "", errIDPoolUnavailable
		}
		p.mu.Unlock()
	}
}

// markPending records that the create of logical target key ended uncertain
// with id ("" = ID-less).
func (p *IDPool) markPending(key, id string) {
	if p == nil || key == "" {
		return
	}
	p.mu.Lock()
	if p.pending == nil {
		p.pending = make(map[string]pendingCreate)
	}
	p.pending[key] = pendingCreate{id: id, at: time.Now()}
	p.mu.Unlock()
}

// takePendingID claims the ID of an uncertain earlier create of key ("" =
// none, or that create was ID-less).
func (p *IDPool) takePendingID(key string) string {
	if p == nil || key == "" {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.pending[key]
	if !ok || time.Since(e.at) > pendingTTL {
		delete(p.pending, key)
		return ""
	}
	if e.id == "" {
		return ""
	}
	delete(p.pending, key)
	return e.id
}

// pendingIDLess reports an uncertain ID-less create of key.
func (p *IDPool) pendingIDLess(key string) bool {
	if p == nil || key == "" {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.pending[key]
	return ok && e.id == "" && time.Since(e.at) <= pendingTTL
}

// clearPending forgets an uncertain outcome of key (the target is resolved).
func (p *IDPool) clearPending(key string) {
	if p == nil || key == "" {
		return
	}
	p.mu.Lock()
	delete(p.pending, key)
	p.mu.Unlock()
}

// HasPending reports whether the last create of key ended uncertain (its
// object may exist although nobody saw it): a caller holding a complete
// listing taken before must not trust that listing for key.
func (p *IDPool) HasPending(key string) bool {
	if p == nil || key == "" {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.pending[key]
	return ok && time.Since(e.at) <= pendingTTL
}

// PendingKey is the logical-target key of a create (kind, parent, name).
func PendingKey(kind CreateKind, parentID, name string) string {
	if parentID == "" {
		parentID = "root"
	}
	return fmt.Sprintf("%d\x00%s\x00%s", int(kind), parentID, name)
}

// Discard empties the pool and stops using it for a while (400
// fileIdNotUsable: the IDs are not accepted for this account/target).
func (p *IDPool) Discard() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.ids = nil
	p.disabledUntil = time.Now().Add(idPoolDisableFor)
	p.mu.Unlock()
}

// Refills returns how many files.generateIds calls succeeded.
func (p *IDPool) Refills() int64 { return p.refills.Load() }

// Available returns the number of IDs currently in the pool.
func (p *IDPool) Available() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.ids)
}

// --- logical create --------------------------------------------------------

// CreateKind is the kind of a logical create.
type CreateKind int

const (
	CreateFolder CreateKind = iota
	CreateFile
	CreateCopy
)

func (k CreateKind) label() string {
	switch k {
	case CreateFolder:
		return "klasör"
	case CreateCopy:
		return "kopya"
	}
	return "dosya"
}

// CreateSpec describes what one logical create/copy intends to produce; it is
// used to decide whether an existing object may be adopted.
type CreateSpec struct {
	Kind     CreateKind
	ParentID string // "" = My Drive root
	Name     string
	// MimeType expected for the result ("" = not checked). Folders are always
	// checked against the folder MIME type.
	MimeType string
	// Size expected for a file/copy (-1 = unknown). Ignored for folders.
	Size int64
	// MD5 returns the expected md5Checksum ("" = unknown). Evaluated lazily,
	// after the upload, when the stream has been hashed.
	MD5 func() string
	// CanRedo reports whether the operation can be sent once more (a file
	// upload whose source stream has been consumed cannot). nil = always.
	CanRedo func() bool
	// Logger (optional) receives Turkish user-facing messages.
	Logger func(level, msg string)
}

// CreateResult is the outcome of CreateIdempotent.
type CreateResult struct {
	File *drive.File
	// Created: this logical operation created the object (also when it is
	// confirmed through 409 on its own pre-generated ID: that ID was handed
	// out to nobody else).
	Created bool
	// Adopted: the object already existed when it was confirmed (409 on the
	// own ID, or found by name after ErrOutcomeUnknown). Found by name means
	// it may have been created by someone else: Created is false then.
	Adopted bool
	// UsedPresetID: the object was created/confirmed with a pool ID.
	UsedPresetID bool
}

// CreateDoFunc performs the create/copy. id is the pre-generated ID to put
// into the request body (drive.File.Id), or "" for an ID-less request; ctx
// already carries the WithPresetFileID marker when id != "".
type CreateDoFunc func(ctx context.Context, id string) (*drive.File, error)

// verifyRequeryDelay is the pause before the second "not found" check of the
// verification path (S6.1: no read-after-write lag observed; this is a cheap
// safety margin).
var verifyRequeryDelay atomic.Int64 // nanoseconds

func init() { verifyRequeryDelay.Store(int64(time.Second)) }

// SetVerifyRequeryDelay changes the pause before the second "not found"
// check of the verification path (default 1 s; tests shorten it) and returns
// a function restoring the previous value.
func SetVerifyRequeryDelay(d time.Duration) (restore func()) {
	old := verifyRequeryDelay.Swap(int64(d))
	return func() { verifyRequeryDelay.Store(old) }
}

var idemLogger atomic.Pointer[func(string, string)]

// SetIdempotentCreateLogger sets the fallback logger of CreateIdempotent and
// the folder resolver (used when a CreateSpec has none).
func SetIdempotentCreateLogger(fn func(level, msg string)) {
	if fn == nil {
		idemLogger.Store(nil)
		return
	}
	idemLogger.Store(&fn)
}

func (s *CreateSpec) log(level, msg string) {
	if s.Logger != nil {
		s.Logger(level, msg)
		return
	}
	if p := idemLogger.Load(); p != nil {
		(*p)(level, msg)
	}
}

func (s *CreateSpec) expectedMD5() string {
	if s.MD5 == nil {
		return ""
	}
	return strings.TrimSpace(s.MD5())
}

// CreateIdempotent runs one logical create/copy so that retries after an
// uncertain failure never leave a duplicate (see the file comment).
//
// When an earlier create of the same logical target (kind, parent, name)
// in this process ended uncertain, its ID is reused first (WP6 review H1):
// the object it may have created is then confirmed through 409 instead of a
// second object being created under a fresh ID; after an uncertain ID-less
// create the target is looked up first.
func CreateIdempotent(ctx context.Context, srv *drive.Service, spec CreateSpec, do CreateDoFunc) (CreateResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !StrictIdempotentCreate() || srv == nil {
		f, err := do(ctx, "")
		return CreateResult{File: f, Created: err == nil}, err
	}

	pool := IDPoolFor(srv)
	key := PendingKey(spec.Kind, spec.ParentID, spec.Name)
	if pool.pendingIDLess(key) {
		// The last ID-less create of this target ended uncertain: look first.
		if res, found, err := resolveByName(ctx, srv, &spec); err != nil {
			return CreateResult{}, err
		} else if found {
			pool.clearPending(key)
			return res, nil
		}
		pool.clearPending(key)
	}

	id := pool.takePendingID(key)
	reused := id != ""
	for attempt := 0; attempt < 2; attempt++ {
		var poolErr error
		if id == "" {
			id, poolErr = pool.Next(ctx, srv)
		}
		if poolErr != nil {
			if ctx.Err() != nil {
				return CreateResult{}, ctx.Err()
			}
			break // no ID available: path (b)
		}
		f, err := do(WithPresetFileID(ctx, id), id)
		if err == nil {
			pool.clearPending(key)
			if f != nil && f.Id == "" {
				f.Id = id
			}
			return CreateResult{File: f, Created: true, UsedPresetID: true}, nil
		}
		if ctx.Err() != nil {
			// Cancelled after the request may have been sent: remember the
			// ID so the next attempt confirms instead of duplicating.
			pool.markPending(key, id)
			return CreateResult{}, err
		}
		switch {
		case IsFileIDInUse(err):
			res, aerr := adoptOwnID(ctx, srv, &spec, id, err)
			if aerr == nil {
				pool.clearPending(key)
				return res, nil
			}
			if reused && errors.Is(aerr, ErrPresetIDConflict) && (spec.CanRedo == nil || spec.CanRedo()) {
				// The earlier uncertain create left something else under
				// that ID (e.g. older content): this is a new object.
				id, reused = "", false
				continue
			}
			return CreateResult{}, aerr
		case reused && (IsFileIDNotUsable(err) || presetIDRefused(err)) && (spec.CanRedo == nil || spec.CanRedo()):
			// The remembered ID is no longer accepted (it never created
			// anything: that would be 409). Use a fresh one.
			id, reused = "", false
			continue
		case IsFileIDNotUsable(err):
			pool.Discard()
			spec.log("WARNING", i18n.Tf("log_idempotent_001", "Google Drive önceden üretilmiş kimliği kabul etmedi (fileIdNotUsable); bu hesap için kimlik havuzu boşaltıldı, '%s' kimliksiz yoldan (ad ile doğrulamalı) oluşturuluyor.", spec.Name))
		case presetIDRefused(err):
			spec.log("WARNING", i18n.Tf("log_idempotent_002", "Hedef, önceden üretilmiş kimlikle oluşturmayı reddetti (%v); '%s' bir kez kimliksiz yoldan deneniyor.", errSummary(err), spec.Name))
		default:
			// Retries with the ID are exhausted (or a permanent error). If the
			// object exists under our ID anyway, it is ours.
			if uncertainFailure(err) {
				if res, ok := confirmOwnID(ctx, srv, &spec, id); ok {
					pool.clearPending(key)
					return res, nil
				}
				pool.markPending(key, id)
			}
			return CreateResult{}, err
		}
		if spec.CanRedo != nil && !spec.CanRedo() {
			return CreateResult{}, err
		}
		break
	}
	return createWithoutID(ctx, srv, &spec, do, pool, key)
}

// resolveByName lists the intended target; exactly one adoptable match ->
// found. Several -> ErrAmbiguousTarget. Unverifiable file matches (no
// expected MD5) -> error, never adopted.
func resolveByName(ctx context.Context, srv *drive.Service, spec *CreateSpec) (CreateResult, bool, error) {
	matches, err := listIntended(ctx, srv, spec)
	if err != nil {
		return CreateResult{}, false, fmt.Errorf("%w (doğrulama sorgusu başarısız: %v)", ErrOutcomeUnknown, err)
	}
	switch {
	case len(matches) == 0:
		return CreateResult{}, false, nil
	case len(matches) > 1:
		return CreateResult{}, false, ambiguous(spec, len(matches))
	case spec.Kind != CreateFolder && spec.expectedMD5() == "":
		return CreateResult{}, false, unverifiable(spec)
	}
	spec.log("INFO", i18n.Tf("log_idempotent_003", "Belirsiz sonuçlu oluşturma doğrulandı: '%s' hedefte bulundu ve kullanılıyor (ID: %s).", spec.Name, matches[0].Id))
	return CreateResult{File: matches[0], Adopted: true}, true, nil
}

func ambiguous(spec *CreateSpec, n int) error {
	spec.log("ERROR", i18n.Tf("log_idempotent_004", "'%s' için hedef klasörde aynı adlı %d öğe bulundu; hangisinin kullanılacağı belirsiz, hiçbiri seçilmedi. Lütfen \"Mükerrer klasörleri birleştir\" aracıyla yinelenenleri birleştirip işlemi yeniden deneyin.", spec.Name, n))
	return fmt.Errorf("%w: '%s' (%d öğe)", ErrAmbiguousTarget, spec.Name, n)
}

func unverifiable(spec *CreateSpec) error {
	spec.log("ERROR", i18n.Tf("log_idempotent_005", "'%s' hedefte aynı adla bulundu ancak içeriği (MD5) doğrulanamadığı için benimsenmedi ve yeniden gönderilmedi; lütfen hedefi kontrol edip işlemi yeniden deneyin.", spec.Name))
	return fmt.Errorf("%w: '%s' hedefte var ancak içerik doğrulanamadı", ErrOutcomeUnknown, spec.Name)
}

// createWithoutID is path (b): one ID-less create; on ErrOutcomeUnknown the
// target is listed by parent and name and an exact single match is adopted
// (files only when their MD5 is known and equal).
func createWithoutID(ctx context.Context, srv *drive.Service, spec *CreateSpec, do CreateDoFunc, pool *IDPool, key string) (CreateResult, error) {
	f, err := do(ctx, "")
	if err == nil {
		return CreateResult{File: f, Created: true}, nil
	}
	if !errors.Is(err, ErrOutcomeUnknown) {
		return CreateResult{}, err
	}
	matches, lerr := listIntended(ctx, srv, spec)
	if lerr == nil && len(matches) == 0 {
		t := time.NewTimer(time.Duration(verifyRequeryDelay.Load()))
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			pool.markPending(key, "")
			return CreateResult{}, err
		}
		matches, lerr = listIntended(ctx, srv, spec)
	}
	if lerr != nil {
		pool.markPending(key, "")
		return CreateResult{}, fmt.Errorf("%w (doğrulama sorgusu başarısız: %v)", err, lerr)
	}
	switch {
	case len(matches) == 1 && (spec.Kind == CreateFolder || spec.expectedMD5() != ""):
		spec.log("INFO", i18n.Tf("log_idempotent_003", "Belirsiz sonuçlu oluşturma doğrulandı: '%s' hedefte bulundu ve kullanılıyor (ID: %s).", spec.Name, matches[0].Id))
		return CreateResult{File: matches[0], Adopted: true}, nil
	case len(matches) == 1:
		pool.markPending(key, "")
		return CreateResult{}, unverifiable(spec)
	case len(matches) == 0:
		if spec.CanRedo != nil && !spec.CanRedo() {
			pool.markPending(key, "")
			return CreateResult{}, err
		}
		f2, err2 := do(ctx, "")
		if err2 != nil {
			if errors.Is(err2, ErrOutcomeUnknown) {
				pool.markPending(key, "")
			}
			return CreateResult{}, err2
		}
		return CreateResult{File: f2, Created: true}, nil
	default:
		return CreateResult{}, ambiguous(spec, len(matches))
	}
}

const presetFields = "id, name, parents, mimeType, size, md5Checksum, modifiedTime, trashed, driveId"

// adoptOwnID handles 409 fileIdInUse on our own pool ID: the object is ours
// (the ID was handed out to nobody else) if it is what we intended.
func adoptOwnID(ctx context.Context, srv *drive.Service, spec *CreateSpec, id string, cause error) (CreateResult, error) {
	got, gerr := srv.Files.Get(id).Fields(presetFields).SupportsAllDrives(true).Context(ctx).Do()
	if gerr != nil {
		return CreateResult{}, fmt.Errorf("%w (409 fileIdInUse sonrası öğe okunamadı: %v)", cause, gerr)
	}
	if why := mismatch(ctx, srv, spec, got); why != "" {
		spec.log("ERROR", i18n.Tf("log_idempotent_006", "'%s' oluşturulurken kimlik çakışması: Drive'daki öğe beklenenle eşleşmiyor (%s); benimsenmedi.", spec.Name, why))
		return CreateResult{}, fmt.Errorf("%w: '%s' (%s)", ErrPresetIDConflict, spec.Name, why)
	}
	return CreateResult{File: got, Created: true, Adopted: true, UsedPresetID: true}, nil
}

// confirmOwnID checks, after the ID retries were exhausted, whether the
// object exists under id anyway (a later attempt with a new ID would
// duplicate it). ok=false: not found / not ours / unknown.
func confirmOwnID(ctx context.Context, srv *drive.Service, spec *CreateSpec, id string) (CreateResult, bool) {
	got, gerr := srv.Files.Get(id).Fields(presetFields).SupportsAllDrives(true).Context(ctx).Do()
	if gerr != nil || got == nil {
		return CreateResult{}, false
	}
	if mismatch(ctx, srv, spec, got) != "" {
		return CreateResult{}, false
	}
	return CreateResult{File: got, Created: true, Adopted: true, UsedPresetID: true}, true
}

// mismatch returns why got is not the object spec intended ("" = match).
func mismatch(ctx context.Context, srv *drive.Service, spec *CreateSpec, got *drive.File) string {
	if got == nil {
		return "öğe yok"
	}
	if got.Trashed {
		return "öğe çöp kutusunda"
	}
	if got.Name != spec.Name {
		return fmt.Sprintf("ad farklı: %q", got.Name)
	}
	isFolder := got.MimeType == driveFolderMime
	if spec.Kind == CreateFolder && !isFolder {
		return "öğe klasör değil"
	}
	if spec.Kind != CreateFolder && isFolder {
		return "öğe bir klasör"
	}
	if spec.Kind != CreateFolder && spec.MimeType != "" && got.MimeType != "" && !strings.EqualFold(got.MimeType, spec.MimeType) {
		return fmt.Sprintf("tür farklı: %s", got.MimeType)
	}
	if !hasParent(ctx, srv, got.Parents, spec.ParentID) {
		return "üst klasör farklı"
	}
	if spec.Kind != CreateFolder {
		if want := spec.expectedMD5(); want != "" && got.Md5Checksum != "" && !strings.EqualFold(want, got.Md5Checksum) {
			return "MD5 farklı"
		}
		if spec.Size >= 0 && got.Md5Checksum != "" && got.Size != spec.Size {
			return fmt.Sprintf("boyut farklı: %d", got.Size)
		}
	}
	return ""
}

const driveFolderMime = "application/vnd.google-apps.folder"

func hasParent(ctx context.Context, srv *drive.Service, parents []string, want string) bool {
	if want == "" {
		want = "root"
	}
	for _, p := range parents {
		if p == want {
			return true
		}
	}
	if want != "root" || len(parents) == 0 {
		return false
	}
	// "root" is an alias: Drive reports the real ID of My Drive.
	root, err := srv.Files.Get("root").Fields("id").Context(ctx).Do()
	if err != nil || root == nil {
		return false
	}
	for _, p := range parents {
		if p == root.Id {
			return true
		}
	}
	return false
}

// listIntended lists non-trashed items named spec.Name under spec.ParentID
// of the intended kind; for files, items whose size/md5 contradict the
// expectation are left out.
func listIntended(ctx context.Context, srv *drive.Service, spec *CreateSpec) ([]*drive.File, error) {
	parent := spec.ParentID
	if parent == "" {
		parent = "root"
	}
	q := fmt.Sprintf("'%s' in parents and name = '%s' and trashed = false", EscapeDriveQueryLiteral(parent), EscapeDriveQueryLiteral(spec.Name))
	if spec.Kind == CreateFolder {
		q += " and mimeType = '" + driveFolderMime + "'"
	} else {
		q += " and mimeType != '" + driveFolderMime + "'"
	}
	var out []*drive.File
	pageToken := ""
	for {
		call := srv.Files.List().Q(q).Fields("nextPageToken, files(id, name, parents, mimeType, size, md5Checksum, modifiedTime)").
			SupportsAllDrives(true).IncludeItemsFromAllDrives(true).PageSize(100).Context(ctx)
		if pageToken != "" {
			call = call.PageToken(pageToken)
		}
		res, err := call.Do()
		if err != nil {
			return nil, err
		}
		for _, f := range res.Files {
			if f == nil || f.Name != spec.Name {
				continue
			}
			if spec.Kind != CreateFolder {
				// A file is adoptable by name only with the same content: an
				// item without md5Checksum cannot be proven equal.
				if want := spec.expectedMD5(); want != "" && !strings.EqualFold(want, f.Md5Checksum) {
					continue
				}
				if spec.Size >= 0 && f.Md5Checksum != "" && f.Size != spec.Size {
					continue
				}
			}
			out = append(out, f)
		}
		if res.NextPageToken == "" || len(out) > 1 {
			return out, nil
		}
		pageToken = res.NextPageToken
	}
}

// --- error predicates ------------------------------------------------------

func googleReasons(err error) (int, []string) {
	var gErr *googleapi.Error
	if !errors.As(err, &gErr) || gErr == nil {
		return 0, nil
	}
	var rs []string
	for _, it := range gErr.Errors {
		rs = append(rs, it.Reason)
	}
	if len(rs) == 0 {
		rs = reasonsFromBody([]byte(gErr.Body))
	}
	return gErr.Code, rs
}

func hasReason(rs []string, want string) bool {
	for _, r := range rs {
		if strings.EqualFold(r, want) {
			return true
		}
	}
	return false
}

// IsFileIDInUse reports a 409 fileIdInUse answer (the pre-generated ID is
// already taken; nothing was created by this request).
func IsFileIDInUse(err error) bool {
	code, rs := googleReasons(err)
	return code == http.StatusConflict && (hasReason(rs, "fileIdInUse") || len(rs) == 0)
}

// IsFileIDNotUsable reports a 400 fileIdNotUsable answer.
func IsFileIDNotUsable(err error) bool {
	code, rs := googleReasons(err)
	return code == http.StatusBadRequest && hasReason(rs, "fileIdNotUsable")
}

// presetIDRefused: a definitive refusal that may be caused by the preset ID
// itself (e.g. a Shared Drive target not accepting it; not verified on real
// Drive): any other 400, or a 403 that is neither a quota/rate limit nor
// storage full. The ID-less path is tried once.
func presetIDRefused(err error) bool {
	code, _ := googleReasons(err)
	switch code {
	case http.StatusBadRequest:
		return true
	case http.StatusForbidden:
		switch Classify(err).Class {
		case ClassPermissionDenied, ClassUnknown:
			return true
		}
	}
	return false
}

// uncertainFailure: the request may have been applied (5xx / network after
// the retries).
func uncertainFailure(err error) bool {
	if errors.Is(err, ErrOutcomeUnknown) {
		return true
	}
	switch Classify(err).Class {
	case ClassTransient, ClassNetwork, ClassUnknown:
		return true
	}
	return false
}

func errSummary(err error) string {
	code, rs := googleReasons(err)
	if code != 0 {
		return fmt.Sprintf("HTTP %d %s", code, strings.Join(rs, ","))
	}
	return err.Error()
}
