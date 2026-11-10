package gdrive

import (
	"context"
	"path/filepath"
	"testing"

	"google.golang.org/api/drive/v3"
)

// After invalid_grant the cached service of the account must be dropped, so
// GetServiceForAccount rebuilds it from the (new) token instead of returning
// the dead one. isolateHooks keeps credentials/tokens in a temp dir, so the
// rebuild fails safely (no credentials.json) instead of starting OAuth.
func TestAccountManager_InvalidateService(t *testing.T) {
	exeDir, browser, web := isolateHooks(t)
	stale, other := &drive.Service{BasePath: "stale"}, &drive.Service{BasePath: "other"}
	m := &AccountManager{
		filePath: filepath.Join(exeDir, AccountsFileName),
		profiles: []GDriveAccountProfile{
			{ID: "acc_1", IsDefault: true, TokenPath: "tokens/token_acc_1.json"},
			{ID: "acc_2", TokenPath: "tokens/token_acc_2.json"},
		},
		services: map[string]*drive.Service{"acc_1": stale, "acc_2": other},
	}

	m.InvalidateService("acc_1")
	m.InvalidateService("unknown") // no-op

	if srv, _, err := m.GetServiceForAccount(context.Background(), "acc_1"); err == nil || srv == stale {
		t.Errorf("stale cached service returned after InvalidateService (srv=%v, err=%v)", srv, err)
	}
	if srv, _, err := m.GetServiceForAccount(context.Background(), "acc_2"); err != nil || srv != other {
		t.Errorf("other account's cached service must be kept (srv=%v, err=%v)", srv, err)
	}
	if *browser != 0 || *web != 0 {
		t.Errorf("test must not start an OAuth flow (browser=%d web=%d)", *browser, *web)
	}
}
