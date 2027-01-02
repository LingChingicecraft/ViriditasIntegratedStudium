// 这个文件是 UI 文案表（最小方案：一个 Go 文件里的常量表）。
//
// 为什么先做文案表而不是 i18n 系统：
//   - 当前只有中文一种语言，没有翻译团队/外部语言包；
//   - 先把散落在 shell.go 里的中文字面量集中到一处，满足“文案不写死在绘制逻辑”；
//   - 以后真要做英文，再把这张表按语言拆两份（或加一层 T(key)），
//     不需要现在引入 JSON/TOML 解析、key 校验、占位符规范、语言切换机制。
//
// 用法：Draw 里只引用这些常量，不直接写中文字符串；需要参数时用下面的小函数
// （例如标签计数），不要把格式化拼进绘制逻辑。
//
// 不翻译/不集中的东西：
//   - VIS、Go、Git、shell 名称、文件路径、错误码、工具链名；
//   - 编译器/工具链的原始输出（外部程序输出，VIS 不翻译）；
//   - 日志事件名（稳定机器接口）。
//
// 命名：str + 区域/用途；新增文案先加常量，再改引用点。
package ui

import "fmt"

// 壳层固定文案。
const (
	// 顶栏品牌与按钮。
	strBrand      = "VIS"
	strTreeToggle = "☰"
	strCommandBtn = "Ctrl+Shift+P 命令"
	strTerminal   = "[终端 ▾]"
	// strClose 是抽屉右上角的关闭符号。
	strClose = "×"

	// 抽屉标题。
	strTreeTitle = "文件树"
	strTabsTitle = "打开的标签"

	// 空态与占位。
	strNoProject       = "尚未打开项目"
	strNoFile          = "尚未打开文件"
	strNoOpenFile      = "未打开文件"
	strNoOpenProject   = "未打开项目"
	strTreePlaceholder = "文件树模型尚未接入"

	// 底部面板。
	strBuildOutput         = "构建输出"
	strProblems            = "问题"
	strCLI                 = "CLI"
	strNoBuildOutput       = "暂无构建输出"
	strNoProblems          = "暂无问题"
	strTerminalPlaceholder = "终端界面尚未接入"

	// 状态栏。
	strStatusNoProject  = "无项目"
	strStatusProjectPre = "项目: "
	strStatusBuild      = "构建"

	// 命令面板。
	strPaletteTitle = "命令"
	strPaletteHint  = "Esc 关闭 · 搜索输入下一组接入"
)

// 命令面板的条目文案。
//
// 顺序必须与 Shell.runPalette 的索引一致；两处都在本包，改顺序时一起改。
// 以后做命令注册表时，这两组会合并成结构体；现在保持最简单。
var paletteStrings = []string{
	"切换文件树",
	"切换打开的标签",
	"切换底部面板",
	"构建输出",
	"问题",
	"CLI / 终端",
}

// tabsCountLabel 生成“打开的标签”按钮文案（[标签 N]）。
//
// 单独一个函数而不是在 Draw 里 fmt.Sprintf：格式属于文案层，以后换英文时
// 只改这里；调用方只传数量。
func tabsCountLabel(n int) string {
	return fmt.Sprintf("[标签 %d]", n)
}

// projectStatus 生成状态栏左侧的项目状态文案。
//
// 无项目时返回“无项目”；有项目时返回“项目: <名>”。与 runtime.Version 的
// 拼接留在 Draw 里，因为版本号不是 UI 文案的一部分。
func projectStatus(opened bool, name string) string {
	if opened {
		return strStatusProjectPre + name
	}
	return strStatusNoProject
}
