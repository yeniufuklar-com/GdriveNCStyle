package ncommander

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf16"
)

// MediaMetadata contains extracted multimedia properties
type MediaMetadata struct {
	Duration   string `json:"duration,omitempty"`    // e.g. "03:45" or "01:14:22"
	Resolution string `json:"resolution,omitempty"`  // e.g. "1920 × 1080 (Full HD)"
	Bitrate    string `json:"bitrate,omitempty"`     // e.g. "320 kbps"
	SampleRate string `json:"sample_rate,omitempty"` // e.g. "44.1 kHz"
	Channels   string `json:"channels,omitempty"`    // e.g. "Stereo (2 kanal)"
	Title      string `json:"title,omitempty"`       // Song / Track Title
	Artist     string `json:"artist,omitempty"`      // Artist / Creator
	Album      string `json:"album,omitempty"`       // Album
	Year       string `json:"year,omitempty"`        // Release Year
	Genre      string `json:"genre,omitempty"`       // Genre
}

// ExtractMediaMetadata extracts metadata for supported multimedia files
func ExtractMediaMetadata(filePath string) *MediaMetadata {
	ext := strings.ToLower(filepath.Ext(filePath))
	f, err := os.Open(filePath)
	if err != nil {
		return nil
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil {
		return nil
	}
	fileSize := stat.Size()
	if fileSize < 32 {
		return nil
	}

	switch ext {
	case ".mp3":
		return parseMP3(f, fileSize)
	case ".wav":
		return parseWAV(f, fileSize)
	case ".mp4", ".m4a", ".mov":
		return parseMP4(f, fileSize)
	case ".mkv", ".webm":
		return parseMatroska(f, fileSize)
	}
	return nil
}

func formatDuration(seconds float64) string {
	if seconds <= 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return ""
	}
	totalSec := int(math.Round(seconds))
	h := totalSec / 3600
	m := (totalSec % 3600) / 60
	s := totalSec % 60
	if h > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

func formatResolution(width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	label := ""
	if width >= 3840 || height >= 2160 {
		label = " (4K UHD)"
	} else if width >= 2560 || height >= 1440 {
		label = " (2K QHD)"
	} else if width >= 1920 || height >= 1080 {
		label = " (Full HD)"
	} else if width >= 1280 || height >= 720 {
		label = " (HD)"
	} else if width >= 854 || height >= 480 {
		label = " (SD)"
	}
	return fmt.Sprintf("%d × %d%s", width, height, label)
}

func formatSampleRate(hz int) string {
	if hz <= 0 {
		return ""
	}
	if hz%1000 == 0 {
		return fmt.Sprintf("%d kHz", hz/1000)
	}
	return fmt.Sprintf("%.1f kHz", float64(hz)/1000.0)
}

func formatChannels(ch int) string {
	switch ch {
	case 1:
		return "Mono (1 kanal)"
	case 2:
		return "Stereo (2 kanal)"
	case 6:
		return "5.1 Surround (6 kanal)"
	case 8:
		return "7.1 Surround (8 kanal)"
	default:
		if ch > 0 {
			return fmt.Sprintf("%d kanal", ch)
		}
		return ""
	}
}

// ----------------------------------------------------------------------
// MP3 & ID3 Parser
// ----------------------------------------------------------------------

func parseMP3(f *os.File, fileSize int64) *MediaMetadata {
	meta := &MediaMetadata{}
	header := make([]byte, 10)
	if _, err := f.ReadAt(header, 0); err != nil {
		return nil
	}

	var audioOffset int64 = 0
	var id3v2DurationMs int64 = 0

	// Check ID3v2 header: "ID3"
	if string(header[0:3]) == "ID3" {
		majorVer := header[3]
		tagSize := readSynchsafeInt(header[6:10])
		audioOffset = 10 + int64(tagSize)

		if tagSize > 0 && tagSize < 10*1024*1024 {
			tagBuf := make([]byte, tagSize)
			if _, err := f.ReadAt(tagBuf, 10); err == nil {
				parseID3v2Frames(tagBuf, majorVer, meta, &id3v2DurationMs)
			}
		}
	}

	// ID3v1 fallback at the end of the file (last 128 bytes)
	if fileSize >= 128 {
		id3v1Buf := make([]byte, 128)
		if _, err := f.ReadAt(id3v1Buf, fileSize-128); err == nil && string(id3v1Buf[0:3]) == "TAG" {
			if meta.Title == "" {
				meta.Title = strings.TrimSpace(cleanString(string(id3v1Buf[3:33])))
			}
			if meta.Artist == "" {
				meta.Artist = strings.TrimSpace(cleanString(string(id3v1Buf[33:63])))
			}
			if meta.Album == "" {
				meta.Album = strings.TrimSpace(cleanString(string(id3v1Buf[63:93])))
			}
			if meta.Year == "" {
				meta.Year = strings.TrimSpace(cleanString(string(id3v1Buf[93:97])))
			}
			if meta.Genre == "" {
				genreID := id3v1Buf[127]
				if g := getID3v1Genre(genreID); g != "" {
					meta.Genre = g
				}
			}
		}
	}

	// Parse MPEG Audio frame header for bitrate and sample rate
	sampleBuf := make([]byte, 8192)
	readBytes, _ := f.ReadAt(sampleBuf, audioOffset)
	var sampleRateHz, bitrateKbps int
	var channels int

	for i := 0; i < readBytes-4; i++ {
		if sampleBuf[i] == 0xFF && (sampleBuf[i+1]&0xE0) == 0xE0 {
			// Found potential MPEG sync word
			b1 := sampleBuf[i+1]
			b2 := sampleBuf[i+2]
			b3 := sampleBuf[i+3]

			versionBits := (b1 >> 3) & 0x03
			layerBits := (b1 >> 1) & 0x03
			bitrateIdx := (b2 >> 4) & 0x0F
			sampleRateIdx := (b2 >> 2) & 0x03
			channelMode := (b3 >> 6) & 0x03

			if versionBits == 3 && layerBits == 1 && bitrateIdx > 0 && bitrateIdx < 15 && sampleRateIdx < 3 {
				// MPEG Version 1, Layer III (MP3)
				bitrates := []int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}
				sampleRates := []int{44100, 48000, 32000}

				bitrateKbps = bitrates[bitrateIdx]
				sampleRateHz = sampleRates[sampleRateIdx]
				if channelMode == 3 {
					channels = 1
				} else {
					channels = 2
				}
				break
			}
		}
	}

	if bitrateKbps > 0 {
		meta.Bitrate = fmt.Sprintf("%d kbps", bitrateKbps)
	}
	if sampleRateHz > 0 {
		meta.SampleRate = formatSampleRate(sampleRateHz)
	}
	if channels > 0 {
		meta.Channels = formatChannels(channels)
	}

	if id3v2DurationMs > 0 {
		meta.Duration = formatDuration(float64(id3v2DurationMs) / 1000.0)
	} else if bitrateKbps > 0 && fileSize > audioOffset {
		audioBytes := fileSize - audioOffset
		sec := float64(audioBytes*8) / float64(bitrateKbps*1000)
		meta.Duration = formatDuration(sec)
	}

	return meta
}

