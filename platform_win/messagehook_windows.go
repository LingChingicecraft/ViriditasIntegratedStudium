//go:build windows

// 这个文件是 platformwin 在 Windows 上的真实实现：用 syscall + purego 自绑
// SDL_SetWindowsMessageHook。
//
// 为什么不用 go-sdl3 的绑定：go-sdl3 v0.1.4 没有绑定这个函数（A2b 探针确认），
// 但 SDL3.dll 确实导出该符号；动态拖拽（设计文档 §5.5）需要它捕获
// WM_ENTERSIZEMOVE / WM_EXITSIZEMOVE。
//
// 为什么放在 platform_win：这是 Windows 消息循环知识（MSG.message 偏移、
// Win64 调用约定、消息号），属于 C5 要求隔离的 Windows 特有知识。
package platformwin

import (
	"fmt"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

// 消息钩子回调关心的 Windows 消息号（winuser.h）。
// 只需要进入/退出拖拽这两条；其余消息不关心，直接放行。
const (
	wmEnterSizeMove = 0x0231
	wmExitSizeMove  = 0x0232
)

// msgMessageOffset 是 Win64 下 MSG.message 的偏移：
// HWND hwnd (8 字节) + UINT message (4 字节)。
//
// 这个偏移是 Win64 的 ABI 事实，不是 SDL 的实现细节；它写在 A2b 探针里验证过。
const msgMessageOffset = 8

// MessageHook 是 SDL_SetWindowsMessageHook 的薄封装。
//
// 它持有两样东西：SDL 库的句柄（用于卸载时再取一次函数地址）和回调指针
// （Go 侧需要保持它存活，syscall.NewCallback 返回的指针不能提前释放）。
type MessageHook struct {
	lib      syscall.Handle
	callback uintptr
}

// NewMessageHook 取 SDL_SetWindowsMessageHook 的地址并安装回调。
//
// dllPath 是 SDL3.dll 的路径；onSizeMove 在 WM_ENTERSIZEMOVE（entering=true）
// 与 WM_EXITSIZEMOVE（entering=false）时被调用。
//
// 回调运行在 SDL 的窗口消息线程（主线程），必须很快返回：这里只做原子标志
// 写入或调用调用方提供的轻量回调，不做渲染/IO。
//
// 失败时返回错误并释放库句柄，不留下半安装状态。
func NewMessageHook(dllPath string, onSizeMove func(entering bool)) (*MessageHook, error) {
	lib, err := syscall.LoadLibrary(dllPath)
	if err != nil {
		return nil, fmt.Errorf("LoadLibrary(%q): %w", dllPath, err)
	}
	proc, err := syscall.GetProcAddress(lib, "SDL_SetWindowsMessageHook")
	if err != nil {
		// 取不到符号就释放库，避免泄漏。
		_ = syscall.FreeLibrary(lib)
		return nil, fmt.Errorf("GetProcAddress(SDL_SetWindowsMessageHook): %w", err)
	}

	// 自绑：把函数地址注册成一个 Go 可调用的函数。
	// 函数签名是 void SDL_SetWindowsMessageHook(SDL_WindowsMessageHook callback,
	// void *userdata)；这里用 uintptr 传回调指针和 userdata。
	var setHook func(callback uintptr, userdata uintptr)
	purego.RegisterFunc(&setHook, proc)

	// 回调：msg 是 MSG*；参数用 unsafe.Pointer 接收，避免 go vet 报
	// “possible misuse of unsafe.Pointer”。
	cb := syscall.NewCallback(func(userdata uintptr, msg unsafe.Pointer) uintptr {
		if msg == nil {
			// 没有消息指针时直接放行。
			return 1
		}
		m := *(*uint32)(unsafe.Add(msg, msgMessageOffset))
		switch m {
		case wmEnterSizeMove:
			if onSizeMove != nil {
				onSizeMove(true)
			}
		case wmExitSizeMove:
			if onSizeMove != nil {
				onSizeMove(false)
			}
		}
		// 返回 1 表示不吞消息；SDL 只看 bool 返回值。
		return 1
	})
	setHook(cb, 0)
	return &MessageHook{lib: lib, callback: cb}, nil
}

// Close 卸下钩子并释放库句柄。
//
// 先设回调为 0（SDL 会停止调用），再释放库句柄；顺序不能反，
// 否则 SDL 可能在已卸载的库里调用钩子。
func (h *MessageHook) Close() {
	if h == nil {
		return
	}
	if h.callback != 0 {
		if proc, err := syscall.GetProcAddress(h.lib, "SDL_SetWindowsMessageHook"); err == nil {
			var setHook func(callback uintptr, userdata uintptr)
			purego.RegisterFunc(&setHook, proc)
			setHook(0, 0)
		}
		h.callback = 0
	}
	if h.lib != 0 {
		_ = syscall.FreeLibrary(h.lib)
		h.lib = 0
	}
}
