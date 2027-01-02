// Shell 是 VIS 的第一版 GUI 壳层。
//
// 这一版刻意做成“能看、能开关、能点”的壳，而不是把文件树/编辑器/终端
// 的所有功能一次塞进去：
//   - 顶栏：品牌、项目/分支占位、文件树按钮、打开的标签文本按钮（[标签 N]）、
//     命令面板按钮、终端按钮；
//   - 左区：文件树抽屉（默认开）+ 打开的标签抽屉（默认关），各自独立；
//   - 底部：构建输出/问题/CLI 三个标签，默认关；
//   - 状态栏：无项目/项目名 + Go 版本 + 构建/问题入口；
//   - 命令面板：壳级列表（可开/关/点），搜索输入留到下一组；
//   - 编辑器/抽屉内容用空态占位，等待 filetree/editor/terminal 接入。
//
// 布局规则（《07》§2/§3，2027-01-02 修订）：
//   - 文件树和打开的标签都是推挤式抽屉，可同时打开；
//   - 合计宽度不超过“窗口宽-320px”，编辑器至少 320px；窄窗口不自动收起；
//   - 默认文件树开、标签关、底部关；不做横向标签条；不写设置文件。
//
// 输入策略：
//   - Ctrl+B 文件树；Ctrl+Shift+B 打开的标签；Ctrl+`/Ctrl+J 底部面板；
//   - Ctrl+Shift+P 命令面板；Esc 只关闭浮层；
//   - 鼠标点击顶栏/抽屉头/底部标签/状态栏按钮；悬停高亮；
//   - 不处理滚动/文本输入；这些属于文件树/编辑器/下一组 UI。
//
// 坐标：P1 使用像素坐标；Windows 上 SDL 窗口坐标=像素（A6 实测），所以鼠标
// 事件坐标可直接用。非 Windows 的 DPI 归一化以后再补。
//
// 渲染约定：Shell.Draw 负责 Begin→所有矩形/文字→text.Commit→renderer.Flush；
// 引擎只负责清屏/快照/Swap。命令面板打开时用半透明 scrim 盖住底层。
//
// 可测试性：layout/hit/click 都是纯函数/状态机，不需要 GL；单测在 shell_test.go。
//
// ==========================================================================
// 壳层设计说明（2027-01-02，布局定案后的第一版实现）
// ==========================================================================
//
// 1. 为什么先做“壳”而不是先接文件树
//
//	文件树/编辑器/终端都有自己的模型与数据生命周期；壳层先落地，可以先把
//	顶栏、抽屉、底部面板、状态栏的几何、颜色、字体、命中区、快捷键和不写
//	设置的纪律固定。后续模型接进来时，只替换空态文本与列表绘制，不改布局。
//
// 2. 组件树
//
//	Shell
//	  ├── topBar（顶栏）
//	  │     ├── brand / project / branch
//	  │     ├── file-tree toggle
//	  │     ├── open-tabs toggle（文本 [标签 N]）
//	  │     ├── command button
//	  │     └── terminal button
//	  ├── tree drawer（左外，默认开）
//	  ├── tabs drawer（左内，默认关）
//	  ├── editor surface（空态占位）
//	  ├── bottom panel（构建输出/问题/CLI，默认关）
//	  ├── status bar（状态 + 构建/问题入口）
//	  └── command palette（壳级浮层）
//
// 3. 几何契约（像素）
//
//	顶栏高 56；状态栏高 40（字体 24px 后整体加高）。
//	左抽屉默认：文件树 320、打开的标签 240；每个抽屉最小 160（可行时）。
//	两抽屉合计 width ≤ 窗口宽 - 320（编辑器最小宽 320）。
//	底部面板默认高 220，最小 160；并给编辑区留至少 160 高。
//	底部面板横跨整个窗口宽度（在左抽屉和编辑器下方）。
//	窄窗口：不自动关闭抽屉；只按比例压缩两个左抽屉的宽度。
//	如果窗口窄到连 maxLeft 都 <= 0，两个抽屉都会变成 0（无法同时满足；
//	这是物理下界，不是“按状态自动收起”）。
//
//	为什么要合计约束而不是各自 40%：两个抽屉都开时，各自 40% 可占 80%，
//	编辑器只剩 20%，违反编辑区最小 320。07 的修订就是这个原因。
//
// 4. 顶栏坐标（当前固定布局）
//
//	brand x=16；project x=72；branch x=184。
//	file-tree toggle x=330，w=48；tabs toggle x=388，w=118；
//	command x=392，w=186；terminal 右对齐 w=88、右距 16。
//	这些坐标在 960/800 宽下不重叠；更窄时顶栏不换行（P1 限制）。
//	占位：project 默认 “未打开项目”，branch 固定 “main”（Git 接入前占位）。
//
// 5. 抽屉
//
//	左外 = 文件树；左内 = 打开的标签（贴近编辑器）。
//	文件树关闭时，标签自然贴到最左；标签关闭时文件树不动。
//	抽屉头：标题左对齐 + 右上 ×；标题区高 44；正文为空态或列表。
//	文件树空态：未打开项目时“尚未打开项目”；项目打开时“文件树模型尚未接入”。
//	标签空态：无打开的标签时“尚未打开文件”。
//	顶栏 [标签 N] 的 N = len(Tabs)；当前壳阶段没有 editor，所以是 0。
//
// 6. 底部面板
//
//	三个标签：构建输出（TabBuild）/ 问题（TabProblems）/ CLI（TabCLI）。
//	默认关闭；点顶栏 [终端 ▾] 或在状态栏点构建/问题，打开并选对应页。
//	内容暂时是空态：“暂无构建输出”“暂无问题”“终端界面尚未接入”。
//	为什么先放 CLI 空态：顶栏终端入口必须是一级的（07 规则 4）；壳阶段给
//	一个真实可点的入口，G2 的 cvt/PTY 接线留到下一组，不假装终端已实现。
//
// 7. 状态栏
//
//	左：无项目 或 “项目: <name>” + “ · runtime.Version()”。
//	右：构建/问题两个入口；点它们打开底部面板并选页。
//	为什么显示 Go 版本：和 07 的示例一致；不是业务数据，是运行时诊断。
//
// 8. 命令面板（壳级）
//
//	当前是“可开、可关、可点、可执行”的列表，共 6 项：
//	  切换文件树 / 切换打开的标签 / 切换底部面板 / 构建输出 / 问题 / CLI。
//	没有文本输入、没有模糊匹配、没有键盘上下选择——这些是下一组 UI 设计。
//	为什么现在就做：顶栏命令按钮不能是死按钮；先让入口和命令执行闭环成立。
//	打开：Ctrl+Shift+P 或点顶栏按钮；关闭：Esc、点背景、点任一项后自动关。
//	模态：面板打开时，底层顶栏/抽屉的点击不穿透（hitAt 返回 backdrop）。
//
// 9. 快捷键
//
//	Ctrl+B           文件树开/关
//	Ctrl+Shift+B     打开的标签开/关
//	Ctrl+` / Ctrl+J  底部面板开/关（07 定案备用 Ctrl+J）
//	Ctrl+Shift+P     命令面板开/关
//	Esc              关闭浮层（仅命令面板；不关闭抽屉，07 §3.5）
//	按住不放（Repeat）忽略；避免 Ctrl+B 按住时抽屉反复翻转。
//
// 10. 输入处理
//
//   - 鼠标移动：只更新 Hover；值变化才让 engine 重绘。
//   - 鼠标左键按下：hitAt → click → 状态变化；返回 true 让 engine 重绘。
//   - 鼠标松开：不处理（按钮在按下时触发，P1 不做按住拖动）。
//   - 键盘：只在主线程事件循环（noteEvent）处理；不处理输入法/文本。
//   - 事件观察者（watchEvent）不处理输入：它和主循环都会收到同一事件，
//     若两边都处理会双触发快捷键；输入只在 noteEvent 里处理。
//
// 11. 命中与状态
//
//	hitID 是一组稳定枚举：顶栏/抽屉关闭/底部标签/状态栏/面板项。
//	hitAt 的优先级：命令面板打开时只有面板项和背景；否则按布局命中区。
//	当前用 map[hitID]rectf 遍历；这些矩形在 P1 不重叠。若未来出现重叠，
//	应改成有序 slice 并固定优先级，而不是依赖 map 的随机遍历顺序。
//	Hover 只在变化时更新，避免鼠标移动导致每帧重绘。
//
// 12. 绘制顺序（Shell.Draw）
//
//	renderer.Begin
//	  → 清屏色块（整窗 ColorBG）
//	  → 顶栏 + 分隔线 + 顶栏文字/按钮
//	  → 编辑器空态
//	  → 文件树抽屉（如果开）
//	  → 打开的标签抽屉（如果开）
//	  → 底部面板（如果开）
//	  → 状态栏
//	  → 命令面板 scrim/面板（如果开）
//	  → text.Commit
//	  → renderer.Flush
//
//	为什么抽屉在编辑器之后画：抽屉会盖住编辑器左区（推挤式布局下两者不重叠，
//	但绘制顺序仍按“从底到顶”写，便于以后加边框/阴影）。
//	为什么 state 栏最后：它永远在底部，且不能被抽屉覆盖。
//	为什么命令面板最后：它是模态浮层，scrim 必须盖住一切。
//
// 13. 视觉 token
//
//	颜色/字体在 theme.go。壳层只引用 token，不写裸色值（除了透明通道/边框
//	线宽这种几何量）。深色底 #161A24；强调色深电蓝 #2B6BFF；文字 E6EAF2；
//	次要文字 98A3B3；dirty F2B84B；danger F07178。
//	字体：Sans（Windows 解析 Segoe UI）、Consolas（等宽）；CJK 由 app 注册
//	的 msyh/simhei fallback 处理。字号 13/12。
//
// 14. 为什么按钮/标签都用文字
//
//	顶栏文件的 [☰] 是唯一符号按钮；纵向标签明确用文本 [标签 N]（用户确认），
//	不做图标栏、不做自绘图标。等视觉规范稳定后再讨论图标。
//
// 15. 未实现/下一组
//
//   - 文件树数据、编辑器文本/行号/光标、终端内容；
//   - 编程式滚动、列表虚拟化、长文本省略；
//   - 文本输入/IME（命令面板搜索、编辑器）；
//   - 键盘焦点环/ Tab 焦点遍历、按钮按下的视觉态；
//   - 菜单/下拉、工具提示、右键菜单；
//   - 主题切换、字体大小设置；
//   - DPI 文字缩放（当前 Windows 实测点=像素）。
//
// 16. 测试
//
//	shell_test.go 只测纯状态/布局/命中/点击；不依赖 SDL/GL/字体。
//	真实渲染由 `bin\vis.exe -smoke 2` 和开发记录覆盖。输入法/键盘/DPI 不能
//	在纯单测里证明，留待后续探针/人工验收，不写“假 PASS”。
//
// 17. 与探针/宪法的关系
//
//   - C1：UI/渲染/文本适配全部纯 Go，无 cgo；
//   - C2：布局状态只在内存；不写设置文件；日志仍只写自身 data/logs；
//   - C4：文本用 go-glyph，不自研整形/图集；
//   - C5：本文件不引入 Win32 知识；
//   - C6：D1/C1/G2/A6 已为批渲染/文本/终端/坐标提供探针背书。
//
// 18. 为什么 shell.go 这么长还保留
//
//	壳层是之后所有 UI 的公共入口；拆成 layout/draw/input 多文件会在 P1 增加
//	文件跳转成本。等控件层（按钮/列表/标签）稳定后再按关注点拆分；现在一行
//	内的注释比跨文件导航更适合单作者维护。
//
// 19. 默认值与用户选择
//
//   - 文件树默认开、标签默认关、底部默认关：来自 2027-01-02 用户确认；
//   - 顶栏分支先占位 main：用户确认“先占位”，Git 接入前不显示真实分支；
//   - 纵向标签按钮用文本 [标签 N]：用户确认“用文本”；
//   - 深色底 #161A24、深电蓝强调色：用户确认；
//   - 第一版不做横向标签：用户确认；
//   - 不能在一个壳版本里悄悄加横向标签/自动收起/自动打开标签抽屉。
//
// 20. 数据/权限边界
//
//   - Shell 不读写文件、不访问注册表/环境变量；
//   - Tabs/ProjectName/ProjectOpened 目前都是内存状态，默认空；
//   - 真实文件树/编辑器以后提供数据，本包只负责显示；
//   - 布局状态不持久化（P1），所以应用重启后回默认状态；
//   - 不记录日志；日志属于 app/engine，避免 UI 事件刷崩溃日志。
//
// 21. 可访问性/输入（P1 现状）
//
//   - 键盘快捷键可用；没有 Tab 焦点遍历、没有焦点环；
//   - 命令面板不能用键盘上下/回车，仅鼠标点击；
//   - 没有屏幕阅读器/高对比度适配；
//   - 没有 IME 文本输入（没有编辑器/搜索框）；
//   - 这些不是“做完”——只是壳阶段的可接受缺口，后续 UI 组补齐。
//
// 22. 视觉验收要点
//
//   - 顶栏：VIS（强调色）、项目/分支占位（次要文字）、四个可点按钮；
//   - 文件树默认可见，标题左对齐、右侧 × 可关；
//   - 标签抽屉默认不可见；Ctrl+Shift+B 或命令面板可开；
//   - 底部默认不可见；状态栏构建/问题与顶栏终端可打开；
//   - 强调色只用于品牌、active 下划线、选中态，不大面积铺；
//   - 所有面板用 1px 边界线分层，不加阴影/圆角/动画。
//
// 23. 已知实现细节/坑
//
//   - hitAt 当前用 map 遍历；P1 命中区不重叠，未来重叠时应改有序列表；
//   - 底栏标签按钮 x 固定为 12/104/178；标签宽随字体/文案可能变化；
//   - 顶栏项目/分支文本若很长会与文件树按钮重叠，P1 未做截断；
//   - 底部面板打开时，编辑器/左抽屉高度同时减少；这是布局的预期；
//   - 按钮在鼠标按下时触发（不等待 up），P1 不做按住取消；
//   - 命令面板打开时底层完全禁用（模态），不是非模态浮层。
//
// 24. 后续替换点（保持 API 稳定）
//
//   - TreeOpen/TabsOpen/BottomOpen 已作为公开状态；文件树模型接入时只换
//     抽屉内容，不改这些开关；
//   - Tabs []string 将改为 editor 的 BufferID/标题列表；顶栏计数仍取 len；
//   - ProjectOpened/ProjectName 将来自 project 模型；Branch 来自 Git（未来）；
//   - PaletteLabels/runPalette 将迁移到命令注册表（plugin/command）；
//   - status 文本将接入工具链/编码/行列；本文件的布局不依赖具体字符串。
//
// 25. 结论
//
//	Shell 是“可运行的布局契约”：默认值、宽度约束、抽屉独立性、命令入口、
//	状态栏入口都在这里；内容可以后接，行为不要回退。
package ui

