// Package render 是 VIS 的渲染层：批渲染器、glyph atlas、快照。
//
// 当前 P1 阶段只实现快照（Snapshot），它是动态拖拽的基础设施：
// 事件观察者需要在模态拖拽期间补帧，而非拖拽的暴露事件只需要把上一帧
// 1:1 画回去（A2b 探针的“快照 + 信箱黑”方案）。
//
// 快照的实现完全按探针 A2b 验证过的路线：
//   - 一个与窗口像素尺寸一致的 RGBA8 纹理 + FBO；
//   - 每帧把默认帧缓冲 1:1 blit 进 FBO（Capture）；
//   - 需要时清成黑色，再把纹理 1:1 锚在左上角 blit 回默认帧缓冲（Redraw）。
//
// 为什么用 blit 而不是 glCopyTexImage：blit 是 GL 3.3 core 的标准路径，
// 不依赖已废弃的拷贝纹理；A2b 在本机（AMD）上实测通过。
package render

import (
	"fmt"

	"github.com/LingChingicecraft/ViriditasIntegratedStudium/internal/render/gl"
)

// Snapshot 保存“上一帧”的像素副本，供非拖拽暴露时快速重画。
//
// 生命周期：NewSnapshot 创建空对象；首次 Capture 时按窗口尺寸建 FBO；
// 窗口尺寸变化时 Ensure 会重建；Delete 释放 GL 资源（退出时调用）。
type Snapshot struct {
	// fbo 是离屏帧缓冲；tex 是它挂的颜色纹理。
	// 两者必须成对创建/删除，否则 GL 对象会泄漏。
	fbo uint32
	tex uint32

	// w/h 是快照的像素尺寸；Capture 时与窗口一致。
	w, h int32

	// valid 表示快照里有没有可用的上一帧。
	// 只有 Capture 成功后才为 true；窗口刚建好、还没画过时为 false。
	valid bool
}

// NewSnapshot 返回一个空快照。此时还没有 GL 对象，可以安全地不调用 Delete。
func NewSnapshot() *Snapshot {
	return &Snapshot{}
}

// Valid 报告快照里是否有可用的上一帧。
func (s *Snapshot) Valid() bool {
	return s.valid && s.fbo != 0
}

// Ensure 保证快照的 FBO/纹理与给定像素尺寸一致。
//
// 尺寸没变就直接返回；变了就销毁旧对象重建。重建时 valid 置 false，
// 因为旧快照的内容尺寸不对，不能拿来重画新窗口（会被拉伸或留黑边）。
//
// 注意：调用方必须持有当前 GL context（主线程）。这里不检查，因为
// 快照只在渲染路径里使用，而渲染路径本来就要求 context current。
func (s *Snapshot) Ensure(w, h int32) error {
	if w <= 0 || h <= 0 {
		return fmt.Errorf("快照尺寸非法: %dx%d", w, h)
	}
	if s.fbo != 0 && s.w == w && s.h == h {
		return nil
	}
	// 尺寸变了（或首次创建）：先释放旧的，避免 GL 对象泄漏。
	s.Delete()

	var tex uint32
	gl.GenTextures(1, &tex)
	if tex == 0 {
		return fmt.Errorf("glGenTextures 返回 0")
	}
	gl.BindTexture(gl.Texture2D, tex)
	// RGBA8 + 未初始化像素：内容由后面的 blit 填入。
	gl.TexImage2D(gl.Texture2D, 0, gl.Rgba8, w, h, 0, gl.Rgba, gl.UnsignedByte, nil)
	// 1:1 复制用最近邻；环绕必须 clamp，否则边缘会采到对侧像素。
	gl.TexParameteri(gl.Texture2D, gl.TextureMinFilter, gl.Nearest)
	gl.TexParameteri(gl.Texture2D, gl.TextureMagFilter, gl.Nearest)
	gl.TexParameteri(gl.Texture2D, gl.TextureWrapS, gl.ClampToEdge)
	gl.TexParameteri(gl.Texture2D, gl.TextureWrapT, gl.ClampToEdge)
	gl.BindTexture(gl.Texture2D, 0)

	var fbo uint32
	gl.GenFramebuffers(1, &fbo)
	if fbo == 0 {
		// 纹理已创建，失败路径要还回去。
		gl.DeleteTextures(1, &tex)
		return fmt.Errorf("glGenFramebuffers 返回 0")
	}
	gl.BindFramebuffer(gl.Framebuffer, fbo)
	gl.FramebufferTexture2D(gl.Framebuffer, gl.ColorAttachment0, gl.Texture2D, tex, 0)
	status := gl.CheckFramebufferStatus(gl.Framebuffer)
	gl.BindFramebuffer(gl.Framebuffer, 0)
	if status != gl.FramebufferComplete {
		// FBO 不完整（驱动不支持 RGBA8 附件等）：清理后报错，
		// 让调用方决定是否降级（当前选择是启动失败）。
		gl.DeleteFramebuffers(1, &fbo)
		gl.DeleteTextures(1, &tex)
		return fmt.Errorf("staged FBO 不完整: 0x%X", status)
	}

	s.fbo = fbo
	s.tex = tex
	s.w = w
	s.h = h
	// 新 FBO 里还没有内容，不能当“上一帧”用。
	s.valid = false
	return nil
}

