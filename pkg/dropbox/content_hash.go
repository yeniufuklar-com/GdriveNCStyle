package dropbox

import (
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"io"
)

const contentHashBlockBytes = 4 << 20

// contentHasher implements Dropbox's content_hash: the SHA-256 of the
// concatenated SHA-256 digests of consecutive 4 MiB blocks.
type contentHasher struct {
	block  hash.Hash
	filled int
	sums   []byte
}

// NewContentHasher returns a hash.Hash computing Dropbox's content_hash.
func NewContentHasher() hash.Hash {
	return &contentHasher{block: sha256.New()}
}

func (h *contentHasher) Write(p []byte) (int, error) {
	written := len(p)
	for len(p) > 0 {
		n := min(len(p), contentHashBlockBytes-h.filled)
		h.block.Write(p[:n])
		h.filled += n
		p = p[n:]
		if h.filled == contentHashBlockBytes {
			h.sums = h.block.Sum(h.sums)
			h.block.Reset()
			h.filled = 0
		}
	}
	return written, nil
}

// Sum appends the digest to b without changing the hasher's state.
func (h *contentHasher) Sum(b []byte) []byte {
	total := sha256.New()
	total.Write(h.sums)
	if h.filled > 0 {
		total.Write(h.block.Sum(nil))
	}
	return total.Sum(b)
}

func (h *contentHasher) Reset() {
	h.block.Reset()
	h.filled = 0
	h.sums = h.sums[:0]
}

func (h *contentHasher) Size() int      { return sha256.Size }
func (h *contentHasher) BlockSize() int { return sha256.BlockSize }

// ContentHashHex reads r to the end and returns its content_hash in hex.
func ContentHashHex(r io.Reader) (string, error) {
	h := NewContentHasher()
	if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
