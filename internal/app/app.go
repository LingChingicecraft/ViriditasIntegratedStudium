// Package app 是 VIS 的组装根：加载 SDL3、按正确顺序建 GL 窗口、跑主循环。
//
// 这个包只负责“把零件接起来”，不承载业务逻辑：
//   - 窗口/输入的 SDL 初始化；
//   - GL 属性、窗口、context 的启动顺序；
//   - 事件观察者与消息钩子的接线；
//   - 把主循环交给 engine（engine.go）。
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
//
// 动态拖拽（A2b）：模态拖拽期间事件泵被扣留，主循环走不到绘制段；
// 所以这里装一个 SDL_AddEventWatch，让事件观察者在拖拽期间补跑完整帧，
// 并用 platform_win 的消息钩子捕获 WM_ENTERSIZEMOVE/EXITSIZEMOVE。
//
// P1 壳层（2027-01-02）：
//   - GL 绑定后创建 render.Renderer（批渲染器）、goglyph 文本系统、UI 字体、
//     ui.Shell；engine 持有三者并在每帧画壳；
//   - 任何一步失败都走启动失败；字体缺失不会假装能画；
//   - 壳层不写设置文件，布局状态只在内存（C2）。
//
// 依赖方向：app → render → text；app → text/goglyph → text；
// app → ui → render/text。render/text 不反向依赖 app/ui。
package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/logging"
	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/render"
	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/render/gl"
	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/text/goglyph"
	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/ui"
	platformwin "github.com/LingChingicecraft/ViriditasIntegratedStudium/platform_win"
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
	// Logger 是 main 在窗口创建之前打开的崩溃追溯日志；nil 表示日志不可用
	// （初始化失败），所有写日志调用都会变成安全空操作。
	Logger *logging.Logger
}

