// VIS 探针 A6：坐标链探针。
//
// 问题（设计文档 §6.2 A6）：y 方向翻转、DPI 缩放换算，纯算术验证。
// 判决线：400/400 网格钉死，读回与算术一致；进 CI（编辑器 UI 永处于 dst.b=0
// 掩盖区，该类错误不会自然现身，必须主动测）。
//
// 本探针分三部分：
//   1. 纯算术：按 C++ 侧《坐标系链条》复刻 from_rects / framebuffer_box_for，
//      跑 4×4 render 尺寸 × 5×5 窗口尺寸 = 400 组组合（含非零信箱 dst.b）；
//   2. DPI 换算算术：多组 DIP 尺寸 × 缩放比例（1.0~3.0）验证像素=round(DIP×scale)
//      与“逻辑→DIP→像素”和“逻辑→像素”等价；
//   3. 真实 GL 读回（需要桌面会话）：640×480 窗口里放 1920×1080 render（信箱
//      dst.b=60），用 scissor+clear 画非对称标记，glReadPixels 读回，验证
//      “读回像素 == 算术预测”，并验证上/下方向（逻辑上 → GL 高行）。
//
// -arithmetic-only 只跑第 1、2 部分（无窗口、无 GL），适合 CI。
//
// 本程序是独立探针：不 import VIS，也不被 VIS import。
package main

import (
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"time"
	"unsafe"

	"github.com/Zyko0/go-sdl3/sdl"
	"github.com/ebitengine/purego"
)

const probeTitle = "VIS 探针 A6 · 坐标链探针"

// ---------- 坐标链（与 C++ 侧 space/rect.hpp、space/viewport.hpp 同式） ----------

type rect struct {
	l, b, w, h float64
}

func (r rect) top() float64 { return r.b + r.h }

type scale2 struct {
	x, y float64
}

func mapScale(src, dst rect) scale2 {
	if src.w <= 0 || src.h <= 0 {
		return scale2{}
	}
	return scale2{x: dst.w / src.w, y: dst.h / src.h}
}

// transform 是 2×3 仿射矩阵；from_rects 保证 m01==m10==0。
type transform struct {
	m00, m01, m10, m11, m02, m12 float64
}

// fromRects：把 src（逻辑坐标，中心原点、+y 向上）铺满 dst（窗口坐标，+y 向下）。
// 第一次 y 翻转就在这里：m11 = -s.y。
func fromRects(src, dst rect) transform {
	s := mapScale(src, dst)
	return transform{
		m00: s.x,
		m01: 0,
		m10: 0,
		m11: -s.y,
		m02: dst.l - src.l*s.x,
		m12: dst.b + src.top()*s.y,
	}
}

func (t transform) applyX(x, y float64) float64 { return t.m00*x + t.m01*y + t.m02 }
func (t transform) applyY(x, y float64) float64 { return t.m10*x + t.m11*y + t.m12 }
func (t transform) unapplyX(wx, wy float64) float64 {
	return (wx - t.m02) / t.m00
}
func (t transform) unapplyY(wx, wy float64) float64 {
	return (wy - t.m12) / t.m11
}

// framebufferBox：窗口坐标矩形 → GL 帧缓冲矩形（左下原点、+y 向上）。
// 第二次 y 翻转在这里：y = fb_h − (b + h)。
type fbBox struct {
	x, y, w, h int
	fbW, fbH   int
}

func roundHalfUp(v float64) int { return int(math.Floor(v + 0.5)) }

func framebufferBoxFor(r rect, fbW, fbH float64) fbBox {
	b := fbBox{fbW: roundHalfUp(fbW), fbH: roundHalfUp(fbH)}
	b.x = roundHalfUp(r.l)
	b.w = roundHalfUp(r.w)
	b.h = roundHalfUp(r.h)
	b.y = b.fbH - (roundHalfUp(r.b) + b.h)
	return b
}

// letterboxViewport：把 render（逻辑坐标、中心原点）按 letterbox 装进窗口。
// 返回的是窗口坐标矩形（+y 向下，b = 距窗口顶）。
func letterboxViewport(render rect, winW, winH float64) rect {
	if render.w <= 0 || render.h <= 0 || winW <= 0 || winH <= 0 {
		return rect{}
	}
	s := math.Min(winW/render.w, winH/render.h)
	w := render.w * s
	h := render.h * s
	return rect{l: (winW - w) / 2, b: (winH - h) / 2, w: w, h: h}
}

