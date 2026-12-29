// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package main

import (
	"os/exec"
	"runtime"
	"syscall"
)

func openBrowser(url string) error {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	c := exec.Command(name, url)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // Ctrl+C is meant for ivaldi, not for the browser
	if err := c.Start(); err != nil {
		return err
	}
	go c.Wait()
	return nil
}
