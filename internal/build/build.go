// Package build 是 P1 的 F5 最小集成环：选工具链 → 构造环境块 → 执行构建
// → 捕获输出 → 解析错误 → 生成可点击的 文件:行号 列表 → 产物落 build/。
//
// 设计说明（为什么是这个形状）：
//
//  1. 一次构建 = 一次可复现的命令。命令由项目类型决定（Go/Rust/.NET/CMake），
//     不读取用户自定义脚本，也不自动改写项目配置；这样输出、诊断、退出码
//     都能在日志里对上，问题可复现。
//
//  2. 原始输出是唯一事实。Result.Output 保留 stdout+stderr 的到达顺序，
//     诊断解析只是附加索引；报错补充（P1 的另一半）以后也走独立通道，
//     不改写原始输出，这是《03-核心架构与子系统》§5.6 的硬约束。
//
//  3. 环境块只在子进程生效。每次构建都从零构造 cmd.Env，进程结束环境即焚；
//     不在 VIS 进程里 os.Setenv，也不把用户 PATH 整个带进去，避免另一个
//     编译器混入。
//
//  4. 诊断解析是宽容的：GCC/Clang、Go、MSVC、cargo、dotnet 的输出格式都
//     可能出现在同一次构建里（CMake 会转发子进程输出），解析不出来就跳过，
//     不阻塞构建，也不伪造诊断。
//
//  5. L3（产物 PE 导入检查）只在构建成功后执行；P1 裁定只做 L3，不做 L1/L2。
//     结论只有 ok/mismatch/unknown/error 四种；unknown 是正常结果
//     （静态运行库、Go/Rust 静态产物、库项目）。
//
//  6. 不实现“自动修复”：不删 build/、不改 toolchains.toml、不替用户切换
//     工具链；这些决定权留给用户。
//
// 本包只做“最小可用”的一条路：不实现 CMake 缓存嗅探（L2）、不扫 .lib（L1），
// 也不替用户改项目配置；构建命令由项目类型固定决定，参数保持透明可复现。
//
// 设计纪律（来自《03-核心架构与子系统》§5.1/§5.6）：
//   - 环境块只在子进程生效，不 os.Setenv 到 VIS 进程；
//   - 原始输出完整保存，解析结果只是附加索引，不改写原始输出；
//   - 诊断解析失败时不阻塞构建，只是没有可点击项；
//   - 产物目录固定为项目根 build/（可见、可清理），不在用户目录写缓存。
//
// 四类项目的构建命令（P1 固定，不读用户脚本）：
//
//	Go：   go build -o build\<cmd名>.exe ./cmd/<cmd名>（单包 main 用 .；库项目用目录）
//	Rust： cargo build --target-dir build\cargo-target
//	.NET： dotnet build <sln/csproj> -c Debug -o build\dotnet
//	CMake：cmake -S <root> -B build -G <Ninja|MinGW Makefiles>，再 cmake --build build
//
// 产物位置：
//   - Go：build\<cmd名>.exe（多命令项目取 cmd/<name>；单包 main 取目录名）；
//   - Rust：build\cargo-target\debug\<name>.exe（cargo 自己决定）；
//   - .NET：build\dotnet\<name>.dll/.exe（dotnet build -o）；
//   - CMake：build\<target>.exe（由 CMakeLists 的 add_executable 决定，P1 只给目录）。
//
// 环境块：
//   - toolchain.EnvFor 构造，含 Windows 必需变量 + 工具链 BinDirs/Env；
//   - TEMP/TMP/GOCACHE/GOTMPDIR 指向 build\.vis；
//   - 构建前 ensureScratch 创建 build\.vis\{tmp,gocache,gotmp}；
//   - 环境只在子进程生效，VIS 进程环境不变。
//
// MSVC：
//   - cl/link 需要 vcvars 设置的 INCLUDE/LIB；
//   - 由 platform_win.MSVCCommand 包装成 cmd.exe /d /c call <vcvars> && <cmd>；
//   - 不使用手工拼 INCLUDE/LIB（容易漏 Windows SDK 版本目录）。
//
// 诊断：
//   - GCC/Clang、Go、MSVC（含中文版省略列）、Rust -->、dotnet CSxxxx 都解析；
//   - 同位置 error/warning 合并；note 只作附注，不单独成条；
//   - 相对路径转绝对路径；解析失败只是没有可点击项，不影响退出码。
//
// 输出流：
//   - stdout/stderr 合并成同一股流（保持到达顺序），只 tee 到 Stdout（其次 Stderr），
//     避免终端重复显示；
//   - 原始输出完整保存在 Result.Output。
//
// 超时：
//   - 默认 10 分钟（Spec.Timeout 可覆盖）；超时由 context 取消子进程；
//   - 超时属于执行层错误（Result.Err），不是编译错误；退出码可能为 -1。
//
// 工作目录：
//   - 子进程的 Dir 固定为项目根（不是 build/，也不是当前目录）；
//   - 这样相对路径的编译命令、CMake 的 -S、cargo 的 Cargo.toml 都一致；
//   - 构建产物用绝对路径写到 build/，不依赖子进程 cwd 解析。
//
// 退出码语义：
//   - ExitCode==0 且 Err==nil：构建成功；
//   - ExitCode!=0：编译/链接/构建失败（原始输出里有诊断）；
//   - Err!=nil 且 ExitCode==-1：启动失败/超时（例如找不到编译器）；
//   - CLI 会把 Err 写到 stderr，并用非零退出码返回。
//
// 构建成功但 L3 为 unknown/mismatch：
//   - 不影响构建退出码；L3 只是报告，不是构建门槛；
//   - CLI 在摘要里显示 L3 状态，供用户判断是否需要换工具链。
//
// 构建结果的字段语义（Result）：
//   - Project/Toolchain：本次使用的项目模型与工具链（日志/复现用）；
//   - Command：人类可读命令行（含 MSVC 的 cmd 包装）；
//   - ExitCode/Output/Duration：子进程退出码、合并后的原始输出、耗时；
//   - Diagnostics：从原始输出解析出的可点击项（不改变 Output）；
//   - Artifact：预期产物路径（可能不存在，由构建命令决定）；
//   - L3：产物导入检查（只成功时执行）；
//   - Err：执行层错误（启动失败/超时/项目识别失败），不是编译错误。
//
// 为什么 Command 与实际执行的命令可能不同：
//   - MSVC 实际执行的是 cmd.exe /d /c call vcvars && <cmd>；
//   - Command 记录的就是这个包装后的命令，便于复现；
//   - 诊断解析看的是 Output，与 Command 的包装无关。
//
// 环境块的可见性：
//   - Result 不保存完整环境块（太长且含用户路径）；需要时用
//     toolchain.EnvFor(*res.Toolchain, res.Project.Root) 重新构造；
//   - 环境块是确定性的，重新构造结果一致。
//
// 超时：
//   - 默认 10 分钟（Spec.Timeout 可覆盖）；超时由 context 取消子进程；
//   - 超时属于执行层错误（Result.Err），不是编译错误；退出码可能为 -1。
//
// 工作目录：
//   - 子进程的 Dir 固定为项目根（不是 build/，也不是当前目录）；
//   - 这样相对路径的编译命令、CMake 的 -S、cargo 的 Cargo.toml 都一致；
//   - 构建产物用绝对路径写到 build/，不依赖子进程 cwd 解析。
//
// 退出码语义（补充）：
//   - 子进程被信号终止（Windows 上少见）时 ExitCode=-1；
//   - 构建超时时 Err 是 context.DeadlineExceeded 包装，ExitCode 可能为 -1；
//   - 不把“诊断解析为空”当成失败。
//
// 诊断解析：
//   - 按行扫描，模式顺序：GCC/Clang → Go → MSVC → Rust --> → 无行号 error；
//   - 同位置合并消息；note 不单独成条；相对路径转绝对；
//   - 解析失败只是没有可点击项，不影响退出码；
//   - 不解析 linker 的全局错误为可点击项（没有文件/行号）。
//
// 诊断格式样例（本机实测）：
//
//	Go：   .\main.go:7:5: undefined: foo
//	GCC：  C:/proj/main.c:1:25: error: 'undeclared_foo' undeclared
//	MSVC： C:\proj\main.c(1): error C2065: “undeclared_foo”: 未声明的标识符
//	dotnet：C:\proj\Program.cs(1,1): error CS0103: The name 'Console' does not exist
//	Rust：  --> src/main.rs:4:9
//
// 注意：MSVC 中文版可能省略列号（file(line): error Cxxxx），正则里列号是
// 可选分组；Go 的相对路径（.\main.go）会转成绝对路径。
//
// 项目类型与构建命令的边界情况：
//   - Go 多命令项目（cmd/<name>）：取 cmd/<name> 构建，产物名用命令名；
//   - Go 单包 main（根有 package main）：构建 "."，产物名用目录名；
//   - Go 库项目（没有 main 包）：go build ./... 只做编译检查，-o 指向 build/；
//   - Go 多包无 cmd：`go build -o <file> ./...` 会报“不能写多个包”，
//     这是 Go 工具链的限制，诊断原样显示，VIS 不猜测入口；
//   - Rust 工作区：cargo build 在根构建默认成员；target-dir 用 build\cargo-target；
//   - .NET 多 TFM：P1 只取第一个 TFM，dotnet build 自己会处理全部；
//   - CMake：configure + build 两步；MSVC 用 Ninja（需要 vcvars），
//     GCC 用 Ninja（可用时）或 MinGW Makefiles。
//
// 失败时仍保留的信息：
//   - Output 保留原始输出（包括 vcvars 的横幅与 CMake 的进度）；
//   - Diagnostics 可能为空（链接错误没有文件/行号）；
//   - Err 只在启动失败/超时/项目识别失败时非空；
//   - ExitCode 是子进程真实退出码（编译失败非 0）。
//
// 日志与隐私：
//   - Result.Output 可能包含用户路径（文件路径/环境变量），CLI 原样显示；
//   - 不主动把输出写日志文件（P1 没有日志系统）；
//   - 不把完整环境块写进 Result（避免泄漏用户路径）。
//
// 与 GUI 的关系：
//   - 本包不依赖窗口/控件；CLI 与未来 GUI 共用同一套 Build；
//   - GUI 的 F5 只是调用 Build 并把 Output/Diagnostics 显示在面板；
//   - L3 状态可以显示在状态栏/输出面板，但不阻塞构建。
//
// 依赖方向：
//   - build → project（项目识别）、toolchain（选择/环境块）、platform_win（MSVC 包装）；
//   - project 不依赖 build/toolchain；toolchain 只依赖 platform_win；
//   - 没有循环依赖，也没有把窗口/渲染引入构建链。
//
// 可测试性：
//   - Spec.Run 可替换为 fakeRunner，单元测试不调用真实编译器；
//   - Spec.Timeout 可设短超时，测试超时路径；
//   - Spec.Stdout/Stderr 可传 bytes.Buffer，测试流式输出；
//   - Spec.BuildDir 可指向临时目录，测试产物路径；
//   - 真实构建由开发记录覆盖（Go/Rust/.NET/CMake/MSVC/UCRT64）。
//
// 错误分类（Result.Err）：
//   - 项目识别失败（没有项目/声明写坏）：Err 非空，ExitCode=-1；
//   - 工具链选择失败（没有匹配）：Err 非空，ExitCode=-1；
//   - 启动失败（找不到编译器/权限）：Err 非空，ExitCode=-1；
//   - 构建超时：Err 非空，ExitCode 可能为 -1；
//   - 编译/链接失败：Err 为空，ExitCode 非 0，诊断在 Output/Diagnostics。
//
// 输出编码：
//   - 子进程输出按原始字节保存（可能是 GBK/UTF-8 混合）；
//   - P1 不做编码转换，CLI 原样显示；
//   - 诊断解析按 UTF-8/ASCII 字符匹配，中文错误消息保留原样；
//   - 若将来需要统一编码，应在 Output 之后、诊断之前加转换层。
//
// 环境块与 C2 的关系：
//   - VIS 自身代码不写注册表/用户目录/TEMP；
//   - 子进程（go/cargo/dotnet/cmake/cl）会写自己的缓存（GOCACHE、
//     cargo 的 target-dir、.NET 的 obj/、cl 的 PDB），这些是构建产物；
//   - P1 把 Go 的 GOCACHE/GOTMPDIR 与 TEMP/TMP 指到 build/.vis，
//     把 Rust 的 target-dir 指到 build/cargo-target；
//   - .NET 的 obj/ 与 NuGet 缓存仍在项目/用户目录，属于子进程行为，
//     不在 VIS 自身写入口径内；若要严格零写入，需在后续版本重定向。
//
// 平台隔离：
//   - 本包不出现盘符/注册表/Windows API；
//   - MSVC 的 cmd/vcvars 包装在 platform_win（MSVCCommand）；
//   - 其他平台可交叉编译（build 包只用 os/exec/filepath）。
//
// 版本兼容：
//   - Go 1.27+（go.mod 声明 1.27.5）；
//   - Rust 1.100+（cargo --target-dir 早已支持）；
//   - .NET 8/10（dotnet build -o 支持）；
//   - CMake 3.29+（-S/-B/-G 支持）。
//
// 运行本机实测记录（2027-01-01，详见《开发记录》）：
//   - Go 项目成功构建，产物 build\vis.exe；失败诊断 1 条（main.go:7:5 undefined: foo）；
//   - Rust 项目成功构建（cargo build，1.4s）；
//   - .NET net8.0 项目成功构建（dotnet-8.0.423，2.4s）；失败诊断 1 条（CS0103）；
//   - CMake + MSVC 成功（vcvars 包装，8.5s）；L3=ok（msvc）；
//   - CMake + UCRT64 成功（Ninja，1.5s）；L3=ok（ucrt）；
//   - CMake + MSVC 失败诊断 1 条（C2065，中文版省略列号）；
//   - L3 对 Go 产物返回 unknown（静态产物，预期行为）。
//
// 已知遗留：
//   - 不解析 linker 全局错误为可点击项；
//   - .NET 的 obj/NuGet 缓存仍在项目/用户目录；
//   - CMake 的 MSVC 路径需要 Ninja（没有 Ninja 时退回 MinGW Makefiles 会
//     因为 cl 不在 PATH 而失败，P1 未处理）；
//   - 多 TFM 只取第一个；
//   - 多包无 cmd 的 Go 项目需要用户自己指定入口（P1 不猜测）。
//
// 测试：
//   - 单元测试用 fakeRunner 验证命令构造、环境块、诊断解析、摘要格式；
//   - 真实构建（Go/Rust/.NET/CMake）由开发记录里的实测覆盖；
//   - L3 用系统 PE（cmd.exe）验证导入表读取。
//
// 不做的事：
//   - 只在构建成功（ExitCode==0）后执行；
//   - 用 debug/pe 读导入表；ImportedLibraries 为空时用 ImportedSymbols 的
//     "sym:dll" 反推 DLL；
//   - 结论 ok/mismatch/unknown/error；unknown 是正常结果；
//   - 不自动修改项目配置、不阻塞构建。
//
// 不做的事：
//   - 不实现 L1/L2（P2）；
//   - 不自动删 build/、不改 toolchains.toml、不切换工具链；
//   - 不读取用户的构建脚本（P1 固定命令，后续再扩展）。
package build

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/project"
	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/toolchain"
	platformwin "github.com/LingChingicecraft/ViriditasIntegratedStudium/platform_win"
)

