//go:build linux

package shareservice

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/fsutil"
)

const systemUnitPath = "/etc/systemd/system/" + LinuxUnitName

// SystemdUnitOptions parameterizes systemd unit file rendering.
type SystemdUnitOptions struct {
	BinaryPath      string
	DataDir         string
	User            string
	Group           string
	RestartOnCrash  bool
	RestartDelaySec int
	DrainTimeoutSec int
	IsSystem        bool
}

func systemdEscapeArg(s string) string {
	// Systemd ExecStart quoting: wrap in double quotes and escape backslash, double-quote, and %.
	esc := strings.ReplaceAll(s, `\`, `\\`)
	esc = strings.ReplaceAll(esc, `"`, `\"`)
	esc = strings.ReplaceAll(esc, `%`, `%%`)
	return `"` + esc + `"`
}

// RenderSystemdUnit produces a hardened systemd unit file for gdrivetools-share.service.
func RenderSystemdUnit(opts SystemdUnitOptions) string {
	delay := opts.RestartDelaySec
	if delay <= 0 {
		delay = 5
	}
	stopSec := opts.DrainTimeoutSec + 5
	if stopSec < 10 {
		stopSec = 20
	}
	restartPolicy := "no"
	if opts.RestartOnCrash {
		restartPolicy = "on-failure"
	}

	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=GDriveTools 24/7 Share Service (NCShare)\n")
	b.WriteString("After=network-online.target\n")
	b.WriteString("Wants=network-online.target\n")
	if opts.RestartOnCrash {
		b.WriteString("StartLimitIntervalSec=120\n")
		b.WriteString("StartLimitBurst=5\n")
	}
	b.WriteString("\n[Service]\n")
	b.WriteString("Type=simple\n")
	if opts.IsSystem && strings.TrimSpace(opts.User) != "" {
		b.WriteString("User=" + strings.TrimSpace(opts.User) + "\n")
		if strings.TrimSpace(opts.Group) != "" {
			b.WriteString("Group=" + strings.TrimSpace(opts.Group) + "\n")
		}
	}
	b.WriteString(fmt.Sprintf("ExecStart=%s run --data-dir %s\n",
		systemdEscapeArg(opts.BinaryPath),
		systemdEscapeArg(opts.DataDir)))
	b.WriteString("ExecReload=/bin/kill -HUP $MAINPID\n")
	b.WriteString("Restart=" + restartPolicy + "\n")
	b.WriteString(fmt.Sprintf("RestartSec=%ds\n", delay))
	b.WriteString(fmt.Sprintf("TimeoutStopSec=%ds\n", stopSec))
	b.WriteString("NoNewPrivileges=true\n")
	b.WriteString("PrivateTmp=true\n")
	b.WriteString("\n[Install]\n")
	if opts.IsSystem {
		b.WriteString("WantedBy=multi-user.target\n")
	} else {
		b.WriteString("WantedBy=default.target\n")
	}
	return b.String()
}

func userSystemdDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "systemd", "user"), nil
}

func userUnitPath() (string, error) {
	dir, err := userSystemdDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, LinuxUnitName), nil
}

func runCmd(name string, args ...string) (string, error) {
	var out bytes.Buffer
	cmd := exec.Command(name, args...)
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
}

func systemdUserAvailable() bool {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return false
	}
	_, err := runCmd("systemctl", "--user", "show-environment")
	return err == nil
}

func systemUnitExists() bool {
	_, err := os.Stat(systemUnitPath)
	return err == nil
}

func userUnitExists() bool {
	p, err := userUnitPath()
	if err != nil {
		return false
	}
	_, err = os.Stat(p)
	return err == nil
}

func currentUsername() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return os.Getenv("USER")
}

func currentGroupName() string {
	if u, err := user.Current(); err == nil && u.Gid != "" {
		if grp, gerr := user.LookupGroupId(u.Gid); gerr == nil && grp.Name != "" {
			return grp.Name
		}
	}
	return ""
}

