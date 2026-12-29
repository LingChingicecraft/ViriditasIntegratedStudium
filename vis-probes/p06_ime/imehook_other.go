//go:build !windows

package main

import "errors"

type imeHookSnapshotT struct {
	SetContext        int64
	StartComp         int64
	Composition       int64
	CompStr           int64
	ResultStr         int64
	EndComp           int64
	Notify            int64
	Char              int64
	Request           int64
	FirstCompositions []uintptr
}

func installIMEHook(string) error {
	return errors.New("SDL_SetWindowsMessageHook 仅在 Windows 可用")
}

func uninstallIMEHook() {}

func imeHookSnapshot() imeHookSnapshotT {
	return imeHookSnapshotT{}
}
