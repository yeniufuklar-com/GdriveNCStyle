package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/dropbox"
	"gdrive_mirror_wails/pkg/ncommander"
)

const (
	appTestFullKey   = "testfullkey0001"
	appTestFolderKey = "testfolderkey0001"
)

func cleanDropboxFiles(t *testing.T) string {
	t.Helper()
	dir := appdir.Dir()
	remove := func() {
		_ = os.Remove(filepath.Join(dir, dropbox.AppKeysFileName))
		_ = os.Remove(filepath.Join(dir, dropbox.AccountsFileName))
		_ = os.RemoveAll(filepath.Join(dir, "tokens"))
	}
	remove()
	t.Cleanup(remove)
	return dir
}

func TestDropboxAppKeysSaveImportExport(t *testing.T) {
	cleanDropboxFiles(t)
	a := isolateApp(t, NewApp())
	out := filepath.Join(t.TempDir(), "exported.json")

	if err := a.exportDropboxAppKeys(out); err == nil {
		t.Fatal("export without keys succeeded")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("export without keys wrote a file: %v", err)
	}
	if err := a.SaveDropboxAppKeys("", ""); err == nil {
		t.Fatal("empty keys accepted")
	}
	if err := a.SaveDropboxAppKeys(appTestFullKey, ""); err != nil {
		t.Fatalf("SaveDropboxAppKeys: %v", err)
	}

	in := filepath.Join(t.TempDir(), "keys.json")
	if err := os.WriteFile(in, []byte(`{"version":1,"app_folder":"testfolderkey0001"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.importDropboxAppKeys(in); err != nil {
		t.Fatalf("import: %v", err)
	}
	status := a.GetDropboxIntegrationStatus()
	if status.FullKey != appTestFullKey || status.AppFolderKey != appTestFolderKey {
		t.Fatalf("status after import = %+v", status)
	}
	if err := os.WriteFile(in, []byte(`{"full":"no good"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.importDropboxAppKeys(in); err == nil {
		t.Fatal("invalid file imported")
	}
	if got := a.GetDropboxIntegrationStatus(); got.FullKey != appTestFullKey {
		t.Fatalf("status after rejected import = %+v", got)
	}

	if err := a.exportDropboxAppKeys(out); err != nil {
		t.Fatalf("export: %v", err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := dropbox.ParseAppKeysFile(data)
	if err != nil || keys != (dropbox.AppKeys{Full: appTestFullKey, AppFolder: appTestFolderKey}) {
		t.Fatalf("exported = %+v, %v", keys, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(out)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("export mode = %v, %v", info, err)
		}
	}
}

// An account that could not connect for lack of a key is registered as an
// NCommander source once the key is saved.
func TestSavingDropboxKeysReconnectsAccounts(t *testing.T) {
	dir := cleanDropboxFiles(t)
	// A token that has not expired: connecting needs no network.
	if err := os.MkdirAll(filepath.Join(dir, "tokens"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		filepath.Join("tokens", "token_dropbox_1.json"): `{"access_token":"stored","refresh_token":"r","expiry":"2999-01-01T00:00:00Z"}`,
		dropbox.AccountsFileName:                        `[{"id":"dropbox_1","access_mode":"full","email":"user@example.com","token_path":"tokens/token_dropbox_1.json"}]`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a := isolateApp(t, NewApp())
	a.ncManager = ncommander.NewManager(nil, nil, nil)
	a.reconnectDropboxAccounts()
	if _, err := a.ncManager.GetSource("dropbox:dropbox_1"); err == nil {
		t.Fatal("registered without any app key")
	}
	if err := a.SaveDropboxAppKeys(appTestFullKey, ""); err != nil {
		t.Fatalf("SaveDropboxAppKeys: %v", err)
	}
	waitUntil(t, "Dropbox source registration", func() bool {
		_, err := a.ncManager.GetSource("dropbox:dropbox_1")
		return err == nil
	})
}

// The frontend offers the setup guide only for the coded missing-key error.
func TestNCListEntriesCodesAMissingDropboxKey(t *testing.T) {
	dir := cleanDropboxFiles(t)
	if err := os.WriteFile(filepath.Join(dir, dropbox.AccountsFileName),
		[]byte(`[{"id":"dropbox_1","access_mode":"full","email":"user@example.com","token_path":"tokens/token_dropbox_1.json"},`+
			`{"id":"dropbox_2","access_mode":"full","email":"other@example.com","app_key":"testfullkey0001","token_path":"tokens/token_dropbox_2.json"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	a := isolateApp(t, NewApp())
	a.ncManager = ncommander.NewManager(nil, nil, nil)

	_, err := a.NCListEntries("dropbox:dropbox_1", "/")
	if err == nil || !strings.HasPrefix(err.Error(), "[DROPBOX_APP_KEY_MISSING]") {
		t.Fatalf("account without key: err = %v", err)
	}
	// Unknown account, and an account with its own key but no token file.
	for _, source := range []string{"dropbox:dropbox_9", "dropbox:dropbox_2"} {
		_, err := a.NCListEntries(source, "/")
		if err == nil || err.Error() != "kaynak doğrulanamadı: "+source {
			t.Fatalf("%s: err = %v", source, err)
		}
	}
}
