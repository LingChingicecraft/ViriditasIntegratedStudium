//go:build windows

package main

import (
	"fmt"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

// Windows 消息号（winuser.h）。
const (
	wmImeSetContext       = 0x0281
	wmImeStartComposition = 0x010D
	wmImeComposition      = 0x010F
	wmImeEndComposition   = 0x010E
	wmImeNotify           = 0x0282
	wmImeChar             = 0x0286
	wmImeRequest          = 0x0284
)

// IME 组合串标志（imm.h）。
// 注意：GCS_COMPSTR=0x0008，GCS_RESULTSTR=0x0800；
// 0x0001 是 GCS_COMPREADSTR，0x0008 不是结果串。
const (
	gcsCompStr   = 0x0008
	gcsResultStr = 0x0800
)

// MSG 在 Win64 下的字段偏移：
// HWND hwnd (8) + UINT message (4) + UINT_PTR wParam (8) + LPARAM lParam (8)。
const (
	msgMessageOffset = 8
	msgWParamOffset  = 16
	msgLParamOffset  = 24
)

type imeCounters struct {
	setContext atomic.Int64
	startComp  atomic.Int64
	composition atomic.Int64
	compStr    atomic.Int64
	resultStr  atomic.Int64
	endComp    atomic.Int64
	notify     atomic.Int64
	char       atomic.Int64
	request    atomic.Int64
}

var imeCnt imeCounters

// firstCompositions 记录前若干个 WM_IME_COMPOSITION 的 lParam，便于判断消息是否带标志位。
var firstCompositions [8]uintptr
var firstCompositionsLen atomic.Int64

type imeHookSnapshotT struct {
	SetContext       int64
	StartComp        int64
	Composition      int64
	CompStr          int64
	ResultStr        int64
	EndComp          int64
	Notify           int64
	Char             int64
	Request          int64
	FirstCompositions []uintptr
}

func imeHookSnapshot() imeHookSnapshotT {
	n := int(firstCompositionsLen.Load())
	if n > len(firstCompositions) {
		n = len(firstCompositions)
	}
	out := make([]uintptr, n)
	copy(out, firstCompositions[:n])
	return imeHookSnapshotT{
		SetContext:        imeCnt.setContext.Load(),
		StartComp:         imeCnt.startComp.Load(),
		Composition:       imeCnt.composition.Load(),
		CompStr:           imeCnt.compStr.Load(),
		ResultStr:         imeCnt.resultStr.Load(),
		EndComp:           imeCnt.endComp.Load(),
		Notify:            imeCnt.notify.Load(),
		Char:              imeCnt.char.Load(),
		Request:           imeCnt.request.Load(),
		FirstCompositions: out,
	}
}

var (
	imeHookLib     uintptr
	imeHookCallback uintptr
)

// installIMEHook 用 SDL_SetWindowsMessageHook 统计 WM_IME_* 消息。
// go-sdl3 v0.1.4 没有绑定这个函数，所以这里用 syscall.LoadLibrary +
// GetProcAddress 取地址，再用 purego.RegisterFunc 调用；回调用
// syscall.NewCallback 生成函数指针。
func installIMEHook(dllPath string) error {
	lib, err := syscall.LoadLibrary(dllPath)
	if err != nil {
		return fmt.Errorf("LoadLibrary(%q): %w", dllPath, err)
	}
	proc, err := syscall.GetProcAddress(lib, "SDL_SetWindowsMessageHook")
	if err != nil {
		_ = syscall.FreeLibrary(lib)
		return fmt.Errorf("GetProcAddress(SDL_SetWindowsMessageHook): %w", err)
	}
	imeHookLib = uintptr(lib)

	var setHook func(callback uintptr, userdata uintptr)
	purego.RegisterFunc(&setHook, proc)

	cb := syscall.NewCallback(func(userdata uintptr, msg unsafe.Pointer) uintptr {
		if msg == nil {
			return 1
		}
		m := *(*uint32)(unsafe.Add(msg, msgMessageOffset))
		switch m {
		case wmImeSetContext:
			imeCnt.setContext.Add(1)
		case wmImeStartComposition:
			imeCnt.startComp.Add(1)
		case wmImeComposition:
			imeCnt.composition.Add(1)
			lp := *(*uintptr)(unsafe.Add(msg, msgLParamOffset))
			if lp&gcsCompStr != 0 {
				imeCnt.compStr.Add(1)
			}
			if lp&gcsResultStr != 0 {
				imeCnt.resultStr.Add(1)
			}
			if n := firstCompositionsLen.Load(); n < int64(len(firstCompositions)) {
				firstCompositions[n] = lp
				firstCompositionsLen.Add(1)
			}
		case wmImeEndComposition:
			imeCnt.endComp.Add(1)
		case wmImeNotify:
			imeCnt.notify.Add(1)
		case wmImeChar:
			imeCnt.char.Add(1)
		case wmImeRequest:
			imeCnt.request.Add(1)
		}
		return 1 // true：不吞消息
	})
	imeHookCallback = cb
	setHook(cb, 0)
	return nil
}

// uninstallIMEHook 卸下钩子并释放库句柄（进程退出前）。
func uninstallIMEHook() {
	if imeHookCallback != 0 {
		if lib := syscall.Handle(imeHookLib); lib != 0 {
			if proc, err := syscall.GetProcAddress(lib, "SDL_SetWindowsMessageHook"); err == nil {
				var setHook func(callback uintptr, userdata uintptr)
				purego.RegisterFunc(&setHook, proc)
				setHook(0, 0)
			}
		}
		imeHookCallback = 0
	}
	if imeHookLib != 0 {
		_ = syscall.FreeLibrary(syscall.Handle(imeHookLib))
		imeHookLib = 0
	}
}
