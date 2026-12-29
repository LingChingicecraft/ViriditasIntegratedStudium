// VIS 探针 A3：窗口尺寸语义探针。
//
// 问题（设计文档 §6.2 A3）：
//   - SDL_SetWindowSize 的“请求非命令”语义（返回值只表示没失败，真实尺寸要读回）；
//   - 一帧只应用一次的合并纪律（连续多次改尺寸的真实成本）；
//   - 三独立来源交叉验证窗口尺寸（SDL 窗口坐标 / SDL 像素 / Win32 GetClientRect）；
//   - SDL_SyncWindow 的同步语义与代价。
//
// 判决线（设计文档）：与 C++ 侧数据相符（同步调用噪声级、异步应用 4~18ms）。
//
// 本程序是独立探针：不 import VIS，也不被 VIS import。
package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/Zyko0/go-sdl3/sdl"
)

const probeTitle = "VIS 探针 A3 · 窗口尺寸语义探针"

type reading struct {
	sdlW, sdlH     int32 // SDL_GetWindowSize
	pxW, pxH       int32 // SDL_GetWindowSizeInPixels
	winW, winH     int32 // Win32 GetClientRect
	scale          float32
	density        float32
	highPixelDens  bool
}

func readAll(w *sdl.Window) (reading, error) {
	var r reading
	w1, h1, err := w.Size()
	if err != nil {
		return r, fmt.Errorf("SDL_GetWindowSize: %w", err)
	}
	w2, h2, err := w.SizeInPixels()
	if err != nil {
		return r, fmt.Errorf("SDL_GetWindowSizeInPixels: %w", err)
	}
	ww, wh, err := win32ClientSize(w)
	if err != nil {
		return r, err
	}
	r.sdlW, r.sdlH = w1, h1
	r.pxW, r.pxH = w2, h2
	r.winW, r.winH = ww, wh
	if s, err := w.DisplayScale(); err == nil {
		r.scale = s
	}
	if d, err := w.PixelDensity(); err == nil {
		r.density = d
	}
	r.highPixelDens = w.Flags()&sdl.WINDOW_HIGH_PIXEL_DENSITY != 0
	return r, nil
}

func (r reading) String() string {
	return fmt.Sprintf("SDL窗口=%dx%d  SDL像素=%dx%d  Win32客户区=%dx%d  比例=%.3f  像素密度=%.3f  高密度标志=%v",
		r.sdlW, r.sdlH, r.pxW, r.pxH, r.winW, r.winH, r.scale, r.density, r.highPixelDens)
}

func (r reading) agree() bool {
	return r.sdlW == r.pxW && r.sdlW == r.winW && r.sdlH == r.pxH && r.sdlH == r.winH
}

func (r reading) equals(w, h int32) bool {
	return r.sdlW == w && r.sdlH == h && r.pxW == w && r.pxH == h && r.winW == w && r.winH == h
}

// drainEvents 排空事件队列，返回窗口尺寸类事件计数。
func drainEvents() (resized, pixelChanged, other int) {
	var ev sdl.Event
	for sdl.PollEvent(&ev) {
		switch ev.Type {
		case sdl.EVENT_WINDOW_RESIZED:
			resized++
		case sdl.EVENT_WINDOW_PIXEL_SIZE_CHANGED:
			pixelChanged++
		default:
			other++
		}
	}
	return
}

func setSize(w *sdl.Window, width, height int32) (float64, error) {
	t0 := time.Now()
	err := w.SetSize(width, height)
	ms := float64(time.Since(t0).Microseconds()) / 1000.0
	return ms, err
}

func syncWin(w *sdl.Window) (float64, error) {
	t0 := time.Now()
	err := w.Sync()
	ms := float64(time.Since(t0).Microseconds()) / 1000.0
	return ms, err
}

// waitApplied 轮询直到三源都等于目标；返回耗时(ms)与是否成功。
func waitApplied(w *sdl.Window, targetW, targetH int32, timeout time.Duration) (float64, bool) {
	start := time.Now()
	deadline := start.Add(timeout)
	for {
		r, err := readAll(w)
		if err == nil && r.equals(targetW, targetH) {
			return float64(time.Since(start).Microseconds()) / 1000.0, true
		}
		if time.Now().After(deadline) {
			return float64(time.Since(start).Microseconds()) / 1000.0, false
		}
		time.Sleep(time.Millisecond)
	}
}

