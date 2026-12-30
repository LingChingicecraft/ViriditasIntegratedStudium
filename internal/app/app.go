// Package app 是 VIS 的组装根：加载 SDL3、按正确顺序建 GL 窗口、跑主循环。
//
// 这个包只负责“把零件接起来”，不承载业务逻辑：
//   - 窗口/输入的 SDL 初始化；
//   - GL 属性、窗口、context 的启动顺序；
//   - 呼吸循环（阻塞等事件 + 脏标记重绘）。
//
// 启动顺序（B1 探针已实证，顺序错了会静默失败）：
//  1. SDL_LoadLibrary → SDL_Init(VIDEO)
//  2. GL_SetAttribute（必须在 Init 之后、CreateWindow 之前）
//  3. CreateWindow(WINDOW_OPENGL)
//  4. GL_CreateContext
//  5. 绑定 GL 入口（SDL_GL_GetProcAddress + purego）
//
// 为什么 GL 属性要放在 Init 之后：SDL_GL_SetAttribute 依赖视频子系统已初始化；
// 为什么要在 CreateWindow 之前：SDL 只在建窗时读取 GL 属性，建窗后再改无效。
// 这两条来自探针 B1 的实测，不是 SDL 文档的猜测。
//
// 为什么不用 vsync：B2 探针证明本机 vsync 抖动 stddev 1.8~4.3ms（超过自设 2ms），
// 而呼吸循环本来就按事件重绘，不靠 vsync 节流；所以这里显式 SetSwapInterval(0)。
//
// 主循环是呼吸循环：SDL_WaitEventTimeout 阻塞等事件，只有脏了才重绘。
// 这样待机 CPU ≈ 0%（B2 实测最差一次 0.52%，多次为 0.0000%）。
package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/render/gl"
	"github.com/Zyko0/go-sdl3/sdl"
)

// Options 是 app.Run 的输入。
type Options struct {
	// SDLDLL 是 SDL3 动态库路径；留空时用 exe 同目录的 SDL3.dll，再退回系统搜索。
	// 显式传参主要给开发/测试用（例如指向探针目录里的 DLL 做对照）。
	SDLDLL string
	// SmokeSecs > 0 时，主循环运行这么多秒后自动退出（冒烟测试用）。
	// 0 表示正常交互模式，直到用户关闭窗口或按关闭按钮。
	SmokeSecs int
}

