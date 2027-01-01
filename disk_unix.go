// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package main

import (
	"fmt"
	"syscall"
)

func diskOf(folder string) (free int64, disk string) {
	var s syscall.Statfs_t
	var f syscall.Stat_t
	if syscall.Statfs(folder, &s) != nil || syscall.Stat(folder, &f) != nil {
		return 0, ""
	}
	return int64(s.Bavail) * int64(s.Bsize), fmt.Sprint(f.Dev)
}
