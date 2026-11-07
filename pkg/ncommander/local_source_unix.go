//go:build !windows

package ncommander

import (
	"fmt"
	"os"
	"path/filepath"
)

// GetDrives lists available Linux/Unix root mount points, home and media directories
func GetDrives() []FileEntry {
	var drives []FileEntry
	visited := make(map[string]bool)

	addEntry := func(path string, label string, typeLabel string) {
		clean := filepath.Clean(path)
		if visited[clean] {
			return
		}
		if fi, err := os.Stat(clean); err == nil && fi.IsDir() {
			visited[clean] = true
			drives = append(drives, FileEntry{
				Name:        label,
				FullPath:    clean,
				IsDir:       true,
				Size:        0,
				SizeDisplay: "",
				TypeLabel:   typeLabel,
				ModTimeStr:  "",
				Extension:   "",
			})
		}
	}

	// 1. Root Filesystem
	addEntry("/", "Kök Dizin (/)", "Sistem Kökü")

	// 2. User Home Directory
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		addEntry(home, fmt.Sprintf("Ev Dizini (%s)", filepath.Base(home)), "Kullanıcı Alanı")
	}

	// 3. User media mounts (/media, /media/$USER, /run/media/$USER)
	user := os.Getenv("USER")
	if user == "" {
		user = os.Getenv("LOGNAME")
	}
	mediaPaths := []string{"/media", "/mnt"}
	if user != "" {
		mediaPaths = append(mediaPaths, filepath.Join("/media", user), filepath.Join("/run/media", user))
	}

	for _, mediaBase := range mediaPaths {
		if entries, err := os.ReadDir(mediaBase); err == nil {
			for _, entry := range entries {
				if entry.IsDir() {
					fullPath := filepath.Join(mediaBase, entry.Name())
					// Skip if it is the user folder inside /media itself
					if mediaBase == "/media" && user != "" && entry.Name() == user {
						continue
					}
					subEntries, err := os.ReadDir(fullPath)
					if err != nil || len(subEntries) == 0 {
						continue
					}
					addEntry(fullPath, fmt.Sprintf("%s (Bağlı Disk)", entry.Name()), "Harici / Bağlı Disk")
				}
			}
		}
	}

	return drives
}
