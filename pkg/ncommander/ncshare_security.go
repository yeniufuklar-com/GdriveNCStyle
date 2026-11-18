package ncommander

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ---------------------------------------------------------
// Sentinel Security Errors
// ---------------------------------------------------------

var (
	ErrPathTraversal          = errors.New("path traversal detected: requested path is outside shared directory")
	ErrSymlinkEscapeForbidden = errors.New("symlink escape forbidden: symlink targets outside shared directory")
	ErrInvalidPathFormat      = errors.New("invalid path format")
	ErrPermissionDenied       = errors.New("permission denied for requested action")
	ErrPINRequired            = errors.New("PIN is required")
	ErrInvalidPIN             = errors.New("invalid PIN")
	ErrPINLocked              = errors.New("too many failed PIN attempts: temporarily locked")
)

// ---------------------------------------------------------
// Chroot & Safe Path Resolution
// ---------------------------------------------------------

// resolveSafeSharePath resolves a requested relative path against the canonical root directory.
// It strictly prevents path traversal (../), symlink breakouts, null bytes, backslash traversal,
// and URL-encoded traversal attacks.
func resolveSafeSharePath(rootDir string, requestedRelPath string) (string, error) {
	if strings.TrimSpace(rootDir) == "" {
		return "", errors.New("root directory cannot be empty")
	}

	// 1. Evaluate symlinks on rootDir to obtain canonical root.
	canonicalRoot, err := filepath.EvalSymlinks(rootDir)
	if err != nil {
		return "", fmt.Errorf("invalid root directory %q: %w", rootDir, err)
	}
	canonicalRoot = filepath.Clean(canonicalRoot)

	// 2. Reject ASCII NUL (0x00) and control characters (< 0x20)
	for i := 0; i < len(requestedRelPath); i++ {
		c := requestedRelPath[i]
		if c == 0 {
			return "", ErrPathTraversal
		}
		if c < 0x20 && c != '\t' && c != '\r' && c != '\n' {
			return "", ErrInvalidPathFormat
		}
	}

	working := requestedRelPath

	// 3. URL Unescaping and double-encoding detection
	if strings.Contains(working, "%") {
		unescaped, err := url.PathUnescape(working)
		if err != nil {
			return "", ErrInvalidPathFormat
		}
		if unescaped != working {
			lower := strings.ToLower(unescaped)
			// Check for encoded dots, slashes, backslashes, or null bytes
			if strings.Contains(lower, "%2e") || strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") || strings.Contains(lower, "%00") {
				return "", ErrPathTraversal
			}
			// Check if double unescaping produces traversal characters
			if secondUnescape, err := url.PathUnescape(unescaped); err == nil && secondUnescape != unescaped {
				if strings.Contains(secondUnescape, "..") || strings.Contains(secondUnescape, "/") || strings.Contains(secondUnescape, "\\") {
					return "", ErrPathTraversal
				}
			}
		}
		working = unescaped
	}

	// Re-verify no null bytes after decoding
	if strings.ContainsRune(working, 0) {
		return "", ErrPathTraversal
	}

	// 4. Normalize backslashes to forward slashes
	normalized := strings.ReplaceAll(working, "\\", "/")

	// 5. Reject Windows volume / drive letters (e.g. C:) or UNC paths (// or \\)
	if len(normalized) >= 2 {
		c := normalized[0]
		if ((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) && normalized[1] == ':' {
			return "", ErrInvalidPathFormat
		}
	}
	if strings.HasPrefix(normalized, "//") || strings.HasPrefix(working, "\\\\") {
		return "", ErrInvalidPathFormat
	}

	// 6. Check segments for raw dot traversal (.., ..., ...., etc.)
	rawSegments := strings.Split(normalized, "/")
	for _, seg := range rawSegments {
		trimmedSeg := strings.TrimSpace(seg)
		if len(trimmedSeg) >= 2 && strings.Trim(trimmedSeg, ".") == "" {
			return "", ErrPathTraversal
		}
	}

	// 7. Clean the relative path
	cleaned := path.Clean("/" + normalized)
	if cleaned == "/" {
		return canonicalRoot, nil
	}

	cleanRel := strings.TrimPrefix(cleaned, "/")
	cleanSegments := strings.Split(cleanRel, "/")
	for _, seg := range cleanSegments {
		if seg == ".." || seg == "." {
			return "", ErrPathTraversal
		}
	}

	// 8. Join with canonical root and verify prefix containment
	targetCandidate := filepath.Join(canonicalRoot, filepath.FromSlash(cleanRel))
	targetCandidate = filepath.Clean(targetCandidate)

	rel, err := filepath.Rel(canonicalRoot, targetCandidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", ErrPathTraversal
	}

	// 9. Symlink Escape Protection
	if _, err := os.Lstat(targetCandidate); err == nil {
		// Target exists: evaluate symlinks
		evalTarget, err := filepath.EvalSymlinks(targetCandidate)
		if err != nil {
			return "", ErrSymlinkEscapeForbidden
		}
		evalTarget = filepath.Clean(evalTarget)
		relEval, err := filepath.Rel(canonicalRoot, evalTarget)
		if err != nil || relEval == ".." || strings.HasPrefix(relEval, ".."+string(filepath.Separator)) {
			return "", ErrSymlinkEscapeForbidden
		}
		return evalTarget, nil
	} else if os.IsNotExist(err) {
		// Target does not exist yet: verify that the closest existing parent does not escape
		curr := filepath.Dir(targetCandidate)
		for {
			if _, lerr := os.Lstat(curr); lerr == nil {
				evalCurr, err := filepath.EvalSymlinks(curr)
				if err != nil {
					return "", ErrSymlinkEscapeForbidden
				}
				evalCurr = filepath.Clean(evalCurr)
				relAncestor, err := filepath.Rel(canonicalRoot, evalCurr)
				if err != nil || relAncestor == ".." || strings.HasPrefix(relAncestor, ".."+string(filepath.Separator)) {
					return "", ErrSymlinkEscapeForbidden
				}
				break
			}
			parent := filepath.Dir(curr)
			if parent == curr {
				break
			}
			curr = parent
		}
		return targetCandidate, nil
	} else {
		return "", err
	}
}

