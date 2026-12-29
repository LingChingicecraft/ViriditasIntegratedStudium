// VIS 探针 D2：虚拟化视口探针。
//
// 问题（设计文档 §6.5 D2）：10 万行文本，只画视口 ±50 行；测三条死刑线。
// 判决线：按键 < 50ms / 滚动帧 < 33ms / 打开 < 2s。全过 → 编辑器内核绿灯。
//
// 实现：
//   - SDL3 + OpenGL 3.3 core 窗口（800x600），purego 运行时绑定 GL；
//   - 自写最小 batch（与 D1 同构），go-glyph 提供 shaping/layout/atlas；
//   - 10 万行代码文本，视口 32 行，布局缓存只覆盖视口 ±50 行（共 ~132 行）；
//     每帧只绘制可见的 32 行，滚动时只新布局 1 行；
//   - 测量：打开（生成 10 万行 + 首帧）、滚动帧（1 行/帧，60 帧）、
//     按键（插入 1 字符 + 重排该行，20 次）；
//   - 关闭 vsync（SwapInterval=0）隔离内核工作耗时；B2 已测得 vsync 另加 ~16.7ms。
//
// 本程序是独立探针：不 import VIS，也不被 VIS import。
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"time"
	"unsafe"

	"github.com/Zyko0/go-sdl3/sdl"
	"github.com/ebitengine/purego"
	"github.com/go-gui-org/go-glyph"
)

const probeTitle = "VIS 探针 D2 · 虚拟化视口探针"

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
)

var (
	pGetString           func(name uint32) *byte
	pViewport            func(x, y, w, h int32)
	pClearColor          func(r, g, b, a float32)
	pClear               func(mask uint32)
	pEnable              func(cap uint32)
	pDisable             func(cap uint32)
	pBlendFunc           func(sfactor, dfactor uint32)
	pFinish              func()
	pCreateShader        func(typ uint32) uint32
	pShaderSource        func(shader uint32, count int32, str **byte, length *int32)
	pCompileShader       func(shader uint32)
	pGetShaderiv         func(shader uint32, pname uint32, params *int32)
	pGetShaderInfoLog    func(shader uint32, bufSize int32, length *int32, infoLog *byte)
	pCreateProgram       func() uint32
	pAttachShader        func(program, shader uint32)
	pLinkProgram         func(program uint32)
	pGetProgramiv        func(program uint32, pname uint32, params *int32)
	pGetProgramInfoLog   func(program uint32, bufSize int32, length *int32, infoLog *byte)
	pUseProgram          func(program uint32)
	pGetUniformLocation  func(program uint32, name *byte) int32
	pUniformMatrix4fv    func(location, count int32, transpose uint8, value *float32)
	pUniform1i           func(location, v0 int32)
	pGenVertexArrays     func(n int32, arrays *uint32)
	pBindVertexArray     func(array uint32)
	pGenBuffers          func(n int32, buffers *uint32)
	pBindBuffer          func(target uint32, buffer uint32)
	pBufferData          func(target uint32, size uintptr, data unsafe.Pointer, usage uint32)
	pVertexAttribPointer func(index uint32, size int32, typ uint32, normalized uint8, stride int32, pointer uintptr)
	pEnableVertexAttrib  func(index uint32)
	pGenTextures         func(n int32, textures *uint32)
	pBindTexture         func(target, texture uint32)
	pActiveTexture       func(texture uint32)
	pTexParameteri       func(target, pname uint32, param int32)
	pTexImage2D          func(target uint32, level, internalformat, width, height, border int32, format, typ uint32, pixels unsafe.Pointer)
	pTexSubImage2D       func(target uint32, level, xoffset, yoffset, width, height int32, format, typ uint32, pixels unsafe.Pointer)
	pPixelStorei         func(pname uint32, param int32)
	pDrawArrays          func(mode uint32, first, count int32)
)