import (
	"runtime"

	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/render"
	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/text"
	"github.com/Zyko0/go-sdl3/sdl"
)

// BottomTab 是底部面板当前页。
type BottomTab int

const (
	// TabBuild 是构建输出（先做 F5 结果）。
	TabBuild BottomTab = iota
	// TabProblems 是问题列表（诊断汇总）。
	TabProblems
	// TabCLI 是内嵌终端占位；G2 已通过，界面接线留后续。
	TabCLI
)

// hitID 是鼠标命中区域 ID；也用于 hover 状态。
type hitID int

const (
	hitNone hitID = iota
	hitTreeToggle
	hitTabsToggle
	hitCommand
	hitTerminal
	hitTreeClose
	hitTabsClose
	hitBottomBuild
	hitBottomProblems
	hitBottomCLI
	hitStatusBuild
	hitStatusProblems
	hitPaletteBackdrop
	hitPaletteItemBase
)

// paletteLabels 返回壳级命令面板的命令列表。
//
// 搜索/键盘导航下一组接入；这一版只保证“列表可见、可点击、能执行”。
// 标签文案在 strings.go 的 paletteStrings；这里只返回切片副本，避免调用方
// 修改包级文案表。
func paletteLabels() []string {
	out := make([]string, len(paletteStrings))
	copy(out, paletteStrings)
	return out
}

