package gdrive

import (
	"context"
	"fmt"
	"os"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// RelayOAuthCredentials carries OAuth client metadata and a fresh token
// exclusively for in-memory handoff to a trusted cloud relay over pinned TLS.
// Callers must never log these values or persist them on the relay disk.
type RelayOAuthCredentials struct {
	ClientID     string
	ClientSecret string
	Token        *oauth2.Token
}

// ExportOAuthCredentialsForRelay returns the OAuth client credentials and a
// valid token for accountID (or the default account when accountID is "" or
// "default"). If the stored token is expired or expiring within 5 minutes, it
// is refreshed via Google's token endpoint and saved back atomically.
func (m *AccountManager) ExportOAuthCredentialsForRelay(ctx context.Context, accountID string) (*RelayOAuthCredentials, error) {
	if ctx == nil {
		ctx = context.Background()
	}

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
		return nil, fmt.Errorf("hesap bulunamadı: %s", accountID)
	}

	credFile := GetCredentialsFilePath()
	credBytes, err := os.ReadFile(credFile)
	if err != nil {
		return nil, fmt.Errorf("credentials.json okunamadı: %w", err)
	}

	oauthCfg, err := google.ConfigFromJSON(credBytes, OAuthScopes...)
	if err != nil {
		return nil, fmt.Errorf("OAuth yapılandırması çözümlenemedi: %w", err)
	}

	tokenPath := ResolveTokenPath(targetProfile.TokenPath)
	tok, err := tokenFromFile(tokenPath)
	if err != nil {
		return nil, fmt.Errorf("hesap token dosyası okunamadı: %w", err)
	}

	freshTok := tok
	needsRefresh := tok.AccessToken == "" || (!tok.Expiry.IsZero() && time.Until(tok.Expiry) < 5*time.Minute)
	if needsRefresh && tok.RefreshToken != "" {
		// Copy with expired state so oauth2.TokenSource forces a refresh inside
		// our 5-minute safety margin (oauth2's own expiryDelta is only 10 seconds).
		expiredCopy := *tok
		expiredCopy.AccessToken = ""
		expiredCopy.Expiry = time.Time{}
		refreshed, rErr := oauthCfg.TokenSource(ctx, &expiredCopy).Token()
		if rErr != nil {
			return nil, fmt.Errorf("OAuth token yenilenemedi: %w", rErr)
		}
		if refreshed != nil {
			freshTok = refreshed
			if refreshed.AccessToken != tok.AccessToken {
				_ = saveToken(tokenPath, refreshed)
			}
		}
	}

	return &RelayOAuthCredentials{
		ClientID:     oauthCfg.ClientID,
		ClientSecret: oauthCfg.ClientSecret,
		Token:        freshTok,
	}, nil
}