// Run 启动 VIS 窗口并进入主循环，直到用户关闭窗口。
//
// 返回错误时说明启动失败（DLL 加载、SDL 初始化、GL 建上下文或版本不对）；
// 正常关闭窗口返回 nil。
//
// 资源清理顺序与创建顺序相反：先销毁 context，再销毁窗口，最后 Quit。
// 这是 SDL 的要求，也是 A2b 探针验证过的顺序。
func Run(opts Options) error {
	// 1. 定位并加载 SDL3 动态库。
	//    单文件夹分发（C3）要求 DLL 与 exe 放在一起，所以优先找 exe 同目录。
	dll, err := resolveSDLDLL(opts.SDLDLL)
	if err != nil {
		return err
	}
	if err := sdl.LoadLibrary(dll); err != nil {
		return fmt.Errorf("加载 SDL3 (%s): %w", dll, err)
	}
	defer func() { _ = sdl.CloseLibrary() }()

	// 2. 初始化视频子系统。
	//    只需要 VIDEO；音频/手柄等子系统 P1 不用，不初始化可以少碰驱动。
	if err := sdl.Init(sdl.INIT_VIDEO); err != nil {
		return fmt.Errorf("SDL_Init(VIDEO): %w", err)
	}
	defer sdl.Quit()

	// 3. 设置 GL 属性（Init 之后、CreateWindow 之前）。
	//    目标基线是 OpenGL 3.3 core；3.3 覆盖项目承诺的最低硬件。
	//    这里逐项检查错误：任何一项失败都说明驱动/平台不满足基线，不应继续。
	if err := sdl.GL_SetAttribute(sdl.GL_CONTEXT_MAJOR_VERSION, 3); err != nil {
		return fmt.Errorf("GL_CONTEXT_MAJOR_VERSION: %w", err)
	}
	if err := sdl.GL_SetAttribute(sdl.GL_CONTEXT_MINOR_VERSION, 3); err != nil {
		return fmt.Errorf("GL_CONTEXT_MINOR_VERSION: %w", err)
	}
	if err := sdl.GL_SetAttribute(sdl.GL_CONTEXT_PROFILE_MASK, sdl.GL_CONTEXT_PROFILE_CORE); err != nil {
		return fmt.Errorf("GL_CONTEXT_PROFILE_MASK: %w", err)
	}
	// 双缓冲是默认呈现方式；显式写出来，避免驱动默认值差异。
	if err := sdl.GL_SetAttribute(sdl.GL_DOUBLEBUFFER, 1); err != nil {
		return fmt.Errorf("GL_DOUBLEBUFFER: %w", err)
	}

	// 4. 建窗口（OPENGL + 可缩放）。
	//    RESIZABLE 是必须的：A2/A3 的拖拽与尺寸语义都依赖可缩放窗口。
	win, err := sdl.CreateWindow("VIS", 960, 600, sdl.WINDOW_OPENGL|sdl.WINDOW_RESIZABLE)
	if err != nil {
		return fmt.Errorf("CreateWindow: %w", err)
	}
	defer win.Destroy()

	// 5. 创建 GL context。
	//    成功即说明 purego + SDL3 的零 cgo GL 路线可用（B1 判决）。
	ctx, err := sdl.GL_CreateContext(win)
	if err != nil {
		return fmt.Errorf("GL_CreateContext: %w", err)
	}
	defer sdl.GL_DestroyContext(ctx)

	// 6. 绑定 GL 入口。
	//    go-gl/gl 不能零 cgo 构建（C1），所以按 B1 的路线自绑：
	//    SDL_GL_GetProcAddress 取函数指针，purego.RegisterFunc 注册。
	if err := gl.Bind(); err != nil {
		return fmt.Errorf("绑定 GL 入口: %w", err)
	}

	// 7. 校验实际拿到的版本与 profile。
	//    驱动可能忽略属性请求并给一个更高版本；这里只要求 3.3 core，
	//    不要求“恰好 3.3”（本机实际报告 3.3.0 Core，GLSL 4.60）。
	major, minor, core, err := gl.ContextVersion()
	if err != nil {
		return err
	}
	if major != 3 || minor != 3 || !core {
		return fmt.Errorf("GL 版本不是 3.3 core: %d.%d core=%v", major, minor, core)
	}

	// 8. 关 vsync：呼吸循环按事件重绘，不靠 vsync 节流（B2 结论）。
	//    忽略错误：个别平台不支持该设置，不应因此阻止启动。
	_ = sdl.GL_SetSwapInterval(0)

	// 9. 进入呼吸循环。
	return loop(win, opts.SmokeSecs)
}

// resolveSDLDLL 决定 SDL3.dll 的路径：显式参数 > exe 同目录 > 系统搜索路径。
//
// 单文件夹分发（C3）要求运行时依赖随包分发，所以 exe 同目录优先；
// 最后退回 go-sdl3 的平台默认名，给“DLL 已在 PATH 上”的开发环境用。
func resolveSDLDLL(explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	exe, err := os.Executable()
	if err == nil {
		// 先按 Windows 找 SDL3.dll；非 Windows 平台按 SDL3 的 soname 找。
		// 当前运营平台是 Windows（设计文档 §3），其余平台只保证能编译。
		cand := filepath.Join(filepath.Dir(exe), "SDL3.dll")
		if runtime.GOOS != "windows" {
			cand = filepath.Join(filepath.Dir(exe), "libSDL3.so.0")
		}
		if _, statErr := os.Stat(cand); statErr == nil {
			return cand, nil
		}
	}
	// 退回 go-sdl3 的平台默认名（Windows 上是 "SDL3.dll"）。
	return sdl.Path(), nil
}

