//go:build linux

package updater

import (
	"os/exec"
	"syscall"
)

func detachAndStart(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}
