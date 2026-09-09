package ncommander

import (
	"context"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// OperationsService manages file copy, move, delete, and streaming transfers
type OperationsService struct {
	mu           sync.Mutex
	activeCancel context.CancelFunc
}

func NewOperationsService() *OperationsService {
	return &OperationsService{}
}

func (op *OperationsService) SetCancel(cancel context.CancelFunc) {
	op.mu.Lock()
	defer op.mu.Unlock()
	op.activeCancel = cancel
}

func (op *OperationsService) Cancel() {
	op.mu.Lock()
	defer op.mu.Unlock()
	if op.activeCancel != nil {
		op.activeCancel()
		op.activeCancel = nil
	}
}

// StreamCopy copies a file from sourceFs to targetFs using in-memory io.Pipe
func (op *OperationsService) StreamCopy(
	ctx context.Context,
	sourceFs FileSource,
	sourcePath string,
	targetFs FileSource,
	targetPath string,
	size int64,
	modTime *time.Time,
	onProgress func(transferred int64, total int64),
) error {
	pr, pw := io.Pipe()

	errChan := make(chan error, 2)

	go func() {
		err := sourceFs.Download(ctx, sourcePath, pw, func(transferred, total int64) {
			if onProgress != nil {
				onProgress(transferred, size)
			}
		})
		_ = pw.CloseWithError(err)
		errChan <- err
	}()

	go func() {
		err := targetFs.Upload(ctx, pr, targetPath, size, modTime, nil)
		_ = pr.CloseWithError(err)
		errChan <- err
	}()

	err1 := <-errChan
	err2 := <-errChan

	if err1 != nil && err1 != io.EOF {
		return err1
	}
	if err2 != nil && err2 != io.EOF {
		return err2
	}
	return nil
}

// GenerateUniqueName generates a unique name if a file conflict occurs (e.g., file (1).txt)
func (op *OperationsService) GenerateUniqueName(ctx context.Context, targetFs FileSource, targetDir string, baseName string) string {
	ext := filepath.Ext(baseName)
	nameOnly := strings.TrimSuffix(baseName, ext)

	counter := 1
	for {
		candidate := fmt.Sprintf("%s (%d)%s", nameOnly, counter, ext)
		candPath := joinPath(targetFs.Kind(), targetDir, candidate)
		exists, _ := targetFs.Exists(ctx, candPath)
		if !exists {
			return candidate
		}
		counter++
		if counter > 9999 {
			return fmt.Sprintf("%s_%d%s", nameOnly, time.Now().Unix(), ext)
		}
	}
}

func joinPath(kind FileSourceKind, dir, file string) string {
	if kind == SourceLocal {
		return filepath.Join(dir, file)
	}
	return path.Join(dir, file)
}

func isSubPath(kind FileSourceKind, parent, sub string) bool {
	if kind == SourceLocal {
		pClean := strings.ToLower(filepath.Clean(parent))
		sClean := strings.ToLower(filepath.Clean(sub))
		if pClean == sClean {
			return true
		}
		return strings.HasPrefix(sClean, pClean+string(filepath.Separator))
	}
	pNorm := strings.ToLower(normalizeVirtualPath(parent))
	sNorm := strings.ToLower(normalizeVirtualPath(sub))
	if pNorm == sNorm {
		return true
	}
	return strings.HasPrefix(sNorm, strings.TrimSuffix(pNorm, "/")+"/")
}

// CopyEntry recursively copies an entry (file or folder) from sourceFs to targetFs
func (op *OperationsService) CopyEntry(
	ctx context.Context,
	sourceFs FileSource,
	entry FileEntry,
	targetFs FileSource,
	targetDir string,
	conflict ConflictAction,
	onProgress func(p TransferProgress),
	currentIdx *int,
	totalCount int,
) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	targetPath := joinPath(targetFs.Kind(), targetDir, entry.Name)

	// Subpath check if sources are the same
	if sourceFs.Kind() == targetFs.Kind() && isSubPath(sourceFs.Kind(), entry.FullPath, targetPath) {
		return fmt.Errorf("kaynak ve hedef aynı ya da iç içe olamaz: %s -> %s", entry.FullPath, targetPath)
	}

	if entry.IsDir {
		_ = targetFs.CreateDirectory(ctx, targetPath)
		children, err := sourceFs.List(ctx, entry.FullPath)
		if err != nil {
			return err
		}

		for _, child := range children {
			if child.Name == ".." {
				continue
			}
			err := op.CopyEntry(ctx, sourceFs, child, targetFs, targetPath, conflict, onProgress, currentIdx, totalCount)
			if err != nil {
				return err
			}
		}
		return nil
	}

	// It's a file
	*currentIdx++
	finalTargetPath := targetPath

	exists, _ := targetFs.Exists(ctx, targetPath)
	if exists {
		switch conflict {
		case ConflictSkip:
			return nil
		case ConflictRename:
			uniqueName := op.GenerateUniqueName(ctx, targetFs, targetDir, entry.Name)
			finalTargetPath = joinPath(targetFs.Kind(), targetDir, uniqueName)
		case ConflictOverwrite:
			// proceed
		}
	}

	reportProgress := func(transferred int64, total int64) {
		if onProgress != nil {
			percent := float64(0)
			if total > 0 {
				percent = (float64(transferred) / float64(total)) * 100.0
				if percent > 100.0 {
					percent = 100.0
				}
			}
			onProgress(TransferProgress{
				BytesTransferred: transferred,
				TotalBytes:       total,
				Percent:          percent,
				CurrentFile:      entry.Name,
				CurrentIndex:     *currentIdx,
				TotalFiles:       totalCount,
			})
		}
	}

	reportProgress(0, entry.Size)
	err := op.StreamCopy(ctx, sourceFs, entry.FullPath, targetFs, finalTargetPath, entry.Size, entry.ModifiedUtc, reportProgress)
	if err != nil {
		return err
	}
	reportProgress(entry.Size, entry.Size)

	return nil
}

// MoveEntry copies an entry and then deletes the source
func (op *OperationsService) MoveEntry(
	ctx context.Context,
	sourceFs FileSource,
	entry FileEntry,
	targetFs FileSource,
	targetDir string,
	conflict ConflictAction,
	onProgress func(p TransferProgress),
	currentIdx *int,
	totalCount int,
) error {
	err := op.CopyEntry(ctx, sourceFs, entry, targetFs, targetDir, conflict, onProgress, currentIdx, totalCount)
	if err != nil {
		return err
	}
	return sourceFs.Delete(ctx, entry.FullPath)
}

// CountFiles recursively counts files for accurate progress bar total
func CountFiles(ctx context.Context, fs FileSource, entry FileEntry) int {
	if !entry.IsDir {
		return 1
	}
	children, err := fs.List(ctx, entry.FullPath)
	if err != nil {
		return 1
	}
	count := 0
	for _, c := range children {
		if c.Name == ".." {
			continue
		}
		count += CountFiles(ctx, fs, c)
	}
	if count == 0 {
		return 1
	}
	return count
}
