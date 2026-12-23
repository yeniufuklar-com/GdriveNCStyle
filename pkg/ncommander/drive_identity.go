package ncommander

// A Drive path does not identify a file: several items of one folder may share
// a name. Files are therefore read, proven and deleted by the ID they were
// listed (or picked) with; paths are only what the user sees.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"gdrive_mirror_wails/pkg/i18n"

	"google.golang.org/api/drive/v3"
)

type listedSourceKey struct{}

// withListedSource lets "id:" lookups of entry's file use its listing instead
// of one files.get each.
func withListedSource(ctx context.Context, entry *FileEntry) context.Context {
	return context.WithValue(ctx, listedSourceKey{}, entry)
}

// freshSource makes "id:" lookups ask Drive again: for a proof that permits
// deleting a source whose bytes were not read.
func freshSource(ctx context.Context) context.Context {
	if ctx.Value(listedSourceKey{}) == nil {
		return ctx
	}
	return withListedSource(ctx, nil)
}

func listedSource(ctx context.Context, id string) *FileEntry {
	entry, _ := ctx.Value(listedSourceKey{}).(*FileEntry)
	if entry == nil || id == "" || entry.DriveID != id {
		return nil
	}
	return entry
}

// driveFileOf is the metadata a listing gave for entry.
func driveFileOf(entry *FileEntry) *drive.File {
	f := &drive.File{
		Id:          entry.DriveID,
		Name:        entry.driveName,
		Size:        entry.Size,
		Md5Checksum: entry.Md5Checksum,
		MimeType:    entry.MimeType,
	}
	if f.Name == "" {
		f.Name = entry.Name
	}
	if entry.SharedBy != "" {
		f.SharingUser = &drive.User{EmailAddress: entry.SharedBy}
	}
	if entry.ModifiedUtc != nil {
		f.ModifiedTime = entry.ModifiedUtc.Format(time.RFC3339Nano)
	}
	return f
}

// driveListing indexes one listed Drive folder by ID and by name.
type driveListing struct {
	entries     []FileEntry
	byID        map[string]int
	files, dirs map[string]int // how many entries have the name
}

// newDriveListing returns nil for sources whose paths are unique.
func newDriveListing(kind FileSourceKind, entries []FileEntry) *driveListing {
	if kind != SourceGDrive {
		return nil
	}
	l := &driveListing{entries: entries, byID: make(map[string]int, len(entries)), files: make(map[string]int, len(entries)), dirs: map[string]int{}}
	for i := range entries {
		if entries[i].IsVirtual {
			continue
		}
		if entries[i].DriveID != "" {
			l.byID[entries[i].DriveID] = i
		}
		if entries[i].IsDir {
			l.dirs[entries[i].Name]++
		} else {
			l.files[entries[i].Name]++
		}
	}
	return l
}

// shared reports that more than one entry is called name.
func (l *driveListing) shared(name string) bool {
	return l != nil && l.files[name]+l.dirs[name] > 1
}

func (l *driveListing) withID(id string) *FileEntry {
	if l == nil || id == "" {
		return nil
	}
	if i, ok := l.byID[id]; ok {
		return &l.entries[i]
	}
	return nil
}

// driveItemParent splits a Drive item's path; a picked name may contain "/".
func driveItemParent(item QueueItemDetail) (dir, name string) {
	if item.DriveID != "" && strings.Contains(item.Name, "/") {
		if dir, ok := strings.CutSuffix(item.Path, "/"+item.Name); ok {
			return normalizeVirtualPath(dir), item.Name
		}
	}
	norm := normalizeVirtualPath(item.Path)
	return path.Dir(norm), path.Base(norm)
}

// selectedItem reads one selected item: a plain path, or a JSON item detail
// (which can name the picked Drive ID).
func selectedItem(raw string) QueueItemDetail {
	if s := strings.TrimSpace(raw); strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
		var d QueueItemDetail
		if json.Unmarshal([]byte(s), &d) == nil && d.Path != "" {
			return d
		}
	}
	return QueueItemDetail{Path: raw}
}

func errAmbiguousDrivePath(p string) error {
	return errors.New(i18n.Tf("log_operations_085", "NCommander: '%s' yolunda aynı adlı birden fazla Drive öğesi var; hangisinin istendiği belli olmadığı için işlem yapılmadı. Klasörü yenileyin, dosyayı seçip yeniden deneyin.", p))
}

