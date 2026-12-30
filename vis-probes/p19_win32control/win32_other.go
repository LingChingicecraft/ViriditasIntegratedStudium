//go:build !windows

// 非 Windows 桩：纯 Win32 对照只在 Windows 上有意义。
package main

import (
	"errors"
	"time"
)

func runWin32Control(time.Duration, time.Duration, time.Duration) ([]phaseResult, error) {
	return nil, errors.New("纯 Win32 对照仅在 Windows 可用")
}
