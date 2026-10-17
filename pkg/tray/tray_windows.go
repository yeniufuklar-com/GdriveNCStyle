//go:build windows

package tray

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procRegisterClassExW    = user32.NewProc("RegisterClassExW")
	procCreateWindowExW     = user32.NewProc("CreateWindowExW")
	procDefWindowProcW      = user32.NewProc("DefWindowProcW")
	procDestroyWindow       = user32.NewProc("DestroyWindow")
	procGetMessageW         = user32.NewProc("GetMessageW")
	procTranslateMessage    = user32.NewProc("TranslateMessage")
	procDispatchMessageW    = user32.NewProc("DispatchMessageW")
	procPostMessageW        = user32.NewProc("PostMessageW")
	procPostQuitMessage     = user32.NewProc("PostQuitMessage")
	procCreatePopupMenu     = user32.NewProc("CreatePopupMenu")
	procAppendMenuW         = user32.NewProc("AppendMenuW")
	procTrackPopupMenu      = user32.NewProc("TrackPopupMenu")
	procDestroyMenu         = user32.NewProc("DestroyMenu")
	procGetCursorPos        = user32.NewProc("GetCursorPos")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procLoadIconW           = user32.NewProc("LoadIconW")
	procLoadImageW          = user32.NewProc("LoadImageW")

	procShell_NotifyIconW = shell32.NewProc("Shell_NotifyIconW")
	procExtractIconExW    = shell32.NewProc("ExtractIconExW")

	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
)

const (
	NIM_ADD        = 0x00000000
	NIM_MODIFY     = 0x00000001
	NIM_DELETE     = 0x00000002
	NIM_SETVERSION = 0x00000004

	NIF_MESSAGE = 0x00000001
	NIF_ICON    = 0x00000002
	NIF_TIP     = 0x00000004
	NIF_INFO    = 0x00000010

	NIIF_INFO = 0x00000001
	NIIF_USER = 0x00000004

	WM_DESTROY       = 0x0002
	WM_COMMAND       = 0x0111
	WM_USER          = 0x0400
	WM_TRAY_CALLBACK = WM_USER + 100
	WM_TRAY_STOP     = WM_USER + 101

	WM_LBUTTONUP     = 0x0202
	WM_LBUTTONDBLCLK = 0x0203
	WM_RBUTTONUP     = 0x0205
	WM_CONTEXTMENU   = 0x007B

	MF_STRING    = 0x00000000
	MF_SEPARATOR = 0x00000800

	TPM_RIGHTBUTTON = 0x0002
	TPM_BOTTOMALIGN = 0x0020

	IMAGE_ICON      = 1
	LR_LOADFROMFILE = 0x00000010
	LR_DEFAULTSIZE  = 0x00000040

	IDM_RESTORE = 1001
	IDM_QUIT    = 1002
)

type POINT struct {
	X int32
	Y int32
}

type WNDCLASSEXW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type MSG struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      POINT
}

type NOTIFYICONDATAW struct {
	CbSize            uint32
	HWnd              uintptr
	UID               uint32
	UFlags            uint32
	UCallbackMessage  uint32
	HIcon             uintptr
	SzTip             [128]uint16
	DwState           uint32
	DwStateMask       uint32
	SzInfo            [256]uint16
	UTimeoutOrVersion uint32
	SzInfoTitle       [64]uint16
	DwInfoFlags       uint32
	GuidItem          [16]byte
	HBalloonIcon      uintptr
}

type TrayManager struct {
	mu        sync.Mutex
	hwnd      uintptr
	hIcon     uintptr
	nid       NOTIFYICONDATAW
	onRestore func()
	onQuit    func()
	running   bool
	ready     chan struct{}
}

var globalTray *TrayManager

func NewTrayManager(onRestore func(), onQuit func()) *TrayManager {
	tm := &TrayManager{
		onRestore: onRestore,
		onQuit:    onQuit,
		ready:     make(chan struct{}),
	}
	globalTray = tm
	return tm
}

