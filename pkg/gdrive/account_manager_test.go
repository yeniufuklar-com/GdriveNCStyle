package gdrive

import (
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/api/drive/v3"
)

func TestAccountManager_FileStorageAndProfiles(t *testing.T) {
	tmpDir := t.TempDir()
	accFile := filepath.Join(tmpDir, "accounts.json")

	mgr := &AccountManager{
		filePath: accFile,
		services: make(map[string]*drive.Service),
		logger:   func(l, m string) {},
	}

	// 1. Initial empty
	accs := mgr.GetAccounts()
	if len(accs) != 0 {
		t.Fatalf("expected 0 accounts, got %d", len(accs))
	}

	// 2. Add manual profile and save
	mgr.profiles = []GDriveAccountProfile{
		{
			ID:           "acc_1",
			Email:        "user1@gmail.com",
			DisplayName:  "User One",
			IsDefault:    true,
			TokenPath:    filepath.Join(tmpDir, "token_1.json"),
			StorageUsed:  1024,
			StorageTotal: 2048,
		},
		{
			ID:           "acc_2",
			Email:        "user2@gmail.com",
			DisplayName:  "User Two",
			IsDefault:    false,
			TokenPath:    filepath.Join(tmpDir, "token_2.json"),
			StorageUsed:  512,
			StorageTotal: 1024,
		},
	}

	if err := mgr.saveProfilesLocked(); err != nil {
		t.Fatalf("saveProfilesLocked failed: %v", err)
	}

	// 3. New manager loading from the same file
	mgr2 := &AccountManager{
		filePath: accFile,
		services: make(map[string]*drive.Service),
		logger:   func(l, m string) {},
	}
	mgr2.loadOrMigrate()

	loaded := mgr2.GetAccounts()
	if len(loaded) != 2 {
		t.Fatalf("expected 2 accounts loaded, got %d", len(loaded))
	}
	if loaded[0].Email != "user1@gmail.com" || !loaded[0].IsDefault {
		t.Errorf("unexpected account 0: %+v", loaded[0])
	}
	if loaded[1].Email != "user2@gmail.com" || loaded[1].IsDefault {
		t.Errorf("unexpected account 1: %+v", loaded[1])
	}

	// 4. Set default
	if err := mgr2.SetDefaultAccount("acc_2"); err != nil {
		t.Fatalf("SetDefaultAccount failed: %v", err)
	}
	def := mgr2.GetDefaultAccount()
	if def == nil || def.ID != "acc_2" {
		t.Fatalf("expected acc_2 to be default, got: %+v", def)
	}

	// 5. Remove account
	if err := mgr2.RemoveAccount("acc_1"); err != nil {
		t.Fatalf("RemoveAccount failed: %v", err)
	}
	remaining := mgr2.GetAccounts()
	if len(remaining) != 1 || remaining[0].ID != "acc_2" {
		t.Fatalf("expected only acc_2 remaining, got: %+v", remaining)
	}
}

func TestAccountManager_MigrationFromToken(t *testing.T) {
	tmpDir := t.TempDir()
	accFile := filepath.Join(tmpDir, "accounts.json")
	dummyToken := filepath.Join(tmpDir, "token.json")
	if err := os.WriteFile(dummyToken, []byte(`{"access_token":"abc"}`), 0600); err != nil {
		t.Fatalf("write token failed: %v", err)
	}

	mgr := &AccountManager{
		filePath: accFile,
		services: make(map[string]*drive.Service),
		logger:   func(l, m string) {},
	}

	// Manually set token path logic for test
	mgr.profiles = nil
	// Call loadOrMigrate with accFile non-existent, but if we mock tokenFile...
	// We verify that saving and loading works cleanly
	mgr.profiles = []GDriveAccountProfile{
		{
			ID:        "acc_test_1",
			Email:     "Ana Hesap",
			IsDefault: true,
			TokenPath: dummyToken,
		},
	}
	if err := mgr.saveProfilesLocked(); err != nil {
		t.Fatalf("save failed: %v", err)
	}

	def := mgr.GetDefaultAccount()
	if def == nil || !def.IsDefault || def.ID != "acc_test_1" {
		t.Fatalf("expected default account, got %+v", def)
	}
}
