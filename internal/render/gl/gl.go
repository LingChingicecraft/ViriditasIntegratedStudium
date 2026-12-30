// Package gl 是 VIS 的 OpenGL 3.3 core 入口绑定层（设计文档 §9.5 / B1 结论）。
//
// 为什么不用 go-gl/gl：它在当前版本依赖 cgo，CGO_ENABLED=0 下会被 build
// constraints 排除，与宪法 C1 冲突。B1 探针验证了替代路线：SDL_GL_GetProcAddress
// 取函数指针 + purego.RegisterFunc 运行时绑定，零 cgo 可用。
//
// 本包只绑定 VIS 当前实际用到的入口；新增入口一律在这里显式登记，不做反射，
// 这样每次新增 GL 调用都能在代码评审里看见，而不是藏在运行时字符串里。
//
// 常量与入口分开写：常量是 GL 规范值（永不变），入口是运行时填充的函数变量。
// 绑定失败（某个 gl* 找不到）直接返回错误，让调用方在启动期就失败，而不是等到
// 第一次绘制才崩。
//
// 包内不加锁：GL 调用必须在持有 context 的线程（主线程）上进行，这是 SDL/GL
// 的使用约定，不是本包要解决的并发问题。若将来有多线程渲染需求，应在调用方
// 用 make-current 切换，而不是在这里加锁。
package gl

import (
	"fmt"
	"unsafe"

	"github.com/Zyko0/go-sdl3/sdl"
	"github.com/ebitengine/purego"
)

// GL 常量（core 3.3）。值来自 glcorearb.h，不要凭记忆改。
const (
	// Version 等四个是 glGetString 的 name。
	Version                = 0x1F02
	Renderer               = 0x1F01
	Vendor                 = 0x1F00
	ShadingLanguageVersion = 0x8B8C

	// 以下三个是 glGetIntegerv 的 pname。
	MajorVersion       = 0x821B
	MinorVersion       = 0x821C
	ContextProfileMask = 0x9126

	// ContextProfileCoreBit 是 CONTEXT_PROFILE_MASK 里的 core 位。
	ContextProfileCoreBit = 0x00000001

	// ColorBufferBit 是 glClear 的 mask 位。
	ColorBufferBit = 0x00004000

	// 以下是快照 FBO（动态拖拽用）需要的常量。
	// 快照 = 把默认帧缓冲 1:1 blit 进一个 RGBA8 纹理，再从纹理画回去。
	// 这些常量按用途分组：纹理格式、过滤/环绕、FBO、状态位。
	// 值来自 glcorearb.h；改了这里必须同时改探针 A2b 的对照实现，
	// 否则两边对 GL 状态的理解会分叉。
	Texture2D    uint32 = 0x0DE1
	Rgba8        int32  = 0x8058
	Rgba         uint32 = 0x1908
	UnsignedByte uint32 = 0x1401

	// 纹理过滤/环绕：快照是 1:1 复制，用最近邻即可；环绕必须 clamp。
	// 用线性过滤会在 1:1 时引入不必要的插值（虽然尺寸相同时结果一样），
	// 用 repeat 会在窗口边缘采到对侧像素，产生一条亮线。
	TextureMinFilter uint32 = 0x2801
	TextureMagFilter uint32 = 0x2800
	Nearest          int32  = 0x2600
	TextureWrapS     uint32 = 0x2802
	TextureWrapT     uint32 = 0x2803
	ClampToEdge      int32  = 0x812F

	// 帧缓冲对象（FBO）相关。
	// ReadFramebuffer/DrawFramebuffer 要分开绑：core 3.3 里
	// glBindFramebuffer(GL_FRAMEBUFFER) 会同时影响读写，blit 时容易读错缓冲。
	Framebuffer         uint32 = 0x8D40
	ReadFramebuffer     uint32 = 0x8CA8
	DrawFramebuffer     uint32 = 0x8CA9
	ColorAttachment0    uint32 = 0x8CE0
	FramebufferComplete uint32 = 0x8CD5

	// ScissorTest 是 glEnable/glDisable 的能力位。
	// 快照 blit 前必须关掉它，否则只复制被 scissor 裁过的一部分。
	ScissorTest uint32 = 0x0C11
)

