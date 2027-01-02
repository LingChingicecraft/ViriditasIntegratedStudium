// 报错补充：在原始编译器输出/诊断之外，给出“有证据的”下一步提示。
//
// 与诊断解析的区别：Diagnostic 是“文件:行:列 + 原文”的可点击索引；Supplement
// 是“为什么可能失败、先查什么”的补充说明。二者都不改写原始输出。
//
// P1 的证据来源（只允许这些，不猜）：
//   - L3 产物导入表（成功构建后）：mismatch/error 可据此下结论；
//   - 原始输出里的已知错误码（LNK1104/LNK2019/C1083）：只在失败时提供
//     下一步建议，并明确“无新产物时 L3 未执行”；
//   - 当前工具链 ID（选择结果）与项目声明（如果存在）。
//
// 三条纪律（《03-核心架构与子系统》§5.6）：
//  1. 只陈述有证据的判断（错误码/原始行/L3），不猜用户操作；
//  2. 给可执行下一步（检查库路径/Include/LIB/LIBPATH/ABI），不自动修改；
//  3. 允许项目 toolchains.toml 的 allow_supplements 抑制指定 code。
//
// 不做的：
//   - 不根据错误码单独断言“工具链不匹配”（LNK2019 也可能是缺库/缺对象）；
//   - 不自动删 build/、不自动改 toolchains.toml、不自动切换工具链；
//   - 不把原始输出/退出码/诊断改掉（Supplement 是独立切片）。
//
// 未来的 L1/L2 证据层（P2）可以在这里增加“编译时 ABI 证据”；P1 只做 L3。
//
// 补充的显示约定：
//   - CLI 在原始输出与诊断之后打印“补充: N 条”，每条带 [CODE] 与证据行；
//   - 原始输出、诊断列表、退出码都不因补充而改变；
//   - allow_supplements 只抑制补充，不抑制原始输出/诊断；
//   - code 是稳定接口（L3-MISMATCH / LNK1104 / LNK2019 / C1083 /
//     NO-DIAGNOSTICS）；文案可改，code 不要改。
//
// 为什么不做“错误码 → 工具链不匹配”的直接断言：
//   - LNK2019 可能只是缺 .lib/.obj，也可能是 ABI 不一致；单凭错误码不能
//     下结论，必须结合 L3 或命令行/环境块证据；
//   - LNK1104 是文件找不到（库路径/权限），与 ABI 无关；
//   - C1083 是头文件找不到（Include 路径/配置），与 ABI 无关；
//   - 因此这些 code 的补充只给“检查方向”，不写“就是工具链问题”。
//
// 为什么构建失败时没有 L3：
//   - L3 读的是产物 PE；构建失败通常没有新产物；
//   - 若产物目录里残留旧产物，读它会把旧 ABI 当成新证据，反而误导；
//   - 所以 P1 只在 ExitCode==0 时执行 L3（与 build.go 的调用一致）。
//
// 为什么补 NO-DIAGNOSTICS：
//   - 链接错误/CMake 配置错误常常没有 file:line，诊断列表为空；
//   - 如果既不补已知 code 也不提示，用户只看到“诊断 0 条”会以为工具坏了；
//   - 这条补充只说明“原始输出还在”，不猜原因。
//
// 与 allow_supplements 的配合：
//   - 项目 toolchains.toml 可写 allow_supplements = ["LNK2019"] 或 ["*"]；
//   - 大小写不敏感；只影响补充，不影响诊断/退出码；
//   - 源码注释形式的例外（# vis: ...）尚未实现，等后续 schema 定稿。
//
// 测试策略：
//   - 纯函数测试在 supplement_test.go；不启动编译器；
//   - 真实构建的 LNK1104/LNK2019/C1083 在开发记录里有实测记录；
//   - allow_supplements 的端到端抑制在开发记录里有实测记录。
//
// 未来扩展：
//   - 增加 LNK1120（未解析外部命令数）汇总提示；
//   - 把 L3 mismatch 与具体 DLL 名关联到“可能缺哪个运行库”；
//   - 增加项目声明与实际工具链不一致（intent vs selected）的补充。
package build

import (
	"fmt"
	"strings"
)

// Supplement 是一条报错补充。
type Supplement struct {
	// Code 是稳定的机器标识（L3-MISMATCH / LNK1104 / LNK2019 / C1083 / ...）。
	// allow_supplements 按这个 code 抑制；UI 可据此分组。
	Code string
	// Text 是给人看的下一步建议（不包含完整原始输出）。
	Text string
	// Evidence 是“为什么这么说”的证据摘录：L3 结论或原始输出里的那一行。
	Evidence string
}

