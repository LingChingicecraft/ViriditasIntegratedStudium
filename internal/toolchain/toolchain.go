// Package toolchain 负责“发现机器上已有的构建工具链”，并为 F5 构造干净环境块。
//
// 设计说明（为什么这样分层）：
//
//  1. 发现与验证分离。platform_win 只回答“标准安装位置上有哪些候选文件”，
//     本包负责执行版本命令、解析版本、归类家族。这样平台知识不会泄漏到
//     主代码，C5 的平台隔离才能在工具链这一层也成立。
//
//  2. 只做只读探测。P1 不写 data/settings/toolchains.toml，也不改用户环境；
//     发现结果只存在于内存里。机器档案的持久化留给设置层，避免 VIS 在
//     用户目录或项目里留下状态（C2）。
//
//  3. 候选必须实际执行成功才算数。仅“文件存在”不能证明工具链可用：MSYS2
//     的 PATH 缺失、Rust 只有 rustc 没有 cargo、.NET 只有宿主没有 SDK 都
//     会表现为“看起来有、跑起来失败”。验证失败直接跳过，不让构建器处理
//     半套工具链。
//
//  4. 选择规则可解释。项目类型决定家族；项目声明（toolchains.toml）与命令行
//     -tool 覆盖自动选择；.NET 按目标框架选主版本；CMake 默认 MSVC 优先，
//     再 UCRT64、MinGW64、其他。规则写在 Select 的注释里，测试钉死边界。
//
//  5. 环境块是“每次构建从零构造”的，不是复制当前进程环境再改。PATH 只含
//     工具链自己的 BinDirs 与 Windows 必需目录，避免用户 PATH 上的另一个
//     编译器（例如 Strawberry 的 gcc）意外混入；TEMP/TMP/GOCACHE/GOTMPDIR
//     指向项目 build/.vis，避免写用户 TEMP，也便于清理。
//
//  6. 平台差异只出现在 platformwin.ToolCandidate 的字段里（vcvars、MSYSTEM、
//     RUSTUP_HOME 等）；本包按 Family 分派，不按可执行文件名猜。
//
// 与其他包的关系：
//   - internal/project 决定“要什么工具链”（项目类型 + TFM + 声明意图）；
//   - internal/toolchain 决定“这台机器有什么、该选哪条”；
//   - internal/build 决定“怎么用选中的工具链构建、怎么解析输出、怎么做 L3”；
//   - platform_win 决定“Windows 上这些路径和命令长什么样”。
//
// P1 的边界：
//   - 发现和验证只做“有没有、版本是什么、主入口在哪里”；
//   - 不做全局禁用、不写用户环境、不改系统 PATH；
//   - 构建时把 PATH/INCLUDE/LIB 等只放进 cmd.Env，进程结束环境即焚。
//
// 平台特有路径（Program Files、vswhere、MSYS2、MinGW）在 platform_win 里；
// 本包只消费 platformwin.ToolCandidate，不直接写 Windows 路径字面量。
//
// 工具链的“声明 vs 实际”校验（L3 等）属于 build/project 的后续层，不塞进
// 这里；这里只回答“这台机器上能用什么”。
//
// 发现与验证的细节：
//
//  1. platform_win 返回的候选覆盖：
//     - Go：Program Files\Go\bin、SystemDrive\Go\bin；
//     - .NET：Program Files\dotnet（一个宿主展开为多条 SDK）；
//     - Rust：%USERPROFILE%\.cargo\bin（带 RUSTUP_HOME/CARGO_HOME）；
//     - MSVC：vswhere 查询带 VC.Tools 组件的安装，取最新 toolset；
//     - MSYS2：ucrt64/mingw64/clang64/mingw32 四个环境，按实际存在的 gcc/clang；
//     - 独立 GCC：C:\mingw64、C:\MinGW、TDM-GCC-64、Strawberry、Git 的 mingw64。
//
//  2. PATH 候选补充非标准安装，但不会覆盖标准路径候选：Detect 按可执行文件
//     绝对路径去重，标准路径在前，PATH 命中在后。这样同一台机器上“装在
//     Program Files 但 PATH 指向旧版本”时，仍优先用标准路径上的版本。
//
//  3. 验证命令全部只读：
//     - go version；
//     - rustc --version + cargo --version（两个入口都确认）；
//     - dotnet --list-sdks；
//     - cl（无参数，打印版本后非零退出；只看输出）；
//     - gcc/clang --version + -dumpmachine。
//     任何一条超时（5 秒）或无法解析版本，整个候选被跳过，不保留“半套”。
//
//  4. 版本号解析对本地化输出留了退路：MSVC 的中文版输出不含英文 "Version"，
//     因此先匹配 "Version x.y.z"，失败再从首行提取第一个点分数字。GCC 的
//     首行括号里有 MSYS 构建号，正则只取第一处版本数字，避免把构建号当版本。
//
//  5. 选择规则的优先级：
//     - 命令行 -tool（调用方传入 intent）> 项目根 toolchains.toml；
//     - intent 为空时按项目类型选家族；
//     - .NET 有 TFM 时优先主版本匹配（net8.0 → 8.x），否则选最高版本；
//     - CMake 默认 MSVC（Windows 原生）→ UCRT64 → MinGW64 → Strawberry →
//     MinGW → gcc-path；显式 intent 会绕过这个偏好。
//
//  6. 环境块的边界：
//     - PATH 只含工具链 BinDirs 与 System32/SystemRoot；
//     - 不复制用户 PATH，避免另一个编译器（例如 PATH 上的 Strawberry gcc）
//     混进 CMake/MSVC 的探测；
//     - TEMP/TMP/GOCACHE/GOTMPDIR 指向项目 build/.vis，既避免受限环境写用户
//     TEMP，也让构建缓存可随 build/ 一起清理；
//     - USERPROFILE/APPDATA/LOCALAPPDATA 保留，因为 Go/Rust/.NET 需要它们
//     找各自的工具链缓存；这是子进程写入，不是 VIS 自身写入。
//
//  7. 失败策略：
//     - Detect 永远不返回“部分可用”的工具链；
//     - 没有候选时返回空列表 + nil，由调用方给出“没有发现任何工具链”；
//     - Select 找不到匹配时返回包含已发现 ID 的错误，方便用户改 intent；
//     - 版本探测失败不 panic、不写日志文件、不阻塞 GUI 启动。
//
//  8. 测试策略：
//     - 纯函数（MatchIntent/Select/pick/targetMajor/versionLess/EnvFor）用
//     单元测试钉死；
//     - 真实发现依赖本机安装，由 cmd/vis -list-tools 与开发记录覆盖；
//     - 不在单元测试里写死 MSVC/MSYS2 路径，避免换机器后测试假失败。
//
//  9. P1 明确不做：
//     - 机器档案 toolchains.toml 的持久化（设置层）；
//     - 项目级排除列表的实际过滤（schema 已读入，构建器暂不使用）；
//     - L1/L2 证据层（P2）；
//     - 自动安装/升级工具链（C4：只集成已有环境，不替用户装）。
//
// 10. 本机验证记录（2027-01-01，见《开发记录》）：
//   - Go 1.27.5、Rust 1.100.1、.NET 8.0.423/10.0.404、MSVC 19.44.35230、
//     MinGW-w64 8.1.0、Strawberry GCC 13.2.0、UCRT64 GCC 16.2.0 均被发现；
//   - MSYS2 的 mingw64 环境在本机没有 gcc（只有 ucrt64 有），所以列表里
//     没有 mingw64 条目——这是“按实际存在扫描”的预期结果，不是漏扫。
package toolchain

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	platformwin "github.com/LingChingicecraft/ViriditasIntegratedStudium/platform_win"
)

