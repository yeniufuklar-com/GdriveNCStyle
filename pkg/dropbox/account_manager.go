package dropbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/fsutil"
	"golang.org/x/oauth2"
)

const (
	AccountsFileName = "dropbox_accounts.json"
	tokenFilePrefix  = "token_dropbox_"
)

// dataDir is the application data directory; tests replace it with a temp dir.
var dataDir = appdir.Dir

// AccountProfile is a persisted Dropbox account (no secrets; tokens are in TokenPath).
type AccountProfile struct {
	ID           string     `json:"id"`
	AccessMode   AccessMode `json:"access_mode"`
	Email        string     `json:"email"`
	DisplayName  string     `json:"display_name"`
	AccountType  string     `json:"account_type,omitempty"`
	AvatarURL    string     `json:"avatar_url,omitempty"`
	StorageUsed  int64      `json:"storage_used"`
	StorageTotal int64      `json:"storage_total"`
	TokenPath    string     `json:"token_path"`
	// AppKey is the app key the refresh token was issued for. Empty for
	// accounts connected before it was stored, until their first refresh.
	AppKey string `json:"app_key,omitempty"`
}

// AccountManager coordinates Dropbox OAuth profiles and their token files.
type AccountManager struct {
	mu        sync.Mutex
	filePath  string
	profiles  []AccountProfile
	logger    func(string, string)
	authorize func(ctx context.Context, mode AccessMode, appKey string) (*oauth2.Token, error)
	newClient func(ctx context.Context, appKey, tokenFile string, onRefresh func()) (*Client, error)
}

// NewAccountManager creates a manager backed by dropbox_accounts.json.
func NewAccountManager(logger func(string, string)) *AccountManager {
	m := &AccountManager{
		filePath: filepath.Join(dataDir(), AccountsFileName),
		logger:   logger,
	}
	m.authorize = func(ctx context.Context, mode AccessMode, appKey string) (*oauth2.Token, error) {
		return AuthorizeNewAccount(ctx, mode, appKey, logger)
	}
	m.newClient = func(_ context.Context, appKey, tokenFile string, onRefresh func()) (*Client, error) {
		return newTokenClient(appKey, tokenFile, logger, onRefresh)
	}
	m.loadProfiles()
	return m
}

func (m *AccountManager) log(level, msg string) {
	if m.logger != nil {
		m.logger(level, msg)
	}
}

func (m *AccountManager) loadProfiles() {
	data, err := os.ReadFile(m.filePath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			m.profiles = nil
			m.log("ERROR", fmt.Sprintf("Dropbox hesapları okunamadı (%v); hesap listesi boş başlatıldı.", err))
		}
		return
	}
	var profiles []AccountProfile
	if err := json.Unmarshal(data, &profiles); err != nil {
		backup := fmt.Sprintf("%s.corrupt-%s", m.filePath, time.Now().Format("20060102-150405"))
		if renameErr := os.Rename(m.filePath, backup); renameErr != nil {
			_ = fsutil.WriteFileAtomic(backup, data, 0o600)
		}
		m.profiles = nil
		m.log("ERROR", fmt.Sprintf("dropbox_accounts.json bozuk (%v); %s olarak yedeklendi.", err, filepath.Base(backup)))
		return
	}
	cleaned := make([]AccountProfile, 0, len(profiles))
	for _, profile := range profiles {
		if strings.TrimSpace(profile.ID) == "" {
			continue
		}
		mode, modeErr := ParseAccessMode(string(profile.AccessMode))
		if modeErr != nil {
			m.log("WARNING", fmt.Sprintf("Dropbox hesabı atlandı (%s): geçersiz erişim modu %q", profile.ID, profile.AccessMode))
			continue
		}
		profile.AccessMode = mode
		cleaned = append(cleaned, profile)
	}
	m.profiles = cleaned
}

func (m *AccountManager) saveProfilesLocked() error {
	data, err := json.MarshalIndent(m.profiles, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(m.filePath)
	if dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o755)
	}
	return fsutil.WriteFileAtomic(m.filePath, data, 0o600)
}

// GetAccounts returns a copy of all persisted Dropbox accounts.
func (m *AccountManager) GetAccounts() []AccountProfile {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AccountProfile, len(m.profiles))
	copy(out, m.profiles)
	return out
}