func readSynchsafeInt(b []byte) int {
	if len(b) < 4 {
		return 0
	}
	return int(b[0]&0x7F)<<21 | int(b[1]&0x7F)<<14 | int(b[2]&0x7F)<<7 | int(b[3]&0x7F)
}

func parseID3v2Frames(buf []byte, majorVer byte, meta *MediaMetadata, durationMs *int64) {
	idx := 0
	for idx+10 <= len(buf) {
		frameID := string(buf[idx : idx+4])
		if frameID[0] < 'A' || frameID[0] > 'Z' {
			break
		}

		var frameSize int
		if majorVer == 4 {
			frameSize = readSynchsafeInt(buf[idx+4 : idx+8])
		} else {
			frameSize = int(binary.BigEndian.Uint32(buf[idx+4 : idx+8]))
		}

		idx += 10
		if frameSize <= 0 || idx+frameSize > len(buf) {
			break
		}

		frameData := buf[idx : idx+frameSize]
		idx += frameSize

		text := decodeID3Text(frameData)
		switch frameID {
		case "TIT2":
			if meta.Title == "" {
				meta.Title = text
			}
		case "TPE1", "TPE2":
			if meta.Artist == "" {
				meta.Artist = text
			}
		case "TALB":
			if meta.Album == "" {
				meta.Album = text
			}
		case "TYER", "TDRC":
			if meta.Year == "" {
				if len(text) >= 4 {
					meta.Year = text[:4]
				} else {
					meta.Year = text
				}
			}
		case "TCON":
			if meta.Genre == "" {
				meta.Genre = cleanID3Genre(text)
			}
		case "TLEN":
			if ms, err := strconv.ParseInt(text, 10, 64); err == nil && ms > 0 {
				*durationMs = ms
			}
		}
	}
}