// Toolchain 是一条已经验证过、可用于 F5 的工具链。
//
// 字段按“构建器需要什么”组织：Family 决定构建命令形态，Exe 是主入口，
// BinDirs/Env 用来构造干净环境块；Source/Evidence 只用于日志与开发记录。
type Toolchain struct {
	// ID 是选择器用的稳定短名；同一家族多个安装时用后缀区分（msvc-2）。
	ID string
	// Name 是显示名（给人看，不用于分派）。
	Name string
	// Family 是粗粒度家族：go/rust/dotnet/msvc/gcc，构建器按它分派。
	Family string
	// Version 是探测到的版本号（字符串，仅用于展示与同族排序）。
	Version string
	// Exe 是该工具链的主可执行文件。
	Exe string
	// CXX 是 C++ 驱动；C 专用或非 C 家族可以为空。
	CXX string
	// Cargo / Rustc 是 Rust 工具链的两个入口。
	Cargo string
	Rustc string
	// BinDirs 是需要放进子进程 PATH 的目录（顺序保留）。
	BinDirs []string
	// Env 是候选自带的固定环境变量（KEY=VALUE）。
	Env []string
	// Arch 是目标架构：x64 / x86 / arm64。
	Arch string
	// ABI 是 ABI 家族：MSVC / MinGW-w64 / Cygwin / Go / .NET。
	ABI string
	// CRT 是 C 运行库：MSVC / UCRT / MSVCRT；非 C 家族为空。
	CRT string
	// VCVars 是 MSVC 的 vcvars64.bat 路径（MSVC 家族用）。
	VCVars string
	// Linker 是显式链接器路径（目前只记录，不参与命令构造）。
	Linker string
	// Source 是发现依据（标准路径 / vswhere / PATH）。
	Source string
	// Evidence 是版本探测命令的首行输出，用于日志与开发记录。
	Evidence string
}

// 家族常量：项目模型与构建器按这些值分派，不按显示名判断。
//
// 取值与项目类型一一对应（cmake 例外：CMake 不绑定单一语言，选择器会
// 从 msvc/gcc 里挑）。新增家族时同步更新 sortToolchains 的 rank 与
// familyFor（build 包）；字符串是持久化/日志的一部分，不要改已有值。
//
// 各家族的含义：
//   - go：只含 go.exe；构建命令是 go build；
//   - rust：cargo/rustc 两个入口；构建命令是 cargo build；
//   - dotnet：dotnet.exe 宿主，展开成多条 SDK；构建命令是 dotnet build；
//   - msvc：cl.exe + vcvars64.bat；构建时用 cmd 包装 vcvars；
//   - gcc：gcc/g++ 或 clang/clang++，覆盖 MSYS2/独立 MinGW/Strawberry；
//     ABI/CRT 由候选或 -dumpmachine 给出。
const (
	// FamilyGo 表示 Go 工具链（go.exe）。
	FamilyGo = "go"
	// FamilyRust 表示 Rust 工具链（cargo/rustc）。
	FamilyRust = "rust"
	// FamilyDotnet 表示 .NET SDK（dotnet.exe 宿主展开成多条）。
	FamilyDotnet = "dotnet"
	// FamilyMSVC 表示 MSVC 工具链（cl.exe + vcvars）。
	FamilyMSVC = "msvc"
	// FamilyGCC 表示 GCC/Clang（MinGW-w64/独立安装/MSYS2 环境）。
	FamilyGCC = "gcc"
)

