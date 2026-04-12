//go:build windows

package api

import (
	"syscall"
	"unsafe"
)

func diskUsage(path string) (uint64, uint64) {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	proc := kernel32.NewProc("GetDiskFreeSpaceExW")
	var freeBytesAvailable, totalNumberOfBytes, totalNumberOfFreeBytes uint64
	ptr, _ := syscall.UTF16PtrFromString(path)
	r1, _, _ := proc.Call(uintptr(unsafe.Pointer(ptr)), uintptr(unsafe.Pointer(&freeBytesAvailable)), uintptr(unsafe.Pointer(&totalNumberOfBytes)), uintptr(unsafe.Pointer(&totalNumberOfFreeBytes)))
	if r1 == 0 {
		return 0, 0
	}
	return totalNumberOfBytes, totalNumberOfFreeBytes
}

func memoryStatus() (uint64, uint64) {
	type memoryStatusEx struct {
		dwLength                uint32
		dwMemoryLoad            uint32
		ullTotalPhys            uint64
		ullAvailPhys            uint64
		ullTotalPageFile        uint64
		ullAvailPageFile        uint64
		ullTotalVirtual         uint64
		ullAvailVirtual         uint64
		ullAvailExtendedVirtual uint64
	}
	stat := memoryStatusEx{dwLength: uint32(unsafe.Sizeof(memoryStatusEx{}))}
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	proc := kernel32.NewProc("GlobalMemoryStatusEx")
	r1, _, _ := proc.Call(uintptr(unsafe.Pointer(&stat)))
	if r1 == 0 {
		return 0, 0
	}
	return stat.ullTotalPhys, stat.ullAvailPhys
}
