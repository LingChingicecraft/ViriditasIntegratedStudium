// status.go 的单元测试：不启动 SDL、不建窗口，只验证两个纯函数。
//
// 为什么单独测纯函数：窗口/GL 的行为要人工看，但“标题格式”和“尺寸→颜色”
// 是确定性的算术，能在 CI 里快速钉死。这样以后改格式或换颜色算法时，
// 不会悄悄破坏“帧号只在重绘时递增”的观测约定（标题里必须带帧号）。
//
// 2027-01-02：原生标题栏改为“应用全名 + 尺寸 + 帧号”；第一行 UI 仍显示 VIS。
// TestStatusTitle 增加了全名断言；分辨率/帧号断言保留。
//
// 测试用例意图：
//
// TestStatusTitle
//   - 标题必须含 appName（ViriditasIntegratedStudium）；
//   - 必须含像素尺寸 960×600；
//   - 必须含“帧 N”；
//   - 帧号不同 / 尺寸不同 → 标题不同（外部可据此判断重绘/尺寸变化）。
//
// TestClearColorDeterministic
//   - 同尺寸颜色稳定、不同尺寸颜色不同、alpha=1。
//
// TestClearColorRange
//   - 多种尺寸下分量在 [0,1]，且保持深色（max ≤ 0.6）。
//
// TestClearColorHueDistinct
//   - 相邻尺寸不撞色；只改宽/只改高都会变色。
//
// 不测：
//   - SDL 标题栏的字体/外观（系统绘制，无法单元测试）；
//   - 真实窗口标题（由 smoke + Get-Process MainWindowTitle 验证）。
//
// 维护检查表：
//   - 改标题格式 → 更新 TestStatusTitle 的断言；
//   - 改 appName → 测试自动跟随（引用常量）；
//   - 改清屏色算法 → 更新 TestClearColor*。
//
// 运行：go test ./internal/app
package app

import (
	"strings"
	"testing"
)

// TestStatusTitle 验证标题包含尺寸与帧号，并且帧号变化会反映到字符串上。
func TestStatusTitle(t *testing.T) {
	title := statusTitle(960, 600, 1)
	// 2027-01-02：原生标题栏使用应用全名（第一行 UI 仍显示 VIS）。
	if !strings.Contains(title, appName) {
		t.Fatalf("标题缺少应用全名: %q", title)
	}
	// 标题必须同时带像素尺寸和帧号，缺任何一个都会让外部观测失去依据：
	// 尺寸告诉你这一帧画的是多大，帧号告诉你这是第几次真正绘制。
	if !strings.Contains(title, "960×600") {
		t.Fatalf("标题缺少尺寸: %q", title)
	}
	if !strings.Contains(title, "帧 1") {
		t.Fatalf("标题缺少帧号: %q", title)
	}
	// 帧号不同 → 标题不同，外部才能据此判断有没有重绘。
	if statusTitle(960, 600, 1) == statusTitle(960, 600, 2) {
		t.Fatalf("帧号变化未反映到标题")
	}
	// 尺寸不同 → 标题不同，外部才能据此判断窗口真的变了。
	if statusTitle(960, 600, 1) == statusTitle(1280, 720, 1) {
		t.Fatalf("尺寸变化未反映到标题")
	}
}

// TestClearColorDeterministic 验证同一尺寸得到同一颜色、不同尺寸得到不同颜色。
func TestClearColorDeterministic(t *testing.T) {
	a := clearColor(960, 600)
	b := clearColor(960, 600)
	// 同一尺寸必须稳定：否则“空闲时不重绘”时颜色也会自己变，
	// 观测手段就失效了（虽然空闲根本不调 clearColor，但契约要钉住）。
	if a != b {
		t.Fatalf("同一尺寸颜色不稳定: %v != %v", a, b)
	}
	c := clearColor(1280, 720)
	// 不同尺寸必须不同：这是“颜色随 resize 变化”的观测前提。
	if a == c {
		t.Fatalf("尺寸变化后颜色未变: %v", a)
	}
	// alpha 必须是 1，否则清屏会留下混合痕迹。
	if a[3] != 1 {
		t.Fatalf("alpha 应为 1，实际 %v", a[3])
	}
}

// TestClearColorRange 验证所有分量都在 [0,1] 且颜色不是纯黑/纯白。
func TestClearColorRange(t *testing.T) {
	// 选一组跨度很大的尺寸：最小 1×1、常见桌面尺寸、4K。
	// 目的是确认色相公式在所有尺寸上都落在合法范围，并且每个尺寸
	// 都保持“深色底”——不能因为某个尺寸色相转到高亮度段就刺眼。
	for _, size := range [][2]int32{{1, 1}, {640, 480}, {960, 600}, {1920, 1080}, {3840, 2160}} {
		c := clearColor(size[0], size[1])
		// 分量必须在 [0,1]，否则 GL 会截断或产生不可预期的混合。
		for i, v := range c {
			if v < 0 || v > 1 {
				t.Fatalf("尺寸 %v 分量 %d 越界: %v", size, i, v)
			}
		}
		// 清屏色必须保持深色：最大分量不应超过 0.6（否则刺眼，也不再是“深色底”）。
		max := c[0]
		if c[1] > max {
			max = c[1]
		}
		if c[2] > max {
			max = c[2]
		}
		if max > 0.6 {
			t.Fatalf("尺寸 %v 颜色过亮: %v", size, c)
		}
	}
}

// TestClearColorHueDistinct 验证尺寸变化后色相确实会变，而不是只变亮度。
//
// 这里挑的是实际 resize 会用到的尺寸；如果两个不同尺寸撞到同一色相，
// “颜色随 resize 变化”这个观测手段就失效了，测试会抓住它。
//
// 这条测试是写的时候发现的问题：最初的公式用 (w*7+h*13)%360，
// 960×600 与 1920×1080 正好成 2 倍关系，两者色相相同（撞色）。
// 后来改成黄金比例小数混合，这条测试就是防回归的哨兵。
func TestClearColorHueDistinct(t *testing.T) {
	// 960×600 与 1280×720、1920×1080 是相邻的常见窗口尺寸。
	a := clearColor(960, 600)
	b := clearColor(1280, 720)
	c := clearColor(1920, 1080)
	if a == b || b == c || a == c {
		t.Fatalf("相邻尺寸颜色发生碰撞: %v / %v / %v", a, b, c)
	}
	// 色相公式是线性的，只检查一个方向不够：再验证“只改宽”和“只改高”
	// 都会改变颜色（避免公式只依赖其中一个维度）。
	if clearColor(960, 600) == clearColor(961, 600) {
		t.Fatalf("只改宽颜色未变")
	}
	if clearColor(960, 600) == clearColor(960, 601) {
		t.Fatalf("只改高颜色未变")
	}
}
