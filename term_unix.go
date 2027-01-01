// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package main

// escapes: terminals understand them everywhere but on Windows, where they have to be switched on.
func escapes(int) (restore func(), err error) { return func() {}, nil }
