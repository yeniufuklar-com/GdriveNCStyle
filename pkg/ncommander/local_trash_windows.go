//go:build windows

package ncommander

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

const (
	winFO_DELETE          = 0x0003
	winFOF_SILENT         = 0x0004
	winFOF_NOCONFIRMATION = 0x0010
	winFOF_ALLOWUNDO      = 0x0040
	winFOF_NOERRORUI      = 0x0400
)

// shFileOpStructW mirrors Win32 SHFILEOPSTRUCTW on 64-bit Windows.
type shFileOpStructW struct {
	hwnd                  uintptr
	wFunc                 uint32
	pFrom                 *uint16
	pTo                   *uint16
	fFlags                uint16
	fAnyOperationsAborted int32
	hNameMappings         uintptr
	lpszProgressTitle     *uint16
}

var (
	shell32DLL         = syscall.NewLazyDLL("shell32.dll")
	procSHFileOpW      = shell32DLL.NewProc("SHFileOperationW")
	systemTrashFunc    = moveToSystemTrashDefault
)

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
	// SHFileOperationW rejects the extended-length \\?\ prefix.
	absPath = strings.TrimPrefix(absPath, `\\?\`)
	absPath = filepath.Clean(absPath)

	if strings.HasPrefix(absPath, `\\`) {
		return fmt.Errorf("ağ yolları Geri Dönüşüm Kutusuna taşınamaz (%s); kalıcı silmek için Shift+Del kullanabilirsiniz", absPath)
	}

	if _, err := os.Lstat(absPath); err != nil {
		return err
	}

	utf16Path := append(utf16.Encode([]rune(absPath)), 0, 0)
	op := shFileOpStructW{
		wFunc:  winFO_DELETE,
		pFrom:  &utf16Path[0],
		fFlags: winFOF_ALLOWUNDO | winFOF_NOCONFIRMATION | winFOF_SILENT | winFOF_NOERRORUI,
	}

	ret, _, _ := procSHFileOpW.Call(uintptr(unsafe.Pointer(&op)))
	runtime.KeepAlive(utf16Path)

	if ret != 0 || op.fAnyOperationsAborted != 0 {
		return fmt.Errorf("Geri Dönüşüm Kutusuna taşınamadı (kod: 0x%x); kalıcı silmek için Shift+Del kullanabilirsiniz", ret)
	}
	return nil
}
