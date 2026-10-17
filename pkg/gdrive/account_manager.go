package gdrive

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"google.golang.org/api/drive/v3"
)

const AccountsFileName = "accounts.json"

// GDriveAccountProfile represents a single authenticated Google account profile
type GDriveAccountProfile struct {
	ID           string `json:"id"`
	Email        string `json:"email"`
	DisplayName  string `json:"display_name"`
	AvatarURL    string `json:"avatar_url"`
	StorageUsed  int64  `json:"storage_used"`
	StorageTotal int64  `json:"storage_total"`
	IsDefault    bool   `json:"is_default"`
	TokenPath    string `json:"token_path"`
}

// AccountManager coordinates multi-account Google Drive profiles and authenticated services
type AccountManager struct {
	mu       sync.RWMutex
	filePath string
	profiles []GDriveAccountProfile
	services map[string]*drive.Service
	logger   func(string, string)
}

func GetAccountsFilePath() string {
	exe, err := os.Executable()
	if err == nil {
		p := filepath.Join(filepath.Dir(exe), AccountsFileName)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if _, err := os.Stat(AccountsFileName); err == nil {
		return AccountsFileName
	}
	binP := filepath.Join("build", "bin", AccountsFileName)
	if _, err := os.Stat(binP); err == nil {
		return binP
	}
	if err == nil {
		return filepath.Join(filepath.Dir(exe), AccountsFileName)
	}
	return AccountsFileName
}

func GetTokensDirPath() string {
	exe, err := os.Executable()
	baseDir := "."
	if err == nil {
		baseDir = filepath.Dir(exe)
	}
	tokensDir := filepath.Join(baseDir, "tokens")
	if _, err := os.Stat(tokensDir); err == nil {
		return tokensDir
	}
	devTokensDir := filepath.Join("build", "bin", "tokens")
	if _, err := os.Stat(devTokensDir); err == nil {
		return devTokensDir
	}
	_ = os.MkdirAll(tokensDir, 0755)
	return tokensDir
}

// NewAccountManager creates and initializes the AccountManager
func NewAccountManager(logger func(string, string)) *AccountManager {
	mgr := &AccountManager{
		filePath: GetAccountsFilePath(),
		services: make(map[string]*drive.Service),
		logger:   logger,
	}
	mgr.loadOrMigrate()
	return mgr
}

func (m *AccountManager) log(level string, msg string) {
	if m.logger != nil {
		m.logger(level, msg)
	}
}

func (m *AccountManager) loadOrMigrate() {
	m.mu.Lock()
	defer m.mu.Unlock()

	tokensDir := GetTokensDirPath()
	legacyDefaultToken := filepath.Join(tokensDir, "token_default.json")

	exe, errExe := os.Executable()
	baseDir := "."
	if errExe == nil {
		baseDir = filepath.Dir(exe)
	}
	legacyRootToken := filepath.Join(baseDir, "token.json")
	if _, err := os.Stat(legacyRootToken); os.IsNotExist(err) {
		if _, err2 := os.Stat("token.json"); err2 == nil {
			legacyRootToken = "token.json"
		}
	}

	// 1. Load profiles from accounts.json
	data, err := os.ReadFile(m.filePath)
	if err == nil && len(data) > 0 {
		var profs []GDriveAccountProfile
		if err := json.Unmarshal(data, &profs); err == nil && len(profs) > 0 {
			needsSave := false
			hasDefault := false
			for i := range profs {
				cleanPath := strings.ReplaceAll(profs[i].TokenPath, "\\", "/")
				baseName := path.Base(cleanPath)

				if profs[i].ID == "default" || baseName == "token_default.json" || baseName == "token.json" {
					newID := profs[i].ID
					if newID == "default" {
						newID = fmt.Sprintf("acc_%d", time.Now().UnixMilli())
						profs[i].ID = newID
					}
					newTokenFile := fmt.Sprintf("token_%s.json", newID)
					newTokenPath := filepath.Join(tokensDir, newTokenFile)

					resolvedOld := ResolveTokenPath(profs[i].TokenPath)
					if _, err := os.Stat(resolvedOld); err == nil {
						_ = os.Rename(resolvedOld, newTokenPath)
					} else if _, err := os.Stat(legacyDefaultToken); err == nil {
						_ = os.Rename(legacyDefaultToken, newTokenPath)
					} else if _, err := os.Stat(legacyRootToken); err == nil {
						_ = os.Rename(legacyRootToken, newTokenPath)
					}

					baseName = newTokenFile
					needsSave = true
				}

				targetRel := "tokens/" + baseName
				if profs[i].TokenPath != targetRel {
					profs[i].TokenPath = targetRel
					needsSave = true
				}

				if profs[i].IsDefault {
					hasDefault = true
				}
			}

			if !hasDefault && len(profs) > 0 {
				profs[0].IsDefault = true
				needsSave = true
			}

			_ = os.Remove(legacyRootToken)
			_ = os.Remove(legacyDefaultToken)

			m.profiles = profs
			if needsSave {
				_ = m.saveProfilesLocked()
			}
			m.log("INFO", fmt.Sprintf("Google Drive hesapları yüklendi: %d hesap kayıtlı.", len(profs)))
			return
		}
	}

	// 2. Migration: If accounts.json didn't exist, but legacy token exists
	var sourceLegacyToken string
	if _, err := os.Stat(legacyDefaultToken); err == nil {
		sourceLegacyToken = legacyDefaultToken
	} else if _, err := os.Stat(legacyRootToken); err == nil {
		sourceLegacyToken = legacyRootToken
	}

	if sourceLegacyToken != "" {
		newID := fmt.Sprintf("acc_%d", time.Now().UnixMilli())
		newTokenFile := fmt.Sprintf("token_%s.json", newID)
		newTokenPath := filepath.Join(tokensDir, newTokenFile)
		_ = os.Rename(sourceLegacyToken, newTokenPath)
		_ = os.Remove(legacyRootToken)
		_ = os.Remove(legacyDefaultToken)

		m.log("INFO", fmt.Sprintf("Eski token %s olarak tokens/ altına alındı, ana hesap profili oluşturuluyor...", newTokenFile))
		defaultProfile := GDriveAccountProfile{
			ID:           newID,
			Email:        "Ana Hesap",
			DisplayName:  "Google Drive",
			IsDefault:    true,
			TokenPath:    "tokens/" + newTokenFile,
			StorageUsed:  0,
			StorageTotal: 0,
		}
		m.profiles = []GDriveAccountProfile{defaultProfile}
		_ = m.saveProfilesLocked()

		// Background fetch account details to fill email and storage quota
		go func(accID, tokPath string) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			srv, err := GetDriveServiceWithTokenFile(ctx, tokPath, m.logger)
			if err == nil && srv != nil {
				about, aboutErr := srv.About.Get().Fields("user(displayName, emailAddress, photoLink), storageQuota(limit, usage)").Do()
				if aboutErr == nil && about != nil {
					m.mu.Lock()
					for i := range m.profiles {
						if m.profiles[i].ID == accID {
							if about.User != nil {
								m.profiles[i].Email = about.User.EmailAddress
								m.profiles[i].DisplayName = about.User.DisplayName
								m.profiles[i].AvatarURL = about.User.PhotoLink
							}
							if about.StorageQuota != nil {
								m.profiles[i].StorageUsed = about.StorageQuota.Usage
								m.profiles[i].StorageTotal = about.StorageQuota.Limit
							}
							_ = m.saveProfilesLocked()
							break
						}
					}
					m.mu.Unlock()
					m.log("INFO", fmt.Sprintf("Mevcut Google Drive hesabı güncellendi: %s (%s)", about.User.EmailAddress, about.User.DisplayName))
				}
			}
		}(newID, defaultProfile.TokenPath)
	}
}