// rectf 是左上原点的像素矩形。
//
// 不改用 image.Rectangle：UI 坐标是 float32（鼠标事件是 float32），且不需要
// image 包的整数语义；保留自己的 contains，布局测试也简单。
type rectf struct {
	x, y, w, h float32
}

// contains 判断点是否在矩形内（半开区间，避免边框重复命中）。
func (r rectf) contains(x, y float32) bool {
	return x >= r.x && y >= r.y && x < r.x+r.w && y < r.y+r.h
}

// Shell 是壳层状态。
//
// 生命周期由 engine 持有；Open/Close 状态在 P1 只存内存（不写设置文件）。
// Tabs 当前只用于顶栏计数和抽屉行占位；编辑器接入后填入真实文件。
type Shell struct {
	// 左区两个独立抽屉；默认文件树开、标签关。
	TreeOpen bool
	TabsOpen bool
	// BottomOpen/BottomTab 控制底部面板；默认关，默认构建输出。
	BottomOpen bool
	BottomTab  BottomTab

	// Tabs 是打开的文件名列表（壳阶段为空；后续由 editor 填）。
	Tabs []string
	// ProjectOpened 决定空态用“未打开项目”还是“未打开文件”。
	ProjectOpened bool
	// ProjectName/Branch 是顶栏占位；Branch 固定 "main" 等 Git 接入。
	ProjectName string
	Branch      string

	// Hover 当前鼠标悬停的命中区；只在变化时触发重绘。
	Hover hitID
	// PaletteOpen 命令面板（壳级）是否打开。
	PaletteOpen bool
}

