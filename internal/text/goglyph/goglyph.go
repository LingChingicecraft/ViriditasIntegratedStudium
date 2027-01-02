// Package goglyph 是 go-glyph 到 VIS text 接口的适配层。
//
// 它做两件事：
//  1. 把 glyph.DrawBackend 的文本绘制调用翻译成 text.Backend 的 GPU 调用；
//  2. 把 text.Style 翻译成 glyph.TextConfig，调用 go-glyph 的 Layout/Draw。
//
// 为什么单独一层：设计裁定（《06》§9.5）要求 text 接口留在 internal/text，
// go-glyph 适配放在 internal/text/goglyph；这样未来降档到 go-text 时，UI 和
// render 不需要改。go-glyph 的 v0.x API 变化也只影响本文件。
//
// 当前只使用 go-glyph 的公开 API：
//   - NewTextSystem；AddFontFile；DrawText；TextWidth；FontHeight；Commit；Free。
//   - 实现 glyph.DrawBackend 的全部必须方法，以及可选的 RectTextureUpdater /
//     TransformedFillBackend 扩展（否则 D1 的“立即上传脏矩形”不生效）。
//
// 字体由调用方（app）注册：系统字体文件路径在 Windows 上固定，app 负责
// 容错（缺字体不阻止启动，但会记录日志/退化）。本包不猜字体路径。
//
// 线程：和 go-glyph/GL 一样，只在主线程调用。
//
// 实现说明：
//   - New 负责用 backend 包装创建 glyph.TextSystem；包装器实现 DrawBackend
//     与可选扩展接口（RectTextureUpdater/TransformedFillBackend），这样
//     go-glyph 会把脏矩形立即上传，避免文字第一帧空白；
//   - Draw 使用 NoHitTesting=true：壳层标签不需要选区/光标命中；
//   - Block.Width=-1：单行、不换行；按钮/标签的裁切由控件层负责；
//   - Bold 走 TypefaceBold；字号/族留在 FontName（例如 "Sans 13"）；
//   - 颜色由 text.Style.Color 传入，经 glyph.Color 的 RGBA 传下去；
//   - Free 会调用 glyph.TextSystem.Free，进而通过 backend 删除图集纹理。
//
// 字体约定：
//   - 本包不硬编码字体文件；app 的 loadUIFonts 负责注册 Windows 系统字体；
//   - UI 字体名由 ui/theme.go 的 token 给出（Sans 13 / Consolas 13）；
//   - CJK fallback（msyh/simhei）必须在 app 注册，否则中文会缺字。
//
// 错误处理：
//   - NewTextSystem/AddFontFile/Draw/TextWidth/FontHeight 的错误包装后返回；
//   - 壳层 Draw 对文本错误采取“继续画其他元素”的策略，不因一个标签失败
//     让窗口黑掉；但启动期 New/字体注册失败会阻止 app.Run（避免全黑）。
//
// 为什么保留 Transformed 方法：
//   - go-glyph 的 DrawBackend 接口要求实现；P1 壳层不旋转文字，但 C1 探针
//     验证过接口；保留方法可避免未来加旋转时改接口；
//   - render 当前按轴对齐绘制（不应用仿射），这是已知限制。
//
// 测试策略：
//   - 本包没有 GPU 单元测试；C1 探针已用 recording backend 验证 go-glyph；
//   - 应用层用 smoke 与字体加载错误覆盖；真实字形显示需人工/截图验收。
//
// 维护约定：
//   - 新增 text.Style 字段时，同步更新 textCfg；
//   - 升级 go-glyph 时先跑 vis-probes/p10_goglyph 与 p12_batchrender；
//   - 不要把 UI 语义（按钮/抽屉）带进本包；它只是文本适配。
package goglyph

import (
	"fmt"

	textpkg "github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/text"
	"github.com/go-gui-org/go-glyph"
)

// backend 把 go-glyph 的类型转换成 text 包的类型。
//
// 叫 backend 而不是 glyphBackend：包内只有它，名字短；方法签名必须与
// glyph.DrawBackend 完全一致，否则 NewTextSystem 不接受。
type backend struct {
	// be 是真正的 GPU 后端（internal/render.Renderer）。
	be textpkg.Backend
}

// NewTexture 把文本图集页的分配转发给渲染器。
func (b *backend) NewTexture(width, height int) glyph.TextureID {
	return glyph.TextureID(b.be.NewTexture(width, height))
}

// UpdateTexture 上传整页 RGBA 数据（go-glyph 在整页重建时使用）。
func (b *backend) UpdateTexture(id glyph.TextureID, data []byte) {
	b.be.UpdateTexture(textpkg.TextureID(id), data)
}

// UpdateTextureRect 上传脏矩形；go-glyph 在每帧新字形栅格化后调用。
func (b *backend) UpdateTextureRect(id glyph.TextureID, data []byte, srcStride, x, y, w, h int) {
	b.be.UpdateTextureRect(textpkg.TextureID(id), data, srcStride, x, y, w, h)
}

// DeleteTexture 释放图集纹理。
func (b *backend) DeleteTexture(id glyph.TextureID) {
	b.be.DeleteTexture(textpkg.TextureID(id))
}

// DrawTexturedQuad 画一个 glyph/图集 quad（src/dst 为像素矩形）。
func (b *backend) DrawTexturedQuad(id glyph.TextureID, src, dst glyph.Rect, c glyph.Color) {
	b.be.DrawTexturedQuad(textpkg.TextureID(id), toRect(src), toRect(dst), toColor(c))
}

