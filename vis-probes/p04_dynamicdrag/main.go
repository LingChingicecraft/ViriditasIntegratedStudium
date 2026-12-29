// VIS 探针 A2b：动态拖拽（按 LuaWAG C++ 引擎的写法用 Go 复刻）。
//
// 要回答的问题：C++ 引擎最终采用的“动态拖拽”写法，在 Go + purego + go-sdl3
// 下能否复刻出相同行为。
//
// 复刻的 C++ 写法（见 LuaWAG/src）：
//   1. 帧循环：先 wait_until_next_due（在帧外等 + 泵事件），再按
//      “!has_next_due() || frame_due()” 决定是否跑整帧（main.cpp）。
//   2. 帧管线：阶段 2 只做节拍记账（rate_epoch / rate_ticks / next_due），
//      不睡；整帧 = 渲染 + 快照 + 呈现（frame.cpp）。
//   3. 事件观察者（engine.cpp expose_watch）：
//      - 认 EXPOSED(data1 != 0)、MOVED、RESIZED、PIXEL_SIZE_CHANGED；
//      - 主线程判断；渲染器/窗口就绪判断；
//      - 拖拽中（window_sizemove）→ tick_frame()（三条门控：拖拽中、
//        !in_frame()、frame_due()）跑完整一帧；
//      - 非拖拽 → 有快照才 redraw_last_frame + present。
//   4. 拖拽状态：SDL_SetWindowsMessageHook 捕获 WM_ENTERSIZEMOVE /
//      WM_EXITSIZEMOVE（go-sdl3 v0.1.4 未绑定，本探针用 syscall/purego 补）。
//   5. 快照：每帧把默认帧缓冲 1:1 blit 到 staged FBO；redraw_last_frame
//      清成信箱黑后把快照 1:1 锚在左上角画回（不缩放）。
//
// 本程序是独立探针：不 import VIS，也不被 VIS import。
// 需要人手拖动窗口边缘或标题栏。
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/Zyko0/go-sdl3/sdl"
	"github.com/ebitengine/purego"
)

const (
	probeTitle = "VIS 探针 A2b · 动态拖拽（复刻 LuaWAG）"
	bgR, bgG, bgB = 0.02, 0.10, 0.20
	barR, barG, barB = 0.95, 0.60, 0.10
	targetFPS = 60.0
)

// GL 常量（core 3.3）。
const (
	glColorBufferBit         = uint32(0x00004000)
	glScissorTest            = uint32(0x0C11)
	glTexture2D              = uint32(0x0DE1)
	glRgba8                  = int32(0x8058)
	glRgba                   = uint32(0x1908)
	glUnsignedByte           = uint32(0x1401)
	glTextureMinFilter       = uint32(0x2801)
	glTextureMagFilter       = uint32(0x2800)
	glNearest                = int32(0x2600)
	glTextureWrapS           = uint32(0x2802)
	glTextureWrapT           = uint32(0x2803)
	glClampToEdge            = int32(0x812F)
	glFramebuffer            = uint32(0x8D40)
	glReadFramebuffer        = uint32(0x8CA8)
	glDrawFramebuffer        = uint32(0x8CA9)
	glColorAttachment0       = uint32(0x8CE0)
	glFramebufferComplete    = uint32(0x8CD5)
	glVersion                = uint32(0x1F02)
)

// GL 入口（运行时绑定）。
var (
	glGetString              func(name uint32) *byte
	glViewport               func(x, y, w, h int32)
	glClearColor             func(r, g, b, a float32)
	glClear                  func(mask uint32)
	glScissor                func(x, y, w, h int32)
	glEnable                 func(cap uint32)
	glDisable                func(cap uint32)
	glGenTextures            func(n int32, textures *uint32)
	glBindTexture            func(target, texture uint32)
	glTexImage2D             func(target uint32, level, internalformat, width, height, border int32, format, typ uint32, pixels unsafe.Pointer)
	glTexParameteri          func(target, pname uint32, param int32)
	glGenFramebuffers        func(n int32, ids *uint32)
	glBindFramebuffer        func(target, fb uint32)
	glFramebufferTexture2D   func(target, attachment, textarget, texture uint32, level int32)
	glCheckFramebufferStatus func(target uint32) uint32
	glBlitFramebuffer        func(srcX0, srcY0, srcX1, srcY1, dstX0, dstY0, dstX1, dstY1 int32, mask, filter uint32)
	glDeleteFramebuffers     func(n int32, ids *uint32)
	glDeleteTextures         func(n int32, ids *uint32)
)