// loop 是呼吸循环：阻塞等事件；只有事件需要重绘时才画。
//
// 设计（设计文档 §5.5）：
//   - SDL_WaitEventTimeout 阻塞等待，避免忙轮询（B2：轮询待机 CPU 3.1%~9.4%）；
//   - 只把 EXPOSED / RESIZED / PIXEL_SIZE_CHANGED 当作“需要重绘”；
//   - 其余事件（键盘、鼠标等）P1 阶段先忽略，后续接入 UI 事件路由。
//
// 状态显示（status.go）：每次真正重绘时，把像素尺寸与帧号写进标题、
// 把尺寸映射成清屏色。这样“帧号在空闲时不增长、resize 后 +1”就是
// 脏标记工作的直接证据，不需要看日志或抓帧。
//
// smokeSecs > 0 时，每轮循环检查一次截止时间，到点自动退出（冒烟测试用）。
// 超时 500ms 只是为了让截止时间检查有一个上界，不改变阻塞语义。
//
// 注意：动态拖拽（A2b）还没接入。等窗口稳定后，这里会加入
// SDL_AddEventWatch + platform_win 的消息钩子，处理拖拽期间的补帧。
func loop(win *sdl.Window, smokeSecs int) error {
	dirty := true
	var ev sdl.Event
	// frames 是“真正画出来的帧数”，只在 draw 成功后递增。
	// 空闲等待事件时它不变，所以标题里的帧号能区分“重绘过”与“只是活着”。
	frames := 0
	// 只有冒烟模式才计算截止时间；正常模式 deadline 为零值，永不触发。
	var deadline time.Time
	if smokeSecs > 0 {
		deadline = time.Now().Add(time.Duration(smokeSecs) * time.Second)
	}
	for {
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return nil
		}
		// 阻塞等事件；超时返回 false，继续下一轮（同时给截止时间一个检查点）。
		if !sdl.WaitEventTimeout(&ev, 500) {
			continue
		}
		switch ev.Type {
		case sdl.EVENT_QUIT, sdl.EVENT_WINDOW_CLOSE_REQUESTED:
			// 用户关闭窗口：正常退出。
			return nil
		case sdl.EVENT_WINDOW_EXPOSED, sdl.EVENT_WINDOW_RESIZED,
			sdl.EVENT_WINDOW_PIXEL_SIZE_CHANGED:
			// 窗口需要重画：暴露（被遮挡后重新露出）、尺寸变化、像素尺寸变化。
			// 只认 EXPOSED 会有黑窗期（A2b 的 C++ 侧实测），所以三种都认。
			dirty = true
		}
		if !dirty {
			continue
		}
		if err := draw(win, frames+1); err != nil {
			return err
		}
		frames++
		dirty = false
	}
}

// draw 画一帧，并刷新状态显示（标题 + 清屏色）。
//
// 目前没有批渲染器、没有 UI，所以这一步只验证 GL 链路真的能出像素：
// 清屏 + Swap。清屏色由尺寸决定（status.go），不是固定的深色底——
// 这样 resize 后颜色变化能直接证明这一帧是新画的，而不是旧帧被拉伸。
//
// frame 从 1 开始，表示这是第几次成功绘制；它只写进标题，不参与渲染。
func draw(win *sdl.Window, frame int) error {
	// 用像素尺寸而不是逻辑尺寸：DPI 缩放下两者不同（A6 坐标链）。
	w, h, err := win.SizeInPixels()
	if err != nil {
		return fmt.Errorf("SizeInPixels: %w", err)
	}
	if w <= 0 || h <= 0 {
		// 窗口最小化时像素尺寸可能为 0，跳过本帧即可。
		// 注意：跳过时不改标题、不递增帧号，所以最小化期间帧号也不会动。
		return nil
	}
	// 状态显示：先更新标题（用户可见），再按尺寸决定清屏色。
	// 标题设置失败不致命：窗口照常渲染，只是外部少一个观测点。
	_ = win.SetTitle(statusTitle(w, h, frame))
	gl.Viewport(0, 0, w, h)
	c := clearColor(w, h)
	gl.ClearColor(c[0], c[1], c[2], c[3])
	gl.Clear(gl.ColorBufferBit)
	if err := sdl.GL_SwapWindow(win); err != nil {
		return fmt.Errorf("GL_SwapWindow: %w", err)
	}
	return nil
}
