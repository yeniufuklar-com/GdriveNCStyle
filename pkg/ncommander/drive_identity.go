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
	"slices"
	"strings"
	"time"

	"gdrive_mirror_wails/pkg/i18n"

	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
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

// errNestedTwinFolders is errTwinFolders for folders found inside an item: a
// renamed one is not part of a retry, only of a new transfer of their parent.
func errNestedTwinFolders(p string) error {
	return errors.New(i18n.Tf("log_operations_089", "NCommander: '%s' yolunda aynı adlı birden fazla Drive klasörü var; içerikleri birbirinden ayırt edilemediği için hiçbiri aktarılmadı. Birinin adını değiştirip üst klasörü yeniden aktarın.", p))
}

// nestedTwinFolders is the one task that reports the same-named folders at
// child's path. It fails; a move then keeps every folder above them.
func nestedTwinFolders(op OperationType, srcFs FileSource, child FileEntry, tgtFs FileSource, tgtDir string) TransferTask {
	return TransferTask{SourceFs: srcFs, SourcePath: child.FullPath, SourceName: child.Name, TargetFs: tgtFs, TargetDir: tgtDir,
		RelativePath: child.Name, Op: op, twin: true, refusal: errNestedTwinFolders(child.FullPath).Error()}
}

// driveSelection finds selected Drive items; each parent folder is listed once.
type driveSelection struct {
	fs FileSource
	// single: one item is selected; a file then costs a files.get instead of
	// the listing of its folder.
	single bool
	lists  map[string]*driveListing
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
	var entry *FileEntry
	var shared, known bool
	var err error
	if gd, ok := d.fs.(*GDriveFileSource); ok && d.single && item.DriveID != "" && !item.IsDir {
		entry, known, err = gd.pickedFile(ctx, item)
	}
	if !known && err == nil {
		entry, shared, err = d.find(ctx, item)
	}
	if entry != nil && item.DriveID != "" && !entry.IsDir {
		if _, name := driveItemParent(item); entry.Name != name {
			entry = nil // renamed since it was picked
		}
	}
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

// pickedFile asks Drive for one picked file: nil when it is gone, trashed or no
// longer in its folder. known=false: only a listing can tell.
func (s *GDriveFileSource) pickedFile(ctx context.Context, item QueueItemDetail) (entry *FileEntry, known bool, err error) {
	dir, _ := driveItemParent(item)
	srv := s.Service()
	if srv == nil || s.isSingleFileLink() || isSharedWithMeRoot(dir) {
		return nil, false, nil
	}
	parentID, err := s.ResolveFolderID(ctx, dir)
	if err != nil {
		return nil, true, err
	}
	call := srv.Files.Get(item.DriveID).Context(ctx).Fields("id, name, mimeType, size, modifiedTime, md5Checksum, parents, trashed").SupportsAllDrives(true)
	s.applyResourceKeys(call.Header())
	f, err := call.Do()
	var gErr *googleapi.Error
	if errors.As(err, &gErr) && gErr.Code == 404 {
		return nil, true, nil
	}
	if err != nil {
		return nil, true, err
	}
	if f.Trashed {
		return nil, true, nil
	}
	if f.MimeType == FolderMimeType || !slices.Contains(f.Parents, parentID) {
		// No parents (shared items), or "root", which Drive reports by its
		// real ID: the listing decides.
		return nil, f.MimeType != FolderMimeType && len(f.Parents) > 0 && parentID != "root", nil
	}
	name := getVirtualDisplayName(f.Name, f.MimeType)
	entry = &FileEntry{Name: name, FullPath: path.Join(dir, name), Size: f.Size, DriveID: f.Id, MimeType: f.MimeType,
		Md5Checksum: f.Md5Checksum, driveName: f.Name, driveParentID: parentID}
	if t, tErr := time.Parse(time.RFC3339, f.ModifiedTime); tErr == nil {
		entry.ModifiedUtc = &t
	}
	return entry, true, nil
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