func decodeID3Text(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	encoding := b[0]
	raw := b[1:]

	switch encoding {
	case 0: // ISO-8859-1
		return cleanString(string(raw))
	case 1, 2: // UTF-16 with BOM (1) or without BOM (2)
		if len(raw) < 2 {
			return ""
		}
		var u16 []uint16
		isLittleEndian := true
		start := 0
		if len(raw) >= 2 {
			if raw[0] == 0xFE && raw[1] == 0xFF {
				isLittleEndian = false
				start = 2
			} else if raw[0] == 0xFF && raw[1] == 0xFE {
				isLittleEndian = true
				start = 2
			}
		}
		for i := start; i+1 < len(raw); i += 2 {
			var val uint16
			if isLittleEndian {
				val = uint16(raw[i]) | (uint16(raw[i+1]) << 8)
			} else {
				val = (uint16(raw[i]) << 8) | uint16(raw[i+1])
			}
			if val == 0 {
				break
			}
			u16 = append(u16, val)
		}
		return cleanString(string(utf16.Decode(u16)))
	case 3: // UTF-8
		return cleanString(string(raw))
	default:
		return cleanString(string(raw))
	}
}

func cleanString(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	return strings.TrimSpace(s)
}

func cleanID3Genre(g string) string {
	g = strings.TrimSpace(g)
	if strings.HasPrefix(g, "(") {
		endIdx := strings.Index(g, ")")
		if endIdx > 1 {
			idStr := g[1:endIdx]
			if id, err := strconv.Atoi(idStr); err == nil {
				genreName := getID3v1Genre(byte(id))
				rest := strings.TrimSpace(g[endIdx+1:])
				if rest != "" {
					return rest
				}
				if genreName != "" {
					return genreName
				}
			}
		}
	}
	return g
}

func getID3v1Genre(id byte) string {
	genres := []string{
		"Blues", "Classic Rock", "Country", "Dance", "Disco", "Funk", "Grunge", "Hip-Hop", "Jazz", "Metal",
		"New Age", "Oldies", "Other", "Pop", "R&B", "Rap", "Reggae", "Rock", "Techno", "Industrial",
		"Alternative", "Ska", "Death Metal", "Pranks", "Soundtrack", "Euro-Techno", "Ambient", "Trip-Hop",
		"Vocal", "Jazz+Funk", "Fusion", "Trance", "Classical", "Instrumental", "Acid", "House", "Game",
		"Sound Clip", "Gospel", "Noise", "AlternRock", "Bass", "Soul", "Punk", "Space", "Meditative",
		"Instrumental Pop", "Instrumental Rock", "Ethnic", "Gothic", "Darkwave", "Techno-Industrial",
		"Electronic", "Pop-Folk", "Eurodance", "Dream", "Southern Rock", "Comedy", "Cult", "Gangsta",
		"Top 40", "Christian Rap", "Pop/Funk", "Jungle", "Native American", "Cabaret", "New Wave",
		"Psychadelic", "Rave", "Showtunes", "Trailer", "Lo-Fi", "Tribal", "Acid Punk", "Acid Jazz",
		"Polka", "Retro", "Musical", "Rock & Roll", "Hard Rock",
	}
	if int(id) < len(genres) {
		return genres[id]
	}
	return ""
}

// ----------------------------------------------------------------------
// WAV Parser
// ----------------------------------------------------------------------

