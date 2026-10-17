//go:build windows

package ncommander

import (
	"os"
	"strings"
	"syscall"
	"time"
)

const (
	fileAttributeReadOnly   = 0x00000001
	fileAttributeHidden     = 0x00000002
	fileAttributeSystem     = 0x00000004
	fileAttributeArchive    = 0x00000020
	fileAttributeCompressed = 0x00000800
	fileAttributeEncrypted  = 0x00004000
)

// getLocalPlatformMetadata extracts Windows specific file metadata
func getLocalPlatformMetadata(info os.FileInfo, path string) (createdTime *time.Time, accessedTime *time.Time, sizeOnDisk int64, permissions string, attributes string, isSymlink bool, symlinkTarget string) {
	// Check symlink / reparse point
	lfi, lerr := os.Lstat(path)
	if lerr == nil && lfi.Mode()&os.ModeSymlink != 0 {
		isSymlink = true
		if target, rerr := os.Readlink(path); rerr == nil {
			symlinkTarget = target
		}
	}

	mode := info.Mode()
	permissions = mode.String()

	if d, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		cTime := time.Unix(0, d.CreationTime.Nanoseconds())
		createdTime = &cTime

		aTime := time.Unix(0, d.LastAccessTime.Nanoseconds())
		accessedTime = &aTime

		var attrs []string
		if d.FileAttributes&fileAttributeReadOnly != 0 {
			attrs = append(attrs, "Salt Okunur (Read-Only)")
		}
		if d.FileAttributes&fileAttributeHidden != 0 {
			attrs = append(attrs, "Gizli (Hidden)")
		}
		if d.FileAttributes&fileAttributeSystem != 0 {
			attrs = append(attrs, "Sistem (System)")
		}
		if d.FileAttributes&fileAttributeArchive != 0 {
			attrs = append(attrs, "Arşiv (Archive)")
		}
		if d.FileAttributes&fileAttributeCompressed != 0 {
			attrs = append(attrs, "Sıkıştırılmış (Compressed)")
		}
		if d.FileAttributes&fileAttributeEncrypted != 0 {
			attrs = append(attrs, "Şifrelenmiş (Encrypted)")
		}

		if len(attrs) > 0 {
			attributes = strings.Join(attrs, ", ")
		} else {
			attributes = "Normal"
		}

		// Estimate size on disk: align size to 4KB cluster
		fileSize := (int64(d.FileSizeHigh) << 32) + int64(d.FileSizeLow)
		if fileSize > 0 {
			clusterSize := int64(4096)
			sizeOnDisk = ((fileSize + clusterSize - 1) / clusterSize) * clusterSize
		}
	}

	return
}

// calculateLocalFileSizeOnDisk returns the cluster-aligned disk allocation in bytes for a file or directory
func calculateLocalFileSizeOnDisk(info os.FileInfo) int64 {
	sz := info.Size()
	if sz <= 0 {
		return 0
	}
	const clusterSize = int64(4096)
	return ((sz + clusterSize - 1) / clusterSize) * clusterSize
}
