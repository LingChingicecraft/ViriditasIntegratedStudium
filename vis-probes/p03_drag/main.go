// VIS 探针 A2：五组拖拽对照（跨语言互证）。
//
// 问题（设计文档 §6.2 A2）：拖拽窗口期间事件泵阻塞、OS 持续暴露新像素时，
// 五种事件观察者回调策略各自表现如何；与 C++ 侧《SDL3 渲染管线驯服日记》的
// 统计是否相符（组0/组4 现象、SwapWindow ~5ms、泵阻塞波动幅度）。
//
// 五组（按设计文档编号）：
//   组0 空回调            → 白条复现
//   组1 清屏+Swap         → 纯背景色
//   组2 1:1 blit+Swap     → 定格+条带
//   组3 缩放 blit+Swap    → 定格拉伸零条带
//   组4 只 blit 不 Swap   → 静止+被拉伸
//
// 本程序是独立探针：不 import VIS，也不被 VIS import。
// 需要人手拖动窗口边缘（右侧/下侧）才能产生 live-resize 暴露事件。
package main

import (
	"flag"
	"fmt"
	"math"
	"os"
	"runtime"
	"strconv"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/Zyko0/go-sdl3/sdl"
	"github.com/ebitengine/purego"
)

const (
	probeTitle = "VIS 探针 A2 · 五组拖拽对照"
	// 场景背景色（组1 的“纯背景色”即此色）。
	bgR, bgG, bgB = 0.08, 0.35, 0.35
)

// defaultGroup 由构建脚本用 -ldflags "-X main.defaultGroup=N" 注入；
// 为空时按命令行 -group 决定（未指定则报错）。
var defaultGroup = ""

// GL 常量（core 3.3）。
const (
	glColorBufferBit    = uint32(0x00004000)
	glTexture2D         = uint32(0x0DE1)
	glTexture0          = uint32(0x84C0)
	glRgba              = uint32(0x1908)
	glRgba8             = int32(0x8058)
	glUnsignedByte      = uint32(0x1401)
	glTextureMinFilter  = uint32(0x2801)
	glTextureMagFilter  = uint32(0x2800)
	glNearest           = int32(0x2600)
	glTextureWrapS      = uint32(0x2802)
	glTextureWrapT      = uint32(0x2803)
	glClampToEdge       = int32(0x812F)
	glFramebuffer       = uint32(0x8D40)
	glColorAttachment0  = uint32(0x8CE0)
	glFramebufferDone   = uint32(0x8CD5)
	glArrayBuffer       = uint32(0x8892)
	glStaticDraw        = uint32(0x88E4)
	glFloat             = uint32(0x1406)
	glTriangles         = uint32(0x0004)
	glScissorTest       = uint32(0x0C11)
	glVertexShader      = uint32(0x8B31)
	glFragmentShader    = uint32(0x8B30)
	glCompileStatus     = uint32(0x8B81)
	glLinkStatus        = uint32(0x8B82)
)

