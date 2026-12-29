//go:build !windows

package main

import (
	"errors"
	"sync/atomic"

	"github.com/Zyko0/go-sdl3/sdl"
)

var (
	msgTotal  atomic.Int64
	msgSize   atomic.Int64
	msgMove   atomic.Int64
	msgPaint  atomic.Int64
	msgNcDown atomic.Int64
)

func installMessageHook(string) error {
	return errors.New("SDL_SetWindowsMessageHook 仅在 Windows 可用")
}

func uninstallMessageHook() {}

func postWindowMessage(uintptr, uint32) error {
	return errors.New("PostMessage 仅在 Windows 可用")
}

func windowHWND(*sdl.Window) (uintptr, error) {
	return 0, errors.New("HWND 仅在 Windows 可用")
}
