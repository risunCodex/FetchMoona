//go:build windows

package ytdlp

import (
	"os/exec"
	"syscall"
)

// setProcAttr configures Windows process group creation so the entire process
// tree is killed when the context is cancelled.
func setProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP,
	}
}
