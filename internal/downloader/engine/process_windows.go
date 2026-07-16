//go:build windows

package engine

import (
	"os/exec"
	"syscall"
	"unsafe"
)

// setupProcessGroup is a no-op on Windows.
// Cleanup uses taskkill instead.
func setupProcessGroup(cmd *exec.Cmd) {}

// availableBytes returns available disk space in bytes on Windows
func availableBytes(path string) (int64, error) {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	proc := kernel32.NewProc("GetDiskFreeSpaceExW")

	pathPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}

	var freeBytesAvailable, totalBytes, totalFreeBytes uint64

	ret, _, err := proc.Call(
		uintptr(unsafe.Pointer(pathPtr)),
		uintptr(unsafe.Pointer(&freeBytesAvailable)),
		uintptr(unsafe.Pointer(&totalBytes)),
		uintptr(unsafe.Pointer(&totalFreeBytes)),
	)

	if ret == 0 {
		return 0, err
	}

	return int64(freeBytesAvailable), nil
}