// GL 入口（运行时绑定）。
var (
	glGetString              func(name uint32) *byte
	glGetIntegerv            func(pname uint32, data *int32)
	glViewport               func(x, y, w, h int32)
	glClearColor             func(r, g, b, a float32)
	glClear                  func(mask uint32)
	glScissor                func(x, y, w, h int32)
	glEnable                 func(cap uint32)
	glDisable                func(cap uint32)
	glGenTextures            func(n int32, textures *uint32)
	glActiveTexture          func(texture uint32)
	glBindTexture            func(target, texture uint32)
	glTexImage2D             func(target uint32, level int32, internalformat int32, width, height, border int32, format, typ uint32, pixels unsafe.Pointer)
	glTexParameteri          func(target, pname uint32, param int32)
	glGenFramebuffers        func(n int32, ids *uint32)
	glBindFramebuffer        func(target, fb uint32)
	glFramebufferTexture2D   func(target, attachment, textarget, texture uint32, level int32)
	glCheckFramebufferStatus func(target uint32) uint32
	glGenVertexArrays        func(n int32, arrays *uint32)
	glBindVertexArray        func(array uint32)
	glGenBuffers             func(n int32, buffers *uint32)
	glBindBuffer             func(target, buffer uint32)
	glBufferData             func(target uint32, size uintptr, data unsafe.Pointer, usage uint32)
	glCreateShader           func(shaderType uint32) uint32
	glShaderSource           func(shader uint32, count int32, str **byte, length *int32)
	glCompileShader          func(shader uint32)
	glGetShaderiv            func(shader, pname uint32, params *int32)
	glGetShaderInfoLog       func(shader uint32, bufSize int32, length *int32, infoLog *byte)
	glCreateProgram          func() uint32
	glAttachShader           func(program, shader uint32)
	glLinkProgram            func(program uint32)
	glGetProgramiv           func(program, pname uint32, params *int32)
	glGetProgramInfoLog      func(program uint32, bufSize int32, length *int32, infoLog *byte)
	glUseProgram             func(program uint32)
	glGetUniformLocation     func(program uint32, name string) int32
	glUniform1i              func(location, v0 int32)
	glEnableVertexAttribArray func(index uint32)
	glVertexAttribPointer    func(index uint32, size int32, typ uint32, normalized uint8, stride int32, pointer unsafe.Pointer)
	glDrawArrays             func(mode uint32, first, count int32)
	glDeleteTextures         func(n int32, textures *uint32)
	glDeleteFramebuffers     func(n int32, framebuffers *uint32)
	glDeleteVertexArrays     func(n int32, arrays *uint32)
	glDeleteBuffers          func(n int32, buffers *uint32)
	glDeleteShader           func(shader uint32)
	glDeleteProgram          func(program uint32)
)

// GL 资源。
var (
	program uint32
	vao     uint32
	vbo     uint32
	fbo     uint32
	tex     uint32
	texW    int32
	texH    int32
	uTex    int32
)

// 探针状态。
var (
	window       *sdl.Window
	currentGroup = -1
	glReady      bool
	eventFilter  sdl.EventFilter
)

type groupStats struct {
	frames         int
	polls          int
	pollBlockCount int
	pollBlockMS    float64
	pollMaxMS      float64
	exposed        int
	liveResize     int
	cbCount        int
	cbNonMain      atomic.Int64
	cbTotalMS      float64
	cbSwapCount    int
	cbSwapTotalMS  float64
	cbSwapMaxMS    float64
	mainSwapCount  int
	mainSwapTotalMS float64
	mainSwapMaxMS  float64
}

var stats groupStats

