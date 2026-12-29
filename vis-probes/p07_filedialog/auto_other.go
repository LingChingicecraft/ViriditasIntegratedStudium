//go:build !windows

package main

import "errors"

type childInfo struct {
	hwnd  uintptr
	class string
	text  string
}

func (c childInfo) desc() string { return "" }

func initSDLError(string) {}

func sdlError() string { return "" }

func findTopLevelDialog(uint32) uintptr { return 0 }

func describeWindow(uintptr) string { return "" }

func listChildWindows(uintptr, int) []childInfo { return nil }

func acceptDialog(uintptr) string { return "非 Windows：不支持自动确认" }

func closeDialog(uintptr) error { return errors.New("非 Windows：不支持") }