func parseWAV(f *os.File, fileSize int64) *MediaMetadata {
	meta := &MediaMetadata{}
	header := make([]byte, 12)
	if _, err := f.ReadAt(header, 0); err != nil {
		return nil
	}

	if string(header[0:4]) != "RIFF" || string(header[8:12]) != "WAVE" {
		return nil
	}

	var offset int64 = 12
	var byteRate int = 0
	var dataSize int64 = 0

	for offset+8 <= fileSize {
		chunkHeader := make([]byte, 8)
		if _, err := f.ReadAt(chunkHeader, offset); err != nil {
			break
		}
		chunkID := string(chunkHeader[0:4])
		chunkSize := int64(binary.LittleEndian.Uint32(chunkHeader[4:8]))
		offset += 8

		if chunkSize < 0 || offset+chunkSize > fileSize+1 {
			break
		}

		if chunkID == "fmt " && chunkSize >= 16 {
			fmtBuf := make([]byte, 16)
			if _, err := f.ReadAt(fmtBuf, offset); err == nil {
				numChannels := int(binary.LittleEndian.Uint16(fmtBuf[2:4]))
				sampleRate := int(binary.LittleEndian.Uint32(fmtBuf[4:8]))
				byteRate = int(binary.LittleEndian.Uint32(fmtBuf[8:12]))
				bitsPerSample := int(binary.LittleEndian.Uint16(fmtBuf[14:16]))

				meta.Channels = formatChannels(numChannels)
				meta.SampleRate = formatSampleRate(sampleRate)
				if bitsPerSample > 0 && sampleRate > 0 && numChannels > 0 {
					calcBitrate := (sampleRate * bitsPerSample * numChannels) / 1000
					meta.Bitrate = fmt.Sprintf("%d kbps (%d-bit)", calcBitrate, bitsPerSample)
				}
			}
		} else if chunkID == "data" {
			dataSize = chunkSize
		} else if chunkID == "LIST" && chunkSize > 4 {
			listType := make([]byte, 4)
			if _, err := f.ReadAt(listType, offset); err == nil && string(listType) == "INFO" {
				parseRIFFInfo(f, offset+4, chunkSize-4, meta)
			}
		}

		offset += chunkSize
		if chunkSize%2 != 0 {
			offset++ // Pad byte
		}
	}

	if byteRate > 0 && dataSize > 0 {
		durationSec := float64(dataSize) / float64(byteRate)
		meta.Duration = formatDuration(durationSec)
	}

	return meta
}

func parseRIFFInfo(f *os.File, startOffset int64, length int64, meta *MediaMetadata) {
	end := startOffset + length
	offset := startOffset

	for offset+8 <= end {
		tagHeader := make([]byte, 8)
		if _, err := f.ReadAt(tagHeader, offset); err != nil {
			break
		}
		tagID := string(tagHeader[0:4])
		tagLen := int64(binary.LittleEndian.Uint32(tagHeader[4:8]))
		offset += 8

		if tagLen <= 0 || offset+tagLen > end {
			break
		}

		tagData := make([]byte, tagLen)
		if _, err := f.ReadAt(tagData, offset); err == nil {
			val := cleanString(string(tagData))
			switch tagID {
			case "INAM": // Title
				if meta.Title == "" {
					meta.Title = val
				}
			case "IART": // Artist
				if meta.Artist == "" {
					meta.Artist = val
				}
			case "IPRD": // Album
				if meta.Album == "" {
					meta.Album = val
				}
			case "ICRD": // Creation Date / Year
				if meta.Year == "" {
					meta.Year = val
				}
			case "IGNR": // Genre
				if meta.Genre == "" {
					meta.Genre = val
				}
			}
		}

		offset += tagLen
		if tagLen%2 != 0 {
			offset++
		}
	}
}

// ----------------------------------------------------------------------
// MP4 / M4A / MOV Parser (ISO-BMFF)
// ----------------------------------------------------------------------

func parseMP4(f *os.File, fileSize int64) *MediaMetadata {
	meta := &MediaMetadata{}
	var offset int64 = 0

	for offset+8 <= fileSize {
		hdr := make([]byte, 8)
		if _, err := f.ReadAt(hdr, offset); err != nil {
			break
		}

		boxSize := int64(binary.BigEndian.Uint32(hdr[0:4]))
		boxType := string(hdr[4:8])
		hdrSize := int64(8)

		if boxSize == 1 { // 64-bit size
			extHdr := make([]byte, 8)
			if _, err := f.ReadAt(extHdr, offset+8); err != nil {
				break
			}
			boxSize = int64(binary.BigEndian.Uint64(extHdr))
			hdrSize = 16
		} else if boxSize == 0 { // Extends to end of file
			boxSize = fileSize - offset
		}

		if boxSize < hdrSize || offset+boxSize > fileSize+1 {
			break
		}

		if boxType == "moov" {
			parseMP4Moov(f, offset+hdrSize, boxSize-hdrSize, meta)
			break
		}

		offset += boxSize
	}

	return meta
}

