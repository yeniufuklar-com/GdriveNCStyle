package ncommander

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestParseWAV(t *testing.T) {
	tmpDir := t.TempDir()
	wavFile := filepath.Join(tmpDir, "test.wav")

	f, err := os.Create(wavFile)
	if err != nil {
		t.Fatalf("Failed to create wav: %v", err)
	}

	// Create RIFF WAVE file (44.1kHz, 16-bit, stereo, 2 seconds of audio)
	sampleRate := uint32(44100)
	channels := uint16(2)
	bitsPerSample := uint16(16)
	byteRate := sampleRate * uint32(channels) * uint32(bitsPerSample/8) // 176400
	blockAlign := channels * (bitsPerSample / 8)                        // 4
	dataSize := byteRate * 2                                            // 352800 bytes = 2.0s

	f.WriteString("RIFF")
	binary.Write(f, binary.LittleEndian, uint32(36+dataSize))
	f.WriteString("WAVE")

	// fmt chunk
	f.WriteString("fmt ")
	binary.Write(f, binary.LittleEndian, uint32(16))
	binary.Write(f, binary.LittleEndian, uint16(1)) // PCM
	binary.Write(f, binary.LittleEndian, channels)
	binary.Write(f, binary.LittleEndian, sampleRate)
	binary.Write(f, binary.LittleEndian, byteRate)
	binary.Write(f, binary.LittleEndian, blockAlign)
	binary.Write(f, binary.LittleEndian, bitsPerSample)

	// data chunk
	f.WriteString("data")
	binary.Write(f, binary.LittleEndian, dataSize)
	f.Write(make([]byte, dataSize))
	f.Close()

	meta := ExtractMediaMetadata(wavFile)
	if meta == nil {
		t.Fatalf("Expected non-nil MediaMetadata for WAV")
	}

	if meta.Duration != "00:02" {
		t.Errorf("Expected duration 00:02, got %s", meta.Duration)
	}
	if meta.Channels != "Stereo (2 kanal)" {
		t.Errorf("Expected Stereo, got %s", meta.Channels)
	}
	if meta.SampleRate != "44.1 kHz" {
		t.Errorf("Expected 44.1 kHz, got %s", meta.SampleRate)
	}
}

func TestParseMP3ID3v1(t *testing.T) {
	tmpDir := t.TempDir()
	mp3File := filepath.Join(tmpDir, "test.mp3")

	f, err := os.Create(mp3File)
	if err != nil {
		t.Fatalf("Failed to create mp3: %v", err)
	}

	// Write 1KB dummy audio
	f.Write(make([]byte, 1024))

	// Write ID3v1 128-byte tag at the end
	tag := make([]byte, 128)
	copy(tag[0:3], "TAG")
	copy(tag[3:33], "My Song Title                 ")
	copy(tag[33:63], "My Artist                     ")
	copy(tag[63:93], "My Album                      ")
	copy(tag[93:97], "2024")
	tag[127] = 17 // Rock
	f.Write(tag)
	f.Close()

	meta := ExtractMediaMetadata(mp3File)
	if meta == nil {
		t.Fatalf("Expected non-nil MediaMetadata for MP3")
	}

	if meta.Title != "My Song Title" {
		t.Errorf("Expected title 'My Song Title', got '%s'", meta.Title)
	}
	if meta.Artist != "My Artist" {
		t.Errorf("Expected artist 'My Artist', got '%s'", meta.Artist)
	}
	if meta.Album != "My Album" {
		t.Errorf("Expected album 'My Album', got '%s'", meta.Album)
	}
	if meta.Year != "2024" {
		t.Errorf("Expected year '2024', got '%s'", meta.Year)
	}
	if meta.Genre != "Rock" {
		t.Errorf("Expected genre 'Rock', got '%s'", meta.Genre)
	}
}
