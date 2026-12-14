package gdrive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/fsutil"
	"gdrive_mirror_wails/pkg/i18n"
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

// GetAccountsFilePath returns accounts.json in the application data
// directory. In the exe-dir layout, existing copies in the working directory
// and in ./build/bin (developer runs) are still honoured when the data
// directory has none; in the user-config layout only the data dir is used.
func GetAccountsFilePath() string {
	p := filepath.Join(dataDir(), AccountsFileName)
	if _, err := os.Stat(p); err == nil || !legacyLookups() {
		return p
	}
	if _, err := os.Stat(AccountsFileName); err == nil {
		return AccountsFileName
	}
	binP := filepath.Join("build", "bin", AccountsFileName)
	if _, err := os.Stat(binP); err == nil {
		return binP
	}
	return p
}

// GetTokensDirPath returns tokens/ in the application data directory (or, in
// the exe-dir layout, an existing ./build/bin/tokens for developer runs),
// creating it 0700.
func GetTokensDirPath() string {
	tokensDir := filepath.Join(dataDir(), "tokens")
	if _, err := os.Stat(tokensDir); err == nil || !legacyLookups() {
		_ = os.MkdirAll(tokensDir, 0700)
		return tokensDir
	}
	devTokensDir := filepath.Join("build", "bin", "tokens")
	if _, err := os.Stat(devTokensDir); err == nil {
		return devTokensDir
	}
	_ = os.MkdirAll(tokensDir, 0700)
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

	baseDir := dataDir()
	legacyRootToken := filepath.Join(baseDir, "token.json")
	// ./token.json in the working directory is only adopted in the exe-dir
	// layout; in the user-config layout the working directory is usually
	// $HOME and its files must never be moved.
	if _, err := os.Stat(legacyRootToken); os.IsNotExist(err) && legacyLookups() {
		if _, err2 := os.Stat("token.json"); err2 == nil {
			legacyRootToken = "token.json"
		}
	}

	// 1. Load profiles from accounts.json
	data, err := os.ReadFile(m.filePath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		// accounts.json exists (or may exist) but cannot be read (permission,
		// I/O...). Falling through to the migration could overwrite it, so
		// start empty and skip the legacy migration for this session.
		m.profiles = nil
		m.log("ERROR", i18n.Tf("log_account_manager_001", "accounts.json okunamadı (%v). Hesap listesi boş başlatıldı; dosyaya dokunulmadı, eski token migrasyonu bu oturumda atlandı.", err))
		return
	}
	if err == nil && len(data) > 0 {
		var profs []GDriveAccountProfile
		if jsonErr := json.Unmarshal(data, &profs); jsonErr != nil {
			// accounts.json exists but is unreadable JSON: never fall through to
			// the legacy migration (it would move/delete tokens and overwrite
			// the file). Keep a backup for manual recovery and start empty.
			m.handleCorruptAccountsFileLocked(data, jsonErr)
			return
		}
		if len(profs) > 0 {
			needsSave := false
			hasDefault := false
			for i := range profs {
				cleanPath := strings.ReplaceAll(profs[i].TokenPath, "\\", "/")
				baseName := path.Base(cleanPath)

				if profs[i].ID == "default" || baseName == "token_default.json" || baseName == "token.json" {
					newID := profs[i].ID
					if newID == "default" {
						newID = fmt.Sprintf("acc_%d", time.Now().UnixMilli())
					}
					newTokenFile := fmt.Sprintf("token_%s.json", newID)
					newTokenPath := filepath.Join(tokensDir, newTokenFile)

					var source string
					resolvedOld := ResolveTokenPath(profs[i].TokenPath)
					if _, err := os.Stat(resolvedOld); err == nil {
						source = resolvedOld
					} else if _, err := os.Stat(legacyDefaultToken); err == nil {
						source = legacyDefaultToken
					} else if _, err := os.Stat(legacyRootToken); err == nil {
						source = legacyRootToken
					}

					if source != "" {
						if err := os.Rename(source, newTokenPath); err != nil {
							// Leave the token and this profile exactly as they are
							// (still pointing at the old, valid location).
							m.log("ERROR", i18n.Tf("log_account_manager_002", "Eski token %s, %s olarak taşınamadı (%v); dosyaya ve profile dokunulmadı.", source, newTokenFile, err))
							if profs[i].IsDefault {
								hasDefault = true
							}
							continue
						}
					}

					profs[i].ID = newID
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

			// Legacy token files are only ever moved (never deleted) above; any
			// legacy file that no profile was migrated from is left untouched.
			m.profiles = profs
			if needsSave {
				_ = m.saveProfilesLocked()
			}
			m.log("INFO", i18n.Tf("log_account_manager_003", "Google Drive hesapları yüklendi: %d hesap kayıtlı.", len(profs)))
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
		if err := os.Rename(sourceLegacyToken, newTokenPath); err != nil {
			m.log("ERROR", i18n.Tf("log_account_manager_004", "Eski token %s, %s olarak taşınamadı (%v); dosyaya dokunulmadı, hesap profili oluşturulmadı.", sourceLegacyToken, newTokenFile, err))
			return
		}

		m.log("INFO", i18n.Tf("log_account_manager_005", "Eski token %s olarak tokens/ altına alındı, ana hesap profili oluşturuluyor...", newTokenFile))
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
					m.applyMigratedAbout(accID, about)
				}
			}
		}(newID, defaultProfile.TokenPath)
	}
}

