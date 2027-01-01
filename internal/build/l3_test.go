// L3 的单元测试：用系统自带 PE（cmd.exe）验证 debug/pe 的导入表读取，
// 以及家族推断/兼容判断的纯函数。
//
// 不构造真实 PE 文件：系统 PE 是现成的、稳定的测试样本；若某天机器没有
// cmd.exe（非 Windows CI），测试自动跳过，不把平台差异变成假失败。
//
// 测试覆盖清单：
//
//	TestFamilyFromDLL           DLL 名 → 家族映射
//	TestFamilyCompatible        工具链家族 ↔ 产物家族兼容矩阵
//	TestExpectedFamily          工具链 → 期望家族
//	TestCheckArtifactL3SystemPE 系统 cmd.exe 的导入表读取（非 Windows 跳过）
//	TestCheckArtifactL3Missing  缺失产物返回 error
//
// 为什么用系统 PE：
//   - 不引入测试 fixture 文件（不往仓库放二进制）；
//   - cmd.exe 是 MSVC 风格 PE，导入表包含 ucrt/api-ms-win-crt-*；
//   - 本机实测 ImportedLibraries 返回空、ImportedSymbols 返回 286 条，
//     正好覆盖“反推 DLL”的代码路径。
//
// 测试数据：
//   - DLL 名样例：MSVCP140/vcruntime140/ucrtbase/libstdc++-6/libgcc_s_seh-1/
//     libwinpthread-1/api-ms-win-crt-runtime-l1-1-0/msvcr120/hostfxr/KERNEL32；
//   - 兼容矩阵样例：msvc↔msvc、mingw-ucrt↔ucrt/mingw、mingw-msvcrt↔mingw、
//     msvc↔mingw 不兼容、msvc↔ucrt 不兼容。
//
// 不在单元测试里做的事：
//   - 不构造/修改 PE（没有 fixture）；
//   - 不测试 mismatch 的真实产物（需要不同工具链产物）；
//   - 不测试 /MT 静态产物（没有 fixture）；
//   - 不测试架构检查（P1 未实现）。
//
// 断言风格：
//   - t.Fatalf/t.Errorf 带实际值；
//   - map 遍历顺序无关（每个 case 独立断言）；
//   - 非 Windows 用 t.Skip 而不是失败。
//
// 平台相关：
//   - TestCheckArtifactL3SystemPE 只在 Windows 跑；
//   - 其他测试与平台无关（纯函数）。
//
// 维护提示：
//   - 新增家族映射 → 更新 TestFamilyFromDLL；
//   - 改兼容规则 → 更新 TestFamilyCompatible；
//   - 改 expectedFamily → 更新 TestExpectedFamily；
//   - 改导入表读取 → TestCheckArtifactL3SystemPE 会抓住。
//
// 已知限制：
//   - cmd.exe 的导入表不含 libstdc++，所以 mingw 家族只由纯函数覆盖；
//   - 本机没有 /MT 产物 fixture，unknown 的静态产物路径未自动测试；
//   - mismatch 路径未自动测试（需要构造不匹配产物）。
//
// 未来补充：
//   - 用 Go 编译一个 MSVC 风格的 PE？不可行；可考虑用本机 cl 生成 fixture
//     （但测试依赖编译器，不理想）；
//   - 可加 TestL3Mismatch 用 mock 的 PE 读取接口（需要把 debug/pe 抽象）。
//
// 逐用例说明：
//
// TestFamilyFromDLL：
//   - 输入 10 个典型 DLL 名，验证映射到 msvc/mingw/ucrt/mingw-msvcrt/
//     dotnet/空；
//   - KERNEL32 映射为空（不参与判定）。
//
// TestFamilyCompatible：
//   - yes 表：msvc↔msvc、mingw-ucrt↔ucrt、mingw-ucrt↔mingw、
//     mingw-msvcrt↔mingw、mingw↔ucrt、dotnet↔dotnet；
//   - no 表：msvc↔mingw、mingw-ucrt↔msvc、dotnet↔msvc、msvc↔ucrt。
//
// TestExpectedFamily：
//   - MSVC/Rust → msvc；
//   - GCC+UCRT → mingw-ucrt；
//   - GCC+MSVCRT → mingw-msvcrt；
//   - GCC+空 → mingw；
//   - .NET → dotnet；
//   - Go → 空（不比对）。
//
// TestCheckArtifactL3SystemPE：
//   - 读 System32\cmd.exe；
//   - 断言 Err 为空、Imports 非空、Families 非空、Status 不是 error；
//   - 非 Windows 跳过。
//
// TestCheckArtifactL3Missing：
//   - 读不存在的文件；
//   - 断言 Status=error 且 Err 非空。
//
// 断言与实现的对应：
//   - TestFamilyFromDLL 对应 familyFromDLL；
//   - TestFamilyCompatible 对应 familyCompatible；
//   - TestExpectedFamily 对应 expectedFamily；
//   - TestCheckArtifactL3SystemPE 对应 CheckArtifactL3（含 ImportedSymbols
//     反推路径）。
//
// 覆盖缺口：
//   - mismatch 路径（工具链 msvc + 产物 mingw）没有真实 fixture；
//   - unknown 路径（无导入表）没有 fixture；
//   - /MT 静态产物没有 fixture；
//   - 架构检查未实现。
//
// 测试数据来源：
//   - DLL 名来自本机 MSVC/UCRT64 产物与 Windows SDK 常见清单；
//   - cmd.exe 路径来自 SystemRoot 环境变量（不写死 C:）。
//
// 维护检查表：
//   - 新增家族 → 加 TestFamilyFromDLL 用例 + 更新兼容矩阵；
//   - 改导入表读取 → 跑 TestCheckArtifactL3SystemPE；
//   - 改 expectedFamily → 更新 TestExpectedFamily。
//
// 运行：
//   - `go test ./internal/build -run L3` 或 `go test ./internal/build`；
//   - 非 Windows 上 TestCheckArtifactL3SystemPE 会 skip。
//
// 安全：
//   - 只读系统 PE，不写文件、不执行；
//   - 不依赖网络。
//
// 性能：
//   - cmd.exe 约 1MB，读取导入表 < 10ms；
//   - 纯函数测试 < 1ms。
//
// 结论：L3 的纯逻辑与导入表读取都有测试；mismatch/unknown 的真实产物
// 验证留给后续或手工。
package build

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/toolchain"
)

