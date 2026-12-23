package ncommander

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// virtualSource is a remote source ("/"-paths below a disk folder) whose names
// may hold characters the host file system refuses, as
// cloud and server storage does for a Windows user. Only the methods a job calls on its source exist;
// any other one panics (nil FileSource).
type virtualSource struct {
	FileSource
	kind FileSourceKind
	root string
	disk *LocalFileSource
}

func newVirtualSource(kind FileSourceKind, root string) *virtualSource {
	return &virtualSource{kind: kind, root: root, disk: NewLocalFileSource()}
}

// host maps a source path to the file that holds it.
func (s *virtualSource) host(p string) string {
	out := s.root
	for _, seg := range strings.Split(p, "/") {
		if seg == "" {
			continue
		}
		var b strings.Builder
		for _, r := range seg {
			if r < ' ' || strings.ContainsRune(`<>:"\|?*%`, r) {
				fmt.Fprintf(&b, "%%%02X", r)
			} else {
				b.WriteRune(r)
			}
		}
		out = filepath.Join(out, b.String())
	}
	return out
}

func (s *virtualSource) entry(e FileEntry, dir string) FileEntry {
	if name, err := url.PathUnescape(e.Name); err == nil && e.Name != ".." {
		e.Name = name
	}
	e.FullPath = path.Join(dir, e.Name)
	return e
}

func (s *virtualSource) Kind() FileSourceKind { return s.kind }

func (s *virtualSource) List(ctx context.Context, p string) ([]FileEntry, error) {
	entries, err := s.disk.List(ctx, s.host(p))
	for i := range entries {
		entries[i] = s.entry(entries[i], p)
	}
	return entries, err
}

func (s *virtualSource) Stat(ctx context.Context, p string) (*FileEntry, error) {
	e, err := s.disk.Stat(ctx, s.host(p))
	if err != nil || e == nil {
		return nil, err
	}
	out := s.entry(*e, path.Dir(p))
	if s.kind == SourceDropbox && !out.IsDir {
		// Like Dropbox, tell the content hash: retries compare by it.
		if out.ContentHash, err = dropboxContentHashOf(ctx, s.disk, s.host(p), nil); err != nil {
			return nil, err
		}
	}
	return &out, nil
}

func (s *virtualSource) Download(ctx context.Context, p string, w io.Writer, progress func(int64, int64)) error {
	return s.disk.Download(ctx, s.host(p), w, progress)
}

func (s *virtualSource) Exists(ctx context.Context, p string) (bool, error) {
	return s.disk.Exists(ctx, s.host(p))
}

func (s *virtualSource) Delete(ctx context.Context, p string) error {
	return s.disk.Delete(ctx, s.host(p))
}

func (s *virtualSource) RemoveEmptyDirectory(ctx context.Context, p string) error {
	return s.disk.RemoveEmptyDirectory(ctx, s.host(p))
}

// oddNames is a source that can hold every name of a test.
type oddNames struct {
	fs   FileSource
	root string // folder of the test's files, in source form
	host func(string) string
}

func (o oddNames) join(names ...string) string {
	p := o.root
	for _, n := range names {
		p = joinPath(o.fs.Kind(), p, n)
	}
	return p
}

func (o oddNames) write(t *testing.T, content string, names ...string) string {
	t.Helper()
	p := o.join(names...)
	writeTestFile(t, o.host(p), content)
	return p
}

// resolve is a SourceResolver that knows the source and the local disk.
func (o oddNames) resolve(kind string) (FileSource, error) {
	if kind == string(o.fs.Kind()) {
		return o.fs, nil
	}
	return NewLocalFileSource(), nil
}

// eachOddSource runs the test with a remote source and, where the file system
// allows such names, also with the local disk.
func eachOddSource(t *testing.T, run func(t *testing.T, on func(root string) oddNames)) {
	t.Run("remote source", func(t *testing.T) {
		run(t, func(root string) oddNames {
			v := newVirtualSource(SourceDropbox, root)
			return oddNames{fs: v, root: "/", host: v.host}
		})
	})
	t.Run("local source", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Windows file systems cannot hold names with ':', '?' or control characters")
		}
		run(t, func(root string) oddNames {
			return oddNames{fs: NewLocalFileSource(), root: root, host: func(p string) string { return p }}
		})
	})
}