func bindGL() error {
	entries := []struct {
		name string
		dst  any
	}{
		{"glGetString", &pGetString}, {"glViewport", &pViewport}, {"glClearColor", &pClearColor},
		{"glClear", &pClear}, {"glEnable", &pEnable}, {"glDisable", &pDisable},
		{"glBlendFunc", &pBlendFunc}, {"glFinish", &pFinish},
		{"glCreateShader", &pCreateShader}, {"glShaderSource", &pShaderSource},
		{"glCompileShader", &pCompileShader}, {"glGetShaderiv", &pGetShaderiv},
		{"glGetShaderInfoLog", &pGetShaderInfoLog}, {"glCreateProgram", &pCreateProgram},
		{"glAttachShader", &pAttachShader}, {"glLinkProgram", &pLinkProgram},
		{"glGetProgramiv", &pGetProgramiv}, {"glGetProgramInfoLog", &pGetProgramInfoLog},
		{"glUseProgram", &pUseProgram}, {"glGetUniformLocation", &pGetUniformLocation},
		{"glUniformMatrix4fv", &pUniformMatrix4fv}, {"glUniform1i", &pUniform1i},
		{"glGenVertexArrays", &pGenVertexArrays}, {"glBindVertexArray", &pBindVertexArray},
		{"glGenBuffers", &pGenBuffers}, {"glBindBuffer", &pBindBuffer},
		{"glBufferData", &pBufferData}, {"glVertexAttribPointer", &pVertexAttribPointer},
		{"glEnableVertexAttribArray", &pEnableVertexAttrib},
		{"glGenTextures", &pGenTextures}, {"glBindTexture", &pBindTexture},
		{"glActiveTexture", &pActiveTexture}, {"glTexParameteri", &pTexParameteri},
		{"glTexImage2D", &pTexImage2D}, {"glTexSubImage2D", &pTexSubImage2D},
		{"glPixelStorei", &pPixelStorei}, {"glDrawArrays", &pDrawArrays},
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

var logFile *os.File

func logf(format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	fmt.Print(line)
	if logFile != nil {
		_, _ = logFile.WriteString(line)
	}
}

// ---------- 批渲染 ----------

type glBatch struct {
	prog      uint32
	projLoc   int32
	atlasLoc  int32
	vao, vbo  uint32
	verts     []float32
	current   uint32
	quads     int
	drawCalls int
	texSize   map[uint32][2]int
	whiteTex  uint32
	proj      [16]float32
	fbW, fbH  int
}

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

type glBackend struct{ batch *glBatch }

func (b *glBackend) NewTexture(w, h int) glyph.TextureID {
	var tex uint32
	pGenTextures(1, &tex)
	pBindTexture(glTexture2D, tex)
	pTexParameteri(glTexture2D, glTextureMinFilt, glNearest)
	pTexParameteri(glTexture2D, glTextureMagFilt, glNearest)
	pTexParameteri(glTexture2D, 0x2802, glClampToEdge)
	pTexParameteri(glTexture2D, 0x2803, glClampToEdge)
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
	// 与 D1 相同的修复：compact 子矩形后上传，避免 GL_UNPACK_ROW_LENGTH 路径。
	packed := make([]byte, w*h*4)
	for row := 0; row < h; row++ {
		src := (y+row)*srcStride + x*4
		if src+w*4 > len(data) {
			return
		}
		copy(packed[row*w*4:(row+1)*w*4], data[src:src+w*4])
	}
	pBindTexture(glTexture2D, uint32(id))
	pPixelStorei(glUnpackRowLen, 0)
	pPixelStorei(glUnpackAlign, 1)
	pTexSubImage2D(glTexture2D, 0, int32(x), int32(y), int32(w), int32(h), glRgba, glUnsignedByte, unsafe.Pointer(&packed[0]))
	runtime.KeepAlive(packed)
}

func (b *glBackend) DeleteTexture(id glyph.TextureID) {
	t := uint32(id)
	// 不删除也可以；D2 只运行一次。保留接口完整性。
	_ = t
}

func (b *glBackend) DrawTexturedQuad(id glyph.TextureID, src, dst glyph.Rect, c glyph.Color) {
	b.batch.addQuad(uint32(id), src.X, src.Y, src.Width, src.Height,
		dst.X, dst.Y, dst.Width, dst.Height,
		float32(c.R)/255, float32(c.G)/255, float32(c.B)/255, float32(c.A)/255)
}
func (b *glBackend) DrawFilledRect(dst glyph.Rect, c glyph.Color) {
	b.batch.addQuad(b.batch.whiteTex, 0, 0, 1, 1, dst.X, dst.Y, dst.Width, dst.Height,
		float32(c.R)/255, float32(c.G)/255, float32(c.B)/255, float32(c.A)/255)
}
func (b *glBackend) DrawTexturedQuadTransformed(id glyph.TextureID, src, dst glyph.Rect, c glyph.Color, t glyph.AffineTransform) {
	b.DrawTexturedQuad(id, src, dst, c)
}
func (b *glBackend) DrawFilledRectTransformed(dst glyph.Rect, c glyph.Color, t glyph.AffineTransform) {
	b.DrawFilledRect(dst, c)
}
func (b *glBackend) DPIScale() float32 { return 1 }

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
		var lb [1024]byte
		var n int32
		pGetShaderInfoLog(sh, int32(len(lb)), &n, &lb[0])
		return 0, fmt.Errorf("shader: %s", string(lb[:n]))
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
		var lb [1024]byte
		var n int32
		pGetProgramInfoLog(prog, int32(len(lb)), &n, &lb[0])
		return 0, fmt.Errorf("program: %s", string(lb[:n]))
	}
	return prog, nil
}

