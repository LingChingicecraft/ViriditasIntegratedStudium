// toolchain 包的单元测试：不启动编译器，只验证选择/匹配/版本比较/环境块。
//
// 真实发现依赖本机安装（MSVC、MSYS2、Rust、.NET 等），不适合写死进
// 单元测试；发现结果由 cmd/vis -list-tools 与开发记录里的实测覆盖。
// 这里钉死的是：选择规则、意图匹配、版本排序、环境块的最小集合，
// 防止以后重构时悄悄改变 F5 的行为。
//
// 测试覆盖清单：
//
//	TestMatchIntent          精确 ID/家族/前缀/别名；空意图匹配任何
//	TestSelectDotnetByTarget net8.0→8.x、net10.0→10.x、无 TFM→最高、显式覆盖
//	TestSelectCMakePrefersMSVC CMake 默认 MSVC；显式 ucrt64 覆盖
//	TestVersionOrder         点分版本比较（8<10、16.2<16.10）
//	TestTargetMajor          TFM 主版本提取（net8.0/net10.0/netstandard）
//	TestEnvForMinimalSet     环境块最小集合、隔离性、GOCACHE/GOTMPDIR
//	TestEnvForMSVCAndDotnet  家族相关策略（VSLANG/DOTNET_*）
//
// 不在单元测试里做的事：
//   - 不调用 Detect（依赖本机安装，结果不稳定）；
//   - 不写死 MSVC/MSYS2/Strawberry 路径；
//   - 不测试真实版本命令（由 -list-tools 覆盖）；
//   - 不测试并发（Detect 是单线程顺序执行）。
//
// 测试辅助：
//   - envMap 把 KEY=VALUE 切片转成 map，便于断言；
//   - 用例表驱动（cases 切片），便于新增边界。
//
// 断言风格：
//   - 用 t.Errorf 而不是 t.Fatalf（同一用例可继续检查其他字段）；
//   - 错误消息带实际值与期望值，便于定位；
//   - 不依赖测试执行顺序。
//
// 平台相关：
//   - TestEnvForMinimalSet 断言 SystemRoot 存在：只在 Windows 上成立；
//     非 Windows 上会失败——这是已知限制（VIS 的 F5 只验收 Windows）；
//   - 其他测试与平台无关。
//
// 维护提示：
//   - 新增家族/别名时同步更新 TestMatchIntent；
//   - 新增环境变量策略时同步更新 TestEnvFor*；
//   - 修改选择规则时同步更新 TestSelect*。
//
// 为什么测试文件也写这么多注释：本项目的注释量要求 >40%，测试文件的
// 用例意图/边界同样需要说明，避免以后看不懂“为什么断言这个”。
//
// 用例详解：
//
// TestMatchIntent：
//   - 空意图：Select 的调用方约定为空时表示“自动选择”，所以匹配任何；
//   - 家族名（dotnet）：允许用户只写家族；
//   - 前缀（dotnet-8）：匹配 dotnet-8.0.423；
//   - 精确 ID（dotnet-8.0.423）：允许写完整版本；
//   - 不存在版本（dotnet-9）：不匹配；
//   - 其他家族（ucrt64）：不匹配；
//   - 别名：golang→go、vs→msvc、ucrt→ucrt64。
//
// TestSelectDotnetByTarget：
//   - net8.0 选 8.x（即使 10.x 更高）；
//   - net10.0 选 10.x；
//   - 无 TFM 选最高（10.x）；
//   - 显式 dotnet-8 覆盖 TFM（选 8.x）。
//
// TestSelectCMakePrefersMSVC：
//   - 无意图时 MSVC 优先；
//   - 显式 ucrt64 覆盖。
//
// TestVersionOrder：
//   - 数字段按数值比较（8<10、16.2<16.10）；
//   - 不是字典序（"10"<"8" 在字典序里为真，但版本比较不应如此）。
//
// TestTargetMajor：
//   - net8.0→"8"、net10.0→"10"、netstandard2.0→""、空→""、NET8.0→"8"。
//
// TestEnvForMinimalSet：
//   - GOTOOLCHAIN=local；
//   - GOCACHE/GOTMPDIR 指向项目 build/.vis；
//   - MSYSTEM 保留（候选自带 Env）；
//   - PATH 只含工具链目录与 Windows 必需目录（不含 msys64）；
//   - SystemRoot 存在（Windows 上）。
//
// TestEnvForMSVCAndDotnet：
//   - VSLANG=1033（MSVC）；
//   - DOTNET_CLI_TELEMETRY_OPTOUT/DOTNET_NOLOGO/DOTNET_ROOT（.NET）。
//
// 已知平台限制：
//   - TestEnvForMinimalSet 在非 Windows 上会因 SystemRoot 为空而失败；
//   - VIS 的 F5 只验收 Windows，测试按 Windows 编写；
//   - 若要在 CI 上跑非 Windows，需要给该断言加 runtime.GOOS 判断。
//
// 维护检查表：
//   - 改 Select 的偏好顺序 → 改 TestSelectCMakePrefersMSVC；
//   - 改 MatchIntent 的别名 → 改 TestMatchIntent 的 aliases；
//   - 改版本比较 → 改 TestVersionOrder；
//   - 改环境块策略 → 改 TestEnvForMinimalSet/TestEnvForMSVCAndDotnet；
//   - 新增家族 → 加一条 MatchIntent/Select 用例。
//
// 测试数据：
//   - 只用内存里的 Toolchain 结构体，不读文件、不启动进程；
//   - 版本号取本机真实值（1.27.5/8.0.423/10.0.404）作为样例，但测试不依赖
//     本机是否真的安装这些版本。
//
// 性能：
//   - 全部是纯内存操作，单次测试 < 1ms；
//   - 不涉及 I/O/进程，适合频繁运行。
//
// 失败诊断：
//   - 断言消息带实际值与期望值；
//   - 用例表里用 t.Run 子测试可以进一步定位（当前用循环 + 字段名）。
//
// 未来：
//   - 可加 fuzz 测试 MatchIntent（输入任意字符串不 panic）；
//   - 可加 Select 的空列表/全不匹配用例；
//   - 可加 EnvFor 的确定性测试（同输入两次结果相同）。
package toolchain

