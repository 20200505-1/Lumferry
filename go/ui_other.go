// SPDX-License-Identifier: GPL-3.0-only

//go:build !windows

package main

import (
	"os/exec"
	"runtime"
)

func hideOwnConsoleWhenDoubleClicked() {}

// openBrowser opens url with the system's default browser.
func openBrowser(url string) error {
	cmd := "xdg-open"
	if runtime.GOOS == "darwin" {
		cmd = "open"
	}
	return exec.Command(cmd, url).Start()
}