func approx(a, b float64) bool {
	const eps = 1e-6
	diff := math.Abs(a - b)
	scale := math.Max(1, math.Max(math.Abs(a), math.Abs(b)))
	return diff <= eps*scale
}

type point struct{ x, y float64 }

// ---------- 日志 ----------

var logFile *os.File

func logf(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	fmt.Print(line)
	if logFile != nil {
		_, _ = logFile.WriteString(line)
	}
}

// ---------- GL 运行时绑定（core 3.3） ----------

const (
	glColorBufferBit = 0x00004000
	glScissorTest    = 0x0C11
	glViewport       = 0x0BA2
	glRgba           = 0x1908
	glUnsignedByte   = 0x1401
	glVersion        = 0x1F02
	glNoError        = 0
)

var (
	pGetString   func(name uint32) *byte
	pGetIntegerv func(pname uint32, data *int32)
	pGetError    func() uint32
	pViewport    func(x, y, w, h int32)
	pScissor     func(x, y, w, h int32)
	pEnable      func(cap uint32)
	pDisable     func(cap uint32)
	pClearColor  func(r, g, b, a float32)
	pClear       func(mask uint32)
	pFinish      func()
	pReadPixels  func(x, y, width, height int32, format, typ uint32, pixels unsafe.Pointer)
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
		{"glGetError", &pGetError},
		{"glViewport", &pViewport},
		{"glScissor", &pScissor},
		{"glEnable", &pEnable},
		{"glDisable", &pDisable},
		{"glClearColor", &pClearColor},
		{"glClear", &pClear},
		{"glFinish", &pFinish},
		{"glReadPixels", &pReadPixels},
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

// ---------- 纯算术：400 组合网格 ----------

type gridResult struct {
	total, ok int
	failures  []string
}

func runChainGrid() gridResult {
	renderWs := []float64{1920, 1280, 800, 640}
	renderHs := []float64{1080, 720, 600, 480}
	winWs := []float64{1920, 1280, 1024, 800, 640}
	winHs := []float64{1080, 720, 768, 600, 480}

	res := gridResult{}
	for _, rw := range renderWs {
		for _, rh := range renderHs {
			for _, ww := range winWs {
				for _, wh := range winHs {
					res.total++
					render := rect{l: -rw / 2, b: -rh / 2, w: rw, h: rh}
					dst := rect{l: 0, b: 0, w: ww, h: wh}
					tr := fromRects(render, dst)
					bad := ""

					// x：左→0，右→ww
					if !approx(tr.applyX(render.l, 0), 0) || !approx(tr.applyX(render.l+render.w, 0), ww) {
						bad = "x 映射"
					}
					// 第一次 y 翻转：逻辑上 → 窗口 0，逻辑下 → 窗口 wh（窗口 +y 向下）
					if bad == "" && (!approx(tr.applyY(0, render.top()), 0) || !approx(tr.applyY(0, render.b), wh)) {
						bad = "y 方向"
					}
					if bad == "" && !(tr.m11 < 0) {
						bad = "m11 非负"
					}
					// 往返：窗口 → 逻辑
					if bad == "" {
						pts := []point{
							{0, 0},
							{render.l, render.b},
							{render.l + render.w, render.b},
							{render.l, render.top()},
							{render.l + render.w, render.top()},
						}
						for _, p := range pts {
							wx := tr.applyX(p.x, p.y)
							wy := tr.applyY(p.x, p.y)
							if !approx(tr.unapplyX(wx, wy), p.x) || !approx(tr.unapplyY(wx, wy), p.y) {
								bad = "往返"
								break
							}
						}
					}
					// 信箱视口 + 第二次 y 翻转（帧缓冲盒）
					if bad == "" {
						vp := letterboxViewport(render, ww, wh)
						if vp.w <= 0 || vp.h <= 0 || vp.l < -1e-9 || vp.b < -1e-9 ||
							vp.l+vp.w > ww+1e-9 || vp.b+vp.h > wh+1e-9 {
							bad = "视口越界"
						}
						// 居中
						if bad == "" && (!approx(vp.l*2+vp.w, ww) || !approx(vp.b*2+vp.h, wh)) {
							bad = "视口不居中"
						}
						// 宽高比保持
						if bad == "" && !approx(vp.w/vp.h, render.w/render.h) {
							bad = "视口比例"
						}
						// 第二次翻转：GL 帧缓冲盒的上边 = fb_h - round(b)，且逻辑上对应高 GL 行
						if bad == "" {
							fb := framebufferBoxFor(vp, ww, wh)
							topGL := fb.fbH - roundHalfUp(vp.b)
							if fb.y+fb.h != topGL {
								bad = "帧缓冲盒上边"
							}
							if fb.y < 0 || fb.y+fb.h > fb.fbH || fb.x < 0 || fb.x+fb.w > fb.fbW {
								bad = "帧缓冲盒越界"
							}
							// 逻辑上（窗口 y=vp.b）→ GL 高行；逻辑下（窗口 y=vp.b+vp.h）→ GL 低行
							if bad == "" && !(topGL > fb.y) {
								bad = "第二次 y 翻转方向"
							}
						}
					}
					if bad == "" {
						res.ok++
					} else if len(res.failures) < 8 {
						res.failures = append(res.failures, fmt.Sprintf("render=%.0fx%.0f win=%.0fx%.0f: %s", rw, rh, ww, wh, bad))
					}
				}
			}
		}
	}
	return res
}

// ---------- 纯算术：DPI 换算 ----------

type dpiResult struct {
	total, ok int
	failures  []string
}

func runDPIGrid() dpiResult {
	scales := []float64{1.0, 1.25, 1.5, 1.75, 2.0, 2.25, 2.5, 3.0}
	dips := [][2]float64{
		{640, 480}, {800, 600}, {1024, 768}, {1280, 720}, {1920, 1080},
	}
	res := dpiResult{}
	for _, sc := range scales {
		for _, d := range dips {
			res.total++
			dipW, dipH := d[0], d[1]
			pxW := roundHalfUp(dipW * sc)
			pxH := roundHalfUp(dipH * sc)
			bad := ""
			// 像素 → DIP 往返：|dip - px/scale| ≤ 0.5/scale
			if math.Abs(float64(pxW)/sc-dipW) > 0.5/sc+1e-9 ||
				math.Abs(float64(pxH)/sc-dipH) > 0.5/sc+1e-9 {
				bad = "像素→DIP 往返"
			}
			// 映射吸收 DPI：逻辑→DIP→像素 == 逻辑→像素
			if bad == "" {
				render := rect{l: -960, b: -540, w: 1920, h: 1080}
				trDip := fromRects(render, rect{l: 0, b: 0, w: dipW, h: dipH})
				trPx := fromRects(render, rect{l: 0, b: 0, w: float64(pxW), h: float64(pxH)})
				for _, p := range []point{{0, 0}, {-960, -540}, {960, 540}, {-480, 270}} {
					x1 := trDip.applyX(p.x, p.y) * sc
					y1 := trDip.applyY(p.x, p.y) * sc
					if !approx(x1, trPx.applyX(p.x, p.y)) || !approx(y1, trPx.applyY(p.x, p.y)) {
						bad = "逻辑→DIP→像素 与 逻辑→像素 不等"
						break
					}
				}
			}
			if bad == "" {
				res.ok++
			} else if len(res.failures) < 8 {
				res.failures = append(res.failures, fmt.Sprintf("dip=%.0fx%.0f scale=%.2f: %s", dipW, dipH, sc, bad))
			}
		}
	}
	return res
}

// ---------- 真实 GL 读回 ----------

type marker struct {
	name     string
	logical  point
	fb       fbBox
	centerX  int
	centerY  int
	matched  bool
}

type glResult struct {
	total, ok       int
	topY, bottomY   int
	maskMismatches  int
	mirrorBlack     bool
	markers         []marker
	notes           []string
}

func runGLReadback(win *sdl.Window, fbW, fbH int) (glResult, error) {
	res := glResult{}
	if fbW <= 0 || fbH <= 0 {
		return res, fmt.Errorf("帧缓冲尺寸无效: %dx%d", fbW, fbH)
	}

	version := goString(pGetString(glVersion))
	res.notes = append(res.notes, fmt.Sprintf("GL_VERSION=%q", version))

	var vp [4]int32
	pGetIntegerv(glViewport, &vp[0])
	res.notes = append(res.notes, fmt.Sprintf("初始 GL_VIEWPORT=(%d,%d,%d,%d)", vp[0], vp[1], vp[2], vp[3]))

	// 1920×1080 render，信箱装进 fbW×fbH 帧缓冲（本机 640×480 ⇒ dst.b=60）。
	render := rect{l: -960, b: -540, w: 1920, h: 1080}
	winRect := rect{l: 0, b: 0, w: float64(fbW), h: float64(fbH)}
	viewRect := letterboxViewport(render, winRect.w, winRect.h)
	res.notes = append(res.notes, fmt.Sprintf("信箱视口(窗口坐标): l=%.1f b=%.1f w=%.1f h=%.1f", viewRect.l, viewRect.b, viewRect.w, viewRect.h))
	tr := fromRects(render, viewRect)

	// 非对称标记：上/下错开 x，避免“镜像位置”正好落在另一个标记上。
	logicalPts := []point{
		{-400, 540}, {400, -540}, {-900, 0}, {900, 0}, {0, 0},
		{-480, 270}, {480, 270}, {-480, -270}, {480, -270},
	}
	markerSize := 5.0

	// 清整屏黑。
	pDisable(glScissorTest)
	pViewport(0, 0, int32(fbW), int32(fbH))
	pClearColor(0, 0, 0, 1)
	pClear(glColorBufferBit)

	// 逐标记 scissor + clear 红。
	pEnable(glScissorTest)
	for i, lp := range logicalPts {
		wx := tr.applyX(lp.x, lp.y)
		wy := tr.applyY(lp.x, lp.y)
		// 以窗口坐标点为中心的 5×5 矩形；window 坐标 +y 向下。
		mr := rect{l: wx - markerSize/2, b: wy - markerSize/2, w: markerSize, h: markerSize}
		fb := framebufferBoxFor(mr, float64(fbW), float64(fbH))
		pScissor(int32(fb.x), int32(fb.y), int32(fb.w), int32(fb.h))
		pClearColor(1, 0, 0, 1)
		pClear(glColorBufferBit)
		res.markers = append(res.markers, marker{
			name:    fmt.Sprintf("m%d", i),
			logical: lp,
			fb:      fb,
			centerX: fb.x + fb.w/2,
			centerY: fb.y + fb.h/2,
		})
	}
	pDisable(glScissorTest)
	pFinish()

	// 读回整帧（RGBA8）。
	buf := make([]byte, fbW*fbH*4)
	pReadPixels(0, 0, int32(fbW), int32(fbH), glRgba, glUnsignedByte, unsafe.Pointer(&buf[0]))
	pFinish()

	pixel := func(x, y int) (r, g, b byte) {
		if x < 0 || y < 0 || x >= fbW || y >= fbH {
			return 0, 0, 0
		}
		off := (y*fbW + x) * 4
		return buf[off], buf[off+1], buf[off+2]
	}
	isRed := func(x, y int) bool {
		r, g, b := pixel(x, y)
		return r >= 200 && g <= 50 && b <= 50
	}
	isBlack := func(x, y int) bool {
		r, g, b := pixel(x, y)
		return r <= 30 && g <= 30 && b <= 30
	}

	// 预测整帧掩码（算术给出的所有标记矩形，裁剪到帧缓冲内）。
	pred := make([]bool, fbW*fbH)
	expectedRed := 0
	for _, m := range res.markers {
		for y := m.fb.y; y < m.fb.y+m.fb.h; y++ {
			if y < 0 || y >= fbH {
				continue
			}
			for x := m.fb.x; x < m.fb.x+m.fb.w; x++ {
				if x < 0 || x >= fbW {
					continue
				}
				idx := y*fbW + x
				if !pred[idx] {
					pred[idx] = true
					expectedRed++
				}
			}
		}
	}

	// 逐像素比较“读回红/黑”与“算术预测红/黑”。
	mismatches := 0
	for y := 0; y < fbH; y++ {
		for x := 0; x < fbW; x++ {
			actualRed := isRed(x, y)
			if actualRed != pred[y*fbW+x] {
				mismatches++
			}
		}
	}

	// 每个标记的预测矩形内部必须全红。
	for i := range res.markers {
		m := &res.markers[i]
		ok := true
		for y := m.fb.y; y < m.fb.y+m.fb.h; y++ {
			if y < 0 || y >= fbH {
				continue
			}
			for x := m.fb.x; x < m.fb.x+m.fb.w; x++ {
				if x < 0 || x >= fbW {
					continue
				}
				if !isRed(x, y) {
					ok = false
				}
			}
		}
		m.matched = ok
		if ok {
			res.ok++
		}
		res.total++
	}

	// 上/下方向：逻辑上（+540）的 GL 行应高于逻辑下（-540）。
	if len(res.markers) >= 2 {
		res.topY = res.markers[0].centerY
		res.bottomY = res.markers[1].centerY
	}

	// 非对称方向检查：上标记的镜像行（fbH-1-y）应为黑（不是红）。
	if len(res.markers) >= 1 {
		m := res.markers[0]
		mirrorY := fbH - 1 - m.centerY
		res.mirrorBlack = !isRed(m.centerX, mirrorY)
		res.notes = append(res.notes, fmt.Sprintf("上标记中心 GL 行=%d，其镜像行=%d，镜像处为黑=%v",
			m.centerY, mirrorY, res.mirrorBlack))
	}

	res.maskMismatches = mismatches
	redCount := 0
	for y := 0; y < fbH; y++ {
		for x := 0; x < fbW; x++ {
			if isRed(x, y) {
				redCount++
			}
		}
	}
	res.notes = append(res.notes, fmt.Sprintf("整帧像素比较: 不一致=%d（预测红像素=%d，实际红像素=%d）",
		mismatches, expectedRed, redCount))
	if mismatches != 0 || redCount != expectedRed {
		res.notes = append(res.notes, "WARN: 读回像素与算术预测不一致")
	}
	if !isBlack(0, 0) || !isBlack(fbW-1, fbH-1) {
		res.notes = append(res.notes, "WARN: 帧缓冲角落不是黑色")
	}

	return res, nil
}

// ---------- main ----------

func main() {
	dllPath := flag.String("dll", "", "SDL3.dll 的路径（留空则用 sdl.Path()）")
	arithmeticOnly := flag.Bool("arithmetic-only", false, "只跑纯算术部分（无窗口、无 GL；适合 CI）")
	flag.Parse()

	logFile, _ = os.Create("a6_coordchain.txt")
	defer func() {
		if logFile != nil {
			_ = logFile.Close()
		}
	}()

	logf("=== VIS 探针 A6 · 坐标链探针 ===\n")
	logf("GOOS/GOARCH: %s/%s, Go: %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	logf("开始: %s\n", time.Now().Format(time.RFC3339))

	// 1) 纯算术 400 组合网格
	chain := runChainGrid()
	logf("\n--- 1. 坐标链纯算术网格（4×4 render × 5×5 窗口）---\n")
	logf("一致: %d/%d\n", chain.ok, chain.total)
	for _, f := range chain.failures {
		logf("  FAIL: %s\n", f)
	}
	// 示例：1920×1080 → 640×480 信箱
	{
		render := rect{l: -960, b: -540, w: 1920, h: 1080}
		vp := letterboxViewport(render, 640, 480)
		tr := fromRects(render, vp)
		fb := framebufferBoxFor(vp, 640, 480)
		logf("示例 1920x1080→640x480: 视口(l=%.0f,b=%.0f,w=%.0f,h=%.0f) 逻辑上(0,+540)→窗口 y=%.0f, 逻辑下(0,-540)→窗口 y=%.0f\n",
			vp.l, vp.b, vp.w, vp.h, tr.applyY(0, 540), tr.applyY(0, -540))
		logf("  帧缓冲盒: x=%d y=%d w=%d h=%d（上边 GL 行=%d，下边 GL 行=%d）\n",
			fb.x, fb.y, fb.w, fb.h, fb.y+fb.h, fb.y)
	}

	// 2) DPI 换算算术
	dpi := runDPIGrid()
	logf("\n--- 2. DPI 换算算术（DIP×scale→像素）---\n")
	logf("一致: %d/%d\n", dpi.ok, dpi.total)
	for _, f := range dpi.failures {
		logf("  FAIL: %s\n", f)
	}
	logf("示例 1920x1080 @1.5: 像素=%dx%d；@2.0: %dx%d\n",
		roundHalfUp(1920*1.5), roundHalfUp(1080*1.5),
		roundHalfUp(1920*2.0), roundHalfUp(1080*2.0))

	pass := chain.ok == chain.total && chain.total == 400 && dpi.ok == dpi.total

	if !*arithmeticOnly {
		// 3) 真实窗口 + GL 读回
		if *dllPath == "" {
			*dllPath = sdl.Path()
		}
		if err := sdl.LoadLibrary(*dllPath); err != nil {
			logf("\nFAIL: 加载 SDL3.dll 失败: %v\n", err)
			os.Exit(1)
		}
		logf("\nSDL 版本: %s\n", sdl.GetVersion().String())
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

		win, err := sdl.CreateWindow(probeTitle, 640, 480,
			sdl.WINDOW_OPENGL|sdl.WINDOW_RESIZABLE|sdl.WINDOW_HIGH_PIXEL_DENSITY)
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

		wPts, hPts, _ := win.Size()
		wPx, hPx, _ := win.SizeInPixels()
		dispScale, _ := win.DisplayScale()
		pixDensity, _ := win.PixelDensity()
		ww, wh, werr := win32ClientSize(win)
		highDens := win.Flags()&sdl.WINDOW_HIGH_PIXEL_DENSITY != 0

		logf("\n--- 3. 运行时窗口/DPI 实测 ---\n")
		logf("SDL窗口(点)=%dx%d  SDL像素=%dx%d  Win32客户区=%dx%d\n", wPts, hPts, wPx, hPx, ww, wh)
		logf("DisplayScale=%.3f  PixelDensity=%.3f  HIGH_PIXEL_DENSITY=%v  Win32读取错误=%v\n",
			dispScale, pixDensity, highDens, werr)
		logf("像素/窗口比: x=%.3f y=%.3f\n", float64(wPx)/float64(wPts), float64(hPx)/float64(hPts))

		glr, err := runGLReadback(win, int(wPx), int(hPx))
		if err != nil {
			logf("FAIL: GL 读回: %v\n", err)
			os.Exit(1)
		}
		logf("\n--- 4. GL 读回 vs 算术预测 ---\n")
		for _, n := range glr.notes {
			logf("%s\n", n)
		}
		for _, m := range glr.markers {
			status := "OK"
			if !m.matched {
				status = "FAIL"
			}
			logf("  %s 逻辑(%.0f,%.0f) → 帧缓冲中心(%d,%d)  %s\n",
				m.name, m.logical.x, m.logical.y, m.centerX, m.centerY, status)
		}
		logf("标记匹配: %d/%d\n", glr.ok, glr.total)
		logf("方向: 逻辑上(+540) GL 行=%d，逻辑下(-540) GL 行=%d（上应大于下）\n", glr.topY, glr.bottomY)
		topIsHigher := glr.topY > glr.bottomY
		logf("y 方向: %v\n", topIsHigher)
		logf("整帧不一致像素: %d，上标记镜像处为黑: %v\n", glr.maskMismatches, glr.mirrorBlack)

		if glr.ok != glr.total || !topIsHigher || glr.maskMismatches != 0 || !glr.mirrorBlack {
			pass = false
		}
		// 给窗口一点存活时间（便于观察），随后自动退出。
		time.Sleep(800 * time.Millisecond)
	}

	logf("\n=== 判定 ===\n")
	logf("坐标链网格: %d/%d\n", chain.ok, chain.total)
	logf("DPI 算术: %d/%d\n", dpi.ok, dpi.total)
	if pass {
		logf("PASS\n")
	} else {
		logf("FAIL\n")
	}

	if exe, err := os.Executable(); err == nil {
		summary := fmt.Sprintf("chain=%d/%d dpi=%d/%d pass=%v\n", chain.ok, chain.total, dpi.ok, dpi.total, pass)
		_ = os.WriteFile(filepath.Join(filepath.Dir(exe), "a6_summary.txt"), []byte(summary), 0o644)
	}

	if !pass {
		os.Exit(1)
	}
	logf("=== 探针结束 ===\n")
}
