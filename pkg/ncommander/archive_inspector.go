package ncommander

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ArchiveFileItem represents an individual entry inside a compressed archive
type ArchiveFileItem struct {
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	SizeDisplay string `json:"size_display"`
	IsDir       bool   `json:"is_dir"`
}

// ArchiveMetadata contains summary and sample files from an archive
type ArchiveMetadata struct {
	TotalFiles              int               `json:"total_files"`
	TotalFolders            int               `json:"total_folders"`
	UncompressedSize        int64             `json:"uncompressed_size"`
	UncompressedSizeDisplay string            `json:"uncompressed_size_display"`
	CompressionRatio        string            `json:"compression_ratio,omitempty"`
	SampleFiles             []ArchiveFileItem `json:"sample_files"`
	HasMoreFiles            bool              `json:"has_more_files"`
	// Partial is set when the scan stopped early (byte/time/output cap); totals
	// are then lower bounds.
	Partial        bool `json:"partial,omitempty"`
	MoreFilesCount int  `json:"more_files_count"`
}

// InspectArchive inspects compressed archives (.zip, .rar, .7z, .tar, .tar.gz, etc.)
func InspectArchive(filePath string) *ArchiveMetadata {
	ext := strings.ToLower(filepath.Ext(filePath))
	lowName := strings.ToLower(filepath.Base(filePath))

	stat, err := os.Stat(filePath)
	if err != nil || stat.Size() == 0 {
		return nil
	}
	compressedSize := stat.Size()

	if ext == ".zip" || ext == ".jar" || ext == ".apk" {
		return inspectZip(filePath, compressedSize)
	} else if strings.HasSuffix(lowName, ".tar.gz") || strings.HasSuffix(lowName, ".tgz") {
		return inspectTarGz(filePath, compressedSize)
	} else if strings.HasSuffix(lowName, ".tar.bz2") || strings.HasSuffix(lowName, ".tbz2") {
		return inspectTarBz2(filePath, compressedSize)
	} else if ext == ".tar" {
		return inspectTar(filePath, compressedSize)
	} else if ext == ".rar" {
		return inspectRar(filePath, compressedSize)
	} else if ext == ".7z" {
		return inspect7z(filePath, compressedSize)
	}

	return nil
}

func calculateRatio(compressed, uncompressed int64) string {
	if uncompressed <= 0 || compressed <= 0 {
		return ""
	}
	ratio := (1.0 - (float64(compressed) / float64(uncompressed))) * 100.0
	if ratio < 0 {
		return "%0"
	}
	return fmt.Sprintf("%%%d", int(ratio))
}

// ----------------------------------------------------------------------
// ----------------------------------------------------------------------
// ZIP Inspector
// ----------------------------------------------------------------------

func inspectZip(filePath string, compressedSize int64) *ArchiveMetadata {
	r, err := zip.OpenReader(filePath)
	if err != nil {
		return nil
	}
	defer r.Close()

	meta := &ArchiveMetadata{
		SampleFiles: make([]ArchiveFileItem, 0, sampleCap(len(r.File))),
	}

	for _, f := range r.File {
		isDir := f.FileInfo().IsDir()
		if isDir {
			meta.TotalFolders++
		} else {
			meta.TotalFiles++
			meta.addUncompressed(f.UncompressedSize64)
		}

		meta.addSample(ArchiveFileItem{
			Name:        f.Name,
			Size:        int64(f.UncompressedSize64),
			SizeDisplay: FormatSizeDisplay(int64(f.UncompressedSize64), isDir),
			IsDir:       isDir,
		})
	}

	meta.UncompressedSizeDisplay = FormatSizeDisplay(meta.UncompressedSize, false)
	meta.CompressionRatio = calculateRatio(compressedSize, meta.UncompressedSize)

	return meta
}

// ----------------------------------------------------------------------
// TAR / TAR.GZ / TAR.BZ2 Inspector
// ----------------------------------------------------------------------

func inspectTar(filePath string, compressedSize int64) *ArchiveMetadata {
	f, err := os.Open(filePath)
	if err != nil {
		return nil
	}
	defer f.Close()
	return scanTarStream(f, compressedSize)
}

func inspectTarGz(filePath string, compressedSize int64) *ArchiveMetadata {
	f, err := os.Open(filePath)
	if err != nil {
		return nil
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil
	}
	defer gz.Close()

	return scanTarStream(gz, compressedSize)
}

