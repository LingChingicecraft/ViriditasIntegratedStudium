// 批渲染器：VIS UI 的 2D 基础（色块 + go-glyph 图集）。
//
// 设计来源：
//   - D1 探针验证了“一个 atlas 纹理 + 一个 batch 画 1000 glyph quad”；
//   - C1 探针验证了 go-glyph 的整形/栅格化/图集接口；
//   - B1 验证了纯 Go（CGO=0）+ SDL_GL_GetProcAddress + purego 的 GL 路线。
//
// 本包实现 text.Backend，供 internal/text/goglyph 驱动 go-glyph。它不知道
// UI 的语义（按钮/抽屉/状态栏），只知道矩形、纹理和颜色。
//
// 顶点格式：pos(2) + uv(2) + color(4)，8 个 float/顶点；纹理相同的 quad 合并
// 到一次 draw call。go-glyph 的图集页是纹理，1x1 白纹理用于实心矩形。
//
// 坐标系：像素坐标，左上原点、+y 向下；orthoColumnMajor 映射到 NDC。
// 矩阵列主序的平移项必须在 data[12]/data[13]（D1 预置陷阱）。GL 的纹理坐标
// 与 draw 的 y 方向由正交矩阵统一处理；快照仍由 render.Snapshot 负责。
//
// 混合：src alpha / one minus src alpha；文字图集的 alpha 与颜色 tint 相乘
// 由 fragment shader 完成。UI 没有透明度动画，颜色 A 基本都是 255。
//
// 为什么不复用 Snapshot：快照是“上一帧”的离屏副本，不负责画新内容；本文件
// 是每帧内容生成器。两者都共用 internal/render/gl 的显式绑定。
//
// 错误处理：
//   - 初始化/着色器编译失败返回错误，app.Run 启动失败；
//   - 每帧绘制错误不返回（GL 调用本身无错误返回；办理验证靠读回/探针）；
//   - Close 允许重复调用；GL 资源必须在 context current 时释放。
//
// 生命周期（调用方必须按这个顺序）：
//
//	NewRenderer()               编译着色器、建 VAO/VBO、建白纹理
//	  → Begin(w,h)              每帧：设投影/视口/混合
//	  → FillRect / Text.Draw     画内容（text 系统再通过本对象当 Backend）
//	  → textSystem.Commit()      上传 glyph 图集脏矩形
//	  → Flush()                  提交当前批次
//	  → Close()                  释放白纹理/VBO/VAO/program
//
// 为什么需要单独 Flush：
//
//	批渲染只在纹理切换时 flush；如果帧最后不 flush，最后一批顶点不会提交。
//	text.Commit 与 Flush 的顺序不能反：Commit 可能上传图集纹理，而图集纹理
//	采样发生在 draw call 时；所以先 Commit，后 Flush。
//
// 为什么 Text 不直接是本文件的方法：
//
//	TextSystem 由 internal/text/goglyph 创建，需要把本对象作为 text.Backend。
//	本文件只负责 GPU；Shell 同时持有 *render.Renderer 与 text.System。
//
// 为什么用白纹理画矩形：
//
//	所有 quad 走同一个 shader；实心矩形用 1x1 白纹理 + 顶点色，避免为矩形
//	再写一个 shader/管道。改颜色只需改顶点色；代价是多一个纹理切换（实际
//	UI 帧内会有白纹理↔图集两次切换，D1 已验证）。
//
// 为什么图集纹理用最近邻：
//
//	1:1 像素对齐的 UI 文字不需要线性插值；最近邻保证像素锐利，且与 D1/C1
//	的图集验证一致（atlas 像素就是最终像素）。缩放窗口不缩放纹理，只改变
//	quad 目标尺寸；如以后做 DPI 文字缩放，再评估线性/距离场。
//
// 为什么没有圆角/阴影：
//
//	P1 壳层只做矩形和文字，圆角/阴影需要 SDF/额外 shader，等视觉规范稳定后
//	再加；当前设计文档也明确不做动画。
//
// 为什么没有字体字形裁剪：
//
//	UI 文本长度由壳层固定（按钮/标签）；长路径/长项目名由后续省略号逻辑处理。
//	现在没有 scissor，文字超出面板会被绘制到相邻区域；在 P1 的占位内容里
//	可以接受，等 filetree/editor 接入时在控件层加裁剪。
//
// 帧内状态注意事项：
//   - Begin 会关 ScissorTest：快照 blit 后可能残留裁剪状态；
//   - Begin 会 Enable(Blend)；Snapshot.Capture/Redraw 自己会关/开 scissor；
//   - 不清屏：清屏由 engine.frame 统一做（保留 clearColor 探针行为）；
//   - 不读回像素：运行期不保存 PNG，CSV/读回属于探针/调试模式。
//
// 资源归属：
//   - white 纹理：Renderer 创建/删除；
//   - glyph 图集纹理：goglyph.System 通过 NewTexture/Update/Delete 管理；
//     app 必须先 tx.Free 再 rd.Close（defer LIFO 保证）；
//   - shader/program/VAO/VBO：Renderer 创建/删除。
//
// 并发/线程：
//
//	所有方法只在主线程（GL context current）调用；没有锁。Shell 的输入
//	处理在主线程，UI 绘制也在主线程；若未来有后台文本布局，只能在 CPU 侧
//	准备数据，不能直接调用这里。
//
// 与 Snapshot 的配合：
//
//	engine.frame 的顺序是：清屏 → Shell.Draw（本文件）→ Snapshot.Capture →
//	Swap。Snapshot 保存完整屏，包括 UI；redrawLastFrame 用于暴露时快速回放。
//	因此本文件不负责黑边/信箱处理。
//
// 调试建议：
//  1. 启动黑屏：先看 NewRenderer 的错误（shader/VAO/白纹理），再看 StartFont；
//  2. 文字方块：检查字体注册/字体名解析；go-glyph 会回退到系统 fallback；
//  3. 文字位置错：检查 TextConfig 的 Block.Width=-1、y 是否为 top-left；
//  4. 颜色错：检查 fragment shader 的 t.rgb * vColor.rgb 与颜色 A 分量；
//  5. 闪烁/残影：确认每帧 Begin 后视图/投影更新，以及 Flush 被调用。
//
// 性能预期（P1 规模）：
//   - 壳层每帧几十个矩形 + 十几个文本标签；通常 <10 draw calls；
//   - 文本布局有 go-glyph 缓存；同字符串/同 style 不重复整形；
//   - 空闲时呼吸循环不画，CPU 不因 UI 增加（B2 目标不变）。
//
// 已知限制：
//   - 未实现仿射旋转；Transformed 方法退化为轴对齐；
//   - 未实现裁剪/省略号；
//   - 未做 DPI 文字缩放（Windows 实测窗口点=像素）；
//   - 无纹理图集上限/多页压力测试（C1/D1 已验证 1000 glyph 单页/单批）。
//
// 代码组织：
//   - 本文件：Renderer（帧、矩形、text.Backend、batch、shader）；
//   - gl/batch.go：新增 GL 入口；
//   - internal/text/goglyph：go-glyph 适配；
//   - internal/ui/shell.go：壳层布局/绘制/输入。
//
// 排错顺序（按影响面从大到小）：
//  1. NewRenderer 失败：看绑定的 GL 名称、shader 编译/链接 log；
//  2. 壳层全黑：确认 Shell.Draw 被 engine.frame 调用、rd/tx 非 nil；
//  3. 有背景无文字：确认 loadUIFonts 注册了字体、Style 字体名可解析；
//  4. 有文字但重叠：确认 Shell 的 layout 与字体测量（字号/行高）；
//  5. 拖拽后残影：确认快照仍包含 UI（frame 顺序不能变）。
//
// 不做的优化（P1）：
//   - 不做顶点缓存/批合并器；壳层 quad 数量很少；
//   - 不做散列纹理缓存；白纹理 + go-glyph 图集够用；
//   - 不做显式 glGetError 检查（只在调试/探针做）；
//   - 不做多线程渲染；SDL/GL 主线程约定优先。
//
// 批渲染与文本图集的交互细节：
//   - go-glyph 的 Renderer 在解析 layout 后可能立刻调用 backend.UpdateTextureRect；
//     本对象的 TextSystem 实现 RectTextureUpdater，所以不会等到 Commit 才上传；
//   - 图集纹理是 NewTexture 创建的 GL 纹理；白纹理是 1x1，两者都在 texSize 表；
//   - addQuad 发现纹理切换会先 flush；因此“矩形→文字→矩形”会产生多次 draw call，
//     但同一图集内 1000 glyph 仍是 1 次（D1 的结论）；
//   - 如果 glyph 图集多页，go-glyph 会按页切纹理；本对象不假设只有一页；
//   - texSize 必须在 DeleteTexture 时删除，否则新纹理复用 GL id 会用错尺寸。
//
// 颜色/alpha：
//   - 白纹理 (255,255,255,255) × 顶点色 = 纯色；图集白字 × 顶点色 = 文字色；
//   - 混合是 straight alpha（SrcAlpha/OneMinusSrcAlpha），不做预乘；
//   - scrim 的黑色 A=0xA0 通过同一 blend 压暗底层，不单独开混合模式。
//
// 坐标细节：
//   - 顶点位置直接使用像素坐标；ortho 把 x∈[0,w] 映到 [-1,1]、y∈[0,h] 映到 [1,-1]；
//   - 纹理 v=0 是 GL 读回时的底行；D1 已用 bbox 校准，此处不再翻转；
//   - 文本 (x,y) 是 layout 左上角，不是基线；Shell 用 FontHeight 做垂直居中；
//   - 窗口最小化时 engine.frame 提前 return，不调用 Begin/Draw。
//
// 错误处理边界：
//   - 编译/链接错误带 info log；启动时直接返回；
//   - 运行时 GL 调用失败通常表现为驱动错误，不在这里同步查询；
//   - Close 里删除对象后把 batch 置 nil，二次 Close 安全；
//   - 若 NewRenderer 在创建白纹理后失败，目前不会清理半成品；该路径只会在
//     驱动异常时出现，重启进程即可；后续可加 best-effort cleanup。
package render

