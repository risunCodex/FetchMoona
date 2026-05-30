//go:build !windows

package ffmpeg

import (
	"os/exec"
	"syscall"
)

// setupProcessGroup sets Setpgid so the process and its children
// can be killed as a group on Unix systems.
func setupProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