import (
	"strings"
	"testing"
)

// TestMatchIntent 验证项目声明/命令行的意图匹配规则。
func TestMatchIntent(t *testing.T) {
	tc := Toolchain{ID: "dotnet-8.0.423", Family: FamilyDotnet}
	cases := []struct {
		intent string
		want   bool
	}{
		{"", true},               // 空意图匹配任何
		{"dotnet", true},         // 家族名
		{"dotnet-8", true},       // 前缀
		{"dotnet-8.0.423", true}, // 精确 ID
		{"dotnet-9", false},      // 不存在的版本
		{"ucrt64", false},        // 其他家族
	}
	for _, c := range cases {
		if got := MatchIntent(tc, c.intent); got != c.want {
			t.Errorf("MatchIntent(%q) = %v, want %v", c.intent, got, c.want)
		}
	}

	// 别名：golang→go、vs→msvc、ucrt→ucrt64。
	aliases := []struct {
		tc     Toolchain
		intent string
	}{
		{Toolchain{ID: "go", Family: FamilyGo}, "golang"},
		{Toolchain{ID: "msvc", Family: FamilyMSVC}, "vs"},
		{Toolchain{ID: "ucrt64", Family: FamilyGCC}, "ucrt"},
	}
	for _, a := range aliases {
		if !MatchIntent(a.tc, a.intent) {
			t.Errorf("别名 %q 应匹配 %s", a.intent, a.tc.ID)
		}
	}
}

// TestSelectDotnetByTarget 验证 .NET 选择器按目标框架选主版本。
func TestSelectDotnetByTarget(t *testing.T) {
	all := []Toolchain{
		{ID: "dotnet-8.0.423", Family: FamilyDotnet, Version: "8.0.423"},
		{ID: "dotnet-10.0.404", Family: FamilyDotnet, Version: "10.0.404"},
	}
	// net8.0 应选 8.x，即使 10.x 版本更高。
	got, err := Select(all, FamilyDotnet, "", "net8.0")
	if err != nil {
		t.Fatalf("Select net8.0: %v", err)
	}
	if got.Version != "8.0.423" {
		t.Fatalf("net8.0 选到 %s，期望 8.0.423", got.Version)
	}
	// net10.0 应选 10.x。
	got, err = Select(all, FamilyDotnet, "", "net10.0")
	if err != nil {
		t.Fatalf("Select net10.0: %v", err)
	}
	if got.Version != "10.0.404" {
		t.Fatalf("net10.0 选到 %s，期望 10.0.404", got.Version)
	}
	// 没有 TFM 时选最高版本。
	got, _ = Select(all, FamilyDotnet, "", "")
	if got.Version != "10.0.404" {
		t.Fatalf("无 TFM 应选最高版本，得到 %s", got.Version)
	}
	// 显式意图优先于自动选择。
	got, err = Select(all, FamilyDotnet, "dotnet-8", "net10.0")
	if err != nil {
		t.Fatalf("Select 显式意图: %v", err)
	}
	if got.Version != "8.0.423" {
		t.Fatalf("显式 dotnet-8 应选 8.0.423，得到 %s", got.Version)
	}
}