// QueryOSStatus inspects systemd user/system unit registration and active state.
func QueryOSStatus(_ string) OSStatus {
	st := OSStatus{ServiceScope: "systemd-user"}

	if systemUnitExists() && !userUnitExists() {
		st.ServiceScope = "systemd-system"
		st.Installed = true
		if out, err := runCmd("systemctl", "is-active", LinuxUnitName); err == nil && out == "active" {
			st.Running = true
		}
		if out, err := runCmd("systemctl", "is-enabled", LinuxUnitName); err == nil && out == "enabled" {
			st.AutoStartEnabled = true
		}
		if out, err := runCmd("systemctl", "show", "-p", "MainPID", "--value", LinuxUnitName); err == nil {
			if pid, perr := strconv.Atoi(strings.TrimSpace(out)); perr == nil && pid > 0 {
				st.PID = pid
			}
		}
		return st
	}

	if userUnitExists() {
		st.ServiceScope = "systemd-user"
		st.Installed = true
		if out, err := runCmd("systemctl", "--user", "is-active", LinuxUnitName); err == nil && out == "active" {
			st.Running = true
		}
		if out, err := runCmd("systemctl", "--user", "is-enabled", LinuxUnitName); err == nil && out == "enabled" {
			st.AutoStartEnabled = true
		}
		if out, err := runCmd("systemctl", "--user", "show", "-p", "MainPID", "--value", LinuxUnitName); err == nil {
			if pid, perr := strconv.Atoi(strings.TrimSpace(out)); perr == nil && pid > 0 {
				st.PID = pid
			}
		}
		return st
	}

	if !systemdUserAvailable() {
		st.ServiceScope = "systemd-system"
	}
	return st
}

// InstallService writes the systemd unit and configures autostart + linger.
func InstallService(dataDir string, svcCfg config.ShareServiceConfig) error {
	binPath, err := FindServiceBinary()
	if err != nil {
		return err
	}
	if strings.TrimSpace(dataDir) == "" {
		dataDir = appdir.Dir()
	}

	if systemdUserAvailable() {
		unitPath, err := userUnitPath()
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(unitPath), 0o755); err != nil {
			return err
		}
		unitContent := RenderSystemdUnit(SystemdUnitOptions{
			BinaryPath:      binPath,
			DataDir:         dataDir,
			RestartOnCrash:  svcCfg.AutoRestartOnCrash,
			RestartDelaySec: svcCfg.RestartDelaySec,
			DrainTimeoutSec: svcCfg.GracefulDrainSec,
			IsSystem:        false,
		})
		if err := fsutil.WriteFileAtomic(unitPath, []byte(unitContent), 0o644); err != nil {
			return err
		}
		if out, err := runCmd("systemctl", "--user", "daemon-reload"); err != nil {
			return fmt.Errorf("systemctl --user daemon-reload başarısız: %v (%s)", err, out)
		}
		if svcCfg.AutoStartOnBoot {
			if out, err := runCmd("systemctl", "--user", "enable", LinuxUnitName); err != nil {
				return fmt.Errorf("servis otomatik başlatma etkinleştirilemedi: %v (%s)", err, out)
			}
			if uname := currentUsername(); uname != "" {
				_, _ = runCmd("loginctl", "enable-linger", uname)
			}
		} else {
			_, _ = runCmd("systemctl", "--user", "disable", LinuxUnitName)
		}
		return nil
	}

	// Fallback: system systemd unit via pkexec
	unitContent := RenderSystemdUnit(SystemdUnitOptions{
		BinaryPath:      binPath,
		DataDir:         dataDir,
		User:            currentUsername(),
		Group:           currentGroupName(),
		RestartOnCrash:  svcCfg.AutoRestartOnCrash,
		RestartDelaySec: svcCfg.RestartDelaySec,
		DrainTimeoutSec: svcCfg.GracefulDrainSec,
		IsSystem:        true,
	})
	tmpFile, err := os.CreateTemp("", "gdrivetools-unit-*.service")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	_, _ = tmpFile.WriteString(unitContent)
	_ = tmpFile.Close()
	defer os.Remove(tmpPath)

	enableCmd := "disable"
	if svcCfg.AutoStartOnBoot {
		enableCmd = "enable"
	}
	script := fmt.Sprintf("install -m 644 %q %q && systemctl daemon-reload && systemctl %s %s",
		tmpPath, systemUnitPath, enableCmd, LinuxUnitName)
	if out, err := runCmd("pkexec", "sh", "-c", script); err != nil {
		return fmt.Errorf("sistem servisi kurulamadı (pkexec): %v (%s)", err, out)
	}
	return nil
}