// GetAccount returns one account by ID.
func (m *AccountManager) GetAccount(accountID string) (*AccountProfile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.profiles {
		if strings.EqualFold(m.profiles[i].ID, strings.TrimSpace(accountID)) {
			cp := m.profiles[i]
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("Dropbox hesabı bulunamadı: %s", accountID)
}

func (m *AccountManager) tokensDir() string {
	return filepath.Join(dataDir(), "tokens")
}

func (m *AccountManager) tokenFilePathForID(id string) string {
	return filepath.Join(m.tokensDir(), "token_"+id+".json")
}

func (m *AccountManager) resolveTokenFile(tokenPath string) string {
	clean := strings.TrimSpace(filepath.FromSlash(tokenPath))
	if clean == "" {
		return ""
	}
	if filepath.IsAbs(clean) {
		return filepath.Clean(clean)
	}
	return filepath.Join(dataDir(), clean)
}

func safeRemoveTokenFile(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return
	}
	base := filepath.Base(abs)
	if !strings.HasPrefix(base, tokenFilePrefix) || !strings.HasSuffix(base, ".json") {
		return
	}
	tokensDir, err := filepath.Abs(filepath.Join(dataDir(), "tokens"))
	if err != nil || filepath.Dir(abs) != tokensDir {
		return
	}
	_ = os.Remove(abs)
}

// AddNewAccount runs the browser OAuth flow for mode, stores the token and
// returns the new (or refreshed) profile.
func (m *AccountManager) AddNewAccount(ctx context.Context, mode AccessMode) (*AccountProfile, error) {
	// One key for the whole sign-in, even if the saved key changes meanwhile.
	appKey, err := AppKeyForMode(mode)
	if err != nil {
		return nil, err
	}
	id := fmt.Sprintf("dropbox_%d", fsutil.UniqueNano())
	tokenAbs := m.tokenFilePathForID(id)
	if err := os.MkdirAll(filepath.Dir(tokenAbs), 0o700); err != nil {
		return nil, fmt.Errorf("Dropbox token dizini oluşturulamadı: %w", err)
	}
	tok, err := m.authorize(ctx, mode, appKey)
	if err != nil {
		return nil, err
	}
	if err := SaveToken(tokenAbs, tok); err != nil {
		return nil, fmt.Errorf("Dropbox token kaydedilemedi: %w", err)
	}
	client, err := m.newClient(ctx, appKey, tokenAbs, nil)
	if err != nil {
		safeRemoveTokenFile(tokenAbs)
		return nil, err
	}
	info, err := client.CurrentAccount(ctx)
	if err != nil {
		safeRemoveTokenFile(tokenAbs)
		return nil, fmt.Errorf("Dropbox hesap bilgisi alınamadı: %w", err)
	}
	var used, total int64
	if space, spaceErr := client.SpaceUsage(ctx); spaceErr == nil && space != nil {
		used = space.Used
		total = space.Allocation.Allocated
	} else if spaceErr != nil {
		m.log("WARNING", fmt.Sprintf("Dropbox kota bilgisi alınamadı: %v", spaceErr))
	}
	email := strings.TrimSpace(info.Email)
	displayName := strings.TrimSpace(info.Name.DisplayName)
	if displayName == "" {
		displayName = email
	}
	if displayName == "" {
		displayName = "Dropbox Hesabı"
	}
	tokenRel := filepath.ToSlash(filepath.Join("tokens", filepath.Base(tokenAbs)))

	m.mu.Lock()
	snapshot := append([]AccountProfile(nil), m.profiles...)
	var duplicate *AccountProfile
	var oldTokenRel string
	for i := range m.profiles {
		p := &m.profiles[i]
		if p.AccessMode == mode && email != "" && strings.EqualFold(strings.TrimSpace(p.Email), email) {
			duplicate = p
			oldTokenRel = p.TokenPath
			break
		}
	}
	var profile AccountProfile
	if duplicate != nil {
		duplicate.Email = email
		duplicate.DisplayName = displayName
		duplicate.AccountType = info.AccountType.Tag
		duplicate.AvatarURL = info.ProfilePhotoURL
		duplicate.StorageUsed = used
		duplicate.StorageTotal = total
		duplicate.TokenPath = tokenRel
		duplicate.AppKey = appKey
		profile = *duplicate
	} else {
		profile = AccountProfile{
			ID:           id,
			AccessMode:   mode,
			Email:        email,
			DisplayName:  displayName,
			AccountType:  info.AccountType.Tag,
			AvatarURL:    info.ProfilePhotoURL,
			StorageUsed:  used,
			StorageTotal: total,
			TokenPath:    tokenRel,
			AppKey:       appKey,
		}
		m.profiles = append(m.profiles, profile)
	}
	saveErr := m.saveProfilesLocked()
	if saveErr != nil {
		m.profiles = snapshot
	}
	m.mu.Unlock()
	if saveErr != nil {
		safeRemoveTokenFile(tokenAbs)
		return nil, fmt.Errorf("Dropbox hesapları kaydedilemedi: %w", saveErr)
	}
	if oldTokenRel != "" && oldTokenRel != tokenRel {
		safeRemoveTokenFile(m.resolveTokenFile(oldTokenRel))
	}
	m.log("INFO", fmt.Sprintf("Dropbox hesabı eklendi/güncellendi: %s (%s)", profile.Email, profile.AccessMode))
	return &profile, nil
}

// RemoveAccount removes a profile and its token file.
func (m *AccountManager) RemoveAccount(accountID string) error {
	m.mu.Lock()
	idx := -1
	var tokenRel string
	for i := range m.profiles {
		if strings.EqualFold(m.profiles[i].ID, strings.TrimSpace(accountID)) {
			idx = i
			tokenRel = m.profiles[i].TokenPath
			break
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return fmt.Errorf("Dropbox hesabı bulunamadı: %s", accountID)
	}
	m.profiles = append(m.profiles[:idx], m.profiles[idx+1:]...)
	saveErr := m.saveProfilesLocked()
	m.mu.Unlock()
	if saveErr != nil {
		return saveErr
	}
	safeRemoveTokenFile(m.resolveTokenFile(tokenRel))
	m.log("INFO", fmt.Sprintf("Dropbox hesabı kaldırıldı: %s", accountID))
	return nil
}

// ClientForAccount returns an authenticated Dropbox API client for accountID.
func (m *AccountManager) ClientForAccount(ctx context.Context, accountID string) (*Client, error) {
	profile, err := m.GetAccount(accountID)
	if err != nil {
		return nil, err
	}
	tokenFile := m.resolveTokenFile(profile.TokenPath)
	if tokenFile == "" {
		return nil, fmt.Errorf("Dropbox hesabının token yolu boş: %s", profile.ID)
	}
	appKey := strings.TrimSpace(profile.AppKey)
	var onRefresh func()
	if appKey == "" {
		if appKey, err = AppKeyForMode(profile.AccessMode); err != nil {
			return nil, err
		}
		onRefresh = func() { m.pinAppKey(profile.ID, profile.TokenPath, appKey) }
	}
	return m.newClient(ctx, appKey, tokenFile, onRefresh)
}

// pinAppKey stores the app key that just refreshed an account's token. The
// token path guards against a sign-in that replaced the token meanwhile.
func (m *AccountManager) pinAppKey(accountID, tokenPath, appKey string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.profiles {
		p := &m.profiles[i]
		if p.ID != accountID || p.TokenPath != tokenPath || p.AppKey != "" {
			continue
		}
		p.AppKey = appKey
		if err := m.saveProfilesLocked(); err != nil {
			p.AppKey = ""
			m.log("WARNING", fmt.Sprintf("Dropbox hesabı güncellenemedi: %v", err))
		}
		return
	}
}

// RefreshQuota updates the account's used/allocated storage from Dropbox.
func (m *AccountManager) RefreshQuota(ctx context.Context, accountID string) (*AccountProfile, error) {
	profile, err := m.GetAccount(accountID)
	if err != nil {
		return nil, err
	}
	client, err := m.ClientForAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}
	space, err := client.SpaceUsage(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.profiles {
		if strings.EqualFold(m.profiles[i].ID, profile.ID) {
			m.profiles[i].StorageUsed = space.Used
			m.profiles[i].StorageTotal = space.Allocation.Allocated
			if err := m.saveProfilesLocked(); err != nil {
				return nil, err
			}
			cp := m.profiles[i]
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("Dropbox hesabı bulunamadı: %s", accountID)
}
