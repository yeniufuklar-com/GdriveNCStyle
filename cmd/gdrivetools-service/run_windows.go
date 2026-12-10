//go:build windows

package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"

	"gdrive_mirror_wails/pkg/shareservice"
)

type winServiceHandler struct {
	dataDir string
}

func (h *winServiceHandler) Execute(_ []string, r <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	const cmdsAccepted = svc.AcceptStop | svc.AcceptShutdown
	changes <- svc.Status{State: svc.StartPending}

	elog, _ := eventlog.Open(shareservice.WindowsServiceName)
	if elog != nil {
		defer elog.Close()
	}

	d, err := shareservice.NewDaemon(ServiceVersion, h.dataDir)
	if err != nil {
		if elog != nil {
			_ = elog.Error(1, fmt.Sprintf("GDriveToolsShareService başlatılamadı: %v", err))
		}
		changes <- svc.Status{State: svc.Stopped}
		return true, 1
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := d.Start(ctx); err != nil {
		if elog != nil {
			_ = elog.Error(2, fmt.Sprintf("GDriveToolsShareService dinleme hatası: %v", err))
		}
		changes <- svc.Status{State: svc.Stopped}
		return true, 2
	}

	if elog != nil {
		_ = elog.Info(100, "GDriveToolsShareService başlatıldı.")
	}
	changes <- svc.Status{State: svc.Running, Accepts: cmdsAccepted}

loop:
	for c := range r {
		switch c.Cmd {
		case svc.Interrogate:
			changes <- c.CurrentStatus
		case svc.Stop, svc.Shutdown:
			changes <- svc.Status{State: svc.StopPending}
			break loop
		}
	}

	shutCtx, shutCancel := context.WithTimeout(context.Background(), 30*time.Second)
	_ = d.Shutdown(shutCtx)
	shutCancel()

	if elog != nil {
		_ = elog.Info(101, "GDriveToolsShareService durduruldu.")
	}
	changes <- svc.Status{State: svc.Stopped}
	return false, 0
}

func runDaemonProcess(dataDir string) error {
	inService, err := svc.IsWindowsService()
	if err == nil && inService {
		return svc.Run(shareservice.WindowsServiceName, &winServiceHandler{dataDir: dataDir})
	}

	// Interactive console mode (dev/testing)
	d, err := shareservice.NewDaemon(ServiceVersion, dataDir)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := d.Start(ctx); err != nil {
		return err
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	<-sigCh

	shutCtx, shutCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer shutCancel()
	return d.Shutdown(shutCtx)
}