func (tm *TrayManager) Start() error {
	tm.mu.Lock()
	if tm.running {
		tm.mu.Unlock()
		return nil
	}
	tm.running = true
	tm.mu.Unlock()

	go tm.messageLoop()
	<-tm.ready
	return nil
}

func (tm *TrayManager) Stop() {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if !tm.running {
		return
	}
	tm.running = false
	if tm.hwnd != 0 {
		procShell_NotifyIconW.Call(NIM_DELETE, uintptr(unsafe.Pointer(&tm.nid)))
		procPostMessageW.Call(tm.hwnd, WM_TRAY_STOP, 0, 0)
	}
}

func (tm *TrayManager) ShowNotification(title string, message string) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if !tm.running || tm.hwnd == 0 {
		return
	}

	nidCopy := tm.nid
	nidCopy.UFlags = NIF_INFO

	titleUTF16, _ := syscall.UTF16FromString(title)
	copy(nidCopy.SzInfoTitle[:], titleUTF16)

	msgUTF16, _ := syscall.UTF16FromString(message)
	copy(nidCopy.SzInfo[:], msgUTF16)

	nidCopy.DwInfoFlags = NIIF_INFO
	procShell_NotifyIconW.Call(NIM_MODIFY, uintptr(unsafe.Pointer(&nidCopy)))
}

func (tm *TrayManager) SetTooltip(tooltip string) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if !tm.running || tm.hwnd == 0 {
		return
	}

	tipUTF16, _ := syscall.UTF16FromString(tooltip)
	var tipArr [128]uint16
	copy(tipArr[:], tipUTF16)
	tm.nid.SzTip = tipArr
	tm.nid.UFlags = NIF_TIP
	procShell_NotifyIconW.Call(NIM_MODIFY, uintptr(unsafe.Pointer(&tm.nid)))
}

func (tm *TrayManager) messageLoop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString("GDriveMirrorTrayClass")

	wndClass := WNDCLASSEXW{
		CbSize:        uint32(unsafe.Sizeof(WNDCLASSEXW{})),
		LpfnWndProc:   syscall.NewCallback(wndProc),
		HInstance:     hInstance,
		LpszClassName: className,
	}

	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wndClass)))

	windowTitle, _ := syscall.UTF16PtrFromString("GDriveMirrorTrayWindow")
	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(windowTitle)),
		0,
		0, 0, 0, 0,
		0, 0,
		hInstance,
		0,
	)

	tm.hwnd = hwnd

	// Load Icon
	var hIcon uintptr
	exePath, err := os.Executable()
	if err == nil {
		var largeIcon, smallIcon uintptr
		exePathUTF16, _ := syscall.UTF16PtrFromString(exePath)
		numIcons, _, _ := procExtractIconExW.Call(
			uintptr(unsafe.Pointer(exePathUTF16)),
			0,
			uintptr(unsafe.Pointer(&largeIcon)),
			uintptr(unsafe.Pointer(&smallIcon)),
			1,
		)
		if numIcons > 0 {
			if smallIcon != 0 {
				hIcon = smallIcon
			} else if largeIcon != 0 {
				hIcon = largeIcon
			}
		}

		// Fallback to build/windows/icon.ico if not extracted from binary PE resources
		if hIcon == 0 {
			candidatePaths := []string{
				filepath.Join(filepath.Dir(exePath), "..", "windows", "icon.ico"),
				filepath.Join(filepath.Dir(exePath), "build", "windows", "icon.ico"),
				filepath.Join(filepath.Dir(exePath), "windows", "icon.ico"),
				filepath.Join(filepath.Dir(exePath), "icon.ico"),
				filepath.Join(".", "build", "windows", "icon.ico"),
			}
			for _, icoPath := range candidatePaths {
				if _, statErr := os.Stat(icoPath); statErr == nil {
					icoPathUTF16, _ := syscall.UTF16PtrFromString(icoPath)
					loadedIcon, _, _ := procLoadImageW.Call(
						0,
						uintptr(unsafe.Pointer(icoPathUTF16)),
						IMAGE_ICON,
						0, 0,
						LR_LOADFROMFILE|LR_DEFAULTSIZE,
					)
					if loadedIcon != 0 {
						hIcon = loadedIcon
						break
					}
				}
			}
		}
	}

	if hIcon == 0 {
		// System default application icon
		hIcon, _, _ = procLoadIconW.Call(0, 32512) // IDI_APPLICATION
	}
	tm.hIcon = hIcon

	// Initialize NOTIFYICONDATA
	tm.nid = NOTIFYICONDATAW{
		CbSize:           uint32(unsafe.Sizeof(NOTIFYICONDATAW{})),
		HWnd:             hwnd,
		UID:              1,
		UFlags:           NIF_MESSAGE | NIF_ICON | NIF_TIP,
		UCallbackMessage: WM_TRAY_CALLBACK,
		HIcon:            hIcon,
	}

	tipUTF16, _ := syscall.UTF16FromString("GDrive Araçları")
	copy(tm.nid.SzTip[:], tipUTF16)

	procShell_NotifyIconW.Call(NIM_ADD, uintptr(unsafe.Pointer(&tm.nid)))

	close(tm.ready)

	// Message pump
	var msg MSG
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 || msg.Message == WM_TRAY_STOP {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	procShell_NotifyIconW.Call(NIM_DELETE, uintptr(unsafe.Pointer(&tm.nid)))
	if tm.hwnd != 0 {
		procDestroyWindow.Call(tm.hwnd)
		tm.hwnd = 0
	}
}

