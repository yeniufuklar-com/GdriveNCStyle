//go:build windows

package shareservice

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
	"golang.org/x/sys/windows/svc/mgr"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/config"
)

const windowsServiceDisplayName = "GDriveTools Share Service"

var (
	modShell32          = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteExW = modShell32.NewProc("ShellExecuteExW")
)

type shellExecuteInfoW struct {
	cbSize       uint32
	fMask        uint32
	hwnd         windows.Handle
	lpVerb       *uint16
	lpFile       *uint16
	lpParameters *uint16
	lpDirectory  *uint16
	nShow        int32
	hInstApp     windows.Handle
	lpIDList     uintptr
	lpClass      *uint16
	hkeyClass    windows.Handle
	dwHotKey     uint32
	hIcon        windows.Handle
	hProcess     windows.Handle
}

// IsProcessElevated reports whether the current process token has elevated administrator privileges.
func IsProcessElevated() bool {
	var elevation uint32
	var outLen uint32
	tok := windows.GetCurrentProcessToken()
	if err := windows.GetTokenInformation(tok, windows.TokenElevation, (*byte)(unsafe.Pointer(&elevation)), uint32(unsafe.Sizeof(elevation)), &outLen); err == nil {
		return elevation != 0
	}
	return false
}

func helperErrorFilePath(dataDir string) string {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = appdir.Dir()
	}
	return filepath.Join(dataDir, ServiceLogsDirName, "helper-last-error.txt")
}

// runElevatedServiceHelper invokes GDriveToolsService.exe with UAC elevation ("runas")
// and waits for completion.
func runElevatedServiceHelper(dataDir string, args ...string) error {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = appdir.Dir()
	}
	errPath := helperErrorFilePath(dataDir)
	_ = os.Remove(errPath)

	binPath, err := FindServiceBinary()
	if err != nil {
		return err
	}
	var quoted []string
	for _, a := range args {
		quoted = append(quoted, syscall.EscapeArg(a))
	}
	params := strings.Join(quoted, " ")

	verbPtr, _ := windows.UTF16PtrFromString("runas")
	filePtr, err := windows.UTF16PtrFromString(binPath)
	if err != nil {
		return err
	}
	paramsPtr, err := windows.UTF16PtrFromString(params)
	if err != nil {
		return err
	}

	const seeMaskNoCloseProcess = 0x00000040
	sei := shellExecuteInfoW{
		cbSize:       uint32(unsafe.Sizeof(shellExecuteInfoW{})),
		fMask:        seeMaskNoCloseProcess,
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramsPtr,
		nShow:        windows.SW_HIDE,
	}
	r1, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	if r1 == 0 {
		if errors.Is(callErr, windows.ERROR_CANCELLED) {
			return errors.New("yönetici (UAC) onayı kullanıcı tarafından iptal edildi")
		}
		return fmt.Errorf("yönetici yetkisiyle servis yardımcısı başlatılamadı: %w", callErr)
	}
	if sei.hProcess != 0 {
		defer windows.CloseHandle(sei.hProcess)
		_, _ = windows.WaitForSingleObject(sei.hProcess, 60*1000)
		var exitCode uint32
		if err := windows.GetExitCodeProcess(sei.hProcess, &exitCode); err == nil && exitCode != 0 {
			if raw, rerr := os.ReadFile(errPath); rerr == nil {
				_ = os.Remove(errPath)
				if msg := strings.TrimSpace(string(raw)); msg != "" {
					return fmt.Errorf("%s (çıkış kodu: %d)", msg, exitCode)
				}
			}
			return fmt.Errorf("servis yönetim komutu başarısız oldu (çıkış kodu: %d)", exitCode)
		}
	}
	_ = os.Remove(errPath)
	return nil
}

