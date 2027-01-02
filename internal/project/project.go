// Package project 负责“这是一个什么项目”，以及项目根声明文件的读取。
//
// 设计说明（为什么只做到这个粒度）：
//
//  1. P1 的目标是 F5 最小环：知道项目根、类型、构建入口、目标框架、工具链
//     意图即可构造构建命令。完整解析 Cargo.toml/CMakeLists.txt 的依赖树
//     不是这一阶段的任务，硬做会把项目系统拖成 P2 的 LSP/语法工程。
//
//  2. 识别顺序固定：go.mod → Cargo.toml → CMakeLists.txt → .sln/.csproj。
//     同目录多种声明是合法但少见的情况（例如 CMake 项目里放一个辅助
//     go.mod）；固定顺序让行为可预测，需要显式选择时后续再加项目配置字段。
//
//  3. 项目声明只读。toolchains.toml 由用户维护，VIS 不自动创建/改写；
//     这是“项目配置为主、源码注释为辅”裁定的直接结果。未知字段被 TOML
//     解析器忽略，保证旧文件不会因新版本 VIS 增加字段而解析失败。
//
//  4. 路径解析与平台无关：本包只用 filepath，不出现盘符/注册表/环境变量
//     布局知识；Windows 特有路径留给 platform_win（C5）。
//
//  5. 解析失败要能区分“不是项目”和“项目文件坏了”：前者返回普通错误，
//     后者在读取/解析处包上文件名与原因，便于 CLI/GUI 直接显示。
//
// 各类型的识别依据：
//
//   - Go：go.mod 的 "module " 行 → 项目名；找不到时退回目录名。
//   - Rust：Cargo.toml 的 [package] name → 项目名；工作区（无 name）退回目录名。
//   - CMake：CMakeLists.txt 的 project(<name>) → 项目名；取不到退回目录名。
//   - .NET：优先根目录 *.sln，否则 *.csproj；TFM 从 csproj 的
//     TargetFramework/TargetFrameworks 读取；global.json 的 sdk.version 记录到
//     SDKVersion，供选择器参考（P1 暂不强制使用该版本）。
//
// 识别失败的三种情况：
//   - 找不到任何标记：返回“没有找到项目根”；
//   - 标记存在但读不了（权限/IO）：返回带文件名的读取错误；
//   - 声明文件写坏（TOML/JSON 语法错误）：返回带文件名的解析错误。
//
// 三种情况都不写文件、不改项目。
//
// 查找规则：
//
//   - FindRoot 从起始路径（文件或目录）向上找，直到卷根；标记文件存在即停。
//   - .sln 优先于 .csproj（解决方案是构建入口）；多个时按文件名排序取第一个。
//   - 递归找 csproj 时跳过 bin/obj 与隐藏目录，避免把构建产物里的 csproj 当项目。
//
// 项目根 toolchains.toml 的 P1 schema：
//
//	toolchain = "ucrt64"      # 可选；工具链 ID/前缀/别名，空则由 VIS 自动选
//	exclude = ["msvc"]        # 预留；P1 只读入，构建器暂不据此过滤 PATH
//
// 未知键会被 TOML 解析器忽略；文件不存在不算错误。意图文件路径记录在
// IntentPath，CLI 的 -inspect 会显示它，便于确认“声明有没有被读到”。
//
// 与工具链/构建的关系：
//
//   - 本包只回答“项目是什么、要什么”，不做选择也不执行构建；
//   - internal/toolchain 消费 Kind（映射为家族）与 TargetFramework；
//   - internal/build 消费 Root/Manifest/BuildTarget 构造命令。
//
// F5 最小环需要先知道：项目根在哪、语言/构建系统是什么、目标框架是什么、
// 用户有没有在项目根 toolchains.toml 里声明工具链意图。GUI 布局尚未钉死，
// 因此本包不依赖窗口/编辑器，只用文件系统与必要的最小解析。
//
// 设计边界：
//   - 项目发现是只读的；VIS 不自动写 toolchains.toml（C2 与“项目配置为主”）；
//   - 识别顺序按文件名确定，冲突项目（同目录多种声明）先按 Go→Rust→CMake→.NET
//     的固定优先级；以后若要支持显式选择，再加项目配置文件字段；
//   - Go/Cargo/CMake 只解析到“能定位构建入口”为止，不追求完整语法树。
//
// 明确不做（P1）：
//   - 不解析 go.mod 的 require/replace、Cargo 的依赖、CMake 的 target/link 库；
//   - 不读 .sln 的工程列表（BuildTarget 用 .sln 本身，dotnet build 自己展开）；
//   - 不识别多 TFM 的完整矩阵（只取第一个 TFM）；
//   - 不自动创建 toolchains.toml，也不写任何文件；
//   - 不把“没有项目”当成功（Detect 报错，由调用方决定是否提示）。
package project

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// Kind 是项目类型；Build 适配器按它分派。
//
// 取值与 internal/build 的 commandFor 一一对应；新增类型时必须同时更新
// 两边，否则 Build 会报“不支持的项目类型”。字符串会出现在 CLI 输出和
// 日志里，已有值不要改。
type Kind string