// NewShell 返回默认壳状态。
//
// 默认值对应 2027-01-02 确认的布局：文件树开、打开的标签关、底部关；
// 项目未打开；分支占位 "main"（Git 接入前仅占位）。
func NewShell() *Shell {
	return &Shell{
		TreeOpen:    true,
		TabsOpen:    false,
		BottomOpen:  false,
		BottomTab:   TabBuild,
		ProjectName: strNoOpenProject,
		Branch:      "main",
		Hover:       hitNone,
	}
}

// shellLayout 是一次 layout 计算出的全部矩形。
//
// 顶栏/底部标签/状态栏的命中区也在这里算，避免 draw 与 event 各自算一套。
type shellLayout struct {
	w, h int32

	topBar, status, editor rectf
	tree, tabs, bottom     rectf
	palette                rectf

	treeTop, tabsTop, commandTop, terminalTop rectf
	treeClose, tabsClose                      rectf
	bottomBuild, bottomProblems, bottomCLI    rectf
	statusBuild, statusProblems               rectf
	paletteItems                              []rectf
}

// layout 按窗口像素尺寸与 Shell 状态计算矩形。
//
// 高度：顶栏 56、状态栏 40、底部面板默认 220（最小 160，并给编辑区留至少
// 160 的垂直空间）。宽度：文件树 320、标签 240、每个最小 160（可行时）；两抽屉合计
// 不得超过 窗口宽-320（编辑器最小 320）。如果空间不够，按比例压缩两个
// 抽屉而不是自动关闭它们（遵守“不自动收起”）。
//
// 注意：底部面板横跨整个窗口宽度（在左抽屉和编辑器下方），与 07 的图一致。
func (s *Shell) layout(w, h int32) shellLayout {
	const (
		topH    = float32(56)
		statusH = float32(40)
		treeW0  = float32(320)
		tabsW0  = float32(240)
		bottom0 = float32(220)
	)
	l := shellLayout{w: w, h: h}
	l.topBar = rectf{0, 0, float32(w), topH}
	l.status = rectf{0, float32(h) - statusH, float32(w), statusH}

	avail := float32(h) - topH - statusH
	if avail < 0 {
		avail = 0
	}
	bottomH := float32(0)
	if s.BottomOpen {
		bottomH = bottom0
		maxH := avail - 160 // 编辑器至少留 160 高
		if maxH < 160 {
			maxH = 160
		}
		if bottomH > maxH {
			bottomH = maxH
		}
		if bottomH < 160 {
			bottomH = 160
		}
		if bottomH > avail {
			bottomH = avail
		}
	}
	contentH := avail - bottomH
	if contentH < 0 {
		contentH = 0
	}

	treeW, tabsW := float32(0), float32(0)
	if s.TreeOpen {
		treeW = treeW0
	}
	if s.TabsOpen {
		tabsW = tabsW0
	}
	maxLeft := float32(w) - 320
	if maxLeft < 0 {
		maxLeft = 0
	}
	if treeW+tabsW > maxLeft {
		if maxLeft <= 0 {
			treeW, tabsW = 0, 0
		} else {
			treeW = treeW * maxLeft / (treeW + tabsW)
			tabsW = maxLeft - treeW
		}
	}

	l.tree = rectf{0, topH, treeW, contentH}
	l.tabs = rectf{treeW, topH, tabsW, contentH}
	l.editor = rectf{treeW + tabsW, topH, float32(w) - treeW - tabsW, contentH}
	l.bottom = rectf{0, topH + contentH, float32(w), bottomH}

	l.treeTop = rectf{330, 10, 48, 36}
	l.tabsTop = rectf{388, 10, 118, 36}
	l.commandTop = rectf{514, 10, 230, 36}
	l.terminalTop = rectf{float32(w) - 128, 10, 112, 36}

	if s.TreeOpen {
		l.treeClose = rectf{l.tree.x + l.tree.w - 36, l.tree.y + 8, 28, 28}
	}
	if s.TabsOpen {
		l.tabsClose = rectf{l.tabs.x + l.tabs.w - 36, l.tabs.y + 8, 28, 28}
	}
	if s.BottomOpen {
		l.bottomBuild = rectf{12, l.bottom.y + 8, 132, 36}
		l.bottomProblems = rectf{152, l.bottom.y + 8, 88, 36}
		l.bottomCLI = rectf{248, l.bottom.y + 8, 72, 36}
	}
	l.statusBuild = rectf{float32(w) - 196, l.status.y + 5, 88, 30}
	l.statusProblems = rectf{float32(w) - 100, l.status.y + 5, 88, 30}

	// 命令面板：640x420，窗口小时收缩；列表 6 行（字体 24px 后加高）。
	pw, ph := float32(640), float32(420)
	if float32(w)-40 < pw {
		pw = float32(w) - 40
	}
	if float32(h)-40 < ph {
		ph = float32(h) - 40
	}
	if pw < 0 {
		pw = 0
	}
	if ph < 0 {
		ph = 0
	}
	l.palette = rectf{(float32(w) - pw) / 2, (float32(h) - ph) / 2, pw, ph}
	for i := range paletteLabels() {
		l.paletteItems = append(l.paletteItems,
			rectf{l.palette.x + 16, l.palette.y + 88 + float32(i)*44, l.palette.w - 32, 40})
	}
	return l
}

