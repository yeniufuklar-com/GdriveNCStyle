package ncommander

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"

	"google.golang.org/api/drive/v3"
)

// gdriveRangeReaderAt implements io.ReaderAt against a Google Drive file using drive.Service and HTTP Range headers
type gdriveRangeReaderAt struct {
	ctx      context.Context
	srv      *drive.Service
	fileID   string
	fileSize int64
}

func newGDriveRangeReaderAt(ctx context.Context, srv *drive.Service, fileID string, fileSize int64) *gdriveRangeReaderAt {
	return &gdriveRangeReaderAt{
		ctx:      ctx,
		srv:      srv,
		fileID:   fileID,
		fileSize: fileSize,
	}
}

func (r *gdriveRangeReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off >= r.fileSize {
		return 0, io.EOF
	}

	reqLen := int64(len(p))
	end := off + reqLen - 1
	if end >= r.fileSize {
		end = r.fileSize - 1
	}

	call := r.srv.Files.Get(r.fileID).SupportsAllDrives(true).AcknowledgeAbuse(true)
	if r.ctx != nil {
		call = call.Context(r.ctx)
	}
	call.Header().Set("Range", fmt.Sprintf("bytes=%d-%d", off, end))

	resp, err := call.Download()
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("HTTP %d: %s", resp.StatusCode, resp.Status)
	}

	n, err := io.ReadFull(resp.Body, p[:end-off+1])
	if err == io.ErrUnexpectedEOF && n > 0 {
		err = nil
	}
	return n, err
}

