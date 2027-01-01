//go:build windows

// 这个文件是 Windows 上的工具链候选发现：只列出标准安装位置和 vswhere
// 能找到的可执行文件，不做版本解析、不做可用性判决。
//
// 为什么发现逻辑放在 platform_win：C5 要求 Windows 特有知识封死在本包。
// 这里出现的盘符路径、vswhere、MSYS2 环境名、Program Files 布局都是
// Windows 知识；主代码只消费返回的 ToolCandidate，不需要知道它们从哪来。
//
// 发现的安装布局（按本机实测）：
//
//	Go：      Program Files\Go\bin\go.exe（官方安装器）
//	          SystemDrive\Go\bin\go.exe（解压安装）
//	.NET：    Program Files\dotnet\dotnet.exe（宿主；SDK 在 --list-sdks）
//	Rust：    %USERPROFILE%\.cargo\bin\cargo.exe + rustc.exe（rustup shim）
//	MSVC：    vswhere 查询带 VC.Tools 组件的安装；
//	          VC\Tools\MSVC\<toolset>\bin\Hostx64\x64\cl.exe；
//	          取最新 toolset；VCVars 指向 VC\Auxiliary\Build\vcvars64.bat
//	MSYS2：   <MSYS2_ROOT|C:\msys64>\{ucrt64,mingw64,clang64,mingw32}\bin\
//	          gcc.exe 或 clang.exe
//	独立 GCC：C:\mingw64、C:\MinGW、C:\TDM-GCC-64、C:\Strawberry\c、
//	          Program Files\Git\mingw64
//
// 不在本文件做的：
//   - 不执行版本命令（由 internal/toolchain 验证）；
//   - 不按 PATH 搜索（由 internal/toolchain 的 pathCandidates 补充）；
//   - 不判断 ABI/CRT（候选只给提示，GCC 由 -dumpmachine 修正）；
//   - 不写注册表/不读注册表（vswhere 是官方查询器，内部自处理安装登记）。
//
// 去重规则：
//   - 同一个可执行文件（绝对路径、大小写不敏感）只保留第一条；
//   - 标准路径候选先加入，PATH 候选后加入；这样标准路径优先。
//
// 错误处理：
//   - 找不到 vswhere：退回标准 BuildTools 2022 目录；
//   - 找不到候选：返回空列表，不报错（由上层提示“没有发现任何工具链”）；
//   - 目录不可读：跳过该路径。
//
// 本机实测候选（2027-01-01）：
//
//	go        C:\Program Files\Go\bin\go.exe
//	rust      C:\Users\vqwjq\.cargo\bin\cargo.exe
//	dotnet    C:\Program Files\dotnet\dotnet.exe
//	msvc      C:\Program Files (x86)\Microsoft Visual Studio\2022\BuildTools\
//	          VC\Tools\MSVC\14.44.35207\bin\Hostx64\x64\cl.exe
//	mingw64   C:\mingw64\bin\gcc.exe
//	strawberry C:\Strawberry\c\bin\gcc.exe
//	ucrt64    C:\msys64\ucrt64\bin\gcc.exe
//
// 注意：MSYS2 的 mingw64 环境在本机没有 gcc，所以不出现在列表里；
// 这是“按实际存在扫描”的结果，不是漏扫。
//
// vswhere 参数：
//
//	-all -products * 覆盖所有产品/安装；
//	-requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 过滤掉没有
//	C++ 工具集的安装；-format json 便于解析。
//
// MSVC toolset 选择：
//   - 取 VC\Tools\MSVC 下字典序最大的目录；
//   - 只取 Hostx64\x64（64 位宿主编译 64 位目标）；
//   - 每个安装只取一条（P1 不需要多 toolset 并存管理）。
//
// MSYS2 环境：
//   - 只扫描实际存在的子目录；有 gcc 用 gcc，否则有 clang 用 clang；
//   - MSYSTEM 环境变量按环境名给出（UCRT64/MINGW64/CLANG64/MINGW32）；
//   - CRT 提示：ucrt64/clang64 用 UCRT，mingw64/mingw32 用 MSVCRT。
//
// 独立 GCC：
//   - C:\mingw64（本机 MinGW-w64 8.1.0）、C:\MinGW、TDM-GCC-64、Strawberry、
//     Git 的 mingw64；CRT 按目录名给出提示（Strawberry 为 UCRT）。
//
// 平台隔离：
//   - 本文件只在 windows build tag 下编译；
//   - 非 Windows 桩在 toolcandidates_other.go，返回空列表；
//   - 路径拼接全部用 filepath.Join，不手写反斜杠。
//
// 为什么不用注册表：注册表读取需要额外 Win32 API（且可能触发 C2 审计）；
// vswhere 是官方查询器，Program Files 布局足够覆盖本机；注册表作为
// 后续补充（如果遇到非标准安装）。
//
// 与其他平台层的分工：
//   - toolcandidates*.go：只发现“标准位置上有哪些可执行文件”；
//   - msvc.go：把 vcvars 与真实命令包装成 cmd.exe 调用（构建时用）；
//   - messagehook_*.go：SDL 消息钩子（动态拖拽用，与工具链无关）；
//   - internal/toolchain：执行版本命令、解析版本、选择；
//   - internal/build：构造命令、执行、解析诊断、L3。
//
// 版本探测不在本包：因为版本命令可能输出本地化文本/非零退出，解析规则
// 属于业务层；平台层只负责“找到文件”。
//
// 返回顺序：
//   - 按发现顺序追加（Go → .NET → Rust → MSVC → MSYS2 → 独立 GCC）；
//   - 最终展示顺序由 internal/toolchain.sortToolchains 决定；
//   - 这里不排序，避免“哪条叫 msvc”随排序变化。
//
// 路径去重：
//   - 用绝对路径的小写形式做 key；
//   - filepath.Abs 可能失败（极少见），失败时保留原路径；
//   - BinDirs 也做 Abs（失败保留原值）。
//
// 字段填充：
//   - Exe 必须存在且是文件，否则整条候选丢弃；
//   - Name 缺省用 ID；
//   - Source 缺省用 "standard path"；
//   - Arch/ABI/CRT 是提示，版本探测后可能被修正。
//
// 测试：
//   - 本机实测由 `vis -list-tools` 覆盖；
//   - 单元测试不写死 MSVC/MSYS2 路径，避免换机器假失败；
//   - 非 Windows 桩的测试在 toolcandidates_other.go 侧不需要（空列表）。
//
// 不做的发现：
//   - 不扫描任意磁盘目录（慢且可能误扫）；
//   - 不读 PATH（由 internal/toolchain 补充）；
//   - 不查注册表/环境变量中的自定义安装路径（除 MSYS2_ROOT）；
//   - 不发现 WSL 内的工具链（WSL 第一版不做）。
//
// 平台隔离检查：
//   - 本文件有 //go:build windows；
//   - 非 Windows 编译时不会包含这里的代码；
//   - internal/toolchain 只通过 platformwin.DiscoverToolchainCandidates 调用，
//     不直接引用 Windows 路径。
//
// 变更注意：
//   - 新增安装布局时，同步更新本注释的“发现的安装布局”；
//   - 新增候选字段时，同步更新 toolcandidates.go 的 ToolCandidate；
//   - 不要在 internal/toolchain 里写 Windows 路径字面量（C5）。
//
// 实现细节补充：
//   - 所有候选都经过 add 闭包：补绝对路径、去重、过滤不存在；
//   - 同一可执行文件（大小写不敏感）只保留第一条；
//   - BinDirs 也做绝对化，避免相对路径在子进程里失效；
//   - Name/Source 为空时给默认值，保证展示/日志可读。
//
// MSYS2 环境扫描：
//   - 对 ucrt64/mingw64/clang64/mingw32 依次调用 addMSYS2Env；
//   - 每个环境先找 gcc.exe，没有则找 clang.exe；
//   - MSYSTEM 按环境名设置（UCRT64/MINGW64/CLANG64/MINGW32）；
//   - CRT 提示：UCRT 环境为 UCRT，MinGW 环境为 MSVCRT。
//
// 独立 GCC 扫描：
//   - C:\mingw64（本机 8.1.0）、C:\MinGW、C:\TDM-GCC-64、C:\Strawberry\c、
//     Program Files\Git\mingw64；
//   - 每个目录找 bin\gcc.exe；CXX 指向 g++.exe（不检查存在性）；
//   - CRT 提示按目录名给出（Strawberry 为 UCRT，其余为 MSVCRT）。
//
// vswhere 失败时的回退：
//   - 找不到 vswhere.exe：查 Program Files (x86)\Microsoft Visual Studio\
//     2022\BuildTools 是否存在；
//   - 找到安装目录但没有 VC\Tools\MSVC：跳过；
//   - 有多个 toolset：取字典序最大的一个；
//   - 每个安装只取 Hostx64\x64\cl.exe（不取 Hostx86/Hostx64 交叉）。
//
// 为什么只取 Hostx64\x64：
//   - VIS 运行在 x64 Windows 上，构建 x64 目标是最常见路径；
//   - 交叉工具（Hostx64\x86 等）后续再按目标架构扩展；
//   - 本机实测只有 x64 需求。
//
// 路径大小写：
//   - Windows 路径大小写不敏感；去重 key 用小写；
//   - 返回的路径保留 filepath.Abs 的原始大小写（通常来自文件系统）；
//   - 比较/匹配时调用方应忽略大小写。
//
// 错误处理：
//   - vswhere 执行失败（非零退出/无输出）：退回标准目录；
//   - os.ReadDir 失败：跳过该安装；
//   - fileExists/dirExists 失败：当作不存在。
//
// 性能：
//   - 只做文件存在性检查与一次 vswhere 调用；
//   - 不递归扫描磁盘（除了 findFirstCSProj 在 project 包，不在本包）；
//   - 本机实测 < 50ms（除 vswhere 启动外）。
//
// 安全：
//   - 只读文件系统，不写任何文件；
//   - 不执行候选程序（版本命令由 internal/toolchain 执行）；
//   - vswhere 路径来自 Program Files，不信任用户 PATH 上的同名程序。
//
// 平台：
//   - 本文件仅 Windows；非 Windows 桩返回空列表；
//   - 不依赖 cgo；只用 os/exec/filepath/encoding/json。
//
// 测试建议：
//   - 手工运行 `vis -list-tools` 对照本机安装；
//   - 换机器时检查发现列表是否与安装一致；
//   - 不把路径写死进单元测试。
//
// 备注：
//   - 本机 MSYS2 的 mingw64 环境没有 gcc（只有 ucrt64 有），所以列表里
//     没有 mingw64；这是预期结果；
//   - Git 的 mingw64 有 gcc 时也会被列出（ID 为 git-mingw64）。
package platformwin

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// DiscoverToolchainCandidates 返回 Windows 标准位置上的工具链候选。
//
// 顺序只影响展示；最终排序和选择由 internal/toolchain 完成。
// 同一个可执行文件只保留第一条候选（按绝对路径去重），避免 PATH 和
// 标准路径同时命中时出现重复条目。
func DiscoverToolchainCandidates() []ToolCandidate {
	var list []ToolCandidate
	seen := make(map[string]bool)

	// add 是统一入口：补绝对路径、去重、过滤不存在的文件。
	// 所有候选都经过这里，保证返回值里的路径都是当前机器上真实存在的。
	add := func(c ToolCandidate) {
		if c.Exe == "" {
			return
		}
		if abs, err := filepath.Abs(c.Exe); err == nil {
			c.Exe = abs
		}
		if !fileExists(c.Exe) {
			return
		}
		key := strings.ToLower(c.Exe)
		if seen[key] {
			return
		}
		seen[key] = true
		for i := range c.BinDirs {
			if abs, err := filepath.Abs(c.BinDirs[i]); err == nil {
				c.BinDirs[i] = abs
			}
		}
		if c.Name == "" {
			c.Name = c.ID
		}
		if c.Source == "" {
			c.Source = "standard path"
		}
		list = append(list, c)
	}

	// 固定盘符根：绝大多数 Windows 安装都在系统盘。用 SystemDrive 拼路径，
	// 不把盘符写死在源码里；这样系统装在 D: 的机器也能发现。
	drive := os.Getenv("SystemDrive")
	if drive == "" {
		drive = "C:"
	}
	root := drive + string(os.PathSeparator)

	// Go：官方安装器默认放在 Program Files\Go，也兼容直接解压到 C:\Go。
	pf := os.Getenv("ProgramFiles")
	if pf != "" {
		goBin := filepath.Join(pf, "Go", "bin")
		add(ToolCandidate{
			ID: "go", Family: "go", Name: "Go", Exe: filepath.Join(goBin, "go.exe"),
			BinDirs: []string{goBin}, Arch: "x64", ABI: "Go", Source: "ProgramFiles/Go/bin",
		})
	}
	goRootBin := filepath.Join(root, "Go", "bin")
	add(ToolCandidate{
		ID: "go", Family: "go", Name: "Go", Exe: filepath.Join(goRootBin, "go.exe"),
		BinDirs: []string{goRootBin}, Arch: "x64", ABI: "Go", Source: "SystemDrive/Go/bin",
	})

	// .NET：dotnet.exe 是宿主，真正的 SDK 列表由主代码用 --list-sdks 展开。
	if pf != "" {
		dotnetDir := filepath.Join(pf, "dotnet")
		add(ToolCandidate{
			ID: "dotnet", Family: "dotnet", Name: "dotnet", Exe: filepath.Join(dotnetDir, "dotnet.exe"),
			BinDirs: []string{dotnetDir}, Arch: "x64", ABI: ".NET", Source: "ProgramFiles/dotnet",
		})
	}

	// Rust：rustup 默认把 shim 放在 %USERPROFILE%\.cargo\bin，
	// 同时显式给出 RUSTUP_HOME / CARGO_HOME，避免干净环境块丢失 rustup 根。
	if up := os.Getenv("USERPROFILE"); up != "" {
		cargoDir := filepath.Join(up, ".cargo", "bin")
		cargo := filepath.Join(cargoDir, "cargo.exe")
		rustc := filepath.Join(cargoDir, "rustc.exe")
		if fileExists(cargo) {
			rustupHome := os.Getenv("RUSTUP_HOME")
			if rustupHome == "" {
				rustupHome = filepath.Join(up, ".rustup")
			}
			cargoHome := os.Getenv("CARGO_HOME")
			if cargoHome == "" {
				cargoHome = filepath.Join(up, ".cargo")
			}
			add(ToolCandidate{
				ID: "rust", Family: "rust", Name: "Rust (MSVC)", Exe: cargo, Cargo: cargo, Rustc: rustc,
				BinDirs: []string{cargoDir}, Env: []string{"RUSTUP_HOME=" + rustupHome, "CARGO_HOME=" + cargoHome},
				Arch: "x64", ABI: "MSVC", CRT: "MSVC", Source: "USERPROFILE/.cargo/bin",
			})
		}
	}

	// MSVC：先走 vswhere（官方安装器登记的位置），失败再查标准 BuildTools 目录。
	for _, c := range discoverMSVC() {
		add(c)
	}

	// MSYS2：只扫描实际存在的环境子目录，不假设 mingw64 一定装了 GCC。
	msysRoot := os.Getenv("MSYS2_ROOT")
	if msysRoot == "" {
		msysRoot = filepath.Join(root, "msys64")
	}
	if dirExists(msysRoot) {
		addMSYS2Env(add, msysRoot, "ucrt64", "UCRT64", "MSYS2 UCRT64 GCC", "UCRT", "x64")
		addMSYS2Env(add, msysRoot, "mingw64", "MINGW64", "MSYS2 MinGW64 GCC", "MSVCRT", "x64")
		addMSYS2Env(add, msysRoot, "clang64", "CLANG64", "MSYS2 CLANG64", "UCRT", "x64")
		addMSYS2Env(add, msysRoot, "mingw32", "MINGW32", "MSYS2 MinGW32 GCC", "MSVCRT", "x86")
	}

	// 独立 MinGW / Strawberry Perl 自带的 MinGW-w64：用户历史遗留安装常在这里。
	addGCCRoot(add, "mingw64", "MinGW-w64 GCC", filepath.Join(root, "mingw64"), "MSVCRT", "x64", "SystemDrive/mingw64")
	addGCCRoot(add, "mingw", "MinGW GCC", filepath.Join(root, "MinGW"), "MSVCRT", "x86", "SystemDrive/MinGW")
	addGCCRoot(add, "tdm-gcc", "TDM-GCC", filepath.Join(root, "TDM-GCC-64"), "MSVCRT", "x64", "SystemDrive/TDM-GCC-64")
	addGCCRoot(add, "strawberry", "Strawberry MinGW-w64 GCC", filepath.Join(root, "Strawberry", "c"), "UCRT", "x64", "SystemDrive/Strawberry/c")
	if pf != "" {
		addGCCRoot(add, "git-mingw64", "Git for Windows MinGW-w64 GCC", filepath.Join(pf, "Git", "mingw64"), "MSVCRT", "x64", "ProgramFiles/Git/mingw64")
	}

	return list
}

