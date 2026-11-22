//go:build !windows

package ncommander

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Test seam; replaced in unit tests to avoid modifying the host user's trash bin.
var systemTrashFunc = moveToSystemTrashDefault

func moveToSystemTrash(ctx context.Context, targetPath string) error {
	return systemTrashFunc(ctx, targetPath)
}

func moveToSystemTrashDefault(ctx context.Context, targetPath string) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	absPath, err := filepath.Abs(targetPath)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(absPath); err != nil {
		return err
	}

	if runtime.GOOS == "darwin" {
		return moveToDarwinTrash(absPath)
	}

	// Prefer `gio trash` on Linux/Unix desktops so mounts outside $HOME
	// (e.g. .Trash-UID partitions) use the system's native trash rules.
	if gioBin, lookErr := exec.LookPath("gio"); lookErr == nil && gioBin != "" {
		cmd := exec.CommandContext(ctx, gioBin, "trash", "--", absPath)
		if out, runErr := cmd.CombinedOutput(); runErr == nil {
			return nil
		} else if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		} else {
			_ = out
		}
	}

	return moveToFreedesktopTrash(absPath)
}

func moveToDarwinTrash(absPath string) error {
	homeDir, err := os.UserHomeDir()
	if err != nil || homeDir == "" {
		return fmt.Errorf("çöp kutusu dizini bulunamadı; kalıcı silmek için Shift+Del kullanabilirsiniz")
	}
	trashDir := filepath.Join(homeDir, ".Trash")
	if err := os.MkdirAll(trashDir, 0700); err != nil {
		return fmt.Errorf("çöp kutusuna taşınamadı (%w); kalıcı silmek için Shift+Del kullanabilirsiniz", err)
	}

	base := filepath.Base(absPath)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)

	for idx := 0; idx < 10000; idx++ {
		candidate := base
		if idx > 0 {
			candidate = fmt.Sprintf("%s %d%s", stem, idx+1, ext)
		}
		dest := filepath.Join(trashDir, candidate)
		if _, statErr := os.Lstat(dest); os.IsNotExist(statErr) {
			if err := os.Rename(absPath, dest); err != nil {
				return fmt.Errorf("çöp kutusuna taşınamadı (%v); kalıcı silmek için Shift+Del kullanabilirsiniz", err)
			}
			return nil
		}
	}
	return fmt.Errorf("çöp kutusunda benzersiz dosya adı oluşturulamadı; kalıcı silmek için Shift+Del kullanabilirsiniz")
}

func resolveXDGTrashDir() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		return filepath.Join(xdg, "Trash"), nil
	}
	homeDir, err := os.UserHomeDir()
	if err != nil || homeDir == "" {
		return "", fmt.Errorf("kullanıcı ana dizini alınamadı")
	}
	return filepath.Join(homeDir, ".local", "share", "Trash"), nil
}

func moveToFreedesktopTrash(absPath string) error {
	trashDir, err := resolveXDGTrashDir()
	if err != nil {
		return fmt.Errorf("bu disk/bölüm için çöp kutusu kullanılamıyor (%w); kalıcı silmek için Shift+Del kullanabilirsiniz", err)
	}
	filesDir := filepath.Join(trashDir, "files")
	infoDir := filepath.Join(trashDir, "info")
	if err := os.MkdirAll(filesDir, 0700); err != nil {
		return fmt.Errorf("bu disk/bölüm için çöp kutusu kullanılamıyor (%w); kalıcı silmek için Shift+Del kullanabilirsiniz", err)
	}
	if err := os.MkdirAll(infoDir, 0700); err != nil {
		return fmt.Errorf("bu disk/bölüm için çöp kutusu kullanılamıyor (%w); kalıcı silmek için Shift+Del kullanabilirsiniz", err)
	}

	base := filepath.Base(absPath)
	encodedPath := (&url.URL{Path: absPath}).EscapedPath()
	delDate := time.Now().Format("2006-01-02T15:04:05")
	trashInfoBody := fmt.Sprintf("[Trash Info]\nPath=%s\nDeletionDate=%s\n", encodedPath, delDate)

	for idx := 0; idx < 10000; idx++ {
		candidate := base
		if idx > 0 {
			candidate = fmt.Sprintf("%s.%d", base, idx+1)
		}
		destFile := filepath.Join(filesDir, candidate)
		infoPath := filepath.Join(infoDir, candidate+".trashinfo")

		if _, statErr := os.Lstat(destFile); !os.IsNotExist(statErr) {
			continue
		}

		infoFile, openErr := os.OpenFile(infoPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if openErr != nil {
			if os.IsExist(openErr) {
				continue
			}
			return fmt.Errorf("çöp kutusu kaydı yazılamadı (%v); kalıcı silmek için Shift+Del kullanabilirsiniz", openErr)
		}

		_, writeErr := infoFile.WriteString(trashInfoBody)
		closeErr := infoFile.Close()
		if writeErr != nil || closeErr != nil {
			_ = os.Remove(infoPath)
			return fmt.Errorf("çöp kutusu kaydı tamamlanamadı; kalıcı silmek için Shift+Del kullanabilirsiniz")
		}

		if renErr := os.Rename(absPath, destFile); renErr != nil {
			_ = os.Remove(infoPath)
			return fmt.Errorf("bu disk/bölüm için çöp kutusu kullanılamıyor (%v); kalıcı silmek için Shift+Del kullanabilirsiniz", renErr)
		}
		return nil
	}

	return fmt.Errorf("çöp kutusunda uygun yer ayrılamadı; kalıcı silmek için Shift+Del kullanabilirsiniz")
}
