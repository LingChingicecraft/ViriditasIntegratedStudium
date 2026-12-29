//go:build !windows

package main

import "github.com/Zyko0/go-sdl3/sdl"

func isOurWindowForeground(*sdl.Window) (bool, uintptr, uintptr) {
	return false, 0, 0
}