// InspectRemoteArchive inspects Google Drive archives (.zip, .rar, .tar, .jar, etc.) without full download
func InspectRemoteArchive(ctx context.Context, srv *drive.Service, fileID string, fileName string, fileSize int64) *ArchiveMetadata {
	if srv == nil || fileID == "" || fileSize <= 0 {
		return nil
	}

	ext := strings.ToLower(path.Ext(fileName))

	// 1. ZIP inspection (Pure Go zip.NewReader with ReaderAt)
	if ext == ".zip" || ext == ".jar" || ext == ".apk" {
		rAt := newGDriveRangeReaderAt(ctx, srv, fileID, fileSize)
		zr, err := zip.NewReader(rAt, fileSize)
		if err == nil && zr != nil {
			meta := &ArchiveMetadata{
				SampleFiles: make([]ArchiveFileItem, 0, sampleCap(len(zr.File))),
			}
			for _, f := range zr.File {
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
			meta.CompressionRatio = calculateRatio(fileSize, meta.UncompressedSize)
			return meta
		}
	}

	// 2. RAR / TAR Header Inspection (Read first 256KB - 512KB via Range)
	if ext == ".rar" || ext == ".tar" {
		headSize := int64(512 * 1024)
		if headSize > fileSize {
			headSize = fileSize
		}

		call := srv.Files.Get(fileID).SupportsAllDrives(true).AcknowledgeAbuse(true)
		if ctx != nil {
			call = call.Context(ctx)
		}
		call.Header().Set("Range", fmt.Sprintf("bytes=0-%d", headSize-1))

		resp, err := call.Download()
		if err != nil {
			return nil
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
			return nil
		}

		// The server may ignore Range and answer 200 with the whole file.
		headBuf, err := io.ReadAll(io.LimitReader(resp.Body, headSize))
		if err != nil || len(headBuf) < 8 {
			return nil
		}

		if ext == ".rar" {
			// Try RAR5 on header buffer
			if bytes.HasPrefix(headBuf, []byte{0x52, 0x61, 0x72, 0x21, 0x1A, 0x07, 0x01, 0x00}) {
				if meta := scanRar5Buffer(headBuf, fileSize); meta != nil && (meta.TotalFiles > 0 || meta.TotalFolders > 0) {
					return meta
				}
			}
			// Try RAR4 on header buffer
			if bytes.HasPrefix(headBuf, []byte{0x52, 0x61, 0x72, 0x21, 0x1A, 0x07, 0x00}) {
				if meta := scanRar4Buffer(headBuf, fileSize); meta != nil && (meta.TotalFiles > 0 || meta.TotalFolders > 0) {
					return meta
				}
			}
		}
	}

	return nil
}

func scanRar5Buffer(buf []byte, compressedSize int64) *ArchiveMetadata {
	r := bytes.NewReader(buf)
	// Skip 8-byte sig
	sig := make([]byte, 8)
	if _, err := io.ReadFull(r, sig); err != nil {
		return nil
	}

	meta := &ArchiveMetadata{
		SampleFiles: make([]ArchiveFileItem, 0, 32),
	}

	for {
		crcBuf := make([]byte, 4)
		if _, err := io.ReadFull(r, crcBuf); err != nil {
			break
		}

		headSize, err := readVInt(r)
		if err != nil || headSize == 0 || headSize > 10*1024*1024 {
			break
		}

		headerBuf := make([]byte, headSize)
		if _, err := io.ReadFull(r, headerBuf); err != nil {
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
		if (headFlags & 0x0001) != 0 {
			eSize, n, err := readVIntBytes(headerBuf, idx)
			if err == nil {
				extraSize = eSize
				idx += n
			}
		}

		var dataSize uint64
		if (headFlags & 0x0002) != 0 {
			dSize, n, err := readVIntBytes(headerBuf, idx)
			if err == nil {
				dataSize = dSize
				idx += n
			}
		}

		if headType == 2 { // HEAD_FILE
			fileFlags, n, err := readVIntBytes(headerBuf, idx)
			if err == nil {
				idx += n
				unpSize, n, err := readVIntBytes(headerBuf, idx)
				if err == nil {
					idx += n
					_, n, _ := readVIntBytes(headerBuf, idx)
					idx += n

					if (fileFlags & 0x0002) != 0 {
						idx += 4
					}
					if (fileFlags & 0x0004) != 0 {
						idx += 4
					}
					_, n, _ = readVIntBytes(headerBuf, idx)
					idx += n
					_, n, _ = readVIntBytes(headerBuf, idx)
					idx += n

					nameLen, n, err := readVIntBytes(headerBuf, idx)
					if err == nil && nameLen > 0 && nameLen < 4096 {
						idx += n
						if idx+int(nameLen) <= len(headerBuf) {
							fileName := string(headerBuf[idx : idx+int(nameLen)])
							isDir := (fileFlags & 0x0001) != 0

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

		if dataSize > 0 {
			if _, err := r.Seek(int64(dataSize), io.SeekCurrent); err != nil {
				break
			}
		}
		_ = extraSize

		if headType == 5 {
			break
		}
	}

	meta.UncompressedSizeDisplay = FormatSizeDisplay(meta.UncompressedSize, false)
	meta.CompressionRatio = calculateRatio(compressedSize, meta.UncompressedSize)
	return meta
}

func scanRar4Buffer(buf []byte, compressedSize int64) *ArchiveMetadata {
	r := bytes.NewReader(buf)
	sig := make([]byte, 7)
	if _, err := io.ReadFull(r, sig); err != nil {
		return nil
	}

	meta := &ArchiveMetadata{
		SampleFiles: make([]ArchiveFileItem, 0, 32),
	}

	for {
		headerBuf := make([]byte, 7)
		if _, err := io.ReadFull(r, headerBuf); err != nil {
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
		if _, err := io.ReadFull(r, extraBuf); err != nil {
			break
		}

		var packSize int64 = 0

		if headType == 0x74 { // FILE_HEAD
			if len(extraBuf) >= 21 {
				packSize = int64(binary.LittleEndian.Uint32(extraBuf[0:4]))
				unpSize := int64(binary.LittleEndian.Uint32(extraBuf[4:8]))
				nameSize := int(binary.LittleEndian.Uint16(extraBuf[19:21]))

				nameOffset := 25
				if (headFlags & 0x0100) != 0 {
					if len(extraBuf) >= 33 {
						highPack := int64(binary.LittleEndian.Uint32(extraBuf[25:29]))
						highUnp := int64(binary.LittleEndian.Uint32(extraBuf[29:33]))
						packSize |= highPack << 32
						unpSize |= highUnp << 32
						nameOffset = 33
					}
				}

				if (headFlags & 0x0400) != 0 {
					nameOffset += 8
				}

				var name string
				if nameOffset+nameSize <= len(extraBuf) {
					rawNameBytes := extraBuf[nameOffset : nameOffset+nameSize]
					name = string(rawNameBytes)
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

		if packSize > 0 {
			if _, err := r.Seek(packSize, io.SeekCurrent); err != nil {
				break
			}
		}

		if headType == 0x7B {
			break
		}
	}

	meta.UncompressedSizeDisplay = FormatSizeDisplay(meta.UncompressedSize, false)
	meta.CompressionRatio = calculateRatio(compressedSize, meta.UncompressedSize)
	return meta
}
