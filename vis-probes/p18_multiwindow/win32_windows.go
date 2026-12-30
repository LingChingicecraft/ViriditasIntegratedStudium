//go:build windows

// Windows 侧：消息钩子（按 HWND 计数）、PostMessage、HWND 获取、进程 CPU 时间。
// 全部是 Win32 知识，探针自己实现，不 import VIS（探针制度）。
package main

import (
	"fmt"
	"os"
	"sync"
	"syscall"
	"unsafe"

	"github.com/Zyko0/go-sdl3/sdl"
	"github.com/ebitengine/purego"
)

// Windows 消息号（winuser.h）。
const (
	wmClose         = 0x0010
	wmEnterSizeMove = 0x0231
	wmExitSizeMove  = 0x0232
)

// msgMessageOffset 是 Win64 下 MSG.message 的偏移：HWND hwnd (8) + UINT message (4)。
const msgMessageOffset = 8

// msgHWNDOffset 是 Win64 下 MSG.hwnd 的偏移（结构体第一个字段）。
const msgHWNDOffset = 0

var (
	msgHookHandle uintptr
	msgHookPtr    uintptr

	// hookMu 保护按 HWND 计数的 map：回调在消息线程，读取在主线程。
	hookMu sync.Mutex
	// hookStats 记录每个 HWND 的进入/退出次数。
	hookStats = map[uintptr]*sizemoveCounts{}
)

type sizemoveCounts struct {
	enter int
	exit  int
}

// installMessageHook 安装 SDL_SetWindowsMessageHook，按 HWND 统计拖拽进出。
//
// go-sdl3 v0.1.4 没有绑定这个函数，所以用 syscall + purego 自绑（同 A2b）。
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

	cb := syscall.NewCallback(func(userdata uintptr, msg unsafe.Pointer) uintptr {
		if msg == nil {
			return 1
		}
		m := *(*uint32)(unsafe.Add(msg, msgMessageOffset))
		hwnd := *(*uintptr)(unsafe.Add(msg, msgHWNDOffset))
		if m == wmEnterSizeMove || m == wmExitSizeMove {
			hookMu.Lock()
			c := hookStats[hwnd]
			if c == nil {
				c = &sizemoveCounts{}
				hookStats[hwnd] = c
			}
			if m == wmEnterSizeMove {
				c.enter++
			} else {
				c.exit++
			}
			hookMu.Unlock()
		}
		return 1 // 不吞消息
	})
	msgHookPtr = cb
	setHook(cb, 0)
	return nil
}

// uninstallMessageHook 卸下钩子并释放库句柄。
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

// hookCounts 返回某个 HWND 的进入/退出次数。
func hookCounts(hwnd uintptr) (enter, exit int) {
	hookMu.Lock()
	defer hookMu.Unlock()
	if c := hookStats[hwnd]; c != nil {
		return c.enter, c.exit
	}
	return 0, 0
}

// postWindowMessage 向窗口投递一条 Win32 消息。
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

// ---------- 进程 CPU 时间（与 B2 同口径） ----------

var (
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procGetCurrentProcess  = kernel32.NewProc("GetCurrentProcess")
	procGetProcessTimes    = kernel32.NewProc("GetProcessTimes")
	procGetCurrentThreadID = kernel32.NewProc("GetCurrentThreadId")

	// 线程 CPU 采样（定位空闲期是谁在烧 CPU）。
	procCreateToolhelp32Snapshot = kernel32.NewProc("CreateToolhelp32Snapshot")
	procThread32First            = kernel32.NewProc("Thread32First")
	procThread32Next             = kernel32.NewProc("Thread32Next")
	procOpenThread               = kernel32.NewProc("OpenThread")
	procGetThreadTimes           = kernel32.NewProc("GetThreadTimes")
	procGetThreadDescription     = kernel32.NewProc("GetThreadDescription")
	procLocalFree                = kernel32.NewProc("LocalFree")
)

type filetime struct {
	Low  uint32
	High uint32
}

func (f filetime) value() int64 {
	return int64(f.High)<<32 | int64(f.Low)
}