// Capture 把默认帧缓冲 1:1 blit 到快照里。
//
// 必须在 SwapWindow 之前调用：Swap 之后默认帧缓冲的内容是未定义的
// （双缓冲交换后后台缓冲可能被清空或复用）。
//
// 用 ReadFramebuffer/DrawFramebuffer 分别绑定，是因为 GL 3.3 core 里
// glBindFramebuffer(GL_FRAMEBUFFER) 会同时影响读写；这里明确分开，
// 避免读到错误的缓冲。
func (s *Snapshot) Capture(w, h int32) error {
	if err := s.Ensure(w, h); err != nil {
		return err
	}
	// scissor 如果开着，blit 也会被裁；快照要整帧，先关掉。
	gl.Disable(gl.ScissorTest)
	gl.BindFramebuffer(gl.ReadFramebuffer, 0)
	gl.BindFramebuffer(gl.DrawFramebuffer, s.fbo)
	// 源/目标矩形相同（0,0,w,h → 0,0,w,h）：1:1 复制，不缩放。
	gl.BlitFramebuffer(0, 0, w, h, 0, 0, w, h, gl.ColorBufferBit, uint32(gl.Nearest))
	// 恢复默认读写缓冲，避免影响后续绘制。
	gl.BindFramebuffer(gl.ReadFramebuffer, 0)
	gl.BindFramebuffer(gl.DrawFramebuffer, 0)
	s.valid = true
	return nil
}

// Redraw 把快照 1:1 画回默认帧缓冲，并清掉快照没覆盖的区域（信箱黑）。
//
// 为什么锚左上而不是居中/缩放：A2b 的结论是“不缩放”——旧帧尺寸和新窗口
// 不一致时，缩放会把旧画面拉变形（日记里的“被拉伸”）；锚左上 + 黑边
// 是引擎刻意接受的观感，用户能明确看出“这是旧帧，窗口还没重画”。
//
// 坐标换算：GL 原点在左下，快照的第 0 行在底部；窗口顶部对应快照的高端，
// 所以源矩形取 [0, s.h-ch] 到 [cw, s.h]，目标矩形取 [0, fh-ch] 到 [cw, fh]。
func (s *Snapshot) Redraw(fw, fh int32) {
	if !s.Valid() || fw <= 0 || fh <= 0 {
		return
	}
	// 先清成黑色（信箱黑）：快照覆盖不到的新区域就是黑的。
	gl.BindFramebuffer(gl.Framebuffer, 0)
	gl.Disable(gl.ScissorTest)
	gl.Viewport(0, 0, fw, fh)
	gl.ClearColor(0, 0, 0, 1)
	gl.Clear(gl.ColorBufferBit)

	// 取快照与窗口的较小尺寸：窗口变小就裁掉右边/下边，变大就留黑。
	cw, ch := s.w, s.h
	if cw > fw {
		cw = fw
	}
	if ch > fh {
		ch = fh
	}
	if cw <= 0 || ch <= 0 {
		return
	}
	gl.BindFramebuffer(gl.ReadFramebuffer, s.fbo)
	gl.BindFramebuffer(gl.DrawFramebuffer, 0)
	gl.BlitFramebuffer(0, s.h-ch, cw, s.h,
		0, fh-ch, cw, fh,
		gl.ColorBufferBit, uint32(gl.Nearest))
	gl.BindFramebuffer(gl.ReadFramebuffer, 0)
	gl.BindFramebuffer(gl.DrawFramebuffer, 0)
}

// Delete 释放快照持有的 GL 对象。可重复调用。
func (s *Snapshot) Delete() {
	if s.fbo != 0 {
		gl.DeleteFramebuffers(1, &s.fbo)
		s.fbo = 0
	}
	if s.tex != 0 {
		gl.DeleteTextures(1, &s.tex)
		s.tex = 0
	}
	s.w, s.h = 0, 0
	s.valid = false
}
