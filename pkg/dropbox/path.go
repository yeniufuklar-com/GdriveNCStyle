package dropbox

import (
	"path"
	"strings"
)

// NormalizePath converts an NCommander-style path to the Dropbox API path.
// Dropbox uses "" for the root and leading-slash paths otherwise.
func NormalizePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = path.Clean(p)
	if p == "/" || p == "." {
		return ""
	}
	return p
}

// DisplayPath converts a Dropbox API path back to the NCommander virtual path.
func DisplayPath(p string) string {
	p = NormalizePath(p)
	if p == "" {
		return "/"
	}
	return p
}

// IsRoot reports whether p denotes the Dropbox root.
func IsRoot(p string) bool {
	return NormalizePath(p) == ""
}
