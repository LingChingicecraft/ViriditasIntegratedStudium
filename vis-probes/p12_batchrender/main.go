// VIS 探针 D1：最小批渲染探针。
//
// 问题（设计文档 §6.5 D1）：一个 atlas 纹理 + 一个 batch 画 1000 glyph quad。
// 判决线：网格读回反解包围盒，坐标逐像素对得上（矩阵列主序陷阱预置检查）。
//
// 实现：
//   - SDL3 + OpenGL 3.3 core 窗口（800x600），purego 运行时绑定 GL；
//   - 自写最小 batch：一个 VBO/VAO，顶点格式 pos(2)+uv(2)+color(4)；
//     所有 quad 用同一个 atlas 纹理时合成一个 draw call；
//   - 实现 go-glyph 的 DrawBackend + RectTextureUpdater + TransformedFillBackend，
//     用 go-glyph 的 atlas 作为唯一纹理，绘制 25 行 × 40 个 'M' = 1000 glyph quad；
//   - 矩阵列主序陷阱预置检查：正交矩阵的平移项必须在 data[12]/data[13]，
//     并构造“写错行”的矩阵验证它确实会丢平移；
//   - 读回（glReadPixels）反解包围盒：实心标记 + 10×10 网格 + 1000 glyph 文本。
//
// 本程序是独立探针：不 import VIS，也不被 VIS import。
package main

import (
	"flag"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"github.com/Zyko0/go-sdl3/sdl"
	"github.com/ebitengine/purego"
	"github.com/go-gui-org/go-glyph"
)

const probeTitle = "VIS 探针 D1 · 最小批渲染探针"

// ---------- GL 常量 ----------

const (
	glVertexShader   = 0x8B31
	glFragmentShader = 0x8B30
	glCompileStatus  = 0x8B81
	glLinkStatus     = 0x8B82
	glArrayBuffer    = 0x8892
	glDynamicDraw    = 0x88E8
	glTriangles      = 0x0004
	glFloat          = 0x1406
	glFalse          = 0
	glTexture2D      = 0x0DE1
	glTexture0       = 0x84C0
	glTextureMinFilt = 0x2801
	glTextureMagFilt = 0x2800
	glNearest        = 0x2600
	glClampToEdge    = 0x812F
	glRgba           = 0x1908
	glRgba8          = 0x8058
	glUnsignedByte   = 0x1401
	glBlend          = 0x0BE2
	glSrcAlpha       = 0x0302
	glOneMinusSrcAlp = 0x0303
	glUnpackRowLen   = 0x0D02
	glUnpackAlign    = 0x0CF5
	glColorBufferBit = 0x00004000
	glVersion        = 0x1F02
	glNoError        = 0
)

// ---------- GL 运行时绑定 ----------

var (
	pGetString            func(name uint32) *byte
	pGetError             func() uint32
	pViewport             func(x, y, w, h int32)
	pClearColor           func(r, g, b, a float32)
	pClear                func(mask uint32)
	pEnable               func(cap uint32)
	pDisable              func(cap uint32)
	pBlendFunc            func(sfactor, dfactor uint32)
	pFinish               func()
	pReadPixels           func(x, y, width, height int32, format, typ uint32, pixels unsafe.Pointer)
	pCreateShader         func(typ uint32) uint32
	pShaderSource         func(shader uint32, count int32, str **byte, length *int32)
	pCompileShader        func(shader uint32)
	pGetShaderiv          func(shader uint32, pname uint32, params *int32)
	pGetShaderInfoLog     func(shader uint32, bufSize int32, length *int32, infoLog *byte)
	pCreateProgram        func() uint32
	pAttachShader         func(program, shader uint32)
	pLinkProgram          func(program uint32)
	pGetProgramiv         func(program uint32, pname uint32, params *int32)
	pGetProgramInfoLog    func(program uint32, bufSize int32, length *int32, infoLog *byte)
	pUseProgram           func(program uint32)
	pGetUniformLocation   func(program uint32, name *byte) int32
	pUniformMatrix4fv     func(location, count int32, transpose uint8, value *float32)
	pUniform1i            func(location, v0 int32)
	pGenVertexArrays      func(n int32, arrays *uint32)
	pBindVertexArray      func(array uint32)
	pGenBuffers           func(n int32, buffers *uint32)
	pBindBuffer           func(target uint32, buffer uint32)
	pBufferData           func(target uint32, size uintptr, data unsafe.Pointer, usage uint32)
	pVertexAttribPointer  func(index uint32, size int32, typ uint32, normalized uint8, stride int32, pointer uintptr)
	pEnableVertexAttrib   func(index uint32)
	pGenTextures          func(n int32, textures *uint32)
	pBindTexture          func(target, texture uint32)
	pActiveTexture        func(texture uint32)
	pTexParameteri        func(target, pname uint32, param int32)
	pTexImage2D           func(target uint32, level, internalformat, width, height, border int32, format, typ uint32, pixels unsafe.Pointer)
	pTexSubImage2D        func(target uint32, level, xoffset, yoffset, width, height int32, format, typ uint32, pixels unsafe.Pointer)
	pGetTexImage          func(target uint32, level int32, format, typ uint32, pixels unsafe.Pointer)
	pPixelStorei          func(pname uint32, param int32)
	pDrawArrays           func(mode uint32, first, count int32)
	pDeleteTextures       func(n int32, textures *uint32)
	pDeleteBuffers        func(n int32, buffers *uint32)
	pDeleteVertexArrays   func(n int32, arrays *uint32)
	pDeleteShader         func(shader uint32)
	pDeleteProgram        func(program uint32)
)