const (
	// KindGo 表示以 go.mod 为根的 Go 模块项目。
	KindGo Kind = "go"
	// KindRust 表示以 Cargo.toml 为根的 Cargo 项目。
	KindRust Kind = "rust"
	// KindDotnet 表示以 .sln/.csproj 为根的 .NET 项目。
	KindDotnet Kind = "dotnet"
	// KindCMake 表示以 CMakeLists.txt 为根的 C/C++ 项目。
	KindCMake Kind = "cmake"
)

// Intent 是项目根 toolchains.toml 里“用户声明”的最小结构。
//
// 约定：项目配置为主，源码注释为辅（《03-核心架构与子系统》§5.7）。
// P1 只读取 toolchain 字段；例外列表/排除项等 schema 在后续实现时扩展，
// 未知字段被 TOML 解析器忽略，保证旧版本文件仍能读。
//
// 示例：
//
//	toolchain = "ucrt64"          # 选 MSYS2 UCRT64 的 GCC
//	exclude = ["msvc"]            # P1 只读入，暂不据此过滤 PATH
//
// 说明：
//   - toolchain 为空/缺省：由 VIS 按项目类型自动选择；
//   - toolchain 写错：Select 会报“没有匹配工具链意图”，并列出已发现 ID；
//   - exclude 是“按项目环境块排除”的占位，真正过滤在 P1 之后实现；
//   - 例外（allowlist）字段尚未定稿，等 L3 报错补充上线时再加。
type Intent struct {
	// Toolchain 是用户希望本项目使用的工具链 ID 或前缀，例如 ucrt64、msvc、
	// dotnet-8。为空表示由 VIS 按项目类型自动选择。
	Toolchain string `toml:"toolchain"`
	// Exclude 预留给“按项目环境块排除目录/可执行文件”的后续实现。
	// P1 先读入以便项目模型不丢字段，但构建器暂不据此过滤 PATH。
	Exclude []string `toml:"exclude"`
	// AllowSupplements 是报错补充的 allowlist（P1，2027-01-02 新增）：
	// 例如 ["LNK2019"] 表示该错误码不显示报错补充。只影响显示，不改原始
	// 输出/退出码；默认空（不抑制任何补充）。源码注释形式的例外仍待后续。
	AllowSupplements []string `toml:"allow_supplements"`
}

// Project 是一次项目识别结果。
//
// 字段全部只读快照：识别之后文件再变化，Project 不会自动跟随；F5 每次
// 构建前会重新 Detect，保证用的是当前文件状态。Root/Manifest/IntentPath
// 都是绝对路径，CLI 输出与诊断跳转可以直接使用。
//
// 字段间的关系：
//   - Kind 决定 BuildTarget/TargetFramework 是否有意义；
//   - Manifest 是触发识别的文件（go.mod/Cargo.toml/CMakeLists.txt/.sln/.csproj）；
//   - BuildTarget 仅 .NET 使用（.sln 或 .csproj 的绝对路径）；
//   - IntentPath 为空表示项目根没有 toolchains.toml。
type Project struct {
	// Root 是项目根目录的绝对路径。
	Root string
	// Kind 是识别出的项目类型。
	Kind Kind
	// Name 是显示/输出名：Go 的模块末段、Cargo 包名、CMake project() 或 .NET 工程名。
	Name string
	// Manifest 是触发识别的声明文件绝对路径。
	Manifest string
	// BuildTarget 是 .NET 的 .sln/.csproj 绝对路径；其他类型为空。
	BuildTarget string
	// TargetFramework 是 .NET 的 TargetFramework（例如 net8.0）；其他类型为空。
	TargetFramework string
	// SDKVersion 是 global.json 里声明的 SDK 版本（若存在）。
	SDKVersion string
	// Intent 是项目根 toolchains.toml 的内容（若存在）。
	Intent Intent
	// IntentPath 是 toolchains.toml 的绝对路径；没有该文件时为空。
	IntentPath string
}

