// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

func diskOf(folder string) (free int64, disk string) {
	p, err := syscall.UTF16PtrFromString(folder)
	if err != nil {
		return 0, ""
	}
	var n uint64
	if ok, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW").Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&n)), 0, 0); ok == 0 {
		return 0, ""
	}
	return int64(n), strings.ToUpper(filepath.VolumeName(folder))
}
