// Batch GL 入口：批渲染器/文本图集需要、但快照路径不需要的 GL 3.3 函数。
//
// 为什么单独一个文件：gl.go 只绑定 P1 早期的信息/清屏/快照入口；批渲染器
// 需要 shader、VAO/VBO、纹理子上传、混合、绘制。把这些入口放在这里，可以
// 按“渲染模块”分组，也不必每次新增 UI 绘制都改基础绑定表。
//
// 依赖约定：调用方必须先调用 gl.Bind（或由 app 保证基础入口已绑定）再调用
// BindBatch；本文件不改动 gl.go 的变量，只补充自己的入口。若基础入口缺失，
// Renderer 会在 NewRenderer 早期报错，而不是在第一次画字时 panic。
//
// 入口表是显式的（不做反射/字符串猜测）；新增 GL 调用必须在这里登记，和
// gl.go 的纪律一致。所有常量值来自 glcorearb.h，不要凭记忆改。
//
// 坐标/矩阵：批渲染器用 orthoColumnMajor（见 render/renderer.go）把像素坐标
// (0,0 左上, +y 向下) 映射到 NDC；矩阵平移项在 data[12]/data[13]（列主序），
// 这是 D1 探针预置检查过的陷阱。UniformMatrix4fv 的 transpose 传 0。
//
// 入口分组说明（便于排查“哪个绑定为空”）：
//
//	shader/program：CreateShader/ShaderSource/CompileShader/GetShaderiv/
//	                GetShaderInfoLog/CreateProgram/AttachShader/LinkProgram/
//	                GetProgramiv/GetProgramInfoLog/DeleteShader/DeleteProgram
//	program 参数：GetUniformLocation/UniformMatrix4fv/Uniform1i/UseProgram
//	VAO/VBO：GenVertexArrays/BindVertexArray/GenBuffers/BindBuffer/BufferData/
//	         VertexAttribPointer/EnableVertexAttribArray/DeleteBuffers/
//	         DeleteVertexArrays
//	纹理：TexSubImage2D/PixelStorei（GenTextures/BindTexture/TexImage2D/
//	      TexParameteri/DeleteTextures 已在 gl.go 的基础表里）
//	状态：ActiveTexture/BlendFunc（Enable/Disable 也在 gl.go）
//	绘制：DrawArrays
//
// 为什么基础表和新表分开绑定：
//  1. 快照路径不需要 shader/VAO；它已经在 P1 早期稳定，不应该因为 UI 引入
//     更多启动失败点而被迫重测；
//  2. 渲染器初始化是显式的一步（NewRenderer），它调用 BindBatch；如果某个
//     入口缺失，错误只影响 UI 初始化，能明确定位；
//  3. 这样 gl.go 的注释/绑定纪律保持原样，新增入口集中在本文件顶部。
//
// 为什么用 *uint32 作为 Gen* 的输出参数：
//
//	GL 的 glGenTextures(n, GLuint*) 需要可写内存；purego 绑定用 Go 变量地址。
//	调用前必须保证变量已声明；本文件只声明函数指针，具体临时变量由调用方传。
//
// 为什么用 Delete* 函数：
//
//	Close 时必须释放 shader/program/VAO/VBO；否则窗口打开/关闭多次（smoke/测试）
//	会泄漏 GL 对象。程序退出时驱动可能回收，但显式释放更符合探针纪律。
//
// 为什么 UniformMatrix4fv 的 transpose 用 gl.False（uint8(0)）：
//
//	Go 计算出的矩阵已经是列主序；如果传 1（转置），平移项会跑到错误位置，
//	D1 预置的矩阵陷阱就会复现。保持 0 是正确性要求，不是性能取舍。
//
// 为什么不在本文件做错误检查（glGetError）：
//
//	每次绘制后读 GL error 会同步驱动（性能差）；D1 用读回/包围盒验证正确性，
//	运行期只保证初始化失败早报。若以后出现难查的绘制错误，再在 debug 构建
//	加 glGetError 采样。
//
// 与探针的关系：
//
//	p12_batchrender 的绑定表是本文件的来源；常量/签名必须与探针对齐，
//	但本文件只绑定 VIS 实际用到的入口（不引入 glReadPixels 等探针专用函数）。
//
// 失败定位：
//
//	BindBatch 返回的 bindError 带函数名；看到“GL_GetProcAddress(...) 返回空”
//	时先确认 SDL3.dll 版本与 GL context 是否创建成功；若初始化成功但绘制异常，
//	先查 renderer 的矩阵/白纹理/图集上传，再查本文件是否漏绑（nil 调用会
//	更早 panic，信息通常比绘制错位直接）。
package gl

import (
	"unsafe"

	"github.com/Zyko0/go-sdl3/sdl"
	"github.com/ebitengine/purego"
)

