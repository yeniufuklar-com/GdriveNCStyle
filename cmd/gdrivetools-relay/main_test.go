package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gdrive_mirror_wails/pkg/relayserver"
)

func TestResolveRelayDataDirPrecedence(t *testing.T) {
	envDir := t.TempDir()
	envPath := filepath.Join(envDir, "relay.env")
	if err := os.WriteFile(envPath, []byte("# installed\nRELAY_DATA_DIR=/var/lib/example-relay\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := resolveRelayDataDir("/explicit/dir", "/env/dir", envPath); got != "/explicit/dir" {
		t.Fatalf("explicit flag must win, got %q", got)
	}
	if got := resolveRelayDataDir("", "/env/dir", envPath); got != "/env/dir" {
		t.Fatalf("environment must win over env file, got %q", got)
	}
	if got := resolveRelayDataDir("", "", envPath); got != "/var/lib/example-relay" {
		t.Fatalf("env file must be read, got %q", got)
	}
	if got := resolveRelayDataDir("", "", filepath.Join(envDir, "missing.env")); got != relayserver.DefaultDataDir {
		t.Fatalf("fallback must be portable default, got %q", got)
	}
}

func TestReadEnvFileValueSupportsExportAndQuotes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay.env")
	if err := os.WriteFile(path, []byte("export RELAY_DATA_DIR=\"/srv/relay data\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readEnvFileValue(path, "RELAY_DATA_DIR"); got != "/srv/relay data" {
		t.Fatalf("expected quoted export value, got %q", got)
	}
}

func TestChooseResetPasswordPreservesWhitespace(t *testing.T) {
	const raw = "  spaced12  "
	plain, generated, err := chooseResetPassword(raw)
	if err != nil || generated != "" || plain != raw {
		t.Fatalf("password must be preserved exactly: plain=%q generated=%q err=%v", plain, generated, err)
	}

	plain, generated, err = chooseResetPassword("")
	if err != nil || generated == "" || len(generated) != 20 || plain != generated {
		t.Fatalf("empty password must generate 20 chars: plain=%q generated=%q err=%v", plain, generated, err)
	}
	if _, _, err := chooseResetPassword("short"); !errors.Is(err, errResetPasswordWeak) {
		t.Fatalf("short password must be rejected, got %v", err)
	}
	if _, _, err := chooseResetPassword("        "); !errors.Is(err, errResetPasswordBlank) {
		t.Fatalf("whitespace-only password must be rejected, got %v", err)
	}
}

func TestResetSupervisorPasswordInStorePreservesExactPassword(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), relayserver.DatabaseFileName)
	st, err := relayserver.OpenStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.EnsureSupervisorPassword("OldPass!123"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st, err = openExistingStoreForReset(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	const newPass = "  spaced12  "
	if _, _, err := resetSupervisorPasswordInStore(st, newPass); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st, err = relayserver.OpenStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hash, _, err := st.GetSupervisorAuthState()
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := relayserver.VerifyPassword(newPass, hash); err != nil || !ok {
		t.Fatalf("reset password must verify exactly including whitespace: ok=%v err=%v", ok, err)
	}
	if ok, _ := relayserver.VerifyPassword(strings.TrimSpace(newPass), hash); ok {
		t.Fatal("reset password must not have been silently trimmed")
	}
}

func TestResetAdminPasswordInStore(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), relayserver.DatabaseFileName)
	st, err := relayserver.OpenStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.EnsureAdminPassword("OldAdmin!123", false); err != nil {
		t.Fatal(err)
	}
	if _, err := resetAdminPasswordInStore(st, "NewAdmin!456"); err != nil {
		t.Fatal(err)
	}
	hash, err := st.GetAdminHash()
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := relayserver.VerifyPassword("NewAdmin!456", hash); err != nil || !ok {
		t.Fatalf("admin password must verify after reset: ok=%v err=%v", ok, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestOpenExistingStoreForResetRefusesMissingDatabase(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), relayserver.DatabaseFileName)
	if _, err := openExistingStoreForReset(dbPath); err == nil {
		t.Fatal("missing database must be rejected instead of being created")
	}
	if _, err := os.Stat(dbPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reset must not create a database, stat err=%v", err)
	}
}
