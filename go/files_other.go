//go:build !windows

// SPDX-License-Identifier: GPL-3.0-only
package main

// freeSpace is unknown on this platform; the check is skipped.
func freeSpace(folder string) (uint64, bool) {
	return 0, false
}