// FindRoot 从 start 向上寻找项目根。
//
// 标记文件：go.mod / Cargo.toml / CMakeLists.txt / *.sln / *.csproj。
// 最多走到卷根；找不到返回错误，让调用方决定是否把 cwd 当普通目录处理。
//
// 细节：
//   - start 可以是目录或文件；文件时先退到所在目录再向上找；
//   - 每一层只做“文件存在性”检查，不读内容，因此很快；
//   - 到卷根（parent == dir）就停止，不会无限循环；
//   - 返回绝对路径，避免调用方拿相对路径去拼 Manifest 时出歧义。
func FindRoot(start string) (string, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", fmt.Errorf("解析项目路径: %w", err)
	}
	// start 可能是某个源文件：先退到它所在目录。
	if st, err := os.Stat(dir); err == nil && !st.IsDir() {
		dir = filepath.Dir(dir)
	}
	for {
		if isProjectRoot(dir) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", fmt.Errorf("没有找到项目根（缺少 go.mod/Cargo.toml/CMakeLists.txt/.sln/.csproj）")
}

// isProjectRoot 判断目录是否含项目标记。
//
// 只检查根目录本层，不递归：子目录里的 go.mod 属于子模块，不应该让外层
// 目录被当成项目根。.sln/.csproj 用 Glob 查根层，避免手写目录遍历。
func isProjectRoot(dir string) bool {
	markers := []string{"go.mod", "Cargo.toml", "CMakeLists.txt"}
	for _, m := range markers {
		if st, err := os.Stat(filepath.Join(dir, m)); err == nil && !st.IsDir() {
			return true
		}
	}
	for _, pattern := range []string{"*.sln", "*.csproj"} {
		matches, _ := filepath.Glob(filepath.Join(dir, pattern))
		if len(matches) > 0 {
			return true
		}
	}
	return false
}

// Detect 在给定路径（目录或文件）上识别项目。
//
// 识别顺序固定：Go → Rust → CMake → .NET。原因：
//   - 顺序稳定让“同目录多种声明”有可预测结果；
//   - Go 先看，是因为 VIS 自身是 Go 项目，体感上先看到 Go 更自然；
//   - .NET 最后看，因为 .sln/.csproj 的 Glob 比单个标记文件稍贵。
//
// 识别成功会顺带读取项目根 toolchains.toml（若存在）。读取失败（TOML
// 语法错误）返回错误，而不是忽略——声明写坏了应该让用户看见。
func Detect(start string) (*Project, error) {
	root, err := FindRoot(start)
	if err != nil {
		return nil, err
	}
	p := &Project{Root: root}

	// 识别顺序固定；冲突项目在注释里说明。Go 先看，是因为 VIS 自身就是 Go 项目，
	// 体感上先看到 Go 更自然；但不影响独立项目。
	if fileExists(filepath.Join(root, "go.mod")) {
		return detectGo(p)
	}
	if fileExists(filepath.Join(root, "Cargo.toml")) {
		return detectRust(p)
	}
	if fileExists(filepath.Join(root, "CMakeLists.txt")) {
		return detectCMake(p)
	}
	if sln, csproj := findDotnetTarget(root); sln != "" || csproj != "" {
		return detectDotnet(p, sln, csproj)
	}
	return nil, fmt.Errorf("在 %s 没有识别到项目类型", root)
}

// detectGo 读取 go.mod 的 module 行并补项目意图。
//
// go.mod 的 module 行是完整模块路径（github.com/.../repo），作为 Name 显示；
// 取不到时退回目录名。只读 module 行，不解析 require/replace——P1 不需要。
func detectGo(p *Project) (*Project, error) {
	manifest := filepath.Join(p.Root, "go.mod")
	data, err := os.ReadFile(manifest)
	if err != nil {
		return nil, fmt.Errorf("读取 go.mod: %w", err)
	}
	p.Kind = KindGo
	p.Manifest = manifest
	p.Name = moduleName(string(data))
	if p.Name == "" {
		p.Name = filepath.Base(p.Root)
	}
	if err := loadIntent(p); err != nil {
		return nil, err
	}
	return p, nil
}

