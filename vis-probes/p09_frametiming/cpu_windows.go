//go:build windows

package main

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procGetCurrentProcess = kernel32.NewProc("GetCurrentProcess")
	procGetProcessTimes   = kernel32.NewProc("GetProcessTimes")
)

type filetime struct {
	Low  uint32
	High uint32
}

func (f filetime) value() int64 {
	return int64(f.High)<<32 | int64(f.Low)
}

// processCPUTime 返回当前进程累计的 kernel+user CPU 时间（秒）。
// 用于测量“呼吸循环待机功耗”：两次采样之差 / 墙钟时间 = 进程 CPU 占用比例。
func processCPUTime() (float64, error) {
	h, _, _ := procGetCurrentProcess.Call()
	var creation, exit, kernel, user filetime
	ok, _, err := procGetProcessTimes.Call(
		h,
		uintptr(unsafe.Pointer(&creation)),
		uintptr(unsafe.Pointer(&exit)),
		uintptr(unsafe.Pointer(&kernel)),
		uintptr(unsafe.Pointer(&user)),
	)
	if ok == 0 {
		return 0, fmt.Errorf("GetProcessTimes: %v", err)
	}
	// FILETIME 单位 100ns。
	return float64(kernel.value()+user.value()) / 1e7, nil
}
