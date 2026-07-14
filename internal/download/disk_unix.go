//go:build !windows
// +build !windows

package download

import (
	"syscall"
)

// availableBytes uses syscall.Statfs to get available disk space on Unix systems
func availableBytes(path string) (int64, error) {
	var stat syscall.Statfs_t
	
	err := syscall.Statfs(path, &stat)
	if err != nil {
		return 0, err
	}
	
	// Available bytes = available blocks * block size
	// Bavail is the number of free blocks available to unprivileged users
	return int64(stat.Bavail) * int64(stat.Bsize), nil
}