// ---------------------------------------------------------
// Permission Matrix Validation
// ---------------------------------------------------------

// checkPermission verifies if a given action is allowed under the current share permission.
//
// Perms:
//   - "ro": read-only (info, list, stat, exists, download, get_content, heartbeat)
//   - "drop": download + upload new file + mkdir (no overwrite, no delete, no rename, no save_content)
//   - "rw": full read/write access
func checkPermission(perm string, action string) error {
	if !IsValidPermission(perm) {
		return ErrInvalidPermission
	}

	act := strings.ToLower(strings.TrimSpace(action))

	// Actions allowed in all modes (ro, drop, rw)
	switch act {
	case "info", "list", "files", "stat", "exists", "download", "get_content", "content_read", "heartbeat":
		return nil
	}

	// Write / Mutation actions
	switch perm {
	case NCSharePermRO:
		return fmt.Errorf("%w: write operations not allowed under read-only permission", ErrPermissionDenied)

	case NCSharePermDrop:
		switch act {
		case "upload", "upload_new", "mkdir":
			return nil
		case "upload_overwrite", "delete", "rmdir", "rename", "save_content", "content_write":
			return fmt.Errorf("%w: delete or modify operations not allowed under drop-only permission", ErrPermissionDenied)
		default:
			return ErrPermissionDenied
		}

	case NCSharePermRW:
		switch act {
		case "upload", "upload_new", "upload_overwrite", "mkdir", "rmdir", "delete", "rename", "save_content", "content_write":
			return nil
		default:
			return ErrPermissionDenied
		}
	}

	return ErrPermissionDenied
}

// ---------------------------------------------------------
// PIN Rate Limiting & Verification
// ---------------------------------------------------------

