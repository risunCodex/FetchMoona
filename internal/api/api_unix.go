//go:build !windows

package api

func diskUsage(path string) (uint64, uint64) {
	return 0, 0
}

func memoryStatus() (uint64, uint64) {
	return 0, 0
}