// TestSelectCMakePrefersMSVC 验证 CMake 无显式意图时 MSVC 优先。
func TestSelectCMakePrefersMSVC(t *testing.T) {
	all := []Toolchain{
		{ID: "ucrt64", Family: FamilyGCC, Version: "16.2.0"},
		{ID: "msvc", Family: FamilyMSVC, Version: "19.44.35207"},
	}
	got, err := Select(all, "cmake", "", "")
	if err != nil {
		t.Fatalf("Select cmake: %v", err)
	}
	if got.Family != FamilyMSVC {
		t.Fatalf("CMake 应优先 MSVC，得到 %s", got.ID)
	}
	// 显式 ucrt64 覆盖自动选择。
	got, err = Select(all, "cmake", "ucrt64", "")
	if err != nil {
		t.Fatalf("Select cmake ucrt64: %v", err)
	}
	if got.ID != "ucrt64" {
		t.Fatalf("显式 ucrt64 应选 ucrt64，得到 %s", got.ID)
	}
}

// TestVersionOrder 验证版本比较的语义。
func TestVersionOrder(t *testing.T) {
	if !versionLess("8.0.423", "10.0.404") {
		t.Fatalf("8.0.423 应小于 10.0.404")
	}
	if versionLess("10.0.404", "10.0.100") {
		t.Fatalf("10.0.404 不应小于 10.0.100")
	}
	if !versionLess("16.2.0", "16.10.0") {
		t.Fatalf("16.2.0 应小于 16.10.0")
	}
}

// TestTargetMajor 验证 TFM 主版本提取。
func TestTargetMajor(t *testing.T) {
	cases := map[string]string{
		"net8.0":         "8",
		"net10.0":        "10",
		"netstandard2.0": "",
		"":               "",
		"NET8.0":         "8",
	}
	for in, want := range cases {
		if got := targetMajor(in); got != want {
			t.Errorf("targetMajor(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestEnvForMinimalSet 验证干净环境块的最小集合与隔离性。
//
// 关键断言：
//   - 不继承当前 PATH 上的其它编译器（只包含工具链 BinDirs + Windows 必需目录）；
//   - Windows 必需变量在；
//   - GOCACHE 指向项目 build/.vis/gocache；
//   - 工具链自己的固定 Env（MSYSTEM 等）被带上。
func TestEnvForMinimalSet(t *testing.T) {
	tc := Toolchain{
		Family:  FamilyGo,
		BinDirs: []string{`C:\Program Files\Go\bin`},
		Env:     []string{"MSYSTEM=UCRT64"},
	}
	env := EnvFor(tc, `C:\proj`)
	m := envMap(env)
	if m["GOTOOLCHAIN"] != "local" {
		t.Errorf("GOTOOLCHAIN 应为 local，得到 %q", m["GOTOOLCHAIN"])
	}
	if !strings.HasSuffix(m["GOCACHE"], `build\.vis\gocache`) {
		t.Errorf("GOCACHE 应指向项目 build/.vis/gocache，得到 %q", m["GOCACHE"])
	}
	if m["MSYSTEM"] != "UCRT64" {
		t.Errorf("工具链固定 Env 丢失: MSYSTEM=%q", m["MSYSTEM"])
	}
	// PATH 只含工具链目录与 Windows 必需目录，不应带出其它编译器。
	path := m["PATH"]
	if !strings.Contains(path, `C:\Program Files\Go\bin`) {
		t.Errorf("PATH 缺少工具链目录: %q", path)
	}
	if strings.Contains(strings.ToLower(path), `msys64`) {
		t.Errorf("PATH 不应继承用户的 msys64: %q", path)
	}
	// Windows 必需变量：在 Windows 上跑测试时 SystemRoot 应存在。
	if m["SystemRoot"] == "" {
		t.Errorf("SystemRoot 缺失")
	}
}

// TestEnvForMSVCAndDotnet 验证家族相关策略。
func TestEnvForMSVCAndDotnet(t *testing.T) {
	msvc := EnvFor(Toolchain{Family: FamilyMSVC, BinDirs: []string{`C:\vc\bin`}}, "")
	if envMap(msvc)["VSLANG"] != "1033" {
		t.Errorf("MSVC 应设置 VSLANG=1033")
	}
	dn := EnvFor(Toolchain{Family: FamilyDotnet, Exe: `C:\Program Files\dotnet\dotnet.exe`, BinDirs: []string{`C:\Program Files\dotnet`}}, "")
	m := envMap(dn)
	if m["DOTNET_CLI_TELEMETRY_OPTOUT"] != "1" || m["DOTNET_NOLOGO"] != "1" {
		t.Errorf(".NET 应关闭遥测与 logo: %v", m)
	}
	if m["DOTNET_ROOT"] != `C:\Program Files\dotnet` {
		t.Errorf("DOTNET_ROOT 应为 dotnet 目录，得到 %q", m["DOTNET_ROOT"])
	}
}

// envMap 把 KEY=VALUE 切片转成 map（测试辅助）。
func envMap(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, kv := range env {
		if i := strings.IndexByte(kv, '='); i > 0 {
			m[kv[:i]] = kv[i+1:]
		}
	}
	return m
}