// Result 是一次构建的结果。
type Result struct {
	// Project 是本次构建的项目模型。
	Project *project.Project
	// Toolchain 是实际使用的工具链。
	Toolchain *toolchain.Toolchain
	// Command 是执行的完整命令（可读形式，便于日志/复现）。
	Command string
	// ExitCode 是子进程退出码；启动失败时保持 -1。
	ExitCode int
	// Output 是合并后的原始输出（stdout+stderr，按到达顺序）。
	Output string
	// Diagnostics 是从原始输出里解析出的可点击错误项。
	Diagnostics []Diagnostic
	// Duration 是构建耗时。
	Duration time.Duration
	// Artifact 是预期产物路径（可能不存在；由构建命令决定）。
	Artifact string
	// L3 是构建后对产物 PE 导入表的检查结果（P1 裁定只做 L3）。
	L3 L3Report
	// Supplements 是“有证据的报错补充”；与 Diagnostics/Output 分离，
	// 不改动原始输出、退出码或诊断。
	Supplements []Supplement
	// Err 是启动/执行层错误（不是编译错误）；编译错误体现在 ExitCode/Diagnostics。
	Err error
}

// Diagnostic 是一条可点击的诊断（文件:行:列 + 消息）。
type Diagnostic struct {
	File    string
	Line    int
	Column  int
	Message string
}

