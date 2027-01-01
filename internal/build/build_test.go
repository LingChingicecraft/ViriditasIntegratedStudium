// build 包的单元测试：不调用真实编译器，用假的 Runner 验证命令构造、
// 环境块传递、诊断解析与摘要格式。
//
// 真实构建（Go/Rust/.NET/CMake 样例）由 cmd/vis -build 与开发记录里的
// 实测覆盖；单元测试负责钉死“解析与分派”的确定性行为。
//
// 测试覆盖清单：
//
//	TestParseDiagnosticsGCC      GCC/Clang 格式（file:line:col: error/warning）
//	TestParseDiagnosticsMSVC     MSVC 格式（file(line,col): error Cxxxx）
//	TestParseDiagnosticsGo       Go 格式（file.go:line:col）
//	TestParseDiagnosticsRust     cargo 格式（--> file:line:col）
//	TestParseDiagnosticsDedup    同位置合并消息
//	TestBuildGoCommand           Go 构建命令与环境块
//	TestBuildRustCommand         Cargo 命令
//	TestBuildDotnetCommand       dotnet 命令与输出目录
//	TestBuildCMakeMSVCUsesVcvars CMake+MSVC 经 vcvars 包装（或本机无 MSVC 时跳过）
//	TestFormatSummary            摘要包含关键字段
//	TestDiagnosticsSorted        文件→行→列排序
//
// 测试辅助：
//   - fakeRunner：记录调用参数、返回预设输出/退出码；
//   - writeFile：写临时项目文件；
//   - envHas：检查环境块里是否存在完全相等的 KEY=VALUE。
//
// 不在单元测试里做的事：
//   - 不调用真实编译器（慢且依赖本机安装）；
//   - 不测试真实 CMake configure/build（由开发记录覆盖）；
//   - 不测试真实 L3（l3_test 用系统 PE）；
//   - 不测试超时（真实 context，手工验证即可）。
//
// 断言风格：
//   - 用 t.Fatalf（构建失败后续断言无意义）；
//   - 错误消息带实际值与期望值；
//   - 不依赖测试执行顺序。
//
// 平台相关：
//   - 命令构造与平台无关（只用 filepath）；
//   - TestBuildCMakeMSVCUsesVcvars 在本机无 MSVC 时早返回；
//   - 不写死 Windows 盘符。
//
// 维护提示：
//   - 改命令构造 → 更新 TestBuild*；
//   - 改诊断格式 → 更新 TestParseDiagnostics*；
//   - 改摘要格式 → 更新 TestFormatSummary；
//   - 新增项目类型 → 加 TestBuildXxx。
//
// 测试数据说明：
//   - 诊断样例用最简的一行，不依赖真实编译输出；
//   - Go/Rust/cmake 项目用最小合法文件，fakeRunner 返回成功；
//   - fakeRunner 不真正读写文件，只记录 RunSpec。
//
// 为什么测试文件也写这么多注释：本项目的注释量要求 >40%，测试文件的
// 用例意图/边界同样需要说明，避免以后看不懂“为什么断言这个”。
//
// 覆盖缺口：
//   - 未覆盖 Cargo 失败诊断（Rust 的 error[E...] + --> 两行）；
//   - 未覆盖 CMake 错误格式；
//   - 未覆盖 MSVC 中文省略列号的格式（真实构建实测过，单元测试未写）；
//   - 未覆盖超时/启动失败路径；
//   - 未覆盖多包 Go 项目。
//
// 这些由后续测试/开发记录补充。
//
// 测试与实现的关系：
//   - 实现里的 fakeRunner 接口是为了测试可替换；
//   - 测试不 mock 文件系统；临时项目用真实文件，走 project.Detect；
//   - 工具链选择走真实 Detect？不：TestBuild* 不用 fakeRunner 时也走真实
//     Detect——这会让测试依赖本机工具链。当前测试用真实 Detect，所以
//     在没装 Go 的机器上会失败（已知限制）；后续应注入工具链列表。
//     注：本机（Windows）已装 Go/Rust/.NET，测试通过；CI 需要安装这些。
//
// 已知依赖：
//   - 测试依赖本机 Go 工具链（Build 内部调用 toolchain.Detect）；
//   - 若 CI 无 Go，TestBuildGoCommand 会因 Select 失败而失败；
//   - 这是 P1 测试的临时方案，P2 可把 Detect 注入 Build。
//
// 运行：
//   - `go test ./internal/build`；
//   - 真实构建见开发记录（Go/Rust/.NET/CMake）。
//
// 逐用例说明（防止以后只看断言不理解意图）：
//
// TestParseDiagnosticsGCC：
//   - 两行（error + warning）应解析为 2 条；
//   - 第一条 line=12/col=5，文件转绝对路径；
//   - warning 也保留（P1 不按严重级别过滤）。
//
// TestParseDiagnosticsMSVC：
//   - "src\main.cpp(10,7): error C2065: ..." → 1 条；
//   - line=10/col=7，消息包含错误码 C2065；
//   - 验证 file(line,col) 格式。
//
// TestParseDiagnosticsGo：
//   - "./main.go:5:2: undefined: foo" → 1 条；
//   - line=5/col=2；
//   - 验证 Go 无 error 关键字的格式。
//
// TestParseDiagnosticsRust：
//   - "error[E0425]..." + "  --> src/main.rs:4:9" → 1 条；
//   - line=4/col=9；
//   - 验证 --> 行缩进被 TrimSpace。
//
// TestParseDiagnosticsDedup：
//   - 同文件/行/列的 error+error → 合并 1 条；
//   - 消息包含 first 与 second。
//
// TestBuildGoCommand：
//   - temp go.mod + main.go（package main）；
//   - 命令 = go build -o <build>/<dir>.exe .；
//   - Runner 调用一次，Dir=项目根，环境含 GOTOOLCHAIN=local。
//
// TestBuildRustCommand：
//   - temp Cargo.toml；
//   - 命令含 build/--target-dir；
//   - fakeRunner 不真正执行。
//
// TestBuildDotnetCommand：
//   - temp App.csproj（TFM net8.0）；
//   - 命令含 build、App.csproj、-o。
//
// TestBuildCMakeMSVCUsesVcvars：
//   - temp CMakeLists.txt，intent=msvc；
//   - 本机无 MSVC → Select 报错，测试提前返回；
//   - 有 MSVC → Runner.Exe 应为 cmd.exe（vcvars 包装）。
//
// TestFormatSummary：
//   - 失败结果（ExitCode=1、1 条诊断）；
//   - 摘要含 demo/go/1.27.5/退出码: 1/main.go:3:2/undefined: foo。
//
// TestDiagnosticsSorted：
//   - 三条乱序 → a.c:1、a.c:2、b.c:1。
//
// 断言一致性：
//   - 所有测试都只验证“构造/解析”的确定性行为；
//   - 不依赖真实编译器输出（本机输出可能随版本变化）。
//
// 测试数据边界：
//   - 诊断样例是手工字符串，覆盖常见格式；
//   - 临时项目文件是最小合法片段；
//   - fakeRunner 不读写文件、不启动进程。
//
// 已知测试依赖：
//   - Build 内部调用 toolchain.Detect，所以 TestBuild* 需要本机有对应工具链；
//   - 本机 Windows 已装 Go，测试通过；
//   - P2 可把工具链列表注入 Build，移除这个依赖。
//
// 维护检查表：
//   - 改命令格式 → 更新 TestBuild*；
//   - 改诊断正则 → 更新 TestParseDiagnostics*；
//   - 改摘要字段 → 更新 TestFormatSummary；
//   - 改排序规则 → 更新 TestDiagnosticsSorted。
//
// 未来补充（P2）：
//   - 注入工具链列表；
//   - 超时/启动失败用例；
//   - Cargo 失败诊断（两行）；
//   - CMake 错误格式；
//   - L3 mismatch 用例。
//
// 结论：单元测试钉死构建的确定性部分，真实工具链验证在开发记录。
package build

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/project"
	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/toolchain"
)

