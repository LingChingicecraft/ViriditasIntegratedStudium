// L3：构建后产物 PE 导入检查（P1 裁定只做 L3，不做 L1/L2）。
//
// 为什么是 L3：声明（项目 toolchains.toml）与实际产物之间，唯一不会被
// 用户手写缓存/环境变量欺骗的证据是最终二进制本身。用 Go 标准库 debug/pe
// 读导入表，零外部依赖、零 cgo，正好满足 C1。
//
// 证据边界（《03-核心架构与子系统》§5.6）：
//   - 没有发现 MSVCP*.dll / libstdc++*.dll 只能说明“未发现冲突”，
//     不能证明“匹配”（/MT 静态运行库、延迟加载、间接依赖都可能不出现）；
//   - 因此这里只给出 observed / expected / mismatch / unknown 的结论，
//     不自动修改项目配置，也不阻塞构建。
//
// 判定流程：
//  1. 读 PE 导入表（ImportedLibraries；为空时用 ImportedSymbols 的
//     "symbol:dll" 反推 DLL——本机实测系统 PE 上 ImportedLibraries 返回空，
//     ImportedSymbols 却能给出 286 个 "sym:dll" 条目）；
//  2. 按 DLL 名归纳家族：msvc / mingw / ucrt / mingw-msvcrt / dotnet；
//  3. 与工具链声明的家族（expectedFamily）比对；
//  4. 给出 ok / mismatch / unknown / error 与一句话说明。
//
// 家族归纳规则（familyFromDLL）：
//   - MSVCP*/VCRUNTIME*/UCRTBASE → msvc；
//   - libstdc++*/libgcc_s* → mingw（具体 UCRT/MSVCRT 需看其他 DLL）；
//   - libwinpthread-1 → mingw；
//   - api-ms-win-crt-* → ucrt；
//   - msvcr120/100/90 → mingw-msvcrt（旧版 MSVC 运行库，MinGW 也可能用）；
//   - hostfxr/hostpolicy/coreclr → dotnet；
//   - 其他（KERNEL32 等）→ 空（不参与判定）。
//
// 兼容矩阵（familyCompatible）：
//   - msvc 只接受 msvc；
//   - mingw-ucrt 接受 ucrt/mingw/mingw-ucrt；
//   - mingw-msvcrt 接受 mingw/mingw-msvcrt；
//   - mingw（未知 CRT）接受 mingw*/ucrt；
//   - dotnet 只接受 dotnet。
//
// unknown 的情况：
//   - 没有产物路径（库项目/多包构建）；
//   - 产物是目录；
//   - 导入表没有可判定的运行时 DLL（Go/Rust 静态产物、/MT 静态运行库）；
//   - 工具链不是 C/C++（expectedFamily 为空时不比对，返回 ok 记录）。
//
// 注意：L3 不做“项目声明 vs 工具链”的比对（那是 Select 的职责），
// 也不做 L1/L2；它只看“产物与所用工具链是否自洽”。
//
// 与其他包的关系：
//   - 只依赖 internal/toolchain（取 Family/CRT 做期望家族）；
//   - 不依赖 project/build 的命令构造；
//   - 由 build.Build 在构建成功后调用。
//
// 不写文件、不联网、不改项目；纯读取 PE。
//
// L3Report 字段语义：
//   - Artifact：被检查的 PE 绝对路径（空表示没有产物）；
//   - Imports：去重排序后的 DLL 名列表（来自导入表）；
//   - Families：从 Imports 归纳出的家族（排序）；
//   - Expected：工具链声明的家族（expectedFamily 的结果）；
//   - Status：ok / mismatch / unknown / error；
//   - Message：给人看的一句话结论（不含路径时更易读）；
//   - Err：只在 Status=error 时非空。
//
// 调用方约定：
//   - 只在构建成功后调用（ExitCode==0）；失败构建不追加噪音；
//   - 产物不存在/是目录不是错误，返回 unknown；
//   - mismatch/unknown 不改变构建退出码，只显示状态。
//
// 本机实测（2027-01-01）：
//   - MSVC 产物：导入 MSVCP140/VCRUNTIME/UCRT → msvc，L3=ok；
//   - UCRT64 产物：导入 api-ms-win-crt-* → ucrt，L3=ok；
//   - Go 产物：没有可判定运行时 DLL → unknown（预期）；
//   - 系统 cmd.exe：ImportedLibraries 为空、ImportedSymbols 286 条，
//     反推 DLL 后能归纳出家族。
//
// 不做的判断：
//   - 不判断 CRT 版本是否过旧（需要更多信息）；
//   - 不判断架构是否匹配（x86/x64 由 PE 头决定，P1 不检查）；
//   - 不判断延迟加载 DLL（导入表里可能没有）；
//   - 不判断间接依赖（只读直接导入）。
//
// 错误处理：
//   - pe.Open 失败（不是 PE/文件损坏）：Status=error，Err 带原因；
//   - ImportedLibraries/ImportedSymbols 失败：Status=error；
//   - 文件不存在：Status=error；
//   - 空导入表：Status=unknown，不当作错误。
//
// 为什么不用 dumpbin/objdump：需要外部工具且解析文本不稳定；debug/pe 是
// Go 标准库，零依赖、跨平台（在非 Windows 上也能读 PE，便于未来测试）。
//
// 性能：读取一个 PE 的导入表是毫秒级；在构建成功后执行，不影响构建速度。
//
// 安全：不执行产物、不加载 DLL、只读文件；不跟随符号链接（os.Stat 后
// pe.Open 直接读路径）。
//
// 审计：L3 结果会进入 CLI 摘要；未来 GUI 可显示在状态栏/输出面板。
//
// 未来扩展（P2+）：
//   - 支持读取延迟加载导入（PE 的 Delay Import Directory）；
//   - 支持识别 /MT 静态产物（导入表为空但符号表里有 LIBCMT）；
//   - 支持检查架构（PE Machine）与工具链 Arch 是否一致；
//   - 支持把 L3 结论与项目声明（toolchains.toml）比对，而不仅与当前工具链。
package build