// 状态。
var (
	window        *sdl.Window
	rendererReady bool

	stagedValid bool
	stagedFBO   uint32
	stagedTex   uint32
	stagedW     int32
	stagedH     int32

	inFrame    bool
	frameCount uint64

	// 帧节拍（复刻 frame.cpp 的 stage_rate_control）。
	lastTargetFPS float64
	rateEpochNs   int64
	rateTicks     uint64
	nextDueNs     float64

	procStart = time.Now()
	quit      atomic.Bool

	simulateDrag *simState

	// 拖拽状态（消息钩子写）。
	sizemove       atomic.Bool
	sizemoveEnters atomic.Int64
	sizemoveExits  atomic.Int64

	// 统计。
	st struct {
		frames                 int64
		mainFrames             int64
		dragFrames             int64
		framesInWatch          int64
		tickAttempts           int64
		tickRejectedInFrame    int64
		tickRejectedNotDue     int64
		reentryRejects         int64
		swaps                  int64
		snapshots              int64
		nonDragRedraws         int64
		exposedTotal           int64
		exposedLive            int64
		moved                  int64
		resized                int64
		pixelSize              int64
		waitCalls              int64
		waitBlocks             int64
		waitBlockMs            float64
		waitMaxMs              float64
		waitTrue               int64
		waitFalse              int64
		waitReqSum             int64
		waitReqMax             int64
		waitFalseMs            float64
		waitFalseFast          int64
		pollCalls              int64
		pollBlocks             int64
		pollBlockMs            float64
		pollMaxMs              float64
		mainSkipped            int64
		renderFails            int64
		offThread              atomic.Int64
	}
)

func steadyNowNs() int64 {
	return time.Since(procStart).Nanoseconds()
}

// simState 是 -simulate 的状态机：在主线程按时间推进拖拽模拟。
type simState struct {
	hwnd     uintptr
	start    time.Time
	entered  bool
	i        int
	exited   bool
}