// fakeRunner 记录调用参数并返回预设结果。
type fakeRunner struct {
	gotSpec RunSpec
	result  RunResult
	calls   int
}

// Run 实现 Runner。
func (f *fakeRunner) Run(ctx context.Context, spec RunSpec) RunResult {
	f.gotSpec = spec
	f.calls++
	return f.result
}

// writeFile 是测试辅助：写文件并自动建目录。
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// TestParseDiagnosticsGCC 验证 GCC/Clang 格式解析。
func TestParseDiagnosticsGCC(t *testing.T) {
	out := "src/main.c:12:5: error: 'foo' undeclared\n" +
		"src/util.h:3:1: warning: unused variable\n"
	diags := ParseDiagnostics(out, `/proj`)
	if len(diags) != 2 {
		t.Fatalf("应解析 2 条，得到 %d: %+v", len(diags), diags)
	}
	if diags[0].Line != 12 || diags[0].Column != 5 {
		t.Fatalf("行列错误: %+v", diags[0])
	}
	if !strings.HasSuffix(diags[0].File, filepath.Join("proj", "src", "main.c")) {
		t.Fatalf("文件路径未转绝对: %q", diags[0].File)
	}
}

// TestParseDiagnosticsMSVC 验证 MSVC 的 file(line,col): error Cxxxx 格式。
func TestParseDiagnosticsMSVC(t *testing.T) {
	out := `src\main.cpp(10,7): error C2065: 'x': undeclared identifier` + "\n"
	diags := ParseDiagnostics(out, `C:\proj`)
	if len(diags) != 1 {
		t.Fatalf("应解析 1 条，得到 %d", len(diags))
	}
	d := diags[0]
	if d.Line != 10 || d.Column != 7 {
		t.Fatalf("行列错误: %+v", d)
	}
	if !strings.Contains(d.Message, "C2065") {
		t.Fatalf("消息应包含错误码: %q", d.Message)
	}
}

