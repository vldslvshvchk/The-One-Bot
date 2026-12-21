//go:build !linux

package updater

import "os/exec"

func detachAndStart(cmd *exec.Cmd) error {
	return cmd.Start()
}