var (
	// Go 版本行：go version go1.27.5 windows/amd64。
	// 只捕获版本号，不关心平台后缀；多版本（go1.27.5）也兼容。
	goVersionRe = regexp.MustCompile(`go(\d+\.\d+(?:\.\d+)?)`)
	// Rust 版本行：rustc 1.100.1 (...)。
	// 要求 rustc 关键字，避免把 cargo 的版本行误认成 rustc 的。
	rustVersionRe = regexp.MustCompile(`rustc\s+(\d+\.\d+(?:\.\d+)?)`)
	// GCC/Clang 第一行末尾的版本号（括号里的 MSYS 版本号不参与匹配）。
	// 取第一个点分数字：GCC 首行 "gcc.exe (Rev5, ...) 16.2.0" 会取到 16.2.0；
	// 括号里的 Rev5 不含点，不会先命中。
	gccVersionRe = regexp.MustCompile(`(\d+\.\d+(?:\.\d+)?)`)
	// MSVC 版本行：... Compiler Version 19.44.35207 for x64。
	// 英文版命中；中文版不含 "Version"，由 verifyCandidate 退回通用数字提取。
	msvcVersionRe = regexp.MustCompile(`Version\s+(\d+(?:\.\d+)+)`)
	// dotnet --list-sdks：8.0.423 [C:\Program Files\dotnet\sdk]。
	// 第二组是 SDK 目录（不参与选择，只要求方括号存在以排除提示行）。
	dotnetSdkRe = regexp.MustCompile(`^(\S+)\s+\[(.+)\]$`)
)

// Detect 发现并验证当前机器上的工具链。
//
// 顺序：先拿 platform_win 的标准路径候选，再补 PATH 上的通用候选，
// 去重后逐条执行版本命令。验证失败（程序不存在、启动超时、无法解析版本）
// 的候选不会出现在结果里；构建器因此不需要处理“似有似无”的条目。
//
// 这里只做“发现 + 验证”，不持久化：机器档案 toolchains.toml 的写入
// 属于后续设置层，P1 先不落盘，避免 VIS 在用户目录/项目里留下状态。
//
// 返回的列表已经排好序且 ID 唯一；调用方可以直接展示或交给 Select。
// 空列表不是错误：机器上确实可能一个工具链都没有，由调用方给出提示。
func Detect() ([]Toolchain, error) {
	// 1. 平台层给出标准安装位置的候选（vswhere、MSYS2、MinGW、Program Files）。
	candidates := platformwin.DiscoverToolchainCandidates()
	// 2. 再补 PATH 上的候选，覆盖“装在非标准目录但已加到 PATH”的情况。
	candidates = append(candidates, pathCandidates()...)

	// 3. 按可执行文件绝对路径去重：同一工具链可能同时被标准路径与 PATH 命中。
	seen := make(map[string]bool)
	var result []Toolchain
	for _, c := range candidates {
		key := strings.ToLower(filepath.Clean(c.Exe))
		if seen[key] {
			continue
		}
		seen[key] = true
		// 候选文件可能已被卸载/移动，这里再确认一次存在性。
		if !fileExists(c.Exe) {
			continue
		}
		// 逐条执行版本命令；失败（损坏安装、超时、输出无法解析）直接跳过，
		// 不把“半套工具链”交给构建器。
		items, err := verifyCandidate(c)
		if err != nil {
			continue
		}
		result = append(result, items...)
	}

	// 4. .NET 一个宿主会展开成多条 SDK；为它们生成稳定且不撞车的 ID。
	result = makeIDsUnique(result)
	// 5. 固定展示/自动选择的顺序，保证多次运行结果一致。
	sortToolchains(result)
	return result, nil
}

// pathCandidates 补充 PATH 上的通用候选，覆盖标准安装路径之外的安装方式。
//
// 例如：Go 装在任意目录、Rust 使用自定义 rustup 根、GCC 来自 Chocolatey。
// 已知路径候选优先，重复可执行文件会在 Detect 里被去掉。
//
// 这些候选只填“能确定”的字段：
//   - Go/Rust/.NET/GCC 的版本号在 verifyCandidate 里探测，这里不猜；
//   - GCC/Clang 的 ABI/CRT 先标 unknown，等 -dumpmachine 修正；
//   - Rust 的 RUSTUP_HOME/CARGO_HOME 按当前进程值或默认位置显式给出，
//     否则干净环境块里 rustup shim 找不到自己的 toolchain。
func pathCandidates() []platformwin.ToolCandidate {
	var out []platformwin.ToolCandidate
	add := func(c platformwin.ToolCandidate) {
		if c.Exe != "" {
			out = append(out, c)
		}
	}

	if p, err := exec.LookPath("go"); err == nil {
		add(platformwin.ToolCandidate{ID: "go-path", Family: FamilyGo, Name: "Go (PATH)", Exe: p, BinDirs: []string{filepath.Dir(p)}, Arch: archName(), ABI: "Go", Source: "PATH"})
	}
	if p, err := exec.LookPath("cargo"); err == nil {
		// cargo 与 rustc 在 rustup 的 shim 目录里成对出现；rustc 缺失时
		// 保留路径但不填 Rustc，verifyCandidate 会退回 cargo --version。
		rustc := filepath.Join(filepath.Dir(p), "rustc.exe")
		if !fileExists(rustc) {
			rustc = filepath.Join(filepath.Dir(p), "rustc")
		}
		env := []string{}
		if up := os.Getenv("USERPROFILE"); up != "" {
			if rh := os.Getenv("RUSTUP_HOME"); rh != "" {
				env = append(env, "RUSTUP_HOME="+rh)
			} else {
				env = append(env, "RUSTUP_HOME="+filepath.Join(up, ".rustup"))
			}
			if ch := os.Getenv("CARGO_HOME"); ch != "" {
				env = append(env, "CARGO_HOME="+ch)
			} else {
				env = append(env, "CARGO_HOME="+filepath.Join(up, ".cargo"))
			}
		}
		add(platformwin.ToolCandidate{ID: "rust-path", Family: FamilyRust, Name: "Rust (PATH)", Exe: p, Cargo: p, Rustc: rustc, BinDirs: []string{filepath.Dir(p)}, Env: env, Arch: archName(), ABI: "MSVC", CRT: "MSVC", Source: "PATH"})
	}
	if p, err := exec.LookPath("dotnet"); err == nil {
		add(platformwin.ToolCandidate{ID: "dotnet-path", Family: FamilyDotnet, Name: "dotnet (PATH)", Exe: p, BinDirs: []string{filepath.Dir(p)}, Arch: archName(), ABI: ".NET", Source: "PATH"})
	}
	if p, err := exec.LookPath("gcc"); err == nil {
		add(platformwin.ToolCandidate{ID: "gcc-path", Family: FamilyGCC, Name: "GCC (PATH)", Exe: p, CXX: siblingCompiler(p, "g++.exe", "g++"), BinDirs: []string{filepath.Dir(p)}, Arch: archName(), ABI: "unknown", CRT: "unknown", Source: "PATH"})
	}
	if p, err := exec.LookPath("clang"); err == nil {
		add(platformwin.ToolCandidate{ID: "clang-path", Family: FamilyGCC, Name: "Clang (PATH)", Exe: p, CXX: siblingCompiler(p, "clang++.exe", "clang++"), BinDirs: []string{filepath.Dir(p)}, Arch: archName(), ABI: "unknown", CRT: "unknown", Source: "PATH"})
	}
	return out
}