func parseMP4Moov(f *os.File, startOffset int64, length int64, meta *MediaMetadata) {
	end := startOffset + length
	offset := startOffset

	for offset+8 <= end {
		hdr := make([]byte, 8)
		if _, err := f.ReadAt(hdr, offset); err != nil {
			break
		}

		boxSize := int64(binary.BigEndian.Uint32(hdr[0:4]))
		boxType := string(hdr[4:8])
		hdrSize := int64(8)

		if boxSize == 1 {
			extHdr := make([]byte, 8)
			if _, err := f.ReadAt(extHdr, offset+8); err != nil {
				break
			}
			boxSize = int64(binary.BigEndian.Uint64(extHdr))
			hdrSize = 16
		}

		if boxSize < hdrSize || offset+boxSize > end {
			break
		}

		payloadOffset := offset + hdrSize
		payloadSize := boxSize - hdrSize

		switch boxType {
		case "mvhd":
			buf := make([]byte, 32)
			if _, err := f.ReadAt(buf, payloadOffset); err == nil {
				ver := buf[0]
				var timescale, duration uint64
				if ver == 1 && payloadSize >= 28 {
					timescale = uint64(binary.BigEndian.Uint32(buf[20:24]))
					durBuf := make([]byte, 8)
					f.ReadAt(durBuf, payloadOffset+24)
					duration = binary.BigEndian.Uint64(durBuf)
				} else if ver == 0 && payloadSize >= 20 {
					timescale = uint64(binary.BigEndian.Uint32(buf[12:16]))
					duration = uint64(binary.BigEndian.Uint32(buf[16:20]))
				}
				if timescale > 0 && duration > 0 {
					sec := float64(duration) / float64(timescale)
					meta.Duration = formatDuration(sec)
				}
			}
		case "trak":
			parseMP4Trak(f, payloadOffset, payloadSize, meta)
		case "udta":
			parseMP4Udta(f, payloadOffset, payloadSize, meta)
		}

		offset += boxSize
	}
}

func parseMP4Trak(f *os.File, startOffset int64, length int64, meta *MediaMetadata) {
	end := startOffset + length
	offset := startOffset

	for offset+8 <= end {
		hdr := make([]byte, 8)
		if _, err := f.ReadAt(hdr, offset); err != nil {
			break
		}
		boxSize := int64(binary.BigEndian.Uint32(hdr[0:4]))
		boxType := string(hdr[4:8])
		if boxSize < 8 || offset+boxSize > end {
			break
		}

		payloadOffset := offset + 8
		payloadSize := boxSize - 8

		if boxType == "tkhd" && payloadSize >= 84 {
			buf := make([]byte, payloadSize)
			if _, err := f.ReadAt(buf, payloadOffset); err == nil {
				ver := buf[0]
				var wOffset, hOffset int
				if ver == 1 {
					wOffset = 88
					hOffset = 92
				} else {
					wOffset = 76
					hOffset = 80
				}
				if len(buf) >= hOffset+4 {
					wFixed := binary.BigEndian.Uint32(buf[wOffset : wOffset+4])
					hFixed := binary.BigEndian.Uint32(buf[hOffset : hOffset+4])
					width := int(wFixed >> 16)
					height := int(hFixed >> 16)
					if width > 0 && height > 0 && meta.Resolution == "" {
						meta.Resolution = formatResolution(width, height)
					}
				}
			}
		}

		offset += boxSize
	}
}