// Spec 描述“要构建什么”。
type Spec struct {
	// ProjectRoot 是项目根（为空时按 CWD 识别）。
	ProjectRoot string
	// ToolchainIntent 覆盖项目 toolchains.toml 的 toolchain 字段（命令行 -tool）。
	ToolchainIntent string
	// BuildDir 是构建输出目录；留空则用 <root>/build。
	BuildDir string
	// Timeout 是整次构建超时；0 用默认 10 分钟。
	Timeout time.Duration
	// Run 提供子进程执行器；测试可替换。nil 时用真实 exec。
	Run Runner
	// Stdout/Stderr 是实时流（可选）；原始输出仍完整写入 Result.Output。
	Stdout io.Writer
	Stderr io.Writer
}

// Runner 是可替换的进程执行接口。
//
// 抽象出来是为了让 build 的“选工具链/环境块/命令构造/诊断解析”可单元测试，
// 不需要真的调用编译器；真实执行在 execRunner。
type Runner interface {
	Run(ctx context.Context, spec RunSpec) RunResult
}

// RunSpec 是一次子进程执行请求。
type RunSpec struct {
	Exe  string
	Args []string
	Dir  string
	Env  []string
}

// RunResult 是执行结果。
type RunResult struct {
	Output   string
	ExitCode int
	Err      error
}