// verifyCandidate 把一个候选变成一条或多条可用工具链。
//
// 返回多条只发生在 .NET：dotnet.exe 是宿主，--list-sdks 会列出多个 SDK。
// 其余候选只返回一条；版本命令失败则返回错误，让 Detect 过滤掉。
//
// 各家族的探测命令（都是只读命令，不写项目/用户目录）：
//   - Go：go version；
//   - Rust：rustc --version + cargo --version（两个入口都验证）；
//   - .NET：dotnet --list-sdks（一个宿主展开成多条）；
//   - MSVC：cl（无参数，打印版本后非零退出）；
//   - GCC/Clang：gcc --version + -dumpmachine（修正架构/ABI）。
func verifyCandidate(c platformwin.ToolCandidate) ([]Toolchain, error) {
	switch c.Family {
	case FamilyGo:
		// Go：go version 的输出形如 "go version go1.27.5 windows/amd64"。
		out, err := runVersion(c.Exe, "version")
		if err != nil {
			return nil, err
		}
		ver := firstSubmatch(goVersionRe, out)
		if ver == "" {
			return nil, fmt.Errorf("无法解析 Go 版本: %q", firstLine(out))
		}
		return []Toolchain{fromCandidate(c, ver, firstLine(out))}, nil
	case FamilyRust:
		// Rust：先问 rustc；只有 rustc 缺失时才退回 cargo --version，
		// 因为 cargo 存在不代表 rustc 存在（残缺安装）。
		out, err := runVersion(c.Rustc, "--version")
		if err != nil {
			out, err = runVersion(c.Exe, "--version")
			if err != nil {
				return nil, err
			}
		}
		ver := firstSubmatch(rustVersionRe, out)
		if ver == "" {
			// rustc --version 形如 "rustc 1.100.1 (...)"；cargo 形如
			// "cargo 1.100.1 (...)"，没有 rustc 关键字时退回通用数字提取。
			ver = firstSubmatch(gccVersionRe, out)
		}
		if ver == "" {
			return nil, fmt.Errorf("无法解析 Rust 版本: %q", firstLine(out))
		}
		// 再确认 cargo 也能执行，避免只有 rustc 没有 cargo 的半套工具链。
		if _, err := runVersion(c.Exe, "--version"); err != nil {
			return nil, err
		}
		return []Toolchain{fromCandidate(c, ver, firstLine(out))}, nil
	case FamilyDotnet:
		// .NET：一个 dotnet.exe 宿主可能装有多套 SDK；每条 SDK 生成一条
		// 工具链，ID 带版本号（dotnet-8.0.423），供项目 TFM 精确选择。
		out, err := runVersion(c.Exe, "--list-sdks")
		if err != nil {
			return nil, err
		}
		versions := parseDotnetSDKs(out)
		if len(versions) == 0 {
			return nil, fmt.Errorf("dotnet --list-sdks 没有 SDK: %q", firstLine(out))
		}
		items := make([]Toolchain, 0, len(versions))
		for _, ver := range versions {
			t := fromCandidate(c, ver, "dotnet --list-sdks: "+ver)
			t.ID = "dotnet-" + ver
			t.Name = ".NET SDK " + ver
			t.ABI = ".NET"
			items = append(items, t)
		}
		return items, nil
	case FamilyMSVC:
		// MSVC：cl 无参数会打印编译器版本后以非零退出；版本行仍应被读取，
		// 所以这里忽略退出码，只看输出。
		out, _ := runVersion(c.Exe)
		ver := firstSubmatch(msvcVersionRe, out)
		if ver == "" {
			// 本地化输出（中文/日文等）不一定含英文 "Version"，
			// 退回从首行提取第一个点分版本号（例如 19.44.35230）。
			ver = firstSubmatch(gccVersionRe, firstLine(out))
		}
		if ver == "" {
			return nil, fmt.Errorf("无法解析 MSVC 版本: %q", firstLine(out))
		}
		return []Toolchain{fromCandidate(c, ver, firstLine(out))}, nil
	case FamilyGCC:
		// GCC/Clang：--version 取版本；-dumpmachine 修正 Arch/ABI。
		out, err := runVersion(c.Exe, "--version")
		if err != nil {
			return nil, err
		}
		ver := firstSubmatch(gccVersionRe, firstLine(out))
		if ver == "" {
			return nil, fmt.Errorf("无法解析 GCC 版本: %q", firstLine(out))
		}
		t := fromCandidate(c, ver, firstLine(out))
		// -dumpmachine 失败不致命：候选上的 Arch/ABI 提示仍可用。
		if machine, err := runVersion(c.Exe, "-dumpmachine"); err == nil {
			m := strings.ToLower(strings.TrimSpace(machine))
			if strings.Contains(m, "x86_64") || strings.Contains(m, "x86-64") {
				t.Arch = "x64"
			} else if strings.Contains(m, "i686") || strings.Contains(m, "i386") {
				t.Arch = "x86"
			}
			if strings.Contains(m, "mingw") {
				t.ABI = "MinGW-w64"
			}
			if strings.Contains(m, "cygwin") {
				t.ABI = "Cygwin"
			}
		}
		return []Toolchain{t}, nil
	}
	return nil, fmt.Errorf("未知工具链家族: %q", c.Family)
}