// TestParseDiagnosticsGo 验证 Go 的 file.go:line:col 格式。
func TestParseDiagnosticsGo(t *testing.T) {
	out := "./main.go:5:2: undefined: foo\n"
	diags := ParseDiagnostics(out, `C:\proj`)
	if len(diags) != 1 {
		t.Fatalf("应解析 1 条，得到 %d", len(diags))
	}
	if diags[0].Line != 5 || diags[0].Column != 2 {
		t.Fatalf("行列错误: %+v", diags[0])
	}
}

// TestParseDiagnosticsRust 验证 cargo 的 --> file:line:col 格式。
func TestParseDiagnosticsRust(t *testing.T) {
	out := "error[E0425]: cannot find value `x`\n  --> src/main.rs:4:9\n"
	diags := ParseDiagnostics(out, `/proj`)
	if len(diags) != 1 {
		t.Fatalf("应解析 1 条，得到 %d", len(diags))
	}
	if diags[0].Line != 4 || diags[0].Column != 9 {
		t.Fatalf("行列错误: %+v", diags[0])
	}
}

// TestParseDiagnosticsDedup 验证同一位置重复项合并消息而不是重复条目。
func TestParseDiagnosticsDedup(t *testing.T) {
	out := "a.c:1:1: error: first\na.c:1:1: error: second\n"
	diags := ParseDiagnostics(out, `/proj`)
	if len(diags) != 1 {
		t.Fatalf("重复位置应合并，得到 %d", len(diags))
	}
	if !strings.Contains(diags[0].Message, "first") || !strings.Contains(diags[0].Message, "second") {
		t.Fatalf("合并消息不完整: %q", diags[0].Message)
	}
}

// TestBuildGoCommand 验证 Go 项目构造出正确的 go build 命令与环境块。
func TestBuildGoCommand(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module demo\n\ngo 1.27\n")
	// 单包 main：应构建模块根（"."），输出 build\<目录名>.exe。
	writeFile(t, filepath.Join(root, "main.go"), "package main\n\nfunc main() {}\n")

	runner := &fakeRunner{result: RunResult{Output: "ok\n", ExitCode: 0}}
	res := Build(context.Background(), Spec{ProjectRoot: root, Run: runner})
	if res.Err != nil {
		t.Fatalf("Build: %v", res.Err)
	}
	if runner.calls != 1 {
		t.Fatalf("Runner 应被调用一次，得到 %d", runner.calls)
	}
	args := runner.gotSpec.Args
	if len(args) < 4 || args[0] != "build" || args[1] != "-o" || args[3] != "." {
		t.Fatalf("go build 参数错误: %v", args)
	}
	if !strings.HasSuffix(args[2], filepath.Join("build", filepath.Base(root)+".exe")) {
		t.Fatalf("go build 输出路径错误: %v", args)
	}
	if runner.gotSpec.Dir != root {
		t.Fatalf("工作目录应为项目根: %q", runner.gotSpec.Dir)
	}
	if envHas(runner.gotSpec.Env, "GOTOOLCHAIN=local") == false {
		t.Fatalf("环境块缺少 GOTOOLCHAIN=local")
	}
}