// hitAt 返回窗口坐标 (x,y) 命中的控件。
func (s *Shell) hitAt(l shellLayout, x, y float32) hitID {
	if s.PaletteOpen {
		// 浮层是模态的：底层按钮不响应；点在面板外 → 背景（关闭）。
		for i, r := range l.paletteItems {
			if r.contains(x, y) {
				return hitPaletteItemBase + hitID(i)
			}
		}
		if l.palette.contains(x, y) {
			return hitNone
		}
		return hitPaletteBackdrop
	}
	for id, r := range map[hitID]rectf{
		hitTreeToggle:     l.treeTop,
		hitTabsToggle:     l.tabsTop,
		hitCommand:        l.commandTop,
		hitTerminal:       l.terminalTop,
		hitTreeClose:      l.treeClose,
		hitTabsClose:      l.tabsClose,
		hitBottomBuild:    l.bottomBuild,
		hitBottomProblems: l.bottomProblems,
		hitBottomCLI:      l.bottomCLI,
		hitStatusBuild:    l.statusBuild,
		hitStatusProblems: l.statusProblems,
	} {
		if r.contains(x, y) {
			return id
		}
	}
	return hitNone
}

// click 执行一次左键点击；返回是否改变了状态。
func (s *Shell) click(l shellLayout, x, y float32) bool {
	id := s.hitAt(l, x, y)
	switch {
	case id == hitTreeToggle:
		s.TreeOpen = !s.TreeOpen
	case id == hitTabsToggle:
		s.TabsOpen = !s.TabsOpen
	case id == hitCommand:
		s.PaletteOpen = !s.PaletteOpen
	case id == hitTerminal:
		s.BottomOpen = true
		s.BottomTab = TabCLI
	case id == hitTreeClose:
		s.TreeOpen = false
	case id == hitTabsClose:
		s.TabsOpen = false
	case id == hitBottomBuild:
		s.BottomOpen = true
		s.BottomTab = TabBuild
	case id == hitBottomProblems:
		s.BottomOpen = true
		s.BottomTab = TabProblems
	case id == hitBottomCLI:
		s.BottomOpen = true
		s.BottomTab = TabCLI
	case id == hitStatusBuild:
		s.BottomOpen = true
		s.BottomTab = TabBuild
	case id == hitStatusProblems:
		s.BottomOpen = true
		s.BottomTab = TabProblems
	case id == hitPaletteBackdrop:
		s.PaletteOpen = false
	case id >= hitPaletteItemBase:
		i := int(id - hitPaletteItemBase)
		if i >= 0 && i < len(paletteLabels()) {
			s.runPalette(i)
			return true
		}
	default:
		return false
	}
	return true
}

