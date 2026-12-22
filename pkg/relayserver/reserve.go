package relayserver

import (
	"context"
	"fmt"
	"path"
	"strings"
	"sync"

	"gdrive_mirror_wails/pkg/cloudrelay"
)

// targetKey identifies one file of one remote for reservations. It is built
// from non-secret fields only (no user name, password, token or key). Keys are
// deliberately coarse and case-insensitive: two different files sharing a key
// are merely transferred one after the other.
func targetKey(spec cloudrelay.RemoteSpec, rel string) string {
	param := func(name string) string {
		if v, ok := spec.Params[name]; ok && v != nil {
			return strings.TrimSpace(fmt.Sprint(v))
		}
		return ""
	}
	var remote string
	switch host := strings.TrimSuffix(param("host"), "."); {
	case host != "":
		remote = spec.Type + "|" + host + "|" + param("port")
	case spec.Type == "drive":
		// A folder ID is unique across Drive accounts, while the account key
		// is a name local to one PC, so the root folder alone identifies it.
		root := param("root_folder_id")
		if root == "root" {
			root = ""
		}
		remote = "drive|" + root
	default:
		remote = spec.Type + "|" + spec.Label
	}
	full := path.Clean("/" + strings.ReplaceAll(param("_root")+"/"+rel, "\\", "/"))
	return strings.ToLower(remote + "|" + full)
}

// pathLocks holds the engine-wide in-flight reservations of remote files and,
// per job, which target paths that job has already written.
//
// Lock order: mu is a leaf; nothing is called while holding it. A goroutine
// only ever waits for reservations while it holds none, so there is no
// deadlock: acquire takes all its keys at once, and a lease that already holds
// keys can only try further ones.
type pathLocks struct {
	mu       sync.Mutex
	held     map[string]bool
	released chan struct{}               // closed and replaced whenever a key is freed
	written  map[string]map[string]int64 // job ID -> target key -> item ID
	loaded   map[string]bool             // jobs whose persisted paths were read
}

func newPathLocks() *pathLocks {
	return &pathLocks{
		held:     make(map[string]bool),
		released: make(chan struct{}),
		written:  make(map[string]map[string]int64),
		loaded:   make(map[string]bool),
	}
}

// lease is the set of reservations of one item. It is not safe for concurrent use.
type lease struct {
	l    *pathLocks
	keys []string
}

// acquire reserves all keys together, waiting until every one of them is free.
func (l *pathLocks) acquire(ctx context.Context, keys ...string) (*lease, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		l.mu.Lock()
		busy := false
		for _, k := range keys {
			busy = busy || l.held[k]
		}
		if !busy {
			ls := &lease{l: l}
			for _, k := range keys {
				if !l.held[k] { // keys may repeat
					l.held[k] = true
					ls.keys = append(ls.keys, k)
				}
			}
			l.mu.Unlock()
			return ls, nil
		}
		released := l.released
		l.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-released:
		}
	}
}

func (l *pathLocks) free(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		delete(l.held, k)
	}
	close(l.released)
	l.released = make(chan struct{})
}

// try reserves one more key without ever waiting.
func (ls *lease) try(key string) bool {
	ls.l.mu.Lock()
	defer ls.l.mu.Unlock()
	if ls.l.held[key] {
		return false
	}
	ls.l.held[key] = true
	ls.keys = append(ls.keys, key)
	return true
}

// drop gives back the key taken by the last successful try.
func (ls *lease) drop() {
	last := ls.keys[len(ls.keys)-1]
	ls.keys = ls.keys[:len(ls.keys)-1]
	ls.l.free(last)
}

func (ls *lease) release() {
	ls.l.free(ls.keys...)
	ls.keys = nil
}

func (l *pathLocks) markWritten(jobID, key string, itemID int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.written[jobID] == nil {
		l.written[jobID] = make(map[string]int64)
	}
	l.written[jobID][key] = itemID
}

// writtenByOther reports whether another item of the job wrote key.
func (l *pathLocks) writtenByOther(jobID, key string, itemID int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	owner, ok := l.written[jobID][key]
	return ok && owner != itemID
}

func (l *pathLocks) forgetJob(jobID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.written, jobID)
	delete(l.loaded, jobID)
}

// loadWritten reads, once per job, the target paths persisted by items that
// already wrote their copy (the source of truth after a restart).
func (e *Engine) loadWritten(jobID string, dst cloudrelay.RemoteSpec) error {
	e.locks.mu.Lock()
	loaded := e.locks.loaded[jobID]
	e.locks.mu.Unlock()
	if loaded {
		return nil
	}
	paths, err := e.store.ListWrittenDstPaths(jobID)
	if err != nil {
		return err
	}
	for itemID, rel := range paths {
		e.locks.markWritten(jobID, targetKey(dst, rel), itemID)
	}
	e.locks.mu.Lock()
	e.locks.loaded[jobID] = true
	e.locks.mu.Unlock()
	return nil
}