func inspectTarBz2(filePath string, compressedSize int64) *ArchiveMetadata {
	f, err := os.Open(filePath)
	if err != nil {
		return nil
	}
	defer f.Close()

	bz := bzip2.NewReader(f)
	return scanTarStream(bz, compressedSize)
}

// errScanLimit is returned by limitedScanReader when the byte cap or the
// deadline is hit.
var errScanLimit = fmt.Errorf("tar scan limit reached")

// limitedScanReader bounds the bytes consumed and the wall-clock time spent
// while scanning a (possibly highly compressed) tar stream.
type limitedScanReader struct {
	r        io.Reader
	read     int64
	maxBytes int64
	deadline time.Time
	hit      bool
}

func (l *limitedScanReader) Read(p []byte) (int, error) {
	if l.hit {
		return 0, errScanLimit
	}
	if l.read >= l.maxBytes || time.Now().After(l.deadline) {
		l.hit = true
		return 0, errScanLimit
	}
	if rem := l.maxBytes - l.read; int64(len(p)) > rem {
		p = p[:rem]
	}
	n, err := l.r.Read(p)
	l.read += int64(n)
	return n, err
}

// limitedScanSeeker additionally forwards Seek so archive/tar can skip entry
// data instead of reading it (plain .tar files). Seeks are not counted against
// the byte cap, but the deadline is still enforced.
type limitedScanSeeker struct {
	*limitedScanReader
	s io.Seeker
}

func (l limitedScanSeeker) Seek(offset int64, whence int) (int64, error) {
	if l.hit || time.Now().After(l.deadline) {
		l.hit = true
		return 0, errScanLimit
	}
	return l.s.Seek(offset, whence)
}

func scanTarStream(r io.Reader, compressedSize int64) *ArchiveMetadata {
	lr := &limitedScanReader{r: r, maxBytes: maxArchiveScanBytes, deadline: time.Now().Add(archiveScanTimeout)}
	var src io.Reader = lr
	if sk, ok := r.(io.Seeker); ok {
		src = limitedScanSeeker{lr, sk}
	}
	tr := tar.NewReader(src)
	meta := &ArchiveMetadata{
		SampleFiles: make([]ArchiveFileItem, 0, 32),
	}

	for {
		hdr, err := tr.Next()
		if err != nil {
			break
		}

		isDir := hdr.Typeflag == tar.TypeDir
		if isDir {
			meta.TotalFolders++
		} else {
			meta.TotalFiles++
			if hdr.Size > 0 {
				meta.addUncompressed(uint64(hdr.Size))
			}
		}

		meta.addSample(ArchiveFileItem{
			Name:        hdr.Name,
			Size:        hdr.Size,
			SizeDisplay: FormatSizeDisplay(hdr.Size, isDir),
			IsDir:       isDir,
		})
	}

	if lr.hit {
		// Partial result: scan stopped at the byte cap / deadline.
		meta.HasMoreFiles = true
		meta.Partial = true
	}

	meta.UncompressedSizeDisplay = FormatSizeDisplay(meta.UncompressedSize, false)
	meta.CompressionRatio = calculateRatio(compressedSize, meta.UncompressedSize)

	return meta
}

// ----------------------------------------------------------------------
// RAR Inspector (Pure Go RAR4 & RAR5 + 7z/unrar CLI fallback)
// ----------------------------------------------------------------------

func inspectRar(filePath string, compressedSize int64) *ArchiveMetadata {
	// Try pure Go RAR5 reader first
	if meta := scanRar5(filePath, compressedSize); meta != nil && (meta.TotalFiles > 0 || meta.TotalFolders > 0) {
		return meta
	}

	// Try pure Go RAR4 reader
	if meta := scanRar4(filePath, compressedSize); meta != nil && (meta.TotalFiles > 0 || meta.TotalFolders > 0) {
		return meta
	}

	// Fallback to CLI (7z, unrar, WinRAR) if available
	return inspectViaCli(filePath, compressedSize)
}