// processCPUTime 返回当前进程累计的 kernel+user CPU 时间（秒）。
func processCPUTime() (float64, error) {
	h, _, _ := procGetCurrentProcess.Call()
	var creation, exit, kernel, user filetime
	ok, _, err := procGetProcessTimes.Call(
		h,
		uintptr(unsafe.Pointer(&creation)),
		uintptr(unsafe.Pointer(&exit)),
		uintptr(unsafe.Pointer(&kernel)),
		uintptr(unsafe.Pointer(&user)),
	)
	if ok == 0 {
		return 0, fmt.Errorf("GetProcessTimes: %v", err)
	}
	return float64(kernel.value()+user.value()) / 1e7, nil
}

// currentThreadID 返回当前线程的操作系统线程 ID。
func currentThreadID() uint32 {
	id, _, _ := procGetCurrentThreadID.Call()
	return uint32(id)
}

// ---------- 线程 CPU 采样（空闲期 CPU 归因） ----------

// threadEntry32 是 THREADENTRY32 的 Win64 布局（7 个 32 位字段 = 28 字节）。
type threadEntry32 struct {
	Size           uint32
	Usage          uint32
	ThreadID       uint32
	OwnerProcessID uint32
	BasePri        int32
	DeltaPri       int32
	Flags          uint32
}

// sampleThreadCPU 返回当前进程每个线程的累计 CPU（kernel+user，秒）与线程名。
//
// 用途：空闲期事件=0、帧=0 时，如果进程 CPU 仍不为 0，就看是哪个线程在跑。
// GetThreadDescription 在 Win10 1607+ 可用；取不到名字时返回空串，不影响采样。
func sampleThreadCPU() ([]threadCPU, error) {
	const th32csSnapThread = 0x00000004
	const threadQueryInformation = 0x0040
	const threadQueryLimitedInformation = 0x0800

	snap, _, err := procCreateToolhelp32Snapshot.Call(th32csSnapThread, 0)
	if snap == 0 || snap == uintptr(syscall.InvalidHandle) {
		return nil, fmt.Errorf("CreateToolhelp32Snapshot: %v", err)
	}
	defer syscall.CloseHandle(syscall.Handle(snap))

	var te threadEntry32
	te.Size = uint32(unsafe.Sizeof(te))
	ok, _, err := procThread32First.Call(snap, uintptr(unsafe.Pointer(&te)))
	if ok == 0 {
		return nil, fmt.Errorf("Thread32First: %v", err)
	}
	pid := uint32(os.Getpid())
	var out []threadCPU
	for ok != 0 {
		if te.OwnerProcessID == pid {
			h, _, _ := procOpenThread.Call(
				threadQueryInformation|threadQueryLimitedInformation, 0, uintptr(te.ThreadID))
			if h != 0 {
				cpu, _ := threadCPUTime(h)
				out = append(out, threadCPU{tid: te.ThreadID, cpu: cpu, name: threadName(h)})
				_ = syscall.CloseHandle(syscall.Handle(h))
			}
		}
		te.Size = uint32(unsafe.Sizeof(te))
		ok, _, _ = procThread32Next.Call(snap, uintptr(unsafe.Pointer(&te)))
	}
	return out, nil
}

// threadCPUTime 返回单个线程累计的 kernel+user CPU（秒）。
func threadCPUTime(h uintptr) (float64, error) {
	var creation, exit, kernel, user filetime
	ok, _, err := procGetThreadTimes.Call(
		h,
		uintptr(unsafe.Pointer(&creation)),
		uintptr(unsafe.Pointer(&exit)),
		uintptr(unsafe.Pointer(&kernel)),
		uintptr(unsafe.Pointer(&user)),
	)
	if ok == 0 {
		return 0, fmt.Errorf("GetThreadTimes: %v", err)
	}
	return float64(kernel.value()+user.value()) / 1e7, nil
}

// threadName 返回系统记录的线程名；没有名字或 API 不可用时返回空串。
func threadName(h uintptr) string {
	var ptr unsafe.Pointer
	r, _, _ := procGetThreadDescription.Call(h, uintptr(unsafe.Pointer(&ptr)))
	if r != 0 || ptr == nil {
		return ""
	}
	defer procLocalFree.Call(uintptr(ptr))
	// 自己读 NUL 结尾的 UTF-16 字符串：syscall 包没有直接接收 PWSTR 的函数。
	var units []uint16
	for i := uintptr(0); ; i++ {
		c := *(*uint16)(unsafe.Add(ptr, i*2))
		if c == 0 {
			break
		}
		units = append(units, c)
	}
	return syscall.UTF16ToString(units)
}