// addMSYS2Env 检查一个 MSYS2 环境子目录并追加候选。
//
// MSYS2 的 gcc 依赖同目录的运行时 DLL，所以 BinDirs 必须指向该环境的 bin；
// MSYSTEM 是 MSYS2 工具的常规约定，保留它能让 gcc/cmake 的脚本行为一致。
func addMSYS2Env(add func(ToolCandidate), root, sub, msystem, name, crt, arch string) {
	bin := filepath.Join(root, sub, "bin")
	if gcc := filepath.Join(bin, "gcc.exe"); fileExists(gcc) {
		add(ToolCandidate{
			ID: sub, Family: "gcc", Name: name, Exe: gcc, CXX: filepath.Join(bin, "g++.exe"),
			BinDirs: []string{bin}, Env: []string{"MSYSTEM=" + msystem}, Arch: arch, ABI: "MinGW-w64", CRT: crt,
			Source: "MSYS2/" + sub,
		})
		return
	}
	if clang := filepath.Join(bin, "clang.exe"); fileExists(clang) {
		add(ToolCandidate{
			ID: sub, Family: "gcc", Name: name, Exe: clang, CXX: filepath.Join(bin, "clang++.exe"),
			BinDirs: []string{bin}, Env: []string{"MSYSTEM=" + msystem}, Arch: arch, ABI: "MinGW-w64", CRT: crt,
			Source: "MSYS2/" + sub + " clang",
		})
	}
}