func (s *simState) step() {
	now := time.Now()
	if !s.entered {
		if now.Before(s.start) {
			return
		}
		if err := postWindowMessage(s.hwnd, 0x0231); err != nil {
			fmt.Printf("WARN: PostMessage(WM_ENTERSIZEMOVE) 失败: %v\n", err)
		}
		s.entered = true
		s.start = now
		return
	}
	if s.exited {
		return
	}
	if s.i >= 120 {
		if err := postWindowMessage(s.hwnd, 0x0232); err != nil {
			fmt.Printf("WARN: PostMessage(WM_EXITSIZEMOVE) 失败: %v\n", err)
		}
		s.exited = true
		return
	}
	if now.Sub(s.start) < time.Duration(s.i+1)*16*time.Millisecond {
		return
	}
	_ = window.SetSize(int32(960+s.i*2), int32(600+s.i))
	s.i++
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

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
		{"glGetString", &glGetString},
		{"glViewport", &glViewport},
		{"glClearColor", &glClearColor},
		{"glClear", &glClear},
		{"glScissor", &glScissor},
		{"glEnable", &glEnable},
		{"glDisable", &glDisable},
		{"glGenTextures", &glGenTextures},
		{"glBindTexture", &glBindTexture},
		{"glTexImage2D", &glTexImage2D},
		{"glTexParameteri", &glTexParameteri},
		{"glGenFramebuffers", &glGenFramebuffers},
		{"glBindFramebuffer", &glBindFramebuffer},
		{"glFramebufferTexture2D", &glFramebufferTexture2D},
		{"glCheckFramebufferStatus", &glCheckFramebufferStatus},
		{"glBlitFramebuffer", &glBlitFramebuffer},
		{"glDeleteFramebuffers", &glDeleteFramebuffers},
		{"glDeleteTextures", &glDeleteTextures},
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

// ensureStaged 保证 staged 快照的 FBO/纹理与窗口像素尺寸一致。
func ensureStaged(w, h int32) error {
	if stagedFBO != 0 && stagedW == w && stagedH == h {
		return nil
	}
	if stagedFBO != 0 {
		glDeleteFramebuffers(1, &stagedFBO)
		stagedFBO = 0
	}
	if stagedTex != 0 {
		glDeleteTextures(1, &stagedTex)
		stagedTex = 0
	}

	var tex uint32
	glGenTextures(1, &tex)
	if tex == 0 {
		return fmt.Errorf("glGenTextures 返回 0")
	}
	glBindTexture(glTexture2D, tex)
	glTexImage2D(glTexture2D, 0, glRgba8, w, h, 0, glRgba, glUnsignedByte, nil)
	glTexParameteri(glTexture2D, glTextureMinFilter, glNearest)
	glTexParameteri(glTexture2D, glTextureMagFilter, glNearest)
	glTexParameteri(glTexture2D, glTextureWrapS, glClampToEdge)
	glTexParameteri(glTexture2D, glTextureWrapT, glClampToEdge)
	glBindTexture(glTexture2D, 0)

	var fbo uint32
	glGenFramebuffers(1, &fbo)
	if fbo == 0 {
		glDeleteTextures(1, &tex)
		return fmt.Errorf("glGenFramebuffers 返回 0")
	}
	glBindFramebuffer(glFramebuffer, fbo)
	glFramebufferTexture2D(glFramebuffer, glColorAttachment0, glTexture2D, tex, 0)
	status := glCheckFramebufferStatus(glFramebuffer)
	glBindFramebuffer(glFramebuffer, 0)
	if status != glFramebufferComplete {
		glDeleteFramebuffers(1, &fbo)
		glDeleteTextures(1, &tex)
		return fmt.Errorf("staged FBO 不完整: 0x%X", status)
	}

	stagedFBO = fbo
	stagedTex = tex
	stagedW = w
	stagedH = h
	return nil
}

// renderScene 渲染场景到默认帧缓冲（背景 + 随帧数移动的橙色条）。
func renderScene(w, h int32) {
	glBindFramebuffer(glFramebuffer, 0)
	glViewport(0, 0, w, h)
	glDisable(glScissorTest)
	glClearColor(bgR, bgG, bgB, 1)
	glClear(glColorBufferBit)

	const bw = int32(120)
	if w > bw {
		span := int64(w - bw)
		x := int32((int64(frameCount) * 8) % span)
		if x < 0 {
			x = 0
		}
		y := h/2 - 40
		if y < 0 {
			y = 0
		}
		glEnable(glScissorTest)
		glScissor(x, y, bw, 80)
		glClearColor(barR, barG, barB, 1)
		glClear(glColorBufferBit)
		glDisable(glScissorTest)
	}
}

// captureStaged 把默认帧缓冲 1:1 blit 到 staged FBO。
func captureStaged(w, h int32) {
	if err := ensureStaged(w, h); err != nil {
		return
	}
	glDisable(glScissorTest)
	glBindFramebuffer(glReadFramebuffer, 0)
	glBindFramebuffer(glDrawFramebuffer, stagedFBO)
	glBlitFramebuffer(0, 0, w, h, 0, 0, w, h, glColorBufferBit, uint32(glNearest))
	glBindFramebuffer(glReadFramebuffer, 0)
	glBindFramebuffer(glDrawFramebuffer, 0)
	stagedValid = true
	st.snapshots++
}

// redrawLastFrame 清成信箱黑，再把 staged 快照 1:1 锚在左上角画回（不缩放）。
func redrawLastFrame(fw, fh int32) {
	if !stagedValid || stagedFBO == 0 {
		return
	}
	glBindFramebuffer(glFramebuffer, 0)
	glDisable(glScissorTest)
	glViewport(0, 0, fw, fh)
	glClearColor(0, 0, 0, 1)
	glClear(glColorBufferBit)

	cw, ch := stagedW, stagedH
	if cw > fw {
		cw = fw
	}
	if ch > fh {
		ch = fh
	}
	if cw <= 0 || ch <= 0 {
		return
	}
	// GL 原点在左下；取快照顶部 ch 行，放到帧缓冲顶部。
	glBindFramebuffer(glReadFramebuffer, stagedFBO)
	glBindFramebuffer(glDrawFramebuffer, 0)
	glBlitFramebuffer(0, stagedH-ch, cw, stagedH,
		0, fh-ch, cw, fh,
		glColorBufferBit, uint32(glNearest))
	glBindFramebuffer(glReadFramebuffer, 0)
	glBindFramebuffer(glDrawFramebuffer, 0)
}

// stageRateControl 复刻 frame.cpp 的阶段 2：只记账，不睡。
func stageRateControl() {
	nextDueNs = 0
	target := targetFPS
	if !(target > 0) {
		lastTargetFPS = target
		rateEpochNs = 0
		return
	}
	now := steadyNowNs()
	if target != lastTargetFPS {
		rateEpochNs = now
		rateTicks = 0
		lastTargetFPS = target
		return
	}
	if rateEpochNs == 0 {
		rateEpochNs = now
		rateTicks = 0
		nextDueNs = float64(now) + 1e9/target
		return
	}
	rateTicks++
	interval := 1e9 / target
	nextDueNs = float64(rateEpochNs) + float64(rateTicks+1)*interval
}

func hasNextDue() bool {
	return nextDueNs > 0
}

func frameDue() bool {
	if !(nextDueNs > 0) {
		return false
	}
	return float64(steadyNowNs()) >= nextDueNs
}

// runOneFrame 复刻 run_one_frame：整帧 = 渲染 + 快照 + 呈现。
func runOneFrame(fromWatch bool) {
	if inFrame {
		st.reentryRejects++
		return
	}
	inFrame = true
	defer func() { inFrame = false }()

	frameCount++
	stageRateControl()

	fw, fh, err := window.SizeInPixels()
	if err != nil || fw <= 0 || fh <= 0 {
		st.renderFails++
		return
	}
	renderScene(fw, fh)
	captureStaged(fw, fh)
	if err := sdl.GL_SwapWindow(window); err != nil {
		st.renderFails++
		return
	}
	st.swaps++
	st.frames++
	if fromWatch {
		st.dragFrames++
		st.framesInWatch++
	} else {
		st.mainFrames++
	}
}

// tickFrame 复刻 main.cpp 的 drag_tick：三条门控。
func tickFrame() bool {
	st.tickAttempts++
	if inFrame {
		st.tickRejectedInFrame++
		return false
	}
	if !frameDue() {
		st.tickRejectedNotDue++
		return false
	}
	runOneFrame(true)
	return true
}

// onEvent 复刻 engine.cpp 的 expose_watch。
func onEvent(ev *sdl.Event) bool {
	if ev == nil {
		return true
	}
	if !sdl.IsMainThread() {
		st.offThread.Add(1)
		return true
	}
	switch ev.Type {
	case sdl.EVENT_QUIT, sdl.EVENT_WINDOW_CLOSE_REQUESTED:
		quit.Store(true)
		return true
	case sdl.EVENT_KEY_DOWN:
		if ev.KeyboardEvent().Scancode == sdl.SCANCODE_ESCAPE {
			quit.Store(true)
		}
		return true
	}

	var live, moved, resized bool
	switch ev.Type {
	case sdl.EVENT_WINDOW_EXPOSED:
		st.exposedTotal++
		if ev.WindowEvent().Data1 != 0 {
			st.exposedLive++
			live = true
		}
	case sdl.EVENT_WINDOW_MOVED:
		st.moved++
		moved = true
	case sdl.EVENT_WINDOW_RESIZED:
		st.resized++
		resized = true
	case sdl.EVENT_WINDOW_PIXEL_SIZE_CHANGED:
		st.pixelSize++
		resized = true
	default:
		return true
	}
	if !live && !moved && !resized {
		return true
	}
	if window == nil || !rendererReady {
		return true
	}

	if sizemove.Load() {
		// 拖拽中：只由这里补跑整帧。
		tickFrame()
		return true
	}

	// 非拖拽：有快照才重画上一帧 + 呈现。
	if !stagedValid {
		return true
	}
	fw, fh, err := window.SizeInPixels()
	if err != nil || fw <= 0 || fh <= 0 {
		return true
	}
	redrawLastFrame(fw, fh)
	if err := sdl.GL_SwapWindow(window); err != nil {
		return true
	}
	st.swaps++
	st.nonDragRedraws++
	return true
}

func noteEvent(ev *sdl.Event) {
	switch ev.Type {
	case sdl.EVENT_QUIT, sdl.EVENT_WINDOW_CLOSE_REQUESTED:
		quit.Store(true)
	case sdl.EVENT_KEY_DOWN:
		if ev.KeyboardEvent().Scancode == sdl.SCANCODE_ESCAPE {
			quit.Store(true)
		}
	}
}

func pumpEvents() {
	st.pollCalls++
	t0 := time.Now()
	var ev sdl.Event
	for sdl.PollEvent(&ev) {
		noteEvent(&ev)
	}
	dt := float64(time.Since(t0).Microseconds()) / 1000.0
	if dt > 50 {
		st.pollBlocks++
		st.pollBlockMs += dt
		if dt > st.pollMaxMs {
			st.pollMaxMs = dt
		}
	}
}

func waitEventsOrTimeout(timeoutMs int) {
	st.waitCalls++
	// 1ms 的 WaitEventTimeout 在本机会立即返回 false（SDL 的毫秒取整），
	// 外层循环会因此空转。这里直接 Delay 1ms，语义等价且不污染等待统计。
	if timeoutMs <= 1 {
		sdl.Delay(1)
		return
	}
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	var ev sdl.Event
	for {
		d := time.Until(deadline)
		if d <= 0 {
			break
		}
		// 向上取整到毫秒（与 C++ 侧按整数毫秒比较等价，避免亚毫秒截断导致空转）。
		remain := int((d + time.Millisecond - 1) / time.Millisecond)
		st.waitReqSum += int64(remain)
		if int64(remain) > st.waitReqMax {
			st.waitReqMax = int64(remain)
		}
		t0 := time.Now()
		ok := sdl.WaitEventTimeout(&ev, int32(remain))
		dt := float64(time.Since(t0).Microseconds()) / 1000.0
		if dt > 50 {
			st.waitBlocks++
			st.waitBlockMs += dt
			if dt > st.waitMaxMs {
				st.waitMaxMs = dt
			}
		}
		if !ok {
			st.waitFalse++
			st.waitFalseMs += dt
			if dt < 2 {
				st.waitFalseFast++
			}
			break
		}
		st.waitTrue++
		noteEvent(&ev)
	}
}

// waitUntilNextDue 复刻 frame.cpp 的 wait_until_next_due（帧外等 + 泵）。
func waitUntilNextDue() {
	now := float64(steadyNowNs())
	waitNs := nextDueNs - now
	if !(waitNs > 0) {
		pumpEvents()
		return
	}
	waitMs := int(waitNs / 1e6)
	if waitMs < 1 {
		waitMs = 1
	}
	waitEventsOrTimeout(waitMs)
}

func summaryText(seconds float64, elapsed float64) string {
	var b strings.Builder
	fps := 0.0
	if elapsed > 0 {
		fps = float64(st.frames) / elapsed
	}
	fmt.Fprintf(&b, "=== VIS 探针 A2b · 动态拖拽（复刻 LuaWAG）===\n")
	fmt.Fprintf(&b, "运行时长=%.1fs（请求 %.0fs） 目标帧率=%.0f\n", elapsed, seconds, targetFPS)
	fmt.Fprintf(&b, "总帧数=%d  主循环帧=%d  拖拽补跑帧=%d  其中在观察者内=%d  fps=%.1f\n",
		st.frames, st.mainFrames, st.dragFrames, st.framesInWatch, fps)
	fmt.Fprintf(&b, "Swap 次数=%d  快照=%d  非拖拽重画=%d  渲染失败=%d\n",
		st.swaps, st.snapshots, st.nonDragRedraws, st.renderFails)
	fmt.Fprintf(&b, "拖拽补跑尝试=%d  被in_frame拒=%d  未到点拒=%d  重入拒绝=%d\n",
		st.tickAttempts, st.tickRejectedInFrame, st.tickRejectedNotDue, st.reentryRejects)
	fmt.Fprintf(&b, "主循环跳过（被补跑吃掉）=%d\n", st.mainSkipped)
	fmt.Fprintf(&b, "EXPOSED=%d（live-resize=%d） MOVED=%d RESIZED=%d PIXEL_SIZE=%d\n",
		st.exposedTotal, st.exposedLive, st.moved, st.resized, st.pixelSize)
	fmt.Fprintf(&b, "非主线程回调=%d\n", st.offThread.Load())
	fmt.Fprintf(&b, "sizemove 进入=%d  退出=%d\n", sizemoveEnters.Load(), sizemoveExits.Load())
	fmt.Fprintf(&b, "消息钩子：总消息=%d  WM_SIZE=%d  WM_MOVE=%d  WM_PAINT=%d  WM_NCLBUTTONDOWN=%d\n",
		msgTotal.Load(), msgSize.Load(), msgMove.Load(), msgPaint.Load(), msgNcDown.Load())
	fmt.Fprintf(&b, "WaitEventTimeout 调用=%d  返回true=%d  返回false=%d  阻塞>50ms=%d  累计=%.1fms  最大=%.1fms\n",
		st.waitCalls, st.waitTrue, st.waitFalse, st.waitBlocks, st.waitBlockMs, st.waitMaxMs)
	fmt.Fprintf(&b, "  请求等待毫秒: 累计=%d  最大=%d  平均=%.2f  false耗时=%.1fms  false且<2ms=%d\n",
		st.waitReqSum, st.waitReqMax, float64(st.waitReqSum)/float64(max64(st.waitCalls, 1)), st.waitFalseMs, st.waitFalseFast)
	fmt.Fprintf(&b, "PollEvent 轮次=%d  阻塞>50ms=%d  累计=%.1fms  最大=%.1fms\n",
		st.pollCalls, st.pollBlocks, st.pollBlockMs, st.pollMaxMs)
	fmt.Fprintf(&b, "--- 判定提示 ---\n")
	if sizemoveEnters.Load() == 0 {
		fmt.Fprintf(&b, "sizemove 未进入：消息钩子可能没生效，或本次没有拖拽。\n")
	} else if st.dragFrames == 0 {
		fmt.Fprintf(&b, "sizemove 进入过但拖拽补跑帧=0：动态拖拽没跑起来。\n")
	} else {
		fmt.Fprintf(&b, "拖拽期间由观察者补跑了 %d 帧（动态拖拽成立）。\n", st.dragFrames)
	}
	return b.String()
}

func writeStats(text string) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	path := filepath.Join(filepath.Dir(exe), "a2b_stats.txt")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		fmt.Printf("WARN: 写统计文件失败: %v\n", err)
		return
	}
	fmt.Printf("统计已写入: %s\n", path)
}

