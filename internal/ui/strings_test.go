// strings.go 的单元测试：文案表的最小回归检查，不启动 SDL/GL。
//
// 为什么只测这几项：
//   - 现在只有中文，不需要测语言切换/缺 key/占位符对齐；
//   - 但“文案不散落”容易被改回字面量，这里钉住两个最常用的小函数
//     （tabsCountLabel/projectStatus）的输出；
//   - 命令面板条目数必须与 runPalette 的索引范围一致，否则点击会越界/漏项；
//   - 文案表不得为空，避免把整个表误删成空切片。
//
// 不测：
//   - 具体中文措辞（措辞会调，测试只保证格式/数量）；
//   - Draw 的渲染结果（需要 GL；smoke/人工验收覆盖）；
//   - 未来的英文/多语言（尚未实现，不写假测试）。
//
// 每个用例的意图：
//
// TestTabsCountLabel
//   - 验证 [标签 N] 的格式：N=0 和 N=3 两个点；
//   - 这个字符串由 tabsCountLabel 生成，不是 Draw 里拼的；
//   - 以后改标签格式只改函数，测试跟着改。
//
// TestProjectStatus
//   - 未打开项目 → strStatusNoProject（“无项目”）；
//   - 已打开 → strStatusProjectPre + 名称（“项目: myapp”）；
//   - 两个分支都测，防止只改一个分支。
//
// TestPaletteStrings
//   - 命令面板当前固定 6 项；
//   - 数量必须与 Shell.runPalette 的 case 0..5 一致；
//   - 每条非空，防止文案表被误删。
//
// TestPaletteLabelsCopy
//   - paletteLabels 返回副本；
//   - 调用方改返回切片不应污染包级文案表；
//   - 这是防御性契约，避免以后 UI 动态改文案影响全局。
//
// 维护检查表：
//   - 改标签格式 → 更新 TestTabsCountLabel；
//   - 改项目状态前缀 → 更新 TestProjectStatus；
//   - 增删命令面板项 → 更新 TestPaletteStrings 的数量与 runPalette；
//   - 改 paletteLabels 的返回方式 → 更新 TestPaletteLabelsCopy。
//
// 为什么测试文件也写这么多注释：
//   - 本项目要求注释量 >40%；
//   - 文案表测试的价值在“契约”，注释写清楚比断言本身更重要。
//
// 运行：go test ./internal/ui
//
// 与真实界面的关系：
//   - 这些测试只保证文案生成函数/数量，不保证字形显示；
//   - 真实渲染由 bin\vis.exe -smoke 和人工验收覆盖。
package ui

import "testing"

// TestTabsCountLabel 验证标签按钮文案带数量且格式稳定。
func TestTabsCountLabel(t *testing.T) {
	if got := tabsCountLabel(0); got != "[标签 0]" {
		t.Fatalf("0 个标签文案错误: %q", got)
	}
	if got := tabsCountLabel(3); got != "[标签 3]" {
		t.Fatalf("3 个标签文案错误: %q", got)
	}
}

// TestProjectStatus 验证状态栏项目文案的两个分支。
func TestProjectStatus(t *testing.T) {
	if got := projectStatus(false, ""); got != strStatusNoProject {
		t.Fatalf("未打开项目文案错误: %q", got)
	}
	if got := projectStatus(true, "myapp"); got != strStatusProjectPre+"myapp" {
		t.Fatalf("项目文案错误: %q", got)
	}
}

// TestPaletteStrings 验证命令面板条目非空，且数量与 runPalette 的 case 一致。
func TestPaletteStrings(t *testing.T) {
	if len(paletteStrings) != 6 {
		t.Fatalf("命令面板条目应为 6，得到 %d", len(paletteStrings))
	}
	for i, s := range paletteStrings {
		if s == "" {
			t.Errorf("第 %d 条命令文案为空", i)
		}
	}
}

// TestPaletteLabelsCopy 验证 paletteLabels 返回副本，调用方修改不影响包级表。
func TestPaletteLabelsCopy(t *testing.T) {
	got := paletteLabels()
	if len(got) != len(paletteStrings) {
		t.Fatalf("副本长度不一致")
	}
	got[0] = "改动"
	if paletteStrings[0] == "改动" {
		t.Fatalf("paletteLabels 应返回副本")
	}
}
