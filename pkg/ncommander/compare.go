package ncommander

import (
	"math"
	"strings"
	"time"
)

// CompareDirectories compares two sets of file entries (left and right)
// and returns the entries that differ or are missing on either side.
func CompareDirectories(left []FileEntry, right []FileEntry) ([]FileEntry, []FileEntry) {
	leftByName := make(map[string]FileEntry)
	for _, e := range left {
		if e.Name != ".." {
			leftByName[strings.ToLower(e.Name)] = e
		}
	}

	rightByName := make(map[string]FileEntry)
	for _, e := range right {
		if e.Name != ".." {
			rightByName[strings.ToLower(e.Name)] = e
		}
	}

	var leftDiffering []FileEntry
	var rightDiffering []FileEntry

	for k, lEntry := range leftByName {
		rEntry, found := rightByName[k]
		if !found {
			leftDiffering = append(leftDiffering, lEntry)
		} else if !areEntriesEqual(lEntry, rEntry) {
			leftDiffering = append(leftDiffering, lEntry)
			rightDiffering = append(rightDiffering, rEntry)
		}
	}

	for k, rEntry := range rightByName {
		if _, found := leftByName[k]; !found {
			rightDiffering = append(rightDiffering, rEntry)
		}
	}

	return leftDiffering, rightDiffering
}

func areEntriesEqual(a, b FileEntry) bool {
	if a.IsDir != b.IsDir {
		return false
	}
	if a.IsDir {
		return true // Directory names match, recurse comparison is done when entering
	}
	if a.Size != b.Size {
		return false
	}
	return datesEqual(a.ModifiedUtc, b.ModifiedUtc)
}

func datesEqual(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	diff := math.Abs(a.Sub(*b).Seconds())
	return diff < 3.0 // 3 seconds tolerance for varying filesystem timestamp precisions
}