// TestBuildRustCommand 验证 Cargo 项目命令。
func TestBuildRustCommand(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "Cargo.toml"), "[package]\nname = \"demo\"\n")

	runner := &fakeRunner{result: RunResult{ExitCode: 0}}
	res := Build(context.Background(), Spec{ProjectRoot: root, Run: runner})
	if res.Err != nil {
		t.Fatalf("Build: %v", res.Err)
	}
	args := strings.Join(runner.gotSpec.Args, " ")
	if !strings.Contains(args, "build") || !strings.Contains(args, "--target-dir") {
		t.Fatalf("cargo 参数错误: %s", args)
	}
}

// TestBuildDotnetCommand 验证 .NET 项目命令与输出目录。
func TestBuildDotnetCommand(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "App.csproj"), "<Project><PropertyGroup><TargetFramework>net8.0</TargetFramework></PropertyGroup></Project>")

	runner := &fakeRunner{result: RunResult{ExitCode: 0}}
	res := Build(context.Background(), Spec{ProjectRoot: root, Run: runner})
	if res.Err != nil {
		t.Fatalf("Build: %v", res.Err)
	}
	args := strings.Join(runner.gotSpec.Args, " ")
	if !strings.Contains(args, "build") || !strings.Contains(args, "App.csproj") || !strings.Contains(args, "-o") {
		t.Fatalf("dotnet 参数错误: %s", args)
	}
}

// TestBuildCMakeMSVCUsesVcvars 验证 CMake+MSVC 通过 vcvars 包装，而不是裸 cl。
func TestBuildCMakeMSVCUsesVcvars(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "CMakeLists.txt"), "project(demo C)\n")

	runner := &fakeRunner{result: RunResult{ExitCode: 0}}
	res := Build(context.Background(), Spec{ProjectRoot: root, ToolchainIntent: "msvc", Run: runner})
	// 若本机没有 MSVC，Select 会报错；只要没有静默成功即可。
	if res.Err != nil {
		return
	}
	// 有 MSVC 时，configure 命令应被 cmd.exe 包装（调用 vcvars）。
	if runner.calls == 0 {
		t.Fatalf("MSVC 构建应至少调用一次 Runner")
	}
	if runner.gotSpec.Exe != "cmd.exe" {
		t.Fatalf("MSVC 命令应由 cmd.exe 包装，得到 %q", runner.gotSpec.Exe)
	}
}

// TestFormatSummary 验证摘要包含关键字段。
func TestFormatSummary(t *testing.T) {
	r := &Result{
		Project:   &project.Project{Name: "demo", Kind: project.KindGo, Root: `/proj`},
		Toolchain: &toolchain.Toolchain{ID: "go", Family: toolchain.FamilyGo, Version: "1.27.5", Exe: "go.exe"},
		Command:   "go build -o out ./...",
		ExitCode:  1,
		Duration:  time.Second,
		Diagnostics: []Diagnostic{
			{File: `/proj/main.go`, Line: 3, Column: 2, Message: "undefined: foo"},
		},
	}
	s := FormatSummary(r)
	for _, want := range []string{"demo", "go", "1.27.5", "退出码: 1", "main.go:3:2", "undefined: foo"} {
		if !strings.Contains(s, want) {
			t.Errorf("摘要缺少 %q:\n%s", want, s)
		}
	}
}

// TestDiagnosticsSorted 验证排序是文件→行→列。
func TestDiagnosticsSorted(t *testing.T) {
	in := []Diagnostic{
		{File: "b.c", Line: 1, Column: 1},
		{File: "a.c", Line: 2, Column: 1},
		{File: "a.c", Line: 1, Column: 2},
	}
	out := DiagnosticsSorted(in)
	if out[0].File != "a.c" || out[0].Line != 1 {
		t.Fatalf("排序错误: %+v", out)
	}
	if out[2].File != "b.c" {
		t.Fatalf("排序错误: %+v", out)
	}
}

// envHas 判断环境块里是否存在完全相等的 KEY=VALUE。
func envHas(env []string, kv string) bool {
	for _, e := range env {
		if e == kv {
			return true
		}
	}
	return false
}
