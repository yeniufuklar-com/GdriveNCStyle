package ncommander

import (
	"errors"
	"time"
)

// Resource caps for archive browsing / inspection. They only bound the
// preview and list UIs; totals reported by inspectors are exact except when
// ArchiveMetadata.Partial is set (tar byte/time cap or 7z/unrar output cap hit,
// totals are then lower bounds). The archive file itself is never size-limited.
const (
	// maxArchivePreviewBytes caps the uncompressed size of a single entry that
	// is extracted into memory for preview / GetContent (matches the 25 MB
	// local image preview limit).
	maxArchivePreviewBytes = 25 << 20
	// maxArchiveTextPreviewBytes aligns with the 15 MB local text preview limit.
	maxArchiveTextPreviewBytes = 15 << 20
	// maxArchiveEntries caps the number of central-directory entries that
	// ListArchiveEntries is willing to walk.
	maxArchiveEntries = 100000
	// maxArchiveSampleFiles caps SampleFiles sent to the UI.
	maxArchiveSampleFiles = 2000
	// maxArchiveCliOutput caps stdout read from external archivers (7z/unrar).
	maxArchiveCliOutput = 32 << 20
	// maxArchiveScanBytes caps the decompressed stream bytes consumed while
	// scanning tar / tar.gz / tar.bz2 headers.
	maxArchiveScanBytes = 2 << 30
)

// archiveScanTimeout bounds scanTarStream (a var so tests can shorten it). The
// deadline is only checked between reads, so a hung mount can still block;
// remote (Drive) archives do not use this scanner.
var archiveScanTimeout = 30 * time.Second

// ErrArchiveLimit is wrapped by errors returned when an archive resource cap
// is exceeded. Use errors.Is(err, ErrArchiveLimit).
var ErrArchiveLimit = errors.New("arşiv sınırı aşıldı")

// archiveLimitError carries a user-facing (Turkish) message and matches
// ErrArchiveLimit via errors.Is.
type archiveLimitError struct{ msg string }

func (e *archiveLimitError) Error() string        { return e.msg }
func (e *archiveLimitError) Is(target error) bool { return target == ErrArchiveLimit }

// addSample appends to SampleFiles up to maxArchiveSampleFiles; further items
// only bump MoreFilesCount/HasMoreFiles so totals elsewhere stay exact.
func (m *ArchiveMetadata) addSample(it ArchiveFileItem) {
	if len(m.SampleFiles) >= maxArchiveSampleFiles {
		m.HasMoreFiles = true
		m.MoreFilesCount++
		return
	}
	m.SampleFiles = append(m.SampleFiles, it)
}

// addUncompressed adds n to UncompressedSize, saturating instead of wrapping.
func (m *ArchiveMetadata) addUncompressed(n uint64) {
	const maxInt64 = int64(^uint64(0) >> 1)
	if n > uint64(maxInt64) || m.UncompressedSize > maxInt64-int64(n) {
		m.UncompressedSize = maxInt64
		return
	}
	m.UncompressedSize += int64(n)
}

func sampleCap(n int) int {
	if n > maxArchiveSampleFiles {
		return maxArchiveSampleFiles
	}
	return n
}