import (
	"fmt"
	"runtime"
	"unsafe"

	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/render/gl"
	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/text"
)

// 顶点着色器：像素坐标 → NDC，传 uv/color 给 fragment。
const vertexSource = `#version 330 core
layout(location = 0) in vec2 aPos;
layout(location = 1) in vec2 aUV;
layout(location = 2) in vec4 aColor;
uniform mat4 uProj;
out vec2 vUV;
out vec4 vColor;
void main() {
    gl_Position = uProj * vec4(aPos, 0.0, 1.0);
    vUV = aUV;
    vColor = aColor;
}
`

// 片元着色器：纹理 RGB 乘 tint，alpha 乘 tint alpha。
//
// 白纹理 (255,255,255,255) → 纯 tint 色块；glyph 图集（白字+alpha）→ 文字色。
const fragmentSource = `#version 330 core
in vec2 vUV;
in vec4 vColor;
uniform sampler2D uAtlas;
out vec4 FragColor;
void main() {
    vec4 t = texture(uAtlas, vUV);
    FragColor = vec4(t.rgb * vColor.rgb, t.a * vColor.a);
}
`

// batch 是 VAO/VBO + 顶点暂存 + 当前纹理。
//
// 一个 batch 只画同一纹理的 quad；遇到纹理切换就 flush。白纹理和 glyph 图集
// 两种纹理在 UI 帧内来回切换，会形成多次 draw call——这是 D1 允许的
// “一个 atlas + 一个白色纹理”的边界，不是问题；1000 glyph 文本本身仍是 1 次。
type batch struct {
	prog     uint32
	projLoc  int32
	atlasLoc int32
	vao      uint32
	vbo      uint32

	// verts 是 8 floats/顶点（2 pos + 2 uv + 4 color）。
	verts   []float32
	current uint32

	// texSize 记录每张纹理的宽高；addQuad 用它算 uv。
	texSize map[uint32][2]int

	// proj 是当前帧的列主序正交矩阵。
	proj [16]float32
}

