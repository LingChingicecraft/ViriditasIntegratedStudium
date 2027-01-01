// 本文件是 cmd/vis 的工具链/项目/F5 最小环子命令实现。
//
// 为什么不直接塞进 internal/app：GUI 布局还没钉死，当前先在 CLI 上把
// “项目模型 + 工具链探测 + 构建 + 诊断解析”跑通；这些逻辑在 internal/
// 里可被将来的 GUI 直接调用，命令行只是最薄的展示层。
//
// 子命令：
//
//	vis -list-tools              列出发现并验证过的工具链
//	vis -inspect <path>          识别项目并打印项目模型
//	vis -build [path]            执行一次最小构建（默认当前目录）
//	vis -build -tool <id> ...    指定工具链意图（如 ucrt64、msvc、dotnet-8）
//
// 输出约定：
//   - -list-tools：每行一条工具链（ID、家族、版本、架构/ABI/CRT、路径）；
//   - -inspect：key: value 形式打印项目模型（root/kind/name/manifest/...）；
//   - -build：原始编译器输出原样流向终端，随后打印构建摘要（项目、工具链、
//     命令、退出码、耗时、L3、诊断列表）；
//   - 所有错误带 "vis:" 前缀写到 stderr，退出码非 0。
//
// 退出码：
//   - 0：成功；
//   - 1：工具链/项目识别失败、构建启动失败、或构建失败；
//   - 非 0（子进程退出码）：构建失败时返回子进程的退出码。
//
// 参数优先级：
//   - -tool 覆盖项目根 toolchains.toml 的 toolchain 字段；
//   - 两者都为空时由 Select 按项目类型自动选择。
//
// 为什么 CLI 先于 GUI：
//   - GUI 布局未钉死，先让“项目模型 + 工具链 + 构建”可独立验证；
//   - CLI 复用 internal 代码，GUI 以后只做展示/交互；
//   - 也方便把输出贴进开发记录。
//
// 不做的：
//   - 不实现 GUI 的 F5 快捷键/面板（P1 的 GUI 仍是空窗口）；
//   - 不做交互式选择（-tool 显式指定）；
//   - 不写日志文件（输出到终端）；
//   - 不改变用户环境/项目配置。
//
// 与 GUI 的边界：
//   - 本文件只被 cmd/vis 调用；
//   - internal/app 不依赖本文件；
//   - 未来 GUI 可直接调用 build.Build，不必经过 CLI。
//
// 测试：
//   - 手工运行 -list-tools / -inspect / -build 验证；
//   - 真实构建记录见《开发记录》；
//   - 不把本文件的输出格式写死进单元测试（避免格式变更导致假失败）。
//
// 输出格式细节：
//   - -list-tools 每行用固定列宽（%-16s 等），便于人读与 grep；
//   - -inspect 用 "key: value" 行，便于脚本解析；
//   - -build 的摘要用 build.FormatSummary（中文标签）；
//   - 原始编译器输出先于摘要出现，保持“原始输出不被改写”。
//
// 错误输出：
//   - build.Build 返回 Err（执行层错误）时，额外打印 "vis: <err>" 到 stderr；
//   - 编译失败（ExitCode 非 0）不打印额外错误，诊断在摘要里；
//   - 项目识别失败时只打印错误，不打印摘要。
//
// 已知限制：
//   - -build 默认构建当前目录；传路径时接受目录或文件（FindRoot 会向上找）；
//   - 不支持同时构建多个项目；
//   - 不支持构建参数透传（P1 固定命令）；
//   - 不支持交互式工具链选择。
//
// 实现注意：
//   - handled 为 true 时 main 不再启动 GUI；
//   - 返回值 code 是进程退出码；
//   - 错误文本已由本函数写到 stderr，main 只负责 os.Exit。
//
// 未来扩展：
//   - -clean：清理 build/（P1 不做，避免破坏性操作）；
//   - -json：机器可读输出（P1 不做）；
//   - -tool 自动补全（GUI 设置层）。
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/build"
	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/project"
	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/toolchain"
)

// runCLI 处理工具链/项目/构建相关的命令行模式。
//
// 返回 handled=true 表示这是一次非 GUI 调用，main 不应再启动窗口。
// 返回的 error 只用于退出码；错误文本已由本函数写到 stderr。
func runCLI(listTools bool, inspectPath, buildPath, toolIntent string) (handled bool, exitCode int) {
	handled = listTools || inspectPath != "" || buildPath != ""
	if !handled {
		return false, 0
	}

	switch {
	case listTools:
		// -list-tools 优先：即使同时给了 -build，也只做列表，避免误解。
		if err := printTools(os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "vis:", err)
			return true, 1
		}
		return true, 0

	case inspectPath != "":
		p, err := project.Detect(inspectPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "vis:", err)
			return true, 1
		}
		printProject(os.Stdout, p)
		return true, 0

	default:
		// 构建模式：buildPath 可能是 "." 或具体目录/文件。
		res := build.Build(context.Background(), build.Spec{
			ProjectRoot:     buildPath,
			ToolchainIntent: toolIntent,
			Timeout:         10 * time.Minute,
			Stdout:          os.Stdout,
			Stderr:          os.Stderr,
		})
		// 先打印摘要（工具链、命令、退出码），再把诊断放到原始输出之后；
		// 原始编译器输出已经通过 Stdout/Stderr 实时流向终端，不改写。
		fmt.Fprint(os.Stdout, "\n"+build.FormatSummary(res))
		if res.Err != nil {
			fmt.Fprintln(os.Stderr, "vis:", res.Err)
			return true, 1
		}
		if res.ExitCode != 0 {
			return true, res.ExitCode
		}
		return true, 0
	}
}

// printTools 列出所有已发现并验证过的工具链。
//
// 格式固定为 “ID  family  version  arch/ABI/CRT  exe”，便于人读与脚本 grep；
// 没有工具链时打印提示并返回 nil（不是错误）。
func printTools(w io.Writer) error {
	all, err := toolchain.Detect()
	if err != nil {
		return fmt.Errorf("发现工具链: %w", err)
	}
	if len(all) == 0 {
		fmt.Fprintln(w, "没有发现工具链")
		return nil
	}
	for _, t := range all {
		fmt.Fprintf(w, "%-16s %-7s %-14s %s/%s/%s  %s\n",
			t.ID, t.Family, t.Version, t.Arch, t.ABI, t.CRT, t.Exe)
	}
	return nil
}

// printProject 打印项目模型的可读摘要。
func printProject(w io.Writer, p *project.Project) {
	fmt.Fprintf(w, "root: %s\n", p.Root)
	fmt.Fprintf(w, "kind: %s\n", p.Kind)
	fmt.Fprintf(w, "name: %s\n", p.Name)
	fmt.Fprintf(w, "manifest: %s\n", p.Manifest)
	if p.BuildTarget != "" {
		fmt.Fprintf(w, "build_target: %s\n", p.BuildTarget)
	}
	if p.TargetFramework != "" {
		fmt.Fprintf(w, "target_framework: %s\n", p.TargetFramework)
	}
	if p.SDKVersion != "" {
		fmt.Fprintf(w, "global_json_sdk: %s\n", p.SDKVersion)
	}
	if p.IntentPath != "" {
		fmt.Fprintf(w, "intent: %s (toolchain=%q)\n", p.IntentPath, strings.TrimSpace(p.Intent.Toolchain))
	} else {
		fmt.Fprintln(w, "intent: (none)")
	}
}
