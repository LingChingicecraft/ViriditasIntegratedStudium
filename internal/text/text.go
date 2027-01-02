// Package text 是 VIS 的文本中间件接口。
//
// 这层只定义“一个 UI 需要的文本能力”：画一段文字、量宽度、量行高、提交
// 图集、释放。具体字形整形/栅格化/图集打包由 internal/text/goglyph 适配
// go-glyph；渲染后端（GL 批渲染器）实现 Backend，提供纹理与 quad。
//
// 为什么不直接让 UI import go-glyph：UI 只应该依赖稳定的小接口；go-glyph
// 的 API 还在 v0.x，未来若降档到 go-text + x/image/vector，UI 不需要改。
//
// 为什么 Backend 接口的 Rect/Color 是本包自己的类型（而不是 go-glyph 的）：
// 同样是为了把第三方类型挡在适配层内。render 实现本包的 Backend，goglyph
// 把本包类型翻译成 glyph 类型；依赖方向是：
//
//	ui -> text <- text/goglyph
//	         ^
//	      render
//
// 三者都不反向依赖 UI。
//
// 线程约定：文本绘制必须与 GL 同线程（主线程），与渲染器一致；本包不加锁。
package text

// Color 是 8 位 RGBA 颜色。
//
// 用 uint8 而不是 float32：UI token 用 0xRRGGBB 表示，和 CSS/设计稿一致；
// 渲染器在 addQuad 时再转成 0..1 的 float。A=255 表示不透明。
type Color struct {
	R, G, B, A uint8
}

// Rect 是轴对齐矩形（像素/逻辑坐标，左上原点）。
type Rect struct {
	X, Y, Width, Height float32
}

// TextureID 是不透明纹理句柄；由 Backend.NewTexture 返回。
//
// 用 uint64 而不是 uint32：对应 go-glyph 的 TextureID；GL 纹理对象本身是
// uint32，渲染器在内部转换。调用方只需要原样传回。
type TextureID uint64

// Affine 是二维仿射变换；字段与 go-glyph 的同名类型一致。
//
// UI P1 不做旋转/倾斜，只保留类型以适配 go-glyph 的 DrawBackend 可选接口；
// 渲染器在未实现变换时按轴对齐绘制（当前就是这样）。
type Affine struct {
	XX, XY, YX, YY, X0, Y0 float32
}

// Backend 是文本系统需要的 GPU 能力。
//
// 由 internal/render.Renderer 实现。方法不需要区分“文本纹理”和“实心矩形”：
// 图集纹理与 1x1 白纹理都通过同一批渲染器画 quad。
//
// 为什么包含 UpdateTextureRect：go-glyph 如果发现后端实现 RectTextureUpdater，
// 会在每帧字形栅格化后立即上传脏矩形，避免 glyph 第一帧空白/整页上传；
// 这是 D1/C1 探针验证过的做法。
type Backend interface {
	// NewTexture 分配一张 RGBA 纹理并返回句柄。
	NewTexture(width, height int) TextureID
	// UpdateTexture 上传整张纹理的 RGBA 数据（width*height*4 字节）。
	UpdateTexture(id TextureID, data []byte)
	// UpdateTextureRect 只上传纹理的 (x,y,w,h) 子矩形。
	// data 仍是整页数据，srcStride 是一行字节数。
	UpdateTextureRect(id TextureID, data []byte, srcStride, x, y, w, h int)
	// DeleteTexture 释放纹理。
	DeleteTexture(id TextureID)
	// DrawTexturedQuad 画纹理 quad，可带颜色 tint。
	DrawTexturedQuad(id TextureID, src, dst Rect, c Color)
	// DrawFilledRect 画实心矩形（不采样纹理）。
	DrawFilledRect(dst Rect, c Color)
	// DrawTexturedQuadTransformed 画带仿射变换的纹理 quad。
	DrawTexturedQuadTransformed(id TextureID, src, dst Rect, c Color, t Affine)
	// DrawFilledRectTransformed 画带仿射变换的实心矩形。
	DrawFilledRectTransformed(dst Rect, c Color, t Affine)
	// DPIScale 返回当前 DPI 缩放（当前恒为 1；Windows 实测窗口点=像素）。
	DPIScale() float32
}

// Style 是一段文本的样式。
//
// FontName 直接使用 go-glyph/Pango 风格的完整描述，例如 "Sans 13"、
// "Consolas 14"。为什么要直接带字号：go-glyph 的 ResolveFontName/布局都以
// 完整 FontName 为 key；把族和字号拆开再拼反而多一层转换。UI 层用常量
// 集中维护这些字符串。
//
// Bold 走 Typeface 覆盖，而不是在 FontName 里塞 Bold；这样同一个字体族/字号
// 可以共用布局缓存。
type Style struct {
	FontName string
	Color    Color
	Bold     bool
}

// System 是 UI 使用的文本系统接口。
//
// Draw/Width/FontHeight 都需要和当前文本样式匹配；Commit 在每帧文本绘制后
// 调用一次（把图集脏页上传），Free 在退出时调用。
type System interface {
	// Draw 在 (x,y) 左上角绘制文本（不换行，由调用方控制宽度/裁切）。
	Draw(x, y float32, s string, style Style) error
	// Width 返回文本宽度（像素），用于居中/按钮命中。
	Width(s string, style Style) (float32, error)
	// FontHeight 返回该样式的行高（像素）。
	FontHeight(style Style) (float32, error)
	// Commit 提交本帧图集更新（上传脏矩形）。
	Commit()
	// Free 释放文本系统及其纹理。
	Free()
}
