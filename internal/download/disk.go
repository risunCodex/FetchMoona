package download

import (
	"fmt"
)

// DiskSpaceChecker checks available disk space on a given path
type DiskSpaceChecker interface {
	GetAvailableSpace(path string) (int64, error)
}

// DefaultDiskSpaceChecker implements cross-platform disk space checking
type DefaultDiskSpaceChecker struct{}

// GetAvailableSpace returns the number of available bytes on the filesystem containing the given path
// Platform-specific implementation is in disk_windows.go and disk_unix.go
func (d *DefaultDiskSpaceChecker) GetAvailableSpace(path string) (int64, error) {
	return availableBytes(path)
}

// FormatBytes formats bytes into human-readable format
func FormatBytes(bytes uint64) string {
	const (
		KB = 1024
		MB = KB * 1024
		GB = MB * 1024
		TB = GB * 1024
	)

	switch {
	case bytes >= TB:
		return fmt.Sprintf("%.2f TB", float64(bytes)/float64(TB))
	case bytes >= GB:
		return fmt.Sprintf("%.2f GB", float64(bytes)/float64(GB))
	case bytes >= MB:
		return fmt.Sprintf("%.2f MB", float64(bytes)/float64(MB))
	case bytes >= KB:
		return fmt.Sprintf("%.2f KB", float64(bytes)/float64(KB))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

// GBToBytes converts gigabytes to bytes
func GBToBytes(gb int) uint64 {
	return uint64(gb) * 1024 * 1024 * 1024
}