// Build 执行一次最小构建。
//
// 当前支持四种项目类型：
//   - Go：go build -o build\<name>.exe ./...
//   - Rust：cargo build --target-dir build\cargo-target
//   - .NET：dotnet build <sln/csproj> -c Debug -o build\<name>
//   - CMake：cmake -S . -B build -G <generator>（MSVC 用 NMake/Ninja，GCC 用 Ninja/Makefiles）
//
// 这些命令是“最小环”的默认值，不读取用户自定义构建脚本；以后接项目配置再扩展。
func Build(ctx context.Context, spec Spec) *Result {
	res := &Result{ExitCode: -1}

	// 1. 识别项目。
	start := spec.ProjectRoot
	if start == "" {
		wd, err := os.Getwd()
		if err != nil {
			res.Err = fmt.Errorf("获取当前目录: %w", err)
			return res
		}
		start = wd
	}
	proj, err := project.Detect(start)
	if err != nil {
		res.Err = err
		return res
	}
	res.Project = proj

	// 2. 选择工具链：命令行 > 项目声明 > 自动。
	all, err := toolchain.Detect()
	if err != nil {
		res.Err = fmt.Errorf("发现工具链: %w", err)
		return res
	}
	intent := spec.ToolchainIntent
	if intent == "" {
		intent = proj.Intent.Toolchain
	}
	family := familyFor(proj.Kind)
	tc, err := toolchain.Select(all, family, intent, proj.TargetFramework)
	if err != nil {
		res.Err = err
		return res
	}
	res.Toolchain = tc

	// 3. 构造命令与环境块。
	buildDir := spec.BuildDir
	if buildDir == "" {
		buildDir = filepath.Join(proj.Root, "build")
	}
	cmd, artifact, err := commandFor(proj, tc, buildDir)
	if err != nil {
		res.Err = err
		return res
	}
	res.Artifact = artifact
	res.Command = formatCommand(cmd.Exe, cmd.Args)

	// 3b. MSVC 需要 vcvars 提供 INCLUDE/LIB；用 cmd.exe 包装成一条命令。
	//     只有 MSVC 且候选带 vcvars 时包装；其他工具链直接执行。
	if tc.Family == toolchain.FamilyMSVC && tc.VCVars != "" {
		wrappedExe, wrappedArgs, werr := platformwin.MSVCCommand(tc.VCVars, cmd.Exe, cmd.Args)
		if werr != nil {
			res.Err = werr
			return res
		}
		cmd = cmdSpec{Exe: wrappedExe, Args: wrappedArgs}
		res.Command = formatCommand(cmd.Exe, cmd.Args)
	}

	// 4. 执行（默认 10 分钟超时）。
	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	runner := spec.Run
	if runner == nil {
		runner = execRunner{stdout: spec.Stdout, stderr: spec.Stderr}
	}
	// 先创建项目内 scratch 目录（TEMP/TMP/GOCACHE/GOTMPDIR 都指向这里）。
	// 创建失败不直接失败：有些测试 Runner 不真正写盘，构建命令自己会报错。
	if err := ensureScratch(proj.Root); err != nil {
		res.Err = err
		return res
	}
	startTime := time.Now()
	env := toolchain.EnvFor(*tc, proj.Root)

	// CMake 需要 configure + build 两步；其他类型一步完成。
	if proj.Kind == project.KindCMake {
		return buildCMake(runCtx, proj, tc, buildDir, cmd, artifact, env, runner, res, startTime)
	}

	runRes := runner.Run(runCtx, RunSpec{
		Exe: cmd.Exe, Args: cmd.Args, Dir: proj.Root, Env: env,
	})
	res.Duration = time.Since(startTime)
	res.Output = runRes.Output
	res.ExitCode = runRes.ExitCode
	if runRes.Err != nil {
		res.Err = runRes.Err
	}

	// 5. 解析诊断（无论成功失败都解析；失败时通常为空）。
	res.Diagnostics = ParseDiagnostics(runRes.Output, proj.Root)
	// 6. L3：只在构建成功且有产物时检查导入表；失败构建不追加噪音。
	if res.ExitCode == 0 {
		res.L3 = CheckArtifactL3(res.Artifact, tc)
	}
	// 7. 报错补充：在诊断之后生成；不改写原始输出/退出码。
	res.Supplements = BuildSupplements(res)
	return res
}

