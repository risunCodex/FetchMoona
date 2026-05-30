//go:build windows

package ffmpeg

import "os/exec"

// setupProcessGroup is a no-op on Windows.
// Cleanup uses taskkill instead.
func setupProcessGroup(cmd *exec.Cmd) {}
