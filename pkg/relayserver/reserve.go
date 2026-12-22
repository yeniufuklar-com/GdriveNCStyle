package relayserver

import (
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
// per job, which target paths that job has written or started to write. The
// latter mirrors relay_writes, which is stored first.
//
// Lock order: mu is a leaf; nothing is called while holding it. Nobody waits
// for a reservation: an item that cannot get its files goes back to the queue
// and is passed over until they are free.
type pathLocks struct {
	mu      sync.Mutex
	held    map[string]bool
	blocked map[int64][]string          // item ID -> keys it could not get
	written map[string]map[string]int64 // job ID -> target key -> item ID
	loaded  map[string]bool             // jobs whose persisted paths are all in written
	forgets uint64                      // raised by forgetJob; outdates a running load
}

func newPathLocks() *pathLocks {
	return &pathLocks{
		held:    make(map[string]bool),
		blocked: make(map[int64][]string),
		written: make(map[string]map[string]int64),
		loaded:  make(map[string]bool),
	}
}

// lease is the set of reservations of one item. It is not safe for concurrent use.
type lease struct {
	l    *pathLocks
	keys []string
}

// acquire reserves all keys together. When one is taken it reserves nothing and
// remembers what the item is waiting for.
func (l *pathLocks) acquire(itemID int64, keys ...string) (*lease, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		if l.held[k] {
			l.blocked[itemID] = keys
			return nil, false
		}
	}
	delete(l.blocked, itemID)
	ls := &lease{l: l}
	for _, k := range keys {
		if !l.held[k] { // keys may repeat
			l.held[k] = true
			ls.keys = append(ls.keys, k)
		}
	}
	return ls, true
}

// blockedItems returns the items that still cannot get their files.
func (l *pathLocks) blockedItems() []int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []int64
	for id, keys := range l.blocked {
		busy := false
		for _, k := range keys {
			busy = busy || l.held[k]
		}
		if busy {
			out = append(out, id)
		} else {
			delete(l.blocked, id)
		}
	}
	return out
}

func (l *pathLocks) free(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		delete(l.held, k)
	}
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

// detach keeps key reserved beyond this lease; the caller frees it later.
func (ls *lease) detach(key string) bool {
	for i, k := range ls.keys {
		if k == key {
			ls.keys = append(ls.keys[:i], ls.keys[i+1:]...)
			return true
		}
	}
	return false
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

func (l *pathLocks) forgetJob(jobID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.forgets++
	delete(l.written, jobID)
	delete(l.loaded, jobID)
}

// loadWritten reads, once per job, the persisted target paths. They are merged
// and the job marked loaded in one step; a read overtaken by forgetJob is
// thrown away and repeated.
func (e *Engine) loadWritten(jobID string, dst cloudrelay.RemoteSpec) error {
	l := e.locks
	for {
		l.mu.Lock()
		loaded, forgets := l.loaded[jobID], l.forgets
		l.mu.Unlock()
		if loaded {
			return nil
		}
		records, err := e.store.ListWrittenDstPaths(jobID)
		if err != nil {
			return err
		}
		if e.afterPathsRead != nil {
			e.afterPathsRead()
		}
		l.mu.Lock()
		if l.forgets != forgets {
			l.mu.Unlock()
			continue
		}
		if l.written[jobID] == nil {
			l.written[jobID] = make(map[string]int64)
		}
		for _, rec := range records {
			l.written[jobID][targetKey(dst, rec.rel)] = rec.itemID
		}
		l.loaded[jobID] = true
		l.mu.Unlock()
		return nil
	}
}

// writtenByOther reports whether another item of the job wrote key. It answers
// only from a loaded map, so a forgetJob at any earlier moment costs a reload.
func (e *Engine) writtenByOther(jobID string, dst cloudrelay.RemoteSpec, key string, itemID int64) (bool, error) {
	l := e.locks
	for {
		if err := e.loadWritten(jobID, dst); err != nil {
			return false, err
		}
		l.mu.Lock()
		if !l.loaded[jobID] {
			l.mu.Unlock()
			continue
		}
		owner, ok := l.written[jobID][key]
		l.mu.Unlock()
		return ok && owner != itemID, nil
	}
}
