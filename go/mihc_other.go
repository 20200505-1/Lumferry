//go:build !windows

package main

import (
	"os/exec"
)

func launchMiHCDaemon(exe, dir string) error {
	cmd := exec.Command(exe, "--daemon")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

func mihcCleanupLegacyAutostart() {}

func mihcProcessIsExtractedEngine(pid int) bool { return false }
