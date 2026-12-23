package fsutil

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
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

// simulateBusyTarget makes the first n renames fail the way Windows does while
// another process has the target open.
func simulateBusyTarget(t *testing.T, windows bool, n int, code syscall.Errno) *int {
	t.Helper()
	calls := 0
	oldRename, oldRetry := renameFile, retryBusyReplace
	t.Cleanup(func() { renameFile, retryBusyReplace = oldRename, oldRetry })
	retryBusyReplace = windows
	renameFile = func(from, to string) error {
		calls++
		if calls <= n {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: code}
		}
		return os.Rename(from, to)
	}
	return &calls
}

func TestWriteFileAtomic_WaitsForABusyTarget(t *testing.T) {
	for _, code := range []syscall.Errno{5, 32, 33} {
		p := filepath.Join(t.TempDir(), "token.json")
		_ = os.WriteFile(p, []byte("old"), 0600)
		simulateBusyTarget(t, true, 4, code)
		if err := WriteFileAtomic(p, []byte("new"), 0600); err != nil {
			t.Fatalf("errno %d: a short reader must not make the save fail: %v", code, err)
		}
		if b, _ := os.ReadFile(p); string(b) != "new" {
			t.Fatalf("got %q", b)
		}
	}
}

func TestWriteFileAtomic_BusyTargetIsBoundedAndKeepsTheOldFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "token.json")
	_ = os.WriteFile(p, []byte("old"), 0600)
	simulateBusyTarget(t, true, 1<<30, 32)
	start := time.Now()
	if err := WriteFileAtomic(p, []byte("new"), 0600); err == nil {
		t.Fatal("a target that stays busy must be reported")
	}
	if d := time.Since(start); d < replaceBusyLimit/2 || d > replaceBusyLimit+5*time.Second {
		t.Errorf("gave up after %v", d)
	}
	if b, _ := os.ReadFile(p); string(b) != "old" {
		t.Fatalf("old content damaged: %q", b)
	}
	if ents, _ := os.ReadDir(filepath.Dir(p)); len(ents) != 1 {
		t.Fatalf("leftovers: %v", ents)
	}
}

func TestWriteFileAtomic_OtherRenameErrorsAreNotRetried(t *testing.T) {
	for _, tc := range []struct {
		windows bool
		code    syscall.Errno
	}{{true, 3}, {false, 5}} {
		p := filepath.Join(t.TempDir(), "a.json")
		calls := simulateBusyTarget(t, tc.windows, 1<<30, tc.code)
		if err := WriteFileAtomic(p, []byte("x"), 0600); err == nil || *calls != 1 {
			t.Errorf("windows=%v errno %d: %d attempts, err %v", tc.windows, tc.code, *calls, err)
		}
	}
}