// Renderer 是 UI 的一帧渲染上下文。
//
// 生命周期：NewRenderer → Begin(w,h) → FillRect/文本系统 Draw → Flush → Close。
// 文本系统（goglyph.System）通过本对象作为 text.Backend 完成图集上传和绘制；
// 因为两者共享同一个 batch，顺序必须是：所有 FillRect/Draw → Commit → Flush。
type Renderer struct {
	batch *batch
	white uint32
}

// NewRenderer 初始化着色器、VAO/VBO 与 1x1 白纹理。
//
// 前提：GL context current，且 gl.Bind（基础入口）+ gl.BindBatch（shader/VAO/
// 纹理子上传入口）已成功。app.Run 按这个顺序调用。
func NewRenderer() (*Renderer, error) {
	if err := gl.BindBatch(); err != nil {
		return nil, err
	}
	prog, err := buildProgram()
	if err != nil {
		return nil, err
	}
	b := &batch{
		prog:     prog,
		projLoc:  gl.GetUniformLocation(prog, cstr("uProj")),
		atlasLoc: gl.GetUniformLocation(prog, cstr("uAtlas")),
		texSize:  map[uint32][2]int{},
	}
	gl.GenVertexArrays(1, &b.vao)
	gl.BindVertexArray(b.vao)
	gl.GenBuffers(1, &b.vbo)
	gl.BindBuffer(gl.ArrayBuffer, b.vbo)
	// 先给一个 0 大小缓冲；实际数据由 flush 时 BufferData 上传。
	gl.BufferData(gl.ArrayBuffer, 0, nil, gl.DynamicDraw)
	const stride = int32(8 * 4)
	// 顶点属性：0 pos、1 uv、2 color（与顶点着色器 layout 一致）。
	gl.EnableVertexAttrib(0)
	gl.VertexAttribPointer(0, 2, gl.Float, 0, stride, 0)
	gl.EnableVertexAttrib(1)
	gl.VertexAttribPointer(1, 2, gl.Float, 0, stride, 2*4)
	gl.EnableVertexAttrib(2)
	gl.VertexAttribPointer(2, 4, gl.Float, 0, stride, 4*4)

	r := &Renderer{batch: b}
	white := r.NewTexture(1, 1)
	if white == 0 {
		return nil, fmt.Errorf("白纹理创建失败")
	}
	r.white = uint32(white)
	r.UpdateTexture(white, []byte{255, 255, 255, 255})
	return r, nil
}