func resetStats() {
	stats = groupStats{}
	stats.cbNonMain.Store(0)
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
		{"glGetIntegerv", &glGetIntegerv},
		{"glViewport", &glViewport},
		{"glClearColor", &glClearColor},
		{"glClear", &glClear},
		{"glScissor", &glScissor},
		{"glEnable", &glEnable},
		{"glDisable", &glDisable},
		{"glGenTextures", &glGenTextures},
		{"glActiveTexture", &glActiveTexture},
		{"glBindTexture", &glBindTexture},
		{"glTexImage2D", &glTexImage2D},
		{"glTexParameteri", &glTexParameteri},
		{"glGenFramebuffers", &glGenFramebuffers},
		{"glBindFramebuffer", &glBindFramebuffer},
		{"glFramebufferTexture2D", &glFramebufferTexture2D},
		{"glCheckFramebufferStatus", &glCheckFramebufferStatus},
		{"glGenVertexArrays", &glGenVertexArrays},
		{"glBindVertexArray", &glBindVertexArray},
		{"glGenBuffers", &glGenBuffers},
		{"glBindBuffer", &glBindBuffer},
		{"glBufferData", &glBufferData},
		{"glCreateShader", &glCreateShader},
		{"glShaderSource", &glShaderSource},
		{"glCompileShader", &glCompileShader},
		{"glGetShaderiv", &glGetShaderiv},
		{"glGetShaderInfoLog", &glGetShaderInfoLog},
		{"glCreateProgram", &glCreateProgram},
		{"glAttachShader", &glAttachShader},
		{"glLinkProgram", &glLinkProgram},
		{"glGetProgramiv", &glGetProgramiv},
		{"glGetProgramInfoLog", &glGetProgramInfoLog},
		{"glUseProgram", &glUseProgram},
		{"glGetUniformLocation", &glGetUniformLocation},
		{"glUniform1i", &glUniform1i},
		{"glEnableVertexAttribArray", &glEnableVertexAttribArray},
		{"glVertexAttribPointer", &glVertexAttribPointer},
		{"glDrawArrays", &glDrawArrays},
		{"glDeleteTextures", &glDeleteTextures},
		{"glDeleteFramebuffers", &glDeleteFramebuffers},
		{"glDeleteVertexArrays", &glDeleteVertexArrays},
		{"glDeleteBuffers", &glDeleteBuffers},
		{"glDeleteShader", &glDeleteShader},
		{"glDeleteProgram", &glDeleteProgram},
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

func compileShader(kind uint32, src string) (uint32, error) {
	sh := glCreateShader(kind)
	b := append([]byte(src), 0)
	ptr := &b[0]
	ptrs := []*byte{ptr}
	glShaderSource(sh, 1, &ptrs[0], nil)
	runtime.KeepAlive(b)
	glCompileShader(sh)
	var ok int32
	glGetShaderiv(sh, glCompileStatus, &ok)
	if ok == 0 {
		buf := make([]byte, 2048)
		glGetShaderInfoLog(sh, int32(len(buf)), nil, &buf[0])
		n := 0
		for n < len(buf) && buf[n] != 0 {
			n++
		}
		return 0, fmt.Errorf("shader 编译失败: %s", string(buf[:n]))
	}
	return sh, nil
}

func buildProgram() error {
	vs := `#version 330 core
layout(location = 0) in vec2 aPos;
out vec2 vUV;
void main() {
    vUV = aPos * 0.5 + 0.5;
    gl_Position = vec4(aPos, 0.0, 1.0);
}
`
	fs := `#version 330 core
in vec2 vUV;
out vec4 FragColor;
uniform sampler2D uTex;
void main() {
    FragColor = texture(uTex, vUV);
}
`
	vsh, err := compileShader(glVertexShader, vs)
	if err != nil {
		return err
	}
	fsh, err := compileShader(glFragmentShader, fs)
	if err != nil {
		return err
	}
	program = glCreateProgram()
	glAttachShader(program, vsh)
	glAttachShader(program, fsh)
	glLinkProgram(program)
	var ok int32
	glGetProgramiv(program, glLinkStatus, &ok)
	if ok == 0 {
		buf := make([]byte, 2048)
		glGetProgramInfoLog(program, int32(len(buf)), nil, &buf[0])
		n := 0
		for n < len(buf) && buf[n] != 0 {
			n++
		}
		return fmt.Errorf("program 链接失败: %s", string(buf[:n]))
	}
	glDeleteShader(vsh)
	glDeleteShader(fsh)
	uTex = glGetUniformLocation(program, "uTex")

	quad := []float32{
		-1, -1, 1, -1, -1, 1,
		-1, 1, 1, -1, 1, 1,
	}
	glGenVertexArrays(1, &vao)
	glBindVertexArray(vao)
	glGenBuffers(1, &vbo)
	glBindBuffer(glArrayBuffer, vbo)
	glBufferData(glArrayBuffer, uintptr(len(quad))*4, unsafe.Pointer(&quad[0]), glStaticDraw)
	glEnableVertexAttribArray(0)
	glVertexAttribPointer(0, 2, glFloat, 0, 0, nil)
	glBindVertexArray(0)
	runtime.KeepAlive(quad)
	return nil
}

func ensureFBO(w, h int32) error {
	if fbo == 0 {
		glGenFramebuffers(1, &fbo)
	}
	if tex == 0 {
		glGenTextures(1, &tex)
	}
	glBindTexture(glTexture2D, tex)
	glTexImage2D(glTexture2D, 0, glRgba8, w, h, 0, glRgba, glUnsignedByte, nil)
	glTexParameteri(glTexture2D, glTextureMinFilter, glNearest)
	glTexParameteri(glTexture2D, glTextureMagFilter, glNearest)
	glTexParameteri(glTexture2D, glTextureWrapS, glClampToEdge)
	glTexParameteri(glTexture2D, glTextureWrapT, glClampToEdge)
	glBindFramebuffer(glFramebuffer, fbo)
	glFramebufferTexture2D(glFramebuffer, glColorAttachment0, glTexture2D, tex, 0)
	status := glCheckFramebufferStatus(glFramebuffer)
	glBindFramebuffer(glFramebuffer, 0)
	if status != glFramebufferDone {
		return fmt.Errorf("FBO 不完整: status=0x%X", status)
	}
	texW, texH = w, h
	return nil
}

func drawTexture() {
	glUseProgram(program)
	glActiveTexture(glTexture0)
	glBindTexture(glTexture2D, tex)
	glUniform1i(uTex, 0)
	glBindVertexArray(vao)
	glDrawArrays(glTriangles, 0, 6)
	glBindVertexArray(0)
}

// swapTimed 调用 SDL_GL_SwapWindow 并累计耗时（回调内）。
func swapTimed() {
	t0 := time.Now()
	_ = sdl.GL_SwapWindow(window)
	ms := float64(time.Since(t0).Microseconds()) / 1000.0
	stats.cbSwapCount++
	stats.cbSwapTotalMS += ms
	if ms > stats.cbSwapMaxMS {
		stats.cbSwapMaxMS = ms
	}
}

// onEvent 是事件观察者回调。返回 true；返回值被 SDL 忽略。
func onEvent(ev *sdl.Event) bool {
	if ev.Type != sdl.EVENT_WINDOW_EXPOSED {
		return true
	}
	if !sdl.IsMainThread() {
		stats.cbNonMain.Add(1)
		return true
	}
	stats.exposed++
	we := ev.WindowEvent()
	if we.Data1 == 0 {
		return true
	}
	stats.liveResize++
	if !glReady || currentGroup < 0 {
		return true
	}
	stats.cbCount++
	t0 := time.Now()
	w, h, err := window.SizeInPixels()
	if err != nil || w <= 0 || h <= 0 {
		w, h = texW, texH
	}
	glBindFramebuffer(glFramebuffer, 0)
	glDisable(glScissorTest)
	switch currentGroup {
	case 0:
		// 空回调。
	case 1:
		glViewport(0, 0, w, h)
		glClearColor(bgR, bgG, bgB, 1)
		glClear(glColorBufferBit)
		swapTimed()
	case 2, 3, 4:
		// 清整屏后 blit 上一帧快照。
		glViewport(0, 0, w, h)
		glClearColor(bgR, bgG, bgB, 1)
		glClear(glColorBufferBit)
		if currentGroup == 3 {
			// 缩放 blit：视口铺满当前帧缓冲。
			glViewport(0, 0, w, h)
		} else {
			// 1:1 blit：视口为快照原尺寸。
			glViewport(0, 0, texW, texH)
		}
		drawTexture()
		if currentGroup != 4 {
			swapTimed()
		}
	}
	ms := float64(time.Since(t0).Microseconds()) / 1000.0
	stats.cbTotalMS += ms
	return true
}

// renderFrame 渲染一帧：场景画进 FBO，再把 FBO 纹理画到默认帧缓冲并 Swap。
func renderFrame() {
	w, h, err := window.SizeInPixels()
	if err != nil || w <= 0 || h <= 0 {
		return
	}
	if w != texW || h != texH {
		if err := ensureFBO(w, h); err != nil {
			fmt.Printf("FAIL: %v\n", err)
			os.Exit(1)
		}
	}

	// 场景 → FBO。
	glBindFramebuffer(glFramebuffer, fbo)
	glViewport(0, 0, w, h)
	glDisable(glScissorTest)
	glClearColor(bgR, bgG, bgB, 1)
	glClear(glColorBufferBit)
	// 移动的橙色条：让“定格/拉伸”肉眼可辨。
	now := float64(time.Now().UnixNano()) / 1e9
	x := int32((math.Sin(now*1.5) + 1) * 0.5 * float64(w-140))
	glEnable(glScissorTest)
	glScissor(x, h/2-40, 140, 80)
	glClearColor(0.95, 0.60, 0.10, 1)
	glClear(glColorBufferBit)
	glDisable(glScissorTest)

	// FBO 纹理 → 默认帧缓冲。
	glBindFramebuffer(glFramebuffer, 0)
	glViewport(0, 0, w, h)
	glClearColor(0.02, 0.02, 0.02, 1)
	glClear(glColorBufferBit)
	drawTexture()

	t0 := time.Now()
	_ = sdl.GL_SwapWindow(window)
	ms := float64(time.Since(t0).Microseconds()) / 1000.0
	stats.mainSwapCount++
	stats.mainSwapTotalMS += ms
	if ms > stats.mainSwapMaxMS {
		stats.mainSwapMaxMS = ms
	}
	stats.frames++
}

var groupNames = []string{
	"空回调（应复现白条）",
	"清屏 + Swap（应为纯背景色）",
	"1:1 blit + Swap（定格 + 条带）",
	"缩放 blit + Swap（定格拉伸、零条带）",
	"只 blit 不 Swap（静止 + 被拉伸）",
}

func runGroup(g int, seconds float64, lead float64) {
	currentGroup = g
	resetStats()
	fmt.Printf("\n=== 组 %d / 5：%s ===\n", g, groupNames[g])
	fmt.Printf("请在这 %.0f 秒内拖动窗口的右侧/下侧边缘，观察画面。\n", seconds)
	if lead > 0 {
		fmt.Printf("%.0f 秒后开始计时...\n", lead)
		time.Sleep(time.Duration(lead * float64(time.Second)))
	}
	start := time.Now()
	deadline := start.Add(time.Duration(seconds * float64(time.Second)))
	var ev sdl.Event
	for time.Now().Before(deadline) {
		t0 := time.Now()
		has := sdl.PollEvent(&ev)
		pollMS := float64(time.Since(t0).Microseconds()) / 1000.0
		stats.polls++
		if pollMS > 50 {
			stats.pollBlockCount++
			stats.pollBlockMS += pollMS
			if pollMS > stats.pollMaxMS {
				stats.pollMaxMS = pollMS
			}
		}
		if has {
			switch ev.Type {
			case sdl.EVENT_QUIT, sdl.EVENT_WINDOW_CLOSE_REQUESTED:
				fmt.Println("收到关闭事件，提前结束")
				os.Exit(0)
			case sdl.EVENT_KEY_DOWN:
				if ev.KeyboardEvent().Scancode == sdl.SCANCODE_ESCAPE {
					fmt.Println("收到 Esc，提前结束")
					os.Exit(0)
				}
			}
		} else {
			time.Sleep(4 * time.Millisecond)
		}
		renderFrame()
	}
	elapsed := time.Since(start).Seconds()
	fps := 0.0
	if elapsed > 0 {
		fps = float64(stats.frames) / elapsed
	}
	cbSwapAvg := 0.0
	if stats.cbSwapCount > 0 {
		cbSwapAvg = stats.cbSwapTotalMS / float64(stats.cbSwapCount)
	}
	mainSwapAvg := 0.0
	if stats.mainSwapCount > 0 {
		mainSwapAvg = stats.mainSwapTotalMS / float64(stats.mainSwapCount)
	}
	fmt.Printf("--- 组 %d 统计（%.1f s）---\n", g, elapsed)
	fmt.Printf("主循环帧数=%d  fps=%.1f\n", stats.frames, fps)
	fmt.Printf("PollEvent 调用=%d  阻塞>50ms 次数=%d  累计=%.1f ms  最大=%.1f ms\n",
		stats.polls, stats.pollBlockCount, stats.pollBlockMS, stats.pollMaxMS)
	fmt.Printf("EXPOSED=%d  live-resize=%d\n", stats.exposed, stats.liveResize)
	fmt.Printf("回调次数=%d  非主线程回调=%d  回调总耗时=%.1f ms\n",
		stats.cbCount, stats.cbNonMain.Load(), stats.cbTotalMS)
	fmt.Printf("回调 Swap 次数=%d  均值=%.3f ms  最大=%.3f ms\n",
		stats.cbSwapCount, cbSwapAvg, stats.cbSwapMaxMS)
	fmt.Printf("主循环 Swap 均值=%.3f ms  最大=%.3f ms\n", mainSwapAvg, stats.mainSwapMaxMS)
}

func main() {
	dllPath := flag.String("dll", "", "SDL3.dll 的路径（留空则用 sdl.Path()）")
	group := flag.Int("group", -1, "只跑指定组（0-4）；未指定且无编译期默认组时报错")
	seconds := flag.Float64("seconds", 20, "每组时长（秒）")
	lead := flag.Float64("lead", 2, "每组开始前的准备时间（秒）")
	erase := flag.String("erase", "", `设置 SDL_WINDOWS_ERASE_BACKGROUND_MODE（never/initial/always）；留空不改`)
	flag.Parse()

	if *group < 0 && defaultGroup != "" {
		g, err := strconv.Atoi(defaultGroup)
		if err != nil {
			fmt.Printf("FAIL: 编译期默认组无效: %q\n", defaultGroup)
			os.Exit(1)
		}
		*group = g
	}
	if *group < 0 || *group > 4 {
		fmt.Printf("FAIL: -group 必须在 0-4 之间，实际 %d\n", *group)
		os.Exit(1)
	}

	fmt.Println("=== VIS 探针 A2 · 五组拖拽对照 ===")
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

	if *erase != "" {
		if err := sdl.SetHint(sdl.HINT_WINDOWS_ERASE_BACKGROUND_MODE, *erase); err != nil {
			fmt.Printf("FAIL: 设置 SDL_WINDOWS_ERASE_BACKGROUND_MODE=%q 失败: %v\n", *erase, err)
			os.Exit(1)
		}
	}
	fmt.Printf("SDL_WINDOWS_ERASE_BACKGROUND_MODE=%q\n", sdl.GetHint(sdl.HINT_WINDOWS_ERASE_BACKGROUND_MODE))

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

	win, err := sdl.CreateWindow(probeTitle, 800, 500, sdl.WINDOW_OPENGL|sdl.WINDOW_RESIZABLE)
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
	} else if iv, err := sdl.GL_GetSwapInterval(); err == nil {
		fmt.Printf("SwapInterval=%d\n", iv)
	}

	if err := bindGL(); err != nil {
		fmt.Printf("FAIL: 绑定 GL 入口失败: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("GL_VERSION: %s\n", goString(glGetString(0x1F02)))
	if err := buildProgram(); err != nil {
		fmt.Printf("FAIL: %v\n", err)
		os.Exit(1)
	}
	if err := ensureFBO(800, 500); err != nil {
		fmt.Printf("FAIL: %v\n", err)
		os.Exit(1)
	}
	glReady = true

	eventFilter = sdl.NewEventFilter(onEvent)
	if err := sdl.AddEventWatch(eventFilter); err != nil {
		fmt.Printf("FAIL: SDL_AddEventWatch 失败: %v\n", err)
		os.Exit(1)
	}

	startG, endG := 0, 4
	if *group >= 0 {
		if *group > 4 {
			fmt.Printf("FAIL: -group 超出范围: %d\n", *group)
			os.Exit(1)
		}
		startG, endG = *group, *group
	}

	for g := startG; g <= endG; g++ {
		runGroup(g, *seconds, *lead)
	}

	fmt.Println("\n=== 汇总 ===")
	fmt.Println("定性判据（人工目视）：")
	fmt.Println("- 组0 应出现 live-resize>0（需人手拖动）且出现非场景内容（白条/黑边）；")
	fmt.Println("- 组1/2/3 回调内应发生 Swap；组4 回调内 Swap 应为 0；")
	fmt.Println("- 组4 画面不更新（定格或黑边/拉伸，取决于合成器）。")
	fmt.Println("数值说明（非判据，2026-12-28 降级）：")
	fmt.Println("- SwapWindow 耗时、泵阻塞累计/波动、live-resize 次数受拖拽力度与时机影响，")
	fmt.Println("  C++ 日记实测五组泵阻塞 2457~4894ms（±40%），日记自身结论是“不能用来比较方案”；")
	fmt.Println("  本探针只把这些数字当参考记录，不作过/不过判据。")
	fmt.Println("=== 探针结束 ===")
}