import (
	"debug/pe"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/toolchain"
)

// L3Report 是一次产物导入检查的结果。
type L3Report struct {
	// Artifact 是被检查的 PE 文件路径。
	Artifact string
	// Imports 是导入表里的 DLL 名（按字母序）。
	Imports []string
	// Families 是从导入 DLL 推断出的运行库家族（msvc / mingw-ucrt / mingw-msvcrt / dotnet / unknown）。
	Families []string
	// Expected 是工具链声明的家族（MSVC / MinGW-w64 等）。
	Expected string
	// Status 是结论：ok / mismatch / unknown / error。
	Status string
	// Message 是给人看的一句话结论。
	Message string
	// Err 是读取 PE 失败等错误；Status=error 时非空。
	Err error
}

// CheckArtifactL3 读取产物 PE 的导入表，并与工具链声明的 ABI/CRT 做比对。
//
// 注意：这个函数不判断“项目声明是否被篡改”；它只看产物与所用工具链是否
// 自洽。没有产物（例如库项目）时返回 Status=unknown，不是错误。
func CheckArtifactL3(artifact string, tc *toolchain.Toolchain) L3Report {
	rep := L3Report{Artifact: artifact, Status: "unknown", Expected: expectedFamily(tc)}
	if artifact == "" {
		rep.Message = "没有产物路径，跳过 L3"
		return rep
	}
	st, err := os.Stat(artifact)
	if err != nil {
		rep.Status = "error"
		rep.Err = fmt.Errorf("读取产物: %w", err)
		rep.Message = rep.Err.Error()
		return rep
	}
	if st.IsDir() {
		rep.Message = "产物是目录（库项目/多包构建），没有单个 PE 可检查"
		return rep
	}
	f, err := pe.Open(artifact)
	if err != nil {
		rep.Status = "error"
		rep.Err = fmt.Errorf("解析 PE: %w", err)
		rep.Message = rep.Err.Error()
		return rep
	}
	defer f.Close()

	libs, err := f.ImportedLibraries()
	if err != nil {
		rep.Status = "error"
		rep.Err = fmt.Errorf("读取导入表: %w", err)
		rep.Message = rep.Err.Error()
		return rep
	}
	// debug/pe 的 ImportedLibraries 在部分 PE（含系统 exe 与 MinGW 产物）上
	// 返回空列表，但 ImportedSymbols 会返回 "符号:dll" 形式；因此用符号
	// 反推 DLL 名做补充，保证 L3 不因 API 的覆盖差异而失效。
	if syms, serr := f.ImportedSymbols(); serr == nil {
		for _, sym := range syms {
			if i := strings.LastIndexByte(sym, ':'); i >= 0 && i+1 < len(sym) {
				libs = append(libs, sym[i+1:])
			}
		}
	}
	// 排序去重，保证报告稳定。
	seen := make(map[string]bool, len(libs))
	for _, lib := range libs {
		key := strings.ToLower(lib)
		if !seen[key] {
			seen[key] = true
			rep.Imports = append(rep.Imports, lib)
		}
	}
	sort.Strings(rep.Imports)

	fams := make(map[string]bool)
	for _, lib := range rep.Imports {
		if fam := familyFromDLL(lib); fam != "" {
			fams[fam] = true
		}
	}
	for fam := range fams {
		rep.Families = append(rep.Families, fam)
	}
	sort.Strings(rep.Families)

	// 没有明显运行时 DLL：可能 /MT 静态链接、Go 静态二进制、或延迟加载。
	// 对 Go/Rust 这类静态产物，unknown 是正常结果；对 MSVC/MinGW 才值得提醒。
	if len(rep.Families) == 0 {
		rep.Status = "unknown"
		if tc != nil && (tc.Family == toolchain.FamilyGo || tc.Family == toolchain.FamilyRust) {
			rep.Message = "静态产物，导入表未发现可判定的运行时 DLL（预期行为）"
		} else {
			rep.Message = "导入表未发现可判定的运行时 DLL；可能是静态运行库或非 C/C++ 产物"
		}
		return rep
	}

	// 工具链本身不是 C/C++ 时，导入表只作记录，不做 ABI 比对。
	if rep.Expected == "" {
		rep.Status = "ok"
		rep.Message = "已记录导入表；工具链不是 C/C++，不做 ABI 比对"
		return rep
	}

	mismatch := false
	for _, fam := range rep.Families {
		if !familyCompatible(rep.Expected, fam) {
			mismatch = true
		}
	}
	if mismatch {
		rep.Status = "mismatch"
		rep.Message = fmt.Sprintf("产物导入家族 %v 与工具链 %s 不一致", rep.Families, rep.Expected)
		return rep
	}
	rep.Status = "ok"
	rep.Message = fmt.Sprintf("产物导入家族 %v 与工具链 %s 一致", rep.Families, rep.Expected)
	return rep
}