// runPalette 执行命令面板某一项并关闭面板。
func (s *Shell) runPalette(i int) {
	switch i {
	case 0:
		s.TreeOpen = !s.TreeOpen
	case 1:
		s.TabsOpen = !s.TabsOpen
	case 2:
		s.BottomOpen = !s.BottomOpen
	case 3:
		s.BottomOpen, s.BottomTab = true, TabBuild
	case 4:
		s.BottomOpen, s.BottomTab = true, TabProblems
	case 5:
		s.BottomOpen, s.BottomTab = true, TabCLI
	}
	s.PaletteOpen = false
}

// HandleEvent 把 SDL 事件转成 Shell 状态变化；返回 true 表示需要重绘。
//
// 注意：
//   - 只在主线程调用；不处理文本输入/滚动；
//   - 命令面板打开时只有 Ctrl+Shift+P / Esc 生效（模态）；
//   - 按键 Repeat 忽略，避免按住 Ctrl+B 时抽屉反复开关；
//   - 鼠标坐标按像素（Windows 实测窗口点=像素）。
func (s *Shell) HandleEvent(ev *sdl.Event, w, h int32) bool {
	if ev == nil {
		return false
	}
	switch ev.Type {
	case sdl.EVENT_KEY_DOWN:
		k := ev.KeyboardEvent()
		if k == nil || !k.Down || k.Repeat {
			return false
		}
		ctrl := k.Mod&sdl.KMOD_CTRL != 0
		shift := k.Mod&sdl.KMOD_SHIFT != 0
		if ctrl && shift && k.Key == sdl.K_P {
			s.PaletteOpen = !s.PaletteOpen
			return true
		}
		if s.PaletteOpen {
			if k.Key == sdl.K_ESCAPE {
				s.PaletteOpen = false
				return true
			}
			return false
		}
		if ctrl && k.Key == sdl.K_B {
			if shift {
				s.TabsOpen = !s.TabsOpen
			} else {
				s.TreeOpen = !s.TreeOpen
			}
			return true
		}
		if ctrl && (k.Key == sdl.K_GRAVE || k.Key == sdl.K_J) {
			s.BottomOpen = !s.BottomOpen
			return true
		}
		if k.Key == sdl.K_ESCAPE && s.PaletteOpen {
			s.PaletteOpen = false
			return true
		}
	case sdl.EVENT_MOUSE_MOTION:
		m := ev.MouseMotionEvent()
		if m == nil {
			return false
		}
		id := s.hitAt(s.layout(w, h), m.X, m.Y)
		if id != s.Hover {
			s.Hover = id
			return true
		}
	case sdl.EVENT_MOUSE_BUTTON_DOWN:
		m := ev.MouseButtonEvent()
		if m == nil || m.Button != uint8(sdl.BUTTON_LEFT) {
			return false
		}
		return s.click(s.layout(w, h), m.X, m.Y)
	}
	return false
}

