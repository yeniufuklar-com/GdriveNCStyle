package ncommander

import (
	"context"
	"io"
	"time"
)

// FileSource is the unified interface for all backends (Local, Google Drive, FTP, SFTP)
type FileSource interface {
	Kind() FileSourceKind
	List(ctx context.Context, path string) ([]FileEntry, error)
	Download(ctx context.Context, remotePath string, target io.Writer, progress func(transferred int64, total int64)) error
	Upload(ctx context.Context, source io.Reader, remotePath string, totalBytes int64, modTime *time.Time, progress func(transferred int64, total int64)) error
	Delete(ctx context.Context, path string) error
	CreateDirectory(ctx context.Context, path string) error
	RemoveEmptyDirectory(ctx context.Context, path string) error
	Exists(ctx context.Context, path string) (bool, error)
	Stat(ctx context.Context, path string) (*FileEntry, error)
	Rename(ctx context.Context, oldPath string, newName string) error
	GetContent(ctx context.Context, path string) (string, error)
	SaveContent(ctx context.Context, path string, content string) error
	OpenDefault(ctx context.Context, path string) error
}

// contextReader wraps an io.Reader and checks context cancellation before each Read
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (cr *contextReader) Read(p []byte) (int, error) {
	if cr.ctx != nil && cr.ctx.Err() != nil {
		return 0, cr.ctx.Err()
	}
	return cr.r.Read(p)
}

// NameReserver is optionally implemented by FileSource types that maintain
// an authoritative in-memory index or pre-allocation registry.
type NameReserver interface {
	// ReserveName attempts to reserve a target filename in the specified directory.
	// Returns ok=true and a release func if reserved; ok=false if already taken or reserved.
	ReserveName(dir, name string) (ok bool, release func())
}

type reservedTargetContextKey struct{}

type reservedTarget struct {
	kind FileSourceKind
	path string
}

// WithReservedTarget returns a context marking targetPath as reserved by caller.
func WithReservedTarget(ctx context.Context, kind FileSourceKind, targetPath string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, reservedTargetContextKey{}, reservedTarget{
		kind: kind,
		path: normalizeVirtualPath(targetPath),
	})
}

// isTargetReservedInContext checks if targetPath was marked as reserved in ctx.
func isTargetReservedInContext(ctx context.Context, kind FileSourceKind, targetPath string) bool {
	if ctx == nil {
		return false
	}
	val := ctx.Value(reservedTargetContextKey{})
	if val == nil {
		return false
	}
	rt, ok := val.(reservedTarget)
	if !ok {
		return false
	}
	if rt.kind != "" && kind != "" && rt.kind != kind {
		return false
	}
	return rt.path == normalizeVirtualPath(targetPath)
}

