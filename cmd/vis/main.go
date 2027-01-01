// Command vis 是 VIS 的入口。
//
// main 只做三件事：解析命令行、把参数交给 internal/app 或 CLI 子命令、
// 把错误写到 stderr。所有业务逻辑都在 internal/ 及其下层，main 里不放
// 任何窗口/GL/文件逻辑，这样 main 可以保持极薄，也方便后续给 app 写测试。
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

	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/app"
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

	// 把参数交给组装根；出错时 main 只负责打印和退出码，不做恢复。
	if err := app.Run(app.Options{
		SDLDLL:    *dll,
		SmokeSecs: *smoke,
	}); err != nil {
		fmt.Fprintln(os.Stderr, "vis:", err)
		os.Exit(1)
	}
}