// UninstallService stops, disables, and removes the systemd unit.
func UninstallService(_ string) error {
	if userUnitExists() {
		_, _ = runCmd("systemctl", "--user", "stop", LinuxUnitName)
		_, _ = runCmd("systemctl", "--user", "disable", LinuxUnitName)
		if unitPath, err := userUnitPath(); err == nil {
			_ = os.Remove(unitPath)
		}
		_, _ = runCmd("systemctl", "--user", "daemon-reload")
		return nil
	}
	if systemUnitExists() {
		script := fmt.Sprintf("systemctl stop %s || true; systemctl disable %s || true; rm -f %q; systemctl daemon-reload",
			LinuxUnitName, LinuxUnitName, systemUnitPath)
		if out, err := runCmd("pkexec", "sh", "-c", script); err != nil {
			return fmt.Errorf("sistem servisi kaldırılamadı: %v (%s)", err, out)
		}
	}
	return nil
}

// StartService starts the installed systemd service.
func StartService(_ string) error {
	if systemUnitExists() && !userUnitExists() {
		if out, err := runCmd("pkexec", "systemctl", "start", LinuxUnitName); err != nil {
			return fmt.Errorf("servis başlatılamadı: %v (%s)", err, out)
		}
		return nil
	}
	if out, err := runCmd("systemctl", "--user", "start", LinuxUnitName); err != nil {
		return fmt.Errorf("servis başlatılamadı: %v (%s)", err, out)
	}
	return nil
}

// StopService stops the running systemd service.
func StopService(_ string) error {
	if systemUnitExists() && !userUnitExists() {
		if out, err := runCmd("pkexec", "systemctl", "stop", LinuxUnitName); err != nil {
			return fmt.Errorf("servis durdurulamadı: %v (%s)", err, out)
		}
		return nil
	}
	if out, err := runCmd("systemctl", "--user", "stop", LinuxUnitName); err != nil {
		return fmt.Errorf("servis durdurulamadı: %v (%s)", err, out)
	}
	return nil
}

// RestartService restarts the systemd service.
func RestartService(_ string) error {
	if systemUnitExists() && !userUnitExists() {
		if out, err := runCmd("pkexec", "systemctl", "restart", LinuxUnitName); err != nil {
			return fmt.Errorf("servis yeniden başlatılamadı: %v (%s)", err, out)
		}
		return nil
	}
	if out, err := runCmd("systemctl", "--user", "restart", LinuxUnitName); err != nil {
		return fmt.Errorf("servis yeniden başlatılamadı: %v (%s)", err, out)
	}
	return nil
}

// SetAutoStart updates boot autostart and linger settings.
func SetAutoStart(_ string, enabled bool) error {
	if systemUnitExists() && !userUnitExists() {
		action := "disable"
		if enabled {
			action = "enable"
		}
		if out, err := runCmd("pkexec", "systemctl", action, LinuxUnitName); err != nil {
			return fmt.Errorf("otomatik başlatma güncellenemedi: %v (%s)", err, out)
		}
		return nil
	}
	if !userUnitExists() {
		return nil
	}
	if enabled {
		if out, err := runCmd("systemctl", "--user", "enable", LinuxUnitName); err != nil {
			return fmt.Errorf("otomatik başlatma etkinleştirilemedi: %v (%s)", err, out)
		}
		if uname := currentUsername(); uname != "" {
			_, _ = runCmd("loginctl", "enable-linger", uname)
		}
		return nil
	}
	if out, err := runCmd("systemctl", "--user", "disable", LinuxUnitName); err != nil {
		return fmt.Errorf("otomatik başlatma kapatılamadı: %v (%s)", err, out)
	}
	return nil
}