// addGCCRoot 检查一个独立 GCC 安装根（根下有 bin\gcc.exe）并追加候选。
func addGCCRoot(add func(ToolCandidate), id, name, installRoot, crt, arch, source string) {
	bin := filepath.Join(installRoot, "bin")
	gcc := filepath.Join(bin, "gcc.exe")
	if !fileExists(gcc) {
		return
	}
	add(ToolCandidate{
		ID: id, Family: "gcc", Name: name, Exe: gcc, CXX: filepath.Join(bin, "g++.exe"),
		BinDirs: []string{bin}, Arch: arch, ABI: "MinGW-w64", CRT: crt, Source: source,
	})
}

// discoverMSVC 通过 vswhere 找带 C++ 工具组件的 Visual Studio / BuildTools。
//
// 只取每个安装的最新 toolset（VC\Tools\MSVC\<version> 字典序最大者），
// 因为 P1 的 F5 最小环只需要一条可用的 MSVC 路径；多版本并存的管理 UI
// 属于 P4，不在本轮范围。
func discoverMSVC() []ToolCandidate {
	var vswhere string
	for _, base := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles")} {
		if base == "" {
			continue
		}
		cand := filepath.Join(base, "Microsoft Visual Studio", "Installer", "vswhere.exe")
		if fileExists(cand) {
			vswhere = cand
			break
		}
	}

	var installs []string
	if vswhere != "" {
		// -requires 过滤掉没装 VC++ 工具集的 Visual Studio，
		// 否则会返回只有 IDE、没有 cl.exe 的安装，后面还得再筛一次。
		cmd := exec.Command(vswhere, "-all", "-products", "*",
			"-requires", "Microsoft.VisualStudio.Component.VC.Tools.x86.x64", "-format", "json")
		if out, err := cmd.Output(); err == nil {
			var rows []struct {
				InstallationPath string `json:"installationPath"`
			}
			if json.Unmarshal(out, &rows) == nil {
				for _, row := range rows {
					if row.InstallationPath != "" {
						installs = append(installs, row.InstallationPath)
					}
				}
			}
		}
	}

	// vswhere 不可用（精简安装/注册表漂移）时退回最常见的 BuildTools 2022 目录。
	if len(installs) == 0 {
		for _, base := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles")} {
			if base == "" {
				continue
			}
			p := filepath.Join(base, "Microsoft Visual Studio", "2022", "BuildTools")
			if dirExists(p) {
				installs = append(installs, p)
			}
		}
	}

	var result []ToolCandidate
	for _, inst := range installs {
		msvcRoot := filepath.Join(inst, "VC", "Tools", "MSVC")
		entries, err := os.ReadDir(msvcRoot)
		if err != nil {
			continue
		}
		var versions []string
		for _, e := range entries {
			if e.IsDir() {
				versions = append(versions, e.Name())
			}
		}
		// 目录名是 14.44.35207 这类点分版本；字符串倒序对本机够用，
		// 因为 MSVC toolset 版本号位数固定且递增。
		sort.Sort(sort.Reverse(sort.StringSlice(versions)))
		for _, ver := range versions {
			clDir := filepath.Join(msvcRoot, ver, "bin", "Hostx64", "x64")
			cl := filepath.Join(clDir, "cl.exe")
			if !fileExists(cl) {
				continue
			}
			vcvars := filepath.Join(inst, "VC", "Auxiliary", "Build", "vcvars64.bat")
			if !fileExists(vcvars) {
				vcvars = ""
			}
			result = append(result, ToolCandidate{
				ID: "msvc", Family: "msvc", Name: "MSVC " + ver, Exe: cl,
				BinDirs: []string{clDir}, Linker: filepath.Join(clDir, "link.exe"), VCVars: vcvars,
				Arch: "x64", ABI: "MSVC", CRT: "MSVC", Source: "vswhere: " + inst,
			})
			break
		}
	}
	return result
}

