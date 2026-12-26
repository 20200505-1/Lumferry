// SPDX-License-Identifier: GPL-3.0-only

//go:build !windows

package main

import "errors"

func hotspotPlatformStart(ssid, pass string) (hotspotStartInfo, error) {
	return hotspotStartInfo{}, errors.New("临时专属通道仅支持 Windows")
}

func hotspotPlatformStop(prevSsid, prevPass, prevBand, prevAuth string) error {
	return nil
}

func hotspotPlatformCleanup() bool { return false }