func bindGL() error {
	entries := []struct {
		name string
		dst  any
	}{
		{"glGetString", &pGetString}, {"glGetError", &pGetError}, {"glViewport", &pViewport},
		{"glClearColor", &pClearColor}, {"glClear", &pClear}, {"glEnable", &pEnable},
		{"glDisable", &pDisable}, {"glBlendFunc", &pBlendFunc}, {"glFinish", &pFinish},
		{"glReadPixels", &pReadPixels}, {"glCreateShader", &pCreateShader},
		{"glShaderSource", &pShaderSource}, {"glCompileShader", &pCompileShader},
		{"glGetShaderiv", &pGetShaderiv}, {"glGetShaderInfoLog", &pGetShaderInfoLog},
		{"glCreateProgram", &pCreateProgram}, {"glAttachShader", &pAttachShader},
		{"glLinkProgram", &pLinkProgram}, {"glGetProgramiv", &pGetProgramiv},
		{"glGetProgramInfoLog", &pGetProgramInfoLog}, {"glUseProgram", &pUseProgram},
		{"glGetUniformLocation", &pGetUniformLocation}, {"glUniformMatrix4fv", &pUniformMatrix4fv},
		{"glUniform1i", &pUniform1i}, {"glGenVertexArrays", &pGenVertexArrays},
		{"glBindVertexArray", &pBindVertexArray}, {"glGenBuffers", &pGenBuffers},
		{"glBindBuffer", &pBindBuffer}, {"glBufferData", &pBufferData},
		{"glVertexAttribPointer", &pVertexAttribPointer},
		{"glEnableVertexAttribArray", &pEnableVertexAttrib},
		{"glGenTextures", &pGenTextures}, {"glBindTexture", &pBindTexture},
		{"glActiveTexture", &pActiveTexture}, {"glTexParameteri", &pTexParameteri},
		{"glTexImage2D", &pTexImage2D}, {"glTexSubImage2D", &pTexSubImage2D},
		{"glGetTexImage", &pGetTexImage},
		{"glPixelStorei", &pPixelStorei}, {"glDrawArrays", &pDrawArrays},
		{"glDeleteTextures", &pDeleteTextures}, {"glDeleteBuffers", &pDeleteBuffers},
		{"glDeleteVertexArrays", &pDeleteVertexArrays}, {"glDeleteShader", &pDeleteShader},
		{"glDeleteProgram", &pDeleteProgram},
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

func goString(p *byte) string {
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

// ---------- 日志 ----------

var logFile *os.File

func logf(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	fmt.Print(line)
	if logFile != nil {
		_, _ = logFile.WriteString(line)
	}
}

// ---------- 正交矩阵（列主序）与陷阱检查 ----------

// orthoColumnMajor 返回把像素坐标 (0,0 左上, +y 向下) 映到 NDC 的列主序矩阵。
// 列主序：data[12] = m03（x 平移），data[13] = m13（y 平移）。
func orthoColumnMajor(w, h float32) [16]float32 {
	var m [16]float32
	m[0] = 2 / w   // m00
	m[5] = -2 / h  // m11
	m[10] = 1      // m22
	m[12] = -1     // m03: x 平移
	m[13] = 1      // m13: y 平移
	m[15] = 1      // m33
	return m
}

// orthoRowMajorMistake 是 H4 的陷阱：把平移写进 data[3]/data[7]（第 2 行），
// 它只影响 w'/z'，x'/y' 的平移静默丢失。
func orthoRowMajorMistake(w, h float32) [16]float32 {
	m := orthoColumnMajor(w, h)
	m[12], m[13] = 0, 0
	m[3], m[7] = -1, 1
	return m
}

// applyColumnMajor 按列主序把 (x,y,0,1) 乘矩阵，返回 NDC (x/w, y/w)。
func applyColumnMajor(m [16]float32, x, y float32) (float32, float32) {
	nx := m[0]*x + m[4]*y + m[12]
	ny := m[1]*x + m[5]*y + m[13]
	nw := m[3]*x + m[7]*y + m[15]
	if nw == 0 {
		return 0, 0
	}
	return nx / nw, ny / nw
}

// ---------- 最小 batch ----------

type glBatch struct {
	prog      uint32
	projLoc   int32
	atlasLoc  int32
	vao, vbo  uint32
	verts     []float32 // 8 floats/vertex: x,y,u,v,r,g,b,a
	current   uint32
	quads     int
	drawCalls int
	texSize   map[uint32][2]int
	whiteTex  uint32
	proj      [16]float32
	fbW, fbH  int

	uploads     int
	rectUploads int
	uploadBytes int
}

func (b *glBatch) addQuad(tex uint32, srcX, srcY, srcW, srcH, dstX, dstY, dstW, dstH float32, r, g, bl, a float32) {
	if b.current != 0 && b.current != tex {
		b.flush()
	}
	b.current = tex
	sz := b.texSize[tex]
	if sz[0] == 0 || sz[1] == 0 {
		return
	}
	tw, th := float32(sz[0]), float32(sz[1])
	u0, v0 := srcX/tw, srcY/th
	u1, v1 := (srcX+srcW)/tw, (srcY+srcH)/th
	x0, y0 := dstX, dstY
	x1, y1 := dstX+dstW, dstY+dstH
	// 两个三角形，顶点顺序绕一圈（H9 的扇形序教训同样适用于三角形条带）。
	b.verts = append(b.verts,
		x0, y0, u0, v0, r, g, bl, a,
		x1, y0, u1, v0, r, g, bl, a,
		x1, y1, u1, v1, r, g, bl, a,
		x0, y0, u0, v0, r, g, bl, a,
		x1, y1, u1, v1, r, g, bl, a,
		x0, y1, u0, v1, r, g, bl, a,
	)
	b.quads++
}

func (b *glBatch) flush() {
	if len(b.verts) == 0 || b.current == 0 {
		return
	}
	pBindVertexArray(b.vao)
	pBindBuffer(glArrayBuffer, b.vbo)
	pBufferData(glArrayBuffer, uintptr(len(b.verts)*4), unsafe.Pointer(&b.verts[0]), glDynamicDraw)
	pUseProgram(b.prog)
	pUniformMatrix4fv(b.projLoc, 1, glFalse, &b.proj[0])
	pUniform1i(b.atlasLoc, 0)
	pActiveTexture(glTexture0)
	pBindTexture(glTexture2D, b.current)
	pDrawArrays(glTriangles, 0, int32(len(b.verts)/8))
	b.drawCalls++
	b.verts = b.verts[:0]
	b.current = 0
}

// ---------- go-glyph backend ----------

type glBackend struct {
	batch *glBatch
}

func (b *glBackend) NewTexture(w, h int) glyph.TextureID {
	var tex uint32
	pGenTextures(1, &tex)
	pBindTexture(glTexture2D, tex)
	pTexParameteri(glTexture2D, glTextureMinFilt, glNearest)
	pTexParameteri(glTexture2D, glTextureMagFilt, glNearest)
	pTexParameteri(glTexture2D, 0x2802, glClampToEdge) // GL_TEXTURE_WRAP_S
	pTexParameteri(glTexture2D, 0x2803, glClampToEdge) // GL_TEXTURE_WRAP_T
	pPixelStorei(glUnpackAlign, 1)
	pTexImage2D(glTexture2D, 0, glRgba8, int32(w), int32(h), 0, glRgba, glUnsignedByte, nil)
	id := glyph.TextureID(tex)
	b.batch.texSize[uint32(id)] = [2]int{w, h}
	return id
}

func (b *glBackend) UpdateTexture(id glyph.TextureID, data []byte) {
	sz := b.batch.texSize[uint32(id)]
	if sz[0] == 0 || sz[1] == 0 || len(data) < sz[0]*sz[1]*4 {
		return
	}
	pBindTexture(glTexture2D, uint32(id))
	pPixelStorei(glUnpackRowLen, 0)
	pPixelStorei(glUnpackAlign, 1)
	pTexSubImage2D(glTexture2D, 0, 0, 0, int32(sz[0]), int32(sz[1]), glRgba, glUnsignedByte, unsafe.Pointer(&data[0]))
	b.batch.uploads++
	b.batch.uploadBytes += len(data)
	runtime.KeepAlive(data)
}

func (b *glBackend) UpdateTextureRect(id glyph.TextureID, data []byte, srcStride, x, y, w, h int) {
	sz := b.batch.texSize[uint32(id)]
	if sz[0] == 0 || sz[1] == 0 || w <= 0 || h <= 0 || srcStride <= 0 {
		return
	}
	if x < 0 || y < 0 || x+w > sz[0] || y+h > sz[1] {
		return
	}
	// 把子矩形 compact 成连续缓冲，避免依赖 GL_UNPACK_ROW_LENGTH / 指针偏移。
	packed := make([]byte, w*h*4)
	for row := 0; row < h; row++ {
		src := (y+row)*srcStride + x*4
		dst := row * w * 4
		if src+w*4 > len(data) {
			return
		}
		copy(packed[dst:dst+w*4], data[src:src+w*4])
	}
	pBindTexture(glTexture2D, uint32(id))
	pPixelStorei(glUnpackRowLen, 0)
	pPixelStorei(glUnpackAlign, 1)
	pTexSubImage2D(glTexture2D, 0, int32(x), int32(y), int32(w), int32(h), glRgba, glUnsignedByte, unsafe.Pointer(&packed[0]))
	b.batch.rectUploads++
	b.batch.uploadBytes += w * h * 4
	runtime.KeepAlive(packed)
}

func (b *glBackend) DeleteTexture(id glyph.TextureID) {
	t := uint32(id)
	pDeleteTextures(1, &t)
	delete(b.batch.texSize, uint32(id))
}

func (b *glBackend) DrawTexturedQuad(id glyph.TextureID, src, dst glyph.Rect, c glyph.Color) {
	b.batch.addQuad(uint32(id), src.X, src.Y, src.Width, src.Height,
		dst.X, dst.Y, dst.Width, dst.Height,
		float32(c.R)/255, float32(c.G)/255, float32(c.B)/255, float32(c.A)/255)
}

func (b *glBackend) DrawFilledRect(dst glyph.Rect, c glyph.Color) {
	b.batch.addQuad(b.batch.whiteTex, 0, 0, 1, 1,
		dst.X, dst.Y, dst.Width, dst.Height,
		float32(c.R)/255, float32(c.G)/255, float32(c.B)/255, float32(c.A)/255)
}

func (b *glBackend) DrawTexturedQuadTransformed(id glyph.TextureID, src, dst glyph.Rect, c glyph.Color, t glyph.AffineTransform) {
	b.DrawTexturedQuad(id, src, dst, c)
}

func (b *glBackend) DrawFilledRectTransformed(dst glyph.Rect, c glyph.Color, t glyph.AffineTransform) {
	b.DrawFilledRect(dst, c)
}

func (b *glBackend) DPIScale() float32 { return 1 }

// ---------- 着色器 ----------

const vertexSrc = `#version 330 core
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

const fragmentSrc = `#version 330 core
in vec2 vUV;
in vec4 vColor;
uniform sampler2D uAtlas;
out vec4 FragColor;
void main() {
    vec4 t = texture(uAtlas, vUV);
    FragColor = vec4(t.rgb * vColor.rgb, t.a * vColor.a);
}
`

func compileShader(typ uint32, src string) (uint32, error) {
	sh := pCreateShader(typ)
	buf := append([]byte(src), 0)
	ptr := &buf[0]
	pShaderSource(sh, 1, &ptr, nil)
	runtime.KeepAlive(buf)
	pCompileShader(sh)
	var ok int32
	pGetShaderiv(sh, glCompileStatus, &ok)
	if ok == 0 {
		var logbuf [1024]byte
		var n int32
		pGetShaderInfoLog(sh, int32(len(logbuf)), &n, &logbuf[0])
		return 0, fmt.Errorf("shader compile: %s", string(logbuf[:n]))
	}
	return sh, nil
}

func buildProgram() (uint32, error) {
	vs, err := compileShader(glVertexShader, vertexSrc)
	if err != nil {
		return 0, err
	}
	fs, err := compileShader(glFragmentShader, fragmentSrc)
	if err != nil {
		return 0, err
	}
	prog := pCreateProgram()
	pAttachShader(prog, vs)
	pAttachShader(prog, fs)
	pLinkProgram(prog)
	var ok int32
	pGetProgramiv(prog, glLinkStatus, &ok)
	if ok == 0 {
		var logbuf [1024]byte
		var n int32
		pGetProgramInfoLog(prog, int32(len(logbuf)), &n, &logbuf[0])
		return 0, fmt.Errorf("program link: %s", string(logbuf[:n]))
	}
	pDeleteShader(vs)
	pDeleteShader(fs)
	return prog, nil
}

// ---------- 读回与包围盒 ----------

type bbox struct {
	minX, minY, maxX, maxY int
	ok                     bool
}

// readFrame 读回整帧（RGBA，GL 行序：y=0 是底行）。
func readFrame(fbW, fbH int) []byte {
	buf := make([]byte, fbW*fbH*4)
	pFinish()
	pReadPixels(0, 0, int32(fbW), int32(fbH), glRgba, glUnsignedByte, unsafe.Pointer(&buf[0]))
	return buf
}

// bboxOf 返回“窗口坐标”（左上原点、+y 向下）的非背景包围盒。
func bboxOf(buf []byte, fbW, fbH, bgSum int) bbox {
	minX, minY, maxX, maxY := fbW, fbH, -1, -1
	for gy := 0; gy < fbH; gy++ {
		for x := 0; x < fbW; x++ {
			off := (gy*fbW + x) * 4
			sum := int(buf[off]) + int(buf[off+1]) + int(buf[off+2])
			if sum <= bgSum {
				continue
			}
			wy := fbH - 1 - gy
			if x < minX {
				minX = x
			}
			if x > maxX {
				maxX = x
			}
			if wy < minY {
				minY = wy
			}
			if wy > maxY {
				maxY = wy
			}
		}
	}
	if maxX < 0 {
		return bbox{}
	}
	return bbox{minX: minX, minY: minY, maxX: maxX, maxY: maxY, ok: true}
}

func readBBox(fbW, fbH int, bgSum int) bbox {
	return bboxOf(readFrame(fbW, fbH), fbW, fbH, bgSum)
}

// savePNG 把 GL 读回（底行在前）写成 PNG（顶行在前），用于目视排查。
func savePNG(path string, buf []byte, fbW, fbH int) error {
	img := image.NewRGBA(image.Rect(0, 0, fbW, fbH))
	for gy := 0; gy < fbH; gy++ {
		for x := 0; x < fbW; x++ {
			off := (gy*fbW + x) * 4
			dst := ((fbH - 1 - gy)*fbW + x) * 4
			img.Pix[dst+0] = buf[off+0]
			img.Pix[dst+1] = buf[off+1]
			img.Pix[dst+2] = buf[off+2]
			img.Pix[dst+3] = buf[off+3]
		}
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

func pixelStats(buf []byte) (maxSum, n30, n60, n100 int) {
	for i := 0; i+3 < len(buf); i += 4 {
		s := int(buf[i]) + int(buf[i+1]) + int(buf[i+2])
		if s > maxSum {
			maxSum = s
		}
		if s > 30 {
			n30++
		}
		if s > 60 {
			n60++
		}
		if s > 100 {
			n100++
		}
	}
	return
}

func clearScreen(fbW, fbH int) {
	pViewport(0, 0, int32(fbW), int32(fbH))
	pDisable(glBlend)
	pClearColor(0.05, 0.06, 0.08, 1)
	pClear(glColorBufferBit)
	pEnable(glBlend)
	pBlendFunc(glSrcAlpha, glOneMinusSrcAlp)
}

// ---------- main ----------

func main() {
	dllPath := flag.String("dll", "", "SDL3.dll 的路径（留空则用 sdl.Path()）")
	flag.Parse()

	logFile, _ = os.Create("d1_batchrender.txt")
	defer func() {
		if logFile != nil {
			_ = logFile.Close()
		}
	}()

	logf("=== VIS 探针 D1 · 最小批渲染探针 ===\n")
	logf("GOOS/GOARCH: %s/%s, Go: %s\n", runtime.GOOS, runtime.GOARCH, runtime.Version())
	logf("开始: %s\n", time.Now().Format(time.RFC3339))

	if *dllPath == "" {
		*dllPath = sdl.Path()
	}
	if err := sdl.LoadLibrary(*dllPath); err != nil {
		logf("FAIL: 加载 SDL3.dll: %v\n", err)
		os.Exit(1)
	}
	if err := sdl.Init(sdl.INIT_VIDEO); err != nil {
		logf("FAIL: SDL_Init(VIDEO): %v\n", err)
		os.Exit(1)
	}
	defer sdl.Quit()

	_ = sdl.GL_SetAttribute(sdl.GL_CONTEXT_MAJOR_VERSION, 3)
	_ = sdl.GL_SetAttribute(sdl.GL_CONTEXT_MINOR_VERSION, 3)
	_ = sdl.GL_SetAttribute(sdl.GL_CONTEXT_PROFILE_MASK, sdl.GL_CONTEXT_PROFILE_CORE)
	_ = sdl.GL_SetAttribute(sdl.GL_DOUBLEBUFFER, 1)

	win, err := sdl.CreateWindow(probeTitle, 800, 600, sdl.WINDOW_OPENGL|sdl.WINDOW_RESIZABLE)
	if err != nil {
		logf("FAIL: CreateWindow: %v\n", err)
		os.Exit(1)
	}
	defer win.Destroy()
	ctx, err := sdl.GL_CreateContext(win)
	if err != nil {
		logf("FAIL: GL_CreateContext: %v\n", err)
		os.Exit(1)
	}
	defer sdl.GL_DestroyContext(ctx)

	if err := bindGL(); err != nil {
		logf("FAIL: bindGL: %v\n", err)
		os.Exit(1)
	}
	logf("GL_VERSION: %s\n", goString(pGetString(glVersion)))
	wPx, hPx, _ := win.SizeInPixels()
	fbW, fbH := int(wPx), int(hPx)
	logf("帧缓冲: %dx%d\n", fbW, fbH)

	// 矩阵列主序陷阱预置检查（纯算术，不依赖 GL）
	logf("\n--- 0. 矩阵列主序陷阱预置检查 ---\n")
	mOK := true
	m := orthoColumnMajor(float32(fbW), float32(fbH))
	nx, ny := applyColumnMajor(m, 100, 120)
	wantX := float32(2.0*100.0/float64(fbW) - 1)
	wantY := float32(1.0 - 2.0*120.0/float64(fbH))
	if absf(nx-wantX) > 1e-5 || absf(ny-wantY) > 1e-5 {
		mOK = false
		logf("  FAIL: 正确矩阵 (100,120) -> (%.5f,%.5f) want (%.5f,%.5f)\n", nx, ny, wantX, wantY)
	} else {
		logf("  正确矩阵: (100,120) -> NDC (%.5f, %.5f)\n", nx, ny)
	}
	bad := orthoRowMajorMistake(float32(fbW), float32(fbH))
	bx, by := applyColumnMajor(bad, 100, 120)
	if absf(bx-wantX) < 1e-5 && absf(by-wantY) < 1e-5 {
		mOK = false
		logf("  FAIL: 错误矩阵（平移写错行）竟然也得到相同结果\n")
	} else {
		logf("  错误矩阵（平移写 data[3]/data[7]）: (100,120) -> (%.5f, %.5f)（平移丢失，符合陷阱预期）\n", bx, by)
	}
	logf("列主序检查: %v\n", mOK)

	// 初始化 batch
	prog, err := buildProgram()
	if err != nil {
		logf("FAIL: shader: %v\n", err)
		os.Exit(1)
	}
	batch := &glBatch{
		prog:     prog,
		projLoc:  pGetUniformLocation(prog, cstr("uProj")),
		atlasLoc: pGetUniformLocation(prog, cstr("uAtlas")),
		texSize:  map[uint32][2]int{},
		proj:     orthoColumnMajor(float32(fbW), float32(fbH)),
		fbW:      fbW,
		fbH:      fbH,
	}
	pGenVertexArrays(1, &batch.vao)
	pBindVertexArray(batch.vao)
	pGenBuffers(1, &batch.vbo)
	pBindBuffer(glArrayBuffer, batch.vbo)
	// 预分配一个顶点缓冲（动态）
	pBufferData(glArrayBuffer, 0, nil, glDynamicDraw)
	const stride = int32(8 * 4)
	pEnableVertexAttrib(0)
	pVertexAttribPointer(0, 2, glFloat, 0, stride, 0)
	pEnableVertexAttrib(1)
	pVertexAttribPointer(1, 2, glFloat, 0, stride, 2*4)
	pEnableVertexAttrib(2)
	pVertexAttribPointer(2, 4, glFloat, 0, stride, 4*4)

	be := &glBackend{batch: batch}
	// 1x1 白纹理（实心矩形/标记用）
	white := be.NewTexture(1, 1)
	be.UpdateTexture(white, []byte{255, 255, 255, 255})
	batch.whiteTex = uint32(white)

	ts, err := glyph.NewTextSystem(be)
	if err != nil {
		logf("FAIL: NewTextSystem: %v\n", err)
		os.Exit(1)
	}
	defer ts.Free()
	for _, f := range []string{`C:\Windows\Fonts\consola.ttf`, `C:\Windows\Fonts\simhei.ttf`} {
		if _, e := os.Stat(f); e == nil {
			if e := ts.AddFontFile(f); e != nil {
				logf("WARN: AddFontFile(%s): %v\n", filepath.Base(f), e)
			}
		}
	}
	baseCfg := glyph.TextConfig{Style: glyph.TextStyle{FontName: "Consolas 16", Color: glyph.Color{R: 255, A: 255}}}
	lA, err := ts.LayoutText("M", baseCfg)
	if err != nil || len(lA.Glyphs) == 0 {
		logf("FAIL: 测量 'M' 失败: %v\n", err)
		os.Exit(1)
	}
	cellW := lA.Glyphs[0].XAdvance
	metrics, _ := ts.FontMetrics(baseCfg)
	cfg := glyph.TextConfig{
		Style: glyph.TextStyle{
			FontName: "Consolas 16", CellWidth: float32(cellW), CellHeight: metrics.LineHeight,
			Color: glyph.Color{R: 255, A: 255},
		},
		Block: glyph.BlockStyle{Width: -1},
	}

	// ---------- 1. 1000 glyph quad，一个 atlas 纹理、一个 batch ----------
	logf("\n--- 1. 1000 glyph quad / 1 atlas / 1 batch ---\n")
	lines := make([]string, 25)
	for i := range lines {
		lines[i] = strings.Repeat("M", 40)
	}
	text := strings.Join(lines, "\n")
	layout, err := ts.LayoutText(text, cfg)
	if err != nil {
		logf("FAIL: LayoutText(1000 M): %v\n", err)
		os.Exit(1)
	}
	logf("布局: glyphs=%d lines=%d width=%.2f height=%.2f\n", len(layout.Glyphs), len(layout.Lines), layout.Width, layout.Height)
	atlas := ts.Renderer().Atlas()
	for i, p := range atlas.Pages {
		logf("atlas page[%d]: texID=%d size=%dx%d dirty=%v\n", i, p.TextureID, p.Width, p.Height, p.Dirty)
	}

	clearScreen(fbW, fbH)
	batch.quads, batch.drawCalls = 0, 0
	ts.DrawLayout(layout, 20, 20)
	ts.Commit()
	batch.flush()
	pFinish()
	// 读回 atlas 纹理本身，确认上传是否真的把像素送进了 GL 纹理。
	texW, texH := 1024, 1024
	if sz, ok := batch.texSize[2]; ok {
		texW, texH = sz[0], sz[1]
	}
	texBuf := make([]byte, texW*texH*4)
	pBindTexture(glTexture2D, 2)
	pGetTexImage(glTexture2D, 0, glRgba, glUnsignedByte, unsafe.Pointer(&texBuf[0]))
	tnz, tmax := 0, 0
	for k := 3; k < len(texBuf); k += 4 {
		a := int(texBuf[k])
		if a != 0 {
			tnz++
		}
		if a > tmax {
			tmax = a
		}
	}
	logf("GL 纹理回读(texID=2): nonzeroAlpha=%d maxAlpha=%d px(1,1)=(%d,%d,%d,%d)\n",
		tnz, tmax, texBuf[(1*texW+1)*4], texBuf[(1*texW+1)*4+1], texBuf[(1*texW+1)*4+2], texBuf[(1*texW+1)*4+3])
	logf("绘制: quads=%d drawCalls=%d textures=%d uploads=%d rectUploads=%d uploadBytes=%d glErr=%d\n",
		batch.quads, batch.drawCalls, len(batch.texSize), batch.uploads, batch.rectUploads, batch.uploadBytes, pGetError())
	texUploadOK := tnz > 0 && tmax > 0
	textQuads, textDrawCalls := batch.quads, batch.drawCalls
	oneBatch := batch.drawCalls == 1 && batch.quads == 1000

	// 读回包围盒
	frame := readFrame(fbW, fbH)
	_ = savePNG("d1_frame.png", frame, fbW, fbH)
	maxSum, n30, n60, n100 := pixelStats(frame)
	bb := bboxOf(frame, fbW, fbH, 48+30)
	logf("读回像素: maxSum=%d n>30=%d n>60=%d n>100=%d\n", maxSum, n30, n60, n100)
	logf("1000 glyph 读回 bbox(窗口坐标): %+v\n", bb)
	ink, inkOK := ts.InkBounds(text, cfg)
	logf("go-glyph InkBounds: %+v ok=%v\n", ink, inkOK)
	inkMatch := false
	if bb.ok && inkOK {
		ex0, ey0 := 20+int(ink.X), 20+int(ink.Y)
		ex1, ey1 := ex0+int(ink.Width)-1, ey0+int(ink.Height)-1
		inkMatch = absInt(bb.minX-ex0) <= 3 && absInt(bb.maxX-ex1) <= 3 &&
			absInt(bb.minY-ey0) <= 3 && absInt(bb.maxY-ey1) <= 3
		logf("期望 InkBounds(窗口坐标): (%d,%d)-(%d,%d)  match(±3px)=%v\n", ex0, ey0, ex1, ey1, inkMatch)
	}

	// ---------- 2. 实心标记：逐像素反解 ----------
	logf("\n--- 2. 实心标记 bbox 逐像素反解 ---\n")
	clearScreen(fbW, fbH)
	batch.quads, batch.drawCalls = 0, 0
	batch.addQuad(batch.whiteTex, 0, 0, 1, 1, 100, 120, 40, 30, 1, 1, 1, 1)
	batch.flush()
	pFinish()
	mb := readBBox(fbW, fbH, 48+30)
	markerOK := mb.ok && mb.minX == 100 && mb.maxX == 139 && mb.minY == 120 && mb.maxY == 149
	logf("实心标记 (100,120,40,30) 读回: %+v  exact=%v\n", mb, markerOK)

	// ---------- 3. 10x10 网格：反解原点/间距 ----------
	logf("\n--- 3. 10x10 网格 bbox 反解 ---\n")
	clearScreen(fbW, fbH)
	batch.quads, batch.drawCalls = 0, 0
	for j := 0; j < 10; j++ {
		for i := 0; i < 10; i++ {
			batch.addQuad(batch.whiteTex, 0, 0, 1, 1,
				float32(20+i*10), float32(20+j*10), 3, 3, 1, 1, 1, 1)
		}
	}
	batch.flush()
	pFinish()
	gb := readBBox(fbW, fbH, 48+30)
	gridOK := false
	if gb.ok {
		originX := gb.minX
		originY := gb.minY
		spacingX := float64(gb.maxX-gb.minX-2) / 9
		spacingY := float64(gb.maxY-gb.minY-2) / 9
		gridOK = originX == 20 && originY == 20 && absf(float32(spacingX-10)) < 1e-6 && absf(float32(spacingY-10)) < 1e-6
		logf("网格读回 bbox=%+v → 反解 origin=(%d,%d) spacing=(%.3f,%.3f)（期望 (20,20)/(10,10)）\n",
			gb, originX, originY, spacingX, spacingY)
	} else {
		logf("网格读回 bbox 为空\n")
	}

	// ---------- 判定 ----------
	allOK := mOK && oneBatch && texUploadOK && markerOK && gridOK && inkMatch
	logf("\n=== 判定 ===\n")
	logf("矩阵列主序陷阱检查: %v\n", mOK)
	logf("1000 glyph / 1 atlas / 1 batch: %v（textQuads=%d textDrawCalls=%d textures=%d）\n", oneBatch, textQuads, textDrawCalls, len(batch.texSize))
	logf("atlas 上传（GL 纹理回读）: %v\n", texUploadOK)
	logf("实心标记逐像素反解: %v\n", markerOK)
	logf("10x10 网格反解: %v\n", gridOK)
	logf("1000 glyph 文本 InkBounds 匹配(±3px): %v\n", inkMatch)
	if allOK {
		logf("PASS\n")
	} else {
		logf("FAIL\n")
	}

	if exe, e := os.Executable(); e == nil {
		summary := fmt.Sprintf("matrix=%v oneBatch=%v texUpload=%v marker=%v grid=%v ink=%v\n", mOK, oneBatch, texUploadOK, markerOK, gridOK, inkMatch)
		_ = os.WriteFile(filepath.Join(filepath.Dir(exe), "d1_summary.txt"), []byte(summary), 0o644)
	}
	if !allOK {
		os.Exit(1)
	}
	logf("=== 探针结束 ===\n")
}

func cstr(s string) *byte {
	b := append([]byte(s), 0)
	return &b[0]
}

func absf(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
