//go:build !windows

package ytdlp

import "os/exec"

// setProcAttr is a no-op on non-Windows platforms.
// On Unix, exec.CommandContext sends SIGKILL which is sufficient.
func setProcAttr(cmd *exec.Cmd) {
	// no-op
}