func main() {
	dllPath := flag.String("dll", "", "SDL3.dll 的路径（留空则用 sdl.Path()）")
	seconds := flag.Float64("seconds", 30, "自动退出时长（秒）")
	simulate := flag.Bool("simulate", false, "不人手拖拽，用 PostMessage 模拟 WM_ENTERSIZEMOVE/WM_EXITSIZEMOVE + 改窗口尺寸")
	flag.Parse()

	fmt.Println("=== VIS 探针 A2b · 动态拖拽（复刻 LuaWAG）===")
	fmt.Printf("GOOS/GOARCH: %s/%s, Go: %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	fmt.Printf("探针开始: %s\n", time.Now().Format(time.RFC3339))

	if *dllPath == "" {
		*dllPath = sdl.Path()
	}
	if err := sdl.LoadLibrary(*dllPath); err != nil {
		fmt.Printf("FAIL: 加载 SDL3.dll 失败: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("SDL 运行时版本: %s\n", sdl.GetVersion().String())

	if err := sdl.Init(sdl.INIT_VIDEO); err != nil {
		fmt.Printf("FAIL: SDL_Init(VIDEO) 失败: %v\n", err)
		os.Exit(1)
	}
	defer sdl.Quit()

	if err := sdl.GL_SetAttribute(sdl.GL_CONTEXT_MAJOR_VERSION, 3); err != nil {
		fmt.Printf("FAIL: %v\n", err)
		os.Exit(1)
	}
	if err := sdl.GL_SetAttribute(sdl.GL_CONTEXT_MINOR_VERSION, 3); err != nil {
		fmt.Printf("FAIL: %v\n", err)
		os.Exit(1)
	}
	if err := sdl.GL_SetAttribute(sdl.GL_CONTEXT_PROFILE_MASK, sdl.GL_CONTEXT_PROFILE_CORE); err != nil {
		fmt.Printf("FAIL: %v\n", err)
		os.Exit(1)
	}
	if err := sdl.GL_SetAttribute(sdl.GL_DOUBLEBUFFER, 1); err != nil {
		fmt.Printf("FAIL: %v\n", err)
		os.Exit(1)
	}

	win, err := sdl.CreateWindow(probeTitle, 960, 600, sdl.WINDOW_OPENGL|sdl.WINDOW_RESIZABLE)
	if err != nil {
		fmt.Printf("FAIL: SDL_CreateWindow 失败: %v\n", err)
		os.Exit(1)
	}
	window = win
	defer window.Destroy()

	ctx, err := sdl.GL_CreateContext(window)
	if err != nil {
		fmt.Printf("FAIL: SDL_GL_CreateContext 失败: %v\n", err)
		os.Exit(1)
	}
	defer sdl.GL_DestroyContext(ctx)

	if err := sdl.GL_SetSwapInterval(0); err != nil {
		fmt.Printf("WARN: GL_SetSwapInterval(0) 失败: %v\n", err)
	}
	if err := bindGL(); err != nil {
		fmt.Printf("FAIL: 绑定 GL 入口失败: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("GL_VERSION: %s\n", goString(glGetString(glVersion)))
	rendererReady = true

	filter := sdl.NewEventFilter(onEvent)
	if err := sdl.AddEventWatch(filter); err != nil {
		fmt.Printf("FAIL: SDL_AddEventWatch 失败: %v\n", err)
		os.Exit(1)
	}
	if err := installMessageHook(*dllPath); err != nil {
		fmt.Printf("WARN: 安装 SDL_SetWindowsMessageHook 失败: %v（动态拖拽不会触发）\n", err)
	} else {
		fmt.Println("SDL_SetWindowsMessageHook 已安装")
		defer uninstallMessageHook()
	}

	fmt.Println("请拖动窗口的右/下边缘或标题栏；松手后恢复正常。")
	fmt.Printf("将在 %.0f 秒后自动退出（Esc 可提前）。\n", *seconds)

	if *simulate {
		hwnd, err := windowHWND(window)
		if err != nil {
			fmt.Printf("FAIL: 取 HWND 失败: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("模拟路径：HWND=0x%X，1 秒后模拟进入拖拽，之后每 16ms 改一次窗口尺寸（在主线程）\n", hwnd)
		simulateDrag = &simState{hwnd: hwnd, start: time.Now().Add(time.Second)}
	}

	start := time.Now()
	deadline := start.Add(time.Duration(*seconds * float64(time.Second)))
	for !quit.Load() && time.Now().Before(deadline) {
		if simulateDrag != nil {
			simulateDrag.step()
		}
		waitUntilNextDue()
		if !hasNextDue() || frameDue() {
			runOneFrame(false)
		} else {
			st.mainSkipped++
		}
	}

	elapsed := time.Since(start).Seconds()
	text := summaryText(*seconds, elapsed)
	fmt.Print(text)
	writeStats(text)
}
