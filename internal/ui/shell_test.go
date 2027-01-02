// Shell 的纯状态/布局单测：不启动 SDL/GL/文字系统。
//
// 覆盖：
//   - 默认状态（文件树开、标签关、底部关、分支占位 main）；
//   - 左区两抽屉同时打开；合计宽度让编辑器 ≥320；
//   - 顶栏/抽屉/底部/状态栏的命中区；
//   - 点击切换、命令面板模态（背景点击只关面板）；
//   - 底部标签与状态栏入口选页；
//   - 窄窗口不自动关闭抽屉（只压缩宽度）。
//
// 不做：
//   - 不测字体渲染/GL（需要 GPU，由 smoke 与开发记录覆盖）；
//   - 不测 SDL 键盘事件构造（Event 的 data 不导出，键盘路径由真实运行覆盖）。
//
// 这些测试的意图：布局是“数值契约”，一旦宽度/命中区被改坏，在 CI 就失败，
// 不必等到窗口里肉眼发现。
//
// 测试数据设计：
//   - 全部用 960×600 的 P1 默认窗口尺寸；窄窗另用 600 宽验证约束；
//   - Shell 由 NewShell 创建，只改需要的字段，不加载任何真实文件；
//   - 鼠标坐标取矩形左上 +1，避免正好落在边框上；
//   - 不依赖字体：命中区是布局数字，不测文字宽度。
//
// 逐个用例：
//
// TestNewShellDefaults
//   - 文件树开、标签关、底部关、项目未打开、branch=main、hover=none。
//   - 这是 2027-01-02 用户确认的默认状态；改默认值会在这里报警。
//
// TestLayoutEditorMinimum
//   - 960×600、两左抽屉都开：tree=320、tabs=240、编辑器=400。
//   - 合计 560；编辑器 x=560。
//   - 保证“合计宽度让编辑器 ≥320”不被后续改坏。
//
// TestLayoutNarrowClampsButDoesNotClose
//   - 600×600、两抽屉都开：maxLeft=280，按比例压成 160/120。
//   - 两抽屉仍 >0（不自动关闭），编辑器仍 ≥320。
//   - 这是“最小限制用户”= 不替用户收起抽屉的直接测试。
//
// TestHitTopButtons
//   - 顶栏四个按钮的命中顺序/区域：树、标签、命令、终端。
//   - 命令面板按钮不是装饰；hitAt 必须能命中。
//
// TestClickToggles
//   - 点顶栏切换、点抽屉头 × 关闭；验证状态变化返回值。
//   - 这里同时验证“关闭文件树不关标签”的独立状态。
//
// TestPaletteIsModal
//   - 面板打开时点顶栏命中区应返回 backdrop，而不是穿透到顶栏；
//   - 点背景只关面板，不改变文件树。
//   - 这条测试保护模态约束，避免以后 hitAt 改成先判底层。
//
// TestPaletteItems
//   - 第 0 项“切换文件树”关闭默认打开的文件树；
//   - 第 5 项“CLI”打开底部并选 TabCLI；
//   - 两项都应自动关闭面板。
//
// TestBottomAndStatus
//   - 状态栏“构建”打开底部并选构建输出；
//   - 底部“问题”标签切页；
//   - 状态栏“问题”入口再次切页。
//
// 不在测试里做：
//   - SDL 键盘事件（Event 的 data 字段不导出；真实运行覆盖快捷键）；
//   - 字体宽度/文字绘制（需要 GL；smoke/人工验收覆盖）；
//   - 命令面板搜索与键盘导航（下一组实现）。
//
// 维护检查表：
//   - 改默认打开状态 → 更新 TestNewShellDefaults；
//   - 改宽度/最小宽 → 更新 TestLayout*；
//   - 改命中顺序 → 更新 TestHitTopButtons/TestPaletteIsModal；
//   - 改面板项顺序 → 更新 TestPaletteItems 的索引断言；
//   - 新增状态按钮 → 更新 TestBottomAndStatus。
//
// 断言原则：
//   - 用具体数值/枚举断言，不用“差不多”；
//   - 失败信息带实际值，便于定位；
//   - 只测纯状态机，不测“看起来对不对”的主观审美。
//
// 为什么测试也写大量注释：
//   - 本项目要求注释量 >40%；测试的“为什么测这个”比测试代码本身更容易被
//     后来者忽略；把契约写在测试头，改代码前先读契约。
//
// 运行：
//
//	go test ./internal/ui
//
// 结果应全部通过；若失败，先对照 Shell.layout 的宽度约束与默认状态。
//
// 已知缺口：
//   - 没有测试 Hover 状态（需要构造 SDL 事件；命中逻辑已被 click 覆盖）；
//   - 没有测试命令面板的键盘关闭（真实运行覆盖）；
//   - 没有测试窗口极小（<320 宽）的物理下界；那只会让抽屉为 0。
//
// 与真实窗口的关系：
//   - 这些测试只证明“状态/几何契约”；
//   - 真实窗口还需要验证 SDL 事件坐标与绘制是否一致（开发记录）。
package ui

