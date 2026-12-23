package ncommander

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"strings"

	"gdrive_mirror_wails/pkg/gdrive"
	"gdrive_mirror_wails/pkg/i18n"
)

// errMoveUnverified marks a server-side cross-account move whose copy succeeded
// but whose content equality could not be proven with MD5, so the source was
// intentionally kept.
var errMoveUnverified = errors.New("taşıma MD5 ile doğrulanamadı, kaynak korundu")

// contentHasher computes the MD5 of the bytes streamed through it (inline, while
// the transfer is running) and counts them.
type contentHasher struct {
	h hash.Hash
	n int64
}

func newContentHasher() *contentHasher {
	return &contentHasher{h: md5.New()}
}

func (c *contentHasher) Write(p []byte) (int, error) {
	_, _ = c.h.Write(p) // hash.Hash.Write never returns an error
	c.n += int64(len(p))
	return len(p), nil
}

func (c *contentHasher) sumHex() string {
	return hex.EncodeToString(c.h.Sum(nil))
}

// countingWriter counts the bytes successfully written to w.
type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// isGoogleNativeSource reports whether p is a Google Docs/Sheets/Slides file on
// Drive. Such files are exported on download, so their listed size is not the
// number of downloaded bytes and they have no MD5.
func isGoogleNativeSource(ctx context.Context, fs FileSource, p string) bool {
	g, ok := fs.(*GDriveFileSource)
	if !ok {
		return false
	}
	_, meta, err := g.resolveFileID(ctx, p)
	return err == nil && meta != nil && isGoogleWorkspaceNative(meta.MimeType)
}

// sizeConfirmedByRestat reports whether a fresh Stat of the source matches the
// number of bytes actually transferred. Listings can carry a stale size (e.g.
// SFTP/FTP list a symlink with the link's own size while Download follows it,
// or the file grew after the scan).
func sizeConfirmedByRestat(ctx context.Context, fs FileSource, p string, transferred int64) bool {
	entry, err := fs.Stat(freshSource(ctx), p)
	return err == nil && entry != nil && !entry.IsDir && entry.Size == transferred
}

// computeContentMD5 returns the MD5 of the file's current content for move
// verification: local files are hashed from disk, Google Drive provides
// md5Checksum, and every other backend (FTP/SFTP) is downloaded and hashed.
func (e *TransferEngine) computeContentMD5(ctx context.Context, fs FileSource, filePath string) (string, error) {
	if fs.Kind() == SourceLocal {
		return gdrive.CalculateFileMD5(filePath)
	}
	if g, ok := fs.(*GDriveFileSource); ok {
		_, f, err := g.resolveFileID(ctx, filePath)
		if err != nil {
			return "", err
		}
		if f == nil || f.Md5Checksum == "" {
			return "", fmt.Errorf("Google Drive bu dosya için MD5 sağlamıyor (%s)", filePath)
		}
		return f.Md5Checksum, nil
	}

	h := md5.New()
	var w io.Writer = h
	if e.RateLimiter != nil {
		w = gdrive.NewRateLimitedWriter(ctx, h, e.RateLimiter)
	}
	if err := fs.Download(ctx, filePath, w, nil); err != nil {
		return "", fmt.Errorf("MD5 için indirme başarısız (%s): %w", filePath, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// verifyMoveAndDeleteSource deletes the source of a move only after the target
// content is proven equal to the transferred source content via MD5.
//
// src carries the MD5 computed inline while the source stream was read; when it
// is nil (e.g. FXP server-to-server transfer) the source is hashed separately.
// If an MD5 cannot be obtained, the source is kept, its directory tainted and a
// WARNING logged (the transfer itself counts as done). A mismatch keeps the
// source and returns an error.
func (e *TransferEngine) verifyMoveAndDeleteSource(ctx context.Context, task TransferTask, targetPath string, src *contentHasher, reason string) error {
	if task.Op != OpMove || e.stopRequested.Load() || (ctx != nil && ctx.Err() != nil) {
		return nil
	}

	var srcMD5 string
	if src != nil {
		if task.Size > 0 && src.n != task.Size && !isGoogleNativeSource(ctx, task.SourceFs, task.readPath()) &&
			!sizeConfirmedByRestat(ctx, task.SourceFs, task.readPath(), src.n) {
			e.log("WARNING", i18n.Tf("log_move_verify_001", "NCommander: Taşıma (%s) - '%s' kaynaktan %d bayt okundu, beklenen %d. Kaynak silinmedi!",
				reason, task.SourceName, src.n, task.Size))
			e.taintPath(task.SourceFs.Kind(), task.SourcePath)
			return fmt.Errorf("taşıma doğrulaması başarısız: kaynaktan okunan bayt sayısı eşleşmiyor (beklenen %d, okunan %d): %s",
				task.Size, src.n, task.SourcePath)
		}
		srcMD5 = src.sumHex()
	} else {
		var err error
		srcMD5, err = e.computeContentMD5(freshSource(ctx), task.SourceFs, task.readPath())
		if err != nil || srcMD5 == "" {
			e.log("WARNING", i18n.Tf("log_move_verify_002", "NCommander: Taşıma (%s) - '%s' kaynak MD5 hesaplanamadı (%v). İçerik eşitliği kanıtlanamadığı için kaynak silinmedi.",
				reason, task.SourceName, err))
			e.taintPath(task.SourceFs.Kind(), task.SourcePath)
			return nil
		}
	}

	tgtMD5, err := e.computeContentMD5(ctx, task.TargetFs, targetPath)
	if err != nil || tgtMD5 == "" {
		e.log("WARNING", i18n.Tf("log_move_verify_003", "NCommander: Taşıma (%s) - '%s' hedef MD5 hesaplanamadı (%v). İçerik eşitliği kanıtlanamadığı için kaynak silinmedi.",
			reason, task.SourceName, err))
		e.taintPath(task.SourceFs.Kind(), task.SourcePath)
		return nil
	}

	if !strings.EqualFold(srcMD5, tgtMD5) {
		e.log("ERROR", i18n.Tf("log_move_verify_004", "NCommander: Taşıma (%s) - '%s' hedef MD5 (%s) kaynak MD5 (%s) ile eşleşmiyor! Kaynak silinmedi.",
			reason, task.SourceName, tgtMD5, srcMD5))
		e.taintPath(task.SourceFs.Kind(), task.SourcePath)
		return fmt.Errorf("taşıma doğrulaması başarısız: hedef MD5 (%s) kaynak MD5 (%s) ile eşleşmiyor, kaynak silinmedi: %s",
			tgtMD5, srcMD5, task.SourcePath)
	}

	e.log("INFO", i18n.Tf("log_move_verify_005", "NCommander: Taşıma (%s) - '%s' MD5 doğrulandı (%s).", reason, task.SourceName, srcMD5))
	return e.deleteSourceIfMove(ctx, task, reason+" + MD5 Doğrulandı")
}
