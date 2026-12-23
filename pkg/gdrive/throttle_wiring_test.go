package gdrive

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/drive/v3"
)

// WP2: every service built for the same token file (= account) shares one
// AccountThrottle; another account gets another one; Gmail has its own (its
// rate limits are separate from Drive's).
func TestThrottleWiring_ServicesOfSameAccountShareThrottle(t *testing.T) {
	exeDir, _, _ := isolateHooks(t)
	srv := httptest.NewServer(http.HandlerFunc(tokenOKHandler))
	defer srv.Close()
	creds := fmt.Sprintf(`{"installed":{"client_id":"test-client","client_secret":"test-secret","redirect_uris":["http://127.0.0.1"],"auth_uri":"http://127.0.0.1:1/auth","token_uri":%q}}`, srv.URL+"/token")
	if err := os.WriteFile(filepath.Join(exeDir, "credentials.json"), []byte(creds), 0600); err != nil {
		t.Fatal(err)
	}
	tokA := filepath.Join(exeDir, "tokens", "token_acc_A.json")
	tokB := filepath.Join(exeDir, "tokens", "token_acc_B.json")
	writeExpiredToken(t, tokA)
	writeExpiredToken(t, tokB)
	tokenFromWebFunc = func(*oauth2.Config, func(string, string)) (*oauth2.Token, error) {
		return &oauth2.Token{AccessToken: "web", TokenType: "Bearer", RefreshToken: "r", Expiry: time.Now().Add(time.Hour)}, nil
	}
	ctx := context.Background()

	// "Default account service" and "account list service" of A, built from
	// two spellings of the same token path.
	a1, err := GetDriveServiceWithTokenFile(ctx, tokA, nil)
	if err != nil {
		t.Fatal(err)
	}
	a2, err := GetDriveServiceWithTokenFile(ctx, filepath.Join(exeDir, "tokens", ".", "token_acc_A.json"), nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := GetDriveServiceWithTokenFile(ctx, tokB, nil)
	if err != nil {
		t.Fatal(err)
	}
	thA1, thA2, thB := ThrottleForService(a1), ThrottleForService(a2), ThrottleForService(b)
	if thA1 == nil || thA2 == nil || thB == nil {
		t.Fatalf("services not bound to a throttle: %p %p %p", thA1, thA2, thB)
	}
	if thA1 != thA2 {
		t.Fatal("two services of account A must share one throttle")
	}
	if thA1 == thB {
		t.Fatal("accounts A and B must not share a throttle")
	}
	wantLabel := "acc_A"
	if runtime.GOOS == "windows" {
		wantLabel = "acc_a" // the key, and so the label, ignores case like the file system
	}
	if thA1 != ThrottleForTokenFile(tokA) || thA1.AccountID() != wantLabel {
		t.Fatalf("throttle key/label: %q / %q", thA1.Key(), thA1.AccountID())
	}
	if ThrottleForService(&drive.Service{}) != nil {
		t.Fatal("an unbound service must have no throttle")
	}

	// The client transport built for the token really uses it.
	dc, err := getClientForTokenFile(ctx, testOAuthConfig(srv.URL+"/token"), tokA, nil)
	if err != nil {
		t.Fatal(err)
	}
	if tr, _ := dc.Transport.(*BackoffTransport); tr == nil || tr.Throttle != thA1 || tr.MaxRetryAfter != DefaultMaxRetryAfter {
		t.Fatalf("Drive transport %+v, want throttle %p", tr, thA1)
	}

	// Gmail: own throttle per account, not Drive's.
	gc, err := getClientForTokenFile(ctx, testOAuthConfig(srv.URL+"/token"), tokA, nil)
	if err != nil {
		t.Fatal(err)
	}
	setClientThrottle(gc, gmailThrottleFor(tokA))
	gtr, _ := gc.Transport.(*BackoffTransport)
	if gtr == nil || gtr.Throttle == nil || gtr.Throttle == thA1 {
		t.Fatalf("Gmail transport must have its own throttle, got %+v", gtr)
	}
	if gmailThrottleFor(tokA) != gtr.Throttle {
		t.Fatal("Gmail throttle must be shared per account too")
	}

	// AuthorizeNewAccount (new account flow) binds to the new token's throttle.
	dest := filepath.Join(exeDir, "tokens", "token_acc_C.json")
	c, err := AuthorizeNewAccount(ctx, dest, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ThrottleForService(c) == nil || ThrottleForService(c) != ThrottleForTokenFile(dest) {
		t.Fatal("AuthorizeNewAccount service must be bound to its token's throttle")
	}

	// AccountManager: per-profile lookup gives the same throttle as the
	// services, labelled with the profile ID (not the token file name).
	mgr := &AccountManager{
		filePath: filepath.Join(exeDir, "accounts.json"),
		services: make(map[string]*drive.Service),
		profiles: []GDriveAccountProfile{
			{ID: "acc_A", Email: "a@x", IsDefault: true, TokenPath: "tokens/token_acc_A.json"},
			{ID: "acc_OLD", Email: "b@x", TokenPath: "tokens/token_acc_B.json"}, // re-authorised profile
		},
	}
	if mgr.ThrottleForAccount("acc_A") != thA1 {
		t.Fatal("AccountManager.ThrottleForAccount(acc_A) must be A's shared throttle")
	}
	if mgr.ThrottleForAccount("missing") != nil {
		t.Fatal("unknown account must give nil")
	}
	sB, prof, err := mgr.GetServiceForAccount(ctx, "acc_OLD")
	if err != nil || prof == nil {
		t.Fatal(err)
	}
	if ThrottleForService(sB) != thB || thB.AccountID() != "acc_OLD" {
		t.Fatalf("profile service throttle=%p (want %p), label %q (want acc_OLD)", ThrottleForService(sB), thB, thB.AccountID())
	}
}
