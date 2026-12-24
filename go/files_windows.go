//go:build windows

// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"syscall"
	"unsafe"
)

var (
	kernel32Proc            = syscall.NewLazyDLL("kernel32.dll")
	getDiskFreeSpaceExWProc = kernel32Proc.NewProc("GetDiskFreeSpaceExW")
)

// freeSpace reports the free bytes available to the current user in folder.
func freeSpace(folder string) (uint64, bool) {
	wide, err := syscall.UTF16PtrFromString(folder)
	if err != nil {
		return 0, false
	}
	var free uint64
	r1, _, _ := getDiskFreeSpaceExWProc.Call(
		uintptr(unsafe.Pointer(wide)),
		uintptr(unsafe.Pointer(&free)),
		0, 0,
	)
	return free, r1 != 0
}
