//go:build windows

package main

import (
	"syscall"

	"github.com/Zyko0/go-sdl3/sdl"
)

var (
	user32Focus         = syscall.NewLazyDLL("user32.dll")
	procGetForegroundWn = user32Focus.NewProc("GetForegroundWindow")
)

// isOurWindowForeground 返回当前前台窗口是否就是 SDL 窗口，以及两个 HWND。
func isOurWindowForeground(w *sdl.Window) (bool, uintptr, uintptr) {
	props, err := w.Properties()
	if err != nil {
		return false, 0, 0
	}
	hwnd := uintptr(props.PointerProperty(sdl.PROP_WINDOW_WIN32_HWND_POINTER))
	fg, _, _ := procGetForegroundWn.Call()
	return fg == hwnd, fg, hwnd
}