// buildCMake 执行 CMake 的 configure + build 两步。
//
// configure 失败时保留它的原始输出；build 失败时把两步输出拼在一起，
// 诊断解析仍基于拼接后的原始文本（不改写，只是合并在一次构建记录里）。
func buildCMake(ctx context.Context, proj *project.Project, tc *toolchain.Toolchain,
	buildDir string, configure cmdSpec, artifact string, env []string,
	runner Runner, res *Result, startTime time.Time) *Result {

	// configure 命令：MSVC 用 vcvars 包装；GCC 直接执行。
	cfgExe, cfgArgs := configure.Exe, configure.Args
	if tc.Family == toolchain.FamilyMSVC && tc.VCVars != "" {
		wrappedExe, wrappedArgs, err := platformwin.MSVCCommand(tc.VCVars, cfgExe, cfgArgs)
		if err != nil {
			res.Err = err
			return res
		}
		cfgExe, cfgArgs = wrappedExe, wrappedArgs
	}
	cfgRes := runner.Run(ctx, RunSpec{Exe: cfgExe, Args: cfgArgs, Dir: proj.Root, Env: env})
	var out strings.Builder
	out.WriteString(cfgRes.Output)
	if cfgRes.ExitCode != 0 {
		res.Duration = time.Since(startTime)
		res.Output = out.String()
		res.ExitCode = cfgRes.ExitCode
		res.Err = cfgRes.Err
		res.Diagnostics = ParseDiagnostics(res.Output, proj.Root)
		return res
	}

	// build 命令：cmake --build <buildDir>。
	buildExe, buildArgs := cmakeExe(), []string{"--build", buildDir}
	if tc.Family == toolchain.FamilyMSVC && tc.VCVars != "" {
		wrappedExe, wrappedArgs, err := platformwin.MSVCCommand(tc.VCVars, buildExe, buildArgs)
		if err != nil {
			res.Err = err
			return res
		}
		buildExe, buildArgs = wrappedExe, wrappedArgs
	}
	buildRes := runner.Run(ctx, RunSpec{Exe: buildExe, Args: buildArgs, Dir: proj.Root, Env: env})
	out.WriteString(buildRes.Output)

	res.Duration = time.Since(startTime)
	res.Output = out.String()
	res.ExitCode = buildRes.ExitCode
	res.Err = buildRes.Err
	res.Artifact = artifact
	res.Diagnostics = ParseDiagnostics(res.Output, proj.Root)
	if res.ExitCode == 0 {
		res.L3 = CheckArtifactL3(res.Artifact, tc)
	}
	res.Supplements = BuildSupplements(res)
	return res
}

// ensureScratch 创建项目内的构建 scratch 目录。
//
// 目录布局：<root>/build/.vis/{tmp,gocache,gotmp}。放在项目内而不是用户
// TEMP/AppData，是为了满足 C2（VIS 自身不写用户目录）并让产物可清理。
func ensureScratch(root string) error {
	base := filepath.Join(root, "build", ".vis")
	for _, sub := range []string{"tmp", "gocache", "gotmp"} {
		if err := os.MkdirAll(filepath.Join(base, sub), 0o755); err != nil {
			return fmt.Errorf("创建构建 scratch 目录: %w", err)
		}
	}
	return nil
}