// errTwinFolders: folders are walked by path, which would pick one of them.
func errTwinFolders(p string) error {
	return errors.New(i18n.Tf("log_operations_088", "NCommander: '%s' yolunda aynı adlı birden fazla Drive klasörü var; içerikleri birbirinden ayırt edilemediği için aktarılmadı. Birinin adını değiştirip yeniden deneyin.", p))
}

// driveSelection finds selected Drive items; each parent folder is listed once.
type driveSelection struct {
	fs    FileSource
	lists map[string]*driveListing
}

// find returns the listed entry an item means (nil: no entry has its ID or
// name; letter case is ignored only when no name is exact) and whether other entries share its path.
func (d *driveSelection) find(ctx context.Context, item QueueItemDetail) (*FileEntry, bool, error) {
	dir, name := driveItemParent(item)
	l := d.lists[dir]
	if l == nil {
		entries, err := d.fs.List(ctx, dir)
		if err != nil {
			return nil, false, err
		}
		l = newDriveListing(SourceGDrive, entries)
		if d.lists == nil {
			d.lists = map[string]*driveListing{}
		}
		d.lists[dir] = l
	}
	if item.DriveID != "" {
		entry := l.withID(item.DriveID)
		return entry, entry != nil && l.shared(entry.Name), nil
	}
	exact := l.files[name]+l.dirs[name] > 0
	var found *FileEntry
	n := 0
	for i := range l.entries {
		if e := &l.entries[i]; !e.IsVirtual && (e.Name == name || !exact && strings.EqualFold(e.Name, name)) {
			if n++; found == nil {
				found = e
			}
		}
	}
	return found, n > 1, nil
}

// locate is find for an operation on exactly one item. It returns the path to
// use ("id:" once the item is known) and a context carrying its listing.
func (d *driveSelection) locate(ctx context.Context, item QueueItemDetail) (context.Context, string, error) {
	if d.fs.Kind() != SourceGDrive || strings.HasPrefix(item.Path, "id:") || item.Path == "root" ||
		isSharedWithMeRoot(item.Path) || normalizeVirtualPath(item.Path) == "/" {
		return ctx, item.Path, nil
	}
	entry, shared, err := d.find(ctx, item)
	switch {
	case err != nil:
		return ctx, "", err
	case entry == nil && item.DriveID != "":
		return ctx, "", fmt.Errorf("Drive üzerinde dosya bulunamadı (%s): %w", item.Path, os.ErrNotExist)
	case entry == nil || entry.DriveID == "":
		return ctx, item.Path, nil
	case shared && item.DriveID == "":
		return ctx, "", errAmbiguousDrivePath(item.Path)
	}
	return withListedSource(ctx, entry), "id:" + entry.DriveID, nil
}

// setDriveSource ties the task to the listed Drive file. twin: other entries
// share its path.
func (t *TransferTask) setDriveSource(entry FileEntry, twin bool) {
	if t.SourceFs.Kind() == SourceGDrive && entry.DriveID != "" {
		t.sourceID, t.listed, t.twin = entry.DriveID, &entry, twin
	}
}

// refuseRelayTwins refuses to hand a selected Drive file that shares its path
// to the relay server, which reads by path.
func refuseRelayTwins(ctx context.Context, src FileSource, items []string) error {
	if src.Kind() != SourceGDrive {
		return nil
	}
	sel := driveSelection{fs: src}
	for _, raw := range items {
		item := selectedItem(raw)
		if strings.HasPrefix(item.Path, "id:") || isSharedWithMeRoot(item.Path) || normalizeVirtualPath(item.Path) == "/" {
			continue
		}
		entry, shared, err := sel.find(ctx, item)
		if err != nil {
			return err
		}
		if shared && !entry.IsDir {
			return errors.New(i18n.Tf("log_operations_083", "NCommander: '%s' yolunda aynı adlı birden fazla Drive dosyası var; bulut rölesi bunları ayırt edemediği için aktarılmadı. Birinin adını değiştirip yeniden deneyin.", item.Path))
		}
	}
	return nil
}
