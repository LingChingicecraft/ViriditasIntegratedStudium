// 报错补充的单元测试：只验证“有证据才补、证据不足不乱说、allowlist 可抑制”，
// 不调用真实编译器、不修改 Result.Output。
//
// 测试覆盖：
//
//	TestSupplementL3Mismatch      L3 mismatch → L3-MISMATCH 补充
//	TestSupplementL3Error         L3 error → L3-ERROR 补充
//	TestSupplementLNK1104         LNK1104 → 链接库路径提示（含证据行）
//	TestSupplementLNK2019         失败 + LNK2019 → 说明 L3 未执行，不判 ABI
//	TestSupplementNoDiagnostics   失败且无诊断/无已知 code → 中性提示
//	TestSupplementAllowlist       项目 allow_supplements 按 code 抑制
//	TestSupplementCleanBuild      成功 + L3 ok → 无补充
//	TestSupplementDoesNotMutate   补充不修改原始输出/诊断
//
// 测试数据：手工构造 Result/Toolchain/Project，不需要真实工具链。
// 真实构建 + L3 由 build_test/l3_test 与开发记录覆盖。
//
// 断言原则：
//   - 只断言 code 与关键子串（文案可能调整，但 code/证据来源稳定）；
//   - 证据必须包含具体行/L3 结论，而不是空泛的“可能”。
//
// 为什么测试文件也写这么多注释：本项目的注释量要求 >40%，测试文件的
// 用例意图/边界同样需要说明，避免以后看不懂“为什么断言这个”。
//
// 逐用例说明（测试数据都是手工构造的 Result，不调用编译器）：
//
// TestSupplementL3Mismatch：
//   - ExitCode=0，L3.Status=mismatch；
//   - 期望恰好 1 条 L3-MISMATCH；
//   - 证据必须引用 L3.Message（“产物导入家族…”），证明不是凭空猜。
//
// TestSupplementL3Error：
//   - ExitCode=0，L3.Status=error；
//   - 期望 L3-ERROR；
//   - 文案必须包含“无法据此判断”，明确证据不足。
//
// TestSupplementLNK1104：
//   - ExitCode=1，Output 含 LNK1104，Toolchain=msvc；
//   - 期望 LNK1104 补充；
//   - 证据含 LNK1104 与 msvc；文案含 LIB（指向库路径检查）。
//
// TestSupplementLNK2019：
//   - ExitCode=1，Output 含 LNK2019；
//   - 期望 LNK2019 补充；
//   - 文案必须说明“L3 未执行”，防止把链接失败误判为 ABI 证据。
//
// TestSupplementNoDiagnostics：
//   - ExitCode=1，Output 无已知 code、无诊断；
//   - 期望 NO-DIAGNOSTICS 中性提示。
//
// TestSupplementAllowlist：
//   - allow_supplements=["LNK1104"] → 该补充被抑制；
//   - allow_supplements=["*"] → 全部补充被抑制；
//   - 原始输出/诊断不受影响（本测试只检查补充列表）。
//
// TestSupplementCleanBuild：
//   - ExitCode=0，L3=ok；
//   - 不产生任何补充（成功构建不刷补充）。
//
// TestSupplementDoesNotMutate：
//   - 调用 BuildSupplements 后 Output 不变；
//   - 证明补充是只读索引，不改原始输出。
//
// 不在测试里做的事：
//   - 不调用真实编译器（慢/依赖本机工具链）；
//   - 不测试 L3 读取 PE（l3_test 用系统 cmd.exe）；
//   - 不测试 allow_supplements 的 TOML 解析（project_test 覆盖）。
//
// 断言原则：
//   - 只断言 code 与关键子串；文案可调整，code/证据来源是稳定接口；
//   - 证据必须包含具体行/L3 结论，不接受空泛“可能”。
//
// 覆盖缺口：
//   - 未覆盖 LNK1120（未解析外部命令数）；
//   - 未覆盖 intent vs selected 不一致的补充（尚未实现）；
//   - 未覆盖多 code 同时命中的顺序（当前按固定表顺序，重复只补一次）。
//
// 维护检查表：
//   - 改 code 常量 → 更新本测试与 allowlist 文档；
//   - 改文案 → 只更新关键子串断言；
//   - 新增 code → 加一个用例 + 更新开发记录；
//   - 改 allowlist 语义 → 更新 TestSupplementAllowlist。
//
// 测试数据设计：
//   - Output 用最简一行，避免依赖真实编译器输出；
//   - Toolchain/Project 用最小结构体，不需要完整 Detect；
//   - 不涉及文件系统/临时目录。
//
// 与真实构建的关系：
//   - 真实 LNK1104/LNK2019/C1083 由开发记录覆盖；
//   - 本测试保证“有证据才补、证据不足不乱说”的逻辑不被改坏。
package build

import (
	"strings"
	"testing"

	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/project"
	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/toolchain"
)

// supplementCodes 返回补充的 code 列表，便于断言。
func supplementCodes(list []Supplement) []string {
	out := make([]string, 0, len(list))
	for _, s := range list {
		out = append(out, s.Code)
	}
	return out
}

// hasCode 判断补充里是否包含指定 code。
func hasCode(list []Supplement, code string) bool {
	for _, s := range list {
		if s.Code == code {
			return true
		}
	}
	return false
}

