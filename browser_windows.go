// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"os/exec"
	"syscall"
)

func openBrowser(url string) error {
	c := exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP} // Ctrl+C is meant for ivaldi only
	if err := c.Start(); err != nil {
		return err
	}
	go c.Wait()
	return nil
}