func parseMP4Udta(f *os.File, startOffset int64, length int64, meta *MediaMetadata) {
	// Read udta content looking for iTunes tags
	buf := make([]byte, length)
	if _, err := f.ReadAt(buf, startOffset); err != nil {
		return
	}

	tags := map[string]*string{
		"\xa9nam": &meta.Title,
		"\xa9ART": &meta.Artist,
		"aART":    &meta.Artist,
		"\xa9alb": &meta.Album,
		"\xa9day": &meta.Year,
		"\xa9gen": &meta.Genre,
		"gnre":    &meta.Genre,
	}

	for tagKey, fieldPtr := range tags {
		if *fieldPtr != "" {
			continue
		}
		idx := bytes.Index(buf, []byte(tagKey))
		if idx >= 0 && idx+8 < len(buf) {
			dataIdx := bytes.Index(buf[idx:], []byte("data"))
			if dataIdx >= 0 {
				absDataIdx := idx + dataIdx + 4
				if absDataIdx+8 < len(buf) {
					// 4 bytes type, 4 bytes locale -> then string content
					contentStart := absDataIdx + 8
					contentEnd := contentStart
					for contentEnd < len(buf) && contentEnd < contentStart+256 && buf[contentEnd] != 0 {
						contentEnd++
					}
					if contentEnd > contentStart {
						val := cleanString(string(buf[contentStart:contentEnd]))
						if val != "" {
							if tagKey == "\xa9day" && len(val) >= 4 {
								*fieldPtr = val[:4]
							} else {
								*fieldPtr = val
							}
						}
					}
				}
			}
		}
	}
}

// ----------------------------------------------------------------------
// Matroska / WebM Parser (EBML)
// ----------------------------------------------------------------------

func parseMatroska(f *os.File, fileSize int64) *MediaMetadata {
	meta := &MediaMetadata{}
	header := make([]byte, 4)
	if _, err := f.ReadAt(header, 0); err != nil {
		return nil
	}

	// EBML Header: 0x1A 0x45 0xDF 0xA3
	if header[0] != 0x1A || header[1] != 0x45 || header[2] != 0xDF || header[3] != 0xA3 {
		return nil
	}

	// Scan first 1MB for Info and Tracks elements
	readLen := int64(1024 * 1024)
	if readLen > fileSize {
		readLen = fileSize
	}
	buf := make([]byte, readLen)
	if _, err := f.ReadAt(buf, 0); err != nil && err != io.EOF {
		return nil
	}

	// Scan for Duration element (0x44 0x89)
	timecodeScale := 1000000.0 // Default 1ms in ns
	tcIdx := bytes.Index(buf, []byte{0x2A, 0xD7, 0xB1})
	if tcIdx >= 0 && tcIdx+7 < len(buf) {
		tcLen := int(buf[tcIdx+3] & 0x7F)
		if tcLen == 3 && tcIdx+4+tcLen <= len(buf) {
			val := int64(buf[tcIdx+4])<<16 | int64(buf[tcIdx+5])<<8 | int64(buf[tcIdx+6])
			if val > 0 {
				timecodeScale = float64(val)
			}
		}
	}

	durIdx := bytes.Index(buf, []byte{0x44, 0x89})
	if durIdx >= 0 && durIdx+6 < len(buf) {
		durLen := int(buf[durIdx+2] & 0x7F)
		if durLen == 4 && durIdx+3+durLen <= len(buf) {
			bits := binary.BigEndian.Uint32(buf[durIdx+3 : durIdx+3+durLen])
			durFloat := float64(math.Float32frombits(bits))
			sec := (durFloat * timecodeScale) / 1e9
			meta.Duration = formatDuration(sec)
		} else if durLen == 8 && durIdx+3+durLen <= len(buf) {
			bits := binary.BigEndian.Uint64(buf[durIdx+3 : durIdx+3+durLen])
			durFloat := math.Float64frombits(bits)
			sec := (durFloat * timecodeScale) / 1e9
			meta.Duration = formatDuration(sec)
		}
	}

	// Video Width (0xB0) and Height (0xBA)
	wIdx := bytes.Index(buf, []byte{0xB0})
	hIdx := bytes.Index(buf, []byte{0xBA})
	if wIdx >= 0 && hIdx >= 0 && wIdx+4 < len(buf) && hIdx+4 < len(buf) {
		wLen := int(buf[wIdx+1] & 0x7F)
		hLen := int(buf[hIdx+1] & 0x7F)
		if wLen >= 1 && wLen <= 4 && wIdx+2+wLen <= len(buf) &&
			hLen >= 1 && hLen <= 4 && hIdx+2+hLen <= len(buf) {
			var width, height int
			for k := 0; k < wLen; k++ {
				width = (width << 8) | int(buf[wIdx+2+k])
			}
			for k := 0; k < hLen; k++ {
				height = (height << 8) | int(buf[hIdx+2+k])
			}
			if width > 0 && height > 0 {
				meta.Resolution = formatResolution(width, height)
			}
		}
	}

	return meta
}
