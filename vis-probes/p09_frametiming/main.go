// VIS 探针 B2：帧计时探针。
//
// 问题（设计文档 §6.3 B2）：
//   - SwapInterval 行为（0 / 1 / -1 adaptive）；
//   - 呼吸循环（SDL_WaitEvent 阻塞待事件 + 脏标记重绘）的待机功耗。
//
// 判决线（设计文档）：待机 CPU ≈ 0%；vsync 下帧时间稳定。
//
// 判定标准（先于运行写定）：
//   - 呼吸循环待机 CPU ≤ 1.0%（进程 CPU 时间 / 墙钟时间，单核百分比）；
//   - vsync=1：SwapInterval 回读为 1，帧间隔均值在显示刷新周期的 ±10% 内，
//     标准差 ≤ 2.0 ms，最大值 ≤ 1.5×周期 + 2 ms；
//   - vsync=0：SwapWindow 平均耗时 < 2.0 ms，帧间隔均值 < 周期/2
//     （证明 SwapInterval=0 确实关掉了节流）；
//   - -1（adaptive）只记录，不作为判决项（平台/驱动可能不支持）。
//
// 本探针全自动：建 640×480 GL 3.3 core 窗口，测完自动退出。
// 本程序是独立探针：不 import VIS，也不被 VIS import。
package main

import (
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"time"
	"unsafe"

	"github.com/Zyko0/go-sdl3/sdl"
	"github.com/ebitengine/purego"
)

const probeTitle = "VIS 探针 B2 · 帧计时探针"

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
	glColorBufferBit = 0x00004000
	glVersion        = 0x1F02
)