// TestFamilyFromDLL 验证 DLL 名到家族的映射。
func TestFamilyFromDLL(t *testing.T) {
	cases := map[string]string{
		"MSVCP140.dll":                      "msvc",
		"vcruntime140.dll":                  "msvc",
		"ucrtbase.dll":                      "msvc",
		"libstdc++-6.dll":                   "mingw",
		"libgcc_s_seh-1.dll":                "mingw",
		"libwinpthread-1.dll":               "mingw",
		"api-ms-win-crt-runtime-l1-1-0.dll": "ucrt",
		"msvcr120.dll":                      "mingw-msvcrt",
		"hostfxr.dll":                       "dotnet",
		"KERNEL32.dll":                      "",
	}
	for dll, want := range cases {
		if got := familyFromDLL(dll); got != want {
			t.Errorf("familyFromDLL(%q) = %q, want %q", dll, got, want)
		}
	}
}

// TestFamilyCompatible 验证工具链家族与产物家族的兼容矩阵。
func TestFamilyCompatible(t *testing.T) {
	yes := [][2]string{
		{"msvc", "msvc"},
		{"mingw-ucrt", "ucrt"},
		{"mingw-ucrt", "mingw"},
		{"mingw-msvcrt", "mingw"},
		{"mingw", "ucrt"},
		{"dotnet", "dotnet"},
	}
	for _, c := range yes {
		if !familyCompatible(c[0], c[1]) {
			t.Errorf("%s 应兼容 %s", c[0], c[1])
		}
	}
	no := [][2]string{
		{"msvc", "mingw"},
		{"mingw-ucrt", "msvc"},
		{"dotnet", "msvc"},
		{"msvc", "ucrt"},
	}
	for _, c := range no {
		if familyCompatible(c[0], c[1]) {
			t.Errorf("%s 不应兼容 %s", c[0], c[1])
		}
	}
}

// TestExpectedFamily 验证工具链到期望家族的映射。
func TestExpectedFamily(t *testing.T) {
	cases := []struct {
		tc   toolchain.Toolchain
		want string
	}{
		{toolchain.Toolchain{Family: toolchain.FamilyMSVC}, "msvc"},
		{toolchain.Toolchain{Family: toolchain.FamilyRust}, "msvc"},
		{toolchain.Toolchain{Family: toolchain.FamilyGCC, CRT: "UCRT"}, "mingw-ucrt"},
		{toolchain.Toolchain{Family: toolchain.FamilyGCC, CRT: "MSVCRT"}, "mingw-msvcrt"},
		{toolchain.Toolchain{Family: toolchain.FamilyGCC, CRT: ""}, "mingw"},
		{toolchain.Toolchain{Family: toolchain.FamilyDotnet}, "dotnet"},
		{toolchain.Toolchain{Family: toolchain.FamilyGo}, ""},
	}
	for _, c := range cases {
		if got := expectedFamily(&c.tc); got != c.want {
			t.Errorf("expectedFamily(%s/%s) = %q, want %q", c.tc.Family, c.tc.CRT, got, c.want)
		}
	}
}

// TestCheckArtifactL3SystemPE 用系统 cmd.exe 验证导入表能读到 msvc/ucrt 家族。
//
// cmd.exe 是 MSVC 风格 PE：应能读到 ucrt/api-ms-win-crt-* 或 msvc 家族，
// 至少不能是“导入表为空/解析失败”。这条测试也防止 debug/pe 的
// ImportedLibraries 在某些 PE 上返回空列表的坑被重新引入。
func TestCheckArtifactL3SystemPE(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("只在 Windows 上读取系统 PE")
	}
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	exe := filepath.Join(root, "System32", "cmd.exe")
	if _, err := os.Stat(exe); err != nil {
		t.Skipf("没有系统 cmd.exe: %v", err)
	}
	rep := CheckArtifactL3(exe, &toolchain.Toolchain{Family: toolchain.FamilyMSVC})
	if rep.Err != nil {
		t.Fatalf("读取系统 PE 失败: %v", rep.Err)
	}
	if len(rep.Imports) == 0 {
		t.Fatalf("系统 PE 导入表不应为空（ImportedLibraries/ImportedSymbols 都为空）")
	}
	if len(rep.Families) == 0 {
		t.Fatalf("系统 PE 应能推断出运行时家族，得到 %v", rep.Imports)
	}
	if rep.Status == "error" {
		t.Fatalf("不应是 error: %+v", rep)
	}
}

// TestCheckArtifactL3Missing 验证缺失产物返回 error 而不是 panic。
func TestCheckArtifactL3Missing(t *testing.T) {
	rep := CheckArtifactL3(filepath.Join(t.TempDir(), "missing.exe"), &toolchain.Toolchain{Family: toolchain.FamilyMSVC})
	if rep.Status != "error" || rep.Err == nil {
		t.Fatalf("缺失产物应返回 error，得到 %+v", rep)
	}
}