// 批渲染需要的 GL 常量（core 3.3）。
const (
	// 着色器阶段与编译状态。
	VertexShader   uint32 = 0x8B31
	FragmentShader uint32 = 0x8B30
	CompileStatus  uint32 = 0x8B81
	LinkStatus     uint32 = 0x8B82

	// 顶点缓冲/绘制模式。
	ArrayBuffer uint32 = 0x8892
	DynamicDraw uint32 = 0x88E8
	Triangles   uint32 = 0x0004
	Float       uint32 = 0x1406

	// 纹理单元与混合。
	Texture0         uint32 = 0x84C0
	Blend            uint32 = 0x0BE2
	SrcAlpha         uint32 = 0x0302
	OneMinusSrcAlpha uint32 = 0x0303
	False            uint8  = 0

	// 纹理上传的像素存储状态。
	UnpackAlign     uint32 = 0x0CF5
	UnpackRowLength uint32 = 0x0D02
)

// 批渲染运行时绑定的入口；BindBatch 成功前全部为 nil。
var (
	CreateShader        func(typ uint32) uint32
	ShaderSource        func(shader uint32, count int32, str **byte, length *int32)
	CompileShader       func(shader uint32)
	GetShaderiv         func(shader uint32, pname uint32, params *int32)
	GetShaderInfoLog    func(shader uint32, bufSize int32, length *int32, infoLog *byte)
	CreateProgram       func() uint32
	AttachShader        func(program, shader uint32)
	LinkProgram         func(program uint32)
	GetProgramiv        func(program uint32, pname uint32, params *int32)
	GetProgramInfoLog   func(program uint32, bufSize int32, length *int32, infoLog *byte)
	UseProgram          func(program uint32)
	GetUniformLocation  func(program uint32, name *byte) int32
	UniformMatrix4fv    func(location, count int32, transpose uint8, value *float32)
	Uniform1i           func(location, v0 int32)
	GenVertexArrays     func(n int32, arrays *uint32)
	BindVertexArray     func(array uint32)
	GenBuffers          func(n int32, buffers *uint32)
	BindBuffer          func(target uint32, buffer uint32)
	BufferData          func(target uint32, size uintptr, data unsafe.Pointer, usage uint32)
	VertexAttribPointer func(index uint32, size int32, typ uint32, normalized uint8, stride int32, pointer uintptr)
	EnableVertexAttrib  func(index uint32)
	ActiveTexture       func(texture uint32)
	BlendFunc           func(sfactor, dfactor uint32)
	TexSubImage2D       func(target uint32, level, xoffset, yoffset, width, height int32, format, typ uint32, pixels unsafe.Pointer)
	PixelStorei         func(pname uint32, param int32)
	DrawArrays          func(mode uint32, first, count int32)
	DeleteBuffers       func(n int32, buffers *uint32)
	DeleteVertexArrays  func(n int32, arrays *uint32)
	DeleteShader        func(shader uint32)
	DeleteProgram       func(program uint32)
)

// BindBatch 绑定批渲染入口。
//
// 调用顺序：app.Run 在 gl.Bind 之后、创建 Renderer 之前调用（或由
// NewRenderer 调用）。任何 gl* 找不到都返回错误，启动失败而不是运行时崩。
func BindBatch() error {
	entries := []struct {
		name string
		dst  any
	}{
		{"glCreateShader", &CreateShader},
		{"glShaderSource", &ShaderSource},
		{"glCompileShader", &CompileShader},
		{"glGetShaderiv", &GetShaderiv},
		{"glGetShaderInfoLog", &GetShaderInfoLog},
		{"glCreateProgram", &CreateProgram},
		{"glAttachShader", &AttachShader},
		{"glLinkProgram", &LinkProgram},
		{"glGetProgramiv", &GetProgramiv},
		{"glGetProgramInfoLog", &GetProgramInfoLog},
		{"glUseProgram", &UseProgram},
		{"glGetUniformLocation", &GetUniformLocation},
		{"glUniformMatrix4fv", &UniformMatrix4fv},
		{"glUniform1i", &Uniform1i},
		{"glGenVertexArrays", &GenVertexArrays},
		{"glBindVertexArray", &BindVertexArray},
		{"glGenBuffers", &GenBuffers},
		{"glBindBuffer", &BindBuffer},
		{"glBufferData", &BufferData},
		{"glVertexAttribPointer", &VertexAttribPointer},
		{"glEnableVertexAttribArray", &EnableVertexAttrib},
		{"glActiveTexture", &ActiveTexture},
		{"glBlendFunc", &BlendFunc},
		{"glTexSubImage2D", &TexSubImage2D},
		{"glPixelStorei", &PixelStorei},
		{"glDrawArrays", &DrawArrays},
		{"glDeleteBuffers", &DeleteBuffers},
		{"glDeleteVertexArrays", &DeleteVertexArrays},
		{"glDeleteShader", &DeleteShader},
		{"glDeleteProgram", &DeleteProgram},
	}
	for _, e := range entries {
		fp := sdl.GL_GetProcAddress(e.name)
		if fp == 0 {
			return &bindError{name: e.name}
		}
		purego.RegisterFunc(e.dst, uintptr(fp))
	}
	return nil
}

// bindError 是绑定失败时的错误类型；避免本文件 import fmt 只为拼字符串。
type bindError struct {
	name string
}

// Error 实现 error。
func (e *bindError) Error() string {
	return "GL_GetProcAddress(" + e.name + ") 返回空"
}