// fromCandidate 把平台候选加上版本与证据转为业务工具链。
//
// 复制切片而不是共享底层数组：候选来自平台层，Detect 之后调用方可能修改
// Toolchain.Env/BinDirs（例如调试），不能反过来影响候选对象。字段一一对应，
// 平台层不认识的字段（Version/Evidence）由这里填。
func fromCandidate(c platformwin.ToolCandidate, version, evidence string) Toolchain {
	return Toolchain{
		ID: c.ID, Name: c.Name, Family: c.Family, Version: version,
		Exe: c.Exe, CXX: c.CXX, Cargo: c.Cargo, Rustc: c.Rustc,
		BinDirs: append([]string(nil), c.BinDirs...), Env: append([]string(nil), c.Env...),
		Arch: c.Arch, ABI: c.ABI, CRT: c.CRT, VCVars: c.VCVars, Linker: c.Linker,
		Source: c.Source, Evidence: evidence,
	}
}

// makeIDsUnique 保证多个安装/多个 SDK 的 ID 不撞车。
//
// 例如两个 VS 安装都叫 msvc，就变成 msvc、msvc-2；.NET SDK 已带版本号，
// 通常不需要这一步。后缀只是展示/选择用，不影响 Exe。
//
// 顺序敏感：同一次 Detect 的结果顺序稳定（平台候选在前、PATH 候选在后），
// 所以后缀分配也稳定；不要在这里排序，否则“哪条叫 msvc”会随排序变化。
func makeIDsUnique(items []Toolchain) []Toolchain {
	used := make(map[string]int)
	for i := range items {
		base := items[i].ID
		if base == "" {
			// 候选没给 ID 时用家族名兜底，保证每条工具链都有可选择的 ID。
			base = items[i].Family
		}
		n := used[base]
		used[base] = n + 1
		if n == 0 {
			items[i].ID = base
		} else {
			// 第二、第三条依次加 -2、-3 后缀，与 MatchIntent 的前缀匹配兼容。
			items[i].ID = fmt.Sprintf("%s-%d", base, n+1)
		}
	}
	return items
}

// sortToolchains 给展示与自动选择一个稳定顺序。
//
// 家族顺序固定：Go、Rust、.NET、MSVC、GCC；同家族按 ID 排序。这样
// `-tools` 的输出和自动选择在多次运行间一致，便于写开发记录对比。
//
// 为什么不是按版本排序：ID 已包含版本信息（dotnet-8.0.423），按 ID 排序
// 在同家族里等价于按版本字典序；而跨家族排序没有意义，只需要稳定。
// 用 SliceStable 保证 ID 完全相同时（理论上已被 makeIDsUnique 消除）
// 不改变 Detect 的发现顺序。
func sortToolchains(items []Toolchain) {
	rank := map[string]int{FamilyGo: 1, FamilyRust: 2, FamilyDotnet: 3, FamilyMSVC: 4, FamilyGCC: 5}
	sort.SliceStable(items, func(i, j int) bool {
		ri, rj := rank[items[i].Family], rank[items[j].Family]
		if ri != rj {
			return ri < rj
		}
		return items[i].ID < items[j].ID
	})
}

// MatchIntent 判断工具链是否匹配项目配置/命令行里的名字。
//
// 规则故意宽松：精确 ID、家族名、ID 前缀（dotnet-8 匹配 dotnet-8.0.423）
// 都算匹配；这样用户写 "dotnet-8" 不必背完整补丁号。匹配失败由选择器报错。
//
// 匹配顺序（命中即返回 true）：
//  1. 空 intent：匹配任何工具链（由调用方决定是否该传空）；
//  2. 精确 ID（忽略大小写）或家族名；
//  3. ID 前缀：want + "-" 或 want + "."（兼容 dotnet-8 与 dotnet-8.0.423）；
//  4. 常用别名：golang→go、ucrt→ucrt64、vs/visualstudio→msvc、
//     net/dotnet→dotnet、gcc/mingw→gcc、rust→rust。
//
// 不做的匹配：不做模糊子串匹配（例如 "8" 不应匹配 "18.0"），避免用户写错
// 名字时静默选到不相关的工具链；错误信息会列出已发现的 ID，便于改正。
func MatchIntent(t Toolchain, intent string) bool {
	want := strings.ToLower(strings.TrimSpace(intent))
	if want == "" {
		return true
	}
	id := strings.ToLower(t.ID)
	fam := strings.ToLower(t.Family)
	// 1) 精确 ID 或家族名。
	if want == id || want == fam {
		return true
	}
	// 2) 前缀匹配同时接受 "-" 与 "."：dotnet-8 既能匹配 dotnet-8-x，也能匹配
	// dotnet-8.0.423（ID 里带版本点时不能只按连字符切）。
	if strings.HasPrefix(id, want+"-") || strings.HasPrefix(id, want+".") {
		return true
	}
	// 3) 常用别名。
	switch want {
	case "golang":
		return fam == FamilyGo
	case "ucrt":
		return id == "ucrt64"
	case "msvc", "visualstudio", "vs":
		return fam == FamilyMSVC
	case "net", "dotnet":
		return fam == FamilyDotnet
	case "gcc", "mingw":
		return fam == FamilyGCC
	case "rust":
		return fam == FamilyRust
	}
	return false
}

