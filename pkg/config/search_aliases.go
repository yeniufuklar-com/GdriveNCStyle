package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/fsutil"
)

const SearchAliasesFileName = "search_aliases.json"

var searchAliasesMutex sync.RWMutex

var searchAliasNameRegexp = regexp.MustCompile(`^[\p{L}\p{N}_-]{1,32}$`)

// SearchAlias represents a named group of file search patterns.
type SearchAlias struct {
	Name     string   `json:"name"`
	Patterns []string `json:"patterns"`
}

// DefaultSearchAliases returns the built-in search aliases in their default order.
func DefaultSearchAliases() []SearchAlias {
	return []SearchAlias{
		{
			Name:     "medya",
			Patterns: []string{"*.jpg", "*.jpeg", "*.png", "*.gif", "*.heic", "*.webp", "*.bmp", "*.tif", "*.tiff"},
		},
		{
			Name:     "video",
			Patterns: []string{"*.avi", "*.mp4", "*.mkv", "*.mov", "*.wmv", "*.m4v", "*.webm", "*.mpg", "*.mpeg"},
		},
		{
			Name:     "belge",
			Patterns: []string{"*.pdf", "*.doc", "*.docx", "*.xls", "*.xlsx", "*.ppt", "*.pptx", "*.odt", "*.ods", "*.txt", "*.rtf"},
		},
		{
			Name:     "arşiv",
			Patterns: []string{"*.zip", "*.rar", "*.7z", "*.tar", "*.gz", "*.tgz", "*.bz2", "*.xz"},
		},
		{
			Name:     "ses",
			Patterns: []string{"*.mp3", "*.wav", "*.flac", "*.aac", "*.ogg", "*.m4a", "*.wma"},
		},
	}
}

// GetSearchAliasesFilePath returns the path to search_aliases.json in the application data directory.
func GetSearchAliasesFilePath() string {
	return appdir.Path(SearchAliasesFileName)
}

// LoadSearchAliases reads search aliases from search_aliases.json.
// If the file does not exist, it writes and returns DefaultSearchAliases().
func LoadSearchAliases() ([]SearchAlias, error) {
	searchAliasesMutex.Lock()
	defer searchAliasesMutex.Unlock()

	targetPath := GetSearchAliasesFilePath()
	data, err := os.ReadFile(targetPath)
	if err != nil {
		if os.IsNotExist(err) {
			defaults := DefaultSearchAliases()
			if err := writeSearchAliasesFile(targetPath, defaults); err != nil {
				return nil, err
			}
			return defaults, nil
		}
		return nil, err
	}

	var aliases []SearchAlias
	if err := json.Unmarshal(data, &aliases); err != nil {
		return nil, err
	}
	if aliases == nil {
		aliases = make([]SearchAlias, 0)
	}
	return aliases, nil
}

// SaveSearchAliases validates, normalizes, and atomically writes search aliases to disk.
func SaveSearchAliases(list []SearchAlias) error {
	searchAliasesMutex.Lock()
	defer searchAliasesMutex.Unlock()

	normalized := make([]SearchAlias, 0, len(list))
	seen := make(map[string]struct{}, len(list))

	for _, item := range list {
		name := strings.TrimSpace(item.Name)
		if !searchAliasNameRegexp.MatchString(name) {
			return fmt.Errorf("geçersiz arama rumuzu adı %q: ad 1-32 karakter olmalı ve yalnızca harf, rakam, '_' veya '-' içermelidir", name)
		}

		// Same folding as the search query compiler: I, ı, İ and i are equal.
		key := strings.ReplaceAll(strings.ToLowerSpecial(unicode.TurkishCase, name), "ı", "i")
		if _, exists := seen[key]; exists {
			return fmt.Errorf("yinelenen arama rumuzu adı: %q", name)
		}
		seen[key] = struct{}{}

		patterns := make([]string, 0, len(item.Patterns))
		for _, p := range item.Patterns {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				patterns = append(patterns, trimmed)
			}
		}
		if len(patterns) == 0 {
			return fmt.Errorf("arama rumuzu %q için en az bir boş olmayan desen gereklidir", name)
		}

		normalized = append(normalized, SearchAlias{
			Name:     name,
			Patterns: patterns,
		})
	}

	return writeSearchAliasesFile(GetSearchAliasesFilePath(), normalized)
}

func writeSearchAliasesFile(targetPath string, aliases []SearchAlias) error {
	jsonData, err := json.MarshalIndent(aliases, "", "  ")
	if err != nil {
		return err
	}

	dir := filepath.Dir(targetPath)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}

	return fsutil.WriteFileAtomic(targetPath, jsonData, 0o600)
}
