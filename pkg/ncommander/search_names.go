package ncommander

import (
	"strconv"
	"strings"
)

var doubleExts = []string{".tar.gz", ".tar.bz2", ".tar.xz"}

// flattenName returns a collision-free file name for flattening into a single
// directory. If taken(name) is false, name is returned unchanged. Otherwise it
// appends " (N)" starting at N=2 before the extension until taken returns false.
func flattenName(name string, taken func(string) bool) string {
	if taken == nil || !taken(name) {
		return name
	}

	stem, ext := splitStemExt(name)
	for n := 2; ; n++ {
		candidate := stem + " (" + strconv.Itoa(n) + ")" + ext
		if !taken(candidate) {
			return candidate
		}
	}
}

func splitStemExt(name string) (stem, ext string) {
	for _, sfx := range doubleExts {
		if len(name) == len(sfx) && strings.EqualFold(name, sfx) {
			return name, ""
		}
		if len(name) > len(sfx) && strings.EqualFold(name[len(name)-len(sfx):], sfx) {
			cut := len(name) - len(sfx)
			return name[:cut], name[cut:]
		}
	}

	dot := strings.LastIndexByte(name, '.')
	if dot <= 0 || dot == len(name)-1 {
		return name, ""
	}
	return name[:dot], name[dot:]
}