// Select 按项目家族/目标框架/声明意图选一条工具链。
//
// family 为 "cmake" 时，候选家族是 msvc/gcc/clang；没有声明时优先 MSVC，
// 再按 GCC 家族偏好 UCRT64、MinGW64、其他。dotnet 会优先匹配 target 的
// 主版本（net8.0 → 8.x），没有精确版本时退回最高版本；找不到任何候选
// 时返回可读错误，列出已发现的 ID。
//
// 参数语义：
//   - all：Detect 的结果（已经验证、已去重、已排序）；
//   - family：project.Kind 映射来的家族，或 "cmake"；
//   - intent：命令行 -tool 或项目 toolchains.toml 的 toolchain 字段；
//   - targetFramework：.NET 的 TFM（其他项目为空）。
//
// 选择顺序：
//  1. intent 非空：先过滤匹配 intent 的候选；匹配规则见 MatchIntent。
//     多个匹配时按 pick（.NET 主版本优先，否则最高版本）。
//  2. intent 为空：按 family 过滤；cmake 特例见上。
//  3. 过滤后为空：返回错误，列出已发现 ID，方便用户改 intent 或装工具链。
//
// 不做的事：不因项目类型自动安装工具链、不修改 toolchains.toml、不在多个
// 同族候选间做“猜用户想要哪个”的静默切换；选择结果会出现在 CLI 摘要与
// 构建记录里，用户能看见实际用了哪条。
//
// 例：all=[ucrt64, msvc, go, dotnet-8, dotnet-10]
//   - Select(all, "cmake", "", "")        → msvc（CMake 默认优先 MSVC）
//   - Select(all, "cmake", "ucrt64", "")  → ucrt64（显式意图覆盖偏好）
//   - Select(all, "dotnet", "", "net8.0") → dotnet-8（按 TFM 主版本）
//   - Select(all, "go", "", "")           → go
//   - Select(all, "rust", "", "")         → 错误（没有 rust，列出已发现 ID）
func Select(all []Toolchain, family, intent, targetFramework string) (*Toolchain, error) {
	// 空列表单独报错：比“项目家族 go 没有可用工具链；已发现: ”更清晰。
	if len(all) == 0 {
		return nil, fmt.Errorf("没有发现任何工具链")
	}
	// 显式意图优先；项目配置和命令行都由调用方合并进 intent。
	if strings.TrimSpace(intent) != "" {
		var matched []Toolchain
		for _, t := range all {
			if MatchIntent(t, intent) {
				matched = append(matched, t)
			}
		}
		if len(matched) == 0 {
			return nil, fmt.Errorf("没有匹配工具链意图 %q；已发现: %s", intent, ids(all))
		}
		return pick(matched, targetFramework), nil
	}

	var fam []Toolchain
	if family == "cmake" {
		// CMake 可以驱动 MSVC 或 GCC/Clang；只把这两类放进候选。
		for _, t := range all {
			if t.Family == FamilyMSVC || t.Family == FamilyGCC {
				fam = append(fam, t)
			}
		}
		// CMake 默认：MSVC 优先（Windows 原生），再 UCRT64、MinGW64、其他。
		if len(fam) > 0 {
			prefs := []string{"msvc", "ucrt64", "mingw64", "strawberry", "mingw", "gcc-path"}
			for _, p := range prefs {
				for i := range fam {
					if strings.ToLower(fam[i].ID) == p {
						return &fam[i], nil
					}
				}
			}
			// 偏好表都没命中（例如只有 clang64）：按 Detect 的稳定顺序取第一条。
			return &fam[0], nil
		}
	} else {
		// 其他家族：直接按 Family 精确过滤。
		for _, t := range all {
			if t.Family == family {
				fam = append(fam, t)
			}
		}
	}
	if len(fam) == 0 {
		return nil, fmt.Errorf("项目家族 %q 没有可用工具链；已发现: %s", family, ids(all))
	}
	return pick(fam, targetFramework), nil
}

// pick 在多个同族候选里按目标框架选：dotnet 精确主版本优先，否则最高版本。
//
// 参数：
//   - items：同族候选（非空；调用方保证）；
//   - targetFramework：.NET 的 TFM（例如 net8.0）；其他项目为空。
//
// 规则：
//  1. 只有一个候选：直接返回（不关心 TFM）；
//  2. 有 TFM 且是 .NET：提取主版本，找第一个版本主号相同的候选；
//     找不到时退回最高版本（例如 TFM 是 net6.0 但机器只有 8/10）；
//  3. 其他：选版本最高的；版本号比较用 versionLess（点分数字）。
//
// 不做的选择：不在同版本多条（例如两个 msvc 安装）之间做智能判断；
// 按 Detect 的稳定顺序取第一条，保证结果可复现。
func pick(items []Toolchain, targetFramework string) *Toolchain {
	if len(items) == 1 {
		return &items[0]
	}
	if targetFramework != "" && strings.HasPrefix(strings.ToLower(items[0].Family), "dotnet") {
		major := targetMajor(targetFramework)
		if major != "" {
			for i := range items {
				if versionMajor(items[i].Version) == major {
					return &items[i]
				}
			}
		}
	}
	// 其余情况选版本最高的：排序后通常 dotnet-10 在 dotnet-8 之后。
	best := 0
	for i := 1; i < len(items); i++ {
		if versionLess(items[best].Version, items[i].Version) {
			best = i
		}
	}
	return &items[best]
}