func (m *AccountManager) saveProfilesLocked() error {
	for i := range m.profiles {
		clean := strings.ReplaceAll(m.profiles[i].TokenPath, "\\", "/")
		base := path.Base(clean)
		if strings.HasPrefix(base, "token_") && strings.HasSuffix(base, ".json") {
			m.profiles[i].TokenPath = "tokens/" + base
		}
	}
	data, err := json.MarshalIndent(m.profiles, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(m.filePath)
	if dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0755)
	}
	return os.WriteFile(m.filePath, data, 0600)
}

// GetAccounts returns a copy of all registered accounts
func (m *AccountManager) GetAccounts() []GDriveAccountProfile {
	m.mu.RLock()
	defer m.mu.RUnlock()

	res := make([]GDriveAccountProfile, len(m.profiles))
	copy(res, m.profiles)
	return res
}

// GetDefaultAccount returns the default account profile
func (m *AccountManager) GetDefaultAccount() *GDriveAccountProfile {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, p := range m.profiles {
		if p.IsDefault {
			cp := p
			return &cp
		}
	}
	if len(m.profiles) > 0 {
		cp := m.profiles[0]
		return &cp
	}
	return nil
}

// GetAccountByID returns account by ID
func (m *AccountManager) GetAccountByID(id string) *GDriveAccountProfile {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, p := range m.profiles {
		if p.ID == id {
			cp := p
			return &cp
		}
	}
	return nil
}