// readVInt reads a variable-length integer (VINT) used in RAR5 format
func readVInt(r io.Reader) (uint64, error) {
	var result uint64
	var shift uint
	b := make([]byte, 1)

	for {
		if _, err := r.Read(b); err != nil {
			return 0, err
		}
		val := uint64(b[0] & 0x7F)
		result |= val << shift
		if (b[0] & 0x80) == 0 {
			break
		}
		shift += 7
		if shift >= 64 {
			return 0, fmt.Errorf("vint overflow")
		}
	}
	return result, nil
}

func readVIntBytes(buf []byte, offset int) (uint64, int, error) {
	var result uint64
	var shift uint
	read := 0

	for {
		if offset+read >= len(buf) {
			return 0, 0, io.EOF
		}
		b := buf[offset+read]
		read++
		val := uint64(b & 0x7F)
		result |= val << shift
		if (b & 0x80) == 0 {
			break
		}
		shift += 7
		if shift >= 64 {
			return 0, 0, fmt.Errorf("vint overflow")
		}
	}
	return result, read, nil
}

// scanRar5 inspects RAR 5.0+ format archives
func scanRar5(filePath string, compressedSize int64) *ArchiveMetadata {
	f, err := os.Open(filePath)
	if err != nil {
		return nil
	}
	defer f.Close()

	// Check RAR 5.0 signature: 0x52 0x61 0x72 0x21 0x1A 0x07 0x01 0x00 ("Rar!\x1a\x07\x01\x00")
	sig := make([]byte, 8)
	if _, err := io.ReadFull(f, sig); err != nil {
		return nil
	}
	if !bytes.Equal(sig, []byte{0x52, 0x61, 0x72, 0x21, 0x1A, 0x07, 0x01, 0x00}) {
		return nil
	}

	meta := &ArchiveMetadata{
		SampleFiles: make([]ArchiveFileItem, 0, 32),
	}

	for {
		// Read 4-byte CRC32
		crcBuf := make([]byte, 4)
		if _, err := io.ReadFull(f, crcBuf); err != nil {
			break
		}

		// Read Header Size (VINT)
		headSize, err := readVInt(f)
		if err != nil || headSize == 0 || headSize > 10*1024*1024 {
			break
		}

		headerBuf := make([]byte, headSize)
		if _, err := io.ReadFull(f, headerBuf); err != nil {
			break
		}

		idx := 0
		headType, n, err := readVIntBytes(headerBuf, idx)
		if err != nil {
			break
		}
		idx += n

		headFlags, n, err := readVIntBytes(headerBuf, idx)
		if err != nil {
			break
		}
		idx += n

		var extraSize uint64
		if (headFlags & 0x0001) != 0 { // HFL_EXTRA
			eSize, n, err := readVIntBytes(headerBuf, idx)
			if err == nil {
				extraSize = eSize
				idx += n
			}
		}

		var dataSize uint64
		if (headFlags & 0x0002) != 0 { // HFL_DATA
			dSize, n, err := readVIntBytes(headerBuf, idx)
			if err == nil {
				dataSize = dSize
				idx += n
			}
		}

		if headType == 2 { // File header (HEAD_FILE)
			fileFlags, n, err := readVIntBytes(headerBuf, idx)
			if err == nil {
				idx += n
				unpSize, n, err := readVIntBytes(headerBuf, idx)
				if err == nil {
					idx += n
					// Skip File Attributes (VINT)
					_, n, _ := readVIntBytes(headerBuf, idx)
					idx += n

					// Check mtime flag if present
					if (fileFlags & 0x0002) != 0 {
						idx += 4 // 4-byte unix time
					}
					if (fileFlags & 0x0004) != 0 {
						idx += 4 // 4-byte CRC32
					}

					// Compression Info (VINT)
					_, n, _ = readVIntBytes(headerBuf, idx)
					idx += n

					// Host OS (VINT)
					_, n, _ = readVIntBytes(headerBuf, idx)
					idx += n

					// Name length (VINT)
					nameLen, n, err := readVIntBytes(headerBuf, idx)
					if err == nil && nameLen > 0 && nameLen < 4096 {
						idx += n
						if idx+int(nameLen) <= len(headerBuf) {
							fileName := string(headerBuf[idx : idx+int(nameLen)])
							isDir := (fileFlags & 0x0001) != 0 // Directory flag in RAR5

							if isDir {
								meta.TotalFolders++
							} else {
								meta.TotalFiles++
								meta.UncompressedSize += int64(unpSize)
							}

							meta.addSample(ArchiveFileItem{
								Name:        fileName,
								Size:        int64(unpSize),
								SizeDisplay: FormatSizeDisplay(int64(unpSize), isDir),
								IsDir:       isDir,
							})
						}
					}
				}
			}
		}

		// Skip data payload
		if dataSize > 0 {
			if _, err := f.Seek(int64(dataSize), io.SeekCurrent); err != nil {
				break
			}
		}
		_ = extraSize

		if headType == 5 { // END_ARC
			break
		}
	}

	meta.UncompressedSizeDisplay = FormatSizeDisplay(meta.UncompressedSize, false)
	meta.CompressionRatio = calculateRatio(compressedSize, meta.UncompressedSize)

	return meta
}