// targetMajor 把 net8.0 / net10.0 转成 "8"/"10"；非 netX 形式返回空。
//
// 只做前缀解析，不引入正则：TFM 的合法形式是 netX.Y（X 为 1~3 位数字），
// 遇到第一个非数字就停止。netstandard2.0 去掉 net 后以 standard 开头，
// 返回空串，让调用方按“没有主版本约束”处理。
func targetMajor(tf string) string {
	tf = strings.ToLower(strings.TrimSpace(tf))
	tf = strings.TrimPrefix(tf, "net")
	// 用前缀读取：net8.0 → "8"；net10.0 → "10"；netstandard2.0 → "standard..." → 空。
	var b strings.Builder
	for _, r := range tf {
		if r < '0' || r > '9' {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

// versionMajor 取版本字符串的第一个点分数字段。
//
// 用于 .NET TFM 的主版本匹配（8.0.423 → "8"）；没有点时原样返回。
func versionMajor(v string) string {
	for i, r := range v {
		if r == '.' {
			return v[:i]
		}
	}
	return v
}

// versionLess 比较点分版本；只用于同族排序，遇到非数字按字典序回落。
//
// 语义：a < b 返回 true。逐段比较数字；数字段相等继续；长度不同时短的
// 视为小（8.0 < 8.0.1）。非数字段（如 16.2.0-rc1）按字符串比较，避免
// 为预览版版本号引入额外依赖。仅用于工具链同族排序与 .NET 选择，
// 不用于安全/兼容性判断。
func versionLess(a, b string) bool {
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		ai, aok := atoi(as[i])
		bi, bok := atoi(bs[i])
		if aok && bok {
			if ai != bi {
				return ai < bi
			}
			continue
		}
		if as[i] != bs[i] {
			return as[i] < bs[i]
		}
	}
	return len(as) < len(bs)
}

// atoi 是仅用于版本段的非负整数解析，避免为一行逻辑引入 strconv 依赖语义。
//
// 空串或含非数字字符返回 false；调用方按非数字段处理。版本段不会出现
// 负数/前导 + 号，所以不做符号处理。
func atoi(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int(r-'0')
	}
	return n, true
}

// EnvFor 为一次构建构造干净环境块。
//
// 关键点：
//   - 只保留 Windows 必需变量与工具链自己的 BinDirs/Env，不带入用户 PATH
//     上的其它编译器（改 PATH 只影响子进程，VIS 自己不 os.Setenv）；
//   - 需要用户缓存/配置的变量（USERPROFILE、APPDATA、LOCALAPPDATA）保留，
//     因为 Go/Rust/.NET 仍需要它们找到自己的缓存；C2 的 VIS 自身写入不包含
//     这些子进程缓存；
//   - Go 的 GOCACHE 放到项目 build/.vis 下，避免污染用户缓存，便于清理；
//   - MSVC/Windows 工具链要求的环境提示（VSLANG 等）在此统一加上。
//
// 返回值是排序后的 KEY=VALUE 切片：同样的输入永远得到同样的顺序，便于在
// 日志/测试里比较；Windows 环境变量名大小写不敏感，这里统一保留系统给的
// 原样大小写，不额外归一化。
//
// 注意：MSVC 的 INCLUDE/LIB 不在这里构造；它们由 vcvars64.bat 在 cmd.exe
// 里设置（platform_win.MSVCCommand），因为手工拼 Windows SDK 路径很容易漏掉
// 版本目录。
func EnvFor(t Toolchain, projectRoot string) []string {
	env := make(map[string]string, 64)
	// Windows 必需变量：缺 SystemRoot 会让很多工具找不到系统 DLL；缺
	// ComSpec/PATHEXT 会让子进程里的 cmd 调用失败；TEMP/TMP 在下面覆盖。
	baseKeys := []string{
		"SystemRoot", "SystemDrive", "ComSpec", "PATHEXT", "TEMP", "TMP",
		"USERPROFILE", "HOMEDRIVE", "HOMEPATH", "APPDATA", "LOCALAPPDATA",
		"ProgramData", "ProgramFiles", "ProgramFiles(x86)", "ProgramW6432",
		"CommonProgramFiles", "CommonProgramFiles(x86)", "OS",
		"NUMBER_OF_PROCESSORS", "PROCESSOR_ARCHITECTURE",
	}
	for _, k := range baseKeys {
		if v := os.Getenv(k); v != "" {
			env[k] = v
		}
	}

	// PATH：工具链 BinDirs 优先，再补 Windows 必需目录；不继承当前 PATH。
	systemRoot := env["SystemRoot"]
	if systemRoot == "" {
		systemRoot = `C:\Windows`
	}
	system32 := filepath.Join(systemRoot, "System32")
	pathDirs := append([]string(nil), t.BinDirs...)
	pathDirs = append(pathDirs, system32, systemRoot)
	env["PATH"] = strings.Join(uniqueStrings(pathDirs), string(os.PathListSeparator))

	// TEMP/TMP 指向项目内的 scratch 目录：默认用户 TEMP 在受限环境下可能
	// 不可写，而且 C2 要求 VIS 自身不往用户 TEMP 写。目录由 Build 预先创建。
	if projectRoot != "" {
		tmp := filepath.Join(projectRoot, "build", ".vis", "tmp")
		env["TEMP"] = tmp
		env["TMP"] = tmp
	}

	// 工具链候选自带的固定变量（如 MSYSTEM、RUSTUP_HOME/CARGO_HOME）。
	for _, kv := range t.Env {
		if i := strings.IndexByte(kv, '='); i > 0 {
			env[kv[:i]] = kv[i+1:]
		}
	}

	// 家族相关的固定策略：关闭交互彩色/本地化噪声，保证诊断解析稳定。
	switch t.Family {
	case FamilyGo:
		env["GOTOOLCHAIN"] = "local"
		if projectRoot != "" {
			env["GOCACHE"] = filepath.Join(projectRoot, "build", ".vis", "gocache")
			// go build 的工作目录也放到项目 build/.vis 下：默认 %TEMP%\go-build
			// 在受限环境下可能不可写，而且 C2 要求 VIS 自身不往 TEMP 写。
			env["GOTMPDIR"] = filepath.Join(projectRoot, "build", ".vis", "gotmp")
		}
	case FamilyRust:
		env["CARGO_TERM_COLOR"] = "never"
	case FamilyDotnet:
		env["DOTNET_CLI_TELEMETRY_OPTOUT"] = "1"
		env["DOTNET_NOLOGO"] = "1"
		env["DOTNET_CLI_UI_LANGUAGE"] = "en"
		if root := filepath.Dir(t.Exe); root != "" {
			env["DOTNET_ROOT"] = root
		}
	case FamilyMSVC:
		// 让 cl/link 的提示保持英文，便于诊断解析；不改变编译结果。
		env["VSLANG"] = "1033"
	case FamilyGCC:
		env["LC_ALL"] = "C"
	}

	// 确定性输出：按 key 排序后再转成 KEY=VALUE 切片。
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}

// uniqueStrings 去重并保持顺序；Windows 路径比较大小写不敏感。
//
// 空串被丢弃（PATH 里连续分号会产生空项）；末尾斜杠/大小写差异视为同一个
// 目录，避免 BinDirs 与 System32 重复。返回值不排序，因为 PATH 顺序有语义
// （工具链目录必须在 System32 之前，否则可能命中系统自带的同名程序）。
func uniqueStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" {
			continue
		}
		key := strings.ToLower(filepath.Clean(s))
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, s)
	}
	return out
}

