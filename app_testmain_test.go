package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/gdrive"

	"google.golang.org/api/drive/v3"
	gmailapi "google.golang.org/api/gmail/v1"
	"google.golang.org/api/option"
)

// TestMain isolates the root package tests from the developer's real
// credentials.json, tokens/, accounts.json and config.json.
//
// pkg/gdrive and pkg/config resolve their files in the application data
// directory (pinned to the temp dir below via appdir.Override) and, for
// gdrive in the exe-dir layout, fall back to the current working directory (./credentials.json, ./build/bin/...). The repo
// root contains a REAL credentials.json and build/bin/{tokens,accounts.json},
// so the tests run from an empty temporary working directory. As a last line
// of defence the run is aborted if any credential/account file is reachable:
// without credentials.json gdrive.GetDriveServiceWithTokenFile fails before any
// OAuth flow or browser launch can happen.
func TestMain(m *testing.M) {
	// First of all, pin the application data directory to a temp dir so no
	// test can resolve, create or write the real one (build/bin or
	// ~/.config/GDriveTools), even if the test binary's directory is not
	// writable. The same dir is the working directory below, so the
	// developer fallbacks (./accounts.json, ./tokens) and the data dir agree.
	tmp, err := os.MkdirTemp("", "gdrive_app_test_cwd_*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "TestMain: MkdirTemp:", err)
		os.Exit(2)
	}
	_ = appdir.Override(tmp) // process-wide for this test binary
	orig, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "TestMain: Getwd:", err)
		os.Exit(2)
	}
	if err := os.Chdir(tmp); err != nil {
		fmt.Fprintln(os.Stderr, "TestMain: Chdir:", err)
		os.Exit(2)
	}

	for _, p := range []string{gdrive.GetCredentialsFilePath(), gdrive.GetAccountsFilePath()} {
		if _, statErr := os.Stat(p); statErr == nil {
			fmt.Fprintf(os.Stderr, "TestMain: refusing to run, real auth file reachable from tests: %s\n", p)
			_ = os.Chdir(orig)
			os.Exit(2)
		}
	}

	code := m.Run()
	_ = os.Chdir(orig)
	_ = os.RemoveAll(tmp)
	os.Exit(code)
}

var errRealAuthDisabled = errors.New("test: real authentication is disabled")

// isolateApp wires every auth/profile seam of an App to safe defaults that
// fail instead of touching real OAuth or files. Tests override what they need.
func isolateApp(t *testing.T, a *App) *App {
	t.Helper()
	a.driveServiceFactory = func(context.Context, string, func(string, string)) (*drive.Service, error) {
		return nil, errRealAuthDisabled
	}
	a.gmailServiceFactory = func(context.Context, string, func(string, string)) (*gmailapi.Service, error) {
		return nil, errRealAuthDisabled
	}
	a.accountServiceFactory = func(context.Context, string) (*drive.Service, *gdrive.GDriveAccountProfile, error) {
		return nil, nil, errRealAuthDisabled
	}
	a.addAccountFunc = func(context.Context) (*gdrive.GDriveAccountProfile, error) {
		return nil, errRealAuthDisabled
	}
	a.loadRemoteProfiles = func() ([]config.RemoteServerProfile, error) { return nil, errRealAuthDisabled }
	a.saveRemoteProfiles = func([]config.RemoteServerProfile) error { return errRealAuthDisabled }
	return a
}

// fakeDriveAPI is a 127.0.0.1 stand-in for the Drive API. Requests are counted
// and, while blocking is enabled, held until unblock() (or client cancel).
type fakeDriveAPI struct {
	srv      *httptest.Server
	hits     atomic.Int32
	blocking atomic.Bool
	release  chan struct{}
	relOnce  sync.Once
	first    chan struct{}
	firstOne sync.Once
}

func newFakeDriveAPI(t *testing.T) *fakeDriveAPI {
	t.Helper()
	f := &fakeDriveAPI{release: make(chan struct{}), first: make(chan struct{})}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		f.firstOne.Do(func() { close(f.first) })
		if f.blocking.Load() {
			select {
			case <-f.release:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"files":[]}`))
	}))
	t.Cleanup(func() {
		f.unblock()
		f.srv.Close()
	})
	return f
}

func (f *fakeDriveAPI) unblock() { f.relOnce.Do(func() { close(f.release) }) }

func (f *fakeDriveAPI) waitFirstHit(t *testing.T) {
	t.Helper()
	select {
	case <-f.first:
	case <-time.After(5 * time.Second):
		t.Fatalf("fake Drive API never received a request")
	}
}

func (f *fakeDriveAPI) driveService(t *testing.T) *drive.Service {
	t.Helper()
	s, err := drive.NewService(context.Background(), option.WithHTTPClient(f.srv.Client()), option.WithEndpoint(f.srv.URL+"/"))
	if err != nil {
		t.Fatalf("drive.NewService: %v", err)
	}
	return s
}

func (f *fakeDriveAPI) gmailService(t *testing.T) *gmailapi.Service {
	t.Helper()
	s, err := gmailapi.NewService(context.Background(), option.WithHTTPClient(f.srv.Client()), option.WithEndpoint(f.srv.URL+"/"))
	if err != nil {
		t.Fatalf("gmail.NewService: %v", err)
	}
	return s
}

// writeTestAccounts writes accounts.json into the isolated working directory
// (gdrive.GetAccountsFilePath falls back to ./accounts.json) and creates the
// listed token files under ./tokens. Everything is removed after the test.
func writeTestAccounts(t *testing.T, accountsJSON string, existingTokens ...string) {
	t.Helper()
	if err := os.WriteFile("accounts.json", []byte(accountsJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll("tokens", 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tok := range existingTokens {
		if err := os.WriteFile(filepath.Join("tokens", tok), []byte(`{"access_token":"fake"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_ = os.Remove("accounts.json")
		_ = os.RemoveAll("tokens")
	})
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