// ---------- 统计 ----------

func stats(ms []float64) (mean, p95, max float64) {
	if len(ms) == 0 {
		return
	}
	s := append([]float64(nil), ms...)
	sort.Float64s(s)
	for _, v := range ms {
		mean += v
	}
	mean /= float64(len(ms))
	p95 = s[int(0.95*float64(len(s)-1))]
	max = s[len(s)-1]
	return
}

func pumpEvents() bool {
	var ev sdl.Event
	for sdl.PollEvent(&ev) {
		switch ev.Type {
		case sdl.EVENT_QUIT, sdl.EVENT_WINDOW_CLOSE_REQUESTED:
			return false
		case sdl.EVENT_KEY_DOWN:
			if ev.KeyboardEvent().Scancode == sdl.SCANCODE_ESCAPE {
				return false
			}
		}
	}
	return true
}

func main() {
	dllPath := flag.String("dll", "", "SDL3.dll 的路径（留空则用 sdl.Path()）")
	linesFlag := flag.Int("lines", 100000, "总行数")
	scrollFlag := flag.Int("scroll-frames", 60, "滚动测量帧数")
	keyFlag := flag.Int("key-frames", 20, "按键测量次数")
	flag.Parse()

	logFile, _ = os.Create("d2_viewport.txt")
	defer func() {
		if logFile != nil {
			_ = logFile.Close()
		}
	}()

	logf("=== VIS 探针 D2 · 虚拟化视口探针 ===\n")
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
	if err := sdl.GL_SetSwapInterval(0); err != nil {
		logf("WARN: SetSwapInterval(0): %v\n", err)
	}

	if err := bindGL(); err != nil {
		logf("FAIL: bindGL: %v\n", err)
		os.Exit(1)
	}
	logf("GL_VERSION: %s\n", goString(pGetString(glVersion)))
	wPx, hPx, _ := win.SizeInPixels()
	fbW, fbH := int(wPx), int(hPx)
	logf("帧缓冲: %dx%d\n", fbW, fbH)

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
	pBufferData(glArrayBuffer, 0, nil, glDynamicDraw)
	const stride = int32(8 * 4)
	pEnableVertexAttrib(0)
	pVertexAttribPointer(0, 2, glFloat, 0, stride, 0)
	pEnableVertexAttrib(1)
	pVertexAttribPointer(1, 2, glFloat, 0, stride, 2*4)
	pEnableVertexAttrib(2)
	pVertexAttribPointer(2, 4, glFloat, 0, stride, 4*4)

	be := &glBackend{batch: batch}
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
			_ = ts.AddFontFile(f)
		}
	}
	baseCfg := glyph.TextConfig{Style: glyph.TextStyle{FontName: "Consolas 16", Color: glyph.Color{R: 255, A: 255}}}
	lA, err := ts.LayoutText("M", baseCfg)
	if err != nil || len(lA.Glyphs) == 0 {
		logf("FAIL: 测量 'M': %v\n", err)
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
	lineH := float64(metrics.LineHeight)
	visible := int(float64(fbH-2*8) / lineH)
	if visible < 1 {
		visible = 1
	}
	const bufferLines = 50
	logf("cellW=%.3f lineHeight=%.3f 可见行=%d 缓冲=±%d\n", cellW, lineH, visible, bufferLines)

	// ---------- 打开：生成 10 万行 + 首帧 ----------
	openStart := time.Now()
	total := *linesFlag
	texts := make([]string, total)
	for i := 0; i < total; i++ {
		texts[i] = fmt.Sprintf("func f%06d(x int) int { return x + %d } // 中文注释", i, i)
	}
	genMs := float64(time.Since(openStart).Microseconds()) / 1000.0
	logf("生成 %d 行: %.2f ms\n", total, genMs)

	scroll := 0
	cache := map[int]glyph.Layout{}
	layoutCalls := 0
	frame := 0

	layoutRange := func(first, vis int) (int, int) {
		start := first - bufferLines
		if start < 0 {
			start = 0
		}
		end := first + vis + bufferLines
		if end > total {
			end = total
		}
		return start, end
	}
	updateCache := func(first, vis int) (int, int) {
		start, end := layoutRange(first, vis)
		for i := range cache {
			if i < start || i >= end {
				delete(cache, i)
			}
		}
		newLines := 0
		for i := start; i < end; i++ {
			if _, ok := cache[i]; ok {
				continue
			}
			l, err := ts.LayoutText(texts[i], cfg)
			if err != nil {
				continue
			}
			cache[i] = l
			layoutCalls++
			newLines++
		}
		return start, newLines
	}

	draw := func(first, vis int, start int) {
		pViewport(0, 0, int32(fbW), int32(fbH))
		pDisable(glBlend)
		pClearColor(0.05, 0.06, 0.08, 1)
		pClear(glColorBufferBit)
		pEnable(glBlend)
		pBlendFunc(glSrcAlpha, glOneMinusSrcAlp)
		batch.quads, batch.drawCalls = 0, 0
		y := float32(8)
		for i := first; i < first+vis && i < total; i++ {
			if l, ok := cache[i]; ok {
				ts.DrawLayout(l, 8, y)
			}
			y += float32(lineH)
		}
		batch.flush()
		pFinish()
		_ = sdl.GL_SwapWindow(win)
		frame++
	}

	// 首帧
	start, newLines := updateCache(scroll, visible)
	draw(scroll, visible, start)
	openMs := float64(time.Since(openStart).Microseconds()) / 1000.0
	logf("打开（生成+首帧）: %.2f ms（首帧新布局 %d 行，缓存 %d 行）\n", openMs, newLines, len(cache))
	if !pumpEvents() {
		logf("用户中止\n")
		os.Exit(2)
	}

	// ---------- 滚动帧 ----------
	scrollTimes := make([]float64, 0, *scrollFlag)
	scrollNew := make([]int, 0, *scrollFlag)
	for k := 0; k < *scrollFlag; k++ {
		t0 := time.Now()
		scroll++
		if scroll > total-visible {
			scroll = 0
		}
		st, nl := updateCache(scroll, visible)
		draw(scroll, visible, st)
		scrollTimes = append(scrollTimes, float64(time.Since(t0).Microseconds())/1000.0)
		scrollNew = append(scrollNew, nl)
		if !pumpEvents() {
			logf("用户中止\n")
			os.Exit(2)
		}
	}
	sMean, sP95, sMax := stats(scrollTimes)
	logf("滚动帧 (%d): mean=%.2f p95=%.2f max=%.2f ms；每帧新布局行数 min/max=%d/%d\n",
		len(scrollTimes), sMean, sP95, sMax, minInts(scrollNew), maxInts(scrollNew))

	// ---------- 按键 ----------
	keyTimes := make([]float64, 0, *keyFlag)
	cursor := 0
	editLine := scroll + visible/2
	if editLine >= total {
		editLine = total - 1
	}
	for k := 0; k < *keyFlag; k++ {
		t0 := time.Now()
		line := texts[editLine]
		if cursor <= 0 || cursor > len(line) {
			cursor = len(line) / 2
		}
		res := glyph.InsertText(line, cursor, "x")
		texts[editLine] = res.NewText
		cursor = res.CursorPos
		l, err := ts.LayoutText(texts[editLine], cfg)
		if err == nil {
			cache[editLine] = l
			layoutCalls++
		}
		draw(scroll, visible, layoutRangeStart(scroll, visible, total))
		keyTimes = append(keyTimes, float64(time.Since(t0).Microseconds())/1000.0)
		if !pumpEvents() {
			logf("用户中止\n")
			os.Exit(2)
		}
	}
	kMean, kP95, kMax := stats(keyTimes)
	logf("按键 (%d): mean=%.2f p95=%.2f max=%.2f ms\n", len(keyTimes), kMean, kP95, kMax)

	// ---------- 判定 ----------
	cacheBound := len(cache) <= visible+2*bufferLines+2
	virtualized := cacheBound && maxInts(scrollNew) <= 1
	openOK := openMs < 2000
	scrollOK := sMax < 33
	keyOK := kMax < 50
	logf("\n=== 判定 ===\n")
	logf("打开 %.2f ms < 2000ms: %v\n", openMs, openOK)
	logf("滚动 max %.2f ms < 33ms: %v（mean=%.2f p95=%.2f）\n", sMax, scrollOK, sMean, sP95)
	logf("按键 max %.2f ms < 50ms: %v（mean=%.2f p95=%.2f）\n", kMax, keyOK, kMean, kP95)
	logf("虚拟化: 缓存 %d 行（上限 %d），滚动每帧新布局 max=%d: %v；累计 LayoutText=%d 次\n",
		len(cache), visible+2*bufferLines, maxInts(scrollNew), virtualized, layoutCalls)
	pass := openOK && scrollOK && keyOK && virtualized
	if pass {
		logf("PASS：三条死刑线全过 → 编辑器内核绿灯\n")
	} else {
		logf("FAIL\n")
	}

	if exe, e := os.Executable(); e == nil {
		summary := fmt.Sprintf("open=%.2f scrollMax=%.2f keyMax=%.2f cache=%d newPerScrollMax=%d pass=%v\n",
			openMs, sMax, kMax, len(cache), maxInts(scrollNew), pass)
		_ = os.WriteFile(filepath.Join(filepath.Dir(exe), "d2_summary.txt"), []byte(summary), 0o644)
	}
	if !pass {
		os.Exit(1)
	}
	logf("=== 探针结束 ===\n")
}

func cstr(s string) *byte {
	b := append([]byte(s), 0)
	return &b[0]
}

func minInts(a []int) int {
	if len(a) == 0 {
		return 0
	}
	m := a[0]
	for _, v := range a {
		if v < m {
			m = v
		}
	}
	return m
}
func maxInts(a []int) int {
	if len(a) == 0 {
		return 0
	}
	m := a[0]
	for _, v := range a {
		if v > m {
			m = v
		}
	}
	return m
}
func layoutRangeStart(first, vis, total int) int {
	start := first - 50
	if start < 0 {
		start = 0
	}
	return start
}