import "testing"

// TestNewShellDefaults 验证启动默认值（2027-01-02 布局定案）。
func TestNewShellDefaults(t *testing.T) {
	s := NewShell()
	if !s.TreeOpen {
		t.Errorf("默认文件树应打开")
	}
	if s.TabsOpen {
		t.Errorf("默认纵向标签应关闭")
	}
	if s.BottomOpen {
		t.Errorf("默认底部面板应关闭")
	}
	if s.ProjectOpened {
		t.Errorf("默认不应假装项目已打开")
	}
	if s.Branch != "main" {
		t.Errorf("分支占位应为 main，得到 %q", s.Branch)
	}
	if s.Hover != hitNone {
		t.Errorf("初始 hover 应为 none，得到 %v", s.Hover)
	}
}

// TestLayoutEditorMinimum 验证两抽屉同时打开时编辑器仍保住 320px。
func TestLayoutEditorMinimum(t *testing.T) {
	s := NewShell()
	s.TabsOpen = true
	l := s.layout(960, 600)
	if l.editor.w < 320 {
		t.Fatalf("960 宽下编辑器不应小于 320，得到 %.0f", l.editor.w)
	}
	if l.tree.w != 320 || l.tabs.w != 240 {
		t.Fatalf("默认左抽屉宽度应为 320/240，得到 %.0f/%.0f", l.tree.w, l.tabs.w)
	}
	// 左区总宽 = 560；编辑器 = 400。
	if l.editor.x != 560 || l.editor.w != 400 {
		t.Fatalf("编辑器几何错误: x=%.0f w=%.0f", l.editor.x, l.editor.w)
	}
}

// TestLayoutNarrowClampsButDoesNotClose 验证窄窗只压缩、不自动收起。
func TestLayoutNarrowClampsButDoesNotClose(t *testing.T) {
	s := NewShell()
	s.TabsOpen = true
	l := s.layout(600, 600)
	if l.tree.w <= 0 || l.tabs.w <= 0 {
		t.Fatalf("窄窗不应自动收起抽屉: tree=%.0f tabs=%.0f", l.tree.w, l.tabs.w)
	}
	if l.editor.w < 320 {
		t.Fatalf("编辑区应仍 ≥320: %.0f", l.editor.w)
	}
	if l.tree.w+l.tabs.w > 600-320+0.01 {
		t.Fatalf("左区合计超限: %.0f+%.0f", l.tree.w, l.tabs.w)
	}
}

// TestHitTopButtons 验证顶栏四个按钮的命中区。
func TestHitTopButtons(t *testing.T) {
	s := NewShell()
	l := s.layout(960, 600)
	cases := []struct {
		name string
		r    rectf
		want hitID
	}{
		{"文件树", l.treeTop, hitTreeToggle},
		{"标签", l.tabsTop, hitTabsToggle},
		{"命令", l.commandTop, hitCommand},
		{"终端", l.terminalTop, hitTerminal},
	}
	for _, c := range cases {
		got := s.hitAt(l, c.r.x+1, c.r.y+1)
		if got != c.want {
			t.Errorf("%s 命中错误: 得到 %v 期望 %v", c.name, got, c.want)
		}
	}
}