// HashPIN generates a SHA-256 salted hash of a PIN.
func HashPIN(pin string, salt string) string {
	h := sha256.Sum256([]byte(pin + ":" + salt))
	return hex.EncodeToString(h[:])
}

// ExtractClientIP extracts the host/IP from a RemoteAddr string (e.g. "127.0.0.1:54321").
func ExtractClientIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err == nil && host != "" {
		return host
	}
	return remoteAddr
}

type pinAttemptRecord struct {
	count       int
	firstFail   time.Time
	lockedUntil time.Time
}

// PINRateLimiter protects shares against brute-force attacks by locking out remote IPs
// after 5 consecutive failed PIN attempts within a 5-minute rolling window for 15 minutes.
type PINRateLimiter struct {
	mu              sync.Mutex
	failedAttempts  map[string]*pinAttemptRecord
	maxAttempts     int
	window          time.Duration
	lockoutDuration time.Duration
}

// NewPINRateLimiter creates a new PIN rate limiter with standard security thresholds.
func NewPINRateLimiter() *PINRateLimiter {
	return &PINRateLimiter{
		failedAttempts:  make(map[string]*pinAttemptRecord),
		maxAttempts:     5,
		window:          5 * time.Minute,
		lockoutDuration: 15 * time.Minute,
	}
}

// IsLocked checks if the given remote IP is currently locked out.
func (l *PINRateLimiter) IsLocked(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	rec, exists := l.failedAttempts[ip]
	if !exists {
		return false
	}

	now := time.Now()
	if !rec.lockedUntil.IsZero() {
		if now.Before(rec.lockedUntil) {
			return true
		}
		// Lockout expired, reset record
		delete(l.failedAttempts, ip)
		return false
	}

	return false
}

// RecordFailure logs a failed attempt and returns whether the IP is now locked.
func (l *PINRateLimiter) RecordFailure(ip string) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	rec, exists := l.failedAttempts[ip]
	if !exists || now.Sub(rec.firstFail) > l.window {
		rec = &pinAttemptRecord{
			count:     1,
			firstFail: now,
		}
		l.failedAttempts[ip] = rec
		return false, l.maxAttempts - 1
	}

	rec.count++
	if rec.count >= l.maxAttempts {
		rec.lockedUntil = now.Add(l.lockoutDuration)
		return true, 0
	}

	remaining := l.maxAttempts - rec.count
	if remaining < 0 {
		remaining = 0
	}
	return false, remaining
}

// RecordSuccess clears any failure records for the given IP upon successful authentication.
func (l *PINRateLimiter) RecordSuccess(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.failedAttempts, ip)
}

// Reset explicitly clears the rate limit state for an IP.
func (l *PINRateLimiter) Reset(ip string) {
	l.RecordSuccess(ip)
}

// VerifyPIN performs constant-time verification of a PIN against expected PIN or salted hash,
// with automatic brute-force rate limit tracking.
func VerifyPIN(remoteIP string, providedPIN string, expectedPINOrHash string, salt string, limiter *PINRateLimiter) error {
	// If share does not require PIN
	if expectedPINOrHash == "" {
		return nil
	}

	ip := ExtractClientIP(remoteIP)

	if limiter != nil && limiter.IsLocked(ip) {
		return ErrPINLocked
	}

	if strings.TrimSpace(providedPIN) == "" {
		return ErrPINRequired
	}

	// Check plaintext match
	matched := subtle.ConstantTimeCompare([]byte(providedPIN), []byte(expectedPINOrHash)) == 1

	// Check salted hash match if not matched
	if !matched && salt != "" {
		computedHash := HashPIN(providedPIN, salt)
		matched = subtle.ConstantTimeCompare([]byte(computedHash), []byte(expectedPINOrHash)) == 1
	}

	if matched {
		if limiter != nil {
			limiter.RecordSuccess(ip)
		}
		return nil
	}

	if limiter != nil {
		locked, _ := limiter.RecordFailure(ip)
		if locked {
			return ErrPINLocked
		}
	}

	return ErrInvalidPIN
}
