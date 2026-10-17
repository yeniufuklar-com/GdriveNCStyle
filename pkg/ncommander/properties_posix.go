//go:build !windows

package ncommander

import (
	"fmt"
	"os"
	"os/user"
	"strconv"
	"syscall"
	"time"
)

// getLocalPlatformMetadata extracts Linux/POSIX specific file metadata
func getLocalPlatformMetadata(info os.FileInfo, path string) (createdTime *time.Time, accessedTime *time.Time, sizeOnDisk int64, permissions string, attributes string, isSymlink bool, symlinkTarget string) {
	// Check symlink
	lfi, lerr := os.Lstat(path)
	if lerr == nil && lfi.Mode()&os.ModeSymlink != 0 {
		isSymlink = true
		if target, rerr := os.Readlink(path); rerr == nil {
			symlinkTarget = target
		}
	}

	mode := info.Mode()
	permOctal := fmt.Sprintf("%04o", mode.Perm())
	permissions = fmt.Sprintf("%s (%s)", mode.String(), permOctal)

	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		// Size on disk: 512-byte blocks
		sizeOnDisk = stat.Blocks * 512

		// Times
		aTime := time.Unix(stat.Atim.Sec, stat.Atim.Nsec)
		accessedTime = &aTime

		// Change / Status time
		cTime := time.Unix(stat.Ctim.Sec, stat.Ctim.Nsec)
		createdTime = &cTime

		// Owner & Group
		uidStr := strconv.Itoa(int(stat.Uid))
		gidStr := strconv.Itoa(int(stat.Gid))
		ownerName := uidStr
		groupName := gidStr

		if u, err := user.LookupId(uidStr); err == nil {
			ownerName = u.Username
		}
		if g, err := user.LookupGroupId(gidStr); err == nil {
			groupName = g.Name
		}
		attributes = fmt.Sprintf("Sahip: %s, Grup: %s", ownerName, groupName)
	}

	return
}

// calculateLocalFileSizeOnDisk returns the actual disk allocation in bytes for a file or directory
func calculateLocalFileSizeOnDisk(info os.FileInfo) int64 {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return stat.Blocks * 512
	}
	sz := info.Size()
	if sz <= 0 {
		return 0
	}
	const clusterSize = int64(4096)
	return ((sz + clusterSize - 1) / clusterSize) * clusterSize
}
