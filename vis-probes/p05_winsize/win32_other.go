//go:build !windows

package main

import (
	"fmt"

	"github.com/Zyko0/go-sdl3/sdl"
)

func win32ClientSize(*sdl.Window) (int32, int32, error) {
	return 0, 0, fmt.Errorf("Win32 GetClientRect 仅在 Windows 可用")
}