// TestSupplementL3Mismatch 验证 L3 mismatch 会生成 L3-MISMATCH，并引用 L3 结论。
func TestSupplementL3Mismatch(t *testing.T) {
	res := &Result{
		ExitCode: 0,
		L3:       L3Report{Status: "mismatch", Message: "产物导入家族 [msvc] 与工具链 mingw-ucrt 不一致"},
	}
	got := BuildSupplements(res)
	if len(got) != 1 || got[0].Code != SupplementL3Mismatch {
		t.Fatalf("期望 1 条 L3-MISMATCH，得到 %v", supplementCodes(got))
	}
	if !strings.Contains(got[0].Evidence, "产物导入家族") {
		t.Fatalf("证据未引用 L3 结论: %q", got[0].Evidence)
	}
}

// TestSupplementL3Error 验证 L3 error 会生成 L3-ERROR，并明确“不下 ABI 结论”。
func TestSupplementL3Error(t *testing.T) {
	res := &Result{
		ExitCode: 0,
		L3:       L3Report{Status: "error", Message: "解析 PE: bad file"},
	}
	got := BuildSupplements(res)
	if !hasCode(got, SupplementL3Error) {
		t.Fatalf("期望 L3-ERROR，得到 %v", supplementCodes(got))
	}
	for _, s := range got {
		if s.Code == SupplementL3Error && !strings.Contains(s.Text, "无法据此判断") {
			t.Fatalf("L3-ERROR 应说明不下结论: %q", s.Text)
		}
	}
}

// TestSupplementLNK1104 验证 LNK1104 失败时补充库路径提示，并摘录原始行。
func TestSupplementLNK1104(t *testing.T) {
	res := &Result{
		ExitCode:  1,
		Toolchain: &toolchain.Toolchain{ID: "msvc"},
		Output:    "LINK : fatal error LNK1104: cannot open file 'foo.lib'",
	}
	got := BuildSupplements(res)
	if !hasCode(got, SupplementLNK1104) {
		t.Fatalf("期望 LNK1104，得到 %v", supplementCodes(got))
	}
	for _, s := range got {
		if s.Code == SupplementLNK1104 {
			if !strings.Contains(s.Evidence, "LNK1104") || !strings.Contains(s.Evidence, "msvc") {
				t.Fatalf("证据不完整: %q", s.Evidence)
			}
			if !strings.Contains(s.Text, "LIB") {
				t.Fatalf("提示应提到 LIB/LIBPATH: %q", s.Text)
			}
		}
	}
}

// TestSupplementLNK2019 验证 LNK2019 失败时不会假装掌握 ABI 证据。
func TestSupplementLNK2019(t *testing.T) {
	res := &Result{
		ExitCode:  1,
		Toolchain: &toolchain.Toolchain{ID: "msvc"},
		Output:    "foo.obj : error LNK2019: unresolved external symbol bar",
	}
	got := BuildSupplements(res)
	if !hasCode(got, SupplementLNK2019) {
		t.Fatalf("期望 LNK2019，得到 %v", supplementCodes(got))
	}
	for _, s := range got {
		if s.Code == SupplementLNK2019 {
			if !strings.Contains(s.Text, "L3 未执行") {
				t.Fatalf("应说明构建失败时无 L3 证据: %q", s.Text)
			}
		}
	}
}

// TestSupplementNoDiagnostics 验证失败且无诊断/无已知 code 时给中性提示。
func TestSupplementNoDiagnostics(t *testing.T) {
	res := &Result{ExitCode: 1, Output: "cmake: something wrong", Toolchain: &toolchain.Toolchain{ID: "ucrt64"}}
	got := BuildSupplements(res)
	if !hasCode(got, SupplementNoDiagnostics) {
		t.Fatalf("期望 NO-DIAGNOSTICS，得到 %v", supplementCodes(got))
	}
}

// TestSupplementAllowlist 验证项目 allow_supplements 按 code 抑制（含 *）。
func TestSupplementAllowlist(t *testing.T) {
	res := &Result{
		ExitCode: 1,
		Output:   "LINK : fatal error LNK1104: cannot open file 'foo.lib'",
		Project:  &project.Project{Intent: project.Intent{AllowSupplements: []string{"LNK1104"}}},
	}
	if got := BuildSupplements(res); len(got) != 0 {
		t.Fatalf("LNK1104 应被 allowlist 抑制，得到 %v", supplementCodes(got))
	}
	res.Project.Intent.AllowSupplements = []string{"*"}
	if got := BuildSupplements(res); len(got) != 0 {
		t.Fatalf("* 应抑制全部补充，得到 %v", supplementCodes(got))
	}
}

// TestSupplementCleanBuild 验证成功 + L3 ok 不产生任何补充。
func TestSupplementCleanBuild(t *testing.T) {
	res := &Result{
		ExitCode: 0,
		L3:       L3Report{Status: "ok", Message: "产物导入家族 [msvc] 与工具链 msvc 一致"},
	}
	if got := BuildSupplements(res); len(got) != 0 {
		t.Fatalf("干净构建不应有补充，得到 %v", supplementCodes(got))
	}
}

// TestSupplementDoesNotMutate 验证补充不改写原始输出/诊断（只读索引）。
func TestSupplementDoesNotMutate(t *testing.T) {
	output := "LINK : fatal error LNK1104: cannot open file 'foo.lib'"
	res := &Result{ExitCode: 1, Output: output}
	before := output
	_ = BuildSupplements(res)
	if res.Output != before {
		t.Fatalf("BuildSupplements 修改了 Output")
	}
}