// SetDefaultAccount changes the default account
func (m *AccountManager) SetDefaultAccount(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	found := false
	for i := range m.profiles {
		if m.profiles[i].ID == id {
			m.profiles[i].IsDefault = true
			found = true
		} else {
			m.profiles[i].IsDefault = false
		}
	}
	if !found {
		return fmt.Errorf("hesap bulunamadı: %s", id)
	}
	return m.saveProfilesLocked()
}

// RemoveAccount removes an account and deletes its token file
func (m *AccountManager) RemoveAccount(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	idx := -1
	var tokenPath string
	wasDefault := false
	for i, p := range m.profiles {
		if p.ID == id {
			idx = i
			tokenPath = p.TokenPath
			wasDefault = p.IsDefault
			break
		}
	}
	if idx == -1 {
		return fmt.Errorf("hesap bulunamadı: %s", id)
	}

	delete(m.services, id)
	m.profiles = append(m.profiles[:idx], m.profiles[idx+1:]...)

	if wasDefault && len(m.profiles) > 0 {
		m.profiles[0].IsDefault = true
	}

	if tokenPath != "" {
		_ = os.Remove(ResolveTokenPath(tokenPath))
	}

	m.log("INFO", fmt.Sprintf("Google Drive hesabı kaldırıldı: ID=%s", id))
	return m.saveProfilesLocked()
}

