// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"fmt"
	"sync"
	"time"
)

// Messages and progress go to the terminal; the page of the graphical interface can listen, too.

var start = time.Now()

type listener struct {
	line func(text string)
	step func(name string, done, total int64) // may come from several goroutines, often
}

var ears struct {
	sync.RWMutex
	listener
}

func listen(l listener) {
	ears.Lock()
	defer ears.Unlock()
	ears.listener = l
}

func say(format string, a ...any) {
	text := fmt.Sprintf(format, a...)
	fmt.Printf("[%6.1f s] %s\n", time.Since(start).Seconds(), text)
	ears.RLock()
	defer ears.RUnlock()
	if ears.line != nil {
		ears.line(text)
	}
}

// advance tells how far a part of the work is.
func advance(name string, done, total int64) {
	ears.RLock()
	defer ears.RUnlock()
	if ears.step != nil {
		ears.step(name, done, total)
	}
}
