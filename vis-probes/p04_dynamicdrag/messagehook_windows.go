//go:build windows

package main

import (
	"fmt"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/Zyko0/go-sdl3/sdl"
	"github.com/ebitengine/purego"
)

// Windows 消息号（winuser.h）。
const (
	wmMove          = 0x0003
	wmSize          = 0x0005
	wmPaint         = 0x000F
	wmNcLButtonDown = 0x00A1
	wmEnterSizeMove = 0x0231
	wmExitSizeMove  = 0x0232
)

// msgMessageOffset 是 Win64 下 MSG.message 的偏移：
// HWND hwnd (8) + UINT message (4)。
const msgMessageOffset = 8

var (
	msgHookHandle uintptr
	msgHookPtr    uintptr
	msgTotal      atomic.Int64
	msgSize       atomic.Int64
	msgMove       atomic.Int64
	msgPaint      atomic.Int64
	msgNcDown     atomic.Int64
)

// installMessageHook 复刻 C++ 引擎的 SDL_SetWindowsMessageHook 接线。
//
// go-sdl3 v0.1.4 没有绑定这个函数，所以这里用 syscall.LoadLibrary +
// GetProcAddress 取地址，再用 purego.RegisterFunc 调用；回调用
// syscall.NewCallback 生成 stdcall 函数指针。
func installMessageHook(dllPath string) error {
	lib, err := syscall.LoadLibrary(dllPath)
	if err != nil {
		return fmt.Errorf("LoadLibrary(%q): %w", dllPath, err)
	}
	proc, err := syscall.GetProcAddress(lib, "SDL_SetWindowsMessageHook")
	if err != nil {
		_ = syscall.FreeLibrary(lib)
		return fmt.Errorf("GetProcAddress(SDL_SetWindowsMessageHook): %w", err)
	}
	msgHookHandle = uintptr(lib)

	var setHook func(callback uintptr, userdata uintptr)
	purego.RegisterFunc(&setHook, proc)

	// 回调：userdata 不用；msg 是 MSG*。
	// 参数用 unsafe.Pointer（而不是 uintptr）接收指针，避免 go vet 报
	// “possible misuse of unsafe.Pointer”。
	cb := syscall.NewCallback(func(userdata uintptr, msg unsafe.Pointer) uintptr {
		if msg == nil {
			return 1
		}
		m := *(*uint32)(unsafe.Add(msg, msgMessageOffset))
		msgTotal.Add(1)
		switch m {
		case wmMove:
			msgMove.Add(1)
		case wmSize:
			msgSize.Add(1)
		case wmPaint:
			msgPaint.Add(1)
		case wmNcLButtonDown:
			msgNcDown.Add(1)
		case wmEnterSizeMove:
			if !sizemove.Swap(true) {
				sizemoveEnters.Add(1)
			}
		case wmExitSizeMove:
			if sizemove.Swap(false) {
				sizemoveExits.Add(1)
			}
		}
		return 1 // true：不吞消息
	})
	msgHookPtr = cb
	setHook(cb, 0)
	return nil
}

// postWindowMessage 向窗口投递一条 Win32 消息（仅用于 -simulate 测试路径）。
func postWindowMessage(hwnd uintptr, msg uint32) error {
	user32 := syscall.NewLazyDLL("user32.dll")
	post := user32.NewProc("PostMessageW")
	r, _, err := post.Call(hwnd, uintptr(msg), 0, 0)
	if r == 0 {
		return err
	}
	return nil
}

// windowHWND 取 SDL 窗口的 Win32 HWND（经 SDL_GetWindowProperties）。
func windowHWND(w *sdl.Window) (uintptr, error) {
	props, err := w.Properties()
	if err != nil {
		return 0, err
	}
	p := props.PointerProperty(sdl.PROP_WINDOW_WIN32_HWND_POINTER)
	if p == nil {
		return 0, fmt.Errorf("窗口没有 Win32 HWND 属性")
	}
	return uintptr(p), nil
}

// uninstallMessageHook 卸下钩子并释放库句柄（进程退出前）。
func uninstallMessageHook() {
	if msgHookPtr != 0 {
		if lib := syscall.Handle(msgHookHandle); lib != 0 {
			if proc, err := syscall.GetProcAddress(lib, "SDL_SetWindowsMessageHook"); err == nil {
				var setHook func(callback uintptr, userdata uintptr)
				purego.RegisterFunc(&setHook, proc)
				setHook(0, 0)
			}
		}
		msgHookPtr = 0
	}
	if msgHookHandle != 0 {
		_ = syscall.FreeLibrary(syscall.Handle(msgHookHandle))
		msgHookHandle = 0
	}
}