// Begin 设置当前帧的投影、视口与混合状态。
//
// 清屏由调用方（engine.frame）负责；Begin 只处理绘制状态，避免渲染器和
// 主循环对“清屏色”产生两套来源。
func (r *Renderer) Begin(w, h int32) {
	r.batch.proj = orthoColumnMajor(float32(w), float32(h))
	gl.Viewport(0, 0, w, h)
	// 快照 blit 可能留下 scissor；UI 全帧绘制必须关掉。
	gl.Disable(gl.ScissorTest)
	gl.Enable(gl.Blend)
	gl.BlendFunc(gl.SrcAlpha, gl.OneMinusSrcAlpha)
}

// FillRect 画一个实心矩形（UI 背景/边框/按钮）。
func (r *Renderer) FillRect(x, y, w, h float32, c text.Color) {
	r.batch.addQuad(r.white, 0, 0, 1, 1, x, y, w, h, c)
}

// Flush 提交当前 batch 的顶点；必须在所有矩形/文本绘制和 text.Commit 之后。
func (r *Renderer) Flush() {
	r.batch.flush()
}

// Close 释放白纹理、VBO/VAO 和 shader program。可重复调用。
//
// 注意：go-glyph 的图集纹理由 text.System.Free 负责；调用方应先 Free 文本
// 系统，再调用本方法。顺序反了会留下文本纹理。
func (r *Renderer) Close() {
	if r == nil || r.batch == nil {
		return
	}
	if r.white != 0 {
		gl.DeleteTextures(1, &r.white)
		r.white = 0
	}
	if r.batch.vbo != 0 {
		gl.DeleteBuffers(1, &r.batch.vbo)
	}
	if r.batch.vao != 0 {
		gl.DeleteVertexArrays(1, &r.batch.vao)
	}
	if r.batch.prog != 0 {
		gl.DeleteProgram(r.batch.prog)
	}
	r.batch = nil
}

// ---------- text.Backend 实现 ----------

// NewTexture 分配 RGBA8 纹理并登记尺寸。
func (r *Renderer) NewTexture(width, height int) text.TextureID {
	var tex uint32
	gl.GenTextures(1, &tex)
	if tex == 0 {
		return 0
	}
	gl.BindTexture(gl.Texture2D, tex)
	// 图集/白纹理都用最近邻；clamp 防止边缘采样到对侧。
	gl.TexParameteri(gl.Texture2D, gl.TextureMinFilter, gl.Nearest)
	gl.TexParameteri(gl.Texture2D, gl.TextureMagFilter, gl.Nearest)
	gl.TexParameteri(gl.Texture2D, gl.TextureWrapS, gl.ClampToEdge)
	gl.TexParameteri(gl.Texture2D, gl.TextureWrapT, gl.ClampToEdge)
	gl.TexImage2D(gl.Texture2D, 0, gl.Rgba8, int32(width), int32(height), 0,
		gl.Rgba, gl.UnsignedByte, nil)
	r.batch.texSize[tex] = [2]int{width, height}
	return text.TextureID(tex)
}

