//go:build windows

package ncommander

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func hideCmdWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
}

func defaultCloudflaredCmdFactory(ctx context.Context, binPath string, args ...string) cloudflaredProcess {
	cmd := exec.CommandContext(ctx, binPath, args...)
	hideCmdWindow(cmd)
	cmd.WaitDelay = 2 * time.Second
	proc := &execCloudflaredProcess{cmd: cmd}
	cmd.Cancel = proc.Kill
	return proc
}

func (e *execCloudflaredProcess) Kill() error {
	if e.cmd == nil {
		return nil
	}
	e.mu.Lock()
	p := e.cmd.Process
	e.mu.Unlock()
	if p == nil {
		return nil
	}
	err := p.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}