// 补充 code 常量：稳定，不随文案变化；allow_supplements 用这些值。
const (
	SupplementL3Mismatch    = "L3-MISMATCH"
	SupplementL3Error       = "L3-ERROR"
	SupplementLNK1104       = "LNK1104"
	SupplementLNK2019       = "LNK2019"
	SupplementC1083         = "C1083"
	SupplementNoDiagnostics = "NO-DIAGNOSTICS"
)

// BuildSupplements 根据 Result 生成报错补充。
//
// 只读 res，不改 Output/Diagnostics/ExitCode；允许 res/project/toolchain 为 nil
// （调用方在测试/异常路径可能构造不完整结果）。
//
// 生成顺序：L3 结论 → 已知链接/包含错误码 → “没有可点击诊断”提示。
// 任何 code 若出现在 res.Project.Intent.AllowSupplements 中，则跳过。
func BuildSupplements(res *Result) []Supplement {
	if res == nil {
		return nil
	}
	var out []Supplement
	add := func(code, text, evidence string) {
		if res.Project != nil && allowedSupplement(res.Project.Intent.AllowSupplements, code) {
			return
		}
		out = append(out, Supplement{Code: code, Text: text, Evidence: evidence})
	}

	// 1. L3：只有 mismatch/error 会产生补充；ok/unknown 不重复摘要里的信息
	//    （unknown 是静态产物/库项目的正常结果，不适合当“报错”）。
	switch res.L3.Status {
	case "mismatch":
		add(SupplementL3Mismatch,
			"产物导入表显示的运行库家族与当前工具链不一致；优先核对工具链/项目声明。未自动修改任何配置。",
			"L3: "+res.L3.Message)
	case "error":
		add(SupplementL3Error,
			"L3 读取产物导入表失败；无法据此判断 ABI/工具链是否一致。",
			"L3: "+res.L3.Message)
	}

	// 2. 只在构建失败时给链接/包含错误补充；成功构建里的 warning 不触发。
	if res.ExitCode != 0 {
		tool := "unknown"
		if res.Toolchain != nil && res.Toolchain.ID != "" {
			tool = res.Toolchain.ID
		}
		// 每个 code 只补一次；错误可能重复出现，避免刷屏。
		seen := map[string]bool{}
		for _, c := range []struct {
			code string
			text string
		}{
			{SupplementLNK1104, "链接器打不开指定的库/文件；检查文件是否存在、LIB/LIBPATH 是否包含其目录。当前没有自动修改路径。"},
			{SupplementLNK2019, "链接器找不到符号；检查是否缺少 .lib/.obj，或 ABI/工具链不一致。构建失败时没有新产物，L3 未执行，不能用 L3 证明 ABI 问题。"},
			{SupplementC1083, "编译器打不开包含文件；检查 Include 路径、项目配置和工具链环境块。"},
		} {
			if seen[c.code] || !strings.Contains(res.Output, c.code) {
				continue
			}
			seen[c.code] = true
			ev := fmt.Sprintf("原始输出含 %s；工具链=%s", c.code, tool)
			if line := lineWithCode(res.Output, c.code); line != "" {
				ev += "；" + line
			}
			add(c.code, c.text, ev)
		}
		// 没有任何可点击诊断、也没有命中已知链接 code：给出一个中性的提示。
		// 不猜原因，只把“原始输出还在”讲清楚。
		if len(res.Diagnostics) == 0 && len(seen) == 0 {
			add(SupplementNoDiagnostics,
				"原始输出里没有解析到 file:line 诊断；可能是链接/CMake/配置错误，请查看上方原始输出。",
				fmt.Sprintf("工具链=%s；原始输出 %d 字节", tool, len(res.Output)))
		}
	}
	return out
}

// allowedSupplement 判断 code 是否被项目 allow_supplements 抑制。
//
// 大小写不敏感；也接受 "*" 表示全部抑制（留给用户“只想看原始输出”的场景）。
// 只影响补充显示，不影响原始输出/诊断/退出码。
func allowedSupplement(list []string, code string) bool {
	for _, s := range list {
		s = strings.TrimSpace(s)
		if s == "*" || strings.EqualFold(s, code) {
			return true
		}
	}
	return false
}

// lineWithCode 找原始输出中第一行包含 code 的行，截断/去空白作为证据。
//
// 找不到返回空串；截断 240 字符，避免把超长链接命令行塞进补充里。
func lineWithCode(output, code string) string {
	for _, line := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		if strings.Contains(line, code) {
			line = strings.TrimSpace(line)
			if len(line) > 240 {
				line = line[:240] + "…"
			}
			return line
		}
	}
	return ""
}