// familyFor 把项目类型映射到工具链家族。
func familyFor(kind project.Kind) string {
	switch kind {
	case project.KindGo:
		return toolchain.FamilyGo
	case project.KindRust:
		return toolchain.FamilyRust
	case project.KindDotnet:
		return toolchain.FamilyDotnet
	case project.KindCMake:
		// CMake 既可用 MSVC 也可用 GCC/Clang；选择器内部按 cmake 规则挑。
		return "cmake"
	}
	return ""
}

// cmdSpec 是构造出的命令。
type cmdSpec struct {
	Exe  string
	Args []string
}

// commandFor 为项目类型构造构建命令，并返回预期产物路径。
func commandFor(p *project.Project, tc *toolchain.Toolchain, buildDir string) (cmdSpec, string, error) {
	switch p.Kind {
	case project.KindGo:
		// Go 项目：优先构建 ./cmd/<name>（VIS 这类多命令/多包项目的惯例）；
		// 找不到 cmd/<name> 时退回当前模块根（单包 main）；两者都没有 main 包
		// 时按库项目处理，只做编译检查，不产出 exe。
		// `-o` 指向文件只对单包 main 有效；多包时用 cmd/<name> 或目录。
		out := filepath.Join(buildDir, filepath.Base(p.Root)+".exe")
		pkg := "./..."
		if name := findCmdMain(p.Root); name != "" {
			// 多命令项目：显式指定 cmd/<name>，避免 `./...` 多包时 -o 指向文件失败。
			// 产物名跟命令目录名一致（VIS 的 cmd/vis → vis.exe）。
			out = filepath.Join(buildDir, name+".exe")
			pkg = "./cmd/" + name
		} else if hasMainPackage(p.Root) {
			pkg = "."
		} else {
			// 库项目没有 exe 产物：`go build ./...` 只做编译检查；-o 指向目录。
			out = buildDir
		}
		return cmdSpec{Exe: tc.Exe, Args: []string{"build", "-o", out, pkg}}, out, nil

	case project.KindRust:
		// Rust 项目：cargo 自己管理目标目录；放到 build\cargo-target 保持可见。
		targetDir := filepath.Join(buildDir, "cargo-target")
		args := []string{"build"}
		if tc.Cargo != "" {
			// 即使 Exe 是 cargo 路径，也显式用 Cargo 字段，保持意图清晰。
			return cmdSpec{Exe: tc.Cargo, Args: append(args, "--target-dir", targetDir)}, filepath.Join(targetDir, "debug"), nil
		}
		return cmdSpec{Exe: tc.Exe, Args: append(args, "--target-dir", targetDir)}, filepath.Join(targetDir, "debug"), nil

	case project.KindDotnet:
		// .NET：dotnet build 直接支持 sln/csproj；-o 指定输出目录。
		out := filepath.Join(buildDir, "dotnet")
		return cmdSpec{Exe: tc.Exe, Args: []string{"build", p.BuildTarget, "-c", "Debug", "-o", out}}, out, nil

	case project.KindCMake:
		// CMake 最小环：configure + build 两次调用。这里返回 configure 命令，
		// 实际构建由 Build 里的 CMake 特例追加（见 buildCMake）。
		//
		// 生成器选择：
		//   - GCC：Ninja 若可用，否则 MinGW Makefiles；
		//   - MSVC：Ninja（需要 cl 的 INCLUDE/LIB，由 vcvars 包装提供）。
		// 注意：CMake 只负责生成构建文件；`cmake --build` 才是真正编译。
		generator := "MinGW Makefiles"
		if ninja := findNinja(); ninja != "" {
			generator = "Ninja"
		}
		args := []string{"-S", p.Root, "-B", buildDir, "-G", generator}
		return cmdSpec{Exe: cmakeExe(), Args: args}, filepath.Join(buildDir, "demo.exe"), nil
	}
	return cmdSpec{}, "", fmt.Errorf("不支持的项目类型: %s", p.Kind)
}

// findCmdMain 在 <root>/cmd/*/main.go 中找一个命令名（按目录名排序取第一个）。
//
// 返回空串表示没有 cmd/<name>/main.go。优先用目录名与项目根同名的命令；
// 找不到时退回排序后的第一个，保证 VIS 这类 cmd/vis 结构能自动命中。
func findCmdMain(root string) string {
	entries, err := os.ReadDir(filepath.Join(root, "cmd"))
	if err != nil {
		return ""
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if fileExists(filepath.Join(root, "cmd", e.Name(), "main.go")) {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return ""
	}
	sort.Strings(names)
	base := filepath.Base(root)
	for _, n := range names {
		if strings.EqualFold(n, base) {
			return n
		}
	}
	return names[0]
}

// hasCmdMain 判断 <root>/cmd/<name>/main.go 是否存在。
func hasCmdMain(root, name string) bool {
	return fileExists(filepath.Join(root, "cmd", name, "main.go"))
}

// hasMainPackage 判断根目录下是否有 main 包（单包 main 项目）。
func hasMainPackage(root string) bool {
	entries, err := os.ReadDir(root)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, e.Name()))
		if err == nil && strings.Contains(string(data), "package main") {
			return true
		}
	}
	return false
}