// applyMigratedAbout copies account details fetched in the background after a
// legacy token migration into the matching profile and persists them.
func (m *AccountManager) applyMigratedAbout(accID string, about *drive.About) {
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
	if about.User != nil {
		m.log("INFO", i18n.Tf("log_account_manager_006", "Mevcut Google Drive hesabı güncellendi: %s (%s)", about.User.EmailAddress, about.User.DisplayName))
	} else {
		m.log("INFO", i18n.Tf("log_account_manager_007", "Mevcut Google Drive hesabı güncellendi (kullanıcı bilgisi alınamadı): %s", accID))
	}
}

// handleCorruptAccountsFileLocked moves a corrupt accounts.json aside as
// "accounts.json.corrupt-<YYYYMMDD-HHMMSS>" in the same directory, logs an
// ERROR and leaves the profile list empty. Legacy token migration is skipped
// for this session. Caller must hold m.mu.
func (m *AccountManager) handleCorruptAccountsFileLocked(data []byte, parseErr error) {
	m.profiles = nil
	backup := fmt.Sprintf("%s.corrupt-%s", m.filePath, time.Now().Format("20060102-150405"))
	if _, err := os.Stat(backup); err == nil {
		for i := 1; i < 1000; i++ {
			candidate := fmt.Sprintf("%s-%d", backup, i)
			if _, err := os.Stat(candidate); err != nil {
				backup = candidate
				break
			}
		}
	}

	if err := os.Rename(m.filePath, backup); err != nil {
		if cErr := fsutil.WriteFileAtomic(backup, data, 0600); cErr != nil {
			m.log("ERROR", i18n.Tf("log_account_manager_008", "accounts.json bozuk (%v) ve yedeklenemedi (taşıma: %v, kopya: %v). Hesap listesi boş başlatıldı; eski token migrasyonu bu oturumda atlandı.", parseErr, err, cErr))
			return
		}
	}
	m.log("ERROR", i18n.Tf("log_account_manager_009", "accounts.json bozuk (%v). Dosya %s olarak yedeklendi; hesap listesi boş başlatıldı, eski token migrasyonu bu oturumda atlandı.", parseErr, filepath.Base(backup)))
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
	return fsutil.WriteFileAtomic(m.filePath, data, 0600)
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

	m.log("INFO", i18n.Tf("log_account_manager_010", "Google Drive hesabı kaldırıldı: ID=%s", id))
	return m.saveProfilesLocked()
}

