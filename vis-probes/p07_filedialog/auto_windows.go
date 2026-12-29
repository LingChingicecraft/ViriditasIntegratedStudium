//go:build windows

package main

import (
	"fmt"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
)

// SDL_GetError 的运行时绑定：go-sdl3 v0.1.4 没有导出 GetError，
// 但对话框工作线程出错时只有 SDL_GetError 能说明原因。
var (
	sdlGetError func() *byte
)

func initSDLError(dllPath string) {
	lib, err := syscall.LoadLibrary(dllPath)
	if err != nil {
		return
	}
	proc, err := syscall.GetProcAddress(lib, "SDL_GetError")
	if err != nil {
		return
	}
	purego.RegisterFunc(&sdlGetError, proc)
}

func sdlError() string {
	if sdlGetError == nil {
		return ""
	}
	p := sdlGetError()
	if p == nil {
		return ""
	}
	var b []byte
	for i := uintptr(0); ; i++ {
		c := *(*byte)(unsafe.Add(unsafe.Pointer(p), i))
		if c == 0 {
			break
		}
		b = append(b, c)
	}
	return string(b)
}

var (
	user32 = syscall.NewLazyDLL("user32.dll")

	procEnumWindows              = user32.NewProc("EnumWindows")
	procEnumChildWindows         = user32.NewProc("EnumChildWindows")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procGetClassNameW            = user32.NewProc("GetClassNameW")
	procGetWindowTextW           = user32.NewProc("GetWindowTextW")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procIsWindow                 = user32.NewProc("IsWindow")
	procPostMessageW             = user32.NewProc("PostMessageW")
	procSendMessageW             = user32.NewProc("SendMessageW")
	procGetWindowRect            = user32.NewProc("GetWindowRect")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procKeybdEvent               = user32.NewProc("keybd_event")
)

const (
	wmClose   = 0x0010
	wmCommand = 0x0111
	bmClick   = 0x00F5
	idok      = 1
	vkReturn  = 0x0D
)

type winRect struct {
	Left, Top, Right, Bottom int32
}

type childInfo struct {
	hwnd  uintptr
	class string
	text  string
}

func (c childInfo) desc() string {
	return fmt.Sprintf("hwnd=0x%X class=%q text=%q", c.hwnd, c.class, c.text)
}

// 枚举状态（主线程单线程使用；回调函数只创建一次，避免 syscall.NewCallback 配额耗尽）。
var (
	enumState struct {
		pid      uint32
		found    uintptr
		children []childInfo
		max      int
	}
	enumWindowsCb uintptr
	enumChildCb   uintptr
)

func init() {
	enumWindowsCb = syscall.NewCallback(enumWindowsProc)
	enumChildCb = syscall.NewCallback(enumChildProc)
}

func windowClass(hwnd uintptr) string {
	var buf [256]uint16
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

func windowText(hwnd uintptr) string {
	var buf [512]uint16
	n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

func isVisible(hwnd uintptr) bool {
	ok, _, _ := procIsWindowVisible.Call(hwnd)
	return ok != 0
}

func isWindow(hwnd uintptr) bool {
	ok, _, _ := procIsWindow.Call(hwnd)
	return ok != 0
}

func getWindowRect(hwnd uintptr) winRect {
	var r winRect
	procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return r
}

func describeWindow(hwnd uintptr) string {
	r := getWindowRect(hwnd)
	return fmt.Sprintf("class=%q title=%q rect=(%d,%d)-(%d,%d)",
		windowClass(hwnd), windowText(hwnd), r.Left, r.Top, r.Right, r.Bottom)
}

func enumWindowsProc(hwnd, _ uintptr) uintptr {
	var wpid uint32
	procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&wpid)))
	if wpid != enumState.pid {
		return 1
	}
	if !isVisible(hwnd) {
		return 1
	}
	// Windows 通用文件对话框的顶层窗口类名为 #32770。
	if windowClass(hwnd) != "#32770" {
		return 1
	}
	enumState.found = hwnd
	return 0 // 找到即停
}

func enumChildProc(hwnd, _ uintptr) uintptr {
	if len(enumState.children) < enumState.max {
		enumState.children = append(enumState.children, childInfo{
			hwnd:  hwnd,
			class: windowClass(hwnd),
			text:  windowText(hwnd),
		})
	}
	return 1
}

// findTopLevelDialog 找本进程里可见的 #32770 顶层窗口（原生文件对话框）。
func findTopLevelDialog(pid uint32) uintptr {
	enumState.pid = pid
	enumState.found = 0
	procEnumWindows.Call(enumWindowsCb, 0)
	return enumState.found
}

func listChildWindows(hwnd uintptr, max int) []childInfo {
	enumState.children = enumState.children[:0]
	enumState.max = max
	procEnumChildWindows.Call(hwnd, enumChildCb, 0)
	out := make([]childInfo, len(enumState.children))
	copy(out, enumState.children)
	return out
}

func postMessage(hwnd uintptr, msg uint32, wparam, lparam uintptr) {
	procPostMessageW.Call(hwnd, uintptr(msg), wparam, lparam)
}

func sendMessage(hwnd uintptr, msg uint32, wparam, lparam uintptr) {
	procSendMessageW.Call(hwnd, uintptr(msg), wparam, lparam)
}

// acceptDialog 依次尝试：WM_COMMAND IDOK → 子按钮 BM_CLICK → 前台 Enter。
// 返回实际生效（或全部失败）的说明。
func acceptDialog(hwnd uintptr) string {
	// 1) WM_COMMAND IDOK
	postMessage(hwnd, wmCommand, idok, 0)
	time.Sleep(350 * time.Millisecond)
	if !isWindow(hwnd) {
		return "WM_COMMAND(IDOK) 已关闭对话框"
	}

	// 2) 枚举子按钮，点“打开/Open/确定/OK”
	children := listChildWindows(hwnd, 200)
	for _, c := range children {
		if c.class != "Button" {
			continue
		}
		matched := false
		for _, s := range []string{"打开", "Open", "确定", "OK"} {
			if strings.Contains(c.text, s) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		postMessage(c.hwnd, bmClick, 0, 0)
		time.Sleep(350 * time.Millisecond)
		if !isWindow(hwnd) {
			return "BM_CLICK 子按钮成功: " + c.desc()
		}
	}

	// 3) 前台 Enter
	procSetForegroundWindow.Call(hwnd)
	time.Sleep(100 * time.Millisecond)
	procKeybdEvent.Call(vkReturn, 0, 0, 0)
	procKeybdEvent.Call(vkReturn, 0, 2, 0) // KEYEVENTF_KEYUP
	time.Sleep(350 * time.Millisecond)
	if !isWindow(hwnd) {
		return "VK_RETURN 已关闭对话框"
	}

	return "WM_COMMAND(IDOK) / BM_CLICK / VK_RETURN 均未关闭对话框"
}

func closeDialog(hwnd uintptr) error {
	postMessage(hwnd, wmClose, 0, 0)
	return nil
}