func scanRar4(filePath string, compressedSize int64) *ArchiveMetadata {
	f, err := os.Open(filePath)
	if err != nil {
		return nil
	}
	defer f.Close()

	// Check signature: 0x52 0x61 0x72 0x21 0x1A 0x07 0x00 ("Rar!\x1a\x07\x00")
	sig := make([]byte, 7)
	if _, err := io.ReadFull(f, sig); err != nil {
		return nil
	}
	if !bytes.Equal(sig, []byte{0x52, 0x61, 0x72, 0x21, 0x1A, 0x07, 0x00}) {
		return nil
	}

	meta := &ArchiveMetadata{
		SampleFiles: make([]ArchiveFileItem, 0, 32),
	}

	for {
		headerBuf := make([]byte, 7)
		if _, err := io.ReadFull(f, headerBuf); err != nil {
			break
		}

		headType := headerBuf[2]
		headFlags := binary.LittleEndian.Uint16(headerBuf[3:5])
		headSize := binary.LittleEndian.Uint16(headerBuf[5:7])

		if headSize < 7 {
			break
		}

		extraHeaderSize := int(headSize) - 7
		extraBuf := make([]byte, extraHeaderSize)
		if _, err := io.ReadFull(f, extraBuf); err != nil {
			break
		}

		var packSize int64 = 0

		if headType == 0x74 { // FILE_HEAD
			if len(extraBuf) >= 21 {
				packSize = int64(binary.LittleEndian.Uint32(extraBuf[0:4]))
				unpSize := int64(binary.LittleEndian.Uint32(extraBuf[4:8]))
				nameSize := int(binary.LittleEndian.Uint16(extraBuf[19:21]))

				nameOffset := 25
				if (headFlags & 0x0100) != 0 { // LHD_LARGE (64-bit size)
					if len(extraBuf) >= 33 {
						highPack := int64(binary.LittleEndian.Uint32(extraBuf[25:29]))
						highUnp := int64(binary.LittleEndian.Uint32(extraBuf[29:33]))
						packSize |= highPack << 32
						unpSize |= highUnp << 32
						nameOffset = 33
					}
				}

				if (headFlags & 0x0400) != 0 { // SALT
					nameOffset += 8
				}

				var name string
				if nameOffset+nameSize <= len(extraBuf) {
					rawNameBytes := extraBuf[nameOffset : nameOffset+nameSize]
					// Check if unicode filename exists (0x0200 = LHD_UNICODE)
					if (headFlags&0x0200) != 0 && nameOffset+nameSize < len(extraBuf) {
						// Unicode name follows
						uniOffset := nameOffset + nameSize
						if uniOffset < len(extraBuf) {
							// Null-terminated string or unicode stream
							name = string(rawNameBytes)
						} else {
							name = string(rawNameBytes)
						}
					} else {
						name = string(rawNameBytes)
					}
				}

				isDir := (headFlags & 0x00E0) == 0x00E0
				if isDir {
					meta.TotalFolders++
				} else {
					meta.TotalFiles++
					meta.UncompressedSize += unpSize
				}

				if name != "" {
					meta.addSample(ArchiveFileItem{
						Name:        name,
						Size:        unpSize,
						SizeDisplay: FormatSizeDisplay(unpSize, isDir),
						IsDir:       isDir,
					})
				}
			}
		}

		// Skip data payload
		if packSize > 0 {
			if _, err := f.Seek(packSize, io.SeekCurrent); err != nil {
				break
			}
		}

		if headType == 0x7B { // END_ARC
			break
		}
	}

	meta.UncompressedSizeDisplay = FormatSizeDisplay(meta.UncompressedSize, false)
	meta.CompressionRatio = calculateRatio(compressedSize, meta.UncompressedSize)

	return meta
}

