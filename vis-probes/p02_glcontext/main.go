// VIS 探针 B1：OpenGL 上下文探针。
//
// 问题（设计文档 §6.3 B1）：purego 调 SDL_GL_CreateContext 能否取得 core 3.3；
// go-gl/gl 运行时加载与 SDL3 context 共存。
//
// 判决线：glGetString(GL_VERSION) 返回 3.3 core profile。
//
// 实现说明：go-gl/gl 当前版本依赖 cgo（CGO_ENABLED=0 下 build constraints exclude），
// 与设计宪法 C1 冲突。本探针因此不 import go-gl/gl，而是按设计文档 §4.2 的兜底
// 路径，用 SDL_GL_GetProcAddress + purego.RegisterFunc 运行时绑定所需的 GL 入口，
// 验证“SDL3 的 GL context + purego 运行时加载”这条零 cgo 路线是否成立。
//
// 本程序是独立探针：不 import VIS，也不被 VIS import。
package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"github.com/Zyko0/go-sdl3/sdl"
	"github.com/ebitengine/purego"
)

const (
	probeTitle = "VIS 探针 B1 · GL 上下文探针"
	autoClose  = 5 * time.Second
)

// GL 常量（core 3.3）。
const (
	glVersion                = 0x1F02
	glRenderer               = 0x1F01
	glVendor                 = 0x1F00
	glShadingLanguageVersion = 0x8B8C
	glMajorVersion           = 0x821B
	glMinorVersion           = 0x821C
	glContextProfileMask     = 0x9126
	glContextProfileCoreBit  = 0x00000001
	glColorBufferBit         = uint32(0x00004000)
)

// GL 入口（运行时绑定）。
var (
	pGetString   func(name uint32) *byte
	pGetIntegerv func(pname uint32, data *int32)
	pClearColor  func(r, g, b, a float32)
	pClear       func(mask uint32)
	pViewport    func(x, y int32, w, h int32)
)

func goString(p *byte) string {
	if p == nil {
		return ""
	}
	// 按 C 字符串读取，长度由 NUL 决定。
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

// bindGL 通过 SDL_GL_GetProcAddress + purego 绑定 GL 入口。
func bindGL() error {
	type entry struct {
		name string
		dst  any
	}
	entries := []entry{
		{"glGetString", &pGetString},
		{"glGetIntegerv", &pGetIntegerv},
		{"glClearColor", &pClearColor},
		{"glClear", &pClear},
		{"glViewport", &pViewport},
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

func main() {
	dllPath := flag.String("dll", "", "SDL3.dll 的路径（留空则用 sdl.Path()）")
	flag.Parse()

	fmt.Println("=== VIS 探针 B1 · GL 上下文探针 ===")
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

	// 先设 GL 属性，再建窗口（SDL 要求 GL 属性在建窗口之前设置；
	// GL_SetAttribute 依赖视频子系统已初始化，故放在 Init 之后）。
	if err := sdl.GL_SetAttribute(sdl.GL_CONTEXT_MAJOR_VERSION, 3); err != nil {
		fmt.Printf("FAIL: 设置 GL_CONTEXT_MAJOR_VERSION 失败: %v\n", err)
		os.Exit(1)
	}
	if err := sdl.GL_SetAttribute(sdl.GL_CONTEXT_MINOR_VERSION, 3); err != nil {
		fmt.Printf("FAIL: 设置 GL_CONTEXT_MINOR_VERSION 失败: %v\n", err)
		os.Exit(1)
	}
	if err := sdl.GL_SetAttribute(sdl.GL_CONTEXT_PROFILE_MASK, sdl.GL_CONTEXT_PROFILE_CORE); err != nil {
		fmt.Printf("FAIL: 设置 GL_CONTEXT_PROFILE_MASK 失败: %v\n", err)
		os.Exit(1)
	}
	if err := sdl.GL_SetAttribute(sdl.GL_DOUBLEBUFFER, 1); err != nil {
		fmt.Printf("FAIL: 设置 GL_DOUBLEBUFFER 失败: %v\n", err)
		os.Exit(1)
	}

	window, err := sdl.CreateWindow(probeTitle, 640, 360, sdl.WINDOW_OPENGL|sdl.WINDOW_RESIZABLE)
	if err != nil {
		fmt.Printf("FAIL: SDL_CreateWindow(OPENGL) 失败: %v\n", err)
		os.Exit(1)
	}
	defer window.Destroy()

	ctx, err := sdl.GL_CreateContext(window)
	if err != nil {
		fmt.Printf("FAIL: SDL_GL_CreateContext 失败: %v\n", err)
		os.Exit(1)
	}
	defer sdl.GL_DestroyContext(ctx)
	fmt.Println("PASS: SDL_GL_CreateContext 成功")

	if err := bindGL(); err != nil {
		fmt.Printf("FAIL: 运行时绑定 GL 入口失败: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("PASS: purego 运行时绑定 GL 入口成功")

	version := goString(pGetString(glVersion))
	renderer := goString(pGetString(glRenderer))
	vendor := goString(pGetString(glVendor))
	glsl := goString(pGetString(glShadingLanguageVersion))
	fmt.Printf("GL_VERSION  : %s\n", version)
	fmt.Printf("GL_RENDERER : %s\n", renderer)
	fmt.Printf("GL_VENDOR   : %s\n", vendor)
	fmt.Printf("GLSL        : %s\n", glsl)

	var major, minor, profileMask int32
	pGetIntegerv(glMajorVersion, &major)
	pGetIntegerv(glMinorVersion, &minor)
	pGetIntegerv(glContextProfileMask, &profileMask)
	fmt.Printf("GL major=%d minor=%d profileMask=0x%X (core=%v)\n",
		major, minor, uint32(profileMask),
		profileMask&glContextProfileCoreBit != 0)

	coreOK := strings.Contains(version, "3.3") && profileMask&glContextProfileCoreBit != 0
	if !coreOK {
		fmt.Printf("FAIL: 判决线未满足：期望 3.3 core profile，实际 version=%q profileMask=0x%X\n",
			version, uint32(profileMask))
		os.Exit(1)
	}
	fmt.Println("PASS: 判决线满足（3.3 core profile）")

	// 画一帧：清成深色背景并 swap，确认 GL 命令与 SDL swap 共存。
	pViewport(0, 0, 640, 360)
	pClearColor(0.10, 0.16, 0.24, 1.0)
	pClear(glColorBufferBit)
	if err := sdl.GL_SwapWindow(window); err != nil {
		fmt.Printf("FAIL: SDL_GL_SwapWindow 失败: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("PASS: glClear + SDL_GL_SwapWindow 成功；窗口将显示 %s 后自动关闭\n", autoClose)

	deadline := time.Now().Add(autoClose)
	var ev sdl.Event
	for time.Now().Before(deadline) {
		if sdl.PollEvent(&ev) {
			switch ev.Type {
			case sdl.EVENT_QUIT, sdl.EVENT_WINDOW_CLOSE_REQUESTED:
				fmt.Println("收到关闭事件，提前结束")
				fmt.Println("=== 判定: PASS ===")
				return
			case sdl.EVENT_KEY_DOWN:
				if ev.KeyboardEvent().Scancode == sdl.SCANCODE_ESCAPE {
					fmt.Println("收到 Esc，提前结束")
					fmt.Println("=== 判定: PASS ===")
					return
				}
			}
		} else {
			sdl.Delay(10)
		}
	}
	fmt.Println("=== 判定: PASS ===")
}
