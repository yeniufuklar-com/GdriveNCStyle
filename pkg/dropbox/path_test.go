package dropbox

import (
	"errors"
	"testing"
)

func TestNormalizePath(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"/", ""},
		{"/foo", "/foo"},
		{"foo", "/foo"},
		{"/foo/", "/foo"},
		{"/foo//bar/../baz", "/foo/baz"},
		{"  /space  ", "/space"},
	}
	for _, tc := range tests {
		if got := NormalizePath(tc.in); got != tc.want {
			t.Errorf("NormalizePath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := DisplayPath(""); got != "/" {
		t.Errorf("DisplayPath(root) = %q, want /", got)
	}
	if got := DisplayPath("/foo"); got != "/foo" {
		t.Errorf("DisplayPath(/foo) = %q", got)
	}
	if !IsRoot("") || !IsRoot("/") || IsRoot("/x") {
		t.Fatal("IsRoot returned an unexpected result")
	}
}

func TestParseAccessMode(t *testing.T) {
	cases := map[string]AccessMode{
		"full":         AccessModeFull,
		"FULL_DROPBOX": AccessModeFull,
		"app_folder":   AccessModeAppFolder,
		"app-folder":   AccessModeAppFolder,
		"AppFolder":    AccessModeAppFolder,
	}
	for raw, want := range cases {
		got, err := ParseAccessMode(raw)
		if err != nil || got != want {
			t.Errorf("ParseAccessMode(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	if _, err := ParseAccessMode("unknown"); !errors.Is(err, ErrInvalidMode) {
		t.Errorf("invalid mode error = %v, want ErrInvalidMode", err)
	}
}

func TestAppKeysAndIntegrationStatus(t *testing.T) {
	oldFull, oldAppFolder := FullDropboxAppKey, AppFolderDropboxAppKey
	t.Cleanup(func() {
		FullDropboxAppKey, AppFolderDropboxAppKey = oldFull, oldAppFolder
	})

	FullDropboxAppKey, AppFolderDropboxAppKey = "", ""
	if _, err := AppKeyForMode(AccessModeFull); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("missing full key error = %v, want ErrNotConfigured", err)
	}
	status := GetIntegrationStatus()
	if status.FullConfigured || status.AppFolderConfigured {
		t.Errorf("integration status should be empty, got %+v", status)
	}

	FullDropboxAppKey = "full-key"
	AppFolderDropboxAppKey = "app-folder-key"
	if key, err := AppKeyForMode(AccessModeFull); err != nil || key != "full-key" {
		t.Errorf("full key = %q, %v", key, err)
	}
	if key, err := AppKeyForMode(AccessModeAppFolder); err != nil || key != "app-folder-key" {
		t.Errorf("app folder key = %q, %v", key, err)
	}
	status = GetIntegrationStatus()
	if !status.FullConfigured || !status.AppFolderConfigured {
		t.Errorf("integration status should have both modes, got %+v", status)
	}
}