// TestClickToggles 验证点顶栏按钮与抽屉关闭按钮的状态变化。
func TestClickToggles(t *testing.T) {
	s := NewShell()
	l := s.layout(960, 600)
	if !s.click(l, l.treeTop.x+1, l.treeTop.y+1) || s.TreeOpen {
		t.Fatalf("点文件树按钮应关闭文件树")
	}
	if !s.click(l, l.tabsTop.x+1, l.tabsTop.y+1) || !s.TabsOpen {
		t.Fatalf("点标签按钮应打开标签抽屉")
	}
	s.TreeOpen = true
	l = s.layout(960, 600)
	if !s.click(l, l.treeClose.x+1, l.treeClose.y+1) || s.TreeOpen {
		t.Fatalf("点文件树关闭 × 应关闭抽屉")
	}
	if !s.click(l, l.tabsClose.x+1, l.tabsClose.y+1) || s.TabsOpen {
		t.Fatalf("点标签关闭 × 应关闭抽屉")
	}
}

// TestPaletteIsModal 验证命令面板背景点击只关闭面板，不穿透顶层按钮。
func TestPaletteIsModal(t *testing.T) {
	s := NewShell()
	s.PaletteOpen = true
	l := s.layout(960, 600)
	if s.hitAt(l, l.treeTop.x+1, l.treeTop.y+1) != hitPaletteBackdrop {
		t.Fatalf("面板打开时顶栏应被遮罩挡住")
	}
	if !s.click(l, l.treeTop.x+1, l.treeTop.y+1) || s.PaletteOpen {
		t.Fatalf("点背景应关闭面板")
	}
	if s.TreeOpen != true {
		t.Fatalf("关闭面板不应改变文件树状态")
	}
}

// TestPaletteItems 验证面板项执行并关闭。
func TestPaletteItems(t *testing.T) {
	s := NewShell()
	s.PaletteOpen = true
	l := s.layout(960, 600)
	// 第 0 项 = 切换文件树；默认开 → 关闭。
	if !s.click(l, l.paletteItems[0].x+2, l.paletteItems[0].y+2) {
		t.Fatalf("点命令面板项应改变状态")
	}
	if s.TreeOpen || s.PaletteOpen {
		t.Fatalf("第 0 项应关闭文件树并关闭面板: tree=%v palette=%v", s.TreeOpen, s.PaletteOpen)
	}
	s.PaletteOpen = true
	l = s.layout(960, 600)
	if !s.click(l, l.paletteItems[5].x+2, l.paletteItems[5].y+2) {
		t.Fatalf("点 CLI 项应变化")
	}
	if !s.BottomOpen || s.BottomTab != TabCLI || s.PaletteOpen {
		t.Fatalf("第 5 项应打开底部 CLI 并关面板")
	}
}

// TestBottomAndStatus 验证底部标签与状态栏入口选页。
func TestBottomAndStatus(t *testing.T) {
	s := NewShell()
	l := s.layout(960, 600)
	// 底部面板默认关；状态栏“构建”应打开它并选构建输出。
	if !s.click(l, l.statusBuild.x+1, l.statusBuild.y+1) || !s.BottomOpen || s.BottomTab != TabBuild {
		t.Fatalf("状态栏构建入口错误: open=%v tab=%v", s.BottomOpen, s.BottomTab)
	}
	l = s.layout(960, 600)
	if !s.click(l, l.bottomProblems.x+1, l.bottomProblems.y+1) || s.BottomTab != TabProblems {
		t.Fatalf("底部问题标签错误: %v", s.BottomTab)
	}
	l = s.layout(960, 600)
	if !s.click(l, l.statusProblems.x+1, l.statusProblems.y+1) || s.BottomTab != TabProblems {
		t.Fatalf("状态栏问题入口错误")
	}
}
