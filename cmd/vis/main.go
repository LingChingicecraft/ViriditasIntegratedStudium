// Command vis 是 VIS 的入口。
//
// main 包只做参数解析与模式分派：把参数交给 internal/app、CLI 子命令，
// 或由 runGUI 初始化崩溃日志并启动窗口；错误写 stderr。日志必须在窗口
// 之前打开，所以 runGUI 负责 OpenDefault、panic 捕获与 session.end 收尾；
// 其余业务逻辑都在 internal/ 及其下层，main 不直接操作 SDL/GL 窗口逻辑，
//
// 退出码约定：0 = 正常关闭窗口；1 = 启动失败（DLL 加载、SDL 初始化、
// GL 建上下文或版本不符）。错误信息带 "vis:" 前缀，便于在日志里定位。
//
// P1 期间 GUI 布局还没钉死，因此先提供三条 CLI 模式（-list-tools /
// -inspect / -build）把项目模型、工具链探测与 F5 最小构建环跑通；它们
// 复用 internal 下的同一套代码，GUI 以后直接调用，不重写。
//
// 命令行示例：
//
//	vis                       启动空窗口（P1 骨架）
//	vis -smoke 2              冒烟：运行 2 秒后退出
//	vis -list-tools           列出本机工具链
//	vis -inspect .            识别当前目录的项目
//	vis -build .              对当前目录执行一次最小构建
//	vis -build . -tool ucrt64 指定工具链意图
//
// 参数解析：
//   - 使用标准库 flag（-flag 形式，不支持 --flag 以外的 GNU 风格）；
//   - 位置参数不解析（flag.Parse 后未使用 flag.Args()）；
//   - CLI 模式优先于 GUI：只要给了 -list-tools/-inspect/-build 就不启动窗口。
//
// 错误处理：
//   - app.Run 返回错误：打印 "vis: <err>"，退出码 1；
//   - CLI 子命令的错误由 runCLI 自己打印（也带 "vis:" 前缀）；
//   - 构建失败时退出码为子进程退出码（非 0）。
//
// 设计原因：
//   - main 保持极薄：只做参数解析、模式分派、退出码；
//   - 业务逻辑在 internal/app、internal/project、internal/toolchain、internal/build；
//   - 这样 main 没有可测的业务逻辑，测试在 internal 层做。
//
// 平台：
//   - -sdl 只在加载 SDL3 时用；非 Windows 平台仍可交叉编译（app 会退回默认名）；
//   - CLI 模式（-list-tools/-inspect/-build）在非 Windows 上也能跑（工具链发现为空）。
//
// 已知限制：
//   - 不支持子命令风格（vis build）；P1 用 flag 形式；
//   - 不支持从命令行指定项目路径给 GUI（GUI 仍是空窗口）；
//   - 不支持配置文件/环境变量覆盖（后续设置层）。
//
// 与其他文件的关系：
//   - toolchain.go 实现 runCLI 与 -list-tools/-inspect/-build 的输出；
//   - internal/app 负责 GUI 启动与主循环；
//   - 本文件不直接 import internal/project|toolchain|build（都经 runCLI）。
package main

import (
	"flag"
	"fmt"
	"os"
	"runtime/debug"

	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/app"
	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/logging"
)

func main() {
	// -sdl：显式指定 SDL3.dll 路径；留空时 app 会先找 exe 同目录，再退回系统搜索。
	// 单文件夹分发（C3）要求 DLL 随包，所以正常使用不需要传这个参数。
	dll := flag.String("sdl", "", "SDL3.dll 的路径（留空则用 exe 同目录或系统搜索路径）")
	// -smoke：冒烟模式，运行 N 秒后自动退出；0 表示正常交互模式。
	// 这个参数只给 CI/自动化用，正常用户不会传。
	smoke := flag.Int("smoke", 0, "冒烟模式：运行 N 秒后自动退出（0=不启用）")
	// -list-tools：列出发现并验证过的工具链，不启动窗口。
	listTools := flag.Bool("list-tools", false, "列出本机发现并验证过的工具链")
	// -inspect：识别项目并打印项目模型，不启动窗口。
	inspectPath := flag.String("inspect", "", "识别指定路径的项目并打印模型（不启动窗口）")
	// -build：执行一次最小构建；-tool 指定工具链意图（命令行优先于项目配置）。
	buildPath := flag.String("build", "", "对指定路径执行一次最小构建（不启动窗口）")
	toolIntent := flag.String("tool", "", "构建使用的工具链 ID/前缀（覆盖项目 toolchains.toml）")
	flag.Parse()

	// 先处理 CLI 模式；只有全部未给时才启动 GUI。
	if handled, code := runCLI(*listTools, *inspectPath, *buildPath, *toolIntent); handled {
		if code != 0 {
			os.Exit(code)
		}
		return
	}

	// GUI 模式：日志在窗口之前由 runGUI 打开，并负责 panic/退出收尾。
	// -build 等 CLI 模式不写日志（用户确认：F5 构建不进入崩溃日志）。
	os.Exit(runGUI(*dll, *smoke))
}

// runGUI 启动日志 + 窗口 + 主循环，并保证任何退出路径都写 session.end。
//
// 顺序：
//  1. OpenDefault 打开 data/logs 并写 session.start；
//  2. 安装 defer：panic 捕获 → session.end → Close；
//  3. 调用 app.Run；失败记录 startup.failed；
//  4. 返回退出码（main 最后 os.Exit）。
//
// 为什么把日志放在 runGUI 而不是 app.Run：日志必须先于 SDL/窗口启动，
// 而且 main 是唯一知道退出码与 panic 捕获点的地方；app 只负责阶段事件。
// 日志初始化失败不阻止启动：错误写 stderr，Logger 传 nil，所有日志调用
// 变成空操作（logging.Logger 的方法对 nil 安全）。
func runGUI(dll string, smoke int) (exitCode int) {
	logger, err := logging.OpenDefault()
	if err != nil {
		// 没有日志总比打不开窗口好；双击时 stderr 可能不可见，但程序继续。
		fmt.Fprintln(os.Stderr, "vis: 日志初始化失败:", err)
	}
	if logger != nil {
		// 注意：recover 的 defer 必须在 app.Run 之前安装；否则启动阶段的 panic
		// 不会被记录。这里同时保证 session.end 在正常/异常退出时都落盘。
		defer func() {
			// recover 只覆盖当前（main）goroutine；其他 goroutine 的 panic
			// 会由 Go runtime 直接终止进程，这是已知边界。
			if r := recover(); r != nil {
				logger.Panic(r, debug.Stack())
				exitCode = 1
			}
			// 无论正常退出还是 panic，都写 session.end 再关闭文件。
			logger.End(exitCode)
			_ = logger.Close()
		}()
	}

	if err := app.Run(app.Options{
		SDLDLL:    dll,
		SmokeSecs: smoke,
		Logger:    logger,
	}); err != nil {
		// app.Run 的失败大多是启动阶段；阶段事件（sdl.load 等）已由 app
		// 在进入前记录，这里补一条总错误，便于直接看出失败原因。
		if logger != nil {
			logger.Error("startup.failed", map[string]any{"error": err.Error()})
		}
		fmt.Fprintln(os.Stderr, "vis:", err)
		return 1
	}
	return 0
}
