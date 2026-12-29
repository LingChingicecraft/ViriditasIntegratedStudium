//go:build windows

package main

import (
	"fmt"
	"syscall"
	"unsafe"

	"github.com/Zyko0/go-sdl3/sdl"
)

type win32Rect struct {
	Left, Top, Right, Bottom int32
}

var (
	user32Win       = syscall.NewLazyDLL("user32.dll")
	procGetClientRt = user32Win.NewProc("GetClientRect")
)

// win32ClientSize 取窗口客户区的物理像素尺寸（完全不经过 SDL）。
func win32ClientSize(w *sdl.Window) (int32, int32, error) {
	props, err := w.Properties()
	if err != nil {
		return 0, 0, fmt.Errorf("SDL_GetWindowProperties: %w", err)
	}
	hwnd := uintptr(props.PointerProperty(sdl.PROP_WINDOW_WIN32_HWND_POINTER))
	if hwnd == 0 {
		return 0, 0, fmt.Errorf("窗口没有 Win32 HWND 属性")
	}
	var r win32Rect
	ok, _, err := procGetClientRt.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	if ok == 0 {
		return 0, 0, fmt.Errorf("GetClientRect 失败: %v", err)
	}
	return r.Right - r.Left, r.Bottom - r.Top, nil
}