func wndProc(hwnd uintptr, msg uint32, wParam uintptr, lParam uintptr) uintptr {
	switch msg {
	case WM_TRAY_CALLBACK:
		switch lParam {
		case WM_LBUTTONUP, WM_LBUTTONDBLCLK:
			if globalTray != nil && globalTray.onRestore != nil {
				globalTray.onRestore()
			}
		case WM_RBUTTONUP, WM_CONTEXTMENU:
			showContextMenu(hwnd)
		}
		return 0

	case WM_COMMAND:
		switch loword(uint32(wParam)) {
		case IDM_RESTORE:
			if globalTray != nil && globalTray.onRestore != nil {
				globalTray.onRestore()
			}
		case IDM_QUIT:
			if globalTray != nil && globalTray.onQuit != nil {
				globalTray.onQuit()
			}
		}
		return 0

	case WM_DESTROY:
		procPostQuitMessage.Call(0)
		return 0
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

func showContextMenu(hwnd uintptr) {
	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)

	titleStr, _ := syscall.UTF16PtrFromString("GDrive Araçları (Aç)")
	procAppendMenuW.Call(hMenu, MF_STRING, uintptr(IDM_RESTORE), uintptr(unsafe.Pointer(titleStr)))

	procAppendMenuW.Call(hMenu, MF_SEPARATOR, 0, 0)

	quitStr, _ := syscall.UTF16PtrFromString("Çıkış")
	procAppendMenuW.Call(hMenu, MF_STRING, uintptr(IDM_QUIT), uintptr(unsafe.Pointer(quitStr)))

	var pt POINT
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))

	procSetForegroundWindow.Call(hwnd)
	procTrackPopupMenu.Call(
		hMenu,
		TPM_RIGHTBUTTON|TPM_BOTTOMALIGN,
		uintptr(pt.X),
		uintptr(pt.Y),
		0,
		hwnd,
		0,
	)
	procPostMessageW.Call(hwnd, 0, 0, 0)
}

func loword(dw uint32) uint16 {
	return uint16(dw & 0xFFFF)
}

// HasTraySupport returns whether the current OS platform has native system tray icon support.
func HasTraySupport() bool {
	return true
}