// Run 启动 VIS 窗口并进入主循环，直到用户关闭窗口。
//
// 返回错误时说明启动失败（DLL 加载、SDL 初始化、GL 建上下文或版本不对）；
// 正常关闭窗口返回 nil。
//
// 资源清理顺序与创建顺序相反：先卸事件观察者/消息钩子，再删快照，
// 然后销毁 context、窗口，最后 Quit。这是 SDL 的要求，也是 A2b 探针验证过的顺序。
func Run(opts Options) error {
	// 1. 定位并加载 SDL3 动态库。
	//    单文件夹分发（C3）要求 DLL 与 exe 放在一起，所以优先找 exe 同目录。
	//    阶段事件在调用“之前”写：若随后原生崩溃/卡死，最后一条日志就是
	//    正在进入的阶段；失败时 main 会再记录 startup.failed。
	dll, err := resolveSDLDLL(opts.SDLDLL)
	if err != nil {
		return err
	}
	opts.Logger.Info("sdl.load", map[string]any{"dll": dll})
	if err := sdl.LoadLibrary(dll); err != nil {
		return fmt.Errorf("加载 SDL3 (%s): %w", dll, err)
	}
	defer func() { _ = sdl.CloseLibrary() }()

	// 2. 初始化视频子系统。
	//    只需要 VIDEO；音频/手柄等子系统 P1 不用，不初始化可以少碰驱动。
	opts.Logger.Info("sdl.init", nil)
	if err := sdl.Init(sdl.INIT_VIDEO); err != nil {
		return fmt.Errorf("SDL_Init(VIDEO): %w", err)
	}
	defer sdl.Quit()

	// 3. 设置 GL 属性（Init 之后、CreateWindow 之前）。
	//    目标基线是 OpenGL 3.3 core；3.3 覆盖项目承诺的最低硬件。
	//    这里逐项检查错误：任何一项失败都说明驱动/平台不满足基线，不应继续。
	opts.Logger.Info("gl.attributes", map[string]any{"major": 3, "minor": 3, "profile": "core"})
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
	opts.Logger.Info("window.create", map[string]any{"title": "VIS", "width": 960, "height": 600})
	win, err := sdl.CreateWindow(statusTitle(960, 600, 0), 960, 600, sdl.WINDOW_OPENGL|sdl.WINDOW_RESIZABLE)
	if err != nil {
		return fmt.Errorf("CreateWindow: %w", err)
	}
	defer win.Destroy()

	// 5. 创建 GL context。
	//    成功即说明 purego + SDL3 的零 cgo GL 路线可用（B1 判决）。
	opts.Logger.Info("gl.context", nil)
	ctx, err := sdl.GL_CreateContext(win)
	if err != nil {
		return fmt.Errorf("GL_CreateContext: %w", err)
	}
	defer sdl.GL_DestroyContext(ctx)

	// 6. 绑定 GL 入口。
	//    go-gl/gl 不能零 cgo 构建（C1），所以按 B1 的路线自绑：
	//    SDL_GL_GetProcAddress 取函数指针，purego.RegisterFunc 注册。
	opts.Logger.Info("gl.bind", nil)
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
	// 版本是成功后才有的信息，所以这条事件写在检查之后；失败由 main 的
	// startup.failed 记录，前面已有 gl.bind 说明进行到哪一步。
	opts.Logger.Info("gl.version", map[string]any{"major": major, "minor": minor, "core": core})
	if major != 3 || minor != 3 || !core {
		return fmt.Errorf("GL 版本不是 3.3 core: %d.%d core=%v", major, minor, core)
	}

	// 8. 关 vsync：呼吸循环按事件重绘，不靠 vsync 节流（B2 结论）。
	//    忽略错误：个别平台不支持该设置，不应因此阻止启动。
	_ = sdl.GL_SetSwapInterval(0)

	// 9. P1 壳层：批渲染器 → 文本系统 → 字体 → Shell。
	//    顺序不能反：文本图集需要 render 作为 Backend；字体要注册进文本系统；
	//    Shell 只是纯状态/命中逻辑，最后创建。任何一步失败都按启动失败处理。
	rd, err := render.NewRenderer()
	if err != nil {
		return fmt.Errorf("初始化批渲染器: %w", err)
	}
	defer rd.Close()
	tx, err := goglyph.New(rd)
	if err != nil {
		return fmt.Errorf("初始化文本系统: %w", err)
	}
	defer tx.Free()
	if _, err := loadUIFonts(tx); err != nil {
		return fmt.Errorf("加载 UI 字体: %w", err)
	}
	shell := ui.NewShell()

	// 10. 创建运行时核心（快照 + 帧节拍 + 状态位）。
	//     必须在 GL context 建好之后：快照的首次 Capture 需要 GL。
	//     defer 顺序：eng.close → tx.Free → rd.Close（文本图集纹理由 tx
	//     释放，批渲染器最后释放 GL 对象）。
	eng := newEngine(win, rd, tx, shell)
	// 快照持有 GL 对象，必须在 context 销毁之前释放。
	defer eng.close()

	// 11. 装事件观察者：拖拽期间由它补帧、非拖拽暴露时回放快照。
	//     EventFilter 是一个函数指针，必须保持存活到 RemoveEventWatch；
	//     这里用局部变量持有，defer 顺序保证先移除再退出。
	filter := sdl.NewEventFilter(eng.watchEvent)
	if err := sdl.AddEventWatch(filter); err != nil {
		return fmt.Errorf("AddEventWatch: %w", err)
	}
	defer sdl.RemoveEventWatch(filter)

	// 12. 装 Windows 消息钩子：捕获模态拖拽的开始/结束。
	//     非 Windows 平台返回 ErrUnsupported；动态拖拽只是 Windows 特性，
	//     其余平台降级为普通事件流（不阻塞启动）。
	hook, err := platformwin.NewMessageHook(dll, eng.onSizeMove)
	if err == nil {
		// 钩子必须在窗口销毁之前卸下（回调里会引用窗口）。
		defer hook.Close()
	}

	// 13. 进入呼吸循环。loop.enter 在调用之前写，loop.exit 在返回后写；
	//     若在循环里原生崩溃，最后一条日志就是 loop.enter。
	opts.Logger.Info("loop.enter", map[string]any{"smoke_secs": opts.SmokeSecs})
	loopErr := eng.loop(opts.SmokeSecs)
	if loopErr != nil {
		opts.Logger.Info("loop.exit", map[string]any{"error": loopErr.Error()})
	} else {
		opts.Logger.Info("loop.exit", nil)
	}
	return loopErr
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