// AddNewAccount performs browser-based OAuth authorization, creates new profile, and returns it
func (m *AccountManager) AddNewAccount(ctx context.Context) (*GDriveAccountProfile, error) {
	accountID := fmt.Sprintf("acc_%d", time.Now().UnixNano()/int64(time.Millisecond))
	tokenFileName := fmt.Sprintf("token_%s.json", accountID)
	tokensDir := GetTokensDirPath()
	destTokenPath := filepath.Join(tokensDir, tokenFileName)

	m.log("INFO", fmt.Sprintf("Yeni Google Drive hesabı için yetkilendirme başlatılıyor (ID: %s)...", accountID))

	srv, err := AuthorizeNewAccount(ctx, destTokenPath, m.logger)
	if err != nil {
		return nil, fmt.Errorf("hesap yetkilendirilemedi: %w", err)
	}

	about, err := srv.About.Get().Fields("user(displayName, emailAddress, photoLink), storageQuota(limit, usage)").Do()
	if err != nil {
		m.log("WARNING", fmt.Sprintf("Hesap profil detayları alınamadı: %v", err))
	}

	email := "Bilinmeyen Hesap"
	displayName := "Google Hesabı"
	avatarURL := ""
	var storageUsed int64 = 0
	var storageTotal int64 = 0

	if about != nil {
		if about.User != nil {
			email = about.User.EmailAddress
			displayName = about.User.DisplayName
			avatarURL = about.User.PhotoLink
		}
		if about.StorageQuota != nil {
			storageUsed = about.StorageQuota.Usage
			storageTotal = about.StorageQuota.Limit
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Check if this email already exists
	for i, p := range m.profiles {
		if strings.EqualFold(p.Email, email) && email != "" && email != "Bilinmeyen Hesap" {
			// Update existing profile token
			_ = os.Remove(ResolveTokenPath(p.TokenPath))
			m.profiles[i].TokenPath = "tokens/" + tokenFileName
			m.profiles[i].DisplayName = displayName
			m.profiles[i].AvatarURL = avatarURL
			m.profiles[i].StorageUsed = storageUsed
			m.profiles[i].StorageTotal = storageTotal
			m.services[p.ID] = srv
			_ = m.saveProfilesLocked()
			m.log("INFO", fmt.Sprintf("Mevcut Google hesabı yetkisi yenilendi: %s", email))
			cp := m.profiles[i]
			return &cp, nil
		}
	}

	isFirst := len(m.profiles) == 0
	newProfile := GDriveAccountProfile{
		ID:           accountID,
		Email:        email,
		DisplayName:  displayName,
		AvatarURL:    avatarURL,
		StorageUsed:  storageUsed,
		StorageTotal: storageTotal,
		IsDefault:    isFirst,
		TokenPath:    "tokens/" + tokenFileName,
	}

	m.profiles = append(m.profiles, newProfile)
	m.services[accountID] = srv
	_ = m.saveProfilesLocked()

	m.log("INFO", fmt.Sprintf("Yeni Google Drive hesabı başarıyla eklendi: %s (%s)", email, displayName))
	return &newProfile, nil
}

// GetServiceForAccount returns an authenticated *drive.Service for the given accountID
func (m *AccountManager) GetServiceForAccount(ctx context.Context, accountID string) (*drive.Service, *GDriveAccountProfile, error) {
	m.mu.RLock()
	if srv, ok := m.services[accountID]; ok && srv != nil {
		var prof *GDriveAccountProfile
		for _, p := range m.profiles {
			if p.ID == accountID {
				cp := p
				prof = &cp
				break
			}
		}
		m.mu.RUnlock()
		return srv, prof, nil
	}
	m.mu.RUnlock()

	// Locate profile
	m.mu.RLock()
	var targetProfile *GDriveAccountProfile
	if accountID == "" || accountID == "default" {
		for _, p := range m.profiles {
			if p.IsDefault {
				cp := p
				targetProfile = &cp
				break
			}
		}
		if targetProfile == nil && len(m.profiles) > 0 {
			cp := m.profiles[0]
			targetProfile = &cp
		}
	} else {
		for _, p := range m.profiles {
			if p.ID == accountID {
				cp := p
				targetProfile = &cp
				break
			}
		}
	}
	m.mu.RUnlock()

	if targetProfile == nil {
		return nil, nil, fmt.Errorf("hesap bulunamadı: %s", accountID)
	}

	srv, err := GetDriveServiceWithTokenFile(ctx, targetProfile.TokenPath, m.logger)
	if err != nil {
		return nil, nil, err
	}

	m.mu.Lock()
	m.services[targetProfile.ID] = srv
	m.mu.Unlock()

	return srv, targetProfile, nil
}

// RefreshQuota updates storage usage for an account
func (m *AccountManager) RefreshQuota(ctx context.Context, accountID string) (*GDriveAccountProfile, error) {
	srv, prof, err := m.GetServiceForAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}

	about, err := srv.About.Get().Fields("storageQuota(limit, usage)").Do()
	if err != nil {
		return prof, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.profiles {
		if m.profiles[i].ID == prof.ID {
			if about.StorageQuota != nil {
				m.profiles[i].StorageUsed = about.StorageQuota.Usage
				m.profiles[i].StorageTotal = about.StorageQuota.Limit
			}
			_ = m.saveProfilesLocked()
			cp := m.profiles[i]
			return &cp, nil
		}
	}
	return prof, nil
}
