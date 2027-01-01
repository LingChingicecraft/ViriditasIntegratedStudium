// VIS 探针 G1：多窗口探针（“可撕下窗口”的前提）。
//
// 问题（《设计文档/08-终端与Shell.md》§5.5、§6.4）：
//   - 同一进程两个 SDL 窗口，各自建独立的 GL 3.3 core context，能否同时存活、
//     各自 Swap？
//   - 事件队列能否用 WindowID 正确区分两个窗口的 EXPOSED / RESIZED / CLOSE？
//   - Windows 消息钩子能否按 HWND 区分两个窗口的 WM_ENTERSIZEMOVE/EXITSIZEMOVE？
//   - 两个窗口的呼吸循环，空闲时 CPU 是否仍接近 0？
//   - 子窗口销毁后主窗口是否仍可正常重绘（“撕下/停靠”迁移不杀主窗口）？
//   - 退出顺序：先销毁子窗口的 context/window，再销毁主窗口，是否干净？
//
// 判决线（先于运行写定）：
//
//	A. 两个窗口都拿到 GL 3.3 core context，且各自成功 Swap（主窗口帧数 ≥ 5、
//	   子窗口帧数 ≥ 5）。
//	B. 事件按 WindowID 路由正确：主窗口与子窗口都收到过 RESIZED 事件
//	   （各自计数 > 0）；向子窗口投递 WM_CLOSE 后只有子窗口收到 CLOSE 事件，
//	   主窗口 CLOSE 计数 = 0。
//	C. 消息钩子按 HWND 区分：向两个 HWND 各投递一次 ENTERSIZEMOVE/EXITSIZEMOVE
//	   后，两个 HWND 各自的进入/退出计数都 ≥ 1。
//	D. 双窗口空闲 CPU ≤ 1.0%（与 B2 同口径：进程 CPU 时间 / 墙钟时间；
//	   停止重绘 500ms 后开始测，默认 1.5s，-idle-ms 可调）。
//	E. 子窗口销毁后主窗口仍能重绘（再收到一次 RESIZED 并 Swap 成功）。
//	F. 退出干净：无崩溃；先销毁子窗口再销毁主窗口；全部判据通过时退出码 0。
//
// 共享 GL context（GL_SHARE_WITH_CURRENT_CONTEXT）默认不测：设计上第一版
// 各窗口独立 context；-share-context 可做诊断对照。
// 其余诊断开关：-single（只建主窗口）、-no-warmup、-no-hook、-child-no-gl、
// -diag-threads。默认全部关闭，只跑正式实验。
//
// 本探针全自动：建两个窗口、跑约 4~5 秒、自动退出。
// 本程序是独立探针：不 import VIS，也不被 VIS import。
package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"
	"sort"
	"time"
	"unsafe"

	"github.com/Zyko0/go-sdl3/sdl"
	"github.com/ebitengine/purego"
)

// ---------- 日志 ----------

var logFile *os.File

func logf(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	fmt.Print(line)
	if logFile != nil {
		_, _ = logFile.WriteString(line)
	}
}

// ---------- GL 运行时绑定 ----------

const (
	glVersion            = 0x1F02
	glMajorVersion       = 0x821B
	glMinorVersion       = 0x821C
	glContextProfileMask = 0x9126
	glContextCoreBit     = 0x00000001
	glColorBufferBit     = 0x00004000
)

var (
	pGetString   func(name uint32) *byte
	pGetIntegerv func(pname uint32, data *int32)
	pViewport    func(x, y, w, h int32)
	pClearColor  func(r, g, b, a float32)
	pClear       func(mask uint32)
)