// detectRust 读取 Cargo.toml 的 [package] name；工作区没有 name 时退回目录名。
//
// 只看 [package] 段；[workspace] 没有 name，工作区根项目名用目录名。
func detectRust(p *Project) (*Project, error) {
	manifest := filepath.Join(p.Root, "Cargo.toml")
	data, err := os.ReadFile(manifest)
	if err != nil {
		return nil, fmt.Errorf("读取 Cargo.toml: %w", err)
	}
	p.Kind = KindRust
	p.Manifest = manifest
	p.Name = cargoPackageName(string(data))
	if p.Name == "" {
		p.Name = filepath.Base(p.Root)
	}
	if err := loadIntent(p); err != nil {
		return nil, err
	}
	return p, nil
}

// detectCMake 读取 CMakeLists.txt 的 project() 名；取不到时退回目录名。
//
// project() 可能带多个参数（VERSION/LANGUAGES），只取第一个（项目名）。
func detectCMake(p *Project) (*Project, error) {
	manifest := filepath.Join(p.Root, "CMakeLists.txt")
	data, err := os.ReadFile(manifest)
	if err != nil {
		return nil, fmt.Errorf("读取 CMakeLists.txt: %w", err)
	}
	p.Kind = KindCMake
	p.Manifest = manifest
	p.Name = cmakeProjectName(string(data))
	if p.Name == "" {
		p.Name = filepath.Base(p.Root)
	}
	if err := loadIntent(p); err != nil {
		return nil, err
	}
	return p, nil
}

// detectDotnet 识别 .NET 目标（优先 .sln，否则 csproj），并读取 TFM/global.json。
//
// 细节：
//   - BuildTarget：有 .sln 用 .sln，否则用 .csproj；Build 的 dotnet build
//     两者都接受；
//   - Name：BuildTarget 的文件名去掉扩展名（解决方案名或工程名）；
//   - TargetFramework：从 csproj 读；sln 场景用递归找到的第一个 csproj 作为
//     参考（P1 只支持单 TFM；多 TFM 取第一个，完整构建矩阵留待后续）；
//   - SDKVersion：global.json 的 sdk.version；文件不存在不算错误，
//     解析失败才算错误（声明写坏要能看见）。
func detectDotnet(p *Project, sln, csproj string) (*Project, error) {
	// 有 .sln 就把它作为构建目标；没有就用 csproj。
	p.Kind = KindDotnet
	if sln != "" {
		p.BuildTarget = sln
	} else {
		p.BuildTarget = csproj
	}
	p.Manifest = p.BuildTarget
	p.Name = strings.TrimSuffix(filepath.Base(p.BuildTarget), filepath.Ext(p.BuildTarget))

	// TFM 从 csproj 读；sln 场景用同目录/递归找到的第一个 csproj 作为参考。
	tfmSource := csproj
	if tfmSource == "" && sln != "" {
		tfmSource = findFirstCSProj(filepath.Dir(sln))
	}
	if tfmSource != "" {
		if tfm := readTargetFramework(tfmSource); tfm != "" {
			p.TargetFramework = tfm
		}
	}
	if gv, err := readGlobalJSON(p.Root); err == nil {
		p.SDKVersion = gv
	} else if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err := loadIntent(p); err != nil {
		return nil, err
	}
	return p, nil
}

// loadIntent 读取项目根 toolchains.toml；不存在不算错误。
//
// 解析失败返回带路径的错误：用户需要知道是哪个文件、哪一行写坏了。
// 文件存在但为空是合法的（全部字段取默认值）。
func loadIntent(p *Project) error {
	path := filepath.Join(p.Root, "toolchains.toml")
	if !fileExists(path) {
		return nil
	}
	var intent Intent
	if _, err := toml.DecodeFile(path, &intent); err != nil {
		return fmt.Errorf("解析 %s: %w", path, err)
	}
	p.Intent = intent
	p.IntentPath = path
	return nil
}

// moduleName 从 go.mod 的 module 行取模块名。
//
// 只找行首（TrimSpace 后）以 "module " 开头的行；返回完整模块路径，
// 包括末尾版本后缀（go.mod 的 module 行一般不带后缀）。找不到返回空串，
// 由调用方退回目录名。
func moduleName(goMod string) string {
	for _, line := range strings.Split(goMod, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module "))
		}
	}
	return ""
}