// QueryOSStatus queries Windows SCM with read-only access (no admin required).
func QueryOSStatus(_ string) OSStatus {
	st := OSStatus{ServiceScope: "windows-scm"}
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return st
	}
	defer windows.CloseServiceHandle(scm)

	namePtr, err := windows.UTF16PtrFromString(WindowsServiceName)
	if err != nil {
		return st
	}
	sh, err := windows.OpenService(scm, namePtr, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return st
	}
	defer windows.CloseServiceHandle(sh)
	st.Installed = true

	svcHandle := &mgr.Service{Name: WindowsServiceName, Handle: sh}
	if svcSt, qerr := svcHandle.Query(); qerr == nil {
		st.Running = svcSt.State == svc.Running
		if svcSt.ProcessId > 0 {
			st.PID = int(svcSt.ProcessId)
		}
	}

	if key, rerr := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\`+WindowsServiceName, registry.QUERY_VALUE); rerr == nil {
		if startVal, _, verr := key.GetIntegerValue("Start"); verr == nil {
			st.AutoStartEnabled = startVal == windows.SERVICE_AUTO_START
		}
		_ = key.Close()
	}
	return st
}

// InstallService installs (or updates) the Windows SCM service, requesting UAC if unelevated.
func InstallService(dataDir string, svcCfg config.ShareServiceConfig) error {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = appdir.Dir()
	}
	if !IsProcessElevated() {
		args := []string{"install", "--data-dir", dataDir}
		if svcCfg.AutoStartOnBoot {
			args = append(args, "--autostart")
		}
		return runElevatedServiceHelper(dataDir, args...)
	}
	return InstallWindowsServiceDirect(dataDir, svcCfg)
}

// UninstallService stops and removes the Windows SCM service, requesting UAC if unelevated.
func UninstallService(dataDir string) error {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = appdir.Dir()
	}
	if !IsProcessElevated() {
		return runElevatedServiceHelper(dataDir, "uninstall", "--data-dir", dataDir)
	}
	return UninstallWindowsServiceDirect()
}

// StartService starts the Windows SCM service, requesting UAC if unelevated.
func StartService(dataDir string) error {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = appdir.Dir()
	}
	if !IsProcessElevated() {
		return runElevatedServiceHelper(dataDir, "start", "--data-dir", dataDir)
	}
	return StartWindowsServiceDirect()
}

// StopService stops the Windows SCM service, requesting UAC if unelevated.
func StopService(dataDir string) error {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = appdir.Dir()
	}
	if !IsProcessElevated() {
		return runElevatedServiceHelper(dataDir, "stop", "--data-dir", dataDir)
	}
	return StopWindowsServiceDirect()
}

// RestartService restarts the Windows SCM service, requesting UAC if unelevated.
func RestartService(dataDir string) error {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = appdir.Dir()
	}
	if !IsProcessElevated() {
		return runElevatedServiceHelper(dataDir, "restart", "--data-dir", dataDir)
	}
	return RestartWindowsServiceDirect()
}

// SetAutoStart updates the Windows SCM service start type, requesting UAC if unelevated.
func SetAutoStart(dataDir string, enabled bool) error {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = appdir.Dir()
	}
	if !IsProcessElevated() {
		val := "false"
		if enabled {
			val = "true"
		}
		return runElevatedServiceHelper(dataDir, "set-autostart", "--data-dir", dataDir, val)
	}
	return SetAutoStartWindowsServiceDirect(enabled)
}

// InstallWindowsServiceDirect registers GDriveToolsShareService in SCM (must be elevated).
func InstallWindowsServiceDirect(dataDir string, svcCfg config.ShareServiceConfig) error {
	binPath, err := FindServiceBinary()
	if err != nil {
		return err
	}
	if strings.TrimSpace(dataDir) == "" {
		dataDir = appdir.Dir()
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("SCM bağlantısı kurulamadı: %w", err)
	}
	defer m.Disconnect()

	startType := uint32(mgr.StartManual)
	if svcCfg.AutoStartOnBoot {
		startType = uint32(mgr.StartAutomatic)
	}

	// Check if already installed; if so, stop & replace config cleanly
	if existing, err := m.OpenService(WindowsServiceName); err == nil {
		cfg, cerr := existing.Config()
		if cerr == nil {
			cfg.BinaryPathName = syscall.EscapeArg(binPath) + " run --data-dir " + syscall.EscapeArg(dataDir)
			cfg.StartType = startType
			cfg.DisplayName = windowsServiceDisplayName
			cfg.Description = "GDriveTools 24/7 NCShare background sharing, security, and reporting service"
			_ = existing.UpdateConfig(cfg)
		}
		applyWindowsRecovery(existing, svcCfg)
		_ = existing.Close()
		_ = eventlog.InstallAsEventCreate(WindowsServiceName, eventlog.Error|eventlog.Warning|eventlog.Info)
		return nil
	}

	s, err := m.CreateService(WindowsServiceName, binPath, mgr.Config{
		DisplayName:      windowsServiceDisplayName,
		Description:      "GDriveTools 24/7 NCShare background sharing, security, and reporting service",
		StartType:        startType,
		ErrorControl:     mgr.ErrorNormal,
		DelayedAutoStart: svcCfg.AutoStartOnBoot,
	}, "run", "--data-dir", dataDir)
	if err != nil {
		return fmt.Errorf("Windows servisi oluşturulamadı: %w", err)
	}
	defer s.Close()

	applyWindowsRecovery(s, svcCfg)
	_ = eventlog.InstallAsEventCreate(WindowsServiceName, eventlog.Error|eventlog.Warning|eventlog.Info)
	return nil
}

func applyWindowsRecovery(s *mgr.Service, svcCfg config.ShareServiceConfig) {
	if s == nil {
		return
	}
	if !svcCfg.AutoRestartOnCrash {
		_ = s.ResetRecoveryActions()
		return
	}
	delay := time.Duration(svcCfg.RestartDelaySec) * time.Second
	if delay <= 0 {
		delay = 5 * time.Second
	}
	actions := []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: delay},
		{Type: mgr.ServiceRestart, Delay: delay},
		{Type: mgr.ServiceRestart, Delay: delay * 2},
	}
	_ = s.SetRecoveryActions(actions, 86400)
}

// UninstallWindowsServiceDirect stops and deletes GDriveToolsShareService (must be elevated).
func UninstallWindowsServiceDirect() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()

	s, err := m.OpenService(WindowsServiceName)
	if err != nil {
		return nil
	}
	defer s.Close()

	_, _ = stopAndWaitService(s, 20*time.Second)
	if err := s.Delete(); err != nil {
		return fmt.Errorf("servis silinemedi: %w", err)
	}
	_ = eventlog.Remove(WindowsServiceName)
	return nil
}

// StartWindowsServiceDirect starts GDriveToolsShareService (must be elevated).
func StartWindowsServiceDirect() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()

	s, err := m.OpenService(WindowsServiceName)
	if err != nil {
		return fmt.Errorf("servis bulunamadı (önce kurmalısınız): %w", err)
	}
	defer s.Close()

	if st, qerr := s.Query(); qerr == nil && st.State == svc.Running {
		return nil
	}
	return s.Start()
}

// StopWindowsServiceDirect stops GDriveToolsShareService (must be elevated).
func StopWindowsServiceDirect() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()

	s, err := m.OpenService(WindowsServiceName)
	if err != nil {
		return nil
	}
	defer s.Close()

	_, err = stopAndWaitService(s, 25*time.Second)
	return err
}

// RestartWindowsServiceDirect stops and starts GDriveToolsShareService (must be elevated).
func RestartWindowsServiceDirect() error {
	if err := StopWindowsServiceDirect(); err != nil {
		return err
	}
	return StartWindowsServiceDirect()
}

// SetAutoStartWindowsServiceDirect updates service StartType in SCM (must be elevated).
func SetAutoStartWindowsServiceDirect(enabled bool) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()

	s, err := m.OpenService(WindowsServiceName)
	if err != nil {
		return nil
	}
	defer s.Close()

	cfg, err := s.Config()
	if err != nil {
		return err
	}
	if enabled {
		cfg.StartType = mgr.StartAutomatic
		cfg.DelayedAutoStart = true
	} else {
		cfg.StartType = mgr.StartManual
		cfg.DelayedAutoStart = false
	}
	return s.UpdateConfig(cfg)
}

func stopAndWaitService(s *mgr.Service, timeout time.Duration) (svc.Status, error) {
	st, err := s.Query()
	if err != nil {
		return st, err
	}
	if st.State == svc.Stopped {
		return st, nil
	}
	st, err = s.Control(svc.Stop)
	if err != nil {
		return st, err
	}
	deadline := time.Now().Add(timeout)
	for st.State != svc.Stopped && time.Now().Before(deadline) {
		time.Sleep(300 * time.Millisecond)
		st, err = s.Query()
		if err != nil {
			break
		}
	}
	return st, err
}