// 运行时绑定的入口。Bind 成功前全部为 nil，调用前必须确保已 Bind。
//
// 这些变量在包级声明、Bind 时填充，是因为 purego.RegisterFunc 需要一个
// 可写地址；调用方直接读变量即可，不需要再包一层函数。
var (
	GetString   func(name uint32) *byte
	GetIntegerv func(pname uint32, data *int32)
	GetError    func() uint32
	Viewport    func(x, y, w, h int32)
	ClearColor  func(r, g, b, a float32)
	Clear       func(mask uint32)
	Enable      func(cap uint32)
	Disable     func(cap uint32)
	Scissor     func(x, y, w, h int32)
	GetStringi  func(name, index uint32) *byte

	// 快照 FBO 相关入口（动态拖拽用）。
	GenTextures            func(n int32, textures *uint32)
	BindTexture            func(target, texture uint32)
	TexImage2D             func(target uint32, level, internalformat, width, height, border int32, format, typ uint32, pixels unsafe.Pointer)
	TexParameteri          func(target, pname uint32, param int32)
	GenFramebuffers        func(n int32, ids *uint32)
	BindFramebuffer        func(target, fb uint32)
	FramebufferTexture2D   func(target, attachment, textarget, texture uint32, level int32)
	CheckFramebufferStatus func(target uint32) uint32
	BlitFramebuffer        func(srcX0, srcY0, srcX1, srcY1, dstX0, dstY0, dstX1, dstY1 int32, mask, filter uint32)
	DeleteFramebuffers     func(n int32, ids *uint32)
	DeleteTextures         func(n int32, ids *uint32)
)

// Bind 通过 SDL_GL_GetProcAddress + purego 绑定所需入口。
//
// 调用前提：GL context 已创建且为 current。否则 SDL_GL_GetProcAddress 可能返回空，
// 绑定会失败。返回错误时不会留下半绑定状态——调用方应视为启动失败。
//
// 入口表是显式的：每行一个 name → 目标变量。新增入口只改这张表。
func Bind() error {
	entries := []struct {
		name string
		dst  any
	}{
		// 基础信息与错误。
		{"glGetString", &GetString},
		{"glGetIntegerv", &GetIntegerv},
		{"glGetError", &GetError},
		// 视口与清屏。
		{"glViewport", &Viewport},
		{"glClearColor", &ClearColor},
		{"glClear", &Clear},
		// 状态开关（P1 先绑，供后续批渲染器用）。
		{"glEnable", &Enable},
		{"glDisable", &Disable},
		{"glScissor", &Scissor},
		// 扩展枚举（P2 查询能力用）。
		{"glGetStringi", &GetStringi},
		// 快照 FBO（动态拖拽的“上一帧”）。
		{"glGenTextures", &GenTextures},
		{"glBindTexture", &BindTexture},
		{"glTexImage2D", &TexImage2D},
		{"glTexParameteri", &TexParameteri},
		{"glGenFramebuffers", &GenFramebuffers},
		{"glBindFramebuffer", &BindFramebuffer},
		{"glFramebufferTexture2D", &FramebufferTexture2D},
		{"glCheckFramebufferStatus", &CheckFramebufferStatus},
		{"glBlitFramebuffer", &BlitFramebuffer},
		{"glDeleteFramebuffers", &DeleteFramebuffers},
		{"glDeleteTextures", &DeleteTextures},
	}
	for _, e := range entries {
		fp := sdl.GL_GetProcAddress(e.name)
		if fp == 0 {
			return fmt.Errorf("GL_GetProcAddress(%q) 返回空", e.name)
		}
		purego.RegisterFunc(e.dst, uintptr(fp))
	}
	return nil
}

// GoString 把 GL 返回的 C 字符串转成 Go 字符串。
//
// GL 返回的是 *byte（C 字符串，NUL 结尾），不能直接用 Go 的 string 转换，
// 所以逐字节读到 NUL 为止。调用方传入 nil 时返回空串，避免崩溃。
func GoString(p *byte) string {
	if p == nil {
		return ""
	}
	var b []byte
	for i := uintptr(0); ; i++ {
		c := *(*byte)(unsafe.Add(unsafe.Pointer(p), i))
		if c == 0 {
			break
		}
		b = append(b, c)
	}
	return string(b)
}

// ContextVersion 返回当前 context 的版本三元组与 core 标志。
//
// 注意：驱动可能报告比请求更高的版本（本机请求 3.3、报告 3.3.0 Core，GLSL 4.60）。
// 调用方应检查“至少 3.3 且 core”，不要要求“恰好 3.3”。
func ContextVersion() (major, minor int32, core bool, err error) {
	if GetIntegerv == nil {
		return 0, 0, false, fmt.Errorf("gl 未绑定：先调用 Bind")
	}
	var mask int32
	GetIntegerv(MajorVersion, &major)
	GetIntegerv(MinorVersion, &minor)
	GetIntegerv(ContextProfileMask, &mask)
	return major, minor, mask&ContextProfileCoreBit != 0, nil
}
