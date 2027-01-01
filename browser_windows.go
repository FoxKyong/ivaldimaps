// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"os/exec"
	"syscall"
	"unsafe"
)

func startApart(name string, args ...string) error {
	c := exec.Command(name, args...)
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP} // Ctrl+C is meant for ivaldi only
	if err := c.Start(); err != nil {
		return err
	}
	go c.Wait()
	return nil
}

func openBrowser(url string) error { return startApart("rundll32", "url.dll,FileProtocolHandler", url) }

func openFolder(path string) error { return startApart("explorer", path) }

// hideConsole closes the black window that Windows opens when the program is started with a double click. A console
// that other programs use, too, such as the shell in which ivaldi was started, stays.
func hideConsole() {
	kernel := syscall.NewLazyDLL("kernel32.dll")
	var ids [2]uint32
	if n, _, _ := kernel.NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&ids[0])), 2); n == 1 {
		kernel.NewProc("FreeConsole").Call()
	}
}
