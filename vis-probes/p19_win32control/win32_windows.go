//go:build windows

// Windows 侧：纯 Win32 窗口 + 消息等待 + 进程 CPU 采样。
// 不用 SDL，不用 OpenGL；等待原语与 SDL3 的 WIN_WaitEventTimeout 相同
// （MsgWaitForMultipleObjects + 超时）。
package main

import (
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

const (
	wsOverlappedWindow = 0x00CF0000
	wsVisible          = 0x10000000
	swShow             = 5
	qsAllInput         = 0x04FF
	waitTimeout        = 0x102
	waitFailed         = 0xFFFFFFFF
	pmRemove           = 0x0001
	wmPaint            = 0x000F
	wmClose            = 0x0010
	colorWindow        = 5
	idcArrow           = 32512
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procRegisterClassExW          = user32.NewProc("RegisterClassExW")
	procCreateWindowExW           = user32.NewProc("CreateWindowExW")
	procShowWindow                = user32.NewProc("ShowWindow")
	procUpdateWindow              = user32.NewProc("UpdateWindow")
	procInvalidateRect            = user32.NewProc("InvalidateRect")
	procSetForegroundWindow       = user32.NewProc("SetForegroundWindow")
	procMsgWaitForMultipleObjects = user32.NewProc("MsgWaitForMultipleObjects")
	procPeekMessageW              = user32.NewProc("PeekMessageW")
	procTranslateMessage          = user32.NewProc("TranslateMessage")
	procDispatchMessageW          = user32.NewProc("DispatchMessageW")
	procDefWindowProcW            = user32.NewProc("DefWindowProcW")
	procDestroyWindow             = user32.NewProc("DestroyWindow")
	procLoadCursorW               = user32.NewProc("LoadCursorW")

	procGetModuleHandleW  = kernel32.NewProc("GetModuleHandleW")
	procGetCurrentProcess = kernel32.NewProc("GetCurrentProcess")
	procGetProcessTimes   = kernel32.NewProc("GetProcessTimes")

	wndProcCallback uintptr
	win32ClassName  *uint16
	win32Instance   uintptr
)

// wndClassEx 是 WNDCLASSEXW 的 Win64 布局（80 字节）。
type wndClassEx struct {
	size       uint32
	style      uint32
	wndProc    uintptr
	clsExtra   int32
	wndExtra   int32
	instance   uintptr
	icon       uintptr
	cursor     uintptr
	background uintptr
	menuName   *uint16
	className  *uint16
	iconSm     uintptr
}

// msg 是 MSG 的 Win64 布局（48 字节）。
type msg struct {
	hwnd     uintptr
	message  uint32
	wParam   uintptr
	lParam   uintptr
	time     uint32
	pt       struct{ x, y int32 }
	lPrivate uint32
}

// wndProc 只处理 WM_CLOSE（测试期间忽略关闭），其余交给 DefWindowProcW。
func wndProc(hwnd, message, wParam, lParam uintptr) uintptr {
	if message == wmClose {
		return 0
	}
	if message == 0x0113 { // WM_TIMER：直接丢弃，避免回调为空。
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, message, wParam, lParam)
	return r
}

// initWin32 注册一次窗口类；类名与回调都保持全局存活。
func initWin32() error {
	wndProcCallback = syscall.NewCallback(wndProc)

	var err error
	win32ClassName, err = syscall.UTF16PtrFromString("VISG1bWin32Control")
	if err != nil {
		return fmt.Errorf("UTF16PtrFromString(class): %w", err)
	}
	h, _, callErr := procGetModuleHandleW.Call(0)
	if h == 0 {
		return fmt.Errorf("GetModuleHandleW: %v", callErr)
	}
	win32Instance = h

	cursor, _, _ := procLoadCursorW.Call(0, uintptr(idcArrow))
	wc := wndClassEx{
		size:       uint32(unsafe.Sizeof(wndClassEx{})),
		wndProc:    wndProcCallback,
		instance:   win32Instance,
		cursor:     cursor,
		background: uintptr(colorWindow + 1),
		className:  win32ClassName,
	}
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		return fmt.Errorf("RegisterClassExW: %v", callErr)
	}
	runtime.KeepAlive(win32ClassName)
	return nil
}

// createPlainWindow 创建并显示一个普通顶层窗口（无 GL、无 SDL）。
// 用 WM_QUIT 作为窗口标题的一个特征，便于后续查 WM_TIMER 的来源。
func createPlainWindow(title string, x, y, w, h int) (uintptr, error) {
	titlePtr, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return 0, fmt.Errorf("UTF16PtrFromString(title): %w", err)
	}
	hwnd, _, callErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(win32ClassName)),
		uintptr(unsafe.Pointer(titlePtr)),
		uintptr(wsOverlappedWindow|wsVisible),
		uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		0, 0, win32Instance, 0,
	)
	runtime.KeepAlive(titlePtr)
	if hwnd == 0 {
		return 0, fmt.Errorf("CreateWindowExW(%q): %v", title, callErr)
	}
	procShowWindow.Call(hwnd, uintptr(swShow))
	procInvalidateRect.Call(hwnd, 0, 1)
	procUpdateWindow.Call(hwnd)
	// 让窗口可见/在前台；失败不致命（可能被前台锁阻止）。
	procSetForegroundWindow.Call(hwnd)
	return hwnd, nil
}