// AddNewAccount performs browser-based OAuth authorization, creates new profile, and returns it
func (m *AccountManager) AddNewAccount(ctx context.Context) (*GDriveAccountProfile, error) {
	accountID := fmt.Sprintf("acc_%d", time.Now().UnixNano()/int64(time.Millisecond))
	tokenFileName := fmt.Sprintf("token_%s.json", accountID)
	tokensDir := GetTokensDirPath()
	destTokenPath := filepath.Join(tokensDir, tokenFileName)

	m.log("INFO", i18n.Tf("log_account_manager_011", "Yeni Google Drive hesabı için yetkilendirme başlatılıyor (ID: %s)...", accountID))

	srv, err := AuthorizeNewAccount(ctx, destTokenPath, m.logger)
	if err != nil {
		return nil, fmt.Errorf("hesap yetkilendirilemedi: %w", err)
	}

	about, err := srv.About.Get().Fields("user(displayName, emailAddress, photoLink), storageQuota(limit, usage)").Do()
	if err != nil {
		m.log("WARNING", i18n.Tf("log_account_manager_012", "Hesap profil detayları alınamadı: %v", err))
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
			if th := ThrottleForService(srv); th != nil {
				th.SetAccountID(p.ID)
			}
			_ = m.saveProfilesLocked()
			m.log("INFO", i18n.Tf("log_account_manager_013", "Mevcut Google hesabı yetkisi yenilendi: %s", email))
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
	if th := ThrottleForService(srv); th != nil {
		th.SetAccountID(accountID)
	}
	_ = m.saveProfilesLocked()

	m.log("INFO", i18n.Tf("log_account_manager_014", "Yeni Google Drive hesabı başarıyla eklendi: %s (%s)", email, displayName))
	return &newProfile, nil
}

// InvalidateService drops the cached Drive service of an account (e.g. after
// its token was rejected with invalid_grant), so the next GetServiceForAccount
// builds a fresh one from the token file. Unknown IDs are ignored.
func (m *AccountManager) InvalidateService(accountID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.services, accountID)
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
	// WP2: label the account's shared throttle with the profile ID.
	if th := ThrottleForService(srv); th != nil {
		th.SetAccountID(targetProfile.ID)
	}

	m.mu.Lock()
	m.services[targetProfile.ID] = srv
	m.mu.Unlock()

	return srv, targetProfile, nil
}

// ThrottleForAccount returns the shared rate-limit state (WP2) of an account:
// the same AccountThrottle every service built from the account's token file
// uses (default service, account list service, NCommander source, engines).
// It is labelled with the profile ID. "" / "default" mean the default
// account; unknown IDs give nil. WP3 (adaptive concurrency) and WP10
// (statistics) subscribe to / read it.
func (m *AccountManager) ThrottleForAccount(accountID string) *AccountThrottle {
	m.mu.RLock()
	var prof *GDriveAccountProfile
	for i := range m.profiles {
		p := m.profiles[i]
		if p.ID == accountID || ((accountID == "" || accountID == "default") && p.IsDefault) {
			prof = &p
			break
		}
	}
	m.mu.RUnlock()
	if prof == nil || strings.TrimSpace(prof.TokenPath) == "" {
		return nil
	}
	th := ThrottleForTokenFile(ResolveTokenPath(prof.TokenPath))
	if th != nil {
		th.SetAccountID(prof.ID)
	}
	return th
}

// RefreshQuota updates storage usage for an account
func (m *AccountManager) RefreshQuota(ctx context.Context, accountID string) (*GDriveAccountProfile, error) {
	srv, prof, err := m.GetServiceForAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if prof == nil {
		return nil, fmt.Errorf("hesap profili bulunamadı: %s", accountID)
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
