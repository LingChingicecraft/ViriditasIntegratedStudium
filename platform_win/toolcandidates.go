package platformwin

// ToolCandidate 是平台层发现的“工具链候选”。
//
// 为什么把“候选”和“已校验的工具链”分开：平台层只负责回答“这台机器的
// 标准位置上有哪些可执行文件”，版本解析、可用性验证、家族归类由主代码
// internal/toolchain 负责。这样 platform_win 不依赖任何业务类型，C5 的
// 平台隔离也不会因为工具链模型而破口。
//
// 字段都保持为纯字符串/切片，不引入 Win32 句柄；非 Windows 桩直接返回空。
type ToolCandidate struct {
	// ID 是稳定短名（例如 go、rust、msvc、ucrt64、mingw64）。
	// 项目根 toolchains.toml 的 toolchain 字段会按这个 ID 或前缀匹配。
	ID string
	// Family 是粗粒度家族：go / rust / dotnet / msvc / gcc。
	Family string
	// Name 是给人看的显示名；内部选择和日志可读性依赖它。
	Name string
	// Exe 是该候选的“主可执行文件”：go.exe、cargo.exe、dotnet.exe、
	// cl.exe 或 gcc.exe。构建适配器按 Family 解释它。
	Exe string
	// BinDirs 是需要加到子进程 PATH 前面的目录（顺序保留）。
	BinDirs []string
	// Env 是该候选需要的固定环境变量（KEY=VALUE），例如 MSYSTEM。
	Env []string
	// Arch / ABI / CRT 是平台提示；版本探测后主代码可以覆盖或补全。
	Arch string
	ABI  string
	CRT  string
	// CXX 是 C++ 驱动（g++.exe / clang++.exe）；C 专用工具链可以为空。
	CXX string
	// Cargo / Rustc 是 Rust 工具链的两个入口；Go / .NET 可为空。
	Cargo string
	Rustc string
	// Linker 是显式链接器（例如 MSVC 的 link.exe），当前只作记录。
	Linker string
	// VCVars 是 MSVC 的 vcvars64.bat；没有它说明只是普通可执行文件候选。
	VCVars string
	// Source 记录发现依据（标准路径 / vswhere / PATH），写入开发记录时有用。
	Source string
}