var (
	pGetString  func(name uint32) *byte
	pViewport   func(x, y, w, h int32)
	pClearColor func(r, g, b, a float32)
	pClear      func(mask uint32)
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

// ---------- 事件泵 ----------

var errUserClosed = errors.New("用户关闭窗口或按 Esc")

// isQuitEvent 判断事件是否表示用户要求退出。
func isQuitEvent(ev *sdl.Event) bool {
	switch ev.Type {
	case sdl.EVENT_QUIT, sdl.EVENT_WINDOW_CLOSE_REQUESTED:
		return true
	case sdl.EVENT_KEY_DOWN:
		return ev.KeyboardEvent().Scancode == sdl.SCANCODE_ESCAPE
	}
	return false
}

// pumpEvents 在测量循环里保持窗口消息泵存活（否则 Windows 会把窗口标成“未响应”）。
func pumpEvents() error {
	var ev sdl.Event
	for sdl.PollEvent(&ev) {
		if isQuitEvent(&ev) {
			return errUserClosed
		}
	}
	return nil
}

// ---------- 帧统计 ----------

type frameStats struct {
	n                   int
	mean, median        float64
	stddev, p5, p95     float64
	min, max            float64
	swapMean, swapMax   float64
	intervals, swaps    []float64
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Round(p * float64(len(sorted)-1)))
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func computeStats(intervals, swaps []float64) frameStats {
	s := frameStats{n: len(intervals), intervals: intervals, swaps: swaps}
	if len(intervals) == 0 {
		return s
	}
	sum := 0.0
	sorted := append([]float64(nil), intervals...)
	sort.Float64s(sorted)
	for _, v := range intervals {
		sum += v
	}
	s.mean = sum / float64(len(intervals))
	s.median = percentile(sorted, 0.5)
	s.min = sorted[0]
	s.max = sorted[len(sorted)-1]
	s.p5 = percentile(sorted, 0.05)
	s.p95 = percentile(sorted, 0.95)
	var sq float64
	for _, v := range intervals {
		d := v - s.mean
		sq += d * d
	}
	s.stddev = math.Sqrt(sq / float64(len(intervals)))
	if len(swaps) > 0 {
		sw := 0.0
		for _, v := range swaps {
			sw += v
			if v > s.swapMax {
				s.swapMax = v
			}
		}
		s.swapMean = sw / float64(len(swaps))
	}
	return s
}

// measureFrames 假定 swap interval 已经设好；先热身 30 帧（让 DWM/窗口动画稳定），再记录 frames 帧。
// 每帧都泵一次事件，保持窗口响应（否则 5 秒不泵消息 Windows 会显示“未响应”）。
func measureFrames(win *sdl.Window, frames int) (frameStats, error) {
	for i := 0; i < 30; i++ {
		if err := pumpEvents(); err != nil {
			return frameStats{}, err
		}
		pClearColor(0.05, 0.07, 0.10, 1)
		pClear(glColorBufferBit)
		if err := sdl.GL_SwapWindow(win); err != nil {
			return frameStats{}, err
		}
	}
	starts := make([]time.Time, frames)
	swaps := make([]float64, frames)
	for i := 0; i < frames; i++ {
		if err := pumpEvents(); err != nil {
			return frameStats{}, err
		}
		starts[i] = time.Now()
		pClearColor(float32(0.05+0.001*float64(i%10)), 0.07, 0.10, 1)
		pClear(glColorBufferBit)
		sw0 := time.Now()
		if err := sdl.GL_SwapWindow(win); err != nil {
			return frameStats{}, err
		}
		swaps[i] = float64(time.Since(sw0).Microseconds()) / 1000.0
	}
	intervals := make([]float64, 0, frames-1)
	for i := 1; i < frames; i++ {
		intervals = append(intervals, float64(starts[i].Sub(starts[i-1]).Microseconds())/1000.0)
	}
	return computeStats(intervals, swaps), nil
}

// ---------- 待机 CPU ----------

func drainEvents() int {
	var ev sdl.Event
	n := 0
	for sdl.PollEvent(&ev) {
		n++
	}
	return n
}

// measureBreathingIdle 模拟呼吸循环的待机段：只等事件，不重绘。
func measureBreathingIdle(duration time.Duration) (cpuPct float64, events int, err error) {
	drainEvents()
	cpu0, err := processCPUTime()
	if err != nil {
		return 0, 0, err
	}
	var ev sdl.Event
	t0 := time.Now()
	for time.Since(t0) < duration {
		if sdl.WaitEventTimeout(&ev, 500) {
			events++
			if isQuitEvent(&ev) {
				return 0, events, errUserClosed
			}
		}
	}
	cpu1, err := processCPUTime()
	if err != nil {
		return 0, events, err
	}
	wall := time.Since(t0).Seconds()
	if wall <= 0 {
		return 0, events, nil
	}
	return (cpu1 - cpu0) / wall * 100, events, nil
}

// measurePolling 是对照组：PollEvent + Delay(1) 的轮询循环。
func measurePolling(duration time.Duration) (cpuPct float64, events int, err error) {
	drainEvents()
	cpu0, err := processCPUTime()
	if err != nil {
		return 0, 0, err
	}
	var ev sdl.Event
	t0 := time.Now()
	for time.Since(t0) < duration {
		for sdl.PollEvent(&ev) {
			events++
			if isQuitEvent(&ev) {
				return 0, events, errUserClosed
			}
		}
		sdl.Delay(1)
	}
	cpu1, err := processCPUTime()
	if err != nil {
		return 0, events, err
	}
	wall := time.Since(t0).Seconds()
	if wall <= 0 {
		return 0, events, nil
	}
	return (cpu1 - cpu0) / wall * 100, events, nil
}

// ---------- main ----------

func main() {
	dllPath := flag.String("dll", "", "SDL3.dll 的路径（留空则用 sdl.Path()）")
	frames := flag.Int("frames", 120, "SwapInterval 0/1 记录的帧数")
	adaptiveFrames := flag.Int("adaptive-frames", 60, "SwapInterval -1（adaptive）记录的帧数")
	idleMs := flag.Int("idle-ms", 3000, "呼吸循环待机测量时长（毫秒）")
	pollMs := flag.Int("poll-ms", 1500, "轮询对照组测量时长（毫秒）")
	skipIdle := flag.Bool("skip-idle", false, "跳过待机 CPU 测量（只测帧计时）")
	noRaise := flag.Bool("no-raise", false, "不把窗口提到前台（默认会 Raise，vsync 更稳但会抢焦点）")
	flag.Parse()

	logFile, _ = os.Create("b2_frametiming.txt")
	defer func() {
		if logFile != nil {
			_ = logFile.Close()
		}
	}()

	logf("=== VIS 探针 B2 · 帧计时探针 ===\n")
	logf("GOOS/GOARCH: %s/%s, Go: %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	logf("开始: %s\n", time.Now().Format(time.RFC3339))

	if *dllPath == "" {
		*dllPath = sdl.Path()
	}
	if err := sdl.LoadLibrary(*dllPath); err != nil {
		logf("FAIL: 加载 SDL3.dll 失败: %v\n", err)
		os.Exit(1)
	}
	logf("SDL 版本: %s\n", sdl.GetVersion().String())

	if err := sdl.Init(sdl.INIT_VIDEO); err != nil {
		logf("FAIL: SDL_Init(VIDEO): %v\n", err)
		os.Exit(1)
	}
	defer sdl.Quit()

	if err := sdl.GL_SetAttribute(sdl.GL_CONTEXT_MAJOR_VERSION, 3); err != nil {
		logf("FAIL: GL_CONTEXT_MAJOR_VERSION: %v\n", err)
		os.Exit(1)
	}
	if err := sdl.GL_SetAttribute(sdl.GL_CONTEXT_MINOR_VERSION, 3); err != nil {
		logf("FAIL: GL_CONTEXT_MINOR_VERSION: %v\n", err)
		os.Exit(1)
	}
	if err := sdl.GL_SetAttribute(sdl.GL_CONTEXT_PROFILE_MASK, sdl.GL_CONTEXT_PROFILE_CORE); err != nil {
		logf("FAIL: GL_CONTEXT_PROFILE_MASK: %v\n", err)
		os.Exit(1)
	}
	if err := sdl.GL_SetAttribute(sdl.GL_DOUBLEBUFFER, 1); err != nil {
		logf("FAIL: GL_DOUBLEBUFFER: %v\n", err)
		os.Exit(1)
	}

	win, err := sdl.CreateWindow(probeTitle, 640, 480, sdl.WINDOW_OPENGL|sdl.WINDOW_RESIZABLE)
	if err != nil {
		logf("FAIL: CreateWindow: %v\n", err)
		os.Exit(1)
	}
	defer win.Destroy()

	ctx, err := sdl.GL_CreateContext(win)
	if err != nil {
		logf("FAIL: GL_CreateContext: %v\n", err)
		os.Exit(1)
	}
	defer sdl.GL_DestroyContext(ctx)

	if err := bindGL(); err != nil {
		logf("FAIL: 绑定 GL 入口: %v\n", err)
		os.Exit(1)
	}
	logf("GL_VERSION: %s\n", goString(pGetString(glVersion)))

	// 显示刷新率：优先用精确分子/分母。
	refresh := 0.0
	disp := sdl.GetDisplayForWindow(win)
	if mode, merr := disp.CurrentDisplayMode(); merr == nil && mode != nil {
		refresh = float64(mode.RefreshRate)
		if mode.RefreshRateNumerator > 0 && mode.RefreshRateDenominator > 0 {
			refresh = float64(mode.RefreshRateNumerator) / float64(mode.RefreshRateDenominator)
		}
		logf("显示模式: %dx%d  refresh=%.3f Hz（num=%d den=%d）\n",
			mode.W, mode.H, refresh, mode.RefreshRateNumerator, mode.RefreshRateDenominator)
	} else {
		logf("WARN: 获取显示模式失败: %v\n", merr)
	}
	if refresh <= 0 {
		refresh = 60
		logf("WARN: 刷新率未知，按 60 Hz 估算\n")
	}
	expectedMs := 1000.0 / refresh
	logf("期望 vsync 帧间隔: %.3f ms（%.3f Hz）\n", expectedMs, refresh)

	// 让窗口拿到前台，避免被遮挡时 DWM 节流；不强行置顶（不打扰用户）。
	if !*noRaise {
		if err := win.Raise(); err != nil {
			logf("WARN: RaiseWindow 失败: %v\n", err)
		}
		sdl.Delay(150)
	}
	if fg, fghwnd, ourhwnd := isOurWindowForeground(win); fg {
		logf("前台窗口检查: 本窗口在前台（hwnd=0x%X）\n", ourhwnd)
	} else {
		logf("WARN: 前台窗口检查: 本窗口不在前台（fg=0x%X our=0x%X）\n", fghwnd, ourhwnd)
	}

	// ---------- 1. SwapInterval 0 / 1 / -1 ----------
	results := map[int32]frameStats{}
	readbacks := map[int32]int32{}
	setErrors := map[int32]error{}

	logf("\n--- 1. SwapInterval 行为 ---\n")
	for _, interval := range []int32{0, 1, -1} {
		if err := sdl.GL_SetSwapInterval(interval); err != nil {
			setErrors[interval] = err
			logf("SwapInterval(%d): 设置失败: %v\n", interval, err)
			continue
		}
		got, gerr := sdl.GL_GetSwapInterval()
		if gerr != nil {
			logf("SwapInterval(%d): GetSwapInterval 失败: %v\n", interval, gerr)
		} else {
			readbacks[interval] = got
			logf("SwapInterval(%d): 设置成功，回读=%d\n", interval, got)
		}
		n := *frames
		if interval == -1 {
			n = *adaptiveFrames
		}
		st, merr := measureFrames(win, n)
		if merr != nil {
			if errors.Is(merr, errUserClosed) {
				logf("用户关闭窗口/按 Esc，提前结束\n")
				os.Exit(2)
			}
			logf("FAIL: 帧测量失败: %v\n", merr)
			os.Exit(1)
		}
		results[interval] = st
		logf("  n=%d  帧间隔 ms: mean=%.3f median=%.3f stddev=%.3f p5=%.3f p95=%.3f min=%.3f max=%.3f\n",
			st.n, st.mean, st.median, st.stddev, st.p5, st.p95, st.min, st.max)
		logf("  SwapWindow ms: mean=%.3f max=%.3f\n", st.swapMean, st.swapMax)

		if interval == 1 {
			// 写出逐帧数据，便于事后复核。
			if f, ferr := os.Create("b2_frames.csv"); ferr == nil {
				_, _ = f.WriteString("frame,interval_ms,swap_ms\n")
				for i := 0; i < len(st.intervals) && i < len(st.swaps); i++ {
					_, _ = fmt.Fprintf(f, "%d,%.3f,%.3f\n", i, st.intervals[i], st.swaps[i])
				}
				_ = f.Close()
			}
		}
	}

	// vsync=1 稳定性判定
	vsyncOK := false
	if st1, ok := results[1]; ok && readbacks[1] == 1 {
		meanOK := st1.mean >= expectedMs*0.9 && st1.mean <= expectedMs*1.1
		stdOK := st1.stddev <= 2.0
		maxOK := st1.max <= expectedMs*1.5+2.0
		vsyncOK = meanOK && stdOK && maxOK
		logf("\nvsync=1 判定: 均值±10%%=%v（mean=%.3f vs expected=%.3f） stddev≤2ms=%v（%.3f） max≤1.5×周期+2ms=%v（%.3f）\n",
			meanOK, st1.mean, expectedMs, stdOK, st1.stddev, maxOK, st1.max)
	} else {
		logf("\nvsync=1 判定: 未取得有效结果\n")
	}

	// vsync=0 判定
	offOK := false
	if st0, ok := results[0]; ok && readbacks[0] == 0 {
		fastSwap := st0.swapMean < 2.0
		fastFrame := st0.mean < expectedMs/2
		offOK = fastSwap && fastFrame
		logf("vsync=0 判定: SwapWindow 均值<2ms=%v（%.3f） 帧间隔<周期/2=%v（%.3f < %.3f）\n",
			fastSwap, st0.swapMean, fastFrame, st0.mean, expectedMs/2)
	} else {
		logf("vsync=0 判定: 未取得有效结果\n")
	}

	// ---------- 2. 呼吸循环待机 CPU ----------
	idleOK := true
	idleCPU := 0.0
	pollCPU := 0.0
	if !*skipIdle {
		logf("\n--- 2. 呼吸循环待机 CPU ---\n")
		var err error
		idleCPU, _, err = measureBreathingIdle(time.Duration(*idleMs) * time.Millisecond)
		if err != nil {
			if errors.Is(err, errUserClosed) {
				logf("用户关闭窗口/按 Esc，提前结束\n")
				os.Exit(2)
			}
			logf("WARN: 待机 CPU 测量失败: %v\n", err)
			idleOK = false
		} else {
			logf("呼吸循环（WaitEventTimeout 500ms，无重绘）%d ms: 进程 CPU=%.4f%%\n", *idleMs, idleCPU)
			idleOK = idleCPU <= 1.0
		}
		if *pollMs > 0 {
			var perr error
			pollCPU, _, perr = measurePolling(time.Duration(*pollMs) * time.Millisecond)
			if perr != nil {
				if errors.Is(perr, errUserClosed) {
					logf("用户关闭窗口/按 Esc，提前结束\n")
					os.Exit(2)
				}
				logf("WARN: 轮询对照组测量失败: %v\n", perr)
			} else {
				logf("轮询对照组（PollEvent + Delay(1)）%d ms: 进程 CPU=%.4f%%\n", *pollMs, pollCPU)
			}
		}
		logf("待机 CPU 判定: ≤1.0%%=%v（%.4f%%）\n", idleOK, idleCPU)
	}

	pass := vsyncOK && offOK && idleOK
	logf("\n=== 判定 ===\n")
	logf("vsync 帧时间稳定: %v\n", vsyncOK)
	logf("SwapInterval=0 关闭节流: %v\n", offOK)
	if !*skipIdle {
		logf("呼吸循环待机 CPU ≤1%%: %v（%.4f%%）\n", idleOK, idleCPU)
	}
	if pass {
		logf("PASS\n")
	} else {
		logf("FAIL\n")
	}

	if exe, err := os.Executable(); err == nil {
		summary := fmt.Sprintf("vsyncOK=%v offOK=%v idleOK=%v idleCPU=%.4f pollCPU=%.4f expectedMs=%.3f\n",
			vsyncOK, offOK, idleOK, idleCPU, pollCPU, expectedMs)
		_ = os.WriteFile(filepath.Join(filepath.Dir(exe), "b2_summary.txt"), []byte(summary), 0o644)
	}

	if !pass {
		os.Exit(1)
	}
	logf("=== 探针结束 ===\n")
}