// cargoPackageName 从 Cargo.toml 的 [package] 段取 name。
//
// 只认 [package] 段内的 name；[workspace]/[dependencies] 里的 name 不算。
// 用简单的逐行扫描而不是完整 TOML 解析：Cargo.toml 可能含复杂表达式，
// P1 只需要包名，逐行扫描足够且不引入额外解析失败面。
func cargoPackageName(tomlText string) string {
	inPackage := false
	for _, line := range strings.Split(tomlText, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "[") {
			inPackage = trim == "[package]"
			continue
		}
		if !inPackage {
			continue
		}
		if strings.HasPrefix(trim, "name") {
			parts := strings.SplitN(trim, "=", 2)
			if len(parts) == 2 {
				return strings.Trim(strings.TrimSpace(parts[1]), `"'`)
			}
		}
	}
	return ""
}

// cmakeProjectName 从 CMakeLists.txt 的 project(...) 取第一个参数。
//
// 支持行首任意空白（(?m)），大小写不敏感（(?i)）；只取第一个参数，
// 忽略 VERSION/LANGUAGES 等后续参数。取不到返回空串，由调用方退回目录名。
func cmakeProjectName(cmakeText string) string {
	re := regexp.MustCompile(`(?im)^\s*project\s*\(\s*([A-Za-z0-9_.+-]+)`)
	m := re.FindStringSubmatch(cmakeText)
	if len(m) == 2 {
		return m[1]
	}
	return ""
}

// findDotnetTarget 返回根目录下第一个 .sln 和 .csproj（按文件名排序）。
//
// 两者都取排序后的第一个，保证多次识别结果稳定；csproj 为空时递归查找
// （解决方案可能在子目录里放工程）。找不到返回空串，由 Detect 判断。
func findDotnetTarget(root string) (string, string) {
	var sln, csproj string
	if ms, _ := filepath.Glob(filepath.Join(root, "*.sln")); len(ms) > 0 {
		sort.Strings(ms)
		sln = ms[0]
	}
	if ms, _ := filepath.Glob(filepath.Join(root, "*.csproj")); len(ms) > 0 {
		sort.Strings(ms)
		csproj = ms[0]
	}
	if csproj == "" {
		csproj = findFirstCSProj(root)
	}
	return sln, csproj
}

// findFirstCSProj 递归找第一个 csproj，跳过 bin/obj。
//
// 用 WalkDir + SkipAll：找到即停，不遍历整棵树；跳过 bin/obj/隐藏目录，
// 避免把构建产物或工具目录里的 csproj 当项目文件。
func findFirstCSProj(root string) string {
	var found string
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := strings.ToLower(d.Name())
			if name == "bin" || name == "obj" || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.EqualFold(filepath.Ext(d.Name()), ".csproj") {
			found = path
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// readTargetFramework 从 csproj 读取 TargetFramework / TargetFrameworks 的第一个 TFM。
//
// 先找单值 TargetFramework，再找多值 TargetFrameworks（分号分隔取第一个）；
// 都没有返回空串。用 (?s) 让 . 匹配换行，兼容 XML 跨行写法。P1 只支持
// 单 TFM 构建；多 TFM 的完整矩阵留给后续。
func readTargetFramework(csproj string) string {
	data, err := os.ReadFile(csproj)
	if err != nil {
		return ""
	}
	text := string(data)
	for _, tag := range []string{"TargetFramework", "TargetFrameworks"} {
		re := regexp.MustCompile(`(?s)<` + tag + `>\s*([^<]+?)\s*</` + tag + `>`)
		if m := re.FindStringSubmatch(text); len(m) == 2 {
			// TargetFrameworks 用分号分隔；P1 取第一个（后续可按构建矩阵展开）。
			return strings.TrimSpace(strings.Split(m[1], ";")[0])
		}
	}
	return ""
}

// readGlobalJSON 读取 global.json 的 sdk.version；文件不存在返回 os.ErrNotExist。
//
// 只解析 sdk.version，忽略 rollForward 等其它字段；JSON 语法错误返回带路径
// 的错误，让 Detect 把“声明写坏”报给用户。文件不存在是正常情况（没有
// global.json 的项目用机器默认 SDK）。
func readGlobalJSON(root string) (string, error) {
	path := filepath.Join(root, "global.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var v struct {
		SDK struct {
			Version string `json:"version"`
		} `json:"sdk"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return "", fmt.Errorf("解析 %s: %w", path, err)
	}
	return v.SDK.Version, nil
}

// fileExists 判断路径存在且不是目录。
//
// 项目标记文件必须是文件：同名目录（例如误建的 go.mod 目录）不算项目。
// 不跟随符号链接的判断交给 os.Stat（它会解析链接）。
func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