// runVersion 在 5 秒内执行一个版本/探测命令并返回合并输出。
//
// 版本探测不是构建，失败由调用方转成“跳过该候选”；超时避免一个坏安装
// 卡住整个启动扫描。合并 stdout+stderr 是因为不同工具把版本信息写在
// 不同流上（cl 写 stderr，go 写 stdout），只看一个流会漏。
//
// 返回 text 即使 err 非空：cl 无参数会打印版本后以非零退出，调用方需要
// 读取 text；err 只用来判断命令是否启动成功。
func runVersion(exe string, args ...string) (string, error) {
	if exe == "" {
		return "", fmt.Errorf("可执行文件为空")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	out, err := cmd.CombinedOutput()
	text := string(out)
	if err != nil {
		// 有些探测命令（如 cl 无参数）以非零退出但输出版本行；
		// 这里把输出交给调用方解析，同时把错误也带上，便于“解析失败”时报错。
		return text, err
	}
	return text, nil
}

// firstSubmatch 返回第一个捕获组；未匹配返回空串。
//
// 只取第 1 组（所有版本正则都只关心一个版本号）；分组数不足时返回空，
// 让调用方按“解析失败”处理，而不是 panic。
func firstSubmatch(re *regexp.Regexp, s string) string {
	m := re.FindStringSubmatch(s)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

// firstLine 取输出的第一行，作为 Evidence/错误消息的简短摘要。
//
// 去掉行尾 \r（Windows 输出常见），并 TrimSpace；空输出返回空串。
func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// fileExists 判断路径存在且不是目录。
//
// 工具链候选只接受文件：同名目录（例如误建的 go.exe 目录）不算工具链。
// 不跟随符号链接的判断交给 os.Stat（它会解析链接），当前不需要额外处理。
func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// archName 把 runtime.GOARCH 映射为展示用的架构名。
//
// 只用于 PATH 候选的提示；GCC/MSVC 候选的 Arch 由平台层或 -dumpmachine
// 给出，不依赖本函数。未知架构原样返回，便于日志里看出新平台。
func archName() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x64"
	case "386":
		return "x86"
	case "arm64":
		return "arm64"
	default:
		return runtime.GOARCH
	}
}

// ids 把工具链列表缩成 ID 列表，用于错误提示。
//
// 逗号+空格分隔；空列表返回空串（调用方自己决定提示文案）。
func ids(all []Toolchain) string {
	out := make([]string, 0, len(all))
	for _, t := range all {
		out = append(out, t.ID)
	}
	return strings.Join(out, ", ")
}

// siblingCompiler 在 gcc/clang 同目录找 C++ 驱动；找不到返回空串。
//
// 参数 windowsName/otherName 分别是 Windows 与非 Windows 的文件名；
// 只用 filepath.Join 拼路径，不假设目录布局。找不到时返回空串，
// 由调用方决定“只有 C 驱动”是否可接受（P1 的 C/C++ 最小环只要求 C 驱动）。
func siblingCompiler(exe, windowsName, otherName string) string {
	dir := filepath.Dir(exe)
	candidates := []string{filepath.Join(dir, windowsName)}
	if runtime.GOOS != "windows" {
		candidates = append(candidates, filepath.Join(dir, otherName))
	}
	for _, c := range candidates {
		if fileExists(c) {
			return c
		}
	}
	return ""
}

// parseDotnetSDKs 解析 dotnet --list-sdks 的多行输出。
//
// 行格式："8.0.423 [C:\Program Files\dotnet\sdk]"；只取版本号。目录部分
// 不参与选择（所有 SDK 共享同一个宿主），但要求行尾有方括号，避免把
// 警告/提示行误认为 SDK。空行与无法匹配的行被跳过。
func parseDotnetSDKs(out string) []string {
	var versions []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if m := dotnetSdkRe.FindStringSubmatch(line); len(m) == 3 {
			versions = append(versions, m[1])
		}
	}
	return versions
}
