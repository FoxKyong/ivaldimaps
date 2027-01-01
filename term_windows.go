// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"errors"

	"golang.org/x/sys/windows"
)

// escapes makes the console understand escape sequences, and letters in UTF-8.
func escapes(out int) (restore func(), err error) {
	h := windows.Handle(out)
	var mode uint32
	if err := windows.GetConsoleMode(h, &mode); err != nil {
		return nil, err
	}
	if err := windows.SetConsoleMode(h, mode|windows.ENABLE_PROCESSED_OUTPUT|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING); err != nil {
		return nil, errors.New("--terminal needs Windows 10 or newer")
	}
	return func() { windows.SetConsoleMode(h, mode) }, nil
}
