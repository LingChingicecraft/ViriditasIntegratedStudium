// Package ui 是 VIS 的自写 IMGUI 层（壳层先落地）。
//
// 当前阶段只实现“壳”：顶栏、状态栏、文件树抽屉、打开的标签抽屉、底部面板
// 和命令面板壳。文件树模型、编辑器视口、终端网格还没接入；它们以后替换
// 本包中的占位内容，但沿用同一套 token/布局规则。
//
// 这个文件是视觉 token：颜色、字体、字号。颜色用 8 位 RGBA，与设计稿的
// 十六进制一致；主题从 2027-01-02 确认的深色底 `#161A24` + 深电蓝强调色
// 开始。UI 不写任何设置文件（C2 / 07 §3.3：布局状态 P1 只存内存）。
//
// 为什么 token 单独一个文件：颜色/字体是“壳层”与所有控件共享的契约；
// 放到 Shell 里会让每个控件各自取色，后面统一主题成本高。
package ui

import (
	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/text"
)

// 颜色 token。
//
// 命名按“作用”而不是“色值”：BG/Panel/Bar 是表面，Text/Muted/Dim 是文字，
// Accent 是深电蓝，Dirty 是未保存，Danger 是错误。换主题时改这里即可。
var (
	// 表面层级：窗口底 → 顶栏/面板 → 状态栏；深色主题靠层级区分，不靠阴影。
	ColorBG      = text.Color{R: 0x16, G: 0x1A, B: 0x24, A: 0xFF} // 确认的深色底
	ColorTopBar  = text.Color{R: 0x1B, G: 0x21, B: 0x2E, A: 0xFF}
	ColorPanel   = text.Color{R: 0x1D, G: 0x23, B: 0x30, A: 0xFF}
	ColorPanelHi = text.Color{R: 0x22, G: 0x29, B: 0x38, A: 0xFF}
	ColorBottom  = text.Color{R: 0x19, G: 0x1E, B: 0x29, A: 0xFF}
	ColorStatus  = text.Color{R: 0x12, G: 0x16, B: 0x1F, A: 0xFF}
	ColorScrim   = text.Color{R: 0x00, G: 0x00, B: 0x00, A: 0xA0}

	// 边线：主边线与弱分隔线。
	ColorBorder = text.Color{R: 0x2C, G: 0x35, B: 0x46, A: 0xFF}
	ColorLine   = text.Color{R: 0x24, G: 0x2C, B: 0x3A, A: 0xFF}

	// 文字层级。
	ColorText  = text.Color{R: 0xE6, G: 0xEA, B: 0xF2, A: 0xFF}
	ColorMuted = text.Color{R: 0x98, G: 0xA3, B: 0xB3, A: 0xFF}
	ColorDim   = text.Color{R: 0x6F, G: 0x7A, B: 0x8A, A: 0xFF}

	// 强调色：深电蓝（用户 2027-01-02 选定）。Hover/Soft 是同色系的亮/暗阶。
	ColorAccent     = text.Color{R: 0x2B, G: 0x6B, B: 0xFF, A: 0xFF}
	ColorAccentSoft = text.Color{R: 0x1F, G: 0x3A, B: 0x73, A: 0xFF}

	// 控件表面。
	ColorButton      = text.Color{R: 0x22, G: 0x2A, B: 0x39, A: 0xFF}
	ColorButtonHover = text.Color{R: 0x2C, G: 0x36, B: 0x49, A: 0xFF}

	// 语义色。
	ColorDirty  = text.Color{R: 0xF2, G: 0xB8, B: 0x4B, A: 0xFF}
	ColorDanger = text.Color{R: 0xF0, G: 0x71, B: 0x78, A: 0xFF}
)

// 字体/样式 token。
//
// UI 主字体用 Sans（Windows 上 go-glyph 解析为 Segoe UI）；终端/等宽用
// Consolas（本机已确认可用；Cascadia Mono 也装了，后续可按设置换）。
// 2027-01-02 用户反馈：原 13px 太小，全部拉到 24px（壳层字体下限）。
// 字号 24 是当前壳层的统一值；顶栏/状态栏/抽屉头部的高度也已随之加大。
var (
	StyleUI      = text.Style{FontName: "Sans 24", Color: ColorText}
	StyleUIBold  = text.Style{FontName: "Sans 24", Color: ColorText, Bold: true}
	StyleUIMuted = text.Style{FontName: "Sans 24", Color: ColorMuted}
	StyleUIMono  = text.Style{FontName: "Consolas 24", Color: ColorText}
)