// UpdateTexture 上传整页 RGBA 数据（go-glyph 整页重建路径）。
func (r *Renderer) UpdateTexture(id text.TextureID, data []byte) {
	tex := uint32(id)
	sz, ok := r.batch.texSize[tex]
	if !ok || len(data) < sz[0]*sz[1]*4 {
		return
	}
	gl.BindTexture(gl.Texture2D, tex)
	gl.PixelStorei(gl.UnpackRowLength, 0)
	gl.PixelStorei(gl.UnpackAlign, 1)
	gl.TexSubImage2D(gl.Texture2D, 0, 0, 0, int32(sz[0]), int32(sz[1]),
		gl.Rgba, gl.UnsignedByte, unsafe.Pointer(&data[0]))
	runtime.KeepAlive(data)
}

// UpdateTextureRect 上传整页中 (x,y,w,h) 的子矩形；data 仍是整页。
func (r *Renderer) UpdateTextureRect(id text.TextureID, data []byte, srcStride, x, y, w, h int) {
	tex := uint32(id)
	sz, ok := r.batch.texSize[tex]
	if !ok || w <= 0 || h <= 0 || srcStride <= 0 || x < 0 || y < 0 || x+w > sz[0] || y+h > sz[1] {
		return
	}
	// 先 compact 成连续缓冲，避免依赖 GL_UNPACK_ROW_LENGTH 的指针偏移；
	// 与 D1 的做法一致，方便 go-glyph 传入“整页 + stride”。
	packed := make([]byte, w*h*4)
	for row := 0; row < h; row++ {
		src := (y+row)*srcStride + x*4
		dst := row * w * 4
		if src+w*4 > len(data) {
			return
		}
		copy(packed[dst:dst+w*4], data[src:src+w*4])
	}
	gl.BindTexture(gl.Texture2D, tex)
	gl.PixelStorei(gl.UnpackRowLength, 0)
	gl.PixelStorei(gl.UnpackAlign, 1)
	gl.TexSubImage2D(gl.Texture2D, 0, int32(x), int32(y), int32(w), int32(h),
		gl.Rgba, gl.UnsignedByte, unsafe.Pointer(&packed[0]))
	runtime.KeepAlive(packed)
}

// DeleteTexture 删除一张纹理并清掉尺寸记录。
func (r *Renderer) DeleteTexture(id text.TextureID) {
	tex := uint32(id)
	gl.DeleteTextures(1, &tex)
	delete(r.batch.texSize, tex)
}

// DrawTexturedQuad 是 go-glyph 的纹理 quad 路径。
func (r *Renderer) DrawTexturedQuad(id text.TextureID, src, dst text.Rect, c text.Color) {
	r.batch.addQuad(uint32(id), src.X, src.Y, src.Width, src.Height,
		dst.X, dst.Y, dst.Width, dst.Height, c)
}

// DrawFilledRect 是 go-glyph 的实心矩形路径（背景/下划线）。
func (r *Renderer) DrawFilledRect(dst text.Rect, c text.Color) {
	r.batch.addQuad(r.white, 0, 0, 1, 1, dst.X, dst.Y, dst.Width, dst.Height, c)
}

// DrawTexturedQuadTransformed 暂不支持仿射，退化为轴对齐 quad。
//
// 为什么可以先退化：当前 UI 无旋转文字；go-glyph 的普通绘制不会走这里。
// 未来编辑器旋转/倾斜文本时再实现真实变换。
func (r *Renderer) DrawTexturedQuadTransformed(id text.TextureID, src, dst text.Rect, c text.Color, _ text.Affine) {
	r.DrawTexturedQuad(id, src, dst, c)
}

// DrawFilledRectTransformed 同样退化为轴对齐矩形。
func (r *Renderer) DrawFilledRectTransformed(dst text.Rect, c text.Color, _ text.Affine) {
	r.DrawFilledRect(dst, c)
}

// DPIScale 返回 1；Windows 实测窗口点=像素（A6）。
func (r *Renderer) DPIScale() float32 { return 1 }

// ---------- batch 内部 ----------

