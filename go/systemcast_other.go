// SPDX-License-Identifier: GPL-3.0-only
//
// systemcast_other.go: 非 Windows 平台的占位（系统无线投屏仅 Windows 支持）。

//go:build !windows

package main

import "errors"

func sysCastProbeStatic() sysCastStaticInfo {
	return sysCastStaticInfo{Reason: "自研系统级无线投屏仅支持 Windows 电脑"}
}

func sysCastReceiverRunning() bool { return false }

func sysCastLaunchReceiver() error {
	return errors.New("系统级无线投屏仅支持 Windows 电脑")
}

func sysCastStopReceiver() error { return nil }

func sysCastOpenProjectionSettings() error {
	return errors.New("系统级无线投屏仅支持 Windows 电脑")
}