func goString(p *byte) string {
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

func bindGL() error {
	entries := []struct {
		name string
		dst  any
	}{
		{"glGetString", &pGetString},
		{"glGetIntegerv", &pGetIntegerv},
		{"glViewport", &pViewport},
		{"glClearColor", &pClearColor},
		{"glClear", &pClear},
	}
	for _, e := range entries {
		fp := sdl.GL_GetProcAddress(e.name)
		if fp == 0 {
			return fmt.Errorf("GL_GetProcAddress(%q) 返回空", e.name)
		}
		purego.RegisterFunc(e.dst, uintptr(fp))
	}
	return nil
}

// ---------- 窗口状态 ----------

// windowInfo 描述一个窗口及其 GL context 与事件计数。
type windowInfo struct {
	name string
	win  *sdl.Window
	ctx  sdl.GLContext
	id   sdl.WindowID
	hwnd uintptr
	// color 是这个窗口的清屏色；两个窗口不同色，方便肉眼区分。
	color [4]float32
	// version 是这个 context 报告的 GL_VERSION（创建时校验过 3.3 core）。
	version string

	// dirty 表示需要重绘（由窗口事件置位）。
	dirty bool
	// frames 是成功 Swap 的次数；swaps 与 frames 同义，保留两个字段便于对照。
	frames int

	// 事件计数（按 WindowID 路由后累加）。
	exposed   int
	resized   int
	moved     int
	pixelSize int
	closeReq  int

	// destroyed 表示这个窗口已被销毁（撕下/停靠迁移或关闭）。
	destroyed bool
}

// ---------- 探针状态机 ----------

// probeState 用墙钟时间推进阶段，所有动作都在主线程的事件循环里做。
type probeState struct {
	start time.Time

	mainW  *windowInfo
	childW *windowInfo

	// 阶段标志。
	childCreated     bool
	resizePosted     bool
	sizemovePosted   bool
	hooksCaptured    bool
	idleStarted      bool
	idleDone         bool
	closePosted      bool
	mainResizeAfter  bool
	childDestroyedAt time.Time

	// E 的判定依据：子窗口销毁时主窗口的帧数/RESIZED 计数，
	// 后面要确认这两个数都真的增长过（不是只看“调过 SetSize”）。
	mainFramesAtDestroy  int
	mainResizedAtDestroy int

	// 计时与 CPU。
	idleStart   time.Time
	cpuStart    float64
	cpuEnd      float64
	idleSeconds float64

	// 空闲期的旁证：事件数与两个窗口的帧增量。用来区分“CPU 是渲染/事件造成的”
	// 和“渲染/事件都停了但驱动线程自己还在跑”。
	idleEvents        int
	idleLoops         int
	idleFramesAtStart int
	idleFrameDelta    int
	threadCPUStart    []threadCPU

	// 钩子计数快照（按 HWND）。
	mainEnter, mainExit   int
	childEnter, childExit int

	// diagThreads 打开后，空闲期会采样每个线程的 CPU 并打印（诊断用；
	// 采样本身会创建临时线程，默认关闭以免干扰 CPU 判定）。
	diagThreads bool
	// single 是诊断模式：只建主窗口、不建子窗口，只用来对照“单窗口空闲 CPU”。
	// 该模式下 A/B/C/E 必然不成立，不做完整判定。
	single bool
	// noWarmup 是诊断模式：不做 1200ms 前的连续重绘，只验证两窗口空闲 CPU
	// 是否与“刚连续渲染完”有关。
	noWarmup bool
	// shareContext 是诊断模式：子窗口 context 创建时与当前（主窗口）context 共享，
	// 用来验证“独立 context 导致的空闲 CPU”是否可以通过共享消除。
	shareContext bool
	// childNoGL 是诊断模式：子窗口不建 GL context（普通窗口），
	// 用来区分“第二个窗口”和“第二个 GL context”谁导致空闲 CPU。
	childNoGL bool
	// idleDur 是空闲 CPU 测量的时长；默认 1500ms（与 B2 同口径）。
	idleDur time.Duration

	quit bool
}

func (st *probeState) elapsed() time.Duration {
	return time.Since(st.start)
}

// threadCPU 是一个线程的累计 CPU 时间与系统提供的线程名（若有）。
type threadCPU struct {
	tid  uint32
	cpu  float64
	name string
}

// logIdleThreads 比较空闲起止的线程 CPU，打印增量最大的几个线程。
// 这是 D 判定的旁证：如果事件与帧都是 0，CPU 只能来自进程内的后台线程。
func (st *probeState) logIdleThreads() {
	end, err := sampleThreadCPU()
	if err != nil {
		logf("线程 CPU 采样失败: %v\n", err)
		return
	}
	start := make(map[uint32]float64, len(st.threadCPUStart))
	for _, t := range st.threadCPUStart {
		start[t.tid] = t.cpu
	}
	type delta struct {
		tid  uint32
		ms   float64
		name string
	}
	var deltas []delta
	var sumDelta float64
	var mainDelta float64
	for _, t := range end {
		d := (t.cpu - start[t.tid]) * 1000
		sumDelta += d
		if t.tid == currentThreadID() {
			mainDelta = d
		}
		if d >= 0.1 {
			deltas = append(deltas, delta{tid: t.tid, ms: d, name: t.name})
		}
	}
	logf("  空闲期线程: 起=%d 止=%d 合计=%.1fms 主线程(tid=%d)=%.1fms\n",
		len(st.threadCPUStart), len(end), sumDelta, currentThreadID(), mainDelta)
	sort.Slice(deltas, func(i, j int) bool { return deltas[i].ms > deltas[j].ms })
	shown := len(deltas)
	if shown > 5 {
		shown = 5
	}
	for i := 0; i < shown; i++ {
		logf("  空闲期线程: tid=%d +%.1fms name=%q\n", deltas[i].tid, deltas[i].ms, deltas[i].name)
	}
	if shown == 0 {
		logf("  空闲期线程: 没有单个线程 CPU 增量 ≥0.1ms\n")
	}
}

// step 根据已流逝时间推进阶段；只做轻量动作，不渲染。
func (st *probeState) step() {
	el := st.elapsed()
	if st.idleStarted && !st.idleDone {
		st.idleLoops++
	}

	// 预热：1200ms 前每轮都把窗口标脏，让两个窗口各完成 ≥5 次 Swap。
	// 这样 A 判的是“两个 context 能反复切换并各自呈现”，而不是只看首帧；
	// 1200ms 后停止强制重绘，D 的空闲 CPU 才有意义。
	if !st.noWarmup && el < 1200*time.Millisecond {
		if st.mainW != nil {
			st.mainW.dirty = true
		}
		if st.childW != nil {
			st.childW.dirty = true
		}
	}

	// 300ms：创建子窗口（模拟“撕下”发生在一个已经运行的循环里）。
	if !st.single && !st.childCreated && el >= 300*time.Millisecond {
		if st.shareContext {
			// 共享对象：子 context 与当前（主窗口）context 共享纹理/缓冲等。
			_ = sdl.GL_SetAttribute(sdl.GL_SHARE_WITH_CURRENT_CONTEXT, 1)
		}
		child, err := createWindow("child", "VIS G1 · 子窗口", 640, 400, 1000, 120, [4]float32{0.80, 0.25, 0.25, 1}, !st.childNoGL)
		if st.shareContext {
			_ = sdl.GL_SetAttribute(sdl.GL_SHARE_WITH_CURRENT_CONTEXT, 0)
		}
		if err != nil {
			logf("FAIL: 创建子窗口失败: %v\n", err)
			st.quit = true
			return
		}
		if child.ctx != nil {
			if err := validateContext(child); err != nil {
				destroyWindow(child)
				logf("FAIL: 子窗口 GL 校验失败: %v\n", err)
				st.quit = true
				return
			}
		}
		st.childW = child
		st.childCreated = true
		logf("子窗口已创建: ID=%d HWND=0x%X GL=%s\n", child.id, child.hwnd, child.version)
	}

	// 600ms：两个窗口各改一次尺寸，触发 RESIZED（验证按 WindowID 路由）。
	if st.childCreated && !st.resizePosted && el >= 600*time.Millisecond {
		_ = st.mainW.win.SetSize(900, 560)
		_ = st.childW.win.SetSize(600, 380)
		st.resizePosted = true
		logf("已对两个窗口各调用一次 SetSize（期待各自收到 RESIZED）\n")
	}

	// 900ms：向两个 HWND 各投递一次 ENTERSIZEMOVE/EXITSIZEMOVE（验证钩子按 HWND 区分）。
	if st.childCreated && !st.sizemovePosted && el >= 900*time.Millisecond {
		_ = postWindowMessage(st.mainW.hwnd, wmEnterSizeMove)
		_ = postWindowMessage(st.mainW.hwnd, wmExitSizeMove)
		_ = postWindowMessage(st.childW.hwnd, wmEnterSizeMove)
		_ = postWindowMessage(st.childW.hwnd, wmExitSizeMove)
		st.sizemovePosted = true
		logf("已向两个 HWND 各投递 ENTERSIZEMOVE/EXITSIZEMOVE\n")
	}

	// 1150ms：抓取钩子计数快照（此时消息应已被事件泵处理）。
	if st.sizemovePosted && !st.hooksCaptured && el >= 1150*time.Millisecond {
		st.mainEnter, st.mainExit = hookCounts(st.mainW.hwnd)
		st.childEnter, st.childExit = hookCounts(st.childW.hwnd)
		st.hooksCaptured = true
		logf("钩子计数: 主窗口 进入=%d 退出=%d；子窗口 进入=%d 退出=%d\n",
			st.mainEnter, st.mainExit, st.childEnter, st.childExit)
	}

	// 1700ms：开始空闲测量（两个窗口都活着，不产生任何事件）。
	// 1200ms 停止强制重绘后留 500ms 静默期：GPU 驱动的后台线程（缓存/同步）
	// 常在刚结束连续渲染后还在收尾，立即测会把收尾算进“空闲”。
	if !st.idleStarted && el >= 1700*time.Millisecond && (st.childCreated || st.single) {
		st.idleStart = time.Now()
		cpu, err := processCPUTime()
		if err != nil {
			logf("FAIL: 读取进程 CPU 时间失败: %v\n", err)
			st.quit = true
			return
		}
		st.cpuStart = cpu
		st.idleStarted = true
		st.idleEvents = 0
		st.idleLoops = 0
		st.idleFramesAtStart = st.mainW.frames
		if st.childW != nil {
			st.idleFramesAtStart += st.childW.frames
		}
		// 记下每个线程的累计 CPU，空闲结束时算增量，定位是谁在烧 CPU。
		if st.diagThreads {
			st.threadCPUStart, _ = sampleThreadCPU()
		}
	}

	// 2700ms：结束空闲测量。
	if st.idleStarted && !st.idleDone && time.Since(st.idleStart) >= st.idleDur {
		cpu, err := processCPUTime()
		if err != nil {
			logf("FAIL: 读取进程 CPU 时间失败: %v\n", err)
			st.quit = true
			return
		}
		st.cpuEnd = cpu
		st.idleSeconds = time.Since(st.idleStart).Seconds()
		st.idleFrameDelta = st.mainW.frames - st.idleFramesAtStart
		if st.childW != nil {
			st.idleFrameDelta += st.childW.frames
		}
		st.idleDone = true
		logf("空闲测量结束: 墙钟 %.3fs，CPU %.4f%%（事件=%d 循环=%d 帧增量=%d）\n",
			st.idleSeconds, st.idleCPU(), st.idleEvents, st.idleLoops, st.idleFrameDelta)
		if st.diagThreads {
			st.logIdleThreads()
		}
	}

	// 单窗口诊断模式：空闲测量结束就退出（不跑关闭/销毁测试）。
	if st.single && st.idleDone {
		st.quit = true
		return
	}

	// 2900ms：向子窗口投递 WM_CLOSE（验证关闭事件只路由到子窗口）。
	if st.idleDone && !st.closePosted && el >= 2900*time.Millisecond {
		_ = postWindowMessage(st.childW.hwnd, wmClose)
		st.closePosted = true
		logf("已向子窗口 HWND 投递 WM_CLOSE（期待只有子窗口收到 CLOSE 事件）\n")
	}

	// 子窗口销毁后 400ms：再改一次主窗口尺寸，确认主窗口仍可重绘。
	if !st.childDestroyedAt.IsZero() && !st.mainResizeAfter && time.Since(st.childDestroyedAt) >= 400*time.Millisecond {
		_ = st.mainW.win.SetSize(880, 540)
		st.mainResizeAfter = true
		logf("子窗口销毁后，已再改一次主窗口尺寸（确认主窗口仍可重绘）\n")
	}

	// 子窗口销毁后 800ms：结束。
	if !st.childDestroyedAt.IsZero() && time.Since(st.childDestroyedAt) >= 800*time.Millisecond {
		st.quit = true
	}
}

// idleCPU 返回空闲期的进程 CPU 百分比（单核口径，与 B2 一致）。
func (st *probeState) idleCPU() float64 {
	if st.idleSeconds <= 0 {
		return 0
	}
	return (st.cpuEnd - st.cpuStart) / st.idleSeconds * 100
}

// byID 按 WindowID 找到窗口；已销毁或 ID 不匹配返回 nil。
func (st *probeState) byID(id sdl.WindowID) *windowInfo {
	if st.mainW != nil && !st.mainW.destroyed && st.mainW.id == id {
		return st.mainW
	}
	if st.childW != nil && !st.childW.destroyed && st.childW.id == id {
		return st.childW
	}
	return nil
}

// handle 处理一个事件：按 WindowID 路由到对应窗口。
func (st *probeState) handle(ev *sdl.Event) {
	if st.idleStarted && !st.idleDone {
		st.idleEvents++
	}
	switch ev.Type {
	case sdl.EVENT_QUIT:
		st.quit = true
	case sdl.EVENT_WINDOW_EXPOSED:
		if w := st.byID(ev.WindowEvent().WindowID); w != nil {
			w.exposed++
			w.dirty = true
		}
	case sdl.EVENT_WINDOW_RESIZED:
		if w := st.byID(ev.WindowEvent().WindowID); w != nil {
			w.resized++
			w.dirty = true
		}
	case sdl.EVENT_WINDOW_MOVED:
		if w := st.byID(ev.WindowEvent().WindowID); w != nil {
			w.moved++
		}
	case sdl.EVENT_WINDOW_PIXEL_SIZE_CHANGED:
		if w := st.byID(ev.WindowEvent().WindowID); w != nil {
			w.pixelSize++
			w.dirty = true
		}
	case sdl.EVENT_WINDOW_CLOSE_REQUESTED:
		w := st.byID(ev.WindowEvent().WindowID)
		if w == nil {
			return
		}
		w.closeReq++
		if w == st.childW {
			// 子窗口收到关闭请求：销毁它（模拟“撕下窗口被关掉”）。
			// 先记下主窗口此刻的帧数/RESIZED 计数，E 要验证它们在之后真的增长。
			st.mainFramesAtDestroy = st.mainW.frames
			st.mainResizedAtDestroy = st.mainW.resized
			destroyWindow(w)
			st.childDestroyedAt = time.Now()
			logf("子窗口收到 CLOSE 事件并已销毁（主窗口 CLOSE 计数=%d）\n", st.mainW.closeReq)
		} else {
			// 主窗口收到关闭请求：正常退出。
			st.quit = true
		}
	}
}

// render 对每个脏窗口：切换当前 context、清屏、Swap。
func (st *probeState) render() {
	for _, w := range []*windowInfo{st.mainW, st.childW} {
		if w == nil || w.destroyed || w.ctx == nil || !w.dirty {
			continue
		}
		if err := drawWindow(w); err != nil {
			logf("WARN: 绘制 %s 失败: %v\n", w.name, err)
			continue
		}
		w.frames++
		w.dirty = false
	}
}

// drawWindow 在指定窗口上画一帧：切换 context、设视口、清屏、Swap。
func drawWindow(w *windowInfo) error {
	// 两个 context 轮流画，必须先切回这个窗口的 context。
	if err := sdl.GL_MakeCurrent(w.win, w.ctx); err != nil {
		return fmt.Errorf("GL_MakeCurrent(%s): %w", w.name, err)
	}
	pw, ph, err := w.win.SizeInPixels()
	if err != nil {
		return fmt.Errorf("SizeInPixels(%s): %w", w.name, err)
	}
	if pw <= 0 || ph <= 0 {
		return nil
	}
	pViewport(0, 0, pw, ph)
	pClearColor(w.color[0], w.color[1], w.color[2], w.color[3])
	pClear(glColorBufferBit)
	if err := sdl.GL_SwapWindow(w.win); err != nil {
		return fmt.Errorf("GL_SwapWindow(%s): %w", w.name, err)
	}
	_ = w.win.SetTitle(fmt.Sprintf("VIS G1 · %s · 帧 %d", w.name, w.frames+1))
	return nil
}

// destroyWindow 销毁窗口：先销毁 context，再销毁窗口（顺序与创建相反）。
func destroyWindow(w *windowInfo) {
	if w == nil || w.destroyed {
		return
	}
	if w.ctx != nil {
		sdl.GL_DestroyContext(w.ctx)
		w.ctx = nil
	}
	if w.win != nil {
		w.win.Destroy()
		w.win = nil
	}
	w.destroyed = true
}

// createWindow 创建窗口 + 独立 GL context（withGL=false 时不建 context，
// 仅用于诊断“第二窗口 vs 第二 context”）；版本由 validateContext 校验。
func createWindow(name, title string, w, h, x, y int, color [4]float32, withGL bool) (*windowInfo, error) {
	flags := sdl.WINDOW_RESIZABLE
	if withGL {
		flags |= sdl.WINDOW_OPENGL
	}
	win, err := sdl.CreateWindow(title, w, h, flags)
	if err != nil {
		return nil, fmt.Errorf("CreateWindow(%s): %w", name, err)
	}
	if x != 0 || y != 0 {
		_ = win.SetPosition(int32(x), int32(y))
	}
	var ctx sdl.GLContext
	if withGL {
		ctx, err = sdl.GL_CreateContext(win)
		if err != nil {
			win.Destroy()
			return nil, fmt.Errorf("GL_CreateContext(%s): %w", name, err)
		}
		// 每个 context 单独设 swap interval；GL_CreateContext 后新 context 已是 current。
		_ = sdl.GL_SetSwapInterval(0)
	}

	id, err := win.ID()
	if err != nil {
		if ctx != nil {
			sdl.GL_DestroyContext(ctx)
		}
		win.Destroy()
		return nil, fmt.Errorf("WindowID(%s): %w", name, err)
	}
	hwnd, err := windowHWND(win)
	if err != nil {
		if ctx != nil {
			sdl.GL_DestroyContext(ctx)
		}
		win.Destroy()
		return nil, fmt.Errorf("HWND(%s): %w", name, err)
	}
	return &windowInfo{
		name:    name,
		win:     win,
		ctx:     ctx,
		id:      id,
		hwnd:    hwnd,
		color:   color,
		version: "",
		// 首帧不等 EXPOSED：窗口刚建好就标脏，保证一定能画出第一帧。
		dirty: true,
	}, nil
}

// validateContext 校验某个窗口的 context 是 GL 3.3 core，并写回版本号。
//
// 必须在 bindGL() 之后调用：glGetString/glGetIntegerv 等入口只在第一个
// context 创建并完成绑定后才可用（B1 探针的启动顺序）。
func validateContext(w *windowInfo) error {
	if w == nil || w.win == nil || w.ctx == nil {
		return fmt.Errorf("validateContext: 窗口或 context 为空")
	}
	if err := sdl.GL_MakeCurrent(w.win, w.ctx); err != nil {
		return fmt.Errorf("GL_MakeCurrent(%s): %w", w.name, err)
	}
	ver := goString(pGetString(glVersion))
	var major, minor, mask int32
	pGetIntegerv(glMajorVersion, &major)
	pGetIntegerv(glMinorVersion, &minor)
	pGetIntegerv(glContextProfileMask, &mask)
	if major != 3 || minor != 3 || mask&glContextCoreBit == 0 {
		return fmt.Errorf("%s 的 GL 不是 3.3 core: version=%q major=%d minor=%d profileMask=0x%X",
			w.name, ver, major, minor, uint32(mask))
	}
	w.version = ver
	return nil
}

// ---------- main ----------

func main() {
	dllPath := flag.String("dll", "", "SDL3.dll 的路径（留空则用 sdl.Path()）")
	noHook := flag.Bool("no-hook", false, "诊断：不安装 SDL 消息钩子（C 判据将失败）")
	diagThreads := flag.Bool("diag-threads", false, "诊断：采样空闲期各线程 CPU（会干扰 CPU 判定）")
	single := flag.Bool("single", false, "诊断：只建主窗口，对照单窗口空闲 CPU")
	noWarmup := flag.Bool("no-warmup", false, "诊断：不做连续重绘，只测两窗口空闲 CPU")
	shareCtx := flag.Bool("share-context", false, "诊断：子窗口 context 与主窗口共享")
	childNoGL := flag.Bool("child-no-gl", false, "诊断：子窗口不建 GL context（对照第二窗口 vs 第二 context）")
	idleMs := flag.Int("idle-ms", 1500, "空闲 CPU 测量时长（毫秒）")
	flag.Parse()

	logFile, _ = os.Create("g1_multiwindow.txt")
	defer func() {
		if logFile != nil {
			_ = logFile.Close()
		}
	}()

	logf("=== VIS 探针 G1 · 多窗口探针 ===\n")
	logf("GOOS/GOARCH: %s/%s, Go: %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	logf("开始: %s\n", time.Now().Format(time.RFC3339))

	if *dllPath == "" {
		*dllPath = sdl.Path()
	}
	if err := sdl.LoadLibrary(*dllPath); err != nil {
		logf("FAIL: 加载 SDL3.dll 失败: %v\n", err)
		os.Exit(1)
	}
	logf("SDL 运行时版本: %s\n", sdl.GetVersion().String())

	if err := sdl.Init(sdl.INIT_VIDEO); err != nil {
		logf("FAIL: SDL_Init(VIDEO) 失败: %v\n", err)
		os.Exit(1)
	}
	defer sdl.Quit()

	// GL 属性：Init 之后、建窗之前（B1 结论）。
	if err := sdl.GL_SetAttribute(sdl.GL_CONTEXT_MAJOR_VERSION, 3); err != nil {
		logf("FAIL: %v\n", err)
		os.Exit(1)
	}
	if err := sdl.GL_SetAttribute(sdl.GL_CONTEXT_MINOR_VERSION, 3); err != nil {
		logf("FAIL: %v\n", err)
		os.Exit(1)
	}
	if err := sdl.GL_SetAttribute(sdl.GL_CONTEXT_PROFILE_MASK, sdl.GL_CONTEXT_PROFILE_CORE); err != nil {
		logf("FAIL: %v\n", err)
		os.Exit(1)
	}
	if err := sdl.GL_SetAttribute(sdl.GL_DOUBLEBUFFER, 1); err != nil {
		logf("FAIL: %v\n", err)
		os.Exit(1)
	}

	// 主窗口先建：GL_GetProcAddress 需要有一个 current 的 GL context，
	// 所以 bindGL 必须放在第一个 GL_CreateContext 之后（B1 的顺序）。
	mainW, err := createWindow("main", "VIS G1 · 主窗口", 960, 600, 100, 80, [4]float32{0.10, 0.30, 0.55, 1}, true)
	if err != nil {
		logf("FAIL: %v\n", err)
		os.Exit(1)
	}
	if err := bindGL(); err != nil {
		logf("FAIL: 绑定 GL 入口失败: %v\n", err)
		os.Exit(1)
	}
	if err := validateContext(mainW); err != nil {
		logf("FAIL: 主窗口 GL 校验失败: %v\n", err)
		os.Exit(1)
	}
	logf("主窗口已创建: ID=%d HWND=0x%X GL=%s\n", mainW.id, mainW.hwnd, mainW.version)

	// 装消息钩子：按 HWND 计数。
	if !*noHook && !*single {
		if err := installMessageHook(*dllPath); err != nil {
			logf("FAIL: 安装 SDL_SetWindowsMessageHook 失败: %v\n", err)
			os.Exit(1)
		}
		defer uninstallMessageHook()
	}

	st := &probeState{
		start:        time.Now(),
		mainW:        mainW,
		diagThreads:  *diagThreads,
		single:       *single,
		noWarmup:     *noWarmup,
		shareContext: *shareCtx,
		childNoGL:    *childNoGL,
		idleDur:      time.Duration(*idleMs) * time.Millisecond,
	}

	// 主循环：呼吸循环（WaitEventTimeout 阻塞）+ 阶段推进 + 脏窗口渲染。
	var ev sdl.Event
	for !st.quit {
		st.step()
		if st.quit {
			break
		}

		// 空闲测量期用 500ms 超时（与 B2 同口径），其余用 30ms 让阶段及时推进。
		timeout := int32(30)
		if st.idleStarted && !st.idleDone {
			timeout = 500
		}
		if sdl.WaitEventTimeout(&ev, timeout) {
			st.handle(&ev)
			for sdl.PollEvent(&ev) {
				st.handle(&ev)
			}
		}
		st.render()

		// 安全阀：任何情况下不超过 15 秒。
		if st.elapsed() > 15*time.Second {
			logf("WARN: 超过安全时限，强制退出\n")
			break
		}
	}

	// 退出顺序：子窗口先（若还活着），主窗口后。
	destroyWindow(st.childW)
	destroyWindow(st.mainW)

	// ---------- 判定 ----------
	glOK := st.mainW != nil && st.childW != nil &&
		st.mainW.frames >= 5 && st.childW.frames >= 5
	// 注意：childW 已销毁，但字段仍在；frames 是销毁前累计的。
	// 若子窗口从未创建成功，childW 为 nil，上面已判 false。
	if st.childW == nil {
		glOK = false
	}

	eventOK := st.mainW != nil && st.childW != nil &&
		st.mainW.resized > 0 && st.childW.resized > 0 &&
		st.childW.closeReq > 0 && st.mainW.closeReq == 0

	hookOK := st.mainEnter >= 1 && st.mainExit >= 1 &&
		st.childEnter >= 1 && st.childExit >= 1

	cpuOK := st.idleDone && st.idleCPU() <= 1.0

	afterOK := st.mainResizeAfter && st.mainW != nil &&
		st.mainW.frames > st.mainFramesAtDestroy &&
		st.mainW.resized > st.mainResizedAtDestroy

	logf("\n=== 判定 ===\n")
	logf("A. 两个窗口 GL 3.3 core 且各自 Swap: %v（主帧=%d 子帧=%d）\n", glOK, frameCount(st.mainW), frameCount(st.childW))
	logf("B. 事件按 WindowID 路由: %v（主 RESIZED=%d 子 RESIZED=%d 子 CLOSE=%d 主 CLOSE=%d）\n",
		eventOK, resizeCount(st.mainW), resizeCount(st.childW), closeCount(st.childW), closeCount(st.mainW))
	logf("C. 消息钩子按 HWND 区分: %v（主 进/退=%d/%d 子 进/退=%d/%d）\n",
		hookOK, st.mainEnter, st.mainExit, st.childEnter, st.childExit)
	logf("D. 双窗口空闲 CPU ≤ 1.0%%: %v（%.4f%%，墙钟 %.3fs）\n", cpuOK, st.idleCPU(), st.idleSeconds)
	logf("E. 子窗口销毁后主窗口仍可重绘: %v（主帧=%d）\n", afterOK, frameCount(st.mainW))

	pass := glOK && eventOK && hookOK && cpuOK && afterOK
	if pass {
		logf("PASS：多窗口 + 双 GL context + WindowID 路由 + 钩子按 HWND 区分 + 空闲 CPU + 子窗口销毁后主窗口存活\n")
	} else {
		logf("FAIL：至少一项未过\n")
	}
	logf("F. 退出干净: 退出码将随判定返回；子窗口先销毁、主窗口后销毁\n")

	if !pass {
		os.Exit(1)
	}
	logf("=== 探针结束 ===\n")
}

func frameCount(w *windowInfo) int {
	if w == nil {
		return 0
	}
	return w.frames
}

func resizeCount(w *windowInfo) int {
	if w == nil {
		return 0
	}
	return w.resized
}

func closeCount(w *windowInfo) int {
	if w == nil {
		return 0
	}
	return w.closeReq
}
