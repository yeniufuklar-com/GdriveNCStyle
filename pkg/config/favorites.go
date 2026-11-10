package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"gdrive_mirror_wails/pkg/fsutil"
)

const FavoritesFileName = "favorites.json"

var favoritesMutex sync.RWMutex

// NCFavoriteItem represents an individual favorite folder in NCommander
type NCFavoriteItem struct {
	ID         string `json:"id,omitempty"`
	Path       string `json:"path"`
	Source     string `json:"source"` // "local" or "remote" or "gdrive:..."
	Title      string `json:"title,omitempty"`
	AddedAt    int64  `json:"addedAt,omitempty"`
	HitCount   int    `json:"hitCount,omitempty"`
	LastUsedAt int64  `json:"lastUsedAt,omitempty"`
	UseCount   int    `json:"useCount,omitempty"`
	LastUsed   int64  `json:"lastUsed,omitempty"`
}

// CompareFavoritePair represents a saved folder pair comparison in Compare tab
type CompareFavoritePair struct {
	ID              string `json:"id,omitempty"`
	LocalPath       string `json:"localPath"`
	DriveFolderID   string `json:"driveFolderId,omitempty"`
	DriveFolderName string `json:"driveFolderName,omitempty"`
	DriveID         string `json:"driveID,omitempty"`
	DrivePath       string `json:"drivePath,omitempty"`
	Label           string `json:"label,omitempty"`
	CreatedAt       int64  `json:"createdAt,omitempty"`
}

// FavoritesData bundles all user favorites for NCommander and Compare tab
type FavoritesData struct {
	NCFavorites      []NCFavoriteItem      `json:"nc_favorites"`
	CompareFavorites []CompareFavoritePair `json:"compare_favorites"`
}

// GetFavoritesFilePath returns the path to favorites.json adjacent to the executable or in current directory.
func GetFavoritesFilePath() string {
	exe, err := os.Executable()
	if err == nil {
		return filepath.Join(filepath.Dir(exe), FavoritesFileName)
	}
	return FavoritesFileName
}

// LoadFavorites reads favorites from favorites.json. If missing, checks UserConfigDir.
func LoadFavorites() (*FavoritesData, error) {
	favoritesMutex.RLock()
	defer favoritesMutex.RUnlock()

	favPath := GetFavoritesFilePath()
	favs := &FavoritesData{
		NCFavorites:      make([]NCFavoriteItem, 0),
		CompareFavorites: make([]CompareFavoritePair, 0),
	}

	data, err := os.ReadFile(favPath)
	if err != nil {
		// Try UserConfigDir fallback
		if uDir, uErr := os.UserConfigDir(); uErr == nil {
			fallbackPath := filepath.Join(uDir, "GDriveTools", FavoritesFileName)
			if fbData, fbErr := os.ReadFile(fallbackPath); fbErr == nil {
				data = fbData
				err = nil
			}
		}
	}

	if err != nil {
		if os.IsNotExist(err) {
			return favs, nil
		}
		return favs, err
	}

	if err := json.Unmarshal(data, favs); err != nil {
		return favs, err
	}

	if favs.NCFavorites == nil {
		favs.NCFavorites = make([]NCFavoriteItem, 0)
	}
	if favs.CompareFavorites == nil {
		favs.CompareFavorites = make([]CompareFavoritePair, 0)
	}

	return favs, nil
}

// SaveFavorites writes favorites to favorites.json in the working directory (with fallback).
func SaveFavorites(data *FavoritesData) error {
	favoritesMutex.Lock()
	defer favoritesMutex.Unlock()

	if data.NCFavorites == nil {
		data.NCFavorites = make([]NCFavoriteItem, 0)
	}
	if data.CompareFavorites == nil {
		data.CompareFavorites = make([]CompareFavoritePair, 0)
	}

	jsonData, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}

	targetPath := GetFavoritesFilePath()
	dir := filepath.Dir(targetPath)
	if dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0755)
	}

	writeErr := fsutil.WriteFileAtomic(targetPath, jsonData, 0600)
	if writeErr != nil && os.IsPermission(writeErr) {
		// Fallback to UserConfigDir
		if uDir, uErr := os.UserConfigDir(); uErr == nil {
			fallbackDir := filepath.Join(uDir, "GDriveTools")
			_ = os.MkdirAll(fallbackDir, 0755)
			return fsutil.WriteFileAtomic(filepath.Join(fallbackDir, FavoritesFileName), jsonData, 0600)
		}
	}

	return writeErr
}
