package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gdrive_mirror_wails/pkg/appdir"
	"gdrive_mirror_wails/pkg/config"
	"gdrive_mirror_wails/pkg/shareservice"
)

const ServiceVersion = "3.11.10"

func helperErrorFilePath(dataDir string) string {
	return filepath.Join(dataDir, shareservice.ServiceLogsDirName, "helper-last-error.txt")
}

func clearHelperError(dataDir string) {
	_ = os.Remove(helperErrorFilePath(dataDir))
}

func recordHelperError(dataDir, msg string) {
	p := helperErrorFilePath(dataDir)
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	_ = os.WriteFile(p, []byte(strings.TrimSpace(msg)+"\n"), 0o600)
}

func main() {
	if len(os.Args) < 2 {
		os.Exit(runCommand("run", nil))
	}

	sub := os.Args[1]
	args := os.Args[2:]
	if strings.HasPrefix(sub, "-") {
		// Allow direct flags like `gdrivetools-service --data-dir ...`
		sub = "run"
		args = os.Args[1:]
	}

	os.Exit(runCommand(sub, args))
}

func runCommand(sub string, args []string) int {
	fs := flag.NewFlagSet(sub, flag.ContinueOnError)
	dataDir := fs.String("data-dir", "", "Uygulama veri klasörü yolu")
	autoStart := fs.Bool("autostart", false, "Sistem açılışında otomatik başlat")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(os.Stderr, "Parametre hatası: %v\n", err)
		return 2
	}

	if strings.TrimSpace(*dataDir) != "" {
		appdir.Override(*dataDir)
	}
	resolvedDir := appdir.Dir()

	switch sub {
	case "version":
		fmt.Println(ServiceVersion)
		return 0
	case "status":
		st := shareservice.QueryOSStatus(resolvedDir)
		if client, err := shareservice.NewIPCClientFromDataDir(resolvedDir); err == nil {
			if live, herr := client.Status(nil); herr == nil && live != nil {
				st.Running = live.Running
				st.PID = live.PID
			}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(st)
		return 0
	case "install":
		clearHelperError(resolvedDir)
		cfg, _ := config.LoadConfig()
		svcCfg := cfg.ShareServiceConfigValue()
		if *autoStart {
			svcCfg.AutoStartOnBoot = true
		}
		if err := shareservice.InstallService(resolvedDir, svcCfg); err != nil {
			msg := fmt.Sprintf("Kurulum hatası: %v", err)
			fmt.Fprintln(os.Stderr, msg)
			recordHelperError(resolvedDir, msg)
			return 1
		}
		return 0
	case "uninstall":
		clearHelperError(resolvedDir)
		if err := shareservice.UninstallService(resolvedDir); err != nil {
			msg := fmt.Sprintf("Kaldırma hatası: %v", err)
			fmt.Fprintln(os.Stderr, msg)
			recordHelperError(resolvedDir, msg)
			return 1
		}
		return 0
	case "start":
		clearHelperError(resolvedDir)
		if err := shareservice.StartService(resolvedDir); err != nil {
			msg := fmt.Sprintf("Başlatma hatası: %v", err)
			fmt.Fprintln(os.Stderr, msg)
			recordHelperError(resolvedDir, msg)
			return 1
		}
		return 0
	case "stop":
		clearHelperError(resolvedDir)
		if err := shareservice.StopService(resolvedDir); err != nil {
			msg := fmt.Sprintf("Durdurma hatası: %v", err)
			fmt.Fprintln(os.Stderr, msg)
			recordHelperError(resolvedDir, msg)
			return 1
		}
		return 0
	case "restart":
		clearHelperError(resolvedDir)
		if err := shareservice.RestartService(resolvedDir); err != nil {
			msg := fmt.Sprintf("Yeniden başlatma hatası: %v", err)
			fmt.Fprintln(os.Stderr, msg)
			recordHelperError(resolvedDir, msg)
			return 1
		}
		return 0
	case "set-autostart":
		clearHelperError(resolvedDir)
		val := false
		if fs.NArg() > 0 {
			val = strings.EqualFold(fs.Arg(0), "true") || fs.Arg(0) == "1"
		}
		if err := shareservice.SetAutoStart(resolvedDir, val); err != nil {
			msg := fmt.Sprintf("Otomatik başlatma hatası: %v", err)
			fmt.Fprintln(os.Stderr, msg)
			recordHelperError(resolvedDir, msg)
			return 1
		}
		return 0
	case "run":
		if err := runDaemonProcess(resolvedDir); err != nil {
			fmt.Fprintf(os.Stderr, "Servis çalışma hatası: %v\n", err)
			return 1
		}
		return 0
	default:
		fmt.Fprintf(os.Stderr, "Bilinmeyen alt komut: %s\n", sub)
		return 2
	}
}