// addQuad 把两个三角形（6 顶点）追加到当前 batch；纹理变化时先 flush。
func (b *batch) addQuad(tex uint32, srcX, srcY, srcW, srcH, dstX, dstY, dstW, dstH float32, c text.Color) {
	if b.current != 0 && b.current != tex {
		b.flush()
	}
	b.current = tex
	sz, ok := b.texSize[tex]
	if !ok || sz[0] == 0 || sz[1] == 0 {
		return
	}
	tw, th := float32(sz[0]), float32(sz[1])
	u0, v0 := srcX/tw, srcY/th
	u1, v1 := (srcX+srcW)/tw, (srcY+srcH)/th
	x0, y0 := dstX, dstY
	x1, y1 := dstX+dstW, dstY+dstH
	r, g, bl, a := float32(c.R)/255, float32(c.G)/255, float32(c.B)/255, float32(c.A)/255
	// 两个三角形绕同一圈（顶点顺序与 D1 相同，避免裁剪/剔除问题）。
	b.verts = append(b.verts,
		x0, y0, u0, v0, r, g, bl, a,
		x1, y0, u1, v0, r, g, bl, a,
		x1, y1, u1, v1, r, g, bl, a,
		x0, y0, u0, v0, r, g, bl, a,
		x1, y1, u1, v1, r, g, bl, a,
		x0, y1, u0, v1, r, g, bl, a,
	)
}

// flush 上传顶点并画一次 draw call；空 batch 直接返回。
func (b *batch) flush() {
	if len(b.verts) == 0 || b.current == 0 {
		return
	}
	gl.BindVertexArray(b.vao)
	gl.BindBuffer(gl.ArrayBuffer, b.vbo)
	gl.BufferData(gl.ArrayBuffer, uintptr(len(b.verts)*4), unsafe.Pointer(&b.verts[0]), gl.DynamicDraw)
	gl.UseProgram(b.prog)
	gl.UniformMatrix4fv(b.projLoc, 1, gl.False, &b.proj[0])
	gl.Uniform1i(b.atlasLoc, 0)
	gl.ActiveTexture(gl.Texture0)
	gl.BindTexture(gl.Texture2D, b.current)
	gl.DrawArrays(gl.Triangles, 0, int32(len(b.verts)/8))
	b.verts = b.verts[:0]
	b.current = 0
}

// orthoColumnMajor 返回像素坐标（左上原点、+y 向下）→ NDC 的列主序矩阵。
//
// 列主序：data[12]=m03（x 平移），data[13]=m13（y 平移）；D1 预置检查过把
// 平移写进 data[3]/data[7] 的错误矩阵会静默丢平移。
func orthoColumnMajor(w, h float32) [16]float32 {
	var m [16]float32
	m[0] = 2 / w
	m[5] = -2 / h
	m[10] = 1
	m[12] = -1
	m[13] = 1
	m[15] = 1
	return m
}

// compileShader 编译一个 GLSL 着色器；失败返回 info log。
func compileShader(typ uint32, src string) (uint32, error) {
	sh := gl.CreateShader(typ)
	buf := append([]byte(src), 0)
	ptr := &buf[0]
	gl.ShaderSource(sh, 1, &ptr, nil)
	runtime.KeepAlive(buf)
	gl.CompileShader(sh)
	var ok int32
	gl.GetShaderiv(sh, gl.CompileStatus, &ok)
	if ok == 0 {
		var logbuf [1024]byte
		var n int32
		gl.GetShaderInfoLog(sh, int32(len(logbuf)), &n, &logbuf[0])
		return 0, fmt.Errorf("shader compile: %s", string(logbuf[:n]))
	}
	return sh, nil
}

// buildProgram 编译并链接着色器；链接成功后删除阶段 shader。
func buildProgram() (uint32, error) {
	vs, err := compileShader(gl.VertexShader, vertexSource)
	if err != nil {
		return 0, err
	}
	fs, err := compileShader(gl.FragmentShader, fragmentSource)
	if err != nil {
		return 0, err
	}
	prog := gl.CreateProgram()
	gl.AttachShader(prog, vs)
	gl.AttachShader(prog, fs)
	gl.LinkProgram(prog)
	var ok int32
	gl.GetProgramiv(prog, gl.LinkStatus, &ok)
	if ok == 0 {
		var logbuf [1024]byte
		var n int32
		gl.GetProgramInfoLog(prog, int32(len(logbuf)), &n, &logbuf[0])
		return 0, fmt.Errorf("program link: %s", string(logbuf[:n]))
	}
	gl.DeleteShader(vs)
	gl.DeleteShader(fs)
	return prog, nil
}

// cstr 把 Go 字符串转成 GL 需要的 NUL 结尾字节指针。
func cstr(s string) *byte {
	b := append([]byte(s), 0)
	return &b[0]
}
