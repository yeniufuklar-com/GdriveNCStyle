package main

import (
	"strings"
	"testing"

	"gdrive_mirror_wails/pkg/ncommander"
)

// Share bindings must fail cleanly (no panic) without a manager or on a
// non-Drive source, and the clipboard binding before the Wails runtime exists.
func TestShareBindings_NoManagerAndUnsupportedSource(t *testing.T) {
	a := NewApp() // ncManager is nil
	if _, err := a.NCGetShareLinks("gdrive", []string{"/x"}); err == nil {
		t.Fatal("NCGetShareLinks: want error")
	}
	if _, err := a.NCGetShareInfo("gdrive", "/x"); err == nil {
		t.Fatal("NCGetShareInfo: want error")
	}
	if _, err := a.NCShareAddPeople("gdrive", []string{"/x"}, ncommander.ShareAddRequest{}); err == nil {
		t.Fatal("NCShareAddPeople: want error")
	}
	if err := a.NCShareUpdateRole("gdrive", "/x", "p", "reader"); err == nil {
		t.Fatal("NCShareUpdateRole: want error")
	}
	if err := a.NCShareRemove("gdrive", "/x", "p"); err == nil {
		t.Fatal("NCShareRemove: want error")
	}
	if _, err := a.NCShareSetGeneralAccess("gdrive", []string{"/x"}, "restricted", ""); err == nil {
		t.Fatal("NCShareSetGeneralAccess: want error")
	}
	if err := a.NCCopyToClipboard("x"); err == nil {
		t.Fatal("NCCopyToClipboard without runtime: want error")
	}

	a.ncManager = ncommander.NewManager(nil, nil, nil)
	_, err := a.NCGetShareLinks("local", []string{"/x"})
	if err == nil || !strings.HasPrefix(err.Error(), "share_error:unsupported_source: ") {
		t.Fatalf("local source: got %v", err)
	}
}
