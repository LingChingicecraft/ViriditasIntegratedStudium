//go:build !windows

// 非 Windows 桩：多窗口探针当前只验证 Windows（设计文档 §3 平台策略）。
// 保持类型/签名一致，保证交叉编译能通过（F2 握手）。
package main

import (
	"errors"

	"github.com/Zyko0/go-sdl3/sdl"
)

func installMessageHook(string) error { return errors.New("仅在 Windows 可用") }
func uninstallMessageHook()           {}
func hookCounts(uintptr) (int, int)   { return 0, 0 }
func postWindowMessage(uintptr, uint32) error {
	return errors.New("仅在 Windows 可用")
}
func windowHWND(*sdl.Window) (uintptr, error) { return 0, errors.New("仅在 Windows 可用") }
func processCPUTime() (float64, error)        { return 0, errors.New("仅在 Windows 可用") }
func sampleThreadCPU() ([]threadCPU, error)   { return nil, errors.New("仅在 Windows 可用") }
func currentThreadID() uint32                 { return 0 }