func stats(v []float64) (min, avg, max float64) {
	if len(v) == 0 {
		return 0, 0, 0
	}
	min, max = v[0], v[0]
	var sum float64
	for _, x := range v {
		if x < min {
			min = x
		}
		if x > max {
			max = x
		}
		sum += x
	}
	return min, sum / float64(len(v)), max
}

func main() {
	dllPath := flag.String("dll", "", "SDL3.dll 的路径（留空则用 sdl.Path()）")
	trials := flag.Int("trials", 20, "延迟试验次数")
	flag.Parse()

	fmt.Println("=== VIS 探针 A3 · 窗口尺寸语义探针 ===")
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

	win, err := sdl.CreateWindow(probeTitle, 800, 600, sdl.WINDOW_RESIZABLE)
	if err != nil {
		fmt.Printf("FAIL: SDL_CreateWindow 失败: %v\n", err)
		os.Exit(1)
	}
	defer win.Destroy()
	// 让窗口先呈现/装饰，避免首帧尺寸未定。
	sdl.Delay(200)
	drainEvents()

	// ---------------------------------------------------------------- 1. 初始三源
	fmt.Println("\n--- 1. 初始三源 ---")
	r, err := readAll(win)
	if err != nil {
		fmt.Printf("FAIL: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("   " + r.String())
	fmt.Printf("   三源一致=%v\n", r.agree())

	// ---------------------------------------------------------------- 2. 单位与同步性
	fmt.Println("\n--- 2. SetWindowSize(1024,768) 立刻读（单位 + 同步性）---")
	ms, err := setSize(win, 1024, 768)
	if err != nil {
		fmt.Printf("FAIL: SetSize: %v\n", err)
	}
	fmt.Printf("   SetSize 调用耗时=%.3f ms\n", ms)
	r, _ = readAll(win)
	fmt.Println("   立刻读: " + r.String())
	fmt.Printf("   立刻读等于请求=%v\n", r.equals(1024, 768))
	lat, ok := waitApplied(win, 1024, 768, 500*time.Millisecond)
	fmt.Printf("   到三源一致耗时=%.3f ms (成功=%v)\n", lat, ok)
	if _, err := syncWin(win); err != nil {
		fmt.Printf("   WARN: Sync: %v\n", err)
	}
	drainEvents()

	// ---------------------------------------------------------------- 3. 延迟试验
	fmt.Println("\n--- 3. 延迟试验（交替尺寸，测量“立刻读是否已是新值”与到点耗时）---")
	var immediateHits int
	var latencies, syncCosts []float64
	var syncAfterOK int
	var eventResized, eventPixel int
	for i := 0; i < *trials; i++ {
		tw := int32(960 + i*8)
		th := int32(600 + i*4)
		drainEvents()
		if _, err := setSize(win, tw, th); err != nil {
			fmt.Printf("FAIL: SetSize: %v\n", err)
			break
		}
		rr, err := readAll(win)
		if err == nil && rr.equals(tw, th) {
			immediateHits++
		}
		l, ok := waitApplied(win, tw, th, 500*time.Millisecond)
		latencies = append(latencies, l)
		if !ok {
			fmt.Printf("   WARN: 第 %d 次未在 500ms 内到达 %dx%d\n", i, tw, th)
		}
		sms, serr := syncWin(win)
		syncCosts = append(syncCosts, sms)
		if serr == nil {
			if rr2, err := readAll(win); err == nil && rr2.equals(tw, th) {
				syncAfterOK++
			}
		}
		// 等一拍，再排空尺寸事件
		sdl.Delay(5)
		res, pix, _ := drainEvents()
		eventResized += res
		eventPixel += pix
	}
	lmin, lavg, lmax := stats(latencies)
	smin, savg, smax := stats(syncCosts)
	fmt.Printf("   立刻读==请求: %d/%d\n", immediateHits, *trials)
	fmt.Printf("   到三源一致耗时: 最小=%.3f 平均=%.3f 最大=%.3f ms\n", lmin, lavg, lmax)
	fmt.Printf("   SyncWindow 耗时: 最小=%.4f 平均=%.4f 最大=%.4f ms；Sync 后一致=%d/%d\n",
		smin, savg, smax, syncAfterOK, *trials)
	fmt.Printf("   尺寸事件: WINDOW_RESIZED=%d  PIXEL_SIZE_CHANGED=%d（共 %d 次试验）\n",
		eventResized, eventPixel, *trials)

	// ---------------------------------------------------------------- 4. 合并纪律
	fmt.Println("\n--- 4. 一帧内多次 SetWindowSize 的成本（合并纪律）---")
	// 4a：3 次连续调用（无 Sync）
	drainEvents()
	var totalA float64
	for _, sz := range [][2]int32{{1100, 700}, {1150, 720}, {1200, 760}} {
		m, err := setSize(win, sz[0], sz[1])
		if err != nil {
			fmt.Printf("FAIL: SetSize: %v\n", err)
		}
		totalA += m
	}
	la, oka := waitApplied(win, 1200, 760, 500*time.Millisecond)
	fmt.Printf("   连续 3 次 SetSize 总耗时=%.3f ms；最终一致=%v（等待 %.3f ms）\n", totalA, oka, la)
	if _, err := syncWin(win); err != nil {
		fmt.Printf("WARN: %v\n", err)
	}
	drainEvents()

	// 4b：3 次调用，每次后跟 Sync（逐次应用）
	var totalB, syncB float64
	for _, sz := range [][2]int32{{1100, 700}, {1150, 720}, {1200, 760}} {
		m, err := setSize(win, sz[0], sz[1])
		if err != nil {
			fmt.Printf("FAIL: SetSize: %v\n", err)
		}
		totalB += m
		s, _ := syncWin(win)
		syncB += s
	}
	fmt.Printf("   3 次 SetSize+Sync 总耗时=%.3f ms（其中 Sync %.4f ms）\n", totalB+syncB, syncB)
	drainEvents()

	// ---------------------------------------------------------------- 5. 请求非命令
	fmt.Println("\n--- 5. 请求非命令：超大/过小请求 ---")
	for _, sz := range [][2]int32{{8000, 6000}, {200, 100}, {640, 480}} {
		drainEvents()
		m, err := setSize(win, sz[0], sz[1])
		if err != nil {
			fmt.Printf("   SetSize(%d,%d): 返回错误 %v（耗时 %.3f ms）\n", sz[0], sz[1], err, m)
		}
		rr, err := readAll(win)
		if err != nil {
			fmt.Printf("   FAIL: %v\n", err)
			continue
		}
		fmt.Printf("   请求 %dx%d → 立刻读: %s（等于请求=%v）\n", sz[0], sz[1], rr.String(), rr.equals(sz[0], sz[1]))
		sdl.Delay(100)
		drainEvents()
		rr, _ = readAll(win)
		fmt.Printf("             100ms 后读: SDL窗口=%dx%d SDL像素=%dx%d Win32=%dx%d\n",
			rr.sdlW, rr.sdlH, rr.pxW, rr.pxH, rr.winW, rr.winH)
		if _, err := syncWin(win); err != nil {
			fmt.Printf("   WARN: %v\n", err)
		}
	}

	// 恢复初始尺寸并收尾
	_, _ = setSize(win, 800, 600)
	_, _ = syncWin(win)
	drainEvents()

	fmt.Println("\n=== 判定提示 ===")
	fmt.Println("- 三源一致=是 ⇒ 三条独立来源互相验证通过；")
	fmt.Println("- 立刻读==请求 或 到点耗时在噪声级 ⇒ 与 C++ 侧“同步调用噪声级”一致；")
	fmt.Println("- 到点耗时 4~18ms ⇒ 与 C++ 侧“异步应用 4~18ms”一致；")
	fmt.Println("- SyncWindow 单次 0.001ms 量级 ⇒ 与 C++ 侧一致；")
	fmt.Println("- 连续 3 次 SetSize 成本 ≈ 3× 单次 ⇒ 支持“一帧只应用一次（合并请求、取最新值）”的纪律。")
	fmt.Println("=== 探针结束 ===")
}
