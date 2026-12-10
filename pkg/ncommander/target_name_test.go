package ncommander

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func withTargetNameOS(t *testing.T, goos string) {
	t.Helper()
	prev := targetNameOS
	targetNameOS = goos
	t.Cleanup(func() { targetNameOS = prev })
}

func TestTargetChildNameWindowsLocal(t *testing.T) {
	withTargetNameOS(t, "windows")
	cases := map[string]string{
		"[2026-12-11 00:28] E-Posta İçeriği - Test Kişi.png": "[2026-12-11 00_28] E-Posta İçeriği - Test Kişi.png",
		`a<b>c"d|e?f*g.txt`:       "a_b_c_d_e_f_g.txt",
		"klasör: alt":             "klasör_ alt",
		"sonda nokta. ":           "sonda nokta",
		"CON.txt":                 "_CON.txt",
		"nul":                     "_nul",
		"normal ad.docx":          "normal ad.docx",
		"ALİ AKIN'IN YAZISI.jpeg": "ALİ AKIN'IN YAZISI.jpeg",
		"tab\tad":                 "tab_ad",
		"...":                     fallbackOpenFileName,
	}
	for in, want := range cases {
		if got := targetChildName(SourceLocal, in); got != want {
			t.Errorf("targetChildName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTargetChildNameUnchangedElsewhere(t *testing.T) {
	name := "[2026-12-11 00:28] E-Posta.png"
	withTargetNameOS(t, "linux")
	if got := targetChildName(SourceLocal, name); got != name {
		t.Errorf("linux local: got %q, want unchanged", got)
	}
	withTargetNameOS(t, "windows")
	for _, k := range []FileSourceKind{SourceGDrive, SourceFTP, SourceSFTP} {
		if got := targetChildName(k, name); got != name {
			t.Errorf("windows kind %v: got %q, want unchanged", k, got)
		}
	}
}

// A Drive file whose name holds ':' (e.g. "[2026-12-11 00:28] ...png") must be
// written to a local Windows target under a valid name instead of failing at
// the final rename.
func TestRemoteToLocal_WindowsInvalidNameIsSanitized(t *testing.T) {
	withTargetNameOS(t, "windows")
	src := newMemSource(SourceGDrive)
	name := "[2026-12-11 00:28] E-Posta İçeriği.png"
	src.put("/klasör/"+name, []byte("png-data"), time.Now())

	tgtDir := t.TempDir()
	engine := NewTransferEngine(nil, nil)
	task := TransferTask{
		SourceFs:   src,
		SourcePath: "/klasör/" + name,
		SourceName: name,
		TargetFs:   NewLocalFileSource(),
		TargetDir:  tgtDir,
		Size:       8,
		Op:         OpCopy,
	}
	if err := engine.executeTask(context.Background(), 1, task, ConflictSmartSkip); err != nil {
		t.Fatalf("copy failed: %v", err)
	}
	want := filepath.Join(tgtDir, "[2026-12-11 00_28] E-Posta İçeriği.png")
	if data, err := os.ReadFile(want); err != nil || string(data) != "png-data" {
		t.Fatalf("sanitized target missing or wrong: %v %q", err, data)
	}

	// A second run finds the sanitized file and skips it instead of numbering.
	if err := engine.executeTask(context.Background(), 1, task, ConflictSmartSkip); err != nil {
		t.Fatalf("second copy failed: %v", err)
	}
	entries, _ := os.ReadDir(tgtDir)
	if len(entries) != 1 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("expected one target file, got %v", names)
	}
}
