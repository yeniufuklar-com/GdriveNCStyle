//go:build !windows

package ncommander

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func hideCmdWindow(_ *exec.Cmd) {}

func defaultCloudflaredCmdFactory(ctx context.Context, binPath string, args ...string) cloudflaredProcess {
	cmd := exec.CommandContext(ctx, binPath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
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
	waitCalled := e.waitCalled
	p := e.cmd.Process
	if p == nil {
		e.mu.Unlock()
		return nil
	}
	if !waitCalled && p.Pid > 0 {
		// Process has not been waited/reaped yet, so -p.Pid cannot be recycled.
		_ = syscall.Kill(-p.Pid, syscall.SIGKILL)
	}
	e.mu.Unlock()
	err := p.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}
