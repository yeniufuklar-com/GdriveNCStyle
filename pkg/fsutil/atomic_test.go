package fsutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWriteFileAtomic_NewFileAndPerm(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.json")
	if err := WriteFileAtomic(p, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if string(b) != "hello" {
		t.Fatalf("got %q", b)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(p)
		if st.Mode().Perm() != 0600 {
			t.Fatalf("perm %v", st.Mode().Perm())
		}
	}
}

func TestWriteFileAtomic_Overwrite(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.json")
	_ = os.WriteFile(p, []byte("old-longer-content"), 0644)
	if err := WriteFileAtomic(p, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if string(b) != "new" {
		t.Fatalf("got %q", b)
	}
	ents, _ := os.ReadDir(filepath.Dir(p))
	if len(ents) != 1 {
		t.Fatalf("unexpected leftovers: %v", ents)
	}
}

func TestWriteFileAtomic_FailureLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(target, "keep.txt")
	_ = os.WriteFile(marker, []byte("x"), 0644)

	if err := WriteFileAtomic(target, []byte("data"), 0600); err == nil {
		t.Fatal("expected error when target is a directory")
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 || ents[0].Name() != "target" {
		t.Fatalf("temp leftover: %v", ents)
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "x" {
		t.Fatal("original content damaged")
	}
}

func TestWriteFileAtomic_MissingDir(t *testing.T) {
	p := filepath.Join(t.TempDir(), "nodir", "a")
	if err := WriteFileAtomic(p, []byte("x"), 0600); err == nil {
		t.Fatal("expected error")
	}
}