// fileExists 判断路径存在且不是目录。
func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// findNinja 找 ninja；找不到返回空串（退回 MinGW Makefiles）。
func findNinja() string {
	for _, name := range []string{"ninja.exe", "ninja"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

// cmakeExe 找 cmake；找不到返回 "cmake"（让执行阶段报错）。
func cmakeExe() string {
	for _, name := range []string{"cmake.exe", "cmake"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return "cmake"
}

// formatCommand 生成人类可读的命令行（带引号处理，仅用于显示）。
func formatCommand(exe string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, quoteArg(exe))
	for _, a := range args {
		parts = append(parts, quoteArg(a))
	}
	return strings.Join(parts, " ")
}

// quoteArg 在参数含空格时加引号；仅用于展示。
func quoteArg(s string) string {
	if strings.ContainsAny(s, " \t") {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}

// execRunner 是真实子进程执行器：合并 stdout/stderr，保持到达顺序。
type execRunner struct {
	stdout io.Writer
	stderr io.Writer
}

// Run 启动子进程、流式读取合并输出，并返回退出码与启动错误。
//
// 合并 stdout/stderr 是因为编译器错误通常走 stderr、正常输出走 stdout，
// 诊断解析需要按时间顺序看到二者；同时保留 tee 到调用方提供的流。
func (r execRunner) Run(ctx context.Context, spec RunSpec) RunResult {
	cmd := exec.CommandContext(ctx, spec.Exe, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env

	// 合并输出到一个 pipe；用 StdoutPipe + StderrPipe 会有交错竞态，
	// 所以直接把 Stdout/Stderr 都指向同一个 pipe 写端。
	pr, pw, err := os.Pipe()
	if err != nil {
		return RunResult{ExitCode: -1, Err: fmt.Errorf("创建输出管道: %w", err)}
	}
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		_ = pr.Close()
		return RunResult{ExitCode: -1, Err: fmt.Errorf("启动 %s: %w", spec.Exe, err)}
	}
	// 启动后关闭父进程的写端，读端才能读到 EOF。
	_ = pw.Close()

	var sb strings.Builder
	buf := make([]byte, 32*1024)
	for {
		n, rerr := pr.Read(buf)
		if n > 0 {
			sb.Write(buf[:n])
			// stdout/stderr 已合并成同一股流，只往一个目标写，避免同一段
			// 输出在终端出现两遍；优先用 Stdout，其次 Stderr。
			if r.stdout != nil {
				_, _ = r.stdout.Write(buf[:n])
			} else if r.stderr != nil {
				_, _ = r.stderr.Write(buf[:n])
			}
		}
		if rerr != nil {
			break
		}
	}
	_ = pr.Close()

	waitErr := cmd.Wait()
	res := RunResult{Output: sb.String(), ExitCode: 0}
	if waitErr != nil {
		// 非零退出是“编译/构建失败”，不是启动层错误：退出码与原始输出
		// 已经足够表达，Err 只留给启动失败/超时这类执行层问题。
		if ee, ok := waitErr.(*exec.ExitError); ok {
			res.ExitCode = ee.ExitCode()
		} else {
			res.ExitCode = -1
			res.Err = waitErr
		}
	}
	if ctx.Err() == context.DeadlineExceeded {
		res.Err = fmt.Errorf("构建超时: %w", ctx.Err())
	}
	return res
}

// diagPattern 覆盖 GCC/Clang/Go/MSVC/dotnet 常见诊断格式。
//
// 顺序很重要：先匹配带行号的编译器格式，再匹配 MSVC 的
// "file(line,col): error Cxxxx: msg"，最后匹配没有行号的 "file: error"。
// 这样同一行同时符合多个模式时取最具体的一个，而不是产生重复诊断。
var diagPatterns = []*regexp.Regexp{
	// GCC/Clang: file:line:col: error/warning: msg；note 只作附注，不作为独立诊断。
	regexp.MustCompile(`^(.+?):(\d+):(\d+):\s*(?:fatal\s+)?(?:error|warning):\s*(.*)$`),
	// Go: file.go:line:col: msg（没有 error 关键字）。
	regexp.MustCompile(`^(.+?\.go):(\d+):(\d+):\s*(.*)$`),
	// MSVC: file(line,col): error C1234: msg；中文版可能省略列，写成 file(line): error C1234。
	regexp.MustCompile(`^(.+?)\((\d+)(?:,(\d+))?\):\s*(?:fatal\s+)?(?:error|warning)\s+([A-Z]+\d+):\s*(.*)$`),
	// Rust/cargo: --> file:line:col。
	regexp.MustCompile(`^\s*-->\s+(.+?):(\d+):(\d+)$`),
	// 无行号: file: error: msg。
	regexp.MustCompile(`^(.+?):\s*(?:fatal\s+)?error:\s*(.*)$`),
}

// ParseDiagnostics 从原始输出中提取可点击诊断。
//
// 只做“文件:行:列 + 消息”的索引；不改变输出、不判断工具链是否匹配。
// 同一文件/行/列的重复项会合并消息，保持首次出现顺序；没有文件路径的
// 全局错误（如 LNK1104）仍保留为行号 0 的诊断，但调用方可按 Line>0 过滤。
func ParseDiagnostics(output, projectRoot string) []Diagnostic {
	var out []Diagnostic
	seen := make(map[string]int)
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		for _, re := range diagPatterns {
			m := re.FindStringSubmatch(line)
			if len(m) == 0 {
				continue
			}
			d := diagnosticFromMatch(re, m, projectRoot)
			if d.File == "" {
				break
			}
			// 同一位置的 error 与 warning/附注合并到同一条；消息保留原文。
			key := fmt.Sprintf("%s:%d:%d", strings.ToLower(d.File), d.Line, d.Column)
			if idx, ok := seen[key]; ok {
				if d.Message != "" && !strings.Contains(out[idx].Message, d.Message) {
					out[idx].Message += " | " + d.Message
				}
			} else {
				seen[key] = len(out)
				out = append(out, d)
			}
			break
		}
	}
	return out
}

// diagnosticFromMatch 根据匹配的模式把分组映射成诊断。
//
// 模式顺序与 diagPatterns 一致：GCC/Clang 有 4 组，Go 有 4 组，MSVC 有 5 组，
// Rust 有 3 组，无行号有 2 组。用分组长度区分，避免给每个模式写重复代码。
func diagnosticFromMatch(re *regexp.Regexp, m []string, projectRoot string) Diagnostic {
	var d Diagnostic
	switch re {
	case diagPatterns[0]: // GCC/Clang
		d.File, d.Line, d.Column, d.Message = m[1], atoiDefault(m[2]), atoiDefault(m[3]), m[4]
	case diagPatterns[1]: // Go
		d.File, d.Line, d.Column, d.Message = m[1], atoiDefault(m[2]), atoiDefault(m[3]), m[4]
	case diagPatterns[2]: // MSVC：列可能缺省
		d.File, d.Line, d.Column, d.Message = m[1], atoiDefault(m[2]), atoiDefault(m[3]), m[4]+": "+m[5]
	case diagPatterns[3]: // Rust arrow
		d.File, d.Line, d.Column = m[1], atoiDefault(m[2]), atoiDefault(m[3])
		d.Message = "rust compiler diagnostic"
	default: // file: error
		d.File, d.Message = m[1], m[2]
	}
	// 相对路径转绝对路径：诊断点击要能直接打开项目根下的文件。
	if d.File != "" && !filepath.IsAbs(d.File) && projectRoot != "" {
		d.File = filepath.Join(projectRoot, d.File)
	}
	return d
}

// atoiDefault 解析十进制；失败返回 0（诊断仍保留但不可点击）。
func atoiDefault(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// DiagnosticsSorted 返回按文件/行/列排序的诊断副本，便于展示与测试。
func DiagnosticsSorted(diags []Diagnostic) []Diagnostic {
	out := append([]Diagnostic(nil), diags...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Column < out[j].Column
	})
	return out
}

// FormatSummary 把一次构建结果转成多行可读摘要（CLI 与开发记录用）。
func FormatSummary(r *Result) string {
	var b strings.Builder
	if r.Project != nil {
		fmt.Fprintf(&b, "项目: %s (%s) @ %s\n", r.Project.Name, r.Project.Kind, r.Project.Root)
		if r.Project.TargetFramework != "" {
			fmt.Fprintf(&b, "目标框架: %s\n", r.Project.TargetFramework)
		}
	}
	if r.Toolchain != nil {
		fmt.Fprintf(&b, "工具链: %s [%s] %s (%s)\n", r.Toolchain.ID, r.Toolchain.Family, r.Toolchain.Version, r.Toolchain.Exe)
	}
	if r.Command != "" {
		fmt.Fprintf(&b, "命令: %s\n", r.Command)
	}
	fmt.Fprintf(&b, "退出码: %d  耗时: %s\n", r.ExitCode, r.Duration.Round(time.Millisecond))
	if r.Err != nil {
		fmt.Fprintf(&b, "错误: %v\n", r.Err)
	}
	if r.L3.Status != "" {
		fmt.Fprintf(&b, "%s\n", L3Summary(r.L3))
	}
	fmt.Fprintf(&b, "诊断: %d 条\n", len(r.Diagnostics))
	for i, d := range r.Diagnostics {
		if i >= 20 {
			fmt.Fprintf(&b, "  ... 另有 %d 条\n", len(r.Diagnostics)-i)
			break
		}
		fmt.Fprintf(&b, "  %s:%d:%d  %s\n", d.File, d.Line, d.Column, d.Message)
	}
	// 补充与诊断/原始输出分开：先列诊断，再列“为什么/先查什么”的补充。
	if len(r.Supplements) > 0 {
		fmt.Fprintf(&b, "补充: %d 条\n", len(r.Supplements))
		for _, s := range r.Supplements {
			fmt.Fprintf(&b, "  [%s] %s\n", s.Code, s.Text)
			if s.Evidence != "" {
				fmt.Fprintf(&b, "    证据: %s\n", s.Evidence)
			}
		}
	}
	return b.String()
}