// DrawFilledRect 画实心矩形（go-glyph 的 underline/背景等会走这里）。
func (b *backend) DrawFilledRect(dst glyph.Rect, c glyph.Color) {
	b.be.DrawFilledRect(toRect(dst), toColor(c))
}

// DrawTexturedQuadTransformed 是 go-glyph 的旋转/仿射文本路径。
//
// P1 UI 不旋转文字；这里仍转换仿射参数，render 当前会忽略变换并按轴对齐画
// （与 D1 的最小实现一致）。未来支持旋转时只需要改 render，不需要改本层。
func (b *backend) DrawTexturedQuadTransformed(id glyph.TextureID, src, dst glyph.Rect, c glyph.Color, t glyph.AffineTransform) {
	b.be.DrawTexturedQuadTransformed(textpkg.TextureID(id), toRect(src), toRect(dst), toColor(c), toAffine(t))
}

// DrawFilledRectTransformed 是 TransformedFillBackend 的扩展方法。
func (b *backend) DrawFilledRectTransformed(dst glyph.Rect, c glyph.Color, t glyph.AffineTransform) {
	b.be.DrawFilledRectTransformed(toRect(dst), toColor(c), toAffine(t))
}

// DPIScale 与渲染器保持一致；Windows 实测窗口点=像素，当前为 1。
func (b *backend) DPIScale() float32 {
	return b.be.DPIScale()
}

// System 是 go-glyph 的封装，满足 text.System。
//
// 生命周期：New → AddFontFile* → Draw/Width → Commit → Free。
// 所有文本绘制最终都由 go-glyph 的 TextSystem 完成。
type System struct {
	ts *glyph.TextSystem
}

// New 创建文本系统；backend 由调用方提供（通常是 render.Renderer）。
func New(be textpkg.Backend) (*System, error) {
	if be == nil {
		return nil, fmt.Errorf("goglyph: backend 为 nil")
	}
	ts, err := glyph.NewTextSystem(&backend{be: be})
	if err != nil {
		return nil, fmt.Errorf("go-glyph NewTextSystem: %w", err)
	}
	return &System{ts: ts}, nil
}

// AddFontFile 注册一个字体文件。
//
// 字体缺失由调用方决定是否致命；本方法只把 go-glyph 的错误原样返回。
func (s *System) AddFontFile(path string) error {
	return s.ts.AddFontFile(path)
}

// Draw 在 (x,y) 绘制一行文本。
//
// 用 NoHitTesting=true：UI 标签不需要选区/光标命中，省掉 go-glyph 的命中数据。
// Block.Width=-1 表示不换行；按钮/标签的裁切由 UI 自己控制（P1 不做省略号）。
func (s *System) Draw(x, y float32, str string, style textpkg.Style) error {
	cfg := textCfg(style)
	if err := s.ts.DrawText(x, y, str, cfg); err != nil {
		return fmt.Errorf("go-glyph DrawText(%q): %w", str, err)
	}
	return nil
}

// Width 测量文本宽度（像素）；用于居中/按钮宽度。
func (s *System) Width(str string, style textpkg.Style) (float32, error) {
	w, err := s.ts.TextWidth(str, textCfg(style))
	if err != nil {
		return 0, fmt.Errorf("go-glyph TextWidth(%q): %w", str, err)
	}
	return w, nil
}

// FontHeight 返回样式行高（像素）。
func (s *System) FontHeight(style textpkg.Style) (float32, error) {
	h, err := s.ts.FontHeight(textCfg(style))
	if err != nil {
		return 0, fmt.Errorf("go-glyph FontHeight: %w", err)
	}
	return h, nil
}

// Commit 提交本帧图集脏矩形；必须在 Flush 前调用。
func (s *System) Commit() {
	s.ts.Commit()
}

// Free 释放 go-glyph 文本系统；会通过 backend 删除图集纹理。
func (s *System) Free() {
	s.ts.Free()
}

// textCfg 把 text.Style 翻译成 go-glyph 的 TextConfig。
func textCfg(style textpkg.Style) glyph.TextConfig {
	ts := glyph.TextStyle{
		FontName: style.FontName,
		Color:    glyph.Color{R: style.Color.R, G: style.Color.G, B: style.Color.B, A: style.Color.A},
	}
	if style.Bold {
		ts.Typeface = glyph.TypefaceBold
	}
	return glyph.TextConfig{
		Style: ts,
		// Width=-1 关闭自动换行；UI 只画单行标签。
		Block:        glyph.BlockStyle{Width: -1},
		NoHitTesting: true,
	}
}

// toRect 把 go-glyph 矩形转成本包矩形。
func toRect(r glyph.Rect) textpkg.Rect {
	return textpkg.Rect{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height}
}

// toColor 把 go-glyph 颜色转成本包颜色。
func toColor(c glyph.Color) textpkg.Color {
	return textpkg.Color{R: c.R, G: c.G, B: c.B, A: c.A}
}

// toAffine 把 go-glyph 的仿射变换转成本包表示。
func toAffine(t glyph.AffineTransform) textpkg.Affine {
	return textpkg.Affine{XX: t.XX, XY: t.XY, YX: t.YX, YY: t.YY, X0: t.X0, Y0: t.Y0}
}