// Draw 画完整壳层：背景、顶栏、抽屉、编辑器空态、底部面板、状态栏、浮层。
//
// 单帧顺序由这里统一管理：Begin → 矩形/文字 → text.Commit → renderer.Flush。
// 文本错误不阻塞绘制（标签画不出来比整个窗口崩掉好）；文件树/编辑器未接入
// 的空态文本由本函数直接画。
func (s *Shell) Draw(rd *render.Renderer, tx text.System, w, h int32) {
	l := s.layout(w, h)
	rd.Begin(w, h)
	rd.FillRect(0, 0, float32(w), float32(h), ColorBG)

	// 顶栏。
	rd.FillRect(l.topBar.x, l.topBar.y, l.topBar.w, l.topBar.h, ColorTopBar)
	rd.FillRect(0, l.topBar.y+l.topBar.h-1, float32(w), 1, ColorLine)
	brand := StyleUIBold
	brand.Color = ColorAccent
	s.text(tx, 12, l.topBar, strBrand, brand, false)
	s.text(tx, 64, l.topBar, "["+s.ProjectName+"]", StyleUIMuted, false)
	s.text(tx, 224, l.topBar, "["+s.Branch+"]", StyleUIMuted, false)
	s.button(rd, tx, l.treeTop, strTreeToggle, hitTreeToggle, s.TreeOpen, StyleUI)
	s.button(rd, tx, l.tabsTop, tabsCountLabel(len(s.Tabs)), hitTabsToggle, s.TabsOpen, StyleUI)
	s.button(rd, tx, l.commandTop, strCommandBtn, hitCommand, s.PaletteOpen, StyleUI)
	s.button(rd, tx, l.terminalTop, strTerminal, hitTerminal, s.BottomOpen && s.BottomTab == TabCLI, StyleUI)

	// 编辑器空态。
	rd.FillRect(l.editor.x, l.editor.y, l.editor.w, l.editor.h, ColorBG)
	if s.ProjectOpened {
		s.centerText(tx, l.editor, strNoOpenFile, StyleUIMuted)
	} else {
		s.centerText(tx, l.editor, strNoOpenProject, StyleUIMuted)
	}

	// 文件树抽屉。
	if s.TreeOpen {
		s.sidePanel(rd, tx, l.tree, strTreeTitle, l.treeClose, hitTreeClose)
		if s.ProjectOpened {
			s.centerText(tx, l.tree, strTreePlaceholder, StyleUIMuted)
		} else {
			s.centerText(tx, l.tree, strNoProject, StyleUIMuted)
		}
	}
	// 打开的标签抽屉（左内，贴近编辑器）。
	if s.TabsOpen {
		s.sidePanel(rd, tx, l.tabs, strTabsTitle, l.tabsClose, hitTabsClose)
		if len(s.Tabs) == 0 {
			s.centerText(tx, l.tabs, strNoFile, StyleUIMuted)
		}
	}

	// 底部面板（横跨整个窗口）。
	if s.BottomOpen {
		rd.FillRect(l.bottom.x, l.bottom.y, l.bottom.w, l.bottom.h, ColorBottom)
		rd.FillRect(l.bottom.x, l.bottom.y, l.bottom.w, 1, ColorBorder)
		s.button(rd, tx, l.bottomBuild, strBuildOutput, hitBottomBuild, s.BottomTab == TabBuild, StyleUI)
		s.button(rd, tx, l.bottomProblems, strProblems, hitBottomProblems, s.BottomTab == TabProblems, StyleUI)
		s.button(rd, tx, l.bottomCLI, strCLI, hitBottomCLI, s.BottomTab == TabCLI, StyleUI)
		switch s.BottomTab {
		case TabBuild:
			s.centerText(tx, rectf{l.bottom.x, l.bottom.y + 48, l.bottom.w, l.bottom.h - 48}, strNoBuildOutput, StyleUIMuted)
		case TabProblems:
			s.centerText(tx, rectf{l.bottom.x, l.bottom.y + 48, l.bottom.w, l.bottom.h - 48}, strNoProblems, StyleUIMuted)
		case TabCLI:
			s.centerText(tx, rectf{l.bottom.x, l.bottom.y + 48, l.bottom.w, l.bottom.h - 48}, strTerminalPlaceholder, StyleUIMuted)
		}
	}

	// 状态栏。
	rd.FillRect(l.status.x, l.status.y, l.status.w, l.status.h, ColorStatus)
	rd.FillRect(l.status.x, l.status.y, l.status.w, 1, ColorLine)
	status := projectStatus(s.ProjectOpened, s.ProjectName)
	s.text(tx, 12, l.status, status+"  ·  "+runtime.Version(), StyleUIMuted, false)
	s.button(rd, tx, l.statusBuild, strStatusBuild, hitStatusBuild, s.BottomOpen && s.BottomTab == TabBuild, StyleUIMuted)
	s.button(rd, tx, l.statusProblems, strProblems, hitStatusProblems, s.BottomOpen && s.BottomTab == TabProblems, StyleUIMuted)

	// 命令面板浮层。
	if s.PaletteOpen {
		s.drawPalette(rd, tx, l)
	}

	tx.Commit()
	rd.Flush()
}

