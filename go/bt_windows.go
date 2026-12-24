// SPDX-License-Identifier: GPL-3.0-only

//go:build windows

package main

import (
	"fmt"
	"syscall"
	"time"
	"unsafe"
)

// 蓝牙 API 在 bthprops.cpl 里导出（与 irprops.cpl 同源），这里用 syscall 直接调用，
// 不引入 CGO / 第三方包。
var (
	modBthprops         = syscall.NewLazyDLL("bthprops.cpl")
	procFindFirstRadio  = modBthprops.NewProc("BluetoothFindFirstRadio")
	procFindRadioClose  = modBthprops.NewProc("BluetoothFindRadioClose")
	procGetRadioInfo    = modBthprops.NewProc("BluetoothGetRadioInfo")
	procFindFirstDevice = modBthprops.NewProc("BluetoothFindFirstDevice")
	procFindNextDevice  = modBthprops.NewProc("BluetoothFindNextDevice")
	procFindDeviceClose = modBthprops.NewProc("BluetoothFindDeviceClose")
)

type btFindRadioParams struct {
	DwSize uint32
}

// BLUETOOTH_RADIO_INFO (bthdef.h), 520 bytes on x64.
type btRadioInfo struct {
	DwSize          uint32
	_               uint32
	Address         uint64
	SzName          [248]uint16
	UlClassofDevice uint32
	LmpSubversion   uint16
	Manufacturer    uint16
}

// BLUETOOTH_DEVICE_INFO (bthdef.h), 560 bytes on x64.
type btDeviceInfo struct {
	DwSize          uint32
	_               uint32
	Address         uint64
	UlClassofDevice uint32
	FConnected      int32
	FRemembered     int32
	FAuthenticated  int32
	StLastSeen      [8]uint16
	StLastUsed      [8]uint16
	SzName          [248]uint16
}

// BLUETOOTH_DEVICE_SEARCH_PARAMS (bthdef.h), 40 bytes on x64.
type btDeviceSearchParams struct {
	DwSize               uint32
	FReturnAuthenticated int32
	FReturnRemembered    int32
	FReturnUnknown       int32
	FReturnConnected     int32
	FIssueInquiry        int32
	CTimeoutMultiplier   uint8
	_                    [7]byte
	HRadio               uintptr
}

func btUTF16ToString(a []uint16) string {
	// 找 NUL 结束
	n := 0
	for n < len(a) && a[n] != 0 {
		n++
	}
	return syscall.UTF16ToString(a[:n])
}

func btFormatAddress(a uint64) string {
	return fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X",
		byte(a>>40), byte(a>>32), byte(a>>24), byte(a>>16), byte(a>>8), byte(a))
}

func filetimeToUnix(st *[8]uint16) int64 {
	// SYSTEMTIME -> FILETIME -> Unix 秒（只用于展示“上次连接/使用”）
	y := int64(st[0])
	mo := int64(st[1])
	d := int64(st[3])
	h := int64(st[5])
	mi := int64(st[6])
	s := int64(st[7])
	if y < 1980 || mo == 0 || d == 0 {
		return 0
	}
	return time.Date(int(y), time.Month(mo), int(d), int(h), int(mi), int(s), 0, time.UTC).Unix()
}

// bleScanSeconds 是一次 BLE 广播监听的时长；与经典查询并行，总耗时取二者较大值。
const bleScanSeconds = 6

// btScanNow 做一次完整的蓝牙发现：经典蓝牙查询（约 5 秒，耳机/音箱/可检测手机）
// 与 BLE 广播监听（约 6 秒，手机互传/米家设备的低功耗广播）并行执行，合并去重后返回。
func btScanNow() btStatus {
	type bleRes struct {
		devs []bleDevice
		err  error
	}
	bleCh := make(chan bleRes, 1)
	go func() {
		devs, err := bleScanNow(bleScanSeconds)
		bleCh <- bleRes{devs, err}
	}()
	st := btScanClassic()
	br := <-bleCh
	mergeBLEDevices(&st, br.devs, br.err)
	sortBTDevices(st.Devices)
	return st
}

// btScanClassic 打开本机蓝牙适配器并做一次有限时长的查询（inquiry 约 5 秒），
// 返回附近可检测到的经典蓝牙设备。
func btScanClassic() btStatus {
	st := btStatus{Supported: true}
	if modBthprops.Load() != nil {
		st.Supported = false
		st.Error = "系统没有 bthprops.cpl，无法使用蓝牙接口"
		return st
	}
	var params btFindRadioParams
	params.DwSize = uint32(unsafe.Sizeof(params))
	var hRadio uintptr
	hFind, _, _ := procFindFirstRadio.Call(uintptr(unsafe.Pointer(&params)), uintptr(unsafe.Pointer(&hRadio)))
	if hFind == 0 {
		st.Error = "未找到蓝牙适配器（蓝牙可能已关闭）"
		return st
	}
	defer procFindRadioClose.Call(hFind)
	if hRadio != 0 {
		defer syscall.CloseHandle(syscall.Handle(hRadio))
	}
	var radio btRadioInfo
	radio.DwSize = uint32(unsafe.Sizeof(radio))
	if r, _, _ := procGetRadioInfo.Call(hRadio, uintptr(unsafe.Pointer(&radio))); r == 0 {
		st.Available = true
		st.Radio = btUTF16ToString(radio.SzName[:])
	} else {
		st.Error = "读取蓝牙适配器信息失败"
		return st
	}

	sp := btDeviceSearchParams{
		DwSize:               uint32(unsafe.Sizeof(btDeviceSearchParams{})),
		FReturnAuthenticated: 1,
		FReturnRemembered:    1,
		FReturnUnknown:       1,
		FReturnConnected:     1,
		FIssueInquiry:        1,
		CTimeoutMultiplier:   4, // 4 * 1.28s ≈ 5 秒查询窗口
		HRadio:               hRadio,
	}
	di := btDeviceInfo{DwSize: uint32(unsafe.Sizeof(btDeviceInfo{}))}
	hDev, _, _ := procFindFirstDevice.Call(uintptr(unsafe.Pointer(&sp)), uintptr(unsafe.Pointer(&di)))
	if hDev == 0 {
		// 没有发现任何设备（也可能是查询被取消）：按空列表成功返回
		st.Devices = []btDevice{}
		return st
	}
	seen := map[string]bool{}
	var list []btDevice
	for {
		name := btUTF16ToString(di.SzName[:])
		addr := btFormatAddress(di.Address)
		if name == "" {
			name = "未命名蓝牙设备"
		}
		if !seen[addr] {
			seen[addr] = true
			bk, bn := detectBrand(name, "")
			list = append(list, btDevice{
				Name: name, Address: addr,
				Connected: di.FConnected != 0, Remembered: di.FRemembered != 0, Authenticated: di.FAuthenticated != 0,
				BrandKey: bk, BrandName: bn,
			})
		}
		di = btDeviceInfo{DwSize: uint32(unsafe.Sizeof(btDeviceInfo{}))}
		ok, _, _ := procFindNextDevice.Call(hDev, uintptr(unsafe.Pointer(&di)))
		if ok == 0 {
			break
		}
	}
	procFindDeviceClose.Call(hDev)
	sortBTDevices(list)
	st.Devices = list
	return st
}
