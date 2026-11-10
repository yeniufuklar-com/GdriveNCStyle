package main

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/api/drive/v3"
	gmailapi "google.golang.org/api/gmail/v1"
)

// 2nd round, item 5: the Drive service can be dropped concurrently (e.g. an
// invalid_grant reset in another call) between the authentication check and
// its use. Operations must then return an error instead of panicking on nil.
// The reset is injected deterministically from the log event emitted between
// the two steps.
func TestDriveOps_ServiceDroppedAfterAuth_NoPanic(t *testing.T) {
	app := isolateApp(t, NewApp())
	api := newFakeDriveAPI(t)
	app.driveServiceFactory = func(context.Context, string, func(string, string)) (*drive.Service, error) {
		return api.driveService(t), nil
	}
	app.gmailServiceFactory = func(context.Context, string, func(string, string)) (*gmailapi.Service, error) {
		return api.gmailService(t), nil
	}

	orig := runtimeEventsEmit
	t.Cleanup(func() { runtimeEventsEmit = orig })
	runtimeEventsEmit = func(_ context.Context, name string, data ...interface{}) {
		if name != "log:message" || len(data) == 0 {
			return
		}
		if m, ok := data[0].(map[string]string); ok &&
			(strings.Contains(m["message"], "Oluşturuluyor") || strings.Contains(m["message"], "Yeniden Adlandırılıyor")) {
			app.setServices(nil, nil, true) // concurrent session reset
		}
	}
	app.setContext(context.Background())

	for name, op := range map[string]func() error{
		"CreateDriveFolder": func() error { _, err := app.CreateDriveFolder("root", "x"); return err },
		"RenameDriveFolder": func() error { return app.RenameDriveFolder("id", "y") },
	} {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%s panicked on a dropped Drive service: %v", name, r)
				}
			}()
			if !app.EnsureAuthenticated() {
				t.Fatalf("EnsureAuthenticated failed")
			}
			if err := op(); err == nil {
				t.Errorf("%s must return an error when the Drive service is gone", name)
			}
		}()
	}
}
