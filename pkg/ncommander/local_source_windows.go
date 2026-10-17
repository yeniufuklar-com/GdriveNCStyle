//go:build windows

package ncommander

import (
	"fmt"
	"os"
	"syscall"
)

// GetDrives lists available Windows drive letters
func GetDrives() []FileEntry {
	var drives []FileEntry
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	procGetLogicalDrives := kernel32.NewProc("GetLogicalDrives")

	ret, _, _ := procGetLogicalDrives.Call()
	bitmask := uint32(ret)

	for i := 0; i < 26; i++ {
		if (bitmask & (1 << i)) != 0 {
			driveLetter := string(rune('A'+i)) + ":\\"
			// Check if accessible
			label := driveLetter
			if _, err := os.Stat(driveLetter); err == nil {
				label = fmt.Sprintf("%s (Sürücü)", driveLetter)
			}
			drives = append(drives, FileEntry{
				Name:        label,
				FullPath:    driveLetter,
				IsDir:       true,
				Size:        0,
				SizeDisplay: "",
				TypeLabel:   "Yerel Disk",
				ModTimeStr:  "",
				Extension:   "",
			})
		}
	}
	return drives
}