// drainMessages 排空当前线程的窗口消息，并统计总数、WM_PAINT 数与 WM_TIMER 的 wParam。
func drainMessages() (int, int, map[uint32]int, map[uintptr]int) {
	var m msg
	count, paints := 0, 0
	counts := map[uint32]int{}
	timerIDs := map[uintptr]int{}
	for {
		r, _, _ := procPeekMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, pmRemove)
		if r == 0 {
			break
		}
		count++
		counts[m.message]++
		if m.message == wmPaint {
			paints++
		}
		if m.message == 0x0113 { // WM_TIMER
			timerIDs[m.wParam]++
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		if count >= 100000 {
			break
		}
	}
	return count, paints, counts, timerIDs
}

// quietFor 在窗口刚显示后等一段时间，期间照常泵消息，但不统计 CPU。
func quietFor(d time.Duration) {
	if d <= 0 {
		_, _, _, _ = drainMessages()
		return
	}
	start := time.Now()
	for time.Since(start) < d {
		ret, _, _ := procMsgWaitForMultipleObjects.Call(0, 0, 0, uintptr(100), qsAllInput)
		if ret != waitTimeout && ret != waitFailed {
			_, _, _, _ = drainMessages()
		}
	}
	_, _, _, _ = drainMessages()
}

// measurePhase 在给定窗口数量下做一次空闲测量。
// 等待方式与 SDL3 的 Windows 后端相同：MsgWaitForMultipleObjects(0, NULL, FALSE,
// 500, QS_ALLINPUT) + PeekMessage 排空；不重绘、不轮询、不 sleep。
func measurePhase(name string, hwnds []uintptr, quiet, idle time.Duration) (phaseResult, error) {
	quietFor(quiet)
	_, _, _, _ = drainMessages()

	cpuStart, err := processCPUTime()
	if err != nil {
		return phaseResult{}, err
	}
	start := time.Now()
	res := phaseResult{
		name:      name,
		windows:   len(hwnds),
		msgCounts: map[uint32]int{},
		timerIDs:  map[uintptr]int{},
	}
	for time.Since(start) < idle {
		res.loops++
		ret, _, callErr := procMsgWaitForMultipleObjects.Call(0, 0, 0, uintptr(500), qsAllInput)
		if ret == waitFailed {
			return res, fmt.Errorf("MsgWaitForMultipleObjects: %v", callErr)
		}
		if ret != waitTimeout {
			n, p, counts, tids := drainMessages()
			res.messages += n
			res.paints += p
			for id, c := range counts {
				res.msgCounts[id] += c
			}
			for id, c := range tids {
				res.timerIDs[id] += c
			}
		}
	}
	cpuEnd, err := processCPUTime()
	if err != nil {
		return res, err
	}
	res.wall = time.Since(start)
	res.cpuMs = (cpuEnd - cpuStart) * 1000
	if res.cpuMs < 0 {
		res.cpuMs = 0
	}
	if res.wall > 0 {
		res.cpuPct = (cpuEnd - cpuStart) / res.wall.Seconds() * 100
	}
	return res, nil
}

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

// runWin32Control 依次测量单窗口、双窗口与“主窗口可见+隐藏窗口”，返回三个相位结果。
func runWin32Control(idle, quiet, warmup time.Duration) ([]phaseResult, error) {
	if err := initWin32(); err != nil {
		return nil, err
	}

	mainW, err := createPlainWindow("VIS G1b - pure Win32 control (main)", 100, 80, 960, 600)
	if err != nil {
		return nil, fmt.Errorf("创建主窗口: %w", err)
	}
	var childW uintptr
	defer func() {
		if childW != 0 {
			procDestroyWindow.Call(childW)
		}
		procDestroyWindow.Call(mainW)
		_, _, _, _ = drainMessages()
	}()

	// 主窗口显示后先预热：第一段测量会被窗口刚创建的系统/DWM 活动污染，
	// 因此先等 warmup，再开始测单窗口基线。
	quietFor(warmup)

	single, err := measurePhase("单窗口", []uintptr{mainW}, quiet, idle)
	if err != nil {
		return nil, err
	}

	childW, err = createPlainWindow("VIS G1b - pure Win32 control (child)", 1000, 120, 640, 400)
	if err != nil {
		return nil, fmt.Errorf("创建子窗口: %w", err)
	}
	two, err := measurePhase("双窗口", []uintptr{mainW, childW}, quiet, idle)
	if err != nil {
		return nil, err
	}

	// 最后测“第二窗口隐藏”：销毁子窗口，再建一个不显示的窗口，只显示主窗口。
	// 用于判断 1 tick 是否与“第二个可见顶层窗口”相关。
	procDestroyWindow.Call(childW)
	childW = 0
	_, _, _, _ = drainMessages()
	hiddenW, err := createHiddenWindow("VIS G1b hidden")
	if err != nil {
		return nil, fmt.Errorf("创建隐藏窗口: %w", err)
	}
	defer procDestroyWindow.Call(hiddenW)
	hidden, err := measurePhase("主窗口可见+隐藏窗口", []uintptr{mainW, hiddenW}, quiet, idle)
	if err != nil {
		return nil, err
	}
	return []phaseResult{single, two, hidden}, nil
}

// createHiddenWindow 创建一个不显示的普通窗口（只用于对照 WM_TIMER 来源）。
func createHiddenWindow(title string) (uintptr, error) {
	titlePtr, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return 0, fmt.Errorf("UTF16PtrFromString(title): %w", err)
	}
	hwnd, _, callErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(win32ClassName)),
		uintptr(unsafe.Pointer(titlePtr)),
		uintptr(wsOverlappedWindow),
		0, 0, 320, 200,
		0, 0, win32Instance, 0,
	)
	runtime.KeepAlive(titlePtr)
	if hwnd == 0 {
		return 0, fmt.Errorf("CreateWindowExW(hidden %q): %v", title, callErr)
	}
	return hwnd, nil
}