// ----------------------------------------------------------------------
// 7-Zip & CLI Inspector Fallback
// ----------------------------------------------------------------------

func inspect7z(filePath string, compressedSize int64) *ArchiveMetadata {
	return inspectViaCli(filePath, compressedSize)
}

func inspectViaCli(filePath string, compressedSize int64) *ArchiveMetadata {
	// Search PATH and standard Windows / Linux installation locations
	candidates := []string{
		"7z", "7za", "7zr", "unrar", "rar",
		`C:\Program Files\7-Zip\7z.exe`,
		`C:\Program Files (x86)\7-Zip\7z.exe`,
		`C:\Program Files\WinRAR\UnRAR.exe`,
		`C:\Program Files\WinRAR\WinRAR.exe`,
		`C:\Program Files (x86)\WinRAR\UnRAR.exe`,
	}

	// Bound the total time spent in external archivers (a hostile or huge
	// archive must not hang the properties dialog).
	ctx, cancel := context.WithTimeout(context.Background(), archiveCliTimeout)
	defer cancel()

	for _, bin := range candidates {
		if ctx.Err() != nil {
			return nil
		}
		var execPath string
		if strings.Contains(bin, `\`) || strings.Contains(bin, `/`) {
			if _, err := os.Stat(bin); err == nil {
				execPath = bin
			}
		} else {
			if path, err := exec.LookPath(bin); err == nil && path != "" {
				execPath = path
			}
		}

		if execPath != "" {
			lowBin := strings.ToLower(filepath.Base(execPath))
			cmd := exec.CommandContext(ctx, execPath, archiveCliArgs(execPath, filePath)...)
			cmd.WaitDelay = 2 * time.Second
			out, truncated, err := runBoundedOutput(ctx, cmd, maxArchiveCliOutput)
			if err == nil && len(out) > 0 {
				if strings.Contains(lowBin, "unrar") {
					meta := parseUnrarOutput(out, compressedSize)
					if meta != nil && (meta.TotalFiles > 0 || meta.TotalFolders > 0) {
						markTruncated(meta, truncated)
						return meta
					}
				}
				meta := parse7zOutput(out, compressedSize)
				if meta != nil && (meta.TotalFiles > 0 || meta.TotalFolders > 0) {
					markTruncated(meta, truncated)
					return meta
				}
			}
		}
	}
	return nil
}

// archiveCliTimeout bounds the external archiver run in inspectViaCli.
var archiveCliTimeout = 30 * time.Second

// archiveCliArgs builds the listing arguments for the given archiver binary.
// "--" ends switch parsing (supported by 7-Zip and (Un)RAR), so a file name
// starting with "-" can never be interpreted as a switch.
func archiveCliArgs(execPath, filePath string) []string {
	lowBin := strings.ToLower(filepath.Base(execPath))
	if strings.Contains(lowBin, "unrar") {
		return []string{"lt", "--", filePath}
	}
	return []string{"l", "-ba", "-slt", "--", filePath}
}

func parseUnrarOutput(out []byte, compressedSize int64) *ArchiveMetadata {
	meta := &ArchiveMetadata{
		SampleFiles: make([]ArchiveFileItem, 0, 32),
	}

	scanner := bufio.NewScanner(bytes.NewReader(out))
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	var curName string
	var curSize int64
	var curIsDir bool

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			if curName != "" {
				if curIsDir {
					meta.TotalFolders++
				} else {
					meta.TotalFiles++
					meta.UncompressedSize += curSize
				}
				meta.addSample(ArchiveFileItem{
					Name:        curName,
					Size:        curSize,
					SizeDisplay: FormatSizeDisplay(curSize, curIsDir),
					IsDir:       curIsDir,
				})
				curName = ""
				curSize = 0
				curIsDir = false
			}
			continue
		}

		if strings.HasPrefix(line, "Name: ") {
			curName = strings.TrimPrefix(line, "Name: ")
		} else if strings.HasPrefix(line, "Size: ") {
			sStr := strings.TrimPrefix(line, "Size: ")
			fields := strings.Fields(sStr)
			if len(fields) > 0 {
				curSize, _ = strconv.ParseInt(fields[0], 10, 64)
			}
		} else if strings.HasPrefix(line, "Type: ") {
			curIsDir = strings.Contains(strings.ToLower(line), "directory")
		}
	}

	if curName != "" {
		if curIsDir {
			meta.TotalFolders++
		} else {
			meta.TotalFiles++
			meta.UncompressedSize += curSize
		}
		meta.addSample(ArchiveFileItem{
			Name:        curName,
			Size:        curSize,
			SizeDisplay: FormatSizeDisplay(curSize, curIsDir),
			IsDir:       curIsDir,
		})
	}

	meta.UncompressedSizeDisplay = FormatSizeDisplay(meta.UncompressedSize, false)
	meta.CompressionRatio = calculateRatio(compressedSize, meta.UncompressedSize)

	return meta
}

func parse7zOutput(out []byte, compressedSize int64) *ArchiveMetadata {
	meta := &ArchiveMetadata{
		SampleFiles: make([]ArchiveFileItem, 0, 32),
	}

	scanner := bufio.NewScanner(bytes.NewReader(out))
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	var curPath string
	var curSize int64
	var curIsDir bool

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			if curPath != "" {
				if curIsDir {
					meta.TotalFolders++
				} else {
					meta.TotalFiles++
					meta.UncompressedSize += curSize
				}
				meta.addSample(ArchiveFileItem{
					Name:        curPath,
					Size:        curSize,
					SizeDisplay: FormatSizeDisplay(curSize, curIsDir),
					IsDir:       curIsDir,
				})
				curPath = ""
				curSize = 0
				curIsDir = false
			}
			continue
		}

		if strings.HasPrefix(line, "Path = ") {
			curPath = strings.TrimPrefix(line, "Path = ")
		} else if strings.HasPrefix(line, "Size = ") {
			sStr := strings.TrimPrefix(line, "Size = ")
			curSize, _ = strconv.ParseInt(sStr, 10, 64)
		} else if strings.HasPrefix(line, "Folder = ") {
			curIsDir = strings.TrimPrefix(line, "Folder = ") == "+"
		}
	}

	if curPath != "" {
		if curIsDir {
			meta.TotalFolders++
		} else {
			meta.TotalFiles++
			meta.UncompressedSize += curSize
		}
		meta.addSample(ArchiveFileItem{
			Name:        curPath,
			Size:        curSize,
			SizeDisplay: FormatSizeDisplay(curSize, curIsDir),
			IsDir:       curIsDir,
		})
	}

	meta.UncompressedSizeDisplay = FormatSizeDisplay(meta.UncompressedSize, false)
	meta.CompressionRatio = calculateRatio(compressedSize, meta.UncompressedSize)

	return meta
}

func markTruncated(meta *ArchiveMetadata, truncated bool) {
	if truncated {
		meta.Partial = true
		meta.HasMoreFiles = true
	}
}

// completeRecords cuts data back to the last blank line (end of a record in
// 7z -slt / unrar lt output) so a half-read record is never parsed as a
// 0-byte entry. Returns empty when no record is complete.
func completeRecords(data []byte) []byte {
	for i := len(data) - 1; i > 0; i-- {
		if data[i] != '\n' {
			continue
		}
		j := i - 1
		if j >= 0 && data[j] == '\r' {
			j--
		}
		if j >= 0 && data[j] == '\n' {
			return data[:i+1]
		}
	}
	return nil
}

// runBoundedOutput runs cmd and returns at most limit bytes of stdout. On
// overflow the process is killed and only the complete records read so far are
// returned with truncated=true and a nil error. stderr is discarded.
func runBoundedOutput(ctx context.Context, cmd *exec.Cmd, limit int64) (data []byte, truncated bool, err error) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	// A grandchild may keep the pipe open after the process is killed on
	// timeout; closing our end unblocks the read.
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = stdout.Close()
		case <-done:
		}
	}()
	data, readErr := io.ReadAll(io.LimitReader(stdout, limit+1))
	close(done)
	if ctx.Err() != nil {
		readErr = ctx.Err()
	}
	overflow := int64(len(data)) > limit
	if overflow {
		data = completeRecords(data[:limit])
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}
	waitErr := cmd.Wait()
	if overflow {
		return data, true, nil
	}
	if readErr != nil {
		return data, false, readErr
	}
	return data, false, waitErr
}