// button 画一个按钮：背景 + active/hover + 居中文字 + active 底部强调线。
func (s *Shell) button(rd *render.Renderer, tx text.System, r rectf, label string, id hitID, active bool, style text.Style) {
	bg := ColorButton
	if active {
		bg = ColorAccentSoft
	} else if s.Hover == id {
		bg = ColorButtonHover
	}
	rd.FillRect(r.x, r.y, r.w, r.h, bg)
	if active {
		rd.FillRect(r.x, r.y+r.h-2, r.w, 2, ColorAccent)
	}
	s.centerText(tx, r, label, style)
}

// sidePanel 画抽屉背景、标题、关闭按钮与右侧边线。
func (s *Shell) sidePanel(rd *render.Renderer, tx text.System, r rectf, title string, closeR rectf, closeID hitID) {
	rd.FillRect(r.x, r.y, r.w, r.h, ColorPanel)
	rd.FillRect(r.x+r.w-1, r.y, 1, r.h, ColorBorder)
	rd.FillRect(r.x, r.y+43, r.w, 1, ColorLine)
	s.text(tx, r.x+12, rectf{r.x, r.y, r.w, 44}, title, StyleUIBold, false)
	s.button(rd, tx, closeR, strClose, closeID, false, StyleUI)
}

// drawPalette 画壳级命令面板。
func (s *Shell) drawPalette(rd *render.Renderer, tx text.System, l shellLayout) {
	rd.FillRect(0, 0, float32(l.w), float32(l.h), ColorScrim)
	// 1px 边框 + 内面板。
	rd.FillRect(l.palette.x, l.palette.y, l.palette.w, l.palette.h, ColorBorder)
	rd.FillRect(l.palette.x+1, l.palette.y+1, l.palette.w-2, l.palette.h-2, ColorPanelHi)
	s.text(tx, l.palette.x+16, rectf{l.palette.x, l.palette.y + 12, l.palette.w, 34}, strPaletteTitle, StyleUIBold, false)
	s.text(tx, l.palette.x+16, rectf{l.palette.x, l.palette.y + 48, l.palette.w, 30}, strPaletteHint, StyleUIMuted, false)
	for i, label := range paletteLabels() {
		r := l.paletteItems[i]
		if s.Hover == hitPaletteItemBase+hitID(i) {
			rd.FillRect(r.x, r.y, r.w, r.h, ColorButtonHover)
		}
		s.text(tx, r.x+10, r, label, StyleUI, false)
	}
}

// text 在 r 的垂直中心画左对齐文字；horizCenter 决定是否水平居中。
func (s *Shell) text(tx text.System, x float32, r rectf, str string, style text.Style, horizCenter bool) {
	if tx == nil || str == "" {
		return
	}
	// 只取行高做垂直居中；宽度只在水平居中时用。
	h, err := tx.FontHeight(style)
	if err != nil || h <= 0 {
		h = 16
	}
	y := r.y + (r.h-h)/2
	if horizCenter {
		w, _ := tx.Width(str, style)
		x = r.x + (r.w-w)/2
	}
	_ = tx.Draw(x, y, str, style)
}

// centerText 在 r 内水平/垂直居中画文字。
func (s *Shell) centerText(tx text.System, r rectf, str string, style text.Style) {
	s.text(tx, 0, r, str, style, true)
}

// ToggleBottom 是对外的小工具：打开/关闭底部面板并选标签（供测试）。
func (s *Shell) ToggleBottom(tab BottomTab) {
	s.BottomOpen = true
	s.BottomTab = tab
}