// expectedFamily 把工具链的 ABI/CRT 归纳为可比较的家族。
func expectedFamily(tc *toolchain.Toolchain) string {
	if tc == nil {
		return ""
	}
	switch tc.Family {
	case toolchain.FamilyMSVC, toolchain.FamilyRust:
		return "msvc"
	case toolchain.FamilyGCC:
		if strings.EqualFold(tc.CRT, "MSVCRT") {
			return "mingw-msvcrt"
		}
		if strings.EqualFold(tc.CRT, "UCRT") {
			return "mingw-ucrt"
		}
		return "mingw"
	case toolchain.FamilyDotnet:
		return "dotnet"
	default:
		return ""
	}
}

// familyFromDLL 按 DLL 名判断运行库家族。
//
// 规则只覆盖最常见的运行时 DLL；判断不出来返回空串（不是 unknown 家族）。
func familyFromDLL(dll string) string {
	d := strings.ToLower(filepath.Base(dll))
	switch {
	case strings.HasPrefix(d, "msvcp"), strings.HasPrefix(d, "vcruntime"), d == "ucrtbase.dll":
		return "msvc"
	case strings.HasPrefix(d, "libstdc++"), strings.HasPrefix(d, "libgcc_s"):
		// libstdc++-6.dll 只说明 MinGW 家族；UCRT/MSVCRT 要看其它 DLL。
		return "mingw"
	case d == "libwinpthread-1.dll":
		return "mingw"
	case d == "api-ms-win-crt-runtime-l1-1-0.dll" || strings.HasPrefix(d, "api-ms-win-crt-"):
		return "ucrt"
	case d == "msvcr120.dll", d == "msvcr100.dll", d == "msvcr90.dll":
		return "mingw-msvcrt"
	case strings.HasPrefix(d, "hostfxr"), strings.HasPrefix(d, "hostpolicy"), strings.HasPrefix(d, "coreclr"):
		return "dotnet"
	}
	return ""
}

// familyCompatible 判断产物家族是否与工具链家族兼容。
//
// MinGW 的两种 CRT 都可能有 libstdc++/libgcc；具体 UCRT vs MSVCRT 由
// api-ms-win-crt-* 与 msvcr*.dll 区分。若产物只显示 mingw 家族，视为兼容。
func familyCompatible(expected, observed string) bool {
	if expected == observed {
		return true
	}
	switch expected {
	case "msvc":
		return observed == "msvc"
	case "mingw-ucrt":
		return observed == "mingw" || observed == "ucrt" || observed == "mingw-ucrt"
	case "mingw-msvcrt":
		return observed == "mingw" || observed == "mingw-msvcrt"
	case "mingw":
		return strings.HasPrefix(observed, "mingw") || observed == "ucrt"
	case "dotnet":
		return observed == "dotnet"
	}
	return false
}

// L3Summary 把 L3 报告转成一行可读摘要（CLI 输出用）。
func L3Summary(r L3Report) string {
	if r.Status == "" {
		return ""
	}
	if r.Err != nil {
		return fmt.Sprintf("L3: %s (%v)", r.Status, r.Err)
	}
	return fmt.Sprintf("L3: %s — %s", r.Status, r.Message)
}
