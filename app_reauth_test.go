package main

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"gdrive_mirror_wails/pkg/gdrive"

	"google.golang.org/api/drive/v3"
	gmailapi "google.golang.org/api/gmail/v1"
)

// 2nd round, item 2: re-authorizing the DEFAULT account via "Hesap Ekle"
// (same e-mail -> AccountManager keeps the profile, swaps the token) must make
// the App and its engines use the new token's services immediately, without a
// restart (Gmail permission recovery flow).
func TestAddNewGDriveAccount_ReauthorizedDefault_SwitchesServices(t *testing.T) {
	writeTestAccounts(t, `[{"id":"acc_a","email":"a@example.test","is_default":true,"token_path":"tokens/token_acc_a.json"}]`, "token_acc_a.json")
	app := isolateApp(t, NewApp())
	oldAPI, newAPI := newFakeDriveAPI(t), newFakeDriveAPI(t)

	var reauthorized atomic.Bool
	var newGmail atomic.Pointer[gmailapi.Service]
	app.driveServiceFactory = func(context.Context, string, func(string, string)) (*drive.Service, error) {
		return oldAPI.driveService(t), nil
	}
	app.gmailServiceFactory = func(_ context.Context, tokenFile string, _ func(string, string)) (*gmailapi.Service, error) {
		if strings.Contains(tokenFile, "reauth") {
			g := newAPI.gmailService(t)
			newGmail.Store(g)
			return g, nil
		}
		return oldAPI.gmailService(t), nil
	}
	app.accountServiceFactory = func(_ context.Context, id string) (*drive.Service, *gdrive.GDriveAccountProfile, error) {
		if reauthorized.Load() {
			return newAPI.driveService(t), &gdrive.GDriveAccountProfile{ID: id}, nil
		}
		return oldAPI.driveService(t), &gdrive.GDriveAccountProfile{ID: id}, nil
	}
	app.addAccountFunc = func(context.Context) (*gdrive.GDriveAccountProfile, error) {
		reauthorized.Store(true)
		// What AccountManager.AddNewAccount returns for an existing e-mail.
		return &gdrive.GDriveAccountProfile{ID: "acc_a", Email: "a@example.test", IsDefault: true, TokenPath: "tokens/token_acc_reauth.json"}, nil
	}

	if !app.EnsureAuthenticated() {
		t.Fatalf("EnsureAuthenticated failed")
	}
	oldEngine := app.getSyncEngine()
	if _, err := app.AddNewGDriveAccount(); err != nil {
		t.Fatalf("AddNewGDriveAccount: %v", err)
	}

	if g := app.getGmailService(); g == nil || g != newGmail.Load() {
		t.Errorf("Gmail service still uses the old token after re-authorization")
	}
	beforeOld, beforeNew := oldAPI.hits.Load(), newAPI.hits.Load()
	if _, err := app.GetSubfolders("root"); err != nil {
		t.Fatalf("GetSubfolders: %v", err)
	}
	if oldAPI.hits.Load() != beforeOld || newAPI.hits.Load() == beforeNew {
		t.Errorf("Drive service still uses the old token (old hits +%d, new hits +%d)", oldAPI.hits.Load()-beforeOld, newAPI.hits.Load()-beforeNew)
	}
	if app.getSyncEngine() != oldEngine {
		t.Errorf("existing engine was replaced instead of updated")
	}
	beforeNew = newAPI.hits.Load()
	if res := app.SyncCompareDownload(t.TempDir(), "root", []gdrive.CompareItem{{RelativePath: "x", FileName: "x", DriveID: "x", DriveSize: 1}}); res != "OK" {
		t.Fatalf("SyncCompareDownload: %s", res)
	}
	waitUntil(t, "download", func() bool { return !oldEngine.IsRunning() })
	if newAPI.hits.Load() == beforeNew {
		t.Errorf("download engine still uses the old token's service")
	}
}

// Adding a different, non-default account must not touch the default services.
func TestAddNewGDriveAccount_NonDefault_KeepsDefaultServices(t *testing.T) {
	writeTestAccounts(t, `[{"id":"acc_a","email":"a@example.test","is_default":true,"token_path":"tokens/token_acc_a.json"}]`, "token_acc_a.json")
	app := isolateApp(t, NewApp())
	api, other := newFakeDriveAPI(t), newFakeDriveAPI(t)
	app.driveServiceFactory = func(context.Context, string, func(string, string)) (*drive.Service, error) {
		return api.driveService(t), nil
	}
	app.gmailServiceFactory = func(context.Context, string, func(string, string)) (*gmailapi.Service, error) {
		return api.gmailService(t), nil
	}
	app.accountServiceFactory = func(_ context.Context, id string) (*drive.Service, *gdrive.GDriveAccountProfile, error) {
		return other.driveService(t), &gdrive.GDriveAccountProfile{ID: id}, nil
	}
	app.addAccountFunc = func(context.Context) (*gdrive.GDriveAccountProfile, error) {
		return &gdrive.GDriveAccountProfile{ID: "acc_new", Email: "new@example.test", TokenPath: "tokens/token_acc_new.json"}, nil
	}
	if !app.EnsureAuthenticated() {
		t.Fatalf("EnsureAuthenticated failed")
	}
	srv, gm := app.getDriveService(), app.getGmailService()
	if _, err := app.AddNewGDriveAccount(); err != nil {
		t.Fatalf("AddNewGDriveAccount: %v", err)
	}
	if app.getDriveService() != srv || app.getGmailService() != gm {
		t.Errorf("adding a non-default account replaced the default services")
	}
}
