//go:build !windows

package update

import (
	"os/exec"
	"syscall"
)

// startDetached starts cmd in its own session so it outlives us.
func startDetached(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