// fileExists 判断路径是否存在且不是目录。
// 工具链候选只接受文件，目录同名（例如误建的 go.exe 目录）不算候选。
func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// dirExists 判断路径是否存在且是目录。
// MSYS2 根目录、BuildTools 回退路径用得到。
func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// DiscoverSupportTool 查找 cmake/ninja 这类“辅助构建工具”。
//
// 这些工具不属于某个语言工具链，但 F5 的 CMake 适配器需要它们。先在
// 当前 PATH 找，再查本机常见的固定位置；查不到返回空串，由上层报错。
func DiscoverSupportTool(name string) string {
	if name == "" {
		return ""
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	drive := os.Getenv("SystemDrive")
	if drive == "" {
		drive = "C:"
	}
	root := drive + string(os.PathSeparator)
	pf := os.Getenv("ProgramFiles")
	msysRoot := os.Getenv("MSYS2_ROOT")
	if msysRoot == "" {
		msysRoot = filepath.Join(root, "msys64")
	}
	candidates := []string{
		filepath.Join(root, "Strawberry", "c", "bin", name+".exe"),
	}
	if pf != "" {
		candidates = append(candidates, filepath.Join(pf, "CMake", "bin", name+".exe"))
	}
	candidates = append(candidates,
		filepath.Join(msysRoot, "usr", "bin", name+".exe"),
		filepath.Join(msysRoot, "ucrt64", "bin", name+".exe"),
	)
	for _, c := range candidates {
		if fileExists(c) {
			return c
		}
	}
	return ""
}
